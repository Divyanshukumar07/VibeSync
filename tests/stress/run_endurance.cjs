// VibeSync real-time combined-load endurance harness (extends run_75m_1024.cjs without replacing it).
// Runs genuine wall-clock playback (NEVER fakes elapsed hours or accelerates time).
//
// Usage (PowerShell):
//   $env:PLAYWRIGHT_MODULE='...' ; $env:VIBESYNC_FFMPEG_DIR='...\.tools\ffmpeg' ; $env:VIBESYNC_BROWSER='...\msedge.exe'
//   node tests\stress\run_endurance.cjs --minutes 180 --sample-sec 60 --movie .tools\avsync\av-eac3-65m.mkv
//   node tests\stress\run_endurance.cjs --minutes 2 --sample-sec 20 --movie .tools\multilang\tri_mixed.mkv

const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

function parseArgs(argv) {
  const out = {
    minutes: 180,
    sampleSec: 60,
    movie: path.join(root, '.tools', 'multilang', 'tri_mixed.mkv'),
    reportDir: path.join(root, 'tests', 'reports', 'endurance'),
    label: 'combined',
  }
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i]
    if (a === '--minutes') out.minutes = Math.max(0.5, Number(argv[++i]))
    else if (a === '--sample-sec') out.sampleSec = Math.max(5, Number(argv[++i]))
    else if (a === '--movie') out.movie = path.resolve(argv[++i])
    else if (a === '--report-dir') out.reportDir = path.resolve(argv[++i])
    else if (a === '--label') out.label = String(argv[++i]).replace(/[^a-zA-Z0-9_-]/g, '')
  }
  return out
}

function probeDurationSec(moviePath, ffmpegDir) {
  const candidates = [
    path.join(ffmpegDir, 'ffprobe.exe'),
    path.join(ffmpegDir, 'bin', 'ffprobe.exe'),
    path.join(ffmpegDir, 'ffprobe'),
    'ffprobe',
  ]
  const fp = candidates.find(p => p === 'ffprobe' || fs.existsSync(p)) || 'ffprobe'
  const out = execFileSync(fp, [
    '-v', 'error', '-show_entries', 'format=duration', '-of', 'csv=p=0', moviePath,
  ], { encoding: 'utf8', windowsHide: true, timeout: 15000 }).trim()
  const sec = Number(out)
  assert(Number.isFinite(sec) && sec > 0, `Could not determine real movie duration via ffprobe: ${out}`)
  return Number(sec.toFixed(2))
}

function selectFile(pid, file) {
  execFileSync('powershell.exe', ['-NoProfile', '-Command', `
    $ErrorActionPreference='Stop'
    Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
    $ui=[Windows.Automation.AutomationElement]; $w=$null
    for($i=0;$i-lt40;$i++){
      foreach($x in $ui::RootElement.FindAll([Windows.Automation.TreeScope]::Children,(New-Object Windows.Automation.PropertyCondition($ui::ProcessIdProperty,[int]$env:P)))){
        if($x.Current.Name -eq 'Open Movie'){$w=$x;break}
        $d=$x.FindFirst([Windows.Automation.TreeScope]::Descendants,(New-Object Windows.Automation.AndCondition((New-Object Windows.Automation.PropertyCondition($ui::NameProperty,'Open Movie')),(New-Object Windows.Automation.PropertyCondition($ui::ControlTypeProperty,[Windows.Automation.ControlType]::Window)))))
        if($d){$w=$d;break}
      }
      if($w){break}; Start-Sleep -Milliseconds 150
    }
    if(!$w){throw "Missing Open Movie dialog"}
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class VSEND{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![VSEND]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

function sampleProcesses(hostPid) {
  try {
    const out = execFileSync('powershell.exe', ['-NoProfile', '-Command', `
      $os = Get-CimInstance Win32_OperatingSystem
      $hostP = Get-Process -Id ${Number(hostPid)} -ErrorAction SilentlyContinue
      $ff = @(Get-Process ffmpeg -ErrorAction SilentlyContinue)
      $wv = @(Get-Process msedgewebview2 -ErrorAction SilentlyContinue)
      $edge = @(Get-Process msedge -ErrorAction SilentlyContinue)
      [PSCustomObject]@{
        freeMB = [math]::Round($os.FreePhysicalMemory / 1024, 0)
        hostCpuSec = if ($hostP) { [math]::Round([double]$hostP.CPU, 2) } else { 0 }
        hostWsMB = if ($hostP) { [math]::Round([double]$hostP.WorkingSet64 / 1MB, 1) } else { 0 }
        hostPrivMB = if ($hostP) { [math]::Round([double]$hostP.PrivateMemorySize64 / 1MB, 1) } else { 0 }
        ffCount = $ff.Count
        ffCpuSec = [math]::Round([double](($ff | Measure-Object CPU -Sum).Sum), 2)
        ffWsMB = [math]::Round([double](($ff | Measure-Object WorkingSet64 -Sum).Sum) / 1MB, 1)
        wvCount = $wv.Count
        wvWsMB = [math]::Round([double](($wv | Measure-Object WorkingSet64 -Sum).Sum) / 1MB, 1)
        browserWsMB = [math]::Round([double](($edge | Measure-Object WorkingSet64 -Sum).Sum) / 1MB, 1)
      } | ConvertTo-Json -Compress
    `], { encoding: 'utf8', windowsHide: true }).trim()
    return JSON.parse(out)
  } catch {
    return { freeMB: -1, hostCpuSec: -1, hostWsMB: -1, hostPrivMB: -1, ffCount: -1, ffCpuSec: -1, ffWsMB: -1, wvCount: -1, wvWsMB: -1, browserWsMB: -1 }
  }
}

function dirBytes(p) {
  let total = 0
  try {
    for (const ent of fs.readdirSync(p, { withFileTypes: true })) {
      const full = path.join(p, ent.name)
      total += ent.isDirectory() ? dirBytes(full) : fs.statSync(full).size
    }
  } catch { /* missing/cleaned */ }
  return total
}

async function installTelemetry(page) {
  await page.evaluate(() => {
    const v = document.querySelector('video')
    if (!v || window.__endTel?.el === v) return
    const m = window.__endTel = { el: v, frames: 0, stalls: 0, stallMs: 0, stallStart: 0, endedCount: 0, mediaErrors: 0, subErrors: 0 }
    const tick = () => { m.frames++; if (v.isConnected) v.requestVideoFrameCallback?.(tick) }
    v.requestVideoFrameCallback?.(tick)
    v.addEventListener('waiting', () => { m.stalls++; if (!m.stallStart) m.stallStart = performance.now() })
    v.addEventListener('playing', () => { if (m.stallStart) { m.stallMs += performance.now() - m.stallStart; m.stallStart = 0 } })
    v.addEventListener('ended', () => { m.endedCount++ })
    v.addEventListener('error', () => { m.mediaErrors++ })
    for (const tr of Array.from(v.textTracks || [])) {
      tr.addEventListener?.('error', () => { m.subErrors++ })
    }
  })
}

function parseClock(clk) {
  const lhs = (clk || '').split('/')[0].trim()
  const parts = lhs.split(':').map(Number)
  if (!parts.length || parts.some(Number.isNaN)) return NaN
  if (parts.length === 3) return parts[0] * 3600 + parts[1] * 60 + parts[2]
  if (parts.length === 2) return parts[0] * 60 + parts[1]
  return parts[0] || 0
}

async function readPageTelemetry(page) {
  return page.evaluate(() => {
    const v = document.querySelector('video')
    const m = window.__endTel
    const liveStall = m?.stallStart ? performance.now() - m.stallStart : 0
    const mem = performance.memory ? Math.round(performance.memory.usedJSHeapSize / (1024 * 1024)) : null
    const subCue = Array.from(document.querySelectorAll('.subtitle-cue')).map(e => e.textContent).join(' ').slice(0, 60)
    const cams = Array.from(document.querySelectorAll('[data-testid="camera-tile-remote"]')).map(el => ({
      peer: el.getAttribute('data-peer-id'),
      w: el.querySelector('video')?.videoWidth || 0,
      muted: Boolean(el.querySelector('video')?.muted),
    }))
    return {
      t: v ? Number(v.currentTime.toFixed(2)) : 0,
      clk: document.querySelector('.dock-time')?.textContent?.trim() || '',
      duration: v && Number.isFinite(v.duration) ? Number(v.duration.toFixed(2)) : 0,
      paused: v ? v.paused : true,
      ended: v ? v.ended : false,
      endedCount: m?.endedCount || 0,
      mediaErrors: m?.mediaErrors || 0,
      subErrors: m?.subErrors || 0,
      frames: m?.frames || 0,
      stalls: m?.stalls || 0,
      stallMs: Math.round((m?.stallMs || 0) + liveStall),
      jsHeapMB: mem,
      subCue,
      camsLive: cams.filter(c => c.w > 0).length,
      camsAllMuted: cams.every(c => c.muted),
    }
  })
}

async function main() {
  const args = parseArgs(process.argv.slice(2))
  assert(fs.existsSync(args.movie), `Movie fixture not found: ${args.movie}`)
  fs.mkdirSync(args.reportDir, { recursive: true })
  const ffmpegDir = process.env.VIBESYNC_FFMPEG_DIR || path.join(root, '.tools', 'ffmpeg')
  const sourceDurationSec = probeDurationSec(args.movie, ffmpegDir)
  const sourceCoversTarget = sourceDurationSec >= args.minutes * 60
  if (!sourceCoversTarget) {
    console.log(`ENDURANCE_SOURCE_WARNING: ${path.basename(args.movie)} duration (${sourceDurationSec}s) < requested ${args.minutes}m (${args.minutes * 60}s); will NOT be labeled as a single-movie full-duration pass.`)
  }
  const appBin = path.join(root, 'bin', 'VibeSync-test.exe')
  assert(fs.existsSync(appBin), `Missing ${appBin}; run scripts/build.ps1 -TestDesktop first`)

  const tmpData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-endurance-'))
  const debugPort = 19277
  const startedAt = new Date()
  const samples = []
  const errors = []
  const actions = []
  let mediaFailures = 0
  let bytesTransferred = 0
  let peakCacheBytes = 0
  let cacheLimitMiB = 0
  let cacheLocation = ''
  let maxSyncSpreadSec = 0
  let maxSamplingGapSec = 0
  let samplingGapWarnings = 0
  let unexpectedEndedEvents = 0
  let subtitleCueErrors = 0
  let lastSampleWallMs = 0
  let maxFFCount = 0
  let maxFFWsMB = 0
  let maxHostWsMB = 0
  let maxHostPrivMB = 0
  let hostSumCpu = 0

  const app = spawn(appBin, ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, VIBESYNC_FFMPEG_DIR: ffmpegDir, LOCALAPPDATA: tmpData, APPDATA: tmpData },
  })
  const browsers = []
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP(`http://127.0.0.1:${debugPort}`) } catch { await wait(250) }
    }
    assert(native, 'WebView2 desktop host did not expose CDP')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.on('pageerror', e => errors.push(`host:pageerror:${e.message}`))

    // Create room (Offline LAN default, approval OFF so guests enter cleanly).
    await host.getByPlaceholder('Enter your name').fill('HostEndurance')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const port = new URL(host.url()).port
    const guestUrl = `http://localhost:${port}/#join=${code}`

    // Open movie on host.
    const openResp = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
    await btn(host, 'Open Movie').click()
    await wait(350)
    selectFile(app.pid, args.movie)
    const or = await openResp
    assert(or.status() === 200 || or.status() === 204, `Open Movie failed: ${or.status()}`)

    // Launch two synthetic Chromium participants (fake audio/video devices).
    const chrome = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
      args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'],
    })
    browsers.push(chrome)

    const joinGuest = async (name) => {
      const ctx = await chrome.newContext({ viewport: { width: 1280, height: 720 } })
      const p = await ctx.newPage()
      p.on('pageerror', e => errors.push(`${name}:pageerror:${e.message}`))
      p.on('response', r => {
        if (r.url().includes('/compat/') || r.url().includes('/movie/')) {
          if (r.status() >= 400) mediaFailures++
          bytesTransferred += Number(r.headers()['content-length'] || 0)
        }
      })
      await p.goto(guestUrl, { waitUntil: 'domcontentloaded' })
      await p.getByPlaceholder('Enter your name').fill(name)
      await btn(p, 'Join room').click()
      await p.waitForSelector('[data-testid="camera-strip"]', { timeout: 15000 })
      await p.waitForFunction(() => { const x = document.querySelector('video'); return x && x.readyState >= 2 && x.videoWidth > 0 }, null, { timeout: 25000 })
      await installTelemetry(p)
      return { name, ctx, page: p }
    }

    await host.waitForFunction(() => { const x = document.querySelector('video'); return x && x.readyState >= 2 && x.videoWidth > 0 }, null, { timeout: 25000 })
    await installTelemetry(host)

    let g1 = await joinGuest('SynthGuest1')
    let g2 = await joinGuest('SynthGuest2')

    // Enable synthetic camera streams on both guests + start movie playback!
    await g1.page.getByRole('button', { name: 'Start camera' }).click()
    await g2.page.getByRole('button', { name: 'Start camera' }).click()
    // Wait until host receives both live muted remote camera tiles.
    await host.waitForFunction(() => {
      const ts = Array.from(document.querySelectorAll('[data-testid="camera-tile-remote"] video'))
      return ts.length === 2 && ts.every(v => v.videoWidth > 0 && v.muted)
    }, null, { timeout: 20000 })
    actions.push({ at: new Date().toISOString(), action: 'cameras_live_2' })

    // Also turn on synthetic voice mic on guest 1.
    await g1.page.getByRole('button', { name: /Unmute|Start microphone/i }).first().click().catch(() => {})
    await btn(host, 'Play').click()
    actions.push({ at: new Date().toISOString(), action: 'play_started' })

    const targetEnd = Date.now() + args.minutes * 60 * 1000
    let exercised = false
    while (Date.now() < targetEnd) {
      await wait(args.sampleSec * 1000)
      const nowMs = Date.now()
      const gapSec = lastSampleWallMs > 0 ? Number(((nowMs - lastSampleWallMs) / 1000).toFixed(2)) : args.sampleSec
      lastSampleWallMs = nowMs
      if (gapSec > maxSamplingGapSec) maxSamplingGapSec = gapSec
      if (gapSec > args.sampleSec * 1.5) samplingGapWarnings++
      const nowIso = new Date(nowMs).toISOString()
      const sys = sampleProcesses(app.pid)
      const cache = await host.evaluate(() => fetch('/api/cache').then(r => r.json()).catch(() => null))
      if (cache) {
        cacheLimitMiB = cache.cacheLimitMiB || cacheLimitMiB
        cacheLocation = cache.location || cacheLocation
        if (cache.usedBytes > peakCacheBytes) peakCacheBytes = cache.usedBytes
      }
      if (sys.ffCount > maxFFCount) maxFFCount = sys.ffCount
      if (sys.ffWsMB > maxFFWsMB) maxFFWsMB = sys.ffWsMB
      if (sys.hostWsMB > maxHostWsMB) maxHostWsMB = sys.hostWsMB
      if (sys.hostPrivMB > maxHostPrivMB) maxHostPrivMB = sys.hostPrivMB
      hostSumCpu = sys.hostCpuSec

      const hTel = await readPageTelemetry(host)
      const g1Tel = await readPageTelemetry(g1.page)
      const g2Tel = await readPageTelemetry(g2.page)
      const hostSourceSec = parseClock(hTel.clk)
      for (const [label, tel] of [['host', hTel], ['g1', g1Tel], ['g2', g2Tel]]) {
        const srcPos = parseClock(tel.clk)
        if ((tel.ended || tel.endedCount > 0) && Number.isFinite(srcPos) && srcPos < sourceDurationSec - 2) {
          unexpectedEndedEvents++
          errors.push(`${label}:unexpected_ended_at_${srcPos}s_of_${sourceDurationSec}s`)
        }
        if (tel.subErrors > 0) subtitleCueErrors += tel.subErrors
        if (tel.mediaErrors > 0) errors.push(`${label}:video_element_error_${tel.mediaErrors}`)
      }
      // Compare displayed source-relative clocks (accounts for sliding-HLS late-join window offset!).
      const sourceTimes = [hostSourceSec, parseClock(g1Tel.clk), parseClock(g2Tel.clk)].filter(Number.isFinite)
      const spread = sourceTimes.length >= 2 ? Number((Math.max(...sourceTimes) - Math.min(...sourceTimes)).toFixed(2)) : 0
      const alignedLocal = [hTel, g1Tel, g2Tel].map(x => Number((x.t + Math.max(0, hTel.duration - x.duration)).toFixed(2)))
      const localSpread = Number((Math.max(...alignedLocal) - Math.min(...alignedLocal)).toFixed(2))
      if (spread > maxSyncSpreadSec && !hTel.paused) maxSyncSpreadSec = spread

      samples.push({
        at: nowIso,
        elapsedSec: Math.round((nowMs - startedAt.getTime()) / 1000),
        sampleGapSec: gapSec,
        sys,
        cache: cache ? { usedBytes: cache.usedBytes, limitMiB: cache.cacheLimitMiB, turnovers: cache.turnovers, workerState: cache.workerState } : null,
        syncSpreadSec: spread,
        alignedLocalSpreadSec: localSpread,
        host: hTel,
        g1: g1Tel,
        g2: g2Tel,
      })
      console.log(`SAMPLE ${samples.length} t=${hTel.t}s spread=${spread}s cams=${hTel.camsLive} ff=${sys.ffCount}/${sys.ffWsMB}MB hostWs=${sys.hostWsMB}MB cache=${cache ? Math.round(cache.usedBytes / 1024) : -1}KiB errs=${errors.length}/${mediaFailures}`)

      // Exercise camera view modes, fullscreen, seek, pause/resume, and reconnect once mid-run.
      if (!exercised) {
        exercised = true
        try {
          await host.getByRole('button', { name: 'Hide All Cameras' }).click({ timeout: 10000 })
        } catch (err) {
          const diag = await host.evaluate(() => ({
            url: location.href,
            strip: document.querySelector('[data-testid="camera-strip"]')?.outerHTML?.slice(0, 600) || null,
            buttons: Array.from(document.querySelectorAll('button')).map(b => b.getAttribute('aria-label') || b.textContent?.trim()).slice(0, 40),
          })).catch(() => null)
          throw new Error(`Hide All Cameras missing/unclickable: ${err.message} diag=${JSON.stringify(diag)}`)
        }
        await wait(400)
        await host.getByRole('button', { name: 'Show All Cameras' }).click()
        await wait(600)
        await host.getByRole('button', { name: 'Room fullscreen' }).click()
        await wait(500)
        await host.keyboard.press('Escape')
        await wait(300)
        await btn(host, 'Pause').click()
        await wait(1200)
        await btn(host, 'Play').click()
        actions.push({ at: new Date().toISOString(), action: 'hide_show_fullscreen_pause_resume' })

        // Disconnect & reconnect guest 2 and verify camera does NOT auto-start.
        await g2.ctx.close()
        await wait(500)
        g2 = await joinGuest('SynthGuest2')
        const g2CamLocal = await g2.page.locator('[data-testid="camera-tile-local"]').count()
        assert.equal(g2CamLocal, 0, 'Camera auto-started after reconnect')
        actions.push({ at: new Date().toISOString(), action: 'guest2_reconnected_no_autostart' })
      }
    }

    // Close browsers & request graceful window close on Windows so Wails OnShutdown cleans cache to 0 bytes.
    for (const b of browsers) await b.close().catch(() => {})
    if (process.platform === 'win32') {
      try { execFileSync('taskkill.exe', ['/PID', String(app.pid)], { windowsHide: true }) } catch {}
    } else {
      app.kill('SIGTERM')
    }
    await new Promise(resolve => { app.once('exit', resolve); setTimeout(() => { try { app.kill('SIGKILL') } catch {}; resolve() }, 5000) })
    const leftoverCacheBytes = cacheLocation ? dirBytes(cacheLocation) : 0
    const strayProcs = Number(execFileSync('powershell.exe', ['-NoProfile', '-Command', '@(Get-Process -Name vibesync-server,VibeSync,VibeSync-test,ffmpeg -ErrorAction SilentlyContinue).Count'], { encoding: 'utf8' }).trim())
    const endedAt = new Date()
    const elapsedSec = Math.round((endedAt.getTime() - startedAt.getTime()) / 1000)
    const lastSample = samples[samples.length - 1]
    const playedSec = lastSample ? parseClock(lastSample.host.clk) : 0
    const fullDurationMet = elapsedSec >= 7200 && sourceDurationSec >= 7200 && playedSec >= 7200 - 30

    const report = {
      label: args.label,
      startedAt: startedAt.toISOString(),
      endedAt: endedAt.toISOString(),
      elapsedSec,
      requestedMinutes: args.minutes,
      sourceDurationSec,
      sourceCoversTarget,
      playedSec: Number.isFinite(playedSec) ? playedSec : 0,
      full2To3HourStatus: fullDurationMet ? 'VERIFIED' : (elapsedSec >= 7200 ? 'NOT VERIFIED (single movie < 120 min)' : 'NOT VERIFIED (bounded run < 120 min)'),
      movieFile: path.basename(args.movie),
      participants: '1 Windows WebView2 host + 2 synthetic Chromium guests (fake media devices)',
      cacheLimitMiB,
      peakCacheBytes,
      leftoverCacheBytes,
      mediaFailures,
      unexpectedEndedEvents,
      subtitleCueErrors,
      maxSamplingGapSec,
      samplingGapWarnings,
      bytesTransferred,
      maxSyncSpreadSec,
      maxFFCount,
      maxFFWsMB,
      maxHostWsMB,
      maxHostPrivMB,
      hostCpuSec: hostSumCpu,
      strayProcs,
      errors,
      actions,
      samples,
    }
    const stamp = startedAt.toISOString().replace(/[:.]/g, '-')
    const jsonPath = path.join(args.reportDir, `endurance_${args.label}_${stamp}.json`)
    fs.writeFileSync(jsonPath, JSON.stringify(report, null, 2))
    console.log('ENDURANCE_RUN_DONE', JSON.stringify({
      elapsedSec,
      sourceDurationSec,
      playedSec: report.playedSec,
      full2To3HourStatus: report.full2To3HourStatus,
      cacheLimitMiB,
      peakCacheBytes,
      leftoverCacheBytes,
      mediaFailures,
      unexpectedEndedEvents,
      subtitleCueErrors,
      maxSamplingGapSec,
      samplingGapWarnings,
      maxSyncSpreadSec,
      maxFFCount,
      maxFFWsMB,
      maxHostWsMB,
      strayProcs,
      errorCount: errors.length,
      jsonPath,
    }))
    assert.equal(errors.length, 0, `Page errors: ${errors.join('; ')}`)
    assert.equal(mediaFailures, 0, `Media HTTP >=400 failures: ${mediaFailures}`)
    assert.equal(cacheLimitMiB, 512, `Expected default 512 MiB cache, got ${cacheLimitMiB}`)
    assert.equal(leftoverCacheBytes, 0, `Leftover cache bytes after exit: ${leftoverCacheBytes}`)
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    try { app.kill() } catch {}
    await new Promise(resolve => { app.once('exit', resolve); setTimeout(resolve, 2000) })
    try { fs.rmSync(tmpData, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }) } catch {}
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
