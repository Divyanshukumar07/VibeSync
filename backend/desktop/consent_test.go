package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vibesync/internal/room"
	"vibesync/internal/server"
)

func TestConsentStoreInstallerPortableAndValidation(t *testing.T) {
	dir := t.TempDir()

	// 1. Fresh enforced portable launch starts unaccepted and discloses exact caps.
	store := NewConsentStore(dir, true, func() (bool, int) { return false, 0 })
	st := store.Status()
	if !st.Required || st.Accepted || st.Source != "" {
		t.Fatalf("expected unaccepted required consent, got %+v", st)
	}
	if !strings.Contains(st.CPULimit, "20%") || !strings.Contains(st.RAMLimit, "1,024 MB") || !strings.Contains(st.UploadLimit, "50 Mbps") {
		t.Fatalf("expected exact System A caps in status, got %+v", st)
	}
	if store.HasAccepted() {
		t.Fatal("expected HasAccepted() false before acceptance")
	}

	// 2. Reject implicit or wrong-version acceptance without writing file.
	if _, err := store.Accept(false, SystemAConsentVersion); !errors.Is(err, ErrSystemAConsentRequired) {
		t.Fatalf("expected ErrSystemAConsentRequired, got %v", err)
	}
	if _, err := store.Accept(true, SystemAConsentVersion+1); !errors.Is(err, ErrSystemAConsentVersion) {
		t.Fatalf("expected ErrSystemAConsentVersion, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, systemAConsentFile)); !os.IsNotExist(err) {
		t.Fatal("rejected acceptance must not write consent file")
	}

	// 3. Corrupt or outdated consent file stays unaccepted.
	_ = os.WriteFile(filepath.Join(dir, systemAConsentFile), []byte("{corrupt"), 0o600)
	if store.HasAccepted() {
		t.Fatal("corrupt consent file must not grant acceptance")
	}
	_ = os.WriteFile(filepath.Join(dir, systemAConsentFile), []byte(`{"accepted":true,"version":0}`), 0o600)
	if store.HasAccepted() {
		t.Fatal("outdated consent version must not grant acceptance")
	}

	// 4. Explicit accept persists atomically and survives reload.
	acc, err := store.Accept(true, SystemAConsentVersion)
	if err != nil || acc.Required || !acc.Accepted || acc.Source != "portable" {
		t.Fatalf("expected accepted portable status, got st=%+v err=%v", acc, err)
	}
	reloaded := NewConsentStore(dir, true, func() (bool, int) { return false, 0 })
	if !reloaded.HasAccepted() || reloaded.Status().Source != "portable" {
		t.Fatalf("expected persisted portable consent across restart, got %+v", reloaded.Status())
	}

	// 5. Installer registry acceptance satisfies consent without needing portable file.
	emptyDir := t.TempDir()
	installed := NewConsentStore(emptyDir, true, func() (bool, int) { return true, SystemAConsentVersion })
	if !installed.HasAccepted() || installed.Status().Source != "installer" {
		t.Fatalf("expected installer registry consent recognized, got %+v", installed.Status())
	}
	outdatedInst := NewConsentStore(emptyDir, true, func() (bool, int) { return true, 0 })
	if outdatedInst.HasAccepted() {
		t.Fatal("outdated installer consent version must require re-acceptance")
	}

	// 6. Unenforced mode (test builds without flag) bypasses prompt.
	unforced := NewConsentStore(emptyDir, false, nil)
	if unforced.Status().Required || !unforced.HasAccepted() {
		t.Fatalf("expected unenforced store accepted, got %+v", unforced.Status())
	}
}

func TestDesktopConsentEndpointsAndCreateJoinGates(t *testing.T) {
	dir := t.TempDir()
	desktop := newDesktop()
	desktop.consent = NewConsentStore(dir, true, nil)
	quitCalled := make(chan struct{}, 1)
	desktop.requestQuit = func() { quitCalled <- struct{}{} }
	rooms := &room.Store{}
	handler := server.New(rooms, http.NotFoundHandler(), []string{"http://127.0.0.1:8787"}, desktop)

	makeReq := func(method, path string, body any, origin string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, "http://localhost:8787"+path, &buf)
		req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8787}))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Host = "localhost:8787"
		req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: desktop.secret})
		if origin != "" {
			req.Header.Set("Origin", origin)
		} else {
			req.Header.Set("Origin", "http://localhost:8787")
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Status reports required=true before consent.
	if rec := makeReq(http.MethodGet, "/api/desktop/consent/status", nil, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"required":true`) {
		t.Fatalf("expected 200 required=true, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Both /api/create and /api/desktop/join are blocked server-side with 403 until accepted.
	if rec := makeReq(http.MethodPost, "/api/create", map[string]any{"name": "Host", "approval": true}, ""); rec.Code != 403 {
		t.Fatalf("expected /api/create 403 before consent, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := makeReq(http.MethodPost, "/api/desktop/join", map[string]any{"name": "Guest", "code": "ABCDEFGH", "address": "http://127.0.0.1:8787"}, ""); rec.Code != 403 {
		t.Fatalf("expected /api/desktop/join 403 before consent, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Decline triggers quit callback without persisting consent.
	if rec := makeReq(http.MethodPost, "/api/desktop/consent/decline", map[string]any{}, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"declined":true`) {
		t.Fatalf("expected decline 200, got %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-quitCalled:
	case <-time.After(time.Second):
		t.Fatal("expected decline to invoke requestQuit")
	}
	if desktop.consent.HasAccepted() {
		t.Fatal("decline must never persist acceptance")
	}

	// 4. Reject unconfirmed accept (400), then accept explicitly (200) -> /api/create unlocks (201).
	if rec := makeReq(http.MethodPost, "/api/desktop/consent/accept", map[string]any{"accepted": false, "version": SystemAConsentVersion}, ""); rec.Code != 400 {
		t.Fatalf("expected 400 for unconfirmed accept, got %d", rec.Code)
	}
	if rec := makeReq(http.MethodPost, "/api/desktop/consent/accept", map[string]any{"accepted": true, "version": SystemAConsentVersion}, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"accepted":true`) {
		t.Fatalf("expected 200 accepted=true, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := makeReq(http.MethodPost, "/api/create", map[string]any{"name": "Host", "approval": true}, ""); rec.Code != 201 {
		t.Fatalf("expected /api/create 201 after consent, got %d %s", rec.Code, rec.Body.String())
	}
}
