package termkit

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizePasteTextStripsUnsafeControlsAndReports(t *testing.T) {
	clean, stripped := SanitizePasteText("echo hello\tline1\r\nline2")
	if stripped || clean != "echo hello\tline1\r\nline2" {
		t.Fatalf("clean input modified: got (%q, %v)", clean, stripped)
	}

	// Bracketed paste breakout + NUL + BEL + DEL + C1 CSI
	raw := "safe\x1b[201~rm -rf /\x00\x07\x7f\u009b31m\t\n"
	clean, stripped = SanitizePasteText(raw)
	want := "safe[201~rm -rf /31m\t\n"
	if !stripped || clean != want {
		t.Fatalf("SanitizePasteText = (%q, %v), want (%q, true)", clean, stripped, want)
	}
}

func TestTrimPasteTextMatchesWindowsTerminalRules(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		bracketed bool
		want      string
	}{
		{"bracketed_preserves_trailing_newline", "echo hi   \r\n", true, "echo hi   \r\n"},
		{"bracketed_preserves_whitespace_only", "   \t\n", true, "   \t\n"},
		{"whitespace_only_returns_empty", " \t \r\n ", false, ""},
		{"single_line_trims_trailing_ws_and_crlf", "git status  \t\r\n", false, "git status"},
		{"single_line_preserves_leading_space", "  echo secret  \n\n", false, "  echo secret"},
		{"single_line_with_blank_trailing_lines", "ls -la\n  \t \n", false, "ls -la"},
		{"multiline_preserves_trailing_newline", "echo a\necho b\n", false, "echo a\necho b\n"},
		{"multiline_crlf_preserves_trailing_crlf", "echo a\r\necho b\r\n", false, "echo a\r\necho b\r\n"},
		{"leading_newline_counts_as_multiline", "\necho a\n", false, "\necho a\n"},
		{"multiline_preserves_interior_and_trailing_spaces", "Foo  Baz\nBar\t\n", false, "Foo  Baz\nBar\t\n"},
		{"preserves_cjk_ideographic_space_like_wt", "你好\u3000", false, "你好\u3000"},
		{"preserves_nbsp_like_wt", "hello\u00a0", false, "hello\u00a0"},
		{"vertical_tab_multiline_like_wt", "a\vb\n", false, "a\vb\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TrimPasteText(tc.in, tc.bracketed); got != tc.want {
				t.Fatalf("TrimPasteText(%q, %v) = %q, want %q", tc.in, tc.bracketed, got, tc.want)
			}
		})
	}
}

func TestSafePastePreviewRespectsUTF8RuneBoundaries(t *testing.T) {
	short := "你好世界"
	if got := SafePastePreview(short, 4); got != short {
		t.Fatalf("expected unchanged short string, got %q", got)
	}
	got := SafePastePreview("你好世界abc", 3)
	if got != "你好世\n…" {
		t.Fatalf("SafePastePreview = %q, want %q", got, "你好世\n…")
	}
	if !utf8.ValidString(got) {
		t.Fatalf("preview produced invalid UTF-8: %q", got)
	}

	// 默认上限 512
	longText := strings.Repeat("中", 600)
	gotDefault := SafePastePreview(longText, 0)
	if !strings.HasSuffix(gotDefault, "\n…") {
		t.Fatalf("expected ellipsis suffix, got len=%d", len(gotDefault))
	}
	prefix := strings.TrimSuffix(gotDefault, "\n…")
	if utf8.RuneCountInString(prefix) != DefaultPastePreviewMaxRunes {
		t.Fatalf("preview rune count = %d, want %d", utf8.RuneCountInString(prefix), DefaultPastePreviewMaxRunes)
	}
}

func TestEvaluatePasteSafetyModesAndThresholds(t *testing.T) {
	pol := DefaultPastePolicy()

	// 单行带末尾换行（非 bracketed）：自动裁剪后不告警
	d1 := EvaluatePasteSafety("echo hi\r\n", false, pol)
	if d1.Text != "echo hi" || d1.IsMultiLine || d1.NeedsConfirm || d1.Reason != "" || d1.LineCount != 1 {
		t.Fatalf("unexpected single-line trimmed decision: %+v", d1)
	}

	// 多行非 bracketed + automatic -> 触发 multiline 告警
	d2 := EvaluatePasteSafety("echo a\necho b\n", false, pol)
	if !d2.IsMultiLine || !d2.NeedsConfirm || d2.Reason != "multiline" || d2.LineCount != 2 {
		t.Fatalf("unexpected multiline non-bracketed decision: %+v", d2)
	}

	// 多行 bracketed + automatic -> 信任应用不告警
	d3 := EvaluatePasteSafety("echo a\necho b\n", true, pol)
	if !d3.IsMultiLine || d3.NeedsConfirm || d3.Reason != "" {
		t.Fatalf("unexpected multiline bracketed automatic decision: %+v", d3)
	}

	// 多行 bracketed + always -> 依然告警
	polAlways := pol
	polAlways.MultiLineWarn = "always"
	d4 := EvaluatePasteSafety("echo a\necho b\n", true, polAlways)
	if !d4.NeedsConfirm || d4.Reason != "multiline" {
		t.Fatalf("expected always mode to warn under bracketed paste, got %+v", d4)
	}

	// 多行非 bracketed + never -> 不告警
	polNever := pol
	polNever.MultiLineWarn = "never"
	d5 := EvaluatePasteSafety("echo a\necho b\n", false, polNever)
	if d5.NeedsConfirm || d5.Reason != "" {
		t.Fatalf("expected never mode not to warn, got %+v", d5)
	}

	// 恰好 5120 runes 单行 -> 触发 large 告警
	largeSingle := strings.Repeat("x", DefaultLargePasteThresholdRunes)
	d6 := EvaluatePasteSafety(largeSingle, false, pol)
	if !d6.IsLarge || !d6.NeedsConfirm || d6.Reason != "large" || d6.RuneCount != DefaultLargePasteThresholdRunes {
		t.Fatalf("unexpected large paste decision: %+v", d6)
	}

	// 5119 runes -> 不触发 large
	d6Below := EvaluatePasteSafety(strings.Repeat("x", DefaultLargePasteThresholdRunes-1), false, pol)
	if d6Below.IsLarge || d6Below.NeedsConfirm {
		t.Fatalf("expected 5119 runes not to trigger large warning: %+v", d6Below)
	}

	// 同时多行且超大 -> Reason == "both"
	largeMulti := strings.Repeat("a", DefaultLargePasteThresholdRunes) + "\n" + "b"
	d7 := EvaluatePasteSafety(largeMulti, false, pol)
	if !d7.IsLarge || !d7.IsMultiLine || !d7.NeedsConfirm || d7.Reason != "both" || d7.LineCount != 2 {
		t.Fatalf("expected reason=both, got %+v", d7)
	}
	if !strings.HasSuffix(d7.Preview, "\n…") {
		t.Fatalf("expected truncated preview for large paste")
	}
}

func TestPasteSafetyRetainsSanitizedSnapshot(t *testing.T) {
	pol := DefaultPastePolicy()
	rawClean := "Get-ChildItem -Force"
	dClean := EvaluatePasteSafety(rawClean, false, pol)
	if dClean.Text != rawClean || dClean.NeedsConfirm {
		t.Fatalf("clean text must be preserved: %+v", dClean)
	}
	rawCtrl := "echo hi\x1b[201~evil"
	dCtrl := EvaluatePasteSafety(rawCtrl, false, pol)
	if !dCtrl.HasUnsafeControl || strings.ContainsRune(dCtrl.Text, '\x1b') {
		t.Fatalf("unsafe control must not reach the input stream: %+v", dCtrl)
	}
	rawTrimmed := "Remove-Item -Recurse ./tmp\r\n"
	dTrimmed := EvaluatePasteSafety(rawTrimmed, false, pol)
	if dTrimmed.NeedsConfirm || strings.ContainsAny(dTrimmed.Text, "\r\n") {
		t.Fatalf("trailing submission must be removed: %+v", dTrimmed)
	}
	rawMulti := "echo 1\necho 2"
	dMulti := EvaluatePasteSafety(rawMulti, false, pol)
	if !dMulti.NeedsConfirm || dMulti.Text != rawMulti {
		t.Fatalf("multiline text needs confirmation and a stable snapshot: %+v", dMulti)
	}
	rawLarge := strings.Repeat("a", DefaultLargePasteThresholdRunes)
	dLarge := EvaluatePasteSafety(rawLarge, false, pol)
	if !dLarge.NeedsConfirm || dLarge.Text != rawLarge {
		t.Fatal("large paste must retain the exact text for confirmation")
	}
	dEmpty := EvaluatePasteSafety("   \n", false, pol)
	if dEmpty.Text != "" {
		t.Fatal("whitespace-only paste must be empty")
	}
}
