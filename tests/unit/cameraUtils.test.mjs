import test from 'node:test'
import assert from 'node:assert/strict'
import {
  cameraErrorMessage,
  cameraIceQueueKey,
  isValidCameraIceInit,
  isValidCameraSdpInit,
} from '../../frontend/src/cameraUtils.ts'
import {
  bringCameraTileForward,
  clampCameraTileRect,
  createDefaultCameraPreferences,
  dockCameraTile,
  ensureCameraTileLayout,
  floatCameraTile,
  MAX_CAMERA_TILE_HEIGHT,
  MAX_CAMERA_TILE_WIDTH,
  MAX_VISIBLE_CAMERA_TILES,
  MIN_CAMERA_TILE_HEIGHT,
  MIN_CAMERA_TILE_WIDTH,
  moveCameraTileBy,
  resetCameraTileLayout,
  resizeCameraTileBy,
  resolveVisibleCameraIds,
  setCameraParticipantVisible,
  setCameraViewMode,
  toggleCameraPinned,
  toggleCameraSelected,
} from '../../frontend/src/mediaSlots.ts'

test('cameraErrorMessage explains HTTP LAN limits and OS/device denials honestly', () => {
  assert.match(cameraErrorMessage(null, false), /HTTPS/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'NotAllowedError' }), true), /permission denied/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'NotFoundError' }), true), /No camera detected/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'NotReadableError' }), true), /busy or unavailable/i)
  assert.match(cameraErrorMessage(Object.assign(new Error(), { name: 'OverconstrainedError' }), true), /settings/i)
})

test('camera signaling validators reject malformed SDP and ICE payloads', () => {
  assert.equal(isValidCameraSdpInit({ type: 'offer', sdp: 'v=0\r\n', negotiation: 1 }), true)
  assert.equal(isValidCameraSdpInit({ type: 'answer', sdp: 'v=0\r\n' }), true)
  assert.equal(isValidCameraSdpInit({ type: 'offer', sdp: '' }), false)
  assert.equal(isValidCameraSdpInit({ type: 'invalid', sdp: 'v=0' }), false)
  assert.equal(isValidCameraSdpInit(null), false)
  assert.equal(isValidCameraIceInit({ candidate: 'candidate:1 1 UDP 2122260223 192.168.1.5 50000 typ host' }), true)
  assert.equal(isValidCameraIceInit({}), false)
  assert.equal(cameraIceQueueKey('peer1', 'send'), 'cam:send:peer1')
  assert.equal(cameraIceQueueKey('peer1', 'recv'), 'cam:recv:peer1')
})

test('C2.1 view modes enforce Hide All, Show Selected, Show All, per-person hide, and host receive revocation', () => {
  let prefs = createDefaultCameraPreferences()
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b', 'host'], true, 'host'), ['a', 'b'])

  // Hide All hides everything without modifying host/broadcasting flags.
  prefs = setCameraViewMode(prefs, 'hidden')
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b'], true, 'host'), [])

  // Show Selected keeps newly joined participant 'c' hidden until explicitly selected.
  prefs = setCameraViewMode(prefs, 'selected')
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b', 'c'], true, 'host'), [])
  prefs = toggleCameraSelected(prefs, 'a')
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b', 'c'], true, 'host'), ['a'])
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b', 'c', 'd'], true, 'host'), ['a'])

  // Show All restores all active allowed cameras and clears individual hides.
  prefs = setCameraViewMode(prefs, 'all')
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b'], true, 'host'), ['a', 'b'])
  prefs = setCameraParticipantVisible(prefs, 'a', false)
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b'], true, 'host'), ['b'])
  prefs = setCameraViewMode(prefs, 'all')
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b'], true, 'host'), ['a', 'b'])

  // Host receive restriction overrides everything including pinned favorites.
  prefs = toggleCameraPinned(prefs, 'a', 0, 960, 540, 88)
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b'], false, 'host'), [])

  // Revealing one participant from Hide All switches cleanly to Selected for just that peer.
  prefs = setCameraViewMode(prefs, 'hidden')
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b'], true, 'host'), [])
  prefs = setCameraParticipantVisible(prefs, 'b', true)
  assert.equal(prefs.mode, 'selected')
  assert.deepEqual(resolveVisibleCameraIds(prefs, ['a', 'b'], true, 'host'), ['b'])
})

test('C2.2 favorites prioritize pinned cameras within safe capacity and never override hides', () => {
  let prefs = createDefaultCameraPreferences()
  const active = ['p1', 'p2', 'p3', 'p4', 'p5', 'p6', 'p7', 'p8']
  assert.equal(resolveVisibleCameraIds(prefs, active, true, 'host').length, MAX_VISIBLE_CAMERA_TILES)

  prefs = toggleCameraPinned(prefs, 'p8', 0, 1000, 600, 90)
  const capped = resolveVisibleCameraIds(prefs, active, true, 'host')
  assert.equal(capped.length, MAX_VISIBLE_CAMERA_TILES)
  assert.equal(capped[0], 'p8', 'Pinned favorite must take priority within safe UI cap')

  // Unpersisted peer stays behind persisted/interacted peer.
  assert.equal(ensureCameraTileLayout(prefs, 'p1', 0, 1000, 600, 90).zIndex, 0)
  assert.ok(prefs.tiles.p8.zIndex >= 1)

  // Pinning must NOT override explicit per-person hide or Hide All.
  prefs = setCameraParticipantVisible(prefs, 'p8', false)
  assert.equal(resolveVisibleCameraIds(prefs, active, true, 'host').includes('p8'), false)
  prefs = setCameraViewMode(prefs, 'hidden')
  assert.deepEqual(resolveVisibleCameraIds(prefs, active, true, 'host'), [])
})

test('C2.3 drag, resize, bring-forward, dock, reset, and bottom-control clearance clamp safely', () => {
  let prefs = createDefaultCameraPreferences()
  prefs = floatCameraTile(prefs, 'a', 0, 800, 480, 96)
  prefs = toggleCameraPinned(prefs, 'b', 1, 800, 480, 96)
  assert.ok(prefs.tiles.b.zIndex > prefs.tiles.a.zIndex)

  const beforeZ = prefs.tiles.b.zIndex
  prefs = bringCameraTileForward(prefs, 'a', 0, 800, 480, 96)
  assert.ok(prefs.tiles.a.zIndex > beforeZ)

  // Dragging far past edges clamps inside visible area above reserved bottom controls.
  prefs = moveCameraTileBy(prefs, 'a', 5000, 5000, 0, 800, 480, 96)
  const clamped = prefs.tiles.a
  assert.ok(clamped.x + clamped.width <= 800 - 8)
  assert.ok(clamped.y + clamped.height <= 480 - 96 - 8)

  prefs = moveCameraTileBy(prefs, 'a', -5000, -5000, 0, 800, 480, 96)
  assert.equal(prefs.tiles.a.x, 8)
  assert.equal(prefs.tiles.a.y, 8)

  // Resizing respects min and max bounds and container clearance.
  prefs = resizeCameraTileBy(prefs, 'a', 1000, 1000, 0, 800, 480, 96)
  assert.ok(prefs.tiles.a.width <= MAX_CAMERA_TILE_WIDTH)
  assert.ok(prefs.tiles.a.height <= MAX_CAMERA_TILE_HEIGHT)
  assert.ok(prefs.tiles.a.y + prefs.tiles.a.height <= 480 - 96 - 8)

  prefs = resizeCameraTileBy(prefs, 'a', -1000, -1000, 0, 800, 480, 96)
  assert.equal(prefs.tiles.a.width, MIN_CAMERA_TILE_WIDTH)
  assert.equal(prefs.tiles.a.height, MIN_CAMERA_TILE_HEIGHT)

  // Reset restores default rect while preserving pinned flag.
  prefs = resetCameraTileLayout(prefs, 'b', 1, 800, 480, 96)
  assert.equal(prefs.tiles.b.pinned, true)
  assert.ok(prefs.tiles.b.x >= 8 && prefs.tiles.b.y >= 8)

  // Dock removes floating layout entry for unpinned tile.
  prefs = dockCameraTile(prefs, 'a')
  assert.equal('a' in prefs.tiles, false)

  // Small viewport still clamps cleanly without negative overflow.
  const tiny = clampCameraTileRect({ x: 300, y: 300, width: 400, height: 300 }, 320, 220, 90, 8)
  assert.ok(tiny.x >= 8 && tiny.y >= 8)
  assert.ok(tiny.x + tiny.width <= 320 - 8)
  assert.ok(tiny.y + tiny.height <= 220 - 90 - 8)

  // Fullscreen default spawn honors topReserve without preventing manual drag to top edge.
  const freshPrefs = createDefaultCameraPreferences()
  const fsSpawn = ensureCameraTileLayout(freshPrefs, 'fs1', 0, 1280, 720, 100, 48)
  assert.equal(fsSpawn.y, 48)
  const draggedTop = moveCameraTileBy(freshPrefs, 'fs1', 0, -200, 0, 1280, 720, 100)
  assert.equal(draggedTop.tiles.fs1.y, 8)
})
