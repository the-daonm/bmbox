package engine

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/the-daonm/bmbox/pkg/container"
	"github.com/the-daonm/bmbox/pkg/node"
	"github.com/the-daonm/bmbox/pkg/topology"
)

func TestNodeConfigForContainers(t *testing.T) {
	topo, err := topology.Parse([]byte(`
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: lab1}
spec:
  runtime: container
  networks: [{name: pxe, mtu: 9000}]
  nodes: [{name: a, nics: [{network: pxe}], bmc: {}}]
`))
	if err != nil {
		t.Fatal(err)
	}
	c := NodeConfig(topo, &topo.Spec.Nodes[0], "/ws/bmc/a")
	if c.Disks[0].Path != "/var/lib/bmbox/disks/lab1/a-disk0.qcow2" || c.NICs[0].Bridge != "bmb-lab1-pxe" || c.NICs[0].MTU != 9000 {
		t.Errorf("config = %+v", c)
	}
	if c.BMC.CertFile != "/ws/bmc/a/tls.crt" || c.BMC.Username != "admin" {
		t.Errorf("bmc = %+v", c.BMC)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-8[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(c.UUID) || c.UUID != nodeUUID("lab1", "a") {
		t.Errorf("uuid = %s", c.UUID)
	}
	if !ownsVolume([]string{"a"})(filepath.Base(c.StateFile)) {
		t.Error("destroy would leave the BMC state file behind")
	}
}

func TestDiskSizeChangeIsRefused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d.qcow2")
	h := make([]byte, 32)
	copy(h, "QFI\xfb")
	h[28] = 0x40 // 1 GiB, big endian
	os.WriteFile(p, h, 0o600)
	if err := checkDiskSizes(node.Config{Disks: []node.Disk{{Path: p, Size: 1 << 30}, {Path: p + ".missing", Size: 1}}}); err != nil {
		t.Error(err)
	}
	if err := checkDiskSizes(node.Config{Disks: []node.Disk{{Path: p, Size: 2 << 30}}}); err == nil {
		t.Error("a different size must be refused")
	}
}

func TestContainerIsNotPrivileged(t *testing.T) {
	args := strings.Join(container.RunArgs(container.Spec{Name: "n", Image: "img", ReadOnly: []string{"/ro"}, Cmd: []string{"x"}}), " ")
	if strings.Contains(args, "--privileged") || !strings.Contains(args, "--cap-drop ALL") ||
		!strings.Contains(args, "target=/ro,readonly") || !strings.HasSuffix(args, " img x") {
		t.Errorf("args = %s", args)
	}
}
