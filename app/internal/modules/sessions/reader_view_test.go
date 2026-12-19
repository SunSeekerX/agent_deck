package sessions

import (
	"fmt"
	"strings"
	"testing"
)

func buildRichToolSessionMessages() []SessionMessage {
	return []SessionMessage{
		{
			ID: "u1", TurnID: "t1", Role: "user", Timestamp: 1000,
			Blocks: []SessionBlock{{Type: BlockText, Text: "Please fix the timeout bug in gateway.go"}},
		},
		{
			ID: "a1", TurnID: "t1", Role: "assistant", Timestamp: 2000,
			Meta: &MessageMeta{Model: "claude-sonnet-4-5"},
			Blocks: []SessionBlock{
				{Type: BlockThinking, Summary: "Inspect timeout settings", Text: "Need to check read_timeout in gateway.go"},
				{
					Type: BlockToolCall, CallID: "c1", ToolName: "Edit", ToolKind: ToolEdit,
					Title: "internal/gateway/server.go", InputPreview: `{"file_path":"internal/gateway/server.go"}`,
					Diff: &DiffSummary{FilePath: "internal/gateway/server.go", Added: 14, Removed: 3, Preview: "+ReadHeaderTimeout: 10s"},
				},
			},
		},
		{
			ID: "tr1", TurnID: "t1", Role: "tool", Timestamp: 2500,
			Blocks: []SessionBlock{
				{Type: BlockToolResult, CallID: "c1", Status: "ok", OutputPreview: "File updated successfully", DurationMs: 45},
			},
		},
		{
			ID: "a2", TurnID: "t1", Role: "assistant", Timestamp: 3000,
			Blocks: []SessionBlock{
				{Type: BlockToolCall, CallID: "c2", ToolName: "Bash", ToolKind: ToolShell, Title: "go test ./internal/gateway/...", InputPreview: "go test ./internal/gateway/..."},
			},
		},
		{
			ID: "tr2", TurnID: "t1", Role: "tool", Timestamp: 4000,
			Blocks: []SessionBlock{
				{Type: BlockToolResult, CallID: "c2", Status: "error", OutputPreview: "FAIL: TestGatewayTimeout expected 10s got 0s", DurationMs: 320},
			},
		},
		{
			ID: "a3", TurnID: "t1", Role: "assistant", Timestamp: 5000,
			Meta: &MessageMeta{Model: "claude-sonnet-4-5", InputTokens: 500, OutputTokens: 120},
			Blocks: []SessionBlock{
				{Type: BlockThinking, Text: "Summarize root cause clearly"},
				{Type: BlockText, Text: "I fixed the missing ReadHeaderTimeout in gateway/server.go and verified the timeout path."},
			},
		},
		{
			ID: "u2", TurnID: "t2", Role: "user", Timestamp: 6000,
			Blocks: []SessionBlock{{Type: BlockText, Text: "Great, what about graceful shutdown?"}},
		},
		{
			ID: "a4", TurnID: "t2", Role: "assistant", Timestamp: 7000,
			Blocks: []SessionBlock{{Type: BlockText, Text: "Graceful shutdown already drains active requests with a 5s deadline."}},
		},
	}
}

func TestBuildReaderTimelineDialogueCollapsesProcessAndPairsTools(t *testing.T) {
	t.Parallel()
	raw := buildRichToolSessionMessages()

	tl := BuildReaderTimeline(raw, ReaderTimelineOptions{Mode: ReaderViewDialogue})
	if tl.Mode != ReaderViewDialogue {
		t.Fatalf("Mode = %q, want %q", tl.Mode, ReaderViewDialogue)
	}
	// Expected rows: u1, processGroup(a1+a2+a3.thinking), a3.text, u2, a4
	if len(tl.Rows) != 5 {
		t.Fatalf("len(Rows) = %d, want 5; rows=%+v", len(tl.Rows), tl.Rows)
	}
	if tl.Rows[0].Kind != ReaderRowMessage || tl.Rows[0].Message.ID != "u1" {
		t.Fatalf("row[0] = %+v, want u1 message", tl.Rows[0])
	}
	if tl.Rows[1].Kind != ReaderRowProcessGroup || tl.Rows[1].ProcessGroup == nil {
		t.Fatalf("row[1] = %+v, want process group", tl.Rows[1])
	}
	grp := tl.Rows[1].ProcessGroup
	if grp.Stats.ToolCalls != 2 || grp.Stats.EditedFiles != 1 || grp.Stats.LinesAdded != 14 || grp.Stats.LinesRemoved != 3 || grp.Stats.ThinkingBlocks != 2 || grp.Stats.ErrorCount != 1 {
		t.Fatalf("unexpected process group stats: %+v", grp.Stats)
	}
	// Verify paired tool results were merged onto BlockToolCall without standalone BlockToolResult blocks.
	pairedFound := 0
	for _, item := range grp.Items {
		blk := item.Block
		if blk.Type == BlockToolResult {
			t.Fatalf("unexpected unabsorbed BlockToolResult inside process group: %+v", blk)
		}
		if blk.Type == BlockToolCall && blk.CallID == "c1" {
			pairedFound++
			if blk.OutputPreview != "File updated successfully" || blk.Status != "ok" || blk.DurationMs != 45 {
				t.Fatalf("c1 tool call missing paired result fields: %+v", blk)
			}
		}
		if blk.Type == BlockToolCall && blk.CallID == "c2" {
			pairedFound++
			if !strings.Contains(blk.OutputPreview, "TestGatewayTimeout") || blk.Status != "error" || blk.DurationMs != 320 {
				t.Fatalf("c2 tool call missing paired error result: %+v", blk)
			}
		}
	}
	if pairedFound != 2 {
		t.Fatalf("pairedFound = %d, want 2", pairedFound)
	}
	// Original raw slice must stay untouched.
	if raw[1].Blocks[1].OutputPreview != "" || raw[1].Blocks[1].Status != "" {
		t.Fatalf("BuildReaderTimeline mutated original messages slice: %+v", raw[1].Blocks[1])
	}

	if tl.Rows[2].Kind != ReaderRowMessage || tl.Rows[2].Message.ID != "a3" || len(tl.Rows[2].Message.Blocks) != 1 || tl.Rows[2].Message.Blocks[0].Type != BlockText {
		t.Fatalf("row[2] = %+v, want clean a3 text block", tl.Rows[2])
	}
	if tl.Rows[2].Message.Meta == nil || tl.Rows[2].Message.Meta.OutputTokens != 120 {
		t.Fatalf("row[2] should keep message usage meta: %+v", tl.Rows[2].Message.Meta)
	}
	if tl.Rows[3].Kind != ReaderRowMessage || tl.Rows[3].Message.ID != "u2" {
		t.Fatalf("row[3] = %+v, want u2", tl.Rows[3])
	}
	if tl.Rows[4].Kind != ReaderRowMessage || tl.Rows[4].Message.ID != "a4" {
		t.Fatalf("row[4] = %+v, want a4", tl.Rows[4])
	}
}

func TestBuildReaderTimelineFullModePairsCrossMessageAndPreservesOrphans(t *testing.T) {
	t.Parallel()
	msgs := []SessionMessage{
		{ID: "u1", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "run checks"}}},
		// Gemini / OpenCode style: same-message call + result pair.
		{
			ID: "a1", Role: "assistant",
			Blocks: []SessionBlock{
				{Type: BlockToolCall, CallID: "same-1", ToolName: "Read", ToolKind: ToolRead, Title: "main.go"},
				{Type: BlockToolResult, CallID: "same-1", Status: "ok", OutputPreview: "package main"},
				{Type: BlockToolCall, CallID: "cross-2", ToolName: "Bash", ToolKind: ToolShell, Title: "go vet ./..."},
			},
		},
		// Mixed user message carrying a tool result plus follow-up user text (Claude interrupted style).
		{
			ID: "u2", Role: "user",
			Blocks: []SessionBlock{
				{Type: BlockToolResult, CallID: "cross-2", Status: "interrupted", OutputPreview: "killed by user"},
				{Type: BlockText, Text: "stop and skip vet"},
			},
		},
		// Orphan tool result without matching call must remain preserved.
		{
			ID: "orphan", Role: "tool",
			Blocks: []SessionBlock{
				{Type: BlockToolResult, CallID: "missing-call", Status: "ok", OutputPreview: "orphan stdout"},
			},
		},
	}

	tl := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewFull})
	if len(tl.Rows) != 4 {
		t.Fatalf("len(Rows) = %d, want 4", len(tl.Rows))
	}
	a1 := tl.Rows[1].Message
	if len(a1.Blocks) != 2 {
		t.Fatalf("expected 2 merged tool call blocks in a1, got %d: %+v", len(a1.Blocks), a1.Blocks)
	}
	if a1.Blocks[0].OutputPreview != "package main" || a1.Blocks[0].Status != "ok" {
		t.Fatalf("same-1 pair failed: %+v", a1.Blocks[0])
	}
	if a1.Blocks[1].OutputPreview != "killed by user" || a1.Blocks[1].Status != "interrupted" {
		t.Fatalf("cross-2 pair failed: %+v", a1.Blocks[1])
	}
	u2 := tl.Rows[2].Message
	if len(u2.Blocks) != 1 || u2.Blocks[0].Type != BlockText || u2.Blocks[0].Text != "stop and skip vet" {
		t.Fatalf("u2 should keep only clean user text after absorbing tool result: %+v", u2.Blocks)
	}
	orphan := tl.Rows[3].Message
	if orphan.Role != "tool" || len(orphan.Blocks) != 1 || orphan.Blocks[0].OutputPreview != "orphan stdout" {
		t.Fatalf("orphan tool result must be preserved: %+v", orphan)
	}
}

func TestBuildReaderTimelinePreservesCriticalEventsAndToolOnlySessions(t *testing.T) {
	t.Parallel()
	msgs := []SessionMessage{
		{ID: "u1", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "deploy now"}}},
		{ID: "sys1", Role: "system", Blocks: []SessionBlock{{Type: BlockEvent, Text: "Context compacted"}}},
		{ID: "sys2", Role: "system", Blocks: []SessionBlock{{Type: BlockEvent, Status: "interrupted", Text: "Turn aborted: user_cancel"}}},
		{ID: "a1", Role: "assistant", Blocks: []SessionBlock{{Type: BlockToolCall, CallID: "c1", ToolName: "Bash", Title: "deploy.sh"}}},
	}
	tl := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue})
	// Expected: u1, proc(sys1), sys2(interrupted event preserved), proc(a1)
	if len(tl.Rows) != 4 {
		t.Fatalf("len(Rows) = %d, want 4; rows=%+v", len(tl.Rows), tl.Rows)
	}
	if tl.Rows[1].Kind != ReaderRowProcessGroup || tl.Rows[1].ProcessGroup.Stats.SystemEvents != 1 {
		t.Fatalf("row[1] should fold routine system event: %+v", tl.Rows[1])
	}
	if tl.Rows[2].Kind != ReaderRowMessage || tl.Rows[2].Message.ID != "sys2" {
		t.Fatalf("row[2] must preserve interrupted event in dialogue mode: %+v", tl.Rows[2])
	}
	if tl.Rows[3].Kind != ReaderRowProcessGroup || tl.Rows[3].ProcessGroup.Stats.ToolCalls != 1 {
		t.Fatalf("row[3] should show trailing tool group so session never looks blank: %+v", tl.Rows[3])
	}
}

func TestBuildReaderTimelineSearchAutoRevealsHiddenProcessMatches(t *testing.T) {
	t.Parallel()
	raw := buildRichToolSessionMessages()

	// 1. Search matching dialogue text only -> stays clean, no hidden process hit count.
	tlDlg := BuildReaderTimeline(raw, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "graceful shutdown"})
	if tlDlg.MatchedMsgs != 2 || tlDlg.HiddenProcessHits != 0 {
		t.Fatalf("dialogue search got matched=%d hidden=%d, want 2/0", tlDlg.MatchedMsgs, tlDlg.HiddenProcessHits)
	}
	for _, r := range tlDlg.Rows {
		if r.SearchMatchKind.HasProcessHit() {
			t.Fatalf("unexpected process hit flag on pure dialogue match: %+v", r)
		}
	}

	// 2. Search matching paired tool output only -> auto-reveals a2 with SearchMatchOutput and auto-expands block.
	tlOut := BuildReaderTimeline(raw, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "TestGatewayTimeout"})
	if tlOut.MatchedMsgs != 1 || tlOut.HiddenProcessHits != 1 {
		t.Fatalf("tool output search got matched=%d hidden=%d, want 1/1", tlOut.MatchedMsgs, tlOut.HiddenProcessHits)
	}
	row := tlOut.Rows[0]
	if row.Message.ID != "a2" || row.SearchMatchKind&SearchMatchOutput == 0 {
		t.Fatalf("expected a2 matched via SearchMatchOutput, got %+v", row)
	}
	if !row.AutoExpandBlocks[0] {
		t.Fatalf("expected matched tool call block auto-expanded: %+v", row.AutoExpandBlocks)
	}

	// 3. Search matching thinking summary -> auto-reveals only matched thinking block (not unrelated tool call).
	tlThink := BuildReaderTimeline(raw, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "inspect timeout"})
	if tlThink.MatchedMsgs != 1 || tlThink.HiddenProcessHits != 1 {
		t.Fatalf("thinking search got matched=%d hidden=%d, want 1/1", tlThink.MatchedMsgs, tlThink.HiddenProcessHits)
	}
	tRow := tlThink.Rows[0]
	if tRow.SearchMatchKind&SearchMatchThinking == 0 || len(tRow.Message.Blocks) != 1 || tRow.Message.Blocks[0].Type != BlockThinking || !tRow.AutoExpandBlocks[0] {
		t.Fatalf("unexpected thinking search reveal row: %+v", tRow)
	}
}

func TestBuildReaderTimelineRowIndexForRawMessage(t *testing.T) {
	t.Parallel()
	raw := buildRichToolSessionMessages()

	tlDlg := BuildReaderTimeline(raw, ReaderTimelineOptions{Mode: ReaderViewDialogue})
	// u1 is raw[0] -> row 0; u2 is raw[6] -> row 3.
	if got := tlDlg.RowIndexForRawMessage(0); got != 0 {
		t.Fatalf("dialogue raw 0 -> %d, want 0", got)
	}
	if got := tlDlg.RowIndexForRawMessage(6); got != 3 {
		t.Fatalf("dialogue raw 6 -> %d, want 3", got)
	}
	// Tool step raw[3] falls inside process group at row 1.
	if got := tlDlg.RowIndexForRawMessage(3); got != 1 {
		t.Fatalf("dialogue raw 3 -> %d, want 1", got)
	}

	tlFull := BuildReaderTimeline(raw, ReaderTimelineOptions{Mode: ReaderViewFull})
	// Full mode absorbs tr1 (raw 2) and tr2 (raw 4), leaving 6 paired messages: u1(0), a1(1), a2(3), a3(5), u2(6), a4(7).
	if got := tlFull.RowIndexForRawMessage(6); got != 4 {
		t.Fatalf("full raw 6 -> %d, want 4", got)
	}
}

func BenchmarkBuildReaderTimeline(b *testing.B) {
	msgs := make([]SessionMessage, 0, 300)
	for turn := 0; turn < 10; turn++ {
		msgs = append(msgs, SessionMessage{
			ID: fmt.Sprintf("u-%d", turn), TurnID: fmt.Sprintf("t%d", turn+1), Role: "user",
			Blocks: []SessionBlock{{Type: BlockText, Text: fmt.Sprintf("Task %d: inspect and update handler", turn)}},
		})
		for step := 0; step < 14; step++ {
			cid := fmt.Sprintf("c-%d-%d", turn, step)
			msgs = append(msgs, SessionMessage{
				ID: fmt.Sprintf("a-%d-%d", turn, step), TurnID: fmt.Sprintf("t%d", turn+1), Role: "assistant",
				Blocks: []SessionBlock{
					{Type: BlockThinking, Text: "Checking file references and call graph"},
					{Type: BlockToolCall, CallID: cid, ToolName: "Read", ToolKind: ToolRead, Title: "app/internal/modules/sessions/ui/view.go"},
				},
			})
			msgs = append(msgs, SessionMessage{
				ID: fmt.Sprintf("tr-%d-%d", turn, step), TurnID: fmt.Sprintf("t%d", turn+1), Role: "tool",
				Blocks: []SessionBlock{
					{Type: BlockToolResult, CallID: cid, Status: "ok", OutputPreview: "lines 1..100 ok", DurationMs: 12},
				},
			})
		}
		msgs = append(msgs, SessionMessage{
			ID: fmt.Sprintf("af-%d", turn), TurnID: fmt.Sprintf("t%d", turn+1), Role: "assistant",
			Blocks: []SessionBlock{{Type: BlockText, Text: fmt.Sprintf("Completed task %d cleanly.", turn)}},
		})
	}
	opts := ReaderTimelineOptions{Mode: ReaderViewDialogue}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tl := BuildReaderTimeline(msgs, opts)
		if len(tl.Rows) == 0 {
			b.Fatal("empty timeline")
		}
	}
}

func TestBuildReaderTimelineReusedCallIDAcrossTurnsPairsCorrectly(t *testing.T) {
	t.Parallel()
	// Gemini fallback generates "<toolName>-0" per message, causing CallID reuse across turns.
	msgs := []SessionMessage{
		{ID: "u1", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "read a.go"}}},
		{
			ID: "a1", Role: "assistant",
			Blocks: []SessionBlock{
				{Type: BlockToolCall, CallID: "read_file-0", ToolName: "read_file", ToolKind: ToolRead, Title: "a.go"},
				{Type: BlockToolResult, CallID: "read_file-0", Status: "ok", OutputPreview: "FILE_A_CONTENT"},
			},
		},
		{ID: "u2", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "read b.go"}}},
		{
			ID: "a2", Role: "assistant",
			Blocks: []SessionBlock{
				{Type: BlockToolCall, CallID: "read_file-0", ToolName: "read_file", ToolKind: ToolRead, Title: "b.go"},
				{Type: BlockToolResult, CallID: "read_file-0", Status: "error", OutputPreview: "FILE_B_ERROR"},
			},
		},
	}

	tlFull := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewFull})
	if len(tlFull.Rows) != 4 {
		t.Fatalf("len(Rows) = %d, want 4", len(tlFull.Rows))
	}
	c1 := tlFull.Rows[1].Message.Blocks[0]
	c2 := tlFull.Rows[3].Message.Blocks[0]
	if c1.OutputPreview != "FILE_A_CONTENT" || c1.Status != "ok" {
		t.Fatalf("T1 call corrupted by T2 result: %+v", c1)
	}
	if c2.OutputPreview != "FILE_B_ERROR" || c2.Status != "error" {
		t.Fatalf("T2 call missed its own result: %+v", c2)
	}

	// Even if T1 lost its result, T2 result must pair with T2 (nearest preceding call), not T1.
	msgsMissingFirst := []SessionMessage{
		{ID: "u1", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "read a.go"}}},
		{ID: "a1", Role: "assistant", Blocks: []SessionBlock{{Type: BlockToolCall, CallID: "read_file-0", ToolName: "read_file", Title: "a.go"}}},
		{ID: "u2", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "read b.go"}}},
		{ID: "a2", Role: "assistant", Blocks: []SessionBlock{
			{Type: BlockToolCall, CallID: "read_file-0", ToolName: "read_file", Title: "b.go"},
			{Type: BlockToolResult, CallID: "read_file-0", Status: "ok", OutputPreview: "ONLY_B"},
		}},
	}
	msgsMissingFirst = append(msgsMissingFirst,
		SessionMessage{Role: "tool", Blocks: []SessionBlock{{Type: BlockToolResult, CallID: "read_file-0", OutputPreview: "SECOND_B"}}},
		SessionMessage{Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "next"}}},
		SessionMessage{Role: "tool", Blocks: []SessionBlock{{Type: BlockToolResult, CallID: "read_file-0", OutputPreview: "ORPHAN"}}},
	)
	tlMissing := BuildReaderTimeline(msgsMissingFirst, ReaderTimelineOptions{Mode: ReaderViewFull})
	if len(tlMissing.Rows) != 6 || tlMissing.Rows[5].Message.Blocks[0].OutputPreview != "ORPHAN" {
		t.Fatalf("orphan result crossed turn boundary: %+v", tlMissing.Rows)
	}
	if tlMissing.Rows[1].Message.Blocks[0].OutputPreview != "" {
		t.Fatalf("T1 call without result must stay empty, got %+v", tlMissing.Rows[1].Message.Blocks[0])
	}
	if tlMissing.Rows[3].Message.Blocks[0].OutputPreview != "ONLY_B\nSECOND_B" {
		t.Fatalf("T2 call should receive both fragments, got %+v", tlMissing.Rows[3].Message.Blocks[0])
	}
}

func TestBuildReaderTimelineRedactedThinkingNeverMatchesOrExpandsPayload(t *testing.T) {
	t.Parallel()
	msgs := []SessionMessage{
		{
			ID: "a1", Role: "assistant",
			Blocks: []SessionBlock{
				{Type: BlockThinking, Redacted: true, Text: "GOOSE_REDACTED_SIGNATURE_BLOB_999"},
				{Type: BlockThinking, Redacted: true, Summary: "Safe public summary", Text: "ANOTHER_SECRET_BLOB"},
				{Type: BlockText, Text: "Visible answer"},
			},
		},
	}

	// Searching redacted payload text must return 0 matches.
	tlSecret := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "GOOSE_REDACTED_SIGNATURE"})
	if tlSecret.MatchedMsgs != 0 || len(tlSecret.Rows) != 0 {
		t.Fatalf("redacted thinking payload leaked into search: %+v", tlSecret)
	}
	tlSecret2 := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "ANOTHER_SECRET_BLOB"})
	if tlSecret2.MatchedMsgs != 0 {
		t.Fatalf("redacted thinking payload with summary leaked into search: %+v", tlSecret2)
	}

	// Searching public summary may match without auto-expanding the redacted block.
	tlPub := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "Safe public summary"})
	if tlPub.MatchedMsgs != 1 {
		t.Fatalf("expected public summary match, got %+v", tlPub)
	}
	if len(tlPub.Rows[0].AutoExpandBlocks) != 0 {
		t.Fatalf("redacted thinking block must never auto-expand: %+v", tlPub.Rows[0].AutoExpandBlocks)
	}
}

func TestBuildReaderTimelineUserSlashCommandStaysInDialogue(t *testing.T) {
	t.Parallel()
	msgs := []SessionMessage{
		{ID: "cmd1", Role: "user", Blocks: []SessionBlock{{Type: BlockEvent, Text: "/review check payment flow"}}},
		{ID: "a1", Role: "assistant", Blocks: []SessionBlock{{Type: BlockText, Text: "Reviewed payment flow."}}},
	}

	tl := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue})
	if len(tl.Rows) != 2 {
		t.Fatalf("len(Rows) = %d, want 2 (slash command + reply)", len(tl.Rows))
	}
	if tl.Rows[0].Kind != ReaderRowMessage || tl.Rows[0].Message.ID != "cmd1" {
		t.Fatalf("user slash command must stay in dialogue stream, got %+v", tl.Rows[0])
	}

	tlSearch := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "payment flow"})
	if tlSearch.HiddenProcessHits != 0 {
		t.Fatalf("user slash command search should not count as hidden process hit: %+v", tlSearch)
	}
	if tlSearch.Rows[0].SearchMatchKind != SearchMatchDialogue {
		t.Fatalf("user slash command search match kind = %v, want SearchMatchDialogue", tlSearch.Rows[0].SearchMatchKind)
	}
}

func TestBuildReaderTimelineFailedEditsExcludedAndMultiFilePatchCountedAccurately(t *testing.T) {
	t.Parallel()
	patch3 := strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: a.go",
		"+line1",
		"-old1",
		"*** Add File: b.go",
		"+line2",
		"*** Update File: c.go",
		"+line3",
		"*** End Patch",
	}, "\n")
	diff3 := parseApplyPatchDiff(patch3)
	if diff3 == nil || len(diff3.Files) != 3 {
		t.Fatalf("expected parseApplyPatchDiff to preserve 3 files, got %+v", diff3)
	}

	msgs := []SessionMessage{
		{ID: "u1", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "edit files"}}},
		{
			ID: "a1", Role: "assistant",
			Blocks: []SessionBlock{
				// Failed apply_patch must NOT count toward EditedFiles or +/- lines.
				{
					Type: BlockToolCall, CallID: "fail-1", ToolName: "apply_patch", ToolKind: ToolEdit, Title: "failed.go",
					Diff: &DiffSummary{FilePath: "failed.go", Files: []string{"failed.go"}, Added: 42, Removed: 9},
				},
				// Interrupted Edit without Diff must NOT count toward EditedFiles.
				{Type: BlockToolCall, CallID: "int-1", ToolName: "Edit", ToolKind: ToolEdit, Title: "aborted.go"},
				// Successful multi-file patch (a.go, b.go, c.go).
				{Type: BlockToolCall, CallID: "ok-multi", ToolName: "apply_patch", ToolKind: ToolEdit, Title: diff3.FilePath, Diff: diff3},
				// Separate successful edit to already-touched a.go must dedupe cleanly.
				{Type: BlockToolCall, CallID: "ok-dup", ToolName: "Edit", ToolKind: ToolEdit, Title: "./a.go", Diff: &DiffSummary{FilePath: "./a.go", Added: 2, Removed: 1}},
			},
		},
		{
			ID: "tr", Role: "tool",
			Blocks: []SessionBlock{
				{Type: BlockToolResult, CallID: "fail-1", Status: "error", OutputPreview: "apply_patch verification failed"},
				{Type: BlockToolResult, CallID: "int-1", Status: "interrupted", OutputPreview: "cancelled"},
				{Type: BlockToolResult, CallID: "ok-multi", Status: "ok", OutputPreview: "applied"},
				{Type: BlockToolResult, CallID: "ok-dup", Status: "ok", OutputPreview: "updated"},
			},
		},
		{ID: "a2", Role: "assistant", Blocks: []SessionBlock{{Type: BlockText, Text: "Done."}}},
	}

	tl := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue})
	grp := tl.Rows[1].ProcessGroup
	if grp == nil {
		t.Fatalf("expected process group at row 1, got %+v", tl.Rows)
	}
	if grp.Stats.ToolCalls != 4 || grp.Stats.ErrorCount != 1 || !grp.Stats.Interrupted {
		t.Fatalf("unexpected tool/error stats: %+v", grp.Stats)
	}
	if grp.Stats.EditedFiles != 3 {
		t.Fatalf("EditedFiles = %d, want 3 (a.go, b.go, c.go; failed/interrupted excluded & a.go deduped)", grp.Stats.EditedFiles)
	}
	if grp.Stats.LinesAdded != 5 || grp.Stats.LinesRemoved != 2 {
		t.Fatalf("Lines = +%d/-%d, want +5/-2 (failed +42/-9 excluded)", grp.Stats.LinesAdded, grp.Stats.LinesRemoved)
	}
}

func TestBuildReaderTimelineCountsOnlyConfirmedChangesAndRealPaths(t *testing.T) {
	t.Parallel()
	write := buildToolCallBlock("claude", "w", "Write", "", map[string]any{
		"file_path": "notes (+42 files)", "content": "*** Update File: not-edited.go\n+++ b/not-edited.go",
	})
	write.Status = "ok"
	msgs := []SessionMessage{{Role: "assistant", Blocks: []SessionBlock{
		write,
		{Type: BlockToolCall, ToolKind: ToolEdit, Title: "pending.go", Diff: &DiffSummary{FilePath: "pending.go", Added: 4}},
		{Type: BlockToolCall, ToolKind: ToolWrite, Status: "unknown", Title: "unknown.go"},
		{Type: BlockDiff, Diff: &DiffSummary{Files: []string{"a.go", "b.go"}, Removed: 3}},
	}}}
	stats := BuildReaderTimeline(msgs, ReaderTimelineOptions{}).Rows[0].ProcessGroup.Stats
	if stats.ToolCalls != 3 || stats.EditedFiles != 3 || stats.LinesAdded != 2 || stats.LinesRemoved != 3 {
		t.Fatalf("unconfirmed changes or file contents counted: %+v", stats)
	}
}

func TestBuildReaderTimelineCodexReceipts(t *testing.T) {
	t.Parallel()
	const patch = `{"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"p","input":"*** Begin Patch\n*** Add File: a.go\n+package a\n*** End Patch"}}`
	for _, tc := range []struct {
		output string
		files  int
	}{
		{"Success. Updated a.go", 1}, {"Exit code: 0\nOutput:\nDone", 1},
		{"Exit code: 1\nOutput:\nFailed", 0}, {"aborted by user after 1.0s", 0}, {"", 0},
	} {
		body := patch + "\n" + fmt.Sprintf(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"p","output":%q}}`, tc.output)
		body += "\n" + `{"type":"response_item","payload":{"type":"web_search_call","status":"completed","action":{"query":"topic"}}}`
		detail, err := loadCodexReader(SessionMeta{}, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		stats := BuildReaderTimeline(detail.Messages, ReaderTimelineOptions{}).Rows[0].ProcessGroup.Stats
		if stats.ToolCalls != 2 || stats.EditedFiles != tc.files || stats.LinesAdded != tc.files {
			t.Fatalf("Codex output %q: %+v", tc.output, stats)
		}
	}
}

func TestBuildReaderTimelineStableGroupIDAndFlattenedVirtualRowsOnAppend(t *testing.T) {
	t.Parallel()
	msgs := []SessionMessage{
		{ID: "u1", Role: "user", Blocks: []SessionBlock{{Type: BlockText, Text: "investigate"}}},
		{ID: "a1", Role: "assistant", Blocks: []SessionBlock{{Type: BlockToolCall, CallID: "c1", ToolName: "Read", Title: "a.go"}}},
		{ID: "a2", Role: "assistant", Blocks: []SessionBlock{{Type: BlockToolCall, CallID: "c2", ToolName: "Read", Title: "b.go"}}},
	}

	tl1 := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue})
	gid := tl1.Rows[1].ProcessGroup.ID
	if gid != "pg-1-0" {
		t.Fatalf("initial process group ID = %q, want pg-1-0", gid)
	}

	// Expand group and append another tool message (active streaming session).
	msgsAppended := append(msgs, SessionMessage{
		ID: "a3", Role: "assistant",
		Blocks: []SessionBlock{{Type: BlockToolCall, CallID: "c3", ToolName: "Read", Title: "c.go"}},
	})
	tl2 := BuildReaderTimeline(msgsAppended, ReaderTimelineOptions{
		Mode:           ReaderViewDialogue,
		ExpandedGroups: map[string]bool{gid: true},
	})
	if tl2.Rows[1].ProcessGroup.ID != gid || !tl2.Rows[1].ProcessGroup.Expanded {
		t.Fatalf("process group ID/expanded state drifted after append: %+v", tl2.Rows[1].ProcessGroup)
	}
	// Expected flattened virtual rows: u1, header(pg-1-0), block(a1), block(a2), block(a3) -> 5 rows.
	if len(tl2.Rows) != 5 {
		t.Fatalf("len(Rows) after expanding 3-step group = %d, want 5", len(tl2.Rows))
	}
	for i, wantRaw := range []int{1, 2, 3} {
		r := tl2.Rows[2+i]
		if r.Kind != ReaderRowProcessBlock || r.ProcessItem == nil || r.ProcessItem.RawMsgIdx != wantRaw || r.ProcessItem.RawBlockIdx != 0 {
			t.Fatalf("flattened process block row[%d] = %+v, want rawMsg=%d rawBlk=0", 2+i, r, wantRaw)
		}
	}
}

func TestBuildReaderTimelineSystemAndToolTextStatsAndOriginalBlockIndices(t *testing.T) {
	t.Parallel()
	msgs := []SessionMessage{
		{ID: "sys1", Role: "system", Injected: true, Blocks: []SessionBlock{{Type: BlockText, Text: "system prompt text"}}},
		{ID: "t1", Role: "tool", Blocks: []SessionBlock{{Type: BlockText, Text: "raw tool stdout text"}}},
		{
			ID: "a1", Role: "assistant",
			Blocks: []SessionBlock{
				{Type: BlockThinking, Text: "first thinking"},
				{Type: BlockToolCall, CallID: "c1", ToolName: "Read", Title: "one.go"},
				{Type: BlockToolCall, CallID: "c2", ToolName: "Bash", Title: "target_cmd_two"},
			},
		},
	}

	// Non-empty stats for pure system text & pure tool text groups (never empty capsule).
	tlSys := BuildReaderTimeline(msgs[:1], ReaderTimelineOptions{Mode: ReaderViewDialogue, ShowInjected: true})
	if tlSys.Rows[0].ProcessGroup.Stats.SystemEvents != 1 {
		t.Fatalf("system text group stats = %+v, want SystemEvents=1", tlSys.Rows[0].ProcessGroup.Stats)
	}
	tlTool := BuildReaderTimeline(msgs[1:2], ReaderTimelineOptions{Mode: ReaderViewDialogue})
	if tlTool.Rows[0].ProcessGroup.Stats.ToolCalls != 1 {
		t.Fatalf("tool text group stats = %+v, want ToolCalls=1", tlTool.Rows[0].ProcessGroup.Stats)
	}

	// Tool plain text search must classify as SearchMatchOutput, not SearchMatchSystem.
	tlToolSearch := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "raw tool stdout"})
	if tlToolSearch.MatchedMsgs != 1 || tlToolSearch.Rows[0].SearchMatchKind != SearchMatchOutput {
		t.Fatalf("tool text search match = %+v, want SearchMatchOutput", tlToolSearch.Rows)
	}

	// Search filtering must preserve original block index (2) for Tool B so expand state never collides with index 0.
	tlBlkIdx := BuildReaderTimeline(msgs, ReaderTimelineOptions{Mode: ReaderViewDialogue, SearchQuery: "target_cmd_two"})
	if len(tlBlkIdx.Rows) != 1 || len(tlBlkIdx.Rows[0].RawBlockIndices) != 1 || tlBlkIdx.Rows[0].RawBlockIndices[0] != 2 {
		t.Fatalf("expected preserved original block index 2, got %+v", tlBlkIdx.Rows)
	}
}
