// Run through sync-test.cjs with VIBESYNC_PLAYER_TEST=1.
const assert = require('node:assert/strict')
const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
const button = (p, name) => p.getByRole('button', { name, exact: true }).last()
const slider = p => p.getByRole('slider', { name: 'Seek movie' })

module.exports = async function (host, guest, browser) {
  const pages = [host, guest, browser]
  const duration = await host.locator('video').evaluate(v => v.duration)
  async function at(target, tolerance = 0.55) {
    await Promise.all(pages.map(p => p.waitForFunction(({ target, tolerance }) => {
      const v = document.querySelector('video'); return v && !v.seeking && Math.abs(v.currentTime - target) < tolerance
    }, { target, tolerance })))
  }
  async function point(page, target) {
    await slider(page).scrollIntoViewIfNeeded()
    const box = await slider(page).boundingBox()
    return { x: box.x + 8 + (box.width - 16) * target / duration, y: box.y + box.height / 2 }
  }
  async function clickSeek(page, target) {
    const { x, y } = await point(page, target)
    await page.mouse.click(x, y)
  }
  for (const p of pages) await p.evaluate(() => {
    window.seekFrames = []
    const original = WebSocket.prototype.send
    WebSocket.prototype.send = function (data) {
      try { const frame = JSON.parse(data); if (frame.action === 'seek') window.seekFrames.push(frame) } catch {}
      return original.call(this, data)
    }
  })
  if (process.env.VIBESYNC_PLAYER_FULLSCREEN_ONLY !== '1') {
  for (const target of process.env.VIBESYNC_PLAYER_RESUME === '1' ? [3] : [4, 12, 6, 15, 3]) {
    const prior = await host.evaluate(() => window.seekFrames.length)
    await clickSeek(host, target)
    await at(target)
    assert.equal(await host.evaluate(() => window.seekFrames.length), prior + 1, 'one click must send one command')
  }
  console.log(process.env.VIBESYNC_PLAYER_RESUME === '1' ? 'PASS setup seek' : 'PASS five single-click seeks without retries, one command each')
  await host.getByRole('checkbox', { name: 'Everyone can control playback' }).click()
  await guest.getByRole('button', { name: 'Play', exact: true }).waitFor()
  await guest.waitForFunction(() => !document.querySelector('input[aria-label="Seek movie"]').disabled)
  const start = await point(host, 3), end = await point(host, 12)
  const prior = await host.evaluate(() => window.seekFrames.length)
  await host.mouse.move(start.x, start.y); await host.mouse.down()
  await host.mouse.move(end.x, end.y, { steps: 6 })
  await clickSeek(guest, 7)
  await guest.waitForFunction(() => Math.abs(document.querySelector('video').currentTime - 7) < 0.55)
  assert(Math.abs(Number(await slider(host).inputValue()) - 12) < 0.55, 'remote revision overwrote drag preview')
  assert.equal(await host.evaluate(() => window.seekFrames.length), prior, 'seek sent before release')
  await host.mouse.up(); await at(12)
  assert.equal(await host.evaluate(() => window.seekFrames.length), prior + 1)
  await clickSeek(host, 3); await clickSeek(host, 9); await clickSeek(host, 14); await at(14)
  console.log('PASS competing revision during drag, release commit, rapid seeks')
  await host.getByRole('combobox', { name: /Playback control for Native viewer/ }).selectOption('deny')
  await guest.waitForFunction(() => document.querySelector('input[aria-label="Seek movie"]').disabled)
  const before = await guest.evaluate(() => window.seekFrames.length)
  await guest.locator('video').click(); await guest.keyboard.press('ArrowLeft'); await guest.keyboard.press('Space')
  await at(14)
  assert.equal(await guest.evaluate(() => window.seekFrames.length), before)
  assert(await guest.locator('video').evaluate(v => v.paused))
  await host.getByRole('combobox', { name: 'Seek interval' }).selectOption('10')
  await host.locator('video').click(); await host.keyboard.press('ArrowLeft'); await at(4)
  await host.keyboard.press('ArrowRight'); await at(14)
  await host.getByRole('combobox', { name: 'Seek interval' }).selectOption('5')
  await host.locator('video').click(); await host.keyboard.press('Space')
  await Promise.all(pages.map(p => p.waitForFunction(() => !document.querySelector('video').paused)))
  await host.keyboard.press('Space')
  await Promise.all(pages.map(p => p.waitForFunction(() => document.querySelector('video').paused)))
  await clickSeek(host, 8); await at(8)
  // Simulated mobile taps on the actual video surface, not synthetic commands.
  const surface = browser.locator('.movie-surface'); await surface.scrollIntoViewIfNeeded()
  const b = await surface.boundingBox()
  for (let i = 0; i < 2; i++) await browser.touchscreen.tap(b.x + b.width * 0.8, b.y + b.height / 2)
  await at(13)
  for (let i = 0; i < 2; i++) await browser.touchscreen.tap(b.x + b.width * 0.2, b.y + b.height / 2)
  await at(8)
  assert(await browser.locator('video').evaluate(v => v.paused))
  console.log('PASS permission gate, keyboard space/arrows, interval selection, left/right double taps')
  }
  for (const p of [browser, host]) {
    await p.evaluate(() => {
      window.fullscreenEvents = []
      for (const type of ['pointerdown', 'pointermove', 'focusin', 'keydown']) document.addEventListener(type, e => {
        window.fullscreenEvents.push({ type, t: Math.round(performance.now()), x: e.clientX, y: e.clientY, label: e.target?.getAttribute?.('aria-label') })
        if (window.fullscreenEvents.length > 30) window.fullscreenEvents.shift()
      }, true)
    })
    await button(p, 'Room fullscreen').click()
    await p.waitForFunction(() => {
      const v = document.querySelector('video'), r = v.getBoundingClientRect()
      const full = document.fullscreenElement?.classList.contains('movie') || document.documentElement.classList.contains('native-fullscreen')
      return full && Math.abs(r.width - innerWidth) <= 2 && Math.abs(r.height - innerHeight) <= 2 && getComputedStyle(v).objectFit === 'contain'
    })
    console.log('PASS ' + (p === host ? 'native' : 'browser') + ' full viewport video geometry')
    await p.mouse.move(10, 10); await wait(3300)
    let hidden = true
    await p.waitForFunction(() => Number(getComputedStyle(document.querySelector('.movie-controls')).opacity) < 0.1, null, { timeout: 8000 }).catch(async () => {
      hidden = false
      console.log('FULLSCREEN_HIDE_STATE ' + JSON.stringify(await p.evaluate(() => ({ quiet: document.querySelector('.movie-screen').className, opacity: getComputedStyle(document.querySelector('.movie-controls')).opacity, native: document.documentElement.className, focus: document.activeElement?.getAttribute('aria-label'), resume: !![...document.querySelectorAll('button')].find(b => b.textContent === 'Resume on this device'), now: Math.round(performance.now()), events: window.fullscreenEvents.slice(-6) }))))
    })
    await p.mouse.move(30, 30)
    await p.waitForFunction(() => Number(getComputedStyle(document.querySelector('.movie-controls')).opacity) > 0.9)
    await p.keyboard.press('Escape')
    await p.waitForFunction(() => !document.fullscreenElement && !document.documentElement.classList.contains('native-fullscreen'))
    console.log((hidden ? 'PASS ' : 'PARTIAL ') + (p === host ? 'native' : 'browser') + ' fullscreen, aspect ratio, ' + (hidden ? 'auto-hide, reveal' : 'auto-hide unverified') + ' and Escape')
    if (!hidden) throw Error('Fullscreen inactivity check failed')
  }
  console.log('PASS native and browser fullscreen bounds, aspect ratio, auto-hide, reveal and Escape')
  const samples = await Promise.all(pages.map(p => p.locator('video').evaluate(v => v.currentTime)))
  console.log('PAUSED_SPREAD_SECONDS ' + (Math.max(...samples) - Math.min(...samples)).toFixed(3))
}
