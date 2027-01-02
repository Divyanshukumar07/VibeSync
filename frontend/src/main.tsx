import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { createRoot } from 'react-dom/client'
import { createPortal } from 'react-dom'
import { clearGuest, desktop, local, message, post, restoreGuest, saveGuest, useLive, type Session, type View } from './client'
import { clearInviteFromUrl, loadDisplayName, parseInvite, saveDisplayName, validateDisplayName, type InviteResult } from './invite'
import './style.css'
import './room.css'
import { MoviePlayer } from './MoviePlayer'
import { restoreNativeFullscreen, toggleFullscreen } from './fullscreen'
import { NotificationsPanel, NotificationsTrigger, useNotifications } from './Notifications'
import { ChatPanel, ChatTrigger, useChat } from './Chat'
import { RoomSettingsPanel } from './RoomSettings'
import { loadIndicatorPrefs, saveIndicatorPrefs, type IndicatorPrefs } from './indicator'
import { useVoice, VoiceAudioElements, VoiceDockButtons, VoiceSettingsSection } from './Voice'
import { CameraDockButton, CameraFloatingLayer, CameraSettingsSection, CameraStrip, useCamera } from './Camera'
import { UpdateBanner, UpdateSettingsSection, useDesktopUpdates } from './UpdateStatus'
import { ConnectionModePicker, SecureGuestAccessSection, SecureSettingsModal, useSecureStatus } from './SecureAccess'
import { SystemAConsentDialog, useSystemAConsent } from './SystemAConsent'
import type { ConnectionMode } from './secureUtils'

function Approval({ checked, change, disabled }: {
  checked: boolean; change: (value: boolean) => void; disabled?: boolean
}) {
  return <label className="approval">
    <span>Require approval<small>{checked ? 'Review each new join request.' : 'New guests enter immediately.'}</small></span>
    <input type="checkbox" role="switch" checked={checked} disabled={disabled}
      onChange={event => change(event.target.checked)} />
  </label>
}

function Home({
  invite,
  enter,
  onClearInvite,
}: {
  invite: InviteResult
  enter: (session: Session) => void
  onClearInvite: () => void
}) {
  const inviteCode = invite.status === 'valid' ? invite.code : ''
  const [savedName, setSavedName] = useState(() => loadDisplayName())
  const [manualMode, setManualMode] = useState(false)
  const [editingName, setEditingName] = useState(false)
  const [create, mode] = useState(() => local && invite.status !== 'valid' && invite.status !== 'invalid')
  const [name, setName] = useState(() => loadDisplayName())
  const [code, setCode] = useState('')
  const [address, setAddress] = useState('')
  const [manualAddress, setManualAddress] = useState(false)
  const [approval, setApproval] = useState(true)
  const [roomMode, setRoomMode] = useState<ConnectionMode>('offline-lan')
  const [secureModalOpen, setSecureModalOpen] = useState(false)
  const secure = useSecureStatus(local && create)
  const [error, setError] = useState(() => invite.status === 'invalid' ? invite.reason : '')
  const [busy, setBusy] = useState(false)
  const [autoFailed, setAutoFailed] = useState(false)
  const autoAttemptedRef = useRef('')
  const attemptSeqRef = useRef(0)

  // Reset onboarding state whenever a different invitation URL is opened.
  useEffect(() => {
    attemptSeqRef.current += 1
    setManualMode(false)
    setEditingName(false)
    setAutoFailed(false)
    setBusy(false)
    if (invite.status === 'invalid') {
      setError(invite.reason)
      mode(false)
      setCode('')
    } else if (invite.status === 'valid') {
      setError('')
      mode(false)
      setCode('')
    } else {
      setError('')
    }
  }, [invite])

  const performJoin = useCallback(async (targetCode: string, rawName: string, isAuto: boolean) => {
    const validName = validateDisplayName(rawName)
    if (!validName) {
      setError('Use a name of 1–32 characters without control characters.')
      if (isAuto) { setAutoFailed(true); setEditingName(true) }
      return
    }
    const seq = ++attemptSeqRef.current
    setBusy(true)
    setError('')
    try {
      // Verify sessionStorage before creating a join request that could not survive reload.
      saveGuest('')
      const { token } = await post<{ token: string }>(
        desktop ? 'desktop/join' : 'join',
        desktop ? { name: validName, code: targetCode, address } : { name: validName, code: targetCode },
      )
      if (seq !== attemptSeqRef.current) {
        // User cancelled or switched invite while this join was in flight; release the ghost request.
        void post(desktop ? 'desktop/leave' : 'leave', { token }).catch(() => {})
        return
      }
      try {
        saveGuest(token, desktop)
      } catch (err) {
        void post(desktop ? 'desktop/leave' : 'leave', { token }).catch(() => {})
        throw err
      }
      saveDisplayName(validName)
      setSavedName(validName)
      clearInviteFromUrl()
      enter({ host: false, token, remote: desktop })
    } catch (err) {
      if (seq !== attemptSeqRef.current) return
      setError(message(err))
      if (isAuto) setAutoFailed(true)
      if (desktop) setManualAddress(true)
    } finally {
      if (seq === attemptSeqRef.current) setBusy(false)
    }
  }, [address, enter])

  // CASE A: Valid invite link + saved display name -> auto-join once per invite code.
  useEffect(() => {
    if (invite.status !== 'valid' || !savedName || manualMode || editingName || autoFailed) return
    if (autoAttemptedRef.current === invite.code) return
    autoAttemptedRef.current = invite.code
    void performJoin(invite.code, savedName, true)
  }, [invite, savedName, manualMode, editingName, autoFailed, performJoin])

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (!create && !manualMode && inviteCode) {
      await performJoin(inviteCode, name, false)
      return
    }
    if (create) {
      const validName = validateDisplayName(name)
      if (!validName) {
        setError('Use a name of 1–32 characters without control characters.')
        return
      }
      setBusy(true)
      setError('')
      try {
        const data = await post<{ addresses: string[] | null; secureAddresses?: string[] | null; mode?: ConnectionMode }>('create', { name: validName, approval, mode: roomMode })
        saveDisplayName(validName)
        setSavedName(validName)
        enter({ host: true, addresses: data.addresses ?? [], secureAddresses: data.secureAddresses ?? undefined, mode: data.mode ?? roomMode })
      } catch (err) {
        setError(message(err))
      } finally {
        setBusy(false)
      }
      return
    }
    await performJoin(code.trim().toUpperCase(), name, false)
  }

  function switchToManual() {
    attemptSeqRef.current += 1
    setBusy(false)
    setManualMode(true)
    setEditingName(false)
    setAutoFailed(false)
    setError('')
    mode(false)
    clearInviteFromUrl()
    onClearInvite()
  }

  const inviteActive = invite.status === 'valid' && !manualMode
  // CASE A in progress: minimal status view without asking for code or name again.
  const autoJoining = inviteActive && Boolean(savedName) && !editingName && !autoFailed

  return <main className="home">
    <section className="intro">
      <h1>Your room.<br /><em>Your people.</em></h1>
      <p>Get everyone together on the same Wi-Fi.<br />No accounts or internet needed.</p>
      <img src="/night.svg" alt="" />
    </section>
    {autoJoining ? <section className="panel entry" aria-label="Joining room">
      <h2>Joining room…</h2>
      <p className="note">Joining as <strong>{savedName}</strong> using your invitation link.</p>
      <div className="actions" style={{ justifyContent: 'center', flexWrap: 'wrap' }}>
        <button type="button" onClick={() => {
          attemptSeqRef.current += 1
          setBusy(false)
          setEditingName(true)
          setError('')
        }}>Change name</button>
        <button type="button" onClick={switchToManual}>Enter code manually</button>
      </div>
    </section> : <form className="panel entry" onSubmit={submit}>
      {inviteActive ? <>
        <h2>You’re invited</h2>
        <p className="note" style={{ textAlign: 'left', marginTop: 0 }}>
          {error ? 'Update your display name or retry with this invitation link.' : 'Enter your display name to join using this invitation link.'}
        </p>
      </> : local ? <div className="modes">
        {[true, false].map(option => <button type="button" key={String(option)} disabled={busy}
          aria-pressed={option === create} onClick={() => { mode(option); setError('') }}>
          {option ? desktop ? 'Host room' : 'Create room' : 'Join room'}
        </button>)}
      </div> : <h2>Join a room</h2>}
      <label>Display name
        <input required autoComplete="nickname" placeholder="Enter your name" maxLength={32}
          autoFocus={inviteActive && !savedName}
          value={name} onChange={e => setName(e.target.value)} />
      </label>
      {!inviteActive && (create ? <>
        <Approval checked={approval} change={setApproval} />
        <ConnectionModePicker
          value={roomMode}
          onChange={nextMode => { setRoomMode(nextMode); setError(''); if (nextMode === 'secure-https') void secure.refresh() }}
          secureStatus={secure.status}
          onOpenSettings={() => setSecureModalOpen(true)}
          disabled={busy}
        />
      </> :
        <label>Room code
          <input required autoComplete="off" spellCheck="false" placeholder="8-character code"
            minLength={8} maxLength={8} value={code} onChange={e => setCode(e.target.value.trim().toUpperCase())} />
        </label>)}
      {desktop && !create && <>
        <button type="button" onClick={() => setManualAddress(!manualAddress)}>{manualAddress ? 'Hide LAN address' : 'Enter LAN address manually'}</button>
        {manualAddress && <label>Host LAN address
          <input autoComplete="off" placeholder="192.168.1.5:8787" value={address} onChange={e => setAddress(e.target.value)} />
          <small>Leave empty to find the room on this network.</small>
        </label>}
      </>}
      {error && <p className="error" role="alert">{error}</p>}
      <button className="primary" disabled={busy || !name.trim() || (!create && !inviteActive && code.trim().length !== 8)}>
        {busy ? 'Connecting…' : create ? 'Create room' : autoFailed && savedName === name.trim() ? 'Try again' : 'Join room'}
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
          <path d="M4 12h16m-7-7 7 7-7 7" /></svg>
      </button>
      {inviteActive && <button type="button" onClick={switchToManual}>Enter code manually</button>}
      <small className="note">{create ? 'Only you can manage this room.' : 'Your display name is saved on this browser for future rooms.'}</small>
      <a className="note" href={desktop ? '/diagnostics.html?desktop=1' : '/diagnostics.html'} target={desktop ? undefined : '_blank'} rel="noopener">Check this connection</a>
    </form>}
    {secureModalOpen && <SecureSettingsModal
      status={secure.status}
      onStatusChange={secure.setStatus}
      onClose={() => { setSecureModalOpen(false); void secure.refresh() }}
    />}
  </main>
}

function Room({ session, exit, headerCodeEl, headerExitEl, updates }: {
  session: Session
  exit: () => void
  headerCodeEl: HTMLDivElement | null
  headerExitEl: HTMLDivElement | null
  updates: ReturnType<typeof useDesktopUpdates>
}) {
  const { view, connected, clockOffset, sendPlayback, seekAck, chatFeed, chatAck, sendChat, voiceSignal, voiceAck, sendVoiceState, sendVoiceSignal, cameraSignal, cameraAck, sendCameraState, sendCameraSignal, systemBAck } = useLive(session)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [codeCopied, setCodeCopied] = useState(false)
  const [indicatorPrefs, setIndicatorPrefs] = useState<IndicatorPrefs>(() => loadIndicatorPrefs())
  const updateIndicatorPrefs = (next: IndicatorPrefs) => {
    setIndicatorPrefs(next)
    saveIndicatorPrefs(next)
  }
  const notificationState = useNotifications(view?.notifications)
  const chatState = useChat({ feed: chatFeed, chatAck, chatState: view?.chat, selfId: view?.self, sendChat })
  const voiceState = useVoice({ view, connected, sendVoiceState, sendVoiceSignal, voiceSignal, voiceAck })
  const cameraState = useCamera({ view, connected, sendCameraState, sendCameraSignal, cameraSignal, cameraAck })
  const secure = useSecureStatus(session.host)
  const effectiveSession = useMemo<Session>(() => (
    session.host && secure.status ? { ...session, secureAddresses: secure.status.httpsAddresses } : session
  ), [session, secure.status])
  const selectedAt = useMemo(() => Date.now(), [view?.movie?.id])
  const [logPath, setLogPath] = useState('')
  useEffect(() => {
    if (session.host) void post<{path: string}>('logs').then(result => setLogPath(result.path)).catch(() => {})
  }, [session.host])

  // Close topmost open overlay before Escape exits fullscreen, even when focus is on body/video.
  useEffect(() => {
    function onEscape(event: KeyboardEvent) {
      if (event.key !== 'Escape') return
      if (settingsOpen) {
        event.preventDefault()
        event.stopImmediatePropagation()
        setSettingsOpen(false)
      } else if (notificationState.open) {
        event.preventDefault()
        event.stopImmediatePropagation()
        notificationState.close()
      } else if (document.querySelector('[data-cc-open="true"]')) {
        // Let SubtitleMenu's capture listener close the CC popover before closing chat or fullscreen.
        return
      } else if (chatState.open) {
        event.preventDefault()
        event.stopImmediatePropagation()
        chatState.close()
      }
    }
    window.addEventListener('keydown', onEscape, true)
    return () => window.removeEventListener('keydown', onEscape, true)
  }, [settingsOpen, notificationState, chatState])

  const disabled = busy || !connected
  async function send(command: object) {
    setBusy(true)
    setError('')
    try {
      if (session.host) await post('admin', command)
      else { await post(session.remote ? 'desktop/leave' : 'leave', { token: session.token }); exit() }
    } catch (err) { setError(message(err)) }
    finally { setBusy(false) }
  }
  async function openMoviePicker() {
    setBusy(true); setError('')
    try {
      const response = await fetch('/api/desktop/open', { method: 'POST' })
      if (!response.ok) throw new Error((await response.json()).error || 'Cannot open movie.')
    } catch (err) { setError(message(err)) } finally { setBusy(false) }
  }
  function exitAction() {
    if (session.host) {
      if (window.confirm('End this room for everyone?')) void send({ action: 'end' })
    } else if (!connected) exit()
    else void send({})
  }
  const leave = <button type="button" disabled={busy} className="leave compact-btn" onClick={exitAction}>
    {session.host ? 'End room' : view?.status === 'pending' ? 'Cancel request' : 'Leave room'}
  </button>

  const feedback = <>
    {!connected && <p role="status">Connecting to the host… Check that you’re on the same network.</p>}
    {error && <p className="error" role="alert">{error}</p>}
  </>
  if (!view || view.status !== 'admitted') {
    const titles: Record<Exclude<View['status'], 'admitted'>, string> = {
      pending: 'Waiting for host approval', expired: 'Session unavailable', ended: 'Room closed', rejected: 'Request declined', kicked: 'Removed from room',
    }
    const waiting = view?.status === 'pending'
    return <main className="panel notice">
      <h2 role="status">{view && view.status !== 'admitted' ? titles[view.status] : 'Opening room'}</h2>
      {waiting && <p>Keep this tab open. You’ll enter automatically if the host accepts.</p>}
      {feedback}
      {waiting ? leave : <button onClick={exit}>Back to home</button>}
    </main>
  }
  const waiting = view.waiting ?? []
  const pendingCount = session.host ? waiting.length : 0

  // Single launcher set shared across windowed dock, fullscreen overlay dock, and no-movie dock.
  const dockLaunchers = <>
    <ChatTrigger state={chatState} />
    <NotificationsTrigger state={notificationState} pendingCount={pendingCount} />
    <button
      type="button"
      className="dock-icon settings-trigger"
      aria-label={`Settings${pendingCount ? `, ${pendingCount} pending` : ''}`}
      aria-expanded={settingsOpen}
      onClick={() => setSettingsOpen(open => !open)}
    >
      <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
        <circle cx="12" cy="12" r="3" />
        <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
      </svg>
      {pendingCount > 0 && <span className="pending-badge" data-testid="pending-unread">{pendingCount}</span>}
    </button>
  </>

  // Tiny independent green dots that stay visible in fullscreen even when idle controls fade.
  const quietIndicators = <>
    {chatState.unread > 0 && <button type="button" className="quiet-dot" data-testid="quiet-chat-dot" aria-label={`Unread chat (${chatState.unread})`} onClick={chatState.openPanel} />}
    {notificationState.unread > 0 && <button type="button" className="quiet-dot" data-testid="quiet-notification-dot" aria-label={`Unread notifications (${notificationState.unread})`} onClick={notificationState.openPanel} />}
    {pendingCount > 0 && <button type="button" className="quiet-dot pending" data-testid="quiet-pending-dot" aria-label={`${pendingCount} pending join request${pendingCount === 1 ? '' : 's'}`} onClick={notificationState.openPanel} />}
  </>

  // Active floating panels (Notifications, Settings) render inside .watch-shell so fullscreen includes them.
  const overlays = <>
    <NotificationsPanel state={notificationState} waiting={waiting} disabled={disabled} error={error}
      decide={session.host ? (id, action) => void send({ action, id }) : undefined} />
    {settingsOpen && <RoomSettingsPanel
      session={effectiveSession}
      view={view}
      disabled={disabled}
      busy={busy}
      error={error}
      logPath={logPath}
      onClose={() => setSettingsOpen(false)}
      onAdmin={command => void send(command)}
      onSendPlayback={sendPlayback}
      onOpenMovie={session.host && desktop && !view.movie ? () => void openMoviePicker() : undefined}
      onExitAction={exitAction}
      setError={setError}
      voiceSettingsSlot={<VoiceSettingsSection state={voiceState} isHost={session.host} disabled={disabled} onSendPlayback={sendPlayback} />}
      cameraSettingsSlot={<CameraSettingsSection state={cameraState} isHost={session.host} disabled={disabled} onSendPlayback={sendPlayback} />}
      updateSettingsSlot={<UpdateSettingsSection state={updates} />}
      secureSettingsSlot={session.host ? <SecureGuestAccessSection status={secure.status} onStatusChange={secure.setStatus} /> : undefined}
      indicatorPrefs={indicatorPrefs}
      onIndicatorPrefsChange={updateIndicatorPrefs}
      systemBAck={systemBAck}
    />}
  </>

  const cameraStrip = <CameraStrip state={cameraState} />

  // Keep MoviePlayer mounted during brief WS blips so buffer, volume, subtitles,
  // and fullscreen survive reconnects; unmount immediately on closure/leave/auth loss.
  const movieReady = Boolean(view.movie && view.playback)
  const headerRoomControl = session.host && view.code ? <div className="room-code-pill">
    <span>Code</span>
    <strong data-testid="room-code">{view.code}</strong>
    <button type="button" onClick={async () => {
      try {
        await navigator.clipboard.writeText(view.code!)
        setCodeCopied(true)
        window.setTimeout(() => setCodeCopied(false), 2000)
      } catch { window.prompt('Copy the room code', view.code!) }
    }}>{codeCopied ? 'Copied!' : 'Copy Code'}</button>
  </div> : <span className="room-status-pill">{view.members?.length ?? 1} watching</span>
  return <main className="room room-compact">
    {headerCodeEl && createPortal(headerRoomControl, headerCodeEl)}
    {headerExitEl && createPortal(leave, headerExitEl)}
    {feedback}
    {!connected && movieReady && <p className="voice-banner" role="status">Reconnecting to room… Playback state will sync automatically.</p>}
    <VoiceAudioElements state={voiceState} />
    <div className="watch-shell">
      {voiceState.autoplayBlocked && <div className="voice-banner" role="status"><span>Voice playback paused</span><button type="button" className="primary" onClick={voiceState.enableAutoplayAudio}>Enable Audio</button></div>}
      <div className={'watch-grid' + (chatState.open ? (chatState.layout === 'floating' ? ' chat-floating' : ' chat-open') : '')}>
        <div className="watch-main" ref={cameraState.bindContainer}>
          {movieReady ? <MoviePlayer
            key={view.movie!.id}
            movie={view.movie!}
            management={session.host ? {
              selectedAt, busy: disabled,
              stop: () => void send({ action: 'stop-movie', id: view.movie!.id }),
              change: desktop ? () => void openMoviePicker() : undefined,
            } : undefined}
            session={session}
            playback={view.playback!}
            allowed={!!view.control?.allowed}
            atomicToggle={view.control?.toggle}
            mediaPermissions={view.mediaPermissions}
            clockOffset={clockOffset}
            send={sendPlayback}
            seekAck={seekAck}
            dockLaunchers={dockLaunchers}
            dockMediaSlot={<><VoiceDockButtons state={voiceState} connected={connected} /><CameraDockButton state={cameraState} connected={connected} /></>}
            quietIndicators={quietIndicators}
            indicatorPrefs={indicatorPrefs}
            onIndicatorPrefsChange={updateIndicatorPrefs}
            outputDeviceId={voiceState.selectedOutputId}
            onOutputFallback={voiceState.handleOutputFallback}
          /> : <>
            <section className="no-movie-stage" aria-label="Waiting for movie">
              <h1>{view.movie ? 'Reconnecting to movie…' : 'Waiting for movie'}</h1>
              <p>{view.movie ? 'Reconnect to resume synchronized playback.' : session.host ? (desktop ? 'Choose a local MP4, M4V, WebM or MKV movie. Playback depends on each device’s codecs.' : 'Select a movie in the Windows desktop app to start watching.') : 'The host hasn’t started a movie yet. Chat and room settings are ready below.'}</p>
              {session.host && desktop && !view.movie && <button type="button" className="primary" disabled={busy} onClick={() => void openMoviePicker()}>Open Movie</button>}
            </section>
            <div className="no-movie-dock">
              <span className="no-movie-dock-hint">{view.members?.length ?? 1} in room{pendingCount > 0 ? ` · ${pendingCount} waiting` : ''}</span>
              <div className="dock-launchers"><VoiceDockButtons state={voiceState} connected={connected} /><CameraDockButton state={cameraState} connected={connected} />{dockLaunchers}</div>
            </div>
          </>}
          {cameraStrip}
          <CameraFloatingLayer state={cameraState} />
        </div>
        <aside className="watch-side" aria-label="Room chat column">
          <ChatPanel state={chatState} connected={connected} />
        </aside>
      </div>
      {overlays}
    </div>
  </main>
}

function App() {
  useEffect(restoreNativeFullscreen, [])
  const [invite, setInvite] = useState<InviteResult>(() => parseInvite(location.search, location.hash))
  const [session, enter] = useState<Session | undefined>(() => {
    if (parseInvite(location.search, location.hash).status === 'valid') return undefined
    return restoreGuest()
  })
  const [loading, setLoading] = useState(() => local && invite.status === 'none' && !session)
  const [failed, setFailed] = useState(false)
  const [closing, setClosing] = useState(false)
  const [headerCodeEl, setHeaderCodeEl] = useState<HTMLDivElement | null>(null)
  const [headerExitEl, setHeaderExitEl] = useState<HTMLDivElement | null>(null)
  const updates = useDesktopUpdates()
  const consent = useSystemAConsent()
  useEffect(() => {
    const onHashChange = () => {
      const next = parseInvite(location.search, location.hash)
      if (next.status !== 'none') {
        setInvite(next)
        if (next.status === 'valid') enter(prev => prev?.host ? prev : undefined)
      }
    }
    window.addEventListener('hashchange', onHashChange)
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [])
  useEffect(() => {
    let timer = 0
    const onClosing = () => {
      window.clearTimeout(timer)
      // Show only if cleanup takes noticeable time; never delay exit artificially.
      timer = window.setTimeout(() => setClosing(true), 300)
    }
    window.addEventListener('vibesync-closing', onClosing)
    return () => { window.removeEventListener('vibesync-closing', onClosing); window.clearTimeout(timer) }
  }, [])
  useEffect(() => {
    if (!loading) return
    post<{active: boolean; addresses?: string[]; secureAddresses?: string[]}>('host').then(data => {
      if (data.active) enter({ host: true, addresses: data.addresses ?? [], secureAddresses: data.secureAddresses })
    }).catch(() => setFailed(true)).finally(() => setLoading(false))
  }, [loading])

  return <>
    <header><div className="brand"><img src="/mark.svg" alt="" />VibeSync</div>
      <div className="actions header-actions">
        <div className="header-room-slot" ref={setHeaderCodeEl} />
        <div className="lan"><i />Local network</div>
        <button type="button" className="fullscreen" onClick={() => void toggleFullscreen().catch(() => {})}>Fullscreen</button>
        <div className="header-exit-slot" ref={setHeaderExitEl} />
      </div></header>
    <UpdateBanner state={updates} />
    {closing ? <main className="panel notice" role="status"><h2>Closing VibeSync</h2><p>Cleaning temporary movie files…</p></main> :
      !consent.checked ? <main>Opening VibeSync…</main> :
      consent.required && consent.status ? <SystemAConsentDialog status={consent.status} onAccepted={consent.setStatus} /> :
      loading ? <main>Opening VibeSync…</main> : failed ?
      <main className="panel notice">Cannot reach the server. <button onClick={() => location.reload()}>Retry</button></main> :
      session ? <Room session={session} headerCodeEl={headerCodeEl} headerExitEl={headerExitEl} updates={updates} exit={() => {
        clearGuest()
        const exitTo = () => {
          setInvite(parseInvite(location.search, location.hash))
          enter(undefined)
        }
        if (!session.host && session.remote) void post('desktop/leave').catch(() => {}).finally(exitTo)
        else exitTo()
      }} /> : <Home invite={invite} enter={enter} onClearInvite={() => setInvite({ status: 'none' })} />}
  </>
}

createRoot(document.getElementById('root')!).render(<App />)
