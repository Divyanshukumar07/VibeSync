import test from 'node:test'
import assert from 'node:assert/strict'
import {
  describeUpdateState,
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
  roomGateNote: 'Phase 1',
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

test('describeUpdateState reports honest status messages and tones', () => {
  assert.equal(describeUpdateState({ ...base, state: 'up-to-date', fresh: true }).tone, 'ok')
  assert.equal(describeUpdateState({ ...base, state: 'update-available', targetVersion: '1.4.0', fresh: true, sourceLabel: 'GitHub Releases' }).tone, 'info')
  assert.equal(describeUpdateState({ ...base, state: 'revoked', targetVersion: '1.4.0', revocationReason: 'Bug' }).tone, 'error')
  assert.equal(describeUpdateState({ ...base, state: 'invalid-policy', error: 'bad sig' }).tone, 'error')
  assert.match(describeUpdateState({ ...base, state: 'offline' }).headline, /Offline/)
  assert.match(describeUpdateState({ ...base, state: 'no-releases' }).headline, /No published releases/)
  assert.match(describeUpdateState({ ...base, state: 'unconfigured' }).headline, /not configured/)
})

test('formatUpdateSize handles missing and MiB values', () => {
  assert.equal(formatUpdateSize(undefined), '')
  assert.equal(formatUpdateSize(0), '')
  assert.equal(formatUpdateSize(5 * 1024 * 1024), '5.0 MiB')
  assert.equal(formatUpdateSize(42 * 1024 * 1024), '42 MiB')
})
