package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	caido "github.com/caido-community/sdk-go"
)

func TestNewTokenRefresher_ValidCachedTokenSkipsDisk(t *testing.T) {
	store := newTestStore(t, t.TempDir(), "http://127.0.0.1:8080")

	valid := &StoredToken{
		AccessToken:  "valid-access-token",
		RefreshToken: "valid-refresh-token",
		ExpiresAt:    time.Now().Add(time.Hour),
	}
	if err := store.Save(valid); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Use an unreachable URL to prove no network refresh is attempted.
	refresh := NewTokenRefresher("http://127.0.0.1:1", store)

	tok, err := refresh(context.Background())
	if err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	if tok != "valid-access-token" {
		t.Fatalf("first token = %q, want %q", tok, "valid-access-token")
	}

	// Corrupt the token file on disk: if the refresher hits disk again,
	// Load() will fail. Returning the cached token proves the cache is used.
	if err := os.WriteFile(store.tokenFilePath(), []byte("{corrupt"), filePermission); err != nil {
		t.Fatalf("corrupt token file: %v", err)
	}

	tok2, err := refresh(context.Background())
	if err != nil {
		t.Fatalf("second refresh hit disk unexpectedly: %v", err)
	}
	if tok2 != "valid-access-token" {
		t.Fatalf("second token = %q, want %q", tok2, "valid-access-token")
	}
}

func TestNewTokenRefresher_EmptyStoreReturnsEmpty(t *testing.T) {
	store := newTestStore(t, t.TempDir(), "http://127.0.0.1:8080")
	refresh := NewTokenRefresher("http://127.0.0.1:8080", store)

	tok, err := refresh(context.Background())
	if err != nil {
		t.Fatalf("refresh on empty store: unexpected error: %v", err)
	}
	if tok != "" {
		t.Fatalf("refresh on empty store = %q, want empty", tok)
	}
}

func TestNewTokenRefresher_CorruptTokenFileReturnsError(t *testing.T) {
	store := newTestStore(t, t.TempDir(), "http://127.0.0.1:8080")
	if err := store.ensureTokensDir(); err != nil {
		t.Fatalf("ensureTokensDir: %v", err)
	}
	if err := os.WriteFile(store.tokenFilePath(), []byte("{not-json"), filePermission); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	refresh := NewTokenRefresher("http://127.0.0.1:8080", store)

	tok, err := refresh(context.Background())
	if err == nil {
		t.Fatalf("refresh on corrupt token file = (%q, nil), want error", tok)
	}
	if tok != "" {
		t.Errorf("token = %q, want empty on error", tok)
	}
}

func TestNewTokenRefresher_ExpiredWithoutRefreshToken(t *testing.T) {
	store := newTestStore(t, t.TempDir(), "http://127.0.0.1:8080")
	if err := store.Save(&StoredToken{
		AccessToken: "expired-access",
		ExpiresAt:   time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	refresh := NewTokenRefresher("http://127.0.0.1:8080", store)

	tok, err := refresh(context.Background())
	if err == nil {
		t.Fatalf("refresh = (%q, nil), want error", tok)
	}
	if !strings.Contains(err.Error(), "no refresh token") {
		t.Errorf("err = %q, want mention of no refresh token", err.Error())
	}
}

func TestNewTokenRefresher_PicksUpExternalRefresh(t *testing.T) {
	store := newTestStore(t, t.TempDir(), "http://127.0.0.1:8080")
	// Start with a valid token written by another process (e.g. caido-cli).
	if err := store.Save(&StoredToken{
		AccessToken:  "cli-refreshed-access",
		RefreshToken: "cli-refresh",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Unreachable URL ensures refresh endpoint is never called.
	refresh := NewTokenRefresher("http://127.0.0.1:1", store)

	tok, err := refresh(context.Background())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if tok != "cli-refreshed-access" {
		t.Fatalf("token = %q, want %q", tok, "cli-refreshed-access")
	}
}

func newMockRefreshServer(
	t *testing.T,
	delay time.Duration,
	newAccess, newRefresh string,
) (
	srv *httptest.Server,
	refreshCalls *atomic.Int32,
	projectsCalls *atomic.Int32,
	lastProjectsAuth func() string,
) {
	t.Helper()

	var (
		refCount  atomic.Int32
		projCount atomic.Int32
		authMu    sync.Mutex
		projAuth  string
	)

	expiresAt := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		var req struct {
			OperationName string `json:"operationName"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "RefreshAuthenticationToken":
			refCount.Add(1)
			if delay > 0 {
				time.Sleep(delay)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"refreshAuthenticationToken": map[string]any{
						"token": map[string]any{
							"accessToken":  newAccess,
							"refreshToken": newRefresh,
							"expiresAt":    expiresAt,
							"scopes":       []string{},
						},
						"error": nil,
					},
				},
			})
		case "ListProjects":
			projCount.Add(1)
			authMu.Lock()
			projAuth = r.Header.Get("Authorization")
			authMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"projects": []any{},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errors": []map[string]string{
					{"message": "unexpected operation: " + req.OperationName},
				},
			})
		}
	}))
	t.Cleanup(srv.Close)

	return srv, &refCount, &projCount, func() string {
		authMu.Lock()
		defer authMu.Unlock()
		return projAuth
	}
}

func TestNewTokenRefresher_ExpiredTokenRefreshesOnceNoRecursion(t *testing.T) {
	srv, refreshCalls, projectsCalls, lastProjectsAuth := newMockRefreshServer(
		t, 0, "fresh-access-token", "fresh-refresh-token",
	)

	store := newTestStore(t, t.TempDir(), srv.URL)
	if err := store.Save(&StoredToken{
		AccessToken:  "expired-access-token",
		RefreshToken: "old-refresh-token",
		ExpiresAt:    time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	client, err := caido.NewClient(caido.Options{URL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.SetAccessToken("expired-access-token")
	client.SetTokenRefresher(NewTokenRefresher(srv.URL, store))

	// First request triggers refresh via a bare client (no recursion).
	if _, err := client.Projects.List(context.Background()); err != nil {
		t.Fatalf("first Projects.List: %v", err)
	}
	// Second request uses the in-memory cached token without refreshing again.
	if _, err := client.Projects.List(context.Background()); err != nil {
		t.Fatalf("second Projects.List: %v", err)
	}

	if got := refreshCalls.Load(); got != 1 {
		t.Errorf("RefreshAuthenticationToken calls = %d, want 1", got)
	}
	if got := projectsCalls.Load(); got != 2 {
		t.Errorf("ListProjects calls = %d, want 2", got)
	}
	if got := lastProjectsAuth(); got != "Bearer fresh-access-token" {
		t.Errorf("ListProjects Authorization = %q, want %q", got, "Bearer fresh-access-token")
	}

	persisted, err := store.Load()
	if err != nil || persisted == nil {
		t.Fatalf("store.Load: token=%v err=%v", persisted, err)
	}
	if persisted.AccessToken != "fresh-access-token" || persisted.RefreshToken != "fresh-refresh-token" {
		t.Errorf("persisted token = %+v, want fresh tokens", persisted)
	}
}

func TestNewTokenRefresher_ConcurrentRefreshSingleCall(t *testing.T) {
	srv, refreshCalls, _, _ := newMockRefreshServer(
		t, 25*time.Millisecond, "concurrent-access", "concurrent-refresh",
	)

	store := newTestStore(t, t.TempDir(), srv.URL)
	if err := store.Save(&StoredToken{
		AccessToken:  "expired-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	refresh := NewTokenRefresher(srv.URL, store)

	const goroutines = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	tokens := make([]string, goroutines)
	errs := make([]error, goroutines)

	for i := range goroutines {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			tokens[idx], errs[idx] = refresh(context.Background())
		}(i)
	}

	close(start)
	wg.Wait()

	for i := range goroutines {
		if errs[i] != nil {
			t.Errorf("goroutine %d err = %v", i, errs[i])
		}
		if tokens[i] != "concurrent-access" {
			t.Errorf("goroutine %d token = %q, want %q", i, tokens[i], "concurrent-access")
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Errorf("RefreshAuthenticationToken calls = %d, want 1", got)
	}
}

func TestStaticToken(t *testing.T) {
	tests := []struct {
		name       string
		accessEnv  string
		patEnv     string
		wantToken  string
		wantSource string
	}{
		{
			name:       "neither set",
			wantToken:  "",
			wantSource: "",
		},
		{
			name:       "access token only",
			accessEnv:  "tok-access",
			wantToken:  "tok-access",
			wantSource: "CAIDO_ACCESS_TOKEN",
		},
		{
			name:       "deprecated pat only",
			patEnv:     "tok-pat",
			wantToken:  "tok-pat",
			wantSource: "CAIDO_PAT",
		},
		{
			name:       "access token wins over pat",
			accessEnv:  "tok-access",
			patEnv:     "tok-pat",
			wantToken:  "tok-access",
			wantSource: "CAIDO_ACCESS_TOKEN",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CAIDO_ACCESS_TOKEN", tc.accessEnv)
			t.Setenv("CAIDO_PAT", tc.patEnv)

			gotToken, gotSource := StaticToken()
			if gotToken != tc.wantToken || gotSource != tc.wantSource {
				t.Fatalf(
					"StaticToken() = (%q, %q), want (%q, %q)",
					gotToken, gotSource, tc.wantToken, tc.wantSource,
				)
			}
		})
	}
}
