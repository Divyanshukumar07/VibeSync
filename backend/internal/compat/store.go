package compat

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SegmentHandle pins a single open segment/init file so eviction cannot unlink
// or fail with Windows sharing violations while an HTTP response is streaming.
type SegmentHandle struct {
	File      *os.File
	Size      int64
	Meta      SegmentMeta
	onRelease func()
	once      sync.Once
}

func (h *SegmentHandle) Close() error {
	if h == nil {
		return nil
	}
	var err error
	h.once.Do(func() {
		if h.File != nil {
			err = h.File.Close()
		}
		if h.onRelease != nil {
			h.onRelease()
		}
	})
	return err
}

// storedSegment tracks one finalized immutable segment across its lifecycle:
// Published (in index.m3u8) -> Retired (removed from playlist, retained for RFC 8216
// >= max(3*targetDur, 18s) and while refs > 0) -> Deleted (verified removed from disk).
type storedSegment struct {
	meta      SegmentMeta
	path      string
	batch     uint64
	initName  string
	diskSize  int64 // block-aligned size for accurate ledger accounting
	published bool
	retiredAt time.Time
	refs      int
}

type storedInit struct {
	batch    uint64
	name     string
	path     string
	diskSize int64
	refs     int
	deleted  bool
}

// BufferBudget defines the adaptive sliding-window parameters computed from
// measured bitrate, effective disk limit, actual segment target duration, and viewer lag.
type BufferBudget struct {
	BackSeconds       float64
	AheadSeconds      float64
	RetentionSec      float64 // Effective post-removal availability (within [MinRetentionSec, 18s+])
	MinRetentionSec   float64 // Hard RFC 8216 floor: 3 * TargetDuration
	TargetDuration    int
	BitrateBps        float64
	InFlightReserve   int64
	MinRequiredBytes  int64
	PreferredMinBytes int64
	RetentionDegraded bool
	Infeasible        bool
}

// ResumeLeadSeconds guarantees strict hysteresis below AheadSeconds across all
// positive budgets (0.50*a <= resumeLead <= 0.55*a < a, gap >= 0.45*a), avoiding
// FFmpeg ahead-cap restart thrashing even at tight storage caps or long GOPs.
func (b BufferBudget) ResumeLeadSeconds() float64 {
	a := b.AheadSeconds
	if a <= 0 || math.IsNaN(a) || math.IsInf(a, 0) {
		return 0
	}
	td := float64(max(b.TargetDuration, 1))
	gap := math.Max(a*0.45, math.Min(a*0.50, 2.0*td))
	return math.Max(0, a-gap)
}

func computeInFlightReserve(measuredBps float64, targetDur int) int64 {
	if targetDur < 1 {
		targetDur = segmentSeconds
	}
	if measuredBps <= 0 {
		return OverheadReserve
	}
	avgSegBytes := (measuredBps / 8.0) * float64(targetDur)
	reserve := int64(math.Ceil(avgSegBytes * 1.25))
	if reserve < OverheadReserve {
		return OverheadReserve
	}
	return reserve
}

// ComputeBufferBudget adapts back-history, ahead-horizon, and post-removal retention
// from a single source of truth without inventing phantom disk space or violating
// the hard RFC 8216 floor (3 * targetDur).
func ComputeBufferBudget(effectiveLimitBytes int64, measuredBps float64, targetDur int, lagSeconds float64) BufferBudget {
	if targetDur < 1 {
		targetDur = segmentSeconds
	}
	if measuredBps <= 0 {
		measuredBps = 5_000_000 // conservative 5 Mbps initial estimate until first segments land
	}
	reserve := computeInFlightReserve(measuredBps, targetDur)
	bytesPerSec := measuredBps / 8.0
	if bytesPerSec < 64*1024 {
		bytesPerSec = 64 * 1024
	}
	td := float64(targetDur)
	hardMinRet := 3.0 * td
	targetRet := math.Max(hardMinRet, 18.0)
	minBack := 2.0 * td
	minAhead := 2.0 * td
	minRequiredSec := minBack + minAhead + hardMinRet
	preferredSec := minBack + minAhead + targetRet

	minRequiredBytes := int64(math.Ceil(minRequiredSec*bytesPerSec/0.70)) + reserve
	preferredMinBytes := int64(math.Ceil(preferredSec*bytesPerSec/0.70)) + reserve

	rawUsable := float64(effectiveLimitBytes - reserve)
	if rawUsable < 0 {
		rawUsable = 0
	}
	usable := rawUsable * 0.70
	maxTotalSec := usable / bytesPerSec

	infeasible := usable <= 0 || maxTotalSec < minRequiredSec
	retentionDegraded := !infeasible && maxTotalSec < preferredSec

	// Starting targets from Stage 6 spec: 15-30s back, 30-60s ahead.
	back := 25.0
	if lagSeconds > back {
		back = math.Min(lagSeconds+8.0, 60.0)
	}
	ahead := 45.0
	retention := targetRet

	if infeasible {
		return BufferBudget{
			BackSeconds:       minBack,
			AheadSeconds:      minAhead,
			RetentionSec:      hardMinRet,
			MinRetentionSec:   hardMinRet,
			TargetDuration:    targetDur,
			BitrateBps:        measuredBps,
			InFlightReserve:   reserve,
			MinRequiredBytes:  minRequiredBytes,
			PreferredMinBytes: preferredMinBytes,
			RetentionDegraded: true,
			Infeasible:        true,
		}
	}

	if back+ahead+retention > maxTotalSec {
		availWithTargetRet := maxTotalSec - targetRet
		if availWithTargetRet >= minBack+minAhead {
			back = math.Max(minBack, math.Min(back, availWithTargetRet*0.30))
			ahead = math.Max(minAhead, availWithTargetRet-back)
		} else {
			// Retain hard RFC 8216 floor first, then shrink window cleanly to minBack/minAhead.
			back = minBack
			ahead = minAhead
			retention = math.Max(hardMinRet, math.Min(targetRet, maxTotalSec-(back+ahead)))
		}
	}

	return BufferBudget{
		BackSeconds:       back,
		AheadSeconds:      ahead,
		RetentionSec:      retention,
		MinRetentionSec:   hardMinRet,
		TargetDuration:    targetDur,
		BitrateBps:        measuredBps,
		InFlightReserve:   reserve,
		MinRequiredBytes:  minRequiredBytes,
		PreferredMinBytes: preferredMinBytes,
		RetentionDegraded: retentionDegraded,
		Infeasible:        false,
	}
}

// removeWithRetry deletes a single regular file safely (no reparse follow), retrying
// transient Windows sharing violations briefly without blocking indefinitely.
func removeWithRetry(path string) (removed bool, err error) {
	if isReparsePoint(path) {
		return false, nil
	}
	for attempt := 0; attempt < 5; attempt++ {
		err = os.Remove(path)
		if err == nil || os.IsNotExist(err) {
			return true, nil
		}
		if !isTransientLockErr(err) {
			return false, err
		}
		time.Sleep(time.Duration(25*(attempt+1)) * time.Millisecond)
	}
	return false, err
}

// renderSlidingPlaylist renders an RFC 8216 v7 fMP4 sliding media playlist containing
// only currently published segments, with accurate MEDIA-SEQUENCE, DISCONTINUITY-SEQUENCE,
// EXT-X-MAP per batch, INDEPENDENT-SEGMENTS, and PROGRAM-DATE-TIME source anchoring.
func renderSlidingPlaylist(
	published []*storedSegment,
	evictedDiscontinuities uint64,
	targetDur int,
	eof bool,
) ManifestSnapshot {
	if len(published) == 0 {
		return ManifestSnapshot{EOF: eof}
	}
	if targetDur < 1 {
		targetDur = segmentSeconds
	}
	maxSeg := 0.0
	for _, s := range published {
		if s.meta.Duration > maxSeg {
			maxSeg = s.meta.Duration
		}
	}
	td := int(math.Ceil(maxSeg))
	if td < targetDur {
		td = targetDur
	}
	first := published[0]
	last := published[len(published)-1]
	var sb strings.Builder
	sb.WriteString("#EXTM3U\n")
	sb.WriteString("#EXT-X-VERSION:7\n")
	fmt.Fprintf(&sb, "#EXT-X-TARGETDURATION:%d\n", td)
	fmt.Fprintf(&sb, "#EXT-X-MEDIA-SEQUENCE:%d\n", first.meta.Key.Seq)
	if evictedDiscontinuities > 0 {
		fmt.Fprintf(&sb, "#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", evictedDiscontinuities)
	}
	sb.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	var currentBatch uint64 = math.MaxUint64
	for i, s := range published {
		if i == 0 {
			currentBatch = s.batch
			fmt.Fprintf(&sb, "#EXT-X-MAP:URI=\"%s\"\n", s.initName)
		} else if s.meta.Discontinuity || s.batch != currentBatch {
			sb.WriteString("#EXT-X-DISCONTINUITY\n")
			if s.batch != currentBatch {
				currentBatch = s.batch
				fmt.Fprintf(&sb, "#EXT-X-MAP:URI=\"%s\"\n", s.initName)
			}
		}
		fmt.Fprintf(&sb, "#EXT-X-PROGRAM-DATE-TIME:%s\n", formatProgramDateTime(s.meta.SourceStart))
		fmt.Fprintf(&sb, "#EXTINF:%.6f,\n", s.meta.Duration)
		fmt.Fprintf(&sb, "%s\n", s.meta.Key.Name())
	}
	if eof {
		sb.WriteString("#EXT-X-ENDLIST\n")
	}
	return ManifestSnapshot{
		Body:          []byte(sb.String()),
		Generation:    first.meta.Key.Generation,
		MediaSequence: first.meta.Key.Seq,
		WindowStart:   first.meta.SourceStart,
		WindowEnd:     last.meta.SourceStart + last.meta.Duration,
		EOF:           eof,
	}
}

// parseBatchPlaylist reads finalized segments declared by FFmpeg's per-batch playlist
// (only written atomically via -hls_flags temp_file).
type parsedSeg struct {
	name     string
	duration float64
}

func parseBatchPlaylist(path string) (segs []parsedSeg, ended bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var curDur float64
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#EXTINF:") {
			raw := strings.TrimPrefix(t, "#EXTINF:")
			if comma := strings.IndexByte(raw, ','); comma >= 0 {
				raw = raw[:comma]
			}
			if d, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && d > 0 {
				curDur = d
			}
		} else if t == "#EXT-X-ENDLIST" {
			ended = true
		} else if curDur > 0 && AssetPattern.MatchString(t) && strings.HasPrefix(t, "seg-") {
			segs = append(segs, parsedSeg{name: t, duration: curDur})
			curDur = 0
		}
	}
	return segs, ended
}

func dirSizeRecursive(dir string) int64 {
	var total int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, entry := range entries {
		p := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 || isReparsePoint(p) {
			continue
		}
		if entry.IsDir() {
			total += dirSizeRecursive(p)
		} else if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			total += alignToBlock(info.Size())
		}
	}
	return total
}

func removeDirSafe(dir string) (reclaimed int64, skipped int) {
	if isReparsePoint(dir) {
		return 0, 1
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0
		}
		return 0, 1
	}
	for _, entry := range entries {
		p := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 || isReparsePoint(p) {
			skipped++
			continue
		}
		if entry.IsDir() {
			r, s := removeDirSafe(p)
			reclaimed += r
			skipped += s
			continue
		}
		var sz int64
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			sz = alignToBlock(info.Size())
		}
		if ok, _ := removeWithRetry(p); ok {
			reclaimed += sz
		} else {
			skipped++
		}
	}
	if skipped == 0 {
		_ = os.Remove(dir)
	}
	return reclaimed, skipped
}

func sortRetiredByID(list []*generation) {
	slices.SortFunc(list, func(a, b *generation) int {
		if a.id < b.id {
			return -1
		}
		if a.id > b.id {
			return 1
		}
		return 0
	})
}
