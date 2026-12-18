package ui

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditorFindCaseInsensitiveASCIIUnicodeAndMultiLineAccuracy(t *testing.T) {
	// 1. Multi-line ASCII + Turkish dotted capital İ (2 bytes -> 3 bytes under strings.ToLower)
	// Ensures byte offsets after İ never drift by +1 byte and editor.Buffer.Pos maps exact line/col.
	textWithDottedI := "İhello\nconst VALUE = 1;\nİHELLO world\n"
	buf := editor.NewBuffer(textWithDottedI)
	got := findAllBufferByteMatches(textWithDottedI, "hello", false)
	if len(got) != 2 {
		t.Fatalf("expected 2 matches for 'hello' around İ, got %+v", got)
	}
	if textWithDottedI[got[0][0]:got[0][1]] != "hello" || got[0][0] != len("İ") {
		t.Fatalf("match[0] offset drifted around İ: %+v -> %q", got[0], textWithDottedI[got[0][0]:got[0][1]])
	}
	if textWithDottedI[got[1][0]:got[1][1]] != "HELLO" {
		t.Fatalf("match[1] mismatch: %+v -> %q", got[1], textWithDottedI[got[1][0]:got[1][1]])
	}
	pos0 := buf.Pos(got[0][0])
	pos1 := buf.Pos(got[1][0])
	if pos0.Line != 0 || pos1.Line != 2 {
		t.Fatalf("unexpected multiline positions: pos0=%+v pos1=%+v", pos0, pos1)
	}

	// Non-ASCII query containing İ itself must match exact 2-byte UTF-8 slice without drifting.
	gotI := findAllBufferByteMatches(textWithDottedI, "İhello", false)
	if len(gotI) != 2 {
		t.Fatalf("expected 2 matches for 'İhello', got %+v", gotI)
	}
	if textWithDottedI[gotI[0][0]:gotI[0][1]] != "İhello" || textWithDottedI[gotI[1][0]:gotI[1][1]] != "İHELLO" {
		t.Fatalf("unexpected 'İhello' slices: %q, %q", textWithDottedI[gotI[0][0]:gotI[0][1]], textWithDottedI[gotI[1][0]:gotI[1][1]])
	}

	// 2. German sharp s: ß (2 bytes, U+00DF) <-> ẞ (3 bytes, U+1E9E) simple fold equivalence
	// Also verifies query longer in bytes ("ẞ", 3B) matches shorter text ("ß", 2B) without wrong length pruning.
	german := "straße\nSTRAẞE\nß"
	gotSharpLower := findAllBufferByteMatches(german, "ß", false)
	if len(gotSharpLower) != 3 {
		t.Fatalf("expected 3 matches for 'ß' across ß/ẞ, got %+v", gotSharpLower)
	}
	if german[gotSharpLower[0][0]:gotSharpLower[0][1]] != "ß" ||
		german[gotSharpLower[1][0]:gotSharpLower[1][1]] != "ẞ" ||
		german[gotSharpLower[2][0]:gotSharpLower[2][1]] != "ß" {
		t.Fatalf("unexpected ß/ẞ slices: %+v", gotSharpLower)
	}
	gotSharpUpperOnShort := findAllBufferByteMatches("ß", "ẞ", false)
	if len(gotSharpUpperOnShort) != 1 || gotSharpUpperOnShort[0] != [2]int{0, len("ß")} {
		t.Fatalf("3-byte query 'ẞ' failed to match 2-byte text 'ß': %+v", gotSharpUpperOnShort)
	}

	// 3. Kelvin sign K (3 bytes, U+212A) <-> k/K (1 byte)
	kelvinText := "Temp K and k and K"
	gotKelvin := findAllBufferByteMatches(kelvinText, "K", false)
	if len(gotKelvin) != 3 {
		t.Fatalf("expected 3 matches for Kelvin sign K across K/k/K, got %+v", gotKelvin)
	}
	if kelvinText[gotKelvin[0][0]:gotKelvin[0][1]] != "K" ||
		kelvinText[gotKelvin[1][0]:gotKelvin[1][1]] != "k" ||
		kelvinText[gotKelvin[2][0]:gotKelvin[2][1]] != "K" {
		t.Fatalf("unexpected Kelvin slices: %+v", gotKelvin)
	}

	// 4. Whole-word & regex modes with Unicode and ASCII
	wwText := "alpha _alpha alpha2 ALPHA 咖啡Beta 咖啡betaX 咖啡BETA"
	gotWW, _, err := findAllBufferByteMatchesAdvanced(wwText, "alpha", false, true, false, 0, len(wwText))
	if err != nil || len(gotWW) != 2 {
		t.Fatalf("whole-word ASCII expected 2 matches, got %+v err=%v", gotWW, err)
	}
	gotUniWW, _, err := findAllBufferByteMatchesAdvanced(wwText, "咖啡beta", false, true, false, 0, len(wwText))
	if err != nil || len(gotUniWW) != 2 {
		t.Fatalf("whole-word Unicode expected 2 matches, got %+v err=%v", gotUniWW, err)
	}
	gotRe, _, err := findAllBufferByteMatchesAdvanced("foo1\nFOO2\nbar3", `^foo\d`, false, false, true, 0, len("foo1\nFOO2\nbar3"))
	if err != nil || len(gotRe) != 2 {
		t.Fatalf("case-insensitive multiline regex expected 2 matches, got %+v err=%v", gotRe, err)
	}

	// 5. Adversarial periodic ASCII input (verifies linear KMP fallback matches accurately without O(N*M) blowup)
	advText := strings.Repeat("a", 8192) + "b" + strings.Repeat("a", 8192)
	advQuery := strings.Repeat("A", 128) + "B" + strings.Repeat("a", 128)
	gotAdv := findAllBufferByteMatches(advText, advQuery, false)
	if len(gotAdv) != 1 || gotAdv[0] != [2]int{8192 - 128, 8192 + 1 + 128} {
		t.Fatalf("adversarial periodic query mismatch: %+v", gotAdv)
	}
}

func TestEditorFindBoundedTruncationAndCancellation(t *testing.T) {
	// 1. Bounded truncation cap protects extreme 256 KiB all-'a' text.
	allA := strings.Repeat("a", 256*1024)
	matches, truncated, _, canceled, err := findAllBufferByteMatchesBounded(allA, "a", false, false, false, 0, len(allA), maxEditorFindMatches, nil)
	if err != nil || canceled {
		t.Fatalf("unexpected error=%v canceled=%v", err, canceled)
	}
	if !truncated || len(matches) != maxEditorFindMatches {
		t.Fatalf("expected truncated at %d matches, got len=%d truncated=%v", maxEditorFindMatches, len(matches), truncated)
	}

	// 2. Exact count == cap must NOT report truncated.
	exactA := strings.Repeat("a", 100)
	matchesExact, truncExact, _, _, err := findAllBufferByteMatchesBounded(exactA, "a", false, false, false, 0, len(exactA), 100, nil)
	if err != nil || truncExact || len(matchesExact) != 100 {
		t.Fatalf("exact cap boundary failed: len=%d truncated=%v err=%v", len(matchesExact), truncExact, err)
	}

	// 3. Cancellation callback aborts scanning promptly.
	var calls atomic.Int32
	_, _, _, wasCanceled, err := findAllBufferByteMatchesBounded(allA, "a", false, false, false, 0, len(allA), 0, func() bool {
		return calls.Add(1) >= 2
	})
	if err != nil || !wasCanceled {
		t.Fatalf("expected bounded find to abort on cancel callback, canceled=%v err=%v", wasCanceled, err)
	}

	// 4. Async debounce on large (>64 KiB) file cancels stale queries and delivers only latest result.
	mod, _ := newTestCodeWSModule(t, true)
	uiCh := make(chan func(), 16)
	mod.uiUpdateHook = func(fn func()) { uiCh <- fn }

	largeText := strings.Repeat("const value = data.items[index];\n", 3000) // ~99 KiB
	largeBuf := editor.NewBuffer(largeText)
	tab := &codeEditorTab{
		Path:    "large.ts",
		Name:    "large.ts",
		EditBuf: largeBuf,
		State:   &editor.State{Buffer: largeBuf, SoftWrap: true},
	}
	mod.codeWS.Tabs = []*codeEditorTab{tab}
	mod.codeWS.ActiveTabPath = tab.Path
	pw := mod.ensureCWSPower()
	pw.FindBar.Open = true
	pw.FindBar.TabPath = tab.Path

	pal := uikit.PaletteFor(true)
	// First query ("value") is superseded immediately by second query ("index").
	pw.FindBar.Query = "value"
	mod.scheduleCodeTabFindMatches(pal, tab, nil)
	if !pw.FindBar.Searching {
		t.Fatal("expected large buffer find to enter async debounced Searching state")
	}
	pw.FindBar.Query = "index"
	mod.scheduleCodeTabFindMatches(pal, tab, nil)

	deadline := time.After(2 * time.Second)
	for pw.FindBar.Searching {
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for async debounced editor find to complete")
		}
	}
	if len(pw.FindBar.matches) != 3000 || pw.FindBar.MatchesTruncated {
		t.Fatalf("expected 3000 matches for final query 'index', got len=%d truncated=%v", len(pw.FindBar.matches), pw.FindBar.MatchesTruncated)
	}
	if largeText[pw.FindBar.matches[0][0]:pw.FindBar.matches[0][1]] != "index" {
		t.Fatalf("expected final result for 'index', got %q", largeText[pw.FindBar.matches[0][0]:pw.FindBar.matches[0][1]])
	}
}

func BenchmarkEditorFindCaseInsensitive(b *testing.B) {
	line := "const value = data.items[index];\n"
	repeatToBytes := func(targetBytes int) string {
		n := (targetBytes + len(line) - 1) / len(line)
		return strings.Repeat(line, n)
	}
	text64 := repeatToBytes(64 * 1024)
	text128 := repeatToBytes(128 * 1024)
	text256 := repeatToBytes(256 * 1024)
	allA256 := strings.Repeat("a", 256*1024)
	uniLine := "İconst 咖啡Beta = straße.items[index]; // STRAẞE\n"
	textUni128 := strings.Repeat(uniLine, (128*1024)/len(uniLine))

	cases := []struct {
		name  string
		text  string
		query string
	}{
		{name: "RepeatCode_64KiB_a", text: text64, query: "a"},
		{name: "RepeatCode_128KiB_a", text: text128, query: "a"},
		{name: "RepeatCode_256KiB_a", text: text256, query: "a"},
		{name: "AllA_256KiB_a", text: allA256, query: "a"},
		{name: "Unicode_128KiB_CoffeeBeta", text: textUni128, query: "咖啡beta"},
		{name: "Unicode_128KiB_SharpS", text: textUni128, query: "ß"},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			var sink int
			for i := 0; i < b.N; i++ {
				m := findAllBufferByteMatches(tc.text, tc.query, false)
				sink += len(m)
			}
			if sink == 0 {
				b.Fatalf("expected non-zero matches for %s", tc.name)
			}
		})
	}
	b.Run("AllA_256KiB_Bounded20k_a", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sink int
		for i := 0; i < b.N; i++ {
			m, trunc, _, _, _ := findAllBufferByteMatchesBounded(allA256, "a", false, false, false, 0, len(allA256), maxEditorFindMatches, nil)
			if !trunc {
				b.Fatal("expected bounded truncation on 256KiB all-a")
			}
			sink += len(m)
		}
		if sink == 0 {
			b.Fatal("expected non-zero matches")
		}
	})
}
