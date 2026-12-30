import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createSurfacePointerTracker, createTapArbitrator } from '../../frontend/src/gestures.ts'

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

test('fullscreen wake-up touch stays wake-only even after pointerdown reveals controls and React re-renders', () => {
  const clock = makeFakeClock()
  const events = []
  const tracker = createSurfacePointerTracker()
  const arb = createTapArbitrator({
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
    onSingleTap: () => events.push('toggle'),
    onDoubleTap: side => events.push(`double:${side}`),
  })
  // Simulate hiddenRef = true at pointerdown -> activity() flips hiddenRef = false + React re-renders -> pointerup.
  let hidden = true
  tracker.pointerDown({ pointerId: 7, pointerType: 'touch', isFullscreen: true, controlsHidden: hidden })
  hidden = false // React commit between pointerdown and pointerup
  assert.equal(hidden, false)
  assert.equal(tracker.pointerUp(7), 'wake-only')
  clock.flush()
  assert.deepEqual(events, [])

  // Second tap while controls are already visible toggles normally.
  tracker.pointerDown({ pointerId: 8, pointerType: 'touch', isFullscreen: true, controlsHidden: hidden })
  const outcome = tracker.pointerUp(8)
  assert.equal(outcome, 'tap')
  if (outcome === 'tap') arb.tap(1, true)
  clock.flush()
  assert.deepEqual(events, ['toggle'])
})

test('multi-touch, pointercancel, blocked targets, and reset suppress unwanted taps', () => {
  const tracker = createSurfacePointerTracker()

  // Multi-touch gesture (e.g., pinch zoom) suppresses both lifted fingers.
  tracker.pointerDown({ pointerId: 1, pointerType: 'touch', isFullscreen: true, controlsHidden: false })
  tracker.pointerDown({ pointerId: 2, pointerType: 'touch', isFullscreen: true, controlsHidden: false })
  assert.equal(tracker.pointerUp(1), 'ignore')
  assert.equal(tracker.pointerUp(2), 'ignore')

  // Pointer cancel clears state so a stray pointerup cannot fire.
  tracker.pointerDown({ pointerId: 3, pointerType: 'touch', isFullscreen: true, controlsHidden: false })
  tracker.pointerCancel(3)
  assert.equal(tracker.pointerUp(3), 'ignore')

  // Blocked control target never records a surface tap.
  tracker.pointerDown({ pointerId: 4, pointerType: 'touch', isFullscreen: true, controlsHidden: false, blocked: true })
  assert.equal(tracker.pointerUp(4), 'ignore')

  // Fullscreen exit / unmount reset cancels an in-flight wake gesture cleanly.
  tracker.pointerDown({ pointerId: 5, pointerType: 'touch', isFullscreen: true, controlsHidden: true })
  tracker.reset()
  assert.equal(tracker.pointerUp(5), 'ignore')

  // Normal single touch after reset works cleanly again.
  tracker.pointerDown({ pointerId: 6, pointerType: 'touch', isFullscreen: true, controlsHidden: false })
  assert.equal(tracker.pointerUp(6), 'tap')

  // Mouse click when controls are hidden in fullscreen still follows normal desktop click behavior.
  tracker.pointerDown({ pointerId: 9, pointerType: 'mouse', isFullscreen: true, controlsHidden: true })
  assert.equal(tracker.pointerUp(9), 'tap')
})
