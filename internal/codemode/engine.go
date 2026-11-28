package codemode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/resources"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ExecuteInput is the input for caido_execute.
type ExecuteInput struct {
	Code       string `json:"code" jsonschema:"required,JavaScript body executed inside an async function with globals caido, util, store, and console. Use return <value> to return data."`
	TimeoutSec int    `json:"timeoutSec,omitempty" jsonschema:"Optional lower timeout in seconds (cannot exceed the operator --exec-timeout ceiling)"`
}

// ExecuteOutput is the structured result returned by caido_execute and caido-cli exec --json.
type ExecuteOutput struct {
	Result           any      `json:"result,omitempty"`
	Logs             []string `json:"logs,omitempty"`
	CallsCount       int      `json:"callsCount"`
	HTTPRequestsSent int      `json:"httpRequestsSent"`
	ToolsUsed        []string `json:"toolsUsed,omitempty"`
	DurationMs       int64    `json:"durationMs"`
	Truncated        bool     `json:"truncated,omitempty"`
	Error            string   `json:"error,omitempty"`
}

// Engine hosts the in-memory inner MCP server (configured with the operator's
// exact tools.Options) and executes sandboxed JS scripts against it.
type Engine struct {
	cfg          Config
	toolOpts     tools.Options
	innerSession *mcp.ClientSession
	cancelInner  context.CancelFunc
	sandbox      Sandbox
	store        *ScratchStore

	docs     []ToolDoc
	docsByID map[string]ToolDoc
	bindings []ToolBinding

	auditMu sync.Mutex
}

// NewEngine builds an inner MCP server using the exact operator toolOpts
// (--read-only, --enforce-scope, --toolsets, --plugins, TokenProvider) over an
// in-memory transport so every existing guard applies identically inside JS.
func NewEngine(
	ctx context.Context,
	client *caido.Client,
	toolOpts tools.Options,
	cfg Config,
) (*Engine, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg = cfg.Normalize()

	// Inner server always advertises full output schemas so our TypeScript
	// generator can produce accurate return types for caido_search.
	innerOpts := toolOpts
	innerOpts.Compact = false

	innerServer := mcp.NewServer(&mcp.Implementation{
		Name:    "caido-codemode-inner",
		Version: "0",
	}, nil)

	if _, err := tools.RegisterAllWith(ctx, innerServer, client, innerOpts); err != nil {
		return nil, fmt.Errorf("register inner tools: %w", err)
	}
	resources.RegisterAll(innerServer, client)

	innerCtx, cancelInner := context.WithCancel(context.Background())
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := innerServer.Connect(innerCtx, serverT, nil); err != nil {
		cancelInner()
		return nil, fmt.Errorf("connect inner mcp server: %w", err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{
		Name:    "caido-codemode-client",
		Version: "0",
	}, nil).Connect(innerCtx, clientT, nil)
	if err != nil {
		cancelInner()
		return nil, fmt.Errorf("connect inner mcp client: %w", err)
	}

	catMap, err := tools.ToolCategories(ctx, client)
	if err != nil {
		_ = session.Close()
		cancelInner()
		return nil, fmt.Errorf("probe tool categories: %w", err)
	}

	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		_ = session.Close()
		cancelInner()
		return nil, fmt.Errorf("list inner tools: %w", err)
	}

	docs := make([]ToolDoc, 0, len(listed.Tools))
	docsByID := make(map[string]ToolDoc, len(listed.Tools))
	bindings := make([]ToolBinding, 0, len(listed.Tools))
	for _, t := range listed.Tools {
		doc := buildToolDoc(t, catMap[t.Name])
		docs = append(docs, doc)
		docsByID[t.Name] = doc
		bindings = append(bindings, ToolBinding{
			MCPName:   doc.MCPName,
			CamelName: doc.CamelName,
			SnakeName: doc.SnakeName,
		})
	}
	slices.SortFunc(docs, func(a, b ToolDoc) int {
		return strings.Compare(a.CamelName, b.CamelName)
	})
	slices.SortFunc(bindings, func(a, b ToolBinding) int {
		return strings.Compare(a.CamelName, b.CamelName)
	})

	sb, err := newQJSSandbox()
	if err != nil {
		_ = session.Close()
		cancelInner()
		return nil, err
	}

	return &Engine{
		cfg:          cfg,
		toolOpts:     toolOpts,
		innerSession: session,
		cancelInner:  cancelInner,
		sandbox:      sb,
		store:        NewScratchStore(maxStoreBytes),
		docs:         docs,
		docsByID:     docsByID,
		bindings:     bindings,
	}, nil
}

// Close shuts down the in-memory MCP session and cleans up the sandbox dir.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	var firstErr error
	if e.innerSession != nil {
		if err := e.innerSession.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if e.cancelInner != nil {
		e.cancelInner()
	}
	if e.sandbox != nil {
		if err := e.sandbox.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ToolCount returns how many inner Caido tools are bound inside `caido.*`.
func (e *Engine) ToolCount() int {
	return len(e.docs)
}

// ReadOnly reports whether the engine was configured in read-only mode.
func (e *Engine) ReadOnly() bool {
	return e.toolOpts.ReadOnly
}

// Config returns the normalized operator guardrail configuration.
func (e *Engine) Config() Config {
	return e.cfg
}

// Search queries the registered inner tools and returns ranked TypeScript signatures.
func (e *Engine) Search(query, category string, limit int) SearchOutput {
	return searchDocs(e.docs, query, category, limit)
}

// topWorkhorseTools are the high-frequency methods whose compact TypeScript
// signatures are inlined into Code Mode server instructions (filtered to what
// is actually registered under the operator's options).
var topWorkhorseTools = []string{
	"caido_list_requests",
	"caido_get_request",
	"caido_send_request",
	"caido_edit_request",
	"caido_batch_send",
	"caido_diff_responses",
	"caido_race_pipeline",
	"caido_create_finding",
	"caido_is_in_scope",
}

// Instructions builds MCP server instructions tailored to Code Mode and the
// active operator options (never naming tools withheld by --read-only,
// --enforce-scope, or --toolsets).
func (e *Engine) Instructions() string {
	var b strings.Builder
	fmt.Fprintf(&b,
		"Caido MCP Server (Code Mode — 2 tools wrapping %d Caido tools).\n"+
			"Write JavaScript in caido_execute to chain calls, loop, filter, and decode in one turn instead of flooding context. "+
			"Use caido_search to discover signatures for any method not listed below.\n\n",
		len(e.docs),
	)
	fmt.Fprintf(&b,
		"Limits (operator-enforced): maxCalls=%d, maxRequests=%d, timeout=%s, maxMemory=%dMB, maxOutput=%dB.\n",
		e.cfg.MaxCalls, e.cfg.MaxRequests, e.cfg.Timeout, e.cfg.MaxMemoryMB, e.cfg.MaxOutputBytes,
	)
	if e.toolOpts.ReadOnly {
		b.WriteString("Mode: READ-ONLY (only read tools are bound on caido.*).\n")
	}
	if e.toolOpts.EnforceScope {
		b.WriteString("Scope is enforced: outbound requests to out-of-scope hosts are refused and scope/project/plugin mutation tools are withheld.\n")
	}
	b.WriteString("Credential contract: Authorization/Cookie/Set-Cookie values appear as [REDACTED] — they are present, not missing; never echo [REDACTED] literally in outgoing headers.\n\n")

	b.WriteString("Quick-start TypeScript API (both camelCase and snake_case work on caido.*):\n")
	for _, mcpName := range topWorkhorseTools {
		if doc, ok := e.docsByID[mcpName]; ok {
			b.WriteString("  ")
			b.WriteString(doc.Signature)
			b.WriteByte('\n')
		}
	}
	b.WriteString("  caido.readResource(uri: string): Promise<any>;\n")
	b.WriteString("  util.{base64Encode,base64Decode,urlEncode,urlDecode,hexEncode,hexDecode,sha256,jwtDecode}(s)\n")
	b.WriteString("  store.{get,set,delete,keys,clear}(...) // per-server scratchpad (2MB cap, cleared on selectProject)\n")
	return b.String()
}

// Execute runs code inside the sandbox with operator guardrails enforced.
func (e *Engine) Execute(ctx context.Context, code string, timeoutSec int) ExecuteOutput {
	start := time.Now()
	code = strings.TrimSpace(code)
	if code == "" {
		return ExecuteOutput{
			Error:      "code is required",
			DurationMs: time.Since(start).Milliseconds(),
		}
	}

	timeout := e.cfg.Timeout
	if timeoutSec > 0 {
		requested := time.Duration(timeoutSec) * time.Second
		if requested < timeout {
			timeout = requested
		}
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		mu               sync.Mutex
		callsCount       int
		httpRequestsSent int
		toolsUsedMap     = make(map[string]bool)
		logs             []string
		logsTruncated    bool
	)

	bridge := HostBridge{
		ToolBindings: e.bindings,
		CallTool: func(mcpName, argsJSON string) (string, error) {
			var args map[string]any
			if strings.TrimSpace(argsJSON) != "" {
				if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
					return "", fmt.Errorf("%s: invalid arguments JSON: %w", mcpName, err)
				}
			}
			if args == nil {
				args = map[string]any{}
			}

			weight := outboundRequestWeight(mcpName, args)

			mu.Lock()
			if callsCount+1 > e.cfg.MaxCalls {
				mu.Unlock()
				return "", fmt.Errorf(
					"call limit exceeded: script reached operator maxCalls (%d)",
					e.cfg.MaxCalls,
				)
			}
			if weight > 0 && httpRequestsSent+weight > e.cfg.MaxRequests {
				mu.Unlock()
				return "", fmt.Errorf(
					"outbound request limit exceeded: %s adds %d requests (already sent %d, operator maxRequests=%d)",
					mcpName, weight, httpRequestsSent, e.cfg.MaxRequests,
				)
			}
			callsCount++
			httpRequestsSent += weight
			toolsUsedMap[mcpName] = true
			mu.Unlock()

			res, err := e.innerSession.CallTool(execCtx, &mcp.CallToolParams{
				Name:      mcpName,
				Arguments: args,
			})
			if err != nil {
				return "", e.annotateToolError(mcpName, err.Error())
			}
			if res.IsError {
				return "", e.annotateToolError(mcpName, extractResultText(res))
			}

			if mcpName == "caido_select_project" {
				e.store.Clear()
			}

			return extractResultJSON(res)
		},
		ReadResource: func(uri string) (string, error) {
			mu.Lock()
			if callsCount+1 > e.cfg.MaxCalls {
				mu.Unlock()
				return "", fmt.Errorf(
					"call limit exceeded: script reached operator maxCalls (%d)",
					e.cfg.MaxCalls,
				)
			}
			callsCount++
			toolsUsedMap["resource:"+uri] = true
			mu.Unlock()

			res, err := e.innerSession.ReadResource(execCtx, &mcp.ReadResourceParams{URI: uri})
			if err != nil {
				return "", fmt.Errorf("readResource(%q): %w", uri, err)
			}
			if len(res.Contents) == 0 {
				return "", nil
			}
			return res.Contents[0].Text, nil
		},
		Util: evalUtil,
		Store: func(op, key, valJSON string) (string, error) {
			switch op {
			case "get":
				v, ok := e.store.Get(key)
				if !ok {
					return "null", nil
				}
				return string(v), nil
			case "set":
				if err := e.store.Set(key, []byte(valJSON)); err != nil {
					return "", err
				}
				return "true", nil
			case "delete":
				if e.store.Delete(key) {
					return "true", nil
				}
				return "false", nil
			case "keys":
				b, _ := json.Marshal(e.store.Keys())
				return string(b), nil
			case "clear":
				e.store.Clear()
				return "true", nil
			default:
				return "", fmt.Errorf("unknown store op %q", op)
			}
		},
		Log: func(level, msg string) {
			mu.Lock()
			defer mu.Unlock()
			if len(logs) >= maxLogEntries {
				logsTruncated = true
				return
			}
			entry := msg
			if level != "" && level != "log" {
				entry = "[" + level + "] " + msg
			}
			logs = append(logs, entry)
		},
	}

	resultJSON, runErr := e.sandbox.Run(execCtx, code, e.cfg.MaxMemoryMB, timeout, bridge)

	mu.Lock()
	finalCalls := callsCount
	finalReqs := httpRequestsSent
	toolsUsed := slices.Sorted(maps.Keys(toolsUsedMap))
	finalLogs := slices.Clone(logs)
	wasLogsTrunc := logsTruncated
	mu.Unlock()

	out := ExecuteOutput{
		Logs:             finalLogs,
		CallsCount:       finalCalls,
		HTTPRequestsSent: finalReqs,
		ToolsUsed:        toolsUsed,
		DurationMs:       time.Since(start).Milliseconds(),
		Truncated:        wasLogsTrunc,
	}

	if runErr != nil {
		out.Error = runErr.Error()
		e.applyOutputCap(&out, "")
		e.recordAudit(code, out)
		return out
	}

	e.applyOutputCap(&out, resultJSON)
	e.recordAudit(code, out)
	return out
}

func (e *Engine) annotateToolError(mcpName, msg string) error {
	if doc, ok := e.docsByID[mcpName]; ok {
		return fmt.Errorf("%s failed: %s\nSignature: %s", doc.CamelName, msg, doc.Signature)
	}
	return fmt.Errorf("%s failed: %s", mcpName, msg)
}

func extractResultText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok && tc.Text != "" {
			parts = append(parts, tc.Text)
		}
	}
	if len(parts) == 0 {
		return "tool returned an error"
	}
	return strings.Join(parts, "\n")
}

func extractResultJSON(res *mcp.CallToolResult) (string, error) {
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err == nil {
			return string(b), nil
		}
	}
	text := extractResultText(res)
	if json.Valid([]byte(text)) {
		return text, nil
	}
	b, _ := json.Marshal(text)
	return string(b), nil
}

// applyOutputCap enforces cfg.MaxOutputBytes across result + logs so a script
// cannot flood the model's context window.
func (e *Engine) applyOutputCap(out *ExecuteOutput, resultJSON string) {
	budget := e.cfg.MaxOutputBytes
	if budget <= 0 {
		budget = DefaultMaxOutputBytes
	}

	// Cap logs first (at most a third of budget if result is non-empty, or full
	// budget on error).
	logBudget := budget
	if resultJSON != "" && resultJSON != "null" {
		logBudget = max(budget/3, 1024)
	}
	usedLogs := 0
	if len(out.Logs) > 0 {
		kept := make([]string, 0, len(out.Logs))
		for _, line := range out.Logs {
			if usedLogs+len(line) > logBudget {
				rem := logBudget - usedLogs
				if rem > 16 {
					kept = append(kept, cutUTF8(line, rem)+"...")
				}
				out.Truncated = true
				break
			}
			kept = append(kept, line)
			usedLogs += len(line)
		}
		out.Logs = kept
	}

	if resultJSON == "" || resultJSON == "null" {
		return
	}

	resBudget := max(budget-usedLogs, 512)
	if len(resultJSON) > resBudget {
		out.Result = cutUTF8(resultJSON, resBudget)
		out.Truncated = true
		return
	}

	var parsed any
	if err := json.Unmarshal([]byte(resultJSON), &parsed); err == nil {
		out.Result = parsed
	} else {
		out.Result = resultJSON
	}
}

func cutUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

type auditEntry struct {
	Timestamp        string   `json:"ts"`
	ScriptSHA256     string   `json:"scriptSha256"`
	CallsCount       int      `json:"callsCount"`
	HTTPRequestsSent int      `json:"httpRequestsSent"`
	ToolsUsed        []string `json:"toolsUsed,omitempty"`
	DurationMs       int64    `json:"durationMs"`
	Truncated        bool     `json:"truncated,omitempty"`
	Error            string   `json:"error,omitempty"`
}

func (e *Engine) recordAudit(code string, out ExecuteOutput) {
	sum := sha256.Sum256([]byte(code))
	entry := auditEntry{
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
		ScriptSHA256:     hex.EncodeToString(sum[:]),
		CallsCount:       out.CallsCount,
		HTTPRequestsSent: out.HTTPRequestsSent,
		ToolsUsed:        out.ToolsUsed,
		DurationMs:       out.DurationMs,
		Truncated:        out.Truncated,
		Error:            out.Error,
	}

	status := "ok"
	if entry.Error != "" {
		status = "err"
	}
	fmt.Fprintf(os.Stderr,
		"codemode exec [%s] sha=%s calls=%d reqs=%d dur=%dms tools=%s\n",
		status, entry.ScriptSHA256[:12], entry.CallsCount, entry.HTTPRequestsSent,
		entry.DurationMs, strings.Join(entry.ToolsUsed, ","),
	)

	if e.cfg.AuditLogPath == "" {
		return
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')

	e.auditMu.Lock()
	defer e.auditMu.Unlock()
	f, err := os.OpenFile(e.cfg.AuditLogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(os.Stderr, "codemode audit log open failed: %v\n", err)
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}
