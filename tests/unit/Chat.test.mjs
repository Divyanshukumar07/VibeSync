import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  CHAT_IDLE_MS,
  CHAT_LAYOUT_KEY,
  CHAT_POS_KEY,
  clampPanelPosition,
  countUnreadChat,
  defaultFloatingPanelPosition,
  isNearBottom,
  loadChatLayout,
  loadChatPosition,
  mergeChatMessages,
  MAX_CHAT_HISTORY,
  saveChatLayout,
  saveChatPosition,
  shouldChatBeIdle,
} from '../../frontend/src/chatUtils.ts'

const msg = (id, senderId = 'bob', text = `m${id}`) => ({
  id,
  senderId,
  name: senderId,
  text,
  at: 1000 + id,
})

test('mergeChatMessages deduplicates reconnect history, sorts, and bounds length', () => {
  const existing = [msg(1), msg(2)]
  const reconnectHistory = [msg(2), msg(3), msg(1)]
  const merged = mergeChatMessages(existing, reconnectHistory)
  assert.deepEqual(merged.map(m => m.id), [1, 2, 3])

  const many = Array.from({ length: MAX_CHAT_HISTORY + 25 }, (_, i) => msg(i + 1))
  const bounded = mergeChatMessages([], many)
  assert.equal(bounded.length, MAX_CHAT_HISTORY)
  assert.equal(bounded[0].id, 26)
  assert.equal(bounded.at(-1).id, MAX_CHAT_HISTORY + 25)
})

test('countUnreadChat ignores read messages and own messages', () => {
  const msgs = [msg(1, 'bob'), msg(2, 'me'), msg(3, 'alice'), msg(4, 'me')]
  assert.equal(countUnreadChat(msgs, 0, 'me'), 2)
  assert.equal(countUnreadChat(msgs, 1, 'me'), 1)
  assert.equal(countUnreadChat(msgs, 3, 'me'), 0)
  // Re-merging identical history leaves unread count unchanged.
  assert.equal(countUnreadChat(mergeChatMessages(msgs, [msg(1, 'bob'), msg(3, 'alice')]), 3, 'me'), 0)
})

test('isNearBottom detects scrolled-up reading vs following bottom', () => {
  assert.equal(isNearBottom(500, 300, 800), true)
  assert.equal(isNearBottom(460, 300, 800), true)
  assert.equal(isNearBottom(400, 300, 800), false)
})

test('clampPanelPosition prevents dragging off-screen on desktop and small viewports', () => {
  assert.deepEqual(clampPanelPosition({ x: -100, y: -50 }, 340, 400, 1280, 720), { x: 8, y: 8 })
  assert.deepEqual(clampPanelPosition({ x: 2000, y: 2000 }, 340, 400, 1280, 720), { x: 932, y: 312 })
  assert.deepEqual(clampPanelPosition({ x: 200, y: 150 }, 340, 400, 1280, 720), { x: 200, y: 150 })
  assert.deepEqual(clampPanelPosition({ x: 50, y: 50 }, 400, 500, 360, 480), { x: 8, y: 8 })
})

test('FR-040 chat layout and floating position persist safely and default docked', () => {
  const data = new Map()
  const store = {
    getItem: k => (data.has(k) ? data.get(k) : null),
    setItem: (k, v) => { data.set(k, v) },
  }
  assert.equal(loadChatLayout(store), 'docked')
  saveChatLayout('floating', store)
  assert.equal(data.get(CHAT_LAYOUT_KEY), 'floating')
  assert.equal(loadChatLayout(store), 'floating')
  data.set(CHAT_LAYOUT_KEY, 'invalid')
  assert.equal(loadChatLayout(store), 'docked')

  assert.equal(loadChatPosition(store), null)
  saveChatPosition({ x: 120.4, y: 88.6 }, store)
  assert.deepEqual(loadChatPosition(store), { x: 120, y: 89 })
  data.set(CHAT_POS_KEY, '{broken')
  assert.equal(loadChatPosition(store), null)
  const broken = { getItem: () => { throw new Error('blocked') }, setItem: () => { throw new Error('quota') } }
  assert.equal(loadChatLayout(broken), 'docked')
  assert.equal(loadChatPosition(broken), null)
  assert.doesNotThrow(() => saveChatLayout('floating', broken))
  assert.doesNotThrow(() => saveChatPosition({ x: 10, y: 20 }, broken))

  assert.deepEqual(defaultFloatingPanelPosition(340, 420, 1280, 720), { x: 928, y: 68 })
  assert.deepEqual(defaultFloatingPanelPosition(340, 420, 360, 500), { x: 12, y: 12 })
})

test('FR-041 shouldChatBeIdle stays crisp when active and dims only after idle timeout', () => {
  assert.equal(shouldChatBeIdle({ hovered: false, focused: false, hasDraft: false, dragging: false, elapsedMs: 0 }), false)
  assert.equal(shouldChatBeIdle({ hovered: false, focused: false, hasDraft: false, dragging: false, elapsedMs: CHAT_IDLE_MS - 1 }), false)
  assert.equal(shouldChatBeIdle({ hovered: false, focused: false, hasDraft: false, dragging: false, elapsedMs: CHAT_IDLE_MS }), true)
  assert.equal(shouldChatBeIdle({ hovered: true, focused: false, hasDraft: false, dragging: false, elapsedMs: CHAT_IDLE_MS + 5000 }), false)
  assert.equal(shouldChatBeIdle({ hovered: false, focused: true, hasDraft: false, dragging: false, elapsedMs: CHAT_IDLE_MS + 5000 }), false)
  assert.equal(shouldChatBeIdle({ hovered: false, focused: false, hasDraft: true, dragging: false, elapsedMs: CHAT_IDLE_MS + 5000 }), false)
  assert.equal(shouldChatBeIdle({ hovered: false, focused: false, hasDraft: false, dragging: true, elapsedMs: CHAT_IDLE_MS + 5000 }), false)
})
