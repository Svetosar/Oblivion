# SPDX-License-Identifier: AGPL-3.0-or-later
GO      ?= go
BIN     := bin/oblivion
IMAGE   ?= localhost/oblivion:dev
ENGINE  ?= podman

.PHONY: build test vet check run image image-save admin release
# Build the admin SPA into internal/admin/dist (embedded into the binary).
admin:
	find internal/admin/dist -mindepth 1 ! -name .gitkeep -delete
	cd admin && npm ci && npm run build
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o $(BIN) ./cmd/oblivion
vet:
	$(GO) vet ./...
test:
	$(GO) test -race ./...
check: vet test
run: admin build
	OBLIVION_SECURE_COOKIE=false $(BIN)
image:
	$(ENGINE) build --format docker -f deploy/Containerfile -t $(IMAGE) .
image-save: image
	mkdir -p dist && $(ENGINE) save $(IMAGE) | gzip > dist/oblivion-image.tar.gz
release: check admin
	@test -n "$(IMAGE)" || (echo "usage: make release IMAGE=docker.io/<user>/oblivion VERSION=v0.1.0-alpha.1" >&2; exit 1)
	@test -n "$(VERSION)" || (echo "usage: make release IMAGE=docker.io/<user>/oblivion VERSION=v0.1.0-alpha.1" >&2; exit 1)
	$(ENGINE) build --format docker -f deploy/Containerfile -t $(IMAGE):$(VERSION) -t $(IMAGE):alpha .
