import { useCallback, useEffect, useState } from 'react'
import { desktop } from './client'
import {
  describeUpdateActions,
  describeUpdateState,
  formatSourceLabel,
  formatStageProgress,
  formatUpdateSize,
  shouldRenderDesktopUpdateUI,
  shouldShowUpdateBanner,
  type LANPeerSummary,
  type PairRequestView,
  type UpdateStatusPayload,
} from './updateUtils'

const checkedTime = new Intl.DateTimeFormat('en-IN', {
  timeZone: 'Asia/Kolkata',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: true,
})

// Hooks exclusively into the local Windows desktop app's own update endpoints.
// Browser-only guests (including Android Chrome) never poll or display installer prompts.
export function useDesktopUpdates() {
  const enabled = shouldRenderDesktopUpdateUI(desktop)
  const [status, setStatus] = useState<UpdateStatusPayload>()
  const [checking, setChecking] = useState(false)
  const [scanningLan, setScanningLan] = useState(false)
  const [lanPeers, setLanPeers] = useState<LANPeerSummary[]>([])
  const [manualPeerAddr, setManualPeerAddr] = useState('')
  const [activePair, setActivePair] = useState<{ address: string; pairId: string; verifyCode: string; requestSecret: string; status: 'pending' | 'approved' | 'denied'; peerToken?: string }>()
  const [pairRequests, setPairRequests] = useState<PairRequestView[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [dismissed, setDismissed] = useState('')

  const load = useCallback(async () => {
    if (!enabled) return
    try {
      const res = await fetch('/api/desktop/update/status')
      if (!res.ok) return
      const data = await res.json() as UpdateStatusPayload
      setStatus(data)
    } catch {
      // Never interrupt offline startup or movie playback.
    }
  }, [enabled])

  const loadPairs = useCallback(async () => {
    if (!enabled) return
    try {
      const res = await fetch('/api/desktop/update/pair/pending')
      if (!res.ok) return
      const data = await res.json() as { requests?: PairRequestView[] }
      setPairRequests(data.requests || [])
    } catch {
      // Never interrupt offline playback.
    }
  }, [enabled])

  const decidePair = useCallback(async (pairId: string, approve: boolean) => {
    if (!enabled) return
    setBusy(true)
    setError('')
    try {
      const res = await fetch('/api/desktop/update/pair/decide', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ pairId, approve }),
      })
      if (!res.ok) {
        setError('Could not update LAN sharing request.')
        return
      }
      await loadPairs()
      await load()
    } catch {
      setError('Could not update LAN sharing request.')
    } finally {
      setBusy(false)
    }
  }, [enabled, loadPairs, load])

  const checkNow = useCallback(async () => {
    if (!enabled) return
    setChecking(true)
    setError('')
    try {
      const res = await fetch('/api/desktop/update/check', { method: 'POST' })
      if (!res.ok) {
        const body = await res.json().catch(() => ({})) as { error?: string }
        setError(body.error || 'Could not check for updates.')
        return
      }
      const data = await res.json() as UpdateStatusPayload
      setStatus(data)
    } catch {
      setError('Could not check for updates right now.')
    } finally {
      setChecking(false)
    }
  }, [enabled])

  const stageUpdate = useCallback(async () => {
    if (!enabled) return
    setBusy(true)
    setError('')
    try {
      const res = await fetch('/api/desktop/update/stage', { method: 'POST' })
      const body = await res.json().catch(() => ({})) as UpdateStatusPayload & { error?: string; status?: UpdateStatusPayload }
      if (!res.ok) {
        if (body.status) setStatus(body.status)
        setError(body.error || 'Could not download the update installer.')
        return
      }
      setStatus(body)
    } catch {
      setError('Could not download the update installer right now.')
    } finally {
      setBusy(false)
    }
  }, [enabled])

  const cancelStage = useCallback(async () => {
    if (!enabled) return
    try {
      const res = await fetch('/api/desktop/update/cancel', { method: 'POST' })
      if (res.ok) {
        const data = await res.json() as UpdateStatusPayload
        setStatus(data)
      }
    } catch {
      // Best-effort cancellation.
    }
  }, [enabled])

  const discoverLan = useCallback(async () => {
    if (!enabled) return
    setScanningLan(true)
    setError('')
    try {
      const res = await fetch('/api/desktop/update/discover-lan', { method: 'POST' })
      if (!res.ok) {
        setError('Could not scan the local network for VibeSync peers.')
        return
      }
      const data = await res.json() as { peers?: LANPeerSummary[] }
      setLanPeers(data.peers || [])
    } catch {
      setError('Could not scan the local network right now.')
    } finally {
      setScanningLan(false)
    }
  }, [enabled])

  const stageFromLan = useCallback(async (address: string, code: string, peerName?: string, peerToken?: string) => {
    if (!enabled) return
    setBusy(true)
    setError('')
    try {
      const res = await fetch('/api/desktop/update/stage-lan', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ address, code, peerName, peerToken }),
      })
      const body = await res.json().catch(() => ({})) as UpdateStatusPayload & { error?: string; status?: UpdateStatusPayload }
      if (!res.ok) {
        if (body.status) setStatus(body.status)
        setError(body.error || 'Could not download the verified update from that LAN peer.')
        return
      }
      setStatus(body)
      setActivePair(undefined)
    } catch {
      setError('Could not download the update from the LAN peer right now.')
    } finally {
      setBusy(false)
    }
  }, [enabled])

  const requestRemotePair = useCallback(async (address: string) => {
    const clean = address.trim()
    if (!enabled || !clean) return
    setBusy(true)
    setError('')
    try {
      const res = await fetch('/api/desktop/update/pair/request-remote', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ address: clean }),
      })
      const body = await res.json().catch(() => ({})) as { pairId?: string; verifyCode?: string; requestSecret?: string; status?: 'pending' | 'approved' | 'denied'; error?: string }
      if (!res.ok || !body.pairId || !body.verifyCode || !body.requestSecret) {
        setError(body.error || 'Could not send LAN pairing request.')
        return
      }
      setActivePair({ address: clean, pairId: body.pairId, verifyCode: body.verifyCode, requestSecret: body.requestSecret, status: body.status || 'pending' })
    } catch {
      setError('Could not reach that LAN peer.')
    } finally {
      setBusy(false)
    }
  }, [enabled])

  useEffect(() => {
    if (!enabled || !activePair || activePair.status !== 'pending') return
    const id = window.setInterval(() => {
      void (async () => {
        try {
          const res = await fetch('/api/desktop/update/pair/poll-remote', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ address: activePair.address, pairId: activePair.pairId, requestSecret: activePair.requestSecret }),
          })
          if (!res.ok) return
          const body = await res.json() as { status: 'pending' | 'approved' | 'denied'; peerToken?: string }
          if (body.status !== 'pending') {
            setActivePair((prev) => prev ? { ...prev, status: body.status, peerToken: body.peerToken } : undefined)
          }
        } catch {
          // Keep polling safely until expiry or cancel.
        }
      })()
    }, 2000)
    return () => window.clearInterval(id)
  }, [enabled, activePair])

  const installUpdate = useCallback(async (confirmShutdown: boolean) => {
    if (!enabled) return
    setBusy(true)
    setError('')
    try {
      const res = await fetch('/api/desktop/update/install', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ confirmShutdown }),
      })
      const body = await res.json().catch(() => ({})) as UpdateStatusPayload & { error?: string; status?: UpdateStatusPayload }
      if (!res.ok) {
        if (body.status) setStatus(body.status)
        setError(body.error || 'Could not start the update installer.')
        return
      }
      setStatus(body)
    } catch {
      setError('Could not start the update installer right now.')
    } finally {
      setBusy(false)
    }
  }, [enabled])

  useEffect(() => {
    if (!enabled) return
    void load()
    void loadPairs()
    const onOnline = () => { void checkNow() }
    window.addEventListener('online', onOnline)
    return () => window.removeEventListener('online', onOnline)
  }, [enabled, load, loadPairs, checkNow])

  // Refresh pending LAN pairing list when the backend reports waiting requests.
  useEffect(() => {
    if (!enabled || !(status?.pendingPairRequests && status.pendingPairRequests > 0)) return
    void loadPairs()
    const id = window.setInterval(() => { void loadPairs() }, 3000)
    return () => window.clearInterval(id)
  }, [enabled, status?.pendingPairRequests, loadPairs])

  // Poll gently while downloading or verifying so progress stays accurate.
  useEffect(() => {
    if (!enabled) return
    const st = status?.stageState
    if (st !== 'downloading' && st !== 'verifying') return
    const id = window.setInterval(() => { void load() }, 1000)
    return () => window.clearInterval(id)
  }, [enabled, status?.stageState, load])

  return {
    enabled,
    status,
    checking,
    scanningLan,
    lanPeers,
    manualPeerAddr,
    setManualPeerAddr,
    activePair,
    clearActivePair: () => setActivePair(undefined),
    pairRequests,
    busy,
    error,
    showBanner: enabled && shouldShowUpdateBanner(status, dismissed),
    dismissBanner: () => { if (status?.targetVersion) setDismissed(status.targetVersion) },
    checkNow,
    discoverLan,
    requestRemotePair,
    decidePair,
    stageUpdate,
    stageFromLan,
    cancelStage,
    installUpdate,
    refresh: load,
  }
}

export function UpdateBanner({ state }: { state: ReturnType<typeof useDesktopUpdates> }) {
  if (!state.showBanner || !state.status) return null
  const summary = describeUpdateState(state.status)
  return <div className={'update-banner ' + summary.tone} role="status" data-testid="update-banner">
    <span><strong>{summary.headline}</strong> · {summary.detail}</span>
    {state.status.state !== 'revoked' && <button type="button" onClick={state.dismissBanner}>Dismiss</button>}
  </div>
}

export function UpdateSettingsSection({ state }: { state: ReturnType<typeof useDesktopUpdates> }) {
  if (!state.enabled) return null
  const status = state.status
  const summary = status ? describeUpdateState(status) : undefined
  const actions = describeUpdateActions(status)
  const sizeLabel = formatUpdateSize(status?.assetSizeBytes)
  const progress = formatStageProgress(status?.downloadedBytes, status?.totalBytes)
  const auth = status?.authenticode
  const lastResult = status?.lastInstallResult

  const onInstallClick = (confirmShutdown: boolean) => {
    const target = status?.stagedVersion || status?.targetVersion || 'the new version'
    const prompt = confirmShutdown
      ? `Stop the active room and install VibeSync v${target} now? Windows may ask for permission if VibeSync was installed for all users.`
      : `Close VibeSync to install v${target} and restart automatically? Windows may ask for permission if VibeSync was installed for all users.`
    if (window.confirm(prompt)) {
      void state.installUpdate(confirmShutdown)
    }
  }

  return <section className="settings-section" aria-label="App updates" data-testid="update-settings">
    <h3>App updates</h3>
    {status ? <>
      <div className="log-location">
        <small>Installed Windows build</small>
        <p>v{status.installed.appVersion} · {status.installed.channel} · {status.installed.platform}/{status.installed.arch}</p>
        <small>Network protocol</small>
        <p>{status.installed.protocolVersion}</p>
        <small>Status</small>
        <p className={'update-state-' + summary!.tone}><strong>{summary!.headline}</strong><br />{summary!.detail}</p>
        {status.targetVersion && status.targetVersion !== status.installed.appVersion && <>
          <small>Approved target</small>
          <p>v{status.targetVersion} · {formatSourceLabel(status)}{sizeLabel ? ` · ${sizeLabel}` : ''}</p>
          {status.releaseNotes && <p className="settings-note">{status.releaseNotes}</p>}
        </>}
        {status.versionMismatch && <p className="error" role="alert">{status.versionMismatch}</p>}
        <small>Offline LAN package cache</small>
        <p className="settings-note">
          {status.cachedPackageVersion
            ? `v${status.cachedPackageVersion} retained for offline LAN sharing (${formatUpdateSize(status.cachedPackageBytes) || '0 MiB'} / ${formatUpdateSize(status.packageCacheLimitBytes) || '256 MiB'}).`
            : `Empty (0 MiB / ${formatUpdateSize(status.packageCacheLimitBytes) || '256 MiB'}). Separate from the 512 MiB movie cache.`}
        </p>
        {state.lanPeers.length > 0 && <>
          <small>Discovered LAN desktop peers</small>
          {state.lanPeers.map((p) => (
            <div key={p.address} className="settings-note" style={{ display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center', marginTop: 4 }}>
              <span>
                {p.peerName ? `${p.peerName} (${p.address})` : p.address}
                {p.verified
                  ? ` · signed v${p.cachedVersion || p.appVersion || '?'}${p.available && p.packageSizeBytes ? ` (${formatUpdateSize(p.packageSizeBytes)})` : ''}`
                  : p.error ? ` · unverified (${p.error})` : ''}
              </span>
              <button type="button" disabled={state.busy} onClick={() => void state.requestRemotePair(p.address)}>Request Update Share</button>
            </div>
          ))}
        </>}
        <div className="settings-note" style={{ display: 'flex', gap: 6, marginTop: 6 }}>
          <input
            type="text"
            placeholder="LAN peer IP:port (e.g. 192.168.1.5:8787)"
            value={state.manualPeerAddr}
            onChange={(e) => state.setManualPeerAddr(e.target.value)}
            aria-label="LAN peer address for update pairing"
            style={{ flex: 1, minWidth: 0 }}
          />
          <button type="button" disabled={state.busy || !state.manualPeerAddr.trim()} onClick={() => void state.requestRemotePair(state.manualPeerAddr)}>
            Pair
          </button>
        </div>
        {state.activePair && (
          <div className="settings-note" style={{ marginTop: 8 }}>
            {state.activePair.status === 'pending' && (
              <>Waiting for approval from <strong>{state.activePair.address}</strong>. Match verification code: <strong>{state.activePair.verifyCode}</strong>{' '}
              <button type="button" onClick={state.clearActivePair}>Cancel</button></>
            )}
            {state.activePair.status === 'denied' && (
              <>Update sharing request was declined by {state.activePair.address}. <button type="button" onClick={state.clearActivePair}>Dismiss</button></>
            )}
            {state.activePair.status === 'approved' && state.activePair.peerToken && (
              <>Approved by {state.activePair.address}.{' '}
              <button type="button" disabled={state.busy} onClick={() => void state.stageFromLan(state.activePair!.address, '', state.activePair!.address, state.activePair!.peerToken)}>
                Download Verified Update
              </button></>
            )}
          </div>
        )}
        {state.pairRequests.filter((r) => r.status === 'pending').map((req) => (
          <div key={req.pairId} className="settings-note" style={{ marginTop: 8 }}>
            <strong>LAN update share request:</strong> {req.peerName} ({req.remoteIp}) · v{req.appVersion}<br />
            Verification code: <strong>{req.verifyCode}</strong>{' '}
            <button type="button" disabled={state.busy} onClick={() => void state.decidePair(req.pairId, true)}>Allow Share (15m)</button>{' '}
            <button type="button" disabled={state.busy} onClick={() => void state.decidePair(req.pairId, false)}>Deny</button>
          </div>
        ))}
        {(status.stageState === 'downloading' || status.stageState === 'verifying') && <>
          <small>{status.stageState === 'verifying' ? 'Verifying signature and digest' : 'Download progress'}</small>
          <progress max={100} value={progress.percent} aria-label="Update download progress" style={{ width: '100%' }} />
          <p className="settings-note">{progress.label}</p>
        </>}
        {status.stageState === 'staged' && <>
          <small>Staged installer</small>
          <p>v{status.stagedVersion || status.targetVersion} verified in update cache.{auth?.checked ? ` Authenticode: ${auth.status}.` : ''}</p>
        </>}
        {status.stageState === 'installing' && <p className="settings-note">Launching verified updater helper and closing VibeSync cleanly…</p>}
        {status.stageError && <p className="error" role="alert">{status.stageError}</p>}
        {lastResult && <>
          <small>Last install attempt</small>
          <p className="settings-note">
            {lastResult.ok
              ? `Installed v${lastResult.installedVersion} (${lastResult.verifiedHealth ? 'health check passed' : 'unverified'}).`
              : lastResult.cancelled
                ? 'Last update was cancelled; previous version preserved.'
                : `Last update failed: ${lastResult.error || 'unknown error'}`}
          </p>
        </>}
        <small>Policy freshness</small>
        <p>{status.fresh ? 'Fresh signed policy' : 'Not freshly confirmed'}{status.lastCheckedAt ? ` · Last checked ${checkedTime.format(new Date(status.lastCheckedAt))} IST` : ' · Not checked yet'}</p>
        <p className="settings-note">{status.roomGateNote}</p>
      </div>
      <div className="actions">
        <button type="button" disabled={state.checking || state.busy} onClick={() => void state.checkNow()}>
          {state.checking ? 'Checking…' : 'Check for Updates'}
        </button>
        <button type="button" disabled={state.scanningLan || state.busy} onClick={() => void state.discoverLan()}>
          {state.scanningLan ? 'Scanning LAN…' : 'Find LAN Peers'}
        </button>
        {actions.canStage && (
          <button type="button" disabled={state.busy} onClick={() => void state.stageUpdate()}>
            {actions.primaryLabel}
          </button>
        )}
        {actions.canCancel && (
          <button type="button" onClick={() => void state.cancelStage()}>Cancel</button>
        )}
        {actions.canInstallNow && (
          <button type="button" disabled={state.busy} onClick={() => onInstallClick(false)}>
            Install &amp; Restart
          </button>
        )}
        {status.stageState === 'staged' && actions.deferForActiveRoom && status.installerEnabled && (
          <button type="button" disabled={state.busy} onClick={() => onInstallClick(true)}>
            Stop Room &amp; Install Now
          </button>
        )}
      </div>
    </> : <p className="settings-note">Loading update status…</p>}
    {state.error && <p className="error" role="alert">{state.error}</p>}
  </section>
}
