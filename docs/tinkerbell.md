# Add nodes to Tinkerbell

bmbox nodes can be the servers of a [Tinkerbell](https://tinkerbell.org) stack.
Its BMC controller, Rufio, controls their power and boot device over Redfish,
Smee netboots them, and a workflow installs them.

CI does what this page describes with Tinkerbell v0.26.0 and HookOS v0.11.1:
[`scripts/e2e-tinkerbell.sh`](https://github.com/the-daonm/bmbox/blob/main/scripts/e2e-tinkerbell.sh)
is a complete example, with Tinkerbell as a single process on the same host.

## What you need

- A Linux host with KVM and Docker or Podman.
- Tinkerbell, with its DHCP server on the nodes' network.
- Tinkerbell must reach the BMC ports on the host.
- The nodes must reach Tinkerbell, and the registries of the container images
  that HookOS and your workflow use. bmbox does not route or NAT their network.

## Start the nodes

If Tinkerbell runs elsewhere, put its provisioning network in a bridge first,
as [for Ironic](ironic.md#connect-the-provisioning-network). Set the bridge and
the BMC address:

```yaml
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata:
  name: tink
spec:
  runtime: container
  defaults:
    cpus: 2
    memory: 4GiB
    boot: [disk]               # netboot only when Tinkerbell asks for it
  networks:
    - name: provisioning
      external: true
      bridge: br-provision
      # No dhcp here: Smee answers on this network.
  nodes:
    - name: n1
      nics: [{network: provisioning, mac: "52:54:00:b1:00:01"}]
      bmc: {type: redfish, address: 192.0.2.20, port: 8300}   # this host's address
```

If Tinkerbell runs on this host, bmbox can make the network. Replace
`external` and `bridge` with a `cidr`, still without `dhcp`, and have
Tinkerbell listen on the gateway address:

```yaml
    - name: provisioning
      cidr: 172.30.95.1/24
```

```bash
sudo bmbox up -f tinkerbell.yaml
sudo bmbox credentials          # passwords for the next step
```

The BMCs now control power for anyone who has the password and can reach
them. Let only Tinkerbell connect to their ports.

## Register the BMC

```bash
read -r -s -p 'BMC password: ' PASSWORD
kubectl create secret generic n1-bmc --type=kubernetes.io/basic-auth \
  --from-literal=username=admin --from-literal=password="$PASSWORD"
unset PASSWORD
```

```yaml
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Machine
metadata: {name: n1, namespace: default}
spec:
  connection:
    host: 192.0.2.20
    port: 623                  # required, and not used for Redfish
    insecureTLS: true          # the certificate is from bmbox's own CA
    authSecretRef: {name: n1-bmc, namespace: default}
    providerOptions:
      preferredOrder: [gofish]
      redfish: {port: 8300}    # the port of the node's BMC
```

`insecureTLS` means that Tinkerbell does not check whom it sends the password
to. Keep the BMCs on a network you trust.

Tinkerbell can use the BMC when it knows the power state, here `off`:

```bash
kubectl get machines.bmc.tinkerbell.org n1 -o jsonpath='{.status.powerState}'
```

## Describe the node

```yaml
apiVersion: tinkerbell.org/v1alpha1
kind: Hardware
metadata: {name: n1, namespace: default}
spec:
  bmcRef: {apiGroup: bmc.tinkerbell.org, kind: Machine, name: n1}
  disks: [{device: /dev/vda}]
  interfaces:
    - dhcp:
        arch: x86_64
        hostname: n1
        mac: "52:54:00:b1:00:01"
        uefi: true
        lease_time: 86400
        name_servers: [1.1.1.1]
        ip: {address: 192.0.2.50, netmask: 255.255.255.0, gateway: 192.0.2.1}
      netboot: {allowPXE: true, allowWorkflow: true}
```

- **MAC address:** the one in the topology.
- **`uefi: true`:** the nodes have no legacy BIOS.
- **Disks:** `/dev/vda`, `/dev/vdb` and so on, in the topology's order.

To see HookOS boot with `bmbox console`, add `console=ttyS0` to Smee's extra
kernel arguments (`--ipxe-http-script-extra-kernel-args-v4`).

## Install

A template that writes a raw disk image, which your web server has:

```yaml
apiVersion: tinkerbell.org/v1alpha1
kind: Template
metadata: {name: install, namespace: default}
spec:
  data: |
    version: "0.1"
    name: install
    global_timeout: 1200
    tasks:
      - name: install
        worker: "{{.device_1}}"
        volumes: [/dev:/dev, /dev/console:/dev/console]
        actions:
          - name: write-image
            image: quay.io/tinkerbell/actions/image2disk:latest
            timeout: 600
            environment:
              DEST_DISK: /dev/vda
              IMG_URL: http://192.0.2.10/server.img
              COMPRESSED: "false"
```

The workflow netboots the node, and starts it from its disk at the end:

```yaml
apiVersion: tinkerbell.org/v1alpha1
kind: Workflow
metadata: {name: n1, namespace: default}
spec:
  templateRef: install
  hardwareRef: n1
  hardwareMap: {device_1: "52:54:00:b1:00:01"}
  bootOptions:
    bootMode: customboot
    custombootConfig:
      preparingActions:
        - powerAction: "off"
        - bootDevice: {device: pxe, efiBoot: true}
        - powerAction: "on"
      postActions:
        - powerAction: "off"
        - bootDevice: {device: disk, persistent: true, efiBoot: true}
        - powerAction: "on"
```

Create the workflow after Tinkerbell knows the power state. It turns the node
off and on at once.

```bash
kubectl get workflows.tinkerbell.org n1 -w
sudo bmbox console n1
```

## When it does not work

| Symptom | Look at |
|---|---|
| The `Machine` gets no power state | its `status.conditions`; the BMC `address` in the topology, `redfish.port` and the password |
| The boot device is refused | `efiBoot: true`, and `uefi: true` in the `Hardware` |
| The node gets no address | the MAC address in the `Hardware`; that Smee listens on the bridge (`--dhcp-bind-interface-v4`); the [firewall](ironic.md#connect-the-provisioning-network) on an external bridge |
| HookOS starts and the workflow stays `PENDING` | that the node reaches the registries, and Tinkerbell's port 42113 |
| Anything after power on | `sudo bmbox console n1` |

## Remove them

Delete the `Workflow`, `Hardware` and `Machine` first, then on the host:

```bash
sudo bmbox destroy --lab tink
```
