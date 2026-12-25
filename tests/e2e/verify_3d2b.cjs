const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')

const pwPath = 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const compatRoot = path.join(process.env.LOCALAPPDATA, 'VibeSync', 'compat')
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
public class Picker3D2B {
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
    if ([Picker3D2B]::Choose($w.Current.NativeWindowHandle,$env:TEST_MOVIE)) {exit 0}
    throw "Native picker controls unavailable"
  `
  execFileSync('powershell.exe', ['-NoProfile', '-Command', script], {
    env: { ...process.env, TEST_APP_PID: String(pid), TEST_MOVIE: file }, windowsHide: true, timeout: 60000, stdio: 'inherit',
  })
}

function getFFmpegCount() {
  const out = execFileSync('powershell.exe', ['-NoProfile', '-Command',
    '@(Get-Process ffmpeg -ErrorAction SilentlyContinue).Count'
  ], { encoding: 'utf8', windowsHide: true }).trim()
  return Number(out) || 0
}

function listCompatDirs() {
  if (!fs.existsSync(compatRoot)) return []
  return fs.readdirSync(compatRoot).filter(n => /^[A-Za-z0-9_-]{16}$/.test(n))
}

async function seekSlider(page, valueSec) {
  await page.getByRole('slider', { name: 'Seek movie' }).evaluate((el, v) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(v))
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }, valueSec)
}

async function readCue(page) {
  return page.locator('.subtitle-overlay').innerText().catch(() => '')
}

async function launchApp(port, withFFmpeg) {
  const env = { ...process.env }
  if (withFFmpeg) env.VIBESYNC_FFMPEG_DIR = path.join(tools, 'ffmpeg')
  else delete env.VIBESYNC_FFMPEG_DIR
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', String(port)], { env })
  let native
  for (let i = 0; i < 100 && !native; i++) {
    try { native = await chromium.connectOverCDP(`http://127.0.0.1:${port}`) } catch { await wait(250) }
  }
  assert(native, 'WebView2 did not start')
  const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
  return { app, native, host }
}

async function main() {
  fs.rmSync(compatRoot, { recursive: true, force: true })

  // --- PART A: Embedded + External Subtitles + Distant Seeks + Fullscreen + Direct MKV/MP4 ---
  let browsers = []
  let crashedDir = ''
  const runA = await launchApp(19620, true)
  browsers.push(runA.native)
  try {
    const { app, host } = runA
    await host.getByPlaceholder('Enter your name').fill('Host3D2B')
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

    console.log('--- TEST 1: eac3-long-sub.mkv (compat + SRT/ASS + distant seeks + fullscreen) ---')
    await btn(host, 'Open Movie').click()
    selectFile(app.pid, path.join(tools, 'eac3-long-sub.mkv'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'eac3-long-sub.mkv', null, { timeout: 15000 })))
    await Promise.all(pages.map(p => p.waitForFunction(() => {
      const v = document.querySelector('video')
      return Boolean(v && v.currentSrc.startsWith('blob:') && v.videoWidth === 320 && v.readyState >= 2)
    }, null, { timeout: 15000 })))

    // Unauthorized subtitle request must return 403.
    const unauthSub = await fetch(`${baseUrl}/api/movie/0000000000000000/subtitle/0.vtt`).then(r => r.status)
    assert.equal(unauthSub, 403, `unauthorized subtitle returned ${unauthSub}`)
    console.log('UNAUTH_SUBTITLE_STATUS=403 PASS')

    // Independent subtitle selection: Host=SRT(emb:0), Chromium=ASS(emb:1), Chrome=off.
    await host.getByLabel('Movie subtitles').selectOption('emb:0')
    await pages[1].getByLabel('Movie subtitles').selectOption('emb:1')
    await pages[2].getByLabel('Movie subtitles').selectOption('off')
    await btn(host, 'Play').click()

    for (const tc of [
      { pos: 302, label: '00:05:02', srt: 'FiveMin SRT Cue', ass: 'FiveMin ASS Cue' },
      { pos: 4502, label: '01:15:02', srt: 'SeventyFiveMin SRT Cue', ass: 'SeventyFiveMin ASS Cue' },
      { pos: 10, label: '00:00:10', srt: 'Intro SRT Cue italic', ass: 'Intro ASS Styled Cue' },
    ]) {
      await seekSlider(host, tc.pos)
      await Promise.all(pages.map(p => p.waitForFunction(() => {
        const v = document.querySelector('video')
        return Boolean(v && v.currentSrc.startsWith('blob:') && v.readyState >= 2)
      }, null, { timeout: 15000 })))
      await wait(1200)
      const [hCue, cCue, gCue] = await Promise.all(pages.map(readCue))
      console.log(`SUB_SEEK ${tc.label}:`, { host: hCue, chromium: cCue, chrome: gCue })
      assert.equal(hCue, tc.srt, `host SRT mismatch at ${tc.label}: ${hCue}`)
      assert.equal(cCue, tc.ass, `chromium ASS plain mismatch at ${tc.label}: ${cCue}`)
      assert(!cCue.includes('{\\'), `ASS override tag leaked: ${cCue}`)
      assert.equal(gCue, '', `chrome should stay CC off at ${tc.label}`)
    }

    // Fullscreen subtitle visibility even after controls fade (~3s quiet).
    // Seek to 300s (FiveMin cue runs 00:05:00..00:05:15) so cue stays active past 3.6s quiet fade.
    await seekSlider(host, 300)
    await host.waitForFunction(() => {
      const v = document.querySelector('video')
      return Boolean(v && v.currentSrc.startsWith('blob:') && v.readyState >= 2)
    }, null, { timeout: 15000 })
    await btn(host, 'Room fullscreen').click()
    await wait(3600)
    const fsInfo = await host.evaluate(() => {
      const sub = document.querySelector('.subtitle-overlay')
      const screen = document.querySelector('.movie-screen')
      const rect = sub?.getBoundingClientRect()
      const style = sub ? getComputedStyle(sub) : null
      return {
        quiet: screen?.classList.contains('quiet'),
        clock: document.querySelector('.dock-time')?.textContent,
        text: sub?.textContent,
        opacity: style?.opacity,
        visible: Boolean(rect && rect.width > 0 && rect.height > 0),
        fsActive: Boolean(document.fullscreenElement || document.documentElement.classList.contains('native-fullscreen')),
      }
    })
    console.log('FULLSCREEN_SUBTITLE:', fsInfo)
    assert(fsInfo.fsActive && fsInfo.visible && fsInfo.opacity !== '0' && fsInfo.text?.includes('FiveMin SRT Cue'), `fullscreen subtitle failed: ${JSON.stringify(fsInfo)}`)
    // Wake controls and exit fullscreen reliably in headless/synthetic CDP automation.
    await host.mouse.move(300, 300)
    await wait(200)
    await btn(host, 'Room fullscreen').click()
    await wait(400)

    // External local-only SRT & VTT file picker (Chromium loads .srt, Chrome loads .vtt, Host stays emb:0).
    await pages[1].getByLabel('External subtitle file').setInputFiles(path.join(tools, 'ext-sub.srt'))
    await pages[2].getByLabel('External subtitle file').setInputFiles(path.join(tools, 'ext-sub.vtt'))
    await seekSlider(host, 302)
    await wait(1600)
    const [hExt, cExt, gExt] = await Promise.all(pages.map(readCue))
    console.log('EXTERNAL_SUBS_AT_00_05_02:', { host: hExt, chromiumSRT: cExt, chromeVTT: gExt })
    assert.equal(hExt, 'FiveMin SRT Cue')
    assert.equal(cExt, 'FiveMin SRT Cue')
    assert.equal(gExt, 'External VTT FiveMin')

    // Direct MKV embedded subtitle check (test5.mkv has audio index 8 before subtitle index 9 -> emb:6).
    console.log('--- TEST 2: test5.mkv (direct MKV + embedded SubRip, 0 compat FFmpeg) ---')
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(tools, 'test5.mkv'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'test5.mkv', null, { timeout: 15000 })))
    await wait(500)
    assert.equal(getFFmpegCount(), 0, 'compat FFmpeg should not run for direct test5.mkv')
    const test5Options = await host.getByLabel('Movie subtitles').locator('option').evaluateAll(opts => opts.map(o => o.value))
    console.log('TEST5_SUB_OPTIONS:', test5Options)
    assert(test5Options.includes('emb:6'), `expected emb:6 on test5.mkv, got ${JSON.stringify(test5Options)}`)
    assert(!(await host.locator('.movie-meta-line').innerText()).includes('compatibility'))

    // Direct MP4 regression.
    console.log('--- TEST 3: movie.mp4 (direct MP4 regression) ---')
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(tools, 'movie.mp4'))
    await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'movie.mp4', null, { timeout: 15000 })))
    await wait(400)
    assert.equal(getFFmpegCount(), 0)
    console.log('DIRECT_MP4_REGRESSION: PASS')

    // Remember active compat cache dir and force-kill app to simulate crash!
    const dirsBeforeKill = listCompatDirs()
    assert(dirsBeforeKill.length >= 1, `expected active compat cache dir, got ${dirsBeforeKill}`)
    crashedDir = dirsBeforeKill[0]
    console.log('FORCE_KILL_CACHE_DIR:', crashedDir)
    for (const b of browsers.slice(1)) { try { await b.close() } catch {} }
    try { await runA.native.close() } catch {}
    app.kill('SIGKILL')
    await wait(800)
    assert(fs.existsSync(path.join(compatRoot, crashedDir)), 'expected crashed dir to remain right after SIGKILL')
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    if (runA.app.exitCode === null) runA.app.kill('SIGKILL')
  }

  // --- PART B: Startup orphan cleanup after forced termination ---
  console.log('--- TEST 4: Startup cleanup of crashed instance cache ---')
  const runB = await launchApp(19621, true)
  try {
    await wait(400)
    const dirsAfter = listCompatDirs()
    console.log('DIRS_AFTER_RESTART:', { crashedStillExists: dirsAfter.includes(crashedDir), activeCount: dirsAfter.length })
    assert(!dirsAfter.includes(crashedDir), `crashed dir ${crashedDir} was NOT cleaned up on startup!`)
    assert.equal(dirsAfter.length, 1, `expected exactly 1 active cache dir, got ${JSON.stringify(dirsAfter)}`)
    console.log('STARTUP_ORPHAN_CLEANUP: PASS')
  } finally {
    try { await runB.native.close() } catch {}
    if (runB.app.exitCode === null) runB.app.kill()
    await wait(400)
  }

  // --- PART C: FFmpeg absent (VIBESYNC_FFMPEG_DIR unset) ---
  console.log('--- TEST 5: FFmpeg absent behavior ---')
  const runC = await launchApp(19622, false)
  try {
    const { app, host } = runC
    await host.getByPlaceholder('Enter your name').fill('NoFFmpegHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await btn(host, 'Open Movie').click()
    selectFile(app.pid, path.join(tools, 'ddp51.mkv'))
    await host.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'ddp51.mkv', null, { timeout: 10000 })
    await wait(500)
    const meta = await host.locator('.movie-meta-line').innerText()
    const warn = await host.locator('p.error[role="status"]').innerText().catch(() => '')
    console.log('NO_FFMPEG_DDP51:', { meta, warn })
    assert(warn.includes('Audio compatibility is unavailable on this host'), `missing clear unavailable warning: ${warn}`)
    assert(!meta.includes('Ready ·'), `misleading Ready status shown when FFmpeg absent: ${meta}`)

    // Direct MP4 still plays normally without FFmpeg!
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(tools, 'movie.mp4'))
    await host.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'movie.mp4', null, { timeout: 10000 })
    await host.waitForFunction(() => document.querySelector('video')?.videoWidth > 0, null, { timeout: 10000 })
    const mp4Meta = await host.locator('.movie-meta-line').innerText()
    console.log('NO_FFMPEG_MP4:', mp4Meta)
    assert(mp4Meta.includes('Ready'), `expected Ready on direct MP4 without FFmpeg, got: ${mp4Meta}`)
    console.log('FFMPEG_ABSENT_BEHAVIOR: PASS')
  } finally {
    try { await runC.native.close() } catch {}
    if (runC.app.exitCode === null) runC.app.kill()
  }

  console.log('\nALL_3D2B_E2E_PASSED')
}

main().catch(err => { console.error(err); process.exitCode = 1 })
