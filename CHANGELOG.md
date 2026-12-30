# Changelog

Notable changes. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions
follow [Semantic Versioning](https://semver.org/). Before 1.0, minor
versions may change behaviour.

## [Unreleased]

## [0.2.7] - 2026-12-30

### Added
- `gpus: [{address: "0000:01:00.0"}]` gives a node with `runtime: container` a
  GPU of the host that is bound to `vfio-pci`, see
  [the guide](https://the-daonm.github.io/bmbox/gpu/). Tested with an emulated
  card, not with a physical GPU yet.

## [0.2.6] - 2026-12-30

### Added
- `bmbox doctor` reports the IOMMU and, for each GPU of the host, its driver,
  its IOMMU group and what it needs for passthrough, which is not in bmbox yet.
  These lines have a new status, `info`, and never make `doctor` fail.

## [0.2.5] - 2026-12-30

### Added
- `bmbox power on|off|cycle|status NODE` controls the power of a node with
  `runtime: container` from the host, also of one without a BMC.

### Changed
- With `runtime: container`, `console` on a node that is off suggests
  `bmbox power on` instead of a call to its BMC.

## [0.2.4] - 2026-12-30

### Added
- The Ironic guide shows how inspection finds [made-up GPUs](https://the-daonm.github.io/bmbox/ironic/#gpu-servers),
  which CI now checks.

## [0.2.3] - 2026-12-30

### Added
- A guide to [use nodes with MAAS](https://the-daonm.github.io/bmbox/maas/),
  which CI now deploys Ubuntu with.
- A guide to [use nodes with Tinkerbell](https://the-daonm.github.io/bmbox/tinkerbell/),
  which CI now installs an operating system with.

### Fixed
- With `runtime: container`, BMCs can listen on ports below 1024, such as
  IPMI's own 623. Nodes with such a port did not start.

## [0.2.2] - 2026-12-30

### Added
- `spec.defaults.gpus` gives made-up GPUs to every node that does not set its
  own, and `examples/gpu.yaml` is a small GPU cluster.

## [0.2.1] - 2026-12-30

### Added
- `nodes[].gpus` lists made-up GPUs in the Redfish inventory of a node, with
  `runtime: container`, to test tools that find GPU servers through the BMC.
  The node's operating system does not see them.

## [0.2.0] - 2026-12-24

### Added
- `spec.runtime: container` (experimental): each node is a Docker or Podman
  container with its own QEMU and a Redfish or IPMI BMC built into bmbox,
  without libvirt, sushy-tools or virtualbmc. The lab's dnsmasq runs in a
  container too, with iPXE from the node image, so the host needs only KVM,
  systemd and a container engine. Its Redfish BMC also takes session logins
  and lists processors and disks, for Tinkerbell and for Ironic's hardware
  inspection, and has a virtual CD drive that boots ISO images by URL
  (virtual media). `BMBOX_CONTAINER_ENGINE` picks Docker or Podman when a lab is
  created, and later commands use the same one. Releases pull a signed node
  image from `ghcr.io/the-daonm/bmbox-node`, pinned by digest, and build it
  when they cannot.
- `bmbox doctor` checks for Docker or Podman, and only warns about a missing
  libvirt when labs can run in containers.

### Changed
- Expanded contributor onboarding and BMC documentation with fork/PR steps,
  safer credential examples, and network exposure guidance.
- IPMI user names longer than the 16 characters IPMI allows are refused.

### Fixed
- The lab's dnsmasq no longer overwrites the PID file of the host's own
  dnsmasq.
- `bmbox doctor` no longer warns that iPXE needs dnsmasq when dnsmasq is
  only known from the remembered tool paths.
- `bmbox up` now reports corrupt or incompatible previous lab state instead
  of silently replacing it and losing recovery history.
- `bmbox destroy` no longer restores shared sysctls when another lab's state
  cannot be read, preventing an unsafe restore decision.
- Destroy plans now preserve stale network bridges while applying the current
  topology's external/bridge settings, so renamed or converted networks are cleaned safely.
- `bmbox status` now reports DHCP lease-file read errors instead of silently
  showing nodes with no IP address.
- Topologies may reuse an explicit BMC port on distinct bind addresses while
  still rejecting duplicate or wildcard-conflicting listeners.
- Topology parsing now rejects extra YAML documents instead of silently
  ignoring them.
- Firewall rule discovery and cleanup now report inspection errors instead
  of treating inaccessible rules as an empty chain.
- `bmbox setup`, `up`, and `doctor` now report malformed or unreadable
  remembered tool paths instead of silently treating them as empty.
- `bmbox up` no longer silently replaces unreadable BMC passwords or a
  damaged/incomplete Redfish CA identity.
- Workspace, netboot and systemd atomic writes now use unique temporary files,
  preventing concurrent writes from corrupting or racing to rename shared temp files.

## [0.1.0] - 2026-10-26

First public release.

### Added
- `bmbox setup`: installs the packages bmbox needs, starts libvirt, and
  installs sushy-tools and virtualbmc at tested versions.
- `bmbox doctor`: checks the host and every lab, with fixes.
- `bmbox credentials`: BMC endpoints, usernames, passwords and CA.
- Labs come back after a host reboot (`bmbox-<lab>-boot.service`, opt
  out with `spec.autostart: false`). `up --lab NAME` re-applies the saved
  topology.
- Redfish BMCs over HTTPS with certificates from a per-host CA
  (`bmc.tls`, default on).
- BMC passwords from `passwordFile` or `passwordEnv`.
- `--output json` for `status`, `list`, `credentials` and `doctor`.
- `--quiet`, `--verbose`, and timestamped progress outside a terminal.
- `--version` shows the commit and build date.
- Release packages (.deb, .rpm, tarball) and CI: lint and unit tests, the
  end-to-end test on GitHub-hosted runners for every pull request, and
  `bmbox setup` on Debian, Ubuntu, Fedora, RHEL 10 and Arch.
- Dependabot updates for Go modules, actions and the BMC emulators;
  patch and minor updates merge once the checks pass.

### Changed
- BMCs without a password get a generated one instead of `password`. Run
  `sudo bmbox credentials` after upgrading.
- Redfish endpoints are `https://` by default.
- State lives in `/var/lib/bmbox` for every user of the host instead of
  `~/.bmbox`. Existing labs are moved by their next `up`.
- `state.json` carries a format version. A state from a newer bmbox is
  refused.
- The Go module path is `github.com/the-daonm/bmbox`.
- Lab names `labs`, `tools` and `ca` are reserved.

### Fixed
- `setup` keeps host Python packages out of its virtualenv, so a
  host-wide install (an incompatible openstacksdk, say) cannot break the
  Redfish BMC.
- `setup` recognises installed Fedora/RHEL packages by what they provide
  (iptables as iptables-nft), and refuses Python older than 3.10.

### Before 0.1.0
- Topology, bridges, libvirt domains with UEFI and serial console, storage,
  per-node Redfish/IPMI BMCs, destroy and status, DHCP and iPXE netboot,
  traffic on lab bridges under `bridge-nf-call-iptables`, orphan detection
  and `--prune`.

[Unreleased]: https://github.com/the-daonm/bmbox/compare/v0.2.7...HEAD
[0.2.7]: https://github.com/the-daonm/bmbox/compare/v0.2.6...v0.2.7
[0.2.6]: https://github.com/the-daonm/bmbox/compare/v0.2.5...v0.2.6
[0.2.5]: https://github.com/the-daonm/bmbox/compare/v0.2.4...v0.2.5
[0.2.4]: https://github.com/the-daonm/bmbox/compare/v0.2.3...v0.2.4
[0.2.3]: https://github.com/the-daonm/bmbox/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/the-daonm/bmbox/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/the-daonm/bmbox/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/the-daonm/bmbox/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/the-daonm/bmbox/releases/tag/v0.1.0
