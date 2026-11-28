package auth

import (
	"context"
	"fmt"
	"os"
	"sync"

	caido "github.com/caido-community/sdk-go"
)

// NewTokenRefresher returns a caido.TokenRefreshFunc backed by store.
//
// The returned callback caches the latest non-expired token in memory so
// GraphQL requests do not read from disk on every call, and serializes
// refreshes with a mutex so concurrent requests on an expired token trigger
// only a single RefreshAuthenticationToken call. When a refresh is needed, it
// uses a bare caido.Client without a refresher attached so the refresh call
// itself cannot recurse through the SDK's auth transport.
func NewTokenRefresher(caidoURL string, store *TokenStore) caido.TokenRefreshFunc {
	var (
		mu     sync.Mutex
		cached *StoredToken
	)

	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()

		if store == nil {
			return "", fmt.Errorf("token store is nil")
		}

		if cached != nil && !store.IsExpired(cached) {
			return cached.AccessToken, nil
		}

		stored, err := store.Load()
		if err != nil {
			return "", fmt.Errorf("load token: %w", err)
		}
		if stored == nil {
			cached = nil
			return "", nil
		}

		if !store.IsExpired(stored) {
			cached = stored
			return stored.AccessToken, nil
		}

		if stored.RefreshToken == "" {
			return "", fmt.Errorf("token expired, no refresh token")
		}

		// Use a bare client with no token refresher so calling
		// RefreshAuthenticationToken cannot recurse back into this callback.
		bareClient, err := caido.NewClient(caido.Options{URL: caidoURL})
		if err != nil {
			return "", fmt.Errorf("create refresh client: %w", err)
		}
		if stored.AccessToken != "" {
			bareClient.SetAccessToken(stored.AccessToken)
		}

		refreshed, err := RefreshAndSave(ctx, bareClient, store, stored.RefreshToken)
		if err != nil {
			return "", err
		}

		cached = refreshed
		return refreshed.AccessToken, nil
	}
}

// StaticToken returns the Caido GraphQL access token from the environment,
// preferring CAIDO_ACCESS_TOKEN and falling back to the deprecated CAIDO_PAT.
// The second return value names the variable the token was read from ("" if
// neither is set).
func StaticToken() (token, source string) {
	if t := os.Getenv("CAIDO_ACCESS_TOKEN"); t != "" {
		return t, "CAIDO_ACCESS_TOKEN"
	}
	if t := os.Getenv("CAIDO_PAT"); t != "" {
		fmt.Fprintln(os.Stderr,
			"warning: CAIDO_PAT is deprecated; rename it to CAIDO_ACCESS_TOKEN")
		return t, "CAIDO_PAT"
	}
	return "", ""
}
