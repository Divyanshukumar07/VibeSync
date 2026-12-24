# Synchronization stabilization review

Baseline `codex/mkv-phase-1` at `0c0acfa7db8e182b7e6742e1f0087ee52fb0037b`. Stages 1–5 retain Go room authority, the existing authenticated transport, React, WebView2 and the bundled hls.js integration. No new dependency or codec change.

## Changes and limits

| Findings | Change | Verification |
| --- | --- | --- |
| F1, N4 | Admitted clients send four initial timing requests, then one every 15 seconds. Midpoint estimation uses local monotonic milliseconds and server Unix milliseconds. Reject negative, >250 ms or unusually slow samples. Prefer fast samples, filter small noise and smooth routine adjustments. Only the first admitted snapshot bootstraps an uninitialized clock. Reconnect retains the previous estimate until a new measurement. | A 960 ms delay on an equal-revision permission update previously created ~984 ms separation. Stage 1 playback samples showed 4–5 ms. Delaying Pause and Resume by 1 s gave 44 and 26 ms spreads after settling. Reload reached 96 ms, a new fourth viewer 118 ms at the first sample while correcting speed. |
| F2, F10 | The room registers seek/skip revisions under the room lock, including cache hits. Each session cancels superseded lookups and checks identity under the generation lock before replacement. Play/Pause leave preparation intact. Snapshots use active generation metadata. Acknowledgements carry the revision assigned during mutation. | A viewer requested 1235.7 s and the host requested 4 s ~10 ms later. The viewer got revision 2 and the room retained revision 3 at 4 s, generation 1, offset zero. Two distant requests to 1000.4 then 402.7 selected offset 402.005. |
| F5, F6, N2 | Enforce Pause before drag, pending request, seek and generation guards. Protect slider preview. Remember the latest explicit seek revision through coalesced snapshots. Use 15 ms explicit and 45 ms paused correction thresholds. | During a held drag the prior 806 ms separation became 2 ms. Paused targets 4.0, 4.1 and 4.3 s were reached on all clients. |
| F8, N1 | New hosts advertise atomic toggle support. Buttons and keyboard use it with a legacy fallback. Delayed video taps capture the original state and revision. Explicit controls, permission loss and new playback revisions invalidate stale gestures. | Two rapid activations returned to paused. Tested tap plus explicit Play and tap plus remote Pause. Server still validates admission, control and movie identity. |
| F3, F4 | Track the application's requested media position separately from completed alignment. Reconcile on seek completion, readiness and periodic checks. Allow play during seek. Ignore superseded play promise failures. Suppress repeated background seeks while recovering. | Four 1.4 s fragment delays yielded 19 ms spread after delivery resumed. With 1.85 s delays on five requests over ~9.4 s, separation reached 1.249 s, then fell to 17 ms without another command. The player can still buffer and correct multiple times. No guarantee of synchronization under indefinite starvation. |
| F7, F9 | Only reuse published coverage, including the first playlist before the worker poll. Reject a target before the generation start. Read bounded MP4 movie-header and Matroska Info timing metadata, using the existing compatibility probe when available. Clamp known durations on mutation. Unknown duration avoids guessing. | 1233.7 s from offset 1234.005 selected a new generation at 1232.005 plus 1.695 local. A 19.897 s clip now returns to 14.897 s after overshoot and skip back. |
| F12 | Supply the actual local start position including zero. Initialize source-relative time on metadata even if a paused keyframe requires no local time change. | Rejoining at zero previously requested fragments 7–9 first. Observed fragments 0–4 after the change. |
| F11, N3 | Diagnostic only. No cache architecture change. | Both cancellation problems reproduced with controlled cache pressure. See below. |

## Measurement method

One Windows WebView2 host and two isolated Chromium viewers on the same PC. The cycle run used four fresh rooms to respect per-IP quotas. Each ran 25 paused seeks and 25 play/pause cycles. The targets were in the first ten seconds. Distant seeks and load disturbances were tested separately. All 100 cycles completed with zero media HTTP errors in that run. The table reports the final run after the subtitle and playlist refinements. An earlier 100-cycle run also completed.

For a common-machine server comparison, sampled browser Unix time minus the server update time gives elapsed playing time. For host-to-viewer comparison, subtract time-adjusted position errors. Paused comparisons use raw positions. These are sample maxima, not a continuous or physical-LAN measurement.

| Round | Playing vs server | Playing vs host | Paused vs server | Paused vs host |
| --- | ---: | ---: | ---: | ---: |
| MP4 1 | 47 ms | 4 ms | 43 ms | 4 ms |
| HLS 1 | 46 ms | 3 ms | 43 ms | 3 ms |
| MP4 2 | 70 ms | 23 ms | 44 ms | 44 ms |
| HLS 2 | 51 ms | 7 ms | 43 ms | 43 ms |

A separate local WebView2 check used three synthetic white-frame and audio-pulse markers at 2, 4 and 6 seconds. Compared video frame expected display time with a Web Audio analyzer callback (5 ms polling, 256-sample FFT, output muted). Audio minus video measured +6, +10, +9 ms on MP4 and −4, −5, −13 ms on E-AC-3 MKV through HLS. This measures software timing, not speaker-to-screen latency or real dialogue.

## Stage 6 decision required

The existing append-only EVENT playlist retains all fragments while the worker reads ahead at up to 4x, even when the room is paused. Its cache budget is shared by retained generations. Polling checks usage before evicting retired generations, then acts on that stale total. Cancellation exits the worker yet can leave finished=false. An unsuccessful process exit without cancellation can set finished=true. Play/Resume do not start another worker.

The opt-in diagnostic uses the actual converter, an isolated temporary directory and a file with logical length 256 MiB to simulate accumulated segment bytes. It does not alter the production cap. Active pressure stopped the worker with 268,584,708 tracked bytes. The playlist stayed at 6 s and finished was false. Removing the padding and requesting a distant seek restarted generation 2 at 1234.005 s. Retired-generation pressure stopped the new worker at 8 s with only 199,504 tracked bytes after eviction. This reproduces the resource failure, not hours of natural viewing. Diagnostic completion is not a pass for long-movie playback.

**Proposed separate change, awaiting approval**

1. Record distinct producing, completed, superseded, pressure-stopped and failed outcomes. Recalculate the budget after eviction. Preserve the 256 MiB limit and bound in-flight output.
2. Prefer bounded source-time windows shared across viewers. Stop read-ahead during prolonged pauses after a short buffered horizon. Prepare the next keyframe-aligned window before reaching the current end. Retain only bounded overlap and protect in-flight authorized requests.
3. Use explicit source timestamps and generation IDs. Do not remove fragments still advertised by a live EVENT playlist. Evaluate sliding HLS versus finite windows with overlap on WebView2, Chrome and native Safari before choosing. Reuse the authoritative seek ordering for backward misses and cancel obsolete preparation.
4. Require sustained high-bitrate playback across multiple cache turnovers, a long pause/resume, rapid distant seeks, late join, capacity under pressure, failure recovery, subtitle continuity and cleanup on Stop, Change and shutdown. Keep direct Range playback independent.

## Reproduction

Use the existing Windows toolchain, local test fixtures, Playwright and Chromium configuration. Point VIBESYNC_FIXTURES to the absolute .tools directory and VIBESYNC_FFMPEG_DIR to its ffmpeg/bin directory. Use a writable isolated LOCALAPPDATA for test processes. The diagnostic uses temporary cache storage and requires room for the test file. No runtime downloads are needed.

```powershell
.\scripts\build.ps1 -TestDesktop
.\scripts\test.ps1 -Race
node --test (Get-ChildItem frontend/src/*.test.mjs).FullName
node scripts/stability-test.cjs edges
node scripts/stability-test.cjs
node scripts/voice-test.cjs
$env:VIBESYNC_CACHE_DIAGNOSTIC = '1'
.\.tools\go\bin\go.exe -C backend test -v -count=1 -run TestCachePressureDiagnostic ./internal/compat
```

For POCO X7, use the same private Wi-Fi and join through the LAN invitation. Start with direct MP4, then an H.264/E-AC-3 MKV. Verify playback permission changes during playback, rapid pause/resume, short and long forward/backward seeks, holding the slider during remote Pause, subtitles at generation changes, background/foreground, reconnection, and recovery after brief Wi-Fi disruption. Compare the picture, sound and timestamps against the host. Native Android device testing remains open.

## Validation notes

- Go vet and the full Go race run passed with real fixtures and a fresh writable LOCALAPPDATA. The first run found a test using exact floating-point equality (corrected to numerical tolerance). Two media tests failed in the default environment, then passed in isolation and the full run with temporary app data. The exact environment-specific cause was not established.
- 37 frontend tests passed. TypeScript, Vite and fresh production and test Windows binaries built. The final edges run verified rapid taps, delayed permissions, held slider, competing authorized seeks, exact short paused seeks, HLS boundaries, SRT at 302 / 4502 / 10 seconds, delayed segments and reloading at segment zero. A test initially used container stream number 2 instead of public track 0. It then revealed missing display and subtitle initialization at paused generation boundaries. Corrected and retested.
- During an earlier run overlapping compilation and race tests, a desktop HLS request returned HTTP 404 and the host lost playback during a rapid generation transition. This did not recur in isolated repetitions or the final edge and cycle suites. Its cause remains unconfirmed. Retest under sustained host load.
- WebView2, Chromium and Chrome regression checks covered MP4 audio samples, frames, seeking, independent volume, fullscreen, Stop lock, picker cancellation, chat and synthetic voice continuity. The dedicated voice probe detected synthetic 633 Hz and 938 Hz signals and passed mute, deafen, permission and reconnect checks. No human microphone test.
- No physical device, actual Wi-Fi jitter, physical A/V latency or natural multi-hour cache exhaustion test. No claim of permanent Android resolution.

## File map

- Backend clock and control transport in `backend/desktop/app.go` and `backend/internal/server/{live.go,sync_test.go}`.
- Room ordering, duration and test coverage in `backend/internal/room/{sync.go,store.go,movie.go,duration.go,sync_test.go,mp4_test.go}`.
- Generation ordering, coverage and cache diagnostic in `backend/internal/compat/{ffmpeg.go,compat_test.go,cache_test.go}`.
- Browser calibration and player changes in `frontend/src/{client.ts,Sync.ts,Sync.test.mjs,main.tsx,MoviePlayer.tsx}`.
- Shared picker and Windows E2E in `scripts/{mkv-test.cjs,stability-test.cjs}`.
