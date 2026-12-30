import { useCallback, useEffect, useRef, useState } from 'react'
import {
  HOLD_STOP_MS,
  createHoldState,
  holdCancel,
  holdClearHint,
  holdProgress,
  holdRemainingSec,
  holdShowHint,
  holdStart,
  holdTick,
  holdToggleLock,
  type HoldState,
} from './holdToStop'

export type MovieActionsProps = {
  selectedAt: number
  busy: boolean
  stop: () => void
  change?: () => void
}

const HINT_TIMEOUT_MS = 2600
const POINTER_TOLERANCE_PX = 8

// Mounted under the movie ID key. Hold state and lock never transfer to a new film.
export function MovieActions({ busy, stop, change, failed }: MovieActionsProps & { failed: boolean }) {
  const [hold, setHold] = useState<HoldState>(() => createHoldState(false))
  const [now, setNow] = useState(0)
  const holdRef = useRef<HoldState>(hold)
  holdRef.current = hold
  const stopRef = useRef(stop)
  stopRef.current = stop
  const stopButtonRef = useRef<HTMLButtonElement>(null)
  const gestureFiredRef = useRef(false)
  const inputSourceRef = useRef<'pointer' | 'key' | null>(null)
  const pointerIdRef = useRef<number | null>(null)
  const rafRef = useRef(0)
  const hintTimerRef = useRef(0)

  const clearRaf = useCallback(() => {
    if (rafRef.current) {
      window.cancelAnimationFrame(rafRef.current)
      rafRef.current = 0
    }
  }, [])

  const scheduleHintClear = useCallback(() => {
    window.clearTimeout(hintTimerRef.current)
    hintTimerRef.current = window.setTimeout(() => {
      const next = holdClearHint(holdRef.current)
      if (next !== holdRef.current) {
        holdRef.current = next
        setHold(next)
      }
    }, HINT_TIMEOUT_MS)
  }, [])

  const cancelHold = useCallback((showHintIfEarly: boolean) => {
    clearRaf()
    inputSourceRef.current = null
    pointerIdRef.current = null
    const cur = holdRef.current
    if (!cur.active) return
    const t = performance.now()
    const next = holdCancel(cur, t, showHintIfEarly, HOLD_STOP_MS)
    holdRef.current = next
    setHold(next)
    setNow(t)
    if (next.hinted) scheduleHintClear()
  }, [clearRaf, scheduleHintClear])

  const triggerHint = useCallback(() => {
    const next = holdShowHint(holdRef.current)
    if (next !== holdRef.current) {
      holdRef.current = next
      setHold(next)
      scheduleHintClear()
    }
  }, [scheduleHintClear])

  const startHold = useCallback((source: 'pointer' | 'key', pointerId: number | null) => {
    if (busy || holdRef.current.locked || holdRef.current.active) return
    window.clearTimeout(hintTimerRef.current)
    gestureFiredRef.current = false
    inputSourceRef.current = source
    pointerIdRef.current = pointerId
    const t = performance.now()
    const next = holdStart(holdRef.current, t)
    if (next === holdRef.current) return
    holdRef.current = next
    setHold(next)
    setNow(t)

    const tick = () => {
      const cur = holdRef.current
      if (!cur.active || cur.locked) {
        rafRef.current = 0
        return
      }
      const tickNow = performance.now()
      const res = holdTick(cur, tickNow, HOLD_STOP_MS)
      setNow(tickNow)
      if (res.fire && !gestureFiredRef.current) {
        gestureFiredRef.current = true
        rafRef.current = 0
        inputSourceRef.current = null
        pointerIdRef.current = null
        holdRef.current = res.state
        setHold(res.state)
        stopRef.current()
        return
      }
      if (res.state !== cur) {
        holdRef.current = res.state
        setHold(res.state)
      }
      rafRef.current = window.requestAnimationFrame(tick)
    }
    clearRaf()
    rafRef.current = window.requestAnimationFrame(tick)
  }, [busy, clearRaf])

  // Cancel immediately if busy becomes true while holding.
  useEffect(() => {
    if (busy && holdRef.current.active) cancelHold(false)
  }, [busy, cancelHold])

  // Cancel cleanly on pointer release/cancel anywhere, drag-outside (touch-safe), blur, or hidden tab.
  useEffect(() => {
    if (!hold.active) return
    const onPointerUp = (event: PointerEvent) => {
      if (inputSourceRef.current === 'pointer' && (pointerIdRef.current === null || event.pointerId === pointerIdRef.current)) {
        cancelHold(true)
      }
    }
    const onPointerCancel = (event: PointerEvent) => {
      if (inputSourceRef.current === 'pointer' && (pointerIdRef.current === null || event.pointerId === pointerIdRef.current)) {
        cancelHold(false)
      }
    }
    const onPointerMove = (event: PointerEvent) => {
      if (inputSourceRef.current !== 'pointer' || (pointerIdRef.current !== null && event.pointerId !== pointerIdRef.current)) return
      const rect = stopButtonRef.current?.getBoundingClientRect()
      if (!rect) return
      const outside =
        event.clientX < rect.left - POINTER_TOLERANCE_PX ||
        event.clientX > rect.right + POINTER_TOLERANCE_PX ||
        event.clientY < rect.top - POINTER_TOLERANCE_PX ||
        event.clientY > rect.bottom + POINTER_TOLERANCE_PX
      if (outside) cancelHold(true)
    }
    const onBlur = () => cancelHold(false)
    const onVisibility = () => {
      if (document.hidden) cancelHold(false)
    }
    window.addEventListener('pointerup', onPointerUp, true)
    window.addEventListener('pointercancel', onPointerCancel, true)
    window.addEventListener('pointermove', onPointerMove, true)
    window.addEventListener('blur', onBlur)
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      window.removeEventListener('pointerup', onPointerUp, true)
      window.removeEventListener('pointercancel', onPointerCancel, true)
      window.removeEventListener('pointermove', onPointerMove, true)
      window.removeEventListener('blur', onBlur)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [hold.active, cancelHold])

  useEffect(() => () => {
    clearRaf()
    window.clearTimeout(hintTimerRef.current)
  }, [clearRaf])

  const progress = hold.active ? holdProgress(hold, now, HOLD_STOP_MS) : 0
  const remaining = hold.active ? holdRemainingSec(hold, now, HOLD_STOP_MS) : ''
  const lockLabel = hold.locked ? 'Unlock Hold to Stop' : 'Lock Hold to Stop'

  return <div className="movie-actions" role="group" aria-label="Manage movie">
    {change && <button type="button" disabled={busy} onClick={() => {
      cancelHold(false)
      change()
    }}>{failed ? 'Choose Another Movie' : 'Change Movie'}</button>}
    <div className="stop-group">
      <button
        ref={stopButtonRef}
        type="button"
        disabled={busy || hold.locked}
        className={'stop-movie hold-stop-btn' + (hold.active ? ' holding' : '')}
        data-testid="hold-stop-btn"
        data-holding={hold.active ? 'true' : 'false'}
        data-locked={hold.locked ? 'true' : 'false'}
        data-progress={progress.toFixed(3)}
        aria-label={hold.locked ? 'Stop movie locked' : hold.active ? `Holding to stop, ${remaining} seconds remaining` : 'Hold for 3 seconds to stop the movie'}
        aria-describedby={hold.hinted ? 'stop-hint' : undefined}
        title={hold.locked ? 'Unlock to allow Hold to Stop' : 'Hold for 3 seconds to stop the movie for everyone'}
        onContextMenu={e => e.preventDefault()}
        onPointerDown={e => {
          if (e.pointerType === 'mouse' && e.button !== 0) return
          e.stopPropagation()
          startHold('pointer', e.pointerId)
        }}
        onPointerLeave={() => {
          if (inputSourceRef.current === 'pointer') cancelHold(true)
        }}
        onKeyDown={e => {
          if (e.key === 'Escape' && (holdRef.current.active || holdRef.current.hinted)) {
            e.preventDefault()
            e.stopPropagation()
            cancelHold(false)
            const next = holdClearHint(holdRef.current)
            holdRef.current = next
            setHold(next)
            return
          }
          if (e.key !== 'Enter' && e.key !== ' ') return
          e.preventDefault()
          e.stopPropagation()
          if (e.repeat) return
          startHold('key', null)
        }}
        onKeyUp={e => {
          if (e.key !== 'Enter' && e.key !== ' ') return
          e.preventDefault()
          e.stopPropagation()
          if (inputSourceRef.current === 'key') cancelHold(true)
        }}
        onBlur={() => {
          if (inputSourceRef.current === 'key') cancelHold(false)
        }}
        onClick={e => {
          e.preventDefault()
          if (!busy && !holdRef.current.locked && !holdRef.current.active && !gestureFiredRef.current) {
            triggerHint()
          }
        }}
      >
        <span className="hold-stop-fill" style={{ transform: `scaleX(${progress})` }} aria-hidden="true" />
        <span className="hold-stop-label">
          <svg width="11" height="11" viewBox="0 0 12 12" fill="currentColor" aria-hidden="true">
            <rect x="1.5" y="1.5" width="9" height="9" rx="1.8" />
          </svg>
          {hold.active ? `Hold ${remaining}s…` : 'Hold to Stop'}
        </span>
      </button>
      <button
        type="button"
        disabled={busy}
        className="stop-lock"
        title={lockLabel}
        aria-label={lockLabel}
        aria-pressed={hold.locked}
        onClick={() => {
          clearRaf()
          window.clearTimeout(hintTimerRef.current)
          inputSourceRef.current = null
          pointerIdRef.current = null
          gestureFiredRef.current = false
          const next = holdToggleLock(holdRef.current)
          holdRef.current = next
          setHold(next)
          setNow(performance.now())
        }}
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
          <rect x="4" y="10" width="16" height="12" rx="3" />
          <path d={hold.locked ? 'M7 10V7a5 5 0 0 1 10 0v3' : 'M7 10V7a5 5 0 0 1 10 0'} />
          <path d="M12 15v3" />
        </svg>
        {hold.locked ? 'Locked' : 'Unlocked'}
      </button>
    </div>
    {hold.hinted && <span className="stop-prompt hold-stop-hint" id="stop-hint" role="status">Hold for 3 seconds to stop the movie.</span>}
  </div>
}
