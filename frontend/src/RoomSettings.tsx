import { useEffect, useState, type ReactNode } from 'react'
import { desktop, post, type CacheStats, type ClearCacheResult, type Member, type PlaybackCommand, type Session, type View } from './client'
import type { IndicatorPrefs } from './indicator'
import { MEDIA_PERMISSION_OPTIONS, mediaPermissionLabel, normalizeMediaPermissions } from './mediaPermissions'
import { defaultAudioTrack, formatAudioTrackOption } from './audioTracks'
import { preferredInviteLinks, type ConnectionMode } from './secureUtils'
import { SystemBSettingsSection } from './SystemBPanel'

function formatMiB(bytes: number) {
  return `${(bytes / (1024 * 1024)).toFixed(bytes >= 10 * 1024 * 1024 ? 0 : 1)} MiB`
}

function SettingsPerson({ member, self, decide, busy, control }: {
  member: Member; self?: string; decide?: (action: string) => void; busy: boolean; control?: ReactNode
}) {
  return <li className="settings-member">
    <span className="avatar" aria-hidden="true">{Array.from(member.name)[0]}</span>
    <div className="identity"><bdi>{member.name}</bdi>{self === member.id && ' (you)'}
      <small>{member.host ? 'Host' : '#' + member.id.slice(0, 6)} · {member.online ? 'Online' : 'Offline'}</small>
      {member.device && <small>{member.device.connection} · {member.device.platform}{member.device.browser ? ` · ${member.device.browser} (reported)` : ''}</small>}
    </div>
    {decide && <div className="actions">
      <button type="button" disabled={busy} onClick={() => decide('reject')}>Reject</button>
      <button type="button" disabled={busy} className="primary" onClick={() => decide('accept')}>Accept</button>
    </div>}
    {control}
  </li>
}

function GuestInvite({ addresses, secureAddresses, mode, code }: {
  addresses: string[]; secureAddresses?: string[]; mode?: ConnectionMode; code: string
}) {
  const { primary, fallback } = preferredInviteLinks(addresses, secureAddresses, code, mode)
  const [selected, select] = useState(primary[0] ?? '')
  useEffect(() => {
    if (!primary.includes(selected)) select(primary[0] ?? '')
  }, [primary.join('|'), selected]) // eslint-disable-line react-hooks/exhaustive-deps
  const [copied, setCopied] = useState(false)
  const [copiedFallback, setCopiedFallback] = useState(false)
  const [openError, setOpenError] = useState('')
  const link = selected || primary[0] || ''
  const isHttps = link.startsWith('https://')
  return <div className="settings-invite">
    {link ? <>
      {primary.length > 1 && <label>Network address
        <select value={link} onChange={e => { select(e.target.value); setCopied(false) }}>
          {primary.map(a => <option key={a} value={a}>{a.replace(/\/#join=.*$/, '')}</option>)}
        </select>
      </label>}
      <label>Guest link{isHttps ? ' (Secure HTTPS)' : ''}<input readOnly value={link} onFocus={e => e.target.select()} /></label>
      <div className="actions" style={{ flexWrap: 'wrap' }}>
        <button type="button" onClick={async () => {
          try {
            await navigator.clipboard.writeText(link)
            setCopied(true)
            window.setTimeout(() => setCopied(false), 2000)
          } catch { window.prompt('Copy the guest link', link) }
        }}>{copied ? 'Copied!' : 'Copy guest link'}</button>
        {desktop && <button type="button" onClick={() => {
          setOpenError('')
          void post('desktop/open-browser', { url: link }).catch(err => setOpenError(err instanceof Error ? err.message : 'Could not open browser.'))
        }}>Open in Browser</button>}
      </div>
      {openError && <small className="error" role="alert">{openError}</small>}
      {desktop && <small className="settings-note">Opens the guest room URL in your default browser without exposing host/admin tokens.</small>}
      {!isHttps && <small className="settings-note">Browser mic and camera are unavailable over plain HTTP LAN; watch and text chat work offline.</small>}
      {fallback.length > 0 && <div className="invite-fallback">
        <label>HTTP LAN fallback (watch &amp; chat)<input readOnly value={fallback[0]} onFocus={e => e.target.select()} /></label>
        <button type="button" onClick={async () => {
          try {
            await navigator.clipboard.writeText(fallback[0])
            setCopiedFallback(true)
            window.setTimeout(() => setCopiedFallback(false), 2000)
          } catch { window.prompt('Copy the HTTP LAN fallback link', fallback[0]) }
        }}>{copiedFallback ? 'Copied fallback!' : 'Copy HTTP fallback'}</button>
      </div>}
      <a href={desktop ? '/diagnostics.html?desktop=1' : link.replace(/\/#join=.*$/, '') + '/diagnostics.html'} target={desktop ? undefined : '_blank'} rel="noopener">Check guest connection</a>
    </> : <p>No private IPv4 address found. Connect to Wi-Fi and restart the server to share a link.</p>}
  </div>
}

export function RoomSettingsPanel({
  session,
  view,
  disabled,
  busy,
  error,
  logPath,
  onClose,
  onAdmin,
  onSendPlayback,
  onOpenMovie,
  onExitAction,
  setError,
  voiceSettingsSlot,
  cameraSettingsSlot,
  updateSettingsSlot,
  secureSettingsSlot,
  indicatorPrefs,
  onIndicatorPrefsChange,
  systemBAck,
}: {
  session: Session
  view: View
  disabled: boolean
  busy: boolean
  error: string
  logPath: string
  onClose: () => void
  onAdmin: (command: object) => void
  onSendPlayback: (command: PlaybackCommand) => boolean
  onOpenMovie?: () => void
  onExitAction: () => void
  setError: (msg: string) => void
  voiceSettingsSlot?: ReactNode
  cameraSettingsSlot?: ReactNode
  updateSettingsSlot?: ReactNode
  secureSettingsSlot?: ReactNode
  indicatorPrefs?: IndicatorPrefs
  onIndicatorPrefsChange?: (prefs: IndicatorPrefs) => void
  systemBAck?: { id: string; accepted: boolean; error?: string }
}) {
  const waiting = view.waiting ?? []
  const audio = view.movie?.compat
  const tracks = audio?.audioTracks ?? []
  const roomAudio = defaultAudioTrack(tracks, audio?.defaultAudio)
  const [cacheStats, setCacheStats] = useState<CacheStats>()
  const [cacheBusy, setCacheBusy] = useState(false)
  const [cacheNote, setCacheNote] = useState('')
  const [helperSummary, setHelperSummary] = useState<{
    workersActive: boolean
    helpersCount: number
    ownerAuthority: string
    sessionsCount: number
    segmentsRelayed: number
    bytesRelayed: number
    chatRelayed: number
    cpuPct?: number
    workingSetBytes: number
    measuredMbps: number
    telemetryStaleCount: number
    peerReportedCount: number
    overcommittedCount: number
    lossBuffering?: boolean
    inJobCount: number
  }>()
  useEffect(() => {
    if (!session.host) return
    let active = true
    void fetch('/api/cache').then(r => r.ok ? r.json() as Promise<CacheStats> : undefined)
      .then(s => { if (active && s) setCacheStats(s) }).catch(() => {})
    void fetch('/api/helper/status').then(r => r.ok ? r.json() as Promise<{
      workersActive?: boolean
      helpers?: unknown[]
      sessions?: {
        workerAttached?: boolean
        systemAActive?: boolean
        systemBActive?: boolean
        inJobObject?: boolean
        telemetrySource?: string
        telemetryStale?: boolean
        combinedBudget?: { overcommitted?: boolean }
        telemetry?: { cpuPercentMeasured?: number; workingSetBytes?: number; measuredUploadMbps?: number; segmentsRelayed?: number; bytesRelayed?: number; chatMessagesRelayed?: number }
        systemBTelemetry?: { cpuPercentMeasured?: number; workingSetBytes?: number; measuredUploadMbps?: number; segmentsRelayed?: number; bytesRelayed?: number; chatMessagesRelayed?: number }
      }[]
      loss?: { bufferingAdmitted?: boolean }
      authority?: { ownerAuthority?: string }
    }> : undefined)
      .then(h => {
        if (active && h) {
          const sessions = h.sessions ?? []
          const cpuSamples = sessions.flatMap(s => [
            s.systemAActive ? s.telemetry?.cpuPercentMeasured : undefined,
            s.systemBActive ? s.systemBTelemetry?.cpuPercentMeasured : undefined,
          ]).filter((v): v is number => typeof v === 'number')
          // When only System B is active, backend mirrors systemBTelemetry into telemetry;
          // gate telemetry on systemAActive so System B metrics are never double-counted.
          setHelperSummary({
            workersActive: !!h.workersActive,
            helpersCount: h.helpers?.length ?? 0,
            ownerAuthority: h.authority?.ownerAuthority ?? 'go-room-owner',
            sessionsCount: sessions.length,
            segmentsRelayed: sessions.reduce((acc, s) => acc + (s.systemAActive ? (s.telemetry?.segmentsRelayed ?? 0) : 0) + (s.systemBTelemetry?.segmentsRelayed ?? 0), 0),
            bytesRelayed: sessions.reduce((acc, s) => acc + (s.systemAActive ? (s.telemetry?.bytesRelayed ?? 0) : 0) + (s.systemBTelemetry?.bytesRelayed ?? 0), 0),
            chatRelayed: sessions.reduce((acc, s) => acc + (s.systemAActive ? (s.telemetry?.chatMessagesRelayed ?? 0) : 0) + (s.systemBTelemetry?.chatMessagesRelayed ?? 0), 0),
            cpuPct: cpuSamples.length > 0 ? cpuSamples.reduce((a, b) => a + b, 0) : undefined,
            workingSetBytes: sessions.reduce((acc, s) => acc + (s.systemAActive ? (s.telemetry?.workingSetBytes ?? 0) : 0) + (s.systemBTelemetry?.workingSetBytes ?? 0), 0),
            measuredMbps: sessions.reduce((acc, s) => acc + (s.systemAActive ? (s.telemetry?.measuredUploadMbps ?? 0) : 0) + (s.systemBTelemetry?.measuredUploadMbps ?? 0), 0),
            telemetryStaleCount: sessions.filter(s => s.telemetryStale).length,
            peerReportedCount: sessions.filter(s => s.telemetrySource === 'peer-reported').length,
            overcommittedCount: sessions.filter(s => s.combinedBudget?.overcommitted).length,
            lossBuffering: h.loss?.bufferingAdmitted,
            inJobCount: sessions.filter(s => s.inJobObject).length,
          })
        }
      }).catch(() => {})
    return () => { active = false }
  }, [session.host])
  async function updateCacheLimit(mib: number) {
    setCacheBusy(true); setCacheNote(''); setError('')
    try {
      const next = await post<CacheStats>('cache/limit', { cacheLimitMiB: mib })
      setCacheStats(next)
      setCacheNote(`Limit saved (${mib} MiB).`)
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not update cache limit.') }
    finally { setCacheBusy(false) }
  }
  async function clearUnusedCache() {
    setCacheBusy(true); setCacheNote(''); setError('')
    try {
      const res = await post<ClearCacheResult>('cache/clear')
      const next = await fetch('/api/cache').then(r => r.ok ? r.json() as Promise<CacheStats> : undefined).catch(() => undefined)
      if (next) setCacheStats(next)
      const reclaimed = formatMiB(res.reclaimedBytes)
      setCacheNote(res.reclaimedBytes > 0 ? `Cleared ${reclaimed} of unused cache.` : 'No unused cache files to clear.')
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not clear cache.') }
    finally { setCacheBusy(false) }
  }
  return <section
    className="settings-panel"
    aria-label="Room settings"
    onPointerDown={event => event.stopPropagation()}
    onPointerUp={event => event.stopPropagation()}
    onClick={event => event.stopPropagation()}
    onKeyDown={event => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        onClose()
      }
    }}
  >
    <div className="settings-heading">
      <h2>Room settings</h2>
      <button type="button" aria-label="Close settings" onClick={onClose}>×</button>
    </div>
    <div className="settings-body">
      {error && <p className="error" role="alert">{error}</p>}

      {session.host && <section className="settings-section" aria-label="Invite and network">
        <h3>Invite &amp; network</h3>
        <GuestInvite addresses={session.addresses} secureAddresses={session.secureAddresses} mode={session.mode} code={view.code!} />
      </section>}

      {session.host && <section className="settings-section" aria-label="Access and join requests">
        <h3>Access &amp; approvals</h3>
        <label className="approval">
          <span>Require approval<small>{view.approval ? 'Review each new join request.' : 'New guests enter immediately.'}</small></span>
          <input type="checkbox" role="switch" checked={!!view.approval} disabled={disabled}
            onChange={event => onAdmin({ action: 'policy', approval: event.target.checked })} />
        </label>
        <label className="approval">
          <span>Lock room<small data-testid="room-lock-status">{view.locked ? 'Locked — new joins disabled (current members stay connected).' : 'Unlocked — new guests can join.'}</small></span>
          <input type="checkbox" role="switch" aria-label="Lock room" checked={!!view.locked} disabled={disabled}
            onChange={event => onAdmin({ action: 'lock', locked: event.target.checked })} />
        </label>
        <div className="settings-pending">
          <h4 aria-live="polite">Join requests <span>{waiting.length}</span></h4>
          {waiting.length === 0 ? <p>No one is waiting.</p> :
            <ul>{waiting.map(member => <SettingsPerson key={member.id} member={member} busy={disabled}
              decide={action => onAdmin({ action, id: member.id })} />)}</ul>}
        </div>
      </section>}

      {session.host && <section className="settings-section" aria-label="Room permissions">
        <h3>Room permissions</h3>
        <label className="approval">
          <span>Everyone can control playback</span>
          <input type="checkbox" checked={!!view.control?.everyone} disabled={disabled}
            onChange={e => onSendPlayback({ action: 'control-all', allowed: e.target.checked })} />
        </label>
        <label className="approval">
          <span>Everyone can send chat</span>
          <input type="checkbox" checked={view.chat?.enabled !== false} disabled={disabled}
            onChange={e => onSendPlayback({ action: 'chat-all', allowed: e.target.checked })} />
        </label>
        <label className="approval">
          <span>
            System A Automatic Movie Helpers
            <small data-testid="system-a-status">
              {view.systemAEnabled
                ? 'Host policy ON — multi-PC relay workers are not active in this build (policy & idle gate only).'
                : 'OFF by default — participation alone never starts movie-relay jobs.'}
            </small>
          </span>
          <input type="checkbox" role="switch" aria-label="System A Automatic Movie Helpers" data-testid="system-a-toggle"
            checked={!!view.systemAEnabled} disabled={disabled}
            onChange={e => onSendPlayback({ action: 'system-a', enabled: e.target.checked })} />
        </label>
        <p className="settings-note" data-testid="helper-authority-note">
          Host authority: Go room owner. No active System A/B relay workers run in this build; Windows System A eligibility cannot be switched off individually while participating (leave or close to stop).
        </p>
        <p className="settings-note" data-testid="helper-telemetry-summary">
          {helperSummary
            ? (helperSummary.workersActive
                ? `Tracked helpers: ${helperSummary.helpersCount} · Active relay workers: ${helperSummary.inJobCount} (Job Object) · Relayed: ${helperSummary.segmentsRelayed} seg (${formatMiB(helperSummary.bytesRelayed)})${helperSummary.chatRelayed > 0 ? ` · Chat verified: ${helperSummary.chatRelayed}` : ''}${helperSummary.cpuPct !== undefined ? ` · Observed CPU: ${helperSummary.cpuPct.toFixed(1)}%` : ''}${helperSummary.workingSetBytes > 0 ? ` · WS: ${formatMiB(helperSummary.workingSetBytes)}` : ''}${helperSummary.measuredMbps > 0 ? ` · Rate: ${helperSummary.measuredMbps.toFixed(2)} Mbps` : ''}${helperSummary.peerReportedCount > 0 ? ` · Peer-reported: ${helperSummary.peerReportedCount}` : ''}${helperSummary.telemetryStaleCount > 0 ? ` · Stale: ${helperSummary.telemetryStaleCount}` : ''}${helperSummary.overcommittedCount > 0 ? ` · Overcommitted: ${helperSummary.overcommittedCount}` : ''}.`
                : `Tracked helpers: ${helperSummary.helpersCount} · Active relay workers: 0 · No active worker telemetry.${helperSummary.lossBuffering ? ' Direct host fallback active (buffering possible).' : ''}`)
            : 'Loading helper status…'}
        </p>
      </section>}

      <section className="settings-section" aria-label="Media Permissions">
        <h3>Media Permissions</h3>
        <fieldset className="media-modes" role="radiogroup" aria-label="Media Permissions">
          <legend className="visually-hidden">Media Permissions</legend>
          {MEDIA_PERMISSION_OPTIONS.map(option => {
            const current = normalizeMediaPermissions(view.mediaPermissions)
            const checked = current === option.value
            return <label key={option.value} className={'media-mode-option' + (checked ? ' selected' : '')}>
              <input
                type="radio"
                name="media-permissions"
                value={option.value}
                checked={checked}
                disabled={!session.host || disabled}
                onChange={() => onSendPlayback({ action: 'media-mode', mode: option.value })}
              />
              <span className="media-mode-copy">
                <strong>{option.label}</strong>
                <small>{option.description}</small>
              </span>
            </label>
          })}
        </fieldset>
        {audio?.multiAudio && roomAudio && (session.host ? <>
          <label className="room-audio">Audio for Everyone (Room Default)
            <select data-testid="room-audio-select" disabled={disabled} value={roomAudio.id}
              onChange={e => onSendPlayback({ action: 'default-audio', movieId: view.movie!.id, id: e.target.value })}>
              {tracks.map(t => <option key={t.id} value={t.id}>
                {formatAudioTrackOption(t)} · {t.codec.toUpperCase()} · Track {t.index + 1}
              </option>)}
            </select>
          </label>
          <p className="settings-note">Everyone follows this audio unless personal switching is allowed and they choose another track.</p>
        </> : <p className="settings-note" data-testid="room-audio-default">Room default: {formatAudioTrackOption(roomAudio)}</p>)}
        <p className="settings-note" data-testid="media-permissions-note">
          {session.host
            ? 'Room policy only (not DRM). Available audio and subtitle options depend on tracks inside the movie.'
            : `Active policy: ${mediaPermissionLabel(view.mediaPermissions)} (managed by the host).`}
        </p>
        {!session.host && <p className="settings-note" data-testid="system-a-guest-status">
          Automatic Movie Helpers (System A): {view.systemAEnabled ? 'Host policy ON (no relay workers active in this build)' : 'OFF (default, host-only)'}.
        </p>}
      </section>

      <section className="settings-section" aria-label="Members">
        <h3>Members <span>{view.members?.length ?? 0}</span></h3>
        <ul>{view.members?.map(member => <SettingsPerson key={member.id} member={member} self={view.self} busy={disabled}
          control={session.host && !member.host && <div className="chat-member-controls">
            <label className="member-control">Playback control
              <select aria-label={`Playback control for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                value={view.control?.overrides?.[member.id] === undefined ? 'inherit' : view.control.overrides[member.id] ? 'allow' : 'deny'}
                onChange={e => onSendPlayback({ action: 'control-member', id: member.id, allowed: e.target.value === 'inherit' ? null : e.target.value === 'allow' })}>
                <option value="inherit">Room default</option><option value="allow">Allow</option><option value="deny">Deny</option>
              </select>
            </label>
            <label className="member-control">Chat send
              <select aria-label={`Chat send for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                value={view.chat?.overrides?.[member.id] === undefined ? 'inherit' : view.chat.overrides[member.id] ? 'allow' : 'deny'}
                onChange={e => onSendPlayback({ action: 'chat-member', id: member.id, allowed: e.target.value === 'inherit' ? null : e.target.value === 'allow' })}>
                <option value="inherit">Room default</option><option value="allow">Allow</option><option value="deny">Deny</option>
              </select>
            </label>
            <label className="member-control">Chat receive
              <select aria-label={`Chat receive for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                value={view.chat?.receiveBlocked?.[member.id] ? 'restrict' : 'allow'}
                onChange={e => onSendPlayback({ action: 'chat-receive', id: member.id, allowed: e.target.value === 'allow' ? null : false })}>
                <option value="allow">Allow</option><option value="restrict">Restrict</option>
              </select>
            </label>
            <button type="button" className="leave compact-btn" disabled={disabled}
              aria-label={`Remove ${member.name} (${member.id.slice(0, 6)})`}
              onClick={() => {
                if (window.confirm(`Remove ${member.name} from this room?`)) {
                  onAdmin({ action: 'kick', id: member.id })
                }
              }}>Remove</button>
          </div>} />)}</ul>
      </section>

      <section className="settings-section" aria-label="Voice and camera">
        <h3>Voice &amp; camera</h3>
        {voiceSettingsSlot || cameraSettingsSlot ? <>
          {voiceSettingsSlot}
          {cameraSettingsSlot}
        </> : <p className="settings-note">Voice and camera controls are planned for Milestones 3B and 3C.</p>}
      </section>

      <SystemBSettingsSection
        isHost={session.host}
        members={view.members ?? []}
        systemAEnabled={!!view.systemAEnabled}
        systemB={view.systemB}
        systemBAck={systemBAck}
        disabled={disabled}
        onSendPlayback={onSendPlayback}
      />

      {indicatorPrefs && onIndicatorPrefsChange && <section className="settings-section" aria-label="Player display">
        <h3>Player display</h3>
        <label className="approval">
          <span>Show floating status indicator<small>Draggable green dot overlay in fullscreen.</small></span>
          <input type="checkbox" role="switch" checked={indicatorPrefs.visible}
            onChange={e => onIndicatorPrefsChange({ ...indicatorPrefs, visible: e.target.checked })} />
        </label>
        {indicatorPrefs.xRatio !== undefined && <button type="button" onClick={() => onIndicatorPrefsChange({ visible: indicatorPrefs.visible })}>
          Reset indicator position
        </button>}
      </section>}

      {session.host && <section className="settings-section" aria-label="Storage and cache">
        <h3>Storage &amp; cache</h3>
        <label className="member-control">Compatibility cache limit
          <select aria-label="Compatibility cache limit" disabled={cacheBusy || disabled}
            value={cacheStats?.cacheLimitMiB ?? 512}
            onChange={e => void updateCacheLimit(Number(e.target.value))}>
            <option value={256}>256 MiB — Low storage</option>
            <option value={512}>512 MiB — Recommended</option>
            <option value={1024}>1024 MiB — High bitrate</option>
          </select>
        </label>
        <div className="log-location">
          <small>Temporary movie cache (uses only what playback needs)</small>
          <p>{cacheStats ? `${formatMiB(cacheStats.usedBytes)} used of ${cacheStats.cacheLimitMiB} MiB` : 'Loading cache usage…'}{cacheStats?.lowDisk ? ' · Low disk space' : ''}</p>
          <small>Location</small>
          <p>{cacheStats?.location || 'Cache unavailable'}</p>
          <div className="actions">
            <button type="button" disabled={cacheBusy || disabled} onClick={() => void clearUnusedCache()}>
              {cacheBusy ? 'Working…' : 'Clear Unused Cache'}
            </button>
            {desktop && <button type="button" disabled={!cacheStats?.location || disabled}
              onClick={() => void post('desktop/open-cache').catch(err => setError(err instanceof Error ? err.message : 'Could not open cache folder.'))}>
              Open Folder
            </button>}
          </div>
          {cacheNote && <small role="status">{cacheNote}</small>}
        </div>
      </section>}

      <section className="settings-section" aria-label="Logs and diagnostics">
        <h3>Logs &amp; diagnostics</h3>
        {session.host && <div className="log-location">
          <small>Operational log (IST)</small>
          <p>{logPath || 'Log unavailable'}</p>
          {desktop && <button type="button" disabled={!logPath || disabled}
            onClick={() => void post('desktop/open-logs').catch(err => setError(err instanceof Error ? err.message : 'Could not open logs.'))}>
            Open Logs
          </button>}
        </div>}
        <a href={desktop ? '/diagnostics.html?desktop=1' : '/diagnostics.html'} target={desktop ? undefined : '_blank'} rel="noopener">
          Check this connection
        </a>
      </section>

      {updateSettingsSlot}

      {session.host && secureSettingsSlot && <details className="settings-section settings-advanced" aria-label="Advanced settings">
        <summary>Advanced</summary>
        {secureSettingsSlot}
      </details>}

      <section className="settings-section settings-actions" aria-label="Room actions">
        {session.host && desktop && onOpenMovie && <button type="button" disabled={busy} onClick={onOpenMovie}>Open Movie</button>}
        <button type="button" disabled={busy} className="leave" onClick={onExitAction}>
          {session.host ? 'End room' : 'Leave room'}
        </button>
      </section>
    </div>
  </section>
}
