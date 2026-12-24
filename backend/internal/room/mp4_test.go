package room

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vibesync/internal/testmedia"
)

func TestMovieDuration(t *testing.T) {
	for _, v := range []byte{0, 1} {
		header := make([]byte, 32)
		header[0] = v
		if v == 0 {
			binary.BigEndian.PutUint32(header[12:], 1000)
			binary.BigEndian.PutUint32(header[16:], 19897)
		} else {
			binary.BigEndian.PutUint32(header[20:], 1000)
			binary.BigEndian.PutUint64(header[24:], 19897)
		}
		b := testmedia.Box("moov", testmedia.Box("mvhd", header))
		if got := movieDuration(bytes.NewReader(b), "video/mp4", int64(len(b))); got != 19.897 {
			t.Fatal(v, got)
		}
	}
	b := []byte("\x18\x53\x80\x67\xff\x15\x49\xa9\x66\x87\x44\x89\x84\x44\x7a\x00\x00")
	if got := movieDuration(bytes.NewReader(b), "video/matroska", int64(len(b))); got != 1 {
		t.Fatal(got)
	}
	if got := movieDuration(bytes.NewReader(b[:8]), "video/matroska", 8); got != 0 {
		t.Fatal(got)
	}
}

func TestInspectContainerAndCodecs(t *testing.T) {
	box, track := testmedia.Box, testmedia.Track
	video := track("vide", box("avc1", make([]byte, 78), box("avcC", []byte{1, 100, 0, 40})))
	for _, audio := range []string{"ec-3", "ac-3", "dtsc", "dtsh", "Opus"} {
		b := box("moov", video, track("soun", box(audio, make([]byte, 28))), track("subt", box("wvtt", make([]byte, 8))))
		kind, ids, err := inspectMovie(bytes.NewReader(b), int64(len(b)))
		if err != nil || kind != "video/mp4" || !slices.Equal(ids, []string{"V_avc1.640028", "A_" + audio, "S_wvtt"}) {
			t.Fatalf("%s: %v %v", audio, ids, err)
		}
	}
	// No AAC guess for an unknown or broken MPEG-4 Audio descriptor.
	if mp4Audio([]byte{3, 0xff, 0xff, 0xff, 0xff}) != "A_mp4a" ||
		mp4Audio(append([]byte{4, 13, 0x6b}, make([]byte, 12)...)) != "A_MPEG" {
		t.Fatal("bad object type handling")
	}
}

func TestMovieMatroskaAudio(t *testing.T) {
	// Exercise the same container dispatch and codec IDs even without local fixtures.
	element := func(id, value string) string {
		return id + string([]byte{0x80 | byte(len(value))}) + value
	}
	track := func(id string) string { return element("\xae", element("\x86", id)) }
	for _, audio := range []string{"A_EAC3", "A_AC3", "A_DTS"} {
		tracks := track("V_MPEG4/ISO/AVC") + track(audio) + track("S_TEXT/UTF8")
		data := []byte("\x1a\x45\xdf\xa3\x8b\x42\x82\x88matroska\x18\x53\x80\x67\xff" + element("\x16\x54\xae\x6b", tracks))
		kind, ids, err := inspectMovie(bytes.NewReader(data), int64(len(data)))
		if err != nil || kind != "video/matroska" || !slices.Equal(ids, []string{"V_MPEG4/ISO/AVC", audio, "S_TEXT/UTF8"}) {
			t.Fatalf("%s: %v %v", audio, ids, err)
		}
	}
}

func TestMovieSignaturesAndFailures(t *testing.T) {
	s := &Store{}
	owner, _ := s.Create("host", false)
	defer s.Admin(owner, Command{Action: "end"})
	sub, _ := s.Subscribe(owner, true)
	defer sub.Close()
	dir := t.TempDir()
	load := func(name string, data []byte) error {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return s.SelectMovie(owner, path)
	}
	webm := []byte("\x1a\x45\xdf\xa3\x87\x42\x82\x84webm\x18\x53\x80\x67\xff\x16\x54\xae\x6b\x89\xae\x87\x86\x85V_VP9")
	if err := load("movie.mp4", webm); err != nil || state(sub).Movie.Type != "video/webm" {
		t.Fatal("renamed WebM", err)
	}
	mp4 := testmedia.MP4("content")
	if err := load("renamed.mkv", mp4); err != nil || state(sub).Movie.Type != "video/mp4" {
		t.Fatal("renamed MP4", err)
	}
	before := state(sub).Movie.ID
	for _, bad := range [][]byte{[]byte("a text file"), mp4[:50], []byte("\x00\x00\x00\x01moov\xff\xff\xff\xff\xff\xff\xff\xff"), testmedia.Box("moov", testmedia.Box("trak")), bytes.Repeat(testmedia.Box("free"), 4097)} {
		if load("invalid.mp4", bad) == nil || state(sub).Movie.ID != before {
			t.Fatal("bad media replaced the movie")
		}
	}
	if load("blocked.txt", mp4) == nil {
		t.Fatal("bypassed picker file types")
	}
}

type tailMovie struct {
	start, bytes int64
	moov         []byte
}

func (f *tailMovie) ReadAt(buf []byte, offset int64) (int, error) {
	f.bytes += int64(len(buf))
	if offset >= f.start {
		return bytes.NewReader(f.moov).ReadAt(buf, offset-f.start)
	}
	if offset+int64(len(buf)) > 16 {
		return 0, io.ErrUnexpectedEOF
	}
	header := []byte("\x00\x00\x00\x01mdat\x00\x00\x00\x00\x00\x00\x00\x00")
	binary.BigEndian.PutUint64(header[8:], uint64(f.start))
	return bytes.NewReader(header).ReadAt(buf, offset)
}

func TestMovieSkipsLargePayload(t *testing.T) {
	b := testmedia.MP4("")
	f := &tailMovie{start: 25 << 30, moov: b[20 : len(b)-8]}
	_, tracks, err := inspectMovie(f, f.start+int64(len(f.moov)))
	if err != nil || len(tracks) != 1 || f.bytes > 512 {
		t.Fatalf("tracks %v, reads %d: %v", tracks, f.bytes, err)
	}
}

func TestMovieRealMP4(t *testing.T) {
	dir := os.Getenv("VIBESYNC_FIXTURES")
	if dir == "" {
		t.Skip("set VIBESYNC_FIXTURES for local media")
	}
	for name, want := range map[string][]string{
		"movie.mp4": {"V_avc1.42041f", "A_mp4a.40.2"},
		"ddp51.mp4": {"V_avc1.640028", "A_ec-3"},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := os.Open(filepath.Join(dir, name))
			if os.IsNotExist(err) {
				t.Skip("optional fixture unavailable")
			}
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			stat, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			kind, tracks, err := inspectMovie(f, stat.Size())
			if err != nil || kind != "video/mp4" || !slices.Equal(tracks, want) {
				t.Fatalf("%s: %v %v", kind, tracks, err)
			}
		})
	}
}
