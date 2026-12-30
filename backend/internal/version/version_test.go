package version

import "testing"

func TestParseAndCompareSemVer(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.1.0", 0},
		{"v1.2.0", "1.2.0", 0},
		{"1.2.0", "1.3.0", -1},
		{"1.10.0", "1.2.0", 1},
		{"1.3.0-beta.1", "1.3.0", -1},
		{"1.3.0-beta.2", "1.3.0-beta.10", -1},
		{"1.4.0", "1.3.9", 1},
	}
	for _, tc := range cases {
		got, err := CompareSemVer(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareSemVer(%q, %q) unexpected error: %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Fatalf("CompareSemVer(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	for _, bad := range []string{"", "1.2", "01.2.3", "1.2.3+", "1.2.3-", "1.2.3-..", "1.2.3?x=1", "latest"} {
		if _, err := ParseSemVer(bad); err == nil {
			t.Fatalf("ParseSemVer(%q) expected error", bad)
		}
	}
}

func TestCurrentMetadataSeparatesAppAndProtocolVersions(t *testing.T) {
	m := Current()
	if m.AppVersion == "" || m.ProtocolVersion == "" {
		t.Fatalf("missing version fields: %+v", m)
	}
	if m.ProtocolVersion != "vibesync/1" {
		t.Fatalf("unexpected protocol version: %q", m.ProtocolVersion)
	}
	if m.AppVersion == m.ProtocolVersion {
		t.Fatalf("app version and protocol version must remain distinct: %+v", m)
	}
	if m.Channel != ChannelStable {
		t.Fatalf("default channel should be stable, got %q", m.Channel)
	}
}
