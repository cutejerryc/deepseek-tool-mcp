package mcpserver

import (
	"fmt"
	"math"
	"strconv"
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
			items := prepareSearchItems(results, tt.mode, "")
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

func TestPrepareSearchItemsKeepsParagraphs(t *testing.T) {
	results := []deepseek.SearchResult{{
		Title:   "A",
		Summary: "\n first line\r\nsecond line \n",
		Content: "\r\nFirst paragraph.\r\n\r\nSecond paragraph.\r\n",
	}}

	summary := prepareSearchItems(results, showSummary, "")
	if want := "first line\nsecond line"; summary[0].Text != want {
		t.Errorf("summary text = %q, want %q", summary[0].Text, want)
	}

	excerpt := prepareSearchItems(results, showExcerpt, "")
	if excerpt[0].Label != "Excerpt" {
		t.Errorf("excerpt label = %q, want %q", excerpt[0].Label, "Excerpt")
	}
	if want := "First paragraph.\n\nSecond paragraph."; excerpt[0].Text != want {
		t.Errorf("excerpt text = %q, want %q", excerpt[0].Text, want)
	}
}

func TestPrepareSearchItemsPassage(t *testing.T) {
	results := []deepseek.SearchResult{{
		Title:   "A",
		Snippet: "snip",
		Summary: "sum",
		Content: "intro\n\nthe install step is here\n",
	}}

	ps := prepareSearchItems(results, showPassage, "install")
	if ps[0].Label != "Passage" {
		t.Errorf("label = %q, want %q", ps[0].Label, "Passage")
	}
	if want := "the install step is here"; ps[0].Text != want {
		t.Errorf("text = %q, want %q", ps[0].Text, want)
	}
	if want := "   Snippet: snip\n"; ps[0].Before != want {
		t.Errorf("Before = %q, want %q", ps[0].Before, want)
	}

	// No lexical hit falls back to the body opening.
	excerpt := prepareSearchItems(results, showPassage, "zzz")
	if excerpt[0].Label != "Excerpt" {
		t.Errorf("no-match label = %q, want %q", excerpt[0].Label, "Excerpt")
	}
	if want := "intro\n\nthe install step is here"; excerpt[0].Text != want {
		t.Errorf("no-match text = %q, want %q", excerpt[0].Text, want)
	}

	// An empty body falls back to the summary.
	empty := []deepseek.SearchResult{{Title: "B", Snippet: "snip", Summary: "sum"}}
	fallback := prepareSearchItems(empty, showPassage, "install")
	if fallback[0].Label != "Summary" || fallback[0].Text != "sum" {
		t.Errorf("empty body = (label %q, text %q), want (Summary, sum)", fallback[0].Label, fallback[0].Text)
	}

	// A snippet-only result prints the snippet once, as its text, not also as
	// the Snippet line above it.
	snippetOnly := []deepseek.SearchResult{{Title: "C", Snippet: "snip"}}
	snip := prepareSearchItems(snippetOnly, showPassage, "install")
	if snip[0].Label != "Snippet" || snip[0].Text != "snip" {
		t.Errorf("snippet-only = (label %q, text %q), want (Snippet, snip)", snip[0].Label, snip[0].Text)
	}
	if snip[0].Before != "" {
		t.Errorf("snippet-only Before = %q, want the snippet printed only as the text", snip[0].Before)
	}
}

func TestPrepareSearchItemsPassageSnippetCap(t *testing.T) {
	results := []deepseek.SearchResult{{
		Title:   "A",
		Snippet: strings.Repeat("截", 300),
		Content: "body\n",
	}}

	items := prepareSearchItems(results, showPassage, "none")
	before := items[0].Before
	const lead = "   Snippet: "
	if !strings.HasPrefix(before, lead) || !strings.HasSuffix(before, "\n") {
		t.Fatalf("Before = %q, want a single Snippet line", before)
	}
	if got, max := len(before), len(lead)+snippetMaxBytes+1; got > max {
		t.Errorf("Before is %d bytes, want at most %d", got, max)
	}
	if !utf8.ValidString(before) {
		t.Errorf("Before is not valid UTF-8: %q", before)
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

	// The long URL is capped at maxURLBytes, so the budget is lower than
	// before the cap to keep the third result from fitting.
	text := formatSearchResult("q", 3, items, 1200)
	if len(text) > 1200 {
		t.Errorf("formatted text is %d bytes, over the 1200-byte budget", len(text))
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

func TestSearchItemsCapLongTitleAndURL(t *testing.T) {
	title := strings.Repeat("T", 5000)
	const prefix = "https://example.com/"
	url := prefix + strings.Repeat("a", 5000-len(prefix))
	items := []searchItem{{
		Rank:      1,
		Title:     title,
		URL:       url,
		Authority: -1,
		Label:     "Summary",
		Text:      "body",
	}}

	text := formatSearchResult("q", 1, items, 3000)
	if len(text) > 3000 {
		t.Fatalf("formatted text is %d bytes, over the 3000-byte budget", len(text))
	}
	if strings.Contains(text, title) {
		t.Errorf("formatted text prints the unclipped title")
	}
	if want := strings.Repeat("T", maxLabelBytes) + ellipsis; !strings.Contains(text, want) {
		t.Errorf("formatted text missing the clipped title %q:\n%s", want, text)
	}
	if strings.Contains(text, url) {
		t.Errorf("formatted text prints the unclipped URL")
	}
	marker := "… (+" + strconv.Itoa(len(url)-maxURLBytes) + " bytes)"
	if !strings.Contains(text, marker) {
		t.Errorf("formatted text missing the URL cap marker %q:\n%s", marker, text)
	}
	if !strings.Contains(text, "body") {
		t.Errorf("formatted text dropped the result:\n%s", text)
	}
}

func TestFormatSearchResultCountsSnippetBefore(t *testing.T) {
	results := []deepseek.SearchResult{{
		Title:   "A",
		URL:     "https://a.example",
		Snippet: "the engine snippet",
		Content: "install " + strings.Repeat("step ", 500),
	}}
	items := prepareSearchItems(results, showPassage, "install")
	if items[0].Before == "" {
		t.Fatal("prepared item has no Snippet line")
	}

	const budget = 900
	text := formatSearchResult("install", 1, items, budget)
	if len(text) > budget {
		t.Errorf("formatted text is %d bytes, over the %d-byte budget:\n%s", len(text), budget, text)
	}
	if !strings.Contains(text, "   Snippet: the engine snippet") {
		t.Errorf("formatted text dropped the Snippet line:\n%s", text)
	}
	if !strings.Contains(text, "   Passage: ") {
		t.Errorf("formatted text has no Passage line:\n%s", text)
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
// bytes for each cut text. The text kept must never exceed the shared limit,
// even when that limit is smaller than the ellipsis that cutText appends.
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
			variable := strings.TrimPrefix(line, "   Summary: ")
			keptLen := -1
			if i := strings.Index(variable, " … [original "); i >= 0 {
				keptLen = i
			} else if i := strings.Index(variable, " [original "); i >= 0 {
				// Hard cuts drop the marker's leading ellipsis, so the kept
				// text ends where the marker's bracket section starts.
				keptLen = i
			}
			if keptLen < 0 {
				continue
			}
			sawCut = true
			allowed := limit
			if allowed < 0 {
				allowed = 0
			}
			if keptLen > allowed {
				t.Fatalf("budget %d: kept %d bytes, allowed %d (limit %d)", budget, keptLen, allowed, limit)
			}
		}
	}
	if !sawCut {
		t.Fatal("no budget in [300, 900] produced a cut result")
	}
}

func TestCutSearchTextAvoidsDoubleEllipsis(t *testing.T) {
	text := strings.Repeat("x", 100)
	got := cutSearchText(text, 40)
	if n := strings.Count(got, ellipsis); n != 1 {
		t.Errorf("cut text contains %d ellipses, want 1: %q", n, got)
	}
	if !strings.HasSuffix(got, " [original 100 bytes]") {
		t.Errorf("cut text has no marker: %q", got)
	}
	if want := 40 + len(" [original 100 bytes]"); len(got) != want {
		t.Errorf("cut text is %d bytes, want %d: %q", len(got), want, got)
	}
}

// TestFormatSearchResultAllocationUsesLimitPlusMarker pins the shared
// allocation: every cut result keeps up to L bytes of text and then its marker
// on top of those L bytes.
func TestFormatSearchResultAllocationUsesLimitPlusMarker(t *testing.T) {
	texts := []string{
		strings.Repeat("a", 100),
		strings.Repeat(".", 200),
		strings.Repeat(".", 300),
	}
	items := make([]searchItem, len(texts))
	empty := make([]searchItem, len(texts))
	for i, text := range texts {
		items[i] = searchItem{
			Rank:      i + 1,
			Title:     "T",
			URL:       "https://a.example",
			Authority: -1,
			Label:     "Summary",
			Text:      text,
		}
		empty[i] = items[i]
		empty[i].Label, empty[i].Text = "", ""
	}

	// Dots end a sentence at every position, so cut texts keep exactly L bytes
	// and need no ellipsis. The extra 560 bytes leave the 100-byte text intact
	// and cut the 200 and 300-byte texts.
	budget := len(formatSearchResult("q", 3, empty, 100000)) + 560
	text := formatSearchResult("q", 3, items, budget)
	if len(text) > budget {
		t.Fatalf("output is %d bytes, over the %d-byte budget", len(text), budget)
	}
	limit := sharedLimitFromOutput(t, text)
	if limit < 100 || limit >= 200 {
		t.Fatalf("shared limit = %d, want the 100-byte result uncut and the longer two cut", limit)
	}
	if !strings.Contains(text, strings.Repeat("a", 100)) {
		t.Errorf("the 100-byte result should be uncut:\n%s", text)
	}

	cut := 0
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "   Summary: ") {
			continue
		}
		variable := strings.TrimPrefix(line, "   Summary: ")
		if variable == strings.Repeat("a", 100) {
			continue
		}
		markerAt := strings.Index(variable, " … [original ")
		if markerAt < 0 {
			t.Fatalf("cut result has no marker: %q", line)
		}
		cut++
		if got, want := len(variable), limit+len(variable[markerAt:]); got != want {
			t.Errorf("cut result is %d bytes, want limit+marker = %d: %q", got, want, line)
		}
	}
	if cut != 2 {
		t.Errorf("%d results were cut, want 2:\n%s", cut, text)
	}
}

// TestFitSearchPrefixNegativeLimit covers the case where the shared limit
// would go below zero: the two cut markers (24 + 26 = 50 bytes) do not fit the
// 36 bytes left after the fixed lines, so no text can be kept. The prefix must
// be rejected rather than rendered over avail; dropping the lowest-ranked
// result is the fallback.
func TestFitSearchPrefixNegativeLimit(t *testing.T) {
	items := []searchItem{
		{Rank: 1, Title: "A", URL: "https://a.example", Authority: -1, Label: "Summary", Text: strings.Repeat("a", 10)},
		{Rank: 2, Title: "B", URL: "https://b.example", Authority: -1, Label: "Summary", Text: strings.Repeat("b", 1000)},
	}
	// 36 bytes are left after the fixed lines: less than the markers need and
	// not enough for text, which drives the unclamped shared limit below zero.
	avail := 36
	for _, item := range items {
		avail += len(searchItemFixed(item)) + 2
	}
	if markers := len(cutMarker(10)) + len(cutMarker(1000)); markers <= 36 {
		t.Fatalf("the two cut markers need %d bytes, want more than the 36-byte area", markers)
	}

	if fit, ok := fitSearchPrefix(items, avail); ok {
		t.Fatalf("fitSearchPrefix accepted a prefix that cannot hold its markers: %+v", fit)
	}

	// The fallback keeps the first result whole and drops the second.
	fit := fitSearchItems(items, avail)
	if fit.kept != 1 || fit.omitted != 1 {
		t.Fatalf("fitSearchItems = %+v, want 1 kept and 1 omitted", fit)
	}
	var b strings.Builder
	for _, item := range items[:fit.kept] {
		b.WriteString(renderSearchItem(item, fit.limit))
	}
	if got := len(b.String()); got > avail {
		t.Errorf("rendered prefix is %d bytes, over the %d-byte area", got, avail)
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
