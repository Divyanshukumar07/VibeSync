const assert = require('node:assert/strict')
const http = require('node:http')
const fs = require('node:fs')
const path = require('node:path')
const { execFileSync } = require('node:child_process')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')

const root = path.resolve(__dirname, '..', '..')
const ffm = path.join(root, '.tools/ffmpeg/bin/ffmpeg.exe')
const src = path.join(root, '.tools/avsync/av-eac3-2s.mkv')
const hlsJs = path.join(root, 'frontend/node_modules/hls.js/dist/hls.light.min.js')
const wait = ms => new Promise(r => setTimeout(r, ms))
const EPOCH_MS = Date.UTC(2020, 0, 1, 0, 0, 0)

function fmtPDT(sec) {
  return new Date(EPOCH_MS + Math.round(sec * 1000)).toISOString()
}

function parseSegs(file) {
  const txt = fs.readFileSync(file, 'utf8')
  const out = []
  let dur = 0
  for (const raw of txt.split('\n')) {
    const t = raw.trim()
    if (t.startsWith('#EXTINF:')) dur = parseFloat(t.slice(8))
    else if (dur > 0 && t.startsWith('seg-')) { out.push({ name: t, dur }); dur = 0 }
  }
  return out
}

function renderPlaylist(list, evDisc, eof) {
  let sb = '#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:2\n'
  sb += `#EXT-X-MEDIA-SEQUENCE:${list[0].seq}\n`
  if (evDisc > 0) sb += `#EXT-X-DISCONTINUITY-SEQUENCE:${evDisc}\n`
  sb += '#EXT-X-INDEPENDENT-SEGMENTS\n'
  let curBatch = -1
  for (let i = 0; i < list.length; i++) {
    const s = list[i]
    if (i === 0) {
      curBatch = s.batch
      sb += `#EXT-X-MAP:URI="${s.init}"\n`
    } else if (s.disc || s.batch !== curBatch) {
      sb += '#EXT-X-DISCONTINUITY\n'
      if (s.batch !== curBatch) { curBatch = s.batch; sb += `#EXT-X-MAP:URI="${s.init}"\n` }
    }
    sb += `#EXT-X-PROGRAM-DATE-TIME:${fmtPDT(s.start)}\n`
    sb += `#EXTINF:${s.dur.toFixed(6)},\n${s.name}\n`
  }
  if (eof) sb += '#EXT-X-ENDLIST\n'
  return sb
}

async function main() {
  const tmp = path.join(process.env.TEMP, 'vs_stage6_slice')
  fs.rmSync(tmp, { recursive: true, force: true })
  const b0 = path.join(tmp, 'b0'), b1 = path.join(tmp, 'b1')
  fs.mkdirSync(b0, { recursive: true }); fs.mkdirSync(b1, { recursive: true })

  // Batch 0: 0..24s (seq 0..11)
  execFileSync(ffm, ['-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
    '-i', src, '-t', '24', '-map', '0:v:0', '-map', '0:a:0', '-sn',
    '-c:v', 'copy', '-c:a', 'aac', '-b:a', '192k', '-ac', '2', '-ar', '48000',
    '-avoid_negative_ts', 'make_zero', '-f', 'hls', '-hls_time', '2', '-hls_list_size', '0',
    '-start_number', '0', '-hls_segment_type', 'fmp4', '-hls_fmp4_init_filename', 'init.mp4',
    '-hls_segment_filename', 'seg-%05d.m4s', '-hls_flags', 'temp_file+independent_segments', 'batch.m3u8'], { cwd: b0 })
  const s0 = parseSegs(path.join(b0, 'batch.m3u8'))
  let all = [], cum = 0
  for (const s of s0) {
    const seq = parseInt(s.name.slice(4, 9), 10)
    all.push({ seq, name: s.name, dir: b0, batch: 0, init: 'init-0.mp4', start: cum, dur: s.dur, disc: false })
    cum += s.dur
  }
  // Batch 1: resume from keyframe at cum (~24s) with -noaccurate_seek + -start_number
  const nextSeq = all[all.length - 1].seq + 1
  execFileSync(ffm, ['-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
    '-noaccurate_seek', '-ss', cum.toFixed(6), '-i', src, '-map', '0:v:0', '-map', '0:a:0', '-sn',
    '-c:v', 'copy', '-c:a', 'aac', '-b:a', '192k', '-ac', '2', '-ar', '48000',
    '-avoid_negative_ts', 'make_zero', '-f', 'hls', '-hls_time', '2', '-hls_list_size', '0',
    '-start_number', String(nextSeq), '-hls_segment_type', 'fmp4', '-hls_fmp4_init_filename', 'init.mp4',
    '-hls_segment_filename', 'seg-%05d.m4s', '-hls_flags', 'temp_file+independent_segments', 'batch.m3u8'], { cwd: b1 })
  const s1 = parseSegs(path.join(b1, 'batch.m3u8'))
  let cum1 = cum
  for (let i = 0; i < s1.length; i++) {
    const s = s1[i]
    const seq = parseInt(s.name.slice(4, 9), 10)
    all.push({ seq, name: s.name, dir: b1, batch: 1, init: 'init-1.mp4', start: cum1, dur: s.dur, disc: i === 0 })
    cum1 += s.dur
  }
  console.log(`BUILT_BATCHES: b0=${s0.length} (0..${cum.toFixed(2)}s), b1=${s1.length} (${cum.toFixed(2)}..${cum1.toFixed(2)}s), nextSeq=${nextSeq}`)

  let curWindow = all.slice(0, all.length)
  let evDisc = 0
  let eof = false
  const srv = http.createServer((req, res) => {
    const u = new URL(req.url, 'http://127.0.0.1')
    if (u.pathname === '/hls.js') { res.setHeader('Content-Type', 'text/javascript'); return fs.createReadStream(hlsJs).pipe(res) }
    if (u.pathname === '/') {
      res.setHeader('Content-Type', 'text/html')
      return res.end(`<video id="v" playsinline></video><script src="/hls.js"></script><script>
        window.attach = (url, startPos) => {
          const v = document.getElementById('v');
          const h = new Hls({ enableWorker: false, lowLatencyMode: false, maxBufferLength: 16, startPosition: startPos });
          window.__h = h; window.__errs = []; window.__pdt = null;
          h.on(Hls.Events.ERROR, (_, d) => window.__errs.push({ type: d.type, details: d.details, fatal: d.fatal }));
          h.on(Hls.Events.LEVEL_LOADED, (_, d) => {
            const f0 = d.details.fragments[0];
            if (f0 && f0.programDateTime) window.__pdt = { start: f0.start, pdt: f0.programDateTime, sn: d.details.startSN };
          });
          h.loadSource(url); h.attachMedia(v);
          return new Promise(r => h.on(Hls.Events.MANIFEST_PARSED, () => r()));
        }
      </script>`)
    }
    if (u.pathname === '/index.m3u8') {
      res.setHeader('Content-Type', 'application/vnd.apple.mpegurl')
      res.setHeader('Cache-Control', 'no-store')
      return res.end(renderPlaylist(curWindow, evDisc, eof))
    }
    const name = u.pathname.slice(1)
    if (name === 'init-0.mp4') { res.setHeader('Content-Type', 'video/mp4'); return fs.createReadStream(path.join(b0, 'init.mp4')).pipe(res) }
    if (name === 'init-1.mp4') { res.setHeader('Content-Type', 'video/mp4'); return fs.createReadStream(path.join(b1, 'init.mp4')).pipe(res) }
    const seg = all.find(x => x.name === name)
    if (!seg) { res.statusCode = 404; return res.end() }
    res.setHeader('Content-Type', 'video/mp4')
    fs.createReadStream(path.join(seg.dir, seg.name)).pipe(res)
  })
  await new Promise(r => srv.listen(0, '127.0.0.1', r))
  const base = `http://127.0.0.1:${srv.address().port}`

  try {
  for (const [label, opts] of [['Chromium', { headless: true }], ['Chrome', { channel: 'chrome', headless: true }]]) {
    const b = await chromium.launch({ ...opts, args: ['--autoplay-policy=no-user-gesture-required'] })
    try {
      // TEST 1: Early joiner playing continuously ACROSS discontinuity (18s -> 24s seam -> 30s) + turnover 1 (evict 0..3)
      curWindow = all.slice(0)
      evDisc = 0
      const p = await b.newPage()
      await p.goto(base)
      await p.evaluate(u => window.attach(u, 18), `${base}/index.m3u8`)
      await p.evaluate(async () => {
        const v = document.getElementById('v'), ctx = new AudioContext(), src = ctx.createMediaElementSource(v)
        const an = ctx.createAnalyser(); an.fftSize = 512; src.connect(an)
        const g = ctx.createGain(); g.gain.value = 0; an.connect(g).connect(ctx.destination)
        await ctx.resume()
        const buf = new Float32Array(512), c = document.createElement('canvas'); c.width = 32; c.height = 32
        const cg = c.getContext('2d', { willReadFrequently: true })
        window.__m = { flashes: [], beeps: [], waits: 0, lastF: false, lastB: false }
        v.addEventListener('waiting', () => window.__m.waits++)
        const tick = () => {
          cg.drawImage(v, 0, 0, 32, 32)
          const px = cg.getImageData(16, 16, 1, 1).data
          const br = px[0] > 180 && px[1] > 180 && px[2] > 180
          if (br && !window.__m.lastF) window.__m.flashes.push({ w: Date.now(), t: Number(v.currentTime.toFixed(3)) })
          window.__m.lastF = br
          if (v.isConnected) v.requestVideoFrameCallback(tick)
        }
        v.requestVideoFrameCallback(tick)
        setInterval(() => {
          an.getFloatTimeDomainData(buf); let pk = 0
          for (const x of buf) pk = Math.max(pk, Math.abs(x))
          const ld = pk > 0.1
          if (ld && !window.__m.lastB) window.__m.beeps.push({ w: Date.now(), t: Number(v.currentTime.toFixed(3)) })
          window.__m.lastB = ld
        }, 10)
        v.play()
      })
      await wait(3000)
      // Trigger turnover 1 while playing (drop seg-00000..00003)
      curWindow = all.slice(4)
      await wait(9000)
      const res1 = await p.evaluate(() => {
        const pairs = []
        for (const be of window.__m.beeps) {
          let best = null
          for (const fl of window.__m.flashes) { const d = fl.w - be.w; if (Math.abs(d) < 1500 && (!best || Math.abs(d) < Math.abs(best.d))) best = { d, fl } }
          if (best) pairs.push({ avMs: best.d, bT: be.t, fT: best.fl.t })
        }
        return { pairs, waits: window.__m.waits, errs: window.__errs, pdt: window.__pdt, cur: Number(document.getElementById('v').currentTime.toFixed(3)) }
      })
      console.log(`[${label} DISCONTINUITY_SEAM_18_TO_30s]`, JSON.stringify(res1))
      assert(res1.pairs.filter(x => x.fT >= 19.5).length >= 4 && res1.pairs.filter(x => x.fT >= 19.5).every(x => Math.abs(x.avMs) < 120), `Discontinuity A/V failed: ${JSON.stringify(res1)}`)
      assert(res1.cur > 28, `Did not play past 24s discontinuity: cur=${res1.cur}`)
      assert(res1.errs.filter(e => e.fatal).length === 0, `Fatal hls errors: ${JSON.stringify(res1.errs)}`)
      await p.close()

      // TEST 2: Turnover 2 (evict batch 0 completely including discontinuity!) + Late joiner paused (MUST NOT jump to live edge!)
      curWindow = all.slice(nextSeq + 1)
      evDisc = 1
      const p2 = await b.newPage()
      await p2.goto(base)
      await p2.evaluate(u => window.attach(u, 0), `${base}/index.m3u8`)
      await wait(1800)
      const pausedRes = await p2.evaluate(() => {
        const v = document.getElementById('v')
        const pdt = window.__pdt
        const srcBase = pdt ? (Number(pdt.pdt) - Date.UTC(2020, 0, 1)) / 1000 - pdt.start : null
        return { paused: v.paused, cur: Number(v.currentTime.toFixed(3)), pdt, srcBase, errs: window.__errs }
      })
      console.log(`[${label} LATE_JOIN_AFTER_TURNOVER_2]`, JSON.stringify(pausedRes))
      assert(pausedRes.paused && pausedRes.cur < 2.0, `Late joiner snapped to live edge while paused: ${JSON.stringify(pausedRes)}`)
      assert(pausedRes.srcBase !== null && pausedRes.srcBase > 24, `PDT source base wrong after turnover 2: ${JSON.stringify(pausedRes)}`)
      await p2.close()
    } finally {
      await b.close()
    }
  }
  } finally {
    srv.close()
    fs.rmSync(tmp, { recursive: true, force: true })
  }
  console.log('\nVERTICAL_SLICE_OPTION_A_PASSED')
}

main().catch(e => { console.error(e); process.exitCode = 1 })
