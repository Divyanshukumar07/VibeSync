// Windows integration probe. Use the test desktop only. Requires the test tools
// already used by sync-test.cjs, plus the local fixtures listed in MKV.md.
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')
const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const button = (page, name) => page.getByRole('button', { name, exact: true })
const fixtures = ['vp9-opus-720p-5s.mkv', '720p-5s.mkv', 'test5.mkv', 'test1.mkv', 'movie.mp4']

function selectFile(pid, file) {
  // Scope every action to our process and the native Open Movie file-name field.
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
    for ($i=0; $i -lt 25; $i++) {
      $windows = $ui::RootElement.FindAll($children,$pidMatch)
      if ($i -eq 1) {Write-Output ('Test windows: ' + ($windows | ForEach-Object {$_.Current.Name}))}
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
public class Picker {
  public delegate bool Visit(IntPtr hwnd,IntPtr arg);
  [DllImport("user32")] public static extern bool EnumChildWindows(IntPtr parent, Visit callback, IntPtr arg);
  [DllImport("user32")] public static extern int GetDlgCtrlID(IntPtr hwnd);
  [DllImport("user32")] public static extern IntPtr GetParent(IntPtr hwnd);
  [DllImport("user32")] public static extern int GetClassName(IntPtr hwnd, StringBuilder name, int size);
  [DllImport("user32")] public static extern bool IsWindowVisible(IntPtr hwnd);
  [DllImport("user32", CharSet=CharSet.Unicode)] public static extern IntPtr SendMessage(IntPtr h,int msg,IntPtr w,string text);
  [DllImport("user32")] public static extern bool PostMessage(IntPtr h,int msg,IntPtr w,IntPtr l);
  public static bool Choose(IntPtr dlg,string path) {
    if (String.IsNullOrEmpty(path)) return PostMessage(dlg,16,IntPtr.Zero,IntPtr.Zero); // WM_CLOSE = cancel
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
    if(SendMessage(edit,12,IntPtr.Zero,path)==IntPtr.Zero) return false;
    return PostMessage(open,245,IntPtr.Zero,IntPtr.Zero);
  }
}
'@
    if ([Picker]::Choose($w.Current.NativeWindowHandle,$env:TEST_MOVIE)) {exit 0}
    throw "Native picker controls unavailable"
  `
  execFileSync('powershell.exe', ['-NoProfile', '-Command', script], {
    env: { ...process.env, TEST_APP_PID: String(pid), TEST_MOVIE: file }, windowsHide: true, timeout: 80000, stdio: 'inherit',
  })
}

async function inspect(page, name) {
  await page.waitForFunction(n => document.querySelector('.movie-meta-line strong')?.textContent === n, name)
  await page.waitForFunction(() => {
    const v = document.querySelector('video')
    return document.querySelector('.movie-problem') || v?.error || v?.readyState >= 1
  })
  return page.evaluate(async () => {
    const v = document.querySelector('video')
    const problem = document.querySelector('.movie-problem')
    if (problem) return { width: 0, error: problem.textContent }
    const result = { width: v.videoWidth, duration: v.duration, subs: v.textTracks.length,
      error: v.error?.code || document.querySelector('.movie .error')?.textContent || null }
    if (!v.videoWidth || v.error) return result
    const ctx = new AudioContext(), analyser = ctx.createAnalyser()
    const source = ctx.createMediaElementSource(v)
    source.connect(analyser)
    const silent = ctx.createGain()
    silent.gain.value = 0
    analyser.connect(silent).connect(ctx.destination)
    await Promise.race([ctx.resume(), new Promise(r => setTimeout(r, 800))])
    const samples = new Float32Array(analyser.fftSize)
    const m = window.meter = { ctx, source, peak: 0, frames: 0 }
    function presented() {
      m.frames++
      if (v.isConnected) v.requestVideoFrameCallback(presented)
    }
    v.requestVideoFrameCallback(presented)
    const timer = setInterval(() => {
      if (!v.isConnected) { clearInterval(timer); return }
      analyser.getFloatTimeDomainData(samples)
      for (const s of samples) m.peak = Math.max(m.peak, Math.abs(s))
    }, 25)
    m.close = async () => {
      clearInterval(timer)
      source.disconnect()
      await ctx.close()
      delete window.meter
    }
    return result
  })
}

async function main() {
  const names = process.argv.length > 2 ? process.argv.slice(2) : fixtures
  for (const name of names) assert((fixtures.includes(name) || name === 'ddp51.mp4') && fs.existsSync(path.join(root, '.tools', name)))
  const browsers = []
  const port = 19500 + process.pid % 400
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', String(port)])
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + port) } catch { await wait(250) }
    }
    assert(native, 'WebView2 startup')
    browsers.push(native)
    const context = native.contexts()[0]
    const host = context.pages()[0] || await context.waitForEvent('page')
    await host.getByPlaceholder('Enter your name').fill('Test host')
    await host.getByRole('switch').uncheck()
    await button(host, 'Create room').click()
    const code = await host.getByTestId('room-code').innerText()
    const url = 'http://localhost:' + new URL(host.url()).port + '/#join=' + code
    const pages = [host]
    for (const config of [{ executablePath: process.env.VIBESYNC_BROWSER }, { channel: 'chrome' }]) {
      const browser = await chromium.launch({ ...config, headless: true, args: ['--disable-background-timer-throttling', '--disable-renderer-backgrounding'] })
      browsers.push(browser)
      const page = await browser.newPage()
      await page.goto(url)
      await page.getByPlaceholder('Enter your name').fill(config.channel || 'Chromium')
      await page.locator('form button.primary').click()
      await button(page, 'Deafen').waitFor()
      pages.push(page)
    }
    console.log('WebView2 / Chromium / Chrome', browsers.map(b => b.version()))
    const all = fn => Promise.all(pages.map(fn))
    pages.forEach((p, i) => p.on('response', r => {
      if (r.status() >= 400 && new URL(r.url()).pathname.startsWith('/api/')) {
        console.log('API error', i, r.request().resourceType(), r.status())
      }
    }))
    const releaseMeters = () => all(p => p.evaluate(() => window.meter?.close()))
    for (const name of names) {
      await releaseMeters()
      console.log('Selecting', name)
      const action = await host.locator('.movie-problem').count() ? 'Choose Another Movie'
        : await host.locator('video').count() ? 'Change Movie' : 'Open Movie'
      await button(host, action).dispatchEvent('click')
      selectFile(app.pid, path.join(root, '.tools', name))
      if (await button(host, 'Close settings').count()) await button(host, 'Close settings').click()
      await wait(1800)
      const metadata = await all(p => inspect(p, name))
      console.log('Tracks', await host.locator('.movie-meta-line small').first().textContent(), JSON.stringify(metadata))
      if (name === 'test1.mkv' && metadata.every(m => !m.width && m.error)) {
        assert(metadata.every(m => String(m.error).includes('MP42')), 'expected a codec-specific error')
        await all(async p => {
          assert(!/Ready|Playing/.test(await p.locator('.movie-meta-line').innerText()))
          assert.equal(await p.locator('.movie video, .movie [aria-label="Play"], .movie [aria-label="Seek movie"]').count(), 0)
          assert.equal(await p.getByTestId('hold-stop-btn').count(), p === host ? 1 : 0)
          assert.equal(await button(p, 'Choose Another Movie').count(), p === host ? 1 : 0)
          assert.equal(await button(p, 'Deafen').count(), 1)
        })
        console.log('PASS unsupported state and recovery buttons')
        continue
      }
      assert(metadata.every(m => m.width && !m.error), 'one or more clients could not open the movie')
      if (name === 'test5.mkv') {
        await all(async p => {
          // Since Milestone 3D.2B / Phase 3A, server-side extracted subtitles are exposed via the CC menu
          // even when browsers cannot natively demux MKV subtitle tracks.
          await p.getByTestId('cc-trigger').waitFor()
        })
      }
      if (process.env.VIBESYNC_MANAGE_ONLY === '1') continue
      await pages[1].getByLabel('Movie volume').press('ArrowLeft')
      await button(host, 'Play').dispatchEvent('click')
      await wait(name === 'ddp51.mp4' ? 4500 : 1800)
      await button(host, 'Pause').dispatchEvent('click')
      await wait(400)
      const sample = () => all((p, i) => metadata[i].width ? p.evaluate(() => {
        const v = document.querySelector('video')
        return { time: +v.currentTime.toFixed(3), frames: meter.frames,
          peak: +meter.peak.toFixed(5), audio: meter.ctx.state, volume: v.volume, error: v.error?.code || document.querySelector('.movie .error')?.textContent || null }
      }) : null)
      const first = await sample()
      console.log('Playback', JSON.stringify(first))
      if (name === 'ddp51.mp4') {
        assert((await host.locator('.movie-meta-line').innerText()).includes('E-AC-3'))
        for (const s of first) {
          assert(s.frames > 0 && s.time > 0 && s.audio === 'running', 'Dolby clip must present video')
          if (s.peak > 0) assert.equal(s.error, null)
          else assert.match(s.error || '', /No audio decoded.*E-AC-3/, 'expected a local missing-audio warning')
        }
        continue
      }
      const target = Math.min(metadata[0].duration * 0.58, 19)
      await host.getByLabel('Seek movie').evaluate((el, n) => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(n))
        el.dispatchEvent(new Event('input', { bubbles: true }))
      }, target)
      await wait(1200)
      const second = await sample()
      console.log('Seek', target.toFixed(2), JSON.stringify(second.map(s => s?.time)))
      const working = first.filter(Boolean)
      assert(working.every(s => s.time > 0 && s.frames > 0 && s.peak > 0 && !s.error), 'expected decoded audio and video')
      assert(second.filter(Boolean).every(s => Math.abs(s.time - target) < 0.26), 'seek did not synchronize')
      assert(first[0].volume === 1 && (!first[1] || first[1].volume === 0.95), 'personal volume')
      await all(p => p.evaluate(() => { meter.peak = meter.frames = 0 }))
      await button(host, 'Play').dispatchEvent('click')
      await wait(1050)
      await button(host, 'Pause').dispatchEvent('click')
      await wait(400)
      const resumed = await sample()
      console.log('After seek [seconds, presented frames, peak]', JSON.stringify(resumed.map(s => [s.time, s.frames, s.peak])))
      assert(resumed.every(s => s.time > target + 0.3 && s.frames > 0 && s.peak > 0 && !s.error), 'resume after seek')
    }
    await releaseMeters()
    if (process.env.VIBESYNC_MANAGE_TEST === '1') {
      if (names.length > 1 && process.env.VIBESYNC_MANAGE_ONLY !== '1') {
        // All three clients share one loopback IP and a 120-request/minute quota.
        // Let the Range burst expire before the separate rapid replacement suite.
        console.log('Waiting one minute for the shared local request quota')
        await wait(61000)
      }
      await require('./movie-actions-test.cjs')({ pages, button, wait, all, pick: name => selectFile(app.pid, name ? path.join(root, '.tools', name) : '') })
    }
  } finally {
    for (const browser of browsers.reverse()) await browser.close().catch(() => {})
    if (app.exitCode === null) app.kill()
  }
}
module.exports = { selectFile }
if (require.main === module) main().catch(e => { console.error(e.message.slice(0,550), e.stack.split('\n').filter(line => line.includes('test.cjs:')).join('\n')); process.exitCode = 1 })
