package engine

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

func TestPower(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "ctl.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/reset/PowerCycle" {
			http.Error(w, "the node is powered off", http.StatusConflict)
			return
		}
		_, _ = w.Write([]byte(`{"power":"running"}`))
	})}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	// No BMC in the state: the command does not need one.
	st := &workspace.LabState{Lab: "demo", Runtime: topology.RuntimeContainer, Nodes: []workspace.NodeState{{Name: "n1"}}}
	for action, want := range map[string][]string{
		"on":     {"POST /reset/On", "GET /status"},
		"off":    {"POST /reset/ForceOff", "GET /status"},
		"status": {"GET /status"},
	} {
		calls = nil
		got, err := power(context.Background(), st, "n1", action, socket)
		if err != nil || got != "running" || !slices.Equal(calls, want) {
			t.Errorf("%s: %q, %v, calls %v, want %v", action, got, err, calls, want)
		}
	}

	libvirt := &workspace.LabState{Lab: "demo", Nodes: st.Nodes}
	for _, c := range []struct {
		st                         *workspace.LabState
		node, action, socket, want string
	}{
		{st, "n1", "cycle", socket, "node n1: the node is powered off"},
		{st, "n2", "on", socket, `node "n2" not found in lab "demo"`},
		{st, "n1", "on", socket + ".none", "sudo bmbox up --lab demo"},
		{libvirt, "n1", "on", socket, "bmbox-demo-n1"},
	} {
		calls = nil
		_, err := power(context.Background(), c.st, c.node, c.action, c.socket)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: error %v, want %q", c.action, c.node, err, c.want)
		}
		if c.action == "on" && len(calls) > 0 {
			t.Errorf("%s %s: called %v", c.action, c.node, calls)
		}
	}
}
