package server

import (
	"context"
	"errors"
	"net/http"

	"vibesync/internal/room"
	"vibesync/internal/updater"
	"vibesync/internal/version"
)

// UpdaterProvider exposes read-only update status and nonblocking checks from the desktop host.
type UpdaterProvider interface {
	UpdateStatus() updater.UpdateStatus
	CheckUpdates(ctx context.Context) updater.UpdateStatus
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
			RoomGateNote: "Mandatory same-version room blocking is disabled during Phase 1 (metadata & verification only).",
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

func (a api) updateInstall(w http.ResponseWriter, r *http.Request) {
	if !a.authorizedLocalUpdater(r) || !sameOrigin(r) {
		fail(w, http.StatusForbidden, room.ErrDenied)
		return
	}
	fail(w, http.StatusNotImplemented, errors.New(updater.ErrInstallDisabled.Error()))
}
