// Pure math helpers for YouTube-style continuous pinch-to-zoom, panning, and Fit/Fill video framing.

export const MIN_ZOOM = 1
export const MAX_ZOOM = 3
export const ZOOM_EPS = 0.005
export const PAN_DRAG_THRESHOLD_PX = 6

export type FitMode = 'fit' | 'fill'

export type VideoZoomState = {
  fitMode: FitMode
  scale: number
  tx: number
  ty: number
}

export const DEFAULT_ZOOM_STATE: VideoZoomState = {
  fitMode: 'fit',
  scale: 1,
  tx: 0,
  ty: 0,
}

export type Point = { x: number; y: number }

export function touchDistance(a: Point, b: Point): number {
  return Math.hypot(b.x - a.x, b.y - a.y)
}

export function touchMidpoint(a: Point, b: Point): Point {
  return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 }
}

/**
 * Unscaled rendered dimensions of the video imagery inside the surface bounds,
 * preserving natural aspect ratio for both Fit (contain) and Fill (cover).
 */
export function drawnVideoSize(
  surfaceW: number,
  surfaceH: number,
  videoW: number,
  videoH: number,
  fitMode: FitMode,
): { width: number; height: number } {
  if (!Number.isFinite(surfaceW) || !Number.isFinite(surfaceH) || surfaceW <= 0 || surfaceH <= 0) {
    return { width: 0, height: 0 }
  }
  if (!Number.isFinite(videoW) || !Number.isFinite(videoH) || videoW <= 0 || videoH <= 0) {
    return { width: surfaceW, height: surfaceH }
  }
  const natRatio = videoW / videoH
  const boxRatio = surfaceW / surfaceH
  const fitByWidth = fitMode === 'fill' ? natRatio < boxRatio : natRatio > boxRatio
  if (fitByWidth) {
    return { width: surfaceW, height: surfaceW / natRatio }
  }
  return { width: surfaceH * natRatio, height: surfaceH }
}

/**
 * Clamp translation offsets so zoomed imagery never exposes unnecessary empty
 * space beyond what is mathematically required at the current scale.
 */
export function clampZoomTranslation(
  tx: number,
  ty: number,
  scale: number,
  surfaceW: number,
  surfaceH: number,
  videoW: number,
  videoH: number,
  fitMode: FitMode,
): { tx: number; ty: number } {
  const safeScale = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, Number.isFinite(scale) ? scale : 1))
  if (safeScale <= MIN_ZOOM + ZOOM_EPS) {
    return { tx: 0, ty: 0 }
  }
  const drawn = drawnVideoSize(surfaceW, surfaceH, videoW, videoH, fitMode)
  const maxTx = Math.max(0, (drawn.width * safeScale - surfaceW) / 2)
  const maxTy = Math.max(0, (drawn.height * safeScale - surfaceH) / 2)
  const safeTx = Number.isFinite(tx) ? tx : 0
  const safeTy = Number.isFinite(ty) ? ty : 0
  return {
    tx: roundPx(Math.min(maxTx, Math.max(-maxTx, safeTx))),
    ty: roundPx(Math.min(maxTy, Math.max(-maxTy, safeTy))),
  }
}

export function clampZoomState(
  state: VideoZoomState,
  surfaceW: number,
  surfaceH: number,
  videoW: number,
  videoH: number,
): VideoZoomState {
  const rawScale = Number.isFinite(state.scale) ? Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, state.scale)) : 1
  if (rawScale <= MIN_ZOOM + ZOOM_EPS) {
    return { fitMode: state.fitMode, scale: 1, tx: 0, ty: 0 }
  }
  const clamped = clampZoomTranslation(state.tx, state.ty, rawScale, surfaceW, surfaceH, videoW, videoH, state.fitMode)
  return { fitMode: state.fitMode, scale: roundScale(rawScale), tx: clamped.tx, ty: clamped.ty }
}

/**
 * Compute continuous zoom and translation during a two-finger pinch gesture,
 * anchoring the video imagery under the midpoint between the fingers.
 * Midpoint arguments are expressed relative to the surface center.
 */
export function computePinchState(
  startState: VideoZoomState,
  startDist: number,
  currentDist: number,
  startMidFromCenter: Point,
  currentMidFromCenter: Point,
  surfaceW: number,
  surfaceH: number,
  videoW: number,
  videoH: number,
): VideoZoomState {
  if (!Number.isFinite(startDist) || startDist <= 0 || !Number.isFinite(currentDist) || currentDist <= 0) {
    return clampZoomState(startState, surfaceW, surfaceH, videoW, videoH)
  }
  const nextScale = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, startState.scale * (currentDist / startDist)))
  if (nextScale <= MIN_ZOOM + ZOOM_EPS) {
    return { fitMode: startState.fitMode, scale: 1, tx: 0, ty: 0 }
  }
  // Point on unscaled video imagery (relative to center) that sat under the initial midpoint.
  const vx = (startMidFromCenter.x - startState.tx) / startState.scale
  const vy = (startMidFromCenter.y - startState.ty) / startState.scale
  // Keep that exact point under the current midpoint as the fingers spread/pinch/move.
  const nextTx = currentMidFromCenter.x - vx * nextScale
  const nextTy = currentMidFromCenter.y - vy * nextScale
  const clamped = clampZoomTranslation(nextTx, nextTy, nextScale, surfaceW, surfaceH, videoW, videoH, startState.fitMode)
  return {
    fitMode: startState.fitMode,
    scale: roundScale(nextScale),
    tx: clamped.tx,
    ty: clamped.ty,
  }
}

export function isZoomActive(state: VideoZoomState): boolean {
  return state.scale > MIN_ZOOM + ZOOM_EPS || state.fitMode === 'fill'
}

export function isZoomScaled(state: VideoZoomState): boolean {
  return state.scale > MIN_ZOOM + ZOOM_EPS
}

export function videoTransformCss(state: VideoZoomState): string {
  if (state.scale <= MIN_ZOOM + ZOOM_EPS && state.tx === 0 && state.ty === 0) return ''
  return `translate3d(${state.tx}px, ${state.ty}px, 0) scale(${state.scale})`
}

function roundPx(v: number): number {
  return Math.round(v * 100) / 100
}

function roundScale(v: number): number {
  return Math.round(v * 1000) / 1000
}
