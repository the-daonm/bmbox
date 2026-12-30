# bmbox

Virtual bare-metal labs on one Linux host: KVM + UEFI nodes that PXE boot,
each with its own BMC. Go, one binary. `docs/development.md` has the package
layout, `CONTRIBUTING.md` the design rules.

## Direction: "option C"

Nodes run as containers holding their own QEMU, with BMCs built into bmbox.
The goal is a tool the community can use that depends on no other stack: no
libvirt, no OpenStack code (sushy-tools, virtualbmc), no Python. The host needs
only KVM, systemd and Docker or Podman.

It is opt-in (`spec.runtime: container`) next to the libvirt runtime, which
must keep working until it is removed.

| Step | Status |
|---|---|
| Runtime interface (`pkg/engine/runtime.go`) | done |
| Node container, image, disks, console (`pkg/node`, `pkg/container`) | done |
| Built-in Redfish: power, boot device, TLS, sessions (`pkg/node/redfish*.go`) | done |
| dnsmasq and iPXE from the node image (`pkg/engine/dhcp.go`) | done |
| Built-in IPMI over `lanplus`: power and boot device (`pkg/node/ipmi.go`) | done |
| CI against real clients: `ipmitool` and Ironic's `sushy` | done |
| CI against a whole stack: Ironic installing an OS over PXE and virtual media (`scripts/e2e-ironic.sh`) | done |
| Podman in CI | done |
| Signed node image published with releases (`release.yml`) | done, since v0.2.0 |
| Redfish virtual media (`pkg/node/media.go`) | done |
| CI: Metal3 inspecting, installing and cleaning a node (`scripts/e2e-metal3.sh`) | done |
| CI: MAAS commissioning over Redfish and IPMI, and deploying (`scripts/e2e-maas.sh`) | done |
| CI: Tinkerbell installing an OS (`scripts/e2e-tinkerbell.sh`) | done |
| Guide and example: bmbox nodes in an existing Ironic (`docs/ironic.md`) | done |
| Made-up GPUs in the Redfish inventory (`pkg/node/redfish_gpu.go`) | done |
| A node gets a GPU of the host that is bound to `vfio-pci` (`pkg/engine/passthrough.go`) | done, no physical GPU tested yet |
| Rest of GPU passthrough: Redfish inventory, binding, several GPUs | next |
| IPMI Serial over LAN | later |
| Container runtime becomes the default, libvirt deprecated (0.3.0), then removed (0.4.0), see `docs/roadmap.md` | later |

Rules for the container runtime:
- Nothing new on the host: what a lab needs goes in the image
  (`pkg/container/Dockerfile`), which is tagged with a digest of that file
  and of the published image a release pins.
- Never `--privileged`: drop all capabilities and add back only what is used.
- Only touch containers that carry bmbox's labels for the lab, never by name
  alone. The host may run Kolla or other containers.
- Replacing a powered-on node's container cuts its power: leave it alone.

## Branches

`main` is the only long-lived branch: work and contributions go there, and
releases are tags on it. `develop` and `daonm/dev` were removed with v0.2.0.
Create a branch when one is needed, and delete it once merged.

## Checks

```bash
make lint test       # before every commit
make e2e-container   # container runtime, needs sudo and Docker or Podman
make e2e-ironic      # Ironic installs an OS, needs 4 GiB of free memory
make e2e-metal3      # Metal3 does, from a kind cluster, needs 8 GiB of free memory
make e2e-maas        # MAAS does, from its snaps, needs 12 GiB of free memory
make e2e-tinkerbell  # Tinkerbell does, needs 8 GiB of free memory
make e2e             # libvirt runtime, needs sudo and `bmbox setup`
```

CI runs the end-to-end tests that a pull request's files need, and all of them
on `main`: `scripts/ci-changes.sh` decides. The tests of Metal3, MAAS and
`bmbox setup` on each distribution only run on `main` and for changes to their
own files. Runs from forks wait for a maintainer's approval. A change to what happens on the
host needs a check in the matching script.

## Commits

One purpose per commit, `area: what changed`, and a changelog entry for what
users notice.
