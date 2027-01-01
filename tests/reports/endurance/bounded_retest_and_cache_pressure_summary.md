# VibeSync Bounded Endurance Retest & 512 MiB Cache-Pressure Report

> **Full 2–3-hour real-time endurance status (AC-105 / FR-206 / NFR-057)**: **NOT VERIFIED** — only a bounded **181-second** real-time combined-load run was executed against `.tools/avsync/av-eac3-65m.mkv` (`3900 s` / 65 min, verified via `ffprobe`). No time acceleration was used. Do **not** run a 180-minute single-movie benchmark against a 65-minute file.

## 1. Bounded Endurance Retest (`run_endurance.cjs`)
- **JSON**: [endurance_bounded_retest_2027-01-01T05-42-52-341Z.json](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/reports/endurance/endurance_bounded_retest_2027-01-01T05-42-52-341Z.json)
- **Window (UTC)**: `2027-01-01T05:42:52.341Z` → `2027-01-01T05:45:53.181Z` (`181 s` wall clock, `137 s` played, `sourceDurationSec: 3900`)
- **Participants**: 1 Windows WebView2 host (`VibeSync-test.exe`) + 2 synthetic Chromium guests (fake media devices)
- **Workloads**: Movie playback, WebRTC voice toggle, 2 live muted Camera C1/C2 streams, `Hide All` → `Show All`, fullscreen enter/exit, pause/resume, Guest 2 disconnect/reconnect (verified no auto-camera-start)
- **Validated harness fixes**:
  - `ffprobe` real source duration validation (`3900 s`, `sourceCoversTarget: true` for 2 min request; warns explicitly when requested minutes exceed movie length)
  - Displayed `.dock-time` source-clock alignment: **`maxSyncSpreadSec: 0`** across all 6 samples (eliminates the previous raw `16.05 s` sliding-HLS late-join offset artifact)
  - Unexpected `v.ended` detection (`0`), subtitle cue error counter (`0`), sampling gap check (`maxSamplingGapSec: 26.24`, `samplingGapWarnings: 0` at `sampleSec=20`)
  - Graceful Windows `WM_CLOSE` (`taskkill /PID`): **`leftoverCacheBytes: 0`**, **`strayProcs: 0`**
- **Resource metrics**: `peakCacheBytes: 581,632` (`568 KiB` / `512 MiB` default), `maxFFCount: 1`, `maxFFWsMB: 24.8 MB`, `maxHostWsMB: 85.3 MB`, `maxHostPrivMB: 69.2 MB`, `hostCpuSec: 8.48 s`, `bytesTransferred: 2,243,199`, `mediaFailures: 0`, `errors: []`.
- **Note**: An earlier attempt timed out waiting for `Hide All Cameras` after Sample 1; adding failure diagnostics and rerunning passed cleanly (0 errors). Full 2–3-hour endurance, subtitle cue drift over 0/45/90/135/170 min, and physical phone/Wi-Fi endurance remain **NOT VERIFIED**.

## 2. Representative 512 MiB Cache-Pressure Runs (`verify_cache_pressure.cjs`)
- **Default movie cache**: **`512 MiB`** (unchanged)
- **Fixtures**: `.tools/stress/p2_22m.mkv` (`251,955,970 bytes` = `240.3 MiB`, `22.40 Mbps`, `90.0 s`, H.264 + E-AC-3) + `.tools/multilang/tri_mixed.mkv` (`9.4 MB`, 3-language audio + subtitles)
- **Run 1 (`05-40-39-906Z`, PASS)**: [cache_pressure_512mib_2027-01-01T05-40-39-906Z.json](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/reports/endurance/cache_pressure_512mib_2027-01-01T05-40-39-906Z.json) — `peakCacheMiB: 249.12 MiB` (`261,222,400 bytes`), `maxTurnovers: 22`, evicted down to `123.62 MiB` on seeks, `maxFFCount: 1`, `maxFFWsMB: 32.4 MB`, `maxHostWsMB: 86.3 MB`, `leftoverCacheBytes: 0`, `strayProcs: 0`, `mediaFailures: 0`, `errors: []`. (Multi-audio switch did not match `Enable Both` radio label in Run 1; fixed for Runs 2–3.)
- **Run 2 (intermediate, failed selector)**: Reached `260.36 MiB` before failing on `locator.check()` for the async React `Enable Both` radio; also transiently recorded `2` HTTP `>=400` responses during the movie swap from `p2_22m.mkv` to `tri_mixed.mkv` (URL logging added before Run 3).
- **Run 3 (`05-51-32-428Z`, PASS — full multi-audio & subtitle switch)**: [cache_pressure_512mib_2027-01-01T05-51-32-428Z.json](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/reports/endurance/cache_pressure_512mib_2027-01-01T05-51-32-428Z.json) — `peakCacheMiB: 179.82 MiB` (`188,551,168 bytes`), `maxTurnovers: 32`, evicted down to `67.88 MiB` across seeks + Guest 1 reconnect, switched `Enable Both`, switched `My Audio` (`a0`, `a1`) and selected subtitles on `tri_mixed.mkv`, `maxFFCount: 1`, `maxFFWsMB: 31.8 MB`, `maxHostWsMB: 84.0 MB`, `leftoverCacheBytes: 0`, `strayProcs: 0`, **`mediaFailures: 0`**, `mediaFailureDetails: []`, `errors: []`.

## 3. Go Stage 6 High-Bitrate & Fault-Injection Stress (`VIBESYNC_STRESS=1`)
Executed `go -C backend test -count=1 -v ./internal/compat -run 'TestStressBudgetMatrix|TestStressRealMediaCacheLimits|TestStressF11N3FaultAndRecovery'` (**PASS**, `214.856 s`):
- `p2_22m.mkv` @ `256 MiB` (`22.40 Mbps`): `PEAK_LEDGER=191.05 MiB`, `PEAK_DISK=191.05 MiB`, `OVER_TICKS=0`, `TURN=19`, `WSTART=2`, `BATCH=1`, `ASTOP=1`, `STALL=0`, `MAN_ERR=0`, `ASS_ERR=0`, `REM_MB=0.0000`
- `p2_22m.mkv` @ `512 MiB` (`22.40 Mbps`): `PEAK_LEDGER=202.29 MiB`, `PEAK_DISK=202.29 MiB`, `OVER_TICKS=0`, `TURN=19`, `WSTART=1`, `STALL=0`, `REM_MB=0.0000`
- `p2_22m.mkv` @ `1024 MiB` (`22.40 Mbps`): `PEAK_LEDGER=202.29 MiB`, `PEAK_DISK=200.86 MiB`, `OVER_TICKS=0`, `TURN=19`, `WSTART=1`, `STALL=0`, `REM_MB=0.0000`
- `p3_45m.mkv`, `p4_75m.mkv`, `p3_45m_longgop.mkv`, `p1_8m.mkv`: skipped (not present on disk in `.tools/stress/`)
- `TestStressF11N3FaultAndRecovery`: **PASS** (`32.75 s`) — N3 retired-gen eviction, F11 un-evictable pressure clean stop (0 loops in 2.5 s) + automatic recovery, pause 9.5 s + resume, rapid 15-seek burst (`finalGen=4 offset=29.75 seekErrs=0`), orphan recovery.

## 4. Full 2–3-Hour Command (Requires Real >=180-Min Source)
```powershell
$env:PLAYWRIGHT_MODULE = 'C:\Users\Divyanshu Kumar\AppData\Roaming\Python\Python314\site-packages\playwright\driver\package'
$env:VIBESYNC_FFMPEG_DIR = Join-Path (Get-Location) '.tools\ffmpeg'
$env:VIBESYNC_BROWSER = 'C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe'
.\scripts\build.ps1 -TestDesktop
node tests\stress\run_endurance.cjs --minutes 180 --sample-sec 60 --movie <path-to-180min-subtitled-movie.mkv> --label full_3h
```
