package assistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestScheduledTaskHarnessExecutionAndHeadlessApproval(t *testing.T) {
	t.Parallel()

	// 1. PermAuto scheduled task executes real write_file tool via native Harness and records Steps/Result/Usage.
	t.Run("perm_auto_executes_tools", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		work := t.TempDir()
		var calls atomic.Int32
		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Anthropic · claude-sonnet-4-5",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "sw1",
							ToolName:   "write_file",
							ToolInput:  map[string]any{"path": "scheduled_report.txt", "content": "daily-report-ok"},
						}},
						StopReason: "tool_use",
						Usage:      ir.Usage{InputTokens: 1200, OutputTokens: 80},
					}, nil
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Scheduled report created."}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 1600, OutputTokens: 40},
				}, nil
			},
		}})

		svc := testOpen(t, dir, rt)
		id, err := svc.Create(Request{
			Engine:         "m",
			UseHarness:     true,
			Instruction:    "Create scheduled_report.txt",
			WorkDir:        work,
			PermissionMode: PermAuto,
		})
		if err != nil {
			t.Fatal(err)
		}
		done := await(t, svc, id, Done)
		if done.Current.Result != "Scheduled report created." {
			t.Fatalf("unexpected result: %q (err=%q)", done.Current.Result, done.Current.Error)
		}
		if len(done.Current.Steps) != 1 || done.Current.Steps[0].ToolName != "write_file" || done.Current.Steps[0].Status != StepDone {
			t.Fatalf("expected 1 completed write_file step, got %+v", done.Current.Steps)
		}
		if done.Current.Calls != 2 || done.Current.LastPromptTokens != 1600 || done.Current.InputTokens != 2800 {
			t.Fatalf("unexpected token/call metrics: %+v", done.Current)
		}
		raw, err := os.ReadFile(filepath.Join(work, "scheduled_report.txt"))
		if err != nil || string(raw) != "daily-report-ok" {
			t.Fatalf("scheduled Harness did not write file: err=%v content=%q", err, string(raw))
		}
	})

	// 2. PermSafe headless scheduled task allows read_file and cleanly denies write_file without hanging!
	t.Run("perm_safe_headless_denies_mutating_tools", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "input.txt"), []byte("read-ok"), 0600); err != nil {
			t.Fatal(err)
		}

		var calls atomic.Int32
		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				switch calls.Add(1) {
				case 1:
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{
							{Kind: ir.BlockToolUse, ToolCallID: "r1", ToolName: "read_file", ToolInput: map[string]any{"path": "input.txt"}},
							{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "denied.txt", "content": "blocked"}},
						},
						StopReason: "tool_use",
					}, nil
				default:
					return inference.TurnResponse{
						Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Read succeeded, write denied safely."}},
						StopReason: "end_turn",
					}, nil
				}
			},
		}})

		svc := testOpen(t, dir, rt)
		id, err := svc.Create(Request{
			Engine:         "m",
			UseHarness:     true,
			Instruction:    "Read input.txt and try writing denied.txt",
			WorkDir:        work,
			PermissionMode: PermSafe,
		})
		if err != nil {
			t.Fatal(err)
		}
		done := await(t, svc, id, Done)
		if len(done.Current.Steps) != 2 {
			t.Fatalf("expected 2 steps, got %+v", done.Current.Steps)
		}
		if done.Current.Steps[0].Status != StepDone || done.Current.Steps[1].Status != StepDenied {
			t.Fatalf("expected read_file=StepDone and write_file=StepDenied, got %+v", done.Current.Steps)
		}
		if _, err := os.Stat(filepath.Join(work, "denied.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("PermSafe headless run must NOT write denied.txt")
		}
	})

	// 3. External SMTP delivery preserves Review -> Approve -> Grace -> Applying -> Done safety!
	t.Run("smtp_delivery_preserves_review_grace_applying", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "metrics.txt"), []byte("KPI=99.9%"), 0600); err != nil {
			t.Fatal(err)
		}

		var calls atomic.Int32
		var sent atomic.Int32
		var sentBody atomic.Value
		rt := NewRuntime()
		rt.sendMail = func(_ context.Context, d Delivery, _ string, text string) error {
			sent.Add(1)
			sentBody.Store(text)
			return nil
		}
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					return inference.TurnResponse{
						Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "r1", ToolName: "read_file", ToolInput: map[string]any{"path": "metrics.txt"}}},
						StopReason: "tool_use",
					}, nil
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Daily KPI report: 99.9%"}},
					StopReason: "end_turn",
				}, nil
			},
		}})

		svc := testOpen(t, dir, rt)
		svc.mu.Lock()
		svc.grace = 5 * time.Millisecond
		svc.mu.Unlock()

		id, err := svc.Create(Request{
			Engine:         "m",
			UseHarness:     true,
			Instruction:    "Read metrics.txt and draft email",
			WorkDir:        work,
			PermissionMode: PermSafe,
			Delivery: Delivery{
				Channel:  SMTP,
				Address:  "ops@example.org",
				Server:   "smtp.example.org:465",
				Account:  "bot@example.org",
				Password: "secret-password",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		rev := await(t, svc, id, Review)
		if sent.Load() != 0 {
			t.Fatal("SMTP sent before user Review approval!")
		}
		if len(rev.Current.Steps) != 1 || rev.Current.Steps[0].ToolName != "read_file" {
			t.Fatalf("Harness steps missing on Review receipt: %+v", rev.Current.Steps)
		}
		issue(t, svc, rev, Approve)
		done := await(t, svc, id, Done)
		if sent.Load() != 1 || done.Current.Result != "Daily KPI report: 99.9%" {
			t.Fatalf("unexpected delivery state: sent=%d result=%q", sent.Load(), done.Current.Result)
		}
		if got, _ := sentBody.Load().(string); got != "Daily KPI report: 99.9%" {
			t.Fatalf("unexpected mail body: %q", got)
		}
	})

	// 4. Truncated (max_tokens / Partial) scheduled Harness run ends Interrupted and NEVER delivers to SMTP!
	t.Run("partial_truncation_blocks_external_delivery", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		var sent atomic.Int32
		rt := NewRuntime()
		rt.sendMail = func(context.Context, Delivery, string, string) error {
			sent.Add(1)
			return nil
		}
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Half-written report..."}},
					StopReason: "max_tokens",
					Partial:    true,
				}, nil
			},
		}})

		svc := testOpen(t, dir, rt)
		id, err := svc.Create(Request{
			Engine:      "m",
			UseHarness:  true,
			Instruction: "Generate full report",
			Delivery: Delivery{
				Channel:  SMTP,
				Address:  "ops@example.org",
				Server:   "smtp.example.org:465",
				Account:  "bot@example.org",
				Password: "secret-password",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		interrupted := await(t, svc, id, Interrupted)
		if !interrupted.Current.Partial || interrupted.Current.Error != "max_tokens" {
			t.Fatalf("expected Partial=true Error=max_tokens, got %+v", interrupted.Current)
		}
		if sent.Load() != 0 {
			t.Fatal("truncated output was delivered to external SMTP channel!")
		}
	})
}

func TestConcurrentConfirmScheduleProposalIdempotent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p1",
						ToolName:   "propose_schedule",
						ToolInput: map[string]any{
							"title":       "Daily Digest",
							"instruction": "Compile daily digest",
							"repeat":      "daily",
							"hour":        9,
							"minute":      0,
						},
					}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Proposed daily digest."}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	svc := testOpen(t, dir, rt)
	b := newChats(t, dir, rt)

	id, err := b.Send("", "", Request{Engine: "m", Instruction: "Schedule a daily digest"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turnID := c.Last().Reply.ID
	stepID := c.Last().Reply.Steps[0].ID

	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount atomic.Int32
	var createdIDs sync.Map
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tid, err := b.ConfirmScheduleProposal(id, turnID, stepID, svc, nil)
			if err == nil && tid != "" {
				okCount.Add(1)
				createdIDs.Store(tid, true)
			} else if !errors.Is(err, ErrBusy) && !errors.Is(err, ErrInvalid) {
				t.Errorf("unexpected concurrent confirm error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 1 {
		t.Fatalf("expected exactly 1 successful confirmation, got %d", okCount.Load())
	}
	tasks := svc.Snapshot().Tasks
	if len(tasks) != 1 {
		t.Fatalf("expected exactly 1 scheduled task created, got %d", len(tasks))
	}
	wantKey := id + ":" + turnID + ":" + stepID
	if tasks[0].Request.OriginProposalID != wantKey {
		t.Fatalf("OriginProposalID = %q, want %q", tasks[0].Request.OriginProposalID, wantKey)
	}

	// Direct idempotent retry on Service.ScheduleProposal with same OriginProposalID returns same task ID.
	dupID, err := svc.ScheduleProposal(*c.Last().Reply.Steps[0].ScheduleProposal, Request{
		Engine:           "m",
		OriginProposalID: wantKey,
	}, Schedule{Repeat: "daily", Hour: 9})
	if err != nil || dupID != tasks[0].ID {
		t.Fatalf("idempotent ScheduleProposal retry mismatch: id=%q want=%q err=%v", dupID, tasks[0].ID, err)
	}
	if len(svc.Snapshot().Tasks) != 1 {
		t.Fatalf("idempotent retry created duplicate task: count=%d", len(svc.Snapshot().Tasks))
	}
}

func TestScheduleProposalSMTPValidationAndDeliveryOverride(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p_smtp",
						ToolName:   "propose_schedule",
						ToolInput: map[string]any{
							"title":            "Weekly Email",
							"instruction":      "Send weekly metrics email",
							"repeat":           "weekly",
							"hour":             8,
							"minute":           30,
							"day":              1,
							"delivery_channel": "smtp",
							"delivery_address": "team@example.org",
						},
					}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Proposed weekly SMTP schedule."}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	svc := testOpen(t, dir, rt)
	plan := Schedule{Repeat: "weekly", Hour: 8, Minute: 30, Day: 1}

	// 1. Direct ScheduleProposal with Channel==SMTP and missing fields MUST fail with ErrTarget (never degrade to Draft!).
	if _, err := svc.ScheduleProposal(ScheduleProposal{
		Title:           "Incomplete SMTP",
		Instruction:     "Send email",
		Repeat:          "weekly",
		Hour:            8,
		Minute:          30,
		Day:             1,
		DeliveryChannel: SMTP,
	}, Request{Engine: "m", WorkDir: work}, plan); !errors.Is(err, ErrTarget) {
		t.Fatalf("incomplete SMTP proposal err = %v, want ErrTarget", err)
	}
	if len(svc.Snapshot().Tasks) != 0 {
		t.Fatal("incomplete SMTP proposal silently created a task!")
	}

	// 2. Complete SMTP proposal with WorkDir + WebLink passes validation and creates a real SMTP task!
	directID, err := svc.ScheduleProposal(ScheduleProposal{
		Title:            "Complete SMTP",
		Instruction:      "Check site and email team",
		Repeat:           "weekly",
		Hour:             8,
		Minute:           30,
		Day:              1,
		WorkDir:          work,
		WebURL:           "https://example.org/status",
		WebLink:          "Details",
		DeliveryChannel:  SMTP,
		DeliveryAddress:  "team@example.org",
		DeliveryServer:   "smtp.example.org:465",
		DeliveryAccount:  "bot@example.org",
		DeliveryPassword: "super-secret-smtp-pass",
	}, Request{Engine: "m"}, plan)
	if err != nil || directID == "" {
		t.Fatalf("complete SMTP ScheduleProposal failed: id=%q err=%v", directID, err)
	}
	var created Task
	for _, task := range svc.Snapshot().Tasks {
		if task.ID == directID {
			created = task
			break
		}
	}
	if created.Request.Delivery.Channel != SMTP ||
		created.Request.Delivery.Server != "smtp.example.org:465" ||
		created.Request.Delivery.Account != "bot@example.org" ||
		created.Request.WorkDir != work ||
		created.Request.Web.Link != "Details" ||
		!created.Request.UseHarness {
		t.Fatalf("SMTP task fields not preserved: %+v", created.Request)
	}

	// 3. Inline proposal confirmation via ConfirmScheduleProposalWithDelivery:
	//    first without SMTP credentials fails with ErrTarget (and stays unconfirmed),
	//    then with SMTP Delivery override succeeds without leaking password into .chat!
	b := newChats(t, dir, rt)
	tid, err := b.Send("", "", Request{Engine: "m", Instruction: "Set up weekly email", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, tid, 1, Done)
	turnID := c.Last().Reply.ID
	stepID := c.Last().Reply.Steps[0].ID

	if _, err := b.ConfirmScheduleProposal(tid, turnID, stepID, svc, nil); !errors.Is(err, ErrTarget) {
		t.Fatalf("ConfirmScheduleProposal missing SMTP credentials err = %v, want ErrTarget", err)
	}
	overrideDel := &Delivery{
		Channel:  SMTP,
		Address:  "team@example.org",
		Server:   "smtp.example.org:587",
		Account:  "sender@example.org",
		Password: "override-smtp-password",
	}
	taskID, err := b.ConfirmScheduleProposalWithDelivery(tid, turnID, stepID, svc, nil, overrideDel)
	if err != nil || taskID == "" {
		t.Fatalf("ConfirmScheduleProposalWithDelivery failed: id=%q err=%v", taskID, err)
	}
	snap := b.Snapshot().ByID[tid]
	confirmedProp := snap.Last().Reply.Steps[0].ScheduleProposal
	if !confirmedProp.Confirmed || confirmedProp.TaskID != taskID || confirmedProp.WorkDir != work || confirmedProp.DeliveryServer != "smtp.example.org:587" {
		t.Fatalf("confirmed proposal metadata mismatch: %+v", confirmedProp)
	}
	// Reload chat from disk and verify secret DeliveryPassword was never persisted into .chat!
	var reloaded Conversation
	if err := taskStore(dir).read(tid+".chat", &reloaded); err != nil {
		t.Fatalf("read .chat failed: %v", err)
	}
	if pw := reloaded.Last().Reply.Steps[0].ScheduleProposal.DeliveryPassword; pw != "" {
		t.Fatalf("SMTP password leaked into persisted .chat: %q", pw)
	}
	rawChat, _ := os.ReadFile(filepath.Join(dir, "assistant", tid+".chat"))
	if strings.Contains(string(rawChat), "override-smtp-password") {
		t.Fatal("plaintext SMTP password found in .chat file")
	}
}

// Regressions #9 & #10: Scheduled Harness blocks direct send_notification /
// submit_web_form / propose_schedule (enforcing single unified pipeline) AND
// inherits PlanMode=true from read-only conversations (blocking writes!).
func TestScheduledHarnessUnifiedOutboundAndInheritedPlanMode(t *testing.T) {
	t.Parallel()

	t.Run("scheduled_mode_blocks_direct_outbound_tools", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		work := t.TempDir()

		var calls atomic.Int32
		var directMailCalls atomic.Int32
		var pipelineMailCalls atomic.Int32
		var advertisedTools []string
		var mu sync.Mutex

		rt := NewRuntime()
		rt.sendMail = func(ctx context.Context, d Delivery, runID, body string) error {
			if strings.Contains(body, "DIRECT_BYPASS") {
				directMailCalls.Add(1)
			} else {
				pipelineMailCalls.Add(1)
			}
			return nil
		}
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					mu.Lock()
					for _, td := range req.Tools {
						advertisedTools = append(advertisedTools, td.Name)
					}
					mu.Unlock()
					// Even if the model hallucinates calling send_notification & submit_web_form,
					// scheduledMode MUST reject both!
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{
							{
								Kind:       ir.BlockToolUse,
								ToolCallID: "bad_notify",
								ToolName:   "send_notification",
								ToolInput: map[string]any{
									"channel": "smtp", "address": "ops@example.org", "message": "DIRECT_BYPASS",
									"server": "smtp.example.org:587", "account": "bot@example.org", "password": "secret",
								},
							},
							{
								Kind:       ir.BlockToolUse,
								ToolCallID: "bad_form",
								ToolName:   "submit_web_form",
								ToolInput:  map[string]any{"url": "https://example.org/form", "fields": "a=b"},
							},
						},
						StopReason: "tool_use",
					}, nil
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "UNIFIED_PIPELINE_REPORT"}},
					StopReason: "end_turn",
				}, nil
			},
		}})

		svc := testOpen(t, dir, rt)
		svc.mu.Lock()
		svc.grace = 5 * time.Millisecond
		svc.mu.Unlock()

		id, err := svc.Create(Request{
			Engine:         "m",
			UseHarness:     true,
			Instruction:    "Compile and send report",
			WorkDir:        work,
			PermissionMode: PermAuto,
			Delivery: Delivery{
				Channel:  SMTP,
				Address:  "ops@example.org",
				Server:   "smtp.example.org:465",
				Account:  "bot@example.org",
				Password: "secret",
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		rev := await(t, svc, id, Review)
		mu.Lock()
		tools := append([]string(nil), advertisedTools...)
		mu.Unlock()
		for _, forbidden := range []string{"send_notification", "submit_web_form", "propose_schedule"} {
			for _, got := range tools {
				if got == forbidden {
					t.Fatalf("scheduledMode advertised forbidden tool %q!", forbidden)
				}
			}
		}
		if len(rev.Current.Steps) != 2 || rev.Current.Steps[0].Status != StepError || rev.Current.Steps[1].Status != StepError {
			t.Fatalf("scheduledMode did not reject direct outbound tool calls: %+v", rev.Current.Steps)
		}
		if directMailCalls.Load() != 0 || pipelineMailCalls.Load() != 0 {
			t.Fatalf("mail was sent before Review approval: direct=%d pipeline=%d", directMailCalls.Load(), pipelineMailCalls.Load())
		}

		issue(t, svc, rev, Approve)
		await(t, svc, id, Done)
		if directMailCalls.Load() != 0 || pipelineMailCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 unified pipeline mail and 0 direct mails, got direct=%d pipeline=%d", directMailCalls.Load(), pipelineMailCalls.Load())
		}
	})

	t.Run("plan_mode_inherited_by_scheduled_proposal_blocks_writes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "readme.txt"), []byte("read-me-ok"), 0600); err != nil {
			t.Fatal(err)
		}

		var calls atomic.Int32
		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				switch calls.Add(1) {
				case 1:
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "ps1",
							ToolName:   "propose_schedule",
							ToolInput: map[string]any{
								"title":       "Read-only audit",
								"instruction": "Read readme.txt and try writing",
								"repeat":      "daily",
								"hour":        9,
								"minute":      0,
							},
						}},
						StopReason: "tool_use",
					}, nil
				case 2:
					return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "Proposed read-only schedule."}}}, nil
				case 3:
					// Scheduled task execution: try both read_file (allowed) and write_file (MUST be blocked by PlanMode!).
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{
							{Kind: ir.BlockToolUse, ToolCallID: "sr1", ToolName: "read_file", ToolInput: map[string]any{"path": "readme.txt"}},
							{Kind: ir.BlockToolUse, ToolCallID: "sw1", ToolName: "write_file", ToolInput: map[string]any{"path": "illegal.txt", "content": "nope"}},
						},
						StopReason: "tool_use",
					}, nil
				default:
					return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "Scheduled audit completed safely."}}}, nil
				}
			},
		}})

		svc := testOpen(t, dir, rt)
		b := newChats(t, dir, rt)

		// Start chat in PlanMode=true!
		chatID, err := b.Send("", "", Request{
			Engine:         "m",
			Instruction:    "Propose a read-only daily audit",
			WorkDir:        work,
			PermissionMode: PermAuto,
			PlanMode:       true,
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		c := awaitChat(t, b, chatID, 1, Done)
		taskID, err := b.ConfirmScheduleProposal(chatID, c.Last().Reply.ID, c.Last().Reply.Steps[0].ID, svc, nil)
		if err != nil {
			t.Fatalf("ConfirmScheduleProposal failed: %v", err)
		}
		var task Task
		for _, tk := range svc.Snapshot().Tasks {
			if tk.ID == taskID {
				task = tk
				break
			}
		}
		if !task.Request.PlanMode {
			t.Fatal("confirmed scheduled task did NOT inherit PlanMode=true!")
		}

		// Execute the scheduled task immediately -> read_file succeeds, write_file MUST be denied by PlanMode!
		issue(t, svc, task, StartNow)
		done := await(t, svc, taskID, Done)
		if len(done.Current.Steps) != 2 || done.Current.Steps[0].Status != StepDone || done.Current.Steps[1].Status != StepDenied {
			t.Fatalf("expected read=StepDone & write=StepDenied in PlanMode scheduled task, got %+v", done.Current.Steps)
		}
		if _, err := os.Stat(filepath.Join(work, "illegal.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("PlanMode scheduled task wrote illegal.txt to disk!")
		}
	})
}

// Regression #12: Atomic schedule confirmation rolls back freshly created task on
// .chat write failure, and idempotent re-confirm syncs proposal card to ACTUAL task.
func TestConfirmScheduleProposalAtomicRollbackAndIdempotentSync(t *testing.T) {
	t.Parallel()

	t.Run("rollback_orphan_task_on_chat_write_failure", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		var calls atomic.Int32
		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "p1",
							ToolName:   "propose_schedule",
							ToolInput: map[string]any{
								"title":       "Rollback Test",
								"instruction": "Do daily check",
								"repeat":      "daily",
								"hour":        10,
								"minute":      30,
							},
						}},
						StopReason: "tool_use",
					}, nil
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "proposed"}}}, nil
			},
		}})

		svc := testOpen(t, dir, rt)
		b := newChats(t, dir, rt)
		chatID, err := b.Send("", "", Request{Engine: "m", Instruction: "schedule check"}, false)
		if err != nil {
			t.Fatal(err)
		}
		c := awaitChat(t, b, chatID, 1, Done)
		turnID := c.Last().Reply.ID
		stepID := c.Last().Reply.Steps[0].ID

		// Break ONLY b.disk.root (svc.disk.root stays healthy so task creation succeeds, then .chat write fails!).
		blocker := filepath.Join(t.TempDir(), "chat_blocker")
		if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		b.mu.Lock()
		origRoot := b.disk.root
		b.disk.root = blocker
		b.mu.Unlock()

		tid, err := b.ConfirmScheduleProposal(chatID, turnID, stepID, svc, nil)
		if !errors.Is(err, ErrStore) || tid != "" {
			t.Fatalf("expected (\"\", ErrStore) after atomic rollback, got (%q, %v)", tid, err)
		}
		if got := len(svc.Snapshot().Tasks); got != 0 {
			t.Fatalf("orphan scheduled task survived failed .chat write! count=%d", got)
		}
		if b.Snapshot().ByID[chatID].Last().Reply.Steps[0].ScheduleProposal.Confirmed {
			t.Fatal("proposal marked Confirmed despite atomic rollback!")
		}

		// Restore .chat store -> re-confirm succeeds cleanly!
		b.mu.Lock()
		b.disk.root = origRoot
		b.mu.Unlock()
		tid, err = b.ConfirmScheduleProposal(chatID, turnID, stepID, svc, nil)
		if err != nil || tid == "" || len(svc.Snapshot().Tasks) != 1 {
			t.Fatalf("retry ConfirmScheduleProposal failed: tid=%q err=%v tasks=%d", tid, err, len(svc.Snapshot().Tasks))
		}
	})

	t.Run("idempotent_reconfirm_syncs_actual_persisted_task", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		var calls atomic.Int32
		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "p2",
							ToolName:   "propose_schedule",
							ToolInput: map[string]any{
								"title":       "Sync Test",
								"instruction": "Send daily summary",
								"repeat":      "daily",
								"hour":        9,
								"minute":      15,
							},
						}},
						StopReason: "tool_use",
					}, nil
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "proposed"}}}, nil
			},
		}})

		svc := testOpen(t, dir, rt)
		b := newChats(t, dir, rt)
		chatID, err := b.Send("", "", Request{Engine: "m", Instruction: "schedule summary"}, false)
		if err != nil {
			t.Fatal(err)
		}
		c := awaitChat(t, b, chatID, 1, Done)
		turnID := c.Last().Reply.ID
		stepID := c.Last().Reply.Steps[0].ID
		propKey := chatID + ":" + turnID + ":" + stepID

		// Pre-create the persisted task under the same OriginProposalID (simulating prior crash
		// right before .chat updated) at daily 09:15 with real SMTP delivery.
		origTaskID, err := svc.ScheduleProposal(ScheduleProposal{
			Title:            "Sync Test",
			Instruction:      "Send daily summary",
			Repeat:           "daily",
			Hour:             9,
			Minute:           15,
			DeliveryChannel:  SMTP,
			DeliveryAddress:  "real@example.org",
			DeliveryServer:   "smtp.real.org:465",
			DeliveryAccount:  "bot@real.org",
			DeliveryPassword: "secret",
		}, Request{Engine: "m", OriginProposalID: propKey}, Schedule{Repeat: "daily", Hour: 9, Minute: 15})
		if err != nil {
			t.Fatal(err)
		}

		// User re-confirms with edited schedule (weekly 22:45) and different delivery!
		editedSched := Schedule{Repeat: "weekly", Hour: 22, Minute: 45, Day: 3}
		editedDel := &Delivery{
			Channel:  SMTP,
			Address:  "edited@example.org",
			Server:   "smtp.edited.org:587",
			Account:  "other@edited.org",
			Password: "other-password",
		}
		gotID, err := b.ConfirmScheduleProposalWithDelivery(chatID, turnID, stepID, svc, &editedSched, editedDel)
		if err != nil {
			t.Fatalf("idempotent ConfirmScheduleProposalWithDelivery failed: %v", err)
		}
		if gotID != origTaskID || len(svc.Snapshot().Tasks) != 1 {
			t.Fatalf("expected existing task %q (count=1), got %q (count=%d)", origTaskID, gotID, len(svc.Snapshot().Tasks))
		}
		card := b.Snapshot().ByID[chatID].Last().Reply.Steps[0].ScheduleProposal
		if !card.Confirmed || card.Repeat != "daily" || card.Hour != 9 || card.Minute != 15 ||
			card.DeliveryAddress != "real@example.org" || card.DeliveryServer != "smtp.real.org:465" {
			t.Fatalf("proposal card did NOT sync to actual persisted task! got %+v", card)
		}
	})
}

// Regression #14: Scheduled Harness returning >96 KiB MUST fail with ErrLimit +
// Partial=true instead of silently truncating and delivering an incomplete report!
func TestScheduledHarnessResultOverflowFailsInsteadOfSilentTruncation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var sent atomic.Int32
	oversized := strings.Repeat("OVERFLOW_REPORT_DATA_0123456789\n", 4000) // ~128 KiB > 96 KiB maxResult

	rt := NewRuntime()
	rt.sendMail = func(context.Context, Delivery, string, string) error {
		sent.Add(1)
		return nil
	}
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: oversized}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	// 1. Direct prepareWithDir check: returns ErrLimit with Partial=true and Error="result_truncated".
	directTask := Task{
		ID: "t-direct",
		Request: Request{
			Engine:      "m",
			UseHarness:  true,
			Instruction: "produce oversized report",
		},
		Current: Receipt{ID: "r-direct"},
	}
	if err := rt.prepareWithDir(context.Background(), dir, &directTask, func(Phase, string) error { return nil }); !errors.Is(err, ErrLimit) {
		t.Fatalf("prepareWithDir on >96 KiB result err = %v, want ErrLimit", err)
	}
	if !directTask.Current.Partial || directTask.Current.Error != "result_truncated" {
		t.Fatalf("expected Partial=true Error=result_truncated, got %+v", directTask.Current)
	}

	// 2. End-to-end Service execution: fails cleanly and NEVER enters Review/Grace or sends SMTP!
	svc := testOpen(t, dir, rt)
	id, err := svc.Create(Request{
		Engine:      "m",
		UseHarness:  true,
		Instruction: "produce oversized report for SMTP",
		Delivery: Delivery{
			Channel:  SMTP,
			Address:  "ops@example.org",
			Server:   "smtp.example.org:465",
			Account:  "bot@example.org",
			Password: "secret",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	failed := await(t, svc, id, Failed)
	if !failed.Current.Partial || failed.Current.Error != "result_truncated" {
		t.Fatalf("scheduled task overflow receipt mismatch: %+v", failed.Current)
	}
	if sent.Load() != 0 {
		t.Fatal("oversized truncated report was sent to SMTP!")
	}
}

// Regression #25 (scheduled): Scheduled Harness persists Receipt.SubagentCostUSD!
func TestScheduledHarnessPersistsSubagentCostUSD(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mainCalls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{
		{
			ID:    "opus",
			Label: "Anthropic · claude-opus-4",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if mainCalls.Add(1) == 1 {
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "sp_sched",
							ToolName:   "spawn_subagent",
							ToolInput:  map[string]any{"tasks": []map[string]any{{"role": "reviewer", "prompt": "check"}}},
						}},
						StopReason: "tool_use",
						Usage:      ir.Usage{InputTokens: 20_000, OutputTokens: 2_000},
					}, nil
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "scheduled subagent done"}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 20_000, OutputTokens: 2_000},
				}, nil
			},
		},
		{
			ID:    "mini",
			Label: "OpenAI · gpt-4o-mini",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "mini ok"}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 400_000, OutputTokens: 40_000},
				}, nil
			},
		},
	})

	svc := testOpen(t, dir, rt)
	id, err := svc.Create(Request{
		Engine:         "opus",
		Reviewer:       "mini",
		UseHarness:     true,
		Instruction:    "scheduled mixed subagent",
		WorkDir:        work,
		PermissionMode: PermAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := await(t, svc, id, Done)
	wantSubCost := EstimateTurnCostUSD("OpenAI · gpt-4o-mini", 400_000, 40_000, 0)
	if done.Current.SubagentCostUSD != wantSubCost {
		t.Fatalf("scheduled Receipt.SubagentCostUSD = %.6f, want %.6f", done.Current.SubagentCostUSD, wantSubCost)
	}
}

func TestScheduledLargeSingleDeltaNeverDeliversPrefix(t *testing.T) {
	t.Parallel()
	rt := NewRuntime()
	rt.SetSources([]Source{{ID: "m", Label: "m", RunTurn: func(ctx context.Context, q inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		cb.OnTextDelta("short prefix")
		cb.OnTextDelta(strings.Repeat("x", maxResult*2+1))
		cb.OnTextDelta("tail")
		return inference.TurnResponse{StopReason: "end_turn"}, nil
	}}})
	task := Task{ID: "sched", Request: Request{Chat: true, Engine: "m", Instruction: "report"}, Current: Receipt{ID: "run"}}
	if err := rt.prepareWithDir(context.Background(), t.TempDir(), &task, func(Phase, string) error { return nil }); !errors.Is(err, ErrLimit) || !task.Current.Partial || task.Current.Error != "result_truncated" {
		t.Fatalf("large frame accepted: %v %v", err, task.Current.Error)
	}
}
