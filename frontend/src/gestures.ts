export type TapSide = -1 | 1

export type TapArbitratorOptions = {
  delayMs?: number
  setTimer?: (fn: () => void, ms: number) => unknown
  clearTimer?: (id: unknown) => void
  onSingleTap: () => void
  onDoubleTap: (side: TapSide) => void
}

/**
 * Arbitrates single-tap play/pause vs double-tap seek so a double tap on the
 * same side cancels the pending single tap and never toggles play/pause.
 */
export function createTapArbitrator(options: TapArbitratorOptions) {
  const delayMs = options.delayMs ?? 250
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer ?? (id => clearTimeout(id as ReturnType<typeof setTimeout>))
  let timer: unknown = undefined
  let pendingSide: TapSide | null = null

  function cancel() {
    if (timer !== undefined) {
      clearTimer(timer)
      timer = undefined
    }
    pendingSide = null
  }

  function tap(side: TapSide, allowed: boolean) {
    if (!allowed) {
      cancel()
      return
    }
    if (timer !== undefined && pendingSide === side) {
      cancel()
      options.onDoubleTap(side)
      return
    }
    cancel()
    pendingSide = side
    timer = setTimer(() => {
      timer = undefined
      pendingSide = null
      options.onSingleTap()
    }, delayMs)
  }

  return { tap, cancel }
}

export type SurfacePointerOutcome = 'tap' | 'wake-only' | 'ignore'

export type SurfacePointerDown = {
  pointerId: number
  pointerType: string
  isFullscreen: boolean
  controlsHidden: boolean
  blocked?: boolean
}

/**
 * Snapshots control visibility on pointerdown so React re-renders between
 * pointerdown (which reveals controls) and pointerup cannot turn a fullscreen
 * wake-up touch into a play/pause tap. Also suppresses multi-touch gestures.
 */
export function createSurfacePointerTracker() {
  const active = new Map<number, { wakeOnly: boolean }>()
  let multiTouch = false

  function pointerDown(input: SurfacePointerDown) {
    if (input.blocked) return
    const wakeOnly = input.controlsHidden && input.isFullscreen && input.pointerType === 'touch'
    active.set(input.pointerId, { wakeOnly })
    if (active.size > 1) multiTouch = true
  }

  function pointerUp(pointerId: number): SurfacePointerOutcome {
    const entry = active.get(pointerId)
    active.delete(pointerId)
    const wasMultiTouch = multiTouch
    if (active.size === 0) multiTouch = false
    if (!entry || wasMultiTouch) return 'ignore'
    return entry.wakeOnly ? 'wake-only' : 'tap'
  }

  function pointerCancel(pointerId: number) {
    active.delete(pointerId)
    if (active.size === 0) multiTouch = false
  }

  function reset() {
    active.clear()
    multiTouch = false
  }

  return { pointerDown, pointerUp, pointerCancel, reset }
}
