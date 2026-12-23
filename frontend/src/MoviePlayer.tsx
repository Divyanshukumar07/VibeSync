import { useEffect, useRef, useState, type ReactNode } from 'react'
import { post, type Session, type View, type PlaybackCommand, type SeekAck } from './client'
import { correction, targetPosition, type Playback } from './Sync'
import { toggleFullscreen } from './fullscreen'
import './movie.css'

export function MoviePlayer({ movie, session, playback, allowed, clockOffset, send, seekAck, notifications, chat }: {
  movie: NonNullable<View['movie']>; session: Session; playback: Playback; allowed: boolean;
  clockOffset: number; send: (command: PlaybackCommand) => boolean
  seekAck?: SeekAck
  notifications?: ReactNode
  chat?: ReactNode
}) {
  const video = useRef<HTMLVideoElement>(null)
  const timer = useRef<number>(0)
  const [src, source] = useState('')
  const [error, fail] = useState('')
  const [status, setStatus] = useState('Checking compatibility…')
  const [playing, setPlaying] = useState(false)
  const [hidden, hide] = useState(false)
  const [time, setTime] = useState(0)
  const [duration, setDuration] = useState(0)
  const [volume, setVolume] = useState(1)
  const [blocked, setBlocked] = useState(false)
  const autoplayBlocked = useRef(false)
  const starting = useRef(false)
  const applied = useRef(-1)
  const endedRevision = useRef(-1)
  const seekTimer = useRef<number>(0)
  const dragging = useRef(false)
  const pending = useRef<{ id: string; position: number } | null>(null)
  const tap = useRef<{ at: number; side: number } | null>(null)
  const lastPointer = useRef<{ x: number; y: number } | null>(null)
  const [intervalSeconds, setIntervalSeconds] = useState(5)
  const [preview, setPreview] = useState<number>()
  const command = (action: 'play' | 'pause' | 'seek' | 'skip', position?: number) => {
    if (allowed) send({ action, movieId: movie.id, position })
  }
  function cancelSeek() {
    dragging.current = false
    pending.current = null
    window.clearTimeout(seekTimer.current)
    setPreview(undefined)
  }
  function commitSeek(position: number) {
    dragging.current = false
    window.clearTimeout(seekTimer.current)
    if (!allowed || !Number.isFinite(position)) { cancelSeek(); return }
    const id = crypto.randomUUID?.() ?? `${Date.now()}-${Math.random()}`
    pending.current = { id, position }
    setPreview(position)
    if (!send({ action: 'seek', movieId: movie.id, position, requestId: id })) { cancelSeek(); return }
    // Drop the optimistic marker if the connection or an older server fails to acknowledge.
    seekTimer.current = window.setTimeout(cancelSeek, 3000)
  }
  useEffect(() => {
    if (!allowed) { cancelSeek(); return }
    if (!pending.current || seekAck?.id !== pending.current.id) return
    if (!seekAck.accepted || playback.revision >= seekAck.revision) {
      pending.current = null
      window.clearTimeout(seekTimer.current)
      if (!dragging.current) setPreview(undefined)
    }
  }, [allowed, playback.revision, seekAck])
  useEffect(() => () => window.clearTimeout(seekTimer.current), [])
  useEffect(() => {
    const align = () => {
      const v = video.current
      if (!v || v.readyState === 0 || v.error) return
      if (dragging.current || pending.current) return
      const target = targetPosition(playback, performance.now() + clockOffset, v.duration)
      const atEnd = Number.isFinite(v.duration) && target >= v.duration - 0.05
      const shouldPlay = playback.playing && !atEnd
      const changed = applied.current !== playback.revision
      if (!shouldPlay) { v.pause(); v.playbackRate = 1 }
      if (v.seeking) return
      if (!changed && shouldPlay && v.readyState < 3) return
      const adjust = correction(target - v.currentTime, shouldPlay, changed)
      if (adjust.seek) v.currentTime = target
      v.playbackRate = adjust.rate
      applied.current = playback.revision
      if (atEnd && playback.playing && session.host && endedRevision.current !== playback.revision) {
        endedRevision.current = playback.revision
        send({ action: 'pause', movieId: movie.id })
      }
      if (shouldPlay && v.paused && !autoplayBlocked.current && !starting.current) {
        starting.current = true
        void v.play().catch(err => {
          if (err.name === 'NotAllowedError') { autoplayBlocked.current = true; setBlocked(true) }
        }).finally(() => { starting.current = false })
      }
      if (!shouldPlay && !playback.playing) { autoplayBlocked.current = false; setBlocked(false) }
    }
    align()
    const interval = window.setInterval(align, 500)
    const v = video.current
    v?.addEventListener('loadedmetadata', align)
    v?.addEventListener('canplay', align)
    v?.addEventListener('ended', align)
    return () => { window.clearInterval(interval); v?.removeEventListener('loadedmetadata', align); v?.removeEventListener('canplay', align); v?.removeEventListener('ended', align) }
  }, [playback, clockOffset, movie.id, session.host, send, seekAck])
  function activity() { hide(false); window.clearTimeout(timer.current); timer.current = window.setTimeout(() => hide(true), 3000) }
  function togglePlayback() {
    if (!allowed || !duration) return
    if (!playback.playing && video.current && video.current.currentTime >= duration - 0.05) command('seek', 0)
    command(playback.playing ? 'pause' : 'play')
  }
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      const target = event.target
      if (target instanceof HTMLElement && target.closest('.notifications, .chat-widget')) return
      if (target instanceof HTMLElement && (target.isContentEditable || target.closest('textarea, select, input:not([aria-label="Seek movie"])'))) return
      if (event.altKey || event.ctrlKey || event.metaKey || !allowed || !duration) return
      if (!['ArrowLeft', 'ArrowRight', ' '].includes(event.key)) return
      event.preventDefault()
      if (event.repeat) return
      activity()
      if (event.key === ' ') togglePlayback()
      else command('skip', event.key === 'ArrowLeft' ? -intervalSeconds : intervalSeconds)
    }
    window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  })
  useEffect(() => {
    let active = true
    async function authorize() {
      try {
        let suffix = ''
        if (!session.host && !session.remote) {
          const result = await post<{viewer: string}>('media-session', { token: session.token })
          suffix = '?viewer=' + encodeURIComponent(result.viewer)
        }
        if (active) source('/api/' + (!session.host && session.remote ? 'desktop/' : '') + 'movie/' + movie.id + suffix)
      } catch { if (active) fail('Movie access unavailable. Reconnect to the room and try again.') }
    }
    void authorize()
    return () => { active = false; window.clearTimeout(timer.current) }
  }, [movie.id, session])
  const clock = (n: number) => `${Math.floor(n / 60)}:${String(Math.floor(n % 60)).padStart(2, '0')}`
  return <section className="movie" aria-label="Movie player">
    <h2>{movie.name}</h2>
    <small>{(movie.size / 1024 ** 3).toFixed(3)} GiB · {movie.size.toLocaleString()} bytes · {status}</small>
    <small>{allowed ? 'Shared playback controls are enabled.' : 'Following shared playback.'} Volume and fullscreen are personal.</small>
    {error && <p className="error" role="alert">{error}</p>}
    <div className={'movie-screen' + (hidden && !blocked && preview === undefined ? ' quiet' : '') + (playing ? ' playing' : '')} onPointerMove={event => {
      if (lastPointer.current?.x === event.clientX && lastPointer.current?.y === event.clientY) return
      lastPointer.current = { x: event.clientX, y: event.clientY }; activity()
    }} onPointerDown={activity} onKeyDown={activity}>
      <div className="movie-surface" onPointerUp={event => {
        activity()
        if (!allowed || !duration || event.button !== 0) return
        const bounds = event.currentTarget.getBoundingClientRect()
        const side = event.clientX < bounds.left + bounds.width / 2 ? -1 : 1
        const now = performance.now()
        if (tap.current && tap.current.side === side && now - tap.current.at <= 350) {
          tap.current = null
          command('skip', side * intervalSeconds)
        } else tap.current = { at: now, side }
      }}><video ref={video} src={src || undefined} preload="metadata" playsInline
        onLoadedMetadata={() => { setDuration(video.current?.duration || 0); setStatus('Ready') }}
        onPlaying={() => { setPlaying(true); setStatus('Playing'); autoplayBlocked.current = false; setBlocked(false) }}
        onPause={() => { setPlaying(false); setStatus('Paused') }}
        onWaiting={() => setStatus('Buffering…')}
        onSeeking={() => setStatus('Syncing…')}
        onSeeked={() => setStatus(video.current?.paused ? 'Paused' : 'Playing')}
        onCanPlay={() => setStatus(video.current?.paused ? 'Ready' : 'Playing')}
        onTimeUpdate={() => setTime(video.current?.currentTime || 0)}
        onError={() => { send({ action: 'playback-error' }); setStatus('Playback unavailable'); fail('Cannot play this movie. The codec may be unsupported, or the host connection was lost. Try MP4 containing H.264 video and AAC audio. MKV/AVI and all MP4 codecs are not supported.') }} /></div>
      {notifications}
      {chat}
      <div className="movie-overlay" aria-live="polite">{error || (status === 'Buffering…' || status === 'Syncing…' ? status : '')}</div>
      <div className="movie-controls" onFocus={activity}>
        {blocked && playback.playing && <button onClick={() => {
          autoplayBlocked.current = false; setBlocked(false)
          void video.current?.play().catch(() => { autoplayBlocked.current = true; setBlocked(true) })
        }}>Resume on this device</button>}
        <button disabled={!allowed || !duration} onClick={togglePlayback}>{playback.playing ? 'Pause' : 'Play'}</button>
        <button disabled={!allowed || !duration} onClick={() => command('skip', -intervalSeconds)}>−{intervalSeconds}s</button>
        <input aria-label="Seek movie" disabled={!allowed || !duration} type="range" min="0" max={Number.isFinite(duration) ? duration : 0} step="0.1" value={preview ?? time}
          onPointerDown={e => { window.clearTimeout(seekTimer.current); dragging.current = true; setPreview(Number(e.currentTarget.value)); e.currentTarget.setPointerCapture(e.pointerId) }}
          onPointerUp={e => { if (dragging.current) commitSeek(Number(e.currentTarget.value)) }}
          onPointerCancel={cancelSeek}
          onLostPointerCapture={() => { if (dragging.current) cancelSeek() }}
          onChange={e => { const position = Number(e.target.value); if (dragging.current) setPreview(position); else commitSeek(position) }} />
        <button disabled={!allowed || !duration} onClick={() => command('skip', intervalSeconds)}>+{intervalSeconds}s</button>
        <span>{clock(preview ?? time)} / {clock(duration || 0)}</span>
        <select aria-label="Seek interval" value={intervalSeconds} onChange={e => setIntervalSeconds(Number(e.target.value))}>{[5, 10, 15, 30].map(n => <option key={n} value={n}>{n}s</option>)}</select>
        <input aria-label="Movie volume" type="range" min="0" max="1" step="0.05" value={volume} onChange={e => { const n = Number(e.target.value); setVolume(n); if (video.current) video.current.volume = n }} />
        <button onClick={() => void toggleFullscreen().catch(() => fail('Fullscreen unavailable.'))}>Room fullscreen</button>
      </div>
    </div>
  </section>
}
