package mcpserver

import (
	"fmt"
	"strings"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

const (
	compactOutlineBytes = 600 // byte cap for a first page's compact outline
	outlineMaxLevel     = 2   // the compact outline lists only levels 1 and 2

	emptyContent = "(empty content)"
	splitNote    = "[A block was split here; the next page continues it.]"

	headerBodyRule = "\n\n---\n\n" // blank line, opening rule, blank line
	bodyFooterRule = "\n\n---"     // blank line, closing rule
)

// renderContent renders one page of doc as the text the model reads: a header,
// the body between two rules, and a footer that says how to continue. The
// result never exceeds budget bytes. offset is a byte offset into the document
// content.
func renderContent(doc *markdown.Doc, url string, offset, budget int, status CacheStatus) (string, error) {
	total := doc.ContentEnd()

	// A whole document that fits needs neither an outline nor a footer.
	if offset == 0 {
		if page, ok := wholeDocumentPage(doc, total); ok {
			body := page.Text
			if total == 0 {
				body = emptyContent
			}
			out := contentHeader(doc, url, page.Start, page.End, total, status) +
				headerBodyRule + body + bodyFooterRule
			if len(out) <= budget {
				return out, nil
			}
		}
	}

	// Shrink the body limit until the page, its header and its footer fit.
	// Every fitting state is kept because a larger limit can produce a longer
	// footer; returning to a limit already seen ends such a cycle.
	limit := budget
	seen := make(map[int]bool)
	lastFit := ""
	outlineLine := ""
	if offset == 0 {
		outlineLine = compactOutline(doc)
	}
	for {
		if seen[limit] {
			break
		}
		seen[limit] = true

		page := pageAt(doc, offset, total, limit)
		header := contentHeader(doc, url, page.Start, page.End, total, status)
		footer := contentFooter(page)

		// The outline is a first-page aid; drop it entirely when it does not
		// leave room for at least one body byte.
		outline := ""
		if outlineLine != "" &&
			len(header)+1+len(outlineLine)+len(headerBodyRule)+1+len(bodyFooterRule)+len(footer) <= budget {
			outline = outlineLine
		}

		body := page.Text
		if total == 0 {
			body = emptyContent
		}
		overhead := len(header) + len(headerBodyRule) + len(bodyFooterRule) + len(footer)
		if outline != "" {
			overhead += 1 + len(outline)
		}
		avail := budget - overhead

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
		out := b.String()

		minBody := 1
		if total == 0 {
			minBody = len(emptyContent)
		}
		if avail < minBody {
			// The budget cannot hold the header, the footer and the smallest
			// body; the outline is not required for this page.
			need := len(header) + len(headerBodyRule) + len(bodyFooterRule) + len(footer) + minBody
			return "", &BudgetTooSmallError{Budget: budget, Need: need}
		}
		if len(body) <= avail {
			lastFit = out
			if avail == limit {
				return out, nil
			}
			// Some room is left because the page stopped on a block boundary;
			// let the next block use it.
			limit = avail
			continue
		}
		limit = avail
	}
	if lastFit != "" {
		return lastFit, nil
	}
	return "", &BudgetTooSmallError{Budget: budget, Need: budget + 1}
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

// pageAt returns the page that starts at offset and holds at most limit bytes
// of body text. The end of the document is an empty page with Next == -1.
func pageAt(doc *markdown.Doc, offset, total, limit int) markdown.Page {
	if offset < total {
		if page, ok := doc.ContentPage(offset, total, limit); ok {
			return page
		}
	}
	return markdown.Page{Start: offset, End: offset, Next: -1, Total: total}
}

// contentHeader renders the lines above the page body, without the outline.
func contentHeader(doc *markdown.Doc, url string, start, end, total int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", display(doc.Title, "(untitled)"))
	fmt.Fprintf(&b, "URL: %s\n", url)
	pct := 100
	if total > 0 {
		pct = int(int64(end) * 100 / int64(total))
	}
	fmt.Fprintf(&b, "Bytes %d–%d of %d (%d%%)", start, end, total, pct)
	switch status {
	case CacheRefetched:
		b.WriteString("\nRe-fetched: the cached copy had expired.")
	case CacheChanged:
		b.WriteString("\nRe-fetched: the page changed since the previous fetch.")
	}
	return b.String()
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
