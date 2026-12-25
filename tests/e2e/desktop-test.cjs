// Native WebView2 regression test. Build VibeSync-test.exe with main.testMode=true.
// PLAYWRIGHT_MODULE points to an installed Playwright module. No Chromium launch
// is used for the two desktop windows.
const assert = require('node:assert/strict')
const path = require('node:path')
const { spawn, execFileSync } = require('node:child_process')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')
const root = path.resolve(__dirname, '..', '..')
const apps = [], browsers = []
const failures = []
const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
const button = (page,name)=>page.getByRole('button',{name,exact:true}).last().click()
const visible = (page,text)=>page.getByText(text,{exact:true}).first().waitFor()
async function launch(debugPort,port=0) {
 const proc=spawn(path.join(root,'bin/VibeSync-test.exe'),['-port',String(port),'-debug-port',String(debugPort)],{windowsHide:false})
 apps.push(proc)
 let logs=''
 proc.stdout.on('data',d=>logs+=d)
 proc.stderr.on('data',d=>logs+=d)
 let browser
 for(let n=0;n<100;n++) {
  if(proc.exitCode!==null) throw Error('Native app exited '+logs)
  try {browser=await chromium.connectOverCDP('http://127.0.0.1:'+debugPort);break} catch {await wait(250)}
 }
 if(!browser) throw Error('WebView2 debug endpoint unavailable '+logs)
 browsers.push(browser)
 let page
 for(let n=0;n<80;n++) {
  page=browser.contexts().flatMap(c=>c.pages())[0]
  if(page && page.url().includes('desktop=1')) break
  await wait(250)
 }
 if(!page) throw Error('Native page unavailable')
 page.setDefaultTimeout(15000)
 page.on('pageerror',err=>failures.push(err.message))
 page.on('request',r=>{
  if(!r.url().startsWith(new URL(page.url()).origin)) failures.push('External app request')
 })
 await page.getByPlaceholder('Enter your name').waitFor()
 return {page,proc}
}
function closeApp(proc) {
 if(proc.exitCode!==null) return
 console.log(execFileSync('powershell.exe',['-NoProfile','-Command',`$p=Get-Process -Id ${proc.pid} -ErrorAction Stop; if ($p.ProcessName -ne 'VibeSync-test') {throw 'Unexpected test process'}; $p.Refresh(); [pscustomobject]@{Title=$p.MainWindowTitle;Handle=$p.MainWindowHandle;CloseRequested=$p.CloseMainWindow()} | ConvertTo-Json -Compress`],{windowsHide:true,encoding:'utf8'}).trim())
}
function maximizeApp(proc) {
 execFileSync('powershell.exe',['-NoProfile','-Command',`Add-Type -TypeDefinition 'using System; using System.Runtime.InteropServices; public class VibeWindow { [DllImport("user32.dll")] public static extern bool ShowWindowAsync(IntPtr handle, int command); }'; $p=Get-Process -Id ${proc.pid}; if ($p.ProcessName -ne 'VibeSync-test') {throw 'Unexpected test process'}; $null=[VibeWindow]::ShowWindowAsync($p.MainWindowHandle,3)`],{windowsHide:true})
}
async function run(){
 try{
  const host=await launch(19222)
  // Deliberately request the host's occupied port to exercise the fallback.
  const guest=await launch(19223,Number(new URL(host.page.url()).port))
  assert.notEqual(new URL(host.page.url()).port,new URL(guest.page.url()).port)
  console.log('PASS occupied-port fallback with two independent app instances')
  maximizeApp(host.proc)
  await host.page.waitForFunction(()=>window.innerWidth>=screen.availWidth-32)
  console.log('PASS native maximize and responsive viewport')
  await host.page.getByPlaceholder('Enter your name').fill('Desktop host')
  await button(host.page,'Create room')
  await visible(host.page,'Your room')
  const code=await host.page.locator('.invite strong').innerText()
  const link=await host.page.locator('.invite input').inputValue()
  assert.notEqual(new URL(host.page.url()).port,new URL(guest.page.url()).port)
  await button(guest.page,'Join room')
  await guest.page.getByPlaceholder('Enter your name').fill('Desktop guest')
  await guest.page.getByPlaceholder('8-character code').fill(code)
  // A missing room must expose a usable manual address field.
  await guest.page.getByPlaceholder('8-character code').fill('ZZZZZZZZ')
  await button(guest.page,'Join room')
  await guest.page.getByPlaceholder('192.168.1.5:8787').waitFor()
  await guest.page.getByPlaceholder('8-character code').fill(code)
  await button(guest.page,'Join room')
  let discovered=true
  try {await visible(guest.page,'Waiting for host approval')} catch {
   discovered=false
   console.log('Discovery did not find the room on this machine. Testing manual fallback.')
   await guest.page.getByPlaceholder('192.168.1.5:8787').fill(new URL(link).host)
   await button(guest.page,'Join room')
   await visible(guest.page,'Waiting for host approval')
  }
  console.log('PASS native host and guest waiting room; discovery='+discovered)
  if(process.env.VIBESYNC_REQUIRE_DISCOVERY==='1') assert(discovered,'LAN discovery was required for this run')
  const token=await guest.page.evaluate(()=>sessionStorage.getItem('vibesync.guest.v1'))
  await guest.page.addInitScript(()=>{
   window.__vibeSockets=[]
   window.WebSocket=class extends WebSocket {
    constructor(...args){super(...args);window.__vibeSockets.push(this)}
   }
  })
  await guest.page.reload()
  await visible(guest.page,'Waiting for host approval')
  assert.equal(await guest.page.locator('li').count(),0)
  await button(host.page,'Fullscreen')
  await host.page.waitForFunction(()=>window.innerHeight>=screen.height-4)
  await button(host.page,'Accept')
  await visible(guest.page,'In the room')
  const own=await guest.page.locator('li').filter({hasText:'Desktop guest'}).innerText()
  await guest.page.reload()
  await visible(guest.page,'In the room')
  assert.equal(await guest.page.evaluate(()=>sessionStorage.getItem('vibesync.guest.v1')),token)
  assert.equal(await guest.page.locator('li').filter({hasText:'Desktop guest'}).innerText(),own)
  await guest.page.evaluate(()=>window.__vibeSockets.find(s=>s.readyState===WebSocket.OPEN).close())
  await guest.page.waitForFunction(()=>window.__vibeSockets.length>1 && window.__vibeSockets.at(-1).readyState===WebSocket.OPEN)
  await visible(guest.page,'In the room')
  assert.equal(await guest.page.evaluate(()=>sessionStorage.getItem('vibesync.guest.v1')),token)
  assert.equal(await guest.page.locator('li').filter({hasText:'Desktop guest'}).innerText(),own)
  console.log('PASS native guest socket reconnection preserves identity')
  await host.page.reload()
  await visible(host.page,'Your room')
  assert.equal(await host.page.locator('.invite strong').innerText(),code)
  console.log('PASS native pending/admitted refresh, host recovery and approval in fullscreen')
  await button(host.page,'Fullscreen')
  await host.page.waitForFunction(()=>window.innerHeight<screen.height-4)
  assert.equal(await host.page.locator('header').count(),1)
  await wait(500) // Allow the native window compositor to finish resizing.
  await host.page.screenshot({path:path.join(root,'.tools/desktop-host.png')})

  const external=await chromium.launch({headless:true,executablePath:process.env.VIBESYNC_BROWSER})
  browsers.push(external)
  const browserGuest=await external.newPage()
  await browserGuest.goto(link)
  await browserGuest.getByPlaceholder('Enter your name').fill('Browser guest')
  await button(browserGuest,'Join room')
  await visible(browserGuest,'Waiting for host approval')
  await button(host.page,'Reject')
  await visible(browserGuest,'Request declined')
  await button(browserGuest,'Back to home')
  await host.page.getByRole('switch').click()
  await visible(host.page,'New guests enter immediately.')
  await browserGuest.getByPlaceholder('Enter your name').fill('Browser guest')
  await button(browserGuest,'Join room')
  await visible(browserGuest,'In the room')
  await visible(guest.page,'Browser guest')
  console.log('PASS external browser rejection and direct admission to native host')

  // Native guest rejection and manual address retry.
  await button(guest.page,'Leave room')
  await guest.page.getByPlaceholder('Enter your name').waitFor()
  await host.page.getByRole('switch').click()
  await button(guest.page,'Join room')
  await guest.page.getByPlaceholder('Enter your name').fill('Desktop retry')
  await guest.page.getByPlaceholder('8-character code').fill(code)
  await button(guest.page,'Enter LAN address manually')
  await guest.page.getByPlaceholder('192.168.1.5:8787').fill(new URL(link).host)
  await button(guest.page,'Join room')
  await visible(guest.page,'Waiting for host approval')
  await button(host.page,'Reject')
  await visible(guest.page,'Request declined')
  await button(guest.page,'Back to home')
  await host.page.getByRole('switch').click()
  await button(guest.page,'Join room')
  await guest.page.getByPlaceholder('Enter your name').fill('Desktop guest')
  await guest.page.getByPlaceholder('8-character code').fill(code)
  await button(guest.page,'Enter LAN address manually')
  await guest.page.getByPlaceholder('192.168.1.5:8787').fill(new URL(link).host)
  await button(guest.page,'Join room')
  await visible(guest.page,'In the room')
  console.log('PASS native rejection, leave, manual LAN join and direct admission')

  // Leave measurement to a read-only PowerShell sampler while the room is idle.
  if(process.env.VIBESYNC_MOVIE_TEST==='1') await require('./movie-test.cjs')(host,guest,browserGuest)
  console.log('MEASURE_PIDS '+host.proc.pid+' '+guest.proc.pid)
  if(process.env.VIBESYNC_MEASURE==='1') {
   const result=execFileSync('powershell.exe',['-NoProfile','-ExecutionPolicy','Bypass','-File',path.join(root,'scripts/measure.ps1'),'-HostId',String(host.proc.pid),'-GuestId',String(guest.proc.pid)],{windowsHide:true,encoding:'utf8'})
   console.log(result)
  }

  host.page.once('dialog',d=>d.accept())
  await button(host.page,'End room')
  await visible(guest.page,'Room closed')
  await visible(browserGuest,'Room closed')
  await guest.page.reload()
  await guest.page.getByPlaceholder('Enter your name').waitFor()
  assert.equal(await guest.page.evaluate(()=>sessionStorage.getItem('vibesync.guest.v1')),null)
  assert.deepEqual(failures,[])
  closeApp(host.proc);closeApp(guest.proc)
  for(let n=0;n<40 && apps.some(p=>p.exitCode===null);n++) await wait(250)
  assert(apps.every(p=>p.exitCode!==null),'Native window closure left a server process alive')
  console.log('PASS room closure and native window/server shutdown')
 } finally {
  for(const b of browsers) {try{await b.close()}catch{}}
  for(const p of apps) if(p.exitCode===null) p.kill()
 }
}
run().catch(e=>{console.error(e);process.exitCode=1})
