SHELL := /bin/bash
GO_IMAGE ?= golang:1.26-bookworm
GOPROXY ?= https://goproxy.cn,https://proxy.golang.org,direct
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
APPNAME ?= app-hub
TVHUB_APPNAME ?= tv-hub
FPK_VERSION ?= 0.2.3
SIGN ?= 1
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X apphub/internal/version.Version=$(VERSION) -X apphub/internal/version.BuildTime=$(BUILD_TIME)

# Go work happens inside golang:1.25 — the NAS host has no Go toolchain.
GO = docker run --rm \
	-v "$(CURDIR)":/src \
	-v "$(CURDIR)/.cache/go-mod":/go/pkg/mod \
	-v "$(CURDIR)/.cache/go-build":/root/.cache/go-build \
	-w /src \
	-e CGO_ENABLED=0 \
	-e GOFLAGS=-mod=mod \
	-e GOPROXY=$(GOPROXY) \
	$(GO_IMAGE) go

.PHONY: cache mod tidy build cross test vet fmt verify clean docker-build fpk

cache:
	@mkdir -p .cache/go-mod .cache/go-build dist

mod tidy: cache
	$(GO) mod tidy

build: cache
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/apphub ./cmd/apphub
	@ls -lh dist/apphub

# Static binaries for NAS (amd64) and ARM boxes (arm64), no host Go needed.
cross: cache
	@for arch in amd64 arm64; do \
		echo "building linux/$$arch"; \
		docker run --rm \
			-v "$(CURDIR)":/src \
			-v "$(CURDIR)/.cache/go-mod":/go/pkg/mod \
			-v "$(CURDIR)/.cache/go-build":/root/.cache/go-build \
			-w /src \
			-e CGO_ENABLED=0 \
			-e GOOS=linux \
			-e GOARCH=$$arch \
			-e GOFLAGS=-mod=mod \
			-e GOPROXY=$(GOPROXY) \
			$(GO_IMAGE) go build -trimpath -ldflags "$(LDFLAGS)" -o dist/apphub-linux-$$arch ./cmd/apphub || exit 1; \
	done
	@ls -lh dist/apphub-linux-*

test: cache
	$(GO) test ./...

vet: cache
	$(GO) vet ./...

verify: vet test

fmt: cache
	$(GO) fmt ./...

clean:
	rm -rf dist .cache/go-build

docker-build:
	docker build --build-arg VERSION=$(VERSION) --build-arg BUILD_TIME=$(BUILD_TIME) \
		-t app-hub:latest -t app-hub:$(VERSION) .

# 打飞牛 fnOS 的 fPK（x86 / arm），依赖本机 fnpack 和网络下载固定版本的 adb。
fpk: cross
	APPNAME=$(TVHUB_APPNAME) VERSION=$(FPK_VERSION) SIGN=$(SIGN) ./packaging/fnos/build.sh
