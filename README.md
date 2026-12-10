# mw2garmin

**English** · [Français](README.fr.md)

Sends your [MyWhoosh](https://www.mywhoosh.com) rides to Garmin Connect on demand, in a way that
lets Garmin compute training effect and training load.

The tool signs in to both accounts: there is no local folder to watch, so it can run on another
computer than the one MyWhoosh is installed on. The MyWhoosh FIT file is passed on unchanged, with
one exception: the identity of the device, replaced by that of a Garmin watch or bike computer.
Without it, Garmin stores the ride but computes neither training effect nor load.

It comes in two forms that share the same engine: a window, the application **MyWhoosh to
Garmin** (`mw2garmin-gui`), and a command line (`mw2garmin`). Both speak English and French.

![The mw2garmin window](docs/window.png)

Independent project, not affiliated with Garmin or MyWhoosh. It relies on unofficial APIs, which
may change or stop working without notice.

## Download

The files of the [latest release](https://github.com/cavanierc/mw2garmin/releases/latest):

| System | File | Contents |
|---|---|---|
| Windows (x64) | [mw2garmin-setup-windows-amd64.exe](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-setup-windows-amd64.exe) | the installer of the window: **MyWhoosh to Garmin** in the Start menu, for the current user, without administrator rights |
| Windows (x64) | [mw2garmin-gui-windows-amd64.exe](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-gui-windows-amd64.exe) | the window alone: double-click it, nothing to install |
| Windows (x64) | [mw2garmin-windows-amd64.exe](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-windows-amd64.exe) | the command line |
| macOS (Apple Silicon) | [mw2garmin-macos-arm64.dmg](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-macos-arm64.dmg) | the window as an application: open the file, then drag **MyWhoosh to Garmin** to Applications |
| macOS (Apple Silicon) | [mw2garmin-macos-arm64.tar.gz](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-macos-arm64.tar.gz) | for the Terminal: `mw2garmin` and `mw2garmin-gui` (the application is in it too) |
| Linux (x64) | [mw2garmin-linux-amd64.tar.gz](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-linux-amd64.tar.gz) | the command line |
| Linux (ARM64) | [mw2garmin-linux-arm64.tar.gz](https://github.com/cavanierc/mw2garmin/releases/latest/download/mw2garmin-linux-arm64.tar.gz) | the command line |
| all | [SHA256SUMS.txt](https://github.com/cavanierc/mw2garmin/releases/latest/download/SHA256SUMS.txt) | SHA-256 checksums of the files |
| all | [THIRD_PARTY_NOTICES.txt](https://github.com/cavanierc/mw2garmin/releases/latest/download/THIRD_PARTY_NOTICES.txt) | licenses of the software the programs contain (also in the archives) |

Nothing is signed with a Microsoft or an Apple developer certificate, so both systems ask for a
confirmation at the first launch. From version 0.4.0 on, each published file carries a build
provenance attestation, which shows that it was built from this repository by its GitHub
workflow: `gh attestation verify FILE --repo cavanierc/mw2garmin`, with the
[GitHub CLI](https://cli.github.com).

- **Windows**: a warning may show up at the first launch, of the installer as of the program, and
  ask for a confirmation. The installer puts the program in `%LocalAppData%\Programs\mw2garmin`;
  it is removed like any other application, from the Windows settings. If the window does not
  open, the reason is written to `%AppData%\mw2garmin\erreur-fenetre.txt`.
- **macOS**: open `mw2garmin-macos-arm64.dmg` and drag **MyWhoosh to Garmin** to the Applications
  folder. macOS refuses the first launch of an application Apple has not checked: once it has
  refused, allow it in System Settings → Privacy & Security with "Open Anyway", or run
  `xattr -dr com.apple.quarantine "/Applications/MyWhoosh to Garmin.app"`. The programs are built
  for macOS 13 and later.
  For the Terminal, extract the archive with `tar -xzf mw2garmin-macos-arm64.tar.gz`, then run
  `./mw2garmin` or `./mw2garmin-gui`. If macOS refuses to run a downloaded file:
  `xattr -d com.apple.quarantine mw2garmin mw2garmin-gui`.
- **Linux**: extract the archive with `tar -xzf mw2garmin-linux-amd64.tar.gz`, then run
  `./mw2garmin`. Command line only: no window is published for Linux. The program needs nothing
  installed; signing in and uploading have not been tried on Linux.
- **Other systems** (Intel Mac...): no published file, see
  [Building from source](#building-from-source).

## Using the window

1. **MyWhoosh**: email and password, then "Sign in". The first time, MyWhoosh sends an email to
   approve the computer: click its link, then "Sign in" again.
2. **Garmin Connect**: email and password, then the verification code if two-factor
   authentication is on.
3. **Garmin watch to imitate**, at the first launch: the watches of the Garmin account are
   listed, one click picks the one the rides should appear to come from (see
   [The imitated device](#the-imitated-device)).
4. **Find rides**: each MyWhoosh ride of the period is compared with Garmin Connect. Nothing is
   sent at this step. Once both accounts are signed in, this search also runs by itself when the
   window opens.
5. **Send** on one ride, or **Send all** after a confirmation.

The log at the bottom of the window details each operation; its text can be selected and copied.

When it opens, the window asks GitHub once which version is the latest and shows a button if a newer
one is published. That button downloads the new version from the GitHub release, checks it against
the SHA-256 checksums published with it, makes sure it starts on this computer, and only then
replaces the program and starts it again. Nothing is downloaded without that click, and the
environment variable `MW2GARMIN_NO_UPDATE_CHECK=1` turns the version request off. The checksum
catches a damaged or incomplete download; like a download by hand, it trusts the GitHub release
itself. For a build without a published file (Intel Mac...), the button opens the release page
instead.

The installed application updates itself the same way. On macOS it is replaced as a whole, which
it can only do from a folder it may write to: from the disk image, the button asks to drag the
application to Applications first.

## Using the command line

```
mw2garmin login mywhoosh      # password typed on the keyboard, then approval link received by email
mw2garmin login garmin        # password typed on the keyboard, then verification code
mw2garmin device detect       # takes model and software version from a watch of the Garmin account
mw2garmin sync --dry-run      # check everything, send nothing
mw2garmin sync                # send the rides of the last 7 days that Garmin does not have
```

`mw2garmin help` lists every command. `mw2garmin status --check` asks the servers whether the
sessions still answer and which version is the latest; `mw2garmin update` installs that version
over the running one, with the same check as the window. The variable `MW2GARMIN_DEBUG=1` prints
the requests (method, host, path, HTTP status; never headers or bodies).

## Language

Messages are in French when the system is in French, in English otherwise. To choose:

- in the window, the "English" / "Français" button at the top right;
- on the command line, `mw2garmin config lang fr`, `en`, or `auto` to follow the system again;
- for a single run, the environment variable `MW2GARMIN_LANG=fr` or `en`.

The choice is shared by the window and the command line.

## The imitated device

The profile holds a Garmin product number and, when known, a software version. The serial number
is never copied.

The simplest is to take them from the Garmin account: the window lists its watches once signed
in to Garmin Connect, and so does `mw2garmin device detect`. The primary training device comes
first, and devices that Garmin reports as unable to compute training effect are left out.

Without a suitable device on the account, two other ways:

```
mw2garmin device import activity.fit     # from an activity recorded by the device, exported
                                         # from Garmin Connect in its original format (FIT)
mw2garmin device set --product 4315 --software 29.52    # by hand (here a Forerunner 965)
```

`mw2garmin inspect activity.fit` shows the identity of a FIT file without saving anything. In
the window, the same two values can be typed under "Manual entry".

## What the tool guarantees

- Passwords are typed at each sign-in (no echo in the terminal, masked in the window) and are
  written nowhere. Only the session tokens are cached, in files readable by their owner alone.
- Garmin's two-factor authentication stays on: the code is asked for at each sign-in.
- A ride is never sent if Garmin already has an activity in the same time slot (at least one
  minute in common). If that check fails, nothing is sent.
- An upload whose outcome is unknown (network cut...) is recorded before it leaves and is never
  replayed automatically: it takes `sync --id ID --retry`, or the window's "Send again" button
  after a confirmation, and Garmin is checked again first.
- Nothing is ever deleted, and the tool does not talk to the services linked to Garmin
  (Strava...).
- The only change made on Garmin is the name of the activity the tool has just created: it gets
  the MyWhoosh title. An activity that was already there is never renamed. `mw2garmin rename ID`
  redoes that renaming if it failed.
- The MyWhoosh device identifier is created once and then reused: it is what MyWhoosh approves
  by email ("Device trust verification required").
- The tool does not try to get around Garmin's protections: a rate limit or a CAPTCHA is
  reported, not dodged.
- Apart from MyWhoosh (and the file storage its download links point to) and Garmin, the only
  server contacted is GitHub: for the latest version number and, when you ask for it, for the
  update itself.

## Upload modes

- `classic`: the usual upload. Verified in December 2026 on a real ride, with the profile of a
  Forerunner 965: Garmin attributes the ride to the device and computes training effect and
  load. Garmin may pass these rides on to linked applications (Strava...).
- `import`: marked as an import, which Garmin does not pass on to linked applications. Training
  effect and load have not been verified in this mode.

On the command line, the mode is asked for at the first upload and then remembered
(`mw2garmin config mode classic|import`). The window uses the remembered mode, `classic` by
default.

## Local data

`%AppData%\mw2garmin` on Windows, `~/Library/Application Support/mw2garmin` on macOS,
`~/.config/mw2garmin` on Linux (or the folder named by `MW2GARMIN_HOME`):

- `mywhoosh.json`, `garmin.json`: session tokens;
- `device-id`: device identifier presented to MyWhoosh;
- `profile.json`: imitated device;
- `config.json`: upload mode, language and email addresses of the two accounts;
- `history.json`: what was sent or found on Garmin;
- `fit/`: for each ride, the original file and the file sent.

Each computer has its own device identifier (hence its own approval by email) and its own
history; the check on Garmin's side prevents sending again what another computer already sent.

Removing the application leaves this folder in place.

## Good to know

- MyWhoosh files have no `device_info` message: only `file_id.manufacturer` and
  `file_id.product` are changed.
- Their timestamps are in UTC and their local time field (`activity.local_timestamp`) is
  invalid. Garmin Connect converts the time to the account's time zone; Strava has been seen
  showing the UTC time as is for the same ride.
- If Garmin blocks the direct sign-in, `mw2garmin login garmin --ticket` lets you sign in in
  your browser and hand the tool only the ticket obtained. This fallback has not been tried in
  real conditions.

## Building from source

[Go](https://go.dev/dl/) 1.26 or later is needed; the exact version used for the published
files is the `toolchain` line of `go.mod`.

```
make install      # tests, then mw2garmin in ~/.local/bin (PREFIX=... for another folder)
make vuln         # known vulnerabilities that the code can reach (govulncheck)
make gui          # window tests, then dist/mw2garmin-gui for this machine
make app          # macOS: the same, as the application dist/MyWhoosh to Garmin.app
make windows      # dist/mw2garmin.exe and dist/mw2garmin-gui.exe, built from any system
make release      # the files of a release, in dist/release (to run on macOS)
```

The command line is pure Go: `GOOS=linux GOARCH=arm64 go build .` and the like build it for
another system from any machine. The window relies on [Gio](https://gioui.org): on Windows it builds
without a C compiler, on macOS it needs Xcode's command line tools. It has not been tried on
Linux.

The icon and the version information of the Windows executables are drawn and written by
`tools/winres`, a small program with its own Go module: its dependencies are not those of the
executables. `tools/notices.sh` writes `THIRD_PARTY_NOTICES.txt` for a release, from the modules
actually compiled into the programs.

`tools/macapp.sh` wraps the window program into the macOS application and its disk image; the
application is signed ad hoc, without an Apple developer identity. `tools/installer.iss` is the
script of the Windows installer, for [Inno Setup](https://jrsoftware.org/isinfo.php): the GitHub
workflow compiles it on Windows, around the window program of the release.

The MyWhoosh and Garmin APIs used being unofficial, `internal/mywhoosh` or `internal/garmin` is
what needs adapting if one of them changes.

Messages are written in French in the code, and `internal/i18n/en.go` gives the English of each
one; a test fails when one is missing.

The tests call neither MyWhoosh nor Garmin (servers simulated locally). Two variables complete
those of the window (`go test -tags gui .`): `MW2GARMIN_GUI_SHOTS=folder` saves a screenshot of
each step there, and `MW2GARMIN_GUI_LIVE=1 go test -tags gui -run LiveSearch -v .` runs the
window's search on the accounts already signed in on the machine, read-only.
`MW2GARMIN_UPDATE_LIVE=1 go test -run LiveFetch -v .` downloads the program of the latest release
and checks it as an update would, without installing anything.

## Publishing a release

1. Update `version` in `main.go` and add the matching section to [CHANGELOG.md](CHANGELOG.md).
2. Commit, then `git tag -a vX.Y.Z -m "mw2garmin vX.Y.Z"` and `git push origin main vX.Y.Z`.

The tag triggers the build on GitHub (`.github/workflows/build.yml`): tests on macOS and on
Windows, executables, the Windows installer (installed and removed once on the build machine),
then publication of the release with the notes taken from `CHANGELOG.md`.

## License

[MIT](LICENSE). The published programs contain third-party software, whose licenses are in the
`THIRD_PARTY_NOTICES.txt` of each release.
