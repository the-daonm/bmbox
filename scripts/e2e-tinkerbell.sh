#!/usr/bin/env bash
# Installs an operating system with Tinkerbell on a node of the container
# runtime: BMBOX=bin/bmbox scripts/e2e-tinkerbell.sh
# Tinkerbell runs as one process with its own Kubernetes API. Its BMC
# controller netboots the node into HookOS, a workflow writes an image to the
# disk, and the BMC controller boots the node from it.
# Uses its own lab, "e2et". Needs sudo, KVM, curl, genisoimage, kubectl, qemu-img, python3,
# Docker or Podman and 8 GiB of free memory. HookOS pulls container images, so
# the lab gets access to the internet through this host while the test runs.
# E2E_CACHE keeps the 500 MiB of downloads.
set -eu -o pipefail
BMBOX=$(realpath "${BMBOX:-bin/bmbox}")
LAB=e2et
SUBNET=172.30.95.0/24
GATEWAY=172.30.95.1
IP=172.30.95.10
MAC=52:54:00:95:00:01
VERSION=v0.26.0
HOOK=v0.11.1
ACTIONS=ae3e51dfb3c1dd54c143e6d2fe48c248ae86e78d
HERE=$(realpath "$(dirname "$0")")
for tool in curl genisoimage kubectl qemu-img python3; do
	command -v $tool >/dev/null || { echo "missing required tool: $tool" >&2; exit 2; }
done
TMP=$(mktemp -d)
export KUBECONFIG=$TMP/kubeconfig
export E2E_CACHE=${E2E_CACHE:-$TMP/cache}

bm() { sudo env ${BMBOX_CONTAINER_ENGINE:+BMBOX_CONTAINER_ENGINE="$BMBOX_CONTAINER_ENGINE"} "$BMBOX" "$@"; }
say() { printf '[%4ds] %s\n' $SECONDS "$*"; }
# internet -I|-D: lets the lab's nodes out, or no longer.
internet() {
	sudo iptables -t nat "$1" POSTROUTING -s $SUBNET ! -d $SUBNET -j MASQUERADE &&
		sudo iptables "$1" FORWARD -s $SUBNET -j ACCEPT && sudo iptables "$1" FORWARD -d $SUBNET -j ACCEPT
}
sudo -v || { echo "sudo is required" >&2; exit 2; }
while sleep 60; do sudo -n -v 2>/dev/null || exit; done &
KEEPALIVE=$!
FORWARDING=$(cat /proc/sys/net/ipv4/ip_forward)
cleanup() {
	rc=$?
	set +e
	if [ $rc != 0 ]; then
		echo "--- objects"; kubectl get machines.bmc.tinkerbell.org,jobs.bmc.tinkerbell.org,tasks.bmc.tinkerbell.org,workflows.tinkerbell.org -o yaml 2>&1 | grep -vE 'uid|resourceVersion|managedFields' | tail -150 | cut -c1-300
		echo "--- tinkerbell"; grep -iE 'error|fail|fatal|panic' "$TMP/tinkerbell.log" | tail -40 | cut -c1-500
		tail -20 "$TMP/tinkerbell.log" | cut -c1-500
		echo "--- files served"; tail -10 "$TMP/http.log"
		echo "--- serial console"; tail -c 6000 "$TMP/serial.log" 2>/dev/null | tr -d '\033\r'
	fi
	sudo pkill -f "tail -n [+]1 -F /run/bmbox/$LAB/"
	sudo pkill -f "$TMP/[t]inkerbell"
	kill ${WEB:-} 2>/dev/null
	internet -D 2>/dev/null
	echo "$FORWARDING" | sudo tee /proc/sys/net/ipv4/ip_forward >/dev/null
	bm destroy --lab $LAB >/dev/null 2>&1
	kill $KEEPALIVE 2>/dev/null
	sudo rm -rf "$TMP"
	[ $rc = 0 ] && echo "PASS  Tinkerbell installed an operating system" || echo "FAIL  exit code $rc"
	exit $rc
}
trap cleanup EXIT

"$HERE/e2e-ironic.sh" download
# fetch URL NAME: into the cache.
fetch() {
	[ -e "$E2E_CACHE/$2" ] && return
	curl -sSfL --retry 3 -o "$E2E_CACHE/$2.part" "$1"
	mv "$E2E_CACHE/$2.part" "$E2E_CACHE/$2"
}
RELEASE=https://github.com/tinkerbell/tinkerbell/releases/download/$VERSION
fetch $RELEASE/tinkerbell-embedded-linux-amd64 tinkerbell-embedded-linux-amd64
fetch $RELEASE/checksums-embedded.txt tinkerbell.sha256
fetch https://github.com/tinkerbell/hook/releases/download/$HOOK/hook_x86_64.tar.gz hook_x86_64.tar.gz
(cd "$E2E_CACHE" && grep ' tinkerbell-embedded-linux-amd64$' tinkerbell.sha256 | sha256sum -c -)
install -m 755 "$E2E_CACHE/tinkerbell-embedded-linux-amd64" "$TMP/tinkerbell"
mkdir "$TMP/web"
tar -xzf "$E2E_CACHE/hook_x86_64.tar.gz" -C "$TMP/web"
qemu-img convert -O raw "$E2E_CACHE/cirros.img" "$TMP/web/cirros.img"
"$HERE/cirros-serial.py" "$TMP/web/cirros.img"

# Tinkerbell answers DHCP on this network. The node boots from its disk
# unless Tinkerbell asks for something else.
cat >"$TMP/lab.yaml" <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  networks: [{name: pxe, cidr: $GATEWAY/24}]
  nodes:
    - {name: n1, cpus: 2, memory: 4GiB, boot: [disk], disks: [{size: 10GiB}], nics: [{network: pxe, mac: "$MAC"}], bmc: {address: $GATEWAY, port: 8393}}
YAML
bm up -f "$TMP/lab.yaml"
bm credentials --lab $LAB -o json >"$TMP/creds"
PASSWORD=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))[0]["password"])' "$TMP/creds")
touch "$TMP/serial.log"
sudo tail -n +1 -F /run/bmbox/$LAB/n1.serial.log >"$TMP/serial.log" 2>/dev/null &
echo 1 | sudo tee /proc/sys/net/ipv4/ip_forward >/dev/null
internet -I
python3 -m http.server -b $GATEWAY -d "$TMP/web" 8088 >"$TMP/http.log" 2>&1 &
WEB=$!

# As root for the ports of DHCP and TFTP.
(cd "$TMP" && exec sudo "$TMP/tinkerbell" \
	--listener-families=ipv4 --bind-address-v4=$GATEWAY --public-ip-v4=$GATEWAY \
	--dhcp-bind-interface-v4=bmb-$LAB-pxe --enable-secondstar=false --enable-ui=false \
	--etcd-servers=http://localhost:2379 --kube-apiserver-pki-dir="$TMP/pki" \
	--ipxe-http-script-osie-url-v4=http://$GATEWAY:8088 \
	--ipxe-http-script-extra-kernel-args-v4="tink_worker_image=ghcr.io/tinkerbell/tink-agent:$VERSION console=ttyS0" \
	>"$TMP/tinkerbell.log" 2>&1) &
for _ in $(seq 90); do
	sudo cat "$TMP/pki/kubeconfig" >"$KUBECONFIG" 2>/dev/null || true
	kubectl get crd workflows.tinkerbell.org machines.bmc.tinkerbell.org >/dev/null 2>&1 && curl -sf http://$GATEWAY:7080/readyz >/dev/null && break
	sleep 1
done
kubectl wait --for=condition=Established crd --all --timeout=60s >/dev/null
say "tinkerbell is up"

marker="installed by tinkerbell: $(cat /proc/sys/kernel/random/uuid)"
cat >"$TMP/objects.yaml" <<YAML
apiVersion: v1
kind: Namespace
metadata: {name: default}
---
apiVersion: v1
kind: Secret
metadata: {name: n1-bmc, namespace: default}
type: kubernetes.io/basic-auth
stringData: {username: admin, password: "$PASSWORD"}
---
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Machine
metadata: {name: n1, namespace: default}
spec:
  connection:
    host: $GATEWAY
    port: 623
    insecureTLS: true
    authSecretRef: {name: n1-bmc, namespace: default}
    providerOptions:
      preferredOrder: [gofish]
      redfish: {port: 8393}
---
apiVersion: tinkerbell.org/v1alpha1
kind: Hardware
metadata: {name: n1, namespace: default}
spec:
  bmcRef: {apiGroup: bmc.tinkerbell.org, kind: Machine, name: n1}
  disks: [{device: /dev/vda}]
  interfaces:
    - dhcp:
        arch: x86_64
        hostname: n1
        mac: "$MAC"
        uefi: true
        lease_time: 86400
        name_servers: [1.1.1.1, 8.8.8.8]
        ip: {address: $IP, netmask: 255.255.255.0, gateway: $GATEWAY}
      netboot: {allowPXE: true, allowWorkflow: true}
---
apiVersion: tinkerbell.org/v1alpha1
kind: Template
metadata: {name: install, namespace: default}
spec:
  data: |
    version: "0.1"
    name: install
    global_timeout: 1200
    tasks:
      - name: install
        worker: "{{.device_1}}"
        volumes: [/dev:/dev, /dev/console:/dev/console]
        actions:
          - name: write-image
            image: quay.io/tinkerbell/actions/image2disk:$ACTIONS
            timeout: 600
            environment: {DEST_DISK: /dev/vda, IMG_URL: "http://$GATEWAY:8088/cirros.img", COMPRESSED: "false"}
          - name: write-marker
            image: quay.io/tinkerbell/actions/writefile:$ACTIONS
            timeout: 90
            environment:
              DEST_DISK: /dev/vda1
              FS_TYPE: ext4
              DEST_PATH: /etc/rc3.d/S99-marker
              UID: "0"
              GID: "0"
              MODE: "0755"
              DIRMODE: "0755"
              CONTENTS: |
                #!/bin/sh
                echo '$marker' >/dev/console
YAML
for _ in $(seq 30); do
	kubectl apply -f "$TMP/objects.yaml" >"$TMP/apply.log" 2>&1 && break
	sleep 2
done
kubectl get template install -n default >/dev/null || { cat "$TMP/apply.log"; exit 1; }
kubectl wait machines.bmc.tinkerbell.org n1 --for=jsonpath='{.status.powerState}'=off --timeout=120s >/dev/null
say "tinkerbell reads the node's power"

# Not at once with the rest: the workflow uses the BMC when it is created.
kubectl apply -f - >/dev/null <<YAML
apiVersion: tinkerbell.org/v1alpha1
kind: Workflow
metadata: {name: n1, namespace: default}
spec:
  templateRef: install
  hardwareRef: n1
  hardwareMap: {device_1: "$MAC"}
  bootOptions:
    bootMode: customboot
    custombootConfig:
      preparingActions:
        - powerAction: "off"
        - bootDevice: {device: pxe, efiBoot: true}
        - powerAction: "on"
      postActions:
        - powerAction: "off"
        - bootDevice: {device: disk, persistent: true, efiBoot: true}
        - powerAction: "on"
YAML
say "tinkerbell: workflow"
seen=
end=$((SECONDS + 900))
while :; do
	state=$(kubectl get workflows.tinkerbell.org n1 -o jsonpath='{.status.state} {.status.currentState.actionName}')
	[ "$state" = "$seen" ] || say "  $state"
	seen=$state
	case $state in
	*SUCCESS*) break ;;
	*FAILED* | *TIMEOUT*) echo "the workflow failed" >&2; exit 1 ;;
	esac
	[ $SECONDS -lt $end ] || { echo "the workflow is still $state after 15 minutes" >&2; exit 1; }
	sleep 2
done
for _ in $(seq 240); do
	! grep -qF "$marker" "$TMP/serial.log" || break
	sleep 1
done
grep -qF "$marker" "$TMP/serial.log" || { echo "the installed system did not come up" >&2; exit 1; }
say "the installed system is up"

kubectl apply -f - >/dev/null <<YAML
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Job
metadata: {name: power-off, namespace: default}
spec:
  machineRef: {name: n1, namespace: default}
  tasks: [{powerAction: "off"}]
YAML
kubectl wait jobs.bmc.tinkerbell.org power-off --for=condition=Completed --timeout=120s >/dev/null
bm status --lab $LAB | tee "$TMP/status"
grep -q '^n1 *shutoff' "$TMP/status" || { echo "the node is still on" >&2; exit 1; }
