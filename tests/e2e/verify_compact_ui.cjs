const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')
const { openSubMenu, selectSubOption, getSubOptions, isSubDisabled } = require('../helpers/subtitleMenu.cjs')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const signalPath = 'C:\\Users\\Divyanshu Kumar\\Videos\\SignalS02E01.mkv'
const outDir = path.join(root, 'tests', 'reports', 'shots', 'compact-ui')
fs.mkdirSync(outDir, { recursive: true })
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CU1{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CU1]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function openMovie(host, file) {
  const trigger = await host.evaluate(() => {
    const b = Array.from(document.querySelectorAll('button')).find(x => /^(Open Movie|Change Movie|Choose Another Movie)$/i.test(x.textContent.trim()))
    return b ? b.textContent.trim() : null
  })
  const req = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 60000 })
  if (trigger === 'Open Movie') await btn(host, 'Open Movie').click()
  else await host.getByRole('button', { name: /Change Movie|Choose Another Movie/i }).click()
  await wait(350)
  selectFile(appPid, file)
  const res = await req
  assert(res.status() === 200 || res.status() === 204, `open failed: ${res.status()}`)
}

async function ensureSettingsOpen(page) {
  const panel = page.locator('.settings-panel')
  if (!(await panel.isVisible().catch(() => false))) {
    await page.getByRole('button', { name: /Settings/i }).last().click()
    await panel.waitFor({ state: 'visible', timeout: 4000 })
  }
}

async function closeSettings(page) {
  const panel = page.locator('.settings-panel')
  if (await panel.isVisible().catch(() => false)) {
    await page.getByRole('button', { name: 'Close settings' }).click()
    await panel.waitFor({ state: 'hidden', timeout: 3000 })
  }
}

async function setMediaMode(host, value, labelRe) {
  await ensureSettingsOpen(host)
  await host.getByRole('radio', { name: labelRe }).click()
  await host.waitForFunction(v => document.querySelector(`input[name="media-permissions"][value="${v}"]`)?.checked === true, value, { timeout: 5000 })
  await closeSettings(host)
}

async function seekTo(host, seconds) {
  await host.getByRole('slider', { name: 'Seek movie' }).evaluate((el, sec) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(sec))
    el.dispatchEvent(new Event('change', { bubbles: true }))
  }, seconds)
}

async function auditLayout(page, label, isHost, expectFullscreen = false) {
  const res = await page.evaluate(({ isHost, expectFullscreen }) => {
    const vw = window.innerWidth, vh = window.innerHeight
    const docOverflow = document.documentElement.scrollWidth > vw + 1
    const header = document.querySelector('header')
    const headerVisible = header && getComputedStyle(header).display !== 'none'
    const headerCheck = { visible: Boolean(headerVisible), hasOldRoomBar: Boolean(document.querySelector('.room-bar')), codeInHeader: false, codeLeftOfLan: false, headerClipped: [], headerOverlaps: [] }
    if (!expectFullscreen && headerVisible) {
      const hr = header.getBoundingClientRect()
      const code = document.querySelector('[data-testid="room-code"]')
      const codePill = document.querySelector('.room-code-pill')
      const lan = header.querySelector('.lan')
      headerCheck.codeInHeader = Boolean(code && header.contains(code))
      if (isHost && codePill && lan) {
        const cr = codePill.getBoundingClientRect()
        const lr = lan.getBoundingClientRect()
        // Same row: code sits left of Local network; wrapped narrow row: code appears before/above LAN.
        headerCheck.codeLeftOfLan = (cr.right <= lr.left + 1 && Math.abs((cr.top + cr.height / 2) - (lr.top + lr.height / 2)) < 20) || cr.bottom <= lr.top + 4
      }
      const hItems = Array.from(header.querySelectorAll('.brand, .room-code-pill, .room-status-pill, .lan, button.fullscreen, button.leave'))
        .filter(el => el.getBoundingClientRect().width > 0)
        .map(el => ({ name: el.textContent.trim().slice(0, 24), r: el.getBoundingClientRect() }))
      for (const it of hItems) {
        if (it.r.left < -0.5 || it.r.right > vw + 1 || it.r.bottom > hr.bottom + 2) {
          headerCheck.headerClipped.push({ name: it.name, left: Math.round(it.r.left), right: Math.round(it.r.right), vw })
        }
      }
      for (let i = 0; i < hItems.length; i++) {
        for (let j = i + 1; j < hItems.length; j++) {
          const a = hItems[i].r, b = hItems[j].r
          const ox = Math.min(a.right, b.right) - Math.max(a.left, b.left)
          const oy = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top)
          if (ox > 1 && oy > 1) headerCheck.headerOverlaps.push([hItems[i].name, hItems[j].name])
        }
      }
    }

    const ctrls = document.querySelector('.movie-controls')
    const seek = document.querySelector('.seek-track')
    const row1 = document.querySelector('.dock-row-primary')
    const row2 = document.querySelector('.dock-row-media')
    const transport = document.querySelector('.dock-transport')
    const utility = document.querySelector('.dock-utility')
    const fitBtn = document.querySelector('.dock-fit')
    const fsBtn = document.querySelector('button[aria-label="Room fullscreen"]')
    const cr = ctrls.getBoundingClientRect()
    const sr = seek.getBoundingClientRect()
    const r2r = row2 ? row2.getBoundingClientRect() : null
    const items = Array.from(ctrls.querySelectorAll('button, select, input:not([hidden])'))
      .filter(el => el.getBoundingClientRect().width > 0 && el.getBoundingClientRect().height > 0 && !el.closest('.cc-menu'))
      .map(el => {
        const r = el.getBoundingClientRect()
        return {
          name: el.getAttribute('aria-label') || el.textContent.trim() || el.tagName,
          left: Math.round(r.left * 10) / 10,
          top: Math.round(r.top * 10) / 10,
          right: Math.round(r.right * 10) / 10,
          bottom: Math.round(r.bottom * 10) / 10,
          w: Math.round(r.width * 10) / 10,
          h: Math.round(r.height * 10) / 10,
        }
      })
    const overlaps = []
    for (let i = 0; i < items.length; i++) {
      for (let j = i + 1; j < items.length; j++) {
        const a = items[i], b = items[j]
        const ox = Math.min(a.right, b.right) - Math.max(a.left, b.left)
        const oy = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top)
        if (ox > 1 && oy > 1) overlaps.push([a.name, b.name, Math.round(ox), Math.round(oy)])
      }
    }
    const clipped = items.filter(it => it.left < -0.5 || it.top < -0.5 || it.right > vw + 1 || (expectFullscreen && it.bottom > vh + 1))
    const belowSeek = items.filter(it => it.name !== 'Seek movie' && it.top < sr.bottom - 2)
    const shortBtns = items.filter(it => it.name !== 'Seek movie' && it.name !== 'Movie volume' && it.h < 31.5)
    const fr = fitBtn.getBoundingClientRect()
    const fsr = fsBtn.getBoundingClientRect()
    const fitNextToFs = fr.right <= fsr.left + 0.5 && (fsr.left - fr.right) <= 10 && Math.abs((fr.top + fr.height / 2) - (fsr.top + fsr.height / 2)) <= 2
    const tr = transport.getBoundingClientRect()
    const ur = utility.getBoundingClientRect()
    const row1SameLine = Math.abs((tr.top + tr.height / 2) - (ur.top + ur.height / 2)) <= 4
    const row2First = row2 ? Array.from(row2.querySelectorAll('label, button')).find(el => el.getBoundingClientRect().width > 0) : null
    const row2LeftDelta = row2First ? Math.round((row2First.getBoundingClientRect().left - cr.left) * 10) / 10 : -1
    const utilityOrder = Array.from(utility.querySelectorAll('button')).map(b => b.getAttribute('aria-label') || b.textContent.trim())
    return {
      vw, vh, docOverflow, headerCheck,
      scrollW: ctrls.scrollWidth, clientW: ctrls.clientWidth,
      row1SameLine, transportRight: Math.round(tr.right), utilityLeft: Math.round(ur.left),
      row2LeftDelta, row2Top: r2r ? Math.round(r2r.top) : null,
      row1Bottom: Math.round(row1.getBoundingClientRect().bottom),
      fitNextToFs, utilityOrder,
      overlaps, clipped, belowSeek, shortBtns,
    }
  }, { isHost, expectFullscreen })

  console.log('AUDIT', label, JSON.stringify({
    vw: res.vw, vh: res.vh, docOverflow: res.docOverflow,
    row1SameLine: res.row1SameLine, row2LeftDelta: res.row2LeftDelta,
    fitNextToFs: res.fitNextToFs,
    overlaps: res.overlaps, clipped: res.clipped, shortBtns: res.shortBtns,
    hdr: res.headerCheck,
  }))
  assert.equal(res.docOverflow, false, `doc horizontal overflow at ${label}`)
  assert.equal(res.headerCheck.hasOldRoomBar, false, `old .room-bar still exists at ${label}`)
  if (!expectFullscreen) {
    assert.equal(res.headerCheck.headerClipped.length, 0, `header clipped at ${label}: ${JSON.stringify(res.headerCheck.headerClipped)}`)
    assert.equal(res.headerCheck.headerOverlaps.length, 0, `header overlaps at ${label}: ${JSON.stringify(res.headerCheck.headerOverlaps)}`)
    if (isHost) {
      assert.equal(res.headerCheck.codeInHeader, true, `room code not in header at ${label}`)
      assert.equal(res.headerCheck.codeLeftOfLan, true, `room code not left of Local network at ${label}`)
    } else {
      assert.equal(res.headerCheck.codeInHeader, false, `guest must not see room code at ${label}`)
    }
  }
  assert.equal(res.overlaps.length, 0, `overlaps at ${label}: ${JSON.stringify(res.overlaps)}`)
  assert.equal(res.clipped.length, 0, `clipped at ${label}: ${JSON.stringify(res.clipped)}`)
  assert.equal(res.belowSeek.length, 0, `colliding with seek at ${label}: ${JSON.stringify(res.belowSeek)}`)
  assert.equal(res.shortBtns.length, 0, `undersized buttons at ${label}: ${JSON.stringify(res.shortBtns)}`)
  assert(res.scrollW <= res.clientW + 1, `controls scroll overflow at ${label}: ${res.scrollW} > ${res.clientW}`)
  assert.equal(res.fitNextToFs, true, `Fit/Fill not beside Fullscreen at ${label}`)
  assert(res.row2LeftDelta >= 0 && res.row2LeftDelta <= 22, `Row 2 must start from far left at ${label}, got delta=${res.row2LeftDelta}`)
  return res
}

async function auditCcMenuBounds(page, label) {
  const menu = await openSubMenu(page)
  const bounds = await page.evaluate(() => {
    const r = document.querySelector('[data-testid="cc-menu"]')?.getBoundingClientRect()
    return r ? { left: r.left, top: r.top, right: r.right, bottom: r.bottom, vw: window.innerWidth, vh: window.innerHeight } : null
  })
  assert(bounds && bounds.left >= 0 && bounds.top >= 0 && bounds.right <= bounds.vw + 1 && bounds.bottom <= bounds.vh + 1,
    `CC menu out of bounds at ${label}: ${JSON.stringify(bounds)}`)
  await page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden', timeout: 3000 })
  return bounds
}

async function main() {
  assert(fs.existsSync(signalPath), 'SignalS02E01.mkv missing')
  const debugPort = 19950 + (process.pid % 40)
  const appData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-compact-ui-'))
  const app = spawn(path.join(root, 'bin', 'VibeSync-test.exe'), ['-port', '0', '-debug-port', String(debugPort)], {
    env: { ...process.env, LOCALAPPDATA: appData, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg') },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  appPid = app.pid
  let native, chrome
  const errors = []
  const stopFrames = []
  try {
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + debugPort) }
      catch { await wait(200) }
    }
    assert(native, 'WebView2 did not start')
    const host = native.contexts()[0].pages()[0]
    host.on('pageerror', e => errors.push(`host:${e.message}`))
    // Capture admin stop-movie requests to assert exact-once firing.
    host.on('request', req => {
      if (req.url().includes('/api/admin') && req.postData()?.includes('stop-movie')) stopFrames.push(req.postData())
    })

    await host.setViewportSize({ width: 1280, height: 720 }).catch(() => {})
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await host.getByPlaceholder('Enter your name').fill('HostUI')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const base = 'http://localhost:' + new URL(host.url()).port

    // Test Copy Code button inside header.
    await host.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: base }).catch(() => {})
    await btn(host, 'Copy Code').click()
    await wait(250)
    const clipText = await host.evaluate(() => navigator.clipboard.readText().catch(() => null))
    if (clipText !== null) assert.equal(clipText.trim(), code, `clipboard mismatch: ${clipText} vs ${code}`)
    console.log('HEADER_COPY_CODE_PASS', { code, clipText })

    await openMovie(host, signalPath)
    await host.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 30000 })
    await seekTo(host, 47)
    await wait(900)

    chrome = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })
    const gCtx = await chrome.newContext({ viewport: { width: 1280, height: 720 } })
    const guest = await gCtx.newPage()
    guest.on('pageerror', e => errors.push(`guest:${e.message}`))
    await guest.goto(base + '/#join=' + code)
    await guest.getByPlaceholder('Enter your name').fill('GuestUI')
    await btn(guest, 'Join room').click()
    await guest.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 30000 })
    await wait(600)

    // 1. Desktop host + guest layout audits & screenshots.
    const hostDesk = await auditLayout(host, 'host-1280x720', true)
    assert.equal(hostDesk.row1SameLine, true, 'host Row 1 transport & utility should sit on one line at 1280x720')
    assert.equal(await guest.getByTestId('hold-stop-btn').count(), 0, 'guest must not see Hold to Stop')
    assert.equal(await guest.getByTestId('player-room-audio-select').count(), 0, 'guest must not see Audio for Everyone')
    const guestDesk = await auditLayout(guest, 'guest-1280x720', false)
    assert.equal(guestDesk.row1SameLine, true, 'guest Row 1 transport & utility should sit on one line at 1280x720')
    await host.screenshot({ path: path.join(outDir, '01_desktop_host.png') })
    await guest.screenshot({ path: path.join(outDir, '02_desktop_guest.png') })

    // 2. CC subtitle menu labels, selection, screenshot, disabled state, Escape precedence in fullscreen.
    const subItems = await getSubOptions(host)
    assert(subItems.some(i => i.value === 'off' && i.label === 'Off'), `missing Off option: ${JSON.stringify(subItems)}`)
    assert(subItems.some(i => i.label === 'English #1 · SUBRIP') && subItems.some(i => i.label === 'English #2 · SUBRIP'), `unexpected sub labels: ${JSON.stringify(subItems)}`)
    assert(subItems.some(i => i.value === 'load' && i.label === 'Load SRT/VTT…'), `missing Load SRT/VTT option`)
    assert(subItems.every(i => !/HDHub4u/i.test(i.label)), 'promo text leaked in CC menu')

    await selectSubOption(host, 'emb:0')
    await wait(500)
    assert.equal(await host.getByTestId('cc-trigger').getAttribute('aria-pressed'), 'true')
    await openSubMenu(host)
    await wait(150)
    await host.screenshot({ path: path.join(outDir, '05_subtitle_menu_open.png') })
    await host.keyboard.press('Escape')
    await host.getByTestId('cc-menu').waitFor({ state: 'hidden', timeout: 3000 })

    // Keyboard nav inside CC menu: ArrowDown to English #2, Enter selects it.
    await host.getByTestId('cc-trigger').focus()
    await host.keyboard.press('Enter')
    await host.getByTestId('cc-menu').waitFor({ state: 'visible', timeout: 3000 })
    await host.keyboard.press('ArrowDown')
    await host.keyboard.press('Enter')
    await wait(250)
    const afterArrow = await host.getByTestId('cc-trigger').getAttribute('aria-label')
    assert.match(afterArrow || '', /English #2/, `keyboard nav did not select English #2: ${afterArrow}`)

    // Fullscreen Escape order: CC menu closes BEFORE chat and BEFORE fullscreen!
    await guest.getByRole('button', { name: 'Room fullscreen' }).click()
    await guest.waitForFunction(() => document.fullscreenElement?.classList.contains('watch-shell'), null, { timeout: 5000 })
    assert.equal(await guest.locator('.chat-panel').isVisible(), true, 'chat should be open on desktop fullscreen')
    await openSubMenu(guest)
    await guest.keyboard.press('Escape')
    await guest.getByTestId('cc-menu').waitFor({ state: 'hidden', timeout: 3000 })
    assert.equal(await guest.evaluate(() => Boolean(document.fullscreenElement)), true, 'Escape must NOT exit fullscreen while CC menu was open')
    assert.equal(await guest.locator('.chat-panel').isVisible(), true, 'Escape must close CC menu BEFORE closing chat')

    // Host disables subtitles -> guest CC trigger disabled & tooltip correct.
    await setMediaMode(host, 'disable-both', /Disable Both/i)
    await wait(500)
    assert.equal(await isSubDisabled(guest), true, 'guest CC button must disable under disable-both')
    assert.equal(await guest.getByTestId('cc-trigger').getAttribute('title'), 'Subtitles disabled by host')
    await setMediaMode(host, 'enable-both', /Enable Both/i)
    await wait(500)
    assert.equal(await isSubDisabled(guest), false, 'guest CC button must re-enable under enable-both')
    await guest.keyboard.press('Escape') // close chat
    await guest.keyboard.press('Escape') // exit fullscreen
    await guest.waitForFunction(() => !document.fullscreenElement, null, { timeout: 5000 }).catch(async () => {
      await guest.evaluate(() => document.exitFullscreen?.())
    })
    console.log('CC_MENU_ALL_PASS')

    // 3. Mobile portrait (412x915), narrower mobile (360x740), and landscape (915x412, 800x360) guest & host audits.
    const mCtx = await chrome.newContext({ viewport: { width: 412, height: 915 }, isMobile: true, hasTouch: true })
    const mob = await mCtx.newPage()
    mob.on('pageerror', e => errors.push(`mob:${e.message}`))
    await mob.goto(base + '/#join=' + code)
    await mob.getByPlaceholder('Enter your name').fill('MobUI')
    await btn(mob, 'Join room').click()
    await mob.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 30000 })
    await wait(400)
    await auditLayout(mob, 'guest-412x915', false)
    await auditCcMenuBounds(mob, 'guest-412x915')
    await mob.screenshot({ path: path.join(outDir, '03_mobile_guest_portrait.png') })

    await mob.setViewportSize({ width: 360, height: 740 })
    await wait(250)
    await auditLayout(mob, 'guest-360x740', false)
    await auditCcMenuBounds(mob, 'guest-360x740')

    await mob.setViewportSize({ width: 915, height: 412 })
    await wait(250)
    await mob.getByRole('button', { name: 'Room fullscreen' }).click()
    await mob.waitForFunction(() => document.fullscreenElement?.classList.contains('watch-shell'), null, { timeout: 5000 })
    await wait(300)
    await auditLayout(mob, 'guest-915x412-fs', false, true)
    await auditCcMenuBounds(mob, 'guest-915x412-fs')
    await mob.screenshot({ path: path.join(outDir, '04_mobile_guest_landscape.png') })

    await mob.setViewportSize({ width: 800, height: 360 })
    await wait(250)
    await auditLayout(mob, 'guest-800x360-fs', false, true)
    await auditCcMenuBounds(mob, 'guest-800x360-fs')
    await mCtx.close()

    // Also audit host header + dock at 915x412, 800x360, 412x915, 360x740.
    for (const [w, h] of [[915, 412], [800, 360], [412, 915], [360, 740]]) {
      await host.setViewportSize({ width: w, height: h })
      await wait(250)
      await auditLayout(host, `host-${w}x${h}`, true)
    }
    await host.setViewportSize({ width: 1280, height: 720 })
    await wait(300)

    // 4. Hold to Stop interaction tests (mouse short, 1s, 2.9s, drag-out, screenshot ~1.5s, lock/unlock, keyboard, touch, full 3s).
    const holdBtn = host.getByTestId('hold-stop-btn')
    await holdBtn.waitFor({ state: 'visible', timeout: 5000 })
    const box = await holdBtn.boundingBox()
    const cx = box.x + box.width / 2, cy = box.y + box.height / 2

    // 4a-guest. Guest cannot trigger host-only stop-movie over HTTP either (server-side enforcement).
    const guestStopHttp = await guest.evaluate(async () =>
      (await fetch('/api/admin', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'stop-movie', id: 'forged' }) })).status
    )
    assert.equal(guestStopHttp, 403, `guest forged stop-movie must return 403, got ${guestStopHttp}`)

    // 4a. Short click shows hint and does not stop.
    await holdBtn.click()
    await host.locator('#stop-hint').waitFor({ state: 'visible', timeout: 2000 })
    assert.match(await host.locator('#stop-hint').innerText(), /Hold for 3 seconds/i)
    assert.equal(stopFrames.length, 0, 'short click must not stop movie')

    // 4b. Hold 1s then release -> cancel.
    await host.mouse.move(cx, cy)
    await host.mouse.down()
    await wait(1000)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'true')
    await host.mouse.up()
    await wait(150)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'false')
    assert.equal(stopFrames.length, 0, '1s hold must not stop movie')

    // 4c. Hold 2.9s then release -> cancel (no extra CDP call before mouse.up so release stays < 3000ms).
    await host.mouse.move(cx, cy)
    await host.mouse.down()
    await wait(2900)
    await host.mouse.up()
    await wait(150)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'false')
    assert.equal(stopFrames.length, 0, '2.9s hold must not stop movie')

    // 4d. Hold ~1.5s -> screenshot partial progress, then drag outside to cancel!
    const box4d = await holdBtn.boundingBox()
    const cx4d = box4d.x + box4d.width / 2, cy4d = box4d.y + box4d.height / 2
    await host.mouse.move(cx4d, cy4d)
    await host.mouse.down()
    // Wait deterministically for rAF hold progress to advance into the mid-hold window (no fixed sleep race).
    await host.waitForFunction(() => {
      const btn = document.querySelector('.hold-stop-btn')
      return btn && Number(btn.getAttribute('data-progress')) >= 0.35
    }, null, { timeout: 2500 })
    const pAttr = Number(await holdBtn.getAttribute('data-progress'))
    const pText = (await holdBtn.innerText()).trim()
    console.log('HOLD_PARTIAL', { pAttr, pText })
    assert(pAttr >= 0.35 && pAttr < 0.9, `unexpected partial progress: ${pAttr}`)
    assert.match(pText, /Hold [0-2]\.\ds…/, `unexpected countdown label: ${pText}`)
    await host.screenshot({ path: path.join(outDir, '06_hold_to_stop_partial.png') })
    await host.mouse.move(cx + box.width + 60, cy)
    await wait(150)
    await host.mouse.up()
    assert.equal(await holdBtn.getAttribute('data-holding'), 'false', 'pointer drag out must cancel hold')
    assert.equal(stopFrames.length, 0, 'drag-cancelled hold must not stop movie')

    // 4e. Manual Lock disables hold; Unlock re-enables.
    await btn(host, 'Lock Hold to Stop').click()
    assert.equal(await holdBtn.isDisabled(), true, 'locked Hold to Stop must be disabled')
    assert.equal(await holdBtn.getAttribute('data-locked'), 'true')
    await btn(host, 'Unlock Hold to Stop').click()
    assert.equal(await holdBtn.isDisabled(), false, 'unlocked Hold to Stop must be enabled')

    // 4f. Keyboard Enter hold early release + Space hold does not toggle playback.
    const pausedBefore = await host.evaluate(() => document.querySelector('video').paused)
    await holdBtn.focus()
    await host.keyboard.down('Space')
    await wait(600)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'true', 'Space hold should start hold')
    await host.keyboard.up('Space')
    await wait(150)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'false')
    assert.equal(await host.evaluate(() => document.querySelector('video').paused), pausedBefore, 'Space hold on button must not toggle play/pause')
    await host.keyboard.down('Enter')
    await wait(600)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'true', 'Enter hold should start hold')
    await host.keyboard.up('Enter')
    await wait(150)
    assert.equal(stopFrames.length, 0, 'early keyboard release must not stop movie')

    // 4g. Touch hold early release via CDP.
    const hCdp = await host.context().newCDPSession(host)
    await hCdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: cx, y: cy, id: 1 }] })
    await wait(900)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'true', 'touch hold should start hold')
    await hCdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await wait(150)
    assert.equal(await holdBtn.getAttribute('data-holding'), 'false')
    assert.equal(stopFrames.length, 0, 'early touch release must not stop movie')
    await hCdp.detach().catch(() => {})

    // 4h. Continuous 3.1s mouse hold fires stop-movie EXACTLY ONCE and keeps room alive!
    await host.mouse.move(cx, cy)
    await host.mouse.down()
    await wait(3250)
    await host.mouse.up()
    await host.getByRole('heading', { name: 'Waiting for movie' }).waitFor({ timeout: 5000 })
    await wait(400)
    assert.equal(stopFrames.length, 1, `expected exactly 1 stop-movie command, got ${stopFrames.length}`)
    assert.equal(await host.getByTestId('room-code').innerText(), code, 'room must stay open after Hold to Stop')
    assert.equal(await guest.getByRole('heading', { name: 'Waiting for movie' }).isVisible(), true, 'guest must return to Waiting for movie')
    console.log('HOLD_TO_STOP_ALL_PASS', { stopCount: stopFrames.length })

    // Clean shutdown.
    await host.evaluate(() => {
      // ensure header End room visible
    })
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(1000)
    assert.deepEqual(errors, [], `page errors: ${JSON.stringify(errors)}`)
    console.log('COMPACT_UI_ALL_PASS')
  } finally {
    if (chrome) await chrome.close().catch(() => {})
    app.kill()
    await wait(700)
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
