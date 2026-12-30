# VibeSync v2.7.2 — Compact Player UI Redesign & Safe Hold-to-Stop Results

## 1. Scope & Starting Checkpoint
- **Branch**: `codex/mkv-phase-1` (synced with `origin/codex/mkv-phase-1`)
- **Starting HEAD**: `c5cf3fa0cb7cdf6506518cfc1faa807be7f86b30` (`fix: synchronize subtitles and polish multilingual player`)
- **Protected Tag**: `sync-stable-v1-poco-x7` (unchanged)
- **Constraints honored**: Frontend-only UI changes; zero Go backend streaming changes; zero SRS edits; 512 MiB default cache unchanged; `frontend/src/movie.ts` exports preserved for existing unit tests; **no commit, no push**.

## 2. Files Added & Modified

### New Production Modules
- `frontend/src/holdToStop.ts` — Pure 3-second hold-to-stop state machine (`HOLD_STOP_MS = 3000`, `createHoldState`, `holdStart`, `holdProgress`, `holdRemainingSec`, `holdTick`, `holdCancel`, `holdToggleLock`, `holdShowHint`, `holdClearHint`).
- `frontend/src/SubtitleMenu.tsx` — YouTube-style custom inline SVG `CC` trigger button and viewport-clamped popover menu with keyboard navigation, active checkmark, local SRT/VTT picker, host-disabled state, and fullscreen-safe Escape ordering.

### Modified Production Files
- `frontend/src/main.tsx` — Added header portal slots (`headerRoomSlot`, `headerExitSlot`) inside `<header>`; portaled host room-code pill (left of `Local network`), guest `N watching` pill, and `End room`/`Leave room` into `<header>`; removed the separate `.room-bar` row; deferred Escape handling to `[data-cc-open="true"]` before closing chat or fullscreen.
- `frontend/src/MoviePlayer.tsx` — Reorganized `.movie-controls` beneath the full-width `.seek-track` into `.dock-row-primary` (`.dock-transport` left, `.dock-utility` right) and left-aligned `.dock-row-media` (`Audio for Everyone`, `My Audio`, `<SubtitleMenu />`, `<MovieActions />`).
- `frontend/src/MovieActions.tsx` — Replaced double-tap/confirm click Stop Movie with continuous 3000 ms Hold to Stop featuring countdown (`Hold 1.4s…`), sweeping scaleX progress bar, pointer/touch/keyboard/visibility/blur/drag-outside cancellation, exact-once ref guard, short-click hint, and optional manual `Lock`/`Unlock` toggle (starts `Unlocked`).
- `frontend/src/room.css` — Compact wrapping header styles, `.header-actions` / `.room-code-pill` / `.room-status-pill` sizing, removed `.room-bar` rules, responsive mobile header wrapping.
- `frontend/src/movie.css` — Two-row dock layout (`.dock-row-primary`, `.dock-transport`, `.dock-utility`, `.dock-row-media`), fixed-width `.hold-stop-btn` (`112px` desktop / `102px` mobile) with crimson hover tone, `.cc-menu` popover styles, fullscreen auto-hide guards while CC menu or hold is active, wider `185px` `.dock-audio` in mobile landscape fullscreen.

### New & Updated Tests
- `tests/unit/holdToStop.test.mjs` — 7 unit tests for `HOLD_STOP_MS`, partial progress, early cancel (1s / 2.9s), exact-once completion, lock/unlock, duplicate start guard, short-click hint.
- `tests/helpers/subtitleMenu.cjs` — Shared E2E helper for opening/selecting/inspecting the new CC popover menu.
- `tests/e2e/verify_compact_ui.cjs` — Full layout, header room-code copy, CC menu bounds/keyboard/Escape, Hold-to-Stop (short/1s/2.85s/1.5s/drag-out/lock/Enter/Space/touch/exact-once 3.25s), and 6-screenshot capture.
- Updated selectors in: `tests/e2e/verify_controls_layout.cjs`, `tests/e2e/verify_player_polish.cjs`, `tests/e2e/verify_media_permissions.cjs`, `tests/e2e/verify_multilingual_audio.cjs`, `tests/e2e/verify_mobile_polish.cjs`, `tests/e2e/verify_pinch_zoom.cjs`, `tests/e2e/room_audio.cjs`, and `tests/e2e/security/verify_client_trust.cjs`.

## 3. Room Code in Top Header
- Desktop layout: `[VibeSync Logo] ... [CODE XXXXXXXX Copy Code] [● Local network] [Fullscreen] [End room]`.
- Eliminated the entire `.room-bar` row (~44 px vertical space reclaimed) with zero duplicate room code elements (`hasOldRoomBar: false`).
- Host room code sits strictly left of `Local network` (`codeLeftOfLan: true`), clipboard copy verified (`HEADER_COPY_CODE_PASS`).
- Guests never receive or render `room-code` (`count === 0`); guests see a compact `N watching` pill and `Leave room`.
- No admin/owner secrets exposed; room code remains read from server-provided `view.code`.
- Fullscreen continues to hide `<header>` cleanly.

## 4. Bottom Player Control Reorganization
- Full-width `.seek-track` (with real YouTube-style `.seek-buffered-range` and `.seek-played-fill`) sits above both rows.
- **Row 1 (`.dock-row-primary`, `space-between`)**:
  - **Left (`.dock-transport`)**: Play/Pause, `−5s`, `+5s`, time clock, seek interval `<select>`, volume slider.
  - **Right (`.dock-utility`)**: `[Mic] [Headphones] [Chat] [Bell] [Settings] [Fill/Fit] [Fullscreen]`, with `Fit/Fill` immediately left of `Fullscreen` at every viewport (`fitNextToFs: true`).
- **Row 2 (`.dock-row-media`, `justify-content: flex-start`)**:
  - Starts from the far left edge (`row2LeftDelta`: `10–14 px` padding offset across all audited viewports).
  - Order: `Audio for Everyone` (host only, multi-audio) → `My Audio` (multi-audio) → `CC` icon popover → `Change Movie` (host) → `Hold to Stop` (host) → `Unlocked/Locked` (host).
  - Bottom edges align along one horizontal baseline (`align-items: flex-end`).

## 5. YouTube-Style CC Subtitle Menu
- Custom inline SVG `CC` button (`data-testid="cc-trigger"`) with lime active underline when subtitles are active and enabled.
- Popover menu (`data-testid="cc-menu"`, `role="menu"`) lists `Off`, native captions, embedded tracks with clean disambiguated labels (`English #1 · SUBRIP`, `English #2 · SUBRIP`, zero `HDHub4u`), loaded local track, divider, and `Load SRT/VTT…` (local-only file parsing unchanged).
- Keyboard navigation (`ArrowUp`/`ArrowDown`/`Home`/`End`/`Enter`/`Space`/`Tab`/`Escape`) works cleanly.
- Escape precedence verified in desktop fullscreen with chat open: **CC menu closes first** (chat stays open, fullscreen stays active).
- Disabled state under host `Disable Both`: button disabled, tooltip `Subtitles disabled by host`, popover cannot open.
- Viewport clamping keeps popover fully onscreen across `1280×720`, `915×412`, `800×360`, `412×915`, and `360×740`.
- Fullscreen auto-hide timer respects `[data-cc-open="true"]` so controls never vanish while reading the menu.

## 6. Hold-to-Stop Interaction (3000 ms)
- **Trigger methods**: primary mouse button hold, touch hold (`touch-action: none` on `.hold-stop-btn` only, `onContextMenu` prevented), sustained keyboard `Enter`/`Space` hold (`event.repeat` ignored; `Space` does not toggle Play/Pause).
- **Progress feedback**: fixed-width (`112px` desktop / `102px` mobile) button displaying crimson fill (`scaleX(0→1)`), countdown (`Hold 1.5s…`), `aria-label` remaining time, `data-holding`, `data-progress`.
- **Cancellation matrix (verified)**:
  - Short click → shows `"Hold for 3 seconds to stop the movie."` hint; does not stop.
  - 1.0 s mouse hold + release → cancelled, `stopCount = 0`.
  - 2.85 s mouse hold + release → cancelled, `stopCount = 0`.
  - 1.5 s mouse hold + drag outside button (`pointerleave` / tolerance bounds on `pointermove`) → cancelled, `stopCount = 0`.
  - Manual `Lock` toggle → disables `hold-stop-btn` (`data-locked="true"`); `Unlock` re-enables.
  - Keyboard `Space` (0.6 s) & `Enter` (0.6 s) early release → cancelled, Play/Pause untouched, `stopCount = 0`.
  - Touch hold (`0.9 s`) early release via CDP → cancelled, `stopCount = 0`.
  - Window `blur`, `visibilitychange` (`document.hidden`), `pointercancel`, `busy`, and unmount cancel cleanly via listeners.
- **Completion**: 3.25 s continuous hold sent **exactly 1** `stop-movie` admin command (`stopCount = 1`); room remained open on `Waiting for movie` for both host and guest. Server-side host authorization untouched; guests see zero stop button.

## 7. Responsive Layout Audits (`verify_compact_ui.cjs` & `verify_controls_layout.cjs`)

| Role & Viewport | Doc Overflow | Row 1 Single Line | Row 2 Left Delta | Fit Beside FS | Header Code Left of LAN | Overlaps | Clipped | Short Btns (<31.5px) |
| --- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| Host `1280×720` | `false` | `true` | `12px` | `true` | `true` | `0` | `0` | `0` |
| Guest `1280×720` | `false` | `true` | `12px` | `true` | N/A (hidden) | `0` | `0` | `0` |
| Guest `412×915` | `false` | `false` (2 clean rows) | `10px` | `true` | N/A (hidden) | `0` | `0` | `0` |
| Guest `360×740` | `false` | `false` (2 clean rows) | `10px` | `true` | N/A (hidden) | `0` | `0` | `0` |
| Guest `915×412` FS | `false` | `true` | `14px` | `true` | FS (header hidden) | `0` | `0` | `0` |
| Guest `800×360` FS | `false` | `true` | `14px` | `true` | FS (header hidden) | `0` | `0` | `0` |
| Host `915×412` | `false` | `true` | `12px` | `true` | `true` | `0` | `0` | `0` |
| Host `800×360` | `false` | `true` | `12px` | `true` | `true` | `0` | `0` | `0` |
| Host `412×915` | `false` | `false` (2 clean rows) | `10px` | `true` | `true` | `0` | `0` | `0` |
| Host `360×740` | `false` | `false` (2 clean rows) | `10px` | `true` | `true` | `0` | `0` | `0` |

## 8. Screenshots Captured & Visually Inspected (`tests/reports/shots/compact-ui/`, gitignored)
1. `01_desktop_host.png` — Host `1280×720` player (`CODE` in header left of `Local network`, `End room`, Row 1 balanced, Row 2 left-aligned with `Audio for Everyone`, `My Audio`, `CC`, `Change Movie`, `Hold to Stop`, `Unlocked`).
2. `02_desktop_guest.png` — Guest `1280×720` player (`2 watching`, `Leave room`, no host-only controls).
3. `03_mobile_guest_portrait.png` — Guest `412×915` portrait (zero overflow/clipping, clean stacked transport + utility + left-aligned media row).
4. `04_mobile_guest_landscape.png` — Guest `915×412` landscape fullscreen (`Follow Room Default (Hindi)` reads untruncated after `185px` polish, `Fill` beside `Fullscreen`, floating green dot separate above controls).
5. `05_subtitle_menu_open.png` — Expanded `CC` menu showing `Off`, checked `English #1 · SUBRIP`, `English #2 · SUBRIP`, divider, `Load SRT/VTT…`, zero clipping.
6. `06_hold_to_stop_partial.png` — `Hold to Stop` held at `~1.5 s` (`Hold 1.4s…`, ~50% sweeping crimson fill bar, steady `112px` width, active subtitle cue `"I waited for 15 years."` cleanly above dock).

## 9. Verification Results

| Suite | Result | Notes |
| --- | :---: | --- |
| `npm.cmd --prefix frontend test` | **PASS** | `75/75` unit tests (`68` existing + `7` new `holdToStop.test.mjs`) |
| `tsc --noEmit && vite build` | **PASS** | Clean TS check; `index` JS `339.37 kB`, `css` `46.07 kB`, lazy `hls` chunk `579.17 kB` |
| `scripts\build.ps1 -TestDesktop` | **PASS** | Rebuilt `bin/VibeSync.exe`, `bin/vibesync-server.exe`, `bin/VibeSync-test.exe` |
| `scripts\test.ps1 -Race` (`VIBESYNC_FFMPEG_DIR` set) | **PASS** | `go vet` + all 6 Go test packages passed with `-race` |
| `tests\e2e\verify_compact_ui.cjs` | **PASS** | `COMPACT_UI_ALL_PASS` (`HOLD_PARTIAL { pAttr: 0.498 }`, `stopCount: 1`, 10/10 layout audits) |
| `tests\e2e\verify_player_polish.cjs` | **PASS** | `PLAYER_POLISH_E2E_PASS` (`SignalS02E01.mkv`, all 5 `SUB_CHECK`s `cueErr: 0`, `httpErrors: []`) |
| `tests\e2e\verify_controls_layout.cjs` | **PASS** | `CONTROLS_LAYOUT_ALL_PASS` (all 4 viewports zero overlaps/clipping/short buttons) |
| `tests\e2e\verify_media_permissions.cjs` | **PASS** | `MEDIA_PERMISSIONS_E2E_PASS` (`genBefore: 1, genAfter: 1`, `403/403/200`) |
| `tests\e2e\verify_multilingual_audio.cjs` | **PASS** | `MULTILINGUAL_E2E_ALL_PASS` (all 4 suites, `maxFFmpeg: 1`, `afterCacheBytes: 0`) |
| `tests\e2e\verify_multilingual_audio.cjs --room` | **PASS** | `18/18` Option A rows passed (`errors: []`, `MULTILINGUAL_E2E_ALL_PASS`) |
| `tests\e2e\verify_mobile_polish.cjs` | **PASS** | `MOBILE_POLISH_ALL_PASS` (buffered range, auto-hide, dot drag, reconnect, Escape) |
| `tests\e2e\verify_pinch_zoom.cjs` | **PASS** | `PINCH_ZOOM_ALL_PASS` |
| `tests\e2e\verify_invite_flow.cjs` | **PASS** | `INVITE_FLOW_ALL_PASS` |
| `tests\e2e\security\verify_client_trust.cjs` | **PASS** | `CLIENT_TRUST_SECURITY_E2E_PASS` (`cache: 403, admin: 403, open: 403`) |
| Stray processes check | **PASS** | `STRAY_PROCS=0` |

*Transient retries observed during initial runs (all passed cleanly on retry)*:
- `verify_compact_ui.cjs` run 1: `4d` reset to `0` (`Hold to Stop`) once (consistent with window focus blur cancellation); passed consecutively on runs 2 and 3.
- `verify_player_polish.cjs` run 1: 1 transient `403` on an in-flight `a0-seg-00005.m4s` fetch when toggling Room Default to `a1` under `subtitles-only` mode (expected server policy enforcement); passed with `httpErrors: []` on run 2.
- `verify_multilingual_audio.cjs --room` runs 1–2: transient Chromium reload buffer stall & WebView2 `Settings` click stability timeout; passed `18/18` cleanly on run 3.

## 10. Known Limitations & Unverified Scenarios
- **Physical mobile device testing**: Android Chrome / POCO X7 touch-hold feel, safe-area cutouts, and iOS Safari popover behavior remain **NOT TESTED** on physical hardware (verified via Playwright touch emulation).
- **Legacy pre-redesign E2E scripts not updated/re-run**: Older Milestone 3A/3A.1/3A.2/3B.1 scripts (`verify_3a.cjs`, `verify_3a1.cjs`, `verify_3a2.cjs`, `verify_3b1.cjs`, `movie-actions-test.cjs`, `browser-test.cjs`, `desktop-test.cjs`, `notifications-test.cjs`, `sync-test.cjs`) still assert the old `"In the room"` text or double-tap `"Stop Movie"` confirmation dialog.
- **No backend changes** were made; `End room` retains its existing `window.confirm(...)` confirmation dialog.

## 11. Git Status Confirmation
- Working branch: `codex/mkv-phase-1` at `c5cf3fa0cb7cdf6506518cfc1faa807be7f86b30` (unchanged).
- Only frontend UI files, new unit/E2E helpers/tests, updated E2E selectors, and this report were modified/added.
- **NOT committed and NOT pushed.**

## 12. Manual Verification Checklist (Host + Guest)
1. Launch `bin\VibeSync.exe`, create a room, and confirm `CODE XXXXXXXX Copy Code` sits inside the top header immediately left of `● Local network`, with `End room` on the far right.
2. Click `Copy Code`, confirm it copies the room code, and open the movie (`SignalS02E01.mkv` or any multi-audio MKV).
3. Verify Row 1 has transport/volume on the left and `[Mic][Headphones][Chat][Bell][Settings][Fill][Fullscreen]` on the right; Row 2 starts from the far left with `Audio for Everyone`, `My Audio`, `CC`, `Change Movie`, `Hold to Stop`, `Unlocked`.
4. Click `CC`, pick a subtitle track, confirm checkmark and cue rendering above the dock, enter fullscreen with Chat open, press `Escape` once (CC closes, Chat & fullscreen stay), press `Escape` again (Chat closes), press `Escape` again (exits fullscreen).
5. Test `Hold to Stop`: short click shows hint; hold ~1.5 s shows crimson fill + countdown; drag off or release early cancels; toggle `Lock` disables hold; hold continuously for 3 seconds stops the movie and returns both viewers to `Waiting for movie` while keeping the room open.
6. Join on a phone over LAN and confirm portrait/landscape layout, untruncated `Follow Room Default`, CC popover onscreen bounds, touch hold cancellation on finger slide-off, and fullscreen auto-hide behavior.
