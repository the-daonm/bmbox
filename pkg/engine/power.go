package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/the-daonm/bmbox/pkg/node"
	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

// powerActions are the Redfish power actions of the CLI's names, which mean
// what they do in ipmitool: off and cycle cut the power.
var powerActions = map[string]string{"on": "On", "off": "ForceOff", "cycle": "PowerCycle"}

// Power performs an action ("on", "off", "cycle", or "status" for none) on a
// node and returns the power state it is in afterwards. It goes over the
// node's control socket, so the node needs no BMC.
func Power(ctx context.Context, lab, name, action string, ws *workspace.Workspace) (string, error) {
	st, err := ws.LoadState(lab)
	if err != nil {
		return "", err
	}
	if st == nil {
		return "", fmt.Errorf("lab %q is not up (no state in %s)", lab, ws.LabDir(lab))
	}
	return power(ctx, st, name, action, ControlSocket(lab, name))
}

func power(ctx context.Context, st *workspace.LabState, name, action, socket string) (string, error) {
	found := false
	for _, n := range st.Nodes {
		found = found || n.Name == name
	}
	if !found {
		return "", fmt.Errorf("node %q not found in lab %q", name, st.Lab)
	}
	if runtimeOf(st) != topology.RuntimeContainer {
		return "", fmt.Errorf("lab %s runs on libvirt, and this command needs runtime: container. Use the node's BMC, or virsh with domain %s", st.Lab, domainName(st.Lab, name))
	}
	client := node.NewClient(socket)
	if action != "status" {
		typ, ok := powerActions[action]
		if !ok {
			return "", fmt.Errorf("unknown power action %q", action)
		}
		if err := client.Reset(ctx, typ); err != nil {
			return "", powerError(err, st.Lab, name)
		}
	}
	s, err := client.Status(ctx)
	if err != nil {
		return "", powerError(err, st.Lab, name)
	}
	return s.Power, nil
}

func powerError(err error, lab, name string) error {
	switch {
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("only root can control the power of a node: run it with sudo")
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("the container of node %s is not running: sudo bmbox up --lab %s", name, lab)
	}
	return fmt.Errorf("node %s: %w", name, err)
}
