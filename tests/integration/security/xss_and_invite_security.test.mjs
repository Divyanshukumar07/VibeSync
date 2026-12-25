import assert from 'node:assert/strict'
import test from 'node:test'
import { DISPLAY_NAME_STORAGE_KEY, parseInvite, saveDisplayName, stripInviteFromLocation, validateDisplayName } from '../../../frontend/src/invite.ts'
import { parseSubtitles, sanitizeCueText } from '../../../frontend/src/subtitles.ts'

test('subtitle sanitizer strips HTML/script/ASS tags and keeps harmless plain text', () => {
  const raw = [
    'WEBVTT',
    '',
    '00:00:01.000 --> 00:00:04.000',
    '{\\an8}<img src=x onerror="window.__xss=1">Hello <script>alert(1)</script><b>World</b>',
    '',
    '00:00:05.000 --> 00:00:07.000',
    '&lt;svg onload=alert(1)&gt; safe text',
  ].join('\n')
  const cues = parseSubtitles(raw)
  assert.equal(cues.length, 2)
  assert.equal(cues[0].text, 'Hello alert(1)World')
  assert.equal(cues[1].text, '<svg onload=alert(1)> safe text')
  assert.equal(sanitizeCueText('{\\pos(1,2)}<a href="javascript:alert(1)">link</a>'), 'link')
})

test('invite parsing never extracts credentials, rejects injection and strips join param', () => {
  assert.deepEqual(parseInvite('?join=ABCD2345&host=true&role=admin&token=secret', ''), { status: 'valid', code: 'ABCD2345' })
  assert.deepEqual(parseInvite('', '#join=ABCD2345'), { status: 'valid', code: 'ABCD2345' })
  assert.equal(parseInvite('?join=ABCD2345<script>', '').status, 'invalid')
  assert.equal(parseInvite('?join=ABCD2345/admin', '').status, 'invalid')
  assert.equal(parseInvite('?join=00000000', '').status, 'invalid')
  assert.deepEqual(stripInviteFromLocation('?desktop=1&join=ABCD2345', ''), { search: '?desktop=1', hash: '', changed: true })
  assert.deepEqual(stripInviteFromLocation('', '#join=ABCD2345'), { search: '', hash: '', changed: true })
})

test('display name persistence rejects control/bidi injection and stores no credentials', () => {
  const map = new Map()
  const storage = {
    getItem: k => map.get(k) ?? null,
    setItem: (k, v) => map.set(k, v),
    removeItem: k => map.delete(k),
  }
  assert.equal(validateDisplayName('Owner\u202e'), null)
  assert.equal(validateDisplayName('Owner\nHost'), null)
  assert.equal(validateDisplayName('A'.repeat(33)), null)
  saveDisplayName('SafeGuest', storage)
  assert.deepEqual([...map.keys()], [DISPLAY_NAME_STORAGE_KEY])
  assert.equal(map.get(DISPLAY_NAME_STORAGE_KEY), 'SafeGuest')
})
