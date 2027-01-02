# VibeSync v1.3 Release Readiness Report (SRS v2.7.2 Audit)

- **Branch**: `stable` | **Commit**: `b31cfa39d2b658f0e98b322dc3ada39b10104b98` (+ uncommitted 5-FR Helper Foundation & Stage 6 Segment-Source sprint)
- **Master SRS**: `DOCUMENTATION/VibeSync_SRS_v2.7.2.docx` (`459` requirements: `FR-001..220`, `NFR-001..064`, `BR-001..047`, `AC-001..128`)
- **Companion tracker**: `DOCUMENTATION/VibeSync_SRS_Implementation_Tracker.md`
- **AppVersion metadata**: `0.1.0` (`Channel = "stable"`, untouched during this read-only audit)

> **Release Verdict:** **NOT ready for public beta release yet** (strong core watch-room/streaming/HTTPS/security foundation, but blocked by open packaging/legal/signing, 2–3h real-time endurance, and physical-device verification gates).

## 1. Completion Metrics (Unweighted, Exact from 459 Individual Statuses)

| Metric | Formula | Result |
|---|---|---:|
| **Strict Completion** | `IMPLEMENTED_AND_TESTED / 459` | **277 / 459 (60.3%)** |
| **Code-Complete Progress** | `(IT + INT) / 459` | **368 / 459 (80.2%)** |
| **Any Implementation Started** | `(IT + INT + PI) / 459` | **383 / 459 (83.4%)** |
| **Core Non-Helper Strict** *(excl. 82 Systems A/B items)* | `IT_core / 377` | **274 / 377 (72.7%)** |
| **Core Non-Helper Code-Complete** | `(IT_core + INT_core) / 377` | **361 / 377 (95.8%)** |

| Status | Count | % of 459 |
|---|---:|---:|
| `IMPLEMENTED_AND_TESTED` | 277 | 60.3% |
| `IMPLEMENTED_BUT_NOT_FULLY_TESTED` | 91 | 19.8% |
| `PARTIALLY_IMPLEMENTED` | 15 | 3.3% |
| `NOT_IMPLEMENTED` | 75 | 16.3% |
| `BLOCKED` | 1 | 0.2% |
| `NOT_APPLICABLE` | 0 | 0.0% |

## 2. Completed Capabilities (Implemented & Verified)

- **Core LAN Room & Identity**: Single Windows Wails v3 host app + shared React frontend, temporary display names, unique IDs, secret reconnect tokens, join approval/rejection, room lock & kick (`FR-009`), server-authoritative playback sync, late-join alignment, and constant-time secret comparison.
- **Real-Time Text Chat (3A)**: Room-scoped authenticated signaling, `100`-message RAM history, `500`-char Unicode validation, per-participant/IP rate limits, separate send/receive restrictions (no historical leakage on reconnect/re-enable), plain-text XSS escaping, unread dots, non-blocking writer serialization.
- **Compact Watch UI & Controls (3A.1 / 3A.2 / Scrubbing)**: Header room code + Copy Code, Settings drawer, compact two-row bottom dock, CC popover, Fit/Fill beside Fullscreen, pinch-to-zoom (`1.0x–3.0x`), 3-second Hold-to-Stop, YouTube-style buffered progress bar, and zero-flicker YouTube-style scrubbing (`scrub.ts`, `verify_scrubbing.cjs` `14/14` — `0` snapbacks across LAN & HTTPS).
- **Direct MP4, MKV Compat HLS & Stage 6 Cache**: Byte-range `206` streaming (128 KiB reads, 1s deadline throttle), FFmpeg H.264 stream-copy + E-AC-3/AC-3/DTS→AAC, `targetReadyLocked` long-seek fix, leading B-frame gap nudge, sliding HLS cache (`512 MiB` default, `256`/`1024 MiB` selectable), OS-locked orphan cleanup, and low-disk guards.
- **Multilingual Audio, Four-Mode Permissions & Option A (v2.7.2)**: Host-only `disable-both`, `audio-only`, `subtitles-only` (default), `enable-both`; shared video + separate audio renditions; `Audio for Everyone` vs `My Audio` / `Follow Room Default`; Option A lock/unlock clearing overrides atomically; raw multi-track `/api/movie/` denied with `403` when audio overrides are disallowed; synchronized embedded SRT/VTT/ASS-plain & local-only SRT/VTT.
- **Optional Secure HTTPS Base & Mode Picker (3B.2)**: Default `Offline LAN` vs optional `Secure HTTPS` with accessible `?` popovers, bundled PDF guide, DPAPI local secret protection, Argon2id + AES-256-GCM encrypted backup export/import, non-secret shareable profile export/import, custom Cloudflare DNS-01 provider (DNS Write-only), Lego v5 embedded ACME, IPv4/authoritative DNS propagation check (`dns_check.go`), per-response deadline extension, and anti-spoofing multicast conflict checks.
- **Security Hardening (v2.7 Phase 1B)**: `sameOriginRead`, loopback `.Unmap()` + port check, host-before-quota ordering, `playback-error` cooldown, `403` enforcement on guest/pending/rejected/cross-room requests, XSS/invite sanitization (`3/3` integration tests passing).
- **Independent Notification Chime Volume (`FR-046`, committed at `aeeb164`)**: Accessible `0–100%` range slider (`step="5"`, `aria-label`, `aria-valuetext`, `<output>`) independent of mute toggle, movie volume, seek, and voice/deafen/mic state (`notificationAudio.ts`, `Notifications.tsx`, `notifications.css`); persists in `sessionStorage` matching existing mute convention; capture-phase `window` `AudioContext` unlock fix for gestures inside `.movie-controls` / `.notification-panel`; low-volume exponential ramp floor. Verified by `tests/unit/notifications.test.mjs` (`3/3`) and `verify_notification_volume.cjs` (`6/6`, Web Audio peak gain spy + keyboard + reload + mute independence + `360x740` mobile check).
- **Embedded Subtitle Classification & Unsupported Disclosure (`FR-199` / `AC-101`, committed at `aeeb164`)**: Classifies embedded subtitle tracks as `text`, `styled`, `bitmap` (`PGS`/`VOBSUB`/`DVBSUB`/`XSUB`), or `unsupported` without spawning FFmpeg for unsupported tracks or shifting/renumbering supported indices (`subtitles.go`, `movie.go`, `subtitles.ts`, `SubtitleMenu.tsx`, `MoviePlayer.tsx`, `movie.css`); renders disabled unsupported items, ASS/SSA plain-text notice, and bitmap-only meta-line disclosure while keeping `Off` and local `SRT/VTT` usable and emitting zero false warnings. Verified by `TestSubtitleHintAndBitmapClassification`, `tests/unit/subtitles.test.mjs`, and `verify_subtitles_fr199.cjs` (`4/4`, desktop keyboard + `390x844`/`360x740` mobile). *(Physical phone check and real PGS/VobSub MKV fixture remain pending — `AC-101` stays `IMPLEMENTED_BUT_NOT_FULLY_TESTED`.)*
- **Independent Local Microphone Transmit Gain (`FR-090`, uncommitted on `stable`, `IMPLEMENTED_BUT_NOT_FULLY_TESTED`)**: Web Audio `MediaStreamAudioSourceNode → GainNode → MediaStreamAudioDestinationNode` pipeline (`0–200%`, `step="5"`, `100%` unity default, 15ms linear ramp de-zippering) with `sessionStorage` persistence (`vibesync.voice.micGain`), accessible slider + conditional `Reset` button, zero-renegotiation hot-swap on device switching, `AudioContext` cleanup on mic off/unmount, and safe raw-track fallback if Web Audio is unavailable/suspended. Verified by `tests/unit/voice.test.mjs` (`+3` unit tests) and `verify_mic_gain.cjs` (`8/8`, real WebRTC remote RMS scaling `0%=0.0000`, `50%=0.1068`, `100%=0.2090`, `200%=0.4384`, mute/deafen/movie/chime/remote-volume isolation, device switch, lifecycle/reload, plain HTTP LAN hiding, `360x740` mobile). *(Physical human microphone/speech clipping/echo-cancellation/speaker mix checks remain pending.)*
- **Personal Floating/Docked Chat & Idle Dimming (`FR-040` / `FR-041`, uncommitted on `stable`)**: Keeps Milestone 3A.2's docked desktop right-side / mobile bottom-sheet default while adding a personal `Float` / `Dock` header toggle (`sessionStorage` layout + clamped position), draggable viewport-clamped floating panel (defaults top-right `y=68px` clear of `Fullscreen` & bottom controls), resize/fullscreen re-clamping, Escape-to-launcher minimizing, and smooth active/idle dimming (`4s` timeout, `0.62` floating / `0.78` docked idle → `1.00` on hover/focus/typing/incoming message) without ever pausing playback (`Chat.tsx`, `chatUtils.ts`, `chat.css`, `room.css`, `main.tsx`). Verified by `tests/unit/Chat.test.mjs` (`+2` tests), `verify_chat_polish.cjs` (`6/6`), and `verify_3a2.cjs` (`7/7`).
- **Cloudflare DNS A-Record Sync on LAN IP Change (`FR-145` / `AC-062`, committed at `5746820`, `IMPLEMENTED_BUT_NOT_FULLY_TESTED`, DNS-safety audited)**: Defaults to **`diagnostics-only`** (never auto-writes DNS unless the host explicitly opts into `cloudflare-private-lan`). Strictly protects public IP A records (`ErrCFPublicRecordProtected` in both manual and auto modes), detects and refuses `CNAME`/`AAAA`/multiple-`A` conflicts (`ErrCFARecordConflict`), requires `confirmPrivateLan: true` (plus `allowCreate: true` for missing records), avoids guessing across multi-NIC hosts (never overwrites an A record matching any active local IP), provides explicit LAN-adapter selection, and never fakes `matchesLan: true` prior to DNS propagation (`config.go`, `cloudflare.go`, `acme.go`, `manager.go`, `server/{http,secure}.go`, `SecureAccess.tsx`, `secureUtils.ts`). Verified by `TestCloudflareUpdateARecordAndManagerSync`, `server/secure_test.go` (`-race`), and `verify_secure_access.cjs`. *(Live Cloudflare API & real DHCP LAN IP change drill remain pending.)*
- **Portable System A First-Run Consent Gate (`FR-047`, `FR-163`, `BR-028`, `AC-074`, committed & pushed at `b31cfa3`, `IMPLEMENTED_BUT_NOT_FULLY_TESTED`)**: Mirrors `scripts/windows/VibeSync.iss` for portable/no-installer Windows launches (`consent.go`, `consent_windows.go`, `consent_other.go`, `app.go`, `main.go`, `server/http.go`, `SystemAConsent.tsx`, `consent.css`, `main.tsx`). Recognizes installer registry acceptance (`HKCU\Software\VibeSync\SystemAConsent=1` + version) or atomic `system_a_consent.json` acceptance; enforces server-side `403` on `POST /api/create` and `POST /api/desktop/join` until explicitly accepted; discloses exact caps (`20%` CPU, `1,024 MB` RAM, `50 Mbps` upload, host toggle OFF by default); defaults unchecked; closes app cleanly on Decline while noting browser viewing stays available; skips completely for browser guests; fits `400x560` min window. Production builds always enforce consent; test builds opt in via `-require-system-a-consent` / `-consent-dir`. Verified by `desktop/consent_test.go` (`-race`) and `verify_system_a_consent.cjs` (`5/5`). *(Clean Windows VM installer wizard/decline check and System A runtime helper engine remain pending.)*
- **OS-Neutral Helper Foundation & Stage 6 Segment-Source Contract (`FR-165`, `FR-169`, `FR-184`, `FR-185`, `FR-186`, uncommitted on `stable`)**: Adds zero-OS-dependency `backend/internal/helper/{protocol,adapters,coordinator,segments}.go` (`ProtocolVersion=1`, Windows eligible with consent, macOS/Linux future schema only, Android/iOS & all browsers strictly blocked, forged role rejection, fixed `20%` CPU / `1,024 MB` RAM / `50 Mbps` System A caps independent of System B, replaceable consent/lifecycle/network/meter/limiter adapter interfaces, non-blocking idle gate, scoped HMAC-SHA256 segment tokens, SHA-256 verification + rewind, direct-host failover), read-only `compat/catalog.go` (`SnapshotCatalog` without disk paths), `room/helper.go` + host-only `system-a` toggle (defaults OFF) across `room/store.go`, `server/{http,live}.go` (`GET /api/helper/catalog`), `client.ts`, and `RoomSettings.tsx` (with honest `"no relay workers active in this build"` note). Verified by `helper/helper_test.go` (fake adapters independent of WebView2/registry — `AC-088`), `room/helper_test.go` (real `av-eac3-10s.mkv` & `tri_mixed.mkv`), `server/helper_test.go`, and `verify_helper_policy.cjs` (`5/5`). *(`FR-184`, `FR-185`, `AC-088` → `IMPLEMENTED_AND_TESTED`; `FR-165`, `FR-169`, `FR-186`, `NFR-048` → `IMPLEMENTED_BUT_NOT_FULLY_TESTED`; live multi-PC helper relay workers & OS Job Object limiter remain pending.)*

## 3. Partially Completed Capabilities (Code Gaps Remaining)

| Area | SRS IDs | Gap |
|---|---|---|
| **Optional QR code** | `FR-003` | Join code and link work; optional QR presentation is not implemented. |
| **Container coverage** | `FR-017` | MP4/M4V/WebM/MKV supported; AVI/legacy formats and video transcoding are not implemented. |
| **Endurance & pressure coverage** | `FR-206`, `NFR-057`, `BR-042`, `AC-116` | Only 181s real-time combined run completed (`p2_22m.mkv` 22.4 Mbps at 256/512/1024 MiB); 45/70 Mbps fixtures absent and 2–3h unattended run not executed. |
| **Helper caps, authority & rendition compat** | `FR-166`, `FR-180`, `FR-205`, `AC-087`, `AC-090` | Protocol/cap/auth/eligibility/Stage 6 segment-source contract done; live multi-PC helper relay transport & OS Job Object enforcement adapter pending. |

## 4. Missing Capabilities (Not Implemented — Outside Initial Core Release)

- **Systems A & B Helper Runtime** (`FR-033`, `FR-048..057`, `FR-064`, `FR-068..070`, `FR-073`, `FR-164`, `FR-167..168`, `FR-170..179`, `FR-181..183`, `FR-187`, `NFR-012`, `NFR-022`, `NFR-045..047`, `NFR-049..050`, `BR-005`, `BR-029..033`, `BR-041`, `AC-011..012`, `AC-019..020`, `AC-075..086`, `AC-089`, `AC-091`, `AC-113`): OS-neutral `internal/helper` foundation, host toggle, idle gate, and Stage 6 segment-source contract are now implemented; live multi-PC relay workers, adaptive allocator, OS Job Object / bandwidth enforcement adapter, manual task Accept/Reject UI, Equal/Custom weight distributor, telemetry UI, and native macOS/Linux helper apps remain unimplemented.
- **Multi-Device Physical LAN Scaling Benchmarks** (`NFR-005`, `NFR-016`, `NFR-021`, `NFR-031`, `AC-013`, `AC-017`, `AC-025`, `AC-049`): Only simulated HTTP rate-limit test (`3` & `10` viewers on one IP) exists.
- **SFU Forwarder** (`NFR-017`): Current WebRTC voice/camera uses peer-to-peer mesh only.

## 5. Critical Release Blockers (Before Public Beta)

1. **FFmpeg Minimal LGPL Packaging, License & Patent Review** (`BR-042`, `AC-116`, `MILESTONE_3D_2B.md`): Repo uses dev BtbN build in ignored `.tools/ffmpeg/`; reproducible minimal LGPLv3 build, complete source offer/notices, and H.264/AAC/E-AC-3/AC-3/DTS patent review are still open.
2. **Production Code-Signing & Release Key Provisioning** (`BR-042`, `CHECKPOINT_V1_2.md`, `RELEASE_SIGNING.md`): Note that offline production Ed25519 root key (`root-2026-1`), `VIBESYNC_PUBKEYS_JSON` in GitHub `release` env, and EV/OV Authenticode cert are not provisioned yet (dev builds run unconfigured). *(Tracked in v2.7.3 addendum / release ops, directly impacts beta ship readiness.)*
3. **Full 2–3-Hour Real-Time Endurance Run (`BLOCKED` — `AC-105`, `FR-206`, `NFR-057`)**: Blocked until a real >=180-minute decodable subtitled test movie is supplied and `run_endurance.cjs --minutes 180` completes cleanly.
4. **Physical-Device Verification Matrix (`AC-115`, `AC-125`, `AC-128`, `AC-059..061`, `FR-022..028`)**: Zero physical POCO X7 / iPhone Safari / real human voice / real webcam / dual-audio-output sign-offs recorded on `e1b16e3`.
5. **Clean Windows VM Installer Test (`AC-074`, `FR-163`)**: Installer System A wizard, Decline abort, WebView2 check, UAC prompt, and SmartScreen behavior have not been verified in a clean VM.

## 6. Physical-Device Verification Checklist (Code Exists — Needs Real Hardware)

- [ ] **POCO X7 Android Chrome (Wi-Fi)**: Offline LAN & Secure HTTPS (`watch.teamdatabreach.cv:8443`) — `Adbhut`, `SignalS02E01`, `Tere.Ishk.Mein` long-seek timing, seek-bar scrubbing, touch fullscreen auto-hide/wake, pinch-to-zoom, multilingual audio, `Follow Room Default` vs `My Audio`, Option A lock/unlock + reconnect (`AC-115`, `AC-125`, `AC-128`).
- [ ] **iPhone Safari & macOS Safari**: Direct MP4, HLS compat/native fallback, alternate audio tracks, invite join, HTTPS without CA install (`FR-012`, `FR-065`, `FR-196`, `AC-059`, `AC-099`).
- [ ] **Real Human Voice Chat**: 2–3 real participants speaking over Wi-Fi — mic mute, echo cancellation, speaking indicator, per-person volume, deafen, selective listening, unplug/reconnect, and local microphone transmit gain (`0%`/`50%`/`100%`/`200%` headroom, clipping, AGC interaction, and four-way audio mix independence) (`FR-022`, `FR-027`, `FR-089..099`, `AC-033..036`).
- [ ] **Real Webcams**: Live hardware camera start/stop, camera switching, `Hide All` / `Show Selected` bandwidth drop, fullscreen drag/resize (`FR-023..028`, `FR-102..116`, `AC-009`, `AC-037..040`).
- [ ] **Dual Physical Audio Outputs**: Headphones vs speakers `setSinkId` switch & unplug fallback (`FR-101`).
- [ ] **Windows Host OS Checks**: Physical-keyboard `Escape` in native Wails fullscreen (`AC-047`), real OS default browser launch from `Open in Browser` (`FR-071`), PC reboot domain config persistence (`AC-052`).
- [ ] **Notification Chime Audibility (`FR-046`)**: Verify real laptop/phone speaker audibility at 0%, intermediate, and 100% chime volume plus mute/unmute independence (automated tests used Web Audio spies).
- [ ] **Real Bitmap Subtitle Fixture & Phone Check (`FR-199` / `AC-101`)**: Test a real MKV containing PGS/VobSub/DVBSUB tracks plus physical POCO X7 / iPhone Safari subtitle menu disclosure.
- [ ] **Real Cloudflare DNS & Renewal Drill (`FR-145` / `AC-062`)**: Test manual `Update DNS A Record` and DHCP LAN IP change auto-heal against a live Cloudflare DNS-only zone plus a real renewal window.
- [ ] **Offline Hotspot & Packet Capture**: Internet OFF after room creation (`AC-001`, `AC-014`, `AC-066`), concurrent internet (`AC-015`), WAN-cut mid-HTTPS room (`AC-072`, `NFR-044`), Wireshark LAN-only verification (`AC-016`), DNS-rebinding router check (`FR-139`).

## 7. Security & Endurance Gates

| Gate | Current Status | Evidence |
|---|---|---|
| Host/guest/pending/rejected/cross-room auth | **PASS (automated)** | `v2_7_phase1_hardening_results.md`, `server/auth_audit_test.go`, `desktop/auth_audit_test.go`, `verify_client_trust.cjs` |
| XSS / invite / secret redaction | **PASS (automated)** | `xss_and_invite_security.test.mjs` (`3/3`), `dns_check_test.go`, `secure_test.go` |
| Go race detector (`-race`) | **PASS (rerun)** | `go -C backend vet ./...` (`VET=0`) + `helper` (`1.843s`), `compat` (`7.299s`), `room` (`1.918s`), `server` (`6.702s`), `secure` (`42.349s`), `logs` (`1.748s`), `desktop` (`3.622s`) PASS with `VIBESYNC_FFMPEG_DIR` |
| Frontend unit & build | **PASS (rerun)** | `110/110` unit tests PASS (`1092.31ms`), `tsc --noEmit && vite build` PASS (`1.43s`), desktop rebuild `BUILD_EXIT=0` |
| Helper policy & full regressions E2E | **PASS (uncommitted)** | `verify_helper_policy.cjs` (`5/5`), `verify_system_a_consent.cjs` (`5/5`), `verify_room_controls.cjs` (PASS), `verify_chat_polish.cjs` (`6/6`), `verify_notification_volume.cjs` (`6/6`), `verify_mic_gain.cjs` (`8/8`), `verify_subtitles_fr199.cjs` (`4/4`), `verify_secure_access.cjs` (PASS), `verify_3a2.cjs` (`7/7`), `verify_compact_ui.cjs` (PASS), `STRAY=0` |
| High-bitrate Stage 6 cache stress (`256/512/1024 MiB`) | **PARTIAL** | `p2_22m.mkv` (`22.4 Mbps`) PASS; `45/70 Mbps` multi-rendition fixtures missing on disk |
| Full 2–3-hour real-time endurance | **BLOCKED / NOT TESTED** | Only `181s` bounded run executed (`maxSyncSpreadSec: 0`, `leftoverCacheBytes: 0`) |
| 10/20/50-participant physical LAN benchmark | **NOT TESTED** | Simulated HTTP rate-limit test only |
| FFmpeg LGPL minimal build & patent review | **OPEN BLOCKER** | Dev BtbN binary in ignored `.tools/ffmpeg/` |

## 8. Recommended Next Development Order

1. **Physical-Device Verification Milestone** (zero new coding required): Execute the checklist in Section 6 on POCO X7, iPhone Safari, real mics/webcams, dual audio outputs, physical Escape, hotspot WAN-off, and Wireshark packet capture; fix only real defects discovered.
2. **Targeted Core Polish (Small Code Gaps)**: Optionally add optional QR code (`FR-003`) if desired for v1.3 (`FR-046` and `FR-199` automated scope complete at `aeeb164`; `FR-090` automated scope complete and awaiting real human mic/speaker verification alongside `AC-101`).
3. **Endurance & High-Bitrate Validation**: Supply >=180-minute subtitled movie + 45/70 Mbps multi-rendition fixtures; run `run_endurance.cjs --minutes 180` and `VIBESYNC_STRESS=1` (`AC-104`, `AC-105`).
4. **Public Beta Packaging & Signing Readiness**: Build minimal LGPLv3 FFmpeg + notices, complete license/patent review, generate offline Ed25519 root key (`root-2026-1`), configure Authenticode & GitHub Environment `release`, and run clean-VM installer validation (`BR-042`, `AC-116`).
5. **Multi-Device LAN Scaling Benchmarks** (`2/5/10/20` real devices) before claiming any capacity envelope.
6. **Future Scope (Post-v1.3 — Do Not Block Initial Release)**: Systems A & B helper runtime (`internal/helper`), portable System A consent UI, SFU forwarder, and future native macOS/Linux helpers.
