import { useState } from 'react'
import type { Member, PlaybackCommand, SystemBTask, SystemBView } from './client'

const SCOPE_OPTIONS = [
  { value: 'camera-forward', label: 'Camera forwarding' },
  { value: 'mic-forward', label: 'Microphone forwarding' },
  { value: 'movie-relay', label: 'Movie relay' },
  { value: 'full-movie-relay', label: 'Full movie relay' },
  { value: 'partial-movie-relay', label: 'Partial movie relay' },
  { value: 'audio-relay', label: 'Audio relay' },
  { value: 'chat-delivery', label: 'Chat delivery' },
  { value: 'ffmpeg-compat', label: 'FFmpeg compat' },
]

function scopeLabel(scope: string) {
  return SCOPE_OPTIONS.find(o => o.value === scope)?.label ?? scope
}

function scopeDescription(scope: string): string {
  switch (scope) {
    case 'movie-relay':
    case 'full-movie-relay':
    case 'partial-movie-relay':
    case 'audio-relay':
      return 'Caches authorized movie/audio chunks in RAM only (zero disk writes) and shares them with room viewers.'
    case 'chat-delivery':
      return 'Verifies digest-only SHA-256 chat commitments (zero chat text or sender names leave the host).'
    case 'camera-forward':
    case 'mic-forward':
      return 'Control-plane reservation only; live camera/microphone forwarding workers are not active in this build.'
    case 'ffmpeg-compat':
      return 'Control-plane reservation only; remote FFmpeg conversion is not active in this build.'
    default:
      return 'Requires explicit acceptance before starting.'
  }
}

export function SystemBSettingsSection({
  isHost,
  members,
  systemAEnabled,
  systemB,
  systemBAck,
  disabled,
  onSendPlayback,
}: {
  isHost: boolean
  members: Member[]
  systemAEnabled: boolean
  systemB?: SystemBView
  systemBAck?: { id: string; accepted: boolean; error?: string }
  disabled: boolean
  onSendPlayback: (command: PlaybackCommand) => boolean
}) {
  const guests = members.filter(m => !m.host)
  const tasks: SystemBTask[] = systemB?.systemBTasks ?? []
  const [targetId, setTargetId] = useState('')
  const [scopes, setScopes] = useState<string[]>(['camera-forward'])
  const [cpuPct, setCpuPct] = useState(40)
  const [ramMiB, setRamMiB] = useState(2048)
  const [uploadMbps, setUploadMbps] = useState(80)
  const [distScope, setDistScope] = useState('camera-forward')
  const [customDraft, setCustomDraft] = useState<Record<string, string>>({})

  const effectiveTarget = guests.some(g => g.id === targetId) ? targetId : (guests[0]?.id ?? '')
  const targetMember = guests.find(g => g.id === effectiveTarget)
  const acceptedForScope = tasks.filter(t => t.status === 'accepted' && t.scopes.includes(distScope))
  const serviceAlerts = (systemB?.services ?? []).filter(s => s.state === 'degraded' || s.state === 'unavailable')

  if (!isHost && tasks.length === 0 && serviceAlerts.length === 0) {
    return null
  }

  return <section className="settings-section" aria-label="System B manual helper tasks" data-testid="systemb-section">
    <h3>System B tasks (manual consent)</h3>
    <p className="settings-note" data-testid="systemb-independence-note">
      System A: <strong>{systemAEnabled ? 'Host ON' : 'OFF'}</strong> (20% / 1,024 MB / 50 Mbps) · System B agreements are independent ({systemB?.systemBWorkersRunning ? 'worker active' : 'no live relay worker running yet in this build'}).
    </p>
    {serviceAlerts.map(s => <p key={s.scope} className="error" role="status" data-testid={`systemb-service-alert-${s.scope}`}>
      {scopeLabel(s.scope)} ({s.state}{s.coveredPct > 0 ? `, ${s.coveredPct}%` : ''}): {s.notice || 'Affected feeds unavailable. Movie playback continues.'}
    </p>)}
    {systemBAck && !systemBAck.accepted && systemBAck.error && <p className="error" role="alert" data-testid="systemb-error">{systemBAck.error}</p>}

    {isHost && guests.length > 0 && <div className="log-location" data-testid="systemb-propose-form">
      <label className="member-control">Participant
        <select aria-label="System B participant" value={effectiveTarget} onChange={e => setTargetId(e.target.value)}>
          {guests.map(g => <option key={g.id} value={g.id}>
            {g.name} (#{g.id.slice(0, 6)}) · {g.helperEligible ? (g.helperActive ? 'Native active' : 'Native eligible') : 'Browser / view-only'}
          </option>)}
        </select>
      </label>
      {targetMember && !targetMember.helperEligible && <small className="settings-note" data-testid="systemb-browser-warning">
        Not joined via a helper-eligible Windows app; relay tasks do not run on browser-only viewers.
      </small>}
      <div className="actions" style={{ flexWrap: 'wrap', gap: 6 }}>
        {SCOPE_OPTIONS.map(o => {
          const checked = scopes.includes(o.value)
          return <label key={o.value} style={{ display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: '0.8rem' }}>
            <input type="checkbox" checked={checked} onChange={e => {
              setScopes(prev => e.target.checked ? [...prev, o.value] : prev.filter(s => s !== o.value))
            }} />
            {o.label}
          </label>
        })}
      </div>
      <details data-testid="systemb-advanced-limits" style={{ fontSize: '0.82rem' }}>
        <summary style={{ cursor: 'pointer' }}>Advanced resource limits ({cpuPct}% CPU / {ramMiB} MiB / {uploadMbps} Mbps)</summary>
        <div className="actions" style={{ flexWrap: 'wrap', gap: 8, marginTop: 6 }}>
          <label className="member-control">CPU %
            <input type="number" min={1} max={100} value={cpuPct} style={{ width: 68 }}
              onChange={e => setCpuPct(Math.max(1, Math.min(100, Number(e.target.value) || 1)))} />
          </label>
          <label className="member-control">RAM MiB
            <input type="number" min={64} max={65536} value={ramMiB} style={{ width: 78 }}
              onChange={e => setRamMiB(Math.max(64, Math.min(65536, Number(e.target.value) || 64)))} />
          </label>
          <label className="member-control">Upload Mbps
            <input type="number" min={1} max={10000} value={uploadMbps} style={{ width: 76 }}
              onChange={e => setUploadMbps(Math.max(1, Math.min(10000, Number(e.target.value) || 1)))} />
          </label>
        </div>
      </details>
      <button type="button" data-testid="systemb-propose-btn" disabled={disabled || !effectiveTarget || scopes.length === 0}
        onClick={() => onSendPlayback({
          action: 'systemb-propose',
          id: effectiveTarget,
          scopes,
          commitment: { maxCpuPercent: cpuPct, maxRamBytes: ramMiB * 1024 * 1024, maxUploadMbps: uploadMbps },
          requestId: `sbp-${Date.now()}`,
        })}>
        Propose System B task
      </button>
    </div>}

    {isHost && acceptedForScope.length >= 2 && <div className="log-location" data-testid="systemb-distribution">
      <label className="member-control">Distribution scope
        <select value={distScope} onChange={e => setDistScope(e.target.value)}>
          {SCOPE_OPTIONS.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
        </select>
      </label>
      {acceptedForScope.map(t => <label key={t.id} className="member-control">
        Weight ({t.helperName})
        <input type="number" min={1} max={10000} data-testid={`systemb-weight-${t.helperId}`}
          value={customDraft[t.id] ?? String(t.weight || 1)} style={{ width: 68 }}
          onChange={e => setCustomDraft(prev => ({ ...prev, [t.id]: e.target.value }))} />
      </label>)}
      <div className="actions" style={{ flexWrap: 'wrap' }}>
        <button type="button" data-testid="systemb-dist-equal" disabled={disabled}
          onClick={() => onSendPlayback({ action: 'systemb-distribute', scope: distScope, mode: 'equal', requestId: `sbe-${Date.now()}` })}>
          Equal (100%)
        </button>
        <button type="button" data-testid="systemb-dist-custom" disabled={disabled}
          onClick={() => {
            const weights: Record<string, number> = {}
            for (const t of acceptedForScope) {
              weights[t.id] = Number(customDraft[t.id] ?? t.weight ?? 1)
            }
            onSendPlayback({ action: 'systemb-distribute', scope: distScope, mode: 'custom', weights, requestId: `sbc-${Date.now()}` })
          }}>
          Apply custom weights
        </button>
      </div>
    </div>}

    {tasks.length === 0 ? <p className="settings-note">No System B tasks proposed. Tasks never auto-accept.</p> :
      <ul style={{ display: 'grid', gap: 8, padding: 0, listStyle: 'none' }}>
        {tasks.map(t => <li key={t.id} className="log-location" data-testid={`systemb-task-${t.id}`} data-status={t.status}>
          <strong><bdi>{t.helperName}</bdi> · {t.status.toUpperCase()}</strong>
          <small>{t.scopes.map(scopeLabel).join(', ')} · {t.commitment.maxCpuPercent}% CPU / {Math.round(t.commitment.maxRamBytes / (1024 * 1024))} MiB / {t.commitment.maxUploadMbps} Mbps</small>
          {t.status === 'proposed' && <small data-testid={`systemb-terms-${t.id}`}>
            {t.scopes.map(scopeDescription).join(' ')} Playback continues while you decide.
          </small>}
          {t.status === 'accepted' && <small data-testid={`systemb-share-${t.id}`}>Assigned share: {(t.normalizedSharePct ?? 0).toFixed(2)}% · Worker: {t.workerRunning ? 'running' : 'not running'}</small>}
          {t.requiresFreshConsent && <small className="error">Expanded scope or limit requires fresh acceptance.</small>}
          <div className="actions" style={{ flexWrap: 'wrap' }}>
            {!isHost && t.status === 'proposed' && <>
              <button type="button" className="primary" data-testid="systemb-accept-btn" disabled={disabled}
                onClick={() => onSendPlayback({ action: 'systemb-respond', taskId: t.id, accept: true, requestId: `sba-${Date.now()}` })}>
                Accept
              </button>
              <button type="button" data-testid="systemb-reject-btn" disabled={disabled}
                onClick={() => onSendPlayback({ action: 'systemb-respond', taskId: t.id, accept: false, requestId: `sbr-${Date.now()}` })}>
                Reject
              </button>
            </>}
            {!isHost && (t.status === 'proposed' || t.status === 'accepted') &&
              <button type="button" data-testid="systemb-withdraw-btn" disabled={disabled}
                onClick={() => onSendPlayback({ action: 'systemb-withdraw', taskId: t.id, requestId: `sbw-${Date.now()}` })}>
                Withdraw
              </button>}
            {isHost && t.status === 'accepted' && t.scopes.length > 1 && t.scopes.includes('camera-forward') &&
              <button type="button" data-testid="systemb-camera-only-btn" disabled={disabled}
                onClick={() => onSendPlayback({ action: 'systemb-adjust', taskId: t.id, scopes: ['camera-forward'], requestId: `sbco-${Date.now()}` })}>
                Camera-only
              </button>}
            {isHost && (t.status === 'proposed' || t.status === 'accepted') &&
              <button type="button" className="leave compact-btn" data-testid="systemb-cancel-btn" disabled={disabled}
                onClick={() => onSendPlayback({ action: 'systemb-cancel', taskId: t.id, requestId: `sbx-${Date.now()}` })}>
                Cancel
              </button>}
          </div>
        </li>)}
      </ul>}
  </section>
}
