// Pure scrubbing and post-release seek-hold helpers for YouTube-like timeline dragging.

export type SeekHold = {
  id: string
  position: number
  startedAt: number
  acked: boolean
  ackRevision?: number
}

export type ScrubDrag = {
  pointerId: number
  value: number
}

export type ReleaseDecision =
  | 'keep'
  | 'release-at-video'
  | 'release-superseded'
  | 'release-timeout'

export const DEFAULT_SEEK_HOLD_MS = 6000

export function clampSeekPosition(value: number, duration: number): number {
  if (!Number.isFinite(value) || value < 0) return 0
  if (Number.isFinite(duration) && duration > 0) return Math.min(value, duration)
  return value
}

/**
 * Return true while align() must wait before issuing or completing a media seek
 * for a newly committed user seek (until the server accepts it and emits that revision).
 */
export function shouldHoldAlign(hold: SeekHold | null, playbackRevision: number): boolean {
  if (!hold) return false
  if (!hold.acked || hold.ackRevision === undefined) return true
  return playbackRevision < hold.ackRevision
}

/**
 * Keep the committed seek preview visible until either:
 * - the media element has actually aligned to the target revision (eliminating jump-back flicker),
 * - another participant issues a newer seek/skip after our ack, or
 * - the safety timeout expires.
 */
export function shouldReleaseSeekHold(input: {
  hold: SeekHold
  playbackRevision: number
  playbackSeekRevision: number
  sourceTime: number
  expectedTarget: number
  effectiveDuration: number
  videoSeeking: boolean
  readyState: number
  compatWaiting: boolean
  appliedMatchesRevision: boolean
  nowMs: number
  maxHoldMs?: number
}): ReleaseDecision {
  const maxHoldMs = input.maxHoldMs ?? DEFAULT_SEEK_HOLD_MS
  if (input.nowMs - input.hold.startedAt >= maxHoldMs) return 'release-timeout'
  if (!input.hold.acked || input.hold.ackRevision === undefined) return 'keep'
  if (input.playbackSeekRevision > input.hold.ackRevision) return 'release-superseded'
  if (input.playbackRevision < input.hold.ackRevision) return 'keep'
  if (input.compatWaiting || input.videoSeeking || input.readyState < 2) return 'keep'
  if (!input.appliedMatchesRevision) return 'keep'
  const atEnd =
    Number.isFinite(input.effectiveDuration) &&
    input.effectiveDuration > 0 &&
    input.expectedTarget >= input.effectiveDuration - 0.1 &&
    input.sourceTime >= input.effectiveDuration - 0.5
  if (atEnd || Math.abs(input.sourceTime - input.expectedTarget) <= 1.0) {
    return 'release-at-video'
  }
  return 'keep'
}

/**
 * Apply an incoming seek acknowledgment to the current hold.
 * Returns null when the ack does not match the active hold (caller should ignore it),
 * 'cancel' when the server rejected the seek, or the updated SeekHold when accepted.
 */
export function applySeekAck(
  hold: SeekHold | null,
  ack: { id: string; accepted: boolean; revision: number } | undefined,
): SeekHold | 'cancel' | null {
  if (!hold || !ack || ack.id !== hold.id) return null
  if (!ack.accepted) return 'cancel'
  if (hold.acked && hold.ackRevision === ack.revision) return hold
  return { ...hold, acked: true, ackRevision: ack.revision }
}
