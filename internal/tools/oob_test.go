package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/gorilla/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newOOBTestEnv(t *testing.T, opts tools.Options) *testutil.MCPTestEnv {
	t.Helper()
	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		if _, err := tools.RegisterAllWith(context.Background(), s, c, opts); err != nil {
			t.Fatalf("RegisterAllWith: %v", err)
		}
	})
	env.Mock.ValidateAgainstSchema()
	return env
}

// subTestServer combines MockHandler for GraphQL HTTP queries (schema-validated)
// with a real graphql-transport-ws WebSocket endpoint at /ws/graphql.
type subTestServer struct {
	mock   *testutil.MockHandler
	server *httptest.Server
	client *caido.Client

	mu           sync.Mutex
	authHeaders  []string
	initAuths    []string
	subRequests  []subReqRecord
	onSubscribed func(conn *websocket.Conn, subID string)
}

type subReqRecord struct {
	OpName    string
	Query     string
	Variables map[string]any
}

func newSubTestServer(
	t *testing.T,
	onSubscribed func(conn *websocket.Conn, subID string),
) *subTestServer {
	t.Helper()
	mock := testutil.NewMockHandler()
	mock.ValidateAgainstSchema()
	s := &subTestServer{
		mock:         mock,
		onSubscribed: onSubscribed,
	}

	upgrader := websocket.Upgrader{
		Subprotocols: []string{"graphql-transport-ws"},
		CheckOrigin:  func(*http.Request) bool { return true },
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/graphql", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.authHeaders = append(s.authHeaders, r.Header.Get("Authorization"))
		s.mu.Unlock()

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("ws upgrade: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()

		var initMsg struct {
			Type    string            `json:"type"`
			Payload map[string]string `json:"payload"`
		}
		if err := conn.ReadJSON(&initMsg); err != nil {
			return
		}
		s.mu.Lock()
		s.initAuths = append(s.initAuths, initMsg.Payload["Authorization"])
		s.mu.Unlock()

		if err := conn.WriteJSON(map[string]any{"type": "connection_ack"}); err != nil {
			return
		}

		var subMsg struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Payload struct {
				OpName    string         `json:"operationName"`
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			} `json:"payload"`
		}
		if err := conn.ReadJSON(&subMsg); err != nil {
			return
		}
		s.mu.Lock()
		s.subRequests = append(s.subRequests, subReqRecord{
			OpName:    subMsg.Payload.OpName,
			Query:     subMsg.Payload.Query,
			Variables: subMsg.Payload.Variables,
		})
		s.mu.Unlock()

		if s.onSubscribed != nil {
			s.onSubscribed(conn, subMsg.ID)
		}

		// Keep socket open until client closes or disconnects.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})
	mux.Handle("/", mock)

	s.server = httptest.NewServer(mux)
	t.Cleanup(s.server.Close)

	client, err := caido.NewClient(caido.Options{
		URL:  s.server.URL,
		Auth: caido.PATAuth("test-token"),
	})
	if err != nil {
		t.Fatalf("caido.NewClient: %v", err)
	}
	s.client = client
	return s
}

func (s *subTestServer) mcpSession(t *testing.T, opts tools.Options) *mcp.ClientSession {
	t.Helper()
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	if _, err := tools.RegisterAllWith(context.Background(), mcpServer, s.client, opts); err != nil {
		t.Fatalf("RegisterAllWith: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	go func() { _, _ = mcpServer.Connect(ctx, st, nil) }()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "cli", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callMCPTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	rawArgs := make(map[string]json.RawMessage, len(args))
	for k, v := range args {
		b, _ := json.Marshal(v)
		rawArgs[k] = json.RawMessage(b)
	}
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: rawArgs,
	})
	if err != nil {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
		}
	}
	return res
}

func TestOOBGraphQLDocumentsMatchSchema(t *testing.T) {
	// Validate the subscription document directly against the vendored 0.60.0 schema.
	subDoc := `subscription CreatedOOBInteraction {
  createdOOBInteraction {
    interactionEdge {
      cursor
      node {
        id
        fullId
        protocol
        remoteAddress
        timestamp
        rawRequest
        rawResponse
        metadata {
          __typename
          ... on OOBInteractionMetadataDns { queryType }
          ... on OOBInteractionMetadataSmtp { from }
        }
      }
    }
  }
}`
	if err := testutil.ValidateDocument(subDoc); err != nil {
		t.Fatalf("createdOOBInteraction subscription failed schema validation: %v", err)
	}
}

func TestOOBSessionTool(t *testing.T) {
	t.Run("reuses existing session and mints sanitized canaries", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		env.Mock.On("GetOOBSession", map[string]any{
			"oobSession": map[string]any{
				"createdAt": 1700000000000,
				"hostname":  "abc123.oast.caido.io",
			},
		})

		res := env.CallTool(t, "caido_oob_session", map[string]any{
			"tags": []string{"SSRF_1", "  XXE Test! "},
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		if env.Mock.Calls("CreateOOBSession") != 0 {
			t.Fatal("CreateOOBSession must not run when oobSession exists and createNew=false")
		}

		out := testutil.UnmarshalToolResult[tools.OOBSessionOutput](t, res)
		if out.Hostname != "abc123.oast.caido.io" {
			t.Errorf("hostname = %q, want abc123.oast.caido.io", out.Hostname)
		}
		if out.Since <= 0 {
			t.Errorf("since = %d, want > 0", out.Since)
		}
		if len(out.Canaries) != 2 {
			t.Fatalf("canaries len = %d, want 2", len(out.Canaries))
		}
		re1 := regexp.MustCompile(`^ssrf-1-[0-9a-f]{4}\.abc123\.oast\.caido\.io$`)
		if out.Canaries[0].Tag != "ssrf-1" || !re1.MatchString(out.Canaries[0].Subdomain) {
			t.Errorf("canary[0] = %+v", out.Canaries[0])
		}
		if out.Canaries[0].HTTP != "http://"+out.Canaries[0].Subdomain ||
			out.Canaries[0].HTTPS != "https://"+out.Canaries[0].Subdomain ||
			out.Canaries[0].DNS != out.Canaries[0].Subdomain {
			t.Errorf("canary[0] schemes mismatch: %+v", out.Canaries[0])
		}
		re2 := regexp.MustCompile(`^xxe-test-[0-9a-f]{4}\.abc123\.oast\.caido\.io$`)
		if out.Canaries[1].Tag != "xxe-test" || !re2.MatchString(out.Canaries[1].Subdomain) {
			t.Errorf("canary[1] = %+v", out.Canaries[1])
		}
	})

	t.Run("creates session when oobSession is nil", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		env.Mock.On("GetOOBSession", map[string]any{"oobSession": nil})
		env.Mock.On("CreateOOBSession", map[string]any{
			"createOOBSession": map[string]any{
				"session": map[string]any{"createdAt": 1700000001000, "hostname": "new.oast.caido.io"},
				"error":   nil,
			},
		})

		res := env.CallTool(t, "caido_oob_session", map[string]any{})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		if env.Mock.Calls("CreateOOBSession") != 1 {
			t.Fatalf("CreateOOBSession calls = %d, want 1", env.Mock.Calls("CreateOOBSession"))
		}
		out := testutil.UnmarshalToolResult[tools.OOBSessionOutput](t, res)
		if out.Hostname != "new.oast.caido.io" {
			t.Errorf("hostname = %q, want new.oast.caido.io", out.Hostname)
		}
	})

	t.Run("createNew forces CreateOOBSession and surfaces userError", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		env.Mock.On("CreateOOBSession", map[string]any{
			"createOOBSession": map[string]any{
				"session": nil,
				"error": map[string]any{
					"__typename": "OOBUserError",
					"code":       "OOB_UNAVAILABLE",
					"oobReason":  "SERVER_UNAVAILABLE",
				},
			},
		})
		res := env.CallTool(t, "caido_oob_session", map[string]any{"createNew": true})
		if !res.IsError || !strings.Contains(contentText(res), "SERVER_UNAVAILABLE") {
			t.Fatalf("expected OOBUserError, got isError=%v: %s", res.IsError, contentText(res))
		}
		if env.Mock.Calls("GetOOBSession") != 0 {
			t.Fatal("GetOOBSession must not be called when createNew=true")
		}
	})

	t.Run("rejects >20 tags and empty sanitized tags", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		many := make([]string, 21)
		for i := range many {
			many[i] = fmt.Sprintf("t%d", i)
		}
		res := env.CallTool(t, "caido_oob_session", map[string]any{"tags": many})
		if !res.IsError {
			t.Fatal("expected error for >20 tags")
		}
		res2 := env.CallTool(t, "caido_oob_session", map[string]any{"tags": []string{"!!!"}})
		if !res2.IsError || !strings.Contains(contentText(res2), "DNS-safe") {
			t.Fatalf("expected DNS-safe error, got %s", contentText(res2))
		}
	})
}

func oobNodeFixture(id, fullID, protocol string, ts int64, rawReq string, rawResp *string, meta map[string]any) map[string]any {
	return map[string]any{
		"cursor": "cur-" + id,
		"node": map[string]any{
			"id":            id,
			"fullId":        fullID,
			"protocol":      protocol,
			"remoteAddress": "198.51.100.5",
			"timestamp":     ts,
			"rawRequest":    rawReq,
			"rawResponse":   rawResp,
			"metadata":      meta,
		},
	}
}

func TestOOBListTool(t *testing.T) {
	t.Run("returns newest-first, redacts HTTP/HTTPS headers, and truncates on rune boundary", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		respStr := "HTTP/1.1 200 OK\r\nSet-Cookie: sid=secret\r\n\r\nOK"
		// Place a 4-byte emoji straddling byte 45 so rune truncation preserves valid UTF-8.
		rawReq := "GET /cb HTTP/1.1\r\nAuthorization: Bearer topsecret\r\nX-Custom: ok\r\n\r\nhello-😀-tail"
		env.Mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 2},
				"edges": []map[string]any{
					oobNodeFixture("1", "ssrf-a1b2", "HTTP", 1700000001000, rawReq, &respStr, nil),
					oobNodeFixture("2", "xxe-c3d4", "DNS", 1700000002000, "DNS query Authorization: keep-dns", nil, map[string]any{
						"__typename": "OOBInteractionMetadataDns",
						"queryType":  "A",
					}),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": true,
					"startCursor":     "cur-1",
					"endCursor":       "cur-2",
				},
			},
		})

		// Compute limit right after "hello-" + 2 bytes of the 4-byte emoji.
		redactedPrefix := "GET /cb HTTP/1.1\r\nAuthorization: [REDACTED]\r\nX-Custom: ok\r\n\r\nhello-"
		cutLimit := len(redactedPrefix) + 2

		res := env.CallTool(t, "caido_oob_list", map[string]any{
			"bodyLimit": cutLimit,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		vars := env.Mock.LastVariables("ListOOBInteractions")
		if vars["last"] != float64(20) {
			t.Fatalf("expected last=20, got %v", vars)
		}
		if _, hasFirst := vars["first"]; hasFirst {
			t.Fatalf("expected backward pagination without first, got %v", vars)
		}

		out := testutil.UnmarshalToolResult[tools.OOBListOutput](t, res)
		if out.TotalCount != 2 || !out.HasMore || out.NextCursor != "cur-1" {
			t.Fatalf("pagination/count mismatch: %+v", out)
		}

		dnsItem := out.Interactions[0]
		if dnsItem.ID != "2" || dnsItem.DNSQueryType != "A" || dnsItem.MatchedTag != "xxe" {
			t.Errorf("expected newest DNS item at index 0, got %+v", dnsItem)
		}
		if !strings.Contains(dnsItem.RawRequest, "keep-dns") {
			t.Errorf("DNS rawRequest should not be HTTP-redacted: %s", dnsItem.RawRequest)
		}

		httpItem := out.Interactions[1]
		if httpItem.ID != "1" {
			t.Errorf("expected older HTTP item at index 1, got %+v", httpItem)
		}
		if strings.Contains(httpItem.RawRequest, "topsecret") {
			t.Errorf("Authorization leaked: %s", httpItem.RawRequest)
		}
		if !strings.Contains(httpItem.RawRequest, "Authorization: [REDACTED]") {
			t.Errorf("missing redaction marker: %s", httpItem.RawRequest)
		}
		if strings.Contains(httpItem.RawResponse, "sid=secret") {
			t.Errorf("Set-Cookie leaked: %s", httpItem.RawResponse)
		}
		if !httpItem.Truncated || !strings.HasSuffix(httpItem.RawRequest, "😀") {
			t.Errorf("expected rune-boundary truncation ending in 😀, got %q (truncated=%v)", httpItem.RawRequest, httpItem.Truncated)
		}
		if httpItem.MatchedTag != "ssrf" {
			t.Errorf("matchedTag = %q, want ssrf", httpItem.MatchedTag)
		}
	})

	t.Run("CAIDO_ALLOW_SENSITIVE_HEADERS disables OOB HTTP redaction", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "true")
		env := newOOBTestEnv(t, tools.Options{})
		env.Mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 1},
				"edges": []map[string]any{
					oobNodeFixture("1", "t-1234", "HTTPS", 1700000001000, "GET / HTTP/1.1\r\nAuthorization: Bearer real\r\n\r\n", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": false,
					"startCursor":     nil,
					"endCursor":       nil,
				},
			},
		})
		res := env.CallTool(t, "caido_oob_list", map[string]any{})
		out := testutil.UnmarshalToolResult[tools.OOBListOutput](t, res)
		if !strings.Contains(out.Interactions[0].RawRequest, "Bearer real") {
			t.Fatalf("expected unredacted header, got %s", out.Interactions[0].RawRequest)
		}
	})

	t.Run("filters by protocol and tag newest-first across backward pages", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		// Page 1 (newest) has 2 non-matching and 3 matching.
		env.Mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 3},
				"edges": []map[string]any{
					oobNodeFixture("2", "other-2222", "SMTP", 1700000002000, "mail", nil, map[string]any{
						"__typename": "OOBInteractionMetadataSmtp",
						"from":       "a@b.example",
					}),
					oobNodeFixture("3", "SSRF-3333", "SMTP", 1700000003000, "mail2", nil, map[string]any{
						"__typename": "OOBInteractionMetadataSmtp",
						"from":       "c@d.example",
					}),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": true,
					"startCursor":     "cur-2",
					"endCursor":       "cur-3",
				},
			},
		})
		// Page 2 (older, before cur-2) has 1 matching.
		env.Mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 3},
				"edges": []map[string]any{
					oobNodeFixture("1", "ssrf-1111", "SMTP", 1700000001000, "mail0", nil, map[string]any{
						"__typename": "OOBInteractionMetadataSmtp",
						"from":       "old@b.example",
					}),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     true,
					"hasPreviousPage": false,
					"startCursor":     "cur-1",
					"endCursor":       "cur-1",
				},
			},
		})

		res := env.CallTool(t, "caido_oob_list", map[string]any{
			"protocol": "SMTP",
			"tag":      "ssrf",
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.OOBListOutput](t, res)
		if len(out.Interactions) != 2 ||
			out.Interactions[0].ID != "3" || out.Interactions[0].SMTPFrom != "c@d.example" ||
			out.Interactions[1].ID != "1" || out.Interactions[1].SMTPFrom != "old@b.example" {
			t.Fatalf("filtered result = %+v", out.Interactions)
		}
		if before := env.Mock.LastVariables("ListOOBInteractions")["before"]; before != "cur-2" {
			t.Fatalf("second request before = %v, want cur-2", before)
		}
	})

	t.Run("filtered backward paging resumes cleanly with after cursor", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		env.Mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 3},
				"edges": []map[string]any{
					oobNodeFixture("1", "ssrf-1111", "DNS", 1700000001000, "q1", nil, nil),
					oobNodeFixture("2", "other-2222", "DNS", 1700000002000, "q2", nil, nil),
					oobNodeFixture("3", "ssrf-3333", "DNS", 1700000003000, "q3", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": false,
					"startCursor":     "cur-1",
					"endCursor":       "cur-3",
				},
			},
		})
		// Second call passes nextCursor as after -> sent as before=cur-2.
		env.Mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 3},
				"edges": []map[string]any{
					oobNodeFixture("1", "ssrf-1111", "DNS", 1700000001000, "q1", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     true,
					"hasPreviousPage": false,
					"startCursor":     "cur-1",
					"endCursor":       "cur-1",
				},
			},
		})

		res1 := env.CallTool(t, "caido_oob_list", map[string]any{
			"tag":   "ssrf",
			"limit": 1,
		})
		if res1.IsError {
			t.Fatalf("unexpected error: %s", contentText(res1))
		}
		out1 := testutil.UnmarshalToolResult[tools.OOBListOutput](t, res1)
		if len(out1.Interactions) != 1 || out1.Interactions[0].ID != "3" || !out1.HasMore || out1.NextCursor != "cur-2" {
			t.Fatalf("page 1 = %+v, want id=3 hasMore=true nextCursor=cur-2", out1)
		}

		res2 := env.CallTool(t, "caido_oob_list", map[string]any{
			"tag":   "ssrf",
			"limit": 1,
			"after": out1.NextCursor,
		})
		if res2.IsError {
			t.Fatalf("unexpected error: %s", contentText(res2))
		}
		out2 := testutil.UnmarshalToolResult[tools.OOBListOutput](t, res2)
		if len(out2.Interactions) != 1 || out2.Interactions[0].ID != "1" || out2.HasMore {
			t.Fatalf("page 2 = %+v, want id=1 hasMore=false", out2)
		}
		if before := env.Mock.LastVariables("ListOOBInteractions")["before"]; before != "cur-2" {
			t.Fatalf("resumed request before = %v, want cur-2", before)
		}
	})

	t.Run("rejects invalid protocol", func(t *testing.T) {
		env := newOOBTestEnv(t, tools.Options{})
		res := env.CallTool(t, "caido_oob_list", map[string]any{"protocol": "GOPHER"})
		if !res.IsError {
			t.Fatal("expected invalid protocol error")
		}
	})
}

func TestOOBClearTool(t *testing.T) {
	env := newOOBTestEnv(t, tools.Options{})
	env.Mock.On("ClearOOBInteractions", map[string]any{
		"clearOOBInteractions": map[string]any{
			"deletedIds": []string{"1", "2", "3"},
			"error":      nil,
		},
	})
	res := env.CallTool(t, "caido_oob_clear", map[string]any{})
	if res.IsError {
		t.Fatalf("unexpected error: %s", contentText(res))
	}
	out := testutil.UnmarshalToolResult[tools.OOBClearOutput](t, res)
	if !out.Cleared || out.DeletedCount != 3 {
		t.Fatalf("got %+v, want cleared=true deletedCount=3", out)
	}
}

func TestOOBRestrictionsReadOnlyAndEnforceScope(t *testing.T) {
	t.Run("read-only exposes list and wait, withholds session and clear", func(t *testing.T) {
		list, _, err := listWith(t, tools.Options{Toolsets: []string{"oob"}, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		got := toolNames(list)
		want := []string{"caido_oob_list", "caido_oob_wait"}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("read-only oob tools = %v, want %v", got, want)
		}
	})

	t.Run("enforce-scope keeps all 4 oob tools", func(t *testing.T) {
		list, _, err := listWith(t, tools.Options{Toolsets: []string{"oob"}, EnforceScope: true})
		if err != nil {
			t.Fatal(err)
		}
		got := toolNames(list)
		want := []string{"caido_oob_clear", "caido_oob_list", "caido_oob_session", "caido_oob_wait"}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("enforce-scope oob tools = %v, want %v", got, want)
		}
	})
}

func TestOOBWaitSubscriptionCatchupDedupAndRedaction(t *testing.T) {
	t.Run("subscribes first, catches up since, deduplicates id, redacts HTTP, uses TokenProvider", func(t *testing.T) {
		subscribed := make(chan struct{})
		srv := newSubTestServer(t, func(conn *websocket.Conn, subID string) {
			close(subscribed)
			// Emit duplicate of catch-up id="2", plus a fresh HTTP interaction id="3".
			_ = conn.WriteJSON(map[string]any{
				"id":   subID,
				"type": "next",
				"payload": map[string]any{
					"data": map[string]any{
						"createdOOBInteraction": map[string]any{
							"interactionEdge": oobNodeFixture("2", "ssrf-aaaa", "HTTP", 1005, "GET /dup HTTP/1.1\r\n\r\n", nil, nil),
						},
					},
				},
			})
			_ = conn.WriteJSON(map[string]any{
				"id":   subID,
				"type": "next",
				"payload": map[string]any{
					"data": map[string]any{
						"createdOOBInteraction": map[string]any{
							"interactionEdge": oobNodeFixture(
								"3", "ssrf-bbbb", "HTTPS", 1010,
								"POST /leak HTTP/1.1\r\nCookie: session=abc\r\n\r\nbody", nil, nil,
							),
						},
					},
				},
			})
		})

		// Queue catch-up: id="1" is older than since=1000, id="2" is >= since=1000.
		srv.mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 2},
				"edges": []map[string]any{
					oobNodeFixture("1", "ssrf-0000", "HTTP", 999, "GET /old HTTP/1.1\r\n\r\n", nil, nil),
					oobNodeFixture("2", "ssrf-aaaa", "HTTP", 1005, "GET /catchup HTTP/1.1\r\nAuthorization: Bearer x\r\n\r\n", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": false,
					"startCursor":     "cur-1",
					"endCursor":       "cur-2",
				},
			},
		})

		session := srv.mcpSession(t, tools.Options{
			TokenProvider: func(context.Context) (string, error) {
				return "provider-tok", nil
			},
		})
		res := callMCPTool(t, session, "caido_oob_wait", map[string]any{
			"since":      1000,
			"tag":        "ssrf",
			"untilCount": 2,
			"waitMs":     2000,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		<-subscribed

		out := testutil.UnmarshalToolResult[tools.OOBWaitOutput](t, res)
		if out.TimedOut {
			t.Fatal("expected timedOut=false")
		}
		if len(out.Interactions) != 2 {
			t.Fatalf("got %d interactions, want 2: %+v", len(out.Interactions), out.Interactions)
		}
		if out.Interactions[0].ID != "2" || out.Interactions[1].ID != "3" {
			t.Errorf("unexpected IDs: %+v", out.Interactions)
		}
		if strings.Contains(out.Interactions[0].RawRequest, "Bearer x") ||
			strings.Contains(out.Interactions[1].RawRequest, "session=abc") {
			t.Errorf("sensitive headers leaked in oob_wait: %+v", out.Interactions)
		}

		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(srv.authHeaders) != 1 || srv.authHeaders[0] != "Bearer provider-tok" {
			t.Errorf("authHeaders = %v", srv.authHeaders)
		}
		if len(srv.initAuths) != 1 || srv.initAuths[0] != "Bearer provider-tok" {
			t.Errorf("initAuths = %v", srv.initAuths)
		}
		if srv.mock.Calls("ListOOBInteractions") != 1 {
			t.Errorf("catch-up query calls = %d, want 1", srv.mock.Calls("ListOOBInteractions"))
		}
	})

	t.Run("falls back to StaticToken and returns timedOut=true on expiry", func(t *testing.T) {
		t.Setenv("CAIDO_ACCESS_TOKEN", "env-tok")
		srv := newSubTestServer(t, nil)
		session := srv.mcpSession(t, tools.Options{})

		res := callMCPTool(t, session, "caido_oob_wait", map[string]any{
			"waitMs": 80,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.OOBWaitOutput](t, res)
		if !out.TimedOut || len(out.Interactions) != 0 {
			t.Fatalf("got %+v, want timedOut=true and 0 interactions", out)
		}
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(srv.authHeaders) != 1 || srv.authHeaders[0] != "Bearer env-tok" {
			t.Errorf("authHeaders = %v, want Bearer env-tok", srv.authHeaders)
		}
	})

	t.Run("propagates TokenProvider error", func(t *testing.T) {
		srv := newSubTestServer(t, nil)
		session := srv.mcpSession(t, tools.Options{
			TokenProvider: func(context.Context) (string, error) {
				return "", fmt.Errorf("token expired")
			},
		})
		res := callMCPTool(t, session, "caido_oob_wait", map[string]any{"waitMs": 100})
		if !res.IsError || !strings.Contains(contentText(res), "token expired") {
			t.Fatalf("expected token error, got %s", contentText(res))
		}
	})

	t.Run("subscribe happens before catch-up query", func(t *testing.T) {
		events := make([]string, 0, 2)
		var mu sync.Mutex
		srv := newSubTestServer(t, func(conn *websocket.Conn, subID string) {
			// Small delay before emitting match so catch-up runs too.
			time.Sleep(15 * time.Millisecond)
			_ = conn.WriteJSON(map[string]any{
				"id":   subID,
				"type": "next",
				"payload": map[string]any{
					"data": map[string]any{
						"createdOOBInteraction": map[string]any{
							"interactionEdge": oobNodeFixture("9", "t-1234", "DNS", 2000, "dns", nil, nil),
						},
					},
				},
			})
		})
		// Wrap server handler to record the happens-before order between the
		// synchronous WS handshake (/ws/graphql -> connection_ack) and the
		// subsequent HTTP catch-up query. (Recording after server-side ReadJSON
		// of the fire-and-forget subscribe frame races with the HTTP goroutine.)
		origHandler := srv.server.Config.Handler
		srv.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if r.URL.Path == "/ws/graphql" {
				events = append(events, "ws_subscribe")
			} else {
				events = append(events, "catchup")
			}
			mu.Unlock()
			origHandler.ServeHTTP(w, r)
		})
		srv.mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 0},
				"edges": []map[string]any{},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": false,
					"startCursor":     nil,
					"endCursor":       nil,
				},
			},
		})

		session := srv.mcpSession(t, tools.Options{})
		res := callMCPTool(t, session, "caido_oob_wait", map[string]any{
			"since":  1500,
			"waitMs": 1000,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		mu.Lock()
		defer mu.Unlock()
		if len(events) < 2 || events[0] != "ws_subscribe" || events[1] != "catchup" {
			t.Fatalf("order = %v, want [ws_subscribe catchup]", events)
		}
	})

	t.Run("newest-first multi-page catch-up finds match on page 2 passing before cursor", func(t *testing.T) {
		srv := newSubTestServer(t, nil)
		// Page 1 (newest) has no tag match, all >= since; pages backward via startCursor.
		srv.mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 102},
				"edges": []map[string]any{
					oobNodeFixture("101", "other-1010", "HTTP", 1010, "GET /other HTTP/1.1\r\n\r\n", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": true,
					"startCursor":     "cur-start-p2",
					"endCursor":       "cur-101",
				},
			},
		})
		// Page 2 (older, before cur-start-p2) has the matching callback.
		srv.mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 102},
				"edges": []map[string]any{
					oobNodeFixture("2", "ssrf-aaaa", "HTTP", 1005, "GET /hit HTTP/1.1\r\n\r\n", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     true,
					"hasPreviousPage": false,
					"startCursor":     "cur-start-p1",
					"endCursor":       "cur-2",
				},
			},
		})

		session := srv.mcpSession(t, tools.Options{})
		res := callMCPTool(t, session, "caido_oob_wait", map[string]any{
			"since":      1000,
			"tag":        "ssrf",
			"untilCount": 1,
			"waitMs":     2000,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.OOBWaitOutput](t, res)
		if out.TimedOut {
			t.Fatal("expected timedOut=false")
		}
		if len(out.Interactions) != 1 || out.Interactions[0].ID != "2" {
			t.Fatalf("got %+v, want single interaction id=2", out.Interactions)
		}
		if calls := srv.mock.Calls("ListOOBInteractions"); calls != 2 {
			t.Fatalf("ListOOBInteractions calls = %d, want 2", calls)
		}
		if before := srv.mock.LastVariables("ListOOBInteractions")["before"]; before != "cur-start-p2" {
			t.Fatalf("second request before = %v, want cur-start-p2", before)
		}
	})

	t.Run("stops paging early when an edge has timestamp < since", func(t *testing.T) {
		srv := newSubTestServer(t, func(conn *websocket.Conn, subID string) {
			time.Sleep(15 * time.Millisecond)
			_ = conn.WriteJSON(map[string]any{
				"id":   subID,
				"type": "next",
				"payload": map[string]any{
					"data": map[string]any{
						"createdOOBInteraction": map[string]any{
							"interactionEdge": oobNodeFixture("3", "ssrf-live", "DNS", 1020, "dns", nil, nil),
						},
					},
				},
			})
		})
		srv.mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 500},
				"edges": []map[string]any{
					oobNodeFixture("1", "ssrf-0000", "HTTP", 999, "GET /old HTTP/1.1\r\n\r\n", nil, nil),
					oobNodeFixture("2", "other-2222", "HTTP", 1005, "GET /other HTTP/1.1\r\n\r\n", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": true,
					"startCursor":     "cur-start-p2",
					"endCursor":       "cur-2",
				},
			},
		})

		session := srv.mcpSession(t, tools.Options{})
		res := callMCPTool(t, session, "caido_oob_wait", map[string]any{
			"since":      1000,
			"tag":        "ssrf",
			"untilCount": 1,
			"waitMs":     2000,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.OOBWaitOutput](t, res)
		if out.TimedOut || len(out.Interactions) != 1 || out.Interactions[0].ID != "3" {
			t.Fatalf("got %+v, want live interaction id=3", out)
		}
		if calls := srv.mock.Calls("ListOOBInteractions"); calls != 1 {
			t.Fatalf("ListOOBInteractions calls = %d, want 1 (must stop once timestamp < since)", calls)
		}
	})

	t.Run("stops paging early when page 1 satisfies untilCount", func(t *testing.T) {
		srv := newSubTestServer(t, nil)
		srv.mock.On("ListOOBInteractions", map[string]any{
			"oobInteractions": map[string]any{
				"count": map[string]any{"value": 2},
				"edges": []map[string]any{
					oobNodeFixture("1", "ssrf-1111", "DNS", 1005, "dns", nil, nil),
				},
				"pageInfo": map[string]any{
					"hasNextPage":     false,
					"hasPreviousPage": true,
					"startCursor":     "cur-start-p1",
					"endCursor":       "cur-p1",
				},
			},
		})

		session := srv.mcpSession(t, tools.Options{})
		res := callMCPTool(t, session, "caido_oob_wait", map[string]any{
			"since":      1000,
			"tag":        "ssrf",
			"untilCount": 1,
			"waitMs":     2000,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.OOBWaitOutput](t, res)
		if out.TimedOut {
			t.Fatal("expected timedOut=false")
		}
		if len(out.Interactions) != 1 || out.Interactions[0].ID != "1" {
			t.Fatalf("got %+v, want single interaction id=1", out.Interactions)
		}
		if calls := srv.mock.Calls("ListOOBInteractions"); calls != 1 {
			t.Fatalf("ListOOBInteractions calls = %d, want 1", calls)
		}
	})
}

func TestOOBNoProjectSelectedHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errors": []map[string]string{
				{"message": "Operation error"},
			},
		})
	}))
	t.Cleanup(srv.Close)

	client, err := caido.NewClient(caido.Options{
		URL:  srv.URL,
		Auth: caido.PATAuth("test-token"),
	})
	if err != nil {
		t.Fatalf("caido.NewClient: %v", err)
	}
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	if _, err := tools.RegisterAllWith(context.Background(), mcpServer, client, tools.Options{}); err != nil {
		t.Fatalf("RegisterAllWith: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	go func() { _, _ = mcpServer.Connect(ctx, st, nil) }()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "cli", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"caido_oob_session", map[string]any{}},
		{"caido_oob_list", map[string]any{}},
		{"caido_oob_clear", map[string]any{}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			res := callMCPTool(t, session, tc.tool, tc.args)
			if !res.IsError {
				t.Fatalf("expected error for %s", tc.tool)
			}
			if !strings.Contains(contentText(res), "caido_select_project") {
				t.Fatalf("expected caido_select_project hint in %q", contentText(res))
			}
		})
	}
}
