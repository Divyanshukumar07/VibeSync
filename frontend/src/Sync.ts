export type Playback = { movieId: string; playing: boolean; position: number; updatedAt: number; revision: number }

export function newerSnapshot(previous?: Playback, next?: Playback) {
  return !previous || !next || next.revision >= previous.revision
}

export function targetPosition(state: Playback, serverNow: number, duration: number) {
  const elapsed = state.playing ? Math.max(0, (serverNow - state.updatedAt) / 1000) : 0
  return Math.max(0, Math.min(state.position + elapsed, Number.isFinite(duration) ? duration : Infinity))
}

// Small deviations are corrected by playback speed. Large jumps, initial
// alignment and paused timeline changes require a seek.
export function correction(drift: number, playing: boolean, newRevision: boolean) {
  const distance = Math.abs(drift)
  if (distance > (newRevision || !playing ? 0.25 : 0.75)) return { seek: true, rate: 1 }
  return { seek: false, rate: playing && distance > 0.12 ? (drift > 0 ? 1.05 : 0.95) : 1 }
}
