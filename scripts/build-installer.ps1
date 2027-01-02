param(
    [string]$Version = '0.1.0',
    [string]$PolicySequence = '0',
    [string]$Channel = 'stable',
    [string]$PublicKeysFile = '',
    [string]$OutputDir = '',
    [string]$FFmpegRuntimeDir = '',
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

$IncludeFFmpeg = $false
$FFmpegDevWarning = ''
$FFmpegSummary = 'not bundled'

function Test-ReparsePoint([string]$Path) {
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
    if (-not $item) { return $false }
    return [bool]($item.Attributes -band [IO.FileAttributes]::ReparsePoint)
}

function Get-FFmpegAVFormatVersion([string]$ExePath, [string]$ToolName) {
    $out = (& $ExePath -hide_banner -version 2>&1) | Out-String
    if ($LASTEXITCODE -ne 0) {
        throw "FFmpeg runtime validation failed: $ToolName exited with code $LASTEXITCODE ($ExePath)"
    }
    $first = (($out -split "\r?\n") | Select-Object -First 1).Trim()
    if ($first -notlike "$ToolName version *") {
        throw "FFmpeg runtime validation failed: unexpected $ToolName version header '$first'"
    }
    if ($out -notmatch '(?m)^libavformat\s+(\d+)\.\s*(\d+)\.\d+') {
        throw "FFmpeg runtime validation failed: $ToolName output missing libavformat version"
    }
    $maj = [int]$Matches[1]
    $min = [int]$Matches[2]
    $ver = ($first.Substring(("$ToolName version ").Length).Trim() -split '\s+')[0]
    return [pscustomobject]@{ Version = $ver; Major = $maj; Minor = $min }
}

if ($FFmpegRuntimeDir) {
    if (-not (Test-Path -LiteralPath $FFmpegRuntimeDir)) {
        throw "FFmpegRuntimeDir does not exist: $FFmpegRuntimeDir"
    }
    $ResolvedFFRoot = (Resolve-Path -LiteralPath $FFmpegRuntimeDir).Path
    if (Test-ReparsePoint $ResolvedFFRoot) {
        throw "Refusing reparse point FFmpegRuntimeDir: $ResolvedFFRoot"
    }
    $FFBinDir = $ResolvedFFRoot
    if (-not (Test-Path -LiteralPath (Join-Path $FFBinDir 'ffmpeg.exe')) -and (Test-Path -LiteralPath (Join-Path $ResolvedFFRoot 'bin\ffmpeg.exe'))) {
        $FFBinDir = Join-Path $ResolvedFFRoot 'bin'
    }
    if (Test-ReparsePoint $FFBinDir) {
        throw "Refusing reparse point FFmpeg bin dir: $FFBinDir"
    }
    $SrcFFmpeg = Join-Path $FFBinDir 'ffmpeg.exe'
    $SrcFFprobe = Join-Path $FFBinDir 'ffprobe.exe'
    foreach ($ReqExe in @($SrcFFmpeg, $SrcFFprobe)) {
        if (-not (Test-Path -LiteralPath $ReqExe) -or (Test-ReparsePoint $ReqExe) -or (Get-Item -LiteralPath $ReqExe).Length -le 0) {
            throw "Required FFmpeg runtime executable missing, empty, or reparse point: $ReqExe"
        }
    }
    $FFInfo = Get-FFmpegAVFormatVersion $SrcFFmpeg 'ffmpeg'
    $FPInfo = Get-FFmpegAVFormatVersion $SrcFFprobe 'ffprobe'
    if ($FFInfo.Major -lt 60 -or ($FFInfo.Major -eq 60 -and $FFInfo.Minor -lt 16)) {
        throw "FFmpeg runtime $($FFInfo.Version) (libavformat $($FFInfo.Major).$($FFInfo.Minor)) is older than required FFmpeg 6.1 (libavformat >= 60.16)."
    }
    if ($FFInfo.Major -ne $FPInfo.Major) {
        throw "FFmpeg/FFprobe libavformat major mismatch: $($FFInfo.Major) vs $($FPInfo.Major)"
    }

    # Require at least one LICENSE* or COPYING* file in runtime dir or parent.
    $LicenseCandidates = @()
    foreach ($SearchDir in @($FFBinDir, $ResolvedFFRoot)) {
        $LicenseCandidates += Get-ChildItem -LiteralPath $SearchDir -File -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -match '^(LICENSE|COPYING|NOTICE|BUILD_CONFIG|TOOLCHAIN_MANIFEST|SHA256SUMS)' }
    }
    $LicenseFiles = $LicenseCandidates | Sort-Object FullName -Unique
    if (-not ($LicenseFiles | Where-Object { $_.Name -match '^(LICENSE|COPYING)' })) {
        throw "Refusing to bundle FFmpeg runtime without LICENSE* or COPYING* notice file in $ResolvedFFRoot"
    }

    $DestFFDir = Join-Path $StageDir 'runtime\ffmpeg'
    New-Item -ItemType Directory -Force -Path $DestFFDir | Out-Null
    Copy-Item -LiteralPath $SrcFFmpeg -Destination (Join-Path $DestFFDir 'ffmpeg.exe') -Force
    Copy-Item -LiteralPath $SrcFFprobe -Destination (Join-Path $DestFFDir 'ffprobe.exe') -Force
    Get-ChildItem -LiteralPath $FFBinDir -Filter '*.dll' -File | ForEach-Object {
        if (Test-ReparsePoint $_.FullName) { throw "Refusing reparse point DLL: $($_.FullName)" }
        Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $DestFFDir $_.Name) -Force
    }
    foreach ($Lic in $LicenseFiles) {
        if (Test-ReparsePoint $Lic.FullName) { throw "Refusing reparse point notice: $($_.FullName)" }
        Copy-Item -LiteralPath $Lic.FullName -Destination (Join-Path $DestFFDir $Lic.Name) -Force
    }
    if (Test-Path -LiteralPath (Join-Path $DestFFDir 'ffplay.exe')) {
        throw 'ffplay.exe must not be staged in runtime\ffmpeg.'
    }

    # Re-run staged executables with Windows-only PATH to prove zero missing DLLs or PATH leaks.
    $OrigPath = $env:PATH
    try {
        $env:PATH = 'C:\Windows\System32;C:\Windows;C:\Windows\System32\Wbem'
        $null = Get-FFmpegAVFormatVersion (Join-Path $DestFFDir 'ffmpeg.exe') 'ffmpeg'
        $null = Get-FFmpegAVFormatVersion (Join-Path $DestFFDir 'ffprobe.exe') 'ffprobe'
    } finally {
        $env:PATH = $OrigPath
    }

    # Distinguish the minimal build spec from an unreviewed dev bundle; neither skips legal/patent review.
    $BuildCfgPath = Join-Path $DestFFDir 'BUILD_CONFIG.txt'
    $IsMinimalBuild = $false
    if (Test-Path -LiteralPath $BuildCfgPath) {
        $CfgRaw = Get-Content -LiteralPath $BuildCfgPath -Raw
        if ($CfgRaw -match 'vibesync-lgpl') { $IsMinimalBuild = $true }
    }
    if (-not $IsMinimalBuild) {
        $FFmpegDevWarning = "WARNING: Bundled FFmpeg runtime ($($FFInfo.Version)) is an UNREVIEWED DEV/TEST STAGING runtime -- NOT cleared for public redistribution! Complete minimal LGPLv3 build, source offer, and patent review first."
        Write-Host $FFmpegDevWarning
        $FFmpegSummary = "DEV/TEST STAGING ONLY ($($FFInfo.Version), libavformat $($FFInfo.Major).$($FFInfo.Minor)) -- NOT CLEARED FOR PUBLIC REDISTRIBUTION"
    } else {
        $FFmpegSummary = "minimal LGPLv3 build ($($FFInfo.Version), libavformat $($FFInfo.Major).$($FFInfo.Minor)) -- legal/source-offer/patent review still required before public release"
    }

    $RuntimeHashes = Get-ChildItem -LiteralPath $DestFFDir -File | Sort-Object Name | ForEach-Object {
        $h = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        "$h  $($_.Name)"
    }
    $RuntimeHashes | Set-Content -LiteralPath (Join-Path $DestFFDir 'RUNTIME_SHA256SUMS.txt') -Encoding ASCII
    $IncludeFFmpeg = $true
    Write-Host "Validated & staged FFmpeg runtime: $FFmpegSummary ($((Get-ChildItem -LiteralPath $DestFFDir -File).Count) files)"
}

$NoticeText = @"
VibeSync $Version (Windows amd64)

FFmpeg runtime status: $FFmpegSummary
$FFmpegDevWarning
For exact FFmpeg runtime requirements, minimal LGPLv3 reproducible build script
(scripts/build-ffmpeg-lgpl.sh), licensing obligations, and open codec/patent
review items, see DOCUMENTATION/FFMPEG_PACKAGING.md.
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
$IsccArgs = @("/DAppVersion=$Version", "/DSourceDir=$StageDir", "/DOutputDir=$OutputDir", "/DOutputBaseFilename=$InstallerBase")
if ($IncludeFFmpeg) {
    $IsccArgs += '/DIncludeFFmpeg=1'
}
$IsccArgs += (Join-Path $PSScriptRoot 'windows\VibeSync.iss')
Invoke-VibeBuildStep $Iscc $IsccArgs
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
$Inventory = Get-ChildItem -LiteralPath $StageDir -File -Recurse | Sort-Object FullName | ForEach-Object {
    $rel = $_.FullName.Substring($StageDir.Length).TrimStart('\', '/')
    $fh = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    "$fh  $($_.Length)  $rel"
}
$Inventory | Set-Content -LiteralPath (Join-Path $OutputDir 'ARTIFACT_INVENTORY.txt') -Encoding ASCII
