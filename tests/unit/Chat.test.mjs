import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  clampPanelPosition,
  countUnreadChat,
  isNearBottom,
  mergeChatMessages,
  MAX_CHAT_HISTORY,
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
