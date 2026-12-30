// Isolated client-side trust & XSS negative E2E check.
// Uses harmless payloads only against a local temporary VibeSync-test.exe instance.
const assert = require('node:assert/strict')
const { spawn } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')

const root = path.resolve(__dirname, '..', '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (p, name) => p.getByRole('button', { name, exact: true }).last()

async function main() {
  const debugPort = 19600 + (process.pid % 200)
  const appData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-sec-e2e-'))
  const app = spawn(path.join(root, 'bin', 'VibeSync-test.exe'), ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, LOCALAPPDATA: appData, VIBESYNC_FFMPEG_DIR: path.join(root, '.tools', 'ffmpeg') },
  })
  let native, chrome
  try {
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + debugPort) }
      catch { await wait(200) }
    }
    assert(native, 'failed to attach to VibeSync-test.exe')
    const host = native.contexts()[0].pages()[0]
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.evaluate(() => { window._x = undefined; window.__xss = undefined })

    // Create room with approval ON.
    await host.getByPlaceholder('Enter your name').fill('AuditHost')
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const base = 'http://localhost:' + new URL(host.url()).port

    // Host cookies must be HttpOnly (unreadable via document.cookie).
    const hostDocCookies = await host.evaluate(() => document.cookie)
    assert(!hostDocCookies.includes('vs_owner'), `vs_owner leaked to JS: ${hostDocCookies}`)
    assert(!hostDocCookies.includes('vs_desktop'), `vs_desktop leaked to JS: ${hostDocCookies}`)

    chrome = await chromium.launch({ executablePath: process.env.VIBESYNC_BROWSER || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe', headless: true })
    const ctx = await chrome.newContext()
    const guest = await ctx.newPage()
    const guestPayloadName = '<img src=x onerror=window._x=1>'
    await guest.goto(base + '/#join=' + code)
    await guest.evaluate(() => { window._x = undefined; window.__xss = undefined })
    await guest.getByPlaceholder('Enter your name').fill(guestPayloadName)
    await btn(guest, 'Join room').click()
    await guest.getByRole('status').filter({ hasText: /Waiting for host approval/i }).waitFor({ timeout: 5000 })

    // Pending guest URL must strip invite code; storage must hold ONLY display name & opaque guest token.
    const guestHash = await guest.evaluate(() => location.hash)
    assert.equal(guestHash, '', `invite code remained in URL hash: ${guestHash}`)
    const lsKeys = await guest.evaluate(() => Object.keys(localStorage))
    assert.deepEqual(lsKeys, ['vibesync.displayName.v1'], `unexpected localStorage keys: ${lsKeys}`)

    // Host opens Notifications to render pending guest's XSS-payload name and accepts.
    await host.getByRole('button', { name: /Notifications/i }).click()
    await host.getByRole('button', { name: new RegExp('^Accept ') }).waitFor({ timeout: 5000 })
    await host.getByRole('button', { name: new RegExp('^Accept ') }).click()
    await guest.locator('.room-status-pill').waitFor({ timeout: 5000 })

    // Guest sends harmless HTML/script payload in chat.
    const chatToggle = guest.getByRole('button', { name: /Chat/i }).first()
    if (!(await guest.getByLabel('Chat message').isVisible().catch(() => false))) {
      await chatToggle.click()
    }
    await guest.getByLabel('Chat message').fill('<script>window.__xss=2</script><img src=x onerror="window.__xss=3">')
    await guest.getByLabel('Chat message').press('Enter')
    await wait(500)
    await host.getByRole('button', { name: /Close notifications/i }).click()
    if (!(await host.getByLabel('Chat message').isVisible().catch(() => false))) {
      await host.getByRole('button', { name: /Chat/i }).first().click()
    }
    await host.getByText('<script>window.__xss=2</script>', { exact: false }).waitFor({ timeout: 5000 })

    // Verify zero script execution on both host WebView2 and guest Chrome.
    assert.equal(await host.evaluate(() => window._x ?? window.__xss), undefined, 'XSS executed on host!')
    assert.equal(await guest.evaluate(() => window._x ?? window.__xss), undefined, 'XSS executed on guest!')

    // Guest must NOT see room code, waiting queue, host cache location, or log path.
    assert.equal(await guest.getByTestId('room-code').count(), 0, 'guest saw host room code')
    await guest.getByRole('button', { name: /Settings/i }).click()
    const guestSettingsText = await guest.locator('.settings-panel').innerText()
    assert(!guestSettingsText.includes(code), 'guest settings leaked room code')
    assert(!/Storage & cache/i.test(guestSettingsText), 'guest saw host storage & cache controls')
    assert(!/Operational log/i.test(guestSettingsText), 'guest saw host operational log path')
    assert(!/Invite & network/i.test(guestSettingsText), 'guest saw host invite & network controls')
    assert(!/Access & approvals/i.test(guestSettingsText), 'guest saw host approval controls')

    // Guest calling host-only /api/cache and /api/admin directly from page context must receive 403.
    const statusChecks = await guest.evaluate(async () => {
      const cache = await fetch('/api/cache')
      const admin = await fetch('/api/admin', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'end' }),
      })
      const open = await fetch('/api/desktop/open', { method: 'POST' })
      return { cache: cache.status, admin: admin.status, open: open.status }
    })
    assert.deepEqual(statusChecks, { cache: 403, admin: 403, open: 403 }, `unexpected guest API statuses: ${JSON.stringify(statusChecks)}`)

    // End room cleanly as host.
    host.once('dialog', d => d.accept())
    await host.getByRole('button', { name: /Settings/i }).last().click()
    await btn(host, 'End room').click()
    await wait(800)
    console.log('CLIENT_TRUST_SECURITY_E2E_PASS', JSON.stringify(statusChecks))
  } finally {
    if (chrome) await chrome.close().catch(() => {})
    app.kill()
    await wait(500)
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
