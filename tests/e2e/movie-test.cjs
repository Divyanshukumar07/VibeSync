// Optional native fixture/playback test used by desktop-test.cjs.
// Select the printed fixture path in the actual native Open Movie dialog.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict')
const {execFileSync}=require('node:child_process')
module.exports=async function(host,guest,browserGuest){
 const root=path.resolve(__dirname, '..', '..'),pages=[host.page,guest.page,browserGuest]
 const measure=()=>JSON.parse(execFileSync('powershell.exe',['-NoProfile','-ExecutionPolicy','Bypass','-File',path.join(root,'scripts/measure.ps1'),'-HostId',String(host.proc.pid),'-GuestId',String(guest.proc.pid)],{encoding:'utf8',windowsHide:true}))
 const idle=measure()
 const cached=path.join(root,'.tools/movie.mp4')
 const fixture=fs.existsSync(cached)?{mime:'video/mp4;codecs=avc1.42E01E,mp4a.40.2',bytes:Array.from(fs.readFileSync(cached))}:await host.page.evaluate(async()=>{
  const mime=['video/mp4;codecs=avc1.42E01E,mp4a.40.2','video/webm;codecs=vp8,opus'].find(m=>MediaRecorder.isTypeSupported(m))
  if(!mime) throw Error('No fixture encoder available')
  const canvas=document.createElement('canvas');canvas.width=1280;canvas.height=720
  const context=canvas.getContext('2d'),audio=new AudioContext(),destination=audio.createMediaStreamDestination(),tone=audio.createOscillator(),gain=audio.createGain()
  gain.gain.value=.02;tone.connect(gain).connect(destination);tone.start();await audio.resume()
  const stream=canvas.captureStream(24);destination.stream.getAudioTracks().forEach(t=>stream.addTrack(t))
  const recorder=new MediaRecorder(stream,{mimeType:mime,videoBitsPerSecond:2500000}),chunks=[]
  recorder.ondataavailable=e=>chunks.push(e.data)
  const ended=new Promise(resolve=>recorder.onstop=resolve)
  let frame=0;const interval=setInterval(()=>{context.fillStyle=`hsl(${frame++%360},70%,35%)`;context.fillRect(0,0,1280,720);context.fillStyle='white';context.font='56px sans-serif';context.fillText('VibeSync local playback '+frame,80,360)},1000/24)
  recorder.start();await new Promise(r=>setTimeout(r,20000));recorder.stop();await ended;clearInterval(interval);stream.getTracks().forEach(t=>t.stop());tone.stop();await audio.close()
  return {mime,bytes:Array.from(new Uint8Array(await new Blob(chunks).arrayBuffer()))}
 })
 const file=path.join(root,'.tools','movie.'+(fixture.mime.includes('mp4')?'mp4':'webm'));fs.writeFileSync(file,Buffer.from(fixture.bytes))
 console.log('SELECT_NATIVE_FIXTURE '+file+' '+fixture.mime+' '+fixture.bytes.length+' bytes')
 await host.page.getByRole('button',{name:'Open Movie',exact:true}).click()
 await host.page.locator('video').waitFor({timeout:600000})
 const network=[]
 for(const page of pages){
  const entry={bytes:0,responses:0};network.push(entry)
  const cdp=await page.context().newCDPSession(page);await cdp.send('Network.enable')
  const ids=new Set();cdp.on('Network.responseReceived',e=>{if(e.response.url.includes('/movie/')){ids.add(e.requestId);entry.responses++}})
  cdp.on('Network.dataReceived',e=>{if(ids.has(e.requestId))entry.bytes+=e.dataLength})
  await page.locator('video').waitFor()
  await page.evaluate(async()=>{const v=document.querySelector('video');v.muted=true;v.loop=true;window.movieStalls=0;v.addEventListener('waiting',()=>window.movieStalls++);await v.play()})
  await page.waitForFunction(()=>document.querySelector('video').currentTime>1)
  await page.evaluate(()=>{document.querySelector('video').currentTime=8})
  await page.waitForFunction(()=>document.querySelector('video').currentTime>=8 && !document.querySelector('video').seeking)
 }
 const before=network.map(n=>n.bytes),started=Date.now(),playing=measure(),seconds=(Date.now()-started)/1000
 const sampleMbps=network.map((n,i)=>(n.bytes-before[i])*8/seconds/1000000)
 const states=[];for(const page of pages)states.push(await page.evaluate(()=>{const v=document.querySelector('video');return {time:v.currentTime,readyState:v.readyState,error:v.error?.code||null,waitingEvents:window.movieStalls,frames:v.getVideoPlaybackQuality().totalVideoFrames,dropped:v.getVideoPlaybackQuality().droppedVideoFrames}}))
 assert(states.every(s=>s.error===null&&s.frames>0))
 const result={fixture:{mime:fixture.mime,bytes:fixture.bytes.length,width:1280,height:720,seconds:20},idle,playing,states,network,sampleMbps,measurementSeconds:seconds,note:'Synthetic local 720p fixture. Network counts start before play and include seek/setup; not sustained physical LAN throughput. Sample Mbps covers the measured playback interval. Includes one native and one browser viewer.'}
 fs.writeFileSync(path.join(root,'.tools/movie-results.json'),JSON.stringify(result,null,2));console.log('PASS native picker, host + two viewers decoding and seeking; results saved to .tools/movie-results.json')
 for(const page of pages)await page.evaluate(()=>document.querySelector('video').pause())
}
