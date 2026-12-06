package mcpserver

import (
	"context"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// returnedLineRE parses the result count from the deepseek_search header.
var returnedLineRE = regexp.MustCompile(`Returned: (\d+)`)

// TestSmokeLive exercises both tools against the real DeepSeek API. Opt in with DEEPSEEK_SMOKE=1 and DEEPSEEK_API_KEY; it costs a few cents.
func TestSmokeLive(t *testing.T) {
	if os.Getenv("DEEPSEEK_SMOKE") != "1" {
		t.Skip("set DEEPSEEK_SMOKE=1 to run the live smoke test")
	}
	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if apiKey == "" {
		t.Skip("DEEPSEEK_API_KEY is not set; skipping the live smoke test")
	}

	client, err := deepseek.New(deepseek.Options{
		APIKey:      apiKey,
		Timeout:     120 * time.Second,
		MaxAttempts: 3,
		UserAgent:   "deepseek-search-mcp/smoke",
	})
	if err != nil {
		t.Fatalf("deepseek.New: %v", err)
	}
	// Saving writes into the session's cache directory; keep it temporary so
	// the smoke test never touches the user's real cache.
	cfg := DefaultConfig()
	cfg.CacheDir = t.TempDir()
	session := newTestSession(t, client, cfg)

	search := callLiveTool(t, session, searchToolName, map[string]any{
		"query":           "DeepSeek API 文档",
		"count":           5,
		"include_domains": []string{"api-docs.deepseek.com"},
		"time_range":      "month",
	})
	if search.IsError {
		t.Fatalf("deepseek_search returned an error: %s", toolText(t, search))
	}
	searchText := toolText(t, search)
	m := returnedLineRE.FindStringSubmatch(searchText)
	if m == nil {
		t.Fatalf("deepseek_search result has no Returned line: %d bytes", len(searchText))
	}
	returned := mustAtoi(t, m[1])
	var searchURLs []string
	for _, line := range strings.Split(searchText, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "URL: "); ok {
			searchURLs = append(searchURLs, value)
		}
	}
	t.Logf("deepseek_search filtered: %d bytes, %d results, %d URL lines", len(searchText), returned, len(searchURLs))
	if len(searchText) > DefaultMaxOutputBytes {
		t.Errorf("deepseek_search returned %d bytes, over the %d-byte budget", len(searchText), DefaultMaxOutputBytes)
	}
	// The time filter also drops pages without a publish date, so an empty
	// result passes. With results, every URL must stay on the wanted host.
	if returned > 0 {
		for _, raw := range searchURLs {
			u, err := url.Parse(raw)
			if err != nil {
				t.Errorf("deepseek_search URL %q does not parse: %v", raw, err)
				continue
			}
			host := strings.ToLower(u.Hostname())
			if host != "api-docs.deepseek.com" && !strings.HasSuffix(host, ".api-docs.deepseek.com") {
				t.Errorf("deepseek_search result host %q is not api-docs.deepseek.com or a subdomain", host)
			}
		}
	}

	const url = "https://api-docs.deepseek.com/zh-cn/guides/search"
	fetch := callLiveTool(t, session, fetchToolName, map[string]any{"url": url})
	if fetch.IsError {
		t.Fatalf("deepseek_fetch returned an error: %s", toolText(t, fetch))
	}
	fetchText := toolText(t, fetch)
	t.Logf("deepseek_fetch: %d bytes", len(fetchText))
	if len(fetchText) > DefaultMaxOutputBytes {
		t.Errorf("deepseek_fetch returned %d bytes, over the %d-byte budget", len(fetchText), DefaultMaxOutputBytes)
	}

	if strings.Contains(fetchText, "Next: offset=") {
		offset, ok := nextOffsetFromPage(fetchText)
		if !ok {
			t.Fatal("deepseek_fetch returned a Next line that does not parse")
		}
		continuation := callLiveTool(t, session, fetchToolName, map[string]any{"url": url, "offset": offset})
		if continuation.IsError {
			t.Fatalf("deepseek_fetch offset=%d returned an error: %s", offset, toolText(t, continuation))
		}
		nextText := toolText(t, continuation)
		t.Logf("deepseek_fetch offset=%d: %d bytes", offset, len(nextText))
		if len(nextText) > DefaultMaxOutputBytes {
			t.Errorf("deepseek_fetch offset=%d returned %d bytes, over the %d-byte budget", offset, len(nextText), DefaultMaxOutputBytes)
		}
		if !strings.Contains(nextText, "Bytes ") {
			t.Errorf("deepseek_fetch offset=%d result has no Bytes line", offset)
		}
	}

	// The mode steps below read the same URL, so the document cache keeps them
	// to one real fetch. They log byte counts only.
	outline := callLiveTool(t, session, fetchToolName, map[string]any{"url": url, "mode": "outline"})
	if outline.IsError {
		t.Fatalf("deepseek_fetch mode=outline returned an error: %s", toolText(t, outline))
	}
	outlineText := toolText(t, outline)
	t.Logf("deepseek_fetch mode=outline: %d bytes", len(outlineText))
	if len(outlineText) > DefaultMaxOutputBytes {
		t.Errorf("deepseek_fetch mode=outline returned %d bytes, over the %d-byte budget", len(outlineText), DefaultMaxOutputBytes)
	}
	if !strings.Contains(outlineText, "Headings:") {
		t.Error("deepseek_fetch mode=outline result has no Headings line")
	}

	// The path may itself contain quotes, so take it up to the fixed text that
	// follows it rather than up to the next quote.
	if m := regexp.MustCompile(`Read a section: section="(.*)", or ask a question:`).FindStringSubmatch(outlineText); m != nil {
		section := callLiveTool(t, session, fetchToolName, map[string]any{"url": url, "section": m[1]})
		if section.IsError {
			t.Fatalf("deepseek_fetch section returned an error: %s", toolText(t, section))
		}
		sectionText := toolText(t, section)
		t.Logf("deepseek_fetch section: %d bytes", len(sectionText))
		if len(sectionText) > DefaultMaxOutputBytes {
			t.Errorf("deepseek_fetch section returned %d bytes, over the %d-byte budget", len(sectionText), DefaultMaxOutputBytes)
		}
		if !strings.Contains(sectionText, "Section:") {
			t.Error("deepseek_fetch section result has no Section line")
		}
	} else {
		t.Log("deepseek_fetch mode=outline names no section; skipping the section step")
	}

	// A lexical miss still passes the smoke test: it must only not error.
	passages := callLiveTool(t, session, fetchToolName, map[string]any{"url": url, "question": "速率限制"})
	if passages.IsError {
		t.Fatalf("deepseek_fetch question returned an error: %s", toolText(t, passages))
	}
	passageText := toolText(t, passages)
	t.Logf("deepseek_fetch question: %d bytes", len(passageText))
	if len(passageText) > DefaultMaxOutputBytes {
		t.Errorf("deepseek_fetch question returned %d bytes, over the %d-byte budget", len(passageText), DefaultMaxOutputBytes)
	}

	summary := callLiveTool(t, session, fetchToolName, map[string]any{"url": url, "mode": "summary"})
	if summary.IsError {
		t.Fatalf("deepseek_fetch mode=summary returned an error: %s", toolText(t, summary))
	}
	summaryText := toolText(t, summary)
	t.Logf("deepseek_fetch mode=summary: %d bytes", len(summaryText))
	if len(summaryText) > summaryMaxBytes {
		t.Errorf("deepseek_fetch mode=summary returned %d bytes, over the %d-byte cap", len(summaryText), summaryMaxBytes)
	}
	if !strings.Contains(summaryText, "Summary (extractive") {
		t.Error("deepseek_fetch mode=summary result has no extractive summary line")
	}

	// The first URL is cached from the steps above; the second is a real fetch
	// that may fail and still prints its [2/2] error entry.
	batch := callLiveTool(t, session, fetchToolName, map[string]any{
		"urls": []string{url, "https://api-docs.deepseek.com/api/fetch"},
	})
	if batch.IsError {
		t.Fatalf("deepseek_fetch urls returned an error: %s", toolText(t, batch))
	}
	batchText := toolText(t, batch)
	t.Logf("deepseek_fetch urls: %d bytes", len(batchText))
	if len(batchText) > DefaultMaxOutputBytes {
		t.Errorf("deepseek_fetch urls returned %d bytes, over the %d-byte budget", len(batchText), DefaultMaxOutputBytes)
	}
	for _, want := range []string{"[1/2]", "[2/2]"} {
		if !strings.Contains(batchText, want) {
			t.Errorf("deepseek_fetch urls result has no %s entry", want)
		}
	}

	// save writes the full Markdown into the session's temporary cache
	// directory; the page is still a cache hit from the content step.
	save := callLiveTool(t, session, fetchToolName, map[string]any{"url": url, "save": true})
	if save.IsError {
		t.Fatalf("deepseek_fetch save returned an error: %s", toolText(t, save))
	}
	saveText := toolText(t, save)
	t.Logf("deepseek_fetch save: %d bytes", len(saveText))
	if len(saveText) > DefaultMaxOutputBytes {
		t.Errorf("deepseek_fetch save returned %d bytes, over the %d-byte budget", len(saveText), DefaultMaxOutputBytes)
	}
	if !strings.Contains(saveText, "Saved: ") {
		t.Error("deepseek_fetch save result has no Saved line")
	}
}

// callLiveTool calls one tool with a timeout that fits a real DeepSeek fetch.
func callLiveTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 160*time.Second)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	return res
}
