// E2E verification for FR-040 (floating draggable/clamped/dockable chat panel)
// and FR-041 (active vs idle chat opacity dimming without pausing movie playback).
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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CUChatPol{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CUChatPol]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function main() {
  const procs = []
  const browsers = []
  let passed = 0
  const pass = msg => { passed++; console.log(`PASS | ${msg}`) }

  try {
    const port = await freePort()
    const baseUrl = `http://localhost:${port}`
    const serverProc = spawn(path.join(root, 'bin/vibesync-server.exe'), ['-web', path.join(root, 'frontend/dist'), '-port', String(port)])
    procs.push(serverProc)
    for (let i = 0; i < 50; i++) {
      try { if ((await fetch(`${baseUrl}/api/health`)).ok) break } catch { await wait(150) }
    }

    const browser = await chromium.launch({ headless: true })
    browsers.push(browser)
    const hCtx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const gCtx = await browser.newContext({ viewport: { width: 1280, height: 720 } })
    const host = await hCtx.newPage()
    const guest = await gCtx.newPage()

    await host.goto(baseUrl)
    await host.getByPlaceholder('Enter your name').fill('ChatHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()

    await guest.goto(`${baseUrl}/#join=${code}`)
    await guest.getByPlaceholder('Enter your name').fill('ChatGuest')
    await btn(guest, 'Join room').click()
    await guest.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })

    // 1. Default desktop layout stays docked (Milestone 3A.2 preserved), Float button expands movie area!
    const chatPanel = host.getByRole('region', { name: 'Room chat' })
    const toggleBtn = host.getByTestId('chat-layout-toggle')
    assert.equal(await chatPanel.getAttribute('data-chat-layout'), 'docked')
    assert.equal((await toggleBtn.innerText()).trim(), 'Float')
    const mainDockedW = await host.locator('.watch-main').evaluate(el => Math.round(el.getBoundingClientRect().width))

    // Seed a chat message first to confirm messages survive Float <-> Dock <-> Reload.
    await chatPanel.getByLabel('Chat message').fill('hello floating world')
    await btn(chatPanel, 'Send').click()
    await guest.getByText('hello floating world').waitFor({ timeout: 5000 })
    await host.getByRole('heading', { name: 'Chat' }).click({ position: { x: 10, y: 10 } }).catch(() => {})

    await toggleBtn.click()
    await host.waitForTimeout(260)
    assert.equal(await chatPanel.getAttribute('data-chat-layout'), 'floating')
    assert.equal((await toggleBtn.innerText()).trim(), 'Dock')
    const mainFloatW = await host.locator('.watch-main').evaluate(el => Math.round(el.getBoundingClientRect().width))
    assert.ok(mainFloatW > mainDockedW + 150, `expected watch-main to expand when chat floats (docked=${mainDockedW}, float=${mainFloatW})`)
    assert.equal(await chatPanel.getByText('hello floating world').isVisible(), true)
    assert.equal(await guest.getByRole('region', { name: 'Room chat' }).getAttribute('data-chat-layout'), 'docked', 'layout choice must be personal')
    pass(`FR-040 default docked (${mainDockedW}px) -> Float expands main (${mainFloatW}px) and preserves messages personally`)

    // 2. Drag floating chat far past top-left and bottom-right -> strictly viewport-clamped!
    const startBox = await chatPanel.boundingBox()
    const dragHead = host.locator('.chat-heading')
    const headBox = await dragHead.boundingBox()
    const startX = headBox.x + 28
    const startY = headBox.y + headBox.height / 2

    // Drag to top-left off-screen (-200, -200) -> clamped >= 8px.
    await host.mouse.move(startX, startY)
    await host.mouse.down()
    await host.mouse.move(-200, -200, { steps: 6 })
    await host.mouse.up()
    await host.waitForTimeout(100)
    const topLeftBox = await chatPanel.boundingBox()
    assert.ok(Math.abs(topLeftBox.x - startBox.x) > 50, `expected panel to move when dragged (from ${startBox.x} to ${topLeftBox.x})`)
    assert.ok(topLeftBox.x >= 7 && topLeftBox.y >= 7, `panel escaped top-left bounds: ${JSON.stringify(topLeftBox)}`)

    // Drag to bottom-right off-screen (2000, 1500) -> clamped strictly inside 1280x720.
    const h2 = await dragHead.boundingBox()
    await host.mouse.move(h2.x + 28, h2.y + h2.height / 2)
    await host.mouse.down()
    await host.mouse.move(2000, 1500, { steps: 6 })
    await host.mouse.up()
    await host.waitForTimeout(100)
    const botRightBox = await chatPanel.boundingBox()
    assert.ok(botRightBox.x + botRightBox.width <= 1280 - 7 && botRightBox.y + botRightBox.height <= 720 - 7, `panel escaped bottom-right bounds: ${JSON.stringify(botRightBox)}`)

    // Resize smaller -> automatically re-clamps strictly inside viewport!
    await host.setViewportSize({ width: 820, height: 520 })
    await host.waitForTimeout(150)
    const resizedBox = await chatPanel.boundingBox()
    assert.ok(resizedBox.x >= 7 && resizedBox.y >= 7 && resizedBox.x + resizedBox.width <= 820 - 7 && resizedBox.y + resizedBox.height <= 520 - 7, `panel escaped resized 820x520 viewport: ${JSON.stringify(resizedBox)}`)
    await host.setViewportSize({ width: 1280, height: 720 })
    await host.waitForTimeout(150)
    pass(`FR-040 floating drag moved & clamped (topLeft=${Math.round(topLeftBox.x)},${Math.round(topLeftBox.y)}; botRight=${Math.round(botRightBox.x)},${Math.round(botRightBox.y)}; resize-clamped)`)

    // 3. FR-041 active vs idle opacity dimming (move pointer out, blur input, wait >4s -> dims; hover/incoming msg -> crisp 1.0!).
    await host.mouse.move(40, 40)
    await host.evaluate(() => { (document.activeElement instanceof HTMLElement) && document.activeElement.blur() })
    await host.waitForTimeout(4400)
    const idleState = await chatPanel.evaluate(el => ({
      attr: el.getAttribute('data-chat-idle'),
      opacity: parseFloat(getComputedStyle(el).opacity),
    }))
    assert.equal(idleState.attr, 'true')
    assert.ok(idleState.opacity < 0.72, `expected dimmed floating idle opacity < 0.72, got ${idleState.opacity}`)

    // Hover brings opacity straight back to 1.0!
    const hoverBox = await chatPanel.boundingBox()
    await host.mouse.move(hoverBox.x + 20, hoverBox.y + 80)
    await host.waitForTimeout(400)
    const activeState = await chatPanel.evaluate(el => ({
      attr: el.getAttribute('data-chat-idle'),
      opacity: parseFloat(getComputedStyle(el).opacity),
    }))
    assert.equal(activeState.attr, 'false')
    assert.ok(activeState.opacity > 0.95, `expected crisp active opacity ~1.0 on hover, got ${activeState.opacity}`)

    // Incoming message wakes idle chat back to active opacity too!
    await host.mouse.move(40, 40)
    await host.waitForTimeout(4300)
    assert.equal(await chatPanel.getAttribute('data-chat-idle'), 'true')
    await guest.getByLabel('Chat message').fill('wake up chat')
    await btn(guest.getByRole('region', { name: 'Room chat' }), 'Send').click()
    await chatPanel.getByText('wake up chat').waitFor({ timeout: 5000 })
    assert.equal(await chatPanel.getAttribute('data-chat-idle'), 'false')
    pass(`FR-041 floating idle opacity=${idleState.opacity.toFixed(2)} -> hover=${activeState.opacity.toFixed(2)}, incoming msg wakes chat`)

    // 4. Reload persists floating layout & position; Dock button snaps back to right-side; Escape minimizes to launcher!
    await host.reload()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    assert.equal(await host.getByRole('region', { name: 'Room chat' }).getAttribute('data-chat-layout'), 'floating')
    await host.getByTestId('chat-layout-toggle').click()
    await host.waitForTimeout(220)
    assert.equal(await host.getByRole('region', { name: 'Room chat' }).getAttribute('data-chat-layout'), 'docked')
    await host.getByRole('region', { name: 'Room chat' }).getByLabel('Chat message').focus()
    await host.keyboard.press('Escape')
    assert.equal(await host.getByRole('region', { name: 'Room chat' }).count(), 0)
    await host.getByRole('button', { name: /^Chat(?:,|$)/ }).click()
    assert.equal(await host.getByRole('region', { name: 'Room chat' }).isVisible(), true)
    pass('FR-040 reload persists floating layout, Dock restores side panel, Escape minimizes to launcher')

    // 5. Mobile 360x740 floating chat fits strictly inside viewport with zero overflow.
    const mCtx = await browser.newContext({ viewport: { width: 360, height: 740 }, hasTouch: true, isMobile: true })
    const mPage = await mCtx.newPage()
    await mPage.goto(`${baseUrl}/#join=${code}`)
    await mPage.getByPlaceholder('Enter your name').fill('MobChat')
    await btn(mPage, 'Join room').click()
    await mPage.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
    await mPage.getByRole('button', { name: /^Chat(?:,|$)/ }).click()
    await mPage.getByTestId('chat-layout-toggle').click()
    await mPage.waitForTimeout(200)
    const mBox = await mPage.getByRole('region', { name: 'Room chat' }).boundingBox()
    assert.ok(mBox.x >= 0 && mBox.y >= 0 && mBox.x + mBox.width <= 360 && mBox.y + mBox.height <= 740, `mobile floating chat out of bounds: ${JSON.stringify(mBox)}`)
    await mCtx.close()
    pass(`FR-040 mobile 360x740 floating chat clamped (${Math.round(mBox.width)}x${Math.round(mBox.height)} at ${Math.round(mBox.x)},${Math.round(mBox.y)})`)

    await hCtx.close()
    await gCtx.close()
    serverProc.kill()

    // 6. Desktop movie + fullscreen: floating & idling chat NEVER pauses movie or exits fullscreen!
    const moviePath = path.join(root, '.tools', 'movie.mp4')
    const desktopProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19252'])
    procs.push(desktopProc)
    let dBrowser
    for (let i = 0; i < 80; i++) {
      try { dBrowser = await chromium.connectOverCDP('http://127.0.0.1:19252'); break } catch { await wait(250) }
    }
    assert(dBrowser, 'WebView2 desktop host did not expose CDP')
    browsers.push(dBrowser)
    const dHost = dBrowser.contexts()[0].pages()[0] || await dBrowser.contexts()[0].waitForEvent('page')
    await dHost.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await dHost.getByPlaceholder('Enter your name').fill('DeskChatHost')
    await btn(dHost, 'Create room').click()
    await dHost.getByTestId('room-code').waitFor({ timeout: 5000 })
    await dHost.getByRole('button', { name: 'Open Movie' }).click()
    selectFile(desktopProc.pid, moviePath)
    await dHost.locator('video').waitFor({ timeout: 10000 })
    await dHost.waitForFunction(() => (document.querySelector('video')?.duration ?? 0) > 0, null, { timeout: 10000 })
    // Start authoritative room playback via the UI Play button so server sync keeps playing.
    await dHost.getByRole('button', { name: 'Play', exact: true }).click()
    await dHost.waitForFunction(() => document.querySelector('video')?.paused === false, null, { timeout: 5000 })
    await dHost.getByTestId('chat-layout-toggle').click()
    await dHost.waitForTimeout(150)
    await dHost.getByRole('button', { name: 'Fullscreen' }).last().click()
    await dHost.waitForTimeout(250)
    const dChat = dHost.getByRole('region', { name: 'Room chat' })
    assert.equal(await dChat.isVisible(), true)
    assert.equal(await dHost.evaluate(() => document.querySelector('video')?.paused), false)
    await dChat.getByLabel('Chat message').fill('still playing')
    await dHost.keyboard.press('Escape') // First Escape closes chat, keeps movie playing & fullscreen!
    await dHost.waitForTimeout(150)
    assert.equal(await dChat.count(), 0)
    assert.equal(await dHost.evaluate(() => document.querySelector('video')?.paused), false)
    pass('FR-040 / FR-041 desktop movie fullscreen: floating chat visible, typing/Escape never pause movie')

    console.log(`\nCHAT_POLISH_FR040_FR041_ALL_PASS (${passed}/6)`)
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
  }
}

main().catch(err => {
  console.error(err)
  process.exitCode = 1
})
