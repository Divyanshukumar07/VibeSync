// Package testmedia builds small structural fixtures for metadata and Range tests.
// They contain no encoded frames. Playback tests use real media instead.
package testmedia

import "encoding/binary"

func Box(tag string, data ...[]byte) []byte {
	b := append(make([]byte, 4), tag...)
	for _, part := range data {
		b = append(b, part...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	return b
}

func Track(handler string, sample []byte) []byte {
	hdlr := Box("hdlr", make([]byte, 8), []byte(handler))
	stsd := Box("stsd", []byte{0, 0, 0, 0, 0, 0, 0, 1}, sample)
	return Box("trak", Box("mdia", hdlr, Box("minf", Box("stbl", stsd))))
}

func MP4(payload string) []byte {
	avc := Box("avc1", make([]byte, 78), Box("avcC", []byte{1, 0x64, 0, 0x28}))
	b := Box("ftyp", []byte("isom\x00\x00\x00\x00isom"))
	b = append(b, Box("moov", Track("vide", avc))...)
	return append(b, []byte("\x00\x00\x00\x00mdat"+payload)...)
}
