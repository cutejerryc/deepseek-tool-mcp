package mcpserver

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHeaderURL(t *testing.T) {
	const short = "https://example.com/a?b=c"
	if got := headerURL(short); got != short {
		t.Errorf("headerURL(%q) = %q, want it unchanged", short, got)
	}

	const prefix = "https://example.com/"
	url := prefix + strings.Repeat("a", 5000-len(prefix))
	got := headerURL(url)
	marker := "… (+" + strconv.Itoa(len(url)-maxURLBytes) + " bytes)"
	if !strings.HasSuffix(got, marker) {
		t.Errorf("headerURL(5000-byte url) = %q, want it to end with %q", got, marker)
	}
	if max := maxURLBytes + len(marker); len(got) > max {
		t.Errorf("headerURL(5000-byte url) is %d bytes, want at most %d", len(got), max)
	}
	if !utf8.ValidString(got) {
		t.Errorf("headerURL(5000-byte url) is not valid UTF-8")
	}

	// The cap never lands inside a multi-byte character.
	cjk := "https://例子.example/" + strings.Repeat("路", 400)
	clipped := headerURL(cjk)
	if !utf8.ValidString(clipped) {
		t.Errorf("headerURL(cjk) is not valid UTF-8: %q", clipped)
	}
	kept, _, _ := strings.Cut(clipped, ellipsis)
	if !strings.HasPrefix(cjk, kept) {
		t.Errorf("headerURL(cjk) kept %q, which is not a prefix of the url", kept)
	}
}

func TestClipPath(t *testing.T) {
	const short = "Guide > Quick start"
	if got := clipPath(short, maxPathBytes); got != short {
		t.Errorf("clipPath(%q) = %q, want it unchanged", short, got)
	}

	long := strings.Repeat("a", 500)
	got := clipPath(long, maxPathBytes)
	if want := strings.Repeat("a", maxPathBytes) + ellipsis; got != want {
		t.Errorf("clipPath(500-byte path, %d) = %q, want %q", maxPathBytes, got, want)
	}

	if got, want := clipPath("a\nb", maxLabelBytes), "a b"; got != want {
		t.Errorf("clipPath(\"a\\nb\") = %q, want %q", got, want)
	}

	// A multi-byte path is cut on a rune boundary.
	cjk := clipPath(strings.Repeat("题", 100), maxLabelBytes)
	if !utf8.ValidString(cjk) {
		t.Errorf("clipPath(cjk) is not valid UTF-8: %q", cjk)
	}
	if max := maxLabelBytes + len(ellipsis); len(cjk) > max {
		t.Errorf("clipPath(cjk) is %d bytes, want at most %d", len(cjk), max)
	}
}

func TestSuggestable(t *testing.T) {
	if !suggestable(strings.Repeat("a", suggestPathMax)) {
		t.Errorf("suggestable(%d-byte path) = false, want true", suggestPathMax)
	}
	if suggestable(strings.Repeat("a", suggestPathMax+1)) {
		t.Errorf("suggestable(%d-byte path) = true, want false", suggestPathMax+1)
	}
}
