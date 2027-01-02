; VibeSync Windows Installer (Inno Setup 6) — Phase U2/U3
; Per-user default install requires no admin UAC; users choosing all-users receive standard Windows UAC.
; Upgrades preserve %LOCALAPPDATA%\VibeSync\ (512 MiB movie compat cache, update cache, and preferences).
;
; SRS v2.7.3 System A Consent Requirement:
; Fresh Windows installations MUST present a mandatory one-time System A automatic-movie-helper
; agreement before continuing. Accept proceeds; Decline cancels Windows installation while noting
; that browser viewing remains available. Silent upgrades preserve prior consent recorded in
; HKCU\Software\VibeSync\SystemAConsent=1, and automated clean test installs must explicitly pass
; /ACCEPTSYSTEMA=1 (unconsented silent installs are rejected).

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
CloseApplicationsFilter=*.exe
RestartApplications=no
WizardStyle=modern
DisableProgramGroupPage=yes
UninstallDisplayIcon={app}\VibeSync.exe
VersionInfoVersion={#AppVersion}.0

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; GroupDescription: "Shortcuts:"

[Files]
Source: "{#SourceDir}\VibeSync.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\vibesync-updater.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\vibesync-helper.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\NOTICE.txt"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
#ifdef IncludeFFmpeg
Source: "{#SourceDir}\runtime\ffmpeg\*"; DestDir: "{app}\runtime\ffmpeg"; Flags: ignoreversion recursesubdirs createallsubdirs
#endif

[Icons]
Name: "{autoprograms}\VibeSync"; Filename: "{app}\VibeSync.exe"
Name: "{autodesktop}\VibeSync"; Filename: "{app}\VibeSync.exe"; Tasks: desktopicon

[Registry]
; Mandatory one-time System A agreement recorded after acceptance (System A host toggle remains OFF by default).
Root: HKCU; Subkey: "Software\VibeSync"; ValueType: dword; ValueName: "SystemAConsent"; ValueData: "1"; Flags: uninsdeletevalue
Root: HKCU; Subkey: "Software\VibeSync"; ValueType: dword; ValueName: "SystemAConsentVersion"; ValueData: "1"; Flags: uninsdeletevalue
Root: HKCU; Subkey: "Software\VibeSync"; ValueType: string; ValueName: "InstalledVersion"; ValueData: "{#AppVersion}"; Flags: uninsdeletevalue

[Run]
Filename: "{app}\VibeSync.exe"; Description: "Launch VibeSync"; Flags: nowait postinstall skipifsilent

[Code]
const
  WebView2Guid = '{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}';

var
  ConsentPage: TInputOptionWizardPage;

function HasWebView2Runtime(): Boolean;
var
  Ver: String;
begin
  Result :=
    RegQueryStringValue(HKLM, 'SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\' + WebView2Guid, 'pv', Ver) and (Ver <> '') and (Ver <> '0.0.0.0')
    or RegQueryStringValue(HKLM, 'SOFTWARE\Microsoft\EdgeUpdate\Clients\' + WebView2Guid, 'pv', Ver) and (Ver <> '') and (Ver <> '0.0.0.0')
    or RegQueryStringValue(HKCU, 'Software\Microsoft\EdgeUpdate\Clients\' + WebView2Guid, 'pv', Ver) and (Ver <> '') and (Ver <> '0.0.0.0');
end;

function HasPriorSystemAConsent(): Boolean;
var
  Val: Cardinal;
begin
  Result := RegQueryDWordValue(HKCU, 'Software\VibeSync', 'SystemAConsent', Val) and (Val = 1);
end;

function HasExplicitSilentConsent(): Boolean;
begin
  Result := ExpandConstant('{param:ACCEPTSYSTEMA|0}') = '1';
end;

function InitializeSetup(): Boolean;
begin
  Result := True;
  if WizardSilent() and (not HasPriorSystemAConsent()) and (not HasExplicitSilentConsent()) then
  begin
    // Never silently bypass the mandatory System A agreement on a clean install.
    Result := False;
    Exit;
  end;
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

procedure InitializeWizard();
begin
  ConsentPage := CreateInputOptionPage(
    wpLicense,
    'System A Movie Helper Agreement (Required)',
    'One-time installation consent for the VibeSync Windows app',
    'While watching in a room where the host enables Automatic Movie Helpers (OFF by default), ' +
    'VibeSync may use spare resources (up to 20% additional CPU, 1,024 MB RAM, and 50 Mbps upload) ' +
    'to relay authenticated movie segments for room members. This helper stops when you leave or close VibeSync. ' +
    'You can still watch via a web browser without installing this app.',
    True,
    False
  );
  ConsentPage.Add('I accept the System A automatic-movie-helper agreement');
  ConsentPage.Add('I decline — cancel Windows installation (browser viewing remains available)');
  // Default to Decline so acceptance is always an explicit user action.
  ConsentPage.SelectedValueIndex := 1;
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := (ConsentPage <> nil) and (PageID = ConsentPage.ID) and (HasPriorSystemAConsent() or HasExplicitSilentConsent());
end;

function NextButtonClick(CurPageID: Integer): Boolean;
begin
  Result := True;
  if (ConsentPage <> nil) and (CurPageID = ConsentPage.ID) then
  begin
    if ConsentPage.SelectedValueIndex <> 0 then
    begin
      MsgBox(
        'Windows installation has been cancelled because the System A agreement was declined.' + #13#10 + #13#10 +
        'You can still join VibeSync watch rooms from a web browser without installing the Windows app.',
        mbInformation, MB_OK);
      Result := False;
      WizardForm.Close;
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
