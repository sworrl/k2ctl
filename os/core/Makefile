# k2core build. Go 1.23, no cgo. See BUILD.md.
GO ?= $(shell command -v go 2>/dev/null || echo $(HOME)/.local/opt/go/bin/go)
GOENV = GOTOOLCHAIN=local GOPATH=$(HOME)/.cache/k2os-go
VERSION ?= 0.1.0
LDFLAGS = -s -w -X main.version=$(VERSION)

.PHONY: build test arm vet clean

build:
	$(GOENV) $(GO) build -ldflags '$(LDFLAGS)' -o bin/k2core ./cmd/k2core

test:
	$(GOENV) $(GO) vet ./...
	$(GOENV) $(GO) test -race -count=1 ./...

arm:
	$(GOENV) CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/k2core-armv7 ./cmd/k2core

vet:
	$(GOENV) $(GO) vet ./...

clean:
	rm -rf bin
