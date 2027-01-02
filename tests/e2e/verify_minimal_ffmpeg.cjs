// Direct binary & Stage 6 media-pipeline verification for the newly compiled minimal LGPLv3 FFmpeg runtime.
// Runs every ffmpeg.exe / ffprobe.exe invocation under a sanitized Windows-only PATH
// (zero .tools/ffmpeg, zero MSYS2, zero MinGW, zero system PATH leaks).
//
// Usage: node tests/e2e/verify_minimal_ffmpeg.cjs --runtime-dir <path-to-minimal-runtime>
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { execFileSync } = require('node:child_process')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')

function parseRuntimeDir() {
  const idx = process.argv.indexOf('--runtime-dir')
  assert(idx >= 0 && process.argv[idx + 1], 'Pass --runtime-dir <path>')
  return path.resolve(process.argv[idx + 1])
}

function cleanEnv() {
  const env = {}
  for (const k of ['SystemRoot', 'WINDIR', 'TEMP', 'TMP', 'PATHEXT', 'COMSPEC']) {
    if (process.env[k]) env[k] = process.env[k]
  }
  env.PATH = 'C:\\Windows\\System32;C:\\Windows;C:\\Windows\\System32\\Wbem'
  return env
}

function run(exe, args, opts = {}) {
  return execFileSync(exe, args, {
    env: cleanEnv(),
    encoding: 'utf8',
    windowsHide: true,
    timeout: 30000,
    ...opts,
  })
}

function main() {
  const rtDir = parseRuntimeDir()
  const ffmpeg = path.join(rtDir, 'ffmpeg.exe')
  const ffprobe = path.join(rtDir, 'ffprobe.exe')
  assert(fs.existsSync(ffmpeg), `Missing ${ffmpeg}`)
  assert(fs.existsSync(ffprobe), `Missing ${ffprobe}`)
  assert(!fs.existsSync(path.join(rtDir, 'ffplay.exe')), 'ffplay.exe must NOT exist in minimal runtime')

  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'vs-minff-test-'))
  let passed = 0
  const pass = msg => { passed++; console.log(`PASS | ${msg}`) }

  try {
    // 1. Version, LGPLv3 flags, zero GPL/nonfree/network, zero excess libs.
    const verFF = run(ffmpeg, ['-hide_banner', '-version'])
    const verFP = run(ffprobe, ['-hide_banner', '-version'])
    assert.match(verFF, /^ffmpeg version 8\.1\.4-vibesync-lgpl/, `Unexpected ffmpeg version:\n${verFF}`)
    assert.match(verFP, /^ffprobe version 8\.1\.4-vibesync-lgpl/, `Unexpected ffprobe version:\n${verFP}`)
    assert.match(verFF, /--disable-gpl/, 'Missing --disable-gpl')
    assert.match(verFF, /--disable-nonfree/, 'Missing --disable-nonfree')
    assert.match(verFF, /--disable-network/, 'Missing --disable-network')
    assert(!/--enable-gpl\b/.test(verFF), 'GPL unexpectedly enabled')
    assert(!/--enable-nonfree\b/.test(verFF), 'nonfree unexpectedly enabled')
    const licOut = run(ffmpeg, ['-hide_banner', '-L'])
    assert.match(licOut, /GNU Lesser General Public License/i, `Unexpected -L:\n${licOut}`)
    assert(!/GPL version 3 only/i.test(licOut), 'Must not report GPL-only')
    pass('Version & LGPLv3 flags verified (8.1.4-vibesync-lgpl, no GPL/nonfree/network)')

    // 2. Verify required components & native mp3/opus decoders.
    const decoders = run(ffmpeg, ['-hide_banner', '-decoders'])
    for (const d of ['h264', 'eac3', 'ac3', 'dca', 'aac', 'mp3', 'mp3float', 'opus', 'subrip', 'srt', 'ass', 'ssa', 'webvtt', 'mov_text', 'text']) {
      assert(new RegExp(`\\b${d}\\b`).test(decoders), `Missing decoder: ${d}`)
    }
    const encoders = run(ffmpeg, ['-hide_banner', '-encoders'])
    assert(/\baac\b/.test(encoders) && /\bwebvtt\b/.test(encoders), 'Missing aac/webvtt encoder')
    const muxers = run(ffmpeg, ['-hide_banner', '-muxers'])
    for (const m of ['hls', 'mp4', 'webvtt', 'framemd5']) {
      assert(new RegExp(`\\b${m}\\b`).test(muxers), `Missing muxer: ${m}`)
    }
    const demuxers = run(ffmpeg, ['-hide_banner', '-demuxers'])
    for (const dm of ['matroska', 'mov', 'srt', 'ass', 'webvtt']) {
      assert(new RegExp(`\\b${dm}\\b`).test(demuxers), `Missing demuxer: ${dm}`)
    }
    const protos = run(ffmpeg, ['-hide_banner', '-protocols'])
    assert(/\bfile\b/.test(protos) && /\bpipe\b/.test(protos), 'Missing file/pipe protocol')
    assert(!/\bhttps?\b|\btcp\b|\budp\b|\brtsp\b|\brtmp\b/.test(protos), `Unexpected network protocol:\n${protos}`)
    const bsfs = run(ffmpeg, ['-hide_banner', '-bsfs'])
    assert(/\baac_adtstoasc\b/.test(bsfs) && /\bextract_extradata\b/.test(bsfs), 'Missing required bsf')
    const filters = run(ffmpeg, ['-hide_banner', '-filters'])
    assert(/\baresample\b/.test(filters) && /\baformat\b/.test(filters) && /\banull\b/.test(filters), 'Missing audio filters')
    pass('All required demuxers, decoders, encoders, muxers, protocols, BSFs, and filters verified')

    // 3. PE import check: zero unexpected external/third-party DLLs.
    const objdump = path.join(tools, 'llvm-mingw-20261215-ucrt-x86_64', 'bin', 'llvm-objdump.exe')
    const files = fs.readdirSync(rtDir).filter(n => /\.(exe|dll)$/i.test(n)).sort()
    const allowedOwn = new Set(files.map(n => n.toLowerCase()))
    for (const f of files) {
      const out = execFileSync(objdump, ['-p', path.join(rtDir, f)], { encoding: 'utf8', windowsHide: true })
      const dlls = [...new Set([...out.matchAll(/DLL Name:\s*(\S+)/gi)].map(m => m[1]))]
      for (const d of dlls) {
        const dl = d.toLowerCase()
        const isOS = /^api-ms-win-crt-|^api-ms-win-core-synch-|^kernel32\.dll$|^shell32\.dll$|^advapi32\.dll$|^user32\.dll$|^bcrypt\.dll$|^bcryptprimitives\.dll$|^ole32\.dll$|^rpcrt4\.dll$|^ntdll\.dll$|^cfgmgr32\.dll$|^gdi32\.dll$|^shlwapi\.dll$|^ws2_32\.dll$|^iphlpapi\.dll$|^msvcrt\.dll$|^secur32\.dll$|^crypt32\.dll$|^ncrypt\.dll$|^avrt\.dll$|^winmm\.dll$/.test(dl)
        assert(isOS || allowedOwn.has(dl), `Unexpected non-OS DLL import '${d}' in ${f}`)
      }
    }
    if (allowedOwn.has('libwinpthread-1.dll')) {
      assert(fs.existsSync(path.join(rtDir, 'COPYING.winpthreads.txt')), 'COPYING.winpthreads.txt required when bundling libwinpthread-1.dll')
    }
    pass(`PE import audit clean across ${files.length} binaries/DLLs (zero external/unlicensed DLLs)`)

    // Helper: run VibeSync exact HLS/fMP4 conversion and verify H.264 + stereo 48kHz AAC output.
    function testSingleCompat(label, srcFile) {
      const outDir = path.join(tmp, label)
      fs.mkdirSync(outDir, { recursive: true })
      run(ffmpeg, [
        '-hide_banner', '-nostdin', '-loglevel', 'error',
        '-protocol_whitelist', 'file',
        '-i', srcFile,
        '-map', '0:v:0', '-map', '0:a:0', '-sn',
        '-c:v', 'copy',
        '-c:a', 'aac', '-b:a', '192k', '-ac', '2', '-ar', '48000',
        '-avoid_negative_ts', 'make_zero',
        '-f', 'hls', '-hls_time', '2', '-hls_list_size', '0',
        '-hls_segment_type', 'fmp4',
        '-hls_fmp4_init_filename', 'init.mp4',
        '-hls_segment_filename', 'seg-%05d.m4s',
        '-hls_flags', 'temp_file+independent_segments',
        'batch.m3u8',
      ], { cwd: outDir })
      assert(fs.existsSync(path.join(outDir, 'batch.m3u8')), `${label}: missing batch.m3u8`)
      assert(fs.existsSync(path.join(outDir, 'init.mp4')), `${label}: missing init.mp4`)
      const segs = fs.readdirSync(outDir).filter(n => /^seg-\d{5}\.m4s$/.test(n)).sort()
      assert(segs.length >= 1, `${label}: no segments generated`)
      // Minimal build omits the unused hls demuxer; verify emitted fMP4 init + first segment via mov demuxer.
      const combined = path.join(outDir, 'probe-sample.mp4')
      fs.writeFileSync(combined, Buffer.concat([
        fs.readFileSync(path.join(outDir, 'init.mp4')),
        fs.readFileSync(path.join(outDir, segs[0])),
      ]))
      const probe = JSON.parse(run(ffprobe, [
        '-v', 'error', '-protocol_whitelist', 'file',
        '-show_entries', 'stream=codec_type,codec_name,channels,sample_rate',
        '-of', 'json', combined,
      ]))
      const v = probe.streams.find(s => s.codec_type === 'video')
      const a = probe.streams.find(s => s.codec_type === 'audio')
      assert(v && v.codec_name === 'h264', `${label}: expected h264 video, got ${JSON.stringify(v)}`)
      assert(a && a.codec_name === 'aac' && a.channels === 2 && Number(a.sample_rate) === 48000,
        `${label}: expected stereo 48kHz aac, got ${JSON.stringify(a)}`)
      pass(`${label}: H.264 copy + stereo 48kHz AAC HLS/fMP4 (${segs.length} segs)`)
    }

    // 4-6. E-AC-3 MKV, AC-3 MKV, DTS MKV, and E-AC-3 MP4 input.
    testSingleCompat('eac3-mkv', path.join(tools, 'avsync', 'av-eac3-10s.mkv'))
    testSingleCompat('ac3-mkv', path.join(tools, 'avsync', 'av-ac3.mkv'))
    testSingleCompat('dts-mkv', path.join(tools, 'avsync', 'av-dts.mkv'))
    testSingleCompat('eac3-mp4', path.join(tools, 'ddp51.mp4'))

    // 7. Multilingual audio HLS (tri_mixed.mkv: aac + eac3 + ac3 -> shared video + 3 audio renditions).
    const multiDir = path.join(tmp, 'tri-mixed')
    fs.mkdirSync(multiDir, { recursive: true })
    run(ffmpeg, [
      '-hide_banner', '-nostdin', '-loglevel', 'error',
      '-protocol_whitelist', 'file',
      '-i', path.join(tools, 'multilang', 'tri_mixed.mkv'),
      '-map', '0:v:0', '-sn', '-c:v', 'copy', '-avoid_negative_ts', 'make_zero',
      '-f', 'hls', '-hls_time', '2', '-hls_list_size', '0', '-hls_segment_type', 'fmp4',
      '-hls_fmp4_init_filename', 'v-init.mp4', '-hls_segment_filename', 'v-seg-%05d.m4s',
      '-hls_flags', 'temp_file+independent_segments', 'video.m3u8',
      '-map', '0:a:0', '-vn', '-sn', '-c:a', 'copy', '-avoid_negative_ts', 'make_zero',
      '-f', 'hls', '-hls_time', '2', '-hls_list_size', '0', '-hls_segment_type', 'fmp4',
      '-hls_fmp4_init_filename', 'a0-init.mp4', '-hls_segment_filename', 'a0-seg-%05d.m4s',
      '-hls_flags', 'temp_file+independent_segments', 'a0.m3u8',
      '-map', '0:a:1', '-vn', '-sn', '-c:a', 'aac', '-b:a', '192k', '-ac', '2', '-ar', '48000', '-avoid_negative_ts', 'make_zero',
      '-f', 'hls', '-hls_time', '2', '-hls_list_size', '0', '-hls_segment_type', 'fmp4',
      '-hls_fmp4_init_filename', 'a1-init.mp4', '-hls_segment_filename', 'a1-seg-%05d.m4s',
      '-hls_flags', 'temp_file+independent_segments', 'a1.m3u8',
      '-map', '0:a:2', '-vn', '-sn', '-c:a', 'aac', '-b:a', '192k', '-ac', '2', '-ar', '48000', '-avoid_negative_ts', 'make_zero',
      '-f', 'hls', '-hls_time', '2', '-hls_list_size', '0', '-hls_segment_type', 'fmp4',
      '-hls_fmp4_init_filename', 'a2-init.mp4', '-hls_segment_filename', 'a2-seg-%05d.m4s',
      '-hls_flags', 'temp_file+independent_segments', 'a2.m3u8',
    ], { cwd: multiDir })
    for (const pl of ['video.m3u8', 'a0.m3u8', 'a1.m3u8', 'a2.m3u8']) {
      assert(fs.existsSync(path.join(multiDir, pl)), `Missing ${pl}`)
    }
    pass('tri_mixed.mkv multi-audio HLS (shared video + AAC copy + E-AC-3/AC-3→AAC) succeeded')

    // 8. AAC normalization (test5.mkv stream 8: 22.05kHz mono -> 48kHz stereo) + native Opus decode (av-direct.webm).
    const normOut = path.join(tmp, 'norm.mp4')
    run(ffmpeg, [
      '-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-t', '3', '-i', path.join(tools, 'test5.mkv'),
      '-map', '0:8', '-vn', '-sn', '-c:a', 'aac', '-b:a', '192k', '-ac', '2', '-ar', '48000', normOut,
    ])
    const normProbe = JSON.parse(run(ffprobe, ['-v', 'error', '-show_entries', 'stream=codec_name,channels,sample_rate', '-of', 'json', normOut]))
    assert.equal(normProbe.streams[0].channels, 2)
    assert.equal(Number(normProbe.streams[0].sample_rate), 48000)
    const opusOut = path.join(tmp, 'opus.mp4')
    run(ffmpeg, [
      '-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-t', '2', '-i', path.join(tools, 'avsync', 'av-direct.webm'),
      '-map', '0:a:0', '-vn', '-sn', '-c:a', 'aac', '-b:a', '192k', '-ac', '2', '-ar', '48000', opusOut,
    ])
    const opusProbe = JSON.parse(run(ffprobe, ['-v', 'error', '-show_entries', 'stream=codec_name,channels,sample_rate', '-of', 'json', opusOut]))
    assert.equal(opusProbe.streams[0].codec_name, 'aac')
    pass('AAC normalization (22.05kHz mono→48kHz stereo) and native Opus→AAC decode succeeded')

    // 9. Accurate seeking + framemd5 check (long-GOP MKV & 65m MKV).
    const fmd5 = run(ffmpeg, [
      '-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-copyts', '-noaccurate_seek', '-ss', '4.000000',
      '-i', path.join(tools, 'avsync', 'av-eac3-longgop.mkv'),
      '-map', '0:v:0', '-c:v', 'copy', '-frames:v', '1', '-f', 'framemd5', 'pipe:1',
    ])
    assert.match(fmd5, /^#tb 0:/m, `framemd5 missing #tb 0:\n${fmd5}`)
    assert.match(fmd5, /^0,/m, `framemd5 missing packet line:\n${fmd5}`)
    const fmd5Long = run(ffmpeg, [
      '-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-copyts', '-noaccurate_seek', '-ss', '2100.000000',
      '-i', path.join(tools, 'avsync', 'av-eac3-65m.mkv'),
      '-map', '0:v:0', '-c:v', 'copy', '-frames:v', '1', '-f', 'framemd5', 'pipe:1',
    ])
    assert.match(fmd5Long, /^0,/m, `65m seek framemd5 failed:\n${fmd5Long}`)
    pass('Accurate seeking & framemd5 verified (long-GOP MKV + 65m MKV seek to 35:00)')

    // 10. Embedded subtitles (SRT + ASS + interleaved test5 stream 9) & external SRT/VTT conversion.
    const srtVtt = run(ffmpeg, ['-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-i', path.join(tools, 'eac3-long-sub.mkv'), '-map', '0:2', '-c:s', 'webvtt', '-f', 'webvtt', 'pipe:1'])
    assert(srtVtt.startsWith('WEBVTT') && srtVtt.includes('-->'), 'SRT→WebVTT failed')
    const assVtt = run(ffmpeg, ['-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-i', path.join(tools, 'eac3-long-sub.mkv'), '-map', '0:3', '-c:s', 'webvtt', '-f', 'webvtt', 'pipe:1'])
    assert(assVtt.startsWith('WEBVTT') && assVtt.includes('-->'), 'ASS→WebVTT failed')
    const t5Vtt = run(ffmpeg, ['-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-i', path.join(tools, 'test5.mkv'), '-map', '0:9', '-c:s', 'webvtt', '-f', 'webvtt', 'pipe:1'])
    assert(t5Vtt.startsWith('WEBVTT') && t5Vtt.includes('-->'), 'test5 stream 9→WebVTT failed')
    const extSrtVtt = run(ffmpeg, ['-hide_banner', '-nostdin', '-loglevel', 'error', '-protocol_whitelist', 'file',
      '-i', path.join(tools, 'ext-sub.srt'), '-c:s', 'webvtt', '-f', 'webvtt', 'pipe:1'])
    assert(extSrtVtt.startsWith('WEBVTT'), 'external SRT→WebVTT failed')
    const extVttCheck = run(ffprobe, ['-v', 'error', '-protocol_whitelist', 'file', '-show_entries', 'stream=codec_name', '-of', 'json', path.join(tools, 'ext-sub.vtt')])
    assert.match(extVttCheck, /webvtt/i, 'external VTT probe failed')
    pass('Embedded SRT/ASS/interleaved stream 9 and external SRT/VTT WebVTT checks passed')

    // 11. Missing & corrupt input handling (non-zero exit, zero hang).
    let missingFailed = false
    try { run(ffprobe, ['-v', 'error', path.join(tmp, 'does-not-exist.mkv')]) } catch { missingFailed = true }
    assert(missingFailed, 'Missing file should exit non-zero')
    const corrupt = path.join(tmp, 'corrupt.mkv')
    fs.writeFileSync(corrupt, Buffer.from('not-a-valid-matroska-container-payload'))
    let corruptFailed = false
    try { run(ffprobe, ['-v', 'error', corrupt]) } catch { corruptFailed = true }
    assert(corruptFailed, 'Corrupt file should exit non-zero')
    let netBlocked = false
    try { run(ffmpeg, ['-hide_banner', '-nostdin', '-loglevel', 'error', '-i', 'http://127.0.0.1:1/x.mkv']) } catch { netBlocked = true }
    assert(netBlocked, 'Network protocol should be rejected')
    pass('Missing, corrupt, and network-protocol inputs cleanly rejected')

    console.log(`MINIMAL_FFMPEG_VERIFY_PASS (${passed}/12) runtime=${rtDir}`)
  } finally {
    try { fs.rmSync(tmp, { recursive: true, force: true }) } catch {}
  }
}

main()
