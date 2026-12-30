//go:build windows

package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// AuthenticodeInfo reports the result of checking a Windows installer's OS code signature.
type AuthenticodeInfo struct {
	Checked bool   `json:"checked"`
	Valid   bool   `json:"valid"`
	Status  string `json:"status"`
	Subject string `json:"subject,omitempty"`
}

// VerifyAuthenticode inspects a Windows executable's Authenticode signature via
// Get-AuthenticodeSignature using an env-passed path (zero shell interpolation).
func VerifyAuthenticode(ctx context.Context, filePath string) AuthenticodeInfo {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"$s = Get-AuthenticodeSignature -LiteralPath $env:VS_CHECK_PATH; [pscustomobject]@{Status=$s.Status.ToString();Subject=if($s.SignerCertificate){$s.SignerCertificate.Subject}else{''}} | ConvertTo-Json -Compress")
	cmd.Env = append(os.Environ(), "VS_CHECK_PATH="+filePath)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return AuthenticodeInfo{Checked: true, Valid: false, Status: "CheckFailed"}
	}
	var parsed struct {
		Status  string `json:"Status"`
		Subject string `json:"Subject"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &parsed); err != nil {
		return AuthenticodeInfo{Checked: true, Valid: false, Status: "ParseFailed"}
	}
	return AuthenticodeInfo{
		Checked: true,
		Valid:   strings.EqualFold(parsed.Status, "Valid"),
		Status:  parsed.Status,
		Subject: parsed.Subject,
	}
}

func requireAuthenticodeIfNeeded(ctx context.Context, filePath string, required bool) (AuthenticodeInfo, error) {
	info := VerifyAuthenticode(ctx, filePath)
	if required && !info.Valid {
		return info, errors.New("Windows Authenticode signature required but status is " + info.Status)
	}
	return info, nil
}
