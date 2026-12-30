package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vibesync/internal/version"
)

const (
	stagingSubdir      = "staging"
	stagedSubdir       = "staged"
	helperSubdir       = "helper"
	handoffFileName    = "handoff.json"
	installResultFile  = "install-result.json"
	installLogFileName = "install.log"
	diskHeadroomBytes  = uint64(64 * 1024 * 1024)
)

// MinRequiredDiskBytes enforces room for both the staged installer and installation expansion.
func MinRequiredDiskBytes(assetSize int64) uint64 {
	if assetSize <= 0 {
		return diskHeadroomBytes
	}
	return uint64(assetSize)*2 + diskHeadroomBytes
}

// StageDir returns the absolute staging subdirectory inside updateDir.
func StageDir(updateDir string) string { return filepath.Join(filepath.Clean(updateDir), stagingSubdir) }

// StagedDir returns the absolute verified-package directory inside updateDir.
func StagedDir(updateDir string) string { return filepath.Join(filepath.Clean(updateDir), stagedSubdir) }

// HelperDir returns the temp helper directory so installers can overwrite the installed helper.
func HelperDir(updateDir string) string { return filepath.Join(filepath.Clean(updateDir), helperSubdir) }

// ResultPath returns the install-result JSON file written by vibesync-updater.exe.
func ResultPath(updateDir string) string {
	return filepath.Join(filepath.Clean(updateDir), installResultFile)
}

func cleanupOldHelpers(updateDir string) {
	dir := HelperDir(updateDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "vibesync-updater-") {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}

func loadInstallResult(updateDir string) *InstallResult {
	raw, err := readBoundedRegular(ResultPath(updateDir), 64*1024)
	if err != nil {
		return nil
	}
	var res InstallResult
	if json.Unmarshal(raw, &res) != nil {
		return nil
	}
	return &res
}

// SaveInstallResult writes the updater helper outcome atomically.
func SaveInstallResult(path string, res InstallResult) error {
	if res.Timestamp == "" {
		res.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	raw, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicRegular(filepath.Dir(path), filepath.Base(path), raw)
}

// LoadAndValidateHandoff strictly parses and checks a handoff JSON specification.
func LoadAndValidateHandoff(path string) (HandoffSpec, error) {
	raw, err := readBoundedRegular(path, 64*1024)
	if err != nil {
		return HandoffSpec{}, err
	}
	var spec HandoffSpec
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return HandoffSpec{}, err
	}
	if !filepath.IsAbs(spec.InstallerPath) || !filepath.IsAbs(spec.StagedDir) || !filepath.IsAbs(spec.InstallDir) || !filepath.IsAbs(spec.ResultPath) {
		return HandoffSpec{}, ErrUnsafePath
	}
	if strings.ToLower(filepath.Ext(spec.InstallerPath)) != ".exe" {
		return HandoffSpec{}, ErrUnsafePath
	}
	cleanInstaller := filepath.Clean(spec.InstallerPath)
	cleanStaged := filepath.Clean(spec.StagedDir)
	rel, err := filepath.Rel(cleanStaged, cleanInstaller)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return HandoffSpec{}, ErrUnsafePath
	}
	if !isHexSHA256(spec.ExpectedSHA256) || spec.ExpectedSizeBytes <= 0 {
		return HandoffSpec{}, ErrInvalidPolicy
	}
	if _, err := version.ParseSemVer(spec.ExpectedVersion); err != nil {
		return HandoffSpec{}, ErrInvalidPolicy
	}
	if spec.AppExeName == "" || strings.ContainsAny(spec.AppExeName, `/\`) || strings.Contains(spec.AppExeName, "..") {
		return HandoffSpec{}, ErrUnsafePath
	}
	spec.InstallerPath = cleanInstaller
	spec.StagedDir = cleanStaged
	spec.InstallDir = filepath.Clean(spec.InstallDir)
	return spec, nil
}

// ValidateStagedFile verifies existence, regular-file safety, exact size, SHA-256, and optional Authenticode.
func ValidateStagedFile(ctx context.Context, path, expectedSHA256 string, expectedSize int64, requireAuth bool) (AuthenticodeInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return AuthenticodeInfo{}, err
	}
	if !info.Mode().IsRegular() {
		return AuthenticodeInfo{}, ErrUnsafePath
	}
	if info.Size() != expectedSize {
		return AuthenticodeInfo{}, ErrSizeMismatch
	}
	f, err := os.Open(path)
	if err != nil {
		return AuthenticodeInfo{}, err
	}
	if err := VerifyAssetDigest(f, expectedSHA256, expectedSize); err != nil {
		_ = f.Close()
		return AuthenticodeInfo{}, err
	}
	_ = f.Close()
	return requireAuthenticodeIfNeeded(ctx, path, requireAuth)
}

func (s *Service) downloadAndStage(ctx context.Context, target ReleaseEntry, diskFree func(string) (uint64, error)) (string, AuthenticodeInfo, error) {
	if s.store == nil {
		return "", AuthenticodeInfo{}, ErrUnsafePath
	}
	u, err := url.Parse(strings.TrimSpace(target.Asset.URL))
	if err != nil {
		return "", AuthenticodeInfo{}, ErrUntrustedAssetURL
	}
	if s.trust.AllowedAssetURL != nil {
		if !s.trust.AllowedAssetURL(u) {
			return "", AuthenticodeInfo{}, ErrUntrustedAssetURL
		}
	} else if u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "github.com") || !strings.HasPrefix(u.Path, "/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/") {
		return "", AuthenticodeInfo{}, ErrUntrustedAssetURL
	}

	stageDir := StageDir(s.store.dir)
	finalDir := StagedDir(s.store.dir)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return "", AuthenticodeInfo{}, err
	}
	if err := os.MkdirAll(finalDir, 0o700); err != nil {
		return "", AuthenticodeInfo{}, err
	}

	if diskFree != nil {
		freeBytes, derr := diskFree(stageDir)
		if derr == nil && freeBytes < MinRequiredDiskBytes(target.Asset.SizeBytes) {
			return "", AuthenticodeInfo{}, fmt.Errorf("%w: need %d MiB free", ErrLowDiskSpace, MinRequiredDiskBytes(target.Asset.SizeBytes)/(1024*1024))
		}
	}

	finalName := fmt.Sprintf("%s-%s.exe", normalizeVer(target.Version), strings.ToLower(target.Asset.SHA256[:12]))
	finalPath := filepath.Join(finalDir, finalName)
	if auth, verr := ValidateStagedFile(ctx, finalPath, target.Asset.SHA256, target.Asset.SizeBytes, s.requireAuthenticode); verr == nil {
		return finalPath, auth, nil
	}

	partFile, err := os.CreateTemp(stageDir, "download-*.part")
	if err != nil {
		return "", AuthenticodeInfo{}, err
	}
	partPath := partFile.Name()
	cleanupPart := true
	defer func() {
		if cleanupPart {
			_ = os.Remove(partPath)
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.Asset.URL, nil)
	if err != nil {
		_ = partFile.Close()
		return "", AuthenticodeInfo{}, err
	}
	req.Header.Set("User-Agent", "VibeSync-Updater")
	client := s.downloadClient
	if client == nil {
		client = &http.Client{
			Timeout:       10 * time.Minute,
			CheckRedirect: restrictGitHubRedirect(s.github != nil && s.github.AllowInsecureTestHosts),
		}
	}
	res, err := client.Do(req)
	if err != nil {
		_ = partFile.Close()
		if errors.Is(err, context.Canceled) {
			return "", AuthenticodeInfo{}, ErrDownloadCancelled
		}
		return "", AuthenticodeInfo{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_ = partFile.Close()
		return "", AuthenticodeInfo{}, fmt.Errorf("installer download returned HTTP %d", res.StatusCode)
	}

	buf := make([]byte, 32*1024)
	var written int64
	limit := target.Asset.SizeBytes + 1
	for {
		if ctx.Err() != nil {
			_ = partFile.Close()
			return "", AuthenticodeInfo{}, ErrDownloadCancelled
		}
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > limit {
				_ = partFile.Close()
				return "", AuthenticodeInfo{}, ErrSizeMismatch
			}
			if _, werr := partFile.Write(buf[:n]); werr != nil {
				_ = partFile.Close()
				return "", AuthenticodeInfo{}, werr
			}
			s.mu.Lock()
			s.status.DownloadedBytes = written
			s.status.TotalBytes = target.Asset.SizeBytes
			s.mu.Unlock()
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = partFile.Close()
			if errors.Is(rerr, context.Canceled) {
				return "", AuthenticodeInfo{}, ErrDownloadCancelled
			}
			return "", AuthenticodeInfo{}, rerr
		}
	}
	if err := partFile.Close(); err != nil {
		return "", AuthenticodeInfo{}, err
	}

	s.mu.Lock()
	s.status.StageState = StageVerifying
	s.mu.Unlock()

	auth, err := ValidateStagedFile(ctx, partPath, target.Asset.SHA256, target.Asset.SizeBytes, s.requireAuthenticode)
	if err != nil {
		return "", auth, err
	}
	if err := os.Rename(partPath, finalPath); err != nil {
		return "", auth, err
	}
	cleanupPart = false
	return finalPath, auth, nil
}
