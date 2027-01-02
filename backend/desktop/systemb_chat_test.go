//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/helper"
	"vibesync/internal/room"
	"vibesync/internal/server"
)

// TestRealSystemBChatDeliveryWorkerAndFailover verifies the Phase 1 hardened, digest-only
// System B chat verification worker inside the isolated vibesync-helper.exe (no movie, System A OFF):
//   - FR-049 / FR-170: Host proposes chat-delivery; worker stays idle until explicit Accept.
//   - Zero plaintext/PII leaves the host: wire envelope holds only SHA-256 commitment + byte length.
//   - Privacy: host revoking chat-receive immediately blocks POST /relay-chat (403) and skips C1
//     without tearing down C1's healthy laneB worker.
//   - Security: replay dedup (RoomEpoch, MsgID), conflicting payload 409, tampered digest 400,
//     oversized payloadBytes/zero MsgID/trailing JSON 400, unauth 403 — none kill healthy laneB.
//   - Bounded 512-entry ring eviction explicitly verified (non-authoritative; host owns history).
//   - FR-050 / FR-176: C1 disconnect -> C2 absorbs 100%, unconsenting C3 stays idle/proposed;
//     C2 withdraw -> worker stops cleanly, authoritative direct-host chat continues uninterrupted.
func TestRealSystemBChatDeliveryWorkerAndFailover(t *testing.T) {
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	if out, err := exec.Command("go", "build", "-o", workerBin, "../cmd/vibesync-helper").CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}

	store := &room.Store{}
	srv := httptest.NewServer(server.New(store, http.NotFoundHandler(), nil))
	defer srv.Close()
	hostAddr := strings.TrimPrefix(srv.URL, "http://")

	doHost := func(method, path, body string, cookie *http.Cookie) (int, []byte, []*http.Cookie) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", srv.URL)
		} else {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Cookies()
	}

	st, _, cookies := doHost("POST", "/api/create", `{"name":"ChatHost","approval":false}`, nil)
	if st != 201 || len(cookies) == 0 {
		t.Fatalf("create failed: %d", st)
	}
	hostCookie := cookies[0]
	hostSub, err := store.Subscribe(hostCookie.Value, true)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	hv, _ := hostSub.Snapshot()

	makeNative := func(name string) (*Desktop, *websocket.Conn, string) {
		t.Helper()
		d := newDesktop()
		d.consent = NewConsentStore(t.TempDir(), true, nil)
		if _, err := d.consent.Accept(true, 1); err != nil {
			t.Fatal(err)
		}
		d.helperRT = newDesktopHelperRuntime(d, nil)
		d.helperRT.participant.setWorkerBinOverride(workerBin)

		_, jBody, _ := doHost("POST", "/api/join", `{"code":"`+hv.Code+`","name":"`+name+`"}`, nil)
		var j struct{ Token string }
		_ = json.Unmarshal(jBody, &j)
		d.mu.Lock()
		d.target, d.token = hostAddr, j.Token
		d.mu.Unlock()

		dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d.live(w, r)
		}))
		t.Cleanup(dsrv.Close)

		wsURL := "ws" + strings.TrimPrefix(dsrv.URL, "http")
		ws, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {dsrv.URL}, "Cookie": {"vs_desktop=" + d.secret}})
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteJSON(map[string]any{"token": j.Token, "host": false}); err != nil {
			t.Fatal(err)
		}
		_ = ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		_, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		_ = ws.SetReadDeadline(time.Time{})
		var snap struct{ Self string }
		_ = json.Unmarshal(raw, &snap)
		go func() {
			for {
				if _, _, rerr := ws.ReadMessage(); rerr != nil {
					return
				}
			}
		}()
		t.Cleanup(func() {
			_ = ws.Close()
			d.stopHelperForExit("test-cleanup")
		})
		return d, ws, snap.Self
	}

	d1, ws1, id1 := makeNative("ChatHelper1")
	d2, ws2, id2 := makeNative("ChatHelper2")
	d3, _, id3 := makeNative("Unconsenting3")

	commit := helper.SystemBCommitment{MaxCPUPercent: 30, MaxRAMBytes: 512 << 20, MaxUploadMbps: 20}
	tk1, err := hostSub.ProposeSystemB(id1, []helper.ServiceScope{helper.ScopeChatDelivery}, commit)
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := hostSub.ProposeSystemB(id2, []helper.ServiceScope{helper.ScopeChatDelivery}, commit)
	if err != nil {
		t.Fatal(err)
	}
	tk3, err := hostSub.ProposeSystemB(id3, []helper.ServiceScope{helper.ScopeChatDelivery}, commit)
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(150 * time.Millisecond)
	if r1, _, _, _, _ := d1.helperRT.participant.laneB.status(); r1 {
		t.Fatal("chat-delivery worker MUST NOT start before explicit Accept")
	}

	accept := true
	if err := ws1.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": tk1.ID, "accept": accept, "requestId": "cacc-1"}); err != nil {
		t.Fatal(err)
	}
	if err := ws2.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": tk2.ID, "accept": accept, "requestId": "cacc-2"}); err != nil {
		t.Fatal(err)
	}

	ready := false
	for i := 0; i < 60; i++ {
		r1, _, j1, _, _ := d1.helperRT.participant.laneB.status()
		r2, _, j2, _, _ := d2.helperRT.participant.laneB.status()
		r3, _, _, _, _ := d3.helperRT.participant.laneB.status()
		if r1 && j1 && r2 && j2 && !r3 {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatal("expected C1 & C2 laneB workers running in Job Object with no movie loaded, C3 idle")
	}

	// Zero-PII seal check: plaintext secret, sender ID, and display name NEVER appear in wire envelope.
	secretText := "ULTRA_SECRET_PRIVATE_CHAT_TOKEN_98765"
	envCheck := helper.SealChatEnvelope(99, 1, "sender-id-xyz", "AlicePrivate", secretText, time.Now().UnixMilli())
	rawEnv, _ := json.Marshal(envCheck)
	if bytes.Contains(rawEnv, []byte(secretText)) || bytes.Contains(rawEnv, []byte("sender-id-xyz")) || bytes.Contains(rawEnv, []byte("AlicePrivate")) {
		t.Fatalf("privacy leak: plaintext chat/PII appeared in wire envelope: %s", rawEnv)
	}

	// Host-authoritative SendChat + real digest-only worker verification.
	msg1, err := hostSub.SendChat(secretText)
	if err != nil {
		t.Fatal(err)
	}
	hid1, rec1, _, handled := store.DispatchChatRelaySync(context.Background(), msg1)
	if !handled || !rec1.OK || rec1.Duplicate || rec1.MsgID != msg1.ID || (hid1 != id1 && hid1 != id2) {
		t.Fatalf("chat verification failed: handled=%v hid=%q rec=%+v", handled, hid1, rec1)
	}

	targetLane := d1.helperRT.participant.laneB
	targetID := id1
	otherID := id2
	if hid1 == id2 {
		targetLane = d2.helperRT.participant.laneB
		targetID = id2
		otherID = id1
	}
	targetLane.mu.Lock()
	rURL, rAuth, w := targetLane.relayURL, targetLane.relayAuth, targetLane.worker
	targetLane.mu.Unlock()

	postRaw := func(body []byte, auth string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", rURL+"/relay-chat", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("X-VibeSync-Relay-Auth", auth)
		}
		res, derr := http.DefaultClient.Do(req)
		if derr != nil {
			t.Fatal(derr)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}

	// Exact-digest replay & conflicting-ID rejection on explicit epoch 99.
	origRec, origErr := w.RelayChat(context.Background(), envCheck)
	if origErr != nil || !origRec.OK || origRec.Duplicate {
		t.Fatalf("expected initial epoch-99 envelope ok & non-dup, got %+v err=%v", origRec, origErr)
	}
	replayRec, rperr := w.RelayChat(context.Background(), envCheck)
	if rperr != nil || !replayRec.OK || !replayRec.Duplicate || replayRec.SHA256 != origRec.SHA256 {
		t.Fatalf("expected replay duplicate=true, got %+v err=%v", replayRec, rperr)
	}
	conflict := helper.SealChatEnvelope(99, 1, "sender-id-xyz", "AlicePrivate", "Conflicting payload", time.Now().UnixMilli())
	cb, _ := json.Marshal(conflict)
	if code := postRaw(cb, rAuth); code != http.StatusConflict {
		t.Fatalf("conflicting (RoomEpoch,MsgID) expected 409, got %d", code)
	}

	// Tampered digest, oversized payloadBytes, zero msgId, trailing JSON -> 400; unauth -> 403.
	tampered := envCheck
	tampered.PayloadBytes++
	tb, _ := json.Marshal(tampered)
	if code := postRaw(tb, rAuth); code != http.StatusBadRequest {
		t.Fatalf("tampered envelope expected 400, got %d", code)
	}
	oversized := helper.ChatRelayEnvelope{RoomEpoch: 99, MsgID: 2, PayloadBytes: helper.MaxChatPayloadBytes + 1, AtUnixMs: time.Now().UnixMilli(), PayloadSHA256: envCheck.PayloadSHA256}
	_, oversized.SHA256 = helper.ComputeChatEnvelopeDigest(oversized)
	ob, _ := json.Marshal(oversized)
	if code := postRaw(ob, rAuth); code != http.StatusBadRequest {
		t.Fatalf("oversized envelope expected 400, got %d", code)
	}
	zeroID := helper.ChatRelayEnvelope{RoomEpoch: 99, MsgID: 0, PayloadBytes: 64, AtUnixMs: time.Now().UnixMilli(), PayloadSHA256: envCheck.PayloadSHA256}
	_, zeroID.SHA256 = helper.ComputeChatEnvelopeDigest(zeroID)
	zb, _ := json.Marshal(zeroID)
	if code := postRaw(zb, rAuth); code != http.StatusBadRequest {
		t.Fatalf("zero msgId expected 400, got %d", code)
	}
	if code := postRaw(append(append([]byte(nil), rawEnv...), []byte("{}")...), rAuth); code != http.StatusBadRequest {
		t.Fatalf("trailing JSON expected 400, got %d", code)
	}
	if code := postRaw(rawEnv, ""); code != http.StatusForbidden {
		t.Fatalf("unauthenticated relay-chat expected 403, got %d", code)
	}
	// None of the 400/403/409 rejections may tear down a healthy laneB worker.
	if rStill, _, _, _, _ := targetLane.status(); !rStill {
		t.Fatal("chat validation/auth rejection must NOT kill healthy laneB worker")
	}

	// Bounded 512-entry ring eviction test (explicitly non-authoritative).
	evictEnv := helper.SealChatEnvelope(77, 1000, "s", "n", "evict-check", time.Now().UnixMilli())
	if rec, e := w.RelayChat(context.Background(), evictEnv); e != nil || rec.Duplicate {
		t.Fatalf("evict seed failed: %+v err=%v", rec, e)
	}
	for i := uint64(1001); i <= 1512; i++ {
		fill := helper.SealChatEnvelope(77, i, "s", "n", "fill", time.Now().UnixMilli())
		if _, e := w.RelayChat(context.Background(), fill); e != nil {
			t.Fatalf("fill %d failed: %v", i, e)
		}
	}
	if rec, e := w.RelayChat(context.Background(), evictEnv); e != nil || rec.Duplicate {
		t.Fatalf("expected msgId 1000 evicted after 512 entries (duplicate=false), got %+v err=%v", rec, e)
	}

	// Privacy: host revokes chat-receive on targetID -> allowChat flips false (403) & host routes to otherID only!
	deny := false
	if err := hostSub.ApplyChatPermission("chat-receive", targetID, &deny); err != nil {
		t.Fatal(err)
	}
	blocked := false
	for i := 0; i < 40; i++ {
		if !targetLane.allowChat.Load() {
			blocked = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("revoking chat-receive must immediately set allowChat=false on helper laneB")
	}
	if code := postRaw(rawEnv, rAuth); code != http.StatusForbidden {
		t.Fatalf("revoked chat-receive helper must return 403 on POST /relay-chat, got %d", code)
	}
	if rStill, _, _, _, _ := targetLane.status(); !rStill {
		t.Fatal("revoking chat-receive must NOT kill laneB worker (movie-relay must survive)")
	}
	msgPriv, err := hostSub.SendChat("Private after revoke")
	if err != nil {
		t.Fatal(err)
	}
	hidPriv, recPriv, _, okPriv := store.DispatchChatRelaySync(context.Background(), msgPriv)
	if !okPriv || !recPriv.OK || hidPriv != otherID {
		t.Fatalf("expected host to skip receive-blocked %s and route to %s, got ok=%v hid=%q", targetID, otherID, okPriv, hidPriv)
	}
	// Restore chat-receive before disconnect/failover test.
	allow := true
	if err := hostSub.ApplyChatPermission("chat-receive", targetID, &allow); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)

	// Disconnect Helper 1 -> task becomes unavailable; Helper 2 absorbs 100% (never Viewer3!).
	_ = ws1.Close()
	time.Sleep(300 * time.Millisecond)
	if r1, _, _, _, _ := d1.helperRT.participant.laneB.status(); r1 {
		t.Fatal("disconnected C1 laneB worker must stop")
	}
	sbAfter, _ := store.SystemBStatus(hostCookie.Value)
	for _, tk := range sbAfter.SystemBTasks {
		if tk.ID == tk1.ID && tk.Status != helper.StatusUnavailable {
			t.Fatalf("disconnected C1 task must be unavailable, got %s", tk.Status)
		}
		if tk.ID == tk3.ID && tk.Status != helper.StatusProposed {
			t.Fatalf("unconsenting C3 must NEVER be auto-enrolled, got %s", tk.Status)
		}
		if tk.ID == tk2.ID && tk.ScopeSharesPct["chat-delivery"] != 100 {
			t.Fatalf("already-accepting C2 must absorb 100%% chat-delivery, got %+v", tk.ScopeSharesPct)
		}
	}
	msg2, err := hostSub.SendChat("Failover check after C1 disconnect")
	if err != nil {
		t.Fatal(err)
	}
	hid2, rec2, _, handled2 := store.DispatchChatRelaySync(context.Background(), msg2)
	if !handled2 || !rec2.OK || hid2 != id2 {
		t.Fatalf("expected failover to C2 (%s), got handled=%v hid=%q rec=%+v", id2, handled2, hid2, rec2)
	}

	// Helper 2 withdraws -> worker stops cleanly, authoritative host chat keeps working!
	if err := ws2.WriteJSON(map[string]any{"action": "systemb-withdraw", "taskId": tk2.ID, "requestId": "cwd-2"}); err != nil {
		t.Fatal(err)
	}
	stopped2 := false
	for i := 0; i < 40; i++ {
		if r2, _, _, _, _ := d2.helperRT.participant.laneB.status(); !r2 {
			stopped2 = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !stopped2 {
		t.Fatal("C2 laneB worker must stop after withdrawal")
	}
	msg3, err := hostSub.SendChat("Direct host fallback message")
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, handled3 := store.DispatchChatRelaySync(context.Background(), msg3)
	if handled3 {
		t.Fatal("expected handled=false direct-host fallback after all helpers withdrew")
	}

	t.Logf("REAL_SYSTEMB_CHAT_PASS zeroPII=true receiveRevoke403=true replayDedup=true ringEvict512=true conflict409=true badReq400=true unauth403=true laneBSurvivedReject=true failover=true")
}
