// Package node is what runs inside a node's container: it stays up like a
// server on standby power, serves the node's BMC, and starts and
// stops the node's QEMU. It needs neither libvirt nor OpenStack's BMC emulators.
package node

import (
	"encoding/json"
	"fmt"
	"os"
)

// Power states, named as the libvirt runtime reports them.
const (
	PowerOn  = "running"
	PowerOff = "shutoff"
)

// Boot devices, as in the topology.
const (
	BootNetwork = "network"
	BootDisk    = "disk"
	BootCD      = "cdrom" // only as a boot override
)

// Config describes one node. Every path is as seen in the container.
type Config struct {
	Lab         string   `json:"lab"`
	Node        string   `json:"node"`
	UUID        string   `json:"uuid"`
	CPUs        int      `json:"cpus"`
	MemoryBytes uint64   `json:"memoryBytes"`
	Disks       []Disk   `json:"disks"`
	NVRAM       string   `json:"nvram"`
	NICs        []NIC    `json:"nics"`
	Boot        []string `json:"boot"` // default boot order

	SerialSocket  string `json:"serialSocket"`
	SerialLog     string `json:"serialLog"`
	ControlSocket string `json:"controlSocket"`
	// StateFile keeps the boot override, which a real BMC also remembers.
	StateFile string `json:"stateFile"`
	// Media is where the image in the CD drive is kept, "" without a drive.
	Media string `json:"media,omitempty"`

	// GPUs only exist in the Redfish inventory, QEMU gets none.
	GPUs []GPU `json:"gpus,omitempty"`

	// Passthrough are the PCI addresses of the host's GPUs that the node gets.
	Passthrough []string `json:"passthrough,omitempty"`

	BMC *BMCConfig `json:"bmc,omitempty"`
}

type Disk struct {
	Path string `json:"path"`
	Size uint64 `json:"size"`
}

type NIC struct {
	MAC    string `json:"mac"`
	Bridge string `json:"bridge"`
	MTU    int    `json:"mtu"`
}

type GPU struct {
	Model       string `json:"model"`
	VendorID    string `json:"vendorID"` // four hex digits, like DeviceID
	DeviceID    string `json:"deviceID"`
	MemoryBytes uint64 `json:"memoryBytes,omitempty"`
}

// BMC protocols, as in the topology.
const (
	BMCRedfish = "redfish"
	BMCIPMI    = "ipmi"
)

// BMCConfig is the node's Redfish or IPMI service. The password and certificate are
// files read when they are used, so they can change while the node runs.
type BMCConfig struct {
	Type         string `json:"type"`
	Address      string `json:"address"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	PasswordFile string `json:"passwordFile"`
	CertFile     string `json:"certFile,omitempty"` // empty: plain HTTP
	KeyFile      string `json:"keyFile,omitempty"`
}

func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("parse %s: %w", path, err)
	}
	return c, nil
}
