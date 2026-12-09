package main

import (
	"fmt"
	"strings"

	"mw2garmin/internal/i18n"
)

// Long texts are kept whole in both languages (xFR and xEN) rather than in
// the catalog of package i18n.

const usageFR = `mw2garmin %s : envoie tes séances MyWhoosh vers Garmin Connect.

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
  mw2garmin device detect            reprend modèle et version d'une montre de ton compte Garmin
  mw2garmin device import FICHIER.fit   les reprend d'une activité enregistrée par ta montre
  mw2garmin device set --product N [--software X.YY]
  mw2garmin config mode [classic|import]
  mw2garmin config lang [fr|en|auto] langue des messages (auto : celle du système)
  mw2garmin inspect FICHIER.fit      affiche l'identité et la durée d'un fichier FIT
  mw2garmin update [--yes]           installe la dernière version publiée à la place de celle-ci
  mw2garmin version

Fenêtre (mw2garmin-gui uniquement, où elle s'ouvre aussi sans argument) :
  mw2garmin-gui gui
`

const usageEN = `mw2garmin %s: sends your MyWhoosh rides to Garmin Connect.

Sign-in (you type your passwords yourself, they are never stored):
  mw2garmin login mywhoosh           opens a MyWhoosh session
  mw2garmin login garmin             opens a Garmin session (password + verification code)
  mw2garmin login garmin --ticket    fallback when Garmin blocks the direct sign-in
  mw2garmin logout mywhoosh|garmin|all

Sync:
  mw2garmin sync                     rides of the last 7 days that Garmin does not have
      --days N                       go back N days
      --id ID                        a single ride (ID shown by "list")
      --dry-run                      prepare and check everything, send nothing
      --yes                          do not ask for confirmation before sending
      --retry                        with --id: send again after an unconfirmed upload
      --mode classic|import          upload mode for this run
  mw2garmin list [--days N]          MyWhoosh rides and their state
  mw2garmin rename ID                gives an activity sent by the tool its MyWhoosh title again

Settings:
  mw2garmin status [--check]         sessions, profile, history (--check asks the servers)
  mw2garmin device show
  mw2garmin device detect            takes model and version from a watch of your Garmin account
  mw2garmin device import FILE.fit   takes them from an activity recorded by your watch
  mw2garmin device set --product N [--software X.YY]
  mw2garmin config mode [classic|import]
  mw2garmin config lang [fr|en|auto] language of the messages (auto: the system's)
  mw2garmin inspect FILE.fit         shows the identity and the duration of a FIT file
  mw2garmin update [--yes]           installs the latest published version over this one
  mw2garmin version

Window (mw2garmin-gui only, where it also opens without any argument):
  mw2garmin-gui gui
`

const blockedHelpFR = `
Garmin filtre parfois les connexions qui ne viennent pas de sa propre appli, et mw2garmin
ne cherche pas à contourner ce filtre. Deux possibilités :
  - réessayer plus tard (au moins une heure après un HTTP 429) ;
  - le mode de secours, où tu te connectes toi-même dans ton navigateur :
      mw2garmin login garmin --ticket`

const blockedHelpEN = `
Garmin sometimes filters sign-ins that do not come from its own app, and mw2garmin
does not try to get around that filter. Two options:
  - try again later (at least an hour after an HTTP 429);
  - the fallback mode, where you sign in yourself in your browser:
      mw2garmin login garmin --ticket`

func inLanguage(fr, en string) string {
	if i18n.Lang() == i18n.English {
		return en
	}
	return fr
}

func usage() string { return fmt.Sprintf(inLanguage(usageFR, usageEN), version) }

func blockedHelp() string { return inLanguage(blockedHelpFR, blockedHelpEN) }

// decimal writes a number with one decimal, with the comma French uses.
func decimal(v float64) string {
	s := fmt.Sprintf("%.1f", v)
	if i18n.Lang() == i18n.French {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}
