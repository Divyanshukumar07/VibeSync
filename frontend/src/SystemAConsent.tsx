import { useCallback, useEffect, useState } from 'react'
import { desktop, post } from './client'
import './consent.css'

export type SystemAConsentStatus = {
  required: boolean
  accepted: boolean
  version: number
  source?: string
  acceptedAt?: number
  title: string
  summary: string
  cpuLimit: string
  ramLimit: string
  uploadLimit: string
  browserNote: string
}

export function useSystemAConsent() {
  const [status, setStatus] = useState<SystemAConsentStatus>()
  const [checked, setChecked] = useState(!desktop)
  const [error, setError] = useState('')

  const refresh = useCallback(async () => {
    if (!desktop) return
    try {
      const res = await fetch('/api/desktop/consent/status', { cache: 'no-store' })
      if (!res.ok) {
        setError('Could not verify System A agreement status.')
        return
      }
      const data = await res.json() as SystemAConsentStatus
      setStatus(data)
      setError('')
    } catch {
      setError('Could not reach the local VibeSync desktop service.')
    } finally {
      setChecked(true)
    }
  }, [])

  useEffect(() => {
    if (desktop) void refresh()
  }, [refresh])

  return {
    status,
    setStatus,
    checked,
    required: Boolean(desktop && status?.required && !status.accepted),
    error,
  }
}

export function SystemAConsentDialog({
  status,
  onAccepted,
}: {
  status: SystemAConsentStatus
  onAccepted: (next: SystemAConsentStatus) => void
}) {
  const [agreed, setAgreed] = useState(false)
  const [busy, setBusy] = useState(false)
  const [declined, setDeclined] = useState(false)
  const [error, setError] = useState('')

  async function accept() {
    if (!agreed) {
      setError('Check the agreement box to accept before continuing.')
      return
    }
    setBusy(true)
    setError('')
    try {
      const next = await post<SystemAConsentStatus>('desktop/consent/accept', {
        accepted: true,
        version: status.version,
      })
      onAccepted(next)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save your agreement.')
    } finally {
      setBusy(false)
    }
  }

  async function decline() {
    setBusy(true)
    setError('')
    try {
      await post('desktop/consent/decline', {})
      setDeclined(true)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not close VibeSync.')
      setBusy(false)
    }
  }

  if (declined) {
    return <main className="panel notice consent-panel" role="status" data-testid="system-a-declined">
      <h2>Closing VibeSync</h2>
      <p>{status.browserNote}</p>
    </main>
  }

  return <main className="consent-shell">
    <section
      className="panel consent-panel"
      role="dialog"
      aria-modal="true"
      aria-labelledby="system-a-consent-title"
      data-testid="system-a-consent-dialog"
    >
      <p className="consent-eyebrow">One-time Windows app agreement</p>
      <h1 id="system-a-consent-title">{status.title}</h1>
      <p className="consent-summary">{status.summary}</p>
      <ul className="consent-caps" aria-label="System A resource caps">
        <li><strong>CPU cap:</strong> {status.cpuLimit}</li>
        <li><strong>RAM cap:</strong> {status.ramLimit}</li>
        <li><strong>Upload cap:</strong> {status.uploadLimit}</li>
        <li><strong>Default state:</strong> Host toggle starts OFF in every room</li>
      </ul>
      <p className="consent-note">{status.browserNote}</p>
      <label className="consent-check">
        <input
          type="checkbox"
          data-testid="system-a-consent-checkbox"
          checked={agreed}
          disabled={busy}
          onChange={e => { setAgreed(e.target.checked); if (error) setError('') }}
        />
        <span>I accept the System A automatic-movie-helper agreement</span>
      </label>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="consent-actions">
        <button
          type="button"
          className="leave"
          data-testid="system-a-decline-btn"
          disabled={busy}
          onClick={() => void decline()}
        >
          Decline &amp; exit app
        </button>
        <button
          type="button"
          className="primary"
          data-testid="system-a-accept-btn"
          disabled={busy || !agreed}
          onClick={() => void accept()}
        >
          Accept &amp; continue
        </button>
      </div>
    </section>
  </main>
}
