# VibeSync Release Signing & Auto-Update Rollout (SRS v2.7.3)

## Overview
This document describes the Phase U1 release-signing contract, policy schema, security boundaries, and remaining Phase U2–U4 rollout work for VibeSync Windows installations (`FR-221..235`, `NFR-065..068`, `BR-048..051`, `AC-129..140`).

**Phase U1 status**: Safe metadata foundation, Ed25519 signature verification, anti-rollback sequence checking, GitHub Releases discovery, offline fallback, and desktop-only UI status are implemented. **Real installer execution (`InstallerHandoff`) and mandatory same-version room blocking (`MandatoryBlockEnabled`) remain disabled** until Phases U2 and U3 pass real two-machine Windows tests.

## Separate Version Identifiers (`FR-235`)
Centralized in `backend/internal/version/version.go`:
- **Application SemVer (`AppVersion`)**: Human-readable `MAJOR.MINOR.PATCH` release identifier (currently `0.1.0`, matching `frontend/package.json`). Build-injectable via `-ldflags "-X vibesync/internal/version.AppVersion=X.Y.Z"`.
- **Policy sequence (`BuildPolicySequence`)**: Monotonic unsigned integer tracking publisher release-policy order independently of SemVer tags.
- **Network protocol ID (`ProtocolVersion`)**: Separate LAN wire compatibility ID (`vibesync/1`, reused by `backend/internal/discovery`).

## Trust Model & Signing Keys (`FR-222`, `NFR-066`, `BR-048`, `AC-140`)
- VibeSync clients verify **raw JSON payload bytes** of `vibesync-release-policy.json` using **Ed25519** (`crypto/ed25519` in Go stdlib — zero extra crypto dependencies).
- **NEVER commit, bundle, or embed private signing keys** in the repository, CI logs, or published binaries.
- GitHub `/releases/latest`, tag names, prereleases, drafts, and peer-reported version numbers are **never** standalone trust authorities.
- Default development builds ship with an empty `DefaultTrustStore()` and honestly report `Signing key not configured` (`StateUnconfigured`). Production builds in Phase U2 will inject the public key(s) from offline-generated publisher root credentials.

### Generating Publisher Keys (Offline, Phase U2 Setup)
Generate an Ed25519 root keypair offline on a secure machine (keep the private key in an encrypted offline vault / hardware-backed secret store; publish only `keyId` + base64 public key):
1. `keyId`: e.g. `root-2026-1`
2. Public key: base64-encoded 32-byte Ed25519 public key compiled into `TrustStore.Keys`.
3. Private key: never stored inside this repository.

### Signed Policy Envelope (`vibesync-release-policy.json`)
```json
{
  "algorithm": "ed25519",
  "keyId": "root-2026-1",
  "signature": "<base64-ed25519-sig-over-exact-payload-bytes>",
  "payload": {
    "schema": 1,
    "publisher": "VibeSync",
    "sequence": 1,
    "issuedAt": "2026-12-30T12:00:00Z",
    "expiresAt": "2027-01-30T12:00:00Z",
    "releases": [
      {
        "version": "1.0.0",
        "channel": "stable",
        "platform": "windows",
        "arch": "amd64",
        "protocolVersion": "vibesync/1",
        "notes": "Initial signed stable release.",
        "asset": {
          "name": "VibeSync-Setup-1.0.0.exe",
          "url": "https://github.com/Divyanshukumar07/VibeSync/releases/download/v1.0.0/VibeSync-Setup-1.0.0.exe",
          "sha256": "<64-hex-lowercase-sha256>",
          "sizeBytes": 12345678
        }
      }
    ],
    "revocations": []
  }
}
```
Validation rules enforced fail-closed in `backend/internal/updater/verify.go`:
- Exact raw UTF-8 `payload` bytes verified against `keyId` in `TrustStore`.
- Strict JSON decoding (`DisallowUnknownFields`, no trailing data).
- `schema == 1`, `publisher == "VibeSync"`, `sequence > 0`.
- Anti-rollback: reject `sequence < HighestSequence` and reject conflicting payload bytes for the same `sequence`.
- Expiration: expired policies fail fresh checks (`ErrExpiredPolicy`) and remain stale-only offline.
- Asset URL pinned strictly to `https://github.com/Divyanshukumar07/VibeSync/releases/download/...` (no HTTP, no userinfo, no fragments, no `..`, no foreign hosts).
- Streaming package verification (`VerifyAssetDigest`): exact byte size + constant-time SHA-256.

## Forward Rollback & Revocations (`FR-231`, `AC-133`, `AC-134`)
- Never delete a GitHub release expecting clients to downgrade.
- If `v1.3.0` is defective:
  1. Publish a **new higher SemVer release** `v1.4.0` compiled from known-good code.
  2. Increment `sequence` monotonically.
  3. Add `{ "version": "1.3.0", "reason": "...", "revokedAt": "..." }` to `revocations`.
  4. Sign and attach `vibesync-release-policy.json` to the `v1.4.0` release.
- Devices already offline before publication cannot learn about the revocation until they receive newer verified signed policy.

## Key Rotation (`AC-140`)
`KeyRotation` records in `ReleasePolicy` carry `newKeyId`, base64 `newPublicKey`, `effectiveAt`, `expiresAt`, and a signature from the **previous** trusted key over:
`rotate:<newKeyId>:<newPublicKey>:<effectiveAt>:<expiresAt>`.

## Cache Isolation (`FR-228`, `NFR-067`)
- Update metadata cache: `%LOCALAPPDATA%\VibeSync\updates\` (`policy.json`, `state.json`).
- Movie compatibility cache: `%LOCALAPPDATA%\VibeSync\compat\` (default `512 MiB`, unchanged).
- `ValidateSeparateDir` rejects identical or nested paths.

## Phase U2 — Windows Installer, Signing Workflow & Safe Updater Handoff

Implemented in Phase U2 (`FR-227..229`, `FR-232..233`, `NFR-068`, `AC-136..137`):

- **Installer packaging (`scripts/windows/VibeSync.iss`, Inno Setup 6)**:
  - Per-user default install (`PrivilegesRequired=lowest`, `PrivilegesRequiredOverridesAllowed=dialog`), never bypassing Windows UAC.
  - Stable `AppId` for in-place upgrades preserving `%LOCALAPPDATA%\VibeSync\` movie caches and user preferences.
  - WebView2 runtime prerequisite check, optional System A helper consent disclosure task, normal uninstall (`unins000.exe`), and FFmpeg LGPL redistribution notice link (`DOCUMENTATION/MILESTONE_3D_2B.md`).
- **Build script (`scripts/build-installer.ps1`)**:
  - Builds `VibeSync.exe` and the internal detached helper `vibesync-updater.exe` with `-ldflags` version, policy sequence, and offline-supplied Ed25519 public-key map injection (`version.EmbeddedPublicKeys`).
  - Refuses private key files inside the repository, supports optional Authenticode signing (`signtool.exe` when `-Sign` and `VIBESYNC_SIGN_PFX_PATH` / `VIBESYNC_SIGN_PFX_PASSWORD` are set), compiles the Inno Setup installer, and emits `SHA256SUMS.txt`.
- **Offline signing tool (`backend/cmd/vibesync-sign`)**:
  - Generates Ed25519 keypairs strictly outside the repository and signs `vibesync-release-policy.json` with `-asset` SHA-256/size verification and self-verification.
- **Separated trust layers**:
  1. **Ed25519 policy signature**: proves publisher authorization of version, sequence, URL, SHA-256, size, and revocations.
  2. **SHA-256 + exact byte size**: enforced on download staging and re-verified right before launch (TOCTOU protection).
  3. **Windows Authenticode (optional until EV/OV cert provisioned)**: checked via `VerifyAuthenticode` (`Get-AuthenticodeSignature -LiteralPath $env:VS_CHECK_PATH`, no shell interpolation).
- **Safe detached handoff (`backend/cmd/vibesync-updater`)**:
  - `VibeSync.exe` copies `vibesync-updater.exe` to `<updateCache>\helper\vibesync-updater-<pid>.exe` so Inno Setup can safely overwrite the installed helper binary without a file lock; old copies are cleaned on startup.
  - The helper re-validates `handoff.json`, installer size/SHA-256/optional Authenticode, waits for `ParentPID` exit (`WaitForPIDExit`), runs Inno Setup with fixed safe arguments (`/SILENT /NORESTART /CLOSEAPPLICATIONS /RESTARTAPPLICATIONS=no /DIR=...`), probes `VibeSync.exe -version-json`, writes `install-result.json`, cleans up the staged `.exe` and handoff JSON, and restarts `VibeSync.exe` (unless `-no-restart`).
- **Active movie protection**:
  - When a room or movie is active, the desktop UI shows **"Update available — Install After Movie"**, permits background download/staging, never stops playback automatically, and `POST /api/update/install` / `POST /api/desktop/update/install` returns `409 Conflict` unless explicitly confirmed with `{"confirmShutdown": true}`.
- **Protected GitHub Actions workflow (`.github/workflows/release.yml`)**:
  - Never runs on ordinary branch pushes; requires `workflow_dispatch` with `confirm_release=PUBLISH_DRAFT` or a `v*.*.*` tag.
  - Fails closed if `VIBESYNC_ED25519_KEY_B64`, `VIBESYNC_ED25519_KEY_ID`, or `VIBESYNC_PUBKEYS_JSON` secrets are missing.
  - Always uploads `draft: true` releases for human review before publication. Optional Authenticode secrets: `VIBESYNC_SIGN_PFX_B64`, `VIBESYNC_SIGN_PFX_PASSWORD`.
- **Mandatory same-version room blocking**: remains disabled (`MandatoryBlockEnabled = false`) until production signing keys and two-machine physical LAN tests pass.

## Phase U3 — Offline LAN Update Mesh & Version Convergence

Implemented in Phase U3 (`FR-224..226`, `FR-228..230`, `FR-234`, `AC-129..131`, `AC-135`, `AC-138`):

- **U2 Audit Fix — Mandatory System A Consent (`scripts/windows/VibeSync.iss`)**:
  - SRS v2.7.3 requires a mandatory one-time System A automatic-movie-helper agreement before Windows installation proceeds.
  - Replaced the optional `[Tasks]` checkbox with a mandatory `CreateInputOptionPage` defaulting to **Decline**; declining cancels installation and reminds the user that browser viewing remains available.
  - Silent upgrades proceed only when prior consent exists (`HKCU\Software\VibeSync\SystemAConsent=1`) or explicit `/ACCEPTSYSTEMA=1` is passed for automated test installs. Unconsented clean silent installs are rejected.
- **Separate bounded package cache (`backend/internal/updater/packages.go`)**:
  - Stored at `<updateDir>\packages\` (default `256 MiB` limit), strictly isolated from the `512 MiB` movie compatibility cache.
  - Verified installers acquired from GitHub or LAN peers are retained after installation (`RetainStaged = true`) for offline peer sharing.
  - Known revoked versions are purged automatically when newer signed policies arrive (`purgeRevoked`) and are never advertised or served.
- **Authenticated LAN transfer (`backend/internal/updater/lan.go`, `backend/internal/server/update.go`, `backend/internal/discovery/discovery.go`)**:
  - `POST /api/update/peer/session`: issues a short-lived (15 min), bounded (max 64 in RAM), update-only bearer token to eligible Windows LAN peers presenting either a matching active room code or an active admitted room member token. This token grants zero room, movie, chat, voice, or host access.
  - `GET /api/update/peer/advert`: returns signed policy envelope + non-revoked cached package metadata (app version, policy sequence, package ID, platform, arch, SHA-256, size).
  - `GET /api/update/peer/package/{pkgId}`: serves verified installer chunks via HTTP `Range` (`206 Partial Content`, `ETag`, `If-Range`), capped at 2 concurrent downloads and `4 MiB/s` (`~32 Mbps`) so movie HLS and WebRTC traffic never starve.
  - Receivers perform resumable `1 MiB` chunk transfers with retries, cancellation, and independent Ed25519 + anti-rollback + non-revocation + platform/arch + exact size/SHA-256 + optional Authenticode verification before promoting to `packages\`.
  - UDP discovery adds a non-secret `update-probe` / `update-reply` exchange (instance ID and port only — zero room codes or tokens).
- **Version convergence & test-only enforcement gate**:
  - `POST /api/join` evaluates `JoinClientInfo` only when `client == "desktop"`; browser and mobile guests are always exempt (`AC-138`).
  - Host never downgrades and never accepts unapproved higher versions absent from signed policy.
  - Offline devices sharing the same last-known approved version continue playing normally.
  - Mandatory blocking (`HTTP 426 Upgrade Required` with optional LAN `updateOffer`) remains **OFF by default** in production and is gated behind the test-only `-enforce-update-version` flag (only active when `testMode == "true"`) until production signing keys and physical two-PC tests complete.

## Phase U4 — Before-Room Pairing, Host Enforcement & Production Readiness

Implemented in Phase U4:

- **Before-room discovery & explicit pairing (`backend/internal/updater/pairing.go`)**:
  - `GET /api/update/peer/manifest` (private LAN IPv4 / loopback only, rate-limited) shares **only** non-secret signed policy metadata so peers can inspect publisher-signed update info **before** joining any room (never exposes room codes, participant names, or installer bytes).
  - `POST /api/update/pair/request` registers a bounded request (max 8 pending, 2-minute TTL, `pair` rate limit 10/min) displaying a matching 6-digit verification code on both PCs.
  - `GET /api/update/pair/pending` and `POST /api/update/pair/decide` require the local host owner/desktop session (`403` from LAN). Approving mints a short-lived (15 min), read-only, **IP-bound** update-only `peerToken`.
  - `GET /api/update/pair/status` requires both the original requesting TCP IP and the matching 256-bit `requestSecret`.
  - **Identity note**: client-reported `client: "desktop"` / `platform: "windows"` fields are **not** cryptographic proof of native binary identity; security relies on IP-bound pairing tokens, explicit local confirmation, Ed25519 publisher signatures, SHA-256 package digests, and optional Authenticode.
- **IP-bound peer tokens**: `IssuePeerSessionForIP` / `ValidPeerTokenForIP` bind every update-transfer token (whether minted by pairing or room-join mismatch) to the requester's TCP source IP.
- **Both-sides version check (`POST /api/create` and `POST /api/join`)**:
  - `EvaluateHostCreateCompatibility()` mirrors `EvaluateJoinCompatibility()` on room creation (still gated behind the test-only `-enforce-update-version` flag in test builds; **OFF by default in production**).
- **Active-transfer pinning (`backend/internal/updater/packages.go`)**:
  - `OpenPackageForPeer` holds a pin refcount so `evictForSpace` never deletes an installer mid-transfer, and `purgeRevoked` hides/blocks revoked packages immediately while deferring file deletion until the last active reader finishes.
- **Production release setup & offline root key workflow**:
  - **Chosen architecture: Offline Root Key** — no Ed25519 publisher private key is ever stored in the repository or GitHub Actions secrets.
    1. CI ([release.yml](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/.github/workflows/release.yml), `workflow_dispatch` with `confirm_release=BUILD_DRAFT`) embeds **only** `VIBESYNC_PUBKEYS_JSON` (public keys only), builds `VibeSync-Setup-<ver>-windows-amd64.exe`, generates `SHA256SUMS.txt` and `unsigned-release-policy.json`, and uploads a **DRAFT** GitHub Release.
    2. Maintainer downloads the draft release assets locally and signs offline via [Sign-DraftRelease.ps1](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/scripts/release/Sign-DraftRelease.ps1) (verifies `SHA256SUMS.txt` first, signs using the local private key outside the repo, and re-verifies with `vibesync-sign -verify` against the public key map).
    3. Maintainer uploads **only** `vibesync-release-policy.json` to the draft release.
    4. Maintainer runs [verify-release-policy.yml](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/.github/workflows/verify-release-policy.yml) to confirm every asset matches the signed policy and `SHA256SUMS.txt`.
    5. Maintainer reviews and explicitly clicks **Publish release** on GitHub.
  - **One-time offline key setup**: run [Init-OfflineSigningKey.ps1](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/scripts/release/Init-OfflineSigningKey.ps1) (`-KeyId root-2026-1`). Stores keys outside the repo with user-only ACL (`icacls`) and never prints private key contents.
  - **Key & artifact handling matrix**:
    | File | Backup Offline? | Safe to Share / Upload? | Never Do |
    |---|---|---|---|
    | `*.priv.b64` (Ed25519 private key) | **YES** (encrypted USB / vault) | **NO — NEVER** | Never commit, email, paste, or store in GitHub Actions secrets |
    | `*.pubkeys.json` (public key map) | Keep copy | **YES** (embed in `VIBESYNC_PUBKEYS_JSON`) | Never substitute test keys into production builds |
    | `vibesync-release-policy.json` | Optional | **YES** (upload to GitHub Draft Release) | Never edit manually after signing |
    | `SHA256SUMS.txt` / installer `.exe` | Optional | **YES** (Draft/Published Release) | Never re-upload unsigned/unverified binaries |
    | Authenticode `.pfx` + password | **YES** (offline vault) | Optional CI `release` env secret only | Never commit to Git |
  - **Controlled Draft Online Update Test Plan (`0.1.0 -> 0.1.1`, isolated test-only key)**:
    1. Generate a temporary test-only keypair (`Init-OfflineSigningKey.ps1 -KeyId test-2026-1 -VaultDir "$env:TEMP\vs-test-vault"`). Do **not** register test keys as production trust.
    2. Build `0.1.0` locally embedding `test-2026-1.pubkeys.json`, install it in an isolated folder (e.g. `C:\VibeSyncTest`) with `HKCU\Software\VibeSync` backup, and note a test preference marker.
    3. Trigger a `beta` / draft release run of `0.1.1` (using a test repository or isolated branch/channel config) embedding the same `test-2026-1.pubkeys.json`.
    4. Download the draft assets, run `Sign-DraftRelease.ps1`, upload `vibesync-release-policy.json`, run `verify-release-policy.yml`, and publish only as a **prerelease/test** release on the test target.
    5. Launch installed `0.1.0`, open **Settings → App updates**, click **Check for Updates** → confirm `0.1.1` is detected with verified signature.
    6. Click **Update Now** → confirm download progress, SHA-256 verification, and staging.
    7. Click **Install & Restart** → confirm `0.1.0` exits, detached `vibesync-updater.exe` installs `0.1.1`, probes `-version-json == 0.1.1`, preserves user settings/caches, retains the verified `0.1.1` package, and relaunches `0.1.1` automatically.
    8. Delete test-only keys and test prerelease after verification.
  - Local isolated release validation (no GitHub access needed): [Run-LocalReleaseValidation.ps1](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/scripts/test-release/Run-LocalReleaseValidation.ps1).
  - See [U4_LAN_AND_VM_TEST_PLAN.md](file:///c:/Users/Divyanshu%20Kumar/Documents/coding/VibeSync/DOCUMENTATION/U4_LAN_AND_VM_TEST_PLAN.md) for the reproducible two-PC offline Wi-Fi and clean-Windows VM checklists.

## Remaining Phases Roadmap (SRS v2.7.3 Section 11.5)

### Phase 2 (U2) — Real Windows Signed Installer & Bootstrapper
- Requirements: `FR-227`, `FR-228`, `FR-229`, `FR-232`, `FR-233`, `NFR-068`, `AC-136`, `AC-137`.
- Deliverables: reproducible Windows installer packaging, code signing, GitHub Release CI workflow (using protected secrets — never in repo), verified HTTPS download/staging, dedicated updater/bootstrapper executable implementing `InstallerHandoff` (safe exit, elevation handling, disk-space check, restart, post-install health check, `Install After Movie`).

### Phase 3 (U3) — Authenticated LAN Update Mesh & Mandatory Same-Version Room Gate
- Requirements: `FR-224`, `FR-225`, `FR-226`, `FR-230`, `FR-234`, `AC-129`, `AC-130`, `AC-131`, `AC-135`, `AC-138`.
- Deliverables: separate bounded verified-installer cache, authenticated LAN peer advertisement + chunked installer transfer, receiver-side Ed25519 + SHA-256 + Authenticode verification, enabling `MandatoryBlockEnabled = true` for **new** native Windows rooms once U2 recovery is proven (keeping browser guests installer-free and active movies uninterrupted).

### Phase 4 (U4) — Revocations, Rotation & Adversarial Physical Testing
- Requirements: `FR-231`, `FR-234`, `NFR-066`, `AC-132`, `AC-133`, `AC-134`, `AC-139`, `AC-140`.
- Deliverables: two-Windows-machine offline upgrade/revocation/forward-rollback drills, key-rotation drill, spoofed LAN peer/MITM/disk-full/crash fault injection, 2–3-hour movie endurance regression, FFmpeg LGPL notices check.
