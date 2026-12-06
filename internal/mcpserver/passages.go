package mcpserver

import (
	"fmt"
	"strings"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

const (
	defaultTopK     = 3
	maxTopK         = 5
	passageMaxBytes = 1500 // byte cap for one rendered passage
	passageMinBytes = 300  // least room one rendered passage needs
	snippetMaxBytes = 250  // byte cap for a search result's Snippet line
)

const passageNoMatch = "No passage matches the question lexically. Try other words, or read the section with mode=content."

// renderPassages renders the passages of v that best match question. It shows
// the best min(topk, matches) passages, fewer when the budget cannot give each
// at least passageMinBytes; each passage is cut to passageMaxBytes or its share
// of the budget. The result never exceeds budget bytes.
func renderPassages(v view, url, label, extra string, question string, topk, budget int, status CacheStatus) (string, error) {
	passages := v.doc.RankPassages(v.from, v.to, question, topk)
	if len(passages) == 0 {
		out := passageHeader(v, url, label, extra, question, 0, topk, status) + "\n\n" + passageNoMatch
		if len(out) > budget {
			return "", &BudgetTooSmallError{Budget: budget, Need: len(out)}
		}
		return out, nil
	}

	footer := passageFooter(passages[0], topk)
	// fixed returns the byte size of everything outside the passage texts.
	fixed := func(n int) int {
		size := len(passageHeader(v, url, label, extra, question, n, topk, status)) + 2
		for i := 0; i < n; i++ {
			size += len(passageLabel(passages[i]))
			if i > 0 {
				size += 2
			}
		}
		if footer != "" {
			size += 2 + len(footer)
		}
		return size
	}

	for n := len(passages); n >= 1; n-- {
		avail := budget - fixed(n)
		if avail < 0 {
			continue
		}
		limit := avail / n
		if limit > passageMaxBytes {
			limit = passageMaxBytes
		}
		if limit < passageMinBytes {
			continue
		}
		var b strings.Builder
		b.WriteString(passageHeader(v, url, label, extra, question, n, topk, status))
		b.WriteString("\n\n")
		for i, passage := range passages[:n] {
			if i > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(passageLabel(passage))
			text, _, _, _ := cutText(v.doc.Markdown[passage.Start:passage.End], limit)
			b.WriteString(text)
		}
		if footer != "" {
			b.WriteString("\n\n")
			b.WriteString(footer)
		}
		return b.String(), nil
	}
	return "", &BudgetTooSmallError{Budget: budget, Need: fixed(1) + passageMinBytes}
}

// passageHeader renders the lines above the passage list.
func passageHeader(v view, url, label, extra, question string, shown, topk int, status CacheStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", titleLine(label, v.doc.Title))
	fmt.Fprintf(&b, "URL: %s\n", headerURL(url))
	fmt.Fprintf(&b, "Passages for \"%s\" (%d shown, topk=%d)", echoQuestion(question), shown, topk)
	if v.section != "" {
		fmt.Fprintf(&b, "\nSection: %s", clipPath(v.section, maxPathBytes))
	}
	writeRefetchNote(&b, status)
	writeExtraNote(&b, extra)
	return b.String()
}

// passageLabel renders a passage's byte range and heading path line.
func passageLabel(p markdown.Passage) string {
	if p.Heading == "" {
		return fmt.Sprintf("[%d–%d]\n", p.Start, p.End)
	}
	return fmt.Sprintf("[%d–%d] %s\n", p.Start, p.End, clipPath(p.Heading, maxLabelBytes))
}

// passageFooter renders the hints after the last passage. A heading path that
// is too long to suggest is left out; a clipped path would not resolve.
func passageFooter(first markdown.Passage, topk int) string {
	parts := make([]string, 0, 2)
	if first.Heading != "" && suggestable(first.Heading) {
		parts = append(parts, fmt.Sprintf("Read the whole section: section=\"%s\".", first.Heading))
	}
	if topk < maxTopK {
		parts = append(parts, fmt.Sprintf("More passages: topk=%d.", maxTopK))
	}
	return strings.Join(parts, " ")
}
