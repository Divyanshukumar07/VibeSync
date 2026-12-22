param([ValidateRange(1, 65535)][int]$Port = 8787)
$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
$Binary = Join-Path $Root 'bin\vibesync-server.exe'
$Web = Join-Path $Root 'frontend\dist'
if (-not (Test-Path $Binary) -or -not (Test-Path (Join-Path $Web 'index.html'))) {
    throw 'Build first with .\scripts\build.ps1'
}
& $Binary -web $Web -port $Port
if ($LASTEXITCODE -ne 0) { throw "VibeSync stopped with exit code $LASTEXITCODE" }
