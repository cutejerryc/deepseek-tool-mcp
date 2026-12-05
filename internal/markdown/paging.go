package markdown

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Page is one block-aligned slice of document content.
type Page struct {
	Text       string // Markdown[Start:End] without leading or trailing newlines
	TextStart  int    // offset of Text[0] in Markdown: Start plus the leading newlines trimmed from Text
	Start, End int
	Next       int  // End when End < To, otherwise -1
	To         int  // end of the requested read range
	Total      int  // the document's ContentEnd()
	Split      bool // the page ends inside a block
}

// ContentEnd returns the offset just past the last block, or 0 when the
// document has no blocks.
func (d *Doc) ContentEnd() int {
	if len(d.Blocks) == 0 {
		return 0
	}
	return d.Blocks[len(d.Blocks)-1].End
}

// ContentPage returns at most limit bytes of content from the range [from, to).
// A page starts and ends on a UTF-8 boundary and holds whole blocks while they
// fit; an oversized block is cut at a line or byte boundary. It reports false
// when the range is empty or no whole character fits.
func (d *Doc) ContentPage(from, to, limit int) (Page, bool) {
	if limit <= 0 {
		return Page{}, false
	}
	md := d.Markdown
	if from < 0 {
		from = 0
	}
	if to > len(md) {
		to = len(md)
	}
	if from >= to {
		return Page{}, false
	}
	start := snapForward(md, from)
	end := snapBack(md, to)
	if start >= end {
		return Page{}, false
	}

	pageEnd := start
	bi := firstBlockEndingAfter(d.Blocks, start)

	// Resume a block that an earlier page cut.
	if bi < len(d.Blocks) && d.Blocks[bi].Start < start {
		b := d.Blocks[bi]
		if b.End <= end && b.End-start <= limit {
			pageEnd = b.End
			bi++
		} else {
			complete := false
			pageEnd, complete = d.fillLines(start, b.End, end, limit, start, pageEnd)
			if !complete {
				return d.newPage(start, pageEnd, end)
			}
			bi++
		}
	}

	for bi < len(d.Blocks) {
		b := d.Blocks[bi]
		if b.Start >= end {
			break
		}
		if b.End <= end && b.End-start <= limit {
			pageEnd = b.End
			bi++
			continue
		}
		// A block that fits a page by itself is left whole for the next page
		// instead of being split after the content already taken.
		if b.End <= end && b.End-b.Start <= limit {
			if pageEnd == start && b.Start-start <= limit {
				// A page that starts in blank space takes only the gap so the
				// block still gets a page of its own.
				pageEnd = b.Start
			}
			break
		}
		complete := false
		pageEnd, complete = d.fillLines(b.Start, b.End, end, limit, start, pageEnd)
		if !complete {
			break
		}
		bi++
	}
	return d.newPage(start, pageEnd, end)
}

// fillLines adds whole lines from linePos up to blockEnd, never past to, and
// reports whether the whole block was consumed.
func (d *Doc) fillLines(linePos, blockEnd, to, limit, pageStart, pageEnd int) (int, bool) {
	for linePos < blockEnd && linePos < to {
		_, lineEnd := lineBounds(d.Markdown, linePos)
		avail := lineEnd
		if avail > to {
			avail = to
		}
		if avail-pageStart <= limit {
			pageEnd = avail
			linePos = avail
			continue
		}
		// Cut inside this line only when it is longer than a whole page or
		// when the page holds no line yet.
		if lineEnd-linePos > limit || pageEnd == pageStart {
			remaining := limit - (linePos - pageStart)
			cut := linePos + remaining
			if cut > avail {
				cut = avail
			}
			if cut = snapBack(d.Markdown, cut); cut > pageEnd {
				pageEnd = cut
			}
		}
		return pageEnd, false
	}
	return pageEnd, linePos >= blockEnd
}

// newPage builds the result of a page ending at end.
func (d *Doc) newPage(start, end, to int) (Page, bool) {
	if end <= start {
		return Page{}, false
	}
	text := strings.Trim(d.Markdown[start:end], "\r\n")
	textStart := start
	for textStart < end && (d.Markdown[textStart] == '\r' || d.Markdown[textStart] == '\n') {
		textStart++
	}
	next := -1
	if end < to {
		next = end
	}
	return Page{
		Text:      text,
		TextStart: textStart,
		Start:     start,
		End:       end,
		Next:      next,
		To:        to,
		Total:     d.ContentEnd(),
		Split:     endsInsideBlock(d.Blocks, end),
	}, true
}

// firstBlockEndingAfter returns the index of the first block ending after
// offset, or len(blocks) when there is none.
func firstBlockEndingAfter(blocks []Block, offset int) int {
	return sort.Search(len(blocks), func(i int) bool {
		return blocks[i].End > offset
	})
}

// endsInsideBlock reports whether offset falls strictly inside a block.
func endsInsideBlock(blocks []Block, offset int) bool {
	i := firstBlockEndingAfter(blocks, offset)
	return i < len(blocks) && blocks[i].Start < offset
}

// snapForward returns the first UTF-8 boundary at or after i.
func snapForward(s string, i int) int {
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return i
}

// snapBack returns the last UTF-8 boundary at or before i.
func snapBack(s string, i int) int {
	if i > len(s) {
		i = len(s)
	}
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}
