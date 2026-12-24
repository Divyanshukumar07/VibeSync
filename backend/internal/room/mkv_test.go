package room

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMKVMetadata(t *testing.T) {
	header := "\x1a\x45\xdf\xa3\x8b\x42\x82\x88matroska\x18\x53\x80\x67\xff"
	tracks := "\x16\x54\xae\x6b\x93\xae\x87\x86\x85V_VP9\xae\x88\x86\x86A_OPUS"
	data := []byte(header + tracks)
	mime, ids, err := inspectMKV(bytes.NewReader(data), int64(len(data)))
	if err != nil || mime != "video/matroska" || !slices.Equal(ids, []string{"V_VP9", "A_OPUS"}) {
		t.Fatalf("%q %v %v", mime, ids, err)
	}
	for n := range data {
		if _, _, err := inspectMKV(bytes.NewReader(data[:n]), int64(n)); err == nil {
			t.Fatalf("accepted truncated header at %d", n)
		}
	}
	for _, invalid := range []string{"fake file", header + "\x00", header + "\xec\xff", header + "\xec\x01\xfe\xff\xff\xff\xff\xff\xff"} {
		if _, _, err := inspectMKV(bytes.NewReader([]byte(invalid)), int64(len(invalid))); err == nil {
			t.Fatal("accepted invalid metadata")
		}
	}
}

// The public media fixtures are optional, never fetched during normal tests.
func TestMKVFiles(t *testing.T) {
	dir := os.Getenv("VIBESYNC_FIXTURES")
	if dir == "" {
		t.Skip("set VIBESYNC_FIXTURES to the MKV test directory")
	}
	cases := map[string][]string{
		"720p-5s.mkv":          {"V_MPEG4/ISO/AVC", "A_AAC"},
		"vp9-opus-720p-5s.mkv": {"V_VP9", "A_OPUS"},
		"test1.mkv":            {"V_MS/VFW/FOURCC/MP42", "A_MPEG/L3"},
		"test5.mkv":            {"V_MPEG4/ISO/AVC", "A_AAC", "S_TEXT/UTF8"},
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			s := &Store{}
			owner, _ := s.Create("host", false)
			sub, _ := s.Subscribe(owner, true)
			defer sub.Close()
			defer s.Admin(owner, Command{Action: "end"})
			if err := s.SelectMovie(owner, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
			v, _ := sub.Snapshot()
			m, r, err := s.OpenMovie(owner, v.Movie.ID)
			if err != nil || m.Type != "video/matroska" {
				t.Fatal(err, m.Type)
			}
			for _, c := range want {
				if !slices.Contains(m.Tracks, c) {
					t.Fatal(m.Tracks)
				}
			}
			if _, err = r.Seek(-10, io.SeekEnd); err != nil {
				t.Fatal(err)
			}
			if n, e := r.Read(make([]byte, 32)); n != 10 || e != io.EOF {
				t.Fatal(n, e)
			}
		})
	}
}
