package tools

import (
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/replay"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEditRequestReplaceMethod(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		newMethod string
		want      string
	}{
		{
			name:      "three token request line",
			raw:       "GET /api HTTP/1.1\r\nHost: example.com\r\n\r\n",
			newMethod: "POST",
			want:      "POST /api HTTP/1.1\r\nHost: example.com\r\n\r\n",
		},
		{
			name:      "two token request line",
			raw:       "GET /api\r\nHost: example.com\r\n\r\n",
			newMethod: "POST",
			want:      "POST /api\r\nHost: example.com\r\n\r\n",
		},
		{
			name:      "no CRLF returns input unchanged",
			raw:       "GET /api HTTP/1.1",
			newMethod: "POST",
			want:      "GET /api HTTP/1.1",
		},
		{
			name:      "single token request line unchanged",
			raw:       "GET\r\nHost: example.com\r\n\r\n",
			newMethod: "POST",
			want:      "GET\r\nHost: example.com\r\n\r\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := replaceMethod(tt.raw, tt.newMethod); got != tt.want {
				t.Errorf("replaceMethod() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEditRequestReplacePath(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		newPath string
		want    string
	}{
		{
			name:    "three token request line",
			raw:     "GET /old HTTP/1.1\r\nHost: example.com\r\n\r\n",
			newPath: "/new",
			want:    "GET /new HTTP/1.1\r\nHost: example.com\r\n\r\n",
		},
		{
			name:    "two token request line",
			raw:     "GET /old\r\nHost: example.com\r\n\r\n",
			newPath: "/new",
			want:    "GET /new\r\nHost: example.com\r\n\r\n",
		},
		{
			name:    "no CRLF returns input unchanged",
			raw:     "GET /old HTTP/1.1",
			newPath: "/new",
			want:    "GET /old HTTP/1.1",
		},
		{
			name:    "single token request line unchanged",
			raw:     "GET\r\nHost: example.com\r\n\r\n",
			newPath: "/new",
			want:    "GET\r\nHost: example.com\r\n\r\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := replacePath(tt.raw, tt.newPath); got != tt.want {
				t.Errorf("replacePath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEditRequestRemoveHeader(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		hdr  string
		want string
	}{
		{
			name: "removes matching header preserves body",
			raw:  "GET / HTTP/1.1\r\nX-A: 1\r\nX-B: 2\r\n\r\nbody",
			hdr:  "X-A",
			want: "GET / HTTP/1.1\r\nX-B: 2\r\n\r\nbody",
		},
		{
			name: "case insensitive removal",
			raw:  "GET / HTTP/1.1\r\nContent-Type: text/html\r\nX-Custom: v\r\n\r\n",
			hdr:  "content-type",
			want: "GET / HTTP/1.1\r\nX-Custom: v\r\n\r\n",
		},
		{
			name: "colon-less header line preserved",
			raw:  "GET / HTTP/1.1\r\nBadHeaderNoColon\r\nHost: example.com\r\n\r\nbody",
			hdr:  "Host",
			want: "GET / HTTP/1.1\r\nBadHeaderNoColon\r\n\r\nbody",
		},
		{
			name: "no header block returns unchanged",
			raw:  "GET / HTTP/1.1\r\nHost: example.com",
			hdr:  "Host",
			want: "GET / HTTP/1.1\r\nHost: example.com",
		},
		{
			name: "absent header is no-op",
			raw:  "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n",
			hdr:  "X-Absent",
			want: "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := removeHeader(tt.raw, tt.hdr); got != tt.want {
				t.Errorf("removeHeader() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestEditRequestReplaceBody pins the behavior of replaceBody.
//
// The header-body separator ("\r\n\r\n") must appear exactly once between
// the last header line and the body. Content-Length must equal len(newBody).
func TestEditRequestReplaceBody(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		newBody string
		want    string
		checkCL bool
	}{
		{
			name:    "injects Content-Length and replaces body",
			raw:     "POST /submit HTTP/1.1\r\nHost: example.com\r\nContent-Length: 5\r\n\r\nhello",
			newBody: "abc",
			want:    "POST /submit HTTP/1.1\r\nHost: example.com\r\nContent-Length: 3\r\n\r\nabc",
			checkCL: true,
		},
		{
			name:    "no header block appends separator and body",
			raw:     "GET / HTTP/1.1\r\nHost: example.com",
			newBody: "abc",
			want:    "GET / HTTP/1.1\r\nHost: example.com\r\n\r\nabc",
		},
		{
			name:    "empty body strips Content-Length only",
			raw:     "POST / HTTP/1.1\r\nHost: example.com\r\nContent-Length: 5\r\n\r\nhello",
			newBody: "",
			want:    "POST / HTTP/1.1\r\nHost: example.com\r\n\r\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := replaceBody(tt.raw, tt.newBody)
			if got != tt.want {
				t.Errorf("replaceBody() = %q, want %q", got, tt.want)
			}
			if tt.checkCL {
				wantHdr := "Content-Length: " + strconv.Itoa(len(tt.newBody))
				if !strings.Contains(got, wantHdr) {
					t.Errorf("replaceBody() missing %q in %q", wantHdr, got)
				}
			}
		})
	}
}

// TestEditRequestHandler exercises editRequestHandler end-to-end against the
// GraphQL mock: it fetches the source request, applies a method + header +
// body override, then runs the Caido 0.57 default-session send/poll flow
// (mirroring send_request_test.go's setupSendMocks wiring).
func TestEditRequestHandler(t *testing.T) {
	replay.ResetDefaultSession("")
	t.Cleanup(func() { replay.ResetDefaultSession("") })

	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		RegisterEditRequestTool(s, c)
	})

	const (
		sessionID = "edit-sess"
		entryID   = "edit-entry"
		requestID = "edit-req"
	)

	// 1. Fetch the source request to modify.
	env.Mock.On("GetRequest", testutil.GetRequestFullResponse("req-src", "original body"))
	// 2. Default-session send flow: empty session created, no active entry ->
	//    fallback seeded session, task started, poll finds the new entry.
	env.Mock.On("CreateReplaySession", testutil.CreateReplaySessionResponse(sessionID))
	env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse(sessionID, ""))
	env.Mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse(sessionID, entryID))
	env.Mock.On("StartReplayTask", testutil.StartReplayTaskResponse())
	env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse(sessionID, entryID))
	env.Mock.On("GetReplayEntry", testutil.GetReplayEntryResponse(entryID, requestID, 200, "response body"))

	result := env.CallTool(t, "caido_edit_request", map[string]any{
		"requestId":  "req-src",
		"method":     "PUT",
		"setHeaders": map[string]any{"X-Test": "yes"},
		"body":       "newbody",
	})
	if result.IsError {
		t.Fatalf("unexpected error result: %+v", result.Content)
	}

	output := testutil.UnmarshalToolResult[SendRequestOutput](t, result)
	if output.SessionID != sessionID {
		t.Errorf("SessionID = %q, want %q", output.SessionID, sessionID)
	}
	if output.EntryID != entryID {
		t.Errorf("EntryID = %q, want %q", output.EntryID, entryID)
	}
	if output.RequestID != requestID {
		t.Errorf("RequestID = %q, want %q", output.RequestID, requestID)
	}
	if output.StatusCode != 200 {
		t.Errorf("StatusCode = %d, want 200", output.StatusCode)
	}
}

// TestEditRequestIdenticalBodyKeepsHeaders verifies a byte-identical body
// dedup clears only the body: headers can change on an identical body and
// must stay visible (same rule as send_request).
func TestEditRequestIdenticalBodyKeepsHeaders(t *testing.T) {
	replay.ResetDefaultSession("")
	t.Cleanup(func() { replay.ResetDefaultSession("") })
	httputil.GlobalResponseCache().Clear("dup-sess")
	t.Cleanup(func() { httputil.GlobalResponseCache().Clear("dup-sess") })

	env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
		RegisterEditRequestTool(s, c)
	})
	env.Mock.On("GetRequest", testutil.GetRequestFullResponse("req-src", "original body"))
	env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse("dup-sess", "e1"))
	env.Mock.On("UpdateReplayEntryDraft", testutil.UpdateReplayEntryDraftResponse("e1"))
	env.Mock.On("StartReplayTask", testutil.StartReplayTaskResponse())
	env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse("dup-sess", "e2"))
	env.Mock.On("GetReplayEntry", testutil.GetReplayEntryResponse("e2", "r2", 200, "same body"))

	args := map[string]any{"requestId": "req-src", "sessionId": "dup-sess"}
	first := testutil.UnmarshalToolResult[SendRequestOutput](t, env.CallTool(t, "caido_edit_request", args))
	if first.Response == nil || first.Response.Body == "" {
		t.Fatalf("first response should carry its body, got %+v", first.Response)
	}

	env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse("dup-sess", "e2"))
	env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse("dup-sess", "e3"))
	env.Mock.On("GetReplayEntry", testutil.GetReplayEntryResponse("e3", "r3", 200, "same body"))
	second := testutil.UnmarshalToolResult[SendRequestOutput](t, env.CallTool(t, "caido_edit_request", args))
	if second.Diff == nil || !second.Diff.Same {
		t.Fatalf("want an identical-body diff, got %+v", second.Diff)
	}
	if second.Response.Body != "" {
		t.Errorf("identical body should be cleared, got %q", second.Response.Body)
	}
	if len(second.Response.Headers) == 0 {
		t.Error("headers must be kept on a body-identical diff")
	}
}

func TestEditRequestEmptyBodyClearsAndOversizedBodyRejected(t *testing.T) {
	t.Run("empty string body clears original body", func(t *testing.T) {
		replay.ResetDefaultSession("")
		httputil.GlobalResponseCache().Clear("clear-body-sess")
		t.Cleanup(func() {
			replay.ResetDefaultSession("")
			httputil.GlobalResponseCache().Clear("clear-body-sess")
		})

		origRaw := "POST /submit HTTP/1.1\r\nHost: example.com\r\nContent-Length: 13\r\n\r\noriginal body"
		getReq := testutil.GetRequestFullResponse("req-post", "resp")
		getReq["request"].(map[string]any)["raw"] = base64.StdEncoding.EncodeToString([]byte(origRaw))

		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			RegisterEditRequestTool(s, c)
		})
		env.Mock.On("GetRequest", getReq)
		env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse("clear-body-sess", "e1"))
		env.Mock.On("UpdateReplayEntryDraft", testutil.UpdateReplayEntryDraftResponse("e1"))
		env.Mock.On("StartReplayTask", testutil.StartReplayTaskResponse())
		env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse("clear-body-sess", "e2"))
		env.Mock.On("GetReplayEntry", testutil.GetReplayEntryResponse("e2", "r2", 200, "ok"))

		result := env.CallTool(t, "caido_edit_request", map[string]any{
			"requestId": "req-post",
			"sessionId": "clear-body-sess",
			"body":      "",
		})
		if result.IsError {
			t.Fatalf("unexpected error: %v", result.Content)
		}
		input, _ := env.Mock.LastVariables("UpdateReplayEntryDraft")["input"].(map[string]any)
		httpIn, _ := input["http"].(map[string]any)
		b64, _ := httpIn["raw"].(string)
		sent, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			t.Fatalf("decode draft raw: %v", err)
		}
		if strings.Contains(string(sent), "original body") {
			t.Errorf("empty body should have cleared original body, got %q", string(sent))
		}
		if strings.Contains(string(sent), "Content-Length") {
			t.Errorf("empty body should strip Content-Length, got %q", string(sent))
		}
	})

	t.Run("oversized body rejected without fetching request", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			RegisterEditRequestTool(s, c)
		})
		result := env.CallTool(t, "caido_edit_request", map[string]any{
			"requestId": "req-src",
			"body":      strings.Repeat("x", maxRawRequestBytes+1),
		})
		if !result.IsError {
			t.Fatal("expected error for oversized body")
		}
		if env.Mock.Calls("GetRequest") != 0 {
			t.Fatal("must reject oversized body before fetching source request")
		}
	})

	t.Run("populates response fingerprint and persists Set-Cookie", func(t *testing.T) {
		const sid = "edit-fp-sess"
		httputil.GlobalResponseCache().Clear(sid)
		replay.DefaultCookieStore().Clear(sid)
		t.Cleanup(func() {
			httputil.GlobalResponseCache().Clear(sid)
			replay.DefaultCookieStore().Clear(sid)
		})

		rawResp := base64.StdEncoding.EncodeToString([]byte(
			"HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nSet-Cookie: edit_sid=xyz; Path=/\r\n\r\n<title>Edited</title>hello world",
		))
		entryResp := testutil.GetReplayEntryResponse("e2", "r2", 200, "")
		entryResp["replayEntry"].(map[string]any)["request"].(map[string]any)["response"].(map[string]any)["raw"] = rawResp

		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			RegisterEditRequestTool(s, c)
		})
		env.Mock.On("GetRequest", testutil.GetRequestFullResponse("req-src", "orig"))
		env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse(sid, "e1"))
		env.Mock.On("UpdateReplayEntryDraft", testutil.UpdateReplayEntryDraftResponse("e1"))
		env.Mock.On("StartReplayTask", testutil.StartReplayTaskResponse())
		env.Mock.On("GetReplaySession", testutil.GetReplaySessionResponse(sid, "e2"))
		env.Mock.On("GetReplayEntry", entryResp)

		result := env.CallTool(t, "caido_edit_request", map[string]any{
			"requestId": "req-src",
			"sessionId": sid,
		})
		if result.IsError {
			t.Fatalf("unexpected error: %v", result.Content)
		}
		out := testutil.UnmarshalToolResult[SendRequestOutput](t, result)
		if out.Response == nil || out.Response.Fingerprint == nil {
			t.Fatalf("expected fingerprint, got %+v", out.Response)
		}
		fp := out.Response.Fingerprint
		if fp.Title != "Edited" {
			t.Errorf("title = %q, want Edited", fp.Title)
		}
		if len(fp.SetCookies) != 1 || fp.SetCookies[0] != "edit_sid" {
			t.Errorf("setCookies = %v, want [edit_sid]", fp.SetCookies)
		}
		u, _ := url.Parse("https://example.com/")
		if got := replay.DefaultCookieStore().Cookies(sid, u); len(got) != 1 || got[0].Name != "edit_sid" {
			t.Errorf("expected Set-Cookie persisted to session jar, got %+v", got)
		}
	})
}
