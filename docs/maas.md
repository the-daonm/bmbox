# Add nodes to MAAS

bmbox nodes can be machines of a [MAAS](https://canonical.com/maas) you
already run. MAAS controls their power over Redfish or IPMI, netboots,
commissions and deploys them.

CI does what this page describes with MAAS 3.7, installed on the same host:
[`scripts/e2e-maas.sh`](https://github.com/the-daonm/bmbox/blob/main/scripts/e2e-maas.sh)
commissions one node over Redfish and one over IPMI, then deploys Ubuntu
24.04 on the first and releases it.

## What you need

- A Linux host with KVM and Docker or Podman.
- A network where MAAS serves DHCP, on that host as a Linux bridge.
- The MAAS rack controller must reach the BMC ports on the host.
- 4 GiB of memory for each node.

## Connect the network

If MAAS runs elsewhere, put the interface or VLAN of its network in a bridge,
as [for Ironic](ironic.md#connect-the-provisioning-network).

If MAAS runs on this host, make a bridge with the address MAAS serves from.
The dummy port keeps the bridge up while no node is on:

```bash
sudo ip link add br-provision type bridge
sudo ip link add br-provision-up type dummy
sudo ip link set br-provision-up master br-provision up
sudo ip addr add 172.30.94.1/24 dev br-provision
sudo ip link set br-provision up
```

Do this before MAAS starts, or restart MAAS after it: it may not see the
network otherwise. Then turn on DHCP for the network's VLAN in MAAS.

## Start the nodes

```yaml
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata:
  name: maas
spec:
  runtime: container
  defaults:
    cpus: 2
    memory: 4GiB
  networks:
    - name: provisioning
      external: true
      bridge: br-provision
      # No dhcp here: MAAS answers on this network.
  nodes:
    - name: n1
      nics: [{network: provisioning, mac: "52:54:00:b2:00:01"}]
      bmc: {type: redfish, address: 192.0.2.20, port: 8300}   # this host's address
```

```bash
sudo bmbox up -f maas.yaml
sudo bmbox credentials          # passwords for the next step
```

The BMCs now control power for anyone who has the password and can reach
them. Let only MAAS connect to their ports.

## Add a machine

In the web interface, add a machine with the MAC address of the topology,
architecture `amd64/generic` and power type **Redfish**:

| Field | Value |
|---|---|
| Redfish address | `192.0.2.20:8300`, without `https://` |
| User | `admin` |
| Password | from `bmbox credentials` |

!!! warning
    MAAS 3.7 answers `500` to an address with `https://`. It uses HTTPS
    without it too.

The same with the MAAS command line, where `PROFILE` is the name you gave
`maas login`:

```bash
read -r -s -p 'BMC password: ' PASSWORD
maas PROFILE machines create hostname=n1 architecture=amd64/generic \
  mac_addresses=52:54:00:b2:00:01 commission=false power_type=redfish \
  power_parameters='{"power_address": "192.0.2.20:8300", "power_user": "admin", "power_pass": "'"$PASSWORD"'"}'
unset PASSWORD
```

The answer has the `system_id` for the next commands. Check that MAAS reads
the power:

```bash
maas PROFILE machine query-power-state SYSTEM_ID     # "state": "off"
```

### Over IPMI

Use Redfish unless you want to test IPMI. MAAS has no field for the port of an
IPMI BMC, so it must be 623, and each node needs its own address on the host:

```yaml
      bmc: {type: ipmi, address: 192.0.2.21, port: 623}
```

In MAAS, choose power type **IPMI**, driver `LAN_2_0` and boot type **EFI**.
Port 623 needs a bmbox newer than 0.2.1.

## Commission and deploy

```bash
maas PROFILE machine commission SYSTEM_ID skip_bmc_config=1 testing_scripts=none
```

- **`skip_bmc_config=1`:** MAAS keeps the BMC user you gave it, and does not
  try to make its own.
- **`testing_scripts=none`:** skips the disk tests, which tell nothing about a
  virtual disk.

When the machine is `Ready`:

```bash
maas PROFILE machines allocate system_id=SYSTEM_ID
maas PROFILE machine deploy SYSTEM_ID distro_series=noble
```

In CI, commissioning takes about 3 minutes and deploying about 4. To follow
them with `sudo bmbox console n1`, set the kernel parameters first:

```bash
maas PROFILE maas set-config name=kernel_opts value=console=ttyS0
```

## When it does not work

| Symptom | Look at |
|---|---|
| Adding the machine fails with `500` | the Redfish address: no `https://` |
| MAAS cannot read the power | the BMC `address` in the topology, the port and the password; for IPMI, port 623 |
| `bmbox up` cannot listen on port 623 | the version of bmbox; another BMC on the same address |
| The node gets no address | DHCP on the VLAN in MAAS; the [firewall](ironic.md#connect-the-provisioning-network) on the bridge |
| MAAS does not know the network | restart MAAS after making the bridge |
| Anything after power on | `sudo bmbox console n1`, and the machine's events in MAAS |

## Remove them

Release and delete the machines in MAAS first, then on the host:

```bash
sudo bmbox destroy --lab maas
```
