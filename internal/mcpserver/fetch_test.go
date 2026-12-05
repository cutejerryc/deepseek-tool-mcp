package mcpserver

import (
	"strings"
	"testing"
)

func TestParseFetchOptions(t *testing.T) {
	tests := []struct {
		name       string
		in         FetchInput
		wantMode   fetchMode
		wantBudget int
		wantOffset int
		wantErr    string
	}{
		{"defaults", FetchInput{}, modeContent, 18000, 0, ""},
		{"outline", FetchInput{Mode: "outline"}, modeOutline, 18000, 0, ""},
		{"outline case and spaces", FetchInput{Mode: "  Outline "}, modeOutline, 18000, 0, ""},
		{"bogus mode", FetchInput{Mode: "bogus"}, 0, 0, 0, "mode must be one of content, outline"},
		{"negative offset", FetchInput{Offset: intPtr(-1)}, 0, 0, 0, "offset must be 0 or greater"},
		{"max_chars below minimum", FetchInput{MaxChars: intPtr(999)}, 0, 0, 0, "max_chars must be between 1000 and 200000"},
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
		})
	}
}

func intPtr(v int) *int { return &v }
