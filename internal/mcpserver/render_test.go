package mcpserver

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

func TestRenderContentWholeDocumentHasNoFooter(t *testing.T) {
	doc := markdown.Parse("T", "hello\n\nworld\n")
	text, err := renderContent(doc, "https://a.example", 0, 2000, CacheFresh)
	if err != nil {
		t.Fatalf("renderContent: %v", err)
	}
	for _, want := range []string{
		"# T",
		"URL: https://a.example",
		"Bytes 0–13 of 13 (100%)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered text missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Next:") {
		t.Errorf("rendered whole document has a Next line:\n%s", text)
	}
	if strings.Contains(text, "End of document.") {
		t.Errorf("rendered whole document has a footer:\n%s", text)
	}
	if len(text) > 2000 {
		t.Errorf("rendered text is %d bytes, over the 2000-byte budget", len(text))
	}
}

func TestRenderContentFirstPageHasOutlineAndNext(t *testing.T) {
	md := "# One\n\n" + strings.Repeat("a", 300) + "\n\n# Two\n\n" + strings.Repeat("b", 300) + "\n"
	doc := markdown.Parse("", md)

	first, err := renderContent(doc, "https://a.example", 0, 600, CacheFresh)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	for _, want := range []string{"Outline: # One", "· # Two"} {
		if !strings.Contains(first, want) {
			t.Errorf("first page missing %q:\n%s", want, first)
		}
	}
	if !strings.HasSuffix(first, "Next: offset=315.") {
		t.Errorf("first page does not end with the next offset:\n%s", first)
	}
	if len(first) > 600 {
		t.Errorf("first page is %d bytes, over the 600-byte budget", len(first))
	}

	later, err := renderContent(doc, "https://a.example", 315, 600, CacheHit)
	if err != nil {
		t.Fatalf("later page: %v", err)
	}
	if strings.Contains(later, "Outline:") {
		t.Errorf("continuation page has an outline:\n%s", later)
	}
	if !strings.HasSuffix(later, "End of document.") {
		t.Errorf("continuation page does not end the document:\n%s", later)
	}
}

func TestRenderContentOffsetAtEnd(t *testing.T) {
	md := "# One\n\n" + strings.Repeat("a", 300) + "\n\n# Two\n\n" + strings.Repeat("b", 300) + "\n"
	doc := markdown.Parse("", md)

	text, err := renderContent(doc, "https://a.example", doc.ContentEnd(), 600, CacheHit)
	if err != nil {
		t.Fatalf("renderContent: %v", err)
	}
	if want := "Bytes 617–617 of 617 (100%)"; !strings.Contains(text, want) {
		t.Errorf("rendered text missing %q:\n%s", want, text)
	}
	if !strings.HasSuffix(text, "End of document.") {
		t.Errorf("empty page at the end does not end the document:\n%s", text)
	}
}

func TestRenderContentBudgetTooSmall(t *testing.T) {
	doc := markdown.Parse(strings.Repeat("T", 300), "hello")
	text, err := renderContent(doc, "https://a.example", 0, 200, CacheFresh)
	if err == nil {
		t.Fatalf("renderContent returned %q, want an error", text)
	}
	var tooSmall *BudgetTooSmallError
	if !errors.As(err, &tooSmall) {
		t.Fatalf("renderContent error = %v, want *BudgetTooSmallError", err)
	}
	if tooSmall.Budget != 200 {
		t.Errorf("BudgetTooSmallError.Budget = %d, want 200", tooSmall.Budget)
	}
	if !strings.HasPrefix(err.Error(), "Budget 200 bytes is too small") {
		t.Errorf("error text = %q, want the BudgetTooSmallError message", err)
	}
}

func TestRenderContentWalkNeverExceedsBudgetOrLosesText(t *testing.T) {
	md := "# 标题\n\n" + strings.Repeat("这是一段中文正文。", 200) + "\n\n```go\nfunc a() {\n\n}\n```\n\n" +
		"| a | b |\n|---|---|\n| 1 | 2 |\n\n" + strings.Repeat("x", 1500) + "\n\n## 第二节\n\n尾段\n"
	doc := markdown.Parse("", md)
	total := doc.ContentEnd()

	for _, budget := range []int{2000, 2111, 3000, 5000} {
		t.Run(fmt.Sprintf("budget %d", budget), func(t *testing.T) {
			var walked strings.Builder
			offset := 0
			for pages := 1; ; pages++ {
				if pages > 100 {
					t.Fatalf("offset %d: more than 100 pages", offset)
				}
				text, err := renderContent(doc, "https://a.example", offset, budget, CacheFresh)
				if err != nil {
					t.Fatalf("offset %d: %v", offset, err)
				}
				if len(text) > budget {
					t.Fatalf("offset %d: page is %d bytes, over the %d-byte budget", offset, len(text), budget)
				}
				if !utf8.ValidString(text) {
					t.Fatalf("offset %d: page is not valid UTF-8", offset)
				}

				m := bytesLineRE.FindStringSubmatch(text)
				if m == nil {
					t.Fatalf("offset %d: page has no Bytes line:\n%s", offset, text)
				}
				start := mustAtoi(t, m[1])
				end := mustAtoi(t, m[2])
				if start != offset {
					t.Fatalf("page header starts at %d, want the requested offset %d:\n%s", start, offset, text)
				}
				if got := mustAtoi(t, m[3]); got != total {
					t.Errorf("page header total = %d, want %d", got, total)
				}

				// The body between the two rules is Page.Text: md[start:end]
				// with its outer newlines removed. A page that starts on a
				// blank line loses that leading newline too, so both ends are
				// trimmed.
				if body, want := textBetweenRules(t, text), strings.Trim(md[start:end], "\n"); body != want {
					t.Fatalf("body of the page at %d does not match md[%d:%d]:\ngot:\n%q\nwant:\n%q", offset, start, end, body, want)
				}
				walked.WriteString(md[start:end])

				if strings.HasSuffix(text, "End of document.") {
					break
				}
				next, ok := nextOffsetFromPage(text)
				if !ok {
					t.Fatalf("offset %d: page continues but has no Next line:\n%s", offset, text)
				}
				if next != end {
					t.Fatalf("page Next offset = %d, want its end %d:\n%s", next, end, text)
				}
				offset = next
			}
			if got, want := walked.String(), md[:total]; got != want {
				t.Errorf("walked content is %d bytes, want md[:%d] (%d bytes)", len(got), total, len(want))
			}
		})
	}
}

var (
	bytesLineRE = regexp.MustCompile(`Bytes (\d+)–(\d+) of (\d+) \(\d+%\)`)
	nextLineRE  = regexp.MustCompile(`Next: offset=(\d+)\.$`)
)

func TestRenderContentCapsTitleLine(t *testing.T) {
	// 329 bytes with a rune straddling the 300-byte cap.
	title := strings.Repeat("a", 299) + strings.Repeat("题", 10)
	doc := markdown.Parse(title, "body\n")

	text, err := renderContent(doc, "https://a.example", 0, 2000, CacheFresh)
	if err != nil {
		t.Fatalf("renderContent: %v", err)
	}
	line, _, ok := strings.Cut(text, "\n")
	if !ok {
		t.Fatalf("rendered text has no newline:\n%s", text)
	}
	if len(line) > 306 {
		t.Errorf("title line is %d bytes, want at most 306: %q", len(line), line)
	}
	if !utf8.ValidString(line) {
		t.Errorf("title line is not valid UTF-8: %q", line)
	}
	if !strings.HasPrefix(line, "# ") {
		t.Errorf("title line = %q, want a heading", line)
	}
	if len(line) >= len("# "+title) {
		t.Errorf("title line is not capped: %d bytes", len(line))
	}
}

func TestRenderContentNeedIsEnough(t *testing.T) {
	pageDoc := markdown.Parse("", "# One\n\n"+strings.Repeat("a", 300)+"\n\n# Two\n\n"+strings.Repeat("b", 300)+"\n")
	tests := []struct {
		name      string
		doc       *markdown.Doc
		offset    int
		maxBudget int
	}{
		{"first page with outline", pageDoc, 0, 250},
		{"continuation page on a blank line", pageDoc, 315, 250},
		{"split page", markdown.Parse("S", strings.Repeat("z", 400)+"\n"), 0, 250},
		{"cjk content", markdown.Parse("", strings.Repeat("这是一段中文正文。", 100)), 0, 200},
		{"next offset wider than the budget", markdown.Parse("L", strings.Repeat("x", 20000)), 1200, 250},
		{"empty document", markdown.Parse("E", ""), 0, 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkNeedIsEnough(t, tt.doc, tt.offset, tt.maxBudget)
		})
	}
}

// checkNeedIsEnough sweeps small budgets and checks the budget contract: a
// BudgetTooSmallError's Need must render a page with body text, and no page may
// claim the end of the document before the content end.
func checkNeedIsEnough(t *testing.T, doc *markdown.Doc, offset, maxBudget int) {
	t.Helper()
	const url = "https://a.example"
	total := doc.ContentEnd()
	for budget := 1; budget <= maxBudget; budget++ {
		text, err := renderContent(doc, url, offset, budget, CacheFresh)
		if err == nil {
			if len(text) > budget {
				t.Fatalf("budget %d: page is %d bytes", budget, len(text))
			}
			if !utf8.ValidString(text) {
				t.Fatalf("budget %d: page is not valid UTF-8", budget)
			}
			if strings.HasSuffix(text, "End of document.") && offset < total {
				t.Fatalf("budget %d: page claims the end at offset %d of %d:\n%s", budget, offset, total, text)
			}
			continue
		}
		var tooSmall *BudgetTooSmallError
		if !errors.As(err, &tooSmall) {
			t.Fatalf("budget %d: error = %v, want *BudgetTooSmallError", budget, err)
		}
		if tooSmall.Need <= budget {
			t.Fatalf("budget %d: Need = %d, want a larger budget", budget, tooSmall.Need)
		}
		retry, err := renderContent(doc, url, offset, tooSmall.Need, CacheFresh)
		if err != nil {
			t.Fatalf("budget %d: retry at Need %d: %v", budget, tooSmall.Need, err)
		}
		if len(retry) > tooSmall.Need {
			t.Fatalf("budget %d: retry at Need %d is %d bytes", budget, tooSmall.Need, len(retry))
		}
		if body := textBetweenRules(t, retry); body == "" {
			t.Fatalf("budget %d: retry at Need %d has no body:\n%s", budget, tooSmall.Need, retry)
		}
	}
}

// textBetweenRules returns the page body between the two "---" rules with the
// blank lines around it removed.
func textBetweenRules(t *testing.T, text string) string {
	t.Helper()
	const open = "\n---\n\n"
	i := strings.Index(text, open)
	if i < 0 {
		t.Fatalf("page has no opening rule:\n%s", text)
	}
	rest := text[i+len(open):]
	j := strings.LastIndex(rest, "\n\n---")
	if j < 0 {
		t.Fatalf("page has no closing rule:\n%s", text)
	}
	return strings.Trim(rest[:j], "\n")
}

// nextOffsetFromPage parses the Next offset at the end of a page.
func nextOffsetFromPage(text string) (int, bool) {
	m := nextLineRE.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return n
}

func TestRenderOutline(t *testing.T) {
	md := "# A\n\ntext\n\n## B\n\nmore\n\n# C\n\nx\n"
	text, err := renderOutline(markdown.Parse("T", md), "https://a.example", 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderOutline: %v", err)
	}
	for _, want := range []string{
		"# T",
		"Bytes: 30 | Lines: 11 | Headings: 3",
		"- # A [0–23] 0.0 KB L1",
		"  - ## B [11–23] 0.0 KB L5",
		"- # C [23–30] 0.0 KB L9",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered outline missing %q:\n%s", want, text)
		}
	}
	if !strings.HasSuffix(text, "Start reading at a byte offset: offset=0.") {
		t.Errorf("rendered outline does not end with the offset line:\n%s", text)
	}
}

func TestRenderOutlineTruncatesKeepingFooter(t *testing.T) {
	var md strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&md, "## H%d\n\n", i)
	}
	doc := markdown.Parse("", md.String())

	text, err := renderOutline(doc, "https://a.example", 300, CacheFresh)
	if err != nil {
		t.Fatalf("renderOutline: %v", err)
	}
	if len(text) > 300 {
		t.Errorf("rendered outline is %d bytes, over the 300-byte budget:\n%s", len(text), text)
	}
	m := regexp.MustCompile(`\(\+(\d+) more headings not shown`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("rendered outline has no truncation note:\n%s", text)
	}
	more := mustAtoi(t, m[1])
	if more < 1 {
		t.Errorf("truncation note says %d more headings, want at least 1:\n%s", more, text)
	}
	if want := fmt.Sprintf("Start reading at a byte offset: offset=%d.", 7*(10-more)); !strings.HasSuffix(text, want) {
		t.Errorf("rendered outline does not end with %q:\n%s", want, text)
	}
}

func TestRenderOutlineBudgetTooSmall(t *testing.T) {
	var md strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&md, "## H%d\n\n", i)
	}
	text, err := renderOutline(markdown.Parse("", md.String()), "https://a.example", 120, CacheFresh)
	if err == nil {
		t.Fatalf("renderOutline returned %q, want an error", text)
	}
	var tooSmall *BudgetTooSmallError
	if !errors.As(err, &tooSmall) {
		t.Fatalf("renderOutline error = %v, want *BudgetTooSmallError", err)
	}
	if tooSmall.Budget != 120 {
		t.Errorf("BudgetTooSmallError.Budget = %d, want 120", tooSmall.Budget)
	}
}

func TestRenderOutlineWithoutHeadings(t *testing.T) {
	text, err := renderOutline(markdown.Parse("", "para one\n\npara two\n\n"), "https://a.example", 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderOutline: %v", err)
	}
	for _, want := range []string{
		"No headings in this page.",
		"[0–9] para one",
		"[10–19] para two",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered outline missing %q:\n%s", want, text)
		}
	}
}
