#!/usr/bin/env bash
# End-to-end test of the container runtime: BMBOX=bin/bmbox scripts/e2e-container.sh
# Uses its own lab, "e2ec". Needs sudo, KVM, curl, ipmitool, mtools, xorriso,
# python3 and Docker or Podman. ipmitool is only a client here, bmbox itself does not use it. So is
# sushy, which is installed with pip in a temporary virtualenv unless
# E2E_SUSHY_PYTHON is a Python that has it.
# E2E_NODE_IMAGE is the published image $BMBOX must use, if it is a release.
# E2E_KERNEL is the netbooted kernel (default: the host's).
set -u -o pipefail
BMBOX=$(realpath "${BMBOX:-bin/bmbox}")
LAB=e2ec
N=bmbox-$LAB-n1
IP=172.30.91.10
EXT=e2ec-ext # a bridge that is not bmbox's
DHCP=bmbox-${LAB}_dnsmasq
DHCP_DIR=/var/lib/bmbox/$LAB
KERNEL=${E2E_KERNEL:-/boot/vmlinuz}
[ -e "$KERNEL" ] || KERNEL=/boot/vmlinuz-linux # Arch
ENGINE=${BMBOX_CONTAINER_ENGINE:-$(command -v docker || command -v podman)} || { echo "no docker or podman" >&2; exit 2; }
for tool in curl ipmitool mcopy python3 xorriso; do
	command -v $tool >/dev/null || { echo "missing required tool: $tool" >&2; exit 2; }
done
TMP=$(mktemp -d)
bm() { sudo env BMBOX_CONTAINER_ENGINE="$ENGINE" "$BMBOX" "$@"; }
# Building the node image can outlast sudo's timeout, and a password prompt
# in the middle of the test looks like a hang: ask now and keep it fresh.
sudo -v || { echo "sudo is required" >&2; exit 2; }
while sleep 60; do sudo -n -v 2>/dev/null || exit; done &
KEEPALIVE=$!
trap 'bm destroy --lab $LAB >/dev/null 2>&1; sudo ip link del $EXT 2>/dev/null; kill $KEEPALIVE ${WEB:-} 2>/dev/null; rm -rf "$TMP"' EXIT
topo() { cat <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  networks: [{name: pxe}]
  nodes:
    - {name: n1, cpus: $1, memory: 1GiB, nics: [{network: pxe}], bmc: {port: 8395},
       gpus: [{model: H100 PCIe, pciID: "10de:2331", memory: 80GiB, count: 2}]}
    - {name: n2, memory: 1GiB, boot: [disk], nics: [{network: pxe}], bmc: {type: ipmi, port: 623}}
YAML
}
topo 1 >"$TMP/t.yaml"; topo 2 >"$TMP/t2.yaml"
# The node boots from disk by default: only a boot override netboots it, as
# Ironic does. Some kernels print only warnings without loglevel.
cat >"$TMP/netboot.yaml" <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  networks: [{name: pxe, cidr: 172.30.91.0/24, dhcp: {}}]
  netboot: {kernel: $KERNEL, cmdline: console=ttyS0 loglevel=7}
  nodes:
    - {name: n1, memory: 1GiB, boot: [disk], nics: [{network: pxe, ip: $IP}], bmc: {port: 8395}}
YAML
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
id() { sudo "$ENGINE" inspect -f '{{.Id}}' "${1:-$N}" 2>/dev/null; }

check "up" bm up -f "$TMP/t.yaml"
if [ -n "${E2E_NODE_IMAGE:-}" ]; then
	published() { [ "$(sudo "$ENGINE" inspect -f '{{.Image}}' $N)" = "$(sudo "$ENGINE" image inspect -f '{{.Id}}' "$E2E_NODE_IMAGE")" ]; }
	check "the node runs the published image" published
fi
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

SUSHY_PYTHON=${E2E_SUSHY_PYTHON:-$TMP/venv/bin/python}
[ -n "${E2E_SUSHY_PYTHON:-}" ] || check "install sushy" bash -c "python3 -m venv '$TMP/venv' && '$TMP/venv/bin/pip' install -q sushy==5.14.0"
# A CD that boots iPXE, as something small that prints on the console.
make_iso() {
	mkdir -p "$TMP/web" "$TMP/cd" &&
		sudo "$ENGINE" exec $N cat /usr/lib/ipxe/snponly.efi >"$TMP/bootx64.efi" &&
		mformat -C -i "$TMP/cd/efi.img" -f 2880 :: &&
		mmd -i "$TMP/cd/efi.img" ::/EFI ::/EFI/BOOT &&
		mcopy -i "$TMP/cd/efi.img" "$TMP/bootx64.efi" ::/EFI/BOOT/BOOTX64.EFI &&
		xorriso -as mkisofs -quiet -V IPXE -e efi.img -no-emul-boot -o "$TMP/web/ipxe.iso" "$TMP/cd"
}
check "make a bootable CD image" make_iso
python3 -m http.server -b 127.0.0.1 -d "$TMP/web" 8398 >/dev/null 2>&1 &
WEB=$!
check "Ironic's Redfish library controls the node" "$SUSHY_PYTHON" "$(dirname "$0")/e2e-sushy.py" "$URL" "$CA" admin "$PW" http://127.0.0.1:8398/ipxe.iso
console() { sudo grep -aq "$1" /run/bmbox/$LAB/n1.serial.log; }
check "the firmware boots the virtual CD" wait_for 60 console 'starting Boot.*DVD-ROM'
check "the program on it runs" wait_for 30 console iPXE
check "power off" reset ForceOff

IPMI_PW=$(python3 -c "import json; print(next(c['password'] for c in json.load(open('$TMP/creds')) if c['node'] == 'n2'))")
ipmi() { ipmitool -I lanplus -H 127.0.0.1 -p 623 -U admin -P "$IPMI_PW" "$@"; }
ipmi_power() { ipmi "${@:2}" power status | grep -q "is $1"; }
bootparam() { ipmi chassis bootparam get 5 | grep -q "$1"; }
check "IPMI: powered off, with the client's default cipher" ipmi_power off
check "IPMI: cipher suite 3" ipmi_power off -C 3
check "IPMI: cipher suite 17" ipmi_power off -C 17
refused() { ! ipmitool -I lanplus -H 127.0.0.1 -p 623 -U admin "$@" power status; }
check "IPMI: a wrong password is refused" refused -P wrong
check "IPMI: cipher suite 0 (no password) is refused" refused -P "$IPMI_PW" -C 0
check "IPMI: one-time PXE boot" ipmi chassis bootdev pxe options=efiboot
check "IPMI: it is set" bootparam "Force PXE"
check "IPMI: power on" ipmi power on
check "IPMI: powered on" ipmi_power on
check "IPMI: the PXE boot is used up" bootparam "Boot Flag Invalid"
check "IPMI: power cycle" ipmi power cycle
check "IPMI: still powered on" ipmi_power on
check "IPMI: power off" ipmi power off
check "IPMI: powered off" ipmi_power off

before=$fail
check "up adds DHCP and netboot" bm up -f "$TMP/netboot.yaml"
if [ "$fail" = "$before" ]; then
	served() { sudo "$ENGINE" logs $DHCP 2>&1 | grep -q "sent $DHCP_DIR/tftp/$1 to $IP"; }
	leased() { bm status --lab $LAB | grep -qE "^n1 +running +$IP "; }
	bootdev() { rf "$URL" | python3 -c 'import json,sys; b=json.load(sys.stdin)["Boot"]; sys.exit(b["BootSourceOverrideEnabled"] != sys.argv[1])' "$1"; }
	check "dnsmasq runs in a container (status)" bash -c "sudo '$BMBOX' status --lab $LAB | grep -q '^DHCP: active ($DHCP)'"
	DHCP_ID=$(id $DHCP)
	check "up again changes nothing" bm up -f "$TMP/netboot.yaml"
	check "same dnsmasq container" test "$DHCP_ID" = "$(id $DHCP)"
	check "one-time PXE boot is accepted" rf -X PATCH -d '{"Boot":{"BootSourceOverrideTarget":"Pxe","BootSourceOverrideEnabled":"Once"}}' "$URL"
	check "power on to netboot" reset On
	check "the node gets its fixed address (status)" wait_for 60 leased
	check "firmware loads iPXE over TFTP" wait_for 30 served ipxe.efi
	check "iPXE loads boot.ipxe" wait_for 60 served boot.ipxe
	check "iPXE loads the kernel" wait_for 60 served vmlinuz
	check "the netbooted kernel prints on the serial console" wait_for 60 sudo grep -aq "Linux version" /run/bmbox/$LAB/n1.serial.log
	check "the PXE override is used up" bootdev Disabled
fi

check "destroy" bm destroy --lab $LAB
check "no container, disk or bridge left" bash -c "! sudo $ENGINE inspect $N && ! sudo $ENGINE inspect bmbox-$LAB-n2 && ! sudo test -e /var/lib/bmbox/disks/$LAB && ! ip link show bmb-$LAB-pxe"
check "dnsmasq stopped and its data removed" bash -c "! sudo $ENGINE inspect $DHCP && ! sudo test -e $DHCP_DIR"

cat >"$TMP/external.yaml" <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  networks: [{name: prov, external: true, bridge: $EXT}]
  nodes:
    - {name: n1, memory: 1GiB, boot: [network], nics: [{network: prov, mac: "52:54:00:91:00:01"}], bmc: {port: 8395}}
    - {name: n2, memory: 1GiB, nics: [{network: prov}]}
YAML
sed 's/nics: \[{network: prov}\]}/nics: [{network: prov}], gpus: [{address: "ffff:7f:1f.7"}]}/' "$TMP/external.yaml" >"$TMP/gpu.yaml"
no_gpu() { ! bm up -f "$TMP/gpu.yaml" >"$TMP/gpu.out" 2>&1 && grep -q "node n2: GPU ffff:7f:1f.7: this host has no such GPU" "$TMP/gpu.out"; }
check "make a bridge outside bmbox" bash -c "sudo ip link add $EXT type bridge && sudo ip link set $EXT up"
check "a GPU that the host does not have is refused" no_gpu
check "nothing was created for it" bash -c "! sudo $ENGINE inspect $N"
check "up on an existing bridge" bm up -f "$TMP/external.yaml"
bm credentials --lab $LAB -o json >"$TMP/creds"
URL=$(cred endpoint); PW=$(cred password)
check "power on" reset On
on_bridge() { bridge fdb show br $EXT | grep -i '^52:54:00:91:00:01' | grep -qv permanent; }
check "the node's traffic reaches the bridge" wait_for 60 on_bridge
is() { [ "$(bm power status --lab $LAB "$1")" = "$2" ]; }
check "bmbox power agrees with the BMC" is n1 running
check "bmbox power: a node without a BMC is off" is n2 shutoff
check "bmbox power: cycle needs it to be on" bash -c "! sudo '$BMBOX' power cycle --lab $LAB n2"
check "bmbox power: on" bm power on --lab $LAB n2
check "bmbox power: it is on" is n2 running
check "bmbox power: its firmware runs" wait_for 30 sudo grep -aq PXE /run/bmbox/$LAB/n2.serial.log
check "bmbox power: cycle" bm power cycle --lab $LAB n2
check "bmbox power: still on" is n2 running
check "bmbox power: off" bm power off --lab $LAB n2
check "bmbox power: it is off" is n2 shutoff
check "bmbox power: only root" bash -c "! '$BMBOX' power on --lab $LAB n2"
check "bmbox power: still off" is n2 shutoff
check "destroy" bm destroy --lab $LAB
check "the bridge is still there" ip link show $EXT
check "nothing is attached to it" bash -c "[ -z \"\$(ip -o link show master $EXT)\" ]"
printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
