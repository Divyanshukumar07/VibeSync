//go:build !windows

package updater

import (
	"context"
	"errors"
)

type AuthenticodeInfo struct {
	Checked bool   `json:"checked"`
	Valid   bool   `json:"valid"`
	Status  string `json:"status"`
	Subject string `json:"subject,omitempty"`
}

func VerifyAuthenticode(context.Context, string) AuthenticodeInfo {
	return AuthenticodeInfo{Checked: false, Valid: false, Status: "Unsupported"}
}

func requireAuthenticodeIfNeeded(_ context.Context, _ string, required bool) (AuthenticodeInfo, error) {
	if required {
		return AuthenticodeInfo{}, errors.New("Authenticode verification unsupported on this platform")
	}
	return AuthenticodeInfo{}, nil
}
