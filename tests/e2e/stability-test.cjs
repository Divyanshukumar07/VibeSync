// Windows test build only. Use the Playwright paths documented for mkv-test.cjs.
// Run with no arguments for four fresh rooms (100 cycles), or "edges" for transitions.
const assert = require('node:assert/strict')
const { selectSubOption } = require('../helpers/subtitleMenu.cjs')
const { spawn } = require('node:child_process')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')
const { selectFile } = require('./mkv-test.cjs')
const root = path.resolve(__dirname, '..', '..')
const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
const button = (p, name) => p.getByRole('button', { name, exact: true })

async function run(round, edges) {
  const port = 19400 + (process.pid + round) % 400
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port','0','-debug-port',String(port)], {
    env: { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(root, '.tools/ffmpeg') }
  })
  let native, chrome
  try {
    for (let i = 0; i < 100 && !native; i++) {
      try { native = await chromium.connectOverCDP('http://127.0.0.1:' + port) }
      catch { await wait(200) }
    }
    const host = native.contexts()[0].pages()[0]
    await host.getByPlaceholder('Enter your name').fill('Test host')
    await host.getByRole('switch').uncheck()
    await button(host, 'Create room').click()
    const code = await host.getByTestId('room-code').innerText()
    const url = 'http://localhost:' + new URL(host.url()).port + '/#join=' + code
    chrome = await chromium.launch({ executablePath: process.env.VIBESYNC_BROWSER, headless: true,
      args: ['--disable-background-timer-throttling','--disable-renderer-backgrounding'] })
    let last, compat, delay = 0
    const pages = [host], acks = [], errors = []
    for (let i = 1; i <= 2; i++) {
      const p = await chrome.newPage()
      if (i === 1) p.on('websocket', ws => ws.on('framereceived', e => {
        const s = JSON.parse(e.payload)
        if (s.playback) { last = s.playback; compat = s.movie.compat }
        if (s.ack) acks.push(s.ack)
      }))
      if (i === 2 && edges) await p.routeWebSocket('**/api/live', ws => {
        const peer = ws.connectToServer()
        peer.onMessage(m => {
          if (delay && JSON.parse(m).playback) {
            const ms = delay
            delay = 0
            setTimeout(() => ws.send(m), ms)
          } else ws.send(m)
        })
      })
      await p.goto(url)
      await p.getByPlaceholder('Enter your name').fill('Viewer ' + i)
      await p.locator('form button.primary').click()
      await button(p,'Deafen').waitFor()
      pages.push(p)
    }
    const all = fn => Promise.all(pages.map(fn))
    for (const p of pages) {
      p.setDefaultTimeout(12000)
      p.on('response', r => {
        if (r.status() >= 400 && r.url().includes('/movie/')) errors.push(r.status())
      })
    }
    const click = name => button(host,name).dispatchEvent('click')
    const seek = (n, p = host) => p.getByLabel('Seek movie').evaluate((el, n) => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,String(n))
      el.dispatchEvent(new Event('input',{bubbles:true}))
    }, n)
    const pick = async name => {
      await click(await host.locator('video').count() ? 'Change Movie' : 'Open Movie')
      selectFile(app.pid, path.join(root,'.tools',name))
      if (await button(host,'Close settings').count()) await button(host,'Close settings').click()
      await all(p => p.waitForFunction(n => document.querySelector('.movie-meta-line strong')?.textContent === n &&
        document.querySelector('video')?.readyState >= 1, name))
      await all(p => p.evaluate(() => { document.querySelector('video').muted = true }))
      await wait(900)
    }
    const positions = () => all(p => p.evaluate(() => [Date.now(), document.querySelector('video').currentTime]))
    const at = n => all(p => p.waitForFunction(n => {
      const v = document.querySelector('video')
      return v?.paused && !v.seeking && v.readyState >= 2 && Math.abs(v.currentTime - n) < .05
    }, n))
    if (edges) {
      await pick('movie.mp4')
      await click('Play')
      await wait(1200)
      delay = 960
      await button(host,'Settings').first().click()
      await host.getByLabel('Everyone can control playback').click()
      await button(host,'Close settings').click()
      await wait(1800)
      const t = await positions()
      assert(Math.abs(t[0][1] - t[2][1]) < .15, 'permission-only clock drift')
      const q = pages[1]
      const box = await q.getByLabel('Seek movie').boundingBox()
      await q.mouse.move(box.x + box.width/2, box.y + 4)
      await q.mouse.down()
      await click('Pause')
      await q.waitForFunction(() => document.querySelector('video').paused)
      await q.mouse.up()
      await wait(300)
      for (const n of [4,4.1,4.3]) { await seek(n); await at(n) }
      await q.evaluate(() => { const b = document.querySelector('[aria-label="Play"]'); b.click(); b.click() })
      await wait(400)
      assert.equal(last.playing,false)
      const tap = () => q.locator('.movie-surface').dispatchEvent('pointerup',
        { button: 0, pointerType: 'mouse', clientX: 200, clientY: 30 })
      await tap()
      await wait(50)
      await button(q, 'Play').dispatchEvent('click')
      await wait(450)
      assert.equal(last.playing, true, 'explicit play supersedes video tap')
      await tap()
      await wait(45)
      await click('Pause')
      await wait(450)
      assert.equal(last.playing, false, 'remote pause supersedes video tap')
      await pick('eac3-long-sub.mkv')
      const rev = last.revision
      await seek(1235.7,q)
      await wait(10)
      await seek(4)
      await wait(1300)
      assert.equal(last.revision, rev + 2)
      assert.equal(acks.at(-1).revision, rev + 1)
      assert.equal(last.position, 4)
      assert((compat.offset ?? 0) <= 4)
      await at(4 - (compat.offset ?? 0))
      await seek(1235.7)
      await at(1.695)
      const generation = compat.generation
      await seek(1233.7)
      await wait(1500)
      assert(compat.generation > generation && compat.offset <= 1233.7)
      await at(1233.7 - compat.offset)
      await selectSubOption(q, 'emb:0')
      for (const [n, cue] of [[302,'FiveMin'], [4502,'SeventyFiveMin'], [10,'Intro']]) {
        await seek(n)
        await q.locator('.subtitle-cue').filter({ hasText: cue }).waitFor()
        await at(n - (compat.offset ?? 0))
      }
      // Withhold the first four fragments on one receiver. No command may
      // be needed for recovery after those requests finish.
      let held = 0
      await q.route('**/compat/g' + (compat.generation + 1) + '/seg-*.m4s*', async route => {
        if (++held <= 4) await wait(1400)
        await route.continue().catch(() => {})
      })
      await seek(704.9)
      await wait(250)
      await click('Play')
      await wait(10000)
      const recovered = await positions()
      assert(held >= 4 && last.playing)
      for (const [now, local] of recovered) {
        const expected = last.position + (now - last.updatedAt)/1000
        assert(Math.abs(local + compat.offset - expected) < .2, 'failed to catch up after buffering')
      }
      await click('Pause')
      await wait(350)
      await seek(0)
      await at(0)
      await wait(2200)
      const fragments = []
      pages[2].on('request', r => {
        const asset = new URL(r.url()).pathname.split('/').pop()
        if (asset.endsWith('.m4s')) fragments.push(asset)
      })
      await pages[2].reload()
      await at(0)
      assert.equal(fragments[0], 'seg-00000.m4s')
      assert.deepEqual(errors,[])
      console.log('PASS clock, controls, ordering, boundary, subtitles, buffering and reload')
      return
    }
    await pick(round % 2 ? 'eac3-long.mkv' : 'movie.mp4')
    const rows = []
    for (let i = 0; i < 25; i++) {
      const pos = 1 + ((i*37 + round*11) % 90)/10
      await seek(pos)
      await at(pos)
      await click('Play')
      await all(p => p.waitForFunction(n => {
        const v = document.querySelector('video')
        return !v.paused && !v.seeking && v.currentTime > n + .1
      }, pos))
      await wait(180)
      const during = await positions()
      const anchor = last
      assert(anchor.playing)
      await click('Pause')
      await all(p => p.waitForFunction(() => document.querySelector('video').paused))
      await wait(110)
      const times = (await positions()).map(t => t[1])
      assert(!last.playing)
      const offsets = during.map(([ms,t]) => t - anchor.position - (ms-anchor.updatedAt)/1000)
      rows.push([Math.max(...offsets.map(Math.abs)), Math.max(...offsets.slice(1).map(d => Math.abs(d-offsets[0]))),
        Math.max(...times.map(t => Math.abs(t-last.position))), Math.max(...times.slice(1).map(t => Math.abs(t-times[0])))])
    }
    console.log('round', round, 'playing and paused max ms [server,host] each',
      rows[0].map((_,i) => Math.round(Math.max(...rows.map(r => r[i]))*1000)))
    assert.deepEqual(errors,[])
  } finally {
    await chrome?.close()
    await native?.close()
    if (app.exitCode === null) app.kill()
  }
}
async function main() {
  if (process.argv[2] === 'edges') return run(0,true)
  for (let i=0; i<4; i++) await run(i,false)
}
main().catch(e => { console.error(e.message, e.stack.split('\n').filter(line => line.includes('stability-test.cjs:'))); process.exitCode = 1 })
