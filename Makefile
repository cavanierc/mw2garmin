BIN     := mw2garmin
VERSION := $(shell sed -n 's/^const version = "\(.*\)"/\1/p' main.go)
FLAGS   := -buildvcs=false -trimpath -ldflags "-s -w"
WINGUI  := -buildvcs=false -trimpath -tags gui -ldflags "-s -w -H=windowsgui"
WIN     := GOOS=windows GOARCH=amd64 CGO_ENABLED=0
MAC     := GOOS=darwin GOARCH=arm64
PREFIX  := $(HOME)/.local/bin
REL     := dist/release

.PHONY: test build install gui windows release version clean

test:
	go vet ./...
	go test ./...

build:
	go build $(FLAGS) -o dist/$(BIN) .

# macOS / Linux: tests, build, then copy into ~/.local/bin
install: test build
	mkdir -p $(PREFIX)
	install -m 755 dist/$(BIN) $(PREFIX)/$(BIN)

# Window version for this machine (on macOS it needs Xcode's command line tools)
gui:
	go vet -tags gui .
	go test -tags gui .
	go build -tags gui $(FLAGS) -o dist/$(BIN)-gui .

# Windows executables, cross-compiled from this machine: the command line one
# and the window one (double-click, no console)
windows:
	$(WIN) go vet -tags gui .
	$(WIN) go build $(FLAGS) -o dist/$(BIN).exe .
	$(WIN) go build $(WINGUI) -o dist/$(BIN)-gui.exe .

# Files of a release. Run on macOS: its window build needs cgo.
release:
	rm -rf $(REL)
	$(WIN) go vet -tags gui .
	$(WIN) go build $(FLAGS) -o $(REL)/$(BIN)-windows-amd64.exe .
	$(WIN) go build $(WINGUI) -o $(REL)/$(BIN)-gui-windows-amd64.exe .
	$(MAC) go build $(FLAGS) -o $(REL)/macos/$(BIN) .
	$(MAC) CGO_ENABLED=1 go build -tags gui $(FLAGS) -o $(REL)/macos/$(BIN)-gui .
	COPYFILE_DISABLE=1 tar --numeric-owner --uid 0 --gid 0 -czf $(REL)/$(BIN)-macos-arm64.tar.gz -C $(REL)/macos $(BIN) $(BIN)-gui
	rm -rf $(REL)/macos
	cd $(REL) && shasum -a 256 $(BIN)-* > SHA256SUMS.txt

version:
	@echo $(VERSION)

clean:
	rm -rf dist
