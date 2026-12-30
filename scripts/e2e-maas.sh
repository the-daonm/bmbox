#!/usr/bin/env bash
# Deploys Ubuntu with MAAS on a node of the container runtime:
# BMBOX=bin/bmbox scripts/e2e-maas.sh
# MAAS serves DHCP and netboot on a bridge of its own, where bmbox attaches
# two nodes. It commissions one over Redfish and one over IPMI, then deploys
# the first and releases it again.
# Uses its own lab, "e2es", and bridge. Needs sudo, KVM, snapd, curl, python3,
# Docker or Podman, 12 GiB of free memory, and downloads 1 GiB. It installs
# the maas and maas-test-db snaps and removes them: it refuses to run on a
# host that has them.
set -eu -o pipefail
BMBOX=$(realpath "${BMBOX:-bin/bmbox}")
LAB=e2es
BRIDGE=e2es-pxe
SUBNET=172.30.94.0/24
GATEWAY=172.30.94.1
MAC1=52:54:00:94:00:01
MAC2=52:54:00:94:00:02
CHANNEL=3.7/stable
SERIES=noble
URL=http://$GATEWAY:5240/MAAS
for tool in curl python3 snap; do
	command -v $tool >/dev/null || { echo "missing required tool: $tool" >&2; exit 2; }
done
for s in maas maas-test-db; do
	! snap list $s >/dev/null 2>&1 || { echo "the $s snap is already installed; refusing to touch it" >&2; exit 2; }
done
TMP=$(mktemp -d)

bm() { sudo env ${BMBOX_CONTAINER_ENGINE:+BMBOX_CONTAINER_ENGINE="$BMBOX_CONTAINER_ENGINE"} "$BMBOX" "$@"; }
say() { printf '[%4ds] %s\n' $SECONDS "$*"; }
api() { maas e2e "$@"; }
# json EXPRESSION: evaluates it with the JSON of stdin as d.
json() { python3 -c 'import json,sys; d=json.load(sys.stdin); print(eval(sys.argv[1]))' "$1"; }
sudo -v || { echo "sudo is required" >&2; exit 2; }
while sleep 60; do sudo -n -v 2>/dev/null || exit; done &
KEEPALIVE=$!
cleanup() {
	rc=$?
	set +e
	if [ $rc != 0 ]; then
		echo "--- machines"; api machines read 2>&1 | json '[(m["hostname"], m["status_name"], m["status_message"], m["power_state"]) for m in d]'
		for id in ${ID1:-} ${ID2:-}; do
			echo "--- events of $id"; api events query id="$id" limit=30 level=DEBUG 2>&1 | json '"\n".join("%s %s %s" % (e["created"], e["type"], e["description"][:300]) for e in d["events"])'
			echo "--- failed scripts of $id"
			api node-script-results read "$id" 2>&1 | json '[(r["name"], r["status_name"]) for s in d for r in s["results"] if r["status_name"] not in ("Passed", "Skipped")]'
		done
		echo "--- maas"; sudo journalctl -u 'snap.maas.*' --no-pager -n 400 2>&1 | grep -iE 'error|critical|fail|traceback|power|dhcp' | tail -60 | cut -c1-400
		for n in n1 n2; do echo "--- serial console of $n"; tail -c 5000 "$TMP/$n.log" 2>/dev/null | tr -d '\033\r'; done
	fi
	sudo pkill -f "tail -n [+]1 -F /run/bmbox/$LAB/"
	bm destroy --lab $LAB >/dev/null 2>&1
	sudo snap remove --purge maas >/dev/null 2>&1
	sudo snap remove --purge maas-test-db >/dev/null 2>&1
	sudo ip link del $BRIDGE 2>/dev/null
	sudo ip link del $BRIDGE-up 2>/dev/null
	kill $KEEPALIVE 2>/dev/null
	rm -rf "$TMP"
	[ $rc = 0 ] && echo "PASS  MAAS deployed an operating system" || echo "FAIL  exit code $rc"
	exit $rc
}
trap cleanup EXIT

# wait_status ID STATUS SECONDS: until MAAS says so, or that it failed.
wait_status() {
	local end=$((SECONDS + $3)) status seen=
	while [ $SECONDS -lt $end ]; do
		status=$(api machine read "$1" | json 'd["hostname"] + ": " + d["status_name"]')
		[ "$status" = "$seen" ] || say "  $status"
		seen=$status
		case $status in
		*": $2") return 0 ;;
		*Failed* | *Broken*) echo "want $2" >&2; return 1 ;;
		esac
		sleep 5
	done
	echo "still $seen after $3 seconds, want $2" >&2
	return 1
}
# wait_power ID STATE: what the BMC tells MAAS.
wait_power() {
	local state
	for _ in $(seq 30); do
		state=$(api machine query-power-state "$1" | json 'd["state"]')
		[ "$state" != "$2" ] || return 0
		sleep 2
	done
	echo "MAAS sees the power $state, want $2" >&2
	return 1
}

# MAAS only sees networks that are there when it starts. The dummy port keeps
# the bridge up while no node is on.
sudo ip link add $BRIDGE type bridge
sudo ip link add $BRIDGE-up type dummy
sudo ip link set $BRIDGE-up master $BRIDGE up
sudo ip addr add $GATEWAY/24 dev $BRIDGE
sudo ip link set $BRIDGE up

# One after the other, and again if it fails: the install hook of maas-test-db
# can run into "install-snap change in progress". snapd undoes a failed install.
install_snap() {
	for try in 1 2 3; do
		sudo snap install "$1" --channel=$CHANNEL >/dev/null && return 0
		say "installing $1 failed (try $try)"
		sleep 10
	done
	return 1
}
install_snap maas-test-db
install_snap maas
say "installed $(snap list maas | awk 'NR == 2 {print "maas " $2}')"
cat >"$TMP/lab.yaml" <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  defaults: {cpus: 2, memory: 4GiB}
  networks: [{name: pxe, external: true, bridge: $BRIDGE}]
  nodes:
    - {name: n1, nics: [{network: pxe, mac: "$MAC1"}], bmc: {type: redfish, address: $GATEWAY, port: 8394}}
    # MAAS has no setting for the port of an IPMI BMC.
    - {name: n2, nics: [{network: pxe, mac: "$MAC2"}], bmc: {type: ipmi, address: $GATEWAY, port: 623}}
YAML
bm up -f "$TMP/lab.yaml"
bm credentials --lab $LAB -o json >"$TMP/creds"
password() { python3 -c 'import json,sys; print(next(c["password"] for c in json.load(open(sys.argv[1])) if c["node"] == sys.argv[2]))' "$TMP/creds" "$1"; }
for n in n1 n2; do
	touch "$TMP/$n.log"
	sudo tail -n +1 -F /run/bmbox/$LAB/$n.serial.log >"$TMP/$n.log" 2>/dev/null &
done

sudo maas init region+rack --database-uri maas-test-db:/// --maas-url $URL >"$TMP/init.log" 2>&1 </dev/null || { cat "$TMP/init.log"; exit 1; }
sudo maas createadmin --username e2e --password "$(python3 -c 'import secrets; print(secrets.token_hex(16))')" --email e2e@example.invalid
for _ in $(seq 60); do
	curl -sf $URL/api/2.0/version/ >/dev/null && break
	sleep 2
done
maas login e2e $URL/api/2.0/ "$(sudo maas apikey --username e2e)" >/dev/null
say "maas is up"
api maas set-config name=completed_intro value=true >/dev/null
api maas set-config name=kernel_opts value=console=ttyS0 >/dev/null
# It only imports the series it commissions with.
api boot-resources import >/dev/null || true

for _ in $(seq 60); do
	RACK=$(api rack-controllers read | json 'd[0]["system_id"] if d else ""')
	VLAN=$(api subnets read | json "' '.join(str(s['vlan'][k]) for s in d if s['cidr'] == '$SUBNET' for k in ('fabric_id', 'vid'))")
	[ -z "$RACK" ] || [ -z "$VLAN" ] || break
	sleep 5
done
[ -n "$VLAN" ] || { echo "MAAS did not find $SUBNET" >&2; exit 1; }
api ipranges create type=dynamic start_ip=172.30.94.100 end_ip=172.30.94.200 >/dev/null
# shellcheck disable=SC2086 # fabric and VLAN
api vlan update $VLAN dhcp_on=true primary_rack="$RACK" >/dev/null
say "MAAS serves DHCP on $BRIDGE"

for i in $(seq 180); do
	images=$(api boot-resources read | json "[r['name'] for r in d if r['name'] == 'ubuntu/$SERIES' and r['architecture'].startswith('amd64')]")
	importing=$(api boot-resources is-importing)
	[ "$images" = "[]" ] || [ "$importing" != false ] || break
	[ "$i" != 180 ] || { echo "the images are not there after 15 minutes" >&2; exit 1; }
	sleep 5
done
say "imported $SERIES"

# create NAME MAC POWER_TYPE POWER_PARAMETERS: prints its ID.
create() {
	api machines create hostname="$1" architecture=amd64/generic mac_addresses="$2" commission=false \
		power_type="$3" power_parameters="$4" | json 'd["system_id"]'
}
# Without https://, which MAAS 3.7 adds itself but fails to parse.
ID1=$(create n1 $MAC1 redfish "{\"power_address\": \"$GATEWAY:8394\", \"power_user\": \"admin\", \"power_pass\": \"$(password n1)\"}")
ID2=$(create n2 $MAC2 ipmi "{\"power_driver\": \"LAN_2_0\", \"power_boot_type\": \"efi\", \"power_address\": \"$GATEWAY\", \"power_user\": \"admin\", \"power_pass\": \"$(password n2)\"}")
wait_power "$ID1" off
wait_power "$ID2" off
say "MAAS reads the power of both nodes"

say "maas: commission"
for id in $ID1 $ID2; do
	api machine commission "$id" skip_bmc_config=1 testing_scripts=none >/dev/null
done
wait_status "$ID1" Ready 900
wait_status "$ID2" Ready 600
for id in $ID1 $ID2; do
	found=$(api machine read "$id" | json '(d["cpu_count"], d["memory"], [b["size"] >> 30 for b in d["physicalblockdevice_set"]])')
	say "  found $found"
	[ "$found" = "(2, 4096, [20])" ] || { echo "commissioning found other hardware" >&2; exit 1; }
	wait_power "$id" off
done

say "maas: deploy"
marker="installed by maas: $(cat /proc/sys/kernel/random/uuid)"
api machines allocate system_id="$ID1" >/dev/null
api machine deploy "$ID1" distro_series=$SERIES user_data="$(printf '#!/bin/sh\necho "%s" >/dev/ttyS0\n' "$marker" | base64 -w0)" >/dev/null
wait_status "$ID1" Deployed 1200
for _ in $(seq 60); do
	! grep -qF "$marker" "$TMP/n1.log" || break
	sleep 2
done
grep -qF "$marker" "$TMP/n1.log" || { echo "the installed system did not run its user data" >&2; exit 1; }
say "the installed system is up and ran its user data"

say "maas: release"
api machine release "$ID1" >/dev/null
wait_status "$ID1" Ready 300
wait_power "$ID1" off
bm status --lab $LAB
