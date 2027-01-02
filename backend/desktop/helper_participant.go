package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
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
	Movie          *struct {
		ID     string `json:"id"`
		Compat *struct {
			Generation uint64 `json:"generation"`
		} `json:"compat"`
	} `json:"movie"`
}

// participantHelper supervises the automatic native System A helper worker lifecycle
// for one joined room session (FR-050, FR-052, FR-056, FR-167, FR-168).
// Zero secrets are logged, written to disk, or exposed to browsers/CLI/env.
type participantHelper struct {
	mu                sync.Mutex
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
	lastError         string
	client            *http.Client
}

func newParticipantHelper() *participantHelper {
	return &participantHelper{
		client: &http.Client{
			Timeout:   4 * time.Second,
			Transport: &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects disabled")
			},
		},
	}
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

func (p *participantHelper) status() (running bool, pid int, inJob bool, lastErr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active && p.worker != nil {
		return true, p.worker.PID(), p.worker.InJobObject(), p.lastError
	}
	return false, 0, false, p.lastError
}

func (p *participantHelper) setLastError(msg string) {
	p.mu.Lock()
	p.lastError = msg
	p.mu.Unlock()
}

// sync evaluates an authoritative room WebSocket snapshot and automatically starts or
// stops the isolated helper worker without requiring any manual API call.
func (p *participantHelper) sync(consentOK, exiting bool, target, token string, raw []byte) {
	var snap roomSnapshotMeta
	if err := json.Unmarshal(raw, &snap); err != nil {
		return
	}
	wantActive := consentOK && !exiting &&
		snap.Status == "admitted" &&
		snap.SystemAEnabled &&
		snap.Movie != nil && snap.Movie.Compat != nil &&
		target != "" && token != ""

	if !wantActive {
		p.stop("policy-or-movie-idle")
		return
	}
	movieID := snap.Movie.ID

	p.mu.Lock()
	already := p.active && p.target == target && p.token == token && p.movieID == movieID
	if already {
		p.mu.Unlock()
		return
	}
	if p.starting && p.movieID == movieID && p.target == target && p.token == token {
		p.mu.Unlock()
		return
	}
	// NH-3 / NH-6: Advance generation on every start/movie-change so in-flight
	// spawns from a cancelled session or prior movie immediately self-terminate.
	p.gen++
	gen := p.gen
	p.target = target
	p.token = token
	p.movieID = movieID
	p.starting = true
	override := p.workerBinOverride
	p.mu.Unlock()

	go p.start(gen, target, token, movieID, override)
}

func (p *participantHelper) isCurrentGen(gen uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen == gen
}

func (p *participantHelper) currentMovieID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.movieID
}

func (p *participantHelper) start(gen uint64, target, token, movieID, binOverride string) {
	defer func() {
		p.mu.Lock()
		if p.gen == gen {
			p.starting = false
		}
		p.mu.Unlock()
	}()
	// Cleanly tear down any previous movie/session worker without bumping gen.
	p.teardownActive(true)
	if !p.isCurrentGen(gen) {
		return
	}

	binPath := binOverride
	if binPath == "" {
		var ok bool
		var note string
		binPath, ok, note = discoverHelperWorkerBinary()
		if !ok {
			if p.isCurrentGen(gen) {
				p.setLastError(note)
			}
			return
		}
	}
	bindIP, hostIP, err := pickLocalIPForTarget(target)
	if err != nil {
		if p.isCurrentGen(gen) {
			p.setLastError(err.Error())
		}
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	worker, err := helper.SpawnManagedWorker(ctx, binPath, helper.SystemACaps(), 32)
	if err != nil {
		cancel()
		if p.isCurrentGen(gen) {
			p.setLastError("Helper worker unavailable: " + err.Error())
		}
		return
	}
	if !worker.InJobObject() || !p.isCurrentGen(gen) {
		cancel()
		_ = worker.Close()
		if !worker.InJobObject() && p.isCurrentGen(gen) {
			p.setLastError("Helper worker refused: Job Object containment not active.")
		}
		return
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(bindIP.String(), "0"))
	if err != nil {
		cancel()
		_ = worker.Close()
		if p.isCurrentGen(gen) {
			p.setLastError("Helper relay listener failed: " + err.Error())
		}
		return
	}
	relayAuth := randomSecret()
	relayURL := "http://" + ln.Addr().String()
	// Bound concurrent peer-relay work so LAN bursts cannot exhaust worker memory (NH-2).
	relaySem := make(chan struct{}, 8)

	relayMux := http.NewServeMux()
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
		if cur := p.currentMovieID(); cur == "" || mid != cur {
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

		// Cache hit path: serve verified, UploadRateLimiter-paced bytes straight from RAM (zero host re-fetch).
		data, digest, rerr := worker.RelayRead(r.Context(), mid, genID, asset)
		if errors.Is(rerr, helper.ErrWorkerCacheMiss) {
			srcTok := strings.TrimSpace(r.Header.Get("X-VibeSync-Source-Token"))
			if srcTok == "" {
				http.Error(w, "missing source token", http.StatusForbidden)
				return
			}
			// Always pull from our trusted joined room target (never an untrusted URL header).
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

	// Register authenticated native helper session with room host.
	regPayload := helper.SessionRegisterRequest{
		Client: helper.ClientDescriptor{
			Platform:        helper.Platform(runtime.GOOS),
			Runtime:         helper.RuntimeNative,
			ProtocolVersion: helper.ProtocolVersion,
			SystemAConsent:  true,
		},
		Endpoint:       relayURL,
		RelayAuthToken: relayAuth,
		Scopes:         []helper.ServiceScope{helper.ScopeMovieRelay},
	}
	if err := p.postJSON(ctx, "http://"+target+"/api/helper/session/register", token, regPayload, nil); err != nil {
		cancel()
		_ = relaySrv.Close()
		_ = ln.Close()
		_ = worker.Close()
		if p.isCurrentGen(gen) {
			p.setLastError("Helper registration failed: " + err.Error())
		}
		return
	}

	p.mu.Lock()
	if p.gen != gen {
		// NH-3: Cancelled/stopped/movie-changed while spawning/registering — clean up immediately!
		p.mu.Unlock()
		cancel()
		_ = relaySrv.Close()
		_ = ln.Close()
		uctx, ucancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = p.postJSON(uctx, "http://"+target+"/api/helper/session/unregister", token, map[string]any{}, nil)
		ucancel()
		_ = worker.Close()
		return
	}
	p.active = true
	p.target = target
	p.token = token
	p.movieID = movieID
	p.relayAuth = relayAuth
	p.relayURL = relayURL
	p.hostIP = hostIP
	p.worker = worker
	p.relayLn = ln
	p.relaySrv = relaySrv
	p.cancel = cancel
	p.lastError = ""
	p.mu.Unlock()

	go p.heartbeatLoop(ctx, target, token, worker)
}

func (p *participantHelper) heartbeatLoop(ctx context.Context, target, token string, worker *helper.ManagedWorker) {
	send := func() bool {
		st, err := worker.Stats(ctx)
		if err != nil {
			p.stop("worker-lost")
			return false
		}
		var reply struct {
			SystemAEnabled bool `json:"systemAEnabled"`
		}
		if err := p.postJSON(ctx, "http://"+target+"/api/helper/session/heartbeat", token, st, &reply); err != nil {
			p.stop("heartbeat-failed")
			return false
		}
		if !reply.SystemAEnabled {
			p.stop("host-system-a-off")
			return false
		}
		return true
	}
	// Push real OS worker metrics (PID, InJobObject, RAM, DiskWrites=0) immediately after register.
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

func (p *participantHelper) postJSON(ctx context.Context, urlStr, memberToken string, payload any, out any) error {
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
	resp, err := p.client.Do(req)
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

func (p *participantHelper) stop(_ string) {
	p.teardownActive(false)
}

func (p *participantHelper) teardownActive(keepGen bool) {
	p.mu.Lock()
	if !keepGen {
		// Always bump gen even if active==false so any in-flight start() aborts cleanly (NH-3).
		p.gen++
		p.starting = false
	}
	if !p.active && p.worker == nil && p.relaySrv == nil {
		if !keepGen {
			p.movieID = ""
		}
		p.mu.Unlock()
		return
	}
	target := p.target
	token := p.token
	cancel := p.cancel
	relaySrv := p.relaySrv
	relayLn := p.relayLn
	worker := p.worker
	p.active = false
	if !keepGen {
		p.target = ""
		p.token = ""
		p.movieID = ""
	}
	p.relayAuth = ""
	p.relayURL = ""
	p.cancel = nil
	p.relaySrv = nil
	p.relayLn = nil
	p.worker = nil
	p.mu.Unlock()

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
		_ = p.postJSON(uctx, "http://"+target+"/api/helper/session/unregister", token, map[string]any{}, nil)
		ucancel()
	}
	if worker != nil {
		_ = worker.Close()
	}
}
