# Contributing to bmbox

Thanks for helping. Bug reports, fixes, features and docs are all welcome.

## Before you start

- For a bug, open an issue with `bmbox --version`, `sudo bmbox doctor`
  output, the topology with passwords and other secrets removed, and what you
  expected. Do not post passwords, private keys or BMC credentials.
- For a larger change, open an issue first so we can agree on the approach.
- For a security vulnerability, use the private reporting process in
  [SECURITY.md](SECURITY.md), not a public issue.

## Development setup

You need Go (see `go.mod`) and, for the end-to-end test, a Linux host with
KVM, libvirt and sudo:

```bash
make build && sudo bin/bmbox setup   # once per host
make lint test                       # before every pull request
make e2e                             # when you touch anything that runs on the host
```

The end-to-end test creates and destroys its own lab, and fails if it
changed anything else on the host. It is safe on a host with other VMs.

## Pull requests

Contribute from a fork and a short-lived branch:

```bash
git clone https://github.com/<you>/bmbox.git
cd bmbox
git remote add upstream https://github.com/the-daonm/bmbox.git
git fetch upstream
git switch -c docs/short-description upstream/develop
```

Push the branch to your fork and open a pull request against `develop` in
`the-daonm/bmbox`. Keep each pull request focused; split unrelated work.

- One purpose per commit: a fix, a feature, a refactor, docs. Split
  unrelated changes into separate commits.
- Commit messages: `area: what changed` on the first line (areas are
  package names, `cli`, `e2e`, `docs`, `ci`...), then why, wrapped at 72
  columns.
- Add or update unit tests with the code. Anything that changes what
  happens on the host also needs an end-to-end check in `scripts/e2e.sh`.
- Keep user-facing behaviour documented in the README and update
  `CHANGELOG.md` under `Unreleased` when appropriate.
- Run `make lint test` before submitting. If host behaviour changes, also
  run `make e2e`; include the commands and results in the pull request.
- Keep the pull request description and checklist from the repository
  template, and only mark checks that you actually ran.

## Design rules

- `up` converges and can be run again at any time. It must never wipe a
  disk or NVRAM that exists.
- bmbox only removes what it can prove it created: resources carry an owner
  tag (bridge alias, domain metadata, unit description, rule comment).
- Check everything that can fail before changing the host, so a bad
  topology leaves nothing half-created.
- Secrets are written readable by root only, and never logged.

By contributing you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE).
