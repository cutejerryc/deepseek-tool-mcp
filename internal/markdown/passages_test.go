package markdown_test

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

func TestRankPassagesRanksAndMergesAdjacent(t *testing.T) {
	const md = "alpha beta\n\ngamma delta\n\nalpha alpha\n\nalpha alpha gamma\n"
	doc := markdown.Parse("", md)

	ps := doc.RankPassages(0, doc.ContentEnd(), "alpha", 2)
	if len(ps) != 1 {
		t.Fatalf("RankPassages(alpha, 2) = %+v, want one passage: the two best are adjacent and merge", ps)
	}
	if got, want := ps[0].Start, 25; got != want {
		t.Errorf("Start = %d, want %d", got, want)
	}
	if got, want := ps[0].End, 55; got != want {
		t.Errorf("End = %d, want %d", got, want)
	}

	one := doc.RankPassages(0, doc.ContentEnd(), "alpha", 1)
	if len(one) != 1 {
		t.Fatalf("RankPassages(alpha, 1) = %+v, want one passage", one)
	}
	if got, want := one[0].Start, 25; got != want {
		t.Errorf("top passage Start = %d, want %d", got, want)
	}
	if got, want := one[0].End, 36; got != want {
		t.Errorf("top passage End = %d, want %d (trailing newline excluded)", got, want)
	}
}

func TestRankPassagesHeadingBoost(t *testing.T) {
	const md = "## Run guide\n\nrun it\n\n## Remove\n\nrun it\n"
	doc := markdown.Parse("", md)

	ps := doc.RankPassages(0, doc.ContentEnd(), "run", 2)
	if len(ps) != 2 {
		t.Fatalf("RankPassages(run, 2) = %+v, want two passages", ps)
	}
	if got, want := ps[0].Heading, "Run guide"; got != want {
		t.Errorf("ps[0].Heading = %q, want %q", got, want)
	}
	if got, want := ps[0].Start, strings.Index(md, "run it"); got != want {
		t.Errorf("ps[0].Start = %d, want %d", got, want)
	}
	if got, want := ps[1].Heading, "Remove"; got != want {
		t.Errorf("ps[1].Heading = %q, want %q", got, want)
	}
}

func TestRankPassagesCJKBigram(t *testing.T) {
	// The unrelated middle paragraph keeps the two matching paragraphs from
	// being adjacent: adjacent hits merge into one passage.
	const md = "本节介绍快速开始的方法。\n\n中间一段无关的话。\n\n这是一个缓慢开始的例子。\n"
	doc := markdown.Parse("", md)

	ps := doc.RankPassages(0, doc.ContentEnd(), "快速开始", 2)
	if len(ps) != 2 {
		t.Fatalf("RankPassages(快速开始, 2) = %+v, want two passages", ps)
	}
	// The first paragraph matches 快速, 速开 and 开始; the last one only 开始.
	if got, want := ps[0].Start, 0; got != want {
		t.Errorf("ps[0].Start = %d, want %d", got, want)
	}
	if got, want := ps[1].Start, strings.LastIndex(md, "这是"); got != want {
		t.Errorf("ps[1].Start = %d, want %d", got, want)
	}
}

func TestRankPassagesNoMatch(t *testing.T) {
	doc := markdown.Parse("", "alpha beta\n")
	if ps := doc.RankPassages(0, doc.ContentEnd(), "zzz", 3); len(ps) != 0 {
		t.Errorf("RankPassages(zzz, 3) = %+v, want no passages", ps)
	}
}

func TestRankPassagesSkipsHeadingOnlyBlocks(t *testing.T) {
	doc := markdown.Parse("", "## alpha\n\nbody\n")
	if ps := doc.RankPassages(0, doc.ContentEnd(), "alpha", 3); len(ps) != 0 {
		t.Errorf("RankPassages(alpha, 3) = %+v, want no passages for a heading-only block", ps)
	}
}

func TestRankPassagesRespectsRange(t *testing.T) {
	md := "## 标题\n\n" + strings.Repeat("这是一段很长的中文正文，", 100) + "\n\n结束段。\n"
	doc := markdown.Parse("", md)
	from := strings.Index(md, "这") + 1 // inside the first 这
	to := strings.LastIndex(md, "结束段。") + 3

	ps := doc.RankPassages(from, to, "正文", 3)
	if len(ps) == 0 {
		t.Fatal("RankPassages(正文) returned no passages")
	}
	for i, p := range ps {
		if p.Start < from || p.End > to {
			t.Errorf("passage %d = [%d–%d), want it inside [%d, %d)", i, p.Start, p.End, from, to)
		}
		if p.Start >= p.End {
			t.Errorf("passage %d has an empty range [%d–%d)", i, p.Start, p.End)
		}
		if text := md[p.Start:p.End]; !utf8.ValidString(text) {
			t.Errorf("passage %d is not valid UTF-8: %q", i, text)
		}
	}
}

func TestRankPassagesSplitsLongLineAtSentences(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&b, "Sentence number %03d is here. ", i)
	}
	md := b.String()
	doc := markdown.Parse("", md)

	ps := doc.RankPassages(0, doc.ContentEnd(), "199", 1)
	if len(ps) != 1 {
		t.Fatalf("RankPassages(199, 1) = %+v, want one passage", ps)
	}
	text := md[ps[0].Start:ps[0].End]
	if !strings.Contains(text, "199") {
		t.Errorf("passage does not contain the match:\n%s", text)
	}
	if len(text) > 800 {
		t.Errorf("passage is %d bytes, want at most 800", len(text))
	}
	if !utf8.ValidString(text) {
		t.Errorf("passage is not valid UTF-8")
	}
}

func TestRankPassagesCJKLongLineKeepsRunesWhole(t *testing.T) {
	md := strings.Repeat("这是一句中文。", 200) // one line, one paragraph
	doc := markdown.Parse("", md)

	ps := doc.RankPassages(0, doc.ContentEnd(), "中文", 1)
	if len(ps) != 1 {
		t.Fatalf("RankPassages(中文, 1) = %+v, want one passage", ps)
	}
	if ps[0].End-ps[0].Start > 800 {
		t.Errorf("passage is %d bytes, want at most 800", ps[0].End-ps[0].Start)
	}
	if text := md[ps[0].Start:ps[0].End]; !utf8.ValidString(text) {
		t.Errorf("passage is not valid UTF-8: %q", text)
	}
	if !strings.Contains(md[ps[0].Start:ps[0].End], "中文") {
		t.Error("top passage does not contain the match")
	}
}

func TestRankPassagesTiesKeepDocumentOrder(t *testing.T) {
	md := "alpha\n\n## Mid\n\nalpha\n"
	doc := markdown.Parse("", md)

	ps := doc.RankPassages(0, doc.ContentEnd(), "alpha", 2)
	if len(ps) != 2 {
		t.Fatalf("RankPassages(alpha, 2) = %+v, want two passages", ps)
	}
	if ps[0].Score != ps[1].Score {
		t.Fatalf("scores = %v and %v, want a tie", ps[0].Score, ps[1].Score)
	}
	if got, want := ps[0].Start, 0; got != want {
		t.Errorf("ps[0].Start = %d, want %d", got, want)
	}
	if got, want := ps[1].Start, strings.LastIndex(md, "alpha"); got != want {
		t.Errorf("ps[1].Start = %d, want %d", got, want)
	}
}
