# Container runtime

!!! warning "Experimental"
    The container runtime is new in 0.2.0. It is tested end to end with
    Docker and Podman, but details can still change. The default stays
    `libvirt`.

With `runtime: container`, each node is a Docker or Podman container that holds
its own QEMU and a Redfish or IPMI BMC built into bmbox. libvirt, sushy-tools,
virtualbmc and Python are not used. [Architecture](architecture.md) shows how
the parts fit together.

## Start a lab

The host needs KVM, systemd and Docker or Podman. `bmbox setup` is not needed,
and does not install a container engine.

```yaml
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata:
  name: demo
spec:
  runtime: container   # default: libvirt
  networks:
    - name: pxe
      cidr: 172.30.10.0/24
      dhcp: {}
  nodes:
    - name: node1
      nics: [{network: pxe}]
      bmc: {type: redfish}
```

```bash
sudo bmbox doctor
sudo bmbox up -f topology.yaml
sudo bmbox status
```

`credentials`, `console` and `destroy` work as with libvirt. `render` prints
libvirt XML, which this runtime does not use.

## Power without a BMC

A node need not have a BMC. `power` controls it from the host, as root:

```bash
sudo bmbox power on node1          # also: off, cycle, status
```

`off` and `cycle` cut the power, as a BMC does: the operating system does not
shut down first. With libvirt, use `virsh`.

## GPUs of the host

bmbox cannot give a node a real GPU yet, only [made-up ones](bmcs.md#made-up-gpus).
`bmbox doctor` already tells what a host needs for it, and changes nothing:

```console
$ sudo bmbox doctor
OK    iommu             on, 16 groups
INFO  gpu 0000:01:00.0  NVIDIA 10de:25a2 driver nvidia, IOMMU group 14 with 0000:01:00.1 (10de:2291 driver snd_hda_intel)
                        -> for passthrough, bind to vfio-pci: 0000:01:00.0, 0000:01:00.1 (the host can no longer use them)
```

- **IOMMU group:** the smallest set of devices that can leave the host. A GPU
  goes together with everything in its group.
- **`INFO`:** only needed for passthrough. Labs run without it.

## Docker or Podman

With both installed, bmbox uses Docker. To use Podman, set it for the first
`up`:

```bash
sudo BMBOX_CONTAINER_ENGINE=podman bmbox up -f topology.yaml
```

Later commands find the lab there by themselves.

## Node image

The first `up` pulls the image published with the release, whose digest is
fixed in the binary, or builds it if it cannot. A bmbox you built yourself
always builds it. [Releases](development.md#releases) shows how to check the
image's signature.

`spec.image` replaces it. An image of your own must have QEMU, OVMF, dnsmasq
and iPXE where Debian installs them.

## Good to know

- `up` does not replace the container of a node that is powered on, as that
  would cut its power. Power the node off and run `up` again.
- Restarting the container engine can power nodes off. Run `up` again
  afterwards.
- To change `runtime` for an existing lab, destroy it first. That deletes its
  disks.
- IPMI has no Serial over LAN: use `bmbox console`.
- For containers that do not start, see `docker logs bmbox-<lab>-<node>`.
