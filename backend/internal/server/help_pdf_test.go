package server

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"vibesync/internal/room"
)

func TestBundledDomainHTTPSGuidePDF(t *testing.T) {
	pubDir, err := filepath.Abs(filepath.Join("..", "..", "..", "frontend", "public"))
	if err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(pubDir, "help", "VibeSync_Domain_HTTPS_Setup_Guide.pdf")
	if _, err := os.Stat(pdfPath); err != nil {
		t.Fatalf("missing bundled PDF %s: %v", pdfPath, err)
	}
	srv := httptest.NewServer(New(&room.Store{}, http.FileServer(http.Dir(pubDir)), nil))
	defer srv.Close()

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req, _ := http.NewRequest(method, srv.URL+"/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf", nil)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s PDF status expected 200, got %d", method, res.StatusCode)
		}
		if ct := res.Header.Get("Content-Type"); ct != "application/pdf" {
			t.Fatalf("%s PDF Content-Type expected application/pdf, got %q", method, ct)
		}
		if method == http.MethodGet && (len(body) < 10000 || !bytes.HasPrefix(body, []byte("%PDF-"))) {
			t.Fatalf("unexpected PDF payload len=%d", len(body))
		}
	}

	// Ensure path traversal cannot reach /api/admin or outside files.
	badRes, err := srv.Client().Get(srv.URL + "/help/../../backend/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	badRes.Body.Close()
	if badRes.StatusCode == http.StatusOK {
		t.Fatalf("traversal unexpectedly returned 200")
	}
}
