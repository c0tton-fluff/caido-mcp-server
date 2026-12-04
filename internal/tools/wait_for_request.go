package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/gqlsub"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	caido "github.com/caido-community/sdk-go"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const createdRequestSubscription = `subscription CreatedRequest($filter: HTTPQLInput, $scopeId: ID) {
  createdRequest(filter: $filter, scopeId: $scopeId) {
    requestEdge {
      cursor
      node {
        id
        host
        port
        isTls
        method
        path
        query
        createdAt
        raw
        response {
          id
          statusCode
          roundtripTime
          length
          raw
        }
      }
    }
  }
}`

// WaitForRequestInput is the input for caido_wait_for_request.
type WaitForRequestInput struct {
	HTTPQL      string `json:"httpql,omitempty" jsonschema:"Optional HTTPQL filter for matching incoming requests"`
	ScopeID     string `json:"scopeId,omitempty" jsonschema:"Optional scope ID (from caido_list_scopes) to restrict matches"`
	WaitMs      int    `json:"waitMs,omitempty" jsonschema:"Max wait time in ms (default 15000, max 120000)"`
	UntilCount  int    `json:"untilCount,omitempty" jsonschema:"Stop after N matching requests (default 1, max 20)"`
	IncludeBody bool   `json:"includeBody,omitempty" jsonschema:"Include request and response bodies (default false; headers are always included and redacted)"`
	BodyLimit   int    `json:"bodyLimit,omitempty" jsonschema:"Max body bytes when includeBody is true (default 2000, max 65536)"`
}

// MatchedRequest is one compact captured request from createdRequest.
type MatchedRequest struct {
	ID             string                  `json:"id"`
	Method         string                  `json:"method"`
	URL            string                  `json:"url"`
	CreatedAt      string                  `json:"createdAt"`
	StatusCode     int                     `json:"statusCode,omitempty"`
	RoundtripMs    int                     `json:"roundtripMs,omitempty"`
	ResponseLength int                     `json:"responseLength,omitempty"`
	Request        *httputil.ParsedMessage `json:"request,omitempty"`
	Response       *httputil.ParsedMessage `json:"response,omitempty"`
}

// WaitForRequestOutput is the output of caido_wait_for_request.
type WaitForRequestOutput struct {
	Requests []MatchedRequest `json:"requests"`
	TimedOut bool             `json:"timedOut"`
}

type createdRequestNode struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	IsTLS     bool   `json:"isTls"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Query     string `json:"query"`
	CreatedAt int64  `json:"createdAt"`
	Raw       string `json:"raw"`
	Response  *struct {
		ID            string `json:"id"`
		StatusCode    int    `json:"statusCode"`
		RoundtripTime int    `json:"roundtripTime"`
		Length        int    `json:"length"`
		Raw           string `json:"raw"`
	} `json:"response"`
}

func formatMatchedRequest(
	n createdRequestNode, includeBody bool, bodyLimit int,
) MatchedRequest {
	out := MatchedRequest{
		ID:        n.ID,
		Method:    n.Method,
		URL:       httputil.BuildURL(n.IsTLS, n.Host, n.Port, n.Path, n.Query),
		CreatedAt: time.UnixMilli(n.CreatedAt).UTC().Format(time.RFC3339),
		Request: httputil.ParseBase64With(
			n.Raw, true, includeBody, 0, bodyLimit, httputil.EncodingAuto,
		),
	}
	if n.Response != nil {
		out.StatusCode = n.Response.StatusCode
		out.RoundtripMs = n.Response.RoundtripTime
		out.ResponseLength = n.Response.Length
		out.Response = httputil.ParseBase64With(
			n.Response.Raw, true, includeBody, 0, bodyLimit, httputil.EncodingAuto,
		)
	}
	return out
}

func waitForRequestHandler(
	client *caido.Client,
	tokenProvider func(context.Context) (string, error),
) func(context.Context, *mcp.CallToolRequest, WaitForRequestInput) (*mcp.CallToolResult, WaitForRequestOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input WaitForRequestInput,
	) (*mcp.CallToolResult, WaitForRequestOutput, error) {
		if len(input.HTTPQL) > 10000 {
			return nil, WaitForRequestOutput{}, fmt.Errorf("httpql exceeds max length of 10000")
		}
		waitMs := clampLimit(input.WaitMs, 15000, 120000)
		untilCount := clampLimit(input.UntilCount, 1, 20)
		bodyLimit := clampLimit(input.BodyLimit, defaultOOBBodyLimit, maxOOBBodyLimit)

		vars := map[string]any{}
		if input.HTTPQL != "" {
			vars["filter"] = map[string]any{"code": input.HTTPQL}
		}
		if input.ScopeID != "" {
			if err := requireScope(ctx, client, input.ScopeID); err != nil {
				return nil, WaitForRequestOutput{}, err
			}
			vars["scopeId"] = input.ScopeID
		}

		token, err := resolveSubscriptionToken(ctx, tokenProvider)
		if err != nil {
			return nil, WaitForRequestOutput{}, err
		}

		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(waitMs)*time.Millisecond)
		defer cancel()

		sub, err := gqlsub.Subscribe(waitCtx, client.WebSocketEndpoint(), token, gqlsub.Request{
			OpName:    "CreatedRequest",
			Query:     createdRequestSubscription,
			Variables: vars,
		})
		if err != nil {
			return nil, WaitForRequestOutput{}, fmt.Errorf("subscribe createdRequest: %w", err)
		}
		defer sub.Close()

		matched := make([]MatchedRequest, 0)
		timedOut, err := collectSubscriptionEvents(ctx, waitCtx, sub, func(data json.RawMessage) (bool, error) {
			var payload struct {
				CreatedRequest *struct {
					RequestEdge *struct {
						Node createdRequestNode `json:"node"`
					} `json:"requestEdge"`
				} `json:"createdRequest"`
			}
			if err := json.Unmarshal(data, &payload); err != nil {
				return false, fmt.Errorf("decode createdRequest event: %w", err)
			}
			if payload.CreatedRequest == nil || payload.CreatedRequest.RequestEdge == nil {
				return false, nil
			}
			matched = append(matched, formatMatchedRequest(
				payload.CreatedRequest.RequestEdge.Node,
				input.IncludeBody,
				bodyLimit,
			))
			return len(matched) >= untilCount, nil
		})
		if err != nil {
			return nil, WaitForRequestOutput{}, err
		}
		return nil, WaitForRequestOutput{Requests: matched, TimedOut: timedOut}, nil
	}
}

// RegisterWaitForRequestTool registers caido_wait_for_request using static token fallback.
func RegisterWaitForRequestTool(server *mcp.Server, client *caido.Client) {
	RegisterWaitForRequestToolWith(server, client, nil)
}

// RegisterWaitForRequestToolWith registers caido_wait_for_request using
// tokenProvider for WebSocket subscription authentication.
func RegisterWaitForRequestToolWith(
	server *mcp.Server,
	client *caido.Client,
	tokenProvider func(context.Context) (string, error),
) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_wait_for_request",
		Title: "Wait for Request",
		Description: "Wait in real time for matching captured HTTP requests via GraphQL subscription (optional httpql/scopeId). " +
			"Fires on capture before a response arrives (response/statusCode may be omitted; follow up with caido_get_request on id). " +
			"Sensitive headers are redacted; set includeBody:true for bodies.",
		InputSchema: schemaFor[WaitForRequestInput](func(s *jsonschema.Schema) {
			if p := prop(s, "httpql"); p != nil {
				p.MaxLength = intPtr(10000)
			}
		}),
		Annotations: readOnlyAnn(),
	}, waitForRequestHandler(client, tokenProvider))
}
