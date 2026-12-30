// Package pcitest makes hosts with PCI devices for tests.
package pcitest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/the-daonm/bmbox/pkg/pci"
)

// Device is a PCI device to make.
type Device struct {
	Address, Vendor, ID, Class, Driver, Group string
	BootVGA, Virtual                          bool
}

// Host makes what bmbox reads of a host with these devices. files are added to
// it, with a line that makes a modules.dep one of a kernel with vfio-pci.
func Host(t *testing.T, files []string, devices ...Device) pci.Host {
	t.Helper()
	root := t.TempDir()
	write := func(name, content string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("proc/sys/kernel/osrelease", "7.1.0\n")
	for _, f := range files {
		write(f, "kernel/drivers/vfio/pci/vfio-pci.ko.zst: kernel/drivers/vfio/vfio.ko.zst\n")
	}
	for _, d := range devices {
		dir := "sys/bus/pci/devices/" + d.Address
		write(dir+"/vendor", "0x"+d.Vendor+"\n")
		write(dir+"/device", "0x"+d.ID+"\n")
		write(dir+"/class", "0x"+d.Class+"\n")
		link := func(name, target string) {
			if err := os.Symlink(target, filepath.Join(root, dir, name)); err != nil {
				t.Fatal(err)
			}
		}
		if d.BootVGA {
			write(dir+"/boot_vga", "1\n")
		}
		if d.Driver != "" {
			link("driver", "../../../../bus/pci/drivers/"+d.Driver)
		}
		if d.Virtual {
			link("physfn", "../0000:41:00.0")
		}
		if d.Group != "" {
			link("iommu_group", "../../../../kernel/iommu_groups/"+d.Group)
			write("sys/kernel/iommu_groups/"+d.Group+"/type", "DMA\n")
		}
	}
	return pci.Host(root)
}
