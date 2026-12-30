export const HOLD_STOP_MS = 3000

export type HoldState = {
  active: boolean
  startedAt: number
  fired: boolean
  hinted: boolean
  locked: boolean
}

export function createHoldState(locked = false): HoldState {
  return { active: false, startedAt: 0, fired: false, hinted: false, locked }
}

export function holdStart(state: HoldState, now: number): HoldState {
  if (state.locked || state.active) return state
  return { ...state, active: true, startedAt: now, fired: false, hinted: false }
}

export function holdProgress(state: HoldState, now: number, durationMs = HOLD_STOP_MS): number {
  if (state.fired) return 1
  if (!state.active || durationMs <= 0) return 0
  return Math.min(1, Math.max(0, (now - state.startedAt) / durationMs))
}

export function holdRemainingSec(state: HoldState, now: number, durationMs = HOLD_STOP_MS): string {
  const elapsed = state.active ? Math.max(0, now - state.startedAt) : 0
  const rem = Math.max(0, durationMs - elapsed)
  return (rem / 1000).toFixed(1)
}

export function holdTick(
  state: HoldState,
  now: number,
  durationMs = HOLD_STOP_MS,
): { state: HoldState; fire: boolean } {
  if (!state.active || state.locked || state.fired) return { state, fire: false }
  if (now - state.startedAt >= durationMs) {
    return {
      state: { ...state, active: false, startedAt: 0, fired: true, hinted: false },
      fire: true,
    }
  }
  return { state, fire: false }
}

export function holdCancel(
  state: HoldState,
  now: number,
  showHintIfEarly = true,
  durationMs = HOLD_STOP_MS,
): HoldState {
  if (!state.active) return state
  const early = !state.fired && now - state.startedAt < durationMs
  return {
    ...state,
    active: false,
    startedAt: 0,
    hinted: showHintIfEarly && early ? true : state.hinted,
  }
}

export function holdToggleLock(state: HoldState): HoldState {
  return {
    ...state,
    active: false,
    startedAt: 0,
    fired: false,
    hinted: false,
    locked: !state.locked,
  }
}

export function holdShowHint(state: HoldState): HoldState {
  if (state.locked || state.active) return state
  return { ...state, hinted: true }
}

export function holdClearHint(state: HoldState): HoldState {
  if (!state.hinted) return state
  return { ...state, hinted: false }
}
