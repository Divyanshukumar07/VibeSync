# VibeSync v2.7 — Phase 3A: Independent Multilingual Audio Results

- **Date:** 2026-12-25
- **Branch:** `codex/mkv-phase-1` (`[ahead 1]` vs `origin/codex/mkv-phase-1`, not pushed)
- **Base Commit:** `ab0c61b9c956a008f97a258fc9124ff69132456f` (`feat: add host media permissions`)
- **Protected Tag:** `sync-stable-v1-poco-x7` (`fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053`, unchanged)
- **Working Tree:** Uncommitted Phase 3A changes (awaiting review; no commit or push performed)
- **Cache Default:** `512 MiB` unchanged (`256 / 512 / 1024 MiB` options preserved)

---

## 1. Executive Summary

VibeSync now supports genuine per-viewer independent audio-language playback for multi-track H.264 movies over a **shared-video HLS** architecture:

- **One FFmpeg process (`maxFFmpeg = 1`)** stream-copies video once (`-map 0:v:0 -c:v copy`) and emits separate fMP4 audio renditions (`a0`..`a7`, max 8 tracks).
- Compatible stereo 48 kHz AAC tracks use `-c:a copy`; other supported tracks (`eac3`, `ac3`, `dts`/`dca`, `mp3`, `opus`, multi-channel/non-48 kHz `aac`) transcode to stereo 48 kHz AAC-LC (`192 kbps`).
- Viewers independently decode distinct audio tracks simultaneously on the same authoritative room clock (measured **0.04 s** max skew across Host + 2 Chrome guests decoding `445 Hz`, `738 Hz`, and `1043 Hz`).
- Phase 2 host-only `Media Permissions` (`disable-both`, `audio-only`, `subtitles-only` default, `enable-both`) are enforced server-side on master playlists, audio media playlists, init files, and segments (`403 Forbidden` when restricted) without restarting FFmpeg or altering playback revisions.

## 2. Architecture Overview

- **Single-track movies untouched:**
  - Direct-playable 1-track MP4/MKV/WebM use HTTP Range streaming unchanged.
  - Unsupported 1-track audio (`eac3`/`ac3`/`dts`) continues using the existing muxed fMP4/HLS path (`batch.m3u8`, `init.mp4`, `seg-*.m4s`).
- **Multi-track H.264 movies (`len(AudioTracks) >= 2`):**
  - `Engine.ProbeMedia` enumerates up to `MaxAudioTracks = 8` streams (`index`, `codec_name`, `language`, `title`, `disposition.default`, `channels`, `sample_rate`, `start_time`) and sets `MultiAudio = true`.
  - A single `Session` generation runs one FFmpeg command writing `video.m3u8` / `v-init.mp4` / `v-seg-%05d.m4s` and per-track `a{k}.m3u8` / `a{k}-init.mp4` / `a{k}-seg-%05d.m4s`.
  - `index.m3u8` is dynamically rendered as an HLS v7 master playlist referencing `video.m3u8` and `#EXT-X-MEDIA:TYPE=AUDIO` renditions. When `!allowAudio`, `index.m3u8` advertises **only** `a<defaultIdx>.m3u8`.
  - `RewritePlaylistViewer` appends `?viewer=<id>` to `video.m3u8`, `a[0-7].m3u8`, `#EXT-X-MEDIA:...URI="..."`, `#EXT-X-MAP:URI="..."`, and segment entries in the HTTP delivery layer, keeping stored manifests viewer-agnostic for future System A/B work.
  - `renditionStream` slices and expires audio segments in parallel with the video sliding window; `totalDiskLocked()` and `hasRefsLocked()` include both video and all audio renditions.
- **No per-viewer FFmpeg or independent movie clocks:** Switching audio changes only the client's active `hls.audioTrack` index on the existing `<video>` element.

## 3. `hls.js` Migration & Bundle Delta

`hls.js` **1.7.5** (full build, including alternate-audio controller and `dist/hls.d.ts`) was already installed in `frontend/node_modules/hls.js`. No package upgrade or `npm install` was required.

- Switched dynamic import in `frontend/src/compat.ts` from `hls.js/light` to `hls.js` (still lazy-loaded only when compat/multi-audio HLS is active; direct-play movies never download it).
- Removed obsolete `frontend/src/hls-light.d.ts`.

| Asset | Before (`hls.js/light`) | After (`hls.js` full) | Delta |
| --- | ---: | ---: | ---: |
| Lazy HLS chunk | `362,892 B` (`hls.light-CjYkzROb.js`) | `579,172 B` (`hls-z5IK2d05.js`, gzip `180.58 kB`) | `+216,280 B` (`+211.2 KiB`) |
| Main JS chunk | `325,839 B` (`index-Ct5VA_OW.js`) | `328,770 B` (`index-B2Y8pyKD.js`, gzip `101.69 kB`) | `+2,931 B` (`+2.9 KiB`) |
| CSS chunk | `42,510 B` (`index-CttSfs4O.css`) | `43,010 B` (`index-kcJwnFEH.css`, gzip `7.53 kB`) | `+500 B` |

## 4. Track Discovery & Labeling

Implemented in [audio.go](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/backend/internal/compat/audio.go):

- Stable rendition IDs (`a0`..`a7`); raw container `StreamIdx` is unexported (`json:"-"`).
- `buildAudioLabels` resolves display names from `title` → ISO language name map → `Track N (Unknown)`, and disambiguates duplicate labels as `"<Base> · <CODEC> #N"`.
- HLS attribute values are stripped of control chars, `"`, `\`, and `,` via `cleanHLSAttr`.
- `HasMultiAudioHint` triggers `ProbeMedia` even when a container declares only AAC tracks (e.g., `dup_nolang.mkv`), while keeping `m.Compat = nil` if direct-play fallback is appropriate (e.g., non-H.264 video).
- Verified fixtures in `.tools/multilang/` (gitignored):
  - `dual_eac3.mkv`: H.264 + `eng` E-AC-3 (440 Hz, default) + `hin` E-AC-3 (880 Hz).
  - `tri_mixed.mkv`: H.264 + `eng` AAC (440 Hz, default) + `hin` E-AC-3 (740 Hz) + `jpn` AC-3 (1046 Hz) + embedded SRT (`TriCueStart`/`TriCueMid`).
  - `dup_nolang.mkv`: H.264 + 2× duplicate `eng` AAC (440 Hz, 660 Hz) + missing-language AAC (990 Hz).
  - `dual_longgop.mkv`: H.264 (6 s GOP) + `eng` E-AC-3 (440 Hz) + `hin` E-AC-3 (880 Hz).

## 5. Bugs Caught & Fixed During Verification

1. **Direct-play bypass on mixed-codec multi-audio files (`tri_mixed.mkv`, `dup_nolang.mkv`):**
   - Initially `shouldUseCompat` returned `false` when track 0 was AAC because Chrome reported `initialRoute = 'direct'`, causing `g1` and `g2` to play raw `/api/movie/<id>` (`445 Hz`) with zero `/compat/` requests.
   - **Fix:** Updated [compat.ts](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/frontend/src/compat.ts) so `shouldUseCompat` returns `true` when `compat.multiAudio && audioTracks.length >= 2 && available && generation` (checked before `check === 'decoded'`). Also aligned `isMultiAudio` in [MoviePlayer.tsx](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/frontend/src/MoviePlayer.tsx) with `compatActive` and made `data-active-audio` report only confirmed `hls.audioTracks[hls.audioTrack]` URLs.
2. **Portrait-phone bottom controls clipping on multi-audio movies (`412×915`):**
   - Visual inspection of `tri_mobile_guest_late.png` showed the `Room fullscreen` button clipped off the right edge because `.dock-secondary` used `flex-wrap: nowrap` once `.dock-audio` was added.
   - **Fix:** Updated [movie.css](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/frontend/src/movie.css) to allow wrapping via `:has(.movie-actions, .dock-audio)` on narrow (`<= 720px`) and short landscape (`<= 540px`) viewports, and added an explicit bounding-box clip assertion to `verify_multilingual_audio.cjs`. Re-inspected `tri_mobile_guest_late.png`: `Japanese`, `CC off`, mic, deafen, chat, notifications, settings, `Fill`, and `Fullscreen` all fit cleanly with zero clipping or truncation.
3. **Phase 2 E2E test selector matched updated prose (`verify_media_permissions.cjs`):**
   - Removing `"(Phase 3)"` from `mediaPermissions.ts` put `"audio language"` inside two radio labels, causing `getByLabel(/Audio track|Audio language/i)` to match 2 radios on single-track `eac3-long-sub.mkv`.
   - **Fix:** Changed line 77 of [verify_media_permissions.cjs](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/e2e/verify_media_permissions.cjs) to assert `host.getByTestId('audio-language-select').count() === 0`.
4. **TypeScript enum & import strictness:**
   - Replaced nonexistent `'audioFragLoadError'` check with `Hls.ErrorDetails.AUDIO_TRACK_LOAD_ERROR`, `Hls.ErrorDetails.AUDIO_TRACK_LOAD_TIMEOUT`, and `Hls.ErrorDetails.FRAG_LOAD_ERROR && data.frag?.type === 'audio'`.
   - Kept [audioTracks.ts](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/frontend/src/audioTracks.ts) self-contained for both `tsc` and Node `--experimental-strip-types`.

## 6. Per-Viewer Audio Switching Verification (Real Web Audio FFT)

Test: [verify_multilingual_audio.cjs](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/e2e/verify_multilingual_audio.cjs) (real `VibeSync-test.exe` WebView2 host + headless Chrome guests + `AudioContext` `AnalyserNode` `fftSize=4096`).

### Suite 1 — `dual_eac3.mkv` (E-AC-3 English 440 Hz + Hindi 880 Hz)
- Default `subtitles-only`: `dock-audio` disabled on host & guest; direct fetch of `a1.m3u8` and `a1-seg-00000.m4s` returned **`403 / 403`**.
- Host enables `enable-both`: `genBefore = 1`, `genAfter = 1` (zero FFmpeg restart), `seekRevision` unchanged.
- Initial decoded tones: Host **`445 Hz`**, Guest 1 **`445 Hz`**.
- Guest 1 switches mid-playback to `a1` (`Hindi`): Guest 1 **`879 Hz`** (`t: 3.05 → 3.59`, personal volume **`0.4`** preserved), Host stayed **`445 Hz`**.
- Host pauses → Guest 1 switches `a1 → a0` → Host resumes: Guest 1 **`445 Hz`**.
- Guest 1 switches back to `a1`, Host seeks forward (`18.52s`) and backward (`6.49s`): Guest 1 **`879 Hz`** both times.
- Mid-playback revoke (`disable-both`): Guest 1 reverted to **`445 Hz`**, `dock-audio` disabled, direct fetch of `a1.m3u8` & `a1-seg-00000.m4s` returned **`403 / 403`**.
- Switch to `audio-only`: Guest 1 saved preference `a1` restored automatically (**`879 Hz`**), subtitles remained disabled.

### Suite 2 — `tri_mixed.mkv` (AAC 440 Hz + E-AC-3 740 Hz + AC-3 1046 Hz + Embedded SRT)
- Simultaneous 3-viewer decoded FFT:
  - Host (`a0`, English): **`445 Hz`** (`-37 dB`, `t=2.86 s`, `readyState=4`)
  - Guest 1 (`a1`, Hindi): **`738 Hz`** (`-36 dB`, `t=2.84 s`, `readyState=4`)
  - Guest 2 (`a2`, Japanese): **`1043 Hz`** (`-36 dB`, `t=2.82 s`, `readyState=4`)
  - **Max inter-viewer skew:** **`0.04 s`**
- Independent subtitles: Guest 1 enabled `emb:0` and rendered **`TriCueMid`** after seek to `15s`; Guest 2 remained at **`0`** cues.
- Late joiner (mobile `412×915`): joined at `t=20.72 s` (`445 Hz`, `a0`), switched to `a2` → **`1043 Hz`** (`t=21.26 s`), `Fullscreen` button clip check passed (`clipped: false`).
- Guest 1 reload/reconnect: retained `enable-both` and decoded **`445 Hz`**.

### Suite 3 — `dup_nolang.mkv` (All-AAC Copy, Duplicate & Unknown Labels)
- Discovered options: `["English · AAC #1", "English · AAC #2", "Track 3 (Unknown)"]`
- Decoded FFT: **`[445 Hz, 656 Hz, 984 Hz]`** (target `440 / 660 / 990 Hz`).

### Suite 4 — `dual_longgop.mkv` (6 s GOP Dual E-AC-3)
- Host **`445 Hz`**, Guest **`879 Hz`**, seek to `12s` decoded **`879 Hz`** (`v.currentTime = 5.33 s` generation-local time after 6 s keyframe alignment).

## 7. Server-Side Security & Permission Enforcement

Verified in [audio_test.go](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/backend/internal/compat/audio_test.go), [multiaudio_test.go](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/backend/internal/server/multiaudio_test.go), and [verify_client_trust.cjs](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/tests/e2e/security/verify_client_trust.cjs):

- `subtitles-only` / `disable-both`: `index.m3u8` exposes only `a<defaultIdx>.m3u8`; direct requests to `a1.m3u8`, `a2.m3u8`, `a1-seg-00000.m4s`, `a2-init-0.mp4` return **`403`**.
- `enable-both`: `video.m3u8`, `a0.m3u8`, `a1.m3u8`, `a2.m3u8`, segments return **`200`** with unchanged `Playback.Revision`, `Playback.SeekRevision`, and `Movie.Compat.Generation`.
- Approved guest calling `ApplyMediaPermissions` or `/api/admin` `media-mode` returns denied/`403`; unauthenticated `a1.m3u8` returns **`403`**.
- Desktop proxy (`backend/desktop/movie.go`) allows matching multi-audio assets via `desktopCompatPattern` while keeping same-origin/loopback/secret checks intact.
- `AssetPattern` rejects `a8.m3u8`, path traversal, and temp files; `osOpenRegular` rejects symlinks/reparse points.

## 8. Process, CPU, RAM & Cache Measurements

Measured during Suite 2 (`tri_mixed.mkv`, Host + 2 desktop Chrome guests decoding 3 distinct languages simultaneously):

| Metric | Measured Value |
| --- | --- |
| Concurrent `ffmpeg.exe` processes (`maxFFmpeg`) | **`1`** |
| `ffmpeg.exe` CPU / WorkingSet RAM | `2.03 s` / `29,450,240 B` (`28.1 MiB`) |
| `VibeSync-test.exe` CPU / WorkingSet RAM | `4.61 s` / `89,174,016 B` (`85.0 MiB`) |
| Cache used @ `256 MiB` limit | `8,904,704 B` (`8.49 MiB`, `workerState: "producing"`) |
| Cache used @ `512 MiB` limit (default) | `8,904,704 B` (`8.49 MiB`, `workerState: "producing"`) |
| Cache used @ `1024 MiB` limit | `8,904,704 B` (`8.49 MiB`, `workerState: "producing"`) |
| On-disk cache bytes after `End room` | **`0 B`** |
| Stray `ffmpeg` / `VibeSync*` processes after run | **`0`** |

## 9. Automated Test & Regression Results

| Suite | Result | Details |
| --- | --- | --- |
| `npm --prefix frontend test` | **PASS** | `67/67` unit tests (`642.78 ms`) |
| `npm --prefix frontend run build` (`tsc --noEmit && vite build`) | **PASS** | `366 ms` |
| `scripts\build.ps1 -TestDesktop` | **PASS** | Built `VibeSync.exe`, `vibesync-server.exe`, `VibeSync-test.exe` |
| `scripts\test.ps1 -Race -All` (`go vet` + `-race`) | **PASS** | `desktop` (47.2%), `compat` (70.6%), `discovery` (46.1%), `logs` (68.9%), `room` (80.0%), `server` (81.9%) |
| `verify_multilingual_audio.cjs` | **PASS** | Suites 1–4, real FFT, `maxFFmpeg=1`, `clipped: false`, `afterCacheBytes=0` |
| `verify_media_permissions.cjs` | **PASS** | `genBefore=1, genAfter=1, sub403Disable=403, sub403Audio=403, sub200=200` |
| `verify_client_trust.cjs` | **PASS** | `cache=403, admin=403, open=403` |
| `verify_invite_flow.cjs` | **PASS** | All cases A/B/C/D1/D2 + multi-room |
| `verify_mobile_polish.cjs` | **PASS** | Direct + sliding HLS buffered ranges, 915×412 / 800×360 / 412×915, WS reconnect, Escape order |
| `verify_controls_layout.cjs` | **PASS** | Zero overlaps/clipping across 915×412, 800×360, 412×915, 1280×720 |
| `verify_pinch_zoom.cjs` | **PASS** | 1.0×–3.0× pinch/pan, Fit/Fill, HLS seek survival, movie-change reset |
| `voice-test.cjs` | **PASS** | Chrome/app tones, 35% vol, deafen/undeafen, selective listening, permission revoke |
| `stability-test.cjs edges` | **PASS** (1 transient miss in batch) | First run immediately after heavy E2E batch missed `< 0.2s` buffering catch-up; standalone re-run exited `0` (`PASS clock, controls, ordering, boundary, subtitles, buffering and reload`) |

## 10. Visual Verification Artifacts

Local gitignored screenshots (`tests/reports/shots/multilingual/`):
- `tri_host_desktop.png`: Host WebView2 on `tri_mixed.mkv` (`English`, `CC off`, `Change Movie`, `Stop Movie`, `Unlocked`).
- `tri_guest1_hindi_sub.png`: Guest 1 Chrome (`Hindi`, `English SRT · SUB`, live `TriCueMid` cue at `0:17 / 0:30`).
- `tri_mobile_guest_late.png`: Mobile `412×915` late joiner (`Japanese`, `CC off`, `Fill`, `Fullscreen` all cleanly aligned after CSS fix).

## 11. Changed Files

**Modified (13):**
- `backend/desktop/movie.go`
- `backend/internal/compat/ffmpeg.go`
- `backend/internal/compat/types.go`
- `backend/internal/room/movie.go`
- `backend/internal/server/movie.go`
- `frontend/src/MoviePlayer.tsx`
- `frontend/src/RoomSettings.tsx`
- `frontend/src/client.ts`
- `frontend/src/compat.ts`
- `frontend/src/hls-light.d.ts` (deleted)
- `frontend/src/mediaPermissions.ts`
- `frontend/src/movie.css`
- `tests/e2e/verify_media_permissions.cjs`

**Added (7):**
- `backend/internal/compat/audio.go`
- `backend/internal/compat/audio_test.go`
- `backend/internal/server/multiaudio_test.go`
- `frontend/src/audioTracks.ts`
- `tests/e2e/verify_multilingual_audio.cjs`
- `tests/unit/audioTracks.test.mjs`
- `tests/reports/v2_7_phase3a_multilingual_results.md` (this report)

## 12. Known Limitations & Honest Gaps

- **Not DRM:** VibeSync enforces room policy on HTTP playlist/segment delivery and UI controls; a user with local disk access or raw file access outside VibeSync is outside scope.
- **Physical Android / iOS device testing:** **`NOT TESTED`** (POCO X7 / Android Chrome / iOS Safari native HLS alternate-audio switching require real hardware verification).
- **F11/N3 long-duration 70 Mbps stress fixture (`p2_22m.mkv`):** **`NOT RUN`** (`.tools/stress/p2_22m.mkv` not present in workspace; existing unit/compat stress tests ran cleanly under `-race`).
- **Non-H.264 multi-audio movies (HEVC/VP9/AV1):** Stay on direct HTTP Range without multi-audio HLS because video transcoding is intentionally out of scope.
- **System A/B helper relay:** Deferred; playlists remain viewer-agnostic to preserve readiness.
- **> 8 audio tracks:** Tracks beyond `MaxAudioTracks = 8` are ignored deterministically.

## 13. Manual Verification Guide (Host + Guests)

1. Open `bin\VibeSync.exe` and create a room; load a multi-track H.264 movie (e.g., `.tools\multilang\tri_mixed.mkv`).
2. Confirm `Media Permissions` defaults to `Subtitles Only` and the audio selector is disabled on both host and guests.
3. Join from one or two LAN browsers. Open `Settings` on host → select `Enable Both`.
4. Confirm each participant can pick a different language (`English`, `Hindi`, `Japanese`), keep independent volume and subtitles, seek/pause/resume in sync, and lose access immediately if host switches back to `Disable Both` or `Subtitles Only`.

## 14. Git State (`git status -sb`)

- Branch: `codex/mkv-phase-1...origin/codex/mkv-phase-1 [ahead 1]`
- HEAD: `ab0c61b9c956a008f97a258fc9124ff69132456f`
- Tag `sync-stable-v1-poco-x7`: `fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053`
- Modified/added: only the 20 Phase 3A files listed in Section 11 (`.tools/` and `tests/reports/shots/` remain ignored; SRS v2.7 and `.vscode/settings.json` untouched).
- **No commit and no push performed.**

## 15. Security & Hygiene Confirmation

- No credentials, tokens, or source paths exposed in playlists, JSON metadata, logs, or URLs.
- No FFmpeg binaries or large generated media staged or committed.
- `STRAY_PROCS=0` verified after test completion.

## 16. Next Gate Before Commit

Review the diff and decide whether to run physical POCO X7 multi-audio LAN testing before creating the Phase 3A local checkpoint commit.
