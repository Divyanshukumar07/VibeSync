import { useEffect, useId, useRef, useState } from 'react'
import type { Member, RoomNotification } from './client'
import {
  chimePeakGain,
  clampNotificationVolume,
  formatNotificationVolume,
  loadNotificationMuted,
  loadNotificationVolume,
  saveNotificationMuted,
  saveNotificationVolume,
  shouldPlayChime,
} from './notificationAudio'
import './notifications.css'

const timestamp = new Intl.DateTimeFormat('en-IN', { timeZone: 'Asia/Kolkata', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: true })
const empty: RoomNotification[] = []

function description(event: RoomNotification) {
  switch (event.kind) {
    case 'join-requested': return `${event.name} requested to join`
    case 'join-accepted': return `${event.name} joined the room`
    case 'join-rejected': return `${event.name} was declined`
    case 'departure': return `${event.name} left the room`
    case 'disconnect': return `${event.name} disconnected`
    case 'reconnect': return `${event.name} reconnected`
    case 'permission-changed': return `${event.name}: permissions updated`
    default: return 'Room updated'
  }
}

function chime(context: AudioContext, volume: number) {
  const peak = chimePeakGain(volume, false)
  if (context.state !== 'running' || peak <= 0) return
  const now = context.currentTime
  const floor = Math.min(0.0001, peak * 0.01)
  for (const [frequency, delay] of [[660, 0], [880, 0.12]]) {
    const oscillator = context.createOscillator(), gain = context.createGain()
    oscillator.type = 'sine'; oscillator.frequency.value = frequency
    gain.gain.setValueAtTime(0, now + delay)
    gain.gain.linearRampToValueAtTime(peak, now + delay + 0.025)
    gain.gain.exponentialRampToValueAtTime(floor, now + delay + 0.22)
    oscillator.connect(gain).connect(context.destination)
    oscillator.start(now + delay); oscillator.stop(now + delay + 0.23)
    oscillator.onended = () => { oscillator.disconnect(); gain.disconnect() }
  }
}

// Keep read/chime state in Room so changing movies does not reset notifications.
export function useNotifications(events = empty) {
  const [open, setOpen] = useState(false)
  const [readThrough, setReadThrough] = useState(0)
  const [muted, setMuted] = useState(() => loadNotificationMuted())
  const [volume, setVolumeState] = useState(() => loadNotificationVolume())
  const seen = useRef<number | undefined>(undefined)
  const audio = useRef<AudioContext | null>(null)
  const latest = events.at(-1)?.id ?? 0
  const unread = events.filter(event => event.id > readThrough).length
  const audible = shouldPlayChime(volume, muted)
  useEffect(() => {
    if (seen.current !== undefined && latest > seen.current && audible && audio.current) chime(audio.current, volume)
    seen.current = latest
    if (open) setReadThrough(latest)
  }, [latest, audible, volume, open])
  useEffect(() => {
    // Web audio requires a local gesture on many browsers. No external asset.
    const unlock = () => {
      if (!audible) return
      try {
        audio.current ??= new AudioContext()
        if (audio.current.state === 'suspended') void audio.current.resume().catch(() => {})
      } catch { /* Audio is optional on this browser. */ }
    }
    // Capture phase ensures gestures inside .movie-controls / .notification-panel (which stop propagation) still unlock chimes.
    window.addEventListener('pointerdown', unlock, true)
    window.addEventListener('keydown', unlock, true)
    return () => { window.removeEventListener('pointerdown', unlock, true); window.removeEventListener('keydown', unlock, true) }
  }, [audible])
  useEffect(() => () => { void audio.current?.close().catch(() => {}); audio.current = null }, [])
  function mute(value: boolean) {
    setMuted(value)
    saveNotificationMuted(value)
  }
  function setVolume(value: number) {
    const next = clampNotificationVolume(value)
    setVolumeState(next)
    saveNotificationVolume(next)
  }
  function toggle() { setOpen(!open); if (!open) setReadThrough(latest) }
  function close() { setOpen(false) }
  function openPanel() { setOpen(true); setReadThrough(latest) }
  return { open, openPanel, close, toggle, unread, muted, mute, volume, setVolume, events }
}

export function NotificationsTrigger({ state, pendingCount = 0 }: { state: ReturnType<typeof useNotifications>; pendingCount?: number }) {
  return <button
    type="button"
    className="dock-icon notification-trigger"
    aria-label={`Notifications${state.unread ? `, ${state.unread} unread` : ''}${pendingCount ? `, ${pendingCount} pending` : ''}`}
    aria-expanded={state.open}
    onClick={state.toggle}
  >
    <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true"><path d="M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9M10 21h4"/></svg>
    {state.unread > 0 && <span className="unread-dot" data-testid="notification-unread" />}
  </button>
}

export function NotificationsPanel({ state, waiting, decide, disabled, error }: {
  state: ReturnType<typeof useNotifications>; waiting: Member[]; decide?: (id: string, action: string) => void; disabled: boolean; error: string
}) {
  const volumeId = useId()
  if (!state.open) return null
  const volumePct = Math.round(clampNotificationVolume(state.volume) * 100)
  const volumeText = formatNotificationVolume(state.volume, state.muted)
  return <section
    className="notification-panel"
    aria-label="Room notifications"
    onPointerDown={event => event.stopPropagation()}
    onPointerUp={event => event.stopPropagation()}
    onClick={event => event.stopPropagation()}
    onKeyDown={event => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        state.close()
      }
    }}
  >
    <div className="notification-heading"><h2>Notifications</h2><button type="button" aria-label="Close notifications" onClick={state.close}>×</button></div>
    <label className="notification-mute"><input type="checkbox" checked={state.muted} onChange={e => state.mute(e.target.checked)} /> Mute chime</label>
    <div className="notification-volume">
      <label htmlFor={volumeId}>Chime volume</label>
      <input
        id={volumeId}
        data-testid="notification-volume"
        type="range"
        min="0"
        max="100"
        step="5"
        value={volumePct}
        aria-label="Notification chime volume"
        aria-valuetext={volumeText}
        onChange={e => state.setVolume(Number(e.target.value) / 100)}
      />
      <output htmlFor={volumeId} data-testid="notification-volume-value">{volumeText}</output>
    </div>
    {error && <p className="error" role="alert">{error}</p>}
    {decide && waiting.length > 0 && <section aria-label="Pending join requests">
      {waiting.map(person => <div className="notification-request" key={person.id}><strong>{person.name}</strong><div className="actions">
        <button type="button" aria-label={`Reject ${person.name}`} disabled={disabled} onClick={() => decide(person.id, 'reject')}>Reject</button>
        <button type="button" aria-label={`Accept ${person.name}`} disabled={disabled} className="primary" onClick={() => decide(person.id, 'accept')}>Accept</button>
      </div></div>)}
    </section>}
    {state.events.length === 0 && <p>No room notifications yet.</p>}
    <ol className="notification-history">{[...state.events].reverse().map(event => <li key={event.id}><span>{description(event)}</span><small>{timestamp.format(event.at)} IST</small></li>)}</ol>
  </section>
}

export function Notifications({ state, waiting, decide, disabled, error }: {
  state: ReturnType<typeof useNotifications>; waiting: Member[]; decide?: (id: string, action: string) => void; disabled: boolean; error: string
}) {
  return <div className="notifications">
    <NotificationsTrigger state={state} pendingCount={decide ? waiting.length : 0} />
    <NotificationsPanel state={state} waiting={waiting} decide={decide} disabled={disabled} error={error} />
  </div>
}
