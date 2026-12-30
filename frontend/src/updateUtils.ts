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
}

export function shouldShowUpdateBanner(status: UpdateStatusPayload | undefined, dismissedVersion: string): boolean {
  if (!status) return false
  if (status.state === 'revoked') return true
  if (status.state === 'update-available' && status.targetVersion && status.targetVersion !== dismissedVersion) {
    return true
  }
  return false
}

export function formatUpdateSize(bytes?: number): string {
  if (!bytes || bytes <= 0) return ''
  return `${(bytes / (1024 * 1024)).toFixed(bytes >= 10 * 1024 * 1024 ? 0 : 1)} MiB`
}

export function describeUpdateState(status: UpdateStatusPayload): { headline: string; detail: string; tone: 'ok' | 'info' | 'warn' | 'error' } {
  switch (status.state) {
    case 'up-to-date':
      return {
        headline: `Up to date (v${status.installed.appVersion})`,
        detail: status.fresh ? 'Verified against fresh publisher-signed release policy.' : 'Using last-known verified policy.',
        tone: 'ok',
      }
    case 'update-available':
      return {
        headline: `Update available: v${status.targetVersion ?? '?'}`,
        detail: status.fresh
          ? `Approved via ${status.sourceLabel || 'publisher-signed policy'}. Installation is disabled during Phase 1.`
          : 'Known from cached verified policy (offline/stale).',
        tone: 'info',
      }
    case 'revoked':
      return {
        headline: `Release v${status.installed.appVersion} revoked`,
        detail: status.revocationReason || (status.targetVersion ? `Upgrade to approved v${status.targetVersion} when installer support is enabled.` : 'A newer forward-rollback release is required.'),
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
