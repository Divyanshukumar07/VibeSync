package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMoviePickerResponseDeadline(t *testing.T) {
	d := newDesktop()
	d.openMovie = func(string) error { time.Sleep(100 * time.Millisecond); return nil }
	srv := httptest.NewUnstartedServer(d)
	srv.Config.WriteTimeout = 20 * time.Millisecond
	srv.Start()
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/api/desktop/open", nil)
	req.Header.Set("Origin", srv.URL)
	req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: d.secret})
	req.AddCookie(&http.Cookie{Name: "vs_owner", Value: "test-owner"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 204 {
		t.Fatal(res.StatusCode)
	}
}
