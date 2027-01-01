import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { post, type Session, type View, type PlaybackCommand, type SeekAck } from './client'
import { correction, targetPosition, type Playback } from './Sync'
import { toggleFullscreen } from './fullscreen'
import { createSurfacePointerTracker, createTapArbitrator } from './gestures'
import { inspectSupport, movieError, movieInfo, movieTime, recommendation, type PlaybackCheck } from './movie'
import { canPlayNativeHls, chooseHlsEngine, compatPlaylistUrl, leadingBufferGapTarget, loadHlsConstructor, shouldUseCompat, sourceBaseFromFragment, toLocalTime, toSourceTime } from './compat'
import { DEFAULT_SEEK_HOLD_MS, applySeekAck, clampSeekPosition, shouldHoldAlign, shouldReleaseSeekHold, type ScrubDrag, type SeekHold } from './scrub'
import { computeBufferedRanges, serializeBufferedRanges, type BufferedRange } from './buffered'
import { clampIndicatorPosition, isDragMovement, resolveIndicatorPosition, toIndicatorRatios, type IndicatorPosition, type IndicatorPrefs } from './indicator'
import {
  DEFAULT_ZOOM_STATE,
  PAN_DRAG_THRESHOLD_PX,
  clampZoomState,
  clampZoomTranslation,
  computePinchState,
  isZoomActive,
  isZoomScaled,
  touchDistance,
  touchMidpoint,
  videoTransformCss,
  type VideoZoomState,
} from './zoom'
import { activeSubtitleLines, parseSubtitles, partitionEmbeddedSubtitles, subtitleTrackUrl, type SubtitleCue } from './subtitles'
import { DEFAULT_MEDIA_PERMISSIONS, resolveSubtitleDisplay, type MediaPermissions } from './mediaPermissions'
import { defaultAudioTrack, findHlsAudioTrackIndex, formatAudioTrackOption, personalTrack, resolveEffectiveAudioTrack, trackIdFromHlsUrl, type AudioChoice } from './audioTracks'
import type HlsType from 'hls.js'
import { MovieActions, type MovieActionsProps } from './MovieActions'
import { SubtitleMenu } from './SubtitleMenu'
import './movie.css'

export function MoviePlayer({ movie, session, playback, allowed: permitted, atomicToggle, clockOffset, send, seekAck, dockLaunchers, overlays, quietIndicators, indicatorPrefs, onIndicatorPrefsChange, cameraOverlay, dockMediaSlot, management, mediaPermissions = DEFAULT_MEDIA_PERMISSIONS, outputDeviceId = '', onOutputFallback }: {
  atomicToggle?: boolean
  management?: MovieActionsProps
  mediaPermissions?: MediaPermissions
  outputDeviceId?: string
  onOutputFallback?: (failedDeviceId: string) => void
  movie: NonNullable<View['movie']>; session: Session; playback: Playback; allowed: boolean;
  clockOffset: number; send: (command: PlaybackCommand) => boolean
  seekAck?: SeekAck
  dockLaunchers?: ReactNode
  overlays?: ReactNode
  quietIndicators?: ReactNode
  indicatorPrefs?: IndicatorPrefs
  onIndicatorPrefsChange?: (prefs: IndicatorPrefs) => void
  cameraOverlay?: ReactNode
  dockMediaSlot?: ReactNode
}) {
  const video = useRef<HTMLVideoElement>(null)
  useEffect(() => {
    const el = video.current as (HTMLVideoElement & { setSinkId?: (id: string) => Promise<void> }) | null
    if (!el || typeof el.setSinkId !== 'function') return
    let cancelled = false
    void el.setSinkId(outputDeviceId || '').catch(() => {
      if (cancelled || !outputDeviceId) return
      void el.setSinkId?.('').catch(() => {})
      onOutputFallback?.(outputDeviceId)
    })
    return () => { cancelled = true }
  }, [outputDeviceId, onOutputFallback])
  const screenRef = useRef<HTMLDivElement>(null)
  const surfaceRef = useRef<HTMLDivElement>(null)
  const dotRef = useRef<HTMLDivElement>(null)
  const dotDragRef = useRef<{ pointerId: number; startX: number; startY: number; origX: number; origY: number; moved: boolean } | null>(null)
  const dotDragCleanupRef = useRef<(() => void) | null>(null)
  const suppressDotClickRef = useRef(false)
  const [zoom, setZoom] = useState<VideoZoomState>(DEFAULT_ZOOM_STATE)
  const zoomRef = useRef<VideoZoomState>(DEFAULT_ZOOM_STATE)
  const zoomRafRef = useRef(0)
  const pinchRef = useRef<{
    active: boolean
    suppressUntil: number
    startDist: number
    startMid: { x: number; y: number }
    startState: VideoZoomState
  }>({ active: false, suppressUntil: 0, startDist: 0, startMid: { x: 0, y: 0 }, startState: DEFAULT_ZOOM_STATE })
  const panRef = useRef<{
    id: number
    startX: number
    startY: number
    startTx: number
    startTy: number
    moved: boolean
  } | null>(null)
  const indicatorPrefsRef = useRef<IndicatorPrefs>({ visible: true })
  const onIndicatorPrefsChangeRef = useRef<((prefs: IndicatorPrefs) => void) | undefined>(undefined)
  const [dotDragging, setDotDragging] = useState(false)
  const [dotPos, setDotPos] = useState<IndicatorPosition | null>(null)
  const effectiveIndicatorPrefs = indicatorPrefs ?? { visible: true }
  indicatorPrefsRef.current = effectiveIndicatorPrefs
  onIndicatorPrefsChangeRef.current = onIndicatorPrefsChange
  const [bufferedRanges, setBufferedRanges] = useState<BufferedRange[]>([])
  const lastBufferedKeyRef = useRef('')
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
  const { allowed: subtitlesAllowed, effectiveSelection: effectiveSubSelection } = resolveSubtitleDisplay(subSelection, mediaPermissions)
  const audioStart = useRef<number | null>(null)
  const timer = useRef<number>(0)
  const [src, source] = useState('')
  const [viewerId, setViewerId] = useState('')
  const [initialRoute] = useState(() => assess('initial'))
  const [compatActive, setCompatActive] = useState(() => shouldUseCompat(movie.compat, initialRoute, 'initial'))
  const audioTracks = movie.compat?.audioTracks ?? []
  const isMultiAudio = Boolean(compatActive && movie.compat?.multiAudio && audioTracks.length >= 2)
  const [choice, setChoice] = useState<AudioChoice | null>(null)
  const [retryTrack, setRetryTrack] = useState('')
  const audioLock = movie.compat?.audioLock ?? 0
  const personalId = personalTrack(choice, movie.id, audioLock, audioTracks, mediaPermissions)
  const roomAudio = defaultAudioTrack(audioTracks, movie.compat?.defaultAudio)
  const followLabel = roomAudio ? `Follow Room Default (${formatAudioTrackOption(roomAudio)})` : 'No audio available'
  const [audioStatus, setAudioStatus] = useState('')
  const [audioError, setAudioError] = useState('')
  const [activeAudioId, setActiveAudioId] = useState('')
  const effectiveAudio = resolveEffectiveAudioTrack(audioTracks, movie.compat?.defaultAudio, personalId, mediaPermissions)
  const audioAllowed = effectiveAudio.allowed
  useEffect(() => {
    if (choice && !personalId) setChoice(null)
  }, [choice, personalId])
  // Restricted masters contain only one rendition. Reload only when that set
  // changes or a missed lock invalidates the previously buffered audio.
  const narrowed = audioAllowed && !!retryTrack && retryTrack === effectiveAudio.effectiveTrackId
  useEffect(() => {
    if (retryTrack && !narrowed) setRetryTrack('')
  }, [retryTrack, narrowed])
  const audioPolicyKey = isMultiAudio ? `${audioLock}:${audioAllowed && !narrowed ? 'all' : effectiveAudio.effectiveTrackId}` : 'single'
  const desired = { id: effectiveAudio.effectiveTrackId, label: effectiveAudio.label, roomAudio, audioPolicyKey }
  const desiredAudioRef = useRef(desired)
  desiredAudioRef.current = desired
  const hlsRef = useRef<HlsType | null>(null)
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
  const hiddenRef = useRef(false)
  hiddenRef.current = hidden
  const surfacePointerRef = useRef<ReturnType<typeof createSurfacePointerTracker> | null>(null)
  if (!surfacePointerRef.current) surfacePointerRef.current = createSurfacePointerTracker()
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
  const dragState = useRef<ScrubDrag | null>(null)
  const seekInputRef = useRef<HTMLInputElement>(null)
  const pending = useRef<SeekHold | null>(null)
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

  const clearBuffered = useCallback(() => {
    if (lastBufferedKeyRef.current !== '') {
      lastBufferedKeyRef.current = ''
      setBufferedRanges([])
    }
  }, [])

  const syncBuffered = useCallback(() => {
    const v = video.current
    if (!v || failed.current) {
      clearBuffered()
      return
    }
    const generationReady = !compatActive || (compatGen > 0 && attachedGenRef.current === compatGen)
    const effDuration = compatDuration || v.duration
    const next = computeBufferedRanges(v.buffered, effDuration, compatOffsetRef.current, generationReady)
    const key = serializeBufferedRanges(next)
    if (key !== lastBufferedKeyRef.current) {
      lastBufferedKeyRef.current = key
      setBufferedRanges(next)
    }
  }, [compatActive, compatDuration, compatGen, clearBuffered])

  useEffect(() => {
    const v = video.current
    if (!v) return
    syncBuffered()
    const events = ['progress', 'loadedmetadata', 'durationchange', 'seeked', 'canplay', 'playing', 'timeupdate', 'emptied'] as const
    for (const evt of events) v.addEventListener(evt, syncBuffered)
    return () => {
      for (const evt of events) v.removeEventListener(evt, syncBuffered)
    }
  }, [src, compatActive, compatGen, error, syncBuffered])

  const reclampDot = useCallback(() => {
    if (effectiveIndicatorPrefs.xRatio === undefined || effectiveIndicatorPrefs.yRatio === undefined) {
      setDotPos(null)
      return
    }
    const screen = screenRef.current
    const dot = dotRef.current
    if (!screen || !dot) return
    const sr = screen.getBoundingClientRect()
    const dr = dot.getBoundingClientRect()
    if (sr.width <= 0 || sr.height <= 0 || dr.width <= 0 || dr.height <= 0) return
    setDotPos(resolveIndicatorPosition(effectiveIndicatorPrefs, dr.width, dr.height, sr.width, sr.height))
  }, [effectiveIndicatorPrefs])

  useEffect(() => {
    reclampDot()
    window.addEventListener('resize', reclampDot)
    window.addEventListener('orientationchange', reclampDot)
    document.addEventListener('fullscreenchange', reclampDot)
    return () => {
      window.removeEventListener('resize', reclampDot)
      window.removeEventListener('orientationchange', reclampDot)
      document.removeEventListener('fullscreenchange', reclampDot)
    }
  }, [reclampDot, hidden, dotDragging, effectiveIndicatorPrefs.visible])

  useEffect(() => () => {
    dotDragCleanupRef.current?.()
    if (zoomRafRef.current) window.cancelAnimationFrame(zoomRafRef.current)
  }, [])

  const applyZoom = useCallback((next: VideoZoomState, commitState = true) => {
    zoomRef.current = next
    const v = video.current
    if (v) {
      v.style.objectFit = next.fitMode === 'fill' ? 'cover' : 'contain'
      v.style.transform = videoTransformCss(next)
      v.dataset.zoomScale = String(next.scale)
      v.dataset.zoomTx = String(next.tx)
      v.dataset.zoomTy = String(next.ty)
      v.dataset.fitMode = next.fitMode
    }
    if (commitState) {
      if (zoomRafRef.current) {
        window.cancelAnimationFrame(zoomRafRef.current)
        zoomRafRef.current = 0
      }
      setZoom(next)
    } else if (!zoomRafRef.current) {
      zoomRafRef.current = window.requestAnimationFrame(() => {
        zoomRafRef.current = 0
        setZoom(zoomRef.current)
      })
    }
  }, [])

  const resetZoom = useCallback(() => {
    pinchRef.current.active = false
    panRef.current = null
    applyZoom(DEFAULT_ZOOM_STATE, true)
  }, [applyZoom])

  const toggleFitFill = useCallback(() => {
    const nextFit = zoomRef.current.fitMode === 'fill' ? 'fit' : 'fill'
    applyZoom({ fitMode: nextFit, scale: 1, tx: 0, ty: 0 }, true)
  }, [applyZoom])

  const reclampZoom = useCallback(() => {
    const surf = surfaceRef.current
    const v = video.current
    if (!surf || !v) return
    const rect = surf.getBoundingClientRect()
    if (rect.width <= 0 || rect.height <= 0) return
    const cur = zoomRef.current
    const clamped = clampZoomState(cur, rect.width, rect.height, v.videoWidth, v.videoHeight)
    if (clamped.scale !== cur.scale || clamped.tx !== cur.tx || clamped.ty !== cur.ty || clamped.fitMode !== cur.fitMode) {
      applyZoom(clamped, true)
    }
  }, [applyZoom])

  useEffect(() => {
    resetZoom()
  }, [movie.id, resetZoom])

  useEffect(() => {
    reclampZoom()
    window.addEventListener('resize', reclampZoom)
    window.addEventListener('orientationchange', reclampZoom)
    document.addEventListener('fullscreenchange', reclampZoom)
    return () => {
      window.removeEventListener('resize', reclampZoom)
      window.removeEventListener('orientationchange', reclampZoom)
      document.removeEventListener('fullscreenchange', reclampZoom)
    }
  }, [reclampZoom])

  // Non-passive touch handlers on .movie-surface block browser page pinch-zoom
  // while keeping normal page scrolling/accessibility outside the video area.
  useEffect(() => {
    const surf = surfaceRef.current
    if (!surf) return
    const isBlockedTarget = (target: EventTarget | null) =>
      target instanceof HTMLElement && Boolean(target.closest('.movie-controls, .notifications, .notification-panel, .chat-widget, .chat-panel, .settings-panel, .camera-layer, .quiet-indicators, .zoom-reset-btn, button, input, select'))
    const onTouchStart = (e: TouchEvent) => {
      if (isBlockedTarget(e.target)) return
      if (e.touches.length >= 2) {
        e.preventDefault()
        e.stopPropagation()
        tapArbitrator.current?.cancel()
        panRef.current = null
        const t0 = e.touches[0], t1 = e.touches[1]
        const rect = surf.getBoundingClientRect()
        const mid = touchMidpoint({ x: t0.clientX, y: t0.clientY }, { x: t1.clientX, y: t1.clientY })
        pinchRef.current = {
          active: true,
          suppressUntil: performance.now() + 450,
          startDist: touchDistance({ x: t0.clientX, y: t0.clientY }, { x: t1.clientX, y: t1.clientY }),
          startMid: { x: mid.x - (rect.left + rect.width / 2), y: mid.y - (rect.top + rect.height / 2) },
          startState: zoomRef.current,
        }
        return
      }
      if (e.touches.length === 1 && isZoomScaled(zoomRef.current) && !pinchRef.current.active && performance.now() >= pinchRef.current.suppressUntil) {
        const t = e.touches[0]
        panRef.current = {
          id: t.identifier,
          startX: t.clientX,
          startY: t.clientY,
          startTx: zoomRef.current.tx,
          startTy: zoomRef.current.ty,
          moved: false,
        }
      }
    }
    const onTouchMove = (e: TouchEvent) => {
      const pinch = pinchRef.current
      if (pinch.active && e.touches.length >= 2) {
        e.preventDefault()
        e.stopPropagation()
        tapArbitrator.current?.cancel()
        const t0 = e.touches[0], t1 = e.touches[1]
        const p0 = { x: t0.clientX, y: t0.clientY }, p1 = { x: t1.clientX, y: t1.clientY }
        const rect = surf.getBoundingClientRect()
        const mid = touchMidpoint(p0, p1)
        const midFromCenter = { x: mid.x - (rect.left + rect.width / 2), y: mid.y - (rect.top + rect.height / 2) }
        const dist = touchDistance(p0, p1)
        if (pinch.startDist < 8) {
          if (dist < 8) return
          pinch.startDist = dist
          pinch.startMid = midFromCenter
          pinch.startState = zoomRef.current
          return
        }
        const v = video.current
        const next = computePinchState(
          pinch.startState, pinch.startDist, dist, pinch.startMid, midFromCenter,
          rect.width, rect.height, v?.videoWidth ?? 0, v?.videoHeight ?? 0,
        )
        applyZoom(next, false)
        return
      }
      const pan = panRef.current
      if (pan && e.touches.length === 1 && !pinch.active) {
        const t = Array.from(e.touches).find(item => item.identifier === pan.id)
        if (!t) return
        const dx = t.clientX - pan.startX
        const dy = t.clientY - pan.startY
        if (!pan.moved && Math.hypot(dx, dy) < PAN_DRAG_THRESHOLD_PX) return
        if (!pan.moved) {
          pan.moved = true
          tapArbitrator.current?.cancel()
        }
        e.preventDefault()
        e.stopPropagation()
        const rect = surf.getBoundingClientRect()
        const v = video.current
        const clamped = clampZoomTranslation(
          pan.startTx + dx, pan.startTy + dy, zoomRef.current.scale,
          rect.width, rect.height, v?.videoWidth ?? 0, v?.videoHeight ?? 0, zoomRef.current.fitMode,
        )
        applyZoom({ ...zoomRef.current, tx: clamped.tx, ty: clamped.ty }, false)
      }
    }
    const finishTouch = (e: TouchEvent) => {
      if (pinchRef.current.active) {
        e.stopPropagation()
        pinchRef.current.suppressUntil = performance.now() + 450
        if (e.touches.length < 2) {
          pinchRef.current.active = false
          applyZoom(zoomRef.current, true)
        }
        return
      }
      if (panRef.current) {
        const stillPresent = Array.from(e.touches).some(item => item.identifier === panRef.current?.id)
        if (!stillPresent) {
          if (panRef.current.moved) {
            pinchRef.current.suppressUntil = performance.now() + 250
            applyZoom(zoomRef.current, true)
          }
          panRef.current = null
        }
      }
    }
    surf.addEventListener('touchstart', onTouchStart, { passive: false })
    surf.addEventListener('touchmove', onTouchMove, { passive: false })
    surf.addEventListener('touchend', finishTouch, { passive: false })
    surf.addEventListener('touchcancel', finishTouch, { passive: false })
    return () => {
      surf.removeEventListener('touchstart', onTouchStart)
      surf.removeEventListener('touchmove', onTouchMove)
      surf.removeEventListener('touchend', finishTouch)
      surf.removeEventListener('touchcancel', finishTouch)
    }
  }, [error, applyZoom])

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
  function releaseSeekCapture(pointerId?: number) {
    const el = seekInputRef.current
    if (!el || pointerId === undefined) return
    try {
      if (el.hasPointerCapture?.(pointerId)) el.releasePointerCapture(pointerId)
    } catch { /* Pointer may already be released or detached during unmount. */ }
  }
  function clearSeekHold() {
    pending.current = null
    window.clearTimeout(seekTimer.current)
    if (!dragging.current) setPreview(undefined)
  }
  function cancelSeek() {
    const activePointer = dragState.current?.pointerId
    dragState.current = null
    dragging.current = false
    pending.current = null
    window.clearTimeout(seekTimer.current)
    releaseSeekCapture(activePointer)
    setPreview(undefined)
  }
  function commitSeek(position: number) {
    tapArbitrator.current?.cancel()
    const activePointer = dragState.current?.pointerId
    dragState.current = null
    dragging.current = false
    releaseSeekCapture(activePointer)
    window.clearTimeout(seekTimer.current)
    const clamped = clampSeekPosition(position, displayDuration)
    if (!allowed || !Number.isFinite(position)) { cancelSeek(); return }
    const id = crypto.randomUUID?.() ?? `${Date.now()}-${Math.random()}`
    pending.current = { id, position: clamped, startedAt: performance.now(), acked: false }
    setPreview(clamped)
    if (!send({ action: 'seek', movieId: movie.id, position: clamped, requestId: id })) { cancelSeek(); return }
    // Drop the optimistic hold only if the server or media element never settles.
    seekTimer.current = window.setTimeout(() => {
      if (pending.current?.id === id) clearSeekHold()
    }, DEFAULT_SEEK_HOLD_MS)
  }
  useEffect(() => {
    if (!allowed) { cancelSeek(); return }
    const next = applySeekAck(pending.current, seekAck)
    if (next === null) return
    if (next === 'cancel') { cancelSeek(); return }
    pending.current = next
  }, [allowed, playback.revision, seekAck])
  useEffect(() => {
    if (!displayDuration) cancelSeek()
  }, [displayDuration])
  useEffect(() => () => {
    const activePointer = dragState.current?.pointerId
    dragState.current = null
    dragging.current = false
    pending.current = null
    window.clearTimeout(seekTimer.current)
    releaseSeekCapture(activePointer)
  }, [])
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
      if (dragging.current) return
      const hold = pending.current
      if (hold && hold.acked && hold.ackRevision !== undefined && (playback.seekRevision ?? 0) > hold.ackRevision) {
        clearSeekHold()
      } else if (hold && performance.now() - hold.startedAt >= DEFAULT_SEEK_HOLD_MS) {
        clearSeekHold()
      } else if (shouldHoldAlign(hold, playback.revision)) {
        return
      }
      if (v.readyState === 0 || (movie.tracks && !v.videoWidth)) return
      const effectiveDuration = compatDuration || v.duration
      const target = targetPosition(playback, performance.now() + clockOffset, effectiveDuration)
      const offset = compatOffsetRef.current
      const compatWaiting = Boolean(
        compatActive && (
          (compatGen > 0 && attachedGenRef.current !== compatGen) ||
          target < offset ||
          (Number.isFinite(v.duration) && v.duration > 0 && toLocalTime(target, offset) > v.duration + 0.05)
        ),
      )
      // Wait for the server's new compat generation when a distant seek jumps outside the cached window.
      if (compatWaiting) return
      const localTarget = toLocalTime(target, offset)
      const atEnd = Number.isFinite(effectiveDuration) && effectiveDuration > 0 && target >= effectiveDuration - 0.05
      const shouldPlay = playback.playing && !atEnd
      if (!shouldPlay) { v.pause(); v.playbackRate = 1 }
      const operation = mediaSeek.current
      if (v.seeking) {
        // Recover from small B-frame/AAC-priming leading gaps (e.g. ct=4.0 vs buffered=[4.058..])
        // that stall paused or slow mobile MSE seeks at HAVE_METADATA ("Syncing...").
        if (compatActive && v.readyState < 2 && v.buffered.length > 0) {
          const snap = leadingBufferGapTarget(v.currentTime, v.buffered, 0.5, true)
          if (snap !== null) v.currentTime = snap
        }
        return
      }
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
      // Never seek backwards out of a decoded leading edge back into a B-frame/AAC-priming hole
      // (prevents paused 4.000 <-> 4.088+ ping-pong when localTarget precedes the first IDR frame).
      const intoLeadingHole = compatActive && !shouldPlay && v.buffered.length > 0 &&
        localTarget < v.buffered.start(0) + 0.2 && v.currentTime >= v.buffered.start(0) &&
        v.currentTime - localTarget <= 0.25
      // Let a recovering decoder present data before another background seek.
      // A new command always takes precedence.
      const deferred = !changed && shouldPlay && recovering.current
      if (adjust.seek && !deferred && !intoLeadingHole) {
        mediaSeek.current = { revision: playback.revision, target: localTarget }
        v.currentTime = localTarget
      } else if ((!adjust.seek || intoLeadingHole) && v.readyState >= 2) {
        applied.current = playback.revision
      }
      if (pending.current) {
        const sourceTime = toSourceTime(v.currentTime, offset)
        const decision = shouldReleaseSeekHold({
          hold: pending.current,
          playbackRevision: playback.revision,
          playbackSeekRevision: playback.seekRevision ?? 0,
          sourceTime,
          expectedTarget: target,
          effectiveDuration,
          videoSeeking: v.seeking,
          readyState: v.readyState,
          compatWaiting,
          appliedMatchesRevision: applied.current === playback.revision,
          nowMs: performance.now(),
        })
        if (decision !== 'keep') {
          if (decision === 'release-at-video') setTime(sourceTime)
          clearSeekHold()
        }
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
    hiddenRef.current = false
    hide(false)
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      hiddenRef.current = true
      hide(true)
    }, 3000)
  }, [])
  // Restart the ~3s inactivity timer whenever playback starts or fullscreen changes.
  useEffect(() => {
    if (playing) activity()
  }, [playing, activity])
  useEffect(() => {
    const onFsChange = () => {
      surfacePointerRef.current?.reset()
      tapArbitrator.current?.cancel()
      activity()
    }
    document.addEventListener('fullscreenchange', onFsChange)
    return () => {
      document.removeEventListener('fullscreenchange', onFsChange)
      surfacePointerRef.current?.reset()
    }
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
    const master = compatPlaylistUrl(movie.id, compatGen, !session.host && !session.remote ? viewerId : undefined, remoteDesktop)
    const playlist = narrowed ? master + (master.includes('?') ? '&' : '?') + 'audio=' + encodeURIComponent(retryTrack) : master
    const attachNative = () => {
      nativeHlsRef.current = true
      attachedGenRef.current = compatGen
      compatOffsetRef.current = nextFallbackOffset
      const url = new URL(playlist, window.location.href)
      if (isMultiAudio) url.searchParams.set('audio', desiredAudioRef.current.id)
      v.src = url.href
    }
    let cancelled = false
    let transientRetries = 0
    let retryTimer = 0
    setStatus('Preparing compatible audio…')
    setAudioStatus('')
    setAudioError('')
    setActiveAudioId('')
    clearBuffered()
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
        // Start late joiners (and policy reloads) at the room's current position within the sliding window.
        const sc = syncClockRef.current
        const initTarget = targetPosition(sc.playback, performance.now() + sc.clockOffset, sc.compatDuration || Infinity)
        const baseOffset = sc.compatWindowStart > sc.compatOffset ? sc.compatWindowStart : sc.compatOffset
        const initLocal = toLocalTime(initTarget, baseOffset)
        const hls = new Hls({
          enableWorker: false,
          lowLatencyMode: false,
          // A multi-audio client fetches separate audio and video fragments.
          // Bound refill bursts when several viewers change policy together.
          maxBufferLength: isMultiAudio ? 8 : 16,
          maxMaxBufferLength: isMultiAudio ? 12 : 32,
          startPosition: initLocal,
          manifestLoadingMaxRetry: 6,
          levelLoadingMaxRetry: 6,
          fragLoadingMaxRetry: 6,
        })
        hlsRef.current = hls
        const syncDesiredAudio = () => {
          if (cancelled || hlsRef.current !== hls || desiredAudioRef.current.audioPolicyKey !== audioPolicyKey || !hls.audioTracks?.length) return
          const targetIdx = findHlsAudioTrackIndex(hls.audioTracks, desiredAudioRef.current.id, desiredAudioRef.current.label)
          if (targetIdx >= 0 && hls.audioTrack !== targetIdx) {
            hls.audioTrack = targetIdx
          }
          const cur = hls.audioTracks[hls.audioTrack]
          setActiveAudioId(trackIdFromHlsUrl(cur?.url))
        }
        hls.on(Hls.Events.MANIFEST_PARSED, syncDesiredAudio)
        hls.on(Hls.Events.AUDIO_TRACKS_UPDATED, syncDesiredAudio)
        hls.on(Hls.Events.AUDIO_TRACK_SWITCHED, (_, data) => {
          if (cancelled || hlsRef.current !== hls) return
          const cur = hls.audioTracks[data.id]
          if (desiredAudioRef.current.audioPolicyKey !== audioPolicyKey || trackIdFromHlsUrl(cur?.url) !== desiredAudioRef.current.id) {
            syncDesiredAudio()
            return
          }
          setActiveAudioId(trackIdFromHlsUrl(cur?.url))
          setAudioStatus('')
          setAudioError('')
        })
        hls.on(Hls.Events.LEVEL_LOADED, (_, data) => {
          if (cancelled) return
          const f0 = data.details?.fragments?.[0]
          attachedGenRef.current = compatGen
          compatOffsetRef.current = sourceBaseFromFragment(f0?.start, f0?.programDateTime, attachedFallbackOffsetRef.current)
          syncBuffered()
        })
        hls.on(Hls.Events.FRAG_BUFFERED, () => {
          if (cancelled || video.current !== v || !v.seeking || v.readyState >= 2 || v.buffered.length === 0) return
          const snap = leadingBufferGapTarget(v.currentTime, v.buffered, 0.5, true)
          if (snap !== null) v.currentTime = snap
        })
        hls.on(Hls.Events.ERROR, (_, data) => {
          if (cancelled || desiredAudioRef.current.audioPolicyKey !== audioPolicyKey) return
          const code = data.response?.code
          const isAudioErr =
            data.details === Hls.ErrorDetails.AUDIO_TRACK_LOAD_ERROR ||
            data.details === Hls.ErrorDetails.AUDIO_TRACK_LOAD_TIMEOUT ||
            (data.details === Hls.ErrorDetails.FRAG_LOAD_ERROR && data.frag?.type === 'audio')
          if (isAudioErr) {
            if (code === 403) {
              // Do not reload with obsolete permissions while the new snapshot is in flight.
              setChoice(null)
              setAudioStatus('')
              setAudioError('Audio access changed. Following the room default.')
              return
            }
            if (data.fatal && hls.audioTracks?.length) {
              const fallback = desiredAudioRef.current.roomAudio
              const defIdx = findHlsAudioTrackIndex(hls.audioTracks, fallback?.id ?? '')
              if (defIdx >= 0 && hls.audioTrack !== defIdx) {
                setChoice(null)
                setAudioError('Selected audio track failed to load. Switching to room default.')
                setAudioStatus('')
                hls.audioTrack = defIdx
                return
              }
            }
          }
          if (!data.fatal) return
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
        attachNative()
      } else {
        playbackFailed('This device does not support compatible audio playback (HLS/MSE).')
      }
    }).catch(() => {
      if (cancelled || video.current !== v || failed.current) return
      if (canPlayNativeHls(v)) {
        attachNative()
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
  }, [compatActive, movie.compat?.available, compatGen, movie.id, src, session, viewerId, error, playbackFailed, audioPolicyKey])
  // Switch viewer-local audio rendition in place without touching video, clock, or other viewers.
  useEffect(() => {
    const v = video.current
    if (nativeHlsRef.current && isMultiAudio && v?.src) {
      const url = new URL(v.src)
      if (url.searchParams.get('audio') !== effectiveAudio.effectiveTrackId) {
        url.searchParams.set('audio', effectiveAudio.effectiveTrackId)
        applied.current = -1
        mediaSeek.current = null
        v.src = url.href
      }
      return
    }
    const hls = hlsRef.current
    if (!hls || !isMultiAudio || !hls.audioTracks?.length) return
    const targetIdx = findHlsAudioTrackIndex(hls.audioTracks, effectiveAudio.effectiveTrackId, effectiveAudio.label)
    if (targetIdx >= 0 && hls.audioTrack !== targetIdx) {
      setAudioStatus('Switching audio…')
      setAudioError('')
      hls.audioTrack = targetIdx
      // hls.js flushes the old audio before the new rendition arrives. If the
      // decoder then stops advancing, retry once with only the requested track
      // in this viewer's master. A new intent or policy cancels the check.
      if (!v || narrowed) return
      let previous = v.currentTime
      let checks = 0
      const timer = window.setInterval(() => {
        const stuck = !v.paused && !v.seeking && v.readyState < 3 && Math.abs(v.currentTime - previous) < 0.05
        previous = v.currentTime
        if (++checks >= 3 || stuck && checks >= 2) {
          window.clearInterval(timer)
          if (stuck && hlsRef.current === hls && desiredAudioRef.current.id === effectiveAudio.effectiveTrackId &&
              desiredAudioRef.current.audioPolicyKey === audioPolicyKey) {
            setRetryTrack(effectiveAudio.effectiveTrackId)
          }
        }
      }, 1200)
      return () => window.clearInterval(timer)
    } else if (targetIdx >= 0) {
      setActiveAudioId(trackIdFromHlsUrl(hls.audioTracks[targetIdx]?.url))
    }
  }, [isMultiAudio, effectiveAudio.effectiveTrackId, effectiveAudio.label, audioPolicyKey, compatGen, narrowed])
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
  // Keep native text tracks suspended while host policy disables subtitles,
  // and restore the viewer's saved preference when re-enabled.
  useEffect(() => {
    const tracks = video.current?.textTracks
    if (!tracks) return
    const list = Array.from(tracks).filter(t => t.kind === 'subtitles' || t.kind === 'captions')
    list.forEach((t, i) => {
      t.mode = subtitlesAllowed && subSelection === `native:${i}` ? 'showing' : 'disabled'
    })
    if (!subtitlesAllowed) setSubError('')
  }, [subtitlesAllowed, subSelection, captions.length])
  // Load selected embedded server-extracted subtitle track on demand per viewer.
  useEffect(() => {
    if (!subtitlesAllowed || !subSelection.startsWith('emb:')) return
    const idx = Number(subSelection.slice(4))
    if (!Number.isInteger(idx) || embSubCues[idx]) return
    const remoteDesktop = !session.host && !!session.remote
    if (!session.host && !session.remote && !viewerId) return
    let active = true
    setSubError('')
    const url = subtitleTrackUrl(movie.id, idx, !session.host && !session.remote ? viewerId : undefined, remoteDesktop)
    fetch(url)
      .then(async res => {
        if (!res.ok) throw new Error(res.status === 413 ? 'Subtitle track is too large.' : res.status === 403 ? 'Subtitles are disabled by the host.' : 'Subtitle track unavailable.')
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
  }, [subtitlesAllowed, subSelection, embSubCues, movie.id, session, viewerId])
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
  const { supported: supportedEmbeddedSubs, unsupported: unsupportedEmbeddedSubs } = partitionEmbeddedSubtitles(embeddedSubs)
  const activeCues = effectiveSubSelection === 'local'
    ? (localSub?.cues ?? [])
    : effectiveSubSelection.startsWith('emb:')
      ? (embSubCues[Number(effectiveSubSelection.slice(4))] ?? [])
      : []
  const activeLines = subtitlesAllowed ? activeSubtitleLines(activeCues, preview ?? time) : []
  const displayedStatus = error
    ? 'Playback unavailable'
    : compatWarningActive && (status === 'Ready' || status === 'Checking compatibility…')
      ? 'Compatibility unavailable · Direct attempt'
      : status
  const safeDuration = Number.isFinite(displayDuration) && displayDuration > 0 ? displayDuration : 0
  const playedPct = safeDuration > 0 ? Math.min(100, Math.max(0, ((preview ?? time) / safeDuration) * 100)) : 0
  const dotStyle = dotPos ? { left: `${dotPos.x}px`, top: `${dotPos.y}px`, right: 'auto' as const } : undefined
  const zoomActive = isZoomActive(zoom)
  const zoomScaled = isZoomScaled(zoom)
  const videoTransform = videoTransformCss(zoom)
  const videoStyle = {
    objectFit: (zoom.fitMode === 'fill' ? 'cover' : 'contain') as 'cover' | 'contain',
    transform: videoTransform || undefined,
  }
  const unsupportedHasBitmap = unsupportedEmbeddedSubs.some(t => t.kind === 'bitmap' || ['hdmv_pgs_subtitle', 'pgs', 'pgssub', 'dvd_subtitle', 'dvdsub', 'vobsub', 'dvb_subtitle', 'dvbsub', 'xsub'].includes(t.codec.toLowerCase()))
  const onlyUnsupportedSubs = Boolean(subtitlesAllowed && unsupportedEmbeddedSubs.length > 0 && !supportedEmbeddedSubs.length && !captions.length && !localSub && displayDuration > 0)
  const noSubsDetected = Boolean(subtitlesAllowed && info?.subtitles && !captions.length && !embeddedSubs.length && !localSub && displayDuration > 0)
  return <section className="movie" aria-label="Movie player">
    <div className="movie-meta-line">
      <strong title={movie.name}>{movie.name}</strong>
      {info && <small>{info.summary}{compatActive && ' → AAC audio compatibility'}{onlyUnsupportedSubs && (unsupportedHasBitmap ? ' · Embedded bitmap subtitles unsupported' : ' · Embedded subtitles unsupported')}{noSubsDetected && ' · Embedded subtitles unavailable on this device'}
        {!error && !compatActive && !compatWarningActive && check === 'initial' && route === 'audio' && ' · Audio support uncertain on this device'}</small>}
      <small>{error ? 'Playback unavailable' : `${displayedStatus} · ${allowed ? 'Controls enabled' : 'Following host'} · Volume is personal`}</small>
    </div>
    {fullscreenError && <p className="error" role="alert">{fullscreenError}</p>}
    {!error && warning && <p className="error" role="status">{warning}</p>}
    {audioError && <p className="error" role="status">{audioError}</p>}
    {subError && <p className="error" role="status">{subError}</p>}
    <div ref={screenRef} className={'movie-screen' + (hidden && !blocked && preview === undefined ? ' quiet' : '') + (playing ? ' playing' : '')} onPointerMove={event => {
      if (dotDragRef.current) return
      if (lastPointer.current?.x === event.clientX && lastPointer.current?.y === event.clientY) return
      lastPointer.current = { x: event.clientX, y: event.clientY }; activity()
    }} onPointerDown={activity} onKeyDown={activity}>
      {error ? <div className="movie-problem" role="alert">
        <h2>Movie unavailable</h2>
        <p>{error}</p>
        {!session.host && <p>You’re still in the room. The host can choose another movie.</p>}
      </div> : <div ref={surfaceRef} className={'movie-surface' + (zoomScaled ? ' zoomed' : '')} onPointerDown={event => {
        const target = event.target
        const blockedTarget = target instanceof HTMLElement && Boolean(target.closest('.movie-controls, .notifications, .notification-panel, .chat-widget, .chat-panel, .settings-panel, .camera-layer, .quiet-indicators, .zoom-reset-btn, button, input, select'))
        const isFullscreen = Boolean(document.fullscreenElement || document.documentElement.classList.contains('native-fullscreen'))
        const controlsHidden = hiddenRef.current && !blocked && preview === undefined && Boolean(screenRef.current?.classList.contains('playing'))
        surfacePointerRef.current?.pointerDown({
          pointerId: event.pointerId,
          pointerType: event.pointerType,
          isFullscreen,
          controlsHidden,
          blocked: blockedTarget || Boolean(dotDragRef.current),
        })
      }} onPointerCancel={event => {
        surfacePointerRef.current?.pointerCancel(event.pointerId)
        tapArbitrator.current?.cancel()
      }} onPointerUp={event => {
        const outcome = surfacePointerRef.current?.pointerUp(event.pointerId) ?? 'ignore'
        if (dotDragRef.current || pinchRef.current.active || performance.now() < pinchRef.current.suppressUntil || panRef.current?.moved) {
          tapArbitrator.current?.cancel()
          return
        }
        if (outcome === 'wake-only') {
          activity()
          return
        }
        if (outcome !== 'tap') {
          tapArbitrator.current?.cancel()
          return
        }
        activity()
        if (!allowed || !displayDuration || event.button !== 0) return
        const target = event.target
        if (target instanceof HTMLElement && target.closest('.movie-controls, .notifications, .notification-panel, .chat-widget, .chat-panel, .settings-panel, .camera-layer, .quiet-indicators, .zoom-reset-btn, button, input, select')) return
        const bounds = event.currentTarget.getBoundingClientRect()
        const side: -1 | 1 = event.clientX < bounds.left + bounds.width / 2 ? -1 : 1
        tapIntent.current = { revision: playback.revision, playing: playback.playing }
        tapArbitrator.current?.tap(side, allowed)
      }}><video ref={video} src={compatActive ? undefined : (src || undefined)} preload="metadata" playsInline
        style={videoStyle}
        data-zoom-scale={zoom.scale}
        data-zoom-tx={zoom.tx}
        data-zoom-ty={zoom.ty}
        data-fit-mode={zoom.fitMode}
        onLoadedMetadata={e => {
          const v = e.currentTarget
          // A generation can start exactly on a paused keyframe. Local time
          // stays at zero, so neither seeked nor timeupdate is guaranteed.
          setTime(toSourceTime(v.currentTime, compatOffsetRef.current))
          setDuration(v.duration || 0)
          reclampZoom()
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
        }} />{!error && activeLines.length > 0 && <div className="subtitle-overlay" aria-live="off">
          {activeLines.map((line, i) => <div key={i} className="subtitle-cue">{line}</div>)}
        </div>}</div>}
      {seekFeedback && <div className={'seek-feedback ' + (seekFeedback.side < 0 ? 'left' : 'right')} aria-hidden="true">{seekFeedback.label}</div>}
      {!error && zoomActive && <button
        type="button"
        className="zoom-reset-btn"
        aria-label="Reset zoom"
        onPointerDown={e => e.stopPropagation()}
        onPointerUp={e => e.stopPropagation()}
        onClick={e => { e.stopPropagation(); activity(); resetZoom() }}
      >{zoomScaled ? `Reset ${zoom.scale.toFixed(2).replace(/\.?0+$/, '')}×` : 'Reset Fill'}</button>}
      {!error && <div className={'movie-overlay' + (zoomActive ? ' offset' : '')} aria-live="polite">{warning || (status === 'Buffering…' || status === 'Syncing…' ? status : '')}</div>}
      {cameraOverlay}
      {effectiveIndicatorPrefs.visible && <div
        ref={dotRef}
        className={'quiet-indicators' + (dotDragging ? ' dragging' : '')}
        style={dotStyle}
        onPointerDown={event => {
          event.stopPropagation()
          if (pinchRef.current.active || performance.now() < pinchRef.current.suppressUntil) return
          if (event.pointerType === 'mouse' && event.button !== 0) return
          window.clearTimeout(timer.current)
          const screen = screenRef.current
          const dot = event.currentTarget
          if (!screen) return
          const sr = screen.getBoundingClientRect()
          const dr = dot.getBoundingClientRect()
          suppressDotClickRef.current = false
          const drag = {
            pointerId: event.pointerId,
            startX: event.clientX,
            startY: event.clientY,
            origX: dr.left - sr.left,
            origY: dr.top - sr.top,
            moved: false,
          }
          dotDragCleanupRef.current?.()
          dotDragRef.current = drag
          const onMove = (e: PointerEvent) => {
            if (e.pointerId !== drag.pointerId) return
            if (!drag.moved && !isDragMovement(drag.startX, drag.startY, e.clientX, e.clientY)) return
            if (!drag.moved) {
              drag.moved = true
              suppressDotClickRef.current = true
              setDotDragging(true)
            }
            const sc = screenRef.current
            const el = dotRef.current
            if (!sc || !el) return
            const scr = sc.getBoundingClientRect()
            const elr = el.getBoundingClientRect()
            setDotPos(clampIndicatorPosition(
              { x: drag.origX + (e.clientX - drag.startX), y: drag.origY + (e.clientY - drag.startY) },
              elr.width, elr.height, scr.width, scr.height,
            ))
          }
          const finish = (e: PointerEvent, cancelled: boolean) => {
            if (e.pointerId !== drag.pointerId) return
            cleanup()
            dotDragRef.current = null
            if (!drag.moved) return
            setDotDragging(false)
            if (cancelled) {
              suppressDotClickRef.current = false
              reclampDot()
              return
            }
            const sc = screenRef.current
            const el = dotRef.current
            if (sc && el && onIndicatorPrefsChangeRef.current) {
              const scr = sc.getBoundingClientRect()
              const elr = el.getBoundingClientRect()
              const pos = clampIndicatorPosition(
                { x: drag.origX + (e.clientX - drag.startX), y: drag.origY + (e.clientY - drag.startY) },
                elr.width, elr.height, scr.width, scr.height,
              )
              setDotPos(pos)
              onIndicatorPrefsChangeRef.current({
                ...indicatorPrefsRef.current,
                ...toIndicatorRatios(pos, elr.width, elr.height, scr.width, scr.height),
              })
            }
            window.setTimeout(() => { suppressDotClickRef.current = false }, 0)
          }
          const onUp = (e: PointerEvent) => finish(e, false)
          const onCancel = (e: PointerEvent) => finish(e, true)
          const cleanup = () => {
            window.removeEventListener('pointermove', onMove)
            window.removeEventListener('pointerup', onUp)
            window.removeEventListener('pointercancel', onCancel)
            if (dotDragCleanupRef.current === cleanup) dotDragCleanupRef.current = null
          }
          dotDragCleanupRef.current = cleanup
          window.addEventListener('pointermove', onMove)
          window.addEventListener('pointerup', onUp)
          window.addEventListener('pointercancel', onCancel)
        }}
        onClickCapture={event => {
          if (suppressDotClickRef.current) {
            event.preventDefault()
            event.stopPropagation()
            suppressDotClickRef.current = false
          }
        }}
      >{quietIndicators}</div>}
      <div className="movie-controls" onFocus={activity} onPointerDown={event => event.stopPropagation()} onPointerUp={event => event.stopPropagation()}>
        {!error && blocked && playback.playing && <button type="button" className="dock-resume" onClick={() => {
          autoplayBlocked.current = false; setBlocked(false)
          const v = video.current
          void v?.play().catch(err => {
            if (v !== video.current || failed.current || err.name === 'AbortError') return
            if (err.name === 'NotAllowedError') { autoplayBlocked.current = true; setBlocked(true) }
            else mediaFailed(v.error?.code ?? 4)
          })
        }}>Resume on this device</button>}
        {!error && <div className="seek-track">
          <div className="seek-rail" aria-hidden="true">
            {bufferedRanges.map(r => (
              <span key={`${r.leftPct}:${r.widthPct}`} className="seek-buffered-range" data-start={r.start.toFixed(2)} data-end={r.end.toFixed(2)} style={{ left: `${r.leftPct}%`, width: `${r.widthPct}%` }} />
            ))}
            <span className="seek-played-fill" style={{ width: `${playedPct}%` }} />
          </div>
          <input ref={seekInputRef} aria-label="Seek movie" disabled={!allowed || !displayDuration} type="range" min="0" max={Number.isFinite(displayDuration) ? displayDuration : 0} step="0.1" value={preview ?? time}
            onPointerDown={e => {
              if (e.pointerType === 'mouse' && e.button !== 0) return
              if (dragState.current && dragState.current.pointerId !== e.pointerId) return
              tapArbitrator.current?.cancel()
              activity()
              pending.current = null
              window.clearTimeout(seekTimer.current)
              const startValue = clampSeekPosition(Number(e.currentTarget.value), displayDuration)
              dragging.current = true
              dragState.current = { pointerId: e.pointerId, value: startValue }
              setPreview(startValue)
              try { e.currentTarget.setPointerCapture?.(e.pointerId) } catch { /* Ignore synthetic or released pointer. */ }
            }}
            onPointerUp={e => {
              if (!dragging.current || dragState.current?.pointerId !== e.pointerId) return
              const finalValue = clampSeekPosition(Number(e.currentTarget.value), displayDuration)
              activity()
              commitSeek(finalValue)
            }}
            onPointerCancel={e => {
              if (dragState.current && dragState.current.pointerId !== e.pointerId) return
              cancelSeek()
            }}
            onLostPointerCapture={e => {
              if (dragging.current && dragState.current?.pointerId === e.pointerId) cancelSeek()
            }}
            onChange={e => {
              const position = clampSeekPosition(Number(e.currentTarget.value), displayDuration)
              if (dragging.current) {
                if (dragState.current) dragState.current.value = position
                activity()
                setPreview(position)
              } else {
                commitSeek(position)
              }
            }} />
        </div>}
        <div className="dock-row-primary">
          {!error && <div className="dock-transport">
            <button type="button" className="dock-icon" aria-label={playback.playing ? 'Pause' : 'Play'} title={playback.playing ? 'Pause' : 'Play'} disabled={!allowed || !displayDuration} onClick={togglePlayback}>
              {playback.playing ? <svg width="17" height="17" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><rect x="6" y="4" width="4" height="16" rx="1"/><rect x="14" y="4" width="4" height="16" rx="1"/></svg> :
                <svg width="17" height="17" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M6 4l15 8-15 8z"/></svg>}
            </button>
            <button type="button" className="dock-skip" disabled={!allowed || !displayDuration} onClick={() => command('skip', -intervalSeconds)}>−{intervalSeconds}s</button>
            <button type="button" className="dock-skip" disabled={!allowed || !displayDuration} onClick={() => command('skip', intervalSeconds)}>+{intervalSeconds}s</button>
            <span className="dock-time">{movieTime(preview ?? time, displayDuration)}</span>
            <select aria-label="Seek interval" value={intervalSeconds} onChange={e => setIntervalSeconds(Number(e.target.value))}>{[5, 10, 15, 30].map(n => <option key={n} value={n}>{n}s</option>)}</select>
            <input className="dock-volume" aria-label="Movie volume" type="range" min="0" max="1" step="0.05" value={volume} onChange={e => { const n = Number(e.target.value); setVolume(n); if (video.current) video.current.volume = n }} />
          </div>}
          <div className="dock-utility">
            {dockMediaSlot}
            <div className="dock-launchers">{dockLaunchers}</div>
            <div className="dock-view-group">
              {!error && <button
                type="button"
                className="dock-fit"
                aria-label={zoom.fitMode === 'fill' ? 'Fit video' : 'Fill screen'}
                aria-pressed={zoom.fitMode === 'fill'}
                title={zoom.fitMode === 'fill' ? 'Switch to Fit' : 'Switch to Fill'}
                onClick={e => { if (e.detail > 0) e.currentTarget.blur(); activity(); toggleFitFill() }}
              >{zoom.fitMode === 'fill' ? 'Fit' : 'Fill'}</button>}
              <button type="button" className="dock-icon" aria-label="Room fullscreen" title="Room fullscreen" onClick={event => {
                if (event.detail > 0) event.currentTarget.blur()
                activity()
                setFullscreenError('')
                void toggleFullscreen().catch(() => setFullscreenError('Fullscreen unavailable.'))
              }}>
                <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="M8 3H5a2 2 0 0 0-2 2v3m18 0V5a2 2 0 0 0-2-2h-3m0 18h3a2 2 0 0 0 2-2v-3M3 16v3a2 2 0 0 0 2 2h3"/></svg>
              </button>
            </div>
          </div>
        </div>
        {(!error || (session.host && management)) && <div className="dock-row-media">
          {!error && <>
            {isMultiAudio && session.host && roomAudio && <label className="dock-audio dock-audio-room">
              <span>Audio for Everyone</span>
              <select
                aria-label="Audio for Everyone"
                data-testid="player-room-audio-select"
                disabled={!!error}
                value={roomAudio.id}
                title={`Audio for Everyone: ${formatAudioTrackOption(roomAudio)}`}
                onChange={e => send({ action: 'default-audio', movieId: movie.id, id: e.target.value })}
              >
                {audioTracks.map(t => (
                  <option key={t.id} value={t.id}>
                    {formatAudioTrackOption(t)}
                  </option>
                ))}
              </select>
            </label>}
            {isMultiAudio && <label className="dock-audio">
              <span>My Audio · {effectiveAudio.label}</span>
              <select
                aria-label="My Audio"
                data-testid="audio-language-select"
                data-active-audio={activeAudioId}
                value={personalId}
                disabled={!audioAllowed}
                title={audioStatus || (personalId ? effectiveAudio.label : followLabel)}
                onChange={e => {
                  if (!audioAllowed) return
                  const nextId = e.target.value
                  setAudioError('')
                  setChoice(nextId ? { movieId: movie.id, lock: audioLock, id: nextId } : null)
                }}>
                <option value="">{followLabel}</option>
                {audioAllowed && audioTracks.map(t => (
                  <option key={t.id} value={t.id}>
                    {formatAudioTrackOption(t)}
                  </option>
                ))}
              </select>
            </label>}
            <SubtitleMenu
              subtitlesAllowed={subtitlesAllowed}
              value={effectiveSubSelection}
              captions={captions}
              embeddedSubs={embeddedSubs}
              localSub={localSub}
              onSelect={val => {
                setSubError('')
                captions.forEach((t, i) => { t.mode = val === `native:${i}` ? 'showing' : 'disabled' })
                if (captions.length) setCaptions([...captions])
                setSubSelection(val)
              }}
              onLocalSubLoaded={sub => {
                setSubError('')
                setLocalSub(sub)
                captions.forEach(t => { t.mode = 'disabled' })
                setSubSelection('local')
              }}
              onError={setSubError}
              onActivity={activity}
            />
          </>}
          {session.host && management && <MovieActions {...management} failed={!!error} />}
        </div>}
      </div>
      {overlays}
    </div>
  </section>
}
