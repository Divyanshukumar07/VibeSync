// Phase 3A E2E: genuine decoded multilingual audio (Web Audio FFT) across WebView2 host + Chrome guests.
// Covers 2-track E-AC-3, 3-track mixed AAC/E-AC-3/AC-3 + SRT subtitles, duplicate/unknown labels (AAC copy),
// long-GOP 6s keyframes, mid-playback & paused switching, seek fwd/back, late join, reload/reconnect,
// host Media Permissions 403 gating, maxFFmpeg=1, CPU/RAM & cache measurements at 256/512/1024 MiB.
const assert = require('node:assert/strict')
const { spawn, execSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')
const { selectFile } = require('./mkv-test.cjs')
const { selectSubOption, isSubDisabled } = require('../helpers/subtitleMenu.cjs')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const mlDir = path.join(tools, 'multilang')
const outDir = path.resolve(__dirname, '..', 'reports', 'shots', 'multilingual')
fs.mkdirSync(outDir, { recursive: true })
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (p, name) => p.getByRole('button', { name, exact: true }).last()

let appPid = 0

async function openMovie(host, file) {
  await closeSettings(host)
  const changeBtn = host.getByRole('button', { name: 'Change Movie', exact: true })
  const openBtn = host.getByRole('button', { name: 'Open Movie', exact: true }).last()
  const trigger = (await changeBtn.isVisible().catch(() => false)) ? changeBtn : openBtn
  const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  req.catch(() => {})
  await trigger.click()
  await wait(350)
  selectFile(appPid, file)
  const res = await req
  assert.equal(res.status(), 204, `openMovie failed for ${path.basename(file)}: ${res.status()}`)
}

async function waitVideoReady(page, timeout = 25000) {
  await page.waitForFunction(() => {
    const v = document.querySelector('video')
    return v && v.readyState >= 2 && v.videoWidth > 0
  }, null, { timeout })
}

async function measureAudio(page, targetHz, tolerance = 65, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs
  let last = null
  while (Date.now() < deadline) {
    last = await page.evaluate(async () => {
      const v = document.querySelector('video')
      if (!v) return { error: 'no-video' }
      if (!window.__vsProbe || window.__vsProbe.video !== v) {
        try {
          window.__vsProbe?.ctx?.close?.()
        } catch {}
        const ctx = new (window.AudioContext || window.webkitAudioContext)()
        const src = ctx.createMediaElementSource(v)
        const analyser = ctx.createAnalyser()
        analyser.fftSize = 4096
        analyser.smoothingTimeConstant = 0.15
        src.connect(analyser)
        analyser.connect(ctx.destination)
        window.__vsProbe = { video: v, ctx, analyser, buf: new Float32Array(analyser.frequencyBinCount) }
      }
      const p = window.__vsProbe
      if (p.ctx.state === 'suspended') {
        try { await p.ctx.resume() } catch {}
      }
      p.analyser.getFloatFrequencyData(p.buf)
      let maxDb = -Infinity, maxIdx = 0
      const sr = p.ctx.sampleRate
      const minBin = Math.max(1, Math.floor(150 * p.analyser.fftSize / sr))
      const maxBin = Math.min(p.buf.length - 1, Math.ceil(2200 * p.analyser.fftSize / sr))
      for (let i = minBin; i <= maxBin; i++) {
        if (p.buf[i] > maxDb) { maxDb = p.buf[i]; maxIdx = i }
      }
      const hz = Math.round(maxIdx * sr / p.analyser.fftSize)
      const sel = document.querySelector('[data-testid="audio-language-select"]')
      return {
        hz,
        db: Math.round(maxDb),
        t: Number(v.currentTime.toFixed(2)),
        paused: v.paused,
        volume: Number(v.volume.toFixed(2)),
        readyState: v.readyState,
        activeAudio: sel?.getAttribute('data-active-audio') ?? '',
        selectedValue: sel?.value ?? '',
        disabled: sel?.disabled ?? null,
      }
    })
    if (last && !last.error && last.db > -80 && Math.abs(last.hz - targetHz) <= tolerance) {
      return last
    }
    await wait(250)
  }
  throw new Error(`FFT mismatch: expected ~${targetHz}±${tolerance} Hz, got ${JSON.stringify(last)}`)
}

async function getRawSnapshot(page) {
  return page.evaluate(() => {
    const v = document.querySelector('video')
    const sel = document.querySelector('[data-testid="audio-language-select"]')
    return {
      t: v ? Number(v.currentTime.toFixed(2)) : -1,
      paused: v ? v.paused : null,
      volume: v ? Number(v.volume.toFixed(2)) : -1,
      activeAudio: sel?.getAttribute('data-active-audio') ?? '',
      selectedValue: sel?.value ?? '',
      options: sel ? Array.from(sel.options).map(o => ({ value: o.value, text: o.textContent.trim() })) : [],
      disabled: sel?.disabled ?? null,
    }
  })
}

async function ensureSettingsOpen(page) {
  const grp = page.getByRole('radiogroup', { name: 'Media Permissions' })
  if (!(await grp.isVisible().catch(() => false))) {
    await page.getByRole('button', { name: /Settings/i }).last().click()
    await grp.waitFor({ state: 'visible', timeout: 4000 })
  }
  return grp
}

async function closeSettings(page) {
  const close = page.getByRole('button', { name: 'Close settings' })
  if (await close.isVisible().catch(() => false)) await close.click()
}

async function setMediaMode(host, modeValue, labelRegex) {
  await ensureSettingsOpen(host)
  await host.getByRole('radio', { name: labelRegex }).click()
  await host.waitForFunction(v => document.querySelector(`input[name="media-permissions"][value="${v}"]`)?.checked === true, modeValue, { timeout: 5000 })
  await closeSettings(host)
}

async function seekTo(host, seconds) {
  await closeSettings(host)
  await host.getByLabel('Seek movie').evaluate((el, sec) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(sec))
    el.dispatchEvent(new Event('change', { bubbles: true }))
  }, seconds)
}

function sampleProcStats() {
  try {
    const out = execSync(
      `powershell -NoProfile -Command "Get-Process ffmpeg,VibeSync-test -ErrorAction SilentlyContinue | Where-Object { $_.Id -eq ${appPid} -or (Get-CimInstance Win32_Process -Filter ('ProcessId=' + $_.Id)).ParentProcessId -eq ${appPid} } | Select-Object Name,Id,CPU,WorkingSet64 | ConvertTo-Json -Compress"`,
      { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] },
    ).trim()
    if (!out) return []
    const parsed = JSON.parse(out)
    return Array.isArray(parsed) ? parsed : [parsed]
  } catch {
    return []
  }
}

async function main() {
  const debugPort = 19820 + (process.pid % 150)
  const appData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-ml-e2e-'))
  const cacheDir = path.join(appData, 'VibeSync', 'compat')
  const app = spawn(path.join(root, 'bin', 'VibeSync-test.exe'), ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, LOCALAPPDATA: appData, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg') },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  app.stdout.on('data', d => process.stderr.write('[APP_OUT] ' + d))
  app.stderr.on('data', d => process.stderr.write('[APP_ERR] ' + d))
  app.on('exit', (code, sig) => process.stderr.write(`[APP_EXIT] code=${code} sig=${sig}\n`))
  appPid = app.pid
  let native, chrome
  const report = { suites: {}, cache: {}, maxFFmpeg: 0, procSamples: [] }
  const trackFFmpeg = () => {
    const procs = sampleProcStats()
    const ffCount = procs.filter(p => p.Name.toLowerCase() === 'ffmpeg').length
    if (ffCount > report.maxFFmpeg) report.maxFFmpeg = ffCount
    return procs
  }

  try {
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + debugPort) }
      catch { await wait(200) }
    }
    assert(native, 'failed to attach to VibeSync-test.exe')
    const host = native.contexts()[0].pages()[0]
    let latestCompatGen = 0, latestMovieId = '', latestSeekRev = 0, guest1ViewerId = '', latestView
    host.on('websocket', ws => ws.on('framereceived', e => {
      try {
        const s = JSON.parse(e.payload)
        if (s.movie && s.playback) latestView = s
        if (s.movie?.compat?.generation) latestCompatGen = s.movie.compat.generation
        if (s.movie?.id) latestMovieId = s.movie.id
        if (typeof s.playback?.seekRevision === 'number') latestSeekRev = s.playback.seekRevision
      } catch {}
    }))

    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('MLHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const base = 'http://localhost:' + new URL(host.url()).port

    chrome = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })

    // Helper to join a Chrome guest.
    async function joinGuest(name, opts = { viewport: { width: 1280, height: 720 } }) {
      const ctx = await chrome.newContext(opts)
      const page = await ctx.newPage()
      if (process.argv.includes('--room')) await page.addInitScript(() => {
        window.WebSocket = class extends WebSocket {
          constructor(...args) {
            super(...args)
            if (!this.url.includes('/api/live')) return
            window.live = this
            this.addEventListener('message', e => {
              if (window.skipLocked && JSON.parse(e.data).mediaPermissions === 'disable-both') e.stopImmediatePropagation()
            })
          }
        }
      })
      page.on('response', r => {
        if (r.url().includes('/api/media-session') && r.status() === 200 && name === 'GuestHindi') {
          r.json().then(j => { if (j?.viewer) guest1ViewerId = j.viewer }).catch(() => {})
        }
      })
      await page.goto(base + '/#join=' + code)
      await page.getByPlaceholder('Enter your name').fill(name)
      await btn(page, 'Join room').click()
      return { ctx, page }
    }

    if (process.argv.includes('--room')) {
      await require('./room_audio.cjs')({ host, appData, tools, mlDir, joinGuest, openMovie, setMediaMode,
        ensureSettingsOpen, closeSettings, waitVideoReady, measureAudio, seekTo, wait, trackFFmpeg, view: () => latestView })
    } else {
    // ------------------------------------------------------------------
    // SUITE 1: dual_eac3.mkv (H.264 + E-AC-3 English 440Hz + Hindi 880Hz)
    // ------------------------------------------------------------------
    await openMovie(host, path.join(mlDir, 'dual_eac3.mkv'))
    await waitVideoReady(host)
    const { page: g1 } = await joinGuest('GuestHindi')
    await waitVideoReady(g1)
    trackFFmpeg()

    // Default subtitles-only: dock-audio must be disabled on host & guest.
    const hostSnap0 = await getRawSnapshot(host)
    assert.equal(hostSnap0.options.length, 1, 'locked selector only offers Follow Room Default')
    assert.equal(hostSnap0.disabled, true, 'host dock-audio should be disabled under subtitles-only')
    const g1Snap0 = await getRawSnapshot(g1)
    assert.equal(g1Snap0.disabled, true, 'guest dock-audio should be disabled under subtitles-only')
    assert(latestCompatGen > 0 && latestMovieId && guest1ViewerId, `missing state gen=${latestCompatGen} id=${latestMovieId} v=${guest1ViewerId}`)

    // Direct 403 check under subtitles-only before enabling.
    const pre403 = await g1.evaluate(async ({ id, gen, v }) => ({
      pl: (await fetch(`/api/movie/${id}/compat/g${gen}/a1.m3u8?viewer=${v}`)).status,
      seg: (await fetch(`/api/movie/${id}/compat/g${gen}/a1-seg-00000.m4s?viewer=${v}`)).status,
    }), { id: latestMovieId, gen: latestCompatGen, v: guest1ViewerId })
    assert.deepEqual(pre403, { pl: 403, seg: 403 }, `expected 403 on a1 under subtitles-only, got ${JSON.stringify(pre403)}`)

    // Host enables enable-both -> gen and seekRevision must NOT change.
    const genBefore = latestCompatGen
    const revBefore = latestSeekRev
    await setMediaMode(host, 'enable-both', /Enable Both/i)
    await wait(500)
    assert.equal(latestCompatGen, genBefore, 'enable-both must not restart FFmpeg')
    assert.equal(latestSeekRev, revBefore, 'enable-both must not change seekRevision')
    await g1.waitForFunction(() => document.querySelector('[data-testid="audio-language-select"]')?.disabled === false, null, { timeout: 5000 })

    // Set guest personal volume to 0.4 and start playback.
    await g1.evaluate(() => {
      const vol = document.querySelector('input[aria-label="Movie volume"]')
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(vol, '0.4')
      vol.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await host.getByRole('button', { name: 'Play', exact: true }).click()
    await wait(2500)

    const s1HostInit = await measureAudio(host, 440)
    const s1G1Init = await measureAudio(g1, 440)
    // Switch Guest 1 mid-playback to Hindi (880 Hz).
    const tBeforeSwitch = (await getRawSnapshot(g1)).t
    await g1.getByTestId('audio-language-select').selectOption('a1')
    const s1G1Hin = await measureAudio(g1, 880)
    const s1HostStillEng = await measureAudio(host, 440)
    assert(s1G1Hin.t >= tBeforeSwitch - 0.5, `audio switch reset timeline: ${tBeforeSwitch} -> ${s1G1Hin.t}`)
    assert.equal(s1G1Hin.volume, 0.4, `audio switch altered guest volume: ${s1G1Hin.volume}`)
    assert(Math.abs(s1HostStillEng.t - s1G1Hin.t) < 1.2, `host/guest drift too large: host=${s1HostStillEng.t} guest=${s1G1Hin.t}`)
    assert.equal(latestCompatGen, genBefore, 'guest audio switch must not restart FFmpeg')
    trackFFmpeg()

    // Pause -> switch Guest 1 back to English -> resume -> verify 440 Hz and preserved time.
    await host.getByRole('button', { name: 'Pause', exact: true }).click()
    await wait(600)
    const pausedTime = (await getRawSnapshot(g1)).t
    await g1.getByTestId('audio-language-select').selectOption('a0')
    await wait(500)
    assert(Math.abs((await getRawSnapshot(g1)).t - pausedTime) < 0.8, 'paused switch shifted currentTime')
    await host.getByRole('button', { name: 'Play', exact: true }).click()
    await wait(2000)
    const s1G1PausedBack = await measureAudio(g1, 440)

    // Switch back to Hindi, seek forward to 16s and backward to 4s.
    await g1.getByTestId('audio-language-select').selectOption('a1')
    await wait(1200)
    await seekTo(host, 16)
    await wait(2500)
    const s1SeekFwd = await measureAudio(g1, 880)
    assert(s1SeekFwd.t >= 13 && s1SeekFwd.t <= 23, `unexpected seek-fwd time: ${s1SeekFwd.t}`)
    await seekTo(host, 4)
    await wait(2500)
    const s1SeekBack = await measureAudio(g1, 880)
    assert(s1SeekBack.t >= 2 && s1SeekBack.t <= 10, `unexpected seek-back time: ${s1SeekBack.t}`)

    // Revoke to disable-both mid-playback -> Guest 1 returns to 440 Hz, a1 returns 403.
    await setMediaMode(host, 'disable-both', /Disable Both/i)
    await wait(1500)
    const s1Revoked = await measureAudio(g1, 440)
    assert.equal(s1Revoked.disabled, true, 'dock-audio must disable after revoke')
    const rev403 = await g1.evaluate(async ({ id, gen, v }) => ({
      pl: (await fetch(`/api/movie/${id}/compat/g${gen}/a1.m3u8?viewer=${v}`)).status,
      seg: (await fetch(`/api/movie/${id}/compat/g${gen}/a1-seg-00000.m4s?viewer=${v}`)).status,
    }), { id: latestMovieId, gen: latestCompatGen, v: guest1ViewerId })
    assert.deepEqual(rev403, { pl: 403, seg: 403 }, `expected 403 after disable-both, got ${JSON.stringify(rev403)}`)

    // Option A: unlocking never restores the previous Hindi choice.
    await setMediaMode(host, 'audio-only', /Different Audio Only/i)
    await wait(2000)
    const s1Unlocked = await measureAudio(g1, 440)
    assert.equal(s1Unlocked.selectedValue, '')
    assert.equal(await isSubDisabled(g1), true, 'subtitles must stay disabled under audio-only')
    report.suites.dual_eac3 = {
      pre403, rev403,
      hostInitHz: s1HostInit.hz, guestInitHz: s1G1Init.hz,
      hostDuringSwitchHz: s1HostStillEng.hz, guestHindiHz: s1G1Hin.hz,
      guestTimePreserved: { before: tBeforeSwitch, after: s1G1Hin.t, volume: s1G1Hin.volume },
      pausedSwitchBackHz: s1G1PausedBack.hz,
      seekFwd: s1SeekFwd, seekBack: s1SeekBack,
      revokedHz: s1Revoked.hz, unlockedHz: s1Unlocked.hz,
      genBefore, genAfter: latestCompatGen,
    }
    console.log('SUITE1_DUAL_EAC3_PASS', JSON.stringify(report.suites.dual_eac3))

    // ------------------------------------------------------------------
    // SUITE 2: tri_mixed.mkv (AAC eng 440Hz + E-AC-3 hin 740Hz + AC-3 jpn 1046Hz + SRT)
    // ------------------------------------------------------------------
    const g1Net = []
    const g1Resp = r => { if (r.url().includes('/compat/')) g1Net.push(`${r.status()} ${r.url().replace(/^.*\/compat\//, '')}`) }
    g1.on('response', g1Resp)
    await openMovie(host, path.join(mlDir, 'tri_mixed.mkv'))
    await waitVideoReady(host)
    await waitVideoReady(g1)
    const { page: g2 } = await joinGuest('GuestJapanese')
    await waitVideoReady(g2)
    await setMediaMode(host, 'enable-both', /Enable Both/i)
    await wait(600)

    await host.getByRole('button', { name: 'Play', exact: true }).click()
    await g1.getByTestId('audio-language-select').selectOption('a1')
    await g2.getByTestId('audio-language-select').selectOption('a2')
    await wait(2500)
    console.log('[S2_G1_NET]', g1Net.slice(-30))
    console.log('[S2_PRE_MEASURE]', { g1: await getRawSnapshot(g1), g2: await getRawSnapshot(g2), host: await getRawSnapshot(host) })

    const s2Res = await Promise.allSettled([
      measureAudio(host, 440),
      measureAudio(g1, 740),
      measureAudio(g2, 1046),
    ])
    console.log('[S2_RESULTS]', s2Res.map(r => r.status === 'fulfilled' ? r.value : { err: String(r.reason) }))
    g1.off('response', g1Resp)
    const [tHost, tG1, tG2] = s2Res.map(r => { if (r.status === 'rejected') throw r.reason; return r.value })
    const maxSkew = Math.max(Math.abs(tHost.t - tG1.t), Math.abs(tHost.t - tG2.t), Math.abs(tG1.t - tG2.t))
    assert(maxSkew < 1.5, `3-viewer timeline skew too large: ${maxSkew}s (host=${tHost.t} g1=${tG1.t} g2=${tG2.t})`)
    report.procSamples.push({ stage: 'tri_3viewers', procs: trackFFmpeg() })

    // Independent subtitles: Guest 1 turns ON emb:0, Guest 2 stays OFF.
    await selectSubOption(g1, 'emb:0')
    await seekTo(host, 15)
    await wait(2500)
    await g1.locator('.subtitle-cue').filter({ hasText: 'TriCueMid' }).waitFor({ timeout: 8000 })
    assert.equal(await g2.locator('.subtitle-cue').count(), 0, 'Guest 2 subtitles should remain OFF')
    await host.screenshot({ path: path.join(outDir, 'tri_host_desktop.png') })
    await g1.screenshot({ path: path.join(outDir, 'tri_guest1_hindi_sub.png') })

    // Late joiner on mobile viewport (412x915) during playback.
    const { page: mob } = await joinGuest('MobileLate', { viewport: { width: 412, height: 915 }, isMobile: true, hasTouch: true })
    await waitVideoReady(mob)
    await wait(1800)
    const mobInit = await measureAudio(mob, 440)
    assert(mobInit.t >= 12, `late joiner did not start near live position: ${mobInit.t}`)
    await mob.getByTestId('audio-language-select').selectOption('a2')
    const mobJpn = await measureAudio(mob, 1046)
    const mobClipCheck = await mob.evaluate(() => {
      const c = document.querySelector('.movie-controls')?.getBoundingClientRect()
      const fs = document.querySelector('button[aria-label="Room fullscreen"]')?.getBoundingClientRect()
      return { controlsRight: Math.round(c?.right ?? 0), fsRight: Math.round(fs?.right ?? 0), clipped: (fs?.right ?? 0) > (c?.right ?? 0) + 1 }
    })
    assert.equal(mobClipCheck.clipped, false, `mobile Room fullscreen button clipped: ${JSON.stringify(mobClipCheck)}`)
    await mob.screenshot({ path: path.join(outDir, 'tri_mobile_guest_late.png') })

    // Reload / reconnect on Guest 1.
    await g1.reload()
    await waitVideoReady(g1)
    assert.equal(await g1.getByTestId('audio-language-select').isDisabled(), false, 'reloaded guest should retain enable-both')
    const g1Reload = await measureAudio(g1, 440)

    // Measure cache API across 256 / 512 / 1024 MiB (restore 512 MiB default).
    for (const mib of [256, 1024, 512]) {
      const st = await host.evaluate(async limit => {
        const r = await fetch('/api/cache/limit', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ cacheLimitMiB: limit }),
        })
        return r.json()
      }, mib)
      assert.equal(st.cacheLimitMiB, mib)
      report.cache[`limit_${mib}MiB`] = { usedBytes: st.usedBytes, effectiveLimitBytes: st.effectiveLimitBytes, workerState: st.workerState }
    }
    report.suites.tri_mixed = {
      host: tHost, guest1Hindi: tG1, guest2Japanese: tG2,
      maxSkewSec: Number(maxSkew.toFixed(2)),
      lateJoinMobileInit: mobInit, lateJoinMobileJpn: mobJpn,
      g1ReloadHz: g1Reload.hz,
      guest1SubMid: 'TriCueMid', guest2SubCount: 0,
    }
    console.log('SUITE2_TRI_MIXED_PASS', JSON.stringify(report.suites.tri_mixed))

    // ------------------------------------------------------------------
    // SUITE 3: dup_nolang.mkv (all-AAC copy + dup/unknown labels)
    // ------------------------------------------------------------------
    await openMovie(host, path.join(mlDir, 'dup_nolang.mkv'))
    await waitVideoReady(host)
    await waitVideoReady(g1)
    const dupOpts = (await getRawSnapshot(g1)).options.filter(o => o.value)
    assert.equal(dupOpts.length, 3, `dup_nolang expected 3 tracks: ${JSON.stringify(dupOpts)}`)
    assert.notEqual(dupOpts[0].text, dupOpts[1].text, `duplicate labels must differ: ${JSON.stringify(dupOpts)}`)
    assert.equal(dupOpts[2].text, 'Audio Track 3 · AAC', `missing language fallback mismatch: ${JSON.stringify(dupOpts)}`)
    await host.getByRole('button', { name: 'Play', exact: true }).click()
    await wait(1500)
    const d0 = await measureAudio(g1, 440)
    await g1.getByTestId('audio-language-select').selectOption('a1')
    const d1 = await measureAudio(g1, 660)
    await g1.getByTestId('audio-language-select').selectOption('a2')
    const d2 = await measureAudio(g1, 990)
    report.suites.dup_nolang = { options: dupOpts, hz: [d0.hz, d1.hz, d2.hz] }
    console.log('SUITE3_DUP_NOLANG_PASS', JSON.stringify(report.suites.dup_nolang))

    // ------------------------------------------------------------------
    // SUITE 4: dual_longgop.mkv (6s GOP dual E-AC-3)
    // ------------------------------------------------------------------
    await openMovie(host, path.join(mlDir, 'dual_longgop.mkv'))
    await waitVideoReady(host)
    await waitVideoReady(g1)
    await host.getByRole('button', { name: 'Play', exact: true }).click()
    await wait(2000)
    const lg0 = await measureAudio(host, 440)
    await g1.getByTestId('audio-language-select').selectOption('a1')
    const lg1 = await measureAudio(g1, 880)
    await seekTo(host, 12)
    await wait(2500)
    const lgSeek = await measureAudio(g1, 880)
    report.suites.dual_longgop = { hostHz: lg0.hz, guestHz: lg1.hz, seekHz: lgSeek.hz, seekT: lgSeek.t }
    console.log('SUITE4_DUAL_LONGGOP_PASS', JSON.stringify(report.suites.dual_longgop))
    }

    // Verify End room cleans up cache & FFmpeg cleanly.
    assert.equal(report.maxFFmpeg, 1, `expected maxFFmpeg === 1, observed ${report.maxFFmpeg}`)
    await ensureSettingsOpen(host)
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(1200)
    const dirBytes = dir => {
      if (!fs.existsSync(dir)) return 0
      let sum = 0
      for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
        const p = path.join(dir, ent.name)
        sum += ent.isDirectory() ? dirBytes(p) : fs.statSync(p).size
      }
      return sum
    }
    const afterCacheBytes = dirBytes(cacheDir)
    const leftProcs = sampleProcStats().filter(p => p.Name.toLowerCase() === 'ffmpeg')
    assert.equal(leftProcs.length, 0, `stray ffmpeg processes after End room: ${JSON.stringify(leftProcs)}`)
    // Only owner.lock (0 bytes) may remain inside cacheDir while the app process is still open.
    assert(afterCacheBytes <= 4096, `unexpected leftover cache bytes after End room: ${afterCacheBytes}`)
    console.log('MULTILINGUAL_E2E_ALL_PASS', JSON.stringify({ maxFFmpeg: report.maxFFmpeg, cache: report.cache, afterCacheBytes, procSamples: report.procSamples }))
  } finally {
    if (chrome) await chrome.close().catch(() => {})
    app.kill()
    await wait(700)
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
