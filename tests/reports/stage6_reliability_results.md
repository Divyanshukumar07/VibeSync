# Stage 6 High-Bitrate Reliability Results (Final)

- **Branch / Base:** `codex/mkv-phase-1` (base `c3bcbb7`, protected tag `sync-stable-v1-poco-x7` at `fbe9f6a`)
- **Hardware:** `AMD Ryzen 5 5500U` (6C/12T), `15.34 GB` RAM, Windows
- **FFmpeg:** `n8.1.4-43-gfc652537fd-20261223` (LGPL; `libx264` disabled — H.264 stream-copy only)
- **Fixes Applied:**
  1. `BufferBudget.ResumeLeadSeconds()` strict hysteresis (`0.50*a <= resumeLead <= 0.55*a < a`), `"ahead-cap"` dwell, continuation `contRate = 1.5` / `contBurst = min(4.0, max(2.0, ahead - aheadNow))`, exponential backoff (`1s → 2s → 4s`), post-probe re-validation, `cap-too-small` guard, and long-GOP `findNextKeyframe()`.
  2. O(1) active-batch disk accounting (`segBytes`, `initBytes`, `untrackedBytes`, `batchUntracked`, `seenSegNames`, cached `Engine.drainingBytes` / `Engine.rootOverheadBytes`, `cleanupBatchLeftoversLocked()`).
  3. Consistent retention contract (`MinRetentionSec = 3 * TargetDuration`, no phantom upward clamp, removed inverted `minRet > rfcFloor` clamp in `evictLocked()`, additive `CacheStats` fields).

## Final Go Real-Media Matrix (`TestStressRealMediaCacheLimits`, `VIBESYNC_FFMPEG_DIR` set)

| Fixture (Mbps) | Limit | Peak Ledger | Peak Disk | Over Cap | Starts / Batches | Low-Ahead Ticks | Max Gap | Errors | After Close |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `p1_8m.mkv` (8.31) | 256 MiB | 59.68 MiB | 59.68 MiB | 0.00 MiB | 1 / 0 | 0 | 0.000 s | 0 | 0.0000 MB |
| `p2_22m.mkv` (22.40) | 256 MiB | 191.05 MiB | 191.05 MiB | 0.00 MiB | 2 / 1 | 0 | 0.000 s | 0 | 0.0000 MB |
| `p2_22m.mkv` (22.40) | 512 MiB | 202.29 MiB | 202.29 MiB | 0.00 MiB | 1 / 0 | 0 | 0.000 s | 0 | 0.0000 MB |
| `p2_22m.mkv` (22.40) | 1024 MiB | 202.29 MiB | 200.86 MiB | 0.00 MiB | 1 / 0 | 0 | 0.000 s | 0 | 0.0000 MB |
| `p3_45m.mkv` (45.78) | **256 MiB** | 255.59 MiB | 255.59 MiB | 0.00 MiB *(was +9.76)* | **7 / 4** *(was 67/33)* | 16 *(evicted back-seek)* | 0.000 s | 0 | 0.0000 MB |
| `p3_45m.mkv` (45.78) | 512 MiB | 323.80 MiB | 323.80 MiB | 0.00 MiB | 2 / 1 | 0 | 0.000 s | 0 | 0.0000 MB |
| `p3_45m.mkv` (45.78) | 1024 MiB | 345.38 MiB | 345.38 MiB | 0.00 MiB | 1 / 0 | 0 | 0.000 s | 0 | 0.0000 MB |
| `p4_75m.mkv` (70.38) | **256 MiB** | 182.60 MiB | 182.60 MiB | 0.00 MiB *(0 gap; was 41 MiB)* | **9 / 8** *(was 59/59)* | 0 *(minAh +0.50 s)* | 0.000 s | 0 | 0.0000 MB |
| `p4_75m.mkv` (70.38) | **512 MiB** | 360.30 MiB | 360.30 MiB | 0.00 MiB | **3 / 2** *(was 5/4)* | 0 *(minAh +5.48 s)* | 0.000 s | 0 | 0.0000 MB |
| `p4_75m.mkv` (70.38) | 1024 MiB | 444.11 MiB | 444.11 MiB | 0.00 MiB | 1 / 0 | 0 | 0.000 s | 0 | 0.0000 MB |
| `p3_45m_longgop.mkv` (46.11, 6 s GOP) | 512 MiB | 218.97 MiB | 218.97 MiB | 0.00 MiB | 1 / 0 | 0 | 0.000 s | 0 | 0.0000 MB |

- **`TestStressF11N3FaultAndRecovery`:** PASS (`33.23 s`) — N3 evicted retired `g1` while `g2` stayed `producing`; F11 stopped cleanly (0 loops in 2.5 s) and recovered automatically; 9.5 s pause/resume stopped and resumed cleanly; 15-seek burst ended with `seekErrs=0`; orphan sibling directory swept cleanly.
- **`TestStressHTTPMultiViewer` (10 viewers @ `512 MiB`):** PASS — `p2_22m`: `405.55 Mbps` (`616` HTTP 200), `p3_45m`: `838.48 Mbps` (`604` HTTP 200), `0` 404/409/429/503, `maxFFmpeg=1`.

## Final Real-Browser Stress (`verify_high_bitrate_browser.cjs`)

- `hls-45m-256MiB-3v` (4 decoders): **0 stalls**, peak `195.61 MiB`, `0 ms` spread, `afterEndFFCount=0`, `0` errors.
- `hls-45m-512MiB-3v` (4 decoders): **0 stalls** (incl. Host WebView2), peak `323.25 MiB`, `afterEndFFCount=0`, `0` errors.
- `hls-75m-512MiB-1v` (2 decoders): **0 stalls**, peak `362.30 MiB`, `afterEndFFCount=0`, `0` errors.
- `hls-75m-1024MiB-1v` (2 decoders): **0 stalls**, peak `444.11 MiB` (`< 512 MiB`), `afterEndFFCount=0`, `0` errors.
- `hls-75m-256MiB-1v` (2 decoders): Host **16 stalls (`4,296 ms`)**, Chrome **15 stalls (`3,959 ms`)**, peak `182.48 MiB`, `afterEndFFCount=0`, `0` errors.

## Known Limitations & Recommendation

- **Keep `512 MiB` default cache** (`256 / 512 / 1024 MiB` unchanged): even at `70.38 Mbps` under `1024 MiB`, peak disk was `444.11 MiB` (`< 512 MiB`), and `512 MiB` delivered `0` stalls across `22.40`, `45.78` (4 decoders), and `70.38 Mbps` (2 decoders).
- **`256 MiB @ 70 Mbps` limitation:** At `70.38 Mbps`, a `256 MiB` cap leaves only `~4.0 s` of ahead budget (`RetentionDegraded=true`, `Constrained=true` in `CacheStats`). While Go-level accounting (`0.00 MiB` gap), shutdown cleanup (`0.0000 MB`), and bounded restarts (`9/8` vs `59/59`) are clean with `0` low-ahead ticks in the synthetic poll loop, real dual-decoder browser playback still experiences ~`4.0–4.3 s` of stall time across a `55 s` clip. Use `512 MiB` (default) or `1024 MiB` for `>= 45–70 Mbps` streams.
- **Not tested in this pass:** 2–3 h continuous movie endurance, post-fix physical POCO X7 verification, and v2.7 multilingual audio/subtitles / System A/B helpers.
