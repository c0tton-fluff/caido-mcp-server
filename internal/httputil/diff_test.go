package httputil

import (
	"testing"
)

func TestResponseCacheFirstCall(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}
	digest := ResponseDigest{StatusCode: 200, BodyHash: 123, BodySize: 100}

	result := cache.GetAndSet("sess-1", digest)
	if result != nil {
		t.Fatal("expected nil on first call")
	}
}

func TestResponseCacheIdentical(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}
	digest := ResponseDigest{StatusCode: 200, BodyHash: 123, BodySize: 100}

	cache.GetAndSet("sess-1", digest)
	result := cache.GetAndSet("sess-1", digest)
	if result == nil {
		t.Fatal("expected diff result")
		return
	}
	if !result.Same {
		t.Fatal("expected same=true")
	}
}

func TestResponseCacheStatusChange(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}

	cache.GetAndSet("sess-1", ResponseDigest{StatusCode: 200, BodyHash: 111, BodySize: 100})
	result := cache.GetAndSet("sess-1", ResponseDigest{StatusCode: 403, BodyHash: 222, BodySize: 50})
	if result == nil {
		t.Fatal("expected diff result")
		return
	}
	if result.Same {
		t.Fatal("expected same=false")
	}
	if result.StatusChange != "200 -> 403" {
		t.Fatalf("want '200 -> 403', got %q", result.StatusChange)
	}
	if result.SizeChange != "-50 bytes" {
		t.Fatalf("want '-50 bytes', got %q", result.SizeChange)
	}
}

func TestResponseCacheBodySizeChangeSameHash(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}

	cache.GetAndSet("sess-1", ResponseDigest{StatusCode: 200, BodyHash: 999, BodySize: 100})
	// Equal BodyHash + StatusCode but a larger BodySize: the responses share
	// the first bodyLimit bytes yet differ in total size, so they are NOT
	// identical.
	result := cache.GetAndSet("sess-1", ResponseDigest{StatusCode: 200, BodyHash: 999, BodySize: 250})
	if result == nil {
		t.Fatal("expected diff result")
		return
	}
	if result.Same {
		t.Fatal("expected same=false when body size differs despite equal hash")
	}
	if result.SizeChange != "+150 bytes" {
		t.Fatalf("want '+150 bytes', got %q", result.SizeChange)
	}
}

func TestResponseCacheSeparateSessions(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}
	d1 := ResponseDigest{StatusCode: 200, BodyHash: 111, BodySize: 100}
	d2 := ResponseDigest{StatusCode: 301, BodyHash: 222, BodySize: 50}

	cache.GetAndSet("sess-1", d1)
	result := cache.GetAndSet("sess-2", d2)
	if result != nil {
		t.Fatal("expected nil for new session")
	}
}

func TestHashBody(t *testing.T) {
	h1 := HashBody([]byte("hello"))
	h2 := HashBody([]byte("hello"))
	h3 := HashBody([]byte("world"))

	if h1 != h2 {
		t.Fatal("same input should produce same hash")
	}
	if h1 == h3 {
		t.Fatal("different input should produce different hash")
	}
}

func TestResponseCacheClear(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}
	digest := ResponseDigest{StatusCode: 200, BodyHash: 123, BodySize: 100}

	cache.GetAndSet("sess-1", digest)
	cache.Clear("sess-1")
	result := cache.GetAndSet("sess-1", digest)
	if result != nil {
		t.Fatal("expected nil after clear")
	}
}

func TestResponseCache_Copy(t *testing.T) {
	c := &ResponseCache{entries: make(map[string]ResponseDigest)}
	d := ResponseDigest{StatusCode: 200, BodyHash: 7, BodySize: 3}
	c.GetAndSet("old", d)
	c.Copy("old", "new")
	if got := c.GetAndSet("new", d); got == nil || !got.Same {
		t.Fatalf("copied baseline should diff as same, got %+v", got)
	}
	c.Copy("missing", "other")
	if got := c.GetAndSet("other", d); got != nil {
		t.Fatalf("copy from an unknown session must be a no-op, got %+v", got)
	}
}

func TestResponseCacheClearAll(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}
	d := ResponseDigest{StatusCode: 200, BodyHash: 123, BodySize: 10}

	cache.GetAndSet("sess-1", d)
	cache.GetAndSet("sess-2", d)
	cache.ClearAll()

	if got := cache.GetAndSet("sess-1", d); got != nil {
		t.Fatalf("sess-1: expected nil after ClearAll, got %+v", got)
	}
	if got := cache.GetAndSet("sess-2", d); got != nil {
		t.Fatalf("sess-2: expected nil after ClearAll, got %+v", got)
	}
}

func TestResponseCacheSameStatusAndSizeDifferentBody(t *testing.T) {
	cache := &ResponseCache{entries: make(map[string]ResponseDigest)}

	cache.GetAndSet("sess-1", ResponseDigest{StatusCode: 200, BodyHash: HashBody([]byte("aaaa")), BodySize: 4})
	got := cache.GetAndSet("sess-1", ResponseDigest{StatusCode: 200, BodyHash: HashBody([]byte("bbbb")), BodySize: 4})
	if got == nil {
		t.Fatal("expected diff result")
	}
	if got.Same {
		t.Fatal("expected same=false when body hash differs")
	}
	if got.StatusChange != "" || got.SizeChange != "" {
		t.Errorf("unexpected status/size change: %+v", got)
	}
	wantSummary := "changed: body content differs (same status and size)"
	if got.Summary != wantSummary {
		t.Fatalf("Summary = %q, want %q", got.Summary, wantSummary)
	}
}
