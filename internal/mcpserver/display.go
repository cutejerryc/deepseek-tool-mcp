package mcpserver

import "fmt"

const (
	maxURLBytes    = 1000 // byte cap for the URL line in a header
	maxPathBytes   = 300  // byte cap for a heading path shown as information (Section: line)
	maxLabelBytes  = 200  // byte cap for passage labels, outline entries and search result titles
	maxEchoBytes   = 200  // byte cap for an echoed question
	suggestPathMax = 300  // longer heading paths are not offered as section= suggestions
)

// headerURL returns url for a header line, unchanged when it fits maxURLBytes.
// A longer URL is cut to the cap and followed by a marker with the number of
// bytes it hides.
func headerURL(url string) string {
	if len(url) <= maxURLBytes {
		return url
	}
	kept := truncateBytes(url, maxURLBytes)
	return kept + fmt.Sprintf("%s (+%d bytes)", ellipsis, len(url)-len(kept))
}

// clipPath returns path on one line and cut to at most max bytes, with an
// ellipsis when bytes were cut.
func clipPath(path string, max int) string {
	path = cleanInline(path)
	if len(path) <= max {
		return path
	}
	return truncateBytes(path, max) + ellipsis
}

// echoQuestion returns question on one line and cut to maxEchoBytes.
func echoQuestion(question string) string {
	return truncateBytes(cleanInline(question), maxEchoBytes)
}

// suggestable reports whether path is short enough to be offered as a
// section= suggestion unclipped. The caller must also check that the path
// resolves in the document (see view.suggests): a clipped or unresolvable path
// would not resolve.
func suggestable(path string) bool {
	return len(path) <= suggestPathMax
}
