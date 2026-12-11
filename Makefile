# Build outputs go to dist/.
#
#   make all              relay (linux/amd64) + connector (windows/amd64)
#                         + connector (darwin/arm64, only when built on a Mac)
#   make test             go vet + go test
#
# The tray library needs cgo on macOS, so the darwin connector can only be
# built on a Mac. The windows connector and the linux relay are pure Go and
# cross-compile from any OS.

GO      ?= go
DIST    := dist
LDFLAGS := -s -w
HOST_OS := $(shell uname -s)

TARGETS := $(DIST)/relay-linux-amd64 $(DIST)/connector-windows-amd64.exe
ifeq ($(HOST_OS),Darwin)
TARGETS += $(DIST)/connector-darwin-arm64
endif

.PHONY: FORCE all relay connector-windows connector-darwin test clean

all: $(TARGETS)

relay: $(DIST)/relay-linux-amd64
connector-windows: $(DIST)/connector-windows-amd64.exe
connector-darwin: $(DIST)/connector-darwin-arm64

FORCE:

$(DIST):
	mkdir -p $(DIST)

$(DIST)/relay-linux-amd64: FORCE | $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $@ ./cmd/relay

$(DIST)/connector-windows-amd64.exe: FORCE | $(DIST)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -trimpath -ldflags "$(LDFLAGS) -H=windowsgui" -o $@ ./cmd/connector

$(DIST)/connector-darwin-arm64: FORCE | $(DIST)
ifneq ($(HOST_OS),Darwin)
	$(error connector-darwin must be built on a Mac (tray needs cgo))
endif
	CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $@ ./cmd/connector

test:
	$(GO) vet ./...
	$(GO) test ./...

clean:
	rm -rf $(DIST)
