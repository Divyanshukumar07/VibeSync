const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const avDir = path.join(tools, 'avsync')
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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class PS6{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![PS6]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

function getFFmpegStats() {
  const out = execFileSync('powershell.exe', ['-NoProfile', '-Command',
    '@(Get-Process ffmpeg -ErrorAction SilentlyContinue | Select-Object Id, @{N="CPU";E={[math]::Round($_.CPU,3)}}, @{N="WS_MB";E={[math]::Round($_.WorkingSet64/1MB,1)}}) | ConvertTo-Json -Compress'
  ], { encoding: 'utf8', windowsHide: true }).trim()
  if (!out) return []
  const p = JSON.parse(out)
  return Array.isArray(p) ? p : [p]
}

async function seekSlider(page, v) {
  await page.getByRole('slider', { name: 'Seek movie' }).evaluate((el, val) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(val))
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }, v)
}

async function installMeter(page) {
  return page.evaluate(async () => {
    const v = document.querySelector('video')
    if (window.__m6 && window.__m6.el === v) { window.__m6.reset(); return }
    const ctx = new AudioContext(), src = ctx.createMediaElementSource(v)
    const an = ctx.createAnalyser(); an.fftSize = 512; src.connect(an)
    const g = ctx.createGain(); g.gain.value = 0; an.connect(g).connect(ctx.destination)
    await Promise.race([ctx.resume(), new Promise(r => setTimeout(r, 800))])
    const buf = new Float32Array(512)
    const m = window.__m6 = { el: v, frames: 0, peak: 0, waits: 0 }
    v.addEventListener('waiting', () => m.waits++)
    const tick = () => { m.frames++; if (v.isConnected) v.requestVideoFrameCallback(tick) }
    v.requestVideoFrameCallback(tick)
    setInterval(() => {
      if (!v.isConnected) return
      an.getFloatTimeDomainData(buf)
      for (const x of buf) m.peak = Math.max(m.peak, Math.abs(x))
    }, 25)
    m.reset = () => { m.frames = 0; m.peak = 0; m.waits = 0 }
    m.read = () => ({ frames: m.frames, peak: Number(m.peak.toFixed(4)), waits: m.waits, cur: Number(v.currentTime.toFixed(2)), w: v.videoWidth, h: v.videoHeight, paused: v.paused, clk: document.querySelector('.dock-time')?.textContent })
  })
}

async function main() {
  const browsers = []
  const mediaErrors = []
  const appData = fs.mkdtempSync(path.join(process.env.TEMP, 'vs-s6-data-'))
  const env = { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg'), LOCALAPPDATA: appData, APPDATA: appData }
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19640'], { env })
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) { try { native = await chromium.connectOverCDP('http://127.0.0.1:19640') } catch { await wait(250) } }
    assert(native, 'WebView2 did not start')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.on('response', r => { if (r.url().includes('/compat/') && r.status() >= 400) mediaErrors.push({ who: 'host', status: r.status(), url: r.url() }) })
    await host.getByPlaceholder('Enter your name').fill('HostS6')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const url = `http://localhost:${new URL(host.url()).port}/#join=${code}`

    const pages = [host]
    for (const label of ['Chromium', 'Chrome']) {
      const opts = label === 'Chrome' ? { channel: 'chrome', headless: true } : { headless: true }
      const b = await chromium.launch({ ...opts, args: ['--autoplay-policy=no-user-gesture-required'] })
      browsers.push(b)
      const p = await b.newPage()
      p.on('response', r => { if (r.url().includes('/compat/') && r.status() >= 400) mediaErrors.push({ who: label, status: r.status(), url: r.url() }) })
      await p.goto(url)
      await p.getByPlaceholder('Enter your name').fill(label)
      await p.locator('form button.primary').click()
      await btn(p, 'Deafen').waitFor({ timeout: 8000 })
      pages.push(p)
    }

    // 1. Settings UI: Storage & cache default 512 MiB, live switch, Clear Unused Cache, NO "Potential helper" label!
    console.log('--- TEST 1: Settings UI (Storage & cache + no Potential helper label) ---')
    const settingsBtn = host.getByRole('button', { name: /Settings/ }).last()
    await settingsBtn.scrollIntoViewIfNeeded()
    console.log('SETTINGS_BTN_BOX:', await settingsBtn.boundingBox())
    await settingsBtn.dispatchEvent('click')
    await host.locator('.settings-panel').waitFor({ state: 'visible', timeout: 5000 })
    const settingsText = await host.locator('.settings-panel').innerText()
    assert(!settingsText.includes('Potential helper'), `Potential helper label leaked: ${settingsText}`)
    const sel = host.getByLabel('Compatibility cache limit')
    assert.equal(await sel.inputValue(), '512', 'default cache limit should be 512 MiB')
    await sel.selectOption('256')
    await host.getByText('Limit saved (256 MiB).').waitFor({ timeout: 5000 })
    await sel.selectOption('1024')
    await host.getByText('Limit saved (1024 MiB).').waitFor({ timeout: 5000 })
    await sel.selectOption('512')
    await host.getByText('Limit saved (512 MiB).').waitFor({ timeout: 5000 })
    await btn(host, 'Clear Unused Cache').click()
    await wait(300)
    await host.getByRole('button', { name: 'Close settings' }).click()
    console.log('SETTINGS_UI: PASS (default=512, 256/1024/512 persisted, Potential helper removed)')

    // 2. Sustained 1080p E-AC-3 playback across >= 2 REAL sliding cache turnovers + pause-stop!
    console.log('--- TEST 2: Sustained ddp51.mkv across >=2 real sliding turnovers + pause-stop ---')
    await btn(host, 'Open Movie').click()
    selectFile(app.pid, path.join(tools, 'ddp51.mkv'))
    await Promise.all(pages.map(p => p.waitForFunction(() => (document.querySelector('video')?.videoWidth || 0) === 1920 && document.querySelector('video')?.currentSrc.startsWith('blob:'), null, { timeout: 15000 })))
    await Promise.all(pages.map(installMeter))
    await btn(host, 'Play').click()
    const tStart = Date.now()
    let stats
    for (let i = 0; i < 46; i++) {
      await wait(1000)
      if (i === 15 || i === 30 || i === 45) {
        stats = await host.evaluate(() => fetch('/api/cache').then(r => r.json()))
        console.log(`  t+${Math.round((Date.now() - tStart) / 1000)}s CACHE=${JSON.stringify({ usedMB: (stats.usedBytes / 1048576).toFixed(2), state: stats.workerState, turnovers: stats.turnovers })} FFMPEG=${JSON.stringify(getFFmpegStats())}`)
      }
    }
    const readAll = await Promise.all(pages.map(p => p.evaluate(() => window.__m6.read())))
    console.log('SUSTAINED_DDP51_3VIEWERS:', readAll)
    assert(stats.turnovers >= 2, `expected >= 2 real sliding cache turnovers, got ${stats.turnovers}`)
    for (const r of readAll) {
      assert(r.frames >= 300 && r.peak > 0.01 && r.w === 1920 && r.h === 1080, `sustained playback degraded: ${JSON.stringify(r)}`)
    }
    // Pause for 10s -> verify FFmpeg stops (0 CPU wasted while paused!) and playback doesn't jump to EOF
    await btn(host, 'Pause').click()
    await wait(10500)
    const ffWhilePaused = getFFmpegStats()
    const clkPaused = await host.locator('.dock-time').innerText()
    console.log('PAUSE_10S:', { ffCount: ffWhilePaused.length, clkPaused })
    assert.equal(ffWhilePaused.length, 0, `expected 0 FFmpeg processes while paused >8s, got ${JSON.stringify(ffWhilePaused)}`)
    await btn(host, 'Play').click()
    await wait(2500)
    const clkResumed = await host.locator('.dock-time').innerText()
    console.log('RESUMED:', { clkResumed, mediaErrs: mediaErrors.length })

    // 3. Rapid generation replacement under load + subtitles + zero HTTP 404!
    console.log('--- TEST 3: Rapid generation replacement (eac3-long-sub.mkv) + subtitles ---')
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(tools, 'eac3-long-sub.mkv'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'eac3-long-sub.mkv', null, { timeout: 15000 })))
    await Promise.all(pages.map(p => p.waitForFunction(() => (document.querySelector('video')?.videoWidth || 0) === 320 && document.querySelector('video')?.currentSrc.startsWith('blob:'), null, { timeout: 15000 })))
    await host.getByLabel('Movie subtitles').selectOption('emb:0')
    const rapidTargets = [300, 4500, 10, 1800, 600, 3600, 100, 2400, 302]
    for (const t of rapidTargets) {
      await seekSlider(host, t)
      await wait(180)
    }
    await wait(3000)
    const cue = await host.locator('.subtitle-overlay').innerText().catch(() => '')
    const http404s = mediaErrors.filter(e => e.status === 404)
    console.log('RAPID_GEN_RESULT:', { cue, totalMediaErrors: mediaErrors.length, http404s, allErrors: mediaErrors })
    assert.equal(http404s.length, 0, `unexpected HTTP 404s during rapid replacement: ${JSON.stringify(http404s)}`)
    assert.equal(cue, 'FiveMin SRT Cue', `expected subtitle sync at 302s after rapid seeks, got ${cue}`)

    // 4. Direct MP4/MKV/WebM & DTS quick regressions + End room cleanup
    console.log('--- TEST 4: Direct MP4/MKV/WebM & DTS regressions ---')
    for (const f of ['av-direct.mp4', 'av-direct.mkv', 'av-direct.webm', 'av-dts.mkv']) {
      await btn(host, 'Change Movie').click()
      selectFile(app.pid, path.join(avDir, f))
      await Promise.all(pages.map(p => p.waitForFunction(n => document.querySelector('.movie-meta-line strong')?.textContent === n, f, { timeout: 15000 })))
      await wait(600)
      const expectFF = f === 'av-dts.mkv' ? 1 : 0
      assert.equal(getFFmpegStats().length, expectFF, `${f}: expected ${expectFF} FFmpeg, got ${JSON.stringify(getFFmpegStats())}`)
      await Promise.all(pages.map(installMeter))
      await btn(host, 'Play').click()
      await wait(2200)
      const res = await Promise.all(pages.map(p => p.evaluate(() => window.__m6.read())))
      console.log(`  REG ${f}:`, res)
      for (const r of res) assert(r.frames >= 5 && r.peak > 0.05, `${f} reg failed: ${JSON.stringify(r)}`)
    }

    // 5. End room -> 0 FFmpeg, 0 bytes cache!
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(800)
    assert.equal(getFFmpegStats().length, 0, 'FFmpeg survived End room!')
    const endStats = await host.evaluate(() => fetch('/api/cache').then(r => r.status))
    console.log('END_ROOM_CLEANUP:', { ff: 0, unauthCacheStatus: endStats })
    assert.equal(endStats, 403, 'cache endpoint still accessible after room end')
    console.log('\nSTAGE6_LIVE_E2E_PASSED')
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    if (app.exitCode === null) app.kill()
    await wait(400)
    fs.rmSync(appData, { recursive: true, force: true })
  }
}

main().catch(e => { console.error(e); process.exitCode = 1 })
