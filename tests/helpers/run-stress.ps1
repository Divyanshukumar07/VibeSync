param(
    [switch]$GenerateFixtures,
    [switch]$GoStress,
    [switch]$BrowserStress,
    [switch]$CleanupFixtures,
    [string]$BrowserMode = 'all'
)
$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$StressDir = Join-Path $Root '.tools\stress'
$FFmpegDir = Join-Path $Root '.tools\ffmpeg'
$env:PATH = "$Root\.tools\go\bin;$Root\.tools\llvm-mingw-20261215-ucrt-x86_64\bin;$env:PATH"
$env:VIBESYNC_STRESS = '1'
$env:VIBESYNC_STRESS_DIR = $StressDir
$env:VIBESYNC_FFMPEG_DIR = $FFmpegDir

if ($GenerateFixtures) {
    & (Join-Path $Root 'tests\fixtures\generate_high_bitrate.ps1') -OutDir $StressDir -FFmpegDir $FFmpegDir
}
if ($GoStress) {
    Push-Location (Join-Path $Root 'backend')
    try {
        go test -v -count=1 -timeout 20m -run 'TestStress' ./internal/compat ./internal/server
        if ($LASTEXITCODE -ne 0) { throw "Go stress tests failed ($LASTEXITCODE)" }
    } finally { Pop-Location }
}
if ($BrowserStress) {
    node (Join-Path $Root 'tests\stress\verify_high_bitrate_browser.cjs') $BrowserMode
    if ($LASTEXITCODE -ne 0) { throw "Browser stress tests failed ($LASTEXITCODE)" }
}
if ($CleanupFixtures -and (Test-Path -LiteralPath $StressDir)) {
    Remove-Item -Recurse -Force -LiteralPath $StressDir
    Write-Host "Removed $StressDir"
}
