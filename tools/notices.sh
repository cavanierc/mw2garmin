#!/bin/sh
# Prints the licenses of the software the published programs contain, taken
# from the modules "go build" compiles into them. Run from the repository root.
set -eu

modules() { go list -deps "$@" -f '{{with .Module}}{{.Path}}{{end}}' .; }

all=$({
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 modules -tags gui
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=1 modules -tags gui
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 modules
} | sort -u | grep -v '^mw2garmin$')

# The text printed for Go itself points to the license of this module.
echo "$all" | grep -qx golang.org/x/sys || { echo "notices: golang.org/x/sys is no longer compiled in" >&2; exit 1; }

cat <<'TEXT'
mw2garmin is distributed under the MIT license: see LICENSE in its repository,
https://github.com/cavanierc/mw2garmin

The published programs also contain the software listed below.

Go runtime and standard library (https://go.dev): under the license of
The Go Authors, the text reproduced below for golang.org/x/sys.
TEXT

for module in $all; do
	dir=$(go list -m -f '{{.Dir}}' "$module")
	version=$(go list -m -f '{{.Version}}' "$module")
	printf '\n%s\n%s %s\n%s\n\n' ------------------------------------------------------------ "$module" "$version" ------------------------------------------------------------
	cat "$dir/LICENSE"
done
