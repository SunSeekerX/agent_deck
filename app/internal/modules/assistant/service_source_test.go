package assistant

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestModelSourceMetadataAndHostFormatting(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		model      inference.Model
		wantOrigin SourceOrigin
		wantAuth   string
		wantHost   string
		wantProto  string
	}{
		{
			name: "local_agent_bearer",
			model: inference.Model{
				ID:    "config:windows:claude",
				Label: "Claude Code",
				Name:  "claude-opus-5-5",
				Upstream: ir.UpstreamSpec{
					Protocol:     ir.ProtocolAnthropicMessages,
					BaseURL:      "https://nexus.example.com/api/v1",
					APIKey:       "tok-demo",
					ExtraHeaders: map[string]string{"X-Anthropic-Auth": "bearer"},
				},
			},
			wantOrigin: SourceOriginLocalAgent,
			wantAuth:   "auth_token",
			wantHost:   "nexus.example.com/api/v1",
			wantProto:  string(ir.ProtocolAnthropicMessages),
		},
		{
			name: "gateway_token",
			model: inference.Model{
				ID:    "gateway:abc123",
				Label: "AgentDeck",
				Name:  "gpt-5.4",
				Upstream: ir.UpstreamSpec{
					Protocol: ir.ProtocolOpenAIChat,
					BaseURL:  "http://127.0.0.1:18787/proxy/assistant",
					APIKey:   "gw-secret",
				},
			},
			wantOrigin: SourceOriginGateway,
			wantAuth:   "gateway_token",
			wantHost:   "127.0.0.1:18787",
			wantProto:  string(ir.ProtocolOpenAIChat),
		},
		{
			name: "profile_api_key",
			model: inference.Model{
				ID:    "profile:team-openai",
				Label: "Team OpenAI",
				Name:  "gpt-5.4",
				Upstream: ir.UpstreamSpec{
					Protocol: ir.ProtocolOpenAIResponses,
					BaseURL:  "https://api.openai.com/v1",
					APIKey:   "sk-demo",
				},
			},
			wantOrigin: SourceOriginProfile,
			wantAuth:   "api_key",
			wantHost:   "api.openai.com/v1",
			wantProto:  string(ir.ProtocolOpenAIResponses),
		},
		{
			name: "custom_local_no_auth",
			model: inference.Model{
				ID:    "local_setup",
				Label: "Custom Direct",
				Name:  "qwen3-32b",
				Upstream: ir.UpstreamSpec{
					Protocol: ir.ProtocolOpenAIChat,
					BaseURL:  "http://127.0.0.1:11434/v1",
				},
			},
			wantOrigin: SourceOriginCustom,
			wantAuth:   "local",
			wantHost:   "127.0.0.1:11434/v1",
			wantProto:  string(ir.ProtocolOpenAIChat),
		},
		{
			name: "remote_custom_header_auth",
			model: inference.Model{
				ID:    "direct:hdr",
				Label: "Header Proxy",
				Name:  "claude-4",
				Upstream: ir.UpstreamSpec{
					Protocol:     ir.ProtocolAnthropicMessages,
					BaseURL:      "https://relay.example.com/api/provider_a",
					ExtraHeaders: map[string]string{"Authorization": "Bearer ext-token"},
				},
			},
			wantOrigin: SourceOriginProfile,
			wantAuth:   "custom_header",
			wantHost:   "relay.example.com/api/provider_a",
			wantProto:  string(ir.ProtocolAnthropicMessages),
		},
		{
			name: "remote_https_no_key",
			model: inference.Model{
				ID:    "local_setup",
				Label: "Custom Direct",
				Name:  "claude-4",
				Upstream: ir.UpstreamSpec{
					Protocol: ir.ProtocolOpenAIChat,
					BaseURL:  "https://relay.example.com/api/provider_b",
				},
			},
			wantOrigin: SourceOriginCustom,
			wantAuth:   "none",
			wantHost:   "relay.example.com/api/provider_b",
			wantProto:  string(ir.ProtocolOpenAIChat),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, ok := ModelSource(tc.model)
			if !ok {
				t.Fatalf("ModelSource(%s) returned ok=false", tc.name)
			}
			if src.Origin != tc.wantOrigin {
				t.Errorf("Origin = %q, want %q", src.Origin, tc.wantOrigin)
			}
			if src.AuthHint != tc.wantAuth {
				t.Errorf("AuthHint = %q, want %q", src.AuthHint, tc.wantAuth)
			}
			if src.Protocol != tc.wantProto {
				t.Errorf("Protocol = %q, want %q", src.Protocol, tc.wantProto)
			}
			if src.Provider != tc.model.Label || src.ModelName != tc.model.Name {
				t.Errorf("Provider/ModelName = (%q, %q), want (%q, %q)", src.Provider, src.ModelName, tc.model.Label, tc.model.Name)
			}
			if gotHost := src.Host(); gotHost != tc.wantHost {
				t.Errorf("Host() = %q, want %q (target=%q)", gotHost, tc.wantHost, src.Target)
			}
		})
	}

	// Gateway chained target preserves arrow structure and distinct paths while stripping schemes.
	chain := CompactTargetHost("http://127.0.0.1:18787 → https://relay.example.com/api/a, https://relay.example.com/api/b")
	if want := "127.0.0.1:18787 → relay.example.com/api/a, relay.example.com/api/b"; chain != want {
		t.Fatalf("CompactTargetHost(chain) = %q, want %q", chain, want)
	}

	// CompactTargetForWidth preserves host + trailing route segment for long same-host paths.
	aShort := CompactTargetForWidth("https://nexus.example.com/very/deep/proxy/path/provider_alpha", 34)
	bShort := CompactTargetForWidth("https://nexus.example.com/very/deep/proxy/path/provider_beta", 34)
	if aShort == bShort || len([]rune(aShort)) > 34 || len([]rune(bShort)) > 34 {
		t.Fatalf("CompactTargetForWidth failed to keep distinct suffixes within budget: a=%q b=%q", aShort, bShort)
	}
}

func TestDeleteModelLifecycle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Deleting when no model.dat exists is a clean no-op.
	if err := DeleteModel(dir); err != nil {
		t.Fatalf("DeleteModel on empty dir failed: %v", err)
	}
	if err := DeleteModel(""); err == nil {
		t.Fatalf("DeleteModel on blank dir should fail")
	}

	m := inference.Model{
		ID:    "local_setup",
		Label: "Custom Direct",
		Name:  "gpt-5.4",
		Upstream: ir.UpstreamSpec{
			Protocol: ir.ProtocolOpenAIChat,
			BaseURL:  "https://api.example.com/v1",
			APIKey:   "sk-test",
		},
	}
	if err := SaveModel(dir, m); err != nil {
		t.Fatalf("SaveModel 1: %v", err)
	}
	// Second save creates .bak file as well.
	m.Name = "gpt-5.4-mini"
	if err := SaveModel(dir, m); err != nil {
		t.Fatalf("SaveModel 2: %v", err)
	}
	loaded, err := LoadModel(dir)
	if err != nil || !loaded.Valid() || loaded.Name != "gpt-5.4-mini" {
		t.Fatalf("LoadModel after save = (%+v, %v)", loaded, err)
	}

	if err := DeleteModel(dir); err != nil {
		t.Fatalf("DeleteModel failed: %v", err)
	}
	for _, name := range []string{"model.dat", "model.dat.bak"} {
		if _, statErr := os.Stat(filepath.Join(dir, "assistant", name)); !os.IsNotExist(statErr) {
			t.Fatalf("%s should be removed after DeleteModel, stat err=%v", name, statErr)
		}
	}
	after, err := LoadModel(dir)
	if err != nil || after.Valid() {
		t.Fatalf("LoadModel after delete = (%+v, %v), want empty zero model", after, err)
	}
}

func TestSettingsDisableLocalAgentReuseAndFailSafe(t *testing.T) {
	t.Parallel()

	def := DefaultSettings()
	if !def.LocalAgentReuseEnabled() || def.DisableLocalAgentReuse {
		t.Fatalf("DefaultSettings should enable local agent reuse by default: %+v", def)
	}
	fs := FailSafeSettings()
	if fs.LocalAgentReuseEnabled() || !fs.DisableLocalAgentReuse {
		t.Fatalf("FailSafeSettings must disable local agent reuse: %+v", fs)
	}

	dir := t.TempDir()
	cfg := DefaultSettings()
	cfg.DisableLocalAgentReuse = true
	if err := SaveSettings(dir, cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	loaded, err := LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if loaded.LocalAgentReuseEnabled() || !loaded.DisableLocalAgentReuse {
		t.Fatalf("loaded settings lost DisableLocalAgentReuse: %+v", loaded)
	}
}

func TestConversationPersistsModelTargetAcrossReloadAndFork(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rt := NewRuntime()
	src := Source{
		ID:        "model-local-claude",
		Label:     "Claude Code · claude-opus-5-5",
		Target:    "https://nexus.example.com",
		Origin:    SourceOriginLocalAgent,
		Provider:  "Claude Code",
		ModelName: "claude-opus-5-5",
		Protocol:  string(ir.ProtocolAnthropicMessages),
		AuthHint:  "auth_token",
		Generate: func(context.Context, string, string) (Answer, error) {
			return Answer{Text: "Hello from Claude Code", Tokens: 24}, nil
		},
	}
	rt.SetSources([]Source{src})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	book, err := OpenChats(ctx, dir, rt)
	if err != nil {
		t.Fatalf("OpenChats: %v", err)
	}

	tid, err := book.Send("", "", Request{
		Chat:        true,
		Engine:      src.ID,
		Instruction: "Ping service target",
		Language:    "en",
	}, false)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var conv Conversation
	for time.Now().Before(deadline) {
		snap := book.Snapshot()
		if c, ok := snap.ByID[tid]; ok && c.Last().Reply.Phase == Done {
			conv = c
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if conv.ID == "" || conv.Last().Reply.Phase != Done {
		t.Fatalf("conversation did not finish in time: %+v", conv)
	}
	if conv.ModelTarget != src.Target || conv.Last().Reply.ModelTarget != src.Target {
		t.Fatalf("expected ModelTarget=%q on conversation and turn, got conv=%q turn=%q",
			src.Target, conv.ModelTarget, conv.Last().Reply.ModelTarget)
	}

	forkedID, err := book.Fork(tid, conv.Last().Reply.ID)
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	forked, ok := book.Snapshot().ByID[forkedID]
	if !ok || forked.ModelTarget != src.Target {
		t.Fatalf("Fork ModelTarget = %q (ok=%v), want %q", forked.ModelTarget, ok, src.Target)
	}

	if err := book.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	// Re-open with empty sources (simulating disabled local agent reuse) and verify historical target persists.
	rtEmpty := NewRuntime()
	book2, err := OpenChats(ctx, dir, rtEmpty)
	if err != nil {
		t.Fatalf("OpenChats reload: %v", err)
	}
	defer func() { _ = book2.Shutdown(context.Background()) }()

	reloaded, ok := book2.Snapshot().ByID[tid]
	if !ok {
		t.Fatalf("reloaded conversation %q missing", tid)
	}
	if reloaded.ModelTarget != src.Target || reloaded.Last().Reply.ModelTarget != src.Target {
		t.Fatalf("reloaded ModelTarget mismatch: conv=%q turn=%q want=%q",
			reloaded.ModelTarget, reloaded.Last().Reply.ModelTarget, src.Target)
	}
}

func TestRevokingSourceImmediatelyStopsActiveMultiStepChatAndSteer(t *testing.T) {
	t.Parallel()

	// Case A: Explicit RevokeEngines (toggling off Local Agent Reuse) cancels an in-flight turn immediately.
	t.Run("explicit_revoke_cancels_inflight", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		rt := NewRuntime()

		var calls atomic.Int32
		inFlight := make(chan struct{}, 1)
		release := make(chan struct{})
		src := Source{
			ID:     "model-local-claude",
			Label:  "Claude Code · claude-opus-5-5",
			Target: "https://nexus.example.com/api/v1",
			Origin: SourceOriginLocalAgent,
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				calls.Add(1)
				select {
				case inFlight <- struct{}{}:
				default:
				}
				select {
				case <-ctx.Done():
					return inference.TurnResponse{}, ctx.Err()
				case <-release:
					return inference.TurnResponse{
						Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "should not complete"}},
						StopReason: "end_turn",
					}, nil
				}
			},
		}
		rt.SetSources([]Source{src})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		book, err := OpenChats(ctx, dir, rt)
		if err != nil {
			t.Fatalf("OpenChats: %v", err)
		}
		defer func() { _ = book.Shutdown(context.Background()) }()

		tid, err := book.Send("", "", Request{
			Chat:        true,
			Engine:      src.ID,
			Instruction: "Run long task",
			Language:    "en",
		}, false)
		if err != nil {
			t.Fatalf("Send: %v", err)
		}

		select {
		case <-inFlight:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for first RunTurn to start")
		}

		// Simulate toggling off Local Agent Reuse: remove from Runtime + call RevokeEngines.
		rt.SetSources(nil)
		book.RevokeEngines(src.ID)
		close(release)

		if steerErr := book.Steer(tid, "keep going"); steerErr == nil {
			t.Fatalf("expected Steer on revoked source to fail")
		}

		deadline := time.Now().Add(5 * time.Second)
		var finalConv Conversation
		for time.Now().Before(deadline) {
			if c, ok := book.Snapshot().ByID[tid]; ok && !c.Last().Reply.Phase.Busy() {
				finalConv = c
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if finalConv.Last().Reply.Phase != Failed || finalConv.Last().Reply.Error != string(ErrSource) {
			t.Fatalf("expected active turn stopped with Failed/source after RevokeEngines, got phase=%q err=%q",
				finalConv.Last().Reply.Phase, finalConv.Last().Reply.Error)
		}
		if gotCalls := calls.Load(); gotCalls != 1 {
			t.Fatalf("revoked source must never receive a second LLM request, got %d calls", gotCalls)
		}
	})

	// Case B: Removing source mid-tool-loop blocks the next iteration from issuing any new LLM call.
	t.Run("multistep_next_iteration_blocked_after_removal", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "note.txt"), []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		rt := NewRuntime()

		var calls atomic.Int32
		src := Source{
			ID:     "model-local-claude",
			Label:  "Claude Code · claude-opus-5-5",
			Target: "https://nexus.example.com/api/v1",
			Origin: SourceOriginLocalAgent,
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					// Remove the source before iteration 2 can run after tool execution!
					rt.SetSources(nil)
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "call-1",
							ToolName:   "list_dir",
							RawInput:   `{"path":"."}`,
						}},
						StopReason: "tool_use",
					}, nil
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "must not be called"}},
					StopReason: "end_turn",
				}, nil
			},
		}
		rt.SetSources([]Source{src})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		book, err := OpenChats(ctx, dir, rt)
		if err != nil {
			t.Fatalf("OpenChats: %v", err)
		}
		defer func() { _ = book.Shutdown(context.Background()) }()

		tid, err := book.Send("", "", Request{
			Chat:           true,
			Engine:         src.ID,
			WorkDir:        work,
			PermissionMode: PermAuto,
			Instruction:    "List directory then summarize",
			Language:       "en",
		}, false)
		if err != nil {
			t.Fatalf("Send: %v", err)
		}

		deadline := time.Now().Add(5 * time.Second)
		var finalConv Conversation
		for time.Now().Before(deadline) {
			if c, ok := book.Snapshot().ByID[tid]; ok && !c.Last().Reply.Phase.Busy() {
				finalConv = c
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if finalConv.Last().Reply.Phase != Failed || finalConv.Last().Reply.Error != string(ErrSource) {
			t.Fatalf("expected multi-step loop stopped with Failed/source on iter 2, got phase=%q err=%q",
				finalConv.Last().Reply.Phase, finalConv.Last().Reply.Error)
		}
		if gotCalls := calls.Load(); gotCalls != 1 {
			t.Fatalf("expected exactly 1 LLM call before source removal blocked iter 2, got %d", gotCalls)
		}
	})
}

func TestGatewayResolvedUpstreamRecordedOnTurnReceipt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rt := NewRuntime()
	src := Source{
		ID:     "model-gw-1",
		Label:  "AgentDeck · claude-4",
		Target: "http://127.0.0.1:18787 → https://a.example.com/v1, https://b.example.com/v1",
		Origin: SourceOriginGateway,
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			return inference.TurnResponse{
				Blocks:           []ir.ContentBlock{{Kind: ir.BlockText, Text: "served by b"}},
				StopReason:       "end_turn",
				ResolvedTarget:   "http://127.0.0.1:18787 → https://b.example.com/v1",
				ResolvedUpstream: "Provider B",
			}, nil
		},
	}
	rt.SetSources([]Source{src})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	book, err := OpenChats(ctx, dir, rt)
	if err != nil {
		t.Fatalf("OpenChats: %v", err)
	}
	defer func() { _ = book.Shutdown(context.Background()) }()

	tid, err := book.Send("", "", Request{Chat: true, Engine: src.ID, Instruction: "ping", Language: "en"}, false)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var conv Conversation
	for time.Now().Before(deadline) {
		if c, ok := book.Snapshot().ByID[tid]; ok && c.Last().Reply.Phase == Done {
			conv = c
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	wantTarget := "http://127.0.0.1:18787 → https://b.example.com/v1"
	if conv.ModelTarget != wantTarget || conv.Last().Reply.ModelTarget != wantTarget {
		t.Fatalf("expected actual gateway hit %q recorded, got conv=%q turn=%q",
			wantTarget, conv.ModelTarget, conv.Last().Reply.ModelTarget)
	}
}

func TestTruncatedForkDoesNotInheritLaterTurnModelTarget(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rt := NewRuntime()
	srcB := Source{
		ID:     "model-b",
		Label:  "Provider B · model-b",
		Target: "https://provider-b.example.com/v2",
		Generate: func(context.Context, string, string) (Answer, error) {
			return Answer{Text: "reply from B", Tokens: 10}, nil
		},
	}
	rt.SetSources([]Source{srcB})

	// Seed a legacy thread whose turn 1 had Model A with NO persisted ModelTarget,
	// followed by turn 2 switched to Model B with ModelTarget set.
	convID := "11111111-1111-4111-8111-111111111111"
	turn1ID := "22222222-2222-4222-8222-222222222222"
	turn2ID := "33333333-3333-4333-8333-333333333333"
	legacyConv := Conversation{
		ID:          convID,
		Title:       "Mixed History",
		Updated:     time.Now(),
		ModelLabel:  srcB.Label,
		ModelTarget: srcB.Target,
		Turns: []Turn{
			{
				Request: Request{Chat: true, Engine: "model-a", Instruction: "turn 1 on A"},
				Reply:   Receipt{ID: turn1ID, Started: time.Now(), Finished: time.Now(), Phase: Done, Result: "reply A", ModelLabel: "Provider A · model-a"},
			},
			{
				Request: Request{Chat: true, Engine: srcB.ID, Instruction: "turn 2 on B"},
				Reply:   Receipt{ID: turn2ID, Started: time.Now(), Finished: time.Now(), Phase: Done, Result: "reply B", ModelLabel: srcB.Label, ModelTarget: srcB.Target},
			},
		},
	}
	if err := taskStore(dir).write(convID+".chat", legacyConv); err != nil {
		t.Fatalf("seed legacy chat: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	book, err := OpenChats(ctx, dir, rt)
	if err != nil {
		t.Fatalf("OpenChats: %v", err)
	}
	defer func() { _ = book.Shutdown(context.Background()) }()

	forkedID, err := book.Fork(convID, turn1ID)
	if err != nil {
		t.Fatalf("Fork at turn 1: %v", err)
	}
	forked, ok := book.Snapshot().ByID[forkedID]
	if !ok {
		t.Fatalf("forked thread missing")
	}
	if forked.ModelTarget != "" {
		t.Fatalf("truncated fork at turn 1 must NOT inherit turn 2 ModelTarget %q, got %q", srcB.Target, forked.ModelTarget)
	}
	if forked.ModelLabel != "Provider A · model-a" {
		t.Fatalf("truncated fork ModelLabel = %q, want Provider A · model-a", forked.ModelLabel)
	}
}
