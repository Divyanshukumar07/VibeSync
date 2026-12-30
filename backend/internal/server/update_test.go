package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vibesync/internal/room"
	"vibesync/internal/updater"
	"vibesync/internal/version"
)

type stubUpdater struct {
	http.Handler
	status updater.UpdateStatus
}

func (s *stubUpdater) UpdateStatus() updater.UpdateStatus { return s.status }
func (s *stubUpdater) CheckUpdates(context.Context) updater.UpdateStatus {
	return s.status
}

func TestUpdateEndpointsBlockLANAndBrowserGuests(t *testing.T) {
	rooms := &room.Store{}
	ownerToken, err := rooms.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubUpdater{
		Handler: http.NotFoundHandler(),
		status: updater.UpdateStatus{
			State:        updater.StateNoReleases,
			Installed:    version.Current(),
			Source:       updater.SourceNone,
			RoomGateNote: "Phase 1",
		},
	}
	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), []string{"http://192.168.1.5:8787"}, stub))
	defer srv.Close()

	// Unauthenticated localhost browser tab must receive 403.
	res, err := http.Get(srv.URL + "/api/update/status")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthenticated localhost GET /api/update/status expected 403, got %d", res.StatusCode)
	}

	// Authenticated local host read succeeds.
	hostReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/update/status", nil)
	hostReq.AddCookie(&http.Cookie{Name: cookieName, Value: ownerToken})
	res, err = http.DefaultClient.Do(hostReq)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("local host GET /api/update/status expected 200, got %d", res.StatusCode)
	}

	// Authenticated local host install returns 501 (disabled in Phase 1).
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/update/install", strings.NewReader("{}"))
	req.AddCookie(&http.Cookie{Name: cookieName, Value: ownerToken})
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Content-Type", "application/json")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotImplemented {
		t.Fatalf("local host POST /api/update/install expected 501, got %d", res.StatusCode)
	}

	// Cross-origin request is rejected with 403 even with owner cookie.
	badReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/update/status", nil)
	badReq.AddCookie(&http.Cookie{Name: cookieName, Value: ownerToken})
	badReq.Header.Set("Origin", "https://evil.example")
	res, err = http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin GET /api/update/status expected 403, got %d", res.StatusCode)
	}

	// Non-loopback LAN browser guest must receive 403 on update status/check/install.
	rec := httptest.NewRecorder()
	lanReq := httptest.NewRequest(http.MethodGet, "http://192.168.1.5:8787/api/update/status", nil)
	lanReq.RemoteAddr = "192.168.1.25:55555"
	localAddr, err := net.ResolveTCPAddr("tcp4", "192.168.1.5:8787")
	if err != nil {
		t.Fatal(err)
	}
	lanReq = lanReq.WithContext(context.WithValue(lanReq.Context(), http.LocalAddrContextKey, localAddr))
	h := New(rooms, http.NotFoundHandler(), []string{"http://192.168.1.5:8787"}, stub)
	h.ServeHTTP(rec, lanReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("LAN browser GET /api/update/status expected 403, got %d", rec.Code)
	}
}

type actionStubUpdater struct {
	stubUpdater
	stageErr   error
	installErr error
	cancelled  bool
}

func (s *actionStubUpdater) StageUpdate(context.Context) (updater.UpdateStatus, error) {
	return s.status, s.stageErr
}
func (s *actionStubUpdater) CancelUpdateStage() updater.UpdateStatus {
	s.cancelled = true
	return s.status
}
func (s *actionStubUpdater) InstallUpdate(_ context.Context, confirm bool) (updater.UpdateStatus, error) {
	if !confirm && s.installErr != nil {
		return s.status, s.installErr
	}
	return s.status, nil
}

func TestUpdateStageCancelInstallAuthorizationAndConflict(t *testing.T) {
	rooms := &room.Store{}
	ownerToken, err := rooms.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	stub := &actionStubUpdater{
		stubUpdater: stubUpdater{
			Handler: http.NotFoundHandler(),
			status: updater.UpdateStatus{
				State:             updater.StateUpdateAvailable,
				Installed:         version.Current(),
				Source:            updater.SourceGitHub,
				ActiveRoom:        true,
				InstallAfterMovie: true,
			},
		},
		installErr: updater.ErrActiveRoom,
	}
	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), []string{"http://192.168.1.5:8787"}, stub))
	defer srv.Close()

	// Unauthenticated localhost cannot stage/cancel/install.
	for _, path := range []string{"/api/update/stage", "/api/update/cancel", "/api/update/install"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader("{}"))
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("unauthenticated POST %s expected 403, got %d", path, res.StatusCode)
		}
	}

	// Active room returns 409 Conflict without confirmShutdown.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/update/install", strings.NewReader(`{"confirmShutdown":false}`))
	req.AddCookie(&http.Cookie{Name: cookieName, Value: ownerToken})
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("active room install without confirm expected 409, got %d", res.StatusCode)
	}

	// Explicit confirmation returns 202 Accepted.
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/update/install", strings.NewReader(`{"confirmShutdown":true}`))
	req2.AddCookie(&http.Cookie{Name: cookieName, Value: ownerToken})
	req2.Header.Set("Origin", srv.URL)
	req2.Header.Set("Content-Type", "application/json")
	res, err = http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("confirmed install expected 202, got %d", res.StatusCode)
	}

	// Cancel routes through updaterActions.
	req3, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/update/cancel", strings.NewReader("{}"))
	req3.AddCookie(&http.Cookie{Name: cookieName, Value: ownerToken})
	req3.Header.Set("Origin", srv.URL)
	req3.Header.Set("Content-Type", "application/json")
	res, err = http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !stub.cancelled {
		t.Fatalf("cancel expected 200 and cancelled=true, got %d %v", res.StatusCode, stub.cancelled)
	}
}
