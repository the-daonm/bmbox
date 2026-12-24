# DHCP and netboot

A network with `dhcp: {}` (it needs a `cidr`) gets DHCP from bmbox: one
dnsmasq per lab, as `bmbox-<lab>-dnsmasq.service`, answering on the lab's
bridges only. With `runtime: container` it is the container
`bmbox-<lab>_dnsmasq` instead, and neither dnsmasq nor iPXE is needed on the
host. With `spec.netboot`, nodes that PXE boot get iPXE and then a
generated `boot.ipxe` that boots the kernel and initrd:

```yaml
networks:
  - name: pxe
    cidr: 172.30.10.0/24
    dhcp: {}                     # or {range: 172.30.10.100-172.30.10.199}
netboot:
  kernel: /srv/netboot/vmlinuz   # absolute path (copied) or http(s) URL
  initrd: /srv/netboot/initrd.img
  cmdline: console=ttyS0         # so `bmbox console` shows the kernel
  # script: /srv/netboot/menu.ipxe   # or your own iPXE script instead
nodes:
  - name: node1
    nics: [{network: pxe, ip: 172.30.10.10}]
```

Config, leases and the TFTP root live in `/var/lib/bmbox/<lab>`. dnsmasq
binds only the lab bridges, so it can run next to libvirt's or Ironic's
dnsmasq.

!!! warning
    Do not enable `dhcp` on a network where another DHCP server already
    answers, such as an Ironic provisioning network.

## Install with Ironic

To add nodes to an Ironic that already has its own network and DHCP, see
[Add nodes to an existing Ironic](ironic.md).

A standalone Ironic can use the lab's DHCP instead of its own. Point the lab
at the iPXE script Ironic serves, `[deploy]http_url` plus `/boot.ipxe`:

```yaml
spec:
  networks: [{name: pxe, cidr: 172.30.92.0/24, dhcp: {}}]
  netboot: {script: "http://172.30.92.1:8089/boot.ipxe"}
```

In `ironic.conf`:

- `[dhcp]dhcp_provider = none`: bmbox's dnsmasq hands out the addresses.
- `[inspector]update_pxe_enabled = false`, if you inspect nodes over Redfish:
  it does not tell which NIC netboots, and Ironic would turn PXE off on every
  port.

Set `boot: [disk]` on the nodes, so that they only netboot when Ironic asks.
`scripts/e2e-ironic.py` in the repository has a complete configuration.
