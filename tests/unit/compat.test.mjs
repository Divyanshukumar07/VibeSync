import assert from 'node:assert/strict'
import { test } from 'node:test'
import { chooseHlsEngine, compatPlaylistUrl, PROGRAM_DATE_EPOCH_MS, shouldUseCompat, sourceBaseFromFragment, toLocalTime, toSourceTime } from '../../frontend/src/compat.ts'

test('sourceBaseFromFragment derives source origin and falls back cleanly without PDT', () => {
  assert.equal(sourceBaseFromFragment(8, PROGRAM_DATE_EPOCH_MS + 8000, 99), 0)
  assert.equal(sourceBaseFromFragment(0, PROGRAM_DATE_EPOCH_MS + 25968, 0), 25.968)
  assert.equal(sourceBaseFromFragment(2, '2020-01-01T00:05:02.000Z', 10), 300)
  assert.equal(sourceBaseFromFragment(0, null, 300.005), 300.005)
  assert.equal(sourceBaseFromFragment(undefined, PROGRAM_DATE_EPOCH_MS + 5000, 120), 120)
  assert.equal(sourceBaseFromFragment(0, 'invalid-date', 42), 42)
})

test('chooseHlsEngine prefers hls.js over maybe native HLS and falls back cleanly', () => {
  assert.equal(chooseHlsEngine(true, true), 'hls.js')
  assert.equal(chooseHlsEngine(true, false), 'hls.js')
  assert.equal(chooseHlsEngine(false, true), 'native')
  assert.equal(chooseHlsEngine(false, false), 'none')
})

test('compatPlaylistUrl targets host or desktop proxy with optional non-secret viewer', () => {
  assert.equal(compatPlaylistUrl('abc123', 2), '/api/movie/abc123/compat/g2/index.m3u8')
  assert.equal(compatPlaylistUrl('abc123', 3, 'v1'), '/api/movie/abc123/compat/g3/index.m3u8?viewer=v1')
  assert.equal(compatPlaylistUrl('abc123', 4, undefined, true), '/api/desktop/movie/abc123/compat/g4/index.m3u8')
})

test('source/local timestamp mapping preserves distant seek offsets', () => {
  assert.equal(toSourceTime(1.5, 4500.005), 4501.505)
  assert.equal(toLocalTime(4501.505, 4500.005), 1.5)
  assert.equal(toLocalTime(10, 300), 0)
  assert.equal(toSourceTime(-2, 100), 100)
})

test('shouldUseCompat preserves direct playback unless audio needs compatibility', () => {
  const avail = { available: true, audioCodec: 'eac3', duration: 100, generation: 1, offset: 0 }
  const unavail = { available: false }
  assert.equal(shouldUseCompat(avail, 'direct', 'initial'), false)
  assert.equal(shouldUseCompat(avail, 'audio', 'decoded'), false)
  assert.equal(shouldUseCompat(avail, 'audio', 'initial'), true)
  assert.equal(shouldUseCompat(avail, 'unknown', 'missing-audio'), true)
  assert.equal(shouldUseCompat(unavail, 'audio', 'initial'), false)
  assert.equal(shouldUseCompat(undefined, 'audio', 'missing-audio'), false)
})
