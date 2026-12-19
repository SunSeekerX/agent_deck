package agentrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

func TestAGYHandshakePromptStreamAndTools(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newAGYSessionWithTransport(LaunchOptions{
		Harness:      HarnessAGY,
		Env:          envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
		WorkDir:      "/tmp/project",
		Mode:         "auto",
		Model:        "gemini-2.5-pro",
		Effort:       "high",
		SystemPrompt: "Follow strict review checklist.",
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	var (
		mu             sync.Mutex
		seenMethods    []string
		promptPayloads []map[string]any
		modePayload    map[string]any
		configPayloads []map[string]any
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
			seenMethods = append(seenMethods, req.Method)
			mu.Unlock()

			switch req.Method {
			case "initialize":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "agy-sess-1"}})
			case "session/set_mode":
				mu.Lock()
				modePayload = req.Params
				mu.Unlock()
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			case "session/set_config_option":
				mu.Lock()
				configPayloads = append(configPayloads, req.Params)
				mu.Unlock()
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			case "session/prompt":
				mu.Lock()
				promptPayloads = append(promptPayloads, req.Params)
				count := len(promptPayloads)
				mu.Unlock()

				if count == 1 {
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "agy-sess-1",
							"update": map[string]any{
								"sessionUpdate": "agent_thought_chunk",
								"content":       map[string]any{"type": "text", "text": "thinking..."},
							},
						},
					})
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "agy-sess-1",
							"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc-1",
								"title":         "Read main.go",
								"kind":          "read",
								"status":        "in_progress",
								"rawInput":      map[string]any{"path": "main.go"},
							},
						},
					})
					// ACP tool_call_update with array content shape.
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "agy-sess-1",
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-1",
								"status":        "completed",
								"content": []any{
									map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "package main"}},
								},
							},
						},
					})
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "agy-sess-1",
							"update": map[string]any{
								"sessionUpdate": "plan",
								"entries": []any{
									map[string]any{"content": "Verify tests", "status": "in_progress"},
								},
							},
						},
					})
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "agy-sess-1",
							"update": map[string]any{
								"sessionUpdate": "usage_update",
								"used":          4096,
								"size":          128000,
								"outputTokens":  256,
							},
						},
					})
					writeMsg(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "agy-sess-1",
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "Looks good!"},
							},
						},
					})
				}
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sid, err := sess.Start(ctx)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if sid != "agy-sess-1" || sess.NativeSessionID() != "agy-sess-1" {
		t.Fatalf("unexpected session id: %q", sid)
	}

	turn1, err := sess.SendPrompt(ctx, PromptOptions{Text: "Review this"})
	if err != nil || turn1 == "" {
		t.Fatalf("SendPrompt turn1 failed: (%q, %v)", turn1, err)
	}

	var gotKinds []EventKind
	var gotText, gotToolOut string
	var gotInTok, gotOutTok int64
	for {
		select {
		case ev := <-sess.Events():
			gotKinds = append(gotKinds, ev.Kind)
			switch ev.Kind {
			case EventTextDelta:
				gotText += ev.Text
			case EventToolDone:
				gotToolOut = ev.ToolOutput
			case EventUsage:
				gotInTok = ev.InputTokens
				gotOutTok = ev.OutputTokens
			case EventTurnDone:
				goto Turn1Done
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for turn1 events, saw %v", gotKinds)
		}
	}
Turn1Done:
	if gotText != "Looks good!" {
		t.Fatalf("text mismatch: got %q", gotText)
	}
	if gotToolOut != "package main" {
		t.Fatalf("tool output mismatch: got %q", gotToolOut)
	}
	if gotInTok != 4096 || gotOutTok != 256 {
		t.Fatalf("usage mismatch: got (%d, %d)", gotInTok, gotOutTok)
	}

	// Second turn should NOT re-prepend SystemPrompt.
	if _, err := sess.SendPrompt(ctx, PromptOptions{Text: "Follow up"}); err != nil {
		t.Fatalf("SendPrompt turn2 failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventTurnDone)

	mu.Lock()
	defer mu.Unlock()
	if gotSeq := strings.Join(seenMethods, ","); gotSeq != "initialize,session/new,session/set_mode,session/set_config_option,session/set_config_option,session/prompt,session/prompt" {
		t.Fatalf("unexpected AGY method sequence: %s", gotSeq)
	}
	if modePayload["modeId"] != "accept-edits" {
		t.Fatalf("expected auto->accept-edits modeId, got %#v", modePayload)
	}
	if len(configPayloads) != 2 {
		t.Fatalf("expected 2 config options (model + thought_level), got %#v", configPayloads)
	}
	if len(promptPayloads) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(promptPayloads))
	}
	blocks1, _ := promptPayloads[0]["prompt"].([]any)
	blocks2, _ := promptPayloads[1]["prompt"].([]any)
	if len(blocks1) != 2 {
		t.Fatalf("expected first prompt to prepend SystemPrompt (2 blocks), got %#v", blocks1)
	}
	if len(blocks2) != 1 {
		t.Fatalf("expected second prompt to have 1 block, got %#v", blocks2)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestAGYResumeFallbackToLoad(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newAGYSessionWithTransport(LaunchOptions{
		Harness:         HarnessAGY,
		Env:             envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
		WorkDir:         "/tmp/project",
		ResumeSessionID: "conv-existing",
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	var methods []string
	var mu sync.Mutex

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
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()
			switch req.Method {
			case "initialize":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/resume":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "not supported"}})
			case "session/load":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "conv-existing"}})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sid, err := sess.Start(ctx)
	if err != nil {
		t.Fatalf("Start with resume->load fallback failed: %v", err)
	}
	if sid != "conv-existing" {
		t.Fatalf("got sid %q, want conv-existing", sid)
	}
	mu.Lock()
	got := strings.Join(methods, ",")
	mu.Unlock()
	if got != "initialize,session/resume,session/load" {
		t.Fatalf("unexpected method sequence: %s", got)
	}
	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestAGYPermissionAutoAndQuestionAndElicitation(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newAGYSessionWithTransport(LaunchOptions{
		Harness: HarnessAGY,
		Env:     envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
		Mode:    "auto",
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	var (
		mu      sync.Mutex
		replies = map[string]map[string]any{}
	)
	replyReady := make(chan string, 4)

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
				id := raw["id"]
				switch method {
				case "initialize":
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "agy-q"}})
				case "session/set_mode":
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
				}
			} else if idRaw, hasID := raw["id"]; hasID {
				var parsed map[string]any
				_ = json.Unmarshal(line, &parsed)
				key := canonicalReqID(idRaw)
				mu.Lock()
				replies[key] = parsed
				mu.Unlock()
				replyReady <- key
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)

	// 1. In auto mode, a regular tool permission auto-approves allow_once without emitting InteractionRequest.
	_, _ = srvToCliW.Write([]byte(`{"jsonrpc":"2.0","id":"perm-auto","method":"session/request_permission","params":{"sessionId":"agy-q","toolCall":{"toolCallId":"tool_1","title":"Run go test","kind":"execute"},"options":[{"optionId":"allow_1","name":"Allow once","kind":"allow_once"},{"optionId":"deny_1","name":"Reject","kind":"reject_once"}]}}` + "\n"))
	select {
	case key := <-replyReady:
		if key != "perm-auto" {
			t.Fatalf("unexpected reply key %q", key)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for auto permission reply")
	}
	mu.Lock()
	autoResp := replies["perm-auto"]
	mu.Unlock()
	resMap, _ := autoResp["result"].(map[string]any)
	outcome, _ := resMap["outcome"].(map[string]any)
	if outcome["outcome"] != "selected" || outcome["optionId"] != "allow_1" {
		t.Fatalf("expected auto allow_1 selection, got %#v", autoResp)
	}

	// 2. Even in auto mode, toolCallId prefix "interaction_" is a Question and must prompt via EventInteractionRequest.
	_, _ = srvToCliW.Write([]byte(`{"jsonrpc":"2.0","id":"perm-q","method":"session/request_permission","params":{"sessionId":"agy-q","toolCall":{"toolCallId":"interaction_99","title":"Deploy target?","rawInput":{"question":"Pick staging or prod"}},"options":[{"optionId":"staging","name":"Staging","kind":"choice"},{"optionId":"prod","name":"Production","kind":"choice"}]}}` + "\n"))
	qEv := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if qEv.Interaction == nil || qEv.Interaction.Kind != InteractionQuestion || qEv.Interaction.ID != "perm-q" {
		t.Fatalf("expected InteractionQuestion for interaction_ prefix, got %+v", qEv.Interaction)
	}
	if err := sess.ReplyInteraction(ctx, qEv.Interaction.ID, InteractionReply{OptionID: "staging"}); err != nil {
		t.Fatalf("ReplyInteraction failed: %v", err)
	}
	select {
	case key := <-replyReady:
		if key != "perm-q" {
			t.Fatalf("unexpected reply key %q", key)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for question reply")
	}
	mu.Lock()
	qResp := replies["perm-q"]
	mu.Unlock()
	qOutcome := qResp["result"].(map[string]any)["outcome"].(map[string]any)
	if qOutcome["optionId"] != "staging" {
		t.Fatalf("expected staging optionId, got %#v", qResp)
	}

	// 3. elicitation/create form request.
	_, _ = srvToCliW.Write([]byte(`{"jsonrpc":"2.0","id":"elicit-1","method":"elicitation/create","params":{"mode":"form","message":"Select strategy","requestedSchema":{"type":"object","properties":{"strategy":{"type":"string","oneOf":[{"const":"fast","title":"Fast"},{"const":"thorough","title":"Thorough"}]}},"required":["strategy"]}}}` + "\n"))
	eEv := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if eEv.Interaction == nil || eEv.Interaction.Kind != InteractionQuestion || len(eEv.Interaction.Options) != 2 {
		t.Fatalf("unexpected elicitation interaction: %+v", eEv.Interaction)
	}
	if err := sess.ReplyInteraction(ctx, eEv.Interaction.ID, InteractionReply{OptionID: "thorough", Approved: true}); err != nil {
		t.Fatalf("ReplyInteraction(elicit) failed: %v", err)
	}
	select {
	case key := <-replyReady:
		if key != "elicit-1" {
			t.Fatalf("unexpected reply key %q", key)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for elicitation reply")
	}
	mu.Lock()
	eResp := replies["elicit-1"]
	mu.Unlock()
	eRes := eResp["result"].(map[string]any)
	if eRes["action"] != "accept" || eRes["content"].(map[string]any)["strategy"] != "thorough" {
		t.Fatalf("unexpected elicitation response: %#v", eResp)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestAGYConcurrentSteerCancelAndTrajectory429(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	env := envscan.Environment{ID: "linux", Kind: envscan.KindLinux, HomeDir: home}
	logPath := filepath.Join(home, ".gemini", "antigravity-acp", "brain", "agy-429", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	transcript := strings.Join([]string{
		`{"type":"PLANNER_RESPONSE","source":"MODEL","content":"Prior healthy reply."}`,
		`{"type":"ERROR_MESSAGE","source":"SYSTEM","error":"HTTP 429 RESOURCE_EXHAUSTED: compaction locked"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(transcript), 0644); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	diag, err := DiagnoseAGYTrajectory(env, "agy-429")
	if err != nil {
		t.Fatalf("DiagnoseAGYTrajectory failed: %v", err)
	}
	if !diag.Is429Locked || !diag.QuotaExhausted || diag.LastResponse != "Prior healthy reply." {
		t.Fatalf("unexpected diag: %+v", diag)
	}

	// Verify recovered transcript clears lock flag.
	recovered := transcript + `{"type":"PLANNER_RESPONSE","source":"MODEL","content":"Recovered cleanly."}` + "\n"
	if err := os.WriteFile(logPath, []byte(recovered), 0644); err != nil {
		t.Fatalf("write recovered transcript: %v", err)
	}
	diagRec, err := DiagnoseAGYTrajectory(env, "agy-429")
	if err != nil {
		t.Fatalf("DiagnoseAGYTrajectory recovered failed: %v", err)
	}
	if diagRec.Is429Locked || diagRec.QuotaExhausted || diagRec.LastResponse != "Recovered cleanly." {
		t.Fatalf("expected recovered trajectory to clear 429 lock, got %+v", diagRec)
	}

	// Now restore 429 transcript and verify session/prompt empty output surfaces error + cancel notification.
	if err := os.WriteFile(logPath, []byte(transcript), 0644); err != nil {
		t.Fatalf("restore transcript: %v", err)
	}

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()
	sess := newAGYSessionWithTransport(LaunchOptions{
		Harness: HarnessAGY,
		Env:     env,
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	cancelSeen := make(chan struct{}, 1)
	releaseFirstPrompt := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() {
		defer srvToCliW.Close()
		br := bufio.NewReader(cliToSrvR)
		var writeMu sync.Mutex
		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			writeMu.Lock()
			_, _ = srvToCliW.Write(append(b, '\n'))
			writeMu.Unlock()
		}
		promptCount := 0
		for {
			line, err := readLineLimited(br, maxRPCLineBytes)
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "agy-429"}})
			case "session/cancel":
				select {
				case cancelSeen <- struct{}{}:
				default:
				}
			case "session/prompt":
				promptCount++
				idCopy := append(json.RawMessage(nil), req.ID...)
				if promptCount == 1 {
					go func() {
						select {
						case <-releaseFirstPrompt:
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": idCopy, "result": map[string]any{"stopReason": "end_turn"}})
						case <-ctx.Done():
						}
					}()
				} else {
					// Concurrent steer prompt returns immediately while turn 1 is still active.
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": idCopy, "result": map[string]any{"stopReason": "end_turn"}})
				}
			}
		}
	}()

	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)

	turnID, err := sess.SendPrompt(ctx, PromptOptions{Text: "Run long turn"})
	if err != nil {
		t.Fatalf("SendPrompt failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventTurnStarted)

	steerID, err := sess.SendPrompt(ctx, PromptOptions{Text: "Focus on auth", Steer: true})
	if err != nil || steerID != turnID {
		t.Fatalf("Steer SendPrompt expected same turnID %q, got (%q, %v)", turnID, steerID, err)
	}

	if err := sess.CancelTurn(ctx); err != nil {
		t.Fatalf("CancelTurn failed: %v", err)
	}
	select {
	case <-cancelSeen:
	case <-ctx.Done():
		t.Fatal("timed out waiting for session/cancel notification")
	}

	close(releaseFirstPrompt)
	doneEv := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if doneEv.ErrorCode != "quota_exhausted" && doneEv.ErrorCode != "compaction_429" {
		t.Fatalf("expected trajectory 429/quota error surfaced on empty turn, got %+v", doneEv)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func waitEventKind(t *testing.T, ctx context.Context, ch <-chan Event, want EventKind) Event {
	t.Helper()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("event channel closed while waiting for %s", want)
			}
			if ev.Kind == want {
				return ev
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for event kind %s", want)
		}
	}
}

func TestAGYPromptErrorEmitsNonCleanTurnDone(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newAGYSessionWithTransport(LaunchOptions{
		Harness: HarnessAGY,
		Env:     envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	go func() {
		defer srvToCliW.Close()
		br := bufio.NewReader(cliToSrvR)
		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srvToCliW.Write(append(b, '\n'))
		}
		promptNum := 0
		for {
			line, err := readLineLimited(br, maxRPCLineBytes)
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "agy-err"}})
			case "session/prompt":
				promptNum++
				switch promptNum {
				case 1:
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "model backend crashed"}})
				case 2:
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "HTTP 429 Too Many Requests"}})
				case 3:
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32800, "message": "request cancelled"}})
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)

	// 1. Normal RPC prompt error must set ErrorCode="prompt_failed", non-empty ErrorMsg, StopReason="error".
	if _, err := sess.SendPrompt(ctx, PromptOptions{Text: "trigger failure"}); err != nil {
		t.Fatalf("SendPrompt 1 failed: %v", err)
	}
	errEv1 := waitEventKind(t, ctx, sess.Events(), EventError)
	if errEv1.ErrorCode != "prompt_failed" || !strings.Contains(errEv1.ErrorMsg, "model backend crashed") {
		t.Fatalf("prompt 1 EventError = %+v", errEv1)
	}
	done1 := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if done1.StopReason != "error" || done1.ErrorCode != "prompt_failed" || !strings.Contains(done1.ErrorMsg, "model backend crashed") {
		t.Fatalf("prompt 1 EventTurnDone = %+v", done1)
	}

	// 2. 429 RPC error must set ErrorCode="compaction_429", non-empty ErrorMsg, StopReason="error".
	if _, err := sess.SendPrompt(ctx, PromptOptions{Text: "trigger 429"}); err != nil {
		t.Fatalf("SendPrompt 2 failed: %v", err)
	}
	_ = waitEventKind(t, ctx, sess.Events(), EventError)
	done2 := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if done2.StopReason != "error" || done2.ErrorCode != "compaction_429" || !strings.Contains(done2.ErrorMsg, "429") {
		t.Fatalf("prompt 2 EventTurnDone = %+v", done2)
	}

	// 3. Cancelled RPC error (-32800) must set ErrorCode="cancelled", non-empty ErrorMsg, StopReason="cancelled".
	if _, err := sess.SendPrompt(ctx, PromptOptions{Text: "trigger cancel"}); err != nil {
		t.Fatalf("SendPrompt 3 failed: %v", err)
	}
	done3 := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if done3.StopReason != "cancelled" || done3.ErrorCode != "cancelled" || !strings.Contains(done3.ErrorMsg, "cancelled") {
		t.Fatalf("prompt 3 EventTurnDone = %+v", done3)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestAGYUnexpectedPipeCloseMidTurn(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newAGYSessionWithTransport(LaunchOptions{
		Harness: HarnessAGY,
		Env:     envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	promptReceived := make(chan struct{}, 1)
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
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "agy-crash"}})
			case "session/prompt":
				// Hold prompt open and send a pending elicitation before crashing.
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      "elicit-hang",
					"method":  "elicitation/create",
					"params": map[string]any{
						"mode":    "form",
						"message": "Hold open",
						"requestedSchema": map[string]any{
							"properties": map[string]any{"ans": map[string]any{"type": "string"}},
						},
					},
				})
				select {
				case promptReceived <- struct{}{}:
				default:
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := sess.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitEventKind(t, ctx, sess.Events(), EventSessionReady)

	turnID, err := sess.SendPrompt(ctx, PromptOptions{Text: "Long task"})
	if err != nil || turnID == "" {
		t.Fatalf("SendPrompt failed: (%q, %v)", turnID, err)
	}
	select {
	case <-promptReceived:
	case <-ctx.Done():
		t.Fatal("timed out waiting for server to receive session/prompt")
	}
	waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)

	// Simulate unexpected subprocess crash mid-turn.
	_ = srvToCliW.Close()

	errEv := waitEventKind(t, ctx, sess.Events(), EventError)
	if errEv.ErrorCode != "process_exited" || errEv.ErrorMsg == "" {
		t.Fatalf("expected process_exited EventError, got %+v", errEv)
	}
	doneEv := waitEventKind(t, ctx, sess.Events(), EventTurnDone)
	if doneEv.TurnID != turnID || doneEv.ErrorCode != "process_exited" || doneEv.StopReason != "error" || doneEv.ErrorMsg == "" {
		t.Fatalf("expected process_exited EventTurnDone for %q, got %+v", turnID, doneEv)
	}

	if rerr := sess.ReplyInteraction(ctx, "elicit-hang", InteractionReply{Text: "late"}); !errors.Is(rerr, ErrConnClosed) {
		t.Fatalf("expected ErrConnClosed after disconnect, got %v", rerr)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}

func TestAGYMultiQuestionElicitationPreservesAllPropertiesAndDistinctAnswers(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	sess := newAGYSessionWithTransport(LaunchOptions{
		Harness: HarnessAGY,
		Env:     envscan.Environment{ID: "linux", Kind: envscan.KindLinux},
	}, srvToCliR, cliToSrvW)
	defer sess.Close()

	clientReplies := make(chan map[string]any, 4)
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
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": raw["id"], "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					writeMsg(map[string]any{"jsonrpc": "2.0", "id": raw["id"], "result": map[string]any{"sessionId": "agy-multi"}})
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

	// Send multi-property elicitation: required ["zebra", "alpha"], optional ["beta", "aardvark"].
	// Expected question order: zebra, alpha, aardvark, beta.
	elicitFrame := `{"jsonrpc":"2.0","id":"elicit-multi","method":"elicitation/create","params":{"mode":"form","message":"Configure rollout","requestedSchema":{"type":"object","required":["zebra","alpha"],"properties":{"beta":{"type":"string","title":"Release Notes"},"aardvark":{"type":"string","description":"Fallback mode","enum":["skip","retry"]},"alpha":{"type":"array","title":"Enabled Flags","items":{"type":"string","enum":["auth","metrics","cache"]}},"zebra":{"type":"string","title":"Strategy","oneOf":[{"const":"fast","title":"Fast"},{"const":"safe","title":"Safe"}]}}}}}`
	_, _ = srvToCliW.Write([]byte(elicitFrame + "\n"))

	ev := waitEventKind(t, ctx, sess.Events(), EventInteractionRequest)
	if ev.Interaction == nil || len(ev.Interaction.Questions) != 4 {
		t.Fatalf("expected 4 questions in elicitation, got %+v", ev.Interaction)
	}
	qs := ev.Interaction.Questions
	gotOrder := []string{qs[0].ID, qs[1].ID, qs[2].ID, qs[3].ID}
	wantOrder := []string{"zebra", "alpha", "aardvark", "beta"}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("question order = %v, want %v", gotOrder, wantOrder)
		}
	}
	if qs[0].Question != "Strategy" || len(qs[0].Options) != 2 || qs[0].AllowFreeText || len(ev.Interaction.Options) != 2 {
		t.Fatalf("unexpected Q0(zebra): %+v (top options=%+v)", qs[0], ev.Interaction.Options)
	}
	if !qs[1].MultiSelect || len(qs[1].Options) != 3 || qs[1].AllowFreeText {
		t.Fatalf("unexpected Q1(alpha): %+v", qs[1])
	}
	if qs[2].Question != "Fallback mode" || len(qs[2].Options) != 2 || qs[2].AllowFreeText {
		t.Fatalf("unexpected Q2(aardvark): %+v", qs[2])
	}
	if qs[3].Question != "Release Notes" || !qs[3].AllowFreeText || len(qs[3].Options) != 0 {
		t.Fatalf("unexpected Q3(beta): %+v", qs[3])
	}

	// Reply with distinct answers (intentionally omitting optional "aardvark" and leaving Approved=false).
	if err := sess.ReplyInteraction(ctx, ev.Interaction.ID, InteractionReply{
		RequestID: ev.Interaction.ID,
		Answers: map[string]InteractionAnswer{
			"zebra": {OptionID: "safe"},
			"alpha": {OptionIDs: []string{"auth", "cache"}},
			"beta":  {Text: "canary first"},
		},
	}); err != nil {
		t.Fatalf("ReplyInteraction failed: %v", err)
	}

	var rawReply map[string]any
	select {
	case rawReply = <-clientReplies:
	case <-ctx.Done():
		t.Fatal("timed out waiting for elicitation response")
	}
	res := rawReply["result"].(map[string]any)
	if res["action"] != "accept" {
		t.Fatalf("expected action=accept, got %#v", rawReply)
	}
	content := res["content"].(map[string]any)
	if content["zebra"] != "safe" {
		t.Fatalf("content[zebra] = %#v, want safe", content["zebra"])
	}
	alphaVals, _ := content["alpha"].([]any)
	if len(alphaVals) != 2 || alphaVals[0] != "auth" || alphaVals[1] != "cache" {
		t.Fatalf("content[alpha] = %#v, want [auth cache]", content["alpha"])
	}
	if content["beta"] != "canary first" {
		t.Fatalf("content[beta] = %#v, want 'canary first'", content["beta"])
	}
	if _, exists := content["aardvark"]; exists {
		t.Fatalf("omitted property aardvark must not receive duplicated answer: %#v", content)
	}

	_ = sess.Close()
	_ = cliToSrvR.Close()
}
