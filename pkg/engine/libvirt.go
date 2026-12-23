package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/the-daonm/bmbox/pkg/bmc"
	"github.com/the-daonm/bmbox/pkg/hypervisor"
	"github.com/the-daonm/bmbox/pkg/network"
	"github.com/the-daonm/bmbox/pkg/systemd"
	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

// libvirtRuntime runs nodes as domains of the host's libvirt, with
// sushy-tools and virtualbmc BMCs as systemd units.
type libvirtRuntime struct {
	hv     *hypervisor.Client
	sd     *systemd.Manager
	opt    Options
	bmcs   *bmc.Manager // nil when the lab has no BMCs
	loader string
}

func (r *libvirtRuntime) Close() { r.hv.Close() }

// Preflight locates the BMC tools and checks every BMC port is free.
func (r *libvirtRuntime) Preflight(ctx context.Context, t *topology.Topology, nets []network.BridgeSpec) error {
	need := map[string]bool{}
	for _, n := range t.Spec.Nodes {
		if n.BMC != nil {
			need[n.BMC.Type] = true
		}
	}
	if len(need) == 0 {
		return nil
	}
	tools, err := bmc.FindTools(r.opt.SushyEmulator, r.opt.VBMC, need)
	if err != nil {
		return err
	}
	r.bmcs = bmc.NewManager(r.sd, tools)

	return checkBMCPorts(t, nets, func(node string) bool {
		return r.bmcs.State(ctx, t.BMCUnit(node)) == "active"
	})
}

func (r *libvirtRuntime) EnsureNodes(_ context.Context, t *topology.Topology, st *workspace.LabState, ws *workspace.Workspace, log logFunc) error {
	lab := t.Metadata.Name
	ver, _ := r.hv.Version()
	log("==> Libvirt %s (%s)", ver, r.opt.LibvirtURI)

	fw, err := r.hv.ResolveFirmware(t.Spec.UEFI)
	if err != nil {
		return err
	}
	r.loader = fw.Loader
	log("    firmware  loader=%s", fw.Loader)
	log("              vars=%s", fw.VarsTemplate)

	pool, err := r.hv.EnsurePool(t.PoolName(), t.Spec.Storage.Path)
	if err != nil {
		return err
	}
	st.Pool = workspace.PoolState{Name: pool.Name, Path: pool.Path}
	log("    pool      %s -> %s", pool.Name, pool.Path)

	if err := os.MkdirAll(filepath.Join(SerialRoot, lab), 0o755); err != nil {
		return fmt.Errorf("create serial socket dir: %w", err)
	}

	log("==> Nodes")
	for i := range t.Spec.Nodes {
		n := &t.Spec.Nodes[i]
		ns := workspace.NodeState{Name: n.Name, Domain: t.DomainName(n.Name), Loader: fw.Loader, SerialSocket: SerialSocket(lab, n.Name)}

		var disks []string
		for j, d := range n.Disks {
			v, err := pool.EnsureDisk(DiskVolumeName(n.Name, j), uint64(d.Size))
			if err != nil {
				return fmt.Errorf("node %s: %w", n.Name, err)
			}
			disks = append(disks, v.Path)
		}
		ns.Disks = disks

		nvram := pool.VolumePath(NVRAMVolumeName(n.Name))
		if fw.VarsData != nil {
			v, err := pool.EnsureNVRAM(NVRAMVolumeName(n.Name), fw.VarsData)
			if err != nil {
				return fmt.Errorf("node %s: %w", n.Name, err)
			}
			nvram = v.Path
		}
		ns.NVRAM = nvram
		for _, nic := range n.NICs {
			ns.MACs = append(ns.MACs, nic.MAC)
		}

		res, err := r.hv.DefineNode(NodeSpec(t, n, fw, disks, nvram))
		if err != nil {
			return fmt.Errorf("node %s: %w", n.Name, err)
		}
		ns.UUID, ns.State = res.UUID, res.State
		st.Nodes = append(st.Nodes, ns)

		action := "updated"
		switch {
		case res.Skipped:
			action = "unchanged (running)"
		case res.Created:
			action = "defined"
		}
		if res.XML != "" {
			if _, err := ws.SaveDomainXML(lab, n.Name, res.XML); err != nil {
				return err
			}
		}
		log("    %-10s %-24s %-8s %s", n.Name, ns.Domain, ns.State, action)
	}
	return nil
}

func (r *libvirtRuntime) EnsureBMCs(ctx context.Context, t *topology.Topology, st *workspace.LabState, ws *workspace.Workspace, log logFunc) error {
	if r.bmcs == nil {
		return nil
	}
	log("==> BMCs")
	var ca *bmc.CA
	for i := range t.Spec.Nodes {
		n := &t.Spec.Nodes[i]
		ns := &st.Nodes[i]
		if n.BMC == nil {
			continue
		}
		spec := BMCSpec(t, n, ns.UUID, r.loader, r.opt.LibvirtURI, ws)
		given, err := givenPassword(n, spec.Dir)
		if err != nil {
			return fmt.Errorf("node %s: %w", n.Name, err)
		}
		pw, generated, err := bmc.ResolvePassword(spec.Dir, given, ws)
		if err != nil {
			return fmt.Errorf("node %s: %w", n.Name, err)
		}
		spec.Password = pw
		if spec.TLS = n.BMC.UseTLS(); spec.TLS && ca == nil {
			if ca, err = bmc.EnsureCA(ws.CADir(), ws); err != nil {
				return err
			}
		}
		spec.CA = ca
		res, err := r.bmcs.Ensure(ctx, spec, ws)
		if err != nil {
			return fmt.Errorf("node %s: %w", n.Name, err)
		}
		ns.BMC = &workspace.BMCState{
			Type: spec.Type, Address: spec.Address, Port: spec.Port,
			Username: spec.Username, Unit: spec.Unit, Endpoint: spec.Endpoint(),
			PasswordFile: bmc.PasswordPath(spec.Dir),
		}
		if spec.TLS {
			ns.BMC.CACert = ca.CertFile
		}
		action := "running"
		if res.Started {
			action = "started"
		}
		note := ""
		if generated {
			note = " (password generated, see: sudo bmbox credentials)"
		}
		log("    %-10s %-8s %-8s %s%s", n.Name, spec.Type, action, spec.Endpoint(), note)
	}
	return nil
}

func (r *libvirtRuntime) LabNodes(lab string) ([]string, error) { return r.hv.LabNodes(lab) }

func (r *libvirtRuntime) NodeState(lab, node string) (string, error) {
	return r.hv.NodeState(domainName(lab, node))
}

func (r *libvirtRuntime) BMCState(ctx context.Context, _ string, n workspace.NodeState) string {
	if r.sd == nil {
		return ""
	}
	return r.sd.State(ctx, n.BMC.Unit)
}

func (r *libvirtRuntime) DeleteNode(lab, node string) (bool, error) {
	return r.hv.DeleteNode(lab, node, domainName(lab, node))
}

func (r *libvirtRuntime) Volumes(pool workspace.PoolState) ([]string, error) {
	return r.hv.PoolVolumes(pool.Name)
}

func (r *libvirtRuntime) DeleteVolumes(pool workspace.PoolState, names []string) error {
	return r.hv.DeleteVolumes(pool.Name, names)
}

func (r *libvirtRuntime) DeleteStorage(pool workspace.PoolState, owned func(string) bool) (bool, error) {
	return r.hv.DeletePool(pool.Name, pool.Path, owned)
}
