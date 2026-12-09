// Package store keeps the tool's local state: session tokens, the stable
// MyWhoosh device ID, the device profile, the sync history and the FIT files.
// Passwords never reach it.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mw2garmin/internal/i18n"
	"mw2garmin/internal/uuid"
)

const (
	FileMyWhoosh = "mywhoosh.json"
	FileGarmin   = "garmin.json"
	FileProfile  = "profile.json"
	FileConfig   = "config.json"
	fileHistory  = "history.json"
	fileDeviceID = "device-id"
	fileLock     = "sync.lock"
	staleLock    = 10 * time.Minute
)

// ErrLocked means another sync seems to be running.
var ErrLocked = i18n.Error("une autre synchro est en cours")

type Store struct{ Dir string }

// Locate returns the data folder without creating it.
func Locate() (string, error) {
	if dir := os.Getenv("MW2GARMIN_HOME"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "mw2garmin"), nil
}

// Open returns the store in the user's config directory, creating it if needed.
func Open() (*Store, error) {
	dir, err := Locate()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{Dir: dir}, nil
}

func (s *Store) Path(name string) string { return filepath.Join(s.Dir, name) }

// Write replaces a file atomically, readable by the owner only.
func (s *Store) Write(name string, data []byte) error {
	path := s.Path(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Store) WriteJSON(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.Write(name, append(data, '\n'))
}

// ReadJSON loads a file into v. A missing file is reported by found=false.
func (s *Store) ReadJSON(name string, v any) (found bool, err error) {
	data, err := os.ReadFile(s.Path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, i18n.Errorf("%s illisible : %w", s.Path(name), err)
	}
	return true, nil
}

func (s *Store) Remove(name string) error {
	err := os.Remove(s.Path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// DeviceID returns this installation's MyWhoosh device ID. MyWhoosh ties its
// device-trust approval to it, so it is created once and then never changes.
func (s *Store) DeviceID() (string, error) {
	data, err := os.ReadFile(s.Path(fileDeviceID))
	if errors.Is(err, fs.ErrNotExist) {
		id := uuid.New()
		return id, s.Write(fileDeviceID, []byte(id+"\n"))
	}
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if !uuid.Valid(id) {
		return "", i18n.Errorf("identifiant d'appareil invalide dans %s", s.Path(fileDeviceID))
	}
	return id, nil
}

// Lock prevents two syncs from running at once.
func (s *Store) Lock() (unlock func(), err error) {
	path := s.Path(fileLock)
	for range 2 {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if st, serr := os.Stat(path); serr == nil && time.Since(st.ModTime()) < staleLock {
			break
		}
		os.Remove(path) // left behind by an interrupted run
	}
	return nil, i18n.Errorf("%w (verrou : %s)", ErrLocked, path)
}

// Sync states of a ride.
const (
	StatusSending  = "sending"  // upload started, outcome not confirmed
	StatusUploaded = "uploaded" // Garmin returned or showed the new activity
	StatusPresent  = "present"  // already on Garmin, nothing sent
	StatusRejected = "rejected" // Garmin refused the file, nothing was created
)

// Entry is what is known about one MyWhoosh ride.
type Entry struct {
	Title     string    `json:"title"`
	Start     time.Time `json:"start"`
	Status    string    `json:"status"`
	GarminID  int64     `json:"garmin_activity_id,omitempty"`
	Mode      string    `json:"upload_mode,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Done reports whether the ride needs no further upload.
func (e *Entry) Done() bool {
	return e != nil && (e.Status == StatusUploaded || e.Status == StatusPresent)
}

type History struct {
	Rides map[string]*Entry `json:"rides"`
}

func (s *Store) LoadHistory() (*History, error) {
	h := &History{}
	if _, err := s.ReadJSON(fileHistory, h); err != nil {
		return nil, err
	}
	if h.Rides == nil {
		h.Rides = map[string]*Entry{}
	}
	return h, nil
}

func (s *Store) SaveHistory(h *History) error { return s.WriteJSON(fileHistory, h) }
