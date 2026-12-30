# VibeSync v2.7.2 — Phase 3A checkpoint and Phase 3B room-default audio (Option A)

## Role and boundaries

Act as a senior Go/WebSocket authorization engineer, HLS/FFmpeg streaming engineer, React/TypeScript frontend engineer, and automated media-decoding test architect.

**Branch:** `codex/mkv-phase-1`  
**Last known local commit:** `ab0c61b` (verify actual branch, HEAD, status; never reset to this hash).  
**Goal:** Add host-selected **Audio for Everyone (Room Default)** with viewer-local **My Audio / Follow Room Default** and mandatory **Option A**: if the host disables personal audio, everyone follows the room default; re-enabling personal audio does NOT automatically restore former personal tracks. Preserve the working Phase 3A multiple-audio pipeline.

Read the complete latest documents first:

- `DOCUMENTATION/VibeSync_SRS_v2.7.2.docx` or `.pdf` (must be copied into the user's local repository first).
- `tests/reports/v2_7_phase3a_multilingual_results.md`.
- Phase 1 authorization/security audit and Phase 1B hardening reports.
- Current Phase 2 media policy, Phase 3A audio rendition and Stage 6 cache code.
- Current player, Room Settings, WebSocket and desktop proxy code.

The previous report states Phase 3A successfully decoded distinct audio tracks in WebView2 and Chrome (445/879/1043 Hz synthetic test sources), used one shared video/FFmpeg producer and passed reported regressions. This is **reported evidence** only, not proof of physical Android compatibility or long-duration stability. Inspect the actual current code before changing it.

## Part A — Preserve the Phase 3A checkpoint

1. Inspect all still-uncommitted Phase 3A changes, including generated fixtures and the report. Do not discard any user edits.
2. Verify at minimum the existing `verify_multilingual_audio.cjs`, new Phase 3A Go tests, media permissions and security tests, frontend build, and representative real HLS playback with decoded audio identity.
3. Review staged content for secrets, large binaries, generated media and screenshots; do not stage those.
4. If the changes are confirmed to be solely the intended Phase 3A implementation and pass the checks, create **one local checkpoint commit**: `feat: add independent multilingual audio renditions`.
5. Do **not** push and do **not** modify the protected `sync-stable-v1-poco-x7` tag.
6. If a blocker is found, do not commit blindly; document it and halt before Phase 3B.

## Part B — Exact product behavior

**Two explicitly distinct audio controls:**

- **Room Settings → Audio for Everyone (Room Default)**: host-only, updates the room-authoritative default audio track for the CURRENT movie. Example: source defaults to English; host selects Hindi; every follower hears Hindi. This is a setting, not a fifth Media Permissions mode.
- **Player → My Audio**: per-viewer control. When alternate audio is permitted, offer **Follow Room Default (Hindi)** plus each available and authorized actual source track. Selecting a personal track affects the local viewer ONLY. The host can make a personal selection too, without changing the room default.

The four EXISTING media modes remain exactly:

| Mode | Room default | Personal override | VibeSync subtitles |
|---|---|---|---|
| Disable Both | Host selected for everyone | Not permitted | Disabled |
| Different Audio Only | Initial/fallback for everyone | Permitted | Disabled |
| Subtitles Only (default) | Host selected for everyone | Not permitted | Permitted |
| Enable Both | Initial/fallback for everyone | Permitted | Permitted |

**Following and override rules:**

- All new admitted viewers start in **Follow Room Default**, even in modes that allow personal overrides, unless a valid explicit preference from a continuously audio-enabled session is safely retained; a pre-lock preference MUST NEVER be auto-restored after a permission-off transition.
- Only a deliberate personal track selection exits follow mode. The player must not infer personal override merely from a default track arriving from the server.
- A host room-default change updates all following viewers in real time; it leaves permitted explicit personal overrides unchanged.
- In Disable Both and Subtitles Only, EVERYONE immediately follows the host default. **Deactivate/clear the active personal override**, block forbidden alternate tracks and preserve movie position.
- **OPTION A (MANDATORY):** When the host re-enables personal audio, all affected viewers **continue hearing the current room default** and the UI shows **Follow Room Default (current language)**. NEVER automatically restore or play an earlier personal track, even if that track is still present, cached or recorded in local preferences. A fresh explicit viewer action is required to choose it again. A previous track may be displayed only as an inactive suggestion.
- Apply Option A to host and guests; ensure refresh/reconnect, late asynchronous callbacks, stale playlists and movie changes cannot resurrect a pre-lock choice.
- If the host changes the default while personal audio is disabled, everyone follows the new default and stays on it after personal audio is re-enabled until they personally opt out.
- Host personal selection must NEVER trigger the room-wide mutation.
- Only actually present playable tracks may be chosen. No language invention, translation, dubbing, or hypothetical tracks.

## Part C — Server state, actions, synchronization

1. Add room-authoritative current-movie `defaultAudioTrackId` (use established naming conventions and stable source stream indices), bound to current movie identity and policy state. Do not add a second movie clock.
2. Initialize from a valid source `default` audio disposition when present; otherwise first supported audio track. For absent/no playable audio, display a truthful no-audio state.
3. On movie change, invalidate old track IDs, initialize the new movie default, invalidate stale playlist/rendition metadata, and ensure no cross-movie race can apply an obsolete default.
4. Expose the default and current movie identity in admitted room snapshots and authoritative updates; preserve ordering/versioning during simultaneous movie changes, mode changes, reconnect and late join.
5. Add a clearly named host-only action (e.g. `default-audio`) using the existing HTTP admin and WebSocket route patterns, including desktop/proxy forwarding. Validate the host’s real credential, active movie and requested track ID on the server; never trust `isHost` or language label strings from clients.
6. Reject guest/pending/rejected/revoked/unauthenticated/wrong-room/forged requests with no state change. Do not let guest command floods consume host-only rate-limit quota.
7. Changing the default must not mutate `Playing`, `Position`, `Revision`, `SeekRevision`, movie identity, subtitle permission, personal volume, mic/camera state or host authority.
8. Preserve the existing phase 2 four-mode enum unchanged; it determines whether the viewer may override the default.
9. Permission OFF must be authoritative for active audio override state; do not merely hide the selector while leaving a stale personal choice active. Ensure ordering across host mode update, room-default change and queued player track-selection events. Permission ON grants ability to choose again, NOT automatic resumption.

## Part D — HLS player and media authorization

1. Reuse the Phase 3A one shared-video / separate-audio-rendition design and the current full `hls.js` implementation. Never duplicate video conversion per viewer or silently restart FFmpeg simply because the default changes.
2. When a viewer follows the room default, switch only that viewer’s selected audio rendition when the room default changes, keeping movie position and the video element stable wherever feasible.
3. When a viewer uses an explicit personal override, ignore room-default changes for actual audio selection while still displaying the updated host default in the UI.
4. When audio override is forbidden, master playlist defaults, advertised renditions, authorization decisions, HLS asset URLs and client selection must all agree on the NEW room default, not hard-code track zero or the source original default. Ensure reload/refresh of relevant client track metadata without a full movie reset.
5. Guard mid-stream races: a guest must not obtain a newly forbidden alternate rendition from a stale cached playlist; maintain known bounded mid-segment revocation behavior.
6. Keep normal single-track direct MP4 and existing HLS playback working. Where a multi-track direct/raw path cannot switch or enforce room-default choices, use the currently tested compatible path or disclose the limitation; do not falsely claim DRM against original raw file access.
7. Unrecognized/invalid stream selections must fall back to the current valid room default, with a clear message when appropriate.
8. Cancel/ignore stale player audio-selection callbacks from before a host audio lock. Re-enabling a mode may refresh the master playlist, but MUST NOT convert an old cached hls.js audio-track index into an active personal selection. Track identity should include the current movie/generation where relevant.
9. Cache all active renditions and in-flight FFmpeg files within the same existing bounded disk ledger; retain 256 / **512 default** / 1024 MiB options, worker hysteresis fixes, and F11/N3 cleanup behavior.
10. Keep source-relative timestamps, generation/segment IDs and rendition identities compatible with future Systems A/B authenticated helpers; do not change helper consent, caps or privileges.

## Part E — UI and accessible behavior

**Room Settings for host:**

`Audio for Everyone (Room Default)` selector showing each available source track (language, title, codec/track index as appropriate), selected default, and a short sentence such as `Everyone follows this audio unless personal switching is allowed and they choose another track.`

**Room Settings for guests:**

Read-only `Room default: Hindi` (or equivalent) while retaining the existing disabled host-only Media Permissions control; do not offer a working room-default change action.

**Movie player:**

`My Audio` selector with `Follow Room Default (Hindi)` and real alternate tracks only when switching is permitted. In locked modes show the current host default as a read-only state; never imply the guest can select their own language. After unlocking, show Follow Room Default as selected and keep playing the default; do not silently display or play the old personal choice. The host may choose a personal audio override while audio-enabled without changing room default. Make all labels accessible and responsive at 412×915, 915×412, 800×360 and desktop sizes. Maintain fullscreen/Fit-Fill/pinch/subtitles/volume layouts. Avoid the previous global input CSS width issue. Remove any remaining `Phase 3` placeholder text only for genuinely completed capabilities.

Do not create a fifth Media Permissions mode or redesign the Settings drawer.

## Part E.1 — Non-negotiable Option A transition matrix

Use the existing four modes; no fifth media mode or new global setting is necessary.

| Step | Host action | Room default | Guest C effective audio | Guest C selected mode |
|---|---|---|---|---|
| 1 | Enable Both; C explicitly selects Japanese | English | **Japanese** | Explicit Japanese override |
| 2 | Change mode to Subtitles Only or Disable Both | English | **English immediately** | **Follow Room Default** (override deactivated) |
| 3 | Re-enable Enable Both or Different Audio Only | English | **Still English** | **Follow Room Default** |
| 4 | C deliberately selects Japanese | English | **Japanese** | Explicit Japanese override |

Additional variant: between steps 2 and 3, host sets Audio for Everyone to Hindi. Step 3 must result in **Hindi**, NOT pre-lock Japanese. The already-selected personal option must remain inactive even if the viewer's local storage remembers it. A host-only Audio for Everyone change remains separate from My Audio.

The user explicitly chose Option A; do not substitute Option B (automatic audio restoration) or ask the user to choose again. This rule supersedes any v2.7.1 prompt or implementation comment suggesting old preferences may auto-resume after permissions are re-enabled.

Test **both** transitions to `subtitles-only` and `disable-both`, and re-enable via both `audio-only` and `enable-both`. Test while playing, paused, after a seek, and after reconnect. Never break the existing Phase 2 subtitle lock rules.

## Part F — Acceptance tests (actual decoded audio, not UI-only)

Use the existing legal 445/879/1043 Hz multi-audio fixture and the actual WebView2 and Chromium decode/FFT harness. Verify the following independently (UI selection alone is NOT proof):

1. **Initial:** Movie source default English (445 Hz); all new followers decode English.
2. **Host-wide:** In `subtitles-only`, host changes Room Default to Hindi (879 Hz); host and existing/fresh/reconnecting guests hear Hindi without a seek, pause, or video generation reset.
3. **Guest override:** In `enable-both`, A follows Hindi 879, B explicitly chooses English 445, C explicitly chooses Japanese 1043 (if present); all simultaneous decodes match the selected tracks and timeline.
4. **Default moves:** Host changes Room Default to Japanese 1043; A follows 1043, B remains 445, C remains 1043. Each viewer’s volume and subtitles are unchanged.
5. **Host personal:** Host changes `My Audio` to English while Room Default remains Japanese; existing guest followers remain Japanese.
6. **Locking — distinct baseline:** Set room default to English 445 Hz, then have Guest C explicitly select Japanese 1043 Hz while `enable-both` is active. Host switches to `disable-both` or `subtitles-only`; Guest C must decode English 445 Hz immediately, forbidden alternate requests return 403, and subtitles remain governed by the selected mode.
7. **OPTION A — Unlock:** Host selects `enable-both` again. Guest C must still decode English 445 Hz; **NO pre-lock Japanese 1043 Hz is restored automatically**. My Audio shows `Follow Room Default (English)` with no active Japanese override.
8. **Explicit change only:** After unlock, Guest C deliberately selects Japanese again; only Guest C now decodes 1043 Hz while all other followers remain on English 445 Hz, with the shared movie timeline unchanged.
9. **Default changed during lock:** Repeat with Guest C on Japanese before locking, then change room default from English 445 Hz to Hindi 879 Hz while locked. Upon unlock Guest C still decodes Hindi 879 Hz until expressly selecting Japanese again. Test both `audio-only` and `enable-both` re-enablement.
10. **Reconnection/races:** Reload, disconnect/reconnect WebSocket and simulate delayed hls.js track-selection events before, during and after lock/unlock; a pre-lock track must not come back, and no forbidden alternate asset may succeed during lock.
11. **Movie replacement:** Use a different multi-audio file with different IDs/default; stale host default or personal tracks cannot silently select a wrong stream.
12. **Authorization:** Unauthenticated, guest, pending, rejected, revoked, cross-room, forged-role and desktop-proxy attempts to set Room Default fail; host succeeds; no host quota starvation.
13. **Playback stability:** Seek, pause/resume, late join, reconnection, FFmpeg worker lifecycle, playlist refresh, direct/single-track fallback, subtitles, cache cleanup, no HTTP media errors and sync spread measurements. Repeat F11/N3 where affected.
14. **Mobile presentation:** Run phone-like Chromium viewport and layout E2E, and clearly mark physical POCO X7 as NOT TESTED until the user actually tests it.

Collect real track FFT or other decoded-audio identity (including **English -> Japanese -> forced English -> re-enabled English -> manually selected Japanese**), switch delay, video decoded frames, source-time skew, stalls, HTTP 403/404/503, player errors, peak disk cache, active FFmpeg process count, before/after generation ID, and owned-file cleanup. Report PASS/FAIL/NOT TESTED per scenario. High-bitrate multi-rendition and 2–3-hour full endurance remain independent validation gates; do not fabricate evidence.

## Part G — Test organization, regression and stopping

- Central test harnesses go under `tests/unit`, `tests/integration`, `tests/e2e`, `tests/stress`, `tests/fixtures`, `tests/reports`. Package-private Go `_test.go` entrypoints may remain alongside source (Go convention). Preserve tracked VS Code file-nesting configuration.
- Run complete `scripts/test.ps1 -Race -All` with configured FFmpeg dir, relevant Phase 3A FFT E2E, Media Permissions E2E, client security/trust E2E, invite, mobile polish, controls layout/pinch, voice, sync stability, F11/N3 and Windows build.
- Do not modify SRS v2.7.2 documents, the cache default, Systems A/B or unrelated UI.
- Do not reset/rebase/force-push/amend stable history or change protected tags.
- **Do not commit Phase 3B changes and do not push anything**. Stop after producing `tests/reports/v2_7_2_phase3b_room_default_audio_results.md`, with before/after behavior, production diff, security tests, real decodes, remaining limitations, actual Git status and explicit POCO X7 gap.

**Success:** Host selects Hindi for everyone, guests follow automatically by default, authorized guests can override personally, and the host can later change the room default without disturbing those who opted out or the shared movie timeline.

## Phase 3B final decision and stop conditions

- Do not modify SRS v2.7.2; the supplied DOCX/PDF are the source of truth. Report any source-vs-code conflict.
- No production change may re-enable an inactive personal language without a new user-initiated selection after a host lock. An old selected index or saved preference must not count as that explicit action.
- Maintain the 512 MiB cache default, shared-video/one-FFmpeg design where feasible, Stage 6 accounting, source-time sync, host-only authorization and unchanged Systems A/B consent/authority contracts.
- Keep Phase 3B changes **uncommitted** and do not push. Stop after a written report including measured Option A tests, explicit unsupported/unverified scenarios, current Git status, and physical POCO X7 marked NOT TESTED unless actually performed.
