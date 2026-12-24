import { useEffect, useRef, useState } from 'react'
import { newStopLock, stopAction } from './movie'

export type MovieActionsProps = {
  selectedAt: number
  busy: boolean
  stop: () => void
  change?: () => void
}

// Mounted under the movie ID key. Confirmation never transfers to a new film.
export function MovieActions({ selectedAt, busy, stop, change, failed }: MovieActionsProps & { failed: boolean }) {
  const [lock, setLock] = useState(() => newStopLock(selectedAt))
  const stopButton = useRef<HTMLButtonElement>(null)
  const locked = lock.manual || Date.now() >= lock.lockAt
  const confirming = lock.confirming && !locked
  const hint = lock.armedUntil > Date.now()

  useEffect(() => {
    const deadline = lock.armedUntil || (!locked ? lock.lockAt : 0)
    if (!deadline) return
    const timer = window.setTimeout(() => {
      setLock(prev => prev === lock ? { ...prev, confirming: false, armedUntil: 0 } : prev)
    }, Math.max(0, deadline - Date.now()) + 1)
    return () => window.clearTimeout(timer)
  }, [lock, locked])

  function act(action: Parameters<typeof stopAction>[1]) {
    if (busy) return
    const result = stopAction(lock, action, Date.now())
    if (result === 'stop') {
      setLock({ ...lock, armedUntil: 0, confirming: false })
      stop()
    } else setLock(result)
    if (action === 'cancel') stopButton.current?.focus()
  }
  const label = locked ? 'Unlock Stop Movie' : 'Lock Stop Movie'
  return <div className="movie-actions" role="group" aria-label="Manage movie"
    onKeyDown={event => {
      if (event.repeat && (event.key === 'Enter' || event.key === ' ')) event.preventDefault()
      if (event.key === 'Escape' && (confirming || hint)) {
        event.stopPropagation()
        act('cancel')
      }
    }}>
    {change && <button type="button" disabled={busy} onClick={() => {
      setLock(prev => ({ ...prev, confirming: false, armedUntil: 0 }))
      change()
    }}>{failed ? 'Choose Another Movie' : 'Change Movie'}</button>}
    <div className="stop-group">
      <button ref={stopButton} type="button" disabled={busy} className="stop-movie"
        aria-describedby={hint ? 'stop-hint' : undefined} onClick={() => act('stop')}>Stop Movie</button>
      <button type="button" disabled={busy} className="stop-lock" title={label} aria-label={label}
        aria-pressed={locked} onClick={() => act('toggle')}>
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
          <rect x="4" y="10" width="16" height="12" rx="3" />
          <path d={locked ? 'M7 10V7a5 5 0 0 1 10 0v3' : 'M7 10V7a5 5 0 0 1 10 0'} />
          <path d="M12 15v3" />
        </svg>
        {locked ? 'Locked' : 'Unlocked'}
      </button>
    </div>
    {hint && <span className="stop-prompt" id="stop-hint" role="status">Double-tap Stop to stop the movie.</span>}
    {confirming && <div className="stop-prompt" role="group" aria-label="Confirm Stop Movie">
      <span>Stop this movie for everyone?</span>
      <button type="button" autoFocus onClick={() => act('cancel')}>Cancel</button>
      <button type="button" className="stop-movie" onClick={() => act('confirm')}>Confirm Stop</button>
    </div>}
  </div>
}
