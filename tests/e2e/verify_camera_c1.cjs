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

async function main() {
  const srvBin = path.join(root, 'bin', 'vibesync-server.exe')
  assert(fs.existsSync(srvBin), `Missing ${srvBin}; run scripts/build.ps1 -TestDesktop first`)
  const port = await freePort()
  const webDir = path.join(root, 'frontend', 'dist')
  const tmpData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-cam-e2e-'))
  const proc = spawn(srvBin, ['-port', String(port), '-web', webDir], { env: { ...process.env, LOCALAPPDATA: tmpData, APPDATA: tmpData } })
  let baseUrl = `http://localhost:${port}`
  proc.stdout.on('data', () => {})
  proc.stderr.on('data', () => {})
  let browser
  try {
    for (let i = 0; i < 60; i++) {
      try {
        const res = await fetch(`${baseUrl}/api/health`)
        if (res.ok) break
      } catch { /* wait for startup */ }
      await wait(150)
    }
    const execPath = process.env.VIBESYNC_BROWSER || undefined
    browser = await chromium.launch({
      executablePath: execPath,
      headless: true,
      args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'],
    })
    const ctxHost = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const ctxGuest = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const host = await ctxHost.newPage()
    const guest = await ctxGuest.newPage()

    await host.goto(baseUrl, { waitUntil: 'domcontentloaded' })
    await host.getByLabel('Display name').fill('HostCam')
    await host.getByRole('switch').uncheck().catch(() => {})
    await host.locator('form button.primary').click()
    await host.waitForSelector('[data-testid="room-code"]')
    const code = (await host.getByTestId('room-code').textContent()).trim()

    await guest.goto(baseUrl, { waitUntil: 'domcontentloaded' })
    await guest.getByRole('button', { name: 'Join room' }).first().click()
    await guest.getByLabel('Display name').fill('GuestCam')
    await guest.getByLabel('Room code').fill(code)
    await guest.locator('form button.primary').click()
    // Accept pending join if approval stayed enabled.
    await host.waitForTimeout(300)
    const acceptVisible = await host.getByRole('button', { name: 'Accept' }).count()
    if (acceptVisible === 0 && await guest.locator('[data-testid="camera-strip"]').count() === 0) {
      await host.getByRole('button', { name: /Settings/ }).click()
      await host.getByRole('button', { name: 'Accept' }).click().catch(() => {})
      await host.getByRole('button', { name: 'Close settings' }).click().catch(() => {})
    }
    await guest.waitForSelector('[data-testid="camera-strip"]', { timeout: 15000 })

    // 1. Camera starts OFF by default on both sides.
    assert.equal(await host.locator('[data-testid="camera-tile-local"]').count(), 0)
    assert.equal(await guest.locator('[data-testid="camera-tile-local"]').count(), 0)

    // 2. Host explicitly starts camera -> guest receives live muted WebRTC remote video track!
    await host.getByRole('button', { name: 'Start camera' }).click()
    await host.waitForSelector('[data-testid="camera-tile-local"]')
    await guest.waitForSelector('[data-testid="camera-tile-remote"]', { timeout: 15000 })
    let remoteInfo
    for (let i = 0; i < 40; i++) {
      remoteInfo = await guest.evaluate(() => {
        const v = document.querySelector('[data-testid="camera-tile-remote"] video')
        const st = document.querySelector('[data-testid="camera-tile-remote"] .camera-tile-status')?.textContent || ''
        return v ? { width: v.videoWidth, height: v.videoHeight, muted: v.muted, tracks: v.srcObject?.getTracks?.().map(t => t.kind) || [], status: st } : null
      })
      if (remoteInfo && remoteInfo.width > 0) break
      await wait(250)
    }
    assert(remoteInfo && remoteInfo.width > 0, `Remote camera video did not decode: ${JSON.stringify(remoteInfo)}`)
    assert.equal(remoteInfo.muted, true, 'Remote camera video element must stay muted (no duplicate voice audio)')
    assert.deepEqual(remoteInfo.tracks, ['video'], 'Camera stream must be video-only (no audio track)')
    console.log('CAMERA_REMOTE_LIVE_PASS', JSON.stringify(remoteInfo))

    // 3. Stopping camera promptly removes both local and remote video tiles.
    await host.getByRole('button', { name: 'Stop camera' }).click()
    await wait(600)
    assert.equal(await host.locator('[data-testid="camera-tile-local"]').count(), 0)
    assert.equal(await guest.locator('[data-testid="camera-tile-remote"]').count(), 0)
    console.log('CAMERA_STOP_TEARDOWN_PASS')

    // 4. Host disabling global camera prevents guest from starting camera.
    await host.getByRole('button', { name: 'Settings' }).click()
    const camToggle = host.getByLabel('Everyone can share camera')
    await camToggle.click()
    await host.waitForFunction(() => {
      const labels = Array.from(document.querySelectorAll('label.approval'))
      const row = labels.find(l => l.textContent?.includes('Everyone can share camera'))
      return row?.querySelector('input')?.checked === false
    }, { timeout: 5000 })
    const guestBtnDisabled = await guest.getByRole('button', { name: 'Camera disabled by host' }).isDisabled()
    assert.equal(guestBtnDisabled, true, 'Guest Start camera button must disable when host prohibits cameras')
    console.log('CAMERA_HOST_PERMISSION_PASS')
    console.log('CAMERA_C1_E2E_PASS (synthetic fake-device Chromium WebRTC)')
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
