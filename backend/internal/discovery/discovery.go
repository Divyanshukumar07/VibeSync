// Package discovery locates a room on IPv4 LANs without a directory service.
package discovery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
	"vibesync/internal/version"
)

const Port = 48787
var protocol = version.ProtocolVersion

var group = &net.UDPAddr{IP: net.IPv4(239, 255, 87, 87), Port: Port}
var ErrNotFound = errors.New("Room discovery failed. Check the code, Wi-Fi and firewall, or enter the host's LAN address below.")

type packet struct {
	Kind     string `json:"kind,omitempty"`
	Protocol string `json:"protocol"`
	Code     string `json:"code,omitempty"`
	Nonce    string `json:"nonce"`
	Port     int    `json:"port,omitempty"`
	Instance string `json:"instance,omitempty"`
	HostHash string `json:"hostHash,omitempty"`
}

// HostAdvert supplies only non-secret hashed identity for duplicate-hostname conflict detection.
// Never broadcasts plaintext hostnames, private keys, DNS tokens, or room codes.
type HostAdvert struct {
	Active   bool
	HostHash string
	InstHash string
	Port     int
}

func HashHostname(hostname string) string {
	sum := sha256.Sum256([]byte("vibesync-host:" + strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))))
	return hex.EncodeToString(sum[:16])
}

func HashInstallation(installationID string) string {
	sum := sha256.Sum256([]byte("vibesync-inst:" + strings.TrimSpace(installationID)))
	return hex.EncodeToString(sum[:16])
}

func validCode(code string) bool {
	return len(code) == 8 && strings.Trim(code, "ABCDEFGHJKLMNPQRSTUVWXYZ23456789") == ""
}
func private(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	return ok && a.Unmap().Is4() && (a.IsPrivate() || a.IsLinkLocalUnicast())
}
func interfaces() map[int]net.IP {
	result := make(map[int]net.IP)
	all, _ := net.Interfaces()
	for _, i := range all {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagMulticast == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, _ := i.Addrs()
		for _, a := range addresses {
			ip, _, err := net.ParseCIDR(a.String())
			if err == nil && private(ip) {
				result[i.Index] = ip.To4()
				break
			}
		}
	}
	return result
}

// Start listens on each usable interface. A closed app owns no discovery socket.
// No room is advertised until a query exactly matches its active code.
func Start(port int, match func(string) bool) (func(), error) {
	return StartSecure(port, match, nil)
}

// StartSecure extends LAN discovery with privacy-preserving duplicate-hostname detection.
func StartSecure(port int, match func(string) bool, advert func() HostAdvert) (func(), error) {
	var identity [16]byte
	rand.Read(identity[:])
	instance := hex.EncodeToString(identity[:])
	var sockets []*net.UDPConn
	var wg sync.WaitGroup
	for index := range interfaces() {
		iface, err := net.InterfaceByIndex(index)
		if err != nil {
			continue
		}
		c, err := net.ListenMulticastUDP("udp4", iface, group)
		if err != nil {
			continue
		}
		// Go disables multicast loopback by default. Enable it explicitly so two
		// VibeSync instances on the same Windows PC can discover each other.
		if ipv4.NewPacketConn(c).SetMulticastLoopback(true) != nil {
			c.Close()
			continue
		}
		sockets = append(sockets, c)
		wg.Add(1)
		go func() {
			defer wg.Done()
			buffer := make([]byte, 513)
			var window time.Time
			count := 0
			for {
				n, peer, err := c.ReadFromUDP(buffer)
				if err != nil {
					return
				}
				if n > 512 || !private(peer.IP) {
					continue
				}
				now := time.Now()
				if now.Sub(window) >= time.Second {
					window = now
					count = 0
				}
				if count >= 10 {
					continue
				}
				count++
				var query packet
				if json.Unmarshal(buffer[:n], &query) != nil || query.Protocol != protocol || len(query.Nonce) != 32 || query.Port != 0 {
					continue
				}
				if _, err := hex.DecodeString(query.Nonce); err != nil {
					continue
				}
				if query.Kind == "update-probe" {
					// Respond with non-secret instance/port only so peers can query authenticated update metadata over HTTP.
					reply, _ := json.Marshal(packet{Kind: "update-reply", Protocol: protocol, Nonce: query.Nonce, Port: port, Instance: instance})
					c.SetWriteDeadline(time.Now().Add(time.Second))
					_, _ = c.WriteToUDP(reply, peer)
					continue
				}
				if query.Kind == "host-probe" {
					if advert != nil && len(query.HostHash) == 32 {
						if _, herr := hex.DecodeString(query.HostHash); herr == nil {
							adv := advert()
							if adv.Active && adv.HostHash == query.HostHash && len(adv.InstHash) == 32 && adv.Port > 0 && adv.Port <= 65535 {
								reply, _ := json.Marshal(packet{
									Kind:     "host-reply",
									Protocol: protocol,
									Nonce:    query.Nonce,
									Port:     adv.Port,
									Instance: adv.InstHash,
									HostHash: adv.HostHash,
								})
								c.SetWriteDeadline(time.Now().Add(time.Second))
								_, _ = c.WriteToUDP(reply, peer)
							}
						}
					}
					continue
				}
				if query.Kind != "" || !validCode(query.Code) || !match(query.Code) {
					continue
				}
				reply, _ := json.Marshal(packet{Protocol: protocol, Nonce: query.Nonce, Port: port, Instance: instance})
				c.SetWriteDeadline(time.Now().Add(time.Second))
				_, _ = c.WriteToUDP(reply, peer)
			}
		}()
	}
	closeAll := func() {
		for _, c := range sockets {
			c.Close()
		}
		wg.Wait()
	}
	if len(sockets) == 0 {
		return closeAll, errors.New("LAN discovery unavailable. Guests can use the manual LAN address.")
	}
	return closeAll, nil
}

func replyAddress(data []byte, peer *net.UDPAddr, nonce string) string {
	var p packet
	if !private(peer.IP) || json.Unmarshal(data, &p) != nil || p.Protocol != protocol ||
		p.Nonce != nonce || p.Code != "" || p.Port < 1 || p.Port > 65535 || len(p.Instance) != 32 {
		return ""
	}
	// Never trust an address or URL advertised in a datagram.
	return net.JoinHostPort(peer.IP.String(), strconv.Itoa(p.Port))
}

func Find(ctx context.Context, code string) (string, error) {
	if !validCode(code) {
		return "", ErrNotFound
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	request := packet{Protocol: protocol, Code: code, Nonce: hex.EncodeToString(nonce[:])}
	data, _ := json.Marshal(request)
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := make(map[string]string)
	for index, ip := range interfaces() {
		iface, err := net.InterfaceByIndex(index)
		if err != nil {
			continue
		}
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err != nil {
			continue
		}
		p := ipv4.NewPacketConn(c)
		if p.SetMulticastInterface(iface) != nil || p.SetMulticastTTL(1) != nil || p.SetMulticastLoopback(true) != nil {
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer c.Close()
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			_, _ = c.WriteToUDP(data, group)
			ticker := time.NewTicker(700 * time.Millisecond)
			defer ticker.Stop()
			// Three bounded queries tolerate packet loss without background polling.
			go func() {
				for i := 0; i < 2; i++ {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						_, _ = c.WriteToUDP(data, group)
					}
				}
			}()
			buf := make([]byte, 513)
			for {
				n, peer, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				if n > 512 {
					continue
				}
				address := replyAddress(buf[:n], peer, request.Nonce)
				if address != "" {
					var reply packet
					_ = json.Unmarshal(buf[:n], &reply)
					mu.Lock()
					if len(found) < 16 {
						if found[reply.Instance] == "" {
							found[reply.Instance] = address
						}
					}
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if len(found) > 1 {
		return "", errors.New("More than one host answered for this code. Enter the intended host's LAN address.")
	}
	for _, address := range found {
		return address, nil
	}
	return "", ErrNotFound
}

// FindUpdatePeers discovers other VibeSync desktop instances on the private IPv4 LAN
// without leaking room codes, tokens, or movie metadata (SRS FR-224).
func FindUpdatePeers(ctx context.Context) []string {
	var nonce [16]byte
	rand.Read(nonce[:])
	request := packet{Kind: "update-probe", Protocol: protocol, Nonce: hex.EncodeToString(nonce[:])}
	data, _ := json.Marshal(request)
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := make(map[string]string)
	for index, ip := range interfaces() {
		iface, err := net.InterfaceByIndex(index)
		if err != nil {
			continue
		}
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err != nil {
			continue
		}
		p := ipv4.NewPacketConn(c)
		if p.SetMulticastInterface(iface) != nil || p.SetMulticastTTL(1) != nil || p.SetMulticastLoopback(true) != nil {
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer c.Close()
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			_, _ = c.WriteToUDP(data, group)
			buf := make([]byte, 513)
			for {
				n, peer, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				if n > 512 {
					continue
				}
				var reply packet
				if json.Unmarshal(buf[:n], &reply) != nil || reply.Kind != "update-reply" {
					continue
				}
				addr := replyAddress(buf[:n], peer, request.Nonce)
				if addr != "" {
					mu.Lock()
					if len(found) < 16 {
						found[reply.Instance] = addr
					}
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	out := make([]string, 0, len(found))
	for _, addr := range found {
		out = append(out, addr)
	}
	return out
}

func validHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validateHostReply(data []byte, peer *net.UDPAddr, nonce, hostHash, selfInstHash string) string {
	var p packet
	if !private(peer.IP) || json.Unmarshal(data, &p) != nil || p.Kind != "host-reply" ||
		p.Protocol != protocol || p.Nonce != nonce || p.Code != "" ||
		p.HostHash != hostHash || !validHex32(p.Instance) || p.Instance == selfInstHash ||
		p.Port < 1 || p.Port > 65535 {
		return ""
	}
	// Never trust an IP/URL embedded inside an unauthenticated UDP datagram.
	return net.JoinHostPort(peer.IP.String(), strconv.Itoa(p.Port))
}

// FindHostnameConflicts probes private IPv4 multicast for another active VibeSync
// installation claiming the same hashed Secure HTTPS hostname with a different installation ID.
// Results are UNAUTHENTICATED hints only — callers must independently verify over TLS
// before treating any reply as a confirmed collision (never hard-block HTTPS on UDP alone).
func FindHostnameConflicts(ctx context.Context, hostHash, selfInstHash string) []string {
	if !validHex32(hostHash) || !validHex32(selfInstHash) {
		return nil
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	request := packet{Kind: "host-probe", Protocol: protocol, Nonce: hex.EncodeToString(nonce[:]), HostHash: hostHash}
	data, _ := json.Marshal(request)
	ctx, cancel := context.WithTimeout(ctx, 1000*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	conflicts := make(map[string]string)
	const maxPacketsPerSocket = 64
	for index, ip := range interfaces() {
		iface, err := net.InterfaceByIndex(index)
		if err != nil {
			continue
		}
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err != nil {
			continue
		}
		p := ipv4.NewPacketConn(c)
		if p.SetMulticastInterface(iface) != nil || p.SetMulticastTTL(1) != nil || p.SetMulticastLoopback(true) != nil {
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer c.Close()
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			_, _ = c.WriteToUDP(data, group)
			buf := make([]byte, 513)
			for seen := 0; seen < maxPacketsPerSocket; seen++ {
				n, peer, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				if n > 512 {
					continue
				}
				addr := validateHostReply(buf[:n], peer, request.Nonce, hostHash, selfInstHash)
				if addr != "" {
					var reply packet
					_ = json.Unmarshal(buf[:n], &reply)
					mu.Lock()
					if len(conflicts) < 16 {
						conflicts[reply.Instance] = addr
					}
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	out := make([]string, 0, len(conflicts))
	for _, addr := range conflicts {
		out = append(out, addr)
	}
	return out
}
