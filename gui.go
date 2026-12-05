//go:build gui

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	gioapp "gioui.org/app"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"mw2garmin/internal/fit"
	"mw2garmin/internal/garmin"
	"mw2garmin/internal/jwt"
	"mw2garmin/internal/mywhoosh"
	"mw2garmin/internal/store"
	"mw2garmin/internal/syncer"
)

const (
	hasGUI      = true
	defaultDays = 7
	maxLogLines = 400
)

type (
	C = layout.Context
	D = layout.Dimensions
)

func rgb(c uint32) color.NRGBA {
	return color.NRGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: 0xff}
}

var (
	colBg      = rgb(0xffffff)
	colText    = rgb(0x1f2328)
	colMuted   = rgb(0x59636e)
	colBorder  = rgb(0xd1d9e0)
	colField   = rgb(0xf6f8fa)
	colPrimary = rgb(0x1f6feb)
	colOK      = rgb(0x1a7f37)
	colWarn    = rgb(0x9a6700)
	colErr     = rgb(0xcf222e)
	colAsk     = rgb(0xfff8c5)
	colOff     = rgb(0x8c959f)
)

// account is one of the two sign-in cards.
type account struct {
	title                 string
	email, pass, code     widget.Editor
	login, logout, cancel widget.Clickable
	connected             bool
	who                   string
	busy                  bool
	note                  string
	noteColor             color.NRGBA
}

func (a *account) say(c color.NRGBA, msg string) { a.note, a.noteColor = msg, c }

type row struct {
	item syncer.Item
	act  widget.Clickable
}

// question is the confirmation bar. reply answers the sync engine, then runs
// a follow-up started from the window.
type question struct {
	text, yes string
	reply     chan bool
	then      func()
}

type gui struct {
	th   *material.Theme
	a    *app
	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup

	// Replaced by fakes in tests.
	mwLogin   func(ctx context.Context, email, password string) error
	gcLogin   func(ctx context.Context, email, password string) (verify func(context.Context, string) error, method string, err error)
	gcName    func(ctx context.Context) (string, error)
	endpoints func() (syncer.Source, syncer.Target, error)

	mu         sync.Mutex // guards everything below; held during a whole frame
	invalidate func()
	fatal      string

	mw, gc    account
	verify    func(context.Context, string) error // set while Garmin waits for its code
	codeTries int

	profile       *fit.Identity
	editProfile   bool
	product       widget.Editor
	software      widget.Editor
	saveProfile   widget.Clickable
	changeProfile widget.Clickable
	profileNote   string

	days    widget.Editor
	fetch   widget.Clickable
	sendAll widget.Clickable
	since   time.Time
	span    int
	rows    []*row
	list    widget.List
	listed  bool
	busy    string

	ask     *question
	yes, no widget.Clickable

	logLines []string
	logEd    widget.Editor
}

func passwordEditor() widget.Editor {
	return widget.Editor{SingleLine: true, Submit: true, Mask: '•'}
}

func newGUI(invalidate func()) *gui {
	g := &gui{invalidate: invalidate}
	g.ctx, g.stop = context.WithCancel(context.Background())
	g.th = material.NewTheme()
	// Embedded fonts only: same look everywhere, no font scan at startup.
	g.th.Shaper = text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	g.th.Palette = material.Palette{Bg: colBg, Fg: colText, ContrastBg: colPrimary, ContrastFg: colBg}
	g.th.TextSize = 14

	line := widget.Editor{SingleLine: true, Submit: true}
	g.mw = account{title: "MyWhoosh", email: line, pass: passwordEditor()}
	g.gc = account{title: "Garmin Connect", email: line, pass: passwordEditor(), code: line}
	g.product = widget.Editor{SingleLine: true, Filter: "0123456789", MaxLen: 5}
	g.software = widget.Editor{SingleLine: true, Filter: "0123456789.,", MaxLen: 6}
	g.days = widget.Editor{SingleLine: true, Submit: true, Filter: "0123456789", MaxLen: 3}
	g.days.SetText(strconv.Itoa(defaultDays))
	g.list.Axis = layout.Vertical
	g.logEd = widget.Editor{ReadOnly: true}
	g.mwLogin, g.gcLogin, g.gcName, g.endpoints = g.realMWLogin, g.realGCLogin, g.realGCName, g.realEndpoints

	st, err := store.Open()
	if err != nil {
		g.fatal = err.Error()
		return g
	}
	g.a = &app{ctx: g.ctx, store: st}
	if _, err := st.ReadJSON(store.FileConfig, &g.a.cfg); err != nil {
		g.fatal = err.Error()
		return g
	}
	var id fit.Identity
	if found, err := st.ReadJSON(store.FileProfile, &id); err != nil {
		g.fatal = err.Error()
		return g
	} else if found {
		g.profile = &id
	}
	g.mw.email.SetText(g.a.cfg.MyWhooshEmail)
	g.gc.email.SetText(g.a.cfg.GarminEmail)
	g.resetProfileForm()
	g.refreshSessions()
	g.logf("mw2garmin %s. Données locales : %s", version, st.Dir)
	return g
}

// ---- background work ----

func (g *gui) work(f func(ctx context.Context)) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		f(g.ctx)
	}()
}

// update changes the state from a background goroutine and asks for a redraw.
func (g *gui) update(f func()) {
	g.mu.Lock()
	f()
	redraw := g.invalidate
	g.mu.Unlock()
	redraw()
}

// shutdown stops the background work and gives it a moment to release the sync lock.
func (g *gui) shutdown() {
	g.stop()
	g.mu.Lock()
	g.invalidate = func() {}
	g.mu.Unlock()
	done := make(chan struct{})
	go func() {
		g.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func (g *gui) logf(format string, args ...any) {
	// The embedded font has no check mark.
	line := strings.ReplaceAll(fmt.Sprintf(format, args...), "✓", "OK")
	g.logLines = append(g.logLines, time.Now().Format("15:04:05")+"  "+line)
	if n := len(g.logLines); n > maxLogLines {
		g.logLines = g.logLines[n-maxLogLines:]
	}
	g.logEd.SetText(strings.Join(g.logLines, "\n"))
	end := g.logEd.Len()
	g.logEd.SetCaret(end, end) // keeps the last line in view
}

// guiLine adapts the engine's hints, which name CLI commands, to the window.
func guiLine(s string) string {
	if !strings.Contains(s, "mw2garmin ") {
		return s
	}
	if i := strings.Index(s, " Pour réessayer"); i >= 0 {
		return s[:i]
	}
	return "  Vérifie dans Garmin Connect ; si elle n'y est pas, le bouton « Renvoyer » de la séance la renverra."
}

type logWriter struct{ g *gui }

func (w logWriter) Write(p []byte) (int, error) {
	lines := strings.Split(strings.TrimRight(string(p), "\n"), "\n")
	w.g.update(func() {
		for _, l := range lines {
			w.g.logf("%s", guiLine(l))
		}
	})
	return len(p), nil
}

// ---- accounts ----

func (g *gui) realMWLogin(ctx context.Context, email, password string) error {
	c, err := g.a.myWhoosh()
	if err != nil {
		return err
	}
	return c.Login(ctx, email, password)
}

func (g *gui) realGCLogin(ctx context.Context, email, password string) (func(context.Context, string) error, string, error) {
	c, err := g.a.garmin()
	if err != nil {
		return nil, "", err
	}
	session, err := c.Begin(ctx)
	if err != nil {
		return nil, "", err
	}
	needCode, err := session.Submit(ctx, email, password)
	if err != nil || !needCode {
		return nil, "", err
	}
	return session.Verify, session.MFAMethod, nil
}

func (g *gui) realGCName(ctx context.Context) (string, error) {
	c, err := g.a.garmin()
	if err != nil {
		return "", err
	}
	return c.DisplayName(ctx)
}

func (g *gui) realEndpoints() (syncer.Source, syncer.Target, error) {
	mw, err := g.a.myWhoosh()
	if err != nil {
		return nil, nil, err
	}
	gc, err := g.a.garmin()
	if err != nil {
		return nil, nil, err
	}
	if mw.Tokens.AccessToken == "" {
		return nil, nil, mywhoosh.ErrAuth
	}
	if gc.Tokens.Access == "" {
		return nil, nil, garmin.ErrAuth
	}
	return mw, gc, nil
}

// refreshSessions reads the cached tokens; it does not talk to the servers.
func (g *gui) refreshSessions() {
	g.mw.connected, g.mw.who = false, ""
	if c, err := g.a.myWhoosh(); err != nil {
		g.mw.say(colErr, err.Error())
	} else if c.Tokens.AccessToken != "" {
		last := c.Tokens.RefreshToken
		if last == "" {
			last = c.Tokens.AccessToken
		}
		exp, known := jwt.Expiry(last)
		switch {
		case known && !exp.After(time.Now()):
			g.mw.say(colWarn, "Session expirée : reconnecte-toi.")
		case known:
			g.mw.connected = true
			g.mw.who = g.a.cfg.MyWhooshEmail + "\nSession valable jusqu'au " + exp.Local().Format("02/01/2006")
		default:
			g.mw.connected, g.mw.who = true, g.a.cfg.MyWhooshEmail
		}
	}
	g.gc.connected, g.gc.who = false, ""
	if c, err := g.a.garmin(); err != nil {
		g.gc.say(colErr, err.Error())
	} else if c.Tokens.Access != "" {
		g.gc.connected = true
		g.gc.who = g.a.cfg.GarminEmail + "\nSession renouvelée automatiquement"
	}
}

func credentials(a *account) (email, password string, ok bool) {
	email, password = strings.TrimSpace(a.email.Text()), a.pass.Text()
	if email == "" || password == "" {
		a.say(colErr, "Saisis ton e-mail et ton mot de passe "+a.title+".")
		return "", "", false
	}
	return email, password, true
}

func (g *gui) loginMyWhoosh() {
	email, password, ok := credentials(&g.mw)
	if !ok {
		return
	}
	g.mw.busy = true
	g.mw.say(colMuted, "Connexion à MyWhoosh…")
	g.work(func(ctx context.Context) {
		err := g.mwLogin(ctx, email, password)
		g.update(func() {
			g.mw.busy = false
			switch {
			case err == nil:
				g.mw.pass = passwordEditor() // the password is dropped, only tokens are kept
				g.mw.say(colMuted, "")
				g.a.cfg.MyWhooshEmail = email
				if err := g.a.saveConfig(); err != nil {
					g.logf("Erreur : %v", err)
				}
				g.refreshSessions()
				g.logf("Connecté à MyWhoosh. Seuls les jetons de session sont enregistrés, pas le mot de passe.")
			case errors.Is(err, mywhoosh.ErrDeviceTrust):
				g.mw.say(colWarn, "MyWhoosh veut valider cet ordinateur. Ouvre l'e-mail qu'il vient d'envoyer à cette adresse, clique sur le lien de vérification, puis appuie de nouveau sur « Se connecter ».")
			case errors.Is(err, context.Canceled):
			default:
				g.mw.say(colErr, err.Error())
			}
		})
	})
}

func garminMessage(err error) string {
	if errors.Is(err, garmin.ErrBlocked) {
		return err.Error() + ". Garmin filtre parfois les connexions qui ne viennent pas de sa propre appli, et l'outil ne cherche pas à contourner ce filtre : réessaie plus tard (au moins une heure après un HTTP 429)."
	}
	return err.Error()
}

func (g *gui) loginGarmin() {
	email, password, ok := credentials(&g.gc)
	if !ok {
		return
	}
	g.gc.busy = true
	g.gc.say(colMuted, "Connexion à Garmin…")
	g.work(func(ctx context.Context) {
		verify, method, err := g.gcLogin(ctx, email, password)
		g.update(func() {
			g.gc.busy = false
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					g.gc.say(colErr, garminMessage(err))
				}
				return
			}
			g.gc.pass = passwordEditor()
			g.a.cfg.GarminEmail = email
			if verify == nil {
				g.garminConnected()
				return
			}
			g.verify, g.codeTries = verify, 0
			g.gc.say(colMuted, "Garmin a envoyé un code de vérification ("+method+").")
		})
	})
}

func (g *gui) submitCode() {
	code := strings.TrimSpace(g.gc.code.Text())
	if code == "" {
		g.gc.say(colErr, "Saisis le code reçu.")
		return
	}
	verify := g.verify
	g.gc.busy = true
	g.work(func(ctx context.Context) {
		err := verify(ctx, code)
		g.update(func() {
			g.gc.busy = false
			g.gc.code.SetText("")
			switch {
			case err == nil:
				g.verify = nil
				g.garminConnected()
			case errors.Is(err, garmin.ErrBadCode) && g.codeTries < 2:
				g.codeTries++
				g.gc.say(colErr, err.Error()+". Réessaie.")
			case errors.Is(err, context.Canceled):
			default:
				g.verify = nil
				g.gc.say(colErr, garminMessage(err))
			}
		})
	})
}

func (g *gui) garminConnected() {
	g.gc.say(colMuted, "")
	if err := g.a.saveConfig(); err != nil {
		g.logf("Erreur : %v", err)
	}
	g.refreshSessions()
	g.work(func(ctx context.Context) {
		name, err := g.gcName(ctx)
		g.update(func() {
			if err != nil {
				g.logf("Jetons Garmin obtenus, mais la session ne répond pas : %v", err)
				return
			}
			g.logf("Connecté à Garmin Connect (%s). Seuls les jetons de session sont enregistrés, pas le mot de passe.", name)
		})
	})
}

// signOut forgets the local tokens, like « mw2garmin logout ».
func (g *gui) signOut(a *account, file string) {
	if err := g.a.store.Remove(file); err != nil {
		a.say(colErr, err.Error())
		return
	}
	a.say(colMuted, "")
	g.refreshSessions()
	g.logf("Session %s fermée : jetons supprimés de cet ordinateur.", a.title)
}

// ---- device profile ----

func (g *gui) resetProfileForm() {
	product, software := "4315", "29.52" // proposed on a first run: Forerunner 965
	if g.profile != nil {
		product, software = strconv.Itoa(int(g.profile.Product)), ""
		if v := g.profile.SoftwareVersion; v != nil {
			software = fmt.Sprintf("%d.%02d", *v/100, *v%100)
		}
	}
	g.product.SetText(product)
	g.software.SetText(software)
	g.profileNote = ""
}

func (g *gui) storeProfile() {
	product, _ := strconv.ParseUint(strings.TrimSpace(g.product.Text()), 10, 64)
	var software float64
	if s := strings.Replace(strings.TrimSpace(g.software.Text()), ",", ".", 1); s != "" {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v <= 0 || v >= 655 {
			g.profileNote = "Version de logiciel invalide (exemple : 29.52)."
			return
		}
		software = v
	}
	id, err := garminIdentity(product, software)
	if err != nil {
		g.profileNote = "Numéro de produit invalide (exemple : 4315 pour une Forerunner 965)."
		return
	}
	if err := g.a.store.WriteJSON(store.FileProfile, id); err != nil {
		g.profileNote = err.Error()
		return
	}
	g.profile, g.editProfile, g.profileNote = &id, false, ""
	g.logf("Montre imitée enregistrée : %s", describe(id))
}

func (g *gui) mode() garmin.Mode {
	if m, ok := garmin.ParseMode(g.a.cfg.UploadMode); ok {
		return m
	}
	return garmin.ModeClassic
}

// ---- rides ----

func (g *gui) canRun() bool {
	return g.busy == "" && g.ask == nil && g.mw.connected && g.gc.connected && g.profile != nil && !g.editProfile
}

func (g *gui) count(state string) int {
	n := 0
	for _, r := range g.rows {
		if r.item.State == state {
			n++
		}
	}
	return n
}

func (g *gui) setRow(it syncer.Item) {
	for _, r := range g.rows {
		if r.item.Ride.ID == it.Ride.ID {
			r.item = it
			return
		}
	}
	g.rows = append(g.rows, &row{item: it})
	sort.SliceStable(g.rows, func(i, j int) bool { return g.rows[i].item.Start.After(g.rows[j].item.Start) })
}

func (g *gui) fail(err error) {
	switch {
	case errors.Is(err, context.Canceled):
	case errors.Is(err, mywhoosh.ErrAuth):
		g.mw.connected = false
		g.mw.say(colErr, "Session absente ou expirée : reconnecte-toi.")
		g.logf("Session MyWhoosh absente ou expirée : reconnecte-toi dans le cadre MyWhoosh.")
	case errors.Is(err, garmin.ErrAuth):
		g.gc.connected = false
		g.gc.say(colErr, "Session absente ou expirée : reconnecte-toi.")
		g.logf("Session Garmin absente ou expirée : reconnecte-toi dans le cadre Garmin Connect.")
	case errors.Is(err, store.ErrLocked):
		g.logf("Une autre synchro est en cours. Si la précédente a été interrompue, réessaie dans dix minutes.")
	default:
		g.logf("Erreur : %v", err)
	}
}

// run starts the sync engine in the background. confirm, when set, is asked
// by the engine once it knows how many rides it is about to upload.
func (g *gui) run(what string, opts syncer.Options, confirm func(ctx context.Context, count int) bool) {
	src, dst, err := g.endpoints()
	if err != nil {
		g.fail(err)
		return
	}
	id, mode := *g.profile, g.mode()
	g.busy = what
	g.work(func(ctx context.Context) {
		sum, err := g.sync(ctx, src, dst, id, mode, opts, confirm)
		g.update(func() {
			g.busy = ""
			if err != nil {
				g.fail(err)
				return
			}
			if opts.DryRun {
				g.listed = true
				return
			}
			g.logf("Bilan : %d envoyée(s), %d déjà sur Garmin, %d déjà traitée(s), %d sans confirmation, %d en échec.",
				sum.Uploaded, sum.Present, sum.AlreadyDone, sum.Unconfirmed, sum.Failed)
		})
	})
}

func (g *gui) sync(ctx context.Context, src syncer.Source, dst syncer.Target, id fit.Identity, mode garmin.Mode,
	opts syncer.Options, confirm func(context.Context, int) bool) (syncer.Summary, error) {
	unlock, err := g.a.store.Lock()
	if err != nil {
		return syncer.Summary{}, err
	}
	defer unlock()
	s := &syncer.Syncer{
		Source: src, Target: dst, Store: g.a.store, Identity: id, Mode: mode,
		Out: logWriter{g}, Now: time.Now,
		Sleep: func(d time.Duration) {
			select {
			case <-time.After(d):
			case <-ctx.Done():
			}
		},
		Report: func(it syncer.Item) { g.update(func() { g.setRow(it) }) },
	}
	if confirm != nil {
		s.Confirm = func(count int) bool { return confirm(ctx, count) }
	}
	return s.Run(ctx, opts)
}

// search lists the rides and checks each one against Garmin, without sending anything.
func (g *gui) search() {
	days, err := strconv.Atoi(g.days.Text())
	if err != nil || days < 1 {
		days = defaultDays
	}
	days = min(days, 365)
	g.days.SetText(strconv.Itoa(days))
	g.span, g.since = days, time.Now().AddDate(0, 0, -days)
	g.rows, g.listed = nil, false
	g.logf("Recherche des séances MyWhoosh des %d derniers jours…", days)
	g.run("Recherche en cours…", syncer.Options{Since: g.since, DryRun: true}, nil)
}

func (g *gui) sendOne(it syncer.Item, retry bool) {
	g.logf("Envoi de « %s »…", it.Ride.Name())
	g.run("Envoi en cours…", syncer.Options{Since: g.since, RideID: it.Ride.ID, Retry: retry}, nil)
}

func (g *gui) sendEverything() {
	mode := g.mode()
	g.run("Vérification avant envoi…", syncer.Options{Since: g.since}, func(ctx context.Context, count int) bool {
		what := "Envoyer 1 séance"
		if count > 1 {
			what = fmt.Sprintf("Envoyer %d séances", count)
		}
		q := &question{text: what + " vers Garmin Connect (mode " + string(mode) + ") ?", yes: "Envoyer", reply: make(chan bool, 1)}
		g.update(func() { g.ask = q })
		select {
		case ok := <-q.reply:
			if ok {
				g.update(func() { g.busy = "Envoi en cours…" })
			}
			return ok
		case <-ctx.Done():
			return false
		}
	})
}

func (g *gui) askRetry(it syncer.Item) {
	g.ask = &question{
		text: "Garmin n'a pas confirmé le dernier envoi de « " + it.Ride.Name() + " » : elle y est peut-être déjà. Vérifie dans Garmin Connect avant de la renvoyer.",
		yes:  "Renvoyer",
		then: func() { g.sendOne(it, true) },
	}
}

func (g *gui) answer(ok bool) {
	q := g.ask
	g.ask = nil
	if q.reply != nil {
		q.reply <- ok
	}
	if ok && q.then != nil {
		q.then()
	}
}

// ---- events ----

func submitted(gtx C, eds ...*widget.Editor) bool {
	hit := false
	for _, ed := range eds {
		for {
			ev, ok := ed.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				hit = true
			}
		}
	}
	return hit
}

func (g *gui) handle(gtx C) {
	idle := g.busy == "" && g.ask == nil

	enter := submitted(gtx, &g.mw.email, &g.mw.pass)
	if (g.mw.login.Clicked(gtx) || enter) && !g.mw.connected && !g.mw.busy {
		g.loginMyWhoosh()
	}
	if g.mw.logout.Clicked(gtx) && g.mw.connected && idle {
		g.signOut(&g.mw, store.FileMyWhoosh)
	}

	enter = submitted(gtx, &g.gc.email, &g.gc.pass, &g.gc.code)
	if (g.gc.login.Clicked(gtx) || enter) && !g.gc.connected && !g.gc.busy {
		if g.verify != nil {
			g.submitCode()
		} else {
			g.loginGarmin()
		}
	}
	if g.gc.cancel.Clicked(gtx) && g.verify != nil && !g.gc.busy {
		g.verify = nil
		g.gc.code.SetText("")
		g.gc.say(colMuted, "")
	}
	if g.gc.logout.Clicked(gtx) && g.gc.connected && idle {
		g.signOut(&g.gc, store.FileGarmin)
	}

	if g.changeProfile.Clicked(gtx) && g.profile != nil && idle {
		g.editProfile = !g.editProfile
		g.resetProfileForm()
	}
	if g.saveProfile.Clicked(gtx) && (g.profile == nil || g.editProfile) && idle {
		g.storeProfile()
	}

	enter = submitted(gtx, &g.days)
	if (g.fetch.Clicked(gtx) || enter) && g.canRun() {
		g.search()
	}
	if g.sendAll.Clicked(gtx) && g.canRun() && g.count(syncer.StateReady) > 0 {
		g.sendEverything()
	}
	for _, r := range append([]*row(nil), g.rows...) {
		if !r.act.Clicked(gtx) || !g.canRun() {
			continue
		}
		switch r.item.State {
		case syncer.StateReady:
			g.sendOne(r.item, false)
		case syncer.StateUnconfirmed:
			g.askRetry(r.item)
		}
	}

	yes, no := g.yes.Clicked(gtx), g.no.Clicked(gtx)
	if g.ask != nil && (yes || no) {
		g.answer(yes)
	}
}

// ---- drawing ----

func gap(h unit.Dp) layout.FlexChild  { return layout.Rigid(layout.Spacer{Height: h}.Layout) }
func hgap(w unit.Dp) layout.FlexChild { return layout.Rigid(layout.Spacer{Width: w}.Layout) }

func fill(c color.NRGBA, radius unit.Dp) layout.Widget {
	return func(gtx C) D {
		rr := clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, gtx.Dp(radius))
		paint.FillShape(gtx.Ops, c, rr.Op(gtx.Ops))
		return D{Size: gtx.Constraints.Min}
	}
}

func wide(w unit.Dp, child layout.Widget) layout.Widget {
	return func(gtx C) D {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(w))
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return child(gtx)
	}
}

func card(gtx C, child layout.Widget) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return widget.Border{Color: colBorder, CornerRadius: 8, Width: 1}.Layout(gtx, func(gtx C) D {
		return layout.UniformInset(12).Layout(gtx, child)
	})
}

func (g *gui) text(size unit.Sp, c color.NRGBA, s string) material.LabelStyle {
	l := material.Label(g.th, size, s)
	l.Color = c
	return l
}

func (g *gui) bold(size unit.Sp, c color.NRGBA, s string) material.LabelStyle {
	l := g.text(size, c, s)
	l.Font.Weight = font.Bold
	return l
}

func (g *gui) field(gtx C, ed *widget.Editor, hint string) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	border := colBorder
	if gtx.Focused(ed) {
		border = colPrimary
	}
	return layout.Background{}.Layout(gtx, fill(colField, 6), func(gtx C) D {
		return widget.Border{Color: border, CornerRadius: 6, Width: 1}.Layout(gtx, func(gtx C) D {
			return layout.Inset{Top: 8, Bottom: 8, Left: 10, Right: 10}.Layout(gtx, func(gtx C) D {
				e := material.Editor(g.th, ed, hint)
				e.HintColor = colMuted
				return e.Layout(gtx)
			})
		})
	})
}

func (g *gui) button(gtx C, b *widget.Clickable, label string, enabled, primary bool) D {
	if !enabled {
		gtx = gtx.Disabled()
	}
	s := material.Button(g.th, b, label)
	s.CornerRadius = 6
	s.Inset = layout.Inset{Top: 8, Bottom: 8, Left: 14, Right: 14}
	if primary {
		return s.Layout(gtx)
	}
	s.Background, s.Color = colField, colText
	if !enabled {
		s.Color = colOff
	}
	return widget.Border{Color: colBorder, CornerRadius: 6, Width: 1}.Layout(gtx, s.Layout)
}

func (g *gui) frame(gtx C) D {
	g.mu.Lock()
	defer g.mu.Unlock()
	paint.Fill(gtx.Ops, colBg)
	if g.fatal != "" {
		return layout.UniformInset(24).Layout(gtx, g.text(15, colErr, "Impossible de démarrer : "+g.fatal).Layout)
	}
	g.handle(gtx)
	return layout.UniformInset(16).Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(g.header),
			gap(12),
			layout.Rigid(g.accounts),
			gap(10),
			layout.Rigid(g.device),
			gap(12),
			layout.Rigid(g.toolbar),
			layout.Rigid(g.confirmBar),
			gap(8),
			layout.Flexed(1, g.rides),
			gap(10),
			layout.Rigid(g.journal),
		)
	})
}

func (g *gui) header(gtx C) D {
	return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
		layout.Rigid(g.bold(22, colText, "MyWhoosh → Garmin Connect").Layout),
		layout.Flexed(1, layout.Spacer{}.Layout),
		layout.Rigid(g.text(12, colMuted, "mw2garmin "+version).Layout),
	)
}

func (g *gui) accounts(gtx C) D {
	return layout.Flex{}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D { return g.accountCard(gtx, &g.mw, false) }),
		hgap(12),
		layout.Flexed(1, func(gtx C) D { return g.accountCard(gtx, &g.gc, g.verify != nil) }),
	)
}

func (g *gui) accountCard(gtx C, a *account, wantCode bool) D {
	return card(gtx, func(gtx C) D {
		rows := []layout.FlexChild{layout.Rigid(g.bold(15, colText, a.title).Layout), gap(8)}
		add := func(w layout.Widget) { rows = append(rows, layout.Rigid(w)) }
		switch {
		case a.connected:
			add(g.bold(14, colOK, "Connecté").Layout)
			if a.who != "" {
				add(g.text(12, colMuted, a.who).Layout)
			}
			rows = append(rows, gap(8))
			add(func(gtx C) D {
				return g.button(gtx, &a.logout, "Se déconnecter", g.busy == "" && g.ask == nil, false)
			})
		case wantCode:
			add(func(gtx C) D { return g.field(gtx, &a.code, "Code de vérification") })
			rows = append(rows, gap(8))
			add(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D { return g.button(gtx, &a.login, "Valider le code", !a.busy, true) }),
					hgap(8),
					layout.Rigid(func(gtx C) D { return g.button(gtx, &a.cancel, "Annuler", !a.busy, false) }),
				)
			})
		default:
			add(func(gtx C) D { return g.field(gtx, &a.email, "E-mail") })
			rows = append(rows, gap(6))
			add(func(gtx C) D { return g.field(gtx, &a.pass, "Mot de passe (jamais enregistré)") })
			rows = append(rows, gap(8))
			add(func(gtx C) D { return g.button(gtx, &a.login, "Se connecter", !a.busy, true) })
		}
		if a.note != "" {
			rows = append(rows, gap(8))
			add(g.text(12, a.noteColor, a.note).Layout)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

func (g *gui) device(gtx C) D {
	idle := g.busy == "" && g.ask == nil
	if g.profile != nil && !g.editProfile {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, g.text(13, colMuted, "Montre imitée : "+describe(*g.profile)+" · mode d'envoi "+string(g.mode())).Layout),
			hgap(8),
			layout.Rigid(func(gtx C) D { return g.button(gtx, &g.changeProfile, "Modifier", idle, false) }),
		)
	}
	return card(gtx, func(gtx C) D {
		rows := []layout.FlexChild{
			layout.Rigid(g.bold(15, colText, "Montre Garmin à imiter").Layout),
			gap(4),
			layout.Rigid(g.text(12, colMuted, "Garmin ne calcule l'effet d'entraînement et la charge que pour ses propres appareils. Indique le numéro de produit de ta montre (4315 pour une Forerunner 965) et la version de son logiciel. Le numéro de série n'est pas utilisé.").Layout),
			gap(8),
			layout.Rigid(func(gtx C) D {
				labelled := func(caption string, ed *widget.Editor) layout.Widget {
					return wide(150, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(g.text(12, colMuted, caption).Layout),
							gap(2),
							layout.Rigid(func(gtx C) D { return g.field(gtx, ed, "") }),
						)
					})
				}
				cells := []layout.FlexChild{
					layout.Rigid(labelled("Numéro de produit", &g.product)),
					hgap(8),
					layout.Rigid(labelled("Version du logiciel", &g.software)),
					hgap(8),
					layout.Rigid(func(gtx C) D { return g.button(gtx, &g.saveProfile, "Enregistrer", idle, true) }),
				}
				if g.profile != nil {
					cells = append(cells, hgap(8),
						layout.Rigid(func(gtx C) D { return g.button(gtx, &g.changeProfile, "Annuler", idle, false) }))
				}
				return layout.Flex{Alignment: layout.End}.Layout(gtx, cells...)
			}),
		}
		if g.profileNote != "" {
			rows = append(rows, gap(8), layout.Rigid(g.text(12, colErr, g.profileNote).Layout))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

func (g *gui) toolbar(gtx C) D {
	ready := g.count(syncer.StateReady)
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(g.text(14, colText, "Séances des").Layout),
		hgap(6),
		layout.Rigid(wide(52, func(gtx C) D { return g.field(gtx, &g.days, "7") })),
		hgap(6),
		layout.Rigid(g.text(14, colText, "derniers jours").Layout),
		hgap(12),
		layout.Rigid(func(gtx C) D { return g.button(gtx, &g.fetch, "Chercher les séances", g.canRun(), true) }),
		hgap(12),
		layout.Flexed(1, func(gtx C) D {
			l := g.text(13, colMuted, g.busy)
			l.MaxLines = 1
			return l.Layout(gtx)
		}),
		hgap(8),
		layout.Rigid(func(gtx C) D {
			return g.button(gtx, &g.sendAll, fmt.Sprintf("Tout envoyer (%d)", ready), g.canRun() && ready > 0, false)
		}),
	)
}

func (g *gui) confirmBar(gtx C) D {
	if g.ask == nil {
		return D{}
	}
	return layout.Inset{Top: 8}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Background{}.Layout(gtx, fill(colAsk, 8), func(gtx C) D {
			return layout.UniformInset(10).Layout(gtx, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, g.text(14, colText, g.ask.text).Layout),
					hgap(8),
					layout.Rigid(func(gtx C) D { return g.button(gtx, &g.yes, g.ask.yes, true, true) }),
					hgap(8),
					layout.Rigid(func(gtx C) D { return g.button(gtx, &g.no, "Annuler", true, false) }),
				)
			})
		})
	})
}

func (g *gui) emptyText() string {
	switch {
	case g.profile == nil:
		return "Enregistre d'abord la montre Garmin à imiter, ci-dessus."
	case !g.mw.connected || !g.gc.connected:
		return "Connecte-toi à MyWhoosh et à Garmin Connect pour chercher tes séances."
	case g.busy != "":
		return g.busy
	case g.listed:
		return fmt.Sprintf("Aucune séance MyWhoosh sur les %d derniers jours.", g.span)
	}
	return "Clique sur « Chercher les séances » : chaque séance MyWhoosh récente est comparée à Garmin Connect, et rien n'est envoyé sans ton accord."
}

func (g *gui) rides(gtx C) D {
	return widget.Border{Color: colBorder, CornerRadius: 8, Width: 1}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min = gtx.Constraints.Max
		if len(g.rows) == 0 {
			return layout.Center.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min = image.Point{}
				gtx.Constraints.Max.X = min(gtx.Constraints.Max.X-gtx.Dp(32), gtx.Dp(460))
				l := g.text(14, colMuted, g.emptyText())
				l.Alignment = text.Middle
				return l.Layout(gtx)
			})
		}
		return material.List(g.th, &g.list).Layout(gtx, len(g.rows), func(gtx C, i int) D {
			return g.row(gtx, g.rows[i], i > 0)
		})
	})
}

func stateLabel(state string) (string, color.NRGBA) {
	switch state {
	case syncer.StateReady:
		return "À envoyer", colPrimary
	case syncer.StateUploaded:
		return "Envoyée", colOK
	case syncer.StatePresent:
		return "Déjà sur Garmin", colOK
	case syncer.StateUnconfirmed:
		return "Envoi non confirmé", colWarn
	}
	return "Échec", colErr
}

func rideFacts(it syncer.Item) string {
	var parts []string
	if d := it.Ride.Duration.Round(time.Minute); d >= time.Hour {
		parts = append(parts, fmt.Sprintf("%d h %02d", int(d.Hours()), int(d.Minutes())%60))
	} else if d > 0 {
		parts = append(parts, fmt.Sprintf("%d min", int(d.Minutes())))
	}
	if it.Ride.DistanceKm > 0 {
		parts = append(parts, strings.Replace(fmt.Sprintf("%.1f km", it.Ride.DistanceKm), ".", ",", 1))
	}
	if it.GarminID > 0 {
		parts = append(parts, fmt.Sprintf("activité Garmin %d", it.GarminID))
	}
	if it.Detail != "" {
		parts = append(parts, it.Detail)
	}
	return strings.Join(parts, " · ")
}

func (g *gui) row(gtx C, r *row, divider bool) D {
	it := r.item
	state, col := stateLabel(it.State)
	action := map[string]string{syncer.StateReady: "Envoyer", syncer.StateUnconfirmed: "Renvoyer"}[it.State]
	line := func(gtx C) D {
		if !divider {
			return D{}
		}
		size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(1))
		paint.FillShape(gtx.Ops, colBorder, clip.Rect{Max: size}.Op())
		return D{Size: size}
	}
	body := func(gtx C) D {
		cells := []layout.FlexChild{
			layout.Rigid(wide(96, g.text(14, colText, it.Start.Local().Format("02/01 15:04")).Layout)),
			layout.Flexed(1, func(gtx C) D {
				title := g.bold(14, colText, it.Ride.Name())
				title.MaxLines = 1
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(title.Layout),
					layout.Rigid(g.text(12, colMuted, rideFacts(it)).Layout),
				)
			}),
			hgap(8),
			layout.Rigid(g.bold(13, col, state).Layout),
		}
		if action != "" {
			cells = append(cells, hgap(10), layout.Rigid(func(gtx C) D {
				return g.button(gtx, &r.act, action, g.canRun(), it.State == syncer.StateReady)
			}))
		}
		return layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, cells...)
		})
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, layout.Rigid(line), layout.Rigid(body))
}

func (g *gui) journal(gtx C) D {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(g.text(12, colMuted, "Journal").Layout),
		gap(4),
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, gtx.Dp(132))
			gtx.Constraints.Min = gtx.Constraints.Max
			return layout.Background{}.Layout(gtx, fill(colField, 6), func(gtx C) D {
				return layout.UniformInset(8).Layout(gtx, func(gtx C) D {
					e := material.Editor(g.th, &g.logEd, "")
					e.TextSize = 12
					return e.Layout(gtx)
				})
			})
		}),
	)
}

// ---- window ----

func runGUI() error {
	go func() {
		w := new(gioapp.Window)
		w.Option(
			gioapp.Title("mw2garmin : MyWhoosh → Garmin Connect"),
			gioapp.Size(780, 780),
			gioapp.MinSize(660, 600),
		)
		g := newGUI(w.Invalidate)
		var ops op.Ops
		for {
			switch e := w.Event().(type) {
			case gioapp.DestroyEvent:
				g.shutdown()
				if e.Err != nil {
					// A windowed program has no console to complain to.
					if g.a != nil {
						_ = g.a.store.Write("erreur-fenetre.txt", []byte(e.Err.Error()+"\n"))
					}
					os.Exit(1)
				}
				os.Exit(0)
			case gioapp.FrameEvent:
				gtx := gioapp.NewContext(&ops, e)
				g.frame(gtx)
				e.Frame(gtx.Ops)
			}
		}
	}()
	gioapp.Main()
	return nil
}
