import { desktop, post } from './client'

let stateRequest = 0
async function refreshNativeState() {
  const request = ++stateRequest
  const state = await post<{ fullscreen: boolean }>('desktop/fullscreen-state')
  if (request === stateRequest) document.documentElement.classList.toggle('native-fullscreen', state.fullscreen)
}

export async function toggleFullscreen() {
  if (desktop) { await post('desktop/fullscreen'); await refreshNativeState(); return }
  if (document.fullscreenElement) { await document.exitFullscreen(); return }
  const watchRoom = document.querySelector<HTMLElement>('.watch-shell') ?? document.querySelector<HTMLElement>('.movie') ?? document.documentElement
  try {
    await watchRoom.requestFullscreen({ navigationUI: 'hide' })
  } catch {
    await watchRoom.requestFullscreen()
  }
}

export function restoreNativeFullscreen() {
  let timer = 0
  const refresh = () => {
    if (!desktop) return
    window.clearTimeout(timer)
    timer = window.setTimeout(() => void refreshNativeState().catch(() => {}), 100)
  }
  refresh()
  window.addEventListener('resize', refresh)
  window.addEventListener('focus', refresh)
  function escape(event: KeyboardEvent) {
    if (event.key !== 'Escape') return
    if (desktop && document.documentElement.classList.contains('native-fullscreen')) void post('desktop/fullscreen-exit').then(refreshNativeState).catch(() => {})
    else if (document.fullscreenElement) void document.exitFullscreen().catch(() => {})
  }
  window.addEventListener('keydown', escape)
  return () => {
    window.clearTimeout(timer)
    window.removeEventListener('resize', refresh)
    window.removeEventListener('focus', refresh)
    window.removeEventListener('keydown', escape)
  }
}
