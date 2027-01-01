package compat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	MaxSubtitleTracks            = 16
	MaxUnsupportedSubtitleTracks = 16
	MaxSubtitleBytes             = 4 * 1024 * 1024 // 4 MiB per extracted WebVTT track
	subtitleTimeout              = 15 * time.Second
)

var (
	ErrSubtitleTooLarge = errors.New("Subtitle track exceeds size limit.")
	ErrSubtitleNotFound = errors.New("Subtitle track unavailable.")
)

// SupportedSubtitleCodecs lists embedded text subtitle codecs that can be
// extracted safely to WebVTT without burning into video.
var SupportedSubtitleCodecs = map[string]bool{
	"subrip":   true,
	"srt":      true,
	"webvtt":   true,
	"ass":      true,
	"ssa":      true,
	"mov_text": true,
	"text":     true,
}

// BitmapSubtitleCodecs lists image-based subtitle codecs that cannot be converted
// to WebVTT text without OCR or video burn-in. They are surfaced as unsupported.
var BitmapSubtitleCodecs = map[string]bool{
	"hdmv_pgs_subtitle": true,
	"pgs":               true,
	"pgssub":            true,
	"dvd_subtitle":      true,
	"dvdsub":            true,
	"vobsub":            true,
	"dvb_subtitle":      true,
	"dvbsub":            true,
	"xsub":              true,
}

// SubtitleTrack describes a host-verified embedded subtitle stream classified as
// supported text, style-bearing text (converted to plain text), bitmap, or other
// unsupported format. StreamIndex is unexported so raw container indices stay internal.
type SubtitleTrack struct {
	Index       int    `json:"index"`
	Language    string `json:"language,omitempty"`
	Title       string `json:"title,omitempty"`
	Codec       string `json:"codec"`
	Kind        string `json:"kind,omitempty"`        // "text", "styled", "bitmap", or "unsupported"
	Styled      bool   `json:"styled,omitempty"`      // true for ASS/SSA where positioning/effects simplify to plain text
	Unsupported bool   `json:"unsupported,omitempty"` // true for bitmap or otherwise unsupported subtitle formats
	streamIndex int
}

// HasSubtitleHint returns true when container metadata indicates any embedded
// subtitle stream (text or bitmap) worth probing with ffprobe.
func HasSubtitleHint(tracks []string) bool {
	for _, t := range tracks {
		if strings.HasPrefix(t, "S_") {
			return true
		}
	}
	return false
}

// HasTextSubtitleHint returns true when container metadata indicates possible
// embedded text subtitle tracks worth probing with ffprobe.
func HasTextSubtitleHint(tracks []string) bool {
	for _, t := range tracks {
		if !strings.HasPrefix(t, "S_") {
			continue
		}
		if strings.HasPrefix(t, "S_HDMV/") || strings.HasPrefix(t, "S_VOBSUB") || strings.HasPrefix(t, "S_DVBSUB") {
			continue
		}
		return true
	}
	return false
}

// ProbeSubtitles lists up to MaxSubtitleTracks supported text subtitle streams
// in a host-approved local file using fixed ffprobe arguments and no shell.
func (e *Engine) ProbeSubtitles(ctx context.Context, sourcePath string) ([]SubtitleTrack, error) {
	if e == nil {
		return nil, ErrUnavailable
	}
	if !regularFile(sourcePath) {
		return nil, errors.New("Movie file unavailable.")
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, e.ffprobe,
		"-v", "error",
		"-protocol_whitelist", "file",
		"-select_streams", "s",
		"-show_entries", "stream=index,codec_name:stream_tags=language,language_ietf,title,LANGUAGE,LANGUAGE_IETF,TITLE",
		"-of", "json",
		sourcePath,
	)
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, errors.New("Could not inspect subtitle streams.")
	}
	return parseSubtitleProbeJSON(out.Bytes())
}

func parseSubtitleProbeJSON(raw []byte) ([]SubtitleTrack, error) {
	var parsed struct {
		Streams []struct {
			Index     int               `json:"index"`
			CodecName string            `json:"codec_name"`
			Tags      map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errors.New("Invalid subtitle probe output.")
	}
	var supported []SubtitleTrack
	var unsupported []SubtitleTrack
	for _, st := range parsed.Streams {
		codec := strings.ToLower(strings.TrimSpace(st.CodecName))
		if codec == "" || st.Index < 0 {
			continue
		}
		lang := cleanTag(lookupTagCI(st.Tags, "language_ietf", "language"), 16)
		title := cleanTag(lookupTagCI(st.Tags, "title"), 64)
		if isPromoOrGenericTitle(title) {
			if name := resolveLanguageName(lang, ""); name != "" {
				title = name
			} else {
				title = ""
			}
		}
		if SupportedSubtitleCodecs[codec] {
			if len(supported) >= MaxSubtitleTracks {
				continue
			}
			styled := codec == "ass" || codec == "ssa"
			kind := "text"
			if styled {
				kind = "styled"
			}
			supported = append(supported, SubtitleTrack{
				Index:       len(supported),
				Language:    lang,
				Title:       title,
				Codec:       codec,
				Kind:        kind,
				Styled:      styled,
				streamIndex: st.Index,
			})
			continue
		}
		if len(unsupported) >= MaxUnsupportedSubtitleTracks {
			continue
		}
		kind := "unsupported"
		if BitmapSubtitleCodecs[codec] {
			kind = "bitmap"
		}
		unsupported = append(unsupported, SubtitleTrack{
			Index:       -1,
			Language:    lang,
			Title:       title,
			Codec:       codec,
			Kind:        kind,
			Unsupported: true,
			streamIndex: st.Index,
		})
	}
	tracks := make([]SubtitleTrack, 0, len(supported)+len(unsupported))
	tracks = append(tracks, supported...)
	tracks = append(tracks, unsupported...)
	return tracks, nil
}

func cleanTag(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	count := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		count++
		if count >= maxLen {
			break
		}
	}
	return b.String()
}

type subCacheEntry struct {
	done chan struct{}
	data []byte
	err  error
}

// SubtitleCache deduplicates concurrent FFmpeg extractions per movie revision and track,
// caches bounded WebVTT output in RAM, and clears cleanly when the movie closes.
type SubtitleCache struct {
	engine     *Engine
	sourcePath string
	tracks     []SubtitleTrack
	ctx        context.Context
	cancel     context.CancelFunc

	mu          sync.Mutex
	closed      bool
	entries     map[int]*subCacheEntry
	extractions int // observable in tests to verify single-flight dedup
	wg          sync.WaitGroup
}

func (e *Engine) NewSubtitleCache(sourcePath string, tracks []SubtitleTrack) *SubtitleCache {
	if e == nil || len(tracks) == 0 {
		return nil
	}
	cp := make([]SubtitleTrack, len(tracks))
	copy(cp, tracks)
	ctx, cancel := context.WithCancel(context.Background())
	return &SubtitleCache{
		engine:     e,
		sourcePath: sourcePath,
		tracks:     cp,
		ctx:        ctx,
		cancel:     cancel,
		entries:    make(map[int]*subCacheEntry),
	}
}

func (c *SubtitleCache) Tracks() []SubtitleTrack {
	if c == nil || len(c.tracks) == 0 {
		return nil
	}
	cp := make([]SubtitleTrack, len(c.tracks))
	copy(cp, c.tracks)
	return cp
}

// Extractions returns the number of FFmpeg extraction attempts started for this movie.
func (c *SubtitleCache) Extractions() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.extractions
}

// GetWebVTT returns cached WebVTT bytes for track idx, extracting once via FFmpeg
// using the verified absolute stream index from ffprobe. Concurrent callers wait
// on the single in-flight extraction.
func (c *SubtitleCache) GetWebVTT(ctx context.Context, idx int) ([]byte, error) {
	if c == nil || c.engine == nil || idx < 0 || idx >= len(c.tracks) {
		return nil, ErrSubtitleNotFound
	}
	track := c.tracks[idx]
	if track.Unsupported || track.Index != idx {
		return nil, ErrSubtitleNotFound
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrSubtitleNotFound
	}
	if entry, ok := c.entries[idx]; ok {
		c.mu.Unlock()
		select {
		case <-entry.done:
			if entry.err != nil {
				return nil, entry.err
			}
			return entry.data, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	entry := &subCacheEntry{done: make(chan struct{})}
	c.entries[idx] = entry
	c.extractions++
	c.wg.Add(1)
	c.mu.Unlock()

	data, err := c.extract(track)
	c.wg.Done()
	c.mu.Lock()
	entry.data = data
	entry.err = err
	if err != nil {
		// Allow a later retry if extraction failed transiently rather than caching errors forever.
		if c.entries[idx] == entry {
			delete(c.entries, idx)
		}
	}
	c.mu.Unlock()
	close(entry.done)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (c *SubtitleCache) extract(track SubtitleTrack) ([]byte, error) {
	ectx, cancel := context.WithTimeout(c.ctx, subtitleTimeout)
	defer cancel()
	cmd := exec.CommandContext(ectx, c.engine.ffmpeg,
		"-hide_banner", "-nostdin", "-loglevel", "error",
		"-protocol_whitelist", "file",
		"-i", c.sourcePath,
		"-map", fmt.Sprintf("0:%d", track.streamIndex),
		"-c:s", "webvtt",
		"-f", "webvtt",
		"pipe:1",
	)
	hideWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.New("Could not extract subtitles.")
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, errors.New("Could not start subtitle extraction.")
	}
	c.engine.job.attach(cmd)
	data, rerr := io.ReadAll(io.LimitReader(stdout, MaxSubtitleBytes+1))
	if rerr != nil {
		cancel()
		_ = cmd.Wait()
		return nil, errors.New("Could not read extracted subtitles.")
	}
	if len(data) > MaxSubtitleBytes {
		cancel()
		_ = cmd.Wait()
		return nil, ErrSubtitleTooLarge
	}
	if err := cmd.Wait(); err != nil {
		return nil, errors.New("Subtitle extraction failed.")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("WEBVTT")) {
		return nil, errors.New("Invalid subtitle output.")
	}
	return data, nil
}

func (c *SubtitleCache) Close() {
	if c == nil {
		return
	}
	c.cancel()
	c.mu.Lock()
	c.closed = true
	c.entries = nil
	c.mu.Unlock()
	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
	}
}
