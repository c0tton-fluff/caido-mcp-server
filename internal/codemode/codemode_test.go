package codemode_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/codemode"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/replay"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newTestEngine(
	t *testing.T,
	toolOpts tools.Options,
	cfg codemode.Config,
) (*codemode.Engine, *testutil.MockHandler) {
	t.Helper()
	t.Cleanup(func() { replay.SetTargetGuard(nil) })

	mock := testutil.NewMockHandler()
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	client, err := caido.NewClient(caido.Options{URL: srv.URL})
	if err != nil {
		t.Fatalf("new caido client: %v", err)
	}

	engine, err := codemode.NewEngine(context.Background(), client, toolOpts, cfg)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine, mock
}

func TestSearchDirectoryAndQuery(t *testing.T) {
	engine, _ := newTestEngine(t, tools.Options{}, codemode.DefaultConfig())

	dir := engine.Search("", "", 0)
	if dir.TotalTools < 70 {
		t.Fatalf("totalTools = %d, want >= 70", dir.TotalTools)
	}
	if len(dir.Categories) < 10 {
		t.Fatalf("categories = %d, want >= 10", len(dir.Categories))
	}
	if len(dir.Helpers) == 0 {
		t.Error("directory should include helper signatures")
	}

	res := engine.Search("list requests", "", 5)
	if len(res.Tools) == 0 {
		t.Fatal("expected matches for 'list requests'")
	}
	if res.Tools[0].CamelName != "listRequests" {
		t.Errorf("top hit = %q, want listRequests", res.Tools[0].CamelName)
	}
	if !strings.Contains(res.Tools[0].Signature, "caido.listRequests(") {
		t.Errorf("signature = %q", res.Tools[0].Signature)
	}

	wsCat := engine.Search("", "websocket", 30)
	if len(wsCat.Tools) < 6 {
		t.Errorf("websocket category tools = %d, want >= 6", len(wsCat.Tools))
	}
	for _, d := range wsCat.Tools {
		if d.Category != "websocket" {
			t.Errorf("unexpected category %q for %s", d.Category, d.CamelName)
		}
	}
}

func TestExecuteChainedCallsAndAliases(t *testing.T) {
	engine, mock := newTestEngine(t, tools.Options{}, codemode.DefaultConfig())
	mock.On("ListScopes", map[string]any{
		"scopes": []map[string]any{
			{"id": "s1", "name": "internal", "allowlist": []string{"*.corp.local"}, "denylist": []string{}},
		},
	})

	out := engine.Execute(context.Background(), `
		const a = await caido.listScopes();
		const b = await caido.list_scopes();
		const r = await caido.readResource("caido://scopes");
		console.log("scopes count:", a.scopes.length);
		return { camel: a.scopes[0].name, snake: b.scopes[0].id, hasRes: !!r };
	`, 0)
	if out.Error != "" {
		t.Fatalf("unexpected error: %s", out.Error)
	}
	if out.CallsCount != 3 || out.HTTPRequestsSent != 0 {
		t.Errorf("calls=%d reqs=%d, want 3/0", out.CallsCount, out.HTTPRequestsSent)
	}
	if len(out.Logs) != 1 || out.Logs[0] != "scopes count: 1" {
		t.Errorf("logs = %v", out.Logs)
	}
	resMap, ok := out.Result.(map[string]any)
	if !ok || resMap["camel"] != "internal" || resMap["snake"] != "s1" || resMap["hasRes"] != true {
		t.Fatalf("result = %#v", out.Result)
	}
}

func TestExecuteHelpersAndScratchStore(t *testing.T) {
	engine, mock := newTestEngine(t, tools.Options{}, codemode.DefaultConfig())

	// Build a valid JWT: {"alg":"HS256"}.{"sub":"alice","role":"admin"}.sig
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`))
	pay := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"alice","role":"admin"}`))
	jwt := hdr + "." + pay + ".sig123"

	out1 := engine.Execute(context.Background(), `
		const b64 = util.base64Encode("hello");
		const dec = util.base64Decode(b64);
		const url = util.urlDecode(util.urlEncode("a b&c=1"));
		const hex = util.hexDecode(util.hexEncode("cafe"));
		const hash = util.sha256("abc");
		const jwt = util.jwtDecode("`+jwt+`");
		store.set("user", { sub: jwt.payload.sub, role: jwt.payload.role });
		return { dec, url, hex, hashLen: hash.length, sub: jwt.payload.sub, keys: store.keys() };
	`, 0)
	if out1.Error != "" {
		t.Fatalf("out1 error: %s", out1.Error)
	}
	m1 := out1.Result.(map[string]any)
	if m1["dec"] != "hello" || m1["url"] != "a b&c=1" || m1["hex"] != "cafe" ||
		m1["hashLen"] != float64(64) || m1["sub"] != "alice" {
		t.Fatalf("unexpected util result: %#v", m1)
	}

	// Second execution reads persisted store entry, then selectProject clears it.
	mock.On("SelectProject", map[string]any{
		"selectProject": map[string]any{
			"currentProject": map[string]any{
				"project": map[string]any{"id": "p2", "name": "proj2", "path": "/tmp/p2", "version": "1", "status": "READY"},
			},
		},
	})
	out2 := engine.Execute(context.Background(), `
		const before = store.get("user");
		await caido.selectProject({ id: "p2" });
		const after = store.get("user");
		return { before, after };
	`, 0)
	if out2.Error != "" {
		t.Fatalf("out2 error: %s", out2.Error)
	}
	m2 := out2.Result.(map[string]any)
	if m2["before"] == nil || m2["after"] != nil {
		t.Fatalf("store must persist across calls and clear on selectProject: %#v", m2)
	}
}

func TestExecuteEnforcesReadOnlyScopeAndToolsets(t *testing.T) {
	t.Run("read-only removes write tools from caido.* and Instructions", func(t *testing.T) {
		engine, _ := newTestEngine(t, tools.Options{ReadOnly: true}, codemode.DefaultConfig())
		if !engine.ReadOnly() {
			t.Fatal("expected engine.ReadOnly() == true")
		}
		if strings.Contains(engine.Instructions(), "sendRequest") {
			t.Error("read-only instructions must not name sendRequest")
		}
		out := engine.Execute(context.Background(), `return typeof caido.sendRequest;`, 0)
		if out.Error != "" || out.Result != "undefined" {
			t.Fatalf("sendRequest must not exist in read-only mode: %+v", out)
		}
	})

	t.Run("enforce-scope blocks out-of-scope sendRequest and withholds createScope", func(t *testing.T) {
		engine, mock := newTestEngine(t, tools.Options{EnforceScope: true}, codemode.DefaultConfig())
		mock.On("ListScopes", map[string]any{
			"scopes": []map[string]any{
				{"id": "s1", "name": "only-internal", "allowlist": []string{"internal.corp"}, "denylist": []string{}},
			},
		})
		out := engine.Execute(context.Background(), `
			const hasCreateScope = typeof caido.createScope !== "undefined";
			let scopeErr = "";
			try {
				await caido.sendRequest({ raw: "GET / HTTP/1.1\r\nHost: evil.example\r\n\r\n", host: "evil.example" });
			} catch (e) {
				scopeErr = String(e);
			}
			return { hasCreateScope, scopeErr };
		`, 0)
		if out.Error != "" {
			t.Fatalf("unexpected script error: %s", out.Error)
		}
		m := out.Result.(map[string]any)
		if m["hasCreateScope"] != false {
			t.Error("caido.createScope must be withheld under --enforce-scope")
		}
		if !strings.Contains(m["scopeErr"].(string), "out-of-scope") {
			t.Errorf("expected out-of-scope refusal, got %q", m["scopeErr"])
		}
	})

	t.Run("toolsets restrict both search and sandbox bindings", func(t *testing.T) {
		engine, _ := newTestEngine(t, tools.Options{Toolsets: []string{"scopes"}}, codemode.DefaultConfig())
		if engine.ToolCount() != 6 {
			t.Errorf("toolCount = %d, want 6", engine.ToolCount())
		}
		out := engine.Execute(context.Background(), `return { scopes: typeof caido.listScopes, reqs: typeof caido.listRequests };`, 0)
		if out.Error != "" {
			t.Fatalf("unexpected error: %s", out.Error)
		}
		m := out.Result.(map[string]any)
		if m["scopes"] != "function" || m["reqs"] != "undefined" {
			t.Fatalf("unexpected bindings: %#v", m)
		}
	})
}

func TestExecuteMaxCallsAndWeightedMaxRequests(t *testing.T) {
	t.Run("maxCalls cap", func(t *testing.T) {
		cfg := codemode.DefaultConfig()
		cfg.MaxCalls = 2
		engine, mock := newTestEngine(t, tools.Options{}, cfg)
		mock.On("ListScopes", map[string]any{"scopes": []map[string]any{}})

		out := engine.Execute(context.Background(), `
			await caido.listScopes();
			await caido.listScopes();
			await caido.listScopes();
		`, 0)
		if !strings.Contains(out.Error, "call limit exceeded") {
			t.Fatalf("expected call limit error, got: %+v", out)
		}
		if out.CallsCount != 2 {
			t.Errorf("callsCount = %d, want 2", out.CallsCount)
		}
	})

	t.Run("weighted maxRequests counts batchSend array length", func(t *testing.T) {
		cfg := codemode.DefaultConfig()
		cfg.MaxRequests = 3
		engine, _ := newTestEngine(t, tools.Options{}, cfg)

		out := engine.Execute(context.Background(), `
			await caido.batchSend({
				requests: [
					{ label: "1", raw: "GET /1 HTTP/1.1\r\nHost: a.test\r\n\r\n" },
					{ label: "2", raw: "GET /2 HTTP/1.1\r\nHost: a.test\r\n\r\n" },
					{ label: "3", raw: "GET /3 HTTP/1.1\r\nHost: a.test\r\n\r\n" },
					{ label: "4", raw: "GET /4 HTTP/1.1\r\nHost: a.test\r\n\r\n" }
				]
			});
		`, 0)
		if !strings.Contains(out.Error, "outbound request limit exceeded") {
			t.Fatalf("expected outbound request limit error, got: %+v", out)
		}
		if out.HTTPRequestsSent != 0 {
			t.Errorf("httpRequestsSent = %d, want 0 (refused before sending)", out.HTTPRequestsSent)
		}
	})
}

func TestExecuteTimeoutAndLowerOnlyCeiling(t *testing.T) {
	cfg := codemode.DefaultConfig()
	cfg.Timeout = 250 * time.Millisecond
	engine, _ := newTestEngine(t, tools.Options{}, cfg)

	// Script asks for timeoutSec=999; operator ceiling (250ms) must still win.
	start := time.Now()
	out := engine.Execute(context.Background(), `while (true) {}`, 999)
	elapsed := time.Since(start)
	if !strings.Contains(out.Error, "timed out") {
		t.Fatalf("expected timeout error, got: %+v", out)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("timeout took %v, expected ~250ms", elapsed)
	}
}

func TestSandboxOOMIsolation(t *testing.T) {
	cfg := codemode.DefaultConfig()
	cfg.MaxMemoryMB = 64
	engine, _ := newTestEngine(t, tools.Options{}, cfg)

	oom := engine.Execute(context.Background(), `const s = "a".repeat(100_000_000); return s.length;`, 0)
	if oom.Error == "" {
		t.Fatal("expected OOM error on 100MB allocation under 64MB cap")
	}

	// Process and engine must remain completely healthy for subsequent scripts.
	ok := engine.Execute(context.Background(), `return 21 * 2;`, 0)
	if ok.Error != "" || ok.Result != float64(42) {
		t.Fatalf("subsequent script after OOM failed: %+v", ok)
	}
}

func TestSandboxWASIIsolation(t *testing.T) {
	engine, _ := newTestEngine(t, tools.Options{}, codemode.DefaultConfig())
	out := engine.Execute(context.Background(), `
		const check = {
			globals: Object.getOwnPropertyNames(globalThis).filter(k =>
				["fetch","require","process","Deno","Bun","XMLHttpRequest"].includes(k)
			),
		};
		try {
			const std = await import("qjs:std");
			check.envHome = std.getenv("HOME") ?? null;
			check.etcPasswd = std.loadFile("/etc/passwd");
			check.writeDenied = std.open("/pwn.txt", "w") === null;
		} catch (e) { check.stdBlocked = true; }
		try {
			const osMod = await import("qjs:os");
			check.execType = typeof osMod.exec;
		} catch (e) { check.osBlocked = true; }
		return check;
	`, 0)
	if out.Error != "" {
		t.Fatalf("isolation test error: %s", out.Error)
	}
	m := out.Result.(map[string]any)
	if gl, _ := m["globals"].([]any); len(gl) != 0 {
		t.Errorf("unexpected risky globals: %v", gl)
	}
	if m["envHome"] != nil {
		t.Errorf("host HOME leaked into sandbox: %v", m["envHome"])
	}
	if m["etcPasswd"] != nil {
		t.Errorf("/etc/passwd readable inside sandbox!")
	}
	if m["writeDenied"] != true && m["stdBlocked"] != true {
		t.Errorf("sandbox was able to open file for writing: %#v", m)
	}
	if m["execType"] != "undefined" && m["osBlocked"] != true {
		t.Errorf("os.exec should not exist in WASI sandbox: %#v", m)
	}
}

func TestExecuteOutputTruncationAndAuditLog(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	cfg := codemode.DefaultConfig()
	cfg.MaxOutputBytes = 1024
	cfg.AuditLogPath = auditPath
	engine, _ := newTestEngine(t, tools.Options{}, cfg)

	out := engine.Execute(context.Background(), `return "x".repeat(5000);`, 0)
	if out.Error != "" {
		t.Fatalf("unexpected error: %s", out.Error)
	}
	if !out.Truncated {
		t.Error("expected truncated == true")
	}
	str, ok := out.Result.(string)
	if !ok || len(str) > 1024 {
		t.Fatalf("result not truncated to <= 1024 bytes: len=%d", len(str))
	}

	raw, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &rec); err != nil {
		t.Fatalf("invalid audit JSONL: %v (%s)", err, raw)
	}
	if rec["scriptSha256"] == "" || rec["truncated"] != true {
		t.Errorf("unexpected audit entry: %#v", rec)
	}
}

func TestOuterMCPServerCodeModeTools(t *testing.T) {
	engine, mock := newTestEngine(t, tools.Options{}, codemode.DefaultConfig())
	mock.On("ListScopes", map[string]any{"scopes": []map[string]any{}})

	outer := mcp.NewServer(&mcp.Implementation{Name: "test-outer", Version: "0"}, &mcp.ServerOptions{
		Instructions: engine.Instructions(),
	})
	codemode.RegisterCodeModeTools(outer, engine)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := outer.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 2 {
		t.Fatalf("code mode advertised %d tools, want 2", len(listed.Tools))
	}

	b, _ := json.Marshal(listed.Tools)
	t.Logf("code-mode tools/list size: %d bytes (2 tools)", len(b))

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "caido_execute",
		Arguments: map[string]any{"code": `const s = await caido.listScopes(); return { count: s.scopes.length };`},
	})
	if err != nil || res.IsError {
		t.Fatalf("caido_execute failed: err=%v res=%+v", err, res)
	}
}
