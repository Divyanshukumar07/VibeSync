const labels: Record<string, string> = {
  'V_MPEG4/ISO/AVC': 'H.264', 'V_MPEGH/ISO/HEVC': 'HEVC', V_VP8: 'VP8', V_VP9: 'VP9', V_AV1: 'AV1',
  'V_MPEG4/ISO/ASP': 'MPEG-4 Part 2', 'V_MS/VFW/FOURCC/MP42': 'Microsoft MPEG-4 v2 (MP42)',
  'V_MS/VFW/FOURCC/DIVX': 'DivX', 'V_MS/VFW/FOURCC/XVID': 'Xvid',
  A_AAC: 'AAC', 'A_MPEG/L3': 'MP3', A_OPUS: 'Opus', A_VORBIS: 'Vorbis', A_FLAC: 'FLAC',
  A_AC3: 'AC-3', A_EAC3: 'E-AC-3', A_DTS: 'DTS', A_TRUEHD: 'TrueHD',
  V_avc1: 'H.264', V_avc3: 'H.264', V_hvc1: 'HEVC', V_hev1: 'HEVC', V_mp4v: 'MPEG-4 Visual',
  V_vp08: 'VP8', V_vp09: 'VP9', V_av01: 'AV1', V_MP42: 'Microsoft MPEG-4 v2 (MP42)',
  'A_ec-3': 'E-AC-3', 'A_ac-3': 'AC-3', A_dtsc: 'DTS', A_dtse: 'DTS Express',
  A_dtsh: 'DTS-HD', A_dtsl: 'DTS-HD MA', A_Opus: 'Opus', A_fLaC: 'FLAC',
  A_mp4a: 'Unidentified MP4 audio', A_MPEG: 'MPEG audio', 'A_.mp3': 'MP3',
}

function label(id: string) {
  if (/^V_avc[13]\./.test(id)) return 'H.264'
  if (/^A_mp4a\.40\.(1|2|3|4|5|6|17|23|29|39)$/.test(id) || id.startsWith('A_AAC/')) return 'AAC'
  if (id.startsWith('A_DTS/')) return 'DTS'
  if (id.startsWith('A_AC3/')) return 'AC-3'
  return labels[id] ?? id
}

export function movieInfo(type: string, tracks?: string[]) {
  if (!tracks) return
  const codecs = (prefix: string) => [...new Set(tracks.filter(id => id.startsWith(prefix))
    .map(label))].join(' / ')
  const video = codecs('V_')
  const audio = codecs('A_')
  const subtitles = tracks.filter(id => id.startsWith('S_')).length
  const container = type === 'video/mp4' ? 'MP4' : type === 'video/webm' ? 'WebM' : 'MKV'
  const summary = [container, video, audio || 'No audio track'].join(' · ')
  return { video, audio, subtitles, summary }
}

// Decoder hints are local to this browser. Sample-entry strings are preferred
// when available. A family-level probe cannot guarantee profile support.
const probes: Record<string, string> = {
  'H.264': 'avc1.42E01E', HEVC: 'hvc1', VP9: 'vp9', VP8: 'vp8', AV1: 'av01.0.05M.08',
  AAC: 'mp4a.40.2', 'E-AC-3': 'ec-3', 'AC-3': 'ac-3', DTS: 'dtsc', 'DTS-HD': 'dtsh',
  'DTS-HD MA': 'dtsl', 'DTS Express': 'dtse', Opus: 'opus', Vorbis: 'vorbis', MP3: 'mp4a.6B', FLAC: 'flac',
}

export type PlaybackCheck = 'initial' | 'decoded' | 'missing-audio' | 'missing-video' | 'failed'
type Route = 'direct' | 'remux' | 'audio' | 'video' | 'unknown'

export function inspectSupport(type: string, tracks: string[], canPlay: (mime: string) => boolean) {
  const video = tracks.find(id => id.startsWith('V_'))
  const audio = tracks.filter(id => id.startsWith('A_'))
  const probe = (id: string) => /^(V_avc[13]\.[\da-f]{6}|A_mp4a\.40\.\d+)$/i.test(id)
    ? id.slice(2) : probes[label(id)]
  const v = video && probe(video)
  const candidates = audio.map(probe)
  const direct = !!v && (audio.length ? candidates.some(a => a && canPlay(`${type}; codecs="${v}, ${a}"`))
    : canPlay(`${type}; codecs="${v}"`))
  const other = ['video/mp4', 'video/webm'].filter(t => t !== type)
  const remux = !!v && other.some(t => audio.length
    ? candidates.some(a => a && canPlay(`${t}; codecs="${v}, ${a}"`))
    : canPlay(`${t}; codecs="${v}"`))
  const videoSupported = !!v && [type, ...other].some(t => canPlay(`${t}; codecs="${v}"`))
  const audioSupported = candidates.some(a => a && ['audio/mp4', 'audio/webm', 'audio/matroska']
    .some(t => canPlay(`${t}; codecs="${a}"`)))
  const legacy = video === 'V_MS/VFW/FOURCC/MP42' || video === 'V_MP42'

  // Advisory only. Always try the original bytes; successful decoding takes
  // precedence over negative canPlayType hints. Never infer failure from silence.
  return (check: PlaybackCheck): Route => {
    if (check === 'decoded' || (check === 'initial' && direct)) return 'direct'
    if (remux) return 'remux'
    if (check === 'missing-audio') return 'audio'
    if (legacy || (check === 'missing-video' && v && !videoSupported)) return 'video'
    if (check === 'missing-video' || !v || !videoSupported) return 'unknown'
    if (audio.length && !audioSupported && candidates.every(Boolean)) return 'audio'
    return 'unknown'
  }
}

export const recommendation: Record<Route, string> = {
  direct: '', unknown: '',
  remux: 'Repackaging the original tracks may help without changing quality.',
  audio: 'A compatible audio track may be enough. The video can stay unchanged.',
  video: 'This device may need a copy with the video converted to H.264.',
}

export function movieError(code: number, summary?: string) {
  if (code === 1) return 'Movie loading was interrupted. Try reopening the movie.'
  if (code === 2) return 'Movie stream interrupted. Check your connection to the host.'
  const format = summary || 'this movie'
  return `This device can’t play ${format}. Try another file, such as an MP4 with H.264 video and AAC audio.`
}

export function movieTime(position: number, duration: number) {
  const whole = (value: number) => Number.isFinite(value) && value > 0 ? Math.floor(value) : 0
  const total = whole(duration)
  const pad = (n: number) => String(n).padStart(2, '0')
  const clock = (seconds: number) => {
    const minutes = Math.floor(seconds / 60)
    const prefix = total >= 3600 ? `${Math.floor(minutes / 60)}:${pad(minutes % 60)}` : String(minutes)
    return `${prefix}:${pad(seconds % 60)}`
  }
  return `${clock(whole(position))} / ${total ? clock(total) : '–:––'}`
}

export const stopDelay = 5 * 60 * 1000
export const stopWindow = 4000

export function newStopLock(now: number) {
  return { lockAt: now + stopDelay, manual: false, armedUntil: 0, confirming: false }
}
export type StopLock = ReturnType<typeof newStopLock>

// Compare deadlines on each action as well as on timer wakeup. A sleeping tab
// must not accept an expired second click or miss the five-minute boundary.
export function stopAction(state: StopLock, action: 'stop' | 'confirm' | 'toggle' | 'cancel', now: number) {
  const locked = state.manual || now >= state.lockAt
  const reset = { ...state, armedUntil: 0, confirming: false }
  if (action === 'toggle') {
    if (now >= state.lockAt) return newStopLock(now)
    return { ...reset, manual: !locked }
  }
  if (action === 'confirm') return !locked && state.confirming ? 'stop' : reset
  if (action === 'cancel') return reset
  if (!locked) return { ...reset, confirming: true }
  if (now < state.armedUntil) return 'stop'
  return { ...reset, armedUntil: now + stopWindow }
}
