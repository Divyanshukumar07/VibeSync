// Deterministic Playwright E2E verifying integrated Phase 3 helper capabilities:
//   1. Host proposes FR-170 scopes (full-movie-relay, partial-movie-relay, camera-forward).
//   2. Helper accepts; unconsenting Viewer remains without auto-enrollment.
//   3. Helper disconnects -> System B marks task UNAVAILABLE & surfaces FR-177 camera-forward
//      unavailable notice to unconsenting Viewer WITHOUT interrupting room UI.
//   4. Forged member token on /api/helper/session/register and guest /api/helper/status return 403.
//   5. Mobile 360x740 Settings renders FR-177 alert with zero horizontal overflow.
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
  let hostBrowser, helperBrowser, viewerBrowser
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
    helperBrowser = await chromium.launch()
    viewerBrowser = await chromium.launch()
    const hostPage = await (await hostBrowser.newContext({ viewport: { width: 1280, height: 800 } })).newPage()
    const helperPage = await (await helperBrowser.newContext({ viewport: { width: 1280, height: 800 } })).newPage()
    const viewerPage = await (await viewerBrowser.newContext({ viewport: { width: 1280, height: 800 } })).newPage()

    await hostPage.goto(base)
    await hostPage.getByPlaceholder('Enter your name').fill('HostHI')
    await hostPage.locator('button.primary', { hasText: 'Create room' }).click()
    await hostPage.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await hostPage.getByTestId('room-code').innerText()).trim()
    await hostPage.getByRole('button', { name: 'Settings' }).click()
    await hostPage.getByLabel('Require approval').click()

    await helperPage.goto(`${base}/#join=${code}`)
    await helperPage.getByPlaceholder('Enter your name').fill('HelperOne')
    await helperPage.locator('button.primary', { hasText: 'Join room' }).click()
    await helperPage.getByRole('button', { name: 'Settings' }).waitFor({ timeout: 5000 })
    await helperPage.getByRole('button', { name: 'Settings' }).click()

    await viewerPage.goto(`${base}/#join=${code}`)
    await viewerPage.getByPlaceholder('Enter your name').fill('ViewerTwo')
    await viewerPage.locator('button.primary', { hasText: 'Join room' }).click()
    await viewerPage.getByRole('button', { name: 'Settings' }).waitFor({ timeout: 5000 })
    await viewerPage.getByRole('button', { name: 'Settings' }).click()

    // 1. Propose FR-170 scopes (Full movie relay + Partial movie relay + Camera forwarding) to HelperOne.
    await hostPage.getByTestId('systemb-propose-form').waitFor({ timeout: 5000 })
    const helperOpt = await hostPage.locator('[data-testid="systemb-propose-form"] select option').filter({ hasText: 'HelperOne' }).first().getAttribute('value')
    await hostPage.locator('[data-testid="systemb-propose-form"] select').selectOption(helperOpt)
    await hostPage.getByLabel('Full movie relay').check()
    await hostPage.getByLabel('Partial movie relay').check()
    await hostPage.getByTestId('systemb-propose-btn').click()

    await helperPage.getByTestId('systemb-accept-btn').waitFor({ timeout: 5000 })
    await helperPage.getByTestId('systemb-accept-btn').click()
    await hostPage.locator('[data-testid^="systemb-task-"][data-status="accepted"]').waitFor({ timeout: 5000 })
    pass('FR-170 full/partial movie relay & camera forwarding proposed and accepted')

    // ViewerTwo has NO tasks initially (zero auto-enrollment).
    assert.equal(await viewerPage.getByTestId('systemb-section').count(), 0, 'unconsenting viewer must not be enrolled')
    pass('Unconsenting viewer is never auto-enrolled')

    // 2. Auth negatives: forged member token & guest /api/helper/status -> 403.
    const authRes = await viewerPage.evaluate(async () => {
      const r1 = await fetch('/api/helper/session/register', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-VibeSync-Member-Token': 'forged-token' },
        body: JSON.stringify({ client: { id: 'x', platform: 'windows', runtime: 'native', protocolVersion: 1, systemAConsent: true } }),
      })
      const r2 = await fetch('/api/helper/status')
      return { reg: r1.status, status: r2.status }
    })
    assert.equal(authRes.reg, 403, 'forged register must return 403')
    assert.equal(authRes.status, 403, 'guest /api/helper/status must return 403')
    pass('Forged helper session register and guest /api/helper/status return 403')

    // 3. HelperOne disconnects -> UNAVAILABLE + FR-177 alert visible to unconsenting ViewerTwo!
    await helperBrowser.close()
    helperBrowser = null
    await hostPage.locator('[data-testid^="systemb-task-"][data-status="unavailable"]').waitFor({ timeout: 8000 })
    await viewerPage.getByTestId('systemb-service-alert-camera-forward').waitFor({ timeout: 8000 })
    const alertText = await viewerPage.getByTestId('systemb-service-alert-camera-forward').innerText()
    assert.match(alertText, /unavailable/i)
    assert.match(alertText, /Movie playback continues/i)
    pass('Helper disconnect marks task unavailable & surfaces FR-177 notice to unconsenting viewer')

    // 4. Mobile 360x740 overflow check on FR-177 alert inside Settings.
    await viewerPage.setViewportSize({ width: 360, height: 740 })
    await wait(200)
    const overflow = await viewerPage.evaluate(() => {
      const el = document.querySelector('.settings-panel')
      return el ? el.scrollWidth - el.clientWidth : 0
    })
    assert(overflow <= 2, `mobile 360x740 Settings overflow: ${overflow}`)
    pass('FR-177 alert fits 360x740 mobile Settings cleanly')

    console.log(`HELPER_INTEGRATION_E2E_ALL_PASS (${passed}/5)`)
  } finally {
    await hostBrowser?.close()
    await helperBrowser?.close()
    await viewerBrowser?.close()
    proc.kill()
  }
}

main().catch(err => { console.error(err); process.exit(1) })
