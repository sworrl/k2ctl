# k2cam build. Needs Go 1.23 (no network after the first `make deps`).
GO       ?= $(shell command -v go 2>/dev/null || echo $(HOME)/.local/opt/go/bin/go)
GOENV    := GOTOOLCHAIN=local GOPATH=$(HOME)/.cache/k2os-go GOFLAGS=-mod=readonly
VERSION  ?= $(shell date +%Y.%m.%d)
LDFLAGS  := -s -w -X main.version=$(VERSION)
OUT      := build

.PHONY: all arm host test test-short vet fmt deps run clean size

all: test arm

# static ARMv7 binary for the K2 (Allwinner T113, Cortex-A7, hard float)
arm:
	@mkdir -p $(OUT)
	$(GOENV) CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(OUT)/k2cam-linux-armv7 ./cmd/k2cam
	@ls -l $(OUT)/k2cam-linux-armv7

host:
	@mkdir -p $(OUT)
	$(GOENV) CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(OUT)/k2cam ./cmd/k2cam

test:
	$(GOENV) $(GO) test -race -count=1 ./...

test-short:
	$(GOENV) $(GO) test -short -count=1 ./...

vet:
	$(GOENV) $(GO) vet ./...
	$(GOENV) GOOS=linux GOARCH=arm GOARM=7 $(GO) vet ./...

fmt:
	$(dir $(GO))gofmt -w .

deps:
	$(GOENV) GOFLAGS=-mod=mod $(GO) mod download

# play the test clip on this machine: http://127.0.0.1:18000/ and rtsp://127.0.0.1:18554/live
run: host
	$(OUT)/k2cam -config $(OUT)/no-config.json -file internal/testdata/sample.h264 \
		-listen 127.0.0.1:18000 -rtsp 127.0.0.1:18554 -timelapse-dir $(OUT)/timelapse -moonraker off

size: arm
	@stat -f '%z bytes' $(OUT)/k2cam-linux-armv7 2>/dev/null || stat -c '%s bytes' $(OUT)/k2cam-linux-armv7

clean:
	rm -rf $(OUT)
