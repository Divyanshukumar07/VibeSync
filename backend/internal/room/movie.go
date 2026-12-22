package room

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Movie struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Type string `json:"type"`
}
type movieFile struct {
	Movie
	file *os.File
}

// SelectMovie is called only by the native picker; no HTTP path is accepted.
func (s *Store) SelectMovie(owner, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(owner) {
		return ErrDenied
	}
	kind := ""
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v":
		kind = "video/mp4"
	case ".webm":
		kind = "video/webm"
	default:
		return errors.New("Choose MP4 (H.264/AAC recommended) or WebM. MKV and AVI are not supported.")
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
	if s.movie != nil {
		s.movie.file.Close()
	}
	s.movie = &movieFile{Movie{secret()[:16], info.Name(), info.Size(), kind}, f}
	s.playback = Playback{MovieID: s.movie.ID, UpdatedAt: time.Now().UnixMilli(), Revision: s.playback.Revision + 1}
	s.notify()
	return nil
}
func (s *Store) mediaAllowed(token string) bool {
	for _, p := range s.people {
		if p.token == token && p.status == "admitted" && p.connections > 0 {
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
		if p.token == token {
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
