const assert = require('node:assert/strict')
const path = require('node:path')
const { spawn } = require('node:child_process')

const pwPath = 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()
const chatTrigger = page => page.getByRole('button', { name: /^Chat(?:,|$)/ })
const chatPanel = page => page.getByRole('region', { name: 'Room chat' })
const notifTrigger = page => page.getByRole('button', { name: /^Notifications(?:,|$)/ })

const results = []
function record(name, status, detail = '') {
  results.push({ name, status, detail })
  console.log(`${status} | ${name}${detail ? ' | ' + detail : ''}`)
}

async function runCase(name, fn) {
  try {
    const detail = await fn()
    record(name, 'PASS', typeof detail === 'string' ? detail : '')
  } catch (err) {
    record(name, 'FAIL', err?.message?.split('\n')[0] || String(err))
  }
}

async function sendChat(page, text) {
  const input = page.getByRole('textbox', { name: 'Chat message' })
  await input.fill(text)
  await btn(page, 'Send').click()
  await page.waitForFunction(() => {
    const el = document.querySelector('input[aria-label="Chat message"]')
    return el && el.value === ''
  }, null, { timeout: 5000 })
}

async function waitForMessage(page, text, timeout = 5000) {
  await chatPanel(page).locator('.chat-text').filter({ hasText: text }).first().waitFor({ timeout })
}

async function main() {
  const procs = []
  const browsers = []
  try {
    // ===== PART A: Windows Desktop Host + Browser Guest (no movie) =====
    const desktopProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19225'])
    procs.push(desktopProc)
    let hostBrowser
    for (let i = 0; i < 80; i++) {
      try { hostBrowser = await chromium.connectOverCDP('http://127.0.0.1:19225'); break } catch { await wait(250) }
    }
    assert(hostBrowser, 'WebView2 desktop host did not expose CDP on 19225')
    browsers.push(hostBrowser)
    const host = hostBrowser.contexts()[0].pages()[0] || await hostBrowser.contexts()[0].waitForEvent('page')
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('WinHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByText('Your room', { exact: true }).waitFor({ timeout: 5000 })
    const code = (await host.locator('.invite strong').innerText()).trim()
    const link = await host.locator('.invite input').inputValue()

    const browser = await chromium.launch({ headless: true })
    browsers.push(browser)
    const guestCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const guest = await guestCtx.newPage()
    await guest.goto(link)
    await guest.getByPlaceholder('Enter your name').fill('BrowserGuest')
    await btn(guest, 'Join room').click()
    await guest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })

    // A1: No movie chat both ways + XSS escaping + unread dot independence
    await runCase('Desktop host <-> browser guest chat (no movie) + XSS safety + unread dot', async () => {
      assert(await chatTrigger(host).isVisible(), 'host chat trigger hidden')
      assert(await chatTrigger(guest).isVisible(), 'guest chat trigger hidden')
      assert.equal(await guest.getByRole('checkbox', { name: 'Everyone can send chat' }).count(), 0, 'guest sees host chat toggle')

      const xss = '<img src=x onerror="window.__xss=1"><b>bold</b> hi'
      await chatTrigger(host).click()
      await chatPanel(host).waitFor()
      await sendChat(host, xss)
      // Guest chat is closed -> persistent green unread dot must appear
      await guest.getByTestId('chat-unread').waitFor({ timeout: 5000 })
      const guestBg = await guest.getByTestId('chat-unread').evaluate(el => getComputedStyle(el).backgroundColor)
      await chatTrigger(guest).click()
      await chatPanel(guest).waitFor()
      await guest.getByTestId('chat-unread').waitFor({ state: 'hidden', timeout: 5000 })
      await waitForMessage(guest, xss)
      const xssCheck = await guest.evaluate(() => ({
        xssRan: Boolean(window.__xss),
        imgCount: document.querySelectorAll('.chat-text img').length,
        bCount: document.querySelectorAll('.chat-text b').length,
      }))
      assert(!xssCheck.xssRan && xssCheck.imgCount === 0 && xssCheck.bCount === 0, JSON.stringify(xssCheck))

      // Reply from guest -> host (close host chat first to test host unread dot)
      await btn(host, 'Close chat').click()
      await sendChat(guest, 'hello from guest')
      await host.getByTestId('chat-unread').waitFor({ timeout: 5000 })
      await chatTrigger(host).click()
      await host.getByTestId('chat-unread').waitFor({ state: 'hidden', timeout: 5000 })
      await waitForMessage(host, 'hello from guest')

      // Check notifications trigger is distinct from chat trigger
      assert(await notifTrigger(host).isVisible(), 'notifications trigger missing')
      return `unreadBg=${guestBg}, xssClean=true`
    })

    // A2: Dragging and viewport clamping in normal desktop window
    await runCase('Desktop normal mode dragging & viewport clamping', async () => {
      const heading = chatPanel(host).locator('.chat-heading')
      const hb = await heading.boundingBox()
      const vw = await host.evaluate(() => ({ w: window.innerWidth, h: window.innerHeight }))
      // Drag toward far top-left (off-screen attempt)
      await host.mouse.move(hb.x + hb.width / 2, hb.y + hb.height / 2)
      await host.mouse.down()
      await host.mouse.move(-300, -300, { steps: 5 })
      await host.mouse.up()
      const topLeft = await chatPanel(host).boundingBox()
      assert(topLeft.x >= 0 && topLeft.y >= 0, `panel dragged off top-left: ${JSON.stringify(topLeft)}`)
      // Drag toward far bottom-right (off-screen attempt)
      const hb2 = await heading.boundingBox()
      await host.mouse.move(hb2.x + hb2.width / 2, hb2.y + hb2.height / 2)
      await host.mouse.down()
      await host.mouse.move(vw.w + 500, vw.h + 500, { steps: 5 })
      await host.mouse.up()
      const botRight = await chatPanel(host).boundingBox()
      assert(botRight.x + botRight.width <= vw.w + 1 && botRight.y + botRight.height <= vw.h + 1,
        `panel dragged off bottom-right: ${JSON.stringify(botRight)} in ${JSON.stringify(vw)}`)
      return `clampedTL=(${Math.round(topLeft.x)},${Math.round(topLeft.y)}) clampedBR=(${Math.round(botRight.x + botRight.width)},${Math.round(botRight.y + botRight.height)})/${vw.w}x${vw.h}`
    })

    // A3: Wails native fullscreen chat visibility & Escape behavior (no movie)
    await runCase('Wails native fullscreen: chat visibility & Escape closes chat without exiting fullscreen', async () => {
      await btn(host, 'Fullscreen').click()
      await host.waitForFunction(() => document.documentElement.classList.contains('native-fullscreen'), null, { timeout: 5000 })
      assert(await chatPanel(host).isVisible(), 'chat panel hidden in native fullscreen')
      const panelBox = await chatPanel(host).boundingBox()
      assert(panelBox && panelBox.width > 100 && panelBox.height > 100, 'invalid panel box in native fullscreen')
      await host.getByRole('textbox', { name: 'Chat message' }).focus()
      await host.keyboard.press('Escape')
      await wait(400)
      const state = await host.evaluate(() => ({
        panelOpen: Boolean(document.querySelector('.chat-panel')),
        nativeFS: document.documentElement.classList.contains('native-fullscreen'),
      }))
      const fsResp = await host.evaluate(async () =>
        (await fetch('/api/desktop/fullscreen-state', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' }).then(r => r.json())).fullscreen
      )
      // Restore normal mode if still fullscreen
      if (fsResp) {
        await host.evaluate(() => fetch('/api/desktop/fullscreen-exit', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' }))
        await wait(300)
      }
      assert(!state.panelOpen, `chat panel did NOT close on Escape (nativeFS=${state.nativeFS}, wailsFS=${fsResp})`)
      assert(state.nativeFS && fsResp, `Escape EXITED Wails native fullscreen! (domNativeFS=${state.nativeFS}, wailsFS=${fsResp})`)
      return 'chat closed, native fullscreen stayed active'
    })

    // A4: Windows host global & individual chat send permissions
    await runCase('Windows host global & member chat send permissions', async () => {
      const globalToggle = host.getByRole('checkbox', { name: 'Everyone can send chat' })
      await globalToggle.uncheck()
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await chatPanel(guest).getByText('Chat is disabled by the host.').waitFor()
      // Host can still send when disabled globally
      await chatTrigger(host).click()
      await sendChat(host, 'host-while-disabled')
      await waitForMessage(guest, 'host-while-disabled')

      const sendSelect = host.getByRole('combobox', { name: /Chat send for BrowserGuest/ })
      await sendSelect.selectOption('allow')
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      await sendChat(guest, 'guest-override-allow')
      await waitForMessage(host, 'guest-override-allow')

      await globalToggle.check()
      await sendSelect.selectOption('deny')
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await chatPanel(guest).getByText('Chat sending is disabled for you.').waitFor()
      await sendSelect.selectOption('inherit')
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      return 'global toggle + allow/deny/inherit overrides verified'
    })

    // A5: Receive restriction + reconnect + no historical leakage
    await runCase('Receive restriction prevents live/reconnect/re-enable historical leak', async () => {
      const recvSelect = host.getByRole('combobox', { name: /Chat receive for BrowserGuest/ })
      await recvSelect.selectOption('restrict')
      await chatPanel(guest).getByText('Chat receiving is restricted by the host.').waitFor({ timeout: 5000 })
      const clearedCount = await chatPanel(guest).locator('.chat-text').count()
      assert.equal(clearedCount, 0, `expected cleared messages while restricted, got ${clearedCount}`)

      await sendChat(host, 'SECRET_RESTRICTED_1')
      await wait(400)
      assert.equal(await chatPanel(guest).locator('.chat-text').filter({ hasText: 'SECRET_RESTRICTED_1' }).count(), 0, 'live leak while restricted')

      // Reconnect while restricted
      await guest.reload()
      await guest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })
      await chatTrigger(guest).click()
      await chatPanel(guest).getByText('Chat receiving is restricted by the host.').waitFor({ timeout: 5000 })
      assert.equal(await chatPanel(guest).locator('.chat-text').count(), 0, 'reconnect leak while restricted')

      // Re-enable receive -> SECRET_RESTRICTED_1 must NOT appear
      await recvSelect.selectOption('allow')
      await wait(400)
      assert.equal(await chatPanel(guest).locator('.chat-text').filter({ hasText: 'SECRET_RESTRICTED_1' }).count(), 0, 're-enable leak')

      // Reconnect after re-enable -> STILL no leak
      await guest.reload()
      await guest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })
      await chatTrigger(guest).click()
      await wait(400)
      assert.equal(await chatPanel(guest).locator('.chat-text').filter({ hasText: 'SECRET_RESTRICTED_1' }).count(), 0, 'post-restore reconnect leak')

      // New message after restore IS delivered
      await sendChat(host, 'AFTER_RESTORE_OK')
      await waitForMessage(guest, 'AFTER_RESTORE_OK')
      return 'live, restricted-reconnect, re-enable, and post-restore reconnect all clean'
    })

    // A6: Smart scrolling, no focus stealing, New messages button, reconnect dedupe & no false unread
    await runCase('Smart auto-scroll, no focus steal, New messages jump & reconnect dedupe', async () => {
      await wait(3200) // fresh rate limit window
      // Send 5 from host + 5 from guest, wait 3.2s, send 4 from host = 14 more (15 total -> overflows panel)
      for (let i = 1; i <= 5; i++) await sendChat(host, `scroll-h-${i}`)
      for (let i = 1; i <= 5; i++) await sendChat(guest, `scroll-g-${i}`)
      await wait(3200)
      for (let i = 6; i <= 9; i++) await sendChat(host, `scroll-h-${i}`)
      await waitForMessage(guest, 'scroll-h-9')

      const metrics = await guest.evaluate(() => {
        const list = document.querySelector('.chat-messages')
        return { scrollHeight: list.scrollHeight, clientHeight: list.clientHeight, scrollTop: list.scrollTop }
      })
      assert(metrics.scrollHeight > metrics.clientHeight, `chat list did not overflow: ${JSON.stringify(metrics)}`)

      // Scroll up to top, blur input to room heading/body, send new message from host
      await guest.evaluate(() => {
        document.querySelector('.chat-messages').scrollTop = 0
        document.activeElement?.blur()
      })
      await wait(100)
      await sendChat(host, 'incoming-while-scrolled-up')
      await waitForMessage(guest, 'incoming-while-scrolled-up')
      const after = await guest.evaluate(() => ({
        scrollTop: document.querySelector('.chat-messages').scrollTop,
        activeTag: document.activeElement?.getAttribute('aria-label') || document.activeElement?.tagName,
        hasJump: Boolean(document.querySelector('.chat-jump')),
      }))
      assert(after.scrollTop === 0, `forcibly scrolled down! scrollTop=${after.scrollTop}`)
      assert(after.activeTag !== 'Chat message', `stole focus to chat input! active=${after.activeTag}`)
      assert(after.hasJump, 'missing New messages jump button')
      await btn(guest, 'New messages ↓').click()
      const jumped = await guest.evaluate(() => {
        const l = document.querySelector('.chat-messages')
        return l.scrollHeight - l.scrollTop - l.clientHeight
      })
      assert(jumped <= 10, `jump button did not reach bottom: gap=${jumped}`)

      // Close chat, reload guest -> unread dot must NOT reappear falsely; open -> no duplicate IDs/messages
      await btn(guest, 'Close chat').click()
      await guest.reload()
      await guest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })
      await wait(500)
      assert.equal(await guest.getByTestId('chat-unread').count(), 0, 'false unread dot after reconnect')
      await chatTrigger(guest).click()
      await waitForMessage(guest, 'incoming-while-scrolled-up')
      const dupCheck = await guest.evaluate(() => {
        const texts = Array.from(document.querySelectorAll('.chat-text')).map(el => el.textContent)
        return { total: texts.length, unique: new Set(texts).size }
      })
      assert.equal(dupCheck.total, dupCheck.unique, `duplicate messages after reconnect: ${JSON.stringify(dupCheck)}`)
      return `overflow=${metrics.scrollHeight}/${metrics.clientHeight}, stayedAtTop=true, jumpGap=${jumped}, msgs=${dupCheck.total}`
    })

    // A7: Mobile viewport layout (390x844)
    await runCase('Mobile viewport layout (390x844) keeps chat accessible and within bounds', async () => {
      const mCtx = await browser.newContext({ viewport: { width: 390, height: 844 } })
      const mobile = await mCtx.newPage()
      await mobile.goto(link)
      await mobile.getByPlaceholder('Enter your name').fill('MobileGuest')
      await btn(mobile, 'Join room').click()
      await mobile.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })
      await chatTrigger(mobile).click()
      await chatPanel(mobile).waitFor()
      const box = await chatPanel(mobile).boundingBox()
      const inputBox = await mobile.getByRole('textbox', { name: 'Chat message' }).boundingBox()
      const sendBox = await btn(mobile, 'Send').boundingBox()
      assert(box.x >= 0 && box.x + box.width <= 390.5 && box.y >= 0 && box.y + box.height <= 844.5,
        `mobile panel out of bounds: ${JSON.stringify(box)}`)
      assert(inputBox && sendBox && sendBox.x + sendBox.width <= 390.5, 'mobile send button clipped')
      await mCtx.close()
      return `panel=${Math.round(box.width)}x${Math.round(box.height)} at (${Math.round(box.x)},${Math.round(box.y)})`
    })

    // End Windows host room
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await guest.getByText('Room closed', { exact: true }).waitFor({ timeout: 5000 })
    await guestCtx.close()
    await hostBrowser.close()
    desktopProc.kill()

    // ===== PART B: Browser Host (vibesync-server.exe) + Browser Guest + Browser Fullscreen =====
    const serverProc = spawn(path.join(root, 'bin/vibesync-server.exe'), ['-web', path.join(root, 'frontend/dist'), '-port', '8799'])
    procs.push(serverProc)
    for (let i = 0; i < 40; i++) {
      try {
        const res = await fetch('http://localhost:8799/api/health')
        if (res.ok) break
      } catch { await wait(200) }
    }
    const bHostCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const bHost = await bHostCtx.newPage()
    await bHost.goto('http://localhost:8799')
    await bHost.getByPlaceholder('Enter your name').fill('WebHost')
    await bHost.getByRole('switch').uncheck()
    await btn(bHost, 'Create room').click()
    await bHost.getByText('Your room', { exact: true }).waitFor({ timeout: 5000 })
    const bCode = (await bHost.locator('.invite strong').innerText()).trim()

    const bGuestCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const bGuest = await bGuestCtx.newPage()
    await bGuest.goto(`http://localhost:8799/#join=${bCode}`)
    await bGuest.getByPlaceholder('Enter your name').fill('WebGuest')
    await btn(bGuest, 'Join room').click()
    await bGuest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })

    await runCase('Browser host path: chat both ways + global/member permissions', async () => {
      await chatTrigger(bHost).click()
      await sendChat(bHost, 'web-host-hi')
      await bGuest.getByTestId('chat-unread').waitFor({ timeout: 5000 })
      await chatTrigger(bGuest).click()
      await waitForMessage(bGuest, 'web-host-hi')
      await sendChat(bGuest, 'web-guest-hi')
      await waitForMessage(bHost, 'web-guest-hi')

      const gToggle = bHost.getByRole('checkbox', { name: 'Everyone can send chat' })
      await gToggle.uncheck()
      await bGuest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await bHost.getByRole('combobox', { name: /Chat send for WebGuest/ }).selectOption('allow')
      await bGuest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      await sendChat(bGuest, 'web-override-ok')
      await waitForMessage(bHost, 'web-override-ok')
      await gToggle.check()
      await bHost.getByRole('combobox', { name: /Chat send for WebGuest/ }).selectOption('inherit')
      return 'browser host chat and permission toggles passed'
    })

    await runCase('Browser fullscreen: chat visibility, dragging & Escape behavior', async () => {
      await btn(bHost, 'Fullscreen').click()
      await bHost.waitForFunction(() => Boolean(document.fullscreenElement), null, { timeout: 5000 })
      assert(await chatPanel(bHost).isVisible(), 'chat panel hidden in browser fullscreen')
      const hb = await chatPanel(bHost).locator('.chat-heading').boundingBox()
      await bHost.mouse.move(hb.x + hb.width / 2, hb.y + hb.height / 2)
      await bHost.mouse.down()
      await bHost.mouse.move(100, 100, { steps: 4 })
      await bHost.mouse.up()
      const dragged = await chatPanel(bHost).boundingBox()
      assert(dragged.x >= 0 && dragged.y >= 0, 'dragged off screen in browser fullscreen')

      await bHost.getByRole('textbox', { name: 'Chat message' }).focus()
      await bHost.keyboard.press('Escape')
      await wait(400)
      const fsAfter = await bHost.evaluate(() => ({
        panelOpen: Boolean(document.querySelector('.chat-panel')),
        fsActive: Boolean(document.fullscreenElement),
      }))
      assert(!fsAfter.panelOpen, 'chat panel did not close on Escape in browser fullscreen')
      assert(fsAfter.fsActive, 'Escape exited browser fullscreen despite open chat panel!')
      return 'chat closed, browser fullscreen stayed active'
    })

    bHost.once('dialog', d => d.accept())
    await btn(bHost, 'End room').click()
    await bGuest.getByText('Room closed', { exact: true }).waitFor({ timeout: 5000 })
    await bGuestCtx.close()
    await bHostCtx.close()
    serverProc.kill()

    console.log('\n=== SUMMARY ===')
    for (const r of results) console.log(`${r.status}: ${r.name}${r.detail ? ' — ' + r.detail : ''}`)
    if (results.some(r => r.status === 'FAIL')) process.exitCode = 1
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
  }
}

main().catch(err => { console.error(err); process.exitCode = 1 })
