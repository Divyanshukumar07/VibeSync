// E2E verification for System B explicit consent, independent caps/control vs System A,
// camera-only narrowing, withdrawal, least-privilege guest visibility, and mobile layout
// (FR-171, FR-172, FR-173, FR-174, FR-179, BR-030, BR-032).
const assert = require('node:assert/strict')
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

async function main() {
  const port = await freePort()
  const base = `http://127.0.0.1:${port}`
  const proc = spawn(path.join(root, 'bin/vibesync-server.exe'), ['-port', String(port)])
  let hostBrowser, guestBrowser
  let passed = 0
  const pass = msg => { passed++; console.log(`PASS | ${msg}`) }

  try {
    let ready = false
    for (let i = 0; i < 40; i++) {
      try { const r = await fetch(`${base}/api/health`); if (r.ok) { ready = true; break } } catch {}
      await wait(150)
    }
    assert(ready, 'vibesync-server did not start')

    hostBrowser = await chromium.launch()
    guestBrowser = await chromium.launch()
    const hostPage = await (await hostBrowser.newContext({ viewport: { width: 1280, height: 800 } })).newPage()
    const guestPage = await (await guestBrowser.newContext({ viewport: { width: 1280, height: 800 } })).newPage()

    await hostPage.goto(base)
    await hostPage.getByPlaceholder('Enter your name').fill('HostB')
    await hostPage.locator('button.primary', { hasText: 'Create room' }).click()
    await hostPage.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await hostPage.getByTestId('room-code').innerText()).trim()
    await hostPage.getByRole('button', { name: 'Settings' }).click()

    await guestPage.goto(`${base}/#join=${code}`)
    await guestPage.getByPlaceholder('Enter your name').fill('GuestB1')
    await guestPage.locator('button.primary', { hasText: 'Join room' }).click()
    await hostPage.getByRole('button', { name: 'Accept' }).waitFor({ timeout: 5000 })
    await hostPage.getByRole('button', { name: 'Accept' }).click()
    await guestPage.getByRole('button', { name: 'Settings' }).waitFor({ timeout: 5000 })
    await guestPage.getByRole('button', { name: 'Settings' }).click()

    // 1. Host proposes Camera + Movie task with caps exceeding System A (40% CPU / 2048 MiB / 80 Mbps).
    await hostPage.getByTestId('systemb-propose-form').waitFor({ timeout: 5000 })
    await hostPage.getByLabel('Movie relay', { exact: true }).check()
    await hostPage.getByTestId('systemb-propose-btn').click()
    await guestPage.getByTestId('systemb-accept-btn').waitFor({ timeout: 5000 })
    const guestText = await guestPage.getByTestId('systemb-section').innerText()
    assert.match(guestText, /PROPOSED/)
    assert.match(guestText, /40% CPU \/ 2048 MiB \/ 80 Mbps/)
    pass('System B task proposed without auto-accept; guest sees independent 40%/2048 MiB/80 Mbps terms')

    // 2. Guest explicitly accepts -> 100.00% share & honest "Worker: not running".
    await guestPage.getByTestId('systemb-accept-btn').click()
    await hostPage.waitForFunction(() => {
      const el = document.querySelector('[data-testid="systemb-section"]')
      return el && /ACCEPTED/.test(el.textContent || '') && /100\.00%/.test(el.textContent || '') && /Worker: not running/i.test(el.textContent || '')
    }, { timeout: 5000 })
    pass('Explicit Accept allocates 100.00% share honestly with Worker: not running')

    // 3. FR-179 / FR-173: Host toggles System A ON then OFF -> System B remains ACCEPTED; narrow to Camera-only.
    const sysAToggle = hostPage.getByTestId('system-a-toggle')
    await sysAToggle.click()
    await wait(200)
    await sysAToggle.click()
    await wait(200)
    assert.match(await hostPage.getByTestId('systemb-section').innerText(), /ACCEPTED/)
    await hostPage.getByTestId('systemb-camera-only-btn').click()
    await hostPage.waitForFunction(() => {
      const el = document.querySelector('[data-testid="systemb-section"]')
      return el && /ACCEPTED/.test(el.textContent || '') && !/Movie relay/.test(el.textContent.split('ACCEPTED')[1] || '')
    }, { timeout: 5000 })
    pass('Turning System A OFF preserves System B task; narrowing to Camera-only stays ACCEPTED')

    // 4. Host GET /api/helper/systemb -> 200; Guest -> 403.
    const hApi = await hostPage.evaluate(async () => ({ s: (await fetch('/api/helper/systemb')).status, b: await (await fetch('/api/helper/systemb')).json() }))
    assert.equal(hApi.s, 200)
    assert.equal(hApi.b.independentControl, true)
    assert.equal(hApi.b.systemBWorkersRunning, false)
    const gApi = await guestPage.evaluate(async () => (await fetch('/api/helper/systemb')).status)
    assert.equal(gApi, 403)
    pass('GET /api/helper/systemb returns 200 for host and 403 for guest')

    // 5. Guest withdraws while continuing to watch -> WITHDRAWN; mobile 360x740 zero overflow.
    await guestPage.getByTestId('systemb-withdraw-btn').click()
    await hostPage.waitForFunction(() => {
      const el = document.querySelector('[data-testid="systemb-section"]')
      return el && /WITHDRAWN/.test(el.textContent || '')
    }, { timeout: 5000 })
    await hostPage.setViewportSize({ width: 360, height: 740 })
    await wait(120)
    const overflow = await hostPage.evaluate(() => {
      const panel = document.querySelector('.settings-panel')
      return panel ? panel.scrollWidth > panel.clientWidth + 1 : document.documentElement.scrollWidth > document.documentElement.clientWidth + 1
    })
    assert.equal(overflow, false, 'Settings panel must fit 360x740 without horizontal overflow')
    pass('Participant Withdraw cancels share cleanly; mobile 360x740 has zero overflow')

    console.log(`SYSTEMB_ALL_PASS (${passed}/5)`)
  } finally {
    await hostBrowser?.close().catch(() => {})
    await guestBrowser?.close().catch(() => {})
    proc.kill()
  }
}

main().catch(err => { console.error(err); process.exit(1) })
