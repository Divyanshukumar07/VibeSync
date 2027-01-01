const assert = require('node:assert/strict')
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

let appPid = 0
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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CUScrub{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CUScrub]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function openMovie(host, filePath) {
  const trigger = host.getByRole('button', { name: /^(Open Movie|Change Movie|Choose Another Movie)$/i }).first()
  await trigger.waitFor({ timeout: 10000 })
  const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  await trigger.click()
  await wait(350)
  selectFile(appPid, filePath)
  await req
}

const initProbe = () => {
  const frames = []
  const sentSeeks = []
  let active = false
  let t0 = 0
  let lastVal = null
  let lastFill = null
  const origSend = WebSocket.prototype.send
  WebSocket.prototype.send = function (data) {
    if (active) {
      try {
        const obj = JSON.parse(data)
        if (obj.action === 'seek') sentSeeks.push({ t: +(performance.now() - t0).toFixed(1), pos: obj.position })
      } catch {}
    }
    return origSend.apply(this, arguments)
  }
  const origSet = Object.getOwnPropertyDescriptor(HTMLMediaElement.prototype, 'currentTime')?.set
  const currentTimeWrites = []
  if (origSet) {
    Object.defineProperty(HTMLMediaElement.prototype, 'currentTime', {
      configurable: true,
      get: Object.getOwnPropertyDescriptor(HTMLMediaElement.prototype, 'currentTime').get,
      set(val) {
        if (active) currentTimeWrites.push({ t: +(performance.now() - t0).toFixed(1), to: +Number(val).toFixed(3) })
        return origSet.call(this, val)
      },
    })
  }
  const tick = () => {
    if (active) {
      const s = document.querySelector('input[aria-label="Seek movie"]')
      const fill = document.querySelector('.seek-played-fill')
      const r = s?.getBoundingClientRect()
      const val = s ? +s.value : null
      const max = s ? +s.max : 0
      const fillPct = fill ? +(parseFloat(fill.style.width || '0')).toFixed(2) : null
      const thumbX = r && max > 0 && val !== null ? +(r.left + 7 + Math.max(0, Math.min(1, val / max)) * Math.max(0, r.width - 14)).toFixed(1) : null
      if (val !== lastVal || fillPct !== lastFill) {
        frames.push({ t: +(performance.now() - t0).toFixed(1), val, fillPct, thumbX })
        lastVal = val
        lastFill = fillPct
      }
    }
    requestAnimationFrame(tick)
  }
  requestAnimationFrame(tick)
  window.__verifyScrub = {
    start() {
      frames.length = 0
      sentSeeks.length = 0
      currentTimeWrites.length = 0
      t0 = performance.now()
      lastVal = null
      lastFill = null
      active = true
    },
    mark(label) {
      const s = document.querySelector('input[aria-label="Seek movie"]')
      const fill = document.querySelector('.seek-played-fill')
      return { label, t: +(performance.now() - t0).toFixed(1), val: s ? +s.value : null, fillPct: fill ? parseFloat(fill.style.width || '0') : null }
    },
    stop() {
      active = false
      const s = document.querySelector('input[aria-label="Seek movie"]')
      const v = document.querySelector('video')
      return {
        max: s ? +s.max : 0,
        finalVal: s ? +s.value : null,
        paused: v ? v.paused : null,
        fullscreen: Boolean(document.fullscreenElement),
        frames: frames.slice(),
        sentSeeks: sentSeeks.slice(),
        currentTimeWrites: currentTimeWrites.slice(),
      }
    },
  }
}

function findReverseJumps(frames, direction, tolSec) {
  const jumps = []
  for (let i = 1; i < frames.length; i++) {
    if (frames[i].val === null || frames[i - 1].val === null) continue
    const dv = frames[i].val - frames[i - 1].val
    if (direction === 'forward' && dv < -tolSec) jumps.push({ from: frames[i - 1], to: frames[i], dv: +dv.toFixed(2) })
    if (direction === 'backward' && dv > tolSec) jumps.push({ from: frames[i - 1], to: frames[i], dv: +dv.toFixed(2) })
  }
  return jumps
}

async function hostSeek(host, pos) {
  await host.getByLabel('Seek movie').evaluate((el, val) => {
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
    setter.call(el, String(val))
    el.dispatchEvent(new Event('input', { bubbles: true }))
    el.dispatchEvent(new Event('change', { bubbles: true }))
  }, pos)
}

async function setHostState(host, guest, pos, playing) {
  await hostSeek(host, pos)
  const btn = host.getByRole('button', { name: playing ? 'Play' : 'Pause', exact: true })
  if (await btn.count()) await btn.click()
  await guest.waitForFunction(({ target, wantPlaying }) => {
    const v = document.querySelector('video')
    const s = document.querySelector('input[aria-label="Seek movie"]')
    if (!v || !s || v.seeking || v.readyState < 2) return false
    const max = Number(s.max) || 1
    const val = Number(s.value)
    const tol = Math.max(3, max * 0.04)
    return Math.abs(val - target) <= tol && v.paused === !wantPlaying
  }, { target: pos, wantPlaying: playing }, { timeout: 15000 }).catch(() => {})
  await wait(250)
}

async function runSuiteForMovie(suiteName, filePath, host, browser, lanBase) {
  console.log(`\n=== SUITE: ${suiteName} (${path.basename(filePath)}) ===`)
  await openMovie(host, filePath)
  await host.waitForFunction(() => {
    const s = document.querySelector('input[aria-label="Seek movie"]')
    return s && Number(s.max) > 10
  }, null, { timeout: 30000 })

  const code = (await host.getByTestId('room-code').innerText()).trim()
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
  const page = await ctx.newPage()
  await page.addInitScript(initProbe)
  await page.goto(`${lanBase}/#join=${code}`, { waitUntil: 'domcontentloaded' })
  await page.getByPlaceholder('Enter your name').fill(`Guest-${suiteName}`)
  await page.getByRole('button', { name: 'Join room' }).click()
  await page.waitForSelector('input[aria-label="Seek movie"]:not(:disabled)', { timeout: 25000 })
  await page.waitForFunction(() => {
    const v = document.querySelector('video')
    const s = document.querySelector('input[aria-label="Seek movie"]')
    return v && v.readyState >= 2 && s && Number(s.max) > 10
  }, null, { timeout: 30000 })

  const slider = page.getByLabel('Seek movie')
  const box = await slider.boundingBox()
  const max = Number(await slider.getAttribute('max'))
  const tol = Math.max(0.4, max * 0.015)
  const xAt = frac => box.x + 7 + Math.max(0, Math.min(1, frac)) * Math.max(1, box.width - 14)
  const yMid = box.y + box.height / 2

  // 1. Forward click-to-seek (paused)
  await setHostState(host, page, Math.round(max * 0.12), false)
  await page.evaluate(() => window.__verifyScrub.start())
  await page.mouse.click(xAt(0.62), yMid)
  await wait(1400)
  let d = await page.evaluate(() => window.__verifyScrub.stop())
  let jumps = findReverseJumps(d.frames, 'forward', tol)
  assert.equal(jumps.length, 0, `${suiteName} forward click jumped backward: ${JSON.stringify(jumps)} frames=${JSON.stringify(d.frames)}`)
  assert(Math.abs(d.finalVal - max * 0.62) < Math.max(1.5, max * 0.05), `${suiteName} forward click missed target: ${d.finalVal} vs ${(max * 0.62).toFixed(1)}`)
  console.log(`PASS | ${suiteName} forward click-to-seek | final=${d.finalVal.toFixed(1)}s seeks=${d.sentSeeks.length} jumps=0`)

  // 2. Backward click-to-seek (playing) + must stay playing
  await setHostState(host, page, Math.round(max * 0.72), true)
  await page.evaluate(() => window.__verifyScrub.start())
  await page.mouse.click(xAt(0.18), yMid)
  await wait(1400)
  d = await page.evaluate(() => window.__verifyScrub.stop())
  jumps = findReverseJumps(d.frames, 'backward', tol)
  assert.equal(jumps.length, 0, `${suiteName} backward click jumped forward: ${JSON.stringify(jumps)} frames=${JSON.stringify(d.frames)}`)
  assert.equal(d.paused, false, `${suiteName} backward click unexpectedly paused video`)
  console.log(`PASS | ${suiteName} backward click-to-seek (playing) | final=${d.finalVal.toFixed(1)}s seeks=${d.sentSeeks.length} jumps=0 paused=false`)

  // 3. Continuous forward drag + fullscreen stays active + no per-move seeks
  await setHostState(host, page, Math.round(max * 0.12), true)
  await page.getByRole('button', { name: 'Room fullscreen' }).click()
  await page.waitForFunction(() => Boolean(document.fullscreenElement), null, { timeout: 5000 })
  await wait(250)
  const fsBox = await page.getByLabel('Seek movie').boundingBox()
  const fsX = frac => fsBox.x + 7 + Math.max(0, Math.min(1, frac)) * Math.max(1, fsBox.width - 14)
  const fsY = fsBox.y + fsBox.height / 2
  await page.evaluate(() => window.__verifyScrub.start())
  await page.mouse.move(fsX(0.15), fsY)
  await page.mouse.down()
  for (let i = 1; i <= 20; i++) {
    await page.mouse.move(fsX(0.15 + 0.55 * (i / 20)), fsY)
    await wait(20)
  }
  const midDragCheck = await page.evaluate(() => window.__verifyScrub.mark('before-up'))
  await page.mouse.up()
  await wait(1500)
  d = await page.evaluate(() => window.__verifyScrub.stop())
  jumps = findReverseJumps(d.frames, 'forward', tol)
  assert.equal(jumps.length, 0, `${suiteName} forward drag jumped backward: ${JSON.stringify(jumps)} frames=${JSON.stringify(d.frames)}`)
  assert.equal(d.sentSeeks.length, 1, `${suiteName} expected 1 seek on release, got ${d.sentSeeks.length}`)
  assert.equal(d.fullscreen, true, `${suiteName} scrubbing exited fullscreen`)
  assert.equal(d.paused, false, `${suiteName} scrubbing paused playback`)
  console.log(`PASS | ${suiteName} continuous forward drag in fullscreen | mid=${midDragCheck.val?.toFixed(1)}s final=${d.finalVal.toFixed(1)}s seeks=${d.sentSeeks.length} fs=true paused=false jumps=0`)
  await page.getByRole('button', { name: 'Room fullscreen' }).click()
  await wait(200)

  // 4. Continuous backward drag (long-distance)
  await setHostState(host, page, Math.round(max * 0.85), true)
  await page.evaluate(() => window.__verifyScrub.start())
  await page.mouse.move(xAt(0.84), yMid)
  await page.mouse.down()
  for (let i = 1; i <= 20; i++) {
    await page.mouse.move(xAt(0.84 - 0.70 * (i / 20)), yMid)
    await wait(20)
  }
  await page.mouse.up()
  await wait(1500)
  d = await page.evaluate(() => window.__verifyScrub.stop())
  jumps = findReverseJumps(d.frames, 'backward', tol)
  assert.equal(jumps.length, 0, `${suiteName} backward drag jumped forward: ${JSON.stringify(jumps)} frames=${JSON.stringify(d.frames)}`)
  assert.equal(d.sentSeeks.length, 1, `${suiteName} expected 1 seek on release, got ${d.sentSeeks.length}`)
  console.log(`PASS | ${suiteName} long backward drag | final=${d.finalVal.toFixed(1)}s seeks=${d.sentSeeks.length} jumps=0`)

  // 5. Stale host sync arriving mid-drag MUST NOT move thumb away from preview
  await setHostState(host, page, Math.round(max * 0.20), true)
  await page.evaluate(() => window.__verifyScrub.start())
  await page.mouse.move(xAt(0.20), yMid)
  await page.mouse.down()
  for (let i = 1; i <= 10; i++) {
    await page.mouse.move(xAt(0.20 + 0.45 * (i / 10)), yMid)
    await wait(20)
  }
  const lockedBeforeSync = await page.evaluate(() => window.__verifyScrub.mark('locked-before-host-sync'))
  await hostSeek(host, Math.round(max * 0.05))
  await wait(350)
  const lockedAfterSync = await page.evaluate(() => window.__verifyScrub.mark('locked-after-host-sync'))
  assert(Math.abs(lockedAfterSync.val - lockedBeforeSync.val) < 0.2, `${suiteName} host sync moved thumb during drag: ${lockedBeforeSync.val} -> ${lockedAfterSync.val}`)
  await page.mouse.up()
  await wait(1500)
  d = await page.evaluate(() => window.__verifyScrub.stop())
  jumps = findReverseJumps(d.frames, 'forward', tol)
  assert.equal(jumps.length, 0, `${suiteName} mid-drag host sync caused post-release jump: ${JSON.stringify(jumps)}`)
  assert.equal(d.sentSeeks.length, 1, `${suiteName} expected 1 seek on release after host sync`)
  assert(d.currentTimeWrites.every(w => w.t >= lockedAfterSync.t), `${suiteName} video.currentTime was written during active drag: ${JSON.stringify(d.currentTimeWrites)}`)
  console.log(`PASS | ${suiteName} host sync mid-drag ignored | locked=${lockedBeforeSync.val?.toFixed(1)}s->${lockedAfterSync.val?.toFixed(1)}s final=${d.finalVal.toFixed(1)}s jumps=0`)

  // 6. Pointercancel must cancel safely without sending a seek
  await setHostState(host, page, Math.round(max * 0.25), false)
  await page.evaluate(() => window.__verifyScrub.start())
  const cancelledTarget = await slider.evaluate(el => {
    const r = el.getBoundingClientRect()
    const x = r.left + r.width * 0.7
    const y = r.top + r.height / 2
    el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 7, pointerType: 'touch', clientX: x, clientY: y, button: 0 }))
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
    setter.call(el, String(Number(el.max) * 0.7))
    el.dispatchEvent(new Event('input', { bubbles: true }))
    el.dispatchEvent(new PointerEvent('pointercancel', { bubbles: true, pointerId: 7, pointerType: 'touch' }))
    return Number(el.value)
  })
  await wait(250)
  d = await page.evaluate(() => window.__verifyScrub.stop())
  assert.equal(d.sentSeeks.length, 0, `${suiteName} pointercancel must not emit seek`)
  assert(Math.abs(d.finalVal - max * 0.25) < Math.max(1.5, max * 0.08), `${suiteName} pointercancel did not restore synced position: ${d.finalVal} (cancelledTarget=${cancelledTarget})`)
  console.log(`PASS | ${suiteName} pointercancel restores cleanly | seeks=0 final=${d.finalVal.toFixed(1)}s`)

  await ctx.close()

  // 7. Mobile touch scrubbing (real CDP touch events in 390x844 touch context)
  const mCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  const mPage = await mCtx.newPage()
  await mPage.addInitScript(initProbe)
  await mPage.goto(`${lanBase}/#join=${code}`, { waitUntil: 'domcontentloaded' })
  await mPage.getByPlaceholder('Enter your name').fill(`Touch-${suiteName}`)
  await mPage.getByRole('button', { name: 'Join room' }).tap()
  await mPage.waitForSelector('input[aria-label="Seek movie"]:not(:disabled)', { timeout: 25000 })
  await mPage.waitForFunction(() => {
    const v = document.querySelector('video')
    const s = document.querySelector('input[aria-label="Seek movie"]')
    return v && v.readyState >= 2 && s && Number(s.max) > 10
  }, null, { timeout: 30000 })
  await setHostState(host, mPage, Math.round(max * 0.15), true)
  const mBox = await mPage.getByLabel('Seek movie').boundingBox()
  const mx = frac => mBox.x + 7 + Math.max(0, Math.min(1, frac)) * Math.max(1, mBox.width - 14)
  const my = mBox.y + mBox.height / 2
  const cdp = await mCtx.newCDPSession(mPage)
  await mPage.evaluate(() => window.__verifyScrub.start())
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: mx(0.18), y: my, id: 1 }] })
  for (let i = 1; i <= 12; i++) {
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: mx(0.18 + 0.55 * (i / 12)), y: my, id: 1 }] })
    await wait(25)
  }
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  await wait(1500)
  d = await mPage.evaluate(() => window.__verifyScrub.stop())
  jumps = findReverseJumps(d.frames, 'forward', tol)
  assert.equal(jumps.length, 0, `${suiteName} touch scrub jumped backward: ${JSON.stringify(jumps)} frames=${JSON.stringify(d.frames)}`)
  assert.equal(d.paused, false, `${suiteName} touch scrub paused playback`)
  assert(d.finalVal > max * 0.60, `${suiteName} touch scrub did not reach dragged end: ${d.finalVal}`)
  console.log(`PASS | ${suiteName} mobile touch scrubbing | final=${d.finalVal.toFixed(1)}s seeks=${d.sentSeeks.length} jumps=0 paused=false`)
  await mCtx.close()
}

async function main() {
  process.env.VIBESYNC_FFMPEG_DIR = path.join(root, '.tools', 'ffmpeg')
  const dbg = await freePort()
  const app = spawn(path.join(root, 'bin', 'VibeSync-test.exe'), ['-port', '0', '-debug-port', String(dbg)], { env: process.env, stdio: 'pipe' })
  appPid = app.pid
  let native, browser
  try {
    for (let i = 0; i < 80; i++) {
      try { native = await chromium.connectOverCDP(`http://127.0.0.1:${dbg}`); break } catch { await wait(250) }
    }
    assert(native, 'Desktop host did not expose CDP')
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('HostScrubTest')
    await host.getByRole('switch').uncheck()
    await host.getByRole('button', { name: 'Create room', exact: true }).click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const httpPort = new URL(host.url()).port
    const lanBase = `http://127.0.0.1:${httpPort}`
    await host.getByRole('button', { name: /^Settings(?:,|$)/ }).click()
    const ctrlBox = host.getByLabel('Everyone can control playback')
    if (!(await ctrlBox.isChecked())) {
      await ctrlBox.click()
      await host.waitForFunction(() => {
        const l = Array.from(document.querySelectorAll('label')).find(x => x.textContent?.includes('Everyone can control playback'))
        return l?.querySelector('input')?.checked === true
      }, null, { timeout: 5000 })
    }
    await host.getByRole('button', { name: 'Close settings', exact: true }).click()

    browser = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })

    await runSuiteForMovie('direct-mp4', path.join(root, '.tools', 'movie.mp4'), host, browser, lanBase)
    await runSuiteForMovie('compat-hls-mkv', path.join(root, '.tools', 'eac3-long.mkv'), host, browser, lanBase)
    console.log('\nSCRUBBING_REGRESSION_ALL_PASS (14/14)')
  } finally {
    await browser?.close()
    await native?.close()
    app.kill()
  }
}

main().catch(err => { console.error(err); process.exit(1) })
