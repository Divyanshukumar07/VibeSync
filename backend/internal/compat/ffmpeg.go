// Package compat runs bounded, host-only FFmpeg audio-compatibility conversions
// (H.264 stream-copy + AAC-LC stereo fMP4/HLS) using a Go-managed sliding playlist,
// refcounted SegmentStore, explicit worker lifecycle states, and safe cache cleanup.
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
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxGenerationsKept = 3 // allow active + recent grace during rapid seeks
	genGraceRetention  = 15 * time.Second
	segmentSeconds     = 2
	probeTimeout       = 6 * time.Second
	readyTimeout       = 12 * time.Second
	readyTargetWait    = 1800 * time.Millisecond
	pauseStopGrace     = 8 * time.Second
	maxCrashRetries    = 3
	minPublishedSegs   = 3
	orphanLocklessAge  = 5 * time.Minute
	minResumeHeadroom  = 32 * 1024 * 1024
)

var (
	viewerPattern       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	cacheDirNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16}$`)
	movieIDPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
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
	Duration        float64
	FormatStartTime float64
	VideoCodec      string
	AudioIndex      int
	AudioCodec      string
	AudioChannels   int
	BitrateBps      float64
	AudioTracks     []AudioTrack
	DefaultAudio    int
	MultiAudio      bool
}

// Engine owns FFmpeg discovery, persistent cache configuration, OS lock ownership,
// draining-directory accounting, and bounded shutdown across movie sessions.
type Engine struct {
	ffmpeg     string
	ffprobe    string
	cacheRoot  string
	cacheDir   string
	configPath string
	lockFile   *os.File
	job        *jobGuard
	rootCtx    context.Context
	rootCancel context.CancelFunc
	closeOnce  sync.Once

	mu                sync.Mutex
	closed            bool
	limitMiB          int
	sessionEpoch      uint64
	active            *Session
	drainingDirs      []string // session dirs awaiting final deletion after locked-file retry
	drainingBytes     int64    // cached recursive size of drainingDirs (no disk scan on Stats)
	rootOverheadBytes int64    // cached size of owner.lock / stray root entries
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func regularFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && !isReparsePoint(path)
}

const (
	minAVFormatMajor     = 60 // FFmpeg 6.1+ (libavformat >= 60.16) provides -readrate_initial_burst
	minAVFormatMinorAt60 = 16
	versionProbeTimeout  = 2 * time.Second
	versionProbeMaxBytes = 8 * 1024
)

// RuntimeInfo describes a validated FFmpeg/FFprobe binary pair.
type RuntimeInfo struct {
	FFmpegVersion  string
	FFprobeVersion string
	AVFormatMajor  int
	AVFormatMinor  int
}

var avformatVersionRe = regexp.MustCompile(`(?m)^libavformat\s+(\d+)\.\s*(\d+)\.\d+`)

func parseToolVersion(tool, raw string) (version string, avfMajor, avfMinor int, err error) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return "", 0, 0, fmt.Errorf("%s returned empty version output", tool)
	}
	prefix := tool + " version "
	first := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(first, prefix) {
		return "", 0, 0, fmt.Errorf("%s version header invalid", tool)
	}
	rest := strings.TrimSpace(strings.TrimPrefix(first, prefix))
	if fields := strings.Fields(rest); len(fields) > 0 {
		version = fields[0]
	}
	m := avformatVersionRe.FindStringSubmatch(raw)
	if m == nil {
		return "", 0, 0, fmt.Errorf("%s version output missing libavformat version", tool)
	}
	avfMajor, err = strconv.Atoi(m[1])
	if err != nil {
		return "", 0, 0, fmt.Errorf("%s invalid libavformat major version", tool)
	}
	avfMinor, err = strconv.Atoi(m[2])
	if err != nil {
		return "", 0, 0, fmt.Errorf("%s invalid libavformat minor version", tool)
	}
	return version, avfMajor, avfMinor, nil
}

func probeToolVersion(path, tool string) (version string, avfMajor, avfMinor int, err error) {
	if !regularFile(path) {
		return "", 0, 0, fmt.Errorf("%s missing or not a regular file", tool)
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-hide_banner", "-version")
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return "", 0, 0, fmt.Errorf("%s failed to launch: %w", tool, err)
	}
	if err := cmd.Wait(); err != nil {
		return "", 0, 0, fmt.Errorf("%s exited with error: %w", tool, err)
	}
	data := out.Bytes()
	if len(data) > versionProbeMaxBytes {
		data = data[:versionProbeMaxBytes]
	}
	return parseToolVersion(tool, string(data))
}

// ValidateRuntime verifies that both ffmpeg and ffprobe exist as regular non-reparse
// files, execute cleanly, report compatible libavformat versions (>= 60.16, FFmpeg 6.1+),
// and share the same libavformat major version.
func ValidateRuntime(ffmpeg, ffprobe string) (RuntimeInfo, error) {
	ffVer, ffMaj, ffMin, err := probeToolVersion(ffmpeg, "ffmpeg")
	if err != nil {
		return RuntimeInfo{}, err
	}
	if ffMaj < minAVFormatMajor || (ffMaj == minAVFormatMajor && ffMin < minAVFormatMinorAt60) {
		return RuntimeInfo{}, fmt.Errorf("ffmpeg version %s (libavformat %d.%d) is older than required FFmpeg 6.1 (libavformat >= 60.16)", ffVer, ffMaj, ffMin)
	}
	fpVer, fpMaj, _, err := probeToolVersion(ffprobe, "ffprobe")
	if err != nil {
		return RuntimeInfo{}, err
	}
	if fpMaj != ffMaj {
		return RuntimeInfo{}, fmt.Errorf("ffmpeg/ffprobe libavformat major mismatch: %d vs %d", ffMaj, fpMaj)
	}
	return RuntimeInfo{
		FFmpegVersion:  ffVer,
		FFprobeVersion: fpVer,
		AVFormatMajor:  ffMaj,
		AVFormatMinor:  ffMin,
	}, nil
}

// Open locates and validates an absolute FFmpeg/FFprobe pair without searching PATH.
// In dev/test builds, VIBESYNC_FFMPEG_DIR may point to the directory containing
// ffmpeg.exe and ffprobe.exe (or its bin/ subdirectory). In packaged builds,
// <exeDir>/runtime/ffmpeg is checked.
func Open() *Engine {
	openCandidate := func(dir string) (found bool, eng *Engine) {
		ff := filepath.Join(dir, exeName("ffmpeg"))
		fp := filepath.Join(dir, exeName("ffprobe"))
		hasFF := regularFile(ff)
		hasFP := regularFile(fp)
		if !hasFF && !hasFP {
			return false, nil
		}
		if !hasFF || !hasFP {
			log.Printf("compat: incomplete FFmpeg runtime in %s (need both %s and %s)", dir, exeName("ffmpeg"), exeName("ffprobe"))
			return true, nil
		}
		if _, err := ValidateRuntime(ff, fp); err != nil {
			log.Printf("compat: rejected FFmpeg runtime in %s: %v", dir, err)
			return true, nil
		}
		return true, openPaths(ff, fp)
	}

	if env := strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")); env != "" {
		if !filepath.IsAbs(env) {
			log.Printf("compat: ignoring non-absolute VIBESYNC_FFMPEG_DIR")
			return nil
		}
		for _, dir := range []string{env, filepath.Join(env, "bin")} {
			if found, eng := openCandidate(dir); found {
				return eng
			}
		}
		log.Printf("compat: no FFmpeg runtime found in VIBESYNC_FFMPEG_DIR=%s", env)
		return nil
	}

	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		for _, dir := range []string{
			filepath.Join(base, "runtime", "ffmpeg"),
			filepath.Join(base, "runtime", "ffmpeg", "bin"),
		} {
			if found, eng := openCandidate(dir); found {
				return eng
			}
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
	return openPathsWithConfig(ffmpeg, ffprobe, defaultCacheRoot(), DefaultConfigPath())
}

func openPathsIn(ffmpeg, ffprobe, cacheRoot string) *Engine {
	return openPathsWithConfig(ffmpeg, ffprobe, cacheRoot, "")
}

func openPathsWithConfig(ffmpeg, ffprobe, cacheRoot, configPath string) *Engine {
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
	// Bound orphan sweep duration so huge leftover caches cannot stall startup.
	sweepOrphanCaches(cacheRoot, cacheDir, 2*time.Second)
	cfg := loadConfig(configPath)
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		ffmpeg:     filepath.Clean(ffmpeg),
		ffprobe:    filepath.Clean(ffprobe),
		cacheRoot:  cacheRoot,
		cacheDir:   cacheDir,
		configPath: configPath,
		lockFile:   lockFile,
		job:        newJobGuard(),
		rootCtx:    ctx,
		rootCancel: cancel,
		limitMiB:   cfg.CacheLimitMiB,
	}
	e.refreshRootOverheadLocked()
	return e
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
func sweepOrphanCaches(cacheRoot, selfDir string, budget time.Duration) {
	if isReparsePoint(cacheRoot) {
		return
	}
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		return
	}
	deadline := time.Now().Add(budget)
	selfName := filepath.Base(selfDir)
	for _, entry := range entries {
		if budget > 0 && time.Now().After(deadline) {
			return
		}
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
			// Remove children while holding the lock, then close lock and remove dir.
			if !hasReparseChild(dir) {
				subEntries, rerr := os.ReadDir(dir)
				if rerr == nil {
					for _, se := range subEntries {
						if se.Name() == "owner.lock" {
							continue
						}
						p := filepath.Join(dir, se.Name())
						if se.IsDir() {
							_, _ = removeDirSafe(p)
						} else {
							_, _ = removeWithRetry(p)
						}
					}
				}
			}
			_ = lf.Close()
			if !hasReparseChild(dir) {
				_, _ = removeDirSafe(dir)
			}
			continue
		}
		if _, err := os.Lstat(lockPath); os.IsNotExist(err) {
			if info, serr := os.Lstat(dir); serr == nil && time.Since(info.ModTime()) > orphanLocklessAge && !hasReparseChild(dir) {
				_, _ = removeDirSafe(dir)
			}
		}
	}
}

func (e *Engine) configuredLimitBytes() int64 {
	if e == nil {
		return int64(DefaultCacheMiB) * 1024 * 1024
	}
	e.mu.Lock()
	mib := e.limitMiB
	e.mu.Unlock()
	if !ValidCacheLimitMiB(mib) {
		mib = DefaultCacheMiB
	}
	return int64(mib) * 1024 * 1024
}

func (e *Engine) effectiveLimitInfo(usedBytes int64) (configured, effective int64, lowDisk bool) {
	configured = e.configuredLimitBytes()
	effective = configured
	if e == nil || e.cacheDir == "" {
		return configured, effective, false
	}
	if free, ok := diskFreeBytes(e.cacheDir); ok {
		freeSigned := int64(min(free, uint64(math.MaxInt64/2)))
		availForCache := usedBytes + freeSigned - MinFreeDiskReserve
		if availForCache < 0 {
			availForCache = 0
		}
		if availForCache < effective {
			effective = availForCache
			lowDisk = freeSigned < MinFreeDiskReserve
		}
	}
	return configured, effective, lowDisk
}

func (e *Engine) refreshRootOverheadLocked() {
	if e.cacheDir == "" {
		e.rootOverheadBytes = 0
		return
	}
	var total int64
	activeName := ""
	if e.active != nil {
		activeName = filepath.Base(e.active.rootDir)
	}
	entries, err := os.ReadDir(e.cacheDir)
	if err == nil {
		for _, ent := range entries {
			name := ent.Name()
			if name == activeName {
				continue
			}
			p := filepath.Join(e.cacheDir, name)
			already := false
			for _, d := range e.drainingDirs {
				if d == p {
					already = true
					break
				}
			}
			if already || ent.Type()&os.ModeSymlink != 0 || isReparsePoint(p) {
				continue
			}
			if ent.IsDir() {
				total += dirSizeRecursive(p)
			} else if info, serr := ent.Info(); serr == nil && info.Mode().IsRegular() {
				total += alignToBlock(info.Size())
			}
		}
	}
	e.rootOverheadBytes = total
}

func (e *Engine) engineOverheadBytes() int64 {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.drainingBytes + e.rootOverheadBytes
}

func (e *Engine) TotalTrackedBytes() int64 {
	if e == nil {
		return 0
	}
	// Maintenance already takes session -> engine. Never wait for a
	// session while holding the engine mutex, including during replacement.
	for {
		e.mu.Lock()
		sess := e.active
		e.mu.Unlock()
		used := sess.CacheBytes()
		e.mu.Lock()
		current := e.active == sess
		used += e.drainingBytes + e.rootOverheadBytes
		e.mu.Unlock()
		if current {
			return used
		}
	}
}

// CacheStats returns current cache usage, configured/effective limits, budget constraints, and worker status.
func (e *Engine) Stats() CacheStats {
	if e == nil {
		return CacheStats{
			CacheLimitMiB:        DefaultCacheMiB,
			ConfiguredLimitBytes: int64(DefaultCacheMiB) * 1024 * 1024,
			EffectiveLimitBytes:  int64(DefaultCacheMiB) * 1024 * 1024,
			Location:             defaultCacheRoot(),
		}
	}
	e.mu.Lock()
	mib := e.limitMiB
	sess := e.active
	loc := e.cacheRoot
	e.mu.Unlock()
	used := e.TotalTrackedBytes()
	configured, effective, lowDisk := e.effectiveLimitInfo(used)
	st := CacheStats{
		UsedBytes:            used,
		ConfiguredLimitBytes: configured,
		EffectiveLimitBytes:  effective,
		CacheLimitMiB:        mib,
		Location:             loc,
		LowDisk:              lowDisk,
		ActiveMovie:          sess != nil,
	}
	if sess != nil {
		st.WorkerState, st.Turnovers = sess.StatusSummary()
		bps, td, reason := sess.BudgetInputs()
		b := ComputeBufferBudget(effective, bps, td, 0)
		st.Constrained = b.RetentionDegraded
		st.Infeasible = b.Infeasible
		st.MinRequiredBytes = b.MinRequiredBytes
		st.EffectiveRetentionSec = b.RetentionSec
		st.EffectiveAheadSec = b.AheadSeconds
		if reason != "" {
			st.BackpressureReason = reason
		} else if b.Infeasible {
			st.BackpressureReason = "cap-too-small"
		} else if b.RetentionDegraded {
			st.BackpressureReason = "retention-degraded"
		}
	}
	return st
}

// SetCacheLimitMiB validates, persists atomically, updates the live engine limit,
// and immediately triggers safe eviction without disrupting active reader handles.
func (e *Engine) SetCacheLimitMiB(mib int) (CacheStats, error) {
	if !ValidCacheLimitMiB(mib) {
		return e.Stats(), errors.New("Choose 256, 512 or 1024 MiB.")
	}
	if e == nil {
		return CacheStats{CacheLimitMiB: mib}, ErrUnavailable
	}
	if e.configPath != "" {
		if err := saveConfig(e.configPath, Config{CacheLimitMiB: mib}); err != nil {
			return e.Stats(), err
		}
	}
	e.mu.Lock()
	e.limitMiB = mib
	sess := e.active
	e.mu.Unlock()
	if sess != nil {
		sess.TriggerMaintenance()
	}
	return e.Stats(), nil
}

// ClearUnusedCache safely reclaims unreferenced compatibility data while never
// deleting active reader handles or another VibeSync instance's cache.
func (e *Engine) ClearUnusedCache() ClearResult {
	start := time.Now()
	if e == nil {
		return ClearResult{}
	}
	var reclaimed int64
	var skipped int
	var preserved int64

	e.mu.Lock()
	sess := e.active
	draining := append([]string(nil), e.drainingDirs...)
	e.drainingDirs = nil
	e.mu.Unlock()

	var remainingDraining []string
	var remainingDrainingBytes int64
	for _, d := range draining {
		r, s := removeDirSafe(d)
		reclaimed += r
		skipped += s
		if s > 0 {
			remainingDraining = append(remainingDraining, d)
			remainingDrainingBytes += dirSizeRecursive(d)
		}
	}
	e.mu.Lock()
	e.drainingDirs = append(e.drainingDirs, remainingDraining...)
	e.drainingBytes += remainingDrainingBytes
	if len(draining) > 0 && len(remainingDraining) == 0 && len(e.drainingDirs) == 0 {
		e.drainingBytes = 0
	}
	e.refreshRootOverheadLocked()
	e.mu.Unlock()

	if sess != nil {
		r, s, p := sess.ClearUnused()
		reclaimed += r
		skipped += s
		preserved += p
	} else {
		// Idle: clear everything inside our own cacheDir except owner.lock.
		entries, err := os.ReadDir(e.cacheDir)
		if err == nil {
			for _, ent := range entries {
				if ent.Name() == "owner.lock" {
					continue
				}
				p := filepath.Join(e.cacheDir, ent.Name())
				if ent.Type()&os.ModeSymlink != 0 || isReparsePoint(p) {
					skipped++
					continue
				}
				if ent.IsDir() {
					r, s := removeDirSafe(p)
					reclaimed += r
					skipped += s
				} else {
					var sz int64
					if info, serr := ent.Info(); serr == nil && info.Mode().IsRegular() {
						sz = alignToBlock(info.Size())
					}
					if ok, _ := removeWithRetry(p); ok {
						reclaimed += sz
					} else {
						skipped++
					}
				}
			}
		}
	}
	// Safely sweep abandoned sibling caches owned by crashed VibeSync instances.
	sweepOrphanCaches(e.cacheRoot, e.cacheDir, 2*time.Second)

	e.mu.Lock()
	e.refreshRootOverheadLocked()
	e.mu.Unlock()
	remaining := e.TotalTrackedBytes()
	return ClearResult{
		ReclaimedBytes:       reclaimed,
		RemainingUsedBytes:   remaining,
		SkippedLockedCount:   skipped,
		ActivePreservedBytes: preserved,
		DurationMs:           time.Since(start).Milliseconds(),
	}
}

// Close executes a bounded, idempotent shutdown: rejects new jobs, cancels all FFmpeg
// work with a shared deadline, cleans cache children while holding owner.lock,
// closes the lock, removes the cache directory, and closes the Job Object.
func (e *Engine) Close() {
	if e == nil {
		return
	}
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		s := e.active
		e.active = nil
		draining := append([]string(nil), e.drainingDirs...)
		e.drainingDirs = nil
		e.mu.Unlock()

		e.rootCancel()
		if s != nil {
			s.closeWithDeadline(2500 * time.Millisecond)
		}
		// Force-terminate anything still alive in our Job Object / process group.
		e.job.terminate()

		// Clean cache contents while still holding owner.lock so no peer probes mid-delete.
		for _, d := range draining {
			_, _ = removeDirSafe(d)
		}
		if e.cacheDir != "" && !isReparsePoint(e.cacheDir) && !hasReparseChild(e.cacheDir) {
			entries, err := os.ReadDir(e.cacheDir)
			if err == nil {
				for _, ent := range entries {
					if ent.Name() == "owner.lock" {
						continue
					}
					p := filepath.Join(e.cacheDir, ent.Name())
					if ent.IsDir() {
						_, _ = removeDirSafe(p)
					} else {
						_, _ = removeWithRetry(p)
					}
				}
			}
		}
		if e.lockFile != nil {
			_ = e.lockFile.Close()
			e.lockFile = nil
		}
		if e.cacheDir != "" && !isReparsePoint(e.cacheDir) {
			_, _ = removeDirSafe(e.cacheDir)
		}
		e.job.close()
	})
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
		s.closeWithDeadline(2500 * time.Millisecond)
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
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return ProbeInfo{}, ErrUnavailable
	}
	if !regularFile(sourcePath) {
		return ProbeInfo{}, errors.New("Movie file unavailable.")
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	mergedCtx, mergedCancel := mergeCancel(baseCtx, e.rootCtx)
	defer mergedCancel()
	pctx, cancel := context.WithTimeout(mergedCtx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, e.ffprobe,
		"-v", "error",
		"-protocol_whitelist", "file",
		"-show_entries", "format=duration,bit_rate,start_time:stream=index,codec_type,codec_name,channels,bit_rate",
		"-of", "json",
		sourcePath,
	)
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return ProbeInfo{}, errors.New("Could not inspect audio streams.")
	}
	e.job.attach(cmd)
	if err := cmd.Wait(); err != nil {
		return ProbeInfo{}, errors.New("Could not inspect audio streams.")
	}
	var parsed struct {
		Format struct {
			Duration  string `json:"duration"`
			BitRate   string `json:"bit_rate"`
			StartTime string `json:"start_time"`
		} `json:"format"`
		Streams []struct {
			Index     int    `json:"index"`
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			Channels  int    `json:"channels"`
			BitRate   string `json:"bit_rate"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		return ProbeInfo{}, errors.New("Invalid media probe output.")
	}
	info := ProbeInfo{AudioIndex: -1}
	if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
		info.Duration = d
	}
	if br, err := strconv.ParseFloat(parsed.Format.BitRate, 64); err == nil && br > 0 && !math.IsNaN(br) && !math.IsInf(br, 0) {
		info.BitrateBps = br
	}
	if st, err := strconv.ParseFloat(parsed.Format.StartTime, 64); err == nil && !math.IsNaN(st) && !math.IsInf(st, 0) {
		info.FormatStartTime = st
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

func mergeCancel(a, b context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(a)
	stop := context.AfterFunc(b, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// parseFrameMD5StartPTS extracts the raw source PTS (in seconds) of the first video
// packet emitted by ffmpeg -copyts -frames:v 1 -f framemd5 pipe:1.
func parseFrameMD5StartPTS(data []byte) (float64, bool) {
	num, den := 1.0, 1000.0
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "#tb 0:") {
			tb := strings.TrimSpace(strings.TrimPrefix(line, "#tb 0:"))
			parts := strings.Split(tb, "/")
			if len(parts) == 2 {
				n, e1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
				d, e2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
				if e1 == nil && e2 == nil && n > 0 && d > 0 {
					num, den = n, d
				}
			}
			continue
		}
		if strings.HasPrefix(line, "0,") {
			fields := strings.Split(line, ",")
			if len(fields) < 3 {
				return 0, false
			}
			pts, err := strconv.ParseFloat(strings.TrimSpace(fields[2]), 64)
			if err != nil || math.IsNaN(pts) || math.IsInf(pts, 0) || pts < 0 {
				return 0, false
			}
			return pts * num / den, true
		}
	}
	return 0, false
}

// probeActualSeekPTS runs the exact same FFmpeg input-seek demuxer flags used by runBatch
// (with -copyts) to discover the true source PTS where playback begins. Real MKVs with
// B-frames or non-zero start_time can snap -ss kf back by an entire GOP (2-10+ seconds).
func (e *Engine) probeActualSeekPTS(ctx context.Context, sourcePath string, seekArg float64) (float64, bool) {
	mergedCtx, mergedCancel := mergeCancel(ctx, e.rootCtx)
	defer mergedCancel()
	pctx, cancel := context.WithTimeout(mergedCtx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, e.ffmpeg,
		"-hide_banner", "-nostdin", "-loglevel", "error",
		"-protocol_whitelist", "file",
		"-copyts",
		"-noaccurate_seek", "-ss", fmt.Sprintf("%.6f", seekArg),
		"-i", sourcePath,
		"-map", "0:v:0",
		"-c:v", "copy",
		"-frames:v", "1",
		"-f", "framemd5", "pipe:1",
	)
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return 0, false
	}
	e.job.attach(cmd)
	if err := cmd.Wait(); err != nil {
		return 0, false
	}
	return parseFrameMD5StartPTS(out.Bytes())
}

// findSeekStart determines the -ss argument and exact zero-based movie timestamp
// (rawPts - formatStartTime) matching FFmpeg's actual first output video packet.
func (e *Engine) findSeekStart(ctx context.Context, sourcePath string, targetSec, formatStartTime float64) (seekArg, actualOffset float64, err error) {
	if targetSec <= 0.1 {
		return 0, 0, nil
	}
	if rawPts, ok := e.probeActualSeekPTS(ctx, sourcePath, targetSec); ok {
		return targetSec, math.Max(0, rawPts-formatStartTime), nil
	}
	kf, kerr := e.findKeyframe(ctx, sourcePath, targetSec)
	if kerr != nil {
		return 0, 0, kerr
	}
	return kf, math.Max(0, kf-formatStartTime), nil
}

// findContinuationSeek selects a seekArg whose actual FFmpeg starting PTS avoids
// jumping backwards over already-emitted segments while reporting the true offset.
func (e *Engine) findContinuationSeek(ctx context.Context, sourcePath string, resumeFrom, formatStartTime, duration float64) (seekArg, actualOffset float64, ok bool) {
	kf, found := e.findNextKeyframe(ctx, sourcePath, resumeFrom)
	if !found {
		return 0, 0, false
	}
	maxArg := duration - 0.25
	var lastArg, lastOff float64
	haveLast := false
	for _, bump := range []float64{0, 0.5, 1.5, 3.0} {
		cand := kf + bump
		if duration > 0 && cand > maxArg {
			if bump > 0 {
				break
			}
			cand = kf
		}
		if rawPts, okProbe := e.probeActualSeekPTS(ctx, sourcePath, cand); okProbe {
			off := math.Max(0, rawPts-formatStartTime)
			lastArg, lastOff, haveLast = cand, off, true
			if off >= resumeFrom-0.25 {
				return cand, off, true
			}
		}
	}
	if haveLast {
		return lastArg, lastOff, true
	}
	return kf, math.Max(0, kf-formatStartTime), true
}

// findKeyframe finds the latest video keyframe PTS <= targetSec using ffprobe packet flags.
// Returns an explicit error instead of silently falling back to 0 under host load.
func (e *Engine) findKeyframe(ctx context.Context, sourcePath string, targetSec float64) (float64, error) {
	if targetSec <= 0.1 {
		return 0, nil
	}
	mergedCtx, mergedCancel := mergeCancel(ctx, e.rootCtx)
	defer mergedCancel()
	for _, lookback := range []float64{20, 90} {
		if mergedCtx.Err() != nil {
			return 0, mergedCtx.Err()
		}
		start := math.Max(0, targetSec-lookback)
		end := targetSec + 0.5
		pctx, cancel := context.WithTimeout(mergedCtx, probeTimeout)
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
		err := cmd.Start()
		if err == nil {
			e.job.attach(cmd)
			err = cmd.Wait()
		}
		cancel()
		if err != nil {
			if mergedCtx.Err() != nil {
				return 0, mergedCtx.Err()
			}
			continue
		}
		found := false
		best := 0.0
		for _, line := range strings.Split(out.String(), "\n") {
			parts := strings.Split(strings.TrimSpace(line), ",")
			if len(parts) < 2 || !strings.Contains(parts[1], "K") || parts[0] == "N/A" {
				continue
			}
			t, perr := strconv.ParseFloat(parts[0], 64)
			if perr == nil && !math.IsNaN(t) && t >= 0 && t <= targetSec && (!found || t > best) {
				best = t
				found = true
			}
		}
		if found {
			return best, nil
		}
	}
	return 0, errors.New("Could not locate a video keyframe for seeking.")
}

// findNextKeyframe locates the earliest video keyframe PTS >= targetSec - 0.05
// for seamless continuation after pause or ahead-cap worker stop.
func (e *Engine) findNextKeyframe(ctx context.Context, sourcePath string, targetSec float64) (float64, bool) {
	if targetSec <= 0.1 {
		return 0, true
	}
	mergedCtx, mergedCancel := mergeCancel(ctx, e.rootCtx)
	defer mergedCancel()
	for _, lookahead := range []float64{30.0, 90.0} {
		if mergedCtx.Err() != nil {
			return 0, false
		}
		start := math.Max(0, targetSec-0.25)
		end := targetSec + lookahead
		pctx, cancel := context.WithTimeout(mergedCtx, probeTimeout)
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
		err := cmd.Start()
		if err == nil {
			e.job.attach(cmd)
			err = cmd.Wait()
		}
		cancel()
		if err != nil {
			if mergedCtx.Err() != nil {
				return 0, false
			}
			continue
		}
		found := false
		best := 0.0
		for _, line := range strings.Split(out.String(), "\n") {
			parts := strings.Split(strings.TrimSpace(line), ",")
			if len(parts) < 2 || !strings.Contains(parts[1], "K") || parts[0] == "N/A" {
				continue
			}
			t, perr := strconv.ParseFloat(parts[0], 64)
			if perr == nil && !math.IsNaN(t) && t >= targetSec-0.05 && (!found || t < best) {
				best = t
				found = true
			}
		}
		if found {
			return best, true
		}
	}
	return 0, false
}

type renditionStream struct {
	id                     string // "a0".."a7"
	index                  int
	nextSeq                uint64
	maxSegDur              float64
	windowStart            float64
	windowEnd              float64
	segs                   map[uint64]*storedSegment
	published              []*storedSegment
	inits                  map[uint64]*storedInit
	evictedDiscontinuities uint64
	seenSegNames           map[uint64]map[string]bool
	segBytes               int64
	initBytes              int64
}

func (r *renditionStream) effTargetDurLocked() int {
	td := int(math.Ceil(r.maxSegDur))
	if td < segmentSeconds {
		return segmentSeconds
	}
	return td
}

type generation struct {
	id           uint64
	dir          string
	offset       float64   // initial source-relative keyframe start timestamp
	targetPos    float64   // authoritative seek target that spawned this generation
	firstReadyAt time.Time // timestamp when first segment became published
	windowStart  float64   // source-relative start of first currently published segment
	windowEnd    float64   // source-relative end of last currently published segment
	maxDuration  float64   // furthest source coverage relative to offset

	state          WorkerState
	workerID       uint64
	workerCancel   context.CancelFunc
	workerDone     chan struct{}
	workerRunning  bool
	workerReason   string // "seek", "paused", "ahead-cap", "pressure", "cap-too-small", "eof", "error", "shutdown"
	batchID        uint64
	nextSeq        uint64
	crashCount     int
	nextRetryAt    time.Time
	lastStartAt    time.Time
	lastStopAt     time.Time
	eof            bool
	superseded     bool
	pressurePaused bool
	maxSegDur      float64

	multiAudio             bool
	segs                   map[uint64]*storedSegment
	published              []*storedSegment
	inits                  map[uint64]*storedInit
	audio                  []*renditionStream
	evictedDiscontinuities uint64
	turnovers              uint64
	seenSegNames           map[uint64]map[string]bool // batchID -> segName -> seen
	segBytes               int64
	initBytes              int64
	untrackedBytes         int64
	batchUntracked         map[uint64]int64

	refs      int
	retiredAt time.Time
	lastRead  time.Time
	readyCh   chan struct{} // closed and replaced whenever playlist becomes ready / state turns terminal
	deleted   bool
	extraDisk int64 // residual bytes awaiting deletion (also used by synthetic fault tests)
}

func (g *generation) signalReadyLocked() {
	if g.readyCh != nil {
		close(g.readyCh)
		g.readyCh = make(chan struct{})
	}
}

func (g *generation) effTargetDurLocked() int {
	td := int(math.Ceil(g.maxSegDur))
	if td < segmentSeconds {
		return segmentSeconds
	}
	return td
}

func (g *generation) totalDiskLocked() int64 {
	if g.deleted {
		return 0
	}
	total := g.segBytes + g.initBytes + g.untrackedBytes + g.extraDisk
	for _, rs := range g.audio {
		total += rs.segBytes + rs.initBytes
	}
	if total < 0 {
		return 0
	}
	return total
}

func (g *generation) hasRefsLocked() bool {
	if g.refs > 0 {
		return true
	}
	for _, s := range g.segs {
		if s.refs > 0 {
			return true
		}
	}
	for _, in := range g.inits {
		if in.refs > 0 {
			return true
		}
	}
	for _, rs := range g.audio {
		for _, s := range rs.segs {
			if s.refs > 0 {
				return true
			}
		}
		for _, in := range rs.inits {
			if in.refs > 0 {
				return true
			}
		}
	}
	return false
}

// Session manages one active movie's compatibility generations, sliding cache window,
// pause-bounded FFmpeg workers, and authoritative seek ordering.
type Session struct {
	engine     *Engine
	epoch      uint64
	movieID    string
	sourcePath string
	info       ProbeInfo
	rootDir    string

	mu            sync.Mutex
	closed        bool
	nextGen       uint64
	nextWorker    uint64
	seekRevision  uint64
	cancelLookup  context.CancelFunc
	active        *generation
	gens          map[uint64]*generation
	pendingDelete []*generation // retired gens kept in ledger until RemoveDir completes

	playing           bool
	playheadPos       float64
	playheadUpdatedAt time.Time
	minViewerPos      float64
	pausedSince       time.Time
	avgBps       float64
	stopMaint    chan struct{}
	maintDone    chan struct{}
	wakeMaint    chan struct{}
}

// StartSession replaces any previous movie session and initializes a private cache dir
// for movieID. Conversion starts on the first authorized SyncPlayback call.
func (e *Engine) StartSession(movieID, sourcePath string, info ProbeInfo) (*Session, error) {
	if e == nil {
		return nil, ErrUnavailable
	}
	if !movieIDPattern.MatchString(movieID) {
		return nil, ErrInvalid
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, ErrUnavailable
	}
	prev := e.active
	e.active = nil
	e.sessionEpoch++
	epoch := e.sessionEpoch
	e.mu.Unlock()
	if prev != nil {
		prev.closeWithDeadline(2500 * time.Millisecond)
	}
	rootDir := filepath.Join(e.cacheDir, movieID)
	if err := os.MkdirAll(rootDir, 0700); err != nil {
		return nil, errors.New("Could not create temporary media cache.")
	}
	if free, ok := diskFreeBytes(rootDir); ok && free < MinFreeDiskReserve {
		_ = os.Remove(rootDir)
		return nil, ErrLowDisk
	}
	s := &Session{
		engine:     e,
		epoch:      epoch,
		movieID:    movieID,
		sourcePath: sourcePath,
		info:       info,
		rootDir:    rootDir,
		gens:       make(map[uint64]*generation),
		avgBps:     info.BitrateBps,
		stopMaint:  make(chan struct{}),
		maintDone:  make(chan struct{}),
		wakeMaint:  make(chan struct{}, 1),
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = os.Remove(rootDir)
		return nil, ErrUnavailable
	}
	e.active = s
	e.mu.Unlock()
	go s.maintenanceLoop()
	return s, nil
}

func (s *Session) TriggerMaintenance() {
	if s == nil {
		return
	}
	select {
	case s.wakeMaint <- struct{}{}:
	default:
	}
}

// UpdatePlayback supplies the authoritative room clock state (and optional lagging
// viewer floor) so the producer stops during pauses and scales read-ahead dynamically.
func (s *Session) UpdatePlayback(position float64, playing bool, minViewerPos float64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if position >= 0 && !math.IsNaN(position) && !math.IsInf(position, 0) {
		s.playheadPos = position
		s.playheadUpdatedAt = time.Now()
	}
	if minViewerPos >= 0 && !math.IsNaN(minViewerPos) && !math.IsInf(minViewerPos, 0) {
		s.minViewerPos = minViewerPos
	}
	if !playing && s.playing {
		s.pausedSince = time.Now()
	} else if playing {
		s.pausedSince = time.Time{}
	}
	s.playing = playing
	s.mu.Unlock()
	s.TriggerMaintenance()
}

func (s *Session) currentPosLocked(now time.Time) float64 {
	pos := s.playheadPos
	if s.playing && !s.playheadUpdatedAt.IsZero() {
		if el := now.Sub(s.playheadUpdatedAt).Seconds(); el > 0 {
			pos += el
		}
	}
	if s.info.Duration > 0 && pos > s.info.Duration {
		pos = s.info.Duration
	}
	if pos < 0 {
		pos = 0
	}
	return pos
}

// ActiveStatus returns the current generation ID and its source-relative anchor offset.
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

// ActiveWindow returns generation ID, initial offset, current published window bounds, and worker state.
func (s *Session) ActiveWindow() (genID uint64, offset, winStart, winEnd float64, state WorkerState) {
	if s == nil {
		return 0, 0, 0, 0, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return 0, 0, 0, 0, ""
	}
	return s.active.id, s.active.offset, s.active.windowStart, s.active.windowEnd, s.active.state
}

func (s *Session) StatusSummary() (state string, turnovers uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return "", 0
	}
	return string(s.active.state), s.active.turnovers
}

func (s *Session) BudgetInputs() (bps float64, targetDur int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	td := segmentSeconds
	if s.active != nil {
		td = s.active.effTargetDurLocked()
		if s.active.workerReason == "cap-too-small" || s.active.workerReason == "pressure" || s.active.workerReason == "disk-full" {
			reason = s.active.workerReason
		}
	}
	return s.avgBps, td, reason
}

// SyncPlayback reuses a generation only inside its currently published source window.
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
		return 0, 0, ErrSuperseded
	}
	if !force && s.active != nil {
		cur := s.active
		// Only reuse inside published, un-evicted coverage (or brand new gen starting at 0).
		if len(cur.published) > 0 {
			if position >= cur.windowStart && position <= cur.windowEnd {
				s.playheadPos = position
				s.playheadUpdatedAt = time.Now()
				id, off := cur.id, cur.offset
				s.mu.Unlock()
				s.TriggerMaintenance()
				return id, off, nil
			}
		} else if position >= cur.offset && position <= cur.offset+cur.maxDuration {
			s.playheadPos = position
			s.playheadUpdatedAt = time.Now()
			id, off := cur.id, cur.offset
			s.mu.Unlock()
			s.TriggerMaintenance()
			return id, off, nil
		}
	}
	s.mu.Unlock()

	seekArg, kf, err := s.engine.findSeekStart(ctx, s.sourcePath, position, s.info.FormatStartTime)
	if err != nil {
		return 0, 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || revision != s.seekRevision {
		return 0, 0, ErrSuperseded
	}
	if s.active != nil && !force && len(s.active.published) > 0 {
		cur := s.active
		if cur.windowStart <= position && math.Abs(cur.offset-kf) < 0.25 && position <= cur.windowEnd {
			s.playheadPos = position
			s.playheadUpdatedAt = time.Now()
			return cur.id, cur.offset, nil
		}
	}
	// Check low disk before spawning a new generation (accounting for engine draining/root bytes).
	used := s.totalBytesLocked() + s.engine.engineOverheadBytes()
	_, effLimit, lowDisk := s.engine.effectiveLimitInfo(used)
	if lowDisk && effLimit < minResumeHeadroom {
		return 0, 0, ErrLowDisk
	}
	if s.active != nil {
		old := s.active
		old.superseded = true
		old.retiredAt = time.Now()
		old.workerReason = "seek"
		if old.workerRunning && old.workerCancel != nil {
			old.state = WorkerSuperseded
			old.workerCancel()
		} else if !old.state.Terminal() {
			old.state = WorkerSuperseded
		}
		old.signalReadyLocked()
	}
	s.nextGen++
	id := s.nextGen
	dir := filepath.Join(s.rootDir, fmt.Sprintf("g%d", id))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return 0, 0, errors.New("Could not prepare media cache.")
	}
	var audio []*renditionStream
	if s.info.MultiAudio {
		audio = make([]*renditionStream, len(s.info.AudioTracks))
		for i, tr := range s.info.AudioTracks {
			audio[i] = &renditionStream{
				id:           tr.ID,
				index:        i,
				windowStart:  kf,
				windowEnd:    kf,
				segs:         make(map[uint64]*storedSegment),
				inits:        make(map[uint64]*storedInit),
				seenSegNames: make(map[uint64]map[string]bool),
			}
		}
	}
	g := &generation{
		id:             id,
		dir:            dir,
		offset:         kf,
		targetPos:      position,
		windowStart:    kf,
		windowEnd:      kf,
		state:          WorkerStarting,
		multiAudio:     s.info.MultiAudio,
		segs:           make(map[uint64]*storedSegment),
		inits:          make(map[uint64]*storedInit),
		audio:          audio,
		seenSegNames:   make(map[uint64]map[string]bool),
		batchUntracked: make(map[uint64]int64),
		lastRead:       time.Now(),
		readyCh:        make(chan struct{}),
	}
	s.gens[id] = g
	s.active = g
	s.playheadPos = position
	s.playheadUpdatedAt = time.Now()
	s.startBatchLocked(g, seekArg, kf, 0, 1.5, 10.0)
	s.evictLocked(false)
	return g.id, g.offset, nil
}

func (s *Session) recordWorkerFailureLocked(g *generation, reason string, pressure bool) {
	g.state = WorkerFailed
	g.workerReason = reason
	g.lastStopAt = time.Now()
	if pressure {
		g.pressurePaused = true
	}
	if time.Since(g.lastStartAt) >= 10*time.Second {
		g.crashCount = 0
	}
	g.crashCount++
	backoff := time.Duration(1000*(1<<min(g.crashCount-1, 2))) * time.Millisecond
	if backoff > 4*time.Second {
		backoff = 4 * time.Second
	}
	g.nextRetryAt = time.Now().Add(backoff)
}

func (s *Session) startBatchLocked(g *generation, seekArg, startOffset float64, batchID uint64, readRate float64, burstSec float64) {
	if s.closed || g.superseded || g.eof || g.workerRunning {
		return
	}
	s.nextWorker++
	tok := WorkerToken{
		SessionEpoch: s.epoch,
		GenID:        g.id,
		WorkerID:     s.nextWorker,
	}
	batchDir := filepath.Join(g.dir, fmt.Sprintf("b%d", batchID))
	if err := os.MkdirAll(batchDir, 0700); err != nil {
		s.recordWorkerFailureLocked(g, "mkdir-error", false)
		g.signalReadyLocked()
		return
	}
	ctx, cancel := context.WithCancel(s.engine.rootCtx)
	g.workerID = tok.WorkerID
	g.batchID = batchID
	g.workerCancel = cancel
	g.workerDone = make(chan struct{})
	g.workerRunning = true
	g.workerReason = ""
	g.pressurePaused = false
	g.lastStartAt = time.Now()
	if g.state == WorkerPressureStopped || g.state == WorkerFailed || g.state == WorkerStarting {
		g.state = WorkerStarting
	}
	startSeq := g.nextSeq
	var audioStartSeqs []uint64
	if g.multiAudio {
		audioStartSeqs = make([]uint64, len(g.audio))
		for i, rs := range g.audio {
			audioStartSeqs[i] = rs.nextSeq
		}
	}
	go s.runBatch(ctx, g, tok, batchDir, batchID, seekArg, startOffset, startSeq, audioStartSeqs, readRate, burstSec)
}

func (s *Session) runBatch(
	ctx context.Context,
	g *generation,
	tok WorkerToken,
	batchDir string,
	batchID uint64,
	seekArg float64,
	startOffset float64,
	startSeq uint64,
	audioStartSeqs []uint64,
	readRate float64,
	burstSec float64,
) {
	defer func() {
		s.mu.Lock()
		if g.workerID == tok.WorkerID {
			g.workerRunning = false
			g.lastStopAt = time.Now()
			if g.workerDone != nil {
				close(g.workerDone)
				g.workerDone = nil
			}
		}
		g.signalReadyLocked()
		s.mu.Unlock()
		s.TriggerMaintenance()
	}()

	args := []string{
		"-hide_banner", "-nostdin", "-loglevel", "error",
		"-protocol_whitelist", "file",
	}
	if seekArg > 0 {
		// Lock video copy and AAC transcode to the exact demuxer seek point verified by findSeekStart;
		// startOffset carries the true emitted movie-relative PTS (rawPts - formatStartTime).
		args = append(args, "-noaccurate_seek", "-ss", fmt.Sprintf("%.6f", seekArg))
	}
	if readRate < 1.05 {
		readRate = 1.5
	}
	args = append(args, "-readrate", fmt.Sprintf("%.2f", readRate))
	if burstSec > 0.1 {
		args = append(args, "-readrate_initial_burst", fmt.Sprintf("%.1f", burstSec))
	}
	if g.multiAudio {
		args = append(args,
			"-i", s.sourcePath,
			"-map", "0:v:0",
			"-sn",
			"-c:v", "copy",
			"-avoid_negative_ts", "make_zero",
			"-f", "hls",
			"-hls_time", strconv.Itoa(segmentSeconds),
			"-hls_list_size", "0",
			"-start_number", strconv.FormatUint(startSeq, 10),
			"-hls_segment_type", "fmp4",
			"-hls_fmp4_init_filename", "v-init.mp4",
			"-hls_segment_filename", "v-seg-%05d.m4s",
			"-hls_flags", "temp_file+independent_segments",
			"video.m3u8",
		)
		for k, tr := range s.info.AudioTracks {
			aSeq := uint64(0)
			if k < len(audioStartSeqs) {
				aSeq = audioStartSeqs[k]
			}
			args = append(args, "-map", fmt.Sprintf("0:a:%d", tr.Index), "-vn", "-sn")
			if tr.Compatible {
				args = append(args, "-c:a", "copy")
			} else {
				args = append(args, "-c:a", "aac", "-b:a", "192k", "-ac", "2", "-ar", "48000")
			}
			args = append(args,
				"-avoid_negative_ts", "make_zero",
				"-f", "hls",
				"-hls_time", strconv.Itoa(segmentSeconds),
				"-hls_list_size", "0",
				"-start_number", strconv.FormatUint(aSeq, 10),
				"-hls_segment_type", "fmp4",
				"-hls_fmp4_init_filename", fmt.Sprintf("a%d-init.mp4", k),
				"-hls_segment_filename", fmt.Sprintf("a%d-seg-%%05d.m4s", k),
				"-hls_flags", "temp_file+independent_segments",
				fmt.Sprintf("a%d.m3u8", k),
			)
		}
	} else {
		args = append(args,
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
			"-start_number", strconv.FormatUint(startSeq, 10),
			"-hls_segment_type", "fmp4",
			"-hls_fmp4_init_filename", "init.mp4",
			"-hls_segment_filename", "seg-%05d.m4s",
			"-hls_flags", "temp_file+independent_segments",
			"batch.m3u8",
		)
	}
	cmd := exec.CommandContext(ctx, s.engine.ffmpeg, args...)
	cmd.Dir = batchDir
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		s.mu.Lock()
		if g.workerID == tok.WorkerID {
			s.recordWorkerFailureLocked(g, "start-error", false)
		}
		s.mu.Unlock()
		return
	}
	s.engine.job.attach(cmd)

	// Poll the single active batchDir every 100ms (flat non-recursive read) so
	// both newly finalized segments and in-flight .tmp writes stay accurately tracked.
	stopPoll := make(chan struct{})
	pollDone := make(chan struct{})
	go func() {
		defer close(pollDone)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPoll:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.scanAndIngestBatch(g, tok, batchDir, batchID, startOffset, false)
			}
		}
	}()

	err := cmd.Wait()
	close(stopPoll)
	<-pollDone
	// Final ingest captures segments flushed right as FFmpeg exited, then sweeps leftovers.
	batchEnded := s.scanAndIngestBatch(g, tok, batchDir, batchID, startOffset, true)

	s.mu.Lock()
	defer s.mu.Unlock()
	if g.workerID != tok.WorkerID {
		return
	}
	reason := g.workerReason
	switch {
	case g.superseded || s.closed:
		g.state = WorkerSuperseded
	case reason == "pressure" || reason == "cap-too-small":
		g.state = WorkerPressureStopped
		g.pressurePaused = true
		g.lastStopAt = time.Now()
		g.nextRetryAt = time.Now().Add(1 * time.Second)
	case reason == "paused" || reason == "ahead-cap":
		// Intentional pause/ahead throttle: NOT EOF and NOT a failure.
		g.state = WorkerProducing
		g.lastStopAt = time.Now()
	case err == nil && (batchEnded || ctx.Err() == nil):
		g.eof = true
		g.state = WorkerCompleted
		g.workerReason = "eof"
	case ctx.Err() != nil:
		if reason == "pressure" || reason == "cap-too-small" {
			g.state = WorkerPressureStopped
			g.pressurePaused = true
			g.lastStopAt = time.Now()
			g.nextRetryAt = time.Now().Add(1 * time.Second)
		} else {
			g.state = WorkerSuperseded
		}
	default:
		// Unexpected non-zero exit without cancellation (disk-full also gets backoff).
		if isDiskFullErr(err) {
			s.recordWorkerFailureLocked(g, "disk-full", true)
		} else {
			s.recordWorkerFailureLocked(g, "ffmpeg-exit", false)
		}
	}
}

func (g *generation) setBatchUntrackedLocked(batchID uint64, size int64) {
	if size < 0 {
		size = 0
	}
	if g.batchUntracked == nil {
		g.batchUntracked = make(map[uint64]int64)
	}
	prev := g.batchUntracked[batchID]
	if size == 0 {
		delete(g.batchUntracked, batchID)
	} else {
		g.batchUntracked[batchID] = size
	}
	g.untrackedBytes += size - prev
	if g.untrackedBytes < 0 {
		g.untrackedBytes = 0
	}
}

func (g *generation) isTrackedBatchFileLocked(name string, batchID uint64) bool {
	if g.multiAudio {
		if name == "v-init.mp4" {
			in := g.inits[batchID]
			return in != nil && !in.deleted
		}
		if strings.HasPrefix(name, "v-seg-") && strings.HasSuffix(name, ".m4s") {
			seq := parseSegNumberAny(name, "v-seg-", math.MaxUint64)
			if seg := g.segs[seq]; seg != nil && seg.batch == batchID {
				return true
			}
			if seen := g.seenSegNames[batchID]; seen != nil && seen[name] {
				return true
			}
			return false
		}
		if k, ok := ParseAudioTrackAsset(name); ok && k < len(g.audio) {
			rs := g.audio[k]
			initFile := fmt.Sprintf("a%d-init.mp4", k)
			segPrefix := fmt.Sprintf("a%d-seg-", k)
			if name == initFile {
				in := rs.inits[batchID]
				return in != nil && !in.deleted
			}
			if strings.HasPrefix(name, segPrefix) && strings.HasSuffix(name, ".m4s") {
				seq := parseSegNumberAny(name, segPrefix, math.MaxUint64)
				if seg := rs.segs[seq]; seg != nil && seg.batch == batchID {
					return true
				}
				if seen := rs.seenSegNames[batchID]; seen != nil && seen[name] {
					return true
				}
				return false
			}
		}
		return false
	}
	in := g.inits[batchID]
	seen := g.seenSegNames[batchID]
	if name == "init.mp4" && in != nil && !in.deleted {
		return true
	}
	if strings.HasPrefix(name, "seg-") && strings.HasSuffix(name, ".m4s") {
		seq := parseSegNumber(name, math.MaxUint64)
		if seg := g.segs[seq]; seg != nil && seg.batch == batchID {
			return true
		}
		if seen != nil && seen[name] {
			return true
		}
	}
	return false
}

func (g *generation) hasBatchRefsLocked(batchID uint64) bool {
	if in := g.inits[batchID]; in != nil && !in.deleted {
		return true
	}
	for _, seg := range g.segs {
		if seg.batch == batchID {
			return true
		}
	}
	for _, rs := range g.audio {
		if in := rs.inits[batchID]; in != nil && !in.deleted {
			return true
		}
		for _, seg := range rs.segs {
			if seg.batch == batchID {
				return true
			}
		}
	}
	return false
}

func (g *generation) cleanupBatchLeftoversLocked(batchDir string, batchID uint64, removeDirIfEmpty bool) {
	entries, err := os.ReadDir(batchDir)
	if err != nil {
		if os.IsNotExist(err) {
			g.setBatchUntrackedLocked(batchID, 0)
			delete(g.seenSegNames, batchID)
			for _, rs := range g.audio {
				delete(rs.seenSegNames, batchID)
			}
		}
		return
	}
	var residual int64
	for _, ent := range entries {
		name := ent.Name()
		p := filepath.Join(batchDir, name)
		if ent.Type()&os.ModeSymlink != 0 || isReparsePoint(p) {
			continue
		}
		if ent.IsDir() {
			residual += dirSizeRecursive(p)
			continue
		}
		if g.isTrackedBatchFileLocked(name, batchID) {
			continue
		}
		if ok, _ := removeWithRetry(p); !ok {
			if info, serr := os.Lstat(p); serr == nil && info.Mode().IsRegular() {
				residual += alignToBlock(info.Size())
			}
		}
	}
	g.setBatchUntrackedLocked(batchID, residual)
	if removeDirIfEmpty && residual == 0 && !g.hasBatchRefsLocked(batchID) {
		if err := os.Remove(batchDir); err == nil || os.IsNotExist(err) {
			delete(g.seenSegNames, batchID)
			for _, rs := range g.audio {
				delete(rs.seenSegNames, batchID)
			}
		}
	}
}

func (s *Session) scanAndIngestBatch(g *generation, tok WorkerToken, batchDir string, batchID uint64, batchStartOffset float64, cleanupLeftovers bool) bool {
	// Step 1 (outside s.mu): parse playlist(s) first, then read flat directory entries.
	var segs []parsedSeg
	var ended bool
	var audioParsed [][]parsedSeg
	var audioEnded []bool
	multi := g.multiAudio
	numAudio := len(g.audio)
	if multi {
		segs, ended = parseBatchPlaylistPrefix(filepath.Join(batchDir, "video.m3u8"), "v-seg-")
		audioParsed = make([][]parsedSeg, numAudio)
		audioEnded = make([]bool, numAudio)
		for k := 0; k < numAudio; k++ {
			audioParsed[k], audioEnded[k] = parseBatchPlaylistPrefix(filepath.Join(batchDir, fmt.Sprintf("a%d.m3u8", k)), fmt.Sprintf("a%d-seg-", k))
		}
	} else {
		segs, ended = parseBatchPlaylist(filepath.Join(batchDir, "batch.m3u8"))
	}
	entries, dirErr := os.ReadDir(batchDir)
	fileSizes := make(map[string]int64, len(entries))
	if dirErr == nil {
		for _, ent := range entries {
			if ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := ent.Name()
			p := filepath.Join(batchDir, name)
			if isReparsePoint(p) {
				continue
			}
			// Call Lstat on .tmp files to reduce NTFS WIN32_FIND_DATA size lag on open handles.
			if strings.HasSuffix(name, ".tmp") {
				if st, serr := os.Lstat(p); serr == nil && st.Mode().IsRegular() {
					fileSizes[name] = alignToBlock(st.Size())
				} else if os.IsNotExist(serr) {
					finalName := strings.TrimSuffix(name, ".tmp")
					if st2, serr2 := os.Lstat(filepath.Join(batchDir, finalName)); serr2 == nil && st2.Mode().IsRegular() {
						fileSizes[finalName] = alignToBlock(st2.Size())
					}
				}
				continue
			}
			if info, ierr := ent.Info(); ierr == nil && info.Mode().IsRegular() {
				fileSizes[name] = alignToBlock(info.Size())
			}
		}
	}
	vInitFile := "init.mp4"
	vInitName := fmt.Sprintf("init-%d.mp4", batchID)
	vSegPrefix := "seg-"
	vRendition := ""
	if multi {
		vInitFile = "v-init.mp4"
		vInitName = fmt.Sprintf("v-init-%d.mp4", batchID)
		vSegPrefix = "v-seg-"
		vRendition = "v"
	}
	vInitPath := filepath.Join(batchDir, vInitFile)

	s.mu.Lock()
	if s.closed || g.workerID != tok.WorkerID || g.superseded || g.deleted {
		s.mu.Unlock()
		return ended
	}
	seen := g.seenSegNames[batchID]
	if seen == nil {
		seen = make(map[string]bool)
		g.seenSegNames[batchID] = seen
	}
	added := false
	// Step 2: ingest init and newly published video segments using Step-1 sizes (no syscalls under s.mu).
	if len(segs) > 0 {
		if initSz, ok := fileSizes[vInitFile]; ok {
			if _, exists := g.inits[batchID]; !exists {
				g.inits[batchID] = &storedInit{
					batch:    batchID,
					name:     vInitName,
					path:     vInitPath,
					diskSize: initSz,
				}
				g.initBytes += initSz
			}
		}
		cumDur := 0.0
		for i, ps := range segs {
			segStart := batchStartOffset + cumDur
			cumDur += ps.duration
			if seen[ps.name] {
				continue
			}
			diskSz, ok := fileSizes[ps.name]
			if !ok {
				continue
			}
			seen[ps.name] = true
			seq := parseSegNumberAny(ps.name, vSegPrefix, g.nextSeq)
			if seq >= g.nextSeq {
				g.nextSeq = seq + 1
			}
			meta := SegmentMeta{
				Key: AssetKey{
					MovieID:    s.movieID,
					Generation: g.id,
					Rendition:  vRendition,
					Kind:       AssetSegment,
					Seq:        seq,
					Batch:      batchID,
				},
				SourceStart:   segStart,
				Duration:      ps.duration,
				Discontinuity: batchID > 0 && i == 0,
				Size:          diskSz,
			}
			ss := &storedSegment{
				meta:      meta,
				path:      filepath.Join(batchDir, ps.name),
				batch:     batchID,
				initName:  vInitName,
				diskSize:  diskSz,
				published: true,
			}
			g.segs[seq] = ss
			g.segBytes += diskSz
			g.published = append(g.published, ss)
			if ps.duration > g.maxSegDur {
				g.maxSegDur = ps.duration
			}
			if len(g.published) == 1 {
				g.windowStart = ss.meta.SourceStart
			}
			segEnd := ss.meta.SourceStart + ss.meta.Duration
			if segEnd > g.windowEnd {
				g.windowEnd = segEnd
			}
			if rel := g.windowEnd - g.offset; rel > g.maxDuration {
				g.maxDuration = rel
			}
			// Update rolling bitrate estimate from real finalized video segment bytes.
			if ps.duration > 0.2 {
				bps := float64(diskSz) * 8.0 / ps.duration
				if s.avgBps <= 0 {
					s.avgBps = bps
				} else {
					s.avgBps = s.avgBps*0.7 + bps*0.3
				}
			}
			added = true
		}
	}
	// Step 2b: ingest audio renditions in multi-audio mode.
	if multi {
		for k, rs := range g.audio {
			aSegs := audioParsed[k]
			if len(aSegs) == 0 {
				continue
			}
			aInitFile := fmt.Sprintf("a%d-init.mp4", k)
			aInitName := fmt.Sprintf("a%d-init-%d.mp4", k, batchID)
			aSegPrefix := fmt.Sprintf("a%d-seg-", k)
			aSeen := rs.seenSegNames[batchID]
			if aSeen == nil {
				aSeen = make(map[string]bool)
				rs.seenSegNames[batchID] = aSeen
			}
			if initSz, ok := fileSizes[aInitFile]; ok {
				if _, exists := rs.inits[batchID]; !exists {
					rs.inits[batchID] = &storedInit{
						batch:    batchID,
						name:     aInitName,
						path:     filepath.Join(batchDir, aInitFile),
						diskSize: initSz,
					}
					rs.initBytes += initSz
				}
			}
			cumDur := 0.0
			for i, ps := range aSegs {
				segStart := batchStartOffset + cumDur
				cumDur += ps.duration
				if aSeen[ps.name] {
					continue
				}
				diskSz, ok := fileSizes[ps.name]
				if !ok {
					continue
				}
				aSeen[ps.name] = true
				seq := parseSegNumberAny(ps.name, aSegPrefix, rs.nextSeq)
				if seq >= rs.nextSeq {
					rs.nextSeq = seq + 1
				}
				meta := SegmentMeta{
					Key: AssetKey{
						MovieID:    s.movieID,
						Generation: g.id,
						Rendition:  rs.id,
						Kind:       AssetSegment,
						Seq:        seq,
						Batch:      batchID,
					},
					SourceStart:   segStart,
					Duration:      ps.duration,
					Discontinuity: batchID > 0 && i == 0,
					Size:          diskSz,
				}
				ss := &storedSegment{
					meta:      meta,
					path:      filepath.Join(batchDir, ps.name),
					batch:     batchID,
					initName:  aInitName,
					diskSize:  diskSz,
					published: true,
				}
				rs.segs[seq] = ss
				rs.segBytes += diskSz
				rs.published = append(rs.published, ss)
				if ps.duration > rs.maxSegDur {
					rs.maxSegDur = ps.duration
				}
				if len(rs.published) == 1 {
					rs.windowStart = ss.meta.SourceStart
				}
				if segEnd := ss.meta.SourceStart + ss.meta.Duration; segEnd > rs.windowEnd {
					rs.windowEnd = segEnd
				}
				added = true
			}
		}
		for _, ae := range audioEnded {
			if !ae {
				ended = false
				break
			}
		}
	}

	// Step 3 (same lock hold): account for every non-ingested file (.tmp, *.m3u8,
	// un-ingested segments, early init files) without double-counting tracked or evicted files.
	var untracked int64
	for name, sz := range fileSizes {
		if g.isTrackedBatchFileLocked(name, batchID) {
			continue
		}
		untracked += sz
	}
	g.setBatchUntrackedLocked(batchID, untracked)

	if cleanupLeftovers {
		g.cleanupBatchLeftoversLocked(batchDir, batchID, false)
	}
	if added {
		if g.firstReadyAt.IsZero() {
			g.firstReadyAt = time.Now()
		}
		if g.state == WorkerStarting {
			g.state = WorkerProducing
		}
		if time.Since(g.lastStartAt) >= 10*time.Second {
			g.crashCount = 0
		}
		g.signalReadyLocked()
	}
	used := s.totalBytesLocked() + s.engine.engineOverheadBytes()
	_, effLimit, _ := s.engine.effectiveLimitInfo(used)
	reserve := computeInFlightReserve(s.avgBps, g.effTargetDurLocked())
	wake := added || used >= effLimit-reserve
	s.mu.Unlock()
	if wake {
		s.TriggerMaintenance()
	}
	return ended
}

func parseSegNumber(name string, fallback uint64) uint64 {
	if !strings.HasPrefix(name, "seg-") || !strings.HasSuffix(name, ".m4s") {
		return fallback
	}
	numStr := strings.TrimSuffix(strings.TrimPrefix(name, "seg-"), ".m4s")
	if n, err := strconv.ParseUint(numStr, 10, 64); err == nil {
		return n
	}
	return fallback
}

func (s *Session) maintenanceLoop() {
	defer close(s.maintDone)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopMaint:
			return
		case <-ticker.C:
			s.runMaintenance()
		case <-s.wakeMaint:
			s.runMaintenance()
		}
	}
}

func (s *Session) runMaintenance() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	// Phase A-C: evict retired generations & old sliding segments BEFORE checking pressure (fixes N3!).
	overCap, effLimit, lowDisk := s.evictLocked(false)
	cur := s.active
	playing := s.playing
	now := time.Now()
	pos := s.currentPosLocked(now)
	pausedLong := !playing && !s.pausedSince.IsZero() && now.Sub(s.pausedSince) >= pauseStopGrace
	lag := 0.0
	if s.minViewerPos > 0 && s.minViewerPos < pos {
		lag = pos - s.minViewerPos
	}
	effTD := segmentSeconds
	if cur != nil {
		effTD = cur.effTargetDurLocked()
	}
	budget := ComputeBufferBudget(effLimit, s.avgBps, effTD, lag)
	resumeLead := budget.ResumeLeadSeconds()
	overhead := s.engine.engineOverheadBytes()
	usedNow := s.totalBytesLocked() + overhead
	avgSegBytes := (budget.BitrateBps / 8.0) * float64(budget.TargetDuration)
	resumeHeadroom := max(int64(minResumeHeadroom), int64(math.Ceil(avgSegBytes*1.5)))

	// Decide whether active FFmpeg worker should stop (infeasible cap, pressure, pause, or ahead-cap).
	if cur != nil && cur.workerRunning && cur.workerCancel != nil {
		ahead := cur.windowEnd - pos
		switch {
		case budget.Infeasible:
			cur.workerReason = "cap-too-small"
			cur.workerCancel()
			s.mu.Unlock()
			return
		case overCap || lowDisk:
			cur.workerReason = "pressure"
			cur.workerCancel()
			s.mu.Unlock()
			return
		case pausedLong:
			cur.workerReason = "paused"
			cur.workerCancel()
			s.mu.Unlock()
			return
		case playing && ahead >= budget.AheadSeconds && len(cur.published) >= minPublishedSegs:
			cur.workerReason = "ahead-cap"
			cur.workerCancel()
			s.mu.Unlock()
			return
		}
	}

	// Decide whether to start a continuation batch (after ahead-cap dwell, pause-resume,
	// post-eviction pressure relief, or bounded crash retry). Never thrash an infeasible cap.
	needContinue := false
	resumeFrom := 0.0
	contRate := 1.5
	contBurst := 0.0
	if cur != nil && !cur.workerRunning && !cur.superseded && !cur.eof {
		ahead := cur.windowEnd - pos
		freeBudget := effLimit - usedNow
		canRetry := cur.state != WorkerFailed || (cur.crashCount <= maxCrashRetries && now.After(cur.nextRetryAt))
		minStopDwell := time.Duration(math.Max(1.0, float64(effTD)*0.5) * float64(time.Second))
		starving := ahead <= math.Min(resumeLead, float64(effTD))
		dwellOK := cur.lastStopAt.IsZero() || now.Sub(cur.lastStopAt) >= minStopDwell || starving
		retryOK := cur.nextRetryAt.IsZero() || now.After(cur.nextRetryAt)
		if playing && !lowDisk && !budget.Infeasible && canRetry && retryOK && freeBudget >= resumeHeadroom {
			if cur.pressurePaused {
				if ahead <= resumeLead {
					needContinue = true
					resumeFrom = cur.windowEnd
				}
			} else if ahead <= resumeLead && dwellOK {
				needContinue = true
				resumeFrom = cur.windowEnd
			}
		}
		if needContinue {
			// Keep 1.5x readrate and at least one segment (2s) initial burst so tight
			// 256 MiB high-bitrate windows finish their first continuation segment before starving.
			contRate = 1.5
			contBurst = math.Min(4.0, math.Max(2.0, budget.AheadSeconds-ahead))
		}
	}
	srcPath := s.sourcePath
	s.mu.Unlock()

	if needContinue {
		ctx, cancel := context.WithTimeout(s.engine.rootCtx, probeTimeout)
		contSeekArg, kf, ok := s.engine.findContinuationSeek(ctx, srcPath, resumeFrom, s.info.FormatStartTime, s.info.Duration)
		cancel()
		s.mu.Lock()
		if !s.closed && s.active == cur && cur != nil && !cur.workerRunning && !cur.superseded && !cur.eof {
			now2 := time.Now()
			if !ok {
				if s.info.Duration > 0 && s.info.Duration-resumeFrom <= 30.0 {
					cur.eof = true
					cur.state = WorkerCompleted
					cur.workerReason = "eof"
					cur.signalReadyLocked()
					s.mu.Unlock()
					return
				}
				s.recordWorkerFailureLocked(cur, "keyframe-missing", false)
				s.mu.Unlock()
				return
			}
			if s.info.Duration > 0 && kf >= s.info.Duration-0.25 {
				cur.eof = true
				cur.state = WorkerCompleted
				cur.workerReason = "eof"
				cur.signalReadyLocked()
				s.mu.Unlock()
				return
			}
			// Re-validate playback state, hysteresis, retry backoff, feasibility, and fresh headroom post-probe.
			pos2 := s.currentPosLocked(now2)
			ahead2 := cur.windowEnd - pos2
			used2 := s.totalBytesLocked() + s.engine.engineOverheadBytes()
			_, eff2, low2 := s.engine.effectiveLimitInfo(used2)
			b2 := ComputeBufferBudget(eff2, s.avgBps, cur.effTargetDurLocked(), lag)
			canRetry2 := cur.state != WorkerFailed || (cur.crashCount <= maxCrashRetries && now2.After(cur.nextRetryAt))
			if s.playing && !low2 && !b2.Infeasible && canRetry2 && ahead2 <= b2.ResumeLeadSeconds() && eff2-used2 >= resumeHeadroom {
				s.startBatchLocked(cur, contSeekArg, kf, cur.batchID+1, contRate, contBurst)
			}
		}
		s.mu.Unlock()
	}
}

func (s *Session) totalBytesLocked() int64 {
	var total int64
	for _, g := range s.gens {
		total += g.totalDiskLocked()
	}
	for _, g := range s.pendingDelete {
		total += g.totalDiskLocked()
	}
	return total
}

func (s *Session) cacheBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalBytesLocked()
}

// evictLocked runs Phases A-D eviction synchronously on idle/unreferenced files
// so the returned overCap flag reflects actual post-eviction disk bytes (fixes N3!).
func (s *Session) evictLocked(waiveGrace bool) (overCap bool, effLimit int64, lowDisk bool) {
	now := time.Now()
	// First retry deleting any previously pending retired generation dirs with no refs.
	var stillPending []*generation
	for _, g := range s.pendingDelete {
		if g.workerRunning || g.hasRefsLocked() {
			stillPending = append(stillPending, g)
			continue
		}
		_, skipped := removeDirSafe(g.dir)
		if skipped == 0 {
			g.deleted = true
			g.extraDisk = 0
		} else {
			g.extraDisk = dirSizeRecursive(g.dir)
			stillPending = append(stillPending, g)
		}
	}
	s.pendingDelete = stillPending

	// Build sorted list of retired generations.
	var retired []*generation
	for _, g := range s.gens {
		if s.active != nil && g.id == s.active.id {
			continue
		}
		retired = append(retired, g)
	}
	sortRetiredByID(retired)

	used := s.totalBytesLocked()
	_, effLimit, lowDisk = s.engine.effectiveLimitInfo(used)

	// Phases A-C: evict retired gens only when !workerRunning and !hasRefsLocked().
	for _, g := range retired {
		stale := !g.retiredAt.IsZero() && now.Sub(g.retiredAt) > genGraceRetention && now.Sub(g.lastRead) > genGraceRetention
		tooMany := len(s.gens) > maxGenerationsKept
		needSpace := used > effLimit
		if !waiveGrace && !stale && !tooMany && !needSpace {
			continue
		}
		if g.hasRefsLocked() {
			continue // Never unlink an actively downloaded generation.
		}
		if g.workerRunning {
			if g.workerCancel != nil {
				g.superseded = true
				g.workerReason = "evict"
				g.workerCancel()
			}
			continue
		}
		delete(s.gens, g.id)
		_, skipped := removeDirSafe(g.dir)
		if skipped == 0 {
			g.deleted = true
			g.segs = nil
			g.published = nil
			g.inits = nil
			g.segBytes = 0
			g.initBytes = 0
			g.untrackedBytes = 0
			g.batchUntracked = nil
			g.extraDisk = 0
		} else {
			g.segs = nil
			g.published = nil
			g.inits = nil
			g.segBytes = 0
			g.initBytes = 0
			g.untrackedBytes = 0
			g.batchUntracked = nil
			g.extraDisk = dirSizeRecursive(g.dir)
			s.pendingDelete = append(s.pendingDelete, g)
		}
		used = s.totalBytesLocked() + s.engine.engineOverheadBytes()
	}

	// Phase D: slide active generation's published window and remove retention-expired segments.
	if cur := s.active; cur != nil && len(cur.published) > 0 {
		livePos := s.currentPosLocked(now)
		lag := 0.0
		if s.minViewerPos > 0 && s.minViewerPos < livePos {
			lag = livePos - s.minViewerPos
		}
		effTD := cur.effTargetDurLocked()
		budget := ComputeBufferBudget(effLimit, s.avgBps, effTD, lag)
		floor := livePos
		if s.minViewerPos > 0 && s.minViewerPos < floor {
			floor = s.minViewerPos
		}
		safeBack := 8.0
		if budget.RetentionDegraded || budget.Infeasible || used > effLimit {
			safeBack = math.Min(8.0, budget.BackSeconds)
		}
		safeFloor := math.Max(0, floor-safeBack)
		keepBack := budget.BackSeconds
		if used > effLimit {
			keepBack = math.Max(float64(2*effTD), keepBack*0.5)
		}
		publishedDur := 0.0
		for _, ps := range cur.published {
			publishedDur += ps.meta.Duration
		}
		minPublishedDur := float64(3 * effTD)
		for len(cur.published) > minPublishedSegs {
			first := cur.published[0]
			if !budget.Infeasible && used <= effLimit && publishedDur-first.meta.Duration < minPublishedDur {
				break
			}
			segEnd := first.meta.SourceStart + first.meta.Duration
			behindBy := cur.windowEnd - segEnd
			if behindBy < keepBack || segEnd >= safeFloor {
				break
			}
			publishedDur -= first.meta.Duration
			first.published = false
			first.retiredAt = now
			if first.meta.Discontinuity {
				cur.evictedDiscontinuities++
			}
			cur.published = cur.published[1:]
			cur.windowStart = cur.published[0].meta.SourceStart
			cur.turnovers++
		}
		// Consistent retention contract: keep retired segments for budget.RetentionSec,
		// relaxing under waiveGrace/pressure ONLY down to hardMinRet = 3 * effTD (never below).
		minRet := time.Duration(budget.RetentionSec * float64(time.Second))
		if waiveGrace || used > effLimit {
			hardFloor := time.Duration(budget.MinRetentionSec * float64(time.Second))
			if minRet > hardFloor {
				minRet = hardFloor
			}
		}
		for seq, seg := range cur.segs {
			if seg.published || seg.refs > 0 {
				continue
			}
			if seg.retiredAt.IsZero() || now.Sub(seg.retiredAt) < minRet {
				continue
			}
			if ok, _ := removeWithRetry(seg.path); ok {
				cur.segBytes -= seg.diskSize
				if cur.segBytes < 0 {
					cur.segBytes = 0
				}
				delete(cur.segs, seq)
			}
		}
		// Slide and expire each audio rendition in parallel with the video window.
		for _, rs := range cur.audio {
			rsTD := rs.effTargetDurLocked()
			rsMinPubDur := float64(3 * rsTD)
			rsPubDur := 0.0
			for _, ps := range rs.published {
				rsPubDur += ps.meta.Duration
			}
			for len(rs.published) > minPublishedSegs {
				first := rs.published[0]
				if !budget.Infeasible && used <= effLimit && rsPubDur-first.meta.Duration < rsMinPubDur {
					break
				}
				segEnd := first.meta.SourceStart + first.meta.Duration
				behindBy := rs.windowEnd - segEnd
				if behindBy < keepBack || segEnd >= safeFloor {
					break
				}
				rsPubDur -= first.meta.Duration
				first.published = false
				first.retiredAt = now
				if first.meta.Discontinuity {
					rs.evictedDiscontinuities++
				}
				rs.published = rs.published[1:]
				rs.windowStart = rs.published[0].meta.SourceStart
			}
			for seq, seg := range rs.segs {
				if seg.published || seg.refs > 0 {
					continue
				}
				if seg.retiredAt.IsZero() || now.Sub(seg.retiredAt) < minRet {
					continue
				}
				if ok, _ := removeWithRetry(seg.path); ok {
					rs.segBytes -= seg.diskSize
					if rs.segBytes < 0 {
						rs.segBytes = 0
					}
					delete(rs.segs, seq)
				}
			}
		}
		// Delete old init files and empty/leftover batch dirs once no segment references that batch.
		activeBatches := make(map[uint64]bool)
		for _, seg := range cur.segs {
			activeBatches[seg.batch] = true
		}
		for _, rs := range cur.audio {
			for _, seg := range rs.segs {
				activeBatches[seg.batch] = true
			}
		}
		for batchID, in := range cur.inits {
			if in.deleted || in.refs > 0 || (cur.workerRunning && cur.batchID == batchID) {
				continue
			}
			if !activeBatches[batchID] {
				if ok, _ := removeWithRetry(in.path); ok {
					in.deleted = true
					cur.initBytes -= in.diskSize
					if cur.initBytes < 0 {
						cur.initBytes = 0
					}
				}
			}
		}
		for _, rs := range cur.audio {
			rsBatches := make(map[uint64]bool)
			for _, seg := range rs.segs {
				rsBatches[seg.batch] = true
			}
			for batchID, in := range rs.inits {
				if in.deleted || in.refs > 0 || (cur.workerRunning && cur.batchID == batchID) {
					continue
				}
				if !rsBatches[batchID] {
					if ok, _ := removeWithRetry(in.path); ok {
						in.deleted = true
						rs.initBytes -= in.diskSize
						if rs.initBytes < 0 {
							rs.initBytes = 0
						}
					}
				}
			}
		}
		for batchID := range cur.batchUntracked {
			if (cur.workerRunning && cur.batchID == batchID) || activeBatches[batchID] {
				continue
			}
			if cur.hasBatchRefsLocked(batchID) {
				continue
			}
			cur.cleanupBatchLeftoversLocked(filepath.Join(cur.dir, fmt.Sprintf("b%d", batchID)), batchID, true)
		}
		used = s.totalBytesLocked() + s.engine.engineOverheadBytes()
	}

	// Recalculate effective limit and overCap strictly AFTER eviction (N3 fix).
	_, effLimit, lowDisk = s.engine.effectiveLimitInfo(used)
	overCap = used > effLimit
	return overCap, effLimit, lowDisk
}

func (s *Session) ClearUnused() (reclaimed int64, skipped int, preserved int64) {
	s.mu.Lock()
	before := s.totalBytesLocked()
	s.evictLocked(true)
	after := s.totalBytesLocked()
	if before > after {
		reclaimed = before - after
	}
	preserved = after
	skipped = len(s.pendingDelete)
	s.mu.Unlock()
	return reclaimed, skipped, preserved
}

// CacheBytes returns current disk bytes occupied by this session's cache.
func (s *Session) CacheBytes() int64 {
	if s == nil {
		return 0
	}
	return s.cacheBytes()
}

// OpenManifest returns a viewer-agnostic rendered sliding playlist snapshot and typed errors.
func (s *Session) OpenManifest(ctx context.Context, genToken string) (ManifestSnapshot, error) {
	if s == nil {
		return ManifestSnapshot{}, ErrUnavailable
	}
	return s.OpenAssetManifest(ctx, genToken, "index.m3u8", AudioPolicy{AllowAlternate: true, DefaultIndex: s.info.DefaultAudio})
}

// targetReadyLocked ensures the first playlist returned after a keyframe-aligned seek
// already covers g.targetPos (plus a small margin) so hls.js fetches the target segment
// immediately instead of sleeping ~1.6-2s between playlist polls. Falls back cleanly
// after readyTargetWait so slow encodings never stall or return 503.
func (g *generation) targetReadyLocked(now time.Time, hasPub bool, winEnd float64) (bool, time.Duration) {
	if !hasPub {
		return false, 0
	}
	if g.eof || g.targetPos <= g.offset+0.5 || winEnd >= g.targetPos+0.25 {
		return true, 0
	}
	if g.firstReadyAt.IsZero() {
		return false, readyTargetWait
	}
	elapsed := now.Sub(g.firstReadyAt)
	if elapsed >= readyTargetWait {
		return true, 0
	}
	return false, readyTargetWait - elapsed
}

// OpenAssetManifest serves index.m3u8 (master playlist for multi-audio, sliding media
// playlist for legacy single-audio), video.m3u8, or a{k}.m3u8 with strict host policy gating.
func (s *Session) OpenAssetManifest(ctx context.Context, genToken, asset string, policy AudioPolicy) (ManifestSnapshot, error) {
	if s == nil {
		return ManifestSnapshot{}, ErrUnavailable
	}
	gm := GenPattern.FindStringSubmatch(genToken)
	if gm == nil || !strings.HasSuffix(asset, ".m3u8") || !AssetPattern.MatchString(asset) {
		return ManifestSnapshot{}, ErrInvalid
	}
	genID, _ := strconv.ParseUint(gm[1], 10, 64)
	audioIdx := -1
	if asset != "index.m3u8" && asset != "video.m3u8" {
		k, ok := ParseAudioTrackAsset(asset)
		if !ok {
			return ManifestSnapshot{}, ErrInvalid
		}
		audioIdx = k
	}

	deadline := time.Now().Add(readyTimeout)
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return ManifestSnapshot{}, ErrSuperseded
		}
		if s.info.MultiAudio && audioIdx >= 0 {
			if audioIdx >= len(s.info.AudioTracks) {
				s.mu.Unlock()
				return ManifestSnapshot{}, ErrNotFound
			}
			if !policy.Allows(audioIdx) {
				s.mu.Unlock()
				return ManifestSnapshot{}, ErrForbidden
			}
		} else if !s.info.MultiAudio && asset != "index.m3u8" {
			s.mu.Unlock()
			return ManifestSnapshot{}, ErrNotFound
		}
		g := s.gens[genID]
		if g == nil {
			s.mu.Unlock()
			if s.nextGen >= genID {
				return ManifestSnapshot{}, ErrSuperseded
			}
			return ManifestSnapshot{}, ErrNotFound
		}
		now := time.Now()
		var targetWait time.Duration
		if g.multiAudio {
			switch {
			case asset == "index.m3u8":
				def := policy.DefaultIndex
				hasDef := def >= 0 && def < len(g.audio)
				vReady, vw := g.targetReadyLocked(now, len(g.published) > 0, g.windowEnd)
				aReady, aw := false, time.Duration(0)
				if hasDef {
					aReady, aw = g.targetReadyLocked(now, len(g.audio[def].published) > 0, g.audio[def].windowEnd)
				}
				if vReady && aReady {
					g.lastRead = now
					snap := renderMasterPlaylist(s.info.AudioTracks, def, policy.AllowAlternate, s.avgBps)
					snap.Generation = g.id
					snap.WindowStart = g.windowStart
					snap.WindowEnd = g.windowEnd
					snap.EOF = g.eof
					s.mu.Unlock()
					return snap, nil
				}
				targetWait = max(vw, aw)
			case asset == "video.m3u8":
				vReady, vw := g.targetReadyLocked(now, len(g.published) > 0, g.windowEnd)
				if vReady {
					g.lastRead = now
					snap := renderSlidingPlaylist(g.published, g.evictedDiscontinuities, g.effTargetDurLocked(), g.eof)
					snap.Generation = g.id
					s.mu.Unlock()
					return snap, nil
				}
				targetWait = vw
			default:
				if audioIdx < len(g.audio) {
					rs := g.audio[audioIdx]
					aReady, aw := g.targetReadyLocked(now, len(rs.published) > 0, rs.windowEnd)
					if aReady {
						g.lastRead = now
						snap := renderSlidingPlaylist(rs.published, rs.evictedDiscontinuities, rs.effTargetDurLocked(), g.eof)
						snap.Generation = g.id
						s.mu.Unlock()
						return snap, nil
					}
					targetWait = aw
				}
			}
		} else {
			ready, waitDur := g.targetReadyLocked(now, len(g.published) > 0, g.windowEnd)
			if ready {
				g.lastRead = now
				snap := renderSlidingPlaylist(g.published, g.evictedDiscontinuities, segmentSeconds, g.eof)
				snap.Generation = g.id
				s.mu.Unlock()
				return snap, nil
			}
			targetWait = waitDur
		}
		if g.superseded {
			s.mu.Unlock()
			return ManifestSnapshot{}, ErrSuperseded
		}
		if g.state == WorkerFailed && g.crashCount > maxCrashRetries {
			s.mu.Unlock()
			return ManifestSnapshot{}, ErrNotFound
		}
		if g.state == WorkerPressureStopped && len(g.published) == 0 {
			s.mu.Unlock()
			return ManifestSnapshot{}, ErrLowDisk
		}
		ch := g.readyCh
		s.mu.Unlock()

		rem := time.Until(deadline)
		if rem <= 0 {
			return ManifestSnapshot{}, ErrNotReady
		}
		if targetWait > 0 && targetWait < rem {
			rem = targetWait
		}
		timer := time.NewTimer(rem)
		select {
		case <-ch:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return ManifestSnapshot{}, ctx.Err()
		case <-timer.C:
			if targetWait > 0 && time.Until(deadline) > 0 {
				continue
			}
			return ManifestSnapshot{}, ErrNotReady
		}
	}
}

// AcquireAsset opens and pins an immutable init or segment file so eviction cannot
// remove it until SegmentHandle.Close() runs.
func (s *Session) AcquireAsset(genToken, asset string) (*SegmentHandle, error) {
	return s.AcquireAssetWithPolicy(genToken, asset, AudioPolicy{AllowAlternate: true})
}

// AcquireAssetWithPolicy enforces host Media Permissions for non-default audio renditions.
func (s *Session) AcquireAssetWithPolicy(genToken, asset string, policy AudioPolicy) (*SegmentHandle, error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	gm := GenPattern.FindStringSubmatch(genToken)
	if gm == nil || !AssetPattern.MatchString(asset) || strings.HasSuffix(asset, ".m3u8") {
		return nil, ErrInvalid
	}
	genID, _ := strconv.ParseUint(gm[1], 10, 64)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrSuperseded
	}
	g := s.gens[genID]
	if g == nil {
		s.mu.Unlock()
		if s.nextGen >= genID {
			return nil, ErrSuperseded
		}
		return nil, ErrNotFound
	}
	var target string
	var meta SegmentMeta
	var release func()
	if g.multiAudio {
		if strings.HasPrefix(asset, "v-init") {
			var found *storedInit
			for _, in := range g.inits {
				if !in.deleted && (in.name == asset || (asset == "v-init.mp4" && in.batch == 0)) {
					found = in
					break
				}
			}
			if found == nil {
				s.mu.Unlock()
				return nil, ErrNotFound
			}
			found.refs++
			g.refs++
			target = found.path
			meta = SegmentMeta{Key: AssetKey{MovieID: s.movieID, Generation: g.id, Rendition: "v", Kind: AssetInit, Batch: found.batch}}
			release = func() { s.mu.Lock(); found.refs--; g.refs--; s.mu.Unlock() }
		} else if strings.HasPrefix(asset, "v-seg-") {
			seq := parseSegNumberAny(asset, "v-seg-", math.MaxUint64)
			seg := g.segs[seq]
			if seg == nil {
				s.mu.Unlock()
				return nil, ErrNotFound
			}
			seg.refs++
			g.refs++
			target = seg.path
			meta = seg.meta
			release = func() { s.mu.Lock(); seg.refs--; g.refs--; s.mu.Unlock() }
		} else if k, ok := ParseAudioTrackAsset(asset); ok {
			if k >= len(g.audio) {
				s.mu.Unlock()
				return nil, ErrNotFound
			}
			if !policy.Allows(k) {
				s.mu.Unlock()
				return nil, ErrForbidden
			}
			rs := g.audio[k]
			initPrefix := fmt.Sprintf("a%d-init", k)
			segPrefix := fmt.Sprintf("a%d-seg-", k)
			if strings.HasPrefix(asset, initPrefix) {
				var found *storedInit
				for _, in := range rs.inits {
					if !in.deleted && (in.name == asset || (asset == initPrefix+".mp4" && in.batch == 0)) {
						found = in
						break
					}
				}
				if found == nil {
					s.mu.Unlock()
					return nil, ErrNotFound
				}
				found.refs++
				g.refs++
				target = found.path
				meta = SegmentMeta{Key: AssetKey{MovieID: s.movieID, Generation: g.id, Rendition: rs.id, Kind: AssetInit, Batch: found.batch}}
				release = func() { s.mu.Lock(); found.refs--; g.refs--; s.mu.Unlock() }
			} else {
				seq := parseSegNumberAny(asset, segPrefix, math.MaxUint64)
				seg := rs.segs[seq]
				if seg == nil {
					s.mu.Unlock()
					return nil, ErrNotFound
				}
				seg.refs++
				g.refs++
				target = seg.path
				meta = seg.meta
				release = func() { s.mu.Lock(); seg.refs--; g.refs--; s.mu.Unlock() }
			}
		} else {
			s.mu.Unlock()
			return nil, ErrNotFound
		}
	} else if strings.HasPrefix(asset, "init") {
		var found *storedInit
		for _, in := range g.inits {
			if !in.deleted && (in.name == asset || (asset == "init.mp4" && in.batch == 0)) {
				found = in
				break
			}
		}
		if found == nil {
			s.mu.Unlock()
			return nil, ErrNotFound
		}
		found.refs++
		g.refs++
		target = found.path
		meta = SegmentMeta{Key: AssetKey{MovieID: s.movieID, Generation: g.id, Kind: AssetInit, Batch: found.batch}}
		release = func() {
			s.mu.Lock()
			found.refs--
			g.refs--
			s.mu.Unlock()
		}
	} else if strings.HasPrefix(asset, "seg-") {
		seq := parseSegNumber(asset, math.MaxUint64)
		seg := g.segs[seq]
		if seg == nil {
			s.mu.Unlock()
			return nil, ErrNotFound
		}
		seg.refs++
		g.refs++
		target = seg.path
		meta = seg.meta
		release = func() {
			s.mu.Lock()
			seg.refs--
			g.refs--
			s.mu.Unlock()
		}
	} else {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	g.lastRead = time.Now()
	s.mu.Unlock()

	if isReparsePoint(target) {
		release()
		return nil, ErrNotFound
	}
	f, err := os.Open(target)
	if err != nil {
		release()
		return nil, ErrNotFound
	}
	info, serr := f.Stat()
	if serr != nil || !info.Mode().IsRegular() {
		f.Close()
		release()
		return nil, ErrNotFound
	}
	meta.Size = info.Size()
	return &SegmentHandle{File: f, Size: info.Size(), Meta: meta, onRelease: release}, nil
}

// RewritePlaylistViewer appends the non-secret viewer identifier to relative HLS URIs
// inside the HTTP delivery layer (keeping compat playlists viewer-agnostic for System A/B).
func RewritePlaylistViewer(raw []byte, viewer string) []byte {
	if viewer == "" || !viewerPattern.MatchString(viewer) {
		return raw
	}
	suffix := "?viewer=" + viewer
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, `#EXT-X-MAP:URI="`) && strings.HasSuffix(trimmed, `"`) {
			name := strings.TrimSuffix(strings.TrimPrefix(trimmed, `#EXT-X-MAP:URI="`), `"`)
			if AssetPattern.MatchString(name) {
				lines[i] = `#EXT-X-MAP:URI="` + name + suffix + `"`
			}
		} else if strings.HasPrefix(trimmed, `#EXT-X-MEDIA:`) && strings.Contains(trimmed, `URI="`) {
			if idx := strings.Index(trimmed, `URI="`); idx >= 0 {
				rest := trimmed[idx+5:]
				if end := strings.IndexByte(rest, '"'); end >= 0 {
					name := rest[:end]
					if AssetPattern.MatchString(name) {
						lines[i] = trimmed[:idx+5] + name + suffix + rest[end:]
					}
				}
			}
		} else if AssetPattern.MatchString(trimmed) {
			lines[i] = trimmed + suffix
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// Close cancels all generations and waits under one shared bounded deadline.
func (s *Session) Close() {
	s.closeWithDeadline(2500 * time.Millisecond)
}

func (s *Session) closeWithDeadline(waitBudget time.Duration) {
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
	close(s.stopMaint)
	var dones []<-chan struct{}
	for _, g := range s.gens {
		g.superseded = true
		g.workerReason = "shutdown"
		if g.workerRunning && g.workerCancel != nil {
			g.state = WorkerSuperseded
			g.workerCancel()
			if g.workerDone != nil {
				dones = append(dones, g.workerDone)
			}
		}
		g.signalReadyLocked()
	}
	dir := s.rootDir
	s.mu.Unlock()

	deadline := time.Now().Add(waitBudget)
	select {
	case <-s.maintDone:
	case <-time.After(max(100*time.Millisecond, time.Until(deadline))):
	}
	for _, done := range dones {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		select {
		case <-done:
		case <-time.After(rem):
		}
	}
	s.mu.Lock()
	s.gens = nil
	s.active = nil
	s.pendingDelete = nil
	s.mu.Unlock()
	if dir != "" {
		_, skipped := removeDirSafe(dir)
		if skipped > 0 && s.engine != nil {
			remBytes := dirSizeRecursive(dir)
			s.engine.mu.Lock()
			s.engine.drainingDirs = append(s.engine.drainingDirs, dir)
			s.engine.drainingBytes += remBytes
			s.engine.mu.Unlock()
		}
	}
}
