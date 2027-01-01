export type ConnectionMode = 'offline-lan' | 'secure-https'

export type CertReport = {
  present: boolean
  keyMatches: boolean
  hostnameMatches: boolean
  selfSigned: boolean
  trusted: boolean
  expired: boolean
  notYetValid: boolean
  expiringSoon: boolean
  daysUntilExpiry: number
  subject?: string
  issuer?: string
  dnsNames?: string[]
  notBefore?: number
  notAfter?: number
  error?: string
}

export type SecureStatus = {
  configured: boolean
  enabled: boolean
  listenerRunning: boolean
  ready: boolean
  browserMediaReady: boolean
  hostname: string
  httpsPort: number
  providerMode: 'manual' | 'dns01-cloudflare'
  certSource: string
  dnsRecordNote?: string
  dnsSyncMode?: 'diagnostics-only' | 'cloudflare-private-lan'
  dnsSyncNote?: string
  cloudflareZoneId?: string
  acmeEmail?: string
  acmeStaging?: boolean
  hasAcmeAccount?: boolean
  tokenInvalid?: boolean
  setupProgress?: {
    busy: boolean
    stage?: string
    message?: string
  }
  dnsDiagnostics?: {
    fqdn?: string
    elapsedMs: number
    summary: string
    checkedAt: number
    checks: {
      resolver: string
      family: string
      role: string
      ok: boolean
      elapsedMs: number
      detail: string
    }[]
  }
  hasCertificate: boolean
  hasPrivateKey: boolean
  hasDnsToken: boolean
  osProtected: boolean
  storageNote: string
  storagePath: string
  savedLocally: boolean
  lastUpdatedAt: number
  httpsAddresses: string[]
  interfaces?: { name: string; ip: string; preferredWiFi: boolean }[]
  certificate?: CertReport
  renewal?: {
    automatedAvailable: boolean
    renewalDue: boolean
    nextRenewalAt?: number
    lastRenewedAt?: number
    lastAttemptAt?: number
    lastResult?: string
    lastError?: string
    tokenInvalid?: boolean
    backoffUntil?: number
    manualSteps: string
  }
  conflict?: {
    detected: boolean
    peerAddresses?: string[]
    checkedAt?: number
    message?: string
  }
  lastError?: string
  offlineNote: string
}

export type SecureConnectionCheck = {
  id: string
  label: string
  ok: boolean
  status: string
  detail: string
}

export type SecureTestReport = {
  ready: boolean
  browserMediaReady: boolean
  resolvedIps: string[]
  expectedLanIps: string[]
  certificate?: CertReport
  checks: SecureConnectionCheck[]
  checkedAt: number
  summary: string
}

export function buildWebSocketUrl(protocol: string, host: string, path: string): string {
  const wsProto = protocol === 'https:' ? 'wss:' : 'ws:'
  const normalizedPath = path.startsWith('/') ? path : `/${path}`
  return `${wsProto}//${host}${normalizedPath}`
}

export function isGuestCaptureSupported(isSecureContext: boolean, hasGetUserMedia: boolean): boolean {
  return Boolean(isSecureContext && hasGetUserMedia)
}

export function validateHostnameDraft(raw: string): string | null {
  const host = raw.trim().toLowerCase().replace(/\.$/, '')
  if (!host) return 'Enter a domain or subdomain such as watch.example.com.'
  if (host.length > 253 || /[\s/:?#@\\*]/.test(host)) {
    return 'Enter only the hostname, without http://, port, path, or wildcard.'
  }
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(host) || host.includes(':')) {
    return 'Enter a domain name, not an IP address.'
  }
  if (host === 'localhost' || host.endsWith('.localhost') || host.endsWith('.local') || !host.includes('.')) {
    return 'Enter a real domain or subdomain (not localhost or .local).'
  }
  const labels = host.split('.')
  for (const label of labels) {
    if (!label || label.length > 63 || label.startsWith('-') || label.endsWith('-') || !/^[a-z0-9-]+$/.test(label)) {
      return 'Use only letters, numbers, dots, and hyphens in the hostname.'
    }
  }
  const tld = labels[labels.length - 1]
  if (tld.length < 2 || /^\d+$/.test(tld)) {
    return 'Domain must end with a valid top-level name.'
  }
  return null
}

export type CloudflareVerifyResult = {
  ok: boolean
  message: string
  tokenInvalid?: boolean
  aRecord?: {
    found: boolean
    ips?: string[]
    proxied?: boolean
    hasPublicIp?: boolean
    hasPrivateIp?: boolean
    hasCname?: boolean
    hasAaaa?: boolean
    multipleA?: boolean
  }
  resolvedIps: string[]
  expectedLanIps: string[]
  matchesLan: boolean
  proxyWarning?: string
  dnsWarning?: string
}

export type SyncARecordResult = {
  ok: boolean
  action: 'unchanged' | 'updated' | 'created' | 'skipped'
  hostname: string
  targetIp: string
  previousIps?: string[]
  expectedLanIps: string[]
  message: string
  tokenInvalid?: boolean
}

export function validateZoneIdDraft(raw: string): string | null {
  const z = raw.trim().toLowerCase()
  if (!/^[a-f0-9]{32}$/.test(z)) {
    return 'Enter a valid 32-character Cloudflare Zone ID (hexadecimal letters and digits).'
  }
  return null
}

export function validateEmailDraft(raw: string): string | null {
  const e = raw.trim()
  if (!e) return null
  if (e.length > 254 || !/^[^\s@<>'"]+@[^\s@<>'"]+\.[^\s@<>'"]+$/.test(e)) {
    return 'Enter a valid contact email address or leave it blank.'
  }
  return null
}

export const SECURE_SETUP_STAGES = [
  { id: 'verifying-cloudflare', label: 'Verifying Cloudflare access' },
  { id: 'creating-challenge', label: 'Creating DNS challenge' },
  { id: 'waiting-propagation', label: 'Waiting for DNS propagation' },
  { id: 'requesting-certificate', label: 'Requesting certificate' },
  { id: 'validating-certificate', label: 'Validating certificate' },
  { id: 'enabling-https', label: 'Enabling HTTPS' },
] as const

export function validatePortDraft(port: number): string | null {
  if (!Number.isInteger(port) || port < 1024 || port > 65535) {
    return 'HTTPS port must be a whole number between 1024 and 65535.'
  }
  return null
}

export function preferredInviteLinks(
  httpAddresses: string[],
  secureAddresses: string[] | undefined,
  code: string,
  mode: ConnectionMode = 'offline-lan',
): { primary: string[]; fallback: string[] } {
  const suffix = `/#join=${code}`
  const httpLinks = (httpAddresses ?? []).map(a => `${a}${suffix}`)
  const httpsLinks = (secureAddresses ?? []).filter(a => a.startsWith('https://')).map(a => `${a}${suffix}`)
  if (mode === 'secure-https' && httpsLinks.length > 0) {
    return { primary: httpsLinks, fallback: httpLinks }
  }
  if (httpsLinks.length > 0) {
    return { primary: httpsLinks, fallback: httpLinks }
  }
  return { primary: httpLinks, fallback: [] }
}

export function describeSecureReadiness(status: Pick<SecureStatus, 'ready' | 'browserMediaReady' | 'enabled' | 'configured' | 'certificate'> | undefined): {
  watchChat: string
  https: string
  browserMedia: string
} {
  if (!status) {
    return {
      watchChat: 'Ready (Offline LAN)',
      https: 'Checking…',
      browserMedia: 'Unavailable on HTTP LAN',
    }
  }
  let https = 'Not configured'
  if (status.ready) {
    https = status.certificate?.expiringSoon ? `Trusted (expires in ${status.certificate.daysUntilExpiry}d)` : 'Trusted & running'
  } else if (status.certificate?.expired) {
    https = 'Certificate expired'
  } else if (status.certificate?.selfSigned) {
    https = 'Untrusted (self-signed)'
  } else if (status.configured && !status.enabled) {
    https = 'Saved (disabled)'
  } else if (status.configured) {
    https = 'Not ready'
  }
  return {
    watchChat: 'Ready (Offline LAN)',
    https,
    browserMedia: status.browserMediaReady ? 'Available (with consent)' : 'Unavailable until trusted HTTPS',
  }
}
