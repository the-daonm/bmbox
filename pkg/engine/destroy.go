package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/the-daonm/bmbox/pkg/bmc"
	"github.com/the-daonm/bmbox/pkg/netboot"
	"github.com/the-daonm/bmbox/pkg/network"
	"github.com/the-daonm/bmbox/pkg/systemd"
	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

// discovered is what is actually present on the host for a lab, found
// through bmbox's ownership marks (domain metadata, bridge alias, unit
// description) rather than names, so resources that dropped out of the
// topology or state are still found.
type discovered struct {
	nodes   []string
	units   map[string]string // node -> unit
	bridges map[string]string // network -> bridge
	rules   map[string]string // network -> bridge of a FORWARD rule
	dhcp    string            // the lab's dnsmasq unit, if loaded
}

func discover(ctx context.Context, lab string, rt nodeRuntime, sd *systemd.Manager) (discovered, error) {
	d := discovered{units: map[string]string{}, bridges: map[string]string{}}
	var errs []error
	if rt != nil {
		nodes, err := rt.LabNodes(lab)
		errs = append(errs, err)
		d.nodes = nodes
	}
	if sd != nil {
		units, err := bmc.NewManager(sd, bmc.Tools{}).LabUnits(ctx, lab)
		errs = append(errs, err)
		if units != nil {
			d.units = units
		}
		unit := (&topology.Topology{Metadata: topology.Metadata{Name: lab}}).DHCPUnit()
		found, err := sd.Units(ctx, unit)
		errs = append(errs, err)
		if found[unit] == netboot.Description(lab) {
			d.dhcp = unit
		}
	}
	bridges, err := network.LabBridges(lab)
	errs = append(errs, err)
	if bridges != nil {
		d.bridges = bridges
	}
	d.rules, err = network.NewFirewall().LabRules(lab)
	errs = append(errs, err)
	return d, errors.Join(errs...)
}

// labPlan is what destroy removes: the union of the recorded state, the
// topology and what is discovered on the host. Every step re-checks
// ownership, so names derived from the topology are safe to try.
type labPlan struct {
	lab      string
	nodes    []string
	pool     workspace.PoolState
	networks []workspace.NetworkState
	sysctls  []workspace.SysctlState
}

func planDestroy(lab string, t *topology.Topology, st *workspace.LabState, d discovered) labPlan {
	p := labPlan{lab: lab}
	names := &topology.Topology{Metadata: topology.Metadata{Name: lab}}
	seenNode, seenNet := map[string]bool{}, map[string]bool{}
	addNode := func(n string) {
		if !seenNode[n] {
			seenNode[n] = true
			p.nodes = append(p.nodes, n)
		}
	}
	addNet := func(n workspace.NetworkState) {
		key := n.Name + "\x00" + n.Bridge
		if !seenNet[key] {
			seenNet[key] = true
			p.networks = append(p.networks, n)
		}
	}

	if st != nil {
		for _, n := range st.Nodes {
			addNode(n.Name)
		}
		for _, n := range st.Networks {
			addNet(n)
		}
		p.pool = st.Pool
		p.sysctls = st.Sysctls
	}
	if t != nil {
		for _, n := range t.Spec.Nodes {
			addNode(n.Name)
		}
		for _, n := range t.Spec.Networks {
			current := workspace.NetworkState{Name: n.Name, Bridge: n.Bridge, External: n.External}
			for i := range p.networks {
				if p.networks[i].Name == n.Name && p.networks[i].Bridge == n.Bridge {
					p.networks[i].External = n.External
				}
			}
			addNet(current)
		}
		if p.pool.Name == "" {
			p.pool = workspace.PoolState{Name: t.PoolName(), Path: t.Spec.Storage.Path}
		}
	}
	for _, n := range d.nodes {
		addNode(n)
	}
	for n := range d.units {
		addNode(n)
	}
	for n, br := range d.bridges {
		addNet(workspace.NetworkState{Name: n, Bridge: br})
	}
	if p.pool.Name == "" {
		p.pool = workspace.PoolState{Name: names.PoolName(), Path: topology.DefaultStoragePath(runtimeOf(st), lab)}
	}
	return p
}

// ownsVolume reports whether a pool volume follows bmbox's naming for one of
// the given nodes (<node>-disk<N>.qcow2 or <node>-VARS.fd).
func ownsVolume(nodes []string) func(string) bool {
	return func(v string) bool {
		for _, n := range nodes {
			if v == NVRAMVolumeName(n) || v == StateVolumeName(n) {
				return true
			}
			rest, ok := strings.CutPrefix(v, n+"-disk")
			if ok && strings.HasSuffix(rest, ".qcow2") {
				idx := strings.TrimSuffix(rest, ".qcow2")
				if idx != "" && strings.Trim(idx, "0123456789") == "" {
					return true
				}
			}
		}
		return false
	}
}

// destroyRuntime picks where to look for the lab's nodes: what up recorded,
// else the topology, else wherever the lab has containers.
func destroyRuntime(ctx context.Context, lab string, t *topology.Topology, st *workspace.LabState) string {
	switch {
	case st != nil:
		return runtimeOf(st)
	case t != nil:
		return t.Spec.Runtime
	}
	if rt, err := connectContainers(ctx); err == nil {
		if nodes, _ := rt.LabNodes(lab); len(nodes) > 0 {
			return topology.RuntimeContainer
		}
	}
	return topology.RuntimeLibvirt
}

// Destroy removes everything `up` created for a lab, in reverse order:
// BMCs, domains, storage, bridges, host sysctls, runtime and workspace
// files. It keeps going after an error and reports all of them.
func Destroy(ctx context.Context, lab string, t *topology.Topology, ws *workspace.Workspace, opt Options) error {
	log := func(format string, args ...any) { fmt.Fprintf(opt.Out, format+"\n", args...) }
	if os.Geteuid() != 0 {
		return errors.New("bmbox destroy must run as root (sudo bmbox destroy)")
	}
	unlock, err := ws.Lock(lab)
	if err != nil {
		return err
	}
	defer unlock()

	st, err := ws.LoadState(lab)
	if err != nil {
		return err
	}
	names := &topology.Topology{Metadata: topology.Metadata{Name: lab}}
	var errs []error
	fail := func(err error) {
		errs = append(errs, err)
		log("    error: %v", err)
	}

	sd, err := systemd.Connect(ctx)
	if err != nil {
		fail(err)
		sd = nil
	} else {
		defer sd.Close()
	}
	rt, err := connectRuntime(ctx, destroyRuntime(ctx, lab, t, st), sd, opt)
	if err != nil {
		fail(err)
		rt = nil
	} else {
		defer rt.Close()
	}
	d, err := discover(ctx, lab, rt, sd)
	if err != nil {
		fail(err)
	}
	_, bootErr := os.Stat(filepath.Join(systemd.UnitDir, BootUnit(lab)))
	if st == nil && t == nil && len(d.nodes) == 0 && len(d.units) == 0 && len(d.bridges) == 0 && d.dhcp == "" && len(d.rules) == 0 && bootErr != nil {
		if st == nil {
			_ = ws.RemoveLab(lab) // only the lock we just created
		}
		return fmt.Errorf("nothing found for lab %q (no state in %s, no topology, nothing on the host)", lab, ws.LabDir(lab))
	}
	p := planDestroy(lab, t, st, d)

	log("==> Boot")
	if sd != nil {
		// Disable it first, so a reboot during destroy does not bring the
		// lab back half-way.
		if removed, err := sd.RemoveUnit(ctx, BootUnit(lab)); err != nil {
			fail(err)
		} else if removed {
			log("    autostart  removed %s", BootUnit(lab))
		}
	}

	log("==> BMCs")
	if sd != nil {
		for _, n := range p.nodes {
			unit := names.BMCUnit(n)
			if s := sd.State(ctx, unit); s == "inactive" || s == "unknown" {
				continue
			}
			if err := sd.Stop(ctx, unit); err != nil {
				fail(err)
				continue
			}
			log("    %-10s stopped %s", n, unit)
		}
	}

	log("==> DHCP")
	if sd != nil {
		if err := stopNetboot(ctx, sd, lab, d.dhcp); err != nil {
			fail(err)
		} else if d.dhcp != "" {
			log("    dnsmasq    stopped %s", d.dhcp)
		}
	}

	log("==> Nodes and storage")
	if rt != nil {
		for _, n := range p.nodes {
			deleted, err := rt.DeleteNode(lab, n)
			if err != nil {
				fail(err)
				continue
			}
			if deleted {
				log("    %-10s removed %s", n, names.DomainName(n))
			}
		}
		deleted, err := rt.DeleteStorage(p.pool, ownsVolume(p.nodes))
		if err != nil {
			fail(err)
		} else if deleted {
			log("    pool       deleted %s (%s)", p.pool.Name, p.pool.Path)
		}
	}

	log("==> Networks")
	for _, n := range p.networks {
		// The bridge alias, not the recorded "created" flag, proves bmbox
		// owns a bridge: it is only ever set on bridges bmbox created.
		if n.External {
			log("    %-10s kept %s (external)", n.Name, n.Bridge)
			continue
		}
		deleted, err := network.DeleteBridge(n.Bridge, lab+"/"+n.Name)
		if errors.Is(err, network.ErrNotOwned) {
			log("    %-10s kept %s (not created by bmbox)", n.Name, n.Bridge)
			continue
		}
		if err != nil {
			fail(err)
			continue
		}
		if deleted {
			log("    %-10s deleted %s", n.Name, n.Bridge)
		}
	}
	removed, err := network.NewFirewall().Remove(func(owner string) bool { return strings.HasPrefix(owner, lab+"/") })
	if err != nil {
		fail(err)
	}
	for _, o := range removed {
		log("    %-10s firewall rule removed", strings.TrimPrefix(o, lab+"/"))
	}
	for _, c := range p.sysctls {
		needed, err := otherLabNeeds(ws, lab, c.Key)
		if err != nil {
			fail(fmt.Errorf("sysctl %s: cannot verify other labs: %w", c.Key, err))
			continue
		}
		if needed {
			log("    sysctl %s kept at %s (used by another lab)", c.Key, c.New)
			continue
		}
		restored, err := network.RestoreSysctl(network.SysctlChange{Key: c.Key, Old: c.Old, New: c.New})
		if err != nil {
			fail(err)
		} else if restored {
			log("    sysctl %s restored to %s", c.Key, c.Old)
		}
	}

	if err := os.RemoveAll(filepath.Join(SerialRoot, lab)); err != nil {
		fail(err)
	}
	if len(errs) > 0 {
		log("Workspace kept at %s so destroy can be retried.", ws.LabDir(lab))
		return errors.Join(errs...)
	}
	if err := ws.RemoveLab(lab); err != nil {
		return err
	}
	log("\nLab %q destroyed.", lab)
	return nil
}

// otherLabNeeds reports whether another lab's state also changed key, in
// which case restoring it would break that lab. State read failures are
// returned because assuming no dependency is unsafe.
func otherLabNeeds(ws *workspace.Workspace, lab, key string) (bool, error) {
	labs, err := ws.Labs()
	if err != nil {
		return false, err
	}
	for _, other := range labs {
		if other == lab {
			continue
		}
		st, err := ws.LoadState(other)
		if err != nil {
			return false, fmt.Errorf("lab %q: %w", other, err)
		}
		if st == nil {
			continue
		}
		for _, c := range st.Sysctls {
			if c.Key == key {
				return true, nil
			}
		}
	}
	return false, nil
}
