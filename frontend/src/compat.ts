// Pure helpers and lazy loader for host-side audio compatibility playback (fMP4/HLS).
import type { MovieCompat } from './client'

export const PROGRAM_DATE_EPOCH_MS = Date.UTC(2020, 0, 1, 0, 0, 0)

export function compatPlaylistUrl(movieId: string, gen: number, viewer?: string, remoteDesktop = false): string {
  const prefix = remoteDesktop ? '/api/desktop/movie/' : '/api/movie/'
  const base = `${prefix}${movieId}/compat/g${gen}/index.m3u8`
  return viewer ? `${base}?viewer=${encodeURIComponent(viewer)}` : base
}

/**
 * Derive authoritative source-time origin for the active player timeline.
 * Combines explicit server-advertised offset/windowStart with optional HLS
 * EXT-X-PROGRAM-DATE-TIME so neither early nor late joiners drift after evictions,
 * and PDT is never the sole source of truth.
 */
export function sourceBaseFromFragment(
  fragStart: number | undefined,
  programDateTime: number | string | null | undefined,
  fallbackOffset: number,
): number {
  const safeFallback = Number.isFinite(fallbackOffset) && fallbackOffset > 0 ? fallbackOffset : 0
  if (fragStart === undefined || !Number.isFinite(fragStart) || programDateTime == null) {
    return safeFallback
  }
  const pdtMs = typeof programDateTime === 'number' ? programDateTime : Date.parse(programDateTime)
  if (!Number.isFinite(pdtMs)) return safeFallback
  const sourceStart = (pdtMs - PROGRAM_DATE_EPOCH_MS) / 1000
  if (!Number.isFinite(sourceStart) || sourceStart < 0) return safeFallback
  return Math.max(0, sourceStart - fragStart)
}

/** Map local HLS player timestamp back to authoritative source movie seconds. */
export function toSourceTime(localTime: number, offset: number): number {
  if (!Number.isFinite(localTime) || localTime < 0) return Math.max(0, offset)
  return Math.max(0, offset) + localTime
}

/** Map authoritative source movie seconds into the active generation's local timeline. */
export function toLocalTime(sourceTime: number, offset: number): number {
  if (!Number.isFinite(sourceTime)) return 0
  return Math.max(0, sourceTime - Math.max(0, offset))
}

/**
 * Decide whether this device should use audio-compatibility HLS playback
 * instead of direct byte-range streaming. Direct playback stays default
 * whenever the browser can decode the source tracks directly.
 */
export function shouldUseCompat(
  compat: MovieCompat | undefined,
  initialRoute: 'direct' | 'remux' | 'audio' | 'video' | 'unknown',
  check: 'initial' | 'decoded' | 'missing-audio' | 'missing-video' | 'failed',
): boolean {
  if (!compat?.available || !compat.generation) return false
  if (compat.multiAudio && (compat.audioTracks?.length ?? 0) >= 2) return true
  if (check === 'decoded') return false
  if (check === 'missing-audio') return true
  return initialRoute === 'audio'
}

export function canPlayNativeHls(video: Pick<HTMLVideoElement, 'canPlayType'>): boolean {
  return Boolean(video.canPlayType('application/vnd.apple.mpegurl'))
}

/**
 * Prefer hls.js (MSE) whenever supported because Chromium/Edge/WebView2 can
 * report "maybe" for application/vnd.apple.mpegurl while failing to parse
 * certain fMP4/EVENT HLS streams natively. Fall back to native HLS (e.g. Safari).
 */
export function chooseHlsEngine(hlsSupported: boolean, nativeHls: boolean): 'hls.js' | 'native' | 'none' {
  if (hlsSupported) return 'hls.js'
  if (nativeHls) return 'native'
  return 'none'
}

/**
 * Detect a small leading MSE timestamp gap (e.g. 58-80ms B-frame or AAC-priming shift
 * in fMP4 HLS segments) where a paused or seeking video element stalls at readyState=1
 * just before buffered.start(i) OR inside the audio-only leading edge before the first
 * video IDR frame (ct_offset). Returns a safe target inside that buffered range, or null.
 */
export function leadingBufferGapTarget(
  currentTime: number,
  buffered: Pick<TimeRanges, 'length' | 'start' | 'end'>,
  maxGap = 0.5,
  leadEdgeNudge = false,
): number | null {
  if (!Number.isFinite(currentTime) || buffered.length <= 0) return null
  let candidate: number | null = null
  for (let i = 0; i < buffered.length; i++) {
    const start = buffered.start(i)
    const end = buffered.end(i)
    if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) continue
    if (currentTime >= start - 0.001 && currentTime <= end) {
      // Only step past audio-only leading B-frame padding (e.g. audio=4.058, video I-frame=4.080)
      // when caller explicitly confirms video is still stuck at seeking + readyState < 2.
      if (leadEdgeNudge && currentTime - start < 0.25 && end > currentTime + 0.04) {
        return Math.min(end, Math.max(currentTime + 0.04, start + 0.03))
      }
      return null
    }
    const gap = start - currentTime
    if (gap > 0.001 && gap <= maxGap && (candidate === null || start < candidate)) {
      candidate = Math.min(end, start + 0.03)
    }
  }
  return candidate
}

export async function loadHlsConstructor() {
  const mod = await import('hls.js')
  return mod.default
}
