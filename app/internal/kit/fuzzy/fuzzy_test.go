package fuzzy

import (
	"reflect"
	"strings"
	"testing"
)

func TestMatchEmptyAndNoMatch(t *testing.T) {
	res, ok := Match("", "Switch Theme")
	if !ok || res.Score != 0 || len(res.Positions) != 0 {
		t.Fatalf("empty pattern want (0, nil, true), got (%+v, %v)", res, ok)
	}

	res, ok = Match("   \t  ", "Switch Theme")
	if !ok || res.Score != 0 || len(res.Positions) != 0 {
		t.Fatalf("whitespace pattern want (0, nil, true), got (%+v, %v)", res, ok)
	}

	if _, ok := Match("abc", ""); ok {
		t.Fatalf("non-empty pattern should not match empty text")
	}

	if _, ok := Match("xyz", "Switch Theme"); ok {
		t.Fatalf("expected no match for xyz")
	}

	if _, ok := Match("abcd", "abc"); ok {
		t.Fatalf("pattern longer than text must not match")
	}
}

func TestMatchMultiWordAND(t *testing.T) {
	res, ok := Match("term split", "Split Terminal Pane")
	if !ok {
		t.Fatalf("expected multi-word AND match regardless of word order")
	}
	if res.Score <= 0 {
		t.Fatalf("expected positive score, got %d", res.Score)
	}
	// Positions must be strictly sorted and deduplicated.
	for i := 1; i < len(res.Positions); i++ {
		if res.Positions[i] <= res.Positions[i-1] {
			t.Fatalf("positions not strictly increasing: %v", res.Positions)
		}
	}

	// Overlapping tokens must deduplicate positions cleanly.
	dup, ok := Match("foo foo", "foobar")
	if !ok || !reflect.DeepEqual(dup.Positions, []int{0, 1, 2}) {
		t.Fatalf("overlapping tokens want positions [0 1 2], got %+v (ok=%v)", dup, ok)
	}

	// Missing any single token must reject the whole query.
	if _, ok := Match("split missing", "Split Terminal Pane"); ok {
		t.Fatalf("expected multi-word AND to reject when second token is absent")
	}
}

func TestMatchCamelCaseBeatsScattered(t *testing.T) {
	camel, ok1 := Match("cc", "myCamelCase")
	scattered, ok2 := Match("cc", "mycamelcase")
	if !ok1 || !ok2 {
		t.Fatalf("expected both to match: ok1=%v ok2=%v", ok1, ok2)
	}
	if camel.Score <= scattered.Score {
		t.Fatalf("CamelCase score (%d, pos=%v) should beat scattered (%d, pos=%v)",
			camel.Score, camel.Positions, scattered.Score, scattered.Positions)
	}
	if !reflect.DeepEqual(camel.Positions, []int{2, 7}) {
		t.Fatalf("CamelCase positions want [2 7], got %v", camel.Positions)
	}
}

func TestMatchFirstCharBoundaryBonus(t *testing.T) {
	// Matching at path/word boundary must outscore matching mid-word.
	boundary, ok1 := Match("cfg", "app/config/main.go")
	midword, ok2 := Match("cfg", "xacxbfxg")
	if !ok1 || !ok2 {
		t.Fatalf("expected both to match")
	}
	if boundary.Score <= midword.Score {
		t.Fatalf("boundary score (%d) should exceed midword (%d)", boundary.Score, midword.Score)
	}

	// Start-of-string and delimiter boundaries (space, /, -, _, .) all get BoundaryBonus.
	for _, tc := range []struct {
		text string
		want int
	}{
		{"config", 0},
		{"my config", 3},
		{"dir/config", 4},
		{"my-config", 3},
		{"my_config", 3},
		{"app.config", 4},
	} {
		r, ok := Match("c", tc.text)
		if !ok || len(r.Positions) != 1 || r.Positions[0] != tc.want {
			t.Fatalf("Match(c, %q) want pos [%d], got %+v (ok=%v)", tc.text, tc.want, r, ok)
		}
		wantScore := ScoreMatch + BoundaryBonus*BonusFirstCharMultiplier
		if r.Score != wantScore {
			t.Fatalf("Match(c, %q) score = %d, want %d", tc.text, r.Score, wantScore)
		}
	}

	// When the same letter occurs both mid-word and at a boundary, boundary wins.
	pickBoundary, ok := Match("b", "ab_b")
	if !ok || !reflect.DeepEqual(pickBoundary.Positions, []int{3}) {
		t.Fatalf("expected boundary match at index 3 in ab_b, got %+v (ok=%v)", pickBoundary, ok)
	}
}

func TestMatchUnicodeAndCJK(t *testing.T) {
	// CJK runes must index by rune offset (not UTF-8 byte offset).
	res, ok := Match("终端 主题", "切换终端配色主题")
	if !ok {
		t.Fatalf("expected CJK multi-word match")
	}
	wantPos := []int{2, 3, 6, 7}
	if !reflect.DeepEqual(res.Positions, wantPos) {
		t.Fatalf("CJK positions = %v, want %v", res.Positions, wantPos)
	}

	// Unicode case folding (Greek / accented Latin).
	uRes, ok := Match("café", "My CAFÉ Menu")
	if !ok {
		t.Fatalf("expected Unicode case-insensitive match")
	}
	if !reflect.DeepEqual(uRes.Positions, []int{3, 4, 5, 6}) {
		t.Fatalf("Unicode positions = %v, want [3 4 5 6]", uRes.Positions)
	}
}

func TestHighlightSpansIdentity(t *testing.T) {
	samples := []struct {
		pattern string
		text    string
	}{
		{"", "Plain Text"},
		{"lcc", "Launch Claude Code"},
		{"终端 主题", "打开终端并切换配色主题 (Terminal)"},
		{"cfg", "app/config/config.toml"},
		{"xyz", "no match here"},
	}

	for _, tc := range samples {
		res, _ := Match(tc.pattern, tc.text)
		spans := HighlightSpans(tc.text, res.Positions)
		var rebuilt strings.Builder
		for _, sp := range spans {
			if sp.Text == "" {
				t.Fatalf("HighlightSpans(%q, %v) emitted empty span", tc.text, res.Positions)
			}
			rebuilt.WriteString(sp.Text)
		}
		if rebuilt.String() != tc.text {
			t.Fatalf("HighlightSpans round-trip mismatch: got %q, want %q", rebuilt.String(), tc.text)
		}
	}

	// Out-of-range and unsorted positions must not panic and still preserve identity.
	spans := HighlightSpans("你好世界", []int{99, -1, 2, 0, 2})
	var rebuilt strings.Builder
	matchedCount := 0
	for _, sp := range spans {
		rebuilt.WriteString(sp.Text)
		if sp.Matched {
			matchedCount++
		}
	}
	if rebuilt.String() != "你好世界" || matchedCount != 2 {
		t.Fatalf("unexpected HighlightSpans for unsorted CJK positions: %+v", spans)
	}
	if HighlightSpans("", []int{0}) != nil {
		t.Fatalf("empty text should return nil spans")
	}
}

func TestRankOrderAndStability(t *testing.T) {
	items := []string{
		"open settings drawer",
		"SplitPaneHorizontal",
		"simple plain helper",
		"split pane vertical",
	}
	ranked := Rank("sph", items, func(s string) string { return s })
	if len(ranked) != 2 {
		t.Fatalf("expected 2 matches for sph, got %+v", ranked)
	}
	if ranked[0].Item != "SplitPaneHorizontal" || ranked[0].Index != 1 {
		t.Fatalf("expected SplitPaneHorizontal ranked first, got %+v", ranked[0])
	}

	// Empty pattern preserves all items in original order.
	all := Rank("", items, func(s string) string { return s })
	if len(all) != len(items) {
		t.Fatalf("empty query Rank len = %d, want %d", len(all), len(items))
	}
	for i, r := range all {
		if r.Item != items[i] || r.Index != i {
			t.Fatalf("empty query Rank broke order at %d: %+v", i, r)
		}
	}
}

func TestMatchZeroAllocASCIIMissAndRankParity(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		if _, ok := Match("split missing", "Split Terminal Pane"); ok {
			t.Fatal("unexpected match")
		}
	})
	if allocs != 0 {
		t.Fatalf("ASCII non-match allocated %.1f times, want 0", allocs)
	}

	items := []string{
		"open settings drawer",
		"SplitPaneHorizontal",
		"切换终端配色主题",
		"My CAFÉ Menu",
		"app/config/main.go",
	}
	for _, pat := range []string{"sph", "cfg main", "café", "终端 主题", "missing"} {
		ranked := Rank(pat, items, func(s string) string { return s })
		for _, r := range ranked {
			want, ok := Match(pat, r.Item)
			if !ok || want.Score != r.Score || !reflect.DeepEqual(want.Positions, r.Positions) {
				t.Fatalf("Rank(%q) diverged from Match on %q: rank=%+v match=(%+v, %v)", pat, r.Item, r, want, ok)
			}
		}
	}
}
