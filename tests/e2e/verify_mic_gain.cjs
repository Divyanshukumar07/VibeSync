// E2E verification for FR-090: Independent Local Microphone Transmit Gain Control.
// Uses Chromium fake media streams + WebRTC remote RMS measurement (NOT a physical mic test).
const assert = require('node:assert/strict')
const os = require('node:os')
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
const settingsTrigger = page => page.getByRole('button', { name: /^Settings(?:,|$)/ })
const settingsPanel = page => page.getByRole('region', { name: 'Room settings' })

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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class CUMicGain{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    if(![CUMicGain]::C($w.Current.NativeWindowHandle,$env:F)){throw "Native picker controls unavailable"}
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true, timeout: 60000 })
}

async function setRange(locator, value) {
  await locator.evaluate((el, v) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(v))
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }, value)
}

async function openSettings(page) {
  const panel = settingsPanel(page)
  if (await panel.isVisible().catch(() => false)) return panel
  await settingsTrigger(page).click()
  await panel.waitFor({ timeout: 5000 })
  return panel
}

async function closeSettings(page) {
  const closeBtn = page.getByRole('button', { name: 'Close settings' })
  if (await closeBtn.isVisible().catch(() => false)) await closeBtn.click()
}

// Install Web Audio & RTCPeerConnection telemetry on the sender page before room actions.
async function installMicTelemetry(page) {
  await page.addInitScript(() => {
    const tel = {
      gainNodes: [],
      destTracks: [],
      contexts: [],
      closedContexts: 0,
      senderTrackIds: [],
      getUserMediaCalls: [],
      replaceTrackCalls: 0,
      oscillatorInjected: false,
      activeOsc: null,
    }
    window.__micTel = tel

    // Wrap AudioContext to track transmit GainNode + MediaStreamDestination lifecycle.
    const OrigAC = window.AudioContext
    class TrackedAudioContext extends OrigAC {
      constructor(...args) {
        super(...args)
        const entry = { ctx: this, closed: false, hasDest: false, gains: [] }
        tel.contexts.push(entry)
        const origClose = this.close.bind(this)
        this.close = (...cArgs) => {
          if (!entry.closed) { entry.closed = true; tel.closedContexts++ }
          return origClose(...cArgs)
        }
        const origCreateGain = this.createGain.bind(this)
        this.createGain = (...gArgs) => {
          const g = origCreateGain(...gArgs)
          entry.gains.push(g)
          tel.gainNodes.push({ ctx: this, node: g, connectedToDest: false })
          const origConnect = g.connect.bind(g)
          g.connect = (dest, ...rest) => {
            if (dest && dest.stream && typeof MediaStreamAudioDestinationNode !== 'undefined' && dest instanceof MediaStreamAudioDestinationNode) {
              entry.hasDest = true
              const rec = tel.gainNodes.find(r => r.node === g)
              if (rec) rec.connectedToDest = true
            }
            return origConnect(dest, ...rest)
          }
          return g
        }
        const origCreateDest = this.createMediaStreamDestination.bind(this)
        this.createMediaStreamDestination = (...dArgs) => {
          const d = origCreateDest(...dArgs)
          entry.hasDest = true
          const t = d.stream.getAudioTracks()[0]
          if (t) tel.destTracks.push(t.id)
          return d
        }
      }
    }
    window.AudioContext = TrackedAudioContext

    // Track RTCPeerConnection audio sender tracks and replaceTrack calls.
    const OrigPC = window.RTCPeerConnection
    class TrackedPC extends OrigPC {
      constructor(...args) {
        super(...args)
        const origAddTrack = this.addTrack.bind(this)
        this.addTrack = (track, ...rest) => {
          if (track?.kind === 'audio') tel.senderTrackIds.push(track.id)
          const sender = origAddTrack(track, ...rest)
          if (sender && typeof sender.replaceTrack === 'function') {
            const origReplace = sender.replaceTrack.bind(sender)
            sender.replaceTrack = (...rArgs) => {
              tel.replaceTrackCalls++
              return origReplace(...rArgs)
            }
          }
          return sender
        }
      }
    }
    window.RTCPeerConnection = TrackedPC

    // Inject a steady 440 Hz sine wave (amplitude 0.35) so remote RMS scales linearly with gain (even at 200% = 0.70 without clipping!).
    if (navigator.mediaDevices?.getUserMedia) {
      const origGUM = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices)
      navigator.mediaDevices.getUserMedia = async constraints => {
        tel.getUserMediaCalls.push(constraints)
        if (constraints?.audio && !constraints?.video) {
          const toneCtx = new OrigAC()
          if (toneCtx.state === 'suspended') await toneCtx.resume().catch(() => {})
          const osc = toneCtx.createOscillator()
          const toneGain = toneCtx.createGain()
          const dest = toneCtx.createMediaStreamDestination()
          osc.type = 'sine'
          osc.frequency.value = 440
          toneGain.gain.value = 0.35
          osc.connect(toneGain).connect(dest)
          osc.start()
          tel.oscillatorInjected = true
          tel.activeOsc = toneCtx
          const t = dest.stream.getAudioTracks()[0]
          const origStop = t.stop.bind(t)
          t.stop = () => {
            try { osc.stop() } catch {}
            void toneCtx.close().catch(() => {})
            return origStop()
          }
          return dest.stream
        }
        return origGUM(constraints)
      }
    }
  })
}

async function measureRemoteRms(page, durationMs = 280) {
  return page.evaluate(async ms => {
    const audio = document.querySelector('audio')
    const stream = audio?.srcObject
    if (!stream) return { rms: -1, hasStream: false, trackState: 'none' }
    const track = stream.getAudioTracks()[0]
    const ctx = new AudioContext()
    if (ctx.state === 'suspended') await ctx.resume().catch(() => {})
    const source = ctx.createMediaStreamSource(stream)
    const analyser = ctx.createAnalyser()
    analyser.fftSize = 2048
    source.connect(analyser)
    const buf = new Float32Array(analyser.fftSize)
    const end = performance.now() + ms
    let totalSq = 0
    let count = 0
    while (performance.now() < end) {
      analyser.getFloatTimeDomainData(buf)
      for (let i = 0; i < buf.length; i++) { totalSq += buf[i] * buf[i]; count++ }
      await new Promise(r => setTimeout(r, 35))
    }
    source.disconnect()
    analyser.disconnect()
    await ctx.close().catch(() => {})
    return { rms: count ? Math.sqrt(totalSq / count) : 0, hasStream: true, trackState: track?.readyState || 'none' }
  }, durationMs)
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
    await installMicTelemetry(host)

    // Stub two distinct audioinput devices on host to verify live device switching.
    await host.addInitScript(() => {
      if (!navigator.mediaDevices) return
      const origEnum = navigator.mediaDevices.enumerateDevices?.bind(navigator.mediaDevices)
      navigator.mediaDevices.enumerateDevices = async () => {
        const list = origEnum ? await origEnum() : []
        const nonAudioIn = list.filter(d => d.kind !== 'audioinput')
        return [
          ...nonAudioIn,
          { deviceId: 'mic-a', groupId: 'g1', kind: 'audioinput', label: 'Fake Mic A', toJSON() { return this } },
          { deviceId: 'mic-b', groupId: 'g2', kind: 'audioinput', label: 'Fake Mic B', toJSON() { return this } },
        ]
      }
    })

    await host.goto(baseUrl)
    await host.getByPlaceholder('Enter your name').fill('GainHost')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const hPanel = await openSettings(host)
    const lanLink = await hPanel.getByLabel('Guest link').inputValue()

    await guest.goto(`${baseUrl}/#join=${code}`)
    await guest.getByPlaceholder('Enter your name').fill('GainGuest')
    await btn(guest, 'Join room').click()
    await guest.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
    const gPanel = await openSettings(guest)

    // 1. Default gain is 100% (unity), Reset hidden, mic OFF on join.
    const hSlider = hPanel.getByTestId('mic-gain-slider')
    const hOutput = hPanel.getByTestId('mic-gain-value')
    assert.equal(await hSlider.inputValue(), '100')
    assert.equal((await hOutput.innerText()).trim(), '100%')
    assert.equal(await hPanel.getByRole('button', { name: 'Reset microphone transmit gain to 100%' }).count(), 0)
    assert.equal(await host.locator('.voice-active').count(), 0)
    pass('FR-090 default transmit gain is 100% (unity) with Reset hidden and mic OFF')

    // Turn on host mic -> guest connects over real WebRTC.
    await hPanel.getByRole('button', { name: 'Turn on mic' }).click()
    await gPanel.getByText('connected').waitFor({ timeout: 8000 })
    await wait(250)

    const initialSenderInfo = await host.evaluate(() => {
      const txNodes = window.__micTel.gainNodes.filter(r => r.connectedToDest)
      return {
        txCount: txNodes.length,
        txGain: txNodes.at(-1)?.node.gain.value,
        senderTrackId: window.__micTel.senderTrackIds.at(-1),
        destTrackId: window.__micTel.destTracks.at(-1),
      }
    })
    assert.equal(initialSenderInfo.txCount, 1, 'expected 1 transmit GainNode connected to MediaStreamDestination')
    assert.ok(Math.abs(initialSenderInfo.txGain - 1) < 0.01, `expected unity gain 1.0, got ${initialSenderInfo.txGain}`)
    assert.equal(initialSenderInfo.senderTrackId, initialSenderInfo.destTrackId, 'WebRTC sender must send processed gain track')

    // Measure baseline RMS at 100% (also verify two-participant isolation & guest default).
    const gSlider = gPanel.getByTestId('mic-gain-slider')
    assert.equal(await gSlider.inputValue(), '100')
    const rms100 = await measureRemoteRms(guest)
    assert.ok(rms100.rms > 0.08, `expected audible sine RMS at 100%, got ${JSON.stringify(rms100)}`)

    // 2. Minimum (0% via keyboard Home), Intermediate (50%, 105% via ArrowRight), Maximum (200% via keyboard End), and Reset!
    await hSlider.focus()
    await host.keyboard.press('Home')
    assert.equal(await hSlider.inputValue(), '0')
    assert.equal((await hOutput.innerText()).trim(), '0%')
    await wait(200)
    const rms0 = await measureRemoteRms(guest)
    assert.ok(rms0.rms < 0.01, `expected near-silence at 0% transmit gain, got ${JSON.stringify(rms0)}`)

    await host.keyboard.press('ArrowRight')
    assert.equal(await hSlider.inputValue(), '5')
    await setRange(hSlider, 50)
    assert.equal((await hOutput.innerText()).trim(), '50%')
    await wait(200)
    const rms50 = await measureRemoteRms(guest)
    assert.ok(rms50.rms > 0.02 && rms50.rms < rms100.rms * 0.72, `expected ~0.5x RMS at 50% (rms100=${rms100.rms.toFixed(4)}, rms50=${rms50.rms.toFixed(4)})`)

    await hSlider.focus()
    await host.keyboard.press('End')
    assert.equal(await hSlider.inputValue(), '200')
    assert.equal((await hOutput.innerText()).trim(), '200%')
    await wait(200)
    const rms200 = await measureRemoteRms(guest)
    assert.ok(rms200.rms > rms100.rms * 1.4, `expected boosted RMS at 200% (rms100=${rms100.rms.toFixed(4)}, rms200=${rms200.rms.toFixed(4)})`)

    // Verify zero renegotiation / same WebRTC track ID throughout live gain adjustments, and guest slider unchanged!
    const afterLiveInfo = await host.evaluate(() => ({
      senderTrackCount: window.__micTel.senderTrackIds.length,
      senderTrackId: window.__micTel.senderTrackIds.at(-1),
      replaceTrackCalls: window.__micTel.replaceTrackCalls,
    }))
    assert.equal(afterLiveInfo.senderTrackId, initialSenderInfo.senderTrackId, 'live gain must not replace sender track')
    assert.equal(afterLiveInfo.replaceTrackCalls, 0)
    assert.equal(await gSlider.inputValue(), '100', 'host transmit gain must not alter guest transmit gain')

    // Reset button returns to 100% and hides itself.
    await hPanel.getByRole('button', { name: 'Reset microphone transmit gain to 100%' }).click()
    assert.equal(await hSlider.inputValue(), '100')
    assert.equal(await hPanel.getByRole('button', { name: 'Reset microphone transmit gain to 100%' }).count(), 0)
    pass(`FR-090 real WebRTC RMS scaling verified (0%=${rms0.rms.toFixed(4)}, 50%=${rms50.rms.toFixed(4)}, 100%=${rms100.rms.toFixed(4)}, 200%=${rms200.rms.toFixed(4)}), keyboard Home/ArrowRight/End/Reset, zero track renegotiation`)

    // 3. Mute independence + Deafen independence + Incoming remote volume isolation + Notification volume isolation.
    const gVolSlider = gPanel.getByRole('slider', { name: /Voice volume for GainHost/ })
    await setRange(gVolSlider, 45)
    await guest.waitForFunction(() => Math.abs((document.querySelector('audio')?.volume ?? -1) - 0.45) < 0.02, null, { timeout: 3000 })

    // Adjust notification chime volume on host to 35% first.
    await closeSettings(host)
    await host.getByRole('button', { name: /^Notifications/ }).click()
    const notifSlider = host.getByTestId('notification-volume')
    await notifSlider.waitFor({ timeout: 3000 })
    await setRange(notifSlider, 35)
    assert.equal(await notifSlider.inputValue(), '35')
    await host.getByRole('button', { name: 'Close notifications' }).click()
    await openSettings(host)

    // Set mic gain to 150%, mute mic -> stays 150% (muted), silence transmitted; adjust to 75% while muted -> stays muted!
    await setRange(hSlider, 150)
    await hPanel.getByRole('button', { name: 'Mute mic' }).click()
    assert.equal((await hOutput.innerText()).trim(), '150% (muted)')
    await wait(150)
    const rmsMuted = await measureRemoteRms(guest)
    assert.ok(rmsMuted.rms < 0.01, `expected muted remote RMS ~0, got ${JSON.stringify(rmsMuted)}`)
    await setRange(hSlider, 75)
    assert.equal((await hOutput.innerText()).trim(), '75% (muted)')
    assert.equal(await hPanel.getByRole('button', { name: 'Unmute mic' }).isVisible(), true, 'changing gain must never unmute mic')
    await hPanel.getByRole('button', { name: 'Unmute mic' }).click()
    assert.equal((await hOutput.innerText()).trim(), '75%')
    await wait(200)
    const rmsAfterUnmute = await measureRemoteRms(guest)
    assert.ok(rmsAfterUnmute.rms > 0.04, `expected audio restored after unmute at 75%, got ${JSON.stringify(rmsAfterUnmute)}`)

    // Deafen host -> outgoing mic stays active at 75% and guest still hears host.
    await hPanel.getByRole('button', { name: 'Deafened', exact: true }).click()
    assert.equal((await hOutput.innerText()).trim(), '75%')
    assert.equal(await hPanel.getByRole('button', { name: 'Mute mic' }).isVisible(), true)
    const rmsWhileDeafened = await measureRemoteRms(guest)
    assert.ok(rmsWhileDeafened.rms > 0.04, `deafen must not silence outgoing mic, got ${JSON.stringify(rmsWhileDeafened)}`)
    await hPanel.getByRole('button', { name: 'Hear everyone', exact: true }).click()

    // Confirm guest incoming volume slider & host notification chime volume stayed isolated.
    assert.equal(await gVolSlider.inputValue(), '45')
    await closeSettings(host)
    await host.getByRole('button', { name: /^Notifications/ }).click()
    assert.equal(await host.getByTestId('notification-volume').inputValue(), '35')
    await host.getByRole('button', { name: 'Close notifications' }).click()
    await openSettings(host)
    pass('FR-090 independent of mic mute, deafen, guest remote volume (45%), and notification chime volume (35%)')

    // 4. Device switching hot-swaps source node without changing sender track ID or losing 150% gain.
    await setRange(hSlider, 150)
    const beforeSwitch = await host.evaluate(() => ({
      destTracks: window.__micTel.destTracks.length,
      senderTrackId: window.__micTel.senderTrackIds.at(-1),
      replaceTrackCalls: window.__micTel.replaceTrackCalls,
      gumCalls: window.__micTel.getUserMediaCalls.length,
    }))
    const micSelect = hPanel.getByLabel('Microphone input')
    await micSelect.selectOption('mic-b')
    await host.waitForFunction(prev => window.__micTel.getUserMediaCalls.length > prev, beforeSwitch.gumCalls, { timeout: 5000 })
    await wait(250)
    const afterSwitch = await host.evaluate(() => ({
      destTracks: window.__micTel.destTracks.length,
      senderTrackId: window.__micTel.senderTrackIds.at(-1),
      replaceTrackCalls: window.__micTel.replaceTrackCalls,
      txGain: window.__micTel.gainNodes.filter(r => r.connectedToDest).at(-1)?.node.gain.value,
      lastDevice: window.__micTel.getUserMediaCalls.at(-1)?.audio?.deviceId?.exact,
    }))
    assert.equal(afterSwitch.lastDevice, 'mic-b')
    assert.equal(afterSwitch.destTracks, beforeSwitch.destTracks, 'device switch must reuse existing MediaStreamDestination')
    assert.equal(afterSwitch.senderTrackId, beforeSwitch.senderTrackId, 'device switch must keep same WebRTC sender track')
    assert.equal(afterSwitch.replaceTrackCalls, 0)
    assert.ok(Math.abs(afterSwitch.txGain - 1.5) < 0.02, `expected 1.5 gain preserved after switch, got ${afterSwitch.txGain}`)
    assert.equal(await gPanel.getByText('connected').isVisible(), true)
    pass('FR-090 device switch (mic-b) hot-swapped source with zero renegotiation and preserved 150% gain')

    // 5. Track lifecycle (off -> on) closes old AudioContext and initializes new pipeline at saved 150%; reload persists in sessionStorage!
    await hPanel.getByRole('button', { name: 'Turn off mic' }).click()
    await wait(200)
    const afterOff = await host.evaluate(() => ({
      txContexts: window.__micTel.contexts.filter(c => c.hasDest).length,
      txClosed: window.__micTel.contexts.filter(c => c.hasDest && c.closed).length,
    }))
    assert.equal(afterOff.txClosed, afterOff.txContexts, 'turning mic off must close transmit AudioContext')
    assert.equal(await hSlider.inputValue(), '150', 'turning mic off must preserve saved gain')

    await hPanel.getByRole('button', { name: 'Turn on mic' }).click()
    await gPanel.getByText('connected').waitFor({ timeout: 8000 })
    const afterReOn = await host.evaluate(() => window.__micTel.gainNodes.filter(r => r.connectedToDest).at(-1)?.node.gain.value)
    assert.ok(Math.abs(afterReOn - 1.5) < 0.02, `expected reopened mic pipeline at 1.5, got ${afterReOn}`)

    // Reload host -> mic stays OFF (AC-050), saved gain 150% restored from sessionStorage!
    await host.reload()
    await host.getByTestId('room-code').waitFor({ timeout: 5000 })
    const hPanelReloaded = await openSettings(host)
    assert.equal(await host.locator('.voice-active').count(), 0, 'reload must never auto-start mic')
    assert.equal(await hPanelReloaded.getByTestId('mic-gain-slider').inputValue(), '150')
    assert.equal((await hPanelReloaded.getByTestId('mic-gain-value').innerText()).trim(), '150%')
    pass('FR-090 mic off closes AudioContext, reopen starts at 150%, reload persists 150% with mic OFF')

    // 6. Plain HTTP LAN guest hides transmit gain slider and keeps honest HTTPS notice.
    // Pick a real non-loopback IPv4 address so Chromium treats it as plain HTTP (isSecureContext === false),
    // even on hosts where Guest link defaults to the configured Secure HTTPS origin.
    const lanIp = Object.values(os.networkInterfaces()).flat().find(a => a && a.family === 'IPv4' && !a.internal)?.address
    if (!lanIp) {
      assert.fail('No non-loopback IPv4 interface available for plain HTTP LAN check')
    }
    const plainHttpUrl = `http://${lanIp}:${port}/#join=${code}`
    const lCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } })
    const lanPage = await lCtx.newPage()
    await lanPage.goto(plainHttpUrl)
    await lanPage.getByPlaceholder('Enter your name').fill('LanGainGuest')
    await btn(lanPage, 'Join room').click()
    await lanPage.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
    const lPanel = await openSettings(lanPage)
    await lPanel.getByText(/Microphone capture requires .*HTTPS.* on LAN browsers/i).waitFor({ timeout: 5000 })
    assert.equal(await lPanel.getByTestId('mic-gain-slider').count(), 0)
    await lCtx.close()
    pass(`FR-090 plain HTTP LAN guest (${lanIp}) hides mic-gain slider and preserves honest HTTPS notice`)

    // 7. Mobile 360x740 Settings layout check with Reset button visible (150%) -> zero horizontal overflow!
    const mCtx = await browser.newContext({ viewport: { width: 360, height: 740 }, hasTouch: true, isMobile: true, permissions: ['microphone'] })
    const mPage = await mCtx.newPage()
    await mPage.goto(`${baseUrl}/#join=${code}`)
    await mPage.getByPlaceholder('Enter your name').fill('MobGain')
    await btn(mPage, 'Join room').click()
    await mPage.locator('.room-status-pill').filter({ hasText: /^\d+ watching$/ }).waitFor({ timeout: 5000 })
    const mPanel = await openSettings(mPage)
    await setRange(mPanel.getByTestId('mic-gain-slider'), 165)
    assert.equal(await mPanel.getByRole('button', { name: 'Reset microphone transmit gain to 100%' }).isVisible(), true)
    const overflow = await mPanel.evaluate(el => el.scrollWidth > el.clientWidth + 1)
    assert.equal(overflow, false, 'mobile 360x740 Settings panel must not overflow horizontally')
    await mCtx.close()
    pass('FR-090 mobile 360x740 Settings layout has zero horizontal overflow with Reset visible')

    await hCtx.close()
    await gCtx.close()
    serverProc.kill()

    // 8. Desktop host movie volume isolation check using VibeSync-test.exe + movie.mp4.
    const moviePath = path.join(root, '.tools', 'movie.mp4')
    const desktopProc = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19248'])
    procs.push(desktopProc)
    let dBrowser
    for (let i = 0; i < 80; i++) {
      try { dBrowser = await chromium.connectOverCDP('http://127.0.0.1:19248'); break } catch { await wait(250) }
    }
    assert(dBrowser, 'WebView2 desktop host did not expose CDP')
    browsers.push(dBrowser)
    const dHost = dBrowser.contexts()[0].pages()[0] || await dBrowser.contexts()[0].waitForEvent('page')
    await dHost.getByPlaceholder('Enter your name').waitFor({ timeout: 10000 })
    await dHost.getByPlaceholder('Enter your name').fill('DeskGainHost')
    await btn(dHost, 'Create room').click()
    await dHost.getByTestId('room-code').waitFor({ timeout: 5000 })
    await dHost.getByRole('button', { name: 'Open Movie' }).click()
    selectFile(desktopProc.pid, moviePath)
    await dHost.locator('video').waitFor({ timeout: 10000 })
    await dHost.waitForFunction(() => (document.querySelector('video')?.duration ?? 0) > 0, null, { timeout: 10000 })
    await dHost.evaluate(() => { const v = document.querySelector('video'); if (v) v.volume = 0.35 })
    const dPanel = await openSettings(dHost)
    const dSlider = dPanel.getByTestId('mic-gain-slider')
    await dSlider.waitFor({ timeout: 5000 })
    await setRange(dSlider, 0)
    await setRange(dSlider, 185)
    await setRange(dSlider, 100)
    const movieVol = await dHost.evaluate(() => document.querySelector('video')?.volume)
    assert.ok(Math.abs(movieVol - 0.35) < 0.01, `movie volume changed after mic gain edits: ${movieVol}`)
    await dPanel.getByRole('button', { name: 'End room' }).click()
    await btn(dHost, 'End room for all').click().catch(() => {})
    pass('FR-090 desktop host movie volume (0.35) unaffected by mic transmit gain changes')

    console.log(`\nMIC_GAIN_FR090_ALL_PASS (${passed}/8)`)
  } finally {
    for (const b of browsers) { try { await b.close() } catch {} }
    for (const p of procs) { try { if (p.exitCode === null) p.kill() } catch {} }
  }
}

main().catch(err => {
  console.error(err)
  process.exitCode = 1
})
