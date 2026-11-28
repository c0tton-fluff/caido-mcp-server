package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	caido "github.com/caido-community/sdk-go"
)

// recordingHandler wraps a testutil.MockHandler, capturing the GraphQL
// operationName and variables of every request so tests can assert which
// operations the SDK actually issued (the base mock only queues responses,
// it does not record calls).
type recordingHandler struct {
	inner *testutil.MockHandler
	mu    sync.Mutex
	ops   []recordedOp
}

type recordedOp struct {
	Name string
	Vars json.RawMessage
}

func (h *recordingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	var req struct {
		OperationName string          `json:"operationName"`
		Variables     json.RawMessage `json:"variables"`
	}
	_ = json.Unmarshal(body, &req)
	h.mu.Lock()
	h.ops = append(h.ops, recordedOp{Name: req.OperationName, Vars: req.Variables})
	h.mu.Unlock()
	// Replay the consumed body to the underlying mock handler.
	r.Body = io.NopCloser(bytes.NewReader(body))
	h.inner.ServeHTTP(w, r)
}

// find returns the first recorded operation with the given name.
func (h *recordingHandler) find(name string) (recordedOp, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, op := range h.ops {
		if op.Name == name {
			return op, true
		}
	}
	return recordedOp{}, false
}

// newRecordingEnv builds a caido.Client whose transport records every
// GraphQL operation and delegates responses to a testutil.MockHandler.
func newRecordingEnv(t *testing.T) (*caido.Client, *testutil.MockHandler, *recordingHandler) {
	t.Helper()
	mock := testutil.NewMockHandler()
	rec := &recordingHandler{inner: mock}
	server := httptest.NewServer(rec)
	t.Cleanup(server.Close)

	client, err := caido.NewClient(caido.Options{
		URL:  server.URL,
		Auth: caido.PATAuth("test-token"),
	})
	if err != nil {
		t.Fatalf("failed to create test client: %v", err)
	}
	return client, mock, rec
}

// deletedIDs decodes the ids variable of a recorded DeleteReplaySessions op.
func deletedIDs(t *testing.T, op recordedOp) []string {
	t.Helper()
	var vars struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(op.Vars, &vars); err != nil {
		t.Fatalf("decode delete vars %q: %v", string(op.Vars), err)
	}
	return vars.IDs
}

// TestSend_FallbackDeletesOrphanedDefaultSession verifies that when the
// cached default (empty) session cannot send and Send falls back to a fresh
// seeded session, the orphaned default session is deleted so it does not
// leak in Caido.
func TestSend_FallbackDeletesOrphanedDefaultSession(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)
	t.Cleanup(func() { ResetDefaultSession("") })

	// sendOnSession: the default session has no active entry -> fallback.
	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("default-empty", ""))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	mock.On("DeleteReplaySessions", map[string]any{
		"deleteReplaySessions": map[string]any{"deletedIds": []string{"default-empty"}},
	})
	mock.On("StartReplayTask", testutil.StartReplayTaskResponse())

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	res, err := Send(
		context.Background(), client, "default-empty",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, true,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.SessionID != "fallback-new" {
		t.Fatalf("want fallback session %q, got %q", "fallback-new", res.SessionID)
	}

	op, ok := rec.find("DeleteReplaySessions")
	if !ok {
		t.Fatal("expected DeleteReplaySessions to be called for the orphaned default session")
	}
	ids := deletedIDs(t, op)
	if len(ids) != 1 || ids[0] != "default-empty" {
		t.Fatalf("want delete ids [default-empty], got %v", ids)
	}
}

// createVars decodes the input variable of a recorded CreateReplaySession op.
func createVars(t *testing.T, op recordedOp) map[string]any {
	t.Helper()
	var vars struct {
		Input map[string]any `json:"input"`
	}
	if err := json.Unmarshal(op.Vars, &vars); err != nil {
		t.Fatalf("decode create vars %q: %v", string(op.Vars), err)
	}
	return vars.Input
}

// renamedTo decodes the name variable of a recorded RenameReplaySession op.
func renamedTo(t *testing.T, op recordedOp) (id, name string) {
	t.Helper()
	var vars struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(op.Vars, &vars); err != nil {
		t.Fatalf("decode rename vars %q: %v", string(op.Vars), err)
	}
	return vars.ID, vars.Name
}

// assertFiledAs checks the replacement session was created in collectionID
// and renamed to name.
func assertFiledAs(t *testing.T, rec *recordingHandler, newID, collectionID, name string) {
	t.Helper()
	op, ok := rec.find("CreateReplaySession")
	if !ok {
		t.Fatal("expected CreateReplaySession")
	}
	if got := createVars(t, op)["collectionId"]; got != collectionID {
		t.Fatalf("want collectionId %q, got %v", collectionID, got)
	}
	op, ok = rec.find("RenameReplaySession")
	if !ok {
		t.Fatalf("expected RenameReplaySession to %q", name)
	}
	if id, got := renamedTo(t, op); id != newID || got != name {
		t.Fatalf("want rename %s -> %q, got %s -> %q", newID, name, id, got)
	}
}

// TestSend_FallbackReplacesEmptyUserSession is the regression for requests
// sent to a session from create_replay_session landing in an unnamed session
// in the default collection: the empty session cannot send, so the
// replacement must inherit its collection and name, and the hollow original
// must be deleted.
func TestSend_FallbackReplacesEmptyUserSession(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)

	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("user-session", ""))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	mock.On("RenameReplaySession", testutil.RenameReplaySessionResponse("fallback-new", "test-session"))
	mock.On("DeleteReplaySessions", map[string]any{
		"deleteReplaySessions": map[string]any{"deletedIds": []string{"user-session"}},
	})
	mock.On("StartReplayTask", testutil.StartReplayTaskResponse())

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	res, err := Send(
		context.Background(), client, "user-session",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.SessionID != "fallback-new" {
		t.Fatalf("want fallback session %q, got %q", "fallback-new", res.SessionID)
	}
	assertFiledAs(t, rec, "fallback-new", "col-1", "test-session")

	op, ok := rec.find("DeleteReplaySessions")
	if !ok {
		t.Fatal("expected the empty user session to be deleted")
	}
	if ids := deletedIDs(t, op); len(ids) != 1 || ids[0] != "user-session" {
		t.Fatalf("want delete ids [user-session], got %v", ids)
	}
}

// TestSend_FallbackKeepsBusyUserSession verifies that a user-supplied
// session with history is never deleted on the fallback path, while the
// replacement still lands in the same collection under the same name.
func TestSend_FallbackKeepsBusyUserSession(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)

	// Session has an entry, but the draft update fails (no mock) -> fallback.
	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("user-session", "entry-1"))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	mock.On("RenameReplaySession", testutil.RenameReplaySessionResponse("fallback-new", "test-session"))
	mock.On("StartReplayTask", testutil.StartReplayTaskResponse())

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	res, err := Send(
		context.Background(), client, "user-session",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.SessionID != "fallback-new" {
		t.Fatalf("want fallback session %q, got %q", "fallback-new", res.SessionID)
	}
	assertFiledAs(t, rec, "fallback-new", "col-1", "test-session")
	if _, ok := rec.find("DeleteReplaySessions"); ok {
		t.Fatal("must not delete a user-supplied session that has entries")
	}
}

// TestSend_MissingUserSessionErrors verifies that a user-supplied session
// ID that does not exist (deleted, mistyped, or replaced by an earlier
// fallback) is reported instead of silently filing the request in a new
// unnamed session in the default collection.
func TestSend_MissingUserSessionErrors(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)

	mock.On("GetReplaySession", map[string]any{"replaySession": nil})

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	_, err := Send(
		context.Background(), client, "gone",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, false,
	)
	if err == nil {
		t.Fatal("want an error for a missing session, got nil")
	}
	if _, ok := rec.find("CreateReplaySession"); ok {
		t.Fatal("must not create a fallback session for a missing user session")
	}
}

// TestSend_FallbackDefaultSessionStaysUnfiled verifies the default-session
// fallback does not rename or refile the replacement.
func TestSend_FallbackDefaultSessionStaysUnfiled(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)
	t.Cleanup(func() { ResetDefaultSession("") })

	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("default-empty", ""))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	mock.On("DeleteReplaySessions", map[string]any{
		"deleteReplaySessions": map[string]any{"deletedIds": []string{"default-empty"}},
	})
	mock.On("StartReplayTask", testutil.StartReplayTaskResponse())

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	if _, err := Send(
		context.Background(), client, "default-empty",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, true,
	); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	op, _ := rec.find("CreateReplaySession")
	if got, ok := createVars(t, op)["collectionId"]; ok && got != nil {
		t.Fatalf("default fallback must not set collectionId, got %v", got)
	}
	if _, ok := rec.find("RenameReplaySession"); ok {
		t.Fatal("default fallback must not rename the session")
	}
}

// TestSendNew_FilesSessionInCollection verifies SendNew creates a seeded
// session in the given collection, titles it, and starts the task.
func TestSendNew_FilesSessionInCollection(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)
	mock.ValidateAgainstSchema()

	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("new-1", "entry-1"))
	mock.On("RenameReplaySession", testutil.RenameReplaySessionResponse("new-1", "IDOR - invoice"))
	mock.On("StartReplayTask", testutil.StartReplayTaskResponse())

	conn := caido.ReplayConnection{Host: "example.com", Port: 443, IsTLS: true}
	res, err := SendNew(
		context.Background(), client,
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn,
		"col-7", "IDOR - invoice",
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.SessionID != "new-1" || res.PreviousEntryID != "" {
		t.Fatalf("unexpected result %+v", res)
	}
	assertFiledAs(t, rec, "new-1", "col-7", "IDOR - invoice")
	if _, ok := rec.find("StartReplayTask"); !ok {
		t.Fatal("expected StartReplayTask")
	}
	if _, ok := rec.find("DeleteReplaySessions"); ok {
		t.Fatal("SendNew must not delete anything")
	}
}

func TestGetOrCreateSession_ReturnsInputID(t *testing.T) {
	ctx := context.Background()
	id, err := GetOrCreateSession(ctx, nil, "user-provided-id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "user-provided-id" {
		t.Fatalf("expected %q, got %q", "user-provided-id", id)
	}
}

func TestResetDefaultSession_UpdatesCache(t *testing.T) {
	ResetDefaultSession("abc")
	t.Cleanup(func() { ResetDefaultSession("") })

	sessionMu.Lock()
	got := defaultSessionID
	sessionMu.Unlock()

	if got != "abc" {
		t.Fatalf("expected cached session %q, got %q", "abc", got)
	}
}

func TestGetOrCreateSession_ReturnsCachedSession(t *testing.T) {
	ResetDefaultSession("abc")
	t.Cleanup(func() { ResetDefaultSession("") })

	ctx := context.Background()
	id, err := GetOrCreateSession(ctx, nil, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "abc" {
		t.Fatalf("expected %q, got %q", "abc", id)
	}
}

func TestConstants(t *testing.T) {
	if pollInitInterval != 50*time.Millisecond {
		t.Fatalf(
			"expected pollInitInterval 50ms, got %v",
			pollInitInterval,
		)
	}
	if pollMaxInterval != 500*time.Millisecond {
		t.Fatalf(
			"expected pollMaxInterval 500ms, got %v",
			pollMaxInterval,
		)
	}
	if PollMaxRetries != 20 {
		t.Fatalf(
			"expected PollMaxRetries 20, got %d", PollMaxRetries,
		)
	}
}

// TestSend_RenameFailureDeletesNewSession verifies that when the replacement
// session is created but cannot be renamed, the half-built session is
// deleted instead of leaking, and the error is still returned.
func TestSend_RenameFailureDeletesNewSession(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)

	// Empty user session with a name -> fallback must rename; no rename mock.
	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("user-session", ""))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	mock.On("DeleteReplaySessions", map[string]any{
		"deleteReplaySessions": map[string]any{"deletedIds": []string{"fallback-new"}},
	})

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	_, err := Send(
		context.Background(), client, "user-session",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, false,
	)
	if err == nil {
		t.Fatal("want an error when rename fails")
	}
	op, ok := rec.find("DeleteReplaySessions")
	if !ok {
		t.Fatal("expected the unrenamed new session to be deleted")
	}
	if ids := deletedIDs(t, op); len(ids) != 1 || ids[0] != "fallback-new" {
		t.Fatalf("want delete ids [fallback-new], got %v", ids)
	}
}

// TestSend_StartFailureKeepsOriginal verifies the original session is not
// deleted when the task cannot be started on the replacement, and that the
// error names the replacement so the caller can find it.
func TestSend_StartFailureKeepsOriginal(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)
	t.Cleanup(func() { ResetDefaultSession("") })

	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("default-empty", ""))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	// No StartReplayTask mock -> the start fails.

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	_, err := Send(
		context.Background(), client, "default-empty",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, true,
	)
	if err == nil {
		t.Fatal("want an error when the task cannot start")
	}
	if !strings.Contains(err.Error(), "fallback session fallback-new") {
		t.Fatalf("error should name the new session, got %q", err)
	}
	if _, ok := rec.find("DeleteReplaySessions"); ok {
		t.Fatal("must not delete the original before the replacement starts")
	}
}

// TestSend_FallbackKeepsBusyDefaultSession verifies a default session with
// history is not deleted on fallback: a concurrent call may still be polling
// it. The cache still moves to the replacement.
func TestSend_FallbackKeepsBusyDefaultSession(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)
	ResetDefaultSession("default-busy")
	t.Cleanup(func() { ResetDefaultSession("") })

	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("default-busy", "entry-1"))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	mock.On("StartReplayTask", testutil.StartReplayTaskResponse())

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	res, err := Send(
		context.Background(), client, "default-busy",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, true,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := rec.find("DeleteReplaySessions"); ok {
		t.Fatal("must not delete a default session that has entries")
	}
	if res.DeletedOriginal {
		t.Fatal("DeletedOriginal must be false for a kept session")
	}
	if id, _ := GetOrCreateSession(context.Background(), client, ""); id != "fallback-new" {
		t.Fatalf("want cached default fallback-new, got %q", id)
	}
}

// TestSend_LostDefaultSwapKeepsWinner verifies that when another call
// already replaced the cached default, this call still returns its own
// session and leaves the winner's cache entry alone.
func TestSend_LostDefaultSwapKeepsWinner(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)
	ResetDefaultSession("winner")
	t.Cleanup(func() { ResetDefaultSession("") })

	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("default-busy", "entry-1"))
	mock.On("CreateReplaySession", testutil.CreateReplaySessionSeededResponse("fallback-new", "entry-9"))
	mock.On("StartReplayTask", testutil.StartReplayTaskResponse())

	conn := caido.ReplayConnection{Host: "example.com", Port: 80}
	res, err := Send(
		context.Background(), client, "default-busy",
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n", conn, true,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.SessionID != "fallback-new" {
		t.Fatalf("want own session fallback-new, got %q", res.SessionID)
	}
	if _, ok := rec.find("DeleteReplaySessions"); ok {
		t.Fatal("must not delete any session")
	}
	sessionMu.Lock()
	got := defaultSessionID
	sessionMu.Unlock()
	if got != "winner" {
		t.Fatalf("winner's cache entry was clobbered: got %q", got)
	}
}

func TestSwapDefaultSession(t *testing.T) {
	t.Cleanup(func() { ResetDefaultSession("") })
	ResetDefaultSession("a")
	if !swapDefaultSession("a", "b") {
		t.Fatal("swap from the current value must succeed")
	}
	if swapDefaultSession("a", "c") {
		t.Fatal("swap from a stale value must lose")
	}
	sessionMu.Lock()
	got := defaultSessionID
	sessionMu.Unlock()
	if got != "b" {
		t.Fatalf("want cache b, got %q", got)
	}
}

func TestCurrentDefaultSessionAndResetIf(t *testing.T) {
	t.Cleanup(func() { ResetDefaultSession("") })
	ResetDefaultSession("")
	if got := CurrentDefaultSession(); got != "" {
		t.Fatalf("want empty default session, got %q", got)
	}
	if ResetDefaultSessionIf("") {
		t.Fatal("ResetDefaultSessionIf empty string must return false")
	}
	if ResetDefaultSessionIf("s1") {
		t.Fatal("ResetDefaultSessionIf must return false when default is empty")
	}

	ResetDefaultSession("s1")
	if got := CurrentDefaultSession(); got != "s1" {
		t.Fatalf("want default session s1, got %q", got)
	}
	if ResetDefaultSessionIf("other") {
		t.Fatal("ResetDefaultSessionIf must not clear a different session")
	}
	if got := CurrentDefaultSession(); got != "s1" {
		t.Fatalf("default session must remain s1, got %q", got)
	}
	if !ResetDefaultSessionIf("s1") {
		t.Fatal("ResetDefaultSessionIf must clear matching session")
	}
	if got := CurrentDefaultSession(); got != "" {
		t.Fatalf("want empty default session after reset, got %q", got)
	}
}

func TestPollForEntry_ReturnsImmediatelyOnEntryError(t *testing.T) {
	client, mock, rec := newRecordingEnv(t)

	mock.On("GetReplaySession", testutil.GetReplaySessionResponse("sess-err", "entry-err"))
	mock.On("GetReplayEntry", map[string]any{
		"replayEntry": map[string]any{
			"__typename": "ReplayEntryHttp",
			"id":         "entry-err",
			"raw":        "",
			"error":      "connection refused",
			"createdAt":  int64(1714900000000),
			"connection": map[string]any{
				"host":  "example.com",
				"port":  443,
				"isTLS": true,
			},
			"settings": map[string]any{"placeholders": []any{}},
			"request":  nil,
		},
	})

	start := time.Now()
	entry, err := PollForEntry(context.Background(), client, "sess-err", "prev-entry")
	if entry != nil {
		t.Fatalf("want nil entry on replay error, got %+v", entry)
	}
	if err == nil || !strings.Contains(err.Error(), "replay error: connection refused") {
		t.Fatalf("want replay error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("PollForEntry took %v; expected immediate return on entry error", elapsed)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	getEntryCalls := 0
	for _, op := range rec.ops {
		if op.Name == "GetReplayEntry" {
			getEntryCalls++
		}
	}
	if getEntryCalls != 1 {
		t.Fatalf("want 1 GetReplayEntry call, got %d", getEntryCalls)
	}
}
