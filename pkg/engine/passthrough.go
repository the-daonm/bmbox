package engine

import (
	"fmt"
	"os"
	"strings"

	"github.com/the-daonm/bmbox/pkg/pci"
	"github.com/the-daonm/bmbox/pkg/topology"
)

// passthroughDevices returns the device files each node needs for the GPUs of
// the host it gets, or why it cannot have them. bmbox does not take a GPU from
// the host: it must already have the vfio-pci driver.
func passthroughDevices(h pci.Host, t *topology.Topology) (map[string][]string, error) {
	out := map[string][]string{}
	owners := map[string]string{} // IOMMU group -> node
	var gpus []pci.GPU
	for _, n := range t.Spec.Nodes {
		for _, want := range n.GPUs {
			if want.Address == "" {
				continue
			}
			if gpus == nil {
				var err error
				if gpus, err = h.GPUs(); err != nil {
					return nil, err
				}
			}
			fail := func(format string, args ...any) error {
				return fmt.Errorf("node %s: GPU %s: %s (see: bmbox doctor)", n.Name, want.Address, fmt.Sprintf(format, args...))
			}
			g := findGPU(gpus, want.Address)
			if g == nil {
				return nil, fail("this host has no such GPU")
			}
			if g.Group == "" {
				return nil, fail("the IOMMU is off")
			}
			if bind := g.NeedVFIO(); len(bind) > 0 {
				return nil, fail("not bound to %s: %s", pci.VFIO, strings.Join(bind, ", "))
			}
			// A group belongs to one process, so to one node.
			group := h.Path("/dev/vfio/" + g.Group)
			switch owner, taken := owners[g.Group]; {
			case taken && owner != n.Name:
				return nil, fail("shares IOMMU group %s with a GPU of node %s", g.Group, owner)
			case taken:
				continue // already in the list
			}
			owners[g.Group] = n.Name
			if len(out[n.Name]) == 0 {
				out[n.Name] = []string{h.Path("/dev/vfio/vfio")}
			}
			out[n.Name] = append(out[n.Name], group)
			for _, dev := range out[n.Name] {
				if _, err := os.Stat(dev); err != nil {
					return nil, fail("%v", err)
				}
			}
		}
	}
	return out, nil
}

func findGPU(gpus []pci.GPU, address string) *pci.GPU {
	for i := range gpus {
		if gpus[i].Address == address {
			return &gpus[i]
		}
	}
	return nil
}
