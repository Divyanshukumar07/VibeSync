// Representative cache-pressure test using REAL local media fixtures (.tools/stress/p2_22m.mkv
// at 22.4 Mbps / 240.3 MiB + .tools/multilang/tri_mixed.mkv) WITHOUT changing the default 512 MiB cache.
// Exercises: multi-tens-of-MiB cache growth, retired-generation eviction, segment turnovers,
// FFmpeg worker lifecycle, seeking, guest reconnect, multi-audio & subtitle switches, and 0-byte cleanup.
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class VSCP{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![VSCP]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

function sampleSys(hostPid) {
  try {
    const out = execFileSync('powershell.exe', ['-NoProfile', '-Command', `
      $hostP = Get-Process -Id ${Number(hostPid)} -ErrorAction SilentlyContinue
      $ff = @(Get-Process ffmpeg -ErrorAction SilentlyContinue)
      [PSCustomObject]@{
        hostWsMB = if ($hostP) { [math]::Round([double]$hostP.WorkingSet64 / 1MB, 1) } else { 0 }
        ffCount = $ff.Count
        ffWsMB = [math]::Round([double](($ff | Measure-Object WorkingSet64 -Sum).Sum) / 1MB, 1)
      } | ConvertTo-Json -Compress
    `], { encoding: 'utf8', windowsHide: true }).trim()
    return JSON.parse(out)
  } catch { return { hostWsMB: -1, ffCount: -1, ffWsMB: -1 } }
}

function dirBytes(p) {
  let total = 0
  try {
    for (const ent of fs.readdirSync(p, { withFileTypes: true })) {
      const full = path.join(p, ent.name)
      total += ent.isDirectory() ? dirBytes(full) : fs.statSync(full).size
    }
  } catch {}
  return total
}

async function openMovie(host, pid, file) {
  const hasChange = await host.getByRole('button', { name: 'Change Movie' }).isVisible().catch(() => false)
  const trigger = hasChange ? btn(host, 'Change Movie') : btn(host, 'Open Movie')
  const resp = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  await trigger.click()
  await wait(350)
  selectFile(pid, file)
  const r = await resp
  assert(r.status() === 200 || r.status() === 204, `Failed opening ${path.basename(file)}: ${r.status()}`)
  await host.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 30000 })
}

async function seekSlider(page, seconds, duration) {
  const slider = page.locator('input[type="range"].seek-bar, input[aria-label*="Seek" i]').first()
  if (await slider.count()) {
    await slider.fill(String(Math.min(Math.max(0, Math.round(seconds)), Math.round(duration))))
    await slider.dispatchEvent('change')
    return
  }
  await page.evaluate(s => { const v = document.querySelector('video'); if (v) v.currentTime = s }, seconds)
}

async function main() {
  const highBitrate = path.join(root, '.tools', 'stress', 'p2_22m.mkv')
  const multiLang = path.join(root, '.tools', 'multilang', 'tri_mixed.mkv')
  assert(fs.existsSync(highBitrate), `Missing ${highBitrate}`)
  assert(fs.existsSync(multiLang), `Missing ${multiLang}`)
  const appBin = path.join(root, 'bin', 'VibeSync-test.exe')
  assert(fs.existsSync(appBin), `Missing ${appBin}`)
  const tmpData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-cache-pressure-'))
  const debugPort = 19295
  const reportDir = path.join(root, 'tests', 'reports', 'endurance')
  fs.mkdirSync(reportDir, { recursive: true })
  const startedAt = new Date()

  const app = spawn(appBin, ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(root, '.tools', 'ffmpeg'), LOCALAPPDATA: tmpData, APPDATA: tmpData },
  })
  const browsers = []
  const errors = []
  const mediaFailureDetails = []
  let mediaFailures = 0
  let peakCacheBytes = 0
  let maxTurnovers = 0
  let cacheLimitMiB = 0
  let cacheLocation = ''
  let maxFFCount = 0
  let maxFFWsMB = 0
  let maxHostWsMB = 0
  const samples = []

  try {
    let native
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP(`http://127.0.0.1:${debugPort}`) } catch { await wait(250) }
    }
    assert(native, 'WebView2 did not expose CDP')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.on('pageerror', e => errors.push(`host:${e.message}`))
    host.on('response', r => {
      if ((r.url().includes('/compat/') || r.url().includes('/subtitle/')) && r.status() >= 400) {
        mediaFailures++
        mediaFailureDetails.push({ who: 'host', status: r.status(), url: r.url().split('?')[0] })
      }
    })

    await host.getByPlaceholder('Enter your name').fill('HostPressure')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const port = new URL(host.url()).port
    const guestUrl = `http://localhost:${port}/#join=${code}`

    const chrome = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })
    browsers.push(chrome)

    const joinGuest = async (name) => {
      const ctx = await chrome.newContext({ viewport: { width: 1280, height: 720 } })
      const p = await ctx.newPage()
      p.on('pageerror', e => errors.push(`${name}:${e.message}`))
      p.on('response', r => {
        if ((r.url().includes('/compat/') || r.url().includes('/subtitle/')) && r.status() >= 400) {
          mediaFailures++
          mediaFailureDetails.push({ who: name, status: r.status(), url: r.url().split('?')[0] })
        }
      })
      await p.goto(guestUrl, { waitUntil: 'domcontentloaded' })
      await p.getByPlaceholder('Enter your name').fill(name)
      await btn(p, 'Join room').click()
      await p.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 30000 })
      return { name, ctx, page: p }
    }

    const record = async (phase) => {
      const cache = await host.evaluate(() => fetch('/api/cache').then(r => r.json()).catch(() => null))
      const sys = sampleSys(app.pid)
      if (cache) {
        cacheLimitMiB = cache.cacheLimitMiB || cacheLimitMiB
        cacheLocation = cache.location || cacheLocation
        if (cache.usedBytes > peakCacheBytes) peakCacheBytes = cache.usedBytes
        if ((cache.turnovers || 0) > maxTurnovers) maxTurnovers = cache.turnovers
      }
      if (sys.ffCount > maxFFCount) maxFFCount = sys.ffCount
      if (sys.ffWsMB > maxFFWsMB) maxFFWsMB = sys.ffWsMB
      if (sys.hostWsMB > maxHostWsMB) maxHostWsMB = sys.hostWsMB
      const row = {
        phase,
        at: new Date().toISOString(),
        usedMiB: cache ? Number((cache.usedBytes / (1024 * 1024)).toFixed(2)) : -1,
        turnovers: cache?.turnovers || 0,
        workerState: cache?.workerState || '',
        ffCount: sys.ffCount,
        ffWsMB: sys.ffWsMB,
        hostWsMB: sys.hostWsMB,
      }
      samples.push(row)
      console.log(`PRESSURE [${phase}] used=${row.usedMiB}MiB turnovers=${row.turnovers} ff=${row.ffCount}/${row.ffWsMB}MB hostWs=${row.hostWsMB}MB errs=${errors.length}/${mediaFailures}`)
    }

    // Phase 1: High-bitrate 22.4 Mbps MKV (240.3 MiB, 90s) under DEFAULT 512 MiB cache with seeks & reconnect.
    await openMovie(host, app.pid, highBitrate)
    let g1 = await joinGuest('PressureG1')
    const g2 = await joinGuest('PressureG2')
    await btn(host, 'Play').click()
    for (let i = 0; i < 6; i++) {
      await wait(4000)
      await record(`hb_play_${i + 1}`)
    }

    // Trigger distant forward/backward seeks to build multiple HLS generations & force eviction/turnover.
    for (const target of [62, 18, 74, 8, 50]) {
      await seekSlider(host, target, 90)
      await wait(4500)
      await record(`hb_seek_${target}s`)
    }

    // Disconnect & reconnect G1 while high-bitrate movie is playing.
    await g1.ctx.close()
    await wait(600)
    g1 = await joinGuest('PressureG1')
    await wait(2500)
    await record('hb_after_g1_reconnect')

    // Phase 2: Switch to multi-audio + subtitle movie under same room & 512 MiB cache.
    await openMovie(host, app.pid, multiLang)
    await g1.page.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 25000 })
    await btn(host, 'Play').click()
    await wait(3000)
    await record('multi_loaded')

    // Allow host media-mode = Enable Both so guest switches personal audio & subtitles independently.
    await host.getByRole('button', { name: /Settings/ }).last().click()
    await host.getByRole('radio', { name: /Enable Both/i }).click()
    await host.waitForFunction(() => document.querySelector('input[type="radio"][value="enable-both"]')?.checked === true, null, { timeout: 5000 })
    await host.getByRole('button', { name: 'Close settings' }).click()
    await wait(800)

    const myAudio = g1.page.getByLabel('My Audio')
    if (await myAudio.count()) {
      const opts = await myAudio.locator('option').evaluateAll(list => list.map(o => o.value).filter(v => v && v !== 'default'))
      for (const opt of opts.slice(0, 2)) {
        await myAudio.selectOption(opt)
        await wait(2000)
        await record(`multi_audio_${opt}`)
      }
    }
    // Toggle subtitle track via CC button if present.
    const ccBtn = g1.page.getByRole('button', { name: /Subtitles|CC/i }).first()
    if (await ccBtn.isVisible().catch(() => false)) {
      await ccBtn.click()
      await wait(400)
      const subItem = g1.page.locator('[role="menuitemradio"], [role="option"], .subtitle-menu button').nth(1)
      if (await subItem.isVisible().catch(() => false)) {
        await subItem.click()
        await wait(2000)
        await record('multi_subtitle_selected')
      }
    }

    await g1.ctx.close()
    await g2.ctx.close()
    for (const b of browsers) await b.close().catch(() => {})
    if (process.platform === 'win32') {
      try { execFileSync('taskkill.exe', ['/PID', String(app.pid)], { windowsHide: true }) } catch {}
    } else {
      app.kill('SIGTERM')
    }
    await new Promise(resolve => { app.once('exit', resolve); setTimeout(() => { try { app.kill('SIGKILL') } catch {}; resolve() }, 5000) })
    const leftoverCacheBytes = cacheLocation ? dirBytes(cacheLocation) : 0
    const strayProcs = Number(execFileSync('powershell.exe', ['-NoProfile', '-Command', '@(Get-Process -Name vibesync-server,VibeSync,VibeSync-test,ffmpeg -ErrorAction SilentlyContinue).Count'], { encoding: 'utf8' }).trim())

    const summary = {
      startedAt: startedAt.toISOString(),
      endedAt: new Date().toISOString(),
      cacheLimitMiB,
      peakCacheBytes,
      peakCacheMiB: Number((peakCacheBytes / (1024 * 1024)).toFixed(2)),
      maxTurnovers,
      maxFFCount,
      maxFFWsMB,
      maxHostWsMB,
      leftoverCacheBytes,
      strayProcs,
      mediaFailures,
      mediaFailureDetails,
      errors,
      samples,
    }
    const jsonPath = path.join(reportDir, `cache_pressure_512mib_${startedAt.toISOString().replace(/[:.]/g, '-')}.json`)
    fs.writeFileSync(jsonPath, JSON.stringify(summary, null, 2))
    console.log('CACHE_PRESSURE_DONE', JSON.stringify({ ...summary, samples: samples.length, jsonPath }))
    assert.equal(cacheLimitMiB, 512, `Expected default 512 MiB limit, got ${cacheLimitMiB}`)
    assert(peakCacheBytes >= 20 * 1024 * 1024, `Expected >=20 MiB real cache pressure, got ${summary.peakCacheMiB} MiB`)
    assert.equal(mediaFailures, 0, `Media HTTP >=400 failures: ${mediaFailures}`)
    assert.equal(errors.length, 0, `Page errors: ${errors.join('; ')}`)
    assert.equal(leftoverCacheBytes, 0, `Leftover cache bytes: ${leftoverCacheBytes}`)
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
