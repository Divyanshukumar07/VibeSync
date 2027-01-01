import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  activeSubtitleLines,
  classifySubtitleCodec,
  formatEmbeddedSubtitleLabel,
  formatSubtitleCodec,
  formatUnsupportedSubtitleLabel,
  parseSubtitles,
  partitionEmbeddedSubtitles,
  sanitizeCueText,
  subtitleTrackUrl,
  unsupportedSubtitleNote,
} from '../../frontend/src/subtitles.ts'

test('subtitleTrackUrl targets host or desktop proxy with optional non-secret viewer', () => {
  assert.equal(subtitleTrackUrl('abc123', 0), '/api/movie/abc123/subtitle/0.vtt')
  assert.equal(subtitleTrackUrl('abc123', 6, 'guest1'), '/api/movie/abc123/subtitle/6.vtt?viewer=guest1')
  assert.equal(subtitleTrackUrl('abc123', 2, undefined, true), '/api/desktop/movie/abc123/subtitle/2.vtt')
})

test('parseSubtitles parses WebVTT, SRT, and ASS-styled cues safely', () => {
  const vtt = [
    '\uFEFFWEBVTT',
    '',
    'NOTE ignored comment',
    '',
    '00:05:02.000 --> 00:05:05.500 align:start',
    '<i>Hello</i> &amp; <b>world</b>',
    '',
    '01:15:02.250 --> 01:15:06.000',
    '{\\an8}<script>alert(1)</script>Distant cue<br/>Line 2',
  ].join('\n')
  const cues = parseSubtitles(vtt)
  assert.equal(cues.length, 2)
  assert.equal(cues[0].start, 302)
  assert.equal(cues[0].end, 305.5)
  assert.equal(cues[0].text, 'Hello & world')
  assert.equal(cues[1].start, 4502.25)
  assert.equal(cues[1].text, 'alert(1)Distant cue\nLine 2')

  const srt = '1\r\n00:00:10,500 --> 00:00:12,000\r\nFirst line\r\nSecond line\r\n\r\n2\r\n00:00:15,000 --> 00:00:14,000\r\nInvalid\r\n'
  const srtCues = parseSubtitles(srt)
  assert.equal(srtCues.length, 1)
  assert.equal(srtCues[0].start, 10.5)
  assert.equal(srtCues[0].end, 12)
  assert.equal(srtCues[0].text, 'First line\nSecond line')
})

test('activeSubtitleLines follows source timestamps after distant and backward seeks', () => {
  const cues = parseSubtitles(
    'WEBVTT\n\n00:00:10.000 --> 00:00:14.000\nIntro\n\n00:05:02.000 --> 00:05:08.000\nFiveMin\n\n01:15:02.000 --> 01:15:08.000\nSeventyFive\n',
  )
  assert.deepEqual(activeSubtitleLines(cues, 303.2), ['FiveMin'])
  assert.deepEqual(activeSubtitleLines(cues, 4504.1), ['SeventyFive'])
  assert.deepEqual(activeSubtitleLines(cues, 11.5), ['Intro'])
  assert.deepEqual(activeSubtitleLines(cues, 200), [])
  assert.equal(sanitizeCueText('<img src=x onerror=alert(1)>Safe &lt;ok&gt;'), 'Safe <ok>')
})

test('FR-199 classifies text, styled, bitmap, and unknown subtitle codecs accurately', () => {
  assert.equal(classifySubtitleCodec({ codec: 'subrip' }), 'text')
  assert.equal(classifySubtitleCodec({ codec: 'webvtt' }), 'text')
  assert.equal(classifySubtitleCodec({ codec: 'ass', styled: true }), 'styled')
  assert.equal(classifySubtitleCodec({ codec: 'ssa' }), 'styled')
  assert.equal(classifySubtitleCodec({ codec: 'hdmv_pgs_subtitle' }), 'bitmap')
  assert.equal(classifySubtitleCodec({ codec: 'dvd_subtitle' }), 'bitmap')
  assert.equal(classifySubtitleCodec({ codec: 'dvb_subtitle' }), 'bitmap')
  assert.equal(classifySubtitleCodec({ codec: 'xsub' }), 'bitmap')
  assert.equal(classifySubtitleCodec({ codec: 'teletext', unsupported: true }), 'unsupported')
  assert.equal(formatSubtitleCodec('hdmv_pgs_subtitle'), 'PGS')
  assert.equal(formatSubtitleCodec('dvd_subtitle'), 'VOBSUB')
  assert.equal(formatSubtitleCodec('dvb_subtitle'), 'DVBSUB')
  assert.equal(formatSubtitleCodec('subrip'), 'SUBRIP')
})

test('FR-199 / AC-101 partitions supported vs unsupported tracks without false warnings or renumbering', () => {
  const onlyText = [{ index: 0, language: 'eng', title: 'English', codec: 'subrip', kind: 'text' }]
  const p1 = partitionEmbeddedSubtitles(onlyText)
  assert.equal(p1.supported.length, 1)
  assert.equal(p1.unsupported.length, 0)
  assert.equal(unsupportedSubtitleNote(p1.unsupported), '')

  const mixed = [
    { index: 0, language: 'eng', title: 'English', codec: 'subrip', kind: 'text' },
    { index: 1, language: 'jpn', title: 'Styled ASS', codec: 'ass', kind: 'styled', styled: true },
    { index: -1, language: 'eng', title: 'English', codec: 'hdmv_pgs_subtitle', kind: 'bitmap', unsupported: true },
    { index: -1, language: 'eng', title: 'English', codec: 'hdmv_pgs_subtitle', kind: 'bitmap', unsupported: true },
    { index: -1, language: 'hin', codec: 'dvd_subtitle', kind: 'bitmap', unsupported: true },
    { index: -1, codec: 'dvb_subtitle', kind: 'bitmap', unsupported: true },
    { index: -1, language: 'fra', codec: 'eia_608', kind: 'unsupported', unsupported: true },
  ]
  const p2 = partitionEmbeddedSubtitles(mixed)
  assert.equal(p2.supported.length, 2)
  assert.equal(p2.unsupported.length, 5)
  // Supported English label stays unnumbered despite duplicate English PGS tracks.
  assert.equal(formatEmbeddedSubtitleLabel(p2.supported[0], mixed), 'English · SUBRIP')
  assert.equal(formatEmbeddedSubtitleLabel(p2.supported[1], mixed), 'Styled ASS · ASS · plain')
  assert.equal(formatUnsupportedSubtitleLabel(p2.unsupported[0], p2.unsupported, 0), 'English #1 · PGS · Unsupported bitmap')
  assert.equal(formatUnsupportedSubtitleLabel(p2.unsupported[1], p2.unsupported, 1), 'English #2 · PGS · Unsupported bitmap')
  assert.equal(formatUnsupportedSubtitleLabel(p2.unsupported[2], p2.unsupported, 2), 'hin · VOBSUB · Unsupported bitmap')
  assert.equal(formatUnsupportedSubtitleLabel(p2.unsupported[3], p2.unsupported, 3), 'Track 4 · DVBSUB · Unsupported bitmap')
  assert.equal(formatUnsupportedSubtitleLabel(p2.unsupported[4], p2.unsupported, 4), 'fra · EIA_608 · Unsupported format')
  assert.match(unsupportedSubtitleNote(p2.unsupported), /PGS, VOBSUB, DVBSUB/i)
  assert.match(unsupportedSubtitleNote([p2.unsupported[4]]), /unsupported/i)
  assert.doesNotMatch(unsupportedSubtitleNote([p2.unsupported[4]]), /PGS/i)
})
