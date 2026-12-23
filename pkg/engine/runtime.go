package engine

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/the-daonm/bmbox/pkg/bmc"
	"github.com/the-daonm/bmbox/pkg/container"
	"github.com/the-daonm/bmbox/pkg/hypervisor"
	"github.com/the-daonm/bmbox/pkg/network"
	"github.com/the-daonm/bmbox/pkg/systemd"
	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

type logFunc func(format string, args ...any)

// nodeRuntime runs a lab's nodes and their BMCs. Networks, DHCP and the boot
// unit are the same for every runtime and stay in the engine.
type nodeRuntime interface {
	Close()

	// Preflight checks everything the runtime needs before the host is
	// changed. nets are the bridges up is about to create.
	Preflight(ctx context.Context, t *topology.Topology, nets []network.BridgeSpec) error
	// EnsureNodes creates or updates disks and nodes, leaving them powered
	// off, and records them in st.
	EnsureNodes(ctx context.Context, t *topology.Topology, st *workspace.LabState, ws *workspace.Workspace, log logFunc) error
	// EnsureBMCs makes the BMCs serve and records them in st. It runs after
	// DHCP is up, because from then on nodes can be powered on.
	EnsureBMCs(ctx context.Context, t *topology.Topology, st *workspace.LabState, ws *workspace.Workspace, log logFunc) error

	// LabNodes finds the lab's nodes by their ownership marks.
	LabNodes(lab string) ([]string, error)
	// NodeState is the node's power state, or "absent".
	NodeState(lab, node string) (string, error)
	// BMCState is the health of a node's BMC, "active" when it serves.
	BMCState(ctx context.Context, lab string, n workspace.NodeState) string
	// DeleteNode powers a node off and removes it, if bmbox created it.
	DeleteNode(lab, node string) (bool, error)

	Volumes(pool workspace.PoolState) ([]string, error)
	DeleteVolumes(pool workspace.PoolState, names []string) error
	// DeleteStorage removes the volumes owned accepts, then the storage
	// itself unless it holds anything else.
	DeleteStorage(pool workspace.PoolState, owned func(string) bool) (bool, error)
}

// connectRuntime connects to what runs the nodes. st is the lab's recorded
// state, or nil. sd may be nil when the caller does not start BMCs.
func connectRuntime(ctx context.Context, name string, st *workspace.LabState, sd *systemd.Manager, opt Options) (nodeRuntime, error) {
	if name == topology.RuntimeContainer {
		return connectContainers(ctx, engineOf(st))
	}
	hv, err := hypervisor.Connect(opt.LibvirtURI)
	if err != nil {
		return nil, err
	}
	return &libvirtRuntime{hv: hv, sd: sd, opt: opt}, nil
}

// runtimeOf is the runtime a lab was brought up with.
func runtimeOf(st *workspace.LabState) string {
	if st != nil && st.Runtime != "" {
		return st.Runtime
	}
	return topology.RuntimeLibvirt // from before there was a choice
}

// engineOf is the container engine that has a lab's containers, "" when none
// is recorded. With both Docker and Podman installed, later commands and
// the boot unit must use the one up used.
func engineOf(st *workspace.LabState) string {
	if st == nil {
		return ""
	}
	return st.ContainerEngine
}

// checkEngine refuses to move a lab to another container engine, which would
// leave its containers behind in the first.
func checkEngine(st *workspace.LabState) error {
	have := engineOf(st)
	if have == "" || os.Getenv(container.EnvEngine) == "" {
		return nil
	}
	want, err := container.Find("")
	if err != nil {
		return err
	}
	if !sameFile(want.String(), have) {
		return fmt.Errorf("lab %s runs on %s, not %s: destroy it first to change %s", st.Lab, have, want, container.EnvEngine)
	}
	return nil
}

// sameFile compares programs, as /usr/sbin is a link to /usr/bin on some
// distributions.
func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// domainName is the name of a node of any lab, without its topology.
func domainName(lab, node string) string {
	return (&topology.Topology{Metadata: topology.Metadata{Name: lab}}).DomainName(node)
}

// checkBMCPorts verifies every BMC can listen where the topology says,
// except those running reports as served by the lab already.
func checkBMCPorts(t *topology.Topology, nets []network.BridgeSpec, running func(node string) bool) error {
	// A BMC may listen on a lab gateway that only exists once its bridge
	// is created.
	gateways := map[string]bool{}
	for _, s := range nets {
		if s.Gateway.IsValid() {
			gateways[s.Gateway.Addr().String()] = true
		}
	}
	for _, n := range t.Spec.Nodes {
		if n.BMC == nil || running(n.Name) {
			continue // ours, from a previous up
		}
		err := bmc.CheckPort(n.BMC.Type, n.BMC.Address, n.BMC.Port)
		if errors.Is(err, bmc.ErrAddrNotLocal) {
			if gateways[n.BMC.Address] {
				continue
			}
			err = fmt.Errorf("address %s is not configured on this host", n.BMC.Address)
		}
		if err != nil {
			return fmt.Errorf("node %s BMC: %w", n.Name, err)
		}
	}
	return nil
}
