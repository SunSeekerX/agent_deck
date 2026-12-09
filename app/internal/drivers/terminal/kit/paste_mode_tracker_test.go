package termkit

import "testing"

func TestPasteModeTrackerSingleCombinedResetAndSplitChunks(t *testing.T) {
	var tr PasteModeTracker

	// Single-param DECSET/DECRST 2004
	tr.Feed([]byte("hello \x1b[?2004h world"))
	if !tr.BracketedPaste() || tr.KittyPasteEvents() {
		t.Fatalf("expected bracketed=true kitty=false, got (%v, %v)", tr.BracketedPaste(), tr.KittyPasteEvents())
	}

	// Combined multi-param DECSET (e.g. Crossterm/Ratatui/Ink enabling focus + bracketed + kitty)
	tr.Reset()
	tr.Feed([]byte("\x1b[?1004;2004;5522h"))
	if !tr.BracketedPaste() || !tr.KittyPasteEvents() {
		t.Fatalf("combined DECSET failed: bracketed=%v kitty=%v", tr.BracketedPaste(), tr.KittyPasteEvents())
	}

	// Combined DECRST turning off only 2004 must preserve 5522
	tr.Feed([]byte("\x1b[?1000;2004l"))
	if tr.BracketedPaste() || !tr.KittyPasteEvents() {
		t.Fatalf("partial combined DECRST failed: bracketed=%v kitty=%v", tr.BracketedPaste(), tr.KittyPasteEvents())
	}

	// DECSTR soft reset clears both
	tr.Feed([]byte("\x1b[?2004h\x1b[!p"))
	if tr.BracketedPaste() || tr.KittyPasteEvents() {
		t.Fatalf("DECSTR must clear both modes: bracketed=%v kitty=%v", tr.BracketedPaste(), tr.KittyPasteEvents())
	}

	// RIS full reset clears both
	tr.Feed([]byte("\x1b[?2004;5522h\x1bc"))
	if tr.BracketedPaste() || tr.KittyPasteEvents() {
		t.Fatalf("RIS must clear both modes: bracketed=%v kitty=%v", tr.BracketedPaste(), tr.KittyPasteEvents())
	}

	// Byte-by-byte arbitrary chunk boundary splitting
	tr.Reset()
	stream := []byte("prefix\x1b[?1004;2004hmid\x1b[?5522h\x1b[?2004l\x1b[?2004;1000h")
	for i := range stream {
		tr.Feed(stream[i : i+1])
	}
	if !tr.BracketedPaste() || !tr.KittyPasteEvents() {
		t.Fatalf("byte-by-byte split failed: bracketed=%v kitty=%v", tr.BracketedPaste(), tr.KittyPasteEvents())
	}
	for _, b := range []byte("\x1b[!p") {
		tr.Feed([]byte{b})
	}
	if tr.BracketedPaste() || tr.KittyPasteEvents() {
		t.Fatalf("split DECSTR failed: bracketed=%v kitty=%v", tr.BracketedPaste(), tr.KittyPasteEvents())
	}
}
