# VibeSync v2.7.2 — Multilingual Player Polish & Subtitle Synchronization Results

- **Date:** 2026-12-30
- **Branch:** `codex/mkv-phase-1`
- **Starting HEAD:** `b5298c88706f11962bfab2e00571983c40c69407` (`docs: add VibeSync v2.7.2 specifications`)
- **Protected Tag:** `sync-stable-v1-poco-x7` (`fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053`, unchanged)
- **Working Tree:** Uncommitted changes only (no commit, no push performed)
- **Cache Default:** `512 MiB` unchanged (`256 / 512 / 1024 MiB` options preserved)

---

## 1. Starting HEAD & Scope

- Confirmed `codex/mkv-phase-1` at `b5298c88706f11962bfab2e00571983c40c69407`, clean working tree matching `origin/codex/mkv-phase-1`.
- Preserved the existing Phase 3A/3B shared-video HLS architecture, Option A lock/unlock semantics, host-only Media Permissions, four modes, cache defaults, security boundaries, and SRS v2.7.2 documents untouched.

## 2. Subtitle Synchronization Root Cause & Measurements

Inspected read-only metadata and real FFmpeg/HLS seek output on `C:\Users\Divyanshu Kumar\Videos\SignalS02E01.mkv` (46:09, H.264 with B-frames `DTS = PTS - 0.083 s`, `format.start_time = 0.040 s`, variable 2–10 s GOPs, dual AAC `hin`/`kor`, dual SubRip `eng`) and compared against `eac3-long-sub.mkv` (`start_time = 0.000 s`, `DTS == PTS`).

- **Subtitle extraction itself was NOT drifting:** Across all 517 cues in `SignalS02E01.mkv` (`00:39.043` to `46:00.126`), `ffmpeg -i src -map 0:3 -c:s webvtt` had a constant **`-0.040 s`** shift vs raw packet PTS (`idx=0, 10, 100, 300, 516`), exactly equal to `-format.start_time` (`0.040 s`).
- **Actual Root Cause (Category C — HLS timeline / FFmpeg demuxer seek mismatch):**
  - `findKeyframe()` returned `ffprobe` packet `pts_time` (`kf`), and `runBatch()` passed `-noaccurate_seek -ss <kf>` while assigning `g.offset = kf`.
  - On real MKVs with B-frames and non-zero `format.start_time` (unlike synthetic `eac3-long-sub.mkv`), FFmpeg's Matroska demuxer snapped `-ss kf` **backwards onto the preceding GOP keyframe** (`2.0 s` to `10.05 s` earlier!) — while VibeSync anchored HLS `EXT-X-PROGRAM-DATE-TIME`, player `compatOffsetRef`, and subtitle lookups to the later `kf`.
  - Measured before the fix on `SignalS02E01.mkv`:

| Seek Target | `findKeyframe` (`kf`) | Actual FFmpeg Start PTS (`-ss kf`) | Before Fix Error | After Fix `compatOffset` (`rawPts - 0.040`) | After Fix Error |
| ---: | ---: | ---: | ---: | ---: | ---: |
| `45 s` (`00:45`) | `42.125 s` | `39.331 s` | **`-2.834 s`** | `45.130 s` (at seek `47 s`) | **`0 ms` cue err** |
| `600 s` (`10:00`) | `599.223 s` | `595.970 s` | **`-3.293 s`** | `rawPts - 0.040` exact | **`< 1 ms` vs frame** |
| `1200 s` (`20:00`) | `1197.279 s` | `1195.277 s` | **`-2.042 s`** | `1197.239 s` | **`0 ms` cue err** (`"It is 1989."`) |
| `1800 s` (`30:00`) | `1797.379 s` | `1790.288 s` | **`-7.131 s`** | `rawPts - 0.040` exact | **`< 1 ms` vs frame** |
| `2600 s` (`43:20`) | `2596.677 s` | `2586.667 s` | **`-10.050 s`** | `2596.637 s` (at seek `2599 s`) | **`0 ms` cue err** |

- **Audio/video packet check at `-noaccurate_seek -ss 2600`:** `v0 = 2596.677 s`, `a0 (hin) = 2596.691 s` (`+14 ms`), `a1 (kor) = 2596.691 s` (`+14 ms`).
- **Fix (no arbitrary delays):**
  - Added `FormatStartTime` to `ProbeInfo` (populated in `Probe` and `ProbeMedia`).
  - Added `parseFrameMD5StartPTS`, `probeActualSeekPTS` (~85 ms per seek using `-copyts -noaccurate_seek -ss <target> -frames:v 1 -f framemd5 pipe:1`), `findSeekStart`, and `findContinuationSeek` in [ffmpeg.go](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/backend/internal/compat/ffmpeg.go).
  - Separated `seekArg` (passed to FFmpeg `-ss`) from `startOffset` (exact `max(0, rawPts - FormatStartTime)` stored on `g.offset` and passed to `scanAndIngestBatch`). Continuation batches advance past `resumeFrom - 0.25` instead of snapping backward and duplicating a GOP.
- **Bonus windowed-mode visual fix caught during screenshot review:**
  - `.subtitle-overlay` previously lived inside `.movie-screen` with `bottom: 64px`, overlapping the taller multi-row dock in windowed mode. Moved `.subtitle-overlay` inside `.movie-surface` (`position: relative; bottom: 14px` in windowed mode; fullscreen CSS positioning above overlaid controls unchanged; pinch-zoom still transforms only `<video>`). Verified `subOverlap: false` and `subTransform: "none"`.

## 3. Language-Label Root Cause

- In `SignalS02E01.mkv`, both audio streams have accurate ISO tags (`language: "hin"`, `language: "kor"`), AND both also carry the identical release-group promotional tag `title: "HDHub4u.Ag"` (same for both `eng` subtitle streams).
- `baseAudioLabel()` previously checked `t.Title != ""` **before** `t.Language`, so both audio tracks resolved to `"HDHub4u.Ag"` and got disambiguated as `"HDHub4u.Ag · AAC #1"` / `"HDHub4u.Ag · AAC #2"`.
- **Fix** in [audio.go](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/backend/internal/compat/audio.go), [subtitles.go](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/backend/internal/compat/subtitles.go), [audioTracks.ts](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/frontend/src/audioTracks.ts), and [MoviePlayer.tsx](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/frontend/src/MoviePlayer.tsx):
  - Prioritizes `language_ietf` / `language` (case-insensitive tag lookup, BCP-47 primary subtag, expanded ISO 639-1/2 map).
  - Filters domain/URL/generic promotional titles via `isPromoOrGenericTitle` and detects identical repeated titles across tracks.
  - Neutral fallback when metadata is missing/ambiguous: **`Audio Track N · CODEC`** (e.g., `Audio Track 3 · AAC`).
  - Duplicate-language tracks disambiguate via unique meaningful title if present (e.g., `"English · Director Cut"`), otherwise `"English · AAC #1"` / `"English · AAC #2"`.
  - Clean subtitle titles keep meaningful names (`"English SRT · SUBRIP"`, `"Styled ASS · ASS · plain"`) while replacing promo titles (`"HDHub4u.Ag"`) with `"English #1 · SUBRIP"` / `"English #2 · SUBRIP"`.

## 4. Before / After Language Names

| Source | Before | After |
| --- | --- | --- |
| `SignalS02E01.mkv` audio `a0` (`hin`, title `HDHub4u.Ag`) | `HDHub4u.Ag · AAC #1` | **`Hindi`** |
| `SignalS02E01.mkv` audio `a1` (`kor`, title `HDHub4u.Ag`) | `HDHub4u.Ag · AAC #2` | **`Korean`** |
| `SignalS02E01.mkv` subtitles `s0` / `s1` (`eng`, title `HDHub4u.Ag`) | `HDHub4u.Ag · SUBRIP` | **`English #1 · SUBRIP` / `English #2 · SUBRIP`** |
| `dup_nolang.mkv` track `a0` / `a1` (`eng` AAC ×2) | `English · AAC #1` / `#2` | **`English · AAC #1` / `English · AAC #2`** |
| `dup_nolang.mkv` track `a2` (no lang, AAC) | `Track 3 (Unknown)` | **`Audio Track 3 · AAC`** |
| `tri_mixed.mkv` (`eng` / `hin` / `jpn`) | `English` / `Hindi` / `Japanese` | **`English` / `Hindi` / `Japanese`** |

Names match consistently across **Audio for Everyone** (player & Room Settings), **My Audio**, and guest read-only `Room default: <label>`.

## 5. Quick `Audio for Everyone` Player UI Behavior

- **Host view** (multi-audio movies only): compact lime-labeled `Audio for Everyone` select (`data-testid="player-room-audio-select"`) directly beside `My Audio` (`Follow Room Default (Hindi)`).
- **Guest view:** NO `Audio for Everyone` control rendered (`count === 0`). Only `My Audio` appears.
- **Single authoritative state:** Both `player-room-audio-select` and Room Settings `room-audio-select` read `roomAudio.id` and emit the existing `default-audio` WebSocket command (no duplicate state, same host-only server authorization, zero `Playback.Revision` / `compatGen` changes).
- **Responsive bounds (`clipped: []`):** verified at `1280×720` (host & guest), `412×915` (portrait guest), `915×412` (landscape guest), and `800×360` (inside `room_audio.cjs` / `verify_controls_layout.cjs`).

## 6. Visual Screenshots

Local gitignored artifacts (`tests/reports/shots/player-polish/`):
- `polish_host_desktop.png`: Host WebView2 on `SignalS02E01.mkv` showing `Audio for Everyone: Hindi`, `My Audio · Hindi: Follow Room Default (...`, `English #1 · SUB...`, `Change Movie`, `Stop Movie`, `Unlocked`, `Fill`, `Fullscreen` (zero clipping; captured mid-seek `"Syncing…"`).
- `polish_guest_desktop.png`: Guest Chrome on `SignalS02E01.mkv` at `19:59 / 46:09` with crisp `"It is 1989."` subtitle positioned cleanly inside the video frame above the dock (`subOverlap: false`).
- `polish_guest_mobile_portrait.png`: `412×915` portrait guest, all controls unclipped and aligned across 3 clean rows.
- `polish_guest_mobile_landscape.png`: `915×412` windowed landscape guest, `scrollW: 885, clientW: 885` (zero horizontal overflow).

## 7. Option A Regression Results

Verified in `node tests/e2e/verify_multilingual_audio.cjs --room` (**18/18 matrix rows PASS**, `errors: []`, `gen: 1 → 1`):
- `initial` (`[445, 445]`), `Hindi locked` (`[879, 879]`), `late join` (`4×879`), `reconnect Hindi` (`4×879`), `overrides` (`[879, 879, 445, 1043]`), `Japanese default` (`[1043, 1043, 445, 1043]`), `host personal` (`[445, 1043, 445, 1043]`), **`quick host player default`** (`[445, 445, 445, 1043]`, `276 ms`, spread `0.3 s`), `locked` (`4×445`), `unlocked` (`4×445`), `still following` (`4×445`), `manual Japanese` (`[445, 445, 445, 1043]`), `paused lock seek Hindi unlock` (`4×879`), `missed lock` (`4×879`), `reconnected after lock` (`4×879`), `reload` (`4×879`), `recovered Japanese` (`[879, 879, 879, 1043]`, 1 retry, `2664 ms`), `replacement` (`4×879`).

## 8. Media Authorization Results

- `verify_media_permissions.cjs`: **PASS** (`genBefore=1, genAfter=1, sub403Disable=403, sub403Audio=403, sub200=200`).
- `verify_client_trust.cjs`: **PASS** (`cache=403, admin=403, open=403`).
- `room_audio.cjs`: 3 explicit blocked rendition probes returned `[403, 403, 403]`; guest has `0` `player-room-audio-select` and `0` `room-audio-select` controls.
- `desktop/auth_audit_test.go` and `server/multiaudio_test.go`: **PASS** under `-race`.

## 9. Cache & Synchronization Measurements

- **Phase 3A `verify_multilingual_audio.cjs`:** `maxFFmpeg = 1`, `ffmpeg.exe` RAM `28.1 MiB` (`2.58 s` CPU), `VibeSync-test.exe` RAM `86.4 MiB`, cache `8.49 MiB` across `256/512/1024 MiB`, `afterCacheBytes = 0`.
- **Phase 3B `verify_multilingual_audio.cjs --room`:** `maxFFmpeg = 1`, peak cache `17,137,664 B` (`16.3 MiB`), `965` requests, `errors: []`, `afterCacheBytes = 0`, source-position spread `0.0–0.6 s`, quick host default switch `276 ms`.
- **Stage 6 stress (`VIBESYNC_STRESS=1`):** `TestStressBudgetMatrix` **PASS** (all 24 limit/bitrate/lag cells), `TestStressF11N3FaultAndRecovery` **PASS** (`33.71 s`: N3 eviction, F11 zero restart loops + auto-recovery, 9.5 s pause + resume, 15 rapid seeks `seekErrs=0`, orphan recovery).
- **Stray processes:** `STRAY_PROCS=0`.

## 10. Full Automated Test Results

| Suite | Result | Details |
| --- | --- | --- |
| `npm --prefix frontend test` | **PASS** | `68/68` unit tests (`749.18 ms`) |
| `npm --prefix frontend run build` (`tsc --noEmit && vite build`) | **PASS** | `742 ms` (`hls` lazy chunk unchanged `579.17 kB`) |
| `scripts\build.ps1 -TestDesktop` | **PASS** | Rebuilt `VibeSync.exe`, `vibesync-server.exe`, `VibeSync-test.exe` |
| `scripts\test.ps1 -Race -All` | **PASS** | `desktop` (46.7%), `compat` (70.6%, incl. `TestDeterministicBFrameSeekAndPromoLabels` & `TestSignalMetadataAndSeekAlignment`), `discovery` (46.1%), `logs` (73.8%), `room` (76.1%), `server` (82.0%) |
| `verify_player_polish.cjs` (`SignalS02E01.mkv`) | **PASS** | Clean labels, quick control sync, `cueErr: 0` at `47s`/`1200s`/`2599s`, audio switch, reload, `subOverlap: false`, `httpErrors: []` |
| `verify_multilingual_audio.cjs` | **PASS** | Suites 1–4, real FFT, `Audio Track 3 · AAC`, `maxFFmpeg=1`, `afterCacheBytes=0` |
| `verify_multilingual_audio.cjs --room` | **PASS** | 18/18 Option A matrix incl. quick host control, `errors: []` |
| `verify_media_permissions.cjs` | **PASS** | `403` / `200` subtitle gating, zero FFmpeg restart |
| `verify_client_trust.cjs` | **PASS** | `cache/admin/open = 403` |
| `verify_invite_flow.cjs` | **PASS** | Cases A/B/C/D1/D2 + multi-room |
| `verify_controls_layout.cjs` | **PASS** | Zero overlaps/clipping across 915×412, 800×360, 412×915, 1280×720 |
| `verify_mobile_polish.cjs` | **PASS** (after rerun) | Timed out once on WebView2 `Pause` actionability inside heavy batch; standalone batch exited `0` (`MOBILE_POLISH_ALL_PASS`) |
| `verify_pinch_zoom.cjs` | **PASS** | Confirmed `subTransform: "none"` after moving `.subtitle-overlay` into `.movie-surface` |
| `voice-test.cjs` | **PASS** | Chrome/app tones, volume, deafen, selective listening, permission revoke |
| `stability-test.cjs edges` | **PASS** (after rerun) | 1 transient `< 0.2 s` catch-up miss inside heavy batch; standalone batch exited `0` (`PASS clock, controls, ordering, boundary, subtitles, buffering and reload`) |
| Stage 6 `TestStressBudgetMatrix` + `TestStressF11N3FaultAndRecovery` | **PASS** | `34.124 s` |

## 11. Remaining Limitations

- **Physical devices NOT TESTED:** Real POCO X7 / Android Chrome / iOS Safari playback, native HLS switching, and physical speaker lip-sync remain unverified (all E2E runs used Windows WebView2 + headless Chrome emulation on one host).
- **VLC side-by-side visual comparison:** Ground-truth subtitle verification used `ffmpeg`-extracted WebVTT from `SignalS02E01.mkv` and real frame PTS checks; VLC GUI was not installed on this PC (`C:\Program Files\VideoLAN\VLC\vlc.exe` absent).
- **`format.start_time` minor offset (`40 ms`):** `SignalS02E01.mkv` video starts at `0.083 s` while audio/WebVTT start at `0.000 s` relative to `format.start_time` (`40–83 ms` difference, within 2 video frames; no global delay added).
- **Direct HEVC playback (`Tere.Ishk.Mein.2025...mkv`):** HEVC remains on direct play (no video transcoding in scope).
- **Not DRM / >8 tracks / System A/B:** Existing architectural boundaries remain unchanged.

## 12. Files Changed

**Modified (10):**
- `backend/internal/compat/audio.go`
- `backend/internal/compat/audio_test.go`
- `backend/internal/compat/ffmpeg.go`
- `backend/internal/compat/subtitles.go`
- `frontend/src/MoviePlayer.tsx`
- `frontend/src/audioTracks.ts`
- `frontend/src/movie.css`
- `tests/e2e/room_audio.cjs`
- `tests/e2e/verify_multilingual_audio.cjs`
- `tests/unit/audioTracks.test.mjs`

**Added (2):**
- `tests/e2e/verify_player_polish.cjs`
- `tests/reports/v2_7_2_player_polish_subtitle_results.md` (this report)

## 13. Final Git Status

- Branch: `codex/mkv-phase-1...origin/codex/mkv-phase-1`
- HEAD: `b5298c88706f11962bfab2e00571983c40c69407`
- Tag `sync-stable-v1-poco-x7`: `fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053`
- `git diff --stat`: `10 files changed, 450 insertions(+), 57 deletions(-)` (+ 2 new untracked files in `tests/`)
- `git diff --check`: exit `0`
- **No commit and no push performed.** Ready for review before checkpointing.
