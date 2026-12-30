export type UpdateState =
  | 'idle'
  | 'checking'
  | 'up-to-date'
  | 'update-available'
  | 'revoked'
  | 'offline'
  | 'unavailable'
  | 'no-releases'
  | 'invalid-policy'
  | 'unconfigured'

export type StageState =
  | 'none'
  | 'downloading'
  | 'verifying'
  | 'staged'
  | 'installing'
  | 'failed'
  | 'cancelled'

export type AuthenticodeInfo = {
  checked: boolean
  valid: boolean
  status: string
  subject?: string
}

export type InstallResultPayload = {
  ok: boolean
  expectedVersion?: string
  installedVersion?: string
  verifiedHealth?: boolean
  cancelled?: boolean
  exitCode?: number
  error?: string
  timestamp?: string
}

export type PairRequestView = {
  pairId: string
  peerName: string
  remoteIp: string
  appVersion: string
  platform: string
  arch: string
  verifyCode: string
  status: 'pending' | 'approved' | 'denied'
  expiresAt: string
}

export type LANPeerSummary = {
  address: string
  peerName?: string
  appVersion?: string
  policySequence: number
  packageId?: string
  cachedVersion?: string
  packageSizeBytes?: number
  verified: boolean
  available: boolean
  error?: string
}

export type UpdateStatusPayload = {
  state: UpdateState
  installed: {
    appVersion: string
    policySequence: number
    channel: string
    platform: string
    arch: string
    protocolVersion: string
    minCompatibleProtocol: string
    buildDate?: string
  }
  targetVersion?: string
  targetChannel?: string
  targetProtocol?: string
  source: 'none' | 'github' | 'lan' | 'cache'
  sourceLabel?: string
  assetName?: string
  assetSizeBytes?: number
  assetSha256?: string
  releaseNotes?: string
  policySequence: number
  policyExpiresAt?: string
  policyVerified: boolean
  fresh: boolean
  installedRevoked: boolean
  revocationReason?: string
  lastCheckedAt?: string
  error?: string
  installerEnabled: boolean
  mandatoryBlockEnabled: boolean
  roomGateNote: string
  cacheLocation?: string
  stageState?: StageState
  downloadedBytes?: number
  totalBytes?: number
  stagedVersion?: string
  stageError?: string
  authenticode?: AuthenticodeInfo
  requireAuthenticode?: boolean
  activeRoom?: boolean
  activeMovie?: boolean
  installAfterMovie?: boolean
  lastInstallResult?: InstallResultPayload
  cachedPackageCount?: number
  cachedPackageBytes?: number
  packageCacheLimitBytes?: number
  cachedPackageVersion?: string
  pendingPairRequests?: number
  lanPeers?: LANPeerSummary[]
  versionMismatch?: string
}

export function shouldShowUpdateBanner(status: UpdateStatusPayload | undefined, dismissedVersion: string): boolean {
  if (!status) return false
  if (status.state === 'revoked' || Boolean(status.versionMismatch)) return true
  if (status.state === 'update-available' && status.targetVersion && status.targetVersion !== dismissedVersion) {
    return true
  }
  return false
}

export function formatUpdateSize(bytes?: number): string {
  if (!bytes || bytes <= 0) return ''
  return `${(bytes / (1024 * 1024)).toFixed(bytes >= 10 * 1024 * 1024 ? 0 : 1)} MiB`
}

export function formatStageProgress(downloadedBytes?: number, totalBytes?: number): { percent: number; label: string } {
  const downloaded = Math.max(0, downloadedBytes ?? 0)
  const total = Math.max(0, totalBytes ?? 0)
  if (total <= 0) {
    return { percent: 0, label: formatUpdateSize(downloaded) || '0 MiB' }
  }
  const percent = Math.min(100, Math.round((downloaded / total) * 100))
  const dlLabel = formatUpdateSize(downloaded) || '0 MiB'
  const totalLabel = formatUpdateSize(total)
  return { percent, label: `${dlLabel} / ${totalLabel} (${percent}%)` }
}

export function formatSourceLabel(status: Pick<UpdateStatusPayload, 'source' | 'sourceLabel'>): string {
  if (status.sourceLabel) return status.sourceLabel
  if (status.source === 'lan') return 'LAN peer'
  if (status.source === 'github') return 'GitHub Releases'
  if (status.source === 'cache') return 'Cached verified policy'
  return 'Not checked'
}

export function describeUpdateActions(status: UpdateStatusPayload | undefined): {
  canStage: boolean
  canCancel: boolean
  canInstallNow: boolean
  deferForActiveRoom: boolean
  primaryLabel: string
} {
  if (!status) {
    return { canStage: false, canCancel: false, canInstallNow: false, deferForActiveRoom: false, primaryLabel: '' }
  }
  const hasActionable = (status.state === 'update-available' || status.state === 'revoked') && status.fresh
  const stage = status.stageState ?? 'none'
  const active = Boolean(status.activeRoom || status.activeMovie || status.installAfterMovie)
  if (stage === 'downloading' || stage === 'verifying') {
    return { canStage: false, canCancel: true, canInstallNow: false, deferForActiveRoom: active, primaryLabel: stage === 'verifying' ? 'Verifying…' : 'Downloading…' }
  }
  if (stage === 'installing') {
    return { canStage: false, canCancel: false, canInstallNow: false, deferForActiveRoom: active, primaryLabel: 'Installing…' }
  }
  if (stage === 'staged') {
    return {
      canStage: false,
      canCancel: false,
      canInstallNow: status.installerEnabled && !active,
      deferForActiveRoom: active,
      primaryLabel: active ? 'Install After Movie' : 'Install & Restart',
    }
  }
  return {
    canStage: hasActionable && status.installerEnabled,
    canCancel: false,
    canInstallNow: false,
    deferForActiveRoom: active,
    primaryLabel: stage === 'failed' ? 'Retry Download' : 'Update Now',
  }
}

export function describeUpdateState(status: UpdateStatusPayload): { headline: string; detail: string; tone: 'ok' | 'info' | 'warn' | 'error' } {
  const active = Boolean(status.activeRoom || status.activeMovie || status.installAfterMovie)
  switch (status.state) {
    case 'up-to-date':
      return {
        headline: `Up to date (v${status.installed.appVersion})`,
        detail: status.fresh ? 'Verified against fresh publisher-signed release policy.' : 'Using last-known verified policy.',
        tone: 'ok',
      }
    case 'update-available':
      if (active) {
        return {
          headline: 'Update available — Install After Movie',
          detail: status.stageState === 'staged'
            ? `v${status.stagedVersion || status.targetVersion} is verified and ready. Playback will not be interrupted.`
            : `v${status.targetVersion ?? '?'} is ready to download in the background without interrupting playback.`,
          tone: 'info',
        }
      }
      return {
        headline: `Update available: v${status.targetVersion ?? '?'}`,
        detail: status.fresh
          ? status.installerEnabled
            ? `Approved via ${status.sourceLabel || 'publisher-signed policy'}. Ready to download, verify, and install.`
            : `Approved via ${status.sourceLabel || 'publisher-signed policy'}. Updater helper is unavailable in this build.`
          : 'Known from cached verified policy (offline/stale). Reconnect before downloading.',
        tone: 'info',
      }
    case 'revoked':
      return {
        headline: active
          ? `Release v${status.installed.appVersion} revoked — Install After Movie`
          : `Release v${status.installed.appVersion} revoked`,
        detail: status.revocationReason || (status.targetVersion ? `Upgrade to approved v${status.targetVersion}.` : 'A newer forward-rollback release is required.'),
        tone: 'error',
      }
    case 'offline':
      return {
        headline: 'Offline — using local policy',
        detail: status.policyVerified
          ? 'Could not reach GitHub. Same-version offline rooms continue normally; freshness is not confirmed.'
          : 'Could not reach GitHub. Offline rooms continue normally.',
        tone: 'warn',
      }
    case 'no-releases':
      return {
        headline: 'No published releases yet',
        detail: 'GitHub has no approved stable VibeSync release with signed policy metadata yet.',
        tone: 'warn',
      }
    case 'invalid-policy':
      return {
        headline: 'Update metadata rejected',
        detail: status.error || 'Signature, expiration, or anti-rollback verification failed (fail-closed).',
        tone: 'error',
      }
    case 'unconfigured':
      return {
        headline: 'Signing key not configured',
        detail: 'This development build does not include a publisher release-signing public key yet.',
        tone: 'warn',
      }
    case 'unavailable':
      return {
        headline: 'Update check unavailable',
        detail: status.error || 'GitHub release metadata could not be checked right now.',
        tone: 'warn',
      }
    case 'checking':
      return { headline: 'Checking for updates…', detail: 'Nonblocking check in progress.', tone: 'info' }
    default:
      return { headline: `Installed v${status.installed.appVersion}`, detail: 'Ready to check when online.', tone: 'info' }
  }
}

export function shouldRenderDesktopUpdateUI(isDesktop: boolean): boolean {
  return isDesktop
}
