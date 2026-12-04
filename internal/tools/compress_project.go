package tools

import (
	"context"
	"fmt"

	gql "github.com/Khan/genqlient/graphql"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const startProjectCompressTaskMutation = `mutation StartProjectCompressTask($projectId: ID!) {
  startProjectCompressTask(projectId: $projectId) {
    task {
      id
      projectId
      stage
      percent
      samplesDone
      samplesTarget
      createdAt
    }
    error {
      __typename
      ... on TaskInProgressUserError { code taskId }
      ... on OtherUserError { code }
    }
  }
}`

type startProjectCompressTaskResp struct {
	StartProjectCompressTask struct {
		Task *struct {
			ID            string `json:"id"`
			ProjectID     string `json:"projectId"`
			Stage         string `json:"stage"`
			Percent       int    `json:"percent"`
			SamplesDone   int    `json:"samplesDone"`
			SamplesTarget int    `json:"samplesTarget"`
			CreatedAt     string `json:"createdAt"`
		} `json:"task"`
		Error *struct {
			Typename string `json:"__typename"`
			Code     string `json:"code"`
			TaskID   string `json:"taskId"`
		} `json:"error"`
	} `json:"startProjectCompressTask"`
}

// CompressProjectInput is the input for caido_compress_project.
type CompressProjectInput struct {
	ID string `json:"id" jsonschema:"required,Project ID to compress"`
}

// CompressProjectOutput is the output of caido_compress_project.
type CompressProjectOutput struct {
	ID            string `json:"id"`
	ProjectID     string `json:"projectId"`
	Stage         string `json:"stage"`
	Percent       int    `json:"percent"`
	SamplesDone   int    `json:"samplesDone"`
	SamplesTarget int    `json:"samplesTarget"`
	CreatedAt     string `json:"createdAt"`
}

func compressProjectHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, CompressProjectInput) (*mcp.CallToolResult, CompressProjectOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input CompressProjectInput,
	) (*mcp.CallToolResult, CompressProjectOutput, error) {
		if input.ID == "" {
			return nil, CompressProjectOutput{}, fmt.Errorf("project ID is required")
		}

		var data startProjectCompressTaskResp
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName:    "StartProjectCompressTask",
			Query:     startProjectCompressTaskMutation,
			Variables: map[string]any{"projectId": input.ID},
		}, &gql.Response{Data: &data}); err != nil {
			return nil, CompressProjectOutput{}, fmt.Errorf("compress project: %w", err)
		}

		payload := data.StartProjectCompressTask
		if e := payload.Error; e != nil {
			msg := e.Typename
			if e.Code != "" {
				msg += " (" + e.Code + ")"
			}
			if e.TaskID != "" {
				msg += fmt.Sprintf(" [taskId=%s]", e.TaskID)
			}
			return nil, CompressProjectOutput{}, fmt.Errorf("compress project: %s", msg)
		}
		task := payload.Task
		if task == nil {
			return nil, CompressProjectOutput{}, fmt.Errorf("compress project returned no task")
		}

		return nil, CompressProjectOutput{
			ID:            task.ID,
			ProjectID:     task.ProjectID,
			Stage:         task.Stage,
			Percent:       task.Percent,
			SamplesDone:   task.SamplesDone,
			SamplesTarget: task.SamplesTarget,
			CreatedAt:     task.CreatedAt,
		}, nil
	}
}

// RegisterCompressProjectTool registers the caido_compress_project tool.
func RegisterCompressProjectTool(server *mcp.Server, client *caido.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "caido_compress_project",
		Title:       "Compress Project",
		Description: `Start background compression for a project (Caido 0.60+). Returns task id, stage, percent, and sample counts.`,
		Annotations: writeAnn(false, false, false),
	}, compressProjectHandler(client))
}
