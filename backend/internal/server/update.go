package server

import (
	"context"
	"errors"
	"net/http"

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
