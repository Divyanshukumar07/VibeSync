package room

import (
	"errors"
	"io"
	"math/bits"
	"strings"
)

var errMKV = errors.New("Cannot read MKV tracks. Choose an intact Matroska file with a video track.")

// Metadata only. Skip clusters, attachments and codec payloads by their declared
// size. Never allocate based on a file-provided length or descend arbitrary trees.
type mkvReader struct {
	file   io.ReaderAt
	budget int
}

type element struct {
	id         uint64
	start, end int64
}

func (r *mkvReader) next(pos, end int64) (element, error) {
	r.budget--
	if r.budget < 0 || end-pos < 2 {
		return element{}, errMKV
	}
	var header [12]byte
	n := min(int64(len(header)), end-pos)
	if _, err := r.file.ReadAt(header[:n], pos); err != nil {
		return element{}, errMKV
	}
	// EBML variable integers keep the marker bit for IDs and strip it for sizes.
	idLen := 1 + bits.LeadingZeros8(header[0])
	if idLen > 4 || int64(idLen) >= n {
		return element{}, errMKV
	}
	sizeLen := 1 + bits.LeadingZeros8(header[idLen])
	if sizeLen > 8 || int64(idLen+sizeLen) > n {
		return element{}, errMKV
	}
	var id uint64
	for _, b := range header[:idLen] {
		id = id<<8 | uint64(b)
	}
	size := int64(header[idLen] & (0xff >> sizeLen))
	for _, b := range header[idLen+1 : idLen+sizeLen] {
		size = size<<8 | int64(b)
	}
	start := pos + int64(idLen+sizeLen)
	if size == (1<<(sizeLen*7))-1 {
		if id != 0x18538067 { // Only the outer Segment may have unknown length here.
			return element{}, errMKV
		}
		size = end - start
	}
	if size > end-start {
		return element{}, errMKV
	}
	return element{id, start, start + size}, nil
}

func (r *mkvReader) label(e element) string {
	var buf [64]byte
	n := e.end - e.start
	if n <= 0 || n > int64(len(buf)) {
		return ""
	}
	if _, err := r.file.ReadAt(buf[:n], e.start); err != nil {
		return ""
	}
	s := strings.TrimRight(string(buf[:n]), "\x00")
	for _, c := range s {
		if c < 32 || c > 126 {
			return ""
		}
	}
	return s
}

func (r *mkvReader) codec(track element) (string, error) {
	var codec, fourCC string
	for pos := track.start; pos < track.end; {
		e, err := r.next(pos, track.end)
		if err != nil {
			return "", err
		}
		switch e.id {
		case 0x86: // CodecID
			codec = r.label(e)
		case 0x63a2: // BITMAPINFOHEADER.biCompression in legacy VFW tracks
			if e.end-e.start >= 20 {
				fourCC = r.label(element{start: e.start + 16, end: e.start + 20})
			}
		}
		pos = e.end
	}
	if codec == "V_MS/VFW/FOURCC" && len(fourCC) == 4 {
		codec += "/" + fourCC
	}
	if codec == "" {
		return "", errMKV
	}
	return codec, nil
}

func inspectMKV(file io.ReaderAt, size int64) (string, []string, error) {
	r := mkvReader{file, 4096}
	header, err := r.next(0, size)
	if err != nil || header.id != 0x1a45dfa3 {
		return "", nil, errMKV
	}
	var mime string
	for pos := header.start; pos < header.end; {
		e, err := r.next(pos, header.end)
		if err != nil {
			return "", nil, err
		}
		if e.id == 0x4282 {
			switch r.label(e) {
			case "matroska":
				mime = "video/matroska"
			case "webm":
				mime = "video/webm"
			default:
				return "", nil, errMKV
			}
		}
		pos = e.end
	}
	if mime == "" {
		return "", nil, errMKV
	}
	// Follow only the Segment -> Tracks -> TrackEntry hierarchy.
	parent := element{start: header.end, end: size}
	for _, id := range []uint64{0x18538067, 0x1654ae6b} {
		for pos := parent.start; pos < parent.end; {
			e, err := r.next(pos, parent.end)
			if err != nil {
				return "", nil, err
			}
			if e.id == id {
				parent = e
				break
			}
			pos = e.end
		}
		if parent.id != id {
			return "", nil, errMKV
		}
	}
	var tracks []string
	video := false
	for pos := parent.start; pos < parent.end; {
		e, err := r.next(pos, parent.end)
		if err != nil {
			return "", nil, err
		}
		if e.id == 0xae {
			codec, err := r.codec(e)
			if err != nil || len(tracks) >= 64 {
				return "", nil, errMKV
			}
			video = video || strings.HasPrefix(codec, "V_")
			tracks = append(tracks, codec)
		}
		pos = e.end
	}
	if !video {
		return "", nil, errMKV
	}
	return mime, tracks, nil
}
