import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createTapArbitrator } from '../../frontend/src/gestures.ts'

function makeFakeClock() {
  let nextId = 1
  const timers = new Map()
  return {
    setTimer(fn) {
      const id = nextId++
      timers.set(id, fn)
      return id
    },
    clearTimer(id) {
      timers.delete(id)
    },
    flush() {
      for (const [id, fn] of Array.from(timers.entries())) {
        timers.delete(id)
        fn()
      }
    },
    size: () => timers.size,
  }
}

test('single tap toggles play/pause after disambiguation delay', () => {
  const clock = makeFakeClock()
  const events = []
  const arb = createTapArbitrator({
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
    onSingleTap: () => events.push('single'),
    onDoubleTap: side => events.push(`double:${side}`),
  })
  arb.tap(1, true)
  assert.deepEqual(events, [])
  clock.flush()
  assert.deepEqual(events, ['single'])
})

test('double tap on same side seeks without triggering play/pause', () => {
  const clock = makeFakeClock()
  const events = []
  const arb = createTapArbitrator({
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
    onSingleTap: () => events.push('single'),
    onDoubleTap: side => events.push(`double:${side}`),
  })
  arb.tap(-1, true)
  arb.tap(-1, true)
  clock.flush()
  assert.deepEqual(events, ['double:-1'])
  assert.equal(clock.size(), 0)
})

test('opposite-side taps restart disambiguation instead of accidental seek', () => {
  const clock = makeFakeClock()
  const events = []
  const arb = createTapArbitrator({
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
    onSingleTap: () => events.push('single'),
    onDoubleTap: side => events.push(`double:${side}`),
  })
  arb.tap(-1, true)
  arb.tap(1, true)
  clock.flush()
  assert.deepEqual(events, ['single'])
})

test('unauthorized taps and cancel() emit nothing', () => {
  const clock = makeFakeClock()
  const events = []
  const arb = createTapArbitrator({
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
    onSingleTap: () => events.push('single'),
    onDoubleTap: side => events.push(`double:${side}`),
  })
  arb.tap(1, false)
  arb.tap(1, false)
  clock.flush()
  assert.deepEqual(events, [])
  arb.tap(1, true)
  arb.cancel()
  clock.flush()
  assert.deepEqual(events, [])
})
