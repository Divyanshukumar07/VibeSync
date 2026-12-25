import assert from 'node:assert/strict'
import test from 'node:test'
import {
  DEFAULT_MEDIA_PERMISSIONS,
  MEDIA_PERMISSION_OPTIONS,
  canSelectAlternateAudio,
  canSelectSubtitles,
  mediaPermissionLabel,
  normalizeMediaPermissions,
  resolveSubtitleDisplay,
} from '../../frontend/src/mediaPermissions.ts'

test('media permissions expose exactly four SRS v2.7 modes defaulting to subtitles-only', () => {
  assert.equal(DEFAULT_MEDIA_PERMISSIONS, 'subtitles-only')
  assert.deepEqual(
    MEDIA_PERMISSION_OPTIONS.map(o => [o.value, o.label]),
    [
      ['disable-both', 'Disable Both'],
      ['audio-only', 'Different Audio Only'],
      ['subtitles-only', 'Subtitles Only'],
      ['enable-both', 'Enable Both'],
    ],
  )
  assert.equal(normalizeMediaPermissions(undefined), 'subtitles-only')
  assert.equal(normalizeMediaPermissions('bogus'), 'subtitles-only')
  assert.equal(mediaPermissionLabel('disable-both'), 'Disable Both')
  assert.equal(mediaPermissionLabel('audio-only'), 'Different Audio Only')
  assert.equal(mediaPermissionLabel('subtitles-only'), 'Subtitles Only')
  assert.equal(mediaPermissionLabel('enable-both'), 'Enable Both')
})

test('audio and subtitle capability helpers match each mode exactly', () => {
  assert.deepEqual(
    ['disable-both', 'audio-only', 'subtitles-only', 'enable-both'].map(m => [m, canSelectAlternateAudio(m), canSelectSubtitles(m)]),
    [
      ['disable-both', false, false],
      ['audio-only', true, false],
      ['subtitles-only', false, true],
      ['enable-both', true, true],
    ],
  )
})

test('resolveSubtitleDisplay suspends display while disabled without losing saved preference', () => {
  assert.deepEqual(resolveSubtitleDisplay('emb:0', 'subtitles-only'), { allowed: true, effectiveSelection: 'emb:0' })
  assert.deepEqual(resolveSubtitleDisplay('emb:0', 'disable-both'), { allowed: false, effectiveSelection: 'off' })
  assert.deepEqual(resolveSubtitleDisplay('local', 'audio-only'), { allowed: false, effectiveSelection: 'off' })
  assert.deepEqual(resolveSubtitleDisplay('emb:0', 'enable-both'), { allowed: true, effectiveSelection: 'emb:0' })
})
