// Package markdown models a Markdown document as headings, sections and blocks
// and pages its content by byte range.
package markdown

import "strings"

// Heading is one ATX heading and its place in the heading tree.
type Heading struct {
	Level      int      // 1-6
	Text       string   // heading text without the hash marks
	Norm       string   // NormalizeTitle(Text)
	Path       string   // heading text path, joined with " > "
	PathParts  []string // NormalizeTitle of each element of Path
	Start, End int      // byte range of the heading line; End follows its newline
	Line       int      // 1-based line number
}

// Section is a heading and the content up to the next heading of the same or a
// higher level.
type Section struct {
	Heading    Heading
	Start, End int
}

// Block is a run of consecutive non-blank lines. Blank lines inside a fenced
// code block do not split it.
type Block struct{ Start, End int }

// Doc is a parsed Markdown document. Every offset is a byte offset into
// Markdown.
type Doc struct {
	Title    string
	Markdown string
	Sections []Section // in order of appearance
	Blocks   []Block   // in order of appearance
}

// Parse indexes md. When title is empty the first level-1 heading's text is
// used, and when there is none the title stays empty.
func Parse(title, md string) *Doc {
	headings := parseHeadings(md)
	doc := &Doc{
		Title:    title,
		Markdown: md,
		Sections: buildSections(headings, len(md)),
		Blocks:   parseBlocks(md),
	}
	if doc.Title == "" {
		for _, s := range doc.Sections {
			if s.Heading.Level == 1 {
				doc.Title = s.Heading.Text
				break
			}
		}
	}
	return doc
}

// Length returns the byte length of the document.
func (d *Doc) Length() int { return len(d.Markdown) }

// CountLines returns the number of lines in text; a line ends at "\n" or at a
// "\r" not followed by "\n", and a final unterminated line counts.
func CountLines(text string) int {
	count := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\n':
			count++
		case '\r':
			if i+1 == len(text) || text[i+1] != '\n' {
				count++
			}
		}
	}
	if len(text) > 0 && text[len(text)-1] != '\n' && text[len(text)-1] != '\r' {
		count++
	}
	return count
}

// LineCount returns the number of lines; a final unterminated line counts.
func (d *Doc) LineCount() int { return CountLines(d.Markdown) }

// NormalizeTitle reduces a heading or label to a comparable form: links keep
// their text, HTML tags and inline markers are dropped, letters are lowercased
// and whitespace runs collapse to one space.
func NormalizeTitle(s string) string {
	s = dropHTMLTags(s)
	s = dropLinkTargets(s)
	s = strings.Map(func(r rune) rune {
		switch r {
		case '*', '_', '`':
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// parseHeadings returns the ATX headings outside fenced code blocks.
func parseHeadings(md string) []Heading {
	var headings []Heading
	var open fence
	line := 0
	for start := 0; start < len(md); {
		contentEnd, next := lineBounds(md, start)
		content := md[start:contentEnd]
		line++
		if open.active() {
			if open.closes(content) {
				open = fence{}
			}
			start = next
			continue
		}
		if f, ok := openFence(content); ok {
			open = f
			start = next
			continue
		}
		if level, text, ok := atxHeading(content); ok {
			headings = append(headings, Heading{
				Level: level,
				Text:  text,
				Start: start,
				End:   next,
				Line:  line,
			})
		}
		start = next
	}
	return headings
}

// buildSections fills the derived heading fields and pairs each heading with
// its section range.
func buildSections(headings []Heading, mdLen int) []Section {
	type frame struct {
		level int
		text  string
		norm  string
	}
	var path []frame
	for i := range headings {
		h := &headings[i]
		h.Norm = NormalizeTitle(h.Text)
		for len(path) > 0 && path[len(path)-1].level >= h.Level {
			path = path[:len(path)-1]
		}
		path = append(path, frame{h.Level, h.Text, h.Norm})
		parts := make([]string, len(path))
		texts := make([]string, len(path))
		for j, f := range path {
			parts[j] = f.norm
			texts[j] = f.text
		}
		h.PathParts = parts
		h.Path = strings.Join(texts, " > ")
	}

	sections := make([]Section, len(headings))
	var open []int
	for i, h := range headings {
		for len(open) > 0 && headings[open[len(open)-1]].Level >= h.Level {
			sections[open[len(open)-1]].End = h.Start
			open = open[:len(open)-1]
		}
		sections[i] = Section{Heading: h, Start: h.Start, End: mdLen}
		open = append(open, i)
	}
	return sections
}

// parseBlocks returns the runs of non-blank lines, keeping fenced code blocks
// whole. Both fence lines belong to the block.
func parseBlocks(md string) []Block {
	var blocks []Block
	start := -1
	end := 0
	var open fence
	for pos := 0; pos < len(md); {
		contentEnd, next := lineBounds(md, pos)
		content := md[pos:contentEnd]
		switch {
		case open.active():
			if open.closes(content) {
				open = fence{}
			}
			end = next
		case isBlankLine(content):
			if start >= 0 {
				blocks = append(blocks, Block{Start: start, End: end})
				start = -1
			}
		default:
			if f, ok := openFence(content); ok {
				open = f
			}
			if start < 0 {
				start = pos
			}
			end = next
		}
		pos = next
	}
	if start >= 0 {
		blocks = append(blocks, Block{Start: start, End: end})
	}
	return blocks
}

// fence is an open fenced code block.
type fence struct {
	char  byte
	count int
}

func (f fence) active() bool { return f.char != 0 }

// closes reports whether line closes the fence. A closing run may only be
// followed by spaces or tabs.
func (f fence) closes(line string) bool {
	indent, ok := fenceIndent(line)
	if !ok {
		return false
	}
	i := indent
	for i < len(line) && line[i] == f.char {
		i++
	}
	if i-indent < f.count {
		return false
	}
	for ; i < len(line); i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return false
		}
	}
	return true
}

// openFence reports the fence line opens, if any.
func openFence(line string) (fence, bool) {
	indent, ok := fenceIndent(line)
	if !ok || indent == len(line) {
		return fence{}, false
	}
	c := line[indent]
	if c != '`' && c != '~' {
		return fence{}, false
	}
	count := 0
	for i := indent; i < len(line) && line[i] == c; i++ {
		count++
	}
	if count < 3 {
		return fence{}, false
	}
	return fence{char: c, count: count}, true
}

// fenceIndent returns the offset of the first byte after up to three leading
// spaces; ok is false when the line is indented further.
func fenceIndent(line string) (int, bool) {
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	return i, i <= 3
}

// atxHeading reports the level and text of an ATX heading line.
func atxHeading(line string) (int, string, bool) {
	indent, ok := fenceIndent(line)
	if !ok {
		return 0, "", false
	}
	level := 0
	for i := indent; i < len(line) && line[i] == '#'; i++ {
		level++
	}
	if level < 1 || level > 6 {
		return 0, "", false
	}
	rest := line[indent+level:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	text := strings.TrimSpace(rest)
	if i := len(text); i > 0 {
		j := i
		for j > 0 && text[j-1] == '#' {
			j--
		}
		// A closing run counts only when a space or tab precedes it.
		if j < i && (j == 0 || text[j-1] == ' ' || text[j-1] == '\t') {
			text = strings.TrimSpace(text[:j])
		}
	}
	return level, text, true
}

// isBlankLine reports whether line is empty or holds only spaces and tabs.
func isBlankLine(line string) bool {
	for i := 0; i < len(line); i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return false
		}
	}
	return true
}

// lineBounds returns the end of the line content and the start of the next
// line. A line ends at "\n", "\r\n" or a lone "\r".
func lineBounds(s string, start int) (contentEnd, next int) {
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '\n':
			return i, i + 1
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				return i, i + 2
			}
			return i, i + 1
		}
	}
	return len(s), len(s)
}

// dropHTMLTags removes tag-like "<...>" spans.
func dropHTMLTags(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '<' && i+1 < len(s) && isTagStart(s[i+1]) {
			if j := strings.IndexByte(s[i:], '>'); j >= 0 {
				i += j
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isTagStart(c byte) bool {
	return c == '/' || c == '!' || c == '?' ||
		'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// dropLinkTargets rewrites "[text](target)" to "text".
func dropLinkTargets(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '[' {
			b.WriteByte(s[i])
			continue
		}
		close := strings.IndexByte(s[i+1:], ']')
		if close < 0 {
			b.WriteByte(s[i])
			continue
		}
		close += i + 1
		if close+1 >= len(s) || s[close+1] != '(' {
			b.WriteByte(s[i])
			continue
		}
		end := matchParen(s, close+1)
		if end < 0 {
			b.WriteByte(s[i])
			continue
		}
		b.WriteString(s[i+1 : close])
		i = end
	}
	return b.String()
}

// matchParen returns the index of the parenthesis closing the one at open.
func matchParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
