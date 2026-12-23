package node

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"log"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// IPMI is the node's BMC for clients that speak IPMI 2.0 over LAN (RMCP+,
// what ipmitool calls lanplus). This file is the transport: sessions, their
// key exchange (RAKP) and packet protection. Commands are in ipmi_cmd.go.
//
// Only cipher suites that authenticate and encrypt are offered, 3 and 17.
// IPMI 1.5 sessions are not, and neither is a session without a user name.
// Section numbers refer to the IPMI 2.0 specification.
type IPMI struct {
	m        *Machine
	username string
	password func() (string, error)
	sessions map[uint32]*ipmiSession // by the ID this BMC chose
	now      func() time.Time
}

const (
	rmcpClassIPMI = 0x07
	authNone      = 0x00 // IPMI 1.5 header, no authentication
	authRMCPPlus  = 0x06

	payloadIPMI     = 0x00
	payloadOpenReq  = 0x10
	payloadOpenResp = 0x11
	payloadRAKP1    = 0x12
	payloadRAKP2    = 0x13
	payloadRAKP3    = 0x14
	payloadRAKP4    = 0x15

	flagEncrypted     = 0x80
	flagAuthenticated = 0x40

	// RMCP+ and RAKP status codes (table 13-15).
	statusOK            = 0x00
	statusNoResources   = 0x01
	statusBadSession    = 0x02
	statusBadRole       = 0x09
	statusBadName       = 0x0d
	statusBadCheckValue = 0x0f
	statusNoCipherSuite = 0x11

	maxSessions = 32
	// A session ends after this long without a packet (section 6.12.15).
	sessionTimeout = 60 * time.Second
	// maxIPMIPassword is the length of the key made from a password.
	maxIPMIPassword = 20
)

// cipherSuite is a combination of algorithms (section 22.15.2).
type cipherSuite struct {
	id, auth, integrity, confidentiality byte
	hash                                 func() hash.Hash
	macLen                               int // of a packet, and of RAKP 4
}

var cipherSuites = []cipherSuite{
	{3, 1, 1, 1, sha1.New, 12},
	{17, 3, 4, 1, sha256.New, 16},
}

func (s *cipherSuite) mac(key []byte, parts ...[]byte) []byte {
	h := hmac.New(s.hash, key)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

type ipmiSession struct {
	id, console uint32 // chosen by this BMC, and by the client
	suite       *cipherSuite
	maxRole     byte // asked for when opening
	seen        time.Time

	// Set by RAKP 1.
	kuid                 []byte // key of the user: the password
	consoleRand, bmcRand [16]byte
	identity             []byte // role, name length and name

	// Set by RAKP 3, which proves the client knows the password.
	active          bool
	k1, k2          []byte // integrity and confidentiality keys
	role, privilege byte   // highest and current privilege level
	inHighest       uint32
	inWindow        uint32 // bit n: inHighest-n was received
	outSeq          uint32

	// The last request and its answer, for a client that asks again
	// because the answer was lost or late.
	lastRequest, lastResponse []byte
	lastAt                    time.Time
}

func NewIPMI(m *Machine, b BMCConfig) *IPMI {
	return &IPMI{m: m, username: b.Username, password: passwordFrom(b.PasswordFile),
		sessions: map[uint32]*ipmiSession{}, now: time.Now}
}

// listenIPMI opens the BMC's UDP port. The kernel tells which address a
// packet was sent to, so the answer comes from there too: clients ignore it
// otherwise, and the default source differs on a host with many addresses.
func listenIPMI(b BMCConfig) (*net.UDPConn, error) {
	addr, err := netip.ParseAddr(b.Address)
	if err != nil {
		return nil, err
	}
	network, level, option := "udp", unix.IPPROTO_IPV6, unix.IPV6_RECVPKTINFO
	if addr.Is4() {
		network, level, option = "udp4", unix.IPPROTO_IP, unix.IP_PKTINFO
	}
	conn, err := net.ListenUDP(network, net.UDPAddrFromAddrPort(netip.AddrPortFrom(addr, uint16(b.Port))))
	if err != nil {
		return nil, err
	}
	raw, err := conn.SyscallConn()
	if err == nil {
		var optErr error
		err = raw.Control(func(fd uintptr) { optErr = unix.SetsockoptInt(int(fd), level, option, 1) })
		err = errors.Join(err, optErr)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Serve answers packets until conn is closed. Like a small BMC it does one
// thing at a time, so sessions need no locking.
func (s *IPMI) Serve(conn *net.UDPConn) error {
	buf, oob := make([]byte, 2048), make([]byte, 128)
	for {
		n, oobn, _, from, err := conn.ReadMsgUDPAddrPort(buf, oob)
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		if resp := s.handle(buf[:n]); resp != nil {
			if _, _, err := conn.WriteMsgUDPAddrPort(resp, oob[:oobn], from); err != nil && !errors.Is(err, net.ErrClosed) {
				log.Printf("IPMI answer to %s: %v", from, err)
			}
		}
	}
}

// handle returns the answer to a packet, or nil to stay silent, which is
// what anything malformed or not authentic gets.
func (s *IPMI) handle(p []byte) []byte {
	if len(p) < 5 || p[0] != 0x06 || p[3] != rmcpClassIPMI {
		return nil
	}
	switch p[4] {
	case authNone:
		return s.handleV15(p[4:])
	case authRMCPPlus:
		return s.handlePlus(p[4:])
	}
	return nil
}

func rmcp(body []byte) []byte { return append([]byte{0x06, 0x00, 0xff, rmcpClassIPMI}, body...) }

// handleV15 answers the few commands a client may send before it has a
// session, in the IPMI 1.5 packet format.
func (s *IPMI) handleV15(p []byte) []byte {
	// authentication type, sequence (4), session (4), length
	if len(p) < 10 || len(p) < 10+int(p[9]) || binary.LittleEndian.Uint32(p[5:]) != 0 {
		return nil
	}
	resp := s.message(nil, p[10:10+int(p[9])])
	if resp == nil {
		return nil
	}
	return rmcp(append([]byte{authNone, 0, 0, 0, 0, 0, 0, 0, 0, byte(len(resp))}, resp...))
}

// plusHeader is the length of an RMCP+ session header: authentication type,
// payload type, session (4), sequence (4) and payload length (2).
const plusHeader = 12

func (s *IPMI) handlePlus(p []byte) []byte {
	if len(p) < plusHeader {
		return nil
	}
	typ, id := p[1], binary.LittleEndian.Uint32(p[2:])
	size := int(binary.LittleEndian.Uint16(p[10:]))
	if len(p) < plusHeader+size {
		return nil
	}
	payload := p[plusHeader : plusHeader+size]

	if id == 0 { // outside of a session
		var kind byte
		var resp []byte
		switch typ {
		case payloadIPMI:
			kind, resp = payloadIPMI, s.message(nil, payload)
		case payloadOpenReq:
			kind, resp = payloadOpenResp, s.open(payload)
		case payloadRAKP1:
			kind, resp = payloadRAKP2, s.rakp1(payload)
		case payloadRAKP3:
			kind, resp = payloadRAKP4, s.rakp3(payload)
		}
		if resp == nil {
			return nil
		}
		return rmcp(append(plusHead(kind, 0, 0, len(resp)), resp...))
	}

	ses := s.session(id)
	if ses == nil || !ses.active || typ != payloadIPMI|flagEncrypted|flagAuthenticated {
		return nil
	}
	if payload = ses.unprotect(p, payload); payload == nil {
		return nil
	}
	ses.seen = s.now()
	resp := s.message(ses, payload)
	if resp == nil {
		return nil
	}
	out, err := ses.protect(resp)
	if err != nil {
		log.Printf("IPMI: %v", err)
		return nil
	}
	return rmcp(out)
}

func plusHead(typ byte, session, seq uint32, size int) []byte {
	h := []byte{authRMCPPlus, typ}
	h = binary.LittleEndian.AppendUint32(h, session)
	h = binary.LittleEndian.AppendUint32(h, seq)
	return binary.LittleEndian.AppendUint16(h, uint16(size))
}

// session returns a session that has not timed out.
func (s *IPMI) session(id uint32) *ipmiSession {
	ses := s.sessions[id]
	if ses != nil && s.now().Sub(ses.seen) > sessionTimeout {
		delete(s.sessions, id)
		return nil
	}
	return ses
}

// open answers an RMCP+ Open Session Request (section 13.17).
func (s *IPMI) open(p []byte) []byte {
	if len(p) < 32 {
		return nil
	}
	tag, role, console := p[0], p[1]&0x0f, binary.LittleEndian.Uint32(p[4:])
	refuse := func(status byte) []byte { return append([]byte{tag, status, 0, 0}, p[4:8]...) }

	var suite *cipherSuite
	for i := range cipherSuites {
		c := &cipherSuites[i]
		if p[8] == 0 && p[12]&0x3f == c.auth && p[16] == 1 && p[20]&0x3f == c.integrity &&
			p[24] == 2 && p[28]&0x3f == c.confidentiality {
			suite = c
		}
	}
	if suite == nil {
		return refuse(statusNoCipherSuite)
	}
	if role == 0 { // the highest that is available
		role = privAdministrator
	}
	if role > privAdministrator {
		return refuse(statusBadRole)
	}
	if !s.makeRoom() {
		return refuse(statusNoResources)
	}
	var id uint32
	for id == 0 || s.sessions[id] != nil {
		var b [4]byte
		rand.Read(b[:])
		id = binary.LittleEndian.Uint32(b[:])
	}
	s.sessions[id] = &ipmiSession{id: id, console: console, suite: suite, maxRole: role, seen: s.now()}

	resp := append([]byte{tag, statusOK, role, 0}, p[4:8]...)
	resp = binary.LittleEndian.AppendUint32(resp, id)
	for typ, alg := range []byte{suite.auth, suite.integrity, suite.confidentiality} {
		resp = append(resp, byte(typ), 0, 0, 8, alg, 0, 0, 0)
	}
	return resp
}

// makeRoom drops expired sessions and, if there are still too many, the
// oldest one that never logged in: those cost a client nothing to open.
func (s *IPMI) makeRoom() bool {
	var oldest *ipmiSession
	for id, ses := range s.sessions {
		if s.session(id) != nil && !ses.active && (oldest == nil || ses.seen.Before(oldest.seen)) {
			oldest = ses
		}
	}
	if len(s.sessions) < maxSessions {
		return true
	}
	if oldest == nil {
		return false
	}
	delete(s.sessions, oldest.id)
	return true
}

func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

// rakp1 answers RAKP message 1, in which the client names its user, with a
// proof that this BMC knows the user's password (sections 13.20, 13.21).
func (s *IPMI) rakp1(p []byte) []byte {
	if len(p) < 28 || len(p) < 28+int(p[27]) {
		return nil
	}
	tag := p[0]
	ses := s.session(binary.LittleEndian.Uint32(p[4:]))
	if ses == nil || ses.active {
		return []byte{tag, statusBadSession, 0, 0, 0, 0, 0, 0}
	}
	refuse := func(status byte) []byte {
		delete(s.sessions, ses.id)
		return append([]byte{tag, status, 0, 0}, le32(ses.console)...)
	}
	role, name := p[24], p[28:28+int(p[27])]
	if r := role & 0x0f; r == 0 || r > ses.maxRole {
		return refuse(statusBadRole)
	}
	pw, err := s.password()
	if err == nil && len(pw) > maxIPMIPassword {
		err = errors.New("longer than IPMI allows")
	}
	if err != nil {
		log.Printf("BMC password: %v", err)
	}
	if err != nil || !equal(string(name), s.username) {
		return refuse(statusBadName)
	}
	ses.kuid = []byte(pw)
	copy(ses.consoleRand[:], p[8:24])
	rand.Read(ses.bmcRand[:])
	ses.identity = append([]byte{role, byte(len(name))}, name...)
	ses.role = role & 0x0f

	guid := s.guid()
	resp := append([]byte{tag, statusOK, 0, 0}, le32(ses.console)...)
	resp = append(append(resp, ses.bmcRand[:]...), guid...)
	return append(resp, ses.suite.mac(ses.kuid, le32(ses.console), le32(ses.id),
		ses.consoleRand[:], ses.bmcRand[:], guid, ses.identity)...)
}

// rakp3 checks the client's proof that it knows the password, and makes the
// session's keys (sections 13.22 to 13.24, 13.31, 13.32).
func (s *IPMI) rakp3(p []byte) []byte {
	if len(p) < 8 {
		return nil
	}
	tag := p[0]
	ses := s.session(binary.LittleEndian.Uint32(p[4:]))
	if ses == nil || ses.active || ses.kuid == nil {
		return []byte{tag, statusBadSession, 0, 0, 0, 0, 0, 0}
	}
	want := ses.suite.mac(ses.kuid, ses.bmcRand[:], le32(ses.console), ses.identity)
	if p[1] != statusOK || !hmac.Equal(p[8:], want) {
		delete(s.sessions, ses.id)
		if p[1] != statusOK {
			return nil // the client gave up
		}
		log.Print("IPMI: login with a wrong password")
		return append([]byte{tag, statusBadCheckValue, 0, 0}, le32(ses.console)...)
	}
	sik := ses.suite.mac(ses.kuid, ses.consoleRand[:], ses.bmcRand[:], ses.identity)
	ses.k1 = ses.suite.mac(sik, bytes.Repeat([]byte{1}, 20))
	ses.k2 = ses.suite.mac(sik, bytes.Repeat([]byte{2}, 20))[:aes.BlockSize]
	ses.active, ses.seen = true, s.now()
	ses.privilege = min(privUser, ses.role)

	check := ses.suite.mac(sik, ses.consoleRand[:], le32(ses.id), s.guid())
	resp := append([]byte{tag, statusOK, 0, 0}, le32(ses.console)...)
	return append(resp, check[:ses.suite.macLen]...)
}

// unprotect verifies packet p, which holds payload, and decrypts it. It
// returns nil if the packet is not authentic or was seen before.
func (ses *ipmiSession) unprotect(p, payload []byte) []byte {
	// The trailer pads up to a multiple of 4, then has the pad length, the
	// next header and the authentication code.
	size := plusHeader + len(payload)
	signed := size + (4-(size+2)%4)%4 + 2
	if len(p) < signed+ses.suite.macLen ||
		!hmac.Equal(p[signed:signed+ses.suite.macLen], ses.suite.mac(ses.k1, p[:signed])[:ses.suite.macLen]) {
		return nil
	}
	if !ses.fresh(binary.LittleEndian.Uint32(p[6:])) {
		return nil
	}
	if len(payload) < 2*aes.BlockSize || len(payload)%aes.BlockSize != 0 {
		return nil
	}
	block, err := aes.NewCipher(ses.k2)
	if err != nil {
		return nil
	}
	out := make([]byte, len(payload)-aes.BlockSize)
	cipher.NewCBCDecrypter(block, payload[:aes.BlockSize]).CryptBlocks(out, payload[aes.BlockSize:])
	pad := int(out[len(out)-1])
	if pad >= aes.BlockSize {
		return nil
	}
	return out[:len(out)-1-pad]
}

// fresh accepts each sequence number once, also when packets arrive a
// little out of order (section 6.12.13).
func (ses *ipmiSession) fresh(seq uint32) bool {
	if seq == 0 {
		return false
	}
	if seq > ses.inHighest {
		ses.inWindow = ses.inWindow<<(seq-ses.inHighest) | 1
		ses.inHighest = seq
		return true
	}
	bit := uint32(1) << (ses.inHighest - seq) // 0 when too old
	if bit == 0 || ses.inWindow&bit != 0 {
		return false
	}
	ses.inWindow |= bit
	return true
}

// protect encrypts and signs a message to the client.
func (ses *ipmiSession) protect(msg []byte) ([]byte, error) {
	block, err := aes.NewCipher(ses.k2)
	if err != nil {
		return nil, err
	}
	plain := bytes.Clone(msg)
	pad := (aes.BlockSize - (len(msg)+1)%aes.BlockSize) % aes.BlockSize
	for i := 1; i <= pad; i++ {
		plain = append(plain, byte(i))
	}
	plain = append(plain, byte(pad))
	payload := make([]byte, aes.BlockSize+len(plain))
	rand.Read(payload[:aes.BlockSize])
	cipher.NewCBCEncrypter(block, payload[:aes.BlockSize]).CryptBlocks(payload[aes.BlockSize:], plain)

	ses.outSeq++
	out := append(plusHead(payloadIPMI|flagEncrypted|flagAuthenticated, ses.console, ses.outSeq, len(payload)), payload...)
	n := 0
	for ; (len(out)+2)%4 != 0; n++ {
		out = append(out, 0xff)
	}
	out = append(out, byte(n), rmcpClassIPMI)
	return append(out, ses.suite.mac(ses.k1, out)[:ses.suite.macLen]...), nil
}

// guid is the node's UUID in the byte order of SMBIOS, as most BMCs send it.
func (s *IPMI) guid() []byte {
	g, err := hex.DecodeString(strings.ReplaceAll(s.m.cfg.UUID, "-", ""))
	if err != nil || len(g) != 16 {
		return make([]byte, 16)
	}
	for _, r := range [][2]int{{0, 4}, {4, 6}, {6, 8}} {
		for i, j := r[0], r[1]-1; i < j; i, j = i+1, j-1 {
			g[i], g[j] = g[j], g[i]
		}
	}
	return g
}
