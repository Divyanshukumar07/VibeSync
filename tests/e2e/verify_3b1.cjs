const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')
const { spawn } = require('node:child_process')

const pwPath = 'C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package'
const { chromium } = require(pwPath)
const root = path.resolve(__dirname, '..', '..')
const shotDir = path.join(root, 'tests', 'reports', 'shots', 'verify-3b1')
fs.mkdirSync(shotDir, { recursive: true })

const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()
const settingsTrigger = page => page.getByRole('button', { name: /^Settings(?:,|$)/ })
const settingsPanel = page => page.getByRole('region', { name: 'Room settings' })

const results = []
async function runCase(name, fn) {
  try {
    const detail = await fn()
    results.push({ name, status: 'PASS', detail: detail || '' })
    console.log(`PASS | ${name}${detail ? ' | ' + detail : ''}`)
  } catch (err) {
    results.push({ name, status: 'FAIL', detail: err?.message?.split('\n').slice(0, 3).join(' // ') || String(err) })
    console.log(`FAIL | ${name} | ${err?.message?.split('\n').slice(0, 3).join(' // ') || err}`)
  }
}

async function main() {
  const procs = []
  const browsers = []
  try {
    const serverProc = spawn(path.join(root, 'bin/vibesync-server.exe'), ['-web', path.join(root, 'frontend/dist'), '-port', '8795'])
    procs.push(serverProc)
    for (let i = 0; i < 40; i++) {
      try { if ((await fetch('http://localhost:8795/api/health')).ok) break } catch { await wait(200) }
    }

    const browser = await chromium.launch({
      headless: true,
      args: [
        '--use-fake-device-for-media-stream',
        '--use-fake-ui-for-media-stream',
        '--autoplay-policy=no-user-gesture-required',
      ],
    })
    browsers.push(browser)

    const hCtx = await browser.newContext({ viewport: { width: 1280, height: 800 }, permissions: ['microphone'] })
    const gCtx = await browser.newContext({ viewport: { width: 1280, height: 800 }, permissions: ['microphone'] })
    const host = await hCtx.newPage()
    const guest = await gCtx.newPage()

    await host.goto('http://localhost:8795')
    await host.getByPlaceholder('Enter your name').fill('VoiceHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    await settingsTrigger(host).click()
    const lanLink = await settingsPanel(host).getByLabel('Guest link').inputValue()

    await guest.goto(`http://localhost:8795/#join=${code}`)
    await guest.getByPlaceholder('Enter your name').fill('VoiceGuest')
    await btn(guest, 'Join room').click()
    await guest.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
    await settingsTrigger(guest).click()

    await runCase('Mic defaults OFF on join; listen-only guest receives real WebRTC audio (fake stream)', async () => {
      assert.equal(await host.locator('.voice-active').count(), 0, 'host mic auto-started')
      assert.equal(await guest.locator('.voice-active').count(), 0, 'guest mic auto-started')
      await settingsPanel(host).getByRole('button', { name: 'Turn on mic' }).click()
      // Guest mic stays OFF, yet Guest MUST connect and receive Host's live WebRTC audio track!
      await settingsPanel(guest).getByText('connected').waitFor({ timeout: 8000 })
      const trackInfo = await guest.evaluate(() => {
        const audio = document.querySelector('audio')
        const tracks = audio?.srcObject?.getAudioTracks?.() || []
        return { count: tracks.length, state: tracks[0]?.readyState, kind: tracks[0]?.kind, volume: audio?.volume, muted: audio?.muted }
      })
      assert.equal(trackInfo.count, 1, `expected 1 remote audio track, got ${JSON.stringify(trackInfo)}`)
      assert.equal(trackInfo.state, 'live')
      assert.equal(trackInfo.kind, 'audio')
      await host.screenshot({ path: path.join(shotDir, '3b1_voice_settings.png') })
      return `remoteTrack=${trackInfo.kind}/${trackInfo.state}, vol=${trackInfo.volume}`
    })

    await runCase('Personal volume (40%), Deafen/Undeafen restore, Selective listening & individual mute', async () => {
      const volSlider = settingsPanel(guest).getByRole('slider', { name: /Voice volume for VoiceHost/ })
      await volSlider.evaluate(el => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '40')
        el.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await guest.waitForFunction(() => Math.abs((document.querySelector('audio')?.volume ?? -1) - 0.4) < 0.02, null, { timeout: 3000 })

      // Deafen via dock button -> silenced without altering saved 40%
      await guest.getByRole('button', { name: 'Deafen', exact: true }).click()
      await guest.waitForFunction(() => document.querySelector('audio')?.muted === true, null, { timeout: 3000 })
      assert.equal(await volSlider.inputValue(), '40')

      // Undeafen -> restores 40% (NOT 100%!)
      await guest.getByRole('button', { name: 'Undeafen' }).click()
      await guest.waitForFunction(() => {
        const a = document.querySelector('audio')
        return a && !a.muted && Math.abs(a.volume - 0.4) < 0.02
      }, null, { timeout: 3000 })

      // Selective listening: not selected -> muted; selected -> 40%; individual mute still overrides!
      await settingsPanel(guest).getByRole('button', { name: 'Choose who' }).click()
      await guest.waitForFunction(() => document.querySelector('audio')?.muted === true, null, { timeout: 3000 })
      await settingsPanel(guest).getByRole('checkbox', { name: /Hear VoiceHost/ }).click()
      await guest.waitForFunction(() => {
        const a = document.querySelector('audio')
        return a && !a.muted && Math.abs(a.volume - 0.4) < 0.02
      }, null, { timeout: 3000 })
      await settingsPanel(guest).getByRole('button', { name: /^Mute VoiceHost/ }).click()
      await guest.waitForFunction(() => document.querySelector('audio')?.muted === true, null, { timeout: 3000 })
      await settingsPanel(guest).getByRole('button', { name: /^Unmute VoiceHost/ }).click()
      await guest.waitForFunction(() => {
        const a = document.querySelector('audio')
        return a && !a.muted && Math.abs(a.volume - 0.4) < 0.02
      }, null, { timeout: 3000 })
      await settingsPanel(guest).getByRole('button', { name: 'Hear everyone' }).click()
      return '40% -> Deafen(muted) -> Undeafen(40%) -> Selective -> IndMute -> Restore(40%)'
    })

    await runCase('Host revocation stops guest outgoing mic and tears down host receive track', async () => {
      await settingsPanel(guest).getByRole('button', { name: 'Turn on mic' }).click()
      await settingsPanel(host).getByText('connected').waitFor({ timeout: 8000 })
      // Revoke guest Mic send
      await settingsPanel(host).getByRole('combobox', { name: /Mic send for VoiceGuest/ }).selectOption('deny')
      await settingsPanel(guest).getByText('Microphone disabled by the host.').waitFor({ timeout: 5000 })
      assert.equal(await settingsPanel(guest).getByRole('button', { name: 'Turn on mic' }).isDisabled(), true)
      await guest.waitForFunction(() => !document.querySelector('.dock-icon.voice-active'), null, { timeout: 5000 })
      await settingsPanel(host).getByText('mic off').waitFor({ timeout: 5000 })
      // Restrict guest Mic receive -> guest audio element detached
      await settingsPanel(host).getByRole('combobox', { name: /Mic receive for VoiceGuest/ }).selectOption('restrict')
      await settingsPanel(guest).getByText('Voice receiving is restricted by the host.').waitFor({ timeout: 5000 })
      await guest.waitForFunction(() => document.querySelectorAll('audio').length === 0, null, { timeout: 5000 })
      return 'outgoing mic stopped + remote audio detached on host revocation'
    })

    await runCase('LAN HTTP browser guest shows honest HTTPS mic notice while keeping listening controls', async () => {
      const lCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
      const lanPage = await lCtx.newPage()
      await lanPage.goto(lanLink)
      await lanPage.getByPlaceholder('Enter your name').fill('LanHttpGuest')
      await btn(lanPage, 'Join room').click()
      await lanPage.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
      await settingsTrigger(lanPage).click()
      await settingsPanel(lanPage).getByText(/Microphone capture requires HTTPS on LAN browsers/).waitFor({ timeout: 5000 })
      assert.equal(await lanPage.getByRole('button', { name: 'Microphone unavailable on HTTP LAN' }).isDisabled(), true)
      assert.equal(await lanPage.getByRole('button', { name: 'Deafen', exact: true }).isEnabled(), true)
      await lCtx.close()
      return 'honest HTTP-LAN mic message; Deafen/mixer usable'
    })

    await hCtx.close()
    await gCtx.close()
    serverProc.kill()

    // Smoke-check rebuilt Windows desktop binary UI loads cleanly with voice controls
    const desktopProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19240'])
    procs.push(desktopProc)
    let dBrowser
    for (let i = 0; i < 80; i++) {
      try { dBrowser = await chromium.connectOverCDP('http://127.0.0.1:19240'); break } catch { await wait(250) }
    }
    assert(dBrowser, 'WebView2 desktop host did not expose CDP')
    browsers.push(dBrowser)
    const dHost = dBrowser.contexts()[0].pages()[0] || await dBrowser.contexts()[0].waitForEvent('page')
    await dHost.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await dHost.getByPlaceholder('Enter your name').fill('WinVoiceHost')
    await btn(dHost, 'Create room').click()
    await dHost.getByTestId('room-code').waitFor({ timeout: 5000 })
    await runCase('Rebuilt Windows desktop app renders voice dock icons & Settings voice section', async () => {
      assert(await dHost.getByRole('button', { name: 'Turn on microphone' }).isVisible())
      assert(await dHost.getByRole('button', { name: 'Deafen' }).isVisible())
      await settingsTrigger(dHost).click()
      await settingsPanel(dHost).getByRole('checkbox', { name: 'Everyone can use microphone' }).waitFor()
      await settingsPanel(dHost).getByRole('button', { name: 'Hear everyone' }).waitFor()
      await dHost.screenshot({ path: path.join(shotDir, '3b1_desktop_dock.png') })
      return 'Mic/Deafen dock + host voice settings live in VibeSync-test.exe'
    })

    console.log('\n=== SUMMARY ===')
    for (const r of results) console.log(`${r.status}: ${r.name}${r.detail ? ' — ' + r.detail : ''}`)
    if (results.some(r => r.status === 'FAIL')) process.exitCode = 1
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
  }
}

main().catch(err => { console.error(err); process.exitCode = 1 })
