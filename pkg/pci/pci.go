// Package pci finds the host's GPUs and what stands between them and a node:
// the IOMMU, the devices they share a group with, and their drivers. It only
// reads.
package pci

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// VFIO is the driver that hands a device to a virtual machine.
const VFIO = "vfio-pci"

// Vendors are the makers of GPUs, by PCI vendor ID.
var Vendors = map[string]string{"10de": "NVIDIA", "1002": "AMD", "8086": "Intel"}

// Device is a PCI device of the host.
type Device struct {
	Address string // 0000:01:00.0
	Vendor  string // 10de
	ID      string // 25a2
	Class   string // 030000
	Driver  string // "" when it has none
	Group   string // its IOMMU group, "" without an IOMMU
	BootVGA bool   // the firmware shows the console on it
}

// slot is the address without the function: functions of one card share it.
func (d Device) slot() string {
	s, _, _ := strings.Cut(d.Address, ".")
	return s
}

// SameCard reports whether both are functions of one card, as a GPU and its
// audio output are.
func (d Device) SameCard(o Device) bool { return d.slot() == o.slot() }

func (d Device) bridge() bool { return strings.HasPrefix(d.Class, "06") }

// gpu leaves out the display chips of servers' BMCs and of virtual machines,
// which are other vendors'.
func (d Device) gpu() bool {
	return strings.HasPrefix(d.Class, "03") && Vendors[d.Vendor] != "" || strings.HasPrefix(d.Class, "12")
}

// GPU is a device with the others that must leave the host together with it.
type GPU struct {
	Device
	// Peers are the devices in its IOMMU group. Bridges are left out: they
	// stay with the host.
	Peers []Device
}

// NeedVFIO lists what must still be bound to vfio-pci before a node can have
// the GPU. VFIO takes a group whose other devices have no driver.
func (g GPU) NeedVFIO() []string {
	var out []string
	if g.Driver != VFIO {
		out = append(out, g.Address)
	}
	for _, p := range g.Peers {
		if p.Driver != VFIO && p.Driver != "" {
			out = append(out, p.Address)
		}
	}
	return out
}

// Host is where to read, "/" except in tests.
type Host string

// Path is where p of the host is.
func (h Host) Path(p string) string { return filepath.Join(string(h), p) }

// GPUs lists the GPUs of the host by address, without virtual functions.
func (h Host) GPUs() ([]GPU, error) {
	dir := h.Path("sys/bus/pci/devices")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // no PCI bus
	}
	if err != nil {
		return nil, err
	}
	var gpus []GPU
	groups := map[string][]Device{}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		d := Device{
			Address: e.Name(), Vendor: attr(path, "vendor"), ID: attr(path, "device"), Class: attr(path, "class"),
			Driver: link(path, "driver"), Group: link(path, "iommu_group"), BootVGA: attr(path, "boot_vga") == "1",
		}
		if d.Group != "" && !d.bridge() {
			groups[d.Group] = append(groups[d.Group], d)
		}
		if d.gpu() && link(path, "physfn") == "" {
			gpus = append(gpus, GPU{Device: d})
		}
	}
	for i, g := range gpus {
		for _, d := range groups[g.Group] {
			if d.Address != g.Address {
				gpus[i].Peers = append(gpus[i].Peers, d)
			}
		}
	}
	sort.Slice(gpus, func(i, j int) bool { return gpus[i].Address < gpus[j].Address })
	return gpus, nil
}

// attr reads an ID or a flag of a device, without its 0x.
func attr(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(b)), "0x")
}

func link(dir, name string) string {
	target, err := os.Readlink(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

// IOMMUGroups is the number of groups, 0 when the IOMMU is off.
func (h Host) IOMMUGroups() int {
	entries, _ := os.ReadDir(h.Path("sys/kernel/iommu_groups"))
	return len(entries)
}

// IOMMUTable is the firmware's description of the IOMMU: "DMAR" for Intel's,
// "IVRS" for AMD's, "" when the firmware reports none.
func (h Host) IOMMUTable() string {
	for _, t := range []string{"DMAR", "IVRS"} {
		if _, err := os.Stat(h.Path("sys/firmware/acpi/tables/" + t)); err == nil {
			return t
		}
	}
	return ""
}

// HasVFIO reports whether the running kernel has the vfio-pci driver, loaded
// or not.
func (h Host) HasVFIO() bool {
	if _, err := os.Stat(h.Path("sys/bus/pci/drivers/" + VFIO)); err == nil {
		return true
	}
	release, err := os.ReadFile(h.Path("proc/sys/kernel/osrelease"))
	if err != nil {
		return false
	}
	modules := h.Path("lib/modules/" + strings.TrimSpace(string(release)))
	for _, f := range []string{"modules.dep", "modules.builtin"} {
		b, err := os.ReadFile(filepath.Join(modules, f))
		if err == nil && strings.Contains(string(b), "/"+VFIO+".ko") {
			return true
		}
	}
	return false
}
