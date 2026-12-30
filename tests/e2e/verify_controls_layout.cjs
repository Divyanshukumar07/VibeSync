const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')
const { selectSubOption, getSubOptions } = require('../helpers/subtitleMenu.cjs')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const outDir = path.resolve(__dirname, '..', 'reports', 'shots', 'controls-layout-shots')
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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CL1{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CL1]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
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

async function auditControls(page, label) {
  return page.evaluate(lbl => {
    const vw = window.innerWidth, vh = window.innerHeight
    const ctrls = document.querySelector('.movie-controls')
    const seek = document.querySelector('.seek-track')
    const buf = document.querySelector('.seek-buffered-range')
    const fitBtn = document.querySelector('.dock-fit')
    const fsBtn = document.querySelector('button[aria-label="Room fullscreen"]')
    const dot = document.querySelector('.quiet-indicators')
    const cr = ctrls.getBoundingClientRect()
    const sr = seek.getBoundingClientRect()
    const items = Array.from(ctrls.querySelectorAll('button, select, input:not([hidden])'))
      .filter(el => el.offsetParent !== null || getComputedStyle(el).position !== 'static')
      .map(el => {
        const r = el.getBoundingClientRect()
        return {
          name: el.getAttribute('aria-label') || el.textContent?.trim() || el.tagName,
          left: Math.round(r.left * 10) / 10,
          top: Math.round(r.top * 10) / 10,
          right: Math.round(r.right * 10) / 10,
          bottom: Math.round(r.bottom * 10) / 10,
          w: Math.round(r.width * 10) / 10,
          h: Math.round(r.height * 10) / 10,
          cy: Math.round((r.top + r.height / 2) * 10) / 10,
        }
      })
      .filter(it => it.w > 0 && it.h > 0)

    // Pairwise overlap check (excluding seek input over seek track)
    const overlaps = []
    for (let i = 0; i < items.length; i++) {
      for (let j = i + 1; j < items.length; j++) {
        const a = items[i], b = items[j]
        const ox = Math.min(a.right, b.right) - Math.max(a.left, b.left)
        const oy = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top)
        if (ox > 1 && oy > 1) overlaps.push([a.name, b.name, Math.round(ox), Math.round(oy)])
      }
    }
    const clipped = items.filter(it => it.left < -0.5 || it.top < -0.5 || it.right > vw + 0.5 || it.bottom > vh + 0.5)
    const belowSeek = items.filter(it => it.name !== 'Seek movie' && it.top < sr.bottom - 2)
    const shortBtns = items.filter(it => it.name !== 'Seek movie' && it.name !== 'Movie volume' && it.h < 31.5)
    const fr = fitBtn.getBoundingClientRect()
    const fsr = fsBtn.getBoundingClientRect()
    const fitNextToFs = fr.right <= fsr.left + 0.5 && (fsr.left - fr.right) <= 10 && Math.abs((fr.top + fr.height / 2) - (fsr.top + fsr.height / 2)) <= 2
    const dr = dot ? dot.getBoundingClientRect() : null
    const padBottom = parseFloat(getComputedStyle(ctrls).paddingBottom)
    const padLeft = parseFloat(getComputedStyle(ctrls).paddingLeft)
    const padRight = parseFloat(getComputedStyle(ctrls).paddingRight)
    return {
      label: lbl, vw, vh,
      ctrlsBox: { top: Math.round(cr.top), bottom: Math.round(cr.bottom), h: Math.round(cr.height), scrollW: ctrls.scrollWidth, clientW: ctrls.clientWidth },
      pad: { bottom: padBottom, left: padLeft, right: padRight },
      seekBox: { top: Math.round(sr.top), bottom: Math.round(sr.bottom), w: Math.round(sr.width), hasBuffer: Boolean(buf) },
      fitNextToFs,
      fitFsGap: Math.round((fsr.left - fr.right) * 10) / 10,
      fitRect: { x: Math.round(fr.left), y: Math.round(fr.top), w: Math.round(fr.width), h: Math.round(fr.height) },
      fsRect: { x: Math.round(fsr.left), y: Math.round(fsr.top), w: Math.round(fsr.width), h: Math.round(fsr.height) },
      dotRect: dr ? { x: Math.round(dr.left), y: Math.round(dr.top), w: Math.round(dr.width), h: Math.round(dr.height) } : null,
      overlaps, clipped, belowSeek, shortBtns,
      count: items.length,
    }
  }, label)
}

async function main() {
  const browsers = []
  const appData = fs.mkdtempSync(path.join(process.env.TEMP, 'vs-cl-data-'))
  const env = { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg'), LOCALAPPDATA: appData, APPDATA: appData }
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19650'], { env })
  const errors = []
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) { try { native = await chromium.connectOverCDP('http://127.0.0.1:19650') } catch { await wait(250) } }
    assert(native, 'WebView2 did not start')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.__pid = app.pid
    host.on('pageerror', e => errors.push(`host:${e.message}`))
    await host.getByPlaceholder('Enter your name').fill('HostCL')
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
    await phone.getByPlaceholder('Enter your name').fill('PocoCL')
    await phone.locator('form button.primary').click()
    await btn(phone, 'Deafen').waitFor({ timeout: 8000 })

    // Open long HLS movie with subtitles + seek to 302s so clock string is worst-case width (0:05:02 / 1:20:00).
    await openMovie(host, path.join(tools, 'eac3-long-sub.mkv'))
    await phone.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 && v.videoWidth > 0 }, null, { timeout: 25000 })
    await host.getByRole('slider', { name: 'Seek movie' }).evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '302')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await phone.waitForFunction(() => document.querySelectorAll('.seek-buffered-range').length > 0 && Number(document.querySelector('.seek-buffered-range').dataset.start) >= 280, null, { timeout: 20000 })
    const subOpts = await getSubOptions(phone)
    const embOpt = subOpts.find(o => o.value.startsWith('emb:'))
    if (embOpt) await selectSubOption(phone, embOpt.value)

    // Send chat so floating green indicator pill is active in fullscreen (separate from Fit/Fill).
    if (!(await host.locator('.chat-form input').isVisible().catch(() => false))) await host.getByRole('button', { name: /Chat/ }).click()
    await host.locator('.chat-form input').fill('controls test')
    await host.locator('.chat-form button[type=submit]').click()

    await phone.getByRole('button', { name: 'Room fullscreen' }).click()
    await phone.waitForFunction(() => document.fullscreenElement?.classList.contains('watch-shell'), null, { timeout: 5000 })
    await wait(400)

    for (const [w, h, tag] of [[915, 412, '915x412'], [800, 360, '800x360'], [412, 915, '412x915']]) {
      await phone.setViewportSize({ width: w, height: h })
      await wait(300)
      const a = await auditControls(phone, `guest-${tag}-fs`)
      console.log('AUDIT:', JSON.stringify(a))
      assert.equal(a.overlaps.length, 0, `overlaps at ${tag}: ${JSON.stringify(a.overlaps)}`)
      assert.equal(a.clipped.length, 0, `clipped at ${tag}: ${JSON.stringify(a.clipped)}`)
      assert.equal(a.belowSeek.length, 0, `controls colliding with seek bar at ${tag}: ${JSON.stringify(a.belowSeek)}`)
      assert.equal(a.shortBtns.length, 0, `undersized touch targets at ${tag}: ${JSON.stringify(a.shortBtns)}`)
      assert(a.ctrlsBox.scrollW <= a.ctrlsBox.clientW + 1, `horizontal scroll at ${tag}: ${a.ctrlsBox.scrollW} > ${a.ctrlsBox.clientW}`)
      assert.equal(a.fitNextToFs, true, `Fit/Fill must be directly beside Fullscreen at ${tag} (gap=${a.fitFsGap})`)
      assert.equal(a.seekBox.hasBuffer, true, `buffered bar missing at ${tag}`)
      assert(a.pad.bottom >= 8 && a.pad.left >= 10 && a.pad.right >= 10, `safe-area min padding missing at ${tag}`)
      assert(a.dotRect && a.dotRect.y < a.ctrlsBox.top, `floating dot must remain separate above controls at ${tag}`)
      await phone.screenshot({ path: path.join(outDir, `controls_${tag}_fs.png`) })
    }

    // Touch interactions at 915x412: Fill tap, Reset Fill, pinch 1.6x, Reset zoom, Play/Pause tap
    await phone.setViewportSize({ width: 915, height: 412 })
    await wait(250)
    await phone.getByRole('button', { name: 'Fill screen' }).tap()
    await wait(150)
    assert.equal(await phone.evaluate(() => getComputedStyle(document.querySelector('video')).objectFit), 'cover')
    assert.equal(await phone.getByRole('button', { name: 'Fit video' }).isVisible(), true)
    assert.equal(await phone.getByRole('button', { name: 'Reset zoom' }).innerText(), 'Reset Fill')
    await phone.getByRole('button', { name: 'Reset zoom' }).tap()
    await wait(150)
    assert.equal(await phone.evaluate(() => getComputedStyle(document.querySelector('video')).objectFit), 'contain')

    // Two-finger pinch still works cleanly alongside refined controls
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: 400, y: 200, id: 1 }, { x: 515, y: 200, id: 2 }] })
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: 350, y: 200, id: 1 }, { x: 565, y: 200, id: 2 }] })
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await wait(150)
    const zScale = await phone.evaluate(() => Number(document.querySelector('video').dataset.zoomScale))
    assert(zScale > 1.7 && zScale < 2.0, `pinch failed: ${zScale}`)
    await phone.getByRole('button', { name: 'Reset zoom' }).tap()
    await wait(150)
    assert.equal(await phone.evaluate(() => Number(document.querySelector('video').dataset.zoomScale)), 1)

    // Check host-side desktop windowed/landscape safety as well (has MovieActions)
    await host.setViewportSize({ width: 1280, height: 720 }).catch(() => {})
    await wait(250)
    const hostAudit = await auditControls(host, 'host-desktop')
    console.log('AUDIT:', JSON.stringify(hostAudit))
    assert.equal(hostAudit.overlaps.length, 0, `host overlaps: ${JSON.stringify(hostAudit.overlaps)}`)
    assert.equal(hostAudit.fitNextToFs, true, 'host Fit/Fill must sit beside Fullscreen')
    await host.screenshot({ path: path.join(outDir, 'controls_host_desktop.png') })

    // Verify 915x412 controls screenshot with Fill + Reset Zoom active? Quick check done above.
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await wait(1200)
    assert.equal(errors.length, 0, `page errors: ${errors.join(' | ')}`)
    console.log('CONTROLS_LAYOUT_ALL_PASS')
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    app.kill()
    await wait(600)
    try { execFileSync('taskkill', ['/F', '/IM', 'ffmpeg.exe'], { stdio: 'ignore' }) } catch {}
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
