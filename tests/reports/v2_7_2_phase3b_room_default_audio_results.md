# VibeSync v2.7.2 — Phase 3B room audio verification

Windows local run, 30 December 2026. The host used the freshly built Wails WebView2 test application. Guests used separate headless Chrome contexts on the same PC. FFT measurements identify decoded synthetic tones, not physical speaker output.

## Checkpoint and scope

- Starting branch `codex/mkv-phase-1`, starting HEAD `ab0c61b9c956a008f97a258fc9124ff69132456f`.
- **PASS** before checkpoint. 67 frontend tests, TypeScript/Vite, Windows production and test binaries, Go room/compat/server and focused security/desktop tests with local media, four multilingual decode suites, Media Permissions and client-trust E2E. The mixed fixture decoded 445/738/1043 Hz. Its Hindi source is 740 Hz. The dual fixture supplies the 880 Hz Hindi tone.
- Reviewed the 20 implementation, test and report paths. Created **one local Phase 3A commit** `ce2b1efde54d16bd07c17c9854d1fd9e07e0951b` (`feat: add independent multilingual audio renditions`). No fixtures, executables, screenshots or SRS files were included.
- Before this change the source default was fixed. A saved personal selection became active again after unlock. The Phase 3A test explicitly expected this. The new assertion requires the room default to remain active until a fresh choice. This follows v2.7.2 FR-216, BR-045 and AC-121.

## Production changes relative to the checkpoint

| Files | Behavior |
| --- | --- |
| `backend/internal/room/{store,media,movie}.go` | Movie-specific default from supported disposition or first supported stream. An admitted host can update it using the movie ID and the validated rendition ID mapped to the original stream. Snapshots include `defaultAudioTrackId`, the matching numeric index and a per-movie `audioLock` counter. Each allowed-to-locked transition invalidates even an override on a client that missed the entire locked interval. |
| `backend/internal/server/{http,live,movie}.go`, `backend/desktop/movie.go` | Authenticated HTTP admin and WebSocket `default-audio` actions. Verified host requests have separate quotas. Desktop guest WS forwarding remains allowlisted. Native HLS may narrow a master to one authorized track. |
| `backend/internal/compat/{audio,ffmpeg}.go` | Dynamic playlist default and per-asset policy. No per-viewer producer. Stats and cleanup read the session outside the engine mutex to avoid a lock inversion with maintenance. |
| `frontend/src/{client,audioTracks}.ts`, `frontend/src/{MoviePlayer,RoomSettings}.tsx`, `frontend/src/{movie,room}.css` | Separate host setting, read-only guest default and local My Audio. Explicit selections including the same language as the default stay independent. Empty selection follows. Movie ID and lock counter scope choices. Obsolete HLS callbacks cannot set a personal preference. |

The four existing modes, subtitle rules, 256/512/1024 MiB choices (512 default), permission boundaries and Systems A/B are unchanged. A default update leaves the authoritative playback object and FFmpeg generation intact. With all renditions advertised, hls.js switches audio in place. A changed restricted master or lock epoch reloads that client's HLS attachment on the same video element. This can trigger buffering and local realignment. It does not send a room seek or pause. The native HLS fallback requests a narrowed master. Ordinary direct single-track playback remains separate.

## Security and cache evidence

- **PASS** `backend/internal/server/multiaudio_test.go`. Host HTTP and WS mutations, missing credentials, guest, pending, rejected, revoked, foreign owner, forged role, stale movie ID and invalid track attempts. A clock response orders 130 forged WS frames before the host command. A separate 130-request guest HTTP flood cannot consume the authenticated admin quota. Invalid unauthenticated traffic can also hit the existing 429 throttle.
- **PASS** `backend/desktop/auth_audit_test.go`. The guest proxy drops the new admin command. Existing cross-port/traversal checks passed. The host path requires real owner authority.
- **PASS** `backend/internal/compat/audio_test.go` and server tests. Locked nonzero default advertises only a2. a0/a1 playlists, initialization files and segments return 403, a2 returns 200. Native playlist narrowing cannot widen access. Locked multi-rendition raw Range access and a pre-lock open raw reader are denied. The server rechecks a waiting playlist and newly acquired handle before delivery. Previously delivered bytes and a segment already being served cannot be revoked. Unsupported direct containers without a controlled multi-audio session remain outside this guarantee. This is not DRM.
- **PASS** `backend/internal/compat/cache_test.go`. One instrumented run hung fetching cache statistics. The isolated test failed before the correction because Stats held the engine mutex while waiting for the session. Maintenance takes those locks in the opposite order. The same test passed after correction.
- **PASS** F11/N3 and budget matrix after correction. The existing stress test used the synthetic 90-second 22 Mbps target fixture and injected disk pressure. Retired g1 was evicted, g2 continued, no restart loop in 2.5 s, automatic recovery, 9.5 s pause and resume, 15 rapid seeks with zero errors and orphan cleanup. These are accelerated fault checks.

## Regression results

| Windows local check | Result | Evidence |
| --- | --- | --- |
| `scripts/build.ps1 -TestDesktop` | PASS | Fresh production Windows app, test desktop and Go server. The test application was exercised via WebView2. Production executable build only. |
| `verify_multilingual_audio.cjs` | PASS | Final build, all four Phase 3A fixture groups. Dual E-AC-3 seek forward/back decoded 879 Hz and forced/unlocked English stayed 445 Hz. Tri-mixed 445/738/1043 Hz, 80 ms sampled spread, independent TriCueMid subtitle, mobile late join and reload. Duplicate/unknown language fixture 445/656/984 Hz. Long GOP seek 879 Hz. One worker sampled, 9,535,488 tracked bytes at each 256/1024/512 MiB setting, zero after closure. |
| `scripts/test.ps1 -Race -All` | PASS | 68 frontend tests, TypeScript and Vite, Go vet and all six tested Go packages with race detection. The Vite warning for the existing lazy hls.js chunk remains. |
| `verify_media_permissions.cjs` | PASS | Generation stayed 1. Disabled subtitles and audio-only mode returned 403 for subtitle assets. Re-enabled access returned 200. |
| `security/verify_client_trust.cjs` and `verify_invite_flow.cjs` | PASS | Unauthorized cache, admin and open calls returned 403. Auto-join, approval, invalid links and switching room invitations passed. |
| `verify_mobile_polish.cjs`, `verify_controls_layout.cjs`, `verify_pinch_zoom.cjs` | PASS | Simulated Chrome portrait 412×915 and landscape 915×412 and 800×360. Fit/Fill, pinch, control layout, mobile reconnect, desktop WebView2 fullscreen and HLS buffered progress. At 302 s the HLS test mapped local 0–10 to source 302–312 s. |
| `scripts/voice-test.cjs` | PASS | Synthetic audio including 633 Hz browser and 938 Hz application output, volume, selective listening, deafen, permissions, reconnect and microphone-off behavior. No human speech test. |
| `scripts/stability-test.cjs edges` | PASS | Clock, ordering, controls, boundary, subtitles, buffering, recovery and reload. |
| `scripts/stability-test.cjs` | PASS | 4 × 25 seek/play/pause cycles with host + two guests, alternating direct MP4 and single-audio HLS. Maximum absolute playing differences in milliseconds (server, host) per round were (64,17), (59,5), (96,28), (58,8). Paused maxima were (45,44) in each round. These are separate from the multi-audio transition samples. |

Only the legacy cleanup calls that would have killed every FFmpeg process on the PC were suppressed for the invite, mobile, controls and pinch scripts. The test-owned app still shut down. The multilingual harness samples only its own desktop and direct FFmpeg children.

## Phase 3B real decoder matrix

**PASS** on the rebuilt app with `--room`. The harness sampled an AudioContext analyser connected to each movie element. Values are FFT peaks in Hz (source tones 440, 880 and 1046 Hz, tolerance ±30 Hz). A dash means the guest had not joined. Every row also checked the selected mode, running video, nonzero frame count, no media-element error and the same player element until replacement.

| Step | Host | A | B | C | Result |
| --- | ---: | ---: | ---: | ---: | --- |
| Initial English, Subtitles Only | 445 | 445 | — | — | PASS |
| Locked host default changes to Hindi | 879 | 879 | — | — | PASS |
| B and C join late | 879 | 879 | 879 | 879 | PASS |
| A reconnects to WebSocket | 879 | 879 | 879 | 879 | PASS |
| Enable Both, B chooses English, C Japanese | 879 | 879 | 445 | 1043 | PASS |
| Default moves to Japanese | 1043 | 1043 | 445 | 1043 | PASS |
| Host chooses personal English | 445 | 1043 | 445 | 1043 | PASS |
| B returns to follow, default moves to English | 445 | 445 | 445 | 1043 | PASS |
| Disable Both clears all overrides | 445 | 445 | 445 | 445 | PASS |
| Enable Both, no automatic restoration | 445 | 445 | 445 | 445 | PASS |
| Follow still active on next sample | 445 | 445 | 445 | 445 | PASS |
| C manually chooses Japanese | 445 | 445 | 445 | 1043 | PASS |
| Pause, seek, Subtitles Only, Hindi while locked, Different Audio Only, resume | 879 | 879 | 879 | 879 | PASS |
| C selects Japanese, skips the locked snapshot, receives unlock | 879 | 879 | 879 | 879 | PASS |
| C reconnects | 879 | 879 | 879 | 879 | PASS |
| C reloads | 879 | 879 | 879 | 879 | PASS |
| C explicitly selects Japanese with first rendition request held | 879 | 879 | 879 | 1043 | PASS |
| Replacement has two tracks and source default a1 | 879 | 879 | 879 | 879 | PASS |

- **PASS** stale event injection. The harness captured the app's hls.js completion listener and replayed a Japanese completion before, during and after the lock. It also deliberately withheld one disabled-mode snapshot. The server denied two stale a2 segment requests from that client and it followed Hindi on unlock. A's embedded subtitle selection and B's 0.4 volume survived a host default change. Guest settings showed the default without a mutation control. My Audio and fullscreen fit the three phone-like viewport widths.
- **PASS** authorization and cleanup. Three explicit blocked playlist/init/segment probes returned 403. Of 855 observed compatibility responses after listeners attached, two more 403s were associated with socket interruption and two were the stale a2 denials above. No unexpected HTTP errors, 404, 409, 429 or 503 in this run. Peak sampled cache usage was 17,768,448 bytes. Maximum sampled test-owned FFmpeg count was one. End room left zero cache bytes and no observed test-owned FFmpeg process.
- **PASS with transient buffering**. The original movie stayed on generation 1 through default changes, mode changes and the in-window seek. Default changes preserved the entire server playback object. The replacement had a new movie ID and its own generation 1. Measured host-action-to-matching-FFT times including drawer interaction were 938 ms for locked Hindi, 659 ms for Japanese with switching enabled, and 1,067 ms for Disable Both. A manual Japanese switch matched 291 ms after selection. These are observed times with 250 ms FFT polling. Policy invalidation is immediate on receipt, audio output takes time to refill.
- At the Japanese default switch decoded frame counters advanced from 32/23/23/22 to 58/50/49/48 without additional waiting events. Before C reloaded, cumulative browser `waiting` counts were 7/7/6/6 across policy reloads, seek and reconnect. Such events include startup and short refills. The measured source-position spread across the 18 samples was 0–0.7 s using the player timeline (0.1 s resolution, timeupdate cadence). It was 0.1 s after manual Japanese selection and zero to within the paused test's 0.2 s tolerance per client before resume. These readings do not establish frame-level drift or local A/V lip sync.

## Failures found during verification

- One paused-seek check incorrectly compared source position with raw HLS element time after the window slid. The server target was 26 s while local element time was 16 s. The assertion now uses the player's source-relative timeline and waits for completed seeks.
- One post-reload personal switch produced no audible energy for 10 s, with readyState 2. A separate run hit HTTP 429 during repeated four-client master reloads. The exact cause of the first stall was not isolated. Changes bound multilingual prefetch to an 8 s target and 12 s maximum, retaining the existing single-track settings and server limits. A switch that stops progressing with insufficient media can retry once using a master narrowed to the same authorized track. Policy, selection or player changes cancel the check. Holding the first Japanese playlist deliberately produced **one** retry and restored 1043 Hz in 2,699 ms. Persistent outages and arbitrary rapid changes can still encounter resource limits.
- An earlier assertion treated all rejected requests as playback failures, including requests racing disconnect or disposal of the previous movie. The final harness records rejected statuses separately only for a scoped disconnect, revoked a2 during the missed notification or old movie ID during replacement. Other errors fail the run. A harness attempt also timed out on WebView2 button actionability. The matrix now dispatches play/pause clicks directly and checks actual video progression. The other UI suites exercise normal controls.

## Reproduction

Use the repository Go toolchain, existing Playwright installation and local test fixtures. Set `VIBESYNC_FFMPEG_DIR` to the absolute `.tools/ffmpeg` directory, `VIBESYNC_FIXTURES` to `.tools`, `VIBESYNC_MULTILANG_DIR` to `.tools/multilang`, `PLAYWRIGHT_MODULE` to the local Playwright package and `VIBESYNC_BROWSER` to Chrome. Run from the repository root.

```powershell
.\scripts\build.ps1 -TestDesktop
.\scripts\test.ps1 -Race -All
node tests/e2e/verify_multilingual_audio.cjs
node tests/e2e/verify_multilingual_audio.cjs --room
$env:VIBESYNC_STRESS = '1'
& .\.tools\go\bin\go.exe -C backend test -v -count=1 -run 'TestStressF11N3|TestStressBudgetMatrix' ./internal/compat
```

The new `tests/e2e/room_audio.cjs` reuses the existing harness. It creates temporary test-only MKVs from synthetic sources including an 880 Hz Hindi tone, and a replacement with a nonzero source default. `tests/unit/audioTracks.test.mjs` checks both disabled and both enabled modes, stale IDs and missed lock epochs. Tests use the local FFmpeg tools only. The product adds no download or dependency.

## Remaining limits and Git state

- **NOT TESTED** physical POCO X7, Safari/native HLS decoding, separate physical LAN devices, real speech, 70 Mbps multi-rendition playback and uninterrupted 2–3-hour endurance. The native narrowed playlist was tested at the HTTP layer. The accelerated F11/N3 test does not qualify as endurance evidence.
- **Physical gate**. Connect the phone and host to the same private LAN. Join the Windows room from the invitation, open a movie with identifiable English, Hindi and Japanese tracks, enable both permissions and select Japanese on the phone. Lock to English and unlock. Verify English continues until a manual selection. Repeat with a locked change to Hindi, then reconnect, refresh, rotate, seek and check subtitles, personal volume, stalls and room time against the host.
- Full race, security, mobile, voice and sync regressions ran before the last multilingual-only buffering and recovery adjustments. The final build reran frontend unit tests, type checking and both actual multilingual decode suites. No backend changes followed the race tests.
- **Git**. Branch `codex/mkv-phase-1` was ahead of the local origin tracking ref by two commits, including the pre-existing one. HEAD remained the single Phase 3A checkpoint. Protected `sync-stable-v1-poco-x7` remained at `fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053`. Nothing staged, no Phase 3B commit and no push. `git diff --check` passed.
- **Unstaged files**. The 15 production files in the table plus `backend/desktop/auth_audit_test.go`, `backend/internal/compat/{audio_test,cache_test}.go`, `backend/internal/server/multiaudio_test.go`, `tests/e2e/verify_multilingual_audio.cjs` and `tests/unit/audioTracks.test.mjs` (21 modified files in total). The new E2E module and this report remain untracked. The four user-supplied SRS files for v2.7.1 and v2.7.2 and the Phase 3B prompt remain untracked and untouched.
