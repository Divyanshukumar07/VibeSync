# VibeSync 3D.1 | Media compatibility

## Shipped scope

Direct playback uses the existing authenticated Range route and the shared playback clock. There is no FFmpeg runtime dependency, background worker, executable download, HLS endpoint or media conversion. The host sends the same movie metadata to admitted clients. Each player tests its own browser.

- `backend/internal/room/movie.go` and `mp4.go` inspect the open file before replacing the movie. The extension allowlist stays in place. A renamed file with an allowed suffix is served according to its detected format. Unreadable required metadata, invalid lengths or no video leave the active movie intact. Owner authorization is checked again after inspection.
- The MP4/M4V reader skips payloads by validated 32/64-bit lengths, reads handler and sample descriptions, AVC profile bytes and up to 512 bytes of audio descriptors per applicable entry. Limits are 4,096 box visits and 64 sample descriptions. Unresolved mp4a stays unidentified. MKV/WebM reuse the existing EBML reader, including legacy VFW FourCC and subtitle IDs. Only headers are inspected. Unusual valid layouts beyond the limits may be rejected. Corrupt frames, encryption and exact track selection cannot be diagnosed from headers alone.
- `frontend/src/movie.ts` and `MoviePlayer.tsx` use per-player [`canPlayType`](https://developer.mozilla.org/en-US/docs/Web/API/HTMLMediaElement/canPlayType) hints, actual media errors, video dimensions and, where exposed, audio track counts or decoded byte counters. The original stream gets the first attempt even when support is uncertain. Positive decode evidence overrides pessimistic hints. No audio samples or microphone data are collected by the app. Missing counters alone cannot establish failure. Delayed audio can produce a temporary warning that clears on decode.
- A supported combination in a different container suggests remux. With usable picture and unsupported sound, prefer a compatible existing track, otherwise suggest audio conversion with video copy. MP42 picture failure suggests video conversion. Unknown failure stays inconclusive. Network errors remain separate. Multiple tracks are candidates, not a guarantee the browser can select the desired language or default track. Existing native text tracks and subtitle controls remain in place.

## Windows engine check

[FFmpeg's Windows downloads](https://ffmpeg.org/download.html) link to the maintained [BtbN build project](https://github.com/FFmpeg-Builds/FFmpeg-Builds). The [daily release](https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases/tag/autobuild-2026-12-23-12-40) tested was `ffmpeg-n8.1.4-43-gfc652537fd-win64-lgpl-shared-8.1.zip`. Daily assets expire. Archive and independently reproduce any candidate chosen for distribution.

The development-only check matched the release API digest before executing in a temporary directory. SHA-256 was `046d88b422db18a2cc5b6dc965f2efbaba7d199227bf2ed190b619654f4ddfc7`. The check verified consistency with the publisher's metadata. Independent provenance and reproducible builds remain open. The ZIP was 81,716,960 bytes (77.9 MiB). The two programs and seven DLLs totaled 168,892,416 bytes (161.1 MiB). The temporary copy was discarded.

| Check | Observed result, selected entries |
| --- | --- |
| ffmpeg and ffprobe -version | n8.1.4-43-gfc652537fd-20261223 |
| -L and -buildconf | LGPL 3 or later, version3, shared, static disabled. No enable-gpl or enable-nonfree. libx264, libx265, libxvid and libfdk-aac disabled |
| -decoders | eac3, ac3, dca (DTS), aac, mp3, opus, msmpeg4v2 (MP42), h264, hevc, vp9, av1, ass, pgssub, subrip, webvtt |
| -encoders | aac, ac3, eac3, libopus, libopenh264, h264_mf, h264_amf, h264_d3d12va, h264_nvenc, h264_qsv, h264_vaapi, h264_vulkan, libvpx-vp9, webvtt |
| -demuxers / -muxers | Matroska/WebM and MOV/MP4 input families. MP4, WebM, HLS, DASH and WebVTT outputs |

These are compiled capabilities. Hardware availability, speed, output quality and conversion correctness were not tested. No movie was passed to FFmpeg.

### Redistribution decision

**Candidate for evaluation only. Hold distribution.** [FFmpeg licensing](https://ffmpeg.org/doxygen/trunk/md_LICENSE.html), [its checklist](https://ffmpeg.org/legal.html) and the [LGPLv3 text](https://github.com/FFmpeg/FFmpeg/blob/master/COPYING.LGPLv3) apply to the actual build configuration. Keep FFmpeg a separate executable with shared libraries. This simplifies keeping VibeSync independently licensed. Review the combined distribution before release.

- Publish matching complete source, patches, dependencies, configure flags and build scripts alongside the binaries. Ship copyright notices, the applicable GPLv3 and LGPLv3 texts, third-party notices and source instructions. Preserve library replacement, debugging and applicable relinking and installation rights.
- Spot checks of upstream terms found [OpenH264](https://github.com/cisco/openh264/blob/master/LICENSE) BSD-2-Clause, [Opus](https://github.com/xiph/opus/blob/main/COPYING) BSD-3-Clause with separate patent terms and [libass](https://github.com/libass/libass/blob/master/COPYING) ISC. Keep their required notices if included. This build also enables numerous optional libraries including libvpx, libaom, dav1d, font libraries, hardware APIs and networking. A version-matched inventory including static dependencies and full license review is still required.
- Source licenses do not settle codec patents. [Cisco's royalty arrangement](https://www.openh264.org/faq.html) cannot be assumed for redistributed OpenH264 in this build. Review H.264, AAC, [Dolby](https://professional.dolby.com/licensing) and DTS by territory and distribution model. No patent clearance is claimed.
- Prefer a reproducible minimal LGPL build for audio compatibility. Omit network protocols, unnecessary demuxers, hardware stacks and video encoders including OpenH264 until separately reviewed. No GPL-only or nonfree features. Package the approved worker and DLLs in one signed offline Windows distribution, with a private versioned directory, restricted ACLs, controlled DLL lookup and verified extraction. Never search PATH or download at launch. Support documented user replacement of compatible libraries. Guests need only the existing browser or app.

## Proposed 3D.2 experiment, pending approval

Keep original Range requests for compatible devices. Start with one **host-approved** H.264 copy plus AAC-LC stereo fallback for unsupported E-AC-3, AC-3 or DTS. Prefer [copying both tracks](https://ffmpeg.org/ffmpeg.html#Streamcopy) if only the container is incompatible. Keep video conversion, including MP42, for a separate decision.

| Delivery | Trade-off |
| --- | --- |
| Original Range | Lowest overhead and existing random seeking. No codec repair. |
| One linear fragmented MP4 response | Low startup and easy sharing for consecutive reads. No stable byte map for arbitrary Range, late joins or backward seeks. |
| Complete temporary MP4 | Existing player and byte seeks once finalized. High startup, disk use and private data retention. |
| Custom Media Source Extensions fragments | Efficient incremental delivery but requires custom timestamp, buffer eviction, seek and recovery logic. |
| [HLS with fragmented MP4](https://ffmpeg.org/ffmpeg-formats.html#hls-2) | Recommended prototype. One initialization resource and reusable fragments. More requests, playlist and timeline management. Prefer verified native HLS when available. Otherwise bundle a pinned [hls.js](https://github.com/video-dev/hls.js) and its worker locally with [Apache 2.0 notices](https://github.com/video-dev/hls.js/blob/master/LICENSE). No CDN. Test MediaSource support for the actual output codecs. |

1. Share a bounded producer per movie ID, selected tracks and output profile. Start with one fallback profile and deduplicate simultaneous requests. Bandwidth still scales with viewers. Stream-copy is mainly I/O, AAC adds audio decode, resampling and encoding, video encoding adds expensive frame buffers and CPU/GPU work. A 12-second cache at 20 Mbit/s holds about 30 MB of payload before process overhead. Cap bytes and segment count, limit read-ahead while paused, and stop idle work. No conversion benchmarks yet.
2. Use the server movie clock and revision across both delivery paths. Target 2–4 second fragments, allowing longer intervals for copied video with sparse keyframes. Index actual random access points and timestamps. On a cache miss seek from the preceding keyframe, preserve A/V offsets and AAC delay, expose accurate durations, then advance to the requested source time. For a windowed playlist map its local time to original movie time and retain the original duration for the UI. Coalesce rapid seeks, cancel stale work and invalidate old generations. Test late joins, reconnects and far backward seeks. Keep subtitle cues on the source clock. Browser-exposed subtitles may be lost on repackaging, so check selectable tracks before switching.
3. Authorize playlist, initialization, segments and any subtitle resources separately under the existing movie route. Preserve the scoped HttpOnly cookie and nonsecret viewer selector on each request. Relative playlist URLs do not inherit query parameters. Extend the desktop proxy with equivalent checks. Use same-origin relative URLs for offline HTTP and future HTTPS, local scripts and minimal CSP allowances. Recheck current movie, active admission and revocation. No tokens or disk paths in URLs or logs. Budget for playlists and segment reads per admitted viewer plus aggregate caps. The current IP quota can exhaust quickly on shared addresses.
4. Only the host supplies a selected file. Use fixed argument arrays with a trusted absolute executable path, no shell, no guest paths or flags, restricted file access, no nested playlists or network protocols, process limits and a Windows Job Object. Keep cached output private. Cancel on Stop, Change, room closure or shutdown and remove temporary files. On failure or excessive cost keep direct playback available and report the limitation.
5. Before rollout measure cold start, seek latency, drift, buffering, total process-tree CPU and peak memory including WebView2, cache size and LAN bytes with one host and two viewers. Compare direct, remux and audio-only paths, check that worker count stays constant, then separately evaluate video conversion if approved.

## Verification on Windows

- **PASS** Focused Go race tests for room, server and desktop with local fixtures. The suite includes a simulated 25 GiB payload with a trailing movie header and a 512-byte read ceiling, 23 GiB sparse Range access, authorization, mislabeled files, malformed sizes, metadata limits, ambiguous descriptors, movie replacement, playback, chat and voice signaling. Synthetic Matroska and MP4 headers cover AC-3, E-AC-3 and DTS. Real fixtures cover H.264/AAC, H.264/E-AC-3, VP9/Opus and MP42/MP3.
- **PASS** 28/28 frontend unit tests for movie decisions, clocks and controls, sync, gestures, chat, media slots and voice. TypeScript, production Vite build, Windows server, Wails production and test app builds passed.
- The optional real-media tests use `VIBESYNC_FIXTURES` for Go and the ignored `.tools` directory for the Windows integration probe. See [existing MKV fixtures](MKV.md). Additional local test input was [Dolby's 5.1 channel identification MP4](https://media.developer.dolby.com/DDP/MP4_HPL40_30fps_channel_id_51.mp4), named `ddp51.mp4`, SHA-256 `01a76fa1b375fe012380ccaa3ef7b97ff173d188406a860cd9195cde8a6370e3`. No media is distributed or fetched by tests.
- **PASS** WebView2 159.0.4402.78 host, Chromium 159.0.8154.6 and Chrome 159.0.8154.113 guests on one Windows computer. H.264/AAC MP4 and MKV plus VP9/Opus MKV presented frames and nonzero Web Audio samples before and after synchronized seeks. Verified independent movie volume. The analyzer mutes output during measurement.
- **PASS diagnosis, unsupported playback** MP42/MP3 showed the codec-specific recovery panel on all three. Dolby H.264/E-AC-3 MP4 presented video on all three, with zero measured audio peaks and a local missing-audio warning. No conversion is available. The MKV subtitle sample exposed zero browser text tracks. Detection and the unavailable message passed, rendered cues remain unverified.
- **NOT TESTED** Physical second device, Safari, real microphone speech, real AC-3/DTS decoding, E-AC-3 inside a real MKV, HTTPS, disconnected-network operation, conversion and conversion performance. No change to the direct transport or room protocol.

### Integration test caveat

Three simulated users shared the same loopback IP. Combining five rapid movie changes, Range probes, seeks and the management suite hit the existing 120 API requests per IP per minute. All three media requests returned HTTP 429 and the browsers reported a generic media failure on a known-good MP4. This can also affect people sharing one IP.

**PASS after pacing** The final combined run completed without HTTP errors. The management suite passed separately including Stop, Change, picker cancellation, safety lock, fullscreen, narrow layout, chat and synthetic WebRTC track continuity. The combined harness now closes its audio analyzers and waits one quota window before the optional management suite. Production quotas and authorization are unchanged. A future engine should distinguish transport throttling from decode failure before offering any conversion.

### Changed files

- Media inspection in `backend/internal/room/movie.go` and `mp4.go`.
- Fixtures and regressions in `backend/internal/testmedia/mp4.go`, `backend/internal/room/{mp4_test,sync_test}.go` and `backend/internal/server/{movie_test,sync_test,chat_test}.go`. Former plain-text movie stubs now have structural MP4 headers.
- Device decisions and feedback in `frontend/src/movie.ts` and `MoviePlayer.tsx`, with coverage in `frontend/src/movie.test.mjs` and `scripts/mkv-test.cjs`.
- This report in `DOCUMENTATION/MILESTONE_3D_1.md`. The local Dolby clip is an ignored test input.

### Reproduction

With the existing Go race toolchain, local fixtures and desktop test browser environment configured, run from the project root.

```powershell
$env:VIBESYNC_FIXTURES = (Resolve-Path .tools).Path
go -C backend test -race -count=1 -run 'InspectContainer|Movie|MKV|Playback|Voice|Chat' ./internal/room ./internal/server ./desktop
node --test frontend/src/movie.test.mjs frontend/src/Sync.test.mjs frontend/src/gestures.test.mjs frontend/src/Chat.test.mjs frontend/src/voice.test.mjs frontend/src/mediaSlots.test.mjs
.\scripts\build.ps1 -TestDesktop
$env:VIBESYNC_MANAGE_TEST = '1'
node scripts/mkv-test.cjs test1.mkv vp9-opus-720p-5s.mkv test5.mkv ddp51.mp4 movie.mp4
```

The Windows probe uses the existing Playwright module, installed Chrome and Chromium executable. Configure `PLAYWRIGHT_MODULE` and `VIBESYNC_BROWSER` when needed. Use a dedicated test session. It operates the native Open Movie dialog. For just the management regression, set `VIBESYNC_MANAGE_ONLY=1` as well and pass only `movie.mp4` with `test1.mkv` also available locally.
