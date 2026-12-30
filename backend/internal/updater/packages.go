package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	packagesSubdir             = "packages"
	packagesManifestFile       = "packages.json"
	DefaultPackageCacheMaxBytes = int64(256 * 1024 * 1024) // 256 MiB, separate from the 512 MiB movie cache
)

var (
	ErrPackageCacheFull = errors.New("update package cache limit exceeded")
	ErrPackageNotFound  = errors.New("verified update package is not available on this device")
	ErrPackageRevoked   = errors.New("update package belongs to a revoked release")
)

// CachedPackage tracks one verified immutable installer retained for offline LAN sharing (SRS FR-228).
type CachedPackage struct {
	PackageID      string `json:"packageId"`
	Version        string `json:"version"`
	Channel        string `json:"channel"`
	Platform       string `json:"platform"`
	Arch           string `json:"arch"`
	FileName       string `json:"fileName"`
	SHA256         string `json:"sha256"`
	SizeBytes      int64  `json:"sizeBytes"`
	PolicySequence uint64 `json:"policySequence"`
	StoredAt       string `json:"storedAt"`
}

// MakePackageID derives a deterministic, content-bound package identifier (no path characters).
func MakePackageID(platform, arch, rawVer, sha256Hex string) string {
	ver := normalizeVer(rawVer)
	hash := strings.ToLower(strings.TrimSpace(sha256Hex))
	if len(hash) > 12 {
		hash = hash[:12]
	}
	return fmt.Sprintf("%s-%s-%s-%s", platform, arch, ver, hash)
}

// PackagesDir returns the dedicated verified-installer cache directory inside updateDir.
func PackagesDir(updateDir string) string {
	return filepath.Join(filepath.Clean(updateDir), packagesSubdir)
}

type packageCache struct {
	dir      string
	maxBytes int64
	entries  map[string]CachedPackage
	pins     map[string]int
}

func newPackageCache(updateDir string, maxBytes int64) *packageCache {
	if maxBytes <= 0 {
		maxBytes = DefaultPackageCacheMaxBytes
	}
	pc := &packageCache{
		dir:      PackagesDir(updateDir),
		maxBytes: maxBytes,
		entries:  make(map[string]CachedPackage),
		pins:     make(map[string]int),
	}
	pc.load()
	return pc
}

func (c *packageCache) pin(packageID string) {
	if c == nil {
		return
	}
	c.pins[packageID]++
}

func (c *packageCache) unpin(packageID string, revoked map[string]Revocation) {
	if c == nil {
		return
	}
	if n := c.pins[packageID]; n <= 1 {
		delete(c.pins, packageID)
		if e, ok := c.entries[packageID]; ok {
			if _, isRev := revoked[normalizeVer(e.Version)]; isRev {
				_ = os.Remove(filepath.Join(c.dir, e.FileName))
				delete(c.entries, packageID)
				_ = c.save()
			}
		}
	} else {
		c.pins[packageID] = n - 1
	}
}

func (c *packageCache) load() {
	if c == nil || c.dir == "" {
		return
	}
	raw, err := readBoundedRegular(filepath.Join(c.dir, packagesManifestFile), 256*1024)
	if err != nil {
		return
	}
	var list []CachedPackage
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, entry := range list {
		if entry.PackageID == "" || !isSafePackageFile(entry.FileName) || !isHexSHA256(entry.SHA256) || entry.SizeBytes <= 0 {
			continue
		}
		path := filepath.Join(c.dir, entry.FileName)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != entry.SizeBytes {
			continue
		}
		c.entries[entry.PackageID] = entry
	}
}

func (c *packageCache) save() error {
	if c == nil || c.dir == "" {
		return nil
	}
	list := make([]CachedPackage, 0, len(c.entries))
	for _, e := range c.entries {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].StoredAt < list[j].StoredAt })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicRegular(c.dir, packagesManifestFile, raw)
}

func isSafePackageFile(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	return strings.EqualFold(filepath.Ext(name), ".exe")
}

func (c *packageCache) totalBytesLocked() int64 {
	var total int64
	for _, e := range c.entries {
		total += e.SizeBytes
	}
	return total
}

func (c *packageCache) stats() (count int, total int64, maxBytes int64) {
	if c == nil {
		return 0, 0, DefaultPackageCacheMaxBytes
	}
	return len(c.entries), c.totalBytesLocked(), c.maxBytes
}

func (c *packageCache) get(packageID string) (CachedPackage, string, bool) {
	if c == nil {
		return CachedPackage{}, "", false
	}
	e, ok := c.entries[packageID]
	if !ok || !isSafePackageFile(e.FileName) {
		return CachedPackage{}, "", false
	}
	path := filepath.Join(c.dir, e.FileName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != e.SizeBytes {
		delete(c.entries, packageID)
		_ = c.save()
		return CachedPackage{}, "", false
	}
	return e, path, true
}

func (c *packageCache) latestMatching(channel, platform, arch string, revoked map[string]Revocation) (CachedPackage, string, bool) {
	if c == nil {
		return CachedPackage{}, "", false
	}
	var best CachedPackage
	var bestPath string
	found := false
	for id, e := range c.entries {
		if e.Platform != platform || e.Arch != arch || !channelAllowed(channel, e.Channel) {
			continue
		}
		if _, isRev := revoked[normalizeVer(e.Version)]; isRev {
			continue
		}
		_, p, ok := c.get(id)
		if !ok {
			continue
		}
		if !found || e.PolicySequence > best.PolicySequence || (e.PolicySequence == best.PolicySequence && e.StoredAt > best.StoredAt) {
			best = e
			bestPath = p
			found = true
		}
	}
	return best, bestPath, found
}

// storeVerified moves or copies an already verified installer into the bounded package cache.
func (c *packageCache) storeVerified(
	ctx context.Context,
	srcPath string,
	entry ReleaseEntry,
	policySeq uint64,
	protectVersion string,
	requireAuth bool,
	now time.Time,
) (CachedPackage, string, error) {
	if c == nil {
		return CachedPackage{}, "", ErrUnsafePath
	}
	if entry.Asset.SizeBytes <= 0 || entry.Asset.SizeBytes > c.maxBytes {
		return CachedPackage{}, "", fmt.Errorf("%w: package exceeds %d MiB cache cap", ErrPackageCacheFull, c.maxBytes/(1024*1024))
	}
	if _, err := ValidateStagedFile(ctx, srcPath, entry.Asset.SHA256, entry.Asset.SizeBytes, requireAuth); err != nil {
		return CachedPackage{}, "", err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return CachedPackage{}, "", err
	}
	ver := normalizeVer(entry.Version)
	hash := strings.ToLower(entry.Asset.SHA256)
	pkgID := MakePackageID(entry.Platform, entry.Arch, ver, hash)
	fileName := fmt.Sprintf("%s-%s.exe", ver, hash[:12])
	dstPath := filepath.Join(c.dir, fileName)

	// Already present and valid? Just refresh metadata.
	if existing, ok := c.entries[pkgID]; ok && existing.FileName == fileName {
		if _, verr := ValidateStagedFile(ctx, dstPath, hash, entry.Asset.SizeBytes, requireAuth); verr == nil {
			if policySeq > existing.PolicySequence {
				existing.PolicySequence = policySeq
				c.entries[pkgID] = existing
				_ = c.save()
			}
			return existing, dstPath, nil
		}
	}

	c.evictForSpace(entry.Asset.SizeBytes, protectVersion, pkgID)
	if c.totalBytesLocked()+entry.Asset.SizeBytes > c.maxBytes {
		return CachedPackage{}, "", ErrPackageCacheFull
	}

	absSrc, _ := filepath.Abs(srcPath)
	absDst, _ := filepath.Abs(dstPath)
	if !strings.EqualFold(absSrc, absDst) {
		tmp, err := os.CreateTemp(c.dir, "pkg-*.tmp")
		if err != nil {
			return CachedPackage{}, "", err
		}
		tmpPath := tmp.Name()
		cleanup := true
		defer func() {
			if cleanup {
				_ = os.Remove(tmpPath)
			}
		}()
		in, err := os.Open(srcPath)
		if err != nil {
			_ = tmp.Close()
			return CachedPackage{}, "", err
		}
		_, err = io.Copy(tmp, in)
		_ = in.Close()
		if err != nil {
			_ = tmp.Close()
			return CachedPackage{}, "", err
		}
		if err := tmp.Close(); err != nil {
			return CachedPackage{}, "", err
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			return CachedPackage{}, "", err
		}
		cleanup = false
	}

	cp := CachedPackage{
		PackageID:      pkgID,
		Version:        ver,
		Channel:        entry.Channel,
		Platform:       entry.Platform,
		Arch:           entry.Arch,
		FileName:       fileName,
		SHA256:         hash,
		SizeBytes:      entry.Asset.SizeBytes,
		PolicySequence: policySeq,
		StoredAt:       now.UTC().Format(time.RFC3339Nano),
	}
	c.entries[pkgID] = cp
	if err := c.save(); err != nil {
		return CachedPackage{}, "", err
	}
	return cp, dstPath, nil
}

func (c *packageCache) evictForSpace(needed int64, protectVersion, keepID string) {
	if c.totalBytesLocked()+needed <= c.maxBytes {
		return
	}
	type candidate struct {
		id  string
		pkg CachedPackage
	}
	var cands []candidate
	for id, e := range c.entries {
		if id == keepID || c.pins[id] > 0 || normalizeVer(e.Version) == normalizeVer(protectVersion) {
			continue
		}
		cands = append(cands, candidate{id: id, pkg: e})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].pkg.StoredAt < cands[j].pkg.StoredAt })
	for _, cand := range cands {
		if c.totalBytesLocked()+needed <= c.maxBytes {
			break
		}
		_ = os.Remove(filepath.Join(c.dir, cand.pkg.FileName))
		delete(c.entries, cand.id)
	}
	// If still over budget, allow evicting unpinned old version only when room is strictly required.
	if c.totalBytesLocked()+needed > c.maxBytes {
		for id, e := range c.entries {
			if id == keepID || c.pins[id] > 0 {
				continue
			}
			_ = os.Remove(filepath.Join(c.dir, e.FileName))
			delete(c.entries, id)
			if c.totalBytesLocked()+needed <= c.maxBytes {
				break
			}
		}
	}
	_ = c.save()
}

// purgeRevoked removes unpinned cached installers whose versions are revoked by publisher policy (SRS FR-231).
// Actively transferred (pinned) packages stop being advertised immediately and are deleted once the transfer finishes.
func (c *packageCache) purgeRevoked(revocations []Revocation) int {
	if c == nil || len(revocations) == 0 {
		return 0
	}
	revMap := revocationMap(revocations)
	removed := 0
	for id, e := range c.entries {
		if _, isRev := revMap[normalizeVer(e.Version)]; isRev {
			if c.pins[id] > 0 {
				continue
			}
			_ = os.Remove(filepath.Join(c.dir, e.FileName))
			delete(c.entries, id)
			removed++
		}
	}
	if removed > 0 {
		_ = c.save()
	}
	return removed
}
