; VibeSync Windows Installer (Inno Setup 6) — Phase U2
; Per-user default install requires no admin UAC; users choosing all-users receive standard Windows UAC.
; Upgrades preserve %LOCALAPPDATA%\VibeSync\ (512 MiB movie compat cache, update metadata, and preferences).

#ifndef AppVersion
  #define AppVersion "0.1.0"
#endif
#ifndef SourceDir
  #define SourceDir "..\..\bin\installer-stage"
#endif
#ifndef OutputDir
  #define OutputDir "..\..\bin\installer"
#endif
#ifndef OutputBaseFilename
  #define OutputBaseFilename "VibeSync-Setup-" + AppVersion + "-windows-amd64"
#endif

[Setup]
; Stable AppId ensures future versions upgrade cleanly in place without duplicate entries.
AppId={{8D6E4B7C-93F1-4D89-B2E5-6A7C1D42E901}
AppName=VibeSync
AppVersion={#AppVersion}
AppPublisher=VibeSync
DefaultDirName={autopf}\VibeSync
DefaultGroupName=VibeSync
OutputDir={#OutputDir}
OutputBaseFilename={#OutputBaseFilename}
Compression=lzma2/normal
SolidCompression=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
CloseApplications=yes
RestartApplications=no
WizardStyle=modern
DisableProgramGroupPage=yes
UninstallDisplayIcon={app}\VibeSync.exe
VersionInfoVersion={#AppVersion}.0

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; GroupDescription: "Shortcuts:"
Name: "systemaconsent"; Description: "Allow future System A room-host movie delivery (opt-in disclosure only; inactive until System A ships)"; GroupDescription: "Optional future helper consent:"

[Files]
Source: "{#SourceDir}\VibeSync.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\vibesync-updater.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\NOTICE.txt"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist

[Icons]
Name: "{autoprograms}\VibeSync"; Filename: "{app}\VibeSync.exe"
Name: "{autodesktop}\VibeSync"; Filename: "{app}\VibeSync.exe"; Tasks: desktopicon

[Registry]
; Record explicit System A consent preference separately for future Milestone 4 (never auto-enables anything today).
Root: HKCU; Subkey: "Software\VibeSync"; ValueType: dword; ValueName: "SystemAConsent"; ValueData: "1"; Tasks: systemaconsent; Flags: uninsdeletevalue
Root: HKCU; Subkey: "Software\VibeSync"; ValueType: dword; ValueName: "SystemAConsent"; ValueData: "0"; Check: not WizardIsTaskSelected('systemaconsent'); Flags: uninsdeletevalue
Root: HKCU; Subkey: "Software\VibeSync"; ValueType: string; ValueName: "InstalledVersion"; ValueData: "{#AppVersion}"; Flags: uninsdeletevalue

[Run]
Filename: "{app}\VibeSync.exe"; Description: "Launch VibeSync"; Flags: nowait postinstall skipifsilent

[Code]
const
  WebView2Guid = '{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}';

function HasWebView2Runtime(): Boolean;
var
  Ver: String;
begin
  Result :=
    RegQueryStringValue(HKLM, 'SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\' + WebView2Guid, 'pv', Ver) and (Ver <> '') and (Ver <> '0.0.0.0')
    or RegQueryStringValue(HKLM, 'SOFTWARE\Microsoft\EdgeUpdate\Clients\' + WebView2Guid, 'pv', Ver) and (Ver <> '') and (Ver <> '0.0.0.0')
    or RegQueryStringValue(HKCU, 'Software\Microsoft\EdgeUpdate\Clients\' + WebView2Guid, 'pv', Ver) and (Ver <> '') and (Ver <> '0.0.0.0');
end;

function InitializeSetup(): Boolean;
begin
  Result := True;
  if not HasWebView2Runtime() then
  begin
    if not WizardSilent() then
    begin
      if MsgBox(
        'Microsoft Edge WebView2 Runtime is required to run VibeSync and was not detected.' + #13#10 + #13#10 +
        'Install the Evergreen WebView2 Runtime from Microsoft, then run VibeSync setup again.' + #13#10 +
        'Continue anyway (for offline staging only)?',
        mbConfirmation, MB_YESNO) = IDNO then
      begin
        Result := False;
      end;
    end;
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  DataDir: String;
begin
  if CurUninstallStep = usPostUninstall then
  begin
    // Preserve movie files, compat cache, update cache, and user preferences unless explicitly requested.
    DataDir := ExpandConstant('{localappdata}\VibeSync');
    if (not UninstallSilent()) and DirExists(DataDir) then
    begin
      if MsgBox(
        'Remove VibeSync temporary caches and local preferences in:' + #13#10 + DataDir + '?' + #13#10 + #13#10 +
        'Your original movie files are never touched.',
        mbConfirmation, MB_YESNO or MB_DEFBUTTON2) = IDYES then
      begin
        DelTree(DataDir, True, True, True);
      end;
    end;
  end;
end;
