// Viewer-local choices are scoped to a movie and the last server revocation.
// Switching a viewer's audio track never alters room playback state, other viewers,
// volume, subtitle selection, or server FFmpeg processes.
import type { MediaPermissions } from './mediaPermissions'

function isAlternateAudioAllowed(mode?: MediaPermissions | null): boolean {
  return mode === 'audio-only' || mode === 'enable-both'
}

export type AudioTrack = {
  id: string
  index: number
  codec: string
  language?: string
  title?: string
  label: string
  default?: boolean
  channels?: number
  sampleRate?: number
  startTime?: number
  compatible?: boolean
}

export type HlsAudioTrackRef = {
  id?: number
  name?: string
  lang?: string
  url?: string
  default?: boolean
}

export function defaultAudioTrack(tracks: readonly AudioTrack[] | undefined, defaultAudio: number | undefined): AudioTrack | undefined {
  if (!tracks || tracks.length === 0) return undefined
  if (typeof defaultAudio === 'number' && defaultAudio >= 0 && defaultAudio < tracks.length) {
    return tracks[defaultAudio]
  }
  return tracks.find(t => t.default) ?? tracks[0]
}

export function formatAudioTrackOption(track: AudioTrack): string {
  return track.label || track.title || track.language || `Audio Track ${track.index + 1} · ${track.codec.toUpperCase()}`
}

export type AudioChoice = { movieId: string; lock: number; id: string }

export function personalTrack(choice: AudioChoice | null, movieId: string, lock: number,
  tracks: readonly AudioTrack[], mode: MediaPermissions): string {
  if (!choice || choice.movieId !== movieId || choice.lock !== lock || !isAlternateAudioAllowed(mode)) return ''
  return tracks.some(t => t.id === choice.id) ? choice.id : ''
}

export function resolveEffectiveAudioTrack(
  tracks: readonly AudioTrack[] | undefined,
  defaultAudio: number | undefined,
  savedTrackId: string | null | undefined,
  mode?: MediaPermissions | null,
): {
  allowed: boolean
  effectiveTrackId: string
  effectiveIndex: number
  label: string
} {
  const allowed = isAlternateAudioAllowed(mode)
  const fallback = defaultAudioTrack(tracks, defaultAudio)
  if (!fallback) {
    return { allowed, effectiveTrackId: '', effectiveIndex: 0, label: '' }
  }
  if (!allowed || !savedTrackId || !tracks) {
    return {
      allowed,
      effectiveTrackId: fallback.id,
      effectiveIndex: Math.max(0, tracks?.findIndex(t => t.id === fallback.id) ?? 0),
      label: formatAudioTrackOption(fallback),
    }
  }
  const idx = tracks.findIndex(t => t.id === savedTrackId)
  if (idx < 0) {
    return {
      allowed,
      effectiveTrackId: fallback.id,
      effectiveIndex: Math.max(0, tracks.findIndex(t => t.id === fallback.id)),
      label: formatAudioTrackOption(fallback),
    }
  }
  const chosen = tracks[idx]
  return {
    allowed,
    effectiveTrackId: chosen.id,
    effectiveIndex: idx,
    label: formatAudioTrackOption(chosen),
  }
}

/**
 * Extract the bare rendition asset ID ("a0".."a7") from an hls.js audio track URL
 * (ignoring path prefixes and query strings such as ?viewer=...).
 */
export function trackIdFromHlsUrl(url: string | undefined): string {
  if (!url) return ''
  const noQuery = url.split('?', 1)[0]
  const base = noQuery.split('/').pop() ?? ''
  const m = /^(a[0-7])\.m3u8$/.exec(base)
  return m ? m[1] : ''
}

/**
 * Find the matching index inside hls.audioTracks for a VibeSync rendition ID.
 * Prefers exact rendition URL matching ("a0.m3u8") over label matching so duplicate
 * or localized labels never select the wrong audio stream.
 */
export function findHlsAudioTrackIndex(
  hlsTracks: readonly HlsAudioTrackRef[],
  targetTrackId: string,
  targetLabel = '',
): number {
  if (!hlsTracks.length || !targetTrackId) return -1
  const byUrl = hlsTracks.findIndex(t => trackIdFromHlsUrl(t.url) === targetTrackId)
  if (byUrl >= 0) return byUrl
  if (targetLabel && hlsTracks.every(t => !trackIdFromHlsUrl(t.url))) {
    const byName = hlsTracks.findIndex(t => (t.name ?? '').trim() === targetLabel.trim())
    if (byName >= 0) return byName
  }
  return -1
}

/**
 * Only reload the master HLS playlist when alternate-audio permission genuinely flips
 * on a multi-audio movie; toggling subtitle permission must never disturb playback.
 */
export function shouldReloadMasterForPolicy(prevAllowed: boolean, nextAllowed: boolean, multiAudio: boolean): boolean {
  return multiAudio && prevAllowed !== nextAllowed
}
