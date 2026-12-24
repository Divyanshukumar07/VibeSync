package room

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

var errMedia = errors.New("Cannot read movie information. Choose an intact MP4, M4V, MKV or WebM video.")

// Extensions limit the picker. The file itself determines the served type.
func inspectMovie(file io.ReaderAt, size int64) (string, []string, error) {
	var sig [8]byte
	if size < 8 {
		return "", nil, errMedia
	}
	if _, err := file.ReadAt(sig[:], 0); err != nil {
		return "", nil, errMedia
	}
	if binary.BigEndian.Uint32(sig[:4]) == 0x1a45dfa3 {
		return inspectMKV(file, size)
	}
	switch string(sig[4:]) {
	case "ftyp", "moov", "free", "wide", "skip", "mdat":
	default:
		return "", nil, errMedia
	}
	p := mp4Reader{file: file, budget: 4096}
	moov, err := p.find(box{end: size}, "moov")
	if err != nil {
		return "", nil, errMedia
	}
	var tracks []string
	hasVideo := false
	for moov.start < moov.end {
		trak, err := p.next(&moov)
		if err != nil {
			return "", nil, err
		}
		if trak.tag != "trak" {
			continue
		}
		mdia, err := p.find(trak, "mdia")
		if err != nil {
			return "", nil, errMedia
		}
		handler, err := p.find(mdia, "hdlr")
		if err != nil || handler.end-handler.start < 12 {
			return "", nil, errMedia
		}
		var kind [4]byte
		if _, err = file.ReadAt(kind[:], handler.start+8); err != nil {
			return "", nil, errMedia
		}
		var prefix string
		switch string(kind[:]) {
		case "vide":
			prefix = "V_"
			hasVideo = true
		case "soun":
			prefix = "A_"
		case "subt", "sbtl", "text", "clcp":
			prefix = "S_"
		default:
			continue
		}
		stsd, err := p.find(mdia, "minf", "stbl", "stsd")
		if err != nil || stsd.end-stsd.start < 8 {
			return "", nil, errMedia
		}
		var count [4]byte
		if _, err = file.ReadAt(count[:], stsd.start+4); err != nil {
			return "", nil, errMedia
		}
		stsd.start += 8
		n := binary.BigEndian.Uint32(count[:])
		if n == 0 || n > 64-uint32(len(tracks)) {
			return "", nil, errMedia
		}
		for ; n > 0; n-- {
			entry, err := p.next(&stsd)
			if err != nil {
				return "", nil, err
			}
			codec, err := p.codec(prefix, entry)
			if err != nil {
				return "", nil, err
			}
			tracks = append(tracks, codec)
		}
	}
	if !hasVideo {
		return "", nil, errMedia
	}
	return "video/mp4", tracks, nil
}

type box struct {
	tag        string
	start, end int64
}

type mp4Reader struct {
	file   io.ReaderAt
	budget int
}

// Advance only by verified box lengths. In particular, skip mdat even when
// moov is at the end of a multi-gigabyte file. Never read sample tables.
func (p *mp4Reader) next(parent *box) (box, error) {
	p.budget--
	left := parent.end - parent.start
	if p.budget < 0 || left < 8 {
		return box{}, errMedia
	}
	var buf [8]byte
	if _, err := p.file.ReadAt(buf[:], parent.start); err != nil {
		return box{}, errMedia
	}
	tag := string(buf[4:])
	n := uint64(binary.BigEndian.Uint32(buf[:4]))
	header := int64(8)
	switch n {
	case 0:
		n = uint64(left)
	case 1:
		if left < 16 {
			return box{}, errMedia
		}
		if _, err := p.file.ReadAt(buf[:], parent.start+8); err != nil {
			return box{}, errMedia
		}
		n = binary.BigEndian.Uint64(buf[:])
		header = 16
	}
	if n < uint64(header) || n > uint64(left) {
		return box{}, errMedia
	}
	b := box{tag, parent.start + header, parent.start + int64(n)}
	parent.start = b.end
	return b, nil
}

func (p *mp4Reader) find(parent box, path ...string) (box, error) {
	for _, tag := range path {
		for {
			if parent.start == parent.end {
				return box{}, io.EOF
			}
			child, err := p.next(&parent)
			if err != nil {
				return box{}, err
			}
			if child.tag == tag {
				parent = child
				break
			}
		}
	}
	return parent, nil
}

// Use the existing V_/A_/S_ convention. Keep the actual sample entry and
// AVC profile, rather than inferring codec support from a filename or ftyp.
func (p *mp4Reader) codec(prefix string, entry box) (string, error) {
	if entry.end-entry.start < 8 {
		return "", errMedia
	}
	for _, c := range entry.tag {
		if c < 32 || c > 126 {
			return prefix + "unknown", nil
		}
	}
	codec := prefix + strings.TrimSpace(entry.tag)
	if prefix == "V_" && (entry.tag == "avc1" || entry.tag == "avc3") {
		if entry.end-entry.start < 78 {
			return "", errMedia
		}
		entry.start += 78 // VisualSampleEntry
		cfg, err := p.find(entry, "avcC")
		if err == io.EOF {
			return codec, nil
		}
		if err != nil || cfg.end-cfg.start < 4 {
			return "", errMedia
		}
		var data [4]byte
		if _, err = p.file.ReadAt(data[:], cfg.start); err != nil {
			return "", errMedia
		}
		if data[0] == 1 {
			codec += fmt.Sprintf(".%x", data[1:])
		}
	}
	if prefix == "A_" && entry.tag == "mp4a" {
		if entry.end-entry.start < 28 {
			return "", errMedia
		}
		var version [2]byte
		if _, err := p.file.ReadAt(version[:], entry.start+8); err != nil {
			return "", errMedia
		}
		if binary.BigEndian.Uint16(version[:]) != 0 {
			return codec, nil
		}
		entry.start += 28
		esds, err := p.find(entry, "esds")
		if err == io.EOF {
			return codec, nil
		}
		if err != nil || esds.end-esds.start < 6 {
			return "", errMedia
		}
		var data [512]byte
		n := min(int64(len(data)), esds.end-esds.start-4)
		if _, err = p.file.ReadAt(data[:n], esds.start+4); err != nil {
			return "", errMedia
		}
		return mp4Audio(data[:n]), nil
	}
	return codec, nil
}

// mp4a can carry MP3 as well as AAC. Read the ES and DecoderConfig
// descriptors; leave unusual or incomplete configurations unresolved.
func mp4Audio(data []byte) string {
	const unknown = "A_mp4a"
	if len(data) > 0 && data[0] == 3 {
		data = descriptor(data, 3)
		if len(data) < 3 {
			return unknown
		}
		flags := data[2]
		offset := 3
		if flags&128 != 0 {
			offset += 2
		}
		if flags&64 != 0 {
			if offset >= len(data) {
				return unknown
			}
			offset += 1 + int(data[offset])
		}
		if flags&32 != 0 {
			offset += 2
		}
		if offset > len(data) {
			return unknown
		}
		data = data[offset:]
	}
	cfg := descriptor(data, 4)
	if len(cfg) < 13 {
		return unknown
	}
	switch cfg[0] {
	case 0x40:
		specific := descriptor(cfg[13:], 5)
		if len(specific) == 0 {
			return unknown
		}
		aot := specific[0] >> 3
		if aot == 0 || aot == 31 {
			return unknown
		}
		return fmt.Sprintf("A_mp4a.40.%d", aot)
	case 0x66, 0x67, 0x68:
		return "A_AAC"
	case 0x69, 0x6b:
		return "A_MPEG"
	}
	return unknown
}

func descriptor(data []byte, tag byte) []byte {
	if len(data) < 2 || data[0] != tag {
		return nil
	}
	size := 0
	for i := 1; i <= 4 && i < len(data); i++ {
		size = size*128 + int(data[i]&127)
		if data[i]&128 == 0 {
			if size > len(data)-i-1 {
				return nil
			}
			return data[i+1 : i+1+size]
		}
	}
	return nil
}
