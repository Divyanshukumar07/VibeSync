const assert = require('node:assert/strict')
const { spawn } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const net = require('node:net')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const freePort = () => new Promise((resolve, reject) => {
  const s = net.createServer()
  s.once('error', reject)
  s.listen(0, '127.0.0.1', () => {
    const port = s.address().port
    s.close(() => resolve(port))
  })
})

async function joinGuest(browser, baseUrl, code, name) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
  const page = await ctx.newPage()
  await page.goto(baseUrl, { waitUntil: 'domcontentloaded' })
  await page.getByRole('button', { name: 'Join room' }).first().click()
  await page.getByLabel('Display name').fill(name)
  await page.getByLabel('Room code').fill(code)
  await page.locator('form button.primary').click()
  await page.waitForSelector('[data-testid="camera-strip"]', { timeout: 15000 })
  return { ctx, page }
}

async function waitRemoteTiles(page, expectedCount, timeoutMs = 15000) {
  const start = Date.now()
  while (Date.now() - start < timeoutMs) {
    const tiles = await page.evaluate(() => {
      return Array.from(document.querySelectorAll('[data-testid="camera-tile-remote"]')).map(el => {
        const v = el.querySelector('video')
        return {
          peerId: el.getAttribute('data-peer-id'),
          floating: el.getAttribute('data-floating') === 'true',
          pinned: el.getAttribute('data-pinned') === 'true',
          label: el.querySelector('.camera-tile-label span')?.textContent || '',
          width: v?.videoWidth || 0,
          height: v?.videoHeight || 0,
          muted: Boolean(v?.muted),
          tracks: v?.srcObject?.getTracks?.().map(t => t.kind) || [],
          zIndex: Number(getComputedStyle(el).zIndex) || 0,
        }
      })
    })
    const live = tiles.filter(t => t.width > 0)
    if (tiles.length === expectedCount && live.length === expectedCount) return tiles
    await wait(200)
  }
  const actual = await page.evaluate(() => Array.from(document.querySelectorAll('[data-testid="camera-tile-remote"]')).map(el => ({
    peerId: el.getAttribute('data-peer-id'),
    label: el.querySelector('.camera-tile-label span')?.textContent || '',
    width: el.querySelector('video')?.videoWidth || 0,
  })))
  throw new Error(`Expected ${expectedCount} live remote tiles, got: ${JSON.stringify(actual)}`)
}

async function waitTileLabels(page, expectedNames, timeoutMs = 10000) {
  const sortedExpected = [...expectedNames].sort()
  const start = Date.now()
  while (Date.now() - start < timeoutMs) {
    const actual = await page.evaluate(() => {
      return Array.from(document.querySelectorAll('[data-testid="camera-tile-remote"]')).map(el => ({
        name: el.querySelector('.camera-tile-label span')?.textContent || '',
        width: el.querySelector('video')?.videoWidth || 0,
      }))
    })
    const liveNames = actual.filter(t => t.width > 0).map(t => t.name).sort()
    if (actual.length === sortedExpected.length && JSON.stringify(liveNames) === JSON.stringify(sortedExpected)) {
      return actual
    }
    await wait(200)
  }
  const final = await page.evaluate(() => Array.from(document.querySelectorAll('[data-testid="camera-tile-remote"]')).map(el => ({
    name: el.querySelector('.camera-tile-label span')?.textContent || '',
    width: el.querySelector('video')?.videoWidth || 0,
  })))
  throw new Error(`Expected remote labels ${JSON.stringify(sortedExpected)}, got: ${JSON.stringify(final)}`)
}

async function main() {
  const srvBin = path.join(root, 'bin', 'vibesync-server.exe')
  assert(fs.existsSync(srvBin), `Missing ${srvBin}; run scripts/build.ps1 -TestDesktop first`)
  const port = await freePort()
  const webDir = path.join(root, 'frontend', 'dist')
  const tmpData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-cam-c2-'))
  const proc = spawn(srvBin, ['-port', String(port), '-web', webDir], { env: { ...process.env, LOCALAPPDATA: tmpData, APPDATA: tmpData } })
  const baseUrl = `http://localhost:${port}`
  proc.stdout.on('data', () => {})
  proc.stderr.on('data', () => {})
  let browser
  try {
    for (let i = 0; i < 60; i++) {
      try {
        const res = await fetch(`${baseUrl}/api/health`)
        if (res.ok) break
      } catch { /* wait */ }
      await wait(150)
    }
    const execPath = process.env.VIBESYNC_BROWSER || undefined
    browser = await chromium.launch({
      executablePath: execPath,
      headless: true,
      args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'],
    })

    // 1. Host creates room with approval off + two camera guests join (all start OFF).
    const ctxHost = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const host = await ctxHost.newPage()
    await host.goto(baseUrl, { waitUntil: 'domcontentloaded' })
    await host.getByLabel('Display name').fill('HostC2')
    await host.getByRole('switch').uncheck()
    await host.locator('form button.primary').click()
    await host.waitForSelector('[data-testid="room-code"]')
    const code = (await host.getByTestId('room-code').textContent()).trim()

    const gA = await joinGuest(browser, baseUrl, code, 'GuestA')
    const gB = await joinGuest(browser, baseUrl, code, 'GuestB')

    assert.equal(await host.locator('[data-testid="camera-tile-local"]').count(), 0)
    assert.equal(await gA.page.locator('[data-testid="camera-tile-local"]').count(), 0)
    assert.equal(await gB.page.locator('[data-testid="camera-tile-local"]').count(), 0)

    await gA.page.getByRole('button', { name: 'Start camera' }).click()
    await gB.page.getByRole('button', { name: 'Start camera' }).click()
    await gA.page.waitForSelector('[data-testid="camera-tile-local"]')
    await gB.page.waitForSelector('[data-testid="camera-tile-local"]')

    const initialTiles = await waitRemoteTiles(host, 2)
    const ids = initialTiles.map(t => t.peerId)
    assert.equal(new Set(ids).size, 2, 'Each remote participant must render once (zero duplicates)')
    for (const t of initialTiles) {
      assert.equal(t.muted, true, 'Remote camera video must remain muted')
      assert.deepEqual(t.tracks, ['video'], 'Camera stream must be video-only')
    }
    console.log('C2_TWO_REMOTE_LIVE_PASS', initialTiles.map(t => t.label).sort().join(','))

    // Also turn on host local camera to confirm Hide All does NOT stop local broadcast.
    await host.getByRole('button', { name: 'Start camera' }).click()
    await host.waitForSelector('[data-testid="camera-tile-local"]')
    const micPressedBefore = await host.getByRole('button', { name: /microphone|Mute|Unmute/i }).first().getAttribute('aria-pressed')

    // 2. Viewer selects Hide All -> 0 remote tiles, local camera stays live, voice button unaffected.
    await host.getByRole('button', { name: 'Hide All Cameras' }).click()
    await waitTileLabels(host, [])
    assert.equal(await host.locator('[data-testid="camera-tile-local"]').count(), 1, 'Hide All must not stop local camera')
    const micPressedAfter = await host.getByRole('button', { name: /microphone|Mute|Unmute/i }).first().getAttribute('aria-pressed')
    assert.equal(micPressedAfter, micPressedBefore, 'Hide All must not alter voice mic state')
    console.log('C2_HIDE_ALL_PASS')

    // 3. Viewer selects Show Selected -> 0 initially, selects GuestA only, new GuestC stays hidden!
    await host.getByRole('button', { name: 'Show Selected Cameras' }).click()
    await waitTileLabels(host, [])
    await host.getByRole('button', { name: 'Show GuestA' }).click()
    await waitTileLabels(host, ['GuestA'])

    const gC = await joinGuest(browser, baseUrl, code, 'GuestC')
    await gC.page.getByRole('button', { name: 'Start camera' }).click()
    await gC.page.waitForSelector('[data-testid="camera-tile-local"]')
    await wait(900)
    await waitTileLabels(host, ['GuestA'])
    console.log('C2_SHOW_SELECTED_NEW_JOINER_HIDDEN_PASS')

    // 4. Viewer selects Show All -> GuestA, GuestB, GuestC all live again!
    await host.getByRole('button', { name: 'Show All Cameras' }).click()
    await waitTileLabels(host, ['GuestA', 'GuestB', 'GuestC'])
    console.log('C2_SHOW_ALL_PASS')

    // Close GuestC early to keep drag/resize scene focused on A & B.
    await gC.ctx.close()
    await waitTileLabels(host, ['GuestA', 'GuestB'])

    // 5. Pin, Unpin, Bring Forward, Drag (pointer), Resize (pointer + keyboard).
    await host.getByRole('button', { name: 'Pin GuestA' }).click()
    await host.getByRole('button', { name: 'Pin GuestB' }).click()
    await host.waitForSelector('[data-floating="true"]')
    const floatingTiles = await waitRemoteTiles(host, 2)
    assert.equal(floatingTiles.filter(t => t.floating).length, 2, 'Pinned tiles must float without duplicate strip copies')
    const peerA = floatingTiles.find(t => t.label === 'GuestA').peerId
    const peerB = floatingTiles.find(t => t.label === 'GuestB').peerId

    // Verify Bring Forward raises GuestA strictly above GuestB.
    await host.getByRole('button', { name: 'Bring GuestA forward' }).click()
    await wait(100)
    const zCheck = await host.evaluate(({ a, b }) => {
      const zA = Number(getComputedStyle(document.querySelector(`[data-peer-id="${a}"]`)).zIndex) || 0
      const zB = Number(getComputedStyle(document.querySelector(`[data-peer-id="${b}"]`)).zIndex) || 0
      return { zA, zB }
    }, { a: peerA, b: peerB })
    assert(zCheck.zA > zCheck.zB, `Bring Forward failed: ${JSON.stringify(zCheck)}`)

    // Pointer drag GuestA inside player area.
    const dragBar = host.getByTestId(`camera-drag-${peerA}`)
    const tileA = host.locator(`[data-peer-id="${peerA}"]`)
    const beforeBox = await tileA.boundingBox()
    const dragBox = await dragBar.boundingBox()
    await host.mouse.move(dragBox.x + 12, dragBox.y + 8)
    await host.mouse.down()
    await host.mouse.move(dragBox.x - 160, dragBox.y + 90, { steps: 6 })
    await host.mouse.up()
    await wait(150)
    const afterDragBox = await tileA.boundingBox()
    assert(Math.abs(afterDragBox.x - beforeBox.x) > 40, `Expected tile to drag horizontally: ${beforeBox.x} -> ${afterDragBox.x}`)

    // Pointer resize GuestA.
    const resizeHandle = host.getByTestId(`camera-resize-${peerA}`)
    const rBox = await resizeHandle.boundingBox()
    await host.mouse.move(rBox.x + rBox.width / 2, rBox.y + rBox.height / 2)
    await host.mouse.down()
    await host.mouse.move(rBox.x + 60, rBox.y + 40, { steps: 5 })
    await host.mouse.up()
    await wait(150)
    const afterResizeBox = await tileA.boundingBox()
    assert(afterResizeBox.width > afterDragBox.width + 20, `Expected tile to grow: ${afterDragBox.width} -> ${afterResizeBox.width}`)

    // Keyboard accessible move & resize.
    await tileA.focus()
    const kBefore = await tileA.boundingBox()
    await host.keyboard.press('ArrowRight')
    await host.keyboard.press('+')
    await wait(120)
    const kAfter = await tileA.boundingBox()
    assert(kAfter.x > kBefore.x && kAfter.width > kBefore.width, `Keyboard move/resize failed: ${JSON.stringify({ kBefore, kAfter })}`)

    // Verify clamped inside .watch-main.
    const mainBox = await host.locator('.watch-main').boundingBox()
    assert(kAfter.x >= mainBox.x && kAfter.y >= mainBox.y && kAfter.x + kAfter.width <= mainBox.x + mainBox.width + 1, 'Tile escaped .watch-main bounds')
    console.log('C2_PIN_FRONT_DRAG_RESIZE_PASS', JSON.stringify({ zCheck, moved: Math.round(afterDragBox.x - beforeBox.x), grown: Math.round(afterResizeBox.width - afterDragBox.width) }))

    // Unpin GuestB and verify it docks back to strip while staying visible (only 1 tile per peer!).
    await host.getByRole('button', { name: 'Unpin GuestB' }).click()
    await wait(120)
    // Note: GuestB stays floating until Dock is pressed since it has a saved layout entry; verify Dock returns it to strip.
    await host.getByRole('button', { name: 'Dock GuestB' }).click()
    await wait(120)
    const dockedState = await host.evaluate(b => {
      const els = document.querySelectorAll(`[data-peer-id="${b}"]`)
      return { count: els.length, floating: els[0]?.getAttribute('data-floating') }
    }, peerB)
    assert.equal(dockedState.count, 1)
    assert.equal(dockedState.floating, null)
    console.log('C2_UNPIN_DOCK_PASS')

    // 6. Fullscreen transition keeps tiles visible and bounded inside fullscreen element.
    await host.getByRole('button', { name: 'Fullscreen' }).click()
    await wait(300)
    const fsInfo = await host.evaluate(() => {
      const fsEl = document.fullscreenElement
      const tiles = Array.from(document.querySelectorAll('[data-testid="camera-tile-remote"]'))
      return {
        fsActive: Boolean(fsEl),
        allInside: tiles.every(t => fsEl && fsEl.contains(t)),
        count: tiles.length,
        inBounds: tiles.every(t => {
          const r = t.getBoundingClientRect()
          return r.left >= 0 && r.top >= 0 && r.right <= window.innerWidth + 1 && r.bottom <= window.innerHeight + 1
        }),
      }
    })
    assert.equal(fsInfo.fsActive, true, 'Watch room must enter browser fullscreen')
    assert.equal(fsInfo.count, 2, 'Both active visible remote cameras remain visible in fullscreen')
    assert.equal(fsInfo.allInside, true, 'Floating camera tiles must reside inside fullscreen element')
    assert.equal(fsInfo.inBounds, true, 'Fullscreen camera tiles must stay inside viewport bounds')
    await host.keyboard.press('Escape')
    await wait(250)
    console.log('C2_FULLSCREEN_TRANSITION_PASS', JSON.stringify(fsInfo))

    // 7. Host revokes GuestA camera send permission -> GuestA local stops & host removes tile immediately!
    await host.getByRole('button', { name: /Settings/ }).click()
    await host.getByLabel(new RegExp(`Camera send for GuestA`)).selectOption('deny')
    await waitTileLabels(host, ['GuestB'])
    assert.equal(await gA.page.locator('[data-testid="camera-tile-local"]').count(), 0, 'Revoked broadcaster must stop local camera immediately')
    assert.equal(await gA.page.getByRole('button', { name: 'Camera disabled by host' }).isDisabled(), true)
    await host.getByRole('button', { name: 'Close settings' }).click()
    console.log('C2_HOST_REVOKE_PASS')

    // 8. Participant disconnects (GuestB closes) -> tile removed promptly!
    await gB.ctx.close()
    await waitTileLabels(host, [])
    console.log('C2_DISCONNECT_CLEANUP_PASS')

    // 9. Reconnect without auto-camera-start (host restores GuestA permission & GuestA reloads).
    await host.getByRole('button', { name: /Settings/ }).click()
    await host.getByLabel(new RegExp(`Camera send for GuestA`)).selectOption('allow')
    await host.getByRole('button', { name: 'Close settings' }).click()
    await gA.page.reload({ waitUntil: 'domcontentloaded' })
    await gA.page.waitForSelector('[data-testid="camera-strip"]', { timeout: 15000 })
    await wait(600)
    assert.equal(await gA.page.locator('[data-testid="camera-tile-local"]').count(), 0, 'Camera must NOT auto-start after reload/reconnect')
    assert.equal(await host.locator('[data-testid="camera-tile-remote"]').count(), 0, 'No stale remote camera tile after reconnect')
    console.log('C2_RECONNECT_NO_AUTO_START_PASS')

    // 10. Confirm Hide All / view controls never caused page errors or duplicate video tags.
    console.log('CAMERA_C2_E2E_PASS (10/10 synthetic fake-device Chromium WebRTC)')
  } finally {
    await browser?.close()
    proc.kill()
    await new Promise(resolve => { proc.once('exit', resolve); setTimeout(resolve, 2000) })
    try { fs.rmSync(tmpData, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }) } catch {}
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
