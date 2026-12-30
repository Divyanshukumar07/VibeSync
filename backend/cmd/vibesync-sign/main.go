// Command vibesync-sign is an offline publisher tool for generating Ed25519
// release-signing keys outside the repo and signing vibesync-release-policy.json.
// Never store generated private keys inside the VibeSync repository.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vibesync/internal/updater"
)

func main() {
	initKey := flag.Bool("init-key", false, "generate a new Ed25519 signing keypair OUTSIDE the repository")
	keyID := flag.String("key-id", "", "publisher key ID (e.g. root-2026-1)")
	privPath := flag.String("priv", "", "path to base64 Ed25519 private key file (or set VIBESYNC_ED25519_KEY_B64)")
	pubOut := flag.String("pub-out", "", "path to write base64 Ed25519 public key JSON map when using -init-key")
	policyIn := flag.String("in", "", "unsigned ReleasePolicy JSON input")
	assetPath := flag.String("asset", "", "optional installer file to compute and enforce SHA-256 + sizeBytes on the matching release")
	outPath := flag.String("out", "", "signed vibesync-release-policy.json output path")
	flag.Parse()

	if *initKey {
		if *keyID == "" || *privPath == "" || *pubOut == "" {
			fatalf("-init-key requires -key-id, -priv, and -pub-out")
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			fatalf("generate key: %v", err)
		}
		if err := writePrivate(*privPath, []byte(base64.StdEncoding.EncodeToString(priv))); err != nil {
			fatalf("write private key: %v", err)
		}
		pubMap, _ := json.MarshalIndent(map[string]string{*keyID: base64.StdEncoding.EncodeToString(pub)}, "", "  ")
		if err := os.WriteFile(*pubOut, pubMap, 0o644); err != nil {
			fatalf("write public key: %v", err)
		}
		fmt.Printf("Generated keyId=%s (private key saved to %s, public map saved to %s)\n", *keyID, *privPath, *pubOut)
		return
	}

	if *keyID == "" || *policyIn == "" || *outPath == "" {
		fatalf("signing requires -key-id, -in, and -out (plus -priv or VIBESYNC_ED25519_KEY_B64)")
	}
	privB64 := strings.TrimSpace(os.Getenv("VIBESYNC_ED25519_KEY_B64"))
	if privB64 == "" && *privPath != "" {
		raw, err := os.ReadFile(*privPath)
		if err != nil {
			fatalf("read private key: %v", err)
		}
		privB64 = strings.TrimSpace(string(raw))
	}
	privBytes, err := base64.StdEncoding.DecodeString(privB64)
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		fatalf("invalid Ed25519 private key (expected base64 %d bytes)", ed25519.PrivateKeySize)
	}
	priv := ed25519.PrivateKey(privBytes)
	pub := priv.Public().(ed25519.PublicKey)

	rawIn, err := os.ReadFile(*policyIn)
	if err != nil {
		fatalf("read policy input: %v", err)
	}
	rawIn = bytes.TrimPrefix(rawIn, []byte{0xef, 0xbb, 0xbf})
	var policy updater.ReleasePolicy
	if err := json.Unmarshal(rawIn, &policy); err != nil {
		fatalf("parse policy: %v", err)
	}
	if *assetPath != "" {
		hashHex, size, err := fileSHA256(*assetPath)
		if err != nil {
			fatalf("hash asset: %v", err)
		}
		base := filepath.Base(*assetPath)
		matched := false
		for i := range policy.Releases {
			if policy.Releases[i].Asset.Name == base {
				policy.Releases[i].Asset.SHA256 = hashHex
				policy.Releases[i].Asset.SizeBytes = size
				matched = true
			}
		}
		if !matched {
			fatalf("no release entry matched asset filename %q", base)
		}
	}
	payload, err := json.Marshal(policy)
	if err != nil {
		fatalf("marshal policy: %v", err)
	}
	sig := ed25519.Sign(priv, payload)
	env := updater.SignedPolicyEnvelope{
		Algorithm: "ed25519",
		KeyID:     *keyID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Payload:   payload,
	}
	// Self-verify signed envelope before writing output.
	ts := updater.TrustStore{Keys: map[string]ed25519.PublicKey{*keyID: pub}}
	if _, err := ts.VerifyEnvelope(env, updater.LocalState{}, time.Now().UTC(), false); err != nil {
		fatalf("self-verification failed: %v", err)
	}
	outBytes, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		fatalf("marshal envelope: %v", err)
	}
	if err := os.WriteFile(*outPath, outBytes, 0o644); err != nil {
		fatalf("write signed policy: %v", err)
	}
	fmt.Printf("Signed and verified policy keyId=%s seq=%d -> %s\n", *keyID, policy.Sequence, *outPath)
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
