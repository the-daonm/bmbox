package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

const qmpTimeout = 10 * time.Second

// qmp is a client of QEMU's control socket.
type qmp struct {
	conn    net.Conn
	mu      sync.Mutex // one command at a time
	replies chan qmpMessage
}

type qmpMessage struct {
	Return json.RawMessage `json:"return"`
	Error  *struct {
		Class string `json:"class"`
		Desc  string `json:"desc"`
	} `json:"error"`
	Event string `json:"event"`
}

// dialQMP connects to a QEMU that is starting; exited ends the wait early.
func dialQMP(path string, exited <-chan struct{}) (*qmp, error) {
	deadline := time.Now().Add(qmpTimeout)
	for {
		conn, err := net.Dial("unix", path)
		if err == nil {
			q := &qmp{conn: conn, replies: make(chan qmpMessage, 1)}
			go q.read()
			if _, err := q.run("qmp_capabilities", nil); err != nil {
				conn.Close()
				return nil, err
			}
			return q, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("connect to QEMU: %w", err)
		}
		select {
		case <-exited:
			return nil, errors.New("QEMU exited while starting")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// read delivers replies, and skips the greeting and events.
func (q *qmp) read() {
	defer close(q.replies)
	dec := json.NewDecoder(q.conn)
	for {
		var m qmpMessage
		if err := dec.Decode(&m); err != nil {
			return
		}
		if m.Return != nil || m.Error != nil {
			q.replies <- m
		}
	}
}

// run executes a command. The connection is closed when a reply does not
// come in time: a late one would be taken for the next command's.
func (q *qmp) run(cmd string, args any) (json.RawMessage, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	msg := map[string]any{"execute": cmd}
	if args != nil {
		msg["arguments"] = args
	}
	_ = q.conn.SetWriteDeadline(time.Now().Add(qmpTimeout))
	if err := json.NewEncoder(q.conn).Encode(msg); err != nil {
		return nil, fmt.Errorf("QEMU %s: %w", cmd, err)
	}
	select {
	case m, ok := <-q.replies:
		if !ok {
			return nil, fmt.Errorf("QEMU %s: connection closed", cmd)
		}
		if m.Error != nil {
			return nil, fmt.Errorf("QEMU %s: %s", cmd, m.Error.Desc)
		}
		return m.Return, nil
	case <-time.After(qmpTimeout):
		q.conn.Close()
		return nil, fmt.Errorf("QEMU %s: no reply", cmd)
	}
}
