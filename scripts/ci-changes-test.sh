#!/usr/bin/env bash
# Tests ci-changes.sh.
set -eu -o pipefail
cd "$(dirname "$0")"
fail=0
# want "TESTS" FILE...: the tests that changing the files needs.
want() {
	local tests=$1 got
	shift
	got=$(printf '%s\n' "$@" | sed '/^$/d' | ./ci-changes.sh | sed -n 's/=true$//p' | xargs)
	[ "$got" = "$tests" ] || { echo "$*: got '$got', want '$tests'" >&2; fail=1; }
}
fast="setup libvirt container ironic"
all="$fast metal3"
want "$all" ""
want "" README.md docs/roadmap.md CHANGELOG.md mkdocs.yml examples/gpu.yaml pkg/node/node_test.go
want "setup libvirt" pkg/setup/setup.go
want "container ironic" docs/bmcs.md pkg/node/redfish.go
want "metal3" scripts/e2e-metal3.sh
want "ironic metal3" scripts/e2e-ironic.sh
want "libvirt container" scripts/e2e.sh scripts/e2e-sushy.py
want "$fast" pkg/network/bridge.go
want "$fast" go.mod
want "$all" .github/workflows/e2e.yml
want "$fast" README.md something-new
[ $fail = 0 ] && echo "ok"
