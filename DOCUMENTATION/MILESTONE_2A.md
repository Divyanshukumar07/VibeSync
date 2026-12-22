# VibeSync Milestone 2A

VibeSync now has one Windows desktop executable for hosting and joining, using the existing Go room service and React interface. SRS v2.2 and the Milestone 1.5 report were reviewed. All original PDFs and milestone reports are preserved. Movie playback and resource sharing remain future milestones.

## Build and launch

Build prerequisites are Windows, Go 1.26 or newer, and Node.js 24 with npm. Wails v3.1.0 is pinned in backend/go.mod. This workspace has Go 1.27.5 under .tools and the installed WebView2 Evergreen runtime.

From the project root, run these commands.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\run-desktop.ps1
```

Alternatively, double-click bin\VibeSync.exe. That single executable embeds the production React assets. A prepared Windows PC needs Microsoft WebView2 Runtime, with no Go, Node, Vite, external browser or separate helper installation. Initial dependency downloads and runtime installation need to be completed before offline use.

The app prefers TCP 8787. If occupied, it binds a free port and uses the actual port in invitations. Each app instance owns one server, one room store and one WebView2 window. Separate instances have isolated temporary WebView profiles and different ports. Closing the app window ends its process and room. There is no tray service or autostart. Refresh/F5 preserves an active session within the app. Minimize instead of closing if a room should keep running.

The console server remains available through the original script.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\run.ps1
```

That script now runs bin\vibesync-server.exe. The previous executable name is used by the requested desktop app. A console host still uses http://localhost:8787 and serves the same browser UI. Build before testing from a fresh checkout because backend/desktop/web is a generated embedding directory.

## Host, join and navigate

1. Open VibeSync.exe, select Host room, enter a temporary name and create the room.
2. A Windows guest opens the same app, selects Join room, and enters the code and a name.
3. The app searches the LAN for 2.5 seconds. If it cannot locate the room, it shows a diagnostic message and a manual Host LAN address field. Enter the host's displayed address and actual port, such as 192.168.1.5:8787.
4. Browser guests on other devices use the copied invitation. Existing waiting-room approval, rejection, live membership and reconnect semantics apply to every client.
5. Use the standard Windows maximize control, the Fullscreen button, or F11. Escape exits native fullscreen. The entire room UI stays available, including host approval and settings. There is no movie placeholder.
6. End room invalidates all guest and owner credentials. Leave room returns the desktop guest to the same home screen, where they can host or join again.

The diagnostic link stays inside the desktop app. It checks the app's local HTTP/WebSocket service. For physical guest routing, open the invitation's host address with /diagnostics.html on the actual second device.

## Short file map

| File or folder | Responsibility |
| --- | --- |
| backend/desktop/main.go | Wails window, embedded assets, local listener, WebView profile and app lifecycle |
| backend/desktop/app.go | Desktop bootstrap, restricted guest HTTP/WebSocket adapter and fullscreen action |
| backend/desktop/app_test.go | Bootstrap, manual address, proxy authorization and reconnect regressions |
| backend/internal/discovery/discovery.go | LAN multicast query/responder and reply validation |
| backend/internal/discovery/discovery_test.go | Protocol checks and opt-in local multicast test |
| backend/internal/room/store.go | Existing authoritative RAM room state, with a discovery code-match method |
| backend/internal/server/http.go | Existing HTTP authorization and routes, plus optional desktop route registration |
| backend/internal/server/live.go | Existing room WebSocket authorization and filtered snapshots, unchanged |
| backend/cmd/vibesync/main.go | Preserved console server, now also answering discovery queries |
| frontend/src/main.tsx | Shared home/room UI, manual address fallback and fullscreen button |
| frontend/src/client.ts | Existing API/reconnect client with desktop guest routing |
| scripts/build.ps1 | Builds shared UI, console server and embedded desktop executable |
| scripts/run-desktop.ps1 | Starts the desktop app |
| scripts/run.ps1 | Preserved console hosting workflow |
| scripts/desktop-test.cjs | Real WebView2 app tests and browser interoperability |
| scripts/browser-test.cjs | Preserved browser regression suite |
| scripts/measure.ps1 | Read-only ten-second process-tree CPU/RAM sampling |
| scripts/diagnose-lan.ps1 | Read-only LAN audit, with -ConsoleServer for the console binary |

Generated files live in frontend/dist, backend/desktop/web and bin. The build script removes only the verified generated embedding directory before copying current assets. There is one React source tree and one room authorization implementation.

## Discovery and app trust

Discovery uses IPv4 multicast group 239.255.87.87 on UDP 48787, with TTL 1. Queries go through each usable private IPv4 interface, at most three times during a 2.5-second search. Replies are unicast. A host responds only to its exact active room code. No usernames, member lists, guest tokens or owner tokens appear in discovery messages.

Messages carry a protocol version and random request nonce. Responses are size-bounded, correlated to that nonce, and limited to ten incoming packets per second per listening interface. The endpoint address comes from the actual UDP source. An ephemeral instance identifier deduplicates a host's multiple network adapters. Multiple distinct hosts answering for the same code produce an ambiguity error and require a manual address.

Multicast loopback is explicitly enabled because Go's convenience listener disables it by default. This allows two instances on one Windows PC to discover each other. Subnets, hotspots, VPN adapters, client isolation and firewall policies can still prevent multicast. Code-only joining cannot work when discovery is blocked and no address is supplied.

Discovery is an unauthenticated locator, not proof of host identity. A hostile LAN peer can impersonate a responder. The existing HTTP/WS transport is also unencrypted, so this build remains suitable for trusted LAN use. All admission decisions still require the real room service. No cloud directory, DNS service, public STUN/TURN server, router changes or firewall changes are introduced.

The WebView loads the application's local React assets. A one-use random bootstrap path on loopback exchanges for a separate HttpOnly, SameSite=Strict desktop cookie. This cookie gates native fullscreen and outbound guest operations. It is distinct from owner and guest identities and never appears in invitations. Existing owner authorization still requires its own cookie plus a loopback request.

Desktop guests connect through a fixed set of adapter operations. The adapter forwards only join, leave and guest WebSocket traffic. It never forwards browser cookies or administrative routes. Manual destinations must be numeric private/link-local IPv4 addresses with valid ports. Redirects, public addresses, credentials in URLs and arbitrary paths are rejected. System HTTP proxies are disabled for this LAN traffic. At most 16 desktop guest sockets are open concurrently.

The guest token remains in sessionStorage and in the app's RAM adapter state. Refresh restores the same guest identity. The upstream room retains its existing 60-second recovery rule. The adapter pins the chosen endpoint for the session and does not rediscover or restart tasks on reconnect. No remote HTML or JavaScript is loaded into the native UI, and no application Go service bindings are exposed to remote room content.

Temporary WebView profiles isolate multiple instances and are removed on normal shutdown where Windows releases its files. WebView2 still uses browser cache/profile files during execution. A forced kill or OS crash can leave temporary profile files. Such files cannot recover a room after the RAM service ends. Room state is not written to a database.

## WebView2 and future permissions

Wails v3 supports Microsoft WebView2 on Windows. The compatibility check found WebView2 Runtime 159.0.4402.78. Supported deployment targets for this prototype are Windows 10/11 x64 with a preinstalled runtime. Signed packaging, ARM64 builds, older Windows versions and clean-machine installation have not been validated.

For an offline PC, install the appropriate WebView2 Evergreen Standalone Installer beforehand, or evaluate Microsoft's fixed-version runtime distribution in a later packaging step. VibeSync does not package the runtime or implement an updater. See [Microsoft WebView2 distribution](https://learn.microsoft.com/en-us/microsoft-edge/webview2/concepts/distribution) and [Wails installation requirements](https://v3.wails.io/getting-started/installation/).

Wails v3 exposes per-window permission policies for camera and microphone. This milestone explicitly denies camera, microphone, geolocation, notifications and clipboard read. It avoids Wails' permissive fallback when no permission policy is provided. Future calls need an explicit user action, room authorization and a reviewed native permission policy. Browser viewers still require the offline HTTPS/certificate work documented in Milestone 1.5. See [Wails permission options](https://wails.io/features/windows/permissions/).

Future helper services can live in this same Go process and receive typed requests through the existing room channel. A helper request must first show its task and resource implications, then require fresh local consent and host authorization before any service starts. Helpers must stop on revocation or connection loss and remain disabled after reconnect. No helper runner, permission grant or automatic background workload is implemented now.

## Windows Firewall and real-device verification

No firewall rules were changed. Previous reports identified broad Public-profile allow rules for the old VibeSync.exe path. The desktop now uses that filename, so review those existing rules. Prefer explicit Private-profile TCP access for the selected application port and UDP 48787 for discovery, scoped to the local network. Auto-selected TCP ports need matching rules or a suitable program rule. Do not disable Windows Firewall or forward ports from the internet.

With the host app running, inspect connectivity from its project root. Replace 8787 with the port shown in the invitation if different.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\diagnose-lan.ps1 -Port 8787
```

On the second Windows PC, probe the host's actual Wi-Fi address and port, for example:

```powershell
Test-NetConnection -ComputerName 192.168.1.5 -Port 8787
```

This TCP probe does not test UDP discovery or room authorization. Then open http://192.168.1.5:8787/diagnostics.html on that second device, substituting the same actual address and port, to check HTTP and WebSocket access.

To verify on physical devices, use two Windows PCs and a phone on the same trusted LAN.

1. Build and copy bin\VibeSync.exe to the second Windows PC after installing WebView2 there.
2. Start the host on the first PC. Record its displayed Wi-Fi IPv4 address, actual TCP port and room code.
3. Join by code in the second app. If discovery fails, enter the recorded address and port. Test HTTP connectivity using the guest invitation's /diagnostics.html page.
4. Join from the phone browser using the invite. Test pending refresh, accept, reject, duplicate names, direct admission and admitted refresh across clients.
5. Briefly disconnect the desktop guest from Wi-Fi and confirm identity recovery. Disconnect for at least 110 seconds to include heartbeat detection plus grace, then confirm expiry.
6. Enter fullscreen on the host and approve another join without leaving fullscreen. End the room and verify every client loses access.
7. Close each desktop window and verify its VibeSync process exits. Restart the host to confirm the old code and credentials are invalid.
8. Repeat while upstream internet is disconnected but LAN routing remains enabled. Record Windows/browser versions, addresses, firewall rules and each result.

Same-PC tests do not establish that a real second device can pass the firewall or hotspot isolation. Physical-device and fully offline tests remain outstanding.

## Reproduce tests

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1 -TestDesktop
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1 -Race
$env:VIBESYNC_LAN_TEST = '1'
.\.tools\go\bin\go.exe -C backend test -run TestLocalMulticast -v ./internal/discovery
Remove-Item Env:\VIBESYNC_LAN_TEST
```

The native harness uses Playwright to attach to two real WebView2 windows. Set PLAYWRIGHT_MODULE to an installed Playwright module and VIBESYNC_BROWSER to an installed Chromium executable for the external browser guest, then run node scripts/desktop-test.cjs. Set VIBESYNC_MEASURE=1 to collect CPU/RAM figures. Set VIBESYNC_REQUIRE_DISCOVERY=1 to require multicast discovery to pass instead of continuing with the manual fallback. The production executable refuses the debug-port option. VibeSync-test.exe is a verification artifact and must not be distributed.

The original browser harness runs with node scripts/browser-test.cjs using the same Playwright environment variables. It includes the real 61.5-second expiry check.

## Recorded verification results

Verified on this Windows x64 workstation on 22 December 2026, using Go 1.27.5, Node.js 24 and WebView2 159.0.4402.78.

| Check | Actual result |
| --- | --- |
| scripts/build.ps1 -TestDesktop | Passed: TypeScript no-emit check, Vite production build, console executable, release desktop executable and native test executable |
| scripts/test.ps1 | Passed: go vet and 21 top-level Go tests; the optional multicast test is skipped in the default suite |
| scripts/test.ps1 -Race | Passed: Go tests with race detection and vet, no race reports |
| go mod verify | Passed: all downloaded modules verified |
| Opt-in TestLocalMulticast | Passed using real local multicast sockets; nine matching queries received. Same workstation, not a physical second-device test |
| scripts/browser-test.cjs | Passed: pending/admitted refresh, duplicate-name isolation, reconnect/expiry, room-end invalidation and credential cleanup; no external app HTTP/WebSocket requests observed |
| scripts/desktop-test.cjs, discovery required | Passed using two actual Wails/WebView2 windows and an external Chromium guest; details below |
| Release executable smoke test | Passed: refuses debug-port, launches native window, serves embedded UI with one TCP listener, exits on native window closure |

Coverage from the default Go run: room 95.5%, server 75.6%, desktop adapter 54.5%, discovery 46.1%. The console entry point has no unit coverage. Coverage percentages do not establish complete security coverage.

The final native run verified occupied-port fallback between two instances, maximize, native fullscreen with working approval controls, code-only multicast joining, missing-code manual fallback, manual LAN joining, waiting-room isolation, approval, rejection, direct admission, leave/rejoin, pending and admitted refresh, host refresh, guest WebSocket reconnection with the same identity, browser-to-native-host interoperability, room termination and native window/server shutdown. The test used the production build tag with a test-only loopback debugging port. The separate release smoke test used the shipping executable with debugging disabled. A screenshot of the final native host view was visually reviewed.

### Actual idle resource sample

One desktop host, one desktop guest and one external browser guest were connected. Measurements cover a 10.11-second idle interval on an AMD Ryzen 5 5500U, 12 logical processors and 15.3 GiB RAM. CPU percentages are normalized across all 12 logical processors. The external browser guest is excluded from the desktop process totals.

| Scope | Processes | Working set MiB | Private committed MiB | Average CPU |
| --- | ---: | ---: | ---: | ---: |
| Host app plus WebView2 children | 7 | 519.4 | 368.3 | 0.013% |
| Guest app plus WebView2 children | 7 | 422.0 | 275.4 | 0.013% |
| Host Go/Wails process alone | 1 | 35.6 | 54.3 | 0.000% |
| Guest Go/Wails process alone | 1 | 36.1 | 54.5 | 0.000% |

These are observed idle samples from the test build, not performance guarantees or media benchmarks. WebView2 dominates the footprint; summed working sets can count shared pages more than once. Private committed memory is a different measure from resident RAM. Zero rounded CPU means no measurable increment during this short sample. No streaming, camera, helper workload, load test or release-build performance benchmark was performed.

### Files added and changed

Added: backend/desktop/main.go, backend/desktop/app.go, backend/desktop/app_test.go, backend/internal/discovery/discovery.go, backend/internal/discovery/discovery_test.go, scripts/run-desktop.ps1, scripts/desktop-test.cjs, scripts/measure.ps1 and this report.

Modified: .gitignore, backend/go.mod, backend/go.sum, backend/cmd/vibesync/main.go, backend/internal/room/store.go, backend/internal/server/http.go, frontend/src/client.ts, frontend/src/main.tsx, frontend/src/style.css, frontend/public/diagnostics.js, scripts/build.ps1, scripts/run.ps1, scripts/browser-test.cjs and scripts/diagnose-lan.ps1.

Generated artifacts: bin/VibeSync.exe (19,309,568 bytes), bin/vibesync-server.exe, bin/VibeSync-test.exe and embedded/generated frontend assets. The native verification log and reviewed screenshot are local artifacts at .tools/native-results.txt and .tools/desktop-host.png. All verification app processes were closed. Existing README, SRS PDFs and MILESTONE_1_5.md were not modified.

### Outstanding verification and limitations

- Physical Windows-to-Windows and phone joins, fully disconnected internet, other subnets/hotspots, Wi-Fi loss on real devices, and Mac/Linux/iOS browser behavior were not tested here. Follow the real-device steps above.
- Discovery and manual destinations currently support private/link-local IPv4 only. Discovery does not authenticate the host. HTTP/WS LAN traffic remains unencrypted; HTTPS/certificate provisioning is deferred.
- Existing broad Public-profile firewall rules need an owner review. No firewall configuration was changed by this work.
- WebView2 is a prerequisite; this executable does not include an installer, runtime bundle, code signature or update mechanism. Clean-machine and missing-runtime experiences remain unverified. WebView2/Windows background update traffic was not captured; application assets are local.
- Multiple adapters can produce multiple invitations; the host must select the interface reachable by guests. Moving to a different network while a room is active requires restarting the app to refresh advertised addresses.
- Session recovery covers refresh and temporary disconnection while the app remains alive. Closing or crashing the host terminates its RAM-only room; restarting does not recover it.

## Milestone 2B

Add local movie selection, bounded authorized HTTP range delivery, compatible-format handling and a real shared React player. Then add authoritative play/pause/seek state and timing correction. Extend admission and termination tests to the media route before exposing any file bytes. Keep calls, relaying and online mode deferred until separately authorized.
