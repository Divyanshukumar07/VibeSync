# VibeSync Movie Endurance & Cache-Pressure Test Plan

> **Verification status**: Full **2–3-hour real-time continuous movie playback** is **NOT VERIFIED** (not executed in this session). Do **not** fake elapsed wall-clock duration. Default movie compatibility cache remains **`512 MiB`**.

## Existing Stress Harnesses (`tests/stress/`)
- [run_75m_1024.cjs](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/stress/run_75m_1024.cjs) — drives real `VibeSync-test.exe` (WebView2 CDP) + Chromium viewers, capturing:
  - Decoded frames (`requestVideoFrameCallback` counter)
  - Buffering stalls (`stalls`, `stallMs`)
  - Audio level peaks (`peak`, `peakHits`)
  - Playback clock (`cur`, `paused`, `clk`)
  - Real `HTMLMediaElement.buffered` ranges vs rendered `.seek-buffered-range` spans
  - Host system free RAM (`freeMB`), FFmpeg count (`ffCount`), cumulative CPU (`ffCpu`), working set (`ffWsMB`)
- `stage6_vertical_slice.cjs` — bounded sliding HLS discontinuity & pause/resume checks.
- `verify_high_bitrate_browser.cjs` — high-bitrate streaming and cache-eviction pressure checks.
- `verify_stage6_live.cjs` — live Stage 6 cache/shutdown verification.

## Missing Measurements to Capture During a Real 2–3-Hour Run
1. Continuous **2–3-hour real wall-clock** playback telemetry sampled every 60s (no simulated clock jumps).
2. Host + guest **process RSS/heap growth over time** (`VibeSync.exe`, `WebView2`, `ffmpeg`, Chromium) to detect slow memory leaks.
3. Exact **disk cache high-water mark & turnover rate** at `256 MiB`, `512 MiB` (default), and `1024 MiB` across multi-audio MKV sources.
4. **Simultaneous workload** budget: HLS movie streaming + active WebRTC voice + active Camera C1 video streams + LAN update transfer throttling.
5. **Subtitle cue drift** check at `0m`, `45m`, `90m`, `135m`, and `170m`.
6. **Physical device thermal/Wi-Fi endurance** on Windows laptop + Android POCO X7 (battery/heat, Wi-Fi jitter, reconnect recovery).

## Reproducible Command
Set tool environment variables in PowerShell before invoking the stress harness:
```powershell
$env:PLAYWRIGHT_MODULE = 'C:\Users\Divyanshu Kumar\AppData\Roaming\Python\Python314\site-packages\playwright\driver\package'
$env:VIBESYNC_FFMPEG_DIR = Join-Path (Get-Location) '.tools\ffmpeg'
$env:VIBESYNC_BROWSER = 'C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe'
.\scripts\build.ps1 -TestDesktop
node tests\stress\run_75m_1024.cjs
```
- **512 MiB movie cache default**: unchanged; do **not** raise to `1024 MiB` without real multi-rendition endurance evidence.
- **Pass criteria**: zero unhandled page/media errors, bounded disk usage `<= limit`, zero unexplained FFmpeg restarts, audio/video skew `< 250 ms`, clean `0`-byte cache folder after exit, and `STRAY_PROCS=0`.
