package compat

import (
	"slices"
)

// CatalogSegment is a path-free immutable descriptor of a published Stage 6 segment.
type CatalogSegment struct {
	MovieID       string
	Generation    uint64
	Rendition     string
	AssetName     string
	Kind          AssetKind
	Seq           uint64
	Batch         uint64
	SourceStart   float64
	Duration      float64
	Size          int64
	Discontinuity bool
	CacheCovered  bool
}

// CatalogSnapshot exposes the active Stage 6 generation window, cache accounting,
// retired generation IDs, and authorized published segments without leaking disk paths.
type CatalogSnapshot struct {
	MovieID             string
	ActiveGeneration    uint64
	Offset              float64
	WindowStart         float64
	WindowEnd           float64
	WorkerState         WorkerState
	MultiAudio          bool
	DefaultAudio        int
	AllowAlternate      bool
	TotalCachedBytes    int64
	EffectiveLimitBytes int64
	LowDisk             bool
	RetiredGenerations  []uint64
	Segments            []CatalogSegment
}

// SnapshotCatalog returns a read-only Stage 6 snapshot filtered by the room's AudioPolicy.
// It never spawns FFmpeg, alters playlists, modifies eviction, or exposes filesystem paths.
func (s *Session) SnapshotCatalog(policy AudioPolicy) CatalogSnapshot {
	if s == nil {
		return CatalogSnapshot{}
	}
	s.mu.Lock()
	snap := CatalogSnapshot{
		MovieID:        s.movieID,
		MultiAudio:     s.info.MultiAudio,
		DefaultAudio:   policy.DefaultIndex,
		AllowAlternate: policy.AllowAlternate,
	}
	if s.active != nil && !s.closed {
		g := s.active
		snap.ActiveGeneration = g.id
		snap.Offset = g.offset
		snap.WindowStart = g.windowStart
		snap.WindowEnd = g.windowEnd
		snap.WorkerState = g.state
		for _, seg := range g.published {
			snap.Segments = append(snap.Segments, CatalogSegment{
				MovieID:       seg.meta.Key.MovieID,
				Generation:    seg.meta.Key.Generation,
				Rendition:     seg.meta.Key.Rendition,
				AssetName:     seg.meta.Key.Name(),
				Kind:          seg.meta.Key.Kind,
				Seq:           seg.meta.Key.Seq,
				Batch:         seg.batch,
				SourceStart:   seg.meta.SourceStart,
				Duration:      seg.meta.Duration,
				Size:          seg.meta.Size,
				Discontinuity: seg.meta.Discontinuity,
				CacheCovered:  !g.deleted,
			})
		}
		if g.multiAudio {
			for k, rs := range g.audio {
				if !policy.Allows(k) {
					continue
				}
				for _, seg := range rs.published {
					snap.Segments = append(snap.Segments, CatalogSegment{
						MovieID:       seg.meta.Key.MovieID,
						Generation:    seg.meta.Key.Generation,
						Rendition:     seg.meta.Key.Rendition,
						AssetName:     seg.meta.Key.Name(),
						Kind:          seg.meta.Key.Kind,
						Seq:           seg.meta.Key.Seq,
						Batch:         seg.batch,
						SourceStart:   seg.meta.SourceStart,
						Duration:      seg.meta.Duration,
						Size:          seg.meta.Size,
						Discontinuity: seg.meta.Discontinuity,
						CacheCovered:  !g.deleted,
					})
				}
			}
		}
	}
	for id, g := range s.gens {
		if s.active == nil || id != s.active.id {
			if !g.deleted {
				snap.RetiredGenerations = append(snap.RetiredGenerations, id)
			}
		}
	}
	slices.Sort(snap.RetiredGenerations)
	snap.TotalCachedBytes = s.totalBytesLocked()
	eng := s.engine
	s.mu.Unlock()

	if eng != nil {
		st := eng.Stats()
		snap.TotalCachedBytes = st.UsedBytes
		snap.EffectiveLimitBytes = st.EffectiveLimitBytes
		snap.LowDisk = st.LowDisk
	}
	return snap
}
