package main

import (
	"context"
	"fmt"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/auth"
	caido "github.com/caido-community/sdk-go"
	"github.com/spf13/cobra"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Check Caido instance health and auth",
	RunE:  runStatus,
}

func runStatus(cmd *cobra.Command, args []string) error {
	caidoURL, err := getCaidoURL(cmd)
	if err != nil {
		fmt.Printf("Auth: FAIL - %v\n", err)
		cmd.SilenceUsage = true
		return err
	}

	var client *caido.Client
	if token, source := auth.StaticToken(); token != "" {
		fmt.Printf("Auth: OK (static access token via %s)\n", source)
		client, err = newStaticClient(caidoURL, token)
		if err != nil {
			fmt.Printf("Instance: FAIL - %v\n", err)
			cmd.SilenceUsage = true
			return err
		}
	} else {
		tok, err := loadToken(caidoURL)
		if err != nil {
			fmt.Printf("Auth: FAIL - %v\n", err)
			cmd.SilenceUsage = true
			return err
		}

		expires := tok.ExpiresAt.Format(time.RFC3339)
		remaining := time.Until(tok.ExpiresAt).Round(time.Minute)
		if remaining > 0 {
			fmt.Printf("Auth: OK (expires %s, %v remaining)\n",
				expires, remaining,
			)
		} else {
			fmt.Printf("Auth: EXPIRED (was %s)\n", expires)
		}

		client, err = newOAuthClient(caidoURL, tok)
		if err != nil {
			fmt.Printf("Instance: FAIL - %v\n", err)
			cmd.SilenceUsage = true
			return err
		}
	}

	ctx, cancel := context.WithTimeout(
		context.Background(), 5*time.Second,
	)
	defer cancel()

	resp, err := client.Instance.GetRuntime(ctx)
	if err != nil {
		fmt.Printf("Instance: FAIL - %v\n", err)
		cmd.SilenceUsage = true
		return err
	}

	r := resp.Runtime
	fmt.Printf("Instance: OK (v%s, %s)\n", r.Version, r.Platform)
	return nil
}
