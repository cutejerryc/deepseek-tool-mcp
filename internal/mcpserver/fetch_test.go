package mcpserver

import (
	"errors"
	"strings"
	"testing"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

const sectionDoc = "# Guide\n\n## Quick start\n\na\n\n# API\n\n## Quick start\n\nb\n\n## Reference\n\nc\n"

func TestResolveView(t *testing.T) {
	doc := markdown.Parse("", sectionDoc)

	whole, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView(document): %v", err)
	}
	if whole.from != 0 {
		t.Errorf("document from = %d, want 0", whole.from)
	}
	if got, want := whole.to, doc.ContentEnd(); got != want {
		t.Errorf("document to = %d, want %d", got, want)
	}
	if whole.section != "" {
		t.Errorf("document section = %q, want empty", whole.section)
	}
	if got, want := whole.scope(), "document"; got != want {
		t.Errorf("document scope = %q, want %q", got, want)
	}

	part, err := resolveView(doc, " API ")
	if err != nil {
		t.Fatalf("resolveView(section): %v", err)
	}
	if got, want := part.section, "API"; got != want {
		t.Errorf("section = %q, want %q", got, want)
	}
	if got, want := part.from, strings.Index(sectionDoc, "# API"); got != want {
		t.Errorf("section from = %d, want %d", got, want)
	}
	if got, want := part.to, doc.ContentEnd(); got != want {
		t.Errorf("section to = %d, want %d", got, want)
	}
	if got, want := part.scope(), "section"; got != want {
		t.Errorf("section scope = %q, want %q", got, want)
	}

	_, err = resolveView(doc, "quick start")
	var ambiguous *markdown.AmbiguousSectionError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("resolveView(quick start) error = %v, want *markdown.AmbiguousSectionError", err)
	}
}

func TestParseFetchOptions(t *testing.T) {
	tests := []struct {
		name        string
		in          FetchInput
		wantMode    fetchMode
		wantBudget  int
		wantOffset  int
		wantSection string
		wantErr     string
	}{
		{"defaults", FetchInput{}, modeContent, 18000, 0, "", ""},
		{"outline", FetchInput{Mode: "outline"}, modeOutline, 18000, 0, "", ""},
		{"outline case and spaces", FetchInput{Mode: "  Outline "}, modeOutline, 18000, 0, "", ""},
		{"section", FetchInput{Section: " API > Quick start "}, modeContent, 18000, 0, " API > Quick start ", ""},
		{"bogus mode", FetchInput{Mode: "bogus"}, 0, 0, 0, "", "mode must be one of content, outline, passages, summary"},
		{"negative offset", FetchInput{Offset: intPtr(-1)}, 0, 0, 0, "", "offset must be 0 or greater"},
		{"max_chars below minimum", FetchInput{MaxChars: intPtr(999)}, 0, 0, 0, "", "max_chars must be between 1000 and 200000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts, err := parseFetchOptions(tt.in, DefaultConfig())
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseFetchOptions error = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseFetchOptions: %v", err)
			}
			if opts.mode != tt.wantMode {
				t.Errorf("mode = %v, want %v", opts.mode, tt.wantMode)
			}
			if opts.budget != tt.wantBudget {
				t.Errorf("budget = %d, want %d", opts.budget, tt.wantBudget)
			}
			if opts.offset != tt.wantOffset {
				t.Errorf("offset = %d, want %d", opts.offset, tt.wantOffset)
			}
			if opts.section != tt.wantSection {
				t.Errorf("section = %q, want %q", opts.section, tt.wantSection)
			}
		})
	}
}

func TestParseFetchOptionsQuestion(t *testing.T) {
	tests := []struct {
		name         string
		in           FetchInput
		wantMode     fetchMode
		wantQuestion string
		wantTopK     int
		wantErr      string
	}{
		{"question selects passages", FetchInput{Question: "x"}, modePassages, "x", 3, ""},
		{"question is trimmed", FetchInput{Question: "  x  "}, modePassages, "x", 3, ""},
		{"topk", FetchInput{Question: "x", TopK: intPtr(5)}, modePassages, "x", 5, ""},
		{"topk alone is ignored", FetchInput{TopK: intPtr(5)}, modeContent, "", 3, ""},
		{"blank question selects content", FetchInput{Question: "   "}, modeContent, "", 3, ""},
		{"content with question", FetchInput{Mode: "content", Question: "x"}, 0, "", 0, "drop question or use one of those modes"},
		{"outline with question", FetchInput{Mode: "outline", Question: "x"}, 0, "", 0, "drop question or use one of those modes"},
		{"passages without question", FetchInput{Mode: "passages"}, 0, "", 0, "mode=passages requires question"},
		{"summary", FetchInput{Mode: "summary"}, modeSummary, "", 3, ""},
		{"summary with question", FetchInput{Mode: "summary", Question: "x"}, modeSummary, "x", 3, ""},
		{"summary ignores topk", FetchInput{Mode: "summary", TopK: intPtr(9)}, modeSummary, "", 3, ""},
		{"topk below range", FetchInput{Mode: "passages", Question: "x", TopK: intPtr(0)}, 0, "", 0, "topk must be between 1 and 5"},
		{"topk above range", FetchInput{Mode: "passages", Question: "x", TopK: intPtr(6)}, 0, "", 0, "topk must be between 1 and 5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts, err := parseFetchOptions(tt.in, DefaultConfig())
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseFetchOptions error = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseFetchOptions: %v", err)
			}
			if opts.mode != tt.wantMode {
				t.Errorf("mode = %v, want %v", opts.mode, tt.wantMode)
			}
			if opts.question != tt.wantQuestion {
				t.Errorf("question = %q, want %q", opts.question, tt.wantQuestion)
			}
			if opts.topk != tt.wantTopK {
				t.Errorf("topk = %d, want %d", opts.topk, tt.wantTopK)
			}
		})
	}
}

func intPtr(v int) *int { return &v }
