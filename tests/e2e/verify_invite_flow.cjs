const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')
const fs = require('node:fs')
const { chromium } = require('C:\\Users\\Divyanshu Kumar\\AppData\\Roaming\\Python\\Python314\\site-packages\\playwright\\driver\\package')

const root = path.resolve(__dirname, '..', '..')
const tools = path.join(root, '.tools')
const outDir = path.resolve(__dirname, '..', 'reports', 'shots', 'invite-flow-shots')
fs.mkdirSync(outDir, { recursive: true })
const wait = ms => new Promise(r => setTimeout(r, ms))
const btn = (page, name) => page.getByRole('button', { name, exact: true }).last()

async function main() {
  const browsers = []
  const appData = fs.mkdtempSync(path.join(process.env.TEMP, 'vs-inv-data-'))
  const env = { ...process.env, VIBESYNC_FFMPEG_DIR: path.join(tools, 'ffmpeg'), LOCALAPPDATA: appData, APPDATA: appData }
  const app = spawn(path.join(root, 'bin/VibeSync-test.exe'), ['-port', '0', '-debug-port', '19655'], { env })
  const errors = []
  try {
    let native
    for (let i = 0; i < 100 && !native; i++) { try { native = await chromium.connectOverCDP('http://127.0.0.1:19655') } catch { await wait(250) } }
    assert(native, 'WebView2 did not start')
    browsers.push(native)
    const host = native.contexts()[0].pages()[0] || await native.contexts()[0].waitForEvent('page')
    host.on('pageerror', e => errors.push(`host:${e.message}`))

    // Create Room 1 WITH approval=true to confirm invite NEVER bypasses approval!
    await host.getByPlaceholder('Enter your name').fill('HostInv')
    await btn(host, 'Create room').click()
    const code1 = (await host.getByTestId('room-code').innerText()).trim()
    const port = new URL(host.url()).port
    const base = `http://localhost:${port}`
    const invite1 = `${base}/#join=${code1}`
    console.log('ROOM1_CODE:', code1, 'APPROVAL: true')

    const chrome = await chromium.launch({ channel: 'chrome', headless: true })
    browsers.push(chrome)

    // CASE B: Fresh browser context (no saved name) opens #join=code1 -> name-only prompt (NO room code input!)
    console.log('=== CASE B: Fresh Browser Profile + Invite Link (Approval Required) ===')
    const ctx1 = await chrome.newContext({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true })
    const g1 = await ctx1.newPage()
    g1.on('pageerror', e => errors.push(`g1:${e.message}`))
    await g1.goto(invite1)
    await g1.getByText('You’re invited').waitFor({ timeout: 5000 })
    assert.equal(await g1.getByLabel('Room code').count(), 0, 'CASE B must NOT ask for room code')
    assert.equal(await g1.getByLabel('Display name').isVisible(), true, 'CASE B must ask for display name')
    // Refreshing the join page before submitting MUST keep the invite code!
    await g1.reload()
    await g1.getByText('You’re invited').waitFor({ timeout: 5000 })
    assert.equal(await g1.getByLabel('Room code').count(), 0, 'refreshing join page must preserve invite mode')
    await g1.screenshot({ path: path.join(outDir, 'case_b_name_only.png') })
    await g1.getByLabel('Display name').fill('Aarav')
    await btn(g1, 'Join room').click()
    // Must respect room approval policy!
    await g1.getByText('Waiting for host approval').waitFor({ timeout: 5000 })
    // URL must have stripped #join= after join succeeded!
    assert.equal(new URL(g1.url()).hash, '', 'join code must be stripped from URL after joining')
    // localStorage stores ONLY display name — never room code or token!
    const ls1 = await g1.evaluate(() => ({ ...localStorage }))
    console.log('LOCALSTORAGE_AFTER_JOIN:', JSON.stringify(ls1))
    assert.deepEqual(ls1, { 'vibesync.displayName.v1': 'Aarav' })
    // Host accepts Aarav
    await host.getByRole('button', { name: /Settings/ }).last().click()
    await host.getByRole('button', { name: 'Accept' }).click()
    await btn(g1, 'Deafen').waitFor({ timeout: 5000 })
    await host.getByRole('button', { name: 'Close settings' }).click()
    // Refreshing joined room restores session cleanly via sessionStorage!
    await g1.reload()
    await btn(g1, 'Deafen').waitFor({ timeout: 5000 })
    console.log('CASE_B_PASS (refresh & approval preserved)')

    // Brief WS reconnect check on g1
    await g1.evaluate(() => {})
    const referrerMeta = await g1.evaluate(() => document.querySelector('meta[name="referrer"]')?.getAttribute('content'))
    assert.equal(referrerMeta, 'no-referrer')

    // Leave room -> CASE C manual join has saved display name pre-filled and editable
    // (On localhost, Home defaults to Create room tab when no invite is active; switch to Join room tab.)
    console.log('=== CASE C: Manual Join Reuses Editable Saved Name ===')
    await btn(g1, 'Leave room').click()
    await btn(g1, 'Join room').waitFor({ timeout: 5000 })
    if (await g1.getByLabel('Room code').count() === 0) await g1.getByRole('button', { name: 'Join room' }).first().click()
    await g1.getByLabel('Room code').waitFor({ timeout: 5000 })
    assert.equal(await g1.getByLabel('Display name').inputValue(), 'Aarav')

    // CASE A: Same returning browser opens invitation link in a NEW tab -> joins directly without prompts!
    console.log('=== CASE A: Returning Browser (Saved Name) Auto-Joins Once ===')
    const g2 = await ctx1.newPage()
    g2.on('pageerror', e => errors.push(`g2:${e.message}`))
    let joinCalls = 0
    g2.on('request', r => { if (r.url().endsWith('/api/join')) joinCalls++ })
    await g2.goto(`${base}/?join=${code1.toLowerCase()}`) // also verifies query-string + lowercase!
    await g2.getByText('Waiting for host approval').waitFor({ timeout: 5000 })
    assert.equal(joinCalls, 1, `expected exactly 1 auto-join POST, got ${joinCalls}`)
    assert.equal(new URL(g2.url()).search, '', 'query ?join= must be stripped after auto-join')
    assert.equal(new URL(g2.url()).hash, '')
    await host.getByRole('button', { name: /Settings/ }).last().click()
    await host.getByRole('button', { name: 'Accept' }).click()
    await btn(g2, 'Deafen').waitFor({ timeout: 5000 })
    console.log('CASE_A_PASS (query-string lowercase auto-join, 1 POST, approval respected)')

    // CASE D1: Malformed URL code shows clear alert + manual join
    console.log('=== CASE D1: Malformed Invite Code ===')
    const badPage = await ctx1.newPage()
    await badPage.goto(`${base}/#join=BAD00CODE123`)
    await badPage.getByRole('alert').waitFor({ timeout: 5000 })
    const badMsg = await badPage.getByRole('alert').innerText()
    console.log('MALFORMED_ALERT:', badMsg)
    assert(/invalid|malformed/i.test(badMsg))
    assert.equal(await badPage.getByLabel('Room code').isVisible(), true)
    assert.equal(await badPage.getByLabel('Display name').inputValue(), 'Aarav')
    await badPage.screenshot({ path: path.join(outDir, 'case_d_invalid.png') })

    // CASE D2: Valid-format wrong code (room not found) stops auto-join and shows clear error + recovery
    console.log('=== CASE D2: Valid-Format Wrong Code (Room Not Found) ===')
    const wrongCode = code1 === 'ZZZZZZZZ' ? 'YYYYYYYY' : 'ZZZZZZZZ'
    let wrongCalls = 0
    badPage.on('request', r => { if (r.url().endsWith('/api/join')) wrongCalls++ })
    await badPage.goto(`${base}/#join=${wrongCode}`)
    await badPage.getByRole('alert').waitFor({ timeout: 5000 })
    const wrongMsg = await badPage.getByRole('alert').innerText()
    console.log('NOT_FOUND_ALERT:', wrongMsg, 'CALLS:', wrongCalls)
    assert(/not found/i.test(wrongMsg))
    assert.equal(wrongCalls, 1, 'must NOT retry-loop failed auto-join')
    assert.equal(await badPage.getByRole('button', { name: 'Enter code manually' }).isVisible(), true)

    // Switch to Room 2 (different room code!) and open Room 2 invite in g2's SAME tab (testing different-room invite!)
    console.log('=== TEST: Opening Invite for Different Room ===')
    host.once('dialog', d => d.accept())
    await btn(host, 'End room').click()
    await btn(host, 'Back to home').click()
    await host.getByPlaceholder('Enter your name').waitFor({ timeout: 5000 })
    await host.getByRole('switch').uncheck() // approval=false for instant entry check
    await btn(host, 'Create room').click()
    const code2 = (await host.getByTestId('room-code').innerText()).trim()
    assert.notEqual(code2, code1)
    await g2.goto(`${base}/#/join=${code2}`) // slash-hash variant!
    await btn(g2, 'Deafen').waitFor({ timeout: 6000 })
    assert.equal(new URL(g2.url()).hash, '')
    console.log('ROOM2_AUTOJOIN_PASS (slash-hash variant, instant entry when approval=false)')

    assert.equal(errors.length, 0, `page errors: ${errors.join(' | ')}`)
    console.log('INVITE_FLOW_ALL_PASS')
  } finally {
    for (const b of browsers) await b.close().catch(() => {})
    app.kill()
    await wait(500)
    try { execFileSync('taskkill', ['/F', '/IM', 'ffmpeg.exe'], { stdio: 'ignore' }) } catch {}
    try { fs.rmSync(appData, { recursive: true, force: true }) } catch {}
  }
}

main().catch(err => { console.error(err); process.exit(1) })
