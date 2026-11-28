package tools

import (
	"bytes"
	"context"
	"fmt"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/replay"
	caido "github.com/caido-community/sdk-go"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxBatchRequests caps one caido_batch_send call. The struct tag and the
// tool description repeat the number as text, so change all three together.
const maxBatchRequests = 50

// BatchSendInput is the input for the batch_send tool.
type BatchSendInput struct {
	Requests    []BatchRequestItem `json:"requests" jsonschema:"required,Array of requests to send in parallel (max 50)"`
	Concurrency int                `json:"concurrency,omitempty" jsonschema:"Parallel session count (default 5, max 20)"`
	BodyLimit   int                `json:"bodyLimit,omitempty" jsonschema:"Response body byte limit per request (default 2000)"`
	IncludeBody *bool              `json:"includeBody,omitempty" jsonschema:"Include response body text per result (default false - bodies omitted to save tokens). The response fingerprint (title, redirect target, cookie names, word count) is always populated regardless of this setting."`
	Marker      string             `json:"marker,omitempty" jsonschema:"Optional string to search for in each response body; when set, result.reflected reports whether it was found"`
}

// BatchRequestItem is a single request in the batch.
type BatchRequestItem struct {
	Label     string `json:"label" jsonschema:"required,Identifier for this request in results (e.g. owner, cross, noauth, val-1)"`
	Raw       string `json:"raw" jsonschema:"required,Full raw HTTP request including headers and body"`
	Host      string `json:"host,omitempty" jsonschema:"Target host (overrides Host header)"`
	Port      int    `json:"port,omitempty" jsonschema:"Target port (default based on TLS)"`
	TLS       *bool  `json:"tls,omitempty" jsonschema:"Use HTTPS (default true)"`
	SessionID string `json:"sessionId,omitempty" jsonschema:"Replay session ID for cookie jar (auto-injects session cookies and persists Set-Cookie across calls sharing the same ID)"`
}

// BatchSendResult mirrors replay.BatchResult with the fingerprint-expansion
// fields this tool adds (Reflected). It is a standalone type rather than
// embedding replay.BatchResult so the MCP output schema stays a plain flat
// object; internal/replay's wire shape is not owned by this tool.
type BatchSendResult struct {
	Label       string                  `json:"label"`
	StatusCode  int                     `json:"statusCode,omitempty"`
	RoundtripMs int                     `json:"roundtripMs,omitempty"`
	Request     *httputil.ParsedMessage `json:"request,omitempty"`
	Response    *httputil.ParsedMessage `json:"response,omitempty"`
	Error       string                  `json:"error,omitempty"`
	Reflected   *bool                   `json:"reflected,omitempty"`
}

// BatchSendOutput is the output of the batch_send tool.
type BatchSendOutput struct {
	Results []BatchSendResult `json:"results"`
	Summary string            `json:"summary"`
}

// batchSendHandler creates the handler function for batch_send.
func batchSendHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, BatchSendInput) (*mcp.CallToolResult, BatchSendOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input BatchSendInput,
	) (*mcp.CallToolResult, BatchSendOutput, error) {
		n := len(input.Requests)
		if n == 0 {
			return nil, BatchSendOutput{}, fmt.Errorf(
				"requests array is required and must not be empty",
			)
		}
		if n > maxBatchRequests {
			return nil, BatchSendOutput{}, fmt.Errorf(
				"max %d requests per batch, got %d", maxBatchRequests, n,
			)
		}

		// Validate each request.
		for i, r := range input.Requests {
			if r.Raw == "" {
				return nil, BatchSendOutput{}, fmt.Errorf(
					"requests[%d]: raw HTTP request is required", i,
				)
			}
			if err := checkRawSize(fmt.Sprintf("requests[%d]", i), r.Raw); err != nil {
				return nil, BatchSendOutput{}, err
			}
			if r.Label == "" {
				input.Requests[i].Label = fmt.Sprintf("req-%d", i+1)
			}
		}

		// Convert to internal batch request format.
		batchReqs := make([]replay.BatchRequest, n)
		for i, r := range input.Requests {
			batchReqs[i] = replay.BatchRequest{
				Label:     r.Label,
				Raw:       r.Raw,
				Host:      r.Host,
				Port:      r.Port,
				TLS:       r.TLS,
				SessionID: r.SessionID,
			}
		}

		bodyLimit := input.BodyLimit
		if bodyLimit <= 0 {
			bodyLimit = httputil.DefaultBodyLimit
		}
		includeBody := false
		if input.IncludeBody != nil {
			includeBody = *input.IncludeBody
		}

		rawResults := replay.RunBatch(
			ctx, client, batchReqs, input.Concurrency, bodyLimit,
		)

		// Enrich each result's fingerprint with response-only details
		// (status code, title, redirect target, cookie names, word count)
		// and marker-reflection detection against the FULL untruncated body
		// captured in r.FullResponseBody, and populate SetCookies from the
		// unredacted cookie names in r.RawSetCookieNames. Build the summary
		// line from the same pass.
		results := make([]BatchSendResult, len(rawResults))
		ok, fail := 0, 0
		for i, r := range rawResults {
			if r.Error != "" {
				fail++
			} else {
				ok++
			}

			item := BatchSendResult{
				Label:       r.Label,
				StatusCode:  r.StatusCode,
				RoundtripMs: r.RoundtripMs,
				Request:     r.Request,
				Response:    r.Response,
				Error:       r.Error,
			}

			if r.Response != nil {
				fullBody := r.FullResponseBody
				if fullBody == nil && r.Response.Body != "" {
					fullBody = []byte(r.Response.Body)
				}
				if r.Response.Fingerprint != nil {
					httputil.PopulateResponseDetails(
						r.Response.Fingerprint, r.StatusCode,
						r.Response.Headers, fullBody,
					)
					if len(r.RawSetCookieNames) > 0 {
						r.Response.Fingerprint.SetCookies = r.RawSetCookieNames
					}
				}
				if input.Marker != "" {
					reflected := bytes.Contains(fullBody, []byte(input.Marker))
					item.Reflected = &reflected
				}
				if !includeBody {
					r.Response.Body = ""
					r.Response.Truncated = false
				}
			}

			results[i] = item
		}

		summary := fmt.Sprintf(
			"%d/%d succeeded", ok, n,
		)
		if fail > 0 {
			summary += fmt.Sprintf(", %d failed", fail)
		}

		return nil, BatchSendOutput{
			Results: results,
			Summary: summary,
		}, nil
	}
}

// RegisterBatchSendTool registers the batch_send tool with the
// MCP server.
func RegisterBatchSendTool(
	server *mcp.Server, client *caido.Client,
) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "caido_batch_send",
		Title:       "Batch Send Requests",
		Description: `Send multiple HTTP requests in parallel (max 50). Use for BAC token sweeps, parameter fuzzing, or endpoint sweeps. Returns statusCode, headers, and a response fingerprint per request; body text omitted by default (includeBody:true to include). marker flags reflection per result. Set sessionId per request to auto-inject and persist session cookies.`,
		InputSchema: schemaFor[BatchSendInput](func(s *jsonschema.Schema) {
			if p := prop(s, "requests"); p != nil {
				p.MaxItems = intPtr(maxBatchRequests)
			}
		}),
		Annotations: writeAnn(false, false, true),
	}, batchSendHandler(client))
}
