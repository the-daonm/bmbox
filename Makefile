# bmbox builds for linux/amd64: its domains are x86_64 (q35 + OVMF).
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
PKG     := github.com/the-daonm/bmbox/cmd
LDFLAGS := -s -w -X $(PKG).version=$(VERSION) -X $(PKG).commit=$(COMMIT) -X $(PKG).date=$(DATE)
# The published node image of a release, name@sha256:digest (see release.yml).
# Without it, bmbox builds the image where it is used.
NODE_IMAGE ?=
LDFLAGS += $(if $(NODE_IMAGE),-X github.com/the-daonm/bmbox/pkg/container.published=$(NODE_IMAGE))
GO      ?= go
NFPM    := $(GO) run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.47.0
STATICCHECK := $(GO) run honnef.co/go/tools/cmd/staticcheck@v0.8.2

.PHONY: build test lint e2e e2e-container e2e-ironic e2e-metal3 e2e-maas e2e-tinkerbell dist packages docs clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/bmbox .

test:
	$(GO) test ./...

lint:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	$(STATICCHECK) ./...

# On a libvirt host with sudo (see scripts/e2e.sh).
e2e: build
	BMBOX=bin/bmbox scripts/e2e.sh

# On a host with Docker or Podman, KVM and sudo.
e2e-container: build
	BMBOX=bin/bmbox scripts/e2e-container.sh

# The same, and downloads 300 MiB (E2E_CACHE=dir keeps them). BOOT is ipxe or
# virtual-media.
e2e-ironic: build
	BMBOX=bin/bmbox scripts/e2e-ironic.sh $(BOOT)

# With Docker, kind, kubectl and 8 GiB of free memory; downloads 2 GiB.
e2e-metal3: build
	BMBOX=bin/bmbox scripts/e2e-metal3.sh

# With snapd, on a host without MAAS, and 12 GiB of free memory; downloads 1 GiB.
e2e-maas: build
	BMBOX=bin/bmbox scripts/e2e-maas.sh

# With kubectl, Docker or Podman and 8 GiB of free memory; downloads 800 MiB.
e2e-tinkerbell: build
	BMBOX=bin/bmbox scripts/e2e-tinkerbell.sh

# Release artifacts in dist/: a tarball, a .deb and an .rpm.
dist: build
	rm -rf dist && mkdir -p dist/bmbox-$(VERSION)-linux-amd64
	cp bin/bmbox README.md dist/bmbox-$(VERSION)-linux-amd64/
	cp -r examples dist/bmbox-$(VERSION)-linux-amd64/
	tar -C dist -czf dist/bmbox-$(VERSION)-linux-amd64.tar.gz bmbox-$(VERSION)-linux-amd64
	rm -rf dist/bmbox-$(VERSION)-linux-amd64
	$(MAKE) packages

packages:
	mkdir -p dist
	VERSION=$(VERSION) $(NFPM) package --config packaging/nfpm.yaml --packager deb --target dist/
	VERSION=$(VERSION) $(NFPM) package --config packaging/nfpm.yaml --packager rpm --target dist/
	cd dist && sha256sum * > SHA256SUMS

# Documentation site (GitHub Pages), served on http://127.0.0.1:8000.
docs:
	python3 -m venv .venv-docs && .venv-docs/bin/pip install -q -r docs/requirements.txt
	.venv-docs/bin/mkdocs serve

clean:
	rm -rf bin dist site
