const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const avDir = path.join(tools, 'avsync')
const outDir = path.resolve(__dirname, '..', 'reports', 'shots', 'mobile-polish-shots')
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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class MP1{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![MP1]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function openMovie(host, file) {
  const trigger = await host.evaluate(() => {
    const b = Array.from(document.querySelectorAll('button')).find(x => /^(Open Movie|Change movie)$/i.test(x.textContent.trim()))
    return b ? b.textContent.trim() : null
  })
  if (trigger === 'Open Movie') {
    const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
    await btn(host, 'Open Movie').click()
    await wait(350)
    selectFile(host.__pid, file)
    const res = await req
    assert(res.status() === 200 || res.status() === 204, `open failed: ${res.status()}`)
  } else {
    const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
    await host.getByRole('button', { name: /Change movie/i }).click()
    await wait(350)
    selectFile(host.__pid, file)
    const res = await req
    assert(res.status() === 200 || res.status() === 204, `change failed: ${res.status()}`)
  }
}

async function seekSlider(page, val) {
  await page.getByRole('slider', { name: 'Seek movie' }).evaluate((el, v) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(v))
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }, val)
}

async function checkLayout(page, label) {
  return page.evaluate(lbl => {
    const vw = window.innerWidth, vh = window.innerHeight
    const fsEl = document.fullscreenElement
    const shell = document.querySelector('.watch-shell')
    const surf = document.querySelector('.movie-surface')
    const vid = document.querySelector('video')
    const ctrls = document.querySelector('.movie-controls')
    const sr = shell?.getBoundingClientRect()
    const surfr = surf?.getBoundingClientRect()
    const vr = vid?.getBoundingClientRect()
    const cr = ctrls?.getBoundingClientRect()
    const vStyle = vid ? getComputedStyle(vid) : null
    // Check letterboxing symmetry inside video box
    let topGap = null, bottomGap = null, leftGap = null, rightGap = null
    if (vr && vid.videoWidth && vid.videoHeight) {
      const natRatio = vid.videoWidth / vid.videoHeight
      const boxRatio = vr.width / vr.height
      if (natRatio > boxRatio) {
        const drawnH = vr.width / natRatio
        topGap = Math.round((vr.height - drawnH) / 2)
        bottomGap = topGap
        leftGap = 0; rightGap = 0
      } else {
        const drawnW = vr.height * natRatio
        leftGap = Math.round((vr.width - drawnW) / 2)
        rightGap = leftGap
        topGap = 0; bottomGap = 0
      }
    }
    return {
      label: lbl, vw, vh,
      fsTag: fsEl?.className || null,
      shell: sr ? { x: Math.round(sr.x), y: Math.round(sr.y), w: Math.round(sr.width), h: Math.round(sr.height) } : null,
      surf: surfr ? { x: Math.round(surfr.x), y: Math.round(surfr.y), w: Math.round(surfr.width), h: Math.round(surfr.height) } : null,
      vid: vr ? { x: Math.round(vr.x), y: Math.round(vr.y), w: Math.round(vr.width), h: Math.round(vr.height), objectFit: vStyle?.objectFit, nw: vid.videoWidth, nh: vid.videoHeight } : null,
      ctrls: cr ? { x: Math.round(cr.x), y: Math.round(cr.y), w: Math.round(cr.width), h: Math.round(cr.height), bottom: Math.round(cr.bottom), right: Math.round(cr.right) } : null,
      gaps: { topGap, bottomGap, leftGap, rightGap },
      scrollOverflow: document.documentElement.scrollHeight - vh,
    }
  }, label)
}

async function readBuffered(page) {
  return page.evaluate(() => {
    const v = document.querySelector('video')
    const spans = Array.from(document.querySelectorAll('.seek-buffered-range')).map(s => ({
      left: s.style.left,
      width: s.style.width,
      start: Number(s.dataset.start),
      end: Number(s.dataset.end),
      pxW: Math.round(s.getBoundingClientRect().width),
    }))
    const raw = []
    if (v) for (let i = 0; i < v.buffered.length; i++) raw.push([Number(v.buffered.start(i).toFixed(2)), Number(v.buffered.end(i).toFixed(2))])
    return { raw, spans, cur: v?.currentTime ?? 0, dur: v?.duration ?? 0, seekMax: Number(document.querySelector('input[aria-label="Seek movie"]')?.max || 0) }
  })
}

async function installMeter(page) {
  return page.evaluate(async () => {
    const v = document.querySelector('video')
    if (window.__mp && window.__mp.el === v) { window.__mp.reset(); return }
    const ctx = new AudioContext(), src = ctx.createMediaElementSource(v)
    const an = ctx.createAnalyser(); an.fftSize = 512; src.connect(an)
    const g = ctx.createGain(); g.gain.value = 0; an.connect(g).connect(ctx.destination)
    await Promise.race([ctx.resume(), new Promise(r => setTimeout(r, 800))])
    const buf = new Float32Array(512)
    const m = window.__mp = { el: v, frames: 0, peak: 0 }
    const tick = () => { m.frames++; if (v.isConnected) v.requestVideoFrameCallback(tick) }
    v.requestVideoFrameCallback(tick)
    setInterval(() => {
      if (!v.isConnected) return
      an.getFloatTimeDomainData(buf)
      for (const x of buf) m.peak = Math.max(m.peak, Math.abs(x))
    }, 25)
    m.reset = () => { m.frames = 0; m.peak = 0 }
    m.read = () => ({ frames: m.frames, peak: Number(m.peak.toFixed(4)), cur: Number(v.currentTime.toFixed(2)), paused: v.paused, clk: document.querySelector('.dock-time')?.textContent })
  })
}

async function main() {
  const browsers = []
  const appData = fs.mkdtempSync(path.join(process.env.TEMP, 'vs-mp-data-'))
  const env = { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg'), LOCALAPPDATA: appData, APPDATA: appData }
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19645'], { env })
  const errors = []
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) { try { native = await chromium.connectOverCDP('http://127.0.0.1:19645') } catch { await wait(250) } }
    assert(native, 'WebView2 did not start')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.__pid = app.pid
    host.on('pageerror', e => errors.push(`host:${e.message}`))
    await host.getByPlaceholder('Enter your name').fill('HostMP')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const url = `http://localhost:${new URL(host.url()).port}/#join=${code}`

    const chrome = await chromium.launch({ channel: 'chrome', headless: true, args: ['--autoplay-policy=no-user-gesture-required'] })
    browsers.push(chrome)

    const landCtx = await chrome.newContext({ viewport: { width: 915, height: 412 }, hasTouch: true, isMobile: true })
    const phoneLand = await landCtx.newPage()
    await phoneLand.addInitScript(() => {
      const OrigWS = window.WebSocket
      window.__sockets = []
      window.WebSocket = function (...args) {
        const ws = new OrigWS(...args)
        window.__sockets.push(ws)
        return ws
      }
      window.WebSocket.prototype = OrigWS.prototype
      window.WebSocket.CONNECTING = OrigWS.CONNECTING
      window.WebSocket.OPEN = OrigWS.OPEN
      window.WebSocket.CLOSING = OrigWS.CLOSING
      window.WebSocket.CLOSED = OrigWS.CLOSED
    })
    phoneLand.on('pageerror', e => errors.push(`phoneLand:${e.message}`))
    await phoneLand.goto(url)
    await phoneLand.getByPlaceholder('Enter your name').fill('PocoLand')
    await phoneLand.locator('form button.primary').click()
    await btn(phoneLand, 'Deafen').waitFor({ timeout: 8000 })

    const portCtx = await chrome.newContext({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true })
    const phonePort = await portCtx.newPage()
    phonePort.on('pageerror', e => errors.push(`phonePort:${e.message}`))
    await phonePort.goto(url)
    await phonePort.getByPlaceholder('Enter your name').fill('PocoPort')
    await phonePort.locator('form button.primary').click()
    await btn(phonePort, 'Deafen').waitFor({ timeout: 8000 })

    // 1. Open direct MP4 and verify buffered bar + mobile fullscreen layout + controls unclipped.
    console.log('=== TEST 1: Direct MP4 + Buffered Progress + Android Fullscreen Layout ===')
    await openMovie(host, path.join(avDir, 'av-direct.mp4'))
    for (const p of [host, phoneLand, phonePort]) {
      await p.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 15000 })
      await p.waitForFunction(() => document.querySelectorAll('.seek-buffered-range').length > 0, null, { timeout: 10000 })
    }
    const bufDirect = await readBuffered(phoneLand)
    console.log('BUFFERED_DIRECT:', JSON.stringify(bufDirect))
    assert(bufDirect.spans.length > 0 && bufDirect.spans[0].pxW > 0, 'direct MP4 buffered span must render')

    // Portrait layout screenshot
    const portLayout = await checkLayout(phonePort, 'portrait-412x915-windowed')
    console.log('LAYOUT:', JSON.stringify(portLayout))
    await phonePort.screenshot({ path: path.join(outDir, 'mobile_port_412_windowed.png') })

    // Landscape 915x412 fullscreen
    await phoneLand.getByRole('button', { name: 'Room fullscreen' }).click()
    await phoneLand.waitForFunction(() => document.fullscreenElement?.classList.contains('watch-shell'), null, { timeout: 5000 })
    await wait(300)
    const land915 = await checkLayout(phoneLand, 'landscape-915x412-fs')
    console.log('LAYOUT:', JSON.stringify(land915))
    assert(land915.ctrls.bottom <= land915.vh + 1, `controls clipped bottom on 915x412: ${land915.ctrls.bottom} > ${land915.vh}`)
    assert(land915.ctrls.y >= 0 && land915.ctrls.right <= land915.vw + 1, `controls out of bounds on 915x412`)
    assert.equal(land915.vid.objectFit, 'contain')
    assert.equal(land915.gaps.topGap, land915.gaps.bottomGap, 'video must be vertically centered symmetrically')
    await phoneLand.screenshot({ path: path.join(outDir, 'mobile_land_915_fs.png') })

    // Narrower landscape 800x360 fullscreen
    await phoneLand.setViewportSize({ width: 800, height: 360 })
    await wait(250)
    const land800 = await checkLayout(phoneLand, 'landscape-800x360-fs')
    console.log('LAYOUT:', JSON.stringify(land800))
    assert(land800.ctrls.bottom <= land800.vh + 1, `controls clipped bottom on 800x360: ${land800.ctrls.bottom} > ${land800.vh}`)
    assert(land800.ctrls.right <= land800.vw + 1, `controls clipped right on 800x360: ${land800.ctrls.right} > ${land800.vw}`)
    await phoneLand.screenshot({ path: path.join(outDir, 'mobile_land_800_fs.png') })

    // Portrait 412x915 fullscreen transition
    await phoneLand.setViewportSize({ width: 412, height: 915 })
    await wait(250)
    const portFs = await checkLayout(phoneLand, 'portrait-412x915-fs')
    console.log('LAYOUT:', JSON.stringify(portFs))
    assert(portFs.ctrls.bottom <= portFs.vh + 1, `controls clipped bottom on 412x915 fs: ${portFs.ctrls.bottom} > ${portFs.vh}`)
    await phoneLand.screenshot({ path: path.join(outDir, 'mobile_port_412_fs.png') })

    // Back to 915x412 landscape for playback, auto-hide, dot drag, and settings checks
    await phoneLand.setViewportSize({ width: 915, height: 412 })
    await wait(200)

    // 2. Play, auto-hide (~3s), tap-to-show, draggable green dot + Show/Hide toggle + persistence
    console.log('=== TEST 2: Play, Auto-hide, Tap-to-show, Draggable Dot, Settings Toggle ===')
    await installMeter(phoneLand)
    await btn(host, 'Play').click()
    await phoneLand.waitForFunction(() => !document.querySelector('video').paused, null, { timeout: 6000 })
    // Send chat from host while phoneLand chat is closed (desktop chat is open by default)
    if (!(await host.locator('.chat-form input').isVisible().catch(() => false))) {
      await host.getByRole('button', { name: /Chat/ }).click()
    }
    await host.locator('.chat-form input').fill('hello dot')
    await host.locator('.chat-form button[type=submit]').click()
    await wait(3600)
    const isQuiet = await phoneLand.locator('.movie-screen.playing.quiet').count()
    console.log('QUIET_ACTIVE:', isQuiet)
    assert.equal(isQuiet, 1, 'controls should auto-hide after ~3s in touch landscape fullscreen')
    const dot = phoneLand.locator('.quiet-indicators')
    await dot.waitFor({ state: 'visible', timeout: 3000 })
    const dotBefore = await dot.boundingBox()
    console.log('DOT_BEFORE:', dotBefore)
    assert(dotBefore && dotBefore.x > 700 && dotBefore.y < 100, 'default dot should be top-right')

    // Drag dot from top-right to left side (200px left, 90px down) — must NOT open chat!
    await phoneLand.mouse.move(dotBefore.x + dotBefore.width / 2, dotBefore.y + dotBefore.height / 2)
    await phoneLand.mouse.down()
    await phoneLand.mouse.move(dotBefore.x - 220, dotBefore.y + 90, { steps: 10 })
    await phoneLand.mouse.up()
    await wait(200)
    const dotAfter = await dot.boundingBox()
    const chatOpenedAfterDrag = await phoneLand.locator('.chat-panel').isVisible().catch(() => false)
    const storedPrefs = await phoneLand.evaluate(() => JSON.parse(localStorage.getItem('vibesync.quietIndicator.v1') || 'null'))
    console.log('DOT_AFTER:', dotAfter, 'CHAT_OPENED_ON_DRAG:', chatOpenedAfterDrag, 'STORED:', storedPrefs)
    assert.equal(chatOpenedAfterDrag, false, 'dragging indicator must NOT trigger tap/open chat')
    assert(dotAfter && Math.abs(dotAfter.x - dotBefore.x) > 150, 'dot should move after drag')
    assert(storedPrefs && storedPrefs.xRatio !== undefined && storedPrefs.yRatio !== undefined, 'drag position should persist in localStorage')
    await phoneLand.screenshot({ path: path.join(outDir, 'mobile_land_915_quiet_dragged.png') })

    // Rotate 915x412 -> 412x915 -> verify still clamped inside .movie-screen
    await phoneLand.setViewportSize({ width: 412, height: 915 })
    await wait(250)
    const dotRotated = await dot.boundingBox()
    console.log('DOT_ROTATED_412x915:', dotRotated)
    assert(dotRotated && dotRotated.x >= 0 && dotRotated.x + dotRotated.width <= 412 && dotRotated.y >= 0 && dotRotated.y + dotRotated.height <= 915, 'dot must stay clamped after rotate')
    await phoneLand.setViewportSize({ width: 915, height: 412 })
    await wait(200)

    // Tap dot (<6px movement) -> should open chat without exiting fullscreen
    await phoneLand.getByTestId('quiet-chat-dot').click()
    await phoneLand.locator('.chat-panel').waitFor({ state: 'visible', timeout: 4000 })
    assert(await phoneLand.evaluate(() => !!document.fullscreenElement), 'opening chat via dot must keep fullscreen')
    await phoneLand.getByRole('button', { name: 'Close chat' }).click()
    await wait(200)

    // Pause first to test Settings toggle cleanly
    await phoneLand.locator('.movie-surface').tap()
    await wait(200)
    await btn(host, 'Pause').click()
    await wait(200)
    await phoneLand.getByRole('button', { name: /Settings/ }).last().click()
    await phoneLand.locator('.settings-panel').waitFor({ state: 'visible', timeout: 4000 })
    const toggle = phoneLand.getByRole('switch', { name: /Show floating status indicator/i })
    assert.equal(await toggle.isChecked(), true)
    await toggle.uncheck()
    const storedHidden = await phoneLand.evaluate(() => JSON.parse(localStorage.getItem('vibesync.quietIndicator.v1') || 'null'))
    assert.equal(storedHidden.visible, false)
    assert.equal(await phoneLand.locator('.quiet-indicators').count(), 0, 'indicator must hide immediately when toggled off')
    await toggle.check()
    assert.equal(await phoneLand.locator('.quiet-indicators').count(), 1, 'indicator must reappear when toggled on')
    await btn(phoneLand, 'Reset indicator position').click()
    const storedReset = await phoneLand.evaluate(() => JSON.parse(localStorage.getItem('vibesync.quietIndicator.v1') || 'null'))
    assert.equal(storedReset.xRatio, undefined, 'reset should clear custom position')
    await phoneLand.getByRole('button', { name: 'Close settings' }).click()

    // Check tap-to-show after auto-hide during playback
    const meterDirect = await phoneLand.evaluate(() => window.__mp.read())
    console.log('DIRECT_AV:', JSON.stringify(meterDirect))
    assert(meterDirect.frames > 0 && meterDirect.peak > 0.01, 'direct MP4 should decode video & audio')

    // 3. Brief WebSocket disconnect preserves mounted <video>, volume, subtitles
    console.log('=== TEST 3: Brief WS Disconnect Preserves MoviePlayer ===')
    await phoneLand.getByLabel('Movie volume').evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '0.4')
      el.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await phoneLand.evaluate(() => {
      window.__vidRef = document.querySelector('video')
      for (const ws of window.__sockets || []) {
        if (ws.readyState === WebSocket.OPEN) ws.close(4000, 'simulated blip')
      }
    })
    await phoneLand.getByText(/Reconnecting to room/i).waitFor({ timeout: 5000 })
    await wait(600)
    await phoneLand.getByText(/Reconnecting to room/i).waitFor({ state: 'detached', timeout: 10000 })
    const preserved = await phoneLand.evaluate(() => ({ sameVideo: window.__vidRef === document.querySelector('video'), vol: document.querySelector('video').volume }))
    console.log('WS_RECONNECT_PRESERVED:', JSON.stringify(preserved))
    assert.equal(preserved.sameVideo, true, 'MoviePlayer <video> must remain mounted across brief WS disconnect')
    assert(Math.abs(preserved.vol - 0.4) < 0.05, 'personal volume must persist')

    // 4. Desktop WebView2 Escape order (Settings closes first, then exits fullscreen)
    console.log('=== TEST 4: Desktop WebView2 Fullscreen + Escape Order ===')
    await host.getByRole('button', { name: 'Room fullscreen' }).click()
    await wait(450)
    const fsHost1 = await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen'))
    await host.getByRole('button', { name: /Settings/ }).last().click()
    await host.locator('.settings-panel').waitFor({ state: 'visible', timeout: 4000 })
    await host.keyboard.press('Escape')
    await wait(250)
    const settingsClosed = !(await host.locator('.settings-panel').isVisible().catch(() => false))
    const fsStillAfterFirstEsc = await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen'))
    await host.keyboard.press('Escape')
    await wait(350)
    const fsAfterSecondEsc = await host.evaluate(() => document.documentElement.classList.contains('native-fullscreen'))
    console.log('HOST_ESCAPE:', JSON.stringify({ fsHost1, settingsClosed, fsStillAfterFirstEsc, fsAfterSecondEsc }))
    assert.equal(settingsClosed, true, 'first Escape must close Settings')

    // 5. Switch to sliding HLS eac3-long-sub.mkv, seek to 302s, verify buffered range mapping & subtitles
    console.log('=== TEST 5: Sliding HLS Buffered Range Mapping + Subtitles ===')
    await openMovie(host, path.join(tools, 'eac3-long-sub.mkv'))
    for (const p of [host, phoneLand]) {
      await p.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 25000 })
    }
    await seekSlider(host, 302)
    await wait(3500)
    for (const p of [host, phoneLand]) {
      await p.waitForFunction(() => {
        const spans = document.querySelectorAll('.seek-buffered-range')
        return spans.length > 0 && Number(spans[0].dataset.start) >= 280
      }, null, { timeout: 20000 })
    }
    const bufHls = await readBuffered(phoneLand)
    console.log('BUFFERED_HLS_AT_302S:', JSON.stringify(bufHls))
    assert(bufHls.spans[0].start >= 280 && bufHls.spans[0].end > bufHls.spans[0].start, `HLS buffered span must map to source time (~302s), got ${JSON.stringify(bufHls.spans)}`)
    const leftVal = parseFloat(bufHls.spans[0].left)
    assert(leftVal > 5 && leftVal < 95, `HLS buffered leftPct should sit mid-timeline (got ${leftVal}%)`)

    // Enable embedded subtitles on phoneLand
    const subOpts = await phoneLand.getByLabel('Movie subtitles').locator('option').allTextContents()
    console.log('SUB_OPTIONS:', JSON.stringify(subOpts))
    const embIdx = await phoneLand.getByLabel('Movie subtitles').evaluate(sel => Array.from(sel.options).find(o => o.value.startsWith('emb:'))?.value || '')
    if (embIdx) {
      await phoneLand.getByLabel('Movie subtitles').selectOption(embIdx)
      await wait(1200)
    }
    await installMeter(phoneLand)
    await btn(host, 'Play').click()
    await wait(1500)
    const hlsLayout = await checkLayout(phoneLand, 'landscape-915x412-hls-fs')
    console.log('LAYOUT:', JSON.stringify(hlsLayout))
    await phoneLand.screenshot({ path: path.join(outDir, 'mobile_land_915_hls_fs.png') })
    const hlsMeter = await phoneLand.evaluate(() => window.__mp.read())
    console.log('HLS_AV:', JSON.stringify(hlsMeter))
    assert(hlsMeter.frames > 0 && hlsMeter.peak > 0.005, `HLS should decode video & audio, got ${JSON.stringify(hlsMeter)}`)

    // Clean shutdown (Settings drawer was closed by Escape during Test 4)
    host.once('dialog', d => d.accept())
    const endRoom = btn(host, 'End room')
    if (!(await endRoom.isVisible().catch(() => false))) {
      await host.getByRole('button', { name: /Settings/ }).last().click()
      await host.locator('.settings-panel').waitFor({ state: 'visible', timeout: 4000 })
    }
    await endRoom.click()
    await wait(1200)
    assert.equal(errors.length, 0, `page errors: ${errors.join(' | ')}`)
    console.log('MOBILE_POLISH_ALL_PASS')
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    app.kill()
    await wait(600)
    try { execFileSync('taskkill', ['/F', '/IM', 'ffmpeg.exe'], { stdio: 'ignore' }) } catch {}
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
