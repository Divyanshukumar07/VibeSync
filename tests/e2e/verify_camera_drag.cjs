// Real-movement regression test for floating camera tile dragging & resizing across:
// Wails native fullscreen, browser fullscreen, windowed mode, Show All / Show Selected,
// pinned & unpinned tiles, mouse drag (body + header bar), touch drag (CDP), resize,
// post-release/rerender stability, and viewport resize.
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()
const shotDir = process.env.CAM_DRAG_SHOTS || ''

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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class VSCD{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![VSCD]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function getRects(page, selector = '[data-testid="camera-tile-remote"]') {
  return page.evaluate((sel) => {
    const tile = document.querySelector(sel)
    const wm = document.querySelector('.watch-main')
    const v = document.querySelector('video.movie-video, .movie-surface video')
    if (!tile || !wm) return null
    const tr = tile.getBoundingClientRect()
    const mr = wm.getBoundingClientRect()
    return {
      tile: { x: Math.round(tr.left), y: Math.round(tr.top), w: Math.round(tr.width), h: Math.round(tr.height) },
      main: { x: Math.round(mr.left), y: Math.round(mr.top), w: Math.round(mr.width), h: Math.round(mr.height) },
      pinned: tile.getAttribute('data-pinned') === 'true',
      peerId: tile.getAttribute('data-peer-id'),
      moviePaused: v ? v.paused : null,
      nativeFs: document.documentElement.classList.contains('native-fullscreen'),
      browserFs: Boolean(document.fullscreenElement),
      layerZ: Number(getComputedStyle(document.querySelector('.camera-floating-layer')).zIndex) || 0,
    }
  }, selector)
}

function assertInBounds(r, label) {
  assert(r.tile.x >= r.main.x - 1, `${label}: escaped left (${r.tile.x} < ${r.main.x})`)
  assert(r.tile.y >= r.main.y - 1, `${label}: escaped top (${r.tile.y} < ${r.main.y})`)
  assert(r.tile.x + r.tile.w <= r.main.x + r.main.w + 1, `${label}: escaped right (${r.tile.x + r.tile.w} > ${r.main.x + r.main.w})`)
  assert(r.tile.y + r.tile.h <= r.main.y + r.main.h + 1, `${label}: escaped bottom (${r.tile.y + r.tile.h} > ${r.main.y + r.main.h})`)
}

async function dragMouseAndVerify(page, label, startOffset, dx, dy, opts = {}) {
  const before = await getRects(page)
  assert(before, `${label}: tile missing before drag`)
  const sx = before.tile.x + startOffset.x
  const sy = before.tile.y + startOffset.y
  await page.mouse.move(sx, sy)
  await page.mouse.down()
  await page.mouse.move(sx + dx, sy + dy, { steps: 10 })
  await page.mouse.up()
  await wait(160)
  const after = await getRects(page)
  assertInBounds(after, label)
  const mx = after.tile.x - before.tile.x
  const my = after.tile.y - before.tile.y
  assert(Math.abs(mx) >= (opts.minDX ?? 60), `${label}: X did not move enough (${before.tile.x} -> ${after.tile.x}, dx=${mx})`)
  assert(Math.abs(my) >= (opts.minDY ?? 60), `${label}: Y did not move enough (${before.tile.y} -> ${after.tile.y}, dy=${my})`)
  // Wait for incoming WebRTC frames / React ticks to confirm tile doesn't snap back!
  await wait(500)
  const stable = await getRects(page)
  assert(Math.abs(stable.tile.x - after.tile.x) <= 1 && Math.abs(stable.tile.y - after.tile.y) <= 1, `${label}: tile snapped back (${JSON.stringify(after.tile)} -> ${JSON.stringify(stable.tile)})`)
  if (opts.expectPlaying) assert.equal(stable.moviePaused, false, `${label}: dragging paused the movie!`)
  if (opts.expectNativeFs) assert.equal(stable.nativeFs, true, `${label}: dragging exited native fullscreen!`)
  if (opts.expectBrowserFs) assert.equal(stable.browserFs, true, `${label}: dragging exited browser fullscreen!`)
  console.log(`PASS ${label}: (${before.tile.x},${before.tile.y}) -> (${stable.tile.x},${stable.tile.y}) [dx=${mx}, dy=${my}]`)
  return { before: before.tile, after: stable.tile }
}

async function main() {
  const movie = path.join(root, '.tools', 'avsync', 'av-direct.mp4')
  const appBin = path.join(root, 'bin', 'VibeSync-test.exe')
  assert(fs.existsSync(movie), `Missing ${movie}`)
  assert(fs.existsSync(appBin), `Missing ${appBin}`)
  const tmpData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-cam-drag-'))
  const debugPort = 19293
  const app = spawn(appBin, ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(root, '.tools', 'ffmpeg'), LOCALAPPDATA: tmpData, APPDATA: tmpData },
  })
  const browsers = []
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP(`http://127.0.0.1:${debugPort}`) } catch { await wait(250) }
    }
    assert(native, 'WebView2 did not expose CDP')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    const errors = []
    host.on('pageerror', e => errors.push(`host:${e.message}`))

    await host.getByPlaceholder('Enter your name').fill('HostDrag')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const port = new URL(host.url()).port
    const guestUrl = `http://localhost:${port}/#join=${code}`

    const openResp = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 30000 })
    await btn(host, 'Open Movie').click()
    await wait(350)
    selectFile(app.pid, movie)
    await openResp
    await host.waitForFunction(() => document.querySelector('video')?.readyState >= 2, null, { timeout: 15000 })
    await btn(host, 'Play').click()

    const chrome = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
      args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'],
    })
    browsers.push(chrome)
    const ctx = await chrome.newContext({ viewport: { width: 1280, height: 720 } })
    const guest = await ctx.newPage()
    guest.on('pageerror', e => errors.push(`guest:${e.message}`))
    await guest.goto(guestUrl, { waitUntil: 'domcontentloaded' })
    await guest.getByPlaceholder('Enter your name').fill('SynthGuest2')
    await btn(guest, 'Join room').click()
    await guest.waitForSelector('[data-testid="camera-strip"]', { timeout: 15000 })
    await guest.getByRole('button', { name: 'Start camera' }).click()
    await host.waitForFunction(() => document.querySelector('[data-testid="camera-tile-remote"] video')?.videoWidth > 0, null, { timeout: 15000 })

    // 1. Wails native fullscreen: spawn clearance + video-body drag + header drag + resize + touch drag + pinned/unpinned.
    await host.getByRole('button', { name: 'Room fullscreen' }).click()
    await wait(450)
    const init = await getRects(host)
    assert.equal(init.nativeFs, true, 'Host did not enter native fullscreen')
    assert(init.layerZ >= 6, `Expected floating layer z-index >= 6, got ${init.layerZ}`)
    assert(init.tile.y >= 44, `Expected fullscreen spawn below quiet indicator pill (y>=44), got y=${init.tile.y}`)
    if (shotDir) {
      fs.mkdirSync(shotDir, { recursive: true })
      await host.screenshot({ path: path.join(shotDir, 'camera_drag_before.png') })
    }

    // 1a. Drag from VIDEO BODY center (previously dx=0, dy=0!).
    const bodyMove = await dragMouseAndVerify(host, 'WAILS_FS_BODY_UNPINNED_SHOW_ALL', { x: 96, y: 60 }, -260, 180, { expectPlaying: true, expectNativeFs: true })
    if (shotDir) {
      await host.screenshot({ path: path.join(shotDir, 'camera_drag_after.png') })
    }

    // 1b. Verify hit-test on tile body center hits tile, and grip bar drag also works!
    await dragMouseAndVerify(host, 'WAILS_FS_HEADER_GRIP', { x: 32, y: 14 }, -180, 130, { expectPlaying: true, expectNativeFs: true })

    // 1c. Resize corner still resizes (not drags).
    const beforeResize = await getRects(host)
    const rBox = await host.getByTestId(`camera-resize-${beforeResize.peerId}`).boundingBox()
    await host.mouse.move(rBox.x + rBox.width / 2, rBox.y + rBox.height / 2)
    await host.mouse.down()
    await host.mouse.move(rBox.x + 80, rBox.y + 50, { steps: 6 })
    await host.mouse.up()
    await wait(150)
    const afterResize = await getRects(host)
    assert(afterResize.tile.w > beforeResize.tile.w + 40 && afterResize.tile.h > beforeResize.tile.h + 25, `Resize failed: ${JSON.stringify({ b: beforeResize.tile, a: afterResize.tile })}`)
    console.log(`PASS WAILS_FS_RESIZE: ${beforeResize.tile.w}x${beforeResize.tile.h} -> ${afterResize.tile.w}x${afterResize.tile.h}`)

    // 1d. Pin button still clickable + pinned tile drags cleanly!
    await host.getByRole('button', { name: 'Pin SynthGuest2' }).click()
    await wait(120)
    assert.equal((await getRects(host)).pinned, true, 'Pin button did not activate')
    await dragMouseAndVerify(host, 'WAILS_FS_PINNED_DRAG', { x: 110, y: 65 }, 220, -140, { expectPlaying: true, expectNativeFs: true })

    // 1e. Touch drag via CDP Input.dispatchTouchEvent on WebView2!
    const cdpHost = await host.context().newCDPSession(host)
    const tb = await getRects(host)
    const tx = tb.tile.x + Math.round(tb.tile.w / 2)
    const ty = tb.tile.y + Math.round(tb.tile.h / 2)
    await cdpHost.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: tx, y: ty, id: 1 }] })
    for (let i = 1; i <= 8; i++) {
      await cdpHost.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: tx - i * 25, y: ty + i * 18, id: 1 }] })
      await wait(18)
    }
    await cdpHost.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await wait(200)
    const ta = await getRects(host)
    assert(Math.abs(ta.tile.x - tb.tile.x) >= 100 && Math.abs(ta.tile.y - tb.tile.y) >= 80, `Touch drag failed: ${JSON.stringify({ b: tb.tile, a: ta.tile })}`)
    assert.equal(ta.moviePaused, false, 'Touch drag paused movie')
    assert.equal(ta.nativeFs, true, 'Touch drag exited fullscreen')
    console.log(`PASS WAILS_FS_TOUCH_DRAG: (${tb.tile.x},${tb.tile.y}) -> (${ta.tile.x},${ta.tile.y})`)

    // 2. Exit fullscreen (first Escape closes open Chat panel per Escape priority; second exits fullscreen) -> verify windowed drag + dock/re-float!
    await host.keyboard.press('Escape')
    await wait(200)
    if ((await getRects(host)).nativeFs) {
      await host.keyboard.press('Escape')
      await wait(350)
    }
    const afterFsExit = await getRects(host)
    assert.equal(afterFsExit.nativeFs, false, 'Host should have exited native fullscreen after Escape')
    assertInBounds(afterFsExit, 'WINDOWED_AFTER_FS_EXIT')
    // Tile is near bottom after fullscreen exit; drag upward into open windowed movie area.
    await dragMouseAndVerify(host, 'WAILS_WINDOWED_PINNED_DRAG', { x: 100, y: 60 }, 160, -160, { expectPlaying: true })
    await host.getByRole('button', { name: 'Unpin SynthGuest2' }).click()
    await wait(100)
    await host.getByRole('button', { name: 'Dock SynthGuest2' }).click()
    await wait(150)
    assert.equal(await host.locator('[data-floating="true"]').count(), 0, 'Dock failed')
    await host.getByRole('button', { name: 'Float SynthGuest2' }).click()
    await wait(150)
    await dragMouseAndVerify(host, 'WAILS_WINDOWED_REFLOATED_DRAG', { x: 96, y: 54 }, -180, 120, { expectPlaying: true })

    // 3. Show Selected mode drag on host!
    await host.getByRole('button', { name: 'Show Selected Cameras' }).click()
    await host.getByRole('button', { name: 'Show SynthGuest2' }).click()
    await wait(200)
    await dragMouseAndVerify(host, 'WAILS_SHOW_SELECTED_DRAG', { x: 96, y: 54 }, -160, -100, { expectPlaying: true })

    // 4. Browser fullscreen + viewport resize drag on guest watching another fake-device Chromium guest's camera!
    const ctxSender = await chrome.newContext({ viewport: { width: 1280, height: 720 } })
    const sender = await ctxSender.newPage()
    await sender.goto(guestUrl, { waitUntil: 'domcontentloaded' })
    await sender.getByPlaceholder('Enter your name').fill('SynthSender')
    await btn(sender, 'Join room').click()
    await sender.waitForSelector('[data-testid="camera-strip"]', { timeout: 15000 })
    await sender.getByRole('button', { name: 'Start camera' }).click()
    await guest.waitForFunction(() => document.querySelector('[data-testid="camera-tile-remote"] video')?.videoWidth > 0, null, { timeout: 15000 })
    await guest.getByRole('button', { name: 'Fullscreen', exact: true }).click()
    await wait(350)
    const gInit = await getRects(guest)
    assert.equal(gInit.browserFs, true, 'Guest failed to enter browser fullscreen')
    await dragMouseAndVerify(guest, 'BROWSER_FS_BODY_DRAG', { x: 96, y: 54 }, -240, 190, { expectPlaying: true, expectBrowserFs: true })

    // Viewport resize while in fullscreen / windowed & drag again.
    await guest.keyboard.press('Escape')
    await wait(250)
    if ((await getRects(guest)).browserFs) {
      await guest.keyboard.press('Escape')
      await wait(300)
    }
    await guest.setViewportSize({ width: 980, height: 640 })
    await wait(250)
    assertInBounds(await getRects(guest), 'GUEST_AFTER_RESIZE')
    await dragMouseAndVerify(guest, 'GUEST_AFTER_RESIZE_DRAG', { x: 96, y: 54 }, 180, -130, { expectPlaying: true })

    assert.equal(errors.length, 0, `Page errors: ${errors.join('; ')}`)
    console.log('CAMERA_DRAG_REGRESSION_ALL_PASS', JSON.stringify({ bodyMove }))
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    try { execFileSync('taskkill.exe', ['/PID', String(app.pid)], { windowsHide: true }) } catch {}
    await new Promise(resolve => { app.once('exit', resolve); setTimeout(() => { try { app.kill('SIGKILL') } catch {}; resolve() }, 3000) })
    try { fs.rmSync(tmpData, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }) } catch {}
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
