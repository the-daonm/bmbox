package node

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log"
	"time"
)

const (
	netFnChassis = 0x00
	netFnApp     = 0x06

	bmcAddress = 0x20

	// Completion codes (table 5-2).
	ccOK             = 0x00
	ccBadParameter   = 0x80 // boot option parameter not supported
	ccPrivilegeLimit = 0x81 // Set Session Privilege Level: above the user's
	ccNoSession      = 0x87 // Close Session: no such session
	ccInvalidCommand = 0xc1
	ccBadLength      = 0xc7
	ccBadField       = 0xcc
	ccPrivilege      = 0xd4
	ccWrongState     = 0xd5
	ccFailed         = 0xff

	privUser          = 2
	privOperator      = 3
	privAdministrator = 4

	// lanChannel is the number of the BMC's only channel, 0x0e "this one".
	lanChannel = 1
	thisOne    = 0x0e
)

func checksum(b []byte) byte {
	var sum byte
	for _, c := range b {
		sum += c
	}
	return -sum
}

// repeatWindow is how long a request may be a repeat of the one before.
const repeatWindow = 10 * time.Second

// message answers an IPMI request message (section 13.8). ses is nil for one
// sent outside of a session.
func (s *IPMI) message(ses *ipmiSession, p []byte) []byte {
	// addresses and checksums as on the IPMB: responder, function and LUN,
	// checksum, requester, sequence and LUN, command, data, checksum
	if len(p) < 7 || p[0] != bmcAddress || checksum(p[:3]) != 0 || checksum(p[3:]) != 0 {
		return nil
	}
	netFn, cmd, data := p[1]>>2, p[5], p[6:len(p)-1]
	if netFn&1 != 0 {
		return nil // a response
	}
	// Do not, for instance, power-cycle twice for a client that was too
	// impatient to wait for the answer.
	if ses != nil && bytes.Equal(p, ses.lastRequest) && s.now().Sub(ses.lastAt) < repeatWindow {
		return ses.lastResponse
	}
	cc, body := s.command(ses, netFn, cmd, data)
	resp := []byte{p[3], (netFn+1)<<2 | p[4]&3}
	resp = append(resp, checksum(resp), bmcAddress, p[4]&^3|p[1]&3, cmd, cc)
	resp = append(resp, body...)
	resp = append(resp, checksum(resp[3:]))
	if ses != nil {
		ses.lastRequest, ses.lastResponse, ses.lastAt = bytes.Clone(p), resp, s.now()
	}
	return resp
}

type ipmiCommand struct {
	privilege byte // 0: also outside of a session
	minData   int
	run       func(s *IPMI, ses *ipmiSession, data []byte) (byte, []byte)
}

func command(netFn, cmd byte) int { return int(netFn)<<8 | int(cmd) }

var ipmiCommands = map[int]ipmiCommand{
	command(netFnApp, 0x01): {privUser, 0, (*IPMI).deviceID},
	command(netFnApp, 0x37): {0, 0, (*IPMI).systemGUID},
	command(netFnApp, 0x38): {0, 2, (*IPMI).authCapabilities},
	command(netFnApp, 0x3b): {privUser, 1, (*IPMI).setPrivilege},
	command(netFnApp, 0x3c): {privUser, 4, (*IPMI).closeSession},
	command(netFnApp, 0x54): {0, 3, (*IPMI).cipherSuiteList},

	command(netFnChassis, 0x01): {privUser, 0, (*IPMI).chassisStatus},
	command(netFnChassis, 0x02): {privOperator, 1, (*IPMI).chassisControl},
	command(netFnChassis, 0x08): {privOperator, 1, (*IPMI).setBootOption},
	command(netFnChassis, 0x09): {privOperator, 3, (*IPMI).getBootOption},
}

func (s *IPMI) command(ses *ipmiSession, netFn, cmd byte, data []byte) (byte, []byte) {
	c, ok := ipmiCommands[command(netFn, cmd)]
	switch {
	case ses == nil && (!ok || c.privilege > 0):
		return ccPrivilege, nil // tell strangers nothing
	case !ok:
		return ccInvalidCommand, nil
	case ses != nil && ses.privilege < c.privilege:
		return ccPrivilege, nil
	case len(data) < c.minData:
		return ccBadLength, nil
	}
	return c.run(s, ses, data)
}

// deviceID: an IPMI 2.0 BMC that is a chassis device, of no known vendor.
func (s *IPMI) deviceID(*ipmiSession, []byte) (byte, []byte) {
	return ccOK, []byte{0x20, 0x01, 0x01, 0x00, 0x02, 0x80, 0, 0, 0, 0, 0}
}

func (s *IPMI) systemGUID(*ipmiSession, []byte) (byte, []byte) { return ccOK, s.guid() }

// authCapabilities announces IPMI 2.0 with named users, and no IPMI 1.5.
func (s *IPMI) authCapabilities(_ *ipmiSession, data []byte) (byte, []byte) {
	if ch := data[0] & 0x0f; ch != lanChannel && ch != thisOne {
		return ccBadField, nil
	}
	return ccOK, []byte{lanChannel, 0x80, 0x04, 0x02, 0, 0, 0, 0}
}

func (s *IPMI) cipherSuiteList(_ *ipmiSession, data []byte) (byte, []byte) {
	if ch := data[0] & 0x0f; ch != lanChannel && ch != thisOne {
		return ccBadField, nil
	}
	var records []byte
	for _, c := range cipherSuites {
		records = append(records, 0xc0, c.id, c.auth, 0x40|c.integrity, 0x80|c.confidentiality)
	}
	// Clients ask for 16 bytes at a time until they get fewer.
	from := min(int(data[2]&0x3f)*16, len(records))
	return ccOK, append([]byte{lanChannel}, records[from:min(from+16, len(records))]...)
}

func (s *IPMI) setPrivilege(ses *ipmiSession, data []byte) (byte, []byte) {
	switch level := data[0] & 0x0f; {
	case level == 0: // only asking
	case level > privAdministrator || level < privUser:
		return ccBadField, nil
	case level > ses.role:
		return ccPrivilegeLimit, nil
	default:
		ses.privilege = level
	}
	return ccOK, []byte{ses.privilege}
}

// closeSession ends the client's own session. The answer still goes out
// with the session's keys.
func (s *IPMI) closeSession(ses *ipmiSession, data []byte) (byte, []byte) {
	if binary.LittleEndian.Uint32(data) != ses.id {
		return ccNoSession, nil
	}
	delete(s.sessions, ses.id)
	return ccOK, nil
}

// chassisStatus: the power state; the node stays off after a power failure.
func (s *IPMI) chassisStatus(*ipmiSession, []byte) (byte, []byte) {
	var power byte
	if s.m.Power() == PowerOn {
		power = 1
	}
	return ccOK, []byte{power, 0, 0}
}

// chassisActions are the values of Chassis Control, as Redfish resets.
var chassisActions = map[byte]string{0: "ForceOff", 1: "On", 2: "PowerCycle", 3: "ForceRestart", 4: "Nmi", 5: "GracefulShutdown"}

func (s *IPMI) chassisControl(_ *ipmiSession, data []byte) (byte, []byte) {
	action, ok := chassisActions[data[0]&0x0f]
	if !ok {
		return ccBadField, nil
	}
	err := Reset(s.m, action)
	if err != nil {
		log.Printf("IPMI %s: %v", action, err)
	}
	switch {
	case errors.Is(err, ErrPoweredOff):
		return ccWrongState, nil
	case err != nil:
		return ccFailed, nil
	}
	return ccOK, nil
}

// Boot option parameters (table 28-14).
const (
	bootSetInProgress = 0
	bootValidClearing = 3
	bootInfoAck       = 4
	bootFlags         = 5

	bootFlagValid      = 0x80
	bootFlagPersistent = 0x40
	bootFlagEFI        = 0x20
)

// bootSelectors are the device values of the boot flags.
var bootSelectors = map[byte]string{1: BootNetwork, 2: BootDisk, 3: BootDisk}

func (s *IPMI) setBootOption(_ *ipmiSession, data []byte) (byte, []byte) {
	switch data[0] & 0x7f {
	case bootSetInProgress, bootValidClearing, bootInfoAck:
		return ccOK, nil // clients set these around the flags; nothing to do
	case bootFlags:
	default:
		return ccBadParameter, nil
	}
	if len(data) == 1 {
		return ccOK, nil // only changes the parameter's lock
	}
	if len(data) < 3 {
		return ccBadLength, nil
	}
	// The BIOS or UEFI flag is not checked: nodes have only UEFI, and
	// ipmitool asks for BIOS unless told otherwise.
	o := Override{Mode: OverrideDisabled}
	if selector := data[2] >> 2 & 0x0f; data[1]&bootFlagValid != 0 && selector != 0 {
		dev, ok := bootSelectors[selector]
		if !ok || !s.m.HasBootDevice(dev) {
			return ccBadField, nil
		}
		o = Override{Mode: OverrideOnce, Device: dev}
		if data[1]&bootFlagPersistent != 0 {
			o.Mode = OverrideContinuous
		}
	}
	if err := s.m.SetOverride(o); err != nil {
		log.Printf("IPMI boot device: %v", err)
		return ccFailed, nil
	}
	return ccOK, nil
}

func (s *IPMI) getBootOption(_ *ipmiSession, data []byte) (byte, []byte) {
	param := data[0] & 0x7f
	resp := []byte{0x01, param}
	switch param {
	case bootSetInProgress, bootValidClearing:
		return ccOK, append(resp, 0)
	case bootInfoAck:
		return ccOK, append(resp, 0, 0)
	case bootFlags:
	default:
		return ccBadParameter, nil
	}
	var flags, selector byte
	if o := s.m.Override(); o.Mode != OverrideDisabled {
		flags = bootFlagValid | bootFlagEFI
		if o.Mode == OverrideContinuous {
			flags |= bootFlagPersistent
		}
		selector = 1
		if o.Device == BootDisk {
			selector = 2
		}
	}
	return ccOK, append(resp, flags, selector<<2, 0, 0, 0)
}
