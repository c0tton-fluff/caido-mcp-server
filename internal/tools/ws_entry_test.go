package tools_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf8"

	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
)

// wsEntryData builds a GetReplayEntryWs response for a WebSocket replay entry.
func wsEntryData(entryID string, draft map[string]any, messages ...map[string]any) map[string]any {
	return wsEntryDataWithRequest(
		entryID,
		"GET /amb HTTP/1.1\r\nHost: dev.example.com\r\n"+
			"Upgrade: websocket\r\nConnection: Upgrade\r\n\r\n",
		draft,
		messages...,
	)
}

func wsEntryDataWithRequest(
	entryID, rawReq string, draft map[string]any, messages ...map[string]any,
) map[string]any {
	entry := map[string]any{
		"__typename": "ReplayEntryWs",
		"id":         entryID,
		"error":      nil,
		"createdAt":  int64(1793734476143),
		"http": map[string]any{
			"raw": base64.StdEncoding.EncodeToString([]byte(rawReq)),
			"connection": map[string]any{
				"host": "dev.example.com", "port": 443, "isTLS": true,
			},
			"request": map[string]any{
				"response": map[string]any{
					"statusCode":    101,
					"roundtripTime": 12,
					"raw": base64.StdEncoding.EncodeToString([]byte(
						"HTTP/1.1 101 Switching Protocols\r\n\r\n",
					)),
				},
			},
		},
		"draft":    draft,
		"stream":   map[string]any{"id": "stream-1"},
		"messages": messages,
	}
	return map[string]any{"replayEntry": entry}
}

func wsMessage(id, direction, payload string) map[string]any {
	return map[string]any{
		"id": id,
		"head": map[string]any{
			"raw":       base64.StdEncoding.EncodeToString([]byte(payload)),
			"direction": direction,
			"format":    "TEXT",
			"length":    len(payload),
			"createdAt": int64(1793734500000),
		},
	}
}

// TestGetReplayEntryWsTool reads a WebSocket entry: handshake, draft, frames.
func TestGetReplayEntryWsTool(t *testing.T) {
	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		tools.RegisterGetReplayEntryTool(s, c)
	})
	env.Mock.ValidateAgainstSchema()
	env.Mock.On("GetReplayEntryWs", wsEntryData(
		"entry-ws",
		map[string]any{
			"raw":         base64.StdEncoding.EncodeToString([]byte(`{"ping":1}`)),
			"direction":   "SERVER",
			"format":      "TEXT",
			"editorState": "",
		},
		wsMessage("m1", "SERVER", `{"ping":1}`),
		wsMessage("m2", "CLIENT", `{"pong":1}`),
	))

	result := env.CallTool(t, "caido_get_replay_entry", map[string]any{
		"id": "entry-ws", "sessionKind": "WS",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}
	out := testutil.UnmarshalToolResult[tools.GetReplayEntryOutput](t, result)

	if out.Kind != "ws" {
		t.Errorf("kind = %q, want ws", out.Kind)
	}
	if out.StatusCode != 101 {
		t.Errorf("statusCode = %d, want 101 (handshake response)", out.StatusCode)
	}
	if out.Host != "dev.example.com" || out.StreamID != "stream-1" {
		t.Errorf("host/stream = %q/%q", out.Host, out.StreamID)
	}
	if out.Draft == nil {
		t.Fatal("draft missing")
	}
	if out.Draft.Body != `{"ping":1}` || out.Draft.Direction != "SERVER" ||
		out.Draft.Format != "TEXT" {
		t.Errorf("draft = %+v", *out.Draft)
	}
	if out.MessageCount != 2 || len(out.Messages) != 2 {
		t.Fatalf("messages = %d/%d, want 2", len(out.Messages), out.MessageCount)
	}
	if out.Messages[1].Body != `{"pong":1}` || out.Messages[1].Direction != "CLIENT" {
		t.Errorf("message[1] = %+v", out.Messages[1])
	}
}

// TestGetReplayEntryWsRedactsHandshakeHeaders ensures Cookie and Authorization
// headers in the WebSocket upgrade handshake are redacted by default and
// revealed only when CAIDO_ALLOW_SENSITIVE_HEADERS is truthy.
func TestGetReplayEntryWsRedactsHandshakeHeaders(t *testing.T) {
	rawReq := "GET /ws HTTP/1.1\r\nHost: dev.example.com\r\n" +
		"Authorization: Bearer super-secret-jwt\r\n" +
		"Cookie: session=topsecret123\r\n" +
		"Upgrade: websocket\r\nConnection: Upgrade\r\n\r\n"

	t.Run("redacted by default", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterGetReplayEntryTool(s, c)
		})
		env.Mock.On("GetReplayEntryWs", wsEntryDataWithRequest("entry-ws", rawReq, nil))

		result := env.CallTool(t, "caido_get_replay_entry", map[string]any{
			"id": "entry-ws", "sessionKind": "WS",
		})
		if result.IsError {
			t.Fatalf("unexpected error: %v", result.Content)
		}
		out := testutil.UnmarshalToolResult[tools.GetReplayEntryOutput](t, result)
		if strings.Contains(out.Request, "super-secret-jwt") || strings.Contains(out.Request, "topsecret123") {
			t.Fatalf("WS handshake leaked credentials: %q", out.Request)
		}
		if !strings.Contains(out.Request, "Authorization: [REDACTED]") ||
			!strings.Contains(out.Request, "Cookie: [REDACTED]") {
			t.Errorf("expected redacted headers in %q", out.Request)
		}
	})

	t.Run("opt-out reveals headers", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "1")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterGetReplayEntryTool(s, c)
		})
		env.Mock.On("GetReplayEntryWs", wsEntryDataWithRequest("entry-ws", rawReq, nil))

		result := env.CallTool(t, "caido_get_replay_entry", map[string]any{
			"id": "entry-ws", "sessionKind": "WS",
		})
		if result.IsError {
			t.Fatalf("unexpected error: %v", result.Content)
		}
		out := testutil.UnmarshalToolResult[tools.GetReplayEntryOutput](t, result)
		if !strings.Contains(out.Request, "super-secret-jwt") || !strings.Contains(out.Request, "topsecret123") {
			t.Errorf("opt-out should reveal headers, got %q", out.Request)
		}
	})
}

// TestGetReplayEntryWsMidRuneTruncation verifies that slicing a UTF-8 text
// frame on a multi-byte rune boundary keeps bodyEncoding:"text" and valid UTF-8
// instead of flipping to base64 or emitting a broken trailing rune.
func TestGetReplayEntryWsMidRuneTruncation(t *testing.T) {
	// 1999 ASCII bytes + 2-byte 'é' (bytes 1999..2000) + 50 ASCII bytes.
	payload := strings.Repeat("a", 1999) + "é" + strings.Repeat("b", 50)

	for _, enc := range []string{"auto", "text"} {
		t.Run(enc, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterGetReplayEntryTool(s, c)
			})
			env.Mock.On("GetReplayEntryWs", wsEntryData(
				"entry-ws", nil, wsMessage("m1", "CLIENT", payload),
			))

			result := env.CallTool(t, "caido_get_replay_entry", map[string]any{
				"id": "entry-ws", "sessionKind": "WS",
				"bodyLimit": 2000, "bodyEncoding": enc,
			})
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}
			out := testutil.UnmarshalToolResult[tools.GetReplayEntryOutput](t, result)
			if len(out.Messages) != 1 {
				t.Fatalf("messages = %d, want 1", len(out.Messages))
			}
			m := out.Messages[0]
			if m.BodyEncoding != "text" {
				t.Errorf("bodyEncoding = %q, want text", m.BodyEncoding)
			}
			if !utf8.ValidString(m.Body) {
				t.Errorf("truncated text body is not valid UTF-8")
			}
			if !strings.HasSuffix(m.Body, "é") {
				t.Errorf("expected whole rune 'é' kept at boundary, got suffix %q", m.Body[len(m.Body)-4:])
			}
			if !m.Truncated || m.BodySize != len(payload) {
				t.Errorf("truncated=%v bodySize=%d, want true/%d", m.Truncated, m.BodySize, len(payload))
			}
		})
	}
}

// TestGetReplayEntryWsBinaryAndNegativeLimit verifies binary frames return
// base64 (even when the truncated prefix is ASCII) and negative bodyLimit is
// clamped to DefaultBodyLimit rather than disabling truncation.
func TestGetReplayEntryWsBinaryAndNegativeLimit(t *testing.T) {
	// First 2000 bytes are ASCII, followed by non-UTF-8 bytes: full frame is
	// binary, and negative bodyLimit must still truncate at DefaultBodyLimit.
	binaryPayload := append([]byte(strings.Repeat("a", 2500)), 0xff, 0xfe, 0x00)
	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		tools.RegisterGetReplayEntryTool(s, c)
	})
	env.Mock.On("GetReplayEntryWs", wsEntryData(
		"entry-ws", nil,
		map[string]any{
			"id": "m1",
			"head": map[string]any{
				"raw":       base64.StdEncoding.EncodeToString(binaryPayload),
				"direction": "CLIENT",
				"format":    "BINARY",
				"length":    len(binaryPayload),
				"createdAt": int64(1793734500000),
			},
		},
	))

	result := env.CallTool(t, "caido_get_replay_entry", map[string]any{
		"id": "entry-ws", "sessionKind": "WS",
		"bodyLimit": -1, "bodyOffset": -50,
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}
	out := testutil.UnmarshalToolResult[tools.GetReplayEntryOutput](t, result)
	m := out.Messages[0]
	if m.BodyEncoding != "base64" {
		t.Errorf("bodyEncoding = %q, want base64 for binary frame", m.BodyEncoding)
	}
	if !m.Truncated {
		t.Errorf("negative bodyLimit bypassed truncation")
	}
	decoded, err := base64.StdEncoding.DecodeString(m.Body)
	if err != nil {
		t.Fatalf("invalid base64 body: %v", err)
	}
	if len(decoded) != 2000 {
		t.Errorf("decoded length = %d, want 2000 (DefaultBodyLimit)", len(decoded))
	}
	if m.BodySize != len(binaryPayload) {
		t.Errorf("bodySize = %d, want %d", m.BodySize, len(binaryPayload))
	}
}

// TestGetReplayEntryAutoDetectsWs covers the default path: the HTTP query
// answers null for a WebSocket entry, so the tool retries as WS.
func TestGetReplayEntryAutoDetectsWs(t *testing.T) {
	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		tools.RegisterGetReplayEntryTool(s, c)
	})
	env.Mock.On("GetReplayEntry", map[string]any{"replayEntry": nil})
	env.Mock.On("GetReplayEntryWs", wsEntryData("entry-ws", nil))

	result := env.CallTool(t, "caido_get_replay_entry", map[string]any{
		"id": "entry-ws",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}
	out := testutil.UnmarshalToolResult[tools.GetReplayEntryOutput](t, result)
	if out.Kind != "ws" || out.ID != "entry-ws" {
		t.Fatalf("kind/id = %q/%q, want ws/entry-ws", out.Kind, out.ID)
	}
	if out.Draft != nil {
		t.Errorf("draft should be absent without one: %+v", *out.Draft)
	}
}

// TestGetReplayEntryAutoDoesNotRetryOnNonNotFoundError verifies auto mode does
// not fire a second GraphQL call when HTTP fails with a transport/GraphQL error
// or when local validation fails.
func TestGetReplayEntryAutoDoesNotRetryOnNonNotFoundError(t *testing.T) {
	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		tools.RegisterGetReplayEntryTool(s, c)
	})
	// No mock registered for GetReplayEntry -> mock returns GraphQL error.
	env.Mock.On("GetReplayEntryWs", wsEntryData("entry-ws", nil))

	result := env.CallTool(t, "caido_get_replay_entry", map[string]any{
		"id": "entry-ws",
	})
	if !result.IsError {
		t.Fatal("expected error when HTTP query fails with non-not-found error")
	}
	if got := env.Mock.Calls("GetReplayEntryWs"); got != 0 {
		t.Errorf("GetReplayEntryWs called %d times, want 0", got)
	}
}

// TestSetWsMessageDraftTool writes a draft, asserts the lightweight draft-state
// query is used instead of full GetReplayEntryWs, checks exact GraphQL
// variables, and verifies the echoed draft is capped at DefaultBodyLimit.
func TestSetWsMessageDraftTool(t *testing.T) {
	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		tools.RegisterSetWsMessageDraftTool(s, c)
	})
	env.Mock.ValidateAgainstSchema()
	env.Mock.On("GetReplayEntryWsDraftState", map[string]any{
		"replayEntry": map[string]any{
			"__typename": "ReplayEntryWs",
			"draft": map[string]any{
				"editorState": "ed-state",
			},
		},
	})
	largePayload := strings.Repeat("x", 5000)
	env.Mock.On("SetReplayEntryWsDraft", map[string]any{
		"updateReplayEntryDraft": map[string]any{
			"entry": map[string]any{
				"__typename": "ReplayEntryWs",
				"draft": map[string]any{
					"raw":       base64.StdEncoding.EncodeToString([]byte(largePayload)),
					"direction": "SERVER",
					"format":    "TEXT",
				},
			},
		},
	})

	result := env.CallTool(t, "caido_set_ws_message_draft", map[string]any{
		"id": "entry-ws", "payload": largePayload, "serverTimeoutMs": 7000,
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}
	out := testutil.UnmarshalToolResult[tools.SetWsMessageDraftOutput](t, result)
	if !out.Applied || out.Draft.Direction != "SERVER" || out.Draft.Format != "TEXT" {
		t.Fatalf("draft = %+v applied=%v", out.Draft, out.Applied)
	}
	if !out.Draft.Truncated || out.Draft.BodySize != 5000 || len(out.Draft.Body) != 2000 {
		t.Errorf("echoed draft truncated=%v size=%d len=%d, want true/5000/2000",
			out.Draft.Truncated, out.Draft.BodySize, len(out.Draft.Body))
	}
	if got := env.Mock.Calls("GetReplayEntryWs"); got != 0 {
		t.Errorf("SetWsDraft called full GetReplayEntryWs %d times, want 0", got)
	}
	if got := env.Mock.Calls("GetReplayEntryWsDraftState"); got != 1 {
		t.Errorf("GetReplayEntryWsDraftState called %d times, want 1", got)
	}

	vars := env.Mock.LastVariables("SetReplayEntryWsDraft")
	if vars == nil {
		t.Fatal("no variables captured for SetReplayEntryWsDraft")
	}
	input, _ := vars["input"].(map[string]any)
	ws, _ := input["ws"].(map[string]any)
	if got, _ := ws["raw"].(string); got != base64.StdEncoding.EncodeToString([]byte(largePayload)) {
		t.Errorf("raw on wire was not the full payload (len=%d)", len(got))
	}
	if ws["direction"] != "SERVER" || ws["format"] != "TEXT" {
		t.Errorf("direction/format = %v/%v", ws["direction"], ws["format"])
	}
	if ws["editorState"] != "ed-state" {
		t.Errorf("editorState = %v, want the existing state", ws["editorState"])
	}
	settings, _ := ws["settings"].(map[string]any)
	if ms, _ := settings["serverTimeoutMs"].(float64); ms != 7000 {
		t.Errorf("serverTimeoutMs = %v, want 7000", settings["serverTimeoutMs"])
	}
}

// TestSetWsMessageDraftRejects covers local validation: bad direction, format,
// base64 payload, timeout, and missing payload must fail before any GraphQL call.
func TestSetWsMessageDraftRejects(t *testing.T) {
	cases := []struct {
		name  string
		input map[string]any
	}{
		{"bad direction", map[string]any{
			"id": "e1", "payload": "x", "direction": "UP",
		}},
		{"bad format", map[string]any{
			"id": "e1", "payload": "x", "format": "JSON",
		}},
		{"bad base64", map[string]any{
			"id": "e1", "payload": "not base64!!", "payloadEncoding": "base64",
		}},
		{"negative timeout", map[string]any{
			"id": "e1", "payload": "x", "serverTimeoutMs": -1,
		}},
		{"excessive timeout", map[string]any{
			"id": "e1", "payload": "x", "serverTimeoutMs": 120001,
		}},
		{"missing payload", map[string]any{"id": "e1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterSetWsMessageDraftTool(s, c)
			})
			result := env.CallTool(t, "caido_set_ws_message_draft", tc.input)
			if !result.IsError {
				t.Fatalf("expected error, got %v", result.Content)
			}
		})
	}
}

// TestClearWsMessageDraftTool covers the clear mutation.
func TestClearWsMessageDraftTool(t *testing.T) {
	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		tools.RegisterClearWsMessageDraftTool(s, c)
	})
	env.Mock.ValidateAgainstSchema()
	env.Mock.On("ClearReplayWsDraft", map[string]any{
		"clearReplayEntryDraft": map[string]any{
			"entry": map[string]any{"__typename": "ReplayEntryWs", "id": "entry-ws"},
		},
	})

	result := env.CallTool(t, "caido_clear_ws_message_draft", map[string]any{
		"id": "entry-ws",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %v", result.Content)
	}
	out := testutil.UnmarshalToolResult[tools.ClearWsMessageDraftOutput](t, result)
	if !out.Cleared || out.EntryID != "entry-ws" {
		t.Fatalf("output = %+v", out)
	}
	vars := env.Mock.LastVariables("ClearReplayWsDraft")
	if vars["kind"] != "WS" {
		t.Errorf("kind variable = %v, want WS", vars["kind"])
	}
}

// TestWsDraftToolsWithheldInReadOnly verifies the write draft tools are not
// registered under --read-only while caido_get_replay_entry remains available.
func TestWsDraftToolsWithheldInReadOnly(t *testing.T) {
	list, _, err := listWith(t, tools.Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("RegisterAllWith(ReadOnly): %v", err)
	}
	names := toolNames(list)
	has := func(want string) bool {
		for _, n := range names {
			if n == want {
				return true
			}
		}
		return false
	}
	if has("caido_set_ws_message_draft") {
		t.Error("caido_set_ws_message_draft must be withheld in read-only mode")
	}
	if has("caido_clear_ws_message_draft") {
		t.Error("caido_clear_ws_message_draft must be withheld in read-only mode")
	}
	if !has("caido_get_replay_entry") {
		t.Error("caido_get_replay_entry must remain registered in read-only mode")
	}
}
