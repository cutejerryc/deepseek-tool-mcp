package mcpserver

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"
)

func TestSharedLimit(t *testing.T) {
	tests := []struct {
		name    string
		lengths []int
		markers []int
		budget  int
		want    int
	}{
		{"everything fits", []int{100, 200, 300}, nil, 600, math.MaxInt},
		{"two longest share the rest", []int{100, 200, 300}, nil, 500, 200},
		{"all three share the rest", []int{100, 200, 300}, nil, 350, 125},
		{"markers are subtracted", []int{100, 200, 300}, []int{10, 10, 10}, 380, 130},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sharedLimit(tt.lengths, tt.markers, tt.budget); got != tt.want {
				t.Errorf("sharedLimit(%v, %v, %d) = %d, want %d", tt.lengths, tt.markers, tt.budget, got, tt.want)
			}
		})
	}
}

func TestPrepareSearchItems(t *testing.T) {
	results := []deepseek.SearchResult{
		{Title: "A", Summary: "sum", Snippet: "snip", Content: "body"},
		{Title: "B", Snippet: "snip only"},
		{Title: "C"},
	}

	tests := []struct {
		name string
		mode searchTextMode
		want []struct{ label, text string }
	}{
		{
			name: "summary mode",
			mode: showSummary,
			want: []struct{ label, text string }{
				{"Summary", "sum"},
				{"Snippet", "snip only"},
				{"", ""},
			},
		},
		{
			name: "excerpt mode",
			mode: showExcerpt,
			want: []struct{ label, text string }{
				{"Excerpt", "body"},
				{"Snippet", "snip only"},
				{"", ""},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := prepareSearchItems(results, tt.mode)
			if len(items) != len(tt.want) {
				t.Fatalf("prepareSearchItems returned %d items, want %d", len(items), len(tt.want))
			}
			for i, want := range tt.want {
				if items[i].Rank != i+1 {
					t.Errorf("item %d rank = %d, want %d", i, items[i].Rank, i+1)
				}
				if items[i].Label != want.label || items[i].Text != want.text {
					t.Errorf("item %d = (label %q, text %q), want (%q, %q)", i, items[i].Label, items[i].Text, want.label, want.text)
				}
			}
		})
	}
}

func TestFormatSearchResult(t *testing.T) {
	site := "Example"
	date := "2026-11-01T00:00:00Z"
	items := []searchItem{{
		Rank:      1,
		Title:     "Result A",
		URL:       "https://example.com/a",
		Site:      &site,
		Date:      &date,
		Authority: 4,
		Score:     2.5,
		Label:     "Summary",
		Text:      "summary text",
	}}

	text := formatSearchResult("deepseek", 10, items, 18000)
	for _, want := range []string{
		"DeepSeek supplementary web search",
		"Query: deepseek",
		"Requested: 10 | Returned: 1",
		"1. Result A",
		"URL: https://example.com/a",
		"Site: Example",
		"Published: 2026-11-01T00:00:00Z",
		"Authority: 4/4 (high)",
		"Score: 2.50",
		"Summary: summary text",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("formatted text missing %q:\n%s", want, text)
		}
	}

	if got := formatSearchResult("nothing", 5, nil, 18000); !strings.Contains(got, "No results.") {
		t.Errorf("empty-result text missing %q:\n%s", "No results.", got)
	}
}

func TestFormatSearchResultSharesOneLimit(t *testing.T) {
	items := make([]searchItem, 10)
	for i := range items {
		items[i] = searchItem{
			Rank:      i + 1,
			Title:     "标题",
			URL:       fmt.Sprintf("https://example.com/%d", i),
			Authority: 3,
			Score:     1.5,
			Label:     "Summary",
			Text:      strings.Repeat("很长的一句话。", 300+i*100),
		}
	}

	text := formatSearchResult("q", 10, items, 18000)
	if len(text) > 18000 {
		t.Fatalf("formatted text is %d bytes, over the 18000-byte budget", len(text))
	}
	if !strings.Contains(text, "10. 标题") {
		t.Errorf("formatted text dropped the last result:\n%s", text)
	}
	const fetchHint = "Need full text? Call deepseek_fetch on a URL."
	if !strings.HasSuffix(text, fetchHint) {
		t.Errorf("formatted text does not end with %q:\n%s", fetchHint, text)
	}

	limit := sharedLimitFromOutput(t, text)
	lines := 0
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "   Summary:") {
			continue
		}
		lines++
		if strings.TrimSpace(strings.TrimPrefix(line, "   Summary:")) == "" {
			t.Errorf("empty Summary line: %q", line)
		}
		if len(line) > limit+40 {
			t.Errorf("Summary line is %d bytes, over the shared limit %d plus 40: %q", len(line), limit, line)
		}
	}
	if lines != len(items) {
		t.Errorf("found %d Summary lines, want %d", lines, len(items))
	}
}

func TestFormatSearchResultDropsLowestRankedLast(t *testing.T) {
	longURL := "https://c.example/" + strings.Repeat("x", 1900-len("https://c.example/"))
	items := []searchItem{
		{Rank: 1, Title: "A", URL: "https://a.example", Authority: -1, Label: "Summary", Text: "first"},
		{Rank: 2, Title: "B", URL: "https://b.example", Authority: -1, Label: "Summary", Text: "second"},
		{Rank: 3, Title: "C", URL: longURL, Authority: -1, Label: "Summary", Text: "third"},
	}

	text := formatSearchResult("q", 3, items, 2000)
	if len(text) > 2000 {
		t.Errorf("formatted text is %d bytes, over the 2000-byte budget", len(text))
	}
	for _, want := range []string{"1. A", "2. B", "1 lower-ranked result(s) omitted"} {
		if !strings.Contains(text, want) {
			t.Errorf("formatted text missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "3. C") {
		t.Errorf("formatted text kept the lowest-ranked result:\n%s", text)
	}
}

func TestFormatSearchResultSkipsEmptyText(t *testing.T) {
	items := []searchItem{{
		Rank:      1,
		Title:     "A",
		URL:       "https://a.example",
		Authority: -1,
		Label:     "Summary",
	}}

	text := formatSearchResult("q", 1, items, 18000)
	for _, want := range []string{"1. A", "URL: https://a.example"} {
		if !strings.Contains(text, want) {
			t.Errorf("formatted text missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Summary:") {
		t.Errorf("formatted text rendered variable text for an empty result:\n%s", text)
	}
}

func TestFormatSearchResultExactFitHasNoCutNote(t *testing.T) {
	items := []searchItem{{
		Rank:      1,
		Title:     "A",
		URL:       "https://a.example",
		Authority: -1,
		Label:     "Summary",
		Text:      "hello",
	}}

	text := formatSearchResult("q", 1, items, 18000)
	again := formatSearchResult("q", 1, items, len(text))
	if again != text {
		t.Errorf("exact-fit output differs:\ngot:\n%s\nwant:\n%s", again, text)
	}
	for _, unwanted := range []string{"were cut", "omitted"} {
		if strings.Contains(again, unwanted) {
			t.Errorf("exact-fit output contains %q:\n%s", unwanted, again)
		}
	}
}

// TestFormatSearchResultTinySharedLimit exercises budgets that leave only a few
// bytes for each cut text. The text kept must never exceed L minus the marker,
// even when that limit is smaller than the ellipsis appended by cutText.
func TestFormatSearchResultTinySharedLimit(t *testing.T) {
	items := make([]searchItem, 2)
	for i := range items {
		items[i] = searchItem{
			Rank:      i + 1,
			Title:     "T",
			URL:       "https://example.com/x",
			Authority: -1,
			Label:     "Summary",
			Text:      strings.Repeat("x", 500),
		}
	}

	sawCut := false
	for budget := 300; budget <= 900; budget++ {
		text := formatSearchResult("q", 2, items, budget)
		if !utf8.ValidString(text) {
			t.Fatalf("budget %d: output is not valid UTF-8", budget)
		}
		if strings.Contains(text, "no result fits") {
			continue
		}
		if len(text) > budget {
			t.Fatalf("budget %d: output is %d bytes", budget, len(text))
		}
		if !strings.Contains(text, "share a ") {
			continue
		}
		limit := sharedLimitFromOutput(t, text)
		for _, line := range strings.Split(text, "\n") {
			if !strings.HasPrefix(line, "   Summary: ") {
				continue
			}
			kept := strings.TrimPrefix(line, "   Summary: ")
			markerAt := strings.Index(kept, " … [original ")
			if markerAt < 0 {
				continue
			}
			sawCut = true
			allowed := limit - len(kept[markerAt:])
			if allowed < 0 {
				allowed = 0
			}
			if got := len(kept[:markerAt]); got > allowed {
				t.Fatalf("budget %d: kept %d bytes, allowed %d (limit %d, marker %q)", budget, got, allowed, limit, kept[markerAt:])
			}
		}
	}
	if !sawCut {
		t.Fatal("no budget in [300, 900] produced a cut result")
	}
}

func sharedLimitFromOutput(t *testing.T, text string) int {
	t.Helper()
	const lead = "share a "
	i := strings.Index(text, lead)
	if i < 0 {
		t.Fatalf("output has no shared-limit note:\n%s", text)
	}
	var limit int
	if _, err := fmt.Sscanf(text[i:], lead+"%d-byte limit", &limit); err != nil {
		t.Fatalf("parse shared limit from %q: %v", text[i:], err)
	}
	return limit
}
