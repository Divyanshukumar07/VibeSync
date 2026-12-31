# Safe one-time setup for generating an offline Ed25519 publisher signing keypair
# strictly OUTSIDE the VibeSync repository.
#
# Usage:
#   .\scripts\release\Init-OfflineSigningKey.ps1 -KeyId root-2026-1
#   .\scripts\release\Init-OfflineSigningKey.ps1 -KeyId test-2026-1 -VaultDir "$env:TEMP\vs-test-vault"
#
# NEVER commit, upload, or share the generated *.priv.b64 file.
# NEVER print private key contents to logs or terminals.

param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^[A-Za-z0-9.\-_]{3,48}$')]
    [string]$KeyId,
    [string]$VaultDir = '',
    [switch]$Force
)

$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$GoExe = Join-Path $Root '.tools\go\bin\go.exe'
if (-not (Test-Path -LiteralPath $GoExe)) {
    $GoCmd = Get-Command go -ErrorAction SilentlyContinue
    if (-not $GoCmd) { throw 'Go toolchain not found.' }
    $GoExe = $GoCmd.Source
}

if (-not $VaultDir) {
    $VaultDir = Join-Path $env:USERPROFILE '.vibesync-signing'
}
$VaultAbs = [IO.Path]::GetFullPath($VaultDir)
if ($VaultAbs.StartsWith($Root, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to store signing keys inside the repository: $VaultAbs"
}

$PrivPath = Join-Path $VaultAbs "$KeyId.priv.b64"
$PubPath = Join-Path $VaultAbs "$KeyId.pubkeys.json"
if (((Test-Path -LiteralPath $PrivPath) -or (Test-Path -LiteralPath $PubPath)) -and -not $Force) {
    throw "Key files already exist for KeyId '$KeyId' in $VaultAbs. Refusing to overwrite without -Force."
}

New-Item -ItemType Directory -Force -Path $VaultAbs | Out-Null
& $GoExe -C (Join-Path $Root 'backend') run ./cmd/vibesync-sign -init-key -key-id $KeyId -priv $PrivPath -pub-out $PubPath
if ($LASTEXITCODE -ne 0) { throw 'Key generation failed.' }

# Restrict private key file ACL strictly to the current Windows user.
$Me = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
& icacls.exe $PrivPath /inheritance:r /grant:r "${Me}:(R,W)" | Out-Null

Write-Host ''
Write-Host "Key ID: $KeyId"
Write-Host "PRIVATE key (NEVER SHARE / NEVER COMMIT / BACK UP ENCRYPTED OFFLINE): $PrivPath"
Write-Host "PUBLIC key map (SAFE TO EMBED IN VIBESYNC_PUBKEYS_JSON): $PubPath"
Write-Host 'NOTE: Private key contents were NOT printed.'
