import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  bufferPendingIce,
  iceQueueKey,
  isAudioOutputSelectionSupported,
  isValidIceInit,
  isValidSdpInit,
  resolveAudioOutputFallback,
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
