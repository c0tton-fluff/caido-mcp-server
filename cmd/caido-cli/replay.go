package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/replay"
	caido "github.com/caido-community/sdk-go"
)

// sendReplay sends a CRLF-normalized raw HTTP request via the Replay API
// and returns the terse-formatted response string.
func sendReplay(
	ctx context.Context,
	client *caido.Client,
	raw, host string,
	port int, useTLS bool,
	bodyLimit int, allHeaders bool,
) (string, error) {
	conn := caido.ReplayConnection{Host: host, Port: port, IsTLS: useTLS}
	sendRes, err := replay.SendNew(ctx, client, raw, conn, "", "")
	if err != nil {
		return "", fmt.Errorf("send: %w", err)
	}
	defer func() {
		if sendRes.SessionID == "" {
			return
		}
		delCtx, cancel := context.WithTimeout(
			context.WithoutCancel(ctx), 5*time.Second,
		)
		defer cancel()
		if _, delErr := client.Replay.DeleteSessions(
			delCtx, []string{sendRes.SessionID},
		); delErr != nil {
			fmt.Fprintf(
				os.Stderr,
				"caido-cli: failed to delete temporary replay session %s: %v\n",
				sendRes.SessionID, delErr,
			)
		}
	}()

	entry, err := replay.PollForEntry(
		ctx, client, sendRes.SessionID, sendRes.PreviousEntryID,
	)
	if err != nil {
		return "", err
	}

	if entry.Request == nil || entry.Request.Response == nil {
		return "", fmt.Errorf("no response received")
	}

	resp := httputil.ParseBase64(
		entry.Request.Response.Raw, true, true, 0, bodyLimit,
	)
	return fmtResp(resp, allHeaders) + "\n", nil
}
