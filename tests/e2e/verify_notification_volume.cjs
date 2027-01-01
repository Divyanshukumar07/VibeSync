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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CUNotifVol{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CUNotifVol]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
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

const triggerBtn = page => page.getByRole('button', { name: /^Notifications(?:,|$)/ })
const panel = page => page.getByRole('region', { name: 'Room notifications' })
const closeBtn = page => page.getByRole('button', { name: 'Close notifications', exact: true })

async function installChimeSpy(page) {
  await page.evaluate(() => {
    window.__chimeLog = { tones: 0, peaks: [], created: 0, states: [] }
    if (window.__chimeSpyInstalled) return
    window.__chimeSpyInstalled = true
    const OrigAC = window.AudioContext
    window.AudioContext = function (...args) {
      const ctx = new OrigAC(...args)
      window.__chimeCtx = ctx
      window.__chimeLog.created += 1
      window.__chimeLog.states.push(ctx.state)
      return ctx
    }
    window.AudioContext.prototype = OrigAC.prototype
    const origOsc = OrigAC.prototype.createOscillator
    OrigAC.prototype.createOscillator = function () {
      window.__chimeLog.tones += 1
      return origOsc.call(this)
    }
    const origRamp = AudioParam.prototype.linearRampToValueAtTime
    AudioParam.prototype.linearRampToValueAtTime = function (value, endTime) {
      window.__chimeLog.peaks.push(value)
      return origRamp.call(this, value, endTime)
    }
  })
}

async function triggerNotificationEvent(host, guest) {
  await guest.evaluate(() => { window.__chimeLog = { tones: 0, peaks: [], created: window.__chimeLog?.created ?? 0, states: [window.__chimeCtx?.state ?? 'none'] } })
  const trigBefore = await triggerBtn(guest).getAttribute('aria-label')
  await host.getByRole('button', { name: /^Settings(?:,|$)/ }).click()
  await host.getByLabel('Everyone can control playback').click()
  await host.getByRole('button', { name: 'Close settings', exact: true }).click()
  await wait(450)
  const trigAfter = await triggerBtn(guest).getAttribute('aria-label')
  return guest.evaluate(({ b, a }) => ({ ...window.__chimeLog, trigBefore: b, trigAfter: a, ctxStateNow: window.__chimeCtx?.state ?? 'none' }), { b: trigBefore, a: trigAfter })
}

async function main() {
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
    await host.getByPlaceholder('Enter your name').fill('HostNotifVol')
    await host.getByRole('switch').uncheck()
    await host.getByRole('button', { name: 'Create room', exact: true }).click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const base = `http://127.0.0.1:${new URL(host.url()).port}`

    await openMovie(host, path.join(root, '.tools', 'movie.mp4'))
    await host.waitForFunction(() => document.querySelector('input[aria-label="Seek movie"]')?.max > 10, null, { timeout: 20000 })

    browser = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const guest = await ctx.newPage()
    await guest.goto(`${base}/#join=${code}`, { waitUntil: 'domcontentloaded' })
    await guest.getByPlaceholder('Enter your name').fill('GuestNotifVol')
    await guest.getByRole('button', { name: 'Join room' }).click()
    await guest.waitForFunction(() => document.querySelector('input[aria-label="Seek movie"]')?.max > 10, null, { timeout: 20000 })

    // Set distinct personal movie volume (0.35) to verify chime volume never alters it.
    await guest.getByLabel('Movie volume').evaluate(el => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
      setter.call(el, '0.35')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    assert.equal(await guest.locator('video').evaluate(v => Number(v.volume.toFixed(2))), 0.35)
    // Unlock AudioContext with user gesture.
    await installChimeSpy(guest)
    await triggerBtn(guest).click()
    await panel(guest).waitFor()
    await wait(100)

    // 1. Default 100%, unmuted -> peak ≈ 0.018.
    const slider = guest.getByTestId('notification-volume')
    const out = guest.getByTestId('notification-volume-value')
    assert.equal(await slider.inputValue(), '100')
    assert.equal(await out.innerText(), '100%')
    await closeBtn(guest).click()
    const r100 = await triggerNotificationEvent(host, guest, true)
    assert.equal(r100.tones, 2, `expected 2 chime tones at 100%, got ${JSON.stringify(r100)}`)
    assert(Math.abs(r100.peaks[0] - 0.018) < 1e-6, `expected peak 0.018 at 100%, got ${r100.peaks}`)
    console.log('PASS | FR-046 100% volume plays gentle chime peak=0.018')

    // 2. Intermediate 50% via slider + keyboard arrow (45 -> 50) does NOT seek movie or touch movie/voice volume.
    await triggerBtn(guest).click()
    const seekBefore = Number(await guest.getByLabel('Seek movie').inputValue())
    await slider.evaluate(el => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
      setter.call(el, '45')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await slider.focus()
    await guest.keyboard.press('ArrowRight')
    assert.equal(await slider.inputValue(), '50')
    assert.equal(await out.innerText(), '50%')
    assert.equal(await slider.getAttribute('aria-valuetext'), '50%')
    assert.equal(Number(await guest.getByLabel('Seek movie').inputValue()), seekBefore, 'ArrowRight on chime slider must not seek movie')
    assert.equal(await guest.locator('video').evaluate(v => Number(v.volume.toFixed(2))), 0.35, 'chime volume must not alter movie volume')
    assert.equal(await guest.getByRole('button', { name: 'Deafen' }).getAttribute('aria-pressed'), 'false', 'chime volume must not alter voice deafen')
    await closeBtn(guest).click()
    const r50 = await triggerNotificationEvent(host, guest, false)
    assert.equal(r50.tones, 2, `expected 2 chime tones at 50%, got ${JSON.stringify(r50)}`)
    assert(Math.abs(r50.peaks[0] - 0.009) < 1e-6, `expected peak 0.009 at 50%, got ${r50.peaks}`)
    console.log('PASS | FR-046 50% via keyboard plays peak=0.009 without touching movie/voice/seek')

    // 3. Persistence across guest reload (sessionStorage).
    await guest.reload()
    await guest.waitForFunction(() => document.querySelector('input[aria-label="Seek movie"]')?.max > 10, null, { timeout: 20000 })
    await installChimeSpy(guest)
    await triggerBtn(guest).click()
    assert.equal(await guest.getByTestId('notification-volume').inputValue(), '50')
    assert.equal(await guest.getByTestId('notification-volume-value').innerText(), '50%')

    // 4. 0% via keyboard Home -> 0 tones synthesized.
    await guest.getByTestId('notification-volume').focus()
    await guest.keyboard.press('Home')
    assert.equal(await guest.getByTestId('notification-volume').inputValue(), '0')
    assert.equal(await guest.getByTestId('notification-volume-value').innerText(), '0%')
    await closeBtn(guest).click()
    const r0 = await triggerNotificationEvent(host, guest, true)
    assert.equal(r0.tones, 0, `expected 0 tones at 0%, got ${JSON.stringify(r0)}`)
    console.log('PASS | FR-046 50% persisted across reload; 0% silences chime with 0 tones')

    // 5. Mute/unmute at different volume levels (60% -> mute -> adjust to 35% -> still muted -> unmute plays 35%).
    await triggerBtn(guest).click()
    await guest.getByTestId('notification-volume').evaluate(el => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
      setter.call(el, '60')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await panel(guest).getByLabel('Mute chime').check()
    assert.equal(await guest.getByTestId('notification-volume-value').innerText(), '60% (muted)')
    await closeBtn(guest).click()
    const rMuted1 = await triggerNotificationEvent(host, guest, false)
    assert.equal(rMuted1.tones, 0, 'muted 60% must emit 0 tones')
    await triggerBtn(guest).click()
    await guest.getByTestId('notification-volume').evaluate(el => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
      setter.call(el, '35')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    assert.equal(await panel(guest).getByLabel('Mute chime').isChecked(), true, 'adjusting volume must not unmute')
    assert.equal(await guest.getByTestId('notification-volume-value').innerText(), '35% (muted)')
    await closeBtn(guest).click()
    const rMuted2 = await triggerNotificationEvent(host, guest, true)
    assert.equal(rMuted2.tones, 0, 'muted 35% must emit 0 tones')
    await triggerBtn(guest).click()
    await panel(guest).getByLabel('Mute chime').uncheck()
    assert.equal(await guest.getByTestId('notification-volume-value').innerText(), '35%')
    await closeBtn(guest).click()
    const r35 = await triggerNotificationEvent(host, guest, false)
    assert.equal(r35.tones, 2, `expected 2 chime tones after unmute at 35%, got ${JSON.stringify(r35)}`)
    assert(Math.abs(r35.peaks[0] - 0.018 * 0.35) < 1e-6, `expected peak ${0.018 * 0.35}, got ${r35.peaks}`)
    console.log('PASS | FR-046 mute/unmute keeps saved volume independently (60% -> muted -> 35% -> unmuted peak=0.0063)')

    // 6. Narrow mobile 360x740 layout check (fresh mobile context so chat starts closed, zero horizontal overflow).
    await ctx.close()
    const mCtx = await browser.newContext({ viewport: { width: 360, height: 740 }, isMobile: true, hasTouch: true })
    const mob = await mCtx.newPage()
    await mob.goto(`${base}/#join=${code}`, { waitUntil: 'domcontentloaded' })
    await mob.getByPlaceholder('Enter your name').fill('MobNotifVol')
    await mob.getByRole('button', { name: 'Join room' }).tap()
    await mob.waitForFunction(() => document.querySelector('input[aria-label="Seek movie"]')?.max > 10, null, { timeout: 20000 })
    await triggerBtn(mob).tap()
    await panel(mob).waitFor()
    const overflow = await panel(mob).evaluate(el => el.scrollWidth > el.clientWidth + 1)
    assert.equal(overflow, false, 'notification panel overflows horizontally on 360x740')
    console.log('PASS | FR-046 mobile 360x740 notification panel has zero overflow')
    await mCtx.close()

    console.log('\nNOTIFICATION_VOLUME_FR046_ALL_PASS (6/6)')
  } finally {
    await browser?.close()
    await native?.close()
    app.kill()
  }
}

main().catch(err => { console.error(err); process.exit(1) })
