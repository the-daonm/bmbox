# Architecture

How a lab is built with the [container runtime](container.md). With the
default libvirt runtime the networks and the BMC ports look the same from
outside, but other programs do the work: see
[the comparison](#compared-with-the-libvirt-runtime).

![bmbox starts one container per node through Docker or Podman. Each holds a node agent, which is the BMC, and the node's QEMU. Nodes and a dnsmasq container share a Linux bridge. Provisioning tools reach the BMCs and the bridge.](images/architecture.svg)

## The parts

**bmbox** is one binary and not a daemon. `up` creates the bridges and
[firewall rules](firewall.md), issues certificates and passwords, starts the
containers and exits. The node containers run the same binary, mounted from the
host, as their agent.

**A node** is one container, `bmbox-<lab>-<node>`, that stays up like a server
on standby power. Its agent is the BMC: it answers Redfish or IPMI and starts
QEMU when the node is powered on. Powered off, there is no QEMU process and no
network link.

**dnsmasq** runs in one more container for the lab, `bmbox-<lab>_dnsmasq`, if
a network has `dhcp`. It hands out addresses and serves iPXE.

**The node image** has QEMU, UEFI firmware, dnsmasq and iPXE. Nodes and dnsmasq
use the same one. A release pins its digest.

**Files** stay on the host, so a container can be replaced without losing a
disk. [Files](files.md) lists them.

## When a node powers on

1. A tool asks the BMC to boot from the network and to power on.
2. The agent creates a tap device for each NIC, attaches it to its bridge and
   starts QEMU with the boot order asked for.
3. The UEFI firmware gets an address over DHCP and loads iPXE, from the lab's
   dnsmasq or from the provisioning tool's own server.
4. iPXE loads the installer. With virtual media, steps 3 and 4 are replaced by
   a CD image that the agent downloaded.
5. The tool sets the boot device to the disk and restarts the node.

A one-time boot device is used up by the power-on, as on a real server.

## When something stops

| What | Effect |
|---|---|
| `bmbox` exits | None: the containers keep running |
| The node shuts down | QEMU exits, the BMC still answers |
| `up` with a changed topology | A node that is powered off gets a new container, one that is on is left alone |
| The container engine restarts | Nodes can lose power: run `up` again |
| The host reboots | The boot unit runs `bmbox up --lab <lab>`, and the nodes start powered off |

## Security

Containers share the host's network, to reach the bridges and to serve the BMC
ports. They are never privileged: bmbox drops every capability and adds back
`NET_ADMIN` and `DAC_OVERRIDE`, for a BMC on a port below 1024
`NET_BIND_SERVICE`, and for dnsmasq the few it needs to bind its ports and
drop root. The root file system is read-only, and nodes get only the
devices `/dev/kvm`, `/dev/net/tun` and `/dev/vhost-net`. One with a
[real GPU](gpu.md) also gets `/dev/vfio/vfio` and that GPU's IOMMU group, and may
lock memory.

They are packaging, not a security boundary: `NET_ADMIN` on the host's network
can change that network.

bmbox labels its containers and only touches those that carry the lab's labels.

## Compared with the libvirt runtime

| | `container` | `libvirt` (default) |
|---|---|---|
| Node | Container with its own QEMU | libvirt domain |
| Redfish | Built into bmbox | sushy-tools |
| IPMI | Built into bmbox | virtualbmc |
| Virtual media | Yes | Not tested |
| dnsmasq | Container | systemd unit, from the host's package |
| Needed on the host | KVM, systemd, Docker or Podman | KVM, systemd, libvirt, OVMF, Python, dnsmasq, iPXE |
| Status | Experimental | Default until the container runtime replaces it |

Bridges, firewall rules, certificates, passwords and the boot unit are the same
code for both.
