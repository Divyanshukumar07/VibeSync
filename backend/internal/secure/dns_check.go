package secure

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/miekg/dns"
)

const (
	defaultPropagationTimeout = 90 * time.Second
	defaultPollingInterval    = 3 * time.Second
	defaultDNSQueryTimeout    = 5 * time.Second
	defaultIPv6QueryTimeout   = 3 * time.Second
	maxCNAMEDepth             = 8
)

var (
	defaultRecursiveIPv4 = []string{"1.1.1.1:53", "1.0.0.1:53", "8.8.8.8:53"}
	defaultRecursiveIPv6 = []string{"[2606:4700:4700::1111]:53", "[2606:4700:4700::1001]:53"}
)

// DNSResolverCheck reports non-secret timing and outcome for one DNS resolver query.
type DNSResolverCheck struct {
	Resolver  string `json:"resolver"`
	Family    string `json:"family"` // "ipv4" or "ipv6"
	Role      string `json:"role"`   // "recursive" or "authoritative"
	OK        bool   `json:"ok"`
	ElapsedMs int64  `json:"elapsedMs"`
	Detail    string `json:"detail"`
}

// DNSDiagnostics summarizes per-resolver DNS-01 propagation checks (zero secrets).
type DNSDiagnostics struct {
	FQDN      string             `json:"fqdn,omitempty"`
	ElapsedMs int64              `json:"elapsedMs"`
	Summary   string             `json:"summary"`
	Checks    []DNSResolverCheck `json:"checks"`
	CheckedAt int64              `json:"checkedAt"`
}

// DNSCheckConfig configures DNS-01 propagation verification with IPv4-first DualStack diagnostics.
type DNSCheckConfig struct {
	RecursiveIPv4       []string
	RecursiveIPv6       []string
	AuthoritativeNSPort string
	PerQueryTimeout     time.Duration
	IPv6QueryTimeout    time.Duration
	LookupAuthNS        func(ctx context.Context, fqdn string, recursive []string, timeout time.Duration) ([]string, error)
}

func (c DNSCheckConfig) withDefaults() DNSCheckConfig {
	if len(c.RecursiveIPv4) == 0 && len(c.RecursiveIPv6) == 0 {
		c.RecursiveIPv4 = defaultRecursiveIPv4
		c.RecursiveIPv6 = defaultRecursiveIPv6
	}
	if c.AuthoritativeNSPort == "" {
		c.AuthoritativeNSPort = "53"
	}
	if c.PerQueryTimeout <= 0 {
		c.PerQueryTimeout = defaultDNSQueryTimeout
	}
	if c.IPv6QueryTimeout <= 0 {
		c.IPv6QueryTimeout = defaultIPv6QueryTimeout
	}
	if c.LookupAuthNS == nil {
		c.LookupAuthNS = lookupAuthoritativeNS
	}
	return c
}

// CheckDNSPropagation verifies DNS-01 TXT propagation across both recursive and authoritative
// nameservers while tolerating IPv6-unreachable (IPv4-only) networks and recording per-resolver timings.
// Production verification is NEVER skipped: at least one IPv4/IPv6 recursive resolver AND every
// discovered authoritative nameserver must return the exact expected challenge TXT value.
func CheckDNSPropagation(ctx context.Context, fqdn, value string, rawCfg DNSCheckConfig) (bool, DNSDiagnostics, error) {
	started := time.Now()
	cfg := rawCfg.withDefaults()
	targetFQDN := dns.Fqdn(strings.ToLower(strings.TrimSpace(fqdn)))
	diag := DNSDiagnostics{
		FQDN:      dns01.UnFqdn(targetFQDN),
		CheckedAt: started.UnixMilli(),
		Checks:    []DNSResolverCheck{},
	}
	finish := func(ok bool, summary string, err error) (bool, DNSDiagnostics, error) {
		diag.ElapsedMs = time.Since(started).Milliseconds()
		diag.Summary = summary
		return ok, diag, err
	}
	if err := ctx.Err(); err != nil {
		return finish(false, "DNS check canceled: "+err.Error(), err)
	}

	// Step 1: Follow CNAME chain if present (IPv4 recursive first, IPv6 fallback).
	effectiveFQDN := resolveCNAMEChain(ctx, targetFQDN, cfg)
	if effectiveFQDN != targetFQDN {
		diag.FQDN = dns01.UnFqdn(effectiveFQDN)
	}
	if err := ctx.Err(); err != nil {
		return finish(false, "DNS check canceled during CNAME lookup: "+err.Error(), err)
	}

	// Step 2: Check IPv4 recursive resolvers independently (records elapsed ms per resolver).
	v4OK := false
	var v4Errors []string
	var reachableRecursive []string
	for _, ns := range cfg.RecursiveIPv4 {
		if err := ctx.Err(); err != nil {
			return finish(false, "DNS check canceled: "+err.Error(), err)
		}
		chk, matched, err := queryTXTSingle(ctx, effectiveFQDN, value, ns, "ipv4", "recursive", true, cfg.PerQueryTimeout)
		diag.Checks = append(diag.Checks, chk)
		if err == nil {
			reachableRecursive = append(reachableRecursive, ns)
		}
		if matched {
			v4OK = true
		} else if err != nil {
			v4Errors = append(v4Errors, fmt.Sprintf("%s: %v", ns, err))
		} else {
			v4Errors = append(v4Errors, fmt.Sprintf("%s: %s", ns, chk.Detail))
		}
	}

	// Step 3: Check IPv6 recursive resolvers separately.
	// Transport/unreachable IPv6 errors never fail an IPv4-only host when IPv4 succeeded,
	// whereas a reachable IPv6 resolver returning a stale/missing TXT answer is reported clearly.
	v6OK := false
	var v6Errors []string
	for _, ns := range cfg.RecursiveIPv6 {
		if err := ctx.Err(); err != nil {
			return finish(false, "DNS check canceled: "+err.Error(), err)
		}
		chk, matched, err := queryTXTSingle(ctx, effectiveFQDN, value, ns, "ipv6", "recursive", true, cfg.IPv6QueryTimeout)
		diag.Checks = append(diag.Checks, chk)
		if err == nil {
			reachableRecursive = append(reachableRecursive, ns)
		}
		if matched {
			v6OK = true
		} else if err != nil {
			v6Errors = append(v6Errors, fmt.Sprintf("%s: %v", ns, err))
		} else {
			v6Errors = append(v6Errors, fmt.Sprintf("%s: %s", ns, chk.Detail))
		}
	}

	if !v4OK && !v6OK {
		parts := append(append([]string{}, v4Errors...), v6Errors...)
		msg := "Waiting for recursive DNS propagation (" + strings.Join(parts, "; ") + ")"
		return finish(false, msg, errors.New(msg))
	}

	// Step 4: Discover and verify EVERY authoritative nameserver (mandatory in production).
	if len(reachableRecursive) == 0 {
		reachableRecursive = append(append([]string{}, cfg.RecursiveIPv4...), cfg.RecursiveIPv6...)
	}
	authNS, err := cfg.LookupAuthNS(ctx, effectiveFQDN, reachableRecursive, cfg.PerQueryTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return finish(false, "DNS check canceled during authoritative NS lookup: "+ctx.Err().Error(), ctx.Err())
		}
		msg := "Could not determine authoritative nameservers: " + err.Error()
		return finish(false, msg, errors.New(msg))
	}
	if len(authNS) == 0 {
		msg := "No authoritative nameservers found for " + dns01.UnFqdn(effectiveFQDN)
		return finish(false, msg, errors.New(msg))
	}

	var authErrors []string
	for _, nsHost := range authNS {
		if err := ctx.Err(); err != nil {
			return finish(false, "DNS check canceled: "+err.Error(), err)
		}
		addr := nsHost
		if _, _, serr := net.SplitHostPort(addr); serr != nil {
			addr = net.JoinHostPort(strings.TrimSuffix(nsHost, "."), cfg.AuthoritativeNSPort)
		}
		chk, matched, qerr := queryTXTSingle(ctx, effectiveFQDN, value, addr, "ipv4-first", "authoritative", false, cfg.PerQueryTimeout)
		diag.Checks = append(diag.Checks, chk)
		if !matched {
			if qerr != nil {
				authErrors = append(authErrors, fmt.Sprintf("%s: %v", nsHost, qerr))
			} else {
				authErrors = append(authErrors, fmt.Sprintf("%s: %s", nsHost, chk.Detail))
			}
		}
	}
	if len(authErrors) > 0 {
		msg := "Waiting for authoritative DNS propagation (" + strings.Join(authErrors, "; ") + ")"
		return finish(false, msg, errors.New(msg))
	}

	note := "TXT record verified on recursive and all authoritative nameservers."
	if !v6OK && len(v6Errors) > 0 {
		note = "TXT record verified via IPv4 recursive and all authoritative nameservers (IPv6 unreachable on this network)."
	}
	return finish(true, note, nil)
}

func resolveCNAMEChain(ctx context.Context, fqdn string, cfg DNSCheckConfig) string {
	cur := dns.Fqdn(fqdn)
	servers := append(append([]string{}, cfg.RecursiveIPv4...), cfg.RecursiveIPv6...)
	for i := 0; i < maxCNAMEDepth; i++ {
		if ctx.Err() != nil {
			return cur
		}
		m := new(dns.Msg)
		m.SetQuestion(cur, dns.TypeCNAME)
		m.SetEdns0(4096, false)
		m.RecursionDesired = true
		found := ""
		for _, ns := range servers {
			r, _, err := exchangeUDPFirst(ctx, m, ns, "auto", cfg.PerQueryTimeout)
			if err != nil || r == nil || r.Rcode != dns.RcodeSuccess {
				continue
			}
			for _, rr := range r.Answer {
				if cn, ok := rr.(*dns.CNAME); ok && strings.EqualFold(cn.Hdr.Name, cur) {
					found = strings.ToLower(dns.Fqdn(cn.Target))
					break
				}
			}
			break
		}
		if found == "" || found == cur {
			return cur
		}
		cur = found
	}
	return cur
}

func lookupAuthoritativeNS(ctx context.Context, fqdn string, recursive []string, timeout time.Duration) ([]string, error) {
	labels := dns.SplitDomainName(dns.Fqdn(fqdn))
	if len(labels) == 0 {
		return nil, errors.New("empty domain")
	}
	zone := ""
	for i := 0; i < len(labels); i++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		candidate := dns.Fqdn(strings.Join(labels[i:], "."))
		m := new(dns.Msg)
		m.SetQuestion(candidate, dns.TypeSOA)
		m.SetEdns0(4096, false)
		m.RecursionDesired = true
		for _, ns := range recursive {
			r, _, err := exchangeUDPFirst(ctx, m, ns, "auto", timeout)
			if err != nil || r == nil || r.Rcode != dns.RcodeSuccess {
				continue
			}
			for _, rr := range r.Answer {
				if _, ok := rr.(*dns.SOA); ok {
					zone = candidate
					break
				}
			}
			if zone != "" {
				break
			}
		}
		if zone != "" {
			break
		}
	}
	if zone == "" {
		return nil, fmt.Errorf("could not locate SOA zone apex for %s", dns01.UnFqdn(fqdn))
	}
	m := new(dns.Msg)
	m.SetQuestion(zone, dns.TypeNS)
	m.SetEdns0(4096, false)
	m.RecursionDesired = true
	var lastErr error
	for _, ns := range recursive {
		r, _, err := exchangeUDPFirst(ctx, m, ns, "auto", timeout)
		if err != nil {
			lastErr = err
			continue
		}
		var out []string
		seen := map[string]bool{}
		for _, rr := range r.Answer {
			if rec, ok := rr.(*dns.NS); ok {
				h := strings.ToLower(strings.TrimSuffix(rec.Ns, "."))
				if h != "" && !seen[h] {
					seen[h] = true
					out = append(out, h)
				}
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no NS records returned for zone %s", dns01.UnFqdn(zone))
}

func queryTXTSingle(ctx context.Context, fqdn, expectedValue, addr, family, role string, recursive bool, timeout time.Duration) (DNSResolverCheck, bool, error) {
	t0 := time.Now()
	chk := DNSResolverCheck{Resolver: addr, Family: family, Role: role}
	m := new(dns.Msg)
	m.SetQuestion(fqdn, dns.TypeTXT)
	m.SetEdns0(4096, false)
	m.RecursionDesired = recursive

	r, actualFamily, err := exchangeUDPFirst(ctx, m, addr, family, timeout)
	chk.ElapsedMs = time.Since(t0).Milliseconds()
	if actualFamily != "" {
		chk.Family = actualFamily
	}
	if err != nil {
		chk.Detail = err.Error()
		return chk, false, err
	}
	if r == nil {
		chk.Detail = "empty DNS response"
		return chk, false, errors.New(chk.Detail)
	}
	if r.Rcode != dns.RcodeSuccess {
		chk.Detail = "DNS rcode " + dns.RcodeToString[r.Rcode]
		return chk, false, nil
	}
	var found []string
	for _, rr := range r.Answer {
		txt, ok := rr.(*dns.TXT)
		if !ok {
			continue
		}
		joined := strings.Join(txt.Txt, "")
		if joined == expectedValue {
			chk.OK = true
			chk.Detail = "expected TXT record found"
			return chk, true, nil
		}
		found = append(found, joined)
	}
	if len(found) == 0 {
		chk.Detail = "no TXT records returned yet"
	} else {
		chk.Detail = fmt.Sprintf("returned %d other TXT record(s); expected challenge value missing", len(found))
	}
	return chk, false, nil
}

// exchangeUDPFirst prefers IPv4 UDP (falling back to IPv6 for hostnames if IPv4 fails,
// and retrying over TCP when a response is truncated).
func exchangeUDPFirst(ctx context.Context, m *dns.Msg, addr, family string, timeout time.Duration) (*dns.Msg, string, error) {
	stacks := []struct {
		udp, tcp, label string
	}{{"udp4", "tcp4", "ipv4"}}
	switch family {
	case "ipv6":
		stacks = []struct{ udp, tcp, label string }{{"udp6", "tcp6", "ipv6"}}
	case "ipv4":
		stacks = []struct{ udp, tcp, label string }{{"udp4", "tcp4", "ipv4"}}
	default:
		// "auto" / "ipv4-first": prefer IPv4 first, fall back to IPv6 only if IPv4 fails.
		stacks = []struct{ udp, tcp, label string }{
			{"udp4", "tcp4", "ipv4"},
			{"udp6", "tcp6", "ipv6"},
		}
	}

	var firstErr error
	for _, st := range stacks {
		if err := ctx.Err(); err != nil {
			return nil, st.label, err
		}
		udpClient := &dns.Client{Net: st.udp, Timeout: timeout}
		r, _, err := udpClient.ExchangeContext(ctx, m, addr)
		if r != nil && r.Truncated {
			tcpClient := &dns.Client{Net: st.tcp, Timeout: timeout}
			r, _, err = tcpClient.ExchangeContext(ctx, m, addr)
		}
		if err == nil {
			return r, st.label, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, stacks[0].label, firstErr
}
