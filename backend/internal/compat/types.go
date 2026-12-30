package compat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	CacheLimitLowMiB    = 256
	CacheLimitMediumMiB = 512
	CacheLimitHighMiB   = 1024
	DefaultCacheMiB     = CacheLimitMediumMiB
	MinFreeDiskReserve  = 512 * 1024 * 1024 // keep at least 512 MiB free on cache volume
	OverheadReserve     = 16 * 1024 * 1024  // reserve for in-flight writes and fs overhead
	fsBlockSize         = 4096
)

// Shared canonical patterns reused by HTTP and desktop proxy routes.
var (
	GenPattern   = regexp.MustCompile(`^g([1-9]\d{0,11})$`)
	AssetPattern = regexp.MustCompile(`^(index\.m3u8|video\.m3u8|a[0-7]\.m3u8|(?:init|v-init|a[0-7]-init)(?:-\d{1,6})?\.mp4|(?:seg|v-seg|a[0-7]-seg)-\d{5,7}\.m4s)$`)
)

// Typed errors allow HTTP delivery to distinguish retryable/superseded states from true 404s.
var (
	ErrUnavailable = errors.New("Audio compatibility engine is unavailable on this host.")
	ErrForbidden   = errors.New("Media rendition is disabled by the host.")
	ErrNotFound    = errors.New("Converted media segment unavailable.")
	ErrNotReady    = errors.New("Converted media is still preparing.")
	ErrSuperseded  = errors.New("Converted media generation was replaced.")
	ErrInvalid     = errors.New("Invalid compatibility media request.")
	ErrLowDisk     = errors.New("Insufficient free disk space for temporary movie cache.")
)

// WorkerState explicitly classifies every FFmpeg worker lifecycle outcome (F11).
type WorkerState string

const (
	WorkerStarting        WorkerState = "starting"
	WorkerProducing       WorkerState = "producing"
	WorkerCompleted       WorkerState = "completed"
	WorkerSuperseded      WorkerState = "superseded"
	WorkerPressureStopped WorkerState = "pressure-stopped"
	WorkerFailed          WorkerState = "failed"
)

func (s WorkerState) Terminal() bool {
	return s == WorkerCompleted || s == WorkerSuperseded || s == WorkerPressureStopped || s == WorkerFailed
}

// WorkerToken uniquely identifies one worker invocation so stale goroutines
// can never mutate state belonging to a newer worker or generation.
type WorkerToken struct {
	SessionEpoch uint64
	GenID        uint64
	WorkerID     uint64
}

// AssetKind classifies viewer-agnostic media objects for local delivery and future System A/B relays.
type AssetKind string

const (
	AssetPlaylist AssetKind = "playlist"
	AssetInit     AssetKind = "init"
	AssetSegment  AssetKind = "segment"
)

// AssetKey identifies an immutable media artifact without exposing filesystem paths or viewer tokens.
// Rendition is "" for legacy muxed compat, "v" for shared video, or "a0".."a7" for audio tracks.
type AssetKey struct {
	MovieID    string
	Generation uint64
	Rendition  string
	Kind       AssetKind
	Seq        uint64
	Batch      uint64
}

func (k AssetKey) Name() string {
	switch k.Kind {
	case AssetPlaylist:
		if k.Rendition == "v" {
			return "video.m3u8"
		}
		if k.Rendition != "" {
			return k.Rendition + ".m3u8"
		}
		return "index.m3u8"
	case AssetInit:
		prefix := "init"
		if k.Rendition != "" {
			prefix = k.Rendition + "-init"
		}
		if k.Batch == 0 {
			return prefix + ".mp4"
		}
		return fmt.Sprintf("%s-%d.mp4", prefix, k.Batch)
	default:
		prefix := "seg-"
		if k.Rendition != "" {
			prefix = k.Rendition + "-seg-"
		}
		return fmt.Sprintf("%s%05d.m4s", prefix, k.Seq)
	}
}

// SegmentMeta describes one finalized immutable fMP4 segment on the authoritative source clock.
type SegmentMeta struct {
	Key           AssetKey
	SourceStart   float64
	Duration      float64
	Discontinuity bool
	Size          int64
}

// Config stores non-secret host preferences separately from disposable cache data.
type Config struct {
	CacheLimitMiB int `json:"cacheLimitMiB"`
}

func ValidCacheLimitMiB(mib int) bool {
	return mib == CacheLimitLowMiB || mib == CacheLimitMediumMiB || mib == CacheLimitHighMiB
}

func DefaultConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "VibeSync", "config.json")
}

func loadConfig(path string) Config {
	cfg := Config{CacheLimitMiB: DefaultCacheMiB}
	if path == "" || isReparsePoint(path) {
		return cfg
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 64*1024 {
		return cfg
	}
	var parsed Config
	if json.Unmarshal(raw, &parsed) == nil && ValidCacheLimitMiB(parsed.CacheLimitMiB) {
		cfg.CacheLimitMiB = parsed.CacheLimitMiB
	}
	return cfg
}

func saveConfig(path string, cfg Config) error {
	if path == "" {
		return errors.New("Config location unavailable.")
	}
	if !ValidCacheLimitMiB(cfg.CacheLimitMiB) {
		return errors.New("Choose 256, 512 or 1024 MiB.")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("Could not create settings folder.")
	}
	if isReparsePoint(dir) {
		return errors.New("Settings folder is unsafe.")
	}
	if info, err := os.Lstat(path); err == nil && (isReparsePoint(path) || !info.Mode().IsRegular()) {
		return errors.New("Settings file is unsafe.")
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return errors.New("Could not write settings file.")
	}
	tmpName := tmp.Name()
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return errors.New("Could not write settings file.")
	}
	_ = tmp.Chmod(0600)
	_ = tmp.Sync()
	if err = tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return errors.New("Could not save settings file.")
	}
	if err = os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return errors.New("Could not replace settings file.")
	}
	return nil
}

// CacheStats reports current disk cache state for host Settings UI.
type CacheStats struct {
	UsedBytes             int64   `json:"usedBytes"`
	ConfiguredLimitBytes  int64   `json:"configuredLimitBytes"`
	EffectiveLimitBytes   int64   `json:"effectiveLimitBytes"`
	CacheLimitMiB         int     `json:"cacheLimitMiB"`
	Location              string  `json:"location"`
	LowDisk               bool    `json:"lowDisk,omitempty"`
	ActiveMovie           bool    `json:"activeMovie"`
	WorkerState           string  `json:"workerState,omitempty"`
	Turnovers             uint64  `json:"turnovers,omitempty"`
	Constrained           bool    `json:"constrained,omitempty"`
	Infeasible            bool    `json:"infeasible,omitempty"`
	MinRequiredBytes      int64   `json:"minRequiredBytes,omitempty"`
	EffectiveRetentionSec float64 `json:"effectiveRetentionSec,omitempty"`
	EffectiveAheadSec     float64 `json:"effectiveAheadSec,omitempty"`
	BackpressureReason    string  `json:"backpressureReason,omitempty"`
}

// ClearResult reports actual verified reclaimed disk storage.
type ClearResult struct {
	ReclaimedBytes       int64 `json:"reclaimedBytes"`
	RemainingUsedBytes   int64 `json:"remainingUsedBytes"`
	SkippedLockedCount   int   `json:"skippedLockedCount"`
	ActivePreservedBytes int64 `json:"activePreservedBytes"`
	DurationMs           int64 `json:"durationMs"`
}

func alignToBlock(size int64) int64 {
	if size <= 0 {
		return 0
	}
	rem := size % fsBlockSize
	if rem == 0 {
		return size
	}
	return size + (fsBlockSize - rem)
}

func formatProgramDateTime(sourceSec float64) string {
	epoch := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if sourceSec < 0 {
		sourceSec = 0
	}
	return epoch.Add(time.Duration(sourceSec*1000+0.5) * time.Millisecond).Format("2006-01-02T15:04:05.000Z")
}

// ManifestSnapshot captures an immutable rendered sliding HLS media playlist.
type ManifestSnapshot struct {
	Body          []byte
	Generation    uint64
	MediaSequence uint64
	WindowStart   float64
	WindowEnd     float64
	EOF           bool
}
