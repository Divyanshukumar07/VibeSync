import test from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULT_ZOOM_STATE,
  MAX_ZOOM,
  MIN_ZOOM,
  clampZoomState,
  clampZoomTranslation,
  computePinchState,
  drawnVideoSize,
  isZoomActive,
  touchDistance,
  touchMidpoint,
  videoTransformCss,
} from '../../frontend/src/zoom.ts'

test('drawnVideoSize preserves aspect ratio for both Fit and Fill', () => {
  // 16:9 movie inside 915x412 landscape phone screen
  const fit = drawnVideoSize(915, 412, 1920, 1080, 'fit')
  assert.ok(Math.abs(fit.width - 732.44) < 0.1)
  assert.equal(fit.height, 412)
  assert.ok(Math.abs(fit.width / fit.height - 16 / 9) < 0.001)

  const fill = drawnVideoSize(915, 412, 1920, 1080, 'fill')
  assert.equal(fill.width, 915)
  assert.ok(Math.abs(fill.height - 514.69) < 0.1)
  assert.ok(Math.abs(fill.width / fill.height - 16 / 9) < 0.001)
})

test('computePinchState supports continuous zoom clamped between 1.0x and 3.0x', () => {
  const spread = computePinchState(
    DEFAULT_ZOOM_STATE,
    100,
    147,
    { x: 0, y: 0 },
    { x: 0, y: 0 },
    915,
    412,
    1920,
    1080,
  )
  assert.equal(spread.scale, 1.47)
  assert.equal(spread.tx, 0)
  assert.equal(spread.ty, 0)

  const over = computePinchState(DEFAULT_ZOOM_STATE, 100, 900, { x: 0, y: 0 }, { x: 0, y: 0 }, 915, 412, 1920, 1080)
  assert.equal(over.scale, MAX_ZOOM)

  const under = computePinchState(spread, 147, 50, { x: 0, y: 0 }, { x: 0, y: 0 }, 915, 412, 1920, 1080)
  assert.equal(under.scale, MIN_ZOOM)
  assert.equal(under.tx, 0)
  assert.equal(under.ty, 0)
})

test('computePinchState zooms around finger midpoint and clamps translation edges', () => {
  // Pinch centered 120px right of center, 50px down, scaling 1.0 -> 2.0 on 915x412 surface (16:9 video).
  // Drawn 16:9 at 1.0x is 732.44x412; at 2.0x is 1464.89x824 -> maxTx=274.94, maxTy=206.
  const z = computePinchState(
    DEFAULT_ZOOM_STATE,
    100,
    200,
    { x: 120, y: 50 },
    { x: 120, y: 50 },
    915,
    412,
    1920,
    1080,
  )
  assert.equal(z.scale, 2)
  assert.equal(z.tx, -120)
  assert.equal(z.ty, -50)

  // Far-edge pinch must clamp translation so no unnecessary empty edge shows.
  const edge = computePinchState(
    DEFAULT_ZOOM_STATE,
    100,
    200,
    { x: 400, y: 200 },
    { x: 400, y: 200 },
    915,
    412,
    1920,
    1080,
  )
  assert.equal(edge.scale, 2)
  assert.ok(edge.tx >= -275 && edge.tx < -274)
  assert.ok(edge.ty >= -206 && edge.ty < -199)
})

test('clampZoomTranslation keeps 1.25x zoom vertically pannable with zero side bars', () => {
  // 16:9 on 915x412 fills width at ~1.25x (732.44 * 1.25 = 915.55), so maxTx ≈ 0.28px while maxTy ≈ 51.5px.
  const c = clampZoomTranslation(150, -90, 1.25, 915, 412, 1920, 1080, 'fit')
  assert.ok(Math.abs(c.tx) < 1)
  assert.equal(c.ty, -51.5)
})

test('clampZoomState re-clamps cleanly across portrait/landscape rotation', () => {
  const zoomed = { fitMode: 'fit', scale: 2.2, tx: 320, ty: 200 }
  const rotated = clampZoomState(zoomed, 412, 915, 1920, 1080)
  assert.equal(rotated.scale, 2.2)
  // On 412x915 portrait, 16:9 drawn is 412x231.75; at 2.2x is 906.4x509.85 -> maxTx=247.2, maxTy=0.
  assert.ok(rotated.tx > 246 && rotated.tx < 248)
  assert.equal(rotated.ty, 0)
})

test('touch helpers, isZoomActive, and videoTransformCss behave cleanly', () => {
  assert.equal(touchDistance({ x: 0, y: 0 }, { x: 30, y: 40 }), 50)
  assert.deepEqual(touchMidpoint({ x: 10, y: 20 }, { x: 50, y: 80 }), { x: 30, y: 50 })
  assert.equal(isZoomActive(DEFAULT_ZOOM_STATE), false)
  assert.equal(isZoomActive({ fitMode: 'fill', scale: 1, tx: 0, ty: 0 }), true)
  assert.equal(isZoomActive({ fitMode: 'fit', scale: 1.05, tx: 0, ty: 0 }), true)
  assert.equal(videoTransformCss(DEFAULT_ZOOM_STATE), '')
  assert.equal(videoTransformCss({ fitMode: 'fit', scale: 1.5, tx: -10, ty: 20 }), 'translate3d(-10px, 20px, 0) scale(1.5)')
})
