package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

const (
	summaryMaxBytes   = 3000 // byte cap for an extractive summary, whatever the budget
	summaryLeadBytes  = 1200 // byte cap for the lead excerpt
	summaryPassageMax = 2    // matching passages shown at most
	summaryPassageCap = 600  // byte cap for one matching passage
)

// summarizer produces a summary of text. Task 19 supplies the model-backed
// implementation; renderSummary renders the extractive layout while it is nil.
type summarizer interface {
	Summarize(ctx context.Context, text, question string, maxBytes int) (string, error)
}

// renderSummary renders an extractive digest of v: the page opening, the
// compact outline and the passages that match question. The result never
// exceeds min(budget, summaryMaxBytes) bytes. The header and the footer come
// first, then the matching passages, the lead and, last, the outline.
func renderSummary(ctx context.Context, v view, url string, question string, budget int, status CacheStatus, sum summarizer) (string, error) {
	if budget > summaryMaxBytes {
		budget = summaryMaxBytes
	}
	total := v.doc.ContentEnd()

	// The lead page is block-aligned and independent of the budget; the footer
	// names its end so every layout variant continues from the same offset.
	page, pageOK := v.doc.ContentPage(v.from, v.to, summaryLeadBytes)
	continues := pageOK && page.End < v.contentEnd()
	footer := summaryFooter(v.firstHeadingPath(), continues, page.End)

	// The header and footer are the floor: below them no summary exists. The
	// header grows with the extracted byte count, so reserving its widest form
	// keeps the parts below from pushing the result over the budget.
	need := len(summaryHeader(v, url, total, 0, status)) + len("\n\n") + len(footer)
	if budget < need {
		return "", &BudgetTooSmallError{Budget: budget, Need: need}
	}
	avail := budget - len(summaryHeader(v, url, total, summaryLeadBytes+summaryPassageMax*summaryPassageCap, status)) - len("\n\n") - len(footer)

	// Matching passages are reserved before the lead and the outline.
	matches, extracted := "", 0
	if question != "" {
		matches, extracted = summaryMatches(v, question, avail)
	}
	used := 0
	if matches != "" {
		used = len("\n\n") + len(matches)
	}

	var lead string
	if pageOK {
		limit := avail - used - len("\n\n")
		if limit > summaryLeadBytes {
			limit = summaryLeadBytes
		}
		if limit > 0 {
			lead = summaryLeadText(page, limit)
		}
		if lead != "" {
			used += len("\n\n") + len(lead)
			extracted += len(lead)
		}
	}

	// The outline is the first part to go when the budget is tight.
	var outline string
	if line := compactOutline(v); line != "" && used+len("\n\n")+len(line) <= avail {
		outline = line
	}

	var b strings.Builder
	b.WriteString(summaryHeader(v, url, total, extracted, status))
	for _, part := range []string{lead, outline, matches} {
		if part != "" {
			b.WriteString("\n\n")
			b.WriteString(part)
		}
	}
	b.WriteString("\n\n")
	b.WriteString(footer)
	return b.String(), nil
}

// summaryHeader renders the lines above a summary.
func summaryHeader(v view, url string, total, extracted int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", contentTitle(v.doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", url)
	fmt.Fprintf(&b, "Bytes: %d", total)
	if v.section != "" {
		fmt.Fprintf(&b, "\nSection: %s", v.section)
	}
	fmt.Fprintf(&b, "\nSummary (extractive, %d bytes)", extracted)
	writeRefetchNote(&b, status)
	return b.String()
}

// summaryFooter renders the hints after a summary. heading is the view's first
// heading path, and continues says whether the lead page left content to read.
func summaryFooter(heading string, continues bool, next int) string {
	parts := make([]string, 0, 3)
	if heading != "" {
		parts = append(parts, fmt.Sprintf("Read a section: section=\"%s\"", heading))
	}
	if continues {
		parts = append(parts, fmt.Sprintf("Continue with offset=%d", next))
	}
	parts = append(parts, `Ask question="…"`)
	for i := 1; i < len(parts); i++ {
		parts[i] = strings.ToLower(parts[i][:1]) + parts[i][1:]
	}
	switch len(parts) {
	case 1:
		return "Need detail? " + parts[0] + "."
	case 2:
		return "Need detail? " + parts[0] + ", or " + parts[1] + "."
	default:
		return "Need detail? " + parts[0] + ", " + parts[1] + ", or " + parts[2] + "."
	}
}

// summaryLeadText cuts page to limit bytes. A page that ends inside a block is
// cut at a sentence boundary when one lies near the limit.
func summaryLeadText(page markdown.Page, limit int) string {
	if len(page.Text) <= limit {
		return page.Text
	}
	kept, _, _ := cutText(page.Text, limit)
	return kept
}

// summaryMatches renders at most summaryPassageMax passages that match
// question, in document order. Each passage gets at most summaryPassageCap
// bytes and at least passageMinBytes; a passage that cannot get the minimum is
// dropped. avail is the room left after the header and footer, including the
// blank line before the block. It returns the block and the body bytes it
// printed.
func summaryMatches(v view, question string, avail int) (string, int) {
	if avail <= 0 {
		return "", 0
	}
	passages := v.doc.RankPassages(v.from, v.to, question, summaryPassageMax)
	if len(passages) == 0 {
		return "", 0
	}
	head := fmt.Sprintf("Matches \"%s\":", cleanInline(question))
	for n := len(passages); n >= 1; n-- {
		fixed := len("\n\n") + len(head) + 1
		for i := 0; i < n; i++ {
			if i > 0 {
				fixed++
			}
			fixed += len(passageLabel(passages[i]))
		}
		room := avail - fixed
		if room <= 0 {
			continue
		}
		limit := room / n
		if limit > summaryPassageCap {
			limit = summaryPassageCap
		}
		if limit < passageMinBytes {
			continue
		}
		var b strings.Builder
		b.WriteString(head)
		b.WriteString("\n")
		extracted := 0
		for i, passage := range passages[:n] {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(passageLabel(passage))
			text, _, _ := cutText(v.doc.Markdown[passage.Start:passage.End], limit)
			b.WriteString(text)
			extracted += len(text)
		}
		return b.String(), extracted
	}
	return "", 0
}
