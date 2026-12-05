// mw2garmin copies MyWhoosh rides to Garmin Connect, on demand.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"time"

	"mw2garmin/internal/fit"
	"mw2garmin/internal/garmin"
	"mw2garmin/internal/jwt"
	"mw2garmin/internal/mywhoosh"
	"mw2garmin/internal/store"
	"mw2garmin/internal/syncer"
)

const version = "0.3.0"

const usage = `mw2garmin ` + version + ` : envoie tes séances MyWhoosh vers Garmin Connect.

Connexion (tu saisis toi-même tes mots de passe, ils ne sont jamais enregistrés) :
  mw2garmin login mywhoosh           ouvre une session MyWhoosh
  mw2garmin login garmin             ouvre une session Garmin (mot de passe + code de vérification)
  mw2garmin login garmin --ticket    secours si Garmin bloque la connexion directe
  mw2garmin logout mywhoosh|garmin|all

Synchro :
  mw2garmin sync                     séances des 7 derniers jours absentes de Garmin
      --days N                       remonter N jours en arrière
      --id ID                        une seule séance (ID affiché par « list »)
      --dry-run                      tout préparer et vérifier, sans rien envoyer
      --yes                          ne pas demander de confirmation avant l'envoi
      --retry                        avec --id : renvoyer après un envoi resté sans confirmation
      --mode classic|import          mode d'envoi pour cette fois
  mw2garmin list [--days N]          séances MyWhoosh et leur état
  mw2garmin rename ID                redonne son titre MyWhoosh à une activité envoyée par l'outil

Réglages :
  mw2garmin status [--check]         sessions, profil, historique (--check interroge les serveurs)
  mw2garmin device show
  mw2garmin device import FICHIER.fit   reprend modèle et version d'une activité de ta montre
  mw2garmin device set --product N [--software X.YY]
  mw2garmin config mode [classic|import]
  mw2garmin inspect FICHIER.fit      affiche l'identité et la durée d'un fichier FIT
  mw2garmin version

Fenêtre (mw2garmin-gui uniquement, où elle s'ouvre aussi sans argument) :
  mw2garmin-gui gui
`

// errQuiet ends the program with a failure status without another message.
var errQuiet = errors.New("")

type config struct {
	UploadMode    string `json:"upload_mode,omitempty"`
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
			fmt.Fprintln(os.Stderr, "Erreur :", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		if hasGUI {
			return runGUI()
		}
		fmt.Print(usage)
		return nil
	}
	switch args[0] {
	case "gui":
		return runGUI()
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "version", "--version":
		fmt.Println("mw2garmin", version)
		return nil
	case "inspect":
		return inspect(args[1:])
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
	return fmt.Errorf("commande inconnue « %s » (mw2garmin help pour la liste)", args[0])
}

func (a *app) saveConfig() error { return a.store.WriteJSON(store.FileConfig, a.cfg) }

// debugTransport prints each request's method, host, path and status. Never
// headers, bodies or query strings, which carry tokens and signatures.
type debugTransport struct{ next http.RoundTripper }

func (d debugTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := d.next.RoundTrip(r)
	status := "erreur"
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
		return errors.New("précise le compte : mw2garmin login mywhoosh | mw2garmin login garmin")
	}
	switch args[0] {
	case "mywhoosh":
		return a.loginMyWhoosh()
	case "garmin":
		fs := flag.NewFlagSet("login garmin", flag.ContinueOnError)
		ticket := fs.Bool("ticket", false, "coller un ticket obtenu dans le navigateur")
		if err := fs.Parse(args[1:]); err != nil {
			return errQuiet
		}
		return a.loginGarmin(*ticket)
	}
	return fmt.Errorf("compte inconnu « %s » (mywhoosh ou garmin)", args[0])
}

func (a *app) loginMyWhoosh() error {
	c, err := a.myWhoosh()
	if err != nil {
		return err
	}
	email, err := ask(a.ctx, "E-mail MyWhoosh", a.cfg.MyWhooshEmail)
	if err != nil {
		return err
	}
	password, err := askSecret("Mot de passe MyWhoosh (saisie masquée) : ")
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
		fmt.Println("MyWhoosh demande de valider cet appareil avant d'ouvrir la session.")
		fmt.Println("Ouvre l'e-mail que MyWhoosh vient d'envoyer à cette adresse et clique sur le lien de")
		fmt.Println("vérification (il mène à event.mywhoosh.com/verify-device). Reviens ensuite ici.")
		if _, err := ask(a.ctx, "Appuie sur Entrée une fois le lien validé (Ctrl-C pour abandonner)", ""); err != nil {
			return err
		}
	}
	a.cfg.MyWhooshEmail = email
	if err := a.saveConfig(); err != nil {
		return err
	}
	fmt.Println("Connecté à MyWhoosh. Seuls les jetons de session sont enregistrés, pas le mot de passe.")
	return nil
}

const blockedHelp = `
Garmin filtre parfois les connexions qui ne viennent pas de sa propre appli, et mw2garmin
ne cherche pas à contourner ce filtre. Deux possibilités :
  - réessayer plus tard (au moins une heure après un HTTP 429) ;
  - le mode de secours, où tu te connectes toi-même dans ton navigateur :
      mw2garmin login garmin --ticket`

func (a *app) loginGarmin(useTicket bool) error {
	c, err := a.garmin()
	if err != nil {
		return err
	}
	if useTicket {
		fmt.Println("Mode de secours (non testé en conditions réelles) : tu te connectes sur la page Garmin,")
		fmt.Println("l'outil ne reçoit que le ticket de connexion.")
		fmt.Println("  1. Ouvre un nouvel onglet, puis les outils de développement du navigateur, onglet Réseau.")
		fmt.Println("  2. Va sur :", c.SignInURL())
		fmt.Println("  3. Connecte-toi (mot de passe, puis code de vérification).")
		fmt.Println("  4. Dans l'onglet Réseau, ouvre la réponse de la requête « login » (ou « verifyCode » si un")
		fmt.Println("     code a été demandé) et copie la valeur de \"serviceTicketId\" (elle commence par ST-).")
		fmt.Println("Le ticket ne sert qu'une fois et expire vite : colle-le sans attendre.")
		ticket, err := ask(a.ctx, "Ticket", "")
		if err != nil {
			return err
		}
		if err := c.ExchangeTicket(a.ctx, strings.Trim(ticket, `"' `)); err != nil {
			return err
		}
		return a.garminConnected(c)
	}

	email, err := ask(a.ctx, "E-mail Garmin", a.cfg.GarminEmail)
	if err != nil {
		return err
	}
	session, err := c.Begin(a.ctx)
	if err != nil {
		return garminHint(err)
	}
	password, err := askSecret("Mot de passe Garmin (saisie masquée) : ")
	if err != nil {
		return err
	}
	needCode, err := session.Submit(a.ctx, email, password)
	if err != nil {
		return garminHint(err)
	}
	for attempt := 1; needCode; attempt++ {
		code, err := ask(a.ctx, fmt.Sprintf("Code de vérification Garmin (envoyé par %s)", session.MFAMethod), "")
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
		fmt.Println(err.Error() + " Réessaie.")
	}
	a.cfg.GarminEmail = email
	if err := a.saveConfig(); err != nil {
		return err
	}
	return a.garminConnected(c)
}

func garminHint(err error) error {
	if errors.Is(err, garmin.ErrBlocked) {
		return fmt.Errorf("%w%s", err, blockedHelp)
	}
	return err
}

func (a *app) garminConnected(c *garmin.Client) error {
	name, err := c.DisplayName(a.ctx)
	if err != nil {
		return fmt.Errorf("jetons obtenus, mais la session ne répond pas : %w", err)
	}
	fmt.Printf("Connecté à Garmin Connect (%s). Seuls les jetons de session sont enregistrés, pas le mot de passe.\n", name)
	return nil
}

func (a *app) logout(args []string) error {
	if len(args) != 1 {
		return errors.New("précise le compte : mw2garmin logout mywhoosh|garmin|all")
	}
	files := map[string][]string{
		"mywhoosh": {store.FileMyWhoosh},
		"garmin":   {store.FileGarmin},
		"all":      {store.FileMyWhoosh, store.FileGarmin},
	}[args[0]]
	if files == nil {
		return fmt.Errorf("compte inconnu « %s »", args[0])
	}
	for _, f := range files {
		if err := a.store.Remove(f); err != nil {
			return err
		}
	}
	fmt.Println("Jetons locaux supprimés.")
	return nil
}

// ---- status / list ----

func until(token string) string {
	exp, ok := jwt.Expiry(token)
	if !ok {
		return "durée inconnue"
	}
	if time.Until(exp) <= 0 {
		return "expiré le " + exp.Local().Format("02/01/2006 15:04")
	}
	return "valable jusqu'au " + exp.Local().Format("02/01/2006 15:04")
}

func (a *app) status(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	check := fs.Bool("check", false, "interroger les serveurs")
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
	fmt.Println("Dossier de données :", a.store.Dir)
	fmt.Println("Identifiant d'appareil MyWhoosh :", mw.DeviceID)

	if mw.Tokens.AccessToken == "" {
		fmt.Println("MyWhoosh : aucune session (mw2garmin login mywhoosh)")
	} else {
		fmt.Printf("MyWhoosh : session enregistrée, jeton %s", until(mw.Tokens.AccessToken))
		if mw.Tokens.RefreshToken != "" {
			fmt.Printf(", renouvellement %s", until(mw.Tokens.RefreshToken))
		}
		fmt.Println()
		if *check {
			if _, err := mw.Rides(a.ctx, time.Now()); err != nil {
				fmt.Println("  ✗", err)
			} else {
				fmt.Println("  ✓ la session répond")
			}
		}
	}
	if gc.Tokens.Access == "" {
		fmt.Println("Garmin   : aucune session (mw2garmin login garmin)")
	} else {
		fmt.Printf("Garmin   : session enregistrée, jeton %s (renouvelé automatiquement)\n", until(gc.Tokens.Access))
		if *check {
			if name, err := gc.DisplayName(a.ctx); err != nil {
				fmt.Println("  ✗", err)
			} else {
				fmt.Println("  ✓ la session répond, compte", name)
			}
		}
	}

	var id fit.Identity
	if found, err := a.store.ReadJSON(store.FileProfile, &id); err != nil {
		return err
	} else if found {
		fmt.Println("Profil d'appareil :", describe(id))
	} else {
		fmt.Println("Profil d'appareil : aucun (mw2garmin device import FICHIER.fit)")
	}
	if mode, ok := garmin.ParseMode(a.cfg.UploadMode); ok {
		fmt.Println("Mode d'envoi :", mode)
	} else {
		fmt.Println("Mode d'envoi : pas encore choisi (demandé au premier envoi)")
	}
	hist, err := a.store.LoadHistory()
	if err != nil {
		return err
	}
	counts := map[string]int{}
	for _, e := range hist.Rides {
		counts[e.Status]++
	}
	fmt.Printf("Historique : %d envoyée(s), %d déjà présente(s) sur Garmin, %d sans confirmation, %d refusée(s)\n",
		counts[store.StatusUploaded], counts[store.StatusPresent], counts[store.StatusSending], counts[store.StatusRejected])
	return nil
}

var statusText = map[string]string{
	store.StatusUploaded: "envoyée",
	store.StatusPresent:  "déjà sur Garmin",
	store.StatusSending:  "envoi sans confirmation",
	store.StatusRejected: "refusée par Garmin",
}

func (a *app) list(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	days := fs.Int("days", 30, "nombre de jours")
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
		fmt.Printf("Aucune séance MyWhoosh sur les %d derniers jours.\n", *days)
		return nil
	}
	sort.SliceStable(rides, func(i, j int) bool { return rides[i].Start.After(rides[j].Start) })
	for _, r := range rides {
		state := "à synchroniser"
		if e := hist.Rides[r.ID]; e != nil {
			state = statusText[e.Status]
			if e.GarminID > 0 {
				state += fmt.Sprintf(" (activité %d)", e.GarminID)
			}
		}
		if r.FileRef == nil {
			state = "pas de fichier"
		}
		fmt.Printf("%s  %8s  %5.1f km  %-32s  %s  [%s]\n",
			r.Start.Local().Format("02/01/2006 15:04"), r.Duration.Round(time.Second), r.DistanceKm, r.Name(), state, r.ID)
	}
	return nil
}

// rename sets the MyWhoosh title on the Garmin activity the tool created for a ride.
func (a *app) rename(args []string) error {
	if len(args) != 1 {
		return errors.New("usage : mw2garmin rename ID (l'ID de séance affiché par « list »)")
	}
	hist, err := a.store.LoadHistory()
	if err != nil {
		return err
	}
	entry := hist.Rides[args[0]]
	if entry == nil || entry.Status != store.StatusUploaded || entry.GarminID <= 0 {
		return errors.New("seules les activités créées par l'outil peuvent être renommées, et celle-ci n'en fait pas partie")
	}
	if entry.Title == "" {
		return errors.New("cette séance n'a pas de titre sur MyWhoosh")
	}
	gc, err := a.garmin()
	if err != nil {
		return err
	}
	if err := gc.Rename(a.ctx, entry.GarminID, entry.Title); err != nil {
		return err
	}
	fmt.Printf("Activité Garmin %d renommée « %s ».\n", entry.GarminID, entry.Title)
	return nil
}

// ---- sync ----

func (a *app) chooseMode() (garmin.Mode, error) {
	fmt.Println()
	fmt.Println("Premier envoi : choisis comment remettre les fichiers à Garmin Connect.")
	fmt.Println("  1) classic : l'envoi habituel des outils de ce genre. Garmin traite la séance comme venant")
	fmt.Println("     d'un appareil et peut donc la retransmettre aux applis liées (Strava...).")
	fmt.Println("  2) import  : l'envoi est marqué comme un import, que Garmin ne retransmet pas aux applis")
	fmt.Println("     liées. Non vérifié : que l'effet d'entraînement et la charge soient calculés dans ce mode.")
	fmt.Println("Le choix est mémorisé (mw2garmin config mode pour le changer).")
	for {
		answer, err := ask(a.ctx, "Mode [1/2]", "")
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
	days := fs.Int("days", 7, "nombre de jours")
	rideID := fs.String("id", "", "une seule séance")
	dryRun := fs.Bool("dry-run", false, "ne rien envoyer")
	yes := fs.Bool("yes", false, "sans confirmation")
	retry := fs.Bool("retry", false, "renvoyer après un envoi non confirmé")
	modeFlag := fs.String("mode", "", "classic ou import")
	if err := fs.Parse(args); err != nil {
		return errQuiet
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("argument inattendu « %s »", fs.Arg(0))
	}
	if *retry && *rideID == "" {
		return errors.New("--retry s'utilise avec --id, pour une séance précise")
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
		return errors.New("aucun profil d'appareil Garmin : lance « mw2garmin device import FICHIER.fit » avec une activité de ta montre")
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
			return fmt.Errorf("mode inconnu « %s » (classic ou import)", *modeFlag)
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
		answer, aerr := ask(a.ctx, fmt.Sprintf("Envoyer %d séance(s) vers Garmin Connect en mode %s ? [o/N]", count, s.Mode), "")
		if aerr != nil {
			return false
		}
		switch strings.ToLower(answer) {
		case "o", "oui", "y", "yes":
			return true
		}
		return false
	}

	fmt.Printf("Profil : %s. Recherche des séances MyWhoosh des %d derniers jours...\n", describe(id), *days)
	sum, runErr := s.Run(a.ctx, syncer.Options{
		Since: time.Now().AddDate(0, 0, -*days), RideID: *rideID, DryRun: *dryRun, Retry: *retry,
	})
	if err != nil { // from the mode prompt
		return err
	}
	if runErr != nil {
		return runErr
	}
	fmt.Printf("Bilan : %d envoyée(s), %d déjà sur Garmin, %d déjà traitée(s), %d sans confirmation, %d en échec.\n",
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
		return fit.Identity{}, errors.New("numéro de produit Garmin invalide")
	}
	id := fit.Identity{Manufacturer: fit.ManufacturerGarmin, Product: uint16(product)}
	if software > 0 && software < 655 {
		v := uint16(math.Round(software * 100))
		id.SoftwareVersion = &v
	}
	return id, nil
}

func describe(id fit.Identity) string {
	name := id.ProductName
	if name == "" && id.Manufacturer == fit.ManufacturerGarmin {
		name = productNames[id.Product]
	}
	out := fmt.Sprintf("fabricant %d, produit %d", id.Manufacturer, id.Product)
	if id.Manufacturer == fit.ManufacturerGarmin {
		out = fmt.Sprintf("Garmin, produit %d", id.Product)
	}
	if name != "" {
		out += " (" + name + ")"
	}
	if id.SoftwareVersion != nil {
		out += fmt.Sprintf(", logiciel %d.%02d", *id.SoftwareVersion/100, *id.SoftwareVersion%100)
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
			fmt.Println("Aucun profil d'appareil (mw2garmin device import FICHIER.fit).")
			return nil
		}
		fmt.Println(describe(id))
		return nil
	case "import":
		if len(args) != 2 {
			return errors.New("usage : mw2garmin device import FICHIER.fit")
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
			return errors.New("ce fichier n'est pas une activité enregistrée par un appareil Garmin")
		}
	case "set":
		fs := flag.NewFlagSet("device set", flag.ContinueOnError)
		product := fs.Uint("product", 0, "numéro de produit Garmin")
		software := fs.Float64("software", 0, "version du logiciel, ex. 21.14")
		if err := fs.Parse(args[1:]); err != nil {
			return errQuiet
		}
		var err error
		if id, err = garminIdentity(uint64(*product), *software); err != nil {
			return errors.New("usage : mw2garmin device set --product N [--software X.YY]")
		}
	default:
		return fmt.Errorf("sous-commande inconnue « %s » (show, import, set)", args[0])
	}
	// Only model and versions are kept: the serial number of the watch is not read.
	if err := a.store.WriteJSON(store.FileProfile, id); err != nil {
		return err
	}
	fmt.Println("Profil enregistré :", describe(id))
	return nil
}

func (a *app) config(args []string) error {
	if len(args) == 0 || args[0] != "mode" || len(args) > 2 {
		return errors.New("usage : mw2garmin config mode [classic|import]")
	}
	if len(args) == 1 {
		if mode, ok := garmin.ParseMode(a.cfg.UploadMode); ok {
			fmt.Println(mode)
		} else {
			fmt.Println("pas encore choisi")
		}
		return nil
	}
	mode, ok := garmin.ParseMode(args[1])
	if !ok {
		return fmt.Errorf("mode inconnu « %s » (classic ou import)", args[1])
	}
	a.cfg.UploadMode = string(mode)
	if err := a.saveConfig(); err != nil {
		return err
	}
	fmt.Println("Mode d'envoi :", mode)
	return nil
}

func inspect(args []string) error {
	if len(args) != 1 {
		return errors.New("usage : mw2garmin inspect FICHIER.fit")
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
	fmt.Printf("Type de fichier : %d (4 = activité)\n", info.FileType)
	fmt.Println("file_id :", describe(info.FileID))
	if info.Creator != nil {
		fmt.Println("Appareil créateur :", describe(*info.Creator))
	} else {
		fmt.Println("Appareil créateur : aucun message device_info d'index 0")
	}
	if !info.Start.IsZero() {
		fmt.Printf("Début : %s, durée %s\n", info.Start.Local().Format("02/01/2006 15:04:05"), info.Elapsed.Round(time.Second))
	}
	fmt.Printf("Sport %d / %d, %d session(s), %d point(s)\n", info.Sport, info.SubSport, info.Sessions, info.Records)
	avg := func(v int, unit string) string {
		if v < 0 {
			return "absente"
		}
		return fmt.Sprintf("%d %s", v, unit)
	}
	fmt.Printf("Moyennes du résumé : FC %s, puissance %s, cadence %s\n",
		avg(info.AvgHeartRate, "bpm"), avg(info.AvgPower, "W"), avg(info.AvgCadence, "tr/min"))
	return nil
}
