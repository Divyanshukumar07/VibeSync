import { useCallback, useEffect, useState } from 'react'
import { desktop } from './client'
import { describeUpdateState, formatUpdateSize, shouldRenderDesktopUpdateUI, shouldShowUpdateBanner, type UpdateStatusPayload } from './updateUtils'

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
  const [error, setError] = useState('')
  const [dismissed, setDismissed] = useState('')

  const load = useCallback(async () => {
    if (!enabled) return
    try {
      const res = await fetch('/api/desktop/update/status')
      if (!res.ok) return
      const data = await res.json() as UpdateStatusPayload
      setStatus(data)
      setError('')
    } catch {
      // Never interrupt offline startup or movie playback.
    }
  }, [enabled])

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

  useEffect(() => {
    if (!enabled) return
    void load()
    const onOnline = () => { void checkNow() }
    window.addEventListener('online', onOnline)
    return () => window.removeEventListener('online', onOnline)
  }, [enabled, load, checkNow])

  return {
    enabled,
    status,
    checking,
    error,
    showBanner: enabled && shouldShowUpdateBanner(status, dismissed),
    dismissBanner: () => { if (status?.targetVersion) setDismissed(status.targetVersion) },
    checkNow,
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
  const sizeLabel = formatUpdateSize(status?.assetSizeBytes)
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
          <p>v{status.targetVersion}{status.sourceLabel ? ` · ${status.sourceLabel}` : ''}{sizeLabel ? ` · ${sizeLabel}` : ''}</p>
          {status.releaseNotes && <p className="settings-note">{status.releaseNotes}</p>}
        </>}
        <small>Policy freshness</small>
        <p>{status.fresh ? 'Fresh signed policy' : 'Not freshly confirmed'}{status.lastCheckedAt ? ` · Last checked ${checkedTime.format(new Date(status.lastCheckedAt))} IST` : ' · Not checked yet'}</p>
        <p className="settings-note">{status.roomGateNote}</p>
      </div>
      <div className="actions">
        <button type="button" disabled={state.checking} onClick={() => void state.checkNow()}>
          {state.checking ? 'Checking…' : 'Check for Updates'}
        </button>
        {(status.state === 'update-available' || status.state === 'revoked') && (
          <button type="button" disabled title="Installer bootstrapper arrives in Phase 2">Update Now (Phase 2)</button>
        )}
      </div>
    </> : <p className="settings-note">Loading update status…</p>}
    {state.error && <p className="error" role="alert">{state.error}</p>}
  </section>
}
