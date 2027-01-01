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

export const MAX_VISIBLE_CAMERA_TILES = 6
export const MIN_CAMERA_TILE_WIDTH = 140
export const MIN_CAMERA_TILE_HEIGHT = 80
export const DEFAULT_CAMERA_TILE_WIDTH = 192
export const DEFAULT_CAMERA_TILE_HEIGHT = 108
export const MAX_CAMERA_TILE_WIDTH = 480
export const MAX_CAMERA_TILE_HEIGHT = 320

export function createDefaultCameraPreferences(): CameraPreferences {
  return {
    mode: 'all',
    selectedIds: [],
    hiddenIds: [],
    tiles: {},
    broadcasting: false,
  }
}

export function nextCameraZIndex(prefs: CameraPreferences): number {
  let highest = 0
  for (const tile of Object.values(prefs.tiles)) {
    if (tile.zIndex > highest) highest = tile.zIndex
  }
  return highest + 1
}

export function setCameraViewMode(prefs: CameraPreferences, mode: CameraViewMode): CameraPreferences {
  if (mode === 'all') {
    return { ...prefs, mode: 'all', hiddenIds: [] }
  }
  return { ...prefs, mode }
}

export function toggleCameraSelected(prefs: CameraPreferences, participantId: string): CameraPreferences {
  const already = prefs.selectedIds.includes(participantId)
  const selectedIds = already
    ? prefs.selectedIds.filter(id => id !== participantId)
    : [...prefs.selectedIds, participantId]
  const hiddenIds = already ? prefs.hiddenIds : prefs.hiddenIds.filter(id => id !== participantId)
  return { ...prefs, selectedIds, hiddenIds }
}

export function setCameraParticipantVisible(
  prefs: CameraPreferences,
  participantId: string,
  visible: boolean,
): CameraPreferences {
  if (visible) {
    const hiddenIds = prefs.hiddenIds.filter(id => id !== participantId)
    if (prefs.mode === 'hidden') {
      return { ...prefs, mode: 'selected', selectedIds: [participantId], hiddenIds }
    }
    if (prefs.mode === 'selected') {
      return {
        ...prefs,
        selectedIds: prefs.selectedIds.includes(participantId) ? prefs.selectedIds : [...prefs.selectedIds, participantId],
        hiddenIds,
      }
    }
    return { ...prefs, hiddenIds }
  }
  if (prefs.mode === 'selected') {
    return { ...prefs, selectedIds: prefs.selectedIds.filter(id => id !== participantId) }
  }
  return {
    ...prefs,
    hiddenIds: prefs.hiddenIds.includes(participantId) ? prefs.hiddenIds : [...prefs.hiddenIds, participantId],
  }
}

export function resolveVisibleCameraIds(
  prefs: CameraPreferences,
  activeIds: string[],
  canReceive: boolean,
  selfId?: string,
  maxVisible = MAX_VISIBLE_CAMERA_TILES,
): string[] {
  if (!canReceive || maxVisible <= 0 || prefs.mode === 'hidden') return []
  const seen = new Set<string>()
  const visible: string[] = []
  for (const id of activeIds) {
    if (!id || id === selfId || seen.has(id)) continue
    seen.add(id)
    if (isCameraTileVisible(prefs, id)) visible.push(id)
  }
  // Keep pinned favorites prioritized when active streams exceed safe UI capacity.
  const pinned: string[] = []
  const rest: string[] = []
  for (const id of visible) {
    if (prefs.tiles[id]?.pinned) pinned.push(id)
    else rest.push(id)
  }
  return [...pinned, ...rest].slice(0, maxVisible)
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

export function clampCameraTileRect(
  rect: CameraTileRect,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
  margin = 8,
): CameraTileRect {
  const safeW = Math.max(80 + margin * 2, Number.isFinite(containerWidth) ? containerWidth : 640)
  const usableH = Math.max(
    60 + margin * 2,
    (Number.isFinite(containerHeight) ? containerHeight : 360) - Math.max(0, bottomReserve),
  )
  const maxW = Math.min(MAX_CAMERA_TILE_WIDTH, Math.max(80, safeW - margin * 2))
  const maxH = Math.min(MAX_CAMERA_TILE_HEIGHT, Math.max(60, usableH - margin * 2))
  const minW = Math.min(MIN_CAMERA_TILE_WIDTH, maxW)
  const minH = Math.min(MIN_CAMERA_TILE_HEIGHT, maxH)
  const sized: CameraTileRect = {
    x: Number.isFinite(rect.x) ? rect.x : margin,
    y: Number.isFinite(rect.y) ? rect.y : margin,
    width: Math.min(maxW, Math.max(minW, Math.round(Number.isFinite(rect.width) ? rect.width : DEFAULT_CAMERA_TILE_WIDTH))),
    height: Math.min(maxH, Math.max(minH, Math.round(Number.isFinite(rect.height) ? rect.height : DEFAULT_CAMERA_TILE_HEIGHT))),
  }
  return clampTileRect(sized, safeW, usableH, margin)
}

export function defaultCameraTileRect(
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
  margin = 10,
  topReserve = 0,
): CameraTileRect {
  const safeW = Math.max(160, Number.isFinite(containerWidth) ? containerWidth : 640)
  const slot = Math.max(0, index)
  const col = slot % 2
  const row = Math.floor(slot / 2)
  const startY = Math.max(margin, topReserve)
  const raw: CameraTileRect = {
    x: safeW - DEFAULT_CAMERA_TILE_WIDTH - margin - col * (DEFAULT_CAMERA_TILE_WIDTH + 10),
    y: startY + row * (DEFAULT_CAMERA_TILE_HEIGHT + 10),
    width: DEFAULT_CAMERA_TILE_WIDTH,
    height: DEFAULT_CAMERA_TILE_HEIGHT,
  }
  return clampCameraTileRect(raw, containerWidth, containerHeight, bottomReserve, margin)
}

export function ensureCameraTileLayout(
  prefs: CameraPreferences,
  participantId: string,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
  topReserve = 0,
): CameraTileLayout {
  const existing = prefs.tiles[participantId]
  if (existing) {
    return { ...existing, ...clampCameraTileRect(existing, containerWidth, containerHeight, bottomReserve) }
  }
  const rect = defaultCameraTileRect(index, containerWidth, containerHeight, bottomReserve, 10, topReserve)
  return { participantId, pinned: false, zIndex: 0, ...rect }
}

export function toggleCameraPinned(
  prefs: CameraPreferences,
  participantId: string,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const current = ensureCameraTileLayout(prefs, participantId, index, containerWidth, containerHeight, bottomReserve)
  const nextPinned = !current.pinned
  return {
    ...prefs,
    tiles: {
      ...prefs.tiles,
      [participantId]: {
        ...current,
        pinned: nextPinned,
        zIndex: nextPinned ? nextCameraZIndex(prefs) : current.zIndex,
      },
    },
  }
}

export function floatCameraTile(
  prefs: CameraPreferences,
  participantId: string,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const current = ensureCameraTileLayout(prefs, participantId, index, containerWidth, containerHeight, bottomReserve)
  return {
    ...prefs,
    tiles: {
      ...prefs.tiles,
      [participantId]: { ...current, zIndex: nextCameraZIndex(prefs) },
    },
  }
}

export function dockCameraTile(prefs: CameraPreferences, participantId: string): CameraPreferences {
  if (!(participantId in prefs.tiles)) return prefs
  const tiles = { ...prefs.tiles }
  delete tiles[participantId]
  return { ...prefs, tiles }
}

export function bringCameraTileForward(
  prefs: CameraPreferences,
  participantId: string,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const current = ensureCameraTileLayout(prefs, participantId, index, containerWidth, containerHeight, bottomReserve)
  const nextZ = nextCameraZIndex(prefs)
  if (prefs.tiles[participantId] && current.zIndex === nextZ - 1 && Object.values(prefs.tiles).filter(t => t.zIndex === current.zIndex).length === 1) {
    return prefs
  }
  return {
    ...prefs,
    tiles: {
      ...prefs.tiles,
      [participantId]: { ...current, zIndex: nextZ },
    },
  }
}

export function moveCameraTile(
  prefs: CameraPreferences,
  participantId: string,
  x: number,
  y: number,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const current = ensureCameraTileLayout(prefs, participantId, index, containerWidth, containerHeight, bottomReserve)
  const nextRect = clampCameraTileRect({ ...current, x, y }, containerWidth, containerHeight, bottomReserve)
  return {
    ...prefs,
    tiles: {
      ...prefs.tiles,
      [participantId]: { ...current, ...nextRect },
    },
  }
}

export function moveCameraTileBy(
  prefs: CameraPreferences,
  participantId: string,
  dx: number,
  dy: number,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const current = ensureCameraTileLayout(prefs, participantId, index, containerWidth, containerHeight, bottomReserve)
  return moveCameraTile(prefs, participantId, current.x + dx, current.y + dy, index, containerWidth, containerHeight, bottomReserve)
}

export function resizeCameraTile(
  prefs: CameraPreferences,
  participantId: string,
  width: number,
  height: number,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const current = ensureCameraTileLayout(prefs, participantId, index, containerWidth, containerHeight, bottomReserve)
  const nextRect = clampCameraTileRect({ ...current, width, height }, containerWidth, containerHeight, bottomReserve)
  return {
    ...prefs,
    tiles: {
      ...prefs.tiles,
      [participantId]: { ...current, ...nextRect },
    },
  }
}

export function resizeCameraTileBy(
  prefs: CameraPreferences,
  participantId: string,
  dw: number,
  dh: number,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const current = ensureCameraTileLayout(prefs, participantId, index, containerWidth, containerHeight, bottomReserve)
  return resizeCameraTile(prefs, participantId, current.width + dw, current.height + dh, index, containerWidth, containerHeight, bottomReserve)
}

export function resetCameraTileLayout(
  prefs: CameraPreferences,
  participantId: string,
  index: number,
  containerWidth: number,
  containerHeight: number,
  bottomReserve = 0,
): CameraPreferences {
  const prev = prefs.tiles[participantId]
  const rect = defaultCameraTileRect(index, containerWidth, containerHeight, bottomReserve)
  return {
    ...prefs,
    tiles: {
      ...prefs.tiles,
      [participantId]: {
        participantId,
        pinned: prev?.pinned ?? false,
        zIndex: nextCameraZIndex(prefs),
        ...rect,
      },
    },
  }
}
