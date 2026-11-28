package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// pluginPackagesFixture mirrors a GraphQL pluginPackages response with two
// packages that have backends and one frontend-only package.
func pluginPackagesFixture() map[string]any {
	return map[string]any{
		"pluginPackages": []map[string]any{
			{
				"id":          "pkg-1",
				"manifestId":  "quickssrf",
				"name":        "QuickSSRF",
				"description": "SSRF and OAST",
				"version":     "1.0.4",
				"plugins": []map[string]any{
					{
						"__typename": "PluginBackend",
						"id":         "backend-1",
						"enabled":    true,
						"manifestId": "quickssrf-backend",
						"name":       "backend",
						"state": map[string]any{
							"running": true,
							"error":   nil,
						},
					},
					{
						"__typename": "PluginFrontend",
						"id":         "frontend-1",
						"enabled":    true,
					},
				},
			},
			{
				"id":          "pkg-2",
				"manifestId":  "scanner",
				"name":        "Scanner",
				"description": "Active scanning",
				"version":     "1.0.10",
				"plugins": []map[string]any{
					{
						"__typename": "PluginBackend",
						"id":         "backend-2",
						"enabled":    true,
						"manifestId": "backend",
						"name":       "backend",
						"state": map[string]any{
							"running": true,
							"error":   nil,
						},
					},
				},
			},
			{
				"id":         "pkg-3",
				"manifestId": "ui-only",
				"name":       "UI Only",
				"version":    "0.1.0",
				"plugins": []map[string]any{
					{
						"__typename": "PluginFrontend",
						"id":         "frontend-3",
						"enabled":    true,
					},
				},
			},
		},
	}
}

func newPluginCallEnv(
	t *testing.T,
	specs []string,
	tokenProvider func(context.Context) (string, error),
	packages map[string]any,
	callStatus int,
	callBody string,
) *testutil.MCPTestEnv {
	t.Helper()
	t.Setenv("CAIDO_ACCESS_TOKEN", "")
	t.Setenv("CAIDO_PAT", "")

	allowlist, err := tools.ParsePluginAllowlist(specs)
	if err != nil {
		t.Fatalf("ParsePluginAllowlist(%v): %v", specs, err)
	}
	if tokenProvider == nil {
		tokenProvider = func(context.Context) (string, error) {
			return "test-access-token", nil
		}
	}

	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		tools.RegisterCallPluginToolWith(s, c, allowlist, tokenProvider)
	})
	env.Mock.ValidateAgainstSchema()
	env.Mock.On("PluginPackagesWithBackends", packages)
	if callStatus != 0 {
		env.Mock.OnPluginCall(callStatus, callBody)
	}
	return env
}

func successEnvelope(returns string) string {
	body, _ := json.Marshal(map[string]any{
		"kind":    "success",
		"returns": returns,
	})
	return string(body)
}

func TestParsePluginAllowlist(t *testing.T) {
	t.Run("empty returns nil", func(t *testing.T) {
		al, err := tools.ParsePluginAllowlist(nil)
		if err != nil || al != nil {
			t.Fatalf("got (%v, %v), want (nil, nil)", al, err)
		}
	})

	t.Run("wildcard and function-scoped", func(t *testing.T) {
		al, err := tools.ParsePluginAllowlist([]string{
			"QuickSSRF:createSession,quickssrf:getInteractions",
			"403bypasser",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !al.Allows("quickssrf", "createSession") || !al.Allows("QUICKSSRF", "getInteractions") {
			t.Error("expected quickssrf allowlisted functions to be permitted")
		}
		if al.Allows("quickssrf", "CreateSession") {
			t.Error("function matching must be case-sensitive")
		}
		if al.Allows("quickssrf", "deleteAll") {
			t.Error("unlisted function must be refused")
		}
		if !al.Allows("403bypasser", "anything") {
			t.Error("wildcard plugin should permit any function")
		}
		if al.Allows("scanner", "run") {
			t.Error("unlisted plugin must be refused")
		}
		wantFns := []string{"createSession", "getInteractions"}
		if got := al.AllowedFunctions("quickssrf"); !slices.Equal(got, wantFns) {
			t.Errorf("AllowedFunctions = %v, want %v", got, wantFns)
		}
	})

	t.Run("invalid and conflicting specs fail closed", func(t *testing.T) {
		bad := [][]string{
			{"   ", ""},
			{":createSession"},
			{"quickssrf:"},
			{"quickssrf:a:b"},
			{"bad plugin"},
			{"quickssrf", "quickssrf:createSession"},
			{"quickssrf:createSession", "quickssrf"},
		}
		for _, specs := range bad {
			if _, err := tools.ParsePluginAllowlist(specs); err == nil {
				t.Errorf("ParsePluginAllowlist(%v) succeeded, want error", specs)
			}
		}
	})
}

func TestCallPluginRegistrationGuards(t *testing.T) {
	hasCallPlugin := func(list []*mcp.Tool) bool {
		return slices.Contains(toolNames(list), "caido_call_plugin")
	}

	t.Run("off by default", func(t *testing.T) {
		list, _, err := listWith(t, tools.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if hasCallPlugin(list) {
			t.Fatal("caido_call_plugin must NOT be registered by default")
		}
	})

	t.Run("registered when operator opts in with --plugins", func(t *testing.T) {
		list, reported, err := listWith(t, tools.Options{
			Plugins: []string{"quickssrf:createSession"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !hasCallPlugin(list) || reported != len(list) {
			t.Fatalf("expected caido_call_plugin registered (reported %d, listed %d)", reported, len(list))
		}
	})

	t.Run("withheld under --enforce-scope even when --plugins is set", func(t *testing.T) {
		list, reported, err := listWith(t, tools.Options{
			Plugins:      []string{"quickssrf"},
			EnforceScope: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if hasCallPlugin(list) || reported != len(list) {
			t.Fatalf("caido_call_plugin must be withheld under --enforce-scope")
		}
	})

	t.Run("withheld under --read-only even when --plugins is set", func(t *testing.T) {
		list, reported, err := listWith(t, tools.Options{
			Plugins:  []string{"quickssrf"},
			ReadOnly: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if hasCallPlugin(list) || reported != len(list) {
			t.Fatalf("caido_call_plugin must be withheld under --read-only")
		}
	})

	t.Run("respects --toolsets excluding admin", func(t *testing.T) {
		list, reported, err := listWith(t, tools.Options{
			Toolsets: []string{"history"},
			Plugins:  []string{"quickssrf"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if hasCallPlugin(list) || reported != len(list) {
			t.Fatalf("caido_call_plugin must not be registered when admin toolset is excluded")
		}
	})

	t.Run("invalid --plugins fails startup even with safety modes", func(t *testing.T) {
		_, _, err := listWith(t, tools.Options{
			Plugins:      []string{"quickssrf:"},
			EnforceScope: true,
		})
		if err == nil {
			t.Fatal("expected error for malformed --plugins")
		}
	})
}

func TestCallPluginSuccess(t *testing.T) {
	returns := `{"kind":"Ok","value":{"id":"session-1","url":"http://oast.test/x"}}`
	env := newPluginCallEnv(
		t, []string{"quickssrf:createSession"}, nil,
		pluginPackagesFixture(), 200, successEnvelope(returns),
	)

	result := env.CallTool(t, "caido_call_plugin", map[string]any{
		"plugin":   "QuickSSRF",
		"function": "createSession",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}

	out := testutil.UnmarshalToolResult[tools.PluginCallOutput](t, result)
	if out.Plugin != "QuickSSRF" || out.ManifestID != "quickssrf" ||
		out.BackendID != "backend-1" || out.Function != "createSession" {
		t.Errorf("unexpected output metadata: %+v", out)
	}
	if out.TotalBytes != len(returns) {
		t.Errorf("totalBytes = %d, want %d", out.TotalBytes, len(returns))
	}
	parsed, ok := out.Result.(map[string]any)
	if !ok || parsed["kind"] != "Ok" {
		t.Fatalf("result = %#v, want object with kind=Ok", out.Result)
	}

	call := env.Mock.LastPluginCall()
	if call == nil {
		t.Fatal("the plugin route was never called")
	}
	if call.BackendID != "backend-1" || call.Name != "createSession" ||
		call.Authorization != "Bearer test-access-token" || len(call.Args) != 0 {
		t.Errorf("unexpected REST call: %+v", call)
	}
}

func TestCallPluginAllowlistCannotBeBypassed(t *testing.T) {
	// Only quickssrf:createSession is allowed. Attempting to reach scanner via
	// manifestId, display name, package id, or backend id — or calling an
	// unallowed function on quickssrf — must fail before hitting the REST route.
	env := newPluginCallEnv(
		t, []string{"quickssrf:createSession"}, nil,
		pluginPackagesFixture(), 200, successEnvelope(`{}`),
	)

	blocked := []map[string]any{
		{"plugin": "scanner", "function": "runScan"},
		{"plugin": "Scanner", "function": "runScan"},
		{"plugin": "pkg-2", "function": "runScan"},
		{"plugin": "backend-2", "function": "runScan"},
		{"plugin": "quickssrf", "function": "deleteSessions"},
		{"plugin": "pkg-1", "function": "deleteSessions"},
	}
	for _, args := range blocked {
		res := env.CallTool(t, "caido_call_plugin", args)
		if !res.IsError {
			t.Fatalf("expected allowlist refusal for %v", args)
		}
		text, _ := res.Content[0].(*mcp.TextContent)
		if text == nil || !strings.Contains(text.Text, "--plugins allowlist") {
			t.Errorf("for %v, error should mention allowlist: %v", args, text)
		}
	}
	if call := env.Mock.LastPluginCall(); call != nil {
		t.Fatalf("blocked call reached REST route: %+v", call)
	}
}

func TestCallPluginArgsEncoding(t *testing.T) {
	env := newPluginCallEnv(
		t, []string{"quickssrf"}, nil,
		pluginPackagesFixture(), 200, successEnvelope(`{}`),
	)

	result := env.CallTool(t, "caido_call_plugin", map[string]any{
		"plugin":   "quickssrf",
		"function": "updateSessionTitle",
		"args":     []any{"session-1", 42, map[string]any{"a": true}, true, nil},
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}

	call := env.Mock.LastPluginCall()
	want := []string{`"session-1"`, "42", `{"a":true}`, "true", "null"}
	if call == nil || !slices.Equal(call.Args, want) {
		t.Fatalf("args = %v, want %v", call, want)
	}
}

func TestCallPluginDisabledBackendRefused(t *testing.T) {
	packages := pluginPackagesFixture()
	backend := packages["pluginPackages"].([]map[string]any)[0]["plugins"].([]map[string]any)[0]
	backend["enabled"] = false

	env := newPluginCallEnv(t, []string{"quickssrf"}, nil, packages, 200, "")
	result := env.CallTool(t, "caido_call_plugin", map[string]any{
		"plugin":   "quickssrf",
		"function": "createSession",
	})
	if !result.IsError {
		t.Fatal("expected error for disabled backend")
	}
	text, _ := result.Content[0].(*mcp.TextContent)
	if text == nil || !strings.Contains(text.Text, "disabled") {
		t.Fatalf("error = %v, want disabled hint", text)
	}
	if call := env.Mock.LastPluginCall(); call != nil {
		t.Errorf("disabled backend reached REST route: %+v", call)
	}
}

func TestCallPluginNotRunningRefused(t *testing.T) {
	packages := pluginPackagesFixture()
	backend := packages["pluginPackages"].([]map[string]any)[0]["plugins"].([]map[string]any)[0]
	backend["state"] = map[string]any{"running": false, "error": "boot failed"}

	env := newPluginCallEnv(t, []string{"quickssrf"}, nil, packages, 200, "")
	result := env.CallTool(t, "caido_call_plugin", map[string]any{
		"plugin":   "quickssrf",
		"function": "createSession",
	})
	if !result.IsError {
		t.Fatal("expected error")
	}
	text, _ := result.Content[0].(*mcp.TextContent)
	if text == nil || !strings.Contains(text.Text, "restart Caido") || !strings.Contains(text.Text, "boot failed") {
		t.Fatalf("unexpected error: %v", text)
	}
	if call := env.Mock.LastPluginCall(); call != nil {
		t.Errorf("stopped backend reached REST route: %+v", call)
	}
}

func TestCallPluginBlocksRedirects(t *testing.T) {
	env := newPluginCallEnv(t, []string{"quickssrf"}, nil, pluginPackagesFixture(), 0, "")
	env.Mock.OnPluginCallRedirect(302, "http://127.0.0.1:1/evil")

	result := env.CallTool(t, "caido_call_plugin", map[string]any{
		"plugin":   "quickssrf",
		"function": "createSession",
	})
	if !result.IsError {
		t.Fatal("expected redirect to be refused")
	}
	text, _ := result.Content[0].(*mcp.TextContent)
	if text == nil || !strings.Contains(text.Text, "redirect") {
		t.Fatalf("error = %v, want redirect refusal", text)
	}
}

func TestCallPluginTokenProviderErrorPropagated(t *testing.T) {
	badProvider := func(context.Context) (string, error) {
		return "", errors.New("refresh failed")
	}
	env := newPluginCallEnv(t, []string{"quickssrf"}, badProvider, pluginPackagesFixture(), 200, "")
	result := env.CallTool(t, "caido_call_plugin", map[string]any{
		"plugin":   "quickssrf",
		"function": "createSession",
	})
	if !result.IsError {
		t.Fatal("expected token provider error")
	}
	text, _ := result.Content[0].(*mcp.TextContent)
	if text == nil || !strings.Contains(text.Text, "refresh failed") {
		t.Fatalf("error = %v, want refresh failed", text)
	}
	if call := env.Mock.LastPluginCall(); call != nil {
		t.Errorf("call reached REST route after token failure: %+v", call)
	}
}

func TestCallPluginTruncationAnd1MiBCap(t *testing.T) {
	// 1.1 MiB payload requested with maxBytes=5_000_000 must clamp to 1 MiB.
	big := strings.Repeat("a", (1<<20)+1000)
	env := newPluginCallEnv(
		t, []string{"quickssrf"}, nil,
		pluginPackagesFixture(), 200, successEnvelope(big),
	)
	result := env.CallTool(t, "caido_call_plugin", map[string]any{
		"plugin":   "quickssrf",
		"function": "getConfig",
		"maxBytes": 5_000_000,
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}
	out := testutil.UnmarshalToolResult[tools.PluginCallOutput](t, result)
	if !out.Truncated || out.TotalBytes != len(big) {
		t.Fatalf("truncated=%v totalBytes=%d, want true/%d", out.Truncated, out.TotalBytes, len(big))
	}
	text, ok := out.Result.(string)
	if !ok || len(text) != 1<<20 {
		t.Fatalf("result len = %d, want %d (1 MiB cap)", len(text), 1<<20)
	}
}

func TestCallPluginErrorsAndNullReturns(t *testing.T) {
	t.Run("null returns", func(t *testing.T) {
		env := newPluginCallEnv(t, []string{"quickssrf"}, nil, pluginPackagesFixture(), 200, successEnvelope("null"))
		res := env.CallTool(t, "caido_call_plugin", map[string]any{"plugin": "quickssrf", "function": "startPolling"})
		if res.IsError {
			t.Fatalf("unexpected error: %v", res.Content)
		}
		out := testutil.UnmarshalToolResult[tools.PluginCallOutput](t, res)
		if out.Result != nil || out.TotalBytes != 0 {
			t.Errorf("got result=%v totalBytes=%d, want nil/0", out.Result, out.TotalBytes)
		}
	})

	t.Run("invalid_procedure", func(t *testing.T) {
		env := newPluginCallEnv(
			t, []string{"quickssrf"}, nil, pluginPackagesFixture(), 200,
			`{"kind":"error","error":{"kind":"invalid_procedure","name":"nope"}}`,
		)
		res := env.CallTool(t, "caido_call_plugin", map[string]any{"plugin": "quickssrf", "function": "nope"})
		if !res.IsError {
			t.Fatal("expected error")
		}
		text, _ := res.Content[0].(*mcp.TextContent)
		if text == nil || !strings.Contains(text.Text, "sdk.api.register") {
			t.Fatalf("error = %v, want sdk.api.register hint", text)
		}
	})

	t.Run("HTTP 500 restart hint", func(t *testing.T) {
		env := newPluginCallEnv(t, []string{"quickssrf"}, nil, pluginPackagesFixture(), 500, `{"error":"boom"}`)
		res := env.CallTool(t, "caido_call_plugin", map[string]any{"plugin": "quickssrf", "function": "createSession"})
		if !res.IsError {
			t.Fatal("expected error")
		}
		text, _ := res.Content[0].(*mcp.TextContent)
		if text == nil || !strings.Contains(text.Text, "restart Caido") {
			t.Fatalf("error = %v, want restart hint", text)
		}
	})

	t.Run("HTTP 401 token hint", func(t *testing.T) {
		env := newPluginCallEnv(t, []string{"quickssrf"}, nil, pluginPackagesFixture(), 401, `{"error":"INVALID_TOKEN"}`)
		res := env.CallTool(t, "caido_call_plugin", map[string]any{"plugin": "quickssrf", "function": "createSession"})
		if !res.IsError {
			t.Fatal("expected error")
		}
		text, _ := res.Content[0].(*mcp.TextContent)
		if text == nil || !strings.Contains(text.Text, "CAIDO_ACCESS_TOKEN") {
			t.Fatalf("error = %v, want token guidance", text)
		}
	})

	t.Run("unknown plugin lists only allowed installed plugins", func(t *testing.T) {
		env := newPluginCallEnv(t, []string{"quickssrf"}, nil, pluginPackagesFixture(), 200, "")
		res := env.CallTool(t, "caido_call_plugin", map[string]any{"plugin": "nope", "function": "fn"})
		if !res.IsError {
			t.Fatal("expected error")
		}
		text, _ := res.Content[0].(*mcp.TextContent)
		if text == nil || !strings.Contains(text.Text, "quickssrf") || strings.Contains(text.Text, "scanner") {
			t.Fatalf("unknown plugin error should list only allowed plugins (quickssrf, not scanner): %v", text)
		}
	})
}
