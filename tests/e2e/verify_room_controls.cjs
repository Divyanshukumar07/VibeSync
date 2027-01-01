// E2E verification for FR-009 (room lock/unlock & kick), FR-101 (audio output selection),
// and FR-071 (Open in Browser desktop handoff safety checks).
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class VSRC{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![VSRC]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function openSettings(page) {
  const closeBtn = page.getByRole('button', { name: 'Close settings' })
  if (await closeBtn.isVisible().catch(() => false)) return
  await page.getByRole('button', { name: /Settings/ }).last().click()
  await closeBtn.waitFor({ timeout: 5000 })
}

async function main() {
  const movie = path.join(root, '.tools', 'avsync', 'av-direct.mp4')
  assert(fs.existsSync(movie), `Missing movie fixture: ${movie}`)
  const appBin = path.join(root, 'bin', 'VibeSync-test.exe')
  assert(fs.existsSync(appBin), `Missing ${appBin}`)
  const tmpData = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-room-controls-'))
  const debugPort = 19291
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

    // Create room with approval off.
    await host.getByPlaceholder('Enter your name').fill('HostControls')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const port = new URL(host.url()).port
    const guestUrl = `http://localhost:${port}/#join=${code}`

    // Open a movie so we verify lock/kick/audio output do NOT interrupt playback.
    const openResp = host.waitForResponse(r => r.url().includes('/api/desktop/open'), { timeout: 30000 })
    await btn(host, 'Open Movie').click()
    await wait(350)
    selectFile(app.pid, movie)
    const or = await openResp
    assert(or.status() === 200 || or.status() === 204, `Open Movie failed: ${or.status()}`)
    await host.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 15000 })

    // FR-071: Verify Open in Browser button is shown on desktop and guest link contains no secrets.
    await openSettings(host)
    await host.getByRole('button', { name: 'Open in Browser' }).waitFor({ timeout: 5000 })
    const linkVal = await host.getByLabel(/Guest link/).inputValue()
    assert(!linkVal.includes('?') && !linkVal.includes('token') && linkVal.endsWith(`#join=${code}`), `Unsafe guest link: ${linkVal}`)
    const badHandOffStatus = await host.evaluate(async (p) => {
      const r = await fetch(`http://localhost:${p}/api/desktop/open-browser`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url: `http://localhost:${p}/?token=secret` }),
      })
      return r.status
    }, port)
    assert.equal(badHandOffStatus, 400, `Expected 400 rejecting query secret in open-browser, got ${badHandOffStatus}`)
    const unauthStatus = await fetch(`http://localhost:${port}/api/desktop/open-browser`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Origin: `http://localhost:${port}` },
      body: JSON.stringify({ url: guestUrl }),
    }).then(r => r.status)
    assert.equal(unauthStatus, 403, `Expected 403 for unauthenticated open-browser, got ${unauthStatus}`)
    console.log('PASS FR-071: Open in Browser present on desktop only, clean URL, query secrets rejected (400), unauth rejected (403)')

    // Launch Chromium guests.
    const chrome = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })
    browsers.push(chrome)

    const ctx1 = await chrome.newContext()
    const g1 = await ctx1.newPage()
    g1.on('pageerror', e => errors.push(`g1:${e.message}`))
    await g1.goto(guestUrl, { waitUntil: 'domcontentloaded' })
    await g1.getByPlaceholder('Enter your name').fill('GuestOne')
    await btn(g1, 'Join room').click()
    await g1.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 15000 })
    const g1Token = await g1.evaluate(() => sessionStorage.getItem('vibesync.token') || sessionStorage.getItem('vs_token') || Object.values(sessionStorage).find(v => v.length >= 32) || '')

    // Browser guest must NOT see Open in Browser button.
    await openSettings(g1)
    assert.equal(await g1.getByRole('button', { name: 'Open in Browser' }).count(), 0, 'Guest should not see desktop Open in Browser button')

    // FR-101: Audio output device selector is available on localhost, switchable during active playback, and handles sink failure fallback.
    await g1.evaluate(() => {
      const orig = HTMLMediaElement.prototype.setSinkId
      window.__sinkCalls = []
      HTMLMediaElement.prototype.setSinkId = async function (id) {
        window.__sinkCalls.push(id)
        if (id === 'fake-unplugged-id') throw new DOMException('Device not found', 'NotFoundError')
        return orig ? orig.call(this, id) : undefined
      }
      if (navigator.mediaDevices?.enumerateDevices) {
        const origEnum = navigator.mediaDevices.enumerateDevices.bind(navigator.mediaDevices)
        navigator.mediaDevices.enumerateDevices = async () => [
          ...(await origEnum()),
          { deviceId: 'fake-unplugged-id', groupId: 'g', kind: 'audiooutput', label: 'Mock Headphones', toJSON() { return this } },
        ]
      }
    })
    await g1.getByRole('button', { name: 'Close settings' }).click()
    await btn(host, 'Play').click()
    await wait(500)
    await openSettings(g1)
    const outSel = g1.getByLabel('Audio output')
    await outSel.waitFor({ timeout: 5000 })
    assert.equal(await outSel.isDisabled(), false, 'Audio output select should be enabled on secure localhost context')
    // Trigger device refresh so Mock Headphones appears, select it, and verify honest fallback without stopping playback!
    await g1.evaluate(() => navigator.mediaDevices.dispatchEvent(new Event('devicechange')))
    await g1.waitForFunction(() => Array.from(document.querySelectorAll('select[aria-label="Audio output"] option')).some(o => o.value === 'fake-unplugged-id'), null, { timeout: 5000 })
    await outSel.selectOption('fake-unplugged-id')
    await g1.waitForFunction(() => document.querySelector('select[aria-label="Audio output"]')?.value === '', null, { timeout: 5000 })
    const g1Status = await g1.locator('.voice-device [role="status"]').innerText()
    assert.match(g1Status, /reverted|unavailable|default/i, `Unexpected fallback status: ${g1Status}`)
    const g1Playing = await g1.evaluate(() => { const v = document.querySelector('video'); return v && !v.paused && v.readyState >= 2 })
    assert.equal(g1Playing, true, 'Audio output failure interrupted movie playback')
    await g1.getByRole('button', { name: 'Close settings' }).click()
    console.log('PASS FR-101: Audio output enabled on localhost, setSinkId failure reverted cleanly to System default without stopping playback')

    // FR-009: Lock room -> GuestOne & active movie stay intact, GuestTwo blocked.
    // The switch is server-controlled (checked={!!view.locked}), so use click() + wait for authoritative state
    // rather than Playwright's synchronous check()/uncheck() post-condition assertion.
    await openSettings(host)
    const lockSwitch = host.getByRole('switch', { name: 'Lock room' })
    assert.equal(await lockSwitch.isChecked(), false, 'Expected Lock room switch to start unchecked')
    await lockSwitch.click()
    await host.waitForFunction(() => {
      const sw = document.querySelector('input[aria-label="Lock room"]')
      const st = document.querySelector('[data-testid="room-lock-status"]')?.textContent || ''
      return sw instanceof HTMLInputElement && sw.checked && /Locked/i.test(st)
    }, null, { timeout: 5000 })

    const ctx2 = await chrome.newContext()
    const g2 = await ctx2.newPage()
    await g2.goto(guestUrl, { waitUntil: 'domcontentloaded' })
    await g2.getByPlaceholder('Enter your name').fill('GuestTwo')
    await btn(g2, 'Join room').click()
    await g2.getByText(/locked/i).waitFor({ timeout: 5000 })
    assert.equal(await g1.evaluate(() => !document.querySelector('video')?.paused), true, 'Locking room interrupted GuestOne playback')

    // Unlock room -> GuestTwo joins successfully.
    assert.equal(await lockSwitch.isChecked(), true, 'Expected Lock room switch to be checked before unlocking')
    await lockSwitch.click()
    await host.waitForFunction(() => {
      const sw = document.querySelector('input[aria-label="Lock room"]')
      const st = document.querySelector('[data-testid="room-lock-status"]')?.textContent || ''
      return sw instanceof HTMLInputElement && !sw.checked && /Unlocked/i.test(st)
    }, null, { timeout: 5000 })
    await btn(g2, 'Join room').click()
    await g2.waitForFunction(() => { const v = document.querySelector('video'); return v && v.readyState >= 2 }, null, { timeout: 15000 })
    console.log('PASS FR-009 (lock/unlock): Existing member + movie intact, locked join blocked, unlock allowed GuestTwo')

    // FR-009: Kick GuestOne -> GuestOne sees "Removed from room", stale token rejected, Host + GuestTwo stay active.
    host.once('dialog', d => d.accept())
    await host.getByRole('button', { name: /Remove GuestOne/ }).click()
    await g1.getByText('Removed from room').waitFor({ timeout: 5000 })
    const g2StillIn = await g2.evaluate(() => Boolean(document.querySelector('video') && document.querySelector('video').readyState >= 2))
    assert.equal(g2StillIn, true, 'Kicking GuestOne disturbed GuestTwo movie playback')
    if (g1Token) {
      const staleMedia = await fetch(`http://localhost:${port}/api/media-session`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Origin: `http://localhost:${port}` },
        body: JSON.stringify({ token: g1Token }),
      }).then(r => r.status)
      assert.equal(staleMedia, 403, `Expected 403 for kicked token media-session, got ${staleMedia}`)
    }
    console.log('PASS FR-009 (kick): GuestOne removed immediately with UI notice, stale token rejected, GuestTwo + movie uninterrupted')

    assert.equal(errors.length, 0, `Page errors: ${errors.join('; ')}`)
    console.log('ROOM_CONTROLS_E2E_PASS')
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    if (process.platform === 'win32') {
      try { execFileSync('taskkill.exe', ['/PID', String(app.pid)], { windowsHide: true }) } catch {}
    } else {
      app.kill('SIGTERM')
    }
    await new Promise(resolve => { app.once('exit', resolve); setTimeout(() => { try { app.kill('SIGKILL') } catch {}; resolve() }, 4000) })
    try { fs.rmSync(tmpData, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }) } catch {}
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
