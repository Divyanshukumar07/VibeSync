package room

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"vibesync/internal/compat"
)

type MovieCompat struct {
	Available    bool                `json:"available"`
	AudioCodec   string              `json:"audioCodec,omitempty"`
	Duration     float64             `json:"duration,omitempty"`
	Generation   uint64              `json:"generation,omitempty"`
	Offset       float64             `json:"offset,omitempty"`
	WindowStart  float64             `json:"windowStart,omitempty"`
	WindowEnd    float64             `json:"windowEnd,omitempty"`
	State        string              `json:"state,omitempty"`
	MultiAudio   bool                `json:"multiAudio,omitempty"`
	DefaultAudio int                 `json:"defaultAudio,omitempty"`
	AudioTracks  []compat.AudioTrack `json:"audioTracks,omitempty"`
}

type Movie struct {
	ID        string                 `json:"id"`
	Name      string                 `json:"name"`
	Size      int64                  `json:"size"`
	Type      string                 `json:"type"`
	Tracks    []string               `json:"tracks,omitempty"`
	Compat    *MovieCompat           `json:"compat,omitempty"`
	Subtitles []compat.SubtitleTrack `json:"subtitles,omitempty"`
}
type movieFile struct {
	Movie
	duration float64
	file     *os.File
	path     string                // host-only unexported path; never exposed to guests, URLs or logs
	compat   *compat.Session       // nil when direct playback is used
	subs     *compat.SubtitleCache // nil when no extracted text subtitles are available
}

// SelectMovie is called only by the native picker; no HTTP path is accepted.
func (s *Store) SelectMovie(owner, path string) error {
	s.mu.Lock()
	authorized := s.isOwner(owner)
	s.mu.Unlock()
	if !authorized {
		return ErrDenied
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".webm", ".mkv":
	default:
		return errors.New("Choose MP4, M4V, WebM or MKV. H.264 video with AAC audio in MP4 is recommended.")
	}
	f, err := os.Open(path)
	if err != nil {
		return errors.New("Cannot open the selected movie.")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		f.Close()
		return errors.New("Choose a nonempty regular movie file.")
	}
	m := Movie{ID: secret()[:16], Name: info.Name(), Size: info.Size()}
	m.Type, m.Tracks, err = inspectMovie(f, m.Size)
	if err != nil {
		f.Close()
		return err
	}
	duration := movieDuration(f, m.Type, m.Size)
	absPath, _ := filepath.Abs(path)
	var compatSession *compat.Session
	needsCompat := compat.NeedsAudioCompat(m.Tracks)
	multiHint := compat.HasMultiAudioHint(m.Tracks)
	if needsCompat || multiHint {
		if s.Compat != nil && absPath != "" {
			if probe, eligible, perr := s.Compat.ProbeMedia(context.Background(), absPath); perr == nil && eligible {
				if sess, serr := s.Compat.StartSession(m.ID, absPath, probe); serr == nil {
					if gen, off, gerr := sess.SyncPlayback(0, true); gerr == nil {
						compatSession = sess
						if probe.Duration > 0 {
							duration = probe.Duration
						}
						m.Compat = &MovieCompat{
							Available:    true,
							AudioCodec:   probe.AudioCodec,
							Duration:     probe.Duration,
							Generation:   gen,
							Offset:       off,
							MultiAudio:   probe.MultiAudio,
							DefaultAudio: probe.DefaultAudio,
							AudioTracks:  probe.AudioTracks,
						}
					} else {
						sess.Close()
					}
				}
			}
		}
		if needsCompat && m.Compat == nil {
			m.Compat = &MovieCompat{Available: false}
		}
	}
	var subCache *compat.SubtitleCache
	if s.Compat != nil && absPath != "" && compat.HasTextSubtitleHint(m.Tracks) {
		if subTracks, serr := s.Compat.ProbeSubtitles(context.Background(), absPath); serr == nil && len(subTracks) > 0 {
			subCache = s.Compat.NewSubtitleCache(absPath, subTracks)
			m.Subtitles = subCache.Tracks()
		}
	}
	// Keep disk I/O outside the room lock. The room may have ended during inspection.
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(owner) {
		if compatSession != nil {
			compatSession.Close()
		}
		if subCache != nil {
			subCache.Close()
		}
		f.Close()
		return ErrDenied
	}
	if s.movie != nil {
		if s.movie.compat != nil {
			s.movie.compat.Close()
		}
		if s.movie.subs != nil {
			s.movie.subs.Close()
		}
		s.movie.file.Close()
	}
	s.movie = &movieFile{Movie: m, duration: duration, file: f, path: absPath, compat: compatSession, subs: subCache}
	s.playback = Playback{MovieID: s.movie.ID, UpdatedAt: time.Now().UnixMilli(), Revision: s.playback.Revision + 1}
	s.notify()
	return nil
}

// OpenCompatManifest authorizes and returns a viewer-agnostic HLS playlist snapshot
// (master playlist, video sliding playlist, or permitted audio rendition playlist).
func (s *Store) OpenCompatManifest(ctx context.Context, token, id, gen, asset string) (compat.ManifestSnapshot, error) {
	s.mu.Lock()
	if !s.mediaAllowed(token) || s.movie == nil || s.movie.ID != id || s.movie.compat == nil {
		s.mu.Unlock()
		return compat.ManifestSnapshot{}, ErrDenied
	}
	sess := s.movie.compat
	allowAudio := s.effectiveMediaMode().AllowAudio()
	s.mu.Unlock()
	snap, err := sess.OpenAssetManifest(ctx, gen, asset, allowAudio)
	if errors.Is(err, compat.ErrForbidden) {
		return compat.ManifestSnapshot{}, ErrDenied
	}
	return snap, err
}

// AcquireCompatAsset authorizes and pins an immutable segment or init file handle.
func (s *Store) AcquireCompatAsset(token, id, gen, asset string) (*compat.SegmentHandle, error) {
	s.mu.Lock()
	if !s.mediaAllowed(token) || s.movie == nil || s.movie.ID != id || s.movie.compat == nil {
		s.mu.Unlock()
		return nil, ErrDenied
	}
	sess := s.movie.compat
	allowAudio := s.effectiveMediaMode().AllowAudio()
	s.mu.Unlock()
	h, err := sess.AcquireAssetWithPolicy(gen, asset, allowAudio)
	if errors.Is(err, compat.ErrForbidden) {
		return nil, ErrDenied
	}
	return h, err
}

// OpenSubtitle authorizes and returns extracted WebVTT bytes for an embedded text
// subtitle track of the active movie without exposing source paths or tokens.
func (s *Store) OpenSubtitle(ctx context.Context, token, id string, idx int) ([]byte, error) {
	s.mu.Lock()
	if !s.mediaAllowed(token) || s.movie == nil || s.movie.ID != id || s.movie.subs == nil || !s.effectiveMediaMode().AllowSubtitles() {
		s.mu.Unlock()
		return nil, ErrDenied
	}
	cache := s.movie.subs
	s.mu.Unlock()
	return cache.GetWebVTT(ctx, idx)
}
func (s *Store) mediaAllowed(token string) bool {
	for _, p := range s.people {
		if EqualSecret(p.token, token) && p.status == "admitted" && p.connections > 0 {
			return true
		}
	}
	return false
}
func (s *Store) MediaAllowed(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mediaAllowed(token)
}

func (s *Store) MediaIdentity(token string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.mediaAllowed(token) {
		return ""
	}
	for _, p := range s.people {
		if EqualSecret(p.token, token) {
			return p.ID
		}
	}
	return ""
}
func (s *Store) OpenMovie(token, id string) (Movie, io.ReadSeeker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.mediaAllowed(token) || s.movie == nil || s.movie.ID != id {
		return Movie{}, nil, ErrDenied
	}
	return s.movie.Movie, &movieReader{s: s, token: token, id: id, size: s.movie.Size}, nil
}

type movieReader struct {
	s            *Store
	token, id    string
	size, offset int64
}

func (r *movieReader) Read(p []byte) (int, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if !r.s.mediaAllowed(r.token) || r.s.movie == nil || r.s.movie.ID != r.id {
		return 0, ErrDenied
	}
	if len(p) > 32768 {
		p = p[:32768]
	}
	n, e := r.s.movie.file.ReadAt(p, r.offset)
	r.offset += int64(n)
	return n, e
}
func (r *movieReader) Seek(n int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		n += r.offset
	case io.SeekEnd:
		n += r.size
	default:
		return 0, errors.New("invalid seek")
	}
	if n < 0 {
		return 0, errors.New("invalid seek")
	}
	r.offset = n
	return n, nil
}
