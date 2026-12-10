package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"mw2garmin/internal/i18n"
)

const (
	downloadsURL = repoURL + "/releases/download" // then /vX.Y.Z/FILE
	sumsFile     = "SHA256SUMS.txt"
	maxDownload  = 64 << 20
	appBundle    = appName + ".app" // the macOS application, as published
)

var errNoPublishedFile = i18n.Error("aucun fichier n'est publié pour ce système")

// updater replaces the running program by a published version.
type updater struct {
	client       *http.Client
	downloads    string
	goos, goarch string
	gui          bool
	target       string                  // the program to replace; the running one when empty
	check        func(file string) error // accepts the downloaded program before it replaces anything
}

func newUpdater() updater {
	// No overall timeout: the download is bounded by its context instead.
	return updater{
		client:    &http.Client{Transport: httpClient().Transport},
		downloads: downloadsURL,
		goos:      runtime.GOOS, goarch: runtime.GOARCH, gui: hasGUI,
		check: starts,
	}
}

// updateCommand is "mw2garmin update".
func updateCommand(ctx context.Context, args []string) error {
	return update(ctx, args, newUpdater(), func(ctx context.Context) (string, error) {
		return latestVersion(ctx, httpClient(), releasesAPI)
	})
}

func update(ctx context.Context, args []string, u updater, published func(context.Context) (string, error)) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	yes := fs.Bool("yes", false, i18n.T("sans confirmation"))
	if err := fs.Parse(args); err != nil {
		return errQuiet
	}
	if fs.NArg() > 0 {
		return i18n.Errorf("argument inattendu « %s »", fs.Arg(0))
	}
	latest, err := published(ctx)
	if errors.Is(err, context.Canceled) {
		return errInterrupted
	}
	if err != nil {
		return err
	}
	if !newer(latest, version) {
		i18n.Printf("Rien à installer : cette version est la %s, la dernière publiée est la %s.\n", version, latest)
		return nil
	}
	if _, _, ok := u.file(); !ok {
		return i18n.Errorf("%w : la version %s est sur %s", errNoPublishedFile, latest, releasesURL)
	}
	if !*yes {
		answer, err := ask(ctx, i18n.F("Installer la version %s à la place de la %s ? [o/N]", latest, version), "")
		if errors.Is(err, errNoInput) {
			return i18n.Errorf("%w, ou ajoute --yes pour installer sans confirmation", err)
		}
		if err != nil {
			return err
		}
		if !saidYes(answer) {
			fmt.Println(i18n.T("Rien n'a été installé."))
			return nil
		}
	}
	i18n.Printf("Téléchargement de la version %s...\n", latest)
	path, err := u.run(ctx, latest)
	if errors.Is(err, context.Canceled) {
		return i18n.Error("mise à jour interrompue : rien n'a été installé")
	}
	if err != nil {
		return err
	}
	i18n.Printf("Version %s installée : %s\n", latest, path)
	return nil
}

// file names the published file made for this build and, when that file is an
// archive, the program to take from it.
func (u updater) file() (file, member string, ok bool) {
	name := "mw2garmin"
	if u.gui {
		name += "-gui"
	}
	switch u.goos + "/" + u.goarch {
	case "windows/amd64":
		return name + "-windows-amd64.exe", "", true
	case "darwin/arm64":
		return "mw2garmin-macos-arm64.tar.gz", name, true
	case "linux/amd64", "linux/arm64":
		if !u.gui {
			return "mw2garmin-linux-" + u.goarch + ".tar.gz", name, true
		}
	}
	return "", "", false
}

// run installs that version over the running program and returns its path.
func (u updater) run(ctx context.Context, ver string) (string, error) {
	path := u.target
	if path == "" {
		var err error
		if path, err = executablePath(); err != nil {
			return "", err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if bundle, ok := bundleOf(path); ok && u.goos == "darwin" && u.gui {
		return u.installBundle(ctx, ver, bundle)
	}
	program, err := u.fetch(ctx, ver)
	if err != nil {
		return "", err
	}
	return path, install(path, program, u.check)
}

// fetch downloads the program of that version.
func (u updater) fetch(ctx context.Context, ver string) ([]byte, error) {
	data, file, member, err := u.download(ctx, ver)
	if err != nil {
		return nil, err
	}
	if member != "" {
		return untar(data, member)
	}
	if len(data) == 0 {
		return nil, i18n.Errorf("le fichier publié %s est vide", file)
	}
	return data, nil
}

// download returns the file published for this build in that version. It is
// only returned when it matches the checksum published with the release.
func (u updater) download(ctx context.Context, ver string) (data []byte, file, member string, err error) {
	file, member, ok := u.file()
	if !ok {
		return nil, "", "", errNoPublishedFile
	}
	if _, ok := parseVersion(ver); !ok {
		return nil, "", "", i18n.Errorf("version publiée illisible : « %s »", ver)
	}
	base := u.downloads + "/v" + ver + "/"
	sums, err := u.get(ctx, base+sumsFile, 1<<20)
	if err != nil {
		return nil, "", "", err
	}
	want, ok := checksum(sums, file)
	if !ok {
		return nil, "", "", i18n.Errorf("%s est absent des empreintes publiées", file)
	}
	if data, err = u.get(ctx, base+file, maxDownload); err != nil {
		return nil, "", "", err
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != want {
		return nil, "", "", i18n.Errorf("l'empreinte de %s ne correspond pas à celle publiée : rien n'est installé", file)
	}
	return data, file, member, nil
}

// bundleOf returns the macOS application that a program is the executable of.
func bundleOf(program string) (bundle string, ok bool) {
	macos := filepath.Dir(program)
	contents := filepath.Dir(macos)
	bundle = filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || filepath.Ext(bundle) != ".app" {
		return "", false
	}
	return bundle, true
}

// installBundle replaces a macOS application by the published one, as a
// whole: its Info.plist and its signature go with the program. It returns the
// path of the new program.
func (u updater) installBundle(ctx context.Context, ver, bundle string) (string, error) {
	_, member, _ := u.file()
	misplaced := i18n.Error("mise à jour impossible depuis cet emplacement : glisse d'abord l'application dans le dossier Applications, puis relance-la")
	// not moved since its download: macOS runs it from a read-only copy
	if strings.Contains(filepath.ToSlash(bundle), "/AppTranslocation/") {
		return "", misplaced
	}
	// Next to the application: putting the new one in place is then a rename.
	parent := filepath.Dir(bundle)
	workFolder := func() (string, error) {
		work, err := os.MkdirTemp(parent, ".mw2garmin-*")
		if errors.Is(err, syscall.EROFS) { // still on the disk image
			return "", misplaced
		}
		if err != nil {
			return "", i18n.Errorf("impossible d'écrire dans %s : %w", parent, err)
		}
		return work, nil
	}
	// Tried before the download, kept only after it: an interrupted download leaves nothing.
	work, err := workFolder()
	if err != nil {
		return "", err
	}
	os.Remove(work)
	archive, _, _, err := u.download(ctx, ver)
	if err != nil {
		return "", err
	}
	if work, err = workFolder(); err != nil {
		return "", err
	}
	defer os.RemoveAll(work) // the application that was replaced goes with it
	published, err := untarApp(archive, work)
	if err != nil {
		return "", err
	}
	fresh := filepath.Join(work, published)
	program := filepath.Join("Contents", "MacOS", member)
	if info, err := os.Stat(filepath.Join(fresh, program)); err != nil || !info.Mode().IsRegular() {
		return "", i18n.Errorf("archive publiée illisible, ou sans %s", appBundle)
	}
	if u.check != nil {
		if err := u.check(filepath.Join(fresh, program)); err != nil {
			return "", err
		}
	}
	replaced := filepath.Join(work, "replaced.app")
	if err := os.Rename(bundle, replaced); err != nil {
		return "", err
	}
	if err := os.Rename(fresh, bundle); err != nil {
		return "", errors.Join(err, os.Rename(replaced, bundle))
	}
	return filepath.Join(bundle, program), nil
}

func (u updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "mw2garmin/"+version)
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, i18n.Errorf("GitHub injoignable : %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, i18n.Errorf("GitHub a répondu HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, i18n.Errorf("téléchargement interrompu : %w", err)
	}
	if int64(len(data)) > limit {
		return nil, i18n.Error("fichier publié trop volumineux")
	}
	return data, nil
}

// checksum finds a file in the output of "shasum -a 256".
func checksum(sums []byte, file string) (string, bool) {
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || strings.TrimPrefix(f[1], "*") != file {
			continue
		}
		if raw, err := hex.DecodeString(f[0]); err == nil && len(raw) == sha256.Size {
			return strings.ToLower(f[0]), true
		}
	}
	return "", false
}

func untar(archive []byte, member string) ([]byte, error) {
	unreadable := i18n.Errorf("archive publiée illisible, ou sans %s", member)
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, unreadable
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err != nil {
			return nil, unreadable
		}
		if h.Typeflag != tar.TypeReg || h.Name != member {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxDownload+1))
		if err != nil || len(data) == 0 || len(data) > maxDownload {
			return nil, unreadable
		}
		return data, nil
	}
}

// untarApp extracts the macOS application of an archive into dir and returns
// the name of its folder. Whatever *.app the archive holds is taken: an
// installed application must still find it if a later version is renamed.
// Only plain files and folders are accepted.
func untarApp(archive []byte, dir string) (string, error) {
	unreadable := i18n.Errorf("archive publiée illisible, ou sans %s", appBundle)
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return "", unreadable
	}
	var root string
	var files int
	var size int64
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", unreadable
		}
		// Clean first: a name whose first part is still X.app cannot leave it.
		name := slashpath.Clean(h.Name)
		top, _, _ := strings.Cut(name, "/")
		if len(top) <= len(".app") || !strings.HasSuffix(top, ".app") {
			continue
		}
		if root == "" {
			root = top
		}
		if top != root {
			return "", unreadable
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
		case tar.TypeReg:
			if size += h.Size; h.Size < 0 || size > maxDownload {
				return "", unreadable
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return "", err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return "", err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return "", unreadable
			}
			files++
		default:
			return "", unreadable
		}
	}
	if files == 0 {
		return "", unreadable
	}
	return root, nil
}

func executablePath() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

// install writes the new program next to the running one and, once check has
// accepted it, puts it in its place.
func install(path string, program []byte, check func(file string) error) error {
	dir := filepath.Dir(path)
	// Same extension as the program: Windows only runs a file that has one.
	tmp, err := os.CreateTemp(dir, ".mw2garmin-*"+filepath.Ext(path))
	if err != nil {
		return i18n.Errorf("impossible d'écrire dans %s : %w", dir, err)
	}
	defer os.Remove(tmp.Name()) // no effect once it has been renamed
	_, err = tmp.Write(program)
	if err == nil {
		err = tmp.Chmod(0o755)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && check != nil {
		err = check(tmp.Name())
	}
	if err != nil {
		return err
	}
	return replace(tmp.Name(), path, runtime.GOOS == "windows")
}

// replace moves the new file to path. Windows refuses to overwrite a program
// that runs but lets it be renamed: with aside, it is first moved to path.old.
func replace(newFile, path string, aside bool) error {
	if !aside {
		return os.Rename(newFile, path) // one step: the program is never missing
	}
	old := path + ".old"
	_ = os.Remove(old)
	if err := os.Rename(path, old); err != nil {
		return err
	}
	if err := os.Rename(newFile, path); err != nil {
		return errors.Join(err, os.Rename(old, path))
	}
	_ = os.Remove(old) // refused while the old program runs: removeOldProgram does it later
	return nil
}

// starts runs "FILE version": a download that cannot do that on this computer
// must not replace the program that works.
func starts(file string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, file, "version").Run(); err != nil {
		return i18n.Errorf("la version téléchargée ne démarre pas sur cet ordinateur, rien n'est installé : %w", err)
	}
	return nil
}

// removeOldProgram deletes what an update left behind on Windows, once the
// program that was replaced has exited.
func removeOldProgram() {
	if runtime.GOOS != "windows" {
		return
	}
	if path, err := executablePath(); err == nil {
		go removeLeftover(path + ".old")
	}
}

// removeLeftover retries for a while: the replaced program may still be exiting.
func removeLeftover(old string) bool {
	for range 20 {
		if err := os.Remove(old); err == nil || os.IsNotExist(err) {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// relaunch starts the program again, for the window to come back after an update.
func relaunch(path string) error {
	name, args := relaunchCommand(runtime.GOOS, path, os.Args[1:])
	return start(name, args)
}

// A macOS application is opened through the system, as a double click does.
func relaunchCommand(goos, path string, args []string) (string, []string) {
	bundle, ok := bundleOf(path)
	if goos != "darwin" || !ok {
		return path, args
	}
	open := []string{"-n", bundle}
	if len(args) > 0 {
		open = append(append(open, "--args"), args...)
	}
	return "/usr/bin/open", open
}

func start(path string, args []string) error {
	cmd := exec.Command(path, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
