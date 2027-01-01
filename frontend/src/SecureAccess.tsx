import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { desktop, post } from './client'
import {
  describeSecureReadiness,
  SECURE_SETUP_STAGES,
  validateEmailDraft,
  validateHostnameDraft,
  validatePortDraft,
  validateZoneIdDraft,
  type CloudflareVerifyResult,
  type ConnectionMode,
  type SecureStatus,
  type SecureTestReport,
  type SyncARecordResult,
} from './secureUtils'
import './secure.css'

export const HELP_GUIDE_PATH = '/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf'

export function DomainGuideButton({ className }: { className?: string }) {
  const [openError, setOpenError] = useState('')
  const icon = (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
      <polyline points="14 2 14 8 20 8" />
      <line x1="8" y1="13" x2="16" y2="13" />
      <line x1="8" y1="17" x2="13" y2="17" />
    </svg>
  )
  const label = 'Domain & HTTPS Setup Guide (PDF)'
  if (desktop) {
    return <span className={'domain-guide-wrap' + (className ? ` ${className}` : '')}>
      <button
        type="button"
        className="domain-guide-btn"
        onClick={e => {
          e.preventDefault()
          e.stopPropagation()
          setOpenError('')
          const url = new URL(HELP_GUIDE_PATH, window.location.origin).href
          void post('desktop/open-browser', { url }).catch(err => {
            setOpenError(err instanceof Error ? err.message : 'Could not open the setup guide.')
          })
        }}
      >
        {icon}
        <span>{label}</span>
      </button>
      {openError && <small className="error" role="alert">{openError}</small>}
    </span>
  }
  return <span className={'domain-guide-wrap' + (className ? ` ${className}` : '')}>
    <a
      href={HELP_GUIDE_PATH}
      target="_blank"
      rel="noopener noreferrer"
      className="domain-guide-btn"
      onClick={e => e.stopPropagation()}
    >
      {icon}
      <span>{label}</span>
    </a>
  </span>
}

function HelpPopover({
  label,
  regionLabel,
  pinned,
  hovered,
  onPinnedChange,
  onHoveredChange,
  children,
}: {
  label: string
  regionLabel: string
  pinned: boolean
  hovered: boolean
  onPinnedChange: (next: boolean) => void
  onHoveredChange: (next: boolean) => void
  children: ReactNode
}) {
  const id = useId()
  const wrapRef = useRef<HTMLSpanElement>(null)
  const popRef = useRef<HTMLDivElement>(null)
  const leaveTimerRef = useRef<number | null>(null)
  const [focused, setFocused] = useState(false)
  const [offset, setOffset] = useState<{ left: number; flipUp: boolean }>({ left: 0, flipUp: false })
  const open = pinned || hovered || focused

  const cancelClose = useCallback(() => {
    if (leaveTimerRef.current !== null) {
      window.clearTimeout(leaveTimerRef.current)
      leaveTimerRef.current = null
    }
  }, [])

  const scheduleClose = useCallback(() => {
    cancelClose()
    leaveTimerRef.current = window.setTimeout(() => {
      leaveTimerRef.current = null
      onHoveredChange(false)
    }, 180)
  }, [cancelClose, onHoveredChange])

  useEffect(() => () => cancelClose(), [cancelClose])

  // Keep floating popover strictly inside the viewport without shifting layout flow.
  useLayoutEffect(() => {
    if (!open || !wrapRef.current || !popRef.current) return
    const updatePosition = () => {
      if (!wrapRef.current || !popRef.current) return
      const anchor = wrapRef.current.getBoundingClientRect()
      const pop = popRef.current.getBoundingClientRect()
      const pad = 12
      const desiredLeft = anchor.right - pop.width
      const minLeft = pad
      const maxLeft = Math.max(pad, window.innerWidth - pop.width - pad)
      const clampedScreenLeft = Math.min(maxLeft, Math.max(minLeft, desiredLeft))
      const relLeft = Math.round(clampedScreenLeft - anchor.left)
      const spaceBelow = window.innerHeight - anchor.bottom - pad
      const spaceAbove = anchor.top - pad
      const flipUp = spaceBelow < pop.height + 8 && spaceAbove > spaceBelow
      setOffset(prev => (prev.left === relLeft && prev.flipUp === flipUp ? prev : { left: relLeft, flipUp }))
    }
    updatePosition()
    window.addEventListener('resize', updatePosition)
    window.addEventListener('scroll', updatePosition, true)
    return () => {
      window.removeEventListener('resize', updatePosition)
      window.removeEventListener('scroll', updatePosition, true)
    }
  }, [open])

  // Dismiss on outside click or Escape (without closing parent dialog/fullscreen).
  useEffect(() => {
    if (!open) return
    const onPointerDown = (e: PointerEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        cancelClose()
        onHoveredChange(false)
        onPinnedChange(false)
        setFocused(false)
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        cancelClose()
        onHoveredChange(false)
        onPinnedChange(false)
        setFocused(false)
      }
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown, true)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown, true)
    }
  }, [open, cancelClose, onHoveredChange, onPinnedChange])

  return <span
    ref={wrapRef}
    className="help-wrap"
    onPointerEnter={e => {
      if (e.pointerType !== 'mouse') return
      cancelClose()
      onHoveredChange(true)
    }}
    onPointerLeave={e => {
      if (e.pointerType !== 'mouse') return
      scheduleClose()
    }}
    onBlur={e => {
      if (!wrapRef.current?.contains(e.relatedTarget as Node | null)) {
        setFocused(false)
      }
    }}
  >
    <button
      type="button"
      className="help-dot"
      aria-label={label}
      aria-expanded={open}
      aria-controls={id}
      onFocus={e => {
        if (e.currentTarget.matches(':focus-visible')) setFocused(true)
      }}
      onClick={e => {
        e.preventDefault()
        e.stopPropagation()
        cancelClose()
        onHoveredChange(false)
        setFocused(false)
        onPinnedChange(!pinned)
      }}
    >?</button>
    {open && <div
      ref={popRef}
      id={id}
      role="region"
      aria-label={regionLabel}
      className={'help-popover help-popover-floating' + (offset.flipUp ? ' flip-up' : '')}
      style={{ left: `${offset.left}px` }}
      onClick={e => e.stopPropagation()}
      onPointerDown={e => e.stopPropagation()}
    >
      {children}
    </div>}
  </span>
}

export function useSecureStatus(enabled: boolean) {
  const [status, setStatus] = useState<SecureStatus>()
  const [loading, setLoading] = useState(false)
  const refresh = useCallback(async () => {
    if (!enabled) return undefined
    setLoading(true)
    try {
      const res = await fetch('/api/secure/status', { cache: 'no-store' })
      if (!res.ok) return undefined
      const data = await res.json() as SecureStatus
      setStatus(data)
      return data
    } catch {
      return undefined
    } finally {
      setLoading(false)
    }
  }, [enabled])
  useEffect(() => {
    if (enabled) void refresh()
  }, [enabled, refresh])
  return { status, setStatus, loading, refresh }
}

export function ConnectionModePicker({
  value,
  onChange,
  secureStatus,
  onOpenSettings,
  disabled,
}: {
  value: ConnectionMode
  onChange: (mode: ConnectionMode) => void
  secureStatus?: SecureStatus
  onOpenSettings: () => void
  disabled?: boolean
}) {
  const [pinnedHelp, setPinnedHelp] = useState<ConnectionMode | null>(null)
  const [hoverHelp, setHoverHelp] = useState<ConnectionMode | null>(null)
  const secureReady = Boolean(secureStatus?.ready)

  return <div className="mode-picker" role="radiogroup" aria-label="Room connection mode">
    <p className="mode-picker-intro">
      In Offline LAN mode, mic and camera sharing work between VibeSync app users. Browser guests can watch and text chat, and need Secure HTTPS to enable mic or camera.
    </p>
    <div className={'mode-choice' + (value === 'offline-lan' ? ' selected' : '')}>
      <div className="mode-choice-row">
        <label className="mode-choice-label">
          <input type="radio" name="room-mode" value="offline-lan" checked={value === 'offline-lan'} disabled={disabled}
            onChange={() => onChange('offline-lan')} />
          <span>Offline LAN</span>
        </label>
        <HelpPopover
          label="Help for Offline LAN"
          regionLabel="Offline LAN help"
          pinned={pinnedHelp === 'offline-lan'}
          hovered={hoverHelp === 'offline-lan'}
          onPinnedChange={next => setPinnedHelp(next ? 'offline-lan' : (cur => (cur === 'offline-lan' ? null : cur)))}
          onHoveredChange={next => setHoverHelp(next ? 'offline-lan' : (cur => (cur === 'offline-lan' ? null : cur)))}
        >
          Watch movies and text chat together on the same Wi-Fi, even without internet. Mic and camera sharing work between VibeSync app users. Browser guests can watch and chat, but cannot turn on their mic or camera.
        </HelpPopover>
      </div>
    </div>

    <div className={'mode-choice' + (value === 'secure-https' ? ' selected' : '')}>
      <div className="mode-choice-row">
        <label className="mode-choice-label">
          <input type="radio" name="room-mode" value="secure-https" checked={value === 'secure-https'} disabled={disabled}
            onChange={() => onChange('secure-https')} />
          <span>Secure HTTPS</span>
        </label>
        <HelpPopover
          label="Help for Secure HTTPS"
          regionLabel="Secure HTTPS help"
          pinned={pinnedHelp === 'secure-https'}
          hovered={hoverHelp === 'secure-https'}
          onPinnedChange={next => setPinnedHelp(next ? 'secure-https' : (cur => (cur === 'secure-https' ? null : cur)))}
          onHoveredChange={next => setHoverHelp(next ? 'secure-https' : (cur => (cur === 'secure-https' ? null : cur)))}
        >
          Watch, chat, and use your mic and camera in supported browsers, including phones. Internet is normally needed to set up your domain and until everyone joins. After joining on the same Wi-Fi, movies, chat, and calls stay on your local network. Guests trying to join or rejoin after internet drops may need internet again, and network differences mean every device cannot be guaranteed offline.
        </HelpPopover>
      </div>
      <div className="mode-choice-guide">
        <DomainGuideButton />
      </div>
    </div>

    {value === 'secure-https' && !secureReady && <div className="mode-warning-box" role="status" data-testid="secure-not-ready">
      <span>{secureStatus?.lastError || 'Secure HTTPS is not set up or ready yet. You can still start an Offline LAN room right away.'}</span>
      <button type="button" onClick={onOpenSettings}>Open Secure Guest Access Settings</button>
    </div>}

    <p className="mode-internet-note">
      Secure HTTPS normally needs internet to set up your domain and help everyone join. After everyone connects on the same Wi-Fi, movies, chat, and calls use your local network only.
    </p>
  </div>
}

export function SecureGuestAccessSection({
  status,
  onStatusChange,
}: {
  status?: SecureStatus
  onStatusChange: (next: SecureStatus) => void
}) {
  const [hostname, setHostname] = useState(status?.hostname ?? '')
  const [zoneId, setZoneId] = useState(status?.cloudflareZoneId ?? '')
  const [email, setEmail] = useState(status?.acmeEmail ?? '')
  const [staging, setStaging] = useState(Boolean(status?.acmeStaging))
  const [port, setPort] = useState(String(status?.httpsPort ?? 8443))
  const [dnsRecordNote, setDnsRecordNote] = useState(status?.dnsRecordNote ?? '')
  const [certChainPem, setCertChainPem] = useState('')
  const [privateKeyPem, setPrivateKeyPem] = useState('')
  const [dnsToken, setDnsToken] = useState('')
  const [helpOpen, setHelpOpen] = useState(false)
  const [helpHover, setHelpHover] = useState(false)
  const [busy, setBusy] = useState(false)
  const [provisioning, setProvisioning] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [verifyResult, setVerifyResult] = useState<CloudflareVerifyResult>()
  const [targetLanIp, setTargetLanIp] = useState('')
  const [confirmPrivateLan, setConfirmPrivateLan] = useState(false)
  const [allowCreateARecord, setAllowCreateARecord] = useState(false)
  const [report, setReport] = useState<SecureTestReport>()

  // Backup / profile controls
  const [profileText, setProfileText] = useState('')
  const [profilePreview, setProfilePreview] = useState<{ hostname: string; httpsPort: number; providerMode: string; disclosure: string }>()
  const [backupPass, setBackupPass] = useState('')
  const [backupConfirm, setBackupConfirm] = useState(false)
  const [backupText, setBackupText] = useState('')
  const [backupPreview, setBackupPreview] = useState<{ hostname: string; httpsPort: number; hasPrivateKey: boolean; hasDnsToken: boolean; hasAcmeAccount?: boolean; kdf?: string; legacyKdf?: boolean; disclosure: string }>()

  useEffect(() => {
    if (!status) return
    setHostname(status.hostname || '')
    setZoneId(status.cloudflareZoneId || '')
    setEmail(status.acmeEmail || '')
    setStaging(Boolean(status.acmeStaging))
    setPort(String(status.httpsPort || 8443))
    setDnsRecordNote(status.dnsRecordNote || '')
  }, [status?.hostname, status?.cloudflareZoneId, status?.acmeEmail, status?.acmeStaging, status?.httpsPort, status?.dnsRecordNote]) // eslint-disable-line react-hooks/exhaustive-deps

  // Poll /api/secure/status while provisioning so live 6-stage progress updates smoothly.
  useEffect(() => {
    if (!provisioning) return
    const timer = window.setInterval(() => {
      void fetch('/api/secure/status', { cache: 'no-store' })
        .then(r => (r.ok ? r.json() as Promise<SecureStatus> : undefined))
        .then(next => { if (next) onStatusChange(next) })
        .catch(() => {})
    }, 700)
    return () => window.clearInterval(timer)
  }, [provisioning, onStatusChange])

  const badges = describeSecureReadiness(status)
  const tokenWarn = Boolean(status?.tokenInvalid || status?.renewal?.tokenInvalid)
  const currentStage = status?.setupProgress?.stage || ''
  const stageIdx = SECURE_SETUP_STAGES.findIndex(s => s.id === currentStage)
  const showProgress = provisioning || (currentStage && currentStage !== 'idle')

  async function verifyCloudflare() {
    setError(''); setNotice(''); setVerifyResult(undefined)
    const hErr = validateHostnameDraft(hostname)
    if (hErr) { setError(hErr); return }
    const zErr = validateZoneIdDraft(zoneId)
    if (zErr) { setError(zErr); return }
    if (!dnsToken.trim() && !status?.hasDnsToken) {
      setError('Enter a Cloudflare API token with DNS Edit permission for this zone.')
      return
    }
    setBusy(true)
    try {
      const res = await post<CloudflareVerifyResult>('secure/cloudflare/verify', {
        hostname: hostname.trim(),
        cloudflareZoneId: zoneId.trim(),
        dnsToken: dnsToken.trim(),
      }, 35_000)
      setVerifyResult(res)
      setNotice(res.message)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Cloudflare verification failed.')
    } finally {
      setBusy(false)
    }
  }

  useEffect(() => {
    const wifiIfaces = (status?.interfaces ?? []).filter(i => i.preferredWiFi)
    if (wifiIfaces.length === 1 && !targetLanIp) {
      setTargetLanIp(wifiIfaces[0].ip)
    } else if (targetLanIp && status?.interfaces && !status.interfaces.some(i => i.ip === targetLanIp)) {
      setTargetLanIp(wifiIfaces.length === 1 ? wifiIfaces[0].ip : '')
    }
  }, [status?.interfaces, targetLanIp])

  const dnsConflict = Boolean(verifyResult?.aRecord?.hasPublicIp || verifyResult?.aRecord?.hasCname || verifyResult?.aRecord?.hasAaaa || verifyResult?.aRecord?.multipleA)
  const dnsMissing = Boolean(verifyResult?.ok && verifyResult.aRecord && !verifyResult.aRecord.found)
  const autoSyncEnabled = status?.dnsSyncMode === 'cloudflare-private-lan'

  async function saveDnsSyncMode(nextMode: 'diagnostics-only' | 'cloudflare-private-lan') {
    setError(''); setNotice('')
    setBusy(true)
    try {
      const updated = await post<SecureStatus>('secure/config', {
        enabled: Boolean(status?.enabled),
        hostname: (hostname || status?.hostname || '').trim(),
        httpsPort: Number(port) || status?.httpsPort || 8443,
        providerMode: status?.providerMode || 'dns01-cloudflare',
        dnsRecordNote: dnsRecordNote.trim(),
        dnsSyncMode: nextMode,
      })
      onStatusChange(updated)
      setNotice(nextMode === 'cloudflare-private-lan'
        ? 'Automatic updates enabled for an existing single private-LAN A record only. Public, conflicting, and multi-adapter cases remain untouched.'
        : 'Automatic DNS updates disabled (diagnostics only).')
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not update DNS sync policy.')
    } finally {
      setBusy(false)
    }
  }

  async function syncDnsARecord() {
    setError(''); setNotice('')
    const hErr = validateHostnameDraft(hostname)
    if (hErr) { setError(hErr); return }
    const zErr = validateZoneIdDraft(zoneId)
    if (zErr) { setError(zErr); return }
    if (!dnsToken.trim() && !status?.hasDnsToken) {
      setError('Enter a Cloudflare API token with DNS Edit permission for this zone.')
      return
    }
    if (!confirmPrivateLan) {
      setError('Confirm that this dedicated hostname is for same-Wi-Fi LAN access only before updating its A record.')
      return
    }
    if (!targetLanIp) {
      setError('Select the active Wi-Fi or LAN IPv4 address for this PC before updating DNS.')
      return
    }
    if (dnsConflict) {
      setError('Refusing to overwrite a public or conflicting DNS record. Update Cloudflare DNS manually or use a dedicated LAN-only subdomain.')
      return
    }
    setBusy(true)
    try {
      const res = await post<SyncARecordResult>('secure/dns/sync', {
        targetIp: targetLanIp,
        hostname: hostname.trim(),
        cloudflareZoneId: zoneId.trim(),
        dnsToken: dnsToken.trim(),
        confirmPrivateLan: true,
        allowCreate: allowCreateARecord,
      }, 35_000)
      setNotice(res.message)
      setVerifyResult(prev => prev ? {
        ...prev,
        aRecord: { found: true, ips: [res.targetIp], proxied: false, hasPrivateIp: true },
        matchesLan: false,
        proxyWarning: undefined,
        dnsWarning: `Updated in Cloudflare to ${res.targetIp}. Propagation may take a minute — click Verify Cloudflare or Test Connection to confirm local resolution.`,
      } : prev)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not update the Cloudflare DNS A record.')
    } finally {
      setBusy(false)
    }
  }

  async function provisionHTTPS() {
    setError(''); setNotice(''); setVerifyResult(undefined)
    const hErr = validateHostnameDraft(hostname)
    if (hErr) { setError(hErr); return }
    const zErr = validateZoneIdDraft(zoneId)
    if (zErr) { setError(zErr); return }
    const eErr = validateEmailDraft(email)
    if (eErr) { setError(eErr); return }
    const portNum = Number(port)
    const pErr = validatePortDraft(portNum)
    if (pErr) { setError(pErr); return }
    if (!dnsToken.trim() && !status?.hasDnsToken) {
      setError('Enter a Cloudflare API token with DNS Edit permission for this zone.')
      return
    }
    setBusy(true)
    setProvisioning(true)
    try {
      const next = await post<SecureStatus>('secure/provision', {
        hostname: hostname.trim(),
        httpsPort: portNum,
        cloudflareZoneId: zoneId.trim(),
        dnsToken: dnsToken.trim(),
        acmeEmail: email.trim(),
        acmeStaging: staging,
      }, 240_000)
      onStatusChange(next)
      setDnsToken('')
      setNotice(staging ? 'Staging certificate issued and enabled (not trusted by browsers).' : 'Certificate issued and Secure HTTPS enabled.')
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Automatic Secure HTTPS setup failed.')
      try {
        const refreshed = await fetch('/api/secure/status', { cache: 'no-store' })
        if (refreshed.ok) onStatusChange(await refreshed.json() as SecureStatus)
      } catch {}
    } finally {
      setProvisioning(false)
      setBusy(false)
    }
  }

  async function saveManual(enableAfter: boolean) {
    setError(''); setNotice('')
    const hErr = hostname.trim() || enableAfter ? validateHostnameDraft(hostname) : null
    if (hErr) { setError(hErr); return }
    const portNum = Number(port)
    const pErr = validatePortDraft(portNum)
    if (pErr) { setError(pErr); return }
    setBusy(true)
    try {
      const next = await post<SecureStatus>('secure/config', {
        enabled: enableAfter,
        hostname: hostname.trim(),
        httpsPort: portNum,
        providerMode: 'manual',
        dnsRecordNote: dnsRecordNote.trim(),
        certChainPem,
        privateKeyPem,
        dnsToken,
      })
      onStatusChange(next)
      setCertChainPem('')
      setPrivateKeyPem('')
      setDnsToken('')
      setNotice(enableAfter ? 'Certificate imported and Secure HTTPS enabled.' : 'Saved locally. Offline LAN remains active.')
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save Secure Guest Access settings.')
    } finally {
      setBusy(false)
    }
  }

  async function toggle(enable: boolean) {
    setBusy(true); setError(''); setNotice('')
    try {
      const next = await post<SecureStatus>('secure/toggle', { enabled: enable })
      onStatusChange(next)
      setNotice(enable ? 'Secure HTTPS listener started.' : 'Reverted to Offline LAN. HTTP watching and chat remain active.')
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not change Secure HTTPS state.')
    } finally {
      setBusy(false)
    }
  }

  async function testConnection() {
    setBusy(true); setError(''); setNotice('')
    try {
      const res = await post<SecureTestReport>('secure/test', {}, 35_000)
      setReport(res)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Connection test failed.')
    } finally {
      setBusy(false)
    }
  }

  async function clearAll(clearSecrets: boolean) {
    if (clearSecrets && !window.confirm('Remove saved TLS certificate, private key, and DNS credentials from this PC? Offline LAN rooms will keep working.')) return
    setBusy(true); setError(''); setNotice('')
    try {
      const next = await post<SecureStatus>('secure/clear', { clearSecrets })
      onStatusChange(next)
      setReport(undefined)
      setCertChainPem(''); setPrivateKeyPem(''); setDnsToken('')
      setNotice(clearSecrets ? 'Removed saved HTTPS configuration and secrets. Offline LAN continues normally.' : 'Disabled Secure HTTPS. Offline LAN continues normally.')
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not clear settings.')
    } finally {
      setBusy(false)
    }
  }

  async function exportProfile() {
    setBusy(true); setError(''); setNotice('')
    try {
      const prof = await post<object>('secure/export-profile')
      setProfileText(JSON.stringify(prof, null, 2))
      setProfilePreview(undefined)
      setNotice('Shareable non-secret domain profile exported below.')
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not export profile.') }
    finally { setBusy(false) }
  }

  async function importProfile(apply: boolean) {
    setBusy(true); setError(''); setNotice('')
    try {
      const res = await post<{ profile: { hostname: string; httpsPort: number; providerMode: string; disclosure: string }; status: SecureStatus; applied: boolean }>('secure/import-profile', { profile: profileText, apply })
      if (apply) {
        onStatusChange(res.status)
        setProfilePreview(undefined)
        setNotice('Profile applied locally. Import your own certificate to enable HTTPS.')
      } else {
        setProfilePreview(res.profile)
      }
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not import profile.') }
    finally { setBusy(false) }
  }

  async function exportBackup() {
    setBusy(true); setError(''); setNotice('')
    try {
      const env = await post<object>('secure/export-backup', { passphrase: backupPass, confirmed: backupConfirm })
      setBackupText(JSON.stringify(env, null, 2))
      setBackupPreview(undefined)
      setNotice('Encrypted backup created below. Store it offline and never share it with guests.')
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not export encrypted backup.') }
    finally { setBusy(false) }
  }

  async function importBackup(apply: boolean) {
    setBusy(true); setError(''); setNotice('')
    try {
      const res = await post<{ preview: { hostname: string; httpsPort: number; hasPrivateKey: boolean; hasDnsToken: boolean; kdf?: string; legacyKdf?: boolean; disclosure: string }; status: SecureStatus; applied: boolean }>('secure/import-backup', { backup: backupText, passphrase: backupPass, apply })
      if (apply) {
        onStatusChange(res.status)
        setBackupPreview(undefined)
        setBackupPass('')
        setNotice('Encrypted backup restored safely with HTTPS disabled. Verify status before enabling.')
      } else {
        setBackupPreview(res.preview)
      }
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not decrypt or restore backup.') }
    finally { setBusy(false) }
  }

  return <div className="secure-panel" data-testid="secure-access-panel">
    <div className="secure-title-row">
      <h4>Secure Guest Access (Optional)</h4>
      <HelpPopover
        label="Help for Secure Guest Access storage and backups"
        regionLabel="Secure Guest Access storage help"
        pinned={helpOpen}
        hovered={helpHover}
        onPinnedChange={setHelpOpen}
        onHoveredChange={setHelpHover}
      >
        Settings are stored only on this PC ({status?.storagePath || 'local app data'}). Secrets use {status?.storageNote || 'OS-protected storage'} and never appear in logs or shareable profiles. Deleting app data removes them unless you keep an offline encrypted backup. Shareable profiles contain only hostname/port metadata and grant no DNS or certificate control.
      </HelpPopover>
    </div>
    <div className="secure-guide-row">
      <DomainGuideButton />
    </div>

    <div className="secure-requirements" aria-label="HTTPS requirements">
      <strong>Automatic Cloudflare DNS-01 + Let&apos;s Encrypt (LAN HTTPS)</strong>
      <small>
        Provides trusted HTTPS for <strong>same-Wi-Fi LAN access only</strong> (no public tunnel, router port forwarding, or public relay). Create a <strong>DNS only (gray cloud)</strong> A record pointing to your Windows Wi-Fi IP, and a scoped Cloudflare token limited to <strong>Zone &gt; DNS &gt; Edit</strong> for one zone (Zone Read is not required).
      </small>
    </div>

    <div className="secure-badges">
      <div className="secure-badge-row"><strong>Watch &amp; Chat</strong><span className="secure-badge-ok">{badges.watchChat}</span></div>
      <div className="secure-badge-row"><strong>Trusted HTTPS</strong><span className={status?.ready ? 'secure-badge-ok' : status?.configured ? 'secure-badge-warn' : 'secure-badge-muted'}>{badges.https}</span></div>
      <div className="secure-badge-row"><strong>Browser Mic / Camera</strong><span className={status?.browserMediaReady ? 'secure-badge-ok' : 'secure-badge-muted'}>{badges.browserMedia}</span></div>
    </div>

    {tokenWarn && <p className="error" role="alert" data-testid="secure-token-invalid">
      Cloudflare API token appears invalid or revoked. Enter a fresh DNS Edit token and click Verify Cloudflare to keep automatic renewals working.
    </p>}
    {status?.savedLocally && <span className="secure-saved-pill" role="status">Saved locally on this installation ({status.osProtected ? 'Windows DPAPI protected' : '0600 file protected'})</span>}
    {status?.conflict?.detected && <p className="error" role="alert" data-testid="secure-conflict">{status.conflict.message}</p>}
    {status?.interfaces && status.interfaces.length > 0 && (() => {
      const wifiIfaces = status.interfaces.filter(i => i.preferredWiFi)
      const otherIfaces = status.interfaces.filter(i => !i.preferredWiFi)
      return <div className="secure-lan-ips" data-testid="secure-lan-ips">
        {wifiIfaces.length > 0
          ? <div><strong>Wi-Fi IP (use for LAN DNS):</strong> {wifiIfaces.map(i => <span key={i.ip} className="secure-ip-chip">{i.name}: {i.ip}</span>)}</div>
          : <div><strong>No active Wi-Fi IP detected</strong> — check your network adapter before pointing DNS.</div>}
        {otherIfaces.length > 0 && <small className="settings-note">Other/virtual adapters (verify before using): {otherIfaces.map(i => `${i.name} (${i.ip})`).join(' · ')}</small>}
      </div>
    })()}
    {status?.renewal && (status.renewal.nextRenewalAt || status.renewal.lastResult || status.renewal.lastError) && (
      <div className="secure-renewal-box" data-testid="secure-renewal-note">
        {status.renewal.nextRenewalAt ? <div><strong>Next renewal check:</strong> {new Date(status.renewal.nextRenewalAt).toLocaleDateString()}</div> : null}
        {status.renewal.lastResult ? <div><strong>Last renewal result:</strong> {status.renewal.lastResult}</div> : null}
        {status.renewal.lastError ? <small className="settings-note">{status.renewal.lastError}</small> : null}
      </div>
    )}
    {error && <p className="error" role="alert">{error}</p>}
    {notice && <p className="settings-note" role="status">{notice}</p>}
    {verifyResult && (
      <div className={'secure-verify-box ' + (verifyResult.ok && !verifyResult.proxyWarning && !verifyResult.dnsWarning ? 'ok' : 'warn')} data-testid="secure-cf-verify">
        <div><strong>Cloudflare check:</strong> {verifyResult.ok ? 'Token & Zone verified' : 'Failed'}</div>
        {verifyResult.proxyWarning && <small>{verifyResult.proxyWarning}</small>}
        {verifyResult.dnsWarning && <small>{verifyResult.dnsWarning}</small>}
        {verifyResult.matchesLan && <small>DNS matches this PC&apos;s LAN IP ({verifyResult.resolvedIps.join(', ')}).</small>}
        {verifyResult.aRecord?.hasPublicIp && (
          <small>Public IP detected ({verifyResult.aRecord.ips?.join(', ')}) — VibeSync protects public/remote hostnames and will never overwrite them with a private LAN IP.</small>
        )}
        {!dnsConflict && (verifyResult.proxyWarning || verifyResult.dnsWarning || (verifyResult.ok && !verifyResult.matchesLan)) && (
          <div style={{ marginTop: 6, display: 'flex', flexDirection: 'column', gap: 6 }}>
            {(status?.interfaces?.length ?? 0) > 0 && (
              <label className="settings-note" style={{ display: 'flex', gap: 6, alignItems: 'center', flexWrap: 'wrap' }}>
                <span>Target LAN IP:</span>
                <select aria-label="Target LAN IP for DNS update" value={targetLanIp} onChange={e => setTargetLanIp(e.target.value)} style={{ width: 'auto' }}>
                  <option value="">Choose adapter…</option>
                  {(status?.interfaces ?? []).map(i => (
                    <option key={i.ip} value={i.ip}>{i.name}: {i.ip}{i.preferredWiFi ? ' (Wi-Fi)' : ' (other/virtual)'}</option>
                  ))}
                </select>
              </label>
            )}
            <label className="settings-note" style={{ display: 'flex', gap: 6, alignItems: 'flex-start' }}>
              <input type="checkbox" style={{ width: 'auto', marginTop: 2 }} checked={confirmPrivateLan} onChange={e => setConfirmPrivateLan(e.target.checked)} />
              <span>This dedicated hostname is for <strong>same-Wi-Fi LAN access only</strong> (not remote internet guests).</span>
            </label>
            {dnsMissing && (
              <label className="settings-note" style={{ display: 'flex', gap: 6, alignItems: 'flex-start' }}>
                <input type="checkbox" style={{ width: 'auto', marginTop: 2 }} checked={allowCreateARecord} onChange={e => setAllowCreateARecord(e.target.checked)} />
                <span>Create a new DNS-only (gray cloud) A record because none exists yet.</span>
              </label>
            )}
            <button type="button" data-testid="secure-sync-dns" disabled={busy || !confirmPrivateLan || !targetLanIp || (dnsMissing && !allowCreateARecord)} onClick={() => void syncDnsARecord()}>
              Update DNS A record to LAN IP
            </button>
          </div>
        )}
      </div>
    )}

    <div className="secure-form">
      <label>Hostname (FQDN)
        <input aria-label="Secure hostname" placeholder="watch.example.com" value={hostname} onChange={e => setHostname(e.target.value)} />
      </label>
      <label>Cloudflare Zone ID
        <input aria-label="Cloudflare Zone ID" placeholder="32-character Zone ID from Cloudflare Overview" value={zoneId} onChange={e => setZoneId(e.target.value)} />
        <small className="secure-field-help">Used directly with <code>/zones/&#123;zone_id&#125;/dns_records</code> so Zone Read permission is not required.</small>
      </label>
      <label>Cloudflare API token (write-only){status?.hasDnsToken ? ' — saved securely' : ''}
        <input aria-label="Cloudflare API token" type="password" autoComplete="off" placeholder="DNS Edit token scoped to this zone (never shown back)" value={dnsToken} onChange={e => setDnsToken(e.target.value)} />
        <small className="secure-field-help">Stored locally with OS protection ({status?.osProtected ? 'Windows DPAPI' : '0600'}). Never sent to guests or logs.</small>
      </label>
      <label>ACME contact email (optional)
        <input aria-label="ACME contact email" type="email" placeholder="you@example.com (expiry notices from Let's Encrypt)" value={email} onChange={e => setEmail(e.target.value)} />
      </label>
      <label className="settings-note" style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
        <input type="checkbox" style={{ width: 'auto' }} checked={staging} onChange={e => setStaging(e.target.checked)} />
        <span>Use Let&apos;s Encrypt staging (testing only — not browser-trusted)</span>
      </label>
    </div>

    {showProgress && <ol className="secure-progress" data-testid="secure-setup-progress" aria-live="polite">
      {SECURE_SETUP_STAGES.map((st, idx) => {
        const state = currentStage === 'done'
          ? 'done'
          : currentStage === 'failed'
            ? (idx < Math.max(stageIdx, 0) ? 'done' : idx === stageIdx ? 'fail' : 'pending')
            : stageIdx > idx
              ? 'done'
              : stageIdx === idx
                ? 'active'
                : 'pending'
        return <li key={st.id} className={`secure-progress-step ${state}`}>
          <span className="secure-step-dot" aria-hidden="true">{state === 'done' ? '✓' : state === 'fail' ? '!' : state === 'active' ? '●' : '○'}</span>
          <span>{st.label}</span>
        </li>
      })}
    </ol>}

    {status?.dnsDiagnostics && status.dnsDiagnostics.checks.length > 0 && (
      <details className="secure-dns-diag" data-testid="secure-dns-diagnostics">
        <summary>DNS check details ({status.dnsDiagnostics.elapsedMs} ms) — {status.dnsDiagnostics.summary}</summary>
        <ul className="secure-checks">
          {status.dnsDiagnostics.checks.map((c, i) => (
            <li key={`${c.role}-${c.resolver}-${i}`} className={'secure-check ' + (c.ok ? 'ok' : 'fail')}>
              <div className="secure-check-head">
                <span>{c.role} · {c.resolver} ({c.family})</span>
                <span>{c.ok ? 'ok' : 'wait'} · {c.elapsedMs} ms</span>
              </div>
              <small>{c.detail}</small>
            </li>
          ))}
        </ul>
      </details>
    )}

    <div className="secure-actions">
      <button type="button" disabled={busy} onClick={() => void verifyCloudflare()}>Verify Cloudflare</button>
      {status?.providerMode === 'dns01-cloudflare' && status?.hasDnsToken && Boolean(zoneId.trim()) && (
        <label className="settings-note" style={{ display: 'flex', gap: 6, alignItems: 'center', width: '100%' }}>
          <input type="checkbox" style={{ width: 'auto' }} checked={autoSyncEnabled} disabled={busy} onChange={e => void saveDnsSyncMode(e.target.checked ? 'cloudflare-private-lan' : 'diagnostics-only')} />
          <span>Auto-update single private-LAN A record on IP change (off by default; never overwrites public/conflicting DNS)</span>
        </label>
      )}
      {status?.dnsSyncNote && <small className="settings-note" data-testid="secure-dns-sync-note">{status.dnsSyncNote}</small>}
      <button type="button" className="primary" disabled={busy} onClick={() => void provisionHTTPS()}>
        {provisioning ? 'Enabling Secure HTTPS…' : 'Enable Secure HTTPS'}
      </button>
      {status?.listenerRunning && <button type="button" disabled={busy} onClick={() => void toggle(false)}>Disable HTTPS</button>}
      {!status?.listenerRunning && status?.configured && status?.hasCertificate && <button type="button" disabled={busy} onClick={() => void toggle(true)}>Start HTTPS</button>}
      <button type="button" disabled={busy} onClick={() => void testConnection()}>Test Connection</button>
      {status?.configured && <button type="button" disabled={busy} onClick={() => {
        setBusy(true); setError(''); setNotice('')
        void post<SecureStatus>('secure/renew', {}, 240_000)
          .then(next => { onStatusChange(next); setNotice('Certificate renewed and reloaded safely.') })
          .catch(err => setError(err instanceof Error ? err.message : 'Renewal unavailable; existing certificate retained.'))
          .finally(() => setBusy(false))
      }}>Check / Renew Cert</button>}
      {(status?.configured || status?.hasCertificate || status?.hasDnsToken) && (
        <button type="button" className="leave" disabled={busy} onClick={() => void clearAll(true)}>Remove credentials</button>
      )}
    </div>

    <details className="secure-advanced-pem" data-testid="secure-advanced-manual">
      <summary>Advanced &gt; Import Existing Certificate</summary>
      <div className="secure-form" style={{ marginTop: 8 }}>
        <label>HTTPS port
          <input aria-label="HTTPS port" type="number" min={1024} max={65535} value={port} onChange={e => setPort(e.target.value)} />
        </label>
        <label>DNS note (optional)
          <input aria-label="DNS record note" placeholder="A record pointing to host private LAN IP" maxLength={240} value={dnsRecordNote} onChange={e => setDnsRecordNote(e.target.value)} />
          <small className="secure-field-help">Informational only — does not create or update actual DNS records.</small>
        </label>
        <label>Certificate chain (PEM, write-only){status?.hasCertificate ? ' — saved' : ''}
          <textarea aria-label="Certificate chain PEM" placeholder="Paste fullchain.cer / fullchain.pem (never shown back after save)" value={certChainPem} onChange={e => setCertChainPem(e.target.value)} />
          <small className="secure-field-help">Paste the PEM full certificate chain issued for your hostname (e.g. <code>fullchain.cer</code> — public certificate chain).</small>
        </label>
        <label>Private key (PEM, write-only){status?.hasPrivateKey ? ' — saved securely' : ''}
          <textarea aria-label="Private key PEM" placeholder="Paste cert.key / privkey.pem (stored via OS protection, never logged)" value={privateKeyPem} onChange={e => setPrivateKeyPem(e.target.value)} />
          <small className="secure-field-help">Paste the matching PEM private key (e.g. <code>cert.key</code> — secret key). It is stored locally using OS protection and must never be shared.</small>
        </label>
        <div className="secure-actions">
          <button type="button" disabled={busy} onClick={() => void saveManual(false)}>Save locally</button>
          <button type="button" disabled={busy} onClick={() => void saveManual(true)}>Save &amp; enable HTTPS</button>
        </div>
      </div>
    </details>

    {report && <div data-testid="secure-test-report">
      <p className="settings-note">{report.summary}</p>
      <ul className="secure-checks">
        {report.checks.map(c => (
          <li key={c.id} className={'secure-check ' + (c.ok ? 'ok' : 'fail')}>
            <div className="secure-check-head"><span>{c.label}</span><span>{c.status}</span></div>
            <small>{c.detail}</small>
          </li>
        ))}
      </ul>
    </div>}

    <div className="secure-backup-box">
      <h5>Shareable Domain Profile (no secrets)</h5>
      <div className="secure-actions">
        <button type="button" disabled={busy} onClick={() => void exportProfile()}>Export Shareable Profile</button>
        <button type="button" disabled={busy || !profileText.trim()} onClick={() => void importProfile(false)}>Preview Import</button>
        {profilePreview && <button type="button" className="primary" disabled={busy} onClick={() => void importProfile(true)}>Confirm Apply Profile</button>}
      </div>
      <textarea aria-label="Shareable profile JSON" placeholder="Exported or pasted public domain profile JSON" value={profileText} onChange={e => { setProfileText(e.target.value); setProfilePreview(undefined) }} />
      {profilePreview && <p className="help-popover" role="note">Preview: {profilePreview.hostname || '(empty)'}:{profilePreview.httpsPort} ({profilePreview.providerMode}). {profilePreview.disclosure}</p>}
    </div>

    <div className="secure-backup-box">
      <h5>Encrypted Full Backup (Argon2id, secrets opt-in)</h5>
      <label className="settings-note" style={{ display: 'flex', gap: 6, alignItems: 'flex-start' }}>
        <input type="checkbox" checked={backupConfirm} onChange={e => setBackupConfirm(e.target.checked)} />
        <span>I understand this encrypted backup may grant DNS or certificate control. I will store it offline and never share it with guests.</span>
      </label>
      <input type="password" aria-label="Backup passphrase" placeholder="Passphrase (at least 12 characters)" value={backupPass} onChange={e => setBackupPass(e.target.value)} />
      <div className="secure-actions">
        <button type="button" disabled={busy} onClick={() => void exportBackup()}>Export Encrypted Backup</button>
        <button type="button" disabled={busy || !backupText.trim()} onClick={() => void importBackup(false)}>Preview Restore</button>
        {backupPreview && <button type="button" className="primary" disabled={busy} onClick={() => void importBackup(true)}>Confirm Restore</button>}
      </div>
      <textarea aria-label="Encrypted backup JSON" placeholder="Exported or pasted encrypted backup JSON" value={backupText} onChange={e => { setBackupText(e.target.value); setBackupPreview(undefined) }} />
      {backupPreview && <p className="help-popover" role="note">Restore preview: {backupPreview.hostname}:{backupPreview.httpsPort} · KDF: {backupPreview.kdf || 'argon2id'}{backupPreview.legacyKdf ? ' (legacy — re-export as Argon2id)' : ''} · Key: {backupPreview.hasPrivateKey ? 'yes' : 'no'} · DNS token: {backupPreview.hasDnsToken ? 'yes' : 'no'}. {backupPreview.disclosure}</p>}
    </div>
    <p className="settings-note">Direct LAN P2P WebRTC does not replace a trusted media relay/SFU for cryptographic revocation against malicious modified clients. Never disable browser TLS warnings or silently install root CAs on guest devices.</p>
  </div>
}

export function SecureSettingsModal({
  status,
  onStatusChange,
  onClose,
}: {
  status?: SecureStatus
  onStatusChange: (next: SecureStatus) => void
  onClose: () => void
}) {
  return <div className="secure-modal-backdrop" role="dialog" aria-modal="true" aria-label="Secure Guest Access Settings" onClick={onClose}>
    <div className="secure-modal" onClick={e => e.stopPropagation()}>
      <div className="settings-heading">
        <h2>Advanced · Secure Guest Access</h2>
        <button type="button" aria-label="Close secure settings" onClick={onClose}>×</button>
      </div>
      <div className="secure-modal-body">
        <SecureGuestAccessSection status={status} onStatusChange={onStatusChange} />
      </div>
    </div>
  </div>
}
