package tools

import (
	"context"
	"strings"

	gql "github.com/Khan/genqlient/graphql"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const listProjectsQuery = `query ListProjects {
  projects {
    id
    name
    status
    version
    compressionState
  }
}`

type listProjectsResp struct {
	Projects []struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		Status           string `json:"status"`
		Version          string `json:"version"`
		CompressionState string `json:"compressionState,omitempty"`
	} `json:"projects"`
}

// ListProjectsInput is the input for the list_projects tool
type ListProjectsInput struct{}

// ProjectSummary is a summary of a project
type ProjectSummary struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Status           string `json:"status"`
	Version          string `json:"version"`
	CompressionState string `json:"compressionState,omitempty"`
	IsCurrent        bool   `json:"isCurrent"`
}

// ListProjectsOutput is the output of the list_projects tool
type ListProjectsOutput struct {
	Projects []ProjectSummary `json:"projects"`
}

// listProjectsHandler creates the handler function
func listProjectsHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, ListProjectsInput) (*mcp.CallToolResult, ListProjectsOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input ListProjectsInput,
	) (*mcp.CallToolResult, ListProjectsOutput, error) {
		var data listProjectsResp
		err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName: "ListProjects",
			Query:  listProjectsQuery,
		}, &gql.Response{Data: &data})
		if err != nil {
			// Fall back to the pre-0.60 sdk-go query when targeting older Caido
			// servers that do not expose Project.compressionState.
			if !strings.Contains(err.Error(), "compressionState") {
				return nil, ListProjectsOutput{}, err
			}
			legacyResp, legacyErr := client.Projects.List(ctx)
			if legacyErr != nil {
				return nil, ListProjectsOutput{}, legacyErr
			}
			for _, p := range legacyResp.Projects {
				data.Projects = append(data.Projects, struct {
					ID               string `json:"id"`
					Name             string `json:"name"`
					Status           string `json:"status"`
					Version          string `json:"version"`
					CompressionState string `json:"compressionState,omitempty"`
				}{
					ID:      p.Id,
					Name:    p.Name,
					Status:  string(p.Status),
					Version: p.Version,
				})
			}
		}

		currentResp, err := client.Projects.GetCurrent(ctx)
		if err != nil {
			return nil, ListProjectsOutput{}, err
		}

		var currentID string
		if currentResp.CurrentProject != nil {
			currentID = currentResp.CurrentProject.Project.Id
		}

		output := ListProjectsOutput{
			Projects: make(
				[]ProjectSummary, 0,
				len(data.Projects),
			),
		}

		for _, p := range data.Projects {
			output.Projects = append(
				output.Projects, ProjectSummary{
					ID:               p.ID,
					Name:             p.Name,
					Status:           p.Status,
					Version:          p.Version,
					CompressionState: p.CompressionState,
					IsCurrent:        p.ID == currentID,
				},
			)
		}

		return nil, output, nil
	}
}

// RegisterListProjectsTool registers the tool
func RegisterListProjectsTool(
	server *mcp.Server, client *caido.Client,
) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_list_projects",
		Title: "List Projects",
		Description: `List projects. Returns id/name/status/version/compressionState. ` +
			`Current project marked with isCurrent.`,
		Annotations: readOnlyAnn(),
	}, listProjectsHandler(client))
}
