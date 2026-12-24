import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { createRoot } from 'react-dom/client'
import { clearGuest, desktop, local, message, post, restoreGuest, saveGuest, useLive, type Session, type View } from './client'
import './style.css'
import './room.css'
import { MoviePlayer } from './MoviePlayer'
import { restoreNativeFullscreen, toggleFullscreen } from './fullscreen'
import { NotificationsPanel, NotificationsTrigger, useNotifications } from './Notifications'
import { ChatPanel, ChatTrigger, useChat } from './Chat'
import { RoomSettingsPanel } from './RoomSettings'
import { useVoice, VoiceAudioElements, VoiceDockButtons, VoiceSettingsSection } from './Voice'

const initialCode = new URLSearchParams(location.hash.slice(1)).get('join')?.toUpperCase().slice(0, 8) || ''

function Approval({ checked, change, disabled }: {
  checked: boolean; change: (value: boolean) => void; disabled?: boolean
}) {
  return <label className="approval">
    <span>Require approval<small>{checked ? 'Review each new join request.' : 'New guests enter immediately.'}</small></span>
    <input type="checkbox" role="switch" checked={checked} disabled={disabled}
      onChange={event => change(event.target.checked)} />
  </label>
}

function Home({ enter }: { enter: (session: Session) => void }) {
  const [create, mode] = useState(local && !initialCode)
  const [name, setName] = useState('')
  const [code, setCode] = useState(initialCode)
  const [address, setAddress] = useState('')
  const [manual, setManual] = useState(false)
  const [approval, setApproval] = useState(true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      if (create) {
        const data = await post<{addresses: string[] | null}>('create', { name, approval })
        enter({ host: true, addresses: data.addresses ?? [] })
      } else {
        // Check storage before creating a request that could not survive reload.
        saveGuest('')
        const { token } = await post<{token: string}>(desktop ? 'desktop/join' : 'join', desktop ? { name, code, address } : { name, code })
        try { saveGuest(token, desktop) } catch (error) {
          void post(desktop ? 'desktop/leave' : 'leave', { token }).catch(() => {})
          throw error
        }
        enter({ host: false, token, remote: desktop })
      }
    } catch (err) { setError(message(err)); if (desktop && !create) setManual(true) }
    finally { setBusy(false) }
  }

  return <main className="home">
    <section className="intro">
      <h1>Your room.<br /><em>Your people.</em></h1>
      <p>Get everyone together on the same Wi-Fi.<br />No accounts or internet needed.</p>
      <img src="/night.svg" alt="" />
    </section>
    <form className="panel entry" onSubmit={submit}>
      {local ? <div className="modes">
        {[true, false].map(option => <button type="button" key={String(option)} disabled={busy}
          aria-pressed={option === create} onClick={() => { mode(option); setError('') }}>
          {option ? desktop ? 'Host room' : 'Create room' : 'Join room'}
        </button>)}
      </div> : <h2>Join a room</h2>}
      <label>Display name
        <input required autoComplete="off" placeholder="Enter your name" maxLength={32}
          value={name} onChange={e => setName(e.target.value)} />
      </label>
      {create ? <Approval checked={approval} change={setApproval} /> :
        <label>Room code
          <input required autoComplete="off" spellCheck="false" placeholder="8-character code"
            minLength={8} maxLength={8} value={code} onChange={e => setCode(e.target.value.trim().toUpperCase())} />
        </label>}
      {desktop && !create && <>
        <button type="button" onClick={() => setManual(!manual)}>{manual ? 'Hide LAN address' : 'Enter LAN address manually'}</button>
        {manual && <label>Host LAN address
          <input autoComplete="off" placeholder="192.168.1.5:8787" value={address} onChange={e => setAddress(e.target.value)} />
          <small>Leave empty to find the room on this network.</small>
        </label>}
      </>}
      {error && <p className="error" role="alert">{error}</p>}
      <button className="primary" disabled={busy || !name.trim() || (!create && code.length !== 8)}>
        {busy ? 'Connecting…' : create ? 'Create room' : 'Join room'}
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
          <path d="M4 12h16m-7-7 7 7-7 7" /></svg>
      </button>
      <small className="note">{create ? 'Only you can manage this room.' : 'Your name is temporary for this room.'}</small>
      <a className="note" href={desktop ? '/diagnostics.html?desktop=1' : '/diagnostics.html'} target={desktop ? undefined : '_blank'} rel="noopener">Check this connection</a>
    </form>
  </main>
}

function Room({ session, exit }: { session: Session; exit: () => void }) {
  const { view, connected, clockOffset, sendPlayback, seekAck, chatFeed, chatAck, sendChat, voiceSignal, voiceAck, sendVoiceState, sendVoiceSignal } = useLive(session)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [codeCopied, setCodeCopied] = useState(false)
  const notificationState = useNotifications(view?.notifications)
  const chatState = useChat({ feed: chatFeed, chatAck, chatState: view?.chat, selfId: view?.self, sendChat })
  const voiceState = useVoice({ view, connected, sendVoiceState, sendVoiceSignal, voiceSignal, voiceAck })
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
      pending: 'Waiting for host approval', expired: 'Session unavailable', ended: 'Room closed', rejected: 'Request declined',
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
      session={session}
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
    />}
  </>

  const cameraStrip = <section className="camera-strip" aria-label="Participant camera area">
    <span className="camera-strip-label">Cameras</span>
    <small>Reserved for participant facecams (Milestone 3C).</small>
  </section>

  // Keep MoviePlayer mounted during brief WS blips so buffer, volume, subtitles,
  // and fullscreen survive reconnects; unmount immediately on closure/leave/auth loss.
  const movieReady = Boolean(view.movie && view.playback)
  return <main className="room room-compact">
    <div className="room-bar">
      <div className="room-bar-left">
        {session.host && view.code ? <div className="room-code-pill">
          <span>Code</span>
          <strong data-testid="room-code">{view.code}</strong>
          <button type="button" onClick={async () => {
            try {
              await navigator.clipboard.writeText(view.code!)
              setCodeCopied(true)
              window.setTimeout(() => setCodeCopied(false), 2000)
            } catch { window.prompt('Copy the room code', view.code!) }
          }}>{codeCopied ? 'Copied!' : 'Copy Code'}</button>
        </div> : <span className="room-status-pill">In the room · {view.members?.length ?? 1} watching</span>}
      </div>
      <div className="room-bar-right">{leave}</div>
    </div>
    {feedback}
    {!connected && movieReady && <p className="voice-banner" role="status">Reconnecting to room… Playback state will sync automatically.</p>}
    <VoiceAudioElements state={voiceState} />
    <div className="watch-shell">
      {voiceState.autoplayBlocked && <div className="voice-banner" role="status"><span>Voice playback paused</span><button type="button" className="primary" onClick={voiceState.enableAutoplayAudio}>Enable Audio</button></div>}
      <div className={'watch-grid' + (chatState.open ? ' chat-open' : '')}>
        <div className="watch-main">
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
            clockOffset={clockOffset}
            send={sendPlayback}
            seekAck={seekAck}
            dockLaunchers={dockLaunchers}
            dockMediaSlot={<VoiceDockButtons state={voiceState} connected={connected} />}
            quietIndicators={quietIndicators}
          /> : <>
            <section className="no-movie-stage" aria-label="Waiting for movie">
              <h1>{view.movie ? 'Reconnecting to movie…' : 'Waiting for movie'}</h1>
              <p>{view.movie ? 'Reconnect to resume synchronized playback.' : session.host ? (desktop ? 'Choose a local MP4, M4V, WebM or MKV movie. Playback depends on each device’s codecs.' : 'Select a movie in the Windows desktop app to start watching.') : 'The host hasn’t started a movie yet. Chat and room settings are ready below.'}</p>
              {session.host && desktop && !view.movie && <button type="button" className="primary" disabled={busy} onClick={() => void openMoviePicker()}>Open Movie</button>}
            </section>
            <div className="no-movie-dock">
              <span className="no-movie-dock-hint">{view.members?.length ?? 1} in room{pendingCount > 0 ? ` · ${pendingCount} waiting` : ''}</span>
              <div className="dock-launchers"><VoiceDockButtons state={voiceState} connected={connected} />{dockLaunchers}</div>
            </div>
          </>}
          {cameraStrip}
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
  const [session, enter] = useState<Session | undefined>(restoreGuest)
  const [loading, setLoading] = useState(local && !initialCode && !session)
  const [failed, setFailed] = useState(false)
  const [closing, setClosing] = useState(false)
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
    post<{active: boolean; addresses?: string[]}>('host').then(data => {
      if (data.active) enter({ host: true, addresses: data.addresses ?? [] })
    }).catch(() => setFailed(true)).finally(() => setLoading(false))
  }, [loading])

  return <>
    <header><div className="brand"><img src="/mark.svg" alt="" />VibeSync</div>
      <div className="actions"><div className="lan"><i />Local network</div>
        <button className="fullscreen" onClick={() => void toggleFullscreen().catch(() => {})}>Fullscreen</button>
      </div></header>
    {closing ? <main className="panel notice" role="status"><h2>Closing VibeSync</h2><p>Cleaning temporary movie files…</p></main> :
      loading ? <main>Opening VibeSync…</main> : failed ?
      <main className="panel notice">Cannot reach the server. <button onClick={() => location.reload()}>Retry</button></main> :
      session ? <Room session={session} exit={() => {
        clearGuest()
        if (!session.host && session.remote) void post('desktop/leave').catch(() => {}).finally(() => enter(undefined))
        else enter(undefined)
      }} /> : <Home enter={enter} />}
  </>
}

createRoot(document.getElementById('root')!).render(<App />)
