package mcpserver

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// fixNow pins nowUTC to now and restores it when the test ends.
func fixNow(t *testing.T, now time.Time) {
	t.Helper()
	previous := nowUTC
	nowUTC = func() time.Time { return now }
	t.Cleanup(func() { nowUTC = previous })
}

// stringPtr returns a pointer to v.
func stringPtr(v string) *string { return &v }

func TestComposeQuery(t *testing.T) {
	fixNow(t, time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))

	tests := []struct {
		name    string
		query   string
		filters searchFilters
		want    string
	}{
		{
			name:  "no filters",
			query: "DeepSeek",
			want:  "DeepSeek",
		},
		{
			name:    "include and before",
			query:   "DeepSeek",
			filters: searchFilters{include: []string{"github.com", "huggingface.co"}, before: "2026-01-01"},
			want:    "DeepSeek site:github.com OR site:huggingface.co before:2026-01-01",
		},
		{
			name:    "exclude and time range",
			query:   "DeepSeek",
			filters: searchFilters{exclude: []string{"a.example", "b.example"}, timeRange: "week"},
			want:    "DeepSeek -site:a.example -site:b.example after:2026-11-28",
		},
		{
			name:    "all filters in order",
			query:   "DeepSeek",
			filters: searchFilters{include: []string{"github.com"}, exclude: []string{"a.example"}, after: "2026-01-01", before: "2026-02-01"},
			want:    "DeepSeek site:github.com -site:a.example after:2026-01-01 before:2026-02-01",
		},
		{
			name:    "time range day",
			query:   "DeepSeek",
			filters: searchFilters{timeRange: "day"},
			want:    "DeepSeek after:2026-12-04",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := composeQuery(tt.query, tt.filters)
			if err != nil {
				t.Fatalf("composeQuery(%q, %+v): %v", tt.query, tt.filters, err)
			}
			if got != tt.want {
				t.Errorf("composeQuery(%q, %+v) = %q, want %q", tt.query, tt.filters, got, tt.want)
			}
		})
	}

	t.Run("invalid time range", func(t *testing.T) {
		_, err := composeQuery("DeepSeek", searchFilters{timeRange: "hour"})
		if err == nil || !strings.Contains(err.Error(), "time_range must be one of day, week, month, year") {
			t.Fatalf("error = %v, want the time_range message", err)
		}
	})

	t.Run("composed query too long", func(t *testing.T) {
		query := strings.Repeat("a", 126)
		composed := query + " site:a.example"
		want := `query with filters is 141 characters (limit 128): "` + composed + `". Use fewer domains or a shorter query.`

		_, err := composeQuery(query, searchFilters{include: []string{"a.example"}})
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("length counts characters not bytes", func(t *testing.T) {
		query := strings.Repeat("测", 110) // 110 characters, 330 bytes
		got, err := composeQuery(query, searchFilters{before: "2026-01-01"})
		if err != nil {
			t.Fatalf("composeQuery: %v", err)
		}
		if want := query + " before:2026-01-01"; got != want {
			t.Errorf("composed query = %q, want %q", got, want)
		}
		if n := utf8.RuneCountInString(got); n != maxQueryRunes {
			t.Errorf("composed query has %d characters, want exactly %d", n, maxQueryRunes)
		}
		if len(got) <= maxQueryRunes {
			t.Fatalf("composed query is only %d bytes; the test needs it to exceed the byte count of the limit", len(got))
		}

		if _, err := composeQuery(strings.Repeat("测", 111), searchFilters{before: "2026-01-01"}); err == nil || !strings.Contains(err.Error(), "limit 128") {
			t.Fatalf("error = %v, want the length error", err)
		}
	})
}

func TestTimeRangeAfter(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		timeRange string
		want      string
	}{
		{"day", "2026-12-04"},
		{"week", "2026-11-28"},
		{"month", "2026-11-05"},
		{"year", "2025-12-05"},
	}
	for _, tt := range tests {
		t.Run(tt.timeRange, func(t *testing.T) {
			got, err := timeRangeAfter(now, tt.timeRange)
			if err != nil {
				t.Fatalf("timeRangeAfter(%q): %v", tt.timeRange, err)
			}
			if got != tt.want {
				t.Errorf("timeRangeAfter(%q) = %q, want %q", tt.timeRange, got, tt.want)
			}
		})
	}

	for _, bad := range []string{"", "hour", "Day"} {
		t.Run("invalid "+bad, func(t *testing.T) {
			if _, err := timeRangeAfter(now, bad); err == nil || !strings.Contains(err.Error(), "time_range must be one of day, week, month, year") {
				t.Fatalf("timeRangeAfter(%q) error = %v, want the time_range message", bad, err)
			}
		})
	}
}

func TestParseSearchFilters(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		f, err := parseSearchFilters(SearchInput{})
		if err != nil {
			t.Fatalf("parseSearchFilters: %v", err)
		}
		if want := (searchFilters{}); !reflect.DeepEqual(f, want) {
			t.Errorf("filters = %+v, want %+v", f, want)
		}
	})

	t.Run("lowercases domains and keeps empty values absent", func(t *testing.T) {
		f, err := parseSearchFilters(SearchInput{
			IncludeDomains: []string{"GitHub.COM", " HUGGINGFACE.co "},
			ExcludeDomains: []string{"A-1.Example"},
			TimeRange:      stringPtr("  "),
			After:          stringPtr(""),
			Before:         stringPtr(" 2026-12-05 "),
		})
		if err != nil {
			t.Fatalf("parseSearchFilters: %v", err)
		}
		want := searchFilters{
			include: []string{"github.com", "huggingface.co"},
			exclude: []string{"a-1.example"},
			before:  "2026-12-05",
		}
		if !reflect.DeepEqual(f, want) {
			t.Errorf("filters = %+v, want %+v", f, want)
		}
	})

	t.Run("five domains per list", func(t *testing.T) {
		domains := []string{"a.example", "b.example", "c.example", "d.example", "e.example"}
		f, err := parseSearchFilters(SearchInput{IncludeDomains: domains, ExcludeDomains: domains})
		if err != nil {
			t.Fatalf("parseSearchFilters: %v", err)
		}
		if len(f.include) != 5 || len(f.exclude) != 5 {
			t.Errorf("include = %v, exclude = %v, want 5 domains each", f.include, f.exclude)
		}
	})

	for _, timeRange := range []string{"day", "week", "month", "year"} {
		t.Run("time range "+timeRange, func(t *testing.T) {
			f, err := parseSearchFilters(SearchInput{TimeRange: stringPtr(timeRange)})
			if err != nil {
				t.Fatalf("parseSearchFilters: %v", err)
			}
			if f.timeRange != timeRange {
				t.Errorf("timeRange = %q, want %q", f.timeRange, timeRange)
			}
		})
	}

	t.Run("after equal to before is allowed", func(t *testing.T) {
		f, err := parseSearchFilters(SearchInput{After: stringPtr("2026-02-01"), Before: stringPtr("2026-02-01")})
		if err != nil {
			t.Fatalf("parseSearchFilters: %v", err)
		}
		if f.after != "2026-02-01" || f.before != "2026-02-01" {
			t.Errorf("after = %q, before = %q, want both 2026-02-01", f.after, f.before)
		}
	})

	tests := []struct {
		name    string
		in      SearchInput
		wantErr string
	}{
		{
			name:    "too many include domains",
			in:      SearchInput{IncludeDomains: []string{"a.example", "b.example", "c.example", "d.example", "e.example", "f.example"}},
			wantErr: "at most 5",
		},
		{
			name:    "too many exclude domains",
			in:      SearchInput{ExcludeDomains: []string{"a.example", "b.example", "c.example", "d.example", "e.example", "f.example"}},
			wantErr: "at most 5",
		},
		{
			name:    "not a hostname",
			in:      SearchInput{IncludeDomains: []string{"a/b"}},
			wantErr: "is not a hostname",
		},
		{
			name:    "empty hostname",
			in:      SearchInput{ExcludeDomains: []string{""}},
			wantErr: "is not a hostname",
		},
		{
			name:    "invalid time range",
			in:      SearchInput{TimeRange: stringPtr("hour")},
			wantErr: "time_range must be one of day, week, month, year",
		},
		{
			name:    "after with slashes",
			in:      SearchInput{After: stringPtr("2026/01/01")},
			wantErr: "after must be a date formatted YYYY-MM-DD",
		},
		{
			name:    "after on an impossible day",
			in:      SearchInput{After: stringPtr("2026-02-30")},
			wantErr: "after must be a date formatted YYYY-MM-DD",
		},
		{
			name:    "after without zero padding",
			in:      SearchInput{After: stringPtr("2026-1-1")},
			wantErr: "after must be a date formatted YYYY-MM-DD",
		},
		{
			name:    "after with trailing time",
			in:      SearchInput{After: stringPtr("2026-01-01T00:00:00Z")},
			wantErr: "after must be a date formatted YYYY-MM-DD",
		},
		{
			name:    "before with an impossible month",
			in:      SearchInput{Before: stringPtr("2026-13-01")},
			wantErr: "before must be a date formatted YYYY-MM-DD",
		},
		{
			name:    "time range and after together",
			in:      SearchInput{TimeRange: stringPtr("week"), After: stringPtr("2026-11-01")},
			wantErr: "give either time_range or after, not both",
		},
		{
			name:    "after later than before",
			in:      SearchInput{After: stringPtr("2026-02-02"), Before: stringPtr("2026-02-01")},
			wantErr: "after must not be later than before",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseSearchFilters(tt.in); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("parseSearchFilters(%+v) error = %v, want %q", tt.in, err, tt.wantErr)
			}
		})
	}
}
