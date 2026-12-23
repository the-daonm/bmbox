# Image of bmbox nodes: QEMU and UEFI firmware. The bmbox binary itself is
# mounted from the host, so both always have the same version.
FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends qemu-system-x86 qemu-utils ovmf \
 && rm -rf /var/lib/apt/lists/*
