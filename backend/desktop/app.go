package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/discovery"
	"vibesync/internal/room"
	"vibesync/internal/updater"
	"vibesync/internal/version"
)

// Desktop owns only this app's guest connection. The remote room service remains
// the sole authority for admission, identity and permissions.
type Desktop struct {
	picker            sync.Mutex
	mu                sync.Mutex
	bootstrap, secret string
	target, token     string
	client            *http.Client
	fullscreen        func()
	isFullscreen      func() bool
	exitFullscreen    func()
	openMovie         func(string) error
	openLogs          func(string) error
	openCache         func(string) error
	openBrowser       func(string) error
	secureAddrs       func() []string
	localPort         int
	updater           *updater.Service
	consent           *ConsentStore
	helperRT          *desktopHelperRuntime
	rooms             *room.Store
	requestQuit       func()
	slots             chan struct{}
}

// LocalHTTPPort exposes the local plain-HTTP LAN listener port to server.NewSecure
// so HTTPS browser requests can stay same-origin HTTPS while proxying private LAN helpers.
func (d *Desktop) LocalHTTPPort() int { return d.localPort }

// SystemAConsentAllowed reports whether this Windows desktop launch has satisfied
// the mandatory one-time System A agreement (installed registry or portable consent file).
func (d *Desktop) SystemAConsentAllowed() bool {
	return d.consent == nil || d.consent.HasAccepted()
}

func (d *Desktop) UpdateStatus() updater.UpdateStatus {
	if d.updater == nil {
		return updater.UpdateStatus{
			State:        updater.StateUnconfigured,
			Installed:    version.Current(),
			Source:       updater.SourceNone,
			Error:        updater.ErrNoTrustAnchor.Error(),
			RoomGateNote: "Mandatory same-version room blocking is disabled during Phase 1 (metadata & verification only).",
		}
	}
	return d.updater.Status()
}

func (d *Desktop) CheckUpdates(ctx context.Context) updater.UpdateStatus {
	if d.updater == nil {
		return d.UpdateStatus()
	}
	return d.updater.CheckNow(ctx)
}

func (d *Desktop) StageUpdate(ctx context.Context) (updater.UpdateStatus, error) {
	if d.updater == nil {
		return d.UpdateStatus(), updater.ErrNoTrustAnchor
	}
	return d.updater.StageUpdate(ctx)
}

func (d *Desktop) CancelUpdateStage() updater.UpdateStatus {
	if d.updater == nil {
		return d.UpdateStatus()
	}
	return d.updater.CancelStage()
}

func (d *Desktop) InstallUpdate(ctx context.Context, confirmShutdown bool) (updater.UpdateStatus, error) {
	if d.updater == nil {
		return d.UpdateStatus(), updater.ErrInstallDisabled
	}
	return d.updater.PrepareAndLaunchInstall(ctx, confirmShutdown)
}

func (d *Desktop) IssuePeerSession() string {
	if d.updater == nil {
		return ""
	}
	return d.updater.IssuePeerSession()
}
func (d *Desktop) IssuePeerSessionForIP(boundIP netip.Addr) string {
	if d.updater == nil {
		return ""
	}
	return d.updater.IssuePeerSessionForIP(boundIP)
}
func (d *Desktop) ValidPeerToken(token string) bool {
	return d.updater != nil && d.updater.ValidPeerToken(token)
}
func (d *Desktop) ValidPeerTokenForIP(token string, callerIP netip.Addr) bool {
	return d.updater != nil && d.updater.ValidPeerTokenForIP(token, callerIP)
}
func (d *Desktop) EvaluateHostCreateCompatibility() (updater.RoomCompatibility, *updater.UpdateOffer) {
	if d.updater == nil {
		return updater.RoomCompatibility{Compatible: true, RequiredVersion: version.Current().AppVersion}, nil
	}
	return d.updater.EvaluateHostCreateCompatibility()
}
func (d *Desktop) RequestPair(remoteIP netip.Addr, peerName, appVersion, platform, arch string) (updater.PairRequestReply, error) {
	if d.updater == nil {
		return updater.PairRequestReply{}, updater.ErrInstallDisabled
	}
	return d.updater.RequestPair(remoteIP, peerName, appVersion, platform, arch)
}
func (d *Desktop) PendingPairRequests() []updater.PairRequestView {
	if d.updater == nil {
		return nil
	}
	return d.updater.PendingPairRequests()
}
func (d *Desktop) DecidePairRequest(pairID string, approve bool) (updater.PairRequestView, error) {
	if d.updater == nil {
		return updater.PairRequestView{}, updater.ErrInstallDisabled
	}
	return d.updater.DecidePairRequest(pairID, approve)
}
func (d *Desktop) CheckPairStatus(remoteIP netip.Addr, pairID, secret string) (updater.PairStatusReply, error) {
	if d.updater == nil {
		return updater.PairStatusReply{}, updater.ErrInstallDisabled
	}
	return d.updater.CheckPairStatus(remoteIP, pairID, secret)
}
func (d *Desktop) PeerAdvertisement() updater.PeerAdvertisement {
	if d.updater == nil {
		return updater.PeerAdvertisement{}
	}
	return d.updater.PeerAdvertisement()
}
func (d *Desktop) OpenPackageForPeer(packageID string) (*os.File, updater.CachedPackage, func(), error) {
	if d.updater == nil {
		return nil, updater.CachedPackage{}, nil, updater.ErrPackageNotFound
	}
	return d.updater.OpenPackageForPeer(packageID)
}
func (d *Desktop) LANRateLimit() int64 {
	if d.updater == nil {
		return updater.DefaultLANRateBytes
	}
	return d.updater.LANRateLimit()
}
func (d *Desktop) EvaluateJoinCompatibility(req updater.JoinClientInfo) (updater.RoomCompatibility, *updater.UpdateOffer) {
	if d.updater == nil {
		return updater.RoomCompatibility{Compatible: true, RequiredVersion: version.Current().AppVersion}, nil
	}
	return d.updater.EvaluateJoinCompatibility(req)
}

func randomSecret() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func newDesktop() *Desktop {
	return &Desktop{bootstrap: randomSecret(), secret: randomSecret(), slots: make(chan struct{}, 16), client: &http.Client{
		Timeout: 4 * time.Second, Transport: &http.Transport{Proxy: nil, ResponseHeaderTimeout: 4 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Host redirects are not allowed.") },
	}}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func problem(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func loopback(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	host, port, e := net.SplitHostPort(r.Host)
	if err != nil || e != nil || !peer.Addr().Unmap().IsLoopback() || (host != "localhost" && host != "127.0.0.1") {
		return false
	}
	if local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if dest, derr := netip.ParseAddrPort(local.String()); derr == nil {
			return port == strconv.Itoa(int(dest.Port()))
		}
	}
	return true
}
func sameOriginRead(r *http.Request) bool {
	if origins := r.Header.Values("Origin"); len(origins) > 0 {
		if len(origins) != 1 || origins[0] != "http://"+r.Host {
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
func (d *Desktop) allowed(r *http.Request) bool {
	c, err := r.Cookie("vs_desktop")
	return loopback(r) && err == nil && room.EqualSecret(c.Value, d.secret) &&
		len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == "http://"+r.Host &&
		sameOriginRead(r)
}

const helpGuidePath = "/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf"

func (d *Desktop) validateBrowserURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 {
		return "", errors.New("Invalid room URL.")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.Opaque != "" || u.ForceQuery || u.RawQuery != "" {
		return "", errors.New("Only clean local VibeSync URLs without query secrets can be opened.")
	}
	if u.Path == helpGuidePath {
		if u.Fragment != "" {
			return "", errors.New("Invalid help guide URL.")
		}
	} else if u.Path == "" || u.Path == "/" {
		if u.Fragment != "" {
			if !strings.HasPrefix(u.Fragment, "join=") {
				return "", errors.New("Invalid invite link fragment.")
			}
			code := strings.TrimPrefix(u.Fragment, "join=")
			if len(code) != 8 || strings.Trim(code, "ABCDEFGHJKLMNPQRSTUVWXYZ23456789") != "" {
				return "", errors.New("Invalid room code in invite link.")
			}
		}
	} else {
		return "", errors.New("Only clean local VibeSync room URLs or the built-in setup guide can be opened.")
	}
	origin := u.Scheme + "://" + u.Host
	switch u.Scheme {
	case "https":
		if d.secureAddrs != nil {
			for _, allowed := range d.secureAddrs() {
				if strings.EqualFold(origin, allowed) {
					return u.String(), nil
				}
			}
		}
		return "", errors.New("HTTPS URL does not match the verified Secure Guest Access origin.")
	case "http":
		host, portStr, herr := net.SplitHostPort(u.Host)
		if herr != nil {
			return "", errors.New("Invalid local address.")
		}
		port, perr := strconv.Atoi(portStr)
		if perr != nil || port < 1 || port > 65535 {
			return "", errors.New("Invalid local port.")
		}
		if port == d.localPort {
			if host == "localhost" || host == "127.0.0.1" {
				return u.String(), nil
			}
			if ip, ierr := netip.ParseAddr(host); ierr == nil && ip.Is4() && (ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
				return u.String(), nil
			}
		}
		d.mu.Lock()
		target := d.target
		d.mu.Unlock()
		if target != "" && u.Host == target {
			return u.String(), nil
		}
		return "", errors.New("URL does not match this VibeSync room address.")
	default:
		return "", errors.New("Unsupported URL scheme.")
	}
}

func (d *Desktop) VerifiedDesktop(r *http.Request) bool { return d.allowed(r) }

func (d *Desktop) VerifiedDesktopRead(r *http.Request) bool {
	c, err := r.Cookie("vs_desktop")
	return loopback(r) && sameOriginRead(r) && err == nil && room.EqualSecret(c.Value, d.secret)
}

func (d *Desktop) web(assets http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/desktop/start/") {
			d.mu.Lock()
			ok := r.Method == "GET" && loopback(r) && room.EqualSecret(strings.TrimPrefix(r.URL.Path, "/desktop/start/"), d.bootstrap)
			if ok {
				d.bootstrap = ""
			}
			d.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "vs_desktop", Value: d.secret, Path: "/api", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/?desktop=1", http.StatusSeeOther)
			return
		}
		assets.ServeHTTP(w, r)
	})
}

func address(input string) (string, error) {
	input = strings.TrimSpace(input)
	if !strings.Contains(input, "://") {
		input = "http://" + input
	}
	u, err := url.Parse(input)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" ||
		(u.Path != "" && u.Path != "/") {
		return "", errors.New("Enter a LAN IPv4 address and port, such as 192.168.1.5:8787.")
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.Is4() || (!ip.IsPrivate() && !ip.IsLinkLocalUnicast()) {
		return "", errors.New("Use the host's private LAN IPv4 address. Public addresses and hostnames are not supported.")
	}
	port := u.Port()
	if port == "" {
		port = "8787"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("Invalid LAN port.")
	}
	return net.JoinHostPort(ip.String(), port), nil
}

func (d *Desktop) remote(ctx context.Context, target, route string, body any) (int, []byte, error) {
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+target+"/api/"+route, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Origin", "http://"+target)
	req.Header.Set("Content-Type", "application/json")
	// Never forward desktop/owner cookies, browser headers or proxy credentials.
	res, err := d.client.Do(req)
	if err != nil {
		return 0, nil, errors.New("Cannot reach that room. Check the LAN address, port and host firewall.")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || len(data) > 4096 || !json.Valid(data) && res.StatusCode != 204 {
		return 0, nil, errors.New("Invalid room response.")
	}
	return res.StatusCode, data, nil
}

func (d *Desktop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/desktop/movie/") && (r.Method == "GET" || r.Method == "HEAD") {
		d.movie(w, r)
		return
	}
	if (r.URL.Path == "/api/desktop/update/status" || r.URL.Path == "/api/desktop/update/pair/pending" || r.URL.Path == "/api/desktop/consent/status" || r.URL.Path == "/api/desktop/helper/status") && r.Method == "GET" {
		c, e := r.Cookie("vs_desktop")
		if !loopback(r) || !sameOriginRead(r) || e != nil || !room.EqualSecret(c.Value, d.secret) {
			problem(w, 403, "Desktop session unavailable.")
			return
		}
		if r.URL.Path == "/api/desktop/helper/status" {
			d.writeDesktopHelperStatus(w)
			return
		}
		if r.URL.Path == "/api/desktop/consent/status" {
			if d.consent == nil {
				st := baseConsentStatus()
				st.Accepted = true
				writeJSON(w, http.StatusOK, st)
				return
			}
			writeJSON(w, http.StatusOK, d.consent.Status())
			return
		}
		if r.URL.Path == "/api/desktop/update/pair/pending" {
			writeJSON(w, http.StatusOK, map[string]any{"requests": d.PendingPairRequests()})
			return
		}
		writeJSON(w, http.StatusOK, d.UpdateStatus())
		return
	}
	if !d.allowed(r) {
		problem(w, 403, "Desktop session unavailable.")
		return
	}
	route := strings.TrimPrefix(r.URL.Path, "/api/desktop/")
	if route == "consent/accept" && r.Method == "POST" {
		var body struct {
			Accepted bool `json:"accepted"`
			Version  int  `json:"version"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || dec.Decode(new(any)) != io.EOF {
			problem(w, http.StatusBadRequest, "Invalid request.")
			return
		}
		if d.consent == nil {
			st := baseConsentStatus()
			st.Accepted = true
			writeJSON(w, http.StatusOK, st)
			return
		}
		st, err := d.consent.Accept(body.Accepted, body.Version)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "status": st})
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	if route == "consent/decline" && r.Method == "POST" {
		st := baseConsentStatus()
		writeJSON(w, http.StatusOK, map[string]any{"declined": true, "browserNote": st.BrowserNote})
		if d.requestQuit != nil {
			quit := d.requestQuit
			go quit()
		}
		return
	}
	if route == "update/check" && r.Method == "POST" {
		writeJSON(w, http.StatusOK, d.CheckUpdates(r.Context()))
		return
	}
	if route == "update/stage" && r.Method == "POST" {
		st, err := d.StageUpdate(r.Context())
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, updater.ErrNoTrustAnchor) || errors.Is(err, updater.ErrHelperMissing) {
				code = http.StatusNotImplemented
			}
			writeJSON(w, code, map[string]any{"error": err.Error(), "status": st})
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	if route == "update/cancel" && r.Method == "POST" {
		writeJSON(w, http.StatusOK, d.CancelUpdateStage())
		return
	}
	if route == "update/install" && r.Method == "POST" {
		var body struct {
			ConfirmShutdown bool `json:"confirmShutdown"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			problem(w, http.StatusBadRequest, "Invalid request.")
			return
		}
		st, err := d.InstallUpdate(r.Context(), body.ConfirmShutdown)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, updater.ErrActiveRoom) {
				code = http.StatusConflict
			} else if errors.Is(err, updater.ErrNoTrustAnchor) || errors.Is(err, updater.ErrHelperMissing) || errors.Is(err, updater.ErrInstallDisabled) {
				code = http.StatusNotImplemented
			}
			writeJSON(w, code, map[string]any{"error": err.Error(), "status": st})
			return
		}
		writeJSON(w, http.StatusAccepted, st)
		return
	}
	if route == "update/pair/pending" && r.Method == "GET" {
		writeJSON(w, http.StatusOK, map[string]any{"requests": d.PendingPairRequests()})
		return
	}
	if route == "update/pair/decide" && r.Method == "POST" {
		var body struct {
			PairID  string `json:"pairId"`
			Approve bool   `json:"approve"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			problem(w, http.StatusBadRequest, "Invalid request.")
			return
		}
		view, err := d.DecidePairRequest(body.PairID, body.Approve)
		if err != nil {
			problem(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, view)
		return
	}
	if route == "update/pair/request-remote" && r.Method == "POST" {
		if d.updater == nil {
			problem(w, http.StatusNotImplemented, updater.ErrNoTrustAnchor.Error())
			return
		}
		var body struct {
			Address  string `json:"address"`
			PeerName string `json:"peerName"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			problem(w, http.StatusBadRequest, "Invalid request.")
			return
		}
		peerBase, err := updater.ValidateLANAddress(body.Address, false)
		if err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
		reply, err := d.updater.RequestRemotePair(r.Context(), peerBase, body.PeerName)
		if err != nil {
			problem(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, reply)
		return
	}
	if route == "update/pair/poll-remote" && r.Method == "POST" {
		if d.updater == nil {
			problem(w, http.StatusNotImplemented, updater.ErrNoTrustAnchor.Error())
			return
		}
		var body struct {
			Address       string `json:"address"`
			PairID        string `json:"pairId"`
			RequestSecret string `json:"requestSecret"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			problem(w, http.StatusBadRequest, "Invalid request.")
			return
		}
		peerBase, err := updater.ValidateLANAddress(body.Address, false)
		if err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
		reply, err := d.updater.PollRemotePair(r.Context(), peerBase, body.PairID, body.RequestSecret)
		if err != nil {
			code := http.StatusForbidden
			if errors.Is(err, updater.ErrPairNotFound) {
				code = http.StatusNotFound
			}
			problem(w, code, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, reply)
		return
	}
	if route == "update/discover-lan" && r.Method == "POST" {
		addrs := discovery.FindUpdatePeers(r.Context())
		out := make([]updater.LANPeerSummary, 0, len(addrs))
		for _, addr := range addrs {
			summary := updater.LANPeerSummary{Address: addr}
			if d.updater != nil {
				mctx, mcancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
				adv, _, merr := d.updater.FetchAndVerifyPeerManifest(mctx, "http://"+addr)
				mcancel()
				if merr != nil {
					summary.Error = merr.Error()
				} else {
					summary.PeerName = adv.PeerName
					summary.AppVersion = adv.AppVersion
					summary.PolicySequence = adv.PolicySequence
					summary.PackageID = adv.PackageID
					summary.CachedVersion = adv.CachedVersion
					summary.PackageSizeBytes = adv.PackageSizeBytes
					summary.Verified = true
					summary.Available = adv.HasCachedAsset
				}
			}
			out = append(out, summary)
		}
		writeJSON(w, http.StatusOK, map[string]any{"peers": out})
		return
	}
	if route == "update/stage-lan" && r.Method == "POST" {
		if d.updater == nil {
			problem(w, http.StatusNotImplemented, updater.ErrNoTrustAnchor.Error())
			return
		}
		var body struct {
			Address   string `json:"address"`
			Code      string `json:"code"`
			PeerToken string `json:"peerToken"`
			PeerName  string `json:"peerName"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			problem(w, http.StatusBadRequest, "Invalid request.")
			return
		}
		peerBase, err := updater.ValidateLANAddress(body.Address, false)
		if err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
		tok := strings.TrimSpace(body.PeerToken)
		if tok == "" {
			tok, err = d.updater.RequestPeerSession(r.Context(), peerBase, body.Code)
			if err != nil {
				problem(w, http.StatusForbidden, err.Error())
				return
			}
		}
		st, err := d.updater.StageFromLANPeer(r.Context(), peerBase, tok, body.PeerName)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "status": st})
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	if route == "open-logs" && r.Method == "POST" {
		c, e := r.Cookie("vs_owner")
		if e != nil || d.openLogs == nil {
			problem(w, 403, "Host session required.")
			return
		}
		if e = d.openLogs(c.Value); e != nil {
			problem(w, 403, e.Error())
			return
		}
		w.WriteHeader(204)
		return
	}
	if route == "open-cache" && r.Method == "POST" {
		c, e := r.Cookie("vs_owner")
		if e != nil || d.openCache == nil {
			problem(w, 403, "Host session required.")
			return
		}
		if e = d.openCache(c.Value); e != nil {
			problem(w, 403, e.Error())
			return
		}
		w.WriteHeader(204)
		return
	}
	if route == "open-browser" && r.Method == "POST" {
		if d.openBrowser == nil {
			problem(w, http.StatusNotImplemented, "Browser handoff is unavailable.")
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
			problem(w, http.StatusBadRequest, "Invalid request.")
			return
		}
		targetURL, err := d.validateBrowserURL(body.URL)
		if err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := d.openBrowser(targetURL); err != nil {
			problem(w, http.StatusInternalServerError, "Could not open the browser.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"opened": targetURL})
		return
	}
	if route == "open" && r.Method == "POST" {
		c, e := r.Cookie("vs_owner")
		if e != nil || d.openMovie == nil {
			problem(w, 403, "Host session required.")
			return
		}
		if !d.picker.TryLock() {
			problem(w, 409, "A movie picker is already open.")
			return
		}
		defer d.picker.Unlock()
		// The user may spend minutes browsing. Only this authenticated native
		// dialog request suspends the ordinary API response deadline.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		if e = d.openMovie(c.Value); e != nil {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
			status := 400
			if errors.Is(e, room.ErrDenied) {
				status = 403
			}
			problem(w, status, e.Error())
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
		w.WriteHeader(204)
		return
	}
	if route == "live" && r.Method == "GET" {
		d.live(w, r)
		return
	}
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	var body struct{ Name, Code, Address, Token string }
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		problem(w, 400, "Invalid request.")
		return
	}
	if route == "fullscreen" {
		if d.fullscreen != nil {
			d.fullscreen()
		}
		w.WriteHeader(204)
		return
	}
	if route == "fullscreen-state" {
		writeJSON(w, http.StatusOK, map[string]bool{"fullscreen": d.isFullscreen != nil && d.isFullscreen()})
		return
	}
	if route == "fullscreen-exit" {
		if d.exitFullscreen != nil {
			d.exitFullscreen()
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// Serialize joins so two requests cannot overwrite the active target.
	d.mu.Lock()
	defer d.mu.Unlock()
	switch route {
	case "join":
		if !d.SystemAConsentAllowed() {
			problem(w, http.StatusForbidden, ErrSystemAConsentRequired.Error())
			return
		}
		if d.token != "" {
			problem(w, 409, "Leave the current room before joining another.")
			return
		}
		target := body.Address
		var err error
		body.Code = strings.ToUpper(strings.TrimSpace(body.Code))
		if target == "" {
			target, err = discovery.Find(r.Context(), body.Code)
		} else {
			target, err = address(target)
		}
		if err != nil {
			problem(w, 400, err.Error())
			return
		}
		meta := version.Current()
		joinPayload := map[string]any{
			"name":       body.Name,
			"code":       body.Code,
			"client":     "desktop",
			"appVersion": meta.AppVersion,
			"channel":    meta.Channel,
			"platform":   meta.Platform,
			"arch":       meta.Arch,
		}
		if d.updater != nil {
			if env := d.updater.CachedPolicyEnvelope(); env != nil {
				joinPayload["policy"] = env
			}
		}
		status, data, err := d.remote(r.Context(), target, "join", joinPayload)
		if err != nil {
			problem(w, 502, err.Error())
			return
		}
		if status == http.StatusUpgradeRequired {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write(data)
			return
		}
		if status != 201 {
			problem(w, status, "Host declined the join. Check the room code and name, or wait before retrying.")
			return
		}
		var reply struct{ Token string }
		decodeErr := json.Unmarshal(data, &reply)
		secretBytes, tokenErr := base64.RawURLEncoding.DecodeString(reply.Token)
		if decodeErr != nil || tokenErr != nil || len(secretBytes) != 32 || len(reply.Token) != 43 {
			problem(w, 502, "Invalid room response.")
			return
		}
		d.target, d.token = target, reply.Token
		writeJSON(w, 201, map[string]string{"token": d.token})
	case "leave":
		d.stopParticipantHelper("leave")
		if d.token != "" {
			_, _, _ = d.remote(r.Context(), d.target, "leave", map[string]string{"token": d.token})
		}
		d.target, d.token = "", ""
		w.WriteHeader(204)
	default:
		http.NotFound(w, r)
	}
}

func (d *Desktop) live(w http.ResponseWriter, r *http.Request) {
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	default:
		problem(w, 429, "Too many desktop connections.")
		return
	}
	d.mu.Lock()
	target, token := d.target, d.token
	d.mu.Unlock()
	up := websocket.Upgrader{CheckOrigin: d.allowed, HandshakeTimeout: 5 * time.Second}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	c.SetReadLimit(1024)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hello struct {
		Token string
		Host  bool
	}
	if c.ReadJSON(&hello) != nil || hello.Host || !room.EqualSecret(hello.Token, token) {
		c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_ = c.WriteJSON(map[string]string{"status": "expired"})
		return
	}
	dialer := websocket.Dialer{HandshakeTimeout: 4 * time.Second, Proxy: nil}
	upstream, res, err := dialer.DialContext(r.Context(), "ws://"+target+"/api/live", http.Header{"Origin": {"http://" + target}})
	if res != nil && res.Body != nil {
		res.Body.Close()
	}
	if err != nil {
		return
	}
	defer upstream.Close()
	defer d.stopParticipantHelper("ws-closed")
	upstream.SetReadLimit(1024 * 1024)
	upstream.SetPingHandler(func(data string) error {
		upstream.SetReadDeadline(time.Now().Add(60 * time.Second))
		return upstream.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(5*time.Second))
	})
	upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if upstream.WriteJSON(map[string]string{"token": token, "transport": "desktop"}) != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.SetReadLimit(16384)
		c.SetReadDeadline(time.Time{})
		defer upstream.Close()
		for {
			kind, raw, err := c.ReadMessage()
			if err != nil || kind != websocket.TextMessage {
				return
			}
			var command struct {
				RequestID string          `json:"requestId,omitempty"`
				Action    string          `json:"action"`
				MovieID   string          `json:"movieId,omitempty"`
				Position  *float64        `json:"position,omitempty"`
				ID        string          `json:"id,omitempty"`
				Allowed   *bool           `json:"allowed,omitempty"`
				Text      string          `json:"text,omitempty"`
				Active    *bool           `json:"active,omitempty"`
				To        string          `json:"to,omitempty"`
				Kind      string          `json:"kind,omitempty"`
				Role      string          `json:"role,omitempty"`
				TaskID    string          `json:"taskId,omitempty"`
				Accept    *bool           `json:"accept,omitempty"`
				Data      json.RawMessage `json:"data,omitempty"`
			}
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if dec.Decode(&command) != nil || dec.Decode(new(any)) != io.EOF {
				continue
			}
			switch command.Action {
			case "play", "pause", "toggle", "seek", "skip", "playback-error", "clock":
				fwd := room.PlaybackCommand{
					RequestID: command.RequestID,
					Action:    command.Action,
					MovieID:   command.MovieID,
					Position:  command.Position,
				}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			case "chat-send":
				// Never forward host-only chat permission actions or client identity fields.
				fwd := struct {
					Action    string `json:"action"`
					Text      string `json:"text"`
					RequestID string `json:"requestId,omitempty"`
				}{Action: "chat-send", Text: command.Text, RequestID: command.RequestID}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			case "voice-state":
				if command.Active == nil {
					continue
				}
				fwd := struct {
					Action    string `json:"action"`
					Active    *bool  `json:"active"`
					RequestID string `json:"requestId,omitempty"`
				}{Action: "voice-state", Active: command.Active, RequestID: command.RequestID}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			case "voice-signal":
				// Never forward host-only voice permission actions or client-supplied sender identity.
				fwd := struct {
					Action    string          `json:"action"`
					To        string          `json:"to"`
					Kind      string          `json:"kind"`
					Role      string          `json:"role,omitempty"`
					Data      json.RawMessage `json:"data,omitempty"`
					RequestID string          `json:"requestId,omitempty"`
				}{Action: "voice-signal", To: command.To, Kind: command.Kind, Role: command.Role, Data: command.Data, RequestID: command.RequestID}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			case "camera-state":
				if command.Active == nil {
					continue
				}
				fwd := struct {
					Action    string `json:"action"`
					Active    *bool  `json:"active"`
					RequestID string `json:"requestId,omitempty"`
				}{Action: "camera-state", Active: command.Active, RequestID: command.RequestID}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			case "systemb-respond":
				// Native Windows participants explicitly Accept/Reject their own System B tasks (FR-048, FR-053).
				// Never forward host-only systemb-propose/cancel/distribute/adjust or client-supplied helperId.
				if command.TaskID == "" || command.Accept == nil {
					continue
				}
				fwd := struct {
					Action    string `json:"action"`
					TaskID    string `json:"taskId"`
					Accept    *bool  `json:"accept"`
					RequestID string `json:"requestId,omitempty"`
				}{Action: "systemb-respond", TaskID: command.TaskID, Accept: command.Accept, RequestID: command.RequestID}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			case "systemb-withdraw":
				if command.TaskID == "" {
					continue
				}
				fwd := struct {
					Action    string `json:"action"`
					TaskID    string `json:"taskId"`
					RequestID string `json:"requestId,omitempty"`
				}{Action: "systemb-withdraw", TaskID: command.TaskID, RequestID: command.RequestID}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			case "camera-signal":
				// Never forward host-only camera permission actions or client-supplied sender identity.
				fwd := struct {
					Action    string          `json:"action"`
					To        string          `json:"to"`
					Kind      string          `json:"kind"`
					Role      string          `json:"role,omitempty"`
					Data      json.RawMessage `json:"data,omitempty"`
					RequestID string          `json:"requestId,omitempty"`
				}{Action: "camera-signal", To: command.To, Kind: command.Kind, Role: command.Role, Data: command.Data, RequestID: command.RequestID}
				upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if upstream.WriteJSON(fwd) != nil {
					return
				}
			}
		}
	}()
	// The upstream host's ping/pong heartbeat detects LAN failure. The read loop
	// responds to pings; the upstream room authorizes every playback command.
	for {
		upstream.SetReadDeadline(time.Now().Add(60 * time.Second))
		kind, data, err := upstream.ReadMessage()
		if err != nil {
			return
		}
		var status struct{ Status string }
		if kind != websocket.TextMessage || json.Unmarshal(data, &status) != nil {
			return
		}
		d.onRoomSnapshotForHelper(target, token, data)
		terminal := status.Status == "expired" || status.Status == "ended" || status.Status == "rejected" || status.Status == "kicked"
		c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if c.WriteMessage(kind, data) != nil {
			return
		}
		if terminal {
			d.stopParticipantHelper("terminal-" + status.Status)
			d.mu.Lock()
			if d.token == token {
				d.token, d.target = "", ""
			}
			d.mu.Unlock()
			return
		}
		select {
		case <-done:
			return
		default:
		}
	}
}
