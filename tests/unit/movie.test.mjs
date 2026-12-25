import test from 'node:test'
import assert from 'node:assert/strict'
import { inspectSupport, movieInfo, movieError, movieTime, newStopLock, stopAction } from '../../frontend/src/movie.ts'

test('MP4 labels reflect sample entries and never guess AAC for opaque mp4a', () => {
  assert.equal(movieInfo('video/mp4', ['V_avc1.640028','A_ec-3','S_wvtt']).summary, 'MP4 · H.264 · E-AC-3')
  assert.equal(movieInfo('video/mp4', ['V_avc1.42041f','A_mp4a.40.2']).audio, 'AAC')
  assert.match(movieInfo('video/mp4', ['V_hvc1','A_mp4a']).audio, /Unidentified/)
  assert.equal(movieInfo('video/mp4', ['V_avc1','A_ac-3','A_dtsh']).audio, 'AC-3 / DTS-HD')
})

test('the same Matroska tracks can direct play or need remux on different clients', () => {
  const tracks = ['V_MPEG4/ISO/AVC', 'A_AAC', 'S_TEXT/UTF8']
  const mp4Only = inspectSupport('video/matroska', tracks, mime => mime.startsWith('video/mp4'))
  assert.equal(mp4Only('initial'), 'remux')
  assert.equal(mp4Only('decoded'), 'direct')
  assert.equal(inspectSupport('video/matroska', tracks, () => true)('initial'), 'direct')
  assert.equal(inspectSupport('video/matroska', ['V_VP9','A_OPUS'], mime => mime.startsWith('video/webm'))('initial'), 'remux')
})

test('prefer audio-only fallback and accept an existing compatible alternate track', () => {
  const supports = mime => !/ec-3|ac-3|dts/.test(mime)
  for (const audio of ['A_EAC3','A_AC3','A_DTS','A_DTS/LOSSLESS','A_ec-3','A_ac-3','A_dtsc']) {
    const assess = inspectSupport('video/matroska', ['V_MPEG4/ISO/AVC', audio], supports)
    assert.equal(assess('initial'), 'audio')
    assert.equal(assess('missing-audio'), 'audio')
    assert.equal(assess('decoded'), 'direct')
  }
  assert.equal(inspectSupport('video/matroska', ['V_MPEG4/ISO/AVC','A_DTS','A_AAC'], supports)('initial'), 'direct')
  const optimistic = inspectSupport('video/mp4',['V_avc1.640028','A_ec-3'], mime => mime.includes('mp4'))
  assert.equal(optimistic('missing-audio'), 'audio')
})

test('MP42 needs video fallback on failure, ambiguous failure stays unknown', () => {
  const mp42 = inspectSupport('video/matroska',['V_MS/VFW/FOURCC/MP42','A_MPEG/L3'], () => false)
  assert.equal(mp42('missing-video'), 'video')
  assert.equal(mp42('decoded'), 'direct')
  assert.equal(inspectSupport('video/mp4',['V_unknown','A_mp4a'], () => false)('failed'), 'unknown')
  assert.equal(inspectSupport('video/mp4',['V_avc1.640028','A_ec-3'], () => false)('failed'), 'unknown')
})

test('MKV reports codecs, alternate audio and subtitle count without promising support', () => {
  assert.deepEqual(movieInfo('video/matroska', ['V_MPEG4/ISO/AVC','A_AAC','A_AAC','A_DTS','S_TEXT/UTF8']), {
    video: 'H.264', audio: 'AAC / DTS', subtitles: 1, summary: 'MKV · H.264 · AAC / DTS',
  })
  assert.match(movieInfo('video/matroska',['V_VP9','A_OPUS']).summary,/VP9 · Opus/)
  assert.match(movieInfo('video/matroska',['V_UNKNOWN']).summary,/V_UNKNOWN · No audio track/)
  assert.equal(movieInfo('video/mp4'), undefined)
})

test('stream errors are distinct from format and decoding failures', () => {
  assert.match(movieError(2,'MKV'),/connection/)
  assert.doesNotMatch(movieError(2,'MKV'),/codec/)
  assert.match(movieError(3,'MKV · HEVC · DTS'),/play MKV · HEVC · DTS/)
  assert.match(movieError(4),/Try another file/)
})

test('movie clock uses the total duration for both timestamps', () => {
  for (const [position, duration, text] of [
    [0, 1140, '0:00 / 19:00'], [59.9, 3599.999, '0:59 / 59:59'],
    [3599, 3600, '0:59:59 / 1:00:00'], [0, 6810, '0:00:00 / 1:53:30'],
    [2720, 6810, '0:45:20 / 1:53:30'], [4815.9, 6810, '1:20:15 / 1:53:30'],
    [3600, 9000, '1:00:00 / 2:30:00'], [Infinity, 9000, '0:00:00 / 2:30:00'],
  ]) assert.equal(movieTime(position, duration), text)
  for (const unknown of [undefined, NaN, Infinity, -1, 0]) {
    assert.equal(movieTime(NaN, unknown), '0:00 / –:––')
  }
})

test('unlocked stop requires confirmation, which expires at the five-minute boundary', () => {
  const start = newStopLock(100)
  const pending = stopAction(start, 'stop', 300099)
  assert.equal(pending.confirming, true)
  assert.equal(stopAction(pending, 'confirm', 300099), 'stop')
  assert.notEqual(stopAction(pending, 'confirm', 300100), 'stop')
  assert.deepEqual(stopAction(pending, 'cancel', 300099), start)
  assert.equal(stopAction(start, 'stop', 300100).armedUntil, 304100)
})

test('locked stop requires a second activation strictly inside four seconds', () => {
  const first = stopAction(newStopLock(0), 'stop', 300000)
  assert.equal(first.armedUntil, 304000)
  assert.equal(stopAction(first, 'stop', 303999), 'stop')
  const expired = stopAction(first, 'stop', 304000)
  assert.equal(expired.armedUntil, 308000)
  assert.notEqual(stopAction(expired, 'stop', 308100), 'stop')
  assert.equal(newStopLock(305000).armedUntil, 0)
})

test('manual lock and unlock keep the original automatic deadline and clear pending stops', () => {
  const start = newStopLock(0)
  const locked = stopAction(start, 'toggle', 1500)
  const armed = stopAction(locked, 'stop', 1600)
  assert.equal(armed.armedUntil, 5600)
  const unlocked = stopAction(armed, 'toggle', 1800)
  assert.deepEqual(unlocked, start)
  assert.equal(stopAction(unlocked, 'stop', 300000).armedUntil, 304000)
  assert.deepEqual(stopAction(unlocked, 'toggle', 301000), newStopLock(301000))
})
