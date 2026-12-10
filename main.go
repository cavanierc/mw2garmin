// mw2garmin copies MyWhoosh rides to Garmin Connect, on demand.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"mw2garmin/internal/fit"
	"mw2garmin/internal/garmin"
	"mw2garmin/internal/i18n"
	"mw2garmin/internal/jwt"
	"mw2garmin/internal/mywhoosh"
	"mw2garmin/internal/store"
	"mw2garmin/internal/syncer"
)

const version = "0.5.0"

// appName is what the installed application is called on screen. The command,
// the published files and the repository keep the name mw2garmin.
const appName = "MyWhoosh to Garmin"

// errQuiet ends the program with a failure status without another message.
var errQuiet = errors.New("")

type config struct {
	UploadMode    string `json:"upload_mode,omitempty"`
	Language      string `json:"language,omitempty"` // fr or en; empty follows the system
	MyWhooshEmail string `json:"mywhoosh_email,omitempty"`
	GarminEmail   string `json:"garmin_email,omitempty"`
}

type app struct {
	ctx   context.Context
	store *store.Store
	cfg   config
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		if err != errQuiet {
			fmt.Fprintln(os.Stderr, i18n.T("Erreur :"), err)
		}
		os.Exit(1)
	}
}

// language is, in this order: MW2GARMIN_LANG, the saved preference, the system's.
func language() string {
	if _, forced := i18n.Parse(os.Getenv("MW2GARMIN_LANG")); !forced {
		if dir, err := store.Locate(); err == nil {
			var cfg config
			if raw, err := os.ReadFile(filepath.Join(dir, store.FileConfig)); err == nil && json.Unmarshal(raw, &cfg) == nil {
				if lang, ok := i18n.Parse(cfg.Language); ok {
					return lang
				}
			}
		}
	}
	return i18n.Detect()
}

func run(ctx context.Context, args []string) error {
	i18n.Set(language())
	removeOldProgram()
	if len(args) == 0 {
		if hasGUI {
			return runGUI()
		}
		fmt.Print(usage())
		return nil
	}
	switch args[0] {
	case "gui":
		return runGUI()
	case "help", "-h", "--help":
		fmt.Print(usage())
		return nil
	case "version", "--version":
		fmt.Println("mw2garmin", version)
		return nil
	case "inspect":
		return inspect(args[1:])
	case "update":
		return updateCommand(ctx, args[1:])
	}
	st, err := store.Open()
	if err != nil {
		return err
	}
	a := &app{ctx: ctx, store: st}
	if _, err := st.ReadJSON(store.FileConfig, &a.cfg); err != nil {
		return err
	}
	switch args[0] {
	case "login":
		return a.login(args[1:])
	case "logout":
		return a.logout(args[1:])
	case "status":
		return a.status(args[1:])
	case "list":
		return a.list(args[1:])
	case "sync":
		return a.sync(args[1:])
	case "rename":
		return a.rename(args[1:])
	case "device":
		return a.device(args[1:])
	case "config":
		return a.config(args[1:])
	}
	return i18n.Errorf("commande inconnue « %s » (mw2garmin help pour la liste)", args[0])
}

func saidYes(answer string) bool {
	switch strings.ToLower(answer) {
	case "o", "oui", "y", "yes":
		return true
	}
	return false
}

func (a *app) saveConfig() error { return a.store.WriteJSON(store.FileConfig, a.cfg) }

// debugTransport prints each request's method, host, path and status. Never
// headers, bodies or query strings, which carry tokens and signatures.
type debugTransport struct{ next http.RoundTripper }

func (d debugTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := d.next.RoundTrip(r)
	status := i18n.T("erreur")
	if err == nil {
		status = strconv.Itoa(resp.StatusCode)
	}
	fmt.Fprintf(os.Stderr, "[http] %s %s%s → %s\n", r.Method, r.URL.Host, r.URL.Path, status)
	return resp, err
}

func httpClient() *http.Client {
	rt := http.DefaultTransport
	if os.Getenv("MW2GARMIN_DEBUG") != "" {
		rt = debugTransport{rt}
	}
	return &http.Client{Transport: rt, Timeout: 90 * time.Second}
}

func (a *app) myWhoosh() (*mywhoosh.Client, error) {
	id, err := a.store.DeviceID()
	if err != nil {
		return nil, err
	}
	c := mywhoosh.New(id, httpClient())
	if _, err := a.store.ReadJSON(store.FileMyWhoosh, &c.Tokens); err != nil {
		return nil, err
	}
	c.Save = func(t mywhoosh.Tokens) error { return a.store.WriteJSON(store.FileMyWhoosh, t) }
	return c, nil
}

func (a *app) garmin() (*garmin.Client, error) {
	c := garmin.New(httpClient())
	if _, err := a.store.ReadJSON(store.FileGarmin, &c.Tokens); err != nil {
		return nil, err
	}
	c.Save = func(t garmin.Tokens) error { return a.store.WriteJSON(store.FileGarmin, t) }
	return c, nil
}

// ---- login / logout ----

func (a *app) login(args []string) error {
	if len(args) == 0 {
		return i18n.Error("précise le compte : mw2garmin login mywhoosh | mw2garmin login garmin")
	}
	switch args[0] {
	case "mywhoosh":
		return a.loginMyWhoosh()
	case "garmin":
		fs := flag.NewFlagSet("login garmin", flag.ContinueOnError)
		ticket := fs.Bool("ticket", false, i18n.T("coller un ticket obtenu dans le navigateur"))
		if err := fs.Parse(args[1:]); err != nil {
			return errQuiet
		}
		return a.loginGarmin(*ticket)
	}
	return i18n.Errorf("compte inconnu « %s » (mywhoosh ou garmin)", args[0])
}

func (a *app) loginMyWhoosh() error {
	c, err := a.myWhoosh()
	if err != nil {
		return err
	}
	email, err := ask(a.ctx, i18n.T("E-mail MyWhoosh"), a.cfg.MyWhooshEmail)
	if err != nil {
		return err
	}
	password, err := askSecret(i18n.T("Mot de passe MyWhoosh (saisie masquée) : "))
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		err := c.Login(a.ctx, email, password)
		if err == nil {
			break
		}
		if !errors.Is(err, mywhoosh.ErrDeviceTrust) || attempt == 5 {
			return err
		}
		fmt.Println()
		fmt.Println(i18n.T("MyWhoosh demande de valider cet appareil avant d'ouvrir la session."))
		fmt.Println(i18n.T("Ouvre l'e-mail que MyWhoosh vient d'envoyer à cette adresse et clique sur le lien de"))
		fmt.Println(i18n.T("vérification (il mène à event.mywhoosh.com/verify-device). Reviens ensuite ici."))
		if _, err := ask(a.ctx, i18n.T("Appuie sur Entrée une fois le lien validé (Ctrl-C pour abandonner)"), ""); err != nil {
			return err
		}
	}
	a.cfg.MyWhooshEmail = email
	if err := a.saveConfig(); err != nil {
		return err
	}
	fmt.Println(i18n.T("Connecté à MyWhoosh. Seuls les jetons de session sont enregistrés, pas le mot de passe."))
	return nil
}

func (a *app) loginGarmin(useTicket bool) error {
	c, err := a.garmin()
	if err != nil {
		return err
	}
	if useTicket {
		fmt.Println(i18n.T("Mode de secours (non testé en conditions réelles) : tu te connectes sur la page Garmin,"))
		fmt.Println(i18n.T("l'outil ne reçoit que le ticket de connexion."))
		fmt.Println(i18n.T("  1. Ouvre un nouvel onglet, puis les outils de développement du navigateur, onglet Réseau."))
		fmt.Println(i18n.T("  2. Va sur :"), c.SignInURL())
		fmt.Println(i18n.T("  3. Connecte-toi (mot de passe, puis code de vérification)."))
		fmt.Println(i18n.T("  4. Dans l'onglet Réseau, ouvre la réponse de la requête « login » (ou « verifyCode » si un"))
		fmt.Println(i18n.T("     code a été demandé) et copie la valeur de \"serviceTicketId\" (elle commence par ST-)."))
		fmt.Println(i18n.T("Le ticket ne sert qu'une fois et expire vite : colle-le sans attendre."))
		ticket, err := ask(a.ctx, i18n.T("Ticket"), "")
		if err != nil {
			return err
		}
		if err := c.ExchangeTicket(a.ctx, strings.Trim(ticket, `"' `)); err != nil {
			return err
		}
		return a.garminConnected(c)
	}

	email, err := ask(a.ctx, i18n.T("E-mail Garmin"), a.cfg.GarminEmail)
	if err != nil {
		return err
	}
	session, err := c.Begin(a.ctx)
	if err != nil {
		return garminHint(err)
	}
	password, err := askSecret(i18n.T("Mot de passe Garmin (saisie masquée) : "))
	if err != nil {
		return err
	}
	needCode, err := session.Submit(a.ctx, email, password)
	if err != nil {
		return garminHint(err)
	}
	for attempt := 1; needCode; attempt++ {
		code, err := ask(a.ctx, i18n.F("Code de vérification Garmin (envoyé par %s)", session.MFAMethod), "")
		if err != nil {
			return err
		}
		err = session.Verify(a.ctx, code)
		if err == nil {
			break
		}
		if !errors.Is(err, garmin.ErrBadCode) || attempt == 3 {
			return garminHint(err)
		}
		i18n.Printf("%s Réessaie.\n", err.Error())
	}
	a.cfg.GarminEmail = email
	if err := a.saveConfig(); err != nil {
		return err
	}
	return a.garminConnected(c)
}

func garminHint(err error) error {
	if errors.Is(err, garmin.ErrBlocked) {
		return fmt.Errorf("%w%s", err, blockedHelp())
	}
	return err
}

func (a *app) garminConnected(c *garmin.Client) error {
	name, err := c.DisplayName(a.ctx)
	if err != nil {
		return i18n.Errorf("jetons obtenus, mais la session ne répond pas : %w", err)
	}
	i18n.Printf("Connecté à Garmin Connect (%s). Seuls les jetons de session sont enregistrés, pas le mot de passe.\n", name)
	return nil
}

func (a *app) logout(args []string) error {
	if len(args) != 1 {
		return i18n.Error("précise le compte : mw2garmin logout mywhoosh|garmin|all")
	}
	files := map[string][]string{
		"mywhoosh": {store.FileMyWhoosh},
		"garmin":   {store.FileGarmin},
		"all":      {store.FileMyWhoosh, store.FileGarmin},
	}[args[0]]
	if files == nil {
		return i18n.Errorf("compte inconnu « %s »", args[0])
	}
	for _, f := range files {
		if err := a.store.Remove(f); err != nil {
			return err
		}
	}
	fmt.Println(i18n.T("Jetons locaux supprimés."))
	return nil
}

// ---- status / list ----

func until(token string) string {
	exp, ok := jwt.Expiry(token)
	if !ok {
		return i18n.T("durée inconnue")
	}
	when := exp.Local().Format(i18n.T("02/01/2006 15:04"))
	if time.Until(exp) <= 0 {
		return i18n.F("expiré le %s", when)
	}
	return i18n.F("valable jusqu'au %s", when)
}

func (a *app) status(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	check := fs.Bool("check", false, i18n.T("interroger les serveurs"))
	if err := fs.Parse(args); err != nil {
		return errQuiet
	}
	mw, err := a.myWhoosh()
	if err != nil {
		return err
	}
	gc, err := a.garmin()
	if err != nil {
		return err
	}
	fmt.Println(i18n.T("Dossier de données :"), a.store.Dir)
	fmt.Println(i18n.T("Identifiant d'appareil MyWhoosh :"), mw.DeviceID)

	if mw.Tokens.AccessToken == "" {
		fmt.Println(i18n.T("MyWhoosh : aucune session (mw2garmin login mywhoosh)"))
	} else {
		i18n.Printf("MyWhoosh : session enregistrée, jeton %s", until(mw.Tokens.AccessToken))
		if mw.Tokens.RefreshToken != "" {
			i18n.Printf(", renouvellement %s", until(mw.Tokens.RefreshToken))
		}
		fmt.Println()
		if *check {
			if _, err := mw.Rides(a.ctx, time.Now()); err != nil {
				fmt.Println("  ✗", err)
			} else {
				fmt.Println(i18n.T("  ✓ la session répond"))
			}
		}
	}
	if gc.Tokens.Access == "" {
		fmt.Println(i18n.T("Garmin   : aucune session (mw2garmin login garmin)"))
	} else {
		i18n.Printf("Garmin   : session enregistrée, jeton %s (renouvelé automatiquement)\n", until(gc.Tokens.Access))
		if *check {
			if name, err := gc.DisplayName(a.ctx); err != nil {
				fmt.Println("  ✗", err)
			} else {
				fmt.Println(i18n.T("  ✓ la session répond, compte"), name)
			}
		}
	}

	var id fit.Identity
	if found, err := a.store.ReadJSON(store.FileProfile, &id); err != nil {
		return err
	} else if found {
		fmt.Println(i18n.T("Profil d'appareil :"), describe(id))
	} else {
		fmt.Println(i18n.T("Profil d'appareil : aucun (mw2garmin device detect)"))
	}
	if mode, ok := garmin.ParseMode(a.cfg.UploadMode); ok {
		fmt.Println(i18n.T("Mode d'envoi :"), mode)
	} else {
		fmt.Println(i18n.T("Mode d'envoi : pas encore choisi (demandé au premier envoi)"))
	}
	hist, err := a.store.LoadHistory()
	if err != nil {
		return err
	}
	counts := map[string]int{}
	for _, e := range hist.Rides {
		counts[e.Status]++
	}
	i18n.Printf("Historique : %d envoyée(s), %d déjà présente(s) sur Garmin, %d sans confirmation, %d refusée(s)\n",
		counts[store.StatusUploaded], counts[store.StatusPresent], counts[store.StatusSending], counts[store.StatusRejected])
	if *check {
		switch latest, err := latestVersion(a.ctx, httpClient(), releasesAPI); {
		case err != nil:
			fmt.Println(i18n.T("Dernière version publiée : inconnue,"), err)
		case newer(latest, version):
			i18n.Printf("Dernière version publiée : %s, plus récente que celle-ci (%s) : %s\n", latest, version, releasesURL)
		default:
			i18n.Printf("Dernière version publiée : %s, celle-ci est à jour\n", latest)
		}
	}
	return nil
}

func statusText(status string) string {
	switch status {
	case store.StatusUploaded:
		return i18n.T("envoyée")
	case store.StatusPresent:
		return i18n.T("déjà sur Garmin")
	case store.StatusSending:
		return i18n.T("envoi sans confirmation")
	case store.StatusRejected:
		return i18n.T("refusée par Garmin")
	}
	return status
}

func (a *app) list(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	days := fs.Int("days", 30, i18n.T("nombre de jours"))
	if err := fs.Parse(args); err != nil {
		return errQuiet
	}
	mw, err := a.myWhoosh()
	if err != nil {
		return err
	}
	rides, err := mw.Rides(a.ctx, time.Now().AddDate(0, 0, -*days))
	if err != nil {
		return err
	}
	hist, err := a.store.LoadHistory()
	if err != nil {
		return err
	}
	if len(rides) == 0 {
		i18n.Printf("Aucune séance MyWhoosh sur les %d derniers jours.\n", *days)
		return nil
	}
	sort.SliceStable(rides, func(i, j int) bool { return rides[i].Start.After(rides[j].Start) })
	for _, r := range rides {
		state := i18n.T("à synchroniser")
		if e := hist.Rides[r.ID]; e != nil {
			state = statusText(e.Status)
			if e.GarminID > 0 {
				state += i18n.F(" (activité %d)", e.GarminID)
			}
		}
		if r.FileRef == nil {
			state = i18n.T("pas de fichier")
		}
		fmt.Printf("%s  %8s  %5.1f km  %-32s  %s  [%s]\n",
			r.Start.Local().Format(i18n.T("02/01/2006 15:04")), r.Duration.Round(time.Second), r.DistanceKm, r.Name(), state, r.ID)
	}
	return nil
}

// rename sets the MyWhoosh title on the Garmin activity the tool created for a ride.
func (a *app) rename(args []string) error {
	if len(args) != 1 {
		return i18n.Error("usage : mw2garmin rename ID (l'ID de séance affiché par « list »)")
	}
	hist, err := a.store.LoadHistory()
	if err != nil {
		return err
	}
	entry := hist.Rides[args[0]]
	if entry == nil || entry.Status != store.StatusUploaded || entry.GarminID <= 0 {
		return i18n.Error("seules les activités créées par l'outil peuvent être renommées, et celle-ci n'en fait pas partie")
	}
	if entry.Title == "" {
		return i18n.Error("cette séance n'a pas de titre sur MyWhoosh")
	}
	gc, err := a.garmin()
	if err != nil {
		return err
	}
	if err := gc.Rename(a.ctx, entry.GarminID, entry.Title); err != nil {
		return err
	}
	i18n.Printf("Activité Garmin %d renommée « %s ».\n", entry.GarminID, entry.Title)
	return nil
}

// ---- sync ----

func (a *app) chooseMode() (garmin.Mode, error) {
	fmt.Println()
	fmt.Println(i18n.T("Premier envoi : choisis comment remettre les fichiers à Garmin Connect."))
	fmt.Println(i18n.T("  1) classic : l'envoi habituel des outils de ce genre. Garmin traite la séance comme venant"))
	fmt.Println(i18n.T("     d'un appareil et peut donc la retransmettre aux applis liées (Strava...)."))
	fmt.Println(i18n.T("  2) import  : l'envoi est marqué comme un import, que Garmin ne retransmet pas aux applis"))
	fmt.Println(i18n.T("     liées. Non vérifié : que l'effet d'entraînement et la charge soient calculés dans ce mode."))
	fmt.Println(i18n.T("Le choix est mémorisé (mw2garmin config mode pour le changer)."))
	for {
		answer, err := ask(a.ctx, i18n.T("Mode [1/2]"), "")
		if err != nil {
			return "", err
		}
		switch strings.ToLower(answer) {
		case "1", "classic":
			a.cfg.UploadMode = string(garmin.ModeClassic)
		case "2", "import":
			a.cfg.UploadMode = string(garmin.ModeImport)
		default:
			continue
		}
		return garmin.Mode(a.cfg.UploadMode), a.saveConfig()
	}
}

func (a *app) sync(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	days := fs.Int("days", 7, i18n.T("nombre de jours"))
	rideID := fs.String("id", "", i18n.T("une seule séance"))
	dryRun := fs.Bool("dry-run", false, i18n.T("ne rien envoyer"))
	yes := fs.Bool("yes", false, i18n.T("sans confirmation"))
	retry := fs.Bool("retry", false, i18n.T("renvoyer après un envoi non confirmé"))
	modeFlag := fs.String("mode", "", i18n.T("classic ou import"))
	if err := fs.Parse(args); err != nil {
		return errQuiet
	}
	if fs.NArg() > 0 {
		return i18n.Errorf("argument inattendu « %s »", fs.Arg(0))
	}
	if *retry && *rideID == "" {
		return i18n.Error("--retry s'utilise avec --id, pour une séance précise")
	}
	daysGiven := false
	fs.Visit(func(f *flag.Flag) { daysGiven = daysGiven || f.Name == "days" })
	if *rideID != "" && !daysGiven {
		*days = 365
	}

	var id fit.Identity
	if found, err := a.store.ReadJSON(store.FileProfile, &id); err != nil {
		return err
	} else if !found {
		return i18n.Error("aucun profil d'appareil Garmin : lance « mw2garmin device detect »")
	}
	mw, err := a.myWhoosh()
	if err != nil {
		return err
	}
	gc, err := a.garmin()
	if err != nil {
		return err
	}
	if mw.Tokens.AccessToken == "" {
		return mywhoosh.ErrAuth
	}
	if gc.Tokens.Access == "" {
		return garmin.ErrAuth
	}

	mode, ok := garmin.ParseMode(a.cfg.UploadMode)
	if *modeFlag != "" {
		if mode, ok = garmin.ParseMode(*modeFlag); !ok {
			return i18n.Errorf("mode inconnu « %s » (classic ou import)", *modeFlag)
		}
	}

	unlock, err := a.store.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	s := &syncer.Syncer{
		Source: mw, Target: gc, Store: a.store, Identity: id, Mode: mode, Out: os.Stdout,
		Now: time.Now,
		Sleep: func(d time.Duration) {
			select {
			case <-time.After(d):
			case <-a.ctx.Done():
			}
		},
	}
	// The mode and the go-ahead are only asked once there is something to send.
	s.Confirm = func(count int) bool {
		if s.Mode == "" {
			if s.Mode, err = a.chooseMode(); err != nil {
				return false
			}
		}
		if *yes {
			return true
		}
		answer, aerr := ask(a.ctx, i18n.F("Envoyer %d séance(s) vers Garmin Connect en mode %s ? [o/N]", count, s.Mode), "")
		if aerr != nil {
			return false
		}
		return saidYes(answer)
	}

	i18n.Printf("Profil : %s. Recherche des séances MyWhoosh des %d derniers jours...\n", describe(id), *days)
	sum, runErr := s.Run(a.ctx, syncer.Options{
		Since: time.Now().AddDate(0, 0, -*days), RideID: *rideID, DryRun: *dryRun, Retry: *retry,
	})
	if err != nil { // from the mode prompt
		return err
	}
	if runErr != nil {
		return runErr
	}
	i18n.Printf("Bilan : %d envoyée(s), %d déjà sur Garmin, %d déjà traitée(s), %d sans confirmation, %d en échec.\n",
		sum.Uploaded, sum.Present, sum.AlreadyDone, sum.Unconfirmed, sum.Failed)
	if sum.Unconfirmed+sum.Failed > 0 {
		return errQuiet
	}
	return nil
}

// ---- device / config / inspect ----

var productNames = map[uint16]string{
	3121: "Edge 530", 3122: "Edge 830", 3570: "Edge 1030 Plus", 3906: "fēnix 7",
	4024: "Forerunner 955", 4062: "Edge 840", 4315: "Forerunner 965", 4536: "fēnix 8",
}

// garminIdentity builds a device profile from a Garmin product number and a
// software version such as 29.52 (0 for none).
func garminIdentity(product uint64, software float64) (fit.Identity, error) {
	if product == 0 || product > math.MaxUint16 {
		return fit.Identity{}, i18n.Error("numéro de produit Garmin invalide")
	}
	id := fit.Identity{Manufacturer: fit.ManufacturerGarmin, Product: uint16(product)}
	if software > 0 && software < 655 {
		v := uint16(math.Round(software * 100))
		id.SoftwareVersion = &v
	}
	return id, nil
}

// deviceIdentity turns a device of the Garmin account into a profile.
func deviceIdentity(d garmin.Device) fit.Identity {
	id := fit.Identity{Manufacturer: fit.ManufacturerGarmin, Product: d.Product, Label: d.Name}
	if d.Software != 0 {
		v := d.Software
		id.SoftwareVersion = &v
	}
	return id
}

func describe(id fit.Identity) string {
	name := id.Label
	if name == "" {
		name = id.ProductName
	}
	if name == "" && id.Manufacturer == fit.ManufacturerGarmin {
		name = productNames[id.Product]
	}
	out := i18n.F("fabricant %d, produit %d", id.Manufacturer, id.Product)
	if id.Manufacturer == fit.ManufacturerGarmin {
		out = i18n.F("Garmin, produit %d", id.Product)
	}
	if name != "" {
		out += " (" + name + ")"
	}
	if id.SoftwareVersion != nil {
		out += i18n.F(", logiciel %d.%02d", *id.SoftwareVersion/100, *id.SoftwareVersion%100)
	}
	return out
}

func (a *app) device(args []string) error {
	if len(args) == 0 {
		args = []string{"show"}
	}
	var id fit.Identity
	switch args[0] {
	case "show":
		found, err := a.store.ReadJSON(store.FileProfile, &id)
		if err != nil {
			return err
		}
		if !found {
			fmt.Println(i18n.T("Aucun profil d'appareil (mw2garmin device detect)."))
			return nil
		}
		fmt.Println(describe(id))
		return nil
	case "detect":
		c, err := a.garmin()
		if err != nil {
			return err
		}
		devices, err := c.Devices(a.ctx)
		if err != nil {
			return garminHint(err)
		}
		if len(devices) == 0 {
			return i18n.Error("aucune montre trouvée sur ce compte Garmin : utilise « device import » ou « device set »")
		}
		pick := 1
		if len(devices) > 1 {
			fmt.Println(i18n.T("Appareils du compte Garmin :"))
			for i, d := range devices {
				line := describe(deviceIdentity(d))
				if d.Primary {
					line += i18n.T(" : appareil d'entraînement principal")
				}
				fmt.Printf("  %d. %s\n", i+1, line)
			}
			answer, err := ask(a.ctx, i18n.T("Lequel imiter"), "1")
			if err != nil {
				return err
			}
			if pick, err = strconv.Atoi(answer); err != nil || pick < 1 || pick > len(devices) {
				return i18n.Errorf("choix invalide : un numéro de 1 à %d est attendu", len(devices))
			}
		}
		id = deviceIdentity(devices[pick-1])
	case "import":
		if len(args) != 2 {
			return i18n.Error("usage : mw2garmin device import FICHIER.fit")
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		info, err := fit.Inspect(data)
		if err != nil {
			return err
		}
		id = info.FileID
		if info.Creator != nil && info.Creator.Product != 0 {
			id = *info.Creator
		}
		if info.FileType != fit.FileTypeActivity || id.Manufacturer != fit.ManufacturerGarmin || id.Product == 0 {
			return i18n.Error("ce fichier n'est pas une activité enregistrée par un appareil Garmin")
		}
	case "set":
		fs := flag.NewFlagSet("device set", flag.ContinueOnError)
		product := fs.Uint("product", 0, i18n.T("numéro de produit Garmin"))
		software := fs.Float64("software", 0, i18n.T("version du logiciel, ex. 21.14"))
		if err := fs.Parse(args[1:]); err != nil {
			return errQuiet
		}
		var err error
		if id, err = garminIdentity(uint64(*product), *software); err != nil {
			return i18n.Error("usage : mw2garmin device set --product N [--software X.YY]")
		}
	default:
		return i18n.Errorf("sous-commande inconnue « %s » (show, detect, import, set)", args[0])
	}
	// Only model and versions are kept: the serial number of the watch is not read.
	if err := a.store.WriteJSON(store.FileProfile, id); err != nil {
		return err
	}
	fmt.Println(i18n.T("Profil enregistré :"), describe(id))
	return nil
}

func (a *app) config(args []string) error {
	usage := i18n.Error("usage : mw2garmin config mode [classic|import] | mw2garmin config lang [fr|en|auto]")
	if len(args) == 0 || len(args) > 2 {
		return usage
	}
	if args[0] == "lang" {
		if len(args) == 1 {
			fmt.Println(i18n.Lang())
			return nil
		}
		switch args[1] {
		case i18n.French, i18n.English:
			a.cfg.Language = args[1]
		case "auto":
			a.cfg.Language = ""
		default:
			return i18n.Errorf("langue inconnue « %s » (fr, en ou auto)", args[1])
		}
		if err := a.saveConfig(); err != nil {
			return err
		}
		i18n.Set(language())
		saved := a.cfg.Language
		if saved == "" {
			saved = "auto"
		}
		i18n.Printf("Langue enregistrée : %s\n", saved)
		if _, forced := i18n.Parse(os.Getenv("MW2GARMIN_LANG")); forced {
			i18n.Printf("La variable MW2GARMIN_LANG garde la priorité tant qu'elle est définie.\n")
		}
		return nil
	}
	if args[0] != "mode" {
		return usage
	}
	if len(args) == 1 {
		if mode, ok := garmin.ParseMode(a.cfg.UploadMode); ok {
			fmt.Println(mode)
		} else {
			fmt.Println(i18n.T("pas encore choisi"))
		}
		return nil
	}
	mode, ok := garmin.ParseMode(args[1])
	if !ok {
		return i18n.Errorf("mode inconnu « %s » (classic ou import)", args[1])
	}
	a.cfg.UploadMode = string(mode)
	if err := a.saveConfig(); err != nil {
		return err
	}
	fmt.Println(i18n.T("Mode d'envoi :"), mode)
	return nil
}

func inspect(args []string) error {
	if len(args) != 1 {
		return i18n.Error("usage : mw2garmin inspect FICHIER.fit")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	if data, err = mywhoosh.Unwrap(data); err != nil {
		return err
	}
	info, err := fit.Inspect(data)
	if err != nil {
		return err
	}
	i18n.Printf("Type de fichier : %d (4 = activité)\n", info.FileType)
	fmt.Println(i18n.T("file_id :"), describe(info.FileID))
	if info.Creator != nil {
		fmt.Println(i18n.T("Appareil créateur :"), describe(*info.Creator))
	} else {
		fmt.Println(i18n.T("Appareil créateur : aucun message device_info d'index 0"))
	}
	if !info.Start.IsZero() {
		i18n.Printf("Début : %s, durée %s\n", info.Start.Local().Format(i18n.T("02/01/2006 15:04:05")), info.Elapsed.Round(time.Second))
	}
	i18n.Printf("Sport %d / %d, %d session(s), %d point(s)\n", info.Sport, info.SubSport, info.Sessions, info.Records)
	avg := func(v int, unit string) string {
		if v < 0 {
			return i18n.T("absente")
		}
		return fmt.Sprintf("%d %s", v, unit)
	}
	i18n.Printf("Moyennes du résumé : FC %s, puissance %s, cadence %s\n",
		avg(info.AvgHeartRate, "bpm"), avg(info.AvgPower, "W"), avg(info.AvgCadence, i18n.T("tr/min")))
	return nil
}
