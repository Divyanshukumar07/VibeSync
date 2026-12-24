export type Playback = { movieId: string; playing: boolean; position: number; updatedAt: number; revision: number; seekRevision?: number }

// Local timestamps use performance.now(), server timestamps use Unix ms.
// The server stamps the reply on write, so congested writer queues count as RTT.
export function playbackClock() {
  let offset: number | undefined
  let best = Infinity
  return (sent: number, received: number, server: number) => {
    const rtt = received - sent
    const candidate = server - (sent + rtt / 2)
    if (!Number.isFinite(candidate) || rtt < 0 || rtt > 250 || rtt > best * 2 + 10) return offset
    if (offset === undefined || rtt < best / 2) offset = candidate
    else if (Math.abs(candidate - offset) > 2) offset += (candidate - offset) * 0.25
    best = Math.min(best, rtt)
    return offset
  }
}

export function newerSnapshot(previous?: Playback, next?: Playback) {
  return !previous || !next || next.revision >= previous.revision
}

export function targetPosition(state: Playback, serverNow: number, duration: number) {
  const elapsed = state.playing ? Math.max(0, (serverNow - state.updatedAt) / 1000) : 0
  return Math.max(0, Math.min(state.position + elapsed, Number.isFinite(duration) ? duration : Infinity))
}

// Small deviations are corrected by playback speed. Large jumps, initial
// alignment and paused timeline changes require a seek.
export function correction(drift: number, playing: boolean, newRevision: boolean, explicitSeek = false) {
  const distance = Math.abs(drift)
  if (distance > (explicitSeek ? 0.015 : !playing ? 0.045 : newRevision ? 0.25 : 0.75)) return { seek: true, rate: 1 }
  return { seek: false, rate: playing && distance > 0.12 ? (drift > 0 ? 1.05 : 0.95) : 1 }
}
