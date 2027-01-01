// Pure WebVTT/SRT subtitle helpers and plain-text sanitizer.
// Subtitles are always rendered as React text nodes (never HTML) and keyed
// to authoritative source movie timestamps across direct and HLS compat seeks.

export type SubtitleCue = {
  start: number
  end: number
  text: string
}

export type SubtitleTrackKind = 'text' | 'styled' | 'bitmap' | 'unsupported'

export type EmbeddedSubtitleInfo = {
  index: number
  language?: string
  title?: string
  codec: string
  kind?: SubtitleTrackKind
  styled?: boolean
  unsupported?: boolean
}

const BITMAP_CODEC_LABELS: Record<string, string> = {
  hdmv_pgs_subtitle: 'PGS',
  pgs: 'PGS',
  pgssub: 'PGS',
  dvd_subtitle: 'VOBSUB',
  dvdsub: 'VOBSUB',
  vobsub: 'VOBSUB',
  dvb_subtitle: 'DVBSUB',
  dvbsub: 'DVBSUB',
  xsub: 'XSUB',
}

export function classifySubtitleCodec(track: Pick<EmbeddedSubtitleInfo, 'codec' | 'kind' | 'styled' | 'unsupported'>): SubtitleTrackKind {
  if (track.kind) return track.kind
  const codec = track.codec.toLowerCase().trim()
  if (codec in BITMAP_CODEC_LABELS) return 'bitmap'
  if (track.unsupported) return 'unsupported'
  if (track.styled || codec === 'ass' || codec === 'ssa') return 'styled'
  return 'text'
}

export function formatSubtitleCodec(codec: string): string {
  const norm = codec.toLowerCase().trim()
  if (norm in BITMAP_CODEC_LABELS) return BITMAP_CODEC_LABELS[norm]
  return norm ? norm.toUpperCase() : 'UNKNOWN'
}

export function partitionEmbeddedSubtitles<T extends EmbeddedSubtitleInfo>(tracks: T[]): { supported: T[]; unsupported: T[] } {
  const supported: T[] = []
  const unsupported: T[] = []
  for (const t of tracks) {
    const kind = classifySubtitleCodec(t)
    if (t.unsupported || kind === 'bitmap' || kind === 'unsupported' || t.index < 0) {
      unsupported.push(t)
    } else {
      supported.push(t)
    }
  }
  return { supported, unsupported }
}

function numberedSubtitleName(t: EmbeddedSubtitleInfo, list: EmbeddedSubtitleInfo[], fallbackIdx: number): string {
  const base = t.title || t.language || `Track ${fallbackIdx + 1}`
  const dupCount = list.filter(o => (o.title || o.language || `Track ${list.indexOf(o) + 1}`) === base).length
  if (dupCount <= 1) return base
  const pos = list.indexOf(t)
  const dupOrd = list.slice(0, pos + 1).filter(o => (o.title || o.language || `Track ${list.indexOf(o) + 1}`) === base).length
  return `${base} #${dupOrd}`
}

export function formatEmbeddedSubtitleLabel(t: EmbeddedSubtitleInfo, all: EmbeddedSubtitleInfo[]): string {
  const list = all.filter(o => !o.unsupported && o.index >= 0)
  const idx = Math.max(0, list.indexOf(t))
  const name = numberedSubtitleName(t, list, t.index >= 0 ? t.index : idx)
  const styled = classifySubtitleCodec(t) === 'styled'
  return [name, formatSubtitleCodec(t.codec), styled ? 'plain' : ''].filter(Boolean).join(' · ')
}

export function formatUnsupportedSubtitleLabel(t: EmbeddedSubtitleInfo, list: EmbeddedSubtitleInfo[], fallbackIdx: number): string {
  const name = numberedSubtitleName(t, list, fallbackIdx)
  const codec = formatSubtitleCodec(t.codec)
  const kind = classifySubtitleCodec(t)
  const reason = kind === 'bitmap' ? 'Unsupported bitmap' : 'Unsupported format'
  return `${name} · ${codec} · ${reason}`
}

export function unsupportedSubtitleNote(unsupported: EmbeddedSubtitleInfo[]): string {
  if (!unsupported.length) return ''
  const hasBitmap = unsupported.some(t => classifySubtitleCodec(t) === 'bitmap')
  if (hasBitmap) {
    return 'Bitmap subtitles (PGS, VOBSUB, DVBSUB) are unsupported in browsers. Load an external SRT/VTT file instead.'
  }
  return 'Some embedded subtitle formats are unsupported in browsers. Load an external SRT/VTT file instead.'
}

export const MAX_EXTERNAL_SUBTITLE_BYTES = 4 * 1024 * 1024
const MAX_CUES = 20000
const MAX_CUE_CHARS = 2000
const MAX_ACTIVE_CUES = 4

export function subtitleTrackUrl(movieId: string, index: number, viewer?: string, remoteDesktop = false): string {
  const prefix = remoteDesktop ? '/api/desktop/movie/' : '/api/movie/'
  const base = `${prefix}${movieId}/subtitle/${index}.vtt`
  return viewer ? `${base}?viewer=${encodeURIComponent(viewer)}` : base
}

function parseTimestamp(raw: string): number | null {
  const m = /^(\d{1,3}):([0-5]\d):([0-5]\d)[.,](\d{3})$/.exec(raw.trim())
  if (m) {
    return Number(m[1]) * 3600 + Number(m[2]) * 60 + Number(m[3]) + Number(m[4]) / 1000
  }
  const short = /^([0-5]\d):([0-5]\d)[.,](\d{3})$/.exec(raw.trim())
  if (short) {
    return Number(short[1]) * 60 + Number(short[2]) + Number(short[3]) / 1000
  }
  return null
}

function decodeEntities(text: string): string {
  return text
    .replace(/&nbsp;/gi, ' ')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;|&apos;/gi, "'")
    .replace(/&amp;/gi, '&')
}

export function sanitizeCueText(raw: string): string {
  const cleaned = raw
    // Convert explicit HTML line breaks before removing formatting tags.
    .replace(/<br\s*\/?>/gi, '\n')
    // Strip ASS/SSA override blocks (e.g. {\an8}, {\pos(x,y)}) gracefully.
    .replace(/\{\\[^}]*\}/g, '')
    // Strip WebVTT/HTML inline markup tags so cues render purely as safe text.
    .replace(/<\/?[a-zA-Z][^>]*>/g, '')
  const plain = decodeEntities(cleaned)
    .split('\n')
    .map(line => line.replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, '').trim())
    .filter(Boolean)
    .join('\n')
  return plain.length > MAX_CUE_CHARS ? plain.slice(0, MAX_CUE_CHARS) : plain
}

/** Parse WebVTT or SubRip (SRT) content into sorted plain-text cues. */
export function parseSubtitles(input: string): SubtitleCue[] {
  const normalized = input.replace(/^\uFEFF/, '').replace(/\r\n?/g, '\n')
  const blocks = normalized.split(/\n{2,}/)
  const cues: SubtitleCue[] = []
  for (const block of blocks) {
    if (cues.length >= MAX_CUES) break
    const lines = block.split('\n')
    const first = lines[0]?.trim() ?? ''
    if (!first || first.startsWith('WEBVTT') || first.startsWith('NOTE') || first.startsWith('STYLE') || first.startsWith('REGION')) {
      continue
    }
    let arrowIdx = -1
    for (let i = 0; i < Math.min(2, lines.length); i++) {
      if (lines[i].includes('-->')) {
        arrowIdx = i
        break
      }
    }
    if (arrowIdx < 0) continue
    const [left, rightWithSettings] = lines[arrowIdx].split('-->')
    const right = (rightWithSettings ?? '').trim().split(/\s+/)[0] ?? ''
    const start = parseTimestamp(left)
    const end = parseTimestamp(right)
    if (start === null || end === null || end <= start) continue
    const text = sanitizeCueText(lines.slice(arrowIdx + 1).join('\n'))
    if (!text) continue
    cues.push({ start, end, text })
  }
  cues.sort((a, b) => a.start - b.start || a.end - b.end)
  return cues
}

/** Return active plain-text cue lines for the authoritative movie timestamp. */
export function activeSubtitleLines(cues: SubtitleCue[], sourceTime: number): string[] {
  if (!cues.length || !Number.isFinite(sourceTime) || sourceTime < 0) return []
  const active: string[] = []
  for (const cue of cues) {
    if (cue.start > sourceTime) break
    if (cue.end >= sourceTime) {
      active.push(cue.text)
      if (active.length >= MAX_ACTIVE_CUES) break
    }
  }
  return active
}
