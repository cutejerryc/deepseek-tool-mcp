package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxQueryRunes      = 128
	maxCount           = 50
	defaultCount       = 10
	maxURLLength       = 8192
	searchToolName     = "deepseek_search"
	fetchToolName      = "deepseek_fetch"
	serverInstructions = `TOOL PRIORITY: DeepSeek search/fetch is a SUPPLEMENTARY retrieval backend, not a first-line search tool.

- T0 (preferred): local Playwright/browser automation, interactive browsing, and local crawlers or fetchers. Use those first for any page reachable from the local machine.
- T1 (fallback): the deepseek_search and deepseek_fetch tools. Use them ONLY when local tooling cannot obtain the needed content: anti-bot or Cloudflare challenges, login/geo/IP restrictions, proxy-only access, or when a broad global web index is required.
- Never re-fetch content that local tools already returned successfully.
- Prefer deepseek_search first, then deepseek_fetch on the most promising URLs.
- Output is byte-budgeted (default 18000 bytes per call). A page that does not fit ends with "Next: offset=N"; call deepseek_fetch again with that offset to continue (served from cache, no extra cost).
- deepseek_fetch modes: content (default, paged), outline (headings with byte ranges), section="..." to read one part, question="..." for the passages that match, mode=summary for a digest. Start with outline or summary on long pages.`
)

// SearchInput is the input schema of deepseek_search.
type SearchInput struct {
	Query          string   `json:"query" jsonschema:"Search query (1-128 characters). Supports DeepSeek operators: site:example.com, -site:example.com, \"exact phrase\", -term, lang:zh,en, after:2025-01-01, before:2026-12-31."`
	Count          *int     `json:"count,omitempty" jsonschema:"Number of results to return (1-50). Default 10."`
	OriQuestion    *string  `json:"ori_question,omitempty" jsonschema:"The user's original question (1-128 characters) to help the search engine infer intent. Optional."`
	Localization   *string  `json:"localization,omitempty" jsonschema:"Optional IP address used to localize results. Usually omit."`
	NeedContent    *bool    `json:"need_content,omitempty" jsonschema:"Include page body text for each result (default false). Increases latency and token usage; prefer deepseek_fetch on selected URLs."`
	Question       *string  `json:"question,omitempty" jsonschema:"Focus results on this question: fetches page text (same price) and shows the engine snippet plus the passage that best matches, instead of the summary."`
	IncludeDomains []string `json:"include_domains,omitempty" jsonschema:"Keep only results from these hosts (at most 5). Subdomains are included."`
	ExcludeDomains []string `json:"exclude_domains,omitempty" jsonschema:"Leave out results from these hosts (at most 5). Subdomains are included."`
	TimeRange      *string  `json:"time_range,omitempty" jsonschema:"day, week (7 days), month (30 days) or year (365 days). Results without a publish date are excluded. Give either time_range or after, not both."`
	After          *string  `json:"after,omitempty" jsonschema:"Only pages published on or after this date, YYYY-MM-DD. Results without a publish date are excluded."`
	Before         *string  `json:"before,omitempty" jsonschema:"Only pages published before this date, YYYY-MM-DD."`
	MaxBytes       *int     `json:"max_bytes,omitempty" jsonschema:"Shrink this call's output budget in bytes (at least 2000). It cannot raise the configured budget (default 18000)."`
}

// New builds the MCP server with both tools registered.
func New(client *deepseek.Client, cfg Config, version string, logger *log.Logger) *mcp.Server {
	if logger == nil {
		logger = log.Default()
	}
	cache := newDocCache(cacheMaxEntries, cacheMaxBytes, cfg.CacheTTL)

	server := mcp.NewServer(&mcp.Implementation{
		Name:        "deepseek-search",
		Title:       "DeepSeek Web Search (supplementary)",
		Description: "Supplementary web search and URL reading backed by DeepSeek's official Search and Fetch APIs.",
		Version:     version,
	}, &mcp.ServerOptions{
		Instructions: serverInstructions,
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:  searchToolName,
		Title: "DeepSeek Web Search (supplementary)",
		Description: "SUPPLEMENTARY web search backed by DeepSeek's global index. Use ONLY when local Playwright/browser automation or crawlers cannot retrieve the content " +
			"(anti-bot challenges, geo/IP restrictions, proxy-only access, or a global index is required). Returns ranked results with title, URL, summary, site, " +
			"publish date, authority and optional page text. question=\"<text>\" focuses results: it fetches page text (same price) and shows the engine snippet plus " +
			"the passage that best matches, instead of the summary. Domain filters (include_domains, exclude_domains) are hard filters: results are restricted to the " +
			"included hosts and stripped of the excluded ones (subdomains included). Time filters (time_range, after, before) exclude pages without a publish date. " +
			"The site:, -site:, \"exact phrase\", -term, lang:, after: and before: query operators also work directly.",
		Annotations: &mcp.ToolAnnotations{
			Title:          "DeepSeek Web Search (supplementary)",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  boolPtr(true),
		},
	}, makeSearchHandler(client, cfg, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name:  fetchToolName,
		Title: "DeepSeek URL Fetch (supplementary)",
		Description: "SUPPLEMENTARY URL reader backed by DeepSeek. Converts http(s) pages to Markdown. Use ONLY when local fetching fails " +
			"(anti-bot blocks, geo/IP restrictions, proxy-only access). Run deepseek_search first and fetch only the most promising URLs. " +
			"Output is byte-budgeted: a long page returns one block-aligned page ending with \"Next: offset=N\"; call again with that " +
			"offset to continue from the cached copy (no extra fetch cost). urls fetches up to 5 pages and splits the budget evenly " +
			"between them; give either url or urls. mode=outline lists headings with byte ranges and sizes; mode=passages (or question " +
			"without mode) returns the passages matching question=\"<text>\" (topk 1-5, default 3); mode=summary returns a short " +
			"digest (usually at most 3000 bytes; engine=llm uses a model, costing tokens); outline, passages and summary ignore offset. " +
			"section=\"<heading or path>\" reads only that section. save=true also writes the full Markdown of each page to a local file " +
			"and returns its path; read or grep that file for the complete text. max_bytes only lowers the configured budget " +
			"(default 18000, minimum 2000). max_chars is the legacy unit of max_bytes, read as bytes (1000-200000).",
		Annotations: &mcp.ToolAnnotations{
			Title:          "DeepSeek URL Fetch (supplementary)",
			IdempotentHint: true,
			OpenWorldHint:  boolPtr(true),
		},
	}, makeFetchHandler(client, cfg, cache, logger))

	return server
}

func makeSearchHandler(client *deepseek.Client, cfg Config, logger *log.Logger) mcp.ToolHandlerFor[SearchInput, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in SearchInput) (*mcp.CallToolResult, any, error) {
		query := strings.TrimSpace(in.Query)
		if query == "" {
			return nil, nil, errors.New("query must not be empty")
		}
		if !utf8.ValidString(query) {
			return nil, nil, errors.New("query must be valid UTF-8")
		}
		if utf8.RuneCountInString(query) > maxQueryRunes {
			return nil, nil, fmt.Errorf("query must be at most %d characters", maxQueryRunes)
		}

		filters, err := parseSearchFilters(in)
		if err != nil {
			return nil, nil, err
		}
		query, err = composeQuery(query, filters)
		if err != nil {
			return nil, nil, err
		}

		count := defaultCount
		if in.Count != nil {
			count = *in.Count
		}
		if count < 1 || count > maxCount {
			return nil, nil, fmt.Errorf("count must be between 1 and %d", maxCount)
		}

		oriQuestion := ""
		if in.OriQuestion != nil {
			oriQuestion = strings.TrimSpace(*in.OriQuestion)
			if utf8.RuneCountInString(oriQuestion) > maxQueryRunes {
				return nil, nil, fmt.Errorf("ori_question must be at most %d characters", maxQueryRunes)
			}
		}

		localization := ""
		if in.Localization != nil {
			localization = strings.TrimSpace(*in.Localization)
		}

		needContent := in.NeedContent != nil && *in.NeedContent
		question := ""
		if in.Question != nil {
			question = strings.TrimSpace(*in.Question)
		}
		if question != "" {
			needContent = true
		}

		budget, err := resolveBudget(cfg.MaxOutputBytes, in.MaxBytes, nil)
		if err != nil {
			return nil, nil, err
		}

		start := time.Now()
		logger.Printf("tool=%s count=%d need_content=%t query_chars=%d", searchToolName, count, needContent, utf8.RuneCountInString(query))

		resp, err := client.Search(ctx, deepseek.SearchRequest{
			Query:        query,
			Count:        count,
			OriQuestion:  oriQuestion,
			Localization: localization,
			NeedContent:  needContent,
		})
		if err != nil {
			logger.Printf("tool=%s error=%v elapsed=%s", searchToolName, err, time.Since(start).Round(time.Millisecond))
			return nil, nil, toolFailure(searchToolName, err)
		}

		mode := showSummary
		switch {
		case question != "":
			mode = showPassage
		case needContent:
			mode = showExcerpt
		}
		items := prepareSearchItems(resp.Results, mode, question)
		logger.Printf("tool=%s ok results=%d elapsed=%s", searchToolName, len(items), time.Since(start).Round(time.Millisecond))

		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: formatSearchResult(query, count, items, budget)}},
		}, nil, nil
	}
}

func validateURL(raw string) error {
	if raw == "" {
		return errors.New("url must not be empty")
	}
	if len(raw) > maxURLLength {
		return fmt.Errorf("url must be at most %d characters", maxURLLength)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("url must use http or https")
	}
	if u.Host == "" {
		return errors.New("url must include a host")
	}
	if u.User != nil {
		return errors.New("url must not contain credentials")
	}
	return nil
}

func urlHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "invalid"
	}
	return u.Host
}

func boolPtr(v bool) *bool { return &v }
