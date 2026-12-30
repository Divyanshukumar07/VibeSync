import test from 'node:test'
import assert from 'node:assert/strict'
import {
  HOLD_STOP_MS,
  createHoldState,
  holdCancel,
  holdClearHint,
  holdProgress,
  holdRemainingSec,
  holdShowHint,
  holdStart,
  holdTick,
  holdToggleLock,
} from '../../frontend/src/holdToStop.ts'

test('hold duration constant is exactly 3000 ms', () => {
  assert.equal(HOLD_STOP_MS, 3000)
})

test('0 ms and partial holds never fire early and report accurate progress', () => {
  const s0 = createHoldState(false)
  assert.equal(holdProgress(s0, 0), 0)
  assert.deepEqual(holdTick(s0, 5000), { state: s0, fire: false })

  const started = holdStart(s0, 1000)
  assert.equal(started.active, true)
  assert.equal(holdProgress(started, 1000), 0)
  assert.equal(holdRemainingSec(started, 1000), '3.0')

  const at1000 = holdTick(started, 2000)
  assert.equal(at1000.fire, false)
  assert.equal(Math.abs(holdProgress(started, 2000) - 1 / 3) < 0.001, true)
  assert.equal(holdRemainingSec(started, 2000), '2.0')

  const at1500 = holdTick(started, 2500)
  assert.equal(at1500.fire, false)
  assert.equal(holdProgress(started, 2500), 0.5)
  assert.equal(holdRemainingSec(started, 2500), '1.5')

  const at2900 = holdTick(started, 3900)
  assert.equal(at2900.fire, false)
  assert.equal(holdRemainingSec(started, 3900), '0.1')
})

test('early cancel at 1s or 2.9s resets progress and shows hint only when requested', () => {
  const started = holdStart(createHoldState(false), 500)
  const cancel1s = holdCancel(started, 1500, true)
  assert.equal(cancel1s.active, false)
  assert.equal(cancel1s.fired, false)
  assert.equal(cancel1s.hinted, true)
  assert.equal(holdProgress(cancel1s, 1500), 0)

  const cancel29s = holdCancel(started, 3400, true)
  assert.equal(cancel29s.active, false)
  assert.equal(cancel29s.hinted, true)

  const silentCancel = holdCancel(started, 2000, false)
  assert.equal(silentCancel.active, false)
  assert.equal(silentCancel.hinted, false)

  const cleared = holdClearHint(cancel1s)
  assert.equal(cleared.hinted, false)
})

test('completing 3000 ms fires stop exactly once even on repeated ticks', () => {
  const started = holdStart(createHoldState(false), 100)
  const done = holdTick(started, 3100)
  assert.equal(done.fire, true)
  assert.equal(done.state.active, false)
  assert.equal(done.state.fired, true)
  assert.equal(done.state.hinted, false)

  // Subsequent ticks or cancel never fire again or show an early-release hint.
  assert.deepEqual(holdTick(done.state, 3200), { state: done.state, fire: false })
  assert.deepEqual(holdTick(done.state, 9000), { state: done.state, fire: false })
  assert.deepEqual(holdCancel(done.state, 3500, true), done.state)
})

test('lock prevents holding and clears any active hold or hint immediately', () => {
  const active = holdStart(createHoldState(false), 1000)
  const locked = holdToggleLock(active)
  assert.equal(locked.locked, true)
  assert.equal(locked.active, false)
  assert.equal(locked.hinted, false)

  assert.equal(holdStart(locked, 2000), locked)
  assert.equal(holdShowHint(locked), locked)
  assert.deepEqual(holdTick(locked, 9000), { state: locked, fire: false })

  const unlocked = holdToggleLock(locked)
  assert.equal(unlocked.locked, false)
  const restarted = holdStart(unlocked, 5000)
  assert.equal(restarted.active, true)
  assert.equal(holdTick(restarted, 8000).fire, true)
})

test('starting while already active does not reset start time', () => {
  const s1 = holdStart(createHoldState(false), 1000)
  const s2 = holdStart(s1, 2500)
  assert.equal(s2, s1)
  assert.equal(holdTick(s2, 4000).fire, true)
})

test('short click hint is shown when unlocked and idle, cleared cleanly', () => {
  const idle = createHoldState(false)
  const hinted = holdShowHint(idle)
  assert.equal(hinted.hinted, true)
  assert.equal(holdStart(hinted, 100).hinted, false)
})
