package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func newChats(t *testing.T, dir string, rt *Runtime) *Chats {
	t.Helper()
	b, err := OpenChats(context.Background(), dir, rt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := b.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return b
}
func awaitChat(t *testing.T, b *Chats, id string, n int, p Phase) Conversation {
	t.Helper()
	timer := time.After(12 * time.Second)
	for {
		c := b.Snapshot().ByID[id]
		if len(c.Turns) == n && c.Last().Reply.Phase == p {
			return c
		}
		select {
		case <-b.Changes():
		case <-timer:
			t.Fatalf("turns %d, last phase %s, detail %s", len(c.Turns), c.Last().Reply.Phase, c.Last().Reply.Error)
		}
	}
}
func TestChatConsentResumptionAndEncryptedStorage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	doc := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(doc, []byte("only in the original attachment"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := make(chan string, 6)
	rt := NewRuntime()
	generate := func(_ context.Context, sys, data string) (Answer, error) {
		calls <- data
		return Answer{Text: "visible reply"}, nil
	}
	rt.SetSources([]Source{{ID: "primary", Generate: generate}, {ID: "different", Generate: generate}})
	b := newChats(t, dir, rt)
	q := Request{Engine: "primary", Instruction: "first question", Paths: []string{doc}}
	if (Conversation{}).NeedsConsent(q) {
		t.Fatal("normal attachment should not trigger blocking consent")
	}
	id, err := b.Send("", "", q, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if data := <-calls; !strings.Contains(data, "only in the original attachment") {
		t.Fatal("authorized file missing")
	}
	if err = os.Remove(doc); err != nil {
		t.Fatal(err)
	}
	if err = b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b = newChats(t, dir, rt)
	prev := c.Last().Reply.ID
	for _, unsafe := range []Request{
		{Instruction: "origin", Engine: "primary", OriginReply: "some-turn"},
		{Instruction: "prior", Engine: "primary", Prior: []Exchange{{"unexpected", "history"}}},
		{Instruction: "delivery", Engine: "primary", Delivery: Delivery{Channel: Webhook, Address: "https://example.org"}},
		{Instruction: "form", Engine: "primary", Web: Web{URL: "https://example.org", Fields: "a=b"}},
	} {
		if _, e := b.Send(id, prev, unsafe, false); !errors.Is(e, ErrScope) {
			t.Fatalf("unexpected authority %v for %+v", e, unsafe)
		}
	}
	if !c.NeedsConsent(Request{Delivery: Delivery{Channel: Webhook, Address: "https://example.org"}}) {
		t.Fatal("external delivery must still require consent")
	}
	if len(calls) != 0 {
		t.Fatal("unauthorized model calls")
	}
	q.Paths = nil
	q.Engine = "different"
	q.Instruction = "summarize our discussion"
	if _, err = b.Send(id, prev, q, false); !errors.Is(err, ErrModelChanged) {
		t.Fatalf("silent model switch on existing conversation must return ErrModelChanged, got %v", err)
	}
	q.AllowModelSwitch = true
	if _, err = b.Send(id, prev, q, false); err != nil {
		t.Fatal("explicit model switch in chat should succeed:", err)
	}
	c = awaitChat(t, b, id, 2, Done)
	if _, err = b.Send(id, prev, q, true); !errors.Is(err, ErrBusy) {
		t.Fatal("stale prompt accepted")
	}
	request := <-calls
	if !strings.Contains(request, "first question") || !strings.Contains(request, "visible reply") || strings.Contains(request, doc) || strings.Contains(request, "original attachment") {
		t.Fatalf("unexpected follow-up content %q", request)
	}
	for _, suffix := range []string{".chat", ".chat.bak"} {
		raw, e := os.ReadFile(filepath.Join(dir, "assistant", id+suffix))
		if errors.Is(e, os.ErrNotExist) && strings.HasSuffix(suffix, ".bak") {
			continue
		}
		if e != nil || strings.Contains(string(raw), "first question") || strings.Contains(string(raw), "visible reply") {
			t.Fatal("unexpected disk contents", e)
		}
	}
	if err = b.Delete(id, prev); !errors.Is(err, ErrBusy) {
		t.Fatal("stale delete accepted")
	}
	if err = b.Delete(id, c.Last().Reply.ID); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".chat", ".chat.bak"} {
		if _, e := os.Stat(filepath.Join(dir, "assistant", id+suffix)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("deleted history left on disk")
		}
	}
}

func TestChatWireHistoryAndDetachedSchedule(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	type msg struct{ Role, Content string }
	requests := make(chan []msg, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []msg }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body.Messages
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"answer"}}]}`))
	}))
	defer srv.Close()
	rt := NewRuntime()
	src, ok := ModelSource(inference.Model{ID: "local", Name: "test", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, Protocol: ir.ProtocolOpenAIChat}})
	if !ok {
		t.Fatal("loopback model rejected")
	}
	rt.SetSources([]Source{src})
	b := newChats(t, dir, rt)
	q := Request{Engine: src.ID, Instruction: "question"}
	id, err := b.Send("", "", q, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	<-requests
	q.Instruction = "follow-up"
	if _, err = b.Send(id, c.Last().Reply.ID, q, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	check := func(messages []msg) {
		t.Helper()
		if len(messages) != 4 || messages[0].Role != "system" || messages[1] != (msg{"user", "question"}) || messages[2] != (msg{"assistant", "answer"}) || messages[3] != (msg{"user", "follow-up"}) {
			t.Fatalf("wrong chat messages: %#v", messages)
		}
	}
	check(<-requests)
	task, err := c.AsTask(c.Last().Reply.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := testOpen(t, dir, rt)
	job, err := s.ScheduleReply(task, Schedule{Repeat: "daily", Hour: 10})
	if err != nil {
		t.Fatal(err)
	}
	task.Request.Prior[0].Question = "mutated"
	if err = b.Delete(id, c.Last().Reply.ID); err != nil {
		t.Fatal(err)
	}
	got := s.Snapshot().Tasks[0]
	if got.ID != job || got.Automatic || len(requests) != 0 || !got.Schedule.Valid() {
		t.Fatal("promotion triggered side effects")
	}
	issue(t, s, got, StartNow)
	await(t, s, job, Done)
	check(<-requests)
}
func TestChatCancelCrashAndCorruptionNeverRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt := NewRuntime()
	var calls atomic.Int32
	ready := make(chan struct{})
	rt.SetSources([]Source{{ID: "wait", Generate: func(ctx context.Context, _, _ string) (Answer, error) {
		calls.Add(1)
		close(ready)
		<-ctx.Done()
		return Answer{Text: "discard this answer"}, nil
	}}})
	b := newChats(t, dir, rt)
	q := Request{Instruction: "stop", Engine: "wait"}
	id, err := b.Send("", "", q, true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("request not started")
	}
	c := b.Snapshot().ByID[id]
	turnID := c.Last().Reply.ID
	if _, e := b.Send(id, turnID, q, true); !errors.Is(e, ErrBusy) {
		t.Fatal("concurrent request not rejected")
	}
	if e := b.Delete(id, turnID); !errors.Is(e, ErrBusy) {
		t.Fatal("active delete not rejected")
	}
	if e := b.Stop(id, turnID); e != nil {
		t.Fatal(e)
	}
	end := awaitChat(t, b, id, 1, Canceled)
	if end.Last().Reply.Result != "" {
		t.Fatal("answer arrived after cancel")
	}
	if e := b.Shutdown(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := taskStore(dir).write(id+".chat", c); e != nil {
		t.Fatal(e)
	}
	bad := filepath.Join(dir, "assistant", "bad.chat")
	if e := os.WriteFile(bad, []byte("unreadable"), 0600); e != nil {
		t.Fatal(e)
	}
	b = newChats(t, dir, rt)
	got := b.Snapshot()
	if got.Damaged != 1 || got.ByID[id].Last().Reply.Phase != Interrupted || calls.Load() != 1 {
		t.Fatal("crash recovery incorrectly replayed chat")
	}
	if data, e := os.ReadFile(bad); e != nil || string(data) != "unreadable" {
		t.Fatal("damaged record overwritten")
	}
}

func TestChatBoundedPriorContext(t *testing.T) {
	t.Parallel()
	var c Conversation
	for i := 0; i < 20; i++ {
		c.Turns = append(c.Turns, Turn{Request: Request{Instruction: strings.Repeat("x", i+1)}, Reply: Receipt{Phase: Done, Result: "OK"}})
	}
	c.Turns[19].Reply.Phase = Failed
	prior := c.previous(20)
	if len(prior) != 12 || len(prior[0].Question) != 8 || len(prior[11].Question) != 19 {
		t.Fatalf("wrong history window %v", prior)
	}
	c.Turns[18].Reply.Result = strings.Repeat("x", maxResult)
	c.Turns[17].Reply.Result = strings.Repeat("y", maxResult)
	if len(c.previous(20)) != 1 {
		t.Fatal("history budget not applied")
	}
}

func TestChatsRetryFollowUpAndClearFollowUps(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1"}}}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2-recovered"}}}, nil
		},
	}

	rt := NewRuntime()
	rt.SetSources([]Source{src})
	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "turn 1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "queued follow-up"}); err != nil {
		t.Fatal(err)
	}
	// Remove source so auto-dequeue fails and preserves queue!
	rt.SetSources(nil)
	close(release)
	awaitChat(t, b, id, 1, Done)
	if b.PendingFollowUps(id) != 1 || b.FollowUpError(id) != string(ErrSource) {
		t.Fatalf("expected 1 preserved follow-up with ErrSource, got pending=%d err=%q", b.PendingFollowUps(id), b.FollowUpError(id))
	}

	// Restore source and call RetryFollowUp -> dispatches cleanly!
	rt.SetSources([]Source{src})
	if err := b.RetryFollowUp(id); err != nil {
		t.Fatalf("RetryFollowUp failed: %v", err)
	}
	c2 := awaitChat(t, b, id, 2, Done)
	if c2.Last().Reply.Result != "turn2-recovered" || b.PendingFollowUps(id) != 0 || b.FollowUpError(id) != "" {
		t.Fatalf("RetryFollowUp did not cleanly recover: res=%q pending=%d err=%q", c2.Last().Reply.Result, b.PendingFollowUps(id), b.FollowUpError(id))
	}
}

func TestDeliveryIntentSurvivesCrashAndCancellation(t *testing.T) {
	t.Parallel()
	root, recovered := t.TempDir(), t.TempDir()
	rt := NewRuntime()
	started := make(chan struct{})
	var sends, seq atomic.Int32
	rt.sendMail = func(ctx context.Context, d Delivery, runID, body string) error {
		if sends.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		return ErrSend
	}
	rt.SetSources([]Source{{ID: "m", Label: "m", RunTurn: func(ctx context.Context, q inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		if seq.Add(1) <= 2 {
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolName: "send_notification", ToolCallID: "msg", ToolInput: map[string]any{"channel": "smtp", "address": "ops@example.org", "server": "smtp.example.org:587", "account": "bot@example.org", "password": "dummy", "message": "fixture"}}}, StopReason: "tool_use"}, nil
		}
		return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "end"}}, StopReason: "end_turn"}, nil
	}}})
	b := newChats(t, root, rt)
	req := Request{Engine: "m", Instruction: "send", PermissionMode: PermAuto}
	id, err := b.Send("", "", req, false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(6 * time.Second):
		t.Fatal("send never began")
	}
	// Open a copy of the exact encrypted state available during the network call.
	bytes, err := os.ReadFile(filepath.Join(root, "assistant", id+".chat"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(recovered, "assistant"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(recovered, "assistant", id+".chat"), bytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err = b.Stop(id, b.Snapshot().ByID[id].Last().Reply.ID); err != nil {
		t.Fatal(err)
	}
	canceled := awaitChat(t, b, id, 1, Uncertain)
	if canceled.Last().Reply.Error != "delivery_uncertain" {
		t.Fatal(canceled.Last().Reply.Phase)
	}
	restarted := newChats(t, recovered, rt)
	recoveredChat := restarted.Snapshot().ByID[id]
	if recoveredChat.Last().Reply.Phase != Uncertain || len(recoveredChat.OutboundAttempts) != 1 || recoveredChat.OutboundAttempts[0].Status != OutboundStatusUncertain {
		t.Fatal("unresolved delivery lost on restart")
	}
	if err = restarted.RegenerateWith(id, req); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, restarted, id, 1, Uncertain)
	if sends.Load() != 1 {
		t.Fatal("resent after crash")
	}
}

func TestFailedReplacementRetainsUndoAcrossRestart(t *testing.T) {
	t.Parallel()
	for _, edit := range []bool{false, true} {
		root, work := t.TempDir(), t.TempDir()
		path := filepath.Join(work, "file.txt")
		if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
		rt := NewRuntime()
		var seq atomic.Int32
		rt.SetSources([]Source{{ID: "m", Label: "m", RunTurn: func(ctx context.Context, q inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch seq.Add(1) {
			case 1:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolName: "write_file", ToolCallID: "file", ToolInput: map[string]any{"path": "file.txt", "content": "after"}}}, StopReason: "tool_use"}, nil
			case 2:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "written"}}, StopReason: "end_turn"}, nil
			default:
				return inference.TurnResponse{}, ErrModel
			}
		}}})
		b := newChats(t, root, rt)
		req := Request{Engine: "m", Instruction: "write", WorkDir: work, PermissionMode: PermAuto}
		id, err := b.Send("", "", req, false)
		if err != nil {
			t.Fatal(err)
		}
		c := awaitChat(t, b, id, 1, Done)
		if edit {
			err = b.EditAndResend(id, c.Last().Reply.ID, req)
		} else {
			err = b.RegenerateWith(id, req)
		}
		if err != nil {
			t.Fatal(err)
		}
		awaitChat(t, b, id, 1, Failed)
		if err = b.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		b = newChats(t, root, rt)
		r := b.Snapshot().ByID[id].Last().Reply
		if len(r.Steps) != 1 || !r.Steps[0].RetainedOperation || !r.Steps[0].CanUndo() {
			t.Fatalf("lost undo: %+v", r.Steps)
		}
		if raw, e := os.ReadFile(path); e != nil || string(raw) != "after" {
			t.Fatalf("unexpected edit: %q %v", raw, e)
		}
		if err = b.UndoStep(id, r.ID, r.Steps[0].ID); err != nil {
			t.Fatal(err)
		}
		if raw, e := os.ReadFile(path); e != nil || string(raw) != "before" {
			t.Fatalf("undo failed: %q %v", raw, e)
		}
	}
}

func TestHistoryUsesClearedDirectoryAndRejectsPartialSummary(t *testing.T) {
	t.Parallel()
	root, work := t.TempDir(), t.TempDir()
	rt := NewRuntime()
	rt.SetSources([]Source{{ID: "m", Label: "m", RunTurn: func(ctx context.Context, q inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		res := inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "text"}}, StopReason: "end_turn"}
		if strings.Contains(q.System, "conversation compactor") {
			res.Partial = true
			res.StopReason = "max_tokens"
		}
		return res, nil
	}}})
	b := newChats(t, root, rt)
	req := Request{Engine: "m", Instruction: "first", WorkDir: work}
	id, err := b.Send("", "", req, false)
	if err != nil {
		t.Fatal(err)
	}
	first := awaitChat(t, b, id, 1, Done)
	if _, err = b.Send(id, first.Last().Reply.ID, req, false); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 2, Done)
	req.WorkDir = ""
	if err = b.RegenerateWith(id, req); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 2, Done)
	if err = b.Compact(context.Background(), id, "m"); !errors.Is(err, errPartialTruncated) {
		t.Fatalf("partial summary: %v", err)
	}
	if err = b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b = newChats(t, root, rt)
	c := b.Snapshot().ByID[id]
	if len(c.Turns) != 2 || c.CompactedUntil != 0 || c.CompactedSummary != "" || c.WorkDir != "" {
		t.Fatalf("stale workdir or summary after reboot: %+v", c)
	}
}

func TestRewindDeferredCleanupIndependentOfOtherSaveFailures(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rt := NewRuntime()
	rt.SetSources([]Source{{ID: "m", Generate: func(context.Context, string, string) (Answer, error) { return Answer{Text: "done"}, nil }}})
	b := newChats(t, root, rt)
	req := Request{Engine: "m", Instruction: "go"}
	id, err := b.Send("", "", req, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 3; i++ {
		c := awaitChat(t, b, id, i, Done)
		if _, err = b.Send(id, c.Last().Reply.ID, req, false); err != nil {
			t.Fatal(err)
		}
	}
	c := awaitChat(t, b, id, 3, Done)
	original := b.disk.root
	makeFile := func(path string) string {
		p := filepath.Join(original, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	keep := makeFile("clipboard/restore.png")
	cleanup := []string{makeFile("images/later.png"), makeFile("spill/discarded.txt"), makeFile("undo/later.bak")}
	c.Turns[1].Request.ImagePaths = []string{keep}
	c.Turns[2].Request.ImagePaths = []string{cleanup[0]}
	c.Turns[2].Reply.Steps = []AgentStep{{SpilledPath: cleanup[1], UndoBackupPath: cleanup[2]}}
	blocker := makeFile("blocker")
	b.mu.Lock()
	b.threads[id] = c
	b.disk.root = blocker
	b.mu.Unlock()
	if _, err = b.Rewind(id, c.Turns[1].Reply.ID, false); !errors.Is(err, ErrStore) {
		t.Fatalf("expected store error: %v", err)
	}
	for _, p := range cleanup {
		if _, err = os.Stat(p); err != nil {
			t.Fatal("premature removal", err)
		}
	}
	b.mu.Lock()
	b.disk.root = original
	// Invalid file name simulates a second independent save failure.
	bad := "bad\x00name"
	b.dirty[bad] = true
	b.mu.Unlock()
	err = b.RetrySave()
	b.mu.Lock()
	delete(b.dirty, bad)
	b.mu.Unlock()
	if !errors.Is(err, ErrStore) {
		t.Fatalf("missing second store failure %v", err)
	}
	for _, p := range cleanup {
		if _, err = os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("leak %s: %v", p, err)
		}
	}
	if _, err = os.Stat(keep); err != nil {
		t.Fatal("draft image removed", err)
	}
	if err = b.RetrySave(); err != nil {
		t.Fatal(err)
	}
}

func TestLateSteersQueueAndRetryUseAuthoritativeHead(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	rt := NewRuntime()
	var seq atomic.Int32
	rt.SetSources([]Source{{ID: "m", Label: "m", RunTurn: func(ctx context.Context, q inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		if seq.Add(1) == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return inference.TurnResponse{}, ctx.Err()
			case <-release:
			}
			return inference.TurnResponse{}, ErrModel
		}
		return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}}, StopReason: "end_turn"}, nil
	}}})
	b := newChats(t, t.TempDir(), rt)
	q := Request{Engine: "m", Instruction: "original", WorkDir: t.TempDir(), MaxSteps: 1, PermissionMode: PermAuto, AllowCLIDelegate: true}
	id, err := b.Send("", "", q, false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("first run did not start")
	}
	q.Instruction = "queued earlier"
	if err = b.QueueFollowUp(id, q); err != nil {
		t.Fatal(err)
	}
	stale := b.Snapshot().FollowUps[id]
	part1, part2 := strings.Repeat("x", 18000), strings.Repeat("z", 18000)
	for _, txt := range []string{part1, part2} {
		if err = b.Steer(id, txt); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	awaitChat(t, b, id, 1, Failed)
	head := b.Snapshot().FollowUps[id]
	if head.Count != 3 || head.Instruction != part1 || head.ID == stale.ID {
		t.Fatal("lost or stale head")
	}
	latest := Request{PermissionMode: PermSafe, DisabledToolGroups: []string{"files"}, DisableMCPBridge: true, PlanMode: true}
	if err = b.RetryFollowUpWith(id, stale.ID, latest); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong queue entry retried: %v", err)
	}
	if err = b.RetryFollowUpWith(id, head.ID, latest); err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 4, Done)
	for i, want := range []string{part1, part2, q.Instruction} {
		got := c.Turns[i+1].Request
		if got.Instruction != want || got.PermissionMode != PermSafe || got.WorkDir != "" || got.AllowCLIDelegate || !got.PlanMode || !got.DisableMCPBridge || len(got.DisabledToolGroups) != 1 {
			t.Fatalf("stale context on item %d", i)
		}
	}
}

func TestAsTaskHasNoImplicitToolGrants(t *testing.T) {
	t.Parallel()
	old := Request{Instruction: "old", Engine: "m", PermissionMode: PermAuto, AllowCLIDelegate: true, CustomTools: []CustomToolSpec{{Name: "old_tool", Enabled: true}}}
	c := Conversation{PlanMode: true, Turns: []Turn{{Request: old, Reply: Receipt{ID: "a", Phase: Done, Result: "ok"}}}}
	task, err := c.AsTask("a")
	if err != nil {
		t.Fatal(err)
	}
	q := task.Request
	if q.PermissionMode != PermSafe || !q.PlanMode || q.AllowCLIDelegate || !q.DisableMCPBridge || len(q.CustomTools) != 0 || len(q.ScheduledTools) != 0 {
		t.Fatalf("stale settings on promoted task: %+v", q)
	}
}
func TestUnresolvedDeliverySurvivesReceiptLimit(t *testing.T) {
	t.Parallel()
	pending := OutboundAttempt{Key: "unresolved", Status: OutboundStatusUncertain}
	items := make([]OutboundAttempt, 0, maxPersistedOutboundAttempts)
	for i := 0; i < maxPersistedOutboundAttempts; i++ {
		items = append(items, OutboundAttempt{Key: "key" + strings.Repeat("x", i), Status: OutboundStatusSent})
	}
	got := mergeOutboundAttempts([]OutboundAttempt{pending}, items)
	if len(got) != maxPersistedOutboundAttempts || got[0] != pending {
		t.Fatal("lost unresolved send")
	}
}
