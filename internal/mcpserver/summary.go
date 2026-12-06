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
func renderSummary(ctx context.Context, v view, url, label, extra string, question string, budget int, status CacheStatus, sum summarizer) (string, error) {
	if budget > summaryMaxBytes {
		budget = summaryMaxBytes
	}
	total := v.doc.ContentEnd()
	heading := v.firstHeadingPath()

	// The lead page is block-aligned and independent of the budget. minFooter is
	// the footer of a layout that printed no lead; the loop below starts from
	// the footer of a whole lead page and narrows it to the printed lead.
	page, pageOK := v.doc.ContentPage(v.from, v.to, summaryLeadBytes)
	minNext := page.Start
	if pageOK {
		_, minNext = summaryLeadText(page, 0)
	}
	minFooter := summaryFooter(heading, pageOK && minNext < v.contentEnd(), minNext)

	// The header and the footer of the minimal layout are the floor: below
	// them no summary exists. The header grows with the extracted byte count,
	// so reserving its widest form keeps the parts below from pushing the
	// result over the budget.
	widestHeader := len(summaryHeader(v, url, label, extra, total, summaryLeadBytes+summaryPassageMax*summaryPassageCap, status))
	need := len(summaryHeader(v, url, label, extra, total, 0, status)) + len("\n\n") + len(minFooter)
	if budget < need {
		return "", &BudgetTooSmallError{Budget: budget, Need: need}
	}

	// A lead that fits whole at the budget keeps the footer of the whole lead
	// page, so it is printed whole. A cut lead moves the footer to the printed
	// end, and the lead limit only shrinks from there. At the floor only the
	// minimal layout is rendered.
	footer := minFooter
	if pageOK && budget > need {
		footer = summaryFooter(heading, page.End < v.contentEnd(), page.End)
	}

	// The footer depends on how much of the lead is printed, and the lead limit
	// depends on the footer. Starting from the whole-lead footer, shrink the
	// limit until the footer matches the printed lead; the limit never grows,
	// so a cut stays cut and the loop ends.
	limit := summaryLeadBytes
	var matches, lead string
	var extracted, next int
	for {
		avail := budget - widestHeader - len("\n\n") - len(footer)
		matches, extracted = "", 0
		if question != "" {
			matches, extracted = summaryMatches(v, question, avail)
		}
		used := 0
		if matches != "" {
			used = len("\n\n") + len(matches)
		}
		leadLimit := avail - used - len("\n\n")
		if leadLimit > limit {
			leadLimit = limit
		}
		lead, next = "", page.Start
		if pageOK {
			lead, next = summaryLeadText(page, leadLimit)
		}
		if lead != "" {
			used += len("\n\n") + len(lead)
			extracted += len(lead)
		}
		nextFooter := summaryFooter(heading, pageOK && next < v.contentEnd(), next)
		if nextFooter == footer {
			break
		}
		footer = nextFooter
		limit = leadLimit
	}
	avail := budget - widestHeader - len("\n\n") - len(footer)
	used := 0
	if matches != "" {
		used = len("\n\n") + len(matches)
	}
	if lead != "" {
		used += len("\n\n") + len(lead)
	}

	// The outline is the first part to go when the budget is tight.
	var outline string
	if line := compactOutline(v); line != "" && used+len("\n\n")+len(line) <= avail {
		outline = line
	}

	var b strings.Builder
	b.WriteString(summaryHeader(v, url, label, extra, total, extracted, status))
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
func summaryHeader(v view, url, label, extra string, total, extracted int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", titleLine(label, v.doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", headerURL(url))
	fmt.Fprintf(&b, "Bytes: %d", total)
	if v.section != "" {
		fmt.Fprintf(&b, "\nSection: %s", clipPath(v.section, maxPathBytes))
	}
	fmt.Fprintf(&b, "\nSummary (extractive, %d bytes)", extracted)
	writeRefetchNote(&b, status)
	writeExtraNote(&b, extra)
	return b.String()
}

// summaryFooter renders the hints after a summary. heading is the view's first
// heading path, and continues says whether content follows offset next. A
// heading path that is too long to suggest is left out; a clipped path would
// not resolve.
func summaryFooter(heading string, continues bool, next int) string {
	parts := make([]string, 0, 3)
	if heading != "" && suggestable(heading) {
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

// summaryLeadText cuts page to limit bytes and returns the text to print and
// the offset at which a reader continues after it. A page printed whole
// continues at its end; a cut one continues after the source bytes it printed,
// which TextStart places in the document.
func summaryLeadText(page markdown.Page, limit int) (text string, next int) {
	kept, printed, _, cut := cutText(page.Text, limit)
	if !cut {
		return kept, page.End
	}
	return kept, page.TextStart + printed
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
	head := fmt.Sprintf("Matches \"%s\":", echoQuestion(question))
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
			text, _, _, _ := cutText(v.doc.Markdown[passage.Start:passage.End], limit)
			b.WriteString(text)
			extracted += len(text)
		}
		return b.String(), extracted
	}
	return "", 0
}
