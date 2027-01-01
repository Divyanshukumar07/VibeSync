import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import {
  MAX_EXTERNAL_SUBTITLE_BYTES,
  classifySubtitleCodec,
  formatEmbeddedSubtitleLabel,
  formatSubtitleCodec,
  formatUnsupportedSubtitleLabel,
  parseSubtitles,
  partitionEmbeddedSubtitles,
  unsupportedSubtitleNote,
  type EmbeddedSubtitleInfo,
  type SubtitleCue,
} from './subtitles'

export type EmbeddedSubtitleTrack = EmbeddedSubtitleInfo
export { formatEmbeddedSubtitleLabel }

type MenuOption = {
  value: string
  label: string
  kind: 'choice' | 'action'
}

export function SubtitleMenu({
  subtitlesAllowed,
  value,
  captions,
  embeddedSubs,
  localSub,
  onSelect,
  onLocalSubLoaded,
  onError,
  onActivity,
}: {
  subtitlesAllowed: boolean
  value: string
  captions: TextTrack[]
  embeddedSubs: EmbeddedSubtitleTrack[]
  localSub: { name: string; cues: SubtitleCue[] } | null
  onSelect: (val: string) => void
  onLocalSubLoaded: (sub: { name: string; cues: SubtitleCue[] }) => void
  onError: (message: string) => void
  onActivity?: () => void
}) {
  const [open, setOpen] = useState(false)
  const [menuStyle, setMenuStyle] = useState<CSSProperties | undefined>(undefined)
  const wrapRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const menuRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)

  const { supported: supportedSubs, unsupported: unsupportedSubs } = useMemo(
    () => partitionEmbeddedSubtitles(embeddedSubs),
    [embeddedSubs],
  )
  const hasStyledSubs = useMemo(
    () => supportedSubs.some(t => classifySubtitleCodec(t) === 'styled'),
    [supportedSubs],
  )
  const unsupportedNote = useMemo(
    () => unsupportedSubtitleNote(unsupportedSubs),
    [unsupportedSubs],
  )

  const options = useMemo<MenuOption[]>(() => {
    const items: MenuOption[] = [{ value: 'off', label: 'Off', kind: 'choice' }]
    captions.forEach((t, i) => {
      items.push({ value: `native:${i}`, label: t.label || t.language || `CC ${i + 1}`, kind: 'choice' })
    })
    supportedSubs.forEach(t => {
      items.push({ value: `emb:${t.index}`, label: formatEmbeddedSubtitleLabel(t, supportedSubs), kind: 'choice' })
    })
    if (localSub) {
      items.push({ value: 'local', label: localSub.name, kind: 'choice' })
    }
    items.push({ value: 'load', label: 'Load SRT/VTT…', kind: 'action' })
    return items
  }, [captions, supportedSubs, localSub])

  const activeChoice = options.find(o => o.kind === 'choice' && o.value === value)
  const isActive = subtitlesAllowed && value !== 'off'
  const triggerLabel = !subtitlesAllowed
    ? 'Subtitles disabled by host'
    : isActive && activeChoice
      ? `Subtitles: ${activeChoice.label}`
      : 'Movie subtitles'

  const closeMenu = useCallback((restoreFocus = false) => {
    setOpen(false)
    if (restoreFocus) triggerRef.current?.focus()
  }, [])

  // Close immediately if the host disables subtitles while the popover is open.
  useEffect(() => {
    if (!subtitlesAllowed && open) setOpen(false)
  }, [subtitlesAllowed, open])

  // Position popover within viewport bounds so it never clips on mobile or narrow desktop windows.
  const positionMenu = useCallback(() => {
    const trigger = triggerRef.current
    const menu = menuRef.current
    if (!trigger || !menu) return
    const tr = trigger.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const pad = 8
    const openUp = tr.top >= 150 || tr.top >= vh - tr.bottom
    const maxHeight = Math.max(110, Math.min(280, openUp ? tr.top - 14 : vh - tr.bottom - 14))
    const width = Math.min(Math.max(menu.offsetWidth || 200, 180), vw - pad * 2)
    let leftOffset = 0
    if (tr.left + width > vw - pad) {
      leftOffset = vw - pad - width - tr.left
    }
    if (tr.left + leftOffset < pad) {
      leftOffset = pad - tr.left
    }
    setMenuStyle({
      left: `${Math.round(leftOffset)}px`,
      right: 'auto',
      top: openUp ? 'auto' : 'calc(100% + 6px)',
      bottom: openUp ? 'calc(100% + 6px)' : 'auto',
      maxHeight: `${Math.round(maxHeight)}px`,
      maxWidth: `${Math.max(160, vw - pad * 2)}px`,
    })
  }, [])

  useLayoutEffect(() => {
    if (!open) {
      setMenuStyle(undefined)
      return
    }
    positionMenu()
    // Focus active radio item or first item for keyboard navigation.
    const menu = menuRef.current
    if (menu) {
      const checked = menu.querySelector<HTMLButtonElement>('[aria-checked="true"]')
      const first = menu.querySelector<HTMLButtonElement>('button[role^="menuitem"]')
      ;(checked ?? first)?.focus({ preventScroll: true })
    }
  }, [open, positionMenu, options.length])

  useEffect(() => {
    if (!open) return
    const onOutside = (event: PointerEvent) => {
      if (wrapRef.current && event.target instanceof Node && !wrapRef.current.contains(event.target)) {
        closeMenu(false)
      }
    }
    const onResize = () => positionMenu()
    // Close CC menu before chat or fullscreen Escape handling (Room defers while [data-cc-open="true"]).
    const onEscape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopImmediatePropagation()
      closeMenu(true)
    }
    window.addEventListener('pointerdown', onOutside, true)
    window.addEventListener('resize', onResize)
    window.addEventListener('keydown', onEscape, true)
    document.addEventListener('fullscreenchange', onResize)
    return () => {
      window.removeEventListener('pointerdown', onOutside, true)
      window.removeEventListener('resize', onResize)
      window.removeEventListener('keydown', onEscape, true)
      document.removeEventListener('fullscreenchange', onResize)
    }
  }, [open, closeMenu, positionMenu])

  function choose(opt: MenuOption) {
    if (!subtitlesAllowed) return
    onActivity?.()
    if (opt.value === 'load') {
      closeMenu(false)
      inputRef.current?.click()
      return
    }
    onSelect(opt.value)
    closeMenu(true)
  }

  function onMenuKeyDown(event: ReactKeyboardEvent<HTMLDivElement>) {
    const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('button[role^="menuitem"]:not(:disabled)') ?? [])
    if (!items.length) return
    const current = items.indexOf(document.activeElement as HTMLButtonElement)
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      items[(current + 1 + items.length) % items.length]?.focus()
    } else if (event.key === 'ArrowUp') {
      event.preventDefault()
      items[(current - 1 + items.length) % items.length]?.focus()
    } else if (event.key === 'Home') {
      event.preventDefault()
      items[0]?.focus()
    } else if (event.key === 'End') {
      event.preventDefault()
      items[items.length - 1]?.focus()
    } else if (event.key === 'Tab') {
      closeMenu(false)
    }
  }

  return <div ref={wrapRef} className="cc-menu-wrap" onPointerDown={e => e.stopPropagation()} onPointerUp={e => e.stopPropagation()}>
    <input
      ref={inputRef}
      type="file"
      accept=".srt,.vtt,text/vtt"
      hidden
      disabled={!subtitlesAllowed}
      aria-label="External subtitle file"
      onChange={e => {
        const file = e.target.files?.[0]
        e.target.value = ''
        if (!file || !subtitlesAllowed) return
        if (file.size > MAX_EXTERNAL_SUBTITLE_BYTES) {
          onError('Subtitle file must be 4 MB or smaller.')
          return
        }
        void file.text().then(text => {
          const cues = parseSubtitles(text)
          if (!cues.length) {
            onError('No readable SRT or WebVTT cues found in that file.')
            return
          }
          onError('')
          onLocalSubLoaded({ name: file.name, cues })
        }).catch(() => onError('Could not read the selected subtitle file.'))
      }}
    />
    <button
      ref={triggerRef}
      type="button"
      className={'dock-icon cc-trigger' + (isActive ? ' active' : '')}
      data-testid="cc-trigger"
      aria-label={triggerLabel}
      aria-haspopup="menu"
      aria-expanded={open}
      aria-pressed={isActive}
      disabled={!subtitlesAllowed}
      title={triggerLabel}
      onClick={event => {
        if (!subtitlesAllowed) return
        onActivity?.()
        setOpen(prev => !prev)
        if (event.detail > 0 && open) event.currentTarget.blur()
      }}
      onKeyDown={event => {
        if (!subtitlesAllowed) return
        if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
          event.preventDefault()
          setOpen(true)
        }
      }}
    >
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <rect x="2.75" y="5" width="18.5" height="14" rx="2.8" stroke="currentColor" strokeWidth="1.75" />
        <path
          d="M10.4 10.3a2.2 2.2 0 1 0 0 3.4M16.9 10.3a2.2 2.2 0 1 0 0 3.4"
          stroke="currentColor"
          strokeWidth="1.75"
          strokeLinecap="round"
        />
      </svg>
      {isActive && <span className="cc-active-bar" aria-hidden="true" />}
    </button>
    {open && subtitlesAllowed && <div
      ref={menuRef}
      role="menu"
      aria-label="Subtitle tracks"
      data-testid="cc-menu"
      data-cc-open="true"
      className="cc-menu"
      style={menuStyle}
      onKeyDown={onMenuKeyDown}
    >
      {options.map((opt, idx) => {
        const selected = opt.kind === 'choice' && value === opt.value
        const isLoad = opt.kind === 'action'
        const embTrack = opt.value.startsWith('emb:') ? supportedSubs.find(t => `emb:${t.index}` === opt.value) : undefined
        const styledTrack = embTrack ? classifySubtitleCodec(embTrack) === 'styled' : false
        return <div key={opt.value} className={isLoad && idx > 0 ? 'cc-menu-divider' : undefined}>
          <button
            type="button"
            role={isLoad ? 'menuitem' : 'menuitemradio'}
            aria-checked={isLoad ? undefined : selected}
            data-value={opt.value}
            title={styledTrack ? `${opt.label} (ASS/SSA styling is converted to plain text)` : undefined}
            className={'cc-menu-item' + (selected ? ' selected' : '') + (isLoad ? ' action' : '')}
            onClick={() => choose(opt)}
          >
            <span className="cc-check" aria-hidden="true">
              {selected && <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round">
                <path d="M5 13l4 4L19 7" />
              </svg>}
            </span>
            <span className="cc-label">{opt.label}</span>
          </button>
        </div>
      })}
      {hasStyledSubs && <div className="cc-menu-note" data-testid="cc-styled-note" role="note">
        ASS/SSA tracks render as plain text without styling.
      </div>}
      {unsupportedSubs.length > 0 && <div className="cc-menu-divider" data-testid="cc-unsupported-section">
        <div className="cc-menu-section-label">Unsupported</div>
        {unsupportedSubs.map((t, i) => {
          const label = formatUnsupportedSubtitleLabel(t, unsupportedSubs, i)
          const codec = formatSubtitleCodec(t.codec)
          const isBitmap = classifySubtitleCodec(t) === 'bitmap'
          const reason = isBitmap
            ? `Bitmap subtitle format (${codec}) cannot be displayed in browsers. Load an external SRT/VTT file instead.`
            : `Subtitle format (${codec}) is unsupported in browsers. Load an external SRT/VTT file instead.`
          return <button
            key={`unsupported:${i}:${t.codec}:${t.language ?? ''}:${t.title ?? ''}`}
            type="button"
            role="menuitem"
            disabled
            aria-disabled="true"
            data-unsupported-codec={codec}
            title={reason}
            className="cc-menu-item unsupported"
          >
            <span className="cc-check" aria-hidden="true" />
            <span className="cc-label">{label}</span>
          </button>
        })}
        <div className="cc-menu-note" data-testid="cc-unsupported-note" role="note">{unsupportedNote}</div>
      </div>}
    </div>}
  </div>
}
