package room

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func open(t *testing.T, s *Store, token string, host bool) *Subscription {
	t.Helper()
	sub, err := s.Subscribe(token, host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	return sub
}

func TestRefreshRetainsAdmissionAndPendingStatus(t *testing.T) {
	s, key, host, code := create(t, true)
	token, pending := join(t, s, code)
	id := state(host).Waiting[0].ID
	pending.Close()
	refreshed := open(t, s, token, false)
	if state(refreshed).Status != "pending" || state(host).Waiting[0].ID != id {
		t.Fatal("refresh bypassed approval or changed identity")
	}
	if err := s.Admin(key, Command{Action: "accept", ID: id}); err != nil {
		t.Fatal(err)
	}
	refreshed.Close()
	// The window starts when the last connection closes and lasts 60 seconds.
	s.mu.Lock()
	remaining := s.people[1].expiresAt.Sub(time.Now())
	s.mu.Unlock()
	if remaining < 59*time.Second || remaining > grace {
		t.Fatal(remaining)
	}
	recovered := open(t, s, token, false)
	if state(recovered).Self != id || state(recovered).Status != "admitted" {
		t.Fatal("approved identity was not recovered")
	}
	if state(recovered).Code != "" || state(recovered).Waiting != nil {
		t.Fatal("guest elevated")
	}
}

func TestExpiredCredentialCannotWinDelayedTimer(t *testing.T) {
	for _, connected := range []bool{false, true} {
		t.Run(map[bool]string{false: "unused join", true: "disconnected guest"}[connected], func(t *testing.T) {
			s, _, host, code := create(t, false)
			token, err := s.Join(code, "Avery")
			if err != nil {
				t.Fatal(err)
			}
			if connected {
				open(t, s, token, false).Close()
			}
			// Simulate a scheduler that has not run an overdue timer yet.
			s.mu.Lock()
			p := s.people[1]
			p.expiry.Stop()
			p.expiresAt = time.Now().Add(-time.Nanosecond)
			s.mu.Unlock()
			if _, err := s.Subscribe(token, false); err != ErrDenied {
				t.Fatal("expired credential restored", err)
			}
			if len(state(host).Members) != 1 {
				t.Fatal("expired member retained")
			}
		})
	}
}

func TestExpiryRemovesMemberAndNotifies(t *testing.T) {
	s, _, host, code := create(t, false)
	_, p := join(t, s, code)
	p.Close()
	_, changed := host.Snapshot()
	// Exercise the real expiry callback without a minute-long unit test.
	s.mu.Lock()
	s.people[1].expiry.Reset(time.Millisecond)
	s.mu.Unlock()
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("no expiry notification")
	}
	if len(state(host).Members) != 1 {
		t.Fatal("expired member visible")
	}
}

func TestOverlappingRefreshSockets(t *testing.T) {
	s, _, host, code := create(t, false)
	token, old := join(t, s, code)
	current := open(t, s, token, false)
	old.Close()
	if !state(host).Members[1].Online || state(current).Self != state(old).Self {
		t.Fatal("refresh overlap lost presence")
	}
	s.mu.Lock()
	timer := s.people[1].expiry
	s.mu.Unlock()
	if timer != nil {
		t.Fatal("active refresh scheduled expiry")
	}
}

func state(sub *Subscription) View { v, _ := sub.Snapshot(); return v }

func create(t *testing.T, approval bool) (*Store, string, *Subscription, string) {
	t.Helper()
	s := &Store{}
	token, err := s.Create(" Avery ", approval)
	if err != nil {
		t.Fatal(err)
	}
	host := open(t, s, token, true)
	t.Cleanup(func() { _ = s.Admin(token, Command{Action: "end"}) })
	return s, token, host, state(host).Code
}

func join(t *testing.T, s *Store, code string) (string, *Subscription) {
	t.Helper()
	token, err := s.Join(code, "Avery")
	if err != nil {
		t.Fatal(err)
	}
	return token, open(t, s, token, false)
}

func TestCreateAndEnd(t *testing.T) {
	s, key, host, code := create(t, true)
	v := state(host)
	if !v.Approval || len(v.Members) != 1 || !v.Members[0].Host || v.Members[0].Name != "Avery" ||
		len(code) != 8 || strings.Trim(code, alphabet) != "" || key == code || len(key) != 43 {
		t.Fatal(v)
	}
	if _, err := s.Create("B", true); err != ErrBusy {
		t.Fatal(err)
	}
	if _, err := s.Join("", "B"); err != ErrCode {
		t.Fatal(err)
	}
	for _, name := range []string{" ", "a\nb", strings.Repeat("a", 33)} {
		if _, err := s.Join(code, name); err != ErrName {
			t.Errorf("name %q: %v", name, err)
		}
	}
	guest, sub := join(t, s, code)
	if err := s.Admin(key, Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	if state(host).Status != "ended" || state(sub).Status != "ended" || s.IsOwner(key) {
		t.Fatal("sessions survived end")
	}
	if _, err := s.Join(code, "A"); err != ErrCode {
		t.Fatal(err)
	}
	if _, err := s.Subscribe(guest, false); err != ErrDenied {
		t.Fatal(err)
	}
	if _, err := s.Create("New", false); err != nil {
		t.Fatal(err)
	}
	if s.Admin(key, Command{Action: "end"}) != ErrDenied || state(host).Status != "ended" {
		t.Fatal("stale owner")
	}
}

func TestProtectedViewsAndModeration(t *testing.T) {
	s, owner, host, code := create(t, true)
	key, a := join(t, s, code)
	other, b := join(t, s, code)
	waiting := state(host).Waiting
	if len(waiting) != 2 || waiting[0].ID == waiting[1].ID {
		t.Fatal(waiting)
	}
	assertLimited := func(sub *Subscription, status string) {
		t.Helper()
		raw, _ := json.Marshal(state(sub))
		if string(raw) != `{"status":"`+status+`"}` {
			t.Fatal(string(raw))
		}
	}
	assertLimited(a, "pending")
	for _, fake := range []string{key, code, "", waiting[0].ID, other} {
		for _, action := range []string{"policy", "accept", "reject", "end"} {
			if s.Admin(fake, Command{Action: action, ID: waiting[0].ID}) != ErrDenied {
				t.Fatal(action)
			}
		}
		if _, err := s.Subscribe(fake, true); err != ErrDenied {
			t.Fatal("host impersonation")
		}
	}
	if _, err := s.Subscribe(owner, false); err != ErrDenied {
		t.Fatal("owner on viewer channel")
	}
	if err := s.Admin(owner, Command{Action: "accept", ID: waiting[0].ID}); err != nil {
		t.Fatal(err)
	}
	if v := state(a); v.Self != waiting[0].ID || len(v.Members) != 2 || v.Waiting != nil || v.Code != "" {
		t.Fatal(v)
	}
	assertLimited(b, "pending")
	if s.Admin(owner, Command{Action: "reject", ID: waiting[1].ID}) != nil {
		t.Fatal("reject")
	}
	assertLimited(b, "rejected")
	if _, err := s.Subscribe(other, false); err != ErrDenied {
		t.Fatal("rejected credential reused")
	}
	if err := s.Admin(owner, Command{Action: "accept", ID: waiting[1].ID}); err != ErrRequest {
		t.Fatal(err)
	}
}

func TestDuplicateNamesDirectAdmissionAndRecovery(t *testing.T) {
	s, key, host, code := create(t, false)
	token, a := join(t, s, strings.ToLower(code))
	second, b := join(t, s, code)
	id := state(a).Self
	if token == second || id == "" || state(b).Self == id || len(state(host).Members) != 3 {
		t.Fatal("identity collision")
	}
	a.Close()
	if state(host).Members[1].Online {
		t.Fatal("stale presence")
	}
	again := open(t, s, token, false)
	if state(again).Self != id || !state(host).Members[1].Online {
		t.Fatal("recovery failed")
	}
	host.Close()
	if state(open(t, s, key, true)).Code != code {
		t.Fatal("lost owner")
	}
	if s.Leave(key) != ErrDenied || s.Leave(token) != nil || state(again).Status != "ended" {
		t.Fatal("leave")
	}
}

func TestPolicyAndConcurrentDecisions(t *testing.T) {
	s, key, host, code := create(t, true)
	_, p := join(t, s, code)
	off := false
	if err := s.Admin(key, Command{Action: "policy", Approval: &off}); err != nil {
		t.Fatal(err)
	}
	_, direct := join(t, s, code)
	if state(p).Status != "pending" || state(direct).Status != "admitted" {
		t.Fatal("policy applied incorrectly")
	}
	id := state(host).Waiting[0].ID
	var wg sync.WaitGroup
	var wins atomic.Int32
	for _, action := range []string{"accept", "reject"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.Admin(key, Command{Action: action, ID: id}) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || len(state(host).Waiting) != 0 {
		t.Fatal("decision race")
	}
}
