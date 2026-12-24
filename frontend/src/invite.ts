// Pure helpers for invitation URL parsing, validation, cleanup, and display-name persistence.
// Stores ONLY the guest's preferred display name in localStorage — never room codes or credentials.

export const DISPLAY_NAME_STORAGE_KEY = 'vibesync.displayName.v1'
export const ROOM_CODE_RE = /^[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{8}$/
const DISALLOWED_NAME_CHAR_RE = /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u

export type InviteResult =
  | { status: 'none' }
  | { status: 'valid'; code: string }
  | { status: 'invalid'; reason: string }

type StorageLike = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>

export function isValidRoomCode(code: string): boolean {
  return ROOM_CODE_RE.test(code)
}

/** Validate display name using the same rules as backend room/store.go:newPerson. */
export function validateDisplayName(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  if (Array.from(trimmed).length > 32) return null
  if (DISALLOWED_NAME_CHAR_RE.test(trimmed)) return null
  return trimmed
}

function readJoinParam(params: URLSearchParams): { present: boolean; value: string } {
  if (!params.has('join')) return { present: false, value: '' }
  return { present: true, value: params.get('join') ?? '' }
}

function parseHashParams(hash: string): { params: URLSearchParams; prefix: string; queryStyle: boolean } {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash
  const qIdx = raw.indexOf('?')
  if (qIdx >= 0) {
    return {
      prefix: raw.slice(0, qIdx + 1),
      params: new URLSearchParams(raw.slice(qIdx + 1)),
      queryStyle: true,
    }
  }
  const trimmed = raw.startsWith('/') ? raw.slice(1) : raw
  const prefix = raw.startsWith('/') ? '/' : ''
  return {
    prefix,
    params: new URLSearchParams(trimmed),
    queryStyle: false,
  }
}

/**
 * Parse an invitation code from URL hash (#join=CODE, #/join=CODE, #/?join=CODE)
 * or query string (?join=CODE). Rejects missing, truncated, oversized, or invalid
 * characters instead of silently truncating.
 */
export function parseInvite(search: string, hash: string): InviteResult {
  const hashParsed = parseHashParams(hash)
  const fromHash = readJoinParam(hashParsed.params)
  const searchParams = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const fromSearch = readJoinParam(searchParams)
  const picked = fromHash.present ? fromHash : fromSearch
  if (!picked.present) return { status: 'none' }

  const normalized = picked.value.trim().toUpperCase()
  if (!normalized) {
    return {
      status: 'invalid',
      reason: 'This invitation link is missing a room code. Enter a room code manually to join.',
    }
  }
  if (!isValidRoomCode(normalized)) {
    return {
      status: 'invalid',
      reason: 'This invitation link is invalid or malformed. Check the link or enter a room code manually.',
    }
  }
  return { status: 'valid', code: normalized }
}

/** Remove only the join parameter from search/hash, preserving unrelated params such as ?desktop=1. */
export function stripInviteFromLocation(search: string, hash: string): { search: string; hash: string; changed: boolean } {
  let changed = false
  const searchParams = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  let nextSearch = search
  if (searchParams.has('join')) {
    searchParams.delete('join')
    const serialized = searchParams.toString()
    nextSearch = serialized ? '?' + serialized : ''
    changed = true
  }
  const hashParsed = parseHashParams(hash)
  let nextHash = hash
  if (hashParsed.params.has('join')) {
    hashParsed.params.delete('join')
    const serialized = hashParsed.params.toString()
    if (!serialized) {
      nextHash = hashParsed.queryStyle && hashParsed.prefix.length > 1 ? '#' + hashParsed.prefix.slice(0, -1) : ''
    } else {
      nextHash = '#' + hashParsed.prefix + serialized
    }
    changed = true
  }
  return { search: nextSearch, hash: nextHash, changed }
}

export function clearInviteFromUrl(): void {
  if (typeof window === 'undefined' || typeof history === 'undefined') return
  const next = stripInviteFromLocation(window.location.search, window.location.hash)
  if (!next.changed) return
  try {
    history.replaceState(null, '', window.location.pathname + next.search + next.hash)
  } catch {
    // Ignore history API restrictions.
  }
}

export function loadDisplayName(storage?: StorageLike | null): string {
  const store = storage === undefined ? (typeof localStorage !== 'undefined' ? localStorage : null) : storage
  if (!store) return ''
  try {
    const raw = store.getItem(DISPLAY_NAME_STORAGE_KEY)
    return raw ? (validateDisplayName(raw) ?? '') : ''
  } catch {
    return ''
  }
}

export function saveDisplayName(raw: string, storage?: StorageLike | null): void {
  const valid = validateDisplayName(raw)
  if (!valid) return
  const store = storage === undefined ? (typeof localStorage !== 'undefined' ? localStorage : null) : storage
  if (!store) return
  try {
    store.setItem(DISPLAY_NAME_STORAGE_KEY, valid)
  } catch {
    // Ignore storage quota or private-mode restrictions.
  }
}
