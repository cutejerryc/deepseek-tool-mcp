package mcpserver

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

func TestRenderPassages(t *testing.T) {
	doc := markdown.Parse("", "# Guide\n\n## Setup\n\ninstall go first\n\n## Usage\n\nrun the server\n\n")
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	text, err := renderPassages(v, "https://a.example", "", "", "install", 3, 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderPassages: %v", err)
	}
	for _, want := range []string{
		`Passages for "install" (1 shown, topk=3)`,
		"Guide > Setup",
		"install go first",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered passages missing %q:\n%s", want, text)
		}
	}
	if !strings.HasSuffix(text, "More passages: topk=5.") {
		t.Errorf("rendered passages does not end with the topk hint:\n%s", text)
	}
	if len(text) > 18000 {
		t.Errorf("rendered passages is %d bytes, over the 18000-byte budget", len(text))
	}

	none, err := renderPassages(v, "https://a.example", "", "", "nothinghere", 3, 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderPassages(no match): %v", err)
	}
	if !strings.Contains(none, "No passage matches") {
		t.Errorf("rendered passages missing the no-match note:\n%s", none)
	}
}

func TestRenderPassagesSectionFooter(t *testing.T) {
	doc := markdown.Parse("", "# Guide\n\n## Setup\n\ninstall go first\n\n## Usage\n\nrun the server\n")
	part, err := resolveView(doc, "Setup")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	text, err := renderPassages(part, "https://a.example", "", "", "install", 3, 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderPassages: %v", err)
	}
	for _, want := range []string{
		"Section: Guide > Setup",
		`Read the whole section: section="Guide > Setup".`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered passages missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "run the server") {
		t.Errorf("rendered passages include text outside the section:\n%s", text)
	}
}

func TestRenderPassagesBudgetTooSmall(t *testing.T) {
	doc := markdown.Parse("", "# Guide\n\n## Setup\n\ninstall go first\n")
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	for budget := 1; budget <= 800; budget++ {
		text, err := renderPassages(v, "https://a.example", "", "", "install", 3, budget, CacheFresh)
		if err == nil {
			if len(text) > budget {
				t.Fatalf("budget %d: output is %d bytes", budget, len(text))
			}
			if !utf8.ValidString(text) {
				t.Fatalf("budget %d: output is not valid UTF-8", budget)
			}
			continue
		}
		var tooSmall *BudgetTooSmallError
		if !errors.As(err, &tooSmall) {
			t.Fatalf("budget %d: error = %v, want *BudgetTooSmallError", budget, err)
		}
		if tooSmall.Budget != budget {
			t.Errorf("budget %d: BudgetTooSmallError.Budget = %d", budget, tooSmall.Budget)
		}
		if tooSmall.Need <= budget {
			t.Fatalf("budget %d: Need = %d, want a larger budget", budget, tooSmall.Need)
		}
		retry, err := renderPassages(v, "https://a.example", "", "", "install", 3, tooSmall.Need, CacheFresh)
		if err != nil {
			t.Fatalf("budget %d: retry at Need %d: %v", budget, tooSmall.Need, err)
		}
		if len(retry) > tooSmall.Need {
			t.Fatalf("budget %d: retry at Need %d is %d bytes", budget, tooSmall.Need, len(retry))
		}
		if !strings.Contains(retry, "install go first") {
			t.Fatalf("budget %d: retry at Need %d shows no passage:\n%s", budget, tooSmall.Need, retry)
		}
	}
}

func TestRenderPassagesCapsQuestionEcho(t *testing.T) {
	doc := markdown.Parse("", "# Guide\n\n## Setup\n\ninstall go first\n")
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	question := strings.Repeat("install ", 125) // 1000 bytes
	text, err := renderPassages(v, "https://a.example", "", "", question, 3, 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderPassages: %v", err)
	}
	if len(text) > 18000 {
		t.Errorf("rendered passages is %d bytes, over the 18000-byte budget", len(text))
	}
	const prefix = `Passages for "`
	lines := strings.Split(text, "\n")
	var header string
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			header = l
			break
		}
	}
	if header == "" {
		t.Fatalf("rendered passages has no Passages line:\n%s", text)
	}
	_, echoed, _ := strings.Cut(header, prefix)
	echoed, _, _ = strings.Cut(echoed, `" (`)
	if len(echoed) > 200 {
		t.Errorf("question echo is %d bytes, want at most 200", len(echoed))
	}
	if !utf8.ValidString(echoed) {
		t.Errorf("question echo is not valid UTF-8: %q", echoed)
	}
}

func TestRenderPassagesShrinksPassageCount(t *testing.T) {
	var md strings.Builder
	md.WriteString("# Guide\n\n")
	for i := 0; i < 5; i++ {
		fmt.Fprintf(&md, "## Part %d\n\ninstall step %d. %s\n\n", i, i, strings.Repeat("这是一段说明。", 100))
	}
	doc := markdown.Parse("", md.String())
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	shownRE := regexp.MustCompile(`\((\d+) shown, topk=5\)`)
	shown := func(t *testing.T, text string) int {
		t.Helper()
		m := shownRE.FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("output has no passage count:\n%s", text)
		}
		return mustAtoi(t, m[1])
	}

	// Five sections each yield one matching passage; the fixed layout leaves
	// room for fewer passages as the budget shrinks.
	tests := []struct {
		budget int
		want   int
	}{
		{1000, 2},
		{1400, 3},
		{1700, 4},
		{2000, 5},
		{6000, 5},
		{18000, 5},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("budget %d", tt.budget), func(t *testing.T) {
			text, err := renderPassages(v, "https://a.example", "", "", "install", 5, tt.budget, CacheFresh)
			if err != nil {
				t.Fatalf("renderPassages: %v", err)
			}
			if len(text) > tt.budget {
				t.Errorf("output is %d bytes, over the %d-byte budget", len(text), tt.budget)
			}
			if !utf8.ValidString(text) {
				t.Errorf("output is not valid UTF-8")
			}
			if got := shown(t, text); got != tt.want {
				t.Errorf("rendered %d passages, want %d:\n%s", got, tt.want, text)
			}
			if strings.Contains(text, "More passages:") {
				t.Errorf("topk=5 still suggests more passages:\n%s", text)
			}
		})
	}

	// A multi-hit layout below the passage minimum reports Need; a retry at
	// Need must show one passage within that budget.
	const tight = 400
	text, err := renderPassages(v, "https://a.example", "", "", "install", 5, tight, CacheFresh)
	if err == nil {
		t.Fatalf("budget %d rendered %d bytes, want a BudgetTooSmallError", tight, len(text))
	}
	var tooSmall *BudgetTooSmallError
	if !errors.As(err, &tooSmall) {
		t.Fatalf("budget %d: error = %v, want *BudgetTooSmallError", tight, err)
	}
	if tooSmall.Budget != tight {
		t.Errorf("BudgetTooSmallError.Budget = %d, want %d", tooSmall.Budget, tight)
	}
	if tooSmall.Need <= tight {
		t.Fatalf("Need = %d, want more than the budget %d", tooSmall.Need, tight)
	}
	retry, err := renderPassages(v, "https://a.example", "", "", "install", 5, tooSmall.Need, CacheFresh)
	if err != nil {
		t.Fatalf("retry at Need %d: %v", tooSmall.Need, err)
	}
	if len(retry) > tooSmall.Need {
		t.Errorf("retry at Need %d is %d bytes", tooSmall.Need, len(retry))
	}
	if got := shown(t, retry); got != 1 {
		t.Errorf("retry at Need rendered %d passages, want 1:\n%s", got, retry)
	}
	if !strings.Contains(retry, "install step 0.") {
		t.Errorf("retry at Need shows no matching passage:\n%s", retry)
	}
}

func TestRenderPassagesHardCutBounded(t *testing.T) {
	var md strings.Builder
	for i := 0; i < 5; i++ {
		// A 1600-byte line without sentence-ending punctuation: the splitter
		// has to hard-cut it, and "needle" appears only in the first half.
		md.WriteString("needle " + strings.Repeat("x", 793))
		md.WriteString(strings.Repeat("y", 800))
		md.WriteString("\n\n")
	}
	doc := markdown.Parse("", md.String())
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	text, err := renderPassages(v, "https://a.example", "", "", "needle", 5, 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderPassages: %v", err)
	}
	labelRE := regexp.MustCompile(`^\[(\d+)–(\d+)\]`)
	lines := 0
	for _, line := range strings.Split(text, "\n") {
		m := labelRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		lines++
		if got := mustAtoi(t, m[2]) - mustAtoi(t, m[1]); got > 800 {
			t.Errorf("passage range is %d bytes, want at most 800: %q", got, line)
		}
	}
	if lines != 5 {
		t.Errorf("rendered %d passages, want 5:\n%s", lines, text)
	}
	if !utf8.ValidString(text) {
		t.Errorf("output is not valid UTF-8")
	}
}

func TestRenderPassagesClipsLongHeadingPath(t *testing.T) {
	heading := strings.Repeat("p", 1000)
	doc := markdown.Parse("", "## "+heading+"\n\nneedle here\n")
	v, err := resolveView(doc, "")
	if err != nil {
		t.Fatalf("resolveView: %v", err)
	}

	out, err := renderPassages(v, "https://a.example", "", "", "needle", 3, 18000, CacheFresh)
	if err != nil {
		t.Fatalf("renderPassages: %v", err)
	}
	if strings.Contains(out, heading) {
		t.Errorf("passage label prints the unclipped heading path:\n%s", out)
	}
	clipped := strings.Repeat("p", maxLabelBytes) + ellipsis
	if !strings.Contains(out, clipped) {
		t.Errorf("passage label missing the clipped heading path %q:\n%s", clipped, out)
	}
	if !utf8.ValidString(out) {
		t.Errorf("rendered passages are not valid UTF-8")
	}
}
