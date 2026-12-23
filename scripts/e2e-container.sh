#!/usr/bin/env bash
# End-to-end test of the container runtime: BMBOX=bin/bmbox scripts/e2e-container.sh
# Uses its own lab, "e2ec". Needs sudo, KVM, curl, python3 and Docker or Podman.
set -u -o pipefail
BMBOX=$(realpath "${BMBOX:-bin/bmbox}")
LAB=e2ec
N=bmbox-$LAB-n1
ENGINE=${BMBOX_CONTAINER_ENGINE:-$(command -v docker || command -v podman)} || { echo "no docker or podman" >&2; exit 2; }
TMP=$(mktemp -d)
bm() { sudo env BMBOX_CONTAINER_ENGINE="$ENGINE" "$BMBOX" "$@"; }
# Building the node image can outlast sudo's timeout, and a password prompt
# in the middle of the test looks like a hang: ask now and keep it fresh.
sudo -v || { echo "sudo is required" >&2; exit 2; }
while sleep 60; do sudo -n -v 2>/dev/null || exit; done &
KEEPALIVE=$!
trap 'bm destroy --lab $LAB >/dev/null 2>&1; kill $KEEPALIVE 2>/dev/null; rm -rf "$TMP"' EXIT
topo() { cat <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  networks: [{name: pxe}]
  nodes:
    - {name: n1, cpus: $1, memory: 1GiB, nics: [{network: pxe}], bmc: {port: 8395}}
YAML
}
topo 1 >"$TMP/t.yaml"; topo 2 >"$TMP/t2.yaml"
pass=0
fail=0
check() {
	local d=$1; shift
	if "$@" >"$TMP/out" 2>&1; then
		echo "PASS  $d"; pass=$((pass + 1))
	else
		echo "FAIL  $d"; fail=$((fail + 1))
		{ tail -5 "$TMP/out"; echo "container log:"; sudo "$ENGINE" logs --tail 10 $N 2>&1; } | sed 's/^/      /'
	fi
}
wait_for() { for _ in $(seq "$1"); do "${@:2}" && return 0; sleep 1; done; return 1; }
id() { sudo "$ENGINE" inspect -f '{{.Id}}' $N 2>/dev/null; }

check "up" bm up -f "$TMP/t.yaml"
bm credentials --lab $LAB -o json >"$TMP/creds"
cred() { python3 -c "import json,sys; print(json.load(open('$TMP/creds'))[0]['$1'])"; }
URL=$(cred endpoint); CA=$(cred caCert); PW=$(cred password)
rf() { curl -sf -m 40 --cacert "$CA" -u "admin:$PW" "$@"; }
power() { rf "$URL" | grep -q "\"PowerState\":\"$1\""; }
reset() { rf -X POST -d "{\"ResetType\":\"$1\"}" "$URL/Actions/ComputerSystem.Reset"; }
check "the node waits powered off" power Off
check "a wrong password is refused" bash -c "[ \$(curl -s -o /dev/null -w '%{http_code}' --cacert '$CA' -u admin:wrong '$URL') = 401 ]"
check "power on" reset On
check "status shows it running" bash -c "sudo '$BMBOX' status --lab $LAB | grep -q '^n1 *running .*active'"
check "the firmware starts PXE on the serial console" wait_for 30 sudo grep -aq PXE /run/bmbox/$LAB/n1.serial.log
ID=$(id)
check "up with a change leaves a powered-on node alone" bm up -f "$TMP/t2.yaml"
check "same container, still on" bash -c "[ '$ID' = '$(id)' ]"
check "still powered on" power On
check "power off" reset ForceOff
check "powered off" power Off
check "up applies the change now" bm up -f "$TMP/t2.yaml"
NEW=$(id)
check "container was replaced" test "$ID" != "$NEW"
check "up again changes nothing" bm up -f "$TMP/t2.yaml"
check "same container" test "$NEW" = "$(id)"
check "destroy" bm destroy --lab $LAB
check "no container, disk or bridge left" bash -c "! sudo $ENGINE inspect $N && ! sudo test -e /var/lib/bmbox/disks/$LAB && ! ip link show bmb-$LAB-pxe"
printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
