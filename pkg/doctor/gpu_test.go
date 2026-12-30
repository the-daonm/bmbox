package doctor

import (
	"strings"
	"testing"

	"github.com/the-daonm/bmbox/pkg/pci"
	"github.com/the-daonm/bmbox/pkg/pci/pcitest"
)

func TestCheckGPUs(t *testing.T) {
	const modules = "lib/modules/7.1.0/modules.dep"
	gpu := pcitest.Device{Address: "0000:41:00.0", Vendor: "10de", ID: "2331", Class: "030200", Driver: "nvidia", Group: "7"}
	with := func(d pcitest.Device, change func(*pcitest.Device)) pcitest.Device { change(&d); return d }
	audio := pcitest.Device{Address: "0000:41:00.1", Vendor: "10de", ID: "22ba", Class: "040300", Driver: "snd_hda_intel", Group: "7"}
	port := pcitest.Device{Address: "0000:40:01.0", Vendor: "8086", ID: "352a", Class: "060400", Driver: "pcieport", Group: "7"}
	bmc := pcitest.Device{Address: "0000:03:00.0", Vendor: "1a03", ID: "2000", Class: "030000", Driver: "ast", Group: "2", BootVGA: true}
	noGroup := with(gpu, func(d *pcitest.Device) { d.Group = "" })
	vfio := func(d *pcitest.Device) { d.Driver = "vfio-pci" }

	for _, c := range []struct {
		name    string
		files   []string
		devices []pcitest.Device
		want    []string // STATUS name: part of the detail | part of the fix
		not     string
	}{
		{"no GPU, only the display of the server's BMC", nil, []pcitest.Device{bmc}, []string{"ok gpu: none|"}, "1a03"},
		{"Intel IOMMU off", []string{modules, "sys/firmware/acpi/tables/DMAR"}, []pcitest.Device{noGroup},
			[]string{"info iommu: does not use|intel_iommu=on", "info gpu 0000:41:00.0: no IOMMU group|"}, ""},
		{"AMD IOMMU off", []string{modules, "sys/firmware/acpi/tables/IVRS"}, []pcitest.Device{noGroup},
			[]string{"info iommu: does not use|amd_iommu=off", "info gpu 0000:41:00.0: no IOMMU group|"}, ""},
		{"no IOMMU and no driver", nil, []pcitest.Device{noGroup},
			[]string{"info iommu: firmware reports no|VT-d", "info vfio-pci: no vfio-pci|reboot", "info gpu 0000:41:00.0: no IOMMU group|"}, ""},
		{"in use, with its audio", []string{modules}, []pcitest.Device{port, gpu, audio, bmc},
			[]string{"ok iommu: on, 2 groups|", "info gpu 0000:41:00.0: NVIDIA 10de:2331 driver nvidia, IOMMU group 7 with 0000:41:00.1|bind to vfio-pci: 0000:41:00.0, 0000:41:00.1 ("}, "0000:40:01.0"},
		{"ready", []string{modules}, []pcitest.Device{port, with(gpu, vfio), with(audio, func(d *pcitest.Device) { d.Driver = "" })},
			[]string{"ok iommu: on|", "ok gpu 0000:41:00.0: ready for passthrough|"}, ""},
		{"only its audio is left", []string{modules}, []pcitest.Device{with(gpu, vfio), audio},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: vfio-pci|bind to vfio-pci: 0000:41:00.1 ("}, "ready"},
		{"shares its group with a NIC", []string{modules}, []pcitest.Device{gpu, {Address: "0000:42:00.0", Vendor: "8086", ID: "1592", Class: "020000", Driver: "ice", Group: "7"}},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: 0000:42:00.0|0000:42:00.0 are not part of the GPU"}, "ready"},
		{"the host's display", []string{modules}, []pcitest.Device{with(gpu, func(d *pcitest.Device) { d.BootVGA = true })},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: console is on it|use another GPU"}, "bind to"},
		{"virtual functions are not listed", []string{modules}, []pcitest.Device{gpu, with(gpu, func(d *pcitest.Device) { d.Address, d.Group, d.Virtual = "0000:41:00.4", "9", true })},
			[]string{"ok iommu: on|", "info gpu 0000:41:00.0: group 7|"}, "0000:41:00.4"},
	} {
		cs := checkGPUs(pcitest.Host(t, c.files, c.devices...))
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
