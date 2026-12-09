//go:build gui

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"runtime"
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
	"mw2garmin/internal/i18n"
	"mw2garmin/internal/jwt"
	"mw2garmin/internal/mywhoosh"
	"mw2garmin/internal/store"
	"mw2garmin/internal/syncer"
)

const (
	hasGUI      = true
	defaultDays = 7
	maxLogLines = 400
	maxChoices  = 6 // devices of the account offered in the form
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
	who                   lazy
	busy                  bool
	note                  lazy
	noteColor             color.NRGBA
}

func (a *account) say(c color.NRGBA, msg lazy) { a.note, a.noteColor = msg, c }

// lazy is a text built when it is drawn, so that it follows a change of language.
type lazy func() string

func (l lazy) String() string {
	if l == nil {
		return ""
	}
	return l()
}

func fixed(s string) lazy { return func() string { return s } }

// tr and trf are i18n.T and i18n.F, translated when the text is drawn.
func tr(fr string) lazy { return func() string { return i18n.T(fr) } }

func trf(fr string, args ...any) lazy {
	if false {
		_ = fmt.Sprintf(fr, args...) // lets go vet check the callers' formats
	}
	return func() string { return i18n.F(fr, args...) }
}

type row struct {
	item syncer.Item
	act  widget.Clickable
}

// choice is one device of the Garmin account offered as the profile.
type choice struct {
	dev garmin.Device
	use widget.Clickable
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
	mwLogin    func(ctx context.Context, email, password string) error
	gcLogin    func(ctx context.Context, email, password string) (verify func(context.Context, string) error, method string, err error)
	gcName     func(ctx context.Context) (string, error)
	gcDevices  func(ctx context.Context) ([]garmin.Device, error)
	endpoints  func() (syncer.Source, syncer.Target, error)
	latest     func(ctx context.Context) (string, error)
	open       func(url string) error
	canUpdate  bool // a published file exists for this build
	selfUpdate func(ctx context.Context, ver string) (path string, err error)
	relaunch   func(path string) error
	exit       func() // ends this program once the new version runs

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
	profileNote   lazy
	devices       []*choice // of the Garmin account, asked for when the form shows
	devicesBusy   bool
	devicesDone   bool
	devicesFailed bool
	devicesGen    int // changes when the Garmin session does: an older answer is dropped
	devicesNote   lazy
	retryDevices  widget.Clickable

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

	newVersion string // a later published version, "" when there is none
	getUpdate  widget.Clickable
	language   widget.Clickable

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
	g.gcDevices, g.open = g.realGCDevices, openURL
	g.latest = func(ctx context.Context) (string, error) { return latestVersion(ctx, httpClient(), releasesAPI) }
	u := newUpdater()
	_, _, g.canUpdate = u.file()
	g.selfUpdate, g.relaunch, g.exit = u.run, relaunch, func() { os.Exit(0) }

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

// start does what a freshly opened window does on its own. Both steps only read:
// the search sends nothing, and the version check tells GitHub nothing about the user.
func (g *gui) start() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fatal != "" {
		return
	}
	if g.canRun() {
		g.search()
	}
	if os.Getenv("MW2GARMIN_NO_UPDATE_CHECK") != "" {
		return
	}
	g.work(func(ctx context.Context) {
		latest, err := g.latest(ctx)
		if err != nil || !newer(latest, version) {
			return // not worth a message: the check is a courtesy
		}
		g.update(func() {
			g.newVersion = latest
			g.logf("La version %s est publiée (celle-ci est la %s) : %s", latest, version, releasesURL)
		})
	})
}

// installUpdate replaces the program by the new version and starts it again.
// A build that has no published file is shown the release page instead.
func (g *gui) installUpdate() {
	ver := g.newVersion
	if !g.canUpdate {
		if err := g.open(releasesURL); err != nil {
			g.logf("Impossible d'ouvrir le navigateur : %s", releasesURL)
		}
		return
	}
	g.busy = i18n.T("Mise à jour en cours…")
	g.logf("Téléchargement de la version %s depuis GitHub…", ver)
	g.work(func(ctx context.Context) {
		path, err := g.selfUpdate(ctx, ver)
		g.update(func() {
			g.busy = ""
			if err != nil {
				g.logf("Mise à jour impossible : %v. La version %s est aussi sur %s", err, ver, releasesURL)
				return
			}
			g.newVersion = ""
			if ctx.Err() != nil {
				return // the window was closed meanwhile: it must not come back
			}
			if err := g.relaunch(path); err != nil {
				g.logf("Version %s installée. Ferme puis relance mw2garmin pour l'utiliser.", ver)
				return
			}
			g.logf("Version %s installée. Redémarrage…", ver)
			// Not w.Perform(system.ActionClose): on macOS it sometimes left the window open.
			// The update only starts when nothing else runs, and the store writes whole files.
			g.exit()
		})
	})
}

func openURL(u string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	case "darwin":
		return exec.Command("open", u).Start()
	}
	return exec.Command("xdg-open", u).Start()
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
	line := strings.ReplaceAll(i18n.F(format, args...), "✓", "OK")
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
	if i := strings.Index(s, i18n.T(" Pour réessayer")); i >= 0 {
		return s[:i]
	}
	return i18n.T("  Vérifie dans Garmin Connect ; si elle n'y est pas, le bouton « Renvoyer » de la séance la renverra.")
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

func (g *gui) realGCDevices(ctx context.Context) ([]garmin.Device, error) {
	c, err := g.a.garmin()
	if err != nil {
		return nil, err
	}
	return c.Devices(ctx)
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
	g.mw.connected, g.mw.who = false, nil
	if c, err := g.a.myWhoosh(); err != nil {
		g.mw.say(colErr, err.Error)
	} else if c.Tokens.AccessToken != "" {
		last := c.Tokens.RefreshToken
		if last == "" {
			last = c.Tokens.AccessToken
		}
		exp, known := jwt.Expiry(last)
		email := g.a.cfg.MyWhooshEmail
		switch {
		case known && !exp.After(time.Now()):
			g.mw.say(colWarn, tr("Session expirée : reconnecte-toi."))
		case known:
			g.mw.connected = true
			g.mw.who = func() string {
				return email + "\n" + i18n.F("Session valable jusqu'au %s", exp.Local().Format(i18n.T("02/01/2006")))
			}
		default:
			g.mw.connected, g.mw.who = true, fixed(email)
		}
	}
	g.gc.connected, g.gc.who = false, nil
	if c, err := g.a.garmin(); err != nil {
		g.gc.say(colErr, err.Error)
	} else if c.Tokens.Access != "" {
		email := g.a.cfg.GarminEmail
		g.gc.connected = true
		g.gc.who = func() string { return email + "\n" + i18n.T("Session renouvelée automatiquement") }
	}
	if !g.gc.connected {
		g.forgetDevices()
	}
}

// forgetDevices drops the list of the Garmin account, and the answer of a
// request still on its way.
func (g *gui) forgetDevices() {
	g.devices, g.devicesDone, g.devicesFailed, g.devicesNote = nil, false, false, nil
	g.devicesGen++
}

func credentials(a *account) (email, password string, ok bool) {
	email, password = strings.TrimSpace(a.email.Text()), a.pass.Text()
	if email == "" || password == "" {
		a.say(colErr, trf("Saisis ton e-mail et ton mot de passe %s.", a.title))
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
	g.mw.say(colMuted, tr("Connexion à MyWhoosh…"))
	g.work(func(ctx context.Context) {
		err := g.mwLogin(ctx, email, password)
		g.update(func() {
			g.mw.busy = false
			switch {
			case err == nil:
				g.mw.pass = passwordEditor() // the password is dropped, only tokens are kept
				g.mw.say(colMuted, nil)
				g.a.cfg.MyWhooshEmail = email
				if err := g.a.saveConfig(); err != nil {
					g.logf("Erreur : %v", err)
				}
				g.refreshSessions()
				g.logf("Connecté à MyWhoosh. Seuls les jetons de session sont enregistrés, pas le mot de passe.")
			case errors.Is(err, mywhoosh.ErrDeviceTrust):
				g.mw.say(colWarn, tr("MyWhoosh veut valider cet ordinateur. Ouvre l'e-mail qu'il vient d'envoyer à cette adresse, clique sur le lien de vérification, puis appuie de nouveau sur « Se connecter »."))
			case errors.Is(err, context.Canceled):
			default:
				g.mw.say(colErr, err.Error)
			}
		})
	})
}

func garminMessage(err error) string {
	if errors.Is(err, garmin.ErrBlocked) {
		return i18n.F("%s. Garmin filtre parfois les connexions qui ne viennent pas de sa propre appli, et l'outil ne cherche pas à contourner ce filtre : réessaie plus tard (au moins une heure après un HTTP 429).", err.Error())
	}
	return err.Error()
}

func (g *gui) loginGarmin() {
	email, password, ok := credentials(&g.gc)
	if !ok {
		return
	}
	g.gc.busy = true
	g.gc.say(colMuted, tr("Connexion à Garmin…"))
	g.work(func(ctx context.Context) {
		verify, method, err := g.gcLogin(ctx, email, password)
		g.update(func() {
			g.gc.busy = false
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					g.gc.say(colErr, func() string { return garminMessage(err) })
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
			g.gc.say(colMuted, trf("Garmin a envoyé un code de vérification (%s).", method))
		})
	})
}

func (g *gui) submitCode() {
	code := strings.TrimSpace(g.gc.code.Text())
	if code == "" {
		g.gc.say(colErr, tr("Saisis le code reçu."))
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
				g.gc.say(colErr, trf("%s. Réessaie.", err))
			case errors.Is(err, context.Canceled):
			default:
				g.verify = nil
				g.gc.say(colErr, func() string { return garminMessage(err) })
			}
		})
	})
}

func (g *gui) garminConnected() {
	g.gc.say(colMuted, nil)
	g.forgetDevices()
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
		a.say(colErr, err.Error)
		return
	}
	a.say(colMuted, nil)
	g.refreshSessions()
	g.logf("Session %s fermée : jetons supprimés de cet ordinateur.", a.title)
}

// ---- device profile ----

func (g *gui) resetProfileForm() {
	product, software := "", ""
	if g.profile != nil {
		product, software = strconv.Itoa(int(g.profile.Product)), ""
		if v := g.profile.SoftwareVersion; v != nil {
			software = fmt.Sprintf("%d.%02d", *v/100, *v%100)
		}
	}
	g.product.SetText(product)
	g.software.SetText(software)
	g.profileNote = nil
}

func (g *gui) storeProfile() {
	product, _ := strconv.ParseUint(strings.TrimSpace(g.product.Text()), 10, 64)
	var software float64
	if s := strings.Replace(strings.TrimSpace(g.software.Text()), ",", ".", 1); s != "" {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v <= 0 || v >= 655 {
			g.profileNote = tr("Version de logiciel invalide (exemple : 29.52).")
			return
		}
		software = v
	}
	id, err := garminIdentity(product, software)
	if err != nil {
		g.profileNote = tr("Numéro de produit invalide (exemple : 4315 pour une Forerunner 965).")
		return
	}
	if p := g.profile; p != nil && p.Manufacturer == id.Manufacturer && p.Product == id.Product {
		id.Label = p.Label // still the same watch: it keeps the name it has on the account
	}
	g.saveIdentity(id)
}

func (g *gui) saveIdentity(id fit.Identity) {
	if err := g.a.store.WriteJSON(store.FileProfile, id); err != nil {
		g.profileNote = err.Error
		return
	}
	g.profile, g.editProfile, g.profileNote = &id, false, nil
	g.logf("Montre imitée enregistrée : %s", describe(id))
}

// loadDevices asks Garmin for the account's devices once the form is on screen.
func (g *gui) loadDevices() {
	if !g.gc.connected || g.devicesBusy || g.devicesDone || (g.profile != nil && !g.editProfile) {
		return
	}
	g.devicesBusy, g.devicesFailed, g.devicesNote = true, false, nil
	gen := g.devicesGen
	g.work(func(ctx context.Context) {
		found, err := g.gcDevices(ctx)
		g.update(func() {
			g.devicesBusy = false
			if gen != g.devicesGen {
				return // signed out or in again meanwhile
			}
			g.devicesDone, g.devices = true, nil
			switch {
			case errors.Is(err, garmin.ErrAuth):
				g.fail(err) // back to the sign-in form, as for a search
				return
			case err != nil:
				g.devicesFailed = true
				g.devicesNote = func() string {
					return i18n.F("Les appareils du compte Garmin n'ont pas pu être lus (%s).", garminMessage(err))
				}
				return
			case len(found) == 0:
				g.devicesNote = tr("Aucune montre trouvée sur ce compte Garmin.")
			}
			for _, d := range found {
				g.devices = append(g.devices, &choice{dev: d})
			}
		})
	})
}

func (g *gui) mode() garmin.Mode {
	if m, ok := garmin.ParseMode(g.a.cfg.UploadMode); ok {
		return m
	}
	return garmin.ModeClassic
}

// ---- rides ----

// quiet reports that nothing is in progress: no search or upload, no question,
// no sign-in. A restart would lose any of them.
func (g *gui) quiet() bool {
	return g.busy == "" && g.ask == nil && !g.mw.busy && !g.gc.busy && g.verify == nil
}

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
		g.mw.say(colErr, tr("Session absente ou expirée : reconnecte-toi."))
		g.logf("Session MyWhoosh absente ou expirée : reconnecte-toi dans le cadre MyWhoosh.")
	case errors.Is(err, garmin.ErrAuth):
		g.gc.connected = false
		g.gc.say(colErr, tr("Session absente ou expirée : reconnecte-toi."))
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
	g.run(i18n.T("Recherche en cours…"), syncer.Options{Since: g.since, DryRun: true}, nil)
}

func (g *gui) sendOne(it syncer.Item, retry bool) {
	g.logf("Envoi de « %s »…", it.Ride.Name())
	g.run(i18n.T("Envoi en cours…"), syncer.Options{Since: g.since, RideID: it.Ride.ID, Retry: retry}, nil)
}

func (g *gui) sendEverything() {
	mode := g.mode()
	g.run(i18n.T("Vérification avant envoi…"), syncer.Options{Since: g.since}, func(ctx context.Context, count int) bool {
		what := i18n.F("Envoyer 1 séance vers Garmin Connect (mode %s) ?", mode)
		if count > 1 {
			what = i18n.F("Envoyer %d séances vers Garmin Connect (mode %s) ?", count, mode)
		}
		q := &question{text: what, yes: i18n.T("Envoyer"), reply: make(chan bool, 1)}
		g.update(func() { g.ask = q })
		select {
		case ok := <-q.reply:
			if ok {
				g.update(func() { g.busy = i18n.T("Envoi en cours…") })
			}
			return ok
		case <-ctx.Done():
			return false
		}
	})
}

func (g *gui) askRetry(it syncer.Item) {
	g.ask = &question{
		text: i18n.F("Garmin n'a pas confirmé le dernier envoi de « %s » : elle y est peut-être déjà. Vérifie dans Garmin Connect avant de la renvoyer.", it.Ride.Name()),
		yes:  i18n.T("Renvoyer"),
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
		g.gc.say(colMuted, nil)
	}
	if g.gc.logout.Clicked(gtx) && g.gc.connected && idle {
		g.signOut(&g.gc, store.FileGarmin)
	}

	if g.changeProfile.Clicked(gtx) && g.profile != nil && idle {
		g.editProfile = !g.editProfile
		g.devicesDone = false // read the account again: the watch may have been updated
		g.resetProfileForm()
	}
	if g.retryDevices.Clicked(gtx) && g.devicesFailed && !g.devicesBusy && idle {
		g.devicesDone, g.devicesFailed, g.devicesNote = false, false, nil
	}
	if g.saveProfile.Clicked(gtx) && (g.profile == nil || g.editProfile) && idle {
		g.storeProfile()
	}
	for _, c := range append([]*choice(nil), g.devices...) {
		if c.use.Clicked(gtx) && (g.profile == nil || g.editProfile) && idle {
			g.saveIdentity(deviceIdentity(c.dev))
		}
	}
	g.loadDevices()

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

	if g.language.Clicked(gtx) && idle {
		g.switchLanguage()
	}
	if g.getUpdate.Clicked(gtx) && g.newVersion != "" && g.quiet() {
		g.installUpdate()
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
		return layout.UniformInset(24).Layout(gtx, g.text(15, colErr, i18n.F("Impossible de démarrer : %s", g.fatal)).Layout)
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
	cells := []layout.FlexChild{
		layout.Rigid(g.bold(22, colText, i18n.T("MyWhoosh → Garmin Connect")).Layout),
		layout.Flexed(1, layout.Spacer{}.Layout),
	}
	if g.newVersion != "" {
		label := i18n.F("Installer la version %s", g.newVersion)
		if !g.canUpdate {
			label = i18n.F("Version %s disponible", g.newVersion)
		}
		cells = append(cells, layout.Rigid(func(gtx C) D {
			return g.button(gtx, &g.getUpdate, label, g.quiet(), false)
		}), hgap(10))
	}
	other := "English"
	if i18n.Lang() == i18n.English {
		other = "Français"
	}
	cells = append(cells,
		layout.Rigid(func(gtx C) D { return g.button(gtx, &g.language, other, g.busy == "" && g.ask == nil, false) }),
		hgap(10),
		layout.Rigid(g.text(12, colMuted, "mw2garmin "+version).Layout),
	)
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, cells...)
}

// switchLanguage changes the language of everything written from now on and
// remembers the choice. Lines already in the log stay as they were written.
func (g *gui) switchLanguage() {
	next := i18n.English
	if i18n.Lang() == i18n.English {
		next = i18n.French
	}
	i18n.Set(next)
	g.a.cfg.Language = next
	if err := g.a.saveConfig(); err != nil {
		g.logf("Erreur : %v", err)
	}
	g.logf("Langue : français")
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
			add(g.bold(14, colOK, i18n.T("Connecté")).Layout)
			if who := a.who.String(); who != "" {
				add(g.text(12, colMuted, who).Layout)
			}
			rows = append(rows, gap(8))
			add(func(gtx C) D {
				return g.button(gtx, &a.logout, i18n.T("Se déconnecter"), g.busy == "" && g.ask == nil, false)
			})
		case wantCode:
			add(func(gtx C) D { return g.field(gtx, &a.code, i18n.T("Code de vérification")) })
			rows = append(rows, gap(8))
			add(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D { return g.button(gtx, &a.login, i18n.T("Valider le code"), !a.busy, true) }),
					hgap(8),
					layout.Rigid(func(gtx C) D { return g.button(gtx, &a.cancel, i18n.T("Annuler"), !a.busy, false) }),
				)
			})
		default:
			add(func(gtx C) D { return g.field(gtx, &a.email, i18n.T("E-mail")) })
			rows = append(rows, gap(6))
			add(func(gtx C) D { return g.field(gtx, &a.pass, i18n.T("Mot de passe (jamais enregistré)")) })
			rows = append(rows, gap(8))
			add(func(gtx C) D { return g.button(gtx, &a.login, i18n.T("Se connecter"), !a.busy, true) })
		}
		if note := a.note.String(); note != "" {
			rows = append(rows, gap(8))
			add(g.text(12, a.noteColor, note).Layout)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

func (g *gui) device(gtx C) D {
	idle := g.busy == "" && g.ask == nil
	if g.profile != nil && !g.editProfile {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, g.text(13, colMuted, i18n.F("Montre imitée : %s · mode d'envoi %s", describe(*g.profile), g.mode())).Layout),
			hgap(8),
			layout.Rigid(func(gtx C) D { return g.button(gtx, &g.changeProfile, i18n.T("Modifier"), idle, false) }),
		)
	}
	return card(gtx, func(gtx C) D {
		rows := []layout.FlexChild{
			layout.Rigid(g.bold(15, colText, i18n.T("Montre Garmin à imiter")).Layout),
			gap(4),
			layout.Rigid(g.text(12, colMuted, i18n.T("Garmin ne calcule l'effet d'entraînement et la charge que pour ses propres appareils : chaque séance est envoyée comme si elle venait de ta montre. Seuls le modèle et la version du logiciel sont repris, jamais le numéro de série.")).Layout),
			gap(8),
		}
		switch {
		case !g.gc.connected:
			rows = append(rows, layout.Rigid(g.text(13, colText, i18n.T("Connecte-toi à Garmin Connect : les montres de ton compte seront proposées ici.")).Layout), gap(8))
		case g.devicesBusy:
			rows = append(rows, layout.Rigid(g.text(13, colMuted, i18n.T("Lecture des appareils de ton compte Garmin…")).Layout), gap(8))
		case len(g.devices) > 0:
			rows = append(rows, layout.Rigid(g.text(13, colText, i18n.T("Montres de ton compte Garmin (un clic pour choisir) :")).Layout), gap(6))
			for i, c := range g.devices {
				if i == maxChoices {
					break
				}
				rows = append(rows, layout.Rigid(func(gtx C) D { return g.choiceRow(gtx, c, idle) }), gap(6))
			}
			if more := len(g.devices) - maxChoices; more > 0 {
				rows = append(rows, layout.Rigid(g.text(12, colMuted, i18n.F("%d autre(s) appareil(s) du compte ne sont pas affichés : utilise la saisie manuelle.", more)).Layout), gap(6))
			}
		}
		if note := g.devicesNote.String(); note != "" && g.gc.connected {
			cells := []layout.FlexChild{layout.Flexed(1, g.text(12, colWarn, note).Layout)}
			if g.devicesFailed {
				cells = append(cells, hgap(8),
					layout.Rigid(func(gtx C) D { return g.button(gtx, &g.retryDevices, i18n.T("Réessayer"), idle, false) }))
			}
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx, cells...)
			}), gap(8))
		}
		rows = append(rows,
			layout.Rigid(g.text(13, colText, i18n.T("Saisie manuelle :")).Layout),
			gap(4),
			layout.Rigid(func(gtx C) D {
				labelled := func(caption, hint string, ed *widget.Editor) layout.Widget {
					return wide(150, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(g.text(12, colMuted, caption).Layout),
							gap(2),
							layout.Rigid(func(gtx C) D { return g.field(gtx, ed, hint) }),
						)
					})
				}
				cells := []layout.FlexChild{
					layout.Rigid(labelled(i18n.T("Numéro de produit"), i18n.T("ex. 4315"), &g.product)),
					hgap(8),
					layout.Rigid(labelled(i18n.T("Version du logiciel"), i18n.T("ex. 29.52"), &g.software)),
					hgap(8),
					layout.Rigid(func(gtx C) D {
						return g.button(gtx, &g.saveProfile, i18n.T("Enregistrer"), idle, len(g.devices) == 0)
					}),
				}
				if g.profile != nil {
					cells = append(cells, hgap(8),
						layout.Rigid(func(gtx C) D { return g.button(gtx, &g.changeProfile, i18n.T("Annuler"), idle, false) }))
				}
				return layout.Flex{Alignment: layout.End}.Layout(gtx, cells...)
			}),
		)
		if note := g.profileNote.String(); note != "" {
			rows = append(rows, gap(8), layout.Rigid(g.text(12, colErr, note).Layout))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

// choiceRow offers one device of the Garmin account.
func (g *gui) choiceRow(gtx C, c *choice, enabled bool) D {
	name := c.dev.Name
	if name == "" {
		name = i18n.F("Produit %d", c.dev.Product)
	}
	facts := i18n.F("produit %d", c.dev.Product)
	if v := c.dev.Software; v != 0 {
		facts += i18n.F(" · logiciel %d.%02d", v/100, v%100)
	}
	if c.dev.Primary {
		facts += i18n.T(" · appareil d'entraînement principal")
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return g.button(gtx, &c.use, name, enabled, c.dev.Primary || len(g.devices) == 1)
		}),
		hgap(10),
		layout.Flexed(1, g.text(12, colMuted, facts).Layout),
	)
}

func (g *gui) toolbar(gtx C) D {
	ready := g.count(syncer.StateReady)
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(g.text(14, colText, i18n.T("Séances des")).Layout),
		hgap(6),
		layout.Rigid(wide(52, func(gtx C) D { return g.field(gtx, &g.days, "7") })),
		hgap(6),
		layout.Rigid(g.text(14, colText, i18n.T("derniers jours")).Layout),
		hgap(12),
		layout.Rigid(func(gtx C) D { return g.button(gtx, &g.fetch, i18n.T("Chercher les séances"), g.canRun(), true) }),
		hgap(12),
		layout.Flexed(1, func(gtx C) D {
			l := g.text(13, colMuted, g.busy)
			l.MaxLines = 1
			return l.Layout(gtx)
		}),
		hgap(8),
		layout.Rigid(func(gtx C) D {
			return g.button(gtx, &g.sendAll, i18n.F("Tout envoyer (%d)", ready), g.canRun() && ready > 0, false)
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
					layout.Rigid(func(gtx C) D { return g.button(gtx, &g.no, i18n.T("Annuler"), true, false) }),
				)
			})
		})
	})
}

func (g *gui) emptyText() string {
	switch {
	case !g.mw.connected || !g.gc.connected:
		return i18n.T("Connecte-toi à MyWhoosh et à Garmin Connect pour chercher tes séances.")
	case g.profile == nil:
		return i18n.T("Choisis d'abord la montre Garmin à imiter, ci-dessus.")
	case g.busy != "":
		return g.busy
	case g.listed:
		return i18n.F("Aucune séance MyWhoosh sur les %d derniers jours.", g.span)
	}
	return i18n.T("Clique sur « Chercher les séances » : chaque séance MyWhoosh récente est comparée à Garmin Connect, et rien n'est envoyé sans ton accord.")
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
		return i18n.T("À envoyer"), colPrimary
	case syncer.StateUploaded:
		return i18n.T("Envoyée"), colOK
	case syncer.StatePresent:
		return i18n.T("Déjà sur Garmin"), colOK
	case syncer.StateUnconfirmed:
		return i18n.T("Envoi non confirmé"), colWarn
	}
	return i18n.T("Échec"), colErr
}

func rideFacts(it syncer.Item) string {
	var parts []string
	if d := it.Ride.Duration.Round(time.Minute); d >= time.Hour {
		parts = append(parts, i18n.F("%d h %02d", int(d.Hours()), int(d.Minutes())%60))
	} else if d > 0 {
		parts = append(parts, i18n.F("%d min", int(d.Minutes())))
	}
	if it.Ride.DistanceKm > 0 {
		parts = append(parts, i18n.F("%s km", decimal(it.Ride.DistanceKm)))
	}
	if it.GarminID > 0 {
		parts = append(parts, i18n.F("activité Garmin %d", it.GarminID))
	}
	if it.Detail != "" {
		parts = append(parts, it.Detail)
	}
	return strings.Join(parts, " · ")
}

func (g *gui) row(gtx C, r *row, divider bool) D {
	it := r.item
	state, col := stateLabel(it.State)
	action := map[string]string{syncer.StateReady: i18n.T("Envoyer"), syncer.StateUnconfirmed: i18n.T("Renvoyer")}[it.State]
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
			layout.Rigid(wide(96, g.text(14, colText, it.Start.Local().Format(i18n.T("02/01 15:04"))).Layout)),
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
		layout.Rigid(g.text(12, colMuted, i18n.T("Journal")).Layout),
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
			gioapp.Title(i18n.T("mw2garmin : MyWhoosh → Garmin Connect")),
			gioapp.Size(780, 780),
			gioapp.MinSize(660, 600),
		)
		g := newGUI(w.Invalidate)
		g.start()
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
