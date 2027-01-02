// Package server adapts the room service to same-origin LAN browsers.
package server

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"time"

	"vibesync/internal/compat"
	"vibesync/internal/helper"
	"vibesync/internal/room"
	"vibesync/internal/secure"
	"vibesync/internal/updater"
)

const cookieName = "vs_owner"

type api struct {
	rooms           *room.Store
	addresses       []string
	limits          *limits
	desktopVerified func(*http.Request) bool
	desktopRead     func(*http.Request) bool
	consentAllowed  func() bool
	httpPort        int
	updater         UpdaterProvider
	secure          *secure.Manager
}

func New(rooms *room.Store, web http.Handler, addresses []string, desktop ...http.Handler) http.Handler {
	return NewSecure(rooms, web, addresses, nil, desktop...)
}

func NewSecure(rooms *room.Store, web http.Handler, addresses []string, secureMgr *secure.Manager, desktop ...http.Handler) http.Handler {
	a := api{rooms: rooms, addresses: addresses, limits: &limits{}, secure: secureMgr}
	if len(desktop) > 0 {
		if verifier, ok := desktop[0].(interface{ VerifiedDesktop(*http.Request) bool }); ok {
			a.desktopVerified = verifier.VerifiedDesktop
		}
		if reader, ok := desktop[0].(interface{ VerifiedDesktopRead(*http.Request) bool }); ok {
			a.desktopRead = reader.VerifiedDesktopRead
		}
		if consent, ok := desktop[0].(interface{ SystemAConsentAllowed() bool }); ok {
			a.consentAllowed = consent.SystemAConsentAllowed
		}
		if hp, ok := desktop[0].(interface{ LocalHTTPPort() int }); ok {
			a.httpPort = hp.LocalHTTPPort()
		}
		if up, ok := desktop[0].(UpdaterProvider); ok {
			a.updater = up
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/media-session", a.mediaSession)
	mux.HandleFunc("GET /api/movie/{id}/route/{gen}/{asset}", a.movieRoute)
	mux.HandleFunc("GET /api/movie/{id}/compat/{gen}/{asset}", a.movieCompat)
	mux.HandleFunc("GET /api/movie/{id}/subtitle/{file}", a.movieSubtitle)
	mux.HandleFunc("GET /api/movie/{id}", a.movie)
	mux.HandleFunc("POST /api/host", a.host)
	mux.HandleFunc("POST /api/create", a.create)
	mux.HandleFunc("POST /api/admin", a.admin)
	mux.HandleFunc("POST /api/logs", func(w http.ResponseWriter, r *http.Request) {
		if !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		respond(w, 200, map[string]string{"path": a.rooms.Logger.Path()})
	})
	mux.HandleFunc("GET /api/cache", func(w http.ResponseWriter, r *http.Request) {
		if !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		respond(w, 200, a.rooms.Compat.Stats())
	})
	mux.HandleFunc("GET /api/helper/catalog", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r) || !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		cat, err := a.rooms.SnapshotSegmentCatalog(owner(r))
		if err != nil {
			fail(w, 403, err)
			return
		}
		respond(w, 200, cat)
	})
	mux.HandleFunc("GET /api/helper/status", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r) || !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		st, err := a.rooms.HelperStatus(owner(r))
		if err != nil {
			fail(w, 403, err)
			return
		}
		respond(w, 200, st)
	})
	mux.HandleFunc("GET /api/helper/systemb", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r) || !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		st, err := a.rooms.SystemBStatus(owner(r))
		if err != nil {
			fail(w, 403, err)
			return
		}
		respond(w, 200, st)
	})
	mux.HandleFunc("POST /api/helper/token", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r) || !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		var body struct {
			HelperID string `json:"helperId"`
			Asset    string `json:"asset"`
			TTLSec   int    `json:"ttlSec,omitempty"`
		}
		if !decode(w, r, &body) {
			return
		}
		ttl := time.Duration(body.TTLSec) * time.Second
		tok, claims, err := a.rooms.IssueHelperSegmentToken(owner(r), body.HelperID, body.Asset, ttl)
		if err != nil {
			status := 403
			if errors.Is(err, compat.ErrInvalid) {
				status = 400
			} else if errors.Is(err, compat.ErrNotFound) || errors.Is(err, compat.ErrNotReady) {
				status = 404
			}
			fail(w, status, err)
			return
		}
		respond(w, 200, map[string]any{"token": tok, "claims": claims})
	})
	mux.HandleFunc("GET /api/helper/segment/{movieId}/{gen}/{asset}", func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimSpace(r.Header.Get("X-VibeSync-Helper-Token"))
		if tok == "" {
			fail(w, 403, room.ErrDenied)
			return
		}
		h, desc, err := a.rooms.OpenHelperSegment(tok, r.PathValue("movieId"), r.PathValue("gen"), r.PathValue("asset"))
		if err != nil {
			status := 403
			if errors.Is(err, compat.ErrInvalid) {
				status = 400
			} else if errors.Is(err, compat.ErrNotFound) || errors.Is(err, compat.ErrNotReady) {
				status = 404
			}
			fail(w, status, err)
			return
		}
		defer h.Close()
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-VibeSync-SHA256", desc.SHA256)
		http.ServeContent(&movieWriter{ResponseWriter: w, request: r}, r, desc.AssetName, time.Time{}, h.File)
	})
	mux.HandleFunc("POST /api/helper/session/register", func(w http.ResponseWriter, r *http.Request) {
		if !localPrivateLAN(r) || isBrowserFetchRequest(r) {
			fail(w, 403, room.ErrDenied)
			return
		}
		tok := helperMemberToken(r)
		if tok == "" {
			fail(w, 403, room.ErrDenied)
			return
		}
		var req helper.SessionRegisterRequest
		if !decode(w, r, &req) {
			return
		}
		if strings.TrimSpace(req.Endpoint) != "" {
			u, uerr := url.Parse(strings.TrimSpace(req.Endpoint))
			if uerr != nil {
				fail(w, 400, helper.ErrSessionEndpoint)
				return
			}
			epIP, perr := netip.ParseAddr(u.Hostname())
			if perr != nil {
				fail(w, 400, helper.ErrSessionEndpoint)
				return
			}
			epIP = epIP.Unmap()
			remoteIP := endpoint(r.RemoteAddr)
			// Prevent a LAN peer from advertising loopback or another device's IP (peer SSRF guard).
			if !remoteIP.IsLoopback() && epIP != remoteIP {
				fail(w, 400, helper.ErrSessionEndpoint)
				return
			}
		}
		snap, err := a.rooms.RegisterHelperSession(tok, req)
		if err != nil {
			status := 403
			if errors.Is(err, helper.ErrIncompatibleVersion) || errors.Is(err, helper.ErrSessionEndpoint) || errors.Is(err, helper.ErrSessionInvalid) || errors.Is(err, helper.ErrInvalidScope) {
				status = 400
			} else if errors.Is(err, helper.ErrCombinedBudgetExceeded) {
				status = 409
			}
			fail(w, status, err)
			return
		}
		respond(w, 200, snap)
	})
	mux.HandleFunc("POST /api/helper/session/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if !localPrivateLAN(r) || isBrowserFetchRequest(r) {
			fail(w, 403, room.ErrDenied)
			return
		}
		tok := helperMemberToken(r)
		if tok == "" {
			fail(w, 403, room.ErrDenied)
			return
		}
		var tel helper.WorkerTelemetry
		if !decode(w, r, &tel) {
			return
		}
		lane := strings.TrimSpace(r.Header.Get("X-VibeSync-Helper-Lane"))
		if lane == "" {
			lane = strings.TrimSpace(r.URL.Query().Get("lane"))
		}
		snap, sysA, err := a.rooms.HeartbeatHelperSession(tok, lane, tel)
		if err != nil {
			status := 403
			if errors.Is(err, helper.ErrSessionInvalid) {
				status = 400
			} else if errors.Is(err, helper.ErrHelperNotFound) {
				status = 404
			}
			fail(w, status, err)
			return
		}
		respond(w, 200, map[string]any{"session": snap, "systemAEnabled": a.rooms.SystemAEnabled(), "relayAuthorized": sysA})
	})
	mux.HandleFunc("POST /api/helper/session/unregister", func(w http.ResponseWriter, r *http.Request) {
		if !localPrivateLAN(r) || isBrowserFetchRequest(r) {
			fail(w, 403, room.ErrDenied)
			return
		}
		tok := helperMemberToken(r)
		if tok == "" {
			fail(w, 403, room.ErrDenied)
			return
		}
		lane := strings.TrimSpace(r.Header.Get("X-VibeSync-Helper-Lane"))
		if lane == "" {
			lane = strings.TrimSpace(r.URL.Query().Get("lane"))
		}
		if err := a.rooms.UnregisterHelperSession(tok, lane); err != nil {
			fail(w, 403, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/helper/capacity-check", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r) || !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		var in helper.SystemBCapacityInput
		if !decode(w, r, &in) {
			return
		}
		rep, err := a.rooms.EvaluateCapacityForHost(owner(r), in)
		if err != nil {
			fail(w, 403, err)
			return
		}
		respond(w, 200, rep)
	})
	mux.HandleFunc("POST /api/helper/reactivate", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r) || !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		var body struct {
			HelperID string `json:"helperId"`
		}
		if !decode(w, r, &body) {
			return
		}
		rec, err := a.rooms.ReactivateHelper(owner(r), body.HelperID)
		if err != nil {
			status := 403
			if errors.Is(err, helper.ErrHelperNotFound) {
				status = 404
			} else if errors.Is(err, helper.ErrIncompatibleVersion) || errors.Is(err, helper.ErrClientIneligible) {
				status = 400
			}
			fail(w, status, err)
			return
		}
		respond(w, 200, rec)
	})
	mux.HandleFunc("POST /api/cache/limit", func(w http.ResponseWriter, r *http.Request) {
		if !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		var body struct {
			CacheLimitMiB int `json:"cacheLimitMiB"`
		}
		if !decode(w, r, &body) {
			return
		}
		stats, err := a.rooms.Compat.SetCacheLimitMiB(body.CacheLimitMiB)
		if err != nil {
			fail(w, 400, err)
			return
		}
		respond(w, 200, stats)
	})
	mux.HandleFunc("POST /api/cache/clear", func(w http.ResponseWriter, r *http.Request) {
		if !a.rooms.IsOwner(owner(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		respond(w, 200, a.rooms.Compat.ClearUnusedCache())
	})
	mux.HandleFunc("POST /api/join", a.join)
	mux.HandleFunc("POST /api/leave", a.leave)
	mux.HandleFunc("GET /api/live", a.live)
	mux.HandleFunc("GET /api/update/status", a.updateStatus)
	mux.HandleFunc("POST /api/update/check", a.updateCheck)
	mux.HandleFunc("POST /api/update/stage", a.updateStage)
	mux.HandleFunc("POST /api/update/cancel", a.updateCancel)
	mux.HandleFunc("POST /api/update/install", a.updateInstall)
	mux.HandleFunc("POST /api/update/peer/session", a.updatePeerSession)
	mux.HandleFunc("GET /api/update/peer/manifest", a.updatePeerManifest)
	mux.HandleFunc("GET /api/update/peer/advert", a.updatePeerAdvert)
	mux.HandleFunc("GET /api/update/peer/package/{pkgId}", a.updatePeerPackage)
	mux.HandleFunc("HEAD /api/update/peer/package/{pkgId}", a.updatePeerPackage)
	mux.HandleFunc("POST /api/update/pair/request", a.updatePairRequest)
	mux.HandleFunc("GET /api/update/pair/status", a.updatePairStatus)
	mux.HandleFunc("GET /api/update/pair/pending", a.updatePairPending)
	mux.HandleFunc("POST /api/update/pair/decide", a.updatePairDecide)
	mux.HandleFunc("GET /api/secure/status", a.secureStatus)
	mux.HandleFunc("POST /api/secure/config", a.secureConfig)
	mux.HandleFunc("POST /api/secure/toggle", a.secureToggle)
	mux.HandleFunc("POST /api/secure/test", a.secureTest)
	mux.HandleFunc("POST /api/secure/cloudflare/verify", a.secureVerifyCloudflare)
	mux.HandleFunc("POST /api/secure/dns/sync", a.secureSyncDNS)
	mux.HandleFunc("POST /api/secure/provision", a.secureProvision)
	mux.HandleFunc("POST /api/secure/renew", a.secureRenew)
	mux.HandleFunc("POST /api/secure/clear", a.secureClear)
	mux.HandleFunc("POST /api/secure/export-profile", a.secureExportProfile)
	mux.HandleFunc("POST /api/secure/import-profile", a.secureImportProfile)
	mux.HandleFunc("POST /api/secure/export-backup", a.secureExportBackup)
	mux.HandleFunc("POST /api/secure/import-backup", a.secureImportBackup)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]string{"service": "VibeSync", "status": "ok"})
	})
	mux.HandleFunc("GET /api/probe", a.probe)
	if len(desktop) > 0 {
		mux.Handle("/api/desktop/", desktop[0])
	}
	mux.Handle("/api/", http.NotFoundHandler())
	const helpGuidePath = "/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf"
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == helpGuidePath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `inline; filename="VibeSync_Domain_HTTPS_Setup_Guide.pdf"`)
		}
		web.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !a.localRequest(r) || (r.TLS != nil && !isGuestHTTPSPath(r.URL.Path)) ||
			(r.Method == "POST" && !strings.HasPrefix(r.URL.Path, "/api/helper/session/") && !sameOrigin(r)) ||
			(r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/api/helper/session/") && !sameOriginRead(r)) ||
			((r.URL.Path == "/api/live" || r.URL.Path == "/api/probe") && (!sameOrigin(r) || !sameOriginRead(r))) ||
			((r.URL.Path == "/api/cache" || strings.HasPrefix(r.URL.Path, "/api/helper/") || strings.HasPrefix(r.URL.Path, "/api/secure/") || strings.HasPrefix(r.URL.Path, "/api/update/") || strings.HasPrefix(r.URL.Path, "/api/movie/") || strings.HasPrefix(r.URL.Path, "/api/desktop/movie/")) && !sameOriginRead(r)) {
			fail(w, 403, room.ErrDenied)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			category, maximum := "api", 120
			if r.URL.Path == "/api/admin" && a.rooms.IsOwner(owner(r)) {
				category = "host-admin"
			} else if r.URL.Path == "/api/join" || r.URL.Path == "/api/create" {
				category, maximum = "entry", 20
			} else if strings.HasPrefix(r.URL.Path, "/api/helper/segment/") {
				category, maximum = "helper-data", 1200
			} else if strings.HasPrefix(r.URL.Path, "/api/helper/session/") {
				category, maximum = "helper-session", 240
			} else if strings.HasPrefix(r.URL.Path, "/api/helper/") {
				category, maximum = "helper-catalog", 60
			} else if strings.HasPrefix(r.URL.Path, "/api/update/pair/request") {
				category, maximum = "pair", 10
			} else if strings.HasPrefix(r.URL.Path, "/api/update/peer/") {
				category, maximum = "peer-update", 180
			} else if strings.HasPrefix(r.URL.Path, "/api/movie/") || strings.HasPrefix(r.URL.Path, "/api/desktop/movie/") {
				// Separate media segment/playlist quota sized from measured 10-viewer shared-IP
				// HLS load (~690 req/min incl. join/seek bursts) with headroom for extra seeks
				// and subtitles, while keeping flood protection and strict entry/api quotas intact.
				category, maximum = "media", 1200
			}
			if !a.limits.allow(endpoint(r.RemoteAddr), category, maximum, time.Now()) {
				w.Header().Set("Retry-After", "60")
				fail(w, 429, errors.New("Too many requests. Wait a minute and try again."))
				return
			}
		}
		wsScheme := "ws://"
		if r.TLS != nil {
			wsScheme = "wss://"
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; connect-src 'self' "+wsScheme+r.Host+"; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		mux.ServeHTTP(w, r)
	})
}

func endpoint(addr string) netip.Addr {
	ap, _ := netip.ParseAddrPort(addr)
	return ap.Addr().Unmap()
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// Restrict guest TLS listeners to guest-safe endpoints only.
// Host ownership, room creation, Secure Guest Access settings, cache controls,
// and desktop proxy routes are never reachable over the HTTPS guest listener.
func isGuestHTTPSPath(path string) bool {
	if !strings.HasPrefix(path, "/api/") {
		return true
	}
	switch path {
	case "/api/health", "/api/probe", "/api/join", "/api/leave", "/api/live", "/api/media-session":
		return true
	}
	return strings.HasPrefix(path, "/api/movie/")
}

// Validate both the TCP endpoints and Host. Never trust forwarding headers.
// Plain HTTP accepts only loopback or private IPv4 literals.
// Guest TLS accepts only the exact configured Secure Guest Access hostname + HTTPS port.
func (a api) localRequest(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	dest, err := netip.ParseAddrPort(local.String())
	if err != nil {
		return false
	}
	ip := dest.Addr().Unmap()
	remote := endpoint(r.RemoteAddr)
	if r.TLS != nil {
		if a.secure == nil || !a.secure.AllowedTLSHost(r.Host, int(dest.Port())) {
			return false
		}
		return remote.IsLoopback() || remote.IsPrivate() || remote.IsLinkLocalUnicast()
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != strconv.Itoa(int(dest.Port())) {
		return false
	}
	if ip.IsLoopback() {
		return remote.IsLoopback() && (host == "localhost" || host == ip.String())
	}
	return ip.Is4() && (ip.IsPrivate() || ip.IsLinkLocalUnicast()) && host == ip.String() &&
		(remote.IsPrivate() || remote.IsLinkLocalUnicast())
}

func sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && origins[0] == requestScheme(r)+"://"+r.Host
}

// sameOriginRead rejects any present cross-origin Origin or non-same-origin
// Sec-Fetch-Site (blocking same-site cross-port localhost pages under RFC 6265bis),
// while preserving browsers and Go clients that omit both headers.
func sameOriginRead(r *http.Request) bool {
	expected := requestScheme(r) + "://" + r.Host
	if origins := r.Header.Values("Origin"); len(origins) > 0 {
		if len(origins) != 1 || origins[0] != expected {
			return false
		}
	}
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) > 0 {
		if len(sites) != 1 || sites[0] != "same-origin" {
			return false
		}
	}
	return true
}

func isLocalHost(r *http.Request) bool {
	if r.TLS != nil {
		return false
	}
	host, _, _ := net.SplitHostPort(r.Host)
	return endpoint(r.RemoteAddr).IsLoopback() && (host == "localhost" || host == "127.0.0.1")
}

// localPrivateLAN restricts native helper session endpoints to non-TLS loopback or private LAN peers.
func localPrivateLAN(r *http.Request) bool {
	if r.TLS != nil {
		return false
	}
	remote := endpoint(r.RemoteAddr)
	return remote.IsLoopback() || (remote.Is4() && (remote.IsPrivate() || remote.IsLinkLocalUnicast()))
}

func helperMemberToken(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get("X-VibeSync-Member-Token")); tok != "" {
		return tok
	}
	return strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
}

func owner(r *http.Request) string {
	if c, err := r.Cookie(cookieName); err == nil && isLocalHost(r) {
		return c.Value
	}
	return ""
}

func setOwner(w http.ResponseWriter, token string) {
	c := http.Cookie{Name: cookieName, Value: token, Path: "/api", HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if token == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, &c)
}

func respond(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, code int, err error) {
	respond(w, code, map[string]string{"error": err.Error()})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if r.Header.Get("Content-Type") != "application/json" || d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, errors.New("Invalid request."))
		return false
	}
	return true
}

func (a api) host(w http.ResponseWriter, r *http.Request) {
	if !isLocalHost(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	active := a.rooms.IsOwner(owner(r))
	info := map[string]any{"active": active}
	if active {
		info["addresses"] = a.addresses
		if a.secure != nil {
			if secAddrs := a.secure.SecureAddresses(); len(secAddrs) > 0 {
				info["secureAddresses"] = secAddrs
			}
		}
	}
	respond(w, 200, info)
}

func (a api) create(w http.ResponseWriter, r *http.Request) {
	if !isLocalHost(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.consentAllowed != nil && !a.consentAllowed() {
		fail(w, 403, errors.New("Accept the System A automatic-movie-helper agreement before using the VibeSync Windows app. You can still watch in a web browser without accepting."))
		return
	}
	var body struct {
		Name     string
		Approval *bool
		Mode     string
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Approval == nil {
		fail(w, 400, room.ErrAction)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode == "" {
		mode = "offline-lan"
	}
	if mode != "offline-lan" && mode != "secure-https" {
		fail(w, 400, room.ErrAction)
		return
	}
	var secAddrs []string
	if mode == "secure-https" {
		if a.secure == nil {
			fail(w, http.StatusConflict, secure.ErrNotConfigured)
			return
		}
		secAddrs = a.secure.SecureAddresses()
		if len(secAddrs) == 0 {
			fail(w, http.StatusConflict, secure.ErrNotReady)
			return
		}
	} else if a.secure != nil {
		secAddrs = a.secure.SecureAddresses()
	}
	if v2, ok := a.updater.(updaterMeshV2); ok {
		compat, offer := v2.EvaluateHostCreateCompatibility()
		if compat.Blocked {
			respond(w, http.StatusUpgradeRequired, map[string]any{
				"error":         compat.Reason,
				"compatibility": compat,
				"updateOffer":   offer,
			})
			return
		}
	}
	token, err := a.rooms.Create(body.Name, *body.Approval)
	if err != nil {
		fail(w, 400, err)
		return
	}
	setOwner(w, token)
	reply := map[string]any{"addresses": a.addresses, "mode": mode}
	if len(secAddrs) > 0 {
		reply["secureAddresses"] = secAddrs
	}
	respond(w, 201, reply)
}

func decodeWithLimit(w http.ResponseWriter, r *http.Request, v any, maxBytes int64) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	d.DisallowUnknownFields()
	if r.Header.Get("Content-Type") != "application/json" || d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, errors.New("Invalid request."))
		return false
	}
	return true
}

func (a api) join(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code           string                        `json:"code"`
		Name           string                        `json:"name"`
		Client         string                        `json:"client,omitempty"`
		AppVersion     string                        `json:"appVersion,omitempty"`
		Channel        string                        `json:"channel,omitempty"`
		Platform       string                        `json:"platform,omitempty"`
		Arch           string                        `json:"arch,omitempty"`
		PolicySequence uint64                        `json:"policySequence,omitempty"`
		Policy         *updater.SignedPolicyEnvelope `json:"policy,omitempty"`
	}
	// Larger limit accommodates an optional signed policy envelope from desktop peers while staying bounded.
	if !decodeWithLimit(w, r, &body, updater.MaxPolicyBytes+4096) {
		return
	}
	// Browser and mobile guests are never blocked by Windows desktop installer versions (SRS AC-138).
	if strings.EqualFold(strings.TrimSpace(body.Client), "desktop") {
		if mesh, ok := a.updater.(updaterMesh); ok && a.rooms.MatchesCode(body.Code) {
			compat, offer := mesh.EvaluateJoinCompatibility(updater.JoinClientInfo{
				Client:         body.Client,
				AppVersion:     body.AppVersion,
				Channel:        body.Channel,
				Platform:       body.Platform,
				Arch:           body.Arch,
				PolicySequence: body.PolicySequence,
				Policy:         body.Policy,
			})
			if compat.Blocked {
				if offer != nil && offer.Available {
					if v2, ok := a.updater.(updaterMeshV2); ok {
						offer.PeerToken = v2.IssuePeerSessionForIP(endpoint(r.RemoteAddr))
					} else {
						offer.PeerToken = mesh.IssuePeerSession()
					}
				}
				respond(w, http.StatusUpgradeRequired, map[string]any{
					"error":         compat.Reason,
					"compatibility": compat,
					"updateOffer":   offer,
				})
				return
			}
		}
	}
	token, err := a.rooms.Join(body.Code, body.Name)
	if err != nil {
		fail(w, 400, err)
		return
	}
	respond(w, 201, map[string]string{"token": token})
}

func (a api) leave(w http.ResponseWriter, r *http.Request) {
	var body struct{ Token string }
	if !decode(w, r, &body) {
		return
	}
	if err := a.rooms.Leave(body.Token); err != nil {
		fail(w, 403, err)
		return
	}
	w.WriteHeader(204)
}

func (a api) admin(w http.ResponseWriter, r *http.Request) {
	var c room.Command
	if !decode(w, r, &c) {
		return
	}
	if err := a.rooms.Admin(owner(r), c); err != nil {
		if err == room.ErrDenied {
			fail(w, 403, err)
		} else {
			fail(w, 400, err)
		}
		return
	}
	if c.Action == "end" {
		setOwner(w, "")
	}
	w.WriteHeader(204)
}

// Offer active private IPv4 links, preferring Wi-Fi over virtual adapters.
// Multiple eligible networks remain selectable by the host.
func Addresses(port int) []string {
	var wifi, other []string
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := prefix.Addr()
			if !ip.Is4() || !ip.IsPrivate() {
				continue
			}
			link := "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(port))
			name := strings.ToLower(iface.Name)
			if strings.Contains(name, "wi-fi") || strings.Contains(name, "wlan") {
				wifi = append(wifi, link)
			} else {
				other = append(other, link)
			}
		}
	}
	return append(wifi, other...)
}

// isBrowserFetchRequest rejects requests carrying browser-managed forbidden headers
// (Origin, Sec-Fetch-Site, Sec-Fetch-Mode) so browser tabs cannot forge native helper
// session registration/heartbeat/unregister calls. Native Go clients never emit them.
func isBrowserFetchRequest(r *http.Request) bool {
	return r.Header.Get("Origin") != "" ||
		r.Header.Get("Sec-Fetch-Site") != "" ||
		r.Header.Get("Sec-Fetch-Mode") != ""
}

func HTTPServer(port int, h http.Handler) *http.Server {
	return &http.Server{Addr: ":" + strconv.Itoa(port), Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
}
