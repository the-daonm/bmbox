package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/the-daonm/bmbox/pkg/bmc"
	"github.com/the-daonm/bmbox/pkg/container"
	"github.com/the-daonm/bmbox/pkg/network"
	"github.com/the-daonm/bmbox/pkg/node"
	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

// containerRuntime runs each node as a container holding the node agent (see
// pkg/node), which is both the node's QEMU and its BMC.
type containerRuntime struct {
	engine *container.Engine
	ctx    context.Context
}

// ControlSocket is the host's access to a node's agent.
func ControlSocket(lab, node string) string {
	return filepath.Join(SerialRoot, lab, node+".ctl.sock")
}

// connectContainers connects to the engine a lab was created with, or the
// default for a new one.
func connectContainers(ctx context.Context, recorded string) (nodeRuntime, error) {
	e, err := container.Find(recorded)
	if err != nil {
		return nil, err
	}
	if _, err := e.Version(ctx); err != nil {
		return nil, err
	}
	return &containerRuntime{engine: e, ctx: ctx}, nil
}

func (r *containerRuntime) Close() {}

func (r *containerRuntime) Preflight(ctx context.Context, t *topology.Topology, nets []network.BridgeSpec) error {
	for _, dev := range nodeDevices() {
		if _, err := os.Stat(dev); err != nil {
			return fmt.Errorf("nodes need %s: %w", dev, err)
		}
	}
	for _, n := range t.Spec.Nodes {
		if _, err := r.container(ctx, t.Metadata.Name, n.Name); err != nil {
			return err
		}
	}
	if _, err := passthroughDevices("/", t); err != nil {
		return err
	}
	return checkBMCPorts(t, nets, func(node string) bool {
		c, err := r.container(ctx, t.Metadata.Name, node)
		return err == nil && c != nil && c.Running
	})
}

// container returns a node's container, nil if there is none, or an error if
// one of its name belongs to someone else.
func (r *containerRuntime) container(ctx context.Context, lab, node string) (*container.Container, error) {
	name := domainName(lab, node)
	c, err := r.engine.Inspect(ctx, name)
	if err != nil || c == nil {
		return nil, err
	}
	if c.Labels[container.LabelLab] != lab || c.Labels[container.LabelNode] != node {
		return nil, fmt.Errorf("container %s exists but was not created by bmbox for %s/%s; refusing to touch it", name, lab, node)
	}
	return c, nil
}

// nodeCaps is what a node needs besides the capabilities every container has:
// some tools only know the standard ports of BMCs, 623 and 443.
func nodeCaps(b *node.BMCConfig) []string {
	if b != nil && b.Port < 1024 {
		return []string{"NET_BIND_SERVICE"}
	}
	return nil
}

func nodeDevices() []string { return []string{"/dev/kvm", "/dev/net/tun"} }

// NodeConfig maps a topology node onto the agent's configuration.
func NodeConfig(t *topology.Topology, n *topology.Node, bmcDir string) node.Config {
	lab, dir := t.Metadata.Name, t.Spec.Storage.Path
	c := node.Config{
		Lab: lab, Node: n.Name, UUID: nodeUUID(lab, n.Name),
		CPUs: n.CPUs, MemoryBytes: uint64(n.Memory), Boot: n.Boot,
		NVRAM:        filepath.Join(dir, NVRAMVolumeName(n.Name)),
		StateFile:    filepath.Join(dir, StateVolumeName(n.Name)),
		SerialSocket: SerialSocket(lab, n.Name), SerialLog: SerialLog(lab, n.Name),
		ControlSocket: ControlSocket(lab, n.Name),
	}
	for i, d := range n.Disks {
		c.Disks = append(c.Disks, node.Disk{Path: filepath.Join(dir, DiskVolumeName(n.Name, i)), Size: uint64(d.Size)})
	}
	for _, nic := range n.NICs {
		nw := t.Network(nic.Network)
		c.NICs = append(c.NICs, node.NIC{MAC: nic.MAC, Bridge: nw.Bridge, MTU: nw.MTU})
	}
	for _, g := range n.GPUs {
		if g.Address != "" {
			c.Passthrough = append(c.Passthrough, g.Address)
			continue
		}
		vendor, device, _ := strings.Cut(strings.ToLower(g.PCIID), ":")
		for range g.Count {
			c.GPUs = append(c.GPUs, node.GPU{Model: g.Model, VendorID: vendor, DeviceID: device, MemoryBytes: uint64(g.Memory)})
		}
	}
	if b := n.BMC; b != nil {
		c.BMC = &node.BMCConfig{Type: b.Type, Address: b.Address, Port: b.Port, Username: b.Username, PasswordFile: bmc.PasswordPath(bmcDir)}
		if b.UseTLS() {
			c.BMC.CertFile, c.BMC.KeyFile = bmc.CertPaths(bmcDir)
		}
		if b.Type == topology.BMCRedfish {
			c.Media = filepath.Join(dir, MediaVolumeNames(n.Name)[0])
		}
	}
	return c
}

// nodeUUID is stable like the generated MACs, so a node keeps its identity
// when the lab is created again.
func nodeUUID(lab, node string) string {
	u := sha256.Sum256([]byte("uuid/" + lab + "/" + node))
	u[6], u[8] = u[6]&0x0f|0x80, u[8]&0x3f|0x80 // version 8, RFC 9562
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

// EnsureNodes builds the image and prepares the directories. The containers
// serve the BMCs, so EnsureBMCs creates them, after DHCP is up.
func (r *containerRuntime) EnsureNodes(ctx context.Context, t *topology.Topology, st *workspace.LabState, ws *workspace.Workspace, log logFunc) error {
	lab := t.Metadata.Name
	ver, err := r.engine.Version(ctx)
	if err != nil {
		return err
	}
	log("==> Containers (%s)", ver)
	st.ContainerEngine = r.engine.String()
	image := nodeImage(t)
	log("    image     %s", image)
	if err := r.engine.EnsureImage(ctx, image, log); err != nil {
		return fmt.Errorf("node image: %w", err)
	}
	st.Pool = workspace.PoolState{Name: t.PoolName(), Path: t.Spec.Storage.Path}
	log("    storage   %s", st.Pool.Path)
	if err := os.MkdirAll(st.Pool.Path, 0o700); err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(SerialRoot, lab), 0o755)
}

func nodeImage(t *topology.Topology) string {
	if t.Spec.Image != "" {
		return t.Spec.Image
	}
	return container.DefaultImage()
}

func (r *containerRuntime) EnsureBMCs(ctx context.Context, t *topology.Topology, st *workspace.LabState, ws *workspace.Workspace, log logFunc) error {
	lab := t.Metadata.Name
	bin, digest, err := selfBinary()
	if err != nil {
		return err
	}
	prev, _ := ws.LoadState(lab)
	log("==> Nodes")
	gpuDevices, err := passthroughDevices("/", t)
	if err != nil {
		return err
	}
	newPrivileges := r.engine.NeedsNewPrivileges(ctx)
	var ca *bmc.CA
	for i := range t.Spec.Nodes {
		n := &t.Spec.Nodes[i]
		name := t.DomainName(n.Name)
		fail := func(err error) error { return fmt.Errorf("node %s: %w", n.Name, err) }
		bmcDir := ws.BMCDir(lab, n.Name)
		cfg := NodeConfig(t, n, bmcDir)
		if err := checkDiskSizes(cfg); err != nil {
			return fail(err)
		}

		note := ""
		var bs *workspace.BMCState
		if n.BMC != nil {
			given, err := givenPassword(n, bmcDir)
			if err != nil {
				return fail(err)
			}
			_, generated, err := bmc.ResolvePassword(bmcDir, given, ws)
			if err != nil {
				return fail(err)
			}
			if generated {
				note = " (password generated, see: sudo bmbox credentials)"
			}
			spec := BMCSpec(t, n, cfg.UUID, "", "", ws)
			spec.TLS = n.BMC.UseTLS()
			bs = &workspace.BMCState{Type: spec.Type, Address: spec.Address, Port: spec.Port,
				Username: spec.Username, Endpoint: spec.Endpoint(), PasswordFile: bmc.PasswordPath(bmcDir)}
			if spec.TLS {
				if ca == nil {
					if ca, err = bmc.EnsureCA(ws.CADir(), ws); err != nil {
						return err
					}
				}
				if err := bmc.EnsureCert(bmcDir, spec.Address, ca, ws); err != nil {
					return fail(err)
				}
				bs.CACert = ca.CertFile
			}
		}

		raw, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return err
		}
		dir := filepath.Join(ws.LabDir(lab), "nodes", n.Name)
		cfgFile := filepath.Join(dir, "node.json")
		spec := container.Spec{
			Name: name, Image: nodeImage(t), Devices: nodeDevices(), Caps: nodeCaps(cfg.BMC),
			ReadOnly: []string{bin, dir}, Writable: []string{t.Spec.Storage.Path, filepath.Join(SerialRoot, lab)},
			Cmd:           []string{bin, "node-agent", cfgFile},
			NewPrivileges: newPrivileges,
		}
		if n.BMC != nil {
			spec.ReadOnly = append(spec.ReadOnly, bmcDir)
		}
		if _, err := os.Stat("/dev/vhost-net"); err == nil {
			spec.Devices = append(spec.Devices, "/dev/vhost-net")
		}
		if devices := gpuDevices[n.Name]; len(devices) > 0 {
			spec.Devices = append(spec.Devices, devices...)
			spec.LockMemory = true
		}
		spec.Labels = map[string]string{container.LabelLab: lab, container.LabelNode: n.Name}
		sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%q", digest, raw, container.RunArgs(spec)))
		spec.Labels[container.LabelConfig] = fmt.Sprintf("%x", sum[:16])

		ns := workspace.NodeState{Name: n.Name, Domain: name, UUID: cfg.UUID, NVRAM: cfg.NVRAM, SerialSocket: cfg.SerialSocket, BMC: bs}
		for _, d := range cfg.Disks {
			ns.Disks = append(ns.Disks, d.Path)
		}
		for _, nic := range n.NICs {
			ns.MACs = append(ns.MACs, nic.MAC)
		}

		action, err := r.ensureContainer(ctx, lab, n.Name, spec, func() error { return ws.WriteFile(cfgFile, raw) })
		if err != nil {
			return fail(err)
		}
		if action == actionBusy {
			// It still runs with, and listens as, the previous topology says.
			if p := findNode(prev, n.Name); p != nil {
				ns = *p
			}
		}
		if ns.State, err = r.NodeState(lab, n.Name); err != nil {
			return fail(err)
		}
		st.Nodes = append(st.Nodes, ns)
		endpoint := ""
		if ns.BMC != nil {
			endpoint = ns.BMC.Endpoint
		}
		log("    %-10s %-24s %-8s %s %s%s", n.Name, name, ns.State, action, endpoint, note)
	}
	return nil
}

const (
	actionOK      = "running"
	actionCreated = "started"
	actionUpdated = "updated"
	actionBusy    = "unchanged (powered on; power it off and run up again to apply the topology)"
)

// ensureContainer converges a node's container. One whose node is powered on
// is left alone, as replacing it would cut the power.
func (r *containerRuntime) ensureContainer(ctx context.Context, lab, nodeName string, spec container.Spec, writeConfig func() error) (string, error) {
	c, err := r.container(ctx, lab, nodeName)
	if err != nil {
		return "", err
	}
	action := actionCreated
	if c != nil {
		same := c.Labels[container.LabelConfig] == spec.Labels[container.LabelConfig]
		if c.Running && same {
			return actionOK, r.waitReady(ctx, lab, nodeName, spec.Name)
		}
		if c.Running {
			power, err := r.NodeState(lab, nodeName)
			if err != nil {
				return "", err
			}
			if power == node.PowerOn {
				return actionBusy, nil
			}
		}
		if same {
			if err := r.engine.Start(ctx, spec.Name); err != nil {
				return "", err
			}
			return actionCreated, r.waitReady(ctx, lab, nodeName, spec.Name)
		}
		if err := r.engine.Remove(ctx, spec.Name); err != nil {
			return "", err
		}
		action = actionUpdated
	}
	if err := writeConfig(); err != nil {
		return "", err
	}
	if err := r.engine.Run(ctx, spec); err != nil {
		return "", err
	}
	return action, r.waitReady(ctx, lab, nodeName, spec.Name)
}

func (r *containerRuntime) waitReady(ctx context.Context, lab, nodeName, name string) error {
	client := node.NewClient(ControlSocket(lab, nodeName))
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, err := client.Status(ctx)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("container %s did not become ready: %w\n%s", name, err, r.engine.Logs(ctx, name))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func findNode(st *workspace.LabState, name string) *workspace.NodeState {
	if st != nil {
		for i := range st.Nodes {
			if st.Nodes[i].Name == name {
				return &st.Nodes[i]
			}
		}
	}
	return nil
}

// checkDiskSizes refuses a disk whose size changed, like the libvirt
// runtime: resizing it could lose what is installed.
func checkDiskSizes(c node.Config) error {
	for _, d := range c.Disks {
		got, err := qcow2Size(d.Path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if got != d.Size {
			return fmt.Errorf("disk %s exists with %d bytes but topology asks for %d; destroy the lab to resize", d.Path, got, d.Size)
		}
	}
	return nil
}

// qcow2Size reads the virtual size from a qcow2 header.
func qcow2Size(path string) (uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := make([]byte, 32)
	if _, err := io.ReadFull(f, h); err != nil || !bytes.Equal(h[:4], []byte("QFI\xfb")) {
		return 0, fmt.Errorf("%s is not a qcow2 image", path)
	}
	var size uint64
	for _, b := range h[24:32] {
		size = size<<8 | uint64(b)
	}
	return size, nil
}

// selfBinary is the running bmbox, which containers mount, and its digest,
// so nodes move to a new version when it is installed.
func selfBinary() (path, digest string, err error) {
	if path, err = os.Executable(); err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "", "", fmt.Errorf("locate the bmbox binary: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", "", err
	}
	return path, fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (r *containerRuntime) LabNodes(lab string) ([]string, error) {
	return r.engine.LabNodes(r.ctx, lab)
}

// NodeState is "absent" without a container, "stopped" when it does not run,
// else the power state the agent reports.
func (r *containerRuntime) NodeState(lab, nodeName string) (string, error) {
	c, err := r.container(r.ctx, lab, nodeName)
	switch {
	case err != nil:
		return "", err
	case c == nil:
		return "absent", nil
	case !c.Running:
		return "stopped", nil
	}
	s, err := node.NewClient(ControlSocket(lab, nodeName)).Status(r.ctx)
	return s.Power, err
}

func (r *containerRuntime) BMCState(_ context.Context, lab string, n workspace.NodeState) string {
	switch s, err := r.NodeState(lab, n.Name); {
	case err != nil:
		return "failed"
	case s == node.PowerOn || s == node.PowerOff:
		return "active" // the agent that answered serves the BMC
	default:
		return "inactive"
	}
}

func (r *containerRuntime) DeleteNode(lab, nodeName string) (bool, error) {
	c, err := r.container(r.ctx, lab, nodeName)
	if err != nil || c == nil {
		return false, err
	}
	return true, r.engine.Remove(r.ctx, domainName(lab, nodeName))
}

func (r *containerRuntime) Volumes(pool workspace.PoolState) ([]string, error) {
	entries, err := os.ReadDir(pool.Path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, err
}

func (r *containerRuntime) DeleteVolumes(pool workspace.PoolState, names []string) error {
	var errs []error
	for _, n := range names {
		if err := os.Remove(filepath.Join(pool.Path, n)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (r *containerRuntime) DeleteStorage(pool workspace.PoolState, owned func(string) bool) (bool, error) {
	if _, err := os.Stat(pool.Path); os.IsNotExist(err) {
		return false, nil
	}
	vols, err := r.Volumes(pool)
	if err != nil {
		return false, err
	}
	var mine, left []string
	for _, v := range vols {
		if owned(v) {
			mine = append(mine, v)
		} else {
			left = append(left, v)
		}
	}
	if err := r.DeleteVolumes(pool, mine); err != nil {
		return false, err
	}
	if len(left) > 0 {
		return false, fmt.Errorf("keeping %s: it still holds files bmbox did not create: %s", pool.Path, strings.Join(left, ", "))
	}
	return true, os.Remove(pool.Path)
}
