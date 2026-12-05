package markdown_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

func TestBlocksKeepFencesIntact(t *testing.T) {
	md := "para one\n\n```go\na := 1\n\nb := 2\n```\n\npara two\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"
	doc := markdown.Parse("", md)
	if got, want := len(doc.Blocks), 4; got != want {
		t.Fatalf("len(Blocks) = %d, want %d", got, want)
	}
	fenceBlock := doc.Blocks[1]
	if got, want := fenceBlock.End-fenceBlock.Start, len("```go\na := 1\n\nb := 2\n```\n"); got != want {
		t.Errorf("fence block length = %d, want %d", got, want)
	}
}

func TestContentPageIsBlockAlignedAndLossless(t *testing.T) {
	md := "aaaa\n\nbbbbbb\n\ncc\n\ndddddddd\n" // blocks of 5, 7, 3 and 9 bytes
	doc := markdown.Parse("", md)
	p, ok := doc.ContentPage(0, doc.ContentEnd(), 14)
	if !ok {
		t.Fatal("ContentPage(0, ContentEnd(), 14) not ok")
	}
	if got, want := p.Text, "aaaa\n\nbbbbbb"; got != want {
		t.Errorf("page.Text = %q, want %q", got, want)
	}
	if got, want := p.Start, 0; got != want {
		t.Errorf("page.Start = %d, want %d", got, want)
	}
	if got, want := p.End, 13; got != want {
		t.Errorf("page.End = %d, want %d", got, want)
	}
	if got, want := p.Next, 13; got != want {
		t.Errorf("page.Next = %d, want %d", got, want)
	}
	if got, want := p.To, doc.ContentEnd(); got != want {
		t.Errorf("page.To = %d, want %d", got, want)
	}
	if got, want := p.Total, doc.ContentEnd(); got != want {
		t.Errorf("page.Total = %d, want %d", got, want)
	}
	if p.Split {
		t.Error("page.Split = true, want false")
	}

	p2, ok := doc.ContentPage(p.Next, doc.ContentEnd(), 14)
	if !ok {
		t.Fatal("ContentPage(p.Next, ContentEnd(), 14) not ok")
	}
	if got, want := p2.Text, "cc\n\ndddddddd"; got != want {
		t.Errorf("page2.Text = %q, want %q", got, want)
	}
	if got, want := p2.Start, 13; got != want {
		t.Errorf("page2.Start = %d, want %d", got, want)
	}
	if got, want := p2.End, len(md); got != want {
		t.Errorf("page2.End = %d, want %d", got, want)
	}
	if got, want := p2.Next, -1; got != want {
		t.Errorf("page2.Next = %d, want %d", got, want)
	}
	if p2.Split {
		t.Error("page2.Split = true, want false")
	}
}

func TestContentPageKeepsStraddlingTableAndFenceWhole(t *testing.T) {
	prefix := strings.Repeat("x", 30)
	table := "| a | b |\n|---|---|\n| 1 | 2 |\n"
	md := prefix + "\n\n" + table
	doc := markdown.Parse("", md)

	p, ok := doc.ContentPage(0, doc.ContentEnd(), 45)
	if !ok {
		t.Fatal("ContentPage(0, ContentEnd(), 45) not ok")
	}
	if got, want := p.Text, prefix; got != want {
		t.Errorf("page.Text = %q, want %q", got, want)
	}
	// The paragraph block ends after its newline, at byte 31.
	if got, want := p.End, 31; got != want {
		t.Errorf("page.End = %d, want %d", got, want)
	}
	if got, want := p.Next, 31; got != want {
		t.Errorf("page.Next = %d, want %d", got, want)
	}
	if p.Split {
		t.Error("page.Split = true, want false")
	}

	next, ok := doc.ContentPage(p.Next, doc.ContentEnd(), 45)
	if !ok {
		t.Fatal("ContentPage(p.Next, ContentEnd(), 45) not ok")
	}
	if got, want := next.Text, strings.TrimSuffix(table, "\n"); got != want {
		t.Errorf("next.Text = %q, want %q", got, want)
	}
	if got, want := next.Start, p.Next; got != want {
		t.Errorf("next.Start = %d, want %d", got, want)
	}
	if got, want := next.End, len(md); got != want {
		t.Errorf("next.End = %d, want %d", got, want)
	}
	if got, want := next.Next, -1; got != want {
		t.Errorf("next.Next = %d, want %d", got, want)
	}
	if next.Split {
		t.Error("next.Split = true, want false")
	}

	// The whole table is also returned when the caller resumes at byte 30.
	at30, ok := doc.ContentPage(30, doc.ContentEnd(), 45)
	if !ok {
		t.Fatal("ContentPage(30, ContentEnd(), 45) not ok")
	}
	if got, want := at30.Text, strings.TrimSuffix(table, "\n"); got != want {
		t.Errorf("page at 30 Text = %q, want %q", got, want)
	}

	fence := "```go\na := 1\nb := 2\nc := 3\n```\n"
	fenceMD := prefix + "\n\n" + fence
	fenceDoc := markdown.Parse("", fenceMD)
	fp, ok := fenceDoc.ContentPage(0, fenceDoc.ContentEnd(), 45)
	if !ok {
		t.Fatal("fence ContentPage(0, ContentEnd(), 45) not ok")
	}
	if got, want := fp.Text, prefix; got != want {
		t.Errorf("fence page.Text = %q, want %q", got, want)
	}
	if got, want := fp.End, 31; got != want {
		t.Errorf("fence page.End = %d, want %d", got, want)
	}
	if fp.Split {
		t.Error("fence page.Split = true, want false")
	}
	fp2, ok := fenceDoc.ContentPage(fp.Next, fenceDoc.ContentEnd(), 45)
	if !ok {
		t.Fatal("fence ContentPage(fp.Next, ContentEnd(), 45) not ok")
	}
	if got, want := fp2.Text, strings.TrimSuffix(fence, "\n"); got != want {
		t.Errorf("fence page2.Text = %q, want %q", got, want)
	}
	if got, want := fp2.End, len(fenceMD); got != want {
		t.Errorf("fence page2.End = %d, want %d", got, want)
	}
	if fp2.Split {
		t.Error("fence page2.Split = true, want false")
	}
}

func TestContentPageSplitsOversizedBlockAtLines(t *testing.T) {
	md := strings.Repeat("x", 100) + "\n" + strings.Repeat("y", 100) + "\n\nafter\n"
	doc := markdown.Parse("", md)
	p, ok := doc.ContentPage(0, doc.ContentEnd(), 150)
	if !ok {
		t.Fatal("ContentPage(0, ContentEnd(), 150) not ok")
	}
	if !p.Split {
		t.Error("page.Split = false, want true")
	}
	if got, want := p.Text, strings.Repeat("x", 100); got != want {
		t.Errorf("page.Text = %q, want %q", got, want)
	}
	if got, want := p.Next, 101; got != want {
		t.Errorf("page.Next = %d, want %d", got, want)
	}
	if got, want := p.End, 101; got != want {
		t.Errorf("page.End = %d, want %d", got, want)
	}

	p2, ok := doc.ContentPage(p.Next, doc.ContentEnd(), 150)
	if !ok {
		t.Fatal("ContentPage(p.Next, ContentEnd(), 150) not ok")
	}
	if got, want := p2.Text, strings.Repeat("y", 100)+"\n\nafter"; got != want {
		t.Errorf("page2.Text = %q, want %q", got, want)
	}
	if got, want := p2.Start, 101; got != want {
		t.Errorf("page2.Start = %d, want %d", got, want)
	}
	if got, want := p2.Next, -1; got != want {
		t.Errorf("page2.Next = %d, want %d", got, want)
	}
}

func TestContentPageCutsSingleHugeLine(t *testing.T) { // Review Focus 3
	doc := markdown.Parse("", strings.Repeat("字", 1000)) // one line, 3000 bytes
	p, ok := doc.ContentPage(0, doc.ContentEnd(), 100)
	if !ok {
		t.Fatal("ContentPage(0, ContentEnd(), 100) not ok")
	}
	if !p.Split {
		t.Error("page.Split = false, want true")
	}
	if got, want := len(p.Text), 99; got != want {
		t.Errorf("len(page.Text) = %d, want %d", got, want)
	}
	if !utf8.ValidString(p.Text) {
		t.Errorf("page.Text is not valid UTF-8: %q", p.Text)
	}
	if got, want := p.Next, 99; got != want {
		t.Errorf("page.Next = %d, want %d", got, want)
	}

	p2, ok := doc.ContentPage(p.Next, doc.ContentEnd(), 100)
	if !ok {
		t.Fatal("ContentPage(p.Next, ContentEnd(), 100) not ok")
	}
	if got, want := p2.Start, 99; got != want {
		t.Errorf("page2.Start = %d, want %d", got, want)
	}
}

func TestContentPageSnapsOffsetToRuneBoundary(t *testing.T) { // Review Focus 2
	md := strings.Repeat("a", 10) + "汉字汉字汉字"
	doc := markdown.Parse("", md)
	p, ok := doc.ContentPage(11, doc.ContentEnd(), 1000) // 11 falls inside 汉
	if !ok {
		t.Fatal("ContentPage(11, ContentEnd(), 1000) not ok")
	}
	// 汉 starts at byte 10 and is three bytes wide, so the next character
	// boundary after 11 is 13.
	if got, want := p.Start, 13; got != want {
		t.Errorf("page.Start = %d, want %d", got, want)
	}
	if !utf8.ValidString(p.Text) {
		t.Errorf("page.Text is not valid UTF-8: %q", p.Text)
	}
	if got, want := p.Text, "字汉字汉字"; got != want {
		t.Errorf("page.Text = %q, want %q", got, want)
	}
	if got, want := p.Next, -1; got != want {
		t.Errorf("page.Next = %d, want %d", got, want)
	}
}

func TestContentPageRejectsEmptyRanges(t *testing.T) {
	doc := markdown.Parse("", "text\n")
	if _, ok := doc.ContentPage(0, doc.ContentEnd(), 0); ok {
		t.Error("ContentPage with limit 0 is ok, want false")
	}
	if _, ok := doc.ContentPage(0, 0, 100); ok {
		t.Error("ContentPage with from == to is ok, want false")
	}
	if _, ok := doc.ContentPage(0, doc.ContentEnd(), -1); ok {
		t.Error("ContentPage with negative limit is ok, want false")
	}
}

func TestContentPageTextStartSkipsLeadingNewlines(t *testing.T) {
	tests := []struct {
		name     string
		md       string
		wantText string
		wantAt   int
	}{
		{"no blank lines", "body\n", "body", 0},
		{"lf blank line", "\nbody\n", "body", 1},
		{"lf blank lines", "\n\nbody\n", "body", 2},
		{"crlf blank lines", "\r\n\r\nbody\r\n", "body", 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := markdown.Parse("", tt.md)
			p, ok := doc.ContentPage(0, doc.ContentEnd(), 100)
			if !ok {
				t.Fatalf("ContentPage(0, %d, 100) not ok", doc.ContentEnd())
			}
			if got, want := p.Text, tt.wantText; got != want {
				t.Errorf("page.Text = %q, want %q", got, want)
			}
			if got, want := p.TextStart, tt.wantAt; got != want {
				t.Errorf("page.TextStart = %d, want %d", got, want)
			}
			if got, want := doc.Markdown[p.TextStart:p.TextStart+len(p.Text)], p.Text; got != want {
				t.Errorf("Markdown[TextStart:TextStart+len(Text)] = %q, want %q", got, want)
			}
		})
	}
}

func TestContentPageStopsAtRequestedEnd(t *testing.T) {
	doc := markdown.Parse("", "abcdef\n\nmore\n")
	p, ok := doc.ContentPage(0, 3, 100)
	if !ok {
		t.Fatal("ContentPage(0, 3, 100) not ok")
	}
	if got, want := p.Text, "abc"; got != want {
		t.Errorf("page.Text = %q, want %q", got, want)
	}
	if got, want := p.End, 3; got != want {
		t.Errorf("page.End = %d, want %d", got, want)
	}
	if got, want := p.Next, -1; got != want {
		t.Errorf("page.Next = %d, want %d", got, want)
	}
	if !p.Split {
		t.Error("page.Split = false, want true for an end inside a block")
	}
}
