# VibeSync v2.7 — Phase 1 Host/Admin Security Audit & Authorization Report

> **Audit-only milestone.** Zero production code was modified. All credential values in tests and logs are redacted/ephemeral (`t.TempDir()` / in-memory). Passing tests provide concrete evidence for tested paths; they do **not** prove the application is completely secure.

---

## 1. Starting Branch, HEAD & Git Status
- **Branch:** `codex/mkv-phase-1` (`origin/codex/mkv-phase-1 == dee93a8`)
- **HEAD:** `dee93a87333b51fc2ba0af9bb96e2423c15ad3a0` (`docs: add VibeSync SRS v2.7`) — exact match
- **Protected Tag:** `sync-stable-v1-poco-x7` → `fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053` (unchanged)
- **Starting working tree:** clean
- **Toolchain:** `go1.27.5 windows/amd64`, Node `v24.15.0`, FFmpeg `n8.1.4-43-gfc652537fd-20261223` (LGPL)

---

## 2. Authentication Architecture Overview
- **Single room per server instance** (`backend/internal/room/store.go:84-103`), RAM-only state, no account database.
- **Host / Owner (`vs_owner` cookie):**
  - 32-byte `crypto/rand` token encoded base64url (43 chars, 256 bits) issued on `POST /api/create` (`room/store.go:108-112`, `server/http.go:160-166`).
  - Cookie flags: `Path=/api`, `HttpOnly=true`, `SameSite=Strict` (no `Secure` flag because default mode is offline HTTP LAN/loopback).
  - Accepted **only** when `isLocalHost(r)` holds: actual TCP peer `r.RemoteAddr` is loopback **and** `r.Host` is `localhost:<port>` or `127.0.0.1:<port>` (`server/http.go:154-160`). Forwarding headers (`X-Forwarded-For`, `X-Real-IP`, `Forwarded`) are never consulted.
- **Windows Desktop Shell (`vs_desktop` cookie):**
  - Separate 256-bit `crypto/rand` secret issued once via `GET /desktop/start/<one-time-bootstrap>` on loopback only (`desktop/app.go:75-92`); bootstrap cleared on first use.
  - Cookie flags: `Path=/api`, `HttpOnly=true`, `SameSite=Strict`.
  - Grants access to `/api/desktop/*` only on loopback + matching `Origin`. Host-only desktop openers (`open`, `open-logs`, `open-cache`) additionally require a valid `vs_owner` cookie verified by `rooms.IsOwner` (`desktop/app.go:155-199`).
  - Desktop guest proxy (`desktop/app.go:286-412`, `desktop/movie.go:15-95`) pins **only** this app's guest credential (`Authorization: Bearer <guest>` for movie HTTP, first-frame `token` for WS), rejects `host:true`, and drops all host-only WS actions.
- **Guests (opaque token + scoped media cookie):**
  - `POST /api/join` requires the 8-char room code (32-symbol alphabet, 40 uniform bits via `n&31`, `room/store.go:114-121`) + sanitized display name (`1–32` runes, rejects control/`Cf`/`Zl`/`Zp`).
  - Returns an opaque 256-bit token stored in browser `sessionStorage` (`vibesync.guest.v1`, `frontend/src/client.ts:89-103`) — **never** in `localStorage` or URLs.
  - WebSocket authenticates via first frame (never query string); `hello.Host == true` ignores client `hello.Token` and substitutes `owner(r)` (`server/live.go:36-41`).
  - `POST /api/media-session` exchanges an **admitted, currently connected** guest token (rejects owner/pending/rejected) for an `HttpOnly; SameSite=Strict; Path=/api/movie/` cookie `vs_media_<viewerId>`.
- **Unused / Disconnected Expiry:** `grace = 60s` (`room/store.go:19,179-190`); checked both by timer and inline inside `Subscribe`.

---

## 3. Actual Role & Permission Matrix

| Capability | A: Unauth LAN | B: Pending | C: Rejected | D: Approved Guest | E: Left / Expired | F: Host / Owner | G: Other-Room Tok | H: Forged Creds | I: Untrusted Webpage | J: Future Helper (Design) |
| --- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `GET /api/health`, `GET /api/probe` (same-origin) | ALLOW | ALLOW | ALLOW | ALLOW | ALLOW | ALLOW | ALLOW | ALLOW | DENY (403 on WS/bad Host) | N/A |
| `POST /api/join` (20/min/IP) | ALLOW (with code) | ALLOW | ALLOW* | ALLOW | ALLOW | ALLOW | ALLOW | DENY (400) | DENY (403 Origin) | No extra right |
| `POST /api/create` (loopback idle only) | DENY (403) | DENY (403/400) | DENY (403/400) | DENY (403/400) | DENY (403/400) | DENY (400 ErrBusy) | DENY (403/400) | DENY (403/400) | DENY (403) | DENY |
| `POST /api/host` | DENY (403) | `active:false` | `active:false` | `active:false` | `active:false` | `active:true` + addrs | `active:false` | `active:false` | DENY (403) | DENY |
| `POST /api/admin` (`accept`/`reject`/`policy`/`stop-movie`/`end`) | DENY (403) | DENY (403) | DENY (403) | DENY (403) | DENY (403) | ALLOW (loopback) | DENY (403) | DENY (403/400) | DENY (403) | DENY |
| `POST /api/logs`, `GET /api/cache`, `POST /api/cache/{limit,clear}` | DENY (403) | DENY (403) | DENY (403) | DENY (403) | DENY (403) | ALLOW (loopback) | DENY (403) | DENY (403) | DENY on POST** | DENY |
| `POST /api/desktop/{open,open-logs,open-cache}` | DENY (403) | DENY (403) | DENY (403) | DENY (403) | DENY (403) | ALLOW (`vs_desktop`+`vs_owner`) | DENY (403) | DENY (403/400***) | DENY (403) | DENY |
| `POST /api/media-session` | DENY (403) | DENY (403) | DENY (403) | ALLOW | DENY (403) | DENY (403) | DENY (403) | DENY (403) | DENY (403) | Task-scoped only |
| `GET /api/movie/{id}` / compat / subtitle | DENY (403) | DENY (403) | DENY (403) | ALLOW (active WS) | DENY (403) | ALLOW (`vs_owner`) | DENY (403) | DENY (403) | DENY cross-site** | Task-scoped only |
| WS `admitted` snapshot / chat / voice | DENY | `status:pending` only | `status:rejected`→close | ALLOW per policy | `status:expired`→close | ALLOW (host fields) | `status:expired` | `status:expired` | DENY (403 Origin) | No host view |
| WS `play`/`pause`/`toggle`/`seek`/`skip` | DENY | DENY | DENY | Only if `canControl` | DENY | ALLOW | DENY | DENY | DENY | DENY |
| WS `{control,chat,voice}-{all,member,receive}` | DENY | DENY | DENY | DENY | DENY | ALLOW | DENY | DENY | DENY | DENY |
| WS `playback-error` (log event) | DENY | DENY | DENY | ALLOW (rate-limited) | DENY | ALLOW | DENY | DENY | DENY | DENY |
| Kick / ban existing admitted guest | — | — | — | — | — | **Not implemented** | — | — | — | — |

*\*Rejected token is permanently invalidated; however, without a banlist feature, a rejected user could submit a fresh `POST /api/join` with the room code (still gated by approval policy when ON).*
*\*\*See Finding L-1 (`GET /api/cache` / `GET /api/movie/*` / `GET /api/desktop/movie/*` lack `Origin`/`Sec-Fetch-Site` check; cross-site blocked by `SameSite=Strict` + no CORS, but another localhost port is same-site).*
*\*\*\*See Finding L-2 (`POST /api/desktop/open` returns `400` instead of `403` on `ErrDenied`, still denied with zero side effects).*

---

## 4. Enumerated HTTP Endpoints & Owners

| Method & Route | Enforcement Code | Required Credential | Rate Limit (per TCP IP / min) | Result |
| --- | --- | --- | --- | :---: |
| `GET /api/health` | `server/http.go:84-86` | `localRequest` only (no room state leaked) | `api` 120 | **PASS** |
| `GET /api/probe` (WS) | `server/http.go:87,97`, `server/live.go:303-318` | `localRequest` + `sameOrigin` | `api` 120, sockets 16 | **PASS** |
| `POST /api/create` | `server/http.go:207-227`, `room/store.go:136-152` | `isLocalHost` + `sameOrigin` + idle room | `entry` 20 | **PASS** |
| `POST /api/host` | `server/http.go:194-205` | `isLocalHost` + `sameOrigin` (returns `addresses` only if `IsOwner`) | `api` 120 | **PASS** |
| `POST /api/join` | `server/http.go:229-240`, `room/store.go:154-175` | `localRequest` + `sameOrigin` + valid room code | `entry` 20 | **PASS** |
| `POST /api/leave` | `server/http.go:242-253`, `room/store.go:313-323` | `localRequest` + `sameOrigin` + non-host token | `api` 120 | **PASS** |
| `POST /api/admin` | `server/http.go:255-270`, `room/store.go:219-284` | `owner(r)` (`isLocalHost` + `vs_owner`) + `sameOrigin` | `api` 120 | **PASS** |
| `POST /api/logs` | `server/http.go:34-40` | `owner(r)` + `sameOrigin` | `api` 120 | **PASS** |
| `GET /api/cache` | `server/http.go:41-47` | `owner(r)` (no `Origin` check — **L-1**) | `api` 120 | **PASS (L-1)** |
| `POST /api/cache/limit` | `server/http.go:48-63` | `owner(r)` + `sameOrigin` + allowlist `{256,512,1024}` | `api` 120 | **PASS** |
| `POST /api/cache/clear` | `server/http.go:64-70` | `owner(r)` + `sameOrigin` | `api` 120 | **PASS** |
| `POST /api/media-session` | `server/movie.go:15-31` | `sameOrigin` + non-owner `MediaAllowed(token)` | `api` 120 | **PASS** |
| `GET /api/movie/{id}` | `server/movie.go:32-66`, `room/movie.go:195-225` | `owner(r)` or `vs_media_<v>` or `Bearer` (non-owner) + active WS | `media` 1200, sockets 16 | **PASS (L-1)** |
| `GET /api/movie/{id}/compat/{gen}/{asset}` | `server/movie.go:68-119`, `room/movie.go:138-159` | Same as movie + regex allowlists (`GenPattern`, `AssetPattern`) | `media` 1200, sockets 16 | **PASS (L-1, L-4)** |
| `GET /api/movie/{id}/subtitle/{file}` | `server/movie.go:136-181`, `room/movie.go:164-174` | Same as movie + `.vtt` index `0..15` | `media` 1200, sockets 16 | **PASS (L-1)** |
| `GET /api/live` (WS) | `server/live.go:22-300` | `sameOrigin` + first-frame token (or `owner(r)` when `host:true`) | `api` 120, sockets 16 | **PASS** |
| `GET /desktop/start/{bootstrap}` | `desktop/app.go:75-92` | `loopback` + single-use bootstrap secret | — | **PASS** |
| `POST /api/desktop/{open,open-logs,open-cache}` | `desktop/app.go:155-199`, `desktop/main.go:148-181` | `d.allowed(r)` + `vs_owner` + `rooms.IsOwner` | `api` 120 | **PASS (L-2)** |
| `POST /api/desktop/{join,leave,fullscreen*}` | `desktop/app.go:205-283` | `d.allowed(r)` (`loopback` + `vs_desktop` + `sameOrigin`) | `api` 120 | **PASS** |
| `GET /api/desktop/live` (WS) | `desktop/app.go:286-412` | `d.allowed(r)` + pinned guest token + `host:false` | slots 16 | **PASS** |
| `GET/HEAD /api/desktop/movie/*` | `desktop/app.go:142-145`, `desktop/movie.go:15-95` | `loopback` + `vs_desktop` + strict regex (no `Origin` — **L-1**) | `media` 1200, slots 16 | **PASS (L-1)** |
| Non-matching method / unknown `/api/*` | `server/http.go:90` | Falls through to `http.NotFoundHandler()` (`404`) | `api` 120 | **PASS** |

---

## 5. WebSocket Message Authorization Matrix
- **Handshake / Upgrade:** `CheckOrigin: sameOrigin`, 5 s handshake timeout, 16 sockets/IP (128 global), initial read limit `1024 B`, post-auth read limit `16384 B`, `DisallowUnknownFields()` rejects `isAdmin`, `host`, `owner`, `userId`, `senderId`, `from`, `token` (`server/live.go:31-118`).
- **`cmd.Role`:** Accepted only for WebRTC `"send"`/`"recv"` signaling; completely ignored by playback, chat, and permission handlers.

| Action | Allowed Actors | Enforcement Location | Desktop Proxy | Result |
| --- | --- | --- | --- | :---: |
| `clock` | Admitted | `server/live.go:123-130,247-255` (240/min) | Forwarded | **PASS** |
| `chat-send` | Admitted + `canChatSend` | `room/chat.go:118-145` (5/3s/user, 60/min/IP, 500 runes) | Forwarded (fields stripped) | **PASS** |
| `chat-all`, `chat-member`, `chat-receive` | Host only | `room/chat.go:150-200` | Dropped | **PASS (L-3)** |
| `voice-all`, `voice-member`, `voice-receive` | Host only | `room/voice.go:108-167` | Dropped | **PASS (L-3)** |
| `voice-state` | Admitted (`active:true` requires `canMicSend`) | `room/voice.go:88-105` (60/min shared bucket) | Forwarded (`active` only) | **PASS (L-3)** |
| `voice-signal` | Admitted + directed send/receive checks | `room/voice.go:171-249` (12 KiB, 60/3s, 600/min) | Forwarded (no `from`) | **PASS** |
| `control-all`, `control-member` | Host only | `room/sync.go:67-88` | Dropped | **PASS** |
| `play`, `pause`, `toggle`, `seek`, `skip` | Admitted + `canControl` + active `movieId` | `room/sync.go:89-156` (120/min) | Forwarded | **PASS** |
| `playback-error` | Admitted (does not require `canControl`) | `room/sync.go:157-159` | Forwarded | **PASS (L-5)** |
| `accept`, `reject`, `policy`, `end`, `stop-movie`, unknown | Rejected via `default:` (`ErrAction`) | `server/live.go:180-198`, `room/sync.go:160-161` | Dropped | **PASS** |

---

## 6. Host Credential Lifecycle Assessment
- **Generation & Entropy:** 32 bytes `crypto/rand` (`256` bits) in Go `1.27.5` (`room/store.go:108`, `desktop/app.go:42`); room codes use 8 symbols × 5 uniform bits (`40` bits, no modulo bias). **PASS**
- **Storage & Exposure:** `vs_owner` and `vs_desktop` are `HttpOnly`, `SameSite=Strict`, `Path=/api`; unreadable by JS (`document.cookie` verified in `verify_client_trust.cjs`). Never placed in URLs, invites, `localStorage`, `sessionStorage`, or operational logs (`logs/logs.go:62-64` accepts only fixed event enums). **PASS**
- **Renewal / End / Room Reuse:** `Admin("end")` and `CloseForShutdown()` clear `s.code`, `s.people`, `s.chat`, `s.events`, `s.movie`, and `setOwner(w, "")` clears the cookie (`server/http.go:268`). New rooms generate fresh 256-bit tokens; ended Room A tokens fail against Room B (`TestHostOnlyHTTPAuthorizationMatrix`). **PASS**
- **Comparison Timing:** Token/secret checks use Go `==` instead of `subtle.ConstantTimeCompare` (**L-6**, practically infeasible over rate-limited HTTP/WS with 256-bit entropy).
- **Host Privilege Leakage:** Guests receive no `code`, `approval`, `waiting`, `overrides`, `receiveBlocked`, `device`, `logPath`, or `cacheStats.location`. **PASS**

---

## 7. Loopback, Origin & LAN Trust-Boundary Assessment
- **Proxy Headers (`X-Forwarded-For`, `X-Real-IP`, `Forwarded`):** Completely ignored; `localRequest` and `isLocalHost` inspect actual TCP `LocalAddrContextKey` and `r.RemoteAddr` (`server/http.go:117-160`). Verified **PASS**.
- **DNS Rebinding & Host Header:** `localRequest` requires `Host` port to match listener port, loopback `Host` to be `localhost` or `127.0.0.1`, and LAN `Host` to equal the exact private/link-local IPv4 interface address. `evil.example:8787` returns `403`. **PASS**
- **Cross-Origin / CSRF:** All `POST` requests and `/api/live`, `/api/probe` WS upgrades enforce single exact `Origin == "http://" + r.Host`. Zero `Access-Control-Allow-Origin` headers emitted. CSP sets `default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'`. **PASS**
- **Desktop SSRF (`desktop/app.go:94-119`):** `address()` allows only `http://`, private/link-local IPv4, no userinfo/query/path, `Proxy: nil`, redirects disabled. (Note: `169.254.169.254` link-local would pass if on a cloud VM, irrelevant for local LAN PCs; noted under `NEEDS REVIEW` only if cloud-hosted.)
- **Cross-Port Localhost GET (`L-1`):** `GET /api/cache`, `GET /api/movie/*`, and `GET /api/desktop/movie/*` do not check `Origin` / `Sec-Fetch-Site`. External websites are blocked by `SameSite=Strict` + no CORS, but another local web app on `localhost:<other_port>` is same-site under RFC 6265bis and triggers authenticated GETs (body remains unreadable without CORS).
- **IPv6 Dual-Stack Hardening (`L-7`):** `desktop/app.go:64-67` `loopback()` lacks `.Unmap()` and port match (currently non-exploitable because `main.go` binds `tcp4` and `server.New` checks port).

---

## 8. Invitation & Approval Security Results
- **Separation:** Invite code grants `POST /api/join` capability only; rejected when used as `vs_owner`, WS `token`, or `media-session` token. **PASS**
- **Pending Isolation:** Pending socket receives strictly `{"status":"pending"}` (no room metadata, members, movie, chat, or notifications). Pending `chat-send`, `voice-state`, `media-session`, and admin commands all fail closed. **PASS**
- **Rejection & Revocation:** `Admin("reject")` sends `{"status":"rejected"}`, closes socket, removes participant, and blocks token reuse (`{"status":"expired"}`). **PASS**
- **Duplicate Display Names:** Joining with Host's exact name (`"Owner"`) yields a separate ID, `Host: false`, and zero host privileges. **PASS**
- **URL & Storage Hygiene:** Invite stripped via `history.replaceState` after join; `Referrer-Policy: no-referrer`; `localStorage` stores only `vibesync.displayName.v1`. **PASS** (`verify_invite_flow.cjs` + `verify_client_trust.cjs`)
- **Missing Feature (Info, not bypass):** No `kick`/`ban` command exists yet for already-admitted guests; rejected users could re-request join with the code (still queued behind approval when ON). **NEEDS REVIEW** before v2.7 public beta.

---

## 9. Media, Cache & File Authorization Results
- **File Picking & FFmpeg:** `SelectMovie` is invoked solely by the native OS file picker (`desktop/main.go:148-159`), never from HTTP/WS. FFmpeg/FFprobe run with `exec.CommandContext` fixed arg slices, absolute verified paths (no `PATH` search), `-protocol_whitelist file`, and `regularFile()` (`IsAbs`, `Lstat`, `IsRegular`, `!isReparsePoint`). **PASS**
- **Path Traversal & Playlist Injection:** `GenPattern`, `AssetPattern`, `desktopCompatPattern`, `desktopSubtitlePattern`, and `movieSubtitle` index check (`0..15`) reject `..`, `.tmp`, `g0`, `16.vtt`, and CRLF/directive `?viewer=` injection (`RewritePlaylistViewer`). **PASS**
- **Cache Endpoints:** `GET /api/cache`, `POST /api/cache/limit` (`{256,512,1024}` allowlist), `POST /api/cache/clear`, and `POST /api/logs` all require `IsOwner(owner(r))` and never expose paths to guests. **PASS**
- **Orphan / Reparse Safety:** `sweepOrphanCaches` uses OS locks and skips symlinks/junctions/reparse points and active lock holders. **PASS**
- **Mid-Segment Revocation (`L-4`):** Direct movie `movieReader.Read` re-checks `mediaAllowed` on every 32 KiB chunk; compat segments check `mediaAllowed` once on open, allowing one in-flight ~2 s segment to complete before the next request returns `403`.

---

## 10. Chat, Voice & Client-Side Trust Findings
- **XSS / HTML / Subtitle Injection:** Zero `dangerouslySetInnerHTML`, `innerHTML`, `outerHTML`, `document.write`, `eval`, `new Function`, `window.open`, or `postMessage` in `frontend/src/`. React text nodes auto-escape display names, chat messages, notifications, and subtitle cues; `subtitles.ts` strips `{...}` ASS blocks and `<...>` tags. Tested end-to-end with harmless payloads (`verify_client_trust.cjs` — `window._x` and `window.__xss` remained `undefined` on both WebView2 host and Chrome guest). **PASS**
- **Chat Receive Restrictions:** `DrainChat()` and `chatAllowedFrom = s.chatID + 1` prevent historical leakage across blocking, reconnect, and re-enablement (`chat_test.go`). **PASS**
- **Voice Signaling & Capture:** WebView2 sets Camera/Geolocation/Notifications/Clipboard `PermissionDeny` and Microphone `PermissionDefault` (`desktop/main.go:116-123`). `RouteVoiceSignal` derives `From` strictly from the authenticated subscription and enforces directed send/receive permissions. **PASS**

---

## 11. Future v2.7 Media Permissions — Security Design (NOT Implemented)
- **Authoritative Model:** Add a single room-level enum on `room.Store` (`MediaMode`: `"disable-both" | "audio-only" | "subtitles-only" | "enable-both"`, default `"subtitles-only"`), exposed in `room.View.MediaPolicy` (read-only for guests).
- **Host-Only Mutation:** New WS action `media-mode` (or `POST /api/admin` `action:"media-mode"`): require `sub.closed == false && p.status == "admitted" && p.Host`, validate exact enum allowlist, drop from `desktop/app.go` guest proxy, record `logs.PermissionChanged`, notify room. Reject any guest/pending/rejected/helper attempt with `ErrDenied`.
- **Viewer-Local Track Selection:** Keep audio language and subtitle choices strictly client-local (or separate viewer-scoped request parameters validated against available stream IDs) — **never** alter `s.playback` (`Position`, `Playing`, `Revision`, `SeekRevision`).
- **Server-Side Enforcement vs Raw File Reality (NOT DRM):**
  - When `subtitles` are disabled (`disable-both` or `audio-only`), `OpenSubtitle` **must** return `403 ErrDenied` server-side (and UI disables subtitle picker/renderer).
  - When `audio` switching is disabled (`disable-both` or `subtitles-only`), compat playlists/segments **must** serve only the host-selected audio track ID.
  - **Honest limitation:** Media Permissions are feature/endpoint access controls, **not DRM**. If a direct multi-track MKV/MP4 raw file is delivered via `GET /api/movie/{id}`, a technically capable recipient can inspect/extract embedded tracks locally. Strict enforcement requires withholding unrestricted raw multi-track file delivery and serving policy-filtered compatibility streams instead.
- **Future Systems A/B Helpers:** Task-scoped, signed/ephemeral segment tokens bound to `{movieId, generation, rendition, expiresAt}` only. Serving segments **never** grants `IsOwner`, `media-mode` changes, admission rights, or chat/voice moderation rights.

---

## 12. Automated Security Tests & Execution Results

| Suite / Test | Location | Result | Notes |
| --- | --- | :---: | --- |
| Existing Go security tests | `server/security_test.go`, `desktop/app_test.go`, `server/{chat,compat,voice,sync}_test.go` | **PASS** | Ran with `-race` and `VIBESYNC_FFMPEG_DIR` |
| `TestHostOnlyHTTPAuthorizationMatrix` | `backend/internal/server/auth_audit_test.go` | **PASS** | 130+ credential×route combos, forged JSON fields, unsupported methods, ended-room reuse |
| `TestLoopbackDNSRebindingAndCrossOriginMatrix` | `backend/internal/server/auth_audit_test.go` | **PASS** | DNS rebinding, spoofed headers, cross-origin/duplicate Origin, zero CORS; documents **L-1** |
| `TestWebSocketRoleEscalationAndPendingIsolation` | `backend/internal/server/auth_audit_test.go` | **PASS** | Pending isolation, duplicate `"Owner"` name, 19 forged WS commands, 20 KB frame, live rejection |
| `TestMediaSessionAndSubtitleAuthorizationNegatives` | `backend/internal/server/auth_audit_test.go` | **PASS** | `media-session`, Bearer owner block, leave invalidation, CRLF `?viewer=` injection |
| `TestPerIPGuestPermSpamDoesNotCrashAndIsIgnored` | `backend/internal/server/auth_audit_test.go` | **PASS** | 125 spoofed `chat-all` frames ignored; documents **L-3** |
| `TestDesktopHostOnlyRoutesRejectMissingOrGuestCredentials` | `backend/desktop/auth_audit_test.go` | **PASS** | Bootstrap POST/bad token, `open`/`open-logs`/`open-cache` matrix; documents **L-2** |
| `TestDesktopProxyDropsAllAdminAndEscalationCommands` | `backend/desktop/auth_audit_test.go` | **PASS** | All 15 admin/escalation/spoof WS commands dropped |
| `TestDesktopMovieProxyCrossPortAndTraversal` | `backend/desktop/auth_audit_test.go` | **PASS** | Traversal, `.tmp`, `g0`, `16.vtt`, missing `vs_desktop` |
| `xss_and_invite_security.test.mjs` | `tests/integration/security/xss_and_invite_security.test.mjs` | **PASS** | 3/3 (subtitle XSS/ASS strip, invite injection, bidi/control name block) |
| `verify_client_trust.cjs` | `tests/e2e/security/verify_client_trust.cjs` | **PASS** | `CLIENT_TRUST_SECURITY_E2E_PASS {"cache":403,"admin":403,"open":403}` |

---

## 13. Confirmed Findings by Severity

**CRITICAL:** None confirmed.
**HIGH:** None confirmed.
**MEDIUM:** None confirmed.

| ID | Severity | Location | Finding | Evidence |
| --- | :---: | --- | --- | --- |
| **L-1** | LOW | `server/http.go:41-47,97-100`, `desktop/app.go:142-145`, `desktop/movie.go:15-20` | Sensitive `GET` endpoints (`GET /api/cache`, `GET /api/movie/*`, `GET /api/desktop/movie/*`) rely on `SameSite=Strict` cookies and lack explicit `Origin` / `Sec-Fetch-Site: same-origin` checks. Another web app running on `localhost:<other_port>` is same-site under RFC 6265bis (cannot read response without CORS, can trigger GETs). | `TestLoopbackDNSRebindingAndCrossOriginMatrix/get-cache-cross-port-no-cors` (`200`, no ACAO header) |
| **L-2** | LOW | `desktop/app.go:188-192` | `POST /api/desktop/open` maps `openMovie` `ErrDenied` to HTTP `400` instead of `403` (inconsistent with `open-logs` / `open-cache` which return `403`). Access is still strictly denied with zero calls. | `TestDesktopHostOnlyRoutesRejectMissingOrGuestCredentials/open_desktop-plus-guest-token` (`400`) |
| **L-3** | LOW | `server/live.go:154-170` | Non-host guests can consume the per-IP `chat-perm` / `voice-perm` rate-limit buckets before `p.Host` is checked, and `voice-state` shares the `voice-perm` bucket. Only affects a malicious guest sharing the host's loopback IP. | `TestPerIPGuestPermSpamDoesNotCrashAndIsIgnored` + code review |
| **L-4** | LOW | `server/movie.go:108-118`, `room/movie.go:150-159` | Compat HLS segments check `mediaAllowed` once on open; a mid-segment revocation/room-end finishes sending the current ~2 s segment before returning `403` on the next request (direct Range re-checks every 32 KiB). | Code review |
| **L-5** | LOW | `room/sync.go:157-159` | Any admitted guest (without `canControl`) can emit `playback-error` events into the host's operational log (bounded by `playback` 120/min and 1 MiB × 4 rotated files). | Code review |
| **L-6** | LOW | `room/store.go:213,316,332,176`, `desktop/app.go:69,79,307` | Token/secret comparisons use `==` rather than `crypto/subtle.ConstantTimeCompare`. Impractical to exploit over rate-limited HTTP/WS given 256-bit entropy. | Code review |
| **L-7** | LOW | `desktop/app.go:64-67`, `room/store.go:154`, `discovery/discovery.go:88` | Minor hardening items: `desktop.loopback()` omits `.Unmap()` and port check (currently mitigated by `tcp4` + `server.New`); `room.Store.people` has no total participant cap (mitigated by 20/min/IP join throttle); `discovery` 10/s limit is interface-global (availability only). | Code review |

---

## 14. Findings Requiring Further Verification (`NEEDS REVIEW` / `NOT TESTED`)
- **Missing room moderation features (`NEEDS REVIEW`):** No `kick`/`ban` for already-admitted guests or room-lock (`FR-009`). Rejected users can re-apply with the code when approval is ON.
- **Future HTTPS cookie flag (`NOT TESTED`):** When optional HTTPS/WSS is implemented, `vs_owner`, `vs_desktop`, and `vs_media_*` must gain `Secure: true`.
- **Same-IP LAN capacity (`NOT TESTED`):** 16 sockets/IP ceiling (`server/limits.go:57`) could affect >16 users behind NAT; verified up to 10 HTTP viewers earlier.
- **Physical POCO X7 post-audit test (`NOT TESTED`):** Not executed on physical device during Phase 1.
- **Multi-hour endurance & v2.7 Media Permissions (`NOT TESTED`):** Out of scope for Phase 1.

---

## 15. Minimal Proposed Fixes (For Review Before Phase 2)
1. **L-1:** Reject `GET /api/cache`, `GET /api/movie/*`, and `GET /api/desktop/movie/*` when `Sec-Fetch-Site` is present and not `same-origin` (or when `Origin` is present and `!= "http://" + r.Host`), while preserving direct `<video>` / desktop WebView2 / curl Bearer requests without `Origin`.
2. **L-2:** In `desktop/app.go:190`, return `403` when `errors.Is(e, room.ErrDenied)` (keep `400` for dialog/movie errors).
3. **L-3:** In `server/live.go:154-170`, check host ownership before calling `limits.allow(ip, "chat-perm"|"voice-perm", ...)` and give `voice-state` its own `"voice-state"` bucket.
4. **L-4 (optional):** Wrap compat `handle.File` in a small `io.ReadSeeker` checking `s.mediaAllowed(token)` per chunk only if instant mid-segment cutoff is desired (negligible need for 2 s segments).
5. **L-6:** Add a tiny `equalSecret(a, b string) bool` helper using `subtle.ConstantTimeCompare` and swap secret comparisons.
6. **L-7:** Add `.Unmap()` + port check in `desktop.loopback()` and consider a soft max-room-size guard (e.g., 64–128) + `kick` command when ready.

---

## 16. Regression Verification Results

| Suite | Result | Details |
| --- | :---: | --- |
| `scripts\test.ps1 -Race -All` (`VIBESYNC_FFMPEG_DIR` set) | **PASS** | `59/59` frontend unit tests (`579.7 ms`), `tsc --noEmit && vite build` (`610 ms`), `go vet ./...`, all 6 Go `-race` packages pass: `desktop` **46.3%**, `compat` **67.3%**, `discovery` **46.1%**, `logs` **68.9%**, `room` **80.6%**, `server` **77.5%** |
| `node --test --experimental-strip-types tests/integration/security/xss_and_invite_security.test.mjs` | **PASS** | `3/3` (`254 ms`) |
| `node tests/e2e/security/verify_client_trust.cjs` | **PASS** | `CLIENT_TRUST_SECURITY_E2E_PASS {"cache":403,"admin":403,"open":403}` |
| `node tests/e2e/verify_invite_flow.cjs` | **PASS** | `INVITE_FLOW_ALL_PASS` (Cases A/B/C/D1/D2 + Room 2) |
| `node scripts/voice-test.cjs` | **PASS** | `EXIT=0` (volume, deafen, selective, revoke, reconnect) |
| `node tests/e2e/stability-test.cjs edges` | **PASS** | `PASS clock, controls, ordering, boundary, subtitles, buffering and reload` |
| Physical POCO X7 / 2–3 h endurance | **NOT TESTED** | Out of scope for Phase 1 |

---

## 17. Exact Files Added or Changed
- **Production code changed:** **NONE**
- **SRS documents changed:** **NONE**
- **Added (untracked, awaiting review):**
  - `backend/internal/server/auth_audit_test.go`
  - `backend/desktop/auth_audit_test.go`
  - `tests/integration/security/xss_and_invite_security.test.mjs`
  - `tests/e2e/security/verify_client_trust.cjs`
  - `tests/reports/security/v2_7_phase1_security_audit.md`

---

## 18. Final Git Status
```text
## codex/mkv-phase-1...origin/codex/mkv-phase-1
?? backend/desktop/auth_audit_test.go
?? backend/internal/server/auth_audit_test.go
?? tests/e2e/security/
?? tests/integration/security/
?? tests/reports/security/
```
`HEAD = dee93a87333b51fc2ba0af9bb96e2423c15ad3a0`, `sync-stable-v1-poco-x7 = fbe9f6a8778486e60d5b2f9d9cddfad0b6dc4053`, `STRAY_PROCS=0`.
No commits, pushes, tag moves, or production modifications performed.
