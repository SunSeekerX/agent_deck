package termemu

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestHashCellFNV64aDeterministicAndZeroAlloc(t *testing.T) {
	c1 := SnapshotCell{
		Text:  "A",
		Width: 1,
		Fg:    CellColor{Indexed: true, Index: 2},
		Bg:    CellColor{Default: true},
		Bold:  true,
	}
	c2 := c1
	c2.Text = "B"

	h1 := hashCellFNV64a(fnvOffset64, c1)
	h1b := hashCellFNV64a(fnvOffset64, c1)
	h2 := hashCellFNV64a(fnvOffset64, c2)
	if h1 != h1b || h1 == h2 {
		t.Fatalf("hashCellFNV64a mismatch: h1=%x h1b=%x h2=%x", h1, h1b, h2)
	}
	allocs := testing.AllocsPerRun(200, func() {
		_ = hashCellFNV64a(fnvOffset64, c1)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs per hashCellFNV64a call, got %.2f", allocs)
	}
}

func TestFastLiteralSearchAndANSIStripSpanParity(t *testing.T) {
	if idx := indexASCIIFoldLower("Hello WORLD error!", "world"); idx != 6 {
		t.Fatalf("indexASCIIFoldLower got %d, want 6", idx)
	}
	if idx := indexASCIIFoldLower("short", "longerneedle"); idx != -1 {
		t.Fatalf("expected -1 for longer needle, got %d", idx)
	}

	raw := "plain prefix \x1b[1;32mGREEN\x1b[0m\t中文文本\x1b]0;title\x07\r\nsecond line\x1bP1$r\x1b\\ tail"
	got := StripANSI(raw)
	want := "plain prefix GREEN\t中文文本\nsecond line tail"
	if got != want {
		t.Fatalf("StripANSI span mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func BenchmarkLiveSnapshot160x50(b *testing.B) {
	st := newPipeMockStream()
	sess := NewSession("bench-snap", st, 160, 50, SessionHooks{})
	defer sess.Close()

	var payload strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&payload, "\x1b[32mINFO\x1b[0m 2026-12-06 worker=%02d processed batch=%04d latency=12.4ms host=10.24.8.%d\r\n", i, i*17, i%250)
	}
	st.feed(payload.String())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sess.TailPlainText(5), "worker=59") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sess.markDirty()
		_ = sess.liveSnapshot()
	}
}
