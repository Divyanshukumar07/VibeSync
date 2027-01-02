package server

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"vibesync/internal/compat"
	"vibesync/internal/room"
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
	http.SetCookie(w, &http.Cookie{Name: "vs_media_" + viewer, Value: body.Token, Path: "/api/movie/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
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
	if a.rooms.IsOwner(token) && !room.EqualSecret(owner(r), token) {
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
	http.ServeContent(&movieWriter{ResponseWriter: w, request: r}, r, m.Name, time.Time{}, reader)
}

func (a api) movieRoute(w http.ResponseWriter, r *http.Request) {
	viewer := r.URL.Query().Get("viewer")
	token := owner(r)
	if token == "" && viewer != "" {
		if c, e := r.Cookie("vs_media_" + viewer); e == nil {
			token = c.Value
		}
	}
	if token == "" {
		token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if a.rooms.IsOwner(token) && !room.EqualSecret(owner(r), token) {
		http.Error(w, "Session unavailable", 403)
		return
	}
	dec, err := a.rooms.RouteMovieSegment(token, r.PathValue("id"), r.PathValue("gen"), r.PathValue("asset"), r.TLS != nil, r.URL.Query().Get("exclude"))
	if err != nil {
		writeCompatErr(w, err)
		return
	}
	if r.TLS != nil && a.httpPort > 0 && a.rooms.SystemAEnabled() && dec.Reason == "https-same-origin-no-mixed-content" {
		// Tell HTTPS callers honestly that the URL stays same-origin HTTPS while
		// movieCompat may transparently proxy verified bytes from private LAN helpers.
		dec.Reason = "https-same-origin-host-proxied"
	}
	respond(w, 200, dec)
}

func (a api) movieCompat(w http.ResponseWriter, r *http.Request) {
	viewer := r.URL.Query().Get("viewer")
	token := owner(r)
	if token == "" && viewer != "" {
		if c, e := r.Cookie("vs_media_" + viewer); e == nil {
			token = c.Value
		}
	}
	if token == "" {
		token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if a.rooms.IsOwner(token) && !room.EqualSecret(owner(r), token) {
		http.Error(w, "Session unavailable", 403)
		return
	}
	if a.rooms.IsOwner(token) {
		viewer = ""
	}
	asset := r.PathValue("asset")
	if !a.rooms.MediaAllowed(token) {
		http.Error(w, "Movie unavailable", 403)
		return
	}
	if !a.limits.acquire(endpoint(r.RemoteAddr)) {
		http.Error(w, "Too many streams", 429)
		return
	}
	defer a.limits.release(endpoint(r.RemoteAddr))
	if strings.HasSuffix(asset, ".m3u8") {
		snap, err := a.rooms.OpenCompatManifest(r.Context(), token, r.PathValue("id"), r.PathValue("gen"), asset, r.URL.Query().Get("audio"))
		if err != nil {
			writeCompatErr(w, err)
			return
		}
		// Apply per-viewer URL rewriting in the delivery layer (keeps compat playlists viewer-agnostic for System A/B).
		body := compat.RewritePlaylistViewer(snap.Body, viewer)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-VibeSync-Generation", strconv.FormatUint(snap.Generation, 10))
		w.Header().Set("X-VibeSync-Window-Start", fmt.Sprintf("%.3f", snap.WindowStart))
		w.WriteHeader(200)
		_, _ = (&movieWriter{ResponseWriter: w, request: r}).Write(body)
		return
	}
	// When host System A is ON and a consented native helper worker child or authenticated
	// remote native peer relay is active, route Stage 6 segments through the helper and fall
	// back transparently to the authoritative host file on any error/timeout/disconnect
	// (FR-050, FR-167, FR-168, AC-079). HTTPS browser viewers stay 100% same-origin HTTPS
	// (zero mixed content, zero helper secrets exposed to browsers) via backend proxy.
	if r.Method != http.MethodHead && !strings.HasSuffix(asset, ".m3u8") {
		localBase := ""
		if r.TLS == nil {
			if local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
				if _, port, err := net.SplitHostPort(local.String()); err == nil && port != "" {
					localBase = "http://127.0.0.1:" + port
				}
			}
		} else if a.httpPort > 0 {
			localBase = "http://127.0.0.1:" + strconv.Itoa(a.httpPort)
		}
		if localBase != "" {
			hid, srcMode, body, digest, fo, handled := a.rooms.ServeCompatSegmentViaHelper(r.Context(), token, r.PathValue("id"), r.PathValue("gen"), asset, localBase)
			if handled {
				if srcMode == "" {
					srcMode = "helper-peer"
				}
				w.Header().Set("Content-Type", "video/mp4")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("X-VibeSync-Source", srcMode)
				w.Header().Set("X-VibeSync-Helper", hid)
				if digest != "" {
					w.Header().Set("X-VibeSync-SHA256", digest)
				}
				if fo {
					w.Header().Set("X-VibeSync-Failover", "1")
				}
				http.ServeContent(&movieWriter{ResponseWriter: w, request: r}, r, asset, time.Time{}, bytes.NewReader(body))
				return
			}
			if fo {
				w.Header().Set("X-VibeSync-Failover", "1")
			}
		}
	}
	handle, err := a.rooms.AcquireCompatAsset(token, r.PathValue("id"), r.PathValue("gen"), asset)
	if err != nil {
		writeCompatErr(w, err)
		return
	}
	defer handle.Close()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-VibeSync-Source", "direct-host")
	http.ServeContent(&movieWriter{ResponseWriter: w, request: r}, r, asset, time.Time{}, handle.File)
}

func writeCompatErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, room.ErrDenied), errors.Is(err, compat.ErrForbidden):
		http.Error(w, "Movie unavailable", 403)
	case errors.Is(err, compat.ErrInvalid):
		http.Error(w, "Invalid media request", 400)
	case errors.Is(err, compat.ErrNotReady), errors.Is(err, compat.ErrLowDisk):
		w.Header().Set("Retry-After", "1")
		http.Error(w, err.Error(), 503)
	case errors.Is(err, compat.ErrSuperseded):
		http.Error(w, err.Error(), 409)
	default:
		http.Error(w, "Segment unavailable", 404)
	}
}

func (a api) movieSubtitle(w http.ResponseWriter, r *http.Request) {
	viewer := r.URL.Query().Get("viewer")
	token := owner(r)
	if token == "" && viewer != "" {
		if c, e := r.Cookie("vs_media_" + viewer); e == nil {
			token = c.Value
		}
	}
	if token == "" {
		token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if a.rooms.IsOwner(token) && !room.EqualSecret(owner(r), token) {
		http.Error(w, "Session unavailable", 403)
		return
	}
	file := r.PathValue("file")
	if !strings.HasSuffix(file, ".vtt") {
		http.Error(w, "Invalid subtitle request", 400)
		return
	}
	idx, err := strconv.Atoi(strings.TrimSuffix(file, ".vtt"))
	if err != nil || idx < 0 || idx >= 16 {
		http.Error(w, "Invalid subtitle request", 400)
		return
	}
	if !a.limits.acquire(endpoint(r.RemoteAddr)) {
		http.Error(w, "Too many streams", 429)
		return
	}
	defer a.limits.release(endpoint(r.RemoteAddr))
	data, err := a.rooms.OpenSubtitle(r.Context(), token, r.PathValue("id"), idx)
	if err != nil {
		switch err.Error() {
		case "Session unavailable.":
			http.Error(w, "Subtitle unavailable", 403)
		case "Subtitle track exceeds size limit.":
			http.Error(w, "Subtitle track too large", 413)
		default:
			http.Error(w, "Subtitle unavailable", 404)
		}
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	_, _ = (&movieWriter{ResponseWriter: w, request: r}).Write(data)
}

// Refresh a bounded write deadline at most once per second for large streams;
// movies must not inherit the ordinary API's 15-second total response deadline,
// and throttling avoids tens of thousands of SetWriteDeadline syscalls per GiB.
type movieWriter struct {
	http.ResponseWriter
	request     *http.Request
	lastRefresh time.Time
}

func (w *movieWriter) Write(p []byte) (int, error) {
	if err := w.request.Context().Err(); err != nil {
		return 0, err
	}
	if w.lastRefresh.IsZero() || time.Since(w.lastRefresh) >= time.Second {
		_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(15 * time.Second))
		w.lastRefresh = time.Now()
	}
	return w.ResponseWriter.Write(p)
}
