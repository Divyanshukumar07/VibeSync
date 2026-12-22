# VibeSync · Milestone 1

A single Windows process hosts one temporary room and serves the React UI to browsers over a local network. This milestone covers room entry, admission and presence. It has no player, media transport, chat, calls, screen sharing, helper nodes or internet mode.

## Launch on Windows

Open PowerShell in the project root. If `bin\vibesync.exe` and `frontend\dist` already exist, launch directly.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\run.ps1
```

1. Open [localhost](http://localhost:8787) in the host browser. Choose **Create room**, enter a display name, and choose whether to require approval.
2. Select the address of the Wi-Fi or hotspot shared with guests. Copy the guest link. A guest can also open the printed guest address and enter the eight-character code manually. The code alone cannot locate the server.
3. Guests enter temporary names. Review requests with **Accept** or **Reject**. Turning off approval admits future requests immediately. Existing requests still need a decision.
4. Reopen the same localhost address in the same browser profile to resume hosting while the session cookie is available. **End room** invalidates everyone’s credentials. Ctrl+C stops the foreground server and discards all room state.

Use `-Port 9000` after the script path if the default port is busy. Use the corresponding localhost URL. If Windows blocks the connection, check the private network firewall rule for the executable, the selected address, and whether the router or hotspot permits communication between clients. Restart after changing networks to refresh the address list.

The script invocation above sets execution policy only for that PowerShell process. With local scripts already enabled, use `.\scripts\run.ps1` directly.

## Build and test

Use Go 1.24+ and Node.js 24 with npm. The scripts prefer a local `.tools\go\bin\go.exe` and otherwise use Go on PATH. From a fresh source checkout, run these commands from the root.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1 -Install
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\run.ps1
```

The initial build needs access to Go modules and npm packages unless already cached. The build script runs TypeScript checks, Vite and the Go compiler. Omit `-Install` on subsequent builds to reuse installed npm dependencies. Stop the server before replacing its executable.

For a prepared offline Windows PC, keep `bin\vibesync.exe`, `frontend\dist\` and `scripts\run.ps1` together in the same relative structure. Runtime needs no npm, Go, CDN, development server or external service. To run the binary directly from the root, use `.\bin\vibesync.exe -port 8787 -web .\frontend\dist`.

The test script runs Go vet and tests with coverage. The optional race run requires a compatible 64-bit MinGW C compiler. Set `CC` if needed. The script also recognizes the portable LLVM-MinGW build under `.tools` used for local verification.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1 -Race
```

## Structure and boundaries

| Path | Responsibility |
| --- | --- |
| `backend/cmd/vibesync` | CLI, IPv4 listener and static files |
| `backend/internal/room` | In-memory store, identity, admission, lifecycle and authorization tests |
| `backend/internal/server` | HTTP routes, origin checks, WebSocket updates and protocol tests |
| `frontend/src` | React screens, typed API client, reconnect logic and styles |
| `frontend/public` | Local SVG artwork |
| `scripts` | PowerShell build, test and foreground launch scripts |
| `DOCUMENTATION` | Original specifications |

The room package has no transport dependencies. A mutex serializes transitions. Subscribers get current, role-specific snapshots. Slow connections can skip redundant intermediate states. A future media or signaling service can use the same room authority independently of the HTTP adapter.

## Session and network model

- The server accepts localhost and direct private or link-local IPv4 requests. It validates the actual TCP endpoints, Host and browser Origin. It ignores forwarding headers. It listens on all IPv4 adapters. Use a trusted private LAN and avoid forwarding its port.
- Only a loopback browser can create a room. The first successful creator receives a random 256-bit host credential in an HttpOnly, SameSite=Strict session cookie. Host administration requires both loopback access and that credential. Use the same host name consistently. Losing the cookie requires restarting the service to regain control.
- The eight-character join code uses 40 random bits. Sharing it grants the ability to request entry or join directly under the current policy. Only the code appears in the invitation fragment. A rejection revokes that credential. A guest who still has the code can submit a new request.
- Each guest has a separate random ID and 256-bit token held in tab memory. A WebSocket authenticates in its first frame. Only the owner sees the queue. Pending and rejected guests receive a status without any roster data. Rejected credentials cannot reconnect.
- Guest connections retry automatically. After the last socket closes, the server allows 60 seconds for recovery. Ping/pong detects silent loss, which can delay the start of this interval. Reloading or closing a guest tab discards its credential. Rejoining creates a new identity, and the previous entry expires. Duplicate names are valid.
- HTTP and WebSocket traffic is unencrypted. Anyone able to observe LAN traffic may read guest data or tokens. Host actions stay on loopback. There is no anti-flood protection or persistent ban list. This build is for trusted LAN testing.
- The server writes no room history or accounts. Browser history can retain invite fragments, and browser session restore may retain cookies. Restarting the server invalidates all previous sessions.

## Manual check on two devices

Connect a Windows host and guest phone or laptop to the same Wi-Fi with upstream internet disconnected. Create a room with approval on. Verify that a pending guest sees no roster. Reject, reapply, accept and check both member lists. Repeat with approval off, disconnect briefly and reconnect. End the room and confirm the old link no longer admits anyone. Verify that the host browser recovers after reopening the localhost tab while the server is running.
