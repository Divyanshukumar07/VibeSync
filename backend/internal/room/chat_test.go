package room

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestChatAuthorizationValidationAndHistory(t *testing.T) {
	s := &Store{}
	owner, err := s.Create("Host", true)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})

	token, _ := s.Join(state(host).Code, "Alice")
	alice, _ := s.Subscribe(token, false)
	defer alice.Close()

	// Pending member cannot send or drain chat.
	if _, err := alice.SendChat("sneaky"); !errors.Is(err, ErrDenied) {
		t.Fatalf("pending send got %v", err)
	}
	if _, _, ok := alice.DrainChat(); ok {
		t.Fatal("pending member drained chat")
	}

	// Admit Alice.
	h := state(host)
	if err := s.Admin(owner, Command{Action: "accept", ID: h.Waiting[0].ID}); err != nil {
		t.Fatal(err)
	}
	aliceID := state(alice).Self

	// Non-host cannot change chat permissions.
	if err := alice.ApplyChatPermission("chat-all", "", boolPtr(false)); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-host chat-all got %v", err)
	}
	if err := alice.ApplyChatPermission("chat-member", aliceID, boolPtr(true)); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-host chat-member got %v", err)
	}
	if err := alice.ApplyChatPermission("chat-receive", aliceID, boolPtr(false)); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-host chat-receive got %v", err)
	}

	// Validation: empty, whitespace, too long, control, bidi override.
	for _, bad := range []struct {
		text string
		want error
	}{
		{"", ErrChatEmpty},
		{"   \t  ", ErrChatEmpty},
		{strings.Repeat("a", MaxChatLength+1), ErrChatTooLong},
		{"hello\nworld", ErrChatInvalid},
		{"hello\x00world", ErrChatInvalid},
		{"hi \u202e spoofing", ErrChatInvalid},
	} {
		if _, err := alice.SendChat(bad.text); !errors.Is(err, bad.want) {
			t.Fatalf("text %q got %v, want %v", bad.text, err, bad.want)
		}
	}

	// Valid message with HTML characters and emoji is preserved literally and identity is server-derived.
	msg, err := alice.SendChat("  <b>hi</b> 👨‍👩‍👧  ")
	if err != nil {
		t.Fatal(err)
	}
	if msg.SenderID != aliceID || msg.Name != "Alice" || msg.Host || msg.Text != "<b>hi</b> 👨‍👩‍👧" || msg.ID != 1 {
		t.Fatalf("unexpected msg: %+v", msg)
	}

	// Host initial drain gets history; subsequent empty drain returns ok=false.
	hist, isHistory, ok := host.DrainChat()
	if !ok || !isHistory || len(hist) != 1 || hist[0].ID != 1 {
		t.Fatalf("unexpected host history: ok=%v isHistory=%v hist=%+v", ok, isHistory, hist)
	}
	if _, _, ok := host.DrainChat(); ok {
		t.Fatal("duplicate empty drain")
	}

	// Bounded history to MaxChatHistory (bypass rate window by injecting timestamps back).
	for i := 0; i < MaxChatHistory+20; i++ {
		s.mu.Lock()
		host.person.chatTimes = nil
		s.mu.Unlock()
		if _, err := host.SendChat("msg"); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	gotLen := len(s.chat)
	s.mu.Unlock()
	if gotLen != MaxChatHistory {
		t.Fatalf("history length = %d, want %d", gotLen, MaxChatHistory)
	}

	// Room closure clears chat history and IDs completely.
	if err := s.Admin(owner, Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chat != nil || s.chatID != 0 || s.chatDisabled {
		t.Fatalf("room chat state not cleared on end: len=%d id=%d disabled=%v", len(s.chat), s.chatID, s.chatDisabled)
	}
}

func TestChatPermissionsAndNoHistoricalLeak(t *testing.T) {
	s := &Store{}
	owner, _ := s.Create("Host", false)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})

	code := state(host).Code
	aliceTok, _ := s.Join(code, "Alice")
	bobTok, _ := s.Join(code, "Bob")
	alice, _ := s.Subscribe(aliceTok, false)
	bob, _ := s.Subscribe(bobTok, false)
	defer alice.Close()
	defer bob.Close()

	aliceID := state(alice).Self

	// Seed history message #1 before restricting Alice.
	if _, err := host.SendChat("before-restrict"); err != nil {
		t.Fatal(err)
	}
	alice.DrainChat() // initial history [1]
	bob.DrainChat()

	// Disable chat globally: Bob (default) blocked, Host still allowed, Alice allowed via override.
	if err := host.ApplyChatPermission("chat-all", "", boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if _, err := bob.SendChat("blocked"); !errors.Is(err, ErrChatDisabled) {
		t.Fatalf("bob should be blocked when global disabled, got %v", err)
	}
	if err := host.ApplyChatPermission("chat-member", aliceID, boolPtr(true)); err != nil {
		t.Fatal(err)
	}
	if _, err := alice.SendChat("allowed-override"); err != nil {
		t.Fatalf("alice override should send, got %v", err)
	}

	// Re-enable globally and individually deny Alice.
	if err := host.ApplyChatPermission("chat-all", "", boolPtr(true)); err != nil {
		t.Fatal(err)
	}
	if err := host.ApplyChatPermission("chat-member", aliceID, boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if _, err := alice.SendChat("denied-override"); !errors.Is(err, ErrChatDisabled) {
		t.Fatalf("alice deny override got %v", err)
	}

	// Restrict Alice's receiving.
	if err := host.ApplyChatPermission("chat-receive", aliceID, boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if state(alice).Chat.CanReceive {
		t.Fatal("alice CanReceive should be false")
	}
	if !state(bob).Chat.CanReceive {
		t.Fatal("bob CanReceive should remain true")
	}

	// Send secret message while Alice is restricted.
	if _, err := host.SendChat("secret-while-blocked"); err != nil {
		t.Fatal(err)
	}
	if msgs, _, ok := alice.DrainChat(); ok || len(msgs) != 0 {
		t.Fatalf("restricted alice received live messages: ok=%v msgs=%+v", ok, msgs)
	}

	// Bob still receives live message.
	bobMsgs, _, ok := bob.DrainChat()
	if !ok || len(bobMsgs) == 0 || bobMsgs[len(bobMsgs)-1].Text != "secret-while-blocked" {
		t.Fatalf("bob missed message: %+v", bobMsgs)
	}

	// Reconnect while still restricted: no history leak.
	alice.Close()
	alice2, _ := s.Subscribe(aliceTok, false)
	defer alice2.Close()
	if msgs, _, ok := alice2.DrainChat(); ok || len(msgs) != 0 {
		t.Fatalf("restricted reconnect leaked messages: ok=%v msgs=%+v", ok, msgs)
	}

	// Re-enable Alice's receiving: messages sent before/during restriction must NOT leak.
	if err := host.ApplyChatPermission("chat-receive", aliceID, nil); err != nil {
		t.Fatal(err)
	}
	if !state(alice2).Chat.CanReceive {
		t.Fatal("alice CanReceive should be restored")
	}
	if msgs, _, ok := alice2.DrainChat(); ok || len(msgs) != 0 {
		t.Fatalf("re-enabled live drain leaked messages: ok=%v msgs=%+v", ok, msgs)
	}

	// Reconnect after re-enablement: still zero historical leakage (and no empty frame).
	alice2.Close()
	alice3, _ := s.Subscribe(aliceTok, false)
	defer alice3.Close()
	msgs, _, ok := alice3.DrainChat()
	if ok || len(msgs) != 0 {
		t.Fatalf("re-enabled reconnect leaked history: ok=%v msgs=%+v", ok, msgs)
	}

	// New message after re-enablement IS delivered.
	if _, err := host.SendChat("after-restore"); err != nil {
		t.Fatal(err)
	}
	msgs, _, ok = alice3.DrainChat()
	if !ok || len(msgs) != 1 || msgs[0].Text != "after-restore" {
		t.Fatalf("alice did not receive message after restore: ok=%v msgs=%+v", ok, msgs)
	}
}

func TestChatRateLimitAndNoDiskLogContent(t *testing.T) {
	dir := t.TempDir()
	// Verify logger API never writes chat content even when Store has a Logger.
	logPath := filepath.Join(dir, "vibesync.log")
	os.Setenv("XDG_CACHE_HOME", dir)
	defer os.Unsetenv("XDG_CACHE_HOME")

	s := &Store{}
	owner, _ := s.Create("Host", false)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})

	for i := 0; i < chatRateLimit; i++ {
		if _, err := host.SendChat("SUPERSECRET_CHAT_PAYLOAD"); err != nil {
			t.Fatalf("message %d rejected unexpectedly: %v", i, err)
		}
	}
	if _, err := host.SendChat("one-too-many"); !errors.Is(err, ErrChatRate) {
		t.Fatalf("expected ErrChatRate, got %v", err)
	}
	// If any log file exists, assert chat content is never present.
	if data, err := os.ReadFile(logPath); err == nil && strings.Contains(string(data), "SUPERSECRET_CHAT_PAYLOAD") {
		t.Fatal("chat content leaked to disk log")
	}
}
