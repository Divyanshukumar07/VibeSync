package server

import (
	"context"
	"net/http"
	"time"

	"vibesync/internal/room"
	"vibesync/internal/secure"
)

const (
	maxSecureConfigReqBytes  = 128 * 1024
	maxSecureProfileReqBytes = 24 * 1024
	maxSecureBackupReqBytes  = 160 * 1024
)

func (a api) allowSecureAdmin(r *http.Request) bool {
	if r.TLS != nil || !isLocalHost(r) {
		return false
	}
	if a.desktopRead != nil && a.desktopRead(r) {
		return true
	}
	if a.rooms.IsOwner(owner(r)) {
		return true
	}
	if a.desktopVerified != nil {
		return false
	}
	activeRoom, _ := a.rooms.ActiveState()
	return !activeRoom
}

func (a api) allowSecureWrite(r *http.Request) bool {
	if r.TLS != nil || !isLocalHost(r) || !sameOrigin(r) {
		return false
	}
	if a.desktopVerified != nil && a.desktopVerified(r) {
		return true
	}
	if a.rooms.IsOwner(owner(r)) {
		return true
	}
	if a.desktopVerified != nil {
		return false
	}
	activeRoom, _ := a.rooms.ActiveState()
	return !activeRoom
}

func (a api) secureStatus(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureAdmin(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		respond(w, 200, secure.Status{HTTPSAddresses: []string{}})
		return
	}
	respond(w, 200, a.secure.Status())
}

func (a api) secureConfig(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var upd secure.ConfigUpdate
	if !decodeWithLimit(w, r, &upd, maxSecureConfigReqBytes) {
		return
	}
	st, err := a.secure.SaveConfig(upd)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, 200, st)
}

func (a api) secureToggle(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Enabled == nil {
		fail(w, 400, room.ErrAction)
		return
	}
	st, err := a.secure.SetEnabled(*body.Enabled)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, 200, st)
}

func (a api) secureRenew(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	// Extend write deadline beyond HTTPServer's 15s default and bind to app lifecycle
	// so browser tab refreshes cannot abort an in-flight ACME renewal mid-order.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(4 * time.Minute))
	ctx, cancel := context.WithTimeout(a.secure.LifecycleContext(), 3*time.Minute+30*time.Second)
	defer cancel()
	st, err := a.secure.AttemptRenewal(ctx)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, 200, st)
}

func (a api) secureVerifyCloudflare(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var req secure.CloudflareVerifyRequest
	if !decodeWithLimit(w, r, &req, 8192) {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(45 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := a.secure.VerifyCloudflare(ctx, req)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "result": res})
		return
	}
	respond(w, 200, res)
}

func (a api) secureSyncDNS(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var req secure.SyncARecordRequest
	if !decodeWithLimit(w, r, &req, 8192) {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(45 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := a.secure.SyncARecord(ctx, req)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "result": res})
		return
	}
	respond(w, 200, res)
}

func (a api) secureProvision(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var req secure.ProvisionRequest
	if !decodeWithLimit(w, r, &req, 8192) {
		return
	}
	// Extend write deadline beyond HTTPServer's 15s default and detach from transient client
	// HTTP disconnects while still honoring app shutdown via LifecycleContext().
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(4 * time.Minute))
	ctx, cancel := context.WithTimeout(a.secure.LifecycleContext(), 3*time.Minute+30*time.Second)
	defer cancel()
	st, err := a.secure.ProvisionAndEnableHTTPS(ctx, req)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, 200, st)
}

func (a api) secureTest(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(45 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	respond(w, 200, a.secure.TestConnection(ctx))
}

func (a api) secureClear(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var body struct {
		ClearSecrets bool `json:"clearSecrets"`
	}
	if !decode(w, r, &body) {
		return
	}
	st, err := a.secure.Clear(body.ClearSecrets)
	if err != nil {
		fail(w, 500, err)
		return
	}
	respond(w, 200, st)
}

func (a api) secureExportProfile(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	respond(w, 200, a.secure.ExportProfile())
}

func (a api) secureImportProfile(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var body struct {
		Profile string `json:"profile"`
		Apply   bool   `json:"apply"`
	}
	if !decodeWithLimit(w, r, &body, maxSecureProfileReqBytes) {
		return
	}
	prof, st, err := a.secure.ApplyProfile([]byte(body.Profile), body.Apply)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, 200, map[string]any{"profile": prof, "status": st, "applied": body.Apply})
}

func (a api) secureExportBackup(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
		Confirmed  bool   `json:"confirmed"`
	}
	if !decodeWithLimit(w, r, &body, 4096) {
		return
	}
	env, err := a.secure.ExportBackup(body.Passphrase, body.Confirmed)
	if err != nil {
		fail(w, 400, err)
		return
	}
	respond(w, 200, env)
}

func (a api) secureImportBackup(w http.ResponseWriter, r *http.Request) {
	if !a.allowSecureWrite(r) {
		fail(w, 403, room.ErrDenied)
		return
	}
	if a.secure == nil {
		fail(w, 501, secure.ErrNotConfigured)
		return
	}
	var body struct {
		Backup     string `json:"backup"`
		Passphrase string `json:"passphrase"`
		Apply      bool   `json:"apply"`
	}
	if !decodeWithLimit(w, r, &body, maxSecureBackupReqBytes) {
		return
	}
	preview, st, err := a.secure.RestoreBackup([]byte(body.Backup), body.Passphrase, body.Apply)
	if err != nil {
		respond(w, 400, map[string]any{"error": err.Error(), "status": st})
		return
	}
	respond(w, 200, map[string]any{"preview": preview, "status": st, "applied": body.Apply})
}
