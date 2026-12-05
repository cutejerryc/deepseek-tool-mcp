package mcpserver

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// maxFilterDomains is the most hosts one include or exclude list may hold.
const maxFilterDomains = 5

// searchFilters holds the domain and time filters of deepseek_search.
type searchFilters struct {
	include, exclude []string
	timeRange        string // "" or "day", "week", "month", "year"
	after, before    string // "" or YYYY-MM-DD
}

// nowUTC returns the current UTC time. Tests replace it to pin relative ranges.
var nowUTC = func() time.Time { return time.Now().UTC() }

var errInvalidTimeRange = errors.New("time_range must be one of day, week, month, year")

// parseSearchFilters reads and validates the five filter fields of SearchInput.
func parseSearchFilters(in SearchInput) (searchFilters, error) {
	var f searchFilters
	var err error
	if f.include, err = parseFilterDomains("include_domains", in.IncludeDomains); err != nil {
		return searchFilters{}, err
	}
	if f.exclude, err = parseFilterDomains("exclude_domains", in.ExcludeDomains); err != nil {
		return searchFilters{}, err
	}

	if in.TimeRange != nil {
		f.timeRange = strings.TrimSpace(*in.TimeRange)
	}
	switch f.timeRange {
	case "", "day", "week", "month", "year":
	default:
		return searchFilters{}, errInvalidTimeRange
	}

	if in.After != nil {
		if f.after, err = parseFilterDate("after", *in.After); err != nil {
			return searchFilters{}, err
		}
	}
	if in.Before != nil {
		if f.before, err = parseFilterDate("before", *in.Before); err != nil {
			return searchFilters{}, err
		}
	}

	if f.timeRange != "" && f.after != "" {
		return searchFilters{}, errors.New("give either time_range or after, not both")
	}
	// Both dates are canonical YYYY-MM-DD, so string order is date order.
	if f.after != "" && f.before != "" && f.after > f.before {
		return searchFilters{}, errors.New("after must not be later than before")
	}
	return f, nil
}

// parseFilterDomains lowercases and validates one include or exclude list.
func parseFilterDomains(name string, domains []string) ([]string, error) {
	if len(domains) > maxFilterDomains {
		return nil, fmt.Errorf("%s accepts at most %d domains", name, maxFilterDomains)
	}
	if len(domains) == 0 {
		return nil, nil
	}
	out := make([]string, len(domains))
	for i, raw := range domains {
		domain := strings.ToLower(strings.TrimSpace(raw))
		if !isHostname(domain) {
			return nil, fmt.Errorf("%s entry %q is not a hostname", name, raw)
		}
		out[i] = domain
	}
	return out, nil
}

// isHostname reports whether domain contains only letters, digits, dots and dashes.
func isHostname(domain string) bool {
	if domain == "" {
		return false
	}
	for _, r := range domain {
		switch {
		case 'a' <= r && r <= 'z', '0' <= r && r <= '9', r == '.', r == '-':
		default:
			return false
		}
	}
	return true
}

// parseFilterDate trims and validates one YYYY-MM-DD filter date.
func parseFilterDate(name, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return "", fmt.Errorf("%s must be a date formatted YYYY-MM-DD", name)
	}
	return value, nil
}

// timeRangeAfter returns the YYYY-MM-DD start date of a relative time range.
func timeRangeAfter(now time.Time, timeRange string) (string, error) {
	days := 0
	switch timeRange {
	case "day":
		days = 1
	case "week":
		days = 7
	case "month":
		days = 30
	case "year":
		days = 365
	default:
		return "", errInvalidTimeRange
	}
	return now.AddDate(0, 0, -days).Format("2006-01-02"), nil
}

// composeQuery appends the filter operators to query in their fixed order and
// enforces the maxQueryRunes limit on the composed string.
func composeQuery(query string, f searchFilters) (string, error) {
	parts := []string{query}
	if len(f.include) > 0 {
		terms := make([]string, len(f.include))
		for i, domain := range f.include {
			terms[i] = "site:" + domain
		}
		parts = append(parts, strings.Join(terms, " OR "))
	}
	if len(f.exclude) > 0 {
		terms := make([]string, len(f.exclude))
		for i, domain := range f.exclude {
			terms[i] = "-site:" + domain
		}
		parts = append(parts, strings.Join(terms, " "))
	}
	if f.timeRange != "" {
		after, err := timeRangeAfter(nowUTC(), f.timeRange)
		if err != nil {
			return "", err
		}
		f.after = after
	}
	if f.after != "" {
		parts = append(parts, "after:"+f.after)
	}
	if f.before != "" {
		parts = append(parts, "before:"+f.before)
	}

	composed := strings.Join(parts, " ")
	if n := utf8.RuneCountInString(composed); n > maxQueryRunes {
		return "", fmt.Errorf("query with filters is %d characters (limit %d): %q. Use fewer domains or a shorter query.", n, maxQueryRunes, composed)
	}
	return composed, nil
}
