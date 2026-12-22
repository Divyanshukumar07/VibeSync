param([ValidateRange(0, 65535)][int]$Port = 8787)
$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
$Binary = Join-Path $Root 'bin\VibeSync.exe'
if (-not (Test-Path -LiteralPath $Binary)) { throw 'Build first with .\scripts\build.ps1' }
& $Binary -port $Port
