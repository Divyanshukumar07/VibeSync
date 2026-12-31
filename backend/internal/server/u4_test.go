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
	"net/netip"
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

type meshServerV2Adapter struct {
	meshServerAdapter
}

func (m meshServerV2Adapter) IssuePeerSessionForIP(ip netip.Addr) string {
	return m.svc.IssuePeerSessionForIP(ip)
}
func (m meshServerV2Adapter) ValidPeerTokenForIP(tok string, ip netip.Addr) bool {
	return m.svc.ValidPeerTokenForIP(tok, ip)
}
func (m meshServerV2Adapter) EvaluateHostCreateCompatibility() (updater.RoomCompatibility, *updater.UpdateOffer) {
	return m.svc.EvaluateHostCreateCompatibility()
}
func (m meshServerV2Adapter) RequestPair(ip netip.Addr, name, ver, plat, arch string) (updater.PairRequestReply, error) {
	return m.svc.RequestPair(ip, name, ver, plat, arch)
}
func (m meshServerV2Adapter) PendingPairRequests() []updater.PairRequestView {
	return m.svc.PendingPairRequests()
}
func (m meshServerV2Adapter) DecidePairRequest(id string, approve bool) (updater.PairRequestView, error) {
	return m.svc.DecidePairRequest(id, approve)
}
func (m meshServerV2Adapter) CheckPairStatus(ip netip.Addr, id, secret string) (updater.PairStatusReply, error) {
	return m.svc.CheckPairStatus(ip, id, secret)
}

func TestBeforeRoomManifestPairingAndHostCreateGate(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC()
	payload := bytes.Repeat([]byte("VibeSync-U4-Signed-Pkg-"), 64)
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
		Schema: updater.PolicySchemaVersion, Publisher: updater.ExpectedPublisher, Sequence: 7,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(time.Hour).Format(time.RFC3339),
		Releases: []updater.ReleaseEntry{entry},
	})
	env := updater.SignedPolicyEnvelope{
		Algorithm: "ed25519", KeyID: "root-1",
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, polBytes)),
		Payload:   polBytes,
	}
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

	// 1. Host on v1.4.0 with NO room created yet shares signed manifest + pairing flow.
	host14 := updater.Open(updater.Config{
		Installed: version.Metadata{
			AppVersion: "1.4.0", PolicySequence: 7, Channel: "stable",
			Platform: "windows", Arch: "amd64", ProtocolVersion: "vibesync/1", MinCompatibleProtocol: "vibesync/1",
		},
		TrustStore: updater.TrustStore{
			Keys:            map[string]ed25519.PublicKey{"root-1": pub},
			AllowedAssetURL: func(*url.URL) bool { return true },
		},
		GitHub: &updater.GitHubClient{
			APIBaseURL: ghSrv.URL, Owner: updater.DefaultGitHubOwner, Repo: updater.DefaultGitHubRepo,
			HTTP: ghSrv.Client(), AllowInsecureTestHosts: true,
		},
		UpdateDir:             filepath.Join(t.TempDir(), "u14"),
		AllowLANTestLoopback:  true,
		MandatoryBlockEnabled: true,
		Now:                   func() time.Time { return now },
	})
	defer host14.Close()
	host14.CheckNow(context.Background())
	seed := filepath.Join(t.TempDir(), "14.exe")
	_ = os.WriteFile(seed, payload, 0o600)
	cp, err := host14.SeedVerifiedPackage(context.Background(), seed, entry, 7)
	if err != nil {
		t.Fatal(err)
	}

	rooms := &room.Store{}
	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), nil, meshServerV2Adapter{meshServerAdapter{svc: host14, Handler: http.NotFoundHandler()}}))
	defer srv.Close()

	// Before-room manifest returns signed metadata only (no room code, pairingRequired=true).
	mRes, err := http.Get(srv.URL + "/api/update/peer/manifest")
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	_ = json.NewDecoder(mRes.Body).Decode(&manifest)
	mRes.Body.Close()
	if mRes.StatusCode != http.StatusOK || manifest["pairingRequired"] != true || manifest["policy"] == nil {
		t.Fatalf("unexpected manifest: %d %+v", mRes.StatusCode, manifest)
	}

	// Unpaired peer still cannot read /api/update/peer/package or /api/update/pair/pending.
	for _, p := range []string{"/api/update/peer/package/" + cp.PackageID, "/api/update/pair/pending"} {
		res, _ := http.Get(srv.URL + p)
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("unauthorized GET %s expected 403, got %d", p, res.StatusCode)
		}
	}

	// Peer requests pairing BEFORE any room exists.
	reqBody := `{"peerName":"FriendPC","appVersion":"1.3.0","platform":"windows","arch":"amd64"}`
	prReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/update/pair/request", strings.NewReader(reqBody))
	prReq.Header.Set("Content-Type", "application/json")
	prReq.Header.Set("Origin", srv.URL)
	prRes, err := http.DefaultClient.Do(prReq)
	if err != nil {
		t.Fatal(err)
	}
	var pairReply updater.PairRequestReply
	_ = json.NewDecoder(prRes.Body).Decode(&pairReply)
	prRes.Body.Close()
	if prRes.StatusCode != http.StatusCreated || len(pairReply.VerifyCode) != 6 {
		t.Fatalf("pair request failed: %d %+v", prRes.StatusCode, pairReply)
	}

	// Host creates room cleanly at v1.4.0 (201) and locally approves pairing.
	cReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/create", strings.NewReader(`{"name":"Host","approval":false}`))
	cReq.Header.Set("Content-Type", "application/json")
	cReq.Header.Set("Origin", srv.URL)
	cRes, _ := http.DefaultClient.Do(cReq)
	var ownerCookie *http.Cookie
	for _, c := range cRes.Cookies() {
		if c.Name == cookieName {
			ownerCookie = c
		}
	}
	cRes.Body.Close()
	if cRes.StatusCode != http.StatusCreated || ownerCookie == nil {
		t.Fatalf("v1.4.0 host create failed: %d", cRes.StatusCode)
	}
	decReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/update/pair/decide", strings.NewReader(`{"pairId":"`+pairReply.PairID+`","approve":true}`))
	decReq.AddCookie(ownerCookie)
	decReq.Header.Set("Content-Type", "application/json")
	decReq.Header.Set("Origin", srv.URL)
	decRes, _ := http.DefaultClient.Do(decReq)
	decRes.Body.Close()
	if decRes.StatusCode != http.StatusOK {
		t.Fatalf("host pair approve failed: %d", decRes.StatusCode)
	}

	// Peer polls status with matching secret -> receives IP-bound peerToken and fetches chunk.
	stRes, _ := http.Get(srv.URL + "/api/update/pair/status?id=" + url.QueryEscape(pairReply.PairID) + "&secret=" + url.QueryEscape(pairReply.RequestSecret))
	var stReply updater.PairStatusReply
	_ = json.NewDecoder(stRes.Body).Decode(&stReply)
	stRes.Body.Close()
	if stRes.StatusCode != http.StatusOK || stReply.Status != "approved" || stReply.PeerToken == "" {
		t.Fatalf("pair status failed: %d %+v", stRes.StatusCode, stReply)
	}
	dlReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/update/peer/package/"+cp.PackageID, nil)
	dlReq.Header.Set("Authorization", "Bearer "+stReply.PeerToken)
	dlReq.Header.Set("Range", "bytes=0-63")
	dlRes, _ := http.DefaultClient.Do(dlReq)
	chunk, _ := io.ReadAll(dlRes.Body)
	dlRes.Body.Close()
	if dlRes.StatusCode != http.StatusPartialContent || !bytes.Equal(chunk, payload[:64]) {
		t.Fatalf("paired download failed: %d len=%d", dlRes.StatusCode, len(chunk))
	}

	// 2. Outdated host on v1.3.0 behind approved v1.4.0 receives 426 on POST /api/create when enforcement flag ON.
	oldHost := updater.Open(updater.Config{
		Installed: version.Metadata{
			AppVersion: "1.3.0", PolicySequence: 1, Channel: "stable",
			Platform: "windows", Arch: "amd64", ProtocolVersion: "vibesync/1", MinCompatibleProtocol: "vibesync/1",
		},
		TrustStore: updater.TrustStore{
			Keys:            map[string]ed25519.PublicKey{"root-1": pub},
			AllowedAssetURL: func(*url.URL) bool { return true },
		},
		GitHub: &updater.GitHubClient{
			APIBaseURL: ghSrv.URL, Owner: updater.DefaultGitHubOwner, Repo: updater.DefaultGitHubRepo,
			HTTP: ghSrv.Client(), AllowInsecureTestHosts: true,
		},
		UpdateDir:             filepath.Join(t.TempDir(), "u13"),
		AllowLANTestLoopback:  true,
		MandatoryBlockEnabled: true,
		Now:                   func() time.Time { return now },
	})
	defer oldHost.Close()
	oldHost.CheckNow(context.Background())
	oldSrv := httptest.NewServer(New(&room.Store{}, http.NotFoundHandler(), nil, meshServerV2Adapter{meshServerAdapter{svc: oldHost, Handler: http.NotFoundHandler()}}))
	defer oldSrv.Close()
	oldCreate, _ := http.NewRequest(http.MethodPost, oldSrv.URL+"/api/create", strings.NewReader(`{"name":"OldHost","approval":false}`))
	oldCreate.Header.Set("Content-Type", "application/json")
	oldCreate.Header.Set("Origin", oldSrv.URL)
	oldRes, _ := http.DefaultClient.Do(oldCreate)
	oldRes.Body.Close()
	if oldRes.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("outdated host create under enforcement expected 426, got %d", oldRes.StatusCode)
	}

	// 3. Client-side FetchAndVerifyPeerManifest + RequestRemotePair + PollRemotePair flow (single-host loopback).
	clientPC := updater.Open(updater.Config{
		Installed: version.Metadata{
			AppVersion: "1.3.0", PolicySequence: 1, Channel: "stable",
			Platform: "windows", Arch: "amd64", ProtocolVersion: "vibesync/1", MinCompatibleProtocol: "vibesync/1",
		},
		TrustStore: updater.TrustStore{
			Keys:            map[string]ed25519.PublicKey{"root-1": pub},
			AllowedAssetURL: func(*url.URL) bool { return true },
		},
		DownloadClient:       srv.Client(),
		UpdateDir:            filepath.Join(t.TempDir(), "u13-client"),
		AllowLANTestLoopback: true,
		Now:                  func() time.Time { return now },
	})
	defer clientPC.Close()
	mAdv, _, err := clientPC.FetchAndVerifyPeerManifest(context.Background(), srv.URL)
	if err != nil || !mAdv.HasCachedAsset || mAdv.CachedVersion != "1.4.0" {
		t.Fatalf("before-room manifest discovery failed: adv=%+v err=%v", mAdv, err)
	}
	remoteReq, err := clientPC.RequestRemotePair(context.Background(), srv.URL, "GuestLaptop")
	if err != nil || len(remoteReq.VerifyCode) != 6 {
		t.Fatalf("RequestRemotePair failed: %+v err=%v", remoteReq, err)
	}
	if _, err := host14.DecidePairRequest(remoteReq.PairID, true); err != nil {
		t.Fatal(err)
	}
	polled, err := clientPC.PollRemotePair(context.Background(), srv.URL, remoteReq.PairID, remoteReq.RequestSecret)
	if err != nil || polled.Status != "approved" || polled.PeerToken == "" {
		t.Fatalf("PollRemotePair failed: %+v err=%v", polled, err)
	}
	stLAN, err := clientPC.StageFromLANPeer(context.Background(), srv.URL, polled.PeerToken, "HostPC")
	if err != nil || stLAN.StageState != updater.StageStaged || stLAN.StagedVersion != "1.4.0" {
		t.Fatalf("paired LAN download failed: st=%+v err=%v", stLAN, err)
	}
}
