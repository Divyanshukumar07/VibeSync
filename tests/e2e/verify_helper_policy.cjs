// E2E verification for host-only System A policy toggle, idle disclosure,
// guest read-only enforcement, and Stage 6 /api/helper/catalog authorization
// (FR-165, FR-169, FR-186).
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
      try {
        const r = await fetch(`${base}/api/health`)
        if (r.ok) { ready = true; break }
      } catch { /* retry */ }
      await wait(150)
    }
    assert(ready, 'vibesync-server did not start')

    hostBrowser = await chromium.launch()
    const hostCtx = await hostBrowser.newContext({ viewport: { width: 1280, height: 800 } })
    const hostPage = await hostCtx.newPage()
    await hostPage.goto(base)
    await hostPage.getByPlaceholder('Enter your name').fill('HostUser')
    await hostPage.locator('button.primary', { hasText: 'Create room' }).click()
    await hostPage.getByRole('button', { name: 'Settings' }).waitFor({ timeout: 5000 })
    const code = (await hostPage.getByTestId('room-code').innerText()).trim()
    assert.match(code, /^[A-Z2-9]{8}$/)

    // 1. Default OFF on host + path-free host catalog endpoint returns 200.
    await hostPage.getByRole('button', { name: 'Settings' }).click()
    const toggle = hostPage.getByTestId('system-a-toggle')
    await toggle.waitFor({ timeout: 5000 })
    assert.equal(await toggle.isChecked(), false, 'System A toggle must default OFF')
    const statusText = await hostPage.getByTestId('system-a-status').innerText()
    assert.match(statusText, /OFF by default/i)
    const hostCat = await hostPage.evaluate(async () => {
      const r = await fetch('/api/helper/catalog')
      const st = await fetch('/api/helper/status')
      const cap = await fetch('/api/helper/capacity-check', {
        method: 'POST', headers: { 'Content-Type': 'application/json', Origin: window.location.origin },
        body: JSON.stringify({ demandMbps: 60, systemBAcceptedMbps: 20, systemARemainingMbps: 50 }),
      })
      return { status: r.status, body: await r.json(), stStatus: st.status, stBody: await st.json(), capStatus: cap.status, capBody: await cap.json() }
    })
    assert.equal(hostCat.status, 200)
    assert.equal(hostCat.body.systemAEnabled, false)
    assert.equal(hostCat.body.activeMovie, false)
    assert.equal(hostCat.stStatus, 200)
    assert.equal(hostCat.stBody.authority.ownerAuthority, 'go-room-owner')
    assert.equal(hostCat.stBody.workersActive, false)
    assert.equal(hostCat.capStatus, 200)
    assert.equal(hostCat.capBody.suggestSystemA, true)
    assert.equal(hostCat.capBody.systemAAutoEnabled, false)
    assert.equal(await toggle.isChecked(), false, 'capacity warning must never auto-enable System A')
    assert.match(await hostPage.getByTestId('helper-authority-note').innerText(), /Go room owner/i)
    pass('System A defaults OFF, /api/helper/{catalog,status,capacity-check} return 200 with zero auto-enable')

    // 2. Guest joins via same host origin: sees read-only OFF note, no switch, 403 on admin/catalog.
    guestBrowser = await chromium.launch()
    const guestCtx = await guestBrowser.newContext({ viewport: { width: 1280, height: 800 } })
    const guestPage = await guestCtx.newPage()
    await guestPage.goto(`${base}/#join=${code}`)
    await guestPage.getByPlaceholder('Enter your name').fill('GuestUser')
    await guestPage.locator('button.primary', { hasText: 'Join room' }).click()
    await hostPage.getByRole('button', { name: 'Accept' }).waitFor({ timeout: 5000 }).then(() => hostPage.getByRole('button', { name: 'Accept' }).click()).catch(() => {})
    await guestPage.getByRole('button', { name: 'Settings' }).waitFor({ timeout: 5000 })
    await guestPage.getByRole('button', { name: 'Settings' }).click()
    assert.equal(await guestPage.getByTestId('system-a-toggle').count(), 0, 'guest must not see System A switch')
    const guestStatus = await guestPage.getByTestId('system-a-guest-status').innerText()
    assert.match(guestStatus, /OFF/i)
    const guestDeny = await guestPage.evaluate(async () => {
      const a = await fetch('/api/admin', {
        method: 'POST', headers: { 'Content-Type': 'application/json', Origin: window.location.origin },
        body: JSON.stringify({ action: 'system-a', enabled: true }),
      })
      const c = await fetch('/api/helper/catalog')
      const s = await fetch('/api/helper/status')
      const cap = await fetch('/api/helper/capacity-check', {
        method: 'POST', headers: { 'Content-Type': 'application/json', Origin: window.location.origin },
        body: JSON.stringify({ demandMbps: 60, systemBAcceptedMbps: 20, systemARemainingMbps: 50 }),
      })
      return { admin: a.status, catalog: c.status, status: s.status, cap: cap.status }
    })
    assert.equal(guestDeny.admin, 403)
    assert.equal(guestDeny.catalog, 403)
    assert.equal(guestDeny.status, 403)
    assert.equal(guestDeny.cap, 403)
    pass('Guest sees read-only OFF status and receives 403 on /api/admin and /api/helper/{catalog,status,capacity-check}')

    // 3. Host toggles System A ON -> guest read-only status updates live -> catalog reflects ON.
    await toggle.click()
    await wait(250)
    assert.equal(await toggle.isChecked(), true)
    assert.match(await hostPage.getByTestId('system-a-status').innerText(), /not active in this build/i)
    await guestPage.waitForFunction(() => {
      const el = document.querySelector('[data-testid="system-a-guest-status"]')
      return el && /Host policy ON/i.test(el.textContent || '')
    }, { timeout: 4000 })
    const catOn = await hostPage.evaluate(async () => (await fetch('/api/helper/catalog')).json())
    assert.equal(catOn.systemAEnabled, true)
    pass('Host toggle ON syncs live to guest read-only status and /api/helper/catalog')

    // 4. Host toggles OFF cleanly without breaking room/chat/settings.
    await toggle.click()
    await wait(200)
    assert.equal(await toggle.isChecked(), false)
    await guestPage.waitForFunction(() => {
      const el = document.querySelector('[data-testid="system-a-guest-status"]')
      return el && /OFF/i.test(el.textContent || '')
    }, { timeout: 4000 })
    pass('Host toggle OFF restores idle policy across host and guest')

    // 5. Mobile 360x740 layout has zero horizontal overflow in Settings.
    await hostPage.setViewportSize({ width: 360, height: 740 })
    await wait(120)
    const overflow = await hostPage.evaluate(() => {
      const panel = document.querySelector('.settings-panel')
      return panel ? panel.scrollWidth > panel.clientWidth + 1 : document.documentElement.scrollWidth > document.documentElement.clientWidth + 1
    })
    assert.equal(overflow, false, 'Settings panel must fit 360x740 without horizontal overflow')
    pass('System A Settings section fits 360x740 mobile viewport cleanly')

    console.log(`ALL PASSED: ${passed}/5`)
  } finally {
    await hostBrowser?.close().catch(() => {})
    await guestBrowser?.close().catch(() => {})
    proc.kill()
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
