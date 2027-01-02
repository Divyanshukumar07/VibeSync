param([switch]$Install, [switch]$TestDesktop)
. "$PSScriptRoot\toolchain.ps1"

if ($Install -or -not (Test-Path (Join-Path $Frontend 'node_modules\.bin\vite.cmd'))) {
    Invoke-VibeBuildStep 'npm.cmd' @('--prefix', $Frontend, 'ci', '--no-fund', '--no-audit')
}
Invoke-VibeBuildStep 'npm.cmd' @('--prefix', $Frontend, 'run', 'build')
$Binary = Join-Path $Root 'bin\vibesync-server.exe'
Invoke-VibeBuildStep $Go @('-C', $Backend, 'build', '-trimpath', '-o', $Binary, './cmd/vibesync')
$HelperBinary = Join-Path $Root 'bin\vibesync-helper.exe'
Invoke-VibeBuildStep $Go @('-C', $Backend, 'build', '-trimpath', '-o', $HelperBinary, './cmd/vibesync-helper')
$WebAssets = Join-Path $Backend 'desktop\web'
# This directory contains generated frontend assets only. Check the resolved
# absolute target before deleting it, so old bundles are not embedded forever.
if (Test-Path -LiteralPath $WebAssets) {
    $ResolvedAssets = (Resolve-Path -LiteralPath $WebAssets).Path
    $ExpectedAssets = [IO.Path]::GetFullPath((Join-Path $Root 'backend\desktop\web'))
    if ($ResolvedAssets -ne $ExpectedAssets) { throw 'Unexpected generated asset directory' }
    Remove-Item -LiteralPath $ResolvedAssets -Recurse -Force
}
New-Item -ItemType Directory -Force -Path $WebAssets | Out-Null
Copy-Item -Path (Join-Path $Frontend 'dist\*') -Destination $WebAssets -Recurse -Force
$DesktopBinary = Join-Path $Root 'bin\VibeSync.exe'
Invoke-VibeBuildStep $Go @('-C', $Backend, 'build', '-trimpath', '-tags', 'production', '-ldflags', '-H windowsgui', '-o', $DesktopBinary, './desktop')
if ($TestDesktop) {
    Invoke-VibeBuildStep $Go @('-C', $Backend, 'build', '-trimpath', '-tags', 'production', '-ldflags', '-H windowsgui -X main.testMode=true', '-o', (Join-Path $Root 'bin\VibeSync-test.exe'), './desktop')
}
Write-Host "Built $DesktopBinary, $Binary and $HelperBinary"
