const results = document.getElementById('results')
const retry = document.getElementById('retry')
if (new URLSearchParams(location.search).has('desktop')) document.querySelector('a[href="/"]').href = '/?desktop=1'
function line(text) {
  const item = document.createElement('li')
  item.textContent = text
  results.append(item)
}
async function check() {
  retry.disabled = true
  results.replaceChildren()
  line('Page and local assets loaded from ' + location.origin)
  line('Secure browser context — ' + (window.isSecureContext ? 'available' : 'unavailable on this HTTP LAN address'))
  try {
    const res = await fetch('/api/health', { signal: AbortSignal.timeout(5000), cache: 'no-store' })
    const data = await res.json()
    line(res.ok && data.service === 'VibeSync' && data.status === 'ok' ? 'HTTP API — reachable' : 'HTTP API — check failed (' + res.status + ')')
  } catch { line('HTTP API — unreachable or timed out') }
  await new Promise(resolve => {
    const ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/probe')
    let finished = false
    const done = text => {
      if (finished) return
      finished = true
      clearTimeout(timer)
      line(text)
      ws.close()
      resolve()
    }
    const timer = setTimeout(() => done('WebSocket — timed out'), 5000)
    ws.onmessage = event => {
      try {
        const value = JSON.parse(event.data)
        done(value.status === 'ok' && value.transport === 'websocket' ? 'WebSocket — reachable' : 'WebSocket — unexpected response')
      } catch { done('WebSocket — invalid response') }
    }
    ws.onerror = ws.onclose = () => done('WebSocket — connection failed')
  })
  retry.disabled = false
}
retry.addEventListener('click', check)
void check()
