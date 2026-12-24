# VibeSync 3D.2B | Compatibility Hardening

## Summary

Milestone 3D.2B hardens the Milestone 3D.2A audio-compatibility engine without rewriting its fMP4/HLS streaming architecture, without adding video transcoding, and without bundling or committing FFmpeg binaries.

## Changes

### 1. Embedded & External Subtitles (No Burn-In)
- **Backend extraction & caching (`backend/internal/compat/subtitles.go`):** Uses the host FFmpeg/FFprobe pair (`-protocol_whitelist file`, fixed argument arrays, no shell, 15 s timeout, Windows Job Object attached) to probe text subtitle tracks (`subrip`, `srt`, `webvtt`, `ass`, `ssa`, `mov_text`, `text`; bitmap PGS/VOBSUB/DVBSUB excluded; capped at `16` tracks) and extract selected tracks to WebVTT via `pipe:1` (capped at `4 MiB` per track). Uses exact `ffprobe` absolute stream indices (`-map 0:<streamIndex>`) so interleaved audio tracks (such as `test5.mkv` stream `8` between subtitle streams `7` and `9`) never shift selection.
- **Deduplicated RAM cache:** `SubtitleCache` deduplicates concurrent viewers requesting the same track per movie revision (single-flight `done` channel) and clears immediately on `Stop Movie`, `Change Movie`, and `End room`. `Close()` cancels any in-flight subtitle FFmpeg process.
- **Authenticated routes & proxy:** Added `GET /api/movie/{id}/subtitle/{idx}.vtt` (`backend/internal/server/http.go`, `movie.go`) with the same host cookie / per-viewer `HttpOnly` cookie / `Bearer` token authorization, `Cache-Control: no-store`, and `desktopSubtitlePattern` allowlist (`backend/desktop/movie.go`). Works for both direct MKV (`test5.mkv`, zero video/audio conversion) and E-AC-3 compat HLS playback. HLS video+audio conversion remains `-sn` (never burned in).
- **Frontend plain-text overlay & local SRT/VTT picker (`frontend/src/subtitles.ts`, `MoviePlayer.tsx`, `movie.css`):**
  - Independent subtitle selection per viewer (never broadcast over WebSocket).
  - Native `video.textTracks` remain preserved when exposed by the browser.
  - External `.srt` / `.vtt` files load strictly in-browser (`4 MiB` limit, never uploaded).
  - `sanitizeCueText()` strips ASS/SSA override blocks (`{\an8}`, `{\pos(...)}`) and HTML/WebVTT tags, decodes common entities, and renders cues purely as React text nodes (no `dangerouslySetInnerHTML`).
  - Cue selection evaluates `toSourceTime(v.currentTime, compatOffset)` so subtitle timing stays on the authoritative original movie timeline across forward, backward, and distant seeks and stays visible inside `.movie-screen` during browser and Wails fullscreen (even after controls fade under `.quiet`).

### 2. Safe OS-Locked Startup Cache Cleanup
- **Ownership lock (`backend/internal/compat/job_windows.go`, `job_other.go`):** Each `*compat.Engine` creates `<cacheRoot>/<rand16>/owner.lock` and holds a non-blocking exclusive OS lock (`LockFileEx` with `LOCKFILE_EXCLUSIVE_LOCK | LOCKFILE_FAIL_IMMEDIATELY` on Windows; `syscall.Flock` `LOCK_EX | LOCK_NB` on Unix) for its lifetime.
- **Safe orphan sweep (`backend/internal/compat/ffmpeg.go`):** On startup (`openPathsIn()`), VibeSync inspects only direct siblings matching `^[A-Za-z0-9_-]{16}$` under `VibeSync/compat/`. Symlinks, junctions, Windows reparse points (`FILE_ATTRIBUTE_REPARSE_POINT` / `FILE_FLAG_OPEN_REPARSE_POINT`), actively locked directories, directories with uncertain ownership, and unrelated user folders are skipped. Lockless matching dirs are removed only when `owner.lock` genuinely does not exist and directory `ModTime` exceeds `5 minutes`.
- **Bounded cache preserved:** `MaxCacheBytes = 256 MiB`, max 2 generations kept, 15 s grace retention remain unchanged.

### 3. Shared-IP Media Rate Limit Load Test & Tuning
- Measured `TestMediaRateLimitSharedIP` (`backend/internal/server/compat_test.go`) simulating 1-minute HLS load per viewer behind one IP (`7` join burst + `56` steady-state 2 s polls/segments + `6` seek burst = `69 req/viewer/min`):

| Case | Old Limit (`600/min/IP`) | New Limit (`1200/min/IP`) |
| --- | --- | --- |
| `3_viewers` (`207 req`) | `ok=207`, `429=0`, `unauth=403` | `ok=207`, `429=0`, `unauth=403` |
| `10_viewers` (`690 req`) | `ok=599`, **`429=91`**, `unauth=429` | **`ok=690`, `429=0`, `unauth=403`** |
| Flood (`1220` unauth reqs) | — | **`429=20`**, `/api/health` = **`200`** |

- Only the `"media"` bucket in `backend/internal/server/http.go` was raised (`600` → `1200 req/min/IP`). `"entry"` (`20/min/IP`), `"api"` (`120/min/IP`), authentication, and concurrent socket caps (`16/IP`, `128` total) remain unchanged.

### 4. FFmpeg-Unavailable Behavior & Minimal Packaging Plan
- **Immediate warning (`frontend/src/MoviePlayer.tsx`):** When `movie.compat && !movie.compat.available && route === 'audio'` and the browser has not decoded audio directly (`check !== 'decoded'`), VibeSync immediately displays `Audio compatibility is unavailable on this host (...)` and replaces `Ready` / `Checking compatibility…` with `Compatibility unavailable · Direct attempt`. Compatible files (`movie.mp4`) continue normally with `Ready`.
- **No manual install assumed / no unreviewed binaries bundled:** Development continues to use the checksum-verified LGPLv3 BtbN build under ignored `.tools/ffmpeg/`. Nothing is committed or redistributed.
- **Proposed minimal LGPLv3 Windows distribution (future release milestone):**
  - Build reproducibly with pinned FFmpeg source, `--enable-version3 --enable-shared --disable-static --disable-gpl --disable-nonfree --disable-network --disable-autodetect --disable-everything`, enabling only: demuxers (`matroska,mov,srt,ass,webvtt`), decoders (`eac3,ac3,dca,aac,subrip,srt,ass,ssa,webvtt,mov_text,text,h264`), encoder (`aac`), muxers (`hls,mp4,webvtt`), protocols (`file,pipe`), parsers (`h264,aac,ac3,dca`), and minimal bitstream filters (`aac_adtstoasc,extract_extradata` as verified by test). Omit `libopenh264`, `libvpx`, `libaom`, `libass`, hardware stacks, and network protocols.
  - Ship under `<exeDir>/runtime/ffmpeg/` (already searched by `compat.Open()`, never `PATH`) in a signed installer/portable package with: matching complete source archive/written offer, build scripts/configure flags, SHA-256 manifest, `COPYING.LGPLv3`, `COPYING.GPLv3`, third-party notices, and documented replaceable shared DLLs.
  - **Open release blockers:** Full version-matched dependency license audit and patent review for H.264, AAC, Dolby E-AC-3/AC-3, and DTS across distribution territories remain outstanding before any public redistribution.

## Automated & Live Verification Results

| Check | Result |
| --- | --- |
| Frontend Node unit tests (`movie`, `Sync`, `gestures`, `Chat`, `voice`, `mediaSlots`, `compat`, `subtitles`) | **PASS** (`35 / 35`) |
| `go vet ./...` | **PASS** (`VET_EXIT=0`) |
| Go `-race` tests (`desktop`, `compat`, `discovery`, `logs`, `room`, `server`) | **PASS** (`TEST_EXIT=0`) |
| `TestCacheLockingAndOrphanCleanup` (live sibling, unrelated dir, symlink/junction target safety, lockless fresh vs stale, forced-kill child) | **PASS** (`0.46 s`, `-race`) |
| `TestSubtitleProbeExtractAndDedup` (`test5.mkv` stream `9`, 8-way single-flight dedup → `1` extraction, cache hit, invalid index) | **PASS** (`0.27 s`, `-race`) |
| `TestMediaRateLimitSharedIP` (`3_viewers`, `10_viewers`, `flood_protection_preserved`) | **PASS** (`3.22 s`, `-race`) |
| Production build (`scripts\build.ps1 -TestDesktop`) | **PASS** (`tsc --noEmit`, Vite `hls.light-CjYkzROb.js` `115.44 kB gzipped`, `VibeSync.exe`, `vibesync-server.exe`, `VibeSync-test.exe`) |
| E2E `eac3-long-sub.mkv` (80-min compat + SRT/ASS + distant seeks `00:05:02`, `01:15:02`, `00:00:10` + independent 3-viewer selection + `403` unauth) | **PASS** (WebView2, Chromium, Chrome) |
| E2E fullscreen subtitle visibility while `.quiet` controls faded | **PASS** (`quiet: true`, `opacity: "1"`, `visible: true`, `0:05:03 / 1:20:00`) |
| E2E external local-only `.srt` (Chromium) and `.vtt` (Chrome) while Host kept `emb:0` | **PASS** |
| E2E direct `test5.mkv` (embedded `emb:0..emb:7`, `0` compat FFmpeg) & `movie.mp4` | **PASS** |
| E2E forced-kill `SIGKILL` cache cleanup on next startup | **PASS** (`7VWBpqNi3-CQzsa-` removed, `activeCount: 1`) |
| E2E FFmpeg absent (`VIBESYNC_FFMPEG_DIR` unset) on `ddp51.mkv` & `movie.mp4` | **PASS** (clear warning, no misleading `Ready`, MP4 `Ready`) |

## Known Limitations

- ASS/SSA positioning, colors, fonts, and effects simplify to plain text cues (no `libass` burn-in).
- Bitmap subtitles (PGS, VOBSUB, DVBSUB) are not extracted in this milestone.
- Subtitle extraction currently buffers up to `4 MiB` per track in RAM (cleared on movie stop/change/room end); larger tracks return HTTP `413`.
- Synthetic Playwright `Escape` did not trigger Wails' OS-level fullscreen exit keybinding during automation; exiting via `Room fullscreen` worked. Physical-keyboard `Escape` remains a manual check.
- `limits.acquire()` remains `16` concurrent media sockets per IP; extreme simultaneous HTTP/1.1 bursts from 10+ devices without keep-alive reuse may warrant follow-up testing on real Wi-Fi LAN.

## Real-Device LAN Test Checklist (Windows Host → Android / iPhone)

All physical-device checks below are **`NOT TESTED`** (emulation or loopback headless browsers do **not** satisfy this checklist).

| # | Test Scenario | Target Device(s) | Status |
| --- | --- | --- | --- |
| 1 | Join Windows host over real Wi-Fi LAN IP (`http://<host-ip>:<port>`) with room code | Android Chrome, iPhone Safari | **NOT TESTED** |
| 2 | Direct `movie.mp4` (H.264 + AAC) playback, audio, pause/resume, seek, personal volume | Android Chrome, iPhone Safari | **NOT TESTED** |
| 3 | Direct `test5.mkv` + embedded SRT selection & timing | Android Chrome, iPhone Safari | **NOT TESTED** |
| 4 | `ddp51.mkv` (H.264 + 5.1 E-AC-3) auto compatibility playback with **audible speaker/headphone AAC sound** | Android Chrome, iPhone Safari | **NOT TESTED** |
| 5 | iPhone Safari native HLS fallback (`Hls.isSupported() === false`, if applicable) vs ManagedMediaSource | iPhone Safari | **NOT TESTED** |
| 6 | Distant forward/backward seeks (`00:05:02`, `01:15:02`, `00:00:10`) with A/V sync & subtitles on original timeline | Android Chrome, iPhone Safari | **NOT TESTED** |
| 7 | External `.srt` and `.vtt` local file selection (never uploaded) | Android Chrome, iPhone Safari | **NOT TESTED** |
| 8 | Mobile fullscreen auto-hide (~3 s), wake on tap, and readable subtitle overlay above bottom edge | Android Chrome, iPhone Safari | **NOT TESTED** |
| 9 | Simultaneous 3+ physical devices + chat messages during E-AC-3 compat playback | Windows + Android + iPhone | **NOT TESTED** |
| 10 | Physical-keyboard `Escape` closes active panel before exiting Wails fullscreen | Windows desktop host | **NOT TESTED** |
| 11 | Real `AC-3` and `DTS` movie files | Windows + Android + iPhone | **NOT TESTED** |
| 12 | Live WebRTC voice call concurrently with E-AC-3 compat playback | Windows + LAN browsers | **NOT TESTED** |
| 13 | Disconnected offline LAN router (no internet) | Windows + Android + iPhone | **NOT TESTED** |

## Reproduction

```powershell
$env:VIBESYNC_FFMPEG_DIR = (Resolve-Path '.tools\ffmpeg').Path
$env:VIBESYNC_FIXTURES = (Resolve-Path '.tools').Path
go -C backend vet ./...
go -C backend test -race -count=1 ./desktop ./internal/compat ./internal/discovery ./internal/logs ./internal/room ./internal/server
node --test --experimental-strip-types frontend/src/movie.test.mjs frontend/src/Sync.test.mjs frontend/src/gestures.test.mjs frontend/src/Chat.test.mjs frontend/src/voice.test.mjs frontend/src/mediaSlots.test.mjs frontend/src/compat.test.mjs frontend/src/subtitles.test.mjs
.\scripts\build.ps1 -TestDesktop
```
