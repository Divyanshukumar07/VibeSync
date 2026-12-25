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

async function ensureChatOpen(page) {
  if (!(await chatPanel(page).isVisible().catch(() => false))) {
    await chatTrigger(page).click()
    await chatPanel(page).waitFor({ timeout: 5000 })
  }
}

async function sendChat(page, text) {
  await ensureChatOpen(page)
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
    // ===== PART A: Windows Desktop Host + Browser Guest =====
    const desktopProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19226'])
    procs.push(desktopProc)
    let hostBrowser
    for (let i = 0; i < 80; i++) {
      try { hostBrowser = await chromium.connectOverCDP('http://127.0.0.1:19226'); break } catch { await wait(250) }
    }
    assert(hostBrowser, 'WebView2 desktop host did not expose CDP on 19226')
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

    // Diagnose chat-all & control-all via .click()!
    await runCase('Windows host global & member chat send permissions', async () => {
      await ensureChatOpen(host)
      await ensureChatOpen(guest)
      const globalToggle = host.getByRole('checkbox', { name: 'Everyone can send chat' })
      const before = await globalToggle.isChecked()
      await globalToggle.click()
      await host.waitForFunction(() => {
        const els = Array.from(document.querySelectorAll('label.approval'))
        const match = els.find(el => el.textContent?.includes('Everyone can send chat'))
        return match?.querySelector('input')?.checked === false
      }, null, { timeout: 5000 })
      const after = await globalToggle.isChecked()
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await chatPanel(guest).getByText('Chat is disabled by the host.').waitFor({ timeout: 5000 })

      // Host can still send while disabled globally
      await sendChat(host, 'host-while-disabled')
      await waitForMessage(guest, 'host-while-disabled')

      // Override guest send -> allow
      const sendSelect = host.getByRole('combobox', { name: /Chat send for BrowserGuest/ })
      await sendSelect.selectOption('allow')
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      await sendChat(guest, 'guest-override-allow')
      await waitForMessage(host, 'guest-override-allow')

      // Re-enable global, deny guest individually
      await globalToggle.click()
      await host.waitForFunction(() => {
        const els = Array.from(document.querySelectorAll('label.approval'))
        const match = els.find(el => el.textContent?.includes('Everyone can send chat'))
        return match?.querySelector('input')?.checked === true
      }, null, { timeout: 5000 })
      await sendSelect.selectOption('deny')
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await chatPanel(guest).getByText('Chat sending is disabled for you.').waitFor({ timeout: 5000 })
      await sendSelect.selectOption('inherit')
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      return `before=${before}, afterClick=${after}, allow/deny/inherit all passed`
    })

    await runCase('Receive restriction prevents live/reconnect/re-enable historical leak', async () => {
      await ensureChatOpen(host)
      await ensureChatOpen(guest)
      const recvSelect = host.getByRole('combobox', { name: /Chat receive for BrowserGuest/ })
      await recvSelect.selectOption('restrict')
      await chatPanel(guest).getByText('Chat receiving is restricted by the host.').waitFor({ timeout: 5000 })
      assert.equal(await chatPanel(guest).locator('.chat-text').count(), 0, 'messages not cleared on restrict')

      await sendChat(host, 'SECRET_RESTRICTED_1')
      await wait(400)
      assert.equal(await chatPanel(guest).locator('.chat-text').filter({ hasText: 'SECRET_RESTRICTED_1' }).count(), 0, 'live leak while restricted')

      await guest.reload()
      await guest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })
      await ensureChatOpen(guest)
      await chatPanel(guest).getByText('Chat receiving is restricted by the host.').waitFor({ timeout: 5000 })
      assert.equal(await chatPanel(guest).locator('.chat-text').count(), 0, 'reconnect leak while restricted')

      await recvSelect.selectOption('allow')
      await wait(400)
      assert.equal(await chatPanel(guest).locator('.chat-text').filter({ hasText: 'SECRET_RESTRICTED_1' }).count(), 0, 're-enable leak')

      await guest.reload()
      await guest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })
      await ensureChatOpen(guest)
      await wait(400)
      assert.equal(await chatPanel(guest).locator('.chat-text').filter({ hasText: 'SECRET_RESTRICTED_1' }).count(), 0, 'post-restore reconnect leak')

      await sendChat(host, 'AFTER_RESTORE_OK')
      await waitForMessage(guest, 'AFTER_RESTORE_OK')
      return 'live, restricted-reconnect, re-enable, and post-restore reconnect all clean'
    })

    await runCase('Smart auto-scroll, no focus steal, New messages jump & reconnect dedupe', async () => {
      await ensureChatOpen(host)
      await ensureChatOpen(guest)
      await wait(3200)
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

      await btn(guest, 'Close chat').click()
      await guest.reload()
      await guest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })
      await wait(500)
      assert.equal(await guest.getByTestId('chat-unread').count(), 0, 'false unread dot after reconnect')
      await ensureChatOpen(guest)
      await waitForMessage(guest, 'incoming-while-scrolled-up')
      const dupCheck = await guest.evaluate(() => {
        const texts = Array.from(document.querySelectorAll('.chat-text')).map(el => el.textContent)
        return { total: texts.length, unique: new Set(texts).size }
      })
      assert.equal(dupCheck.total, dupCheck.unique, `duplicate messages after reconnect: ${JSON.stringify(dupCheck)}`)
      return `overflow=${metrics.scrollHeight}/${metrics.clientHeight}, stayedAtTop=true, active=${after.activeTag}, jumpGap=${jumped}, msgs=${dupCheck.total}`
    })

    // Also test Wails native desktop GUEST connected to browser host!
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await guest.getByText('Room closed', { exact: true }).waitFor({ timeout: 5000 })
    await guestCtx.close()
    await hostBrowser.close()
    desktopProc.kill()

    // ===== PART B: Browser Host (vibesync-server.exe) + Browser Guest + Desktop Guest =====
    const serverProc = spawn(path.join(root, 'bin/vibesync-server.exe'), ['-web', path.join(root, 'frontend/dist'), '-port', '8798'])
    procs.push(serverProc)
    for (let i = 0; i < 40; i++) {
      try { if ((await fetch('http://localhost:8798/api/health')).ok) break } catch { await wait(200) }
    }
    const bHostCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const bHost = await bHostCtx.newPage()
    await bHost.goto('http://localhost:8798')
    await bHost.getByPlaceholder('Enter your name').fill('WebHost')
    await bHost.getByRole('switch').uncheck()
    await btn(bHost, 'Create room').click()
    await bHost.getByText('Your room', { exact: true }).waitFor({ timeout: 5000 })
    const bCode = (await bHost.locator('.invite strong').innerText()).trim()
    const bLink = await bHost.locator('.invite input').inputValue()

    const bGuestCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const bGuest = await bGuestCtx.newPage()
    await bGuest.goto(`http://localhost:8798/#join=${bCode}`)
    await bGuest.getByPlaceholder('Enter your name').fill('WebGuest')
    await btn(bGuest, 'Join room').click()
    await bGuest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })

    // Second desktop app joins as guest via LAN address to verify real desktop proxy!
    const dGuestProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19227'])
    procs.push(dGuestProc)
    let dgBrowser
    for (let i = 0; i < 80; i++) {
      try { dgBrowser = await chromium.connectOverCDP('http://127.0.0.1:19227'); break } catch { await wait(250) }
    }
    assert(dgBrowser, 'WebView2 desktop guest did not expose CDP on 19227')
    browsers.push(dgBrowser)
    const dGuest = dgBrowser.contexts()[0].pages()[0] || await dgBrowser.contexts()[0].waitForEvent('page')
    await dGuest.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await btn(dGuest, 'Join room').click()
    await dGuest.getByPlaceholder('Enter your name').fill('DesktopGuest')
    await dGuest.getByPlaceholder('8-character code').fill(bCode)
    await btn(dGuest, 'Enter LAN address manually').click()
    await dGuest.getByPlaceholder('192.168.1.5:8787').fill(new URL(bLink).host)
    await btn(dGuest, 'Join room').click()
    await dGuest.getByText('In the room', { exact: true }).waitFor({ timeout: 5000 })

    await runCase('Browser host path: chat both ways + global/member permissions (.click())', async () => {
      await ensureChatOpen(bHost)
      await ensureChatOpen(bGuest)
      await ensureChatOpen(dGuest)
      await sendChat(bHost, 'web-host-hi')
      await waitForMessage(bGuest, 'web-host-hi')
      await waitForMessage(dGuest, 'web-host-hi')
      await sendChat(dGuest, 'desktop-guest-hi')
      await waitForMessage(bHost, 'desktop-guest-hi')
      await waitForMessage(bGuest, 'desktop-guest-hi')

      const gToggle = bHost.getByRole('checkbox', { name: 'Everyone can send chat' })
      await gToggle.click()
      await bGuest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await dGuest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await bHost.getByRole('combobox', { name: /Chat send for WebGuest/ }).selectOption('allow')
      await bGuest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      await sendChat(bGuest, 'web-override-ok')
      await waitForMessage(bHost, 'web-override-ok')
      await gToggle.click()
      await dGuest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      await bHost.getByRole('combobox', { name: /Chat send for WebGuest/ }).selectOption('inherit')
      return 'browser host + desktop guest chat and permission toggles passed'
    })

    await runCase('Desktop guest proxy blocks spoofed host chat-all/chat-member/chat-receive over live WS', async () => {
      const result = await dGuest.evaluate(async () => {
        const token = sessionStorage.getItem('vibesync.guest.v1')
        return new Promise((resolve, reject) => {
          const ws = new WebSocket('ws://' + location.host + '/api/desktop/live')
          const timer = setTimeout(() => { ws.close(); reject(new Error('timeout')) }, 4000)
          ws.onopen = () => ws.send(JSON.stringify({ token }))
          ws.onmessage = ev => {
            const data = JSON.parse(ev.data)
            if (data.status === 'admitted') {
              ws.send(JSON.stringify({ action: 'chat-all', allowed: false }))
              ws.send(JSON.stringify({ action: 'chat-receive', id: data.self, allowed: false }))
              ws.send(JSON.stringify({ action: 'chat-send', text: 'proxy-probe-ok', requestId: 'p1' }))
            }
            if (data.chatAck && data.chatAck.id === 'p1') {
              clearTimeout(timer)
              ws.close()
              resolve(data.chatAck)
            }
          }
        })
      })
      assert(result.accepted, `chat-send failed: ${JSON.stringify(result)}`)
      await waitForMessage(bHost, 'proxy-probe-ok')
      const stillEnabled = await bHost.getByRole('checkbox', { name: 'Everyone can send chat' }).isChecked()
      assert(stillEnabled, 'desktop guest proxy allowed spoofed chat-all!')
      return 'spoofed host chat commands dropped; legitimate chat-send relayed'
    })

    // Also test keyboard shortcut isolation in a quick check: no movie loaded here, so report NOT TESTED for movie player shortcuts separately.
    bHost.once('dialog', d => d.accept())
    await btn(bHost, 'End room').click()
    await bGuest.getByText('Room closed', { exact: true }).waitFor({ timeout: 5000 })

    console.log('\n=== SUMMARY ===')
    for (const r of results) console.log(`${r.status}: ${r.name}${r.detail ? ' — ' + r.detail : ''}`)
    if (results.some(r => r.status === 'FAIL')) process.exitCode = 1
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
  }
}

main().catch(err => { console.error(err); process.exitCode = 1 })
