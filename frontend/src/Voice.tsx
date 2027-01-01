import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import type { Member, PlaybackCommand, View, VoiceAck, VoiceHandler, VoiceSignal } from './client'
import { resolveEffectiveVoiceVolume, type ListeningMode, type VoiceMixPreferences } from './mediaSlots'
import {
  DEFAULT_MIC_GAIN,
  MAX_MIC_GAIN,
  MIC_GAIN_STEP,
  MIN_MIC_GAIN,
  bufferPendingIce,
  clampMicGain,
  formatMicGain,
  iceQueueKey,
  isAudioOutputSelectionSupported,
  isValidIceInit,
  isValidSdpInit,
  loadMicGain,
  micGainFactor,
  resolveAudioOutputFallback,
  saveMicGain,
  supportsMediaElementVolume,
  toggleSelectiveSpeaker,
  voiceErrorMessage,
  type PeerLinkStatus,
  type VoiceRole,
} from './voiceUtils'
import './voice.css'

type MicGainPipeline = {
  ctx: AudioContext
  source: MediaStreamAudioSourceNode
  gain: GainNode
  destination: MediaStreamAudioDestinationNode
  stream: MediaStream
  track: MediaStreamTrack
  rawTrack: MediaStreamTrack
}

function applyMicGainToNode(pipeline: MicGainPipeline, percent: number): void {
  const { ctx, gain } = pipeline
  const target = micGainFactor(percent)
  const param = gain.gain
  const now = ctx.currentTime
  if (ctx.state === 'running' && typeof param.linearRampToValueAtTime === 'function') {
    param.cancelScheduledValues(now)
    param.setValueAtTime(param.value, now)
    param.linearRampToValueAtTime(target, now + 0.015)
  } else {
    param.value = target
  }
}

function createMicGainPipeline(rawStream: MediaStream, percent: number): MicGainPipeline | null {
  if (typeof AudioContext === 'undefined') return null
  const rawTrack = rawStream.getAudioTracks()[0]
  if (!rawTrack) return null
  let ctx: AudioContext | null = null
  try {
    ctx = new AudioContext()
    if (
      typeof ctx.createMediaStreamSource !== 'function' ||
      typeof ctx.createGain !== 'function' ||
      typeof ctx.createMediaStreamDestination !== 'function'
    ) {
      void ctx.close().catch(() => {})
      return null
    }
    const source = ctx.createMediaStreamSource(rawStream)
    const gain = ctx.createGain()
    const destination = ctx.createMediaStreamDestination()
    gain.gain.value = micGainFactor(percent)
    source.connect(gain).connect(destination)
    const track = destination.stream.getAudioTracks()[0]
    if (!track) {
      source.disconnect()
      gain.disconnect()
      void ctx.close().catch(() => {})
      return null
    }
    return { ctx, source, gain, destination, stream: destination.stream, track, rawTrack }
  } catch {
    void ctx?.close().catch(() => {})
    return null
  }
}

function teardownMicGainPipeline(pipeline: MicGainPipeline | null): void {
  if (!pipeline) return
  try { pipeline.source.disconnect() } catch { /* Already disconnected. */ }
  try { pipeline.gain.disconnect() } catch { /* Already disconnected. */ }
  try { pipeline.track.stop() } catch { /* Already stopped. */ }
  void pipeline.ctx.close().catch(() => {})
}

const DEFAULT_MIX: VoiceMixPreferences = {
  mode: 'normal',
  volumes: {},
  muted: {},
  selectedIds: [],
  micMuted: true,
}

type PeerEntry = {
  pc: RTCPeerConnection
  stream?: MediaStream
  status: PeerLinkStatus
  seenActive?: boolean
  negotiation?: number
}

const RTC_CONFIG: RTCConfiguration = { iceServers: [] }

export function useVoice(options: {
  view?: View
  connected: boolean
  sendVoiceState: (active: boolean, requestId?: string) => boolean
  sendVoiceSignal: (to: string, kind: VoiceSignal['kind'], role: VoiceRole, data?: unknown) => boolean
  voiceSignal: RefObject<VoiceHandler | null>
  voiceAck?: VoiceAck
}) {
  const { view, sendVoiceState, sendVoiceSignal, voiceSignal, voiceAck } = options
  const connected = options.connected && view?.status === 'admitted'
  const voiceState = view?.voice
  const selfId = view?.self
  const members = view?.members ?? []
  const canSend = voiceState?.canSend !== false
  const canReceive = voiceState?.canReceive !== false
  const activeSpeakers = voiceState?.active ?? []
  const micSupported = typeof window !== 'undefined' && window.isSecureContext !== false && Boolean(navigator.mediaDevices?.getUserMedia)
  const outputSupported = typeof window !== 'undefined' && isAudioOutputSelectionSupported(
    window.isSecureContext !== false,
    typeof HTMLMediaElement !== 'undefined' && 'setSinkId' in HTMLMediaElement.prototype,
    Boolean(navigator.mediaDevices?.enumerateDevices),
  )

  const [micOn, setMicOn] = useState(false)
  const [micBusy, setMicBusy] = useState(false)
  const [micGain, setMicGainState] = useState<number>(() => loadMicGain())
  const [micGainActive, setMicGainActive] = useState(false)
  const [mix, setMix] = useState<VoiceMixPreferences>(DEFAULT_MIX)
  const [error, setError] = useState('')
  const [outputNotice, setOutputNotice] = useState('')
  const [blocked, setBlocked] = useState<Set<string>>(new Set())
  const [devices, setDevices] = useState<MediaDeviceInfo[]>([])
  const [selectedDeviceId, setSelectedDeviceId] = useState('')
  const [outputDevices, setOutputDevices] = useState<MediaDeviceInfo[]>([])
  const [selectedOutputId, setSelectedOutputId] = useState('')
  const selectedOutputIdRef = useRef('')
  selectedOutputIdRef.current = selectedOutputId
  const [remoteStreams, setRemoteStreams] = useState<Record<string, MediaStream>>({})
  const [peerStatuses, setPeerStatuses] = useState<Record<string, PeerLinkStatus>>({})
  const [speakingIds, setSpeakingIds] = useState<Record<string, boolean>>({})

  const localStreamRef = useRef<MediaStream | null>(null)
  const txPipelineRef = useRef<MicGainPipeline | null>(null)
  const micGainRef = useRef(micGain)
  const sendPeersRef = useRef<Map<string, PeerEntry>>(new Map())
  const nextNegotiation = useRef(0)
  const recvPeersRef = useRef<Map<string, PeerEntry>>(new Map())
  const pendingIceRef = useRef<Map<string, RTCIceCandidateInit[]>>(new Map())
  const captureVersion = useRef(0)
  const activation = useRef('')
  const wasConnectedRef = useRef(connected)
  const micOnRef = useRef(false)
  const mixRef = useRef(mix)
  const audioElsRef = useRef<Map<string, HTMLAudioElement>>(new Map())
  const audioCtxRef = useRef<AudioContext | null>(null)
  const gainNodesRef = useRef<Map<string, { source: MediaStreamAudioSourceNode; gain: GainNode }>>(new Map())
  const nativeVolumeRef = useRef<boolean | null>(null)
  const analysersRef = useRef<Map<string, { source: MediaStreamAudioSourceNode; analyser: AnalyserNode; data: Uint8Array<ArrayBuffer> }>>(new Map())
  const speakCtxRef = useRef<AudioContext | null>(null)

  micOnRef.current = micOn
  micGainRef.current = micGain
  mixRef.current = mix

  const updatePeerStatus = useCallback((id: string, status: PeerLinkStatus) => {
    setPeerStatuses(prev => (prev[id] === status ? prev : { ...prev, [id]: status }))
  }, [])

  const setBlockedPeer = useCallback((id: string, value: boolean) => {
    setBlocked(prev => {
      if (prev.has(id) === value) return prev
      const next = new Set(prev)
      if (value) next.add(id)
      else next.delete(id)
      return next
    })
  }, [])

  const checkOutput = useCallback((id: string) => {
    const peer = recvPeersRef.current.get(id)
    if (!peer || peer.status !== 'connected') return
    const el = audioElsRef.current.get(id)
    const track = peer.stream?.getAudioTracks()[0]
    const ready = track?.readyState === 'live' && !track.muted && track.enabled &&
      el?.srcObject === peer.stream && el && !el.paused && !el.error && el.readyState >= 2 &&
      (nativeVolumeRef.current || audioCtxRef.current?.state === 'running')
    updatePeerStatus(id, ready ? 'connected' : 'connecting')
  }, [updatePeerStatus])

  const detachRemoteAudio = useCallback((peerId: string) => {
    setBlockedPeer(peerId, false)
    const el = audioElsRef.current.get(peerId)
    if (el) el.srcObject = null
    const node = gainNodesRef.current.get(peerId)
    if (node) {
      node.source.disconnect()
      node.gain.disconnect()
      gainNodesRef.current.delete(peerId)
    }
    const analyser = analysersRef.current.get(peerId)
    if (analyser) {
      analyser.source.disconnect()
      analyser.analyser.disconnect()
      analysersRef.current.delete(peerId)
    }
    setRemoteStreams(prev => {
      if (!(peerId in prev)) return prev
      const next = { ...prev }
      delete next[peerId]
      return next
    })
    setSpeakingIds(prev => (prev[peerId] ? { ...prev, [peerId]: false } : prev))
  }, [setBlockedPeer])

  const closeSendPeer = useCallback((peerId: string, notifyHangup = false) => {
    const entry = sendPeersRef.current.get(peerId)
    if (entry) {
      entry.pc.onicecandidate = null
      entry.pc.onconnectionstatechange = null
      entry.pc.close()
      sendPeersRef.current.delete(peerId)
    }
    pendingIceRef.current.delete(iceQueueKey(peerId, 'send'))
    if (notifyHangup) sendVoiceSignal(peerId, 'hangup', 'send')
  }, [sendVoiceSignal])

  const closeRecvPeer = useCallback((peerId: string) => {
    const entry = recvPeersRef.current.get(peerId)
    if (entry) {
      entry.pc.onicecandidate = null
      entry.pc.onconnectionstatechange = null
      entry.pc.ontrack = null
      entry.pc.close()
      recvPeersRef.current.delete(peerId)
    }
    pendingIceRef.current.delete(iceQueueKey(peerId, 'recv'))
    detachRemoteAudio(peerId)
    setPeerStatuses(prev => {
      if (!(peerId in prev)) return prev
      const next = { ...prev }
      delete next[peerId]
      return next
    })
  }, [detachRemoteAudio])

  const stopLocalMic = useCallback((notifyServer: boolean, reason = '') => {
    captureVersion.current++
    activation.current = ''
    for (const peerId of Array.from(sendPeersRef.current.keys())) {
      closeSendPeer(peerId, notifyServer)
    }
    teardownMicGainPipeline(txPipelineRef.current)
    txPipelineRef.current = null
    setMicGainActive(false)
    const stream = localStreamRef.current
    if (stream) {
      for (const track of stream.getTracks()) track.stop()
      localStreamRef.current = null
    }
    const localAnalyser = analysersRef.current.get('__self__')
    if (localAnalyser) {
      localAnalyser.source.disconnect()
      localAnalyser.analyser.disconnect()
      analysersRef.current.delete('__self__')
    }
    setMicOn(false)
    setMix(prev => ({ ...prev, micMuted: true }))
    setSpeakingIds(prev => (selfId && prev[selfId] ? { ...prev, [selfId]: false } : prev))
    if (notifyServer) sendVoiceState(false)
    if (reason) setError(reason)
  }, [closeSendPeer, sendVoiceState, selfId])

  const closeAllRecv = useCallback(() => {
    for (const peerId of Array.from(recvPeersRef.current.keys())) {
      closeRecvPeer(peerId)
    }
    for (const key of pendingIceRef.current.keys()) {
      if (key.startsWith('recv:')) pendingIceRef.current.delete(key)
    }
  }, [closeRecvPeer])

  const flushPendingIce = useCallback(async (pc: RTCPeerConnection, peerId: string, role: VoiceRole) => {
    const key = iceQueueKey(peerId, role)
    const pending = pendingIceRef.current.get(key)
    if (!pending || pending.length === 0) return
    pendingIceRef.current.delete(key)
    for (const candidate of pending) {
      try { await pc.addIceCandidate(candidate) } catch { /* Ignore stale candidate. */ }
    }
  }, [])

  const createSendPeer = useCallback(async (peerId: string) => {
    const stream = txPipelineRef.current?.stream ?? localStreamRef.current
    if (!stream || sendPeersRef.current.has(peerId)) return
    const pc = new RTCPeerConnection(RTC_CONFIG)
    const entry: PeerEntry = { pc, status: 'connecting', negotiation: ++nextNegotiation.current }
    sendPeersRef.current.set(peerId, entry)
    for (const track of stream.getAudioTracks()) {
      pc.addTrack(track, stream)
    }
    pc.onicecandidate = event => {
      if (event.candidate) sendVoiceSignal(peerId, 'ice', 'send', event.candidate.toJSON())
    }
    pc.onconnectionstatechange = () => {
      if (sendPeersRef.current.get(peerId) !== entry) return
      if (pc.connectionState === 'failed' || pc.connectionState === 'closed') {
        entry.status = pc.connectionState
      }
    }
    try {
      const offer = await pc.createOffer({ offerToReceiveAudio: false })
      if (sendPeersRef.current.get(peerId) !== entry) return
      await pc.setLocalDescription(offer)
      if (sendPeersRef.current.get(peerId) === entry) {
        sendVoiceSignal(peerId, 'offer', 'send', { ...offer, negotiation: entry.negotiation })
      }
    } catch {
      if (sendPeersRef.current.get(peerId) === entry) closeSendPeer(peerId, false)
    }
  }, [closeSendPeer, sendVoiceSignal])

  const applySinkId = useCallback(async (el: HTMLMediaElement, sinkId: string) => {
    const sinkEl = el as HTMLMediaElement & { setSinkId?: (id: string) => Promise<void> }
    if (!sinkEl.setSinkId) return
    try {
      await sinkEl.setSinkId(sinkId)
    } catch {
      if (sinkId !== '') {
        try { await sinkEl.setSinkId('') } catch { /* ignore fallback error */ }
        setSelectedOutputId('')
        setOutputNotice('Audio output unavailable — reverted to system default.')
      }
    }
  }, [])

  // Refresh audioinput & audiooutput device lists whenever devices change.
  const refreshDevices = useCallback(async () => {
    if ((!micSupported && !outputSupported) || !navigator.mediaDevices?.enumerateDevices) return
    try {
      const list = await navigator.mediaDevices.enumerateDevices()
      setDevices(list.filter(d => d.kind === 'audioinput'))
      if (outputSupported) {
        const outputs = list.filter(d => d.kind === 'audiooutput')
        setOutputDevices(outputs)
        const next = resolveAudioOutputFallback(selectedOutputIdRef.current, outputs)
        if (next.reverted) {
          setSelectedOutputId('')
          setOutputNotice(next.notice)
          for (const el of audioElsRef.current.values()) void applySinkId(el, '')
        }
      }
    } catch { /* Device listing may be blocked until permission is granted. */ }
  }, [micSupported, outputSupported, applySinkId])

  useEffect(() => {
    void refreshDevices()
    if ((!micSupported && !outputSupported) || !navigator.mediaDevices?.addEventListener) return
    navigator.mediaDevices.addEventListener('devicechange', refreshDevices)
    return () => navigator.mediaDevices.removeEventListener('devicechange', refreshDevices)
  }, [micSupported, outputSupported, refreshDevices])

  const handleOutputFallback = useCallback((failedDeviceId: string) => {
    if (!failedDeviceId || selectedOutputIdRef.current !== failedDeviceId) return
    setSelectedOutputId('')
    setOutputNotice('Audio output unavailable — reverted to system default.')
    for (const el of audioElsRef.current.values()) void applySinkId(el, '')
  }, [applySinkId])

  const switchOutput = useCallback(async (deviceId: string) => {
    setOutputNotice('')
    if (!outputSupported) {
      setOutputNotice('Audio output selection is unavailable in this browser or context.')
      return
    }
    setSelectedOutputId(deviceId)
    for (const el of audioElsRef.current.values()) {
      await applySinkId(el, deviceId)
    }
  }, [outputSupported, applySinkId])

  // Never automatically reactivate microphone after a disconnect/reconnect.
  useLayoutEffect(() => {
    if (wasConnectedRef.current && !connected) {
      if (micOnRef.current || localStreamRef.current || micBusy) {
        stopLocalMic(false, 'Connection lost — microphone turned off. Click Mic to turn it back on.')
      }
      closeAllRecv()
    }
    wasConnectedRef.current = connected
  }, [connected, stopLocalMic, closeAllRecv, micBusy])

  // Immediately tear down outgoing audio when host revokes micSend permission.
  useLayoutEffect(() => {
    if (!canSend && (micOnRef.current || localStreamRef.current || micBusy)) {
      stopLocalMic(true, 'Microphone disabled by the host.')
    }
  }, [canSend, stopLocalMic, micBusy])

  // Immediately tear down inbound voice when host restricts micReceive permission.
  useLayoutEffect(() => {
    if (!canReceive) {
      closeAllRecv()
    }
  }, [canReceive, closeAllRecv])

  // Handle server rejections for voice-state.
  useEffect(() => {
    if (!voiceAck || voiceAck.id !== activation.current || voiceAck.accepted) return
    stopLocalMic(false, voiceAck.error || 'Voice request rejected.')
  }, [voiceAck, stopLocalMic])

  // Maintain directed send peer connections to every online admitted member while mic is ON.
  useEffect(() => {
    if (!connected || !micOn || !canSend || !localStreamRef.current) {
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
  }, [connected, micOn, canSend, members, selfId, closeSendPeer, createSendPeer])

  // Tear down recv peers for speakers who turned mic off, disconnected, or left.
  // Track seenActive so an offer arriving just before the View snapshot isn't prematurely closed.
  useLayoutEffect(() => {
    if (!connected || !canReceive) return
    const activeSet = new Set(activeSpeakers)
    for (const [peerId, entry] of Array.from(recvPeersRef.current.entries())) {
      if (activeSet.has(peerId)) entry.seenActive = true
      else if (entry.seenActive) closeRecvPeer(peerId)
    }
  }, [connected, canReceive, activeSpeakers, closeRecvPeer])

  // Rejoining or regaining receive permission can leave a stale sender on the other side.
  // Ask once for a new offer if the normal online snapshot didn't already trigger one.
  const listening = connected && canReceive
  useEffect(() => {
    // Only speakers already active when listening resumes can have stale send peers.
    // A newly activated mic can take several seconds to generate its first offer.
    if (!listening || !activeSpeakers.length) return
    const timer = window.setTimeout(() => {
      for (const id of activeSpeakers) {
        if (id !== selfId && !recvPeersRef.current.has(id)) sendVoiceSignal(id, 'ready', 'recv')
      }
    }, 6000)
    return () => window.clearTimeout(timer)
  }, [listening, selfId, sendVoiceSignal])

  // Handle each frame synchronously, even when React batches room snapshots.
  useLayoutEffect(() => {
    voiceSignal.current = handleSignal
    return () => { voiceSignal.current = null }
  })

  function handleSignal({ from, kind, role, data }: VoiceSignal, latest: View) {
    if (kind === 'ready') {
      if (latest.self && latest.voice?.canSend && latest.voice.active?.includes(latest.self) && localStreamRef.current) {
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
      if (!latest.voice?.canReceive || !isValidSdpInit(data) || data.type !== 'offer') return
      // Replace any prior recv peer for this speaker cleanly (prevents stale tracks on reconnect).
      if (recvPeersRef.current.has(from)) closeRecvPeer(from)
      const pc = new RTCPeerConnection(RTC_CONFIG)
      const entry: PeerEntry = { pc, status: 'connecting', seenActive: latest.voice.active?.includes(from) }
      recvPeersRef.current.set(from, entry)
      updatePeerStatus(from, 'connecting')
      pc.onicecandidate = event => {
        if (event.candidate) sendVoiceSignal(from, 'ice', 'recv', event.candidate.toJSON())
      }
      pc.onconnectionstatechange = () => {
        if (recvPeersRef.current.get(from) !== entry) return
        const st = pc.connectionState === 'new' ? 'connecting' : pc.connectionState
        entry.status = st
        if (st === 'connected') checkOutput(from)
        else updatePeerStatus(from, st)
        if (st === 'failed' || st === 'closed') detachRemoteAudio(from)
      }
      pc.ontrack = event => {
        if (recvPeersRef.current.get(from) !== entry) return
        const stream = event.streams[0] ?? new MediaStream([event.track])
        entry.stream = stream
        event.track.onmute = event.track.onunmute = () => checkOutput(from)
        event.track.onended = () => {
          if (recvPeersRef.current.get(from) !== entry) return
          updatePeerStatus(from, 'failed')
          detachRemoteAudio(from)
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
            sendVoiceSignal(from, 'answer', 'recv', { ...answer, negotiation: data.negotiation })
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
      if (!isValidSdpInit(data) || data.type !== 'answer') return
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
      if (!isValidIceInit(data)) return
      // An ICE candidate tagged role='send' comes from the speaker -> goes into our recvPeer.
      // An ICE candidate tagged role='recv' comes from the listener -> goes into our sendPeer.
      const targetRole: VoiceRole = role === 'send' ? 'recv' : 'send'
      if (targetRole === 'recv' ? !latest.voice?.canReceive : !localStreamRef.current) return
      const entry = targetRole === 'recv' ? recvPeersRef.current.get(from) : sendPeersRef.current.get(from)
      if (entry && entry.pc.remoteDescription) {
        void entry.pc.addIceCandidate(data).catch(() => {})
      } else {
        bufferPendingIce(pendingIceRef.current, iceQueueKey(from, targetRole), data)
      }
    }
  }

  const checkPlayback = useCallback((id: string, el: HTMLAudioElement) => {
    if (!el.srcObject || el !== audioElsRef.current.get(id)) return
    const suspended = !nativeVolumeRef.current && audioCtxRef.current?.state !== 'running'
    setBlockedPeer(id, el.paused || !!el.error || suspended)
    checkOutput(id)
  }, [checkOutput, setBlockedPeer])

  const playRemote = useCallback((id: string, el: HTMLAudioElement) => {
    const stream = el.srcObject
    if (!stream) return
    void el.play().then(() => checkPlayback(id, el), () => {
      if (el.srcObject === stream && audioElsRef.current.get(id) === el) setBlockedPeer(id, true)
    })
  }, [checkPlayback, setBlockedPeer])

  // Apply personal volume (0..100), deafen, mute, and selective-listening mix to remote streams.
  useEffect(() => {
    if (nativeVolumeRef.current === null) nativeVolumeRef.current = supportsMediaElementVolume()
    const useNative = nativeVolumeRef.current
    for (const [peerId, stream] of Object.entries(remoteStreams)) {
      const el = audioElsRef.current.get(peerId)
      const eff = resolveEffectiveVoiceVolume(mix, peerId)
      if (el) {
        if (el.srcObject !== stream) el.srcObject = stream
        if (useNative) {
          el.volume = eff / 100
          el.muted = eff === 0
        } else {
          // iOS Safari ignores programmatic HTMLMediaElement.volume; route via Web Audio GainNode.
          el.muted = true
          try {
            audioCtxRef.current ??= new AudioContext()
            const ctx = audioCtxRef.current
            ctx.onstatechange = () => audioElsRef.current.forEach((audio, id) => checkPlayback(id, audio))
            if (ctx.state !== 'running') setBlockedPeer(peerId, true)
            let node = gainNodesRef.current.get(peerId)
            if (!node) {
              const source = ctx.createMediaStreamSource(stream)
              const gain = ctx.createGain()
              source.connect(gain).connect(ctx.destination)
              node = { source, gain }
              gainNodesRef.current.set(peerId, node)
            }
            node.gain.gain.value = eff / 100
          } catch {
            updatePeerStatus(peerId, 'failed')
            setError('Voice playback is unavailable in this browser.')
            continue
          }
        }
        if (el.paused) playRemote(peerId, el)
        else checkPlayback(peerId, el)
      }
    }
  }, [remoteStreams, mix, playRemote, checkPlayback, setBlockedPeer, updatePeerStatus])

  // Lightweight speaking indicator polling (only while unmuted local or audible remote streams exist).
  useEffect(() => {
    const hasLocal = micOn && !mix.micMuted && Boolean(localStreamRef.current)
    const remoteEntries = Object.entries(remoteStreams)
    if (!hasLocal && remoteEntries.length === 0) {
      setSpeakingIds({})
      return
    }
    const interval = window.setInterval(() => {
      try {
        speakCtxRef.current ??= new AudioContext()
        const ctx = speakCtxRef.current
        if (ctx.state !== 'running') return
        const next: Record<string, boolean> = {}
        const check = (key: string, id: string, stream: MediaStream) => {
          let entry = analysersRef.current.get(key)
          if (!entry) {
            const source = ctx.createMediaStreamSource(stream)
            const analyser = ctx.createAnalyser()
            analyser.fftSize = 256
            source.connect(analyser)
            entry = { source, analyser, data: new Uint8Array(new ArrayBuffer(analyser.frequencyBinCount)) }
            analysersRef.current.set(key, entry)
          }
          entry.analyser.getByteTimeDomainData(entry.data)
          let sum = 0
          for (let i = 0; i < entry.data.length; i++) {
            const v = (entry.data[i] - 128) / 128
            sum += v * v
          }
          next[id] = Math.sqrt(sum / entry.data.length) > 0.03
        }
        const selfStream = txPipelineRef.current?.stream ?? localStreamRef.current
        if (hasLocal && selfId && selfStream) check('__self__', selfId, selfStream)
        for (const [peerId, stream] of remoteEntries) {
          if (resolveEffectiveVoiceVolume(mixRef.current, peerId) > 0 && canReceive) {
            check(peerId, peerId, stream)
          }
        }
        setSpeakingIds(prev => {
          const prevKeys = Object.keys(prev)
          const nextKeys = Object.keys(next)
          if (prevKeys.length === nextKeys.length && nextKeys.every(k => prev[k] === next[k])) return prev
          return next
        })
      } catch { /* Speaking indicators are optional enhancement. */ }
    }, 150)
    return () => window.clearInterval(interval)
  }, [micOn, mix.micMuted, remoteStreams, selfId, canReceive])

  // Cleanup everything on room unmount.
  useEffect(() => () => {
    stopLocalMic(true)
    closeAllRecv()
    if (audioCtxRef.current) audioCtxRef.current.onstatechange = null
    void audioCtxRef.current?.close().catch(() => {})
    void speakCtxRef.current?.close().catch(() => {})
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const startMic = useCallback(async (deviceId?: string) => {
    if (!micSupported) {
      setError(voiceErrorMessage(null, false))
      return false
    }
    if (!canSend) {
      setError('Microphone is disabled for your account.')
      return false
    }
    if (!connected) {
      setError('Not connected to the room.')
      return false
    }
    const version = ++captureVersion.current
    setMicBusy(true)
    setError('')
    try {
      const targetDevice = deviceId ?? selectedDeviceId
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: {
          deviceId: targetDevice ? { exact: targetDevice } : undefined,
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        },
        video: false,
      })
      if (version !== captureVersion.current) {
        stream.getTracks().forEach(t => t.stop())
        return false
      }
      const track = stream.getAudioTracks()[0]
      if (!track || track.readyState !== 'live') {
        stream.getTracks().forEach(t => t.stop())
        throw new Error('No audio track returned by microphone.')
      }
      let pipeline = createMicGainPipeline(stream, micGainRef.current)
      if (pipeline && pipeline.ctx.state === 'suspended') {
        await pipeline.ctx.resume().catch(() => {})
      }
      if (version !== captureVersion.current) {
        teardownMicGainPipeline(pipeline)
        stream.getTracks().forEach(t => t.stop())
        return false
      }
      if (pipeline && pipeline.ctx.state !== 'running') {
        // Fall back to raw track if Web Audio cannot run rather than transmitting silence.
        teardownMicGainPipeline(pipeline)
        pipeline = null
      }
      track.onended = () => {
        stopLocalMic(true, 'Microphone disconnected.')
        void refreshDevices()
      }
      localStreamRef.current = stream
      txPipelineRef.current = pipeline
      track.enabled = true
      if (pipeline) {
        pipeline.track.enabled = true
        applyMicGainToNode(pipeline, micGainRef.current)
      }
      setMicGainActive(Boolean(pipeline))
      setMicOn(true)
      setMix(prev => ({ ...prev, micMuted: false }))
      activation.current = crypto.randomUUID?.() ?? `${Date.now()}`
      if (!sendVoiceState(true, activation.current)) {
        stopLocalMic(false, 'Not connected to the room.')
        return false
      }
      void refreshDevices()
      void speakCtxRef.current?.resume().catch(() => {})
      return true
    } catch (err) {
      setError(voiceErrorMessage(err, true))
      return false
    } finally {
      setMicBusy(false)
    }
  }, [micSupported, canSend, connected, selectedDeviceId, sendVoiceState, stopLocalMic, refreshDevices])

  const toggleMic = useCallback(() => {
    if (!micOn) {
      void startMic()
      return
    }
    stopLocalMic(true)
  }, [micOn, startMic, stopLocalMic])

  const toggleMicMute = useCallback(() => {
    const stream = localStreamRef.current
    if (!micOn || !stream) return
    setMix(prev => {
      const nextMuted = !prev.micMuted
      for (const t of stream.getAudioTracks()) t.enabled = !nextMuted
      if (txPipelineRef.current) txPipelineRef.current.track.enabled = !nextMuted
      return { ...prev, micMuted: nextMuted }
    })
  }, [micOn])

  const setMicGain = useCallback((percent: number) => {
    const next = clampMicGain(percent)
    micGainRef.current = next
    setMicGainState(next)
    saveMicGain(next)
    if (txPipelineRef.current) applyMicGainToNode(txPipelineRef.current, next)
  }, [])

  const switchDevice = useCallback(async (deviceId: string) => {
    setSelectedDeviceId(deviceId)
    if (!micOn || !localStreamRef.current || !micSupported) return
    const previous = localStreamRef.current
    let nextStream: MediaStream | undefined
    try {
      nextStream = await navigator.mediaDevices.getUserMedia({
        audio: {
          deviceId: deviceId ? { exact: deviceId } : undefined,
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        },
        video: false,
      })
      const nextTrack = nextStream.getAudioTracks()[0]
      if (!nextTrack || localStreamRef.current !== previous) return
      nextTrack.enabled = !mixRef.current.micMuted
      nextTrack.onended = () => { stopLocalMic(true, 'Microphone disconnected.'); void refreshDevices() }
      const pipe = txPipelineRef.current
      if (pipe) {
        // Hot-swap the source node into the live GainNode so peers keep the same track and gain.
        const nextSource = pipe.ctx.createMediaStreamSource(nextStream)
        nextSource.connect(pipe.gain)
        try { pipe.source.disconnect() } catch { /* Already disconnected. */ }
        pipe.source = nextSource
        pipe.rawTrack = nextTrack
        pipe.track.enabled = !mixRef.current.micMuted
        applyMicGainToNode(pipe, micGainRef.current)
      } else {
        for (const entry of sendPeersRef.current.values()) {
          const sender = entry.pc.getSenders().find(s => s.track?.kind === 'audio')
          if (sender) await sender.replaceTrack(nextTrack)
        }
        if (localStreamRef.current !== previous) return
        analysersRef.current.get('__self__')?.source.disconnect()
        analysersRef.current.delete('__self__')
      }
      previous.getTracks().forEach(t => t.stop())
      localStreamRef.current = nextStream
    } catch (err) {
      setError(voiceErrorMessage(err, true))
    } finally {
      if (nextStream !== localStreamRef.current) nextStream?.getTracks().forEach(t => t.stop())
    }
  }, [micOn, micSupported, stopLocalMic, refreshDevices])

  const setListeningMode = useCallback((mode: ListeningMode) => {
    setMix(prev => ({ ...prev, mode }))
  }, [])

  const toggleDeafen = useCallback(() => {
    setMix(prev => ({ ...prev, mode: prev.mode === 'deafened' ? 'normal' : 'deafened' }))
  }, [])

  const setPeerVolume = useCallback((peerId: string, volume: number) => {
    const clamped = Math.max(0, Math.min(100, Math.round(volume)))
    setMix(prev => ({ ...prev, volumes: { ...prev.volumes, [peerId]: clamped } }))
  }, [])

  const togglePeerMute = useCallback((peerId: string) => {
    setMix(prev => ({ ...prev, muted: { ...prev.muted, [peerId]: !prev.muted[peerId] } }))
  }, [])

  const toggleSelective = useCallback((peerId: string) => {
    setMix(prev => ({ ...prev, selectedIds: toggleSelectiveSpeaker(prev.selectedIds, peerId) }))
  }, [])

  const enableAutoplayAudio = useCallback(() => {
    void audioCtxRef.current?.resume().catch(() => {})
    void speakCtxRef.current?.resume().catch(() => {})
    for (const [id, el] of audioElsRef.current) playRemote(id, el)
  }, [playRemote])

  const registerAudioEl = useCallback((peerId: string, el: HTMLAudioElement | null) => {
    if (el) {
      audioElsRef.current.set(peerId, el)
      if (selectedOutputIdRef.current) void applySinkId(el, selectedOutputIdRef.current)
    } else {
      audioElsRef.current.delete(peerId)
    }
  }, [applySinkId])

  return {
    micSupported,
    micOn,
    micBusy,
    micMuted: mix.micMuted,
    micGain,
    micGainActive,
    canSend,
    canReceive,
    globalEnabled: voiceState?.enabled !== false,
    activeSpeakers,
    mix,
    error,
    autoplayBlocked: blocked.size > 0,
    blocked,
    checkPlayback,
    devices,
    selectedDeviceId,
    outputSupported,
    outputDevices,
    selectedOutputId,
    outputNotice,
    remoteStreams,
    peerStatuses,
    speakingIds,
    toggleMic,
    toggleMicMute,
    setMicGain,
    switchDevice,
    switchOutput,
    handleOutputFallback,
    setListeningMode,
    toggleDeafen,
    setPeerVolume,
    togglePeerMute,
    toggleSelective,
    enableAutoplayAudio,
    registerAudioEl,
    members,
    selfId,
    voiceState,
  }
}

export function VoiceAudioElements({ state }: { state: ReturnType<typeof useVoice> }) {
  return <div hidden aria-hidden="true">
    {Object.keys(state.remoteStreams).map(peerId => (
      <audio key={peerId} playsInline ref={el => state.registerAudioEl(peerId, el)}
        onPlaying={e => state.checkPlayback(peerId, e.currentTarget)}
        onPause={e => state.checkPlayback(peerId, e.currentTarget)}
        onWaiting={e => state.checkPlayback(peerId, e.currentTarget)}
        onError={e => state.checkPlayback(peerId, e.currentTarget)} />
    ))}
  </div>
}

export function VoiceDockButtons({ state, connected }: { state: ReturnType<typeof useVoice>; connected: boolean }) {
  const deafened = state.mix.mode === 'deafened'
  const micLabel = !state.micSupported
    ? 'Microphone unavailable on HTTP LAN'
    : !state.canSend
      ? 'Microphone disabled by host'
      : state.micOn
        ? state.micMuted ? 'Unmute microphone' : 'Mute microphone'
        : 'Turn on microphone'
  return <div className="voice-dock">
    <button
      type="button"
      className={'dock-icon' + (state.micOn && !state.micMuted ? ' voice-active' : state.micOn ? ' voice-muted' : '')}
      aria-label={micLabel}
      aria-pressed={state.micOn && !state.micMuted}
      title={micLabel}
      disabled={!connected || state.micBusy || !state.micSupported || !state.canSend}
      onClick={state.micOn ? state.toggleMicMute : state.toggleMic}
    >
      {state.micOn && !state.micMuted ? (
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" aria-hidden="true">
          <path d="M12 1a3 3 0 0 0-3 3v8a3 3 0 0 0 6 0V4a3 3 0 0 0-3-3z" />
          <path d="M19 10v2a7 7 0 0 1-14 0v-2M12 19v4M8 23h8" />
        </svg>
      ) : (
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" aria-hidden="true">
          <path d="M1 1l22 22M9 9v3a3 3 0 0 0 5.12 2.12M15 9.34V4a3 3 0 0 0-5.94-.6" />
          <path d="M17 16.95A7 7 0 0 1 5 12v-2m14 0v2a7 7 0 0 1-.11 1.23M12 19v4M8 23h8" />
        </svg>
      )}
    </button>
    <button
      type="button"
      className={'dock-icon' + (deafened ? ' voice-deafened' : '')}
      aria-label={deafened ? 'Undeafen' : 'Deafen'}
      aria-pressed={deafened}
      title={deafened ? 'Undeafen (restore saved volumes)' : 'Deafen (silence remote voices)'}
      onClick={state.toggleDeafen}
    >
      {deafened ? (
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" aria-hidden="true">
          <path d="M3 18v-6a9 9 0 0 1 15.36-6.36M21 12v6M1 1l22 22" />
          <path d="M21 19a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3zM3 19a2 2 0 0 0 2 2h1a2 2 0 0 0 2-2v-3a2 2 0 0 0-2-2H3z" />
        </svg>
      ) : (
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" aria-hidden="true">
          <path d="M3 18v-6a9 9 0 0 1 18 0v6" />
          <path d="M21 19a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3zM3 19a2 2 0 0 0 2 2h1a2 2 0 0 0 2-2v-3a2 2 0 0 0-2-2H3z" />
        </svg>
      )}
    </button>
  </div>
}

export function VoiceSettingsSection({ state, isHost, disabled, onSendPlayback }: {
  state: ReturnType<typeof useVoice>
  isHost: boolean
  disabled: boolean
  onSendPlayback: (command: PlaybackCommand) => boolean
}) {
  const micGainId = useId()
  const others = state.members.filter(m => m.id !== state.selfId)
  const activeSet = new Set(state.activeSpeakers)
  const micGainText = formatMicGain(state.micGain, state.micMuted, state.micOn)
  return <div className="voice-settings">
    {!state.micSupported && <p className="voice-note">Microphone capture requires a trusted Secure HTTPS origin on LAN browsers. You can still listen and adjust participant volumes.</p>}
    {!state.canReceive && <p className="voice-note" role="status">Voice receiving is restricted by the host.</p>}
    {!state.canSend && <p className="voice-note" role="status">{state.globalEnabled ? 'Microphone sending is disabled for you.' : 'Microphones are disabled by the host.'}</p>}
    {state.error && <p className="error" role="alert">{state.error}</p>}

    <div className="actions">
      <button type="button" disabled={disabled || !state.micSupported || !state.canSend} className={state.micOn ? undefined : 'primary'} onClick={state.toggleMic}>
        {state.micOn ? 'Turn off mic' : 'Turn on mic'}
      </button>
      {state.micOn && <button type="button" onClick={state.toggleMicMute}>{state.micMuted ? 'Unmute mic' : 'Mute mic'}</button>}
    </div>

    {state.devices.length > 0 && state.micSupported && <div className="voice-device">
      <label>Microphone input
        <select aria-label="Microphone input" value={state.selectedDeviceId} onChange={e => void state.switchDevice(e.target.value)}>
          <option value="">Default microphone</option>
          {state.devices.map((d, idx) => <option key={d.deviceId || idx} value={d.deviceId}>{d.label || `Microphone ${idx + 1}`}</option>)}
        </select>
      </label>
    </div>}

    {state.micSupported && <div className="voice-device voice-mic-gain">
      <div className="voice-gain-header">
        <label htmlFor={micGainId}>Microphone transmit gain</label>
        <output htmlFor={micGainId} data-testid="mic-gain-value">{micGainText}</output>
      </div>
      <div className="voice-gain-row">
        <input
          id={micGainId}
          data-testid="mic-gain-slider"
          type="range"
          min={MIN_MIC_GAIN}
          max={MAX_MIC_GAIN}
          step={MIC_GAIN_STEP}
          value={state.micGain}
          disabled={state.micOn && !state.micGainActive}
          aria-label="Microphone transmit gain"
          aria-valuetext={micGainText}
          onChange={e => state.setMicGain(Number(e.target.value))}
        />
        {state.micGain !== DEFAULT_MIC_GAIN && (
          <button
            type="button"
            className="voice-gain-reset"
            aria-label="Reset microphone transmit gain to 100%"
            disabled={state.micOn && !state.micGainActive}
            onClick={() => state.setMicGain(DEFAULT_MIC_GAIN)}
          >
            Reset
          </button>
        )}
      </div>
      {state.micOn && !state.micGainActive && (
        <small className="voice-note" role="status">Transmit gain adjustment is unavailable in this browser; sending raw microphone level.</small>
      )}
    </div>}

    <div className="voice-device">
      <label>Audio output
        <select aria-label="Audio output" disabled={!state.outputSupported} value={state.selectedOutputId} onChange={e => void state.switchOutput(e.target.value)}>
          <option value="">System default</option>
          {state.outputDevices.filter(d => d.deviceId && d.deviceId !== 'default').map((d, idx) => (
            <option key={d.deviceId} value={d.deviceId}>{d.label || `Output ${idx + 1}`}</option>
          ))}
        </select>
      </label>
      {!state.outputSupported && <small className="voice-note">Output selection is unavailable in this browser or plain HTTP context. Use your device sound settings instead.</small>}
      {state.outputNotice && <small className="voice-note" role="status">{state.outputNotice}</small>}
    </div>

    <div className="voice-modes" role="group" aria-label="Listening mode">
      <button type="button" aria-pressed={state.mix.mode === 'normal'} onClick={() => state.setListeningMode('normal')}>Hear everyone</button>
      <button type="button" aria-pressed={state.mix.mode === 'deafened'} onClick={() => state.setListeningMode('deafened')}>Deafened</button>
      <button type="button" aria-pressed={state.mix.mode === 'selective'} onClick={() => state.setListeningMode('selective')}>Choose who</button>
    </div>

    {isHost && <label className="approval">
      <span>Everyone can use microphone</span>
      <input type="checkbox" checked={state.globalEnabled} disabled={disabled}
        onChange={e => onSendPlayback({ action: 'voice-all', allowed: e.target.checked })} />
    </label>}

    {others.length === 0 ? <p className="voice-note">No other participants yet.</p> :
      <ul className="voice-peers">{others.map((member: Member) => {
        const saved = state.mix.volumes[member.id] ?? 100
        const muted = Boolean(state.mix.muted[member.id])
        const speaking = Boolean(state.speakingIds[member.id])
        const linkStatus = !state.canReceive ? 'restricted' : !activeSet.has(member.id) ? 'mic off'
          : state.blocked.has(member.id) ? 'playback blocked'
          : resolveEffectiveVoiceVolume(state.mix, member.id) === 0 ? 'silenced'
          : state.peerStatuses[member.id] || 'connecting'
        return <li className="voice-peer" key={member.id}>
          <div className="voice-peer-top">
            <span className="voice-peer-name">
              <span className={'voice-speak-dot' + (speaking ? ' speaking' : '')} aria-hidden="true" />
              <bdi>{member.name}</bdi>
            </span>
            <span className="voice-peer-status">{linkStatus}</span>
          </div>
          {state.mix.mode === 'selective' && <label className="voice-selective-pick">
            <span>Hear <bdi>{member.name}</bdi></span>
            <input type="checkbox" checked={state.mix.selectedIds.includes(member.id)} onChange={() => state.toggleSelective(member.id)} />
          </label>}
          <div className="voice-mix-row">
            <input type="range" aria-label={`Voice volume for ${member.name} (${member.id.slice(0, 6)})`} min="0" max="100" step="1" value={saved} onChange={e => state.setPeerVolume(member.id, Number(e.target.value))} />
            <span>{muted ? 'Mute' : `${saved}%`}</span>
            <button type="button" aria-label={`${muted ? 'Unmute' : 'Mute'} ${member.name} (${member.id.slice(0, 6)})`} onClick={() => state.togglePeerMute(member.id)}>{muted ? 'Unmute' : 'Mute'}</button>
          </div>
          {isHost && !member.host && <div className="chat-member-controls">
            <label className="member-control">Mic send
              <select aria-label={`Mic send for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                value={state.voiceState?.overrides?.[member.id] === undefined ? 'inherit' : state.voiceState.overrides[member.id] ? 'allow' : 'deny'}
                onChange={e => onSendPlayback({ action: 'voice-member', id: member.id, allowed: e.target.value === 'inherit' ? null : e.target.value === 'allow' })}>
                <option value="inherit">Room default</option><option value="allow">Allow</option><option value="deny">Deny</option>
              </select>
            </label>
            <label className="member-control">Mic receive
              <select aria-label={`Mic receive for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                value={state.voiceState?.receiveBlocked?.[member.id] ? 'restrict' : 'allow'}
                onChange={e => onSendPlayback({ action: 'voice-receive', id: member.id, allowed: e.target.value === 'allow' ? null : false })}>
                <option value="allow">Allow</option><option value="restrict">Restrict</option>
              </select>
            </label>
          </div>}
        </li>
      })}</ul>}
    <p className="voice-note">Voice uses direct LAN peer-to-peer WebRTC audio (no server forwarding). Camera controls arrive in Milestone 3C. Note: peer-to-peer revocation relies on client teardown; cryptographic cutoff against modified clients requires a trusted relay/SFU.</p>
  </div>
}
