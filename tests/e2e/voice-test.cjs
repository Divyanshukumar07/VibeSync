// Same-machine voice probe. Only synthetic inputs, no raw frames, SDP or samples logged.
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')
const { spawn } = require('node:child_process')
const fs = require('node:fs')
const path = require('node:path')
const assert = require('node:assert/strict')
const delay = ms => new Promise(resolve => setTimeout(resolve, ms))
const button = (page, name) => page.getByRole('button', { name, exact: true })
const root = path.resolve(__dirname, '..', '..')
const wav = path.join(require('node:os').tmpdir(), 'vs-tone-' + process.pid + '.wav')

function makeTone() {
  const buf = Buffer.alloc(44 + 48000 * 2)
  buf.write('RIFF'); buf.writeUInt32LE(buf.length - 8, 4); buf.write('WAVEfmt ', 8)
  buf.writeUInt32LE(16, 16); buf.writeUInt16LE(1, 20); buf.writeUInt16LE(1, 22)
  buf.writeUInt32LE(48000, 24); buf.writeUInt32LE(96000, 28)
  buf.writeUInt16LE(2, 32); buf.writeUInt16LE(16, 34)
  buf.write('data', 36); buf.writeUInt32LE(buf.length - 44, 40)
  for (let i = 0; i < 48000; i++) buf.writeInt16LE(Math.round(9000 * Math.sin(2 * Math.PI * 640 * i / 48000)), 44 + 2 * i)
  fs.writeFileSync(wav, buf, { flag: 'wx' })
}

function instrument(desktop) {
  const probe = window.probe = { pcs: [], signals: [], tracks: [] }
  const capture = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices)
  navigator.mediaDevices.getUserMedia = async options => {
    let stream
    if (desktop) {
      const ctx = probe.ctx = new AudioContext()
      const out = ctx.createMediaStreamDestination(), tone = ctx.createOscillator()
      tone.frequency.value = 930
      tone.connect(out); tone.start()
      stream = out.stream
    } else stream = await capture(options)
    probe.tracks.push(stream.getAudioTracks()[0])
    return stream
  }
  window.RTCPeerConnection = class extends RTCPeerConnection {
    constructor(config) { super(config); probe.pcs.push(this) }
  }
  window.WebSocket = class extends WebSocket {
    constructor(url) {
      super(url)
      probe.socket = this
      const queued = []
      this.addEventListener('message', e => {
        const msg = JSON.parse(e.data)
        if (msg.voice) probe.active = msg.voice.active?.length || 0
        if (msg.voiceAck) probe.ack = msg.voiceAck.accepted
        if (!msg.voiceSignal || !e.isTrusted) return
        probe.signals.push(msg.voiceSignal.kind)
        // Model a busy renderer delivering multiple frames before React commits.
        if (!probe.batch) return
        e.stopImmediatePropagation()
        queued.push(e.data)
        if (queued.length === 1) setTimeout(() => {
          for (const data of queued.splice(0)) this.dispatchEvent(new MessageEvent('message', { data }))
        }, 120)
      })
    }
  }
  const play = HTMLMediaElement.prototype.play
  HTMLMediaElement.prototype.play = function () {
    if (this.tagName === 'AUDIO' && probe.block) return Promise.reject(new DOMException('Blocked', 'NotAllowedError'))
    return play.call(this)
  }
}

async function read(page) {
  return page.evaluate(async () => {
    const track = t => t && [t.readyState, t.enabled, t.muted]
    const pcs = []
    for (const pc of probe.pcs.filter(pc => pc.connectionState !== 'closed')) {
      const info = { ice: pc.iceConnectionState, state: pc.connectionState,
        directions: pc.getTransceivers().map(t => t.currentDirection) }
      for (const s of (await pc.getStats()).values()) {
        if (s.type === 'transport') info.dtls = s.dtlsState
        if (s.type === 'outbound-rtp') info.sent = s.bytesSent
        if (s.type === 'media-source') info.source = s.totalAudioEnergy
        if (s.type === 'inbound-rtp') { info.received = s.bytesReceived; info.energy = s.totalAudioEnergy }
      }
      pcs.push(info)
    }
    const outputs = [...document.querySelectorAll('audio')].map(el => ({
      track: track(el.srcObject?.getAudioTracks()[0]), paused: el.paused,
      volume: el.volume, muted: el.muted, time: el.currentTime
    }))
    return { capture: track(probe.tracks.at(-1)), ack: probe.ack, active: probe.active, signals: probe.signals.slice(-10),
      peersCreated: probe.pcs.length, pcs, outputs, blocked: !!document.querySelector('.voice-banner') }
  })
}

async function frequency(page) {
  return page.evaluate(async () => {
    const el = document.querySelector('audio')
    const ctx = new AudioContext()
    // Read the received stream attached to the element without adding a second
    // capture pipeline that can interfere with Chrome's mute/unmute behavior.
    const source = ctx.createMediaStreamSource(el.srcObject)
    const analyser = ctx.createAnalyser()
    source.connect(analyser)
    await new Promise(r => setTimeout(r, 300))
    const bins = new Float32Array(analyser.frequencyBinCount)
    analyser.getFloatFrequencyData(bins)
    const peak = Math.max(...bins)
    const hz = bins.indexOf(peak) * ctx.sampleRate / analyser.fftSize
    source.disconnect()
    await ctx.close()
    return peak > -75 ? Math.round(hz) : 0
  })
}

async function run() {
  makeTone()
  const port = 19000 + process.pid % 1000
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', String(port)])
  let native, browser
  try {
    for (let i = 0; i < 80 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + port) } catch { await delay(250) }
    }
    assert(native, 'WebView2 startup')
    const context = native.contexts()[0]
    const host = context.pages()[0] || await context.waitForEvent('page')
    host.setDefaultTimeout(8000)
    await host.getByPlaceholder('Enter your name').waitFor()
    await host.evaluate(instrument, true)
    await host.getByPlaceholder('Enter your name').fill('App')
    await host.getByRole('switch').uncheck()
    await button(host, 'Create room').click()
    const code = await host.getByTestId('room-code').innerText()
    const url = 'http://localhost:' + new URL(host.url()).port + '/#join=' + code
    browser = await chromium.launch({ channel: 'chrome', headless: true, args: [
      '--use-fake-device-for-media-stream', '--use-file-for-fake-audio-capture=' + wav,
      '--disable-background-timer-throttling', '--disable-renderer-backgrounding'] })
    async function join(name) {
      const page = await browser.newPage({ permissions: ['microphone'] })
      page.setDefaultTimeout(8000)
      await page.addInitScript(instrument, false)
      await page.goto(url)
      await page.getByPlaceholder('Enter your name').fill(name)
      await page.locator('form button.primary').click()
      await button(page, 'Deafen').waitFor()
      return page
    }
    const sender = await join('Chrome'), listener = await join('Listener')
    await listener.evaluate(() => { probe.batch = true; probe.block = true })
    await sender.evaluate(() => { probe.batch = true })
    async function checkSound(page, expected, label) {
      try {
        await page.waitForFunction(() => {
          const el = document.querySelector('audio')
          return el && !el.paused && el.currentTime > 0.2 && !el.muted &&
            !el.srcObject?.getAudioTracks()[0]?.muted && probe.pcs.some(pc => pc.connectionState === 'connected')
        }, undefined, { timeout: 25000 })
        let hz
        for (let i = 0; i < 6; i++) {
          hz = await frequency(page)
          if (Math.abs(expected - hz) < 30) break
        }
        const state = await read(page)
        const inbound = state.pcs.find(p => p.received > 0 && p.energy > 0 && p.dtls === 'connected')
        assert(inbound && inbound.directions.includes('recvonly'))
        assert(Math.abs(expected - hz) < 30, 'wrong output frequency ' + hz)
        console.log(label, hz, 'Hz, bytes', inbound.received, 'energy', inbound.energy.toFixed(6))
      } catch (err) {
        console.log(label, JSON.stringify(await read(page)))
        if (page !== sender) console.log('sender', JSON.stringify(await read(sender)))
        console.log('signal order', await Promise.all([host, sender, listener].map(p => p.evaluate(() => probe.signals.join(' ')))))
        throw err
      }
    }
    const off = page => page.waitForFunction(() => !document.querySelector('audio'))
    const verifyMix = (volume, muted) => listener.waitForFunction(([v, m]) => {
      const el = document.querySelector('audio')
      return el?.muted === m && el.volume === v
    }, [volume, muted])
    await button(sender, 'Turn on microphone').click()
    await checkSound(host, 640, 'Chrome -> app')
    await button(listener, 'Enable Audio').waitFor()
    await button(listener, 'Settings').click()
    await listener.getByText('playback blocked', { exact: true }).waitFor()
    await listener.evaluate(() => { probe.block = false })
    await button(listener, 'Enable Audio').click()
    await checkSound(listener, 640, 'Chrome -> Chrome (batched frames + playback retry)')
    await listener.locator('.voice-peer-status').filter({ hasText: /^connected$/ }).waitFor()
    const sent = await read(sender)
    console.log('Chrome input', JSON.stringify(sent))
    assert.deepEqual(sent.capture, ['live', true, false])
    assert(sent.ack && sent.pcs.length === 2 && sent.pcs.every(p => p.sent > 0 && p.source > 0 && p.dtls === 'connected'))
    await listener.getByLabel(/^Voice volume for Chrome/).evaluate(el => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, '35')
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await verifyMix(0.35, false)
    await button(listener, 'Deafened').click()
    await verifyMix(0, true)
    await button(listener, 'Hear everyone').click()
    await verifyMix(0.35, false)
    await button(listener, 'Choose who').click()
    await verifyMix(0, true)
    await listener.getByLabel('Hear Chrome').check()
    await verifyMix(0.35, false)
    await checkSound(listener, 640, 'Selective listening restored')
    console.log('PASS 35% volume, deafen, undeafen, selective')
    await button(host, 'Settings').click()
    const receive = host.getByLabel(/^Mic receive for Listener/)
    await receive.selectOption('restrict')
    await off(listener)
    await receive.selectOption('allow')
    await checkSound(listener, 640, 'Host restored receive')
    const send = host.getByLabel(/^Mic send for Chrome/)
    await send.selectOption('deny')
    await Promise.all([off(host), off(listener), sender.waitForFunction(() => probe.tracks.at(-1).readyState === 'ended')])
    assert(await button(sender, 'Microphone disabled by host').isDisabled())
    await send.selectOption('allow')
    await button(sender, 'Turn on microphone').waitFor()
    assert.equal(await sender.evaluate(() => probe.tracks.length), 1)
    console.log('PASS send revoked, no capture on restore')
    await button(host, 'Turn on mic').click()
    await checkSound(sender, 930, 'App -> Chrome')
    await sender.evaluate(() => { probe.previous = probe.socket; probe.socket.close() })
    await sender.waitForFunction(() => probe.previous !== probe.socket && probe.socket.readyState === 1)
    await checkSound(sender, 930, 'Chrome listener reconnected')
    await button(host, 'Turn off mic').click()
    await off(sender)
    assert.equal((await read(host)).capture[0], 'ended')
    await button(sender, 'Turn on microphone').click()
    await checkSound(host, 640, 'Before sender disconnect')
    await sender.evaluate(() => { probe.previous = probe.socket; probe.socket.close() })
    await off(host)
    await sender.waitForFunction(() => probe.previous !== probe.socket && probe.socket.readyState === 1)
    await button(sender, 'Turn on microphone').waitFor()
    assert.equal((await read(sender)).capture[0], 'ended')
    assert.equal((await read(host)).active, 0)
    console.log('PASS mic off + reconnect with no automatic activation')
  } finally {
    await browser?.close()
    await native?.close()
    if (app.exitCode === null) app.kill()
    fs.unlinkSync(wav)
  }
}
run().catch(e => {
  console.error(e.message.split('Call log')[0], e.stack?.split('\n').find(line => line.includes('voice-test.cjs:')))
  process.exitCode = 1
})
