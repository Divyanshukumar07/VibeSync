package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
)

func TestWebSocketCameraSignalingAndHostOnlyPermissions(t *testing.T) {
	rooms := &room.Store{}
	hostTok, err := rooms.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), []string{"http://127.0.0.1:0"}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/live"
	hdr := http.Header{"Origin": {srv.URL}}

	hostSub, err := rooms.Subscribe(hostTok, true)
	if err != nil {
		t.Fatal(err)
	}
	hv, _ := hostSub.Snapshot()
	hostSub.Close()
	guestTok, err := rooms.Join(hv.Code, "Guest")
	if err != nil {
		t.Fatal(err)
	}

	dial := func(hello any) *websocket.Conn {
		c, _, derr := websocket.DefaultDialer.Dial(wsURL, hdr)
		if derr != nil {
			t.Fatal(derr)
		}
		if werr := c.WriteJSON(hello); werr != nil {
			t.Fatal(werr)
		}
		return c
	}
	hostHeaders := http.Header{"Origin": {srv.URL}, "Cookie": {cookieName + "=" + hostTok}}
	hostConn, _, err := websocket.DefaultDialer.Dial(wsURL, hostHeaders)
	if err != nil {
		t.Fatal(err)
	}
	defer hostConn.Close()
	_ = hostConn.WriteJSON(map[string]any{"host": true})

	guestConn := dial(map[string]any{"token": guestTok})
	defer guestConn.Close()

	// Read initial admitted views.
	var hostView, guestView room.View
	_ = hostConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := hostConn.ReadJSON(&hostView); err != nil {
		t.Fatal(err)
	}
	_ = guestConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := guestConn.ReadJSON(&guestView); err != nil {
		t.Fatal(err)
	}
	if guestView.Camera == nil || !guestView.Camera.Enabled {
		t.Fatalf("expected enabled camera view for guest: %+v", guestView.Camera)
	}

	// Guest attempting host-only camera-all is silently ignored.
	_ = guestConn.WriteJSON(map[string]any{"action": "camera-all", "allowed": false})
	time.Sleep(80 * time.Millisecond)

	// Guest activates camera explicitly and sends offer; host must receive server-derived From=guestView.Self.
	_ = guestConn.WriteJSON(map[string]any{"action": "camera-state", "active": true, "requestId": "c1"})
	_ = guestConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	sawAck := false
	for !sawAck {
		var frame map[string]any
		if err := guestConn.ReadJSON(&frame); err != nil {
			t.Fatalf("waiting for cameraAck failed: %v", err)
		}
		if ack, ok := frame["cameraAck"].(map[string]any); ok && ack["id"] == "c1" {
			if ack["accepted"] != true {
				t.Fatalf("expected camera-state accepted, got %+v", ack)
			}
			sawAck = true
		}
	}

	_ = guestConn.WriteJSON(map[string]any{
		"action": "camera-signal",
		"to":     hostView.Self,
		"kind":   "offer",
		"role":   "send",
		"data":   map[string]any{"type": "offer", "sdp": "v=0\r\n"},
	})
	_ = hostConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	sawOffer := false
	for !sawOffer {
		var frame struct {
			CameraSignal *room.CameraSignal `json:"cameraSignal"`
		}
		if err := hostConn.ReadJSON(&frame); err != nil {
			t.Fatalf("waiting for cameraSignal failed: %v", err)
		}
		if frame.CameraSignal != nil {
			if frame.CameraSignal.From != guestView.Self || frame.CameraSignal.Kind != "offer" {
				t.Fatalf("unexpected cameraSignal: %+v", frame.CameraSignal)
			}
			sawOffer = true
		}
	}
}
