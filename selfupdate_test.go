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

// tarEntry is a member of an archive that is not a plain program.
type tarEntry struct {
	name, data string
	kind       byte // tar.TypeReg when zero
	mode       int64
}

func tarOf(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.data)), Typeflag: e.kind}
		switch e.kind {
		case 0:
			h.Typeflag = tar.TypeReg
		case tar.TypeSymlink:
			h.Linkname, h.Size = e.data, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := tw.Write([]byte(e.data)); err != nil {
				t.Fatal(err)
			}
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

func TestBundleOf(t *testing.T) {
	for program, want := range map[string]string{
		"/Applications/mw2garmin.app/Contents/MacOS/mw2garmin-gui":      "/Applications/mw2garmin.app",
		"/Users/moi/Mes apps/Vélo 2.app/Contents/MacOS/mw2garmin-gui":   "/Users/moi/Mes apps/Vélo 2.app",
		"/Users/moi/bin/mw2garmin-gui":                                  "",
		"/Applications/mw2garmin.app/Contents/Resources/mw2garmin-gui":  "",
		"/Applications/mw2garmin/Contents/MacOS/mw2garmin-gui":          "",
		"/Applications/mw2garmin.app/Contents/MacOS/sous/mw2garmin-gui": "",
		"mw2garmin-gui": "",
	} {
		got, ok := bundleOf(filepath.FromSlash(program))
		if filepath.ToSlash(got) != want || ok != (want != "") {
			t.Errorf("bundleOf(%q) = %q, %v", program, got, ok)
		}
	}
}

func TestRelaunchCommand(t *testing.T) {
	in := filepath.FromSlash("/Applications/mw2garmin.app/Contents/MacOS/mw2garmin-gui")
	app := filepath.FromSlash("/Applications/mw2garmin.app")
	for _, c := range []struct {
		goos, path string
		args       []string
		want       string
	}{
		{"darwin", in, nil, "/usr/bin/open -n " + app},
		{"darwin", in, []string{"gui"}, "/usr/bin/open -n " + app + " --args gui"},
		{"darwin", "/Users/moi/bin/mw2garmin-gui", []string{"gui"}, "/Users/moi/bin/mw2garmin-gui gui"},
		{"windows", in, nil, in},
	} {
		name, args := relaunchCommand(c.goos, c.path, c.args)
		if got := strings.Join(append([]string{name}, args...), " "); got != c.want {
			t.Errorf("%s %s %v: %q", c.goos, c.path, c.args, got)
		}
	}
}

// An installed macOS application is replaced as a whole, from the same archive
// as the bare programs.
func TestUpdateOfAMacApplication(t *testing.T) {
	ctx := context.Background()
	const exe = appBundle + "/Contents/MacOS/mw2garmin-gui"
	whole := []tarEntry{
		{name: "mw2garmin", data: "bare command line", mode: 0o755},
		{name: "mw2garmin-gui", data: "bare window", mode: 0o755},
		{name: appBundle + "/", kind: tar.TypeDir, mode: 0o755},
		{name: appBundle + "/Contents/", kind: tar.TypeDir, mode: 0o755},
		{name: appBundle + "/Contents/Info.plist", data: "new plist", mode: 0o644},
		{name: exe, data: "new window", mode: 0o755},
		{name: appBundle + "/Contents/Resources/mw2garmin.icns", data: "icon", mode: 0o644},
		{name: appBundle + "/Contents/_CodeSignature/CodeResources", data: "seal", mode: 0o644},
		{name: appBundle + "/../../ailleurs", data: "outside", mode: 0o644},
		{name: "THIRD_PARTY_NOTICES.txt", data: "licenses", mode: 0o644},
	}
	const file = "mw2garmin-macos-arm64.tar.gz"
	p := publish(t, map[string][]byte{file: tarOf(t, whole...)})

	// the application as the user keeps it: renamed, in a folder of its own
	root := t.TempDir()
	apps := filepath.Join(root, "Applications")
	bundle := filepath.Join(apps, "Mon mw2garmin.app")
	program := filepath.Join(bundle, "Contents", "MacOS", "mw2garmin-gui")
	reset := func() {
		t.Helper()
		if err := os.RemoveAll(apps); err != nil {
			t.Fatal(err)
		}
		for name, content := range map[string]string{
			program: "old window",
			filepath.Join(bundle, "Contents", "Info.plist"):              "old plist",
			filepath.Join(bundle, "Contents", "Resources", "ancien.txt"): "gone in the new version",
		} {
			if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte(content), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// state lists every file under the temporary folder with its content
	state := func() string {
		var lines []string
		filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				content, _ := os.ReadFile(path)
				rel, _ := filepath.Rel(root, path)
				lines = append(lines, filepath.ToSlash(rel)+"="+string(content))
			}
			return nil
		})
		return strings.Join(lines, "\n")
	}
	const in = "Applications/Mon mw2garmin.app/Contents/"
	old := in + "Info.plist=old plist\n" + in + "MacOS/mw2garmin-gui=old window\n" + in + "Resources/ancien.txt=gone in the new version"
	fresh := in + "Info.plist=new plist\n" + in + "MacOS/mw2garmin-gui=new window\n" + in + "Resources/mw2garmin.icns=icon\n" + in + "_CodeSignature/CodeResources=seal"
	u := p.updater("darwin", "arm64", true)
	u.target = program

	reset()
	var checked string
	u.check = func(file string) error {
		checked = file
		if got, _ := os.ReadFile(file); string(got) != "new window" {
			t.Errorf("the check was given %q", got)
		}
		return nil
	}
	if got, err := u.run(ctx, "9.9.9"); err != nil || got != program || state() != fresh {
		t.Fatalf("update: %q, %v\n%s", got, err, state())
	}
	if filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(checked))))) != apps {
		t.Errorf("the new application was checked in %s, not next to the installed one", checked)
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{program: 0o755, filepath.Join(bundle, "Contents", "Info.plist"): 0o644} {
			if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s: %v, %v", name, info.Mode(), err)
			}
		}
	}

	// a program outside an application still takes the bare one
	bare := filepath.Join(root, "mw2garmin-gui")
	if err := os.WriteFile(bare, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	u.target, u.check = bare, accept
	if _, err := u.run(ctx, "9.9.9"); err != nil || !strings.Contains(state(), "\nmw2garmin-gui=bare window") {
		t.Fatalf("bare program: %v\n%s", err, state())
	}
	if err := os.Remove(bare); err != nil {
		t.Fatal(err)
	}
	u.target = program

	mustFail := func(what, in string) {
		t.Helper()
		reset()
		before := p.hits
		_, err := u.run(ctx, "9.9.9")
		if err == nil || !strings.Contains(err.Error(), in) || state() != old {
			t.Errorf("%s: %v\n%s", what, err, state())
		}
		if what == "moved by macOS" && p.hits != before {
			t.Errorf("%s: nothing should be downloaded", what)
		}
	}
	u.check = func(string) error { return errors.New("ne démarre pas") }
	mustFail("application that does not start", "ne démarre pas")
	u.check = accept

	p.files[file] = tarOf(t, whole[:2]...)
	mustFail("archive of a version without the application", appBundle)
	p.files[file] = tarOf(t, append(whole[:5:5], tarEntry{name: appBundle + "/Contents/MacOS/autre", data: "x", mode: 0o755})...)
	mustFail("application without its program", appBundle)
	p.files[file] = tarOf(t, append(whole[:6:6], tarEntry{name: appBundle + "/Contents/lien", data: "/etc", kind: tar.TypeSymlink})...)
	mustFail("link in the application", appBundle)
	other := tarEntry{name: "Autre.app/Contents/MacOS/mw2garmin-gui", data: "another one", mode: 0o755}
	p.files[file] = tarOf(t, append(whole[:8:8], other)...)
	mustFail("two applications in the archive", appBundle)

	// a later version may be called otherwise: the installed one keeps its place
	p.files[file] = tarOf(t, whole[0], whole[1], other)
	reset()
	if _, err := u.run(ctx, "9.9.9"); err != nil || state() != in+"MacOS/mw2garmin-gui=another one" {
		t.Errorf("application renamed by a later version: %v\n%s", err, state())
	}
	p.files[file] = tarOf(t, whole...)

	if err := os.RemoveAll(apps); err != nil {
		t.Fatal(err)
	}
	apps = filepath.Join(root, "T", "AppTranslocation", "1F0C", "d")
	bundle = filepath.Join(apps, "mw2garmin.app")
	program = filepath.Join(bundle, "Contents", "MacOS", "mw2garmin-gui")
	u.target = program
	old = "T/AppTranslocation/1F0C/d/mw2garmin.app/Contents/Info.plist=old plist\n" +
		"T/AppTranslocation/1F0C/d/mw2garmin.app/Contents/MacOS/mw2garmin-gui=old window\n" +
		"T/AppTranslocation/1F0C/d/mw2garmin.app/Contents/Resources/ancien.txt=gone in the new version"
	mustFail("moved by macOS", "Applications")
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
	if !strings.Contains(rules, ":= $(NAME).app\n") || !strings.Contains(rules, "mw2garmin-macos-arm64.tar.gz -C macos mw2garmin mw2garmin-gui \"$(APP)\" ") {
		t.Errorf("the Makefile does not put %s in the macOS archive", appBundle)
	}
}

// What builds the application and its installer cannot read appName: each
// carries its own copy.
func TestTheApplicationHasOneName(t *testing.T) {
	for file, want := range map[string]string{
		"Makefile":             "\nNAME    := " + appName + "\n",
		"tools/installer.iss":  "\n#define Name \"" + appName + "\"\n",
		"tools/winres/main.go": "\nconst appName = \"" + appName + "\"\n",
	} {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.ReplaceAll(string(content), "\r\n", "\n"), want) {
			t.Errorf("%s does not call the application %q", file, appName)
		}
	}
	workflow, err := os.ReadFile(".github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workflow), `\Programs\`+appName+`.lnk"`) {
		t.Errorf("the workflow does not look for the shortcut of %q", appName)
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
