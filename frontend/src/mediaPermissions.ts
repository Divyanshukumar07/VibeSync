// Pure helpers and constants for SRS v2.7 host-only four-mode Media Permissions.
// Changing policy never alters playback synchronization or audio track processing (Phase 3).

export type MediaPermissions =
  | 'disable-both'
  | 'audio-only'
  | 'subtitles-only'
  | 'enable-both'

export const DEFAULT_MEDIA_PERMISSIONS: MediaPermissions = 'subtitles-only'

export type MediaPermissionOption = {
  value: MediaPermissions
  label: string
  description: string
}

export const MEDIA_PERMISSION_OPTIONS: readonly MediaPermissionOption[] = [
  {
    value: 'disable-both',
    label: 'Disable Both',
    description: 'Room default audio only; VibeSync subtitles disabled.',
  },
  {
    value: 'audio-only',
    label: 'Different Audio Only',
    description: 'Alternate audio allowed (Phase 3); VibeSync subtitles disabled.',
  },
  {
    value: 'subtitles-only',
    label: 'Subtitles Only',
    description: 'Room default audio; each viewer chooses subtitles (default).',
  },
  {
    value: 'enable-both',
    label: 'Enable Both',
    description: 'Alternate audio (Phase 3) and viewer subtitles allowed.',
  },
] as const

export function normalizeMediaPermissions(value?: string | null): MediaPermissions {
  switch (value) {
    case 'disable-both':
    case 'audio-only':
    case 'subtitles-only':
    case 'enable-both':
      return value
    default:
      return DEFAULT_MEDIA_PERMISSIONS
  }
}

export function canSelectAlternateAudio(mode?: MediaPermissions | null): boolean {
  const effective = normalizeMediaPermissions(mode)
  return effective === 'audio-only' || effective === 'enable-both'
}

export function canSelectSubtitles(mode?: MediaPermissions | null): boolean {
  const effective = normalizeMediaPermissions(mode)
  return effective === 'subtitles-only' || effective === 'enable-both'
}

export function mediaPermissionLabel(mode?: MediaPermissions | null): string {
  const effective = normalizeMediaPermissions(mode)
  return MEDIA_PERMISSION_OPTIONS.find(o => o.value === effective)?.label ?? 'Subtitles Only'
}

/**
 * Resolve effective displayed subtitle selection under room policy without erasing
 * the viewer's saved preference so it restores automatically when re-enabled.
 */
export function resolveSubtitleDisplay(savedSelection: string, mode?: MediaPermissions | null): {
  allowed: boolean
  effectiveSelection: string
} {
  const allowed = canSelectSubtitles(mode)
  return { allowed, effectiveSelection: allowed ? savedSelection : 'off' }
}
