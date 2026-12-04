package tools

import (
	"context"
	"fmt"
	"strings"

	gql "github.com/Khan/genqlient/graphql"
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
	After     string `json:"after,omitempty" jsonschema:"Pagination cursor from nextCursor"`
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

func fetchOOBInteractionsPage(
	ctx context.Context, client *caido.Client, after string, first int,
) (oobInteractionConnection, error) {
	vars := map[string]any{"first": first}
	if after != "" {
		vars["after"] = after
	}
	var data struct {
		OOBInteractions oobInteractionConnection `json:"oobInteractions"`
	}
	if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
		OpName:    "ListOOBInteractions",
		Query:     listOOBInteractionsQuery,
		Variables: vars,
	}, &gql.Response{Data: &data}); err != nil {
		return oobInteractionConnection{}, fmt.Errorf("list OOB interactions: %w", err)
	}
	return data.OOBInteractions, nil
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

		// Unfiltered path reads a single page sized to limit.
		if input.Protocol == "" && tag == "" {
			conn, err := fetchOOBInteractionsPage(ctx, client, input.After, limit)
			if err != nil {
				return nil, OOBListOutput{}, err
			}
			output.TotalCount = conn.Count.Value
			for _, edge := range conn.Edges {
				output.Interactions = append(
					output.Interactions,
					formatOOBInteraction(edge.Node, bodyLimit),
				)
			}
			output.HasMore, output.NextCursor = pageCursor(
				conn.PageInfo.HasNextPage, conn.PageInfo.EndCursor,
			)
			return nil, output, nil
		}

		// Filtered path pages upstream up to maxOOBListPages until limit matches
		// are collected, matching list_ws_streams.
		after := input.After
		lastCursor := input.After
		for range maxOOBListPages {
			conn, err := fetchOOBInteractionsPage(ctx, client, after, oobListPageSize)
			if err != nil {
				return nil, OOBListOutput{}, err
			}
			output.TotalCount = conn.Count.Value
			if len(conn.Edges) == 0 {
				return nil, output, nil
			}
			for _, edge := range conn.Edges {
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
			if !conn.PageInfo.HasNextPage || conn.PageInfo.EndCursor == nil {
				return nil, output, nil
			}
			after = *conn.PageInfo.EndCursor
			lastCursor = after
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
