package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func waitForRequest(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("expected request did not start")
	}
}

func TestRevokeDuringCompactAndSideQuestion(t *testing.T) {
	for _, mode := range []string{"manual_compact", "side_question", "between_chunks"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			rt := NewRuntime()
			started := make(chan struct{})
			var calls atomic.Int32
			src := Source{ID: "a", Label: "A", Generate: func(ctx context.Context, _, _ string) (Answer, error) {
				if calls.Add(1) == 1 {
					close(started)
					if mode == "between_chunks" {
						rt.SetSources(nil)
						return Answer{Text: "partial summary"}, nil
					}
				}
				select {
				case <-ctx.Done():
					return Answer{}, ctx.Err()
				case <-time.After(4 * time.Second):
					return Answer{}, errors.New("not cancelled")
				}
			}}
			rt.SetSources([]Source{src})
			book := newChats(t, t.TempDir(), rt)
			c := Conversation{ID: "thread", Title: "long conversation"}
			for range 8 {
				c.Turns = append(c.Turns, Turn{Request: Request{Engine: "a", Instruction: "read"}, Reply: Receipt{Phase: Done, Result: strings.Repeat("segment", 3500)}})
			}
			if len(BuildCompactionSegmentChunks(c, defaultCompactionChunkBytes)) < 2 {
				t.Fatal("missing multi-chunk fixture")
			}
			book.mu.Lock()
			book.threads[c.ID] = c
			book.mu.Unlock()
			result := make(chan error, 1)
			go func() {
				if mode == "side_question" {
					_, e := book.AskSide(context.Background(), c.ID, "a", "question")
					result <- e
					return
				}
				result <- book.Compact(context.Background(), c.ID, "a")
			}()
			waitForRequest(t, started)
			if mode != "between_chunks" {
				rt.SetSources(nil)
				book.RevokeEngines("a")
			}
			select {
			case err := <-result:
				if !errors.Is(err, ErrSource) {
					t.Fatalf("expected removed source, got %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("revocation did not interrupt the request")
			}
			if calls.Load() != 1 || book.Snapshot().ByID[c.ID].CompactedUntil > 0 || book.IsBusy(c.ID) {
				t.Fatal("revocation allowed another request or committed a partial summary")
			}
		})
	}
}

func reviewerStep() inference.TurnResponse {
	return inference.TurnResponse{StopReason: "tool_use", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "review", ToolName: "spawn_subagent", ToolInput: map[string]any{"tasks": []map[string]any{{"role": "reviewer", "prompt": "Check the draft"}}}}}}
}

func TestRevokeReviewerStopsDependentRun(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		name := "conversation"
		if scheduled {
			name = "schedule"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt := NewRuntime()
			started := make(chan struct{})
			var mainCalls atomic.Int32
			primary := Source{ID: "primary", Label: "Primary", Target: "https://primary.example", RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if mainCalls.Add(1) != 1 {
					return inference.TurnResponse{}, errors.New("unexpected fallback")
				}
				cb.OnTextDelta("saved draft")
				return reviewerStep(), nil
			}}
			reviewer := Source{ID: "review", Label: "Reviewer", Target: "https://review.example", RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				close(started)
				select {
				case <-ctx.Done():
					return inference.TurnResponse{}, ctx.Err()
				case <-time.After(5 * time.Second):
					return inference.TurnResponse{}, errors.New("reviewer was not cancelled")
				}
			}}
			rt.SetSources([]Source{primary, reviewer})
			q := Request{Engine: primary.ID, Reviewer: reviewer.ID, Instruction: "Write and review", Chat: true, PermissionMode: PermAuto, WorkDir: t.TempDir()}
			var revoke func(...string)
			var receipt func() Receipt
			if scheduled {
				s := testOpen(t, t.TempDir(), rt)
				id, e := s.Create(q)
				if e != nil {
					t.Fatal(e)
				}
				revoke = s.RevokeEngines
				receipt = func() Receipt { return await(t, s, id, Failed).Current }
			} else {
				book := newChats(t, t.TempDir(), rt)
				id, e := book.Send("", "", q, false)
				if e != nil {
					t.Fatal(e)
				}
				revoke = book.RevokeEngines
				receipt = func() Receipt { return awaitChat(t, book, id, 1, Failed).Last().Reply }
			}
			waitForRequest(t, started)
			rt.SetSources([]Source{primary})
			revoke(reviewer.ID)
			r := receipt()
			if mainCalls.Load() != 1 || !r.SourceRevoked || r.Error != string(ErrSource) || !r.Partial || !strings.Contains(r.Result, "saved draft") {
				t.Fatalf("calls=%d revoked=%t error=%q partial=%t result=%q", mainCalls.Load(), r.SourceRevoked, r.Error, r.Partial, r.Result)
			}
			if got := selectSubagentSource(&toolContext{rt: rt, req: q, primarySource: primary}, "reviewer"); got.ID != "" {
				t.Fatal("missing reviewer fell back to primary")
			}
		})
	}
}

func TestServiceHitsDuringIterationAndReload(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt := NewRuntime()
	first := ServiceHit{Name: "Team A", Target: "http://127.0.0.1:1234 → https://a.example/one"}
	second := ServiceHit{Name: "Team B", Target: "http://127.0.0.1:1234 → https://b.example/two"}
	var initial, updated atomic.Int32
	pause := make(chan struct{})
	defer close(pause)
	src := Source{ID: "gateway", Label: "Gateway · example", Origin: SourceOriginGateway, Target: "http://127.0.0.1:1234 → https://a.example/one, https://b.example/two"}
	next := src
	next.RunTurn = func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		updated.Add(1)
		cb.OnResolved(second.Target, second.Name)
		cb.OnTextDelta("streaming")
		select {
		case <-ctx.Done():
			return inference.TurnResponse{}, ctx.Err()
		case <-pause:
		}
		cb.OnResolved(first.Target, first.Name)
		return inference.TurnResponse{StopReason: "end_turn", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "streaming"}}}, nil
	}
	src.RunTurn = func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		initial.Add(1)
		cb.OnResolved(first.Target, first.Name)
		rt.SetSources([]Source{next})
		return inference.TurnResponse{StopReason: "tool_use", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "call", ToolName: "list_dir", RawInput: `{"path":"."}`}}}, nil
	}
	rt.SetSources([]Source{src})
	book := newChats(t, dir, rt)
	id, err := book.Send("", "", Request{Engine: src.ID, Chat: true, WorkDir: t.TempDir(), Instruction: "list", PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	live := awaitLive(t, book, id, func(st LiveTurnState) bool { return len(st.Services) == 2 })
	if !slices.Equal(live.Services, []ServiceHit{second, first}) {
		t.Fatal(live.Services)
	}
	pause <- struct{}{}
	c := awaitChat(t, book, id, 1, Done)
	if initial.Load() != 1 || updated.Load() != 1 || !slices.Equal(c.Last().Reply.Services, []ServiceHit{first, second}) || c.ModelTarget != first.Target || live.Services[0] != second {
		t.Fatalf("unexpected service history %+v", c.Last().Reply.Services)
	}
	if err = book.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	reopened := newChats(t, dir, NewRuntime())
	got := reopened.Snapshot().ByID[id].Last().Reply.Services
	if !slices.Equal(got, []ServiceHit{first, second}) {
		t.Fatalf("history lost after restart: %+v", got)
	}
}

func TestSourceAuthPrecedence(t *testing.T) {
	t.Parallel()
	m := inference.Model{ID: "direct:team", Name: "model", Upstream: ir.UpstreamSpec{BaseURL: "https://service.example", APIKey: "test", Protocol: ir.ProtocolAnthropicMessages, ExtraHeaders: map[string]string{"authorization": "custom", "x-anthropic-auth": "bearer"}}}
	if src, ok := ModelSource(m); !ok || src.AuthHint != "custom_header" {
		t.Fatalf("authorization precedence: %q", src.AuthHint)
	}
	delete(m.Upstream.ExtraHeaders, "authorization")
	if src, _ := ModelSource(m); src.AuthHint != "auth_token" {
		t.Fatalf("case-insensitive hint: %q", src.AuthHint)
	}
}
