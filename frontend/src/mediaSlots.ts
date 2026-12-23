// Minimal Milestone 3B (voice) and 3C (camera) state and layout boundaries.
// No WebRTC, simulated streams, or non-functional UI controls live here.

export type ListeningMode = 'normal' | 'deafened' | 'selective'

export type VoiceMixPreferences = {
  mode: ListeningMode
  /** Per-participant local gain (0..100); never alters remote transmit level or movie volume. */
  volumes: Record<string, number>
  muted: Record<string, boolean>
  /** Exceptions heard while in selective listening mode. */
  selectedIds: string[]
  /** Outgoing microphone state; strictly independent of listening mode / deafen. */
  micMuted: boolean
}

export type CameraViewMode = 'all' | 'hidden' | 'selected'

export type CameraTileRect = {
  x: number
  y: number
  width: number
  height: number
}

export type CameraTileLayout = CameraTileRect & {
  participantId: string
  pinned: boolean
  zIndex: number
}

export type CameraPreferences = {
  mode: CameraViewMode
  selectedIds: string[]
  hiddenIds: string[]
  tiles: Record<string, CameraTileLayout>
  /** Outgoing camera broadcast state; strictly independent of viewing mode. */
  broadcasting: boolean
}

/** Return effective listener gain (0..100) without mutating saved per-person volumes. */
export function resolveEffectiveVoiceVolume(prefs: VoiceMixPreferences, participantId: string): number {
  if (prefs.mode === 'deafened') return 0
  if (prefs.mode === 'selective' && !prefs.selectedIds.includes(participantId)) return 0
  if (prefs.muted[participantId]) return 0
  const saved = prefs.volumes[participantId] ?? 100
  return Math.max(0, Math.min(100, saved))
}

/** Determine whether a remote camera tile is visible for the local viewer. */
export function isCameraTileVisible(prefs: CameraPreferences, participantId: string): boolean {
  if (prefs.mode === 'hidden') return false
  if (prefs.hiddenIds.includes(participantId)) return false
  if (prefs.mode === 'selected') return prefs.selectedIds.includes(participantId)
  return true
}

/** Clamp a draggable/resizable camera tile rect strictly inside the viewport. */
export function clampTileRect(
  rect: CameraTileRect,
  viewportWidth: number,
  viewportHeight: number,
  margin = 8,
): CameraTileRect {
  const maxWidth = Math.max(80, viewportWidth - margin * 2)
  const maxHeight = Math.max(60, viewportHeight - margin * 2)
  const width = Math.min(maxWidth, Math.max(80, Math.round(rect.width)))
  const height = Math.min(maxHeight, Math.max(60, Math.round(rect.height)))
  const maxX = Math.max(margin, viewportWidth - width - margin)
  const maxY = Math.max(margin, viewportHeight - height - margin)
  return {
    x: Math.min(maxX, Math.max(margin, Math.round(rect.x))),
    y: Math.min(maxY, Math.max(margin, Math.round(rect.y))),
    width,
    height,
  }
}
