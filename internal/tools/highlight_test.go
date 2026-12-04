package tools_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHighlightTool(t *testing.T) {
	t.Run("request highlight with preset validates against 0.59 schema", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterHighlightTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("UpdateRequestMetadata", map[string]any{
			"updateRequestMetadata": map[string]any{
				"metadata": map[string]any{"id": "req-1", "color": "#EF4444"},
			},
		})

		result := env.CallTool(t, "caido_highlight", map[string]any{
			"kind":  "request",
			"ids":   []string{"req-1"},
			"color": "RED",
		})
		if result.IsError {
			t.Fatalf("unexpected error: %s", contentText(result))
		}

		out := testutil.UnmarshalToolResult[tools.HighlightOutput](t, result)
		if out.Kind != "request" || out.Color != "#EF4444" || out.Updated != 1 {
			t.Fatalf("unexpected output: %+v", out)
		}
		if len(out.Results) != 1 || out.Results[0].ID != "req-1" || out.Results[0].Color != "#EF4444" {
			t.Fatalf("unexpected results: %+v", out.Results)
		}

		vars := env.Mock.LastVariables("UpdateRequestMetadata")
		if vars["id"] != "req-1" {
			t.Fatalf("id var = %v, want req-1", vars["id"])
		}
		inMap, _ := vars["input"].(map[string]any)
		if inMap["color"] != "#EF4444" {
			t.Fatalf("input.color = %v, want #EF4444", inMap["color"])
		}
	})

	t.Run("clear highlight sends null color", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterHighlightTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("UpdateRequestMetadata", map[string]any{
			"updateRequestMetadata": map[string]any{
				"metadata": map[string]any{"id": "req-1", "color": nil},
			},
		})

		result := env.CallTool(t, "caido_highlight", map[string]any{
			"kind": "request",
			"ids":  []string{"req-1"},
		})
		if result.IsError {
			t.Fatalf("unexpected error: %s", contentText(result))
		}

		out := testutil.UnmarshalToolResult[tools.HighlightOutput](t, result)
		if out.Color != "" || out.Updated != 1 || out.Results[0].Color != "" {
			t.Fatalf("unexpected output: %+v", out)
		}

		vars := env.Mock.LastVariables("UpdateRequestMetadata")
		inMap, _ := vars["input"].(map[string]any)
		val, exists := inMap["color"]
		if !exists || val != nil {
			t.Fatalf("input.color = %#v (exists=%v), want explicit nil", val, exists)
		}
	})

	t.Run("ws_stream highlight with explicit hex", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterHighlightTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("UpdateStream", map[string]any{
			"updateStream": map[string]any{
				"stream": map[string]any{"id": "stream-7", "color": "#12AB34"},
				"error":  nil,
			},
		})

		result := env.CallTool(t, "caido_highlight", map[string]any{
			"kind":  "ws_stream",
			"ids":   []string{"stream-7"},
			"color": "#12AB34",
		})
		if result.IsError {
			t.Fatalf("unexpected error: %s", contentText(result))
		}

		out := testutil.UnmarshalToolResult[tools.HighlightOutput](t, result)
		if out.Kind != "ws_stream" || out.Updated != 1 || out.Results[0].Color != "#12AB34" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("ws_message highlight with partial error", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterHighlightTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("UpdateStreamWsMessage", map[string]any{
			"updateStreamWsMessage": map[string]any{
				"message": map[string]any{"id": "msg-1", "color": "#3B82F6"},
				"error":   nil,
			},
		})
		env.Mock.On("UpdateStreamWsMessage", map[string]any{
			"updateStreamWsMessage": map[string]any{
				"message": nil,
				"error": map[string]any{
					"__typename": "UnknownIdUserError",
					"code":       "UNKNOWN_ID",
					"id":         "msg-missing",
				},
			},
		})

		result := env.CallTool(t, "caido_highlight", map[string]any{
			"kind":  "ws_message",
			"ids":   []string{"msg-1", "msg-missing", ""},
			"color": "blue",
		})
		if result.IsError {
			t.Fatalf("unexpected error: %s", contentText(result))
		}

		out := testutil.UnmarshalToolResult[tools.HighlightOutput](t, result)
		if out.Updated != 1 {
			t.Fatalf("updated = %d, want 1", out.Updated)
		}
		if len(out.Results) != 3 {
			t.Fatalf("results len = %d, want 3", len(out.Results))
		}
		if out.Results[2].Error == "" {
			t.Errorf("expected per-ID error for empty ID, got %+v", out.Results[2])
		}
		// Ensure at least one of the GraphQL calls reported UnknownIdUserError.
		foundErr := false
		for _, r := range out.Results {
			if strings.Contains(r.Error, "UnknownIdUserError") {
				foundErr = true
			}
		}
		if !foundErr {
			t.Errorf("expected UnknownIdUserError in results: %+v", out.Results)
		}
	})

	t.Run("all presets resolve cleanly and batch of 20 executes", func(t *testing.T) {
		presets := []struct {
			name string
			hex  string
		}{
			{"red", "#EF4444"},
			{"orange", "#F97316"},
			{"yellow", "#EAB308"},
			{"green", "#22C55E"},
			{"blue", "#3B82F6"},
			{"purple", "#A855F7"},
			{"gray", "#6B7280"},
		}
		for _, p := range presets {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterHighlightTool(s, c)
			})
			env.Mock.ValidateAgainstSchema()
			env.Mock.On("UpdateRequestMetadata", map[string]any{
				"updateRequestMetadata": map[string]any{
					"metadata": map[string]any{"id": "req-1", "color": p.hex},
				},
			})
			res := env.CallTool(t, "caido_highlight", map[string]any{
				"kind":  "request",
				"ids":   []string{"req-1"},
				"color": p.name,
			})
			if res.IsError {
				t.Fatalf("preset %s failed: %s", p.name, contentText(res))
			}
			out := testutil.UnmarshalToolResult[tools.HighlightOutput](t, res)
			if out.Color != p.hex {
				t.Errorf("preset %s = %q, want %q", p.name, out.Color, p.hex)
			}
		}

		// Batch of 20 concurrent highlights.
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterHighlightTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("UpdateRequestMetadata", map[string]any{
			"updateRequestMetadata": map[string]any{
				"metadata": map[string]any{"id": "req-x", "color": "#22C55E"},
			},
		})
		ids := make([]string, 20)
		for i := range ids {
			ids[i] = fmt.Sprintf("req-%d", i)
		}
		res := env.CallTool(t, "caido_highlight", map[string]any{
			"kind":  "request",
			"ids":   ids,
			"color": "green",
		})
		if res.IsError {
			t.Fatalf("batch failed: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.HighlightOutput](t, res)
		if out.Updated != 20 || len(out.Results) != 20 {
			t.Fatalf("updated=%d len=%d, want 20/20", out.Updated, len(out.Results))
		}
		if got := env.Mock.Calls("UpdateRequestMetadata"); got != 20 {
			t.Fatalf("mock calls = %d, want 20", got)
		}
	})

	t.Run("input validation rejections", func(t *testing.T) {
		tooMany := make([]string, 51)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("id-%d", i)
		}
		cases := []struct {
			name string
			args map[string]any
		}{
			{"invalid kind", map[string]any{"kind": "finding", "ids": []string{"1"}}},
			{"empty ids", map[string]any{"kind": "request", "ids": []string{}}},
			{"more than 50 ids", map[string]any{"kind": "request", "ids": tooMany}},
			{"invalid color word", map[string]any{"kind": "request", "ids": []string{"1"}, "color": "magenta"}},
			{"short hex", map[string]any{"kind": "request", "ids": []string{"1"}, "color": "#FFF"}},
			{"non-hex chars", map[string]any{"kind": "request", "ids": []string{"1"}, "color": "#GGGGGG"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
					tools.RegisterHighlightTool(s, c)
				})
				res := env.CallTool(t, "caido_highlight", tc.args)
				if !res.IsError {
					t.Fatalf("expected error for %s, got success", tc.name)
				}
			})
		}
	})
}

func TestHighlightRestrictions(t *testing.T) {
	t.Run("withheld under read-only", func(t *testing.T) {
		list, _, err := listWith(t, tools.Options{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(toolNames(list), "caido_highlight") {
			t.Fatal("caido_highlight should be withheld under --read-only")
		}
	})

	t.Run("kept under enforce-scope", func(t *testing.T) {
		list, _, err := listWith(t, tools.Options{EnforceScope: true})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(toolNames(list), "caido_highlight") {
			t.Fatal("caido_highlight should be kept under --enforce-scope")
		}
	})
}
