// E2E verification for honest host helper telemetry summary and /api/helper/token
// authorization (FR-181, FR-183).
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
    await hostPage.getByPlaceholder('Enter your name').fill('HostTel')
    await hostPage.locator('button.primary', { hasText: 'Create room' }).click()
    await hostPage.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await hostPage.getByTestId('room-code').innerText()).trim()
    await hostPage.getByRole('button', { name: 'Settings' }).click()

    await hostPage.waitForFunction(() => {
      const el = document.querySelector('[data-testid="helper-telemetry-summary"]')
      return el && /No active worker telemetry/i.test(el.textContent || '')
    }, { timeout: 5000 })
    const text = await hostPage.getByTestId('helper-telemetry-summary').innerText()
    assert.match(text, /Tracked helpers: 0/)
    assert.match(text, /Active relay workers: 0/)
    pass('Host Settings displays truthful zero-worker telemetry (no fabricated CPU/RAM/upload)')

    await guestPage.goto(`${base}/#join=${code}`)
    await guestPage.getByPlaceholder('Enter your name').fill('GuestTel')
    await guestPage.locator('button.primary', { hasText: 'Join room' }).click()
    await hostPage.getByRole('button', { name: 'Accept' }).waitFor({ timeout: 5000 })
    await hostPage.getByRole('button', { name: 'Accept' }).click()
    await guestPage.getByRole('button', { name: 'Settings' }).waitFor({ timeout: 5000 })

    const denials = await guestPage.evaluate(async () => {
      const t = await fetch('/api/helper/token', {
        method: 'POST', headers: { 'Content-Type': 'application/json', Origin: window.location.origin },
        body: JSON.stringify({ helperId: 'x', asset: 'seg-00001.m4s' }),
      })
      const s = await fetch('/api/helper/segment/m1/g1/seg-00001.m4s')
      const sf = await fetch('/api/helper/segment/m1/g1/seg-00001.m4s', { headers: { 'X-VibeSync-Helper-Token': 'forged.token' } })
      return { token: t.status, segNoTok: s.status, segBadTok: sf.status }
    })
    assert.equal(denials.token, 403)
    assert.equal(denials.segNoTok, 403)
    assert.equal(denials.segBadTok, 403)
    pass('Guest receives 403 on /api/helper/token and unauthenticated/forged /api/helper/segment/')

    await hostPage.setViewportSize({ width: 360, height: 740 })
    await wait(120)
    const overflow = await hostPage.evaluate(() => {
      const panel = document.querySelector('.settings-panel')
      return panel ? panel.scrollWidth > panel.clientWidth + 1 : false
    })
    assert.equal(overflow, false)
    pass('Helper telemetry summary fits 360x740 mobile Settings cleanly')

    console.log(`HELPER_TELEMETRY_ALL_PASS (${passed}/3)`)
  } finally {
    await hostBrowser?.close().catch(() => {})
    await guestBrowser?.close().catch(() => {})
    proc.kill()
  }
}

main().catch(err => { console.error(err); process.exit(1) })
