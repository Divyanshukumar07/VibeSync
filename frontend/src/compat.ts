// Pure helpers and lazy loader for host-side audio compatibility playback (fMP4/HLS).
import type { MovieCompat } from './client'

export function compatPlaylistUrl(movieId: string, gen: number, viewer?: string, remoteDesktop = false): string {
  const prefix = remoteDesktop ? '/api/desktop/movie/' : '/api/movie/'
  const base = `${prefix}${movieId}/compat/g${gen}/index.m3u8`
  return viewer ? `${base}?viewer=${encodeURIComponent(viewer)}` : base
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

export async function loadHlsConstructor() {
  const mod = await import('hls.js/light')
  return mod.default
}
