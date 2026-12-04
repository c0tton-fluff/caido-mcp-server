package gqlsub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func upgradeWS(t *testing.T, w http.ResponseWriter, r *http.Request) *websocket.Conn {
	t.Helper()
	upgrader := websocket.Upgrader{
		Subprotocols: []string{subprotocol},
		CheckOrigin:  func(*http.Request) bool { return true },
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		t.Errorf("upgrade: %v", err)
		return nil
	}
	return conn
}

func TestSubscribeAuthPingNextComplete(t *testing.T) {
	type capturedHandshake struct {
		origin     string
		authHeader string
		protocol   string
		initType   string
		initAuth   string
		subOpName  string
		subQuery   string
		gotPong    bool
	}
	doneCh := make(chan capturedHandshake, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn := upgradeWS(t, w, r)
		if conn == nil {
			return
		}
		defer func() { _ = conn.Close() }()

		var capData capturedHandshake
		capData.origin = r.Header.Get("Origin")
		capData.authHeader = r.Header.Get("Authorization")
		capData.protocol = r.Header.Get("Sec-WebSocket-Protocol")

		var initMsg struct {
			Type    string            `json:"type"`
			Payload map[string]string `json:"payload"`
		}
		if err := conn.ReadJSON(&initMsg); err != nil {
			t.Errorf("read init: %v", err)
			return
		}
		capData.initType = initMsg.Type
		capData.initAuth = initMsg.Payload["Authorization"]

		// Ping before connection_ack to exercise handshake ping/pong.
		if err := conn.WriteJSON(map[string]any{
			"type":    "ping",
			"payload": map[string]any{"n": 1},
		}); err != nil {
			t.Errorf("write handshake ping: %v", err)
			return
		}
		var pong1 struct {
			Type    string         `json:"type"`
			Payload map[string]int `json:"payload"`
		}
		if err := conn.ReadJSON(&pong1); err != nil {
			t.Errorf("read handshake pong: %v", err)
			return
		}
		if pong1.Type != "pong" || pong1.Payload["n"] != 1 {
			t.Errorf("unexpected handshake pong: %+v", pong1)
		}

		if err := conn.WriteJSON(map[string]any{"type": "connection_ack"}); err != nil {
			t.Errorf("write ack: %v", err)
			return
		}

		var subMsg struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Payload struct {
				OpName string `json:"operationName"`
				Query  string `json:"query"`
			} `json:"payload"`
		}
		if err := conn.ReadJSON(&subMsg); err != nil {
			t.Errorf("read subscribe: %v", err)
			return
		}
		capData.subOpName = subMsg.Payload.OpName
		capData.subQuery = subMsg.Payload.Query

		// Ping after subscribe to exercise readLoop ping/pong.
		if err := conn.WriteJSON(map[string]any{"type": "ping"}); err != nil {
			t.Errorf("write loop ping: %v", err)
			return
		}
		var pong2 map[string]any
		if err := conn.ReadJSON(&pong2); err != nil {
			t.Errorf("read loop pong: %v", err)
			return
		}
		capData.gotPong = pong2["type"] == "pong"

		if err := conn.WriteJSON(map[string]any{
			"id":   subMsg.ID,
			"type": "next",
			"payload": map[string]any{
				"data": map[string]any{"hello": "world"},
			},
		}); err != nil {
			t.Errorf("write next: %v", err)
			return
		}
		if err := conn.WriteJSON(map[string]any{
			"id":   subMsg.ID,
			"type": "complete",
		}); err != nil {
			t.Errorf("write complete: %v", err)
			return
		}
		doneCh <- capData
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sub, err := Subscribe(ctx, srv.URL+"/ws/graphql", "secret-tok", Request{
		OpName: "SubHello",
		Query:  "subscription SubHello { hello }",
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	var payloads []string
	for ev := range sub.Events() {
		if ev.Err != nil {
			t.Fatalf("unexpected event err: %v", ev.Err)
		}
		payloads = append(payloads, string(ev.Data))
	}
	if len(payloads) != 1 || !strings.Contains(payloads[0], `"hello":"world"`) {
		t.Fatalf("payloads = %v, want hello world", payloads)
	}

	capData := <-doneCh
	wantOrigin := srv.URL
	if capData.origin != wantOrigin {
		t.Errorf("Origin = %q, want %q", capData.origin, wantOrigin)
	}
	if capData.authHeader != "Bearer secret-tok" {
		t.Errorf("Authorization header = %q, want Bearer secret-tok", capData.authHeader)
	}
	if capData.protocol != subprotocol {
		t.Errorf("Sec-WebSocket-Protocol = %q, want %q", capData.protocol, subprotocol)
	}
	if capData.initType != "connection_init" || capData.initAuth != "Bearer secret-tok" {
		t.Errorf("init = (%q, %q), want (connection_init, Bearer secret-tok)", capData.initType, capData.initAuth)
	}
	if capData.subOpName != "SubHello" {
		t.Errorf("operationName = %q, want SubHello", capData.subOpName)
	}
	if !capData.gotPong {
		t.Error("did not receive pong in readLoop")
	}
}

func TestSubscribeNoTokenOmitsAuth(t *testing.T) {
	checked := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn := upgradeWS(t, w, r)
		if conn == nil {
			return
		}
		defer func() { _ = conn.Close() }()

		if auth := r.Header.Get("Authorization"); auth != "" {
			t.Errorf("expected empty Authorization header, got %q", auth)
		}
		var initMsg map[string]any
		if err := conn.ReadJSON(&initMsg); err != nil {
			return
		}
		if _, hasPayload := initMsg["payload"]; hasPayload {
			t.Errorf("expected no connection_init payload without token, got %v", initMsg["payload"])
		}
		_ = conn.WriteJSON(map[string]any{"type": "connection_ack"})
		var subMsg map[string]any
		_ = conn.ReadJSON(&subMsg)
		_ = conn.WriteJSON(map[string]any{"id": "1", "type": "complete"})
		checked <- struct{}{}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sub, err := Subscribe(ctx, srv.URL+"/ws/graphql", "", Request{Query: "subscription { x }"})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	for range sub.Events() {
	}
	<-checked
}

func TestSubscribeProtocolAndGraphQLErrors(t *testing.T) {
	t.Run("protocol error frame", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn := upgradeWS(t, w, r)
			if conn == nil {
				return
			}
			defer func() { _ = conn.Close() }()
			var m map[string]any
			_ = conn.ReadJSON(&m)
			_ = conn.WriteJSON(map[string]any{"type": "connection_ack"})
			_ = conn.ReadJSON(&m)
			_ = conn.WriteJSON(map[string]any{
				"id":      "1",
				"type":    "error",
				"payload": []map[string]string{{"message": "bad filter"}},
			})
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sub, err := Subscribe(ctx, srv.URL, "", Request{Query: "subscription { x }"})
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer sub.Close()

		ev := <-sub.Events()
		if ev.Err == nil || !strings.Contains(ev.Err.Error(), "bad filter") {
			t.Fatalf("got err=%v, want bad filter", ev.Err)
		}
	})

	t.Run("next with GraphQL errors", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn := upgradeWS(t, w, r)
			if conn == nil {
				return
			}
			defer func() { _ = conn.Close() }()
			var m map[string]any
			_ = conn.ReadJSON(&m)
			_ = conn.WriteJSON(map[string]any{"type": "connection_ack"})
			_ = conn.ReadJSON(&m)
			_ = conn.WriteJSON(map[string]any{
				"id":   "1",
				"type": "next",
				"payload": map[string]any{
					"errors": []map[string]string{{"message": "unauthorized"}},
				},
			})
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sub, err := Subscribe(ctx, srv.URL, "", Request{Query: "subscription { x }"})
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer sub.Close()

		ev := <-sub.Events()
		if ev.Err == nil || !strings.Contains(ev.Err.Error(), "unauthorized") {
			t.Fatalf("got err=%v, want unauthorized", ev.Err)
		}
	})
}

func TestSubscribeCancelsPromptlyOnCtxDone(t *testing.T) {
	t.Run("during handshake", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn := upgradeWS(t, w, r)
			if conn == nil {
				return
			}
			defer func() { _ = conn.Close() }()
			// Read init, never send connection_ack.
			var m map[string]any
			_ = conn.ReadJSON(&m)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := Subscribe(ctx, srv.URL, "", Request{Query: "subscription { x }"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("handshake cancel took %s", elapsed)
		}
	})

	t.Run("while waiting for events", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn := upgradeWS(t, w, r)
			if conn == nil {
				return
			}
			defer func() { _ = conn.Close() }()
			var m map[string]any
			_ = conn.ReadJSON(&m)
			_ = conn.WriteJSON(map[string]any{"type": "connection_ack"})
			_ = conn.ReadJSON(&m)
			// Hold connection open without sending events.
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		sub, err := Subscribe(ctx, srv.URL, "", Request{Query: "subscription { x }"})
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer sub.Close()

		start := time.Now()
		select {
		case ev, ok := <-sub.Events():
			if ok && !errors.Is(ev.Err, context.DeadlineExceeded) {
				t.Fatalf("unexpected event err = %v", ev.Err)
			}
		case <-time.After(time.Second):
			t.Fatal("subscription did not close promptly on ctx.Done()")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("cancel took %s", elapsed)
		}
	})
}

func TestSubscribeValidation(t *testing.T) {
	if _, err := Subscribe(context.Background(), "http://127.0.0.1:1", "", Request{}); err == nil {
		t.Fatal("expected error for empty query")
	}
	if _, err := Subscribe(context.Background(), "ftp://example.com", "", Request{Query: "subscription { a }"}); err == nil {
		t.Fatal("expected error for invalid scheme")
	}
	// Verify JSON marshaling of Request omits empty fields cleanly.
	b, err := json.Marshal(Request{Query: "subscription { a }"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "variables") {
		t.Errorf("unexpected variables key in %s", b)
	}
}

func TestSubscribeIgnoresOtherSubscriptionIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn := upgradeWS(t, w, r)
		if conn == nil {
			return
		}
		defer func() { _ = conn.Close() }()

		var m map[string]any
		if err := conn.ReadJSON(&m); err != nil {
			t.Errorf("read init: %v", err)
			return
		}
		if err := conn.WriteJSON(map[string]any{"type": "connection_ack"}); err != nil {
			t.Errorf("write ack: %v", err)
			return
		}
		if err := conn.ReadJSON(&m); err != nil {
			t.Errorf("read subscribe: %v", err)
			return
		}

		frames := []map[string]any{
			{"id": "2", "type": "next", "payload": map[string]any{"data": map[string]any{"ignored": true}}},
			{"id": "2", "type": "error", "payload": []map[string]string{{"message": "other sub failed"}}},
			{"id": "2", "type": "complete"},
			{"id": "1", "type": "next", "payload": map[string]any{"data": map[string]any{"ok": true}}},
			{"id": "1", "type": "complete"},
		}
		for _, frame := range frames {
			if err := conn.WriteJSON(frame); err != nil {
				t.Errorf("write frame %v: %v", frame["type"], err)
				return
			}
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sub, err := Subscribe(ctx, srv.URL, "", Request{Query: "subscription { ok }"})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	var payloads []string
	for ev := range sub.Events() {
		if ev.Err != nil {
			t.Fatalf("unexpected event err: %v", ev.Err)
		}
		payloads = append(payloads, string(ev.Data))
	}
	if len(payloads) != 1 || payloads[0] != `{"ok":true}` {
		t.Fatalf("payloads = %v, want [{\"ok\":true}]", payloads)
	}
}
