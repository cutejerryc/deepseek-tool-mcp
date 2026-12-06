package mcpserver

import (
	"context"
	"errors"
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
)

// view is the part of a document one call reads: the whole document when
// section is empty, otherwise one section. from and to are absolute byte
// offsets into the document's Markdown.
type view struct {
	doc      *markdown.Doc
	from, to int
	section  string // heading path when limited to a section, otherwise ""
}

// offsetError reports an offset that a view cannot start from. It is a
// per-document error: a batch prints it as that item's error entry, while a
// single-URL call returns it unchanged.
type offsetError struct{ msg string }

func (e *offsetError) Error() string { return e.msg }

// isDocumentViewError reports whether err is a deterministic failure of one
// document's view: a section it does not have or an offset outside it. A batch
// prints such an error as the item's error entry; any other render error stays
// the call's error so programming bugs are not hidden.
func isDocumentViewError(err error) bool {
	var missing *markdown.SectionNotFoundError
	var ambiguous *markdown.AmbiguousSectionError
	var offset *offsetError
	return errors.As(err, &missing) || errors.As(err, &ambiguous) || errors.As(err, &offset)
}

// resolveView returns the view of doc selected by section. An empty section
// selects the whole document.
func resolveView(doc *markdown.Doc, section string) (view, error) {
	section = strings.TrimSpace(section)
	if section == "" {
		return view{doc: doc, to: doc.ContentEnd()}, nil
	}
	sec, err := doc.ResolveSection(section)
	if err != nil {
		return view{}, err
	}
	to := sec.End
	if contentEnd := doc.ContentEnd(); to > contentEnd {
		to = contentEnd
	}
	return view{doc: doc, from: sec.Start, to: to, section: sec.Heading.Path}, nil
}

// scope names the part of the document the view covers.
func (v view) scope() string {
	if v.section == "" {
		return "document"
	}
	return "section"
}

// contentEnd returns the end of the last block in the view, capped at to: the
// offset at which the view's readable content ends.
func (v view) contentEnd() int {
	end := v.from
	for _, block := range v.doc.Blocks {
		if block.Start >= v.to {
			break
		}
		if block.End > end {
			end = block.End
		}
	}
	if end > v.to {
		end = v.to
	}
	return end
}

// suggests reports whether path can be offered as a section= suggestion: it
// must be short enough to print unclipped and must resolve to itself in the
// document. A heading whose own text contains ">" is a valid section but its
// path is split on ">" by ResolveSection, so suggesting it would be a dead
// end. An ambiguous path is rejected too.
func (v view) suggests(path string) bool {
	if path == "" || !suggestable(path) {
		return false
	}
	sec, err := v.doc.ResolveSection(path)
	return err == nil && sec.Heading.Path == path
}

// sections returns the sections whose headings start inside the view, in
// order of appearance.
func (v view) sections() []markdown.Section {
	var sections []markdown.Section
	for _, section := range v.doc.Sections {
		if section.Start >= v.from && section.Start < v.to {
			sections = append(sections, section)
		}
	}
	return sections
}

// blocks returns the blocks that start inside the view, in order of
// appearance.
func (v view) blocks() []markdown.Block {
	var blocks []markdown.Block
	for _, block := range v.doc.Blocks {
		if block.Start >= v.from && block.Start < v.to {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

// renderDocument renders the view of doc selected by opts.mode and
// opts.section. A non-empty label prefixes the title line so entries of a
// batch can be told apart. A non-empty extra is an additional header line,
// such as the path of the saved file. sum writes model summaries; only
// mode=summary with engine=llm calls it.
func renderDocument(ctx context.Context, doc *markdown.Doc, url, label, extra string, opts fetchOptions, status CacheStatus, sum summarizer) (string, error) {
	v, err := resolveView(doc, opts.section)
	if err != nil {
		return "", err
	}
	switch opts.mode {
	case modeOutline:
		return renderOutline(v, url, label, extra, opts.budget, status)
	case modePassages:
		return renderPassages(v, url, label, extra, opts.question, opts.topk, opts.budget, status)
	case modeSummary:
		return renderSummary(ctx, v, url, label, extra, opts.question, opts.budget, status, sum, opts.engine)
	default:
		return renderContent(v, url, label, extra, opts.offset, opts.budget, status)
	}
}

// titleLine renders the first line of a header: the document title under a
// batch label when there is one, and the plain title otherwise.
func titleLine(label, title string) string {
	if label == "" {
		return "# " + contentTitle(title)
	}
	return "## " + label + " " + contentTitle(title)
}

// renderBatch renders the items of one deepseek_fetch call, joined by blank
// lines. An item that failed prints as an error entry, truncated to its even
// share of the budget so the whole result fits; the budget left after those
// entries and the blank lines between all entries is split evenly between the
// items that still have a document. An item whose share cannot hold its
// document becomes an error entry and the split repeats until every share
// fits. labelled marks a call that gave urls, whose entries carry their
// [i/n] label even when deduplication left one URL. sum writes model
// summaries; it may be nil. Model answers are cached for this call, so the
// split below can re-render a pending item without calling the model again.
func renderBatch(ctx context.Context, items []batchItem, opts fetchOptions, labelled bool, sum summarizer) (string, error) {
	if sum != nil {
		sum = newCachedSummarizer(sum)
	}
	labels := make([]string, len(items))
	if labelled {
		for i := range items {
			labels[i] = fmt.Sprintf("[%d/%d]", i+1, len(items))
		}
	}

	failEntries := make([]string, len(items))
	failed := make([]bool, len(items))
	// A failure entry may take at most an even share of the budget left after
	// the blank lines between entries; the split below uses the truncated
	// sizes, so the entries and separators together stay within the budget.
	allow := (opts.budget - 2*(len(items)-1)) / len(items)
	for i, item := range items {
		if item.err != nil {
			failed[i] = true
			failEntries[i] = truncateBytes(failureEntry(labels[i], item.url, toolFailure(fetchToolName, item.err).Error()), allow)
		}
	}

	// A call that gave url keeps its old behavior: a fetch error is the call's
	// error and the document gets the whole budget.
	if !labelled && len(items) == 1 {
		if failed[0] {
			return "", toolFailure(fetchToolName, items[0].err)
		}
		return renderDocument(ctx, items[0].doc, items[0].url, "", items[0].extra, opts, items[0].status, sum)
	}

	texts := make([]string, len(items))
	for {
		failBytes := 0
		pending := make([]int, 0, len(items))
		for i := range items {
			if failed[i] {
				failBytes += len(failEntries[i])
			} else {
				pending = append(pending, i)
			}
		}
		if len(pending) == 0 {
			break
		}

		share := (opts.budget - failBytes - 2*(len(items)-1)) / len(pending)
		converted := false
		for _, i := range pending {
			itemOpts := opts
			itemOpts.budget = share
			text, err := renderDocument(ctx, items[i].doc, items[i].url, labels[i], items[i].extra, itemOpts, items[i].status, sum)
			if err != nil {
				// A budget failure and a deterministic view failure (missing or
				// ambiguous section, offset outside the view) are the item's
				// error entry; the entry names its URL. Any other error is a
				// bug and stays the call's error.
				var tooSmall *BudgetTooSmallError
				if !errors.As(err, &tooSmall) && !isDocumentViewError(err) {
					return "", err
				}
				failed[i] = true
				failEntries[i] = truncateBytes(failureEntry(labels[i], items[i].url, err.Error()), allow)
				converted = true
				continue
			}
			texts[i] = text
		}
		if !converted {
			break
		}
	}

	entries := make([]string, len(items))
	for i := range items {
		if failed[i] {
			entries[i] = failEntries[i]
		} else {
			entries[i] = texts[i]
		}
	}
	return strings.Join(entries, "\n\n"), nil
}

// failureEntry renders the entry of a batch item that could not be returned.
func failureEntry(label, url, text string) string {
	head := "##"
	if label != "" {
		head += " " + label
	}
	return head + " " + headerURL(url) + "\nERROR: " + text
}

// renderOutline renders the headings in v with section byte ranges, sizes and
// line numbers. A view without headings lists the openings of its blocks
// instead. The result never exceeds budget bytes.
func renderOutline(v view, url, label, extra string, budget int, status CacheStatus) (string, error) {
	sections := v.sections()
	var lines []string
	var starts []int
	var note func(int) string
	firstPath := ""
	if len(sections) == 0 {
		for _, block := range v.blocks() {
			lines = append(lines, fmt.Sprintf("- [%d–%d] %s", block.Start, block.End, outlineBlockOpening(v.doc, block)))
			starts = append(starts, block.Start)
		}
		note = func(n int) string {
			return fmt.Sprintf("… (+%d more blocks not shown; raise max_bytes)", n)
		}
	} else {
		for _, section := range sections {
			lines = append(lines, outlineHeadingLine(section))
			starts = append(starts, section.Start)
		}
		firstPath = sections[0].Heading.Path
		note = func(n int) string {
			return fmt.Sprintf("… (+%d more headings not shown; raise max_bytes or list a section)", n)
		}
	}

	header := outlineHeader(v, url, label, extra, len(sections), status)
	if len(sections) == 0 {
		header += "\n\n" + outlineNoHeadings
	}

	// The footer offers a section jump when the list has a heading that is
	// short enough to suggest and resolves; otherwise it only offers a question
	// and a byte offset.
	footer := func(next int) string {
		if !v.suggests(firstPath) {
			return fmt.Sprintf("Ask a question: question=\"…\", or start from a byte offset: offset=%d.", next)
		}
		return fmt.Sprintf("Read a section: section=\"%s\", or ask a question: question=\"…\", or start from a byte offset: offset=%d.", firstPath, next)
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
func outlineHeader(v view, url, label, extra string, headings int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", titleLine(label, v.doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", headerURL(url))
	fmt.Fprintf(&b, "Bytes: %d | Lines: %d | Headings: %d", v.doc.ContentEnd(), v.doc.LineCount(), headings)
	writeRefetchNote(&b, status)
	writeExtraNote(&b, extra)
	return b.String()
}

// outlineHeadingLine renders one heading indented by its level, with its
// section byte range, size and line number.
func outlineHeadingLine(section markdown.Section) string {
	h := section.Heading
	return fmt.Sprintf("%s- %s %s [%d–%d] %s KB L%d",
		strings.Repeat(" ", 2*(h.Level-1)),
		strings.Repeat("#", h.Level),
		clipPath(h.Text, maxLabelBytes),
		section.Start, section.End, kb(section.End-section.Start), h.Line)
}

// outlineBlockOpening returns the opening of block with its whitespace
// collapsed to single spaces and cut to outlineOpeningBytes.
func outlineBlockOpening(doc *markdown.Doc, block markdown.Block) string {
	return truncateBytes(strings.Join(strings.Fields(doc.Markdown[block.Start:block.End]), " "), outlineOpeningBytes)
}

// renderContent renders one page of v as the text the model reads: a header,
// the body between two rules, and a footer that says how to continue. The
// result never exceeds budget bytes. offset is a byte offset into the
// document; 0 starts at the beginning of the view.
func renderContent(v view, url, label, extra string, offset, budget int, status CacheStatus) (string, error) {
	doc := v.doc
	total := doc.ContentEnd()

	if v.scope() == "document" {
		if offset > total {
			return "", &offsetError{fmt.Sprintf("offset %d is beyond the end of the document (%d bytes)", offset, total)}
		}
	} else if offset != 0 && (offset < v.from || offset > v.to) {
		return "", &offsetError{fmt.Sprintf("offset %d is outside section %q (%d–%d bytes)", offset, v.section, v.from, v.to)}
	}

	firstPage := offset == 0
	if firstPage && v.scope() == "section" {
		offset = v.from
	}

	// A whole document that fits needs neither an outline nor a footer. A
	// section page always has one.
	wholeNeed := -1
	if v.scope() == "document" && firstPage {
		if page, ok := wholeDocumentPage(doc, total); ok {
			body := page.Text
			if total == 0 {
				body = emptyContent
			}
			out := contentHeader(v, url, label, extra, page.Start, page.End, total, status) +
				headerBodyRule + body + bodyFooterRule
			wholeNeed = len(out)
			if wholeNeed <= budget {
				return out, nil
			}
		}
	}

	outlineLine := ""
	if firstPage {
		outlineLine = compactOutline(v)
	}

	// The smallest page that shows text fixes the floor of the budget: its
	// header and footer, including the split note and the Next digits, are the
	// ones a retry at Need prints. The outline is not part of that floor.
	minPage, minLimit, minOK := minimalPage(v, offset)
	minBodyLen := minBodyBytes(total)
	if minOK && total > 0 && len(minPage.Text) > minBodyLen {
		minBodyLen = len(minPage.Text)
	}
	minNeed := 0
	if minOK {
		minNeed = contentOverhead(v, url, label, extra, minPage, total, status, firstPage) + minBodyLen
	} else {
		// The offset is not on a character boundary: no page starts there.
		empty := markdown.Page{Start: offset, End: offset, Next: v.to, Total: total}
		minNeed = contentOverhead(v, url, label, extra, empty, total, status, firstPage) + 1
	}
	// A first page may be cheaper without the footer than any paged one.
	if wholeNeed >= 0 && wholeNeed < minNeed {
		minNeed = wholeNeed
	}
	// The layout must always leave this much room for the body, even when the
	// page at this offset has no text to show.
	slot := minBodyBytes(total)

	layout := func(page markdown.Page, line string) (out string, avail, bodyLen int) {
		out, overhead, bodyLen := buildPage(v, url, label, extra, total, budget, status, line, page, firstPage)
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

		page, ok := pageAt(v, offset, limit)
		if !ok {
			// The limit cannot hold one whole character; this is never the
			// end of the range.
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
// hold one whole character; that is not the end of the range. An offset with
// nothing readable left in the range is the empty end page.
func pageAt(v view, offset, limit int) (markdown.Page, bool) {
	total := v.doc.ContentEnd()
	if offset >= v.to {
		return markdown.Page{Start: offset, End: offset, Next: -1, Total: total}, true
	}
	start := snapForward(v.doc.Markdown, offset)
	if start >= v.to || start >= v.contentEnd() {
		return markdown.Page{Start: start, End: v.to, Next: -1, Total: total}, true
	}
	page, ok := v.doc.ContentPage(offset, v.to, limit)
	if !ok {
		return markdown.Page{}, false
	}
	return finishPage(v, page), true
}

// finishPage extends a page that consumed the last block of the view to the
// end of the range, so the footer reports the end of the document or section
// instead of a next page that holds only blank space.
func finishPage(v view, page markdown.Page) markdown.Page {
	if page.Next == -1 || page.End < v.contentEnd() {
		return page
	}
	// This re-slices Text from the same page.Start, so it trims the same
	// leading newlines and page.TextStart still points at Text[0].
	page.Text = strings.Trim(v.doc.Markdown[page.Start:v.to], "\r\n")
	page.End = v.to
	page.Next = -1
	page.Split = false
	return page
}

// minimalPage returns the smallest page at offset that shows at least one byte
// of text, the body limit that produces it, and whether such a page exists.
// The end of the content is the empty end page.
func minimalPage(v view, offset int) (markdown.Page, int, bool) {
	total := v.doc.ContentEnd()
	if offset >= v.to {
		return markdown.Page{Start: offset, End: offset, Next: -1, Total: total}, 0, true
	}
	start := snapForward(v.doc.Markdown, offset)
	if start >= v.to || start >= v.contentEnd() {
		return markdown.Page{Start: start, End: v.to, Next: -1, Total: total}, 0, true
	}

	// The smallest text page starts at the first rune of the next block. A
	// page that starts in blank space only shows text once its limit reaches
	// that rune, or the whole block when the block is small enough to be kept
	// for its own page.
	candidates := make([]int, 0, 2*utf8.UTFMax+2)
	for l := 1; l <= utf8.UTFMax; l++ {
		candidates = append(candidates, l)
	}
	for _, block := range v.doc.Blocks {
		if block.End <= offset {
			continue
		}
		if block.Start >= v.to {
			break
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
		if page, ok := pageAt(v, offset, limit); ok && page.Text != "" {
			return page, limit, true
		}
	}
	return markdown.Page{}, 0, false
}

// snapForward returns the first UTF-8 boundary at or after i.
func snapForward(s string, i int) int {
	if i < 0 {
		return 0
	}
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return i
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
func buildPage(v view, url, label, extra string, total, budget int, status CacheStatus, outlineLine string, page markdown.Page, firstPage bool) (out string, overhead, bodyLen int) {
	header := contentHeader(v, url, label, extra, page.Start, page.End, total, status)
	footer := contentFooter(v, page, firstPage)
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
func contentOverhead(v view, url, label, extra string, page markdown.Page, total int, status CacheStatus, firstPage bool) int {
	return len(contentHeader(v, url, label, extra, page.Start, page.End, total, status)) +
		len(headerBodyRule) + len(bodyFooterRule) + len(contentFooter(v, page, firstPage))
}

// contentHeader renders the lines above the page body, without the outline.
// The Bytes line always shows absolute document offsets and the percentage of
// the view's range covered so far.
func contentHeader(v view, url, label, extra string, start, end, total int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", titleLine(label, v.doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", headerURL(url))
	pct := 100
	if span := v.to - v.from; span > 0 {
		pct = int(int64(end-v.from) * 100 / int64(span))
	}
	fmt.Fprintf(&b, "Bytes %d–%d of %d (%d%%)", start, end, total, pct)
	if v.section != "" {
		fmt.Fprintf(&b, "\nSection: %s", clipPath(v.section, maxPathBytes))
	}
	writeRefetchNote(&b, status)
	writeExtraNote(&b, extra)
	return b.String()
}

// writeExtraNote appends an additional header line, such as the path of the
// saved file. An empty extra adds nothing.
func writeExtraNote(b *strings.Builder, extra string) {
	if extra != "" {
		b.WriteString("\n")
		b.WriteString(extra)
	}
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

// contentTitle returns a document title for the header line: the title is
// reduced to one line, an empty title becomes "(untitled)" and the text is
// capped at maxTitleBytes. The title is untrusted, so it must not inject lines
// into the header.
func contentTitle(title string) string {
	return truncateBytes(cleanInline(display(title, "(untitled)")), maxTitleBytes)
}

// contentFooter renders the blank line and the lines after the page body. A
// page cut inside a block notes the cut only when a next page exists. The
// first page of a whole document also points at its first section and at
// question mode when the view has a heading.
func contentFooter(v view, page markdown.Page, firstPage bool) string {
	if page.Next == -1 {
		if v.scope() == "section" {
			return "\n\nEnd of section."
		}
		return "\n\nEnd of document."
	}
	lines := make([]string, 0, 2)
	if page.Split {
		lines = append(lines, splitNote)
	}
	if v.scope() == "section" {
		if v.suggests(v.section) {
			lines = append(lines, fmt.Sprintf("Next: offset=%d section=\"%s\".", page.Next, v.section))
		} else {
			lines = append(lines, fmt.Sprintf("Next: offset=%d.", page.Next))
		}
		return "\n\n" + strings.Join(lines, "\n")
	}
	next := fmt.Sprintf("Next: offset=%d.", page.Next)
	if firstPage {
		if path := v.firstHeadingPath(); v.suggests(path) {
			next += fmt.Sprintf(" Jump to a section: section=\"%s\".", path)
		}
		next += ` Specific fact: question="…".`
		next += ` Digest: mode=summary.`
	}
	lines = append(lines, next)
	return "\n\n" + strings.Join(lines, "\n")
}

// firstHeadingPath returns the path of the first heading inside the view, or
// "" when the view has no heading.
func (v view) firstHeadingPath() string {
	sections := v.sections()
	if len(sections) == 0 {
		return ""
	}
	return sections[0].Heading.Path
}

// compactOutline returns the first page's outline line: the level 1 and 2
// headings inside v with their section byte ranges, in order of appearance,
// capped at compactOutlineBytes including the hint about unlisted headings. It
// returns "" when the view has no such heading or not even one entry fits.
func compactOutline(v view) string {
	const (
		lead = "Outline: "
		sep  = " · "
	)
	entries := make([]string, 0, len(v.doc.Sections))
	for _, section := range v.sections() {
		if section.Heading.Level > outlineMaxLevel {
			continue
		}
		entries = append(entries, fmt.Sprintf("%s %s (%s–%s KB)",
			strings.Repeat("#", section.Heading.Level),
			clipPath(section.Heading.Text, maxLabelBytes),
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
