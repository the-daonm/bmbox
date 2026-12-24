# Image of bmbox nodes and of the lab's DHCP server: QEMU, UEFI firmware,
# dnsmasq and iPXE. The bmbox binary itself is mounted from the host, so
# both always have the same version.
FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends qemu-system-x86 qemu-utils ovmf dnsmasq-base ipxe ca-certificates \
 && rm -rf /var/lib/apt/lists/*
