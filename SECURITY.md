# Security policy

bmbox runs as root and manages bridges, firewall rules, systemd units and
BMC credentials, so security reports are taken seriously.

## Reporting a vulnerability

Please do not open a public issue. Report it privately through GitHub:
**Security → Report a vulnerability** on
https://github.com/the-daonm/bmbox. Include the affected version
(`bmbox --version`), impact, prerequisites and concise reproduction steps.
Do not include real passwords, private keys, or credentials in the report;
use redacted examples.

The maintainers aim to acknowledge reports within a week. Fixes are released
as soon as they are ready, and reporters are credited unless they prefer
otherwise.

## Supported versions

Security fixes go to the latest release.

## Scope notes

- BMCs listen on `127.0.0.1` by default. Binding them to another address
  exposes power control to clients that can reach that address. Restrict
  access at the network layer and use TLS (the default for Redfish).
- `tls: false` disables Redfish HTTPS; use it only on a trusted isolated
  network. IPMI has no TLS and IPMI 2.0 has known weaknesses (including
  RAKP hash disclosure). Do not expose IPMI to untrusted networks; prefer
  Redfish where possible.
