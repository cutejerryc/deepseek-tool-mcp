package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

// summaryDocument returns the view of a long document with one heading, three
// large paragraphs and two small sections; the Install section contains the
// query "install".
func summaryDocument(t *testing.T) view {
	t.Helper()
	var md strings.Builder
	md.WriteString("# Guide\n\n")
	for i := 0; i < 3; i++ {
		md.WriteString(strings.Repeat("a", 15000))
		md.WriteString("\n\n")
	}
	md.WriteString("## Install\n\ninstall go first\n\n## Usage\n\nrun the server\n")
	v, err := resolveView(markdown.Parse("", md.String()), "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}
	return v
}

func TestRenderSummaryExtractive(t *testing.T) {
	v := summaryDocument(t)

	text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", 18000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	if len(text) > 3000 {
		t.Errorf("summary is %d bytes, over the 3000-byte cap", len(text))
	}
	for _, want := range []string{"Summary (extractive", "Outline:"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary missing %q:\n%s", want, text)
		}
	}

	focused, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 18000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary(focused): %v", err)
	}
	if !strings.Contains(focused, `Matches "install"`) {
		t.Errorf("focused summary missing the matches block:\n%s", focused)
	}
	passageLine := regexp.MustCompile(`^\[\d+–\d+\]`)
	lines := 0
	for _, line := range strings.Split(focused, "\n") {
		if passageLine.MatchString(line) {
			lines++
		}
	}
	if lines == 0 {
		t.Errorf("focused summary shows no passage line:\n%s", focused)
	}
	if lines > 2 {
		t.Errorf("focused summary shows %d passage lines, want at most 2:\n%s", lines, focused)
	}
	if len(focused) > 3000 {
		t.Errorf("focused summary is %d bytes, over the 3000-byte cap", len(focused))
	}

	small, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", 2000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary(small budget): %v", err)
	}
	if len(small) > 2000 {
		t.Errorf("summary at budget 2000 is %d bytes", len(small))
	}
}

func TestRenderSummaryFooterVariants(t *testing.T) {
	tests := []struct {
		name string
		md   string
		want string
	}{
		{
			"heading and more content",
			"# A\n\n" + strings.Repeat("x", 2000),
			`Need detail? Read a section: section="A", continue with offset=1200, or ask question="…".`,
		},
		{
			"heading and no more content",
			"# A\n\nshort\n",
			`Need detail? Read a section: section="A", or ask question="…".`,
		},
		{
			"no heading and more content",
			strings.Repeat("x", 2000),
			`Need detail? Continue with offset=1200, or ask question="…".`,
		},
		{
			"no heading and no more content",
			"short\n",
			`Need detail? Ask question="…".`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := resolveView(markdown.Parse("", tt.md), "")
			if err != nil {
				t.Fatalf("resolveView: %v", err)
			}
			text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", 3000, CacheFresh, nil, engineExtract)
			if err != nil {
				t.Fatalf("renderSummary: %v", err)
			}
			if !strings.HasSuffix(text, tt.want) {
				t.Errorf("summary does not end with %q:\n%s", tt.want, text)
			}
		})
	}
}

func TestRenderSummaryFooterQuotesSectionVerbatim(t *testing.T) {
	const heading = `Using "go run"`
	doc := markdown.Parse("", "## "+heading+"\n\nbody\n")
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}
	text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", 3000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	if want := `section="Using "go run"", or ask question="…".`; !strings.HasSuffix(text, want) {
		t.Errorf("summary does not end with the unescaped section path %q:\n%s", want, text)
	}
	if _, err := doc.ResolveSection(heading); err != nil {
		t.Errorf("ResolveSection(%q): %v", heading, err)
	}
}

// summarySectionFixture has an Install section with no "quasar" in its body or
// heading path, and a later Setup section whose body contains "quasar".
const summarySectionFixture = "# Guide\n\n## Install\n\ninstall go first\n\n## Setup\n\nquasar handles setup\n\n# Reference\n\nreference text\n"

func TestRenderSummarySectionReportsDocumentBytes(t *testing.T) {
	doc := markdown.Parse("", summarySectionFixture)
	part, err := resolveView(doc, "Guide > Install")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}
	if part.to == doc.ContentEnd() {
		t.Fatalf("fixture section ends at the document end (%d), want an earlier section", part.to)
	}
	const question = "quasar"

	// Positive control: the question matches the body of Guide > Setup, so a
	// whole-document summary must show that outside heading path.
	whole, err := renderSummary(context.Background(), documentView(doc), "https://a.example", "", "", question, 3000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("whole-document summary: %v", err)
	}
	if !strings.Contains(whole, "Guide > Setup") {
		t.Fatalf("whole-document summary with %q does not show the outside section path:\n%s", question, whole)
	}

	text, err := renderSummary(context.Background(), part, "https://a.example", "", "", question, 3000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	for _, want := range []string{
		fmt.Sprintf("Bytes: %d", doc.ContentEnd()),
		"Section: Guide > Install",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("section summary missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Guide > Setup") {
		t.Errorf("section summary includes a heading path outside the section:\n%s", text)
	}
	if strings.Contains(text, `Matches "`+question+`"`) {
		t.Errorf("section summary shows a match outside the section:\n%s", text)
	}
}

func TestRenderSummaryCountsExtractedBytes(t *testing.T) {
	md := "# T\n\nintro\n\n## Install\n\ninstall now\n"
	doc := markdown.Parse("", md)
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", 3000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	lead := strings.Trim(md, "\r\n")
	if want := fmt.Sprintf("Summary (extractive, %d bytes)", len(lead)); !strings.Contains(text, want) {
		t.Errorf("summary missing %q:\n%s", want, text)
	}

	focused, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 3000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary(focused): %v", err)
	}
	// The whole document is the lead, and the matching passage is printed again.
	if want := fmt.Sprintf("Summary (extractive, %d bytes)", len(lead)+len("install now")); !strings.Contains(focused, want) {
		t.Errorf("focused summary missing %q:\n%s", want, focused)
	}
}

func TestRenderSummaryMatchesBeforeOutline(t *testing.T) {
	v := summaryDocument(t)
	text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 1000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	if len(text) > 1000 {
		t.Errorf("summary is %d bytes, over the 1000-byte budget", len(text))
	}
	if !strings.Contains(text, `Matches "install"`) {
		t.Errorf("summary dropped the matching passages at a tight budget:\n%s", text)
	}
	if strings.Contains(text, "Outline:") {
		t.Errorf("summary kept the outline at a tight budget:\n%s", text)
	}
}

func TestRenderSummaryTwoMatchesRespectCaps(t *testing.T) {
	var md strings.Builder
	md.WriteString("# Guide\n\n")
	md.WriteString("## Install\n\ninstall " + strings.Repeat("alpha ", 150) + "\n\n")
	md.WriteString("## Setup\n\ninstall " + strings.Repeat("beta ", 150) + "\n")
	doc := markdown.Parse("", md.String())
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	// passageTexts returns the text line after each [start–end] passage label.
	passageTexts := func(t *testing.T, text string) []string {
		t.Helper()
		labelRE := regexp.MustCompile(`^\[\d+–\d+\]`)
		lines := strings.Split(text, "\n")
		var texts []string
		for i := 0; i < len(lines); i++ {
			if !labelRE.MatchString(lines[i]) {
				continue
			}
			if i+1 >= len(lines) {
				t.Fatalf("passage label %q has no text line", lines[i])
			}
			texts = append(texts, lines[i+1])
		}
		return texts
	}

	large, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 18000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary(budget 18000): %v", err)
	}
	capped, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 3000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary(budget 3000): %v", err)
	}
	if large != capped {
		t.Errorf("budget 3000 and 18000 summaries differ:\n3000:\n%s\n18000:\n%s", capped, large)
	}
	if len(capped) > 3000 {
		t.Errorf("summary is %d bytes, over the 3000-byte cap", len(capped))
	}
	texts := passageTexts(t, capped)
	if len(texts) != 2 {
		t.Errorf("summary shows %d matching passages, want 2:\n%s", len(texts), capped)
	}
	for i, text := range texts {
		if len(text) > summaryPassageCap {
			t.Errorf("passage %d is %d bytes, over the %d-byte cap", i, len(text), summaryPassageCap)
		}
	}

	// A tighter budget drops one passage; the remaining one still gets the
	// 300-byte minimum.
	tight, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 800, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary(budget 800): %v", err)
	}
	if len(tight) > 800 {
		t.Errorf("summary is %d bytes, over the 800-byte budget", len(tight))
	}
	tightTexts := passageTexts(t, tight)
	if len(tightTexts) >= len(texts) {
		t.Errorf("summary at budget 800 shows %d passages, want fewer than %d", len(tightTexts), len(texts))
	}
	if len(tightTexts) == 0 {
		t.Fatalf("summary at budget 800 shows no passage:\n%s", tight)
	}
	for i, text := range tightTexts {
		if len(text) < passageMinBytes {
			t.Errorf("passage %d is %d bytes, want at least %d", i, len(text), passageMinBytes)
		}
	}
}

func TestRenderSummaryMatchesUseFullQuestion(t *testing.T) {
	doc := markdown.Parse("", "## Install\n\ninstall go first\n")
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}
	// The matching word sits after the 200-byte echo cap; ranking must still
	// use the whole question.
	question := strings.Repeat("x", 220) + " install"
	text, err := renderSummary(context.Background(), v, "https://a.example", "", "", question, 3000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	var line string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, `Matches "`) {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatalf("summary has no matches block; the full question was not ranked:\n%s", text)
	}
	echo, _, _ := strings.Cut(strings.TrimPrefix(line, `Matches "`), `":`)
	if want := strings.Repeat("x", maxEchoBytes); echo != want {
		t.Errorf("matches echo = %q, want the first %d bytes of the question", echo, maxEchoBytes)
	}
	if !strings.Contains(text, "install go first") {
		t.Errorf("summary does not show the passage matching the question beyond byte %d:\n%s", maxEchoBytes, text)
	}
}

func TestRenderSummaryNeedIsEnough(t *testing.T) {
	for _, question := range []string{"", "install"} {
		t.Run("question "+question, func(t *testing.T) {
			v := summaryDocument(t)
			prevNeed := 0
			for budget := 1; budget <= 400; budget++ {
				text, err := renderSummary(context.Background(), v, "https://a.example", "", "", question, budget, CacheFresh, nil, engineExtract)
				if err == nil {
					if len(text) > budget {
						t.Fatalf("budget %d: summary is %d bytes", budget, len(text))
					}
					if !utf8.ValidString(text) {
						t.Fatalf("budget %d: summary is not valid UTF-8", budget)
					}
					continue
				}
				var tooSmall *BudgetTooSmallError
				if !errors.As(err, &tooSmall) {
					t.Fatalf("budget %d: error = %v, want *BudgetTooSmallError", budget, err)
				}
				if tooSmall.Budget != budget {
					t.Errorf("budget %d: BudgetTooSmallError.Budget = %d", budget, tooSmall.Budget)
				}
				if tooSmall.Need <= budget {
					t.Fatalf("budget %d: Need = %d, want a larger budget", budget, tooSmall.Need)
				}
				if prevNeed != 0 && tooSmall.Need != prevNeed {
					t.Errorf("budget %d: Need = %d, want the stable %d", budget, tooSmall.Need, prevNeed)
				}
				prevNeed = tooSmall.Need

				retry, err := renderSummary(context.Background(), v, "https://a.example", "", "", question, tooSmall.Need, CacheFresh, nil, engineExtract)
				if err != nil {
					t.Fatalf("budget %d: retry at Need %d: %v", budget, tooSmall.Need, err)
				}
				if len(retry) != tooSmall.Need {
					t.Errorf("budget %d: retry at Need %d is %d bytes, want the minimal layout", budget, tooSmall.Need, len(retry))
				}
				if !strings.Contains(retry, "Summary (extractive, 0 bytes)") {
					t.Errorf("budget %d: retry at Need %d is not the minimal layout:\n%s", budget, tooSmall.Need, retry)
				}
				for _, unwanted := range []string{"Matches ", "Outline:"} {
					if strings.Contains(retry, unwanted) {
						t.Errorf("budget %d: retry at Need %d contains %q:\n%s", budget, tooSmall.Need, unwanted, retry)
					}
				}
			}
		})
	}
}

func TestRenderSummaryNeedRetryableWithLongHeader(t *testing.T) {
	// A URL at the header cap, a title at the title cap and a long saved-file
	// line make the fixed header larger than summaryMaxBytes; the failing
	// model adds its fallback note on top. Every advertised Need must render
	// when retried at Need, even when Need is above the normal cap.
	longURL := "https://example.com/" + strings.Repeat("a", maxURLBytes)
	longExtra := "Saved: " + strings.Repeat("p", 2000) + " (123 bytes, 4 lines). Read or grep it with local tools for the complete text."
	doc := markdown.Parse(strings.Repeat("t", maxTitleBytes), strings.Repeat("body text. ", 400))
	v := documentView(doc)
	sum := &limitedFakeSummarizer{
		fakeSummarizer: &fakeSummarizer{model: "fake-model", err: errors.New(strings.Repeat("e", maxErrorBytes))},
		limit:          20,
	}

	tooSmallSeen := 0
	for _, budget := range []int{1, 1000, 2000, summaryMaxBytes - 1, summaryMaxBytes, 18000} {
		text, err := renderSummary(context.Background(), v, longURL, "", longExtra, "", budget, CacheFresh, sum, engineLLM)
		if err == nil {
			if len(text) > budget {
				t.Fatalf("budget %d: summary is %d bytes, over the caller's budget", budget, len(text))
			}
			if !utf8.ValidString(text) {
				t.Fatalf("budget %d: summary is not valid UTF-8", budget)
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
		tooSmallSeen++
		retry, err := renderSummary(context.Background(), v, longURL, "", longExtra, "", tooSmall.Need, CacheFresh, sum, engineLLM)
		if err != nil {
			t.Fatalf("budget %d: retry at Need %d: %v", budget, tooSmall.Need, err)
		}
		if len(retry) > tooSmall.Need {
			t.Fatalf("budget %d: retry at Need %d is %d bytes", budget, tooSmall.Need, len(retry))
		}
		if !utf8.ValidString(retry) {
			t.Fatalf("budget %d: retry at Need %d is not valid UTF-8", budget, tooSmall.Need)
		}
		if !strings.Contains(retry, "Summary (extractive") {
			t.Fatalf("budget %d: retry at Need %d is not the extractive fallback:\n%s", budget, tooSmall.Need, retry)
		}
	}
	if tooSmallSeen == 0 {
		t.Fatal("no budget was too small; the retry assertions never ran")
	}
}

func TestRenderSummaryContinueOffsetFollowsPrintedLead(t *testing.T) {
	const url = "https://a.example"
	md := strings.Repeat("x", 5000)
	doc := markdown.Parse("", md)
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	text, err := renderSummary(context.Background(), v, url, "", "", "", 1000, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	// With no question and no headings the summary is header, lead and footer.
	parts := strings.Split(text, "\n\n")
	if len(parts) != 3 {
		t.Fatalf("summary has %d blocks, want header, lead and footer:\n%s", len(parts), text)
	}
	lead := parts[1]
	m := regexp.MustCompile(`Continue with offset=(\d+)`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("summary has no continue hint:\n%s", text)
	}
	offset := mustAtoi(t, m[1])
	if want := len(strings.TrimSuffix(lead, ellipsis)); offset != want {
		t.Errorf("continue offset = %d, want the end of the printed lead %d", offset, want)
	}
	if offset >= summaryLeadBytes {
		t.Errorf("continue offset = %d, want it before the lead page end %d", offset, summaryLeadBytes)
	}

	cont, err := renderContent(documentView(doc), url, "", "", offset, 1000, CacheFresh)
	if err != nil {
		t.Fatalf("continue at %d: %v", offset, err)
	}
	body := textBetweenRules(t, cont)
	if body == "" {
		t.Fatalf("continue page at %d has no body:\n%s", offset, cont)
	}
	if got, want := body, md[offset:offset+len(body)]; got != want {
		t.Errorf("continue page body does not start at the printed lead end %d:\n got %q\nwant %q", offset, got, want)
	}
}

func TestRenderSummaryContinueOffsetAfterLeadingNewlines(t *testing.T) {
	const url = "https://a.example"
	paragraph := strings.Repeat("abcdefghij", 500) // one 5000-byte line
	tests := []struct {
		name   string
		prefix string
	}{
		{"lf", "\n"},
		{"crlf", "\r\n\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			md := tt.prefix + paragraph
			doc := markdown.Parse("", md)
			v, err := resolveView(doc, "")
			if err != nil {
				t.Fatalf("resolveView: %v", err)
			}
			text, err := renderSummary(context.Background(), v, url, "", "", "", 1000, CacheFresh, nil, engineExtract)
			if err != nil {
				t.Fatalf("renderSummary: %v", err)
			}
			parts := strings.Split(text, "\n\n")
			if len(parts) != 3 {
				t.Fatalf("summary has %d blocks, want header, lead and footer:\n%s", len(parts), text)
			}
			lead := strings.TrimSuffix(parts[1], ellipsis)
			m := regexp.MustCompile(`Continue with offset=(\d+)`).FindStringSubmatch(text)
			if m == nil {
				t.Fatalf("summary has no continue hint:\n%s", text)
			}
			offset := mustAtoi(t, m[1])
			if want := len(tt.prefix) + len(lead); offset != want {
				t.Errorf("continue offset = %d, want the printed lead end %d (text starts at %d)", offset, want, len(tt.prefix))
			}
			if !strings.HasPrefix(md[len(tt.prefix):], lead) {
				t.Errorf("printed lead is not the source after the %q prefix", tt.prefix)
			}
			cont, err := renderContent(documentView(doc), url, "", "", offset, 1000, CacheFresh)
			if err != nil {
				t.Fatalf("continue at %d: %v", offset, err)
			}
			contBody := textBetweenRules(t, cont)
			if contBody == "" {
				t.Fatalf("continue page at %d has no body:\n%s", offset, cont)
			}
			if !strings.HasPrefix(md[len(tt.prefix):], lead+contBody) {
				t.Errorf("continuation body at %d does not start with the first unprinted byte", offset)
			}
		})
	}
}

func TestRenderSummaryPrintsWholeLead(t *testing.T) {
	const url = "https://a.example"
	doc := markdown.Parse("", strings.Repeat("x", 1200))
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}
	whole := strings.Repeat("x", 1200)
	for _, budget := range []int{1320, 1330, 1340} {
		text, err := renderSummary(context.Background(), v, url, "", "", "", budget, CacheFresh, nil, engineExtract)
		if err != nil {
			t.Fatalf("budget %d: %v", budget, err)
		}
		if len(text) > budget {
			t.Errorf("budget %d: summary is %d bytes", budget, len(text))
		}
		if !strings.Contains(text, whole) {
			t.Errorf("budget %d: summary does not print the whole 1200-byte lead:\n%s", budget, text)
		}
		if strings.Contains(text, "Continue with offset=") {
			t.Errorf("budget %d: a whole lead offers a continuation:\n%s", budget, text)
		}
	}
}

func TestRenderSummaryCutLeadAtRangeEndOffersContinue(t *testing.T) {
	const url = "https://a.example"
	doc := markdown.Parse("", strings.Repeat("x", 1200))
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	text, err := renderSummary(context.Background(), v, url, "", "", "", 500, CacheFresh, nil, engineExtract)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	if len(text) > 500 {
		t.Errorf("summary is %d bytes, over the 500-byte budget", len(text))
	}
	m := regexp.MustCompile(`Continue with offset=(\d+)`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("a cut lead at the range end offers no continuation:\n%s", text)
	}
	offset := mustAtoi(t, m[1])
	if offset <= 0 || offset >= doc.ContentEnd() {
		t.Errorf("continue offset = %d, want inside (0, %d)", offset, doc.ContentEnd())
	}
}

func TestRenderSummaryCapsMatchesEcho(t *testing.T) {
	tests := []struct {
		name     string
		md       string
		question string
		want     string
	}{
		{
			"trimmed ascii question",
			"## Install\n\ninstall go first\n",
			"\n" + strings.Repeat("install ", 125) + "  \n",
			strings.Repeat("install ", maxEchoBytes/len("install ")),
		},
		{
			"cjk question",
			"## 安装\n\n" + strings.Repeat("安装步骤", 60) + "\n",
			strings.Repeat("安装", 50),
			strings.Repeat("安装", maxEchoBytes/(3*2)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := resolveView(markdown.Parse("", tt.md), "")
			if err != nil {
				t.Fatalf("resolveView: %v", err)
			}
			text, err := renderSummary(context.Background(), v, "https://a.example", "", "", tt.question, 3000, CacheFresh, nil, engineExtract)
			if err != nil {
				t.Fatalf("renderSummary: %v", err)
			}
			var line string
			for _, l := range strings.Split(text, "\n") {
				if strings.HasPrefix(l, `Matches "`) {
					line = l
					break
				}
			}
			if line == "" {
				t.Fatalf("summary has no matches block:\n%s", text)
			}
			echoed, _, _ := strings.Cut(strings.TrimPrefix(line, `Matches "`), `":`)
			if echoed != tt.want {
				t.Errorf("matches echo = %q, want the cleaned question's first %d bytes %q", echoed, maxEchoBytes, tt.want)
			}
			if len(echoed) > maxEchoBytes {
				t.Errorf("matches echo is %d bytes, want at most %d", len(echoed), maxEchoBytes)
			}
			if !utf8.ValidString(echoed) {
				t.Errorf("matches echo is not valid UTF-8: %q", echoed)
			}
		})
	}
}

func TestRenderSummaryCutsAreUTF8Safe(t *testing.T) {
	tests := []struct {
		name     string
		md       string
		question string
		budgets  []int
	}{
		{
			"lead",
			strings.Repeat("这是中文段落。", 500),
			"",
			[]int{300, 400, 500, 700, 1000, 1500, 2000, 3000},
		},
		{
			"passage",
			"## 安装\n\n" + strings.Repeat("这是安装步骤。", 100) + "\n\n" + strings.Repeat("无关内容。", 100),
			"安装",
			[]int{500, 700, 900, 1200, 2000, 3000},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := resolveView(markdown.Parse("", tt.md), "")
			if err != nil {
				t.Fatalf("resolveView: %v", err)
			}
			for _, budget := range tt.budgets {
				text, err := renderSummary(context.Background(), v, "https://a.example", "", "", tt.question, budget, CacheFresh, nil, engineExtract)
				if err != nil {
					t.Fatalf("budget %d: %v", budget, err)
				}
				if len(text) > budget {
					t.Errorf("budget %d: summary is %d bytes", budget, len(text))
				}
				if !utf8.ValidString(text) {
					t.Errorf("budget %d: summary is not valid UTF-8:\n%q", budget, text)
				}
			}
		})
	}
}

// fakeSummarizer is a summarizer that records its input and returns fixed text.
type fakeSummarizer struct {
	model    string
	text     string
	err      error
	calls    int
	input    string
	question string
	maxBytes int
}

func (f *fakeSummarizer) Model() string { return f.model }

func (f *fakeSummarizer) Summarize(_ context.Context, text, question string, maxBytes int) (string, error) {
	f.calls++
	f.input, f.question, f.maxBytes = text, question, maxBytes
	return f.text, f.err
}

// limitedFakeSummarizer is a fakeSummarizer that reports an input cap, so
// rendering adds the truncation Note and a continue offset.
type limitedFakeSummarizer struct {
	*fakeSummarizer
	limit int
}

func (f *limitedFakeSummarizer) MaxInputBytes() int { return f.limit }

func TestRenderSummaryModel(t *testing.T) {
	v := summaryDocument(t)
	const digest = "The model digest."
	fake := &fakeSummarizer{model: "fake-model", text: digest}

	text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", 3000, CacheFresh, fake, engineLLM)
	if err != nil {
		t.Fatalf("renderSummary: %v", err)
	}
	for _, want := range []string{
		fmt.Sprintf("Summary (fake-model, %d bytes)", len(digest)),
		digest,
		"Outline:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("model summary missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Summary (extractive") {
		t.Errorf("successful model summary fell back to the extractive layout:\n%s", text)
	}
	if fake.calls != 1 {
		t.Errorf("Summarize called %d times, want 1", fake.calls)
	}
	if want := v.doc.Markdown[v.from:v.to]; fake.input != want {
		t.Errorf("Summarize input is %d bytes, want the %d-byte view", len(fake.input), len(want))
	}
	if fake.maxBytes != 1500 {
		t.Errorf("Summarize maxBytes = %d, want 1500", fake.maxBytes)
	}
	if fake.question != "" {
		t.Errorf("Summarize question = %q, want empty", fake.question)
	}

	focused, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 3000, CacheFresh, fake, engineLLM)
	if err != nil {
		t.Fatalf("renderSummary(question): %v", err)
	}
	if strings.Contains(focused, `Matches "install"`) {
		t.Errorf("model summary with a question still shows the matches block:\n%s", focused)
	}
	if fake.question != "install" {
		t.Errorf("Summarize question = %q, want install", fake.question)
	}
}

func TestRenderSummaryModelFallback(t *testing.T) {
	v := summaryDocument(t)
	tests := []struct {
		name string
		sum  summarizer
		want string
	}{
		{"no summarizer", nil, "no LLM summarizer is configured"},
		{"model error", &fakeSummarizer{model: "fake-model", err: errors.New("upstream down")}, "upstream down"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", 3000, CacheFresh, tt.sum, engineLLM)
			if err != nil {
				t.Fatalf("renderSummary: %v", err)
			}
			for _, want := range []string{
				"LLM summary unavailable: ",
				tt.want,
				"; showing an extractive summary instead.",
				"Summary (extractive",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("fallback summary missing %q:\n%s", want, text)
				}
			}
			if len(text) > 3000 {
				t.Errorf("fallback summary is %d bytes, over the 3000-byte cap", len(text))
			}
		})
	}

	// The extractive layout keeps its question handling.
	fake := &fakeSummarizer{model: "fake-model", err: errors.New("down")}
	focused, err := renderSummary(context.Background(), v, "https://a.example", "", "", "install", 3000, CacheFresh, fake, engineLLM)
	if err != nil {
		t.Fatalf("renderSummary(question): %v", err)
	}
	if !strings.Contains(focused, `Matches "install"`) {
		t.Errorf("fallback summary dropped the matches block:\n%s", focused)
	}
}

func TestRenderSummaryModelBudget(t *testing.T) {
	v := summaryDocument(t)
	const digest = "The model digest."
	tests := []struct {
		name       string
		sum        summarizer
		headerLine string
		wantNote   string
	}{
		{
			name:       "plain summarizer",
			sum:        &fakeSummarizer{model: "fake-model", text: digest},
			headerLine: "Summary (fake-model, 0 bytes)",
		},
		{
			// The cap sits below the page length, so the header carries the
			// Note line and the footer a continue offset; Need must grow with
			// both, and the retry at Need must print them.
			name:       "input limit note",
			sum:        &limitedFakeSummarizer{fakeSummarizer: &fakeSummarizer{model: "fake-model", text: digest}, limit: 20},
			headerLine: "Summary (fake-model, 0 bytes)",
			wantNote:   "Note: only the first 20 of ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prevNeed := 0
			for budget := 1; budget <= 400; budget++ {
				text, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", budget, CacheFresh, tt.sum, engineLLM)
				if err == nil {
					if len(text) > budget {
						t.Fatalf("budget %d: summary is %d bytes", budget, len(text))
					}
					if !utf8.ValidString(text) {
						t.Fatalf("budget %d: summary is not valid UTF-8", budget)
					}
					continue
				}
				var tooSmall *BudgetTooSmallError
				if !errors.As(err, &tooSmall) {
					t.Fatalf("budget %d: error = %v, want *BudgetTooSmallError", budget, err)
				}
				if tooSmall.Budget != budget {
					t.Errorf("budget %d: BudgetTooSmallError.Budget = %d", budget, tooSmall.Budget)
				}
				if tooSmall.Need <= budget {
					t.Fatalf("budget %d: Need = %d, want a larger budget", budget, tooSmall.Need)
				}
				if prevNeed != 0 && tooSmall.Need != prevNeed {
					t.Errorf("budget %d: Need = %d, want the stable %d", budget, tooSmall.Need, prevNeed)
				}
				prevNeed = tooSmall.Need

				retry, err := renderSummary(context.Background(), v, "https://a.example", "", "", "", tooSmall.Need, CacheFresh, tt.sum, engineLLM)
				if err != nil {
					t.Fatalf("budget %d: retry at Need %d: %v", budget, tooSmall.Need, err)
				}
				if len(retry) != tooSmall.Need {
					t.Errorf("budget %d: retry at Need %d is %d bytes, want the minimal layout", budget, tooSmall.Need, len(retry))
				}
				if !strings.Contains(retry, tt.headerLine) {
					t.Errorf("budget %d: retry at Need %d is not the minimal layout:\n%s", budget, tooSmall.Need, retry)
				}
				if tt.wantNote != "" {
					if !strings.Contains(retry, tt.wantNote) {
						t.Errorf("budget %d: retry at Need %d has no input-limit note:\n%s", budget, tooSmall.Need, retry)
					}
					if !strings.Contains(retry, "continue with offset=20") {
						t.Errorf("budget %d: retry at Need %d has no continue offset:\n%s", budget, tooSmall.Need, retry)
					}
				}
				for _, unwanted := range []string{digest, "Outline:"} {
					if strings.Contains(retry, unwanted) {
						t.Errorf("budget %d: retry at Need %d contains %q:\n%s", budget, tooSmall.Need, unwanted, retry)
					}
				}
			}
			if prevNeed == 0 {
				t.Fatal("no budget in the sweep was too small; the retry assertions never ran")
			}
		})
	}
}
