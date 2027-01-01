const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')
const { spawn } = require('node:child_process')

const pwPath = 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const shotDir = path.join(root, 'tests', 'reports', 'shots', 'verify-3a2')
fs.mkdirSync(shotDir, { recursive: true })

const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()
const chatTrigger = page => page.getByRole('button', { name: /^Chat(?:,|$)/ })
const notifTrigger = page => page.getByRole('button', { name: /^Notifications(?:,|$)/ })
const settingsTrigger = page => page.getByRole('button', { name: /^Settings(?:,|$)/ })
const chatPanel = page => page.getByRole('region', { name: 'Room chat' })
const settingsPanel = page => page.getByRole('region', { name: 'Room settings' })

const results = []
async function runCase(name, fn) {
  try {
    const detail = await fn()
    results.push({ name, status: 'PASS', detail: detail || '' })
    console.log(`PASS | ${name}${detail ? ' | ' + detail : ''}`)
  } catch (err) {
    results.push({ name, status: 'FAIL', detail: err?.message?.split('\n').slice(0, 3).join(' // ') || String(err) })
    console.log(`FAIL | ${name} | ${err?.message?.split('\n').slice(0, 3).join(' // ') || err}`)
  }
}

async function sendChat(page, text) {
  const input = page.getByRole('textbox', { name: 'Chat message' })
  await input.fill(text)
  await btn(page, 'Send').click()
  await page.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.value === '', null, { timeout: 5000 })
}

async function main() {
  const procs = []
  const browsers = []
  try {
    const browser = await chromium.launch({ headless: true })
    browsers.push(browser)

    // ===== PART A: Real Wails Desktop Host (1280x800 default) + Browser Guest =====
    const desktopProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19235'])
    procs.push(desktopProc)
    let hostBrowser
    for (let i = 0; i < 80; i++) {
      try { hostBrowser = await chromium.connectOverCDP('http://127.0.0.1:19235'); break } catch { await wait(250) }
    }
    assert(hostBrowser, 'WebView2 desktop host did not expose CDP')
    browsers.push(hostBrowser)
    const host = hostBrowser.contexts()[0].pages()[0] || await hostBrowser.contexts()[0].waitForEvent('page')
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('Host3A2')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    await settingsTrigger(host).click()
    const guestLink = await settingsPanel(host).getByLabel('Guest link').inputValue()
    await btn(host, 'Close settings').click()

    await runCase('Desktop default layout: chat OPEN right-side, camera strip below, no overlap', async () => {
      assert(await chatPanel(host).isVisible(), 'desktop chat should start OPEN')
      const mainBox = await host.locator('.watch-main').boundingBox()
      const chatBox = await chatPanel(host).boundingBox()
      const camBox = await host.locator('.camera-strip').boundingBox()
      assert(chatBox.x >= mainBox.x + mainBox.width - 1, `chat overlaps main: main=${JSON.stringify(mainBox)} chat=${JSON.stringify(chatBox)}`)
      assert(camBox.y >= mainBox.y + 100 && camBox.height <= 96, `unexpected camera strip: ${JSON.stringify(camBox)}`)
      const camBtns = await host.locator('.camera-strip button').allInnerTexts()
      assert.deepEqual(camBtns, ['All', 'Selected', 'Hide all'], `unexpected camera strip buttons: ${JSON.stringify(camBtns)}`)
      await host.screenshot({ path: path.join(shotDir, '3a2_desktop_windowed.png') })
      return `mainW=${Math.round(mainBox.width)}, chatX=${Math.round(chatBox.x)}, camH=${Math.round(camBox.height)}`
    })

    await runCase('Closing chat expands main area smoothly; reopening restores side dock', async () => {
      const before = await host.locator('.watch-main').boundingBox()
      await btn(host, 'Close chat').click()
      await wait(250)
      const expanded = await host.locator('.watch-main').boundingBox()
      assert(expanded.width > before.width + 200, `main did not expand: before=${before.width}, expanded=${expanded.width}`)
      await host.screenshot({ path: path.join(shotDir, '3a2_desktop_expanded.png') })
      await chatTrigger(host).click()
      await chatPanel(host).waitFor()
      const after = await host.locator('.watch-main').boundingBox()
      assert(Math.abs(after.width - before.width) < 10, `main did not restore width: before=${before.width}, after=${after.width}`)
      return `before=${Math.round(before.width)} -> expanded=${Math.round(expanded.width)} -> restored=${Math.round(after.width)}`
    })

    // Join mobile touch guest against real desktop host!
    const mCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
    const mobile = await mCtx.newPage()
    await mobile.goto(guestLink)
    await mobile.getByPlaceholder('Enter your name').fill('PhoneGuest')
    await btn(mobile, 'Join room').tap()
    await mobile.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })

    await runCase('Mobile touch guest: chat starts CLOSED, opens as bottom sheet, syncs both ways & unread dot', async () => {
      assert.equal(await chatPanel(mobile).count(), 0, 'mobile chat should start CLOSED')
      await sendChat(host, 'desktop-to-phone-3A2')
      await mobile.getByTestId('chat-unread').waitFor({ timeout: 5000 })
      await mobile.screenshot({ path: path.join(shotDir, '3a2_mobile_windowed.png') })
      await chatTrigger(mobile).tap()
      await chatPanel(mobile).waitFor()
      await mobile.getByTestId('chat-unread').waitFor({ state: 'hidden', timeout: 5000 })
      await chatPanel(mobile).locator('.chat-text').filter({ hasText: 'desktop-to-phone-3A2' }).waitFor()
      await sendChat(mobile, 'phone-to-desktop-3A2')
      await chatPanel(host).locator('.chat-text').filter({ hasText: 'phone-to-desktop-3A2' }).waitFor()
      const mb = await chatPanel(mobile).boundingBox()
      assert(mb.x >= 0 && mb.x + mb.width <= 390.5 && mb.y + mb.height <= 844.5, JSON.stringify(mb))
      return `mobile sheet=${Math.round(mb.width)}x${Math.round(mb.height)}`
    })

    await runCase('Resize preserves single chat panel, session messages, and user open/closed state', async () => {
      const dCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
      const dPage = await dCtx.newPage()
      await dPage.goto(guestLink)
      await dPage.getByPlaceholder('Enter your name').fill('ResizeGuest')
      await btn(dPage, 'Join room').click()
      await dPage.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
      assert(await chatPanel(dPage).isVisible(), 'desktop guest chat should start OPEN')
      await chatPanel(dPage).locator('.chat-text').filter({ hasText: 'phone-to-desktop-3A2' }).waitFor()
      await dPage.setViewportSize({ width: 390, height: 844 })
      await wait(150)
      assert.equal(await chatPanel(dPage).count(), 1, 'duplicate chat panel after shrink')
      await chatPanel(dPage).locator('.chat-text').filter({ hasText: 'phone-to-desktop-3A2' }).waitFor()
      // Close on mobile size, then grow back to desktop -> choice remembered (stays closed!)
      await btn(dPage, 'Close chat').click()
      await dPage.setViewportSize({ width: 1280, height: 800 })
      await wait(150)
      assert.equal(await chatPanel(dPage).count(), 0, 'did not remember closed state across resize')
      await dCtx.close()
      return '1 panel, messages preserved, closed choice remembered'
    })

    await runCase('Wails native fullscreen: side chat docked right, camera strip collapsed, Escape priority', async () => {
      await host.getByRole('button', { name: 'Fullscreen' }).click()
      await host.waitForFunction(() => document.documentElement.classList.contains('native-fullscreen'), null, { timeout: 5000 })
      await wait(300)
      assert(await host.locator('.camera-strip').isHidden(), 'camera strip visible in fullscreen')
      const mainBox = await host.locator('.watch-main').boundingBox()
      const chatBox = await chatPanel(host).boundingBox()
      await host.screenshot({ path: path.join(shotDir, '3a2_desktop_fullscreen.png') })
      assert(chatBox.x >= mainBox.x + mainBox.width - 1, `chat overlapped main in native fullscreen: main=${JSON.stringify(mainBox)} chat=${JSON.stringify(chatBox)}`)
      await notifTrigger(host).click()
      await settingsTrigger(host).click()
      await host.keyboard.press('Escape') // closes Settings
      await wait(100)
      assert.equal(await settingsPanel(host).count(), 0)
      assert(await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen')))
      await host.keyboard.press('Escape') // closes Notifications
      await wait(100)
      await host.keyboard.press('Escape') // closes Chat
      await wait(100)
      assert.equal(await chatPanel(host).count(), 0)
      assert(await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen')))
      await host.keyboard.press('Escape') // exits native fullscreen
      await host.waitForFunction(() => !document.documentElement.classList.contains('native-fullscreen'), null, { timeout: 5000 })
      return 'side chat docked, camera strip collapsed, Escape order exact'
    })

    await mCtx.close()
    await hostBrowser.close()
    desktopProc.kill()

    // ===== PART B: Real built frontend/dist MoviePlayer + real .tools/movie.mp4 fixture (Playwright route) =====
    // Verifies actual compiled MoviePlayer.tsx + movie.css + fullscreen.ts + touch auto-hide on .tools/movie.mp4!
    const serverProc = spawn(path.join(root, 'bin/vibesync-server.exe'), ['-web', path.join(root, 'frontend/dist'), '-port', '8796'])
    procs.push(serverProc)
    for (let i = 0; i < 40; i++) {
      try { if ((await fetch('http://localhost:8796/api/health')).ok) break } catch { await wait(200) }
    }
    const moviePath = path.join(root, '.tools/movie.mp4')
    const movieBuf = fs.readFileSync(moviePath)

    async function setupMoviePage(contextOptions) {
      const ctx = await browser.newContext(contextOptions)
      const page = await ctx.newPage()
      await page.route('**/api/host', r => r.fulfill({ json: { active: true, addresses: ['http://192.168.1.5:8796'] } }))
      await page.route('**/api/logs', r => r.fulfill({ json: { path: 'C:\\logs\\vibesync.log' } }))
      await page.route('**/api/movie/fixture-1', r => r.fulfill({
        status: 200,
        headers: { 'Content-Type': 'video/mp4', 'Accept-Ranges': 'bytes', 'Content-Length': String(movieBuf.length) },
        body: movieBuf,
      }))
      await page.routeWebSocket('**/api/live', ws => {
        ws.__playing = true
        ws.__rev = 1
        ws.onMessage(raw => {
          let cmd = {}
          try { cmd = JSON.parse(String(raw)) } catch {}
          if (cmd.action === 'play') { ws.__playing = true; ws.__rev += 1 }
          else if (cmd.action === 'pause') { ws.__playing = false; ws.__rev += 1 }
          else if (cmd.action === 'toggle') { ws.__playing = !ws.__playing; ws.__rev += 1 }
          else if (ws.__sentInit) { return }
          ws.__sentInit = true
          ws.send(JSON.stringify({
            status: 'admitted',
            self: 'host1',
            code: 'TEST1234',
            approval: false,
            control: { allowed: true, everyone: false, overrides: {} },
            chat: { enabled: true, canSend: true, canReceive: true, overrides: {}, receiveBlocked: {} },
            movie: { id: 'fixture-1', name: 'movie.mp4', size: movieBuf.length, type: 'video/mp4' },
            playback: { movieId: 'fixture-1', playing: ws.__playing, position: 0, updatedAt: Date.now(), revision: ws.__rev },
            serverTime: Date.now(),
            members: [{ id: 'host1', name: 'Host', host: true, online: true }],
            waiting: [],
            notifications: [],
          }))
        })
      })
      await page.goto('http://localhost:8796')
      await page.waitForSelector('video', { timeout: 5000 })
      await page.evaluate(() => { const v = document.querySelector('video'); if (v) v.muted = true })
      await page.waitForFunction(() => document.querySelector('video')?.readyState >= 2, null, { timeout: 5000 })
      return { ctx, page }
    }

    await runCase('Desktop movie layout (windowed + fullscreen with docked side chat, fixture-injected)', async () => {
      const { ctx, page } = await setupMoviePage({ viewport: { width: 1280, height: 760 } })
      const vBox = await page.locator('video').boundingBox()
      const cBox = await page.locator('.movie-controls').boundingBox()
      const chatBox = await chatPanel(page).boundingBox()
      const camBox = await page.locator('.camera-strip').boundingBox()
      assert(cBox.y >= vBox.y + vBox.height - 2, 'windowed controls overlaid video instead of sitting below')
      assert(chatBox.x >= vBox.x + vBox.width - 1, 'chat overlapped video in desktop windowed mode')
      assert(camBox.y >= cBox.y + cBox.height - 1, 'camera strip not below movie controls')
      const objectFit = await page.locator('video').evaluate(v => getComputedStyle(v).objectFit)
      assert.equal(objectFit, 'contain', 'video not preserving aspect ratio')
      await page.screenshot({ path: path.join(shotDir, '3a2_desktop_movie_windowed.png') })

      // Enter browser fullscreen via square button
      await page.getByRole('button', { name: 'Room fullscreen' }).click()
      await page.waitForFunction(() => Boolean(document.fullscreenElement), null, { timeout: 5000 })
      const fsTag = await page.evaluate(() => document.fullscreenElement?.className)
      assert(fsTag?.includes('watch-shell'), `wrong fullscreen element: ${fsTag}`)
      assert(await page.locator('.camera-strip').isHidden(), 'camera strip not collapsed in fullscreen')
      // Wait deterministically for the .watch-grid 0.2s CSS transition to settle after fullscreen entry.
      await page.waitForFunction(() => {
        const v = document.querySelector('video')
        const c = document.querySelector('[aria-label="Room chat"]')
        if (!v || !c) return false
        const vr = v.getBoundingClientRect()
        const cr = c.getBoundingClientRect()
        return cr.left >= vr.right - 1
      }, null, { timeout: 3000 })
      await page.screenshot({ path: path.join(shotDir, '3a2_desktop_movie_fullscreen.png') })
      await ctx.close()
      return `objectFit=${objectFit}, fsElement=${fsTag}, sideChatDocked=true`
    })

    await runCase('Mobile touch fullscreen: ~3s auto-hide, wake on tap, subsequent tap works, square button exits', async () => {
      const { ctx, page } = await setupMoviePage({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
      // Ensure muted autoplay is genuinely running so `.playing` auto-hide activates.
      await page.evaluate(async () => {
        const v = document.querySelector('video')
        if (v) { v.muted = true; await v.play().catch(() => {}) }
      })
      await page.waitForFunction(() => document.querySelector('.movie-screen')?.classList.contains('playing'), null, { timeout: 5000 })
      // Tap the fullscreen square button using touch!
      await page.getByRole('button', { name: 'Room fullscreen' }).tap()
      await page.waitForFunction(() => Boolean(document.fullscreenElement), null, { timeout: 5000 })
      const playing = await page.evaluate(() => !document.querySelector('video').paused)
      const initialOp = await page.locator('.movie-controls').evaluate(el => getComputedStyle(el).opacity)
      assert.equal(initialOp, '1', `controls should start visible in fullscreen, got ${initialOp}`)

      // Wait ~3.6s with NO touch/movement -> controls MUST auto-hide on touch-enabled mobile!
      await wait(3600)
      const hiddenState = await page.evaluate(() => {
        const scr = document.querySelector('.movie-screen')
        const ctrl = document.querySelector('.movie-controls')
        const style = getComputedStyle(ctrl)
        return {
          classes: scr.className,
          opacity: style.opacity,
          pointerEvents: style.pointerEvents,
          paused: document.querySelector('video').paused,
          activeFocus: document.activeElement?.getAttribute('aria-label') || document.activeElement?.tagName,
        }
      })
      await page.screenshot({ path: path.join(shotDir, '3a2_mobile_movie_fullscreen_hidden.png') })
      assert.equal(hiddenState.opacity, '0', `mobile fullscreen controls FAILED to auto-hide! ${JSON.stringify(hiddenState)}`)
      assert.equal(hiddenState.pointerEvents, 'none', `controls still capturing pointers! ${JSON.stringify(hiddenState)}`)

      // Tap unobstructed video once -> MUST restore controls cleanly!
      await page.locator('.movie-surface').tap({ position: { x: 195, y: 200 } })
      await wait(350)
      const awakeState = await page.evaluate(() => {
        const ctrl = document.querySelector('.movie-controls')
        return { opacity: getComputedStyle(ctrl).opacity, pointerEvents: getComputedStyle(ctrl).pointerEvents, paused: document.querySelector('video').paused }
      })
      await page.screenshot({ path: path.join(shotDir, '3a2_mobile_movie_fullscreen_awake.png') })
      assert.equal(awakeState.opacity, '1', `tap did not restore controls! ${JSON.stringify(awakeState)}`)
      assert.equal(awakeState.pointerEvents, 'auto')
      assert.equal(awakeState.paused, hiddenState.paused, 'wake-up tap unexpectedly toggled playback!')

      // Subsequent interaction: tap fullscreen square button to exit fullscreen!
      await page.getByRole('button', { name: 'Room fullscreen' }).tap()
      await page.waitForFunction(() => !document.fullscreenElement, null, { timeout: 5000 })
      await ctx.close()
      return `wasPlaying=${playing}, hiddenOp=${hiddenState.opacity}, wakeOp=${awakeState.opacity}, wakeKeptPlay=${awakeState.paused === hiddenState.paused}, exitedFS=true`
    })

    console.log('\n=== SUMMARY ===')
    for (const r of results) console.log(`${r.status}: ${r.name}${r.detail ? ' — ' + r.detail : ''}`)
    if (results.some(r => r.status === 'FAIL')) process.exitCode = 1
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
  }
}

main().catch(err => { console.error(err); process.exitCode = 1 })
