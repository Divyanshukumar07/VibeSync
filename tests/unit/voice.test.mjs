import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  bufferPendingIce,
  iceQueueKey,
  isValidIceInit,
  isValidSdpInit,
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
