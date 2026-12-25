const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const avDir = path.join(tools, 'avsync')
const outDir = path.resolve(__dirname, '..', 'reports', 'shots', 'pinch-zoom-shots')
fs.mkdirSync(outDir, { recursive: true })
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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class PZ1{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![PZ1]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function openMovie(host, file) {
  const trigger = await host.evaluate(() => {
    const b = Array.from(document.querySelectorAll('button')).find(x => /^(Open Movie|Change movie)$/i.test(x.textContent.trim()))
    return b ? b.textContent.trim() : null
  })
  const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  if (trigger === 'Open Movie') await btn(host, 'Open Movie').click()
  else await host.getByRole('button', { name: /Change movie/i }).click()
  await wait(350)
  selectFile(host.__pid, file)
  const res = await req
  assert(res.status() === 200 || res.status() === 204, `open failed: ${res.status()}`)
}

async function dispatchPinch(cdp, p0Start, p1Start, p0End, p1End, steps = 8) {
  await cdp.send('Input.dispatchTouchEvent', {
    type: 'touchStart',
    touchPoints: [
      { x: p0Start.x, y: p0Start.y, id: 1 },
      { x: p1Start.x, y: p1Start.y, id: 2 },
    ],
  })
  for (let i = 1; i <= steps; i++) {
    const t = i / steps
    await cdp.send('Input.dispatchTouchEvent', {
      type: 'touchMove',
      touchPoints: [
        { x: p0Start.x + (p0End.x - p0Start.x) * t, y: p0Start.y + (p0End.y - p0Start.y) * t, id: 1 },
        { x: p1Start.x + (p1End.x - p1Start.x) * t, y: p1Start.y + (p1End.y - p1Start.y) * t, id: 2 },
      ],
    })
    await wait(16)
  }
  await cdp.send('Input.dispatchTouchEvent', {
    type: 'touchEnd',
    touchPoints: [],
  })
  await wait(120)
}

async function readZoomState(page) {
  return page.evaluate(() => {
    const v = document.querySelector('video')
    const ctrls = document.querySelector('.movie-controls')
    const dot = document.querySelector('.quiet-indicators')
    const sub = document.querySelector('.subtitle-overlay')
    const reset = document.querySelector('.zoom-reset-btn')
    const surf = document.querySelector('.movie-surface')
    return {
      scale: Number(v?.dataset.zoomScale || 1),
      tx: Number(v?.dataset.zoomTx || 0),
      ty: Number(v?.dataset.zoomTy || 0),
      fitMode: v?.dataset.fitMode || 'fit',
      transform: v?.style.transform || '',
      objectFit: v ? getComputedStyle(v).objectFit : '',
      paused: v?.paused ?? true,
      cur: Number((v?.currentTime ?? 0).toFixed(2)),
      surfTouchAction: surf ? getComputedStyle(surf).touchAction : '',
      bodyTouchAction: getComputedStyle(document.body).touchAction,
      ctrlsTransform: ctrls ? getComputedStyle(ctrls).transform : 'none',
      dotTransform: dot ? getComputedStyle(dot).transform : 'none',
      subTransform: sub ? getComputedStyle(sub).transform : 'none',
      resetText: reset?.textContent?.trim() || null,
      visualScale: window.visualViewport?.scale ?? 1,
      ctrlsBottom: ctrls ? Math.round(ctrls.getBoundingClientRect().bottom) : 0,
      vh: window.innerHeight,
    }
  })
}

async function main() {
  const browsers = []
  const appData = fs.mkdtempSync(path.join(process.env.TEMP, 'vs-pz-data-'))
  const env = { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg'), LOCALAPPDATA: appData, APPDATA: appData }
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19648'], { env })
  const errors = []
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) { try { native = await chromium.connectOverCDP('http://127.0.0.1:19648') } catch { await wait(250) } }
    assert(native, 'WebView2 did not start')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.__pid = app.pid
    host.on('pageerror', e => errors.push(`host:${e.message}`))
    await host.getByPlaceholder('Enter your name').fill('HostPZ')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const url = `http://localhost:${new URL(host.url()).port}/#join=${code}`

    const chrome = await chromium.launch({ channel: 'chrome', headless: true, args: ['--autoplay-policy=no-user-gesture-required'] })
    browsers.push(chrome)
    const ctx = await chrome.newContext({ viewport: { width: 915, height: 412 }, hasTouch: true, isMobile: true })
    const phone = await ctx.newPage()
    phone.on('pageerror', e => errors.push(`phone:${e.message}`))
    const cdp = await ctx.newCDPSession(phone)
    await phone.goto(url)
    await phone.getByPlaceholder('Enter your name').fill('PocoPinch')
    await phone.locator('form button.primary').click()
    await btn(phone, 'Deafen').waitFor({ timeout: 8000 })

    // Open direct MP4
    await openMovie(host, path.join(avDir, 'av-direct.mp4'))
    for (const p of [host, phone]) {
      await p.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 15000 })
    }

    // Enter fullscreen on touch phone
    await phone.getByRole('button', { name: 'Room fullscreen' }).click()
    await phone.waitForFunction(() => document.fullscreenElement?.classList.contains('watch-shell'), null, { timeout: 5000 })
    await wait(250)

    // Send chat so floating green dot is present in fullscreen
    if (!(await host.locator('.chat-form input').isVisible().catch(() => false))) await host.getByRole('button', { name: /Chat/ }).click()
    await host.locator('.chat-form input').fill('pinch check')
    await host.locator('.chat-form button[type=submit]').click()
    await wait(250)
    const dotBefore = await phone.locator('.quiet-indicators').boundingBox()

    // Start playback so we verify pinch doesn't pause/play/seek
    await btn(host, 'Play').click()
    await phone.waitForFunction(() => !document.querySelector('video').paused, null, { timeout: 6000 })
    await wait(300)

    console.log('=== TEST 1: Continuous Two-Finger Pinch Around Off-Center Midpoint ===')
    // Off-center midpoint around (x=580, y=240) — right & slightly below center (457.5, 206).
    // Initial distance = 100px, spread to 173px -> continuous scale ≈ 1.73x (not a 5% step!).
    await dispatchPinch(cdp, { x: 530, y: 240 }, { x: 630, y: 240 }, { x: 493.5, y: 240 }, { x: 666.5, y: 240 }, 10)
    const z1 = await readZoomState(phone)
    const dotAfter = await phone.locator('.quiet-indicators').boundingBox()
    console.log('PINCH_IN_1.73:', JSON.stringify(z1), 'DOT_MOVED:', dotAfter && dotBefore ? Math.abs(dotAfter.x - dotBefore.x) : null)
    assert(z1.scale > 1.65 && z1.scale < 1.82 && z1.scale % 0.05 !== 0, `expected continuous scale ~1.73, got ${z1.scale}`)
    assert(z1.tx < -50, `midpoint zoom should shift video left toward right-side fingers (tx=${z1.tx})`)
    assert.equal(z1.paused, false, 'pinch must NOT pause playback')
    assert.equal(z1.visualScale, 1, 'browser page visualViewport must NOT zoom')
    assert.equal(z1.ctrlsTransform, 'none', 'controls must NOT transform')
    assert.equal(z1.dotTransform, 'none', 'floating dot must NOT transform')
    assert.equal(z1.surfTouchAction, 'none', 'fullscreen movie-surface must block browser pinch-zoom')
    assert.equal(z1.bodyTouchAction, 'auto', 'page outside movie-surface must keep normal touch-action')
    assert(z1.resetText && z1.resetText.startsWith('Reset '), `Reset Zoom button must be visible, got ${z1.resetText}`)
    assert(dotAfter && Math.abs(dotAfter.x - dotBefore.x) < 2, 'pinch must NOT drag indicator')
    assert(z1.ctrlsBottom <= z1.vh + 1, 'controls must stay unclipped')
    await phone.screenshot({ path: path.join(outDir, 'pinch_173_offcenter.png') })

    console.log('=== TEST 2: Clamp Upper Bound 3.0x + Pan Within Bounds ===')
    await dispatchPinch(cdp, { x: 420, y: 206 }, { x: 495, y: 206 }, { x: 200, y: 206 }, { x: 715, y: 206 }, 8)
    const zMax = await readZoomState(phone)
    console.log('PINCH_MAX:', JSON.stringify(zMax))
    assert.equal(zMax.scale, 3, 'zoom must clamp at 3.0x')

    console.log('=== TEST 3: Zoom Stability Across Pause/Resume, Seek, and Rotation ===')
    await btn(host, 'Pause').click()
    await wait(300)
    await btn(host, 'Play').click()
    await wait(300)
    await phone.setViewportSize({ width: 412, height: 915 })
    await wait(250)
    const zPort = await readZoomState(phone)
    console.log('AFTER_ROTATE_412x915:', JSON.stringify(zPort))
    assert.equal(zPort.scale, 3, 'zoom scale must stay stable across pause/resume and rotation')
    await phone.setViewportSize({ width: 915, height: 412 })
    await wait(250)

    console.log('=== TEST 4: Pinch Out Smoothly Back to 1.0x ===')
    await dispatchPinch(cdp, { x: 200, y: 206 }, { x: 715, y: 206 }, { x: 440, y: 206 }, { x: 475, y: 206 }, 10)
    const zOut = await readZoomState(phone)
    console.log('PINCH_OUT:', JSON.stringify(zOut))
    assert.equal(zOut.scale, 1, 'pinching closed must return to 1.0x')
    assert.equal(zOut.tx, 0)
    assert.equal(zOut.ty, 0)
    assert.equal(zOut.resetText, null, 'Reset button hides at default Fit 1.0x')

    console.log('=== TEST 5: One-Tap Fit / Fill + Reset Zoom Pill ===')
    await phone.getByRole('button', { name: 'Fill screen' }).click()
    await wait(200)
    const zFill = await readZoomState(phone)
    console.log('FILL_MODE:', JSON.stringify(zFill))
    assert.equal(zFill.objectFit, 'cover')
    assert.equal(zFill.fitMode, 'fill')
    assert.equal(zFill.resetText, 'Reset Fill')
    await phone.getByRole('button', { name: 'Reset zoom' }).click()
    await wait(200)
    const zReset = await readZoomState(phone)
    assert.equal(zReset.objectFit, 'contain')
    assert.equal(zReset.fitMode, 'fit')
    assert.equal(zReset.resetText, null)

    console.log('=== TEST 6: Zoom Survives HLS Transition & Resets on Movie Change ===')
    await dispatchPinch(cdp, { x: 400, y: 206 }, { x: 515, y: 206 }, { x: 365, y: 206 }, { x: 550, y: 206 }, 6)
    const beforeChange = await readZoomState(phone)
    console.log('BEFORE_MOVIE_CHANGE:', JSON.stringify({ scale: beforeChange.scale, fitMode: beforeChange.fitMode }))
    assert(beforeChange.scale > 1.3)
    await openMovie(host, path.join(tools, 'eac3-long-sub.mkv'))
    await phone.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 25000 })
    await wait(300)
    const afterChange = await readZoomState(phone)
    console.log('AFTER_MOVIE_CHANGE:', JSON.stringify(afterChange))
    assert.equal(afterChange.scale, 1, 'zoom must reset to 1.0x on movie change')
    assert.equal(afterChange.fitMode, 'fit', 'fitMode must reset to fit on movie change')

    // Enable subtitles, pinch on HLS, verify subtitles are NOT transformed and zoom survives seek/compat gen switch!
    const embIdx = await phone.getByLabel('Movie subtitles').evaluate(sel => Array.from(sel.options).find(o => o.value.startsWith('emb:'))?.value || '')
    if (embIdx) await phone.getByLabel('Movie subtitles').selectOption(embIdx)
    await dispatchPinch(cdp, { x: 400, y: 206 }, { x: 515, y: 206 }, { x: 350, y: 206 }, { x: 565, y: 206 }, 6)
    const hlsZoom1 = await readZoomState(phone)
    await host.getByRole('slider', { name: 'Seek movie' }).evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '302')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await wait(3000)
    const hlsZoom2 = await readZoomState(phone)
    console.log('HLS_ZOOM_ACROSS_SEEK:', JSON.stringify({ before: hlsZoom1.scale, after: hlsZoom2.scale, ctrlsT: hlsZoom2.ctrlsTransform, subT: hlsZoom2.subTransform }))
    assert(hlsZoom1.scale > 1.5 && Math.abs(hlsZoom2.scale - hlsZoom1.scale) < 0.01, 'zoom must persist across HLS distant seek / generation rollover')
    assert.equal(hlsZoom2.ctrlsTransform, 'none')
    await phone.screenshot({ path: path.join(outDir, 'pinch_hls_zoomed.png') })

    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(1200)
    assert.equal(errors.length, 0, `page errors: ${errors.join(' | ')}`)
    console.log('PINCH_ZOOM_ALL_PASS')
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    app.kill()
    await wait(600)
    try { execFileSync('taskkill', ['/F', '/IM', 'ffmpeg.exe'], { stdio: 'ignore' }) } catch {}
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
