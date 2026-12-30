package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/the-daonm/bmbox/pkg/container"
	"github.com/the-daonm/bmbox/pkg/pci"
	"github.com/the-daonm/bmbox/pkg/pci/pcitest"
	"github.com/the-daonm/bmbox/pkg/topology"
)

func TestPassthroughDevices(t *testing.T) {
	dev := func(address, class, driver, group string) pcitest.Device {
		return pcitest.Device{Address: address, Vendor: "10de", ID: "2331", Class: class, Driver: driver, Group: group}
	}
	h := pcitest.Host(t, []string{"dev/vfio/vfio", "dev/vfio/7", "dev/vfio/8", "dev/vfio/9"},
		dev("0000:41:00.0", "030200", "vfio-pci", "7"), dev("0000:41:00.1", "040300", "vfio-pci", "7"),
		dev("0000:42:00.0", "030200", "vfio-pci", "8"), dev("0000:43:00.0", "030200", "vfio-pci", "8"),
		dev("0000:44:00.0", "030200", "vfio-pci", "9"), dev("0000:44:00.1", "040300", "snd_hda_intel", "9"),
		dev("0000:45:00.0", "030200", "nvidia", "10"), dev("0000:46:00.0", "030200", "vfio-pci", ""),
		dev("0000:47:00.0", "030200", "vfio-pci", "11"), dev("0000:48:00.0", "020000", "vfio-pci", "12"),
	)
	lab := func(nodes ...[]string) *topology.Topology {
		topo := &topology.Topology{}
		for i, addresses := range nodes {
			n := topology.Node{Name: string(rune('a' + i)), GPUs: []topology.GPU{{Model: "made up", Count: 1}}}
			for _, a := range addresses {
				n.GPUs = append(n.GPUs, topology.GPU{Address: a})
			}
			topo.Spec.Nodes = append(topo.Spec.Nodes, n)
		}
		return topo
	}
	for _, c := range []struct {
		topo *topology.Topology
		want map[string]string // node -> devices below /dev/vfio
		err  string
	}{
		{lab(nil), nil, ""},
		{lab([]string{"0000:41:00.0"}, nil), map[string]string{"a": "vfio 7"}, ""},
		{lab([]string{"0000:41:00.0", "0000:42:00.0", "0000:43:00.0"}), map[string]string{"a": "vfio 7 8"}, ""},
		{lab([]string{"0000:41:00.0"}, []string{"0000:42:00.0"}), map[string]string{"a": "vfio 7", "b": "vfio 8"}, ""},
		{lab([]string{"0000:42:00.0"}, []string{"0000:43:00.0"}), nil, "node b: GPU 0000:43:00.0: shares IOMMU group 8 with a GPU of node a"},
		{lab([]string{"0000:44:00.0"}), nil, "not bound to vfio-pci: 0000:44:00.1"},
		{lab([]string{"0000:45:00.0"}), nil, "not bound to vfio-pci: 0000:45:00.0"},
		{lab([]string{"0000:46:00.0"}), nil, "IOMMU is off"},
		{lab([]string{"0000:47:00.0"}), nil, "dev/vfio/11"},
		{lab([]string{"0000:48:00.0"}), nil, "no such GPU"}, // a NIC
		{lab([]string{"0000:99:00.0"}), nil, "no such GPU"},
	} {
		got, err := passthroughDevices(h, c.topo)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("error %v, want %q", err, c.err)
			}
			continue
		}
		if err != nil || len(got) != len(c.want) {
			t.Errorf("devices %v, %v, want %v", got, err, c.want)
		}
		for n, want := range c.want {
			var paths []string
			for _, d := range strings.Fields(want) {
				paths = append(paths, h.Path("/dev/vfio/"+d))
			}
			if !slices.Equal(got[n], paths) {
				t.Errorf("node %s: %v, want %v", n, got[n], paths)
			}
		}
	}

	// Labs without real GPUs do not look for any.
	if _, err := passthroughDevices(pci.Host(filepath.Join(os.DevNull, "x")), lab(nil)); err != nil {
		t.Error(err)
	}
}

func TestOnlyHostGPUsLiftTheMemoryLimit(t *testing.T) {
	for _, lock := range []bool{false, true} {
		args := container.RunArgs(container.Spec{Name: "n", LockMemory: lock})
		if slices.Contains(args, "memlock=-1:-1") != lock {
			t.Errorf("LockMemory %v: %v", lock, args)
		}
	}
}
