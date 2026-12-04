package tools

import (
	"context"
	"fmt"

	gql "github.com/Khan/genqlient/graphql"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const clearOOBInteractionsMutation = `mutation ClearOOBInteractions {
  clearOOBInteractions {
    deletedIds
    error {
      __typename
      ... on PermissionDeniedUserError {
        code
        reason
      }
      ... on ReadOnlyUserError {
        code
      }
      ... on OtherUserError {
        code
      }
    }
  }
}`

// OOBClearInput is the input for caido_oob_clear.
type OOBClearInput struct{}

// OOBClearOutput is the output of caido_oob_clear.
type OOBClearOutput struct {
	Cleared      bool `json:"cleared"`
	DeletedCount int  `json:"deletedCount"`
}

func oobClearHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, OOBClearInput) (*mcp.CallToolResult, OOBClearOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input OOBClearInput,
	) (*mcp.CallToolResult, OOBClearOutput, error) {
		var data struct {
			ClearOOBInteractions struct {
				DeletedIDs []string      `json:"deletedIds"`
				Error      *oobUserError `json:"error"`
			} `json:"clearOOBInteractions"`
		}
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName: "ClearOOBInteractions",
			Query:  clearOOBInteractionsMutation,
		}, &gql.Response{Data: &data}); err != nil {
			return nil, OOBClearOutput{}, fmt.Errorf("clear OOB interactions: %w", err)
		}
		if data.ClearOOBInteractions.Error != nil {
			return nil, OOBClearOutput{}, data.ClearOOBInteractions.Error.err("clear OOB interactions")
		}
		return nil, OOBClearOutput{
			Cleared:      true,
			DeletedCount: len(data.ClearOOBInteractions.DeletedIDs),
		}, nil
	}
}

// RegisterOOBClearTool registers caido_oob_clear on the MCP server.
func RegisterOOBClearTool(server *mcp.Server, client *caido.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "caido_oob_clear",
		Title:       "Clear OOB Interactions",
		Description: "Clear all recorded Caido OOB interactions in the active session.",
		InputSchema: map[string]any{"type": "object"},
		Annotations: writeAnn(true, true, false),
	}, oobClearHandler(client))
}
