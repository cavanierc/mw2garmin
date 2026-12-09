package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func tarGz(t *testing.T, members map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range members {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// published serves the files of release v9.9.9 with their checksums, and counts
// the requests it gets.
type published struct {
	files map[string][]byte
	sums  string // overrides the real checksums when set
	hits  int
	*httptest.Server
}

func publish(t *testing.T, files map[string][]byte) *published {
	p := &published{files: files}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hits++
		name, ok := strings.CutPrefix(r.URL.Path, "/v9.9.9/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		if name == sumsFile {
			if p.sums != "" {
				fmt.Fprint(w, p.sums)
				return
			}
			for n, data := range p.files {
				fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(data), n)
			}
			return
		}
		data, ok := p.files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(data)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *published) updater(goos, goarch string, gui bool) updater {
	return updater{client: p.Client(), downloads: p.URL, goos: goos, goarch: goarch, gui: gui, check: accept}
}

func accept(string) error { return nil }

func TestPublishedFileOfEachBuild(t *testing.T) {
	for _, c := range []struct {
		goos, goarch string
		gui          bool
		file, member string
	}{
		{"windows", "amd64", true, "mw2garmin-gui-windows-amd64.exe", ""},
		{"windows", "amd64", false, "mw2garmin-windows-amd64.exe", ""},
		{"darwin", "arm64", true, "mw2garmin-macos-arm64.tar.gz", "mw2garmin-gui"},
		{"darwin", "arm64", false, "mw2garmin-macos-arm64.tar.gz", "mw2garmin"},
		{"linux", "amd64", false, "mw2garmin-linux-amd64.tar.gz", "mw2garmin"},
		{"linux", "arm64", false, "mw2garmin-linux-arm64.tar.gz", "mw2garmin"},
		{"linux", "amd64", true, "", ""},
		{"darwin", "amd64", false, "", ""},
		{"windows", "arm64", true, "", ""},
	} {
		file, member, ok := updater{goos: c.goos, goarch: c.goarch, gui: c.gui}.file()
		if file != c.file || member != c.member || ok != (c.file != "") {
			t.Errorf("%s/%s gui=%v: %q %q %v", c.goos, c.goarch, c.gui, file, member, ok)
		}
	}
}

func TestFetchOnlyReturnsWhatMatchesThePublishedChecksum(t *testing.T) {
	ctx := context.Background()
	exe, cli, win := []byte("new window program"), []byte("new command line"), []byte("MZ new exe")
	p := publish(t, map[string][]byte{
		"mw2garmin-gui-windows-amd64.exe": win,
		"mw2garmin-macos-arm64.tar.gz":    tarGz(t, map[string][]byte{"mw2garmin": cli, "mw2garmin-gui": exe}),
		"mw2garmin-linux-arm64.tar.gz":    tarGz(t, map[string][]byte{"LISEZMOI": []byte("rien d'autre")}),
	})

	for _, c := range []struct {
		goos, goarch string
		gui          bool
		want         []byte
	}{
		{"windows", "amd64", true, win},
		{"darwin", "arm64", true, exe},
		{"darwin", "arm64", false, cli},
	} {
		got, err := p.updater(c.goos, c.goarch, c.gui).fetch(ctx, "9.9.9")
		if err != nil || !bytes.Equal(got, c.want) {
			t.Errorf("%s gui=%v: %q, %v", c.goos, c.gui, got, err)
		}
	}

	mustFail := func(what string, u updater, ver, in string) {
		t.Helper()
		got, err := u.fetch(ctx, ver)
		if err == nil || got != nil || !strings.Contains(err.Error(), in) {
			t.Errorf("%s: %q, %v", what, got, err)
		}
	}
	mustFail("archive without the program", p.updater("linux", "arm64", false), "9.9.9", "illisible")
	mustFail("file that was never published", p.updater("windows", "amd64", false), "9.9.9", "absent des empreintes")
	mustFail("version that does not exist", p.updater("windows", "amd64", true), "1.2.3", "HTTP 404")
	mustFail("build without a published file", p.updater("darwin", "amd64", true), "9.9.9", errNoPublishedFile.Error())

	before := p.hits
	mustFail("version that is not one", p.updater("windows", "amd64", true), "9.9.9/../../x", "illisible")
	if p.hits != before {
		t.Error("a malformed version must not reach the network")
	}

	// the file changed after its checksum was published
	p.files["mw2garmin-gui-windows-amd64.exe"] = []byte("MZ something else")
	p.sums = fmt.Sprintf("%X *mw2garmin-gui-windows-amd64.exe\n", sha256.Sum256(win))
	mustFail("tampered file", p.updater("windows", "amd64", true), "9.9.9", "empreinte")
	p.files["mw2garmin-gui-windows-amd64.exe"] = win
	if got, err := p.updater("windows", "amd64", true).fetch(ctx, "9.9.9"); err != nil || !bytes.Equal(got, win) {
		t.Errorf("upper-case checksum in binary mode: %q, %v", got, err)
	}
	p.sums = "pas une empreinte  mw2garmin-gui-windows-amd64.exe\n"
	mustFail("unreadable checksums", p.updater("windows", "amd64", true), "9.9.9", "absent des empreintes")

	p.sums, p.files["mw2garmin-gui-windows-amd64.exe"] = "", nil
	mustFail("empty program", p.updater("windows", "amd64", true), "9.9.9", "vide")
}

func TestFetchRefusesOversizedFiles(t *testing.T) {
	p := publish(t, map[string][]byte{"x": bytes.Repeat([]byte("a"), 200)})
	if _, err := p.updater("windows", "amd64", true).get(context.Background(), p.URL+"/v9.9.9/x", 100); err == nil {
		t.Error("a file over the limit was accepted")
	}
	if data, err := p.updater("windows", "amd64", true).get(context.Background(), p.URL+"/v9.9.9/x", 200); err != nil || len(data) != 200 {
		t.Errorf("a file at the limit: %d bytes, %v", len(data), err)
	}
}

func TestInstallReplacesTheProgram(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mw2garmin")
	if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := install(path, []byte("new"), accept); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	entries, _ := os.ReadDir(dir)
	if string(got) != "new" || len(entries) != 1 {
		t.Fatalf("after install: %q, %d file(s) in the folder", got, len(entries))
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Errorf("mode %v", info.Mode())
	}

	// a download that does not start replaces nothing and leaves nothing behind
	var checked string
	refuse := func(file string) error {
		checked = file
		if got, _ := os.ReadFile(file); string(got) != "broken" {
			t.Errorf("the check was given %q", got)
		}
		return errors.New("ne démarre pas")
	}
	if err := install(path, []byte("broken"), refuse); err == nil || filepath.Dir(checked) != dir {
		t.Fatalf("refused download: %v, checked %q", err, checked)
	}
	got, _ = os.ReadFile(path)
	if entries, _ = os.ReadDir(dir); string(got) != "new" || len(entries) != 1 {
		t.Fatalf("after a refused download: %q, %d file(s) in the folder", got, len(entries))
	}
	// Windows only runs the file to check if it is named like a program
	exe := filepath.Join(t.TempDir(), "mw2garmin-gui.exe")
	if err := os.WriteFile(exe, []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := install(exe, []byte("broken"), refuse); err == nil || !strings.HasSuffix(checked, ".exe") {
		t.Fatalf("refused download of an exe: %v, checked %q", err, checked)
	}

	// a folder that cannot be written to: the program stays as it is
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := install(path, []byte("newer"), accept); err == nil {
		t.Fatal("install in a read-only folder must fail")
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("the program was damaged by a failed install: %q", got)
	}
}

// TestInstallOverTheRunningProgram has a copy of this test program replace
// itself while it runs, as an update does.
func TestInstallOverTheRunningProgram(t *testing.T) {
	const payload = "the new program"
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), filepath.Base(self))
	if err := os.WriteFile(path, program, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "-test.run=^TestHelperInstallOverItself$")
	cmd.Env = append(os.Environ(), "MW2GARMIN_TEST_INSTALL="+payload)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, _ := os.ReadFile(path); string(got) != payload {
		t.Fatalf("the running program was not replaced (%d bytes)", len(got))
	}
	if runtime.GOOS == "windows" {
		// Windows kept the program that was running: it goes once that program has exited
		if _, err := os.Stat(path + ".old"); err != nil {
			t.Errorf("the replaced program should have been kept aside: %v", err)
		}
		if !removeLeftover(path + ".old") {
			t.Error("the replaced program could not be removed after it exited")
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("%d files left in the folder", len(entries))
	}
}

// TestReplaceAside covers the way Windows needs, on every system.
func TestReplaceAside(t *testing.T) {
	dir := t.TempDir()
	path, fresh := filepath.Join(dir, "mw2garmin.exe"), filepath.Join(dir, ".mw2garmin-1.exe")
	write := func(file, content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	state := func() string {
		got, _ := os.ReadFile(path)
		entries, _ := os.ReadDir(dir)
		return fmt.Sprintf("%s, %d file(s)", got, len(entries))
	}
	write(path, "old")
	write(fresh, "new")
	write(path+".old", "left by an earlier update")
	if err := replace(fresh, path, true); err != nil || state() != "new, 1 file(s)" {
		t.Fatalf("replace aside: %v, %s", err, state())
	}
	// the new file cannot be moved: the old program comes back
	if err := replace(filepath.Join(dir, "absent"), path, true); err == nil || state() != "new, 1 file(s)" {
		t.Fatalf("failed replace: %v, %s", err, state())
	}
	if !removeLeftover(path+".old") || !removeLeftover(path) || state() != ", 0 file(s)" {
		t.Fatalf("removeLeftover: %s", state())
	}
}

func TestStarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	dir := t.TempDir()
	for name, ok := range map[string]bool{"exit 0": true, "exit 3": false} {
		file := filepath.Join(dir, "programme")
		if err := os.WriteFile(file, []byte("#!/bin/sh\n[ \"$1\" = version ] || exit 9\n"+name+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := starts(file); (err == nil) != ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := starts(filepath.Join(dir, "absent")); err == nil {
		t.Error("a missing file was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "texte"), []byte("pas un programme"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := starts(filepath.Join(dir, "texte")); err == nil {
		t.Error("a file that is not a program was accepted")
	}
}

// TestStartLeavesAProgramRunning starts a copy of this test program, as the
// window does after an update, and waits for the trace it leaves.
func TestStartLeavesAProgramRunning(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(t.TempDir(), "started")
	t.Setenv("MW2GARMIN_TEST_STARTED", trace)
	if err := start(self, []string{"-test.run=^TestHelperStarted$"}); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if _, err := os.Stat(trace); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the started program left no trace")
}

func TestHelperStarted(t *testing.T) {
	trace := os.Getenv("MW2GARMIN_TEST_STARTED")
	if trace == "" || len(os.Args) != 2 {
		t.Skip("helper of TestStartLeavesAProgramRunning")
	}
	if err := os.WriteFile(trace, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateCommand(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(func() { stdin = bufio.NewReader(os.Stdin) })
	program := []byte("the new command line")
	p := publish(t, map[string][]byte{"mw2garmin-linux-amd64.tar.gz": tarGz(t, map[string][]byte{"mw2garmin": program})})
	target := filepath.Join(t.TempDir(), "mw2garmin")
	latest := "9.9.9"
	run := func(typed string, args ...string) error {
		t.Helper()
		if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
		stdin = bufio.NewReader(strings.NewReader(typed))
		u := p.updater("linux", "amd64", false)
		u.target = target
		return update(ctx, args, u, func(context.Context) (string, error) { return latest, nil })
	}
	installed := func() bool {
		got, _ := os.ReadFile(target)
		return bytes.Equal(got, program)
	}

	if err := run("n\n"); err != nil || installed() {
		t.Errorf("answer no: %v, installed %v", err, installed())
	}
	if err := run(""); err == nil || installed() || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("no terminal: %v, installed %v", err, installed())
	}
	if err := run("", "--yes", "encore"); err == nil || installed() {
		t.Errorf("unexpected argument: %v", err)
	}
	if err := run("o\n"); err != nil || !installed() {
		t.Errorf("answer yes: %v, installed %v", err, installed())
	}
	if err := run("", "--yes"); err != nil || !installed() {
		t.Errorf("--yes: %v, installed %v", err, installed())
	}

	// Ctrl-C while asking GitHub, then during the download
	stopped, stop := context.WithCancel(ctx)
	stop()
	u := p.updater("linux", "amd64", false)
	u.target = target
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := update(stopped, []string{"--yes"}, u, func(ctx context.Context) (string, error) { return "", ctx.Err() }); err != errInterrupted {
		t.Errorf("stopped while asking for the version: %v", err)
	}
	err := update(stopped, []string{"--yes"}, u, func(context.Context) (string, error) { return latest, nil })
	if err == nil || installed() || !strings.Contains(err.Error(), "rien n'a été installé") {
		t.Errorf("stopped during the download: %v, installed %v", err, installed())
	}

	// nothing newer, or nothing for this system: no download
	before := p.hits
	latest = version
	if err := run("", "--yes"); err != nil || installed() {
		t.Errorf("already the latest: %v, installed %v", err, installed())
	}
	latest = "9.9.9"
	stdin = bufio.NewReader(strings.NewReader(""))
	other := p.updater("plan9", "amd64", false)
	other.target = target
	if err := update(ctx, []string{"--yes"}, other, func(context.Context) (string, error) { return latest, nil }); !errors.Is(err, errNoPublishedFile) {
		t.Errorf("no published file: %v", err)
	}
	if p.hits != before {
		t.Error("these two cases must not download anything")
	}
}

// TestReleaseFilesAreTheOnesTheUpdateAsksFor ties the names the update
// downloads to the ones "make release" writes: every installed version keeps
// asking for them.
func TestReleaseFilesAreTheOnesTheUpdateAsksFor(t *testing.T) {
	makefile, err := os.ReadFile("Makefile")
	if err != nil {
		t.Fatal(err)
	}
	rules := strings.NewReplacer("$(BIN)", "mw2garmin", "$(REL)/", "", "$$arch", "ARCH").Replace(string(makefile))
	for _, c := range []struct {
		goos, goarch string
		gui          bool
	}{
		{"windows", "amd64", true}, {"windows", "amd64", false}, {"darwin", "arm64", true}, {"darwin", "arm64", false},
		{"linux", "amd64", false}, {"linux", "arm64", false},
	} {
		file, member, ok := updater{goos: c.goos, goarch: c.goarch, gui: c.gui}.file()
		if !ok {
			t.Fatalf("%s/%s gui=%v has no published file", c.goos, c.goarch, c.gui)
		}
		written := strings.Replace(file, "linux-"+c.goarch, "linux-ARCH", 1)
		if !strings.Contains(rules, " "+written+" ") {
			t.Errorf("the Makefile does not write %s", file)
		}
		if member != "" && !strings.Contains(rules, written+" -C ") {
			t.Errorf("%s is not an archive in the Makefile", file)
		}
		if member != "" && !strings.Contains(rules, "/"+member+" .") {
			t.Errorf("the Makefile does not build %s for %s", member, file)
		}
	}
}

func TestHelperInstallOverItself(t *testing.T) {
	payload := os.Getenv("MW2GARMIN_TEST_INSTALL")
	if payload == "" {
		t.Skip("helper of TestInstallOverTheRunningProgram")
	}
	path, err := executablePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := install(path, []byte(payload), accept); err != nil {
		t.Fatal(err)
	}
}

// TestLiveFetch downloads the program of the latest release for this machine
// and checks it as an update would, without installing anything:
// MW2GARMIN_UPDATE_LIVE=1 go test -run LiveFetch -v .
func TestLiveFetch(t *testing.T) {
	if os.Getenv("MW2GARMIN_UPDATE_LIVE") == "" {
		t.Skip("MW2GARMIN_UPDATE_LIVE non défini")
	}
	ctx := context.Background()
	latest, err := latestVersion(ctx, httpClient(), releasesAPI)
	if err != nil {
		t.Fatal(err)
	}
	program, err := newUpdater().fetch(ctx, latest)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("version %s : %d octets, empreinte conforme", latest, len(program))
}
