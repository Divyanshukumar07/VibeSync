# VibeSync Secure HTTPS/WSS Real-Device Verification Checklist

> **Current Status**: **NOT VERIFIED** on physical devices with a live publicly trusted domain/certificate. Automated unit/integration tests cover isolated ephemeral CA verification, WSS, Argon2id backups, conflict detection, and host/origin boundaries only.

## Prerequisites
- One **Windows host laptop** running built `VibeSync.exe`.
- One **Android Chrome phone** (or iPhone Safari) on the same Wi-Fi router or mobile hotspot.
- One **user-owned domain/subdomain** (e.g., `watch.example.com`, no developer-owned domain) pointing its DNS `A` record to the host's private LAN IPv4 (check under `Settings > Advanced > Secure Guest Access` → Active LAN interfaces).
- One **publicly trusted TLS certificate** (`fullchain.pem` + `privkey.pem`) issued via DNS-01 while online (no router port 80/443 forwarding required).
- Do **not** disable browser security flags (`chrome://flags`) and do **not** install an untrusted root CA on guest phones.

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
