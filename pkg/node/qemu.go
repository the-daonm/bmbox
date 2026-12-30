package node

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Firmware images, by distribution. The first is what the node image has.
var firmware = [][2]string{
	{"/usr/share/OVMF/OVMF_CODE_4M.fd", "/usr/share/OVMF/OVMF_VARS_4M.fd"},         // Debian, Ubuntu
	{"/usr/share/edk2/x64/OVMF_CODE.4m.fd", "/usr/share/edk2/x64/OVMF_VARS.4m.fd"}, // Arch
	{"/usr/share/edk2/ovmf/OVMF_CODE.fd", "/usr/share/edk2/ovmf/OVMF_VARS.fd"},     // Fedora
}

func findFirmware() (code, vars string, err error) {
	for _, fw := range firmware {
		if _, err := os.Stat(fw[0]); err != nil {
			continue
		}
		if _, err := os.Stat(fw[1]); err == nil {
			return fw[0], fw[1], nil
		}
	}
	return "", "", errors.New("no UEFI (OVMF) firmware in the node image")
}

// cdDevice is the QEMU name of the CD drive.
const cdDevice = "cd0"

// bootDevice is a QEMU device with its place in the boot order.
type bootDevice struct {
	id    string
	index int // -1: not booted from
}

// bootDevices orders the node's devices for a boot order. As on a physical
// server only the first NIC network-boots.
func bootDevices(c Config, order []string) []bootDevice {
	idx := map[string]int{}
	next := 1
	for _, dev := range order {
		switch {
		case dev == BootNetwork && len(c.NICs) > 0:
			idx["net0"] = next
			next++
		case dev == BootCD && c.Media != "":
			idx[cdDevice] = next
			next++
		case dev == BootDisk:
			for i := range c.Disks {
				idx[fmt.Sprintf("disk%d", i)] = next
				next++
			}
		}
	}
	var out []bootDevice
	add := func(id string) {
		i, ok := idx[id]
		if !ok {
			i = -1
		}
		out = append(out, bootDevice{id, i})
	}
	for i := range c.Disks {
		add(fmt.Sprintf("disk%d", i))
	}
	for i := range c.NICs {
		add(fmt.Sprintf("net%d", i))
	}
	if c.Media != "" {
		add(cdDevice)
	}
	return out
}

// qemuArgs renders the machine: q35 with OVMF, virtio disks and NICs and a
// serial console. NIC i uses the tap passed as descriptor 3+i.
func qemuArgs(c Config, loader, qmpSocket string, order []string, vhost, media bool) []string {
	index := map[string]string{}
	for _, d := range bootDevices(c, order) {
		if d.index > 0 {
			index[d.id] = fmt.Sprintf(",bootindex=%d", d.index)
		}
	}
	args := []string{
		"-name", c.Lab + "/" + c.Node,
		"-uuid", c.UUID,
		"-machine", "q35,accel=kvm",
		"-cpu", "host",
		"-smp", strconv.Itoa(c.CPUs),
		"-m", fmt.Sprintf("%dk", c.MemoryBytes/1024),
		"-nodefaults", "-no-user-config", "-display", "none",
		"-rtc", "base=utc",
		"-drive", "if=pflash,format=raw,unit=0,readonly=on,file=" + escape(loader),
		"-drive", "if=pflash,format=raw,unit=1,file=" + escape(c.NVRAM),
		"-qmp", "unix:" + escape(qmpSocket) + ",server=on,wait=off",
		// The log is truncated at every power-on: it holds the current boot.
		"-chardev", "socket,id=serial0,server=on,wait=off,path=" + escape(c.SerialSocket) +
			",logappend=off,logfile=" + escape(c.SerialLog),
		"-device", "isa-serial,chardev=serial0",
		"-object", "rng-random,id=rng0,filename=/dev/urandom",
		"-device", "virtio-rng-pci,rng=rng0",
	}
	for i, d := range c.Disks {
		id := fmt.Sprintf("disk%d", i)
		args = append(args,
			"-drive", fmt.Sprintf("if=none,id=drive-%s,format=qcow2,discard=unmap,file=%s", id, escape(d.Path)),
			"-device", fmt.Sprintf("virtio-blk-pci,id=%s,drive=drive-%s,serial=%s%s", id, id, serialNumber(c.Node, i), index[id]))
	}
	for i, n := range c.NICs {
		id := fmt.Sprintf("net%d", i)
		netdev := fmt.Sprintf("tap,id=tap-%s,fd=%d", id, 3+i)
		if vhost {
			netdev += ",vhost=on"
		}
		// No option ROM: the firmware's own PXE is used, whatever ROMs the
		// image has.
		args = append(args, "-netdev", netdev,
			"-device", fmt.Sprintf("virtio-net-pci,id=%s,netdev=tap-%s,mac=%s,romfile=%s", id, id, n.MAC, index[id]))
	}
	if c.Media != "" {
		drive := "if=none,id=cdrom,media=cdrom,readonly=on"
		if media {
			drive += ",format=raw,file=" + escape(c.Media)
		}
		args = append(args, "-drive", drive, "-device", "ide-cd,bus=ide.0,id="+cdDevice+",drive=cdrom"+index[cdDevice])
	}
	// Last, so that a GPU does not move the other devices to other slots,
	// which would rename the NICs of an installed system.
	for i, address := range c.Passthrough {
		args = append(args,
			"-device", fmt.Sprintf("pcie-root-port,id=gpu-port%d,chassis=%d", i, i+1),
			"-device", fmt.Sprintf("vfio-pci,id=gpu%d,host=%s,bus=gpu-port%d", i, address, i))
	}
	return args
}

// serialNumber keeps the disk number within the 20 bytes virtio-blk carries.
func serialNumber(node string, i int) string {
	suffix := fmt.Sprintf("-disk%d", i)
	return node[:min(len(node), 20-len(suffix))] + suffix
}

// escape quotes a value of a QEMU option list.
func escape(s string) string { return strings.ReplaceAll(s, ",", ",,") }

// prepareStorage creates missing disks and NVRAM. Existing ones are kept:
// they hold the installed system and its boot entries.
func prepareStorage(c Config) error {
	for _, d := range c.Disks {
		if _, err := os.Stat(d.Path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		tmp := d.Path + ".tmp"
		out, err := exec.Command("qemu-img", "create", "-q", "-f", "qcow2", tmp, strconv.FormatUint(d.Size, 10)).CombinedOutput()
		if err != nil {
			return fmt.Errorf("create disk %s: %w: %s", d.Path, err, strings.TrimSpace(string(out)))
		}
		if err := os.Rename(tmp, d.Path); err != nil {
			return err
		}
	}
	if _, err := os.Stat(c.NVRAM); os.IsNotExist(err) {
		_, vars, err := findFirmware()
		if err != nil {
			return err
		}
		return copyFile(vars, c.NVRAM)
	} else if err != nil {
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
