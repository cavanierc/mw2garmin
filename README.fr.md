# mw2garmin

[English](README.md) · **Français**

Envoie à la demande les séances [MyWhoosh](https://www.mywhoosh.com) vers Garmin Connect, de
façon que Garmin calcule l'effet d'entraînement et la charge d'entraînement.

L'outil se connecte aux deux comptes : il n'y a aucun dossier local à surveiller, il peut donc
tourner sur un autre ordinateur que celui où MyWhoosh est installé. Le fichier FIT de MyWhoosh
est transmis tel quel, à une exception près : l'identité de l'appareil, remplacée par celle d'une
montre ou d'un compteur Garmin. Sans cela, Garmin enregistre la séance mais ne calcule ni effet
d'entraînement ni charge.

Il existe sous deux formes qui partagent le même moteur : une fenêtre, l'application **MyWhoosh
to Garmin** (`mw2garmin-gui`), et une ligne de commande (`mw2garmin`). Les deux parlent français
et anglais.

![La fenêtre de mw2garmin](docs/fenetre.png)

Projet indépendant, sans lien avec Garmin ni MyWhoosh. Il s'appuie sur des API non officielles,
qui peuvent changer ou cesser de fonctionner sans préavis.

## Téléchargement

Les fichiers de la [dernière version](https://github.com/cavanierc/mw2garmin/releases/latest) :

| Système | Fichier | Contenu |
|---|---|---|
| Windows (x64) | [mw2garmin-setup-windows-amd64.exe](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-setup-windows-amd64.exe) | l'installateur de la fenêtre : **MyWhoosh to Garmin** dans le menu Démarrer, pour l'utilisateur courant, sans droits d'administrateur |
| Windows (x64) | [mw2garmin-gui-windows-amd64.exe](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-gui-windows-amd64.exe) | la fenêtre seule : un double-clic suffit, rien à installer |
| Windows (x64) | [mw2garmin-windows-amd64.exe](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-windows-amd64.exe) | la ligne de commande |
| macOS (Apple Silicon) | [mw2garmin-macos-arm64.dmg](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-macos-arm64.dmg) | la fenêtre sous forme d'application : ouvrir le fichier, puis glisser **MyWhoosh to Garmin** dans Applications |
| macOS (Apple Silicon) | [mw2garmin-macos-arm64.tar.gz](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-macos-arm64.tar.gz) | pour le Terminal : `mw2garmin` et `mw2garmin-gui` (l'application s'y trouve aussi) |
| Linux (x64) | [mw2garmin-linux-amd64.tar.gz](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-linux-amd64.tar.gz) | la ligne de commande |
| Linux (ARM64) | [mw2garmin-linux-arm64.tar.gz](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-linux-arm64.tar.gz) | la ligne de commande |
| tous | [SHA256SUMS.txt](https://github.com/cavanierc/mw2garmin/releases/latest/download/SHA256SUMS.txt) | empreintes SHA-256 des fichiers |
| tous | [THIRD_PARTY_NOTICES.txt](https://github.com/cavanierc/mw2garmin/releases/latest/download/THIRD_PARTY_NOTICES.txt) | licences des logiciels contenus dans les programmes (aussi dans les archives) |

Rien n'est signé avec un certificat de développeur Microsoft ou Apple : les deux systèmes
demandent donc une confirmation au premier lancement. À partir de la version 0.4.0, chaque fichier
publié porte une attestation de provenance, qui montre qu'il a été compilé depuis ce dépôt par son
workflow GitHub : `gh attestation verify FICHIER --repo cavanierc/mw2garmin`, avec la
[CLI GitHub](https://cli.github.com).

- **Windows** : un avertissement peut s'afficher au premier lancement, de l'installateur comme du
  programme, et demander une confirmation. L'installateur place le programme dans
  `%LocalAppData%\Programs\mw2garmin` ; il se désinstalle comme toute autre application, depuis
  les paramètres de Windows. Si la fenêtre ne s'ouvre pas, la cause est écrite dans
  `%AppData%\mw2garmin\erreur-fenetre.txt`.
- **macOS** : ouvrir `mw2garmin-macos-arm64.dmg` et glisser **MyWhoosh to Garmin** dans le dossier
  Applications. macOS refuse le premier lancement d'une application qu'Apple n'a pas contrôlée :
  après ce refus, l'autoriser dans Réglages Système → Confidentialité et sécurité avec « Ouvrir
  quand même », ou lancer `xattr -dr com.apple.quarantine "/Applications/MyWhoosh to Garmin.app"`.
  Les programmes sont compilés pour macOS 13 et suivants.
  Pour le Terminal, extraire l'archive avec `tar -xzf mw2garmin-macos-arm64.tar.gz`, puis lancer
  `./mw2garmin` ou `./mw2garmin-gui`. Si macOS refuse de lancer un fichier téléchargé :
  `xattr -d com.apple.quarantine mw2garmin mw2garmin-gui`.
- **Linux** : extraire l'archive avec `tar -xzf mw2garmin-linux-amd64.tar.gz`, puis lancer
  `./mw2garmin`. Ligne de commande seulement : aucune fenêtre n'est publiée pour Linux. Le
  programme ne demande rien d'installé ; la connexion aux comptes et l'envoi n'ont pas été
  essayés sous Linux.
- **Autres systèmes** (Mac Intel...) : pas de fichier publié, voir
  [Compiler depuis les sources](#compiler-depuis-les-sources).

## Utiliser la fenêtre

1. **MyWhoosh** : e-mail et mot de passe, puis « Se connecter ». La première fois, MyWhoosh envoie
   un e-mail pour valider l'ordinateur : cliquer sur son lien, puis de nouveau sur « Se connecter ».
2. **Garmin Connect** : e-mail et mot de passe, puis le code de vérification si la double
   authentification est activée.
3. **Montre Garmin à imiter**, au premier lancement : les montres du compte Garmin sont
   proposées, un clic choisit celle dont les séances doivent sembler provenir (voir
   [L'appareil imité](#lappareil-imité)).
4. **Chercher les séances** : chaque séance MyWhoosh de la période est comparée à Garmin Connect.
   Rien n'est envoyé à cette étape. Une fois les deux comptes connectés, cette recherche se lance
   aussi d'elle-même à l'ouverture de la fenêtre.
5. **Envoyer** sur une séance, ou **Tout envoyer** après confirmation.

Le journal, en bas de la fenêtre, détaille chaque opération ; son texte se sélectionne et se copie.

À l'ouverture, la fenêtre demande une fois à GitHub quelle est la dernière version et affiche un
bouton si une plus récente est publiée. Ce bouton télécharge la nouvelle version depuis la release
GitHub, la contrôle avec les empreintes SHA-256 publiées avec elle, vérifie qu'elle démarre sur cet
ordinateur, et seulement alors remplace le programme et le relance. Rien n'est téléchargé sans ce
clic, et la variable d'environnement `MW2GARMIN_NO_UPDATE_CHECK=1` supprime la requête de version.
L'empreinte détecte un téléchargement abîmé ou incomplet ; comme un téléchargement à la main, elle
fait confiance à la release GitHub elle-même. Pour une version compilée sans fichier publié (Mac
Intel...), le bouton ouvre la page de la release.

L'application installée se met à jour de la même façon. Sous macOS elle est remplacée en entier,
ce qu'elle ne peut faire que depuis un dossier où elle peut écrire : lancée depuis l'image disque,
le bouton demande de glisser d'abord l'application dans Applications.

## Utiliser la ligne de commande

```
mw2garmin login mywhoosh      # mot de passe saisi au clavier, puis lien de validation reçu par e-mail
mw2garmin login garmin        # mot de passe saisi au clavier, puis code de vérification
mw2garmin device detect       # reprend modèle et version du logiciel d'une montre du compte Garmin
mw2garmin sync --dry-run      # tout vérifier sans rien envoyer
mw2garmin sync                # envoyer les séances des 7 derniers jours absentes de Garmin
```

`mw2garmin help` liste toutes les commandes. `mw2garmin status --check` demande aux serveurs si
les sessions répondent encore et quelle est la dernière version ; `mw2garmin update` installe
cette version à la place de celle qui tourne, avec les mêmes contrôles que la fenêtre. La variable
`MW2GARMIN_DEBUG=1` affiche les requêtes (méthode, hôte, chemin, code HTTP ; jamais les en-têtes
ni les contenus).

## Langue

Les messages sont en français quand le système est en français, en anglais sinon. Pour choisir :

- dans la fenêtre, le bouton « English » / « Français » en haut à droite ;
- en ligne de commande, `mw2garmin config lang fr`, `en`, ou `auto` pour suivre de nouveau le
  système ;
- pour un seul lancement, la variable d'environnement `MW2GARMIN_LANG=fr` ou `en`.

Le choix est commun à la fenêtre et à la ligne de commande.

## L'appareil imité

Le profil contient un numéro de produit Garmin et, s'il est connu, une version de logiciel. Le
numéro de série n'est jamais copié.

Le plus simple est de les reprendre du compte Garmin : la fenêtre en liste les montres une fois
connectée à Garmin Connect, tout comme `mw2garmin device detect`. L'appareil d'entraînement
principal vient en premier, et les appareils que Garmin signale comme incapables de calculer
l'effet d'entraînement sont écartés.

Sans appareil adapté sur le compte, deux autres moyens :

```
mw2garmin device import activite.fit     # depuis une activité enregistrée par l'appareil, exportée
                                         # de Garmin Connect au format d'origine (FIT)
mw2garmin device set --product 4315 --software 29.52    # à la main (ici une Forerunner 965)
```

`mw2garmin inspect activite.fit` affiche l'identité d'un fichier FIT sans rien enregistrer. Dans
la fenêtre, ces deux valeurs se saisissent sous « Saisie manuelle ».

## Ce que l'outil garantit

- Les mots de passe sont saisis à chaque connexion (sans écho dans le terminal, masqués dans la
  fenêtre) et ne sont écrits nulle part. Seuls les jetons de session sont mis en cache, dans des
  fichiers lisibles par leur seul propriétaire.
- La double authentification Garmin reste active : le code est demandé à chaque connexion.
- Une séance n'est jamais envoyée si Garmin a déjà une activité sur le même créneau (au moins
  une minute en commun). Si cette vérification échoue, rien n'est envoyé.
- Un envoi dont le résultat est inconnu (coupure réseau...) est noté avant de partir et n'est
  jamais rejoué automatiquement : il faut `sync --id ID --retry`, ou le bouton « Renvoyer » de la
  fenêtre après confirmation, et Garmin est revérifié avant.
- Rien n'est jamais supprimé, et l'outil ne s'adresse pas aux services liés à Garmin (Strava...).
- La seule modification faite sur Garmin est le nom de l'activité que l'outil vient de créer :
  elle reçoit le titre MyWhoosh. Une activité déjà présente n'est jamais renommée.
  `mw2garmin rename ID` refait ce renommage s'il a échoué.
- L'identifiant d'appareil MyWhoosh est créé une fois puis réutilisé : c'est lui que MyWhoosh
  valide par e-mail (« Device trust verification required »).
- L'outil ne cherche pas à contourner les protections de Garmin : une limite de débit ou un
  CAPTCHA est signalé, pas esquivé.
- En dehors de MyWhoosh (et de l'hébergement de fichiers vers lequel pointent ses liens de
  téléchargement) et de Garmin, le seul serveur contacté est GitHub : pour le numéro de la
  dernière version et, sur demande, pour la mise à jour elle-même.

## Modes d'envoi

- `classic` : l'envoi habituel. Vérifié en décembre 2026 sur une séance réelle, avec le profil
  d'une Forerunner 965 : Garmin attribue la séance à l'appareil et calcule effet d'entraînement
  et charge. Garmin peut retransmettre ces séances aux applications liées (Strava...).
- `import` : marqué comme import, que Garmin ne retransmet pas aux applications liées. Effet
  d'entraînement et charge n'ont pas été vérifiés dans ce mode.

En ligne de commande, le mode est demandé au premier envoi puis mémorisé
(`mw2garmin config mode classic|import`). La fenêtre utilise le mode mémorisé, `classic` à défaut.

## Données locales

`%AppData%\mw2garmin` sous Windows, `~/Library/Application Support/mw2garmin` sous macOS,
`~/.config/mw2garmin` sous Linux (ou le dossier désigné par `MW2GARMIN_HOME`) :

- `mywhoosh.json`, `garmin.json` : jetons de session ;
- `device-id` : identifiant d'appareil présenté à MyWhoosh ;
- `profile.json` : appareil imité ;
- `config.json` : mode d'envoi, langue et adresses e-mail des deux comptes ;
- `history.json` : ce qui a été envoyé ou trouvé sur Garmin ;
- `fit/` : pour chaque séance, le fichier d'origine et le fichier envoyé.

Chaque ordinateur a son propre identifiant d'appareil (donc sa propre validation par e-mail) et
son propre historique ; la vérification côté Garmin empêche de renvoyer ce qu'un autre ordinateur
a déjà envoyé.

Supprimer l'application laisse ce dossier en place.

## Bon à savoir

- Les fichiers MyWhoosh n'ont pas de message `device_info` : seuls `file_id.manufacturer` et
  `file_id.product` sont modifiés.
- Leurs horodatages sont en UTC et leur champ d'heure locale (`activity.local_timestamp`) est
  invalide. Garmin Connect convertit l'heure dans le fuseau du compte ; Strava a été vu afficher
  l'heure UTC telle quelle pour la même séance.
- Si Garmin bloque la connexion directe, `mw2garmin login garmin --ticket` permet de se connecter
  dans son navigateur et de ne donner à l'outil que le ticket obtenu. Ce mode de secours n'a pas
  été essayé en conditions réelles.

## Compiler depuis les sources

Il faut [Go](https://go.dev/dl/) 1.26 ou plus récent ; la version exacte utilisée pour les
fichiers publiés est la ligne `toolchain` de `go.mod`.

```
make install      # tests, puis mw2garmin dans ~/.local/bin (PREFIX=... pour un autre dossier)
make vuln         # vulnérabilités connues que le code peut atteindre (govulncheck)
make gui          # tests de la fenêtre, puis dist/mw2garmin-gui pour la machine courante
make app          # macOS : la même, sous forme d'application dist/MyWhoosh to Garmin.app
make windows      # dist/mw2garmin.exe et dist/mw2garmin-gui.exe, compilés depuis n'importe quel système
make release      # les fichiers d'une version, dans dist/release (à lancer sous macOS)
```

La ligne de commande est en Go pur : `GOOS=linux GOARCH=arm64 go build .` et ses variantes la
compilent pour un autre système depuis n'importe quelle machine. La fenêtre repose sur
[Gio](https://gioui.org) : sous Windows elle se compile sans compilateur C, sous macOS elle demande
les outils en ligne de commande d'Xcode. Elle n'a pas été essayée sous Linux.

L'icône et les informations de version des exécutables Windows sont dessinées et écrites par
`tools/winres`, un petit programme qui a son propre module Go : ses dépendances ne sont pas
celles des exécutables. `tools/notices.sh` écrit `THIRD_PARTY_NOTICES.txt` pour une release, à
partir des modules réellement compilés dans les programmes.

`tools/macapp.sh` emballe le programme de la fenêtre dans l'application macOS et son image
disque ; l'application est signée ad hoc, sans identité de développeur Apple.
`tools/installer.iss` est le script de l'installateur Windows, pour
[Inno Setup](https://jrsoftware.org/isinfo.php) : le workflow GitHub le compile sous Windows,
autour du programme de la fenêtre de la release.

Les API MyWhoosh et Garmin utilisées n'étant pas officielles, c'est `internal/mywhoosh` ou
`internal/garmin` qu'il faut adapter si l'une d'elles change.

Les messages sont écrits en français dans le code, et `internal/i18n/en.go` donne l'anglais de
chacun ; un test échoue s'il en manque un.

Les tests n'appellent ni MyWhoosh ni Garmin (serveurs simulés en local). Deux variables
complètent ceux de la fenêtre (`go test -tags gui .`) : `MW2GARMIN_GUI_SHOTS=dossier` y enregistre
une capture de chaque étape, et `MW2GARMIN_GUI_LIVE=1 go test -tags gui -run LiveSearch -v .`
lance la recherche de la fenêtre sur les comptes déjà connectés de la machine, en lecture seule.
`MW2GARMIN_UPDATE_LIVE=1 go test -run LiveFetch -v .` télécharge le programme de la dernière
release et le contrôle comme le ferait une mise à jour, sans rien installer.

## Publier une version

1. Mettre à jour `version` dans `main.go` et ajouter la section correspondante dans
   [CHANGELOG.md](CHANGELOG.md).
2. Committer, puis `git tag -a vX.Y.Z -m "mw2garmin vX.Y.Z"` et `git push origin main vX.Y.Z`.

Le tag déclenche la compilation sur GitHub (`.github/workflows/build.yml`) : tests sous macOS et
sous Windows, exécutables, installateur Windows (installé puis désinstallé une fois sur la machine
de compilation), puis publication de la version avec les notes extraites de `CHANGELOG.md`.

## Licence

[MIT](LICENSE). Les programmes publiés contiennent des logiciels tiers, dont les licences sont
dans le `THIRD_PARTY_NOTICES.txt` de chaque release.
