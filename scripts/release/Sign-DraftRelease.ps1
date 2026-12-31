# Offline release policy signer and verifier for VibeSync draft GitHub Releases.
# Keeps the Ed25519 private key strictly local/offline — never uploaded to GitHub.
#
# Usage:
#   .\scripts\release\Sign-DraftRelease.ps1 `
#     -KeyId root-2026-1 `
#     -PrivateKeyPath "$env:USERPROFILE\.vibesync-signing\root-2026-1.priv.b64" `
#     -PublicKeysFile "$env:USERPROFILE\.vibesync-signing\root-2026-1.pubkeys.json" `
#     -InstallerPath "$env:USERPROFILE\Downloads\VibeSync-Setup-0.1.1-windows-amd64.exe" `
#     -UnsignedPolicyPath "$env:USERPROFILE\Downloads\unsigned-release-policy.json" `
#     -Sha256SumsPath "$env:USERPROFILE\Downloads\SHA256SUMS.txt" `
#     -OutPath "$env:USERPROFILE\Downloads\vibesync-release-policy.json"

param(
    [Parameter(Mandatory = $true)][string]$KeyId,
    [Parameter(Mandatory = $true)][string]$PrivateKeyPath,
    [Parameter(Mandatory = $true)][string]$PublicKeysFile,
    [Parameter(Mandatory = $true)][string]$InstallerPath,
    [Parameter(Mandatory = $true)][string]$UnsignedPolicyPath,
    [string]$Sha256SumsPath = '',
    [Parameter(Mandatory = $true)][string]$OutPath
)

$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$GoExe = Join-Path $Root '.tools\go\bin\go.exe'
if (-not (Test-Path -LiteralPath $GoExe)) {
    $GoCmd = Get-Command go -ErrorAction SilentlyContinue
    if (-not $GoCmd) { throw 'Go toolchain not found.' }
    $GoExe = $GoCmd.Source
}

$PrivAbs = [IO.Path]::GetFullPath($PrivateKeyPath)
if ($PrivAbs.StartsWith($Root, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to read a private signing key located inside the repository: $PrivAbs"
}
foreach ($p in @($PrivAbs, $PublicKeysFile, $InstallerPath, $UnsignedPolicyPath)) {
    if (-not (Test-Path -LiteralPath $p)) { throw "Required file missing: $p" }
}

$AssetName = [IO.Path]::GetFileName($InstallerPath)
$ActualHash = (Get-FileHash -LiteralPath $InstallerPath -Algorithm SHA256).Hash.ToLowerInvariant()
if ($Sha256SumsPath) {
    if (-not (Test-Path -LiteralPath $Sha256SumsPath)) { throw "SHA256SUMS file missing: $Sha256SumsPath" }
    $SumLine = (Get-Content -LiteralPath $Sha256SumsPath -Raw).Trim()
    if (-not $SumLine.StartsWith("$ActualHash  $AssetName")) {
        throw "Local installer SHA-256 ($ActualHash) does NOT match SHA256SUMS.txt ($SumLine). Aborting signing."
    }
}

& $GoExe -C (Join-Path $Root 'backend') run ./cmd/vibesync-sign -key-id $KeyId -priv $PrivAbs -in $UnsignedPolicyPath -asset $InstallerPath -out $OutPath
if ($LASTEXITCODE -ne 0) { throw 'Offline policy signing failed.' }

& $GoExe -C (Join-Path $Root 'backend') run ./cmd/vibesync-sign -verify -in $OutPath -pub-in $PublicKeysFile -asset $InstallerPath
if ($LASTEXITCODE -ne 0) { throw 'Post-sign verification FAILED.' }

Write-Host ''
Write-Host "Upload ONLY this file to the GitHub Draft Release: $OutPath"
Write-Host 'Next: run the Verify Signed Release Policy workflow before clicking Publish Release.'
Write-Host 'NEVER upload your *.priv.b64 private key file.'
