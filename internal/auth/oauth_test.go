package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	caido "github.com/caido-community/sdk-go"
	"github.com/gorilla/websocket"
)

func TestParseExpiresAt_ValidRFC3339(t *testing.T) {
	want := time.Date(2030, 6, 15, 12, 30, 45, 0, time.UTC)

	got := ParseExpiresAt("2030-06-15T12:30:45Z")

	if !got.Equal(want) {
		t.Fatalf("ParseExpiresAt = %v, want %v", got, want)
	}
}

func TestParseExpiresAt_FallbackOnGarbage(t *testing.T) {
	// On parse failure the function falls back to ~now+7d. Assert the
	// returned time is within a one-minute tolerance of that target so the
	// test stays deterministic despite the internal time.Now() call.
	const week = 7 * 24 * time.Hour

	cases := map[string]string{
		"garbage": "not-a-real-timestamp",
		"empty":   "",
	}

	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			got := ParseExpiresAt(input)

			delta := time.Until(got)
			if delta < week-time.Minute || delta > week+time.Minute {
				t.Fatalf(
					"ParseExpiresAt(%q) fell %v from now, want ~%v",
					input, delta, week,
				)
			}
		})
	}
}

func TestParseWSTokenPayload_Success(t *testing.T) {
	msg := map[string]any{
		"type": "next",
		"payload": map[string]any{
			"data": map[string]any{
				"createdAuthenticationToken": map[string]any{
					"token": map[string]any{
						"accessToken":  "access-abc",
						"refreshToken": "refresh-def",
						"expiresAt":    "2030-06-15T12:30:45Z",
					},
				},
			},
		},
	}

	got, err := parseWSTokenPayload(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil {
		t.Fatal("expected a token, got nil")
		return
	}
	if got.AccessToken != "access-abc" {
		t.Errorf("AccessToken = %q, want %q", got.AccessToken, "access-abc")
	}
	if got.RefreshToken != "refresh-def" {
		t.Errorf(
			"RefreshToken = %q, want %q", got.RefreshToken, "refresh-def",
		)
	}
	want := time.Date(2030, 6, 15, 12, 30, 45, 0, time.UTC)
	if !got.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, want)
	}
}

func TestParseWSTokenPayload_ErrorTypename(t *testing.T) {
	msg := map[string]any{
		"type": "next",
		"payload": map[string]any{
			"data": map[string]any{
				"createdAuthenticationToken": map[string]any{
					"error": map[string]any{
						"__typename": "AuthenticationExpired",
					},
				},
			},
		},
	}

	got, err := parseWSTokenPayload(msg)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if got != nil {
		t.Errorf("expected nil token on error, got %+v", got)
	}
}

func TestParseWSTokenPayload_MalformedReturnsNilNil(t *testing.T) {
	cases := map[string]map[string]any{
		"missing payload": {
			"type": "next",
		},
		"payload wrong type": {
			"payload": "not-a-map",
		},
		"missing data": {
			"payload": map[string]any{},
		},
		"missing createdAuthenticationToken": {
			"payload": map[string]any{
				"data": map[string]any{},
			},
		},
		"missing token and error": {
			"payload": map[string]any{
				"data": map[string]any{
					"createdAuthenticationToken": map[string]any{},
				},
			},
		},
	}

	for name, msg := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := parseWSTokenPayload(msg)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != nil {
				t.Fatalf("expected nil token, got %+v", got)
			}
		})
	}
}

func TestIsExpired(t *testing.T) {
	s := &TokenStore{}

	if !s.IsExpired(nil) {
		t.Error("IsExpired(nil) = false, want true")
	}

	past := &StoredToken{ExpiresAt: time.Now().Add(-time.Hour)}
	if !s.IsExpired(past) {
		t.Error("IsExpired(past) = false, want true")
	}

	// Within the 5-minute skew window: expires in 3 minutes, so the store
	// should still treat it as expired.
	withinSkew := &StoredToken{ExpiresAt: time.Now().Add(3 * time.Minute)}
	if !s.IsExpired(withinSkew) {
		t.Error("IsExpired(within skew) = false, want true")
	}

	future := &StoredToken{ExpiresAt: time.Now().Add(24 * time.Hour)}
	if s.IsExpired(future) {
		t.Error("IsExpired(far future) = true, want false")
	}
}

func newTestWSServer(t *testing.T, fn func(conn *websocket.Conn)) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{
		Subprotocols: []string{"graphql-transport-ws"},
		CheckOrigin:  func(*http.Request) bool { return true },
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		fn(conn)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestWaitForToken_RejectsNonAckHandshake(t *testing.T) {
	cases := []struct {
		name string
		resp map[string]any
	}{
		{
			name: "connection_error",
			resp: map[string]any{"type": "connection_error", "payload": "denied"},
		},
		{
			name: "missing type",
			resp: map[string]any{"payload": "unexpected"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestWSServer(t, func(conn *websocket.Conn) {
				var initMsg map[string]any
				if err := conn.ReadJSON(&initMsg); err != nil {
					return
				}
				_ = conn.WriteJSON(tc.resp)
			})

			client, err := caido.NewClient(caido.Options{URL: srv.URL})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			a := &Authenticator{client: client}

			got, err := a.waitForToken(context.Background(), "req-1")
			if err == nil {
				t.Fatalf("waitForToken = %+v, want error for non-ack handshake", got)
			}
			if !strings.Contains(err.Error(), "connection_ack") {
				t.Errorf("err = %q, want mention of connection_ack", err.Error())
			}
		})
	}
}

func TestWaitForToken_CancelledContextDuringHandshake(t *testing.T) {
	releaseServer := make(chan struct{})
	gotInit := make(chan struct{})
	var initOnce sync.Once

	srv := newTestWSServer(t, func(conn *websocket.Conn) {
		var initMsg map[string]any
		if err := conn.ReadJSON(&initMsg); err != nil {
			return
		}
		initOnce.Do(func() { close(gotInit) })
		// Stall without sending connection_ack so waitForToken blocks in ReadJSON.
		<-releaseServer
	})
	// Registered after srv.Close in newTestWSServer so LIFO cleanup unblocks
	// the handler before srv.Close waits for active connections to finish.
	t.Cleanup(func() { close(releaseServer) })

	client, err := caido.NewClient(caido.Options{URL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	a := &Authenticator{client: client}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := a.waitForToken(ctx, "req-1")
		errCh <- err
	}()

	select {
	case <-gotInit:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server to receive connection_init")
	}

	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waitForToken err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waitForToken did not unblock after context cancellation during handshake")
	}
}

func TestWaitForToken_Success(t *testing.T) {
	srv := newTestWSServer(t, func(conn *websocket.Conn) {
		var initMsg map[string]any
		if err := conn.ReadJSON(&initMsg); err != nil {
			return
		}
		if err := conn.WriteJSON(map[string]any{"type": "connection_ack"}); err != nil {
			return
		}
		var subMsg map[string]any
		if err := conn.ReadJSON(&subMsg); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"id":   "1",
			"type": "next",
			"payload": map[string]any{
				"data": map[string]any{
					"createdAuthenticationToken": map[string]any{
						"token": map[string]any{
							"accessToken":  "ws-access",
							"refreshToken": "ws-refresh",
							"expiresAt":    "2030-06-15T12:30:45Z",
						},
					},
				},
			},
		})
	})

	client, err := caido.NewClient(caido.Options{URL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	a := &Authenticator{client: client}

	tok, err := a.waitForToken(context.Background(), "req-1")
	if err != nil {
		t.Fatalf("waitForToken: %v", err)
	}
	if tok.AccessToken != "ws-access" || tok.RefreshToken != "ws-refresh" {
		t.Errorf("got token %+v, want access=ws-access refresh=ws-refresh", tok)
	}
}
