import assert from 'node:assert/strict'
import { test } from 'node:test'
import { clampTileRect, isCameraTileVisible, resolveEffectiveVoiceVolume } from '../../frontend/src/mediaSlots.ts'

test('resolveEffectiveVoiceVolume preserves saved volumes across deafen and selective modes', () => {
  const base = {
    mode: 'normal',
    volumes: { bob: 35, alice: 80 },
    muted: { carol: true },
    selectedIds: ['bob'],
    micMuted: false,
  }
  assert.equal(resolveEffectiveVoiceVolume(base, 'bob'), 35)
  assert.equal(resolveEffectiveVoiceVolume(base, 'alice'), 80)
  assert.equal(resolveEffectiveVoiceVolume(base, 'carol'), 0)
  assert.equal(resolveEffectiveVoiceVolume(base, 'dave'), 100)

  const deafened = { ...base, mode: 'deafened' }
  assert.equal(resolveEffectiveVoiceVolume(deafened, 'bob'), 0)
  assert.equal(resolveEffectiveVoiceVolume(deafened, 'alice'), 0)
  assert.equal(deafened.micMuted, false) // deafen never forces mic mute

  const selective = { ...base, mode: 'selective', selectedIds: ['bob', 'carol'] }
  assert.equal(resolveEffectiveVoiceVolume(selective, 'bob'), 35)
  assert.equal(resolveEffectiveVoiceVolume(selective, 'alice'), 0)
  assert.equal(resolveEffectiveVoiceVolume(selective, 'carol'), 0) // individual mute still wins

  const restored = { ...deafened, mode: 'normal' }
  assert.equal(resolveEffectiveVoiceVolume(restored, 'bob'), 35)
  assert.equal(resolveEffectiveVoiceVolume(restored, 'alice'), 80)
})

test('isCameraTileVisible supports all/hidden/selected independently of broadcasting', () => {
  const base = {
    mode: 'all',
    selectedIds: ['bob'],
    hiddenIds: ['carol'],
    tiles: {},
    broadcasting: true,
  }
  assert.equal(isCameraTileVisible(base, 'bob'), true)
  assert.equal(isCameraTileVisible(base, 'carol'), false)

  const hiddenAll = { ...base, mode: 'hidden' }
  assert.equal(isCameraTileVisible(hiddenAll, 'bob'), false)
  assert.equal(hiddenAll.broadcasting, true) // hiding others never stops own broadcast

  const selected = { ...base, mode: 'selected', selectedIds: ['bob', 'carol'] }
  assert.equal(isCameraTileVisible(selected, 'bob'), true)
  assert.equal(isCameraTileVisible(selected, 'alice'), false)
  assert.equal(isCameraTileVisible(selected, 'carol'), false)
})

test('clampTileRect keeps draggable/resizable tiles within viewport bounds', () => {
  assert.deepEqual(
    clampTileRect({ x: -40, y: 900, width: 240, height: 150 }, 1280, 720),
    { x: 8, y: 562, width: 240, height: 150 },
  )
  assert.deepEqual(
    clampTileRect({ x: 100, y: 100, width: 600, height: 600 }, 390, 480),
    { x: 8, y: 8, width: 374, height: 464 },
  )
})
