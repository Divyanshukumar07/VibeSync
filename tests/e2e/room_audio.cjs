// Run via node tests/e2e/verify_multilingual_audio.cjs --room.
// Uses the same real file picker, FFT analyser, process checks and cleanup as Phase 3A.
const assert = require('node:assert/strict')
const { selectSubOption, getSelectedSubValue, isSubDisabled } = require('../helpers/subtitleMenu.cjs')
const path = require('node:path')
const { execFileSync } = require('node:child_process')

module.exports = async ({ host, appData, tools, mlDir, joinGuest, openMovie, setMediaMode,
  ensureSettingsOpen, closeSettings, waitVideoReady, measureAudio, seekTo, wait, trackFFmpeg, view }) => {
  const file = path.join(appData, 'room.mkv')
  // tri_mixed has a 740 Hz Hindi track. Substitute 880 Hz for the requested matrix.
  const ff = path.join(tools, 'ffmpeg', 'bin', 'ffmpeg.exe')
  execFileSync(ff, ['-v','error','-stream_loop','3','-i',path.join(mlDir,'tri_mixed.mkv'),
    '-f','lavfi','-i','sine=frequency=880:sample_rate=48000:duration=120',
    '-map','0:v','-map','0:a:0','-map','1:a','-map','0:a:2','-map','0:s','-c','copy','-c:a:1','eac3',
    '-metadata:s:a:1','language=hin','-metadata:s:a:1','title=Hindi','-disposition:a:0','default',file])
  const next = path.join(appData,'replacement.mkv')
  execFileSync(ff,['-v','error','-i',path.join(mlDir,'dual_eac3.mkv'),'-map','0','-c','copy',
    '-disposition:a:0','0','-disposition:a:1','default',next])
  const mine = p => p.getByTestId('audio-language-select')
  const select = (p,id) => mine(p).selectOption(id)
  const mode = value => setMediaMode(host,value,({
    'audio-only': /Different Audio Only/i, 'enable-both': /Enable Both/i,
    'subtitles-only': /Subtitles Only/i, 'disable-both': /Disable Both/i,
  })[value])
  const player = name => host.getByRole('button',{name,exact:true}).dispatchEvent('click')
  const errors = [], metrics = [], watched = new Set()
  let requests = 0, missedLock = false, revoked = 0, replacing = false
  const disconnected = new Set(), rejected = []
  let peak = 0
  // Report local decoder ranges separately from source time on a failed switch.
  async function decode(p, hz) {
    try {
      return await measureAudio(p,hz,30)
    } catch (err) {
      console.error('DECODE', errors, await p.evaluate(()=>{
        const v=document.querySelector('video')
        return {
          local:v.currentTime, source:document.querySelector('[aria-label="Seek movie"]').value,
          seeking:v.seeking, ready:v.readyState, waits:window.stalls,
          buffered:Array.from({length:v.buffered.length},(_,i)=>[v.buffered.start(i),v.buffered.end(i)]),
          assets:performance.getEntriesByType('resource').filter(e=>e.name.includes('/compat/'))
            .slice(-15).map(e=>new URL(e.name).pathname.split('/').pop())
        }
      }))
      throw err
    }
  }
  const watch = async p => {
    if (!watched.has(p)) {
      watched.add(p)
      p.on('response',r => {
        if (!r.url().includes('/compat/') || r.url().includes('probe=denied')) return
        requests++
        const asset=new URL(r.url()).pathname.split('/').pop()
        if (r.status()<400) return
        const reason = disconnected.has(p) && r.status()===403 ? 'disconnected'
          : replacing && r.url().includes('/movie/'+initial.id+'/') && [403,409].includes(r.status()) ? 'previous movie'
          : missedLock && p===pages[3] && asset.startsWith('a2') && r.status()===403 ? 'revoked' : ''
        if (reason) {
          if (reason==='revoked') revoked++
          rejected.push([reason,r.status(),asset])
        } else errors.push([r.status(),asset,r.headers()['retry-after'],pages.indexOf(p),metrics.length])
      })
      p.on('pageerror',e=>errors.push(e.message))
    }
    await p.evaluate(() => {
      window.stalls = 0
      window.element = document.querySelector('video')
      window.element.addEventListener('waiting', () => window.stalls++)
    })
  }
  async function setDefault(id) {
    const before = view()
    await ensureSettingsOpen(host)
    await host.getByTestId('room-audio-select').selectOption(id)
    await host.waitForFunction(id => document.querySelector('[data-testid=room-audio-select]')?.value === id,id)
    await host.waitForFunction(id => document.querySelector('[data-testid=player-room-audio-select]')?.value === id,id)
    await closeSettings(host)
    assert.equal(view().movie.compat.defaultAudioTrackId,id)
    assert.deepEqual(view().playback,before.playback)
    assert.equal(view().movie.compat.generation,before.movie.compat.generation)
  }
  await openMovie(host,file)
  await waitVideoReady(host)
  const { page:a } = await joinGuest('Follower')
  await waitVideoReady(a)
  await Promise.all([host,a].map(watch))
  const pages = [host,a]
  const initial = view().movie
  const gen = initial.compat.generation
  const verify = async (name,tones,ids,start=Date.now()) => {
    const decodes = await Promise.all(pages.map((p,i)=>decode(p,tones[i])))
    const ms=Date.now()-start
    assert.deepEqual(decodes.map(d=>d.selectedValue),ids,name)
    assert.equal(view().movie.compat.generation,gen)
    await wait(350)
    const samples = await Promise.all(pages.map(p=>p.evaluate(()=>{
      const v=document.querySelector('video')
      // The position slider, unlike element.currentTime, includes the sliding playlist origin.
      return { t:Number(document.querySelector('[aria-label="Seek movie"]').value), frames:v.getVideoPlaybackQuality().totalVideoFrames, stalls:window.stalls,
        same:v===window.element, error:v.error?.code, playing:!v.paused }
    })))
    assert(samples.every(s=>s.same && s.frames>0 && !s.error && s.playing),JSON.stringify(samples))
    const times=samples.map(s=>s.t)
    const spread=+(Math.max(...times)-Math.min(...times)).toFixed(3)
    const cache=await host.evaluate(async()=> (await (await fetch('/api/cache',{signal:AbortSignal.timeout(5000)})).json()).usedBytes)
    peak=Math.max(peak,cache)
    const row={name,hz:decodes.map(d=>d.hz),ms,spread,requests,frames:samples.map(s=>s.frames),waiting:samples.map(s=>s.stalls)}
    metrics.push(row)
    console.log('FFT',JSON.stringify(row))
    assert(spread<1.5)
  }
  await player('Play')
  await verify('initial',[440,440],['',''])
  trackFFmpeg()
  let start=Date.now()
  await setDefault('a1')
  await verify('Hindi locked',[880,880],['',''],start)
  const { page:b }=await joinGuest('English')
  const { page:c }=await joinGuest('Japanese',{viewport:{width:412,height:915},isMobile:true,hasTouch:true})
  pages.push(b,c)
  await Promise.all([b,c].map(async p=>{await waitVideoReady(p);await watch(p)}))
  const follow=['','','','']
  const all=f=>Array(4).fill(f)
  await verify('late join',all(880),follow)
  assert.equal(await c.getByTestId('player-room-audio-select').count(),0)
  await ensureSettingsOpen(c)
  assert.match(await c.getByTestId('room-audio-default').innerText(),/Hindi/)
  assert.equal(await c.getByTestId('room-audio-select').count(),0)
  await closeSettings(c)
  await c.evaluate(async()=>{
    // Capture the real application's listener and replay stale completion events after destruction.
    const url=performance.getEntriesByType('resource').find(e=>e.name.includes('/hls-')).name
    const Hls=(await import(url)).default
    const on=Hls.prototype.on
    Hls.prototype.on=function(event,fn,...rest){
      if(event===Hls.Events.AUDIO_TRACK_SWITCHED && rest.length===0 && !window.late) window.late=()=>fn(event,{id:2})
      return on.call(this,event,fn,...rest)
    }
  })
  async function reconnect(p) {
    disconnected.add(p)
    await p.evaluate(()=>{ window.oldSocket=window.live; window.live.close(4000,'test reconnect') })
    await p.waitForFunction(()=>window.oldSocket!==window.live && window.live.readyState===1)
    await p.getByText(/Reconnecting to room/i).waitFor({state:'hidden'})
    disconnected.delete(p)
  }
  await reconnect(a)
  await verify('reconnect Hindi',all(880),follow)
  await mode('enable-both')
  await select(b,'a0')
  await select(c,'a2')
  await selectSubOption(a, 'emb:0')
  await b.getByLabel('Movie volume').evaluate(el=>{
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,'0.4')
    el.dispatchEvent(new Event('change',{bubbles:true}))
  })
  await verify('overrides',[880,880,440,1046],['','','a0','a2'])
  start=Date.now()
  await setDefault('a2')
  await verify('Japanese default',[1046,1046,440,1046],['','','a0','a2'],start)
  assert.equal(await getSelectedSubValue(a), 'emb:0')
  assert.equal(await b.locator('video').evaluate(v=>v.volume),0.4)
  await select(host,'a0')
  await verify('host personal',[440,1046,440,1046],['a0','','a0','a2'])
  assert.equal(view().movie.compat.defaultAudioTrackId,'a2')
  await select(b,'')
  // Host quick control on player updates the exact same authoritative room default.
  const quickBefore = view()
  await host.getByTestId('player-room-audio-select').selectOption('a0')
  await host.waitForFunction(() => document.querySelector('[data-testid=player-room-audio-select]')?.value === 'a0')
  assert.equal(view().movie.compat.defaultAudioTrackId, 'a0')
  assert.deepEqual(view().playback, quickBefore.playback)
  assert.equal(view().movie.compat.generation, quickBefore.movie.compat.generation)
  await verify('quick host player default', [440, 440, 440, 1046], ['a0', '', '', 'a2'])
  await c.evaluate(()=>window.late())
  start=Date.now()
  await mode('disable-both')
  await c.evaluate(()=>window.late())
  await verify('locked',all(440),follow,start)
  assert(await isSubDisabled(a))
  const codes=await c.evaluate(async()=>{
    const master=performance.getEntriesByType('resource').find(e=>e.name.includes('index.m3u8')).name
    return Promise.all(['a1.m3u8','a2-init-0.mp4','a2-seg-00000.m4s'].map(async f=>(await fetch(master.replace('index.m3u8',f)+'&probe=denied')).status))
  })
  assert.deepEqual(codes,[403,403,403])
  await mode('enable-both')
  await c.evaluate(()=>window.late())
  await verify('unlocked',all(440),follow)
  await wait(900)
  await verify('still following',all(440),follow)
  await select(c,'a2')
  await verify('manual Japanese',[440,440,440,1046],['','','','a2'])
  for(const [width,height] of [[412,915],[915,412],[800,360]]){
    await c.setViewportSize({width,height})
    await wait(250)
    const fits=await c.evaluate(()=>[document.querySelector('[data-testid=audio-language-select]'),document.querySelector('[aria-label="Room fullscreen"]')].every(el=>{
      const r=el.getBoundingClientRect()
      return r.width>0 && r.left>=0 && r.right<=innerWidth+1
    }))
    assert(fits,'clipping at '+width)
  }
  await player('Pause')
  await host.waitForFunction(()=>document.querySelector('video').paused)
  // A backward seek outside the sliding window would intentionally change generation.
  const target = Math.ceil(view().playback.position)+3
  await seekTo(host,target)
  await host.waitForFunction(n=>Math.abs(Number(document.querySelector('[aria-label="Seek movie"]').value)-n)<0.2,target,{timeout:7000}).catch(async err=>{
    const {generation,windowStart,windowEnd,offset}=view().movie.compat
    console.error('SEEK',target,view().playback,{generation,windowStart,windowEnd,offset},await host.locator('video').evaluate(v=>[v.currentTime,v.paused,v.readyState,v.seeking]))
    throw err
  })
  await mode('subtitles-only')
  await setDefault('a1')
  await mode('audio-only')
  await Promise.all(pages.map(waiting=>waitVideoReady(waiting)))
  await Promise.all(pages.map(p=>p.waitForFunction(n=>{
    const v=document.querySelector('video')
    return v.paused && !v.seeking && v.readyState>=2 && Math.abs(Number(document.querySelector('[aria-label="Seek movie"]').value)-n)<0.2
  },target,{timeout:5000}).catch(async err=>{
    console.error('PAUSED',view().playback,await p.locator('video').evaluate(v=>[v.currentTime,v.paused,v.readyState]))
    throw err
  })))
  await player('Play')
  await verify('paused lock seek Hindi unlock',all(880),follow)
  await select(c,'a2')
  await decode(c,1046)
  // Simulate a coalesced notification: only the re-enabled policy reaches React.
  await c.evaluate(()=>{window.skipLocked=true})
  missedLock=true
  await mode('disable-both')
  await mode('enable-both')
  await verify('missed lock',all(880),follow)
  missedLock=false
  await reconnect(c)
  await verify('reconnected after lock',all(880),follow)
  disconnected.add(c)
  await c.reload()
  disconnected.delete(c)
  await waitVideoReady(c)
  await watch(c)
  await verify('reload',all(880),follow)
  // Exercise recovery after the old audio has been flushed. Hold only
  // the first Japanese playlist. A one-track master can still load normally.
  let release
  const held = new Promise(resolve=>{release=resolve})
  let retries = 0
  c.on('request',r=>{
    if (new URL(r.url()).searchParams.get('audio')==='a2') retries++
  })
  await c.route(/\/a2\.m3u8(\?|$)/, async route=>{
    await held
    await route.abort().catch(()=>{})
  },{times:1})
  start=Date.now()
  await select(c,'a2')
  try {
    const recovered=await decode(c,1046)
    console.log('SWITCH_RECOVERY',JSON.stringify({hz:recovered.hz,ms:Date.now()-start,retries}))
    assert.equal(retries,1)
  } finally { release() }
  await verify('recovered Japanese',[880,880,880,1046],['','','','a2'])
  await setDefault('a0')
  replacing=true
  await openMovie(host,next)
  for(const p of pages) await p.waitForFunction(()=>document.querySelector('video')!==window.element)
  await Promise.all(pages.map(p=>waitVideoReady(p)))
  assert.notEqual(view().movie.id,initial.id)
  assert.equal(view().movie.compat.defaultAudioTrackId,'a1')
  await Promise.all(pages.map(p=>p.evaluate(()=>{
    if (window.element===document.querySelector('video')) throw Error('stale movie element')
    window.element=document.querySelector('video')
  })))
  await player('Play')
  await verify('replacement',all(880),follow)
  console.log('ROOM_AUDIO',JSON.stringify({gen,after:view().movie.compat.generation,codes,peak,requests,revoked,rejected,errors,rows:metrics.length}))
  assert.deepEqual(errors,[])
}
