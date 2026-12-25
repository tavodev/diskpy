# The latest tag, without its "v".
VERSION   ?= $(or $(patsubst v%,%,$(shell git describe --tags --abbrev=0 2>/dev/null)),0.1.0)
APP       := build/diskpy.app
ARCHS     ?= $(shell go env GOARCH)
MIN_MACOS := 13.0

CGO_CFLAGS   ?= -O2 -g
CGO_CXXFLAGS ?= -O2 -g
CGO_LDFLAGS  ?= -O2 -g
TARGET_FLAG  := -mmacosx-version-min=$(MIN_MACOS)

STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.11.0

# "-" signs ad hoc, which only works on this Mac. A release needs the name of a
# "Developer ID Application" certificate and a notarytool profile with the
# credentials for notarization, both in the keychain. See "Releases" in the README.
SIGN_IDENTITY  ?= -
NOTARY_PROFILE ?=
SIGN_FLAGS      = $(if $(filter-out -,$(SIGN_IDENTITY)),--options runtime --timestamp)
ZIP             = build/diskpy-$(VERSION).zip

.PHONY: build app run test test-integration check release publish clean

build:
	go build -o diskpy .

# app builds a double-clickable bundle for ARCHS, signed with SIGN_IDENTITY.
app:
	rm -rf $(APP) build/icon.iconset
	mkdir -p $(APP)/Contents/MacOS $(APP)/Contents/Resources build/icon.iconset
	for arch in $(ARCHS); do \
		CGO_ENABLED=1 GOARCH=$$arch \
		CGO_CFLAGS="$(CGO_CFLAGS) $(TARGET_FLAG)" \
		CGO_CXXFLAGS="$(CGO_CXXFLAGS) $(TARGET_FLAG)" \
		CGO_LDFLAGS="$(CGO_LDFLAGS) $(TARGET_FLAG)" \
		go build -ldflags "-s -w" -o build/diskpy-$$arch . || exit 1; \
	done
	lipo -create $(ARCHS:%=build/diskpy-%) -output $(APP)/Contents/MacOS/diskpy
	sed -e 's/@VERSION@/$(VERSION)/g' -e 's/@MIN_MACOS@/$(MIN_MACOS)/g' packaging/Info.plist > $(APP)/Contents/Info.plist
	for s in 16 32 128 256 512; do \
		sips -z $$s $$s packaging/Icon.png --out build/icon.iconset/icon_$${s}x$${s}.png >/dev/null; \
		sips -z $$((s*2)) $$((s*2)) packaging/Icon.png --out build/icon.iconset/icon_$${s}x$${s}@2x.png >/dev/null; \
	done
	iconutil -c icns build/icon.iconset -o $(APP)/Contents/Resources/icon.icns
	rm -rf build/icon.iconset
	codesign --force $(SIGN_FLAGS) --sign "$(SIGN_IDENTITY)" $(APP)
	@echo "Built $(APP)"

run: app
	open $(APP)

test:
	go test -race -short ./...

test-integration:
	go test -race ./...

# check runs everything expected to pass before pushing. The linters are fetched
# on first use, and govulncheck queries the Go vulnerability database.
check:
	@files=$$(gofmt -l .) || exit 1; \
	if [ -n "$$files" ]; then echo "Run gofmt -w on:"; echo "$$files"; exit 1; fi
	go vet ./...
	GOOS=linux CGO_ENABLED=0 go vet ./internal/scan
	go run $(STATICCHECK) ./...
	$(MAKE) test
	go run $(GOVULNCHECK) ./...

# release builds, signs and notarizes the version tagged at HEAD, without
# publishing anything.
release:
	@test "$(SIGN_IDENTITY)" != "-" || { echo "Set SIGN_IDENTITY to a Developer ID Application certificate"; exit 1; }
	@test -n "$(NOTARY_PROFILE)" || { echo "Set NOTARY_PROFILE to a notarytool keychain profile"; exit 1; }
	@test -z "$$(git status --porcelain)" || { echo "Commit or discard your changes first"; exit 1; }
	@test "$$(git describe --tags --exact-match 2>/dev/null)" = "v$(VERSION)" || { echo "HEAD is not tagged v$(VERSION)"; exit 1; }
	$(MAKE) check
	$(MAKE) app ARCHS="arm64 amd64"
	ditto -c -k --keepParent $(APP) $(ZIP)
	xcrun notarytool submit $(ZIP) --keychain-profile "$(NOTARY_PROFILE)" --wait
	xcrun stapler staple $(APP)
	spctl --assess --type execute --verbose $(APP)
	ditto -c -k --keepParent $(APP) $(ZIP) # again, now with the ticket
	cd build && shasum -a 256 $(notdir $(ZIP)) > $(notdir $(ZIP)).sha256
	@echo "Built $(ZIP)"

# publish uploads what release built to GitHub. The tag must be pushed already.
publish:
	@test -f $(ZIP) && test -f $(ZIP).sha256 || { echo "Run make release first"; exit 1; }
	xcrun stapler validate $(APP)
	gh release create v$(VERSION) $(ZIP) $(ZIP).sha256 --verify-tag --title "diskpy $(VERSION)" --generate-notes

clean:
	rm -rf build diskpy
