# Journal des versions

Les notes d'une version publiée sur GitHub sont la section correspondante de ce fichier.

## v0.3.0 (2026-12-05)

Première version publiée.

- Envoi à la demande des séances MyWhoosh vers Garmin Connect, depuis une fenêtre (`mw2garmin-gui`) ou en ligne de commande (`mw2garmin`).
- Seule l'identité de l'appareil est remplacée dans le fichier FIT, par celle d'un appareil Garmin : Garmin calcule alors l'effet d'entraînement et la charge.
- Mots de passe saisis à chaque connexion et jamais enregistrés ; double authentification Garmin conservée ; validation de l'ordinateur demandée par MyWhoosh prise en charge.
- Aucun envoi d'une séance que Garmin a déjà, aucun renvoi automatique, aucune suppression.
- Fichiers publiés : Windows x64 (fenêtre et ligne de commande) et macOS Apple Silicon. Le [README](https://github.com/cavanierc/mw2garmin#téléchargement) dit lequel prendre et comment le lancer.
