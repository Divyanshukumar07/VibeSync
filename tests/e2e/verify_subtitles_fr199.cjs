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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CUSub199{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CUSub199]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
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

const injectSubtitlesScript = () => {
  window.__fr199OverrideSubs = null
  const OrigWS = window.WebSocket
  window.WebSocket = function (...args) {
    const ws = new OrigWS(...args)
    const origAdd = ws.addEventListener.bind(ws)
    let userOnMessage = null
    const rewrite = ev => {
      if (!window.__fr199OverrideSubs) return ev
      try {
        const d = JSON.parse(ev.data)
        if (d.movie) {
          d.movie = { ...d.movie, subtitles: window.__fr199OverrideSubs }
          return new MessageEvent('message', { data: JSON.stringify(d) })
        }
      } catch {}
      return ev
    }
    ws.addEventListener = (type, listener, opts) => {
      if (type !== 'message' || typeof listener !== 'function') return origAdd(type, listener, opts)
      return origAdd(type, ev => listener(rewrite(ev)), opts)
    }
    Object.defineProperty(ws, 'onmessage', {
      configurable: true,
      get: () => userOnMessage,
      set: fn => {
        userOnMessage = fn
        origAdd('message', ev => { if (userOnMessage) userOnMessage(rewrite(ev)) })
      },
    })
    return ws
  }
  window.WebSocket.prototype = OrigWS.prototype
  Object.assign(window.WebSocket, OrigWS)
}

async function checkMenuBounds(page, label) {
  const menu = page.getByTestId('cc-menu')
  const box = await menu.boundingBox()
  const vp = page.viewportSize()
  const overflow = await menu.evaluate(el => el.scrollWidth > el.clientWidth + 1)
  assert(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= vp.width + 1 && box.y + box.height <= vp.height + 1,
    `${label}: cc-menu out of bounds ${JSON.stringify(box)} vp=${JSON.stringify(vp)}`)
  assert.equal(overflow, false, `${label}: cc-menu has horizontal overflow`)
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
    await host.getByPlaceholder('Enter your name').fill('HostFR199')
    await host.getByRole('switch').uncheck()
    await host.getByRole('button', { name: 'Create room', exact: true }).click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const base = `http://127.0.0.1:${new URL(host.url()).port}`

    browser = await chromium.launch({
      executablePath: process.env.VIBESYNC_BROWSER || undefined,
      headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    })

    // 1. Real eac3-long-sub.mkv (SRT + ASS plain): NO false unsupported warnings, ASS note visible.
    await openMovie(host, path.join(root, '.tools', 'eac3-long-sub.mkv'))
    await host.waitForSelector('[data-testid="cc-trigger"]:not(:disabled)', { timeout: 25000 })
    const gCtx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const guest = await gCtx.newPage()
    await guest.goto(`${base}/#join=${code}`, { waitUntil: 'domcontentloaded' })
    await guest.getByPlaceholder('Enter your name').fill('GuestSubReal')
    await guest.getByRole('button', { name: 'Join room' }).click()
    await guest.waitForSelector('[data-testid="cc-trigger"]:not(:disabled)', { timeout: 25000 })
    await guest.getByTestId('cc-trigger').click()
    await guest.getByTestId('cc-menu').waitFor({ state: 'visible' })
    assert.equal(await guest.getByTestId('cc-unsupported-section').count(), 0, 'eac3-long-sub.mkv must NOT show unsupported section')
    assert.equal(await guest.getByTestId('cc-styled-note').isVisible(), true, 'ASS/SSA styled note must be visible')
    assert.match(await guest.getByTestId('cc-styled-note').innerText(), /plain text/i)
    await checkMenuBounds(guest, 'real-srt-ass-desktop')
    await guest.keyboard.press('Escape')
    console.log('PASS | FR-199 real SRT+ASS (eac3-long-sub.mkv): styled note shown, zero false unsupported warnings')
    await gCtx.close()

    // 2. Real movie.mp4 (no subtitles): NO unsupported section AND NO styled note.
    await openMovie(host, path.join(root, '.tools', 'movie.mp4'))
    await host.waitForFunction(() => document.querySelector('input[aria-label="Seek movie"]')?.max > 10, null, { timeout: 20000 })
    const nCtx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const noSub = await nCtx.newPage()
    await noSub.goto(`${base}/#join=${code}`, { waitUntil: 'domcontentloaded' })
    await noSub.getByPlaceholder('Enter your name').fill('GuestNoSub')
    await noSub.getByRole('button', { name: 'Join room' }).click()
    await noSub.waitForSelector('[data-testid="cc-trigger"]:not(:disabled)', { timeout: 20000 })
    await noSub.getByTestId('cc-trigger').click()
    assert.equal(await noSub.getByTestId('cc-unsupported-section').count(), 0, 'movie.mp4 must NOT show unsupported section')
    assert.equal(await noSub.getByTestId('cc-styled-note').count(), 0, 'movie.mp4 must NOT show styled note')
    console.log('PASS | FR-199 no-subtitle movie.mp4: zero false warnings')
    await nCtx.close()

    // 3. Mixed SRT + ASS + PGS + VOBSUB + DVBSUB (desktop + keyboard + mobile 390x844 & 360x740).
    const mixedSubs = [
      { index: 0, language: 'eng', title: 'English', codec: 'subrip', kind: 'text' },
      { index: 1, language: 'jpn', title: 'Styled ASS', codec: 'ass', kind: 'styled', styled: true },
      { index: -1, language: 'eng', title: 'English', codec: 'hdmv_pgs_subtitle', kind: 'bitmap', unsupported: true },
      { index: -1, language: 'hin', codec: 'dvd_subtitle', kind: 'bitmap', unsupported: true },
      { index: -1, codec: 'dvb_subtitle', kind: 'bitmap', unsupported: true },
    ]
    const mixCtx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const mix = await mixCtx.newPage()
    await mix.addInitScript(injectSubtitlesScript)
    await mix.addInitScript(subs => { window.__fr199OverrideSubs = subs }, mixedSubs)
    await mix.goto(`${base}/#join=${code}`, { waitUntil: 'domcontentloaded' })
    await mix.getByPlaceholder('Enter your name').fill('GuestMixed')
    await mix.getByRole('button', { name: 'Join room' }).click()
    await mix.waitForSelector('[data-testid="cc-trigger"]:not(:disabled)', { timeout: 20000 })
    await mix.getByTestId('cc-trigger').click()
    await mix.getByTestId('cc-unsupported-section').waitFor({ state: 'visible' })
    const sectionText = await mix.getByTestId('cc-unsupported-section').innerText()
    assert.match(sectionText, /PGS/i)
    assert.match(sectionText, /VOBSUB/i)
    assert.match(sectionText, /DVBSUB/i)
    assert.match(sectionText, /Unsupported bitmap/i)
    assert.equal(await mix.getByTestId('cc-styled-note').isVisible(), true)
    const disabledButtons = await mix.locator('[data-testid="cc-unsupported-section"] button').all()
    assert.equal(disabledButtons.length, 3)
    for (const b of disabledButtons) {
      assert.equal(await b.isDisabled(), true, 'unsupported track must be disabled')
      assert.equal(await b.getAttribute('aria-disabled'), 'true')
    }
    // Verify supported English label was NOT renumbered by English PGS track.
    assert.equal(await mix.locator('[data-value="emb:0"]').innerText(), 'English · SUBRIP')
    // Keyboard navigation skips disabled unsupported rows.
    await mix.keyboard.press('End')
    const focusedEnd = await mix.evaluate(() => document.activeElement?.getAttribute('data-value'))
    assert.equal(focusedEnd, 'load', `End key must land on enabled Load SRT/VTT…, got ${focusedEnd}`)
    await mix.keyboard.press('Home')
    const focusedHome = await mix.evaluate(() => document.activeElement?.getAttribute('data-value'))
    assert.equal(focusedHome, 'off', `Home key must land on Off, got ${focusedHome}`)
    await checkMenuBounds(mix, 'mixed-desktop-1280x720')
    await mix.keyboard.press('Escape')
    await mix.getByTestId('cc-menu').waitFor({ state: 'hidden' })
    console.log('PASS | FR-199 mixed desktop + keyboard: PGS/VOBSUB/DVBSUB disabled, skipped by arrows/End, supported SRT unnumbered')
    await mixCtx.close()

    // Mobile portrait 390x844 and narrow 360x740.
    const mCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })
    const mob = await mCtx.newPage()
    await mob.addInitScript(injectSubtitlesScript)
    await mob.addInitScript(subs => { window.__fr199OverrideSubs = subs }, mixedSubs)
    await mob.goto(`${base}/#join=${code}`, { waitUntil: 'domcontentloaded' })
    await mob.getByPlaceholder('Enter your name').fill('GuestMob199')
    await mob.getByRole('button', { name: 'Join room' }).tap()
    await mob.waitForSelector('[data-testid="cc-trigger"]:not(:disabled)', { timeout: 20000 })
    await mob.getByTestId('cc-trigger').tap()
    await mob.getByTestId('cc-unsupported-section').waitFor({ state: 'visible' })
    await checkMenuBounds(mob, 'mixed-mobile-390x844')
    await mob.setViewportSize({ width: 360, height: 740 })
    await wait(200)
    await checkMenuBounds(mob, 'mixed-mobile-360x740')
    console.log('PASS | FR-199 mobile 390x844 & 360x740: bounded popover, zero horizontal overflow')
    await mCtx.close()

    // 4. Bitmap-only movie: meta-line discloses unsupported bitmap subtitles, Off & Load SRT/VTT still work.
    const bitmapOnly = [
      { index: -1, language: 'eng', codec: 'hdmv_pgs_subtitle', kind: 'bitmap', unsupported: true },
    ]
    const bCtx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const bm = await bCtx.newPage()
    await bm.addInitScript(injectSubtitlesScript)
    await bm.addInitScript(subs => { window.__fr199OverrideSubs = subs }, bitmapOnly)
    await bm.goto(`${base}/#join=${code}`, { waitUntil: 'domcontentloaded' })
    await bm.getByPlaceholder('Enter your name').fill('GuestBitmapOnly')
    await bm.getByRole('button', { name: 'Join room' }).click()
    await bm.waitForSelector('[data-testid="cc-trigger"]:not(:disabled)', { timeout: 20000 })
    await bm.waitForFunction(() => document.querySelector('input[aria-label="Seek movie"]')?.max > 10, null, { timeout: 20000 })
    const meta = await bm.locator('.movie-meta-line').innerText()
    assert.match(meta, /bitmap subtitles unsupported/i, `expected bitmap-only meta notice, got: ${meta}`)
    await bm.getByTestId('cc-trigger').click()
    assert.equal(await bm.getByTestId('cc-styled-note').count(), 0, 'bitmap-only must NOT show ASS styled note')
    assert.equal(await bm.locator('[data-value="off"]').isVisible(), true)
    assert.equal(await bm.locator('[data-value="load"]').isVisible(), true)
    assert.equal(await bm.getByTestId('cc-unsupported-section').isVisible(), true)
    console.log('PASS | FR-199 bitmap-only movie: meta-line disclosed, Off & Load SRT/VTT remain usable')
    await bCtx.close()

    console.log('\nSUBTITLES_FR199_ALL_PASS (4/4)')
  } finally {
    await browser?.close()
    await native?.close()
    app.kill()
  }
}

main().catch(err => { console.error(err); process.exit(1) })
