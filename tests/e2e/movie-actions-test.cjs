// Optional continuation of mkv-test.cjs with the same authenticated host and guests.
// Updated for the compact player dock and continuous 3-second Hold to Stop interaction.
const assert = require('node:assert/strict')
const { holdToStop } = require('../helpers/holdToStop.cjs')

module.exports = async function ({ pages, button, wait, all, pick }) {
  const [host, mobile, sender] = pages
  pages.forEach(p => p.setDefaultTimeout(15000))
  const stop = host.getByTestId('hold-stop-btn')
  const lock = button(host, 'Lock Hold to Stop')
  const unlock = button(host, 'Unlock Hold to Stop')
  const hint = host.getByText('Hold for 3 seconds to stop the movie.', { exact: true })
  const select = async (action, file) => {
    const response = host.waitForResponse(r => r.url().endsWith('/api/desktop/open'))
    await button(host, action).dispatchEvent('click')
    pick(file)
    const result = await response
    if (result.status() !== 204) throw Error(`Picker ${action} returned ${result.status()} ${await result.text()}`)
    if (file) await all(p => p.waitForFunction(name => document.querySelector('.movie-meta-line strong')?.textContent === name, file))
  }
  const waiting = () => all(p => p.getByRole('heading', { name: 'Waiting for movie' }).waitFor())
  const openChat = async p => {
    if (!await p.locator('.chat-panel').count()) await p.locator('.chat-trigger').click()
  }
  if (await mobile.locator('.chat-panel').count()) await button(mobile, 'Close chat').click()
  const sendChat = async text => {
    const input = sender.getByLabel('Chat message')
    await input.fill(text)
    await input.press('Enter')
    await host.getByText(text, { exact: true }).waitFor()
  }

  // Narrow mobile viewport layout and browser fullscreen Escape check.
  await mobile.setViewportSize({ width: 360, height: 740 })
  await mobile.evaluate(() => {
    document.querySelector('.dock-time').textContent = '0:45:20 / 1:53:30'
    const bar = document.querySelector('.movie-controls')
    if (bar.scrollWidth > bar.clientWidth || document.documentElement.scrollWidth > innerWidth) throw Error('mobile overflow')
  })
  await button(mobile, 'Room fullscreen').click()
  await mobile.waitForFunction(() => document.fullscreenElement?.classList.contains('watch-shell'))
  await mobile.keyboard.press('Escape')
  await mobile.waitForFunction(() => !document.fullscreenElement)
  await mobile.setViewportSize({ width: 1024, height: 760 })
  console.log('PASS narrow layout and browser fullscreen')

  // Synthetic voice stream (never accesses the real microphone).
  await sender.evaluate(() => {
    navigator.mediaDevices.getUserMedia = async () => {
      const ctx = window.testContext = new AudioContext()
      const out = ctx.createMediaStreamDestination(), tone = ctx.createOscillator(), gain = ctx.createGain()
      tone.frequency.value = 520
      gain.gain.value = 0.01
      tone.connect(gain).connect(out)
      tone.start()
      return out.stream
    }
  })
  await button(sender, 'Turn on microphone').click()
  await host.waitForFunction(() => {
    const el = document.querySelector('audio')
    if (!el || el.paused || !el.srcObject || el.currentTime < 0.2) return false
    const track = el.srcObject.getAudioTracks()[0]
    if (!track || track.muted) return false
    window.voiceTrack = track
    return true
  }, undefined, { timeout: 30000 })
  const voiceStillLive = () => host.evaluate(() => {
    const el = document.querySelector('audio')
    if (el?.srcObject?.getAudioTracks()[0] !== window.voiceTrack || voiceTrack.readyState !== 'live' || el.paused || voiceTrack.muted) throw Error('voice track lost')
  })

  await openChat(sender)
  await openChat(host)
  await sendChat('before change')
  console.log('PASS synthetic voice and chat connected')

  // Guests must never see Hold to Stop or trigger stop-movie server-side.
  assert.equal(await mobile.getByTestId('hold-stop-btn').count(), 0)
  const guestStopStatus = await mobile.evaluate(async () =>
    (await fetch('/api/admin', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'stop-movie', id: 'forged' }) })).status
  )
  assert.equal(guestStopStatus, 403, `expected 403 for guest stop-movie, got ${guestStopStatus}`)

  // Short click shows hint and does not stop; lock disables hold; Cancel Change keeps playback intact.
  await stop.click()
  await hint.waitFor()
  await lock.click()
  assert.equal(await stop.isDisabled(), true)
  const before = await host.evaluate(() => {
    const v = document.querySelector('video')
    return [v.currentSrc, v.currentTime]
  })
  await select('Change Movie', '')
  await unlock.waitFor()
  assert.deepEqual(await host.evaluate(() => {
    const v = document.querySelector('video')
    return [v.currentSrc, v.currentTime]
  }), before)
  console.log('PASS short-click hint, guest 403, manual lock, and native Change cancel')

  // Error state preserves voice/chat, supports manual lock/unlock, early holds & keyboard cancel.
  await unlock.click()
  await select('Change Movie', 'test1.mkv')
  await all(p => p.locator('.movie-problem').waitFor())
  await voiceStillLive()
  await sendChat('during error')
  await lock.waitFor()
  await lock.click()
  assert.equal(await stop.isDisabled(), true)
  await select('Choose Another Movie', '')
  assert.equal(await stop.isDisabled(), true)
  await unlock.click()
  await stop.focus()
  await host.keyboard.down('Enter')
  await wait(900)
  assert.equal(await stop.getAttribute('data-holding'), 'true')
  await host.keyboard.up('Enter')
  await hint.waitFor()
  await holdToStop(host, 1000)
  await host.locator('.movie-problem').waitFor()
  await holdToStop(host, 2900)
  await host.locator('.movie-problem').waitFor()
  console.log('PASS picker cancellation, manual lock, keyboard early release, 1s & 2.9s hold cancels')

  // Switch to valid movie, verify fullscreen auto-hide, double-tap seek, and continuous 3s hold.
  await select('Choose Another Movie', 'movie.mp4')
  await all(p => p.waitForFunction(() => document.querySelector('video')?.readyState >= 2 && !document.querySelector('.movie-problem')))
  await lock.waitFor()
  await voiceStillLive()
  assert(await host.getByText('before change', { exact: true }).isVisible())
  await button(host, 'Close chat').click()
  await button(host, 'Room fullscreen').click()
  await host.waitForFunction(() => document.documentElement.classList.contains('native-fullscreen'))
  const screen = host.locator('.movie-surface')
  await screen.dblclick({ position: { x: (await screen.boundingBox()).width * 0.75, y: 60 }, delay: 35 })
  await all(p => p.waitForFunction(() => Math.abs(document.querySelector('video').currentTime - 5) < 0.25))
  await button(host, 'Play').click()
  await host.mouse.move(180, 150)
  await host.waitForFunction(() => getComputedStyle(document.querySelector('.movie-controls')).opacity === '0')
  await host.mouse.move(201, 150)
  await button(host, 'Pause').click()
  await holdToStop(host, 3250)
  await waiting()
  await voiceStillLive()
  console.log('PASS fullscreen, auto-hide, double-tap seek, continuous 3s Hold to Stop, voice continuity')

  await host.keyboard.press('Escape')
  await host.waitForFunction(() => !document.documentElement.classList.contains('native-fullscreen'))
  await openChat(host)
  await sendChat('after stop')
  await select('Open Movie', 'test1.mkv')
  await host.locator('.movie-problem').waitFor()
  await holdToStop(host, 3250)
  await waiting()
  await voiceStillLive()
  console.log('PASS chat across change and stop, Hold to Stop from error state')
}
