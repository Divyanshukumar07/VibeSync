// Phase 2 E2E: host-only Media Permissions modes, subtitle policy transitions,
// server-side 403 subtitle enforcement, late join/reconnect, and zero FFmpeg restart.
const assert = require('node:assert/strict')
const { spawn } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')
const { selectFile } = require('./mkv-test.cjs')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const outDir = path.resolve(__dirname, '..', 'reports', 'shots', 'media-perms')
fs.mkdirSync(outDir, { recursive: true })
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (p, name) => p.getByRole('button', { name, exact: true }).last()

async function openMovie(host, file) {
  const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  await btn(host, 'Open Movie').click()
  await wait(300)
  selectFile(appPid, file)
  const res = await req
  assert.equal(res.status(), 204, `openMovie failed: ${res.status()}`)
}

let appPid = 0

async function main() {
  const debugPort = 19700 + (process.pid % 200)
  const appData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-mp-e2e-'))
  const app = spawn(path.join(root, 'bin', 'VibeSync-test.exe'), ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, LOCALAPPDATA: appData, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg') },
  })
  appPid = app.pid
  let native, chrome
  try {
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + debugPort) }
      catch { await wait(200) }
    }
    assert(native, 'failed to attach to VibeSync-test.exe')
    const host = native.contexts()[0].pages()[0]
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('PolicyHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const base = 'http://localhost:' + new URL(host.url()).port

    await openMovie(host, path.join(tools, 'eac3-long-sub.mkv'))
    await host.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 25000 })

    // Track compat generation on host WS to verify zero FFmpeg restarts on policy change.
    let latestCompatGen = 0, latestMovieId = '', latestViewerId = ''
    host.on('websocket', ws => ws.on('framereceived', e => {
      try {
        const s = JSON.parse(e.payload)
        if (s.movie?.compat?.generation) latestCompatGen = s.movie.compat.generation
        if (s.movie?.id) latestMovieId = s.movie.id
      } catch {}
    }))

    // Verify Host Settings shows 4 mutually exclusive options defaulting to Subtitles Only.
    await host.getByRole('button', { name: /Settings/i }).last().click()
    const group = host.getByRole('radiogroup', { name: 'Media Permissions' })
    await group.waitFor({ state: 'visible', timeout: 4000 })
    const hostRadios = await group.locator('input[type="radio"]').evaluateAll(els => els.map(e => ({ value: e.value, checked: e.checked, disabled: e.disabled })))
    assert.deepEqual(hostRadios, [
      { value: 'disable-both', checked: false, disabled: false },
      { value: 'audio-only', checked: false, disabled: false },
      { value: 'subtitles-only', checked: true, disabled: false },
      { value: 'enable-both', checked: false, disabled: false },
    ], `unexpected host radios: ${JSON.stringify(hostRadios)}`)
    // Confirm single-track movie does not show the multi-audio language selector.
    assert.equal(await host.getByTestId('audio-language-select').count(), 0, 'unexpected audio selector for single-track movie')
    await group.scrollIntoViewIfNeeded()
    await wait(150)
    await host.screenshot({ path: path.join(outDir, 'media_perms_desktop_host.png') })

    // Join desktop Chrome guest + mobile Chrome guest.
    chrome = await chromium.launch({ executablePath: process.env.VIBESYNC_BROWSER || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe', headless: true })
    const gCtx = await chrome.newContext({ viewport: { width: 1280, height: 720 } })
    const guest = await gCtx.newPage()
    guest.on('response', r => {
      const u = r.url()
      if (u.includes('/api/media-session') && r.status() === 200) {
        r.json().then(j => { if (j?.viewer) latestViewerId = j.viewer }).catch(() => {})
      }
      if (u.includes('/compat/g') && !latestCompatGen) {
        const m = /\/compat\/g(\d+)\//.exec(u)
        if (m) latestCompatGen = Number(m[1])
      }
      const mm = /\/api\/movie\/([A-Za-z0-9_-]{16})/.exec(u)
      if (mm) latestMovieId = mm[1]
    })
    await guest.goto(base + '/#join=' + code)
    await guest.getByPlaceholder('Enter your name').fill('SubGuest')
    await btn(guest, 'Join room').click()
    await guest.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 25000 })

    // Seek host to 302s where FiveMin cue appears, enable embedded subtitles on guest.
    await host.getByRole('button', { name: 'Close settings' }).click()
    await host.getByLabel('Seek movie').evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '302')
      el.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await wait(2500)
    await guest.getByLabel('Movie subtitles').selectOption('emb:0')
    await guest.locator('.subtitle-cue').filter({ hasText: 'FiveMin' }).waitFor({ timeout: 10000 })
    const genBefore = latestCompatGen
    assert(genBefore > 0 && latestMovieId && latestViewerId, `missing media context gen=${genBefore} id=${latestMovieId} v=${latestViewerId}`)

    // Guest checks mobile Settings UI: disabled radios showing Subtitles Only.
    const mCtx = await chrome.newContext({ viewport: { width: 412, height: 915 }, isMobile: true, hasTouch: true })
    const mobile = await mCtx.newPage()
    await mobile.goto(base + '/#join=' + code)
    await mobile.getByPlaceholder('Enter your name').fill('MobGuest')
    await btn(mobile, 'Join room').click()
    await mobile.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 25000 })
    await mobile.getByRole('button', { name: /Settings/i }).last().click()
    const mGroup = mobile.getByRole('radiogroup', { name: 'Media Permissions' })
    await mGroup.waitFor({ state: 'visible', timeout: 4000 })
    const mobRadios = await mGroup.locator('input[type="radio"]').evaluateAll(els => els.map(e => ({ value: e.value, checked: e.checked, disabled: e.disabled })))
    assert.deepEqual(mobRadios.every(r => r.disabled), true, 'guest radios must be disabled')
    assert.equal(mobRadios.find(r => r.checked)?.value, 'subtitles-only')
    await mGroup.scrollIntoViewIfNeeded()
    await wait(150)
    await mobile.screenshot({ path: path.join(outDir, 'media_perms_mobile_guest.png') })

    // Verify guest forged HTTP media-mode fails with 403.
    const guestPostStatus = await guest.evaluate(async () => {
      const r = await fetch('/api/admin', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'media-mode', mode: 'disable-both' }),
      })
      return r.status
    })
    assert.equal(guestPostStatus, 403, `guest media-mode HTTP expected 403, got ${guestPostStatus}`)

    // Host switches to Disable Both -> subtitles suspended, disabled, server returns 403, zero FFmpeg restart.
    await host.getByRole('button', { name: /Settings/i }).last().click()
    await host.getByRole('radio', { name: /Disable Both/i }).click()
    await host.waitForFunction(() => document.querySelector('input[name="media-permissions"][value="disable-both"]')?.checked === true, null, { timeout: 5000 })
    await wait(500)
    assert.equal(await guest.getByLabel('Movie subtitles').isDisabled(), true, 'guest subtitle select should be disabled')
    assert.equal(await guest.locator('.subtitle-cue').count(), 0, 'active subtitle cue must hide under disable-both')
    const sub403Disable = await guest.evaluate(async ({ id, v }) => (await fetch(`/api/movie/${id}/subtitle/0.vtt?viewer=${v}`)).status, { id: latestMovieId, v: latestViewerId })
    assert.equal(sub403Disable, 403, `expected 403 subtitle under disable-both, got ${sub403Disable}`)
    assert.equal(latestCompatGen, genBefore, 'media-mode change must NOT restart FFmpeg generation')

    // Host switches to Different Audio Only -> subtitles still 403; late joiner receives audio-only immediately.
    await host.getByRole('radio', { name: /Different Audio Only/i }).click()
    await host.waitForFunction(() => document.querySelector('input[name="media-permissions"][value="audio-only"]')?.checked === true, null, { timeout: 5000 })
    await wait(500)
    const sub403Audio = await guest.evaluate(async ({ id, v }) => (await fetch(`/api/movie/${id}/subtitle/0.vtt?viewer=${v}`)).status, { id: latestMovieId, v: latestViewerId })
    assert.equal(sub403Audio, 403, `expected 403 subtitle under audio-only, got ${sub403Audio}`)
    assert.equal(await mobile.getByRole('radio', { name: /Different Audio Only/i }).isChecked(), true, 'mobile guest did not receive audio-only')

    // Host switches to Enable Both -> guest subtitle preference (emb:0 / FiveMin) restores automatically!
    await host.getByRole('radio', { name: /Enable Both/i }).click()
    await host.waitForFunction(() => document.querySelector('input[name="media-permissions"][value="enable-both"]')?.checked === true, null, { timeout: 5000 })
    await wait(500)
    assert.equal(await guest.getByLabel('Movie subtitles').isDisabled(), false, 'guest subtitle select should re-enable')
    assert.equal(await guest.getByLabel('Movie subtitles').inputValue(), 'emb:0', 'saved subtitle preference must restore')
    await guest.locator('.subtitle-cue').filter({ hasText: 'FiveMin' }).waitFor({ timeout: 5000 })
    const sub200 = await guest.evaluate(async ({ id, v }) => (await fetch(`/api/movie/${id}/subtitle/0.vtt?viewer=${v}`)).status, { id: latestMovieId, v: latestViewerId })
    assert.equal(sub200, 200, `expected 200 subtitle under enable-both, got ${sub200}`)
    assert.equal(latestCompatGen, genBefore, 'enabling subtitles must NOT restart FFmpeg generation')

    // Clean reload keeps Enable Both.
    await mobile.reload()
    await mobile.getByRole('button', { name: /Settings/i }).last().waitFor({ timeout: 15000 })
    await mobile.getByRole('button', { name: /Settings/i }).last().click()
    assert.equal(await mobile.getByRole('radio', { name: /Enable Both/i }).isChecked(), true, 'reconnect lost enable-both')

    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(800)
    console.log('MEDIA_PERMISSIONS_E2E_PASS', JSON.stringify({ genBefore, genAfter: latestCompatGen, sub403Disable, sub403Audio, sub200 }))
  } finally {
    if (chrome) await chrome.close().catch(() => {})
    app.kill()
    await wait(500)
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
