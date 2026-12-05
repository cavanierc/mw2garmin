BIN     := mw2garmin
FLAGS   := -buildvcs=false -trimpath -ldflags "-s -w"
WINGUI  := -buildvcs=false -trimpath -tags gui -ldflags "-s -w -H=windowsgui"
PREFIX  := $(HOME)/.local/bin

.PHONY: test build install gui windows clean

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
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet -tags gui .
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build $(FLAGS) -o dist/$(BIN).exe .
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build $(WINGUI) -o dist/$(BIN)-gui.exe .

clean:
	rm -rf dist
