package node

import (
	"fmt"
	"net/http"
	"strings"
)

// Each GPU is in the inventory twice, as in a real server's: as a processor,
// with its model and memory, and as a PCIe device, with the IDs that Ironic's
// inspection reads.

// pciVendors are the makers of GPUs, by PCI vendor ID.
var pciVendors = map[string]string{"10de": "NVIDIA", "1002": "AMD", "8086": "Intel"}

func gpuID(i int) string { return fmt.Sprintf("GPU%d", i) }

// processors lists the CPU first: some clients only look at the first one.
func (r *Redfish) processors() []string {
	base := r.system() + "/Processors/"
	out := []string{base + "CPU0"}
	for i := range r.m.cfg.GPUs {
		out = append(out, base+gpuID(i))
	}
	return out
}

func (r *Redfish) pcieDevice(i int) string { return r.system() + "/PCIeDevices/" + gpuID(i) }

func (r *Redfish) pcieDevices() []object {
	var out []object
	for i := range r.m.cfg.GPUs {
		out = append(out, link(r.pcieDevice(i)))
	}
	return out
}

// gpu serves the resources of the node's GPUs, and reports whether path is
// one of them.
func (r *Redfish) gpu(w http.ResponseWriter, req *http.Request, path string) bool {
	for i, g := range r.m.cfg.GPUs {
		device := r.pcieDevice(i)
		functions := device + "/PCIeFunctions"
		switch path {
		case r.system() + "/Processors/" + gpuID(i):
			r.get(w, req, gpuDoc(path, device, i, g))
		case device:
			r.get(w, req, pcieDeviceDoc(path, r.m.cfg.UUID, i, g))
		case functions:
			r.get(w, req, collection(path, "PCIeFunctionCollection", "PCIe Function Collection", path+"/0"))
		case functions + "/0":
			r.get(w, req, pcieFunctionDoc(path, device, g))
		default:
			continue
		}
		return true
	}
	return false
}

// gpuDoc has no cores or threads: clients that add up those of every
// processor would count them as the node's CPUs.
func gpuDoc(path, device string, i int, g GPU) object {
	doc := object{
		"@odata.id": path, "@odata.type": "#Processor.v1_4_0.Processor",
		"Id": gpuID(i), "Name": g.Model, "Socket": gpuID(i), "ProcessorType": "GPU", "Model": g.Model,
		"Status": object{"State": "Enabled", "Health": "OK"},
		"Links":  object{"PCIeDevice": link(device)},
	}
	if g.MemoryBytes > 0 {
		doc["ProcessorMemory"] = []object{{"IntegratedMemory": true, "CapacityMiB": g.MemoryBytes >> 20}}
	}
	return withManufacturer(doc, g)
}

func pcieDeviceDoc(path, uuid string, i int, g GPU) object {
	return withManufacturer(object{
		"@odata.id": path, "@odata.type": "#PCIeDevice.v1_4_0.PCIeDevice",
		"Id": gpuID(i), "Name": g.Model, "Model": g.Model, "DeviceType": "SingleFunction",
		"SerialNumber":  strings.ToUpper(fmt.Sprintf("%.8s-%s", uuid, gpuID(i))),
		"Status":        object{"State": "Enabled", "Health": "OK"},
		"PCIeFunctions": link(path + "/PCIeFunctions"),
	}, g)
}

func pcieFunctionDoc(path, device string, g GPU) object {
	return object{
		"@odata.id": path, "@odata.type": "#PCIeFunction.v1_2_0.PCIeFunction",
		"Id": "0", "Name": g.Model, "FunctionId": 0, "FunctionType": "Physical",
		// A 3D controller, as GPUs without a display output are.
		"DeviceClass": "DisplayController", "ClassCode": "0x030200",
		"VendorId": "0x" + g.VendorID, "DeviceId": "0x" + g.DeviceID,
		"Status": object{"State": "Enabled", "Health": "OK"},
		"Links":  object{"PCIeDevice": link(device)},
	}
}

func withManufacturer(doc object, g GPU) object {
	if name := pciVendors[g.VendorID]; name != "" {
		doc["Manufacturer"] = name
	}
	return doc
}
