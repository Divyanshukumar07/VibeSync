package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"vibesync/internal/room"
	"vibesync/internal/secure"
)

type slowFakeIssuer struct {
	delay   time.Duration
	certPEM string
	keyPEM  string
}

func (s slowFakeIssuer) IssueOrRenew(ctx context.Context, req secure.ACMEIssueRequest) (secure.ACMEIssueResult, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return secure.ACMEIssueResult{}, ctx.Err()
	}
	return secure.ACMEIssueResult{
		CertChainPEM:  s.certPEM,
		PrivateKeyPEM: s.keyPEM,
		AccountKeyPEM: s.keyPEM,
		AccountURL:    "https://acme.test/acct/1",
		CertURL:       "https://acme.test/cert/1",
	}, nil
}

func makeSelfSignedCAAndLeaf(t *testing.T, host string) (pool *x509.CertPool, certPEM, keyPEM string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	pool = x509.NewCertPool()
	pool.AddCert(caCert)

	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(leafKey)
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})) +
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return pool, certPEM, keyPEM
}

func TestSecureProvisionSurvivesShortServerWriteTimeout(t *testing.T) {
	// Mock Cloudflare DNS VerifyAccess endpoint.
	cfSrv := http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{}})
		}),
	}
	cfLN, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cfSrv.Serve(cfLN) }()
	t.Cleanup(func() { _ = cfSrv.Close() })

	httpsLN, _ := net.Listen("tcp4", "127.0.0.1:0")
	httpsPort := httpsLN.Addr().(*net.TCPAddr).Port
	_ = httpsLN.Close()

	pool, certPEM, keyPEM := makeSelfSignedCAAndLeaf(t, "watch.example.com")
	mgr := secure.Open(secure.Options{
		Dir:         t.TempDir(),
		CustomRoots: pool,
		ACMEIssuer:  slowFakeIssuer{delay: 350 * time.Millisecond, certPEM: certPEM, keyPEM: keyPEM},
		CFProviderFactory: func(zoneID, token, hostname string) (*secure.CloudflareProvider, error) {
			return secure.NewCloudflareProvider(secure.CloudflareOptions{
				BaseURL: "http://" + cfLN.Addr().String() + "/client/v4",
				ZoneID:  zoneID, Token: token, AllowedHostname: hostname, RetryBase: time.Millisecond,
			})
		},
		LocalIPsFn: func() []string { return []string{"192.168.1.42"} },
		LookupIPFn: func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.42")}, nil },
	})
	defer mgr.Close()

	rooms := &room.Store{}
	handler := NewSecure(rooms, http.NotFoundHandler(), nil, mgr)
	mgr.SetHandler(handler)

	// Intentionally set WriteTimeout far shorter (120ms) than issuance delay (350ms).
	// secureProvision MUST extend its per-response write deadline so the response succeeds.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, WriteTimeout: 120 * time.Millisecond}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	base := "http://" + ln.Addr().String()
	body, _ := json.Marshal(map[string]any{
		"hostname":         "watch.example.com",
		"httpsPort":        httpsPort,
		"cloudflareZoneId": "0123456789abcdef0123456789abcdef",
		"dnsToken":         "test-write-only-tok",
		"acmeEmail":        "owner@example.com",
		"acmeStaging":      true,
	})
	req, _ := http.NewRequest(http.MethodPost, base+"/api/secure/provision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", base)

	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST /api/secure/provision aborted under short WriteTimeout: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/secure/provision, got %d", res.StatusCode)
	}
	var st secure.Status
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if !st.Ready {
		t.Fatalf("expected Ready=true after provisioning, got %+v", st)
	}
}
