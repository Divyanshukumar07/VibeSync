// Package compat runs bounded, host-only FFmpeg audio-compatibility conversions
// (H.264 stream-copy + AAC-LC stereo fMP4/HLS) without exposing paths or shells.
package compat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	MaxCacheBytes      int64 = 256 * 1024 * 1024 // Initial test cap; measured in Stage E.
	maxGenerationsKept       = 2                 // Active generation + 1 grace generation for lagging viewers.
	graceRetention           = 15 * time.Second
	segmentSeconds           = 2
	probeTimeout             = 6 * time.Second
	readyTimeout             = 8 * time.Second
)

var (
	ErrUnavailable      = errors.New("Audio compatibility engine is unavailable on this host.")
	ErrNotFound         = errors.New("Converted media segment unavailable.")
	ErrInvalid          = errors.New("Invalid compatibility media request.")
	viewerPattern       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	genPattern          = regexp.MustCompile(`^g([1-9]\d{0,11})$`)
	assetPattern        = regexp.MustCompile(`^(index\.m3u8|init\.mp4|seg-\d{5}\.m4s)$`)
	cacheDirNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16}$`)
	orphanLocklessAge   = 5 * time.Minute
)

// SupportedAudioCodecs lists audio codecs eligible for host-side AAC conversion
// when paired with stream-copyable H.264 video.
var SupportedAudioCodecs = map[string]bool{
	"eac3": true,
	"ac3":  true,
	"dca":  true, // DTS (codec_name emitted by some ffprobe builds)
	"dts":  true, // DTS (codec_name emitted by ffprobe 8.x on Matroska)
}

type ProbeInfo struct {
	Duration      float64
	VideoCodec    string
	AudioIndex    int
	AudioCodec    string
	AudioChannels int
}

type Engine struct {
	ffmpeg   string
	ffprobe  string
	cacheDir string
	lockFile *os.File
	job      *jobGuard
	mu       sync.Mutex
	active   *Session
}

func exeName(base string) string {
	if filepath.Separator == '\\' {
		return base + ".exe"
	}
	return base
}

func regularFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// Open locates a verified absolute FFmpeg/FFprobe pair without searching PATH.
// In dev/test builds, VIBESYNC_FFMPEG_DIR may point to the directory containing
// ffmpeg.exe and ffprobe.exe (or its bin/ subdirectory). In packaged builds,
// <exeDir>/runtime/ffmpeg is checked.
func Open() *Engine {
	var candidates []string
	if env := strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")); env != "" && filepath.IsAbs(env) {
		candidates = append(candidates, env, filepath.Join(env, "bin"))
	}
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(base, "runtime", "ffmpeg"), filepath.Join(base, "runtime", "ffmpeg", "bin"))
	}
	for _, dir := range candidates {
		ff := filepath.Join(dir, exeName("ffmpeg"))
		fp := filepath.Join(dir, exeName("ffprobe"))
		if regularFile(ff) && regularFile(fp) {
			return openPaths(ff, fp)
		}
	}
	return nil
}

func defaultCacheRoot() string {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "VibeSync", "compat")
}

func openPaths(ffmpeg, ffprobe string) *Engine {
	return openPathsIn(ffmpeg, ffprobe, defaultCacheRoot())
}

func openPathsIn(ffmpeg, ffprobe, cacheRoot string) *Engine {
	if err := os.MkdirAll(cacheRoot, 0700); err != nil {
		return nil
	}
	if isReparsePoint(cacheRoot) {
		return nil
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	cacheDir := filepath.Join(cacheRoot, base64.RawURLEncoding.EncodeToString(b[:]))
	if err := os.Mkdir(cacheDir, 0700); err != nil {
		return nil
	}
	lockFile, ok := tryLockFile(filepath.Join(cacheDir, "owner.lock"), true)
	if !ok {
		_ = os.RemoveAll(cacheDir)
		return nil
	}
	sweepOrphanCaches(cacheRoot, cacheDir)
	return &Engine{
		ffmpeg:   filepath.Clean(ffmpeg),
		ffprobe:  filepath.Clean(ffprobe),
		cacheDir: cacheDir,
		lockFile: lockFile,
		job:      newJobGuard(),
	}
}

func hasReparseChild(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 || isReparsePoint(child) {
			return true
		}
		if entry.IsDir() && hasReparseChild(child) {
			return true
		}
	}
	return false
}

// sweepOrphanCaches deletes only VibeSync-shaped sibling cache dirs whose OS
// ownership lock can be acquired cleanly (or lockless stale dirs > 5 min old).
// Symlinks, junctions, reparse points, locked dirs, and unrelated entries are skipped.
func sweepOrphanCaches(cacheRoot, selfDir string) {
	if isReparsePoint(cacheRoot) {
		return
	}
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		return
	}
	selfName := filepath.Base(selfDir)
	for _, entry := range entries {
		name := entry.Name()
		if name == selfName || !cacheDirNamePattern.MatchString(name) {
			continue
		}
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		dir := filepath.Join(cacheRoot, name)
		if isReparsePoint(dir) {
			continue
		}
		lockPath := filepath.Join(dir, "owner.lock")
		if lf, ok := tryLockFile(lockPath, false); ok {
			_ = lf.Close()
			if !hasReparseChild(dir) {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		// Only remove a lockless matching dir if owner.lock genuinely does not exist
		// and the directory is old enough not to be mid-creation by another process.
		if _, err := os.Lstat(lockPath); os.IsNotExist(err) {
			if info, serr := os.Lstat(dir); serr == nil && time.Since(info.ModTime()) > orphanLocklessAge && !hasReparseChild(dir) {
				_ = os.RemoveAll(dir)
			}
		}
	}
}

// Close terminates any active conversion, releases the ownership lock, removes private cache storage, and closes the Job Object.
func (e *Engine) Close() {
	if e == nil {
		return
	}
	e.Stop()
	if e.lockFile != nil {
		_ = e.lockFile.Close()
		e.lockFile = nil
	}
	if e.cacheDir != "" {
		_ = os.RemoveAll(e.cacheDir)
	}
	e.job.close()
}

// Stop cancels the active movie session (if any) and deletes its cached segments.
func (e *Engine) Stop() {
	if e == nil {
		return
	}
	e.mu.Lock()
	s := e.active
	e.active = nil
	e.mu.Unlock()
	if s != nil {
		s.Close()
	}
}

// NeedsAudioCompat returns true when container track metadata declares H.264 video
// paired with an audio format covered by SupportedAudioCodecs (E-AC-3, AC-3, DTS).
func NeedsAudioCompat(tracks []string) bool {
	hasH264 := false
	hasTargetAudio := false
	for _, t := range tracks {
		if t == "V_MPEG4/ISO/AVC" || t == "V_avc1" || t == "V_avc3" || strings.HasPrefix(t, "V_avc1.") || strings.HasPrefix(t, "V_avc3.") {
			hasH264 = true
		}
		switch t {
		case "A_EAC3", "A_ec-3", "A_AC3", "A_ac-3", "A_DTS", "A_dtsc", "A_dtsh", "A_dtsl", "A_dtse":
			hasTargetAudio = true
		default:
			if strings.HasPrefix(t, "A_DTS/") || strings.HasPrefix(t, "A_AC3/") {
				hasTargetAudio = true
			}
		}
	}
	return hasH264 && hasTargetAudio
}

// Probe inspects a host-approved local file using fixed ffprobe arguments and no shell.
func (e *Engine) Probe(ctx context.Context, sourcePath string) (ProbeInfo, error) {
	if e == nil {
		return ProbeInfo{}, ErrUnavailable
	}
	if !regularFile(sourcePath) {
		return ProbeInfo{}, errors.New("Movie file unavailable.")
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, e.ffprobe,
		"-v", "error",
		"-protocol_whitelist", "file",
		"-show_entries", "format=duration:stream=index,codec_type,codec_name,channels",
		"-of", "json",
		sourcePath,
	)
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return ProbeInfo{}, errors.New("Could not inspect audio streams.")
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Index     int    `json:"index"`
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			Channels  int    `json:"channels"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		return ProbeInfo{}, errors.New("Invalid media probe output.")
	}
	info := ProbeInfo{AudioIndex: -1}
	if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
		info.Duration = d
	}
	audioOrd := 0
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			if info.VideoCodec == "" {
				info.VideoCodec = strings.ToLower(st.CodecName)
			}
		case "audio":
			if info.AudioIndex < 0 && SupportedAudioCodecs[strings.ToLower(st.CodecName)] {
				info.AudioIndex = audioOrd
				info.AudioCodec = strings.ToLower(st.CodecName)
				info.AudioChannels = st.Channels
			}
			audioOrd++
		}
	}
	if info.VideoCodec != "h264" || info.AudioIndex < 0 {
		return ProbeInfo{}, errors.New("Movie is not eligible for audio-only conversion.")
	}
	return info, nil
}

// findKeyframe finds the latest video keyframe PTS <= targetSec using ffprobe packet flags.
// Seeking to an exact keyframe prevents mid-GOP audio trimming / A-V desync under -c:v copy.
func (e *Engine) findKeyframe(ctx context.Context, sourcePath string, targetSec float64) float64 {
	if targetSec <= 0.1 {
		return 0
	}
	for _, lookback := range []float64{20, 90} {
		start := math.Max(0, targetSec-lookback)
		end := targetSec + 0.5
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		cmd := exec.CommandContext(pctx, e.ffprobe,
			"-v", "error",
			"-protocol_whitelist", "file",
			"-read_intervals", fmt.Sprintf("%.3f%%%.3f", start, end),
			"-select_streams", "v:0",
			"-show_entries", "packet=pts_time,flags",
			"-of", "csv=p=0",
			sourcePath,
		)
		hideWindow(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = io.Discard
		err := cmd.Run()
		cancel()
		if err != nil {
			continue
		}
		found := false
		best := 0.0
		for _, line := range strings.Split(out.String(), "\n") {
			parts := strings.Split(strings.TrimSpace(line), ",")
			if len(parts) < 2 || !strings.Contains(parts[1], "K") || parts[0] == "N/A" {
				continue
			}
			t, err := strconv.ParseFloat(parts[0], 64)
			if err == nil && !math.IsNaN(t) && t >= 0 && t <= targetSec && (!found || t > best) {
				best = t
				found = true
			}
		}
		if found {
			return best
		}
	}
	return 0
}

type generation struct {
	id          uint64
	dir         string
	offset      float64 // exact source-relative keyframe start timestamp
	cancel      context.CancelFunc
	done        chan struct{}
	retiredAt   time.Time
	lastRead    time.Time
	maxDuration float64
	finished    bool
}

type Session struct {
	engine     *Engine
	movieID    string
	sourcePath string
	info       ProbeInfo
	rootDir    string

	mu           sync.Mutex
	closed       bool
	nextGen      uint64
	seekRevision uint64
	cancelLookup context.CancelFunc
	active       *generation
	gens         map[uint64]*generation
}

// StartSession replaces any previous movie session and initializes a private cache dir
// for movieID. Conversion starts lazily on the first authorized EnsureGeneration call
// or immediately via SyncPlayback.
func (e *Engine) StartSession(movieID, sourcePath string, info ProbeInfo) (*Session, error) {
	if e == nil {
		return nil, ErrUnavailable
	}
	e.Stop()
	rootDir := filepath.Join(e.cacheDir, movieID)
	if err := os.MkdirAll(rootDir, 0700); err != nil {
		return nil, errors.New("Could not create temporary media cache.")
	}
	s := &Session{
		engine:     e,
		movieID:    movieID,
		sourcePath: sourcePath,
		info:       info,
		rootDir:    rootDir,
		gens:       make(map[uint64]*generation),
	}
	e.mu.Lock()
	e.active = s
	e.mu.Unlock()
	return s, nil
}

// ActiveStatus returns the current generation ID and its source-relative offset.
func (s *Session) ActiveStatus() (genID uint64, offset float64) {
	if s == nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return 0, 0
	}
	return s.active.id, s.active.offset
}

// SyncPlayback reuses a generation only inside its published window.
// Called ONLY from authorized server playback mutations or initial selection.
func (s *Session) SyncPlayback(position float64, force bool) (uint64, float64, error) {
	return s.syncPlayback(context.Background(), position, force, 0)
}

// QueueSeek registers even cache hits while the caller holds the room lock.
// Only a subsequent seek (not play/pause) supersedes the lookup.
func (s *Session) QueueSeek(position float64, revision uint64, notify func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || revision <= s.seekRevision {
		return
	}
	if s.cancelLookup != nil {
		s.cancelLookup()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelLookup, s.seekRevision = cancel, revision
	go func() {
		defer cancel()
		if _, _, err := s.syncPlayback(ctx, position, false, revision); err == nil {
			notify()
		}
	}()
}

func (s *Session) syncPlayback(ctx context.Context, position float64, force bool, revision uint64) (uint64, float64, error) {
	if s == nil {
		return 0, 0, ErrUnavailable
	}
	if position < 0 || math.IsNaN(position) || math.IsInf(position, 0) {
		position = 0
	}
	if s.info.Duration > 0 && position >= s.info.Duration {
		position = math.Max(0, s.info.Duration-1)
	}
	s.mu.Lock()
	if s.closed || revision != s.seekRevision {
		s.mu.Unlock()
		return 0, 0, ErrUnavailable
	}
	if !force && s.active != nil {
		cur := s.active
		maxCovered := cur.offset + cur.maxDuration
		if position >= cur.offset && position <= maxCovered {
			id, off := cur.id, cur.offset
			s.mu.Unlock()
			return id, off, nil
		}
	}
	s.mu.Unlock()

	kf := s.engine.findKeyframe(ctx, s.sourcePath, position)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || revision != s.seekRevision {
		return 0, 0, ErrUnavailable
	}
	// Validation and installation share the lock with QueueSeek.
	if s.active != nil && !force {
		cur := s.active
		if cur.offset <= position && math.Abs(cur.offset-kf) < 0.25 && position <= cur.offset+cur.maxDuration {
			return cur.id, cur.offset, nil
		}
	}
	if s.active != nil {
		s.active.retiredAt = time.Now()
		s.active.cancel()
	}
	s.nextGen++
	id := s.nextGen
	dir := filepath.Join(s.rootDir, fmt.Sprintf("g%d", id))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return 0, 0, errors.New("Could not prepare media cache.")
	}
	ctx, cancel := context.WithCancel(context.Background())
	g := &generation{
		id:       id,
		dir:      dir,
		offset:   kf,
		cancel:   cancel,
		done:     make(chan struct{}),
		lastRead: time.Now(),
	}
	s.gens[id] = g
	s.active = g
	s.evictLocked()
	go s.runFFmpeg(ctx, g)
	return g.id, g.offset, nil
}

func (s *Session) runFFmpeg(ctx context.Context, g *generation) {
	defer close(g.done)
	args := []string{
		"-hide_banner", "-nostdin", "-loglevel", "error",
		"-protocol_whitelist", "file",
	}
	if g.offset > 0 {
		// Lock video copy and AAC transcode to the same keyframe; without -noaccurate_seek,
		// FFmpeg trims audio to -ss while dropping video back to the prior keyframe (up to GOP-length gap).
		args = append(args, "-noaccurate_seek", "-ss", fmt.Sprintf("%.6f", g.offset))
	}
	args = append(args,
		"-readrate", "4", "-readrate_initial_burst", "10",
		"-i", s.sourcePath,
		"-map", "0:v:0",
		"-map", fmt.Sprintf("0:a:%d", s.info.AudioIndex),
		"-sn",
		"-c:v", "copy",
		"-c:a", "aac", "-b:a", "192k", "-ac", "2", "-ar", "48000",
		"-avoid_negative_ts", "make_zero",
		"-f", "hls",
		"-hls_time", strconv.Itoa(segmentSeconds),
		"-hls_list_size", "0",
		"-hls_playlist_type", "event",
		"-hls_segment_type", "fmp4",
		"-hls_fmp4_init_filename", "init.mp4",
		"-hls_segment_filename", "seg-%05d.m4s",
		"-hls_flags", "temp_file+independent_segments",
		"index.m3u8",
	)
	cmd := exec.CommandContext(ctx, s.engine.ffmpeg, args...)
	cmd.Dir = g.dir
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		s.mu.Lock()
		g.finished = true
		s.mu.Unlock()
		return
	}
	s.engine.job.attach(cmd)

	// Poll generated duration and enforce the disk cache ceiling while FFmpeg runs.
	stopPoll := make(chan struct{})
	go func() {
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPoll:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				dur := playlistDuration(filepath.Join(g.dir, "index.m3u8"))
				s.mu.Lock()
				if dur > g.maxDuration {
					g.maxDuration = dur
				}
				overCap := s.totalBytesLocked() > MaxCacheBytes
				s.evictLocked()
				s.mu.Unlock()
				if overCap {
					g.cancel()
					return
				}
			}
		}
	}()

	err := cmd.Wait()
	close(stopPoll)
	dur := playlistDuration(filepath.Join(g.dir, "index.m3u8"))
	s.mu.Lock()
	if dur > g.maxDuration {
		g.maxDuration = dur
	}
	g.finished = err == nil || ctx.Err() == nil
	s.mu.Unlock()
}

func playlistDuration(path string) float64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return publishedDuration(data)
}

func publishedDuration(data []byte) float64 {
	total := 0.0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "#EXTINF:") {
			raw := strings.TrimPrefix(line, "#EXTINF:")
			if comma := strings.IndexByte(raw, ','); comma >= 0 {
				raw = raw[:comma]
			}
			if d, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && d > 0 {
				total += d
			}
		}
	}
	return total
}

func dirSize(dir string) int64 {
	var total int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total
}

func (s *Session) totalBytesLocked() int64 {
	var total int64
	for _, g := range s.gens {
		total += dirSize(g.dir)
	}
	return total
}

// evictLocked removes retired generations beyond maxGenerationsKept, past graceRetention,
// or when total disk usage exceeds MaxCacheBytes. Active generation is never evicted while running.
func (s *Session) evictLocked() {
	now := time.Now()
	var retired []*generation
	for _, g := range s.gens {
		if s.active != nil && g.id == s.active.id {
			continue
		}
		retired = append(retired, g)
	}
	slices.SortFunc(retired, func(a, b *generation) int { return int(a.id) - int(b.id) })
	for _, g := range retired {
		stale := !g.retiredAt.IsZero() && now.Sub(g.retiredAt) > graceRetention && now.Sub(g.lastRead) > graceRetention
		tooMany := len(s.gens) > maxGenerationsKept
		overBudget := s.totalBytesLocked() > MaxCacheBytes
		if stale || tooMany || overBudget {
			g.cancel()
			delete(s.gens, g.id)
			go func(dir string, done <-chan struct{}) {
				<-done
				_ = os.RemoveAll(dir)
			}(g.dir, g.done)
		}
	}
}

// CacheBytes returns current disk bytes occupied by this session's cache.
func (s *Session) CacheBytes() int64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalBytesLocked()
}

// OpenAsset validates genToken and asset against strict allowlists and returns the
// file bytes (or per-viewer rewritten playlist) without exposing paths or tokens.
func (s *Session) OpenAsset(ctx context.Context, genToken, asset, viewer string) (data []byte, file *os.File, size int64, contentType string, err error) {
	if s == nil {
		return nil, nil, 0, "", ErrUnavailable
	}
	gm := genPattern.FindStringSubmatch(genToken)
	if gm == nil || !assetPattern.MatchString(asset) {
		return nil, nil, 0, "", ErrInvalid
	}
	genID, _ := strconv.ParseUint(gm[1], 10, 64)
	s.mu.Lock()
	g := s.gens[genID]
	isClosed := s.closed
	s.mu.Unlock()
	if isClosed || g == nil {
		return nil, nil, 0, "", ErrNotFound
	}
	target := filepath.Join(g.dir, asset)
	// For index.m3u8 of a brand new generation, wait briefly for init + first completed segment.
	if asset == "index.m3u8" {
		deadline := time.Now().Add(readyTimeout)
	waitReady:
		for {
			_, e1 := os.Stat(target)
			_, e2 := os.Stat(filepath.Join(g.dir, "seg-00000.m4s"))
			if e1 == nil && e2 == nil {
				break waitReady
			}
			select {
			case <-ctx.Done():
				return nil, nil, 0, "", ctx.Err()
			case <-g.done:
				if _, e1 = os.Stat(target); e1 != nil {
					return nil, nil, 0, "", ErrNotFound
				}
				break waitReady
			case <-time.After(40 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				return nil, nil, 0, "", ErrNotFound
			}
		}
		raw, rerr := os.ReadFile(target)
		if rerr != nil {
			return nil, nil, 0, "", ErrNotFound
		}
		// The first playlist may be served before the producer's initial 400 ms poll.
		covered := publishedDuration(raw)
		s.mu.Lock()
		g.maxDuration = max(g.maxDuration, covered)
		g.lastRead = time.Now()
		s.mu.Unlock()
		if viewer != "" && viewerPattern.MatchString(viewer) {
			raw = rewritePlaylistViewer(raw, viewer)
		}
		return raw, nil, int64(len(raw)), "application/vnd.apple.mpegurl", nil
	}
	f, ferr := os.Open(target)
	if ferr != nil {
		return nil, nil, 0, "", ErrNotFound
	}
	info, serr := f.Stat()
	if serr != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, 0, "", ErrNotFound
	}
	s.mu.Lock()
	g.lastRead = time.Now()
	s.mu.Unlock()
	return nil, f, info.Size(), "video/mp4", nil
}

// rewritePlaylistViewer appends the non-secret viewer identifier to relative HLS URIs
// so per-viewer HttpOnly cookie selection works on every segment without leaking tokens.
func rewritePlaylistViewer(raw []byte, viewer string) []byte {
	suffix := "?viewer=" + viewer
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, `#EXT-X-MAP:URI="`) && strings.HasSuffix(trimmed, `"`) {
			name := strings.TrimSuffix(strings.TrimPrefix(trimmed, `#EXT-X-MAP:URI="`), `"`)
			if assetPattern.MatchString(name) {
				lines[i] = `#EXT-X-MAP:URI="` + name + suffix + `"`
			}
		} else if assetPattern.MatchString(trimmed) {
			lines[i] = trimmed + suffix
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// Close cancels all generations, waits for FFmpeg processes to exit, and deletes the movie cache.
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.cancelLookup != nil {
		s.cancelLookup()
	}
	var dones []<-chan struct{}
	for _, g := range s.gens {
		g.cancel()
		dones = append(dones, g.done)
	}
	s.gens = nil
	s.active = nil
	dir := s.rootDir
	s.mu.Unlock()

	for _, done := range dones {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}
