# VibeSync Real-Time Endurance Report (Bounded Validation Run)

> **Full 2–3-hour real-time endurance status (AC-105 / FR-206 / NFR-057)**: **NOT VERIFIED** — only a bounded **173-second (2m 53s)** real-time combined-load run was executed in this session. No clock acceleration or simulated time jumps were used.

## Test Configuration
- **Start / End (UTC)**: `2027-01-01T05:10:14.495Z` → `2027-01-01T05:13:07.074Z` (**173 s** real elapsed time)
- **Media**: `.tools/avsync/av-eac3-65m.mkv` (65-minute H.264 + E-AC-3 MKV, host-side FFmpeg audio compatibility + Stage 6 sliding HLS)
- **Participants**: 1 real Windows WebView2 host (`VibeSync-test.exe`) + 2 **synthetic** Chromium guests (`--use-fake-device-for-media-stream --use-fake-ui-for-media-stream`)
- **Active workloads**: Simultaneous movie playback, WebRTC voice toggle, 2 live muted Camera C1/C2 feeds, `Hide All` → `Show All`, fullscreen enter/exit, pause/resume, guest 2 disconnect & reconnect (verifying no auto-camera-start)
- **Cache configuration**: **`512 MiB`** default (unchanged)
- **Raw data**: [endurance_bounded_65m_2027-01-01T05-10-14-495Z.json](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/reports/endurance/endurance_bounded_65m_2027-01-01T05-10-14-495Z.json)

## Time-Series Summary (6 Real-Time Samples)

| Sample | Elapsed (s) | Host `t` / `dur` (s) | G1 `t` / `dur` (s) | G2 `t` / `dur` (s) | Aligned Spread (s) | Stalls | FFmpeg (cnt / WS) | Host WS / Priv (MB) | JS Heap H/G1/G2 (MB) | Cache (KiB) | Turnovers | Cams Live (Host) | Errors / HTTP>=400 |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 1 | 62 | 21.45 / 64 | 21.45 / 64 | 21.47 / 64 | 0.02 | 0 | 0 / 0 MB | 82.1 / 69.1 | 9 / 8 / 8 | 516 | 6 | 2 (muted) | 0 / 0 |
| 2 | 88 | 46.03 / 74 | 46.07 / 74 | 30.03 / 58 | 0.04 | 0 | 1 / 24.1 MB | 82.3 / 70.0 | 9 / 8 / 9 | 476 | 18 | 1 (muted) | 0 / 0 |
| 3 | 109 | 66.84 / 106 | 66.89 / 108 | 50.84 / 92 | 0.05 | 0 | 1 / 24.6 MB | 82.6 / 70.3 | 8 / 8 / 8 | 556 | 29 | 1 (muted) | 0 / 0 |
| 4 | 130 | 87.91 / 120 | 87.96 / 120 | 71.91 / 104 | 0.05 | 0 | 0 / 0 MB | 82.6 / 70.2 | 9 / 8 / 8 | 488 | 39 | 1 (muted) | 0 / 0 |
| 5 | 150 | 108.72 / 142 | 108.76 / 140 | 92.71 / 124 | 0.05 | 0 | 1 / 24.5 MB | 82.5 / 70.0 | 9 / 8 / 8 | 492 | 50 | 1 (muted) | 0 / 0 |
| 6 | 171 | 129.63 / 172 | 129.68 / 172 | 113.63 / 156 | 0.05 | 0 | 1 / 24.9 MB | 82.4 / 69.9 | 9 / 9 / 8 | 588 | 60 | 1 (muted) | 0 / 0 |

*(Note: After Guest 2 reconnected into the sliding HLS window, its local `video.currentTime` and `video.duration` both started `16.00 s` into the movie — exact source-relative alignment remained `<= 0.05 s`. Harness updated afterward to read `.dock-time` displayed source clock directly and request graceful `WM_CLOSE` on exit.)*

## Key Aggregates & SRS Assessment
- **Peak cache usage**: `602,112 bytes` (`588 KiB`) of `512 MiB` limit (`60` turnovers) — **PASS**
- **Max FFmpeg count / memory**: `1` process / `24.9 MB` WS (no runaway restarts) — **PASS**
- **Host memory stability**: `82.1 → 82.4 MB` WS, `69.1 → 69.9 MB` private (`+0.8 MB` delta across 3 min) — **PASS (short window)**
- **JS heap stability**: `8–9 MB` flat across host and both guests — **PASS (short window)**
- **Playback stalls / media HTTP failures / page errors**: `0` / `0` / `0` — **PASS (short window)**
- **Bytes transferred (HLS/movie)**: `2,134,928` bytes
- **Camera reconnect safety**: Guest 2 camera remained OFF after reconnect (`guest2_reconnected_no_autostart`), all remote camera `<video>` elements stayed `muted: true` — **PASS**
- **Stray processes after exit**: `0` — **PASS**
- **Post-exit temp cache cleanup**: `491,147` bytes remained after hard `app.kill()` (`TerminateProcess` skips `OnShutdown`; cleaned on next VibeSync launch by Stage 3D.2B orphan recovery). Updated `run_endurance.cjs` to send graceful `taskkill /PID` (`WM_CLOSE`) so normal exit cleanup is tested directly.
- **Full 2–3-hour real-time endurance (AC-105)**: **NOT VERIFIED**
- **Subtitle drift across 0m / 45m / 90m / 135m / 170m**: **NOT VERIFIED** (this 65m fixture had no subtitle cues; run `run_endurance.cjs --minutes 180 --movie <subtitled-multi-audio.mkv>`)
- **Physical Android POCO X7 + Wi-Fi thermal/internet-disconnect endurance**: **NOT VERIFIED**
- **LAN update transfer concurrently starving movie/WebRTC**: **NOT VERIFIED** (not injected in this bounded run)

## Reproducible Full 2–3-Hour Command
Supply a real `>= 180`-minute movie source (do **not** pass `.tools\avsync\av-eac3-65m.mkv`, which is only 65 minutes / `3900 s`):
```powershell
$env:PLAYWRIGHT_MODULE = 'C:\Users\Divyanshu Kumar\AppData\Roaming\Python\Python314\site-packages\playwright\driver\package'
$env:VIBESYNC_FFMPEG_DIR = Join-Path (Get-Location) '.tools\ffmpeg'
$env:VIBESYNC_BROWSER = 'C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe'
.\scripts\build.ps1 -TestDesktop
node tests\stress\run_endurance.cjs --minutes 180 --sample-sec 60 --movie <path-to-180min-subtitled-movie.mkv> --label full_3h
```
