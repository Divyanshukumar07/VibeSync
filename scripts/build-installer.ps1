param(
    [string]$Version = '0.1.0',
    [string]$PolicySequence = '0',
    [string]$Channel = 'stable',
    [string]$PublicKeysFile = '',
    [string]$OutputDir = '',
    [switch]$Sign,
    [string]$SignCertPath = '',
    [string]$SignTimestampUrl = 'http://timestamp.digicert.com',
    [switch]$SkipFrontend
)

$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\toolchain.ps1"

if ($Version -notmatch '^\d+\.\d+\.\d+(-[A-Za-z0-9.\-]+)?$') {
    throw "Invalid SemVer version: $Version"
}
if (-not $OutputDir) {
    $OutputDir = Join-Path $Root 'bin\installer'
}

$PubKeysLdValue = ''
if ($PublicKeysFile) {
    if (-not (Test-Path -LiteralPath $PublicKeysFile)) { throw "Public keys file missing: $PublicKeysFile" }
    $PubKeysJson = (Get-Content -LiteralPath $PublicKeysFile -Raw).Trim()
    # Guard against accidentally passing a private key.
    if ($PubKeysJson -match 'PRIVATE|priv') { throw 'Refusing to embed private key material into build.' }
    # Validate JSON and base64-encode for quote-safe Go -ldflags injection on Windows.
    $null = $PubKeysJson | ConvertFrom-Json
    $PubKeysLdValue = 'b64:' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($PubKeysJson))
}

if (-not $SkipFrontend) {
    Invoke-VibeBuildStep 'npm.cmd' @('--prefix', $Frontend, 'run', 'build')
    $WebAssets = Join-Path $Backend 'desktop\web'
    if (Test-Path -LiteralPath $WebAssets) {
        $ResolvedAssets = (Resolve-Path -LiteralPath $WebAssets).Path
        $ExpectedAssets = [IO.Path]::GetFullPath((Join-Path $Root 'backend\desktop\web'))
        if ($ResolvedAssets -ne $ExpectedAssets) { throw 'Unexpected generated asset directory' }
        Remove-Item -LiteralPath $ResolvedAssets -Recurse -Force
    }
    New-Item -ItemType Directory -Force -Path $WebAssets | Out-Null
    Copy-Item -Path (Join-Path $Frontend 'dist\*') -Destination $WebAssets -Recurse -Force
} elseif (-not (Test-Path -LiteralPath (Join-Path $Backend 'desktop\web\index.html'))) {
    throw 'Embedded web assets missing in backend/desktop/web/index.html; run without -SkipFrontend.'
}

$BuildDate = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
$LdFlagsBase = "-X vibesync/internal/version.AppVersion=$Version -X vibesync/internal/version.BuildPolicySequence=$PolicySequence -X vibesync/internal/version.Channel=$Channel -X vibesync/internal/version.BuildDate=$BuildDate"
if ($PubKeysLdValue) {
    $LdFlagsBase += " -X vibesync/internal/version.EmbeddedPublicKeys=$PubKeysLdValue"
}

$StageDir = Join-Path $Root 'bin\installer-stage'
if (Test-Path -LiteralPath $StageDir) { Remove-Item -LiteralPath $StageDir -Recurse -Force }
New-Item -ItemType Directory -Force -Path $StageDir | Out-Null
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null

$AppExe = Join-Path $StageDir 'VibeSync.exe'
$HelperExe = Join-Path $StageDir 'vibesync-updater.exe'
$WorkerExe = Join-Path $StageDir 'vibesync-helper.exe'

Invoke-VibeBuildStep $Go @('-C', $Backend, 'build', '-trimpath', '-tags', 'production', '-ldflags', "-H windowsgui $LdFlagsBase", '-o', $AppExe, './desktop')
Invoke-VibeBuildStep $Go @('-C', $Backend, 'build', '-trimpath', '-ldflags', "-H windowsgui $LdFlagsBase", '-o', $HelperExe, './cmd/vibesync-updater')
# Keep console subsystem for vibesync-helper.exe so stdin/stdout pipes remain deterministic;
# supervisor sets HideWindow: true so no console window flashes on Windows.
Invoke-VibeBuildStep $Go @('-C', $Backend, 'build', '-trimpath', '-ldflags', $LdFlagsBase, '-o', $WorkerExe, './cmd/vibesync-helper')

$NoticeText = @"
VibeSync $Version (Windows amd64)

FFmpeg notice:
This installer does NOT bundle FFmpeg binaries. Development audio-compatibility
testing uses an external checksum-verified LGPLv3 FFmpeg build kept outside the
repository. See DOCUMENTATION/MILESTONE_3D_2B.md for the minimal LGPLv3
redistribution plan and open codec/patent obligations before bundling FFmpeg.
"@
Set-Content -LiteralPath (Join-Path $StageDir 'NOTICE.txt') -Value $NoticeText -Encoding UTF8

# Fail-closed staging verification: all required executables & notices must exist,
# and vibesync-helper.exe must report the exact installer SemVer.
foreach ($Required in @($AppExe, $HelperExe, $WorkerExe, (Join-Path $StageDir 'NOTICE.txt'))) {
    if (-not (Test-Path -LiteralPath $Required) -or (Get-Item -LiteralPath $Required).Length -le 0) {
        throw "Staged installer artifact missing or empty: $Required"
    }
}
$WorkerVer = (& $WorkerExe -version).Trim()
if ($LASTEXITCODE -ne 0 -or $WorkerVer -ne $Version) {
    throw "Staged vibesync-helper.exe version mismatch: got '$WorkerVer', expected '$Version'"
}
Write-Host "Verified staged worker version: $WorkerVer"

function Invoke-AuthenticodeSign([string]$Path) {
    if (-not $Sign) { return }
    $Cert = $SignCertPath
    if (-not $Cert) { $Cert = $env:VIBESYNC_SIGN_PFX_PATH }
    if (-not $Cert -or -not (Test-Path -LiteralPath $Cert)) {
        throw 'Authenticode signing requested (-Sign), but no PFX certificate path provided.'
    }
    $Signtool = (Get-ChildItem 'C:\Program Files (x86)\Windows Kits\10\bin' -Filter signtool.exe -Recurse -ErrorAction SilentlyContinue |
        Where-Object { $_.FullName -like '*\x64\signtool.exe' } |
        Select-Object -First 1 -ExpandProperty FullName)
    if (-not $Signtool) { throw 'signtool.exe (x64) not found in Windows Kits.' }
    $Pw = $env:VIBESYNC_SIGN_PFX_PASSWORD
    $SignArgs = @('sign', '/fd', 'SHA256', '/tr', $SignTimestampUrl, '/td', 'SHA256', '/f', $Cert)
    if ($Pw) { $SignArgs += @('/p', $Pw) }
    $SignArgs += $Path
    Invoke-VibeBuildStep $Signtool $SignArgs
}

if ($Sign) {
    Invoke-AuthenticodeSign $AppExe
    Invoke-AuthenticodeSign $HelperExe
    Invoke-AuthenticodeSign $WorkerExe
} else {
    Write-Host 'NOTE: UNSIGNED DEV/TEST BUILD - Authenticode certificate not supplied.'
}

$Iscc = $null
foreach ($Candidate in @(
    (Get-Command ISCC.exe -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Source -ErrorAction SilentlyContinue),
    (Join-Path $env:LOCALAPPDATA 'Programs\Inno Setup 6\ISCC.exe'),
    'C:\Program Files (x86)\Inno Setup 6\ISCC.exe',
    'C:\Program Files\Inno Setup 6\ISCC.exe'
)) {
    if ($Candidate -and (Test-Path -LiteralPath $Candidate)) { $Iscc = $Candidate; break }
}
if (-not $Iscc) {
    throw 'Inno Setup 6 compiler (ISCC.exe) not found. Install JRSoftware.InnoSetup.'
}

$InstallerBase = "VibeSync-Setup-$Version-windows-amd64"
Invoke-VibeBuildStep $Iscc @("/DAppVersion=$Version", "/DSourceDir=$StageDir", "/DOutputDir=$OutputDir", "/DOutputBaseFilename=$InstallerBase", (Join-Path $PSScriptRoot 'windows\VibeSync.iss'))
$InstallerPath = Join-Path $OutputDir "$InstallerBase.exe"
if ($Sign) {
    Invoke-AuthenticodeSign $InstallerPath
}

$Hash = (Get-FileHash -LiteralPath $InstallerPath -Algorithm SHA256).Hash.ToLowerInvariant()
$Size = (Get-Item -LiteralPath $InstallerPath).Length
Write-Host "Built installer: $InstallerPath"
Write-Host "SizeBytes: $Size"
Write-Host "SHA256: $Hash"
"$Hash  $InstallerBase.exe" | Set-Content -LiteralPath (Join-Path $OutputDir 'SHA256SUMS.txt') -Encoding ASCII
