package tools

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ExportCurlInput struct {
	RequestID string `json:"requestId" jsonschema:"required,Request ID to export as curl"`
}

type ExportCurlOutput struct {
	Curl  string `json:"curl,omitempty"`
	Error string `json:"error,omitempty"`
}

func escapeSingleQuote(s string) string {
	return strings.ReplaceAll(s, "'", `'\''`)
}

func isStandardMethod(method string) bool {
	if method == "" {
		return false
	}
	for i := 0; i < len(method); i++ {
		if method[i] < 'A' || method[i] > 'Z' {
			return false
		}
	}
	return true
}

func buildCurlCommand(method, url string, headers []httputil.Header, body string) string {
	var parts []string
	parts = append(parts, "curl")

	if method != "" && method != "GET" {
		if isStandardMethod(method) {
			parts = append(parts, "-X", method)
		} else {
			parts = append(parts, "-X", fmt.Sprintf("'%s'", escapeSingleQuote(method)))
		}
	}

	parts = append(parts, fmt.Sprintf("'%s'", escapeSingleQuote(url)))

	for _, h := range headers {
		if strings.ToLower(h.Name) == "host" {
			continue
		}
		headerValue := h.Value
		if headerValue == "[REDACTED]" {
			headerValue = "REDACTED"
		}
		parts = append(parts, "-H", fmt.Sprintf("'%s: %s'",
			escapeSingleQuote(h.Name),
			escapeSingleQuote(headerValue)))
	}

	if body != "" {
		parts = append(parts, "--data-raw", fmt.Sprintf("'%s'", escapeSingleQuote(body)))
	}

	return strings.Join(parts, " ")
}

func exportCurlHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, ExportCurlInput) (*mcp.CallToolResult, ExportCurlOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input ExportCurlInput,
	) (*mcp.CallToolResult, ExportCurlOutput, error) {
		if input.RequestID == "" {
			return nil, ExportCurlOutput{}, fmt.Errorf("requestId is required")
		}

		resp, err := client.Requests.Get(ctx, input.RequestID)
		if err != nil {
			return nil, ExportCurlOutput{}, fmt.Errorf("failed to get request: %w", err)
		}

		r := resp.Request
		if r == nil {
			return nil, ExportCurlOutput{}, fmt.Errorf("request not found")
		}

		decoded, err := base64.StdEncoding.DecodeString(r.Raw)
		if err != nil {
			return nil, ExportCurlOutput{}, fmt.Errorf("failed to decode raw request: %w", err)
		}

		parsed := httputil.ParseRaw(decoded, true, true, 0, 0)
		if parsed == nil {
			return nil, ExportCurlOutput{}, fmt.Errorf("failed to parse request")
		}

		port := r.Port
		if port == 0 {
			port = httputil.DefaultPort(r.IsTls)
		}
		targetURL := httputil.BuildURL(r.IsTls, r.Host, port, r.Path, r.Query)

		curl := buildCurlCommand(r.Method, targetURL, parsed.Headers, parsed.Body)

		return nil, ExportCurlOutput{Curl: curl}, nil
	}
}

func RegisterExportCurlTool(
	server *mcp.Server, client *caido.Client,
) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "caido_export_curl",
		Title:       "Export as curl",
		Description: `Convert a Caido request to a curl command. Returns executable curl command string with method, URL, headers, and body.`,
		Annotations: readOnlyAnn(),
	}, exportCurlHandler(client))
}
