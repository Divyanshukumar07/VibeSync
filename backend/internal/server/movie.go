package server

import (
	"net/http"
	"strings"
	"time"
)

func (a api) mediaSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &body) {
		return
	}
	if a.rooms.IsOwner(body.Token) || !a.rooms.MediaAllowed(body.Token) {
		http.Error(w, "Session unavailable", 403)
		return
	}
	viewer := a.rooms.MediaIdentity(body.Token)
	if viewer == "" {
		http.Error(w, "Session unavailable", 403)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "vs_media_" + viewer, Value: body.Token, Path: "/api/movie/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	respond(w, 200, map[string]string{"viewer": viewer})
}
func (a api) movie(w http.ResponseWriter, r *http.Request) {
	token := owner(r)
	if token == "" {
		if c, e := r.Cookie("vs_media_" + r.URL.Query().Get("viewer")); e == nil {
			token = c.Value
		}
	}
	// The desktop adapter supplies only its pinned guest credential.
	if token == "" {
		token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if a.rooms.IsOwner(token) && owner(r) != token {
		http.Error(w, "Session unavailable", 403)
		return
	}
	m, reader, err := a.rooms.OpenMovie(token, r.PathValue("id"))
	if err != nil {
		http.Error(w, "Movie unavailable", 403)
		return
	}
	if !a.limits.acquire(endpoint(r.RemoteAddr)) {
		http.Error(w, "Too many streams", 429)
		return
	}
	defer a.limits.release(endpoint(r.RemoteAddr))
	// Bound multipart complexity. Browser players use a single byte range.
	if strings.Contains(r.Header.Get("Range"), ",") {
		http.Error(w, "Multiple ranges are not supported", 416)
		return
	}
	w.Header().Set("Content-Type", m.Type)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(&movieWriter{w, r}, r, m.Name, time.Time{}, reader)
}

// Refresh a bounded write deadline for each chunk; large movies must not inherit
// the ordinary API's 15-second total response deadline.
type movieWriter struct {
	http.ResponseWriter
	request *http.Request
}

func (w *movieWriter) Write(p []byte) (int, error) {
	if err := w.request.Context().Err(); err != nil {
		return 0, err
	}
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(15 * time.Second))
	return w.ResponseWriter.Write(p)
}
