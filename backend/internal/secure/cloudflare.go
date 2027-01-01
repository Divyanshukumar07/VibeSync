package secure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v5/challenge/dns01"
)

const (
	defaultCloudflareAPIBase = "https://api.cloudflare.com/client/v4"
	cfHTTPTimeout            = 15 * time.Second
	cfCleanupTimeout         = 15 * time.Second
	maxCFResponseBytes       = 256 * 1024
	cfTXTComment             = "vibesync-acme-dns01"
	cfARecordComment         = "vibesync-lan-a-record"
	cfMaxRetries             = 3
)

var (
	ErrCFAuthInvalid      = errors.New("Cloudflare API token is invalid or revoked.")
	ErrCFPermissionDenied = errors.New("Cloudflare API token lacks DNS Edit permission for this Zone ID.")
	ErrCFZoneNotFound     = errors.New("Cloudflare Zone ID was not found or is not accessible by this token.")
	ErrCFRateLimited      = errors.New("Cloudflare API rate limit reached. Wait briefly and retry.")
	ErrCFUnavailable      = errors.New("Cloudflare API is temporarily unavailable.")
	ErrCFChallengeScope        = errors.New("ACME challenge hostname does not match the configured VibeSync hostname.")
	ErrCFARecordConflict       = errors.New("Conflicting DNS records exist (CNAME, AAAA, or multiple A records). Update DNS manually in Cloudflare.")
	ErrCFPublicRecordProtected = errors.New("Refusing to overwrite a public IP A record with a private LAN IP. Use a dedicated same-Wi-Fi LAN subdomain or update Cloudflare DNS manually.")
	ErrCFARecordMissing        = errors.New("No A record exists for this hostname. Explicitly confirm creation if this is a dedicated same-Wi-Fi LAN subdomain.")
	ErrCFPrivateLANRequired    = errors.New("Confirm that this dedicated hostname is for same-Wi-Fi LAN access only before updating its A record.")
)

// CloudflareOptions configures the custom DNS Write-only Cloudflare DNS-01 provider.
// It never calls GET /zones (Zone Read is not required).
type CloudflareOptions struct {
	BaseURL         string
	ZoneID          string
	Token           string
	AllowedHostname string
	HTTPClient      *http.Client
	RetryBase       time.Duration
}

// CloudflareARecordSummary reports non-secret A-record diagnostics for LAN setup verification.
type CloudflareARecordSummary struct {
	Found        bool     `json:"found"`
	IPs          []string `json:"ips,omitempty"`
	Proxied      bool     `json:"proxied,omitempty"`
	HasPublicIP  bool     `json:"hasPublicIp,omitempty"`
	HasPrivateIP bool     `json:"hasPrivateIp,omitempty"`
	HasCNAME     bool     `json:"hasCname,omitempty"`
	HasAAAA      bool     `json:"hasAaaa,omitempty"`
	MultipleA    bool     `json:"multipleA,omitempty"`
}

// UpdateARecordOptions explicitly gates destructive or record-creating Cloudflare DNS mutations.
type UpdateARecordOptions struct {
	ConfirmPrivateLAN bool // Required acknowledgement that hostname is same-Wi-Fi LAN only
	AllowCreate       bool // Required before creating a missing A record manually
	AutoSync          bool // Background mode: never creates and never touches non-private/ambiguous records
}

func isPrivateIPv4(raw string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	return err == nil && addr.Is4() && addr.IsPrivate()
}

// CloudflareARecordUpdateResult reports the outcome of syncing a hostname's A record to a LAN IPv4 address.
type CloudflareARecordUpdateResult struct {
	Action   string   `json:"action"` // "unchanged", "updated", "created", or "skipped"
	Hostname string   `json:"hostname"`
	TargetIP string   `json:"targetIp"`
	Previous []string `json:"previousIps,omitempty"`
	Proxied  bool     `json:"proxied"`
	RecordID string   `json:"recordId,omitempty"`
}

// CloudflareProvider implements github.com/go-acme/lego/v5/challenge.Provider
// strictly using explicit Zone ID DNS record endpoints:
//   - GET    /zones/{zone_id}/dns_records
//   - POST   /zones/{zone_id}/dns_records
//   - DELETE /zones/{zone_id}/dns_records/{record_id}
type CloudflareProvider struct {
	baseURL         string
	zoneID          string
	token           string
	allowedHostname string
	client          *http.Client
	retryBase       time.Duration

	mu      sync.Mutex
	created map[string][]string
}

type cfAPIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cfDNSRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied,omitempty"`
	Comment string `json:"comment,omitempty"`
}

type cfEnvelope[T any] struct {
	Success bool         `json:"success"`
	Errors  []cfAPIError `json:"errors"`
	Result  T            `json:"result"`
}

// NewCloudflareProvider validates Zone ID and token and returns a scoped DNS-01 provider.
func NewCloudflareProvider(opts CloudflareOptions) (*CloudflareProvider, error) {
	zoneID, err := ValidateZoneID(opts.ZoneID)
	if err != nil {
		return nil, err
	}
	tok := strings.TrimSpace(opts.Token)
	if tok == "" || len(tok) > maxDNSTokenBytes || strings.ContainsAny(tok, "\r\n\t ") {
		return nil, errors.New("Enter a valid Cloudflare API token.")
	}
	allowedHost := ""
	if strings.TrimSpace(opts.AllowedHostname) != "" {
		allowedHost, err = ValidateHostname(opts.AllowedHostname)
		if err != nil {
			return nil, err
		}
	}
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = defaultCloudflareAPIBase
	}
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil, errors.New("Invalid Cloudflare API base URL.")
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfHTTPTimeout}
	}
	retryBase := opts.RetryBase
	if retryBase <= 0 {
		retryBase = 250 * time.Millisecond
	}
	return &CloudflareProvider{
		baseURL:         base,
		zoneID:          zoneID,
		token:           tok,
		allowedHostname: allowedHost,
		client:          client,
		retryBase:       retryBase,
		created:         make(map[string][]string),
	}, nil
}

// Name satisfies VibeSync's DNS01Provider interface when wrapped for legacy adapters.
func (p *CloudflareProvider) Name() string { return "cloudflare-dns-write-only" }

// PresentTXT implements VibeSync's DNS01Provider interface directly for tests/adapters.
func (p *CloudflareProvider) PresentTXT(ctx context.Context, fqdn, value string) (func(context.Context), error) {
	recordName := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fqdn), "."))
	if !strings.HasPrefix(recordName, "_acme-challenge.") {
		return nil, ErrCFChallengeScope
	}
	domain := strings.TrimPrefix(recordName, "_acme-challenge.")
	if p.allowedHostname != "" && domain != p.allowedHostname {
		return nil, ErrCFChallengeScope
	}
	recID, err := p.createTXTRecord(ctx, recordName, value)
	if err != nil {
		return nil, err
	}
	key := recordName + "\x00" + value
	p.mu.Lock()
	p.created[key] = append(p.created[key], recID)
	p.mu.Unlock()
	return func(cleanCtx context.Context) {
		// Detach from caller cancellation so cleanup still deletes this exact record after timeouts/aborts.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(cleanCtx), cfCleanupTimeout)
		defer cancel()
		_ = p.deleteRecordByID(dctx, recID)
		p.mu.Lock()
		stack := p.created[key]
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i] == recID {
				p.created[key] = append(stack[:i], stack[i+1:]...)
				break
			}
		}
		if len(p.created[key]) == 0 {
			delete(p.created, key)
		}
		p.mu.Unlock()
	}, nil
}

func (p *CloudflareProvider) validateChallengeTarget(domain, recordName string) error {
	cleanDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	cleanRec := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(recordName), "."))
	if cleanRec == "" || !strings.HasPrefix(cleanRec, "_acme-challenge.") {
		return ErrCFChallengeScope
	}
	if p.allowedHostname != "" {
		expectedRec := "_acme-challenge." + p.allowedHostname
		if cleanDomain != p.allowedHostname && cleanRec != expectedRec {
			return ErrCFChallengeScope
		}
		// Reject unexpected CNAME redirects outside the configured hostname unless
		// they still target an explicit _acme-challenge label for the configured zone.
		if cleanDomain != p.allowedHostname {
			return ErrCFChallengeScope
		}
	}
	return nil
}

// Present creates the temporary DNS-01 TXT record via Cloudflare REST API v4.
// Uses lego v5 dns01.GetChallengeInfo() to derive the exact TXT name and value.
func (p *CloudflareProvider) Present(ctx context.Context, domain, _ string, keyAuth string) error {
	info := dns01.GetChallengeInfo(ctx, domain, keyAuth)
	recordName := strings.ToLower(dns01.UnFqdn(info.EffectiveFQDN))
	if err := p.validateChallengeTarget(domain, recordName); err != nil {
		return err
	}
	recID, err := p.createTXTRecord(ctx, recordName, info.Value)
	if err != nil {
		return err
	}
	key := recordName + "\x00" + info.Value
	p.mu.Lock()
	p.created[key] = append(p.created[key], recID)
	p.mu.Unlock()
	return nil
}

// CleanUp deletes ONLY the exact TXT record created by the matching Present() call.
// Concurrent challenges and duplicate TXT values remain isolated via per-key ID stacks.
// It uses a fresh bounded context detached from caller cancellation so failed/canceled
// provisioning attempts do not strand orphaned _acme-challenge TXT records.
func (p *CloudflareProvider) CleanUp(ctx context.Context, domain, _ string, keyAuth string) error {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfCleanupTimeout)
	defer cancel()
	info := dns01.GetChallengeInfo(cleanCtx, domain, keyAuth)
	recordName := strings.ToLower(dns01.UnFqdn(info.EffectiveFQDN))
	if err := p.validateChallengeTarget(domain, recordName); err != nil {
		return err
	}
	key := recordName + "\x00" + info.Value
	var recID string
	p.mu.Lock()
	if stack := p.created[key]; len(stack) > 0 {
		recID = stack[len(stack)-1]
		if len(stack) == 1 {
			delete(p.created, key)
		} else {
			p.created[key] = stack[:len(stack)-1]
		}
	}
	p.mu.Unlock()

	if recID != "" {
		return p.deleteRecordByID(cleanCtx, recID)
	}
	// Fallback strictly scoped to VibeSync-owned comment + exact name + exact content.
	return p.deleteOwnedTXTFallback(cleanCtx, recordName, info.Value)
}

// VerifyAccess checks token validity and Zone ID DNS access using ONLY
// GET /zones/{zone_id}/dns_records (never calls GET /zones / Zone Read).
// Also returns a best-effort A record summary to warn about orange-cloud proxying or IP mismatch.
func (p *CloudflareProvider) VerifyAccess(ctx context.Context, hostname string) (CloudflareARecordSummary, error) {
	cleanHost, err := ValidateHostname(hostname)
	if err != nil {
		return CloudflareARecordSummary{}, err
	}
	// Exercise TXT query scoped to _acme-challenge.<hostname> to confirm DNS record access.
	q := url.Values{}
	q.Set("type", "TXT")
	q.Set("name", "_acme-challenge."+cleanHost)
	q.Set("per_page", "1")
	var txtResp cfEnvelope[[]cfDNSRecord]
	if err := p.doJSON(ctx, http.MethodGet, "/zones/"+p.zoneID+"/dns_records?"+q.Encode(), nil, &txtResp, false); err != nil {
		return CloudflareARecordSummary{}, err
	}
	if !txtResp.Success {
		return CloudflareARecordSummary{}, classifyCFError(http.StatusOK, txtResp.Errors)
	}

	// Best-effort read of A/CNAME/AAAA records for proxy, public-vs-private IP, and conflict diagnostics.
	aq := url.Values{}
	aq.Set("name", cleanHost)
	aq.Set("per_page", "50")
	var dnsResp cfEnvelope[[]cfDNSRecord]
	var summary CloudflareARecordSummary
	if err := p.doJSON(ctx, http.MethodGet, "/zones/"+p.zoneID+"/dns_records?"+aq.Encode(), nil, &dnsResp, false); err == nil && dnsResp.Success {
		aCount := 0
		for _, rec := range dnsResp.Result {
			if !strings.EqualFold(dns01.UnFqdn(rec.Name), cleanHost) {
				continue
			}
			switch strings.ToUpper(rec.Type) {
			case "A":
				aCount++
				summary.Found = true
				summary.IPs = append(summary.IPs, rec.Content)
				if rec.Proxied {
					summary.Proxied = true
				}
				if isPrivateIPv4(rec.Content) {
					summary.HasPrivateIP = true
				} else {
					summary.HasPublicIP = true
				}
			case "CNAME":
				summary.HasCNAME = true
			case "AAAA":
				summary.HasAAAA = true
			}
		}
		summary.MultipleA = aCount > 1
	}
	return summary, nil
}

// UpdateARecord points the configured hostname's single private-IPv4 A record to targetIP
// (DNS-only / proxied=false, TTL 120) or creates one when explicitly permitted by opts.
// Public IP A records, CNAME/AAAA conflicts, and multi-A records are ALWAYS protected and never overwritten.
func (p *CloudflareProvider) UpdateARecord(ctx context.Context, hostname, targetIP string, opts UpdateARecordOptions) (CloudflareARecordUpdateResult, error) {
	cleanHost, err := ValidateHostname(hostname)
	if err != nil {
		return CloudflareARecordUpdateResult{}, err
	}
	if p.allowedHostname != "" && cleanHost != p.allowedHostname {
		return CloudflareARecordUpdateResult{}, ErrCFChallengeScope
	}
	if !opts.ConfirmPrivateLAN {
		return CloudflareARecordUpdateResult{}, ErrCFPrivateLANRequired
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(targetIP))
	if err != nil || !addr.Is4() || !addr.IsPrivate() {
		return CloudflareARecordUpdateResult{}, errors.New("Target IP must be a valid private IPv4 LAN address.")
	}
	cleanIP := addr.String()

	q := url.Values{}
	q.Set("name", cleanHost)
	q.Set("per_page", "50")
	var list cfEnvelope[[]cfDNSRecord]
	if err := p.doJSON(ctx, http.MethodGet, "/zones/"+p.zoneID+"/dns_records?"+q.Encode(), nil, &list, false); err != nil {
		return CloudflareARecordUpdateResult{}, err
	}
	if !list.Success {
		return CloudflareARecordUpdateResult{}, classifyCFError(http.StatusOK, list.Errors)
	}
	var matches []cfDNSRecord
	for _, rec := range list.Result {
		if !strings.EqualFold(dns01.UnFqdn(rec.Name), cleanHost) {
			continue
		}
		switch strings.ToUpper(rec.Type) {
		case "CNAME", "AAAA":
			return CloudflareARecordUpdateResult{}, ErrCFARecordConflict
		case "A":
			matches = append(matches, rec)
		}
	}
	if len(matches) > 1 {
		return CloudflareARecordUpdateResult{}, ErrCFARecordConflict
	}
	if len(matches) == 1 {
		existing := matches[0]
		// Never overwrite a public/non-private A record with a private RFC1918 LAN IP
		// in either manual or automatic mode — protects remote-access and public websites.
		if !isPrivateIPv4(existing.Content) {
			if opts.AutoSync {
				return CloudflareARecordUpdateResult{
					Action:   "skipped",
					Hostname: cleanHost,
					TargetIP: cleanIP,
					Previous: []string{existing.Content},
					Proxied:  existing.Proxied,
					RecordID: existing.ID,
				}, nil
			}
			return CloudflareARecordUpdateResult{}, ErrCFPublicRecordProtected
		}
		if existing.Content == cleanIP && !existing.Proxied {
			return CloudflareARecordUpdateResult{
				Action:   "unchanged",
				Hostname: cleanHost,
				TargetIP: cleanIP,
				Previous: []string{existing.Content},
				Proxied:  false,
				RecordID: existing.ID,
			}, nil
		}
		cleanID := strings.TrimSpace(existing.ID)
		if cleanID == "" || strings.ContainsAny(cleanID, "/\\?# ") {
			return CloudflareARecordUpdateResult{}, errors.New("Invalid Cloudflare DNS record ID.")
		}
		payload := map[string]any{
			"type":    "A",
			"name":    cleanHost,
			"content": cleanIP,
			"ttl":     120,
			"proxied": false,
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return CloudflareARecordUpdateResult{}, err
		}
		var resp cfEnvelope[cfDNSRecord]
		if err := p.doJSON(ctx, http.MethodPatch, "/zones/"+p.zoneID+"/dns_records/"+url.PathEscape(cleanID), body, &resp, true); err != nil {
			return CloudflareARecordUpdateResult{}, err
		}
		if !resp.Success {
			return CloudflareARecordUpdateResult{}, classifyCFError(http.StatusOK, resp.Errors)
		}
		return CloudflareARecordUpdateResult{
			Action:   "updated",
			Hostname: cleanHost,
			TargetIP: cleanIP,
			Previous: []string{existing.Content},
			Proxied:  false,
			RecordID: existing.ID,
		}, nil
	}
	if opts.AutoSync {
		return CloudflareARecordUpdateResult{
			Action:   "skipped",
			Hostname: cleanHost,
			TargetIP: cleanIP,
		}, nil
	}
	if !opts.AllowCreate {
		return CloudflareARecordUpdateResult{}, ErrCFARecordMissing
	}
	payload := map[string]any{
		"type":    "A",
		"name":    cleanHost,
		"content": cleanIP,
		"ttl":     120,
		"proxied": false,
		"comment": cfARecordComment,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return CloudflareARecordUpdateResult{}, err
	}
	var resp cfEnvelope[cfDNSRecord]
	if err := p.doJSON(ctx, http.MethodPost, "/zones/"+p.zoneID+"/dns_records", body, &resp, true); err != nil {
		return CloudflareARecordUpdateResult{}, err
	}
	if !resp.Success || resp.Result.ID == "" {
		return CloudflareARecordUpdateResult{}, classifyCFError(http.StatusOK, resp.Errors)
	}
	return CloudflareARecordUpdateResult{
		Action:   "created",
		Hostname: cleanHost,
		TargetIP: cleanIP,
		Proxied:  false,
		RecordID: resp.Result.ID,
	}, nil
}

func (p *CloudflareProvider) createTXTRecord(ctx context.Context, recordName, value string) (string, error) {
	payload := map[string]any{
		"type":    "TXT",
		"name":    recordName,
		"content": value,
		"ttl":     60,
		"comment": cfTXTComment,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	var resp cfEnvelope[cfDNSRecord]
	if err := p.doJSON(ctx, http.MethodPost, "/zones/"+p.zoneID+"/dns_records", body, &resp, true); err != nil {
		return "", err
	}
	if !resp.Success || resp.Result.ID == "" {
		return "", classifyCFError(http.StatusOK, resp.Errors)
	}
	return resp.Result.ID, nil
}

func (p *CloudflareProvider) deleteRecordByID(ctx context.Context, recordID string) error {
	cleanID := strings.TrimSpace(recordID)
	if cleanID == "" || strings.ContainsAny(cleanID, "/\\?# ") {
		return errors.New("Invalid Cloudflare DNS record ID.")
	}
	var resp cfEnvelope[struct {
		ID string `json:"id"`
	}]
	err := p.doJSON(ctx, http.MethodDelete, "/zones/"+p.zoneID+"/dns_records/"+url.PathEscape(cleanID), nil, &resp, true)
	if errors.Is(err, ErrCFZoneNotFound) {
		// Record already deleted.
		return nil
	}
	return err
}

func (p *CloudflareProvider) deleteOwnedTXTFallback(ctx context.Context, recordName, value string) error {
	q := url.Values{}
	q.Set("type", "TXT")
	q.Set("name", recordName)
	q.Set("content", value)
	q.Set("per_page", "20")
	var list cfEnvelope[[]cfDNSRecord]
	if err := p.doJSON(ctx, http.MethodGet, "/zones/"+p.zoneID+"/dns_records?"+q.Encode(), nil, &list, true); err != nil {
		return err
	}
	if !list.Success {
		return classifyCFError(http.StatusOK, list.Errors)
	}
	var firstErr error
	for _, rec := range list.Result {
		// Never delete unrelated TXT records or A records.
		if rec.Type != "TXT" || !strings.EqualFold(dns01.UnFqdn(rec.Name), recordName) || rec.Content != value || rec.Comment != cfTXTComment {
			continue
		}
		if err := p.deleteRecordByID(ctx, rec.ID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (p *CloudflareProvider) doJSON(ctx context.Context, method, path string, body []byte, out any, allowRetry bool) error {
	attempts := 1
	if allowRetry {
		attempts = cfMaxRetries
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var reader io.Reader
		if len(body) > 0 {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, reader)
		if err != nil {
			return redactSecrets(err.Error(), p.token)
		}
		req.Header.Set("Authorization", "Bearer "+p.token)
		req.Header.Set("Accept", "application/json")
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := p.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%w", ErrCFUnavailable)
			if attempt+1 < attempts && waitBackoff(ctx, p.retryBase<<attempt) == nil {
				continue
			}
			return lastErr
		}
		raw, rerr := io.ReadAll(io.LimitReader(res.Body, maxCFResponseBytes+1))
		_ = res.Body.Close()
		if rerr != nil || len(raw) > maxCFResponseBytes {
			return errors.New("Cloudflare API response was unreadable or exceeded the size limit.")
		}
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			var parsed cfEnvelope[json.RawMessage]
			_ = json.Unmarshal(raw, &parsed)
			lastErr = classifyCFError(res.StatusCode, parsed.Errors)
			if attempt+1 < attempts {
				delay := p.retryBase << attempt
				if ra := parseRetryAfter(res.Header.Get("Retry-After")); ra > 0 && ra <= 5*time.Second {
					delay = ra
				}
				if waitBackoff(ctx, delay) == nil {
					continue
				}
			}
			return lastErr
		}
		if res.StatusCode >= 400 {
			var parsed cfEnvelope[json.RawMessage]
			_ = json.Unmarshal(raw, &parsed)
			return classifyCFError(res.StatusCode, parsed.Errors)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				return errors.New("Cloudflare API returned invalid JSON.")
			}
		}
		return nil
	}
	return lastErr
}

func classifyCFError(status int, apiErrs []cfAPIError) error {
	for _, e := range apiErrs {
		switch e.Code {
		case 10000:
			return ErrCFPermissionDenied
		case 9103, 9109, 6003, 6111:
			return ErrCFAuthInvalid
		case 7003, 81044:
			return ErrCFZoneNotFound
		}
	}
	switch status {
	case http.StatusUnauthorized:
		return ErrCFAuthInvalid
	case http.StatusForbidden:
		return ErrCFPermissionDenied
	case http.StatusNotFound:
		return ErrCFZoneNotFound
	case http.StatusTooManyRequests:
		return ErrCFRateLimited
	default:
		if status >= 500 {
			return ErrCFUnavailable
		}
		return ErrCFPermissionDenied
	}
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func waitBackoff(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// WaitForPropagation polls check until it returns true, context expires, or timeout elapses.
func WaitForPropagation(ctx context.Context, fqdn, value string, check func(context.Context, string, string) (bool, error), timeout, interval time.Duration) error {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		ok, err := check(pctx, fqdn, value)
		if ok {
			return nil
		}
		if err != nil && pctx.Err() != nil {
			return fmt.Errorf("DNS propagation timed out for %s: %w", dns01.UnFqdn(fqdn), err)
		}
		if werr := waitBackoff(pctx, interval); werr != nil {
			if err != nil {
				return fmt.Errorf("DNS propagation timed out for %s: %w", dns01.UnFqdn(fqdn), err)
			}
			return fmt.Errorf("DNS propagation timed out for %s", dns01.UnFqdn(fqdn))
		}
	}
}

func redactSecrets(msg string, secrets ...string) error {
	out := msg
	for _, s := range secrets {
		if s != "" {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	return errors.New(out)
}

func isCFAuthOrPermissionError(err error) bool {
	return errors.Is(err, ErrCFAuthInvalid) || errors.Is(err, ErrCFPermissionDenied)
}
