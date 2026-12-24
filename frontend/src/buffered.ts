// Pure helpers for mapping real HTMLMediaElement.buffered TimeRanges onto the full movie timeline.

export type BufferedRange = {
  start: number
  end: number
  leftPct: number
  widthPct: number
}

export type TimeRangeLike = {
  length: number
  start(index: number): number
  end(index: number): number
}

/**
 * Convert HTMLMediaElement.buffered into merged, clamped percentage spans
 * expressed in authoritative source-movie coordinates.
 *
 * For direct MP4/MKV/WebM playback, pass sourceOffset = 0.
 * For Stage 6 sliding HLS playback, pass the active attached generation's
 * source offset so local media buffer ranges align with the full movie timeline.
 * Pass active = false while a generation rollover is in flight to suppress stale spans.
 */
export function computeBufferedRanges(
  buffered: TimeRangeLike | null | undefined,
  duration: number,
  sourceOffset = 0,
  active = true,
  mergeGapSec = 0.05,
): BufferedRange[] {
  if (!active || !buffered || !Number.isFinite(duration) || duration <= 0 || buffered.length <= 0) {
    return []
  }
  const offset = Number.isFinite(sourceOffset) && sourceOffset > 0 ? sourceOffset : 0
  const raw: Array<{ start: number; end: number }> = []
  for (let i = 0; i < buffered.length; i++) {
    let start: number
    let end: number
    try {
      start = buffered.start(i)
      end = buffered.end(i)
    } catch {
      continue
    }
    if (!Number.isFinite(start) || !Number.isFinite(end)) continue
    const srcStart = Math.max(0, Math.min(duration, offset + Math.max(0, start)))
    const srcEnd = Math.max(0, Math.min(duration, offset + Math.max(0, end)))
    if (srcEnd <= srcStart) continue
    raw.push({ start: srcStart, end: srcEnd })
  }
  if (raw.length === 0) return []
  raw.sort((a, b) => a.start - b.start)
  const merged: Array<{ start: number; end: number }> = [raw[0]]
  for (let i = 1; i < raw.length; i++) {
    const prev = merged[merged.length - 1]
    const cur = raw[i]
    if (cur.start <= prev.end + mergeGapSec) {
      if (cur.end > prev.end) prev.end = cur.end
    } else {
      merged.push(cur)
    }
  }
  return merged.map(r => {
    const leftPct = roundPct((r.start / duration) * 100)
    const widthPct = roundPct(Math.max(0, Math.min(100 - leftPct, ((r.end - r.start) / duration) * 100)))
    return { start: r.start, end: r.end, leftPct, widthPct }
  }).filter(r => r.widthPct > 0)
}

function roundPct(value: number): number {
  return Math.round(value * 100) / 100
}

/** Compact serialization key for equality guards to prevent redundant React state updates. */
export function serializeBufferedRanges(ranges: BufferedRange[]): string {
  if (ranges.length === 0) return ''
  return ranges.map(r => `${r.leftPct.toFixed(2)}:${r.widthPct.toFixed(2)}`).join(',')
}
