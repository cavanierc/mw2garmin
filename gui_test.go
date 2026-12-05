//go:build gui

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"mw2garmin/internal/fit"
	"mw2garmin/internal/garmin"
	"mw2garmin/internal/mywhoosh"
	"mw2garmin/internal/store"
	"mw2garmin/internal/syncer"
)

const secret = "s3cret-Pass!word"

var rideStart = time.Date(2026, 12, 5, 11, 4, 22, 0, time.UTC)

// rideFIT builds a minimal activity file: file_id and one session.
func rideFIT(start time.Time, elapsed time.Duration) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	def := func(local byte, global uint16, fields ...[3]byte) {
		b.Write([]byte{0x40 | local, 0, 0})
		binary.Write(&b, le, global)
		b.WriteByte(byte(len(fields)))
		for _, f := range fields {
			b.Write(f[:])
		}
	}
	def(0, 0, [3]byte{0, 1, 0x00}, [3]byte{1, 2, 0x84}, [3]byte{2, 2, 0x84})
	b.Write([]byte{0, 4})
	binary.Write(&b, le, [2]uint16{331, 3570})
	def(1, 18, [3]byte{2, 4, 0x86}, [3]byte{7, 4, 0x86})
	b.WriteByte(1)
	binary.Write(&b, le, [2]uint32{uint32(start.Unix() - 631065600), uint32(elapsed.Milliseconds())})

	out := make([]byte, 12, 12+b.Len()+2)
	out[0], out[1] = 12, 0x20
	le.PutUint32(out[4:], uint32(b.Len()))
	copy(out[8:], ".FIT")
	out = append(out, b.Bytes()...)
	table := [16]uint16{0x0000, 0xCC01, 0xD801, 0x1400, 0xF001, 0x3C00, 0x2800, 0xE401, 0xA001, 0x6C00, 0x7800, 0xB401, 0x5000, 0x9C01, 0x8801, 0x4400}
	var crc uint16
	for _, x := range out {
		tmp := table[crc&0xF]
		crc = (crc>>4)&0x0FFF ^ tmp ^ table[x&0xF]
		tmp = table[crc&0xF]
		crc = (crc>>4)&0x0FFF ^ tmp ^ table[(x>>4)&0xF]
	}
	return le.AppendUint16(out, crc)
}

type fakeSource struct {
	rides []mywhoosh.Ride
	files map[string][]byte
}

func (f *fakeSource) Rides(context.Context, time.Time) ([]mywhoosh.Ride, error) { return f.rides, nil }
func (f *fakeSource) Download(_ context.Context, r mywhoosh.Ride) ([]byte, error) {
	if data, ok := f.files[r.ID]; ok {
		return data, nil
	}
	return nil, errors.New("cette séance n'a pas de fichier téléchargeable")
}

type fakeTarget struct {
	mu      sync.Mutex
	acts    []garmin.Activity
	uploads int
	renames []string
	result  garmin.UploadResult
	err     error
}

func (f *fakeTarget) Activities(context.Context, time.Time, time.Time) ([]garmin.Activity, error) {
	return f.acts, nil
}
func (f *fakeTarget) Upload(context.Context, string, []byte, garmin.Mode) (garmin.UploadResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads++
	return f.result, f.err
}
func (f *fakeTarget) Rename(_ context.Context, _ int64, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renames = append(f.renames, name)
	return nil
}
func (f *fakeTarget) sent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uploads
}

type harness struct {
	t        *testing.T
	g        *gui
	st       *store.Store
	r        input.Router
	ops      op.Ops
	size     image.Point
	patience time.Duration
}

func newHarness(t *testing.T, prepare func(st *store.Store)) *harness {
	t.Setenv("MW2GARMIN_HOME", t.TempDir())
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(st)
	}
	h := &harness{t: t, st: st, size: image.Pt(1560, 1560), patience: 5 * time.Second}
	h.g = newGUI(func() {})
	if h.g.fatal != "" {
		t.Fatal(h.g.fatal)
	}
	t.Cleanup(h.g.shutdown)
	h.frame()
	return h
}

func (h *harness) frame() {
	h.ops.Reset()
	h.g.frame(layout.Context{
		Ops:         &h.ops,
		Metric:      unit.Metric{PxPerDp: 2, PxPerSp: 2},
		Constraints: layout.Exact(h.size),
		Now:         time.Now(),
		Source:      h.r.Source(),
	})
	h.r.Frame(&h.ops)
}

// do changes widgets the way a user would, then draws a frame so the window reacts.
func (h *harness) do(f func(g *gui)) {
	h.t.Helper()
	h.g.mu.Lock()
	f(h.g)
	h.g.mu.Unlock()
	h.frame()
}

// wait draws frames until the condition holds.
func (h *harness) wait(what string, cond func(g *gui) bool) {
	h.t.Helper()
	deadline := time.Now().Add(h.patience)
	for {
		h.frame()
		h.g.mu.Lock()
		ok := cond(h.g)
		h.g.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			h.g.mu.Lock()
			defer h.g.mu.Unlock()
			h.t.Fatalf("timeout: %s\njournal:\n%s", what, strings.Join(h.g.logLines, "\n"))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// shot saves what the window looks like when MW2GARMIN_GUI_SHOTS names a folder.
func (h *harness) shot(name string) {
	h.t.Helper()
	dir := os.Getenv("MW2GARMIN_GUI_SHOTS")
	if dir == "" {
		return
	}
	h.frame()
	w, err := headless.NewWindow(h.size.X, h.size.Y)
	if err != nil {
		h.t.Skipf("pas de rendu hors écran : %v", err)
	}
	defer w.Release()
	if err := w.Frame(&h.ops); err != nil {
		h.t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: h.size})
	if err := w.Screenshot(img); err != nil {
		h.t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func idle(g *gui) bool { return g.busy == "" && g.ask == nil && !g.mw.busy && !g.gc.busy }

// noSecretOnDisk fails if the password reached any file of the data folder.
func noSecretOnDisk(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("le mot de passe est écrit dans %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFirstRunSignIn(t *testing.T) {
	h := newHarness(t, nil)
	g := h.g
	if g.profile != nil || g.canRun() {
		t.Fatal("a fresh install must ask for the device profile and both sign-ins first")
	}
	h.shot("1-premier-lancement")

	// device profile, with the proposed values
	h.do(func(g *gui) { g.saveProfile.Click() })
	var id fit.Identity
	if found, err := h.st.ReadJSON(store.FileProfile, &id); err != nil || !found || id.Product != 4315 || *id.SoftwareVersion != 2952 {
		t.Fatalf("profile: %+v %v %v", id, found, err)
	}

	// MyWhoosh: first attempt needs the e-mailed device approval
	attempts := 0
	g.mwLogin = func(_ context.Context, email, password string) error {
		attempts++
		if email != "moi@example.org" || password != secret {
			return errors.New("identifiants inattendus")
		}
		if attempts == 1 {
			return mywhoosh.ErrDeviceTrust
		}
		return h.st.WriteJSON(store.FileMyWhoosh, mywhoosh.Tokens{AccessToken: "jeton"})
	}
	h.do(func(g *gui) {
		g.mw.email.SetText(" moi@example.org ")
		g.mw.pass.SetText(secret)
		g.mw.login.Click()
	})
	h.wait("device trust notice", func(g *gui) bool { return !g.mw.busy && strings.Contains(g.mw.note, "lien de vérification") })
	if g.mw.connected || g.mw.pass.Text() != secret {
		t.Fatal("after the device-trust answer the form must stay as typed")
	}
	h.shot("2-validation-appareil")
	h.do(func(g *gui) { g.mw.login.Click() })
	h.wait("MyWhoosh sign-in", func(g *gui) bool { return g.mw.connected })
	if g.mw.pass.Text() != "" {
		t.Fatal("the password field must be emptied once signed in")
	}

	// Garmin: password, then a verification code (one wrong try)
	g.gcLogin = func(_ context.Context, email, password string) (func(context.Context, string) error, string, error) {
		if password != secret {
			return nil, "", garmin.ErrBadCredentials
		}
		verify := func(_ context.Context, code string) error {
			if code != "123456" {
				return garmin.ErrBadCode
			}
			return h.st.WriteJSON(store.FileGarmin, garmin.Tokens{Access: "jeton", Refresh: "r", ClientID: "c"})
		}
		return verify, "email", nil
	}
	g.gcName = func(context.Context) (string, error) { return "Moi", nil }
	h.do(func(g *gui) {
		g.gc.email.SetText("moi@example.org")
		g.gc.pass.SetText("mauvais")
		g.gc.login.Click()
	})
	h.wait("bad password", func(g *gui) bool { return !g.gc.busy && g.gc.note == garmin.ErrBadCredentials.Error() })
	h.do(func(g *gui) {
		g.gc.pass.SetText(secret)
		g.gc.login.Click()
	})
	h.wait("code step", func(g *gui) bool { return g.verify != nil && !g.gc.busy })
	if g.gc.pass.Text() != "" {
		t.Fatal("the Garmin password must be dropped once Garmin accepted it")
	}
	h.shot("3-code-garmin")
	h.do(func(g *gui) {
		g.gc.code.SetText("000000")
		g.gc.login.Click()
	})
	h.wait("bad code", func(g *gui) bool { return !g.gc.busy && strings.Contains(g.gc.note, "Réessaie") })
	h.do(func(g *gui) {
		g.gc.code.SetText("123456")
		g.gc.login.Click()
	})
	h.wait("Garmin sign-in", func(g *gui) bool { return g.gc.connected && g.verify == nil })
	h.wait("ready", func(g *gui) bool {
		return g.canRun() && strings.Contains(strings.Join(g.logLines, "\n"), "Garmin Connect (Moi)")
	})

	var cfg config
	if _, err := h.st.ReadJSON(store.FileConfig, &cfg); err != nil || cfg.MyWhooshEmail != "moi@example.org" || cfg.GarminEmail != "moi@example.org" {
		t.Fatalf("config: %+v %v", cfg, err)
	}
	noSecretOnDisk(t, h.st.Dir)

	// signing out only forgets the local tokens
	h.do(func(g *gui) { g.gc.logout.Click() })
	if _, err := os.Stat(h.st.Path(store.FileGarmin)); !errors.Is(err, fs.ErrNotExist) || g.gc.connected {
		t.Fatal("sign-out must remove the cached Garmin tokens")
	}
}

func signedIn(st *store.Store) {
	v := uint16(2952)
	_ = st.WriteJSON(store.FileProfile, fit.Identity{Manufacturer: 1, Product: 4315, SoftwareVersion: &v})
	_ = st.WriteJSON(store.FileMyWhoosh, mywhoosh.Tokens{AccessToken: "jeton"})
	_ = st.WriteJSON(store.FileGarmin, garmin.Tokens{Access: "jeton", Refresh: "r", ClientID: "c"})
	_ = st.WriteJSON(store.FileConfig, config{UploadMode: "classic", MyWhooshEmail: "moi@example.org", GarminEmail: "moi@example.org"})
}

func TestSearchThenSend(t *testing.T) {
	h := newHarness(t, signedIn)
	g := h.g
	day := 24 * time.Hour
	src := &fakeSource{
		rides: []mywhoosh.Ride{
			{ID: "r1", Title: "MyWhoosh - Build the Rhythm", Start: rideStart, Duration: 29 * time.Minute, DistanceKm: 5.32, FileRef: "f1"},
			{ID: "r2", Title: "MyWhoosh - Sweet Spot", Start: rideStart.Add(-2 * day), Duration: 62 * time.Minute, DistanceKm: 31.4, FileRef: "f2"},
			{ID: "r3", Title: "MyWhoosh - Recovery Spin", Start: rideStart.Add(-4 * day), Duration: 45 * time.Minute, DistanceKm: 18, FileRef: "f3"},
			{ID: "r4", Title: "", Start: rideStart.Add(-5 * day), Duration: 12 * time.Minute, DistanceKm: 4},
		},
		files: map[string][]byte{
			"r1": rideFIT(rideStart, 29*time.Minute),
			"r2": rideFIT(rideStart.Add(-2*day), 62*time.Minute),
			"r3": rideFIT(rideStart.Add(-4*day), 45*time.Minute),
		},
	}
	dst := &fakeTarget{
		result: garmin.UploadResult{Status: garmin.Created, ActivityID: 4242},
		// r3 was also recorded by the watch
		acts: []garmin.Activity{{ID: 77, Name: "Vélo d'intérieur", Start: rideStart.Add(-4 * day), Duration: 45 * time.Minute}},
	}
	g.endpoints = func() (syncer.Source, syncer.Target, error) { return src, dst, nil }
	if !g.canRun() {
		t.Fatal("with both sessions and a profile the search must be available")
	}
	h.shot("4-connecte")

	state := func(id string) string {
		for _, r := range g.rows {
			if r.item.Ride.ID == id {
				return r.item.State
			}
		}
		return "absente"
	}
	rowOf := func(id string) *row {
		for _, r := range g.rows {
			if r.item.Ride.ID == id {
				return r
			}
		}
		t.Fatalf("no row for %s", id)
		return nil
	}

	h.do(func(g *gui) { g.fetch.Click() })
	h.wait("search", func(g *gui) bool { return g.listed && idle(g) })
	if len(g.rows) != 4 || state("r1") != syncer.StateReady || state("r2") != syncer.StateReady ||
		state("r3") != syncer.StatePresent || state("r4") != syncer.StateFailed {
		t.Fatalf("rows after search: r1=%s r2=%s r3=%s r4=%s", state("r1"), state("r2"), state("r3"), state("r4"))
	}
	if g.rows[0].item.Ride.ID != "r1" || g.rows[3].item.Ride.ID != "r4" {
		t.Fatal("rows must be listed newest first")
	}
	if dst.sent() != 0 {
		t.Fatal("a search must not upload anything")
	}
	if hist, _ := h.st.LoadHistory(); len(hist.Rides) != 0 {
		t.Fatalf("a search must not record anything: %+v", hist.Rides)
	}
	h.shot("5-seances")

	// "send all" asks first; declining sends nothing
	h.do(func(g *gui) { g.sendAll.Click() })
	h.wait("question", func(g *gui) bool { return g.ask != nil })
	if !strings.Contains(g.ask.text, "Envoyer 2 séances") {
		t.Fatalf("question: %q", g.ask.text)
	}
	h.shot("6-confirmation")
	h.do(func(g *gui) { g.no.Click() })
	h.wait("declined", idle)
	if dst.sent() != 0 {
		t.Fatal("declining must not upload")
	}

	// one ride from its own button
	h.do(func(g *gui) { rowOf("r1").act.Click() })
	h.wait("single upload", func(g *gui) bool { return idle(g) && state("r1") == syncer.StateUploaded })
	if dst.sent() != 1 || rowOf("r1").item.GarminID != 4242 || state("r2") != syncer.StateReady {
		t.Fatalf("after one upload: %d sent, r1=%+v r2=%s", dst.sent(), rowOf("r1").item, state("r2"))
	}
	if len(dst.renames) != 1 || dst.renames[0] != "MyWhoosh - Build the Rhythm" {
		t.Fatalf("renames: %q", dst.renames)
	}

	// the rest, after saying yes
	h.do(func(g *gui) { g.sendAll.Click() })
	h.wait("question", func(g *gui) bool { return g.ask != nil })
	if !strings.Contains(g.ask.text, "Envoyer 1 séance ") {
		t.Fatalf("question: %q", g.ask.text)
	}
	h.do(func(g *gui) { g.yes.Click() })
	h.wait("send all", func(g *gui) bool { return idle(g) && state("r2") == syncer.StateUploaded })
	if dst.sent() != 2 {
		t.Fatalf("%d uploads", dst.sent())
	}
	h.shot("7-envoyees")

	// a new search sends nothing again and shows what is done
	h.do(func(g *gui) { g.fetch.Click() })
	h.wait("second search", func(g *gui) bool { return g.listed && idle(g) })
	if dst.sent() != 2 || state("r1") != syncer.StateUploaded || state("r2") != syncer.StateUploaded || g.count(syncer.StateReady) != 0 {
		t.Fatalf("second search: %d sent, r1=%s r2=%s", dst.sent(), state("r1"), state("r2"))
	}
	if g.canRun() && g.count(syncer.StateReady) == 0 {
		h.do(func(g *gui) { g.sendAll.Click() }) // disabled: must be ignored
		h.wait("still idle", idle)
	}
	if dst.sent() != 2 {
		t.Fatal("nothing left to send, yet something was uploaded")
	}
}

func TestUnconfirmedUploadNeedsExplicitRetry(t *testing.T) {
	h := newHarness(t, signedIn)
	g := h.g
	src := &fakeSource{
		rides: []mywhoosh.Ride{{ID: "r1", Title: "Build the Rhythm", Start: rideStart, Duration: 29 * time.Minute, FileRef: "f1"}},
		files: map[string][]byte{"r1": rideFIT(rideStart, 29*time.Minute)},
	}
	dst := &fakeTarget{err: errors.New("connexion coupée")}
	g.endpoints = func() (syncer.Source, syncer.Target, error) { return src, dst, nil }
	// Skip the engine's waits for the activity to appear.
	hist := &store.History{Rides: map[string]*store.Entry{"r1": {Title: "Build the Rhythm", Start: rideStart, Status: store.StatusSending, UpdatedAt: time.Now()}}}
	if err := h.st.SaveHistory(hist); err != nil {
		t.Fatal(err)
	}

	h.do(func(g *gui) { g.fetch.Click() })
	h.wait("search", func(g *gui) bool { return g.listed && idle(g) })
	if len(g.rows) != 1 || g.rows[0].item.State != syncer.StateUnconfirmed || g.count(syncer.StateReady) != 0 {
		t.Fatalf("rows: %+v", g.rows[0].item)
	}
	h.shot("8-non-confirme")
	h.do(func(g *gui) { g.rows[0].act.Click() })
	if g.ask == nil || g.ask.yes != "Renvoyer" || dst.sent() != 0 {
		t.Fatal("a retry must be confirmed before anything is sent")
	}
	h.do(func(g *gui) { g.no.Click() })
	h.wait("declined", idle)
	if dst.sent() != 0 {
		t.Fatal("declined retry was sent")
	}
}

func TestExpiredSessionShowsTheForm(t *testing.T) {
	h := newHarness(t, signedIn)
	g := h.g
	g.endpoints = func() (syncer.Source, syncer.Target, error) { return nil, nil, mywhoosh.ErrAuth }
	h.do(func(g *gui) { g.fetch.Click() })
	h.wait("auth error", func(g *gui) bool { return idle(g) && !g.mw.connected })
	if g.canRun() || g.mw.note == "" {
		t.Fatal("an expired session must bring the sign-in form back")
	}
}

func TestGUILine(t *testing.T) {
	for in, want := range map[string]string{
		"+ 05/12 12:04 « X » : à envoyer":                                         "+ 05/12 12:04 « X » : à envoyer",
		"  Nom Garmin inchangé (HTTP 500). Pour réessayer : mw2garmin rename abc": "  Nom Garmin inchangé (HTTP 500).",
	} {
		if got := guiLine(in); got != want {
			t.Errorf("guiLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := guiLine("  Si elle n'apparaît pas dans Garmin Connect : mw2garmin sync --id abc --retry"); strings.Contains(got, "mw2garmin") {
		t.Errorf("CLI hint left in the window: %q", got)
	}
}

// TestLiveSearch runs the window's search against the real accounts of this
// machine. It only reads: MW2GARMIN_GUI_LIVE=1 go test -tags gui -run LiveSearch -v .
func TestLiveSearch(t *testing.T) {
	if os.Getenv("MW2GARMIN_GUI_LIVE") == "" {
		t.Skip("MW2GARMIN_GUI_LIVE non défini")
	}
	h := &harness{t: t, size: image.Pt(1560, 1560), patience: 90 * time.Second}
	h.g = newGUI(func() {})
	if h.g.fatal != "" {
		t.Fatal(h.g.fatal)
	}
	t.Cleanup(h.g.shutdown)
	h.frame()
	if !h.g.canRun() {
		t.Fatalf("sessions ou profil manquants : MyWhoosh=%v Garmin=%v profil=%v", h.g.mw.connected, h.g.gc.connected, h.g.profile != nil)
	}
	h.do(func(g *gui) { g.fetch.Click() })
	h.wait("live search", func(g *gui) bool { return idle(g) && (g.listed || len(g.logLines) > 2) })
	for _, r := range h.g.rows {
		state, _ := stateLabel(r.item.State)
		t.Logf("%s  %s  %s  [%s]", r.item.Start.Local().Format("02/01 15:04"), r.item.Ride.Name(), state, rideFacts(r.item))
	}
	if !h.g.listed {
		t.Fatalf("la recherche a échoué :\n%s", strings.Join(h.g.logLines, "\n"))
	}
	h.shot("live")
}
