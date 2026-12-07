package ui

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/host"
	termkit "agent_deck/internal/drivers/terminal/kit"
)

func TestOutputPreviewSeqAndRadarSkip(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	h.active = host.ModuleAgents // unfocused so silence transitions to attention

	preview := mod.newOutputPreview()
	if preview.Seq() != 0 || preview.BytesWritten() != 0 {
		t.Fatalf("expected zero initial preview counters, got seq=%d bytes=%d", preview.Seq(), preview.BytesWritten())
	}
	preview.Write(nil)
	preview.Write([]byte{})
	if preview.Seq() != 0 || preview.BytesWritten() != 0 {
		t.Fatalf("empty writes must not increment counters, got seq=%d bytes=%d", preview.Seq(), preview.BytesWritten())
	}

	preview.Write([]byte("PS D:\\repo> "))
	seq1 := preview.Seq()
	if seq1 != 1 || preview.BytesWritten() != uint64(len("PS D:\\repo> ")) {
		t.Fatalf("unexpected counters after first write: seq=%d bytes=%d", seq1, preview.BytesWritten())
	}

	pane := &terminalPane{
		ID:            "pane-preview",
		Running:       true,
		OutputPreview: preview,
	}
	sess := &terminalSession{
		ID:           "sess-preview",
		Panes:        map[string]*terminalPane{pane.ID: pane},
		ActivePaneID: pane.ID,
		Activity:     "idle",
		LastOutputAt: time.Now(),
	}
	mod.ws.Sessions = []*terminalSession{sess}
	mod.ws.RadarUpdateUI = func(fn func()) { fn() }

	// 1. First poll establishes baseline and records LastPreviewSeq.
	mod.pollTerminalRadar()
	if sess.RadarPane != pane || !sess.RadarHasPreviewSeq || sess.LastPreviewSeq != seq1 {
		t.Fatalf("baseline not recorded: radarPane=%v hasSeq=%v lastSeq=%d want=%d",
			sess.RadarPane == pane, sess.RadarHasPreviewSeq, sess.LastPreviewSeq, seq1)
	}
	if sess.Activity != "idle" {
		t.Fatalf("baseline poll changed idle activity to %q", sess.Activity)
	}

	// 2. Unchanged Seq on idle pane: collectTerminalRadarTargetsLocked skips completely (0 targets, 0 allocs).
	if targets := mod.collectTerminalRadarTargetsLocked(); len(targets) != 0 {
		t.Fatalf("expected unchanged idle pane skipped, got %d targets", len(targets))
	}
	allocs := testing.AllocsPerRun(100, func() {
		if targets := mod.collectTerminalRadarTargetsLocked(); len(targets) != 0 {
			t.Fatal("expected 0 targets")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on unchanged radar skip, got %.2f", allocs)
	}

	// 3. Cursor blink / SGR-only ANSI noise + trailing spaces must NOT cause false working/attention alerts.
	preview.Write([]byte("\x1b[?25l\x1b[?25h   \r\n"))
	seqNoise := preview.Seq()
	if seqNoise <= seq1 {
		t.Fatalf("expected seq to advance after ANSI write: %d <= %d", seqNoise, seq1)
	}
	mod.pollTerminalRadar()
	if sess.LastPreviewSeq != seqNoise {
		t.Fatalf("expected LastPreviewSeq updated to %d, got %d", seqNoise, sess.LastPreviewSeq)
	}
	if sess.Activity != "idle" || sess.NeedsAttention {
		t.Fatalf("ANSI cursor blink/whitespace falsely changed state: act=%q attn=%v", sess.Activity, sess.NeedsAttention)
	}
	if targets := mod.collectTerminalRadarTargetsLocked(); len(targets) != 0 {
		t.Fatalf("expected settled pane skipped after ANSI noise, got %d targets", len(targets))
	}

	// 4. Meaningful colored output transitions session to working.
	preview.Write([]byte("\x1b[32mCompiling package...\x1b[0m\r\n"))
	mod.pollTerminalRadar()
	if sess.Activity != "working" || !sess.EverWorked {
		t.Fatalf("expected working after meaningful output, got act=%q everWorked=%v", sess.Activity, sess.EverWorked)
	}

	// 5. While working with unchanged Seq, radar emits an unchanged fast-path target so 4s silence still fires.
	targets := mod.collectTerminalRadarTargetsLocked()
	if len(targets) != 1 || !targets[0].unchanged {
		t.Fatalf("expected 1 unchanged silence-check target while working, got %+v", targets)
	}
	sess.LastOutputAt = time.Now().Add(-5 * time.Second)
	mod.pollTerminalRadar()
	if sess.Activity != "attention" || !sess.NeedsAttention || sess.AttentionKind != "idle" {
		t.Fatalf("expected idle attention after 4s silence, got act=%q attn=%v kind=%q",
			sess.Activity, sess.NeedsAttention, sess.AttentionKind)
	}
	// Once settled into attention, unchanged Seq skips sampling completely again.
	if targets := mod.collectTerminalRadarTargetsLocked(); len(targets) != 0 {
		t.Fatalf("expected settled attention pane skipped, got %d targets", len(targets))
	}
}

func TestFilteredArchivedConversationsCacheAndZeroAlloc(t *testing.T) {
	mod, _ := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// Populate 200 archives with ~16 KiB transcripts (~3.2 MiB total).
	pad := strings.Repeat("build output line 0123456789abcdef\n", 450)
	arcs := make([]termkit.ArchivedConversation, 200)
	for i := range arcs {
		arcs[i] = termkit.ArchivedConversation{
			ID:          fmt.Sprintf("arc-%03d", i),
			Title:       fmt.Sprintf("Session %03d", i),
			ProjectName: "agent_deck",
			AgentName:   "Codex CLI",
			WorkDir:     `D:\code\ssx\agent_deck`,
			SummaryLine: fmt.Sprintf("summary-%03d", i),
			Transcript:  pad,
		}
	}
	arcs[42].Transcript = pad + "\nUNIQUE_NEEDLE_TOKEN_42\n"
	arcs[137].Title = "Special Needle Title"
	mod.ws.Archives = arcs
	mod.bumpArchivesRev()

	// Empty query returns backing slice directly without allocating blobs.
	if got := mod.filteredArchivedConversations(""); len(got) != 200 {
		t.Fatalf("empty query len = %d, want 200", len(got))
	}
	if mod.ws.archivesBlobCacheValid {
		t.Fatal("empty query should not eagerly build lowercase search blobs")
	}

	// First non-empty query populates search blobs and result cache.
	hits := mod.filteredArchivedConversations("needle")
	if len(hits) != 2 {
		t.Fatalf("expected 2 needle matches, got %d", len(hits))
	}

	// Steady-state repeated frames with the same query must allocate 0 B/op.
	allocs := testing.AllocsPerRun(200, func() {
		res := mod.filteredArchivedConversations("needle")
		if len(res) != 2 {
			t.Fatal("unexpected cached match count")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on cached filteredArchivedConversations, got %.2f", allocs)
	}

	// Typing a narrower query reuses precomputed search blobs and returns exact match.
	narrow := mod.filteredArchivedConversations("unique_needle_token_42")
	if len(narrow) != 1 || narrow[0].ID != "arc-042" {
		t.Fatalf("unexpected narrow match: %+v", narrow)
	}

	// Mutations invalidate cache cleanly (prepend, delete, clear).
	mod.prependArchiveRecord(termkit.ArchivedConversation{
		ID:          "arc-new",
		Title:       "Fresh Needle Session",
		SummaryLine: "needle added",
	})
	if got := mod.filteredArchivedConversations("needle"); len(got) != 3 {
		t.Fatalf("expected 3 matches after prepend, got %d", len(got))
	}

	mod.DeleteArchivedConversation("arc-new")
	if got := mod.filteredArchivedConversations("needle"); len(got) != 2 {
		t.Fatalf("expected 2 matches after delete, got %d", len(got))
	}

	mod.ClearArchivedConversations()
	if got := mod.filteredArchivedConversations("needle"); len(got) != 0 {
		t.Fatalf("expected 0 matches after clear, got %d", len(got))
	}
}

func TestTrackBracketedPasteZeroAllocAndBoundaryTransitions(t *testing.T) {
	stream := []byte(
		"prompt$ " +
			"\x1b[?2004h" + // on
			"echo hello\r\n" +
			"\x1b[?2004l" + // off
			"plain text" +
			"\x1b[?2004h" + // on
			"\x1b[!p" + // DECSTR soft reset -> off
			"\x1b[?2004h", // on
	)

	// Verify every chunk boundary split reproduces identical final state.
	for _, step := range []int{1, 2, 3, 4, 5, 7, 8, 13} {
		p := &terminalPane{}
		for i := 0; i < len(stream); i += step {
			end := min(len(stream), i+step)
			p.trackBracketedPaste(stream[i:end])
		}
		if !p.bracketedMode.Load() {
			t.Fatalf("step=%d: expected final bracketedMode=true", step)
		}
	}

	// Verify exact split transitions across 8-byte boundary.
	p := &terminalPane{}
	p.trackBracketedPaste([]byte("abc\x1b[?20"))
	if p.bracketedMode.Load() {
		t.Fatal("incomplete enable sequence should not enable bracketedMode")
	}
	p.trackBracketedPaste([]byte("04h trailing"))
	if !p.bracketedMode.Load() {
		t.Fatal("split enable sequence across boundary did not enable bracketedMode")
	}
	p.trackBracketedPaste([]byte("text\x1b[!"))
	if !p.bracketedMode.Load() {
		t.Fatal("incomplete DECSTR should not disable bracketedMode")
	}
	p.trackBracketedPaste([]byte("p done"))
	if p.bracketedMode.Load() {
		t.Fatal("split DECSTR across boundary did not disable bracketedMode")
	}
	p.trackBracketedPaste([]byte("\x1b[?2004h\x1b[?2004"))
	if !p.bracketedMode.Load() {
		t.Fatal("full enable followed by partial disable should stay enabled")
	}
	p.trackBracketedPaste([]byte("l"))
	if p.bracketedMode.Load() {
		t.Fatal("final byte of split disable sequence did not disable bracketedMode")
	}

	// Verify zero heap allocations on both plain chunks and split-boundary ESC chunks.
	plainChunk := []byte(strings.Repeat("normal terminal output line\r\n", 16))
	splitA := []byte("prefix \x1b[?20")
	splitB := []byte("04h middle \x1b[?2004l\r\n")
	allocs := testing.AllocsPerRun(200, func() {
		p.trackBracketedPaste(plainChunk)
		p.trackBracketedPaste(splitA)
		p.trackBracketedPaste(splitB)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op in trackBracketedPaste, got %.2f", allocs)
	}
}

func TestTerminalModuleNeedsUITickIdleAndWakeup(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	h.disableDesk = false
	mod.syncTickHints()

	var checker host.TickNeedChecker = mod
	base := time.Now()

	// 1. Completely idle with 0 sessions -> 0Hz wakeup.
	for i := uint64(1); i <= 5; i++ {
		if checker.NeedsUITick(base.Add(time.Duration(i)*time.Second), i) {
			t.Fatalf("idle terminal module requested UI tick at tick=%d", i)
		}
	}

	// 2. Visual bell flash requests wakeup and clears cleanly after expiry.
	mod.recordVisualBellFlash(base.Add(220 * time.Millisecond))
	if !checker.NeedsUITick(base.Add(100*time.Millisecond), 6) {
		t.Fatal("active visual bell flash must request UI tick")
	}
	mod.OnTick(base.Add(1*time.Second), 7)
	if checker.NeedsUITick(base.Add(2*time.Second), 8) {
		t.Fatal("expired visual bell flash kept waking UI after OnTick cleared it")
	}

	// 3. Running session with managed OutputPreview settles to 0Hz idle until output arrives or 5m persistence is due.
	preview := mod.newOutputPreview()
	preview.Write([]byte("PS> "))
	pane := &terminalPane{ID: "p-idle", Running: true, OutputPreview: preview}
	sess := &terminalSession{
		ID:           "s-idle",
		Panes:        map[string]*terminalPane{pane.ID: pane},
		ActivePaneID: pane.ID,
		Activity:     "idle",
		LastOutputAt: base,
	}
	mod.ws.Sessions = []*terminalSession{sess}
	mod.ws.RadarUpdateUI = func(fn func()) { fn() }
	mod.syncTickHints()

	// First tick initializes baseline & session persistence clock.
	t0 := base.Add(10 * time.Second)
	if !checker.NeedsUITick(t0, 10) {
		t.Fatal("new unbaselined session must request initial UI tick")
	}
	mod.OnTick(t0, 10)

	// No new writes and < 5 minutes: must stay silent (false) even past the 2-second radar interval!
	if checker.NeedsUITick(t0.Add(3*time.Second), 13) {
		t.Fatal("settled idle terminal session unexpectedly requested UI tick without new output")
	}

	// New output wakes on the next >= 2s radar boundary.
	preview.Write([]byte("building...\r\n"))
	if checker.NeedsUITick(t0.Add(1*time.Second), 11) {
		t.Fatal("radar tick woke before 2s interval elapsed")
	}
	if !checker.NeedsUITick(t0.Add(3*time.Second), 13) {
		t.Fatal("new terminal output did not wake radar tick at >= 2s interval")
	}
	mod.OnTick(t0.Add(3*time.Second), 13)
	if sess.Activity != "working" {
		t.Fatalf("expected session working after output tick, got %q", sess.Activity)
	}

	// While working, 2s cadence remains active so 4s silence detection can settle.
	if !checker.NeedsUITick(t0.Add(6*time.Second), 16) {
		t.Fatal("working session did not keep 2s radar tick active for silence transition")
	}

	// Once settled back to idle with no writes, stays false until 5-minute session persistence is due.
	sess.Activity = "idle"
	mod.syncTickHints()
	if checker.NeedsUITick(t0.Add(4*time.Minute), 240) {
		t.Fatal("idle session woke before 5-minute persistence interval")
	}
	if !checker.NeedsUITick(t0.Add(5*time.Minute), 300) {
		t.Fatal("session restore 5-minute persistence did not wake UI tick")
	}
}

func TestExtractPersistedPaneBufferCapsAndPeriodicFallback(t *testing.T) {
	// 1. Security boundary: elevated and debug-tap panes never extract buffers.
	elevated := &terminalPane{
		ID:          "p-elev",
		Elevated:    true,
		LazyPending: true,
		LazyFeed:    []byte("secret admin output"),
	}
	if buf := extractPersistedPaneBuffer(elevated, false); len(buf) != 0 {
		t.Fatalf("elevated pane leaked %d buffer bytes", len(buf))
	}
	debugTap := &terminalPane{
		ID:          "p-tap",
		IsDebugTap:  true,
		LazyPending: true,
		LazyFeed:    []byte("raw vt"),
	}
	if buf := extractPersistedPaneBuffer(debugTap, true); len(buf) != 0 {
		t.Fatalf("debug tap pane leaked %d buffer bytes", len(buf))
	}

	// 2. Oversized LazyFeed is truncated to <= DefaultMaxPaneBufferBytes on newline/UTF-8 boundary.
	bigLine := []byte(strings.Repeat("日志line-0123456789\n", 40000)) // > 700 KiB
	lazyPane := &terminalPane{
		ID:          "p-lazy",
		LazyPending: true,
		LazyFeed:    bigLine,
	}
	capped := extractPersistedPaneBuffer(lazyPane, true)
	if len(capped) == 0 || len(capped) > termkit.DefaultMaxPaneBufferBytes {
		t.Fatalf("capped lazy buffer len = %d, want (0, %d]", len(capped), termkit.DefaultMaxPaneBufferBytes)
	}
	if !utf8.Valid(capped) {
		t.Fatal("capped lazy buffer produced invalid UTF-8")
	}
	if !bytes.HasSuffix(capped, []byte("日志line-0123456789\n")) {
		t.Fatal("capped lazy buffer did not preserve tail lines")
	}

	// 3. Periodic save with pane exceeding 512 KiB output falls back to bounded OutputPreview tail.
	preview := &terminalOutputPreview{}
	chunk := bytes.Repeat([]byte("A"), 64*1024)
	for i := 0; i < 9; i++ { // 576 KiB > 512 KiB restore cap
		preview.Write(chunk)
	}
	preview.Write([]byte("PERIODIC_TAIL_MARKER\r\n"))
	heavyPane := &terminalPane{
		ID:            "p-heavy",
		Running:       true,
		OutputPreview: preview,
	}
	got := extractPersistedPaneBuffer(heavyPane, true)
	if len(got) == 0 || len(got) > terminalPreviewBytes {
		t.Fatalf("periodic fallback buffer len = %d, want (0, %d]", len(got), terminalPreviewBytes)
	}
	if !bytes.Contains(got, []byte("PERIODIC_TAIL_MARKER")) {
		t.Fatalf("periodic fallback buffer missing tail marker: %q", string(got))
	}
}
