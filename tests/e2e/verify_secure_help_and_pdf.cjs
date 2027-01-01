// Thorough E2E regression test for Secure HTTPS help popovers (no flicker, shared hover region,
// 2s reading hold, 20 transition cycles, zero layout shift, pin/unpin, Escape, outside click,
// keyboard Tab/Enter, touch tap) and the bundled Domain & HTTPS Setup Guide PDF in BOTH
// ordinary browser (new tab) and Wails desktop (safe open-browser handoff + embedded PDF).
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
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

async function hoverAndRead(page, triggerLabel, regionLabel, holdMs = 2100) {
  const trigger = page.getByRole('button', { name: triggerLabel })
  const pop = page.getByRole('region', { name: regionLabel })
  const beforeBox = await trigger.boundingBox()
  assert(beforeBox, `Missing trigger ${triggerLabel}`)

  // Move onto ? trigger.
  await page.mouse.move(beforeBox.x + beforeBox.width / 2, beforeBox.y + beforeBox.height / 2)
  await pop.waitFor({ state: 'visible', timeout: 2000 })

  // Trigger must NOT shift vertically/horizontally when popover appears (prevents flicker loop).
  const openBox = await trigger.boundingBox()
  assert(Math.abs(openBox.y - beforeBox.y) < 1 && Math.abs(openBox.x - beforeBox.x) < 1,
    `${triggerLabel}: trigger shifted on open (${JSON.stringify(beforeBox)} -> ${JSON.stringify(openBox)})`)

  // Verify aria-expanded + aria-controls link to the actual popover ID.
  const aria = await trigger.evaluate(el => ({
    expanded: el.getAttribute('aria-expanded'),
    controls: el.getAttribute('aria-controls'),
    exists: Boolean(el.getAttribute('aria-controls') && document.getElementById(el.getAttribute('aria-controls'))),
  }))
  assert.equal(aria.expanded, 'true')
  assert.equal(aria.exists, true, `${triggerLabel}: aria-controls must match live popover id`)

  // Move pointer INTO the popover across the gap, then sample visibility for >2s while moving over text.
  const popBox = await pop.boundingBox()
  assert(popBox, `Missing popover box for ${regionLabel}`)
  assert(popBox.x >= 0 && popBox.y >= 0 && popBox.x + popBox.width <= 1280 + 1, `Popover clipped off-screen: ${JSON.stringify(popBox)}`)

  const pts = [
    [popBox.x + popBox.width * 0.5, popBox.y + 8],
    [popBox.x + popBox.width * 0.25, popBox.y + popBox.height * 0.35],
    [popBox.x + popBox.width * 0.75, popBox.y + popBox.height * 0.65],
    [popBox.x + popBox.width * 0.4, popBox.y + popBox.height * 0.85],
  ]
  const start = Date.now()
  let idx = 0
  let flickers = 0
  while (Date.now() - start < holdMs) {
    const [x, y] = pts[idx % pts.length]
    idx++
    await page.mouse.move(x, y, { steps: 3 })
    await wait(120)
    if (!(await pop.isVisible())) flickers++
  }
  assert.equal(flickers, 0, `${regionLabel}: disappeared/flickered ${flickers} times while hovering inside`)

  // Move well outside both trigger and popover -> must dismiss smoothly.
  await page.mouse.move(20, 20)
  await pop.waitFor({ state: 'hidden', timeout: 2000 })
  return { popBox }
}

async function main() {
  const srvBin = path.join(root, 'bin', 'vibesync-server.exe')
  const appBin = path.join(root, 'bin', 'VibeSync-test.exe')
  assert(fs.existsSync(srvBin), `Missing ${srvBin}`)
  assert(fs.existsSync(appBin), `Missing ${appBin}`)
  const port = await freePort()
  const webDir = path.join(root, 'frontend', 'dist')
  const tmpCfg = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-help-pdf-'))
  const proc = spawn(srvBin, ['-port', String(port), '-web', webDir], {
    env: { ...process.env, APPDATA: tmpCfg, LOCALAPPDATA: tmpCfg, XDG_CONFIG_HOME: tmpCfg },
  })
  const baseUrl = `http://localhost:${port}`
  proc.stdout.on('data', () => {})
  proc.stderr.on('data', () => {})
  let browser
  let desktopApp
  let desktopNative
  try {
    for (let i = 0; i < 60; i++) {
      try { if ((await fetch(`${baseUrl}/api/health`)).ok) break } catch {}
      await wait(150)
    }

    // 1. Verify bundled PDF HTTP status, MIME type, magic bytes, and size (zero external requests).
    const pdfRes = await fetch(`${baseUrl}/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf`)
    assert.equal(pdfRes.status, 200, `PDF status expected 200, got ${pdfRes.status}`)
    assert.equal(pdfRes.headers.get('content-type'), 'application/pdf', `PDF MIME mismatch: ${pdfRes.headers.get('content-type')}`)
    const pdfBuf = Buffer.from(await pdfRes.arrayBuffer())
    assert(pdfBuf.subarray(0, 5).toString('ascii') === '%PDF-', 'PDF magic header missing')
    assert(pdfBuf.length > 50000, `Unexpected PDF size: ${pdfBuf.length}`)
    console.log(`PASS PDF_HTTP: status=200 type=application/pdf bytes=${pdfBuf.length}`)

    browser = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
    })
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const page = await ctx.newPage()
    const externalReqs = []
    page.on('request', r => {
      if (r.url().startsWith('http') && !r.url().startsWith(baseUrl)) externalReqs.push(r.url())
    })
    await page.goto(baseUrl, { waitUntil: 'domcontentloaded' })
    const offlineRadio = page.getByRole('radio', { name: 'Offline LAN' })

    // 2. Hover + 2.1s reading hold + zero flicker + dismissal for BOTH ? popovers.
    await hoverAndRead(page, 'Help for Offline LAN', 'Offline LAN help', 2100)
    console.log('PASS HOVER_HOLD_OFFLINE_LAN: 2.1s inside popover, 0 flickers, zero layout shift, dismissed cleanly')
    await hoverAndRead(page, 'Help for Secure HTTPS', 'Secure HTTPS help', 2100)
    console.log('PASS HOVER_HOLD_SECURE_HTTPS: 2.1s inside popover, 0 flickers, zero layout shift, dismissed cleanly')

    // 3. Repeat trigger <-> popover transitions 20 times for Secure HTTPS ?.
    const secBtn = page.getByRole('button', { name: 'Help for Secure HTTPS' })
    const secPop = page.getByRole('region', { name: 'Secure HTTPS help' })
    const sb = await secBtn.boundingBox()
    let transitionFlickers = 0
    for (let i = 0; i < 20; i++) {
      await page.mouse.move(sb.x + sb.width / 2, sb.y + sb.height / 2)
      await secPop.waitFor({ state: 'visible', timeout: 1500 })
      const pb = await secPop.boundingBox()
      await page.mouse.move(pb.x + pb.width / 2, pb.y + pb.height / 2, { steps: 2 })
      await wait(60)
      if (!(await secPop.isVisible())) transitionFlickers++
      await page.mouse.move(sb.x + sb.width / 2, sb.y + sb.height / 2, { steps: 2 })
      await wait(40)
      if (!(await secPop.isVisible())) transitionFlickers++
    }
    assert.equal(transitionFlickers, 0, `Saw ${transitionFlickers} flickers across 20 cycles`)
    await page.mouse.move(20, 20)
    await secPop.waitFor({ state: 'hidden', timeout: 2000 })
    console.log('PASS HOVER_20_CYCLES: 20/20 clean transitions, 0 flickers')

    // 4. Pin / unpin click + Escape + outside click + radio selection untouched.
    await secBtn.click()
    await secPop.waitFor({ state: 'visible' })
    await page.mouse.move(20, 20)
    await wait(300)
    assert.equal(await secPop.isVisible(), true, 'Pinned popover must stay open when pointer leaves')
    assert.equal(await offlineRadio.isChecked(), true, 'Clicking ? must not change room mode')
    await page.keyboard.press('Escape')
    await secPop.waitFor({ state: 'hidden', timeout: 1000 })
    // Pin again & close via outside click.
    await secBtn.click()
    await secPop.waitFor({ state: 'visible' })
    await page.mouse.click(20, 20)
    await secPop.waitFor({ state: 'hidden', timeout: 1000 })
    // Pin & unpin via second click.
    await secBtn.click()
    await secPop.waitFor({ state: 'visible' })
    await secBtn.click()
    await secPop.waitFor({ state: 'hidden', timeout: 1000 })
    console.log('PASS PIN_ESCAPE_OUTSIDE_CLICK')

    // 5. Keyboard focus navigation (Tab -> open, Escape -> close).
    await offlineRadio.focus()
    await page.keyboard.press('Tab')
    await page.getByRole('region', { name: 'Offline LAN help' }).waitFor({ state: 'visible', timeout: 1500 })
    await page.keyboard.press('Escape')
    await page.getByRole('region', { name: 'Offline LAN help' }).waitFor({ state: 'hidden', timeout: 1500 })
    console.log('PASS KEYBOARD_NAV')

    // 6. Touch tap open/close on touch-enabled context.
    const tCtx = await browser.newContext({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true })
    const tPage = await tCtx.newPage()
    await tPage.goto(baseUrl, { waitUntil: 'domcontentloaded' })
    const tHelp = tPage.getByRole('button', { name: 'Help for Secure HTTPS' })
    const tPop = tPage.getByRole('region', { name: 'Secure HTTPS help' })
    await tHelp.tap()
    await tPop.waitFor({ state: 'visible', timeout: 1500 })
    assert.equal(await tPage.getByRole('radio', { name: 'Offline LAN' }).isChecked(), true)
    await tHelp.tap()
    await tPop.waitFor({ state: 'hidden', timeout: 1500 })
    await tCtx.close()
    console.log('PASS TOUCH_TAP')

    // 7. Browser PDF button (Create Room + Settings > Advanced > Secure Guest Access) opens PDF in new tab!
    const guideLink = page.getByRole('link', { name: 'Domain & HTTPS Setup Guide (PDF)' }).first()
    await guideLink.waitFor({ state: 'visible' })
    const [popup] = await Promise.all([
      ctx.waitForEvent('page'),
      guideLink.click(),
    ])
    await popup.waitForLoadState('domcontentloaded')
    assert.equal(popup.url(), `${baseUrl}/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf`)
    assert.equal(await offlineRadio.isChecked(), true, 'Opening PDF guide must not change room mode')
    await popup.close()

    await page.getByRole('radio', { name: 'Secure HTTPS' }).check()
    await page.getByRole('button', { name: 'Open Secure Guest Access Settings' }).click()
    const panel = page.getByTestId('secure-access-panel')
    await panel.waitFor({ timeout: 5000 })
    await panel.getByRole('link', { name: 'Domain & HTTPS Setup Guide (PDF)' }).waitFor({ state: 'visible' })
    await panel.getByTestId('secure-advanced-manual').locator('summary').click()
    const panelText = await panel.innerText()
    assert.match(panelText, /Cloudflare DNS alone does not create a certificate|Zone > DNS > Edit/i)
    assert.match(panelText, /DNS only \(gray cloud\)/i)
    assert.match(panelText, /Informational only/i)
    assert.match(panelText, /fullchain\.cer/i)
    assert.match(panelText, /cert\.key/i)
    assert.equal(externalReqs.length, 0, `Unexpected external requests: ${externalReqs.join(', ')}`)
    console.log('PASS BROWSER_PDF_AND_SETTINGS_GUIDANCE (0 external requests)')

    // 8. Wails desktop app check: verify embedded PDF served with application/pdf AND desktop button sends clean open-browser POST.
    const tmpDesktop = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-help-desk-'))
    const debugPort = 19287
    desktopApp = spawn(appBin, ['-port', '0', '-debug-port', String(debugPort)], {
      env: { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(root, '.tools', 'ffmpeg'), LOCALAPPDATA: tmpDesktop, APPDATA: tmpDesktop },
    })
    for (let i = 0; i < 100 && !desktopNative; i++) {
      try { desktopNative = await chromium.connectOverCDP(`http://127.0.0.1:${debugPort}`) } catch { await wait(250) }
    }
    assert(desktopNative, 'WebView2 did not expose CDP')
    const host = desktopNative.contexts()[0].pages()[0] || await desktopNative.contexts()[0].waitForEvent('page')
    let desktopOrigin = ''
    for (let i = 0; i < 60; i++) {
      const u = host.url()
      if (u.startsWith('http://127.0.0.1:') || u.startsWith('http://localhost:')) {
        desktopOrigin = new URL(u).origin
        break
      }
      await wait(150)
    }
    assert(desktopOrigin, `WebView2 did not navigate to local server (last url=${host.url()})`)
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    const embPdf = await fetch(`${desktopOrigin}/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf`)
    assert.equal(embPdf.status, 200, `Embedded desktop PDF expected 200, got ${embPdf.status}`)
    assert.equal(embPdf.headers.get('content-type'), 'application/pdf')
    const embBuf = Buffer.from(await embPdf.arrayBuffer())
    assert(embBuf.subarray(0, 5).toString('ascii') === '%PDF-')

    // Intercept POST /api/desktop/open-browser to assert exact URL sent without launching an OS browser tab.
    let capturedUrl = ''
    await host.route('**/api/desktop/open-browser', async route => {
      capturedUrl = JSON.parse(route.request().postData() || '{}').url || ''
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ opened: capturedUrl }) })
    })
    await host.getByRole('button', { name: 'Domain & HTTPS Setup Guide (PDF)' }).click()
    await wait(250)
    assert.equal(capturedUrl, `${desktopOrigin}/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf`, `Unexpected desktop open-browser URL: ${capturedUrl}`)
    console.log(`PASS WAILS_DESKTOP_EMBEDDED_PDF_AND_HANDOFF: ${capturedUrl} (${embBuf.length} bytes)`)

    console.log('SECURE_HELP_AND_PDF_E2E_ALL_PASS')
  } finally {
    await desktopNative?.close().catch(() => {})
    if (desktopApp?.pid) {
      try { execFileSync('taskkill.exe', ['/PID', String(desktopApp.pid)], { windowsHide: true }) } catch {}
    }
    await browser?.close().catch(() => {})
    proc.kill()
    await new Promise(resolve => { proc.once('exit', resolve); setTimeout(resolve, 2000) })
    try { fs.rmSync(tmpCfg, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }) } catch {}
    if (typeof tmpDesktop === 'string') try { fs.rmSync(tmpDesktop, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }) } catch {}
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
