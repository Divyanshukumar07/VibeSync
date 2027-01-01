import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  DEFAULT_MIC_GAIN,
  MAX_MIC_GAIN,
  MIC_GAIN_STORAGE_KEY,
  MIN_MIC_GAIN,
  bufferPendingIce,
  clampMicGain,
  formatMicGain,
  iceQueueKey,
  isAudioOutputSelectionSupported,
  isValidIceInit,
  isValidSdpInit,
  loadMicGain,
  micGainFactor,
  resolveAudioOutputFallback,
  saveMicGain,
  toggleSelectiveSpeaker,
  voiceErrorMessage,
} from '../../frontend/src/voiceUtils.ts'

test('toggleSelectiveSpeaker adds and removes exceptions immutably', () => {
  const initial = ['alice']
  const added = toggleSelectiveSpeaker(initial, 'bob')
  assert.deepEqual(initial, ['alice'])
  assert.deepEqual(added, ['alice', 'bob'])
  assert.deepEqual(toggleSelectiveSpeaker(added, 'alice'), ['bob'])
})

test('bufferPendingIce isolates directed roles and enforces cap', () => {
  const queue = new Map()
  const sendKey = iceQueueKey('alice', 'send')
  const recvKey = iceQueueKey('alice', 'recv')
  bufferPendingIce(queue, sendKey, { candidate: 'a' }, 2)
  bufferPendingIce(queue, sendKey, { candidate: 'b' }, 2)
  bufferPendingIce(queue, sendKey, { candidate: 'c' }, 2)
  bufferPendingIce(queue, recvKey, { candidate: 'r' }, 2)
  assert.deepEqual(queue.get(sendKey), [{ candidate: 'a' }, { candidate: 'b' }])
  assert.deepEqual(queue.get(recvKey), [{ candidate: 'r' }])
})

test('SDP and ICE validators reject malformed payloads', () => {
  assert.equal(isValidSdpInit({ type: 'offer', sdp: 'v=0' }), true)
  assert.equal(isValidSdpInit({ type: 'answer', sdp: 'v=0' }), true)
  assert.equal(isValidSdpInit({ type: 'answer', sdp: 'v=0', negotiation: 4 }), true)
  assert.equal(isValidSdpInit({ type: 'answer', sdp: 'v=0', negotiation: 'bad' }), false)
  assert.equal(isValidSdpInit({ type: 'offer', sdp: '' }), false)
  assert.equal(isValidSdpInit({ type: 'bogus', sdp: 'v=0' }), false)
  assert.equal(isValidIceInit({ candidate: 'candidate:1 1 udp' }), true)
  assert.equal(isValidIceInit({ candidate: 123 }), false)
  assert.equal(isValidIceInit(null), false)
})

test('voiceErrorMessage reports honest insecure-context and permission denial text', () => {
  assert.match(voiceErrorMessage(null, false), /HTTPS/i)
  const denied = new Error('denied')
  denied.name = 'NotAllowedError'
  assert.match(voiceErrorMessage(denied, true), /permission denied/i)
  const missing = new Error('missing')
  missing.name = 'NotFoundError'
  assert.match(voiceErrorMessage(missing, true), /No microphone/i)
})

test('FR-101 audio output selection checks secure context, setSinkId, and enumerateDevices', () => {
  assert.equal(isAudioOutputSelectionSupported(true, true, true), true)
  assert.equal(isAudioOutputSelectionSupported(false, true, true), false)
  assert.equal(isAudioOutputSelectionSupported(true, false, true), false)
  assert.equal(isAudioOutputSelectionSupported(true, true, false), false)
})

test('FR-101 resolveAudioOutputFallback preserves valid output and reverts on unplug', () => {
  const outputs = [{ deviceId: 'default' }, { deviceId: 'headphones-1' }]
  assert.deepEqual(resolveAudioOutputFallback('', outputs), { deviceId: '', reverted: false, notice: '' })
  assert.deepEqual(resolveAudioOutputFallback('headphones-1', outputs), { deviceId: 'headphones-1', reverted: false, notice: '' })
  const unplugged = resolveAudioOutputFallback('usb-dac-gone', outputs)
  assert.equal(unplugged.deviceId, '')
  assert.equal(unplugged.reverted, true)
  assert.match(unplugged.notice, /unplugged/i)
})

test('FR-090 mic transmit gain clamps cleanly and defaults to 100% unity', () => {
  assert.equal(MIN_MIC_GAIN, 0)
  assert.equal(DEFAULT_MIC_GAIN, 100)
  assert.equal(MAX_MIC_GAIN, 200)
  assert.equal(clampMicGain(-25), 0)
  assert.equal(clampMicGain(0), 0)
  assert.equal(clampMicGain(50.4), 50)
  assert.equal(clampMicGain(100), 100)
  assert.equal(clampMicGain(155.6), 156)
  assert.equal(clampMicGain(350), 200)
  assert.equal(clampMicGain(Number.NaN), 100)
  assert.equal(clampMicGain(Number.POSITIVE_INFINITY), 100)
  assert.equal(micGainFactor(0), 0)
  assert.equal(micGainFactor(50), 0.5)
  assert.equal(micGainFactor(100), 1)
  assert.equal(micGainFactor(200), 2)
  assert.equal(micGainFactor(999), 2)
})

test('FR-090 mic transmit gain formatting reflects mute state without altering gain', () => {
  assert.equal(formatMicGain(100, true, false), '100%')
  assert.equal(formatMicGain(145, false, true), '145%')
  assert.equal(formatMicGain(145, true, true), '145% (muted)')
  assert.equal(formatMicGain(0, false, true), '0%')
  assert.equal(formatMicGain(250, true, true), '200% (muted)')
})

test('FR-090 mic transmit gain persists cleanly and tolerates corrupt or throwing storage', () => {
  const data = new Map()
  const store = {
    getItem: k => (data.has(k) ? data.get(k) : null),
    setItem: (k, v) => { data.set(k, v) },
  }
  assert.equal(loadMicGain(store), 100)
  saveMicGain(175, store)
  assert.equal(data.get(MIC_GAIN_STORAGE_KEY), '175')
  assert.equal(loadMicGain(store), 175)
  saveMicGain(-10, store)
  assert.equal(loadMicGain(store), 0)
  saveMicGain(999, store)
  assert.equal(loadMicGain(store), 200)
  data.set(MIC_GAIN_STORAGE_KEY, 'not-a-number')
  assert.equal(loadMicGain(store), 100)
  data.set(MIC_GAIN_STORAGE_KEY, '')
  assert.equal(loadMicGain(store), 100)
  const broken = {
    getItem: () => { throw new Error('blocked') },
    setItem: () => { throw new Error('quota') },
  }
  assert.equal(loadMicGain(broken), 100)
  assert.doesNotThrow(() => saveMicGain(125, broken))
})
