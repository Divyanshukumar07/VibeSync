// Command vibesync-helper is an isolated, resource-bounded System A helper worker
// process that fetches authorized Stage 6 fMP4 segments using scoped HMAC tokens,
// verifies SHA-256 integrity, caches segments strictly in bounded RAM (zero disk writes),
// and serves verified bytes paced through UploadRateLimiter (FR-166, FR-181, FR-183).
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"vibesync/internal/helper"
	"vibesync/internal/version"
)

var (
	workerMovieRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	workerGenRe   = regexp.MustCompile(`^g([1-9]\d{0,11})$`)
	workerAssetRe = regexp.MustCompile(`^(?:(?:init|v-init|a[0-7]-init)(?:-\d{1,6})?\.mp4|(?:seg|v-seg|a[0-7]-seg)-\d{5,7}\.m4s)$`)
)

type cachedSeg struct {
	key    string
	data   []byte
	sha256 string
}

type workerState struct {
	mu                  sync.Mutex
	secret              string
	maxRAMBytes         int64
	cachedBytes         int64
	order               []string
	items               map[string]cachedSeg
	bytesFetched        int64
	bytesRelayed        int64
	segmentsRelayed     int64
	chatSeen            map[string]string
	chatOrder           []string
	chatMessagesRelayed  int64
	chatBytesRelayed     int64
	lastSegmentLatencyMs float64
	lastChatLatencyMs    float64
	lastLatencyMs        float64
	lastRateAt           time.Time
	lastRateBytes        int64
	measuredUploadMbps   float64
	sampler              *osMetricsSampler
	startedAt            time.Time
	limiter             *helper.UploadRateLimiter
	client              *http.Client
	shutdownFn          func()
}

func (ws *workerState) authorize(r *http.Request) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if got == "" {
		got = r.Header.Get("X-VibeSync-Worker-Secret")
	}
	return len(ws.secret) >= 32 && len(got) == len(ws.secret) && subtle.ConstantTimeCompare([]byte(got), []byte(ws.secret)) == 1
}

// isSafeLANSourceURL strictly allows http/https literal loopback or RFC1918 private IPv4
// addresses (NO DNS names to prevent rebinding, NO link-local 169.254.0.0/16 metadata IPs).
func isSafeLANSourceURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, false
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil {
		return nil, false
	}
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return nil, false
	}
	return u, addr.IsLoopback() || (addr.Is4() && addr.IsPrivate())
}

func (ws *workerState) storeSegment(key string, data []byte, digest string) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if int64(len(data)) > ws.maxRAMBytes {
		return
	}
	if old, ok := ws.items[key]; ok {
		ws.cachedBytes -= int64(len(old.data))
		delete(ws.items, key)
		for i, k := range ws.order {
			if k == key {
				ws.order = append(ws.order[:i], ws.order[i+1:]...)
				break
			}
		}
	}
	for ws.cachedBytes+int64(len(data)) > ws.maxRAMBytes && len(ws.order) > 0 {
		evict := ws.order[0]
		ws.order = ws.order[1:]
		if prev, ok := ws.items[evict]; ok {
			ws.cachedBytes -= int64(len(prev.data))
			delete(ws.items, evict)
		}
	}
	copied := make([]byte, len(data))
	copy(copied, data)
	ws.items[key] = cachedSeg{key: key, data: copied, sha256: digest}
	ws.order = append(ws.order, key)
	ws.cachedBytes += int64(len(copied))
}

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	maxRAMMiB := flag.Int("max-ram-mb", 32, "Maximum in-RAM segment cache in MiB (zero disk writes)")
	maxUploadMbps := flag.Int("max-upload-mbps", helper.SystemAMaxUploadMbps, "Upload token-bucket ceiling in Mbps")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.AppVersion)
		return
	}

	// W-1 / W-2: Receive ephemeral secret over stdin ONLY after supervisor attaches Job Object.
	// Zero secrets in CLI flags or environment variables; zero listening/work before containment.
	sc := bufio.NewScanner(io.LimitReader(os.Stdin, 4096))
	if !sc.Scan() {
		fmt.Fprintln(os.Stderr, "missing stdin init handshake")
		os.Exit(2)
	}
	var initMsg struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(sc.Bytes(), &initMsg); err != nil || len(strings.TrimSpace(initMsg.Secret)) < 32 {
		fmt.Fprintln(os.Stderr, "invalid worker secret")
		os.Exit(2)
	}
	secret := strings.TrimSpace(initMsg.Secret)
	if *maxRAMMiB < 1 || *maxRAMMiB > 512 {
		*maxRAMMiB = 32
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	ws := &workerState{
		secret:      secret,
		maxRAMBytes: int64(*maxRAMMiB) * 1024 * 1024,
		items:       make(map[string]cachedSeg),
		chatSeen:    make(map[string]string),
		lastRateAt:  time.Now(),
		sampler:     newOSMetricsSampler(),
		startedAt:   time.Now(),
		limiter:     helper.NewUploadRateLimiter(*maxUploadMbps),
		client: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				Proxy: nil,
				DialContext: func(dctx context.Context, network, address string) (net.Conn, error) {
					host, _, serr := net.SplitHostPort(address)
					if serr != nil {
						return nil, serr
					}
					addr, perr := netip.ParseAddr(host)
					if perr != nil {
						return nil, fmt.Errorf("non-literal dial blocked")
					}
					addr = addr.Unmap()
					if addr.IsLinkLocalUnicast() || !(addr.IsLoopback() || (addr.Is4() && addr.IsPrivate())) {
						return nil, fmt.Errorf("disallowed dial destination")
					}
					return dialer.DialContext(dctx, network, address)
				},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return fmt.Errorf("redirects disabled")
			},
		},
		shutdownFn: cancel,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /fetch-and-relay", func(w http.ResponseWriter, r *http.Request) {
		if !ws.authorize(r) {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		var req struct {
			SourceURL      string `json:"sourceUrl"`
			HelperToken    string `json:"helperToken"`
			MovieID        string `json:"movieId"`
			Generation     uint64 `json:"generation"`
			AssetName      string `json:"assetName"`
			ExpectedSHA256 string `json:"expectedSha256"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		u, ok := isSafeLANSourceURL(req.SourceURL)
		wantPath := fmt.Sprintf("/api/helper/segment/%s/g%d/%s", req.MovieID, req.Generation, req.AssetName)
		if !ok || req.HelperToken == "" || !workerMovieRe.MatchString(req.MovieID) || req.Generation == 0 || !workerAssetRe.MatchString(req.AssetName) || u.Path != wantPath {
			http.Error(w, "invalid source or scope", http.StatusBadRequest)
			return
		}
		start := time.Now()
		hreq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
		if err != nil {
			http.Error(w, "bad url", http.StatusBadRequest)
			return
		}
		hreq.Header.Set("X-VibeSync-Helper-Token", req.HelperToken)
		resp, err := ws.client.Do(hreq)
		if err != nil {
			http.Error(w, "fetch failed", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			http.Error(w, fmt.Sprintf("source returned %d", resp.StatusCode), http.StatusBadGateway)
			return
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, helper.MaxHelperSegmentBytes+1))
		if err != nil || int64(len(data)) > helper.MaxHelperSegmentBytes {
			http.Error(w, "segment read error or too large", http.StatusBadGateway)
			return
		}
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		if want := strings.TrimSpace(req.ExpectedSHA256); want != "" {
			if err := helper.VerifySHA256(want, actual); err != nil {
				http.Error(w, "digest mismatch", http.StatusBadGateway)
				return
			}
		} else if hdr := strings.TrimSpace(resp.Header.Get("X-VibeSync-SHA256")); hdr != "" {
			if err := helper.VerifySHA256(hdr, actual); err != nil {
				http.Error(w, "source header digest mismatch", http.StatusBadGateway)
				return
			}
		} else {
			http.Error(w, "missing required segment digest", http.StatusBadGateway)
			return
		}
		key := fmt.Sprintf("%s/g%d/%s", req.MovieID, req.Generation, req.AssetName)
		ws.storeSegment(key, data, actual)
		lat := float64(time.Since(start).Microseconds()) / 1000.0
		ws.mu.Lock()
		ws.bytesFetched += int64(len(data))
		ws.lastLatencyMs = lat
		ws.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":        true,
			"bytes":     len(data),
			"sha256":    actual,
			"latencyMs": lat,
		})
	})

	mux.HandleFunc("GET /segment/{movieId}/{gen}/{asset}", func(w http.ResponseWriter, r *http.Request) {
		if !ws.authorize(r) {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		movieID := r.PathValue("movieId")
		gen := r.PathValue("gen")
		asset := r.PathValue("asset")
		if !workerMovieRe.MatchString(movieID) || !workerGenRe.MatchString(gen) || !workerAssetRe.MatchString(asset) {
			http.Error(w, "invalid segment request", http.StatusBadRequest)
			return
		}
		key := fmt.Sprintf("%s/%s/%s", movieID, gen, asset)
		ws.mu.Lock()
		seg, ok := ws.items[key]
		ws.mu.Unlock()
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-VibeSync-SHA256", seg.sha256)
		// Pace outbound relay bytes through UploadRateLimiter (50 Mbps ceiling).
		relayStart := time.Now()
		rdr := bytes.NewReader(seg.data)
		buf := make([]byte, 32*1024)
		var sent int64
		for {
			n, rerr := rdr.Read(buf)
			if n > 0 {
				if err := ws.limiter.Wait(r.Context(), n); err != nil {
					return
				}
				if _, werr := w.Write(buf[:n]); werr != nil {
					return
				}
				sent += int64(n)
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return
			}
		}
		segLat := float64(time.Since(relayStart).Microseconds()) / 1000.0
		ws.mu.Lock()
		ws.bytesRelayed += sent
		ws.segmentsRelayed++
		ws.lastSegmentLatencyMs = segLat
		ws.lastLatencyMs = segLat
		ws.mu.Unlock()
	})

	mux.HandleFunc("POST /relay-chat", func(w http.ResponseWriter, r *http.Request) {
		if !ws.authorize(r) {
			http.Error(w, "unauthorized", http.StatusForbidden)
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
		if env.MsgID == 0 || env.PayloadBytes <= 0 || env.PayloadBytes > helper.MaxChatPayloadBytes || env.AtUnixMs <= 0 || len(env.PayloadSHA256) != 64 || len(env.SHA256) != 64 {
			http.Error(w, "invalid chat envelope", http.StatusBadRequest)
			return
		}
		canonical, wantSHA := helper.ComputeChatEnvelopeDigest(env)
		if err := helper.VerifySHA256(env.SHA256, wantSHA); err != nil {
			http.Error(w, "digest mismatch", http.StatusBadRequest)
			return
		}
		start := time.Now()
		// Pace digest envelope bytes through the worker's System B UploadRateLimiter ceiling.
		if err := ws.limiter.Wait(r.Context(), len(canonical)); err != nil {
			http.Error(w, "cancelled", http.StatusRequestTimeout)
			return
		}
		ws.mu.Lock()
		seenKey := fmt.Sprintf("%d:%d", env.RoomEpoch, env.MsgID)
		prevSHA, dup := ws.chatSeen[seenKey]
		if dup && helper.VerifySHA256(prevSHA, wantSHA) != nil {
			ws.mu.Unlock()
			http.Error(w, "conflicting chat message id", http.StatusConflict)
			return
		}
		if !dup {
			// Bounded 512-entry non-authoritative verification ring; host remains sole sequence/history owner.
			if len(ws.chatOrder) >= 512 {
				evict := ws.chatOrder[0]
				ws.chatOrder = ws.chatOrder[1:]
				delete(ws.chatSeen, evict)
			}
			ws.chatSeen[seenKey] = wantSHA
			ws.chatOrder = append(ws.chatOrder, seenKey)
			ws.chatMessagesRelayed++
			ws.chatBytesRelayed += int64(len(canonical))
		}
		lat := float64(time.Since(start).Microseconds()) / 1000.0
		ws.lastChatLatencyMs = lat
		ws.lastLatencyMs = lat
		ws.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(helper.ChatRelayReceipt{
			OK:        true,
			MsgID:     env.MsgID,
			SHA256:    wantSHA,
			Duplicate: dup,
			LatencyMs: lat,
		})
	})

	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		if !ws.authorize(r) {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		now := time.Now()
		cpuPct, wsBytes := ws.sampler.sample(now)
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		ws.mu.Lock()
		totalOut := ws.bytesRelayed + ws.chatBytesRelayed
		elapsed := now.Sub(ws.lastRateAt).Seconds()
		if elapsed >= 0.05 {
			delta := totalOut - ws.lastRateBytes
			if delta < 0 {
				delta = 0
			}
			ws.measuredUploadMbps = (float64(delta) * 8.0) / (elapsed * 1_000_000.0)
			ws.lastRateAt = now
			ws.lastRateBytes = totalOut
		}
		rep := helper.WorkerTelemetry{
			PID:                  os.Getpid(),
			CPUPercentMeasured:   cpuPct,
			WorkingSetBytes:      wsBytes,
			MemAllocBytes:        ms.Alloc,
			MemSysBytes:          ms.Sys,
			SegmentsCached:       len(ws.items),
			CachedBytes:          ws.cachedBytes,
			BytesFetched:         ws.bytesFetched,
			BytesRelayed:         ws.bytesRelayed,
			SegmentsRelayed:      ws.segmentsRelayed,
			ChatMessagesRelayed:  ws.chatMessagesRelayed,
			ChatBytesRelayed:     ws.chatBytesRelayed,
			MeasuredUploadMbps:   ws.measuredUploadMbps,
			LastSegmentLatencyMs: ws.lastSegmentLatencyMs,
			LastChatLatencyMs:    ws.lastChatLatencyMs,
			LastLatencyMs:        ws.lastLatencyMs,
			UploadCapMbps:        *maxUploadMbps,
			DiskWrites:           0,
			UptimeSec:            now.Sub(ws.startedAt).Seconds(),
			MeasuredAtUnixMs:     now.UnixMilli(),
		}
		ws.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	mux.HandleFunc("POST /shutdown", func(w http.ResponseWriter, r *http.Request) {
		if !ws.authorize(r) {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
		go ws.shutdownFn()
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()

	// Emit single startup handshake line to supervising VibeSync process.
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"addr": ln.Addr().String(),
		"pid":  os.Getpid(),
	})

	<-ctx.Done()
	sctx, scancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer scancel()
	_ = srv.Shutdown(sctx)
}
