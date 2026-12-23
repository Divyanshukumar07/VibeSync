import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { clearGuest, desktop, local, message, post, restoreGuest, saveGuest, useLive, type Member, type Session, type View } from './client'
import './style.css'
import { MoviePlayer } from './MoviePlayer'
import { restoreNativeFullscreen, toggleFullscreen } from './fullscreen'
import { Notifications, useNotifications } from './Notifications'
import { Chat, useChat } from './Chat'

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

function Invite({ addresses, code }: { addresses: string[]; code: string }) {
  const [address, select] = useState(addresses[0])
  const [copied, setCopied] = useState(false)
  const link = address + '/#join=' + code
  return <div className="invite">
    <span>Room code</span><strong>{code}</strong>
    {address ? <>
      {addresses.length > 1 && <label>Network address
        <select value={address} onChange={e => { select(e.target.value); setCopied(false) }}>
          {addresses.map(a => <option key={a}>{a}</option>)}
        </select>
      </label>}
      <label>Guest link<input readOnly value={link} onFocus={e => e.target.select()} /></label>
      <button onClick={async () => {
        try {
          await navigator.clipboard.writeText(link)
          setCopied(true)
          window.setTimeout(() => setCopied(false), 2000)
        } catch { window.prompt('Copy the guest link', link) }
      }}>{copied ? 'Copied!' : 'Copy guest link'}</button>
      <a href={desktop ? '/diagnostics.html?desktop=1' : address + '/diagnostics.html'} target={desktop ? undefined : '_blank'} rel="noopener">Check guest connection</a>
    </> : <p>No private IPv4 address found. Connect to Wi-Fi and restart the server to share a link.</p>}
  </div>
}

function Person({ member, self, decide, busy, control }: {
  member: Member; self?: string; decide?: (action: string) => void; busy: boolean; control?: ReactNode
}) {
  return <li>
    <span className="avatar" aria-hidden="true">{Array.from(member.name)[0]}</span>
    <div className="identity"><bdi>{member.name}</bdi>{self === member.id && ' (you)'}
      <small>{member.host ? 'Host' : '#' + member.id.slice(0, 6)} · {member.online ? 'Online' : 'Offline'}</small>
      {member.device && <small>{member.device.connection} · {member.device.platform}{member.device.browser ? ` · ${member.device.browser} (reported)` : ''}
        {member.device.verifiedLocal ? ' · Verified local app · Potential helper' : member.device.connection.startsWith('Windows app') ? ' · Potential helper candidate (unverified)' : ''}</small>}
    </div>
    {decide && <div className="actions">
      <button disabled={busy} onClick={() => decide('reject')}>Reject</button>
      <button disabled={busy} className="primary" onClick={() => decide('accept')}>Accept</button>
    </div>}
    {control}
  </li>
}

function Room({ session, exit }: { session: Session; exit: () => void }) {
  const { view, connected, clockOffset, sendPlayback, seekAck, chatFeed, chatAck, sendChat } = useLive(session)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const notificationState = useNotifications(view?.notifications)
  const chatState = useChat({ feed: chatFeed, chatAck, chatState: view?.chat, selfId: view?.self, sendChat })
  const [logPath, setLogPath] = useState('')
  useEffect(() => {
    if (session.host) void post<{path: string}>('logs').then(result => setLogPath(result.path)).catch(() => {})
  }, [session.host])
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
  const leave = <button disabled={busy} className="leave" onClick={() => {
    if (session.host) {
      if (window.confirm('End this room for everyone?')) void send({ action: 'end' })
    } else if (!connected) exit()
    else void send({})
  }}>{session.host ? 'End room' : view?.status === 'pending' ? 'Cancel request' : 'Leave room'}</button>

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
  const notifications = <Notifications state={notificationState} waiting={waiting} disabled={disabled} error={error}
    decide={session.host ? (id, action) => void send({ action, id }) : undefined} />
  const chat = <Chat state={chatState} connected={connected} />
  return <main className="room">
    <div className="roomhead"><h1>{session.host ? 'Your room' : 'In the room'}</h1>{leave}</div>
    {feedback}
    {session.host && desktop && <button disabled={busy} onClick={async () => {
      setBusy(true); setError('')
      try {
        const response = await fetch('/api/desktop/open', { method: 'POST' })
        if (!response.ok) throw new Error((await response.json()).error || 'Cannot open movie.')
      } catch (err) { setError(message(err)) } finally { setBusy(false) }
    }}>Open Movie</button>}
    {connected && view.movie && view.playback ? <MoviePlayer key={view.movie.id} movie={view.movie} session={session} playback={view.playback} allowed={!!view.control?.allowed} clockOffset={clockOffset} send={sendPlayback} seekAck={seekAck} notifications={notifications} chat={chat} /> :
      <><div className="room-overlay-bar">{chat}{notifications}</div><p>{view.movie ? 'Reconnect to resume movie access.' : 'The host can select a movie in the Windows app.'}</p></>}
    <div className="columns">
      {session.host && <aside className="panel">
        <Invite addresses={session.addresses} code={view.code!} />
        <Approval checked={!!view.approval} disabled={disabled}
          change={approval => void send({ action: 'policy', approval })} />
        <label className="approval"><span>Everyone can control playback</span><input type="checkbox" checked={!!view.control?.everyone} disabled={disabled} onChange={e => sendPlayback({ action: 'control-all', allowed: e.target.checked })} /></label>
        <label className="approval"><span>Everyone can send chat</span><input type="checkbox" checked={view.chat?.enabled !== false} disabled={disabled} onChange={e => sendPlayback({ action: 'chat-all', allowed: e.target.checked })} /></label>
        <div className="log-location"><small>Operational log (IST)</small><p>{logPath || 'Log unavailable'}</p>
          {desktop && <button disabled={!logPath || disabled} onClick={() => void post('desktop/open-logs').catch(err => setError(message(err)))}>Open Logs</button>}</div>
        {waiting.length > 0 && <small>Existing requests still need a decision.</small>}
      </aside>}
      <div className="panel roster">
        {session.host && <section>
          <h2 aria-live="polite">Join requests <span>{waiting.length}</span></h2>
          {waiting.length === 0 && <p>No one is waiting.</p>}
          <ul>{waiting.map(member => <Person key={member.id} member={member} busy={disabled}
            decide={action => void send({ action, id: member.id })} />)}</ul>
        </section>}
        <section>
          <h2>Members <span>{view.members?.length}</span></h2>
          <ul>{view.members?.map(member => <Person key={member.id} member={member} self={view.self} busy={disabled}
            control={session.host && !member.host && <div className="chat-member-controls">
              <label className="member-control">Playback control
                <select aria-label={`Playback control for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                  value={view.control?.overrides?.[member.id] === undefined ? 'inherit' : view.control.overrides[member.id] ? 'allow' : 'deny'}
                  onChange={e => sendPlayback({ action: 'control-member', id: member.id, allowed: e.target.value === 'inherit' ? null : e.target.value === 'allow' })}>
                  <option value="inherit">Room default</option><option value="allow">Allow</option><option value="deny">Deny</option>
                </select>
              </label>
              <label className="member-control">Chat send
                <select aria-label={`Chat send for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                  value={view.chat?.overrides?.[member.id] === undefined ? 'inherit' : view.chat.overrides[member.id] ? 'allow' : 'deny'}
                  onChange={e => sendPlayback({ action: 'chat-member', id: member.id, allowed: e.target.value === 'inherit' ? null : e.target.value === 'allow' })}>
                  <option value="inherit">Room default</option><option value="allow">Allow</option><option value="deny">Deny</option>
                </select>
              </label>
              <label className="member-control">Chat receive
                <select aria-label={`Chat receive for ${member.name} (${member.id.slice(0, 6)})`} disabled={disabled}
                  value={view.chat?.receiveBlocked?.[member.id] ? 'restrict' : 'allow'}
                  onChange={e => sendPlayback({ action: 'chat-receive', id: member.id, allowed: e.target.value === 'allow' ? null : false })}>
                  <option value="allow">Allow</option><option value="restrict">Restrict</option>
                </select>
              </label>
            </div>} />)}</ul>
        </section>
      </div>
    </div>
  </main>
}

function App() {
  useEffect(restoreNativeFullscreen, [])
  const [session, enter] = useState<Session | undefined>(restoreGuest)
  const [loading, setLoading] = useState(local && !initialCode && !session)
  const [failed, setFailed] = useState(false)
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
    {loading ? <main>Opening VibeSync…</main> : failed ?
      <main className="panel notice">Cannot reach the server. <button onClick={() => location.reload()}>Retry</button></main> :
      session ? <Room session={session} exit={() => {
        clearGuest()
        if (!session.host && session.remote) void post('desktop/leave').catch(() => {}).finally(() => enter(undefined))
        else enter(undefined)
      }} /> : <Home enter={enter} />}
  </>
}

createRoot(document.getElementById('root')!).render(<App />)
