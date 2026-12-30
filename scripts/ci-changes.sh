#!/usr/bin/env bash
# Prints which tests a change needs, as outputs of a GitHub Actions step:
# git diff --name-only BASE | scripts/ci-changes.sh
# Without input, or for a file it does not know, that is all of them: a new
# file must be named here before it can skip a test.
set -eu -o pipefail
ALL="setup libvirt container ironic metal3"
need=" "
files=0
while read -r f; do
	files=$((files + 1))
	case $f in
	# Unit tests and the documentation workflow cover these.
	*_test.go | *.md | docs/* | examples/* | mkdocs.yml | LICENSE) ;;
	.github/ISSUE_TEMPLATE/* | .github/dependabot.yml | .github/workflows/docs.yml) ;;
	.github/workflows/ci.yml) need+="setup " ;;
	scripts/e2e.sh) need+="libvirt " ;;
	scripts/e2e-container.sh | scripts/e2e-sushy.py | scripts/push-node-image.sh) need+="container " ;;
	# Metal3's test uses the downloads of Ironic's.
	scripts/e2e-ironic.* | scripts/cirros-serial.py) need+="ironic metal3 " ;;
	scripts/e2e-metal3.sh) need+="metal3 " ;;
	# Only one of the two runtimes.
	pkg/setup/* | pkg/hypervisor/* | pkg/engine/libvirt.go) need+="setup libvirt " ;;
	pkg/node/* | pkg/container/* | pkg/engine/container.go) need+="container ironic metal3 " ;;
	*) need+="$ALL " ;;
	esac
done
[ $files -gt 0 ] || need=" $ALL "
for t in $ALL; do
	[[ $need = *" $t "* ]] && echo "$t=true" || echo "$t=false"
done
