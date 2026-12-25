// Native host, native guest and browser guest. Select the printed fixture in
// the native dialog with Agent Desktop. CDP measures actual media timelines.
const assert = require('node:assert/strict')
const path = require('node:path')
const { spawn, execFileSync } = require('node:child_process')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')
const root = path.resolve(__dirname, '..', '..')
const apps = [], browsers = []
const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
const button = (page, name) => page.getByRole('button', { name, exact: true }).last()
function inspectNativePlayer(pid) {
  const command = `
    $windows = (agent-desktop list-windows --app VibeSync-test | ConvertFrom-Json).data
    $window = $windows | Where-Object { $_.pid -eq ${pid} -and $_.title -eq 'VibeSync' } | Select-Object -First 1
    if (-not $window) { throw 'Native host window unavailable' }
    $focus = agent-desktop --headed focus-window --window-id $window.id | ConvertFrom-Json
    if (-not $focus.ok) { throw 'Agent Desktop focus failed' }
    $snapshot = agent-desktop --headed snapshot --window-id $window.id --compact --max-depth 30 --timeout-ms 10000 | ConvertFrom-Json
    if (-not $snapshot.ok) { throw 'Agent Desktop snapshot failed' }
    function Find-Controls($node) {
      if ($node.name -match '^(Play|Pause|[+−]5s|Seek movie|Movie volume|Room fullscreen|Everyone can control playback|Playback control for|Notifications|Open Logs|Mute chime|Accept |Reject )') {
        [pscustomobject]@{name=$node.name; role=$node.role; states=$node.states}
      }
      foreach ($child in $node.children) { Find-Controls $child }
    }
    @(Find-Controls $snapshot.data.tree) | ConvertTo-Json -Depth 4 -Compress
  `
  try {
    const output = execFileSync('powershell.exe', ['-NoProfile', '-Command', command], { encoding: 'utf8', windowsHide: true, timeout: 30000 })
    console.log('NATIVE_ACCESSIBILITY ' + output.trim())
  } catch (error) { console.log('NATIVE_ACCESSIBILITY_UNAVAILABLE ' + error.message.split('\n')[0]) }
}
async function launch(port) {
  const proc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', String(port)])
  apps.push(proc)
  let browser
  for (let i = 0; i < 100; i++) {
    try { browser = await chromium.connectOverCDP(`http://127.0.0.1:${port}`); break } catch { await wait(250) }
  }
  assert(browser, 'WebView2 did not start')
  browsers.push(browser)
  const context = browser.contexts()[0]
  let page = context.pages()[0]
  if (!page) page = await context.waitForEvent('page')
  await page.getByPlaceholder('Enter your name').waitFor()
  return { page, proc }
}
async function waitPlayer(page) {
  await page.waitForFunction(() => document.querySelector('video')?.readyState >= 1)
  await page.evaluate(() => { document.querySelector('video').muted = true })
}
async function playing(page, expected) {
  await page.waitForFunction(value => {
    const v = document.querySelector('video'); return v && v.paused !== value
  }, expected)
}
async function position(page, target, tolerance = 0.5) {
  await page.waitForFunction(({ target, tolerance }) => {
    const v = document.querySelector('video'); return v && !v.seeking && Math.abs(v.currentTime - target) < tolerance
  }, { target, tolerance })
}
async function enabled(element, expected) {
  for (let i = 0; i < 50; i++) { if (await element.isEnabled() === expected) return; await wait(100) }
  throw new Error('Unexpected control permission')
}
async function run() {
  try {
    const host = await launch(19222), guest = await launch(19223)
    await host.page.getByPlaceholder('Enter your name').fill('Sync host')
    await host.page.getByRole('switch').uncheck()
    await button(host.page, 'Create room').click()
    await host.page.getByText('Your room', { exact: true }).waitFor()
    const code = await host.page.locator('.invite strong').innerText()
    const link = await host.page.locator('.invite input').inputValue()
    await button(guest.page, 'Join room').click()
    await guest.page.getByPlaceholder('Enter your name').fill('Native viewer')
    await guest.page.getByPlaceholder('8-character code').fill(code)
    await button(guest.page, 'Enter LAN address manually').click()
    await guest.page.getByPlaceholder('192.168.1.5:8787').fill(new URL(link).host)
    await button(guest.page, 'Join room').click()
    await guest.page.getByText('In the room', { exact: true }).waitFor()
    const browser = await chromium.launch({ headless: true, executablePath: process.env.VIBESYNC_BROWSER })
    browsers.push(browser)
    const external = await browser.newPage(process.env.VIBESYNC_PLAYER_TEST === '1' ? { hasTouch: true, viewport: { width: 1000, height: 760 } } : {})
    await external.goto(link)
    await external.getByPlaceholder('Enter your name').fill('Browser viewer')
    await button(external, 'Join room').click()
    await external.getByText('In the room', { exact: true }).waitFor()
    console.log('SELECT_FIXTURE ' + path.join(root, '.tools/movie.mp4') + ' HOST_PID ' + host.proc.pid)
    await button(host.page, 'Open Movie').click()
    await host.page.locator('video').waitFor({ timeout: 240000 })
    const pages = [host.page, guest.page, external]
    await Promise.all(pages.map(waitPlayer))
    inspectNativePlayer(host.proc.pid)
    if (process.env.VIBESYNC_NOTIFICATION_TEST === '1') {
      await require('./notifications-test.cjs')(host.page,guest.page,external,link,()=>inspectNativePlayer(host.proc.pid))
      host.page.once('dialog', dialog => dialog.accept())
      await button(host.page,'End room').click()
      return
    }
    if (process.env.VIBESYNC_PLAYER_TEST === '1') {
      await require('./player-test.cjs')(...pages)
      host.page.once('dialog', dialog => dialog.accept())
      await button(host.page, 'End room').click()
      await external.getByText('Room closed', { exact: true }).waitFor()
      return
    }
    await enabled(button(guest.page, 'Play'), false)
    await enabled(button(external, 'Play'), false)
    await button(host.page, 'Play').click()
    for (const p of pages) {
      const resume = button(p, 'Resume on this device')
      if (await resume.isVisible()) await resume.click()
      await playing(p, true)
    }
    await wait(2500)
    const samples = await Promise.all(pages.map(p => p.evaluate(() => document.querySelector('video').currentTime)))
    const drift = Math.max(...samples) - Math.min(...samples)
    console.log('DRIFT_SECONDS ' + drift.toFixed(3) + ' POSITIONS ' + samples.map(v => v.toFixed(3)).join(','))
    assert(drift < 1.0, 'playback drift exceeded recovery threshold')
    await button(host.page, 'Pause').click()
    await Promise.all(pages.map(p => playing(p, false)))
    // Seek via the actual slider, then skip via the host's button.
    await host.page.getByRole('slider', { name: 'Seek movie' }).evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '4')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await Promise.all(pages.map(p => position(p, 4)))
    await button(host.page, '+5s').click()
    await Promise.all(pages.map(p => position(p, 9)))
    console.log('PASS shared play pause seek skip')
    const all = host.page.getByRole('checkbox', { name: 'Everyone can control playback' })
    await all.check()
    await enabled(button(guest.page, 'Play'), true)
    await enabled(button(external, 'Play'), true)
    const nativeRule = host.page.getByRole('combobox', { name: /Playback control for Native viewer/ })
    const browserRule = host.page.getByRole('combobox', { name: /Playback control for Browser viewer/ })
    await nativeRule.selectOption('deny')
    await enabled(button(guest.page, 'Play'), false)
    await all.uncheck()
    await browserRule.selectOption('allow')
    await enabled(button(external, 'Play'), true)
    await button(external, '−5s').click()
    await Promise.all(pages.map(p => position(p, 4)))
    await nativeRule.selectOption('allow')
    await enabled(button(guest.page, 'Play'), true)
    await button(guest.page, '+5s').click()
    await Promise.all(pages.map(p => position(p, 9)))
    await nativeRule.selectOption('inherit')
    await enabled(button(guest.page, 'Play'), false)
    await external.reload()
    await waitPlayer(external)
    await position(external, 9)
    await enabled(button(external, 'Play'), true)
    await browserRule.selectOption('deny')
    await enabled(button(external, 'Play'), false)
    console.log('PASS default and individual overrides, desktop guest command, refresh reconnect')
    // Near the end, the host issues one pause and all viewers stop without
    // repeatedly seeking or restarting the movie.
    await host.page.getByRole('slider', { name: 'Seek movie' }).evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(Number(el.max) - 0.1))
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await wait(700)
    await button(host.page, 'Play').click()
    await wait(2000)
    await Promise.all(pages.map(p => playing(p, false)))
    console.log('PASS end-of-movie stops all players')
    host.page.once('dialog', dialog => dialog.accept())
    await button(host.page, 'End room').click()
    await external.getByText('Room closed', { exact: true }).waitFor()
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const app of apps) if (app.exitCode === null) app.kill()
  }
}
run().catch(err => { console.error(err); process.exitCode = 1 })
