# VibeSync Milestone 1.5

This addendum supersedes the Milestone 1 README statements about guest refresh and absent rate limits. The original specifications and README are preserved. The room model, React layout, Windows Go process and RAM-only server state remain in place.

## Recovery and browser storage

Each join creates an independent ID and a cryptographically random 256-bit reconnect credential using Go crypto/rand. Guest refresh reads only that credential from sessionStorage and authenticates a new WebSocket. The server returns the existing ID and admission status. Neither display name nor room code can recover a participant. Pending users remain pending, accepted users retain admission, and names may repeat.

The server allows 60 seconds after the last socket disconnects, including before the initial connection. A heartbeat can take up to approximately 45 seconds to detect silent network loss, so an abrupt radio failure can take longer than 60 seconds to expire. Refresh briefly overlaps or replaces a socket without creating a join request. The deadline is checked during authentication even if timer execution is delayed. Leaving, rejection, room termination and process restart invalidate credentials. The UI clears its stored token after those terminal responses or voluntary exit. A disconnected browser may retain an invalid token until its next successful contact.

Only an opaque credential is stored under vibesync.guest.v1. It never appears in an invite, query string or room snapshot. Origin includes scheme, host and port, so switching addresses does not recover the same tab session. No permission or helper assignment is saved in the browser. There is no helper implementation. Future recovery must restore only ordinary participant state, with helper duties remaining disabled until a fresh consent and host authorization flow.

| Option | Evaluation |
| --- | --- |
| JavaScript memory | Lost on reload and unsuitable for the requested recovery |
| sessionStorage, selected | Survives refresh and is scoped to a tab and origin. Accessible to same-origin scripts, so it cannot protect against XSS. Some browsers restore it after tab or browser restoration |
| localStorage or IndexedDB | Longer persistence and origin-wide sharing are unnecessary for a temporary room |
| HttpOnly session cookie | Hides the secret from JavaScript, but is shared among tabs and automatically attached to requests. Guest adoption would require changing the identity and CSRF design. Reconsider with HTTPS |

Browser duplication or an opener can copy sessionStorage. Such a copy carries the existing credential and therefore represents the same session. A fresh tab opened independently has separate storage and a same-name join gets a new identity. Diagnostic links use noopener. Blocking site storage produces an explicit error before joining. Session-scoped browser storage is not a guarantee of disk-free browser storage or secure erasure. Room state remains exclusively in server RAM. See [MDN sessionStorage](https://developer.mozilla.org/en-US/docs/Web/API/Window/sessionStorage).

## Security audit and changes

- Both HTTP mutations and WebSocket upgrades validate the exact browser Origin. Host and TCP destination must match a loopback or eligible local IPv4 interface. Forwarded addresses are ignored. Origins with missing, null or unrelated values are rejected for WebSockets. Native clients can forge Origin, so it is combined with credential and network checks.
- Host creation is limited to localhost. Host authority requires the separate HttpOnly, SameSite=Strict cookie and a loopback connection. Even a valid host cookie presented over LAN cannot administer the room. The host credential is never included in JSON. The first creator on this Windows machine owns the room. Local processes and other users of the same browser profile are outside the isolation boundary. Cookies are not scoped to ports.
- Unauthenticated, rejected and expired credentials receive no room data. Pending sockets receive only status. Admitted guests receive the roster, and only the host receives waiting requests and the invitation code. Terminal decisions close their affected sockets. There are no protected media routes yet.
- API requests are capped per actual peer IP in one-minute windows. Room creation and join requests share 20 requests per minute. Other API routes share 120 per minute. Rejections return HTTP 429 with Retry-After. Join throttling does not consume the recovery quota. Fixed windows allow bursts near their boundary.
- At most 16 open WebSockets per IP and 128 overall are allowed, including unfinished handshakes and diagnostic probes. Slots are released on failure or closure. The rate table holds at most 1,024 entries and expires stale entries on demand. These are resource safeguards, not tested participant capacity. Clients behind one NAT share limits. Coordinated flooding can still deny service.
- Existing 2 KB HTTP bodies, 1 KB WebSocket reads, five-second authentication/write deadlines, heartbeat and no-store response headers remain. WebSocket application commands after authentication are unsupported and close the connection. The browser uses locally bundled scripts and SVGs with a self-only content policy.

HTTP and ws traffic is still unencrypted. A person with LAN traffic access can observe or alter guest traffic. SessionStorage does not address transport interception. This remains a trusted-LAN prototype. [OWASP WebSocket guidance](https://cheatsheetseries.owasp.org/cheatsheets/WebSocket_Security_Cheat_Sheet.html) supports exact origin checks, credential checks, size limits and connection limits.

Future media routes must check live admission on every access and stop delivery on revocation or room termination. Do not authorize media using a join code, display name, stale browser state or helper identity. Keep media authorization behind the room service rather than adding a public static file route.

## LAN audit and diagnostics

The server listens on tcp4 at 0.0.0.0 and the selected port. It does not configure routing, NAT, port forwarding, DNS, firewall exceptions or external signaling. Requests to public interface addresses or from public source addresses fail application checks. A private VPN adapter may still be eligible, so choose the correct Wi-Fi or hotspot address and use firewall scoping as well.

Invitations use an active private IPv4 interface and the actual port. Wi-Fi and WLAN names are preferred. Virtual adapters remain selectable. The list is captured at process startup, so restart after an address change. IPv6-only LANs and arbitrary DNS aliases are unsupported. Link-local requests are accepted, but automatic invitations list RFC1918 private addresses only.

The new /diagnostics.html checks the current origin only. The health response contains only service and status. Its WebSocket probe sends one static response, carries no token, never subscribes to room events, and closes. It requests no camera or microphone permission and performs no network scanning. A diagnostic on the host is not evidence of cross-device access.

Read-only host diagnostics are available from the project root.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\diagnose-lan.ps1
```

The script reads adapter, listener and firewall information and probes localhost. Policy or privileges can prevent inspection, which it reports. It does not alter settings. Failed connectivity can result from a stopped process, wrong port or adapter, Windows Firewall, hotspot/client isolation, VPN routes or a network change.

The current host audit found Wi-Fi 2 classified as Public. All firewall profiles are enabled with effective default inbound Block. Two existing executable-specific rules allow TCP and UDP on Public with any port and source. These rules were not created or modified during Milestone 1.5. Their broad scope should be reviewed before use on untrusted networks. The application uses TCP only.

## Exact two-device verification

1. On the Windows host, open PowerShell in the VibeSync root and build, then run the app.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\run.ps1
```

2. Connect the host and a second laptop or phone to the same trusted Wi-Fi or hotspot. Open http://localhost:8787 on the host, create a room with approval enabled and select the Wi-Fi address. In another PowerShell window run diagnose-lan.ps1. Use -Port on both scripts if using a custom port.

3. Review the Windows network profile and firewall. Only mark a network Private when you trust it. For this machine, the following optional commands are for an elevated PowerShell window in the project root. They change Windows settings, so they were not executed as part of this milestone. Substitute the correct interface alias and port if different.

```powershell
$VibeSyncExe = (Resolve-Path .\bin\vibesync.exe).Path
Set-NetConnectionProfile -InterfaceAlias 'Wi-Fi 2' -NetworkCategory Private
New-NetFirewallRule -Name 'VibeSync-LAN-TCP' -DisplayName 'VibeSync LAN TCP' -Direction Inbound -Action Allow -Enabled True -Profile Private -Protocol TCP -LocalPort 8787 -Program $VibeSyncExe -RemoteAddress LocalSubnet
```

Create that named rule only once. To remove it later use Remove-NetFirewallRule -Name 'VibeSync-LAN-TCP'. Review and disable the old broad Public VibeSync allow rules in Windows Defender Firewall with Advanced Security if they are no longer intended. Explicit block rules or organization policy can override an allow rule. Do not disable Windows Firewall or forward the router port. See [Microsoft firewall rule options](https://learn.microsoft.com/en-us/powershell/module/netsecurity/new-netfirewallrule).

4. On the second device, open the guest link. It must use the host's private IPv4 address, not localhost. Open that same address followed by /diagnostics.html, for example http://192.168.0.181:8787/diagnostics.html if that is the address displayed by this run. Both HTTP API and WebSocket should report reachable. Secure browser context is expected to be unavailable on an HTTP LAN address.
5. Join as Alex. While waiting, refresh and confirm no roster appears. Accept on the host, then refresh the guest again. Confirm the host still shows one Alex guest and that the guest keeps the same short participant ID. A fresh independently opened tab joining as Alex must create another ID and require approval. Reject it and verify refresh cannot restore that rejected request.
6. Disable approval. A fresh join should be admitted immediately. Refresh and verify identity stays unchanged. Briefly disable the guest's Wi-Fi for about 10 seconds, reconnect to the same network and verify recovery without a new request.
7. For expiry, keep a guest disconnected for at least 110 seconds to include heartbeat detection plus the 60-second grace period. Reconnect and expect Session unavailable, with the old member removed. Join again to get a fresh identity.
8. End the room. Every connected guest should see Room closed. Refreshing cannot restore membership. Stop the server with Ctrl+C and restart it to verify that the previous room and credentials are unavailable.
9. Repeat steps 4–8 with the router's upstream internet or hotspot cellular data turned off while local Wi-Fi stays available. Devices must remain connected to that LAN. Record device, OS, browser, addresses, network type, firewall profile and each outcome. Keep normal public web use separate when repeating with upstream internet enabled.

Physical second-device access, internet-off operation, hotspot isolation behavior and non-Chromium browsers remain unverified until these steps are performed on those devices.

## Offline secure context recommendation

Camera and microphone APIs require a secure context and user permission. Localhost can qualify on the host PC, while http://192.168.x.x on a guest does not. Inspect window.isSecureContext and navigator.mediaDevices before any future call feature. See [MDN getUserMedia](https://developer.mozilla.org/en-US/docs/Web/API/MediaDevices/getUserMedia) and [secure contexts](https://developer.mozilla.org/en-US/docs/Web/Security/Defenses/Secure_Contexts).

A practical offline development path is HTTPS/WSS using a dedicated local CA, with a certificate containing the selected host IP in its subject alternative names. Generate and trust it before offline use, and manually install the public root certificate on each participating device after verifying its fingerprint through a separate trusted channel. A DHCP reservation reduces address changes. Reissue the leaf certificate when its address changes. Do not rely on clicking through an untrusted certificate warning or disabling browser security flags.

For a controlled prototype, mkcert can generate local development certificates. Never distribute its rootCA-key.pem. Share only the public root certificate. Root trust grants substantial authority and needs explicit installation, restricted key access, a removal procedure and a defined lifetime. Certificate/key persistence would be separate installation material, not room state, and needs a future design decision. See [mkcert documentation](https://github.com/FiloSottile/mkcert).

On iOS/iPadOS, a manually installed root profile also needs SSL trust enabled under Settings > General > About > Certificate Trust Settings. Android and desktop browser trust stores and management policies need device-specific verification. Test the actual browser and a permission prompt after trusted HTTPS works. See [Apple certificate trust instructions](https://support.apple.com/en-us/102390).

Before implementing this strategy, add an explicit TLS listener configuration, scheme-aware exact origins, WSS URLs, Secure cookies and a host onboarding flow. Do not put a LAN reverse proxy in front of the current loopback-only admin logic without revisiting the authority boundary. Use an offline certificate chain and local resource paths. Future WebRTC signaling can stay on this server, with no default public STUN/TURN services. Certificate installation, secure-context compatibility and LAN ICE behavior have not been tested here.

## Reproducing automated checks

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1 -Race
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1
```

The build includes TypeScript noEmit checks and Vite, then the Go executable. The test script includes vet. Race testing uses the existing project-local 64-bit compiler when available.

The optional scripts/browser-test.cjs uses Playwright without adding an application dependency. Set PLAYWRIGHT_MODULE to the path of an installed playwright module and VIBESYNC_BROWSER to an installed Chromium executable, then run node scripts/browser-test.cjs. It starts and stops its own server on port 18787, uses separate browser sessions and a fresh same-profile tab, and blocks unexpected external application requests. It requires a generated LAN invitation. It does not prove a physical second-device or internet-off setup.

## Verification recorded for this milestone

| Check | Observed result |
| --- | --- |
| Go tests | All 15 top-level tests passed, including the expiry subcases |
| Race detector | All packages passed with the existing portable 64-bit compiler |
| Go vet | Passed through test.ps1 |
| Coverage | Room package 97.7%, server package 75.9%, CLI package 0% |
| TypeScript and Vite | Passed through build.ps1 |
| Windows executable | Rebuilt successfully |
| Browser suite | Passed in headless Chromium using localhost and this PC's 192.168.0.181 LAN address |
| Refresh | Pending and admitted guests retain their credential and identity, with no approval bypass |
| Identity | Same-name join from a fresh tab in the same browser profile gets another identity |
| Reconnect and expiry | Forced socket loss with simulated offline networking recovers identity. A separate real-time 61.5-second wait after confirmed disconnect rejects the old credential and removes the member |
| Admission and termination | Accept, reject, direct entry, leave, host refresh and room-end invalidation passed |
| Storage failure | Explicit guidance appears when the browser denies sessionStorage |
| LAN diagnostic | HTTP and WebSocket probes passed on the host's LAN address, including a mobile-sized viewport. HTTP LAN secure context correctly reports unavailable |
| External dependencies | Source inspection and browser request checks found no mandatory remote application assets, APIs or WebSockets |
| PowerShell diagnostic | Verified against the running server and read-only adapter/firewall inspection |
| Not performed | Physical second-device testing, internet-disconnected router/hotspot tests, packet capture, Safari/Firefox/Android device coverage, TLS trust installation, camera/microphone permission or performance/load tests |

Changed existing source files are frontend/src/client.ts, frontend/src/main.tsx, backend/internal/room/store.go, backend/internal/room/store_test.go, backend/internal/server/http.go and backend/internal/server/live.go. Added files are backend/internal/server/limits.go, limits_test.go and security_test.go, frontend/public/diagnostics.html, diagnostics.css and diagnostics.js, scripts/diagnose-lan.ps1, scripts/browser-test.cjs and this addendum. Build outputs under bin and frontend/dist were regenerated. No application dependencies were added.
