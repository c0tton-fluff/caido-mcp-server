package tools

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	gql "github.com/Khan/genqlient/graphql"
	caido "github.com/caido-community/sdk-go"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxHighlightIDs      = 50
	highlightConcurrency = 8
)

var highlightPresetColors = map[string]string{
	"red":    "#EF4444",
	"orange": "#F97316",
	"yellow": "#EAB308",
	"green":  "#22C55E",
	"blue":   "#3B82F6",
	"purple": "#A855F7",
	"gray":   "#6B7280",
}

var highlightHexRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

const updateRequestMetadataMutation = `mutation UpdateRequestMetadata($id: ID!, $input: UpdateRequestMetadataInput!) {
  updateRequestMetadata(id: $id, input: $input) {
    metadata { id color }
  }
}`

const updateStreamMutation = `mutation UpdateStream($id: ID!, $input: UpdateStreamInput!) {
  updateStream(id: $id, input: $input) {
    stream { id color }
    error {
      __typename
      ... on UnknownIdUserError { code id }
      ... on OtherUserError { code }
    }
  }
}`

const updateStreamWsMessageMutation = `mutation UpdateStreamWsMessage($id: ID!, $input: UpdateStreamWsMessageInput!) {
  updateStreamWsMessage(id: $id, input: $input) {
    message { id color }
    error {
      __typename
      ... on UnknownIdUserError { code id }
      ... on OtherUserError { code }
    }
  }
}`

type highlightUserError struct {
	Typename string `json:"__typename"`
	Code     string `json:"code"`
	ID       string `json:"id"`
}

type highlightNode struct {
	ID    string  `json:"id"`
	Color *string `json:"color"`
}

type updateRequestMetadataResp struct {
	UpdateRequestMetadata struct {
		Metadata *highlightNode `json:"metadata"`
	} `json:"updateRequestMetadata"`
}

type updateStreamResp struct {
	UpdateStream struct {
		Stream *highlightNode      `json:"stream"`
		Error  *highlightUserError `json:"error"`
	} `json:"updateStream"`
}

type updateStreamWsMessageResp struct {
	UpdateStreamWsMessage struct {
		Message *highlightNode      `json:"message"`
		Error   *highlightUserError `json:"error"`
	} `json:"updateStreamWsMessage"`
}

// HighlightInput is the input for the caido_highlight tool.
type HighlightInput struct {
	Kind  string   `json:"kind" jsonschema:"required,Target kind: request, ws_stream, or ws_message"`
	IDs   []string `json:"ids" jsonschema:"required,Target IDs (1..50)"`
	Color string   `json:"color,omitempty" jsonschema:"Color preset (red, orange, yellow, green, blue, purple, gray) or #RRGGBB hex; omit or empty clears"`
}

// HighlightResult is the per-ID outcome of a highlight mutation.
type HighlightResult struct {
	ID    string `json:"id"`
	Color string `json:"color,omitempty"`
	Error string `json:"error,omitempty"`
}

// HighlightOutput is the output of the caido_highlight tool.
type HighlightOutput struct {
	Kind    string            `json:"kind"`
	Color   string            `json:"color,omitempty"`
	Updated int               `json:"updated"`
	Results []HighlightResult `json:"results"`
}

func resolveHighlightColor(raw string) (*string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if hex, ok := highlightPresetColors[strings.ToLower(trimmed)]; ok {
		return &hex, nil
	}
	if highlightHexRe.MatchString(trimmed) {
		return &trimmed, nil
	}
	return nil, fmt.Errorf(
		"invalid color %q: use a preset (red, orange, yellow, green, blue, purple, gray), #RRGGBB hex, or empty to clear",
		raw,
	)
}

func formatHighlightError(e *highlightUserError) string {
	if e.Code != "" {
		return fmt.Sprintf("%s (%s)", e.Typename, e.Code)
	}
	return e.Typename
}

func highlightOne(
	ctx context.Context,
	client *caido.Client,
	kind, id string,
	color *string,
) HighlightResult {
	if strings.TrimSpace(id) == "" {
		return HighlightResult{ID: id, Error: "id must not be empty"}
	}

	var colorVal any
	if color != nil {
		colorVal = *color
	}
	vars := map[string]any{
		"id":    id,
		"input": map[string]any{"color": colorVal},
	}

	var node *highlightNode
	var payloadErr *highlightUserError

	switch kind {
	case "request":
		var data updateRequestMetadataResp
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName:    "UpdateRequestMetadata",
			Query:     updateRequestMetadataMutation,
			Variables: vars,
		}, &gql.Response{Data: &data}); err != nil {
			return HighlightResult{ID: id, Error: err.Error()}
		}
		node = data.UpdateRequestMetadata.Metadata
	case "ws_stream":
		var data updateStreamResp
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName:    "UpdateStream",
			Query:     updateStreamMutation,
			Variables: vars,
		}, &gql.Response{Data: &data}); err != nil {
			return HighlightResult{ID: id, Error: err.Error()}
		}
		node = data.UpdateStream.Stream
		payloadErr = data.UpdateStream.Error
	case "ws_message":
		var data updateStreamWsMessageResp
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName:    "UpdateStreamWsMessage",
			Query:     updateStreamWsMessageMutation,
			Variables: vars,
		}, &gql.Response{Data: &data}); err != nil {
			return HighlightResult{ID: id, Error: err.Error()}
		}
		node = data.UpdateStreamWsMessage.Message
		payloadErr = data.UpdateStreamWsMessage.Error
	default:
		return HighlightResult{ID: id, Error: fmt.Sprintf("unknown kind %q", kind)}
	}

	if payloadErr != nil {
		return HighlightResult{ID: id, Error: formatHighlightError(payloadErr)}
	}
	if node == nil {
		return HighlightResult{ID: id, Error: "mutation returned no item"}
	}
	out := HighlightResult{ID: node.ID}
	if node.Color != nil {
		out.Color = *node.Color
	}
	return out
}

func highlightHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, HighlightInput) (*mcp.CallToolResult, HighlightOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input HighlightInput,
	) (*mcp.CallToolResult, HighlightOutput, error) {
		switch input.Kind {
		case "request", "ws_stream", "ws_message":
		default:
			return nil, HighlightOutput{}, fmt.Errorf(
				"unknown kind %q: use request, ws_stream, or ws_message",
				input.Kind,
			)
		}
		if len(input.IDs) == 0 {
			return nil, HighlightOutput{}, fmt.Errorf(
				"ids is required and must not be empty",
			)
		}
		if len(input.IDs) > maxHighlightIDs {
			return nil, HighlightOutput{}, fmt.Errorf(
				"max %d ids per call, got %d", maxHighlightIDs, len(input.IDs),
			)
		}

		colorPtr, err := resolveHighlightColor(input.Color)
		if err != nil {
			return nil, HighlightOutput{}, err
		}

		results := make([]HighlightResult, len(input.IDs))
		sem := make(chan struct{}, highlightConcurrency)
		var wg sync.WaitGroup
		for i, id := range input.IDs {
			wg.Add(1)
			go func(idx int, itemID string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				defer func() {
					if r := recover(); r != nil {
						results[idx] = HighlightResult{
							ID:    itemID,
							Error: fmt.Sprintf("highlight failed: %v", r),
						}
					}
				}()
				results[idx] = highlightOne(ctx, client, input.Kind, itemID, colorPtr)
			}(i, id)
		}
		wg.Wait()

		updated := 0
		for _, r := range results {
			if r.Error == "" {
				updated++
			}
		}

		resolved := ""
		if colorPtr != nil {
			resolved = *colorPtr
		}
		return nil, HighlightOutput{
			Kind:    input.Kind,
			Color:   resolved,
			Updated: updated,
			Results: results,
		}, nil
	}
}

// RegisterHighlightTool registers the caido_highlight tool.
func RegisterHighlightTool(server *mcp.Server, client *caido.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_highlight",
		Title: "Highlight Traffic",
		Description: "Set or clear color highlights on up to 50 HTTP requests, WebSocket streams, or WebSocket messages. " +
			"Presets: red, orange, yellow, green, blue, purple, gray, or #RRGGBB hex; omit/empty clears.",
		InputSchema: schemaFor[HighlightInput](func(s *jsonschema.Schema) {
			if p := prop(s, "kind"); p != nil {
				p.Enum = []any{"request", "ws_stream", "ws_message"}
			}
			if p := prop(s, "ids"); p != nil {
				p.MinItems = intPtr(1)
				p.MaxItems = intPtr(maxHighlightIDs)
			}
		}),
		Annotations: writeAnn(false, true, false),
	}, highlightHandler(client))
}
