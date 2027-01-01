package secure

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeTestCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, *x509.CertPool, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "VibeSync Isolated Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(48 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return ca, key, pool, caPEM
}

func makeLeaf(t *testing.T, dnsNames []string, notBefore, notAfter time.Time, ca *x509.Certificate, caKey *ecdsa.PrivateKey) (certPEM, keyPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<60))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		DNSNames:     dnsNames,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	parent := tmpl
	parentKey := key
	if ca != nil && caKey != nil {
		parent = ca
		parentKey = caKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}

func TestValidateHostnameRejectsInvalidInputs(t *testing.T) {
	valid := []string{"watch.example.com", "ROOM-1.Home.Example.ORG."}
	for _, h := range valid {
		got, err := ValidateHostname(h)
		if err != nil || !strings.Contains(got, ".") || strings.HasSuffix(got, ".") {
			t.Fatalf("expected valid hostname %q, got %q err=%v", h, got, err)
		}
	}
	invalid := []string{
		"", "localhost", "mybox.local", "192.168.1.5", "::1",
		"https://watch.example.com", "watch.example.com:8443",
		"*.example.com", "watch.example.com/room", "-bad.example.com",
		"singlelabel", "bad..example.com", "host.123",
	}
	for _, h := range invalid {
		if _, err := ValidateHostname(h); err == nil {
			t.Fatalf("expected hostname %q to be rejected", h)
		}
	}
}

func TestCertificateValidationStates(t *testing.T) {
	now := time.Now()
	ca, caKey, pool, _ := makeTestCA(t)

	// 1. Valid CA-signed certificate matching hostname.
	cPEM, kPEM := makeLeaf(t, []string{"watch.test.example"}, now.Add(-time.Hour), now.Add(30*24*time.Hour), ca, caKey)
	rep, _, err := validateCertificate("watch.test.example", cPEM, kPEM, now, pool)
	if err != nil || !rep.Trusted || !rep.HostnameMatches || rep.Expired || rep.SelfSigned {
		t.Fatalf("expected trusted cert, got %+v err=%v", rep, err)
	}

	// 2. Wrong hostname rejected.
	rep, _, _ = validateCertificate("other.test.example", cPEM, kPEM, now, pool)
	if rep.HostnameMatches || rep.Trusted {
		t.Fatalf("expected hostname mismatch, got %+v", rep)
	}

	// 3. Expired certificate rejected.
	expCert, expKey := makeLeaf(t, []string{"watch.test.example"}, now.Add(-48*time.Hour), now.Add(-time.Hour), ca, caKey)
	rep, _, _ = validateCertificate("watch.test.example", expCert, expKey, now, pool)
	if !rep.Expired || rep.Trusted {
		t.Fatalf("expected expired cert rejected, got %+v", rep)
	}

	// 4. Self-signed certificate is explicitly marked untrusted when not in system roots.
	ssCert, ssKey := makeLeaf(t, []string{"watch.test.example"}, now.Add(-time.Hour), now.Add(30*24*time.Hour), nil, nil)
	rep, _, _ = validateCertificate("watch.test.example", ssCert, ssKey, now, pool)
	if !rep.SelfSigned || rep.Trusted {
		t.Fatalf("expected self-signed cert untrusted, got %+v", rep)
	}
}

func TestProtectBytesRoundTrip(t *testing.T) {
	secret := []byte("top-secret-dns-token-and-key")
	cipher, err := protectBytes(secret)
	if err != nil {
		t.Fatal(err)
	}
	if osProtectedStorage && string(cipher) == string(secret) {
		t.Fatal("DPAPI output must not equal plaintext")
	}
	got, err := unprotectBytes(cipher)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(secret) {
		t.Fatal("unprotect round-trip mismatch")
	}
}

func TestManagerLifecycleBackupAndSecretRedaction(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ca, caKey, pool, _ := makeTestCA(t)
	certPEM, keyPEM := makeLeaf(t, []string{"watch.test.example"}, now.Add(-time.Hour), now.Add(10*24*time.Hour), ca, caKey)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"service": "VibeSync", "status": "ok"})
	})
	mgr := Open(Options{
		Dir:         dir,
		CustomRoots: pool,
		LocalIPsFn:  func() []string { return []string{"192.168.1.42"} },
		LookupIPFn:  func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.42")}, nil },
	})
	defer mgr.Close()
	mgr.SetHandler(mux)

	// Offline LAN baseline: unconfigured, zero errors.
	st := mgr.Status()
	if st.Configured || st.Ready || st.BrowserMediaReady {
		t.Fatalf("expected unconfigured baseline, got %+v", st)
	}

	// Self-signed cannot be enabled as trusted HTTPS.
	ssCert, ssKey := makeLeaf(t, []string{"watch.test.example"}, now.Add(-time.Hour), now.Add(24*time.Hour), nil, nil)
	if _, err := mgr.SaveConfig(ConfigUpdate{
		Enabled:       true,
		Hostname:      "watch.test.example",
		HTTPSPort:     18443,
		ProviderMode:  ProviderManual,
		CertChainPEM:  ssCert,
		PrivateKeyPEM: ssKey,
	}); err == nil {
		t.Fatal("expected self-signed cert enable to fail")
	}

	// Save valid cert + redacted DNS token + disable initially.
	const fakeToken = "cf_secret_token_never_expose_123"
	st, err := mgr.SaveConfig(ConfigUpdate{
		Enabled:       false,
		Hostname:      "watch.test.example",
		HTTPSPort:     18443,
		ProviderMode:  ProviderDNS01Cloudflare,
		DNSRecordNote: "LAN A record",
		CertChainPEM:  certPEM,
		PrivateKeyPEM: keyPEM,
		DNSToken:      fakeToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !st.SavedLocally || !st.HasCertificate || !st.HasPrivateKey || !st.HasDNSToken || !st.Certificate.ExpiringSoon {
		t.Fatalf("unexpected saved status: %+v", st)
	}

	// Ensure plaintext config.json and Status JSON never contain secrets.
	cfgRaw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	statusRaw, _ := json.Marshal(st)
	for _, blob := range []string{string(cfgRaw), string(statusRaw)} {
		if strings.Contains(blob, fakeToken) || strings.Contains(blob, "PRIVATE KEY") {
			t.Fatal("secret leaked into config.json or status response")
		}
	}

	// Shareable profile contains zero secrets and rejects tampered/unknown fields.
	prof := mgr.ExportProfile()
	profBytes, _ := json.Marshal(prof)
	if strings.Contains(string(profBytes), fakeToken) || strings.Contains(string(profBytes), "PRIVATE KEY") {
		t.Fatal("secret leaked into shareable profile")
	}
	if _, _, err := mgr.ApplyProfile([]byte(`{"kind":"vibesync-domain-profile","schemaVersion":1,"hostname":"watch.test.example","extraSecret":"no"}`), false); err == nil {
		t.Fatal("expected unknown field in profile to fail")
	}

	// Encrypted backup requires consent & strong passphrase, resists tampering & wrong password.
	if _, err := mgr.ExportBackup("short", true); err == nil {
		t.Fatal("expected weak passphrase rejection")
	}
	if _, err := mgr.ExportBackup("a-very-strong-passphrase-123", false); err == nil {
		t.Fatal("expected missing consent rejection")
	}
	env, err := mgr.ExportBackup("a-very-strong-passphrase-123", true)
	if err != nil {
		t.Fatal(err)
	}
	envBytes, _ := json.Marshal(env)
	if strings.Contains(string(envBytes), fakeToken) || strings.Contains(string(envBytes), "PRIVATE KEY") {
		t.Fatal("plaintext secret leaked inside encrypted backup envelope")
	}
	if _, _, err := mgr.RestoreBackup(envBytes, "wrong-passphrase-999", true); err == nil {
		t.Fatal("expected wrong passphrase rejection")
	}
	tampered := env
	tampered.Ciphertext = "AAAA" + tampered.Ciphertext[4:]
	tamperedBytes, _ := json.Marshal(tampered)
	if _, _, err := mgr.RestoreBackup(tamperedBytes, "a-very-strong-passphrase-123", true); err == nil {
		t.Fatal("expected tampered backup rejection")
	}

	// Clear and restore from valid encrypted backup into same dir (safe disabled state).
	st, err = mgr.Clear(true)
	if err != nil || st.Configured || st.HasPrivateKey || st.HasDNSToken {
		t.Fatalf("expected clear to wipe config & secrets: %+v err=%v", st, err)
	}
	prev, st, err := mgr.RestoreBackup(envBytes, "a-very-strong-passphrase-123", true)
	if err != nil || !prev.HasPrivateKey || !prev.HasDNSToken || st.Enabled || !st.HasPrivateKey {
		t.Fatalf("restore failed or auto-enabled unexpectedly: prev=%+v st=%+v err=%v", prev, st, err)
	}
}
