package compat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseToolVersionAndCompatibilityFloor(t *testing.T) {
	cases := []struct {
		name    string
		tool    string
		raw     string
		wantVer string
		wantMaj int
		wantMin int
		wantErr bool
	}{
		{
			name:    "ffmpeg_8_1_4_git",
			tool:    "ffmpeg",
			raw:     "ffmpeg version n8.1.4-43-gfc652537fd-20261223 Copyright (c) 2000-2026\nlibavutil      60. 26.104 / 60. 26.104\nlibavformat    62. 12.104 / 62. 12.104\n",
			wantVer: "n8.1.4-43-gfc652537fd-20261223",
			wantMaj: 62,
			wantMin: 12,
		},
		{
			name:    "ffmpeg_6_1_floor",
			tool:    "ffmpeg",
			raw:     "ffmpeg version 6.1 Copyright (c) 2000-2023\nlibavformat    60. 16.100 / 60. 16.100\n",
			wantVer: "6.1",
			wantMaj: 60,
			wantMin: 16,
		},
		{
			name:    "ffprobe_nightly",
			tool:    "ffprobe",
			raw:     "ffprobe version N-120000-gdeadbeef Copyright (c) 2007-2026\nlibavformat    62.  0.100 / 62.  0.100\n",
			wantVer: "N-120000-gdeadbeef",
			wantMaj: 62,
			wantMin: 0,
		},
		{
			name:    "wrong_header",
			tool:    "ffmpeg",
			raw:     "not-ffmpeg 1.0\nlibavformat 62.12.104 / 62.12.104\n",
			wantErr: true,
		},
		{
			name:    "missing_libavformat",
			tool:    "ffprobe",
			raw:     "ffprobe version 8.1.4 Copyright (c) 2007-2026\nlibavutil 60.26.104 / 60.26.104\n",
			wantErr: true,
		},
		{
			name:    "empty",
			tool:    "ffmpeg",
			raw:     "",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ver, maj, min, err := parseToolVersion(tc.tool, tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got ver=%q %d.%d", ver, maj, min)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ver != tc.wantVer || maj != tc.wantMaj || min != tc.wantMin {
				t.Fatalf("got (%q, %d, %d), want (%q, %d, %d)", ver, maj, min, tc.wantVer, tc.wantMaj, tc.wantMin)
			}
		})
	}
}

func TestValidateRuntimeAndFailClosedOpen(t *testing.T) {
	// Missing files
	if _, err := ValidateRuntime(filepath.Join(t.TempDir(), "ffmpeg.exe"), filepath.Join(t.TempDir(), "ffprobe.exe")); err == nil {
		t.Fatal("expected error for missing binaries")
	}

	// Corrupt/fake executables fail closed
	badDir := t.TempDir()
	fakeFF := filepath.Join(badDir, exeName("ffmpeg"))
	fakeFP := filepath.Join(badDir, exeName("ffprobe"))
	if err := os.WriteFile(fakeFF, []byte("not a valid executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeFP, []byte("not a valid executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateRuntime(fakeFF, fakeFP); err == nil {
		t.Fatal("expected error for corrupt binaries")
	}

	// Open() fails closed on relative override, incomplete dir, and corrupt dir.
	t.Setenv("VIBESYNC_FFMPEG_DIR", "relative/ffmpeg")
	if eng := Open(); eng != nil {
		eng.Close()
		t.Fatal("expected nil Engine for non-absolute VIBESYNC_FFMPEG_DIR")
	}
	incDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(incDir, exeName("ffmpeg")), []byte("x"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VIBESYNC_FFMPEG_DIR", incDir)
	if eng := Open(); eng != nil {
		eng.Close()
		t.Fatal("expected nil Engine for incomplete runtime dir")
	}
	t.Setenv("VIBESYNC_FFMPEG_DIR", badDir)
	if eng := Open(); eng != nil {
		eng.Close()
		t.Fatal("expected nil Engine for corrupt runtime dir")
	}

	// Real dev FFmpeg passes ValidateRuntime when configured.
	if raw := strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")); raw != "" {
		// Restore env in subtest would have been clobbered by t.Setenv above, so skip here.
		_ = raw
	}
}

func TestValidateRuntimeWithConfiguredFFmpeg(t *testing.T) {
	base := strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR"))
	if base == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR not set")
	}
	ff := filepath.Join(base, exeName("ffmpeg"))
	fp := filepath.Join(base, exeName("ffprobe"))
	if !regularFile(ff) {
		ff = filepath.Join(base, "bin", exeName("ffmpeg"))
		fp = filepath.Join(base, "bin", exeName("ffprobe"))
	}
	info, err := ValidateRuntime(ff, fp)
	if err != nil {
		t.Fatalf("ValidateRuntime failed: %v", err)
	}
	if info.AVFormatMajor < minAVFormatMajor || info.FFmpegVersion == "" || info.FFprobeVersion == "" {
		t.Fatalf("unexpected RuntimeInfo: %+v", info)
	}
	t.Logf("RUNTIME_VALIDATED ffmpeg=%s ffprobe=%s libavformat=%d.%d", info.FFmpegVersion, info.FFprobeVersion, info.AVFormatMajor, info.AVFormatMinor)
}
