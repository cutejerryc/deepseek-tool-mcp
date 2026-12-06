package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

const (
	summaryMaxBytes   = 3000 // byte cap for a summary, whatever the budget
	summaryLeadBytes  = 1200 // byte cap for the lead excerpt
	summaryPassageMax = 2    // matching passages shown at most
	summaryPassageCap = 600  // byte cap for one matching passage
	summaryModelBytes = 1500 // byte target for a model-written summary
)

// Summary engines select where mode=summary gets its digest.
const (
	engineExtract = "extract" // the free layout built from the page itself
	engineLLM     = "llm"     // the model-backed summary
)

// summarizer produces a summary of text. The model-backed implementation also
// reports its model name for the header line.
type summarizer interface {
	Summarize(ctx context.Context, text, question string, maxBytes int) (string, error)
	Model() string
}

// summaryInputLimiter is implemented by summarizers that cut their input to a
// byte limit. renderSummary uses it to report how much of the page the model
// actually received.
type summaryInputLimiter interface {
	MaxInputBytes() int
}

var errNoSummarizer = errors.New("no LLM summarizer is configured")

// renderSummary renders a digest of v. With engineLLM a non-nil sum writes the
// digest; when the call fails, or for the default engineExtract, the page
// itself supplies an extractive digest: the page opening, the compact outline
// and the passages that match question. The result never exceeds
// min(budget, summaryMaxBytes) bytes. The header and the footer come first,
// then the matching passages, the lead and, last, the outline.
func renderSummary(ctx context.Context, v view, url, label, extra string, question string, budget int, status CacheStatus, sum summarizer, engine string) (string, error) {
	if budget > summaryMaxBytes {
		budget = summaryMaxBytes
	}
	if engine == engineLLM {
		page := v.doc.Markdown[v.from:v.to]
		text, err := "", errNoSummarizer
		if sum != nil {
			text, err = sum.Summarize(ctx, page, question, summaryModelBytes)
		}
		if err == nil {
			next, note := -1, ""
			if limit, ok := sum.(summaryInputLimiter); ok {
				if sent := truncateBytes(page, limit.MaxInputBytes()); len(sent) < len(page) {
					note = fmt.Sprintf("Note: only the first %d of %d bytes were sent to the model.", len(sent), len(page))
					next = v.from + len(sent)
				}
			}
			return renderModelSummary(v, url, label, withNote(note, extra), sum.Model(), text, next, budget, status)
		}
		extra = withNote("LLM summary unavailable: "+boundedError(err)+"; showing an extractive summary instead.", extra)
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
	widestHeader := len(summaryHeader(v, url, label, extra, "extractive", total, summaryLeadBytes+summaryPassageMax*summaryPassageCap, status))
	need := len(summaryHeader(v, url, label, extra, "extractive", total, 0, status)) + len("\n\n") + len(minFooter)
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
	b.WriteString(summaryHeader(v, url, label, extra, "extractive", total, extracted, status))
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

// summaryHeader renders the lines above a summary. source names where the
// digest came from: "extractive" or the model that wrote it.
func summaryHeader(v view, url, label, extra, source string, total, extracted int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", titleLine(label, v.doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", headerURL(url))
	fmt.Fprintf(&b, "Bytes: %d", total)
	if v.section != "" {
		fmt.Fprintf(&b, "\nSection: %s", clipPath(v.section, maxPathBytes))
	}
	fmt.Fprintf(&b, "\nSummary (%s, %d bytes)", source, extracted)
	writeRefetchNote(&b, status)
	writeExtraNote(&b, extra)
	return b.String()
}

// withNote places note before the other additional header lines in extra.
func withNote(note, extra string) string {
	switch {
	case note == "":
		return extra
	case extra == "":
		return note
	default:
		return note + "\n" + extra
	}
}

// renderModelSummary renders the digest the model wrote. It mirrors the
// extractive layout: the model text takes the place of the lead, the compact
// outline follows when the budget leaves room, and the footer offers the same
// next steps. next is the offset at which the page continues after the bytes
// the model read, or -1 when the model read the whole selection.
func renderModelSummary(v view, url, label, extra, model, text string, next, budget int, status CacheStatus) (string, error) {
	total := v.doc.ContentEnd()
	footer := summaryFooter(v.firstHeadingPath(), next >= 0 && next < v.contentEnd(), next)
	header := func(size int) string {
		return summaryHeader(v, url, label, extra, model, total, size, status)
	}

	need := len(header(0)) + len("\n\n") + len(footer)
	if budget < need {
		return "", &BudgetTooSmallError{Budget: budget, Need: need}
	}

	// The header grows only with the digits of the printed size, so reserving
	// its form for the whole answer keeps every cut within the budget. Two
	// blank lines separate the header, the text and the footer.
	limit := budget - len(header(len(text))) - 2*len("\n\n") - len(footer)
	kept, _, _, _ := cutText(text, limit)

	var outline string
	if line := compactOutline(v); line != "" {
		room := budget - len(header(len(kept))) - len("\n\n") - len(kept) - len("\n\n") - len(footer)
		if len("\n\n")+len(line) <= room {
			outline = line
		}
	}

	var b strings.Builder
	b.WriteString(header(len(kept)))
	for _, part := range []string{kept, outline} {
		if part != "" {
			b.WriteString("\n\n")
			b.WriteString(part)
		}
	}
	b.WriteString("\n\n")
	b.WriteString(footer)
	return b.String(), nil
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
