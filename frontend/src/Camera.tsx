import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'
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
import { bufferPendingIce } from './voiceUtils'
import './camera.css'

type PeerEntry = {
  pc: RTCPeerConnection
  stream?: MediaStream
  status: CameraPeerLinkStatus
  seenActive?: boolean
  negotiation?: number
}

// Local LAN WebRTC only (zero external STUN/TURN servers, zero recordings).
const RTC_CONFIG: RTCConfiguration = { iceServers: [] }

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
  const camSupported = typeof window !== 'undefined' && Boolean(navigator.mediaDevices?.getUserMedia)

  const [camOn, setCamOn] = useState(false)
  const [camBusy, setCamBusy] = useState(false)
  const [error, setError] = useState('')
  const [devices, setDevices] = useState<MediaDeviceInfo[]>([])
  const [selectedDeviceId, setSelectedDeviceId] = useState('')
  const [localStream, setLocalStream] = useState<MediaStream | null>(null)
  const [remoteStreams, setRemoteStreams] = useState<Record<string, MediaStream>>({})
  const [peerStatuses, setPeerStatuses] = useState<Record<string, CameraPeerLinkStatus>>({})

  const localStreamRef = useRef<MediaStream | null>(null)
  const sendPeersRef = useRef<Map<string, PeerEntry>>(new Map())
  const recvPeersRef = useRef<Map<string, PeerEntry>>(new Map())
  const pendingIceRef = useRef<Map<string, RTCIceCandidateInit[]>>(new Map())
  const nextNegotiation = useRef(0)
  const captureVersion = useRef(0)
  const activation = useRef('')
  const wasConnectedRef = useRef(connected)
  const camOnRef = useRef(false)
  camOnRef.current = camOn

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

  const closeRecvPeer = useCallback((peerId: string) => {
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
  }, [detachRemoteVideo])

  const stopLocalCamera = useCallback((notifyServer: boolean, reason = '') => {
    captureVersion.current++
    activation.current = ''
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

  const closeAllRecv = useCallback(() => {
    for (const peerId of Array.from(recvPeersRef.current.keys())) {
      closeRecvPeer(peerId)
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
      closeAllRecv()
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
      closeAllRecv()
    }
  }, [canReceive, closeAllRecv])

  useEffect(() => {
    if (!cameraAck || cameraAck.id !== activation.current || cameraAck.accepted) return
    stopLocalCamera(false, cameraAck.error || 'Camera request rejected.')
  }, [cameraAck, stopLocalCamera])

  // Maintain directed send peer connections to online admitted members while camera is ON.
  useEffect(() => {
    if (!connected || !camOn || !canSend || !localStreamRef.current) {
      for (const peerId of Array.from(sendPeersRef.current.keys())) closeSendPeer(peerId, false)
      return
    }
    const eligible = new Set(members.filter(m => m.id !== selfId && m.online).map(m => m.id))
    for (const peerId of Array.from(sendPeersRef.current.keys())) {
      if (!eligible.has(peerId)) closeSendPeer(peerId, false)
    }
    for (const peerId of eligible) {
      if (!sendPeersRef.current.has(peerId)) void createSendPeer(peerId)
    }
  }, [connected, camOn, canSend, members, selfId, closeSendPeer, createSendPeer])

  useLayoutEffect(() => {
    if (!connected || !canReceive) return
    const activeSet = new Set(activeBroadcasters)
    for (const [peerId, entry] of Array.from(recvPeersRef.current.entries())) {
      if (activeSet.has(peerId)) entry.seenActive = true
      else if (entry.seenActive) closeRecvPeer(peerId)
    }
  }, [connected, canReceive, activeBroadcasters, closeRecvPeer])

  const watching = connected && canReceive
  useEffect(() => {
    if (!watching || !activeBroadcasters.length) return
    const timer = window.setTimeout(() => {
      for (const id of activeBroadcasters) {
        if (id !== selfId && !recvPeersRef.current.has(id)) sendCameraSignal(id, 'ready', 'recv')
      }
    }, 6000)
    return () => window.clearTimeout(timer)
  }, [watching, selfId, sendCameraSignal]) // eslint-disable-line react-hooks/exhaustive-deps

  useLayoutEffect(() => {
    cameraSignal.current = handleSignal
    return () => { cameraSignal.current = null }
  })

  function handleSignal({ from, kind, role, data }: CameraSignal, latest: View) {
    if (kind === 'ready') {
      if (latest.self && latest.camera?.canSend && latest.camera.active?.includes(latest.self) && localStreamRef.current) {
        closeSendPeer(from, false)
        void createSendPeer(from)
      }
      return
    }
    if (kind === 'hangup') {
      if (role === 'send') closeRecvPeer(from)
      else if (role === 'recv') closeSendPeer(from, false)
      else { closeRecvPeer(from); closeSendPeer(from, false) }
      return
    }
    if (kind === 'offer') {
      if (!latest.camera?.canReceive || !isValidCameraSdpInit(data) || data.type !== 'offer') return
      if (recvPeersRef.current.has(from)) closeRecvPeer(from)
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
          closeRecvPeer(from)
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
      if (targetRole === 'recv' ? !latest.camera?.canReceive : !localStreamRef.current) return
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
    closeAllRecv()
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

  return {
    camSupported,
    camOn,
    camBusy,
    canSend,
    canReceive,
    globalEnabled: cameraState?.enabled !== false,
    activeBroadcasters,
    error,
    devices,
    selectedDeviceId,
    localStream,
    remoteStreams,
    peerStatuses,
    toggleCamera,
    switchDevice,
    members,
    selfId,
    cameraState,
  }
}

function CameraVideoTile({ stream, label, status, local }: {
  stream: MediaStream
  label: string
  status?: string
  local?: boolean
}) {
  const ref = useRef<HTMLVideoElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    if (el.srcObject !== stream) el.srcObject = stream
    void el.play().catch(() => {})
    return () => { if (el.srcObject === stream) el.srcObject = null }
  }, [stream])
  return <div className={'camera-tile' + (local ? ' local' : '')} data-testid={local ? 'camera-tile-local' : 'camera-tile-remote'}>
    <video ref={ref} autoPlay muted playsInline />
    <div className="camera-tile-label">
      <span><bdi>{label}</bdi></span>
      {status && <span className="camera-tile-status">{status}</span>}
    </div>
  </div>
}

export function CameraStrip({ state }: { state: ReturnType<typeof useCamera> }) {
  const memberById = new Map(state.members.map(m => [m.id, m]))
  const remoteEntries = state.canReceive ? Object.entries(state.remoteStreams) : []
  const hasAny = Boolean(state.localStream) || remoteEntries.length > 0
  return <section className="camera-strip" aria-label="Participant camera area" data-testid="camera-strip">
    <span className="camera-strip-label">Cameras</span>
    {hasAny ? <div className="camera-tiles">
      {state.localStream && <CameraVideoTile stream={state.localStream} label="You" status="live" local />}
      {remoteEntries.map(([peerId, stream]) => (
        <CameraVideoTile
          key={peerId}
          stream={stream}
          label={memberById.get(peerId)?.name || 'Participant'}
          status={state.peerStatuses[peerId] || 'connecting'}
        />
      ))}
    </div> : <small>{state.canReceive ? 'All cameras are off. Start your camera explicitly to share video.' : 'Camera viewing is restricted by the host.'}</small>}
  </section>
}

export function CameraDockButton({ state, connected }: { state: ReturnType<typeof useCamera>; connected: boolean }) {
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
  state: ReturnType<typeof useCamera>
  isHost: boolean
  disabled: boolean
  onSendPlayback: (command: PlaybackCommand) => boolean
}) {
  const others = state.members.filter(m => m.id !== state.selfId)
  return <div className="camera-settings" data-testid="camera-settings">
    <h4>Camera (C1 foundation)</h4>
    {!state.camSupported && <p className="voice-note">Camera capture requires HTTPS on LAN browsers (planned for Stage 3B.2). Movie watching and text chat continue normally.</p>}
    {!state.canReceive && <p className="voice-note" role="status">Camera viewing is restricted by the host.</p>}
    {!state.canSend && <p className="voice-note" role="status">{state.globalEnabled ? 'Camera sharing is disabled for you.' : 'Cameras are disabled by the host.'}</p>}
    {state.error && <p className="error" role="alert">{state.error}</p>}
    <div className="actions">
      <button type="button" disabled={disabled || state.camBusy || !state.camSupported || !state.canSend} className={state.camOn ? undefined : 'primary'} onClick={state.toggleCamera}>
        {state.camOn ? 'Stop camera' : 'Start camera'}
      </button>
    </div>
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
    {isHost && others.length > 0 && <ul className="voice-peers">{others.map((member: Member) => (
      <li className="voice-peer" key={member.id}>
        <div className="voice-peer-top">
          <span className="voice-peer-name"><bdi>{member.name}</bdi></span>
          <span className="voice-peer-status">{state.activeBroadcasters.includes(member.id) ? 'sharing' : 'off'}</span>
        </div>
        {!member.host && <div className="chat-member-controls">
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
    ))}</ul>}
    <p className="voice-note">Camera streams are direct LAN WebRTC video-only (audio: false, no duplicate voice audio, no recordings). Hide All / Selected / All and drag-resize tiles arrive in Stage 3C.2.</p>
  </div>
}
