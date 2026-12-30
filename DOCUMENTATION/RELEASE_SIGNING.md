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
