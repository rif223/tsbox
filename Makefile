# tsbox build entry points (Linux x86_64 for runtimes and rootfs).
#   make            the tsbox binary (static, CGO_ENABLED=0) to out/tsbox
#   make runtimes   the built-in JavaScript runtimes v8 and quickjs to out/runtimes (runtimes/build.sh; the first
#                   V8 build takes 1-2 hours and about 40 GB)
#   make rootfs     the box image /var/lib/tsbox/rootfs with the runtimes (sudo; DENO=… adds the runtime deno)
#   make test       go test ./... with the dev driver
#   make check      gofmt, go vet, staticcheck (if installed)
GO ?= go
OUT ?= out

.PHONY: all tsbox runtimes runtime-v8 runtime-quickjs rootfs test check
all: tsbox
tsbox:
	CGO_ENABLED=0 $(GO) build -trimpath -o $(OUT)/tsbox ./cmd/tsbox
runtimes:
	OUT=$(abspath $(OUT))/runtimes runtimes/build.sh all
runtime-v8:
	OUT=$(abspath $(OUT))/runtimes runtimes/build.sh v8
runtime-quickjs:
	OUT=$(abspath $(OUT))/runtimes runtimes/build.sh quickjs
rootfs:
	sudo RUNTIMES=$(abspath $(OUT))/runtimes DENO=$(DENO) scripts/build-rootfs.sh
test:
	$(GO) test ./...
check:
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	$(GO) vet ./...
	if command -v staticcheck >/dev/null; then staticcheck ./...; fi
