package markdown_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

const sectionDoc = "# Guide\n\n## Quick start\n\na\n\n# API\n\n## Quick start\n\nb\n\n## Reference\n\nc\n"

func TestResolveSection(t *testing.T) {
	doc := markdown.Parse("", sectionDoc)

	s, err := doc.ResolveSection("api > QUICK  start")
	if err != nil {
		t.Fatalf("ResolveSection: %v", err)
	}
	if got, want := s.Heading.Path, "API > Quick start"; got != want {
		t.Errorf("Heading.Path = %q, want %q", got, want)
	}
	if got, want := s.Start, strings.Index(sectionDoc, "## Quick start\n\nb"); got != want {
		t.Errorf("Start = %d, want %d", got, want)
	}
	if got, want := s.End, strings.Index(sectionDoc, "## Reference"); got != want {
		t.Errorf("End = %d, want %d", got, want)
	}

	g, err := doc.ResolveSection("Guide")
	if err != nil {
		t.Fatalf("ResolveSection(Guide): %v", err)
	}
	if got, want := g.End, strings.Index(sectionDoc, "# API"); got != want {
		t.Errorf("Guide End = %d, want %d", got, want)
	}

	_, err = doc.ResolveSection("quick start")
	var ambiguous *markdown.AmbiguousSectionError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("ResolveSection(quick start) error = %v, want *AmbiguousSectionError", err)
	}
	if got, want := len(ambiguous.Candidates), 2; got != want {
		t.Fatalf("len(Candidates) = %d, want %d", got, want)
	}
	if got, want := ambiguous.Candidates[0].Heading.Path, "Guide > Quick start"; got != want {
		t.Errorf("Candidates[0].Path = %q, want %q", got, want)
	}
	if got, want := ambiguous.Candidates[1].Heading.Path, "API > Quick start"; got != want {
		t.Errorf("Candidates[1].Path = %q, want %q", got, want)
	}
	for _, want := range []string{`matches 2 headings`, "Guide > Quick start", "API > Quick start"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("ambiguous error missing %q:\n%s", want, err)
		}
	}

	_, err = doc.ResolveSection("Nope")
	var missing *markdown.SectionNotFoundError
	if !errors.As(err, &missing) {
		t.Fatalf("ResolveSection(Nope) error = %v, want *SectionNotFoundError", err)
	}
	for _, want := range []string{`section "Nope" not found`, "mode=outline"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("not-found error missing %q:\n%s", want, err)
		}
	}
}

func TestResolveSectionEmptyQueryNotFound(t *testing.T) {
	doc := markdown.Parse("", sectionDoc)

	for _, path := range []string{"", ">", "  ", "***"} {
		_, err := doc.ResolveSection(path)
		var missing *markdown.SectionNotFoundError
		if !errors.As(err, &missing) {
			t.Errorf("ResolveSection(%q) error = %v, want *SectionNotFoundError", path, err)
		}
	}
}

func TestResolveSectionAmbiguousListsAtMostFive(t *testing.T) {
	doc := markdown.Parse("", strings.Repeat("## Topic\n\nbody\n\n", 7))

	_, err := doc.ResolveSection("topic")
	var ambiguous *markdown.AmbiguousSectionError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("ResolveSection(topic) error = %v, want *AmbiguousSectionError", err)
	}
	if got, want := len(ambiguous.Candidates), 7; got != want {
		t.Fatalf("len(Candidates) = %d, want %d", got, want)
	}

	lines := strings.Split(err.Error(), "\n")
	if got, want := len(lines), 8; got != want {
		t.Fatalf("error has %d lines, want %d:\n%s", got, want, err)
	}
	if !strings.Contains(lines[7], "Call with mode=outline to list headings.") {
		t.Errorf("error does not end with the outline hint:\n%s", err)
	}
	if got, want := lines[6], "… (+2 more)"; got != want {
		t.Errorf("overflow line = %q, want %q", got, want)
	}
	for i, line := range lines[1:6] {
		if !strings.HasPrefix(line, "- Topic [") {
			t.Errorf("candidate line %d = %q, want a - Topic [start–end] line", i+1, line)
		}
	}
}
