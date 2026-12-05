package mcpserver

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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
	session := newTestSession(t, client)

	search := callLiveTool(t, session, searchToolName, map[string]any{
		"query": "DeepSeek API 文档",
		"count": 5,
	})
	if search.IsError {
		t.Fatalf("deepseek_search returned an error: %s", toolText(t, search))
	}
	searchText := toolText(t, search)
	t.Logf("deepseek_search: %d bytes", len(searchText))
	if len(searchText) > DefaultMaxOutputBytes {
		t.Errorf("deepseek_search returned %d bytes, over the %d-byte budget", len(searchText), DefaultMaxOutputBytes)
	}
	if !strings.Contains(searchText, "URL: https://") {
		t.Error("deepseek_search result has no URL line")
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
