package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestValidateURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"https", "https://example.com/a?b=c", false},
		{"http with port", "http://127.0.0.1:8080/x", false},
		{"empty", "", true},
		{"relative", "/just/a/path", true},
		{"ftp", "ftp://example.com/file", true},
		{"no host", "https:///path", true},
		{"credentials", "https://user:pass@example.com/", true},
		{"too long", "https://example.com/" + strings.Repeat("a", maxURLLength), true},
	}
	for _, tt := range tests {
		err := validateURL(tt.url)
		if (err != nil) != tt.wantErr {
			t.Errorf("%s: validateURL(%q) error = %v, wantErr %t", tt.name, tt.url, err, tt.wantErr)
		}
	}
}

// fakeAPI is a stand-in DeepSeek API server that counts fetch calls so tests
// can prove continuation pages are served from the cache.
type fakeAPI struct {
	searchCalls atomic.Int32
	fetchCalls  atomic.Int32
	chatCalls   atomic.Int32
	lastSearch  atomic.Value // deepseek.SearchRequest
	lastChat    atomic.Value // deepseek.ChatRequest
	chatFail    atomic.Bool  // answers chat requests with HTTP 500
}

// newFakeAPI starts a fake DeepSeek API and closes it when the test ends.
func newFakeAPI(t *testing.T) (*fakeAPI, *httptest.Server) {
	t.Helper()
	api := &fakeAPI{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case deepseek.SearchPath:
			api.searchCalls.Add(1)
			var body deepseek.SearchRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			api.lastSearch.Store(body)
			if body.Query == "boom" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"bad query"}}`)
				return
			}
			_, _ = io.WriteString(w, `{
				"results": [{
					"rerank_score": 2.1,
					"title": "Result A",
					"url": "https://example.com/a",
					"snippet": "short",
					"summary": "summary text",
					"content": "page body text",
					"site_name": "Example",
					"site_icon": null,
					"date": "2026-11-01T00:00:00Z",
					"authority": 4
				}]
			}`)
		case deepseek.ChatPath:
			api.chatCalls.Add(1)
			var chat deepseek.ChatRequest
			_ = json.NewDecoder(r.Body).Decode(&chat)
			api.lastChat.Store(chat)
			if api.chatFail.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"model is down"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"LLM digest."},"finish_reason":"stop"}]}`)
		case deepseek.FetchPath:
			api.fetchCalls.Add(1)
			var body struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			// A page whose fixed header plus its section suggestion is larger
			// than a batch share at the minimum budget: a 300-byte title, a
			// 300-byte suggestable heading and a long URL. /steps shares the
			// heading with this page.
			if strings.HasPrefix(body.URL, "https://example.com/wide/") {
				_, _ = io.WriteString(w, `{"title":"`+strings.Repeat("T", 300)+`","content":"# `+strings.Repeat("H", 300)+`\n\n`+strings.Repeat("x", 2000)+`"}`)
				return
			}
			if body.URL == "https://example.com/steps" {
				_, _ = io.WriteString(w, `{"title":"Guide","content":"# `+strings.Repeat("H", 300)+`\n\nstep one\n\nstep two\n"}`)
				return
			}
			if body.URL == "https://example.com/page" || body.URL == "https://example.com/page2" || strings.HasPrefix(body.URL, "https://example.com/long/") {
				_, _ = io.WriteString(w, `{"title":"Fetched","content":"`+strings.Repeat("x", 2000)+`"}`)
				return
			}
			if body.URL == "https://example.com/sections" {
				_, _ = io.WriteString(w, `{"title":"Guide","content":"# Guide\n\nintro\n\n## Steps\n\nstep one\n\nstep two\n\n# API\n\napi text\n"}`)
				return
			}
			if strings.HasPrefix(body.URL, "https://example.com/fail/") {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"message":"`+strings.Repeat("e", maxErrorBytes)+`","type":"not_found_error"}}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"not found","type":"not_found_error"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return api, server
}

// newTestClient returns a DeepSeek client that talks to baseURL. A timeout
// overrides the default five-second per-attempt timeout.
func newTestClient(t *testing.T, baseURL string, timeout ...time.Duration) *deepseek.Client {
	t.Helper()
	limit := 5 * time.Second
	if len(timeout) > 0 {
		limit = timeout[0]
	}
	client, err := deepseek.New(deepseek.Options{
		APIKey:      "test-key",
		BaseURL:     baseURL,
		Timeout:     limit,
		MaxAttempts: 1,
		UserAgent:   "test",
	})
	if err != nil {
		t.Fatalf("deepseek.New: %v", err)
	}
	return client
}

// newTestSession connects an in-memory MCP client to a server built on client.
// A cfg overrides the default configuration.
func newTestSession(t *testing.T, client *deepseek.Client, cfg ...Config) *mcp.ClientSession {
	t.Helper()
	config := DefaultConfig()
	if len(cfg) > 0 {
		config = cfg[0]
	}
	server := New(client, config, "test", discardLogger())
	ctx := context.Background()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.0"}, nil)
	clientSession, err := mcpClient.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })
	return clientSession
}

// callTool calls one tool and fails the test when the protocol call fails.
func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	return res
}

func TestParseURLList(t *testing.T) {
	tests := []struct {
		name    string
		in      FetchInput
		want    []string
		wantErr []string
	}{
		{
			name: "single url",
			in:   FetchInput{URL: " https://a.example "},
			want: []string{"https://a.example"},
		},
		{
			name: "duplicates keep the first",
			in:   FetchInput{URLs: []string{"https://a.example", "https://b.example", "https://a.example"}},
			want: []string{"https://a.example", "https://b.example"},
		},
		{
			name: "duplicates share a normalized key",
			in:   FetchInput{URLs: []string{"https://A.example/x", "https://a.example/x#frag"}},
			want: []string{"https://A.example/x"},
		},
		{
			name: "exactly five urls",
			in: FetchInput{URLs: []string{
				"https://a.example", "https://b.example", "https://c.example",
				"https://d.example", "https://e.example",
			}},
			want: []string{
				"https://a.example", "https://b.example", "https://c.example",
				"https://d.example", "https://e.example",
			},
		},
		{
			name: "entries are trimmed",
			in:   FetchInput{URLs: []string{"https://a.example", " https://b.example "}},
			want: []string{"https://a.example", "https://b.example"},
		},
		{
			name:    "neither",
			in:      FetchInput{},
			wantErr: []string{"give url or urls"},
		},
		{
			name:    "empty urls",
			in:      FetchInput{URLs: []string{}},
			wantErr: []string{"give url or urls"},
		},
		{
			name:    "both",
			in:      FetchInput{URL: "https://a.example", URLs: []string{"https://b.example"}},
			wantErr: []string{"give either url or urls, not both"},
		},
		{
			name: "six urls",
			in: FetchInput{URLs: []string{
				"https://a.example", "https://b.example", "https://c.example",
				"https://d.example", "https://e.example", "https://f.example",
			}},
			wantErr: []string{"urls accepts at most 5 URLs"},
		},
		{
			// The cap applies before deduplication, so six raw entries that
			// normalize to five URLs are still rejected.
			name: "six urls with a duplicate",
			in: FetchInput{URLs: []string{
				"https://a.example", "https://b.example", "https://c.example",
				"https://d.example", "https://e.example", "https://a.example#frag",
			}},
			wantErr: []string{"urls accepts at most 5 URLs"},
		},
		{
			name:    "invalid scheme",
			in:      FetchInput{URLs: []string{"https://a.example", "ftp://x"}},
			wantErr: []string{"ftp://x", "must use http or https"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseURLList(tt.in)
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("parseURLList = %v, want an error containing %q", got, tt.wantErr)
				}
				for _, want := range tt.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("parseURLList error = %q, want one containing %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("parseURLList: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("parseURLList = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMCPToolsEndToEnd(t *testing.T) {
	_, apiServer := newFakeAPI(t)
	session := newTestSession(t, newTestClient(t, apiServer.URL))
	ctx := context.Background()

	t.Run("lists tools", func(t *testing.T) {
		tools, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		names := map[string]bool{}
		for _, tool := range tools.Tools {
			names[tool.Name] = true
			if len(tool.Description) >= 1200 {
				t.Errorf("tool %s description is %d characters, want under 1200", tool.Name, len(tool.Description))
			}
			if tool.Name == searchToolName {
				for _, want := range []string{"hard filters", "without a publish date"} {
					if !strings.Contains(tool.Description, want) {
						t.Errorf("search description missing %q:\n%s", want, tool.Description)
					}
				}
			}
			if tool.Name == fetchToolName {
				for _, want := range []string{"urls fetches up to 5 pages", "splits the budget evenly"} {
					if !strings.Contains(tool.Description, want) {
						t.Errorf("fetch description missing %q:\n%s", want, tool.Description)
					}
				}
			}
		}
		if !names[searchToolName] || !names[fetchToolName] {
			t.Errorf("tools = %v, want %s and %s", names, searchToolName, fetchToolName)
		}
	})

	t.Run("search", func(t *testing.T) {
		res := callTool(t, session, searchToolName, map[string]any{"query": "deepseek", "count": 2})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		for _, want := range []string{"Result A", "URL: https://example.com/a", "Authority: 4/4 (high)"} {
			if !strings.Contains(text, want) {
				t.Errorf("search text missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("filters compose the query", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))
		fixNow(t, time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))

		res := callTool(t, session, searchToolName, map[string]any{
			"query":           "deepseek",
			"include_domains": []string{"a.example", "b.example"},
			"time_range":      "week",
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		req, ok := api.lastSearch.Load().(deepseek.SearchRequest)
		if !ok {
			t.Fatal("the fake API did not receive a search request")
		}
		if want := "deepseek site:a.example OR site:b.example after:2026-11-28"; req.Query != want {
			t.Errorf("upstream query = %q, want %q", req.Query, want)
		}
		if got := api.searchCalls.Load(); got != 1 {
			t.Errorf("search called %d times, want 1", got)
		}
	})

	t.Run("composed query too long", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, searchToolName, map[string]any{
			"query":           strings.Repeat("a", maxQueryRunes-2),
			"include_domains": []string{"a.example"},
		})
		if !res.IsError {
			t.Fatal("expected a tool error for an over-long composed query")
		}
		text := toolText(t, res)
		for _, want := range []string{"query with filters is 141 characters (limit 128)", "site:a.example", "Use fewer domains or a shorter query."} {
			if !strings.Contains(text, want) {
				t.Errorf("error text missing %q:\n%s", want, text)
			}
		}
		if got := api.searchCalls.Load(); got != 0 {
			t.Errorf("search called %d times, want 0", got)
		}
	})

	t.Run("max_bytes below minimum", func(t *testing.T) {
		res := callTool(t, session, searchToolName, map[string]any{"query": "deepseek", "max_bytes": 1999})
		if !res.IsError {
			t.Fatal("expected tool error for max_bytes=1999")
		}
		if text := toolText(t, res); !strings.Contains(text, "max_bytes must be at least 2000") {
			t.Errorf("error text = %q", text)
		}
	})

	t.Run("max_bytes cannot raise the budget", func(t *testing.T) {
		res := callTool(t, session, searchToolName, map[string]any{"query": "deepseek", "max_bytes": 100000})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); !strings.Contains(text, "Result A") {
			t.Errorf("search text missing %q:\n%s", "Result A", text)
		}
	})

	t.Run("need_content excerpt", func(t *testing.T) {
		res := callTool(t, session, searchToolName, map[string]any{"query": "deepseek", "need_content": true})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.Contains(text, "Excerpt: page body text") {
			t.Errorf("search text missing the excerpt:\n%s", text)
		}
		if strings.Contains(text, "Summary: summary text") {
			t.Errorf("need_content should replace the summary:\n%s", text)
		}
	})

	t.Run("question shows snippet and passage", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, searchToolName, map[string]any{"query": "deepseek", "question": "what is it"})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		req, ok := api.lastSearch.Load().(deepseek.SearchRequest)
		if !ok || !req.NeedContent {
			t.Errorf("search request need_content = %v, want true", req.NeedContent)
		}
		text := toolText(t, res)
		for _, want := range []string{"Snippet: short", "Excerpt: page body text"} {
			if !strings.Contains(text, want) {
				t.Errorf("search text missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("validation error", func(t *testing.T) {
		res := callTool(t, session, searchToolName, map[string]any{"query": "deepseek", "count": 99})
		if !res.IsError {
			t.Fatal("expected tool error for count=99")
		}
		if text := toolText(t, res); !strings.Contains(text, "count must be between 1 and 50") {
			t.Errorf("error text = %q", text)
		}
	})

	t.Run("api error", func(t *testing.T) {
		res := callTool(t, session, searchToolName, map[string]any{"query": "boom"})
		if !res.IsError {
			t.Fatal("expected tool error")
		}
		text := toolText(t, res)
		for _, want := range []string{"deepseek_search failed: ", "HTTP 400", "bad query"} {
			if !strings.Contains(text, want) {
				t.Errorf("error text missing %q:\n%s", want, text)
			}
		}
	})
}

func TestMCPFetch(t *testing.T) {
	t.Run("whole document fits", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page"})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.Contains(text, "Bytes 0–2000 of 2000 (100%)") {
			t.Errorf("fetch text missing the whole byte range:\n%s", text)
		}
		if strings.Contains(text, "Next:") {
			t.Errorf("a whole document should not offer a next page:\n%s", text)
		}
		if got := api.fetchCalls.Load(); got != 1 {
			t.Errorf("fetch called %d times, want 1", got)
		}
	})

	t.Run("outline mode", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page", "mode": "outline"})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); !strings.Contains(text, "No headings in this page.") {
			t.Errorf("outline text missing the no-headings note:\n%s", text)
		}
	})

	t.Run("continues from cache", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		args := map[string]any{"url": "https://example.com/page", "max_chars": 1000}
		offset := 0
		for pages := 1; ; pages++ {
			if pages > 4 {
				t.Fatal("more than 4 pages")
			}
			if offset != 0 {
				args["offset"] = offset
			}
			res := callTool(t, session, fetchToolName, args)
			if res.IsError {
				t.Fatalf("page %d: tool error: %s", pages, toolText(t, res))
			}
			text := toolText(t, res)
			if len(text) > 1000 {
				t.Errorf("page %d is %d bytes, over the 1000-byte budget", pages, len(text))
			}
			if strings.HasSuffix(text, "End of document.") {
				break
			}
			next, ok := nextOffsetFromPage(text)
			if !ok {
				t.Fatalf("page %d has no Next line:\n%s", pages, text)
			}
			offset = next
		}
		if got := api.fetchCalls.Load(); got != 1 {
			t.Errorf("fetch called %d times across the pages, want 1", got)
		}
	})

	t.Run("max_bytes below floor", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page", "max_bytes": 1999})
		if !res.IsError {
			t.Fatal("expected tool error for max_bytes=1999")
		}
		if text := toolText(t, res); !strings.Contains(text, "max_bytes must be at least 2000") {
			t.Errorf("error text = %q", text)
		}
		if got := api.fetchCalls.Load(); got != 0 {
			t.Errorf("fetch called %d times, want 0", got)
		}
	})

	t.Run("offset beyond end", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page", "offset": 5000})
		if !res.IsError {
			t.Fatal("expected tool error for an offset beyond the end")
		}
		if text := toolText(t, res); !strings.Contains(text, "offset 5000 is beyond the end of the document (2000 bytes)") {
			t.Errorf("error text = %q", text)
		}
	})

	t.Run("outline ignores offset", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/sections", "mode": "outline", "offset": 99999})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); !strings.Contains(text, "## Steps") {
			t.Errorf("outline text missing a heading:\n%s", text)
		}
	})

	t.Run("question passages", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/sections", "question": "api"})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		for _, want := range []string{`Passages for "api"`, "api text"} {
			if !strings.Contains(text, want) {
				t.Errorf("fetch text missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("summary", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/sections", "mode": "summary"})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); !strings.Contains(text, "Summary (extractive") {
			t.Errorf("fetch text missing the extractive summary:\n%s", text)
		}
	})

	t.Run("summary caps a long url", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		const prefix = "https://example.com/long/"
		longURL := prefix + strings.Repeat("a", 4000-len(prefix))
		res := callTool(t, session, fetchToolName, map[string]any{"url": longURL, "mode": "summary"})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); !strings.Contains(text, "Summary (extractive") {
			t.Errorf("fetch text missing the extractive summary:\n%s", text)
		}
	})

	t.Run("section", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/sections", "section": "steps"})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.Contains(text, "Section: Guide > Steps") {
			t.Errorf("fetch text missing the section header:\n%s", text)
		}
		if !strings.Contains(text, "step one") {
			t.Errorf("fetch text missing the section body:\n%s", text)
		}
		if strings.Contains(text, "api text") {
			t.Errorf("fetch text includes content after the section:\n%s", text)
		}
		if !strings.HasSuffix(text, "End of section.") {
			t.Errorf("fetch text does not end the section:\n%s", text)
		}
	})

	t.Run("section not found", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/sections", "section": "nope"})
		if !res.IsError {
			t.Fatal("expected tool error for an unknown section")
		}
		if text := toolText(t, res); !strings.Contains(text, "not found") {
			t.Errorf("error text = %q", text)
		}
	})

	t.Run("offset outside section", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/sections", "section": "guide", "offset": 99999})
		if !res.IsError {
			t.Fatal("expected tool error for an offset outside the section")
		}
		if text := toolText(t, res); !strings.Contains(text, "outside section") {
			t.Errorf("error text = %q", text)
		}
	})

	t.Run("upstream 404", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/missing"})
		if !res.IsError {
			t.Fatal("expected tool error")
		}
		text := toolText(t, res)
		for _, want := range []string{"deepseek_fetch failed: ", "HTTP 404", "not found", "use local fetching instead"} {
			if !strings.Contains(text, want) {
				t.Errorf("error text missing %q:\n%s", want, text)
			}
		}
	})
}

func TestMCPFetchLLMSummary(t *testing.T) {
	t.Run("model summary", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"url":    "https://example.com/sections",
			"mode":   "summary",
			"engine": "llm",
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		for _, want := range []string{"Summary (deepseek-flash", "LLM digest."} {
			if !strings.Contains(text, want) {
				t.Errorf("fetch text missing %q:\n%s", want, text)
			}
		}
		if len(text) > 3000 {
			t.Errorf("fetch text is %d bytes, over the 3000-byte cap", len(text))
		}
		if got := api.chatCalls.Load(); got != 1 {
			t.Errorf("chat called %d times, want 1", got)
		}
	})

	t.Run("engine is case and space insensitive", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"url":    "https://example.com/sections",
			"mode":   "summary",
			"engine": "  LLM ",
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); !strings.Contains(text, "Summary (deepseek-flash") {
			t.Errorf("fetch text missing the model summary:\n%s", text)
		}
	})

	t.Run("model failure falls back", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		api.chatFail.Store(true)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"url":    "https://example.com/sections",
			"mode":   "summary",
			"engine": "llm",
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		for _, want := range []string{"LLM summary unavailable", "Summary (extractive"} {
			if !strings.Contains(text, want) {
				t.Errorf("fetch text missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("engine without summary mode", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"url":    "https://example.com/sections",
			"engine": "llm",
		})
		if !res.IsError {
			t.Fatal("expected a tool error for engine without mode=summary")
		}
		if text := toolText(t, res); !strings.Contains(text, "engine applies to mode=summary only") {
			t.Errorf("error text = %q", text)
		}
		if got := api.fetchCalls.Load(); got != 0 {
			t.Errorf("fetch called %d times, want 0", got)
		}
	})

	t.Run("unknown engine", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"url":    "https://example.com/sections",
			"mode":   "summary",
			"engine": "magic",
		})
		if !res.IsError {
			t.Fatal("expected a tool error for an unknown engine")
		}
		if text := toolText(t, res); !strings.Contains(text, "engine must be extract or llm") {
			t.Errorf("error text = %q", text)
		}
	})

	// A batch that converts one item re-renders the other items; each item
	// must reach the model at most once, and a converted item not at all.
	t.Run("batch summarizes each item once", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		const prefix = "https://example.com/wide/"
		wideURL := prefix + strings.Repeat("a", 4000-len(prefix))
		res := callTool(t, session, fetchToolName, map[string]any{
			"urls":      []string{"https://example.com/steps", wideURL},
			"mode":      "summary",
			"engine":    "llm",
			"section":   strings.Repeat("H", 300),
			"max_bytes": 4000,
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if got := api.chatCalls.Load(); got != 1 {
			t.Errorf("chat called %d times, want 1 (once for the fitting item, never for the converted one)", got)
		}
		if !strings.Contains(text, "LLM digest.") {
			t.Errorf("fetch text missing the model digest:\n%s", text)
		}
		if strings.Contains(text, "LLM summary unavailable") {
			t.Errorf("fetch text reports a failed summary:\n%s", text)
		}
		if !strings.Contains(text, "## [2/2] "+prefix) || !strings.Contains(text, "ERROR: Budget") {
			t.Errorf("fetch text has no converted entry for the wide item:\n%s", text)
		}
		chat, ok := api.lastChat.Load().(deepseek.ChatRequest)
		if !ok {
			t.Fatal("the fake chat API received no request")
		}
		if !strings.Contains(chat.Messages[1].Content, "step one") {
			t.Errorf("the model was asked about the wrong page: %q", chat.Messages[1].Content)
		}
		if len(text) > 4000 {
			t.Errorf("batch is %d bytes, over the 4000-byte budget", len(text))
		}
	})
}

func TestMCPFetchBatch(t *testing.T) {
	t.Run("failed URL becomes an error entry", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"urls": []string{
				"https://example.com/page",
				"https://example.com/missing",
				"https://example.com/page2",
			},
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		for _, want := range []string{
			"## [1/3] ",
			"## [2/3] https://example.com/missing",
			"ERROR: deepseek_fetch failed",
			"use local fetching instead",
			"## [3/3] ",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("fetch text missing %q:\n%s", want, text)
			}
		}
		if len(text) > 18000 {
			t.Errorf("batch is %d bytes, over the 18000-byte budget", len(text))
		}
		if got := api.fetchCalls.Load(); got != 3 {
			t.Errorf("fetch called %d times, want 3", got)
		}
	})

	t.Run("duplicate URLs are fetched once", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"urls": []string{"https://example.com/page", "https://example.com/page"},
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.Contains(text, "## [1/1] ") {
			t.Errorf("fetch text missing %q:\n%s", "## [1/1] ", text)
		}
		if got := api.fetchCalls.Load(); got != 1 {
			t.Errorf("fetch called %d times, want 1", got)
		}
	})

	t.Run("budget split below the minimum", func(t *testing.T) {
		api, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		res := callTool(t, session, fetchToolName, map[string]any{
			"urls": []string{
				"https://example.com/page1",
				"https://example.com/page2",
				"https://example.com/page3",
				"https://example.com/page4",
				"https://example.com/page5",
			},
			"max_bytes": 2000,
		})
		if !res.IsError {
			t.Fatal("expected a tool error for five URLs at 2000 bytes")
		}
		if text := toolText(t, res); !strings.Contains(text, "leaves 400 bytes each") {
			t.Errorf("error text = %q", text)
		}
		if got := api.fetchCalls.Load(); got != 0 {
			t.Errorf("fetch called %d times, want 0", got)
		}
	})

	t.Run("long URL fits a reduced budget", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		const prefix = "https://example.com/long/"
		longURL := prefix + strings.Repeat("a", 4000-len(prefix))
		res := callTool(t, session, fetchToolName, map[string]any{
			"urls":      []string{longURL},
			"max_chars": 1000,
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.HasPrefix(text, "## [1/1] https://example.com/long/") {
			t.Errorf("fetch text did not turn the over-budget item into an error entry:\n%s", text)
		}
		if len(text) > 1000 {
			t.Errorf("fetch text is %d bytes, over the 1000-byte budget", len(text))
		}
	})

	t.Run("failure entries stay within the budget", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		long := func(prefix string) string {
			return prefix + strings.Repeat("a", 4000-len(prefix))
		}
		res := callTool(t, session, fetchToolName, map[string]any{
			"urls": []string{
				long("https://example.com/fail/1/"),
				long("https://example.com/fail/2/"),
			},
			"max_bytes": 4000,
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.Contains(text, "ERROR: deepseek_fetch failed") {
			t.Errorf("fetch text missing the failure entries:\n%s", text)
		}
		if len(text) > 4000 {
			t.Errorf("fetch text is %d bytes, over the 4000-byte budget", len(text))
		}
	})
}

// newBlockingAPI starts a fake DeepSeek API whose fetch requests block until
// the client gives up, so a timeout can be observed deterministically. The
// body is drained first: only then does the server watch the connection for
// the client closing it.
func newBlockingAPI(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	return server
}

func TestMCPFetchTimeouts(t *testing.T) {
	t.Run("call deadline", func(t *testing.T) {
		apiServer := newBlockingAPI(t)
		cfg := DefaultConfig()
		cfg.FetchDeadline = 100 * time.Millisecond
		session := newTestSession(t, newTestClient(t, apiServer.URL, 5*time.Second), cfg)

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page"})
		if !res.IsError {
			t.Fatal("expected a tool error when the call deadline elapses")
		}
		text := toolText(t, res)
		for _, want := range []string{"deepseek_fetch did not finish within", "DEEPSEEK_FETCH_DEADLINE_SECONDS"} {
			if !strings.Contains(text, want) {
				t.Errorf("error text missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("client per-attempt timeout", func(t *testing.T) {
		apiServer := newBlockingAPI(t)
		cfg := DefaultConfig()
		cfg.FetchDeadline = 5 * time.Second
		session := newTestSession(t, newTestClient(t, apiServer.URL, 100*time.Millisecond), cfg)

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page"})
		if !res.IsError {
			t.Fatal("expected a tool error when the client timeout elapses")
		}
		text := toolText(t, res)
		for _, want := range []string{"deepseek_fetch failed: ", "timed out", "DEEPSEEK_TIMEOUT_SECONDS"} {
			if !strings.Contains(text, want) {
				t.Errorf("error text missing %q:\n%s", want, text)
			}
		}
		if strings.Contains(text, "did not finish within") {
			t.Errorf("client timeout took the call-deadline branch:\n%s", text)
		}
	})
}

func discardLogger() *log.Logger {
	return log.New(io.Discard, "", 0)
}

func toolText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	var parts []string
	for _, content := range res.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}
