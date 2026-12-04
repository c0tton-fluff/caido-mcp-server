package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/gqlsub"
	caido "github.com/caido-community/sdk-go"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const createdOOBInteractionSubscription = `subscription CreatedOOBInteraction {
  createdOOBInteraction {
    interactionEdge {
      cursor
      node {` + oobInteractionFields + `      }
    }
  }
}`

// OOBWaitInput is the input for caido_oob_wait.
type OOBWaitInput struct {
	Since      int64  `json:"since,omitempty" jsonschema:"Unix ms timestamp (from caido_oob_session) for race-free catch-up"`
	Tag        string `json:"tag,omitempty" jsonschema:"Filter by case-insensitive substring match on fullId"`
	Protocol   string `json:"protocol,omitempty" jsonschema:"Filter by protocol: DNS, FTP, HTTP, HTTPS, LDAP, RESPONDER, SMB, SMTP"`
	WaitMs     int    `json:"waitMs,omitempty" jsonschema:"Max wait time in ms (default 10000, max 120000)"`
	UntilCount int    `json:"untilCount,omitempty" jsonschema:"Stop after N matching interactions (default 1, max 20)"`
	BodyLimit  int    `json:"bodyLimit,omitempty" jsonschema:"Max bytes for rawRequest/rawResponse (default 2000, max 65536)"`
}

// OOBWaitOutput is the output of caido_oob_wait.
type OOBWaitOutput struct {
	Interactions []OOBInteractionSummary `json:"interactions"`
	TimedOut     bool                    `json:"timedOut"`
}

func oobWaitHandler(
	client *caido.Client,
	tokenProvider func(context.Context) (string, error),
) func(context.Context, *mcp.CallToolRequest, OOBWaitInput) (*mcp.CallToolResult, OOBWaitOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input OOBWaitInput,
	) (*mcp.CallToolResult, OOBWaitOutput, error) {
		if err := validateOOBProtocol(input.Protocol); err != nil {
			return nil, OOBWaitOutput{}, err
		}
		waitMs := clampLimit(input.WaitMs, 10000, 120000)
		untilCount := clampLimit(input.UntilCount, 1, 20)
		bodyLimit := clampLimit(input.BodyLimit, defaultOOBBodyLimit, maxOOBBodyLimit)
		tag := strings.TrimSpace(input.Tag)

		token, err := resolveSubscriptionToken(ctx, tokenProvider)
		if err != nil {
			return nil, OOBWaitOutput{}, err
		}

		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(waitMs)*time.Millisecond)
		defer cancel()

		// Subscribe FIRST so no interaction arriving during catch-up is missed.
		sub, err := gqlsub.Subscribe(waitCtx, client.WebSocketEndpoint(), token, gqlsub.Request{
			OpName: "CreatedOOBInteraction",
			Query:  createdOOBInteractionSubscription,
		})
		if err != nil {
			return nil, OOBWaitOutput{}, fmt.Errorf("subscribe createdOOBInteraction: %w", err)
		}
		defer sub.Close()

		matched := make([]OOBInteractionSummary, 0)
		seen := make(map[string]bool)
		addNode := func(node oobInteractionNode) bool {
			if seen[node.ID] {
				return false
			}
			if input.Since > 0 && node.Timestamp < input.Since {
				return false
			}
			if !matchesOOBFilter(node, input.Protocol, tag) {
				return false
			}
			seen[node.ID] = true
			matched = append(matched, formatOOBInteraction(node, bodyLimit))
			return len(matched) >= untilCount
		}

		if input.Since > 0 {
			after := ""
			for range maxOOBListPages {
				conn, err := fetchOOBInteractionsPage(waitCtx, client, after, oobListPageSize)
				if err != nil {
					if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
						return nil, OOBWaitOutput{Interactions: matched, TimedOut: true}, nil
					}
					return nil, OOBWaitOutput{}, err
				}
				for _, edge := range conn.Edges {
					if addNode(edge.Node) {
						return nil, OOBWaitOutput{Interactions: matched, TimedOut: false}, nil
					}
				}
				if !conn.PageInfo.HasNextPage || conn.PageInfo.EndCursor == nil || len(conn.Edges) == 0 {
					break
				}
				nextAfter := *conn.PageInfo.EndCursor
				if nextAfter == "" || nextAfter == after {
					break
				}
				after = nextAfter
			}
		}

		timedOut, err := collectSubscriptionEvents(ctx, waitCtx, sub, func(data json.RawMessage) (bool, error) {
			var payload struct {
				CreatedOOBInteraction *struct {
					InteractionEdge *oobInteractionEdge `json:"interactionEdge"`
				} `json:"createdOOBInteraction"`
			}
			if err := json.Unmarshal(data, &payload); err != nil {
				return false, fmt.Errorf("decode createdOOBInteraction event: %w", err)
			}
			if payload.CreatedOOBInteraction == nil || payload.CreatedOOBInteraction.InteractionEdge == nil {
				return false, nil
			}
			return addNode(payload.CreatedOOBInteraction.InteractionEdge.Node), nil
		})
		if err != nil {
			return nil, OOBWaitOutput{}, err
		}
		return nil, OOBWaitOutput{Interactions: matched, TimedOut: timedOut}, nil
	}
}

// RegisterOOBWaitTool registers caido_oob_wait using static token fallback.
func RegisterOOBWaitTool(server *mcp.Server, client *caido.Client) {
	RegisterOOBWaitToolWith(server, client, nil)
}

// RegisterOOBWaitToolWith registers caido_oob_wait using tokenProvider for
// WebSocket subscription authentication.
func RegisterOOBWaitToolWith(
	server *mcp.Server,
	client *caido.Client,
	tokenProvider func(context.Context) (string, error),
) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_oob_wait",
		Title: "Wait for OOB Interactions",
		Description: "Wait in real time for matching Caido OOB interactions via GraphQL subscription. " +
			"Pass since from caido_oob_session for race-free catch-up of callbacks fired just before waiting.",
		InputSchema: schemaFor[OOBWaitInput](func(s *jsonschema.Schema) {
			if p := prop(s, "protocol"); p != nil {
				p.Enum = anyStrings(oobProtocols)
			}
		}),
		Annotations: readOnlyAnn(),
	}, oobWaitHandler(client, tokenProvider))
}
