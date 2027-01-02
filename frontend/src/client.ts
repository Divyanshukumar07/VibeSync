import { useCallback, useEffect, useRef, useState } from 'react'
import { newerSnapshot, playbackClock, type Playback } from './Sync'
import type { ChatMessage } from './chatUtils'
import type { VoiceRole, VoiceSignal, VoiceState } from './voiceUtils'
import type { CameraRole, CameraSignal, CameraState } from './cameraUtils'
import type { MediaPermissions } from './mediaPermissions'
import type { AudioTrack } from './audioTracks'
import { buildWebSocketUrl, type ConnectionMode } from './secureUtils'

export type { AudioTrack, CameraSignal, CameraState, ChatMessage, ConnectionMode, MediaPermissions, VoiceSignal, VoiceState }
export type VoiceAck = { id: string; accepted: boolean; error?: string }
export type VoiceHandler = (signal: VoiceSignal, view: View) => void
export type CameraAck = { id: string; accepted: boolean; error?: string }
export type CameraHandler = (signal: CameraSignal, view: View) => void
export type ChatState = {
  enabled: boolean
  canSend: boolean
  canReceive: boolean
  overrides?: Record<string, boolean>
  receiveBlocked?: Record<string, boolean>
}
export type ChatAck = { id: string; accepted: boolean; error?: string }
export type ChatFeed = { kind: 'history' | 'live'; messages: ChatMessage[]; seq: number }

export type Device = { connection: string; platform: string; browser?: string; verifiedLocal?: boolean }
export type Member = { id: string; name: string; host: boolean; online: boolean; device?: Device; helperEligible?: boolean; helperActive?: boolean }
export type RoomNotification = { id: number; kind: string; name?: string; at: number }
export type Session =
  | { host: true; addresses: string[]; secureAddresses?: string[]; mode?: ConnectionMode }
  | { host: false; token: string; remote?: boolean }
export type MovieCompat = {
  available: boolean
  audioCodec?: string
  duration?: number
  generation?: number
  offset?: number
  windowStart?: number
  windowEnd?: number
  state?: string
  multiAudio?: boolean
  defaultAudio?: number
  defaultAudioTrackId?: string
  audioLock?: number
  audioTracks?: AudioTrack[]
}

export type CacheStats = {
  usedBytes: number
  configuredLimitBytes: number
  effectiveLimitBytes: number
  cacheLimitMiB: number
  location: string
  lowDisk?: boolean
  activeMovie: boolean
  workerState?: string
  turnovers?: number
}

export type ClearCacheResult = {
  reclaimedBytes: number
  remainingUsedBytes: number
  skippedLockedCount: number
  activePreservedBytes: number
  durationMs: number
}

export type SubtitleTrack = {
  index: number
  language?: string
  title?: string
  codec: string
  kind?: 'text' | 'styled' | 'bitmap' | 'unsupported'
  styled?: boolean
  unsupported?: boolean
}

export type SystemBCommitment = { maxCpuPercent: number; maxRamBytes: number; maxUploadMbps: number }
export type SystemBTask = {
  id: string
  helperId: string
  helperName: string
  scopes: string[]
  commitment: SystemBCommitment
  status: 'proposed' | 'accepted' | 'rejected' | 'withdrawn' | 'cancelled' | 'unavailable'
  weight?: number
  normalizedSharePct?: number
  scopeSharesPct?: Record<string, number>
  workerRunning: boolean
  requiresFreshConsent?: boolean
  notice?: string
}
export type SystemBServiceStatus = {
  scope: string
  state: 'available' | 'degraded' | 'unavailable'
  coveredPct: number
  acceptedHelpers: number
  remainingMbps: number
  fallbackToHost?: boolean
  movieInterrupted: boolean
  notice?: string
}
export type SystemBView = {
  systemAEnabled: boolean
  systemAWorkersRunning: boolean
  systemBTasks?: SystemBTask[]
  systemBWorkersRunning: boolean
  distributions?: Record<string, { scope: string; mode: 'equal' | 'custom'; sharesPct?: Record<string, number>; totalPct: number }>
  services?: SystemBServiceStatus[]
  notices?: string[]
  independentControl: boolean
  independentCaps: boolean
}

export type View = {
  notifications?: RoomNotification[]
  playback?: Playback
  serverTime?: number
  control?: { allowed: boolean; everyone: boolean; toggle?: boolean; overrides?: Record<string, boolean> }
  chat?: ChatState
  voice?: VoiceState
  camera?: CameraState
  mediaPermissions?: MediaPermissions
  systemAEnabled?: boolean
  systemB?: SystemBView
  movie?: { id: string; name: string; size: number; type: string; tracks?: string[]; compat?: MovieCompat; subtitles?: SubtitleTrack[] }
  status: 'pending' | 'admitted' | 'expired' | 'ended' | 'rejected' | 'kicked'
  self?: string
  code?: string
  approval?: boolean
  locked?: boolean
  members?: Member[]
  waiting?: Member[]
}

export type PlaybackCommand =
  | { action: 'play' | 'pause' | 'toggle' | 'seek' | 'skip'; movieId: string; position?: number; requestId?: string }
  | { action: 'control-all' | 'chat-all' | 'voice-all' | 'camera-all'; allowed: boolean }
  | { action: 'system-a'; enabled: boolean }
  | { action: 'systemb-propose'; id: string; scopes: string[]; commitment: SystemBCommitment; requestId?: string }
  | { action: 'systemb-respond'; taskId: string; accept: boolean; requestId?: string }
  | { action: 'systemb-withdraw' | 'systemb-cancel'; taskId: string; requestId?: string }
  | { action: 'systemb-distribute'; scope: string; mode: 'equal' | 'custom'; weights?: Record<string, number>; requestId?: string }
  | { action: 'systemb-adjust'; taskId: string; scopes?: string[]; commitment?: SystemBCommitment; weight?: number; requestId?: string }
  | { action: 'media-mode'; mode: MediaPermissions }
  | { action: 'default-audio'; movieId: string; id: string }
  | { action: 'control-member' | 'chat-member' | 'chat-receive' | 'voice-member' | 'voice-receive' | 'camera-member' | 'camera-receive'; id: string; allowed: boolean | null }
  | { action: 'playback-error' }

export type SeekAck = { id: string; accepted: boolean; revision: number }

export const local = ['localhost', '127.0.0.1'].includes(location.hostname)
export const desktop = local && new URLSearchParams(location.search).has('desktop')

const guestKey = 'vibesync.guest.v1'

export function restoreGuest(): Session | undefined {
  try {
    const token = sessionStorage.getItem(guestKey)
    if (token && /^[A-Za-z0-9_-]{43}$/.test(token)) return { host: false, token, remote: desktop && sessionStorage.getItem('vibesync.remote') === 'true' }
    clearGuest()
  } catch { /* The join screen explains blocked browser storage. */ }
}

export function saveGuest(token: string, remote = false) {
  try {
    sessionStorage.setItem(guestKey, token)
    sessionStorage.setItem('vibesync.remote', String(remote))
  } catch {
    throw new Error('Allow site storage in this browser to join with refresh recovery.')
  }
}

export function clearGuest() {
  try { sessionStorage.removeItem(guestKey); sessionStorage.removeItem('vibesync.remote') } catch { /* Storage may have been disabled. */ }
}

export async function post<T = void>(route: string, body: object = {}, timeoutMs = 8000): Promise<T> {
  const res = await fetch('/api/' + route, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(timeoutMs),
  })
  const data = res.status === 204 ? undefined : await res.json()
  if (!res.ok) throw new Error(data?.error ?? 'Request failed.')
  return data
}

export function message(error: unknown) {
  if (error instanceof TypeError || error instanceof DOMException)
    return 'Cannot reach the host. Check your Wi-Fi connection and try again.'
  return error instanceof Error ? error.message : 'Something went wrong. Try again.'
}

// Only the opaque guest credential is retained in sessionStorage. Admission
// and identity always come from the server, including after a page refresh.
export function useLive(session: Session) {
  const [view, setView] = useState<View>()
  const [connected, setConnected] = useState(false)
  const [clockOffset, setClockOffset] = useState(0)
  const [seekAck, setSeekAck] = useState<SeekAck>()
  const [chatFeed, setChatFeed] = useState<ChatFeed>()
  const [chatAck, setChatAck] = useState<ChatAck>()
  // Signaling is an ordered event stream. A React state slot loses frames when renders batch.
  const voiceSignal = useRef<VoiceHandler | null>(null)
  const [voiceAck, setVoiceAck] = useState<VoiceAck>()
  const cameraSignal = useRef<CameraHandler | null>(null)
  const [cameraAck, setCameraAck] = useState<CameraAck>()
  const [systemBAck, setSystemBAck] = useState<{ id: string; accepted: boolean; error?: string }>()
  const chatSeq = useRef(0)
  const active = useRef<WebSocket | null>(null)
  const latest = useRef<View | undefined>(undefined)
  const sendPlayback = useCallback((command: PlaybackCommand) => {
    if (active.current?.readyState !== WebSocket.OPEN || latest.current?.status !== 'admitted') return false
    active.current.send(JSON.stringify(command))
    return true
  }, [])
  const sendChat = useCallback((text: string, requestId: string) => {
    if (active.current?.readyState !== WebSocket.OPEN || latest.current?.status !== 'admitted') return false
    active.current.send(JSON.stringify({ action: 'chat-send', text, requestId }))
    return true
  }, [])
  const sendVoiceState = useCallback((isActive: boolean, requestId?: string) => {
    if (active.current?.readyState !== WebSocket.OPEN || latest.current?.status !== 'admitted') return false
    active.current.send(JSON.stringify(requestId ? { action: 'voice-state', active: isActive, requestId } : { action: 'voice-state', active: isActive }))
    return true
  }, [])
  const sendVoiceSignal = useCallback((to: string, kind: VoiceSignal['kind'], role: VoiceRole, data?: unknown) => {
    if (active.current?.readyState !== WebSocket.OPEN || latest.current?.status !== 'admitted') return false
    active.current.send(JSON.stringify(data === undefined ? { action: 'voice-signal', to, kind, role } : { action: 'voice-signal', to, kind, role, data }))
    return true
  }, [])
  const sendCameraState = useCallback((isActive: boolean, requestId?: string) => {
    if (active.current?.readyState !== WebSocket.OPEN || latest.current?.status !== 'admitted') return false
    active.current.send(JSON.stringify(requestId ? { action: 'camera-state', active: isActive, requestId } : { action: 'camera-state', active: isActive }))
    return true
  }, [])
  const sendCameraSignal = useCallback((to: string, kind: CameraSignal['kind'], role: CameraRole, data?: unknown) => {
    if (active.current?.readyState !== WebSocket.OPEN || latest.current?.status !== 'admitted') return false
    active.current.send(JSON.stringify(data === undefined ? { action: 'camera-signal', to, kind, role } : { action: 'camera-signal', to, kind, role, data }))
    return true
  }, [])
  useEffect(() => {
    let stopped = false
    let socket: WebSocket
    let retry: number
    let probeTimer: number
    let initialized = false
    let delay = 500
    function connect() {
      socket = new WebSocket(buildWebSocketUrl(location.protocol, location.host, session.host || !session.remote ? '/api/live' : '/api/desktop/live'))
      const current = socket
      const calibrate = playbackClock()
      let probes = 0
      let sent = 0
      function probe() {
        if (stopped || active.current !== current || current.readyState !== WebSocket.OPEN) return
        sent = performance.now()
        current.send(JSON.stringify({ action: 'clock', requestId: String(++probes) }))
        probeTimer = window.setTimeout(probe, probes < 4 ? 350 : 15000)
      }
      socket.onopen = () => socket.send(JSON.stringify(session.host ? { host: true } : { token: session.token }))
      socket.onmessage = event => {
        if (stopped || current !== socket) return
        const message: View & {
          ack?: SeekAck
          clock?: string
          chatAck?: ChatAck
          chatHistory?: ChatMessage[]
          chatMessages?: ChatMessage[]
          voiceAck?: VoiceAck
          voiceSignal?: VoiceSignal
          cameraAck?: CameraAck
          cameraSignal?: CameraSignal
          systemBAck?: { id: string; accepted: boolean; error?: string }
        } = JSON.parse(event.data)
        if (message.clock) {
          if (message.clock === String(probes) && message.serverTime !== undefined) {
            const estimate = calibrate(sent, performance.now(), message.serverTime)
            if (estimate !== undefined) setClockOffset(estimate)
          }
          return
        }
        if (message.ack) { setSeekAck(message.ack); return }
        if (message.chatAck) { setChatAck(message.chatAck); return }
        if (message.voiceAck) { setVoiceAck(message.voiceAck); return }
        if (message.voiceSignal) {
          if (active.current === current && latest.current?.status === 'admitted') {
            voiceSignal.current?.(message.voiceSignal, latest.current)
          }
          return
        }
        if (message.cameraAck) { setCameraAck(message.cameraAck); return }
        if (message.systemBAck) { setSystemBAck(message.systemBAck); return }
        if (message.cameraSignal) {
          if (active.current === current && latest.current?.status === 'admitted') {
            cameraSignal.current?.(message.cameraSignal, latest.current)
          }
          return
        }
        if (message.chatHistory) {
          chatSeq.current += 1
          setChatFeed({ kind: 'history', messages: message.chatHistory, seq: chatSeq.current })
          return
        }
        if (message.chatMessages) {
          chatSeq.current += 1
          setChatFeed({ kind: 'live', messages: message.chatMessages, seq: chatSeq.current })
          return
        }
        const next = message
        if (!newerSnapshot(latest.current?.playback, next.playback)) return
        latest.current = next
        active.current = current
        if (next.status === 'admitted' && !probes) {
          // Bootstrap once for old hosts. Reconnect retains the previous estimate until measured.
          if (!initialized && next.serverTime !== undefined) setClockOffset(next.serverTime - performance.now())
          initialized = true
          probe()
        }
        setView(next)
        setConnected(true)
        delay = 500
        if (!['admitted', 'pending'].includes(next.status)) {
          stopped = true
          active.current = null
          if (!session.host) clearGuest()
        }
      }
      socket.onclose = () => {
        if (current !== socket) return
        clearTimeout(probeTimer)
        active.current = null
        if (stopped) return
        setConnected(false)
        retry = window.setTimeout(connect, delay)
        delay = Math.min(5000, delay * 2)
      }
    }
    connect()
    // Release the old socket promptly on reload and support back/forward cache.
    const pause = () => { clearTimeout(probeTimer); clearTimeout(retry); active.current = null; setConnected(false); socket.onclose = null; socket.close() }
    const resume = (event: PageTransitionEvent) => { if (event.persisted && !stopped) connect() }
    window.addEventListener('pagehide', pause)
    window.addEventListener('pageshow', resume)
    return () => {
      stopped = true
      clearTimeout(probeTimer)
      active.current = null
      latest.current = undefined
      window.removeEventListener('pagehide', pause)
      window.removeEventListener('pageshow', resume)
      clearTimeout(retry)
      socket.onmessage = socket.onopen = null
      socket.close()
    }
  }, [session])
  return { view, connected, clockOffset, sendPlayback, seekAck, chatFeed, chatAck, sendChat, voiceSignal, voiceAck, sendVoiceState, sendVoiceSignal, cameraSignal, cameraAck, sendCameraState, sendCameraSignal, systemBAck }
}
