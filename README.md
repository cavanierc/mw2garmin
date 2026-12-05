# mw2garmin

Envoie à la demande les séances MyWhoosh vers Garmin Connect, en se connectant aux deux comptes
(aucun dossier local à surveiller). Le fichier FIT d'origine est conservé tel quel, sauf
l'identité de l'appareil, remplacée par celle d'un appareil Garmin pour que Garmin calcule
l'effet d'entraînement et la charge.

Deux formes, un même moteur : la ligne de commande (`mw2garmin`) et une fenêtre
(`mw2garmin-gui`, `mw2garmin-gui.exe` sous Windows) qui s'ouvre au double-clic.

![La fenêtre de mw2garmin](docs/fenetre.png)

## La fenêtre

1. **Montre Garmin à imiter** (au premier lancement) : numéro de produit et version du logiciel
   de ta montre. Les valeurs proposées sont celles d'une Forerunner 965.
2. **MyWhoosh** : e-mail et mot de passe, puis « Se connecter ». La première fois, MyWhoosh envoie
   un e-mail de validation de l'ordinateur : clique sur son lien, puis de nouveau sur « Se connecter ».
3. **Garmin Connect** : e-mail et mot de passe, puis le code de vérification reçu.
4. **Chercher les séances** : chaque séance MyWhoosh de la période est comparée à Garmin Connect.
   Rien n'est envoyé à cette étape.
5. **Envoyer** sur une séance, ou **Tout envoyer** (une confirmation est demandée).

Le journal en bas de la fenêtre reprend les messages de la ligne de commande ; son texte se
sélectionne et se copie.

## Ligne de commande

```
mw2garmin login mywhoosh      # mot de passe saisi au clavier, puis lien de validation reçu par e-mail
mw2garmin login garmin        # mot de passe saisi au clavier, puis code de vérification
mw2garmin device import activite-de-ma-montre.fit
mw2garmin sync --dry-run      # tout vérifier sans rien envoyer
mw2garmin sync                # alias : mwsync
```

`mw2garmin help` liste toutes les commandes. `MW2GARMIN_DEBUG=1` affiche les requêtes
(méthode, hôte, chemin, code HTTP ; jamais les en-têtes ni les contenus).

## Ce que l'outil garantit

- Les mots de passe ne sont lus qu'au clavier (sans écho dans le terminal, masqués dans la
  fenêtre) et ne sont écrits nulle part. Seuls les jetons de session sont mis en cache (fichiers
  lisibles par toi seul).
- La double authentification Garmin reste active : le code est demandé à chaque connexion.
- Une séance n'est jamais envoyée si Garmin a déjà une activité sur le même créneau (au moins
  une minute en commun). Si cette vérification échoue, rien n'est envoyé.
- Un envoi dont le résultat est inconnu (coupure réseau...) est noté avant de partir et n'est
  jamais rejoué automatiquement : il faut `sync --id ID --retry` (bouton « Renvoyer » dans la
  fenêtre, après confirmation), et Garmin est revérifié avant.
- Aucune requête de suppression n'existe dans le code, et l'outil ne parle pas à Strava.
- La seule modification faite sur Garmin est le nom de l'activité que l'outil vient de créer :
  elle reçoit le titre MyWhoosh. Une activité déjà présente n'est jamais renommée.
  `mw2garmin rename ID` refait ce renommage s'il a échoué.
- L'identifiant d'appareil MyWhoosh est créé une fois puis réutilisé : c'est lui que MyWhoosh
  valide par e-mail (« Device trust verification required »).

## Modes d'envoi

- `classic` : l'envoi habituel. Vérifié le 05/12/2026 sur une séance MyWhoosh de 29 min : Garmin
  l'attribue à un appareil Garmin et calcule effet d'entraînement et charge. Garmin peut
  retransmettre ces séances aux applis liées (Strava...).
- `import` : marqué comme import, que Garmin ne retransmet pas aux applis liées. Effet
  d'entraînement et charge non vérifiés dans ce mode.

En ligne de commande, le mode est demandé au premier envoi puis mémorisé
(`mw2garmin config mode classic|import`). La fenêtre utilise le mode mémorisé, `classic` à défaut.

Les fichiers MyWhoosh n'ont pas de message `device_info` : seuls `file_id.manufacturer` et
`file_id.product` changent. Leurs horodatages sont en UTC, et leur champ d'heure locale
(`activity.local_timestamp`) est invalide. Constaté le 05/12/2026 : Strava affiche l'heure UTC
telle quelle (11:04 pour une séance commencée à 12:04, heure de Paris), Garmin la convertit.

## Données locales

`~/Library/Application Support/mw2garmin` sur macOS, `%AppData%\mw2garmin` sur Windows :
`device-id`, `mywhoosh.json` et `garmin.json` (jetons), `profile.json` (modèle et version de
l'appareil imité, sans numéro de série), `config.json`, `history.json`, et `fit/` (fichier
d'origine et fichier envoyé de chaque séance).

## Mettre à jour

```
make install      # tests, compilation, copie de mw2garmin dans ~/.local/bin
make gui          # tests de la fenêtre, puis dist/mw2garmin-gui pour cette machine
make windows      # dist/mw2garmin.exe (ligne de commande) et dist/mw2garmin-gui.exe (fenêtre)
```

Les exécutables Windows se compilent depuis le Mac avec Go seul, sans compilateur C. `make gui`
demande les outils en ligne de commande d'Xcode sur macOS. `dist/mw2garmin-gui.exe` est le seul
exécutable versionné : après un `make windows`, le committer pour publier la nouvelle version.

Dépendances : `golang.org/x/term` et, pour la fenêtre seulement, `gioui.org`. Pour les mettre à
jour : `go get -u ./... && go mod tidy`, puis les trois commandes ci-dessus.
Les API MyWhoosh et Garmin utilisées ne sont pas officielles : si l'une change, c'est
`internal/mywhoosh` ou `internal/garmin` qu'il faut adapter.

La fenêtre a ses tests (`go test -tags gui .`), sans réseau. Deux variables les complètent :
`MW2GARMIN_GUI_SHOTS=dossier` y enregistre des captures de chaque étape, et
`MW2GARMIN_GUI_LIVE=1 go test -tags gui -run LiveSearch -v .` lance la recherche de la fenêtre
sur tes vrais comptes, en lecture seule.

## Windows

Télécharger [`dist/mw2garmin-gui.exe`](dist/mw2garmin-gui.exe) sur le PC et double-cliquer dessus :
aucune installation, aucune ligne de commande. L'exécutable n'est pas signé, Windows peut donc demander une confirmation au
premier lancement. Au 05/12/2026, cette version a été compilée et testée sur macOS (mêmes
sources), pas encore lancée sur un PC. Si la fenêtre ne s'ouvre pas, la cause est écrite dans
`%AppData%\mw2garmin\erreur-fenetre.txt`.

La ligne de commande existe aussi (`dist/mw2garmin.exe` après `make windows`, dans PowerShell) :

```
.\mw2garmin.exe device set --product 4315 --software 29.52
.\mw2garmin.exe login mywhoosh
.\mw2garmin.exe login garmin
.\mw2garmin.exe sync
```

Le PC a son propre identifiant d'appareil (nouvelle validation par e-mail) et son propre
historique ; la vérification côté Garmin empêche de renvoyer ce que le Mac a déjà envoyé.
