package node

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ipmiClient is a minimal remote console. That real ones agree with this
// BMC is tested end to end, with ipmitool.
type ipmiClient struct {
	t    *testing.T
	s    *IPMI
	now  time.Time
	keys *ipmiSession // the client's view: id is the BMC's, console its own
	seq  uint32
	rq   byte
}

func newIPMIClient(t *testing.T) *ipmiClient {
	t.Helper()
	pw := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(pw, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := testMachine(t)
	m.cfg.UUID = "00112233-4455-8677-8899-aabbccddeeff"
	c := &ipmiClient{t: t, s: NewIPMI(m, BMCConfig{Username: "admin", PasswordFile: pw}), now: time.Now()}
	c.s.now = func() time.Time { return c.now }
	return c
}

// raw sends a payload outside of a session and returns that of the answer.
func (c *ipmiClient) raw(typ byte, payload []byte) []byte {
	resp := c.s.handle(rmcp(append(plusHead(typ, 0, 0, len(payload)), payload...)))
	if resp == nil {
		return nil
	}
	return resp[4+plusHeader:]
}

func openRequest(auth, integrity, confidentiality byte) []byte {
	return []byte{7, 0, 0, 0, 0xa1, 0xa2, 0xa3, 0xa4, 0, 0, 0, 8, auth, 0, 0, 0,
		1, 0, 0, 8, integrity, 0, 0, 0, 2, 0, 0, 8, confidentiality, 0, 0, 0}
}

// login returns the status of the step that failed, or 0.
func (c *ipmiClient) login(suite *cipherSuite, user, password string, role byte) byte {
	c.t.Helper()
	open := c.raw(payloadOpenReq, openRequest(suite.auth, suite.integrity, suite.confidentiality))
	if open[1] != statusOK {
		return open[1]
	}
	k := &ipmiSession{suite: suite, id: binary.LittleEndian.Uint32(open[8:]), console: binary.LittleEndian.Uint32(open[4:])}
	identity := append([]byte{role, byte(len(user))}, user...)
	rm := bytes.Repeat([]byte{0x5a}, 16)
	msg := append([]byte{8, 0, 0, 0}, le32(k.id)...)
	msg = append(append(msg, rm...), role, 0, 0, byte(len(user)))
	r2 := c.raw(payloadRAKP1, append(msg, user...))
	if r2[1] != statusOK {
		return r2[1]
	}
	rc, guid := r2[8:24], r2[24:40]
	key := []byte(password)
	good := bytes.Equal(r2[40:], suite.mac(key, le32(k.console), le32(k.id), rm, rc, guid, identity))
	r4 := c.raw(payloadRAKP3, append(append([]byte{9, 0, 0, 0}, le32(k.id)...), suite.mac(key, rc, le32(k.console), identity)...))
	if r4[1] != statusOK {
		return r4[1]
	}
	sik := suite.mac(key, rm, rc, identity)
	if !good || !bytes.Equal(r4[8:], suite.mac(sik, rm, le32(k.id), guid)[:suite.macLen]) {
		c.t.Fatal("the BMC did not prove it knows the password")
	}
	k.k1, k.k2 = suite.mac(sik, bytes.Repeat([]byte{1}, 20)), suite.mac(sik, bytes.Repeat([]byte{2}, 20))[:16]
	c.keys, c.seq = k, 0
	return statusOK
}

func (c *ipmiClient) packet(netFn, cmd byte, data ...byte) []byte {
	c.rq += 4
	msg := []byte{bmcAddress, netFn << 2}
	msg = append(msg, checksum(msg), 0x81, c.rq, cmd)
	msg = append(msg, data...)
	msg = append(msg, checksum(msg[3:]))
	return c.wrap(msg)
}

func (c *ipmiClient) wrap(msg []byte) []byte {
	c.seq++
	out := &ipmiSession{suite: c.keys.suite, console: c.keys.id, k1: c.keys.k1, k2: c.keys.k2, outSeq: c.seq - 1}
	p, err := out.protect(msg)
	if err != nil {
		c.t.Fatal(err)
	}
	return rmcp(p)
}

// send returns the completion code and data, or -1 for silence.
func (c *ipmiClient) send(p []byte) (int, []byte) {
	c.t.Helper()
	resp := c.s.handle(p)
	if resp == nil {
		return -1, nil
	}
	resp = resp[4:]
	n := int(binary.LittleEndian.Uint16(resp[10:]))
	msg := c.keys.unprotect(resp, resp[plusHeader:plusHeader+n])
	if msg == nil || checksum(msg[:3]) != 0 || checksum(msg[3:]) != 0 {
		c.t.Fatalf("bad answer % x", resp)
	}
	return int(msg[6]), msg[7 : len(msg)-1]
}

func (c *ipmiClient) do(netFn, cmd byte, data ...byte) (int, []byte) {
	c.t.Helper()
	return c.send(c.packet(netFn, cmd, data...))
}

func TestIPMISession(t *testing.T) {
	for i := range cipherSuites {
		suite := &cipherSuites[i]
		c := newIPMIClient(t)
		if st := c.login(suite, "admin", "secret", 0x14); st != statusOK {
			t.Fatalf("suite %d: login status %#x", suite.id, st)
		}
		if cc, data := c.do(netFnChassis, 0x01); cc != ccOK || data[0]&1 != 0 {
			t.Errorf("suite %d: chassis status = %#x % x", suite.id, cc, data)
		}
		if cc, _ := c.do(netFnChassis, 0x02, 5); cc != ccPrivilege {
			t.Errorf("power control as a mere user = %#x", cc)
		}
		if cc, _ := c.do(netFnApp, 0x3b, privAdministrator); cc != ccOK {
			t.Errorf("set privilege = %#x", cc)
		}
		if cc, _ := c.do(netFnChassis, 0x02, 5); cc != ccWrongState {
			t.Errorf("soft shutdown of a node that is off = %#x", cc)
		}
		if cc, _ := c.do(0x0a, 0x40); cc != ccInvalidCommand {
			t.Errorf("unsupported command = %#x", cc)
		}
		if cc, _ := c.do(netFnApp, 0x3c, le32(c.keys.id)...); cc != ccOK {
			t.Errorf("close = %#x", cc)
		}
		if cc, _ := c.do(netFnChassis, 0x01); cc != -1 {
			t.Errorf("a closed session answered %#x", cc)
		}
	}
}

func TestIPMILoginRefused(t *testing.T) {
	c := newIPMIClient(t)
	suite := &cipherSuites[1]
	if st := c.login(suite, "admin", "wrong", 4); st != statusBadCheckValue {
		t.Errorf("wrong password: %#x", st)
	}
	for _, user := range []string{"", "root"} {
		if st := c.login(suite, user, "secret", 4); st != statusBadName {
			t.Errorf("user %q: %#x", user, st)
		}
	}
	// Cipher suite 0 needs no password at all; others leave out encryption.
	for _, algs := range [][3]byte{{0, 0, 0}, {1, 1, 0}, {1, 0, 0}, {3, 1, 1}} {
		if r := c.raw(payloadOpenReq, openRequest(algs[0], algs[1], algs[2])); r[1] != statusNoCipherSuite {
			t.Errorf("algorithms %v: %#x", algs, r[1])
		}
	}
	c.s.password = func() (string, error) { return "", os.ErrNotExist }
	if st := c.login(suite, "admin", "", 4); st != statusBadName {
		t.Errorf("no password file must refuse everyone: %#x", st)
	}
	if len(c.s.sessions) != 0 {
		// The failed algorithms never opened one.
		t.Errorf("%d sessions left behind", len(c.s.sessions))
	}
}

func TestIPMIPrivilegeIsLimitedToTheRole(t *testing.T) {
	c := newIPMIClient(t)
	c.login(&cipherSuites[0], "admin", "secret", privUser)
	if cc, _ := c.do(netFnApp, 0x3b, privOperator); cc != ccPrivilegeLimit {
		t.Errorf("raising privilege above the session's = %#x", cc)
	}
}

func TestIPMIReplayAndForgery(t *testing.T) {
	c := newIPMIClient(t)
	c.login(&cipherSuites[1], "admin", "secret", 4)
	first, second := c.packet(netFnChassis, 0x01), c.packet(netFnChassis, 0x01)
	if cc, _ := c.send(second); cc != ccOK {
		t.Fatalf("second = %#x", cc)
	}
	if cc, _ := c.send(first); cc != ccOK {
		t.Errorf("late packet = %#x", cc)
	}
	if cc, _ := c.send(first); cc != -1 {
		t.Error("a replayed packet was answered")
	}
	forged := c.packet(netFnChassis, 0x01)
	forged[len(forged)-1] ^= 1
	if cc, _ := c.send(forged); cc != -1 {
		t.Error("a packet with a wrong signature was answered")
	}
	// The same payload without the authenticated and encrypted flags.
	plain := []byte{bmcAddress, netFnChassis << 2, 0, 0x81, 4, 0x01, 0}
	plain[2], plain[6] = checksum(plain[:2]), checksum(plain[3:6])
	if r := c.s.handle(rmcp(append(plusHead(payloadIPMI, c.keys.id, 99, len(plain)), plain...))); r != nil {
		t.Error("an unprotected packet in a session was answered")
	}
	c.now = c.now.Add(sessionTimeout + time.Second)
	if cc, _ := c.do(netFnChassis, 0x01); cc != -1 {
		t.Error("an expired session was answered")
	}
}

func TestIPMIRepeatedRequestRunsOnce(t *testing.T) {
	c := newIPMIClient(t)
	c.login(&cipherSuites[0], "admin", "secret", 4)
	c.do(netFnApp, 0x3b, privAdministrator)
	msg := []byte{bmcAddress, netFnChassis << 2, 0, 0x81, 0x40, 0x08, bootFlags, bootFlagValid, 1 << 2, 0, 0, 0, 0}
	msg[2], msg[len(msg)-1] = checksum(msg[:2]), checksum(msg[3:len(msg)-1])
	c.send(c.wrap(msg))
	c.s.m.SetOverride(Override{Mode: OverrideDisabled})
	if cc, _ := c.send(c.wrap(msg)); cc != ccOK || c.s.m.Override().Mode != OverrideDisabled {
		t.Errorf("repeat = %#x, override %+v", cc, c.s.m.Override())
	}
}

func TestIPMIBootDevice(t *testing.T) {
	c := newIPMIClient(t)
	c.login(&cipherSuites[1], "admin", "secret", 4)
	c.do(netFnApp, 0x3b, privAdministrator)
	set := func(flags, dev byte) int {
		cc, _ := c.do(netFnChassis, 0x08, bootFlags, flags, dev<<2, 0, 0, 0)
		return cc
	}
	for _, tc := range []struct {
		flags, dev byte
		want       Override
		got        []byte
	}{
		{bootFlagValid, 1, Override{OverrideOnce, BootNetwork}, []byte{0xa0, 0x04}},
		{bootFlagValid | bootFlagPersistent | bootFlagEFI, 2, Override{OverrideContinuous, BootDisk}, []byte{0xe0, 0x08}},
		{bootFlagValid, 0, Override{Mode: OverrideDisabled}, []byte{0, 0}},
	} {
		if cc := set(tc.flags, tc.dev); cc != ccOK || c.s.m.Override() != tc.want {
			t.Errorf("set %#x %d = %#x, override %+v", tc.flags, tc.dev, cc, c.s.m.Override())
		}
		if cc, data := c.do(netFnChassis, 0x09, bootFlags, 0, 0); cc != ccOK || !bytes.Equal(data[2:4], tc.got) {
			t.Errorf("get = %#x % x, want % x", cc, data, tc.got)
		}
	}
	if cc := set(bootFlagValid, 5); cc != ccBadField {
		t.Errorf("CD-ROM = %#x", cc)
	}
	c.s.m.cfg.Disks = nil
	if cc := set(bootFlagValid, 2); cc != ccBadField {
		t.Errorf("disk of a node without one = %#x", cc)
	}
}

func TestIPMISessionsAreBounded(t *testing.T) {
	c := newIPMIClient(t)
	c.login(&cipherSuites[0], "admin", "secret", 4)
	for range 3 * maxSessions {
		c.now = c.now.Add(time.Millisecond)
		c.raw(payloadOpenReq, openRequest(1, 1, 1))
	}
	if n := len(c.s.sessions); n > maxSessions {
		t.Errorf("%d sessions", n)
	}
	if cc, _ := c.do(netFnChassis, 0x01); cc != ccOK {
		t.Errorf("a flood of open requests ended a real session: %#x", cc)
	}
}

func TestIPMIGUIDIsTheSMBIOSUUID(t *testing.T) {
	want := []byte{0x33, 0x22, 0x11, 0x00, 0x55, 0x44, 0x77, 0x86, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	if got := newIPMIClient(t).s.guid(); !bytes.Equal(got, want) {
		t.Errorf("guid = % x", got)
	}
}

// FuzzIPMI looks for panics: the port takes packets from anyone.
func FuzzIPMI(f *testing.F) {
	f.Add(rmcp(append(plusHead(payloadOpenReq, 0, 0, 32), openRequest(1, 1, 1)...)))
	f.Add([]byte{6, 0, 0xff, 7, 0, 0, 0, 0, 0, 0, 0, 0, 0, 9, 0x20, 0x18, 0xc8, 0x81, 0, 0x38, 0x8e, 4, 0xb5})
	f.Add([]byte{6, 0, 0xff, 7, 6, 0x12, 0, 0, 0, 0, 0, 0, 0, 0, 28, 0})
	f.Fuzz(func(t *testing.T, p []byte) {
		s := NewIPMI(&Machine{override: Override{Mode: OverrideDisabled}}, BMCConfig{Username: "admin"})
		s.password = func() (string, error) { return "secret", nil }
		k := bytes.Repeat([]byte{1}, 20)
		s.sessions[1] = &ipmiSession{id: 1, suite: &cipherSuites[0], seen: s.now()}
		s.sessions[2] = &ipmiSession{id: 2, suite: &cipherSuites[0], seen: s.now(), active: true, k1: k, k2: k[:16], privilege: privUser, role: privUser}
		s.handle(p)
		s.message(s.sessions[2], p)
		ses := &ipmiSession{suite: &cipherSuites[0], k1: k, k2: k[:16]}
		if len(p) > plusHeader {
			ses.unprotect(p, p[plusHeader:])
		}
	})
}
