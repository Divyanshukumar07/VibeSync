// Optional continuation of mkv-test.cjs with the same authenticated host and guests.
const assert = require('node:assert/strict')
module.exports = async function ({ pages, button, wait, all, pick }) {
  const [host, mobile, sender] = pages
  pages.forEach(p => p.setDefaultTimeout(15000))
  const stop = button(host, 'Stop Movie')
  const lock = button(host, 'Lock Stop Movie')
  const unlock = button(host, 'Unlock Stop Movie')
  const hint = host.getByText('Double-tap Stop to stop the movie.', { exact: true })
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
  // The test injects a local oscillator and never accesses the real microphone.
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
  await stop.click()
  await button(host, 'Cancel').click()
  await lock.click()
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
  console.log('PASS normal confirmation cancel and native Change cancel')
  await unlock.click()
  await host.clock.install()
  await select('Change Movie', 'test1.mkv')
  await all(p => p.locator('.movie-problem').waitFor())
  await voiceStillLive()
  await sendChat('during error')
  await lock.waitFor()
  await host.clock.fastForward(260000)
  await lock.click()
  await unlock.click()
  await select('Choose Another Movie', '')
  await lock.waitFor()
  await host.clock.fastForward(41000)
  await unlock.waitFor()
  await stop.press('Enter')
  await hint.waitFor()
  await host.clock.fastForward(4100)
  await hint.waitFor({ state: 'hidden' })
  await stop.click()
  await hint.waitFor()
  await host.locator('.movie-problem').waitFor()
  console.log('PASS picker cancellation, manual toggle, automatic lock, keyboard, expiry and single-click protection')
  await select('Choose Another Movie', 'movie.mp4')
  await all(p => p.waitForFunction(() => document.querySelector('video')?.readyState >= 2 && !document.querySelector('.movie-problem')))
  await lock.waitFor()
  assert.equal(await hint.count(), 0)
  await voiceStillLive()
  assert(await host.getByText('before change', { exact: true }).isVisible())
  await button(host, 'Close chat').click()
  await button(host, 'Room fullscreen').click()
  await host.waitForFunction(() => document.documentElement.classList.contains('native-fullscreen'))
  await lock.click()
  const screen = host.locator('.movie-surface')
  await screen.dblclick({ position: { x: (await screen.boundingBox()).width * 0.75, y: 60 }, delay: 35 })
  await all(p => p.waitForFunction(() => Math.abs(document.querySelector('video').currentTime - 5) < 0.25))
  assert.equal(await hint.count(), 0)
  await button(host, 'Play').click()
  await host.mouse.move(180, 150)
  await host.waitForFunction(() => getComputedStyle(document.querySelector('.movie-controls')).opacity === '0')
  await host.mouse.move(201, 150)
  await button(host, 'Pause').click()
  await stop.click()
  await hint.waitFor()
  await stop.click()
  await waiting()
  await voiceStillLive()
  console.log('PASS fullscreen, auto-hide, locked double-tap seek, locked Stop, voice track continuity')
  await host.keyboard.press('Escape')
  await host.waitForFunction(() => !document.documentElement.classList.contains('native-fullscreen'))
  await openChat(host)
  await sendChat('after stop')
  await select('Open Movie', 'test1.mkv')
  await host.locator('.movie-problem').waitFor()
  await stop.click()
  await button(host, 'Confirm Stop').click()
  await waiting()
  await voiceStillLive()
  console.log('PASS chat across change and stop, unlocked confirmation from error state')
}
