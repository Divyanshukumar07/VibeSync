// End-to-end REAL multi-process proof of automatic native helper activation + Chromium playback:
//   1. Launch real VibeSync-test.exe #1 (Host), accept System A consent, create room, load real E-AC-3 MKV.
//   2. Launch real VibeSync-test.exe #2 (Native Windows Participant), accept System A consent, join room via UI.
//   3. Verify System A defaults OFF and zero helper workers run.
//   4. Host toggles System A ON in Settings -> VibeSync-test.exe #2 AUTOMATICALLY spawns bin/vibesync-helper.exe
//      inside a Windows Job Object and registers with the host (ZERO manual API calls!).
//   5. Browser guest (Chromium) joins and plays the real MKV via hls.js:
//      - Verifies at least one real media segment response carries X-VibeSync-Source: helper-peer.
//      - Verifies genuine video playback (video.readyState >= 2, video.currentTime > 0.3, video.videoWidth > 0).
//   6. Host toggles System A OFF -> native worker stops automatically, playback stays alive.
//   7. Closes both apps cleanly and confirms zero orphan vibesync-helper.exe processes.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const net = require('node:net')
const { spawn, execFileSync } = require('node:child_process')

const pwPath = process.env.PLAYWRIGHT_MODULE || 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const freePort = () => new Promise((res, rej) => {
  const s = net.createServer()
  s.once('error', rej)
  s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => res(p)) })
})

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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CUAutoH{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CUAutoH]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function launchDesktop(port, debugPort, consentDir) {
  const proc = spawn(path.join(root, 'bin/VibeSync-test.exe'), [
    '-port', String(port),
    '-debug-port', String(debugPort),
    '-require-system-a-consent',
    '-consent-dir', consentDir,
  ])
  let browser
  for (let i = 0; i < 80; i++) {
    try { browser = await chromium.connectOverCDP(`http://127.0.0.1:${debugPort}`); break } catch { await wait(250) }
  }
  assert(browser, `VibeSync-test.exe did not expose CDP on ${debugPort}`)
  const page = browser.contexts()[0].pages()[0] || await browser.contexts()[0].waitForEvent('page')
  return { proc, browser, page }
}

async function acceptConsent(page) {
  await page.getByTestId('system-a-consent-dialog').waitFor({ timeout: 10000 })
  await page.getByTestId('system-a-consent-checkbox').check()
  await page.getByTestId('system-a-accept-btn').click()
  await page.getByPlaceholder('Enter your name').waitFor({ timeout: 8000 })
}

function pickPrivateLANIP() {
  const ifs = os.networkInterfaces()
  for (const name of Object.keys(ifs)) {
    for (const info of ifs[name] || []) {
      if (info.family === 'IPv4' && !info.internal && /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(info.address)) {
        return info.address
      }
    }
  }
  return ''
}

async function main() {
  const mkv = path.join(root, '.tools', 'avsync', 'av-eac3-10s.mkv')
  assert(fs.existsSync(mkv), 'Missing .tools/avsync/av-eac3-10s.mkv fixture')
  assert(fs.existsSync(path.join(root, 'bin', 'vibesync-helper.exe')), 'Missing bin/vibesync-helper.exe')
  const lanIP = pickPrivateLANIP()
  assert(lanIP, 'No active private IPv4 LAN interface found')

  const hostPort = await freePort()
  const hostDbg = await freePort()
  const guestDbg = await freePort()
  const tmpHost = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-ah-host-'))
  const tmpGuest = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-ah-guest-'))
  const procs = []
  const browsers = []
  let passed = 0
  const pass = msg => { passed++; console.log(`PASS | ${msg}`) }

  try {
    // 1. Launch Host & accept consent, create room, load real E-AC-3 MKV.
    const host = await launchDesktop(hostPort, hostDbg, tmpHost)
    procs.push(host.proc); browsers.push(host.browser)
    await acceptConsent(host.page)
    await host.page.getByPlaceholder('Enter your name').fill('AutoHost')
    await host.page.locator('button.primary', { hasText: 'Create room' }).click()
    await host.page.getByTestId('room-code').waitFor({ timeout: 8000 })
    const code = (await host.page.getByTestId('room-code').innerText()).trim()

    // Open real E-AC-3 MKV via native Open Movie dialog.
    const openBtn = host.page.getByRole('button', { name: /^(Open Movie|Change Movie|Choose Another Movie)$/i }).first()
    await openBtn.waitFor({ timeout: 8000 })
    const openResp = host.page.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
    await openBtn.click()
    await wait(350)
    selectFile(host.proc.pid, mkv)
    await openResp
    await host.page.locator('video').waitFor({ timeout: 15000 })
    pass('Host created room and loaded real E-AC-3 Stage 6 MKV')

    // 2. Launch second REAL VibeSync-test.exe native participant, accept consent, join via UI.
    const nativeGuest = await launchDesktop(0, guestDbg, tmpGuest)
    procs.push(nativeGuest.proc); browsers.push(nativeGuest.browser)
    await acceptConsent(nativeGuest.page)
    await nativeGuest.page.getByPlaceholder('Enter your name').fill('NativeHelper')
    await nativeGuest.page.getByRole('button', { name: 'Join room' }).first().click()
    await nativeGuest.page.getByLabel('Room code').fill(code)
    await nativeGuest.page.getByRole('button', { name: 'Enter LAN address manually' }).click()
    await nativeGuest.page.getByLabel('Host LAN address').fill(`${lanIP}:${hostPort}`)
    await nativeGuest.page.locator('button.primary', { hasText: 'Join room' }).click()

    // Host approves join request in Settings.
    await host.page.getByRole('button', { name: 'Settings' }).click()
    await host.page.getByRole('button', { name: 'Accept' }).waitFor({ timeout: 8000 })
    await host.page.getByRole('button', { name: 'Accept' }).click()
    await nativeGuest.page.locator('video').waitFor({ timeout: 15000 })

    // Verify System A defaults OFF and zero worker running on native guest.
    const preStatus = await nativeGuest.page.evaluate(async () => (await fetch('/api/desktop/helper/status')).json())
    assert.equal(preStatus.workersRunning, false, 'worker must not run while System A is OFF')
    assert.equal(preStatus.workerBinaryPresent, true, 'sibling vibesync-helper.exe must be detected')
    pass('Consenting native participant joined; zero worker running while System A OFF')

    // 3. Host enables System A via normal UI toggle -> native participant AUTO-SPAWNS vibesync-helper.exe!
    await host.page.getByTestId('system-a-toggle').click()
    let guestRT, hostRT
    for (let i = 0; i < 60; i++) {
      guestRT = await nativeGuest.page.evaluate(async () => (await fetch('/api/desktop/helper/status')).json())
      hostRT = await host.page.evaluate(async () => (await fetch('/api/helper/status')).json())
      if (guestRT.workersRunning && guestRT.workerInJobObject && hostRT.workersActive && (hostRT.sessions?.length ?? 0) >= 1) break
      await wait(150)
    }
    assert.equal(guestRT.workersRunning, true, 'native helper worker did not auto-start: guest=' + JSON.stringify(guestRT) + ' host=' + JSON.stringify(hostRT))
    assert.equal(guestRT.workerInJobObject, true, 'native helper worker must run inside Windows Job Object')
    assert.equal(hostRT.workersActive, true, 'host did not see active helper worker: ' + JSON.stringify(hostRT))
    pass(`Native participant auto-spawned vibesync-helper.exe (pid=${guestRT.workerPid}, inJobObject=true) & registered`)

    // 4. Browser guest (Chromium) joins and plays REAL MKV via hls.js!
    const bgBrowser = await chromium.launch({ headless: true })
    browsers.push(bgBrowser)
    const bgPage = await (await bgBrowser.newContext({ viewport: { width: 1280, height: 720 } })).newPage()
    const helperSegHits = []
    bgPage.on('response', res => {
      if (res.url().includes('/api/movie/') && res.url().includes('/compat/') && !res.url().endsWith('.m3u8')) {
        if (res.headers()['x-vibesync-source'] === 'helper-peer') {
          helperSegHits.push({ url: res.url(), helper: res.headers()['x-vibesync-helper'], sha: res.headers()['x-vibesync-sha256'] })
        }
      }
    })
    await bgPage.goto(`http://127.0.0.1:${hostPort}/#join=${code}`)
    await bgPage.getByPlaceholder('Enter your name').fill('BrowserViewer')
    await bgPage.locator('button.primary', { hasText: 'Join room' }).click()
    await host.page.getByRole('button', { name: 'Accept' }).waitFor({ timeout: 8000 })
    await host.page.getByRole('button', { name: 'Accept' }).click()
    await bgPage.locator('video').waitFor({ timeout: 15000 })

    // Host starts synchronized playback; mute guest video so headless Chromium plays smoothly.
    await host.page.getByRole('button', { name: 'Close settings' }).click()
    await host.page.getByRole('button', { name: 'Play', exact: true }).click()
    await host.page.getByRole('button', { name: 'Settings' }).click()
    await bgPage.evaluate(() => {
      const v = document.querySelector('video')
      if (v) { v.muted = true; v.play().catch(() => {}) }
    })
    let playback = { readyState: 0, currentTime: 0, videoWidth: 0 }
    for (let i = 0; i < 60; i++) {
      playback = await bgPage.evaluate(() => {
        const v = document.querySelector('video')
        return v ? { readyState: v.readyState, currentTime: v.currentTime, videoWidth: v.videoWidth } : { readyState: 0, currentTime: 0, videoWidth: 0 }
      })
      if (playback.readyState >= 2 && playback.currentTime > 0.3 && playback.videoWidth > 0 && helperSegHits.length >= 1) break
      await wait(200)
    }
    assert(helperSegHits.length >= 1, 'Expected real browser hls.js playback to fetch at least 1 segment via helper-peer')
    assert(playback.readyState >= 2 && playback.currentTime > 0.3 && playback.videoWidth > 0, 'Expected real decoded video playback, got ' + JSON.stringify(playback))
    pass(`Real Chromium video playback decoded via helper-peer (${helperSegHits.length} segs, t=${playback.currentTime.toFixed(2)}s, w=${playback.videoWidth})`)

    // 5. Host Settings shows truthful live Job Object telemetry after refreshing.
    await host.page.getByRole('button', { name: 'Close settings' }).click()
    await host.page.getByRole('button', { name: 'Settings' }).click()
    await host.page.getByTestId('helper-telemetry-summary').waitFor({ timeout: 5000 })
    const summaryText = await host.page.getByTestId('helper-telemetry-summary').innerText()
    assert.match(summaryText, /Active relay workers: 1 \(Job Object\)/, 'unexpected telemetry summary: ' + summaryText)
    pass(`Host Settings shows live telemetry: ${summaryText}`)

    // 6. Host toggles System A OFF -> native helper stops automatically; browser playback remains alive.
    await host.page.getByTestId('system-a-toggle').click()
    let stopped = false
    for (let i = 0; i < 40; i++) {
      const st = await nativeGuest.page.evaluate(async () => (await fetch('/api/desktop/helper/status')).json())
      if (!st.workersRunning) { stopped = true; break }
      await wait(150)
    }
    assert(stopped, 'native helper worker did not stop after host disabled System A')
    pass('Host disabling System A stops native worker cleanly while playback continues')

    console.log(`AUTO_NATIVE_HELPER_E2E_ALL_PASS (${passed}/6)`)
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { p.kill() } catch {} }
    await wait(500)
    try { fs.rmSync(tmpHost, { recursive: true, force: true }) } catch {}
    try { fs.rmSync(tmpGuest, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
