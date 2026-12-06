package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"
	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	cacheMaxEntries = 64
	cacheMaxBytes   = 32 << 20

	defaultMaxChars = 60000
	minMaxChars     = 1000
	maxMaxChars     = 200000

	maxBatchURLs     = 5 // URLs one deepseek_fetch call accepts
	batchConcurrency = 3 // fetches one deepseek_fetch call runs at a time
)

// FetchInput is the input schema of deepseek_fetch.
type FetchInput struct {
	URL      string   `json:"url,omitempty" jsonschema:"Absolute http(s) URL to read (maximum 8192 characters). Give either url or urls."`
	URLs     []string `json:"urls,omitempty" jsonschema:"Up to 5 URLs fetched in one call. The output budget is split equally between them. Give either url or urls."`
	Save     *bool    `json:"save,omitempty" jsonschema:"Also write the full Markdown of each page to a local file and return its path. Use local read or grep tools on that file for the complete text."`
	Offset   *int     `json:"offset,omitempty" jsonschema:"Byte offset to continue from, taken from the previous page's Next line. Default 0. Ignored by mode=outline, mode=passages and mode=summary."`
	MaxBytes *int     `json:"max_bytes,omitempty" jsonschema:"Shrink this call's output budget in bytes (at least 2000). It cannot raise the configured budget (default 18000)."`
	MaxChars *int     `json:"max_chars,omitempty" jsonschema:"Legacy unit of max_bytes: the number is read as bytes (1000-200000)."`
	Mode     string   `json:"mode,omitempty" jsonschema:"content (default), outline, passages or summary. Omitting mode selects passages when question is given."`
	Section  string   `json:"section,omitempty" jsonschema:"Read only this section: a heading such as \"Quick start\" or a path such as \"Guide > Quick start\". Case and spaces are ignored."`
	Question string   `json:"question,omitempty" jsonschema:"What to find in the page. Without mode: return the passages that match it instead of page text. With mode=summary: engine=extract also lists the matching passages; engine=llm answers it in the model digest and shows no Matches block."`
	TopK     *int     `json:"topk,omitempty" jsonschema:"Number of passages to return (1-5). Default 3."`
	Engine   string   `json:"engine,omitempty" jsonschema:"Summary source, for mode=summary only: extract (default, free, instant) or llm (calls the configured summary model, DEEPSEEK_SUMMARY_MODEL: costs tokens and takes a few seconds)."`
}

// fetchMode selects which view of a fetched document deepseek_fetch returns.
type fetchMode int

const (
	modeContent fetchMode = iota
	modeOutline
	modePassages
	modeSummary
)

// fetchOptions holds the validated per-call options of deepseek_fetch.
type fetchOptions struct {
	offset   int
	budget   int
	mode     fetchMode
	engine   string
	section  string
	question string
	topk     int
	urls     []string
	save     bool
}

// batchItem is one URL of a deepseek_fetch call and what its fetch produced.
type batchItem struct {
	url    string
	doc    *markdown.Doc // nil when err is not nil
	status CacheStatus
	err    error
	extra  string // saved-file header line, empty unless save was requested
}

// parseFetchOptions validates the call's options and fills in the defaults.
func parseFetchOptions(in FetchInput, cfg Config) (fetchOptions, error) {
	maxChars := defaultMaxChars
	if in.MaxChars != nil {
		maxChars = *in.MaxChars
	}
	if maxChars < minMaxChars || maxChars > maxMaxChars {
		return fetchOptions{}, fmt.Errorf("max_chars must be between %d and %d", minMaxChars, maxMaxChars)
	}
	budget, err := resolveBudget(cfg.MaxOutputBytes, in.MaxBytes, in.MaxChars)
	if err != nil {
		return fetchOptions{}, err
	}

	offset := 0
	if in.Offset != nil {
		offset = *in.Offset
	}
	if offset < 0 {
		return fetchOptions{}, errors.New("offset must be 0 or greater")
	}

	// An explicit mode wins over the question; a bare question selects
	// passages.
	question := strings.TrimSpace(in.Question)
	mode := modeContent
	switch strings.ToLower(strings.TrimSpace(in.Mode)) {
	case "":
		if question != "" {
			mode = modePassages
		}
	case "content":
		mode = modeContent
	case "outline":
		mode = modeOutline
	case "passages":
		mode = modePassages
	case "summary":
		mode = modeSummary
	default:
		return fetchOptions{}, errors.New("mode must be one of content, outline, passages, summary")
	}
	if mode != modePassages && mode != modeSummary && question != "" {
		return fetchOptions{}, errors.New("question is only used by mode=passages or mode=summary; drop question or use one of those modes")
	}
	if mode == modePassages && question == "" {
		return fetchOptions{}, errors.New("mode=passages requires question")
	}

	// Only mode=summary can use the model; extract is the free default and is
	// accepted whatever the mode.
	engine := strings.ToLower(strings.TrimSpace(in.Engine))
	if engine == "" {
		engine = engineExtract
	}
	if engine != engineExtract && engine != engineLLM {
		return fetchOptions{}, errors.New("engine must be extract or llm")
	}
	if engine != engineExtract && mode != modeSummary {
		return fetchOptions{}, errors.New("engine applies to mode=summary only; drop engine or use mode=summary")
	}

	// topk only matters for passages; other modes ignore it, even a value out
	// of the passages range.
	topk := defaultTopK
	if mode == modePassages {
		if in.TopK != nil {
			topk = *in.TopK
		}
		if topk < 1 || topk > maxTopK {
			return fetchOptions{}, fmt.Errorf("topk must be between 1 and %d", maxTopK)
		}
	}

	return fetchOptions{
		offset:   offset,
		budget:   budget,
		mode:     mode,
		engine:   engine,
		section:  in.Section,
		question: question,
		topk:     topk,
		save:     in.Save != nil && *in.Save,
	}, nil
}

// parseURLList returns the URLs of a deepseek_fetch call in request order. A
// call gives either url or urls, not both; urls accepts at most maxBatchURLs
// entries. Every URL must pass validateURL, and duplicate cache keys keep only
// their first occurrence.
func parseURLList(in FetchInput) ([]string, error) {
	url := strings.TrimSpace(in.URL)
	if url != "" && len(in.URLs) > 0 {
		return nil, errors.New("give either url or urls, not both")
	}
	raw := in.URLs
	if len(raw) == 0 {
		if url == "" {
			return nil, errors.New("give url or urls")
		}
		raw = []string{url}
	}
	if len(raw) > maxBatchURLs {
		return nil, fmt.Errorf("urls accepts at most %d URLs", maxBatchURLs)
	}

	urls := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, value := range raw {
		value = strings.TrimSpace(value)
		if err := validateURL(value); err != nil {
			return nil, fmt.Errorf("invalid url %q: %w", value, err)
		}
		key := normalizeCacheKey(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		urls = append(urls, value)
	}
	return urls, nil
}

// makeFetchHandler returns the deepseek_fetch handler. Documents are loaded
// through cache, so a continuation with offset does not fetch the page again.
func makeFetchHandler(client *deepseek.Client, cfg Config, cache *docCache, logger *log.Logger) mcp.ToolHandlerFor[FetchInput, any] {
	sum := newLLMSummarizer(client, cfg.SummaryModel, cfg.SummaryMaxInputBytes)
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FetchInput) (*mcp.CallToolResult, any, error) {
		urls, err := parseURLList(in)
		if err != nil {
			return nil, nil, err
		}
		batch := len(in.URLs) > 0

		opts, err := parseFetchOptions(in, cfg)
		if err != nil {
			return nil, nil, err
		}
		opts.urls = urls
		if len(opts.urls) > 1 {
			if share := opts.budget / len(opts.urls); share < MinCallBytes {
				return nil, nil, fmt.Errorf("budget %d bytes split across %d URLs leaves %d bytes each (minimum %d); use fewer URLs or raise max_bytes",
					opts.budget, len(opts.urls), share, MinCallBytes)
			}
		}

		start := time.Now()
		ctx, cancel := context.WithTimeout(ctx, cfg.FetchDeadline)
		defer cancel()

		items := fetchMany(ctx, client, cache, opts.urls)
		if ctx.Err() == context.DeadlineExceeded && anyItemError(items) {
			logger.Printf("tool=%s error=deadline elapsed=%s", fetchToolName, time.Since(start).Round(time.Millisecond))
			return nil, nil, fmt.Errorf("deepseek_fetch did not finish within %s (DEEPSEEK_FETCH_DEADLINE_SECONDS); retry this URL alone or raise the deadline", cfg.FetchDeadline)
		}

		// A requested save writes every fetched document, whatever the mode
		// and however the item is later rendered. A failed save only changes
		// that item's header; it is not a tool error.
		if opts.save {
			for i := range items {
				if items[i].err != nil {
					continue
				}
				items[i].extra = saveLine(cfg.CacheDir, items[i].url, items[i].doc.Markdown)
			}
		}

		text, err := renderBatch(ctx, items, opts, batch, sum)
		if err != nil {
			logger.Printf("tool=%s error=%v elapsed=%s", fetchToolName, err, time.Since(start).Round(time.Millisecond))
			return nil, nil, err
		}

		if len(items) == 1 {
			logger.Printf("tool=%s url_host=%s offset=%d budget=%d bytes=%d status=%s elapsed=%s",
				fetchToolName, urlHost(items[0].url), opts.offset, opts.budget, len(text), items[0].status, time.Since(start).Round(time.Millisecond))
		} else {
			logger.Printf("tool=%s urls=%d budget=%d bytes=%d elapsed=%s",
				fetchToolName, len(items), opts.budget, len(text), time.Since(start).Round(time.Millisecond))
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil, nil
	}
}

// fetchMany loads every URL, running at most batchConcurrency fetches at a
// time. Items come back in request order; each goroutine writes only its own
// item and reads only its own URL, so the slice needs no lock. The client and
// the cache are safe for concurrent use.
func fetchMany(ctx context.Context, client *deepseek.Client, cache *docCache, urls []string) []batchItem {
	items := make([]batchItem, len(urls))
	for i, url := range urls {
		items[i].url = url
	}

	sem := make(chan struct{}, batchConcurrency)
	var wg sync.WaitGroup
	for i := range urls {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			doc, status, err := loadDocument(ctx, client, cache, urls[i])
			items[i].doc = doc
			items[i].status = status
			items[i].err = err
		}(i)
	}
	wg.Wait()
	return items
}

// anyItemError reports whether any fetched item failed.
func anyItemError(items []batchItem) bool {
	for _, item := range items {
		if item.err != nil {
			return true
		}
	}
	return false
}

// loadDocument returns the parsed document for rawURL, served from cache while
// its entry is fresh and fetched from the API otherwise. The cache key
// normalizes the URL; the fetch uses the URL as given.
func loadDocument(ctx context.Context, client *deepseek.Client, cache *docCache, rawURL string) (*markdown.Doc, CacheStatus, error) {
	return cache.GetOrFetch(ctx, normalizeCacheKey(rawURL), func(ctx context.Context) (*markdown.Doc, error) {
		resp, err := client.Fetch(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		return markdown.Parse(resp.Title, resp.Content), nil
	})
}
