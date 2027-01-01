# VibeSync Secure HTTPS/WSS Real-Device Verification Checklist (Windows Host + POCO X7 Chrome)

> **Current Status**: **NOT VERIFIED** on physical devices with a live publicly trusted domain/certificate. Automated unit/integration tests cover isolated ephemeral CA verification, WSS, Argon2id backups, spoof-resistant multicast conflict hints + TLS verification, and host/origin boundaries only.

## Prerequisites
- One **Windows host laptop** running built `VibeSync.exe` (Windows Firewall allowed on Private network for the chosen HTTPS port; no router port 80/443 forwarding, no public tunnel, no cloud media relay).
- One **POCO X7 running Android Chrome** on the same Wi-Fi router **or** mobile hotspot.
- One **user-owned domain/subdomain** (e.g., `watch.example.com`, never a developer-owned domain) whose DNS `A` record points to the Windows PC's private LAN IPv4 (shown under `Settings > Advanced > Secure Guest Access` → Active LAN interfaces).
- One **publicly trusted TLS certificate** (`fullchain.pem` + `privkey.pem`) issued via DNS-01 while online. Do **not** share private keys or API tokens in screenshots, chat, or logs.
- Do **not** disable Chrome security flags (`chrome://flags`) and do **not** install an untrusted root CA on the POCO X7.

## Quick Setup Steps (POCO X7 + Windows Host)
1. **Verify host LAN IP**: Open `VibeSync.exe` → Create Room → `Secure HTTPS` → `Open Secure Guest Access Settings` → read **Active LAN interfaces** (note your Wi-Fi IP or hotspot subnet, e.g. `192.168.43.x`).
2. **Point DNS `A` record**: At your DNS provider, point your owned subdomain to that private LAN IPv4 (lowest TTL if testing dynamic DHCP changes).
3. **Import trusted cert**: Paste `fullchain.pem` and `privkey.pem` (write-only, protected by Windows DPAPI), click **Save & enable HTTPS**, then click **Test Connection**.
4. **Confirm checks**: Verify TLS certificate = `trusted`, DNS matches local LAN IP, Duplicate hostname check = `ok` (or verify warning if another host answered multicast), HTTPS = `ok`, WSS = `ok`, and Browser mic & camera = `ready`.
5. **Create room & join on POCO X7**: Select `Secure HTTPS`, create the room, open the `https://<your-domain>:<port>/#join=<CODE>` link on POCO X7 Chrome (keep the HTTP LAN fallback link handy).

## Test Matrix (A–K)

| ID | Scenario | Expected Result | Status |
|---|---|---|---|
| A | **Offline LAN without internet** | Disconnect internet; start VibeSync; create `Offline LAN` room; guest opens HTTP LAN link, watches movie, text-chats; browser mic/camera clearly shown unavailable. | NOT VERIFIED |
| B | **Secure HTTPS with valid certificate** | Import `fullchain.pem` + `privkey.pem` in `Settings > Advanced > Secure Guest Access`; enable HTTPS; `Test Connection` shows trusted cert, DNS match, no duplicate-hostname conflict, verified HTTPS `/api/health`, verified WSS `/api/probe`. Create `Secure HTTPS` room. | NOT VERIFIED |
| C | **Android browser microphone permission** | Guest opens `https://<host>:<port>/#join=<CODE>`; mic stays **OFF** on join; tapping mic prompts standard Android Chrome OS permission; denying shows honest error. | NOT VERIFIED |
| D | **Android browser camera permission** | Camera stays **OFF** on join; tapping camera prompts standard Android Chrome permission; video stream is video-only (`audio: false`). | NOT VERIFIED |
| E | **Two-way WebRTC voice** | Windows host ↔ Android Chrome hear each other clearly with independent per-person volume, Deafen/Undeafen, Selective Listening, and unchanged movie volume. | NOT VERIFIED |
| F | **Remote camera video** | Windows host and Android Chrome see each other's live muted remote video tile without duplicating voice audio. | NOT VERIFIED |
| G | **Show All / Selected / Hide All** | Viewer toggles modes, pins, drags, resizes in windowed & fullscreen; Hide All keeps local camera, voice, and movie unaffected. | NOT VERIFIED |
| H | **Movie & subtitles synchronized** | Play dual-audio MKV with subtitles alongside voice + camera; verify A/V sync, subtitle timing, seeking, and zero mixed-content console warnings. | NOT VERIFIED |
| I | **Disconnect internet after join** | Disable upstream internet while keeping local Wi-Fi/hotspot up; confirm movie, chat, voice, and camera remain on LAN without internet data. | NOT VERIFIED |
| J | **Reconnect & recover safely** | Toggle phone Wi-Fi off/on (note: new/rejoining guests may need internet if DNS cache expired); verify mic/camera do **not** auto-start after reconnect. | NOT VERIFIED |
| K | **Disable Secure HTTPS => LAN fallback** | Disable HTTPS in `Settings > Advanced > Secure Guest Access`; confirm active room and HTTP LAN watch/chat fallback continue undisturbed. | NOT VERIFIED |

## Known Environmental Blockers to Check
- Router **DNS rebinding protection** dropping RFC-1918 answers (`192.168.x.x`).
- Mobile hotspot **client/AP isolation** blocking phone-to-laptop traffic.
- **Dynamic LAN IP changes** after DHCP lease renewal or hotspot restart (update DNS `A` record accordingly).
- **Windows Firewall** prompt for private network profile allowing `VibeSync.exe` inbound on the chosen HTTPS port.
- **Duplicate hostname**: running two VibeSync hosts claiming the same hostname triggers a multicast conflict warning and disables `BrowserMic/Camera Ready` until resolved.
