package main

import (
	"fmt"
	"os"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/auth"
	caido "github.com/caido-community/sdk-go"
	"github.com/spf13/cobra"
)

func loadToken(caidoURL string) (*auth.StoredToken, error) {
	store, err := auth.NewTokenStore(caidoURL)
	if err != nil {
		return nil, err
	}
	token, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf(
			"no token found for %s - set CAIDO_ACCESS_TOKEN or run "+
				"'caido-mcp-server login --url %s' first: %w",
			store.ServerURL(), caidoURL, err,
		)
	}
	if token == nil {
		return nil, fmt.Errorf(
			"no token found for %s - set CAIDO_ACCESS_TOKEN or run "+
				"'caido-mcp-server login --url %s' first",
			store.ServerURL(), caidoURL,
		)
	}
	return token, nil
}

func getCaidoURL(cmd *cobra.Command) (string, error) {
	u, _ := cmd.Flags().GetString("url")
	if u == "" {
		u = os.Getenv("CAIDO_URL")
	}
	if u == "" {
		return "", fmt.Errorf(
			"caido URL required: set --url or CAIDO_URL env",
		)
	}
	return u, nil
}

func newStaticClient(caidoURL, token string) (*caido.Client, error) {
	client, err := caido.NewClient(caido.Options{
		URL:  caidoURL,
		Auth: caido.PATAuth(token),
	})
	if err != nil {
		return nil, fmt.Errorf("client init: %w", err)
	}
	return client, nil
}

func newOAuthClient(caidoURL string, tok *auth.StoredToken) (*caido.Client, error) {
	client, err := caido.NewClient(caido.Options{URL: caidoURL})
	if err != nil {
		return nil, fmt.Errorf("client init: %w", err)
	}
	client.SetAccessToken(tok.AccessToken)

	tokenStore, err := auth.NewTokenStore(caidoURL)
	if err != nil {
		return nil, fmt.Errorf("token store: %w", err)
	}

	client.SetTokenRefresher(auth.NewTokenRefresher(caidoURL, tokenStore))

	return client, nil
}

func newClient(cmd *cobra.Command) (*caido.Client, error) {
	url, err := getCaidoURL(cmd)
	if err != nil {
		return nil, err
	}

	if token, _ := auth.StaticToken(); token != "" {
		return newStaticClient(url, token)
	}

	tok, err := loadToken(url)
	if err != nil {
		return nil, err
	}

	return newOAuthClient(url, tok)
}
