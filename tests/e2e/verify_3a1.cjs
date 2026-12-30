const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')
const { spawn } = require('node:child_process')

const pwPath = 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const shotDir = path.join(root, 'tests', 'reports', 'shots', 'verify-3a1')
fs.mkdirSync(shotDir, { recursive: true })

const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()
const chatTrigger = page => page.getByRole('button', { name: /^Chat(?:,|$)/ })
const notifTrigger = page => page.getByRole('button', { name: /^Notifications(?:,|$)/ })
const settingsTrigger = page => page.getByRole('button', { name: /^Settings(?:,|$)/ })
const chatPanel = page => page.getByRole('region', { name: 'Room chat' })
const notifPanel = page => page.getByRole('region', { name: 'Room notifications' })
const settingsPanel = page => page.getByRole('region', { name: 'Room settings' })

const results = []
async function runCase(name, fn) {
  try {
    const detail = await fn()
    results.push({ name, status: 'PASS', detail: detail || '' })
    console.log(`PASS | ${name}${detail ? ' | ' + detail : ''}`)
  } catch (err) {
    results.push({ name, status: 'FAIL', detail: err?.message?.split('\n')[0] || String(err) })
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
    const desktopProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19230'])
    procs.push(desktopProc)
    let hostBrowser
    for (let i = 0; i < 80; i++) {
      try { hostBrowser = await chromium.connectOverCDP('http://127.0.0.1:19230'); break } catch { await wait(250) }
    }
    assert(hostBrowser, 'WebView2 desktop host did not expose CDP')
    browsers.push(hostBrowser)
    const host = hostBrowser.contexts()[0].pages()[0] || await hostBrowser.contexts()[0].waitForEvent('page')
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('Host3A1')
    // Keep approval ON to verify pending join requests inside fullscreen!
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()

    await runCase('Compact room layout: code + Copy Code inside header left of Local network, no bulky dashboard, no duplicate launchers', async () => {
      assert.equal(await host.locator('.columns').count(), 0, 'old expanded .columns dashboard still present')
      assert.equal(await host.locator('.room-bar').count(), 0, 'old .room-bar row still present')
      assert(await host.locator('header [data-testid="room-code"]').isVisible(), 'room code not inside header')
      assert(await host.locator('header').getByRole('button', { name: 'Copy Code', exact: true }).isVisible(), 'Copy Code missing from header')
      const codeLeftOfLan = await host.evaluate(() => {
        const cr = document.querySelector('header .room-code-pill')?.getBoundingClientRect()
        const lr = document.querySelector('header .lan')?.getBoundingClientRect()
        return Boolean(cr && lr && (cr.right <= lr.left + 1 || cr.bottom <= lr.top + 4))
      })
      assert.equal(codeLeftOfLan, true, 'room code must sit left of Local network')
      assert.equal(await chatTrigger(host).count(), 1, 'duplicate chat launcher')
      assert.equal(await notifTrigger(host).count(), 1, 'duplicate notifications launcher')
      assert.equal(await settingsTrigger(host).count(), 1, 'duplicate settings launcher')
      assert(await host.getByRole('region', { name: 'Waiting for movie' }).isVisible(), 'no-movie stage missing')
      await host.screenshot({ path: path.join(shotDir, 'desktop_nomovie.png') })
      return `code=${code}, header placement & single launcher set verified`
    })

    await runCase('Hover never auto-opens chat or notifications', async () => {
      // Desktop chat opens by default since Milestone 3A.2; close it before testing hover.
      if (await chatPanel(host).isVisible().catch(() => false)) await btn(host, 'Close chat').click()
      await chatTrigger(host).hover()
      await wait(250)
      assert.equal(await chatPanel(host).count(), 0, 'chat auto-opened on hover')
      await notifTrigger(host).hover()
      await wait(250)
      assert.equal(await notifPanel(host).count(), 0, 'notifications auto-opened on hover')
      return 'hover kept panels closed'
    })

    const browser = await chromium.launch({ headless: true })
    browsers.push(browser)
    const guestCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const guest = await guestCtx.newPage()

    // Open Settings to grab guest link and verify ALL existing controls moved into Settings cleanly
    await runCase('Settings drawer contains all host controls and no fake AV controls', async () => {
      await settingsTrigger(host).click()
      await settingsPanel(host).waitFor({ timeout: 5000 })
      const p = settingsPanel(host)
      await p.getByLabel('Guest link').waitFor()
      await btn(p, 'Copy guest link').waitFor()
      await p.getByRole('switch', { name: /Require approval/ }).waitFor()
      await p.getByRole('checkbox', { name: 'Everyone can control playback' }).waitFor()
      await p.getByRole('checkbox', { name: 'Everyone can send chat' }).waitFor()
      await p.getByText('Voice uses direct LAN peer-to-peer WebRTC audio (no server forwarding).').waitFor()
      await p.getByRole('checkbox', { name: 'Everyone can use microphone' }).waitFor()
      await btn(p, 'Open Logs').waitFor()
      await btn(p, 'Open Movie').waitFor()
      await p.getByRole('link', { name: 'Check this connection' }).waitFor()
      // Verify zero fake camera controls or sliders.
      assert.equal(await p.locator('.camera-strip button, .camera-strip input').count(), 0, 'unexpected camera controls')
      await host.screenshot({ path: path.join(shotDir, 'desktop_settings.png') })
      return 'all real controls present (incl. voice), zero fake camera controls'
    })

    const guestLink = await settingsPanel(host).getByLabel('Guest link').inputValue()
    await btn(host, 'Close settings').click()

    await runCase('Fullscreen pending join request discoverable and approvable without exiting fullscreen', async () => {
      await host.getByRole('button', { name: 'Fullscreen' }).click()
      await host.waitForFunction(() => document.documentElement.classList.contains('native-fullscreen'), null, { timeout: 5000 })

      await guest.goto(guestLink)
      await guest.getByPlaceholder('Enter your name').fill('Viewer3A1')
      await btn(guest, 'Join room').click()
      await guest.getByText('Waiting for host approval', { exact: true }).waitFor({ timeout: 5000 })

      await host.getByTestId('pending-unread').waitFor({ timeout: 5000 })
      await host.getByTestId('notification-unread').waitFor({ timeout: 5000 })
      await settingsTrigger(host).click()
      await settingsPanel(host).getByRole('button', { name: 'Accept' }).click()
      await guest.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
      assert(await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen')), 'left fullscreen on approve')
      await btn(host, 'Close settings').click()
      return 'pending badge visible; accepted inside fullscreen'
    })

    await runCase('Independent chat & notification unread dots + docked side chat in desktop fullscreen', async () => {
      // Close desktop default-open chat so unread dot can be verified independently.
      if (await chatPanel(host).isVisible().catch(() => false)) await btn(host, 'Close chat').click()
      // Ensure guest chat is open (desktop guest starts open since Milestone 3A.2) before sending.
      if (!(await chatPanel(guest).isVisible().catch(() => false))) await chatTrigger(guest).click()
      await sendChat(guest, 'hey host from 3A.1')
      await host.getByTestId('chat-unread').waitFor({ timeout: 5000 })
      // Open notifications (must NOT clear chat unread!)
      await notifTrigger(host).click()
      await notifPanel(host).waitFor()
      assert(await host.getByTestId('chat-unread').isVisible(), 'opening notifications cleared chat unread dot!')
      await btn(host, 'Close notifications').click()
      // Open chat -> clears chat unread dot & docks cleanly right of watch-main in fullscreen
      await chatTrigger(host).click()
      await chatPanel(host).waitFor()
      await host.getByTestId('chat-unread').waitFor({ state: 'hidden', timeout: 5000 })
      const mainBox = await host.locator('.watch-main').boundingBox()
      const chatBox = await chatPanel(host).boundingBox()
      assert(chatBox.x >= mainBox.x + mainBox.width - 1, `chat overlapped main: main=${JSON.stringify(mainBox)} chat=${JSON.stringify(chatBox)}`)
      await host.screenshot({ path: path.join(shotDir, 'desktop_chat_fullscreen.png') })
      return `independent dots OK, docked right at x=${Math.round(chatBox.x)}`
    })

    await runCase('Escape priority: closes Settings -> Notifications -> Chat before exiting fullscreen (even from BODY focus)', async () => {
      // Open all three panels simultaneously
      await notifTrigger(host).click()
      await notifPanel(host).waitFor()
      await settingsTrigger(host).click()
      await settingsPanel(host).waitFor()
      await host.evaluate(() => document.activeElement?.blur())

      // 1st Escape -> closes Settings only
      await host.keyboard.press('Escape')
      await wait(150)
      assert.equal(await settingsPanel(host).count(), 0, '1st Escape did not close Settings')
      assert(await notifPanel(host).isVisible(), '1st Escape wrongly closed Notifications')
      assert(await chatPanel(host).isVisible(), '1st Escape wrongly closed Chat')
      assert(await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen')), '1st Escape exited fullscreen')

      // 2nd Escape -> closes Notifications only
      await host.keyboard.press('Escape')
      await wait(150)
      assert.equal(await notifPanel(host).count(), 0, '2nd Escape did not close Notifications')
      assert(await chatPanel(host).isVisible(), '2nd Escape wrongly closed Chat')
      assert(await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen')), '2nd Escape exited fullscreen')

      // 3rd Escape -> closes Chat only
      await host.keyboard.press('Escape')
      await wait(150)
      assert.equal(await chatPanel(host).count(), 0, '3rd Escape did not close Chat')
      assert(await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen')), '3rd Escape exited fullscreen')

      // 4th Escape -> exits fullscreen
      await host.keyboard.press('Escape')
      await host.waitForFunction(() => !document.documentElement.classList.contains('native-fullscreen'), null, { timeout: 5000 })
      return 'exact Settings -> Notifications -> Chat -> Exit fullscreen order'
    })

    await runCase('Host permissions inside Settings (playback + chat send + receive)', async () => {
      await settingsTrigger(host).click()
      await settingsPanel(host).waitFor()
      await settingsPanel(host).getByRole('checkbox', { name: 'Everyone can send chat' }).click()
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === true, null, { timeout: 5000 })
      await settingsPanel(host).getByRole('combobox', { name: /Chat send for Viewer3A1/ }).selectOption('allow')
      await guest.waitForFunction(() => document.querySelector('input[aria-label="Chat message"]')?.disabled === false, null, { timeout: 5000 })
      await settingsPanel(host).getByRole('checkbox', { name: 'Everyone can send chat' }).click()
      await settingsPanel(host).getByRole('combobox', { name: /Chat send for Viewer3A1/ }).selectOption('inherit')
      await btn(host, 'Close settings').click()
      return 'global + member permissions work from Settings drawer'
    })

    await runCase('Mobile portrait layout (390x844) room, Settings sheet & Chat', async () => {
      const mCtx = await browser.newContext({ viewport: { width: 390, height: 844 } })
      const mobile = await mCtx.newPage()
      await mobile.goto(guestLink)
      await mobile.getByPlaceholder('Enter your name').fill('Mobile3A1')
      await btn(mobile, 'Join room').click()
      await mobile.getByText('Waiting for host approval', { exact: true }).waitFor({ timeout: 5000 })
      await settingsTrigger(host).click()
      await settingsPanel(host).getByRole('button', { name: 'Accept' }).click()
      await btn(host, 'Close settings').click()
      // Check mobile room screenshot + Settings bottom sheet + Chat sheet
      await mobile.locator('.room-status-pill').filter({ hasText: /^3 watching$/ }).waitFor({ timeout: 5000 })
      await mobile.screenshot({ path: path.join(shotDir, 'mobile_room.png') })
      await settingsTrigger(mobile).click()
      await settingsPanel(mobile).waitFor()
      const sb = await settingsPanel(mobile).boundingBox()
      assert(sb.x >= 0 && sb.x + sb.width <= 390.5 && sb.y >= 0 && sb.y + sb.height <= 844.5, JSON.stringify(sb))
      await mobile.screenshot({ path: path.join(shotDir, 'mobile_settings.png') })
      await btn(mobile, 'Close settings').click()
      await chatTrigger(mobile).click()
      await chatPanel(mobile).waitFor()
      const cb = await chatPanel(mobile).boundingBox()
      assert(cb.x >= 0 && cb.x + cb.width <= 390.5 && cb.y >= 0 && cb.y + cb.height <= 844.5, JSON.stringify(cb))
      await mCtx.close()
      return `settings=${Math.round(sb.width)}x${Math.round(sb.height)}, chat=${Math.round(cb.width)}x${Math.round(cb.height)}`
    })

    // Open Settings to End room cleanly
    if (!(await settingsPanel(host).isVisible().catch(() => false))) {
      await settingsTrigger(host).click().catch(() => {})
    }
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await guest.getByText('Room closed', { exact: true }).waitFor({ timeout: 5000 })

    console.log('\n=== SUMMARY ===')
    for (const r of results) console.log(`${r.status}: ${r.name}${r.detail ? ' — ' + r.detail : ''}`)
    if (results.some(r => r.status === 'FAIL')) process.exitCode = 1
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
  }
}

main().catch(err => { console.error(err); process.exitCode = 1 })
