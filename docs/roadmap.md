# Roadmap

Small releases, each one thing that works on its own. The order can change,
and there are no dates. What is released is in the [changelog](changelog.md).

A patch release (`0.2.1`) never changes what an existing topology does.
Changes that do wait for a minor one (`0.3.0`).

## GPU inventory

| Version | What | Done when |
|---|---|---|
| 0.2.1 | Made-up GPUs in the Redfish inventory (`nodes[].gpus`). Written, not released | CI's sushy check finds them on Docker and Podman |
| 0.2.2 | `spec.defaults.gpus`, and an example topology of a GPU cluster | Nodes inherit them, and `gpus: []` on a node opts out |
| 0.2.3 | Ironic end-to-end test covers GPUs | `pci_devices` of the inspected node has them, and its CPU count is still right |

## Daily use

| Version | What | Done when |
|---|---|---|
| 0.2.4 | `bmbox power on\|off\|cycle\|status NODE`, with the container runtime | It works on a node without a BMC, over the agent's control socket |

## PCI passthrough

Needs a host with an IOMMU and a GPU to spare. CI has neither, so each release
here is also tested by hand, and the changelog says on what hardware.

| Version | What | Done when |
|---|---|---|
| 0.2.5 | `bmbox doctor` reports the IOMMU, its groups and the driver of each GPU | It says what is missing for passthrough, and changes nothing |
| 0.2.6 | A node gets a real GPU by PCI address, if it is already bound to `vfio-pci` | `lspci` and the vendor's driver work in the node; the container has only that GPU's `/dev/vfio` devices and is not privileged |
| 0.2.7 | The Redfish inventory shows the real GPU | Its IDs match those `lspci` prints on the host |
| 0.2.8 | bmbox binds the GPU to `vfio-pci` and gives it back | `destroy` restores the driver it had; `up` refuses a GPU in use, or one that shares its IOMMU group with other devices |
| 0.2.9 | Several GPUs per node, and GPUs with large memory | A node with two GPUs runs a job on both |

## IPMI Serial over LAN

| Version | What | Done when |
|---|---|---|
| 0.2.10 | The agent shares the serial console between clients | Two `bmbox console` sessions see the same output |
| 0.2.11 | Serial over LAN, built into the IPMI BMC | `ipmitool sol activate` shows the boot and accepts input, in CI, with a `bmbox console` open beside it |

## Replacing libvirt

| Version | What | Done when |
|---|---|---|
| 0.2.12 | Guide to move a lab from libvirt to containers | Someone can follow it, and it says that disks are not kept |
| 0.2.13 | `up` announces that the default will change, if `spec.runtime` is not set | Setting either runtime silences it |
| 0.3.0 | `container` is the default and no longer experimental, `libvirt` is deprecated | Existing libvirt labs still come up and can be destroyed without editing their topology |
| 0.3.1 | `up` and `doctor` warn about labs that still use libvirt | The warning names the lab and links to the guide |
| 0.3.2 | `bmbox setup` no longer installs libvirt unless asked | A new host gets only what the container runtime needs |
| 0.3.3 and on | Fixes for what people meet when they move | No open bug keeps a lab on libvirt |
| 0.4.0 | The libvirt runtime is removed, with sushy-tools, virtualbmc and Python | bmbox refuses a libvirt lab with a clear message, and leaves it alone |

## Towards 1.0

1.0 adds no features. It promises that topologies and commands keep working.

| Version | What | Done when |
|---|---|---|
| 0.4.1 | Clean-up of code and documentation that only libvirt needed | Nothing refers to it but the changelog and the guide |
| 0.4.2 | Upgrades are tested | CI starts a lab with the previous release, and the new one takes it over without losing a disk |
| 0.4.3 | JSON output of `status`, `list` and `credentials` is documented | A test fails if a field changes or disappears |
| 0.4.4 and on | Fixes | |
| 0.5.0 | Last changes to the topology format, as `bmbox.io/v1beta1`. Skipped if there are none | `v1alpha1` topologies are still read |
| 1.0.0 | The topology format is `bmbox.io/v1`, and stable | The release before it needed no incompatible change |

## Every release

1. `make lint test` passes, and all end-to-end tests pass in CI.
2. What users notice is in the documentation and the changelog.
3. `Unreleased` in the changelog becomes the version, then its tag is pushed
   (see [releases](development.md#releases)).
