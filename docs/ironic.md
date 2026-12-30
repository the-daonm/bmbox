# Add nodes to an existing Ironic

bmbox nodes can join an Ironic you already run, for example in a test or
staging cluster, next to real servers. Ironic sees servers with a Redfish
BMC: it can register, inspect, install, clean and power them.

They do not stand in for everything: there is no switch to configure, no RAID
controller, no firmware update and no BIOS settings.

## What you need

- A Linux host with KVM and Docker or Podman. It need not be a machine of the
  cluster.
- The provisioning network on that host, as a Linux bridge.
- The Ironic conductor must reach the BMC ports on the host. For virtual
  media, the host must also reach the image server of the conductor
  (`[deploy]http_url`).

## Connect the provisioning network

Put the interface or VLAN that carries the provisioning network in a bridge.
Do not use the interface that has the host's own address: the host would lose
its connection.

```bash
sudo ip link add br-provision type bridge
sudo ip link set eth1 master br-provision
sudo ip link set eth1 up
sudo ip link set br-provision up
```

These commands do not survive a reboot. Make the bridge permanent with your
distribution's network configuration, so that it exists before bmbox brings
the lab back.

bmbox needs a Linux bridge, not an Open vSwitch one. If the network is only on
an Open vSwitch bridge, join the two with a veth pair:

```bash
sudo ip link add bmb-ovs type veth peer name bmb-linux
sudo ip link set bmb-linux master br-provision
sudo ip link set bmb-ovs up
sudo ip link set bmb-linux up
sudo ovs-vsctl add-port br-ex bmb-ovs     # tag=VLAN if the network has one
```

!!! warning
    Docker can drop the traffic between ports of a bridge, and bmbox adds no
    [firewall rule](firewall.md) for a bridge it does not own. If the nodes
    get no DHCP answer, allow it:
    `sudo iptables -I FORWARD -i br-provision -o br-provision -j ACCEPT`

## Start the nodes

Copy
[`examples/ironic.yaml`](https://github.com/the-daonm/bmbox/blob/main/examples/ironic.yaml)
and set the bridge and the BMC address:

```yaml
--8<-- "examples/ironic.yaml"
```

```bash
sudo bmbox up -f ironic.yaml
sudo bmbox credentials          # endpoints and passwords for the next step
```

The BMCs now control power for anyone who has the password and can reach
them. Let only the conductor connect to their ports.

## Register them

Copy `/var/lib/bmbox/ca/ca.crt` to the conductor. Ironic reads
`redfish_verify_ca` on the conductor, so if that runs in a container, as with
Kolla, use a path inside the container that is kept when it is recreated.

The endpoint from `bmbox credentials` is the BMC's address followed by the
system's path:

```bash
BMC=https://192.0.2.20:8300
SYSTEM=/redfish/v1/Systems/UUID
read -r -s -p 'BMC password: ' PASSWORD

openstack baremetal node create --name bm1 --driver redfish \
  --driver-info redfish_address=$BMC \
  --driver-info redfish_system_id=$SYSTEM \
  --driver-info redfish_username=admin \
  --driver-info redfish_password="$PASSWORD" \
  --driver-info redfish_verify_ca=/path/on/the/conductor/bmbox-ca.crt \
  --property cpu_arch=x86_64 \
  --property capabilities=boot_mode:uefi \
  --boot-interface redfish-virtual-media \
  --network-interface flat \
  --resource-class bmbox

NODE=$(openstack baremetal node show bm1 -f value -c uuid)
openstack baremetal port create 52:54:00:b0:00:01 --node $NODE \
  --physical-network PHYSNET
```

- **Boot interface:** `redfish-virtual-media` starts the ramdisk from a CD
  image, `ipxe` from the network. Use one that `enabled_boot_interfaces` lists.
- **Network interface:** `flat` with Neutron, `noop` without it. Not `neutron`:
  it moves the node between networks by configuring its switch port, and these
  nodes have none.
- **Deploy ramdisk:** set `deploy_kernel` and `deploy_ramdisk` as for your
  other nodes if the conductor has no default.
- **Resource class:** give them their own, so that only a flavor made for them
  uses them.

Then check the node, inspect it and make it available:

```bash
openstack baremetal node manage bm1 --wait
openstack baremetal node validate bm1
openstack baremetal node inspect bm1 --wait
openstack baremetal node provide bm1 --wait
```

With inspection over Redfish and `ipxe`, also set
`[inspector]update_pxe_enabled = false`, see
[DHCP and netboot](netboot.md#install-with-ironic).

## GPU servers

Give the nodes [made-up GPUs](bmcs.md#made-up-gpus), and inspection over
Redfish (`--inspect-interface redfish`) lists them:

```bash
openstack baremetal node inventory save bm1 | jq .inventory.pci_devices
```

Each has a `vendor_id` and a `product_id`, such as `0x10de` and `0x2331`.
Ironic 39 keeps the `0x` that Redfish has, Ironic 40 drops it: write the IDs in
your inspection rules and in `pci_device_alias` as your version does. The CPU
count does not include the GPUs.

Inspection with the ramdisk (`agent`) does not find them: it looks at the
hardware from inside the node.

## When it does not work

| Symptom | Look at |
|---|---|
| `manage` fails with a connection error | the BMC `address`, and firewalls between the conductor and the host |
| `manage` fails with a certificate error | `redfish_verify_ca`: the path on the conductor, and that the file is this host's CA |
| The ramdisk gets no address | the bridge, its VLAN and the firewall rule above; `sudo tcpdump -ni br-provision port 67` |
| Inserting the CD fails | that the host reaches `[deploy]http_url` |
| Anything after power on | `sudo bmbox console bm1` |

## Remove them

Delete the nodes in Ironic first, then on the host:

```bash
sudo bmbox destroy --lab devtest
```

The bridge stays as it was.
