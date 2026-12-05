package store

import (
	"errors"
	"os"
	"runtime"
	"testing"
)

func open(t *testing.T) *Store {
	t.Setenv("MW2GARMIN_HOME", t.TempDir())
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeviceIDIsCreatedOnceAndPrivate(t *testing.T) {
	s := open(t)
	first, err := s.DeviceID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.DeviceID()
	if err != nil || first != second {
		t.Fatalf("device ID changed: %q then %q (%v)", first, second, err)
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"", fileDeviceID} {
			st, err := os.Stat(s.Path(name))
			if err != nil || st.Mode().Perm()&0o077 != 0 {
				t.Fatalf("%q readable by others: %v %v", name, st.Mode(), err)
			}
		}
	}
	// a damaged file is reported, not silently replaced by a new identity
	if err := s.Write(fileDeviceID, []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeviceID(); err == nil {
		t.Fatal("invalid device ID accepted")
	}
}

func TestHistoryRoundTripAndLock(t *testing.T) {
	s := open(t)
	h, err := s.LoadHistory()
	if err != nil || len(h.Rides) != 0 {
		t.Fatalf("empty history: %+v %v", h, err)
	}
	h.Rides["r1"] = &Entry{Title: "Ride", Status: StatusUploaded, GarminID: 42}
	if err := s.SaveHistory(h); err != nil {
		t.Fatal(err)
	}
	again, err := s.LoadHistory()
	if err != nil || !again.Rides["r1"].Done() || again.Rides["r1"].GarminID != 42 {
		t.Fatalf("reloaded: %+v %v", again.Rides["r1"], err)
	}
	if err := s.Write(fileHistory, []byte("{broken")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadHistory(); err == nil {
		t.Fatal("a corrupt history must stop the sync, not look empty")
	}

	unlock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock(); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	unlock()
	if unlock, err = s.Lock(); err != nil {
		t.Fatal(err)
	}
	unlock()
}
