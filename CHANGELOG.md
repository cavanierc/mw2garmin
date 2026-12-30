# Changelog

The notes of a release published on GitHub are the matching section of this file.

## v0.5.1 (2026-12-30)

- The programs are built with Go 1.27.5. It fixes four vulnerabilities of Go's standard library that they could reach, in HTTP exchanges and in JSON decoding (GO-2026-7038, GO-2026-7049, GO-2026-7051, GO-2026-7052). What the programs do is unchanged.
- Updated dependencies: `golang.org/x/term` 0.49.0, `golang.org/x/sys` 0.51.0, `golang.org/x/image` 0.49.0, `golang.org/x/net` 0.65.0, `golang.org/x/text` 0.45.0, `github.com/godbus/dbus/v5` 5.2.4.

## v0.5.0 (2026-12-10)

- The window is now an application to install, called **MyWhoosh to Garmin**: a disk image for macOS (`mw2garmin-macos-arm64.dmg`, drag the application to Applications) and an installer for Windows (`mw2garmin-setup-windows-amd64.exe`: Start menu, uninstaller, current user only, no administrator rights). The files published so far remain.
- Neither is signed with an Apple or a Microsoft developer certificate: both systems still ask for a confirmation at the first launch. The [README](https://github.com/cavanierc/mw2garmin#download) says how to give it.
- The installed application updates itself from its button, like the bare program. On macOS it is replaced as a whole; started from the disk image, it asks to be dragged to Applications first.
- macOS: the programs are built for macOS 13 and later, whatever the macOS of the machine that builds them.

## v0.4.0 (2026-12-09)

- The watch to imitate is read from the Garmin account: the window lists the account's watches once signed in to Garmin Connect, and `mw2garmin device detect` does the same on the command line. Typing a product number by hand remains possible.
- English and French, in the window and on the command line. The language follows the system; it can be changed with the button at the top of the window, `mw2garmin config lang fr|en|auto`, or the `MW2GARMIN_LANG` variable.
- The window looks for the rides by itself when it opens, once both accounts are signed in. Nothing is sent without a confirmation, as before.
- The window tells when a newer version is published (one request to GitHub when it opens; `MW2GARMIN_NO_UPDATE_CHECK=1` turns it off) and installs it on request: the file is downloaded from the release, checked against its published SHA-256 checksum and run once to make sure it starts, and only then is the program replaced and started again. `mw2garmin update` does the same on the command line, and `mw2garmin status --check` shows the latest version.
- The Windows executables have an icon and version information.
- New published files: the command line for Linux, x64 and ARM64.
- The project is under the MIT license, and its README exists in [English](https://github.com/cavanierc/mw2garmin#readme) and in [French](https://github.com/cavanierc/mw2garmin/blob/main/README.fr.md).
- Build chain: pinned Go version and GitHub Actions, tests on macOS and Windows, vulnerability scan of the dependencies, and a build provenance attestation for the published files (`gh attestation verify FILE --repo cavanierc/mw2garmin`).
- The archives and the release include `THIRD_PARTY_NOTICES.txt`, the licenses of the software the programs contain.

## v0.3.0 (2026-12-05)

First published release.

- On-demand upload of MyWhoosh rides to Garmin Connect, from a window (`mw2garmin-gui`) or from the command line (`mw2garmin`).
- Only the identity of the device is replaced in the FIT file, by that of a Garmin device: Garmin then computes training effect and load.
- Passwords typed at each sign-in and never stored; Garmin's two-factor authentication kept; the approval of the computer asked for by MyWhoosh is handled.
- No upload of a ride Garmin already has, no automatic re-upload, no deletion.
- Published files: Windows x64 (window and command line) and macOS Apple Silicon. The [README](https://github.com/cavanierc/mw2garmin#download) says which one to take and how to run it.
