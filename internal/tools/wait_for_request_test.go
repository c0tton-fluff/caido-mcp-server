package tools_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	"github.com/gorilla/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCreatedRequestSubscriptionMatchesSchema(t *testing.T) {
	subDoc := `subscription CreatedRequest($filter: HTTPQLInput, $scopeId: ID) {
  createdRequest(filter: $filter, scopeId: $scopeId) {
    requestEdge {
      cursor
      node {
        id
        host
        port
        isTls
        method
        path
        query
        createdAt
        raw
        response {
          id
          statusCode
          roundtripTime
          length
          raw
        }
      }
    }
  }
}`
	if err := testutil.ValidateDocument(subDoc); err != nil {
		t.Fatalf("createdRequest subscription failed schema validation: %v", err)
	}
}

func TestWaitForRequestTool(t *testing.T) {
	t.Run("receives matching requests, forwards filter/scopeId, redacts headers, toggles body", func(t *testing.T) {
		rawReq := base64.StdEncoding.EncodeToString([]byte(
			"POST /api/login?next=home HTTP/1.1\r\nHost: api.example.com\r\nAuthorization: Bearer secret-jwt\r\nCookie: sid=xyz\r\n\r\n{\"user\":\"alice\"}",
		))
		rawResp := base64.StdEncoding.EncodeToString([]byte(
			"HTTP/1.1 200 OK\r\nSet-Cookie: session=newsecret\r\nContent-Type: application/json\r\n\r\n{\"ok\":true,\"extra\":\"tail\"}",
		))

		srv := newSubTestServer(t, func(conn *websocket.Conn, subID string) {
			_ = conn.WriteJSON(map[string]any{
				"id":   subID,
				"type": "next",
				"payload": map[string]any{
					"data": map[string]any{
						"createdRequest": map[string]any{
							"requestEdge": map[string]any{
								"cursor": "c1",
								"node": map[string]any{
									"id":        "req-42",
									"host":      "api.example.com",
									"port":      443,
									"isTls":     true,
									"method":    "POST",
									"path":      "/api/login",
									"query":     "next=home",
									"createdAt": 1700000000000,
									"raw":       rawReq,
									"response": map[string]any{
										"id":            "resp-42",
										"statusCode":    200,
										"roundtripTime": 35,
										"length":        120,
										"raw":           rawResp,
									},
								},
							},
						},
					},
				},
			})
		})
		srv.mock.On("ListScopes", map[string]any{
			"scopes": []map[string]any{scopeRow("7", "prod", []string{"*.example.com"}, []string{})},
		})

		session := srv.mcpSession(t, tools.Options{
			Toolsets: []string{"history"},
			TokenProvider: func(context.Context) (string, error) {
				return "ws-tok", nil
			},
		})

		// First call: includeBody=false (default) -> headers redacted, body omitted.
		res := callMCPTool(t, session, "caido_wait_for_request", map[string]any{
			"httpql":  `req.host.eq:"api.example.com"`,
			"scopeId": "7",
			"waitMs":  2000,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.WaitForRequestOutput](t, res)
		if out.TimedOut || len(out.Requests) != 1 {
			t.Fatalf("got %+v, want 1 request and timedOut=false", out)
		}
		got := out.Requests[0]
		if got.ID != "req-42" || got.URL != "https://api.example.com/api/login?next=home" || got.StatusCode != 200 {
			t.Errorf("summary mismatch: %+v", got)
		}
		if got.Request == nil || got.Response == nil {
			t.Fatalf("expected parsed request and response: %+v", got)
		}
		if got.Request.Body != "" || got.Response.Body != "" {
			t.Errorf("expected empty bodies when includeBody=false, req=%q resp=%q", got.Request.Body, got.Response.Body)
		}
		reqJSON := fmt.Sprintf("%+v", got.Request.Headers)
		respJSON := fmt.Sprintf("%+v", got.Response.Headers)
		if strings.Contains(reqJSON, "secret-jwt") || strings.Contains(reqJSON, "sid=xyz") || strings.Contains(respJSON, "newsecret") {
			t.Errorf("sensitive headers leaked: req=%s resp=%s", reqJSON, respJSON)
		}
		if !strings.Contains(reqJSON, "[REDACTED]") || !strings.Contains(respJSON, "[REDACTED]") {
			t.Errorf("expected [REDACTED] markers: req=%s resp=%s", reqJSON, respJSON)
		}

		// Verify subscription variables forwarded filter and scopeId.
		srv.mu.Lock()
		vars := srv.subRequests[0].Variables
		srv.mu.Unlock()
		filter, _ := vars["filter"].(map[string]any)
		if filter["code"] != `req.host.eq:"api.example.com"` || vars["scopeId"] != "7" {
			t.Errorf("variables = %+v", vars)
		}

		// Second call: includeBody=true with bodyLimit=11 -> body truncated cleanly.
		res2 := callMCPTool(t, session, "caido_wait_for_request", map[string]any{
			"includeBody": true,
			"bodyLimit":   11,
			"waitMs":      2000,
		})
		if res2.IsError {
			t.Fatalf("unexpected error: %s", contentText(res2))
		}
		out2 := testutil.UnmarshalToolResult[tools.WaitForRequestOutput](t, res2)
		if out2.Requests[0].Request.Body != `{"user":"al` || !out2.Requests[0].Request.Truncated {
			t.Errorf("expected truncated request body, got %+v", out2.Requests[0].Request)
		}
	})

	t.Run("rejects unknown scopeId before subscribing", func(t *testing.T) {
		srv := newSubTestServer(t, nil)
		srv.mock.On("ListScopes", map[string]any{"scopes": []map[string]any{}})
		session := srv.mcpSession(t, tools.Options{Toolsets: []string{"history"}})

		res := callMCPTool(t, session, "caido_wait_for_request", map[string]any{
			"scopeId": "999",
			"waitMs":  1000,
		})
		if !res.IsError || !strings.Contains(contentText(res), "scope 999 not found") {
			t.Fatalf("expected unknown scope error, got %s", contentText(res))
		}
		srv.mu.Lock()
		subCount := len(srv.subRequests)
		srv.mu.Unlock()
		if subCount != 0 {
			t.Fatalf("must not dial WS when scopeId invalid, got %d subscriptions", subCount)
		}
	})

	t.Run("returns timedOut=true with partial matches on untilCount", func(t *testing.T) {
		rawReq := base64.StdEncoding.EncodeToString([]byte("GET /a HTTP/1.1\r\nHost: a.example\r\n\r\n"))
		srv := newSubTestServer(t, func(conn *websocket.Conn, subID string) {
			_ = conn.WriteJSON(map[string]any{
				"id":   subID,
				"type": "next",
				"payload": map[string]any{
					"data": map[string]any{
						"createdRequest": map[string]any{
							"requestEdge": map[string]any{
								"cursor": "c1",
								"node": map[string]any{
									"id": "r1", "host": "a.example", "port": 80,
									"isTls": false, "method": "GET", "path": "/a",
									"query": "", "createdAt": 1700000000000, "raw": rawReq,
								},
							},
						},
					},
				},
			})
		})
		session := srv.mcpSession(t, tools.Options{Toolsets: []string{"history"}})
		res := callMCPTool(t, session, "caido_wait_for_request", map[string]any{
			"untilCount": 3,
			"waitMs":     100,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.WaitForRequestOutput](t, res)
		if !out.TimedOut || len(out.Requests) != 1 {
			t.Fatalf("got %+v, want 1 request and timedOut=true", out)
		}
	})

	t.Run("available under read-only and enforce-scope", func(t *testing.T) {
		listRO, _, err := listWith(t, tools.Options{Toolsets: []string{"history"}, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		listScope, _, err := listWith(t, tools.Options{Toolsets: []string{"history"}, EnforceScope: true})
		if err != nil {
			t.Fatal(err)
		}
		for label, list := range map[string][]*mcp.Tool{"read-only": listRO, "enforce-scope": listScope} {
			found := false
			for _, tool := range list {
				if tool.Name == "caido_wait_for_request" {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("caido_wait_for_request missing under %s", label)
			}
		}
	})
}
