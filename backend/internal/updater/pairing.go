package updater

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

const (
	pairRequestTTL  = 2 * time.Minute
	maxPairRequests = 8
)

var (
	ErrPairNotFound = errors.New("pairing request not found or expired")
	ErrPairDenied   = errors.New("LAN update sharing request was declined")
)

// PairRequestView is the local host UI snapshot of a pending before-room LAN sharing request.
// RequestSecret and PeerToken are NEVER exposed in this host-facing list.
type PairRequestView struct {
	PairID     string `json:"pairId"`
	PeerName   string `json:"peerName"`
	RemoteIP   string `json:"remoteIp"`
	AppVersion string `json:"appVersion"`
	Platform   string `json:"platform"`
	Arch       string `json:"arch"`
	VerifyCode string `json:"verifyCode"`
	Status     string `json:"status"` // "pending", "approved", "denied"
	ExpiresAt  string `json:"expiresAt"`
}

// PairRequestReply is returned strictly to the requesting LAN peer so it can
// display the matching verification code and poll for local host approval.
type PairRequestReply struct {
	PairID        string `json:"pairId"`
	VerifyCode    string `json:"verifyCode"`
	RequestSecret string `json:"requestSecret"`
	Status        string `json:"status"`
	ExpiresAt     string `json:"expiresAt"`
}

// PairStatusReply is returned only to the same source IP presenting the matching RequestSecret.
type PairStatusReply struct {
	PairID    string `json:"pairId"`
	Status    string `json:"status"` // "pending", "approved", "denied"
	PeerToken string `json:"peerToken,omitempty"`
}

type pairRequest struct {
	id         string
	secret     string
	peerName   string
	remoteIP   netip.Addr
	appVersion string
	platform   string
	arch       string
	verifyCode string
	status     string
	peerToken  string
	expiresAt  time.Time
}

func randomPairCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "000000"
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func randomShortID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (s *Service) prunePairRequestsLocked(now time.Time) {
	kept := s.pairRequests[:0]
	for _, pr := range s.pairRequests {
		if now.Before(pr.expiresAt) {
			kept = append(kept, pr)
		}
	}
	s.pairRequests = kept
}

// RequestPair registers a bounded, before-room LAN update pairing request bound to the caller's TCP IP.
// No downloadable package token is issued until the host user explicitly approves locally.
func (s *Service) RequestPair(remoteIP netip.Addr, peerName, appVersion, platform, arch string) (PairRequestReply, error) {
	if !remoteIP.IsValid() || platform != "windows" || (arch != "amd64" && arch != "arm64") {
		return PairRequestReply{}, ErrPeerUnauthorized
	}
	if len(peerName) > 48 {
		peerName = peerName[:48]
	}
	if peerName == "" {
		peerName = "Windows PC"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prunePairRequestsLocked(now)
	if len(s.pairRequests) >= maxPairRequests {
		return PairRequestReply{}, ErrPeerRateBusy
	}
	pr := &pairRequest{
		id:         randomShortID(),
		secret:     randomPeerToken(),
		peerName:   peerName,
		remoteIP:   remoteIP.Unmap(),
		appVersion: normalizeVer(appVersion),
		platform:   platform,
		arch:       arch,
		verifyCode: randomPairCode(),
		status:     "pending",
		expiresAt:  now.Add(pairRequestTTL),
	}
	s.pairRequests = append(s.pairRequests, pr)
	return PairRequestReply{
		PairID:        pr.id,
		VerifyCode:    pr.verifyCode,
		RequestSecret: pr.secret,
		Status:        pr.status,
		ExpiresAt:     pr.expiresAt.UTC().Format(time.RFC3339),
	}, nil
}

// PendingPairRequests returns host-safe snapshots of pending/approved pairing requests.
func (s *Service) PendingPairRequests() []PairRequestView {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prunePairRequestsLocked(s.now())
	out := make([]PairRequestView, 0, len(s.pairRequests))
	for _, pr := range s.pairRequests {
		if pr.status == "denied" {
			continue
		}
		out = append(out, PairRequestView{
			PairID:     pr.id,
			PeerName:   pr.peerName,
			RemoteIP:   pr.remoteIP.String(),
			AppVersion: pr.appVersion,
			Platform:   pr.platform,
			Arch:       pr.arch,
			VerifyCode: pr.verifyCode,
			Status:     pr.status,
			ExpiresAt:  pr.expiresAt.UTC().Format(time.RFC3339),
		})
	}
	return out
}

// DecidePairRequest records explicit local host approval or denial for a pairing request.
// Approving mints an IP-bound, short-lived, update-only peerToken (zero room/movie/admin access).
func (s *Service) DecidePairRequest(pairID string, approve bool) (PairRequestView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prunePairRequestsLocked(now)
	for _, pr := range s.pairRequests {
		if pr.id != pairID {
			continue
		}
		if approve {
			pr.status = "approved"
			if pr.peerToken == "" {
				pr.peerToken = s.issuePeerSessionLocked(pr.remoteIP, now)
			}
		} else {
			pr.status = "denied"
			pr.peerToken = ""
		}
		return PairRequestView{
			PairID:     pr.id,
			PeerName:   pr.peerName,
			RemoteIP:   pr.remoteIP.String(),
			AppVersion: pr.appVersion,
			Platform:   pr.platform,
			Arch:       pr.arch,
			VerifyCode: pr.verifyCode,
			Status:     pr.status,
			ExpiresAt:  pr.expiresAt.UTC().Format(time.RFC3339),
		}, nil
	}
	return PairRequestView{}, ErrPairNotFound
}

// CheckPairStatus returns the status (and approved IP-bound peerToken once approved)
// strictly to the original requesting IP holding the matching RequestSecret.
func (s *Service) CheckPairStatus(remoteIP netip.Addr, pairID, secret string) (PairStatusReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prunePairRequestsLocked(s.now())
	for _, pr := range s.pairRequests {
		if pr.id != pairID {
			continue
		}
		if pr.remoteIP != remoteIP.Unmap() || len(secret) != len(pr.secret) || subtle.ConstantTimeCompare([]byte(secret), []byte(pr.secret)) != 1 {
			return PairStatusReply{}, ErrPeerUnauthorized
		}
		reply := PairStatusReply{PairID: pr.id, Status: pr.status}
		if pr.status == "approved" {
			reply.PeerToken = pr.peerToken
		}
		return reply, nil
	}
	return PairStatusReply{}, ErrPairNotFound
}

// RequestRemotePair initiates a before-room pairing request against an authorized LAN peer.
func (s *Service) RequestRemotePair(ctx context.Context, peerBaseURL, peerName string) (PairRequestReply, error) {
	u, err := validateLANPeerBaseURL(peerBaseURL, s.allowInsecureLANTest())
	if err != nil {
		return PairRequestReply{}, err
	}
	if peerName == "" {
		s.mu.Lock()
		peerName = s.peerName
		s.mu.Unlock()
	}
	payload, _ := json.Marshal(map[string]string{
		"peerName":   peerName,
		"appVersion": s.installed.AppVersion,
		"platform":   s.installed.Platform,
		"arch":       s.installed.Arch,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String()+"/api/update/pair/request", bytes.NewReader(payload))
	if err != nil {
		return PairRequestReply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", u.String())
	res, err := s.lanClient().Do(req)
	if err != nil {
		return PairRequestReply{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return PairRequestReply{}, fmt.Errorf("pairing request returned HTTP %d", res.StatusCode)
	}
	var reply PairRequestReply
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply); err != nil || reply.PairID == "" {
		return PairRequestReply{}, ErrInvalidPolicy
	}
	return reply, nil
}

// PollRemotePair checks approval status for an initiated pairing request on a LAN peer.
func (s *Service) PollRemotePair(ctx context.Context, peerBaseURL, pairID, requestSecret string) (PairStatusReply, error) {
	u, err := validateLANPeerBaseURL(peerBaseURL, s.allowInsecureLANTest())
	if err != nil {
		return PairStatusReply{}, err
	}
	target := u.String() + "/api/update/pair/status?id=" + url.QueryEscape(pairID) + "&secret=" + url.QueryEscape(requestSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return PairStatusReply{}, err
	}
	res, err := s.lanClient().Do(req)
	if err != nil {
		return PairStatusReply{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return PairStatusReply{}, ErrPairNotFound
	}
	if res.StatusCode != http.StatusOK {
		return PairStatusReply{}, ErrPeerUnauthorized
	}
	var reply PairStatusReply
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply); err != nil {
		return PairStatusReply{}, ErrInvalidPolicy
	}
	return reply, nil
}
