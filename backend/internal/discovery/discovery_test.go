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

func TestHostnameHashPrivacyAndConflictDetection(t *testing.T) {
	h1 := HashHostname("Watch.Example.COM.")
	h2 := HashHostname("watch.example.com")
	hOther := HashHostname("other.example.com")
	if len(h1) != 32 || h1 != h2 || h1 == hOther {
		t.Fatalf("unexpected hostname hashes: %s %s %s", h1, h2, hOther)
	}
	i1 := HashInstallation("install-aaa")
	i2 := HashInstallation("install-bbb")
	if len(i1) != 32 || i1 == i2 {
		t.Fatalf("unexpected installation hashes: %s %s", i1, i2)
	}
	if got := FindHostnameConflicts(context.Background(), "short", i1); got != nil {
		t.Fatalf("invalid hash should return nil, got %v", got)
	}
	if os.Getenv("VIBESYNC_LAN_TEST") != "1" {
		return
	}
	closeA, err := StartSecure(18445, func(string) bool { return false }, func() HostAdvert {
		return HostAdvert{Active: true, HostHash: h1, InstHash: i1, Port: 18445}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeA()
	// Same installation ID must NOT report self-conflict.
	if selfConflicts := FindHostnameConflicts(context.Background(), h1, i1); len(selfConflicts) != 0 {
		t.Fatalf("expected zero self-conflicts, got %v", selfConflicts)
	}
	// Different installation ID claiming the same hostname MUST be detected.
	if conflicts := FindHostnameConflicts(context.Background(), h1, i2); len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict for duplicate hostname, got %v", conflicts)
	}
	// Different hostname must NOT report conflict.
	if none := FindHostnameConflicts(context.Background(), hOther, i2); len(none) != 0 {
		t.Fatalf("expected zero conflicts for different hostname, got %v", none)
	}
}

func TestValidateHostReplyAdversarial(t *testing.T) {
	nonce := "00112233445566778899aabbccddeeff"
	hostHash := HashHostname("watch.example.com")
	selfInst := HashInstallation("self-host")
	forgedInst := HashInstallation("other-host")
	lanPeer := &net.UDPAddr{IP: net.IPv4(192, 168, 1, 50), Port: Port}

	good := []byte(`{"kind":"host-reply","protocol":"vibesync/1","nonce":"` + nonce + `","port":8443,"instance":"` + forgedInst + `","hostHash":"` + hostHash + `"}`)
	if got := validateHostReply(good, lanPeer, nonce, hostHash, selfInst); got != "192.168.1.50:8443" {
		t.Fatalf("expected valid LAN host-reply, got %q", got)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		peer *net.UDPAddr
	}{
		{"replayed wrong nonce", []byte(`{"kind":"host-reply","protocol":"vibesync/1","nonce":"ff112233445566778899aabbccddeeff","port":8443,"instance":"` + forgedInst + `","hostHash":"` + hostHash + `"}`), lanPeer},
		{"wrong hostHash", []byte(`{"kind":"host-reply","protocol":"vibesync/1","nonce":"` + nonce + `","port":8443,"instance":"` + forgedInst + `","hostHash":"` + HashHostname("evil.example.com") + `"}`), lanPeer},
		{"non-hex instance", []byte(`{"kind":"host-reply","protocol":"vibesync/1","nonce":"` + nonce + `","port":8443,"instance":"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz","hostHash":"` + hostHash + `"}`), lanPeer},
		{"self instance echo", []byte(`{"kind":"host-reply","protocol":"vibesync/1","nonce":"` + nonce + `","port":8443,"instance":"` + selfInst + `","hostHash":"` + hostHash + `"}`), lanPeer},
		{"malformed JSON", []byte(`{not-json`), lanPeer},
		{"spoofed public IP", good, &net.UDPAddr{IP: net.IPv4(8, 8, 8, 8), Port: Port}},
		{"spoofed loopback IP", good, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: Port}},
		{"spoofed IPv6 loopback", good, &net.UDPAddr{IP: net.ParseIP("::1"), Port: Port}},
	} {
		if got := validateHostReply(tc.raw, tc.peer, nonce, hostHash, selfInst); got != "" {
			t.Fatalf("%s: expected reject, got %q", tc.name, got)
		}
	}
}
