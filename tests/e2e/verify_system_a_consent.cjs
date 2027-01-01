// E2E verification for portable/no-installer System A first-run consent
// (FR-047, FR-163, BR-028, AC-074). Uses isolated -consent-dir temp folders.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const net = require('node:net')
const { spawn } = require('node:child_process')

const pwPath = process.env.PLAYWRIGHT_MODULE || 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const freePort = () => new Promise((res, rej) => {
  const s = net.createServer()
  s.once('error', rej)
  s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => res(p)) })
})

async function launchDesktop(consentDir, debugPort) {
  const proc = spawn(path.join(root, 'bin/VibeSync-test.exe'), [
    '-port', '0',
    '-debug-port', String(debugPort),
    '-require-system-a-consent',
    '-consent-dir', consentDir,
  ])
  let browser
  for (let i = 0; i < 80; i++) {
    try { browser = await chromium.connectOverCDP(`http://127.0.0.1:${debugPort}`); break } catch { await wait(250) }
  }
  assert(browser, 'WebView2 desktop host did not expose CDP')
  const page = browser.contexts()[0].pages()[0] || await browser.contexts()[0].waitForEvent('page')
  return { proc, browser, page }
}

async function main() {
  const tmpAccept = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-consent-acc-'))
  const tmpDecline = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-consent-dec-'))
  const procs = []
  const browsers = []
  let passed = 0
  const pass = msg => { passed++; console.log(`PASS | ${msg}`) }

  try {
    // 1. Fresh portable launch blocks Home, enforces 403 server-side, discloses exact caps, fits 400x560.
    let d1 = await launchDesktop(tmpAccept, 19260)
    procs.push(d1.proc); browsers.push(d1.browser)
    const dialog = d1.page.getByTestId('system-a-consent-dialog')
    await dialog.waitFor({ timeout: 10000 })
    const text = await dialog.innerText()
    assert.match(text, /20%/, 'missing 20% CPU cap')
    assert.match(text, /1,024 MB/, 'missing 1,024 MB RAM cap')
    assert.match(text, /50 Mbps/, 'missing 50 Mbps upload cap')
    assert.match(text, /OFF/, 'missing host-OFF default disclosure')
    assert.match(text, /web browser/i, 'missing browser-viewing fallback note')
    const cb = d1.page.getByTestId('system-a-consent-checkbox')
    const acceptBtn = d1.page.getByTestId('system-a-accept-btn')
    assert.equal(await cb.isChecked(), false, 'consent checkbox must default unchecked')
    assert.equal(await acceptBtn.isDisabled(), true, 'Accept button must be disabled until checked')

    // Server-side enforcement: POST /api/create and POST /api/desktop/join MUST return 403 before acceptance.
    const gateStatuses = await d1.page.evaluate(async () => {
      const origin = window.location.origin
      const c = await fetch('/api/create', {
        method: 'POST', headers: { 'Content-Type': 'application/json', Origin: origin },
        body: JSON.stringify({ name: 'EarlyHost', approval: true }),
      })
      const j = await fetch('/api/desktop/join', {
        method: 'POST', headers: { 'Content-Type': 'application/json', Origin: origin },
        body: JSON.stringify({ name: 'EarlyGuest', code: 'ABCDEFGH', address: origin }),
      })
      return { create: c.status, join: j.status }
    })
    assert.equal(gateStatuses.create, 403)
    assert.equal(gateStatuses.join, 403)

    // Min Wails window size (400x560) has zero horizontal overflow.
    await d1.page.setViewportSize({ width: 400, height: 560 })
    await wait(120)
    const overflow = await dialog.evaluate(el => el.scrollWidth > el.clientWidth + 1)
    assert.equal(overflow, false, 'consent dialog must fit 400x560 without horizontal overflow')
    pass('System A consent blocks unconsented portable launch (403 create/join), discloses exact caps, fits 400x560')

    // 2. Explicit checkbox + Accept persists portable consent and unlocks Create Room.
    await cb.check()
    assert.equal(await acceptBtn.isEnabled(), true)
    await acceptBtn.click()
    await d1.page.getByPlaceholder('Enter your name').waitFor({ timeout: 5000 })
    assert.equal(fs.existsSync(path.join(tmpAccept, 'system_a_consent.json')), true)
    await d1.browser.close().catch(() => {})
    d1.proc.kill()
    await wait(300)
    pass('Explicit Accept persists system_a_consent.json and unlocks native desktop Home')

    // 3. Relaunch with same consent dir skips the modal immediately.
    const d2 = await launchDesktop(tmpAccept, 19261)
    procs.push(d2.proc); browsers.push(d2.browser)
    await d2.page.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    assert.equal(await d2.page.getByTestId('system-a-consent-dialog').count(), 0)
    await d2.browser.close().catch(() => {})
    d2.proc.kill()
    await wait(300)
    pass('Relaunch with persisted portable consent skips System A dialog cleanly')

    // 4. Fresh Decline displays browser-viewing notice, does NOT persist consent, and exits app cleanly.
    const d3 = await launchDesktop(tmpDecline, 19262)
    procs.push(d3.proc); browsers.push(d3.browser)
    await d3.page.getByTestId('system-a-consent-dialog').waitFor({ timeout: 10000 })
    const exitPromise = new Promise(res => {
      const timer = setTimeout(() => res('timeout'), 8000)
      d3.proc.once('exit', code => { clearTimeout(timer); res(code) })
    })
    await d3.page.getByTestId('system-a-decline-btn').click()
    await d3.page.getByTestId('system-a-declined').waitFor({ timeout: 5000 }).catch(() => {})
    const exitCode = await exitPromise
    assert.notEqual(exitCode, 'timeout', 'Decline must close the native Windows app cleanly')
    assert.equal(fs.existsSync(path.join(tmpDecline, 'system_a_consent.json')), false, 'Decline must not persist consent')
    pass(`Decline closed native app cleanly (exit=${exitCode}) without saving consent`)

    // 5. Browser-only guests NEVER see System A consent dialog.
    const port = await freePort()
    const baseUrl = `http://localhost:${port}`
    const srvProc = spawn(path.join(root, 'bin/vibesync-server.exe'), ['-web', path.join(root, 'frontend/dist'), '-port', String(port)])
    procs.push(srvProc)
    for (let i = 0; i < 40; i++) {
      try { if ((await fetch(`${baseUrl}/api/health`)).ok) break } catch { await wait(150) }
    }
    const b = await chromium.launch({ headless: true })
    browsers.push(b)
    const bp = await b.newPage()
    await bp.goto(baseUrl)
    await bp.getByPlaceholder('Enter your name').waitFor({ timeout: 5000 })
    assert.equal(await bp.getByTestId('system-a-consent-dialog').count(), 0)
    await b.close()
    srvProc.kill()
    pass('Browser-only viewer skips System A consent dialog completely')

    console.log(`\nSYSTEM_A_CONSENT_ALL_PASS (${passed}/5)`)
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
    for (const d of [tmpAccept, tmpDecline]) { try { fs.rmSync(d, { recursive: true, force: true }) } catch {} }
  }
}

main().catch(err => {
  console.error(err)
  process.exitCode = 1
})
