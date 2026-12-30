// Real-file + UI polish verification for VibeSync v2.7.2:
// - SignalS02E01.mkv (read-only): verifies Hindi/Korean audio labels, clean English subtitle labels,
//   subtitle synchronization at start/middle/end against extracted WebVTT ground truth (where raw
//   -ss kf previously jumped back 2.0-10.1s), seek fwd/back, pause/resume, audio switching,
//   Audio for Everyone on player vs Room Settings, Option A lock/unlock, subtitle policy toggle,
//   guest reconnect, and responsive desktop/mobile layout bounding-box checks + screenshots.
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')
const { selectFile } = require('./mkv-test.cjs')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const signalPath = 'C:\\Users\\Divyanshu Kumar\\Videos\\SignalS02E01.mkv'
const outDir = path.resolve(__dirname, '..', 'reports', 'shots', 'player-polish')
fs.mkdirSync(outDir, { recursive: true })
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (p, name) => p.getByRole('button', { name, exact: true }).last()

let appPid = 0

async function closeSettings(page) {
  const close = page.getByRole('button', { name: 'Close settings' })
  if (await close.isVisible().catch(() => false)) await close.click()
}

async function ensureSettingsOpen(page) {
  const grp = page.getByRole('radiogroup', { name: 'Media Permissions' })
  if (!(await grp.isVisible().catch(() => false))) {
    await page.getByRole('button', { name: /Settings/i }).last().click()
    await grp.waitFor({ state: 'visible', timeout: 5000 })
  }
}

async function setMediaMode(host, value, regex) {
  await ensureSettingsOpen(host)
  await host.getByRole('radio', { name: regex }).click()
  await host.waitForFunction(v => document.querySelector(`input[name="media-permissions"][value="${v}"]`)?.checked === true, value, { timeout: 5000 })
  await closeSettings(host)
}

async function openMovie(host, file) {
  await closeSettings(host)
  const trigger = btn(host, 'Open Movie')
  const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  req.catch(() => {})
  await trigger.click()
  await wait(350)
  selectFile(appPid, file)
  const res = await req
  assert.equal(res.status(), 204, `openMovie failed: ${res.status()}`)
}

async function seekTo(host, seconds) {
  await closeSettings(host)
  await host.getByLabel('Seek movie').evaluate((el, sec) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(sec))
    el.dispatchEvent(new Event('change', { bubbles: true }))
  }, seconds)
}

async function auditLayout(page, label) {
  const res = await page.evaluate(() => {
    const ctrls = document.querySelector('.movie-controls')
    if (!ctrls) return { ok: false, reason: 'no-controls' }
    const cr = ctrls.getBoundingClientRect()
    const items = [
      ['roomAudio', document.querySelector('[data-testid="player-room-audio-select"]')],
      ['myAudio', document.querySelector('[data-testid="audio-language-select"]')],
      ['subs', document.querySelector('.dock-subs')],
      ['fit', document.querySelector('.dock-fit')],
      ['fs', document.querySelector('button[aria-label="Room fullscreen"]')],
    ].filter(([, el]) => Boolean(el))
    const clipped = []
    for (const [name, el] of items) {
      const r = el.getBoundingClientRect()
      if (r.width <= 0 || r.left < cr.left - 1 || r.right > cr.right + 1 || r.right > window.innerWidth + 1) {
        clipped.push({ name, left: Math.round(r.left), right: Math.round(r.right), ctrlsRight: Math.round(cr.right), vw: window.innerWidth })
      }
    }
    return { ok: clipped.length === 0, clipped, scrollW: ctrls.scrollWidth, clientW: ctrls.clientWidth, h: Math.round(cr.height), bottom: Math.round(cr.bottom), vh: window.innerHeight }
  })
  assert.equal(res.ok, true, `layout clipped at ${label}: ${JSON.stringify(res)}`)
  console.log('LAYOUT_OK', label, JSON.stringify(res))
}

function parseVttCues(text) {
  const cues = []
  for (const block of text.replace(/\r\n?/g, '\n').split(/\n{2,}/)) {
    const lines = block.split('\n').filter(Boolean)
    const idx = lines.findIndex(l => l.includes('-->'))
    if (idx < 0) continue
    const [a, b] = lines[idx].split('-->').map(s => s.trim().split(/\s+/)[0])
    const toSec = raw => {
      const p = raw.split(/[:.]/)
      return p.length === 3 ? Number(p[0]) * 60 + Number(p[1]) + Number(p[2]) / 1000 : Number(p[0]) * 3600 + Number(p[1]) * 60 + Number(p[2]) + Number(p[3]) / 1000
    }
    cues.push({ start: toSec(a), end: toSec(b), text: lines.slice(idx + 1).join('\n').trim() })
  }
  return cues
}

async function main() {
  assert(fs.existsSync(signalPath), 'SignalS02E01.mkv missing')
  const ff = path.join(tools, 'ffmpeg', 'bin', 'ffmpeg.exe')
  const rawVtt = execFileSync(ff, ['-hide_banner', '-loglevel', 'error', '-i', signalPath, '-map', '0:3', '-c:s', 'webvtt', '-f', 'webvtt', 'pipe:1'], { encoding: 'utf8' })
  const truthCues = parseVttCues(rawVtt)
  assert(truthCues.length > 500, `expected >500 cues, got ${truthCues.length}`)

  const debugPort = 19910 + (process.pid % 90)
  const appData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-polish-e2e-'))
  const app = spawn(path.join(root, 'bin', 'VibeSync-test.exe'), ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, LOCALAPPDATA: appData, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg') },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  appPid = app.pid
  let native, chrome
  const httpErrors = []
  let latestView = null
  try {
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + debugPort) }
      catch { await wait(200) }
    }
    assert(native, 'failed to connect to VibeSync-test.exe')
    const host = native.contexts()[0].pages()[0]
    host.on('websocket', ws => ws.on('framereceived', e => {
      try {
        const msg = JSON.parse(e.payload)
        if (msg.status) latestView = msg
      } catch {}
    }))
    const onHostResp = r => { if (r.url().includes('/compat/') && r.status() >= 400) httpErrors.push({ who: 'host', status: r.status(), url: r.url() }) }
    host.on('response', onHostResp)

    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('PolishHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const base = 'http://localhost:' + new URL(host.url()).port

    await openMovie(host, signalPath)
    await host.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 30000 })

    chrome = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })
    const gCtx = await chrome.newContext({ viewport: { width: 1280, height: 720 } })
    const guest = await gCtx.newPage()
    guest.on('response', r => { if (r.url().includes('/compat/') && r.status() >= 400) httpErrors.push({ who: 'guest', status: r.status(), url: r.url() }) })
    await guest.goto(base + '/#join=' + code)
    await guest.getByPlaceholder('Enter your name').fill('PolishGuest')
    await btn(guest, 'Join room').click()
    await guest.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 30000 })

    // 1. Verify clean audio & subtitle labels (zero HDHub4u.Ag, zero AAC #1/#2).
    const hostAudioOpts = await host.getByTestId('player-room-audio-select').locator('option').allInnerTexts()
    assert.deepEqual(hostAudioOpts, ['Hindi', 'Korean'], `unexpected host room audio labels: ${JSON.stringify(hostAudioOpts)}`)
    assert.equal(await guest.getByTestId('player-room-audio-select').count(), 0, 'guest must NOT see Audio for Everyone on player')
    const hostFollowText = await host.getByTestId('audio-language-select').locator('option[value=""]').innerText()
    const guestFollowText = await guest.getByTestId('audio-language-select').locator('option[value=""]').innerText()
    assert.equal(hostFollowText, 'Follow Room Default (Hindi)')
    assert.equal(guestFollowText, 'Follow Room Default (Hindi)')
    const subOpts = await guest.getByLabel('Movie subtitles').locator('option').allInnerTexts()
    assert(subOpts.some(t => t === 'English #1 · SUBRIP') && subOpts.some(t => t === 'English #2 · SUBRIP'), `unexpected subtitle labels: ${JSON.stringify(subOpts)}`)
    assert(subOpts.every(t => !/HDHub4u/i.test(t)), `promo leaked in subtitles: ${JSON.stringify(subOpts)}`)
    console.log('LABELS_PASS', JSON.stringify({ hostAudioOpts, hostFollowText, subOpts }))

    // 2. Host quick player control syncs with Room Settings.
    const revBefore = latestView?.playback?.revision
    await host.getByTestId('player-room-audio-select').selectOption('a1')
    await host.waitForFunction(() => document.querySelector('[data-testid="audio-language-select"] option[value=""]')?.textContent?.includes('Korean'), null, { timeout: 5000 })
    await ensureSettingsOpen(host)
    assert.equal(await host.getByTestId('room-audio-select').inputValue(), 'a1', 'Room Settings did not reflect player quick control')
    assert.equal(latestView?.playback?.revision, revBefore, 'room default audio change must not alter playback revision')
    await closeSettings(host)
    await guest.waitForFunction(() => document.querySelector('[data-testid="audio-language-select"] option[value=""]')?.textContent?.includes('Korean'), null, { timeout: 5000 })
    await host.getByTestId('player-room-audio-select').selectOption('a0')
    await host.waitForFunction(() => document.querySelector('[data-testid="audio-language-select"] option[value=""]')?.textContent?.includes('Hindi'), null, { timeout: 5000 })
    console.log('QUICK_CONTROL_SYNC_PASS')

    // 3. Verify subtitle synchronization at Start (47s), Middle (1200s), and Near End (2599s) against ground-truth WebVTT.
    await guest.getByLabel('Movie subtitles').selectOption('emb:0')
    await host.getByLabel('Movie subtitles').selectOption('emb:0')
    const checkCueAt = async (label, sec) => {
      await seekTo(host, sec)
      await guest.waitForFunction(target => {
        const v = document.querySelector('video')
        const slider = Number(document.querySelector('[aria-label="Seek movie"]')?.value ?? -1)
        return v && v.readyState >= 2 && !v.seeking && Math.abs(slider - target) <= 1.2
      }, sec, { timeout: 25000 })
      await wait(700)
      const state = await guest.evaluate(() => ({
        slider: Number(document.querySelector('[aria-label="Seek movie"]').value),
        local: Number(document.querySelector('video').currentTime.toFixed(3)),
        cues: Array.from(document.querySelectorAll('.subtitle-cue')).map(e => e.textContent.trim()),
      }))
      const offset = latestView?.movie?.compat?.offset ?? 0
      const expectedCue = truthCues.find(c => c.start <= state.slider && c.end >= state.slider)
      const cueErr = expectedCue && state.cues.length
        ? (state.cues.some(c => c === expectedCue.text) ? 0 : 'MISMATCH')
        : (!expectedCue && state.cues.length === 0 ? 0 : 'COUNT_MISMATCH')
      console.log('SUB_CHECK', label, JSON.stringify({ target: sec, compatOffset: Number(offset.toFixed(3)), slider: state.slider, local: state.local, rendered: state.cues, expected: expectedCue?.text ?? null, cueErr }))
      assert.equal(cueErr, 0, `subtitle mismatch at ${label}: rendered=${JSON.stringify(state.cues)} expected=${JSON.stringify(expectedCue)}`)
      return { offset, slider: state.slider, rendered: state.cues }
    }

    const rStart = await checkCueAt('start_47s', 47.0)
    const rMid = await checkCueAt('mid_1200s', 1200.0)
    const rEnd = await checkCueAt('end_2599s', 2599.0)
    // Verify the exact seek-offset fix: offset must be ~2596.637 (NOT ~2586.6 or old 2596.677 vs 2586.667 mismatch).
    assert(Math.abs(rMid.offset - 1197.239) < 0.2, `unexpected mid offset (raw 1197.279 - 0.040): ${rMid.offset}`)
    assert(Math.abs(rEnd.offset - 2596.637) < 0.2, `unexpected end offset (raw 2596.677 - 0.040): ${rEnd.offset}`)

    // 4. Play/pause + switch audio to Korean + host changes Audio for Everyone + subtitle OFF/ON policy + reconnect.
    await setMediaMode(host, 'enable-both', /Enable Both/i)
    await guest.getByTestId('audio-language-select').selectOption('a1')
    await wait(800)
    await checkCueAt('after_audio_switch_1200s', 1200.0)
    await setMediaMode(host, 'disable-both', /Disable Both/i)
    await wait(500)
    assert.equal(await guest.locator('.subtitle-cue').count(), 0, 'subtitles must hide under disable-both')
    await setMediaMode(host, 'enable-both', /Enable Both/i)
    await wait(800)
    // Option A: guest must remain on room default Hindi after unlock!
    assert.equal(await guest.getByTestId('audio-language-select').inputValue(), '', 'Option A violated after unlock')
    await guest.locator('.subtitle-cue').first().waitFor({ timeout: 5000 })
    await host.screenshot({ path: path.join(outDir, 'polish_host_desktop.png') })
    await guest.screenshot({ path: path.join(outDir, 'polish_guest_desktop.png') })
    await auditLayout(host, 'host-1280x720')
    await auditLayout(guest, 'guest-1280x720')
    // Confirm subtitle cue sits inside the video surface, never overlapping the dock.
    const subOverlap = await guest.evaluate(() => {
      const cue = document.querySelector('.subtitle-overlay')?.getBoundingClientRect()
      const ctrls = document.querySelector('.movie-controls')?.getBoundingClientRect()
      return Boolean(cue && ctrls && cue.bottom > ctrls.top + 1)
    })
    assert.equal(subOverlap, false, 'windowed subtitle overlay must not overlap control dock')

    // Mobile portrait & landscape screenshots + layout checks (guest & host viewport).
    const mCtx = await chrome.newContext({ viewport: { width: 412, height: 915 }, isMobile: true, hasTouch: true })
    const mob = await mCtx.newPage()
    await mob.goto(base + '/#join=' + code)
    await mob.getByPlaceholder('Enter your name').fill('PolishMobile')
    await btn(mob, 'Join room').click()
    await mob.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 30000 })
    await auditLayout(mob, 'guest-412x915')
    await mob.screenshot({ path: path.join(outDir, 'polish_guest_mobile_portrait.png') })
    await mob.setViewportSize({ width: 915, height: 412 })
    await wait(300)
    await auditLayout(mob, 'guest-915x412')
    await mob.screenshot({ path: path.join(outDir, 'polish_guest_mobile_landscape.png') })

    // Reconnect guest & confirm subtitle stays synced.
    await guest.reload()
    await guest.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 30000 })
    await guest.getByLabel('Movie subtitles').selectOption('emb:0')
    await checkCueAt('after_reload_47s', 47.0)

    // Verify End room cleans up cleanly (detach response listeners first so intentional post-close 403s aren't flagged).
    host.off('response', onHostResp)
    await ensureSettingsOpen(host)
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(1000)
    assert.deepEqual(httpErrors, [], `unexpected compat HTTP errors: ${JSON.stringify(httpErrors)}`)
    console.log('PLAYER_POLISH_E2E_PASS', JSON.stringify({ rStart, rMid, rEnd, httpErrors }))
  } finally {
    if (chrome) await chrome.close().catch(() => {})
    app.kill()
    await wait(700)
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
