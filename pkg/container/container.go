// Package container drives Docker or Podman through their command line,
// which is the same for everything bmbox needs.
package container

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/the-daonm/bmbox/pkg/logging"
)

// EnvEngine names the engine to use, a program name or path.
const EnvEngine = "BMBOX_CONTAINER_ENGINE"

// Labels mark containers as created by bmbox, and for what.
const (
	LabelLab    = "io.bmbox.lab"
	LabelNode   = "io.bmbox.node"
	LabelRole   = "io.bmbox.role"   // of a container that is not a node
	LabelConfig = "io.bmbox.config" // digest of what the container was created from
)

//go:embed Dockerfile
var dockerfile []byte

// published is the node image of a release, with its digest, so that nobody
// can change what a release runs. Set when linking (NODE_IMAGE in the
// Makefile); empty in other builds, which never ask a registry for it.
var published string

// DefaultImage is the node image's local name, whether it was pulled or built
// from the Dockerfile in this binary. The tag is a digest of both: another
// Dockerfile or another published image is another image.
func DefaultImage() string {
	sum := sha256.Sum256(append(bytes.Clone(dockerfile), published...))
	return fmt.Sprintf("localhost/bmbox-node:%x", sum[:6])
}

type Engine struct{ bin string }

// Find returns the container engine: the one a lab was created with if it is
// known, else $BMBOX_CONTAINER_ENGINE, else docker, else podman.
func Find(recorded string) (*Engine, error) {
	names := []string{"docker", "podman"}
	if v := os.Getenv(EnvEngine); v != "" {
		names = []string{v}
	}
	if recorded != "" {
		names = []string{recorded}
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return &Engine{bin: p}, nil
		}
	}
	return nil, fmt.Errorf("container runtime needs %s: not found (install it, or set %s)", strings.Join(names, " or "), EnvEngine)
}

func (e *Engine) String() string { return e.bin }

func (e *Engine) run(ctx context.Context, stdin []byte, args ...string) (string, error) {
	logging.Debugf("container: %s %s", e.bin, strings.Join(args, " "))
	cmd := exec.CommandContext(ctx, e.bin, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s %s: %s", e.bin, args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// Version checks the engine answers and returns its version.
func (e *Engine) Version(ctx context.Context) (string, error) {
	// Info reaches Docker's daemon; Podman has none and answers itself.
	if _, err := e.run(ctx, nil, "info"); err != nil {
		return "", err
	}
	return e.run(ctx, nil, "--version")
}

// NeedsNewPrivileges reports whether QEMU only works without
// no-new-privileges: Podman with AppArmor then gives processes a mixed
// profile that may not signal itself, and QEMU signals its own threads. Of
// the two, AppArmor protects more, as a node is root with few capabilities
// already. Docker has no such field and answers with an error.
func (e *Engine) NeedsNewPrivileges(ctx context.Context) bool {
	out, err := e.run(ctx, nil, "info", "--format", "{{.Host.Security.AppArmorEnabled}}")
	return err == nil && out == "true"
}

// EnsureImage makes the image present. DefaultImage is pulled if this is a
// release, and built if that fails or it is not; any other image is pulled.
func (e *Engine) EnsureImage(ctx context.Context, image string, log func(format string, args ...any)) error {
	if _, err := e.run(ctx, nil, "image", "inspect", image); err == nil {
		return nil
	}
	if image != DefaultImage() {
		log("    image     pulling %s", image)
		_, err := e.run(ctx, nil, "pull", image)
		return err
	}
	if published != "" {
		log("    image     pulling %s", published)
		_, err := e.run(ctx, nil, "pull", published)
		if err == nil {
			_, err = e.run(ctx, nil, "tag", published, image)
		}
		if err == nil || ctx.Err() != nil {
			return err
		}
		log("    image     %v", err)
	}
	log("    image     building it, this takes a few minutes")
	_, err := e.run(ctx, dockerfile, "build", "-t", image, "-")
	return err
}

// Container is an existing container.
type Container struct {
	Running bool
	Labels  map[string]string
}

// Inspect returns a container, or nil when there is none of that name.
func (e *Engine) Inspect(ctx context.Context, name string) (*Container, error) {
	// ps, not inspect: a missing container is an empty list, not an error
	// to be told apart from a daemon that does not answer.
	ids, err := e.run(ctx, nil, "ps", "-aq", "--no-trunc", "--filter", "name=^/?"+name+"$")
	if err != nil || ids == "" {
		return nil, err
	}
	out, err := e.run(ctx, nil, "inspect", "--type", "container", ids)
	if err != nil {
		return nil, err
	}
	var docs []struct {
		State  struct{ Running bool }
		Config struct{ Labels map[string]string }
	}
	if err := json.Unmarshal([]byte(out), &docs); err != nil || len(docs) != 1 {
		return nil, fmt.Errorf("unexpected output of %s inspect %s", e.bin, name)
	}
	return &Container{Running: docs[0].State.Running, Labels: docs[0].Config.Labels}, nil
}

// LabNodes lists the nodes that have a container of the lab.
func (e *Engine) LabNodes(ctx context.Context, lab string) ([]string, error) {
	ids, err := e.run(ctx, nil, "ps", "-aq", "--filter", "label="+LabelLab+"="+lab)
	if err != nil || ids == "" {
		return nil, err
	}
	out, err := e.run(ctx, nil, append([]string{"inspect", "--type", "container"}, strings.Fields(ids)...)...)
	if err != nil {
		return nil, err
	}
	var docs []struct {
		Config struct{ Labels map[string]string }
	}
	if err := json.Unmarshal([]byte(out), &docs); err != nil {
		return nil, fmt.Errorf("unexpected output of %s inspect: %w", e.bin, err)
	}
	var nodes []string
	for _, d := range docs {
		if n := d.Config.Labels[LabelNode]; n != "" {
			nodes = append(nodes, n)
		}
	}
	return nodes, nil
}

// Spec is a container of a lab: a node or its dnsmasq.
type Spec struct {
	Name     string
	Image    string
	Labels   map[string]string
	Devices  []string
	Caps     []string // capabilities besides those every container has
	ReadOnly []string // host paths mounted read-only at the same path
	Writable []string // host paths mounted at the same path
	Cmd      []string
	// LockMemory lifts the limit on locked memory: VFIO locks all of the
	// memory of a node that has a device of the host.
	LockMemory bool
	// NewPrivileges leaves out no-new-privileges, see
	// Engine.NeedsNewPrivileges.
	NewPrivileges bool
}

// RunArgs renders the command line that creates the container. It shares the
// host's network, to reach the lab bridges, and otherwise has only the
// devices and paths it needs.
func RunArgs(s Spec) []string {
	args := []string{"run", "-d", "--name", s.Name, "--network", "host",
		// Not "always": after a reboot the lab's boot unit starts it, once
		// the bridges are back, and only if the topology wants that.
		"--restart", "on-failure", "--stop-timeout", "30",
		"--cap-drop", "ALL", "--cap-add", "NET_ADMIN",
		// With BMBOX_HOME the config belongs to the invoking user, not root.
		"--cap-add", "DAC_OVERRIDE",
		"--security-opt", "label=disable",
		"--read-only", "--tmpfs", "/tmp"}
	if !s.NewPrivileges {
		args = append(args, "--security-opt", "no-new-privileges")
	}
	for _, c := range s.Caps {
		args = append(args, "--cap-add", c)
	}
	for _, k := range []string{LabelLab, LabelNode, LabelRole, LabelConfig} {
		if v := s.Labels[k]; v != "" {
			args = append(args, "--label", k+"="+v)
		}
	}
	if s.LockMemory {
		args = append(args, "--ulimit", "memlock=-1:-1")
	}
	for _, d := range s.Devices {
		args = append(args, "--device", d)
	}
	for _, p := range s.ReadOnly {
		args = append(args, "--mount", "type=bind,source="+p+",target="+p+",readonly")
	}
	for _, p := range s.Writable {
		args = append(args, "--mount", "type=bind,source="+p+",target="+p)
	}
	return append(append(args, s.Image), s.Cmd...)
}

func (e *Engine) Run(ctx context.Context, s Spec) error {
	_, err := e.run(ctx, nil, RunArgs(s)...)
	return err
}

func (e *Engine) Start(ctx context.Context, name string) error {
	_, err := e.run(ctx, nil, "start", name)
	return err
}

// Remove stops a container, letting the node power off, and deletes it.
func (e *Engine) Remove(ctx context.Context, name string) error {
	_, stopErr := e.run(ctx, nil, "stop", name)
	_, err := e.run(ctx, nil, "rm", "-f", name)
	if err != nil {
		return errors.Join(stopErr, err)
	}
	return nil
}

// Logs returns the last lines a container printed.
func (e *Engine) Logs(ctx context.Context, name string) string {
	out, err := exec.CommandContext(ctx, e.bin, "logs", "--tail", "5", name).CombinedOutput()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
