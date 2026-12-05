package mcpserver

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestResolveBudget(t *testing.T) {
	tenK, hundredK, fifteenHundred, tooSmall := 10000, 100000, 1500, 1999

	tests := []struct {
		name     string
		maxBytes *int
		maxChars *int
		want     int
		wantErr  string
	}{
		{"config only", nil, nil, 18000, ""},
		{"max_bytes shrinks", &tenK, nil, 10000, ""},
		{"max_bytes cannot grow", &hundredK, nil, 18000, ""},
		{"max_chars counts as bytes", nil, &fifteenHundred, 1500, ""},
		{"smallest wins", &tenK, &fifteenHundred, 1500, ""},
		{"max_bytes below minimum", &tooSmall, nil, 0, "max_bytes must be at least 2000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			budget, err := resolveBudget(18000, tt.maxBytes, tt.maxChars)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("resolveBudget() error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveBudget() error = %v", err)
			}
			if budget != tt.want {
				t.Errorf("resolveBudget() = %d, want %d", budget, tt.want)
			}
		})
	}
}

func TestCutText(t *testing.T) {
	tests := []struct {
		name        string
		in          string
		limit       int
		want        string
		wantPrinted int
		wantOrig    int
		wantCut     bool
	}{
		{"sentence boundary", "First sentence. Second one ends.", 30, "First sentence.", 15, 32, true},
		{"sentence boundary keeps closers", "He said \"Done.\" Next part here.", 18, "He said \"Done.\"", 15, 31, true},
		{"unicode sentence boundary", "第一句话。第二句话。", 20, "第一句话。", 15, 30, true},
		{"paragraph boundary", "First paragraph.\n\nSecond paragraph is much longer.", 34, "First paragraph.", 16, 50, true},
		{"line boundary", "First line here\nSecond line is much longer.", 30, "First line here", 15, 43, true},
		{"newline after a sentence", "He said \"Done.\"\nNext line here and longer.", 28, "He said \"Done.\"", 15, 42, true},
		{"hard cut", "abcdefghijklmnopqrstuvwxyz", 10, "abcdefg…", 7, 26, true},
		{"hard cut multibyte", "汉字汉字汉字", 8, "汉…", 3, 18, true},
		{"limit below ellipsis", "abcdef", 2, "", 0, 6, true},
		{"fits", "short", 100, "short", 5, 5, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kept, printed, orig, cut := cutText(tt.in, tt.limit)
			if kept != tt.want {
				t.Errorf("cutText(%q, %d) kept = %q, want %q", tt.in, tt.limit, kept, tt.want)
			}
			if printed != tt.wantPrinted {
				t.Errorf("cutText(%q, %d) printed = %d, want %d", tt.in, tt.limit, printed, tt.wantPrinted)
			}
			if orig != tt.wantOrig {
				t.Errorf("cutText(%q, %d) orig = %d, want %d", tt.in, tt.limit, orig, tt.wantOrig)
			}
			if cut != tt.wantCut {
				t.Errorf("cutText(%q, %d) cut = %t, want %t", tt.in, tt.limit, cut, tt.wantCut)
			}
			if !utf8.ValidString(kept) {
				t.Errorf("cutText(%q, %d) kept invalid UTF-8: %q", tt.in, tt.limit, kept)
			}
			if len(kept) > tt.limit {
				t.Errorf("cutText(%q, %d) kept %d bytes, over the limit", tt.in, tt.limit, len(kept))
			}
			if tt.wantCut && kept != strings.TrimRightFunc(kept, unicode.IsSpace) {
				t.Errorf("cutText(%q, %d) kept %q, which ends with whitespace", tt.in, tt.limit, kept)
			}
			if printed > len(kept) || printed > len(tt.in) || kept[:printed] != tt.in[:printed] {
				t.Errorf("cutText(%q, %d) printed = %d, not the source bytes kept", tt.in, tt.limit, printed)
			}
		})
	}
}

func TestTruncateBytes(t *testing.T) {
	tests := []struct {
		in   string
		max  int
		want string
	}{
		{"汉字汉字", 4, "汉"},
		{"abc", 10, "abc"},
		{"abc", 0, ""},
	}
	for _, tt := range tests {
		got := truncateBytes(tt.in, tt.max)
		if got != tt.want {
			t.Errorf("truncateBytes(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("truncateBytes(%q, %d) returned invalid UTF-8: %q", tt.in, tt.max, got)
		}
	}
}

func TestBudgetTooSmallError(t *testing.T) {
	err := (&BudgetTooSmallError{Budget: 1000, Need: 1340}).Error()
	want := "Budget 1000 bytes is too small for this page (need at least 1340)"
	if err != want {
		t.Errorf("Error() = %q, want %q", err, want)
	}
}
