package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/the-daonm/bmbox/pkg/pci"
)

type fakeDevice struct {
	address, vendor, id, class, driver, group string
	bootVGA, virtual                          bool
}

// fakeHost makes the files of a host that the checks read.
func fakeHost(t *testing.T, files []string, devices ...fakeDevice) pci.Host {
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
		dir := "sys/bus/pci/devices/" + d.address
		write(dir+"/vendor", "0x"+d.vendor+"\n")
		write(dir+"/device", "0x"+d.id+"\n")
		write(dir+"/class", "0x"+d.class+"\n")
		link := func(name, target string) {
			if err := os.Symlink(target, filepath.Join(root, dir, name)); err != nil {
				t.Fatal(err)
			}
		}
		if d.bootVGA {
			write(dir+"/boot_vga", "1\n")
		}
		if d.driver != "" {
			link("driver", "../../../../bus/pci/drivers/"+d.driver)
		}
		if d.virtual {
			link("physfn", "../0000:41:00.0")
		}
		if d.group != "" {
			link("iommu_group", "../../../../kernel/iommu_groups/"+d.group)
			write("sys/kernel/iommu_groups/"+d.group+"/type", "DMA\n")
		}
	}
	return pci.Host(root)
}

func TestCheckGPUs(t *testing.T) {
	const modules = "lib/modules/7.1.0/modules.dep"
	gpu := fakeDevice{address: "0000:41:00.0", vendor: "10de", id: "2331", class: "030200", driver: "nvidia", group: "7"}
	with := func(d fakeDevice, change func(*fakeDevice)) fakeDevice { change(&d); return d }
	audio := fakeDevice{address: "0000:41:00.1", vendor: "10de", id: "22ba", class: "040300", driver: "snd_hda_intel", group: "7"}
	port := fakeDevice{address: "0000:40:01.0", vendor: "8086", id: "352a", class: "060400", driver: "pcieport", group: "7"}
	bmc := fakeDevice{address: "0000:03:00.0", vendor: "1a03", id: "2000", class: "030000", driver: "ast", group: "2", bootVGA: true}
	noGroup := with(gpu, func(d *fakeDevice) { d.group = "" })
	vfio := func(d *fakeDevice) { d.driver = "vfio-pci" }

	for _, c := range []struct {
		name    string
		files   []string
		devices []fakeDevice
		want    []string // STATUS name: part of the detail | part of the fix
		not     string
	}{
		{"no GPU, only the display of the server's BMC", nil, []fakeDevice{bmc}, []string{"ok gpu: none|"}, "1a03"},
		{"Intel IOMMU off", []string{modules, "sys/firmware/acpi/tables/DMAR"}, []fakeDevice{noGroup},
			[]string{"info iommu: does not use|intel_iommu=on", "info gpu 0000:41:00.0: no IOMMU group|"}, ""},
		{"AMD IOMMU off", []string{modules, "sys/firmware/acpi/tables/IVRS"}, []fakeDevice{noGroup},
			[]string{"info iommu: does not use|amd_iommu=off", "info gpu 0000:41:00.0: no IOMMU group|"}, ""},
		{"no IOMMU and no driver", nil, []fakeDevice{noGroup},
			[]string{"info iommu: firmware reports no|VT-d", "info vfio-pci: no vfio-pci|reboot", "info gpu 0000:41:00.0: no IOMMU group|"}, ""},
		{"in use, with its audio", []string{modules}, []fakeDevice{port, gpu, audio, bmc},
			[]string{"ok iommu: on, 2 groups|", "info gpu 0000:41:00.0: NVIDIA 10de:2331 driver nvidia, IOMMU group 7 with 0000:41:00.1|bind to vfio-pci: 0000:41:00.0, 0000:41:00.1 ("}, "0000:40:01.0"},
		{"ready", []string{modules}, []fakeDevice{port, with(gpu, vfio), with(audio, func(d *fakeDevice) { d.driver = "" })},
			[]string{"ok iommu: on|", "ok gpu 0000:41:00.0: ready for passthrough|"}, ""},
		{"only its audio is left", []string{modules}, []fakeDevice{with(gpu, vfio), audio},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: vfio-pci|bind to vfio-pci: 0000:41:00.1 ("}, "ready"},
		{"shares its group with a NIC", []string{modules}, []fakeDevice{gpu, {address: "0000:42:00.0", vendor: "8086", id: "1592", class: "020000", driver: "ice", group: "7"}},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: 0000:42:00.0|0000:42:00.0 are not part of the GPU"}, "ready"},
		{"the host's display", []string{modules}, []fakeDevice{with(gpu, func(d *fakeDevice) { d.bootVGA = true })},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: console is on it|use another GPU"}, "bind to"},
		{"virtual functions are not listed", []string{modules}, []fakeDevice{gpu, with(gpu, func(d *fakeDevice) { d.address, d.group, d.virtual = "0000:41:00.4", "9", true })},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: group 7|"}, "0000:41:00.4"},
	} {
		cs := checkGPUs(fakeHost(t, c.files, c.devices...))
		if len(cs) != len(c.want) {
			t.Errorf("%s: %d checks, want %d: %+v", c.name, len(cs), len(c.want), cs)
			continue
		}
		if Failed(cs) {
			t.Errorf("%s: fails doctor", c.name)
		}
		for i, got := range cs {
			head, fix, _ := strings.Cut(c.want[i], "|")
			head, detail, _ := strings.Cut(head, ": ")
			if string(got.Status)+" "+got.Name != head || !strings.Contains(got.Detail, detail) || !strings.Contains(got.Fix, fix) {
				t.Errorf("%s: got %+v, want %q", c.name, got, c.want[i])
			}
			if c.not != "" && strings.Contains(got.Detail+got.Fix, c.not) {
				t.Errorf("%s: %+v mentions %s", c.name, got, c.not)
			}
		}
	}

	if cs := checkGPUs(pci.Host(t.TempDir())); len(cs) != 1 || cs[0].Status != OK {
		t.Errorf("without a PCI bus: %+v", cs)
	}
}
