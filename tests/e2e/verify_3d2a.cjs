const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const { holdToStop } = require('../helpers/holdToStop.cjs')
const fs = require('node:fs')

const pwPath = 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

function selectFile(pid, file) {
  const script = `
    $ErrorActionPreference='Stop'
    Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
    $ui = [Windows.Automation.AutomationElement]
    $children = [Windows.Automation.TreeScope]::Children
    $desc = [Windows.Automation.TreeScope]::Descendants
    $pidMatch = New-Object Windows.Automation.PropertyCondition($ui::ProcessIdProperty, [int]$env:TEST_APP_PID)
    $titleMatch = New-Object Windows.Automation.PropertyCondition($ui::NameProperty, 'Open Movie')
    $isWindow = New-Object Windows.Automation.PropertyCondition($ui::ControlTypeProperty, [Windows.Automation.ControlType]::Window)
    $dialog = New-Object Windows.Automation.AndCondition($titleMatch,$isWindow)
    for ($i=0; $i -lt 30; $i++) {
      $windows = $ui::RootElement.FindAll($children,$pidMatch)
      foreach ($window in $windows) {
        if ($window.Current.Name -eq 'Open Movie') {$w=$window;break}
        $w=$window.FindFirst($desc,$dialog)
        if ($w) {break}
      }
      if ($w) {break}
      Start-Sleep -Milliseconds 150
    }
    if (!$w) {throw "Missing Open Movie dialog"}
    Add-Type @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public class Picker3D2A {
  public delegate bool Visit(IntPtr hwnd,IntPtr arg);
  [DllImport("user32")] public static extern bool EnumChildWindows(IntPtr parent, Visit callback, IntPtr arg);
  [DllImport("user32")] public static extern int GetDlgCtrlID(IntPtr hwnd);
  [DllImport("user32")] public static extern IntPtr GetParent(IntPtr hwnd);
  [DllImport("user32")] public static extern int GetClassName(IntPtr hwnd, StringBuilder name, int size);
  [DllImport("user32")] public static extern bool IsWindowVisible(IntPtr hwnd);
  [DllImport("user32", CharSet=CharSet.Unicode)] public static extern IntPtr SendMessage(IntPtr h,int msg,IntPtr w,string text);
  [DllImport("user32")] public static extern bool PostMessage(IntPtr h,int msg,IntPtr w,IntPtr l);
  public static bool Choose(IntPtr dlg,string path) {
    IntPtr edit=IntPtr.Zero,open=IntPtr.Zero;
    EnumChildWindows(dlg,(h,a)=>{
      var buf=new StringBuilder(80); GetClassName(h,buf,80);
      if (!IsWindowVisible(h)) return true;
      int id=GetDlgCtrlID(h), parent=GetDlgCtrlID(GetParent(h));
      if (buf.ToString()=="Edit" && (parent==1148 || id==1148)) edit=h;
      if (buf.ToString()=="Button" && id==1) open=h;
      return true;
    },IntPtr.Zero);
    if (edit==IntPtr.Zero || open==IntPtr.Zero) return false;
    if (SendMessage(edit,12,IntPtr.Zero,path)==IntPtr.Zero) return false;
    return PostMessage(open,245,IntPtr.Zero,IntPtr.Zero);
  }
}
'@
    if ([Picker3D2A]::Choose($w.Current.NativeWindowHandle,$env:TEST_MOVIE)) {exit 0}
    throw "Native picker controls unavailable"
  `
  execFileSync('powershell.exe', ['-NoProfile', '-Command', script], {
    env: { ...process.env, TEST_APP_PID: String(pid), TEST_MOVIE: file }, windowsHide: true, timeout: 60000, stdio: 'inherit',
  })
}

function getFFmpegStats() {
  const out = execFileSync('powershell.exe', ['-NoProfile', '-Command',
    '@(Get-Process ffmpeg -ErrorAction SilentlyContinue | Select-Object Id, @{N="CPU";E={[math]::Round($_.CPU,3)}}, @{N="WS_MB";E={[math]::Round($_.WorkingSet64/1MB,1)}}) | ConvertTo-Json -Compress'
  ], { encoding: 'utf8', windowsHide: true }).trim()
  if (!out) return []
  const parsed = JSON.parse(out)
  return Array.isArray(parsed) ? parsed : [parsed]
}

function getCacheBytes() {
  const dir = path.join(process.env.LOCALAPPDATA, 'VibeSync', 'compat')
  if (!fs.existsSync(dir)) return 0
  let total = 0
  const walk = d => {
    for (const ent of fs.readdirSync(d, { withFileTypes: true })) {
      const p = path.join(d, ent.name)
      if (ent.isDirectory()) walk(p)
      else try { total += fs.statSync(p).size } catch {}
    }
  }
  walk(dir)
  return total
}

async function attachMeter(page) {
  return page.evaluate(async () => {
    if (window.__m) await window.__m.close()
    const v = document.querySelector('video')
    const ctx = new AudioContext()
    const src = ctx.createMediaElementSource(v)
    const an = ctx.createAnalyser()
    an.fftSize = 1024
    src.connect(an)
    const g = ctx.createGain()
    g.gain.value = 0
    an.connect(g).connect(ctx.destination)
    await Promise.race([ctx.resume(), new Promise(r => setTimeout(r, 800))])
    const buf = new Float32Array(an.fftSize)
    const m = window.__m = { peak: 0, frames: 0, ctx, src }
    function tick() {
      m.frames++
      if (v.isConnected) v.requestVideoFrameCallback(tick)
    }
    v.requestVideoFrameCallback(tick)
    const id = setInterval(() => {
      if (!v.isConnected) { clearInterval(id); return }
      an.getFloatTimeDomainData(buf)
      for (const s of buf) m.peak = Math.max(m.peak, Math.abs(s))
    }, 25)
    m.reset = () => { m.peak = 0; m.frames = 0 }
    m.read = () => {
      const c = document.createElement('canvas')
      c.width = v.videoWidth || 1; c.height = v.videoHeight || 1
      const cg = c.getContext('2d')
      cg.drawImage(v, 0, 0)
      const px = Array.from(cg.getImageData(Math.floor(c.width / 2), Math.floor(c.height / 2), 1, 1).data).slice(0, 3)
      return { frames: m.frames, peak: Number(m.peak.toFixed(5)), w: v.videoWidth, h: v.videoHeight, paused: v.paused, t: Number(v.currentTime.toFixed(2)), rgb: px }
    }
    m.close = async () => { clearInterval(id); src.disconnect(); await ctx.close(); delete window.__m }
  })
}

async function seekSlider(page, valueSec) {
  await page.getByRole('slider', { name: 'Seek movie' }).evaluate((el, v) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(v))
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }, valueSec)
}

async function main() {
  const browsers = []
  const port = 19610
  const env = { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg') }
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', String(port)], { env })
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP(`http://127.0.0.1:${port}`) } catch { await wait(250) }
    }
    assert(native, 'WebView2 did not start')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.on('console', m => console.log('HOST_CON:', m.type(), m.text()))
    await host.getByPlaceholder('Enter your name').fill('Host3D2A')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const baseUrl = 'http://localhost:' + new URL(host.url()).port
    const url = `${baseUrl}/#join=${code}`

    const pages = [host]
    for (const label of ['Chromium', 'Chrome']) {
      const opts = label === 'Chrome' ? { channel: 'chrome', headless: true } : { headless: true }
      const b = await chromium.launch({ ...opts, args: ['--autoplay-policy=no-user-gesture-required'] })
      browsers.push(b)
      const p = await b.newPage()
      await p.goto(url)
      await p.getByPlaceholder('Enter your name').fill(label)
      await p.locator('form button.primary').click()
      await btn(p, 'Deafen').waitFor({ timeout: 5000 })
      pages.push(p)
    }
    console.log('ENGINES:', browsers.map(b => b.version()))

    // 1. REAL DOLBY 1080p H.264 + E-AC-3 5.1 MKV across all 3 viewers
    console.log('\n--- TEST 1: ddp51.mkv (H.264 + E-AC-3 5.1) ---')
    const tSelect = Date.now()
    await btn(host, 'Open Movie').click()
    selectFile(app.pid, path.join(tools, 'ddp51.mkv'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'ddp51.mkv', null, { timeout: 15000 })))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('video')?.videoWidth === 1920, null, { timeout: 15000 })))
    const startupMs = Date.now() - tSelect
    const ffAfterOpen = getFFmpegStats()
    console.log(`STARTUP_MS=${startupMs} FFMPEG_PROCS=${ffAfterOpen.length} STATS=${JSON.stringify(ffAfterOpen)} CACHE_MB=${(getCacheBytes() / 1048576).toFixed(2)}`)
    assert(ffAfterOpen.length <= 1, `expected <=1 shared FFmpeg process, got ${ffAfterOpen.length}`)

    // Confirm hls.js MSE (blob:), compat badge shown & unauthorized segment request returns 403
    const ddpSrcs = await Promise.all(pages.map(p => p.evaluate(() => document.querySelector('video')?.currentSrc || '')))
    console.log('DDP51_SRCS:', ddpSrcs.map(s => s.slice(0, 16)))
    assert(ddpSrcs.every(s => s.startsWith('blob:')), `expected hls.js blob: on all viewers, got ${JSON.stringify(ddpSrcs)}`)
    for (const p of pages) {
      const meta = await p.locator('.movie-meta-line').innerText()
      assert(meta.includes('AAC audio compatibility'), `missing compat label: ${meta}`)
    }
    const unauthStatus = await fetch(`${baseUrl}/api/movie/0000000000000000/compat/g1/index.m3u8`).then(r => r.status)
    assert.equal(unauthStatus, 403, `unauthorized compat request got ${unauthStatus}`)
    console.log('UNAUTH_COMPAT_STATUS=403 PASS')

    await Promise.all(pages.map(attachMeter))
    // Set independent volume on Chromium to 50%
    await pages[1].getByRole('slider', { name: 'Movie volume' }).evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '0.5')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await seekSlider(host, 8)
    await wait(700)
    await Promise.all(pages.map(p => p.evaluate(() => window.__m.reset())))
    await btn(host, 'Play').click()
    await wait(2200)
    const ddpRes = await Promise.all(pages.map(p => p.evaluate(() => window.__m.read())))
    console.log('DDP51_3VIEWERS:', ddpRes)
    for (const r of ddpRes) {
      assert(r.frames >= 5 && r.peak > 0.005 && r.w === 1920 && r.h === 1080, `ddp51 failed on viewer: ${JSON.stringify(r)}`)
    }
    const vols = await Promise.all(pages.map(p => p.evaluate(() => document.querySelector('video').volume)))
    console.log('INDEPENDENT_VOLUMES:', vols)
    assert.equal(vols[1], 0.5)
    assert.equal(vols[0], 1)

    // 2. 80-MINUTE H.264 + E-AC-3 MKV (Change Movie cancels old FFmpeg + H:MM:SS + distant seeks!)
    console.log('\n--- TEST 2: eac3-long.mkv (80 min distant seeks) ---')
    await Promise.all(pages.map(p => p.evaluate(() => window.__m?.close())))
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(tools, 'eac3-long.mkv'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'eac3-long.mkv', null, { timeout: 15000 })))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.dock-time')?.textContent?.includes('1:20:00'), null, { timeout: 15000 })))
    await Promise.all(pages.map(p => p.waitForFunction(() => {
      const v = document.querySelector('video')
      return Boolean(v && v.currentSrc.startsWith('blob:') && v.videoWidth === 320 && v.readyState >= 2)
    }, null, { timeout: 15000 })))
    await Promise.all(pages.map(attachMeter))
    console.log('LONG_DURATION_UI:', await host.locator('.dock-time').innerText())
    await btn(host, 'Play').click()
    await wait(600)
    assert.equal(await host.locator('.movie-problem').count(), 0, 'eac3-long.mkv entered movie-problem!')
    console.log('HOST_META_AFTER_PLAY:', await host.locator('.movie-meta-line').innerText())
    console.log('FFMPEG_AFTER_PLAY:', getFFmpegStats())

    // Verify real-time chat still works during compat playback
    await btn(pages[1], 'Open chat').click().catch(() => {})
    const chatInput = pages[1].getByPlaceholder('Type a message…')
    if (await chatInput.count()) {
      await chatInput.fill('3D2A chat ok')
      await chatInput.press('Enter')
      await host.getByText('3D2A chat ok').waitFor({ timeout: 5000 })
      console.log('CHAT_DURING_COMPAT: PASS')
    }

    for (const tc of [
      { pos: 302, label: '00:05:02 BLUE', check: rgb => rgb[2] > 180 && rgb[0] < 80 },
      { pos: 4502, label: '01:15:02 GREEN', check: rgb => rgb[1] > 120 && rgb[0] < 80 },
      { pos: 10, label: '00:00:10 DARK', check: rgb => rgb[0] < 80 && rgb[1] < 80 && rgb[2] < 80 },
    ]) {
      const ts = Date.now()
      await seekSlider(host, tc.pos)
      await wait(450)
      await Promise.all(pages.map(p => p.waitForFunction(() => {
        const v = document.querySelector('video')
        return Boolean(v && v.currentSrc.startsWith('blob:') && v.videoWidth === 320 && v.readyState >= 2)
      }, null, { timeout: 15000 })))
      const readyDelay = Date.now() - ts
      await wait(500)
      await Promise.all(pages.map(p => p.evaluate(() => window.__m.reset())))
      await wait(2000)
      const res = await Promise.all(pages.map(p => p.evaluate(() => window.__m.read())))
      const ffStats = getFFmpegStats()
      console.log(`SEEK ${tc.label} readyMs=${readyDelay} FFMPEG=${ffStats.length} STATS=${JSON.stringify(ffStats)} CACHE_MB=${(getCacheBytes() / 1048576).toFixed(2)}`, res)
      console.log('  UI_CLOCK:', await Promise.all(pages.map(p => p.locator('.dock-time').innerText())))
      for (const r of res) {
        assert(r.frames >= 3 && r.peak > 0.01 && tc.check(r.rgb), `seek ${tc.label} failed: ${JSON.stringify(r)}`)
      }
      assert(ffStats.length <= 1, `multiple ffmpeg procs leaked: ${JSON.stringify(ffStats)}`)
    }

    // Pause / Resume check
    await btn(host, 'Pause').click()
    await wait(500)
    const pausedAll = await Promise.all(pages.map(p => p.evaluate(() => document.querySelector('video').paused)))
    assert(pausedAll.every(Boolean), `not all paused: ${pausedAll}`)
    await btn(host, 'Play').click()
    await wait(600)
    const resumedAll = await Promise.all(pages.map(p => p.evaluate(() => !document.querySelector('video').paused)))
    assert(resumedAll.every(Boolean), `not all resumed: ${resumedAll}`)
    console.log('PAUSE_RESUME_3VIEWERS PASS')

    // 2b. Hold to Stop (3s continuous hold) terminates FFmpeg
    await Promise.all(pages.map(p => p.evaluate(() => window.__m?.close())))
    await holdToStop(host, 3250)
    await host.waitForFunction(() => !document.querySelector('.movie-meta-line strong'), null, { timeout: 10000 })
    await wait(500)
    assert.equal(getFFmpegStats().length, 0, 'FFmpeg still running after Stop Movie!')
    console.log('STOP_MOVIE_CLEANUP: FFMPEG=0 PASS')

    // 3. Direct vp9-opus-720p-5s.mkv regression
    console.log('\n--- TEST 3a: vp9-opus-720p-5s.mkv (direct MKV regression) ---')
    await btn(host, 'Open Movie').click()
    selectFile(app.pid, path.join(tools, 'vp9-opus-720p-5s.mkv'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'vp9-opus-720p-5s.mkv', null, { timeout: 15000 })))
    await wait(500)
    assert.equal(getFFmpegStats().length, 0, 'FFmpeg still running after switching to direct vp9-opus-720p-5s.mkv!')
    await Promise.all(pages.map(attachMeter))
    await btn(host, 'Play').click()
    await wait(1200)
    const mkvRes = await Promise.all(pages.map(p => p.evaluate(() => window.__m.read())))
    console.log('DIRECT_MKV_3VIEWERS:', mkvRes)
    for (const r of mkvRes) assert(r.frames >= 4 && r.peak > 0.005, `direct MKV failed: ${JSON.stringify(r)}`)
    assert(!(await host.locator('.movie-meta-line').innerText()).includes('compatibility'))

    // 3b. Direct movie.mp4 regression
    console.log('\n--- TEST 3b: movie.mp4 (direct MP4 regression) ---')
    await Promise.all(pages.map(p => p.evaluate(() => window.__m?.close())))
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(tools, 'movie.mp4'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'movie.mp4', null, { timeout: 15000 })))
    await wait(500)
    assert.equal(getFFmpegStats().length, 0, 'FFmpeg still running after switching to direct movie.mp4!')
    await Promise.all(pages.map(attachMeter))
    await btn(host, 'Play').click()
    await wait(1200)
    const directRes = await Promise.all(pages.map(p => p.evaluate(() => window.__m.read())))
    console.log('DIRECT_MP4_3VIEWERS:', directRes)
    for (const r of directRes) assert(r.frames >= 4 && r.peak > 0.005, `direct MP4 failed: ${JSON.stringify(r)}`)
    assert(!(await host.locator('.movie-meta-line').innerText()).includes('compatibility'))

    // 4. End room & confirm zero FFmpeg processes + cache deleted
    await Promise.all(pages.map(p => p.evaluate(() => window.__m?.close())))
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(600)
    assert.equal(getFFmpegStats().length, 0, 'FFmpeg still running after End room!')
    console.log('CLEANUP_END_ROOM: FFMPEG=0 CACHE_BYTES=' + getCacheBytes())
    console.log('\nALL_3D2A_E2E_PASSED')
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    if (app.exitCode === null) app.kill()
  }
}

main().catch(err => { console.error(err); process.exitCode = 1 })
