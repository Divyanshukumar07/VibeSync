package server

import (
	"net/netip"
	"sync"
	"time"
)

// Fixed windows bound work and RAM without a maintenance goroutine. Source IPs
// come from the TCP peer, never forwarded headers. NAT clients share a quota.
type quota struct {
	start time.Time
	count int
}
type limits struct {
	mu       sync.Mutex
	requests map[string]quota
	sockets  map[netip.Addr]int
	total    int
}

func (l *limits) allow(ip netip.Addr, category string, maximum int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.requests == nil {
		l.requests = make(map[string]quota)
	}
	key := ip.String() + "/" + category
	q := l.requests[key]
	if now.Sub(q.start) >= time.Minute {
		q = quota{start: now}
	}
	if q.count == 0 {
		// Remove stale entries only when needed, keeping lookup cost bounded.
		if len(l.requests) >= 1024 {
			for k, v := range l.requests {
				if now.Sub(v.start) >= time.Minute {
					delete(l.requests, k)
				}
			}
			if len(l.requests) >= 1024 {
				return false
			}
		}
	}
	if q.count >= maximum {
		return false
	}
	q.count++
	l.requests[key] = q
	return true
}

func (l *limits) acquire(ip netip.Addr) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= 128 || l.sockets[ip] >= 16 {
		return false
	}
	if l.sockets == nil {
		l.sockets = make(map[netip.Addr]int)
	}
	l.sockets[ip]++
	l.total++
	return true
}

func (l *limits) release(ip netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	l.sockets[ip]--
	if l.sockets[ip] == 0 {
		delete(l.sockets, ip)
	}
}
