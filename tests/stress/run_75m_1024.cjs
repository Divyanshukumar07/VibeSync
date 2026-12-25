const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const stressDir = path.join(tools, 'stress')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

function selectFile(pid, file) {
  execFileSync('powershell.exe', ['-NoProfile', '-Command', `
    $ErrorActionPreference='Stop'
    Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
    $ui=[Windows.Automation.AutomationElement]; $w=$null
    for($i=0;$i-lt30;$i++){
      foreach($x in $ui::RootElement.FindAll([Windows.Automation.TreeScope]::Children,(New-Object Windows.Automation.PropertyCondition($ui::ProcessIdProperty,[int]$env:P)))){
        if($x.Current.Name -eq 'Open Movie'){$w=$x;break}
        $d=$x.FindFirst([Windows.Automation.TreeScope]::Descendants,(New-Object Windows.Automation.AndCondition((New-Object Windows.Automation.PropertyCondition($ui::NameProperty,'Open Movie')),(New-Object Windows.Automation.PropertyCondition($ui::ControlTypeProperty,[Windows.Automation.ControlType]::Window)))))
        if($d){$w=$d;break}
      }
      if($w){break}; Start-Sleep -Milliseconds 150
    }
    if(!$w){throw "Missing Open Movie dialog"}
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class HB1{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![HB1]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

function getSystemStats() {
  try {
    const out = execFileSync('powershell.exe', ['-NoProfile', '-Command', `
      $os = Get-CimInstance Win32_OperatingSystem
      $ff = @(Get-Process ffmpeg -ErrorAction SilentlyContinue)
      $ffCpu = ($ff | Measure-Object CPU -Sum).Sum
      $ffWs = ($ff | Measure-Object WorkingSet64 -Sum).Sum
      [PSCustomObject]@{
        freeMB = [math]::Round($os.FreePhysicalMemory / 1024, 0)
        ffCount = $ff.Count
        ffCpu = [math]::Round([double]$ffCpu, 2)
        ffWsMB = [math]::Round([double]$ffWs / 1MB, 1)
      } | ConvertTo-Json -Compress
    `], { encoding: 'utf8', windowsHide: true }).trim()
    return JSON.parse(out)
  } catch { return { freeMB: -1, ffCount: -1, ffCpu: -1, ffWsMB: -1 } }
}

async function installTelemetry(page) {
  return page.evaluate(async () => {
    const v = document.querySelector('video')
    if (window.__hb && window.__hb.el === v) { window.__hb.reset(); return }
    const ctx = new AudioContext(), src = ctx.createMediaElementSource(v)
    const an = ctx.createAnalyser(); an.fftSize = 512; src.connect(an)
    const g = ctx.createGain(); g.gain.value = 0; an.connect(g).connect(ctx.destination)
    await Promise.race([ctx.resume(), new Promise(r => setTimeout(r, 800))])
    const buf = new Float32Array(512)
    const m = window.__hb = {
      el: v, frames: 0, peak: 0, peakHits: 0,
      stalls: 0, stallMs: 0, stallStart: 0,
    }
    const tick = () => { m.frames++; if (v.isConnected) v.requestVideoFrameCallback(tick) }
    v.requestVideoFrameCallback(tick)
    v.addEventListener('waiting', () => { m.stalls++; if (!m.stallStart) m.stallStart = performance.now() })
    v.addEventListener('playing', () => { if (m.stallStart) { m.stallMs += performance.now() - m.stallStart; m.stallStart = 0 } })
    setInterval(() => {
      if (!v.isConnected) return
      an.getFloatTimeDomainData(buf)
      let p = 0
      for (const x of buf) if (Math.abs(x) > p) p = Math.abs(x)
      if (p > m.peak) m.peak = p
      if (p > 0.005) m.peakHits++
    }, 50)
    m.reset = () => { m.frames = 0; m.peak = 0; m.peakHits = 0; m.stalls = 0; m.stallMs = 0; m.stallStart = 0 }
    m.read = () => {
      const liveStall = m.stallStart ? performance.now() - m.stallStart : 0
      const buffered = []
      for (let i = 0; i < v.buffered.length; i++) buffered.push([Number(v.buffered.start(i).toFixed(2)), Number(v.buffered.end(i).toFixed(2))])
      const spans = Array.from(document.querySelectorAll('.seek-buffered-range')).map(s => [Number(s.dataset.start), Number(s.dataset.end)])
      return {
        frames: m.frames,
        peak: Number(m.peak.toFixed(4)),
        peakHits: m.peakHits,
        stalls: m.stalls,
        stallMs: Math.round(m.stallMs + liveStall),
        cur: Number(v.currentTime.toFixed(2)),
        paused: v.paused,
        clk: document.querySelector('.dock-time')?.textContent || '',
        buffered,
        spans,
      }
    }
  })
}

function parseClock(clk) {
  const lhs = (clk || '').split('/')[0].trim()
  const parts = lhs.split(':').map(Number)
  if (parts.some(Number.isNaN)) return NaN
  if (parts.length === 3) return parts[0] * 3600 + parts[1] * 60 + parts[2]
  if (parts.length === 2) return parts[0] * 60 + parts[1]
  return parts[0] || 0
}

async function runScenario({ label, file, limitMiB, viewers, playSeconds, debugPort, lateJoinSec = 0, slowIdx = -1, pauseTest = false }) {
  const browsers = []
  const mediaErrors = []
  const pageErrors = []
  const appData = fs.mkdtempSync(path.join(process.env.TEMP, `vs-hb-${label}-`))
  const env = { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg'), LOCALAPPDATA: appData, APPDATA: appData }
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', String(debugPort)], { env })
  const bytesRx = new Map()
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) { try { native = await chromium.connectOverCDP(`http://127.0.0.1:${debugPort}`) } catch { await wait(250) } }
    assert(native, 'WebView2 did not start')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.on('pageerror', e => pageErrors.push(`host:${e.message}`))
    host.on('response', async r => {
      if (r.url().includes('/compat/') || r.url().includes('/movie/')) {
        if (r.status() >= 400) mediaErrors.push({ who: 'host', status: r.status(), url: r.url().split('?')[0] })
        const cl = Number(r.headers()['content-length'] || 0)
        bytesRx.set('host', (bytesRx.get('host') || 0) + cl)
      }
    })
    await host.getByPlaceholder('Enter your name').fill('HostHB')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const port = new URL(host.url()).port
    const url = `http://localhost:${port}/#join=${code}`

    // Configure cache limit before opening movie.
    if (limitMiB) {
      await host.getByRole('button', { name: /Settings/ }).last().click()
      await host.getByLabel('Compatibility cache limit').selectOption(String(limitMiB))
      await host.getByText(`Limit saved (${limitMiB} MiB).`).waitFor({ timeout: 5000 })
      await host.getByRole('button', { name: 'Close settings' }).click()
    }

    const chrome = await chromium.launch({ channel: 'chrome', headless: true, args: ['--autoplay-policy=no-user-gesture-required'] })
    browsers.push(chrome)

    const guestPages = []
    const joinGuest = async (idx) => {
      const name = `G${idx + 1}`
      const ctx = await chrome.newContext()
      const p = await ctx.newPage()
      p.on('pageerror', e => pageErrors.push(`${name}:${e.message}`))
      p.on('response', r => {
        if (r.url().includes('/compat/') || r.url().includes('/movie/')) {
          if (r.status() >= 400) mediaErrors.push({ who: name, status: r.status(), url: r.url().split('?')[0] })
          const cl = Number(r.headers()['content-length'] || 0)
          bytesRx.set(name, (bytesRx.get(name) || 0) + cl)
        }
      })
      if (idx === slowIdx) {
        const cdp = await ctx.newCDPSession(p)
        await cdp.send('Network.emulateNetworkConditions', {
          offline: false,
          latency: 220,
          downloadThroughput: 1.8 * 1024 * 1024, // ~14 Mbps throttled viewer
          uploadThroughput: 512 * 1024,
        })
      }
      await p.goto(url)
      await p.getByPlaceholder('Enter your name').fill(name)
      await btn(p, 'Join room').click()
      await btn(p, 'Deafen').waitFor({ timeout: 8000 })
      guestPages.push({ name, page: p })
      return p
    }

    const initialCount = lateJoinSec > 0 ? Math.max(0, viewers - 1) : viewers
    for (let i = 0; i < initialCount; i++) await joinGuest(i)

    // Open movie on host
    const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
    await btn(host, 'Open Movie').click()
    await wait(350)
    selectFile(app.pid, path.join(stressDir, file))
    const openRes = await req
    assert(openRes.status() === 200 || openRes.status() === 204, `open failed: ${openRes.status()}`)

    const activeViewers = [{ name: 'host', page: host }, ...guestPages]
    for (const v of activeViewers) {
      await v.page.waitForFunction(() => { const x = document.querySelector('video'); return x && x.readyState >= 2 && x.videoWidth > 0 }, null, { timeout: 25000 })
      await installTelemetry(v.page)
    }

    await btn(host, 'Play').click()
    const t0 = Date.now()
    let peakCacheBytes = 0
    let maxTurnovers = 0
    let maxFFCount = 0
    let maxFFWsMB = 0
    let minFreeMB = Infinity
    let maxSyncSpreadMs = 0
    const statesSeen = new Set()
    let lateJoined = false
    let pauseDone = false

    const endAt = t0 + playSeconds * 1000
    while (Date.now() < endAt) {
      await wait(2500)
      const elapsed = (Date.now() - t0) / 1000
      if (lateJoinSec > 0 && !lateJoined && elapsed >= lateJoinSec) {
        lateJoined = true
        const lp = await joinGuest(viewers - 1)
        await lp.waitForFunction(() => { const x = document.querySelector('video'); return x && x.readyState >= 2 && x.videoWidth > 0 }, null, { timeout: 25000 })
        await installTelemetry(lp)
        activeViewers.push({ name: `G${viewers}`, page: lp })
      }
      if (pauseTest && !pauseDone && elapsed >= 18) {
        pauseDone = true
        await btn(host, 'Pause').click()
        await wait(10000)
        const ps = getSystemStats()
        const pc = await host.evaluate(() => ({
          btns: Array.from(document.querySelectorAll('.movie-controls button')).map(b => b.getAttribute('aria-label') || b.textContent?.trim()),
          status: document.querySelector('.movie-meta-line')?.textContent?.trim(),
          alert: document.querySelector('[role=alert]')?.textContent?.trim() || null,
          paused: document.querySelector('video')?.paused,
          errCount: document.querySelectorAll('.movie-problem').length,
        }))
        console.log(`  [${label}] PAUSED_10S ffCount=${ps.ffCount} freeMB=${ps.freeMB} dom=${JSON.stringify(pc)}`)
        if (pc.paused === false) await btn(host, 'Pause').click()
        await btn(host, 'Play').click()
        await wait(2000)
      }
      const sys = getSystemStats()
      if (sys.ffCount > maxFFCount) maxFFCount = sys.ffCount
      if (sys.ffWsMB > maxFFWsMB) maxFFWsMB = sys.ffWsMB
      if (sys.freeMB > 0 && sys.freeMB < minFreeMB) minFreeMB = sys.freeMB

      const cache = await host.evaluate(() => fetch('/api/cache').then(r => r.json()).catch(() => null))
      if (cache) {
        if (cache.usedBytes > peakCacheBytes) peakCacheBytes = cache.usedBytes
        if ((cache.turnovers || 0) > maxTurnovers) maxTurnovers = cache.turnovers
        if (cache.workerState) statesSeen.add(cache.workerState)
      }
      // Compute live sync spread across active viewers using displayed clock
      const clocks = []
      for (const v of activeViewers) {
        const clk = await v.page.evaluate(() => document.querySelector('.dock-time')?.textContent || '')
        const sec = parseClock(clk)
        if (Number.isFinite(sec)) clocks.push(sec)
      }
      if (clocks.length >= 2) {
        const spreadMs = Math.round((Math.max(...clocks) - Math.min(...clocks)) * 1000)
        if (spreadMs > maxSyncSpreadMs) maxSyncSpreadMs = spreadMs
      }
    }

    const viewerResults = []
    for (const v of activeViewers) {
      const m = await v.page.evaluate(() => window.__hb.read())
      const rxMB = Number(((bytesRx.get(v.name) || 0) / (1024 * 1024)).toFixed(2))
      viewerResults.push({ name: v.name, rxMB, ...m })
    }

    // End room & check cleanup
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').dispatchEvent('click')
    await wait(1500)
    const afterEnd = getSystemStats()

    const totalWall = ((Date.now() - t0) / 1000).toFixed(1)
    const totalRxMB = Array.from(bytesRx.values()).reduce((a, b) => a + b, 0) / (1024 * 1024)
    const summary = {
      label, file, limitMiB: limitMiB || 'default', viewers, elapsedSec: Number(totalWall),
      peakCacheMiB: Number((peakCacheBytes / (1024 * 1024)).toFixed(2)),
      maxTurnovers,
      statesSeen: Array.from(statesSeen),
      maxFFCount, maxFFWsMB, minFreeRAM_MB: minFreeMB === Infinity ? -1 : minFreeMB,
      afterEndFFCount: afterEnd.ffCount,
      hostTotalRxMB: Number(totalRxMB.toFixed(2)),
      estHostEgressMbps: Number(((totalRxMB * 8) / Number(totalWall)).toFixed(2)),
      maxClockSpreadMs: maxSyncSpreadMs,
      mediaErrors, pageErrors,
      viewers: viewerResults,
    }
    console.log('SCENARIO_RESULT:', JSON.stringify(summary))
    return summary
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    app.kill()
    await wait(700)
    try { execFileSync('taskkill', ['/F', '/IM', 'ffmpeg.exe'], { stdio: 'ignore' }) } catch {}
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

async function main() {
  const mode = process.argv[2] || 'all'
  const runs = []
  if (mode === 'all' || mode === 'direct') {
    runs.push(await runScenario({ label: 'direct-20m-2v', file: 'p2_20m_direct.mp4', limitMiB: 512, viewers: 2, playSeconds: 25, debugPort: 19660 }))
  }
  if (mode === 'all' || mode === 'heavy45') {
    runs.push(await runScenario({ label: 'hls-45m-256MiB-3v', file: 'p3_45m.mkv', limitMiB: 256, viewers: 3, playSeconds: 65, debugPort: 19661 }))
    runs.push(await runScenario({ label: 'hls-45m-512MiB-3v', file: 'p3_45m.mkv', limitMiB: 512, viewers: 3, playSeconds: 65, debugPort: 19662 }))
  }
  if (mode === 'extreme1024') {
    runs.push(await runScenario({ label: 'hls-75m-1024MiB-1v', file: 'p4_75m.mkv', limitMiB: 1024, viewers: 1, playSeconds: 50, debugPort: 19665 }))
  }
  if (false) {
    runs.push(await runScenario({ label: 'hls-75m-256MiB-1v', file: 'p4_75m.mkv', limitMiB: 256, viewers: 1, playSeconds: 50, debugPort: 19663 }))
    runs.push(await runScenario({ label: 'hls-75m-512MiB-1v', file: 'p4_75m.mkv', limitMiB: 512, viewers: 1, playSeconds: 50, debugPort: 19664 }))
    runs.push(await runScenario({ label: 'hls-75m-1024MiB-1v', file: 'p4_75m.mkv', limitMiB: 1024, viewers: 1, playSeconds: 50, debugPort: 19665 }))
  }
  if (mode === 'all' || mode === 'mixed') {
    runs.push(await runScenario({ label: 'hls-22m-mixed-3v', file: 'p2_22m.mkv', limitMiB: 512, viewers: 3, playSeconds: 50, debugPort: 19666, lateJoinSec: 10, slowIdx: 1, pauseTest: true }))
  }
  console.log(`BROWSER_STRESS_DONE mode=${mode} count=${runs.length}`)
}

main().catch(err => { console.error(err); process.exit(1) })
