package markdown

import (
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// passageSplitBytes is the largest byte range of one passage; a longer block is
// split into smaller pieces.
const passageSplitBytes = 800

// Passage is a document excerpt selected by its relevance to a question.
type Passage struct {
	Start, End int     // byte range into Doc.Markdown; End excludes a trailing newline
	Heading    string  // path of the nearest heading before the passage; "" before the first heading
	Score      float64 // lexical relevance to the question
}

// RankPassages returns at most k passages inside [from, to), ordered by
// document position. Passages start as blocks of at most passageSplitBytes;
// larger blocks are cut at line boundaries, and a line that is still too long
// is cut after a sentence end or, failing that, on a UTF-8 boundary. A block of
// heading lines only is not a candidate.
//
// Passages are scored with a BM25-style formula over ASCII words and CJK
// bigrams; a term that also occurs in the passage's heading path counts twice.
// Only the k best passages are kept, and adjacent ones are merged into one
// passage. An empty question or no lexical match returns no passages.
func (d *Doc) RankPassages(from, to int, question string, k int) []Passage {
	if k <= 0 {
		return nil
	}
	md := d.Markdown
	if from < 0 {
		from = 0
	}
	if to > len(md) {
		to = len(md)
	}
	from = snapForward(md, from)
	to = snapBack(md, to)
	if from >= to {
		return nil
	}
	query := uniqueTerms(question)
	if len(query) == 0 {
		return nil
	}

	headingStarts := make(map[int]bool, len(d.Sections))
	for _, section := range d.Sections {
		headingStarts[section.Heading.Start] = true
	}
	pieces := d.passagePieces(from, to, headingStarts)
	if len(pieces) == 0 {
		return nil
	}

	type scored struct {
		passage Passage
		tf      map[string]int
		length  int
	}
	docs := make([]scored, len(pieces))
	totalLength := 0
	for i, piece := range pieces {
		tokens := tokenize(md[piece.Start:piece.End])
		tf := make(map[string]int, len(tokens))
		for _, term := range tokens {
			tf[term]++
		}
		docs[i] = scored{passage: piece, tf: tf, length: len(tokens)}
		totalLength += len(tokens)
	}
	if totalLength == 0 {
		return nil
	}

	const k1, b = 1.2, 0.75
	total := float64(len(docs))
	avg := float64(totalLength) / total
	df := make(map[string]int, len(query))
	for _, term := range query {
		for _, doc := range docs {
			if doc.tf[term] > 0 {
				df[term]++
			}
		}
	}
	hits := make([]Passage, 0, len(docs))
	for _, doc := range docs {
		headingTerms := termSet(doc.passage.Heading)
		score := 0.0
		for _, term := range query {
			tf := doc.tf[term]
			if tf == 0 {
				continue
			}
			n := float64(df[term])
			idf := math.Log(1 + (total-n+0.5)/(n+0.5))
			contribution := idf * float64(tf) * (k1 + 1) /
				(float64(tf) + k1*(1-b+b*float64(doc.length)/avg))
			if headingTerms[term] {
				contribution *= 2
			}
			score += contribution
		}
		if score > 0 {
			hit := doc.passage
			hit.Score = score
			hits = append(hits, hit)
		}
	}
	if len(hits) == 0 {
		return nil
	}

	// Best score first; a tie goes to the earlier passage.
	sort.Slice(hits, func(a, b int) bool {
		if hits[a].Score != hits[b].Score {
			return hits[a].Score > hits[b].Score
		}
		return hits[a].Start < hits[b].Start
	})
	if len(hits) > k {
		hits = hits[:k]
	}

	// Merge selected passages that only have blank space between them, keeping
	// the higher score.
	sort.Slice(hits, func(a, b int) bool { return hits[a].Start < hits[b].Start })
	merged := hits[:1]
	for _, passage := range hits[1:] {
		last := &merged[len(merged)-1]
		if strings.TrimSpace(md[last.End:passage.Start]) == "" {
			last.End = passage.End
			if passage.Score > last.Score {
				last.Score = passage.Score
			}
			continue
		}
		merged = append(merged, passage)
	}
	return merged
}

// passagePieces splits the blocks that intersect [from, to) into passages. A
// block made of heading lines only is skipped.
func (d *Doc) passagePieces(from, to int, headingStarts map[int]bool) []Passage {
	md := d.Markdown
	var pieces []Passage
	for _, block := range d.Blocks {
		if block.End <= from || block.Start >= to {
			continue
		}
		start := block.Start
		if start < from {
			start = from
		}
		end := block.End
		if end > to {
			end = to
		}
		lines := blockLines(md, start, end)
		if len(lines) == 0 {
			continue
		}
		headingOnly := true
		for _, line := range lines {
			if !headingStarts[line.start] {
				headingOnly = false
				break
			}
		}
		if headingOnly {
			continue
		}
		heading := d.headingPathBefore(start)
		trimmed := trimNewlines(md, start, end)
		if trimmed <= start {
			continue
		}
		if trimmed-start <= passageSplitBytes {
			pieces = append(pieces, Passage{Start: start, End: trimmed, Heading: heading})
			continue
		}
		pieces = append(pieces, splitBlockLines(md, lines, heading)...)
	}
	return pieces
}

// lineRange is one line of a block: its start and the end of its content.
type lineRange struct{ start, contentEnd int }

// blockLines returns the lines of md[start:end], with the content end clamped
// to end.
func blockLines(md string, start, end int) []lineRange {
	var lines []lineRange
	for pos := start; pos < end; {
		contentEnd, next := lineBounds(md, pos)
		if contentEnd > end {
			contentEnd = end
		}
		lines = append(lines, lineRange{start: pos, contentEnd: contentEnd})
		if next <= pos || next >= end {
			break
		}
		pos = next
	}
	return lines
}

// trimNewlines returns the end of md[start:end] without trailing line breaks.
func trimNewlines(md string, start, end int) int {
	for end > start && (md[end-1] == '\n' || md[end-1] == '\r') {
		end--
	}
	return end
}

// splitBlockLines cuts an oversized block into passages of whole lines, each at
// most passageSplitBytes bytes. A line that is too long on its own is split
// further.
func splitBlockLines(md string, lines []lineRange, heading string) []Passage {
	var pieces []Passage
	add := func(start, end int) {
		if end > start {
			pieces = append(pieces, Passage{Start: start, End: end, Heading: heading})
		}
	}
	groupStart, groupEnd := -1, 0
	flush := func() {
		if groupStart >= 0 {
			add(groupStart, groupEnd)
			groupStart = -1
		}
	}
	for _, line := range lines {
		if line.contentEnd-line.start > passageSplitBytes {
			flush()
			for _, piece := range splitLongLine(md, line.start, line.contentEnd) {
				add(piece.start, piece.contentEnd)
			}
			continue
		}
		if groupStart < 0 {
			groupStart, groupEnd = line.start, line.contentEnd
			continue
		}
		if line.contentEnd-groupStart <= passageSplitBytes {
			groupEnd = line.contentEnd
			continue
		}
		flush()
		groupStart, groupEnd = line.start, line.contentEnd
	}
	flush()
	return pieces
}

// splitLongLine cuts one line into pieces of at most passageSplitBytes bytes,
// preferring an end just after sentence-ending punctuation.
func splitLongLine(md string, start, end int) []lineRange {
	var pieces []lineRange
	for start < end {
		if end-start <= passageSplitBytes {
			pieces = append(pieces, lineRange{start: start, contentEnd: end})
			break
		}
		room := start + passageSplitBytes
		cut := sentenceCut(md, start, end, room)
		if cut <= start {
			cut = snapBack(md, room)
		}
		if cut <= start {
			cut = snapForward(md, start+1)
			if cut > end {
				cut = end
			}
		}
		pieces = append(pieces, lineRange{start: start, contentEnd: cut})
		start = cut
	}
	return pieces
}

// sentenceCut returns the offset just past the last sentence end in
// (start, room] that ends the line or is followed by whitespace, or start when
// there is none. A CJK sentence mark ends a sentence without a following space.
func sentenceCut(md string, start, end, room int) int {
	if room > end {
		room = end
	}
	cut := start
	for i := start; i < room; {
		r, size := utf8.DecodeRuneInString(md[i:])
		if i+size > room {
			break
		}
		i += size
		if !isPassageSentenceEnd(r) {
			continue
		}
		if i < end && !isCJKSentenceEnd(r) && !startsWhitespace(md, i) {
			continue
		}
		cut = i
	}
	return cut
}

func startsWhitespace(s string, i int) bool {
	r, _ := utf8.DecodeRuneInString(s[i:])
	return unicode.IsSpace(r)
}

// isPassageSentenceEnd reports whether r ends a sentence.
func isPassageSentenceEnd(r rune) bool {
	switch r {
	case '.', '!', '?', ';', '。', '！', '？', '；':
		return true
	}
	return false
}

// isCJKSentenceEnd reports whether r is a CJK sentence-ending mark, which does
// not need a following space.
func isCJKSentenceEnd(r rune) bool {
	switch r {
	case '。', '！', '？', '；':
		return true
	}
	return false
}

// headingPathBefore returns the path of the nearest heading starting before
// offset.
func (d *Doc) headingPathBefore(offset int) string {
	i := sort.Search(len(d.Sections), func(i int) bool {
		return d.Sections[i].Start >= offset
	})
	if i == 0 {
		return ""
	}
	return d.Sections[i-1].Heading.Path
}

// tokenize splits s into lowercase ASCII words and CJK bigrams, in order.
func tokenize(s string) []string {
	var terms []string
	var word []rune
	var cjk []rune
	flushWord := func() {
		if len(word) > 0 {
			terms = append(terms, strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	flushCJK := func() {
		for i := 0; i+1 < len(cjk); i++ {
			terms = append(terms, string(cjk[i:i+2]))
		}
		cjk = cjk[:0]
	}
	for _, r := range s {
		switch {
		case isASCIIWordRune(r):
			flushCJK()
			word = append(word, r)
		case isCJKRune(r):
			flushWord()
			cjk = append(cjk, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return terms
}

// uniqueTerms returns tokenize(s) without duplicates, in order of first
// occurrence.
func uniqueTerms(s string) []string {
	seen := make(map[string]bool)
	var terms []string
	for _, term := range tokenize(s) {
		if seen[term] {
			continue
		}
		seen[term] = true
		terms = append(terms, term)
	}
	return terms
}

// termSet returns the terms of s as a set.
func termSet(s string) map[string]bool {
	set := make(map[string]bool)
	for _, term := range tokenize(s) {
		set[term] = true
	}
	return set
}

func isASCIIWordRune(r rune) bool {
	return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}
