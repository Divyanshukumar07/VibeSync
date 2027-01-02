package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vibesync/internal/helper"
)

var (
	relayMovieRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	relayGenRe   = regexp.MustCompile(`^g([1-9]\d{0,11})$`)
	relayAssetRe = regexp.MustCompile(`^(?:(?:init|v-init|a[0-7]-init)(?:-\d{1,6})?\.mp4|(?:seg|v-seg|a[0-7]-seg)-\d{5,7}\.m4s)$`)
)

type roomSnapshotMeta struct {
	Status         string `json:"status"`
	SystemAEnabled bool   `json:"systemAEnabled"`
	Chat           *struct {
		CanReceive bool `json:"canReceive"`
	} `json:"chat"`
	SystemB *struct {
		SystemBTasks []struct {
			Status             string   `json:"status"`
			Scopes             []string `json:"scopes"`
			AcceptedCommitment struct {
				MaxCPUPercent int   `json:"maxCpuPercent"`
				MaxRAMBytes   int64 `json:"maxRamBytes"`
				MaxUploadMbps int   `json:"maxUploadMbps"`
			} `json:"acceptedCommitment"`
			Commitment struct {
				MaxCPUPercent int   `json:"maxCpuPercent"`
				MaxRAMBytes   int64 `json:"maxRamBytes"`
				MaxUploadMbps int   `json:"maxUploadMbps"`
			} `json:"commitment"`
		} `json:"systemBTasks"`
	} `json:"systemB"`
	Movie *struct {
		ID     string `json:"id"`
		Compat *struct {
			Generation uint64 `json:"generation"`
		} `json:"compat"`
	} `json:"movie"`
}

func acceptedSystemBTask(snap roomSnapshotMeta) (active bool, needsMovie bool, hasChat bool, caps helper.ResourceCaps, scopes []helper.ServiceScope) {
	if snap.SystemB == nil {
		return false, false, false, helper.ResourceCaps{}, nil
	}
	seen := make(map[helper.ServiceScope]bool)
	found := false
	hasRelay := false
	for _, t := range snap.SystemB.SystemBTasks {
		if t.Status != "accepted" {
			continue
		}
		exec := false
		for _, sc := range t.Scopes {
			switch sc {
			case string(helper.ScopeMovieRelay), string(helper.ScopeFullMovieRelay), string(helper.ScopePartialMovieRelay), string(helper.ScopeAudioRelay):
				exec = true
				hasRelay = true
				seen[helper.ServiceScope(sc)] = true
			case string(helper.ScopeChatDelivery):
				exec = true
				hasChat = true
				seen[helper.ServiceScope(sc)] = true
			}
		}
		if !exec {
			continue
		}
		found = true
		c := t.AcceptedCommitment
		if c.MaxCPUPercent <= 0 {
			c = t.Commitment
		}
		if c.MaxCPUPercent > caps.MaxCPUPercent {
			caps.MaxCPUPercent = c.MaxCPUPercent
		}
		if c.MaxRAMBytes > caps.MaxRAMBytes {
			caps.MaxRAMBytes = c.MaxRAMBytes
		}
		if c.MaxUploadMbps > caps.MaxUploadMbps {
			caps.MaxUploadMbps = c.MaxUploadMbps
		}
	}
	if !found {
		return false, false, false, helper.ResourceCaps{}, nil
	}
	scopes = make([]helper.ServiceScope, 0, len(seen))
	for sc := range seen {
		scopes = append(scopes, sc)
	}
	return true, hasRelay && !hasChat, hasChat, caps, scopes
}

// workerLane supervises ONE isolated vibesync-helper.exe process inside its own dedicated
// Windows Job Object, with its own relay listener, auth token, and heartbeat loop.
// System A (laneA) and System B (laneB) NEVER share a process or Job Object, so System A
// can never borrow System B's higher limits and stopping one lane never interrupts the other.
type workerLane struct {
	mu                sync.Mutex
	lane              string
	systemB           bool
	allowChat         atomic.Bool
	workerBinOverride string
	gen               uint64
	starting          bool
	active            bool
	target            string
	token             string
	movieID           string
	relayAuth         string
	relayURL          string
	hostIP            netip.Addr
	worker            *helper.ManagedWorker
	relayLn           net.Listener
	relaySrv          *http.Server
	cancel            context.CancelFunc
	appliedCaps       helper.ResourceCaps
	lastError         string
	client            *http.Client
}

func newWorkerLane(lane string, systemB bool) *workerLane {
	return &workerLane{
		lane:    lane,
		systemB: systemB,
		client: &http.Client{
			Timeout:   4 * time.Second,
			Transport: &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects disabled")
			},
		},
	}
}

func (l *workerLane) status() (running bool, pid int, inJob bool, caps helper.ResourceCaps, lastErr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active && l.worker != nil {
		return true, l.worker.PID(), l.worker.InJobObject(), l.appliedCaps, l.lastError
	}
	return false, 0, false, helper.ResourceCaps{}, l.lastError
}

func (l *workerLane) setLastError(msg string) {
	l.mu.Lock()
	l.lastError = msg
	l.mu.Unlock()
}

func (l *workerLane) isCurrentGen(gen uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gen == gen
}

func (l *workerLane) currentMovieID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.movieID
}

func (l *workerLane) ensure(want bool, target, token, movieID string, caps helper.ResourceCaps, scopes []helper.ServiceScope) {
	if !want {
		l.teardownActive(false)
		return
	}
	l.mu.Lock()
	if l.active && l.target == target && l.token == token && l.movieID == movieID && l.appliedCaps == caps {
		l.mu.Unlock()
		return
	}
	if l.starting && l.target == target && l.token == token && l.movieID == movieID && l.appliedCaps == caps {
		l.mu.Unlock()
		return
	}
	l.gen++
	gen := l.gen
	l.target = target
	l.token = token
	l.movieID = movieID
	l.appliedCaps = caps
	l.starting = true
	override := l.workerBinOverride
	l.mu.Unlock()

	go l.start(gen, target, token, movieID, override, caps, scopes)
}

func (l *workerLane) start(gen uint64, target, token, movieID, binOverride string, caps helper.ResourceCaps, scopes []helper.ServiceScope) {
	defer func() {
		l.mu.Lock()
		if l.gen == gen {
			l.starting = false
		}
		l.mu.Unlock()
	}()
	l.teardownActive(true)
	if !l.isCurrentGen(gen) {
		return
	}
	binPath := binOverride
	if binPath == "" {
		var ok bool
		var note string
		binPath, ok, note = discoverHelperWorkerBinary()
		if !ok {
			if l.isCurrentGen(gen) {
				l.setLastError(note)
			}
			return
		}
	}
	bindIP, hostIP, err := pickLocalIPForTarget(target)
	if err != nil {
		if l.isCurrentGen(gen) {
			l.setLastError(err.Error())
		}
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cacheMiB := 32
	if l.systemB {
		cacheMiB = int(min(int64(256), max(int64(32), caps.MaxRAMBytes/(1024*1024*4))))
	}
	worker, err := helper.SpawnManagedWorkerWithMode(ctx, binPath, caps, cacheMiB, l.systemB)
	if err != nil {
		cancel()
		if l.isCurrentGen(gen) {
			l.setLastError("Helper worker unavailable: " + err.Error())
		}
		return
	}
	if !worker.InJobObject() || !l.isCurrentGen(gen) {
		cancel()
		_ = worker.Close()
		if !worker.InJobObject() && l.isCurrentGen(gen) {
			l.setLastError("Helper worker refused: Job Object containment not active.")
		}
		return
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(bindIP.String(), "0"))
	if err != nil {
		cancel()
		_ = worker.Close()
		if l.isCurrentGen(gen) {
			l.setLastError("Helper relay listener failed: " + err.Error())
		}
		return
	}
	relayAuth := randomSecret()
	relayURL := "http://" + ln.Addr().String()
	relaySem := make(chan struct{}, 8)

	relayMux := http.NewServeMux()
	relayMux.HandleFunc("POST /relay-chat", func(w http.ResponseWriter, r *http.Request) {
		// System A is strictly movie-only; chat delivery runs ONLY on accepted System B laneB
		// while an explicit chat-delivery scope remains accepted.
		if !l.systemB || !l.allowChat.Load() || r.Method != http.MethodPost || r.URL.RawQuery != "" {
			http.Error(w, "invalid request", http.StatusForbidden)
			return
		}
		peer, perr := netip.ParseAddrPort(r.RemoteAddr)
		if perr != nil || peer.Addr().Unmap() != hostIP {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		gotAuth := strings.TrimSpace(r.Header.Get("X-VibeSync-Relay-Auth"))
		if len(gotAuth) != len(relayAuth) || subtle.ConstantTimeCompare([]byte(gotAuth), []byte(relayAuth)) != 1 {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		select {
		case relaySem <- struct{}{}:
			defer func() { <-relaySem }()
		default:
			http.Error(w, "relay busy", http.StatusTooManyRequests)
			return
		}
		var env helper.ChatRelayEnvelope
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&env); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			http.Error(w, "trailing data", http.StatusBadRequest)
			return
		}
		rec, rerr := worker.RelayChat(r.Context(), env)
		if rerr != nil {
			code := http.StatusBadRequest
			var se *helper.ChatRelayStatusError
			if errors.As(rerr, &se) && (se.Code == http.StatusConflict || se.Code == http.StatusForbidden || se.Code == http.StatusTooManyRequests) {
				code = se.Code
			}
			http.Error(w, "chat relay failed", code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(rec)
	})
	relayMux.HandleFunc("GET /relay/{movieId}/{gen}/{asset}", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RawQuery != "" {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		peer, perr := netip.ParseAddrPort(r.RemoteAddr)
		if perr != nil || peer.Addr().Unmap() != hostIP {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		gotAuth := strings.TrimSpace(r.Header.Get("X-VibeSync-Relay-Auth"))
		if len(gotAuth) != len(relayAuth) || subtle.ConstantTimeCompare([]byte(gotAuth), []byte(relayAuth)) != 1 {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		mid := r.PathValue("movieId")
		genTok := r.PathValue("gen")
		asset := r.PathValue("asset")
		gm := relayGenRe.FindStringSubmatch(genTok)
		if !relayMovieRe.MatchString(mid) || gm == nil || !relayAssetRe.MatchString(asset) {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if cur := l.currentMovieID(); cur == "" || mid != cur {
			http.Error(w, "stale movie", http.StatusForbidden)
			return
		}
		select {
		case relaySem <- struct{}{}:
			defer func() { <-relaySem }()
		default:
			http.Error(w, "relay busy", http.StatusTooManyRequests)
			return
		}
		genID, _ := strconv.ParseUint(gm[1], 10, 64)

		data, digest, rerr := worker.RelayRead(r.Context(), mid, genID, asset)
		if errors.Is(rerr, helper.ErrWorkerCacheMiss) {
			srcTok := strings.TrimSpace(r.Header.Get("X-VibeSync-Source-Token"))
			if srcTok == "" {
				http.Error(w, "missing source token", http.StatusForbidden)
				return
			}
			srcURL := fmt.Sprintf("http://%s/api/helper/segment/%s/g%d/%s", target, mid, genID, asset)
			if _, _, _, ferr := worker.FetchAndCache(r.Context(), srcURL, srcTok, mid, genID, asset, ""); ferr != nil {
				http.Error(w, "upstream fetch failed", http.StatusBadGateway)
				return
			}
			data, digest, rerr = worker.RelayRead(r.Context(), mid, genID, asset)
		}
		if rerr != nil {
			http.Error(w, "worker unavailable", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "no-store")
		if digest != "" {
			w.Header().Set("X-VibeSync-SHA256", digest)
		}
		_, _ = w.Write(data)
	})
	relaySrv := &http.Server{
		Handler:           relayMux,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		MaxHeaderBytes:    8192,
	}
	go func() { _ = relaySrv.Serve(ln) }()

	regPayload := helper.SessionRegisterRequest{
		Client: helper.ClientDescriptor{
			Platform:        helper.Platform(runtime.GOOS),
			Runtime:         helper.RuntimeNative,
			ProtocolVersion: helper.ProtocolVersion,
			SystemAConsent:  true,
		},
		Lane:           l.lane,
		Endpoint:       relayURL,
		RelayAuthToken: relayAuth,
		Scopes:         scopes,
		MaxCPUPercent:  caps.MaxCPUPercent,
		MaxRAMBytes:    caps.MaxRAMBytes,
		MaxUploadMbps:  caps.MaxUploadMbps,
	}
	if err := l.postJSON(ctx, "http://"+target+"/api/helper/session/register", token, regPayload, nil); err != nil {
		cancel()
		_ = relaySrv.Close()
		_ = ln.Close()
		_ = worker.Close()
		if l.isCurrentGen(gen) {
			l.setLastError("Helper registration failed: " + err.Error())
		}
		return
	}

	l.mu.Lock()
	if l.gen != gen {
		l.mu.Unlock()
		cancel()
		_ = relaySrv.Close()
		_ = ln.Close()
		uctx, ucancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = l.postJSON(uctx, "http://"+target+"/api/helper/session/unregister?lane="+l.lane, token, map[string]any{}, nil)
		ucancel()
		_ = worker.Close()
		return
	}
	l.active = true
	l.target = target
	l.token = token
	l.movieID = movieID
	l.appliedCaps = caps
	l.relayAuth = relayAuth
	l.relayURL = relayURL
	l.hostIP = hostIP
	l.worker = worker
	l.relayLn = ln
	l.relaySrv = relaySrv
	l.cancel = cancel
	l.lastError = ""
	l.mu.Unlock()

	go l.heartbeatLoop(ctx, gen, target, token, worker)
}

func (l *workerLane) heartbeatLoop(ctx context.Context, gen uint64, target, token string, worker *helper.ManagedWorker) {
	send := func() bool {
		if !l.isCurrentGen(gen) {
			return false
		}
		st, err := worker.Stats(ctx)
		if err != nil {
			l.teardownActive(false)
			return false
		}
		var reply struct {
			SystemAEnabled  bool `json:"systemAEnabled"`
			RelayAuthorized bool `json:"relayAuthorized"`
		}
		if err := l.postJSON(ctx, "http://"+target+"/api/helper/session/heartbeat?lane="+l.lane, token, st, &reply); err != nil {
			l.teardownActive(false)
			return false
		}
		if l.systemB {
			if !reply.RelayAuthorized {
				l.teardownActive(false)
				return false
			}
		} else {
			if !reply.SystemAEnabled {
				l.teardownActive(false)
				return false
			}
		}
		return true
	}
	if !send() {
		return
	}
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !send() {
				return
			}
		}
	}
}

func (l *workerLane) postJSON(ctx context.Context, urlStr, memberToken string, payload any, out any) error {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VibeSync-Member-Token", memberToken)
	req.Header.Set("X-VibeSync-Helper-Lane", l.lane)
	resp, err := l.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (l *workerLane) teardownActive(keepGen bool) {
	l.mu.Lock()
	if !keepGen {
		l.gen++
		l.starting = false
	}
	if !l.active && l.worker == nil && l.relaySrv == nil {
		if !keepGen {
			l.allowChat.Store(false)
			l.target = ""
			l.token = ""
			l.movieID = ""
			l.appliedCaps = helper.ResourceCaps{}
		}
		l.mu.Unlock()
		return
	}
	target := l.target
	token := l.token
	cancel := l.cancel
	relaySrv := l.relaySrv
	relayLn := l.relayLn
	worker := l.worker
	l.active = false
	if !keepGen {
		l.allowChat.Store(false)
		l.target = ""
		l.token = ""
		l.movieID = ""
		l.appliedCaps = helper.ResourceCaps{}
	}
	l.relayAuth = ""
	l.relayURL = ""
	l.cancel = nil
	l.relaySrv = nil
	l.relayLn = nil
	l.worker = nil
	l.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if relaySrv != nil {
		sctx, scancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_ = relaySrv.Shutdown(sctx)
		scancel()
	}
	if relayLn != nil {
		_ = relayLn.Close()
	}
	if target != "" && token != "" {
		uctx, ucancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = l.postJSON(uctx, "http://"+target+"/api/helper/session/unregister?lane="+l.lane, token, map[string]any{}, nil)
		ucancel()
	}
	if worker != nil {
		_ = worker.Close()
	}
}

// participantHelper coordinates two completely isolated worker lanes (System A & System B)
// for one native Windows room session.
type participantHelper struct {
	laneA             *workerLane
	laneB             *workerLane
	workerBinOverride string
}

func newParticipantHelper() *participantHelper {
	return &participantHelper{
		laneA: newWorkerLane(helper.LaneSystemA, false),
		laneB: newWorkerLane(helper.LaneSystemB, true),
	}
}

func (p *participantHelper) setWorkerBinOverride(bin string) {
	p.workerBinOverride = bin
	p.laneA.workerBinOverride = bin
	p.laneB.workerBinOverride = bin
}

func pickLocalIPForTarget(target string) (netip.Addr, netip.Addr, error) {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return netip.Addr{}, netip.Addr{}, err
	}
	hostIP, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, netip.Addr{}, err
	}
	hostIP = hostIP.Unmap()
	if hostIP.IsLoopback() {
		return netip.AddrFrom4([4]byte{127, 0, 0, 1}), hostIP, nil
	}
	if !hostIP.Is4() || (!hostIP.IsPrivate() && !hostIP.IsLinkLocalUnicast()) {
		return netip.Addr{}, netip.Addr{}, errors.New("target is not a private LAN IPv4 address")
	}
	conn, err := net.Dial("udp4", target)
	if err != nil {
		return netip.Addr{}, netip.Addr{}, err
	}
	defer conn.Close()
	localAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}, netip.Addr{}, errors.New("cannot determine local LAN interface")
	}
	ip, ok := netip.AddrFromSlice(localAddr.IP.To4())
	if !ok {
		return netip.Addr{}, netip.Addr{}, errors.New("local interface is not IPv4")
	}
	return ip, hostIP, nil
}

func (p *participantHelper) status() (running bool, pid int, inJob bool, systemBMode bool, caps helper.ResourceCaps, lastErr string) {
	rA, pidA, injA, capsA, errA := p.laneA.status()
	rB, pidB, injB, capsB, errB := p.laneB.status()
	if rB && !rA {
		return true, pidB, injB, true, capsB, errB
	}
	if rA {
		lerr := errA
		if lerr == "" {
			lerr = errB
		}
		return true, pidA, injA, rB, capsA, lerr
	}
	lerr := errA
	if lerr == "" {
		lerr = errB
	}
	return false, 0, false, false, helper.ResourceCaps{}, lerr
}

func (p *participantHelper) sync(consentOK, exiting bool, target, token string, raw []byte) {
	var snap roomSnapshotMeta
	if err := json.Unmarshal(raw, &snap); err != nil || snap.Status == "" {
		return
	}
	hasMovie := snap.Movie != nil && snap.Movie.Compat != nil && target != "" && token != ""
	movieID := ""
	if snap.Movie != nil {
		movieID = snap.Movie.ID
	}
	wantA := consentOK && !exiting && snap.Status == "admitted" && snap.SystemAEnabled && hasMovie
	hasB, needsMovie, hasChat, bCaps, bScopes := acceptedSystemBTask(snap)
	wantB := hasB && !exiting && snap.Status == "admitted" && target != "" && token != "" && (!needsMovie || hasMovie)
	canRecvChat := snap.Chat != nil && snap.Chat.CanReceive
	p.laneB.allowChat.Store(wantB && hasChat && canRecvChat)

	// System A lane ALWAYS enforces strict fixed SystemACaps (20% / 1,024 MiB / 50 Mbps).
	p.laneA.ensure(wantA, target, token, movieID, helper.SystemACaps(), []helper.ServiceScope{helper.ScopeMovieRelay})
	// System B lane runs in its OWN separate child process & Job Object with accepted bCaps.
	p.laneB.ensure(wantB, target, token, movieID, bCaps, bScopes)
}

func (p *participantHelper) stop(_ string) {
	p.laneA.teardownActive(false)
	p.laneB.teardownActive(false)
}
