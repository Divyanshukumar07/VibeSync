package discovery

import (
	"context"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscoveryRepliesAreBoundedAndCorrelated(t *testing.T) {
	nonce := "00112233445566778899aabbccddeeff"
	good := []byte(`{"protocol":"vibesync/1","nonce":"` + nonce + `","port":8787,"instance":"00112233445566778899aabbccddeeff"}`)
	peer := &net.UDPAddr{IP: net.IPv4(192, 168, 1, 5), Port: Port}
	if got := replyAddress(good, peer, nonce); got != "192.168.1.5:8787" {
		t.Fatal(got)
	}
	for _, data := range [][]byte{
		[]byte("{}"), []byte("invalid"), []byte(`{"protocol":"other","nonce":"` + nonce + `","port":8787}`),
		[]byte(`{"protocol":"vibesync/1","nonce":"wrong","port":8787}`),
		[]byte(`{"protocol":"vibesync/1","nonce":"` + nonce + `","port":65536}`),
		[]byte(`{"protocol":"vibesync/1","nonce":"` + nonce + `","port":8787,"code":"ABCD2345"}`),
	} {
		if replyAddress(data, peer, nonce) != "" {
			t.Fatal("invalid discovery reply accepted")
		}
	}
	for _, ip := range []net.IP{net.IPv4(8, 8, 8, 8), net.IPv4(127, 0, 0, 1), net.ParseIP("::1")} {
		if replyAddress(good, &net.UDPAddr{IP: ip}, nonce) != "" {
			t.Fatal("non-LAN target accepted")
		}
	}
}

func TestLocalMulticast(t *testing.T) {
	if os.Getenv("VIBESYNC_LAN_TEST") != "1" {
		t.Skip("Set VIBESYNC_LAN_TEST=1 to test local multicast delivery")
	}
	var queries atomic.Int32
	closeAll, err := Start(18789, func(code string) bool { queries.Add(1); return code == "ABCD2345" })
	defer closeAll()
	if err != nil {
		t.Fatal(err)
	}
	target, err := Find(context.Background(), "ABCD2345")
	t.Logf("Matching queries received %d", queries.Load())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Discovered endpoint %s", target)
}

func TestInvalidAndCancelledDiscovery(t *testing.T) {
	if validCode("ABCD2345") == false || validCode("../../../") == true {
		t.Fatal("code validation")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, err := Find(ctx, "ABCD2345"); err == nil {
		t.Fatal("cancelled query succeeded")
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancelled discovery did not stop")
	}
}
