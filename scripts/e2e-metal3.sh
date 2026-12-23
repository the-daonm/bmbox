#!/usr/bin/env bash
# Installs an operating system with Metal3 on a node of the container
# runtime: BMBOX=bin/bmbox scripts/e2e-metal3.sh
# The baremetal-operator runs in a temporary kind cluster and uses Metal3's
# Ironic image, which runs on the host network. The host is inspected, gets an
# image over Redfish virtual media, and is cleaned and released again.
# Uses its own lab, "e2em", and kind cluster, "bmbox-e2em". Needs sudo, KVM,
# Docker, kind, kubectl, curl, genisoimage, qemu-img, python3 and 8 GiB of
# free memory. E2E_CACHE keeps the ramdisk and image, as in e2e-ironic.sh.
set -eu -o pipefail
BMBOX=$(realpath "${BMBOX:-bin/bmbox}")
LAB=e2em
CLUSTER=bmbox-$LAB
GATEWAY=172.30.93.1
MAC=52:54:00:93:00:01
CERT_MANAGER=v1.22.0
OPERATOR=v0.15.0
IRONIC=quay.io/metal3-io/ironic:v40.0.0
HERE=$(realpath "$(dirname "$0")")
for tool in curl docker genisoimage kind kubectl qemu-img python3; do
	command -v $tool >/dev/null || { echo "missing required tool: $tool" >&2; exit 2; }
done
if kind get clusters 2>/dev/null | grep -qx $CLUSTER; then
	echo "kind cluster $CLUSTER already exists: kind delete cluster --name $CLUSTER" >&2
	exit 2
fi
TMP=$(mktemp -d)
export KUBECONFIG=$TMP/kubeconfig
export E2E_CACHE=${E2E_CACHE:-$TMP/cache}
IDS=()

bm() { sudo env BMBOX_CONTAINER_ENGINE=docker "$BMBOX" "$@"; }
say() { printf '[%4ds] %s\n' $SECONDS "$*"; }
host() { kubectl get baremetalhosts.v1beta1.metal3.io n1 -o jsonpath="$1"; }
sudo -v || { echo "sudo is required" >&2; exit 2; }
while sleep 60; do sudo -n -v 2>/dev/null || exit; done &
KEEPALIVE=$!
cleanup() {
	rc=$?
	set +e
	if [ $rc != 0 ]; then
		echo "--- host"; kubectl get baremetalhost n1 -o yaml 2>&1 | tail -80
		echo "--- hardware"; kubectl get hardwaredata n1 -o yaml 2>&1 | grep -v '^ *- [a-z0-9_]*$' | tail -60
		echo "--- pods"; kubectl get pods -A 2>&1
		echo "--- operator"; kubectl logs -n baremetal-operator-system deploy/baremetal-operator-controller-manager --tail 40 2>&1 | cut -c1-400
		for id in ${IDS[@]+"${IDS[@]}"}; do
			echo "--- container $id"; docker logs "$id" 2>&1 | grep -E ' (ERROR|CRITICAL|WARNING) |FATAL|rror:' | tail -30 | cut -c1-400
			docker logs --tail 15 "$id" 2>&1 | cut -c1-300
		done
		echo "--- serial console"; tail -c 6000 "$TMP/serial.log" 2>/dev/null | tr -d '\033\r'
	fi
	sudo pkill -f "tail -n [+]1 -F /run/bmbox/$LAB/"
	kind delete cluster --name $CLUSTER >/dev/null 2>&1
	[ ${#IDS[@]} = 0 ] || docker rm -f "${IDS[@]}" >/dev/null
	bm destroy --lab $LAB >/dev/null 2>&1
	kill $KEEPALIVE 2>/dev/null
	# The containers wrote some of it as other users.
	sudo rm -rf "$TMP"
	[ $rc = 0 ] && echo "PASS  Metal3 installed an operating system" || echo "FAIL  exit code $rc"
	exit $rc
}
trap cleanup EXIT

# wait_state STATE SECONDS: until the operator has the host in it.
wait_state() {
	local end=$((SECONDS + $2)) state error seen=
	while [ $SECONDS -lt $end ]; do
		state=$(host '{.status.provisioning.state}')
		error=$(host '{.status.errorMessage}')
		if [ "$state$error" != "$seen" ]; then
			say "  ${state:-new}${error:+: $error}"
			seen=$state$error
		fi
		[ "$state" != "$1" ] || return 0
		sleep 1
	done
	echo "the host is still ${state:-new} after $2 seconds, want $1" >&2
	return 1
}

"$HERE/e2e-ironic.sh" download
SHARED=$TMP/shared
IMAGES=$SHARED/html/images
mkdir -p "$IMAGES"
cp "$E2E_CACHE/ipa.kernel" "$IMAGES/ironic-python-agent.kernel"
cp "$E2E_CACHE/ipa.initramfs" "$IMAGES/ironic-python-agent.initramfs"
qemu-img convert -O raw "$E2E_CACHE/cirros.img" "$IMAGES/cirros.img"
"$HERE/cirros-serial.py" "$IMAGES/cirros.img"
SHA256=$(sha256sum "$IMAGES/cirros.img" | cut -d' ' -f1)

# Independent of the lab, so at the same time.
(
	kind create cluster --name $CLUSTER --wait 120s
	kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/$CERT_MANAGER/cert-manager.yaml
	kubectl wait -n cert-manager --for=condition=Available deployment --all --timeout=180s
) >"$TMP/kind.log" 2>&1 &
KIND=$!
docker pull -q $IRONIC >/dev/null &
PULL=$!

# Metal3 boots its ramdisk from virtual media: the network only has DHCP.
cat >"$TMP/lab.yaml" <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  networks: [{name: provisioning, cidr: $GATEWAY/24, dhcp: {}}]
  nodes:
    - {name: n1, cpus: 2, memory: 4GiB, boot: [disk], disks: [{size: 10GiB}], nics: [{network: provisioning, mac: "$MAC"}], bmc: {address: $GATEWAY, port: 8397}}
YAML
bm up -f "$TMP/lab.yaml"
bm credentials --lab $LAB -o json >"$TMP/creds"
cred() { python3 -c "import json,sys; print(json.load(open(sys.argv[1]))[0][sys.argv[2]])" "$TMP/creds" "$1"; }
# The console log is root's, and starts again at every power on.
touch "$TMP/serial.log"
sudo tail -n +1 -F /run/bmbox/$LAB/n1.serial.log >"$TMP/serial.log" 2>/dev/null &

wait $PULL
mkdir -p "$TMP/bmc-ca"
cp "$(cred caCert)" "$TMP/bmc-ca/bmbox.crt"
chmod 755 "$TMP" "$TMP/bmc-ca"
chmod 644 "$TMP/bmc-ca/bmbox.crt"
chmod -R a+rwX "$SHARED"
for service in runironic runhttpd; do
	IDS+=("$(docker run -d --network host -v "$SHARED:/shared" -v "$TMP/bmc-ca:/certs/ca/bmc:ro" \
		-e PROVISIONING_IP=$GATEWAY -e HTTP_PORT=6180 -e LISTEN_ALL_INTERFACES=false \
		-e IRONIC_KERNEL_PARAMS=console=ttyS0 $IRONIC /bin/$service)")
done
wait $KIND || { cat "$TMP/kind.log"; exit 1; }
say "cluster and cert-manager are up"
for _ in $(seq 90); do
	curl -sf http://$GATEWAY:6385/v1/drivers/redfish >/dev/null && break
	sleep 1
done
curl -sSf http://$GATEWAY:6385/v1/drivers/redfish >/dev/null
curl -sSfI http://$GATEWAY:6180/images/cirros.img >/dev/null
say "ironic is up"

curl -sSfL --retry 3 -o "$TMP/operator.yaml" https://github.com/metal3-io/baremetal-operator/releases/download/$OPERATOR/baremetal-operator.yaml
sed -i "s|IRONIC_ENDPOINT: .*|IRONIC_ENDPOINT: http://$GATEWAY:6385/v1/|" "$TMP/operator.yaml"
kubectl apply -f "$TMP/operator.yaml" >/dev/null
kubectl wait -n baremetal-operator-system --for=condition=Available deployment --all --timeout=180s
say "baremetal-operator is up"

marker="installed by metal3: $(cat /proc/sys/kernel/random/uuid)"
cat >"$TMP/host.yaml" <<YAML
apiVersion: v1
kind: Secret
metadata: {name: n1-bmc}
stringData: {username: admin, password: "$(cred password)"}
---
apiVersion: v1
kind: Secret
metadata: {name: n1-user-data}
stringData:
  userData: |
    #!/bin/sh
    echo '$marker' >/dev/console
---
apiVersion: metal3.io/v1beta1
kind: BareMetalHost
metadata: {name: n1}
spec:
  powerState: poweredOn
  bootMode: UEFI
  bootMACAddress: "$MAC"
  rootDeviceHints: {devicePath: /dev/vda}
  bmc:
    address: $(cred endpoint | sed 's/^https/redfish-virtualmedia+https/')
    credentialsName: n1-bmc
YAML
# The operator's webhook can need a moment more.
for _ in $(seq 30); do
	kubectl apply -f "$TMP/host.yaml" >"$TMP/apply.log" 2>&1 && break
	sleep 2
done
kubectl get baremetalhost n1 >/dev/null || { cat "$TMP/apply.log"; exit 1; }

say "metal3: register and inspect"
wait_state available 420
hardware() { kubectl get hardwaredata.v1beta1.metal3.io n1 -o jsonpath="$1"; }
# A NIC is listed once for each of its addresses.
macs=$(hardware '{range .spec.hardware.nics[*]}{.mac}{"\n"}{end}' | sort -u | xargs)
found="$(hardware '{.spec.hardware.cpu.threadCount}') $macs"
# A disk's main name can be a path that does not change between boots.
disks=$(hardware '{range .spec.hardware.storage[*]}{.name} {.alternateNames[*]} {end}')
say "  found $found $disks"
[ "$found" = "2 $MAC" ] && [[ " $disks " = *" /dev/vda "* ]] || { echo "inspection found other hardware" >&2; exit 1; }

say "metal3: provision"
kubectl patch baremetalhost n1 --type merge -p "{\"spec\": {\"userDataName\": \"n1-user-data\", \"image\": {
	\"url\": \"http://$GATEWAY:6180/images/cirros.img\", \"checksum\": \"$SHA256\", \"checksumType\": \"sha256\", \"format\": \"raw\"}}}" >/dev/null
wait_state provisioned 420
for _ in $(seq 120); do
	! grep -qF "$marker" "$TMP/serial.log" || break
	sleep 1
done
grep -qF "$marker" "$TMP/serial.log" || { echo "the installed system did not come up" >&2; exit 1; }
say "the installed system is up and ran its user data"

say "metal3: deprovision and clean"
kubectl patch baremetalhost n1 --type merge -p '{"spec": {"image": null, "userDataName": null, "powerState": "poweredOff"}}' >/dev/null
# It is still provisioned at first.
kubectl wait baremetalhost n1 --for=jsonpath='{.status.provisioning.state}'=deprovisioning --timeout=60s >/dev/null || true
wait_state available 420
for _ in $(seq 120); do
	[ "$(host '{.status.powerState}')" != poweredOff ] || break
	sleep 1
done
[ "$(host '{.status.powerState}')" = poweredOff ] || { echo "the host is still on" >&2; exit 1; }
bm status --lab $LAB
kubectl delete baremetalhost n1 --timeout=120s
say "metal3 released the host"
