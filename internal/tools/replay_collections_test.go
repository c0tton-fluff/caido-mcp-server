package tools_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/replay"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// listReplaySessionsResponse builds the GraphQL data object for ListReplaySessions.
// Top-level field is "replaySessions" (a connection of edges->node).
func listReplaySessionsResponse(sessions ...map[string]any) map[string]any {
	return listReplaySessionsPage("", sessions...)
}

// listReplaySessionsPage is listReplaySessionsResponse with a next-page
// cursor; an empty next marks the last page.
func listReplaySessionsPage(next string, sessions ...map[string]any) map[string]any {
	edges := make([]map[string]any, len(sessions))
	for i, s := range sessions {
		edges[i] = map[string]any{"node": s}
	}
	var cursor any
	if next != "" {
		cursor = next
	}
	return map[string]any{
		"replaySessions": map[string]any{
			"edges":    edges,
			"pageInfo": map[string]any{"hasNextPage": next != "", "endCursor": cursor},
			"count":    map[string]any{"value": len(sessions)},
		},
	}
}

// listReplayCollectionsResponse builds the GraphQL data object for
// ListReplaySessionCollections. Top-level field is "replaySessionCollections".
func listReplayCollectionsResponse(collections ...map[string]any) map[string]any {
	edges := make([]map[string]any, len(collections))
	for i, c := range collections {
		edges[i] = map[string]any{"node": c}
	}
	return map[string]any{
		"replaySessionCollections": map[string]any{
			"edges":    edges,
			"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
			"count":    map[string]any{"value": len(collections)},
		},
	}
}

func TestListReplaySessions(t *testing.T) {
	tests := []struct {
		name      string
		mock      map[string]any
		nextPages []map[string]any // served after mock, in order
		wantNames []string
		wantKinds []string // checked when set
		wantErr   bool
	}{
		{
			name: "lists sessions with and without active entry",
			mock: listReplaySessionsResponse(
				map[string]any{
					"__typename": "ReplaySessionHttp",
					"id":         "sess-1",
					"name":       "auth",
					"activeEntry": map[string]any{
						"__typename": "ReplayEntryHttp",
						"id":         "entry-9",
					},
					"collection": map[string]any{"id": "col-1", "name": "main"},
				},
				map[string]any{
					"__typename":  "ReplaySessionHttp",
					"id":          "sess-2",
					"name":        "api",
					"activeEntry": nil,
					"collection":  map[string]any{"id": "col-1", "name": "main"},
				},
			),
			wantNames: []string{"auth", "api"},
			wantKinds: []string{"http", "http"},
		},
		{
			// Regression: Caido 0.58+ Pipeline sessions made the sdk-go
			// decoder fail the whole list with "unexpected concrete type".
			name: "pipeline session lists instead of failing",
			mock: listReplaySessionsResponse(
				map[string]any{
					"__typename":  "ReplaySessionHttp",
					"id":          "sess-1",
					"name":        "auth",
					"activeEntry": map[string]any{"id": "entry-9"},
					"collection":  map[string]any{"id": "col-1", "name": "main"},
				},
				map[string]any{
					"__typename": "ReplaySessionHttpPipeline",
					"id":         "sess-2",
					"name":       "race",
				},
			),
			wantNames: []string{"auth", "race"},
			wantKinds: []string{"http", "pipeline"},
		},
		{
			name: "follows pagination",
			mock: listReplaySessionsPage("cursor-1", map[string]any{
				"__typename":  "ReplaySessionHttp",
				"id":          "sess-1",
				"name":        "auth",
				"activeEntry": map[string]any{"id": "entry-9"},
				"collection":  map[string]any{"id": "col-1", "name": "main"},
			}),
			nextPages: []map[string]any{listReplaySessionsResponse(map[string]any{
				"__typename": "ReplaySessionWs",
				"id":         "sess-2",
				"name":       "socket",
				"collection": map[string]any{"id": "col-1", "name": "main"},
			})},
			wantNames: []string{"auth", "socket"},
			wantKinds: []string{"http", "ws"},
		},
		{
			name:      "empty list",
			mock:      listReplaySessionsResponse(),
			wantNames: []string{},
		},
		{
			name:    "graphql error surfaces as tool error",
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterListReplaySessionsTool(s, c)
			})
			env.Mock.ValidateAgainstSchema()
			if tt.mock != nil {
				env.Mock.On("ListReplaySessionsTolerant", tt.mock)
				for _, page := range tt.nextPages {
					env.Mock.On("ListReplaySessionsTolerant", page)
				}
			}

			result := env.CallTool(t, "caido_list_replay_sessions", map[string]any{})

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.ListReplaySessionsOutput](t, result)
			if len(out.Sessions) != len(tt.wantNames) {
				t.Fatalf("want %d sessions, got %d", len(tt.wantNames), len(out.Sessions))
			}
			for i, want := range tt.wantNames {
				if out.Sessions[i].Name != want {
					t.Errorf("session %d: want name %q, got %q", i, want, out.Sessions[i].Name)
				}
			}
			for i, want := range tt.wantKinds {
				if out.Sessions[i].Kind != want {
					t.Errorf("session %d: want kind %q, got %q", i, want, out.Sessions[i].Kind)
				}
			}
			if len(tt.nextPages) > 0 {
				if got := env.Mock.LastVariables("ListReplaySessionsTolerant")["after"]; got != "cursor-1" {
					t.Errorf("want second page requested after cursor-1, got %v", got)
				}
			}
			if len(out.Sessions) > 0 {
				if out.Sessions[0].ActiveEntryID == nil || *out.Sessions[0].ActiveEntryID != "entry-9" {
					t.Errorf("want activeEntryId entry-9 on first session, got %v", out.Sessions[0].ActiveEntryID)
				}
				if out.Sessions[1].ActiveEntryID != nil {
					t.Errorf("want nil activeEntryId on second session, got %v", *out.Sessions[1].ActiveEntryID)
				}
				if out.Sessions[0].CollectionID != "col-1" || out.Sessions[0].CollectionName != "main" {
					t.Errorf("want collection col-1/main on first session, got %q/%q",
						out.Sessions[0].CollectionID, out.Sessions[0].CollectionName)
				}
			}
		})
	}
}

func TestListReplayCollections(t *testing.T) {
	tests := []struct {
		name    string
		mock    map[string]any
		wantIDs []string
		wantErr bool
	}{
		{
			name: "lists collections",
			mock: listReplayCollectionsResponse(
				map[string]any{"id": "col-1", "name": "main"},
				map[string]any{"id": "col-2", "name": "scratch"},
			),
			wantIDs: []string{"col-1", "col-2"},
		},
		{
			name:    "empty list",
			mock:    listReplayCollectionsResponse(),
			wantIDs: []string{},
		},
		{
			name:    "graphql error surfaces as tool error",
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterListReplayCollectionsTool(s, c)
			})
			env.Mock.ValidateAgainstSchema()
			if tt.mock != nil {
				env.Mock.On("ListReplaySessionCollectionsTolerant", tt.mock)
			}

			result := env.CallTool(t, "caido_list_replay_collections", map[string]any{})

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.ListReplayCollectionsOutput](t, result)
			if len(out.Collections) != len(tt.wantIDs) {
				t.Fatalf("want %d collections, got %d", len(tt.wantIDs), len(out.Collections))
			}
			for i, want := range tt.wantIDs {
				if out.Collections[i].ID != want {
					t.Errorf("collection %d: want id %q, got %q", i, want, out.Collections[i].ID)
				}
			}
		})
	}
}

func TestCreateReplayCollection(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]any
		mock     map[string]any
		wantID   string
		wantName string
		wantErr  bool
	}{
		{
			name: "creates collection",
			args: map[string]any{"name": "fuzzing"},
			mock: map[string]any{
				"createReplaySessionCollection": map[string]any{
					"collection": map[string]any{"id": "col-new", "name": "fuzzing"},
				},
			},
			wantID:   "col-new",
			wantName: "fuzzing",
		},
		{
			name: "nil collection in payload errors",
			args: map[string]any{"name": "fuzzing"},
			mock: map[string]any{
				"createReplaySessionCollection": map[string]any{"collection": nil},
			},
			wantErr: true,
		},
		{
			name:    "graphql error surfaces as tool error",
			args:    map[string]any{"name": "fuzzing"},
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterCreateReplayCollectionTool(s, c)
			})
			if tt.mock != nil {
				env.Mock.On("CreateReplaySessionCollection", tt.mock)
			}

			result := env.CallTool(t, "caido_create_replay_collection", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.CreateReplayCollectionOutput](t, result)
			if out.ID != tt.wantID {
				t.Errorf("want id %q, got %q", tt.wantID, out.ID)
			}
			if out.Name != tt.wantName {
				t.Errorf("want name %q, got %q", tt.wantName, out.Name)
			}
		})
	}
}

func TestRenameReplayCollection(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]any
		mock     map[string]any
		wantID   string
		wantName string
		wantErr  bool
	}{
		{
			name: "renames collection",
			args: map[string]any{"id": "col-1", "name": "renamed"},
			mock: map[string]any{
				"renameReplaySessionCollection": map[string]any{
					"collection": map[string]any{"id": "col-1", "name": "renamed"},
				},
			},
			wantID:   "col-1",
			wantName: "renamed",
		},
		{
			name: "nil collection in payload errors",
			args: map[string]any{"id": "col-1", "name": "renamed"},
			mock: map[string]any{
				"renameReplaySessionCollection": map[string]any{"collection": nil},
			},
			wantErr: true,
		},
		{
			name:    "graphql error surfaces as tool error",
			args:    map[string]any{"id": "col-1", "name": "renamed"},
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterRenameReplayCollectionTool(s, c)
			})
			if tt.mock != nil {
				env.Mock.On("RenameReplaySessionCollection", tt.mock)
			}

			result := env.CallTool(t, "caido_rename_replay_collection", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.RenameReplayCollectionOutput](t, result)
			if out.ID != tt.wantID {
				t.Errorf("want id %q, got %q", tt.wantID, out.ID)
			}
			if out.Name != tt.wantName {
				t.Errorf("want name %q, got %q", tt.wantName, out.Name)
			}
		})
	}
}

func TestDeleteReplayCollection(t *testing.T) {
	tests := []struct {
		name        string
		args        map[string]any
		mock        map[string]any
		wantSuccess bool
		wantErr     bool
	}{
		{
			name: "deletes collection",
			args: map[string]any{"id": "col-1"},
			mock: map[string]any{
				"deleteReplaySessionCollection": map[string]any{"deletedId": "col-1"},
			},
			wantSuccess: true,
		},
		{
			name:    "graphql error surfaces as tool error",
			args:    map[string]any{"id": "col-1"},
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterDeleteReplayCollectionTool(s, c)
			})
			if tt.mock != nil {
				env.Mock.On("DeleteReplaySessionCollection", tt.mock)
			}

			result := env.CallTool(t, "caido_delete_replay_collection", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.DeleteReplayCollectionOutput](t, result)
			if out.Success != tt.wantSuccess {
				t.Errorf("want success %v, got %v", tt.wantSuccess, out.Success)
			}
		})
	}
}

func TestMoveReplaySession(t *testing.T) {
	tests := []struct {
		name             string
		args             map[string]any
		mock             map[string]any
		wantID           string
		wantCollectionID string
		wantErr          bool
	}{
		{
			name: "moves session to collection",
			args: map[string]any{"sessionId": "sess-1", "collectionId": "col-2"},
			mock: map[string]any{
				"moveReplaySession": map[string]any{
					"session": map[string]any{
						"__typename": "ReplaySessionHttp",
						"id":         "sess-1",
						"name":       "auth",
						"collection": map[string]any{"id": "col-2", "name": "scratch"},
					},
				},
			},
			wantID:           "sess-1",
			wantCollectionID: "col-2",
		},
		{
			// sdk-go's decoder rejected this kind; live 0.59.0 regression.
			name: "moves a pipeline session",
			args: map[string]any{"sessionId": "pipe-1", "collectionId": "col-2"},
			mock: map[string]any{
				"moveReplaySession": map[string]any{
					"session": map[string]any{"__typename": "ReplaySessionHttpPipeline", "id": "pipe-1"},
				},
			},
			wantID:           "pipe-1",
			wantCollectionID: "col-2",
		},
		{
			name: "nil session in payload errors",
			args: map[string]any{"sessionId": "sess-1", "collectionId": "col-2"},
			mock: map[string]any{
				"moveReplaySession": map[string]any{"session": nil},
			},
			wantErr: true,
		},
		{
			name:    "graphql error surfaces as tool error",
			args:    map[string]any{"sessionId": "sess-1", "collectionId": "col-2"},
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterMoveReplaySessionTool(s, c)
			})
			if tt.mock != nil {
				env.Mock.On("MoveReplaySession", tt.mock)
			}

			result := env.CallTool(t, "caido_move_replay_session", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.MoveReplaySessionOutput](t, result)
			if out.ID != tt.wantID {
				t.Errorf("want id %q, got %q", tt.wantID, out.ID)
			}
			if out.CollectionID != tt.wantCollectionID {
				t.Errorf("want collectionId %q, got %q", tt.wantCollectionID, out.CollectionID)
			}
		})
	}
}

func TestDeleteReplaySessions(t *testing.T) {
	tests := []struct {
		name           string
		args           map[string]any
		mock           map[string]any
		wantDeletedIDs []string
		wantErr        bool
	}{
		{
			name: "deletes multiple sessions",
			args: map[string]any{"ids": []string{"sess-1", "sess-2"}},
			mock: map[string]any{
				"deleteReplaySessions": map[string]any{
					"deletedIds": []string{"sess-1", "sess-2"},
				},
			},
			wantDeletedIDs: []string{"sess-1", "sess-2"},
		},
		{
			name:    "empty ids rejected by handler validation",
			args:    map[string]any{"ids": []string{}},
			mock:    nil,
			wantErr: true,
		},
		{
			name:    "graphql error surfaces as tool error",
			args:    map[string]any{"ids": []string{"sess-1"}},
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterDeleteReplaySessionsTool(s, c)
			})
			if tt.mock != nil {
				env.Mock.On("DeleteReplaySessions", tt.mock)
			}

			result := env.CallTool(t, "caido_delete_replay_sessions", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.DeleteReplaySessionsOutput](t, result)
			if len(out.DeletedIDs) != len(tt.wantDeletedIDs) {
				t.Fatalf("want %d deleted ids, got %d", len(tt.wantDeletedIDs), len(out.DeletedIDs))
			}
			for i, want := range tt.wantDeletedIDs {
				if out.DeletedIDs[i] != want {
					t.Errorf("deleted id %d: want %q, got %q", i, want, out.DeletedIDs[i])
				}
			}
		})
	}

	t.Run("clears cookie jar, response cache, and default session for deleted IDs only", func(t *testing.T) {
		replay.ResetDefaultSession("sess-del")
		u, _ := url.Parse("https://example.com/")
		store := replay.DefaultCookieStore()
		if err := store.SetCookies("sess-del", u, []*http.Cookie{{Name: "a", Value: "1"}}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetCookies("sess-keep", u, []*http.Cookie{{Name: "b", Value: "2"}}); err != nil {
			t.Fatal(err)
		}
		httputil.GlobalResponseCache().GetAndSet("sess-del", httputil.ResponseDigest{StatusCode: 200, BodyHash: 7, BodySize: 3})
		httputil.GlobalResponseCache().GetAndSet("sess-keep", httputil.ResponseDigest{StatusCode: 200, BodyHash: 9, BodySize: 3})
		t.Cleanup(func() {
			replay.ResetDefaultSession("")
			store.Clear("sess-del")
			store.Clear("sess-keep")
			httputil.GlobalResponseCache().Clear("sess-del")
			httputil.GlobalResponseCache().Clear("sess-keep")
		})

		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterDeleteReplaySessionsTool(s, c)
		})
		env.Mock.On("DeleteReplaySessions", map[string]any{
			"deleteReplaySessions": map[string]any{
				"deletedIds": []string{"sess-del"},
			},
		})

		result := env.CallTool(t, "caido_delete_replay_sessions", map[string]any{
			"ids": []string{"sess-del"},
		})
		if result.IsError {
			t.Fatalf("unexpected error: %v", result.Content)
		}
		if got := replay.CurrentDefaultSession(); got != "" {
			t.Errorf("default session should be cleared when deleted, got %q", got)
		}
		if store.Has("sess-del") {
			t.Error("deleted session cookie jar should be cleared")
		}
		if !store.Has("sess-keep") {
			t.Error("unrelated session cookie jar must remain intact")
		}
		if diff := httputil.GlobalResponseCache().GetAndSet("sess-del", httputil.ResponseDigest{StatusCode: 200, BodyHash: 7, BodySize: 3}); diff != nil {
			t.Errorf("deleted session response cache should be cleared, got diff %+v", diff)
		}
		if diff := httputil.GlobalResponseCache().GetAndSet("sess-keep", httputil.ResponseDigest{StatusCode: 200, BodyHash: 9, BodySize: 3}); diff == nil || !diff.Same {
			t.Errorf("unrelated session response cache should remain intact, got %+v", diff)
		}
	})
}

func TestRenameReplaySession(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]any
		mock     map[string]any
		wantID   string
		wantName string
		wantErr  bool
	}{
		{
			name: "renames session",
			args: map[string]any{"sessionId": "sess-1", "name": "Step 1 - login"},
			mock: map[string]any{
				"renameReplaySession": map[string]any{
					"session": map[string]any{
						"__typename": "ReplaySessionHttp",
						"id":         "sess-1",
						"name":       "Step 1 - login",
					},
				},
			},
			wantID:   "sess-1",
			wantName: "Step 1 - login",
		},
		{
			// sdk-go's decoder rejected this kind; live 0.59.0 regression.
			name: "renames a pipeline session",
			args: map[string]any{"sessionId": "pipe-1", "name": "Race - coupon"},
			mock: map[string]any{
				"renameReplaySession": map[string]any{
					"session": map[string]any{
						"__typename": "ReplaySessionHttpPipeline",
						"id":         "pipe-1",
						"name":       "Race - coupon",
					},
				},
			},
			wantID:   "pipe-1",
			wantName: "Race - coupon",
		},
		{
			name: "nil session in payload errors",
			args: map[string]any{"sessionId": "sess-1", "name": "x"},
			mock: map[string]any{
				"renameReplaySession": map[string]any{"session": nil},
			},
			wantErr: true,
		},
		{
			name:    "graphql error surfaces as tool error",
			args:    map[string]any{"sessionId": "sess-1", "name": "x"},
			mock:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterRenameReplaySessionTool(s, c)
			})
			if tt.mock != nil {
				env.Mock.On("RenameReplaySession", tt.mock)
			}

			result := env.CallTool(t, "caido_rename_replay_session", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.RenameReplaySessionOutput](t, result)
			if out.ID != tt.wantID {
				t.Errorf("want id %q, got %q", tt.wantID, out.ID)
			}
			if out.Name != tt.wantName {
				t.Errorf("want name %q, got %q", tt.wantName, out.Name)
			}
		})
	}
}
