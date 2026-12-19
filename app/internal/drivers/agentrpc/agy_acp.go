package agentrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	envscan "agent_deck/internal/core/env"
)

var _ SessionClient = (*agySession)(nil)

type agyPendingInteraction struct {
	replyCh chan InteractionReply
}

type agySession struct {
	opts LaunchOptions

	// Optional injected transport for in-memory testing.
	customR io.ReadCloser
	customW io.WriteCloser

	events *eventQueue

	mu              sync.Mutex
	proc            *managedProc
	conn            *rpcConn
	started         bool
	closed          bool
	disconnected    bool
	sessionID       string
	activeTurnID    string
	activePrompts   int
	firstPromptSent bool
	turnSawText     bool
	toolNames       map[string]string
	pending         map[string]*agyPendingInteraction

	turnSeq atomic.Int64
	reqSeq  atomic.Int64

	sessionCtx    context.Context
	sessionCancel context.CancelFunc
	wg            sync.WaitGroup
	closeOnce     sync.Once
}

func newAGYSession(opts LaunchOptions) *agySession {
	ctx, cancel := context.WithCancel(context.Background())
	return &agySession{
		opts:          opts,
		events:        newEventQueue(),
		toolNames:     make(map[string]string),
		pending:       make(map[string]*agyPendingInteraction),
		sessionCtx:    ctx,
		sessionCancel: cancel,
	}
}

func newAGYSessionWithTransport(opts LaunchOptions, r io.ReadCloser, w io.WriteCloser) *agySession {
	s := newAGYSession(opts)
	s.customR = r
	s.customW = w
	return s
}

func agyLaunchArgs(opts LaunchOptions) []string {
	args := []string{"acp", "--stdio"}
	if dir := strings.TrimSpace(opts.ExtraEnv["AGY_ACP_APP_DATA_DIR"]); dir != "" {
		args = append(args, "--app-data-dir", dir)
	}
	return args
}

func agyLaunchEnv(opts LaunchOptions) map[string]string {
	env := make(map[string]string, len(opts.ExtraEnv)+5)
	for k, v := range opts.ExtraEnv {
		env[k] = v
	}
	if _, ok := env["AGY_CLI_DISABLE_AUTO_UPDATE"]; !ok {
		env["AGY_CLI_DISABLE_AUTO_UPDATE"] = "true"
	}
	if v := strings.TrimSpace(opts.GatewayURL); v != "" {
		env["AGY_LLM_GATEWAY_URL"] = v
	}
	if v := strings.TrimSpace(opts.GatewayWire); v != "" {
		env["AGY_LLM_GATEWAY_WIRE_PROTOCOL"] = v
	}
	if v := strings.TrimSpace(opts.Model); v != "" {
		env["AGY_ACP_DEFAULT_MODEL"] = v
	}
	if v := strings.TrimSpace(opts.GatewayModels); v != "" {
		env["AGY_LLM_GATEWAY_MODELS"] = v
	}
	return env
}

func mapAGYMode(mode string, availableModes []string) string {
	norm := strings.ToLower(strings.TrimSpace(mode))
	hasMode := func(want string) bool {
		for _, m := range availableModes {
			if strings.EqualFold(strings.TrimSpace(m), want) {
				return true
			}
		}
		return false
	}
	switch norm {
	case "":
		return ""
	case "auto", "bypass", "yolo":
		if hasMode("auto") {
			return "auto"
		}
		return "accept-edits"
	case "accept-edits", "accept_edits":
		return "accept-edits"
	case "plan":
		return "plan"
	case "default":
		return "default"
	default:
		return strings.TrimSpace(mode)
	}
}

func (s *agySession) isAutoMode() bool {
	switch strings.ToLower(strings.TrimSpace(s.opts.Mode)) {
	case "auto", "bypass", "yolo":
		return true
	default:
		return false
	}
}

func (s *agySession) Start(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", ErrConnClosed
	}
	if s.started {
		sid := s.sessionID
		s.mu.Unlock()
		return sid, nil
	}
	s.mu.Unlock()

	targetEnv := effectiveEnv(s.opts.Env)
	var targetWorkDir string
	if strings.TrimSpace(s.opts.WorkDir) != "" {
		var err error
		targetWorkDir, err = envscan.TranslatePathForEnv(s.opts.WorkDir, targetEnv)
		if err != nil {
			return "", fmt.Errorf("agentrpc(agy): translate workdir: %w", err)
		}
	}

	var (
		proc *managedProc
		r    io.ReadCloser
		w    io.WriteCloser
	)
	if s.customR != nil && s.customW != nil {
		r = s.customR
		w = s.customW
	} else {
		bin := strings.TrimSpace(s.opts.BinaryPath)
		if bin == "" {
			bin = discoverBinary(targetEnv, HarnessAGY)
		}
		if bin == "" {
			bin = "agy"
		}
		var err error
		proc, err = startProcess(ctx, targetEnv, s.opts.WorkDir, bin, agyLaunchArgs(s.opts), agyLaunchEnv(s.opts))
		if err != nil {
			return "", fmt.Errorf("agentrpc(agy): %w", err)
		}
		r = proc.stdout
		w = proc.stdin
	}

	s.mu.Lock()
	s.proc = proc
	s.mu.Unlock()

	conn := newRPCConn(r, w, true, s.handleNotification, s.handleServerRequest, s.handleDisconnect)

	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()

	fail := func(err error) (string, error) {
		stderr := ""
		if proc != nil {
			stderr = proc.stderrTail()
		}
		_ = s.Close()
		if stderr != "" {
			return "", fmt.Errorf("agentrpc(agy): %w (stderr: %s)", err, stderr)
		}
		return "", fmt.Errorf("agentrpc(agy): %w", err)
	}

	initParams := map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]any{
				"readTextFile":  false,
				"writeTextFile": false,
			},
			"elicitation": map[string]any{
				"form": map[string]any{},
			},
		},
		"clientInfo": map[string]any{
			"name":    "agent_deck",
			"version": "1",
		},
	}
	if err := conn.Call(ctx, "initialize", initParams, nil); err != nil {
		return fail(fmt.Errorf("initialize: %w", err))
	}

	sid, availModes, err := s.openOrResumeSession(ctx, conn, targetWorkDir)
	if err != nil {
		return fail(err)
	}

	s.mu.Lock()
	s.sessionID = sid
	s.mu.Unlock()

	if mappedMode := mapAGYMode(s.opts.Mode, availModes); mappedMode != "" {
		if err := conn.Call(ctx, "session/set_mode", map[string]any{
			"sessionId": sid,
			"modeId":    mappedMode,
		}, nil); err != nil && isFatalSessionError(err) {
			return fail(fmt.Errorf("session/set_mode: %w", err))
		}
	}
	if model := strings.TrimSpace(s.opts.Model); model != "" {
		if err := conn.Call(ctx, "session/set_config_option", map[string]any{
			"sessionId": sid,
			"configId":  "model",
			"value":     model,
		}, nil); err != nil && isFatalSessionError(err) {
			return fail(fmt.Errorf("session/set_config_option(model): %w", err))
		}
	}
	if effort := strings.TrimSpace(s.opts.Effort); effort != "" {
		if err := conn.Call(ctx, "session/set_config_option", map[string]any{
			"sessionId": sid,
			"configId":  "thought_level",
			"value":     effort,
		}, nil); err != nil && isFatalSessionError(err) {
			return fail(fmt.Errorf("session/set_config_option(thought_level): %w", err))
		}
	}

	s.mu.Lock()
	s.started = true
	s.mu.Unlock()

	s.events.emit(Event{
		Kind:      EventSessionReady,
		SessionID: sid,
		At:        time.Now(),
	})
	return sid, nil
}

func (s *agySession) openOrResumeSession(ctx context.Context, conn *rpcConn, targetWorkDir string) (string, []string, error) {
	type sessionModeEntry struct {
		ID string `json:"id"`
	}
	type sessionModes struct {
		AvailableModes []sessionModeEntry `json:"availableModes"`
	}
	type sessionResp struct {
		SessionID string        `json:"sessionId"`
		Modes     *sessionModes `json:"modes,omitempty"`
	}
	extractModes := func(r sessionResp) []string {
		if r.Modes == nil {
			return nil
		}
		out := make([]string, 0, len(r.Modes.AvailableModes))
		for _, m := range r.Modes.AvailableModes {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, id)
			}
		}
		return out
	}

	if resumeID := strings.TrimSpace(s.opts.ResumeSessionID); resumeID != "" {
		var resp sessionResp
		err := conn.Call(ctx, "session/resume", map[string]any{
			"sessionId": resumeID,
			"cwd":       targetWorkDir,
		}, &resp)
		if err == nil {
			if resp.SessionID != "" {
				return resp.SessionID, extractModes(resp), nil
			}
			return resumeID, extractModes(resp), nil
		}
		if isFatalSessionError(err) {
			return "", nil, fmt.Errorf("session/resume: %w", err)
		}

		resp = sessionResp{}
		err = conn.Call(ctx, "session/load", map[string]any{
			"sessionId":  resumeID,
			"cwd":        targetWorkDir,
			"mcpServers": []any{},
		}, &resp)
		if err == nil {
			if resp.SessionID != "" {
				return resp.SessionID, extractModes(resp), nil
			}
			return resumeID, extractModes(resp), nil
		}
		if isFatalSessionError(err) {
			return "", nil, fmt.Errorf("session/load: %w", err)
		}
	}

	var resp sessionResp
	if err := conn.Call(ctx, "session/new", map[string]any{
		"cwd":        targetWorkDir,
		"mcpServers": []any{},
	}, &resp); err != nil {
		return "", nil, fmt.Errorf("session/new: %w", err)
	}
	if strings.TrimSpace(resp.SessionID) == "" {
		return "", nil, errors.New("session/new returned empty sessionId")
	}
	return resp.SessionID, extractModes(resp), nil
}

func (s *agySession) SendPrompt(ctx context.Context, opts PromptOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	s.mu.Lock()
	if s.closed || s.disconnected || !s.started || s.conn == nil {
		s.mu.Unlock()
		return "", ErrConnClosed
	}
	conn := s.conn
	sid := s.sessionID
	isFirst := !s.firstPromptSent
	s.firstPromptSent = true

	var turnID string
	isSteer := opts.Steer && s.activePrompts > 0 && s.activeTurnID != ""
	if isSteer {
		turnID = s.activeTurnID
	} else {
		turnID = fmt.Sprintf("agy-turn-%d", s.turnSeq.Add(1))
		s.activeTurnID = turnID
		s.turnSawText = false
	}
	s.activePrompts++
	s.mu.Unlock()

	blocks := make([]map[string]any, 0, 2)
	if isFirst && strings.TrimSpace(s.opts.SystemPrompt) != "" {
		blocks = append(blocks, map[string]any{
			"type": "text",
			"text": strings.TrimSpace(s.opts.SystemPrompt),
		})
	}
	blocks = append(blocks, map[string]any{
		"type": "text",
		"text": opts.Text,
	})

	if !isSteer {
		s.events.emit(Event{
			Kind:      EventTurnStarted,
			TurnID:    turnID,
			SessionID: sid,
			At:        time.Now(),
		})
	}

	params := map[string]any{
		"sessionId": sid,
		"prompt":    blocks,
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var resp struct {
			StopReason string `json:"stopReason"`
		}
		err := conn.Call(s.sessionCtx, "session/prompt", params, &resp)

		s.mu.Lock()
		closed := s.closed || s.disconnected
		if s.activePrompts > 0 {
			s.activePrompts--
		}
		remaining := s.activePrompts
		sawText := s.turnSawText
		if remaining == 0 && s.activeTurnID == turnID {
			s.activeTurnID = ""
		}
		s.mu.Unlock()

		if closed {
			return
		}

		if isSteer && remaining > 0 {
			if err != nil && !errors.Is(err, context.Canceled) {
				s.events.emit(Event{
					Kind:      EventError,
					TurnID:    turnID,
					SessionID: sid,
					ErrorCode: "steer_error",
					ErrorMsg:  err.Error(),
					At:        time.Now(),
				})
			}
			return
		}

		errCode, errMsg := s.diagnosePromptOutcome(sid, err, resp.StopReason, sawText)
		if errCode != "" && errCode != "cancelled" {
			s.events.emit(Event{
				Kind:      EventError,
				TurnID:    turnID,
				SessionID: sid,
				ErrorCode: errCode,
				ErrorMsg:  errMsg,
				At:        time.Now(),
			})
		}

		var stopReason string
		if err != nil {
			if errCode == "cancelled" {
				stopReason = "cancelled"
			} else {
				stopReason = "error"
			}
		} else {
			stopReason = strings.TrimSpace(resp.StopReason)
			if stopReason == "" {
				if errCode != "" {
					stopReason = "error"
				} else {
					stopReason = "end_turn"
				}
			}
		}
		s.events.emit(Event{
			Kind:       EventTurnDone,
			TurnID:     turnID,
			SessionID:  sid,
			StopReason: stopReason,
			ErrorCode:  errCode,
			ErrorMsg:   errMsg,
			At:         time.Now(),
		})
	}()

	return turnID, nil
}

func (s *agySession) diagnosePromptOutcome(sid string, promptErr error, stopReason string, sawText bool) (errCode, errMsg string) {
	if promptErr != nil {
		errMsg = firstNonEmptyStr(strings.TrimSpace(promptErr.Error()), "agy prompt failed")
		if isPromptCancelledError(promptErr) {
			errCode = "cancelled"
		} else {
			is429, isQuota := classifyAGYErrorText(errMsg)
			if isQuota {
				errCode = "quota_exhausted"
			} else if is429 {
				errCode = "compaction_429"
			} else {
				errCode = "prompt_failed"
			}
		}
	}

	// Inspect the trajectory transcript when an error occurs or the turn yielded no text output.
	if (promptErr != nil || !sawText) && errCode != "cancelled" && strings.TrimSpace(s.opts.Env.HomeDir) != "" && sid != "" {
		if diag, derr := DiagnoseAGYTrajectory(s.opts.Env, sid); derr == nil {
			if diag.QuotaExhausted {
				errCode = "quota_exhausted"
				errMsg = firstNonEmptyStr(strings.TrimSpace(diag.LastError), errMsg, "quota exhausted")
			} else if diag.Is429Locked {
				errCode = "compaction_429"
				errMsg = firstNonEmptyStr(strings.TrimSpace(diag.LastError), errMsg, "compaction 429 locked")
			} else if promptErr != nil && diag.LastError != "" && errMsg == "" {
				errMsg = diag.LastError
			}
		}
	}

	if promptErr == nil && errCode == "" {
		sr := strings.ToLower(strings.TrimSpace(stopReason))
		if sr == "error" || sr == "failed" {
			errCode = "prompt_failed"
			errMsg = "agy prompt failed"
		}
	}
	return errCode, errMsg
}

func isPromptCancelledError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	var rerr *rpcError
	if errors.As(err, &rerr) && rerr.Code == -32800 {
		return true
	}
	return false
}

func (s *agySession) CancelTurn(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	conn := s.conn
	sid := s.sessionID
	closed := s.closed || s.disconnected
	s.mu.Unlock()
	if closed || conn == nil || sid == "" {
		return nil
	}
	return conn.Notify("session/cancel", map[string]any{"sessionId": sid})
}

func (s *agySession) ReplyInteraction(ctx context.Context, reqID string, reply InteractionReply) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	if s.closed || s.disconnected {
		s.mu.Unlock()
		return ErrConnClosed
	}
	p, ok := s.pending[reqID]
	if ok {
		delete(s.pending, reqID)
	}
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("agentrpc(agy): interaction %q is not pending", reqID)
	}
	p.replyCh <- reply
	return nil
}

func (s *agySession) Events() <-chan Event    { return s.events.ch() }
func (s *agySession) Env() envscan.Environment { return s.opts.Env }
func (s *agySession) Harness() HarnessKind    { return HarnessAGY }

func (s *agySession) NativeSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

func (s *agySession) Close() error {
	var retErr error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		conn := s.conn
		proc := s.proc
		s.pending = make(map[string]*agyPendingInteraction)
		s.mu.Unlock()

		s.sessionCancel()
		if conn != nil {
			_ = conn.CloseWrite()
		}
		if proc != nil {
			if err := proc.close(); err != nil && retErr == nil {
				retErr = err
			}
		}
		if conn != nil {
			if err := conn.Close(); err != nil && retErr == nil && proc == nil {
				retErr = err
			}
		}
		s.wg.Wait()
		s.events.closeAbort()
	})
	return retErr
}

func (s *agySession) handleDisconnect(err error) {
	s.mu.Lock()
	if s.closed || s.disconnected {
		s.mu.Unlock()
		return
	}
	s.disconnected = true
	started := s.started
	sid := s.sessionID
	turnID := s.activeTurnID
	s.activeTurnID = ""
	s.activePrompts = 0
	s.pending = make(map[string]*agyPendingInteraction)
	proc := s.proc
	s.mu.Unlock()

	s.sessionCancel()
	if !started {
		return
	}

	now := time.Now()
	msg := formatDisconnectError("agy", err, proc)
	s.events.emit(Event{
		Kind:      EventError,
		TurnID:    turnID,
		SessionID: sid,
		ErrorCode: "process_exited",
		ErrorMsg:  msg,
		At:        now,
	})
	if turnID != "" {
		s.events.emit(Event{
			Kind:       EventTurnDone,
			TurnID:     turnID,
			SessionID:  sid,
			StopReason: "error",
			ErrorCode:  "process_exited",
			ErrorMsg:   msg,
			At:         now,
		})
	}
}

func (s *agySession) handleNotification(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var payload struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			Content       json.RawMessage `json:"content"`
			ToolCallID    string          `json:"toolCallId"`
			Title         string          `json:"title"`
			Kind          string          `json:"kind"`
			Status        string          `json:"status"`
			RawInput      json.RawMessage `json:"rawInput"`
			RawOutput     json.RawMessage `json:"rawOutput"`
			ToolOutput    json.RawMessage `json:"output"`
			Entries       []struct {
				Content  string `json:"content"`
				Status   string `json:"status"`
				Priority string `json:"priority"`
			} `json:"entries"`
			Used         int64 `json:"used"`
			Size         int64 `json:"size"`
			InputTokens  int64 `json:"inputTokens"`
			OutputTokens int64 `json:"outputTokens"`
			Usage        *struct {
				InputTokens  int64 `json:"inputTokens"`
				OutputTokens int64 `json:"outputTokens"`
			} `json:"usage"`
		} `json:"update"`
	}
	if err := json.Unmarshal(params, &payload); err != nil {
		return
	}

	s.mu.Lock()
	sid := s.sessionID
	if sid == "" {
		sid = payload.SessionID
	} else if payload.SessionID != "" && payload.SessionID != sid {
		s.mu.Unlock()
		return
	}
	turnID := s.activeTurnID
	s.mu.Unlock()

	now := time.Now()
	u := payload.Update
	switch u.SessionUpdate {
	case "agent_message_chunk":
		text := extractACPContentText(u.Content)
		if text == "" {
			return
		}
		s.mu.Lock()
		s.turnSawText = true
		s.mu.Unlock()
		s.events.emit(Event{
			Kind:      EventTextDelta,
			TurnID:    turnID,
			SessionID: sid,
			Text:      text,
			At:        now,
		})

	case "agent_thought_chunk":
		text := extractACPContentText(u.Content)
		if text == "" {
			return
		}
		s.events.emit(Event{
			Kind:      EventThinkingDelta,
			TurnID:    turnID,
			SessionID: sid,
			Text:      text,
			At:        now,
		})

	case "tool_call":
		name := firstNonEmptyStr(u.Title, u.Kind, "tool")
		if u.ToolCallID != "" {
			s.mu.Lock()
			s.toolNames[u.ToolCallID] = name
			s.mu.Unlock()
		}
		toolInput := compactJSONString(u.RawInput)
		toolOutput := firstNonEmptyStr(compactJSONString(u.RawOutput), compactJSONString(u.ToolOutput), extractACPContentText(u.Content))
		status := strings.ToLower(strings.TrimSpace(u.Status))
		s.events.emit(Event{
			Kind:       EventToolStart,
			TurnID:     turnID,
			SessionID:  sid,
			ToolID:     u.ToolCallID,
			ToolName:   name,
			ToolInput:  toolInput,
			ToolOutput: toolOutput,
			ToolStatus: firstNonEmptyStr(status, "running"),
			At:         now,
		})
		if isTerminalToolStatus(status) {
			s.events.emit(Event{
				Kind:       EventToolDone,
				TurnID:     turnID,
				SessionID:  sid,
				ToolID:     u.ToolCallID,
				ToolName:   name,
				ToolOutput: toolOutput,
				ToolStatus: status,
				At:         now,
			})
		}

	case "tool_call_update":
		s.mu.Lock()
		knownName := s.toolNames[u.ToolCallID]
		name := firstNonEmptyStr(u.Title, knownName, u.Kind, "tool")
		if u.ToolCallID != "" && name != "" {
			s.toolNames[u.ToolCallID] = name
		}
		s.mu.Unlock()
		toolOutput := firstNonEmptyStr(compactJSONString(u.RawOutput), compactJSONString(u.ToolOutput), extractACPContentText(u.Content))
		status := strings.ToLower(strings.TrimSpace(u.Status))
		kind := EventToolUpdate
		if isTerminalToolStatus(status) {
			kind = EventToolDone
		}
		s.events.emit(Event{
			Kind:       kind,
			TurnID:     turnID,
			SessionID:  sid,
			ToolID:     u.ToolCallID,
			ToolName:   name,
			ToolInput:  compactJSONString(u.RawInput),
			ToolOutput: toolOutput,
			ToolStatus: status,
			At:         now,
		})

	case "plan":
		var lines []string
		for _, e := range u.Entries {
			st := firstNonEmptyStr(e.Status, "pending")
			lines = append(lines, fmt.Sprintf("[%s] %s", st, e.Content))
		}
		s.events.emit(Event{
			Kind:      EventPlanUpdate,
			TurnID:    turnID,
			SessionID: sid,
			Text:      strings.Join(lines, "\n"),
			At:        now,
		})

	case "usage_update":
		inTok := u.InputTokens
		outTok := u.OutputTokens
		if u.Usage != nil {
			if inTok == 0 {
				inTok = u.Usage.InputTokens
			}
			if outTok == 0 {
				outTok = u.Usage.OutputTokens
			}
		}
		if inTok == 0 && u.Used > 0 {
			inTok = u.Used
		}
		s.events.emit(Event{
			Kind:         EventUsage,
			TurnID:       turnID,
			SessionID:    sid,
			InputTokens:  inTok,
			OutputTokens: outTok,
			At:           now,
		})
	}
}

func (s *agySession) handleServerRequest(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) (any, error) {
	switch method {
	case "session/request_permission":
		return s.handlePermissionRequest(ctx, id, params)
	case "elicitation/create":
		return s.handleElicitationRequest(ctx, id, params)
	default:
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("unsupported ACP client method: %s", method)}
	}
}

func (s *agySession) handlePermissionRequest(ctx context.Context, id json.RawMessage, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			RawInput   json.RawMessage `json:"rawInput"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}

	isQuestion := strings.HasPrefix(p.ToolCall.ToolCallID, "interaction_")
	if !isQuestion && s.isAutoMode() {
		for _, opt := range p.Options {
			if opt.Kind == "allow_once" {
				return map[string]any{
					"outcome": map[string]any{
						"outcome":  "selected",
						"optionId": opt.OptionID,
					},
				}, nil
			}
		}
		for _, opt := range p.Options {
			if strings.Contains(strings.ToLower(opt.OptionID), "allow") {
				return map[string]any{
					"outcome": map[string]any{
						"outcome":  "selected",
						"optionId": opt.OptionID,
					},
				}, nil
			}
		}
	}

	reqID := canonicalReqID(id)
	if reqID == "" {
		reqID = fmt.Sprintf("agy-perm-%d", s.reqSeq.Add(1))
	}

	kind := InteractionApproval
	defaultTitle := "Permission required"
	if isQuestion {
		kind = InteractionQuestion
		defaultTitle = "Question"
	}

	options := make([]InteractionOption, 0, len(p.Options))
	for _, opt := range p.Options {
		optKind := opt.Kind
		if isQuestion && optKind == "" {
			optKind = "choice"
		}
		options = append(options, InteractionOption{
			ID:    opt.OptionID,
			Label: firstNonEmptyStr(opt.Name, opt.OptionID),
			Kind:  optKind,
		})
	}

	req := InteractionRequest{
		ID:          reqID,
		Kind:        kind,
		Title:       firstNonEmptyStr(p.ToolCall.Title, defaultTitle),
		Description: extractRawInputDescription(p.ToolCall.RawInput),
		ToolName:    firstNonEmptyStr(p.ToolCall.Kind, p.ToolCall.Title),
		Options:     options,
	}

	reply, ok := s.waitInteraction(ctx, req)
	if !ok {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}

	chosen := reply.OptionID
	if chosen == "" && len(reply.OptionIDs) > 0 {
		chosen = reply.OptionIDs[0]
	}
	if chosen == "" {
		if reply.Approved {
			for _, opt := range p.Options {
				if opt.Kind == "allow_once" || opt.Kind == "allow_always" {
					chosen = opt.OptionID
					break
				}
			}
		} else {
			for _, opt := range p.Options {
				if opt.Kind == "reject_once" || opt.Kind == "reject_always" {
					chosen = opt.OptionID
					break
				}
			}
		}
	}
	if chosen == "" {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
	return map[string]any{
		"outcome": map[string]any{
			"outcome":  "selected",
			"optionId": chosen,
		},
	}, nil
}

func (s *agySession) handleElicitationRequest(ctx context.Context, id json.RawMessage, params json.RawMessage) (any, error) {
	var p struct {
		Mode            string `json:"mode"`
		Message         string `json:"message"`
		RequestedSchema struct {
			Properties map[string]map[string]any `json:"properties"`
			Required   []string                  `json:"required"`
		} `json:"requestedSchema"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return map[string]any{"action": "cancel"}, nil
	}

	reqID := canonicalReqID(id)
	if reqID == "" {
		reqID = fmt.Sprintf("agy-elicit-%d", s.reqSeq.Add(1))
	}

	questions := parseElicitationQuestions(
		p.RequestedSchema.Properties,
		p.RequestedSchema.Required,
	)

	var (
		propDesc      string
		options       []InteractionOption
		multiSelect   bool
		allowFreeText = true
	)
	if len(questions) > 0 {
		q0 := questions[0]
		prop0 := p.RequestedSchema.Properties[q0.ID]
		propDesc = firstNonEmptyStr(jsonString(prop0["description"]), jsonString(prop0["title"]))
		options = q0.Options
		multiSelect = q0.MultiSelect
		allowFreeText = q0.AllowFreeText
	}

	req := InteractionRequest{
		ID:            reqID,
		Kind:          InteractionQuestion,
		Title:         firstNonEmptyStr(p.Message, "Input requested"),
		Description:   propDesc,
		Options:       options,
		Questions:     questions,
		MultiSelect:   multiSelect,
		AllowFreeText: allowFreeText,
	}

	reply, ok := s.waitInteraction(ctx, req)
	if !ok {
		return map[string]any{"action": "cancel"}, nil
	}
	if !reply.Approved && reply.OptionID == "" && len(reply.OptionIDs) == 0 && strings.TrimSpace(reply.Text) == "" && !hasNonEmptyAnswers(reply.Answers) {
		return map[string]any{"action": "decline"}, nil
	}

	content := make(map[string]any, len(questions))
	for _, q := range questions {
		var (
			ans InteractionAnswer
			has bool
		)
		if len(reply.Answers) > 0 {
			ans, has = reply.Answers[q.ID]
		} else if len(questions) == 1 {
			ans = InteractionAnswer{
				OptionID:  reply.OptionID,
				OptionIDs: reply.OptionIDs,
				Text:      reply.Text,
			}
			has = true
		}
		if !has {
			continue
		}
		if q.MultiSelect {
			vals := append([]string(nil), ans.OptionIDs...)
			if len(vals) == 0 && ans.OptionID != "" {
				vals = []string{ans.OptionID}
			}
			if len(vals) == 0 && strings.TrimSpace(ans.Text) != "" {
				vals = []string{ans.Text}
			}
			if len(vals) > 0 {
				content[q.ID] = vals
			}
		} else if ans.OptionID != "" {
			content[q.ID] = ans.OptionID
		} else if len(ans.OptionIDs) > 0 {
			content[q.ID] = ans.OptionIDs[0]
		} else if strings.TrimSpace(ans.Text) != "" {
			content[q.ID] = ans.Text
		}
	}
	return map[string]any{
		"action":  "accept",
		"content": content,
	}, nil
}

func (s *agySession) waitInteraction(ctx context.Context, req InteractionRequest) (InteractionReply, bool) {
	pending := &agyPendingInteraction{replyCh: make(chan InteractionReply, 1)}

	s.mu.Lock()
	if s.closed || s.disconnected {
		s.mu.Unlock()
		return InteractionReply{}, false
	}
	s.pending[req.ID] = pending
	sid := s.sessionID
	turnID := s.activeTurnID
	s.mu.Unlock()

	reqCopy := req
	s.events.emit(Event{
		Kind:        EventInteractionRequest,
		TurnID:      turnID,
		SessionID:   sid,
		Interaction: &reqCopy,
		At:          time.Now(),
	})

	select {
	case reply := <-pending.replyCh:
		return reply, true
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, req.ID)
		s.mu.Unlock()
		return InteractionReply{}, false
	case <-s.sessionCtx.Done():
		s.mu.Lock()
		delete(s.pending, req.ID)
		s.mu.Unlock()
		return InteractionReply{}, false
	}
}

func hasNonEmptyAnswers(answers map[string]InteractionAnswer) bool {
	for _, a := range answers {
		if a.OptionID != "" || len(a.OptionIDs) > 0 || strings.TrimSpace(a.Text) != "" {
			return true
		}
	}
	return false
}

func parseElicitationQuestions(
	props map[string]map[string]any,
	required []string,
) []InteractionQuestionItem {
	if len(props) == 0 {
		return nil
	}

	seen := make(map[string]bool, len(props))
	ordered := make([]string, 0, len(props))
	for _, r := range required {
		if _, ok := props[r]; ok && !seen[r] {
			seen[r] = true
			ordered = append(ordered, r)
		}
	}
	rest := make([]string, 0, len(props)-len(ordered))
	for k := range props {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	ordered = append(ordered, rest...)

	questions := make([]InteractionQuestionItem, 0, len(ordered))
	for _, propName := range ordered {
		prop := props[propName]
		title := strings.TrimSpace(jsonString(prop["title"]))
		desc := strings.TrimSpace(jsonString(prop["description"]))
		propType := strings.ToLower(strings.TrimSpace(jsonString(prop["type"])))

		var (
			options     []InteractionOption
			multiSelect bool
		)
		if propType == "array" {
			multiSelect = true
			if items, ok := prop["items"].(map[string]any); ok {
				options = extractSchemaOptions(items)
			}
		} else {
			options = extractSchemaOptions(prop)
		}

		questions = append(questions, InteractionQuestionItem{
			ID:            propName,
			Header:        title,
			Question:      firstNonEmptyStr(title, desc, propName),
			Options:       options,
			MultiSelect:   multiSelect,
			AllowFreeText: len(options) == 0,
		})
	}
	return questions
}

func extractSchemaOptions(schema map[string]any) []InteractionOption {
	if schema == nil {
		return nil
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		if rawList, ok := schema[key].([]any); ok && len(rawList) > 0 {
			out := make([]InteractionOption, 0, len(rawList))
			for _, item := range rawList {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				val := jsonString(m["const"])
				if val == "" {
					continue
				}
				out = append(out, InteractionOption{
					ID:          val,
					Label:       firstNonEmptyStr(jsonString(m["title"]), val),
					Description: jsonString(m["description"]),
					Kind:        "choice",
				})
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	if rawEnum, ok := schema["enum"].([]any); ok && len(rawEnum) > 0 {
		out := make([]InteractionOption, 0, len(rawEnum))
		for _, item := range rawEnum {
			if val, ok := item.(string); ok && val != "" {
				out = append(out, InteractionOption{
					ID:    val,
					Label: val,
					Kind:  "choice",
				})
			}
		}
		return out
	}
	return nil
}

func extractRawInputDescription(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil && len(m) > 0 {
		for _, key := range []string{"question", "description", "command", "CommandLine", "prompt", "message", "path"} {
			if v := strings.TrimSpace(jsonString(m[key])); v != "" {
				return v
			}
		}
	}
	return compactJSONString(raw)
}

func isTerminalToolStatus(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "canceled", "error", "done":
		return true
	default:
		return false
	}
}

func isFatalSessionError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrConnClosed)
}

func extractACPContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var single struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &single) == nil && single.Text != "" {
		return single.Text
	}
	var items []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &items) == nil && len(items) > 0 {
		var parts []string
		for _, it := range items {
			if it.Text != "" {
				parts = append(parts, it.Text)
			} else if it.Content != nil && it.Content.Text != "" {
				parts = append(parts, it.Content.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
