import test from 'node:test'
import assert from 'node:assert/strict'
import {
  buildWebSocketUrl,
  describeSecureReadiness,
  isGuestCaptureSupported,
  preferredInviteLinks,
  validateEmailDraft,
  validateHostnameDraft,
  validatePortDraft,
  validateZoneIdDraft,
} from '../../frontend/src/secureUtils.ts'

test('buildWebSocketUrl matches origin scheme to prevent mixed-content WS on HTTPS', () => {
  assert.equal(buildWebSocketUrl('https:', 'watch.example.com:8443', '/api/live'), 'wss://watch.example.com:8443/api/live')
  assert.equal(buildWebSocketUrl('http:', '192.168.1.5:8787', 'api/live'), 'ws://192.168.1.5:8787/api/live')
})

test('isGuestCaptureSupported requires both secure context and getUserMedia', () => {
  assert.equal(isGuestCaptureSupported(false, true), false)
  assert.equal(isGuestCaptureSupported(true, false), false)
  assert.equal(isGuestCaptureSupported(true, true), true)
})

test('validateHostnameDraft and validatePortDraft reject invalid inputs', () => {
  assert.equal(validateHostnameDraft('watch.example.com'), null)
  assert.equal(validateHostnameDraft('ROOM-2.Home.Example.org.'), null)
  assert.ok(validateHostnameDraft(''))
  assert.ok(validateHostnameDraft('192.168.1.5'))
  assert.ok(validateHostnameDraft('https://watch.example.com'))
  assert.ok(validateHostnameDraft('watch.example.com:8443'))
  assert.ok(validateHostnameDraft('*.example.com'))
  assert.ok(validateHostnameDraft('localhost'))
  assert.ok(validateHostnameDraft('host.local'))
  assert.equal(validatePortDraft(8443), null)
  assert.ok(validatePortDraft(80))
  assert.ok(validatePortDraft(70000))
  assert.equal(validateZoneIdDraft('0123456789abcdef0123456789ABCDEF'), null)
  assert.ok(validateZoneIdDraft('short'))
  assert.ok(validateZoneIdDraft('zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz'))
  assert.equal(validateEmailDraft(''), null)
  assert.equal(validateEmailDraft('owner@example.com'), null)
  assert.ok(validateEmailDraft('not-an-email'))
})

test('preferredInviteLinks advertises verified HTTPS while preserving HTTP LAN fallback', () => {
  const offline = preferredInviteLinks(['http://192.168.1.5:8787'], undefined, 'ABCD1234', 'offline-lan')
  assert.deepEqual(offline, { primary: ['http://192.168.1.5:8787/#join=ABCD1234'], fallback: [] })

  const secure = preferredInviteLinks(['http://192.168.1.5:8787'], ['https://watch.example.com:8443'], 'ABCD1234', 'secure-https')
  assert.deepEqual(secure, {
    primary: ['https://watch.example.com:8443/#join=ABCD1234'],
    fallback: ['http://192.168.1.5:8787/#join=ABCD1234'],
  })
})

test('describeSecureReadiness keeps watch/chat, HTTPS, and browser capture status separate', () => {
  const off = describeSecureReadiness({ configured: false, enabled: false, ready: false, browserMediaReady: false })
  assert.match(off.watchChat, /Ready/i)
  assert.match(off.https, /Not configured/i)
  assert.match(off.browserMedia, /Unavailable/i)

  const selfSigned = describeSecureReadiness({
    configured: true, enabled: false, ready: false, browserMediaReady: false,
    certificate: { present: true, keyMatches: true, hostnameMatches: true, selfSigned: true, trusted: false, expired: false, notYetValid: false, expiringSoon: false, daysUntilExpiry: 30 },
  })
  assert.match(selfSigned.https, /self-signed/i)
  assert.match(selfSigned.browserMedia, /Unavailable/i)

  const ready = describeSecureReadiness({
    configured: true, enabled: true, ready: true, browserMediaReady: true,
    certificate: { present: true, keyMatches: true, hostnameMatches: true, selfSigned: false, trusted: true, expired: false, notYetValid: false, expiringSoon: true, daysUntilExpiry: 7 },
  })
  assert.match(ready.https, /7d/)
  assert.match(ready.browserMedia, /Available/i)
})
