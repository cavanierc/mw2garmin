// Package syncer copies MyWhoosh rides to Garmin Connect. A ride is sent at
// most once: never when Garmin already has an activity at that time, and
// never again after an upload whose outcome is unknown.
package syncer

import (
	"context"
	"fmt"
	"io"
	"sort"
	"time"

	"mw2garmin/internal/fit"
	"mw2garmin/internal/garmin"
	"mw2garmin/internal/i18n"
	"mw2garmin/internal/mywhoosh"
	"mw2garmin/internal/store"
)

type Source interface {
	Rides(ctx context.Context, since time.Time) ([]mywhoosh.Ride, error)
	Download(ctx context.Context, r mywhoosh.Ride) ([]byte, error)
}

type Target interface {
	Activities(ctx context.Context, from, to time.Time) ([]garmin.Activity, error)
	Upload(ctx context.Context, filename string, data []byte, mode garmin.Mode) (garmin.UploadResult, error)
	Rename(ctx context.Context, id int64, name string) error
}

// minOverlap is how much shared time makes a Garmin activity "the same session".
const minOverlap = time.Minute

// After an upload Garmin has not confirmed, look for the activity after these waits.
var lookupWaits = []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}

type Syncer struct {
	Source   Source
	Target   Target
	Store    *store.Store
	Identity fit.Identity
	Mode     garmin.Mode
	Out      io.Writer
	Confirm  func(count int) bool // asked before the first upload; nil means go ahead
	Report   func(Item)           // told each ride's state as it is decided; may be nil
	Sleep    func(time.Duration)
	Now      func() time.Time
}

type Options struct {
	Since  time.Time
	RideID string // only this ride
	DryRun bool   // read and prepare, but send nothing and record nothing
	Retry  bool   // allow sending again after an unconfirmed upload (Garmin is still checked first)
}

type Summary struct {
	Uploaded, Present, AlreadyDone, Unconfirmed, Failed, Planned int
}

// Ride states given to Syncer.Report.
const (
	StateReady       = "ready"       // checked and prepared, not sent
	StateUploaded    = "uploaded"    // sent by this tool, now or in an earlier run
	StatePresent     = "present"     // already on Garmin, nothing sent
	StateUnconfirmed = "unconfirmed" // an upload was started and Garmin does not show it
	StateFailed      = "failed"
)

type Item struct {
	Ride     mywhoosh.Ride
	Start    time.Time // read from the file when possible, else MyWhoosh's
	State    string
	GarminID int64
	Detail   string
}

type job struct {
	ride       mywhoosh.Ride
	start, end time.Time
	patched    []byte
}

// say writes one line of the report; format is a French message.
func (s *Syncer) say(format string, args ...any) { fmt.Fprintln(s.Out, i18n.F(format, args...)) }

func (s *Syncer) report(r mywhoosh.Ride, start time.Time, state string, garminID int64, detail string) {
	if s.Report == nil {
		return
	}
	if start.IsZero() {
		start = r.Start
	}
	s.Report(Item{Ride: r, Start: start, State: state, GarminID: garminID, Detail: detail})
}

func label(r mywhoosh.Ride, start time.Time) string {
	if start.IsZero() {
		start = r.Start
	}
	return i18n.F("%s « %s »", start.Local().Format(i18n.T("02/01 15:04")), r.Name())
}

// overlapping returns the Garmin activity that shares the ride's time slot.
func overlapping(acts []garmin.Activity, start, end time.Time) *garmin.Activity {
	for i, a := range acts {
		aEnd := a.Start.Add(a.Duration)
		if a.Duration <= 0 { // no duration: compare the start alone
			if !a.Start.Before(start.Add(-2*time.Minute)) && !a.Start.After(end) {
				return &acts[i]
			}
			continue
		}
		from, to := start, end
		if a.Start.After(from) {
			from = a.Start
		}
		if aEnd.Before(to) {
			to = aEnd
		}
		if to.Sub(from) >= minOverlap {
			return &acts[i]
		}
	}
	return nil
}

func (s *Syncer) find(ctx context.Context, start, end time.Time) (*garmin.Activity, error) {
	acts, err := s.Target.Activities(ctx, start.Local().AddDate(0, 0, -1), end.Local().AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	return overlapping(acts, start, end), nil
}

// Run syncs the rides selected by opts.
func (s *Syncer) Run(ctx context.Context, opts Options) (Summary, error) {
	var sum Summary
	hist, err := s.Store.LoadHistory()
	if err != nil {
		return sum, err
	}
	rides, err := s.Source.Rides(ctx, opts.Since)
	if err != nil {
		return sum, err
	}
	sort.SliceStable(rides, func(i, j int) bool { return rides[i].Start.Before(rides[j].Start) })
	if opts.RideID != "" {
		var only []mywhoosh.Ride
		for _, r := range rides {
			if r.ID == opts.RideID {
				only = append(only, r)
			}
		}
		if rides = only; len(rides) == 0 {
			return sum, i18n.Errorf("séance %s introuvable sur MyWhoosh dans la période demandée", opts.RideID)
		}
	}
	if len(rides) == 0 {
		s.say("Aucune séance MyWhoosh sur la période.")
		return sum, nil
	}

	record := func(r mywhoosh.Ride, start time.Time, status string, garminID int64, detail string) error {
		hist.Rides[r.ID] = &store.Entry{
			Title: r.Title, Start: start, Status: status, GarminID: garminID,
			Mode: string(s.Mode), Detail: detail, UpdatedAt: s.Now().UTC(),
		}
		return s.Store.SaveHistory(hist)
	}

	// Phase 1: read-only. Decide what would be sent.
	var jobs []job
	for _, r := range rides {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		entry := hist.Rides[r.ID]
		if entry.Done() {
			sum.AlreadyDone++
			s.say("= %s : déjà traitée%s", label(r, entry.Start), garminRef(entry.GarminID))
			state := StatePresent
			if entry.Status == store.StatusUploaded {
				state = StateUploaded
			}
			s.report(r, entry.Start, state, entry.GarminID, "")
			continue
		}
		raw, err := s.Source.Download(ctx, r)
		if err != nil {
			sum.Failed++
			s.say("! %s : %v", label(r, time.Time{}), err)
			s.report(r, time.Time{}, StateFailed, 0, err.Error())
			continue
		}
		info, err := fit.Inspect(raw)
		if err == nil && info.FileType != fit.FileTypeActivity {
			err = i18n.Errorf("%w : ce n'est pas un fichier d'activité", fit.ErrInvalid)
		}
		if err == nil && (info.Start.IsZero() || info.Elapsed <= 0) {
			err = i18n.Errorf("heure ou durée absente du fichier : impossible de vérifier qu'elle n'est pas déjà sur Garmin")
		}
		if err != nil {
			sum.Failed++
			s.say("! %s : %v", label(r, time.Time{}), err)
			s.report(r, time.Time{}, StateFailed, 0, err.Error())
			continue
		}
		start, end := info.Start, info.Start.Add(info.Elapsed)
		name := label(r, start)
		if err := s.Store.Write("fit/"+fileName(r, "original"), raw); err != nil {
			return sum, err
		}

		// Without this check nothing is sent: a failure here stops the run.
		existing, err := s.find(ctx, start, end)
		if err != nil {
			return sum, i18n.Errorf("vérification sur Garmin impossible, rien n'est envoyé : %w", err)
		}
		if existing != nil {
			sum.Present++
			s.say("= %s : déjà sur Garmin (%s « %s », activité %d)", name,
				existing.Start.Local().Format(i18n.T("02/01 15:04")), existing.Name, existing.ID)
			s.report(r, start, StatePresent, existing.ID, "")
			if !opts.DryRun {
				if err := record(r, start, store.StatusPresent, existing.ID, ""); err != nil {
					return sum, err
				}
			}
			continue
		}
		if entry != nil && entry.Status == store.StatusSending && !opts.Retry {
			sum.Unconfirmed++
			s.say("? %s : envoi du %s resté sans confirmation, et toujours absente de Garmin. Pas de nouvel envoi automatique.",
				name, entry.UpdatedAt.Local().Format(i18n.T("02/01 15:04")))
			s.say("  Si elle n'apparaît pas dans Garmin Connect : mw2garmin sync --id %s --retry", r.ID)
			s.report(r, start, StateUnconfirmed, 0, "")
			continue
		}
		patched, changes, err := fit.Patch(raw, s.Identity)
		if err != nil {
			sum.Failed++
			s.say("! %s : %v", name, err)
			s.report(r, start, StateFailed, 0, err.Error())
			continue
		}
		if err := s.Store.Write("fit/"+fileName(r, "garmin"), patched); err != nil {
			return sum, err
		}
		s.say("+ %s : %s, %d point(s), à envoyer", name, info.Elapsed.Round(time.Second), info.Records)
		for _, c := range changes {
			s.say("    %s : %s → %s", c.Field, show(c.Old), show(c.New))
		}
		jobs = append(jobs, job{ride: r, start: start, end: end, patched: patched})
		s.report(r, start, StateReady, 0, "")
	}

	// Phase 2: uploads.
	if len(jobs) == 0 {
		return sum, nil
	}
	if opts.DryRun {
		sum.Planned = len(jobs)
		s.say("Simulation : %d séance(s) seraient envoyées, rien n'a été transmis.", len(jobs))
		return sum, nil
	}
	if s.Confirm != nil && !s.Confirm(len(jobs)) {
		sum.Planned = len(jobs)
		s.say("Aucun envoi.")
		return sum, nil
	}
	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		name := label(j.ride, j.start)
		// Written before the upload: if the run dies mid-flight, the next one knows.
		if err := record(j.ride, j.start, store.StatusSending, 0, ""); err != nil {
			return sum, i18n.Errorf("journal non enregistré, envoi annulé : %w", err)
		}
		res, err := s.Target.Upload(ctx, fileName(j.ride, "garmin"), j.patched, s.Mode)
		detail := res.Message
		if err != nil {
			detail = err.Error()
			res.Status = garmin.Pending // outcome unknown: look for it, never resend
		}
		switch res.Status {
		case garmin.Created:
			sum.Uploaded++
			s.say("✓ %s : envoyée (activité Garmin %d)", name, res.ActivityID)
			err = record(j.ride, j.start, store.StatusUploaded, res.ActivityID, "")
			s.report(j.ride, j.start, StateUploaded, res.ActivityID, "")
			s.rename(ctx, j.ride, res.ActivityID)
		case garmin.Duplicate:
			sum.Present++
			s.say("= %s : Garmin l'avait déjà%s", name, garminRef(res.ActivityID))
			err = record(j.ride, j.start, store.StatusPresent, res.ActivityID, detail)
			s.report(j.ride, j.start, StatePresent, res.ActivityID, "")
		case garmin.Rejected:
			sum.Failed++
			s.say("! %s : refusée par Garmin (%s). Rien n'a été créé.", name, detail)
			err = record(j.ride, j.start, store.StatusRejected, 0, detail)
			s.report(j.ride, j.start, StateFailed, 0, i18n.T("refusée par Garmin")+because(detail))
		default:
			found := s.lookup(ctx, j)
			if found == nil {
				sum.Unconfirmed++
				s.say("? %s : envoi non confirmé%s. Elle ne sera pas renvoyée automatiquement.", name, because(detail))
				s.say("  Vérifie dans Garmin Connect, puis au besoin : mw2garmin sync --id %s --retry", j.ride.ID)
				err = record(j.ride, j.start, store.StatusSending, 0, detail)
				s.report(j.ride, j.start, StateUnconfirmed, 0, detail)
				break
			}
			sum.Uploaded++
			s.say("✓ %s : envoyée (activité Garmin %d)", name, found.ID)
			err = record(j.ride, j.start, store.StatusUploaded, found.ID, "")
			s.report(j.ride, j.start, StateUploaded, found.ID, "")
			s.rename(ctx, j.ride, found.ID)
		}
		if err != nil {
			return sum, err
		}
	}
	return sum, nil
}

// rename gives the activity this run just created its MyWhoosh title. Activities
// that were already on Garmin are never renamed. A failure here is not a sync failure.
func (s *Syncer) rename(ctx context.Context, r mywhoosh.Ride, id int64) {
	if r.Title == "" || id <= 0 {
		return
	}
	if err := s.Target.Rename(ctx, id, r.Title); err != nil {
		s.say("  Nom Garmin inchangé (%v). Pour réessayer : mw2garmin rename %s", err, r.ID)
	}
}

// lookup waits for an accepted upload to show up in the activity list.
func (s *Syncer) lookup(ctx context.Context, j job) *garmin.Activity {
	for _, wait := range lookupWaits {
		s.Sleep(wait)
		if ctx.Err() != nil {
			return nil
		}
		if a, err := s.find(ctx, j.start, j.end); err == nil && a != nil {
			return a
		}
	}
	return nil
}

func fileName(r mywhoosh.Ride, kind string) string {
	id := make([]rune, 0, len(r.ID))
	for _, c := range r.ID {
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_' {
			id = append(id, c)
		}
	}
	return fmt.Sprintf("mywhoosh-%s-%s.fit", string(id), kind)
}

func garminRef(id int64) string {
	if id <= 0 {
		return ""
	}
	return i18n.F(" (activité Garmin %d)", id)
}

func because(detail string) string {
	if detail == "" {
		return ""
	}
	return " (" + detail + ")"
}

func show(v string) string {
	if v == "" {
		return i18n.T("(vide)")
	}
	return v
}
