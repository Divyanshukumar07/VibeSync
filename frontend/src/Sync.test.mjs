import assert from 'node:assert/strict'
import { test } from 'node:test'
import { correction, newerSnapshot, targetPosition } from './Sync.ts'

const state = { movieId: 'movie', playing: true, position: 7, updatedAt: 1000, revision: 5 }

test('clock anchor supports late join and clamps to movie end', () => {
  assert.equal(targetPosition(state, 4000, 100), 10)
  assert.equal(targetPosition(state, 4000, 9), 9)
  assert.equal(targetPosition({ ...state, playing: false }, 4000, 100), 7)
  assert.equal(targetPosition(state, 500, 100), 7)
})

test('revisions reject outdated playback and accept permission-only snapshots', () => {
  assert.equal(newerSnapshot(state, { ...state, revision: 4 }), false)
  assert.equal(newerSnapshot(state, { ...state }), true)
  assert.equal(newerSnapshot(state, { ...state, revision: 6 }), true)
})

test('large drift seeks, small drift adjusts speed, tiny drift is ignored', () => {
  assert.deepEqual(correction(2, true, false), { seek: true, rate: 1 })
  assert.deepEqual(correction(0.8, true, false), { seek: true, rate: 1 })
  assert.deepEqual(correction(-0.5, true, false), { seek: false, rate: 0.95 })
  assert.deepEqual(correction(0.5, true, false), { seek: false, rate: 1.05 })
  assert.deepEqual(correction(0.05, true, false), { seek: false, rate: 1 })
  assert.deepEqual(correction(0.5, true, true), { seek: true, rate: 1 })
  assert.deepEqual(correction(0.5, false, false), { seek: true, rate: 1 })
})
