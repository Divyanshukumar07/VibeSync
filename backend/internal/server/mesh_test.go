package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vibesync/internal/room"
	"vibesync/internal/updater"
	"vibesync/internal/version"
)

type meshServerAdapter struct {
	svc *updater.Service
	http.Handler
}

func (m meshServerAdapter) UpdateStatus() updater.UpdateStatus { return m.svc.Status() }
func (m meshServerAdapter) CheckUpdates(ctx context.Context) updater.UpdateStatus {
	return m.svc.CheckNow(ctx)
}
func (m meshServerAdapter) IssuePeerSession() string         { return m.svc.IssuePeerSession() }
func (m meshServerAdapter) ValidPeerToken(t string) bool     { return m.svc.ValidPeerToken(t) }
func (m meshServerAdapter) PeerAdvertisement() updater.PeerAdvertisement {
	return m.svc.PeerAdvertisement()
}
func (m meshServerAdapter) OpenPackageForPeer(id string) (*os.File, updater.CachedPackage, func(), error) {
	return m.svc.OpenPackageForPeer(id)
}
func (m meshServerAdapter) LANRateLimit() int64 { return m.svc.LANRateLimit() }
func (m meshServerAdapter) EvaluateJoinCompatibility(req updater.JoinClientInfo) (updater.RoomCompatibility, *updater.UpdateOffer) {
	return m.svc.EvaluateJoinCompatibility(req)
}

func TestLANPeerMeshHTTPAuthRange426AndPrivilegeIsolation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	payload := bytes.Repeat([]byte("VibeSync-Mesh-Pkg-"), 128)
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	entry := updater.ReleaseEntry{
		Version: "1.4.0", Channel: "stable", Platform: "windows", Arch: "amd64", ProtocolVersion: "vibesync/1",
		Asset: updater.AssetInfo{
			Name:      "VibeSync-Setup-1.4.0.exe",
			URL:       "https://github.com/" + updater.DefaultGitHubOwner + "/" + updater.DefaultGitHubRepo + "/releases/download/v1.4.0/VibeSync-Setup-1.4.0.exe",
			SHA256:    digest,
			SizeBytes: int64(len(payload)),
		},
	}
	polBytes, _ := json.Marshal(updater.ReleasePolicy{
		Schema: updater.PolicySchemaVersion, Publisher: updater.ExpectedPublisher, Sequence: 2,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(time.Hour).Format(time.RFC3339),
		Releases: []updater.ReleaseEntry{entry},
	})
	env := updater.SignedPolicyEnvelope{
		Algorithm: "ed25519", KeyID: "root-1",
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, polBytes)),
		Payload:   polBytes,
	}

	svc := updater.Open(updater.Config{
		Installed: version.Metadata{
			AppVersion: "1.4.0", PolicySequence: 2, Channel: "stable",
			Platform: "windows", Arch: "amd64", ProtocolVersion: "vibesync/1", MinCompatibleProtocol: "vibesync/1",
		},
		TrustStore: updater.TrustStore{
			Keys:            map[string]ed25519.PublicKey{"root-1": pub},
			AllowedAssetURL: func(u *url.URL) bool { return true },
		},
		UpdateDir:             filepath.Join(t.TempDir(), "host-updates"),
		AllowLANTestLoopback:  true,
		MandatoryBlockEnabled: true, // Test-only enforcement flag.
		Now:                   func() time.Time { return now },
	})
	defer svc.Close()

	// Prime policy via synthetic GitHub server once, then seed verified installer.
	envJSON, _ := json.Marshal(env)
	var ghSrv *httptest.Server
	ghSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases") {
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"tag_name": "v1.4.0",
				"assets":   []map[string]any{{"name": updater.PolicyAssetName, "browser_download_url": ghSrv.URL + "/p.json", "size": len(envJSON)}},
			}})
			return
		}
		_, _ = w.Write(envJSON)
	}))
	defer ghSrv.Close()
	ghSvc := updater.Open(updater.Config{
		Installed: version.Metadata{
			AppVersion: "1.4.0", PolicySequence: 2, Channel: "stable",
			Platform: "windows", Arch: "amd64", ProtocolVersion: "vibesync/1", MinCompatibleProtocol: "vibesync/1",
		},
		TrustStore: updater.TrustStore{
			Keys:            map[string]ed25519.PublicKey{"root-1": pub},
			AllowedAssetURL: func(u *url.URL) bool { return true },
		},
		GitHub: &updater.GitHubClient{
			APIBaseURL: ghSrv.URL, Owner: updater.DefaultGitHubOwner, Repo: updater.DefaultGitHubRepo,
			HTTP: ghSrv.Client(), AllowInsecureTestHosts: true,
		},
		UpdateDir:             filepath.Join(t.TempDir(), "host-updates2"),
		AllowLANTestLoopback:  true,
		MandatoryBlockEnabled: true,
		Now:                   func() time.Time { return now },
	})
	defer ghSvc.Close()
	if st := ghSvc.CheckNow(context.Background()); st.State != updater.StateUpToDate {
		t.Fatalf("host check failed: %+v", st)
	}
	seedFile := filepath.Join(t.TempDir(), "v14.exe")
	_ = os.WriteFile(seedFile, payload, 0o600)
	cp, err := ghSvc.SeedVerifiedPackage(context.Background(), seedFile, entry, 2)
	if err != nil {
		t.Fatal(err)
	}

	rooms := &room.Store{}
	ownerTok, err := rooms.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := rooms.Subscribe(ownerTok, true)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	view, _ := sub.Snapshot()
	roomCode := view.Code

	// Cross-room / unknown bearer token must be denied (403).
	otherRooms := &room.Store{}
	crossTok, _ := otherRooms.Create("OtherHost", false)

	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), nil, meshServerAdapter{svc: ghSvc, Handler: http.NotFoundHandler()}))
	defer srv.Close()

	// 1. Anonymous advert/package requests are rejected (403).
	for _, path := range []string{"/api/update/peer/advert", "/api/update/peer/package/" + cp.PackageID} {
		res, _ := http.Get(srv.URL + path)
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("anonymous GET %s expected 403, got %d", path, res.StatusCode)
		}
	}

	// 2. Peer session rejects wrong room code and non-Windows clients.
	postJSON := func(path string, body string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", srv.URL)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	rBad := postJSON("/api/update/peer/session", `{"code":"BADCODE2","appVersion":"1.3.0","platform":"windows","arch":"amd64"}`)
	rBad.Body.Close()
	if rBad.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong room code expected 403, got %d", rBad.StatusCode)
	}
	rBrowser := postJSON("/api/update/peer/session", `{"code":"`+roomCode+`","appVersion":"1.3.0","platform":"android","arch":"arm64"}`)
	rBrowser.Body.Close()
	if rBrowser.StatusCode != http.StatusForbidden {
		t.Fatalf("mobile/browser peer session expected 403, got %d", rBrowser.StatusCode)
	}

	// 3. Browser guest joins room normally even when host enforces native desktop version (201).
	rGuest := postJSON("/api/join", `{"code":"`+roomCode+`","name":"PhoneGuest"}`)
	rGuest.Body.Close()
	if rGuest.StatusCode != http.StatusCreated {
		t.Fatalf("browser guest must join unaffected, got %d", rGuest.StatusCode)
	}

	// 4. Outdated native Windows peer v1.3.0 receives 426 Upgrade Required + updateOffer + scoped peerToken.
	rDesk := postJSON("/api/join", `{"code":"`+roomCode+`","name":"OldPC","client":"desktop","appVersion":"1.3.0","platform":"windows","arch":"amd64"}`)
	raw426, _ := io.ReadAll(rDesk.Body)
	rDesk.Body.Close()
	if rDesk.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("outdated desktop expected 426, got %d body=%s", rDesk.StatusCode, raw426)
	}
	var body426 struct {
		UpdateOffer updater.UpdateOffer `json:"updateOffer"`
	}
	if err := json.Unmarshal(raw426, &body426); err != nil || !body426.UpdateOffer.Available || body426.UpdateOffer.PeerToken == "" {
		t.Fatalf("invalid 426 update offer: %s", raw426)
	}

	// 5. Update-only peerToken downloads exact Range chunk (206) AND has ZERO room/admin/cache privileges.
	pReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/update/peer/package/"+cp.PackageID, nil)
	pReq.Header.Set("Authorization", "Bearer "+body426.UpdateOffer.PeerToken)
	pReq.Header.Set("Range", "bytes=0-99")
	pRes, err := http.DefaultClient.Do(pReq)
	if err != nil {
		t.Fatal(err)
	}
	chunk, _ := io.ReadAll(pRes.Body)
	pRes.Body.Close()
	if pRes.StatusCode != http.StatusPartialContent || !bytes.Equal(chunk, payload[:100]) {
		t.Fatalf("expected 206 matching first 100 bytes, got %d len=%d", pRes.StatusCode, len(chunk))
	}
	for _, forbiddenPath := range []string{"/api/cache", "/api/update/status"} {
		fReq, _ := http.NewRequest(http.MethodGet, srv.URL+forbiddenPath, nil)
		fReq.Header.Set("Authorization", "Bearer "+body426.UpdateOffer.PeerToken)
		fRes, _ := http.DefaultClient.Do(fReq)
		fRes.Body.Close()
		if fRes.StatusCode != http.StatusForbidden {
			t.Fatalf("peerToken must not access %s: got %d", forbiddenPath, fRes.StatusCode)
		}
	}

	// 6. Path traversal package ID is rejected.
	tReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/update/peer/package/..%2Fpolicy.json", nil)
	tReq.Header.Set("Authorization", "Bearer "+body426.UpdateOffer.PeerToken)
	tRes, _ := http.DefaultClient.Do(tReq)
	tRes.Body.Close()
	if tRes.StatusCode != http.StatusBadRequest && tRes.StatusCode != http.StatusNotFound && tRes.StatusCode != http.StatusForbidden {
		t.Fatalf("traversal expected 400/403/404, got %d", tRes.StatusCode)
	}

	// 7. Cross-room token is rejected (403).
	cReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/update/peer/package/"+cp.PackageID, nil)
	cReq.Header.Set("Authorization", "Bearer "+crossTok)
	cRes, _ := http.DefaultClient.Do(cReq)
	cRes.Body.Close()
	if cRes.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-room token expected 403, got %d", cRes.StatusCode)
	}

	// 8. Pending (unapproved) participant token is rejected (403).
	appTrue := true
	if err := rooms.Admin(ownerTok, room.Command{Action: "policy", Approval: &appTrue}); err != nil {
		t.Fatal(err)
	}
	pendTok, err := rooms.Join(roomCode, "PendingUser")
	if err != nil {
		t.Fatal(err)
	}
	pendReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/update/peer/package/"+cp.PackageID, nil)
	pendReq.Header.Set("Authorization", "Bearer "+pendTok)
	pendRes, _ := http.DefaultClient.Do(pendReq)
	pendRes.Body.Close()
	if pendRes.StatusCode != http.StatusForbidden {
		t.Fatalf("pending participant token expected 403, got %d", pendRes.StatusCode)
	}
}
