# Give a node a real GPU

With `runtime: container`, a node can have a GPU of the host: its operating
system finds it on the PCI bus and uses the vendor's driver. To only test tools
that find GPU servers through the BMC, use [made-up GPUs](bmcs.md#made-up-gpus)
instead, which need no hardware.

!!! note "How it is tested"
    A virtual machine with an IOMMU and an emulated AMD card, whose registers
    the node reads. No physical GPU has been tested yet.

## What the host needs

- An IOMMU (VT-d or AMD-Vi), turned on in the firmware.
- A GPU that the host can do without. Its display must not be on it.
- Enough free memory: all of the node's memory is reserved while it is on.

`bmbox doctor` tells what is missing, and changes nothing:

```console
$ sudo bmbox doctor
OK    iommu             on, 16 groups
INFO  gpu 0000:01:00.0  NVIDIA 10de:25a2 driver nvidia, IOMMU group 14 with 0000:01:00.1 (10de:2291 driver snd_hda_intel)
                        -> for passthrough, bind to vfio-pci: 0000:01:00.0, 0000:01:00.1 (the host can no longer use them)
```

A GPU leaves the host together with everything in its IOMMU group. `INFO` lines
are only about passthrough: labs run without it.

## Bind the GPU to vfio-pci

bmbox does not take a GPU from the host. Reserve it at boot, with the
vendor:device IDs that `doctor` shows:

```bash
printf '%s\n' 'options vfio-pci ids=10de:25a2,10de:2291' \
  'softdep nvidia pre: vfio-pci' 'softdep nouveau pre: vfio-pci' \
  'softdep snd_hda_intel pre: vfio-pci' | sudo tee /etc/modprobe.d/bmbox-gpu.conf
echo vfio-pci | sudo tee /etc/modules-load.d/bmbox-gpu.conf
```

Rebuild the initramfs (`update-initramfs -u`, `dracut -f` or `mkinitcpio -P`)
and reboot. Then `doctor` says `ready for passthrough`.

!!! warning
    This takes every GPU with these IDs from the host. If it has several of the
    same model and needs one of them, do not use `ids`: set `driver_override`
    of the one GPU in `/sys/bus/pci/devices` at boot.

To give the GPU back to the host, delete the two files, rebuild the initramfs
and reboot.

## Add it to the node

```yaml
spec:
  runtime: container
  nodes:
    - name: gpu1
      memory: 16GiB
      nics: [{network: pxe}]
      gpus:
        - address: "0000:01:00.0"
```

```bash
sudo bmbox up -f topology.yaml
sudo bmbox power on gpu1
```

`up` stops before it makes any network or node if the GPU is not there or not
ready. Two nodes cannot
have the same GPU, or GPUs that share an IOMMU group.

In the node, `lspci -nn` shows the GPU. Install the vendor's driver as on a
physical server.

## Good to know

- The node's container gets the device files of that IOMMU group and may lock
  memory. It is still not privileged.
- A GPU can use the host's memory only as far as the IOMMU lets it, which is
  the node's own.
- The BMC does not list real GPUs yet.
- If two labs name the same GPU, the second node does not power on. See
  `docker logs bmbox-<lab>-<node>`.
