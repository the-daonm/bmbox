package doctor

import (
	"fmt"
	"strings"

	"github.com/the-daonm/bmbox/pkg/pci"
)

// checkGPUs says what each GPU of the host needs before a node could have it.
// Labs run without, so nothing here is worse than Info.
func checkGPUs(h pci.Host) []Check {
	gpus, err := h.GPUs()
	if err != nil {
		return []Check{{Name: "gpu", Status: Info, Detail: err.Error()}}
	}
	if len(gpus) == 0 {
		return []Check{{Name: "gpu", Status: OK, Detail: "none on this host"}}
	}
	cs := []Check{checkIOMMU(h)}
	if !h.HasVFIO() {
		cs = append(cs, Check{Name: pci.VFIO, Status: Info, Detail: "the running kernel has no " + pci.VFIO + " driver (needed for GPU passthrough)",
			Fix: "install the kernel's extra modules, or reboot if the kernel was just updated"})
	}
	for _, g := range gpus {
		cs = append(cs, checkGPU(g))
	}
	return cs
}

func checkIOMMU(h pci.Host) Check {
	c := Check{Name: "iommu", Status: Info}
	if n := h.IOMMUGroups(); n > 0 {
		c.Status, c.Detail = OK, fmt.Sprintf("on, %d groups", n)
		return c
	}
	const needed = " (needed for GPU passthrough)"
	switch h.IOMMUTable() {
	case "DMAR":
		c.Detail = "the kernel does not use the IOMMU" + needed
		c.Fix = "add intel_iommu=on to the kernel command line and reboot"
	case "IVRS":
		c.Detail = "the kernel does not use the IOMMU" + needed
		c.Fix = "remove amd_iommu=off or iommu=off from the kernel command line and reboot"
	default:
		c.Detail = "the firmware reports no IOMMU" + needed
		c.Fix = "enable VT-d (Intel) or AMD-Vi/IOMMU (AMD) in the firmware; a virtual machine needs a virtual IOMMU"
	}
	return c
}

func checkGPU(g pci.GPU) Check {
	c := Check{Name: "gpu " + g.Address, Status: Info}
	facts := []string{strings.TrimSpace(pci.Vendors[g.Vendor] + " " + describe(g.Device))}
	if g.Group == "" {
		c.Detail = strings.Join(append(facts, "no IOMMU group"), ", ")
		return c // the iommu check has the fix
	}
	group := "IOMMU group " + g.Group
	bind := []string{}
	if g.Driver != pci.VFIO {
		bind = append(bind, g.Address)
	}
	var peers, foreign []string
	for _, p := range g.Peers {
		peers = append(peers, p.Address+" ("+describe(p)+")")
		if !g.SameCard(p) {
			foreign = append(foreign, p.Address)
		}
		// VFIO takes a group whose other devices have no driver.
		if p.Driver != pci.VFIO && p.Driver != "" {
			bind = append(bind, p.Address)
		}
	}
	if len(peers) > 0 {
		group += " with " + strings.Join(peers, ", ")
	}
	facts = append(facts, group)
	if g.BootVGA {
		facts = append(facts, "the host's console is on it")
	}
	if len(bind) == 0 {
		c.Status, c.Detail = OK, strings.Join(append(facts, "ready for passthrough"), ", ")
		return c
	}
	c.Detail = strings.Join(facts, ", ")
	if g.BootVGA {
		c.Fix = "for passthrough, use another GPU, or make another one the primary display in the firmware"
		return c
	}
	c.Fix = "for passthrough, bind to " + pci.VFIO + ": " + strings.Join(bind, ", ") + " (the host can no longer use them)"
	if len(foreign) > 0 {
		c.Fix += "; " + strings.Join(foreign, ", ") + " are not part of the GPU: another PCIe slot may separate them"
	}
	return c
}

func describe(d pci.Device) string {
	driver := "no driver"
	if d.Driver != "" {
		driver = "driver " + d.Driver
	}
	return d.Vendor + ":" + d.ID + " " + driver
}
