# VibeSync Phase U4 — Two-PC Offline LAN & Clean-Windows VM Test Plan

> **Status**: Local automated integration tests pass; **physical two-PC Wi-Fi tests and clean-Windows VM tests remain NOT VERIFIED** until executed on real hardware/VM.

## A. Offline Two-PC Windows Wi-Fi Drill (No Internet on Either PC)

### Preparation
1. Disconnect internet (unplug WAN / disable mobile hotspot) on **PC-A** and **PC-B**, keeping both connected to the same private Wi-Fi router (check **Network profile = Private** on both).
2. Confirm Windows Defender Firewall allows inbound private-network connections on TCP `8787` (or the fallback port shown by VibeSync) and UDP `48787` for multicast discovery.
3. Build signed test installers (`0.1.2`, `0.1.3`, `0.1.4`) using an offline **test-only** Ed25519 key outside the repo via `scripts/build-installer.ps1` and `backend/cmd/vibesync-sign` (never commit test keys).

### Test Matrix
| # | Scenario | Steps | Expected Result | Status |
|---|---|---|---|---|
| 1 | Before-room manifest discovery | PC-A (`v1.4`) idle (no room open), PC-B (`v1.3`) clicks **Find LAN Peers** and queries `/api/update/peer/manifest` | Signed `v1.4` metadata discovered with zero room codes, movie data, or `.exe` access | NOT VERIFIED |
| 2 | Explicit pairing & transfer | PC-B sends pairing request; verify identical 6-digit code appears on both PCs; PC-A clicks **Allow Share (15m)**; PC-B downloads `v1.4` | Chunked `Range` transfer completes offline; PC-B independently verifies Ed25519 + SHA-256, installs, and restarts at `v1.4` | NOT VERIFIED |
| 3 | Denied pairing | PC-B requests pairing; PC-A clicks **Deny** | PC-B receives denied status and zero token; installer download returns `403` | NOT VERIFIED |
| 4 | Opposite direction / no downgrade | PC-A (`v1.3` with cached `v1.3`), PC-B (`v1.2`) | PC-B upgrades to `v1.3` offline; PC-A is never downgraded to `v1.2` | NOT VERIFIED |
| 5 | Active movie protection | Start playback on PC-B; initiate `v1.4` download from PC-A | Movie playback, audio, subtitles, and chat stay smooth; UI displays **Install After Movie** and never stops playback | NOT VERIFIED |
| 6 | Network interruption & resume | Toggle PC-B Wi-Fi off mid-transfer (~50%), then reconnect | Transfer pauses cleanly, resumes from `.part` offset via `Range`, verifies final SHA-256 | NOT VERIFIED |
| 7 | Revocation & forward rollback | Publish signed policy revoking `v1.3` with `v1.4` replacement on PC-A | PC-A purges `v1.3` and never advertises/serves it; PC-B refuses `v1.3` and upgrades to `v1.4` | NOT VERIFIED |
| 8 | Same offline approved version | Disconnect both PCs at `v1.4` with no internet | Both host and join rooms normally; UI honestly reports freshness as unconfirmed/offline | NOT VERIFIED |
| 9 | Firewall blocked recovery | Temporarily block TCP `8787` on PC-A | PC-B shows clear unreachable error and keeps retry/offline recovery controls usable | NOT VERIFIED |

## B. Clean Windows 10/11 VM Checklist

1. **WebView2 missing**: launch installer on a VM without WebView2 runtime → verify clear prompt explaining WebView2 requirement.
2. **System A mandatory consent UI**:
   - Confirm the agreement page defaults to **Decline**.
   - Click **Next** on **Decline** → verify setup cancels cleanly with reminder that browser viewing remains available, and `VibeSync.exe` is NOT installed.
   - Re-run, select **Accept** → verify setup completes and records `HKCU\Software\VibeSync\SystemAConsent=1`.
3. **Per-user vs All-Users UAC**:
   - Default per-user install succeeds without an admin UAC prompt.
   - Choosing **Install for all users** triggers the standard Windows UAC prompt (no bypass).
4. **SmartScreen**:
   - Unsigned test build shows expected SmartScreen warning; verify an Authenticode EV/OV-signed production build clears/builds reputation cleanly.
5. **Live-process updater restart**:
   - Run installed `v1.3`, trigger real **Install & Restart** upgrading to `v1.4` → verify running app closes gracefully, `vibesync-updater.exe` waits for `ParentPID` exit, installs silently with `/CURRENTUSER` (no `"Select Setup Install Mode"` dialog!), verifies `-version-json == 1.4.0`, preserves `%LOCALAPPDATA%\VibeSync\` prefs/cache + `packages\`, and relaunches `VibeSync.exe`.
6. **Failed install recovery**:
   - Corrupt staged file or kill mid-download → verify `v1.3` remains runnable with preferences intact and zero orphan `vibesync-updater*` processes.
