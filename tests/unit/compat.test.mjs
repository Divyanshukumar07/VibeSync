import assert from 'node:assert/strict'
import { test } from 'node:test'
import { chooseHlsEngine, compatPlaylistUrl, leadingBufferGapTarget, PROGRAM_DATE_EPOCH_MS, shouldUseCompat, sourceBaseFromFragment, toLocalTime, toSourceTime } from '../../frontend/src/compat.ts'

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

test('leadingBufferGapTarget snaps small B-frame/AAC-priming seek gaps without jumping large holes', () => {
  const mkRanges = pairs => ({
    length: pairs.length,
    start: i => pairs[i][0],
    end: i => pairs[i][1],
  })
  // Exact Adbhut regression: ct=4.000 while buffered starts at 4.058 (audio) and video I-frame at 4.080.
  const gapSnap = leadingBufferGapTarget(4.0, mkRanges([[4.058, 20.058]]))
  assert(gapSnap !== null && Math.abs(gapSnap - 4.088) < 1e-9)
  // Audio-only leading edge nudge when explicitly requested while stuck at readyState < 2.
  const edgeSnap = leadingBufferGapTarget(4.063, mkRanges([[4.058, 20.058]]), 0.5, true)
  assert(edgeSnap !== null && Math.abs(edgeSnap - 4.103) < 1e-9)
  // Without explicit nudge, already inside buffered range -> null (no redundant seek).
  assert.equal(leadingBufferGapTarget(4.058, mkRanges([[4.058, 20.058]])), null)
  assert.equal(leadingBufferGapTarget(10.0, mkRanges([[4.058, 20.058]]), 0.5, true), null)
  // Large gap (> 0.5s) ignored so missing segments wait honestly.
  assert.equal(leadingBufferGapTarget(4.0, mkRanges([[6.0, 12.0]])), null)
  // Empty ranges -> null.
  assert.equal(leadingBufferGapTarget(4.0, mkRanges([])), null)
  // Multiple ranges picks the closest valid leading range.
  const multi = leadingBufferGapTarget(10.0, mkRanges([[0, 5], [10.06, 14]]))
  assert(multi !== null && Math.abs(multi - 10.09) < 1e-9)
})
