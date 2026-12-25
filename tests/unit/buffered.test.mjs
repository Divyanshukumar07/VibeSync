import test from 'node:test'
import assert from 'node:assert/strict'
import { computeBufferedRanges, serializeBufferedRanges } from '../../frontend/src/buffered.ts'

function fakeRanges(pairs) {
  return {
    length: pairs.length,
    start: i => pairs[i][0],
    end: i => pairs[i][1],
  }
}

test('computeBufferedRanges maps direct MP4 non-contiguous ranges', () => {
  const ranges = computeBufferedRanges(fakeRanges([[0, 25], [60, 75]]), 100, 0)
  assert.equal(ranges.length, 2)
  assert.deepEqual(ranges[0], { start: 0, end: 25, leftPct: 0, widthPct: 25 })
  assert.deepEqual(ranges[1], { start: 60, end: 75, leftPct: 60, widthPct: 15 })
})

test('computeBufferedRanges maps sliding HLS local buffer into full movie coordinates', () => {
  // Generation window starts at 300s of a 3600s movie; local buffer covers 2s..38s.
  const ranges = computeBufferedRanges(fakeRanges([[2, 38]]), 3600, 300)
  assert.equal(ranges.length, 1)
  assert.equal(ranges[0].start, 302)
  assert.equal(ranges[0].end, 338)
  assert.equal(ranges[0].leftPct, 8.39)
  assert.equal(ranges[0].widthPct, 1)
})

test('computeBufferedRanges merges overlapping and tiny-gap ranges', () => {
  const ranges = computeBufferedRanges(fakeRanges([[10, 20], [20.03, 30], [15, 25], [50, 60]]), 100, 0)
  assert.equal(ranges.length, 2)
  assert.equal(ranges[0].start, 10)
  assert.equal(ranges[0].end, 30)
  assert.equal(ranges[1].start, 50)
  assert.equal(ranges[1].end, 60)
})

test('computeBufferedRanges clamps to full movie duration and drops out-of-bounds/invalid entries', () => {
  const ranges = computeBufferedRanges(
    fakeRanges([[Number.NaN, 5], [50, 40], [80, 140], [120, 150]]),
    100,
    0,
  )
  assert.equal(ranges.length, 1)
  assert.deepEqual(ranges[0], { start: 80, end: 100, leftPct: 80, widthPct: 20 })
})

test('computeBufferedRanges clears stale spans when inactive or duration invalid', () => {
  assert.deepEqual(computeBufferedRanges(fakeRanges([[0, 30]]), 100, 300, false), [])
  assert.deepEqual(computeBufferedRanges(fakeRanges([[0, 30]]), 0, 0, true), [])
  assert.deepEqual(computeBufferedRanges(fakeRanges([[0, 30]]), Number.NaN, 0, true), [])
  assert.deepEqual(computeBufferedRanges(null, 100, 0, true), [])
})

test('computeBufferedRanges never fabricates ranges from empty buffer', () => {
  assert.deepEqual(computeBufferedRanges(fakeRanges([]), 7200, 0, true), [])
})

test('serializeBufferedRanges stabilizes equality checks', () => {
  const a = computeBufferedRanges(fakeRanges([[0, 10], [30, 45]]), 100, 0)
  const b = computeBufferedRanges(fakeRanges([[0, 10], [30, 45]]), 100, 0)
  assert.equal(serializeBufferedRanges(a), serializeBufferedRanges(b))
  assert.equal(serializeBufferedRanges(a), '0.00:10.00,30.00:15.00')
  assert.equal(serializeBufferedRanges([]), '')
})
