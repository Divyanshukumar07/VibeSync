package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"vibesync/internal/room"
	"vibesync/internal/updater"
	"vibesync/internal/version"
)

// UpdaterProvider exposes read-only update status, checks, staging, and safe handoff from the desktop host.
type UpdaterProvider interface {
	UpdateStatus() updater.UpdateStatus
	CheckUpdates(ctx context.Context) updater.UpdateStatus
}

type updaterActions interface {
	StageUpdate(ctx context.Context) (updater.UpdateStatus, error)
	CancelUpdateStage() updater.UpdateStatus
	InstallUpdate(ctx context.Context, confirmShutdown bool) (updater.UpdateStatus, error)
}

type updaterMesh interface {
	IssuePeerSession() string
	ValidPeerToken(token string) bool
	PeerAdvertisement() updater.PeerAdvertisement
	OpenPackageForPeer(packageID string) (*os.File, updater.CachedPackage, func(), error)
	LANRateLimit() int64
	EvaluateJoinCompatibility(req updater.JoinClientInfo) (updater.RoomCompatibility, *updater.UpdateOffer)
}

// Updater endpoints require an authenticated local owner session or verified
// desktop session (never plain localhost or LAN browser guests; SRS FR-234).
func (a api) authorizedLocalUpdater(r *http.Request) bool {
	if !isLocalHost(r) {
		return false
	}
	if a.rooms.IsOwner(owner(r)) {
		return true
	}
	return a.desktopVerified != nil && a.desktopVerified(r)
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
}

func (a api) authorizedPeer(r *http.Request, m updaterMesh) bool {
	tok := bearerToken(r)
	if tok == "" {
		return false
	}
	if m.ValidPeerToken(tok) {
		return true
	}
	return a.rooms.IsAdmittedMember(tok)
}

func (a api) updateStatus(w http.ResponseWriter, r *http.Request) {
	if !a.authorizedLocalUpdater(r) || !sameOriginRead(r) {
		fail(w, http.StatusForbidden, room.ErrDenied)
		return
	}
	if a.updater == nil {
		respond(w, http.StatusOK, updater.UpdateStatus{
			State:        updater.StateUnconfigured,
			Installed:    version.Current(),
			Source:       updater.SourceNone,
			Error:        updater.ErrNoTrustAnchor.Error(),
			RoomGateNote: "Mandatory same-version room blocking is OFF by default until production signing keys and two-machine physical LAN tests pass.",
		})
		return
	}
	respond(w, http.StatusOK, a.updater.UpdateStatus())
}

func (a api) updateCheck(w http.ResponseWriter, r *http.Request) {
	if !a.authorizedLocalUpdater(r) || !sameOrigin(r) {
		fail(w, http.StatusForbidden, room.ErrDenied)
		return
	}
	if a.updater == nil {
		fail(w, http.StatusServiceUnavailable, updater.ErrNoTrustAnchor)
		return
	}
	respond(w, http.StatusOK, a.updater.CheckUpdates(r.Context()))
}

func (a api) updateStage(w http.ResponseWriter, r *http.Request) {
	if !a.authorizedLocalUpdater(r) || !sameOrigin(r) {
		fail(w, http.StatusForbidden, room.ErrDenied)
		return
	}
	act, ok := a.updater.(updaterActions)
	if !ok {
		fail(w, http.StatusNotImplemented, updater.ErrInstallDisabled)
		return
	}
	st, err := act.StageUpdate(r.Context())
	if err != nil {
		respond(w, updaterHTTPError(err), map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, http.StatusOK, st)
}

func (a api) updateCancel(w http.ResponseWriter, r *http.Request) {
	if !a.authorizedLocalUpdater(r) || !sameOrigin(r) {
		fail(w, http.StatusForbidden, room.ErrDenied)
		return
	}
	act, ok := a.updater.(updaterActions)
	if !ok {
		fail(w, http.StatusNotImplemented, updater.ErrInstallDisabled)
		return
	}
	respond(w, http.StatusOK, act.CancelUpdateStage())
}

func (a api) updateInstall(w http.ResponseWriter, r *http.Request) {
	if !a.authorizedLocalUpdater(r) || !sameOrigin(r) {
		fail(w, http.StatusForbidden, room.ErrDenied)
		return
	}
	var body struct {
		ConfirmShutdown bool `json:"confirmShutdown"`
	}
	if !decode(w, r, &body) {
		return
	}
	act, ok := a.updater.(updaterActions)
	if !ok {
		fail(w, http.StatusNotImplemented, errors.New(updater.ErrInstallDisabled.Error()))
		return
	}
	st, err := act.InstallUpdate(r.Context(), body.ConfirmShutdown)
	if err != nil {
		respond(w, updaterHTTPError(err), map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, http.StatusAccepted, st)
}

// updatePeerSession mints a short-lived update-only bearer token for an eligible Windows
// LAN peer presenting either an active room code or an active admitted room member token.
// Update tokens grant ZERO room, movie, chat, voice, or host privileges (SRS FR-224, FR-234).
func (a api) updatePeerSession(w http.ResponseWriter, r *http.Request) {
	mesh, ok := a.updater.(updaterMesh)
	if !ok {
		fail(w, http.StatusNotImplemented, updater.ErrInstallDisabled)
		return
	}
	var body struct {
		Code       string `json:"code"`
		AppVersion string `json:"appVersion"`
		Platform   string `json:"platform"`
		Arch       string `json:"arch"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Platform != "windows" || (body.Arch != "amd64" && body.Arch != "arm64") {
		fail(w, http.StatusForbidden, updater.ErrPeerUnauthorized)
		return
	}
	tok := bearerToken(r)
	authorized := (tok != "" && a.rooms.IsAdmittedMember(tok)) || (body.Code != "" && a.rooms.MatchesCode(body.Code))
	if !authorized {
		fail(w, http.StatusForbidden, updater.ErrPeerUnauthorized)
		return
	}
	respond(w, http.StatusCreated, map[string]string{"peerToken": mesh.IssuePeerSession()})
}

func (a api) updatePeerAdvert(w http.ResponseWriter, r *http.Request) {
	mesh, ok := a.updater.(updaterMesh)
	if !ok {
		fail(w, http.StatusNotImplemented, updater.ErrInstallDisabled)
		return
	}
	if !a.authorizedPeer(r, mesh) {
		fail(w, http.StatusForbidden, updater.ErrPeerUnauthorized)
		return
	}
	respond(w, http.StatusOK, mesh.PeerAdvertisement())
}

// updatePeerPackage serves verified, non-revoked installer chunks over Range requests
// with bounded concurrency (max 2) and rate-limited writes so movie HLS/WebRTC never starve.
func (a api) updatePeerPackage(w http.ResponseWriter, r *http.Request) {
	mesh, ok := a.updater.(updaterMesh)
	if !ok {
		fail(w, http.StatusNotImplemented, updater.ErrInstallDisabled)
		return
	}
	if !a.authorizedPeer(r, mesh) {
		fail(w, http.StatusForbidden, updater.ErrPeerUnauthorized)
		return
	}
	pkgID := r.PathValue("pkgId")
	f, pkg, release, err := mesh.OpenPackageForPeer(pkgID)
	if err != nil {
		switch {
		case errors.Is(err, updater.ErrPeerRateBusy):
			w.Header().Set("Retry-After", "2")
			fail(w, http.StatusTooManyRequests, err)
		case errors.Is(err, updater.ErrPackageRevoked):
			fail(w, http.StatusGone, err)
		case errors.Is(err, updater.ErrPackageNotFound):
			fail(w, http.StatusNotFound, err)
		default:
			fail(w, http.StatusBadRequest, err)
		}
		return
	}
	defer release()
	defer f.Close()

	etag := `"` + strings.ToLower(pkg.SHA256) + `"`
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-VibeSync-SHA256", strings.ToLower(pkg.SHA256))

	start := int64(0)
	end := pkg.SizeBytes - 1
	status := http.StatusOK
	rangeHdr := r.Header.Get("Range")
	ifRange := strings.TrimSpace(r.Header.Get("If-Range"))
	if rangeHdr != "" && (ifRange == "" || ifRange == etag) {
		s, e, ok := parseSingleByteRange(rangeHdr, pkg.SizeBytes)
		if !ok {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", pkg.SizeBytes))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		start, end = s, e
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, pkg.SizeBytes))
	}
	length := end - start + 1
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	_ = copyThrottled(r.Context(), w, io.LimitReader(f, length), mesh.LANRateLimit())
}

func parseSingleByteRange(hdr string, total int64) (start, end int64, ok bool) {
	if !strings.HasPrefix(hdr, "bytes=") || strings.Contains(hdr, ",") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(hdr, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	if parts[0] == "" {
		return 0, 0, false
	}
	s, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || s < 0 || s >= total {
		return 0, 0, false
	}
	if parts[1] == "" {
		return s, total - 1, true
	}
	e, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || e < s {
		return 0, 0, false
	}
	if e >= total {
		e = total - 1
	}
	return s, e, true
}

func copyThrottled(ctx context.Context, dst io.Writer, src io.Reader, bytesPerSec int64) error {
	buf := make([]byte, 64*1024)
	start := time.Now()
	var sent int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			sent += int64(n)
			if bytesPerSec > 0 {
				want := time.Duration(sent) * time.Second / time.Duration(bytesPerSec)
				if wait := want - time.Since(start); wait > 0 {
					timer := time.NewTimer(wait)
					select {
					case <-ctx.Done():
						timer.Stop()
						return ctx.Err()
					case <-timer.C:
					}
				}
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

func updaterHTTPError(err error) int {
	switch {
	case errors.Is(err, updater.ErrActiveRoom):
		return http.StatusConflict
	case errors.Is(err, updater.ErrNoTrustAnchor), errors.Is(err, updater.ErrHelperMissing), errors.Is(err, updater.ErrInstallDisabled):
		return http.StatusNotImplemented
	default:
		return http.StatusBadRequest
	}
}
