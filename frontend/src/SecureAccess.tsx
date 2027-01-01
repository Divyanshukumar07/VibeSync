import { useCallback, useEffect, useState } from 'react'
import { post } from './client'
import {
  describeSecureReadiness,
  validateHostnameDraft,
  validatePortDraft,
  type ConnectionMode,
  type SecureStatus,
  type SecureTestReport,
} from './secureUtils'
import './secure.css'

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
  const helpVisible = (mode: ConnectionMode) => pinnedHelp === mode || hoverHelp === mode
  const toggleHelp = (mode: ConnectionMode) => {
    setHoverHelp(null)
    setPinnedHelp(cur => (cur === mode ? null : mode))
  }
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
        <button
          type="button"
          className="help-dot"
          aria-label="Help for Offline LAN"
          aria-expanded={helpVisible('offline-lan')}
          title="Watch movies and text chat on the same Wi-Fi without internet or setup."
          onPointerEnter={e => { if (e.pointerType === 'mouse') setHoverHelp('offline-lan') }}
          onPointerLeave={e => { if (e.pointerType === 'mouse') setHoverHelp(cur => (cur === 'offline-lan' ? null : cur)) }}
          onKeyUp={e => { if (e.key === 'Tab') setHoverHelp('offline-lan') }}
          onBlur={() => setHoverHelp(cur => (cur === 'offline-lan' ? null : cur))}
          onClick={e => { e.preventDefault(); e.stopPropagation(); toggleHelp('offline-lan') }}
        >?</button>
      </div>
      {helpVisible('offline-lan') && <p className="help-popover" role="note">
        Watch movies and text chat together on the same Wi-Fi, even without internet. Mic and camera sharing work between VibeSync app users. Browser guests can watch and chat, but cannot turn on their mic or camera.
      </p>}
    </div>

    <div className={'mode-choice' + (value === 'secure-https' ? ' selected' : '')}>
      <div className="mode-choice-row">
        <label className="mode-choice-label">
          <input type="radio" name="room-mode" value="secure-https" checked={value === 'secure-https'} disabled={disabled}
            onChange={() => onChange('secure-https')} />
          <span>Secure HTTPS</span>
        </label>
        <button
          type="button"
          className="help-dot"
          aria-label="Help for Secure HTTPS"
          aria-expanded={helpVisible('secure-https')}
          title="Allows mic and camera in supported browsers, including phones, when a trusted domain is ready."
          onPointerEnter={e => { if (e.pointerType === 'mouse') setHoverHelp('secure-https') }}
          onPointerLeave={e => { if (e.pointerType === 'mouse') setHoverHelp(cur => (cur === 'secure-https' ? null : cur)) }}
          onKeyUp={e => { if (e.key === 'Tab') setHoverHelp('secure-https') }}
          onBlur={() => setHoverHelp(cur => (cur === 'secure-https' ? null : cur))}
          onClick={e => { e.preventDefault(); e.stopPropagation(); toggleHelp('secure-https') }}
        >?</button>
      </div>
      {helpVisible('secure-https') && <p className="help-popover" role="note">
        Watch, chat, and use your mic and camera in supported browsers, including phones. Internet is normally needed to set up your domain and until everyone joins. After joining on the same Wi-Fi, movies, chat, and calls stay on your local network. Guests trying to join or rejoin after internet drops may need internet again, and network differences mean every device cannot be guaranteed offline.
      </p>}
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
  const [port, setPort] = useState(String(status?.httpsPort ?? 8443))
  const [providerMode, setProviderMode] = useState<'manual' | 'dns01-cloudflare'>(status?.providerMode ?? 'manual')
  const [dnsRecordNote, setDnsRecordNote] = useState(status?.dnsRecordNote ?? '')
  const [certChainPem, setCertChainPem] = useState('')
  const [privateKeyPem, setPrivateKeyPem] = useState('')
  const [dnsToken, setDnsToken] = useState('')
  const [helpOpen, setHelpOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [report, setReport] = useState<SecureTestReport>()

  // Backup / profile controls
  const [profileText, setProfileText] = useState('')
  const [profilePreview, setProfilePreview] = useState<{ hostname: string; httpsPort: number; providerMode: string; disclosure: string }>()
  const [backupPass, setBackupPass] = useState('')
  const [backupConfirm, setBackupConfirm] = useState(false)
  const [backupText, setBackupText] = useState('')
  const [backupPreview, setBackupPreview] = useState<{ hostname: string; httpsPort: number; hasPrivateKey: boolean; hasDnsToken: boolean; kdf?: string; legacyKdf?: boolean; disclosure: string }>()

  useEffect(() => {
    if (!status) return
    setHostname(status.hostname || '')
    setPort(String(status.httpsPort || 8443))
    setProviderMode(status.providerMode || 'manual')
    setDnsRecordNote(status.dnsRecordNote || '')
  }, [status?.hostname, status?.httpsPort, status?.providerMode, status?.dnsRecordNote]) // eslint-disable-line react-hooks/exhaustive-deps

  const badges = describeSecureReadiness(status)

  async function save(enableAfter: boolean) {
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
        providerMode,
        dnsRecordNote: dnsRecordNote.trim(),
        certChainPem,
        privateKeyPem,
        dnsToken,
      })
      onStatusChange(next)
      setCertChainPem('')
      setPrivateKeyPem('')
      setDnsToken('')
      setNotice(enableAfter ? 'Saved locally and Secure HTTPS enabled.' : 'Saved locally. Offline LAN remains active.')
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
      const res = await post<SecureTestReport>('secure/test')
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
      <button type="button" className="help-dot" aria-label="Help for Secure Guest Access storage and backups" aria-expanded={helpOpen}
        onClick={() => setHelpOpen(o => !o)}>?</button>
    </div>
    {helpOpen && <p className="help-popover" role="note">
      Settings are stored only on this PC ({status?.storagePath || 'local app data'}). Secrets use {status?.storageNote || 'OS-protected storage'} and never appear in logs or shareable profiles. Deleting app data removes them unless you keep an offline encrypted backup. Shareable profiles contain only hostname/port metadata and grant no DNS or certificate control.
    </p>}

    <div className="secure-badges">
      <div className="secure-badge-row"><strong>Watch &amp; Chat</strong><span className="secure-badge-ok">{badges.watchChat}</span></div>
      <div className="secure-badge-row"><strong>Trusted HTTPS</strong><span className={status?.ready ? 'secure-badge-ok' : status?.configured ? 'secure-badge-warn' : 'secure-badge-muted'}>{badges.https}</span></div>
      <div className="secure-badge-row"><strong>Browser Mic / Camera</strong><span className={status?.browserMediaReady ? 'secure-badge-ok' : 'secure-badge-muted'}>{badges.browserMedia}</span></div>
    </div>

    {status?.savedLocally && <span className="secure-saved-pill" role="status">Saved locally on this installation ({status.osProtected ? 'Windows DPAPI protected' : '0600 file protected'})</span>}
    {status?.conflict?.detected && <p className="error" role="alert" data-testid="secure-conflict">{status.conflict.message}</p>}
    {status?.interfaces && status.interfaces.length > 0 && <small className="settings-note">
      Active LAN interfaces: {status.interfaces.map(i => `${i.name} (${i.ip})`).join(' · ')}
    </small>}
    {status?.renewal?.manualSteps && <p className="settings-note" data-testid="secure-renewal-note">
      {status.renewal.automatedAvailable ? 'Automated ACME DNS-01 available.' : 'Manual DNS-01 issuance/renewal:'} {status.renewal.manualSteps}
      {status.renewal.lastError ? ` Last check: ${status.renewal.lastError}` : ''}
    </p>}
    {error && <p className="error" role="alert">{error}</p>}
    {notice && <p className="settings-note" role="status">{notice}</p>}

    <div className="secure-form">
      <label>Custom hostname (FQDN)
        <input aria-label="Secure hostname" placeholder="watch.example.com" value={hostname} onChange={e => setHostname(e.target.value)} />
      </label>
      <label>HTTPS port
        <input aria-label="HTTPS port" type="number" min={1024} max={65535} value={port} onChange={e => setPort(e.target.value)} />
      </label>
      <label>Certificate / DNS mode
        <select aria-label="Certificate provider mode" value={providerMode} onChange={e => setProviderMode(e.target.value as 'manual' | 'dns01-cloudflare')}>
          <option value="manual">Manual publicly trusted certificate (PEM)</option>
          <option value="dns01-cloudflare">DNS-01 provider config (Cloudflare-compatible note/token)</option>
        </select>
      </label>
      <label>DNS note (optional)
        <input aria-label="DNS record note" placeholder="A record pointing to host private LAN IP" maxLength={240} value={dnsRecordNote} onChange={e => setDnsRecordNote(e.target.value)} />
      </label>
      <label>Certificate chain (PEM, write-only){status?.hasCertificate ? ' — saved' : ''}
        <textarea aria-label="Certificate chain PEM" placeholder="Paste fullchain.pem (never shown back after save)" value={certChainPem} onChange={e => setCertChainPem(e.target.value)} />
      </label>
      <label>Private key (PEM, write-only){status?.hasPrivateKey ? ' — saved securely' : ''}
        <textarea aria-label="Private key PEM" placeholder="Paste privkey.pem (stored via OS protection, never logged)" value={privateKeyPem} onChange={e => setPrivateKeyPem(e.target.value)} />
      </label>
      {providerMode === 'dns01-cloudflare' && <label>Least-privilege DNS API token (write-only){status?.hasDnsToken ? ' — saved securely' : ''}
        <input aria-label="DNS API token" type="password" autoComplete="off" placeholder="Optional scoped DNS token (never shown back)" value={dnsToken} onChange={e => setDnsToken(e.target.value)} />
      </label>}
    </div>

    <div className="secure-actions">
      <button type="button" disabled={busy} onClick={() => void save(false)}>Save locally</button>
      <button type="button" className="primary" disabled={busy} onClick={() => void save(true)}>Save &amp; enable HTTPS</button>
      {status?.listenerRunning && <button type="button" disabled={busy} onClick={() => void toggle(false)}>Disable HTTPS</button>}
      {!status?.listenerRunning && status?.configured && status?.hasCertificate && <button type="button" disabled={busy} onClick={() => void toggle(true)}>Enable HTTPS</button>}
      <button type="button" disabled={busy} onClick={() => void testConnection()}>Test Connection</button>
      {status?.configured && <button type="button" disabled={busy} onClick={() => {
        setBusy(true); setError(''); setNotice('')
        void post<SecureStatus>('secure/renew')
          .then(next => { onStatusChange(next); setNotice('Certificate renewed and reloaded safely.') })
          .catch(err => setError(err instanceof Error ? err.message : 'Renewal unavailable; existing certificate retained.'))
          .finally(() => setBusy(false))
      }}>Check / Renew Cert</button>}
      {(status?.configured || status?.hasCertificate || status?.hasDnsToken) && (
        <button type="button" className="leave" disabled={busy} onClick={() => void clearAll(true)}>Remove credentials</button>
      )}
    </div>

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
