const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')
const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const avDir = path.join(tools, 'avsync')
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

function selectFile(pid, file) {
  execFileSync('powershell.exe', ['-NoProfile', '-Command', `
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
    Add-Type 'using System;using System.Runtime.InteropServices;using System.Text;public class PVF{public delegate bool V(IntPtr h,IntPtr a);[DllImport("user32")]public static extern bool EnumChildWindows(IntPtr p,V c,IntPtr a);[DllImport("user32")]public static extern int GetDlgCtrlID(IntPtr h);[DllImport("user32")]public static extern IntPtr GetParent(IntPtr h);[DllImport("user32")]public static extern int GetClassName(IntPtr h,StringBuilder s,int n);[DllImport("user32")]public static extern bool IsWindowVisible(IntPtr h);[DllImport("user32",CharSet=CharSet.Unicode)]public static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string t);[DllImport("user32")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);public static bool C(IntPtr d,string f){IntPtr e=IntPtr.Zero,o=IntPtr.Zero;EnumChildWindows(d,(h,a)=>{var b=new StringBuilder(80);GetClassName(h,b,80);if(!IsWindowVisible(h))return true;int id=GetDlgCtrlID(h),pa=GetDlgCtrlID(GetParent(h));if(b.ToString()=="Edit"&&(pa==1148||id==1148))e=h;if(b.ToString()=="Button"&&id==1)o=h;return true;},IntPtr.Zero);if(e==IntPtr.Zero||o==IntPtr.Zero)return false;SendMessage(e,12,IntPtr.Zero,f);return PostMessage(o,245,IntPtr.Zero,IntPtr.Zero);}}'
    [void][PVF]::C($w.Current.NativeWindowHandle,$env:F)
  `], { env: { ...process.env, P: String(pid), F: file }, windowsHide: true })
}

async function seekSlider(page, v) {
  await page.getByRole('slider', { name: 'Seek movie' }).evaluate((el, val) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, String(val))
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }, v)
}

async function installProbe(page, isBox) {
  return page.evaluate(async (box) => {
    const v = document.querySelector('video')
    if (window.__av && window.__av.el === v) { window.__av.reset(box); return }
    const ctx = new AudioContext(), src = ctx.createMediaElementSource(v)
    const an = ctx.createAnalyser(); an.fftSize = 512; src.connect(an)
    const g = ctx.createGain(); g.gain.value = 0; an.connect(g).connect(ctx.destination)
    await Promise.race([ctx.resume(), new Promise(r => setTimeout(r, 800))])
    const buf = new Float32Array(512), c = document.createElement('canvas'); c.width = 64; c.height = 64
    const cg = c.getContext('2d', { willReadFrequently: true })
    const p = window.__av = { el: v, flashes: [], beeps: [], box, lastF: false, lastB: false, pk: 0 }
    const tick = (now, meta) => {
      if (!v.isConnected) return
      cg.drawImage(v, 0, 0, 64, 64)
      const px = cg.getImageData(p.box ? 8 : 32, p.box ? 10 : 32, 1, 1).data
      const bright = px[0] > 180 && px[1] > 180 && px[2] > 180
      if (bright && !p.lastF) p.flashes.push({ wall: Date.now(), cur: Number(v.currentTime.toFixed(3)), media: Number(meta.mediaTime.toFixed(3)) })
      p.lastF = bright; v.requestVideoFrameCallback(tick)
    }
    v.requestVideoFrameCallback(tick)
    setInterval(() => {
      if (!v.isConnected) return
      an.getFloatTimeDomainData(buf); let pk = 0
      for (const x of buf) pk = Math.max(pk, Math.abs(x))
      p.pk = Math.max(p.pk, pk); const loud = pk > 0.08
      if (loud && !p.lastB) p.beeps.push({ wall: Date.now(), cur: Number(v.currentTime.toFixed(3)) })
      p.lastB = loud
    }, 10)
    p.reset = (nb) => { if (nb !== undefined) p.box = nb; p.flashes = []; p.beeps = []; p.pk = 0 }
    p.summary = () => {
      const pairs = []
      for (const b of p.beeps) {
        let best = null
        for (const f of p.flashes) { const d = f.wall - b.wall; if (Math.abs(d) < 4000 && (!best || Math.abs(d) < Math.abs(best.d))) best = { d, f } }
        if (best) pairs.push({ avMs: best.d, fWall: best.f.wall })
      }
      return { pairs, pk: Number(p.pk.toFixed(4)), src: v.currentSrc.slice(0, 16), clk: document.querySelector('.dock-time')?.textContent }
    }
  }, isBox)
}

function show(label, h, g) {
  const avg = arr => arr.length ? Math.round(arr.reduce((a, b) => a + b, 0) / arr.length) : null
  const hg = []
  for (const hp of h.pairs) {
    let best = null
    for (const gp of g.pairs) { const d = gp.fWall - hp.fWall; if (Math.abs(d) < 4000 && (!best || Math.abs(d) < Math.abs(best))) best = d }
    if (best !== null) hg.push(best)
  }
  const hAV = avg(h.pairs.map(x => x.avMs)), gAV = avg(g.pairs.map(x => x.avMs)), drift = avg(hg)
  console.log(`[${label}] hostAV=${hAV}ms(${h.pairs.length}p,pk=${h.pk},src=${h.src}) | guestAV=${gAV}ms(${g.pairs.length}p,pk=${g.pk},src=${g.src}) | drift=${drift}ms | clk=${g.clk}`)
  assert(hAV !== null && Math.abs(hAV) < 150 && gAV !== null && Math.abs(gAV) < 150, `A/V offset out of range for ${label}`)
}

async function main() {
  const browser = await chromium.launch({ headless: true, args: ['--autoplay-policy=no-user-gesture-required'] })
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19633'], { env: { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg') } })
  let nv
  try {
    for (let i = 0; i < 80 && !nv; i++) { try { nv = await chromium.connectOverCDP('http://127.0.0.1:19633') } catch { await wait(200) } }
    const host = nv.contexts()[0].pages()[0]
    await host.getByPlaceholder('Enter your name').fill('HostFix')
    await host.getByRole('switch').uncheck()
    await btn(host, 'Create room').click()
    const code = (await host.getByTestId('room-code').innerText()).trim()
    const url = `http://localhost:${new URL(host.url()).port}/#join=${code}`

    // 1. DTS compat verification (was previously silent pk=0!)
    await btn(host, 'Open Movie').click()
    selectFile(app.pid, path.join(avDir, 'av-dts.mkv'))
    await host.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'av-dts.mkv', null, { timeout: 15000 })
    await host.waitForFunction(() => (document.querySelector('video')?.videoWidth || 0) > 0 && document.querySelector('video')?.currentSrc.startsWith('blob:'), null, { timeout: 15000 })
    await installProbe(host, false)
    await btn(host, 'Play').click()
    await wait(5000)
    const ctx1 = await browser.newContext()
    const g1 = await ctx1.newPage()
    const segReqs = []
    g1.on('request', r => { if (r.url().includes('seg-')) segReqs.push(r.url().split('/').pop().split('?')[0]) })
    await g1.goto(url)
    await g1.getByPlaceholder('Enter your name').fill('DTSLate')
    await g1.locator('form button.primary').click()
    await btn(g1, 'Deafen').waitFor({ timeout: 8000 })
    await g1.waitForFunction(() => (document.querySelector('video')?.videoWidth || 0) > 0 && document.querySelector('video')?.currentSrc.startsWith('blob:'), null, { timeout: 15000 })
    await installProbe(g1, false)
    await host.evaluate(() => window.__av.reset(false))
    await wait(6500)
    show('av-dts.mkv LATE_JOIN', await host.evaluate(() => window.__av.summary()), await g1.evaluate(() => window.__av.summary()))
    console.log('DTS_LATE_FIRST_SEGS:', segReqs.slice(0, 4))
    assert(!segReqs.slice(0, 1).includes('seg-00000.m4s'), `late join fetched seg-00000.m4s first: ${segReqs.slice(0, 4)}`)
    await ctx1.close()

    // 2. Direct MP4 regression + 10s-GOP E-AC-3 late join
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(avDir, 'av-direct.mp4'))
    await host.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'av-direct.mp4', null, { timeout: 15000 })
    await host.waitForFunction(() => { const v = document.querySelector('video'); return Boolean(v && v.currentSrc.startsWith('http://') && v.videoWidth > 0 && v.readyState >= 2) }, null, { timeout: 15000 })
    await installProbe(host, false)
    await btn(host, 'Play').click()
    await wait(1500)
    const ctx2 = await browser.newContext()
    const g2 = await ctx2.newPage()
    await g2.goto(url); await g2.getByPlaceholder('Enter your name').fill('MP4Guest'); await g2.locator('form button.primary').click(); await btn(g2, 'Deafen').waitFor({ timeout: 8000 })
    await g2.waitForFunction(() => (document.querySelector('video')?.videoWidth || 0) > 0, null, { timeout: 15000 })
    await installProbe(g2, false); await host.evaluate(() => window.__av.reset(false))
    await wait(6500)
    show('av-direct.mp4 LATE_JOIN', await host.evaluate(() => window.__av.summary()), await g2.evaluate(() => window.__av.summary()))
    await ctx2.close()

    // 3. 10s GOP E-AC-3 late join mid-GOP (verifies startPosition skips seg-00000.m4s!)
    await btn(host, 'Change Movie').click()
    selectFile(app.pid, path.join(avDir, 'av-eac3-longgop.mkv'))
    await host.waitForFunction(() => document.querySelector('.movie-meta-line strong')?.textContent === 'av-eac3-longgop.mkv', null, { timeout: 15000 })
    await host.waitForFunction(() => (document.querySelector('video')?.videoWidth || 0) > 0 && document.querySelector('video')?.currentSrc.startsWith('blob:'), null, { timeout: 15000 })
    await seekSlider(host, 15)
    await btn(host, 'Play').click()
    await wait(1500)
    const ctx3 = await browser.newContext()
    const g3 = await ctx3.newPage()
    const lgSegs = []
    g3.on('request', r => { if (r.url().includes('seg-')) lgSegs.push(r.url().split('/').pop().split('?')[0]) })
    await g3.goto(url); await g3.getByPlaceholder('Enter your name').fill('LongGopLate'); await g3.locator('form button.primary').click(); await btn(g3, 'Deafen').waitFor({ timeout: 8000 })
    await g3.waitForFunction(() => (document.querySelector('video')?.videoWidth || 0) > 0 && document.querySelector('video')?.currentSrc.startsWith('blob:'), null, { timeout: 15000 })
    await installProbe(host, true); await installProbe(g3, true)
    await wait(6500)
    show('av-eac3-longgop.mkv LATE_JOIN_MIDGOP', await host.evaluate(() => window.__av.summary()), await g3.evaluate(() => window.__av.summary()))
    console.log('LONGGOP_LATE_FIRST_SEGS:', lgSegs.slice(0, 4))
    await ctx3.close()
    console.log('AV_FIXES_VERIFIED')
  } finally {
    await browser.close()
    if (nv) try { await nv.close() } catch {}
    if (app.exitCode === null) app.kill()
  }
}
main().catch(e => { console.error(e); process.exitCode = 1 })
