# VibeSync v2.7 — Phase 1B Security Hardening & Regression Results

> **Hardening changes are intentionally left UNCOMMITTED for review.** Do not push or start Phase 2 Media Permissions until approved.

---

## 1. Starting Git HEAD & Branch
- **Branch:** `codex/mkv-phase-1` (`[ahead 1]` local commit only — not pushed)
- **Starting HEAD (pushed):** `dee93a87333b51fc2ba0af9bb96e2423c15ad3a0` (`docs: add VibeSync SRS v2.7`)
- **Protected Tag:** `sync-stable-v1-poco-x7` → `fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053` (unchanged)

## 2. Phase 1 Audit Baseline Commit
- **Commit:** `fdbc460d6b809246a91d16718bb5f492213c59e7` (`fdbc460`)
- **Message:** `test: add v2.7 authorization security audit`
- **Contents:** Only the 5 Phase 1 audit test & report files (`5 files changed, 1316 insertions(+)`, `SECRET_HITS=0`, `git diff --cached --check` passed; zero production or SRS edits).

## 3. L-1 Through L-7 Final Disposition

| ID | Severity | Status | Disposition |
| --- | :---: | :---: | --- |
| **L-1** | LOW | **FIXED** | Added `sameOriginRead(r)` in `server/http.go` and `desktop/app.go`; enforced on `GET /api/cache`, `GET /api/movie/*`, `GET /api/desktop/movie/*`, and reinforced on `/api/live` + `/api/probe`. Rejects any present cross-origin/duplicate `Origin` and any present non-`same-origin` `Sec-Fetch-Site` (`same-site`, `cross-site`, `none`, duplicates), blocking same-site cross-port localhost pages under RFC 6265bis while preserving plain-HTTP LAN browsers and Go clients that omit both headers. Zero CORS expansion. |
| **L-2** | LOW | **FIXED** | `desktop/app.go` `POST /api/desktop/open` now returns HTTP **`403`** when `errors.Is(e, room.ErrDenied)` (matching `open-logs` / `open-cache`), preserving `400` for unrelated picker/movie errors. |
| **L-3** | LOW | **FIXED** | Added lock-protected `Subscription.IsHost()` in `room/store.go`. `server/live.go` checks `sub.IsHost()` **before** charging `chat-perm`, `voice-perm`, or `control-*` (`playback`) buckets, and separates `voice-state` into its own `"voice-state"` (`60/min`) bucket so same-IP guests cannot starve host controls. |
| **L-4** | LOW | **MEASURED / DOCUMENTED** | Controlled measurement added (`TestCompatSegmentAndDirectRangeMidStreamRevocation`). Direct Range aborts after 1 chunk (`32,768` bytes / `4,160,724` bytes, `unexpected EOF`). Compat HLS finishes only the single already-open `2 s` segment (`48,212` bytes on `eac3-long.mkv`; up to ~`17.5 MB` theoretical max at `70 Mbps`), and **both** follow-up `index.m3u8` and `seg-00001.m4s` immediately return **`403`**. No sustained unauthorized access; HLS engine intentionally left unchanged to preserve Stage 6 refcounting and performance. |
| **L-5** | LOW | **FIXED** | `room/sync.go` rejects `playback-error` carrying unexpected control fields (`MovieID`, `Position`, `ID`, `Allowed`) and enforces a **per-participant 10 s cooldown** (`lastPlayErrAt`). `server/live.go` additionally drops `playback-error` carrying `text`/`active`/`to`/`kind`/`role`/`data`. `logs.Logger` continues recording only redacted enum lines (`<IST> IST playback-error`), keeping legitimate viewer diagnostics active without log amplification. |
| **L-6** | LOW | **FIXED** | Added `room.EqualSecret(a, b string) bool` using `crypto/subtle.ConstantTimeCompare` (rejecting empty and mismatched lengths) and replaced secret comparisons in `room/store.go` (`isOwner`, `Leave`, `Subscribe`), `room/movie.go` (`mediaAllowed`, `MediaIdentity`), `server/movie.go` (Bearer owner check), `desktop/app.go` (`allowed`, `bootstrap`, `live` hello), and `desktop/movie.go` (`vs_desktop`). Token formats unchanged. |
| **L-7** | LOW | **HARDENED (partial; documented)** | `desktop/app.go` `loopback(r)` now calls `peer.Addr().Unmap()` (normalizing IPv4-mapped loopback `::ffff:127.0.0.1`) and enforces `r.Host` port matching `http.LocalAddrContextKey` when present. No arbitrary room participant cap added (see proposal in Section 13). `discovery` 10/s interface-global limit left unchanged (availability only; manual IP remains available). |

## 4. Changed Production Files (10 files total incl. updated tests)
- Production (`8` files):
  - `backend/internal/room/store.go` (`EqualSecret`, `IsHost`, `lastPlayErrAt`)
  - `backend/internal/room/movie.go` (`EqualSecret`)
  - `backend/internal/room/sync.go` (`playback-error` field validation + 10 s cooldown)
  - `backend/internal/server/http.go` (`sameOriginRead` on `/api/cache`, `/api/movie/`, `/api/desktop/movie/`, `/api/live`, `/api/probe`)
  - `backend/internal/server/movie.go` (`room.EqualSecret` on Bearer owner guard)
  - `backend/internal/server/live.go` (host check before quota, separate `voice-state` bucket, `playback-error` extra-field guard)
  - `backend/desktop/app.go` (`loopback` `.Unmap()` + port check, `sameOriginRead`, `room.EqualSecret`, `403` for `open` `ErrDenied`)
  - `backend/desktop/movie.go` (`sameOriginRead` + `room.EqualSecret`)
- Tests (`2` files updated):
  - `backend/internal/server/auth_audit_test.go`
  - `backend/desktop/auth_audit_test.go`

## 5. Specific Test Cases Added / Updated
- **L-1:** `TestLoopbackDNSRebindingAndCrossOriginMatrix` (foreign `Origin`, `http://localhost:9999`, `Sec-Fetch-Site: same-site`/`cross-site`/`none`/duplicate across `/api/cache`, `/api/movie/*`, `/api/movie/*/compat/*`, `/api/movie/*/subtitle/*`, `/api/desktop/movie/*`, legitimate `same-origin`, missing headers, plain-HTTP LAN pass-through) + `TestDesktopMovieProxyCrossPortAndTraversal`.
- **L-2:** `TestDesktopHostOnlyRoutesRejectMissingOrGuestCredentials` (`open` now strictly expects `403` for guest/bad owner).
- **L-3:** `TestPerIPGuestPermSpamDoesNotStarveHost` (`150` spoofed `chat-all` + `150` `voice-all` + `150` `control-all` + `65` `voice-state` on host's loopback IP; host toggles still apply immediately).
- **L-4:** `TestCompatSegmentAndDirectRangeMidStreamRevocation` (live revocation measurement on `movie.mp4` + `eac3-long.mkv`).
- **L-5:** `TestPlaybackErrorHardeningAndCooldown` (isolated temp log dir, rejects `movieId`/`position`, 10 rapid calls produce exactly 1 line, zero name/token leaked).
- **L-6:** `TestEqualSecretConstantTime` (identical, empty/empty, empty/non-empty, truncated, extended, cross-room).
- **L-7:** IPv4-mapped loopback `[::ffff:127.0.0.1]:54321` match + mismatched port rejection in `TestDesktopMovieProxyCrossPortAndTraversal`.

## 6. Actual Test Results & Rebuilt Binaries
- **`scripts\build.ps1 -TestDesktop`:** **PASS** (`tsc --noEmit && vite build` `511 ms`, rebuilt `VibeSync.exe`, `vibesync-server.exe`, `VibeSync-test.exe`).
- **`scripts\test.ps1 -Race -All` (`VIBESYNC_FFMPEG_DIR` & `VIBESYNC_FIXTURES` set):** **PASS**
  - Frontend unit tests: **`59/59` PASS** (`1.197 s`)
  - Frontend typecheck + production build: **PASS** (`411 ms`)
  - `go vet ./...`: **PASS**
  - Go `-race` packages: `desktop` **47.2%**, `compat` **67.5%**, `discovery` **46.1%**, `logs` **73.8%**, `room` **80.0%**, `server` **78.2%**
- **`TestCompatSegmentAndDirectRangeMidStreamRevocation`:** **PASS** (`0.34 s`)
  - Direct Range after revoke: `extraBytes=32768` / `4160724`, `elapsed=0s`, `err=unexpected EOF`, follow-up **`403`**
  - Compat HLS segment after revoke: `inFlightBytes=48212`, `elapsed=0s`, follow-up `index.m3u8` **`403`**, `seg-00001.m4s` **`403`**
- **`tests/integration/security/xss_and_invite_security.test.mjs`:** **PASS** (`3/3`, `233 ms`)
- **E2E Regression Suite (all `EXIT=0`):**
  - `tests/e2e/security/verify_client_trust.cjs`: **PASS** (`CLIENT_TRUST_SECURITY_E2E_PASS {"cache":403,"admin":403,"open":403}`)
  - `tests/e2e/verify_invite_flow.cjs`: **PASS** (`INVITE_FLOW_ALL_PASS`)
  - `tests/e2e/verify_mobile_polish.cjs`: **PASS** (`MOBILE_POLISH_ALL_PASS`) — direct MP4, buffered progress, layouts, auto-hide, draggable dot, WS reconnect, Escape order, sliding HLS `302–314 s` on `4800.016 s`, subtitles, `End room` teardown
  - `tests/e2e/verify_controls_layout.cjs`: **PASS** (`CONTROLS_LAYOUT_ALL_PASS`)
  - `tests/e2e/verify_pinch_zoom.cjs`: **PASS** (`PINCH_ZOOM_ALL_PASS`)
  - `scripts/voice-test.cjs`: **PASS** (`EXIT=0`)
  - `tests/e2e/stability-test.cjs edges`: **PASS** (`EXIT=0`)
- **`STRAY_PROCS=0`** (no lingering `ffmpeg.exe`, `VibeSync.exe`, `VibeSync-test.exe`, or `vibesync-server.exe`).

## 7. New Vulnerabilities Discovered
None (`0` new CRITICAL, HIGH, or MEDIUM findings).

## 8–9. HTTP, WebSocket & Cross-Origin Authorization Evidence
- All credentialed `GET` endpoints now enforce `sameOriginRead(r)` (`Origin` if present must match `"http://" + r.Host`; `Sec-Fetch-Site` if present must equal `"same-origin"`). No `Access-Control-Allow-Origin` header is emitted anywhere.
- WebSocket `/api/live` and `/api/probe` keep strict `sameOrigin(r)` + `sameOriginRead(r)`; host-only commands check `sub.IsHost()` before charging host quotas.
- `X-Forwarded-For`, `X-Real-IP`, and `Forwarded` remain completely ignored.

## 10–12. Media, Invitation, Mobile, Go Race & Frontend Results
- Direct HTTP Range playback, HLS compat streaming, embedded/external subtitles, WS reconnect preservation, pinch-to-zoom, bottom controls layout, invite auto-joining, voice, chat, and sync edge transitions all passed on the rebuilt hardened binary (`task-1597`).
- Physical POCO X7 Android Chrome post-hardening check: **NOT TESTED** (emulation/desktop only in Phase 1B).

## 13. Remaining Security Limitations & Proposals
- **L-4 trade-off:** One in-flight ~2 s HLS segment completes on mid-segment revocation; next playlist/segment request returns `403`. Wrapping `handle.File` in a per-chunk guard is unnecessary unless strict mid-segment cutoff is required later.
- **Room participant cap proposal (not yet implemented):** Current `room.Store.people` has no cap (bounded only by `20/min/IP` join throttle and `128` global / `16` per-IP WS slots). Recommend a configurable soft cap of `64` participants (well above the `16` single-IP ceiling and `10`-viewer tested load, preventing unbounded memory/timer growth across many LAN IPs) once multi-IP load testing validates target capacity.
- **Discovery UDP rate limit:** Interface-global `10/s` limit remains unchanged (availability-only; manual LAN IP unaffected).
- **Room moderation (`kick` / `ban` / lock):** Deferred per scope; rejected users can submit a fresh join request (queued behind approval when ON).
- **Future HTTPS/WSS:** When optional HTTPS mode is added, set `Secure: true` on `vs_owner`, `vs_desktop`, and `vs_media_*` cookies.

## 14. Compatibility Trade-Offs
- Direct address-bar navigation (`Sec-Fetch-Site: none`) to `/api/cache`, `/api/movie/*`, or `/api/desktop/movie/*` is now blocked (`403`); normal VibeSync UI `fetch`, `hls.js`, `<video>`, `<track>`, plain-HTTP LAN browsers (which omit Fetch Metadata), and Go desktop proxy clients continue working unchanged.

## 15. Final Git Status
```text
## codex/mkv-phase-1...origin/codex/mkv-phase-1 [ahead 1]
 M backend/desktop/app.go
 M backend/desktop/auth_audit_test.go
 M backend/desktop/movie.go
 M backend/internal/room/movie.go
 M backend/internal/room/store.go
 M backend/internal/room/sync.go
 M backend/internal/server/auth_audit_test.go
 M backend/internal/server/http.go
 M backend/internal/server/live.go
 M backend/internal/server/movie.go
?? tests/reports/security/v2_7_phase1_hardening_results.md
```
- Audit checkpoint commit: `fdbc460d6b809246a91d16718bb5f492213c59e7` (local only, `[ahead 1]`)
- Protected tag: `sync-stable-v1-poco-x7` at `fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053`
- Hardening changes: **uncommitted** as requested. Nothing pushed. SRS v2.7 untouched.
