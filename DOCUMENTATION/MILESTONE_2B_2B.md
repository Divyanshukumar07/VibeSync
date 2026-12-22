# Milestone 2B.2B — Frontend synchronization

The existing React player sends authenticated WebSocket play, pause, seek and signed five-second skip commands. Room snapshots provide the authoritative anchor and revision. Host and admitted guests with control permission see enabled shared controls. Host room defaults and individual Allow/Deny/Room default selections use the 2B.2A protocol. Volume and fullscreen remain local. The player pauses at the end, and the host sends a single pause for the ending revision.

The server now attaches `serverTime` (Unix milliseconds) to each emitted admitted snapshot. This is an additive protocol field, forwarded unchanged by the desktop guest adapter. The client estimates the server clock using that timestamp and local monotonic receipt time. This compensates clock skew but includes one-way message latency. Every 500 ms the player recalculates the target. Drift up to 120 ms is ignored, moderate drift uses ±5% playback speed, and drift above 750 ms while playing uses a seek. New revisions or paused state use a 250 ms seek threshold. The video duration clamps the target. Buffering suppresses repeated correction until the player is ready. Browser autoplay rejection offers a local resume action.

## Verification

- Three focused Node tests passed for anchor calculation, revisions and correction thresholds.
- Go server and desktop regression tests passed, including emitted server clock samples. Existing backend authorization remains authoritative.
- The final TypeScript/Vite, Windows release and test executable and console server builds passed.
- Two actual WebView2 windows and a Chromium browser viewer played the existing synthetic H.264/AAC fixture on the same Windows PC. Shared play, pause, absolute seek, signed skip, room defaults, individual overrides, desktop guest control, refresh recovery and end-of-movie stopping passed. No screenshots were taken.
- Agent Desktop was available. The host was focused before the accessibility snapshot, which exposed playback, seek, volume, fullscreen, room control and individual permission controls. Several controls were reported offscreen. CDP was used for exact video timestamps, enabled state, and playback assertions. A native picker accessibility action encountered an enumeration failure, but the running test subsequently confirmed the fixture was selected and loaded. No extra automation tools were installed.
- Initial run spread was 1.101 seconds after startup. After tightening the drift threshold, the final run measured positions 2.560, 2.555 and 2.555 seconds (reported unrounded max-min spread **0.006 seconds**) following 2.5 seconds of playback. This is a single same-PC observation, including browser sampling uncertainty. Physical-device drift, slow Wi-Fi, extended buffering, audible playback, and browser autoplay rejection on other platforms remain unverified. Whole-room fullscreen retains its existing path and was not separately regression-tested in this milestone.

## Files

Added `frontend/src/Sync.ts`, `frontend/src/Sync.test.mjs`, `scripts/sync-test.cjs` and this report. Modified `frontend/src/client.ts`, `frontend/src/MoviePlayer.tsx`, `frontend/src/main.tsx`, `frontend/src/movie.css`, `backend/internal/server/live.go`, and `backend/internal/server/sync_test.go`. SRS PDFs remain preserved.

Run `node --test frontend/src/Sync.test.mjs`, `go test ./internal/server ./desktop` from `backend`, and `scripts/build.ps1 -TestDesktop`. The native regression `node scripts/sync-test.cjs` uses the installed Playwright and Chromium environment variables from Milestone 2A and the existing `.tools/movie.mp4`; select the printed fixture in the host dialog. Raw final native results are in `.tools/sync-final-results.txt`.
