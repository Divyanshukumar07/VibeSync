# Milestone 2B.1 — Local movie streaming

Implemented on the existing Milestone 2A Go/Wails/React application. SRS v2.2 was reviewed; the original PDFs and previous milestone reports were preserved. Playback is independent for each participant. Shared synchronization, calls, helpers and online mode remain deferred.

## Launch and use

```powershell
.\scripts\build.ps1
.\scripts\run-desktop.ps1
```

Alternatively open bin\VibeSync.exe. Windows WebView2 remains required. Create a room, click **Open Movie**, and select a local MP4/M4V or WebM file. Cancel keeps the existing selection. The selected original file stays on disk. The app displays its basename, exact byte size and current loading/playback status. MP4 containing H.264 video and AAC audio is the recommended baseline. File extensions do not prove codec compatibility; decoding errors are displayed. MKV/AVI are rejected, and no FFmpeg, remuxing or transcoding is included.

Admit participants normally. Windows guests join in the app; browser guests use the existing LAN invitation. Each person presses Play and controls their own position and volume. Controls fade after three seconds of inactivity during playback and return on pointer activity or keyboard focus. Room fullscreen keeps the rest of the page, navigation and host controls available; scrolling may be needed. Some mobile browsers do not support whole-document fullscreen or software volume controls.

Movie selection is available in the native Windows host. The console-only server and browser host retain their previous room functionality but do not offer native file selection. A browser host connected to the same running desktop room can play an already selected movie.

The picker uses the pinned Wails integration's native single-file selection API, attached to the host window ([Wails file-dialog reference](https://v3.wails.io/features/dialogs/file/)).

## Architecture and authorization

- The room store holds one open read-only file handle and public metadata. A new selection closes the previous file, changes its opaque movie ID and broadcasts metadata only to admitted participants. Ending the room closes the file and clears selection. No client-supplied path is accepted by HTTP endpoints.
- Go's standard ServeContent handles GET/HEAD and single HTTP byte ranges, including suffix and open-ended ranges. Invalid/out-of-range requests return 416; multipart ranges are deliberately rejected. Offsets and lengths use int64. Each disk read is capped at 32 KiB. The desktop guest adapter also copies with a 32 KiB buffer, without transcoding or making a movie copy.
- Every media request and every disk read checks that the credential is admitted and has an active authenticated room socket. Pending, rejected, expired, disconnected and terminated identities cannot start/continue reads once their state is known to the server. A temporary disconnect retains the existing 60-second identity recovery but requires reconnection before further media access. Heartbeat detection takes time; bytes already delivered or buffered cannot be revoked.
- Host movie access retains the localhost owner-cookie boundary. Browser guests exchange their reconnect credential in a POST body for an HttpOnly, SameSite=Strict cookie scoped to media routes. Separate participant-specific cookie names avoid accidentally using another tab's default media identity. URLs contain only the movie ID and a public participant ID, never a credential or filesystem path. Cookies become unusable when their RAM-only identity expires; stale browser session cookies may remain until the browser session ends.
- Windows guests use the existing authenticated loopback desktop adapter. It forwards only the pinned guest credential in an Authorization header to the selected LAN host, never host cookies or arbitrary paths. Header, upstream idle and downstream write deadlines are bounded. Long media transfers refresh write deadlines instead of inheriting the ordinary 15-second API total timeout. The authenticated native picker suspends that timeout while browsing and permits only one picker at a time.
- Existing request and connection quotas still apply (120 ordinary API requests/minute/IP, 16 combined room/media connections/IP and 128 on the server). Seeking very rapidly can reach the request quota. No firewall, cloud, database, runtime CDN or external service was added. LAN HTTP/WS remains unencrypted and suitable only for a trusted LAN; this milestone does not solve certificate provisioning.

## Tests and actual results

The movie-enabled production frontend, release Windows executable, test executable and console server built successfully. TypeScript no-emit checking, Go vet, ordinary Go tests and race tests passed. Existing native and browser suites passed, including admission, rejection, duplicate-name identity, refresh, reconnect, real 60-second expiry, discovery, port conflicts, fullscreen, room closure and process shutdown.

New backend tests cover authorized range contents, suffix/open-ended ranges, malformed and out-of-range requests, multipart rejection, pending metadata isolation, unauthorized selection, guest denial before admission, rejection, host bearer-token denial, participant-specific media cookies, disconnect revocation of an already-created reader, reconnect and termination. A real **23 GiB sparse file** was opened and its final four bytes retrieved over HTTP with 206 Partial Content. This checks large offsets and bounded range handling; it is not a 23 GiB movie decode or sustained disk benchmark. A separate test checks that native picker responses survive a deliberately short ordinary server write deadline.

Native playback verification used the actual Wails file picker and two actual WebView2 windows, plus one headless Chromium browser viewer on the same workstation. The synthetic fixture was generated locally with browser MediaRecorder: MP4/H.264/AAC, 1280×720, nominal 24 fps, 20 seconds, **4,160,724 bytes**. No FFmpeg or personal movie was used. Host and both viewers decoded frames, played and sought to eight seconds without a media error. Audio tracks were included, but players were muted during automation; audible audio quality was not verified. The test used production-tagged binaries with test-only CDP inspection.

Default Go suite: **24 top-level tests**, plus one opt-in local multicast test skipped by default. The native test independently observed successful multicast discovery. The final picker deadline fix affects only the dialog response; its regression and race checks were run after the successful native playback run.

## Measured resources and transfer

Hardware: AMD Ryzen 5 5500U, 12 logical processors, 15.3 GiB RAM. Scenario: one native host, one native viewer and one browser viewer. CPU is normalized across all 12 logical processors. Idle sample 10.35 seconds; playing sample 10.13 seconds. These are short observations from the instrumented test build, not capacity guarantees. Other applications were running on the workstation.

| Process scope | Idle working set MiB | Playing working set MiB | Idle CPU | Playing CPU |
| --- | ---: | ---: | ---: | ---: |
| Host + all WebView2 children | 528.5 | 707.1 | 0.754% | 3.328% |
| Native viewer + all WebView2 children | 475.6 | 571.6 | 0.226% | 1.285% |
| Host Go/Wails process alone | 38.1 | 94.1 | 0.075% | 0.116% |
| Viewer Go/Wails process alone | 38.0 | 37.8 | 0.013% | 0.000% |

Full trees contained seven processes while idle and eight while playing. Host private committed memory: 378.0 → 415.8 MiB; native viewer: 286.2 → 319.1 MiB. Working-set sums can double-count shared pages, and private committed memory is not resident RAM. External Chromium viewer memory is excluded from these desktop totals. Zero CPU is rounded over the sample, not a claim of zero work.

Browser network instrumentation observed **1,365,810 / 306,073 / 306,073 bytes** for host / native viewer / browser viewer after attaching, including startup and seek requests. It attached after metadata loading, so these are partial observed payload totals, not total file transfer. During the subsequent **12.853-second** measurement window, each player needed **0 additional bytes (0 Mbps)** because the short fixture was already buffered. Sustained streaming bandwidth and actual Wi-Fi throughput were **not measured**; these results must not be used as a streaming-capacity benchmark.

At the final observation, decoded frame totals were 766 / 718 / 661 and dropped frames were 5 / 0 / 0. Waiting events were 4 / 2 / 2 across startup, seeking and looping. These are event counts, not measured stall durations or proof of uninterrupted playback. No media errors were reported. A long high-bitrate movie, genuine slow-client backpressure and real Wi-Fi buffering still require device tests.

Raw local artifacts: .tools/movie-results.json, .tools/movie-test-log.txt and .tools/browser-2b-results.txt. The raw sampler's historical note labels samples “idle”; the surrounding idle/playing JSON keys identify the actual phases. The sampler wording has been corrected for future runs.

## Real phone or second-laptop verification

1. Connect host and guest to the same trusted Wi-Fi/hotspot. Launch the host app and create an approval-required room. Select a known H.264/AAC MP4; also test a real 10–20+ GB file without modifying it.
2. Record the host's Wi-Fi address and actual port from its invitation. Run `powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\diagnose-lan.ps1 -Port 8787`, replacing 8787 if different. Review firewall access; do not disable the firewall. No rules were changed by this implementation.
3. On a second Windows laptop, run VibeSync.exe and join by code. If discovery fails, use the displayed address:port. Optionally probe with `Test-NetConnection -ComputerName 192.168.1.5 -Port 8787`, substituting actual values.
4. On the phone, open the invitation in its browser. Before approval, verify no filename, player or movie bytes are available. Accept, press Play, seek near the start/middle/end, change volume where supported and try whole-room fullscreen. Verify host controls remain reachable. Confirm devices can intentionally play at different positions; synchronization is not implemented.
5. Repeat with a rejected user and an independently joined duplicate username. Refresh an admitted viewer, disconnect/reconnect within the grace period, then disconnect for at least 110 seconds to include heartbeat detection plus expiry. Confirm rejoining is required after expiry.
6. Replace the movie while viewers are connected; confirm metadata/player reset. Cancel the picker and confirm the current selection is kept. End the room; confirm new movie requests fail. Already buffered bytes cannot be recalled.
7. Test an unsupported MKV/AVI and an MP4 containing an unsupported codec. Expect a clear selection or playback error, not conversion. Check actual audio and A/V quality manually.
8. Repeat with upstream internet disconnected while LAN routing stays active. Record OS/browser versions, addresses, source size/duration/codec, CPU/RAM, observed transfer rates and buffering. Use a long movie whose playback window is not already fully buffered when measuring sustained bandwidth.

Physical Windows-to-Windows, phone, Safari/macOS, real Wi-Fi loss, fully offline operation, long-film endurance, audible sound and simultaneous large-file playback were not verified in this environment.

## File map and changes

Added:

| File | Purpose |
| --- | --- |
| backend/internal/room/movie.go | Selected handle, metadata, admission checks and bounded reader |
| backend/internal/server/movie.go | Media cookie exchange and protected HTTP range delivery |
| backend/internal/server/movie_test.go | Range, authorization and 23 GiB sparse-file regressions |
| backend/desktop/movie.go | Restricted streaming adapter for native guests |
| backend/desktop/movie_test.go | Native picker response-deadline regression |
| frontend/src/MoviePlayer.tsx | Shared independent playback controls and error/status UI |
| frontend/src/movie.css | Responsive player and inactivity styling |
| scripts/movie-test.cjs | Optional actual picker/playback/seek/resource test with synthetic fixture |
| DOCUMENTATION/MILESTONE_2B_1.md | This report and device checklist |

Modified: backend/internal/room/store.go (selection lifecycle and snapshots), backend/internal/server/http.go (media routes), backend/desktop/app.go (picker and guest media routing), backend/desktop/main.go (native dialog), frontend/src/client.ts (movie view metadata), frontend/src/main.tsx (host selection/player integration), scripts/desktop-test.cjs (optional movie test hook), scripts/measure.ps1 (sample description).

No source folders were moved or renamed, no dependencies were added, and no existing milestone report or SRS PDF was overwritten.

## Reproduce checks

```powershell
.\scripts\build.ps1 -TestDesktop
.\scripts\test.ps1
.\scripts\test.ps1 -Race
```

Use the existing installed Playwright module and Chromium executable through PLAYWRIGHT_MODULE and VIBESYNC_BROWSER, as documented in Milestone 2A. Run `node scripts/browser-test.cjs` for browser regressions. Set `$env:VIBESYNC_MOVIE_TEST='1'` and run `node scripts/desktop-test.cjs` for native movie verification; select the printed synthetic fixture path in the native Open Movie dialog. The harness reuses .tools/movie.mp4 when present, otherwise generates a fixture. Test binaries with debugging enabled must not be distributed.

Milestone 2B.2 is not implemented. Its next authorized scope would add authoritative shared playback state and synchronization on top of these protected movie routes.
