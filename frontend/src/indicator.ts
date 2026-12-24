// Pure helpers and persistence for VibeSync's app-owned floating green status indicator.

export const INDICATOR_STORAGE_KEY = 'vibesync.quietIndicator.v1'
export const INDICATOR_DRAG_THRESHOLD_PX = 6
export const INDICATOR_MARGIN_PX = 12
export const INDICATOR_BOTTOM_RESERVE_PX = 76

export type IndicatorPrefs = {
  visible: boolean
  xRatio?: number
  yRatio?: number
}

export type IndicatorPosition = { x: number; y: number }

type StorageLike = Pick<Storage, 'getItem' | 'setItem'>

function clampRatio(v: unknown): number | undefined {
  if (typeof v !== 'number' || !Number.isFinite(v)) return undefined
  return Math.min(1, Math.max(0, v))
}

export function loadIndicatorPrefs(storage?: StorageLike | null): IndicatorPrefs {
  const store = storage === undefined ? (typeof localStorage !== 'undefined' ? localStorage : null) : storage
  if (!store) return { visible: true }
  try {
    const raw = store.getItem(INDICATOR_STORAGE_KEY)
    if (!raw) return { visible: true }
    const parsed = JSON.parse(raw) as Partial<IndicatorPrefs> | null
    if (!parsed || typeof parsed !== 'object') return { visible: true }
    return {
      visible: parsed.visible !== false,
      xRatio: clampRatio(parsed.xRatio),
      yRatio: clampRatio(parsed.yRatio),
    }
  } catch {
    return { visible: true }
  }
}

export function saveIndicatorPrefs(prefs: IndicatorPrefs, storage?: StorageLike | null): void {
  const store = storage === undefined ? (typeof localStorage !== 'undefined' ? localStorage : null) : storage
  if (!store) return
  try {
    const clean: IndicatorPrefs = { visible: prefs.visible !== false }
    const xRatio = clampRatio(prefs.xRatio)
    const yRatio = clampRatio(prefs.yRatio)
    if (xRatio !== undefined && yRatio !== undefined) {
      clean.xRatio = xRatio
      clean.yRatio = yRatio
    }
    store.setItem(INDICATOR_STORAGE_KEY, JSON.stringify(clean))
  } catch {
    // Ignore storage quota or private-mode restrictions.
  }
}

export function clampIndicatorPosition(
  pos: IndicatorPosition,
  dotWidth: number,
  dotHeight: number,
  boundsWidth: number,
  boundsHeight: number,
  margin = INDICATOR_MARGIN_PX,
  bottomReserve = INDICATOR_BOTTOM_RESERVE_PX,
): IndicatorPosition {
  const safeBottom = Math.max(margin, bottomReserve)
  const maxX = Math.max(margin, boundsWidth - dotWidth - margin)
  const maxY = Math.max(margin, boundsHeight - dotHeight - safeBottom)
  return {
    x: Math.min(maxX, Math.max(margin, Math.round(pos.x))),
    y: Math.min(maxY, Math.max(margin, Math.round(pos.y))),
  }
}

export function resolveIndicatorPosition(
  prefs: IndicatorPrefs,
  dotWidth: number,
  dotHeight: number,
  boundsWidth: number,
  boundsHeight: number,
  margin = INDICATOR_MARGIN_PX,
  bottomReserve = INDICATOR_BOTTOM_RESERVE_PX,
): IndicatorPosition {
  const safeBottom = Math.max(margin, bottomReserve)
  const maxX = Math.max(margin, boundsWidth - dotWidth - margin)
  const maxY = Math.max(margin, boundsHeight - dotHeight - safeBottom)
  if (prefs.xRatio === undefined || prefs.yRatio === undefined) {
    return { x: Math.round(maxX), y: Math.round(margin) }
  }
  const x = margin + prefs.xRatio * (maxX - margin)
  const y = margin + prefs.yRatio * (maxY - margin)
  return clampIndicatorPosition({ x, y }, dotWidth, dotHeight, boundsWidth, boundsHeight, margin, bottomReserve)
}

export function toIndicatorRatios(
  pos: IndicatorPosition,
  dotWidth: number,
  dotHeight: number,
  boundsWidth: number,
  boundsHeight: number,
  margin = INDICATOR_MARGIN_PX,
  bottomReserve = INDICATOR_BOTTOM_RESERVE_PX,
): { xRatio: number; yRatio: number } {
  const clamped = clampIndicatorPosition(pos, dotWidth, dotHeight, boundsWidth, boundsHeight, margin, bottomReserve)
  const safeBottom = Math.max(margin, bottomReserve)
  const spanX = Math.max(0, boundsWidth - dotWidth - margin - margin)
  const spanY = Math.max(0, boundsHeight - dotHeight - safeBottom - margin)
  return {
    xRatio: spanX > 0 ? Math.min(1, Math.max(0, (clamped.x - margin) / spanX)) : 1,
    yRatio: spanY > 0 ? Math.min(1, Math.max(0, (clamped.y - margin) / spanY)) : 0,
  }
}

export function isDragMovement(
  startX: number,
  startY: number,
  curX: number,
  curY: number,
  threshold = INDICATOR_DRAG_THRESHOLD_PX,
): boolean {
  return Math.hypot(curX - startX, curY - startY) >= threshold
}
