# Build outputs go to dist/.
#
#   make all              relay (linux/amd64) + connector (windows/amd64)
#                         + connector (darwin/arm64, only when built on a Mac)
#   make mac-app          (Mac only) universal connector -> dist/ibis-connector.app
#                         and dist/ibis-connector-mac.zip. Ad-hoc signed.
#   make test             go vet + go test
#
# mac-app options (optional):
#   SIGN_ID="Developer ID Application: Name (TEAMID)"   real signing identity
#   NOTARY_PROFILE=name   notarytool keychain profile; with SIGN_ID, the zip is
#                         notarized and stapled (see docs/admin.md)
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

.PHONY: FORCE all relay connector-windows connector-darwin mac-app test clean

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

APP     := $(DIST)/ibis-connector.app
MAC_ZIP := $(DIST)/ibis-connector-mac.zip
SIGN_ID ?= -
NOTARY_PROFILE ?=

mac-app: FORCE | $(DIST)
ifneq ($(HOST_OS),Darwin)
	$(error mac-app must be built on a Mac (tray needs cgo))
endif
	CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/connector-darwin-arm64 ./cmd/connector
	CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/connector-darwin-amd64 ./cmd/connector
	rm -rf $(APP) $(MAC_ZIP)
	mkdir -p $(APP)/Contents/MacOS
	lipo -create -output $(APP)/Contents/MacOS/ibis-connector $(DIST)/connector-darwin-arm64 $(DIST)/connector-darwin-amd64
	cp packaging/macos/Info.plist $(APP)/Contents/Info.plist
	plutil -lint $(APP)/Contents/Info.plist
ifeq ($(SIGN_ID),-)
	codesign --force --deep -s - $(APP)
else
	codesign --force --deep --options runtime --timestamp -s "$(SIGN_ID)" $(APP)
endif
	ditto -c -k --keepParent $(APP) $(MAC_ZIP)
ifneq ($(NOTARY_PROFILE),)
ifneq ($(SIGN_ID),-)
	xcrun notarytool submit $(MAC_ZIP) --keychain-profile "$(NOTARY_PROFILE)" --wait
	xcrun stapler staple $(APP)
	rm -f $(MAC_ZIP)
	ditto -c -k --keepParent $(APP) $(MAC_ZIP)
endif
endif

test:
	$(GO) vet ./...
	$(GO) test ./...

clean:
	rm -rf $(DIST)
