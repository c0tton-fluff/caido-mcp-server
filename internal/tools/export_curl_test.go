package tools

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBuildCurlCommand(t *testing.T) {
	t.Run("uses --data-raw and skips Host header", func(t *testing.T) {
		got := buildCurlCommand(
			"POST",
			"https://example.com/api?a=1",
			[]httputil.Header{
				{Name: "Host", Value: "example.com"},
				{Name: "Content-Type", Value: "application/json"},
				{Name: "Authorization", Value: "[REDACTED]"},
			},
			`@/etc/passwd&q=1's`,
		)
		if !strings.Contains(got, "-X POST ") {
			t.Errorf("standard method should stay unquoted: %s", got)
		}
		if !strings.Contains(got, "--data-raw '@/etc/passwd&q=1'\\''s'") {
			t.Errorf("expected --data-raw with escaped body: %s", got)
		}
		if strings.Contains(got, " -d ") {
			t.Errorf("must use --data-raw instead of -d: %s", got)
		}
		if strings.Contains(got, "Host:") {
			t.Errorf("Host header should be omitted: %s", got)
		}
		if !strings.Contains(got, "'Authorization: REDACTED'") {
			t.Errorf("redacted placeholder expected: %s", got)
		}
	})

	t.Run("quotes non-standard HTTP method", func(t *testing.T) {
		got := buildCurlCommand("FOO;id'x", "https://example.com/", nil, "")
		wantPrefix := "curl -X 'FOO;id'\\''x' 'https://example.com/'"
		if got != wantPrefix {
			t.Errorf("got %q, want %q", got, wantPrefix)
		}
	})

	t.Run("omits -X for GET", func(t *testing.T) {
		got := buildCurlCommand("GET", "https://example.com/", nil, "")
		if got != "curl 'https://example.com/'" {
			t.Errorf("got %q", got)
		}
	})
}

func TestExportCurlHandler(t *testing.T) {
	t.Run("builds URL via BuildURL and returns --data-raw", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			RegisterExportCurlTool(s, c)
		})
		rawReq := "POST /items HTTP/1.1\r\nHost: api.example.com:8443\r\nContent-Type: text/plain\r\n\r\n@payload"
		env.Mock.On("GetRequest", map[string]any{
			"request": map[string]any{
				"id":        "req-1",
				"method":    "POST",
				"host":      "api.example.com",
				"port":      8443,
				"path":      "/items",
				"query":     "x=1",
				"isTls":     true,
				"createdAt": int64(1714900000000),
				"raw":       base64.StdEncoding.EncodeToString([]byte(rawReq)),
				"response":  nil,
			},
		})

		result := env.CallTool(t, "caido_export_curl", map[string]any{"requestId": "req-1"})
		if result.IsError {
			t.Fatalf("unexpected error: %v", result.Content)
		}
		out := testutil.UnmarshalToolResult[ExportCurlOutput](t, result)
		if !strings.Contains(out.Curl, "'https://api.example.com:8443/items?x=1'") {
			t.Errorf("unexpected URL in curl: %s", out.Curl)
		}
		if !strings.Contains(out.Curl, "--data-raw '@payload'") {
			t.Errorf("expected --data-raw in curl: %s", out.Curl)
		}
	})

	t.Run("returns tool error when request not found", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			RegisterExportCurlTool(s, c)
		})
		env.Mock.On("GetRequest", map[string]any{"request": nil})

		result := env.CallTool(t, "caido_export_curl", map[string]any{"requestId": "missing"})
		if !result.IsError {
			t.Fatal("expected IsError=true for missing request")
		}
	})
}
