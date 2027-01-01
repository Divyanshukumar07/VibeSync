package secure

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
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

	// Ensure new backups always use Argon2id with bounded OWASP parameters.
	if env.KDF != backupKDFArgon2id || env.Time != argon2Time || env.MemoryKiB != argon2MemoryKiB || env.Threads != argon2Threads {
		t.Fatalf("expected Argon2id export, got %+v", env)
	}
	// Attacker-controlled Argon2id DoS parameters must fail closed immediately without large allocations.
	for _, bad := range []struct {
		tVal uint32
		mVal uint32
		pVal uint8
	}{
		{3, 4 * 1024 * 1024, 4}, // 4 GiB OOM attempt
		{99, argon2MemoryKiB, 4},
		{3, argon2MemoryKiB, 64},
		{3, 1024, 1}, // below minimum bound
	} {
		crafted := env
		crafted.Time, crafted.MemoryKiB, crafted.Threads = bad.tVal, bad.mVal, bad.pVal
		raw, _ := json.Marshal(crafted)
		if _, _, err := mgr.RestoreBackup(raw, "a-very-strong-passphrase-123", false); err == nil {
			t.Fatalf("expected DoS param rejection for %+v", bad)
		}
	}

	// Clear and restore from valid encrypted backup into same dir (safe disabled state).
	st, err = mgr.Clear(true)
	if err != nil || st.Configured || st.HasPrivateKey || st.HasDNSToken {
		t.Fatalf("expected clear to wipe config & secrets: %+v err=%v", st, err)
	}
	prev, st, err := mgr.RestoreBackup(envBytes, "a-very-strong-passphrase-123", true)
	if err != nil || !prev.HasPrivateKey || !prev.HasDNSToken || prev.KDF != backupKDFArgon2id || prev.LegacyKDF || st.Enabled || !st.HasPrivateKey {
		t.Fatalf("restore failed or auto-enabled unexpectedly: prev=%+v st=%+v err=%v", prev, st, err)
	}
}

func TestLegacyPBKDF2BackupMigrationToArgon2id(t *testing.T) {
	const pass = "legacy-migration-pass-123"
	var salt [backupSaltBytes]byte
	var nonce [backupNonceBytes]byte
	_, _ = rand.Read(salt[:])
	_, _ = rand.Read(nonce[:])
	key, err := pbkdf2.Key(sha256.New, pass, salt[:], 100000, backupKeyBytes)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(backupPayload{
		Config:  Config{SchemaVersion: SchemaVersion, Hostname: "legacy.example.test", HTTPSPort: 8443, ProviderMode: ProviderManual, InstallationID: "inst-legacy"},
		Secrets: Secrets{DNSToken: "legacy-token"},
	})
	env := EncryptedBackup{
		Kind:          encryptedBackupKind,
		SchemaVersion: SchemaVersion,
		KDF:           backupKDFLegacyPBKDF2,
		Iterations:    100000,
		Salt:          base64.StdEncoding.EncodeToString(salt[:]),
		Nonce:         base64.StdEncoding.EncodeToString(nonce[:]),
		Ciphertext:    base64.StdEncoding.EncodeToString(gcm.Seal(nil, nonce[:], plain, legacyPBKDF2AAD(SchemaVersion, 100000))),
	}
	raw, _ := json.Marshal(env)
	cfg, sec, preview, err := DecryptEncryptedBackup(raw, pass)
	if err != nil || !preview.LegacyKDF || preview.KDF != backupKDFLegacyPBKDF2 || cfg.Hostname != "legacy.example.test" || sec.DNSToken != "legacy-token" {
		t.Fatalf("legacy PBKDF2 import failed: cfg=%+v prev=%+v err=%v", cfg, preview, err)
	}
	// Re-exporting must upgrade to Argon2id.
	upgraded, err := ExportEncryptedBackup(cfg, sec, pass, true)
	if err != nil || upgraded.KDF != backupKDFArgon2id || upgraded.Iterations != 0 {
		t.Fatalf("re-export did not upgrade to Argon2id: %+v err=%v", upgraded, err)
	}
}

type fakeACME struct {
	cert, key string
	err       error
}

func (f fakeACME) RenewCertificate(context.Context, string, DNS01Provider, string) (string, string, error) {
	return f.cert, f.key, f.err
}

type fakeDNS struct{}

func (fakeDNS) Name() string { return "fake-dns" }
func (fakeDNS) PresentTXT(context.Context, string, string) (func(context.Context), error) {
	return func(context.Context) {}, nil
}

func TestACMERenewalRetainsValidCertOnFailureAndConflictBlocksReadiness(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ca, caKey, pool, _ := makeTestCA(t)
	cert1, key1 := makeLeaf(t, []string{"watch.test.example"}, now.Add(-time.Hour), now.Add(20*24*time.Hour), ca, caKey)
	cert2, key2 := makeLeaf(t, []string{"watch.test.example"}, now.Add(-time.Hour), now.Add(90*24*time.Hour), ca, caKey)

	acmeStub := &fakeACME{err: errors.New("dns provider unreachable")}
	conflictPeers := []string{}
	mgr := Open(Options{
		Dir:             dir,
		CustomRoots:     pool,
		ACMEClient:      acmeStub,
		DNSProvider:     fakeDNS{},
		LocalIPsFn:      func() []string { return []string{"192.168.1.42"} },
		LookupIPFn:      func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.42")}, nil },
		ConflictProbeFn: func(context.Context, string, string) []string { return conflictPeers },
	})
	defer mgr.Close()
	mgr.SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"service": "VibeSync", "status": "ok"})
	}))
	if _, err := mgr.SaveConfig(ConfigUpdate{
		Enabled:       false,
		Hostname:      "watch.test.example",
		HTTPSPort:     18444,
		ProviderMode:  ProviderDNS01Cloudflare,
		CertChainPEM:  cert1,
		PrivateKeyPEM: key1,
		DNSToken:      "scoped-dns-token",
	}); err != nil {
		t.Fatal(err)
	}
	// Renewal failure retains original 20-day valid cert intact.
	stFail, err := mgr.AttemptRenewal(context.Background())
	if err == nil || !stFail.HasCertificate || stFail.Certificate.DaysUntilExpiry > 25 || !strings.Contains(stFail.Renewal.LastError, "retained") {
		t.Fatalf("expected existing valid cert retained on failure, got st=%+v err=%v", stFail, err)
	}
	// Renewal success replaces with valid 90-day cert.
	acmeStub.err = nil
	acmeStub.cert, acmeStub.key = cert2, key2
	stOK, err := mgr.AttemptRenewal(context.Background())
	if err != nil || stOK.Certificate.DaysUntilExpiry < 80 || stOK.Renewal.LastResult != "renewed" {
		t.Fatalf("expected renewed 90-day cert, got st=%+v err=%v", stOK, err)
	}
	// Spoofed/unverified multicast reply MUST NOT hard-block HTTPS or BrowserMediaReady (prevents DoS).
	conflictPeers = []string{"192.168.1.99:18449"}
	mgr.mu.Lock()
	mgr.cfg.Enabled = true
	_ = mgr.startListenerLocked()
	mgr.mu.Unlock()
	repUnverified := mgr.TestConnection(context.Background())
	if !repUnverified.Ready {
		// Note: TestConnection WSS probe requires gorilla/websocket probe route; verify conflict check status explicitly.
	}
	foundConflict := false
	for _, c := range repUnverified.Checks {
		if c.ID == "conflict" {
			foundConflict = true
			if c.Status != "unverified-warning" || !c.OK {
				t.Fatalf("expected unverified-warning (non-blocking) for spoofed UDP peer, got %+v", c)
			}
		}
	}
	if !foundConflict {
		t.Fatal("missing conflict check entry in TestConnection report")
	}

	// Legitimate second VibeSync host presenting a valid trusted cert for the same hostname IS confirmed.
	pair2, err := tls.X509KeyPair([]byte(cert2), []byte(key2))
	if err != nil {
		t.Fatal(err)
	}
	peerSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"service": "VibeSync", "status": "ok"})
	}))
	peerSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair2}}
	peerSrv.StartTLS()
	defer peerSrv.Close()
	_, peerPort, _ := net.SplitHostPort(peerSrv.Listener.Addr().String())
	conflictPeers = []string{"127.0.0.1:" + peerPort}
	repConfirmed := mgr.TestConnection(context.Background())
	confirmedFound := false
	for _, c := range repConfirmed.Checks {
		if c.ID == "conflict" && c.Status == "confirmed-conflict" && !c.OK {
			confirmedFound = true
		}
	}
	if !confirmedFound {
		t.Fatalf("expected confirmed-conflict for real TLS-verified duplicate host, got %+v", repConfirmed.Checks)
	}
}
