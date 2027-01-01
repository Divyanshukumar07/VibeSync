import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent as ReactPointerEvent, type RefObject } from 'react'
import type { CameraAck, CameraHandler, Member, PlaybackCommand, View } from './client'
import {
  cameraErrorMessage,
  cameraIceQueueKey,
  isValidCameraIceInit,
  isValidCameraSdpInit,
  MAX_CAMERA_PENDING_ICE,
  type CameraPeerLinkStatus,
  type CameraRole,
  type CameraSignal,
} from './cameraUtils'
import {
  bringCameraTileForward,
  clampCameraTileRect,
  createDefaultCameraPreferences,
  dockCameraTile,
  ensureCameraTileLayout,
  floatCameraTile,
  isCameraTileVisible,
  MAX_VISIBLE_CAMERA_TILES,
  moveCameraTile,
  moveCameraTileBy,
  resetCameraTileLayout,
  resizeCameraTile,
  resizeCameraTileBy,
  resolveVisibleCameraIds,
  setCameraParticipantVisible,
  setCameraViewMode,
  toggleCameraPinned,
  toggleCameraSelected,
  type CameraPreferences,
  type CameraViewMode,
} from './mediaSlots'
import { bufferPendingIce } from './voiceUtils'
import './camera.css'

type PeerEntry = {
  pc: RTCPeerConnection
  stream?: MediaStream
  status: CameraPeerLinkStatus
  seenActive?: boolean
  negotiation?: number
}

type ContainerBounds = {
  width: number
  height: number
  bottomReserve: number
}

// Local LAN WebRTC only (zero external STUN/TURN servers, zero recordings).
const RTC_CONFIG: RTCConfiguration = { iceServers: [] }
const DEFAULT_BOUNDS: ContainerBounds = { width: 960, height: 540, bottomReserve: 0 }

function isFullscreenActive(): boolean {
  if (typeof document === 'undefined') return false
  return Boolean(document.fullscreenElement || document.documentElement.classList.contains('native-fullscreen'))
}

function measureBounds(container: HTMLElement | null, fullscreen: boolean): ContainerBounds {
  if (!container) return DEFAULT_BOUNDS
  const rect = container.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0) return DEFAULT_BOUNDS
  const controls = container.querySelector<HTMLElement>('.movie-controls')
  const noMovieDock = container.querySelector<HTMLElement>('.no-movie-dock')
  const strip = container.querySelector<HTMLElement>('.camera-strip')
  let bottomReserve = 0
  if (fullscreen) {
    if (controls) {
      bottomReserve = Math.ceil(Math.max(controls.getBoundingClientRect().height, 88) + 12)
    } else if (noMovieDock) {
      bottomReserve = Math.ceil(noMovieDock.getBoundingClientRect().height + 12)
    }
  } else {
    const anchor = controls ?? noMovieDock ?? strip
    if (anchor) {
      const anchorTop = anchor.getBoundingClientRect().top
      bottomReserve = Math.max(0, Math.ceil(rect.bottom - anchorTop + 8))
    }
  }
  return {
    width: Math.round(rect.width),
    height: Math.round(rect.height),
    bottomReserve: Math.min(Math.max(0, Math.round(rect.height) - 96), bottomReserve),
  }
}

export function useCamera(options: {
  view?: View
  connected: boolean
  sendCameraState: (active: boolean, requestId?: string) => boolean
  sendCameraSignal: (to: string, kind: CameraSignal['kind'], role: CameraRole, data?: unknown) => boolean
  cameraSignal: RefObject<CameraHandler | null>
  cameraAck?: CameraAck
}) {
  const { view, sendCameraState, sendCameraSignal, cameraSignal, cameraAck } = options
  const connected = options.connected && view?.status === 'admitted'
  const cameraState = view?.camera
  const selfId = view?.self
  const members = view?.members ?? []
  const canSend = cameraState?.canSend !== false
  const canReceive = cameraState?.canReceive !== false
  const activeBroadcasters = cameraState?.active ?? []
  const camSupported = typeof window !== 'undefined' && window.isSecureContext !== false && Boolean(navigator.mediaDevices?.getUserMedia)

  const [camOn, setCamOn] = useState(false)
  const [camBusy, setCamBusy] = useState(false)
  const [error, setError] = useState('')
  const [devices, setDevices] = useState<MediaDeviceInfo[]>([])
  const [selectedDeviceId, setSelectedDeviceId] = useState('')
  const [localStream, setLocalStream] = useState<MediaStream | null>(null)
  const [remoteStreams, setRemoteStreams] = useState<Record<string, MediaStream>>({})
  const [peerStatuses, setPeerStatuses] = useState<Record<string, CameraPeerLinkStatus>>({})
  // Viewer-local, room-scoped preferences (cleared automatically when Room unmounts).
  const [prefs, setPrefs] = useState<CameraPreferences>(() => createDefaultCameraPreferences())
  const [isFullscreen, setIsFullscreen] = useState<boolean>(() => isFullscreenActive())
  const [bounds, setBounds] = useState<ContainerBounds>(DEFAULT_BOUNDS)

  const localStreamRef = useRef<MediaStream | null>(null)
  const sendPeersRef = useRef<Map<string, PeerEntry>>(new Map())
  const recvPeersRef = useRef<Map<string, PeerEntry>>(new Map())
  const pendingIceRef = useRef<Map<string, RTCIceCandidateInit[]>>(new Map())
  const declinedPeersRef = useRef<Set<string>>(new Set())
  const requestedRef = useRef<Set<string>>(new Set())
  const containerRef = useRef<HTMLDivElement | null>(null)
  const nextNegotiation = useRef(0)
  const captureVersion = useRef(0)
  const activation = useRef('')
  const wasConnectedRef = useRef(connected)
  const camOnRef = useRef(false)
  camOnRef.current = camOn
  const prefsRef = useRef(prefs)
  prefsRef.current = prefs
  const boundsRef = useRef(bounds)
  boundsRef.current = bounds
  const activeBroadcastersRef = useRef(activeBroadcasters)
  activeBroadcastersRef.current = activeBroadcasters
  const selfIdRef = useRef(selfId)
  selfIdRef.current = selfId
  const canReceiveRef = useRef(canReceive)
  canReceiveRef.current = canReceive
  const connectedRef = useRef(connected)
  connectedRef.current = connected

  const visibleIds = useMemo(
    () => resolveVisibleCameraIds(prefs, activeBroadcasters, canReceive, selfId, MAX_VISIBLE_CAMERA_TILES),
    [prefs, activeBroadcasters, canReceive, selfId],
  )
  const visibleIdsKey = visibleIds.join('|')

  const refreshBounds = useCallback(() => {
    const fs = isFullscreenActive()
    setIsFullscreen(prev => (prev === fs ? prev : fs))
    const next = measureBounds(containerRef.current, fs)
    setBounds(prev => (
      prev.width === next.width && prev.height === next.height && prev.bottomReserve === next.bottomReserve
        ? prev
        : next
    ))
  }, [])

  const bindContainer = useCallback((el: HTMLDivElement | null) => {
    containerRef.current = el
    if (el) {
      const fs = isFullscreenActive()
      setIsFullscreen(fs)
      setBounds(measureBounds(el, fs))
    }
  }, [])

  useEffect(() => {
    const onResize = () => refreshBounds()
    const onFsChange = () => {
      refreshBounds()
      window.setTimeout(refreshBounds, 80)
    }
    document.addEventListener('fullscreenchange', onFsChange)
    window.addEventListener('resize', onResize)
    const mo = new MutationObserver(onFsChange)
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
    let ro: ResizeObserver | undefined
    const target = containerRef.current
    if (target && typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(onResize)
      ro.observe(target)
      const controls = target.querySelector('.movie-controls')
      if (controls) ro.observe(controls)
    }
    refreshBounds()
    return () => {
      document.removeEventListener('fullscreenchange', onFsChange)
      window.removeEventListener('resize', onResize)
      mo.disconnect()
      ro?.disconnect()
    }
  }, [refreshBounds, view?.movie?.id, isFullscreen])

  const updatePeerStatus = useCallback((id: string, status: CameraPeerLinkStatus) => {
    setPeerStatuses(prev => (prev[id] === status ? prev : { ...prev, [id]: status }))
  }, [])

  const detachRemoteVideo = useCallback((peerId: string) => {
    setRemoteStreams(prev => {
      if (!(peerId in prev)) return prev
      const next = { ...prev }
      delete next[peerId]
      return next
    })
  }, [])

  const closeSendPeer = useCallback((peerId: string, notifyHangup = false) => {
    const entry = sendPeersRef.current.get(peerId)
    if (entry) {
      entry.pc.onicecandidate = null
      entry.pc.onconnectionstatechange = null
      entry.pc.close()
      sendPeersRef.current.delete(peerId)
    }
    pendingIceRef.current.delete(cameraIceQueueKey(peerId, 'send'))
    if (notifyHangup) sendCameraSignal(peerId, 'hangup', 'send')
  }, [sendCameraSignal])

  const closeRecvPeer = useCallback((peerId: string, notifyHangup = false) => {
    const entry = recvPeersRef.current.get(peerId)
    if (entry) {
      entry.pc.onicecandidate = null
      entry.pc.onconnectionstatechange = null
      entry.pc.ontrack = null
      entry.pc.close()
      recvPeersRef.current.delete(peerId)
    }
    pendingIceRef.current.delete(cameraIceQueueKey(peerId, 'recv'))
    detachRemoteVideo(peerId)
    setPeerStatuses(prev => {
      if (!(peerId in prev)) return prev
      const next = { ...prev }
      delete next[peerId]
      return next
    })
    if (notifyHangup) sendCameraSignal(peerId, 'hangup', 'recv')
  }, [detachRemoteVideo, sendCameraSignal])

  const stopLocalCamera = useCallback((notifyServer: boolean, reason = '') => {
    captureVersion.current++
    activation.current = ''
    declinedPeersRef.current.clear()
    for (const peerId of Array.from(sendPeersRef.current.keys())) {
      closeSendPeer(peerId, notifyServer)
    }
    const stream = localStreamRef.current
    if (stream) {
      for (const track of stream.getTracks()) track.stop()
      localStreamRef.current = null
    }
    setLocalStream(null)
    setCamOn(false)
    if (notifyServer) sendCameraState(false)
    if (reason) setError(reason)
  }, [closeSendPeer, sendCameraState])

  const closeAllRecv = useCallback((notifyHangup = false) => {
    requestedRef.current.clear()
    for (const peerId of Array.from(recvPeersRef.current.keys())) {
      closeRecvPeer(peerId, notifyHangup)
    }
    for (const key of Array.from(pendingIceRef.current.keys())) {
      if (key.startsWith('cam:recv:')) pendingIceRef.current.delete(key)
    }
  }, [closeRecvPeer])

  const flushPendingIce = useCallback(async (pc: RTCPeerConnection, peerId: string, role: CameraRole) => {
    const key = cameraIceQueueKey(peerId, role)
    const pending = pendingIceRef.current.get(key)
    if (!pending || pending.length === 0) return
    pendingIceRef.current.delete(key)
    for (const candidate of pending) {
      try { await pc.addIceCandidate(candidate) } catch { /* Ignore stale candidate. */ }
    }
  }, [])

  const createSendPeer = useCallback(async (peerId: string) => {
    const stream = localStreamRef.current
    if (!stream || sendPeersRef.current.has(peerId)) return
    const pc = new RTCPeerConnection(RTC_CONFIG)
    const entry: PeerEntry = { pc, status: 'connecting', negotiation: ++nextNegotiation.current }
    sendPeersRef.current.set(peerId, entry)
    for (const track of stream.getVideoTracks()) {
      pc.addTrack(track, stream)
    }
    pc.onicecandidate = event => {
      if (event.candidate) sendCameraSignal(peerId, 'ice', 'send', event.candidate.toJSON())
    }
    pc.onconnectionstatechange = () => {
      if (sendPeersRef.current.get(peerId) !== entry) return
      if (pc.connectionState === 'failed' || pc.connectionState === 'closed') {
        entry.status = pc.connectionState
      }
    }
    try {
      const offer = await pc.createOffer({ offerToReceiveAudio: false, offerToReceiveVideo: false })
      if (sendPeersRef.current.get(peerId) !== entry) return
      await pc.setLocalDescription(offer)
      if (sendPeersRef.current.get(peerId) === entry) {
        sendCameraSignal(peerId, 'offer', 'send', { ...offer, negotiation: entry.negotiation })
      }
    } catch {
      if (sendPeersRef.current.get(peerId) === entry) closeSendPeer(peerId, false)
    }
  }, [closeSendPeer, sendCameraSignal])

  const requestPeersIfNeeded = useCallback((nextPrefs: CameraPreferences) => {
    if (!connectedRef.current || !canReceiveRef.current) return
    const wanted = resolveVisibleCameraIds(nextPrefs, activeBroadcastersRef.current, true, selfIdRef.current, MAX_VISIBLE_CAMERA_TILES)
    for (const peerId of wanted) {
      if (!recvPeersRef.current.has(peerId)) {
        requestedRef.current.add(peerId)
        sendCameraSignal(peerId, 'ready', 'recv')
      }
    }
  }, [sendCameraSignal])

  const refreshDevices = useCallback(async () => {
    if (!camSupported || !navigator.mediaDevices.enumerateDevices) return
    try {
      const list = await navigator.mediaDevices.enumerateDevices()
      setDevices(list.filter(d => d.kind === 'videoinput'))
    } catch { /* Listing may be blocked until permission is granted. */ }
  }, [camSupported])

  useEffect(() => {
    void refreshDevices()
    if (!camSupported || !navigator.mediaDevices.addEventListener) return
    navigator.mediaDevices.addEventListener('devicechange', refreshDevices)
    return () => navigator.mediaDevices.removeEventListener('devicechange', refreshDevices)
  }, [camSupported, refreshDevices])

  // Never automatically reactivate camera after a disconnect/reconnect.
  useLayoutEffect(() => {
    if (wasConnectedRef.current && !connected) {
      if (camOnRef.current || localStreamRef.current || camBusy) {
        stopLocalCamera(false, 'Connection lost — camera turned off. Click Camera to share again.')
      }
      closeAllRecv(false)
    }
    wasConnectedRef.current = connected
  }, [connected, stopLocalCamera, closeAllRecv, camBusy])

  // Immediately stop outgoing video when host revokes cameraSend permission.
  useLayoutEffect(() => {
    if (!canSend && (camOnRef.current || localStreamRef.current || camBusy)) {
      stopLocalCamera(true, 'Camera disabled by the host.')
    }
  }, [canSend, stopLocalCamera, camBusy])

  // Immediately tear down inbound video when host restricts cameraReceive permission.
  useLayoutEffect(() => {
    if (!canReceive) {
      closeAllRecv(true)
    }
  }, [canReceive, closeAllRecv])

  useEffect(() => {
    if (!cameraAck || cameraAck.id !== activation.current || cameraAck.accepted) return
    stopLocalCamera(false, cameraAck.error || 'Camera request rejected.')
  }, [cameraAck, stopLocalCamera])

  // Maintain directed send peer connections to online admitted members who haven't unsubscribed.
  useEffect(() => {
    if (!connected || !camOn || !canSend || !localStreamRef.current) {
      declinedPeersRef.current.clear()
      for (const peerId of Array.from(sendPeersRef.current.keys())) closeSendPeer(peerId, false)
      return
    }
    const eligible = new Set(members.filter(m => m.id !== selfId && m.online).map(m => m.id))
    for (const peerId of Array.from(declinedPeersRef.current)) {
      if (!eligible.has(peerId)) declinedPeersRef.current.delete(peerId)
    }
    for (const peerId of Array.from(sendPeersRef.current.keys())) {
      if (!eligible.has(peerId)) closeSendPeer(peerId, false)
    }
    for (const peerId of eligible) {
      if (!sendPeersRef.current.has(peerId) && !declinedPeersRef.current.has(peerId)) {
        void createSendPeer(peerId)
      }
    }
  }, [connected, camOn, canSend, members, selfId, closeSendPeer, createSendPeer])

  // Enforce local viewing mode, selection, per-person hides, host revocation, and safe capacity cap.
  useLayoutEffect(() => {
    if (!connected || !canReceive) return
    const activeSet = new Set(activeBroadcasters)
    const visibleSet = new Set(visibleIds)
    for (const [peerId, entry] of Array.from(recvPeersRef.current.entries())) {
      if (activeSet.has(peerId)) entry.seenActive = true
      const hiddenLocally = !isCameraTileVisible(prefs, peerId)
      const droppedByHostOrCap = entry.seenActive && !visibleSet.has(peerId)
      if (hiddenLocally || droppedByHostOrCap) {
        requestedRef.current.delete(peerId)
        closeRecvPeer(peerId, true)
      }
    }
    for (const peerId of Array.from(pendingIceRef.current.keys())) {
      if (!peerId.startsWith('cam:recv:')) continue
      const rawId = peerId.slice('cam:recv:'.length)
      if (!isCameraTileVisible(prefs, rawId)) pendingIceRef.current.delete(peerId)
    }
    for (const peerId of Array.from(requestedRef.current)) {
      if (!visibleSet.has(peerId)) requestedRef.current.delete(peerId)
    }
  }, [connected, canReceive, activeBroadcasters, visibleIds, prefs, closeRecvPeer])

  // Safety fallback for missed initial offers or reconnections on currently visible streams.
  const watching = connected && canReceive
  useEffect(() => {
    if (!watching || !visibleIds.length) return
    const ids = visibleIdsKey.split('|').filter(Boolean)
    const timer = window.setTimeout(() => {
      for (const id of ids) {
        if (!recvPeersRef.current.has(id)) {
          requestedRef.current.add(id)
          sendCameraSignal(id, 'ready', 'recv')
        }
      }
    }, 1500)
    return () => window.clearTimeout(timer)
  }, [watching, visibleIdsKey, sendCameraSignal]) // eslint-disable-line react-hooks/exhaustive-deps

  useLayoutEffect(() => {
    cameraSignal.current = handleSignal
    return () => { cameraSignal.current = null }
  })

  function handleSignal({ from, kind, role, data }: CameraSignal, latest: View) {
    if (kind === 'ready') {
      if (latest.self && latest.camera?.canSend && latest.camera.active?.includes(latest.self) && localStreamRef.current) {
        declinedPeersRef.current.delete(from)
        closeSendPeer(from, false)
        void createSendPeer(from)
      }
      return
    }
    if (kind === 'hangup') {
      if (role === 'send') {
        requestedRef.current.delete(from)
        closeRecvPeer(from, false)
      } else if (role === 'recv') {
        declinedPeersRef.current.add(from)
        closeSendPeer(from, false)
      } else {
        requestedRef.current.delete(from)
        closeRecvPeer(from, false)
        closeSendPeer(from, false)
      }
      return
    }
    if (kind === 'offer') {
      if (!latest.camera?.canReceive || !isValidCameraSdpInit(data) || data.type !== 'offer') return
      const allowedByPrefs = isCameraTileVisible(prefsRef.current, from)
      const overCap = !recvPeersRef.current.has(from) && recvPeersRef.current.size >= MAX_VISIBLE_CAMERA_TILES
      if (!allowedByPrefs || overCap) {
        sendCameraSignal(from, 'hangup', 'recv')
        return
      }
      if (recvPeersRef.current.has(from)) closeRecvPeer(from, false)
      const pc = new RTCPeerConnection(RTC_CONFIG)
      const entry: PeerEntry = { pc, status: 'connecting', seenActive: latest.camera.active?.includes(from) }
      recvPeersRef.current.set(from, entry)
      updatePeerStatus(from, 'connecting')
      pc.onicecandidate = event => {
        if (event.candidate) sendCameraSignal(from, 'ice', 'recv', event.candidate.toJSON())
      }
      pc.onconnectionstatechange = () => {
        if (recvPeersRef.current.get(from) !== entry) return
        const st = pc.connectionState === 'new' ? 'connecting' : pc.connectionState
        entry.status = st
        updatePeerStatus(from, st)
        if (st === 'failed' || st === 'closed') detachRemoteVideo(from)
      }
      pc.ontrack = event => {
        if (recvPeersRef.current.get(from) !== entry || event.track.kind !== 'video') return
        if (!isCameraTileVisible(prefsRef.current, from) || !canReceiveRef.current) {
          closeRecvPeer(from, true)
          return
        }
        const stream = new MediaStream([event.track])
        entry.stream = stream
        event.track.onended = () => {
          if (recvPeersRef.current.get(from) !== entry) return
          updatePeerStatus(from, 'failed')
          detachRemoteVideo(from)
        }
        setRemoteStreams(prev => ({ ...prev, [from]: stream }))
      }
      void (async () => {
        try {
          await pc.setRemoteDescription(data)
          if (recvPeersRef.current.get(from) !== entry) return
          await flushPendingIce(pc, from, 'recv')
          const answer = await pc.createAnswer()
          if (recvPeersRef.current.get(from) !== entry) return
          await pc.setLocalDescription(answer)
          if (recvPeersRef.current.get(from) === entry) {
            sendCameraSignal(from, 'answer', 'recv', { ...answer, negotiation: data.negotiation })
          }
        } catch {
          if (recvPeersRef.current.get(from) !== entry) return
          closeRecvPeer(from, false)
          updatePeerStatus(from, 'failed')
        }
      })()
      return
    }
    if (kind === 'answer') {
      if (!isValidCameraSdpInit(data) || data.type !== 'answer') return
      const entry = sendPeersRef.current.get(from)
      if (!entry || entry.pc.signalingState !== 'have-local-offer') return
      if (data.negotiation !== undefined && data.negotiation !== entry.negotiation) return
      void (async () => {
        try {
          await entry.pc.setRemoteDescription(data)
          await flushPendingIce(entry.pc, from, 'send')
        } catch {
          if (sendPeersRef.current.get(from) === entry) closeSendPeer(from, false)
        }
      })()
      return
    }
    if (kind === 'ice') {
      if (!isValidCameraIceInit(data)) return
      const targetRole: CameraRole = role === 'send' ? 'recv' : 'send'
      if (targetRole === 'recv') {
        if (!latest.camera?.canReceive || !isCameraTileVisible(prefsRef.current, from)) return
      } else if (!localStreamRef.current) {
        return
      }
      const entry = targetRole === 'recv' ? recvPeersRef.current.get(from) : sendPeersRef.current.get(from)
      if (entry && entry.pc.remoteDescription) {
        void entry.pc.addIceCandidate(data).catch(() => {})
      } else {
        bufferPendingIce(pendingIceRef.current, cameraIceQueueKey(from, targetRole), data, MAX_CAMERA_PENDING_ICE)
      }
    }
  }

  // Cleanup everything on room unmount so camera hardware light turns off immediately.
  useEffect(() => () => {
    stopLocalCamera(true)
    closeAllRecv(true)
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const startCamera = useCallback(async (deviceId?: string) => {
    if (!camSupported) {
      setError(cameraErrorMessage(null, false))
      return false
    }
    if (!canSend) {
      setError('Camera is disabled for your account.')
      return false
    }
    if (!connected) {
      setError('Not connected to the room.')
      return false
    }
    const version = ++captureVersion.current
    setCamBusy(true)
    setError('')
    try {
      const targetDevice = deviceId ?? selectedDeviceId
      // Explicitly video-only (audio: false) so camera never duplicates WebRTC voice audio.
      const stream = await navigator.mediaDevices.getUserMedia({
        video: {
          deviceId: targetDevice ? { exact: targetDevice } : undefined,
          width: { ideal: 640 },
          height: { ideal: 360 },
          frameRate: { ideal: 24, max: 30 },
        },
        audio: false,
      })
      if (version !== captureVersion.current) {
        stream.getTracks().forEach(t => t.stop())
        return false
      }
      const track = stream.getVideoTracks()[0]
      if (!track || track.readyState !== 'live') {
        stream.getTracks().forEach(t => t.stop())
        throw new Error('No video track returned by camera.')
      }
      track.onended = () => {
        stopLocalCamera(true, 'Camera disconnected.')
        void refreshDevices()
      }
      declinedPeersRef.current.clear()
      localStreamRef.current = stream
      setLocalStream(stream)
      setCamOn(true)
      activation.current = crypto.randomUUID?.() ?? `${Date.now()}`
      if (!sendCameraState(true, activation.current)) {
        stopLocalCamera(false, 'Not connected to the room.')
        return false
      }
      void refreshDevices()
      return true
    } catch (err) {
      setError(cameraErrorMessage(err, true))
      return false
    } finally {
      setCamBusy(false)
    }
  }, [camSupported, canSend, connected, selectedDeviceId, sendCameraState, stopLocalCamera, refreshDevices])

  const toggleCamera = useCallback(() => {
    if (!camOn) {
      void startCamera()
      return
    }
    stopLocalCamera(true)
  }, [camOn, startCamera, stopLocalCamera])

  const switchDevice = useCallback(async (deviceId: string) => {
    setSelectedDeviceId(deviceId)
    if (!camOn || !localStreamRef.current || !camSupported) return
    const previous = localStreamRef.current
    let nextStream: MediaStream | undefined
    try {
      nextStream = await navigator.mediaDevices.getUserMedia({
        video: {
          deviceId: deviceId ? { exact: deviceId } : undefined,
          width: { ideal: 640 },
          height: { ideal: 360 },
          frameRate: { ideal: 24, max: 30 },
        },
        audio: false,
      })
      const nextTrack = nextStream.getVideoTracks()[0]
      if (!nextTrack || localStreamRef.current !== previous) return
      nextTrack.onended = () => { stopLocalCamera(true, 'Camera disconnected.'); void refreshDevices() }
      for (const entry of sendPeersRef.current.values()) {
        const sender = entry.pc.getSenders().find(s => s.track?.kind === 'video')
        if (sender) await sender.replaceTrack(nextTrack)
      }
      if (localStreamRef.current !== previous) return
      previous.getTracks().forEach(t => t.stop())
      localStreamRef.current = nextStream
      setLocalStream(nextStream)
    } catch (err) {
      setError(cameraErrorMessage(err, true))
    } finally {
      if (nextStream !== localStreamRef.current) nextStream?.getTracks().forEach(t => t.stop())
    }
  }, [camOn, camSupported, stopLocalCamera, refreshDevices])

  const setViewMode = useCallback((mode: CameraViewMode) => {
    const next = setCameraViewMode(prefsRef.current, mode)
    prefsRef.current = next
    setPrefs(next)
    requestPeersIfNeeded(next)
  }, [requestPeersIfNeeded])

  const toggleSelected = useCallback((participantId: string) => {
    const next = toggleCameraSelected(prefsRef.current, participantId)
    prefsRef.current = next
    setPrefs(next)
    requestPeersIfNeeded(next)
  }, [requestPeersIfNeeded])

  const setParticipantVisible = useCallback((participantId: string, visible: boolean) => {
    const next = setCameraParticipantVisible(prefsRef.current, participantId, visible)
    prefsRef.current = next
    setPrefs(next)
    if (visible) requestPeersIfNeeded(next)
  }, [requestPeersIfNeeded])

  const togglePin = useCallback((participantId: string) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => toggleCameraPinned(prev, participantId, idx, b.width, b.height, b.bottomReserve))
  }, [])

  const floatTile = useCallback((participantId: string) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => floatCameraTile(prev, participantId, idx, b.width, b.height, b.bottomReserve))
  }, [])

  const dockTile = useCallback((participantId: string) => {
    setPrefs(prev => dockCameraTile(prev, participantId))
  }, [])

  const bringForward = useCallback((participantId: string) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => bringCameraTileForward(prev, participantId, idx, b.width, b.height, b.bottomReserve))
  }, [])

  const moveTile = useCallback((participantId: string, x: number, y: number) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => moveCameraTile(prev, participantId, x, y, idx, b.width, b.height, b.bottomReserve))
  }, [])

  const moveTileBy = useCallback((participantId: string, dx: number, dy: number) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => moveCameraTileBy(prev, participantId, dx, dy, idx, b.width, b.height, b.bottomReserve))
  }, [])

  const resizeTile = useCallback((participantId: string, width: number, height: number) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => resizeCameraTile(prev, participantId, width, height, idx, b.width, b.height, b.bottomReserve))
  }, [])

  const resizeTileBy = useCallback((participantId: string, dw: number, dh: number) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => resizeCameraTileBy(prev, participantId, dw, dh, idx, b.width, b.height, b.bottomReserve))
  }, [])

  const resetTile = useCallback((participantId: string) => {
    const b = boundsRef.current
    const idx = Math.max(0, activeBroadcastersRef.current.indexOf(participantId))
    setPrefs(prev => resetCameraTileLayout(prev, participantId, idx, b.width, b.height, b.bottomReserve))
  }, [])

  return {
    camSupported,
    camOn,
    camBusy,
    canSend,
    canReceive,
    globalEnabled: cameraState?.enabled !== false,
    activeBroadcasters,
    visibleIds,
    error,
    devices,
    selectedDeviceId,
    localStream,
    remoteStreams,
    peerStatuses,
    prefs,
    isFullscreen,
    bounds,
    bindContainer,
    toggleCamera,
    switchDevice,
    setViewMode,
    toggleSelected,
    setParticipantVisible,
    togglePin,
    floatTile,
    dockTile,
    bringForward,
    moveTile,
    moveTileBy,
    resizeTile,
    resizeTileBy,
    resetTile,
    members,
    selfId,
    cameraState,
  }
}

type CameraHookState = ReturnType<typeof useCamera>

function CameraVideoElement({ stream }: { stream: MediaStream }) {
  const ref = useRef<HTMLVideoElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    if (el.srcObject !== stream) el.srcObject = stream
    void el.play().catch(() => {})
    return () => { if (el.srcObject === stream) el.srcObject = null }
  }, [stream])
  return <video ref={ref} autoPlay muted playsInline />
}

function CameraModeButtons({ state }: { state: CameraHookState }) {
  const options: { mode: CameraViewMode; short: string; label: string }[] = [
    { mode: 'all', short: 'All', label: 'Show All Cameras' },
    { mode: 'selected', short: 'Selected', label: 'Show Selected Cameras' },
    { mode: 'hidden', short: 'Hide all', label: 'Hide All Cameras' },
  ]
  return <div className="camera-mode-group" role="group" aria-label="Camera view mode">
    {options.map(opt => (
      <button
        key={opt.mode}
        type="button"
        className="camera-mode-btn"
        aria-label={opt.label}
        aria-pressed={state.prefs.mode === opt.mode}
        onClick={() => state.setViewMode(opt.mode)}
      >
        {opt.short}
      </button>
    ))}
  </div>
}

function CameraDockedTile({
  peerId,
  stream,
  label,
  status,
  local,
  pinned,
  onPin,
  onFloat,
  onHide,
}: {
  peerId?: string
  stream: MediaStream
  label: string
  status?: string
  local?: boolean
  pinned?: boolean
  onPin?: () => void
  onFloat?: () => void
  onHide?: () => void
}) {
  return <div
    className={'camera-tile' + (local ? ' local' : '') + (pinned ? ' pinned' : '')}
    data-testid={local ? 'camera-tile-local' : 'camera-tile-remote'}
    data-peer-id={peerId}
  >
    <CameraVideoElement stream={stream} />
    {!local && <div className="camera-tile-actions">
      <button type="button" className="camera-tile-btn" aria-label={`Pin ${label}`} aria-pressed={Boolean(pinned)} title="Pin camera" onClick={onPin}>★</button>
      <button type="button" className="camera-tile-btn" aria-label={`Float ${label}`} title="Drag and resize" onClick={onFloat}>⤢</button>
      <button type="button" className="camera-tile-btn" aria-label={`Hide ${label}`} title="Hide camera" onClick={onHide}>×</button>
    </div>}
    <div className="camera-tile-label">
      <span><bdi>{label}</bdi></span>
      {status && <span className="camera-tile-status">{status}</span>}
    </div>
  </div>
}

function CameraFloatingTile({
  peerId,
  index,
  stream,
  label,
  status,
  state,
}: {
  peerId: string
  index: number
  stream: MediaStream
  label: string
  status: string
  state: CameraHookState
}) {
  const topReserve = state.isFullscreen ? 48 : 0
  const layout = ensureCameraTileLayout(
    state.prefs,
    peerId,
    index,
    state.bounds.width,
    state.bounds.height,
    state.bounds.bottomReserve,
    topReserve,
  )
  const rect = clampCameraTileRect(layout, state.bounds.width, state.bounds.height, state.bounds.bottomReserve)
  const [dragging, setDragging] = useState(false)
  const [resizing, setResizing] = useState(false)
  const dragCleanupRef = useRef<(() => void) | null>(null)
  const resizeCleanupRef = useRef<(() => void) | null>(null)

  useEffect(() => () => {
    dragCleanupRef.current?.()
    resizeCleanupRef.current?.()
  }, [])

  const stopBubble = (event: { stopPropagation: () => void }) => {
    event.stopPropagation()
  }

  const onDragStart = (event: ReactPointerEvent<HTMLDivElement>) => {
    if ((event.target as HTMLElement).closest('button')) return
    if (event.pointerType === 'mouse' && event.button !== 0) return
    event.stopPropagation()
    event.preventDefault()
    dragCleanupRef.current?.()
    const el = event.currentTarget
    const layer = el.parentElement
    const tileBox = el.getBoundingClientRect()
    const layerBox = layer?.getBoundingClientRect()
    const origX = layerBox ? tileBox.left - layerBox.left : rect.x
    const origY = layerBox ? tileBox.top - layerBox.top : rect.y
    const pointerId = event.pointerId
    const startX = event.clientX
    const startY = event.clientY
    try { el.setPointerCapture(pointerId) } catch { /* window listeners keep drag alive */ }
    setDragging(true)
    state.bringForward(peerId)

    const onMove = (e: PointerEvent) => {
      if (e.pointerId !== pointerId) return
      e.preventDefault()
      state.moveTile(peerId, origX + (e.clientX - startX), origY + (e.clientY - startY))
    }
    const finish = (e?: Event) => {
      if (e instanceof PointerEvent && e.pointerId !== pointerId) return
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', finish)
      window.removeEventListener('pointercancel', finish)
      el.removeEventListener('lostpointercapture', finish)
      try { if (el.hasPointerCapture(pointerId)) el.releasePointerCapture(pointerId) } catch {}
      dragCleanupRef.current = null
      setDragging(false)
    }
    dragCleanupRef.current = () => finish()
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', finish)
    window.addEventListener('pointercancel', finish)
    el.addEventListener('lostpointercapture', finish)
  }

  const onResizeStart = (event: ReactPointerEvent<HTMLButtonElement>) => {
    if (event.pointerType === 'mouse' && event.button !== 0) return
    event.stopPropagation()
    event.preventDefault()
    resizeCleanupRef.current?.()
    const el = event.currentTarget
    const tileBox = el.parentElement?.getBoundingClientRect()
    const origW = tileBox ? tileBox.width : rect.width
    const origH = tileBox ? tileBox.height : rect.height
    const pointerId = event.pointerId
    const startX = event.clientX
    const startY = event.clientY
    try { el.setPointerCapture(pointerId) } catch { /* window listeners keep resize alive */ }
    setResizing(true)
    state.bringForward(peerId)

    const onMove = (e: PointerEvent) => {
      if (e.pointerId !== pointerId) return
      e.preventDefault()
      state.resizeTile(peerId, origW + (e.clientX - startX), origH + (e.clientY - startY))
    }
    const finish = (e?: Event) => {
      if (e instanceof PointerEvent && e.pointerId !== pointerId) return
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', finish)
      window.removeEventListener('pointercancel', finish)
      el.removeEventListener('lostpointercapture', finish)
      try { if (el.hasPointerCapture(pointerId)) el.releasePointerCapture(pointerId) } catch {}
      resizeCleanupRef.current = null
      setResizing(false)
    }
    resizeCleanupRef.current = () => finish()
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', finish)
    window.addEventListener('pointercancel', finish)
    el.addEventListener('lostpointercapture', finish)
  }

  const onKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const step = event.shiftKey ? 48 : 16
    if (event.key === 'ArrowLeft') { event.preventDefault(); event.stopPropagation(); state.moveTileBy(peerId, -step, 0) }
    else if (event.key === 'ArrowRight') { event.preventDefault(); event.stopPropagation(); state.moveTileBy(peerId, step, 0) }
    else if (event.key === 'ArrowUp') { event.preventDefault(); event.stopPropagation(); state.moveTileBy(peerId, 0, -step) }
    else if (event.key === 'ArrowDown') { event.preventDefault(); event.stopPropagation(); state.moveTileBy(peerId, 0, step) }
    else if (event.key === '+' || event.key === '=') { event.preventDefault(); event.stopPropagation(); state.resizeTileBy(peerId, 24, 14) }
    else if (event.key === '-' || event.key === '_') { event.preventDefault(); event.stopPropagation(); state.resizeTileBy(peerId, -24, -14) }
  }

  return <div
    className={'camera-tile camera-tile-floating' + (layout.pinned ? ' pinned' : '') + (dragging ? ' dragging' : '') + (resizing ? ' resizing' : '')}
    data-testid="camera-tile-remote"
    data-floating="true"
    data-peer-id={peerId}
    data-pinned={String(layout.pinned)}
    role="group"
    tabIndex={0}
    aria-label={`${label} camera tile${layout.pinned ? ' (pinned)' : ''}. Drag to move, arrow keys move, plus and minus resize.`}
    style={{
      left: `${rect.x}px`,
      top: `${rect.y}px`,
      width: `${rect.width}px`,
      height: `${rect.height}px`,
      zIndex: layout.zIndex,
    }}
    onKeyDown={onKeyDown}
    onPointerDown={onDragStart}
    onPointerUp={stopBubble}
    onClick={stopBubble}
    onDoubleClick={stopBubble}
  >
    <CameraVideoElement stream={stream} />
    <div
      className="camera-tile-drag-bar"
      data-testid={`camera-drag-${peerId}`}
      title="Drag to move camera tile"
    >
      <span className="camera-tile-grip-label">
        <span className="camera-drag-dots" aria-hidden="true">⋮⋮</span>
        <bdi>{layout.pinned ? `★ ${label}` : label}</bdi>
      </span>
      <div className="camera-tile-actions">
        <button type="button" className="camera-tile-btn" aria-label={layout.pinned ? `Unpin ${label}` : `Pin ${label}`} aria-pressed={layout.pinned} title={layout.pinned ? 'Unpin camera' : 'Pin camera'} onClick={() => state.togglePin(peerId)}>★</button>
        <button type="button" className="camera-tile-btn" aria-label={`Bring ${label} forward`} title="Bring forward" onClick={() => state.bringForward(peerId)}>▲</button>
        {!state.isFullscreen && !layout.pinned && (
          <button type="button" className="camera-tile-btn" aria-label={`Dock ${label}`} title="Dock back to camera bar" onClick={() => state.dockTile(peerId)}>⤓</button>
        )}
        <button type="button" className="camera-tile-btn" aria-label={`Reset ${label} tile`} title="Reset position and size" onClick={() => state.resetTile(peerId)}>↺</button>
        <button type="button" className="camera-tile-btn" aria-label={`Hide ${label}`} title="Hide camera" onClick={() => state.setParticipantVisible(peerId, false)}>×</button>
      </div>
    </div>
    <div className="camera-tile-label">
      <span><bdi>{label}</bdi></span>
      <span className="camera-tile-status">{status}</span>
    </div>
    <button
      type="button"
      className="camera-resize-handle"
      data-testid={`camera-resize-${peerId}`}
      aria-label={`Resize ${label} camera tile`}
      title="Drag to resize"
      onPointerDown={onResizeStart}
      onClick={stopBubble}
    >
      ◢
    </button>
  </div>
}

export function CameraFloatingLayer({ state }: { state: CameraHookState }) {
  const memberById = new Map(state.members.map(m => [m.id, m]))
  const floatingEntries = state.visibleIds
    .filter(id => Boolean(state.remoteStreams[id]) && (state.isFullscreen || Boolean(state.prefs.tiles[id])))
  if (!floatingEntries.length) return null
  return <div className="camera-floating-layer" data-testid="camera-floating-layer" aria-label="Floating participant cameras">
    {floatingEntries.map((peerId, index) => (
      <CameraFloatingTile
        key={peerId}
        peerId={peerId}
        index={index}
        stream={state.remoteStreams[peerId]}
        label={memberById.get(peerId)?.name || 'Participant'}
        status={state.peerStatuses[peerId] || 'connecting'}
        state={state}
      />
    ))}
  </div>
}

export function CameraStrip({ state }: { state: CameraHookState }) {
  const memberById = new Map(state.members.map(m => [m.id, m]))
  const activeRemotes = state.activeBroadcasters.filter(id => id !== state.selfId)
  // Render each remote stream in ONE place only (docked strip OR floating layer — never duplicate decoding).
  const dockedIds = state.visibleIds.filter(id => Boolean(state.remoteStreams[id]) && !state.isFullscreen && !state.prefs.tiles[id])
  const hasAnyTile = Boolean(state.localStream) || dockedIds.length > 0
  const floatingCount = state.visibleIds.filter(id => Boolean(state.remoteStreams[id]) && (state.isFullscreen || Boolean(state.prefs.tiles[id]))).length
  const hiddenNotice = !state.canReceive
    ? 'Camera viewing is restricted by the host.'
    : state.prefs.mode === 'hidden'
      ? (activeRemotes.length ? 'All remote cameras hidden (local camera, voice, and movie unaffected).' : 'Remote cameras hidden.')
      : state.prefs.mode === 'selected' && state.visibleIds.length === 0
        ? (activeRemotes.length ? 'Select participants above to show their cameras.' : 'Show Selected mode active. New cameras stay hidden until selected.')
        : floatingCount > 0
          ? `${floatingCount} camera tile${floatingCount === 1 ? '' : 's'} floating over player.`
          : 'All cameras are off. Start your camera explicitly to share video.'
  return <section className="camera-strip" aria-label="Participant camera area" data-testid="camera-strip">
    <div className="camera-strip-head">
      <span className="camera-strip-label">Cameras</span>
      <div className="camera-strip-controls">
        {state.canReceive && <CameraModeButtons state={state} />}
      </div>
    </div>
    {state.canReceive && activeRemotes.length > 0 && <div className="camera-person-chips" aria-label="Active participant cameras">
      {activeRemotes.map(peerId => {
        const name = memberById.get(peerId)?.name || 'Participant'
        const shown = state.visibleIds.includes(peerId)
        return <button
          key={peerId}
          type="button"
          className="camera-chip"
          aria-pressed={shown}
          aria-label={shown ? `Hide ${name}` : `Show ${name}`}
          onClick={() => state.prefs.mode === 'selected' ? state.toggleSelected(peerId) : state.setParticipantVisible(peerId, !shown)}
        >
          <span>{shown ? '●' : '○'}</span>
          <bdi>{name}</bdi>
        </button>
      })}
    </div>}
    {hasAnyTile ? <div className="camera-tiles">
      {state.localStream && <CameraDockedTile stream={state.localStream} label="You" status="live" local />}
      {dockedIds.map(peerId => {
        const name = memberById.get(peerId)?.name || 'Participant'
        return <CameraDockedTile
          key={peerId}
          peerId={peerId}
          stream={state.remoteStreams[peerId]}
          label={name}
          status={state.peerStatuses[peerId] || 'connecting'}
          pinned={Boolean(state.prefs.tiles[peerId]?.pinned)}
          onPin={() => state.togglePin(peerId)}
          onFloat={() => state.floatTile(peerId)}
          onHide={() => state.setParticipantVisible(peerId, false)}
        />
      })}
    </div> : <small>{hiddenNotice}</small>}
  </section>
}

export function CameraDockButton({ state, connected }: { state: CameraHookState; connected: boolean }) {
  const label = !state.camSupported
    ? 'Camera unavailable on HTTP LAN'
    : !state.canSend
      ? 'Camera disabled by host'
      : state.camOn
        ? 'Stop camera'
        : 'Start camera'
  return <button
    type="button"
    className={'dock-icon' + (state.camOn ? ' camera-active' : '')}
    aria-label={label}
    aria-pressed={state.camOn}
    title={label}
    disabled={!connected || state.camBusy || !state.camSupported || !state.canSend}
    onClick={state.toggleCamera}
  >
    {state.camOn ? (
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" aria-hidden="true">
        <rect x="2" y="6" width="14" height="12" rx="2" />
        <path d="M16 10l6-3v10l-6-3z" />
      </svg>
    ) : (
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" aria-hidden="true">
        <path d="M1 1l22 22M10.5 6H14a2 2 0 0 1 2 2v2.5M16 10l6-3v10l-3.5-1.75M16 16a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h1.5" />
      </svg>
    )}
  </button>
}

export function CameraSettingsSection({ state, isHost, disabled, onSendPlayback }: {
  state: CameraHookState
  isHost: boolean
  disabled: boolean
  onSendPlayback: (command: PlaybackCommand) => boolean
}) {
  const others = state.members.filter(m => m.id !== state.selfId)
  return <div className="camera-settings" data-testid="camera-settings">
    <h4>Camera</h4>
    {!state.camSupported && <p className="voice-note">Camera capture requires a trusted Secure HTTPS origin on LAN browsers. Movie watching and text chat continue normally.</p>}
    {!state.canReceive && <p className="voice-note" role="status">Camera viewing is restricted by the host.</p>}
    {!state.canSend && <p className="voice-note" role="status">{state.globalEnabled ? 'Camera sharing is disabled for you.' : 'Cameras are disabled by the host.'}</p>}
    {state.error && <p className="error" role="alert">{state.error}</p>}
    <div className="actions">
      <button type="button" disabled={disabled || state.camBusy || !state.camSupported || !state.canSend} className={state.camOn ? undefined : 'primary'} onClick={state.toggleCamera}>
        {state.camOn ? 'Stop camera' : 'Start camera'}
      </button>
    </div>
    {state.canReceive && <div className="camera-settings-row">
      <span className="voice-note" style={{ margin: 0 }}>View mode</span>
      <CameraModeButtons state={state} />
    </div>}
    {state.devices.length > 0 && state.camSupported && <div className="voice-device">
      <label>Camera input
        <select aria-label="Camera input" value={state.selectedDeviceId} onChange={e => void state.switchDevice(e.target.value)}>
          <option value="">Default camera</option>
          {state.devices.map((d, idx) => <option key={d.deviceId || idx} value={d.deviceId}>{d.label || `Camera ${idx + 1}`}</option>)}
        </select>
      </label>
    </div>}
    {isHost && <label className="approval">
      <span>Everyone can share camera</span>
      <input type="checkbox" checked={state.globalEnabled} disabled={disabled}
        onChange={e => onSendPlayback({ action: 'camera-all', allowed: e.target.checked })} />
    </label>}
    {others.length > 0 && <ul className="voice-peers">{others.map((member: Member) => {
      const active = state.activeBroadcasters.includes(member.id)
      const shown = state.visibleIds.includes(member.id)
      const pinned = Boolean(state.prefs.tiles[member.id]?.pinned)
      return <li className="voice-peer" key={member.id}>
        <div className="voice-peer-top">
          <span className="voice-peer-name"><bdi>{member.name}</bdi></span>
          <span className="voice-peer-status">{active ? (shown ? 'visible' : 'hidden') : 'off'}</span>
        </div>
        {state.canReceive && <div className="camera-settings-actions">
          <button
            type="button"
            aria-pressed={shown}
            aria-label={shown ? `Hide ${member.name} camera` : `Show ${member.name} camera`}
            onClick={() => state.prefs.mode === 'selected' ? state.toggleSelected(member.id) : state.setParticipantVisible(member.id, !shown)}
          >
            {shown ? 'Hide' : 'Show'}
          </button>
          <button
            type="button"
            aria-pressed={pinned}
            aria-label={pinned ? `Unpin ${member.name} camera` : `Pin ${member.name} camera`}
            onClick={() => state.togglePin(member.id)}
          >
            {pinned ? 'Unpin' : 'Pin'}
          </button>
          {state.prefs.tiles[member.id] && <>
            <button type="button" onClick={() => state.bringForward(member.id)}>Front</button>
            <button type="button" onClick={() => state.resizeTileBy(member.id, -24, -14)}>Smaller</button>
            <button type="button" onClick={() => state.resizeTileBy(member.id, 24, 14)}>Larger</button>
            <button type="button" onClick={() => state.resetTile(member.id)}>Reset</button>
          </>}
        </div>}
        {isHost && !member.host && <div className="chat-member-controls">
          <label className="member-control">Camera send
            <select aria-label={`Camera send for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
              value={state.cameraState?.overrides?.[member.id] === undefined ? 'inherit' : state.cameraState.overrides[member.id] ? 'allow' : 'deny'}
              onChange={e => onSendPlayback({ action: 'camera-member', id: member.id, allowed: e.target.value === 'inherit' ? null : e.target.value === 'allow' })}>
              <option value="inherit">Room default</option><option value="allow">Allow</option><option value="deny">Deny</option>
            </select>
          </label>
          <label className="member-control">Camera receive
            <select aria-label={`Camera receive for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
              value={state.cameraState?.receiveBlocked?.[member.id] ? 'restrict' : 'allow'}
              onChange={e => onSendPlayback({ action: 'camera-receive', id: member.id, allowed: e.target.value === 'allow' ? null : false })}>
              <option value="allow">Allow</option><option value="restrict">Restrict</option>
            </select>
          </label>
        </div>}
      </li>
    })}</ul>}
    <p className="voice-note">Camera streams are direct LAN WebRTC video-only (audio: false, no recordings, remote video muted so voice is never duplicated). Honest clients enforce revocation and Hide All unsubscribes immediately; strict cryptographic revocation against modified peers requires a trusted media relay/SFU.</p>
  </div>
}
