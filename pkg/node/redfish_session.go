package node

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"sync"
	"time"
)

const (
	sessionService = root + "/SessionService"
	sessions       = sessionService + "/Sessions"

	// redfishSessionTimeout ends a session that is not used.
	redfishSessionTimeout = 30 * time.Minute
	maxRedfishSessions    = 64
)

// redfishSession is a login by token instead of by password on every
// request. Some clients, such as Tinkerbell's, only do that by default.
type redfishSession struct {
	id   string
	used time.Time
	// password is the digest of the one it was opened with: a changed
	// password ends the session.
	password [sha256.Size]byte
}

type redfishSessions struct {
	mu      sync.Mutex
	byToken map[[sha256.Size]byte]*redfishSession // by the token's digest
	now     func() time.Time
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// open starts a session. If there are too many, the one unused for longest
// makes room: only clients with the password can open any.
func (s *redfishSessions) open(password string) (id, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if len(s.byToken) >= maxRedfishSessions {
		var oldest [sha256.Size]byte
		var used time.Time
		for k, ses := range s.byToken {
			if used.IsZero() || ses.used.Before(used) {
				oldest, used = k, ses.used
			}
		}
		delete(s.byToken, oldest)
	}
	id, token = randomHex(8), randomHex(32)
	s.byToken[sha256.Sum256([]byte(token))] = &redfishSession{id: id, used: s.now(), password: sha256.Sum256([]byte(password))}
	return id, token
}

func (s *redfishSessions) expire() {
	for k, ses := range s.byToken {
		if s.now().Sub(ses.used) > redfishSessionTimeout {
			delete(s.byToken, k)
		}
	}
}

func (s *redfishSessions) valid(token, password string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	key := sha256.Sum256([]byte(token))
	ses := s.byToken[key]
	if ses == nil {
		return false
	}
	if ses.password != sha256.Sum256([]byte(password)) {
		delete(s.byToken, key)
		return false
	}
	ses.used = s.now()
	return true
}

func (s *redfishSessions) ids() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	var ids []string
	for _, ses := range s.byToken {
		ids = append(ids, ses.id)
	}
	return ids
}

func (s *redfishSessions) close(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, ses := range s.byToken {
		if ses.id == id {
			delete(s.byToken, k)
			return true
		}
	}
	return false
}

// login opens a session for the user and password in the request.
func (r *Redfish) login(w http.ResponseWriter, req *http.Request) {
	var body struct{ UserName, Password string }
	if !decode(w, req, &body) {
		return
	}
	want, err := r.password()
	if err != nil {
		log.Printf("BMC password: %v", err)
	}
	if err != nil || !equal(body.UserName, r.username) || !equal(body.Password, want) {
		fail(w, http.StatusUnauthorized, "wrong user name or password")
		return
	}
	id, token := r.sessions.open(want)
	w.Header().Set("X-Auth-Token", token)
	w.Header().Set("Location", sessions+"/"+id)
	reply(w, http.StatusCreated, r.sessionDoc(id))
}

func sessionServiceDoc() object {
	return object{
		"@odata.id": sessionService, "@odata.type": "#SessionService.v1_1_0.SessionService",
		"Id": "SessionService", "Name": "Session Service", "ServiceEnabled": true,
		"SessionTimeout": int(redfishSessionTimeout.Seconds()),
		"Status":         object{"State": "Enabled", "Health": "OK"},
		"Sessions":       link(sessions),
	}
}

func (r *Redfish) sessionDoc(id string) object {
	return object{
		"@odata.id": sessions + "/" + id, "@odata.type": "#Session.v1_1_0.Session",
		"Id": id, "Name": "Session " + id, "UserName": r.username,
	}
}

// session handles requests for one session.
func (r *Redfish) session(w http.ResponseWriter, req *http.Request, id string) {
	if req.Method == http.MethodDelete {
		if !r.sessions.close(id) {
			fail(w, http.StatusNotFound, "no such session")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	for _, have := range r.sessions.ids() {
		if have == id {
			r.get(w, req, r.sessionDoc(id))
			return
		}
	}
	fail(w, http.StatusNotFound, "no such session")
}
