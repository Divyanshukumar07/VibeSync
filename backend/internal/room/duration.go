package room

import (
	"encoding/binary"
	"io"
	"math"
)

// Read only container timing metadata from the host file. Zero means unknown.
// Absence of optional timing metadata must not prevent direct playback.
func movieDuration(f io.ReaderAt, mime string, size int64) float64 {
	var b [32]byte
	if mime == "video/mp4" {
		p := mp4Reader{file: f, budget: 4096}
		h, err := p.find(box{end: size}, "moov", "mvhd")
		if err != nil || h.end-h.start < 20 {
			return 0
		}
		if _, err = f.ReadAt(b[:min(int64(len(b)), h.end-h.start)], h.start); err != nil {
			return 0
		}
		var ticks uint64
		var scale uint32
		switch b[0] {
		case 0:
			scale = binary.BigEndian.Uint32(b[12:16])
			ticks = uint64(binary.BigEndian.Uint32(b[16:20]))
			if ticks == math.MaxUint32 {
				return 0
			}
		case 1:
			if h.end-h.start < 32 {
				return 0
			}
			scale = binary.BigEndian.Uint32(b[20:24])
			ticks = binary.BigEndian.Uint64(b[24:])
			if ticks == math.MaxUint64 {
				return 0
			}
		default:
			return 0
		}
		if scale > 0 {
			return float64(ticks) / float64(scale)
		}
		return 0
	}
	r := mkvReader{f, 4096}
	parent := element{end: size}
	for _, id := range []uint64{0x18538067, 0x1549a966} {
		for pos := parent.start; pos < parent.end; {
			e, err := r.next(pos, parent.end)
			if err != nil {
				return 0
			}
			if e.id == id {
				parent = e
				break
			}
			pos = e.end
		}
		if parent.id != id {
			return 0
		}
	}
	scale := uint64(1000000)
	var ticks float64
	for pos := parent.start; pos < parent.end; {
		e, err := r.next(pos, parent.end)
		if err != nil {
			return 0
		}
		pos = e.end
		if e.id != 0x2ad7b1 && e.id != 0x4489 {
			continue
		}
		n := e.end - e.start
		if n < 1 || n > 8 {
			return 0
		}
		if _, err = f.ReadAt(b[:n], e.start); err != nil {
			return 0
		}
		if e.id == 0x2ad7b1 {
			scale = 0
			for _, v := range b[:n] {
				scale = scale<<8 | uint64(v)
			}
		} else if n == 4 {
			ticks = float64(math.Float32frombits(binary.BigEndian.Uint32(b[:4])))
		} else if n == 8 {
			ticks = math.Float64frombits(binary.BigEndian.Uint64(b[:8]))
		}
	}
	d := ticks * float64(scale) / 1e9
	if d > 0 && !math.IsInf(d, 0) {
		return d
	}
	return 0
}
