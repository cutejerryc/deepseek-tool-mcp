package markdown

import (
	"fmt"
	"strings"
)

// ambiguousListed is the number of candidate headings an ambiguity error
// prints.
const ambiguousListed = 5

// SectionNotFoundError reports that no heading matches a section path.
type SectionNotFoundError struct{ Path string }

func (e *SectionNotFoundError) Error() string {
	return fmt.Sprintf("section %q not found. Call with mode=outline to list headings.", e.Path)
}

// AmbiguousSectionError reports that a section path matches more than one
// heading. Candidates are in order of appearance.
type AmbiguousSectionError struct {
	Path       string
	Candidates []Section
}

func (e *AmbiguousSectionError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "section %q matches %d headings; use a longer path such as \"A > B\":", e.Path, len(e.Candidates))
	for i, section := range e.Candidates {
		if i == ambiguousListed {
			fmt.Fprintf(&b, "\n… (+%d more)", len(e.Candidates)-i)
			break
		}
		fmt.Fprintf(&b, "\n- %s [%d–%d]", section.Heading.Path, section.Start, section.End)
	}
	b.WriteString("\nCall with mode=outline to list headings.")
	return b.String()
}

// ResolveSection returns the section whose heading path ends with path. Path is
// a heading such as "Quick start" or a path such as "Guide > Quick start"; each
// segment is trimmed and normalized and empty segments are dropped, so the
// given components must match the end of the heading's path. It reports an
// error when no heading or more than one heading matches.
func (d *Doc) ResolveSection(path string) (Section, error) {
	query := splitSectionPath(path)
	if len(query) == 0 {
		// An empty query would otherwise match every heading.
		return Section{}, &SectionNotFoundError{Path: path}
	}
	var matches []Section
	for _, section := range d.Sections {
		if hasPathSuffix(section.Heading.PathParts, query) {
			matches = append(matches, section)
		}
	}
	switch len(matches) {
	case 0:
		return Section{}, &SectionNotFoundError{Path: path}
	case 1:
		return matches[0], nil
	default:
		return Section{}, &AmbiguousSectionError{Path: path, Candidates: matches}
	}
}

// splitSectionPath normalizes the ">"-separated components of a section path.
func splitSectionPath(path string) []string {
	var parts []string
	for _, segment := range strings.Split(path, ">") {
		segment = NormalizeTitle(segment)
		if segment != "" {
			parts = append(parts, segment)
		}
	}
	return parts
}

// hasPathSuffix reports whether parts ends with query.
func hasPathSuffix(parts, query []string) bool {
	if len(query) > len(parts) {
		return false
	}
	offset := len(parts) - len(query)
	for i, part := range query {
		if parts[offset+i] != part {
			return false
		}
	}
	return true
}
