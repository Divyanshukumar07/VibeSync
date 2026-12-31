export const MAX_CAMERA_PENDING_ICE = 64

export type CameraRole = 'send' | 'recv'
export type CameraSignalKind = 'offer' | 'answer' | 'ice' | 'hangup' | 'ready'

export type CameraSignal = {
  from: string
  kind: CameraSignalKind
  role?: CameraRole
  data?: unknown
}

export type CameraState = {
  enabled: boolean
  canSend: boolean
  canReceive: boolean
  overrides?: Record<string, boolean>
  receiveBlocked?: Record<string, boolean>
  active?: string[]
}

export type CameraPeerLinkStatus = 'connecting' | 'connected' | 'disconnected' | 'failed' | 'closed'

export function cameraIceQueueKey(peerId: string, role: CameraRole): string {
  return `cam:${role}:${peerId}`
}

export function isValidCameraSdpInit(data: unknown): data is RTCSessionDescriptionInit & { negotiation?: number } {
  if (!data || typeof data !== 'object') return false
  const obj = data as Record<string, unknown>
  return (obj.type === 'offer' || obj.type === 'answer') && typeof obj.sdp === 'string' && obj.sdp.length > 0 &&
    (obj.negotiation === undefined || Number.isSafeInteger(obj.negotiation))
}

export function isValidCameraIceInit(data: unknown): data is RTCIceCandidateInit {
  if (!data || typeof data !== 'object') return false
  const obj = data as Record<string, unknown>
  return typeof obj.candidate === 'string'
}

export function cameraErrorMessage(error: unknown, secureContext: boolean): string {
  if (!secureContext) {
    return 'Camera capture requires HTTPS on LAN browsers (planned for Stage 3B.2). Browser viewing and text chat continue normally.'
  }
  const name = error instanceof DOMException || error instanceof Error ? error.name : ''
  switch (name) {
    case 'NotAllowedError':
    case 'PermissionDeniedError':
      return 'Camera permission denied. Allow camera access in browser or Windows privacy settings to share video.'
    case 'NotFoundError':
    case 'DevicesNotFoundError':
      return 'No camera detected on this device.'
    case 'NotReadableError':
    case 'TrackStartError':
      return 'Camera is busy or unavailable in another app.'
    case 'OverconstrainedError':
      return 'Selected camera does not support the requested video settings.'
    default:
      return error instanceof Error && error.message ? error.message : 'Could not start camera.'
  }
}
