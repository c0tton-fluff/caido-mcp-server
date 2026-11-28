package main

import (
	"context"
	"fmt"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/auth"
	caido "github.com/caido-community/sdk-go"
	"github.com/spf13/cobra"
)

var loginCmd = &cobra.Command{
	Use:   "login",
	Short: "Authenticate with Caido",
	Long: `Authenticate with Caido using the OAuth device flow.

This command initiates an OAuth authentication flow:
1. Opens your browser to the Caido authentication page
2. Displays a code to enter in the browser
3. Waits for you to complete authentication
4. Saves the token under ~/.caido-mcp/tokens/ for later use by the 'serve' command.

Credentials are stored per instance, so you can stay logged in to several
Caido instances at once and switch between them without re-authenticating.`,
	RunE: runLogin,
}

func init() {
	rootCmd.AddCommand(loginCmd)
}

func runLogin(cmd *cobra.Command, args []string) error {
	caidoURL, err := getCaidoURL(cmd)
	if err != nil {
		return err
	}

	client, err := caido.NewClient(
		caido.Options{URL: caidoURL},
	)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}

	authenticator, err := auth.NewAuthenticator(client, caidoURL)
	if err != nil {
		return fmt.Errorf(
			"failed to create authenticator: %w", err,
		)
	}

	ctx, cancel := context.WithTimeout(
		context.Background(), 5*time.Minute,
	)
	defer cancel()

	token, err := authenticator.EnsureAuthenticated(ctx)
	if err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}

	// Verify the token works
	client.SetAccessToken(token)
	_, err = client.Projects.List(ctx)
	if err != nil {
		return fmt.Errorf(
			"token verification failed: %w", err,
		)
	}

	fmt.Println()
	fmt.Println(
		"You can now use 'caido-mcp-server serve' " +
			"to start the MCP server.",
	)

	return nil
}
