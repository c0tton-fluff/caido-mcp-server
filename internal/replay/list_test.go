package replay

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestExplainUnsupportedKind(t *testing.T) {
	if ExplainUnsupportedKind(nil, "replay session", "1") != nil {
		t.Fatal("nil must stay nil")
	}
	other := errors.New("boom")
	if got := ExplainUnsupportedKind(other, "replay session", "1"); got != other {
		t.Fatalf("unrelated error must pass through unchanged, got %v", got)
	}
	sdk := errors.New(`unexpected concrete type for GetReplaySessionReplaySession: "ReplaySessionHttpPipeline"`)
	got := ExplainUnsupportedKind(sdk, "replay session", "42")
	if !errors.Is(got, sdk) {
		t.Fatal("explained error must wrap the original")
	}
	if msg := got.Error(); !strings.Contains(msg, "replay session 42") ||
		!strings.Contains(msg, "caido_list_replay_sessions") {
		t.Fatalf("unhelpful message: %s", msg)
	}
}

func TestListPaginationStopsOnEmptyOrStuckCursor(t *testing.T) {
	t.Run("ListSessions stops on empty cursor", func(t *testing.T) {
		client, mock, _ := newRecordingEnv(t)
		mock.On("ListReplaySessionsTolerant", map[string]any{
			"replaySessions": map[string]any{
				"edges": []map[string]any{
					{"node": map[string]any{"__typename": "ReplaySessionHttp", "id": "s1", "name": "a"}},
				},
				"pageInfo": map[string]any{"hasNextPage": true, "endCursor": ""},
			},
		})
		got, err := ListSessions(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("want 1 session, got %d", len(got))
		}
	})

	t.Run("ListSessions stops on non-advancing cursor", func(t *testing.T) {
		client, mock, _ := newRecordingEnv(t)
		page := map[string]any{
			"replaySessions": map[string]any{
				"edges": []map[string]any{
					{"node": map[string]any{"__typename": "ReplaySessionHttp", "id": "s1", "name": "a"}},
				},
				"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "same"},
			},
		}
		mock.On("ListReplaySessionsTolerant", page)
		mock.On("ListReplaySessionsTolerant", page)
		got, err := ListSessions(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("want 2 sessions across 2 pages before stopping, got %d", len(got))
		}
	})

	t.Run("ListCollections stops on empty cursor", func(t *testing.T) {
		client, mock, _ := newRecordingEnv(t)
		mock.On("ListReplaySessionCollectionsTolerant", map[string]any{
			"replaySessionCollections": map[string]any{
				"edges": []map[string]any{
					{"node": map[string]any{"id": "c1", "name": "main"}},
				},
				"pageInfo": map[string]any{"hasNextPage": true, "endCursor": ""},
			},
		})
		got, err := ListCollections(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("want 1 collection, got %d", len(got))
		}
	})

	t.Run("ListCollections stops on non-advancing cursor", func(t *testing.T) {
		client, mock, _ := newRecordingEnv(t)
		page := map[string]any{
			"replaySessionCollections": map[string]any{
				"edges": []map[string]any{
					{"node": map[string]any{"id": "c1", "name": "main"}},
				},
				"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "stuck"},
			},
		}
		mock.On("ListReplaySessionCollectionsTolerant", page)
		mock.On("ListReplaySessionCollectionsTolerant", page)
		got, err := ListCollections(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("want 2 collections across 2 pages before stopping, got %d", len(got))
		}
	})
}
