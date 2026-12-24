# VibeSync 3D.2A | Host-Side Audio Compatibility Engine

## Summary

Milestone 3D.2A adds automatic host-side audio compatibility playback for MKV movies containing stream-copyable H.264 video paired with unsupported audio codecs (`E-AC-3`; same rule table covers `AC-3` and `DTS`). Direct byte-range streaming remains the default for compatible MP4, M4V, WebM, and MKV files. No video transcoding (`MP42` or otherwise), HTTPS/certificate generation, or FFmpeg binary redistribution is included in this milestone.

## Architecture

- **Detection & decision:** Container headers from Milestone 3D.1 feed `compat.NeedsAudioCompat(tracks)` (`backend/internal/compat/ffmpeg.go`). When H.264 is paired with `E-AC-3`, `AC-3`, or `DTS`, the host probes the approved local file with `ffprobe` and initializes an on-demand compatibility session. Clients still inspect local capability via `shouldUseCompat()` (`frontend/src/compat.ts`), so browsers capable of direct decode keep direct playback.
- **Conversion pipeline:** One shared `ffmpeg` process per room copies H.264 bit-for-bit (`-c:v copy`), converts the selected audio stream to stereo AAC-LC (`48 kHz`, `192 kbps`), and outputs keyframe-aligned 2-second fragmented MP4/HLS event playlists (`-readrate 4 -readrate_initial_burst 10`, `-hls_flags temp_file`, `MaxCacheBytes = 256 MiB`, max 2 generations kept, 15 s grace retention). No full-file pre-conversion and no full-movie RAM buffering are performed.
- **Seeking & authoritative timeline:** Distant seeks use `ffprobe` packet `flags` containing `'K'` (avoiding mid-GOP audio trimming / A-V desync under `-c:v copy`), launch a new unique generation `g{N}` with `-ss <keyframe>` and `-avoid_negative_ts make_zero`, and publish `Movie.Compat.Generation` and `Movie.Compat.Offset`. The player maps local HLS timestamps back to authoritative movie seconds (`H:MM:SS`) via `toSourceTime()` / `toLocalTime()`.
- **Player engine selection:** `chooseHlsEngine()` prefers the locally bundled lazy chunk `hls.js/light` (`1.7.5`, Apache-2.0, `enableWorker: false`, `362.89 kB` / `115.44 kB` gzipped) whenever `Hls.isSupported()` is true, because Chromium/Chrome/WebView2 `159` report `canPlayType('application/vnd.apple.mpegurl') === "maybe"` even when native HLS fails to parse certain fMP4/EVENT streams (`MEDIA_ERR_SRC_NOT_SUPPORTED` / `DEMUXER_ERROR_COULD_NOT_PARSE`). Native HLS remains the fallback when MSE is unavailable (e.g., older Safari/iOS).
- **Security:** Fixed `exec.CommandContext` argument arrays (no shell), `-protocol_whitelist file`, absolute FFmpeg lookup (`VIBESYNC_FFMPEG_DIR` or `<exeDir>/runtime/ffmpeg`, never `PATH`), strict `gen`/`asset`/`viewer` allowlists, per-viewer `HttpOnly` cookie / host cookie / `Bearer` authentication on every playlist and segment request, `Cache-Control: no-store`, desktop proxy allowlist (`desktopCompatPattern`), separate `"media"` rate-limit bucket, and Windows Job Object (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`). CSP adds only `media-src 'self' blob:` for `hls.js` MSE while keeping `script-src`, `worker-src`, and `default-src` locked to `'self'`.

## Verified Tooling & Licensing Status

**Development only — hold redistribution.**

| Component | Version / Source | Digest / License | Status |
| --- | --- | --- | --- |
| FFmpeg dev build | BtbN `ffmpeg-n8.1.4-43-gfc652537fd-win64-lgpl-shared-8.1.zip` (`autobuild-2026-12-23-12-40`), ignored in `.tools/ffmpeg/` | SHA-256 `046d88b422db18a2cc5b6dc965f2efbaba7d199227bf2ed190b619654f4ddfc7`; LGPLv3 shared (`--enable-version3 --enable-shared --disable-static`, no `--enable-gpl`, no `--enable-nonfree`) | Not committed, not bundled, not redistributed |
| `hls.js` | `1.7.5` (`frontend/package.json`) | Apache-2.0 (`LICENSE` verified) | Bundled lazily in frontend dist |

### Release Blockers (Before Redistribution)

1. **Minimal reproducible FFmpeg build:** Replace the daily BtbN build (`161.1 MiB` unpacked) with an archived, reproducible, minimal LGPLv3 shared build omitting network stacks, hardware stacks, unused codecs, and `libopenh264` (see `DOCUMENTATION/MILESTONE_3D_2B.md` for packaging spec).
2. **LGPLv3 compliance & notices:** Ship matching complete source/patches/build scripts (or compliant written offer), `COPYING.LGPLv3`, `COPYING.GPLv3`, third-party notices, and replaceable shared DLLs under `<exeDir>/runtime/ffmpeg/`.
3. **Codec patents:** Source licenses do not grant patent clearance. H.264, AAC, Dolby E-AC-3/AC-3, and DTS patent obligations must be reviewed per distribution model and territory before public release.

## Measured Results (Windows 11, One Host + Three Viewers)

- **Engines:** WebView2 `159.0.4402.78` (host), Chromium `159.0.8154.6`, Chrome `159.0.8154.113`. All 3 confirmed on `hls.js` (`blob:` `currentSrc`), zero CSP errors.
- **Bit-for-bit H.264 stream-copy (`ddp51.mkv`):** `SRC_VHASH == OUT_VHASH == 0,v,SHA256=0aafbca141eb38ad46a6d364e51de8ab57e604ea6f2664d9bd01200512af549e`; output audio `aac LC 48000 Hz stereo`.
- **Keyframe lookup (`eac3-long.mkv`, 80 min):** `55–73 ms` via `ffprobe` packet `flags` containing `'K'`; start A/V sync delta `10 ms` (`v=0.000000`, `a=0.010000`).

| Scenario | Startup / Seek Delay | FFmpeg Procs | FFmpeg CPU | Working Set | Cache Size | Result |
| --- | --- | --- | --- | --- | --- | --- |
| `ddp51.mkv` (1080p H.264 + 5.1 E-AC-3) | `2642 ms` | `1` (shared) | `1.25 s` | `26.1 MB` | `2.96 MB` | **PASS** — 60–66 frames @ 1920×1080, AAC peaks `0.04684` / `0.01836` (vol `0.5`) / `0.04977`, unauth `403` |
| `eac3-long.mkv` (80-min, `0:00:00 / 1:20:00`) | — | `1` | `0.766 s` | `24.0 MB` | — | **PASS** — playback & real-time chat during compat |
| Seek `00:05:02` (BLUE) | `2264 ms` | `1` | `1.562 s` | `24.7 MB` | `3.85 MB` | **PASS** — 30 frames each, `t=6.76/6.76/6.76`, `0:05:07 / 1:20:00` |
| Seek `01:15:02` (GREEN) | `2263 ms` | `1` | `1.766 s` | `24.5 MB` | `1.37 MB` | **PASS** — 30 frames each, `t=6.75/6.75/6.77`, `1:15:07 / 1:20:00` |
| Seek `00:00:10` (DARK) | `2267 ms` | `1` | `1.203 s` | `24.7 MB` | `1.42 MB` | **PASS** — 30 frames each, `t=6.76/6.77/6.78`, `0:00:15 / 1:20:00` |
| Pause / Resume | — | `1` | — | — | — | **PASS** |
| `Stop Movie` (confirm flow) | — | `0` | — | — | — | **PASS** |
| `vp9-opus-720p-5s.mkv` (direct MKV) | — | `0` | — | — | — | **PASS** — 29–33 frames, peaks `0.126` |
| `movie.mp4` (direct MP4) | — | `0` | — | — | — | **PASS** — 10 frames, peaks `0.02012` |
| `End room` cleanup | — | `0` | — | — | `0 bytes` | **PASS** |

## Automated Checks (3D.2A)

- **Frontend unit tests:** `32 / 32 PASS` (`movie`, `Sync`, `gestures`, `Chat`, `voice`, `mediaSlots`, `compat`).
- **Go `vet` + `-race`:** **PASS** across `desktop`, `internal/compat`, `internal/discovery`, `internal/logs`, `internal/room`, `internal/server`.
- **Production build (`scripts\build.ps1 -TestDesktop`):** **PASS** (`tsc --noEmit`, Vite, `VibeSync.exe`, `vibesync-server.exe`, `VibeSync-test.exe`).

## Known Limitations & Follow-Ups (Addressed or Tracked in 3D.2B)

- Hard-kill orphan cache dirs (addressed in 3D.2B with OS-level `owner.lock` sweep).
- Embedded subtitle extraction during direct MKV and compat HLS playback (addressed in 3D.2B).
- 10-viewer shared-IP `600 req/min/IP` exhaustion (measured and tuned in 3D.2B).
- Clear immediate warning when FFmpeg is absent (addressed in 3D.2B).
- **NOT TESTED:** Physical Android/iPhone devices, Safari native HLS fallback, multi-device Wi-Fi LAN streaming, physical acoustic speakers, real AC-3/DTS movie files, live WebRTC voice call concurrently with compat playback, `MP42`/video transcoding, and offline HTTPS/certificates.

## Reproduction

```powershell
$env:VIBESYNC_FFMPEG_DIR = (Resolve-Path '.tools\ffmpeg').Path
$env:VIBESYNC_FIXTURES = (Resolve-Path '.tools').Path
go -C backend vet ./...
go -C backend test -race -count=1 ./desktop ./internal/compat ./internal/discovery ./internal/logs ./internal/room ./internal/server
node --test --experimental-strip-types frontend/src/movie.test.mjs frontend/src/Sync.test.mjs frontend/src/gestures.test.mjs frontend/src/Chat.test.mjs frontend/src/voice.test.mjs frontend/src/mediaSlots.test.mjs frontend/src/compat.test.mjs
.\scripts\build.ps1 -TestDesktop
```
