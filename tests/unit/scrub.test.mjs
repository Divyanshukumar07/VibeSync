import assert from 'node:assert/strict'
import test from 'node:test'
import { applySeekAck, clampSeekPosition, shouldHoldAlign, shouldReleaseSeekHold } from '../../frontend/src/scrub.ts'

test('clampSeekPosition bounds negative, non-finite, and past-end values', () => {
  assert.equal(clampSeekPosition(-5, 100), 0)
  assert.equal(clampSeekPosition(Number.NaN, 100), 0)
  assert.equal(clampSeekPosition(42.5, 100), 42.5)
  assert.equal(clampSeekPosition(150, 100), 100)
  assert.equal(clampSeekPosition(42.5, 0), 42.5)
})

test('applySeekAck keeps hold alive on acceptance and cancels on rejection', () => {
  const hold = { id: 'req-1', position: 600, startedAt: 1000, acked: false }
  assert.equal(applySeekAck(hold, { id: 'other', accepted: true, revision: 9 }), null)
  assert.equal(applySeekAck(hold, { id: 'req-1', accepted: false, revision: 0 }), 'cancel')
  assert.deepEqual(applySeekAck(hold, { id: 'req-1', accepted: true, revision: 8 }), {
    id: 'req-1',
    position: 600,
    startedAt: 1000,
    acked: true,
    ackRevision: 8,
  })
})

test('shouldHoldAlign waits for acceptance and matching snapshot revision', () => {
  assert.equal(shouldHoldAlign(null, 5), false)
  assert.equal(shouldHoldAlign({ id: '1', position: 50, startedAt: 0, acked: false }, 5), true)
  assert.equal(shouldHoldAlign({ id: '1', position: 50, startedAt: 0, acked: true, ackRevision: 6 }, 5), true)
  assert.equal(shouldHoldAlign({ id: '1', position: 50, startedAt: 0, acked: true, ackRevision: 6 }, 6), false)
})

test('shouldReleaseSeekHold never snaps back to stale video time before alignment finishes', () => {
  const acked = { id: 'req-1', position: 4235.9, startedAt: 1000, acked: true, ackRevision: 8 }
  const base = {
    hold: acked,
    playbackRevision: 8,
    playbackSeekRevision: 8,
    sourceTime: 681.7,
    expectedTarget: 4235.9,
    effectiveDuration: 6811,
    videoSeeking: false,
    readyState: 4,
    compatWaiting: false,
    appliedMatchesRevision: false,
    nowMs: 1030,
  }
  // Immediately after seekAck, video is still at 681.7s -> MUST keep preview!
  assert.equal(shouldReleaseSeekHold(base), 'keep')
  // Small seek (e.g. 0.5s): appliedMatchesRevision=false MUST keep preview even if sourceTime is close!
  assert.equal(shouldReleaseSeekHold({ ...base, sourceTime: 4235.4, expectedTarget: 4235.9 }), 'keep')
  // While compat HLS generation is swapping or video is seeking -> MUST keep preview!
  assert.equal(shouldReleaseSeekHold({ ...base, appliedMatchesRevision: true, sourceTime: 4235.9, compatWaiting: true }), 'keep')
  assert.equal(shouldReleaseSeekHold({ ...base, appliedMatchesRevision: true, sourceTime: 4235.9, videoSeeking: true }), 'keep')
  // Once aligned at target (including small keyframe offset) -> release seamlessly!
  assert.equal(shouldReleaseSeekHold({ ...base, appliedMatchesRevision: true, sourceTime: 4236.1 }), 'release-at-video')
  // Pause/play bump (revision 9, seekRevision still 8) keeps hold until video lands!
  assert.equal(shouldReleaseSeekHold({ ...base, playbackRevision: 9, playbackSeekRevision: 8 }), 'keep')
  // Newer seek from another participant (seekRevision 9 > ackRevision 8) supersedes hold!
  assert.equal(shouldReleaseSeekHold({ ...base, playbackRevision: 9, playbackSeekRevision: 9 }), 'release-superseded')
  // Near EOF clamp releases cleanly.
  assert.equal(shouldReleaseSeekHold({ ...base, appliedMatchesRevision: true, expectedTarget: 6810.95, sourceTime: 6810.6 }), 'release-at-video')
  // Timeout safety net releases if server/video never settles.
  assert.equal(shouldReleaseSeekHold({ ...base, nowMs: 7500 }), 'release-timeout')
})
