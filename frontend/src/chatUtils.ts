export const MAX_CHAT_HISTORY = 100
export const MAX_CHAT_LENGTH = 500
export const NEAR_BOTTOM_PX = 48

export type ChatMessage = {
  id: number
  senderId: string
  name: string
  host?: boolean
  text: string
  at: number
}

export type PanelPosition = { x: number; y: number }

/** Merge incoming chat messages by unique ID, sorted ascending, bounded to MAX_CHAT_HISTORY. */
export function mergeChatMessages(existing: ChatMessage[], incoming: ChatMessage[], limit = MAX_CHAT_HISTORY): ChatMessage[] {
  if (incoming.length === 0) return existing.length > limit ? existing.slice(existing.length - limit) : existing
  const byId = new Map<number, ChatMessage>()
  for (const msg of existing) byId.set(msg.id, msg)
  for (const msg of incoming) byId.set(msg.id, msg)
  const merged = Array.from(byId.values()).sort((a, b) => a.id - b.id)
  return merged.length > limit ? merged.slice(merged.length - limit) : merged
}

/** Count unread messages strictly after readThrough, excluding the viewer's own messages. */
export function countUnreadChat(messages: ChatMessage[], readThrough: number, selfId?: string): number {
  let count = 0
  for (const msg of messages) {
    if (msg.id > readThrough && msg.senderId !== selfId) count++
  }
  return count
}

/** Return true when the message list is scrolled near enough to the bottom to auto-scroll. */
export function isNearBottom(scrollTop: number, clientHeight: number, scrollHeight: number, threshold = NEAR_BOTTOM_PX): boolean {
  return scrollHeight - scrollTop - clientHeight <= threshold
}

/** Clamp floating panel coordinates so it always stays fully inside the viewport. */
export function clampPanelPosition(
  pos: PanelPosition,
  panelWidth: number,
  panelHeight: number,
  viewportWidth: number,
  viewportHeight: number,
  margin = 8,
): PanelPosition {
  const maxX = Math.max(margin, viewportWidth - panelWidth - margin)
  const maxY = Math.max(margin, viewportHeight - panelHeight - margin)
  return {
    x: Math.min(maxX, Math.max(margin, Math.round(pos.x))),
    y: Math.min(maxY, Math.max(margin, Math.round(pos.y))),
  }
}

export function maxChatId(messages: ChatMessage[]): number {
  let max = 0
  for (const msg of messages) if (msg.id > max) max = msg.id
  return max
}
