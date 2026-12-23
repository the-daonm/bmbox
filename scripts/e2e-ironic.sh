#!/usr/bin/env bash
# Installs an operating system with Ironic on a node of the container
# runtime: BMBOX=bin/bmbox scripts/e2e-ironic.sh [ipxe|virtual-media]
# Ironic's ramdisk boots over the network, or from a CD image it has the BMC
# insert. The lab then has nothing to netboot from.
# Uses its own lab, "e2ei". Needs sudo, KVM, curl, genisoimage, qemu-img,
# python3, 4 GiB of free memory and Docker or Podman; for virtual media also
# grub-mkimage with the x86_64-efi modules, mtools and xorriso. Ironic is only a client
# here, bmbox itself does not use it: it goes in a temporary virtualenv,
# unless E2E_IRONIC_PYTHON is a Python that has it.
# E2E_CACHE keeps the 300 MiB of downloads (default: a temporary directory),
# and the argument "download" only fetches them.
set -eu -o pipefail
BMBOX=$(realpath "${BMBOX:-bin/bmbox}")
LAB=e2ei
GATEWAY=172.30.92.1
RELEASE=2026.2
IRONIC=39.1.0
IPA=https://tarballs.opendev.org/openstack/ironic-python-agent/dib/files/ipa-debian-stable-$RELEASE
CIRROS=https://download.cirros-cloud.net/0.6.3/cirros-0.6.3-x86_64-disk.img
CIRROS_SHA256=7d6355852aeb6dbcd191bcda7cd74f1536cfe5cbf8a10495a7283a8396e4b75b
HERE=$(realpath "$(dirname "$0")")
MODE=${1:-ipxe}
TOOLS="curl genisoimage qemu-img python3"
case $MODE in
ipxe | download) ;;
virtual-media) TOOLS="$TOOLS grub-mkimage mcopy xorriso" ;;
*) echo "usage: $0 [ipxe|virtual-media|download]" >&2; exit 2 ;;
esac
for tool in $TOOLS; do
	command -v $tool >/dev/null || { echo "missing required tool: $tool" >&2; exit 2; }
done
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
CACHE=${E2E_CACHE:-$TMP/cache}
mkdir -p "$CACHE"
# The server of the ramdisk can be slow or stall: resume instead of starting
# over, for at most about 10 minutes.
get() {
	[ ! -e "$CACHE/$2" ] || return 0
	for _ in $(seq 10); do
		if curl -sSfL --connect-timeout 20 --speed-limit 20000 --speed-time 20 --max-time 300 -C - -o "$CACHE/$2.part" "$1"; then
			mv "$CACHE/$2.part" "$CACHE/$2"
			return 0
		fi
		[ $SECONDS -lt 600 ] || break
		sleep 5
	done
	echo "could not download $1" >&2
	return 1
}
for f in kernel.sha256 kernel initramfs.sha256 initramfs; do get "$IPA.$f" "ipa.$f"; done
get $CIRROS cirros.img
for f in ipa.kernel ipa.initramfs; do
	echo "$(cut -d' ' -f1 "$CACHE/$f.sha256")  $CACHE/$f" | sha256sum -c -
done
echo "$CIRROS_SHA256  $CACHE/cirros.img" | sha256sum -c -
[ "$MODE" != download ] || exit 0

bm() { sudo env ${BMBOX_CONTAINER_ENGINE:+BMBOX_CONTAINER_ENGINE="$BMBOX_CONTAINER_ENGINE"} "$BMBOX" "$@"; }
sudo -v || { echo "sudo is required" >&2; exit 2; }
while sleep 60; do sudo -n -v 2>/dev/null || exit; done &
KEEPALIVE=$!
cleanup() {
	rc=$?
	if [ $rc != 0 ] && [ -e "$TMP/work/ironic.log" ]; then
		echo "--- ironic"; grep -E ' (ERROR|CRITICAL|WARNING) ' "$TMP/work/ironic.log" | tail -30
		echo "--- files served"; tail -10 "$TMP/work/http.log"
		echo "--- serial console"; tail -c 6000 "$TMP/serial.log" | tr -d '\033\r'
	fi
	sudo pkill -f "tail -n [+]1 -F /run/bmbox/$LAB/" || true
	bm destroy --lab $LAB >/dev/null 2>&1 || true
	kill $KEEPALIVE 2>/dev/null || true
	rm -rf "$TMP"
	[ $rc = 0 ] && echo "PASS  Ironic installed an operating system ($MODE)" || echo "FAIL  exit code $rc"
	exit $rc
}
trap cleanup EXIT

mkdir -p "$TMP/work/files"
# Ironic only reads files below its work directory.
cp "$CACHE"/{ipa.kernel,ipa.initramfs} "$TMP/work/files/"
# With UEFI, CirrOS boots without a serial console: rewrite its grub.cfg in
# place, in the same number of bytes.
qemu-img convert -O raw "$CACHE/cirros.img" "$TMP/work/files/cirros.img"
python3 - "$TMP/work/files/cirros.img" <<'PY'
import mmap, re, sys
with open(sys.argv[1], "r+b") as f, mmap.mmap(f.fileno(), 0) as image:
    found = list(re.finditer(rb"set default=0\nset timeout=1\nmenuentry 'CirrOS' \{.*?\n\}\n", image, re.S))
    if len(found) != 1:
        sys.exit(f"found {len(found)} grub.cfg in the CirrOS image, want 1")
    old = found[0].group()
    kernel = re.search(rb"linux +(\S+)", old).group(1)
    initrd = re.search(rb"initrd +(\S+)", old).group(1)
    new = (b"search --no-floppy --label --set=root cirros-rootfs\n"
           b"linux " + kernel + b" LABEL=cirros-rootfs ro console=ttyS0\ninitrd " + initrd + b"\nboot\n")
    image[found[0].start():found[0].end()] = new.ljust(len(old), b"\n")
PY

PYTHON=${E2E_IRONIC_PYTHON:-$TMP/venv/bin/python}
if [ -z "${E2E_IRONIC_PYTHON:-}" ]; then
	python3 -m venv "$TMP/venv"
	curl -sfL --retry 3 -o "$TMP/constraints" https://releases.openstack.org/constraints/upper/$RELEASE
	"$TMP/venv/bin/pip" install -q -c "$TMP/constraints" ironic==$IRONIC
fi

NETBOOT="netboot: {script: \"http://$GATEWAY:8089/boot.ipxe\"}"
BOOT_ARGS=()
if [ "$MODE" = virtual-media ]; then
	NETBOOT=
	# GRUB for the CD image Ironic makes: it reads its menu from the CD.
	ESP=$TMP/work/files/esp.img
	echo 'search --no-floppy --file --set=root /EFI/BOOT/grub.cfg
configfile ($root)/EFI/BOOT/grub.cfg' >"$TMP/early.cfg"
	grub-mkimage -O x86_64-efi -o "$TMP/bootx64.efi" -p /EFI/BOOT -c "$TMP/early.cfg" \
		all_video configfile echo fat iso9660 linux normal part_gpt search search_fs_file test
	mformat -C -i "$ESP" -f 2880 ::
	mmd -i "$ESP" ::/EFI ::/EFI/BOOT
	mcopy -i "$ESP" "$TMP/bootx64.efi" ::/EFI/BOOT/BOOTX64.EFI
	BOOT_ARGS=(--esp "$ESP")
	# Ironic runs mkisofs with an option that not every version of it has.
	mkdir "$TMP/bin"
	printf '#!/bin/sh\nexec xorriso -as mkisofs "$@"\n' >"$TMP/bin/mkisofs"
	chmod +x "$TMP/bin/mkisofs"
	export PATH="$TMP/bin:$PATH"
fi

# The node boots from its disk unless Ironic asks for something else.
cat >"$TMP/lab.yaml" <<YAML
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: $LAB}
spec:
  runtime: container
  networks: [{name: pxe, cidr: $GATEWAY/24, dhcp: {}}]
  $NETBOOT
  nodes:
    - {name: n1, cpus: 2, memory: 4GiB, boot: [disk], disks: [{size: 10GiB}], nics: [{network: pxe, mac: "52:54:00:92:00:01"}], bmc: {port: 8396}}
YAML
bm up -f "$TMP/lab.yaml"
bm credentials --lab $LAB -o json >"$TMP/creds"
cred() { python3 -c "import json,sys; print(json.load(open(sys.argv[1]))[0][sys.argv[2]])" "$TMP/creds" "$1"; }
# The console log is root's, and starts again at every power on.
touch "$TMP/serial.log"
sudo tail -n +1 -F /run/bmbox/$LAB/n1.serial.log >"$TMP/serial.log" 2>/dev/null &
"$PYTHON" "$HERE/e2e-ironic.py" --dir "$TMP/work" --gateway $GATEWAY \
	--system "$(cred endpoint)" --ca "$(cred caCert)" --password "$(cred password)" \
	--mac 52:54:00:92:00:01 --serial-log "$TMP/serial.log" \
	--kernel "$TMP/work/files/ipa.kernel" --initrd "$TMP/work/files/ipa.initramfs" \
	--image "$TMP/work/files/cirros.img" ${BOOT_ARGS[@]+"${BOOT_ARGS[@]}"}
