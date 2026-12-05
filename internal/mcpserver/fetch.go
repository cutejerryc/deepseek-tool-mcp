package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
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
)

// FetchInput is the input schema of deepseek_fetch.
type FetchInput struct {
	URL      string `json:"url,omitempty" jsonschema:"Absolute http(s) URL to read (maximum 8192 characters)."`
	Offset   *int   `json:"offset,omitempty" jsonschema:"Byte offset to continue from, taken from the previous page's Next line. Default 0."`
	MaxBytes *int   `json:"max_bytes,omitempty" jsonschema:"Shrink this call's output budget in bytes (at least 2000). It cannot raise the configured budget (default 18000)."`
	MaxChars *int   `json:"max_chars,omitempty" jsonschema:"Legacy unit of max_bytes: the number is read as bytes (1000-200000)."`
	Mode     string `json:"mode,omitempty" jsonschema:"content (default) or outline. outline lists headings with byte ranges and sizes instead of page text."`
	Section  string `json:"section,omitempty" jsonschema:"Read only this section: a heading such as \"Quick start\" or a path such as \"Guide > Quick start\". Case and spaces are ignored."`
}

// fetchMode selects which view of a fetched document deepseek_fetch returns.
type fetchMode int

const (
	modeContent fetchMode = iota
	modeOutline
)

// fetchOptions holds the validated per-call options of deepseek_fetch.
type fetchOptions struct {
	offset  int
	budget  int
	mode    fetchMode
	section string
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

	mode := modeContent
	switch strings.ToLower(strings.TrimSpace(in.Mode)) {
	case "", "content":
		mode = modeContent
	case "outline":
		mode = modeOutline
	default:
		return fetchOptions{}, errors.New("mode must be one of content, outline")
	}

	return fetchOptions{offset: offset, budget: budget, mode: mode, section: in.Section}, nil
}

// makeFetchHandler returns the deepseek_fetch handler. Documents are loaded
// through cache, so a continuation with offset does not fetch the page again.
func makeFetchHandler(client *deepseek.Client, cfg Config, cache *docCache, logger *log.Logger) mcp.ToolHandlerFor[FetchInput, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FetchInput) (*mcp.CallToolResult, any, error) {
		rawURL := strings.TrimSpace(in.URL)
		if err := validateURL(rawURL); err != nil {
			return nil, nil, err
		}

		opts, err := parseFetchOptions(in, cfg)
		if err != nil {
			return nil, nil, err
		}

		start := time.Now()
		ctx, cancel := context.WithTimeout(ctx, cfg.FetchDeadline)
		defer cancel()

		doc, status, err := loadDocument(ctx, client, cache, rawURL)
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				logger.Printf("tool=%s error=deadline elapsed=%s", fetchToolName, time.Since(start).Round(time.Millisecond))
				return nil, nil, fmt.Errorf("deepseek_fetch did not finish within %s (DEEPSEEK_FETCH_DEADLINE_SECONDS); retry this URL alone or raise the deadline", cfg.FetchDeadline)
			}
			logger.Printf("tool=%s error=%v elapsed=%s", fetchToolName, err, time.Since(start).Round(time.Millisecond))
			return nil, nil, toolFailure(fetchToolName, err)
		}

		text, err := renderDocument(ctx, doc, rawURL, opts, status)
		if err != nil {
			logger.Printf("tool=%s error=%v elapsed=%s", fetchToolName, err, time.Since(start).Round(time.Millisecond))
			return nil, nil, err
		}

		logger.Printf("tool=%s url_host=%s offset=%d budget=%d bytes=%d status=%s elapsed=%s",
			fetchToolName, urlHost(rawURL), opts.offset, opts.budget, len(text), status, time.Since(start).Round(time.Millisecond))

		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil, nil
	}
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
