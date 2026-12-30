package cmd

import (
	"strings"
	"testing"

	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

func TestPowerOnHint(t *testing.T) {
	bmc := &workspace.BMCState{Type: "ipmi", Endpoint: "127.0.0.1:6230", Username: "admin"}
	nodes := []workspace.NodeState{{Name: "n1", BMC: bmc}, {Name: "n2"}}
	container := &workspace.LabState{Lab: "demo", Runtime: topology.RuntimeContainer, Nodes: nodes}
	libvirt := &workspace.LabState{Lab: "demo", Nodes: nodes}
	for _, c := range []struct {
		st         *workspace.LabState
		node, want string
		password   bool
	}{
		{container, "n1", "sudo bmbox power on --lab demo n1", false},
		{container, "n2", "sudo bmbox power on --lab demo n2", false},
		{libvirt, "n1", "ipmitool -I lanplus -H 127.0.0.1 -p 6230 -U admin", true},
		{libvirt, "n2", "sudo virsh start dom", false},
	} {
		got := powerOnHint("dom", c.node, c.st)
		if !strings.HasPrefix(got, c.want) || strings.Contains(got, "PASSWORD:") != c.password {
			t.Errorf("%s %s: %q, want %q", c.st.Runtime, c.node, got, c.want)
		}
	}
}
