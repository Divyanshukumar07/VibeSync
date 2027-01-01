const assert = require('node:assert/strict')
const { spawn } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const net = require('node:net')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const freePort = () => new Promise((resolve, reject) => {
  const s = net.createServer()
  s.once('error', reject)
  s.listen(0, '127.0.0.1', () => {
    const port = s.address().port
    s.close(() => resolve(port))
  })
})

async function main() {
  const srvBin = path.join(root, 'bin', 'vibesync-server.exe')
  assert(fs.existsSync(srvBin), `Missing ${srvBin}; run scripts/build.ps1 -TestDesktop first`)
  const port = await freePort()
  const webDir = path.join(root, 'frontend', 'dist')
  const tmpCfg = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-sec-e2e-'))
  const proc = spawn(srvBin, ['-port', String(port), '-web', webDir], {
    env: { ...process.env, APPDATA: tmpCfg, LOCALAPPDATA: tmpCfg, XDG_CONFIG_HOME: tmpCfg },
  })
  const baseUrl = `http://localhost:${port}`
  proc.stdout.on('data', () => {})
  proc.stderr.on('data', () => {})
  let browser
  try {
    for (let i = 0; i < 60; i++) {
      try {
        const res = await fetch(`${baseUrl}/api/health`)
        if (res.ok) break
      } catch { /* wait */ }
      await wait(150)
    }
    browser = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
    })

    const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const host = await ctx.newPage()
    await host.goto(baseUrl, { waitUntil: 'domcontentloaded' })

    // 1. Offline LAN is selected by default; help (?) opens without switching selection or creating room.
    const offlineRadio = host.getByRole('radio', { name: 'Offline LAN' })
    const secureRadio = host.getByRole('radio', { name: 'Secure HTTPS' })
    assert.equal(await offlineRadio.isChecked(), true, 'Offline LAN must be default')
    assert.equal(await secureRadio.isChecked(), false)

    await host.getByRole('button', { name: 'Help for Secure HTTPS' }).click()
    await host.getByText(/stay on your local network/i).waitFor({ timeout: 3000 })
    assert.equal(await offlineRadio.isChecked(), true, 'Opening help must not change selected mode')

    // 2. Selecting Secure HTTPS while unconfigured shows warning + Settings button.
    await secureRadio.check()
    await host.getByTestId('secure-not-ready').waitFor({ timeout: 3000 })
    await host.getByRole('button', { name: 'Open Secure Guest Access Settings' }).click()
    await host.getByTestId('secure-access-panel').waitFor({ timeout: 5000 })

    // Verify simplified 6-field wizard defaults (manual PEM hidden inside Advanced > Import Existing Certificate).
    await host.getByLabel('Cloudflare Zone ID').waitFor({ timeout: 3000 })
    await host.getByLabel('Cloudflare API token').waitFor({ timeout: 3000 })
    await host.getByLabel('ACME contact email').waitFor({ timeout: 3000 })
    await host.getByRole('button', { name: 'Verify Cloudflare' }).waitFor({ timeout: 3000 })
    await host.getByRole('button', { name: 'Enable Secure HTTPS' }).waitFor({ timeout: 3000 })
    assert.equal(await host.getByTestId('secure-advanced-manual').getAttribute('open'), null, 'Manual PEM import must start collapsed')

    // Verify invalid IP literal rejected client-side and storage help toggles.
    await host.getByRole('button', { name: 'Help for Secure Guest Access storage and backups' }).click()
    await host.getByText(/shareable profiles contain only hostname/i).waitFor()
    await host.getByTestId('secure-advanced-manual').locator('summary').click()
    await host.getByLabel('Secure hostname').fill('192.168.1.5')
    await host.getByRole('button', { name: 'Save locally' }).click()
    await host.getByRole('alert').waitFor()
    assert.match(await host.getByRole('alert').innerText(), /not an IP address/i)

    // Save valid hostname (disabled HTTPS) + export shareable profile & encrypted backup!
    await host.getByLabel('Secure hostname').fill('watch.example.test')
    await host.getByRole('button', { name: 'Save locally' }).click()
    await host.getByText(/Saved locally on this installation/i).waitFor({ timeout: 5000 })
    await host.getByRole('button', { name: 'Export Shareable Profile' }).click()
    await host.waitForFunction(() => document.querySelector('textarea[aria-label="Shareable profile JSON"]')?.value.includes('watch.example.test'))
    const profileJSON = await host.getByLabel('Shareable profile JSON').inputValue()
    assert(!profileJSON.includes('PRIVATE KEY'), 'Shareable profile must not contain private keys')

    await host.getByLabel(/I understand this encrypted backup/i).check()
    await host.getByLabel('Backup passphrase').fill('my-strong-test-passphrase-2027')
    await host.getByRole('button', { name: 'Export Encrypted Backup' }).click()
    await host.waitForFunction(() => document.querySelector('textarea[aria-label="Encrypted backup JSON"]')?.value.includes('argon2id'))

    await host.getByRole('button', { name: 'Close secure settings' }).click()

    // 3. Offline LAN room creation works immediately with zero domain/HTTPS dependency.
    await offlineRadio.check()
    await host.getByLabel('Display name').fill('HostSec')
    await host.getByRole('switch').uncheck()
    await host.locator('form button.primary').click()
    await host.waitForSelector('[data-testid="room-code"]', { timeout: 10000 })
    const code = (await host.getByTestId('room-code').textContent()).trim()

    // Host Settings > Advanced > Secure Guest Access is present inside the room.
    await host.getByRole('button', { name: /Settings/ }).click()
    await host.locator('details.settings-advanced > summary').click()
    await host.getByTestId('secure-access-panel').waitFor({ timeout: 5000 })
    await host.getByRole('button', { name: 'Test Connection' }).click()
    await host.getByTestId('secure-test-report').waitFor({ timeout: 8000 })
    assert.match(await host.getByTestId('secure-test-report').innerText(), /Unavailable until trusted HTTPS/i)
    await host.getByRole('button', { name: 'Close settings' }).click()

    // 4. Browser guest joins & cannot access host Advanced Secure Guest Access settings.
    const gCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const guest = await gCtx.newPage()
    await guest.goto(baseUrl, { waitUntil: 'domcontentloaded' })
    await guest.getByRole('button', { name: 'Join room' }).first().click()
    await guest.getByLabel('Display name').fill('GuestSec')
    await guest.getByLabel('Room code').fill(code)
    await guest.locator('form button.primary').click()
    await guest.waitForSelector('[data-testid="camera-strip"]', { timeout: 10000 })
    await guest.getByRole('button', { name: /Settings/ }).click()
    assert.equal(await guest.getByTestId('secure-access-panel').count(), 0, 'Guests must never see host TLS configuration')
    // Host-only Cloudflare verify & provision endpoints must reject unauthenticated/guest requests (403).
    for (const ep of ['/api/secure/cloudflare/verify', '/api/secure/provision']) {
      const codeRes = await guest.evaluate(async (p) => {
        const r = await fetch(p, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' })
        return r.status
      }, ep)
      assert.equal(codeRes, 403, `${ep} must reject guest calls with 403, got ${codeRes}`)
    }

    console.log('SECURE_ACCESS_E2E_PASS (mode picker, help, DPAPI local save, profile/backup export, test report, guest isolation)')
  } finally {
    await browser?.close()
    proc.kill()
    await new Promise(resolve => { proc.once('exit', resolve); setTimeout(resolve, 2000) })
    try { fs.rmSync(tmpCfg, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }) } catch {}
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
