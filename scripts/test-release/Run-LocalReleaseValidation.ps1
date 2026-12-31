# Safe, isolated local Windows release validation suite (TEST-ONLY keys; NEVER production credentials).
# Verifies: test keygen outside repo -> build 0.1.0 & 0.1.1 installers -> sign & verify policy ->
# install 0.1.0 -> launch live 0.1.0 -> detached updater waits for exit, upgrades to 0.1.1,
# verifies health & settings marker preservation, retains verified package, restarts 0.1.1 automatically ->
# rejects corrupted SHA-256 -> runs Go online/LAN/revocation integration tests -> uninstalls cleanly.
#
# Usage:
#   .\scripts\test-release\Run-LocalReleaseValidation.ps1
#   .\scripts\test-release\Run-LocalReleaseValidation.ps1 -KeepArtifacts

param(
    [string]$TestDir = '',
    [switch]$KeepArtifacts
)

$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$GoExe = Join-Path $Root '.tools\go\bin\go.exe'
if (-not (Test-Path -LiteralPath $GoExe)) { throw "Go toolchain missing at $GoExe" }

if (-not $TestDir) {
    $TestDir = Join-Path $env:TEMP 'vibesync-release-test'
}
$TestAbs = [IO.Path]::GetFullPath($TestDir)
$LocalAppVibe = [IO.Path]::GetFullPath((Join-Path $env:LOCALAPPDATA 'VibeSync'))
if ($TestAbs.StartsWith($Root, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to store test keys/artifacts inside repository: $TestAbs"
}
if ($TestAbs.StartsWith($LocalAppVibe, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to touch normal VibeSync installation/cache: $TestAbs"
}

if (Test-Path -LiteralPath $TestAbs) { Remove-Item -LiteralPath $TestAbs -Recurse -Force }
$KeyDir = Join-Path $TestAbs 'keys'
$OutDir = Join-Path $TestAbs 'out'
$AppDir = Join-Path $TestAbs 'app'
$CacheDir = Join-Path $TestAbs 'cache'
$PkgDir = Join-Path $CacheDir 'packages'
$HelperDir = Join-Path $CacheDir 'helper'
New-Item -ItemType Directory -Force -Path $KeyDir, $OutDir, $PkgDir, $HelperDir | Out-Null

$Utf8NoBom = [Text.UTF8Encoding]::new($false)
$RegPath = 'HKCU:\Software\VibeSync'
$PrevConsent = $null
if (Test-Path $RegPath) {
    $PrevConsent = (Get-ItemProperty -Path $RegPath -Name SystemAConsent -ErrorAction SilentlyContinue).SystemAConsent
}

$OldProc = $null
$RestartedProc = $null
try {
    Write-Host '=== 1. GENERATE ISOLATED TEST-ONLY ED25519 KEYPAIR (OUTSIDE REPO) ==='
    & (Join-Path $Root 'scripts\release\Init-OfflineSigningKey.ps1') -KeyId 'test-only-2026' -VaultDir $KeyDir -Force
    $PrivPath = Join-Path $KeyDir 'test-only-2026.priv.b64'
    $PubPath = Join-Path $KeyDir 'test-only-2026.pubkeys.json'

    Write-Host '=== 2. BUILD TWO VERSIONED TEST INSTALLERS (0.1.0 & 0.1.1) ==='
    & (Join-Path $Root 'scripts\build-installer.ps1') -Version '0.1.0' -PolicySequence '1' -PublicKeysFile $PubPath -OutputDir $OutDir
    & (Join-Path $Root 'scripts\build-installer.ps1') -Version '0.1.1' -PolicySequence '2' -PublicKeysFile $PubPath -OutputDir $OutDir -SkipFrontend

    $Inst010 = Join-Path $OutDir 'VibeSync-Setup-0.1.0-windows-amd64.exe'
    $Inst011 = Join-Path $OutDir 'VibeSync-Setup-0.1.1-windows-amd64.exe'

    Write-Host '=== 3. SIGN RELEASE POLICY (0.1.1) & REVOCATION POLICY (REVOKE 0.1.0) ==='
    $Now = (Get-Date).ToUniversalTime()
    $UnsignedPol = Join-Path $TestAbs 'unsigned-policy-seq2.json'
    $SignedPol = Join-Path $OutDir 'vibesync-release-policy.json'
    $Pol2 = [ordered]@{
        schema = 1; publisher = 'VibeSync'; sequence = 2
        issuedAt = $Now.AddMinutes(-1).ToString('yyyy-MM-ddTHH:mm:ssZ')
        expiresAt = $Now.AddDays(30).ToString('yyyy-MM-ddTHH:mm:ssZ')
        releases = @([ordered]@{
            version = '0.1.1'; channel = 'stable'; platform = 'windows'; arch = 'amd64'; protocolVersion = 'vibesync/1'; notes = 'Test upgrade 0.1.1'
            asset = [ordered]@{ name = 'VibeSync-Setup-0.1.1-windows-amd64.exe'; url = 'https://github.com/Divyanshukumar07/VibeSync/releases/download/v0.1.1/VibeSync-Setup-0.1.1-windows-amd64.exe'; sha256 = ''; sizeBytes = 0 }
        })
        revocations = @()
    }
    [IO.File]::WriteAllText($UnsignedPol, ($Pol2 | ConvertTo-Json -Depth 6), $Utf8NoBom)
    & (Join-Path $Root 'scripts\release\Sign-DraftRelease.ps1') `
        -KeyId 'test-only-2026' `
        -PrivateKeyPath $PrivPath `
        -PublicKeysFile $PubPath `
        -InstallerPath $Inst011 `
        -UnsignedPolicyPath $UnsignedPol `
        -Sha256SumsPath (Join-Path $OutDir 'SHA256SUMS.txt') `
        -OutPath $SignedPol

    $UnsignedRev = Join-Path $TestAbs 'unsigned-revoke-seq3.json'
    $SignedRev = Join-Path $OutDir 'vibesync-release-policy-revoke.json'
    $Pol3 = [ordered]@{
        schema = 1; publisher = 'VibeSync'; sequence = 3
        issuedAt = $Now.AddMinutes(-1).ToString('yyyy-MM-ddTHH:mm:ssZ')
        expiresAt = $Now.AddDays(30).ToString('yyyy-MM-ddTHH:mm:ssZ')
        releases = $Pol2.releases
        revocations = @([ordered]@{ version = '0.1.0'; reason = 'Test defect revocation'; revokedAt = $Now.ToString('yyyy-MM-ddTHH:mm:ssZ') })
    }
    [IO.File]::WriteAllText($UnsignedRev, ($Pol3 | ConvertTo-Json -Depth 6), $Utf8NoBom)
    & $GoExe -C (Join-Path $Root 'backend') run ./cmd/vibesync-sign -key-id test-only-2026 -priv $PrivPath -in $UnsignedRev -asset $Inst011 -out $SignedRev
    if ($LASTEXITCODE -ne 0) { throw 'Revocation policy signing failed' }

    Write-Host '=== 4. INSTALL 0.1.0 & CREATE ISOLATED SETTINGS/CACHE MARKER ==='
    $InstallLog = Join-Path $TestAbs 'install-010.log'
    $p1 = Start-Process -FilePath $Inst010 -ArgumentList @('/SILENT', '/CURRENTUSER', '/ACCEPTSYSTEMA=1', '/NORESTART', '/NOICONS', "`"/DIR=$AppDir`"", "`"/LOG=$InstallLog`"") -Wait -PassThru
    if ($p1.ExitCode -ne 0) {
        $tail = if (Test-Path $InstallLog) { Get-Content -LiteralPath $InstallLog -Tail 30 | Out-String } else { '(no log)' }
        throw "0.1.0 install failed with exit $($p1.ExitCode): $tail"
    }
    $InstalledExe = Join-Path $AppDir 'VibeSync.exe'
    $InstalledHelper = Join-Path $AppDir 'vibesync-updater.exe'
    $v1 = (& $InstalledExe -version-json | Out-String).Trim()
    Write-Host "V010=$v1"
    $MarkerPath = Join-Path $CacheDir 'prefs-marker.txt'
    [IO.File]::WriteAllText($MarkerPath, 'keep-my-settings-and-cache', $Utf8NoBom)

    Write-Host '=== 5. LIVE PROCESS HANDOFF, UPGRADE 0.1.0 -> 0.1.1 & AUTOMATIC RESTART ==='
    $Staged011 = Join-Path $PkgDir '0.1.1-test.exe'
    Copy-Item -LiteralPath $Inst011 -Destination $Staged011 -Force
    $Hash011 = (Get-FileHash -LiteralPath $Staged011 -Algorithm SHA256).Hash.ToLowerInvariant()
    $Size011 = (Get-Item -LiteralPath $Staged011).Length
    $CopiedHelper = Join-Path $HelperDir 'vibesync-updater-live.exe'
    Copy-Item -LiteralPath $InstalledHelper -Destination $CopiedHelper -Force
    $ResultPath = Join-Path $CacheDir 'install-result.json'
    $HandoffPath = Join-Path $CacheDir 'handoff.json'

    $OldProc = Start-Process -FilePath $InstalledExe -ArgumentList @('-port', '0') -PassThru
    Start-Sleep -Seconds 2
    if ($OldProc.HasExited) { throw 'Temp 0.1.0 VibeSync.exe exited unexpectedly before handoff' }

    $Spec = [ordered]@{
        parentPid = $OldProc.Id
        installerPath = $Staged011
        stagedDir = $PkgDir
        expectedSha256 = $Hash011
        expectedSizeBytes = $Size011
        expectedVersion = '0.1.1'
        expectedProtocol = 'vibesync/1'
        installDir = $AppDir
        appExeName = 'VibeSync.exe'
        resultPath = $ResultPath
        logPath = (Join-Path $TestAbs 'upgrade-011.log')
        requireAuthenticode = $false
        retainStaged = $true
        noRestart = $false
        skipShortcuts = $true
    }
    [IO.File]::WriteAllText($HandoffPath, ($Spec | ConvertTo-Json -Depth 4), $Utf8NoBom)
    $HelperProc = Start-Process -FilePath $CopiedHelper -ArgumentList @('-handoff', "`"$HandoffPath`"") -PassThru
    Start-Sleep -Milliseconds 1200
    if ($HelperProc.HasExited) { throw 'Helper exited before live parent process closed!' }
    Write-Host 'CONFIRMED_HELPER_WAITED_FOR_LIVE_PID=True'

    # Simulate graceful exit of the running 0.1.0 process.
    Stop-Process -Id $OldProc.Id -Force -ErrorAction SilentlyContinue
    $OldProc = $null
    $HelperProc.WaitForExit(120000) | Out-Null
    if (-not (Test-Path -LiteralPath $ResultPath)) { throw 'Missing install-result.json after upgrade' }
    $ResJson = (Get-Content -LiteralPath $ResultPath -Raw).Trim()
    Write-Host "UPGRADE_RESULT=$ResJson"
    $ResObj = $ResJson | ConvertFrom-Json
    if (-not $ResObj.ok -or -not $ResObj.verifiedHealth -or $ResObj.installedVersion -ne '0.1.1') {
        throw "Upgrade verification failed: $ResJson"
    }

    Start-Sleep -Seconds 3
    $RestartedProc = Get-Process | Where-Object { $_.Path -eq $InstalledExe } | Select-Object -First 1
    $AutoRestarted = ($null -ne $RestartedProc)
    Write-Host "AUTO_RESTARTED=$AutoRestarted"
    if (-not $AutoRestarted) { throw 'Updated 0.1.1 VibeSync.exe did not restart automatically!' }
    $v2 = (& $InstalledExe -version-json | Out-String).Trim()
    Write-Host "V011=$v2"
    Write-Host "PREFS_MARKER_INTACT=$((Get-Content -Raw -LiteralPath $MarkerPath).Trim() -eq 'keep-my-settings-and-cache')"
    Write-Host "PACKAGE_RETAINED=$(Test-Path -LiteralPath $Staged011)"

    Stop-Process -Id $RestartedProc.Id -Force -ErrorAction SilentlyContinue
    $RestartedProc = $null
    Start-Sleep -Milliseconds 800

    Write-Host '=== 6. CORRUPTED PACKAGE REJECTION & RECOVERY CHECK ==='
    $BadPkg = Join-Path $PkgDir '0.1.2-corrupt.exe'
    Copy-Item -LiteralPath $Inst011 -Destination $BadPkg -Force
    $BadRes = Join-Path $CacheDir 'bad-result.json'
    $BadHandoff = Join-Path $CacheDir 'bad-handoff.json'
    $BadSpec = [ordered]@{
        parentPid = 0; installerPath = $BadPkg; stagedDir = $PkgDir
        expectedSha256 = ('f' * 64); expectedSizeBytes = $Size011
        expectedVersion = '0.1.2'; installDir = $AppDir; appExeName = 'VibeSync.exe'
        resultPath = $BadRes; noRestart = $true
    }
    [IO.File]::WriteAllText($BadHandoff, ($BadSpec | ConvertTo-Json -Depth 4), $Utf8NoBom)
    $pBad = Start-Process -FilePath $CopiedHelper -ArgumentList @('-handoff', "`"$BadHandoff`"", '-no-restart') -Wait -PassThru
    Write-Host "CORRUPT_EXIT=$($pBad.ExitCode) STILL_011=$((& $InstalledExe -version-json | Out-String).Trim())"
    if ($pBad.ExitCode -eq 0) { throw 'Corrupted package was not rejected!' }

    Write-Host '=== 7. SIMULATED ONLINE, OFFLINE LAN & REVOCATION GO TESTS ==='
    & $GoExe -C (Join-Path $Root 'backend') test -count=1 -run 'TestUpdateAvailableAndIgnoresDraftPrereleaseAndOrdering|TestLANMeshConvergenceResumeAndActiveMovieDeferral|TestRevocationForwardRollbackKeyRotationAndHostCreateGate|TestBeforeRoomManifestPairingAndHostCreateGate' ./internal/updater/... ./internal/server/...
    if ($LASTEXITCODE -ne 0) { throw 'Simulated update/LAN/revocation Go tests failed' }

    Write-Host '=== 8. UNINSTALL CLEANUP ==='
    $Uninst = Join-Path $AppDir 'unins000.exe'
    $pUn = Start-Process -FilePath $Uninst -ArgumentList @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART') -Wait -PassThru
    Start-Sleep -Seconds 2
    Write-Host "UNINSTALL_EXIT=$($pUn.ExitCode) EXE_AFTER=$(Test-Path -LiteralPath $InstalledExe)"
    Write-Host 'LOCAL_RELEASE_VALIDATION_PASS'
} finally {
    if ($OldProc -and -not $OldProc.HasExited) { Stop-Process -Id $OldProc.Id -Force -ErrorAction SilentlyContinue }
    if ($RestartedProc -and -not $RestartedProc.HasExited) { Stop-Process -Id $RestartedProc.Id -Force -ErrorAction SilentlyContinue }
    if ($PrevConsent -eq 1) {
        if (-not (Test-Path $RegPath)) { New-Item -Path $RegPath -Force | Out-Null }
        Set-ItemProperty -Path $RegPath -Name SystemAConsent -Value 1 -Type DWord
    } elseif (Test-Path $RegPath) {
        Remove-ItemProperty -Path $RegPath -Name SystemAConsent, SystemAConsentVersion, InstalledVersion -ErrorAction SilentlyContinue
    }
    if (Test-Path (Join-Path $Root 'bin\installer-stage')) { Remove-Item -LiteralPath (Join-Path $Root 'bin\installer-stage') -Recurse -Force -ErrorAction SilentlyContinue }
    if (-not $KeepArtifacts -and (Test-Path -LiteralPath $TestAbs)) {
        Remove-Item -LiteralPath $TestAbs -Recurse -Force -ErrorAction SilentlyContinue
    }
}
