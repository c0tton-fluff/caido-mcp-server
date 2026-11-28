package main

import (
	"context"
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

func newOAuthClientWithProvider(caidoURL string, tok *auth.StoredToken) (*caido.Client, func(context.Context) (string, error), error) {
	client, err := caido.NewClient(caido.Options{URL: caidoURL})
	if err != nil {
		return nil, nil, fmt.Errorf("client init: %w", err)
	}
	client.SetAccessToken(tok.AccessToken)

	tokenStore, err := auth.NewTokenStore(caidoURL)
	if err != nil {
		return nil, nil, fmt.Errorf("token store: %w", err)
	}

	refresher := auth.NewTokenRefresher(caidoURL, tokenStore)
	client.SetTokenRefresher(refresher)

	return client, refresher, nil
}

func newOAuthClient(caidoURL string, tok *auth.StoredToken) (*caido.Client, error) {
	client, _, err := newOAuthClientWithProvider(caidoURL, tok)
	return client, err
}

func newClientWithProvider(cmd *cobra.Command) (*caido.Client, func(context.Context) (string, error), error) {
	url, err := getCaidoURL(cmd)
	if err != nil {
		return nil, nil, err
	}

	if token, _ := auth.StaticToken(); token != "" {
		c, err := newStaticClient(url, token)
		if err != nil {
			return nil, nil, err
		}
		tok := token
		return c, func(context.Context) (string, error) { return tok, nil }, nil
	}

	tok, err := loadToken(url)
	if err != nil {
		return nil, nil, err
	}

	return newOAuthClientWithProvider(url, tok)
}

func newClient(cmd *cobra.Command) (*caido.Client, error) {
	c, _, err := newClientWithProvider(cmd)
	return c, err
}
