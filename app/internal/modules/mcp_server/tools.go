package mcpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/drivers/sysnet"
)

// NotifyInput 描述通过内置 MCP Server 或本机 /notify Hook 触发的通知参数
type NotifyInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Level string `json:"level,omitempty"` // info | success | warning | error
}

// OpenFileInput 描述通过内置 MCP Server 唤醒代码工作台打开文件的参数
type OpenFileInput struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Col  int    `json:"col,omitempty"`
}

// SessionStore defines the read-only session store contract used by the local MCP server.
type SessionStore interface {
	Search(q model.SearchQuery) ([]model.SessionMeta, error)
	LoadDetailCached(meta model.SessionMeta) (model.SessionDetail, error)
	DB() *sql.DB
}

type sessionSnapshotReader interface {
	ReadSessions(func(storage.SQLReader) error) error
}

// ReviewLoopBridge defines the pure-domain orchestration port consumed by local MCP workflow tools.
type ReviewLoopBridge interface {
	MCPListTasks(ctx context.Context) (any, error)
	MCPGetTask(ctx context.Context, taskID string) (any, error)
	MCPSubmitForReview(ctx context.Context, taskID string) (any, error)
	MCPListFindings(ctx context.Context, taskID string, round int) (any, error)
	MCPRecordDecision(ctx context.Context, taskID, decision string) (any, error)
}

// AgentHookPayload describes a normalized agent lifecycle hook event delivered to POST /hook/<agent>.
type AgentHookPayload struct {
	AgentID    string    `json:"agentId"`
	SessionID  string    `json:"sessionId"`
	EventName  string    `json:"eventName"`
	State      string    `json:"state"`
	ToolName   string    `json:"toolName,omitempty"`
	NativeID   string    `json:"nativeId,omitempty"`
	WorkDir    string    `json:"workDir,omitempty"`
	Message    string    `json:"message,omitempty"`
	FullyIdle  bool      `json:"fullyIdle,omitempty"`
	ReceivedAt time.Time `json:"receivedAt"`
}

// Dependencies 注入内置本地 MCP Server 所需的存储中枢与受控本机交互回调
type Dependencies struct {
	Hub               *storage.Hub
	DataDir           string
	Store             SessionStore
	Sessions          model.SessionReader
	BuildHandoff      func(detail *model.SessionDetail, targetAgent, extraPrompt string) (any, error)
	ServerVersion     string
	AuthToken         string
	NotifyDesktop     func(ctx context.Context, in NotifyInput) error
	OpenWorkspaceFile func(ctx context.Context, in OpenFileInput) error
	ScanPorts         func(ctx context.Context, includeWSL bool) ([]sysnet.ListeningPort, error)
	ReviewLoop        ReviewLoopBridge
	OnAgentHook       func(AgentHookPayload)
}

// ToolSpec 描述单个 MCP Tool 的元数据与 JSON Schema 定义（同时用于 tools/list 与设置页只读展示）
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	ReadOnly    bool           `json:"-"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolContent 描述 MCP tools/call 返回的内容片段
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallToolResult 描述 MCP tools/call 的标准结果结构
type CallToolResult struct {
	Content []ToolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

var cachedToolSpecs = []ToolSpec{
	{
		Name:        "search_agent_memory",
		Description: "Hybrid Zvec+FTS5 read-only search across historical sessions, Rules, and Skills indexed by AgentDeck.",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Search keywords or semantic query text.",
				},
				"doc_type": map[string]any{
					"type":        "string",
					"enum":        []string{"session", "rule", "skill"},
					"description": "Optional filter by document type: session, rule, or skill.",
				},
				"agent_id": map[string]any{
					"type":        "string",
					"description": "Optional filter by agent identifier (e.g. claude, codex, gemini, cursor, kiro).",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of hits to return (default 10, max 50).",
					"default":     10,
					"minimum":     1,
					"maximum":     50,
				},
			},
			"required": []string{"query"},
		},
	},
	{
		Name:        "list_recent_sessions",
		Description: "List recent AI Agent session metadata sorted by last active time (read-only).",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agent_id": map[string]any{
					"type":        "string",
					"description": "Optional filter by agent identifier.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of sessions to return (default 15, max 100).",
					"default":     15,
					"minimum":     1,
					"maximum":     100,
				},
			},
		},
	},
	{
		Name:        "get_session_summary",
		Description: "Generate a deterministic structured handoff summary for a historical Agent session by session_key (read-only).",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"session_key": map[string]any{
					"type":        "string",
					"description": "Unique session_key returned by search_agent_memory or list_recent_sessions.",
				},
			},
			"required": []string{"session_key"},
		},
	},
	{
		Name:        "notify_desktop",
		Description: "Send a notification to the AgentDeck Notification Center and Windows desktop toast (ideal for Agent hooks).",
		ReadOnly:    false,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title": map[string]any{
					"type":        "string",
					"description": "Short notification title.",
				},
				"body": map[string]any{
					"type":        "string",
					"description": "Notification body message.",
				},
				"level": map[string]any{
					"type":        "string",
					"enum":        []string{"info", "success", "warning", "error"},
					"description": "Optional severity level (default info).",
					"default":     "info",
				},
			},
			"required": []string{"title"},
		},
	},
	{
		Name:        "open_workspace_file",
		Description: "Focus AgentDeck and open a local file in the Code Workbench editor at an optional 1-based line and column.",
		ReadOnly:    false,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute or relative file path to open.",
				},
				"line": map[string]any{
					"type":        "integer",
					"description": "Optional 1-based line number.",
					"minimum":     1,
				},
				"col": map[string]any{
					"type":        "integer",
					"description": "Optional 1-based column number.",
					"minimum":     1,
				},
			},
			"required": []string{"path"},
		},
	},
	{
		Name:        "list_listening_ports",
		Description: "Inspect currently listening local TCP/UDP ports and owning processes (Windows and optional WSL, read-only).",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"include_wsl": map[string]any{
					"type":        "boolean",
					"description": "Whether to also query listening ports inside the default WSL distribution.",
					"default":     false,
				},
			},
		},
	},
	{
		Name:        "workflow_list_tasks",
		Description: "List active and recent AGY x Codex orchestration tasks and their status (read-only).",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	},
	{
		Name:        "workflow_get_task",
		Description: "Inspect full metadata, turns, review rounds, and summary for an orchestration task by task_id (read-only).",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Orchestration task ID returned by workflow_list_tasks.",
				},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "workflow_submit_for_review",
		Description: "Submit an orchestration task's current changes for an independent read-only Codex code review round.",
		ReadOnly:    false,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Orchestration task ID to submit for review.",
				},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "workflow_list_findings",
		Description: "List structured code review findings for an orchestration task, optionally filtered by review round (read-only).",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Orchestration task ID.",
				},
				"round": map[string]any{
					"type":        "integer",
					"description": "Optional 1-based review round number (0 or omitted returns latest findings).",
					"minimum":     0,
				},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "workflow_record_decision",
		Description: "Record an architectural or review decision on an orchestration task so subsequent rounds preserve consensus.",
		ReadOnly:    false,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Orchestration task ID.",
				},
				"decision": map[string]any{
					"type":        "string",
					"description": "Concise architectural or review decision note to record.",
				},
			},
			"required": []string{"task_id", "decision"},
		},
	},
}

// ToolSpecs 返回 AgentDeck 内置本地 MCP Server 严格限定的安全边界工具清单（复用静态预构建定义，避免高频重建 Schema 映射）
func ToolSpecs() []ToolSpec {
	out := make([]ToolSpec, len(cachedToolSpecs))
	copy(out, cachedToolSpecs)
	return out
}

type sessionLookupReader interface {
	FindSession(key string) (model.SessionMeta, bool)
}

func isWorkflowToolName(name string) bool {
	switch name {
	case "workflow_list_tasks",
		"workflow_get_task",
		"workflow_submit_for_review",
		"workflow_list_findings",
		"workflow_record_decision":
		return true
	default:
		return false
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (CallToolResult, *RPCError) {
	trimmed := strings.TrimSpace(name)
	if isWorkflowToolName(trimmed) && isUnauthenticatedHTTPTransport(ctx) {
		return toolErrorResult("workflow MCP tools require an auth token over HTTP"), nil
	}
	switch trimmed {
	case "search_agent_memory":
		return s.toolSearchAgentMemory(ctx, rawArgs), nil
	case "list_recent_sessions":
		return s.toolListRecentSessions(ctx, rawArgs), nil
	case "get_session_summary":
		return s.toolGetSessionSummary(ctx, rawArgs), nil
	case "notify_desktop":
		return s.toolNotifyDesktop(ctx, rawArgs), nil
	case "open_workspace_file":
		return s.toolOpenWorkspaceFile(ctx, rawArgs), nil
	case "list_listening_ports":
		return s.toolListListeningPorts(ctx, rawArgs), nil
	case "workflow_list_tasks":
		return s.toolWorkflowListTasks(ctx, rawArgs), nil
	case "workflow_get_task":
		return s.toolWorkflowGetTask(ctx, rawArgs), nil
	case "workflow_submit_for_review":
		return s.toolWorkflowSubmitForReview(ctx, rawArgs), nil
	case "workflow_list_findings":
		return s.toolWorkflowListFindings(ctx, rawArgs), nil
	case "workflow_record_decision":
		return s.toolWorkflowRecordDecision(ctx, rawArgs), nil
	default:
		return CallToolResult{}, &RPCError{
			Code:    rpcErrInvalidParams,
			Message: fmt.Sprintf("unknown tool: %s", name),
		}
	}
}

func toolJSONResult(v any) CallToolResult {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to encode tool result: %v", err))
	}
	return CallToolResult{
		Content: []ToolContent{{Type: "text", Text: string(raw)}},
	}
}

func toolErrorResult(msg string) CallToolResult {
	return CallToolResult{
		Content: []ToolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func (s *Server) toolSearchAgentMemory(_ context.Context, rawArgs json.RawMessage) CallToolResult {
	if s.deps.Hub != nil && s.deps.Hub.ReadOnly() && s.deps.Hub.Core == nil {
		if err := s.deps.Hub.ReadSessions(func(storage.SQLReader) error { return nil }); err != nil {
			return toolErrorResult(err.Error())
		}
	}
	var args struct {
		Query   string `json:"query"`
		DocType string `json:"doc_type"`
		AgentID string `json:"agent_id"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return toolErrorResult("query is required")
	}
	docType := strings.ToLower(strings.TrimSpace(args.DocType))
	if docType != "" && docType != "session" && docType != "rule" && docType != "skill" {
		return toolErrorResult("doc_type must be one of: session, rule, skill")
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	if s.deps.Hub == nil || s.deps.Hub.Search == nil {
		return toolErrorResult("AgentDeck search engine is unavailable")
	}

	hits, err := s.deps.Hub.Search.Search(storage.HybridQuery{
		Text:    query,
		DocType: docType,
		AgentID: strings.TrimSpace(args.AgentID),
		Limit:   limit,
	})
	if err != nil {
		return toolErrorResult(fmt.Sprintf("search failed: %v", err))
	}

	keys := make([]string, 0, len(hits))
	for _, h := range hits {
		keys = append(keys, h.Key)
	}
	metaMap, _ := s.deps.Hub.Search.GetDocsMeta(keys)
	// Validate session hits against the current canonical snapshot in ONE batched query, including mirror readiness.
	var sessionKeys []string
	for _, key := range keys {
		if meta, ok := metaMap[key]; ok && meta.DocType == "session" {
			sessionKeys = append(sessionKeys, key)
		}
	}
	if len(sessionKeys) > 0 {
		err := s.deps.Hub.ReadSessions(func(reader storage.SQLReader) error {
			canonical, err := lookupSessionMetasBatchDB(reader, sessionKeys)
			if err != nil {
				return err
			}
			for _, key := range sessionKeys {
				current, found := canonical[key]
				if !found || current.Key != key {
					delete(metaMap, key)
					continue
				}
				meta := metaMap[key]
				meta.Title, meta.Summary, meta.ProjectDir = current.Title, current.Summary, current.ProjectDir
				meta.AgentID, meta.EnvID = current.AgentID, current.EnvID
				metaMap[key] = meta
			}
			return nil
		})
		if err != nil {
			return toolErrorResult(fmt.Sprintf("session snapshot unavailable: %v", err))
		}
	}

	type memoryHit struct {
		Key        string  `json:"key"`
		DocType    string  `json:"doc_type"`
		AgentID    string  `json:"agent_id,omitempty"`
		EnvID      string  `json:"env_id,omitempty"`
		Title      string  `json:"title,omitempty"`
		Summary    string  `json:"summary,omitempty"`
		ProjectDir string  `json:"project_dir,omitempty"`
		Score      float64 `json:"score"`
		MatchKind  string  `json:"match_kind"`
	}
	items := make([]memoryHit, 0, len(hits))
	for _, h := range hits {
		m, exists := metaMap[h.Key]
		if !exists {
			continue
		}
		dt := m.DocType
		if dt == "" {
			dt = docType
		}
		items = append(items, memoryHit{
			Key:        h.Key,
			DocType:    dt,
			AgentID:    m.AgentID,
			EnvID:      m.EnvID,
			Title:      m.Title,
			Summary:    m.Summary,
			ProjectDir: m.ProjectDir,
			Score:      h.Score,
			MatchKind:  h.MatchKind,
		})
	}
	return toolJSONResult(map[string]any{
		"query":  query,
		"engine": s.deps.Hub.Search.EngineName(),
		"total":  len(items),
		"hits":   items,
	})
}

func (s *Server) toolListRecentSessions(_ context.Context, rawArgs json.RawMessage) CallToolResult {
	var args struct {
		AgentID string `json:"agent_id"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 15
	}
	if limit > 100 {
		limit = 100
	}
	var (
		metas []model.SessionMeta
		err   error
	)
	agentFilter := strings.TrimSpace(args.AgentID)
	switch {
	case s.effectiveStore() != nil:
		metas, err = s.effectiveStore().Search(model.SearchQuery{
			AgentID: agentFilter,
			Limit:   limit,
		})
	case s.deps.Sessions != nil:
		var hits []model.SearchResult
		hits, err = s.deps.Sessions.Search(model.SearchQuery{
			AgentID: agentFilter,
			Limit:   limit,
		})
		if err == nil {
			metas = make([]model.SessionMeta, 0, len(hits))
			for _, h := range hits {
				metas = append(metas, h.Meta)
			}
		}
	case s.deps.Hub != nil && s.deps.Hub.Core != nil && s.deps.Hub.Core.DB() != nil:
		metas, err = queryRecentSessionsFromDB(s.deps.Hub.Core.DB(), agentFilter, limit)
	default:
		return toolErrorResult("AgentDeck session store is unavailable")
	}
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to list recent sessions: %v", err))
	}

	type sessionItem struct {
		SessionKey        string `json:"session_key"`
		SessionID         string `json:"session_id"`
		AgentID           string `json:"agent_id"`
		AgentName         string `json:"agent_name,omitempty"`
		EnvID             string `json:"env_id"`
		EnvLabel          string `json:"env_label,omitempty"`
		Title             string `json:"title"`
		Summary           string `json:"summary,omitempty"`
		ProjectDir        string `json:"project_dir,omitempty"`
		Model             string `json:"model,omitempty"`
		LastActiveAt      int64  `json:"last_active_at"`
		LastActiveISO     string `json:"last_active_iso,omitempty"`
		MessageCount      int    `json:"message_count"`
		TotalInputTokens  int64  `json:"total_input_tokens,omitempty"`
		TotalOutputTokens int64  `json:"total_output_tokens,omitempty"`
	}
	items := make([]sessionItem, 0, len(metas))
	for _, m := range metas {
		iso := ""
		if m.LastActiveAt > 0 {
			iso = time.UnixMilli(m.LastActiveAt).UTC().Format(time.RFC3339)
		}
		items = append(items, sessionItem{
			SessionKey:        m.Key,
			SessionID:         m.SessionID,
			AgentID:           m.AgentID,
			AgentName:         m.AgentName,
			EnvID:             m.EnvID,
			EnvLabel:          m.EnvLabel,
			Title:             m.Title,
			Summary:           m.Summary,
			ProjectDir:        m.ProjectDir,
			Model:             m.Model,
			LastActiveAt:      m.LastActiveAt,
			LastActiveISO:     iso,
			MessageCount:      m.MessageCount,
			TotalInputTokens:  m.TotalInputTokens,
			TotalOutputTokens: m.TotalOutputTokens,
		})
	}
	return toolJSONResult(map[string]any{
		"total":    len(items),
		"sessions": items,
	})
}

func (s *Server) toolGetSessionSummary(_ context.Context, rawArgs json.RawMessage) CallToolResult {
	var args struct {
		SessionKey string `json:"session_key"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	key := strings.TrimSpace(args.SessionKey)
	if key == "" {
		return toolErrorResult("session_key is required")
	}
	meta, detail, ok, err := s.loadSessionDetailForSummary(key)
	if err != nil {
		return toolErrorResult(err.Error())
	}
	if !ok {
		return toolErrorResult(fmt.Sprintf("session not found: %s", key))
	}

	if s.deps.BuildHandoff != nil {
		rawHandoff, herr := s.deps.BuildHandoff(&detail, "", "")
		if herr != nil {
			return toolErrorResult(fmt.Sprintf("failed to build session handoff: %v", herr))
		}
		return formatHandoffToolResult(meta, rawHandoff)
	}
	return toolJSONResult(buildFallbackSessionSummary(detail))
}

func (s *Server) loadSessionDetailForSummary(key string) (model.SessionMeta, model.SessionDetail, bool, error) {
	store := s.effectiveStore()
	if store != nil {
		var (
			meta model.SessionMeta
			ok   bool
			err  error
		)
		db := store.DB()
		if db == nil && s.deps.Hub != nil && s.deps.Hub.Core != nil {
			db = s.deps.Hub.Core.DB()
		}
		if snapshot, hasSnapshot := store.(sessionSnapshotReader); hasSnapshot {
			err = snapshot.ReadSessions(func(reader storage.SQLReader) error {
				var readErr error
				meta, ok, readErr = lookupSessionMetaDB(reader, key)
				return readErr
			})
		} else if db != nil {
			meta, ok, err = lookupSessionMetaDB(db, key)
		} else {
			var list []model.SessionMeta
			list, err = store.Search(model.SearchQuery{Limit: 500})
			for _, m := range list {
				if m.Key == key || m.SessionID == key {
					meta = m
					ok = true
					break
				}
			}
		}
		if err != nil {
			return model.SessionMeta{}, model.SessionDetail{}, false, fmt.Errorf("failed to lookup session: %w", err)
		}
		if !ok {
			return model.SessionMeta{}, model.SessionDetail{}, false, nil
		}
		detail, derr := store.LoadDetailCached(meta)
		if derr != nil {
			detail = model.SessionDetail{Meta: meta}
		}
		return meta, detail, true, nil
	}

	// 优先走 O(1) 会话键直查或 SQLite 主键/镜像快照单行查询，避免 50k 会话全量 LoadAllSessions+排序。
	if s.deps.Sessions != nil {
		if lp, ok := s.deps.Sessions.(sessionLookupReader); ok {
			if meta, found := lp.FindSession(key); found {
				loaded, derr := s.deps.Sessions.LoadDetail(meta)
				if derr == nil && loaded != nil {
					return meta, *loaded, true, nil
				}
				return meta, model.SessionDetail{Meta: meta}, true, nil
			}
		}
	}

	if s.deps.Hub != nil {
		var (
			meta  model.SessionMeta
			found bool
		)
		readErr := s.deps.Hub.ReadSessions(func(reader storage.SQLReader) error {
			var err error
			meta, found, err = lookupSessionMetaDB(reader, key)
			return err
		})
		if readErr == nil && found {
			if s.deps.Sessions != nil {
				if loaded, derr := s.deps.Sessions.LoadDetail(meta); derr == nil && loaded != nil {
					return meta, *loaded, true, nil
				}
			}
			return meta, model.SessionDetail{Meta: meta}, true, nil
		}
		if readErr != nil && s.deps.Sessions == nil {
			return model.SessionMeta{}, model.SessionDetail{}, false, fmt.Errorf("failed to lookup session: %w", readErr)
		}
	}

	if s.deps.Sessions != nil {
		all, err := s.deps.Sessions.LoadAllSessions()
		if err != nil {
			return model.SessionMeta{}, model.SessionDetail{}, false, fmt.Errorf("failed to lookup session: %w", err)
		}
		for _, m := range all {
			if m.Key == key || m.SessionID == key {
				loaded, derr := s.deps.Sessions.LoadDetail(m)
				if derr == nil && loaded != nil {
					return m, *loaded, true, nil
				}
				return m, model.SessionDetail{Meta: m}, true, nil
			}
		}
		return model.SessionMeta{}, model.SessionDetail{}, false, nil
	}

	return model.SessionMeta{}, model.SessionDetail{}, false, fmt.Errorf("AgentDeck session store is unavailable")
}

type handoffSummaryView struct {
	Title         string   `json:"title"`
	SourceAgentID string   `json:"sourceAgentId"`
	EnvID         string   `json:"envId"`
	ProjectDir    string   `json:"projectDir"`
	Model         string   `json:"model"`
	GoalSummary   string   `json:"goalSummary"`
	ModifiedFiles []string `json:"modifiedFiles"`
	KeyDecisions  []string `json:"keyDecisions"`
	Errors        []string `json:"errors"`
	TodoItems     []string `json:"todoItems"`
	RecentTurns   any      `json:"recentTurns"`
	Markdown      string   `json:"markdown"`
}

func formatHandoffToolResult(meta model.SessionMeta, rawHandoff any) CallToolResult {
	if rawHandoff == nil {
		return toolJSONResult(buildFallbackSessionSummary(model.SessionDetail{Meta: meta}))
	}
	rawBytes, err := json.Marshal(rawHandoff)
	if err != nil {
		return toolJSONResult(rawHandoff)
	}
	var view handoffSummaryView
	if uerr := json.Unmarshal(rawBytes, &view); uerr == nil && (view.Title != "" || view.Markdown != "" || view.GoalSummary != "") {
		return toolJSONResult(map[string]any{
			"session_key":    meta.Key,
			"title":          view.Title,
			"source_agent":   view.SourceAgentID,
			"env_id":         view.EnvID,
			"project_dir":    view.ProjectDir,
			"model":          view.Model,
			"goal_summary":   view.GoalSummary,
			"modified_files": view.ModifiedFiles,
			"key_decisions":  view.KeyDecisions,
			"errors":         view.Errors,
			"todo_items":     view.TodoItems,
			"recent_turns":   view.RecentTurns,
			"markdown":       view.Markdown,
		})
	}
	return toolJSONResult(rawHandoff)
}

func buildFallbackSessionSummary(detail model.SessionDetail) map[string]any {
	meta := detail.Meta
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = strings.TrimSpace(meta.SessionID)
	}
	if title == "" {
		title = "Untitled Session"
	}
	goal := strings.TrimSpace(meta.Summary)
	if goal == "" {
		goal = title
	}
	var md strings.Builder
	md.WriteString("# Cross-Agent Session Handoff\n\n")
	md.WriteString(fmt.Sprintf("- **Title**: %s\n", title))
	if meta.AgentID != "" {
		md.WriteString(fmt.Sprintf("- **Source Agent**: %s\n", meta.AgentID))
	}
	if meta.ProjectDir != "" {
		md.WriteString(fmt.Sprintf("- **Project Directory**: `%s`\n", meta.ProjectDir))
	}
	md.WriteString("\n## Goal Summary\n\n")
	md.WriteString(goal)
	md.WriteString("\n")
	return map[string]any{
		"session_key":    meta.Key,
		"title":          title,
		"source_agent":   meta.AgentID,
		"env_id":         meta.EnvID,
		"project_dir":    meta.ProjectDir,
		"model":          meta.Model,
		"goal_summary":   goal,
		"modified_files": []string(nil),
		"key_decisions":  []string(nil),
		"errors":         []string(nil),
		"todo_items":     []string(nil),
		"recent_turns":   []any(nil),
		"markdown":       md.String(),
	}
}

func queryRecentSessionsFromDB(db *sql.DB, agentID string, limit int) ([]model.SessionMeta, error) {
	if db == nil {
		return nil, nil
	}
	var (
		query string
		args  []any
	)
	query = `
		SELECT
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		FROM sessions_meta`
	if agentID != "" {
		query += ` WHERE agent_id = ?`
		args = append(args, agentID)
	}
	query += ` ORDER BY last_active_at DESC, session_key ASC LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []model.SessionMeta
	for rows.Next() {
		var m model.SessionMeta
		if err := rows.Scan(
			&m.Key, &m.AgentID, &m.AgentName, &m.EnvID, &m.EnvLabel, &m.SessionID,
			&m.Title, &m.Summary, &m.ProjectDir, &m.Model, &m.CreatedAt, &m.LastActiveAt,
			&m.MessageCount, &m.TotalInputTokens, &m.TotalOutputTokens,
			&m.SourcePath, &m.SourceSize, &m.SourceMtime, &m.ResumeCommand, &m.Format,
		); err != nil {
			return nil, err
		}
		results = append(results, m)
	}
	return results, rows.Err()
}

func lookupSessionMetaDB(db storage.SQLReader, sessionKey string) (model.SessionMeta, bool, error) {
	if db == nil {
		return model.SessionMeta{}, false, nil
	}
	queryBy := func(whereCol string) (model.SessionMeta, bool, error) {
		var m model.SessionMeta
		err := db.QueryRow(`
			SELECT
				session_key, agent_id, agent_name, env_id, env_label, session_id,
				title, summary, project_dir, model, created_at, last_active_at,
				message_count, total_input_tokens, total_output_tokens,
				source_path, source_size, source_mtime, resume_command, format
			FROM sessions_meta
			WHERE `+whereCol+` = ?
			ORDER BY last_active_at DESC
			LIMIT 1
		`, sessionKey).Scan(
			&m.Key, &m.AgentID, &m.AgentName, &m.EnvID, &m.EnvLabel, &m.SessionID,
			&m.Title, &m.Summary, &m.ProjectDir, &m.Model, &m.CreatedAt, &m.LastActiveAt,
			&m.MessageCount, &m.TotalInputTokens, &m.TotalOutputTokens,
			&m.SourcePath, &m.SourceSize, &m.SourceMtime, &m.ResumeCommand, &m.Format,
		)
		if err == sql.ErrNoRows {
			return model.SessionMeta{}, false, nil
		}
		if err != nil {
			return model.SessionMeta{}, false, err
		}
		return m, true, nil
	}
	if m, ok, err := queryBy("session_key"); err != nil || ok {
		return m, ok, err
	}
	return queryBy("session_id")
}

func lookupSessionMetasBatchDB(db storage.SQLReader, keys []string) (map[string]model.SessionMeta, error) {
	result := make(map[string]model.SessionMeta, len(keys))
	if db == nil || len(keys) == 0 {
		return result, nil
	}
	unique := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		unique = append(unique, k)
	}
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := start + chunkSize
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		args := make([]any, len(chunk))
		for i, k := range chunk {
			args[i] = k
		}
		query := `
			SELECT session_key, agent_id, env_id, title, summary, project_dir
			FROM sessions_meta
			WHERE session_key IN (` + strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",") + `)`
		rows, err := db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var m model.SessionMeta
			if err := rows.Scan(&m.Key, &m.AgentID, &m.EnvID, &m.Title, &m.Summary, &m.ProjectDir); err != nil {
				_ = rows.Close()
				return nil, err
			}
			result[m.Key] = m
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return result, nil
}

func (s *Server) toolNotifyDesktop(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	var args NotifyInput
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	args.Title = strings.TrimSpace(args.Title)
	args.Body = strings.TrimSpace(args.Body)
	if args.Title == "" && args.Body == "" {
		return toolErrorResult("title or body is required")
	}
	if args.Title == "" {
		args.Title = args.Body
		args.Body = ""
	}
	args.Level = normalizeNotifyLevel(args.Level)
	if s.deps.NotifyDesktop == nil {
		return toolErrorResult("desktop notification handler is not connected")
	}
	if err := s.deps.NotifyDesktop(ctx, args); err != nil {
		return toolErrorResult(fmt.Sprintf("failed to deliver desktop notification: %v", err))
	}
	return toolJSONResult(map[string]any{
		"ok":    true,
		"title": args.Title,
		"level": args.Level,
	})
}

func (s *Server) toolOpenWorkspaceFile(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	var args OpenFileInput
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	args.Path = strings.TrimSpace(args.Path)
	if args.Path == "" {
		return toolErrorResult("path is required")
	}
	if args.Line < 0 {
		args.Line = 0
	}
	if args.Col < 0 {
		args.Col = 0
	}
	if s.deps.OpenWorkspaceFile == nil {
		return toolErrorResult("workspace file opener is not connected")
	}
	if err := s.deps.OpenWorkspaceFile(ctx, args); err != nil {
		return toolErrorResult(fmt.Sprintf("failed to open workspace file: %v", err))
	}
	return toolJSONResult(map[string]any{
		"ok":   true,
		"path": args.Path,
		"line": args.Line,
		"col":  args.Col,
	})
}

func (s *Server) toolListListeningPorts(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	var args struct {
		IncludeWSL bool `json:"include_wsl"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	scanFn := s.deps.ScanPorts
	if scanFn == nil {
		scanFn = sysnet.ScanListeningPorts
	}
	ports, err := scanFn(ctx, args.IncludeWSL)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to scan listening ports: %v", err))
	}
	return toolJSONResult(map[string]any{
		"include_wsl": args.IncludeWSL,
		"total":       len(ports),
		"ports":       ports,
	})
}

func normalizeNotifyLevel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "success", "warning", "error", "info":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "info"
	}
}

func (s *Server) toolWorkflowListTasks(ctx context.Context, _ json.RawMessage) CallToolResult {
	if s.deps.ReviewLoop == nil {
		return toolErrorResult("AgentDeck orchestration workflow service is unavailable")
	}
	res, err := s.deps.ReviewLoop.MCPListTasks(ctx)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to list orchestration tasks: %v", err))
	}
	return toolJSONResult(res)
}

func (s *Server) toolWorkflowGetTask(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	if s.deps.ReviewLoop == nil {
		return toolErrorResult("AgentDeck orchestration workflow service is unavailable")
	}
	var args struct {
		TaskID string `json:"task_id"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return toolErrorResult("task_id is required")
	}
	res, err := s.deps.ReviewLoop.MCPGetTask(ctx, taskID)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to get orchestration task: %v", err))
	}
	return toolJSONResult(res)
}

func (s *Server) toolWorkflowSubmitForReview(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	if s.deps.ReviewLoop == nil {
		return toolErrorResult("AgentDeck orchestration workflow service is unavailable")
	}
	var args struct {
		TaskID string `json:"task_id"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return toolErrorResult("task_id is required")
	}
	res, err := s.deps.ReviewLoop.MCPSubmitForReview(ctx, taskID)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to submit task for review: %v", err))
	}
	return toolJSONResult(res)
}

func (s *Server) toolWorkflowListFindings(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	if s.deps.ReviewLoop == nil {
		return toolErrorResult("AgentDeck orchestration workflow service is unavailable")
	}
	var args struct {
		TaskID string `json:"task_id"`
		Round  int    `json:"round"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return toolErrorResult("task_id is required")
	}
	if args.Round < 0 {
		return toolErrorResult("round must be >= 0")
	}
	res, err := s.deps.ReviewLoop.MCPListFindings(ctx, taskID, args.Round)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to list task findings: %v", err))
	}
	return toolJSONResult(res)
}

func (s *Server) toolWorkflowRecordDecision(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	if s.deps.ReviewLoop == nil {
		return toolErrorResult("AgentDeck orchestration workflow service is unavailable")
	}
	var args struct {
		TaskID   string `json:"task_id"`
		Decision string `json:"decision"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err))
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return toolErrorResult("task_id is required")
	}
	decision := strings.TrimSpace(args.Decision)
	if decision == "" {
		return toolErrorResult("decision is required")
	}
	res, err := s.deps.ReviewLoop.MCPRecordDecision(ctx, taskID, decision)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("failed to record task decision: %v", err))
	}
	return toolJSONResult(res)
}
