import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  CHIME_MAX_GAIN,
  DEFAULT_NOTIFICATION_VOLUME,
  NOTIFICATION_MUTED_KEY,
  NOTIFICATION_VOLUME_KEY,
  chimePeakGain,
  clampNotificationVolume,
  formatNotificationVolume,
  loadNotificationMuted,
  loadNotificationVolume,
  saveNotificationMuted,
  saveNotificationVolume,
  shouldPlayChime,
} from '../../frontend/src/notificationAudio.ts'

function memoryStorage(initial = {}) {
  const map = new Map(Object.entries(initial))
  return {
    getItem: key => (map.has(key) ? map.get(key) : null),
    setItem: (key, val) => { map.set(key, String(val)) },
    dump: () => Object.fromEntries(map.entries()),
  }
}

test('clampNotificationVolume bounds values and defaults cleanly on non-finite input', () => {
  assert.equal(clampNotificationVolume(0), 0)
  assert.equal(clampNotificationVolume(-0.4), 0)
  assert.equal(clampNotificationVolume(0.354), 0.35)
  assert.equal(clampNotificationVolume(1), 1)
  assert.equal(clampNotificationVolume(2.5), 1)
  assert.equal(clampNotificationVolume(Number.NaN), DEFAULT_NOTIFICATION_VOLUME)
  assert.equal(clampNotificationVolume(Number.POSITIVE_INFINITY), DEFAULT_NOTIFICATION_VOLUME)
})

test('chimePeakGain and shouldPlayChime respect 0%, intermediate, 100%, and mute independently', () => {
  assert.equal(chimePeakGain(0, false), 0)
  assert.equal(shouldPlayChime(0, false), false)
  assert.ok(Math.abs(chimePeakGain(0.5, false) - CHIME_MAX_GAIN * 0.5) < 1e-12)
  assert.equal(shouldPlayChime(0.5, false), true)
  assert.equal(chimePeakGain(1, false), CHIME_MAX_GAIN)
  assert.equal(shouldPlayChime(1, false), true)
  for (const v of [0, 0.35, 0.5, 1]) {
    assert.equal(chimePeakGain(v, true), 0)
    assert.equal(shouldPlayChime(v, true), false)
  }
  assert.equal(formatNotificationVolume(0), '0%')
  assert.equal(formatNotificationVolume(0.45), '45%')
  assert.equal(formatNotificationVolume(1), '100%')
  assert.equal(formatNotificationVolume(0.6, true), '60% (muted)')
})

test('notification mute and volume persist independently and tolerate broken storage', () => {
  const store = memoryStorage()
  assert.equal(loadNotificationMuted(store), false)
  assert.equal(loadNotificationVolume(store), DEFAULT_NOTIFICATION_VOLUME)

  saveNotificationVolume(0.4, store)
  assert.equal(loadNotificationVolume(store), 0.4)
  assert.equal(loadNotificationMuted(store), false)

  saveNotificationMuted(true, store)
  assert.equal(loadNotificationMuted(store), true)
  assert.equal(loadNotificationVolume(store), 0.4)

  // Updating volume while muted preserves mute state and stores the new level.
  saveNotificationVolume(0.75, store)
  assert.equal(loadNotificationMuted(store), true)
  assert.equal(loadNotificationVolume(store), 0.75)

  saveNotificationMuted(false, store)
  assert.equal(loadNotificationMuted(store), false)
  assert.equal(loadNotificationVolume(store), 0.75)

  // Corrupt or out-of-range persisted strings fall back / clamp safely.
  assert.equal(loadNotificationVolume(memoryStorage({ [NOTIFICATION_VOLUME_KEY]: 'not-a-number' })), 1)
  assert.equal(loadNotificationVolume(memoryStorage({ [NOTIFICATION_VOLUME_KEY]: '' })), 1)
  assert.equal(loadNotificationVolume(memoryStorage({ [NOTIFICATION_VOLUME_KEY]: '-0.2' })), 0)
  assert.equal(loadNotificationVolume(memoryStorage({ [NOTIFICATION_VOLUME_KEY]: '1.8' })), 1)
  assert.equal(loadNotificationMuted(memoryStorage({ [NOTIFICATION_MUTED_KEY]: 'false' })), false)

  const throwing = {
    getItem() { throw new Error('blocked') },
    setItem() { throw new Error('quota') },
  }
  assert.equal(loadNotificationMuted(throwing), false)
  assert.equal(loadNotificationVolume(throwing), DEFAULT_NOTIFICATION_VOLUME)
  assert.doesNotThrow(() => saveNotificationMuted(true, throwing))
  assert.doesNotThrow(() => saveNotificationVolume(0.5, throwing))
})
