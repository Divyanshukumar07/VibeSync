package main

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"vibesync/internal/room"
)

var desktopCompatPattern = regexp.MustCompile(`^([A-Za-z0-9_-]{16})/compat/(g[1-9]\d{0,11})/(index\.m3u8|video\.m3u8|a[0-7]\.m3u8|(?:init|v-init|a[0-7]-init)(?:-\d{1,6})?\.mp4|(?:seg|v-seg|a[0-7]-seg)-\d{5,7}\.m4s)$`)
var desktopSubtitlePattern = regexp.MustCompile(`^([A-Za-z0-9_-]{16})/subtitle/([0-9]|1[0-5])\.vtt$`)

func (d *Desktop) movie(w http.ResponseWriter, r *http.Request) {
	c, e := r.Cookie("vs_desktop")
	if !loopback(r) || !sameOriginRead(r) || e != nil || !room.EqualSecret(c.Value, d.secret) {
		http.Error(w, "Session unavailable", 403)
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/desktop/movie/")
	var remotePath string
	if len(sub) == 16 && !strings.ContainsAny(sub, "/?.") {
		remotePath = "/api/movie/" + sub
	} else if desktopCompatPattern.MatchString(sub) || desktopSubtitlePattern.MatchString(sub) {
		remotePath = "/api/movie/" + sub
		if audio := r.URL.Query().Get("audio"); audio != "" && strings.HasSuffix(sub, "/index.m3u8") {
			if len(audio) != 2 || audio[0] != 'a' || audio[1] < '0' || audio[1] > '7' {
				http.NotFound(w, r)
				return
			}
			remotePath += "?audio=" + audio
		}
	} else {
		http.NotFound(w, r)
		return
	}
	d.mu.Lock()
	target, token := d.target, d.token
	d.mu.Unlock()
	if token == "" {
		http.Error(w, "Session unavailable", 403)
		return
	}
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	default:
		http.Error(w, "Too many streams", 429)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	idle := time.AfterFunc(15*time.Second, cancel)
	defer idle.Stop()
	req, e := http.NewRequestWithContext(ctx, r.Method, "http://"+target+remotePath, nil)
	if e != nil {
		http.Error(w, "Movie unavailable", 502)
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Range", r.Header.Get("Range"))
	// No total timeout: playback may last hours. Headers and each write are bounded.
	client := *d.client
	client.Timeout = 0
	res, e := client.Do(req)
	if e != nil {
		http.Error(w, "Host unavailable", 502)
		return
	}
	defer res.Body.Close()
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Retry-After", "X-VibeSync-Generation", "X-VibeSync-Window-Start"} {
		if v := res.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(res.StatusCode)
	buffer := make([]byte, 32768)
	for {
		n, err := res.Body.Read(buffer)
		if n > 0 {
			idle.Reset(15 * time.Second)
			d.mu.Lock()
			valid := d.token == token && d.target == target
			d.mu.Unlock()
			if !valid {
				return
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
			if _, e = w.Write(buffer[:n]); e != nil {
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				return
			}
			return
		}
	}
}
