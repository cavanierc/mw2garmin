; Windows installer of mw2garmin, for Inno Setup 6. Once the release files are
; in dist\release and the icon in dist\mw2garmin.ico (tools\winres -ico):
;   iscc tools\installer.iss
; writes dist\installer\mw2garmin-setup-windows-amd64.exe

; What the installed program is called on screen: appName in main.go
#define Name "MyWhoosh to Garmin"
#define Root AddBackslash(SourcePath) + ".."
#define Program Root + "\dist\release\mw2garmin-gui-windows-amd64.exe"
#define Version GetVersionNumbersString(Program)
#if Version == ""
#error The window program is missing or carries no version: build the release files first
#endif

[Setup]
AppId={{8DF0E41B-EE0C-4FFA-9DE9-EA4460A30794}
AppName={#Name}
; No version: the program updates itself, and Windows would go on showing this one.
AppVerName={#Name}
AppPublisherURL=https://github.com/cavanierc/mw2garmin
AppSupportURL=https://github.com/cavanierc/mw2garmin/issues
AppUpdatesURL=https://github.com/cavanierc/mw2garmin/releases
; For the current user only: no administrator rights to install, and the
; program can replace itself when it updates.
PrivilegesRequired=lowest
DefaultDirName={autopf}\mw2garmin
DisableDirPage=yes
DisableProgramGroupPage=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
ShowLanguageDialog=no
WizardStyle=modern
SetupIconFile={#Root}\dist\mw2garmin.ico
UninstallDisplayIcon={app}\mw2garmin.exe
OutputDir={#Root}\dist\installer
OutputBaseFilename=mw2garmin-setup-windows-amd64
VersionInfoVersion={#Version}
VersionInfoProductName={#Name}
VersionInfoDescription={#Name} Setup
Compression=lzma2
SolidCompression=yes

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"
Name: "fr"; MessagesFile: "compiler:Languages\French.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#Program}"; DestDir: "{app}"; DestName: "mw2garmin.exe"; Flags: ignoreversion
Source: "{#Root}\dist\release\THIRD_PARTY_NOTICES.txt"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\{#Name}"; Filename: "{app}\mw2garmin.exe"
Name: "{autodesktop}\{#Name}"; Filename: "{app}\mw2garmin.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\mw2garmin.exe"; Description: "{cm:LaunchProgram,{#Name}}"; Flags: nowait postinstall skipifsilent

[UninstallDelete]
; what an update of the program by itself may leave
Type: files; Name: "{app}\mw2garmin.exe.old"
Type: files; Name: "{app}\.mw2garmin-*.exe"
