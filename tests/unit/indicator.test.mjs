import test from 'node:test'
import assert from 'node:assert/strict'
import {
  INDICATOR_STORAGE_KEY,
  clampIndicatorPosition,
  isDragMovement,
  loadIndicatorPrefs,
  resolveIndicatorPosition,
  saveIndicatorPrefs,
  toIndicatorRatios,
} from '../../frontend/src/indicator.ts'

function memoryStorage() {
  const map = new Map()
  return {
    getItem: key => map.get(key) ?? null,
    setItem: (key, val) => map.set(key, String(val)),
  }
}

test('loadIndicatorPrefs defaults safely and round-trips with saveIndicatorPrefs', () => {
  const store = memoryStorage()
  assert.deepEqual(loadIndicatorPrefs(store), { visible: true })

  saveIndicatorPrefs({ visible: false, xRatio: 0.25, yRatio: 0.5 }, store)
  assert.deepEqual(loadIndicatorPrefs(store), { visible: false, xRatio: 0.25, yRatio: 0.5 })

  store.setItem(INDICATOR_STORAGE_KEY, '{not-json')
  assert.deepEqual(loadIndicatorPrefs(store), { visible: true })

  store.setItem(INDICATOR_STORAGE_KEY, JSON.stringify({ visible: true, xRatio: 4, yRatio: -2 }))
  assert.deepEqual(loadIndicatorPrefs(store), { visible: true, xRatio: 1, yRatio: 0 })
})

test('clampIndicatorPosition stays inside visible player area and clears bottom controls', () => {
  const pos = clampIndicatorPosition({ x: 999, y: 999 }, 40, 22, 800, 360, 12, 76)
  assert.deepEqual(pos, { x: 748, y: 262 })

  const low = clampIndicatorPosition({ x: -50, y: -10 }, 40, 22, 800, 360, 12, 76)
  assert.deepEqual(low, { x: 12, y: 12 })
})

test('resolveIndicatorPosition defaults to top-right and preserves relative corner across rotate', () => {
  const def = resolveIndicatorPosition({ visible: true }, 40, 22, 915, 412, 12, 76)
  assert.deepEqual(def, { x: 863, y: 12 })

  // Dragged to bottom-left safe area on landscape (915x412).
  const ratios = toIndicatorRatios({ x: 12, y: 314 }, 40, 22, 915, 412, 12, 76)
  assert.equal(ratios.xRatio, 0)
  assert.equal(ratios.yRatio, 1)

  // Rotate to portrait (412x915): stays at bottom-left safe area above controls.
  const portrait = resolveIndicatorPosition({ visible: true, ...ratios }, 40, 22, 412, 915, 12, 76)
  assert.deepEqual(portrait, { x: 12, y: 817 })
})

test('isDragMovement separates taps from deliberate drags', () => {
  assert.equal(isDragMovement(100, 100, 103, 104), false) // 5px < 6px
  assert.equal(isDragMovement(100, 100, 106, 100), true)  // 6px >= 6px
  assert.equal(isDragMovement(100, 100, 100, 110), true)
})
