package updater

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// cachedPolicyEnvelope preserves exact signed payload bytes on disk without
// encoding/json compacting or re-indenting whitespace inside json.RawMessage.
type cachedPolicyEnvelope struct {
	Algorithm  string `json:"algorithm"`
	KeyID      string `json:"keyId"`
	Signature  string `json:"signature"`
	PayloadB64 string `json:"payloadB64"`
}

const (
	cachedPolicyFile = "policy.json"
	cachedStateFile  = "state.json"
)

// DefaultUpdateDir returns the dedicated update metadata directory, strictly
// separated from the 512 MiB movie compatibility cache (%LOCALAPPDATA%\VibeSync\compat).
func DefaultUpdateDir() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "VibeSync", "updates")
}

// ValidateSeparateDir rejects paths overlapping the movie compatibility cache.
func ValidateSeparateDir(updateDir, movieCacheDir string) error {
	u := filepath.Clean(strings.TrimSpace(updateDir))
	if u == "" || u == "." {
		return ErrUnsafePath
	}
	if movieCacheDir != "" {
		m := filepath.Clean(movieCacheDir)
		ua, uerr := filepath.Abs(u)
		ma, merr := filepath.Abs(m)
		if uerr == nil && merr == nil {
			ul := strings.ToLower(ua)
			ml := strings.ToLower(ma)
			if ul == ml || strings.HasPrefix(ul, ml+string(os.PathSeparator)) || strings.HasPrefix(ml, ul+string(os.PathSeparator)) {
				return ErrUnsafePath
			}
		}
	}
	return nil
}

type metadataStore struct {
	dir string
}

func newMetadataStore(dir string) *metadataStore {
	return &metadataStore{dir: filepath.Clean(dir)}
}

func (s *metadataStore) loadState() LocalState {
	if s == nil || s.dir == "" {
		return LocalState{}
	}
	raw, err := readBoundedRegular(filepath.Join(s.dir, cachedStateFile), 64*1024)
	if err != nil {
		return LocalState{}
	}
	var st LocalState
	if json.Unmarshal(raw, &st) != nil {
		return LocalState{}
	}
	return st
}

func (s *metadataStore) saveState(st LocalState) error {
	if s == nil || s.dir == "" {
		return nil
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicRegular(s.dir, cachedStateFile, raw)
}

func (s *metadataStore) loadPolicy() (*SignedPolicyEnvelope, error) {
	if s == nil || s.dir == "" {
		return nil, os.ErrNotExist
	}
	raw, err := readBoundedRegular(filepath.Join(s.dir, cachedPolicyFile), MaxPolicyBytes*2)
	if err != nil {
		return nil, err
	}
	var cached cachedPolicyEnvelope
	if err := json.Unmarshal(raw, &cached); err != nil {
		return nil, err
	}
	payload, err := base64.StdEncoding.DecodeString(cached.PayloadB64)
	if err != nil || len(payload) == 0 || int64(len(payload)) > MaxPolicyBytes {
		return nil, ErrInvalidPolicy
	}
	return &SignedPolicyEnvelope{
		Algorithm: cached.Algorithm,
		KeyID:     cached.KeyID,
		Signature: cached.Signature,
		Payload:   payload,
	}, nil
}

func (s *metadataStore) savePolicy(env SignedPolicyEnvelope) error {
	if s == nil || s.dir == "" {
		return nil
	}
	cached := cachedPolicyEnvelope{
		Algorithm:  env.Algorithm,
		KeyID:      env.KeyID,
		Signature:  env.Signature,
		PayloadB64: base64.StdEncoding.EncodeToString(env.Payload),
	}
	raw, err := json.MarshalIndent(cached, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicRegular(s.dir, cachedPolicyFile, raw)
}

func readBoundedRegular(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, ErrUnsafePath
	}
	return os.ReadFile(path)
}

func writeAtomicRegular(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrUnsafePath
	}
	tmp, err := os.CreateTemp(dir, name+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	target := filepath.Join(dir, name)
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}
