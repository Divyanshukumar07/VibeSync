import { useCallback, useEffect, useRef, useState, type FormEvent, type PointerEvent as ReactPointerEvent } from 'react'
import type { ChatAck, ChatState } from './client'
import {
  CHAT_IDLE_MS,
  clampPanelPosition,
  countUnreadChat,
  defaultFloatingPanelPosition,
  isNearBottom,
  loadChatLayout,
  loadChatPosition,
  MAX_CHAT_LENGTH,
  maxChatId,
  mergeChatMessages,
  saveChatLayout,
  saveChatPosition,
  shouldChatBeIdle,
  type ChatLayoutMode,
  type ChatMessage,
  type PanelPosition,
} from './chatUtils'
import './chat.css'

const timeFormat = new Intl.DateTimeFormat('en-IN', {
  timeZone: 'Asia/Kolkata',
  hour: '2-digit',
  minute: '2-digit',
  hour12: true,
})

export type ChatFeedEvent = {
  kind: 'history' | 'live'
  messages: ChatMessage[]
  seq: number
}

export const DESKTOP_LAYOUT_QUERY = '(min-width: 960px)'

// Keep chat state in Room so movie switches, window resizes, and fullscreen transitions
// preserve history, unread state, and the user's open/closed choice for the room session.
export function useChat(options: {
  feed?: ChatFeedEvent
  chatAck?: ChatAck
  chatState?: ChatState
  selfId?: string
  sendChat: (text: string, requestId: string) => boolean
}) {
  const { feed, chatAck, chatState, selfId, sendChat } = options
  const [open, setOpen] = useState(() => typeof window !== 'undefined' && window.matchMedia(DESKTOP_LAYOUT_QUERY).matches)
  const [layout, setLayoutState] = useState<ChatLayoutMode>(() => loadChatLayout())
  const [messages, setMessages] = useState<ChatMessage[]>([])
  const [readThrough, setReadThrough] = useState(0)
  const [draft, setDraft] = useState('')
  const [error, setError] = useState('')
  const [pendingId, setPendingId] = useState<string | null>(null)
  const [hasNewBelow, setHasNewBelow] = useState(false)
  const historySeeded = useRef(false)
  const lastFeedSeq = useRef(0)
  const canReceive = chatState?.canReceive !== false
  const canSend = chatState?.canSend !== false

  // Clear local message display immediately when the host restricts receiving.
  useEffect(() => {
    if (!canReceive) {
      setMessages([])
      setHasNewBelow(false)
      setError('')
    }
  }, [canReceive])

  // Merge incoming history/live batches with ID deduplication and no false unread count.
  useEffect(() => {
    if (!feed || feed.seq === lastFeedSeq.current) return
    lastFeedSeq.current = feed.seq
    if (!canReceive) return
    const incomingMax = maxChatId(feed.messages)
    const isInitialHistory = feed.kind === 'history' && !historySeeded.current
    if (isInitialHistory) {
      historySeeded.current = true
      if (incomingMax > 0) setReadThrough(current => Math.max(current, incomingMax))
    } else if (open && incomingMax > 0) {
      setReadThrough(current => Math.max(current, incomingMax))
    }
    setMessages(prev => mergeChatMessages(prev, feed.messages))
  }, [feed, canReceive, open])

  // Keep readThrough caught up whenever the panel is open.
  const latestId = maxChatId(messages)
  useEffect(() => {
    if (open && latestId > readThrough) {
      setReadThrough(latestId)
      setHasNewBelow(false)
    }
  }, [open, latestId, readThrough])

  // Handle send acknowledgments without faking local delivery on rejection.
  useEffect(() => {
    if (!chatAck || !pendingId || chatAck.id !== pendingId) return
    setPendingId(null)
    if (chatAck.accepted) {
      setDraft('')
      setError('')
    } else {
      setError(chatAck.error || 'Message could not be sent.')
    }
  }, [chatAck, pendingId])

  const unread = canReceive ? countUnreadChat(messages, readThrough, selfId) : 0

  const toggle = useCallback(() => {
    setOpen(prev => {
      const next = !prev
      if (next) {
        setReadThrough(current => Math.max(current, latestId))
        setHasNewBelow(false)
      }
      return next
    })
  }, [latestId])

  const close = useCallback(() => setOpen(false), [])
  const openPanel = useCallback(() => {
    setOpen(true)
    setReadThrough(current => Math.max(current, latestId))
    setHasNewBelow(false)
  }, [latestId])
  const setLayout = useCallback((mode: ChatLayoutMode) => {
    setLayoutState(mode)
    saveChatLayout(mode)
  }, [])
  const toggleLayout = useCallback(() => {
    setLayoutState(prev => {
      const next: ChatLayoutMode = prev === 'floating' ? 'docked' : 'floating'
      saveChatLayout(next)
      return next
    })
  }, [])

  const submit = useCallback((text: string) => {
    if (!canSend) {
      setError('Chat sending is disabled for your account.')
      return false
    }
    const trimmed = text.trim()
    if (!trimmed) {
      setError('Enter a message to send.')
      return false
    }
    if ([...trimmed].length > MAX_CHAT_LENGTH) {
      setError(`Messages must be ${MAX_CHAT_LENGTH} characters or fewer.`)
      return false
    }
    const requestId = crypto.randomUUID?.() ?? `${Date.now()}-${Math.random()}`
    setError('')
    if (!sendChat(trimmed, requestId)) {
      setError('Not connected to the room. Try again once reconnected.')
      return false
    }
    setPendingId(requestId)
    return true
  }, [canSend, sendChat])

  return {
    open,
    openPanel,
    toggle,
    close,
    layout,
    setLayout,
    toggleLayout,
    messages,
    unread,
    draft,
    setDraft,
    error,
    setError,
    sending: pendingId !== null,
    submit,
    canSend,
    canReceive,
    globalEnabled: chatState?.enabled !== false,
    selfId,
    hasNewBelow,
    setHasNewBelow,
  }
}

export function ChatTrigger({ state }: { state: ReturnType<typeof useChat> }) {
  return <button
    type="button"
    className="dock-icon chat-trigger"
    aria-label={`Chat${state.unread ? `, ${state.unread} unread` : ''}`}
    aria-expanded={state.open}
    onClick={state.toggle}
  >
    <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
      <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
    </svg>
    {state.unread > 0 && <span className="unread-dot" data-testid="chat-unread" />}
  </button>
}

export function ChatPanel({ state, connected }: { state: ReturnType<typeof useChat>; connected: boolean }) {
  const panelRef = useRef<HTMLElement>(null)
  const listRef = useRef<HTMLOListElement>(null)
  const nearBottomRef = useRef(true)
  const dragRef = useRef<{ pointerId: number; offsetX: number; offsetY: number } | null>(null)
  const idleTimerRef = useRef<number | null>(null)
  const [position, setPosition] = useState<PanelPosition | null>(() => loadChatPosition())
  const [hovered, setHovered] = useState(false)
  const [focused, setFocused] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [recentlyActive, setRecentlyActive] = useState(true)
  const isFloating = state.layout === 'floating'

  const bumpActivity = useCallback(() => {
    setRecentlyActive(true)
    if (idleTimerRef.current !== null) window.clearTimeout(idleTimerRef.current)
    idleTimerRef.current = window.setTimeout(() => {
      idleTimerRef.current = null
      setRecentlyActive(false)
    }, CHAT_IDLE_MS)
  }, [])

  useEffect(() => () => {
    if (idleTimerRef.current !== null) window.clearTimeout(idleTimerRef.current)
  }, [])

  // Keep chat crisp on open, incoming messages, or draft changes, then dim gently when idle (FR-041).
  useEffect(() => {
    if (!state.open) return
    bumpActivity()
  }, [state.open, state.messages.length, state.draft, state.layout, bumpActivity])

  const idle = shouldChatBeIdle({
    hovered,
    focused,
    hasDraft: state.draft.trim().length > 0,
    dragging,
    elapsedMs: recentlyActive ? 0 : CHAT_IDLE_MS,
  })

  const scrollToBottom = useCallback(() => {
    const list = listRef.current
    if (!list) return
    list.scrollTop = list.scrollHeight
    nearBottomRef.current = true
    state.setHasNewBelow(false)
  }, [state])

  // Auto-scroll only when the user is already near the bottom; never steal focus.
  useEffect(() => {
    if (!state.open || !state.canReceive) return
    if (nearBottomRef.current) {
      scrollToBottom()
    } else if (state.messages.length > 0) {
      state.setHasNewBelow(true)
    }
  }, [state.messages.length, state.open, state.canReceive])

  // When chat opens, position at bottom once without stealing focus from the player/user.
  useEffect(() => {
    if (state.open) {
      nearBottomRef.current = true
      requestAnimationFrame(scrollToBottom)
    }
  }, [state.open])

  // Clamp floating position when entering floating mode, resizing, or toggling fullscreen (FR-040).
  useEffect(() => {
    if (!state.open || !isFloating) return
    const ensureClamped = () => {
      const panel = panelRef.current
      if (!panel) return
      const rect = panel.getBoundingClientRect()
      const w = rect.width || Math.min(340, window.innerWidth - 16)
      const h = rect.height || Math.min(460, window.innerHeight - 104)
      setPosition(current => {
        const base = current ?? defaultFloatingPanelPosition(w, h, window.innerWidth, window.innerHeight)
        return clampPanelPosition(base, w, h, window.innerWidth, window.innerHeight)
      })
    }
    const raf = requestAnimationFrame(ensureClamped)
    window.addEventListener('resize', ensureClamped)
    document.addEventListener('fullscreenchange', ensureClamped)
    return () => {
      cancelAnimationFrame(raf)
      window.removeEventListener('resize', ensureClamped)
      document.removeEventListener('fullscreenchange', ensureClamped)
    }
  }, [state.open, isFloating])

  function onHeaderPointerDown(event: ReactPointerEvent<HTMLDivElement>) {
    bumpActivity()
    // Dragging is active whenever the user chooses floating mode (desktop or mobile, normal or fullscreen).
    if (!isFloating) return
    if ((event.target as HTMLElement).closest('button')) return
    const panel = panelRef.current
    if (!panel) return
    const rect = panel.getBoundingClientRect()
    dragRef.current = {
      pointerId: event.pointerId,
      offsetX: event.clientX - rect.left,
      offsetY: event.clientY - rect.top,
    }
    setDragging(true)
    event.currentTarget.setPointerCapture(event.pointerId)
  }

  function onHeaderPointerMove(event: ReactPointerEvent<HTMLDivElement>) {
    const drag = dragRef.current
    const panel = panelRef.current
    if (!drag || drag.pointerId !== event.pointerId || !panel) return
    bumpActivity()
    const rect = panel.getBoundingClientRect()
    const next = clampPanelPosition(
      { x: event.clientX - drag.offsetX, y: event.clientY - drag.offsetY },
      rect.width,
      rect.height,
      window.innerWidth,
      window.innerHeight,
    )
    setPosition(next)
  }

  function onHeaderPointerUp(event: ReactPointerEvent<HTMLDivElement>) {
    if (dragRef.current?.pointerId === event.pointerId) {
      dragRef.current = null
      setDragging(false)
      setPosition(current => {
        if (current) saveChatPosition(current)
        return current
      })
      if (event.currentTarget.hasPointerCapture(event.pointerId)) {
        event.currentTarget.releasePointerCapture(event.pointerId)
      }
    }
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    state.submit(state.draft)
  }

  if (!state.open) return null
  const panelStyle = isFloating && position ? { left: `${position.x}px`, top: `${position.y}px`, right: 'auto', bottom: 'auto' } : undefined

  return <section
    ref={panelRef}
    className={'chat-panel' + (isFloating ? ' chat-floating' : '') + (idle ? ' chat-idle' : '') + (dragging ? ' chat-dragging' : '')}
    style={panelStyle}
    data-chat-layout={state.layout}
    data-chat-idle={idle ? 'true' : 'false'}
    aria-label="Room chat"
    onPointerEnter={() => { setHovered(true); bumpActivity() }}
    onPointerLeave={() => { setHovered(false); bumpActivity() }}
    onPointerMove={() => bumpActivity()}
    onFocus={() => { setFocused(true); bumpActivity() }}
    onBlur={event => {
      if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setFocused(false)
    }}
    onPointerUp={event => event.stopPropagation()}
    onPointerDown={event => { event.stopPropagation(); bumpActivity() }}
    onClick={event => event.stopPropagation()}
    onKeyDown={event => {
      bumpActivity()
      if (event.key === 'Escape') {
        event.stopPropagation()
        state.close()
      }
    }}
  >
    <div
      className="chat-heading"
      onPointerDown={onHeaderPointerDown}
      onPointerMove={onHeaderPointerMove}
      onPointerUp={onHeaderPointerUp}
      onPointerCancel={onHeaderPointerUp}
    >
      <h2>Chat</h2>
      <div className="chat-heading-actions">
        <button
          type="button"
          className="chat-layout-btn"
          data-testid="chat-layout-toggle"
          aria-label={isFloating ? 'Dock chat panel' : 'Float chat panel'}
          aria-pressed={isFloating}
          title={isFloating ? 'Dock chat back to the watch layout' : 'Float and drag chat anywhere'}
          onClick={() => { bumpActivity(); state.toggleLayout() }}
        >
          {isFloating ? 'Dock' : 'Float'}
        </button>
        <button type="button" aria-label="Close chat" onClick={state.close}>×</button>
      </div>
    </div>
    {!state.canReceive && <p className="chat-status" role="status">Chat receiving is restricted by the host.</p>}
    {state.canReceive && !state.canSend && <p className="chat-status" role="status">
      {state.globalEnabled ? 'Chat sending is disabled for you.' : 'Chat is disabled by the host.'}
    </p>}
    <div className="chat-list-wrap">
      <ol
        ref={listRef}
        className="chat-messages"
        aria-live="off"
        onScroll={event => {
          bumpActivity()
          const el = event.currentTarget
          const near = isNearBottom(el.scrollTop, el.clientHeight, el.scrollHeight)
          nearBottomRef.current = near
          if (near && state.hasNewBelow) state.setHasNewBelow(false)
        }}
      >
        {state.canReceive && state.messages.length === 0 && <li className="chat-empty">No messages yet.</li>}
        {state.canReceive && state.messages.map(msg => <li key={msg.id} className={msg.senderId === state.selfId ? 'mine' : undefined}>
          <div className="chat-meta">
            <span><strong><bdi>{msg.name}</bdi></strong>{msg.host && <span className="chat-badge">Host</span>}</span>
            <time>{timeFormat.format(msg.at)}</time>
          </div>
          <p className="chat-text"><bdi>{msg.text}</bdi></p>
        </li>)}
      </ol>
      {state.hasNewBelow && state.canReceive && <button type="button" className="chat-jump" onClick={scrollToBottom}>New messages ↓</button>}
    </div>
    {state.error && <p className="chat-error" role="alert">{state.error}</p>}
    <form className="chat-form" onSubmit={handleSubmit}>
      <input
        type="text"
        aria-label="Chat message"
        placeholder={state.canSend ? 'Type a message…' : 'Chat disabled'}
        maxLength={MAX_CHAT_LENGTH}
        value={state.draft}
        disabled={!connected || !state.canSend}
        onChange={event => {
          state.setDraft(event.target.value)
          if (state.error) state.setError('')
        }}
      />
      <button type="submit" className="primary" disabled={!connected || !state.canSend || state.sending || !state.draft.trim()}>Send</button>
    </form>
  </section>
}

export function Chat({ state, connected }: { state: ReturnType<typeof useChat>; connected: boolean }) {
  return <div className="chat-widget" onPointerUp={event => event.stopPropagation()} onPointerDown={event => event.stopPropagation()}>
    <ChatTrigger state={state} />
    <ChatPanel state={state} connected={connected} />
  </div>
}
