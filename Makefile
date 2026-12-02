# Release builds are static (no cgo) and stamp version information into
# the binary, shown by `vsync -V`.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null)
# Commit time rather than wall-clock time keeps builds reproducible.
DATE    ?= $(shell TZ=UTC git log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd 2>/dev/null)

LDFLAGS = -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: build test
build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o vsync .

test:
	go test -race ./...
