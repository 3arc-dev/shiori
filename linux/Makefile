PREFIX ?= $(HOME)/.local
BUILD ?= build
BASE16 := ../macos/Sources/ShioriApp/Base16
MERMAID := ../macos/Sources/ShioriShared/Mermaid
ICON := ../ios/Resources/Assets.xcassets/AppIcon.appiconset/AppIcon.png
DESKTOP := dev._3arc.shiori.desktop

.PHONY: all test smoke install
all:
	mkdir -p "$(BUILD)/bin" "$(BUILD)/share/shiori/Base16" "$(BUILD)/share/shiori/Mermaid"
ifneq ($(FRONTEND_ONLY),1)
	out=$$(cd "$(BUILD)/bin" && pwd) && cd .. && go build $(GO_BUILD_FLAGS) -o "$$out/shiori" ./cmd/shiori
endif
	CGO_ENABLED=1 go build $(GO_BUILD_FLAGS) -o "$(BUILD)/bin/shiori-gtk" ./cmd/shiori-gtk
	install -m 644 $(BASE16)/catalog.json $(BASE16)/LICENSE.txt "$(BUILD)/share/shiori/Base16/"
	install -m 644 $(MERMAID)/mermaid.min.js $(MERMAID)/LICENSE $(MERMAID)/README.txt render_mermaid.py "$(BUILD)/share/shiori/Mermaid/"

test:
	go vet ./...
	go test -race ./...
	desktop-file-validate $(DESKTOP)

smoke: all
	./smoke-test.sh "$$(cd "$(BUILD)/bin" && pwd)"

install: all
	install -d "$(DESTDIR)$(PREFIX)/bin" "$(DESTDIR)$(PREFIX)/share/shiori/Base16" "$(DESTDIR)$(PREFIX)/share/shiori/Mermaid" \
		"$(DESTDIR)$(PREFIX)/share/applications" "$(DESTDIR)$(PREFIX)/share/icons/hicolor/1024x1024/apps"
ifneq ($(FRONTEND_ONLY),1)
	install -m 755 "$(BUILD)/bin/shiori" "$(DESTDIR)$(PREFIX)/bin/"
endif
	install -m 755 "$(BUILD)/bin/shiori-gtk" "$(DESTDIR)$(PREFIX)/bin/"
	install -m 644 "$(BUILD)/share/shiori/Base16/catalog.json" "$(BUILD)/share/shiori/Base16/LICENSE.txt" "$(DESTDIR)$(PREFIX)/share/shiori/Base16/"
	install -m 644 $(MERMAID)/mermaid.min.js $(MERMAID)/LICENSE $(MERMAID)/README.txt render_mermaid.py "$(DESTDIR)$(PREFIX)/share/shiori/Mermaid/"
	install -m 644 $(ICON) "$(DESTDIR)$(PREFIX)/share/icons/hicolor/1024x1024/apps/dev.3arc.shiori.png"
	sed 's|^Exec=shiori-gtk |Exec="$(PREFIX)/bin/shiori-gtk" |' $(DESKTOP) > "$(DESTDIR)$(PREFIX)/share/applications/$(DESKTOP)"
