#!/usr/bin/env bash
# Builds the node image and pushes it: scripts/push-node-image.sh NAME TAG
# Prints name= and digest=, for GitHub Actions also as the step's outputs.
# Used by release.yml, and by e2e.yml with a registry on the runner.
set -eu -o pipefail
NAME=$1
TAG=$2
docker build --pull --platform linux/amd64 \
	--label org.opencontainers.image.source=https://github.com/the-daonm/bmbox \
	--label org.opencontainers.image.description="Node image of bmbox: QEMU, OVMF, dnsmasq and iPXE" \
	--label org.opencontainers.image.version="$TAG" \
	-t "$NAME:$TAG" - <"$(dirname "$0")/../pkg/container/Dockerfile" >&2
docker push "$NAME:$TAG" >&2
DIGEST=$(docker image inspect -f '{{range .RepoDigests}}{{println .}}{{end}}' "$NAME:$TAG" | sed -n "s|^$NAME@||p" | head -1)
[[ $DIGEST =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "no digest for $NAME:$TAG: '$DIGEST'" >&2; exit 1; }
printf 'name=%s\ndigest=%s\n' "$NAME" "$DIGEST" | tee -a "${GITHUB_OUTPUT:-/dev/null}"
