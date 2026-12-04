package tools

import (
	"context"
	"strings"

	caido "github.com/caido-community/sdk-go"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxOOBListPages = 20
	oobListPageSize = 100
)

// OOBListInput is the input for caido_oob_list.
type OOBListInput struct {
	Limit     int    `json:"limit,omitempty" jsonschema:"Max interactions to return (default 20, max 100)"`
	After     string `json:"after,omitempty" jsonschema:"Pagination cursor from nextCursor (pages newest-first)"`
	Protocol  string `json:"protocol,omitempty" jsonschema:"Filter by protocol: DNS, FTP, HTTP, HTTPS, LDAP, RESPONDER, SMB, SMTP"`
	Tag       string `json:"tag,omitempty" jsonschema:"Filter by case-insensitive substring match on fullId"`
	BodyLimit int    `json:"bodyLimit,omitempty" jsonschema:"Max bytes for rawRequest/rawResponse (default 2000, max 65536)"`
}

// OOBListOutput is the output of caido_oob_list.
type OOBListOutput struct {
	Interactions []OOBInteractionSummary `json:"interactions"`
	HasMore      bool                    `json:"hasMore"`
	NextCursor   string                  `json:"nextCursor,omitempty"`
	TotalCount   int                     `json:"totalCount"`
}

func oobListHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, OOBListInput) (*mcp.CallToolResult, OOBListOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input OOBListInput,
	) (*mcp.CallToolResult, OOBListOutput, error) {
		if err := validateOOBProtocol(input.Protocol); err != nil {
			return nil, OOBListOutput{}, err
		}
		limit := clampLimit(input.Limit, 20, 100)
		bodyLimit := clampLimit(input.BodyLimit, defaultOOBBodyLimit, maxOOBBodyLimit)
		tag := strings.TrimSpace(input.Tag)

		output := OOBListOutput{
			Interactions: make([]OOBInteractionSummary, 0),
		}

		// Unfiltered path reads a single backward page sized to limit and
		// reverses edges so index 0 is newest.
		if input.Protocol == "" && tag == "" {
			conn, err := fetchOOBInteractionsPageBack(ctx, client, input.After, limit)
			if err != nil {
				return nil, OOBListOutput{}, err
			}
			output.TotalCount = conn.Count.Value
			for i := len(conn.Edges) - 1; i >= 0; i-- {
				output.Interactions = append(
					output.Interactions,
					formatOOBInteraction(conn.Edges[i].Node, bodyLimit),
				)
			}
			output.HasMore, output.NextCursor = pageCursor(
				conn.PageInfo.HasPreviousPage, conn.PageInfo.StartCursor,
			)
			return nil, output, nil
		}

		// Filtered path pages backward up to maxOOBListPages until limit matches
		// are collected, returning newest matches first.
		before := input.After
		lastCursor := input.After
		for range maxOOBListPages {
			conn, err := fetchOOBInteractionsPageBack(ctx, client, before, oobListPageSize)
			if err != nil {
				return nil, OOBListOutput{}, err
			}
			output.TotalCount = conn.Count.Value
			if len(conn.Edges) == 0 {
				return nil, output, nil
			}
			for i := len(conn.Edges) - 1; i >= 0; i-- {
				edge := conn.Edges[i]
				if matchesOOBFilter(edge.Node, input.Protocol, tag) {
					if len(output.Interactions) == limit {
						output.HasMore = true
						output.NextCursor = lastCursor
						return nil, output, nil
					}
					output.Interactions = append(
						output.Interactions,
						formatOOBInteraction(edge.Node, bodyLimit),
					)
				}
				lastCursor = edge.Cursor
			}
			if !conn.PageInfo.HasPreviousPage || conn.PageInfo.StartCursor == nil {
				return nil, output, nil
			}
			nextBefore := *conn.PageInfo.StartCursor
			if nextBefore == "" || nextBefore == before {
				return nil, output, nil
			}
			before = nextBefore
			lastCursor = before
			if len(output.Interactions) == limit {
				output.HasMore = true
				output.NextCursor = lastCursor
				return nil, output, nil
			}
		}

		output.HasMore = true
		output.NextCursor = lastCursor
		return nil, output, nil
	}
}

// RegisterOOBListTool registers caido_oob_list on the MCP server.
func RegisterOOBListTool(server *mcp.Server, client *caido.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_oob_list",
		Title: "List OOB Interactions",
		Description: "List recorded Caido OOB interactions, optionally filtered by protocol or canary tag. " +
			"HTTP/HTTPS headers are redacted by default.",
		InputSchema: schemaFor[OOBListInput](func(s *jsonschema.Schema) {
			if p := prop(s, "protocol"); p != nil {
				p.Enum = anyStrings(oobProtocols)
			}
		}),
		Annotations: readOnlyAnn(),
	}, oobListHandler(client))
}
