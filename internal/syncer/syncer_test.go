package syncer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"mw2garmin/internal/fit"
	"mw2garmin/internal/garmin"
	"mw2garmin/internal/mywhoosh"
	"mw2garmin/internal/store"
)

var rideStart = time.Date(2026, 12, 5, 10, 4, 22, 0, time.UTC)

// rideFIT builds a minimal activity: file_id, creator device_info, session.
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
	def(1, 23, [3]byte{0, 1, 0x02}, [3]byte{2, 2, 0x84}, [3]byte{4, 2, 0x84}, [3]byte{5, 2, 0x84})
	b.Write([]byte{1, 0})
	binary.Write(&b, le, [3]uint16{331, 3570, 100})
	def(2, 18, [3]byte{2, 4, 0x86}, [3]byte{7, 4, 0x86})
	b.WriteByte(2)
	binary.Write(&b, le, [2]uint32{uint32(start.Unix() - 631065600), uint32(elapsed.Milliseconds())})

	out := make([]byte, 12, 12+b.Len()+2)
	out[0], out[1] = 12, 0x20
	le.PutUint32(out[4:], uint32(b.Len()))
	copy(out[8:], ".FIT")
	out = append(out, b.Bytes()...)
	return le.AppendUint16(out, crcOf(out))
}

func crcOf(data []byte) uint16 {
	table := [16]uint16{0x0000, 0xCC01, 0xD801, 0x1400, 0xF001, 0x3C00, 0x2800, 0xE401, 0xA001, 0x6C00, 0x7800, 0xB401, 0x5000, 0x9C01, 0x8801, 0x4400}
	var crc uint16
	for _, x := range data {
		tmp := table[crc&0xF]
		crc = (crc>>4)&0x0FFF ^ tmp ^ table[x&0xF]
		tmp = table[crc&0xF]
		crc = (crc>>4)&0x0FFF ^ tmp ^ table[(x>>4)&0xF]
	}
	return crc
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
	return nil, errors.New("pas de fichier")
}

type fakeTarget struct {
	acts      []garmin.Activity
	listErr   error
	uploads   [][]byte
	result    garmin.UploadResult
	err       error
	appearOn  int // the upload shows up in the list from this Activities call on (0 = never)
	lists     int
	renames   []string
	renameErr error
}

func (f *fakeTarget) Rename(_ context.Context, id int64, name string) error {
	f.renames = append(f.renames, fmt.Sprintf("%d=%s", id, name))
	return f.renameErr
}

func (f *fakeTarget) Activities(context.Context, time.Time, time.Time) ([]garmin.Activity, error) {
	f.lists++
	if f.listErr != nil {
		return nil, f.listErr
	}
	acts := f.acts
	if f.appearOn > 0 && f.lists >= f.appearOn && len(f.uploads) > 0 {
		acts = append(acts, garmin.Activity{ID: 9001, Name: "Cyclisme virtuel", Start: rideStart, Duration: 29 * time.Minute})
	}
	return acts, nil
}

func (f *fakeTarget) Upload(_ context.Context, _ string, data []byte, _ garmin.Mode) (garmin.UploadResult, error) {
	f.uploads = append(f.uploads, data)
	return f.result, f.err
}

type env struct {
	src *fakeSource
	dst *fakeTarget
	s   *Syncer
	out *bytes.Buffer
}

func setup(t *testing.T) *env {
	t.Setenv("MW2GARMIN_HOME", t.TempDir())
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		src: &fakeSource{
			rides: []mywhoosh.Ride{{ID: "r1", Title: "Build the Rhythm", Start: rideStart, FileRef: "f1"}},
			files: map[string][]byte{"r1": rideFIT(rideStart, 29*time.Minute+5*time.Second)},
		},
		dst: &fakeTarget{result: garmin.UploadResult{Status: garmin.Created, ActivityID: 4242}},
		out: &bytes.Buffer{},
	}
	e.s = &Syncer{
		Source: e.src, Target: e.dst, Store: st, Mode: garmin.ModeClassic, Out: e.out,
		Identity: fit.Identity{Manufacturer: 1, Product: 4315},
		Sleep:    func(time.Duration) {},
		Now:      time.Now,
	}
	return e
}

func (e *env) run(t *testing.T, opts Options) Summary {
	t.Helper()
	sum, err := e.s.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, e.out)
	}
	return sum
}

func (e *env) status(t *testing.T) *store.Entry {
	t.Helper()
	h, err := e.s.Store.LoadHistory()
	if err != nil {
		t.Fatal(err)
	}
	return h.Rides["r1"]
}

func TestUploadsOnceWithGarminIdentity(t *testing.T) {
	e := setup(t)
	if sum := e.run(t, Options{}); sum.Uploaded != 1 || len(e.dst.uploads) != 1 {
		t.Fatalf("first run: %+v, %d uploads\n%s", sum, len(e.dst.uploads), e.out)
	}
	info, err := fit.Inspect(e.dst.uploads[0])
	if err != nil || info.FileID.Manufacturer != 1 || info.FileID.Product != 4315 || info.Creator.Product != 4315 {
		t.Fatalf("uploaded file identity: %+v %v", info, err)
	}
	if !info.Start.Equal(rideStart) || info.Elapsed != 29*time.Minute+5*time.Second {
		t.Fatal("ride data changed")
	}
	if en := e.status(t); en.Status != store.StatusUploaded || en.GarminID != 4242 {
		t.Fatalf("history: %+v", en)
	}
	if len(e.dst.renames) != 1 || e.dst.renames[0] != "4242=Build the Rhythm" {
		t.Fatalf("renames: %q", e.dst.renames)
	}
	// second run: the history alone is enough, Garmin is not even asked
	lists := e.dst.lists
	if sum := e.run(t, Options{}); sum.AlreadyDone != 1 || len(e.dst.uploads) != 1 || e.dst.lists != lists {
		t.Fatalf("second run: %+v, %d uploads", sum, len(e.dst.uploads))
	}
}

func TestNeverSendsWhatGarminAlreadyHas(t *testing.T) {
	e := setup(t)
	// e.g. the same session recorded by the watch, starting two minutes later
	e.dst.acts = []garmin.Activity{{ID: 77, Name: "Vélo d'intérieur", Start: rideStart.Add(2 * time.Minute), Duration: 25 * time.Minute}}
	if sum := e.run(t, Options{Retry: true}); sum.Present != 1 || len(e.dst.uploads) != 0 {
		t.Fatalf("%+v, %d uploads", sum, len(e.dst.uploads))
	}
	if en := e.status(t); en.Status != store.StatusPresent || en.GarminID != 77 {
		t.Fatalf("history: %+v", en)
	}
	if len(e.dst.renames) != 0 {
		t.Fatalf("an activity the tool did not create was renamed: %q", e.dst.renames)
	}
}

func TestNeighbouringActivitiesDoNotBlock(t *testing.T) {
	e := setup(t)
	e.dst.acts = []garmin.Activity{
		{ID: 1, Start: rideStart.Add(-40 * time.Minute), Duration: 40*time.Minute + 30*time.Second}, // ends 30 s into the ride
		{ID: 2, Start: rideStart.Add(30 * time.Minute), Duration: time.Hour},
	}
	if sum := e.run(t, Options{}); sum.Uploaded != 1 {
		t.Fatalf("%+v\n%s", sum, e.out)
	}
}

func TestNothingIsSentWhenGarminCannotBeChecked(t *testing.T) {
	e := setup(t)
	e.dst.listErr = errors.New("HTTP 500")
	if _, err := e.s.Run(context.Background(), Options{}); err == nil || len(e.dst.uploads) != 0 {
		t.Fatalf("err=%v uploads=%d", err, len(e.dst.uploads))
	}
	if e.status(t) != nil {
		t.Fatal("history written although nothing happened")
	}
}

func TestDryRunAndDeclinedConfirmationSendNothing(t *testing.T) {
	e := setup(t)
	if sum := e.run(t, Options{DryRun: true}); sum.Planned != 1 || len(e.dst.uploads) != 0 || e.status(t) != nil {
		t.Fatalf("dry run: %+v", sum)
	}
	asked := 0
	e.s.Confirm = func(n int) bool { asked += n; return false }
	if sum := e.run(t, Options{}); asked != 1 || sum.Planned != 1 || len(e.dst.uploads) != 0 || e.status(t) != nil {
		t.Fatalf("declined: %+v asked=%d", sum, asked)
	}
}

func TestUnknownOutcomeIsNeverResentAutomatically(t *testing.T) {
	e := setup(t)
	e.dst.result, e.dst.err = garmin.UploadResult{}, errors.New("connexion coupée")
	if sum := e.run(t, Options{}); sum.Unconfirmed != 1 || len(e.dst.uploads) != 1 {
		t.Fatalf("first run: %+v", sum)
	}
	if en := e.status(t); en.Status != store.StatusSending {
		t.Fatalf("history: %+v", en)
	}
	// later runs do not resend...
	for range 2 {
		if sum := e.run(t, Options{}); sum.Unconfirmed != 1 || len(e.dst.uploads) != 1 {
			t.Fatalf("rerun: %+v, %d uploads", sum, len(e.dst.uploads))
		}
	}
	if !strings.Contains(e.out.String(), "--id r1 --retry") {
		t.Fatal("no hint about --retry")
	}
	// ...unless asked to, and then only because Garmin still does not have it
	e.dst.result, e.dst.err = garmin.UploadResult{Status: garmin.Created, ActivityID: 5}, nil
	if sum := e.run(t, Options{Retry: true}); sum.Uploaded != 1 || len(e.dst.uploads) != 2 {
		t.Fatalf("retry: %+v", sum)
	}
}

func TestUnknownOutcomeIsResolvedWhenTheActivityAppears(t *testing.T) {
	e := setup(t)
	e.dst.result = garmin.UploadResult{Status: garmin.Pending}
	e.dst.appearOn = 3 // pre-check, first lookup: absent; second lookup: there
	if sum := e.run(t, Options{}); sum.Uploaded != 1 || len(e.dst.uploads) != 1 {
		t.Fatalf("%+v\n%s", sum, e.out)
	}
	if en := e.status(t); en.Status != store.StatusUploaded || en.GarminID != 9001 {
		t.Fatalf("history: %+v", en)
	}
	if len(e.dst.renames) != 1 || e.dst.renames[0] != "9001=Build the Rhythm" {
		t.Fatalf("renames: %q", e.dst.renames)
	}

	// an upload that died mid-flight but did reach Garmin is recognised on the next run
	e = setup(t)
	e.dst.result, e.dst.err = garmin.UploadResult{}, errors.New("connexion coupée")
	e.run(t, Options{})
	e.dst.appearOn = 1
	if sum := e.run(t, Options{}); sum.Present != 1 || len(e.dst.uploads) != 1 {
		t.Fatalf("next run: %+v", sum)
	}
}

func TestRejectedFileCanBeSentAgain(t *testing.T) {
	e := setup(t)
	e.dst.result = garmin.UploadResult{Status: garmin.Rejected, Message: "Invalid file."}
	if sum := e.run(t, Options{}); sum.Failed != 1 || e.status(t).Status != store.StatusRejected {
		t.Fatalf("%+v", sum)
	}
	e.dst.result = garmin.UploadResult{Status: garmin.Duplicate, ActivityID: 31}
	if sum := e.run(t, Options{}); sum.Present != 1 || len(e.dst.uploads) != 2 || e.status(t).GarminID != 31 {
		t.Fatalf("%+v", sum)
	}
	if len(e.dst.renames) != 0 {
		t.Fatalf("renamed an activity Garmin already had: %q", e.dst.renames)
	}
}

func TestRenameFailureDoesNotFailTheSync(t *testing.T) {
	e := setup(t)
	e.dst.renameErr = errors.New("HTTP 500")
	if sum := e.run(t, Options{}); sum.Uploaded != 1 || sum.Failed != 0 || e.status(t).Status != store.StatusUploaded {
		t.Fatalf("%+v", sum)
	}
	if !strings.Contains(e.out.String(), "mw2garmin rename r1") {
		t.Fatalf("no hint about the rename command:\n%s", e.out)
	}

	// an untitled ride keeps the name Garmin gave it
	e = setup(t)
	e.src.rides[0].Title = ""
	if sum := e.run(t, Options{}); sum.Uploaded != 1 || len(e.dst.renames) != 0 {
		t.Fatalf("%+v, renames %q", sum, e.dst.renames)
	}
}

func TestUnreadableFileIsSkipped(t *testing.T) {
	e := setup(t)
	e.src.files["r1"] = []byte("not a fit file at all")
	if sum := e.run(t, Options{}); sum.Failed != 1 || len(e.dst.uploads) != 0 || e.dst.lists != 0 {
		t.Fatalf("%+v", sum)
	}
}

func TestReportsEachRideState(t *testing.T) {
	e := setup(t)
	var got []string
	e.s.Report = func(it Item) {
		got = append(got, fmt.Sprintf("%s/%s/%d/%s", it.Ride.ID, it.State, it.GarminID, it.Start.UTC().Format("15:04")))
	}
	check := func(step string, want ...string) {
		t.Helper()
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("%s: reported %q, want %q", step, got, want)
		}
		got = nil
	}
	e.run(t, Options{DryRun: true})
	check("dry run", "r1/ready/0/10:04")
	e.run(t, Options{})
	check("upload", "r1/ready/0/10:04", "r1/uploaded/4242/10:04")
	e.run(t, Options{})
	check("later run", "r1/uploaded/4242/10:04")
}

func TestReportsFailuresAndPresence(t *testing.T) {
	e := setup(t)
	var got []string
	e.s.Report = func(it Item) { got = append(got, it.Ride.ID+"/"+it.State) }
	e.src.rides = append(e.src.rides, mywhoosh.Ride{ID: "r2", Title: "Sans fichier", Start: rideStart.Add(24 * time.Hour)})
	e.dst.acts = []garmin.Activity{{ID: 77, Name: "Vélo", Start: rideStart, Duration: 29 * time.Minute}}
	if sum := e.run(t, Options{}); sum.Present != 1 || sum.Failed != 1 || len(e.dst.uploads) != 0 {
		t.Fatalf("%+v\n%s", sum, e.out)
	}
	if strings.Join(got, " ") != "r1/present r2/failed" {
		t.Fatalf("reported %q", got)
	}
}
