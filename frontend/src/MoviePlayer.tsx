import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { post, type Session, type View, type PlaybackCommand, type SeekAck } from './client'
import { correction, targetPosition, type Playback } from './Sync'
import { toggleFullscreen } from './fullscreen'
import { createTapArbitrator } from './gestures'
import { inspectSupport, movieError, movieInfo, movieTime, recommendation, type PlaybackCheck } from './movie'
import { canPlayNativeHls, chooseHlsEngine, compatPlaylistUrl, loadHlsConstructor, shouldUseCompat, sourceBaseFromFragment, toLocalTime, toSourceTime } from './compat'
import { activeSubtitleLines, MAX_EXTERNAL_SUBTITLE_BYTES, parseSubtitles, subtitleTrackUrl, type SubtitleCue } from './subtitles'
import { MovieActions, type MovieActionsProps } from './MovieActions'
import './movie.css'

export function MoviePlayer({ movie, session, playback, allowed: permitted, atomicToggle, clockOffset, send, seekAck, dockLaunchers, overlays, quietIndicators, cameraOverlay, dockMediaSlot, management }: {
  atomicToggle?: boolean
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
  const [subSelection, setSubSelection] = useState('off')
  const [embSubCues, setEmbSubCues] = useState<Record<number, SubtitleCue[]>>({})
  const [localSub, setLocalSub] = useState<{ name: string; cues: SubtitleCue[] } | null>(null)
  const [subError, setSubError] = useState('')
  const subInputRef = useRef<HTMLInputElement>(null)
  const audioStart = useRef<number | null>(null)
  const timer = useRef<number>(0)
  const [src, source] = useState('')
  const [viewerId, setViewerId] = useState('')
  const [initialRoute] = useState(() => assess('initial'))
  const [compatActive, setCompatActive] = useState(() => shouldUseCompat(movie.compat, initialRoute, 'initial'))
  const hlsRef = useRef<{ destroy: () => void } | null>(null)
  const nativeHlsRef = useRef(false)
  const compatOffsetRef = useRef(0)
  const attachedGenRef = useRef(0)
  const attachedFallbackOffsetRef = useRef(0)
  const syncClockRef = useRef({ playback, clockOffset, compatDuration: 0, compatOffset: 0, compatWindowStart: 0 })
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
  const starting = useRef<symbol | null>(null)
  const mediaSeek = useRef<{ revision: number; target: number } | null>(null)
  const recovering = useRef(false)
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
  const compatGen = movie.compat?.generation ?? 0
  const compatOffset = movie.compat?.offset ?? 0
  const compatWindowStart = movie.compat?.windowStart ?? compatOffset
  const compatDuration = compatActive && movie.compat?.duration ? movie.compat.duration : 0
  const displayDuration = compatDuration || duration
  // Only bind offset synchronously when no generation is attached yet or direct mode is active.
  // During a compatGen rollover, keep the prior attached offset until LEVEL_LOADED/loadedmetadata confirms swap.
  if (!compatActive) {
    compatOffsetRef.current = 0
  } else if (attachedGenRef.current === 0) {
    compatOffsetRef.current = compatOffset
  }
  syncClockRef.current = { playback, clockOffset, compatDuration, compatOffset, compatWindowStart }

  const commandRef = useRef({ allowed, duration: displayDuration, playing: playback.playing, intervalSeconds, movieId: movie.id, send })
  commandRef.current = { allowed, duration: displayDuration, playing: playback.playing, intervalSeconds, movieId: movie.id, send }
  const tapArbitrator = useRef<ReturnType<typeof createTapArbitrator> | null>(null)
  const tapIntent = useRef({ revision: playback.revision, playing: playback.playing })
  if (!tapArbitrator.current) {
    tapArbitrator.current = createTapArbitrator({
      delayMs: 250,
      onSingleTap: () => {
        const cur = commandRef.current
        const intent = tapIntent.current
        if (!cur.allowed || !cur.duration || intent.revision !== syncClockRef.current.playback.revision) return
        const currentGlobal = video.current ? toSourceTime(video.current.currentTime, compatOffsetRef.current) : 0
        if (!cur.playing && video.current && currentGlobal >= cur.duration - 0.05) {
          cur.send({ action: 'seek', movieId: cur.movieId, position: 0 })
        }
        cur.send({ action: intent.playing ? 'pause' : 'play', movieId: cur.movieId })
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
  const command = (action: 'play' | 'pause' | 'toggle' | 'seek' | 'skip', position?: number) => {
    tapArbitrator.current?.cancel()
    if (allowed) send({ action, movieId: movie.id, position })
  }
  function cancelSeek() {
    dragging.current = false
    pending.current = null
    window.clearTimeout(seekTimer.current)
    setPreview(undefined)
  }
  function commitSeek(position: number) {
    tapArbitrator.current?.cancel()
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
    tapArbitrator.current?.cancel()
  }, [allowed, movie.id, playback.revision])
  useEffect(() => {
    const element = video.current
    return () => {
      window.clearTimeout(seekTimer.current)
      window.clearTimeout(feedbackTimer.current)
      tapArbitrator.current?.cancel()
      hlsRef.current?.destroy()
      hlsRef.current = null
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
      if (!v || failed.current || v.error || syncClockRef.current.playback.revision !== playback.revision) return
      // A timeline preview owns the slider only. Pause must also interrupt a pending play.
      if (!playback.playing) {
        if (!v.paused) v.pause()
        v.playbackRate = 1
        autoplayBlocked.current = false
        setBlocked(false)
      }
      if (v.readyState === 0 || (movie.tracks && !v.videoWidth)) return
      if (dragging.current || pending.current) return
      const effectiveDuration = compatDuration || v.duration
      const target = targetPosition(playback, performance.now() + clockOffset, effectiveDuration)
      const offset = compatOffsetRef.current
      // Wait for the server's new compat generation when a distant seek jumps outside the cached window.
      if (compatActive && target < offset) return
      const localTarget = toLocalTime(target, offset)
      if (compatActive && Number.isFinite(v.duration) && v.duration > 0 && localTarget > v.duration + 0.05) return
      const atEnd = Number.isFinite(effectiveDuration) && effectiveDuration > 0 && target >= effectiveDuration - 0.05
      const shouldPlay = playback.playing && !atEnd
      if (!shouldPlay) { v.pause(); v.playbackRate = 1 }
      const operation = mediaSeek.current
      if (v.seeking) return
      // Only complete a seek we issued, and only after presentable data arrives.
      // An internal MSE seek can settle somewhere else.
      if (operation && v.readyState >= 2) {
        mediaSeek.current = null
        if (operation.revision === playback.revision && Math.abs(v.currentTime - operation.target) < 0.25) {
          applied.current = operation.revision
          recovering.current = shouldPlay
        }
      }
      if (mediaSeek.current?.revision === playback.revision) return
      const changed = applied.current !== playback.revision
      if (!changed && shouldPlay && v.readyState < 3) return
      const adjust = correction(localTarget - v.currentTime, shouldPlay, changed, (playback.seekRevision ?? 0) > Math.max(0, applied.current))
      // Let a recovering decoder present data before another background seek.
      // A new command always takes precedence.
      const deferred = !changed && shouldPlay && recovering.current
      if (adjust.seek && !deferred) {
        mediaSeek.current = { revision: playback.revision, target: localTarget }
        v.currentTime = localTarget
      } else if (!adjust.seek && v.readyState >= 2) {
        applied.current = playback.revision
      }
      v.playbackRate = deferred ? 1 : adjust.rate
      if (atEnd && playback.playing && session.host && endedRevision.current !== playback.revision) {
        endedRevision.current = playback.revision
        send({ action: 'pause', movieId: movie.id })
      }
      if (shouldPlay && v.paused && !autoplayBlocked.current && !starting.current) {
        const attempt = starting.current = Symbol()
        void v.play().catch(err => {
          if (starting.current !== attempt || video.current !== v || failed.current || err.name === 'AbortError' ||
              syncClockRef.current.playback.revision !== playback.revision) return
          if (err.name === 'NotAllowedError') { autoplayBlocked.current = true; setBlocked(true) }
          else if (compatActive && err.name === 'NotSupportedError' && v.readyState === 0) return
          else mediaFailed(v.error?.code ?? 4)
        }).finally(() => { if (starting.current === attempt) starting.current = null })
      }
    }
    if (error) return
    align()
    const interval = window.setInterval(align, 500)
    const v = video.current
    v?.addEventListener('loadedmetadata', align)
    v?.addEventListener('canplay', align)
    v?.addEventListener('seeked', align)
    v?.addEventListener('ended', align)
    return () => {
      window.clearInterval(interval)
      v?.removeEventListener('loadedmetadata', align)
      v?.removeEventListener('canplay', align)
      v?.removeEventListener('seeked', align)
      v?.removeEventListener('ended', align)
    }
  }, [playback, clockOffset, movie.id, session.host, send, seekAck, error, mediaFailed, compatActive, compatDuration, compatGen])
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
    if (!allowed || !displayDuration) return
    const currentGlobal = video.current ? toSourceTime(video.current.currentTime, compatOffsetRef.current) : 0
    if (!playback.playing && video.current && currentGlobal >= displayDuration - 0.05) command('seek', 0)
    command(atomicToggle ? 'toggle' : playback.playing ? 'pause' : 'play')
  }
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      const target = event.target
      if (target instanceof HTMLElement && target.closest('.notifications, .notification-panel, .chat-widget, .chat-panel, .settings-panel, .camera-layer, .quiet-indicators')) return
      if (target instanceof HTMLElement && (target.isContentEditable || target.closest('button, textarea, select, input:not([aria-label="Seek movie"])'))) return
      if (event.altKey || event.ctrlKey || event.metaKey || !allowed || !displayDuration) return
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
          if (active) setViewerId(result.viewer)
          suffix = '?viewer=' + encodeURIComponent(result.viewer)
        }
        if (active) source('/api/' + (!session.host && session.remote ? 'desktop/' : '') + 'movie/' + movie.id + suffix)
      } catch { if (active) playbackFailed('Movie access unavailable. Reconnect to the room and try again.') }
    }
    void authorize()
    return () => { active = false; window.clearTimeout(timer.current) }
  }, [movie.id, session, playbackFailed])

  // Switch automatically to audio-compatibility fMP4/HLS when direct audio is unsupported.
  useEffect(() => {
    if (shouldUseCompat(movie.compat, initialRoute, check)) setCompatActive(true)
  }, [movie.compat, initialRoute, check])

  // Attach/reload HLS when compat mode is active or the server switches generation on distant seek.
  useEffect(() => {
    if (!compatActive || !movie.compat?.available || !compatGen || !src || error) return
    const v = video.current
    if (!v) return
    const remoteDesktop = !session.host && !!session.remote
    if (!session.host && !session.remote && !viewerId) return
    const playlist = compatPlaylistUrl(movie.id, compatGen, !session.host && !session.remote ? viewerId : undefined, remoteDesktop)
    let cancelled = false
    let transientRetries = 0
    let retryTimer = 0
    setStatus('Preparing compatible audio…')
    applied.current = -1
    mediaSeek.current = null
    recovering.current = false
    starting.current = null
    hlsRef.current?.destroy()
    hlsRef.current = null
    nativeHlsRef.current = false
    const nextFallbackOffset = syncClockRef.current.compatOffset
    attachedFallbackOffsetRef.current = nextFallbackOffset
    void loadHlsConstructor().then(Hls => {
      if (cancelled || video.current !== v || failed.current) return
      const engine = chooseHlsEngine(Hls.isSupported(), canPlayNativeHls(v))
      if (engine === 'hls.js') {
        nativeHlsRef.current = false
        // Start late joiners at the room's current position within the sliding window.
        const sc = syncClockRef.current
        const initTarget = targetPosition(sc.playback, performance.now() + sc.clockOffset, sc.compatDuration || Infinity)
        const baseOffset = sc.compatWindowStart > sc.compatOffset ? sc.compatWindowStart : sc.compatOffset
        const initLocal = toLocalTime(initTarget, baseOffset)
        const hls = new Hls({
          enableWorker: false,
          lowLatencyMode: false,
          maxBufferLength: 16,
          maxMaxBufferLength: 32,
          startPosition: initLocal,
          manifestLoadingMaxRetry: 6,
          levelLoadingMaxRetry: 6,
          fragLoadingMaxRetry: 6,
        })
        hlsRef.current = hls
        hls.on(Hls.Events.LEVEL_LOADED, (_, data) => {
          if (cancelled) return
          const f0 = data.details?.fragments?.[0]
          attachedGenRef.current = compatGen
          compatOffsetRef.current = sourceBaseFromFragment(f0?.start, f0?.programDateTime, attachedFallbackOffsetRef.current)
        })
        hls.on(Hls.Events.ERROR, (_, data) => {
          if (cancelled || !data.fatal) return
          const code = data.response?.code
          const retryable = code === 503 || code === 409 || data.type === 'networkError' || data.type === 'mediaError'
          if (retryable && transientRetries < 3) {
            transientRetries += 1
            window.clearTimeout(retryTimer)
            retryTimer = window.setTimeout(() => {
              if (cancelled || hlsRef.current !== hls) return
              if (data.type === 'mediaError') hls.recoverMediaError()
              else hls.startLoad()
            }, 350 * transientRetries)
            return
          }
          playbackFailed('Audio compatibility stream failed. Try reopening the movie.')
        })
        hls.loadSource(playlist)
        hls.attachMedia(v)
      } else if (engine === 'native') {
        nativeHlsRef.current = true
        attachedGenRef.current = compatGen
        compatOffsetRef.current = nextFallbackOffset
        v.src = playlist
      } else {
        playbackFailed('This device does not support compatible audio playback (HLS/MSE).')
      }
    }).catch(() => {
      if (cancelled || video.current !== v || failed.current) return
      if (canPlayNativeHls(v)) {
        nativeHlsRef.current = true
        attachedGenRef.current = compatGen
        compatOffsetRef.current = nextFallbackOffset
        v.src = playlist
      } else {
        playbackFailed('Could not load audio compatibility player.')
      }
    })
    return () => {
      cancelled = true
      window.clearTimeout(retryTimer)
      nativeHlsRef.current = false
      hlsRef.current?.destroy()
      hlsRef.current = null
    }
  }, [compatActive, movie.compat?.available, compatGen, movie.id, src, session, viewerId, error, playbackFailed])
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
  // Load selected embedded server-extracted subtitle track on demand per viewer.
  useEffect(() => {
    if (!subSelection.startsWith('emb:')) return
    const idx = Number(subSelection.slice(4))
    if (!Number.isInteger(idx) || embSubCues[idx]) return
    const remoteDesktop = !session.host && !!session.remote
    if (!session.host && !session.remote && !viewerId) return
    let active = true
    setSubError('')
    const url = subtitleTrackUrl(movie.id, idx, !session.host && !session.remote ? viewerId : undefined, remoteDesktop)
    fetch(url)
      .then(async res => {
        if (!res.ok) throw new Error(res.status === 413 ? 'Subtitle track is too large.' : 'Subtitle track unavailable.')
        return res.text()
      })
      .then(text => {
        if (!active) return
        const cues = parseSubtitles(text)
        if (!cues.length) {
          setSubError('Selected subtitle track has no readable cues.')
          return
        }
        setEmbSubCues(prev => ({ ...prev, [idx]: cues }))
      })
      .catch(err => {
        if (active) setSubError(err instanceof Error ? err.message : 'Subtitle track unavailable.')
      })
    return () => { active = false }
  }, [subSelection, embSubCues, movie.id, session, viewerId])
  // Some players skip an unsupported audio track without reporting a media error.
  // Only warn when the engine exposes evidence. Silence alone isn't a decode failure.
  function updateTime(v: HTMLVideoElement & { webkitAudioDecodedByteCount?: number; audioTracks?: { length: number } }) {
    setTime(toSourceTime(v.currentTime, compatOffsetRef.current))
    if (!info || v.paused || v.seeking || v.readyState < 2) return
    if (v.readyState >= 3) recovering.current = false
    if (compatActive || !info.audio || (v.webkitAudioDecodedByteCount ?? 0) > 0) {
      setCheck('decoded')
      return
    }
    audioStart.current ??= performance.now()
    if (performance.now() - audioStart.current > 1500) {
      if (v.audioTracks?.length === 0 || v.webkitAudioDecodedByteCount === 0) setCheck('missing-audio')
    }
  }
  const route = assess(check)
  const compatUnavailable = Boolean(movie.compat && !movie.compat.available && route === 'audio')
  const compatWarningActive = !compatActive && compatUnavailable && check !== 'decoded'
  const warning = compatWarningActive
    ? `Audio compatibility is unavailable on this host${info?.audio ? ` (${info.audio} cannot be converted without the host audio engine)` : ''}. Direct playback is still attempted, or choose an MP4 with H.264 video and AAC audio.`
    : !compatActive && check === 'missing-audio'
      ? `No audio decoded on this device. ${info?.audio} may be unsupported. ${recommendation[route]}`
      : ''
  const embeddedSubs = movie.subtitles ?? []
  const activeCues = subSelection === 'local'
    ? (localSub?.cues ?? [])
    : subSelection.startsWith('emb:')
      ? (embSubCues[Number(subSelection.slice(4))] ?? [])
      : []
  const activeLines = activeSubtitleLines(activeCues, preview ?? time)
  const displayedStatus = error
    ? 'Playback unavailable'
    : compatWarningActive && (status === 'Ready' || status === 'Checking compatibility…')
      ? 'Compatibility unavailable · Direct attempt'
      : status
  const noSubsDetected = Boolean(info?.subtitles && !captions.length && !embeddedSubs.length && !localSub && displayDuration > 0)
  return <section className="movie" aria-label="Movie player">
    <div className="movie-meta-line">
      <strong title={movie.name}>{movie.name}</strong>
      {info && <small>{info.summary}{compatActive && ' → AAC audio compatibility'}{noSubsDetected && ' · Embedded subtitles unavailable on this device'}
        {!error && !compatActive && !compatWarningActive && check === 'initial' && route === 'audio' && ' · Audio support uncertain on this device'}</small>}
      <small>{error ? 'Playback unavailable' : `${displayedStatus} · ${allowed ? 'Controls enabled' : 'Following host'} · Volume is personal`}</small>
    </div>
    {fullscreenError && <p className="error" role="alert">{fullscreenError}</p>}
    {!error && warning && <p className="error" role="status">{warning}</p>}
    {subError && <p className="error" role="status">{subError}</p>}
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
        if (!allowed || !displayDuration || event.button !== 0) return
        const target = event.target
        if (target instanceof HTMLElement && target.closest('.movie-controls, .notifications, .notification-panel, .chat-widget, .chat-panel, .settings-panel, .camera-layer, .quiet-indicators, button, input, select')) return
        const bounds = event.currentTarget.getBoundingClientRect()
        const side: -1 | 1 = event.clientX < bounds.left + bounds.width / 2 ? -1 : 1
        tapIntent.current = { revision: playback.revision, playing: playback.playing }
        tapArbitrator.current?.tap(side, allowed)
      }}><video ref={video} src={compatActive ? undefined : (src || undefined)} preload="metadata" playsInline
        onLoadedMetadata={e => {
          const v = e.currentTarget
          // A generation can start exactly on a paused keyframe. Local time
          // stays at zero, so neither seeked nor timeupdate is guaranteed.
          setTime(toSourceTime(v.currentTime, compatOffsetRef.current))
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
        onSeeked={e => { setTime(toSourceTime(e.currentTarget.currentTime, compatOffsetRef.current)); setStatus(e.currentTarget.paused ? 'Paused' : 'Playing') }}
        onCanPlay={() => setStatus(video.current?.paused ? 'Ready' : 'Playing')}
        onTimeUpdate={e => updateTime(e.currentTarget)}
        onError={e => {
          if (e.currentTarget !== video.current) return
          // In HLS/MSE compat mode, ignore transient empty-src errors; fatal errors come from hls.js.
          if (compatActive && !nativeHlsRef.current && e.currentTarget.readyState === 0) return
          mediaFailed(e.currentTarget.error?.code ?? 0)
        }} /></div>}
      {seekFeedback && <div className={'seek-feedback ' + (seekFeedback.side < 0 ? 'left' : 'right')} aria-hidden="true">{seekFeedback.label}</div>}
      {!error && activeLines.length > 0 && <div className="subtitle-overlay" aria-live="off">
        {activeLines.map((line, i) => <div key={i} className="subtitle-cue">{line}</div>)}
      </div>}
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
        <button type="button" className="dock-icon" aria-label={playback.playing ? 'Pause' : 'Play'} title={playback.playing ? 'Pause' : 'Play'} disabled={!allowed || !displayDuration} onClick={togglePlayback}>
          {playback.playing ? <svg width="17" height="17" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><rect x="6" y="4" width="4" height="16" rx="1"/><rect x="14" y="4" width="4" height="16" rx="1"/></svg> :
            <svg width="17" height="17" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M6 4l15 8-15 8z"/></svg>}
        </button>
        <button type="button" className="dock-skip" disabled={!allowed || !displayDuration} onClick={() => command('skip', -intervalSeconds)}>−{intervalSeconds}s</button>
        <input aria-label="Seek movie" disabled={!allowed || !displayDuration} type="range" min="0" max={Number.isFinite(displayDuration) ? displayDuration : 0} step="0.1" value={preview ?? time}
          onPointerDown={e => { tapArbitrator.current?.cancel(); window.clearTimeout(seekTimer.current); dragging.current = true; setPreview(Number(e.currentTarget.value)); e.currentTarget.setPointerCapture(e.pointerId) }}
          onPointerUp={e => { if (dragging.current) commitSeek(Number(e.currentTarget.value)) }}
          onPointerCancel={cancelSeek}
          onLostPointerCapture={() => { if (dragging.current) cancelSeek() }}
          onChange={e => { const position = Number(e.target.value); if (dragging.current) setPreview(position); else commitSeek(position) }} />
        <button type="button" className="dock-skip" disabled={!allowed || !displayDuration} onClick={() => command('skip', intervalSeconds)}>+{intervalSeconds}s</button>
        <span className="dock-time">{movieTime(preview ?? time, displayDuration)}</span>
        <select aria-label="Seek interval" value={intervalSeconds} onChange={e => setIntervalSeconds(Number(e.target.value))}>{[5, 10, 15, 30].map(n => <option key={n} value={n}>{n}s</option>)}</select>
        <input className="dock-volume" aria-label="Movie volume" type="range" min="0" max="1" step="0.05" value={volume} onChange={e => { const n = Number(e.target.value); setVolume(n); if (video.current) video.current.volume = n }} />
        <input ref={subInputRef} type="file" accept=".srt,.vtt,text/vtt" hidden aria-label="External subtitle file"
          onChange={e => {
            const file = e.target.files?.[0]
            e.target.value = ''
            if (!file) return
            if (file.size > MAX_EXTERNAL_SUBTITLE_BYTES) {
              setSubError('Subtitle file must be 4 MB or smaller.')
              return
            }
            void file.text().then(text => {
              const cues = parseSubtitles(text)
              if (!cues.length) {
                setSubError('No readable SRT or WebVTT cues found in that file.')
                return
              }
              setSubError('')
              setLocalSub({ name: file.name, cues })
              captions.forEach(t => { t.mode = 'disabled' })
              setSubSelection('local')
            }).catch(() => setSubError('Could not read the selected subtitle file.'))
          }} />
        <select className="dock-subs" aria-label="Movie subtitles" value={subSelection}
          onChange={e => {
            const val = e.target.value
            if (val === 'load') {
              subInputRef.current?.click()
              return
            }
            setSubError('')
            captions.forEach((t, i) => { t.mode = val === `native:${i}` ? 'showing' : 'disabled' })
            if (captions.length) setCaptions([...captions])
            setSubSelection(val)
          }}>
          <option value="off">CC off</option>
          {captions.map((t, i) => <option key={`n${i}`} value={`native:${i}`}>{t.label || t.language || `CC ${i + 1}`}</option>)}
          {embeddedSubs.map(t => <option key={`e${t.index}`} value={`emb:${t.index}`}>{[t.title || t.language || `Track ${t.index + 1}`, t.codec.toUpperCase(), t.styled ? 'plain' : ''].filter(Boolean).join(' · ')}</option>)}
          {localSub && <option value="local">{localSub.name}</option>}
          <option value="load">Load SRT/VTT…</option>
        </select>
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
