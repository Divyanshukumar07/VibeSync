// Pure notification-chime mute and volume preference helpers (SRS FR-046).
// Kept completely independent from movie volume, voice volume, and microphone state.

export const NOTIFICATION_MUTED_KEY = 'vibesync.notifications.muted'
export const NOTIFICATION_VOLUME_KEY = 'vibesync.notifications.volume'
export const DEFAULT_NOTIFICATION_VOLUME = 1
export const CHIME_MAX_GAIN = 0.018

type StorageLike = Pick<Storage, 'getItem' | 'setItem'>

function defaultStorage(): StorageLike | undefined {
  try {
    return typeof sessionStorage === 'undefined' ? undefined : sessionStorage
  } catch {
    return undefined
  }
}

export function clampNotificationVolume(value: number): number {
  if (!Number.isFinite(value)) return DEFAULT_NOTIFICATION_VOLUME
  if (value <= 0) return 0
  if (value >= 1) return 1
  return Math.round(value * 100) / 100
}

export function chimePeakGain(volume: number, muted: boolean): number {
  if (muted) return 0
  const v = clampNotificationVolume(volume)
  return v <= 0 ? 0 : CHIME_MAX_GAIN * v
}

export function shouldPlayChime(volume: number, muted: boolean): boolean {
  return chimePeakGain(volume, muted) > 0
}

export function formatNotificationVolume(volume: number, muted = false): string {
  const pct = `${Math.round(clampNotificationVolume(volume) * 100)}%`
  return muted ? `${pct} (muted)` : pct
}

export function loadNotificationMuted(storage?: StorageLike): boolean {
  const store = storage ?? defaultStorage()
  if (!store) return false
  try {
    return store.getItem(NOTIFICATION_MUTED_KEY) === 'true'
  } catch {
    return false
  }
}

export function saveNotificationMuted(muted: boolean, storage?: StorageLike): void {
  const store = storage ?? defaultStorage()
  if (!store) return
  try {
    store.setItem(NOTIFICATION_MUTED_KEY, String(Boolean(muted)))
  } catch {
    // Ignore blocked or full browser storage.
  }
}

export function loadNotificationVolume(storage?: StorageLike): number {
  const store = storage ?? defaultStorage()
  if (!store) return DEFAULT_NOTIFICATION_VOLUME
  try {
    const raw = store.getItem(NOTIFICATION_VOLUME_KEY)
    if (raw === null || raw.trim() === '') return DEFAULT_NOTIFICATION_VOLUME
    return clampNotificationVolume(Number(raw))
  } catch {
    return DEFAULT_NOTIFICATION_VOLUME
  }
}

export function saveNotificationVolume(volume: number, storage?: StorageLike): void {
  const store = storage ?? defaultStorage()
  if (!store) return
  try {
    store.setItem(NOTIFICATION_VOLUME_KEY, String(clampNotificationVolume(volume)))
  } catch {
    // Ignore blocked or full browser storage.
  }
}
