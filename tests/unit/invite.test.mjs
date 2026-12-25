import test from 'node:test'
import assert from 'node:assert/strict'
import {
  DISPLAY_NAME_STORAGE_KEY,
  isValidRoomCode,
  loadDisplayName,
  parseInvite,
  saveDisplayName,
  stripInviteFromLocation,
  validateDisplayName,
} from '../../frontend/src/invite.ts'

function memoryStorage() {
  const map = new Map()
  return {
    getItem: k => map.get(k) ?? null,
    setItem: (k, v) => map.set(k, String(v)),
    removeItem: k => map.delete(k),
    dump: () => Object.fromEntries(map.entries()),
  }
}

test('parseInvite handles hash, slash-hash, hash-query, query string, and lowercase codes', () => {
  assert.deepEqual(parseInvite('', '#join=ABCDEFGH'), { status: 'valid', code: 'ABCDEFGH' })
  assert.deepEqual(parseInvite('', '#join=abcdefgh'), { status: 'valid', code: 'ABCDEFGH' })
  assert.deepEqual(parseInvite('', '#/join=JKMNPQ23'), { status: 'valid', code: 'JKMNPQ23' })
  assert.deepEqual(parseInvite('', '#/?join=wxyz4567'), { status: 'valid', code: 'WXYZ4567' })
  assert.deepEqual(parseInvite('?join=ABCDEFGH', ''), { status: 'valid', code: 'ABCDEFGH' })
  assert.deepEqual(parseInvite('?desktop=1', '#join=%20abcdefgh%20'), { status: 'valid', code: 'ABCDEFGH' })
  assert.deepEqual(parseInvite('', ''), { status: 'none' })
  assert.deepEqual(parseInvite('?desktop=1', '#other=1'), { status: 'none' })
})

test('parseInvite rejects missing, truncated, oversized, and invalid-alphabet codes instead of truncating', () => {
  assert.equal(parseInvite('', '#join=').status, 'invalid')
  assert.equal(parseInvite('?join=', '').status, 'invalid')
  assert.equal(parseInvite('', '#join=ABCD').status, 'invalid')
  assert.equal(parseInvite('', '#join=ABCDEFGH99').status, 'invalid')
  assert.equal(parseInvite('', '#join=ABCDEFGH.').status, 'invalid')
  // O, I, 0, 1 are excluded from VibeSync room code alphabet.
  assert.equal(parseInvite('', '#join=OOOO0000').status, 'invalid')
  assert.equal(parseInvite('', '#join=IIII1111').status, 'invalid')
  assert.equal(isValidRoomCode('ABCDEFGH'), true)
  assert.equal(isValidRoomCode('ABCDEFG0'), false)
})

test('stripInviteFromLocation removes join param while preserving desktop=1 and unrelated params', () => {
  assert.deepEqual(stripInviteFromLocation('', '#join=ABCDEFGH'), { search: '', hash: '', changed: true })
  assert.deepEqual(stripInviteFromLocation('?desktop=1', '#join=ABCDEFGH'), { search: '?desktop=1', hash: '', changed: true })
  assert.deepEqual(stripInviteFromLocation('?desktop=1&join=ABCDEFGH', ''), { search: '?desktop=1', hash: '', changed: true })
  assert.deepEqual(stripInviteFromLocation('?foo=bar', ''), { search: '?foo=bar', hash: '', changed: false })
  assert.deepEqual(stripInviteFromLocation('', '#/?join=ABCDEFGH&tab=1'), { search: '', hash: '#/?tab=1', changed: true })
})

test('display name validation and persistence store ONLY the sanitized display name', () => {
  const store = memoryStorage()
  assert.equal(loadDisplayName(store), '')
  saveDisplayName('  Alice  ', store)
  assert.equal(loadDisplayName(store), 'Alice')
  assert.deepEqual(store.dump(), { [DISPLAY_NAME_STORAGE_KEY]: 'Alice' })

  assert.equal(validateDisplayName(''), null)
  assert.equal(validateDisplayName('   '), null)
  assert.equal(validateDisplayName('A'.repeat(33)), null)
  assert.equal(validateDisplayName('A'.repeat(32)), 'A'.repeat(32))
  assert.equal(validateDisplayName('Alice\u0000Bob'), null)
  assert.equal(validateDisplayName('🎬 Maya'), '🎬 Maya')

  // Invalid names never overwrite a valid saved name.
  saveDisplayName('Bad\nName', store)
  assert.equal(loadDisplayName(store), 'Alice')
})
