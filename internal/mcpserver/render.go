package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

const (
	compactOutlineBytes = 600 // byte cap for a first page's compact outline
	outlineMaxLevel     = 2   // the compact outline lists only levels 1 and 2
	maxTitleBytes       = 300 // byte cap for the title in the header line

	emptyContent = "(empty content)"
	splitNote    = "[A block was split here; the next page continues it.]"

	headerBodyRule = "\n\n---\n\n" // blank line, opening rule, blank line
	bodyFooterRule = "\n\n---"     // blank line, closing rule

	outlineOpeningBytes = 80 // byte cap for a block opening in outline mode
	outlineNoHeadings   = "No headings in this page. Openings of the first blocks:"
	outlineFooterPrefix = "Start reading at a byte offset: offset="
)

// renderDocument renders the view of doc selected by opts.mode. The context is
// not used yet; later modes need it for model calls.
func renderDocument(ctx context.Context, doc *markdown.Doc, url string, opts fetchOptions, status CacheStatus) (string, error) {
	switch opts.mode {
	case modeOutline:
		return renderOutline(doc, url, opts.budget, status)
	default:
		return renderContent(doc, url, opts.offset, opts.budget, status)
	}
}

// renderOutline renders doc as a list of its headings with section byte ranges,
// sizes and line numbers. A document without headings lists the openings of its
// blocks instead. The result never exceeds budget bytes.
func renderOutline(doc *markdown.Doc, url string, budget int, status CacheStatus) (string, error) {
	header := outlineHeader(doc, url, status)
	var lines []string
	var starts []int
	var note func(int) string
	if len(doc.Sections) == 0 {
		header += "\n\n" + outlineNoHeadings
		for _, block := range doc.Blocks {
			lines = append(lines, fmt.Sprintf("- [%d–%d] %s", block.Start, block.End, outlineBlockOpening(doc, block)))
			starts = append(starts, block.Start)
		}
		note = func(n int) string {
			return fmt.Sprintf("… (+%d more blocks not shown; raise max_bytes)", n)
		}
	} else {
		for _, section := range doc.Sections {
			lines = append(lines, outlineHeadingLine(section))
			starts = append(starts, section.Start)
		}
		note = func(n int) string {
			return fmt.Sprintf("… (+%d more headings not shown; raise max_bytes or list a section)", n)
		}
	}

	footer := func(next int) string {
		return fmt.Sprintf("%s%d.", outlineFooterPrefix, next)
	}
	if len(lines) == 0 {
		out := header + "\n\n" + footer(0)
		if len(out) > budget {
			return "", &BudgetTooSmallError{Budget: budget, Need: len(out)}
		}
		return out, nil
	}

	// entryLen[k] is the byte length of the first k lines joined by newlines.
	entryLen := make([]int, len(lines)+1)
	for i, line := range lines {
		entryLen[i+1] = entryLen[i] + len(line)
		if i > 0 {
			entryLen[i+1]++
		}
	}
	// layoutLen is the size of the outline that lists the first k lines. A
	// truncated list carries the truncation note; the footer names the byte
	// offset of the first unlisted entry, or 0 when all are listed.
	layoutLen := func(k int) int {
		length := len(header) + len("\n\n") + entryLen[k]
		if k < len(lines) {
			length += 1 + len(note(len(lines)-k))
		}
		next := 0
		if k < len(starts) {
			next = starts[k]
		}
		return length + len("\n\n") + len(footer(next))
	}

	need := 0
	best := 0
	for k := 1; k <= len(lines); k++ {
		length := layoutLen(k)
		if need == 0 || length < need {
			need = length
		}
		if length <= budget {
			best = k
		}
	}
	if best == 0 {
		return "", &BudgetTooSmallError{Budget: budget, Need: need}
	}

	next := 0
	if best < len(starts) {
		next = starts[best]
	}
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("\n\n")
	b.WriteString(strings.Join(lines[:best], "\n"))
	if best < len(lines) {
		b.WriteString("\n")
		b.WriteString(note(len(lines) - best))
	}
	b.WriteString("\n\n")
	b.WriteString(footer(next))
	return b.String(), nil
}

// outlineHeader renders the lines above an outline list.
func outlineHeader(doc *markdown.Doc, url string, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", contentTitle(doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", url)
	fmt.Fprintf(&b, "Bytes: %d | Lines: %d | Headings: %d", doc.ContentEnd(), doc.LineCount(), len(doc.Sections))
	writeRefetchNote(&b, status)
	return b.String()
}

// outlineHeadingLine renders one heading indented by its level, with its
// section byte range, size and line number.
func outlineHeadingLine(section markdown.Section) string {
	h := section.Heading
	return fmt.Sprintf("%s- %s %s [%d–%d] %s KB L%d",
		strings.Repeat(" ", 2*(h.Level-1)),
		strings.Repeat("#", h.Level),
		cleanInline(h.Text),
		section.Start, section.End, kb(section.End-section.Start), h.Line)
}

// outlineBlockOpening returns the opening of block with its whitespace
// collapsed to single spaces and cut to outlineOpeningBytes.
func outlineBlockOpening(doc *markdown.Doc, block markdown.Block) string {
	return truncateBytes(strings.Join(strings.Fields(doc.Markdown[block.Start:block.End]), " "), outlineOpeningBytes)
}

// renderContent renders one page of doc as the text the model reads: a header,
// the body between two rules, and a footer that says how to continue. The
// result never exceeds budget bytes. offset is a byte offset into the document
// content.
func renderContent(doc *markdown.Doc, url string, offset, budget int, status CacheStatus) (string, error) {
	total := doc.ContentEnd()

	// A whole document that fits needs neither an outline nor a footer.
	wholeNeed := -1
	if offset == 0 {
		if page, ok := wholeDocumentPage(doc, total); ok {
			body := page.Text
			if total == 0 {
				body = emptyContent
			}
			out := contentHeader(doc, url, page.Start, page.End, total, status) +
				headerBodyRule + body + bodyFooterRule
			wholeNeed = len(out)
			if wholeNeed <= budget {
				return out, nil
			}
		}
	}

	outlineLine := ""
	if offset == 0 {
		outlineLine = compactOutline(doc)
	}

	// The smallest page that shows text fixes the floor of the budget: its
	// header and footer, including the split note and the Next digits, are the
	// ones a retry at Need prints. The outline is not part of that floor.
	minPage, minLimit, minOK := minimalPage(doc, offset, total)
	minBodyLen := minBodyBytes(total)
	if minOK && total > 0 && len(minPage.Text) > minBodyLen {
		minBodyLen = len(minPage.Text)
	}
	minNeed := 0
	if minOK {
		minNeed = contentOverhead(doc, url, minPage, total, status) + minBodyLen
	} else {
		// The offset is not on a character boundary: no page starts there.
		empty := markdown.Page{Start: offset, End: offset, Next: total, Total: total}
		minNeed = contentOverhead(doc, url, empty, total, status) + 1
	}
	// A first page may be cheaper without the footer than any paged one.
	if wholeNeed >= 0 && wholeNeed < minNeed {
		minNeed = wholeNeed
	}
	// The layout must always leave this much room for the body, even when the
	// page at this offset has no text to show.
	slot := minBodyBytes(total)

	layout := func(page markdown.Page, line string) (out string, avail, bodyLen int) {
		out, overhead, bodyLen := buildPage(doc, url, total, budget, status, line, page)
		return out, budget - overhead, bodyLen
	}

	// Shrink the body limit until the page, its header and its footer fit.
	// Every fitting state is kept because a larger limit can produce a longer
	// footer; returning to a limit already seen ends such a cycle.
	limit := budget
	seen := make(map[int]bool)
	lastFit := ""
	for {
		if seen[limit] {
			break
		}
		seen[limit] = true

		page, ok := pageAt(doc, offset, total, limit)
		if !ok {
			// The limit cannot hold one whole character; this is never the
			// end of the document.
			if !minOK || budget < minNeed {
				return "", &BudgetTooSmallError{Budget: budget, Need: minNeed}
			}
			if limit == minLimit {
				break
			}
			limit = minLimit
			continue
		}

		out, avail, bodyLen := layout(page, outlineLine)
		if bodyLen <= avail && avail >= slot {
			lastFit = out
			if avail == limit || avail < minLimit {
				return out, nil
			}
			// The page stopped on a block boundary with room to spare; offer
			// the next block that room.
			limit = avail
			continue
		}

		if !minOK || budget < minNeed {
			return "", &BudgetTooSmallError{Budget: budget, Need: minNeed}
		}
		next := avail
		if next < minLimit {
			next = minLimit
		}
		if next >= limit {
			break
		}
		limit = next
	}

	if lastFit != "" {
		return lastFit, nil
	}
	// A cycle can end the loop before the smallest page is reached; that page
	// still fits once the budget reaches Need.
	if minOK {
		if out, avail, bodyLen := layout(minPage, outlineLine); bodyLen <= avail && avail >= slot {
			return out, nil
		}
		if outlineLine != "" {
			if out, avail, bodyLen := layout(minPage, ""); bodyLen <= avail && avail >= slot {
				return out, nil
			}
		}
	}
	return "", &BudgetTooSmallError{Budget: budget, Need: minNeed}
}

// wholeDocumentPage returns the page that holds the whole document.
func wholeDocumentPage(doc *markdown.Doc, total int) (markdown.Page, bool) {
	if total == 0 {
		return markdown.Page{Next: -1, Total: total}, true
	}
	page, ok := doc.ContentPage(0, total, total)
	if !ok || page.Next != -1 {
		return markdown.Page{}, false
	}
	return page, true
}

// pageAt returns the page that starts at offset and reports whether one
// exists. ok is false when offset is before the content end but limit cannot
// hold one whole character; that is not the end of the document.
func pageAt(doc *markdown.Doc, offset, total, limit int) (markdown.Page, bool) {
	if offset >= total {
		return markdown.Page{Start: offset, End: offset, Next: -1, Total: total}, true
	}
	return doc.ContentPage(offset, total, limit)
}

// minimalPage returns the smallest page at offset that shows at least one byte
// of text, the body limit that produces it, and whether such a page exists.
// The end of the content is the empty end page.
func minimalPage(doc *markdown.Doc, offset, total int) (markdown.Page, int, bool) {
	if offset >= total {
		return markdown.Page{Start: offset, End: offset, Next: -1, Total: total}, 0, true
	}

	// The smallest text page starts at the first rune of the next block. A
	// page that starts in blank space only shows text once its limit reaches
	// that rune, or the whole block when the block is small enough to be kept
	// for its own page.
	candidates := make([]int, 0, 2*utf8.UTFMax+2)
	for l := 1; l <= utf8.UTFMax; l++ {
		candidates = append(candidates, l)
	}
	for _, block := range doc.Blocks {
		if block.End <= offset {
			continue
		}
		gap := block.Start - offset
		if gap < 0 {
			gap = 0
		}
		for l := gap + 1; l <= gap+utf8.UTFMax; l++ {
			candidates = append(candidates, l)
		}
		candidates = append(candidates, block.End-offset)
		break
	}
	sort.Ints(candidates)

	prev := -1
	for _, limit := range candidates {
		if limit < 1 || limit == prev {
			continue
		}
		prev = limit
		if page, ok := doc.ContentPage(offset, total, limit); ok && page.Text != "" {
			return page, limit, true
		}
	}
	return markdown.Page{}, 0, false
}

// minBodyBytes returns the least amount of room the layout must leave for the
// body: the fixed placeholder for an empty document, otherwise one byte.
func minBodyBytes(total int) int {
	if total == 0 {
		return len(emptyContent)
	}
	return 1
}

// buildPage renders page with its header, footer and, when it fits, outline.
// It returns the text, the size of everything outside the body and the body
// length.
func buildPage(doc *markdown.Doc, url string, total, budget int, status CacheStatus, outlineLine string, page markdown.Page) (out string, overhead, bodyLen int) {
	header := contentHeader(doc, url, page.Start, page.End, total, status)
	footer := contentFooter(page)
	outline := ""
	if outlineLine != "" &&
		len(header)+1+len(outlineLine)+len(headerBodyRule)+1+len(bodyFooterRule)+len(footer) <= budget {
		outline = outlineLine
	}

	body := page.Text
	if total == 0 {
		body = emptyContent
	}
	var b strings.Builder
	b.WriteString(header)
	if outline != "" {
		b.WriteString("\n")
		b.WriteString(outline)
	}
	b.WriteString(headerBodyRule)
	b.WriteString(body)
	b.WriteString(bodyFooterRule)
	b.WriteString(footer)
	return b.String(), b.Len() - len(body), len(body)
}

// contentOverhead returns the byte size of a page's header, rules and footer,
// without the body and without the optional outline.
func contentOverhead(doc *markdown.Doc, url string, page markdown.Page, total int, status CacheStatus) int {
	return len(contentHeader(doc, url, page.Start, page.End, total, status)) +
		len(headerBodyRule) + len(bodyFooterRule) + len(contentFooter(page))
}

// contentHeader renders the lines above the page body, without the outline.
func contentHeader(doc *markdown.Doc, url string, start, end, total int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", contentTitle(doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", url)
	pct := 100
	if total > 0 {
		pct = int(int64(end) * 100 / int64(total))
	}
	fmt.Fprintf(&b, "Bytes %d–%d of %d (%d%%)", start, end, total, pct)
	writeRefetchNote(&b, status)
	return b.String()
}

// writeRefetchNote appends the note that says why the page was fetched again.
// A fresh fetch or a cache hit adds nothing.
func writeRefetchNote(b *strings.Builder, status CacheStatus) {
	switch status {
	case CacheRefetched:
		b.WriteString("\nRe-fetched: the cached copy had expired.")
	case CacheChanged:
		b.WriteString("\nRe-fetched: the page changed since the previous fetch.")
	}
}

// contentTitle returns a document title for the header line: an empty title
// becomes "(untitled)" and the text is capped at maxTitleBytes.
func contentTitle(title string) string {
	return truncateBytes(display(title, "(untitled)"), maxTitleBytes)
}

// contentFooter renders the blank line and the lines after the page body. A
// page cut inside a block notes the cut only when a next page exists.
func contentFooter(page markdown.Page) string {
	if page.Next == -1 {
		return "\n\nEnd of document."
	}
	lines := make([]string, 0, 2)
	if page.Split {
		lines = append(lines, splitNote)
	}
	lines = append(lines, fmt.Sprintf("Next: offset=%d.", page.Next))
	return "\n\n" + strings.Join(lines, "\n")
}

// compactOutline returns the first page's outline line: the level 1 and 2
// headings with their section byte ranges, in order of appearance, capped at
// compactOutlineBytes including the hint about unlisted headings. It returns ""
// when the document has no such heading or not even one entry fits.
func compactOutline(doc *markdown.Doc) string {
	const (
		lead = "Outline: "
		sep  = " · "
	)
	entries := make([]string, 0, len(doc.Sections))
	for _, section := range doc.Sections {
		if section.Heading.Level > outlineMaxLevel {
			continue
		}
		entries = append(entries, fmt.Sprintf("%s %s (%s–%s KB)",
			strings.Repeat("#", section.Heading.Level),
			cleanInline(section.Heading.Text),
			kb(section.Start), kb(section.End)))
	}
	if len(entries) == 0 {
		return ""
	}

	// lineLen[k] is the byte length of the lead and the first k entries; it
	// lets the search below skip the join until a length fits.
	lineLen := make([]int, len(entries)+1)
	lineLen[0] = len(lead)
	for i, entry := range entries {
		lineLen[i+1] = lineLen[i] + len(entry)
		if i > 0 {
			lineLen[i+1] += len(sep)
		}
	}
	for n := len(entries); n > 0; n-- {
		more := ""
		length := lineLen[n]
		if n < len(entries) {
			more = fmt.Sprintf(" · … (+%d more, mode=outline)", len(entries)-n)
			length += len(more)
		}
		if length <= compactOutlineBytes {
			return lead + strings.Join(entries[:n], sep) + more
		}
	}
	return ""
}

// kb returns a byte count in kilobytes with one decimal place.
func kb(n int) string {
	return fmt.Sprintf("%.1f", float64(n)/1024)
}
