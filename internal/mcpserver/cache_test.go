package mcpserver

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

// docFetch returns a fetch function that parses md, returns a new document and
// counts its calls.
func docFetch(calls *int, md string) func(context.Context) (*markdown.Doc, error) {
	return func(context.Context) (*markdown.Doc, error) {
		*calls++
		return markdown.Parse("doc", md), nil
	}
}

func TestCacheStatusString(t *testing.T) {
	tests := []struct {
		status CacheStatus
		want   string
	}{
		{CacheFresh, "fresh"},
		{CacheHit, "hit"},
		{CacheRefetched, "refetched"},
		{CacheChanged, "changed"},
	}
	for _, tt := range tests {
		if got := tt.status.String(); got != tt.want {
			t.Errorf("CacheStatus(%d).String() = %q, want %q", tt.status, got, tt.want)
		}
	}
}

func TestDocCacheHitAvoidsRefetch(t *testing.T) {
	c := newDocCache(4, 1<<20, time.Minute)
	calls := 0
	fetch := docFetch(&calls, "hello")

	first, status, err := c.GetOrFetch(context.Background(), "a", fetch)
	if err != nil {
		t.Fatalf("first GetOrFetch: %v", err)
	}
	if status != CacheFresh {
		t.Errorf("first status = %d, want CacheFresh", status)
	}

	second, status, err := c.GetOrFetch(context.Background(), "a", fetch)
	if err != nil {
		t.Fatalf("second GetOrFetch: %v", err)
	}
	if status != CacheHit {
		t.Errorf("second status = %d, want CacheHit", status)
	}
	if calls != 1 {
		t.Errorf("fetch called %d times, want 1", calls)
	}
	if first != second {
		t.Errorf("second GetOrFetch returned a different document")
	}
}

func TestDocCacheRefetchesExpiredAndReportsChange(t *testing.T) {
	c := newDocCache(4, 1<<20, 10*time.Millisecond)
	calls := 0
	fetchV1 := docFetch(&calls, "v1")
	fetchV2 := docFetch(&calls, "v2")

	first, status, err := c.GetOrFetch(context.Background(), "a", fetchV1)
	if err != nil {
		t.Fatalf("first GetOrFetch: %v", err)
	}
	if status != CacheFresh {
		t.Errorf("first status = %d, want CacheFresh", status)
	}
	if first.Markdown != "v1" {
		t.Errorf("first Markdown = %q, want %q", first.Markdown, "v1")
	}

	time.Sleep(20 * time.Millisecond)
	second, status, err := c.GetOrFetch(context.Background(), "a", fetchV2)
	if err != nil {
		t.Fatalf("second GetOrFetch: %v", err)
	}
	if status != CacheChanged {
		t.Errorf("second status = %d, want CacheChanged", status)
	}
	if second.Markdown != "v2" {
		t.Errorf("second Markdown = %q, want %q", second.Markdown, "v2")
	}
	if c.bytes != len("v2") {
		t.Errorf("bytes after refetch = %d, want %d", c.bytes, len("v2"))
	}

	time.Sleep(20 * time.Millisecond)
	third, status, err := c.GetOrFetch(context.Background(), "a", fetchV2)
	if err != nil {
		t.Fatalf("third GetOrFetch: %v", err)
	}
	if status != CacheRefetched {
		t.Errorf("third status = %d, want CacheRefetched", status)
	}
	if third.Markdown != "v2" {
		t.Errorf("third Markdown = %q, want %q", third.Markdown, "v2")
	}
	if calls != 3 {
		t.Errorf("fetch called %d times, want 3", calls)
	}
	if c.bytes != len("v2") {
		t.Errorf("bytes after second refetch = %d, want %d", c.bytes, len("v2"))
	}
}

func TestDocCacheEvictsLeastRecentlyUsed(t *testing.T) {
	c := newDocCache(2, 1<<20, time.Minute)
	calls := 0
	fetchA := docFetch(&calls, "# a")
	fetchB := docFetch(&calls, "# b")
	fetchC := docFetch(&calls, "# c")

	docA, _, err := c.GetOrFetch(context.Background(), "a", fetchA)
	if err != nil {
		t.Fatalf("fetch a: %v", err)
	}
	if _, _, err := c.GetOrFetch(context.Background(), "b", fetchB); err != nil {
		t.Fatalf("fetch b: %v", err)
	}

	hit, status, err := c.GetOrFetch(context.Background(), "a", fetchA)
	if err != nil {
		t.Fatalf("read a: %v", err)
	}
	if status != CacheHit {
		t.Errorf("read a status = %d, want CacheHit", status)
	}
	if hit != docA {
		t.Errorf("read a returned a different document")
	}

	if _, _, err := c.GetOrFetch(context.Background(), "c", fetchC); err != nil {
		t.Fatalf("fetch c: %v", err)
	}
	if _, ok := c.entries["b"]; ok {
		t.Errorf("b is still cached after inserting c")
	}
	if want := len("# a") + len("# c"); c.bytes != want {
		t.Errorf("bytes after eviction = %d, want %d", c.bytes, want)
	}

	if _, status, err := c.GetOrFetch(context.Background(), "b", fetchB); err != nil {
		t.Fatalf("read evicted b: %v", err)
	} else if status != CacheRefetched {
		t.Errorf("read evicted b status = %d, want CacheRefetched", status)
	}
}

func TestDocCacheSingleFlight(t *testing.T) {
	c := newDocCache(4, 1<<20, time.Minute)
	const callers = 10
	doc := markdown.Parse("doc", "shared")

	var entered sync.WaitGroup
	entered.Add(callers)
	var calls atomic.Int32
	fetch := func(context.Context) (*markdown.Doc, error) {
		calls.Add(1)
		entered.Wait()
		return doc, nil
	}

	var wg sync.WaitGroup
	wg.Add(callers)
	docs := make([]*markdown.Doc, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		go func(i int) {
			defer wg.Done()
			entered.Done()
			docs[i], _, errs[i] = c.GetOrFetch(context.Background(), "key", fetch)
		}(i)
	}
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Errorf("fetch called %d times, want 1", got)
	}
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Errorf("caller %d: %v", i, errs[i])
		}
		if docs[i] != doc {
			t.Errorf("caller %d got a different document", i)
		}
	}
}

func TestDocCacheSkipsOversizedDocumentWithoutEvicting(t *testing.T) {
	c := newDocCache(2, 10, time.Minute)
	calls := 0
	fetchA := docFetch(&calls, "# a")
	fetchBig := docFetch(&calls, "# big\n\ntext") // 11 bytes, over maxBytes

	docA, status, err := c.GetOrFetch(context.Background(), "a", fetchA)
	if err != nil {
		t.Fatalf("fetch a: %v", err)
	}
	if status != CacheFresh {
		t.Errorf("fetch a status = %d, want CacheFresh", status)
	}

	big, status, err := c.GetOrFetch(context.Background(), "big", fetchBig)
	if err != nil {
		t.Fatalf("fetch big: %v", err)
	}
	if status != CacheFresh {
		t.Errorf("fetch big status = %d, want CacheFresh", status)
	}
	if big.Markdown != "# big\n\ntext" {
		t.Errorf("fetch big returned %q", big.Markdown)
	}
	if _, ok := c.entries["big"]; ok {
		t.Errorf("oversized document is cached")
	}
	if c.bytes != docA.Length() {
		t.Errorf("bytes after oversized fetch = %d, want %d", c.bytes, docA.Length())
	}

	hit, status, err := c.GetOrFetch(context.Background(), "a", fetchA)
	if err != nil {
		t.Fatalf("read a: %v", err)
	}
	if status != CacheHit {
		t.Errorf("read a status = %d, want CacheHit", status)
	}
	if hit != docA {
		t.Errorf("read a returned a different document")
	}
	if calls != 2 {
		t.Errorf("fetch called %d times, want 2", calls)
	}
}

func TestNormalizeCacheKey(t *testing.T) {
	tests := []struct{ in, want string }{
		{"HTTPS://Example.com:443/Path#frag", "https://example.com:443/Path"},
		{"https://a.example/x", "https://a.example/x"},
	}
	for _, tt := range tests {
		if got := normalizeCacheKey(tt.in); got != tt.want {
			t.Errorf("normalizeCacheKey(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
