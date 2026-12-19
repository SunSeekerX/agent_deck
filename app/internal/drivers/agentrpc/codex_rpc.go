package agentrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	envscan "agent_deck/internal/core/env"
)

var _ SessionClient = (*codexSession)(nil)

type codexPendingInteraction struct {
	replyCh chan InteractionReply
}

type codexSession struct {
	opts LaunchOptions

	// Optional injected transport for in-memory testing.
	customR io.ReadCloser
	customW io.WriteCloser

	events *eventQueue

	mu             sync.Mutex
	proc           *managedProc
	conn           *rpcConn
	started        bool
	closed         bool
	disconnected   bool
	threadID       string
	activeTurnID   string
	completedTurns map[string]bool
	streamedItems  map[string]bool
	pending        map[string]*codexPendingInteraction

	reqSeq atomic.Int64

	sessionCtx    context.Context
	sessionCancel context.CancelFunc
	closeOnce     sync.Once
}

func newCodexSession(opts LaunchOptions) *codexSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &codexSession{
		opts:           opts,
		events:         newEventQueue(),
		completedTurns: make(map[string]bool),
		streamedItems:  make(map[string]bool),
		pending:        make(map[string]*codexPendingInteraction),
		sessionCtx:     ctx,
		sessionCancel:  cancel,
	}
}

func newCodexSessionWithTransport(opts LaunchOptions, r io.ReadCloser, w io.WriteCloser) *codexSession {
	s := newCodexSession(opts)
	s.customR = r
	s.customW = w
	return s
}

func codexLaunchArgs(opts LaunchOptions) []string {
	args := []string{
		"app-server",
		"--listen", "stdio://",
		"-c", "thread_unload_delay_secs=0",
		"-c", "project_doc_max_bytes=4194304",
	}
	if opts.ReadOnly {
		args = append(args,
			"-c", `sandbox_mode="read-only"`,
			"-c", `approval_policy="never"`,
		)
	}
	return args
}

func (s *codexSession) Start(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", ErrConnClosed
	}
	if s.started {
		tid := s.threadID
		s.mu.Unlock()
		return tid, nil
	}
	s.mu.Unlock()

	targetEnv := effectiveEnv(s.opts.Env)
	var targetWorkDir string
	if strings.TrimSpace(s.opts.WorkDir) != "" {
		var err error
		targetWorkDir, err = envscan.TranslatePathForEnv(s.opts.WorkDir, targetEnv)
		if err != nil {
			return "", fmt.Errorf("agentrpc(codex): translate workdir: %w", err)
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
			bin = discoverBinary(targetEnv, HarnessCodex)
		}
		if bin == "" {
			bin = "codex"
		}
		var err error
		proc, err = startProcess(ctx, targetEnv, s.opts.WorkDir, bin, codexLaunchArgs(s.opts), s.opts.ExtraEnv)
		if err != nil {
			return "", fmt.Errorf("agentrpc(codex): %w", err)
		}
		r = proc.stdout
		w = proc.stdin
	}

	s.mu.Lock()
	s.proc = proc
	s.mu.Unlock()

	// Codex app-server uses versionless NDJSON JSON-RPC frames; rpcConn accepts both.
	conn := newRPCConn(r, w, false, s.handleNotification, s.handleServerRequest, s.handleDisconnect)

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
			return "", fmt.Errorf("agentrpc(codex): %w (stderr: %s)", err, stderr)
		}
		return "", fmt.Errorf("agentrpc(codex): %w", err)
	}

	initParams := map[string]any{
		"clientInfo": map[string]any{
			"name":    "agent_deck",
			"version": "1",
		},
		"capabilities": map[string]any{
			"experimentalApi": true,
		},
	}
	if err := conn.Call(ctx, "initialize", initParams, nil); err != nil {
		return fail(fmt.Errorf("initialize: %w", err))
	}
	if err := conn.Notify("initialized", nil); err != nil {
		return fail(fmt.Errorf("initialized: %w", err))
	}

	tid, err := s.openOrResumeThread(ctx, conn, targetWorkDir)
	if err != nil {
		return fail(err)
	}

	s.mu.Lock()
	s.threadID = tid
	s.started = true
	s.mu.Unlock()

	s.events.emit(Event{
		Kind:      EventSessionReady,
		SessionID: tid,
		At:        time.Now(),
	})
	return tid, nil
}

func (s *codexSession) openOrResumeThread(ctx context.Context, conn *rpcConn, targetWorkDir string) (string, error) {
	if resumeID := strings.TrimSpace(s.opts.ResumeSessionID); resumeID != "" {
		resumeParams := map[string]any{
			"threadId":     resumeID,
			"excludeTurns": true,
		}
		if targetWorkDir != "" {
			resumeParams["cwd"] = targetWorkDir
		}
		if model := strings.TrimSpace(s.opts.Model); model != "" {
			resumeParams["model"] = model
		}
		if s.opts.ReadOnly {
			resumeParams["sandbox"] = "read-only"
			resumeParams["approvalPolicy"] = "never"
		}
		if effort := strings.TrimSpace(s.opts.Effort); effort != "" {
			resumeParams["config"] = map[string]any{"model_reasoning_effort": effort}
		}

		var raw json.RawMessage
		err := conn.Call(ctx, "thread/resume", resumeParams, &raw)
		if err == nil {
			if tid := extractCodexThreadID(raw); tid != "" {
				return tid, nil
			}
			return resumeID, nil
		}
		if isFatalSessionError(err) {
			return "", fmt.Errorf("thread/resume: %w", err)
		}
	}

	startParams := map[string]any{}
	if targetWorkDir != "" {
		startParams["cwd"] = targetWorkDir
	}
	if model := strings.TrimSpace(s.opts.Model); model != "" {
		startParams["model"] = model
	}
	if s.opts.ReadOnly {
		startParams["sandbox"] = "read-only"
		startParams["approvalPolicy"] = "never"
	} else if policy := mapCodexApprovalPolicy(s.opts.Mode); policy != "" {
		startParams["approvalPolicy"] = policy
	}
	if sysPrompt := strings.TrimSpace(s.opts.SystemPrompt); sysPrompt != "" {
		startParams["developerInstructions"] = sysPrompt
	}
	if effort := strings.TrimSpace(s.opts.Effort); effort != "" {
		startParams["config"] = map[string]any{"model_reasoning_effort": effort}
	}

	var raw json.RawMessage
	if err := conn.Call(ctx, "thread/start", startParams, &raw); err != nil {
		return "", fmt.Errorf("thread/start: %w", err)
	}
	tid := extractCodexThreadID(raw)
	if tid == "" {
		return "", errors.New("thread/start returned empty thread id")
	}
	return tid, nil
}

func mapCodexApprovalPolicy(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "auto", "never", "bypass", "yolo":
		return "never"
	case "on-request", "default":
		return "on-request"
	case "untrusted":
		return "untrusted"
	default:
		return ""
	}
}

func (s *codexSession) SendPrompt(ctx context.Context, opts PromptOptions) (string, error) {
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
	tid := s.threadID
	activeTurn := s.activeTurnID
	s.mu.Unlock()

	input := []map[string]any{
		{"type": "text", "text": opts.Text},
	}

	if opts.Steer && activeTurn != "" {
		steerParams := map[string]any{
			"threadId":       tid,
			"expectedTurnId": activeTurn,
			"input":          input,
		}
		if err := conn.Call(ctx, "turn/steer", steerParams, nil); err != nil {
			return "", fmt.Errorf("agentrpc(codex): turn/steer: %w", err)
		}
		return activeTurn, nil
	}

	turnParams := map[string]any{
		"threadId": tid,
		"input":    input,
	}
	if effort := strings.TrimSpace(s.opts.Effort); effort != "" {
		turnParams["effort"] = effort
	}
	if model := strings.TrimSpace(s.opts.Model); model != "" {
		turnParams["model"] = model
	}
	if trimmed := bytes.TrimSpace(opts.OutputSchema); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		turnParams["outputSchema"] = json.RawMessage(trimmed)
	}

	var raw json.RawMessage
	if err := conn.Call(ctx, "turn/start", turnParams, &raw); err != nil {
		return "", fmt.Errorf("agentrpc(codex): turn/start: %w", err)
	}
	turnID := extractCodexTurnID(raw)

	s.mu.Lock()
	if turnID != "" && s.activeTurnID == "" && !s.completedTurns[turnID] {
		s.activeTurnID = turnID
	} else if turnID == "" {
		turnID = s.activeTurnID
	}
	s.mu.Unlock()

	return turnID, nil
}

func (s *codexSession) CancelTurn(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	conn := s.conn
	tid := s.threadID
	turnID := s.activeTurnID
	closed := s.closed || s.disconnected
	s.mu.Unlock()

	if closed || conn == nil || tid == "" || turnID == "" {
		return nil
	}
	return conn.Call(ctx, "turn/interrupt", map[string]any{
		"threadId": tid,
		"turnId":   turnID,
	}, nil)
}

func (s *codexSession) ReplyInteraction(ctx context.Context, reqID string, reply InteractionReply) error {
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
		return fmt.Errorf("agentrpc(codex): interaction %q is not pending", reqID)
	}
	p.replyCh <- reply
	return nil
}

func (s *codexSession) Events() <-chan Event    { return s.events.ch() }
func (s *codexSession) Env() envscan.Environment { return s.opts.Env }
func (s *codexSession) Harness() HarnessKind    { return HarnessCodex }

func (s *codexSession) NativeSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threadID
}

func (s *codexSession) Close() error {
	var retErr error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		conn := s.conn
		proc := s.proc
		s.pending = make(map[string]*codexPendingInteraction)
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
		s.events.closeAbort()
	})
	return retErr
}

func (s *codexSession) handleDisconnect(err error) {
	s.mu.Lock()
	if s.closed || s.disconnected {
		s.mu.Unlock()
		return
	}
	s.disconnected = true
	started := s.started
	tid := s.threadID
	turnID := s.activeTurnID
	s.activeTurnID = ""
	s.pending = make(map[string]*codexPendingInteraction)
	proc := s.proc
	s.mu.Unlock()

	s.sessionCancel()
	if !started {
		return
	}

	now := time.Now()
	msg := formatDisconnectError("codex", err, proc)
	s.events.emit(Event{
		Kind:      EventError,
		TurnID:    turnID,
		SessionID: tid,
		ErrorCode: "process_exited",
		ErrorMsg:  msg,
		At:        now,
	})
	if turnID != "" {
		s.events.emit(Event{
			Kind:       EventTurnDone,
			TurnID:     turnID,
			SessionID:  tid,
			StopReason: "error",
			ErrorCode:  "process_exited",
			ErrorMsg:   msg,
			At:         now,
		})
	}
}

func (s *codexSession) handleNotification(method string, params json.RawMessage) {
	now := time.Now()

	if method == "account/rateLimits/updated" {
		s.handleRateLimitsNotification(params, now)
		return
	}

	var envelope struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	_ = json.Unmarshal(params, &envelope)

	s.mu.Lock()
	tid := s.threadID
	activeTurn := s.activeTurnID
	s.mu.Unlock()

	// Ignore notifications from multiplexed subagent threads.
	if tid != "" && envelope.ThreadID != "" && envelope.ThreadID != tid {
		return
	}
	if tid == "" {
		tid = envelope.ThreadID
	}

	switch method {
	case "turn/started":
		var p struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
			Turn     struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		turnID := firstNonEmptyStr(p.Turn.ID, p.TurnID)
		s.mu.Lock()
		if turnID != "" {
			s.activeTurnID = turnID
		}
		s.streamedItems = make(map[string]bool)
		s.mu.Unlock()
		s.events.emit(Event{
			Kind:      EventTurnStarted,
			TurnID:    turnID,
			SessionID: tid,
			At:        now,
		})

	case "turn/completed":
		s.handleTurnCompleted(params, tid, activeTurn, now)

	case "item/agentMessage/delta":
		var p struct {
			TurnID string `json:"turnId"`
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) != nil || p.Delta == "" {
			return
		}
		if p.ItemID != "" {
			s.mu.Lock()
			s.streamedItems[p.ItemID] = true
			s.mu.Unlock()
		}
		s.events.emit(Event{
			Kind:      EventTextDelta,
			TurnID:    firstNonEmptyStr(p.TurnID, activeTurn),
			SessionID: tid,
			Text:      p.Delta,
			At:        now,
		})

	case "item/reasoning/textDelta", "item/reasoning/summaryTextDelta":
		var p struct {
			TurnID string `json:"turnId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) != nil || p.Delta == "" {
			return
		}
		s.events.emit(Event{
			Kind:      EventThinkingDelta,
			TurnID:    firstNonEmptyStr(p.TurnID, activeTurn),
			SessionID: tid,
			Text:      p.Delta,
			At:        now,
		})

	case "item/commandExecution/outputDelta":
		var p struct {
			TurnID string `json:"turnId"`
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) != nil || p.Delta == "" {
			return
		}
		s.events.emit(Event{
			Kind:       EventToolUpdate,
			TurnID:     firstNonEmptyStr(p.TurnID, activeTurn),
			SessionID:  tid,
			ToolID:     p.ItemID,
			ToolName:   "commandExecution",
			ToolOutput: p.Delta,
			At:         now,
		})

	case "item/started":
		s.handleCodexItem(params, tid, activeTurn, false, now)

	case "item/completed":
		s.handleCodexItem(params, tid, activeTurn, true, now)

	case "turn/plan/updated":
		var p struct {
			TurnID      string `json:"turnId"`
			Explanation string `json:"explanation"`
			Plan        []struct {
				Step   string `json:"step"`
				Status string `json:"status"`
			} `json:"plan"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		var lines []string
		if strings.TrimSpace(p.Explanation) != "" {
			lines = append(lines, strings.TrimSpace(p.Explanation))
		}
		for _, step := range p.Plan {
			lines = append(lines, fmt.Sprintf("[%s] %s", firstNonEmptyStr(step.Status, "pending"), step.Step))
		}
		s.events.emit(Event{
			Kind:      EventPlanUpdate,
			TurnID:    firstNonEmptyStr(p.TurnID, activeTurn),
			SessionID: tid,
			Text:      strings.Join(lines, "\n"),
			At:        now,
		})

	case "thread/tokenUsage/updated":
		var p struct {
			TurnID     string `json:"turnId"`
			TokenUsage struct {
				Last struct {
					InputTokens  int64 `json:"inputTokens"`
					OutputTokens int64 `json:"outputTokens"`
				} `json:"last"`
				Total struct {
					InputTokens  int64 `json:"inputTokens"`
					OutputTokens int64 `json:"outputTokens"`
				} `json:"total"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		inTok := p.TokenUsage.Last.InputTokens
		outTok := p.TokenUsage.Last.OutputTokens
		if inTok == 0 && outTok == 0 {
			inTok = p.TokenUsage.Total.InputTokens
			outTok = p.TokenUsage.Total.OutputTokens
		}
		s.events.emit(Event{
			Kind:         EventUsage,
			TurnID:       firstNonEmptyStr(p.TurnID, activeTurn),
			SessionID:    tid,
			InputTokens:  inTok,
			OutputTokens: outTok,
			At:           now,
		})

	case "error":
		var p struct {
			TurnID    string `json:"turnId"`
			WillRetry bool   `json:"willRetry"`
			Message   string `json:"message"`
			Error     *struct {
				Message        string          `json:"message"`
				CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
			} `json:"error"`
		}
		if json.Unmarshal(params, &p) != nil || p.WillRetry {
			return
		}
		msg := p.Message
		code := "error"
		if p.Error != nil {
			msg = firstNonEmptyStr(p.Error.Message, msg)
			code = firstNonEmptyStr(extractCodexErrorInfo(p.Error.CodexErrorInfo), code)
		}
		if msg != "" {
			s.events.emit(Event{
				Kind:      EventError,
				TurnID:    firstNonEmptyStr(p.TurnID, activeTurn),
				SessionID: tid,
				ErrorCode: code,
				ErrorMsg:  msg,
				At:        now,
			})
		}
	}
}

func (s *codexSession) handleCodexItem(params json.RawMessage, tid, activeTurn string, completed bool, now time.Time) {
	var p struct {
		TurnID string `json:"turnId"`
		Item   struct {
			ID               string          `json:"id"`
			Type             string          `json:"type"`
			Text             string          `json:"text"`
			Status           string          `json:"status"`
			Command          json.RawMessage `json:"command"`
			AggregatedOutput string          `json:"aggregatedOutput"`
			Tool             string          `json:"tool"`
			Server           string          `json:"server"`
			Arguments        json.RawMessage `json:"arguments"`
			Changes          json.RawMessage `json:"changes"`
			Query            string          `json:"query"`
			Error            *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"item"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	turnID := firstNonEmptyStr(p.TurnID, activeTurn)
	item := p.Item

	switch item.Type {
	case "", "userMessage", "reasoning":
		return

	case "agentMessage":
		if completed && item.Text != "" {
			s.mu.Lock()
			alreadyStreamed := item.ID != "" && s.streamedItems[item.ID]
			s.mu.Unlock()
			if !alreadyStreamed {
				s.events.emit(Event{
					Kind:      EventTextDelta,
					TurnID:    turnID,
					SessionID: tid,
					Text:      item.Text,
					At:        now,
				})
			}
		}
		return
	}

	toolName := item.Type
	var toolInput, toolOutput string
	switch item.Type {
	case "commandExecution":
		toolInput = compactJSONString(item.Command)
		toolOutput = item.AggregatedOutput
	case "fileChange":
		toolInput = compactJSONString(item.Changes)
		toolOutput = firstNonEmptyStr(item.Status, "completed")
	case "mcpToolCall":
		toolName = firstNonEmptyStr(item.Tool, "mcpToolCall")
		if item.Server != "" && item.Tool != "" {
			toolName = item.Server + "/" + item.Tool
		}
		toolInput = compactJSONString(item.Arguments)
		if item.Error != nil && item.Error.Message != "" {
			toolOutput = item.Error.Message
		} else {
			toolOutput = item.Status
		}
	default:
		toolInput = firstNonEmptyStr(item.Query, compactJSONString(item.Arguments))
	}

	if !completed {
		s.events.emit(Event{
			Kind:       EventToolStart,
			TurnID:     turnID,
			SessionID:  tid,
			ToolID:     item.ID,
			ToolName:   toolName,
			ToolInput:  toolInput,
			ToolStatus: firstNonEmptyStr(item.Status, "running"),
			At:         now,
		})
		return
	}

	s.events.emit(Event{
		Kind:       EventToolDone,
		TurnID:     turnID,
		SessionID:  tid,
		ToolID:     item.ID,
		ToolName:   toolName,
		ToolInput:  toolInput,
		ToolOutput: toolOutput,
		ToolStatus: firstNonEmptyStr(item.Status, "completed"),
		At:         now,
	})
}

func (s *codexSession) handleTurnCompleted(params json.RawMessage, tid, activeTurn string, now time.Time) {
	var p struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Turn     struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message        string          `json:"message"`
				CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
			} `json:"error"`
		} `json:"turn"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	turnID := firstNonEmptyStr(p.Turn.ID, p.TurnID, activeTurn)
	s.mu.Lock()
	if turnID != "" {
		s.completedTurns[turnID] = true
	}
	if s.activeTurnID == turnID || turnID == "" {
		s.activeTurnID = ""
	}
	s.mu.Unlock()

	statusLower := strings.ToLower(strings.TrimSpace(p.Turn.Status))
	var stopReason string
	switch statusLower {
	case "interrupted":
		stopReason = "interrupted"
	case "failed":
		stopReason = "failed"
	case "completed", "":
		if p.Turn.Error != nil {
			stopReason = "failed"
		} else {
			stopReason = "completed"
		}
	default:
		stopReason = statusLower
	}

	var errCode, errMsg string
	if p.Turn.Error != nil {
		errCode = firstNonEmptyStr(extractCodexErrorInfo(p.Turn.Error.CodexErrorInfo), "turn_failed")
		errMsg = firstNonEmptyStr(strings.TrimSpace(p.Turn.Error.Message), "codex turn failed")
	} else if stopReason == "failed" {
		errCode = "turn_failed"
		errMsg = "codex turn failed"
	}

	if errCode != "" {
		s.events.emit(Event{
			Kind:      EventError,
			TurnID:    turnID,
			SessionID: tid,
			ErrorCode: errCode,
			ErrorMsg:  errMsg,
			At:        now,
		})
	}
	s.events.emit(Event{
		Kind:       EventTurnDone,
		TurnID:     turnID,
		SessionID:  tid,
		StopReason: stopReason,
		ErrorCode:  errCode,
		ErrorMsg:   errMsg,
		At:         now,
	})
}

type codexRateWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	UsedPercentSnake   *float64 `json:"used_percent"`
	Limited            bool     `json:"limited"`
	IsLimited          bool     `json:"isLimited"`
	IsLimitedSnake     bool     `json:"is_limited"`
	Remaining          *float64 `json:"remaining"`
	Limit              *float64 `json:"limit"`
	Status             string   `json:"status"`
	StatusCode         int      `json:"statusCode"`
	StatusCodeSnake    int      `json:"status_code"`
	WindowDurationMins int      `json:"windowDurationMins"`
}

type codexRateLimitSnapshot struct {
	LimitID          string           `json:"limitId"`
	LimitIDSnake     string           `json:"limit_id"`
	Limited          bool             `json:"limited"`
	IsLimited        bool             `json:"isLimited"`
	IsLimitedSnake   bool             `json:"is_limited"`
	UsedPercent      *float64         `json:"usedPercent"`
	UsedPercentSnake *float64         `json:"used_percent"`
	Remaining        *float64         `json:"remaining"`
	Limit            *float64         `json:"limit"`
	Status           string           `json:"status"`
	StatusCode       int              `json:"statusCode"`
	StatusCodeSnake  int              `json:"status_code"`
	Error            json.RawMessage  `json:"error"`
	Message          string           `json:"message"`
	Primary          *codexRateWindow `json:"primary"`
	Secondary        *codexRateWindow `json:"secondary"`
}

func codexWindowExhausted(w *codexRateWindow) (bool, *float64) {
	if w == nil {
		return false, nil
	}
	pct := w.UsedPercent
	if pct == nil {
		pct = w.UsedPercentSnake
	}
	exhausted := w.Limited || w.IsLimited || w.IsLimitedSnake ||
		(pct != nil && *pct >= 100) ||
		(w.Remaining != nil && w.Limit != nil && *w.Limit > 0 && *w.Remaining <= 0) ||
		w.StatusCode == 429 || w.StatusCodeSnake == 429 ||
		isRateLimitErrorStatus(w.Status)
	return exhausted, pct
}

func codexSnapshotExhausted(snap *codexRateLimitSnapshot) bool {
	if snap == nil {
		return false
	}
	pct := snap.UsedPercent
	if pct == nil {
		pct = snap.UsedPercentSnake
	}
	if snap.Limited || snap.IsLimited || snap.IsLimitedSnake ||
		(pct != nil && *pct >= 100) ||
		(snap.Remaining != nil && snap.Limit != nil && *snap.Limit > 0 && *snap.Remaining <= 0) ||
		snap.StatusCode == 429 || snap.StatusCodeSnake == 429 ||
		isRateLimitErrorStatus(snap.Status) ||
		hasExplicitRateLimitError(snap.Error) {
		return true
	}
	if primaryExhausted, _ := codexWindowExhausted(snap.Primary); primaryExhausted {
		return true
	}
	if secondaryExhausted, _ := codexWindowExhausted(snap.Secondary); secondaryExhausted {
		return true
	}
	return false
}

func isRateLimitErrorStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	switch s {
	case "", "ok", "healthy", "normal", "allowed", "active", "available", "within_limit", "under_limit":
		return false
	case "429", "error", "failed", "limited", "blocked", "exhausted", "exceeded",
		"rate_limited", "rate-limited", "rate_limit_exceeded", "quota_exceeded",
		"quota_exhausted", "resource_exhausted", "too_many_requests":
		return true
	default:
		return strings.Contains(s, "429") ||
			strings.Contains(s, "rate_limit") ||
			strings.Contains(s, "rate-limit") ||
			strings.Contains(s, "exhaust") ||
			strings.Contains(s, "exceeded") ||
			strings.Contains(s, "blocked") ||
			strings.Contains(s, "error")
	}
}

func hasExplicitRateLimitError(raw json.RawMessage) bool {
	tr := bytes.TrimSpace(raw)
	if len(tr) == 0 || bytes.Equal(tr, []byte("null")) || bytes.Equal(tr, []byte("false")) ||
		bytes.Equal(tr, []byte(`""`)) || bytes.Equal(tr, []byte("{}")) {
		return false
	}
	return true
}

func (s *codexSession) handleRateLimitsNotification(params json.RawMessage, now time.Time) {
	var env struct {
		RateLimits      *codexRateLimitSnapshot `json:"rateLimits"`
		RateLimitsSnake *codexRateLimitSnapshot `json:"rate_limits"`
		codexRateLimitSnapshot
	}
	if json.Unmarshal(params, &env) != nil {
		return
	}

	snap := env.RateLimits
	if snap == nil {
		snap = env.RateLimitsSnake
	}
	if snap == nil {
		snap = &env.codexRateLimitSnapshot
	}

	if !codexSnapshotExhausted(snap) && !codexSnapshotExhausted(&env.codexRateLimitSnapshot) {
		return
	}

	var parts []string
	if limitID := firstNonEmptyStr(snap.LimitID, snap.LimitIDSnake, env.LimitID, env.LimitIDSnake); limitID != "" {
		parts = append(parts, limitID)
	}
	if _, pct := codexWindowExhausted(snap.Primary); pct != nil {
		parts = append(parts, fmt.Sprintf("primary=%.0f%%", *pct))
	}
	if _, pct := codexWindowExhausted(snap.Secondary); pct != nil {
		parts = append(parts, fmt.Sprintf("secondary=%.0f%%", *pct))
	}
	topPct := snap.UsedPercent
	if topPct == nil {
		topPct = snap.UsedPercentSnake
	}
	if topPct != nil && snap.Primary == nil && snap.Secondary == nil {
		parts = append(parts, fmt.Sprintf("used=%.0f%%", *topPct))
	}
	if snap.Remaining != nil && snap.Limit != nil && *snap.Limit > 0 {
		parts = append(parts, fmt.Sprintf("remaining=%.0f/%.0f", *snap.Remaining, *snap.Limit))
	}

	summary := strings.Join(parts, " ")
	errMsg := firstNonEmptyStr(
		strings.TrimSpace(snap.Message),
		strings.TrimSpace(env.Message),
		compactJSONString(snap.Error),
		compactJSONString(env.Error),
		summary,
		"codex rate limit reached",
	)
	text := firstNonEmptyStr(summary, errMsg)

	s.mu.Lock()
	tid := s.threadID
	turnID := s.activeTurnID
	s.mu.Unlock()
	s.events.emit(Event{
		Kind:      EventRateLimit,
		TurnID:    turnID,
		SessionID: tid,
		ErrorCode: "rate_limited",
		ErrorMsg:  errMsg,
		Text:      text,
		At:        now,
	})
}

func (s *codexSession) handleServerRequest(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) (any, error) {
	switch method {
	case "item/commandExecution/requestApproval", "execCommandApproval":
		return s.handleCodexApproval(ctx, id, "commandExecution", params)
	case "item/fileChange/requestApproval", "applyPatchApproval":
		return s.handleCodexApproval(ctx, id, "fileChange", params)
	case "item/permissions/requestApproval":
		return s.handleCodexPermissionsApproval(ctx, id, params)
	case "item/tool/requestUserInput":
		return s.handleCodexUserInput(ctx, id, params)
	default:
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("unsupported codex app-server request: %s", method)}
	}
}

func (s *codexSession) handleCodexApproval(ctx context.Context, id json.RawMessage, toolName string, params json.RawMessage) (any, error) {
	if s.opts.ReadOnly {
		return map[string]any{"decision": "decline"}, nil
	}

	var p struct {
		Command            json.RawMessage   `json:"command"`
		Cwd                string            `json:"cwd"`
		Reason             string            `json:"reason"`
		AvailableDecisions []json.RawMessage `json:"availableDecisions"`
	}
	_ = json.Unmarshal(params, &p)
	commandText := compactJSONString(p.Command)

	reqID := canonicalReqID(id)
	if reqID == "" {
		reqID = fmt.Sprintf("codex-approval-%d", s.reqSeq.Add(1))
	}

	offeredRaw := make(map[string]json.RawMessage)
	options := make([]InteractionOption, 0, len(p.AvailableDecisions))
	for _, raw := range p.AvailableDecisions {
		optID, label, kind := parseCodexDecisionOption(raw)
		if optID == "" {
			continue
		}
		offeredRaw[optID] = append(json.RawMessage(nil), raw...)
		options = append(options, InteractionOption{
			ID:    optID,
			Label: label,
			Kind:  kind,
		})
	}
	if len(options) == 0 {
		options = []InteractionOption{
			{ID: "accept", Label: "Approve", Kind: "allow_once"},
			{ID: "decline", Label: "Decline", Kind: "reject_once"},
		}
	}

	title := "Approval required"
	if commandText != "" {
		title = "Run command: " + commandText
	} else if toolName == "fileChange" {
		title = "Apply file changes"
	} else if p.Reason != "" {
		title = p.Reason
	}
	desc := firstNonEmptyStr(p.Reason, commandText, p.Cwd)

	reply, ok := s.waitInteraction(ctx, InteractionRequest{
		ID:          reqID,
		Kind:        InteractionApproval,
		Title:       title,
		Description: desc,
		ToolName:    toolName,
		Options:     options,
	})
	if !ok {
		return map[string]any{"decision": "cancel"}, nil
	}

	if reply.OptionID != "" {
		if raw, exists := offeredRaw[reply.OptionID]; exists {
			return map[string]any{"decision": raw}, nil
		}
		return map[string]any{"decision": reply.OptionID}, nil
	}
	if reply.Approved {
		return map[string]any{"decision": "accept"}, nil
	}
	return map[string]any{"decision": "decline"}, nil
}

func (s *codexSession) handleCodexPermissionsApproval(ctx context.Context, id json.RawMessage, params json.RawMessage) (any, error) {
	if s.opts.ReadOnly {
		return map[string]any{
			"permissions": map[string]any{},
			"scope":       "turn",
		}, nil
	}

	var p struct {
		Reason      string         `json:"reason"`
		Permissions map[string]any `json:"permissions"`
	}
	_ = json.Unmarshal(params, &p)

	reqID := canonicalReqID(id)
	if reqID == "" {
		reqID = fmt.Sprintf("codex-perm-%d", s.reqSeq.Add(1))
	}

	reply, ok := s.waitInteraction(ctx, InteractionRequest{
		ID:          reqID,
		Kind:        InteractionApproval,
		Title:       firstNonEmptyStr(p.Reason, "Permission approval required"),
		Description: compactJSONString(p.Permissions),
		ToolName:    "permissions",
		Options: []InteractionOption{
			{ID: "accept", Label: "Allow for turn", Kind: "allow_once"},
			{ID: "decline", Label: "Decline", Kind: "reject_once"},
		},
	})
	if !ok || (!reply.Approved && reply.OptionID != "accept" && reply.OptionID != "allow_once") {
		return map[string]any{
			"permissions": map[string]any{},
			"scope":       "turn",
		}, nil
	}

	granted := make(map[string]any)
	for k, v := range p.Permissions {
		if (k == "network" || k == "fileSystem") && v != nil {
			granted[k] = v
		}
	}
	return map[string]any{
		"permissions": granted,
		"scope":       "turn",
	}, nil
}

func (s *codexSession) handleCodexUserInput(ctx context.Context, id json.RawMessage, params json.RawMessage) (any, error) {
	var p struct {
		ThreadID  string `json:"threadId"`
		TurnID    string `json:"turnId"`
		ItemID    string `json:"itemId"`
		Questions []struct {
			ID       string `json:"id"`
			Header   string `json:"header"`
			Question string `json:"question"`
			IsOther  *bool  `json:"isOther"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(params, &p); err != nil || len(p.Questions) == 0 {
		return map[string]any{"answers": map[string]any{}}, nil
	}

	reqID := canonicalReqID(id)
	if reqID == "" {
		reqID = fmt.Sprintf("codex-input-%d", s.reqSeq.Add(1))
	}

	questions := make([]InteractionQuestionItem, 0, len(p.Questions))
	for _, q := range p.Questions {
		opts := make([]InteractionOption, 0, len(q.Options))
		for _, opt := range q.Options {
			opts = append(opts, InteractionOption{
				ID:          opt.Label,
				Label:       opt.Label,
				Description: opt.Description,
				Kind:        "choice",
			})
		}
		allowFreeText := len(opts) == 0 || (q.IsOther != nil && *q.IsOther)
		questions = append(questions, InteractionQuestionItem{
			ID:            q.ID,
			Header:        q.Header,
			Question:      q.Question,
			Options:       opts,
			AllowFreeText: allowFreeText,
		})
	}

	q0 := questions[0]
	reply, ok := s.waitInteraction(ctx, InteractionRequest{
		ID:            reqID,
		Kind:          InteractionQuestion,
		Title:         firstNonEmptyStr(q0.Header, q0.Question, "Input required"),
		Description:   q0.Question,
		Options:       q0.Options,
		Questions:     questions,
		AllowFreeText: q0.AllowFreeText,
	})
	if !ok {
		return map[string]any{"answers": map[string]any{}}, nil
	}

	answers := make(map[string]map[string][]string, len(questions))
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

		var vals []string
		if has {
			switch {
			case len(ans.OptionIDs) > 0:
				vals = append(vals, ans.OptionIDs...)
			case ans.OptionID != "":
				vals = []string{ans.OptionID}
			case strings.TrimSpace(ans.Text) != "":
				if len(q.Options) > 0 {
					vals = []string{"user_note: " + ans.Text}
				} else {
					vals = []string{ans.Text}
				}
			}
		}
		if vals == nil {
			vals = []string{}
		}
		answers[q.ID] = map[string][]string{"answers": vals}
	}
	return map[string]any{"answers": answers}, nil
}

func (s *codexSession) waitInteraction(ctx context.Context, req InteractionRequest) (InteractionReply, bool) {
	pending := &codexPendingInteraction{replyCh: make(chan InteractionReply, 1)}

	s.mu.Lock()
	if s.closed || s.disconnected {
		s.mu.Unlock()
		return InteractionReply{}, false
	}
	s.pending[req.ID] = pending
	tid := s.threadID
	turnID := s.activeTurnID
	s.mu.Unlock()

	reqCopy := req
	s.events.emit(Event{
		Kind:        EventInteractionRequest,
		TurnID:      turnID,
		SessionID:   tid,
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

func parseCodexDecisionOption(raw json.RawMessage) (id, label, kind string) {
	var str string
	if json.Unmarshal(raw, &str) == nil && str != "" {
		id = str
	} else {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) == nil && len(obj) == 1 {
			for k := range obj {
				id = k
			}
		}
	}
	if id == "" {
		return "", "", ""
	}
	switch id {
	case "accept":
		return id, "Approve", "allow_once"
	case "acceptForSession":
		return id, "Approve for session", "allow_once"
	case "acceptWithExecpolicyAmendment":
		return id, "Approve and remember", "allow_once"
	case "decline":
		return id, "Decline", "reject_once"
	case "cancel":
		return id, "Cancel", "reject_once"
	default:
		return id, id, "choice"
	}
}

func extractCodexErrorInfo(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(trimmed, &obj) == nil && len(obj) == 1 {
		for k := range obj {
			return k
		}
	}
	return string(trimmed)
}

func extractCodexThreadID(raw json.RawMessage) string {
	var resp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		ThreadID string `json:"threadId"`
		ID       string `json:"id"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return ""
	}
	return firstNonEmptyStr(resp.Thread.ID, resp.ThreadID, resp.ID)
}

func extractCodexTurnID(raw json.RawMessage) string {
	var resp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
		TurnID string `json:"turnId"`
		ID     string `json:"id"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return ""
	}
	return firstNonEmptyStr(resp.Turn.ID, resp.TurnID, resp.ID)
}
