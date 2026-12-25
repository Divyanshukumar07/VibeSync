# VibeSync Centralized Test Suite (`tests/`)

All new and reusable test assets are organized here so tests are easy to discover and run.

## Directory Layout

- `tests/unit/` — Pure frontend helper unit tests (`*.test.mjs`, moved from `frontend/src/`).
- `tests/integration/` — Cross-component/API integration tests outside Go packages.
- `tests/e2e/` — Browser/WebView2 E2E tests (moved from `scripts/*-test.cjs` with shims left in `scripts/`, plus milestone `verify_*.cjs` scripts copied from scratch).
- `tests/stress/` — High-bitrate, cache-pressure, multi-viewer, and Stage 6 vertical-slice stress runners.
- `tests/fixtures/` — Deterministic FFmpeg fixture generator (`generate_high_bitrate.ps1`). Generated `.mkv`/`.mp4` media stays in `.tools/stress/` (gitignored).
- `tests/helpers/` — Reusable test utilities (`win-dialog.cjs`, `run-stress.ps1`).
- `tests/reports/` — Report template and baseline notes. Screenshots under `tests/reports/shots/` are gitignored.

## In-Package Go Tests (Kept Intentionally)

Go `*_test.go` files stay beside their packages to preserve `go test ./...` and access unexported helpers without compiler hacks:
- `backend/desktop/{app_test.go, movie_test.go}`
- `backend/internal/compat/{cache_test.go, compat_test.go, stress_stage6_test.go}` (`stress_stage6_test.go` requires `VIBESYNC_STRESS=1`)
- `backend/internal/discovery/discovery_test.go`
- `backend/internal/logs/logs_test.go`
- `backend/internal/room/{chat_test.go, events_test.go, mkv_test.go, mp4_test.go, store_test.go, sync_test.go, voice_test.go}`
- `backend/internal/server/{chat_test.go, compat_test.go, device_test.go, http_test.go, limits_test.go, movie_test.go, security_test.go, stress_multiviewer_test.go, sync_test.go, voice_test.go}` (`stress_multiviewer_test.go` requires `VIBESYNC_STRESS=1`)

## Common Commands

```powershell
# Frontend unit tests
npm.cmd --prefix frontend test

# Full Go vet + race tests (+ optional -RunFrontend / -All / -Stress)
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\test.ps1 -Race -All

# High-bitrate Stage 6 stress workflow
powershell -NoProfile -ExecutionPolicy Bypass -File tests\helpers\run-stress.ps1 -GenerateFixtures -GoStress -BrowserStress -CleanupFixtures

# Legacy commands remain supported via thin shims in scripts/
node scripts/stability-test.cjs edges
node scripts/voice-test.cjs
```
