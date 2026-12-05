package markdown_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

func TestParseHeadingsSectionsAndPaths(t *testing.T) {
	md := "# Guide\n\nintro\n\n## Quick start\n\nsteps\n\n```go\n# not a heading\n```\n\n## API\n\ntext\n\n# Other\n\nx\n"
	doc := markdown.Parse("", md)

	if got, want := len(doc.Sections), 4; got != want {
		t.Fatalf("len(Sections) = %d, want %d", got, want)
	}
	want := []struct {
		level int
		text  string
		path  string
	}{
		{1, "Guide", "Guide"},
		{2, "Quick start", "Guide > Quick start"},
		{2, "API", "Guide > API"},
		{1, "Other", "Other"},
	}
	for i, w := range want {
		got := doc.Sections[i].Heading
		if got.Level != w.level || got.Text != w.text || got.Path != w.path {
			t.Errorf("Sections[%d] = (%d, %q, %q), want (%d, %q, %q)",
				i, got.Level, got.Text, got.Path, w.level, w.text, w.path)
		}
	}
	if got, want := doc.Sections[0].End, doc.Sections[3].Start; got != want {
		t.Errorf("Sections[0].End = %d, want Sections[3].Start %d", got, want)
	}
	if got, want := doc.Sections[1].End, doc.Sections[2].Start; got != want {
		t.Errorf("Sections[1].End = %d, want Sections[2].Start %d", got, want)
	}
	if got, want := doc.Sections[3].End, len(md); got != want {
		t.Errorf("Sections[3].End = %d, want len(md) %d", got, want)
	}
	if got, want := doc.Title, "Guide"; got != want {
		t.Errorf("Title = %q, want %q", got, want)
	}
	if got, want := markdown.Parse("Given", md).Title, "Given"; got != want {
		t.Errorf("Parse(\"Given\", md).Title = %q, want %q", got, want)
	}
	if got, want := doc.Length(), len(md); got != want {
		t.Errorf("Length() = %d, want %d", got, want)
	}
	if got, want := doc.Sections[0].Heading.Norm, "guide"; got != want {
		t.Errorf("Sections[0].Heading.Norm = %q, want %q", got, want)
	}
	if got, want := doc.Sections[2].Heading.Line, 13; got != want {
		t.Errorf("Sections[2].Heading.Line = %d, want %d", got, want)
	}
	if got, want := doc.Sections[0].Heading.Start, 0; got != want {
		t.Errorf("Sections[0].Heading.Start = %d, want %d", got, want)
	}
	if got, want := doc.Sections[0].Heading.End, len("# Guide\n"); got != want {
		t.Errorf("Sections[0].Heading.End = %d, want %d", got, want)
	}
}

func TestNormalizeTitle(t *testing.T) {
	tests := []struct{ in, want string }{
		{"**Quick**  start", "quick start"},
		{"[Guide](https://x.example)", "guide"},
		{"Fast\tStart ", "fast start"},
		{"安装 `go`", "安装 go"},
		{"<b>Bold</b> text", "bold text"},
		{"[A](https://x/A_(b))", "a"},
	}
	for _, tt := range tests {
		if got := markdown.NormalizeTitle(tt.in); got != tt.want {
			t.Errorf("NormalizeTitle(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestParseHandlesCRLF(t *testing.T) { // Review Focus 1
	doc := markdown.Parse("", "# A\r\n\r\ntext\r\n\r\n## B\r\n\r\nmore\r\n")
	if got, want := len(doc.Sections), 2; got != want {
		t.Fatalf("len(Sections) = %d, want %d", got, want)
	}
	if got, want := doc.Sections[0].Heading.Text, "A"; got != want {
		t.Errorf("Sections[0].Heading.Text = %q, want %q", got, want)
	}
	if got, want := doc.Sections[1].Heading.Path, "A > B"; got != want {
		t.Errorf("Sections[1].Heading.Path = %q, want %q", got, want)
	}
	// The comment in the task brief says 3, but the document has four
	// non-blank line runs: "# A", "text", "## B" and "more".
	if got, want := len(doc.Blocks), 4; got != want {
		t.Fatalf("len(Blocks) = %d, want %d", got, want)
	}
	page, ok := doc.ContentPage(0, doc.ContentEnd(), 20)
	if !ok {
		t.Fatal("ContentPage(0, ContentEnd(), 20) not ok")
	}
	if got, want := page.Text, "# A\r\n\r\ntext"; got != want {
		t.Errorf("page.Text = %q, want %q", got, want)
	}
	const rest = "\r\n## B\r\n\r\nmore\r\n"
	if got := doc.Markdown[page.Next:]; !strings.HasPrefix(got, rest) {
		t.Errorf("Markdown[Next:] = %q, want prefix %q", got, rest)
	}
}

func TestParsePathPartsUseNormalizedTitles(t *testing.T) {
	doc := markdown.Parse("", "## **API**\n\n## C#\n")
	api := doc.Sections[0].Heading
	if got, want := api.Path, "**API**"; got != want {
		t.Errorf("Heading.Path = %q, want %q", got, want)
	}
	if got, want := api.PathParts, []string{"api"}; !slices.Equal(got, want) {
		t.Errorf("Heading.PathParts = %v, want %v", got, want)
	}
	if got, want := doc.Sections[1].Heading.Text, "C#"; got != want {
		t.Errorf("Heading.Text = %q, want %q", got, want)
	}
}

func TestFenceClosesOnlyOnABareRun(t *testing.T) {
	doc := markdown.Parse("", "```\n```go\n# still fenced\n```\n\n# Heading\n")
	if got, want := len(doc.Sections), 1; got != want {
		t.Fatalf("len(Sections) = %d, want %d", got, want)
	}
	if got, want := doc.Sections[0].Heading.Text, "Heading"; got != want {
		t.Errorf("Heading.Text = %q, want %q", got, want)
	}
	if got, want := len(doc.Blocks), 2; got != want {
		t.Errorf("len(Blocks) = %d, want %d", got, want)
	}
}

func TestParseHeadingSyntax(t *testing.T) {
	md := "#   Spaced   #\n    # four spaces\n##\tTabbed\n####### seven\n#no space\n"
	doc := markdown.Parse("", md)
	want := []struct {
		level int
		text  string
	}{
		{1, "Spaced"},
		{2, "Tabbed"},
	}
	if got, wantLen := len(doc.Sections), len(want); got != wantLen {
		t.Fatalf("len(Sections) = %d, want %d", got, wantLen)
	}
	for i, w := range want {
		got := doc.Sections[i].Heading
		if got.Level != w.level || got.Text != w.text {
			t.Errorf("Sections[%d].Heading = (%d, %q), want (%d, %q)",
				i, got.Level, got.Text, w.level, w.text)
		}
	}
}

func TestLineCount(t *testing.T) {
	tests := []struct {
		md   string
		want int
	}{
		{"", 0},
		{"a", 1},
		{"a\n", 1},
		{"a\nb", 2},
		{"a\n\n", 2},
		{"a\r\nb\r\n", 2},
		{"a\rb", 2},
		{"\r\n", 1},
	}
	for _, tt := range tests {
		if got := markdown.Parse("", tt.md).LineCount(); got != tt.want {
			t.Errorf("Parse(%q).LineCount() = %d, want %d", tt.md, got, tt.want)
		}
	}
}

func TestContentEndIgnoresTrailingBlankLines(t *testing.T) {
	doc := markdown.Parse("", "a\n\n\n")
	if got, want := doc.ContentEnd(), 2; got != want {
		t.Errorf("ContentEnd() = %d, want %d", got, want)
	}
}
