package server

import (
	"net/netip"
	"testing"
	"time"
)

func TestRateAndSocketLimits(t *testing.T) {
	l := &limits{}
	ip := netip.MustParseAddr("192.168.1.2")
	now := time.Now()
	for i := 0; i < 20; i++ {
		if !l.allow(ip, "entry", 20, now) {
			t.Fatal("early throttle")
		}
	}
	if l.allow(ip, "entry", 20, now) {
		t.Fatal("unbounded joins")
	}
	if !l.allow(ip, "api", 120, now) {
		t.Fatal("joins blocked recovery")
	}
	if !l.allow(ip, "entry", 20, now.Add(time.Minute)) {
		t.Fatal("quota not reset")
	}
	for i := 0; i < 16; i++ {
		if !l.acquire(ip) {
			t.Fatal("early connection limit")
		}
	}
	if l.acquire(ip) {
		t.Fatal("unbounded connections")
	}
	l.release(ip)
	if !l.acquire(ip) {
		t.Fatal("slot not released")
	}
	for i := 0; i < 16; i++ {
		l.release(ip)
	}
	if l.total != 0 || len(l.sockets) != 0 {
		t.Fatal("leaked socket slots")
	}
	for i := 0; i < 1024; i++ {
		address := netip.AddrFrom4([4]byte{192, 168, byte(i / 256), byte(i)})
		l.allow(address, "bounded", 1, now)
	}
	if len(l.requests) != 1024 {
		t.Fatal("unbounded limiter state")
	}
	if !l.allow(ip, "new", 1, now.Add(2*time.Minute)) {
		t.Fatal("stale entries retained")
	}
}
