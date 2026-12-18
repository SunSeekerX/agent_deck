package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestSettingsLoadMissingAndRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	got, err := LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings(missing) error = %v", err)
	}
	wantDef := DefaultSettings()
	if got.PermissionMode != PermAuto || got.Reasoning != ReasoningAuto || got.SendKey != SendKeyEnter ||
		got.MaxSteps != MaxStepsUnlimited || got.ContextTurns != ContextTurnsUnlimited ||
		!got.AllowCLIDelegate || !got.CLIDelegateEnabled() ||
		!got.AutoCompactEnabled() || !got.ProjectRulesEnabled() || !got.MemoryEnabled() || !got.MCPBridgeEnabled() || !got.HooksEnabled() {
		t.Fatalf("unexpected defaults: %+v (want %+v)", got, wantDef)
	}

	in := Settings{
		DefaultEngine:      "model-abc",
		DefaultReviewer:    "model-rev",
		PermissionMode:     PermWriteConfirm,
		Reasoning:          ReasoningHigh,
		DefaultWorkDir:     work,
		SendKey:            SendKeyCtrlEnter,
		SystemPrompt:       "Keep answers brief and give runnable Go code.",
		MaxSteps:           32,
		ContextTurns:       24,
		ExpandThinking:     true,
		AllowCLIDelegate:   true,
		DisabledToolGroups: []string{"notify", "web"},
		DisabledTools:      []string{"edit_file"},
		CustomTools: []CustomToolSpec{
			{
				ID:          "ct-1",
				Name:        "local_ping",
				Description: "Ping local service",
				Kind:        "http",
				Method:      "GET",
				URL:         "http://127.0.0.1:8080/ping?q={{q}}",
				Params:      []CustomToolParam{{Name: "q", Description: "query", Required: true}},
				Enabled:     true,
			},
		},
	}
	if err := SaveSettings(dir, in); err != nil {
		t.Fatalf("SaveSettings error = %v", err)
	}

	// Verify plain JSON storage (zero DPAPI).
	raw, err := os.ReadFile(filepath.Join(dir, "assistant", "settings.json"))
	if err != nil {
		t.Fatalf("read saved settings.json: %v", err)
	}
	if !strings.Contains(string(raw), `"send_key": "ctrl_enter"`) || !strings.Contains(string(raw), `"local_ping"`) {
		t.Fatalf("expected plain JSON on disk, got:\n%s", string(raw))
	}

	loaded, err := LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings after save error = %v", err)
	}
	if loaded.DefaultEngine != "model-abc" ||
		loaded.DefaultReviewer != "model-rev" ||
		loaded.PermissionMode != PermWriteConfirm ||
		loaded.Reasoning != ReasoningHigh ||
		loaded.DefaultWorkDir != work ||
		loaded.SendKey != SendKeyCtrlEnter ||
		loaded.SystemPrompt != in.SystemPrompt ||
		loaded.MaxSteps != 32 ||
		loaded.ContextTurns != 24 ||
		!loaded.ExpandThinking ||
		!loaded.AllowCLIDelegate {
		t.Fatalf("round-trip mismatch: got %+v", loaded)
	}
	if !slices.Equal(loaded.DisabledToolGroups, []string{"web", "notify"}) {
		t.Fatalf("expected canonical DisabledToolGroups [web notify], got %v", loaded.DisabledToolGroups)
	}
	if !slices.Equal(loaded.DisabledTools, []string{"edit_file"}) {
		t.Fatalf("expected DisabledTools [edit_file], got %v", loaded.DisabledTools)
	}
	if len(loaded.CustomTools) != 1 || loaded.CustomTools[0].Name != "local_ping" || loaded.CustomTools[0].Risk != RiskRead {
		t.Fatalf("unexpected custom tools after reload: %+v", loaded.CustomTools)
	}
}

func TestSettingsNormalizedClampingAndToolGroups(t *testing.T) {
	t.Parallel()

	// Multi-byte UTF-8 prompt exceeding 8192 bytes must truncate cleanly to valid UTF-8 <= 8192 bytes.
	longUTF8 := strings.Repeat("中", 3000) // 9000 bytes
	raw := Settings{
		PermissionMode:     PermissionMode("bogus"),
		Reasoning:          ReasoningLevel("ultra"),
		DefaultWorkDir:     "relative/not-abs",
		SendKey:            "shift_enter",
		SystemPrompt:       "  " + longUTF8 + "\x00  ",
		MaxSteps:           999,
		ContextTurns:       999,
		DisabledToolGroups: []string{"SHELL", "unknown", "files", "shell"},
		DisabledTools:      []string{"RUN_COMMAND", "not_a_tool", "run_command"},
		CustomTools: []CustomToolSpec{
			{Name: "read_file", Description: "shadows builtin", Kind: "command", Command: "echo nope", Enabled: true},
			{Name: "valid_cmd", Description: "Valid custom command", Kind: "COMMAND", Command: "echo ok", Enabled: true},
			{Name: "valid_cmd", Description: "Duplicate name", Kind: "command", Command: "echo dup", Enabled: true},
			{Name: "bad_url", Description: "Bad HTTP", Kind: "http", URL: "http://example.com/plain", Enabled: true},
		},
	}

	norm := raw.Normalized()
	if norm.PermissionMode != PermAuto {
		t.Fatalf("PermissionMode = %q, want %q", norm.PermissionMode, PermAuto)
	}
	if norm.Reasoning != ReasoningAuto {
		t.Fatalf("Reasoning = %q, want %q", norm.Reasoning, ReasoningAuto)
	}
	if norm.DefaultWorkDir != "" {
		t.Fatalf("relative DefaultWorkDir should be cleared, got %q", norm.DefaultWorkDir)
	}
	if norm.SendKey != SendKeyEnter {
		t.Fatalf("SendKey = %q, want %q", norm.SendKey, SendKeyEnter)
	}
	if len(norm.SystemPrompt) > MaxSystemPromptBytes || !utf8.ValidString(norm.SystemPrompt) || strings.ContainsRune(norm.SystemPrompt, 0) {
		t.Fatalf("SystemPrompt not cleanly clamped: len=%d valid=%v", len(norm.SystemPrompt), utf8.ValidString(norm.SystemPrompt))
	}
	if norm.MaxSteps != MaxAllowedSteps || norm.ContextTurns != MaxContextTurns {
		t.Fatalf("clamping failed: MaxSteps=%d ContextTurns=%d (want %d/%d)", norm.MaxSteps, norm.ContextTurns, MaxAllowedSteps, MaxContextTurns)
	}
	if !slices.Equal(norm.DisabledToolGroups, []string{"files", "shell"}) {
		t.Fatalf("DisabledToolGroups = %v, want [files shell]", norm.DisabledToolGroups)
	}
	if !slices.Equal(norm.DisabledTools, []string{"run_command"}) {
		t.Fatalf("DisabledTools = %v, want [run_command]", norm.DisabledTools)
	}
	if len(norm.CustomTools) != 1 || norm.CustomTools[0].Name != "valid_cmd" || norm.CustomTools[0].Risk != RiskExec || norm.CustomTools[0].ID != "valid_cmd" {
		t.Fatalf("unexpected normalized custom tools: %+v", norm.CustomTools)
	}

	// Zero / negative values default cleanly to unlimited max-power defaults.
	low := (Settings{MaxSteps: -3, ContextTurns: 0}).Normalized()
	if low.MaxSteps != MaxStepsUnlimited || low.ContextTurns != ContextTurnsUnlimited || !low.AllowCLIDelegate {
		t.Fatalf("default clamping failed: MaxSteps=%d ContextTurns=%d AllowCLI=%v", low.MaxSteps, low.ContextTurns, low.AllowCLIDelegate)
	}

	// BuiltinToolGroups, ToolGroupOf, IsToolGroupEnabled, SetToolGroupEnabled.
	groups := BuiltinToolGroups()
	if !slices.Equal(groups, []string{"files", "web", "shell", "subagent", "schedule", "notify"}) {
		t.Fatalf("unexpected BuiltinToolGroups: %v", groups)
	}
	if ToolGroupOf("read_file") != "files" || ToolGroupOf("glob") != "files" || ToolGroupOf("multi_edit") != "files" || ToolGroupOf("read_image") != "files" ||
		ToolGroupOf("fetch_web") != "web" || ToolGroupOf("web_search") != "web" ||
		ToolGroupOf("run_command") != "shell" || ToolGroupOf("job_start") != "shell" || ToolGroupOf("job_kill") != "shell" ||
		ToolGroupOf("spawn_subagent") != "subagent" || ToolGroupOf("team_task_create") != "subagent" || ToolGroupOf("team_task_update") != "subagent" ||
		ToolGroupOf("propose_schedule") != "schedule" || ToolGroupOf("send_notification") != "notify" ||
		ToolGroupOf("delegate_cli") != "cli" || ToolGroupOf("my_custom") != "" {
		t.Fatalf("ToolGroupOf mapping mismatch")
	}

	def := DefaultSettings()
	if !def.IsToolGroupEnabled("files") || !def.IsToolGroupEnabled("cli") {
		t.Fatalf("unexpected initial group state: %+v", def)
	}
	toggled := def.SetToolGroupEnabled("shell", false).SetToolGroupEnabled("cli", false)
	if toggled.IsToolGroupEnabled("shell") || toggled.IsToolGroupEnabled("cli") || toggled.AllowCLIDelegate || !toggled.DisableCLIDelegate || !def.IsToolGroupEnabled("shell") || !def.IsToolGroupEnabled("cli") {
		t.Fatalf("SetToolGroupEnabled failed or mutated receiver: def=%+v toggled=%+v", def, toggled)
	}
	restored := toggled.SetToolGroupEnabled("shell", true).SetToolGroupEnabled("cli", true)
	if !restored.IsToolGroupEnabled("shell") || !restored.IsToolGroupEnabled("cli") || !restored.AllowCLIDelegate || restored.DisableCLIDelegate || len(restored.DisabledToolGroups) != 0 {
		t.Fatalf("re-enabling groups failed: %+v", restored)
	}
}

func TestValidateCustomToolAndRequestBounds(t *testing.T) {
	t.Parallel()

	validCases := []CustomToolSpec{
		{Name: "git_log", Description: "Show recent commits", Kind: "command", Command: "git log -n 5"},
		{Name: "api_fetch", Description: "Query public API", Kind: "http", Method: "GET", URL: "https://api.example.com/v1/items/{{id}}?q={{q}}"},
		{Name: "local_hook", Description: "Post to localhost", Kind: "http", Method: "POST", URL: "http://localhost:9000/hook", BodyTemplate: `{"msg":"{{msg}}"}`},
		{Name: "loopback_v4", Description: "IPv4 loopback", Kind: "http", URL: "http://127.0.0.1:8080/health"},
		{Name: "loopback_v6", Description: "IPv6 loopback", Kind: "http", URL: "http://[::1]:8080/health"},
	}
	for _, tc := range validCases {
		if err := ValidateCustomTool(tc); err != nil {
			t.Errorf("expected valid custom tool %q, got err: %v", tc.Name, err)
		}
	}

	invalidCases := []struct {
		label string
		spec  CustomToolSpec
	}{
		{"uppercase name", CustomToolSpec{Name: "BadName", Description: "d", Kind: "command", Command: "echo hi"}},
		{"single char name", CustomToolSpec{Name: "a", Description: "d", Kind: "command", Command: "echo hi"}},
		{"builtin shadow", CustomToolSpec{Name: "run_command", Description: "d", Kind: "command", Command: "echo hi"}},
		{"delegate_cli shadow", CustomToolSpec{Name: "delegate_cli", Description: "d", Kind: "command", Command: "echo hi"}},
		{"empty description", CustomToolSpec{Name: "my_tool", Description: "   ", Kind: "command", Command: "echo hi"}},
		{"unknown kind", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "grpc", Command: "echo hi"}},
		{"empty command", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "command", Command: "   "}},
		{"remote plain http", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "http", URL: "http://api.example.com/v1"}},
		{"metadata SSRF", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "http", URL: "https://169.254.169.254/latest/meta-data"}},
		{"private LAN IP", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "http", URL: "https://10.0.0.1/admin"}},
		{"placeholder in host", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "http", URL: "https://{{host}}/api"}},
		{"unsupported method", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "http", Method: "DELETE", URL: "https://api.example.com/x"}},
		{"duplicate params", CustomToolSpec{Name: "my_tool", Description: "d", Kind: "command", Command: "echo", Params: []CustomToolParam{{Name: "foo"}, {Name: "FOO"}}}},
	}
	for _, tc := range invalidCases {
		if err := ValidateCustomTool(tc.spec); err == nil {
			t.Errorf("expected error for invalid case %q", tc.label)
		}
	}

	// Request.Validate() bounds checks.
	base := Request{Engine: "m", Instruction: "hi"}
	if err := base.Validate(); err != nil {
		t.Fatalf("base request invalid: %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", MaxSteps: MaxStepsUnlimited, ContextTurns: ContextTurnsUnlimited}).Validate(); err != nil {
		t.Fatalf("unlimited MaxSteps/ContextTurns must be valid, got %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", MaxSteps: MaxAllowedSteps + 1}).Validate(); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for MaxSteps=%d, got %v", MaxAllowedSteps+1, err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", MaxSteps: -2}).Validate(); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for MaxSteps=-2, got %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", ContextTurns: MaxContextTurns + 1}).Validate(); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for ContextTurns=%d, got %v", MaxContextTurns+1, err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", ContextTurns: -2}).Validate(); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for ContextTurns=-2, got %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", ImagePaths: make([]string, MaxRequestImages+1)}).Validate(); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for >%d ImagePaths, got %v", MaxRequestImages, err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", ImagePaths: []string{"relative.png"}}).Validate(); !errors.Is(err, ErrScope) {
		t.Fatalf("expected ErrScope for relative ImagePath, got %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", SystemPrompt: strings.Repeat("a", MaxSystemPromptBytes+1)}).Validate(); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for oversized SystemPrompt, got %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", DisabledToolGroups: []string{"invalid_grp"}}).Validate(); !errors.Is(err, ErrInput) {
		t.Fatalf("expected ErrInput for unknown DisabledToolGroups, got %v", err)
	}
	// Prior up to ContextTurns (e.g. 20) or Unlimited must pass Validate().
	prior20 := make([]Exchange, 20)
	for i := range prior20 {
		prior20[i] = Exchange{Question: fmt.Sprintf("q%d", i), Reply: fmt.Sprintf("a%d", i)}
	}
	if err := (Request{Engine: "m", Instruction: "hi", ContextTurns: 20, Prior: prior20}).Validate(); err != nil {
		t.Fatalf("expected Prior of 20 with ContextTurns=20 to pass, got %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", ContextTurns: ContextTurnsUnlimited, Prior: prior20}).Validate(); err != nil {
		t.Fatalf("expected Prior of 20 with ContextTurnsUnlimited to pass, got %v", err)
	}
	if err := (Request{Engine: "m", Instruction: "hi", ContextTurns: 0, Prior: prior20}).Validate(); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected Prior of 20 with bounded default ContextTurns(12) to fail with ErrLimit, got %v", err)
	}
}

func TestRuntimeSystemPromptMaxStepsAndContextTurns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var capturedSystem atomic.Value
	var turnCount atomic.Int32
	var toolCounts []int

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "TestModel",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := turnCount.Add(1)
			capturedSystem.Store(req.System)
			toolCounts = append(toolCounts, len(req.Tools))
			if len(req.Tools) > 0 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: fmt.Sprintf("c%d", n), ToolName: "list_dir", ToolInput: map[string]any{}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: fmt.Sprintf("final after %d calls", n)}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:       "m",
		Instruction:  "inspect repeatedly",
		WorkDir:      work,
		SystemPrompt: "ALWAYS_USE_BULLETS_TOKEN_XYZ",
		MaxSteps:     3,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if turnCount.Load() != 3 {
		t.Fatalf("MaxSteps=3 should run exactly 3 LLM turns, got %d", turnCount.Load())
	}
	if len(toolCounts) != 3 || toolCounts[0] == 0 || toolCounts[1] == 0 || toolCounts[2] != 0 {
		t.Fatalf("expected tools on turns 1..2 and nil tools on final turn 3, got %v", toolCounts)
	}
	sys, _ := capturedSystem.Load().(string)
	if !strings.Contains(sys, "ALWAYS_USE_BULLETS_TOKEN_XYZ") {
		t.Fatalf("custom SystemPrompt was not included in system prompt: %q", sys)
	}
	if c.Last().Reply.Result != "final after 3 calls" {
		t.Fatalf("unexpected final result: %q", c.Last().Reply.Result)
	}

	// Verify ContextTurns controls Conversation.previous(...) and runtime wire history.
	var conv Conversation
	for i := 0; i < 110; i++ {
		conv.Turns = append(conv.Turns, Turn{
			Request: Request{Instruction: fmt.Sprintf("q%d", i)},
			Reply:   Receipt{Phase: Done, Result: fmt.Sprintf("a%d", i)},
		})
	}
	if got := conv.previous(110); len(got) != 12 {
		t.Fatalf("default previous() len = %d, want 12", len(got))
	}
	if got := conv.previous(110, 24); len(got) != 24 || got[0].Question != "q86" || got[23].Question != "q109" {
		t.Fatalf("previous(110, 24) mismatch: len=%d first=%+v last=%+v", len(got), got[0], got[len(got)-1])
	}
	if got := conv.previous(110, 150); len(got) != MaxContextTurns {
		t.Fatalf("previous(110, 150) should clamp to %d, got %d", MaxContextTurns, len(got))
	}

	// End-to-end runtime ContextTurns check through Chats.Send.
	var lastMsgCount atomic.Int32
	rt2 := NewRuntime()
	rt2.SetSources([]Source{{
		ID:    "ctx-m",
		Label: "CtxModel",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			lastMsgCount.Store(int32(len(req.Messages)))
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "ack"}},
				StopReason: "end_turn",
			}, nil
		},
	}})
	b2 := newChats(t, t.TempDir(), rt2)
	var threadID, lastReplyID string
	for i := 1; i <= 16; i++ {
		tid, err := b2.Send(threadID, lastReplyID, Request{
			Engine:       "ctx-m",
			Instruction:  fmt.Sprintf("turn %d", i),
			ContextTurns: 20,
		}, false)
		if err != nil {
			t.Fatalf("send turn %d: %v", i, err)
		}
		threadID = tid
		snap := awaitChat(t, b2, threadID, i, Done)
		lastReplyID = snap.Last().Reply.ID
	}
	// On turn 16 with ContextTurns=20, all 15 prior turns (30 msgs) + current user msg = 31 messages.
	if got := lastMsgCount.Load(); got != 31 {
		t.Fatalf("expected 31 messages (15 prior turns + current) with ContextTurns=20, got %d", got)
	}
	// On turn 17 with ContextTurns=4, only 4 prior turns (8 msgs) + current user msg = 9 messages.
	if _, err := b2.Send(threadID, lastReplyID, Request{
		Engine:       "ctx-m",
		Instruction:  "turn 17",
		ContextTurns: 4,
	}, false); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b2, threadID, 17, Done)
	if got := lastMsgCount.Load(); got != 9 {
		t.Fatalf("expected 9 messages (4 prior turns + current) with ContextTurns=4, got %d", got)
	}
}

func TestBuiltinToolDisableAndHallucinationBlocked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var advertisedNames []string
	var callNum atomic.Int32
	var toolResultBlocks []ir.ContentBlock

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "M",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			if n == 1 {
				for _, td := range req.Tools {
					advertisedNames = append(advertisedNames, td.Name)
				}
				// Hallucinate calls to disabled group ("shell" -> run_command) and disabled individual tool ("write_file").
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "c_shell", ToolName: "run_command", ToolInput: map[string]any{"command": "echo should_not_run"}},
						{Kind: ir.BlockToolUse, ToolCallID: "c_write", ToolName: "write_file", ToolInput: map[string]any{"path": "blocked.txt", "content": "nope"}},
					},
					StopReason: "tool_use",
				}, nil
			}
			toolResultBlocks = req.Messages[len(req.Messages)-1].Blocks
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "handled disabled tools"}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:             "m",
		Instruction:        "try disabled tools",
		WorkDir:            work,
		PermissionMode:     PermAuto,
		DisabledToolGroups: []string{"shell", "notify"},
		DisabledTools:      []string{"write_file"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 1, Done)

	for _, forbidden := range []string{"run_command", "send_notification", "write_file"} {
		if slices.Contains(advertisedNames, forbidden) {
			t.Fatalf("disabled tool %q was still advertised in req.Tools: %v", forbidden, advertisedNames)
		}
	}
	if !slices.Contains(advertisedNames, "read_file") || !slices.Contains(advertisedNames, "list_dir") {
		t.Fatalf("enabled file tools missing from req.Tools: %v", advertisedNames)
	}
	if len(toolResultBlocks) != 2 {
		t.Fatalf("expected 2 error tool results, got %+v", toolResultBlocks)
	}
	for _, blk := range toolResultBlocks {
		if !blk.IsError || !strings.Contains(strings.ToLower(blk.ToolOutput), "disabled") {
			t.Fatalf("hallucinated disabled tool was not blocked cleanly: %+v", blk)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "blocked.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled write_file must not create file on disk")
	}
}

func TestCustomCommandAndHTTPToolsExecutionAndSecurity(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	// Local test HTTP server for GET (query & path escaping) and POST (JSON body template).
	var gotGETQuery, gotGETEscapedPath, gotPOSTBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			gotGETEscapedPath = r.URL.EscapedPath()
			gotGETQuery = r.URL.Query().Get("q")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"echo":"` + escapeJSONStringContent(gotGETQuery) + `"}`))
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			gotPOSTBody = string(body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"created":true}`))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	envEchoCmd := "echo inline={{tag}} env=%AGENT_TOOL_ARG_SECRET_NOTE%"
	if runtime.GOOS != "windows" {
		envEchoCmd = `echo "inline={{tag}} env=$AGENT_TOOL_ARG_SECRET_NOTE"`
	}

	customTools := []CustomToolSpec{
		{
			ID:          "ct_cmd",
			Name:        "greet_cmd",
			Description: "Echo tag and env var",
			Kind:        "command",
			Command:     envEchoCmd,
			Params: []CustomToolParam{
				{Name: "tag", Description: "short tag", Required: true},
				{Name: "secret_note", Description: "env payload", Required: true},
			},
			Enabled: true,
		},
		{
			ID:          "ct_get",
			Name:        "lookup_api",
			Description: "Fetch item via local HTTP GET",
			Kind:        "http",
			Method:      "GET",
			URL:         srv.URL + "/items/{{id}}?q={{q}}",
			Params: []CustomToolParam{
				{Name: "id", Required: true},
				{Name: "q", Required: true},
			},
			Enabled: true,
		},
		{
			ID:           "ct_post",
			Name:         "submit_api",
			Description:  "Post item via local HTTP POST",
			Kind:         "http",
			Method:       "POST",
			URL:          srv.URL + "/submit",
			BodyTemplate: `{"title":"{{title}}"}`,
			Params: []CustomToolParam{
				{Name: "title", Required: true},
			},
			Enabled: true,
		},
		{
			ID:          "ct_off",
			Name:        "disabled_custom",
			Description: "Should not be advertised",
			Kind:        "command",
			Command:     "echo off",
			Enabled:     false,
		},
	}

	var callNum atomic.Int32
	var advertised []ir.ToolDef
	var cmdOut, injectErrOut, getOut, postOut, disabledOut string

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "M",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			switch n {
			case 1:
				advertised = req.Tools
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "t1", ToolName: "greet_cmd", ToolInput: map[string]any{"tag": "DeckV1", "secret_note": "env_ok_42"}},
						{Kind: ir.BlockToolUse, ToolCallID: "t2", ToolName: "greet_cmd", ToolInput: map[string]any{"tag": "bad & echo pwn", "secret_note": "x"}},
						{Kind: ir.BlockToolUse, ToolCallID: "t3", ToolName: "lookup_api", ToolInput: map[string]any{"id": "a/b", "q": "hello world&x=1"}},
						{Kind: ir.BlockToolUse, ToolCallID: "t4", ToolName: "submit_api", ToolInput: map[string]any{"title": `quote "test"`}},
						{Kind: ir.BlockToolUse, ToolCallID: "t5", ToolName: "disabled_custom", ToolInput: map[string]any{}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				blks := req.Messages[len(req.Messages)-1].Blocks
				if len(blks) != 5 {
					t.Fatalf("expected 5 tool results, got %d", len(blks))
				}
				cmdOut = blks[0].ToolOutput
				injectErrOut = blks[1].ToolOutput
				getOut = blks[2].ToolOutput
				postOut = blks[3].ToolOutput
				disabledOut = blks[4].ToolOutput
				if blks[0].IsError || !blks[1].IsError || blks[2].IsError || blks[3].IsError || !blks[4].IsError {
					t.Fatalf("unexpected error flags: %+v", blks)
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "all custom tools tested"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "run custom tools",
		WorkDir:        work,
		PermissionMode: PermAuto,
		CustomTools:    customTools,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 1, Done)

	// Verify enabled custom tools are advertised with proper schema and disabled one is omitted.
	foundCmd := false
	for _, td := range advertised {
		if td.Name == "disabled_custom" {
			t.Fatalf("disabled custom tool must not be advertised")
		}
		if td.Name == "greet_cmd" {
			foundCmd = true
			if td.Description != "Echo tag and env var" {
				t.Fatalf("unexpected custom tool description: %q", td.Description)
			}
			props, _ := td.InputSchema["properties"].(map[string]any)
			if len(props) != 2 {
				t.Fatalf("expected 2 schema properties for greet_cmd, got %+v", td.InputSchema)
			}
		}
	}
	if !foundCmd {
		t.Fatalf("greet_cmd not found in advertised tools")
	}

	if !strings.Contains(cmdOut, "inline=DeckV1") || !strings.Contains(cmdOut, "env=env_ok_42") {
		t.Fatalf("custom command output missing inline/env substitution: %q", cmdOut)
	}
	if !strings.Contains(injectErrOut, "metacharacters") {
		t.Fatalf("expected shell injection rejection, got: %q", injectErrOut)
	}
	if !strings.Contains(getOut, "status: 200 OK") || gotGETQuery != "hello world&x=1" || gotGETEscapedPath != "/items/a%2Fb" {
		t.Fatalf("custom HTTP GET failed: out=%q query=%q escapedPath=%q", getOut, gotGETQuery, gotGETEscapedPath)
	}
	if !strings.Contains(postOut, "status: 200 OK") || !strings.Contains(postOut, `"created":true`) {
		t.Fatalf("custom HTTP POST failed: %q", postOut)
	}
	var parsedPost map[string]string
	if err := json.Unmarshal([]byte(gotPOSTBody), &parsedPost); err != nil || parsedPost["title"] != `quote "test"` {
		t.Fatalf("custom HTTP POST JSON escaping failed: raw=%q err=%v", gotPOSTBody, err)
	}
	if !strings.Contains(strings.ToLower(disabledOut), "disabled") {
		t.Fatalf("disabled custom tool was not blocked cleanly: %q", disabledOut)
	}

	// Verify custom command tool obeys PermSafe approval workflow.
	var safeCall atomic.Int32
	rtSafe := NewRuntime()
	rtSafe.SetSources([]Source{{
		ID:    "m",
		Label: "M",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if safeCall.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "safe1", ToolName: "greet_cmd", ToolInput: map[string]any{"tag": "SafeOK", "secret_note": "yes"}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "approved and done"}},
				StopReason: "end_turn",
			}, nil
		},
	}})
	bSafe := newChats(t, t.TempDir(), rtSafe)
	sid, err := bSafe.Send("", "", Request{
		Engine:         "m",
		Instruction:    "run with approval",
		WorkDir:        work,
		PermissionMode: PermSafe,
		CustomTools:    customTools[:1],
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	live := awaitLive(t, bSafe, sid, func(s LiveTurnState) bool { return s.WaitingApproval && len(s.Steps) == 1 })
	if live.Steps[0].ToolName != "greet_cmd" || live.Steps[0].Risk != RiskExec {
		t.Fatalf("unexpected pending custom step: %+v", live.Steps[0])
	}
	if err := bSafe.ResolveApproval(sid, live.TurnID, live.PendingStepID, ApproveOnce); err != nil {
		t.Fatal(err)
	}
	cSafe := awaitChat(t, bSafe, sid, 1, Done)
	if cSafe.Last().Reply.Result != "approved and done" || !strings.Contains(cSafe.Last().Reply.Steps[0].Output, "inline=SafeOK") {
		t.Fatalf("approved custom command did not complete cleanly: %+v", cSafe.Last().Reply)
	}
}

func TestSettingsCorruptReturnsFailSafe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	settingsDir := filepath.Join(dir, "assistant")
	if err := os.MkdirAll(settingsDir, 0700); err != nil {
		t.Fatal(err)
	}

	assertFailSafe := func(label string, s Settings, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected non-nil error", label)
		}
		if s.PermissionMode != PermSafe {
			t.Fatalf("%s: PermissionMode = %q, want %q", label, s.PermissionMode, PermSafe)
		}
		if s.CLIDelegateEnabled() || s.AllowCLIDelegate || !s.DisableCLIDelegate {
			t.Fatalf("%s: CLI delegate must be disabled: %+v", label, s)
		}
		if s.MCPBridgeEnabled() || !s.DisableMCPBridge {
			t.Fatalf("%s: MCP bridge must be disabled: %+v", label, s)
		}
		if s.HooksEnabled() || !s.DisableHooks {
			t.Fatalf("%s: hooks must be disabled: %+v", label, s)
		}
		for _, grp := range BuiltinToolGroups() {
			if s.IsToolGroupEnabled(grp) {
				t.Fatalf("%s: built-in tool group %q must be disabled in fail-safe settings", label, grp)
			}
		}
		if s.IsToolGroupEnabled("cli") {
			t.Fatalf("%s: cli group must be disabled in fail-safe settings", label)
		}
	}

	// 1. Corrupt JSON syntax
	settingsPath := filepath.Join(settingsDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"permission_mode": "safe", broken`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSettings(dir)
	assertFailSafe("corrupt JSON", got, err)
	if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "fail-safe") {
		t.Fatalf("corrupt JSON error = %v, want ErrStore with fail-safe marker", err)
	}

	// 2. Empty (0-byte) settings file
	if err := os.WriteFile(settingsPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	gotEmpty, errEmpty := LoadSettings(dir)
	assertFailSafe("empty file", gotEmpty, errEmpty)

	// 3. Normalized FailSafeSettings preserves all restrictions
	norm := FailSafeSettings().Normalized()
	assertFailSafe("FailSafeSettings().Normalized()", norm, errors.New("sentinel"))

	// 4. Valid JSON with missing/empty/invalid permission_mode or malformed fields MUST engage FailSafeSettings!
	invalidPayloads := []struct {
		label string
		body  string
	}{
		{"empty object missing permission_mode", `{}`},
		{"empty permission_mode string", `{"permission_mode":""}`},
		{"bogus permission_mode", `{"permission_mode":"bogus"}`},
		{"json null", `null`},
		{"invalid reasoning", `{"permission_mode":"auto","reasoning":"turbo"}`},
		{"invalid send_key", `{"permission_mode":"auto","send_key":"shift_enter"}`},
		{"invalid negative max_steps", `{"permission_mode":"auto","max_steps":-5}`},
		{"invalid huge max_steps", `{"permission_mode":"auto","max_steps":999}`},
		{"invalid context_turns", `{"permission_mode":"auto","context_turns":-5}`},
		{"unknown disabled_tool_groups", `{"permission_mode":"auto","disabled_tool_groups":["not_a_group"]}`},
		{"unknown disabled_tools", `{"permission_mode":"auto","disabled_tools":["not_a_builtin"]}`},
		{"invalid custom tool", `{"permission_mode":"auto","custom_tools":[{"name":"BAD","description":"x","kind":"command","command":"echo hi"}]}`},
	}
	for _, tc := range invalidPayloads {
		if err := os.WriteFile(settingsPath, []byte(tc.body), 0600); err != nil {
			t.Fatalf("%s write: %v", tc.label, err)
		}
		gotInv, errInv := LoadSettings(dir)
		assertFailSafe(tc.label, gotInv, errInv)
		if !errors.Is(errInv, ErrStore) || !strings.Contains(errInv.Error(), "fail-safe") {
			t.Fatalf("%s error = %v, want ErrStore with fail-safe marker", tc.label, errInv)
		}
	}

	// 5. Explicit valid minimal JSON with valid permission_mode loads cleanly.
	if err := os.WriteFile(settingsPath, []byte(`{"permission_mode":"safe"}`), 0600); err != nil {
		t.Fatal(err)
	}
	validLoaded, errValid := LoadSettings(dir)
	if errValid != nil || validLoaded.PermissionMode != PermSafe {
		t.Fatalf("valid minimal settings failed: mode=%q err=%v", validLoaded.PermissionMode, errValid)
	}
}
