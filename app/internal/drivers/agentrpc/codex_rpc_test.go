package agentrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

func TestCodexHandshakeResumeExcludeTurnsAndFallback(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newCodexSessionWithTransport(LaunchOptions{
		Harness:         HarnessCodex,
		Env:             envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
		WorkDir:         "/tmp/repo",
		ResumeSessionID: "thr-old",
		Model:           "gpt-5.4",
		Effort:          "high",
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	var (
		mu           sync.Mutex
		methods      []string
		resumeParams map[string]any
		startParams  map[string]any
	)

	go func() {
		defer srvToCliW.Close()
		br := bufio.NewReader(cliToSrvR)
		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srvToCliW.Write(append(b, '\n'))
		}
		for {
			line, err := readLineLimited(br, maxRPCLineBytes)
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()

			switch req.Method {
			case "initialize":
				writeMsg(map[string]any{"id": req.ID, "result": map[string]any{"userAgent": "codex-app-server"}})
			case "initialized":
				// notification, no reply
			case "thread/resume":
				mu.Lock()
				resumeParams = req.Params
				mu.Unlock()
				writeMsg(map[string]any{"id": req.ID, "error": map[string]any{"code": -32000, "message": "thread expired"}})
			case "thread/start":
				mu.Lock()
				startParams = req.Params
				mu.Unlock()
				writeMsg(map[string]any{"id": req.ID, "result": map[string]any{"thread": map[string]any{"id": "thr-new"}}})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tid, err := sess.Start(ctx)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if tid != "thr-new" || sess.NativeSessionID() != "thr-new" {
		t.Fatalf("expected fallback thread thr-new, got %q", tid)
	}

	mu.Lock()
	seq := strings.Join(methods, ",")
	rp := resumeParams
	sp := startParams
	mu.Unlock()

	if seq != "initialize,initialized,thread/resume,thread/start" {
		t.Fatalf("unexpected RPC sequence: %s", seq)
	}
	if rp["threadId"] != "thr-old" || rp["excludeTurns"] != true || rp["cwd"] != "/tmp/repo" {
		t.Fatalf("unexpected thread/resume params: %#v", rp)
	}
	if sp["cwd"] != "/tmp/repo" || sp["model"] != "gpt-5.4" {
		t.Fatalf("unexpected thread/start params: %#v", sp)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestCodexTurnStartOutputSchemaSteerInterruptAndStreaming(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newCodexSessionWithTransport(LaunchOptions{
		Harness: HarnessCodex,
		Env:     envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
		Model:   "gpt-5.4",
		Effort:  "medium",
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	var (
		mu              sync.Mutex
		turnStartParams map[string]any
		steerParams     map[string]any
		interruptParams map[string]any
	)

	go func() {
		defer srvToCliW.Close()
		br := bufio.NewReader(cliToSrvR)
		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srvToCliW.Write(append(b, '\n'))
		}
		for {
			line, err := readLineLimited(br, maxRPCLineBytes)
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}

			switch req.Method {
			case "initialize":
				writeMsg(map[string]any{"id": req.ID, "result": map[string]any{}})
			case "thread/start":
				writeMsg(map[string]any{"id": req.ID, "result": map[string]any{"thread": map[string]any{"id": "thr-1"}}})
			case "turn/start":
				mu.Lock()
				turnStartParams = req.Params
				mu.Unlock()
				writeMsg(map[string]any{"id": req.ID, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})

				// Stream full lifecycle notifications.
				writeMsg(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "thr-1", "turn": map[string]any{"id": "turn-1"}}})
				writeMsg(map[string]any{"method": "item/reasoning/summaryTextDelta", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "itemId": "r-1", "delta": "checking diff"}})
				writeMsg(map[string]any{"method": "item/started", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "item": map[string]any{"id": "cmd-1", "type": "commandExecution", "command": "go test ./..."}}})
				writeMsg(map[string]any{"method": "item/commandExecution/outputDelta", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "itemId": "cmd-1", "delta": "ok\n"}})
				writeMsg(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "item": map[string]any{"id": "cmd-1", "type": "commandExecution", "status": "completed", "aggregatedOutput": "ok\n"}}})
				writeMsg(map[string]any{"method": "turn/plan/updated", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "plan": []any{map[string]any{"step": "Audit RPC", "status": "completed"}}}})
				writeMsg(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "itemId": "msg-1", "delta": "Hello "}})
				// Completed snapshot for already-streamed msg-1 must NOT duplicate text.
				writeMsg(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "item": map[string]any{"id": "msg-1", "type": "agentMessage", "text": "Hello "}}})
				// Completed snapshot for msg-2 WITHOUT deltas MUST emit its text.
				writeMsg(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "item": map[string]any{"id": "msg-2", "type": "agentMessage", "text": "World"}}})
				// Healthy rate-limit snapshot (42%) must NOT emit EventRateLimit.
				writeMsg(map[string]any{"method": "account/rateLimits/updated", "params": map[string]any{"rateLimits": map[string]any{"limitId": "codex", "primary": map[string]any{"usedPercent": 42}}}})
				writeMsg(map[string]any{"method": "thread/tokenUsage/updated", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "tokenUsage": map[string]any{"last": map[string]any{"inputTokens": 300, "outputTokens": 50}}}})
			case "turn/steer":
				mu.Lock()
				steerParams = req.Params
				mu.Unlock()
				writeMsg(map[string]any{"id": req.ID, "result": map[string]any{}})
			case "turn/interrupt":
				mu.Lock()
				interruptParams = req.Params
				mu.Unlock()
				writeMsg(map[string]any{"id": req.ID, "result": map[string]any{}})
				writeMsg(map[string]any{
					"method": "turn/completed",
					"params": map[string]any{
						"threadId": "thr-1",
						"turn": map[string]any{
							"id":     "turn-1",
							"status": "interrupted",
						},
					},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)

	schema := json.RawMessage(`{"type":"object","properties":{"verdict":{"type":"string"}}}`)
	turnID, err := sess.SendPrompt(ctx, PromptOptions{
		Text:         "Audit PR",
		OutputSchema: schema,
	})
	if err != nil || turnID != "turn-1" {
		t.Fatalf("SendPrompt failed: (%q, %v)", turnID, err)
	}

	var (
		gotText     string
		gotThinking string
		gotPlan     string
		gotInTok    int64
		gotOutTok   int64
		sawToolDone bool
	)
	for {
		select {
		case ev := <-sess.Events():
			switch ev.Kind {
			case EventTextDelta:
				gotText += ev.Text
			case EventThinkingDelta:
				gotThinking += ev.Text
			case EventPlanUpdate:
				gotPlan = ev.Text
			case EventToolDone:
				sawToolDone = ev.ToolID == "cmd-1" && ev.ToolOutput == "ok\n"
			case EventRateLimit:
				t.Fatalf("unexpected EventRateLimit for healthy 42%% snapshot: %+v", ev)
			case EventUsage:
				gotInTok = ev.InputTokens
				gotOutTok = ev.OutputTokens
				goto StreamedAll
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for Codex stream events")
		}
	}
StreamedAll:

	if gotText != "Hello World" {
		t.Fatalf("expected deduplicated+fallback text %q, got %q", "Hello World", gotText)
	}
	if gotThinking != "checking diff" || !sawToolDone || !strings.Contains(gotPlan, "Audit RPC") {
		t.Fatalf("missing expected stream updates: thinking=%q toolDone=%v plan=%q", gotThinking, sawToolDone, gotPlan)
	}
	if gotInTok != 300 || gotOutTok != 50 {
		t.Fatalf("unexpected usage: in=%d out=%d", gotInTok, gotOutTok)
	}

	// Steer active turn.
	if _, err := sess.SendPrompt(ctx, PromptOptions{Text: "Also check locking", Steer: true}); err != nil {
		t.Fatalf("Steer failed: %v", err)
	}
	// Interrupt active turn.
	if err := sess.CancelTurn(ctx); err != nil {
		t.Fatalf("CancelTurn failed: %v", err)
	}
	doneEv := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if doneEv.StopReason != "interrupted" {
		t.Fatalf("expected interrupted stop reason, got %+v", doneEv)
	}

	mu.Lock()
	defer mu.Unlock()
	if turnStartParams["outputSchema"] == nil || turnStartParams["effort"] != "medium" || turnStartParams["model"] != "gpt-5.4" {
		t.Fatalf("unexpected turn/start params: %#v", turnStartParams)
	}
	if steerParams["expectedTurnId"] != "turn-1" || steerParams["threadId"] != "thr-1" {
		t.Fatalf("unexpected turn/steer params: %#v", steerParams)
	}
	if interruptParams["turnId"] != "turn-1" || interruptParams["threadId"] != "thr-1" {
		t.Fatalf("unexpected turn/interrupt params: %#v", interruptParams)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestCodexReadOnlyAutoDeclinesAndLaunchArgs(t *testing.T) {
	t.Parallel()

	args := codexLaunchArgs(LaunchOptions{ReadOnly: true})
	joined := strings.Join(args, " ")
	for _, want := range []string{"app-server", "--listen stdio://", "thread_unload_delay_secs=0", "project_doc_max_bytes=4194304", `sandbox_mode="read-only"`, `approval_policy="never"`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in codex read-only launch args: %v", want, args)
		}
	}

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newCodexSessionWithTransport(LaunchOptions{
		Harness:  HarnessCodex,
		Env:      envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
		ReadOnly: true,
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	var (
		mu          sync.Mutex
		startParams map[string]any
		replies     = map[string]map[string]any{}
	)
	replyCh := make(chan string, 4)

	go func() {
		defer srvToCliW.Close()
		br := bufio.NewReader(cliToSrvR)
		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srvToCliW.Write(append(b, '\n'))
		}
		for {
			line, err := readLineLimited(br, maxRPCLineBytes)
			if err != nil {
				return
			}
			var raw map[string]json.RawMessage
			if json.Unmarshal(line, &raw) != nil {
				continue
			}
			if methodRaw, hasMethod := raw["method"]; hasMethod {
				var method string
				_ = json.Unmarshal(methodRaw, &method)
				switch method {
				case "initialize":
					writeMsg(map[string]any{"id": raw["id"], "result": map[string]any{}})
				case "thread/start":
					var p map[string]any
					_ = json.Unmarshal(raw["params"], &p)
					mu.Lock()
					startParams = p
					mu.Unlock()
					writeMsg(map[string]any{"id": raw["id"], "result": map[string]any{"thread": map[string]any{"id": "thr-ro"}}})
				}
			} else if idRaw, hasID := raw["id"]; hasID {
				var full map[string]any
				_ = json.Unmarshal(line, &full)
				key := canonicalReqID(idRaw)
				mu.Lock()
				replies[key] = full
				mu.Unlock()
				replyCh <- key
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)

	mu.Lock()
	if startParams["sandbox"] != "read-only" || startParams["approvalPolicy"] != "never" {
		mu.Unlock()
		t.Fatalf("expected read-only thread/start params, got %#v", startParams)
	}
	mu.Unlock()

	// Send command, fileChange, and permissions approvals — all must auto-decline cleanly in ReadOnly mode.
	_, _ = srvToCliW.Write([]byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"rm -rf tmp"}}` + "\n"))
	_, _ = srvToCliW.Write([]byte(`{"id":2,"method":"item/fileChange/requestApproval","params":{"reason":"edit main.go"}}` + "\n"))
	_, _ = srvToCliW.Write([]byte(`{"id":3,"method":"item/permissions/requestApproval","params":{"permissions":{"network":{"allowedHosts":["example.com"]}}}}` + "\n"))

	for i := 0; i < 3; i++ {
		select {
		case <-replyCh:
		case <-ctx.Done():
			t.Fatal("timed out waiting for ReadOnly auto-decline replies")
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if replies["1"]["result"].(map[string]any)["decision"] != "decline" {
		t.Fatalf("expected command decline, got %#v", replies["1"])
	}
	if replies["2"]["result"].(map[string]any)["decision"] != "decline" {
		t.Fatalf("expected fileChange decline, got %#v", replies["2"])
	}
	perms := replies["3"]["result"].(map[string]any)["permissions"].(map[string]any)
	if len(perms) != 0 {
		t.Fatalf("expected empty permissions grant in ReadOnly mode, got %#v", replies["3"])
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestCodexInteractiveApprovalAndUserInput(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newCodexSessionWithTransport(LaunchOptions{
		Harness: HarnessCodex,
		Env:     envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	var (
		mu      sync.Mutex
		replies = map[string]map[string]any{}
	)
	replyCh := make(chan string, 4)

	go func() {
		defer srvToCliW.Close()
		br := bufio.NewReader(cliToSrvR)
		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srvToCliW.Write(append(b, '\n'))
		}
		for {
			line, err := readLineLimited(br, maxRPCLineBytes)
			if err != nil {
				return
			}
			var raw map[string]json.RawMessage
			if json.Unmarshal(line, &raw) != nil {
				continue
			}
			if methodRaw, hasMethod := raw["method"]; hasMethod {
				var method string
				_ = json.Unmarshal(methodRaw, &method)
				switch method {
				case "initialize":
					writeMsg(map[string]any{"id": raw["id"], "result": map[string]any{}})
				case "thread/start":
					writeMsg(map[string]any{"id": raw["id"], "result": map[string]any{"thread": map[string]any{"id": "thr-int"}}})
				}
			} else if idRaw, hasID := raw["id"]; hasID {
				var full map[string]any
				_ = json.Unmarshal(line, &full)
				key := canonicalReqID(idRaw)
				mu.Lock()
				replies[key] = full
				mu.Unlock()
				replyCh <- key
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)

	// 1. Interactive command approval with structured availableDecisions round-trip.
	_, _ = srvToCliW.Write([]byte(`{"id":"appr-1","method":"item/commandExecution/requestApproval","params":{"command":"git status","availableDecisions":["accept",{"acceptWithExecpolicyAmendment":{"execpolicyAmendment":["git","status"]}},"decline"]}}` + "\n"))
	apprEv := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if apprEv.Interaction == nil || apprEv.Interaction.Kind != InteractionApproval || len(apprEv.Interaction.Options) != 3 {
		t.Fatalf("unexpected approval interaction: %+v", apprEv.Interaction)
	}
	if err := sess.ReplyInteraction(ctx, apprEv.Interaction.ID, InteractionReply{OptionID: "acceptWithExecpolicyAmendment"}); err != nil {
		t.Fatalf("ReplyInteraction(approval) failed: %v", err)
	}
	select {
	case <-replyCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for approval reply")
	}
	mu.Lock()
	apprDecision := replies["appr-1"]["result"].(map[string]any)["decision"].(map[string]any)
	mu.Unlock()
	if _, ok := apprDecision["acceptWithExecpolicyAmendment"]; !ok {
		t.Fatalf("expected structured decision round-trip, got %#v", apprDecision)
	}

	// 2. item/tool/requestUserInput question.
	_, _ = srvToCliW.Write([]byte(`{"id":9,"method":"item/tool/requestUserInput","params":{"threadId":"thr-int","turnId":"t-1","itemId":"i-1","questions":[{"id":"q1","header":"Target","question":"Which branch?","options":[{"label":"main","description":"Release branch"},{"label":"dev","description":"Development branch"}]}]}}` + "\n"))
	qEv := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if qEv.Interaction == nil || qEv.Interaction.Kind != InteractionQuestion || qEv.Interaction.ID != "9" || len(qEv.Interaction.Options) != 2 {
		t.Fatalf("unexpected user input interaction: %+v", qEv.Interaction)
	}
	if err := sess.ReplyInteraction(ctx, qEv.Interaction.ID, InteractionReply{OptionID: "dev"}); err != nil {
		t.Fatalf("ReplyInteraction(question) failed: %v", err)
	}
	select {
	case <-replyCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for user input reply")
	}
	mu.Lock()
	ansMap := replies["9"]["result"].(map[string]any)["answers"].(map[string]any)
	q1Ans := ansMap["q1"].(map[string]any)["answers"].([]any)
	mu.Unlock()
	if len(q1Ans) != 1 || q1Ans[0] != "dev" {
		t.Fatalf("unexpected user input answer: %#v", replies["9"])
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func startMockCodexSession(t *testing.T, threadID string) (*codexSession, *io.PipeWriter, *io.PipeReader, chan map[string]any) {
	t.Helper()
	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newCodexSessionWithTransport(LaunchOptions{
		Harness: HarnessCodex,
		Env:     envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
	}, srvToCliR, cliToSrvW)

	clientReplies := make(chan map[string]any, 8)
	go func() {
		br := bufio.NewReader(cliToSrvR)
		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srvToCliW.Write(append(b, '\n'))
		}
		for {
			line, err := readLineLimited(br, maxRPCLineBytes)
			if err != nil {
				return
			}
			var raw map[string]json.RawMessage
			if json.Unmarshal(line, &raw) != nil {
				continue
			}
			if methodRaw, hasMethod := raw["method"]; hasMethod {
				var method string
				_ = json.Unmarshal(methodRaw, &method)
				switch method {
				case "initialize":
					writeMsg(map[string]any{"id": raw["id"], "result": map[string]any{}})
				case "thread/start":
					writeMsg(map[string]any{"id": raw["id"], "result": map[string]any{"thread": map[string]any{"id": threadID}}})
				case "turn/start":
					writeMsg(map[string]any{"id": raw["id"], "result": map[string]any{"turn": map[string]any{"id": "turn-active"}}})
				}
			} else if raw["id"] != nil {
				var parsed map[string]any
				_ = json.Unmarshal(line, &parsed)
				clientReplies <- parsed
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)
	return sess, srvToCliW, cliToSrvR, clientReplies
}

func TestCodexTurnCompletedInterruptedAndFailed(t *testing.T) {
	t.Parallel()

	sess, srvToCliW, cliToSrvR, _ := startMockCodexSession(t, "thr-status")
	defer func() {
		_ = sess.Close()
		_ = srvToCliW.Close()
		_ = cliToSrvR.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Official Codex v2 PascalCase "Interrupted" status.
	_, _ = srvToCliW.Write([]byte(`{"method":"turn/completed","params":{"threadId":"thr-status","turn":{"id":"t-int","status":"Interrupted"}}}` + "\n"))
	evInt := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if evInt.StopReason != "interrupted" || evInt.ErrorCode != "" || evInt.ErrorMsg != "" {
		t.Fatalf("Interrupted turn/completed = %+v, want StopReason=interrupted with empty error", evInt)
	}

	// 2. Official Codex v2 PascalCase "Failed" with turn.error.message.
	_, _ = srvToCliW.Write([]byte(`{"method":"turn/completed","params":{"threadId":"thr-status","turn":{"id":"t-fail-msg","status":"Failed","error":{"message":"upstream 500 error"}}}}` + "\n"))
	evErr := waitEventKind(t, ctx, sess.Events(), EventError)
	if evErr.ErrorCode != "turn_failed" || evErr.ErrorMsg != "upstream 500 error" {
		t.Fatalf("Failed EventError = %+v", evErr)
	}
	evFail := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if evFail.StopReason != "failed" || evFail.ErrorCode != "turn_failed" || evFail.ErrorMsg != "upstream 500 error" {
		t.Fatalf("Failed EventTurnDone = %+v", evFail)
	}

	// 3. Lowercase "failed" with nil error must still populate ErrorCode and fallback ErrorMsg.
	_, _ = srvToCliW.Write([]byte(`{"method":"turn/completed","params":{"threadId":"thr-status","turn":{"id":"t-fail-nil","status":"failed"}}}` + "\n"))
	evErr2 := waitEventKind(t, ctx, sess.Events(), EventError)
	if evErr2.ErrorCode != "turn_failed" || evErr2.ErrorMsg != "codex turn failed" {
		t.Fatalf("failed(nil error) EventError = %+v", evErr2)
	}
	evFail2 := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if evFail2.StopReason != "failed" || evFail2.ErrorCode != "turn_failed" || evFail2.ErrorMsg != "codex turn failed" {
		t.Fatalf("failed(nil error) EventTurnDone = %+v", evFail2)
	}

	// 4. Non-nil turn.error with status "Completed" must never emit a clean EventTurnDone.
	_, _ = srvToCliW.Write([]byte(`{"method":"turn/completed","params":{"threadId":"thr-status","turn":{"id":"t-err-only","status":"Completed","error":{"message":"sandbox crash"}}}}` + "\n"))
	_ = waitEventKind(t, ctx, sess.Events(), EventError)
	evErrOnly := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if evErrOnly.StopReason != "failed" || evErrOnly.ErrorCode != "turn_failed" || evErrOnly.ErrorMsg != "sandbox crash" {
		t.Fatalf("error-only EventTurnDone = %+v", evErrOnly)
	}
}

func TestCodexRateLimitsNormalVsExhausted(t *testing.T) {
	t.Parallel()

	sess, srvToCliW, cliToSrvR, _ := startMockCodexSession(t, "thr-rl")
	defer func() {
		_ = sess.Close()
		_ = srvToCliW.Close()
		_ = cliToSrvR.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Healthy telemetry snapshots must NOT emit EventRateLimit.
	_, _ = srvToCliW.Write([]byte(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"used_percent":10}}}}` + "\n"))
	_, _ = srvToCliW.Write([]byte(`{"method":"account/rateLimits/updated","params":{"used_percent":10,"remaining":90,"limit":100,"status":"ok"}}` + "\n"))
	_, _ = srvToCliW.Write([]byte(`{"method":"item/agentMessage/delta","params":{"threadId":"thr-rl","turnId":"t-1","itemId":"m-1","delta":"sentinel"}}` + "\n"))

	for {
		select {
		case ev := <-sess.Events():
			if ev.Kind == EventRateLimit {
				t.Fatalf("healthy rateLimits snapshot unexpectedly emitted EventRateLimit: %+v", ev)
			}
			if ev.Kind == EventTextDelta && ev.Text == "sentinel" {
				goto HealthyVerified
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for sentinel event")
		}
	}
HealthyVerified:

	// Exhausted via used_percent: 100 MUST emit EventRateLimit{ErrorCode: "rate_limited"}.
	_, _ = srvToCliW.Write([]byte(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"used_percent":100}}}}` + "\n"))
	rl1 := waitEventKind(t, ctx, sess.Events(), EventRateLimit)
	if rl1.ErrorCode != "rate_limited" || !strings.Contains(rl1.Text, "100%") || rl1.ErrorMsg == "" {
		t.Fatalf("used_percent=100 EventRateLimit = %+v", rl1)
	}

	// Exhausted via limited: true MUST emit EventRateLimit{ErrorCode: "rate_limited"}.
	_, _ = srvToCliW.Write([]byte(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","limited":true}}}` + "\n"))
	rl2 := waitEventKind(t, ctx, sess.Events(), EventRateLimit)
	if rl2.ErrorCode != "rate_limited" || rl2.ErrorMsg == "" {
		t.Fatalf("limited=true EventRateLimit = %+v", rl2)
	}

	// Exhausted via remaining: 0 with limit > 0 MUST emit EventRateLimit{ErrorCode: "rate_limited"}.
	_, _ = srvToCliW.Write([]byte(`{"method":"account/rateLimits/updated","params":{"remaining":0,"limit":50}}` + "\n"))
	rl3 := waitEventKind(t, ctx, sess.Events(), EventRateLimit)
	if rl3.ErrorCode != "rate_limited" || rl3.ErrorMsg == "" {
		t.Fatalf("remaining=0/50 EventRateLimit = %+v", rl3)
	}
}

func TestCodexUnexpectedPipeCloseMidTurn(t *testing.T) {
	t.Parallel()

	sess, srvToCliW, cliToSrvR, _ := startMockCodexSession(t, "thr-crash")
	defer func() {
		_ = sess.Close()
		_ = cliToSrvR.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	turnID, err := sess.SendPrompt(ctx, PromptOptions{Text: "Run check"})
	if err != nil || turnID != "turn-active" {
		t.Fatalf("SendPrompt failed: (%q, %v)", turnID, err)
	}

	// Also open a pending interaction so we verify disconnect unblocks it cleanly.
	_, _ = srvToCliW.Write([]byte(`{"id":"req-hang","method":"item/tool/requestUserInput","params":{"questions":[{"id":"q1","question":"Pick one"}]}}` + "\n"))
	intEv := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if intEv.Interaction == nil || intEv.Interaction.ID != "req-hang" {
		t.Fatalf("unexpected interaction: %+v", intEv)
	}

	// Simulate unexpected subprocess crash (EOF on stdout without calling sess.Close()).
	_ = srvToCliW.Close()

	errEv := waitEventKind(t, ctx, sess.Events(), EventError)
	if errEv.ErrorCode != "process_exited" || errEv.ErrorMsg == "" {
		t.Fatalf("expected process_exited EventError, got %+v", errEv)
	}
	doneEv := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if doneEv.TurnID != "turn-active" || doneEv.ErrorCode != "process_exited" || doneEv.StopReason != "error" || doneEv.ErrorMsg == "" {
		t.Fatalf("expected terminal process_exited EventTurnDone, got %+v", doneEv)
	}

	// Pending interaction must have been cleared on disconnect.
	if rerr := sess.ReplyInteraction(ctx, "req-hang", InteractionReply{Text: "late"}); !errors.Is(rerr, ErrConnClosed) {
		t.Fatalf("expected ErrConnClosed after disconnect, got %v", rerr)
	}
}

func TestCodexMultiQuestionUserInputDistinctAnswers(t *testing.T) {
	t.Parallel()

	sess, srvToCliW, cliToSrvR, clientReplies := startMockCodexSession(t, "thr-multi")
	defer func() {
		_ = sess.Close()
		_ = srvToCliW.Close()
		_ = cliToSrvR.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. 3-question requestUserInput with distinct per-question answers.
	_, _ = srvToCliW.Write([]byte(`{"id":"mq-1","method":"item/tool/requestUserInput","params":{"questions":[{"id":"branch","header":"Branch","question":"Which branch?","options":[{"label":"main","description":"Release"},{"label":"dev","description":"Dev"}]},{"id":"region","header":"Region","question":"Which region?","isOther":true,"options":[{"label":"us-east"},{"label":"eu-west"}]},{"id":"note","header":"Notes","question":"Release notes?"}]}}` + "\n"))
	qEv := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if qEv.Interaction == nil || len(qEv.Interaction.Questions) != 3 {
		t.Fatalf("expected 3 questions, got %+v", qEv.Interaction)
	}
	qs := qEv.Interaction.Questions
	if qs[0].ID != "branch" || qs[0].Header != "Branch" || len(qs[0].Options) != 2 || qs[0].AllowFreeText {
		t.Fatalf("unexpected Q0: %+v", qs[0])
	}
	if qs[1].ID != "region" || !qs[1].AllowFreeText || len(qs[1].Options) != 2 {
		t.Fatalf("unexpected Q1: %+v", qs[1])
	}
	if qs[2].ID != "note" || !qs[2].AllowFreeText || len(qs[2].Options) != 0 {
		t.Fatalf("unexpected Q2: %+v", qs[2])
	}
	if len(qEv.Interaction.Options) != 2 {
		t.Fatalf("expected top-level Options preserved from Q0, got %+v", qEv.Interaction.Options)
	}

	reply := InteractionReply{
		RequestID: qEv.Interaction.ID,
		Answers: map[string]InteractionAnswer{
			"branch": {OptionID: "dev"},
			"region": {Text: "ap-northeast-1"},
			"note":   {Text: "hotfix release"},
		},
	}
	if err := sess.ReplyInteraction(ctx, qEv.Interaction.ID, reply); err != nil {
		t.Fatalf("ReplyInteraction failed: %v", err)
	}

	var rawReply map[string]any
	select {
	case rawReply = <-clientReplies:
	case <-ctx.Done():
		t.Fatal("timed out waiting for multi-question reply")
	}
	ansMap := rawReply["result"].(map[string]any)["answers"].(map[string]any)
	gotBranch := ansMap["branch"].(map[string]any)["answers"].([]any)
	gotRegion := ansMap["region"].(map[string]any)["answers"].([]any)
	gotNote := ansMap["note"].(map[string]any)["answers"].([]any)
	if len(gotBranch) != 1 || gotBranch[0] != "dev" {
		t.Fatalf("branch answer = %#v, want [dev]", gotBranch)
	}
	if len(gotRegion) != 1 || gotRegion[0] != "user_note: ap-northeast-1" {
		t.Fatalf("region answer = %#v, want [user_note: ap-northeast-1]", gotRegion)
	}
	if len(gotNote) != 1 || gotNote[0] != "hotfix release" {
		t.Fatalf("note answer = %#v, want [hotfix release]", gotNote)
	}

	// 2. Partial multi-question reply must NEVER clone Q0's answer onto Q1.
	_, _ = srvToCliW.Write([]byte(`{"id":"mq-2","method":"item/tool/requestUserInput","params":{"questions":[{"id":"q0","question":"First?","options":[{"label":"yes"}]},{"id":"q1","question":"Second?","options":[{"label":"no"}]}]}}` + "\n"))
	qEv2 := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if err := sess.ReplyInteraction(ctx, qEv2.Interaction.ID, InteractionReply{
		Answers: map[string]InteractionAnswer{
			"q0": {OptionID: "yes"},
		},
	}); err != nil {
		t.Fatalf("ReplyInteraction(mq-2) failed: %v", err)
	}
	select {
	case rawReply = <-clientReplies:
	case <-ctx.Done():
		t.Fatal("timed out waiting for mq-2 reply")
	}
	ansMap2 := rawReply["result"].(map[string]any)["answers"].(map[string]any)
	if gotQ0 := ansMap2["q0"].(map[string]any)["answers"].([]any); len(gotQ0) != 1 || gotQ0[0] != "yes" {
		t.Fatalf("q0 answer = %#v, want [yes]", gotQ0)
	}
	if gotQ1 := ansMap2["q1"].(map[string]any)["answers"].([]any); len(gotQ1) != 0 {
		t.Fatalf("q1 answer must be empty (not cloned from q0), got %#v", gotQ1)
	}
}
