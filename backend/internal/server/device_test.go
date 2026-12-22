package server

import "testing"

func TestDeviceIdentificationIsInformational(t *testing.T) {
	if d := describeDevice("Mozilla Windows Chrome", "desktop", false); d.VerifiedLocal || d.Connection != "Windows app (reported)" {
		t.Fatal(d)
	}
	if d := describeDevice("Mozilla Windows Chrome", "", false); d.VerifiedLocal || d.Connection != "Browser" || d.Platform != "Windows" {
		t.Fatal(d)
	}
	if d := describeDevice("Android Safari", "", false); d.Platform != "Android" {
		t.Fatal(d)
	}
	if d := describeDevice("anything", "", true); !d.VerifiedLocal || d.Connection != "Windows app" {
		t.Fatal(d)
	}
}
