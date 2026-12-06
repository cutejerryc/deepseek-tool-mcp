package mcpserver

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"
	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

// searchTextMode selects the variable text rendered for each search result.
type searchTextMode int

const (
	showSummary searchTextMode = iota // Summary, falling back to Snippet when empty
	showExcerpt                       // body opening, replacing Summary
	showPassage                       // passage matching the question, with the Snippet above it
)

// searchItem is one result in a formatted search response.
type searchItem struct {
	Rank        int
	Title, URL  string
	Site, Date  *string
	Authority   int
	Score       float64
	Before      string // fixed line printed above Text; "" when unused
	Label, Text string // Label is "Summary", "Snippet", "Excerpt" or "Passage"; Text is the single variable text
}

// prepareSearchItems converts API results into the items formatSearchResult
// renders. Each item carries at most one variable text segment. question
// focuses showPassage items on the passage that matches it best.
func prepareSearchItems(results []deepseek.SearchResult, mode searchTextMode, question string) []searchItem {
	items := make([]searchItem, len(results))
	for i, r := range results {
		item := searchItem{
			Rank:      i + 1,
			Title:     r.Title,
			URL:       r.URL,
			Site:      r.SiteName,
			Date:      r.Date,
			Authority: r.Authority,
			Score:     r.RerankScore,
		}
		var label, text string
		switch mode {
		case showExcerpt:
			label, text = "Excerpt", cleanBlock(r.Content)
		case showPassage:
			label, text, item.Before = preparePassageItem(r, question)
		default:
			label, text = "Summary", cleanBlock(r.Summary)
		}
		if text == "" {
			// The fallback snippet becomes the item's text; a Snippet line
			// above it would print the same text twice.
			label, text = "Snippet", cleanBlock(r.Snippet)
			item.Before = ""
		}
		if text == "" {
			label = ""
		}
		item.Label, item.Text = label, text
		items[i] = item
	}
	return items
}

// preparePassageItem picks the part of one search result to show when the
// caller focuses on a question: the Snippet line, then the best-matching
// passage as "Passage" or, when nothing matches lexically, the body opening as
// "Excerpt".
func preparePassageItem(r deepseek.SearchResult, question string) (label, text, before string) {
	if snippet := cleanInline(r.Snippet); snippet != "" {
		before = "   Snippet: " + truncateBytes(snippet, snippetMaxBytes) + "\n"
	}
	body := cleanBlock(r.Content)
	if body == "" {
		return "Summary", cleanBlock(r.Summary), before
	}
	doc := markdown.Parse(r.Title, body)
	if passages := doc.RankPassages(0, doc.ContentEnd(), question, 1); len(passages) > 0 {
		return "Passage", body[passages[0].Start:passages[0].End], before
	}
	return "Excerpt", body, before
}

// sharedLimit returns the per-result text limit that fits budget, or
// math.MaxInt when every text already fits. markers holds the byte size of the
// cut marker that will follow each text.
func sharedLimit(lengths, markers []int, budget int) int {
	if len(lengths) == 0 {
		return math.MaxInt
	}

	total := 0
	for _, length := range lengths {
		total += length
	}
	if total <= budget {
		return math.MaxInt
	}

	order := make([]int, len(lengths))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		return lengths[order[a]] > lengths[order[b]]
	})

	uncut := total
	cutMarkers := 0
	for j := 1; j <= len(order); j++ {
		idx := order[j-1]
		uncut -= lengths[idx]
		cutMarkers += markerSize(markers, idx)

		limit := (budget - uncut - cutMarkers) / j
		// The j longest texts share the remaining budget. This split works
		// only when the limit still covers every text left uncut.
		if j == len(order) || limit >= lengths[order[j]] {
			return limit
		}
	}
	return 0
}

func markerSize(markers []int, i int) int {
	if i < len(markers) {
		return markers[i]
	}
	return 0
}

// searchFit describes how many results fit into an item area of avail bytes.
type searchFit struct {
	kept    int // number of leading results that are rendered
	cut     int // number of rendered results whose text is cut
	omitted int // number of results dropped to fit
	limit   int // shared text limit; math.MaxInt when nothing is cut
}

// fitSearchItems keeps the longest prefix of items whose fixed parts,
// variable texts and markers fit in avail bytes.
func fitSearchItems(items []searchItem, avail int) searchFit {
	for kept := len(items); kept > 0; kept-- {
		if fit, ok := fitSearchPrefix(items[:kept], avail); ok {
			fit.omitted = len(items) - kept
			return fit
		}
	}
	return searchFit{omitted: len(items)}
}

func fitSearchPrefix(items []searchItem, avail int) (searchFit, bool) {
	lengths := make([]int, len(items))
	markers := make([]int, len(items))
	fixedSum := 0
	minimum := 0
	for i, item := range items {
		fixed := len(searchItemFixed(item))
		if item.Text == "" {
			fixedSum += fixed
			continue
		}
		fixedSum += fixed + 2 // newline after the text line plus the blank line
		lengths[i] = len(item.Text)
		markers[i] = len(cutMarker(len(item.Text)))
		// A text either fits whole or is cut down to no text plus its marker,
		// so reserve the smaller of the two possible variable parts.
		minimum += min(lengths[i], markers[i])
	}
	if fixedSum+minimum > avail {
		return searchFit{}, false
	}

	limit := sharedLimit(lengths, markers, avail-fixedSum)
	if limit < 0 {
		limit = 0 // a cut text keeps no text; only its marker must fit
	}

	need := fixedSum
	cut := 0
	for i, length := range lengths {
		if length == 0 {
			continue
		}
		if length <= limit {
			need += length
			continue
		}
		cut++
		// A cut text keeps at most limit bytes and is followed by its marker.
		need += limit + markers[i]
	}
	if need > avail {
		return searchFit{}, false
	}
	return searchFit{kept: len(items), cut: cut, limit: limit}, true
}

// formatSearchResult renders search results within budget bytes. All variable
// texts share one limit; the lowest-ranked results are dropped only when their
// fixed lines cannot fit.
func formatSearchResult(query string, requested int, items []searchItem, budget int) string {
	var header strings.Builder
	header.WriteString("DeepSeek supplementary web search\n")
	fmt.Fprintf(&header, "Query: %s\n", cleanInline(query))
	fmt.Fprintf(&header, "Requested: %d | Returned: %d\n\n", requested, len(items))
	head := header.String()

	if len(items) == 0 {
		return head + "No results. Broaden the query, remove site:/after: filters, or retry with fewer operators."
	}

	// The footer depends on how many results are cut or dropped, so grow it
	// until a pass fits together with its own notes.
	var fit searchFit
	footer := ""
	for {
		slack := 0
		if footer == "" {
			slack = 2 // the final item's two trailing newlines are trimmed
		}
		fit = fitSearchItems(items, budget-len(head)-len(footer)+slack)
		next := searchFooter(fit)
		if len(next) <= len(footer) {
			footer = next
			break
		}
		footer = next
	}

	if fit.kept == 0 {
		return head + fmt.Sprintf("Note: no result fits in %d bytes; raise max_bytes.", budget)
	}

	var b strings.Builder
	b.WriteString(head)
	for _, item := range items[:fit.kept] {
		b.WriteString(renderSearchItem(item, fit.limit))
	}
	b.WriteString(footer)
	return strings.TrimRight(b.String(), "\n")
}

func searchFooter(fit searchFit) string {
	notes := make([]string, 0, 2)
	if fit.cut > 0 {
		notes = append(notes, fmt.Sprintf("Note: results share a %d-byte limit for page text; %d result(s) were cut. Need full text? Call deepseek_fetch on a URL.", fit.limit, fit.cut))
	}
	if fit.omitted > 0 {
		notes = append(notes, fmt.Sprintf("Note: %d lower-ranked result(s) omitted to fit; lower count or raise max_bytes.", fit.omitted))
	}
	return strings.Join(notes, "\n")
}

func renderSearchItem(item searchItem, limit int) string {
	fixed := searchItemFixed(item)
	if item.Text == "" {
		return fixed
	}
	return fixed + cutSearchText(item.Text, limit) + "\n\n"
}

// searchItemFixed renders everything in an item except its variable text. For
// an item with text the result ends with the "Label: " prefix and the caller
// appends the text; otherwise it ends with the blank line after the item.
func searchItemFixed(item searchItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d. %s\n", item.Rank, clipPath(display(item.Title, "(untitled)"), maxLabelBytes))
	fmt.Fprintf(&b, "   URL: %s\n", headerURL(item.URL))

	meta := make([]string, 0, 4)
	if item.Site != nil && strings.TrimSpace(*item.Site) != "" {
		meta = append(meta, "Site: "+cleanInline(*item.Site))
	}
	if item.Date != nil && strings.TrimSpace(*item.Date) != "" {
		meta = append(meta, "Published: "+cleanInline(*item.Date))
	}
	meta = append(meta, "Authority: "+authorityLabel(item.Authority))
	meta = append(meta, fmt.Sprintf("Score: %.2f", item.Score))
	fmt.Fprintf(&b, "   %s\n", strings.Join(meta, " | "))

	if item.Text != "" {
		if item.Before != "" {
			b.WriteString(item.Before)
		}
		fmt.Fprintf(&b, "   %s: ", item.Label)
	} else {
		b.WriteString("\n")
	}
	return b.String()
}

func cutSearchText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	marker := cutMarker(len(text))
	kept, _, _, _ := cutText(text, limit)
	if strings.HasSuffix(kept, ellipsis) {
		marker = strings.TrimPrefix(marker, " "+ellipsis)
	}
	return kept + marker
}

func cutMarker(orig int) string {
	return fmt.Sprintf(" … [original %d bytes]", orig)
}

func authorityLabel(authority int) string {
	switch {
	case authority < 0:
		return "unknown"
	case authority >= 3:
		return fmt.Sprintf("%d/4 (high)", authority)
	default:
		return fmt.Sprintf("%d/4", authority)
	}
}

func display(v, fallback string) string {
	v = cleanInline(v)
	if v == "" {
		return fallback
	}
	return v
}

func cleanInline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

// cleanBlock normalizes line endings and trims outer whitespace while keeping
// the line and paragraph breaks inside s.
func cleanBlock(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}
