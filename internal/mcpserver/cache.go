package mcpserver

import (
	"container/list"
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

// CacheStatus describes how GetOrFetch served a document.
type CacheStatus int

const (
	CacheFresh     CacheStatus = iota // first fetch of this key
	CacheHit                          // served from an entry within its TTL
	CacheRefetched                    // fetched again; there was no old content to compare, or it is unchanged
	CacheChanged                      // fetched again after expiry and the content differs
)

// String returns the status name used in logs.
func (s CacheStatus) String() string {
	switch s {
	case CacheFresh:
		return "fresh"
	case CacheHit:
		return "hit"
	case CacheRefetched:
		return "refetched"
	case CacheChanged:
		return "changed"
	default:
		return "unknown"
	}
}

// cacheEntry is a cached document and the time it was fetched.
type cacheEntry struct {
	key     string
	doc     *markdown.Doc
	fetched time.Time
}

// docCache keeps parsed documents in memory with a TTL and LRU bounds on
// entries and bytes. Concurrent fetches of one key run once.
type docCache struct {
	mu         sync.Mutex
	order      *list.List // *cacheEntry values, most recently used first
	entries    map[string]*list.Element
	seen       map[string]struct{} // keys fetched during this process, kept after eviction
	bytes      int                 // total Length of the cached documents
	maxEntries int
	maxBytes   int
	ttl        time.Duration
	group      singleflight.Group
}

// newDocCache returns a cache that keeps at most maxEntries documents and
// maxBytes bytes for ttl after each fetch.
func newDocCache(maxEntries, maxBytes int, ttl time.Duration) *docCache {
	return &docCache{
		order:      list.New(),
		entries:    make(map[string]*list.Element),
		seen:       make(map[string]struct{}),
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
	}
}

// cacheResult is what one GetOrFetch call returns from the singleflight group.
type cacheResult struct {
	doc    *markdown.Doc
	status CacheStatus
}

// GetOrFetch returns the cached document for key while it is fresh. Otherwise
// it calls fetch once, caches the result and reports how the document was
// obtained. A failed fetch is not cached and its error is returned unchanged;
// the status is only meaningful when the error is nil.
func (c *docCache) GetOrFetch(ctx context.Context, key string, fetch func(ctx context.Context) (*markdown.Doc, error)) (*markdown.Doc, CacheStatus, error) {
	if doc, ok := c.lookup(key); ok {
		return doc, CacheHit, nil
	}

	v, err, _ := c.group.Do(key, func() (any, error) {
		// A fetch that finished just before this call may already have stored
		// the document.
		if doc, ok := c.lookup(key); ok {
			return cacheResult{doc: doc, status: CacheHit}, nil
		}
		doc, err := fetch(ctx)
		if err != nil {
			return nil, err
		}
		return cacheResult{doc: doc, status: c.store(key, doc)}, nil
	})
	if err != nil {
		return nil, 0, err
	}
	res := v.(cacheResult)
	return res.doc, res.status, nil
}

// lookup returns the document for key while it is within its TTL and moves it
// to the front of the LRU order.
func (c *docCache) lookup(key string) (*markdown.Doc, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	el, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	entry := el.Value.(*cacheEntry)
	if time.Since(entry.fetched) >= c.ttl {
		return nil, false
	}
	c.order.MoveToFront(el)
	return entry.doc, true
}

// store caches doc under key, replacing an expired entry, and reports the
// resulting status. A document larger than maxBytes is returned to the caller
// but not stored and evicts nothing.
func (c *docCache) store(key string, doc *markdown.Doc) CacheStatus {
	c.mu.Lock()
	defer c.mu.Unlock()

	status := CacheRefetched
	old, hadOld := c.entries[key]
	if hadOld {
		if old.Value.(*cacheEntry).doc.Markdown != doc.Markdown {
			status = CacheChanged
		}
	} else if _, ok := c.seen[key]; !ok {
		status = CacheFresh
	}
	c.seen[key] = struct{}{}

	if doc.Length() > c.maxBytes {
		return status
	}
	if hadOld {
		c.remove(old)
	}
	c.entries[key] = c.order.PushFront(&cacheEntry{key: key, doc: doc, fetched: time.Now()})
	c.bytes += doc.Length()

	// Evict the least recently used documents until both limits hold. The
	// entry just added stays even when it alone exceeds maxEntries.
	for len(c.entries) > 1 && (len(c.entries) > c.maxEntries || c.bytes > c.maxBytes) {
		c.remove(c.order.Back())
	}
	return status
}

// remove drops el from the LRU order, the map and the byte count.
func (c *docCache) remove(el *list.Element) {
	entry := c.order.Remove(el).(*cacheEntry)
	delete(c.entries, entry.key)
	c.bytes -= entry.doc.Length()
}

// normalizeCacheKey reduces a URL to the form used as a cache key: a lowercase
// scheme and host with the fragment removed. A URL that fails to parse is
// returned unchanged; an empty path stays empty and the query is kept as
// written.
func normalizeCacheKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	return u.String()
}
