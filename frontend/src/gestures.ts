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
