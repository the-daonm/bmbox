#!/usr/bin/env bash
# Prints which tests a change needs, as outputs of a GitHub Actions step:
# git diff --name-only BASE | scripts/ci-changes.sh
# Without input that is all of them, as on main. For a file it does not know
# that is all but the slow ones: a new file must be named here before it can
# skip a test.
set -eu -o pipefail
FAST="libvirt container ironic tinkerbell"
# Pull requests only run these for their own files.
SLOW="setup metal3 maas"
ALL="$FAST $SLOW"
need=" "
files=0
while read -r f; do
	files=$((files + 1))
	case $f in
	# Unit tests and the documentation workflow cover these.
	*_test.go | *.md | docs/* | examples/* | mkdocs.yml | LICENSE) ;;
	.github/ISSUE_TEMPLATE/* | .github/dependabot.yml | .github/workflows/docs.yml) ;;
	.github/workflows/e2e.yml) need+="$ALL " ;;
	.github/workflows/ci.yml) need+="setup " ;;
	scripts/e2e.sh) need+="libvirt " ;;
	scripts/e2e-container.sh | scripts/e2e-sushy.py | scripts/push-node-image.sh) need+="container " ;;
	# Metal3's and Tinkerbell's tests use the downloads of Ironic's.
	scripts/e2e-ironic.* | scripts/cirros-serial.py) need+="ironic tinkerbell metal3 " ;;
	scripts/e2e-metal3.sh) need+="metal3 " ;;
	scripts/e2e-tinkerbell.sh) need+="tinkerbell " ;;
	scripts/e2e-maas.sh) need+="maas " ;;
	# Only one of the two runtimes.
	pkg/setup/* | cmd/setup.go) need+="setup libvirt " ;;
	pkg/hypervisor/* | pkg/engine/libvirt.go) need+="libvirt " ;;
	pkg/node/* | pkg/container/* | pkg/engine/container.go) need+="container ironic tinkerbell " ;;
	*) need+="$FAST " ;;
	esac
done
[ $files -gt 0 ] || need=" $ALL "
for t in $ALL; do
	[[ $need = *" $t "* ]] && echo "$t=true" || echo "$t=false"
done
