package tools_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCreateProjectCompressed(t *testing.T) {
	t.Run("compressed true sends CreateProjectCompressed with compressed flag", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterCreateProjectTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("CreateProjectCompressed", map[string]any{
			"createProject": map[string]any{
				"project": map[string]any{
					"id":               "p-comp",
					"name":             "CompressedProj",
					"compressionState": "COMPRESSED",
				},
				"error": nil,
			},
		})

		res := env.CallTool(t, "caido_create_project", map[string]any{
			"name":       "CompressedProj",
			"compressed": true,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}

		out := testutil.UnmarshalToolResult[tools.CreateProjectOutput](t, res)
		if out.ID != "p-comp" || out.Name != "CompressedProj" || out.CompressionState != "COMPRESSED" {
			t.Fatalf("unexpected output: %+v", out)
		}

		vars := env.Mock.LastVariables("CreateProjectCompressed")
		inMap, _ := vars["input"].(map[string]any)
		if inMap["name"] != "CompressedProj" || inMap["temporary"] != false || inMap["compressed"] != true {
			t.Fatalf("unexpected input vars: %#v", inMap)
		}
	})

	t.Run("compressed false keeps 0.59-compatible CreateProject path", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterCreateProjectTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("CreateProject", map[string]any{
			"createProject": map[string]any{
				"project": map[string]any{"id": "p-std", "name": "StdProj"},
				"error":   nil,
			},
		})

		res := env.CallTool(t, "caido_create_project", map[string]any{
			"name":       "StdProj",
			"compressed": false,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}

		vars := env.Mock.LastVariables("CreateProject")
		inMap, _ := vars["input"].(map[string]any)
		if _, has := inMap["compressed"]; has {
			t.Fatalf("compressed=false should not send compressed field: %#v", inMap)
		}
	})
}

func TestListProjectsCompressionState(t *testing.T) {
	t.Run("populates compressionState when returned", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterListProjectsTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ListProjects", map[string]any{
			"projects": []map[string]any{
				{"id": "p1", "name": "A", "status": "READY", "version": "0.60.0", "compressionState": "COMPRESSED"},
				{"id": "p2", "name": "B", "status": "READY", "version": "0.60.0", "compressionState": "TRAINING"},
			},
		})
		env.Mock.On("GetCurrentProject", map[string]any{
			"currentProject": map[string]any{
				"project":  map[string]any{"id": "p1", "name": "A"},
				"readOnly": false,
			},
		})

		res := env.CallTool(t, "caido_list_projects", map[string]any{})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.ListProjectsOutput](t, res)
		if len(out.Projects) != 2 {
			t.Fatalf("got %d projects, want 2", len(out.Projects))
		}
		if out.Projects[0].CompressionState != "COMPRESSED" || out.Projects[1].CompressionState != "TRAINING" {
			t.Fatalf("unexpected compression states: %+v", out.Projects)
		}
	})

	t.Run("falls back cleanly when older server rejects compressionState", func(t *testing.T) {
		mock := testutil.NewMockHandler()
		mock.On("ListProjects", map[string]any{
			"projects": []map[string]any{
				{"id": "p1", "name": "Legacy", "status": "READY", "version": "0.59.0"},
			},
		})
		mock.On("GetCurrentProject", map[string]any{
			"currentProject": nil,
		})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var req struct {
				Query string `json:"query"`
			}
			_ = json.Unmarshal(body, &req)
			if strings.Contains(req.Query, "compressionState") {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errors": []map[string]string{
						{"message": `Cannot query field "compressionState" on type "Project".`},
					},
				})
				return
			}
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			mock.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)

		client, err := caido.NewClient(caido.Options{
			URL:  srv.URL,
			Auth: caido.PATAuth("test-token"),
		})
		if err != nil {
			t.Fatalf("new caido client: %v", err)
		}

		mcpServer := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "0.0.1"}, nil)
		tools.RegisterListProjectsTool(mcpServer, client)

		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		st, ct := mcp.NewInMemoryTransports()
		go func() { _, _ = mcpServer.Connect(ctx, st, nil) }()
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatalf("mcp connect: %v", err)
		}
		t.Cleanup(func() { _ = session.Close() })

		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      "caido_list_projects",
			Arguments: map[string]any{},
		})
		if err != nil {
			t.Fatalf("call tool: %v", err)
		}
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.ListProjectsOutput](t, res)
		if len(out.Projects) != 1 || out.Projects[0].ID != "p1" || out.Projects[0].CompressionState != "" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})
}

func TestCompressProjectTool(t *testing.T) {
	t.Run("starts compress task and returns progress fields", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterCompressProjectTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("StartProjectCompressTask", map[string]any{
			"startProjectCompressTask": map[string]any{
				"task": map[string]any{
					"id":            "task-42",
					"projectId":     "proj-1",
					"stage":         "TRAIN",
					"percent":       25,
					"samplesDone":   250,
					"samplesTarget": 1000,
					"createdAt":     "2026-12-04T12:00:00Z",
				},
				"error": nil,
			},
		})

		res := env.CallTool(t, "caido_compress_project", map[string]any{"id": "proj-1"})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}

		out := testutil.UnmarshalToolResult[tools.CompressProjectOutput](t, res)
		if out.ID != "task-42" || out.ProjectID != "proj-1" || out.Stage != "TRAIN" ||
			out.Percent != 25 || out.SamplesDone != 250 || out.SamplesTarget != 1000 ||
			out.CreatedAt != "2026-12-04T12:00:00Z" {
			t.Fatalf("unexpected output: %+v", out)
		}
		vars := env.Mock.LastVariables("StartProjectCompressTask")
		if vars["projectId"] != "proj-1" {
			t.Fatalf("projectId var = %v, want proj-1", vars["projectId"])
		}
	})

	t.Run("surfaces TaskInProgressUserError", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterCompressProjectTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("StartProjectCompressTask", map[string]any{
			"startProjectCompressTask": map[string]any{
				"task": nil,
				"error": map[string]any{
					"__typename": "TaskInProgressUserError",
					"code":       "TASK_IN_PROGRESS",
					"taskId":     "task-existing",
				},
			},
		})

		res := env.CallTool(t, "caido_compress_project", map[string]any{"id": "proj-1"})
		if !res.IsError {
			t.Fatal("expected error result")
		}
		if text := contentText(res); !strings.Contains(text, "TaskInProgressUserError") || !strings.Contains(text, "task-existing") {
			t.Fatalf("expected TaskInProgressUserError and taskId in error, got: %s", text)
		}
	})

	t.Run("rejects empty project id and handles missing task or mock error", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterCompressProjectTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		if res := env.CallTool(t, "caido_compress_project", map[string]any{"id": ""}); !res.IsError {
			t.Fatal("expected error for empty id")
		}
		if res := env.CallTool(t, "caido_compress_project", map[string]any{"id": "proj-1"}); !res.IsError {
			t.Fatal("expected error when unmocked")
		}
		env.Mock.On("StartProjectCompressTask", map[string]any{
			"startProjectCompressTask": map[string]any{"task": nil, "error": nil},
		})
		if res := env.CallTool(t, "caido_compress_project", map[string]any{"id": "proj-1"}); !res.IsError {
			t.Fatal("expected error when task is nil")
		}
	})
}
