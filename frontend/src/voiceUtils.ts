export const MAX_PENDING_ICE = 64

export type VoiceRole = 'send' | 'recv'
export type VoiceSignalKind = 'offer' | 'answer' | 'ice' | 'hangup' | 'ready'

export type VoiceSignal = {
  from: string
  kind: VoiceSignalKind
  role?: VoiceRole
  data?: unknown
}

export type VoiceState = {
  enabled: boolean
  canSend: boolean
  canReceive: boolean
  overrides?: Record<string, boolean>
  receiveBlocked?: Record<string, boolean>
  active?: string[]
}

export type PeerLinkStatus = 'connecting' | 'connected' | 'disconnected' | 'failed' | 'closed'

export function toggleSelectiveSpeaker(selectedIds: string[], participantId: string): string[] {
  return selectedIds.includes(participantId)
    ? selectedIds.filter(id => id !== participantId)
    : [...selectedIds, participantId]
}

export function iceQueueKey(peerId: string, role: VoiceRole): string {
  return `${role}:${peerId}`
}

export function bufferPendingIce<T>(queue: Map<string, T[]>, key: string, candidate: T, max = MAX_PENDING_ICE): void {
  const list = queue.get(key)
  if (list) {
    if (list.length < max) list.push(candidate)
  } else {
    queue.set(key, [candidate])
  }
}

export function isValidSdpInit(data: unknown): data is RTCSessionDescriptionInit & { negotiation?: number } {
  if (!data || typeof data !== 'object') return false
  const obj = data as Record<string, unknown>
  return (obj.type === 'offer' || obj.type === 'answer') && typeof obj.sdp === 'string' && obj.sdp.length > 0 &&
    (obj.negotiation === undefined || Number.isSafeInteger(obj.negotiation))
}

export function isValidIceInit(data: unknown): data is RTCIceCandidateInit {
  if (!data || typeof data !== 'object') return false
  const obj = data as Record<string, unknown>
  return typeof obj.candidate === 'string'
}

/** Detect whether the browser honors programmatic HTMLMediaElement.volume (iOS Safari keeps it at 1). */
export function supportsMediaElementVolume(): boolean {
  if (typeof document === 'undefined') return true
  try {
    const el = document.createElement('audio')
    el.volume = 0.5
    return Math.abs(el.volume - 0.5) < 0.05
  } catch {
    return false
  }
}

export function isAudioOutputSelectionSupported(
  isSecureContext: boolean,
  hasSetSinkId: boolean,
  hasEnumerateDevices: boolean,
): boolean {
  return isSecureContext && hasSetSinkId && hasEnumerateDevices
}

export function resolveAudioOutputFallback(
  selectedDeviceId: string,
  availableOutputs: ReadonlyArray<{ deviceId: string }>,
): { deviceId: string; reverted: boolean; notice: string } {
  if (!selectedDeviceId) return { deviceId: '', reverted: false, notice: '' }
  if (availableOutputs.some(d => d.deviceId === selectedDeviceId)) {
    return { deviceId: selectedDeviceId, reverted: false, notice: '' }
  }
  return {
    deviceId: '',
    reverted: true,
    notice: 'Selected audio output unplugged — switched back to system default.',
  }
}

export function voiceErrorMessage(error: unknown, secureContext: boolean): string {
  if (!secureContext) {
    return 'Microphone capture requires HTTPS on LAN browsers. You can still listen and adjust participant volumes.'
  }
  const name = error instanceof DOMException || error instanceof Error ? error.name : ''
  switch (name) {
    case 'NotAllowedError':
    case 'PermissionDeniedError':
      return 'Microphone permission denied. Allow microphone access in browser or Windows settings to speak.'
    case 'NotFoundError':
    case 'DevicesNotFoundError':
      return 'No microphone detected on this device.'
    case 'NotReadableError':
    case 'TrackStartError':
      return 'Microphone is busy or unavailable in another app.'
    default:
      return error instanceof Error && error.message ? error.message : 'Could not start microphone.'
  }
}
