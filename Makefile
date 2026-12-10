BIN     := mw2garmin
# What the installed application is called on screen: appName in main.go
NAME    := MyWhoosh to Garmin
VERSION := $(shell sed -n 's/^const version = "\(.*\)"/\1/p' main.go)
FLAGS   := -buildvcs=false -trimpath -ldflags "-s -w"
WINGUI  := -buildvcs=false -trimpath -tags gui -ldflags "-s -w -H=windowsgui"
WIN     := GOOS=windows GOARCH=amd64 CGO_ENABLED=0
# Oldest macOS the programs run on: the one Go itself requires. Without it,
# the window program would require the macOS of the machine that builds it.
MACMIN  := 13.0
MAC     := GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=$(MACMIN)
APP     := $(NAME).app
LINUX   := GOOS=linux CGO_ENABLED=0
TAR     := COPYFILE_DISABLE=1 tar --numeric-owner --uid 0 --gid 0 -czf
PREFIX  := $(HOME)/.local/bin
REL     := dist/release
SYSO    := rsrc_windows_amd64.syso
WINRES  := cd tools/winres && go run . -version $(VERSION)
VULN    := $(CURDIR)/dist/tools/govulncheck
NOTICES := THIRD_PARTY_NOTICES.txt
# The race detector needs cgo: without a C compiler the tests run without it
RACE    ?= $(if $(filter 1,$(shell go env CGO_ENABLED)),-race)

.PHONY: test vuln build install gui app windows release version clean

test:
	go vet ./...
	go test $(RACE) ./...

# Known vulnerabilities that the code can reach, in Go itself or in a dependency
vuln:
	GOBIN=$(CURDIR)/dist/tools go install golang.org/x/vuln/cmd/govulncheck@v1.10.0
	$(VULN) ./...
	$(VULN) -tags gui .
	$(WIN) $(VULN) -tags gui .
	$(LINUX) GOARCH=amd64 $(VULN) ./...
	cd tools/winres && $(VULN) .

build:
	go build $(FLAGS) -o dist/$(BIN) .

# macOS / Linux: tests, build, then copy into ~/.local/bin
install: test build
	mkdir -p $(PREFIX)
	install -m 755 dist/$(BIN) $(PREFIX)/$(BIN)

# Window version for this machine (on macOS it needs Xcode's command line tools)
gui:
	go vet -tags gui .
	go test $(RACE) -tags gui .
	MACOSX_DEPLOYMENT_TARGET=$(MACMIN) go build -tags gui $(FLAGS) -o dist/$(BIN)-gui .

# macOS: the window program as an application, in dist
app: gui
	sh tools/macapp.sh "$(NAME)" $(VERSION) $(MACMIN) dist/$(BIN)-gui dist

# Icon and version information of the Windows executables: "go build" links
# this file into them
$(SYSO): main.go tools/winres/main.go tools/winres/go.mod
	$(WINRES) -out ../../$(SYSO)

# Windows executables, cross-compiled from this machine: the command line one
# and the window one (double-click, no console)
windows: $(SYSO)
	$(WIN) go vet -tags gui .
	$(WIN) go build $(FLAGS) -o dist/$(BIN).exe .
	$(WIN) go build $(WINGUI) -o dist/$(BIN)-gui.exe .
	$(WINRES) -check ../../dist/$(BIN).exe
	$(WINRES) -check ../../dist/$(BIN)-gui.exe

# Files of a release. Run on macOS: its window build needs cgo. Linux gets the
# command line only. The licenses of what the programs contain go with them.
# The macOS archive holds the application too: that is where an installed one
# takes its update from. The disk image is the same application, to install.
release: $(SYSO)
	rm -rf $(REL)
	mkdir -p $(REL)
	sh tools/notices.sh > $(REL)/$(NOTICES)
	$(WIN) go vet -tags gui .
	$(WIN) go build $(FLAGS) -o $(REL)/$(BIN)-windows-amd64.exe .
	$(WIN) go build $(WINGUI) -o $(REL)/$(BIN)-gui-windows-amd64.exe .
	$(WINRES) -check ../../$(REL)/$(BIN)-windows-amd64.exe
	$(WINRES) -check ../../$(REL)/$(BIN)-gui-windows-amd64.exe
	$(MAC) go build $(FLAGS) -o $(REL)/macos/$(BIN) .
	$(MAC) CGO_ENABLED=1 go build -tags gui $(FLAGS) -o $(REL)/macos/$(BIN)-gui .
	sh tools/macapp.sh "$(NAME)" $(VERSION) $(MACMIN) $(REL)/macos/$(BIN)-gui $(REL)/macos $(REL)/$(BIN)-macos-arm64.dmg
	$(TAR) $(REL)/$(BIN)-macos-arm64.tar.gz -C $(REL)/macos $(BIN) $(BIN)-gui "$(APP)" -C $(CURDIR)/$(REL) $(NOTICES)
	rm -rf $(REL)/macos
	$(LINUX) GOARCH=amd64 go vet ./...
	for arch in amd64 arm64; do \
		$(LINUX) GOARCH=$$arch go build $(FLAGS) -o $(REL)/linux/$(BIN) . && \
		$(TAR) $(REL)/$(BIN)-linux-$$arch.tar.gz -C $(REL)/linux $(BIN) -C $(CURDIR)/$(REL) $(NOTICES) || exit 1; \
	done
	rm -rf $(REL)/linux
	cd $(REL) && shasum -a 256 $(BIN)-* > SHA256SUMS.txt

version:
	@echo $(VERSION)

clean:
	rm -rf dist $(SYSO)
