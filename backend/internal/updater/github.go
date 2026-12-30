package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// GitHubClient fetches candidate stable releases and extracts the publisher-signed
// policy file. It never treats GitHub /releases/latest, tags, drafts, or prereleases
// as an independent trust authority (SRS FR-222, FR-223, AC-139).
type GitHubClient struct {
	APIBaseURL string
	Owner      string
	Repo       string
	HTTP       *http.Client
	AllowBeta  bool
	// AllowInsecureTestHosts permits isolated local httptest endpoints during automated tests.
	AllowInsecureTestHosts bool
}

func newDefaultGitHubClient(apiBase, owner, repo string, allowBeta bool) *GitHubClient {
	if apiBase == "" {
		apiBase = DefaultGitHubAPI
	}
	if owner == "" {
		owner = DefaultGitHubOwner
	}
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	return &GitHubClient{
		APIBaseURL: strings.TrimRight(apiBase, "/"),
		Owner:      owner,
		Repo:       repo,
		AllowBeta:  allowBeta,
		HTTP: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				ResponseHeaderTimeout: 4 * time.Second,
			},
			CheckRedirect: restrictGitHubRedirect(false),
		},
	}
}

func restrictGitHubRedirect(allowTest bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if allowTest {
			return nil
		}
		if req.URL.Scheme != "https" {
			return errors.New("insecure redirect rejected")
		}
		switch strings.ToLower(req.URL.Hostname()) {
		case "api.github.com", "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com":
			return nil
		default:
			return fmt.Errorf("unexpected redirect host %q", req.URL.Hostname())
		}
	}
}

// FetchSignedPolicy queries the GitHub Releases list (not /releases/latest) and
// returns the first signed policy envelope attached to an eligible non-draft release.
// If GitHub returns 404 or no eligible release contains the policy asset, returns ErrNoReleases.
func (c *GitHubClient) FetchSignedPolicy(ctx context.Context) (*SignedPolicyEnvelope, error) {
	listURL := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=10", c.APIBaseURL, url.PathEscape(c.Owner), url.PathEscape(c.Repo))
	body, status, err := c.getBounded(ctx, listURL, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ErrNoReleases
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("GitHub releases returned HTTP %d", status)
	}
	var releases []githubRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, fmt.Errorf("%w: invalid releases JSON", ErrInvalidPolicy)
	}
	var bestPolicy *SignedPolicyEnvelope
	var bestSeq uint64
	for _, rel := range releases {
		if rel.Draft {
			continue
		}
		if rel.Prerelease && !c.AllowBeta {
			continue
		}
		for _, asset := range rel.Assets {
			if asset.Name != PolicyAssetName {
				continue
			}
			if asset.Size <= 0 || asset.Size > MaxPolicyBytes {
				continue
			}
			if !c.isAllowedPolicyURL(asset.BrowserDownloadURL) {
				return nil, ErrUntrustedAssetURL
			}
			raw, st, err := c.getBounded(ctx, asset.BrowserDownloadURL, "application/json")
			if err != nil {
				return nil, err
			}
			if st != http.StatusOK {
				return nil, fmt.Errorf("policy asset returned HTTP %d", st)
			}
			var env SignedPolicyEnvelope
			if err := json.Unmarshal(raw, &env); err != nil {
				return nil, fmt.Errorf("%w: invalid policy envelope JSON", ErrInvalidPolicy)
			}
			// Pick the highest claimed sequence across non-draft releases purely to choose
			// which signed envelope to verify; cryptographic trust is checked in VerifyEnvelope.
			var hdr struct {
				Sequence uint64 `json:"sequence"`
			}
			_ = json.Unmarshal(env.Payload, &hdr)
			if bestPolicy == nil || hdr.Sequence > bestSeq {
				copyEnv := env
				bestPolicy = &copyEnv
				bestSeq = hdr.Sequence
			}
		}
	}
	if bestPolicy == nil {
		return nil, ErrNoReleases
	}
	return bestPolicy, nil
}

func (c *GitHubClient) isAllowedPolicyURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.Fragment != "" || strings.Contains(u.Path, "..") {
		return false
	}
	if c.AllowInsecureTestHosts {
		return u.Scheme == "http" || u.Scheme == "https"
	}
	if u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "github.com") {
		return false
	}
	prefix := "/" + c.Owner + "/" + c.Repo + "/releases/download/"
	return strings.HasPrefix(u.Path, prefix)
}

func (c *GitHubClient) getBounded(ctx context.Context, rawURL, accept string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "VibeSync-Updater")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: restrictGitHubRedirect(c.AllowInsecureTestHosts)}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxPolicyBytes+1))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if int64(len(data)) > MaxPolicyBytes {
		return nil, res.StatusCode, ErrInvalidPolicy
	}
	return data, res.StatusCode, nil
}
