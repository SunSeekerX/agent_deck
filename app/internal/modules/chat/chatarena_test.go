package chatarena

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
)

func TestRunColumnStream_OpenAISSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-openai-key" {
			t.Errorf("unexpected auth header: %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		chunks := []string{
			`{"choices":[{"delta":{"content":"Hello "}}]}`,
			`{"choices":[{"delta":{"content":"Arena!"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":45}}`,
		}
		for _, ch := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", ch)
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(5 * time.Millisecond)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var deltas []string
	resp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-openai",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolOpenAIChat,
		BaseURL:    srv.URL,
		APIKey:     "test-openai-key",
		Model:      "gpt-4o",
		HTTPClient: srv.Client(),
	}, []ArenaMessage{
		{Role: "system", Content: "Be concise."},
		{Role: "user", Content: "Say hello"},
	}, func(chunk string) {
		deltas = append(deltas, chunk)
	})

	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	if !resp.Done {
		t.Fatalf("expected Done=true")
	}
	if resp.Content != "Hello Arena!" {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
	if len(deltas) != 2 {
		t.Fatalf("expected 2 delta callbacks, got %d", len(deltas))
	}
	if resp.InputTokens != 120 || resp.OutputTokens != 45 {
		t.Fatalf("unexpected usage: in=%d out=%d", resp.InputTokens, resp.OutputTokens)
	}
	if resp.EstCostUSD <= 0 {
		t.Fatalf("expected positive cost estimate for gpt-4o, got %f", resp.EstCostUSD)
	}
	if resp.TotalMs < resp.TTFTMs {
		t.Fatalf("expected TotalMs (%d) >= TTFTMs (%d)", resp.TotalMs, resp.TTFTMs)
	}
}

func TestRunColumnStream_AnthropicSSE(t *testing.T) {
	var seenSystem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "test-ant-key" {
			t.Errorf("unexpected x-api-key: %q", got)
		}
		var body struct {
			System string `json:"system"`
			Stream bool   `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenSystem = body.System

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		events := [][2]string{
			{"message_start", `{"type":"message_start","message":{"usage":{"input_tokens":200,"cache_read_input_tokens":50}}}`},
			{"content_block_delta", `{"type":"content_block_delta","delta":{"type":"text_delta","text":"Claude "}}`},
			{"content_block_delta", `{"type":"content_block_delta","delta":{"type":"text_delta","text":"streams."}}`},
			{"message_delta", `{"type":"message_delta","usage":{"output_tokens":80}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}
		for _, ev := range events {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev[0], ev[1])
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	resp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-claude",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolAnthropicMessages,
		BaseURL:    srv.URL,
		APIKey:     "test-ant-key",
		Model:      "claude-sonnet-4-5",
		HTTPClient: srv.Client(),
	}, []ArenaMessage{
		{Role: "system", Content: "System rule A"},
		{Role: "user", Content: "Compare models"},
	}, nil)

	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	if seenSystem != "System rule A" {
		t.Fatalf("expected system prompt extraction, got %q", seenSystem)
	}
	if resp.Content != "Claude streams." {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
	if resp.InputTokens != 250 || resp.OutputTokens != 80 {
		t.Fatalf("unexpected usage: in=%d out=%d", resp.InputTokens, resp.OutputTokens)
	}
	if resp.EstCostUSD <= 0 {
		t.Fatalf("expected positive cost estimate for claude-sonnet-4-5")
	}
}

func TestRunArenaConcurrent_AndCancel(t *testing.T) {
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Fast OpenAI\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer openAISrv.Close()

	antSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Fast Anthropic\"}}\n\n")
	}))
	defer antSrv.Close()

	var mu sync.Mutex
	seenCols := map[string]string{}
	results := RunArenaConcurrent(context.Background(), []ArenaColumn{
		{ID: "c1", SourceKind: SourceDirect, Protocol: appcfg.ProtocolOpenAIChat, BaseURL: openAISrv.URL, Model: "gpt-4o", HTTPClient: openAISrv.Client()},
		{ID: "c2", SourceKind: SourceDirect, Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: antSrv.URL, Model: "claude-sonnet-4", HTTPClient: antSrv.Client()},
	}, []ArenaMessage{{Role: "user", Content: "Hi"}}, func(colID, chunk string) {
		mu.Lock()
		seenCols[colID] += chunk
		mu.Unlock()
	}, nil)

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Content != "Fast OpenAI" || results[1].Content != "Fast Anthropic" {
		t.Fatalf("unexpected concurrent results: %+v", results)
	}
	if seenCols["c1"] != "Fast OpenAI" || seenCols["c2"] != "Fast Anthropic" {
		t.Fatalf("unexpected streamed deltas: %+v", seenCols)
	}

	// Verify mid-stream cancellation stops cleanly.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer slowSrv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	canceledResp := RunColumnStream(ctx, ArenaColumn{
		ID:         "c-slow",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolOpenAIChat,
		BaseURL:    slowSrv.URL,
		Model:      "gpt-4o",
		HTTPClient: slowSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "Stream slowly"}}, func(chunk string) {
		if chunk == "partial" {
			cancel()
		}
	})
	if !canceledResp.Canceled {
		t.Fatalf("expected Canceled=true, got %+v", canceledResp)
	}
	if canceledResp.Content != "partial" {
		t.Fatalf("expected partial content preserved, got %q", canceledResp.Content)
	}
}

func TestBuildDeterministicHandoff_AndRuleSkillDrafts(t *testing.T) {
	detail := model.SessionDetail{
		Meta: model.SessionMeta{
			Key:        "win:claude:s1",
			AgentID:    "claude",
			AgentName:  "Claude Code",
			EnvID:      "windows",
			EnvLabel:   "Windows 11",
			SessionID:  "sess-12345678",
			Title:      "Refactor Gateway Failover & SSE",
			Summary:    "Stabilize upstream circuit breaker and streaming parser",
			ProjectDir: `D:\code\ssx\agent_deck`,
			Model:      "claude-sonnet-4-5",
		},
		Messages: []model.SessionMessage{
			{Role: "user", PlainText: "Fix gateway failover so 5xx errors switch upstream cleanly."},
			{
				Role: "assistant",
				Blocks: []model.SessionBlock{
					{
						Type:     model.BlockDiff,
						ToolKind: model.ToolEdit,
						Diff:     &model.DiffSummary{FilePath: "app/internal/gateway/router.go", Added: 24, Removed: 6},
					},
					{
						Type:          model.BlockToolResult,
						ToolName:      "go test",
						Status:        "error",
						OutputPreview: "FAIL: TestRouterBreaker: expected cooldown 30s",
					},
					{
						Type: model.BlockText,
						Text: "## Summary\n- Decided to keep cooldown state in atomic ring buffer.\n- Fixed SSE flush race on slow clients.\n- [ ] Add regression test for 429 retry-after header.",
					},
				},
			},
			{Role: "user", PlainText: "Great, now verify metrics export."},
			{Role: "assistant", PlainText: "- Implemented latency histogram tracking in app/internal/gateway/server.go.\n- [ ] Document new breaker defaults in DEC.md."},
		},
	}

	pkg := BuildDeterministicHandoff(detail)
	if len(pkg.ModifiedFiles) == 0 || pkg.ModifiedFiles[0] != "app/internal/gateway/router.go" {
		t.Fatalf("expected router.go in ModifiedFiles, got %v", pkg.ModifiedFiles)
	}
	if len(pkg.KeyDecisions) == 0 {
		t.Fatalf("expected key decisions extracted")
	}
	if len(pkg.Errors) == 0 || !strings.Contains(pkg.Errors[0], "TestRouterBreaker") {
		t.Fatalf("expected error extracted, got %v", pkg.Errors)
	}
	if len(pkg.TodoItems) < 2 {
		t.Fatalf("expected at least 2 TODO items, got %v", pkg.TodoItems)
	}
	if len(pkg.RecentTurns) != 2 {
		t.Fatalf("expected 2 turns, got %d", len(pkg.RecentTurns))
	}
	if !strings.Contains(pkg.Markdown, "## Modified Files") || !strings.Contains(pkg.Markdown, "## Open TODOs & Next Steps") {
		t.Fatalf("handoff markdown missing core sections:\n%s", pkg.Markdown)
	}

	// Rule draft
	ruleFile, ruleContent := BuildRuleOrSkillDraftFromSession(detail, "rule")
	if ruleFile != "CLAUDE.md" {
		t.Fatalf("expected CLAUDE.md for claude session, got %q", ruleFile)
	}
	if !strings.Contains(ruleContent, "## Rules Distilled:") || !strings.Contains(ruleContent, "### Pitfalls to Avoid") {
		t.Fatalf("unexpected rule content:\n%s", ruleContent)
	}

	// Skill draft with YAML frontmatter
	skillFile, skillContent := BuildRuleOrSkillDraftFromSession(detail, "skill")
	if !strings.HasSuffix(skillFile, "/SKILL.md") {
		t.Fatalf("expected <slug>/SKILL.md, got %q", skillFile)
	}
	if !strings.HasPrefix(skillContent, "---\nname: ") || !strings.Contains(skillContent, "\ndescription: \"") {
		t.Fatalf("skill draft missing YAML frontmatter:\n%s", skillContent)
	}

	// Refine via mock gateway
	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"# Refined Handoff\n\nAll files preserved."}}],"usage":{"prompt_tokens":100,"completion_tokens":30}}`)
	}))
	defer gwSrv.Close()

	refined, err := RefineHandoffWithGateway(context.Background(), gwSrv.URL, "", "gpt-4o-mini", pkg)
	if err != nil {
		t.Fatalf("RefineHandoffWithGateway failed: %v", err)
	}
	if !strings.Contains(refined, "# Refined Handoff") {
		t.Fatalf("unexpected refined output: %q", refined)
	}
}

func TestRunColumnStream_OpenAIResponsesSSE(t *testing.T) {
	var seenPaths []string
	var seenBody map[string]any
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenPaths = append(seenPaths, r.URL.Path)
		mu.Unlock()

		if r.URL.Path != "/v1/responses" {
			t.Errorf("expected /v1/responses, got %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-resp-key" {
			t.Errorf("unexpected auth header: %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body failed: %v", err)
		}
		mu.Lock()
		seenBody = body
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := [][2]string{
			{"response.created", `{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`},
			{"response.output_text.delta", `{"type":"response.output_text.delta","delta":"Hello "}`},
			{"response.output_text.delta", `{"type":"response.output_text.delta","delta":"Responses!"}`},
			{"response.output_text.done", `{"type":"response.output_text.done","text":"Hello Responses!"}`},
			{"response.completed", `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello Responses!"}]}],"usage":{"input_tokens":180,"output_tokens":65}}}`},
		}
		for _, ev := range events {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev[0], ev[1])
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	var deltas []string
	resp := RunColumnStream(context.Background(), ArenaColumn{
		ID:          "col-resp",
		SourceKind:  SourceDirect,
		Protocol:    appcfg.ProtocolOpenAIResponses,
		BaseURL:     srv.URL,
		APIKey:      "test-resp-key",
		Model:       "gpt-5",
		Temperature: 0.4,
		MaxTokens:   512,
		HTTPClient:  srv.Client(),
	}, []ArenaMessage{
		{Role: "system", Content: "Be accurate."},
		{Role: "developer", Content: "Answer concisely."},
		{Role: "user", Content: "Hi Responses"},
		{Role: "assistant", Content: "Hello!"},
		{Role: "user", Content: "Continue"},
	}, func(chunk string) {
		deltas = append(deltas, chunk)
	})

	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	if !resp.Done {
		t.Fatalf("expected Done=true")
	}
	if resp.Content != "Hello Responses!" {
		t.Fatalf("unexpected content (possible duplicate emit): %q", resp.Content)
	}
	if len(deltas) != 2 || deltas[0] != "Hello " || deltas[1] != "Responses!" {
		t.Fatalf("unexpected delta sequence: %#v", deltas)
	}
	if resp.InputTokens != 180 || resp.OutputTokens != 65 {
		t.Fatalf("unexpected usage: in=%d out=%d", resp.InputTokens, resp.OutputTokens)
	}
	if resp.EstCostUSD <= 0 {
		t.Fatalf("expected positive cost estimate for gpt-5, got %f", resp.EstCostUSD)
	}

	mu.Lock()
	bodySnap := seenBody
	mu.Unlock()
	if _, hasMessages := bodySnap["messages"]; hasMessages {
		t.Fatalf("responses request must not include chat completions 'messages' key: %#v", bodySnap)
	}
	if gotInst, _ := bodySnap["instructions"].(string); gotInst != "Be accurate.\n\nAnswer concisely." {
		t.Fatalf("unexpected instructions: %q", gotInst)
	}
	rawInputs, ok := bodySnap["input"].([]any)
	if !ok || len(rawInputs) != 3 {
		t.Fatalf("expected 3 input items, got %#v", bodySnap["input"])
	}
	if gotMax, _ := bodySnap["max_output_tokens"].(float64); int(gotMax) != 512 {
		t.Fatalf("expected max_output_tokens=512, got %#v", bodySnap["max_output_tokens"])
	}

	// Explicit ProtocolOpenAIResponses over SourceGateway must still target /v1/responses.
	gwResp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-gw-resp",
		SourceKind: SourceGateway,
		Protocol:   appcfg.ProtocolOpenAIResponses,
		BaseURL:    srv.URL,
		APIKey:     "test-resp-key",
		Model:      "gpt-5",
		HTTPClient: srv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "via gateway"}}, nil)
	if gwResp.Error != "" || gwResp.Content != "Hello Responses!" {
		t.Fatalf("gateway explicit responses call failed: %+v", gwResp)
	}
	mu.Lock()
	pathsSnap := append([]string(nil), seenPaths...)
	mu.Unlock()
	if len(pathsSnap) != 2 || pathsSnap[0] != "/v1/responses" || pathsSnap[1] != "/v1/responses" {
		t.Fatalf("expected both calls to hit /v1/responses, got %v", pathsSnap)
	}
}

func TestRunColumnStream_GrokResponsesJSONFallbackAndErrors(t *testing.T) {
	// 1. Non-streaming JSON response with output[].content[].text and /v1 base URL (no double /v1/v1).
	jsonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("expected /v1/responses without double /v1, got %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"id":"resp_grok_1",
			"status":"completed",
			"output":[
				{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Grok JSON reply"}]}
			],
			"usage":{"input_tokens":77,"output_tokens":33}
		}`)
	}))
	defer jsonSrv.Close()

	resp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-grok-json",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolGrokResponses,
		BaseURL:    jsonSrv.URL + "/v1",
		APIKey:     "xai-test-key",
		Model:      "grok-4",
		HTTPClient: jsonSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "hello grok"}}, nil)
	if resp.Error != "" {
		t.Fatalf("unexpected grok json error: %s", resp.Error)
	}
	if resp.Content != "Grok JSON reply" || resp.InputTokens != 77 || resp.OutputTokens != 33 {
		t.Fatalf("unexpected grok json response: %+v", resp)
	}

	// 2. Non-streaming JSON fallback with top-level output_text.
	outTextSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"resp_ot","status":"completed","output_text":"Top-level output_text","usage":{"input_tokens":12,"output_tokens":8}}`)
	}))
	defer outTextSrv.Close()

	respOT := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-grok-ot",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolGrokResponses,
		BaseURL:    outTextSrv.URL,
		Model:      "grok-4",
		HTTPClient: outTextSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "ping"}}, nil)
	if respOT.Error != "" || respOT.Content != "Top-level output_text" || respOT.InputTokens != 12 || respOT.OutputTokens != 8 {
		t.Fatalf("unexpected output_text fallback response: %+v", respOT)
	}

	// 3. SSE stream without delta events: fallback to response.completed output text.
	completedOnlySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Completed-only text\"}]}],\"usage\":{\"input_tokens\":21,\"output_tokens\":9}}}\n\n")
	}))
	defer completedOnlySrv.Close()

	respComp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-comp-only",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolOpenAIResponses,
		BaseURL:    completedOnlySrv.URL,
		Model:      "gpt-5",
		HTTPClient: completedOnlySrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "ping"}}, nil)
	if respComp.Error != "" || respComp.Content != "Completed-only text" || respComp.InputTokens != 21 || respComp.OutputTokens != 9 {
		t.Fatalf("unexpected completed-only fallback: %+v", respComp)
	}

	// 4. SSE response.failed error extraction.
	failedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"rate_limit\",\"message\":\"grok quota exhausted\"}}}\n\n")
	}))
	defer failedSrv.Close()

	respFail := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-grok-fail",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolGrokResponses,
		BaseURL:    failedSrv.URL,
		Model:      "grok-4",
		HTTPClient: failedSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "fail me"}}, nil)
	if !strings.Contains(respFail.Error, "grok quota exhausted") {
		t.Fatalf("expected response.failed error message, got %+v", respFail)
	}

	// 5. SSE error event extraction.
	errEvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"invalid upstream token\"}}\n\n")
	}))
	defer errEvSrv.Close()

	respErrEv := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-grok-errev",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolOpenAIResponses,
		BaseURL:    errEvSrv.URL,
		Model:      "gpt-5",
		HTTPClient: errEvSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "err me"}}, nil)
	if !strings.Contains(respErrEv.Error, "invalid upstream token") {
		t.Fatalf("expected error event message, got %+v", respErrEv)
	}
}

func TestBuildOpenAIResponsesURL(t *testing.T) {
	cases := []struct {
		base string
		want string
	}{
		{"https://api.openai.com", "https://api.openai.com/v1/responses"},
		{"https://api.openai.com/", "https://api.openai.com/v1/responses"},
		{"https://api.openai.com/v1", "https://api.openai.com/v1/responses"},
		{"https://api.openai.com/v1/", "https://api.openai.com/v1/responses"},
		{"https://api.x.ai/v1", "https://api.x.ai/v1/responses"},
		{"https://example.com/v1beta", "https://example.com/v1beta/responses"},
		{"https://example.com/v2", "https://example.com/v2/responses"},
		{"https://chatgpt.com/backend-api/codex", "https://chatgpt.com/backend-api/codex/responses"},
		{"https://api.openai.com/v1/responses", "https://api.openai.com/v1/responses"},
		{"https://custom.proxy/responses/", "https://custom.proxy/responses"},
	}
	for _, tc := range cases {
		if got := buildOpenAIResponsesURL(tc.base); got != tc.want {
			t.Errorf("buildOpenAIResponsesURL(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestRunColumnStream_OpenAIResponsesPrematureEOFIsError(t *testing.T) {
	// 1. Partial delta followed by unexpected EOF without completion event must fail while preserving partial content.
	truncatedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_trunc\",\"status\":\"in_progress\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Halfway answer...\"}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer truncatedSrv.Close()

	truncResp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-resp-trunc",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolOpenAIResponses,
		BaseURL:    truncatedSrv.URL,
		Model:      "gpt-5",
		HTTPClient: truncatedSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "Give full answer"}}, nil)

	if !truncResp.Done || truncResp.Canceled {
		t.Fatalf("expected Done=true Canceled=false on premature EOF, got %+v", truncResp)
	}
	if truncResp.Error == "" || !strings.Contains(strings.ToLower(truncResp.Error), "prematurely") {
		t.Fatalf("expected premature stream truncation error, got %+v", truncResp)
	}
	if truncResp.Content != "Halfway answer..." {
		t.Fatalf("expected partial content preserved on premature EOF, got %q", truncResp.Content)
	}

	// 2. HTTP 200 text/event-stream with empty body immediately hitting EOF must fail.
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer emptySrv.Close()

	emptyResp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-resp-empty",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolOpenAIResponses,
		BaseURL:    emptySrv.URL,
		Model:      "gpt-5",
		HTTPClient: emptySrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "Empty SSE"}}, nil)

	if !emptyResp.Done || emptyResp.Canceled {
		t.Fatalf("expected Done=true Canceled=false on empty EOF, got %+v", emptyResp)
	}
	if emptyResp.Error == "" || !strings.Contains(strings.ToLower(emptyResp.Error), "prematurely") {
		t.Fatalf("expected premature stream error on empty SSE body, got %+v", emptyResp)
	}

	// 3. Delta followed by explicit [DONE] sentinel succeeds.
	doneSentinelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Finished via DONE\"}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer doneSentinelSrv.Close()

	doneResp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-resp-done",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolOpenAIResponses,
		BaseURL:    doneSentinelSrv.URL,
		Model:      "gpt-5",
		HTTPClient: doneSentinelSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "Finish with DONE"}}, nil)

	if !doneResp.Done || doneResp.Canceled || doneResp.Error != "" {
		t.Fatalf("expected clean completion on [DONE], got %+v", doneResp)
	}
	if doneResp.Content != "Finished via DONE" {
		t.Fatalf("unexpected content on [DONE]: %q", doneResp.Content)
	}

	// 4. Delta followed by response.completed succeeds (including ProtocolGrokResponses).
	completedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Finished via completed\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":30,\"output_tokens\":12}}}\n\n")
	}))
	defer completedSrv.Close()

	compResp := RunColumnStream(context.Background(), ArenaColumn{
		ID:         "col-grok-completed",
		SourceKind: SourceDirect,
		Protocol:   appcfg.ProtocolGrokResponses,
		BaseURL:    completedSrv.URL,
		Model:      "grok-4",
		HTTPClient: completedSrv.Client(),
	}, []ArenaMessage{{Role: "user", Content: "Finish with completed"}}, nil)

	if !compResp.Done || compResp.Canceled || compResp.Error != "" {
		t.Fatalf("expected clean completion on response.completed, got %+v", compResp)
	}
	if compResp.Content != "Finished via completed" || compResp.InputTokens != 30 || compResp.OutputTokens != 12 {
		t.Fatalf("unexpected completed response: %+v", compResp)
	}
}
