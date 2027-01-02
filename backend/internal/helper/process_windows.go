//go:build windows

package helper

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// WorkerTelemetry holds real OS-measured runtime metrics emitted by vibesync-helper (FR-183).
type WorkerTelemetry struct {
	PID                  int      `json:"pid"`
	InJobObject          bool     `json:"inJobObject"`
	CPUPercentMeasured   *float64 `json:"cpuPercentMeasured,omitempty"`
	WorkingSetBytes      uint64   `json:"workingSetBytes,omitempty"`
	MemAllocBytes        uint64   `json:"memAllocBytes"`
	MemSysBytes          uint64   `json:"memSysBytes"`
	SegmentsCached       int      `json:"segmentsCached"`
	CachedBytes          int64    `json:"cachedBytes"`
	BytesFetched         int64    `json:"bytesFetched"`
	BytesRelayed         int64    `json:"bytesRelayed"`
	SegmentsRelayed      int64    `json:"segmentsRelayed"`
	ChatMessagesRelayed  int64    `json:"chatMessagesRelayed,omitempty"`
	ChatBytesRelayed     int64    `json:"chatBytesRelayed,omitempty"`
	MeasuredUploadMbps   float64  `json:"measuredUploadMbps"`
	LastSegmentLatencyMs float64  `json:"lastSegmentLatencyMs,omitempty"`
	LastChatLatencyMs    float64  `json:"lastChatLatencyMs,omitempty"`
	LastLatencyMs        float64  `json:"lastLatencyMs"`
	UploadCapMbps        int      `json:"uploadCapMbps"`
	DiskWrites           int      `json:"diskWrites"`
	UptimeSec            float64  `json:"uptimeSec"`
	MeasuredAtUnixMs     int64    `json:"measuredAtUnixMs,omitempty"`
}

// ManagedWorker supervises one real isolated vibesync-helper child process inside
// a dedicated Windows Job Object (20% CPU hard cap, 1,024 MB RAM, KILL_ON_JOB_CLOSE).
type ManagedWorker struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	addr    string
	secret  string
	pid     int
	inJob   bool
	limiter *WindowsLimiter
	client  *http.Client
	closed  bool
}

func minimalWorkerEnv() []string {
	var env []string
	for _, k := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// SpawnManagedWorker launches binPath under strict fixed System A caps (20% / 1,024 MB / 50 Mbps).
func SpawnManagedWorker(ctx context.Context, binPath string, caps ResourceCaps, cacheMiB int) (*ManagedWorker, error) {
	return SpawnManagedWorkerWithMode(ctx, binPath, caps, cacheMiB, false)
}

// SpawnManagedWorkerWithMode launches binPath, attaches ONLY the child process to limiter's
// dedicated Windows Job Object (System A fixed caps when systemB==false, or independent accepted
// System B commitment when systemB==true per FR-174), verifies kernel containment, and ONLY THEN
// delivers the ephemeral worker secret over stdin.
func SpawnManagedWorkerWithMode(ctx context.Context, binPath string, caps ResourceCaps, cacheMiB int, systemB bool) (*ManagedWorker, error) {
	if binPath == "" {
		return nil, errors.New("helper worker binary path required")
	}
	if caps.MaxCPUPercent <= 0 {
		caps = SystemACaps()
	}
	if cacheMiB < 1 || cacheMiB > 512 {
		cacheMiB = 32
	}
	var secBytes [32]byte
	if _, err := rand.Read(secBytes[:]); err != nil {
		return nil, err
	}
	secret := base64.RawURLEncoding.EncodeToString(secBytes[:])

	limiter := NewPlatformLimiter()
	var capErr error
	if systemB {
		capErr = limiter.ApplySystemBCaps(caps)
	} else {
		capErr = limiter.ApplySystemACaps(caps)
	}
	if capErr != nil {
		return nil, capErr
	}

	cmd := exec.Command(binPath,
		"-max-ram-mb", strconv.Itoa(cacheMiB),
		"-max-upload-mbps", strconv.Itoa(caps.MaxUploadMbps),
	)
	cmd.Env = minimalWorkerEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = limiter.Release()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = limiter.Release()
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = limiter.Release()
		return nil, err
	}

	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = limiter.Release()
		return nil, fmt.Errorf("open helper process handle: %w", err)
	}
	if err := limiter.AttachProcess(procHandle); err != nil {
		_ = windows.CloseHandle(procHandle)
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = limiter.Release()
		return nil, fmt.Errorf("attach helper to job object: %w", err)
	}
	inJob, err := limiter.IsProcessAttached(procHandle)
	_ = windows.CloseHandle(procHandle)
	if err != nil || !inJob {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = limiter.Release()
		return nil, errors.New("failed to verify helper Job Object containment")
	}

	// Send ephemeral secret over stdin ONLY after Job Object containment is verified.
	initLine, _ := json.Marshal(map[string]string{"secret": secret})
	if _, err := stdin.Write(append(initLine, '\n')); err != nil {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = limiter.Release()
		return nil, err
	}
	_ = stdin.Close()

	// Read single JSON startup line with bounded deadline.
	type readyMsg struct {
		Addr string `json:"addr"`
		PID  int    `json:"pid"`
	}
	readyCh := make(chan readyMsg, 1)
	errCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if !sc.Scan() {
			if serr := sc.Err(); serr != nil {
				errCh <- serr
			} else {
				errCh <- errors.New("helper exited before handshake")
			}
			return
		}
		var rm readyMsg
		if uerr := json.Unmarshal(sc.Bytes(), &rm); uerr != nil || rm.Addr == "" {
			errCh <- errors.New("invalid helper handshake")
			return
		}
		readyCh <- rm
	}()

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var rm readyMsg
	select {
	case rm = <-readyCh:
	case e := <-errCh:
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = limiter.Release()
		return nil, e
	case <-waitCtx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = limiter.Release()
		return nil, waitCtx.Err()
	}

	return &ManagedWorker{
		cmd:     cmd,
		addr:    rm.Addr,
		secret:  secret,
		pid:     rm.PID,
		inJob:   inJob,
		limiter: limiter,
		client:  &http.Client{Timeout: 10 * time.Second},
	}, nil
}

func (w *ManagedWorker) PID() int          { return w.pid }
func (w *ManagedWorker) InJobObject() bool { return w.inJob }
func (w *ManagedWorker) Addr() string      { return w.addr }
func (w *ManagedWorker) EnforcementReport() EnforcementReport {
	return w.limiter.Report()
}

// FetchAndCache asks the isolated child worker to pull one Stage 6 segment with a scoped
// HMAC token and verify SHA-256 into its bounded RAM cache.
func (w *ManagedWorker) FetchAndCache(ctx context.Context, sourceURL, helperToken, movieID string, gen uint64, asset, expectedSHA256 string) (int, string, float64, error) {
	payload, _ := json.Marshal(map[string]any{
		"sourceUrl":      sourceURL,
		"helperToken":    helperToken,
		"movieId":        movieID,
		"generation":     gen,
		"assetName":      asset,
		"expectedSha256": expectedSHA256,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+w.addr+"/fetch-and-relay", bytes.NewReader(payload))
	if err != nil {
		return 0, "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VibeSync-Worker-Secret", w.secret)
	resp, err := w.client.Do(req)
	if err != nil {
		return 0, "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return 0, "", 0, fmt.Errorf("helper fetch rejected (%d): %s", resp.StatusCode, string(b))
	}
	var out struct {
		Bytes     int     `json:"bytes"`
		SHA256    string  `json:"sha256"`
		LatencyMs float64 `json:"latencyMs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, "", 0, err
	}
	return out.Bytes, out.SHA256, out.LatencyMs, nil
}

// RelayRead pulls a cached, UploadRateLimiter-paced segment back from the worker.
func (w *ManagedWorker) RelayRead(ctx context.Context, movieID string, gen uint64, asset string) ([]byte, string, error) {
	u := fmt.Sprintf("http://%s/segment/%s/g%d/%s", w.addr, movieID, gen, asset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("X-VibeSync-Worker-Secret", w.secret)
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", ErrWorkerCacheMiss
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("worker relay returned %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxHelperSegmentBytes+1))
	if err != nil {
		return nil, "", err
	}
	return data, resp.Header.Get("X-VibeSync-SHA256"), nil
}

// RelayChat sends a canonical, digest-sealed chat envelope to the isolated worker's
// System B chat-delivery endpoint (FR-049, FR-170).
func (w *ManagedWorker) RelayChat(ctx context.Context, env ChatRelayEnvelope) (ChatRelayReceipt, error) {
	payload, err := json.Marshal(env)
	if err != nil {
		return ChatRelayReceipt{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+w.addr+"/relay-chat", bytes.NewReader(payload))
	if err != nil {
		return ChatRelayReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VibeSync-Worker-Secret", w.secret)
	resp, err := w.client.Do(req)
	if err != nil {
		return ChatRelayReceipt{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ChatRelayReceipt{}, &ChatRelayStatusError{Code: resp.StatusCode}
	}
	var rec ChatRelayReceipt
	if err := json.NewDecoder(resp.Body).Decode(&rec); err != nil {
		return ChatRelayReceipt{}, err
	}
	return rec, nil
}

// Stats queries real OS-measured runtime metrics directly from the child worker.
func (w *ManagedWorker) Stats(ctx context.Context) (WorkerTelemetry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+w.addr+"/stats", nil)
	if err != nil {
		return WorkerTelemetry{}, err
	}
	req.Header.Set("X-VibeSync-Worker-Secret", w.secret)
	resp, err := w.client.Do(req)
	if err != nil {
		return WorkerTelemetry{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return WorkerTelemetry{}, fmt.Errorf("worker stats returned %d", resp.StatusCode)
	}
	var st WorkerTelemetry
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return WorkerTelemetry{}, err
	}
	st.InJobObject = w.inJob
	return st, nil
}

// Close shuts the worker down cleanly and closes its Job Object (guaranteeing zero orphan process).
func (w *ManagedWorker) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+w.addr+"/shutdown", nil)
	if req != nil {
		req.Header.Set("X-VibeSync-Worker-Secret", w.secret)
		if resp, err := w.client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
	_ = w.limiter.Release() // KILL_ON_JOB_CLOSE guarantees termination if still running
	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
		_ = w.cmd.Wait()
	}
	return nil
}
