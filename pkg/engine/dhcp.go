package engine

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/the-daonm/bmbox/pkg/container"
	"github.com/the-daonm/bmbox/pkg/netboot"
	"github.com/the-daonm/bmbox/pkg/systemd"
	"github.com/the-daonm/bmbox/pkg/topology"
)

// dhcpHost is where a lab's dnsmasq runs: a systemd unit with the host's
// dnsmasq, or a container of the node image.
type dhcpHost interface {
	// Server prepares running dnsmasq for a topology, checking what it
	// needs. It changes nothing on the host.
	Server(t *topology.Topology, opt Options) (*netboot.Manager, error)
	// Find returns the name of the lab's dnsmasq unit or container, or "".
	Find(ctx context.Context, lab string) (string, error)
	State(ctx context.Context, name string) string
	Stop(ctx context.Context, name string) error
}

// dhcpHostOf is where the labs of a runtime have their dnsmasq, or nil when
// that cannot be reached. Both arguments may be nil.
func dhcpHostOf(rt nodeRuntime, sd *systemd.Manager) dhcpHost {
	if c, ok := rt.(*containerRuntime); ok {
		return containerDHCP{c.engine}
	}
	if sd == nil {
		return nil
	}
	return systemdDHCP{sd}
}

type systemdDHCP struct{ *systemd.Manager }

func (d systemdDHCP) Server(t *topology.Topology, opt Options) (*netboot.Manager, error) {
	tools, err := netboot.FindTools(opt.Dnsmasq, opt.IPXE, t.Spec.Netboot != nil)
	if err != nil {
		return nil, err
	}
	return netboot.NewManager(d.Manager, tools), nil
}

func (d systemdDHCP) Find(ctx context.Context, lab string) (string, error) {
	unit := (&topology.Topology{Metadata: topology.Metadata{Name: lab}}).DHCPUnit()
	found, err := d.Units(ctx, unit)
	if found[unit] == netboot.Description(lab) {
		return unit, err
	}
	return "", err
}

type containerDHCP struct{ engine *container.Engine }

// roleDnsmasq is the container.LabelRole of a lab's dnsmasq.
const roleDnsmasq = "dnsmasq"

// DHCPContainer names a lab's dnsmasq container. Lab and node names have no
// underscore, so it is never the name of a node's container.
func DHCPContainer(lab string) string { return "bmbox-" + lab + "_dnsmasq" }

func (d containerDHCP) Server(t *topology.Topology, _ Options) (*netboot.Manager, error) {
	return netboot.NewManagerWith(&dnsmasqContainer{d.engine, nodeImage(t)}, netboot.ImageIPXE), nil
}

func (d containerDHCP) Find(ctx context.Context, lab string) (string, error) {
	c, err := findDHCPContainer(ctx, d.engine, lab)
	if err != nil || c == nil {
		return "", err
	}
	return DHCPContainer(lab), nil
}

func (d containerDHCP) State(ctx context.Context, name string) string {
	switch c, err := d.engine.Inspect(ctx, name); {
	case err != nil:
		return "unknown"
	case c == nil || !c.Running:
		return "inactive"
	}
	return "active"
}

func (d containerDHCP) Stop(ctx context.Context, name string) error {
	return d.engine.Remove(ctx, name)
}

// findDHCPContainer returns the lab's dnsmasq container, nil if there is
// none, or an error if one of its name belongs to someone else.
func findDHCPContainer(ctx context.Context, e *container.Engine, lab string) (*container.Container, error) {
	name := DHCPContainer(lab)
	c, err := e.Inspect(ctx, name)
	if err != nil || c == nil {
		return nil, err
	}
	if c.Labels[container.LabelLab] != lab || c.Labels[container.LabelRole] != roleDnsmasq {
		return nil, fmt.Errorf("container %s exists but was not created by bmbox for lab %s; refusing to touch it", name, lab)
	}
	return c, nil
}

// dnsmasqContainer runs dnsmasq from the node image.
type dnsmasqContainer struct {
	engine *container.Engine
	image  string
}

func dnsmasqSpec(s netboot.Spec, image string) container.Spec {
	c := container.Spec{
		Name: s.Unit, Image: image, Writable: []string{s.Dir},
		// To bind ports 67 and 69, answer hosts that have no address yet,
		// and then drop root.
		Caps:   []string{"NET_BIND_SERVICE", "NET_RAW", "SETUID", "SETGID", "CHOWN"},
		Cmd:    []string{"dnsmasq", "--keep-in-foreground", "--conf-file=" + s.ConfigFile()},
		Labels: map[string]string{container.LabelLab: s.Lab, container.LabelRole: roleDnsmasq},
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", container.RunArgs(c)))
	c.Labels[container.LabelConfig] = fmt.Sprintf("%x", sum[:16])
	return c
}

func (d *dnsmasqContainer) Running(ctx context.Context, s netboot.Spec) bool {
	c, err := findDHCPContainer(ctx, d.engine, s.Lab)
	return err == nil && c != nil && c.Running &&
		c.Labels[container.LabelConfig] == dnsmasqSpec(s, d.image).Labels[container.LabelConfig]
}

func (d *dnsmasqContainer) Start(ctx context.Context, s netboot.Spec) error {
	c, err := findDHCPContainer(ctx, d.engine, s.Lab)
	if err != nil {
		return err
	}
	if c != nil {
		if err := d.engine.Remove(ctx, s.Unit); err != nil {
			return err
		}
	}
	return d.engine.Run(ctx, dnsmasqSpec(s, d.image))
}

func (d *dnsmasqContainer) Diagnose(ctx context.Context, s netboot.Spec) string {
	return fmt.Sprintf("see: %s logs %s\n%s", d.engine, s.Unit, d.engine.Logs(ctx, s.Unit))
}
