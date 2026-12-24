package node

import (
	"crypto/sha256"
	"fmt"
	"os"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// addrGenModeNone is IN6_ADDR_GEN_MODE_NONE: no link-local address.
const addrGenModeNone = 1

// tapName is a stable interface name for a node's NIC, within IFNAMSIZ.
func tapName(lab, node string, nic int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s/%s/%d", lab, node, nic))
	return fmt.Sprintf("bmt-%x", sum[:5])
}

// openTap creates a tap device on a bridge. It is not persistent: it goes
// away when the last descriptor is closed, so a powered-off node has no link
// and a killed one leaves nothing behind.
func openTap(name, bridge string, mtu int) (*os.File, error) {
	br, err := netlink.LinkByName(bridge)
	if err != nil {
		return nil, fmt.Errorf("bridge %s: %w", bridge, err)
	}
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/net/tun: %w", err)
	}
	f := os.NewFile(uintptr(fd), name)
	fail := func(what string, err error) (*os.File, error) {
		f.Close()
		return nil, fmt.Errorf("tap %s: %s: %w", name, what, err)
	}
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		return fail("name", err)
	}
	ifr.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI | unix.IFF_VNET_HDR)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
		return fail("create", err)
	}
	link, err := netlink.LinkByName(name)
	if err != nil {
		return fail("find", err)
	}
	if mtu > 0 {
		if err := netlink.LinkSetMTU(link, mtu); err != nil {
			return fail("set MTU", err)
		}
	}
	// The host must not take part in the lab's network through this port.
	_ = netlink.LinkSetIP6AddrGenMode(link, addrGenModeNone)
	if err := netlink.LinkSetMaster(link, br); err != nil {
		return fail("attach to "+bridge, err)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return fail("set up", err)
	}
	return f, nil
}
