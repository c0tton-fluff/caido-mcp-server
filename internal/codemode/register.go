package codemode

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RegisterCodeModeTools registers the two Code Mode MCP tools (caido_search
// and caido_execute) on outerServer.
func RegisterCodeModeTools(outerServer *mcp.Server, engine *Engine) {
	readOnly := true
	notDestructive := false
	idempotent := true
	closedWorld := false
	mcp.AddTool(outerServer, &mcp.Tool{
		Name:  "caido_search",
		Title: "Search Caido API",
		Description: `Search available Caido JavaScript API methods and return compact TypeScript signatures for caido_execute. ` +
			`Pass an empty query to list every category and method name; pass keywords or a category to inspect exact parameter and return types.`,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    readOnly,
			DestructiveHint: &notDestructive,
			IdempotentHint:  idempotent,
			OpenWorldHint:   &closedWorld,
		},
	}, func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input SearchInput,
	) (*mcp.CallToolResult, SearchOutput, error) {
		return nil, engine.Search(input.Query, input.Category, input.Limit), nil
	})

	execAnn := execAnnotations(engine.ReadOnly())
	mcp.AddTool(outerServer, &mcp.Tool{
		Name:  "caido_execute",
		Title: "Execute Caido Script",
		Description: fmt.Sprintf(
			`Execute a sandboxed JavaScript script with globals caido.*, util.*, store.*, and console.log(). `+
				`Scripts run inside an async function (use await and return <value>) with no network/filesystem/env access outside caido.*. `+
				`Operator limits: maxCalls=%d, maxRequests=%d, timeout=%s, maxMemory=%dMB, maxOutput=%dB. `+
				`Use caido_search for unfamiliar method signatures.`,
			engine.cfg.MaxCalls, engine.cfg.MaxRequests, engine.cfg.Timeout,
			engine.cfg.MaxMemoryMB, engine.cfg.MaxOutputBytes,
		),
		Annotations: execAnn,
	}, func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input ExecuteInput,
	) (*mcp.CallToolResult, ExecuteOutput, error) {
		out := engine.Execute(ctx, input.Code, input.TimeoutSec)
		if out.Error != "" {
			if len(out.Logs) > 0 {
				return nil, ExecuteOutput{}, fmt.Errorf("%s\nLogs:\n%s", out.Error, strings.Join(out.Logs, "\n"))
			}
			return nil, ExecuteOutput{}, fmt.Errorf("%s", out.Error)
		}
		return nil, out, nil
	})
}

func execAnnotations(readOnly bool) *mcp.ToolAnnotations {
	if readOnly {
		notDestructive := false
		closedWorld := false
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: &notDestructive,
			IdempotentHint:  true,
			OpenWorldHint:   &closedWorld,
		}
	}
	destructive := true
	openWorld := true
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    false,
		DestructiveHint: &destructive,
		IdempotentHint:  false,
		OpenWorldHint:   &openWorld,
	}
}
