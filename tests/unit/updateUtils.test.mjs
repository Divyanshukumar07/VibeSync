import test from 'node:test'
import assert from 'node:assert/strict'
import {
  describeUpdateActions,
  describeUpdateState,
  formatSourceLabel,
  formatStageProgress,
  formatUpdateSize,
  shouldRenderDesktopUpdateUI,
  shouldShowUpdateBanner,
} from '../../frontend/src/updateUtils.ts'

const base = {
  installed: {
    appVersion: '0.1.0',
    policySequence: 0,
    channel: 'stable',
    platform: 'windows',
    arch: 'amd64',
    protocolVersion: 'vibesync/1',
    minCompatibleProtocol: 'vibesync/1',
  },
  source: 'none',
  policySequence: 0,
  policyVerified: false,
  fresh: false,
  installedRevoked: false,
  installerEnabled: false,
  mandatoryBlockEnabled: false,
  roomGateNote: 'Phase 2',
}

test('browser-only guests never render desktop Windows update UI', () => {
  assert.equal(shouldRenderDesktopUpdateUI(false), false)
  assert.equal(shouldRenderDesktopUpdateUI(true), true)
})

test('banner shows only for update-available (undismissed) or revoked builds', () => {
  assert.equal(shouldShowUpdateBanner(undefined, ''), false)
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'offline' }, ''), false)
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'up-to-date', fresh: true }, ''), false)
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'no-releases' }, ''), false)
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'unconfigured' }, ''), false)
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'update-available', targetVersion: '1.4.0' }, ''), true)
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'update-available', targetVersion: '1.4.0' }, '1.4.0'), false)
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'revoked', targetVersion: '1.4.0' }, '1.4.0'), true)
})

test('describeUpdateState reports honest status messages and active-movie deferral', () => {
  assert.equal(describeUpdateState({ ...base, state: 'up-to-date', fresh: true }).tone, 'ok')
  assert.equal(describeUpdateState({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, sourceLabel: 'GitHub Releases', installerEnabled: true }).tone, 'info')
  assert.equal(describeUpdateState({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, activeRoom: true }).headline, 'Update available — Install After Movie')
  assert.equal(describeUpdateState({ ...base, state: 'revoked', targetVersion: '1.4.0', revocationReason: 'Bug' }).tone, 'error')
  assert.match(describeUpdateState({ ...base, state: 'revoked', targetVersion: '1.4.0', activeMovie: true }).headline, /Install After Movie/)
  assert.equal(describeUpdateState({ ...base, state: 'invalid-policy', error: 'bad sig' }).tone, 'error')
  assert.match(describeUpdateState({ ...base, state: 'offline' }).headline, /Offline/)
  assert.match(describeUpdateState({ ...base, state: 'no-releases' }).headline, /No published releases/)
  assert.match(describeUpdateState({ ...base, state: 'unconfigured' }).headline, /not configured/)
})

test('describeUpdateActions enforces download, cancel, retry, and active-movie deferral', () => {
  assert.deepEqual(
    describeUpdateActions({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, installerEnabled: true, stageState: 'none' }),
    { canStage: true, canCancel: false, canInstallNow: false, deferForActiveRoom: false, primaryLabel: 'Update Now' },
  )
  assert.equal(
    describeUpdateActions({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, installerEnabled: true, stageState: 'downloading' }).canCancel,
    true,
  )
  assert.equal(
    describeUpdateActions({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, installerEnabled: true, stageState: 'failed' }).primaryLabel,
    'Retry Download',
  )
  assert.deepEqual(
    describeUpdateActions({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, installerEnabled: true, stageState: 'staged', activeRoom: false }),
    { canStage: false, canCancel: false, canInstallNow: true, deferForActiveRoom: false, primaryLabel: 'Install & Restart' },
  )
  assert.deepEqual(
    describeUpdateActions({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, installerEnabled: true, stageState: 'staged', activeRoom: true }),
    { canStage: false, canCancel: false, canInstallNow: false, deferForActiveRoom: true, primaryLabel: 'Install After Movie' },
  )
  assert.equal(
    describeUpdateActions({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: false, installerEnabled: true, stageState: 'none' }).canStage,
    false,
  )
})

test('formatUpdateSize and formatStageProgress handle missing and MiB values', () => {
  assert.equal(formatUpdateSize(undefined), '')
  assert.equal(formatUpdateSize(0), '')
  assert.equal(formatUpdateSize(5 * 1024 * 1024), '5.0 MiB')
  assert.equal(formatUpdateSize(42 * 1024 * 1024), '42 MiB')
  assert.deepEqual(formatStageProgress(5 * 1024 * 1024, 10 * 1024 * 1024), { percent: 50, label: '5.0 MiB / 10 MiB (50%)' })
  assert.deepEqual(formatStageProgress(20 * 1024 * 1024, 10 * 1024 * 1024), { percent: 100, label: '20 MiB / 10 MiB (100%)' })
})

test('formatSourceLabel and versionMismatch banner handle LAN update states', () => {
  assert.equal(formatSourceLabel({ source: 'lan' }), 'LAN peer')
  assert.equal(formatSourceLabel({ source: 'lan', sourceLabel: 'LAN peer (Host PC)' }), 'LAN peer (Host PC)')
  assert.equal(formatSourceLabel({ source: 'github' }), 'GitHub Releases')
  assert.equal(shouldShowUpdateBanner({ ...base, state: 'offline', versionMismatch: 'Update required to v1.4.0' }, ''), true)
})
