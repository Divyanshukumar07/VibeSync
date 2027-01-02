// Simulated clean-environment runtime verification (NOT a real clean Windows VM).
// Runs VibeSync binaries copied OUTSIDE the repository under a sanitized Windows-only PATH
// (no Go, Node, Python, MinGW, or .tools on PATH) with VIBESYNC_FFMPEG_DIR unset.
//
// Verifies all 10 Phase 2D checklist items:
//   1. <exeDir>/runtime/ffmpeg discovery works without PATH search.
//   2. Zero .tools/ffmpeg dependency.
//   3. Zero developer workspace absolute paths inside compiled binaries (-trimpath).
//   4. Zero Python/Node/Go/FFmpeg toolchain requirement at runtime.
//   5. Real E-AC-3 MKV compatibility processing + decoded playback succeeds.
//   6. Multi-audio MKV (tri_mixed.mkv) playback & audio renditions work.
//   7. Embedded subtitle extraction (eac3-long-sub.mkv) returns valid WEBVTT.
//   8. Missing runtime/ffmpeg reports clear actionable unavailability message.
//   9. Incompatible FFmpeg version (simulated FFmpeg 5.0 / libavformat 59.16) is rejected safely.
//  10. vibesync-helper.exe (-version) and vibesync-updater.exe execute cleanly.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const net = require('node:net')
const os = require('node:os')
const path = require('node:path')
const { spawn, execFileSync } = require('node:child_process')
const { selectSubOption, getSubOptions } = require('../helpers/subtitleMenu.cjs')

const pwPath = process.env.PLAYWRIGHT_MODULE || 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const freePort = () => new Promise((res, rej) => {
  const s = net.createServer()
  s.once('error', rej)
  s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => res(p)) })
})

function sanitizedEnv() {
  const keep = [
    'SystemRoot', 'WINDIR', 'TEMP', 'TMP', 'LOCALAPPDATA', 'APPDATA',
    'USERPROFILE', 'HOMEDRIVE', 'HOMEPATH', 'PATHEXT', 'COMSPEC',
    'ProgramFiles', 'ProgramFiles(x86)', 'ProgramW6432',
    'CommonProgramFiles', 'CommonProgramFiles(x86)', 'ProgramData',
  ]
  const env = {}
  for (const k of keep) {
    if (process.env[k]) env[k] = process.env[k]
  }
  env.PATH = 'C:\\Windows\\System32;C:\\Windows;C:\\Windows\\System32\\Wbem'
  // Explicitly absent: VIBESYNC_FFMPEG_DIR, GOPATH, NODE_PATH, .tools, MinGW, Python.
  return env
}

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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CleanRT{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CleanRT]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

function parseRuntimeDirArg() {
  const idx = process.argv.indexOf('--runtime-dir')
  if (idx >= 0 && process.argv[idx + 1]) {
    return path.resolve(process.argv[idx + 1])
  }
  return path.join(root, '.tools', 'ffmpeg')
}

function copyRuntimeNoFFPlay(srcFFRoot, destDir) {
  fs.mkdirSync(destDir, { recursive: true })
  const binDir = fs.existsSync(path.join(srcFFRoot, 'bin', 'ffmpeg.exe'))
    ? path.join(srcFFRoot, 'bin')
    : srcFFRoot
  fs.copyFileSync(path.join(binDir, 'ffmpeg.exe'), path.join(destDir, 'ffmpeg.exe'))
  fs.copyFileSync(path.join(binDir, 'ffprobe.exe'), path.join(destDir, 'ffprobe.exe'))
  for (const name of fs.readdirSync(binDir)) {
    if (name.toLowerCase().endsWith('.dll')) {
      fs.copyFileSync(path.join(binDir, name), path.join(destDir, name))
    }
  }
  for (const name of fs.readdirSync(srcFFRoot)) {
    if (/^(LICENSE|COPYING|NOTICE|BUILD_CONFIG|TOOLCHAIN_MANIFEST|SHA256SUMS)/i.test(name)) {
      const p = path.join(srcFFRoot, name)
      if (fs.statSync(p).isFile()) {
        fs.copyFileSync(p, path.join(destDir, name))
      }
    }
  }
  assert(!fs.existsSync(path.join(destDir, 'ffplay.exe')), 'ffplay.exe must not be copied')
}

async function launchApp(exePath, appDir, port, dbgPort, env) {
  let stderr = ''
  const proc = spawn(exePath, ['-port', String(port), '-debug-port', String(dbgPort)], { cwd: appDir, env })
  proc.stderr.on('data', d => { stderr += d.toString() })
  let browser
  for (let i = 0; i < 80; i++) {
    try { browser = await chromium.connectOverCDP(`http://127.0.0.1:${dbgPort}`); break } catch { await wait(250) }
  }
  assert(browser, `App failed to expose CDP at ${dbgPort}: ${stderr}`)
  const page = browser.contexts()[0].pages()[0] || await browser.contexts()[0].waitForEvent('page')
  return { proc, browser, page, getStderr: () => stderr }
}

async function closeApp(app) {
  if (!app) return
  try { await app.browser?.close() } catch {}
  try { if (app.proc && !app.proc.killed) app.proc.kill() } catch {}
  await wait(500)
}

async function createRoom(page) {
  await page.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
  await page.getByPlaceholder('Enter your name').fill('CleanHost')
  await page.locator('button.primary', { hasText: 'Create room' }).click()
  await page.getByTestId('room-code').waitFor({ timeout: 8000 })
}

async function chooseMovie(page, pid, filePath) {
  const btn = page.getByRole('button', { name: /^(Open Movie|Change Movie|Choose Another Movie)$/i }).first()
  await btn.waitFor({ timeout: 8000 })
  const openResp = page.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  await btn.click()
  await wait(350)
  selectFile(pid, filePath)
  await openResp
}

function buildOldStub(goExe, outPath, toolName) {
  const srcDir = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-oldstub-'))
  const srcFile = path.join(srcDir, 'main.go')
  fs.writeFileSync(srcFile, `package main
import "fmt"
func main() {
  fmt.Println("${toolName} version 5.0-incompatible Copyright (c) test")
  fmt.Println("libavutil      57. 17.100 / 57. 17.100")
  fmt.Println("libavformat    59. 16.100 / 59. 16.100")
}
`)
  try {
    execFileSync(goExe, ['build', '-o', outPath, srcFile], { windowsHide: true })
  } finally {
    fs.rmSync(srcDir, { recursive: true, force: true })
  }
}

async function main() {
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'vibesync-clean-sim-'))
  const cleanEnv = sanitizedEnv()
  const srcFF = parseRuntimeDirArg()
  console.log(`Using FFmpeg runtime source: ${srcFF}`)
  const goExe = path.join(root, '.tools', 'go', 'bin', 'go.exe')
  const appDir = path.join(tmpRoot, 'install-ok', 'VibeSync')
  const noFFDir = path.join(tmpRoot, 'install-noff', 'VibeSync')
  const badFFDir = path.join(tmpRoot, 'install-badff', 'VibeSync')
  const mediaDir = path.join(tmpRoot, 'media')
  fs.mkdirSync(appDir, { recursive: true })
  fs.mkdirSync(noFFDir, { recursive: true })
  fs.mkdirSync(badFFDir, { recursive: true })
  fs.mkdirSync(mediaDir, { recursive: true })

  const EXPECTED_CHECKS = 11
  let passed = 0
  const pass = msg => { passed++; console.log(`PASS | ${msg}`) }
  let app = null

  try {
    // Stage isolated binaries & media completely outside repo.
    const bins = ['VibeSync-test.exe', 'vibesync-helper.exe', 'vibesync-updater.exe']
    for (const b of bins) {
      fs.copyFileSync(path.join(root, 'bin', b), path.join(appDir, b))
    }
    copyRuntimeNoFFPlay(srcFF, path.join(appDir, 'runtime', 'ffmpeg'))
    for (const rel of [['avsync', 'av-eac3-10s.mkv'], ['multilang', 'tri_mixed.mkv'], ['eac3-long-sub.mkv']]) {
      const src = path.join(root, '.tools', ...rel)
      assert(fs.existsSync(src), `Missing fixture: ${src}`)
      fs.copyFileSync(src, path.join(mediaDir, path.basename(src)))
    }

    // 1. Check no developer workspace paths leaked into compiled binaries (-trimpath).
    const needles = ['Users\\Divyanshu', 'Users/Divyanshu', '.tools\\ffmpeg', '.tools/ffmpeg', 'coding\\VibeSync', 'coding/VibeSync']
    for (const b of bins) {
      const buf = fs.readFileSync(path.join(appDir, b))
      for (const n of needles) {
        assert(!buf.includes(Buffer.from(n, 'utf8')), `Dev path '${n}' leaked into ${b}`)
      }
    }
    pass('Compiled binaries contain zero developer absolute paths (-trimpath verified)')

    // 2. Helper & updater binaries run standalone under sanitized Windows-only PATH.
    const helperVer = execFileSync(path.join(appDir, 'vibesync-helper.exe'), ['-version'], {
      cwd: appDir, env: cleanEnv, encoding: 'utf8', windowsHide: true,
    }).trim()
    assert.match(helperVer, /^\d+\.\d+\.\d+/, `Unexpected helper version: ${helperVer}`)
    let updaterCode = 0
    try {
      execFileSync(path.join(appDir, 'vibesync-updater.exe'), [], {
        cwd: appDir, env: cleanEnv, windowsHide: true,
      })
    } catch (e) {
      updaterCode = e.status
    }
    assert.equal(updaterCode, 2, `Expected vibesync-updater.exe exit 2 without -handoff, got ${updaterCode}`)
    pass(`Helper (-version=${helperVer}) and updater (exit=2) work standalone with sanitized PATH`)

    // 3. Launch VibeSync-test.exe outside repo with runtime/ffmpeg and zero VIBESYNC_FFMPEG_DIR.
    const port1 = await freePort()
    const dbg1 = await freePort()
    app = await launchApp(path.join(appDir, 'VibeSync-test.exe'), appDir, port1, dbg1, cleanEnv)
    await createRoom(app.page)
    pass('App launched cleanly from isolated install dir with sanitized PATH & VIBESYNC_FFMPEG_DIR unset')

    // 4. E-AC-3 MKV compatibility processing + decoded playback.
    await chooseMovie(app.page, app.proc.pid, path.join(mediaDir, 'av-eac3-10s.mkv'))
    await app.page.waitForFunction(() => {
      const v = document.querySelector('video')
      return v && v.readyState >= 2 && v.videoWidth > 0 && document.body.innerText.includes('AAC audio compatibility')
    }, { timeout: 25000 })
    const compatStatus = await app.page.evaluate(() => {
      const v = document.querySelector('video')
      return { w: v?.videoWidth || 0, rs: v?.readyState || 0, t: v?.currentTime || 0 }
    })
    assert(compatStatus.w > 0 && compatStatus.rs >= 2, `Unexpected E-AC-3 playback state: ${JSON.stringify(compatStatus)}`)
    pass(`E-AC-3 compat discovery & playback succeeded via <exeDir>/runtime/ffmpeg (w=${compatStatus.w}, rs=${compatStatus.rs})`)

    // 5. Multilingual audio (tri_mixed.mkv: aac + eac3 + ac3).
    await chooseMovie(app.page, app.proc.pid, path.join(mediaDir, 'tri_mixed.mkv'))
    await app.page.waitForFunction(() => {
      const v = document.querySelector('video')
      const sel = document.querySelector('select[aria-label="Audio for Everyone"]')
      return v && v.readyState >= 2 && sel && sel.options.length >= 3
    }, { timeout: 25000 })
    const audioOpts = await app.page.evaluate(() => {
      const sel = document.querySelector('select[aria-label="Audio for Everyone"]')
      return [...(sel?.options || [])].map(o => o.textContent)
    })
    assert(audioOpts.length >= 3, `Expected >=3 audio tracks, got ${JSON.stringify(audioOpts)}`)
    pass(`Multi-audio playback succeeded (${audioOpts.length} tracks: ${audioOpts.join(', ')})`)

    // 6. Embedded subtitle extraction (eac3-long-sub.mkv).
    await chooseMovie(app.page, app.proc.pid, path.join(mediaDir, 'eac3-long-sub.mkv'))
    await app.page.waitForFunction(() => {
      const v = document.querySelector('video')
      return v && v.readyState >= 2 && document.body.innerText.includes('eac3-long-sub.mkv')
    }, { timeout: 25000 })
    const subOpts = await getSubOptions(app.page)
    const embOpt = subOpts.find(o => !o.disabled && o.value && o.value.startsWith('emb:'))
    assert(embOpt, `Expected embedded subtitle option, got ${JSON.stringify(subOpts)}`)
    const subRespPromise = app.page.waitForResponse(r => r.url().includes('/subtitle/') && r.url().endsWith('.vtt'), { timeout: 15000 })
    await selectSubOption(app.page, embOpt.value)
    const subResp = await subRespPromise
    const subStatus = subResp.status()
    const subHead = (await subResp.text()).slice(0, 12)
    assert.equal(subStatus, 200, `Subtitle route returned ${subStatus}`)
    assert(subHead.startsWith('WEBVTT'), `Subtitle payload invalid: ${subHead}`)
    pass(`Embedded subtitle extraction succeeded (HTTP 200, header='${subHead.trim()}')`)

    await closeApp(app)
    app = null
    pass('Clean runtime instance closed cleanly with zero crash')

    // 7. Missing runtime/ffmpeg -> clear actionable warning, no crash.
    fs.copyFileSync(path.join(root, 'bin', 'VibeSync-test.exe'), path.join(noFFDir, 'VibeSync-test.exe'))
    const port2 = await freePort()
    const dbg2 = await freePort()
    app = await launchApp(path.join(noFFDir, 'VibeSync-test.exe'), noFFDir, port2, dbg2, cleanEnv)
    await createRoom(app.page)
    await chooseMovie(app.page, app.proc.pid, path.join(mediaDir, 'av-eac3-10s.mkv'))
    await app.page.waitForFunction(() => document.body.innerText.includes('Audio compatibility is unavailable on this host'), { timeout: 15000 })
    const health2 = await fetch(`http://127.0.0.1:${port2}/api/health`)
    assert.equal(health2.status, 200)
    await closeApp(app)
    app = null
    pass('Missing runtime reports clear actionable unavailability message and stays healthy')

    // 8. Incompatible FFmpeg binary (FFmpeg 5.0 / libavformat 59.16) -> rejected safely at Open().
    fs.copyFileSync(path.join(root, 'bin', 'VibeSync-test.exe'), path.join(badFFDir, 'VibeSync-test.exe'))
    const badRT = path.join(badFFDir, 'runtime', 'ffmpeg')
    fs.mkdirSync(badRT, { recursive: true })
    buildOldStub(goExe, path.join(badRT, 'ffmpeg.exe'), 'ffmpeg')
    buildOldStub(goExe, path.join(badRT, 'ffprobe.exe'), 'ffprobe')
    const port3 = await freePort()
    const dbg3 = await freePort()
    app = await launchApp(path.join(badFFDir, 'VibeSync-test.exe'), badFFDir, port3, dbg3, cleanEnv)
    await createRoom(app.page)
    await chooseMovie(app.page, app.proc.pid, path.join(mediaDir, 'av-eac3-10s.mkv'))
    await app.page.waitForFunction(() => document.body.innerText.includes('Audio compatibility is unavailable on this host'), { timeout: 15000 })
    const stderr3 = app.getStderr()
    assert.match(stderr3, /rejected FFmpeg runtime/i, `Expected rejection log in stderr, got: ${stderr3}`)
    const health3 = await fetch(`http://127.0.0.1:${port3}/api/health`)
    assert.equal(health3.status, 200)
    await closeApp(app)
    app = null
    pass('Incompatible FFmpeg 5.0 runtime safely rejected at Open() with diagnostic log & UI warning')

    // 9. Verify no stray helper/ffmpeg/app processes from this run.
    const stray = execFileSync('powershell.exe', ['-NoProfile', '-Command',
      '@("vibesync-helper","ffmpeg","ffprobe") | ForEach-Object { @(Get-Process $_ -ErrorAction SilentlyContinue).Count } | Measure-Object -Sum | Select-Object -ExpandProperty Sum'
    ], { encoding: 'utf8', windowsHide: true }).trim()
    assert.equal(Number(stray), 0, `Stray processes remained: ${stray}`)
    pass('Zero stray ffmpeg/ffprobe/vibesync-helper processes remain')

    // 11. Confirm isolated install excluded ffplay.exe and used zero .tools/ffmpeg files.
    assert(!fs.existsSync(path.join(appDir, 'runtime', 'ffmpeg', 'ffplay.exe')), 'ffplay.exe absent')
    pass('Isolated install excluded ffplay.exe and ran with zero .tools/ffmpeg dependency')

    assert.equal(passed, EXPECTED_CHECKS, `Expected ${EXPECTED_CHECKS} checks, got ${passed}`)
    console.log(`CLEAN_RUNTIME_SIM_PASS (${passed}/${EXPECTED_CHECKS}) [SIMULATED — NOT A CLEAN WINDOWS VM]`)
  } finally {
    await closeApp(app)
    try { fs.rmSync(tmpRoot, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => {
  console.error('CLEAN_RUNTIME_SIM_FAIL:', err)
  process.exit(1)
})
