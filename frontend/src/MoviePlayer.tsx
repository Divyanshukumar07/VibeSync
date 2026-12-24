import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { post, type Session, type View, type PlaybackCommand, type SeekAck } from './client'
import { correction, targetPosition, type Playback } from './Sync'
import { toggleFullscreen } from './fullscreen'
import { createTapArbitrator } from './gestures'
import { inspectSupport, movieError, movieInfo, movieTime, recommendation, type PlaybackCheck } from './movie'
import { MovieActions, type MovieActionsProps } from './MovieActions'
import './movie.css'

export function MoviePlayer({ movie, session, playback, allowed: permitted, clockOffset, send, seekAck, dockLaunchers, overlays, quietIndicators, cameraOverlay, dockMediaSlot, management }: {
  management?: MovieActionsProps
  movie: NonNullable<View['movie']>; session: Session; playback: Playback; allowed: boolean;
  clockOffset: number; send: (command: PlaybackCommand) => boolean
  seekAck?: SeekAck
  dockLaunchers?: ReactNode
  overlays?: ReactNode
  quietIndicators?: ReactNode
  cameraOverlay?: ReactNode
  dockMediaSlot?: ReactNode
}) {
  const video = useRef<HTMLVideoElement>(null)
  const info = movieInfo(movie.type, movie.tracks)
  // The player is keyed by movie ID. Probe only once on this device, never on the host for guests.
  const [assess] = useState(() => {
    const probe = document.createElement('video')
    return inspectSupport(movie.type, movie.tracks ?? [], mime => !!probe.canPlayType(mime))
  })
  const [check, setCheck] = useState<PlaybackCheck>('initial')
  const [captions, setCaptions] = useState<TextTrack[]>([])
  const audioStart = useRef<number | null>(null)
  const timer = useRef<number>(0)
  const [src, source] = useState('')
  const [error, fail] = useState('')
  const [fullscreenError, setFullscreenError] = useState('')
  const failed = useRef(false)
  const allowed = permitted && !error
  const [status, setStatus] = useState('Checking compatibility…')
  const [playing, setPlaying] = useState(false)
  const [hidden, hide] = useState(false)
  const [time, setTime] = useState(0)
  const [duration, setDuration] = useState(0)
  const [volume, setVolume] = useState(1)
  const [blocked, setBlocked] = useState(false)
  const playbackFailed = useCallback((reason: string, evidence?: PlaybackCheck) => {
    if (failed.current) return
    failed.current = true
    const advice = evidence && recommendation[assess(evidence)]
    fail(advice ? `${reason} ${advice}` : reason)
    setBlocked(false)
    setPlaying(false)
    setCaptions([])
    send({ action: 'playback-error' })
  }, [send, assess])
  const mediaFailed = useCallback((code: number) => {
    playbackFailed(movieError(code, info?.summary), code === 3 || code === 4 ? 'failed' : undefined)
  }, [playbackFailed, info?.summary])
  const autoplayBlocked = useRef(false)
  const starting = useRef(false)
  const applied = useRef(-1)
  const endedRevision = useRef(-1)
  const seekTimer = useRef<number>(0)
  const feedbackTimer = useRef<number>(0)
  const dragging = useRef(false)
  const pending = useRef<{ id: string; position: number } | null>(null)
  const lastPointer = useRef<{ x: number; y: number } | null>(null)
  const [intervalSeconds, setIntervalSeconds] = useState(5)
  const [preview, setPreview] = useState<number>()
  const [seekFeedback, setSeekFeedback] = useState<{ side: -1 | 1; label: string } | null>(null)
  const commandRef = useRef({ allowed, duration, playing: playback.playing, intervalSeconds, movieId: movie.id, send })
  commandRef.current = { allowed, duration, playing: playback.playing, intervalSeconds, movieId: movie.id, send }
  const tapArbitrator = useRef<ReturnType<typeof createTapArbitrator> | null>(null)
  if (!tapArbitrator.current) {
    tapArbitrator.current = createTapArbitrator({
      delayMs: 250,
      onSingleTap: () => {
        const cur = commandRef.current
        if (!cur.allowed || !cur.duration) return
        if (!cur.playing && video.current && video.current.currentTime >= cur.duration - 0.05) {
          cur.send({ action: 'seek', movieId: cur.movieId, position: 0 })
        }
        cur.send({ action: cur.playing ? 'pause' : 'play', movieId: cur.movieId })
      },
      onDoubleTap: side => {
        const cur = commandRef.current
        if (!cur.allowed || !cur.duration) return
        const delta = side * cur.intervalSeconds
        cur.send({ action: 'skip', movieId: cur.movieId, position: delta })
        window.clearTimeout(feedbackTimer.current)
        setSeekFeedback({ side, label: `${side < 0 ? '−' : '+'}${cur.intervalSeconds}s` })
        feedbackTimer.current = window.setTimeout(() => setSeekFeedback(null), 650)
      },
    })
  }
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
  useEffect(() => {
    if (!allowed) tapArbitrator.current?.cancel()
  }, [allowed, movie.id])
  useEffect(() => {
    const element = video.current
    return () => {
      window.clearTimeout(seekTimer.current)
      window.clearTimeout(feedbackTimer.current)
      tapArbitrator.current?.cancel()
      // Cancel outstanding Range loads when the keyed player is retired.
      if (element?.hasAttribute('src')) {
        element.pause()
        element.removeAttribute('src')
        element.load()
      }
    }
  }, [error])
  useEffect(() => {
    const align = () => {
      const v = video.current
      if (!v || failed.current || v.readyState === 0 || v.error || (movie.tracks && !v.videoWidth)) return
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
          if (video.current !== v || failed.current || err.name === 'AbortError') return
          if (err.name === 'NotAllowedError') { autoplayBlocked.current = true; setBlocked(true) }
          else mediaFailed(v.error?.code ?? 4)
        }).finally(() => { starting.current = false })
      }
      if (!shouldPlay && !playback.playing) { autoplayBlocked.current = false; setBlocked(false) }
    }
    if (error) return
    align()
    const interval = window.setInterval(align, 500)
    const v = video.current
    v?.addEventListener('loadedmetadata', align)
    v?.addEventListener('canplay', align)
    v?.addEventListener('ended', align)
    return () => { window.clearInterval(interval); v?.removeEventListener('loadedmetadata', align); v?.removeEventListener('canplay', align); v?.removeEventListener('ended', align) }
  }, [playback, clockOffset, movie.id, session.host, send, seekAck, error, mediaFailed])
  const activity = useCallback(() => {
    hide(false)
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => hide(true), 3000)
  }, [])
  // Restart the ~3s inactivity timer whenever playback starts or fullscreen changes.
  useEffect(() => {
    if (playing) activity()
  }, [playing, activity])
  useEffect(() => {
    const onFsChange = () => activity()
    document.addEventListener('fullscreenchange', onFsChange)
    return () => document.removeEventListener('fullscreenchange', onFsChange)
  }, [activity])
  function togglePlayback() {
    if (!allowed || !duration) return
    if (!playback.playing && video.current && video.current.currentTime >= duration - 0.05) command('seek', 0)
    command(playback.playing ? 'pause' : 'play')
  }
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      const target = event.target
      if (target instanceof HTMLElement && target.closest('.notifications, .notification-panel, .chat-widget, .chat-panel, .settings-panel, .camera-layer, .quiet-indicators')) return
      if (target instanceof HTMLElement && (target.isContentEditable || target.closest('button, textarea, select, input:not([aria-label="Seek movie"])'))) return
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
      } catch { if (active) playbackFailed('Movie access unavailable. Reconnect to the room and try again.') }
    }
    void authorize()
    return () => { active = false; window.clearTimeout(timer.current) }
  }, [movie.id, session, playbackFailed])
  useEffect(() => {
    const tracks = video.current?.textTracks
    if (!tracks || !info?.subtitles) return
    const refresh = () => setCaptions(Array.from(tracks).filter(t => t.kind === 'subtitles' || t.kind === 'captions'))
    refresh()
    tracks.addEventListener('addtrack', refresh)
    tracks.addEventListener('removetrack', refresh)
    return () => {
      tracks.removeEventListener('addtrack', refresh)
      tracks.removeEventListener('removetrack', refresh)
    }
  }, [info?.subtitles])
  // Some players skip an unsupported audio track without reporting a media error.
  // Only warn when the engine exposes evidence. Silence alone isn't a decode failure.
  function updateTime(v: HTMLVideoElement & { webkitAudioDecodedByteCount?: number; audioTracks?: { length: number } }) {
    setTime(v.currentTime)
    if (!info || v.paused || v.seeking || v.readyState < 2) return
    if (!info.audio || (v.webkitAudioDecodedByteCount ?? 0) > 0) {
      setCheck('decoded')
      return
    }
    audioStart.current ??= performance.now()
    if (performance.now() - audioStart.current > 1500) {
      if (v.audioTracks?.length === 0 || v.webkitAudioDecodedByteCount === 0) setCheck('missing-audio')
    }
  }
  const route = assess(check)
  const warning = check === 'missing-audio' ? `No audio decoded on this device. ${info?.audio} may be unsupported. ${recommendation[route]}` : ''
  return <section className="movie" aria-label="Movie player">
    <div className="movie-meta-line">
      <strong title={movie.name}>{movie.name}</strong>
      {info && <small>{info.summary}{!!info.subtitles && !captions.length && duration > 0 && ' · Embedded subtitles unavailable on this device'}
        {!error && check === 'initial' && route === 'audio' && ' · Audio support uncertain on this device'}</small>}
      <small>{error ? 'Playback unavailable' : `${status} · ${allowed ? 'Controls enabled' : 'Following host'} · Volume is personal`}</small>
    </div>
    {fullscreenError && <p className="error" role="alert">{fullscreenError}</p>}
    {!error && warning && <p className="error" role="status">{warning}</p>}
    <div className={'movie-screen' + (hidden && !blocked && preview === undefined ? ' quiet' : '') + (playing ? ' playing' : '')} onPointerMove={event => {
      if (lastPointer.current?.x === event.clientX && lastPointer.current?.y === event.clientY) return
      lastPointer.current = { x: event.clientX, y: event.clientY }; activity()
    }} onPointerDown={activity} onKeyDown={activity}>
      {error ? <div className="movie-problem" role="alert">
        <h2>Movie unavailable</h2>
        <p>{error}</p>
        {!session.host && <p>You’re still in the room. The host can choose another movie.</p>}
      </div> : <div className="movie-surface" onPointerUp={event => {
        const isFullscreen = Boolean(document.fullscreenElement || document.documentElement.classList.contains('native-fullscreen'))
        if (hidden && isFullscreen && event.pointerType === 'touch') {
          activity()
          return
        }
        activity()
        if (!allowed || !duration || event.button !== 0) return
        const target = event.target
        if (target instanceof HTMLElement && target.closest('.movie-controls, .notifications, .notification-panel, .chat-widget, .chat-panel, .settings-panel, .camera-layer, .quiet-indicators, button, input, select')) return
        const bounds = event.currentTarget.getBoundingClientRect()
        const side: -1 | 1 = event.clientX < bounds.left + bounds.width / 2 ? -1 : 1
        tapArbitrator.current?.tap(side, allowed)
      }}><video ref={video} src={src || undefined} preload="metadata" playsInline
        onLoadedMetadata={e => {
          const v = e.currentTarget
          setDuration(v.duration || 0)
          if (info && !v.videoWidth) {
            playbackFailed(`This device can’t show the picture in this movie (${info.video}).`, 'missing-video')
            return
          }
          setStatus('Ready')
        }}
        onPlaying={() => { setPlaying(true); setStatus('Playing'); autoplayBlocked.current = false; setBlocked(false) }}
        onPause={() => { setPlaying(false); setStatus('Paused') }}
        onWaiting={() => setStatus('Buffering…')}
        onSeeking={() => setStatus('Syncing…')}
        onSeeked={() => setStatus(video.current?.paused ? 'Paused' : 'Playing')}
        onCanPlay={() => setStatus(video.current?.paused ? 'Ready' : 'Playing')}
        onTimeUpdate={e => updateTime(e.currentTarget)}
        onError={e => { if (e.currentTarget === video.current) mediaFailed(e.currentTarget.error?.code ?? 0) }} /></div>}
      {seekFeedback && <div className={'seek-feedback ' + (seekFeedback.side < 0 ? 'left' : 'right')} aria-hidden="true">{seekFeedback.label}</div>}
      {!error && <div className="movie-overlay" aria-live="polite">{warning || (status === 'Buffering…' || status === 'Syncing…' ? status : '')}</div>}
      {cameraOverlay}
      <div className="quiet-indicators" onPointerEnter={activity} onPointerDown={event => { event.stopPropagation(); activity() }}>{quietIndicators}</div>
      <div className="movie-controls" onFocus={activity} onPointerDown={event => event.stopPropagation()} onPointerUp={event => event.stopPropagation()}>
        {!error && <>
        {blocked && playback.playing && <button type="button" onClick={() => {
          autoplayBlocked.current = false; setBlocked(false)
          const v = video.current
          void v?.play().catch(err => {
            if (v !== video.current || failed.current || err.name === 'AbortError') return
            if (err.name === 'NotAllowedError') { autoplayBlocked.current = true; setBlocked(true) }
            else mediaFailed(v.error?.code ?? 4)
          })
        }}>Resume on this device</button>}
        <button type="button" className="dock-icon" aria-label={playback.playing ? 'Pause' : 'Play'} title={playback.playing ? 'Pause' : 'Play'} disabled={!allowed || !duration} onClick={togglePlayback}>
          {playback.playing ? <svg width="17" height="17" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><rect x="6" y="4" width="4" height="16" rx="1"/><rect x="14" y="4" width="4" height="16" rx="1"/></svg> :
            <svg width="17" height="17" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M6 4l15 8-15 8z"/></svg>}
        </button>
        <button type="button" className="dock-skip" disabled={!allowed || !duration} onClick={() => command('skip', -intervalSeconds)}>−{intervalSeconds}s</button>
        <input aria-label="Seek movie" disabled={!allowed || !duration} type="range" min="0" max={Number.isFinite(duration) ? duration : 0} step="0.1" value={preview ?? time}
          onPointerDown={e => { window.clearTimeout(seekTimer.current); dragging.current = true; setPreview(Number(e.currentTarget.value)); e.currentTarget.setPointerCapture(e.pointerId) }}
          onPointerUp={e => { if (dragging.current) commitSeek(Number(e.currentTarget.value)) }}
          onPointerCancel={cancelSeek}
          onLostPointerCapture={() => { if (dragging.current) cancelSeek() }}
          onChange={e => { const position = Number(e.target.value); if (dragging.current) setPreview(position); else commitSeek(position) }} />
        <button type="button" className="dock-skip" disabled={!allowed || !duration} onClick={() => command('skip', intervalSeconds)}>+{intervalSeconds}s</button>
        <span className="dock-time">{movieTime(preview ?? time, duration)}</span>
        <select aria-label="Seek interval" value={intervalSeconds} onChange={e => setIntervalSeconds(Number(e.target.value))}>{[5, 10, 15, 30].map(n => <option key={n} value={n}>{n}s</option>)}</select>
        <input className="dock-volume" aria-label="Movie volume" type="range" min="0" max="1" step="0.05" value={volume} onChange={e => { const n = Number(e.target.value); setVolume(n); if (video.current) video.current.volume = n }} />
        {captions.length > 0 && <select aria-label="Movie subtitles" value={captions.findIndex(t => t.mode === 'showing')}
          onChange={e => {
            captions.forEach((t, i) => { t.mode = i === Number(e.target.value) ? 'showing' : 'disabled' })
            setCaptions([...captions])
          }}>
          <option value={-1}>CC off</option>
          {captions.map((t, i) => <option key={i} value={i}>{t.label || t.language || `CC ${i + 1}`}</option>)}
        </select>}
        </>}
        {session.host && management && <MovieActions {...management} failed={!!error} />}
        {dockMediaSlot}
        <div className="dock-launchers">{dockLaunchers}</div>
        <button type="button" className="dock-icon" aria-label="Room fullscreen" title="Room fullscreen" onClick={event => {
          if (event.detail > 0) event.currentTarget.blur()
          activity()
          setFullscreenError('')
          void toggleFullscreen().catch(() => setFullscreenError('Fullscreen unavailable.'))
        }}>
          <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="M8 3H5a2 2 0 0 0-2 2v3m18 0V5a2 2 0 0 0-2-2h-3m0 18h3a2 2 0 0 0 2-2v-3M3 16v3a2 2 0 0 0 2 2h3"/></svg>
        </button>
      </div>
      {overlays}
    </div>
  </section>
}
