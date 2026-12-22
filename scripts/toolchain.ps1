$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
$Go = Join-Path $Root '.tools\go\bin\go.exe'
if (-not (Test-Path -LiteralPath $Go)) {
    $Go = (Get-Command go.exe -ErrorAction Stop).Source
}
$Backend = Join-Path $Root 'backend'
$Frontend = Join-Path $Root 'frontend'

function Invoke-VibeBuildStep {
    param([string]$Program, [string[]]$Arguments)
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Program failed with exit code $LASTEXITCODE" }
}
