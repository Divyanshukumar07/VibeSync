import test from 'node:test'
import assert from 'node:assert/strict'
import {
  cameraErrorMessage,
  cameraIceQueueKey,
  isValidCameraIceInit,
  isValidCameraSdpInit,
} from '../../frontend/src/cameraUtils.ts'

test('cameraErrorMessage explains HTTP LAN limits and OS/device denials honestly', () => {
  assert.match(cameraErrorMessage(null, false), /HTTPS/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'NotAllowedError' }), true), /permission denied/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'NotFoundError' }), true), /No camera detected/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'NotReadableError' }), true), /busy or unavailable/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'OverconstrainedError' }), true), /settings/i)
})

test('camera signaling validators reject malformed SDP and ICE payloads', () => {
  assert.equal(isValidCameraSdpInit({ type: 'offer', sdp: 'v=0\r\n', negotiation: 1 }), true)
  assert.equal(isValidCameraSdpInit({ type: 'answer', sdp: 'v=0\r\n' }), true)
  assert.equal(isValidCameraSdpInit({ type: 'offer', sdp: '' }), false)
  assert.equal(isValidCameraSdpInit({ type: 'invalid', sdp: 'v=0' }), false)
  assert.equal(isValidCameraSdpInit(null), false)
  assert.equal(isValidCameraIceInit({ candidate: 'candidate:1 1 UDP 2122260223 192.168.1.5 50000 typ host' }), true)
  assert.equal(isValidCameraIceInit({}), false)
  assert.equal(cameraIceQueueKey('peer1', 'send'), 'cam:send:peer1')
  assert.equal(cameraIceQueueKey('peer1', 'recv'), 'cam:recv:peer1')
})
