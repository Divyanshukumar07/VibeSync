import assert from 'node:assert/strict'
import test from 'node:test'
import {
  defaultAudioTrack,
  findHlsAudioTrackIndex,
  personalTrack,
  formatAudioTrackOption,
  resolveEffectiveAudioTrack,
  shouldReloadMasterForPolicy,
  trackIdFromHlsUrl,
} from '../../frontend/src/audioTracks.ts'
import { shouldUseCompat } from '../../frontend/src/compat.ts'

const tracks = [
  { id: 'a0', index: 0, codec: 'eac3', language: 'eng', title: 'English', label: 'English', default: true },
  { id: 'a1', index: 1, codec: 'eac3', language: 'hin', title: 'Hindi', label: 'Hindi' },
  { id: 'a2', index: 2, codec: 'ac3', language: 'jpn', title: 'Japanese', label: 'Japanese' },
]

test('defaultAudioTrack respects server defaultAudio and fallback flags', () => {
  assert.equal(defaultAudioTrack(tracks, 1)?.id, 'a1')
  assert.equal(defaultAudioTrack(tracks, undefined)?.id, 'a0')
  assert.equal(defaultAudioTrack(tracks, 99)?.id, 'a0')
  assert.equal(defaultAudioTrack([], 0), undefined)
})

test('only an explicit current-movie choice after the last lock can override the default', () => {
  const choice = { movieId: 'movie', lock: 1, id: 'a2' }
  for (const allowed of ['audio-only', 'enable-both']) {
    assert.equal(personalTrack(choice, 'movie', 1, tracks, allowed), 'a2')
    assert.equal(personalTrack(choice, 'replacement', 1, tracks, allowed), '')
    assert.equal(personalTrack(choice, 'movie', 1, tracks.slice(0, 2), allowed), '')
    for (const locked of ['disable-both', 'subtitles-only']) {
      assert.equal(personalTrack(choice, 'movie', 1, tracks, locked), '')
      // The client may have been offline through the lock and unlock.
      const old = personalTrack(choice, 'movie', 2, tracks, allowed)
      assert.equal(old, '')
      assert.equal(resolveEffectiveAudioTrack(tracks, 1, old, allowed).effectiveTrackId, 'a1')
      assert.equal(personalTrack({ ...choice, lock: 2 }, 'movie', 2, tracks, allowed), 'a2')
    }
  }
})

test('resolveEffectiveAudioTrack enforces host permission and current room default', () => {
  assert.deepEqual(resolveEffectiveAudioTrack(tracks, 0, 'a1', 'subtitles-only'), {
    allowed: false,
    effectiveTrackId: 'a0',
    effectiveIndex: 0,
    label: 'English',
  })
  assert.deepEqual(resolveEffectiveAudioTrack(tracks, 0, 'a1', 'disable-both'), {
    allowed: false,
    effectiveTrackId: 'a0',
    effectiveIndex: 0,
    label: 'English',
  })
  assert.deepEqual(resolveEffectiveAudioTrack(tracks, 0, 'a1', 'audio-only'), {
    allowed: true,
    effectiveTrackId: 'a1',
    effectiveIndex: 1,
    label: 'Hindi',
  })
  assert.deepEqual(resolveEffectiveAudioTrack(tracks, 0, 'a2', 'enable-both'), {
    allowed: true,
    effectiveTrackId: 'a2',
    effectiveIndex: 2,
    label: 'Japanese',
  })
  // Unknown track ID safely falls back to default.
  assert.equal(resolveEffectiveAudioTrack(tracks, 0, 'a7', 'enable-both').effectiveTrackId, 'a0')
})

test('trackIdFromHlsUrl and findHlsAudioTrackIndex match by URL first for duplicate labels', () => {
  assert.equal(trackIdFromHlsUrl('/api/movie/abc/compat/g1/a2.m3u8?viewer=v1'), 'a2')
  assert.equal(trackIdFromHlsUrl('a0.m3u8'), 'a0')
  assert.equal(trackIdFromHlsUrl('video.m3u8'), '')

  const hlsTracks = [
    { id: 0, name: 'English', url: '/api/movie/m/compat/g1/a0.m3u8?viewer=u1' },
    { id: 1, name: 'English', url: '/api/movie/m/compat/g1/a1.m3u8?viewer=u1' },
    { id: 2, name: 'Track 3 (Unknown)', url: '/api/movie/m/compat/g1/a2.m3u8?viewer=u1' },
  ]
  assert.equal(findHlsAudioTrackIndex(hlsTracks, 'a1', 'English'), 1)
  assert.equal(findHlsAudioTrackIndex(hlsTracks, 'a2', 'Track 3 (Unknown)'), 2)
  assert.equal(findHlsAudioTrackIndex([{ id: 0, name: 'Hindi' }], 'a1', 'Hindi'), 0)
  assert.equal(findHlsAudioTrackIndex(hlsTracks, 'a5', 'Missing'), -1)
  assert.equal(findHlsAudioTrackIndex(hlsTracks, 'a5', 'English'), -1)
})

test('formatAudioTrackOption and shouldReloadMasterForPolicy behave predictably', () => {
  assert.equal(formatAudioTrackOption(tracks[1]), 'Hindi')
  assert.equal(formatAudioTrackOption({ id: 'a0', index: 0, codec: 'aac', label: '' }), 'Audio Track 1 · AAC')
  assert.equal(shouldReloadMasterForPolicy(false, true, true), true)
  assert.equal(shouldReloadMasterForPolicy(true, false, true), true)
  assert.equal(shouldReloadMasterForPolicy(false, false, true), false)
  assert.equal(shouldReloadMasterForPolicy(false, true, false), false)
})

test('shouldUseCompat enables shared-video HLS for multi-audio movies even when track 0 is direct-playable', () => {
  const multiCompat = { available: true, generation: 1, multiAudio: true, defaultAudio: 0, audioTracks: tracks }
  assert.equal(shouldUseCompat(multiCompat, 'direct', 'initial'), true)
  assert.equal(shouldUseCompat(multiCompat, 'direct', 'decoded'), true)
  assert.equal(shouldUseCompat({ available: false, multiAudio: true, audioTracks: tracks }, 'direct', 'initial'), false)
  assert.equal(shouldUseCompat({ available: true, generation: 1 }, 'direct', 'initial'), false)
})
