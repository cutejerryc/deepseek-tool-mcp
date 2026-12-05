package mcpserver

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MinCallBytes  = 2000
	maxErrorBytes = 1000 // byte cap for error bodies

	ellipsis = "…"
)

// BudgetTooSmallError reports that a call budget cannot fit this page's minimum output.
type BudgetTooSmallError struct {
	Budget int
	Need   int
}

func (e *BudgetTooSmallError) Error() string {
	return fmt.Sprintf("Budget %d bytes is too small for this page (need at least %d)", e.Budget, e.Need)
}

// resolveBudget returns the effective byte budget for one call.
// Per-call limits may only shrink the configured budget.
func resolveBudget(configMax int, maxBytes, maxChars *int) (int, error) {
	budget := configMax
	if maxBytes != nil {
		if *maxBytes < MinCallBytes {
			return 0, fmt.Errorf("max_bytes must be at least %d", MinCallBytes)
		}
		if *maxBytes < budget {
			budget = *maxBytes
		}
	}
	// max_chars is interpreted as bytes and keeps no minimum of its own.
	if maxChars != nil && *maxChars < budget {
		budget = *maxChars
	}
	return budget, nil
}

// truncateBytes cuts s to at most max bytes without splitting a UTF-8 character.
func truncateBytes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// cutText shortens s to at most limit bytes, preferring a paragraph break, then
// a line break, then a sentence end near the limit.
// It returns the kept text, the number of source bytes that appear in it, the
// original byte length and whether a cut happened. The ellipsis a hard cut
// appends is not source text, and whitespace trimmed at a block or sentence
// boundary is not counted.
func cutText(s string, limit int) (kept string, printed, orig int, cut bool) {
	orig = len(s)
	if orig <= limit {
		return s, orig, orig, false
	}
	if limit < len(ellipsis) {
		return "", 0, orig, true
	}
	if end := blockEnd(s, limit); end > 0 {
		kept = strings.TrimRightFunc(s[:end], unicode.IsSpace)
		return kept, len(kept), orig, true
	}
	if end := sentenceEnd(s, limit); end > 0 {
		kept = strings.TrimRightFunc(s[:end], unicode.IsSpace)
		return kept, len(kept), orig, true
	}
	kept = truncateBytes(s, limit-len(ellipsis))
	return kept + ellipsis, len(kept), orig, true
}

// blockEnd returns the last byte offset in [limit/2, limit] at which the text
// ends a paragraph (a newline followed by a blank line or by the end of the
// text) or, when no paragraph ends there, a line. It returns 0 when neither
// kind of boundary exists.
func blockEnd(s string, limit int) int {
	min := limit / 2
	line, paragraph := 0, 0
	for i := 0; i < len(s) && i < limit; i++ {
		if s[i] != '\n' {
			continue
		}
		end := i + 1
		if end < min {
			continue
		}
		line = end
		if end == len(s) || s[end] == '\n' {
			paragraph = end
		}
	}
	if paragraph > 0 {
		return paragraph
	}
	return line
}

// sentenceEnd returns the last byte offset at or before limit that closes a
// sentence in [limit/2, limit]; it returns 0 when none qualifies.
func sentenceEnd(s string, limit int) int {
	min := limit / 2
	best := 0
	for i := 0; i < len(s) && i < limit; {
		r, size := utf8.DecodeRuneInString(s[i:])
		if i+size > limit {
			break
		}
		i += size
		if !isSentenceEnd(r) {
			continue
		}
		end := i
		for end < len(s) {
			next, nextSize := utf8.DecodeRuneInString(s[end:])
			if end+nextSize > limit || !isSentenceCloser(next) {
				break
			}
			end += nextSize
		}
		if end >= min {
			best = end
		}
	}
	return best
}

func isSentenceEnd(r rune) bool {
	switch r {
	case '.', '!', '?', ';', '。', '！', '？', '；':
		return true
	}
	return false
}

func isSentenceCloser(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '"', '\'', ')', ']', '}',
		'”', '’', '»', '）', '】', '」', '』', '》', '〉', '〕', '］', '｝':
		return true
	}
	return false
}
