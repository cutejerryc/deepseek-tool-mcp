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
	Offset   *int   `json:"offset,omitempty" jsonschema:"Byte offset to continue from, taken from the previous page's Next line. Default 0. Ignored by mode=outline, mode=passages and mode=summary."`
	MaxBytes *int   `json:"max_bytes,omitempty" jsonschema:"Shrink this call's output budget in bytes (at least 2000). It cannot raise the configured budget (default 18000)."`
	MaxChars *int   `json:"max_chars,omitempty" jsonschema:"Legacy unit of max_bytes: the number is read as bytes (1000-200000)."`
	Mode     string `json:"mode,omitempty" jsonschema:"content (default), outline, passages or summary. Omitting mode selects passages when question is given."`
	Section  string `json:"section,omitempty" jsonschema:"Read only this section: a heading such as \"Quick start\" or a path such as \"Guide > Quick start\". Case and spaces are ignored."`
	Question string `json:"question,omitempty" jsonschema:"What to find in the page. Without mode: return the passages that match it instead of page text. With mode=summary: also list the matching passages."`
	TopK     *int   `json:"topk,omitempty" jsonschema:"Number of passages to return (1-5). Default 3."`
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
	section  string
	question string
	topk     int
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
		section:  in.Section,
		question: question,
		topk:     topk,
	}, nil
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
