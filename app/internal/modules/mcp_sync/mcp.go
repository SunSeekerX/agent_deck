package syncmgr

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secret_vault"
	"gopkg.in/yaml.v3"
)

// SyncReport 记录单次 MCP 或规则文件跨 Agent 同步的执行结果
type SyncReport struct {
	AgentID       string `json:"agentId"`
	EnvID         string `json:"envId"`
	TargetPath    string `json:"targetPath"`
	SnapshotPath  string `json:"snapshotPath,omitempty"`
	ExistedBefore bool   `json:"existedBefore"`
	Action        string `json:"action"`
	Success       bool   `json:"success"`
	Error         string `json:"error,omitempty"`
}

// RollbackEntry 返回本次写入（批量同步时为整批写入）之前的精确文件状态。
func (r SyncReport) RollbackEntry() appcfg.RollbackFileEntry {
	return appcfg.RollbackFileEntry{
		TargetPath: r.TargetPath, SnapshotPath: r.SnapshotPath,
		ExistedBefore: r.ExistedBefore, Kind: "file",
	}
}

// SupportedMCPAgents 返回支持跨工具 MCP 同步的全部 Agent 标识
func SupportedMCPAgents() []string {
	return []string{
		"claude",
		"claude_desktop",
		"codex",
		"gemini",
		"grokbuild",
		"opencode",
		"cursor",
		"kiro",
		"antigravity",
		"copilot",
		"vscode_copilot",
		"cline",
		"roo",
		"kilocode",
		"windsurf",
		"zed",
		"hermes",
		"omp",
		"kimi",
		"openclaw",
		"goose",
		"continue",
		"workbuddy",
		"codebuddy",
		"zcode",
		"mcode",
		"dsh",
		"amazon_q",
		"droid",
		"qwen_code",
		"forge",
		"kode",
		"trae",
		"trae_cli",
		"qoder",
		"jetbrains",
		"warp",
		"warp_cli",
		"auggie",
		"junie",
		"comate",
		"codebuff",
		"void",
		"nanocoder",
		"jcode",
		"claw_code",
		"codewhale",
		"ante",
		"fx",
		"crush",
		"kilo_cli",
		"mimo_code",
		"amp",
		"openharness",
		"nanobot",
		"openinterpreter",
		"every_code",
		"zeroclaw",
		"mistral_vibe",
		"gptme",
	}
}

func resolveFirstExistingAppData(env envscan.Environment, rels ...[]string) string {
	var fallback string
	for i, parts := range rels {
		p := env.JoinAppData(parts...)
		if p == "" {
			continue
		}
		if i == 0 {
			fallback = p
		}
		if fileExists(p) {
			return p
		}
	}
	return fallback
}

// MCPTargetPath 返回指定 Agent 在目标环境下的官方 MCP 配置文件路径与格式
func MCPTargetPath(agentID string, env envscan.Environment) (string, formats.Format, bool) {
	switch normalizeAgentID(agentID) {
	case "claude":
		p := env.JoinHome(".claude.json")
		return p, formats.FormatJSON, p != ""
	case "claude_desktop":
		p := env.JoinAppData("Claude", "claude_desktop_config.json")
		return p, formats.FormatJSON, p != ""
	case "codex":
		p := env.JoinHome(".codex", "config.toml")
		return p, formats.FormatTOML, p != ""
	case "gemini":
		p := env.JoinHome(".gemini", "settings.json")
		return p, formats.FormatJSON, p != ""
	case "grokbuild":
		p := env.JoinHome(".grok", "config.toml")
		return p, formats.FormatTOML, p != ""
	case "opencode":
		jsoncPath := env.JoinXDGConfig("opencode", "opencode.jsonc")
		jsonPath := env.JoinXDGConfig("opencode", "opencode.json")
		if jsoncPath == "" {
			return "", "", false
		}
		if fileExists(jsoncPath) {
			return jsoncPath, formats.FormatJSONC, true
		}
		if fileExists(jsonPath) {
			return jsonPath, formats.FormatJSON, true
		}
		return jsonPath, formats.FormatJSON, true
	case "cursor":
		p := env.JoinHome(".cursor", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "kiro":
		p := env.JoinHome(".kiro", "settings", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "antigravity":
		modern := env.JoinHome(".gemini", "config", "mcp_config.json")
		legacy := env.JoinHome(".gemini", "antigravity", "mcp_config.json")
		if modern != "" && fileExists(modern) {
			return modern, formats.FormatJSON, true
		}
		if legacy != "" {
			return legacy, formats.FormatJSON, true
		}
		return modern, formats.FormatJSON, modern != ""
	case "copilot":
		p := env.JoinHome(".copilot", "mcp-config.json")
		return p, formats.FormatJSON, p != ""
	case "vscode_copilot":
		p := resolveFirstExistingAppData(env,
			[]string{"Code", "User", "mcp.json"},
			[]string{"Code - Insiders", "User", "mcp.json"},
		)
		return p, formats.FormatJSONC, p != ""
	case "cline":
		p := registry.AgentFilePath(env, "cline", "mcp")
		return p, formats.FormatJSON, p != ""
	case "roo":
		p := resolveFirstExistingAppData(env,
			[]string{"Code", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json"},
			[]string{"Code - Insiders", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json"},
			[]string{"Cursor", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json"},
			[]string{"Windsurf", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json"},
			[]string{"Kiro", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json"},
			[]string{"Antigravity", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json"},
		)
		return p, formats.FormatJSON, p != ""
	case "kilocode":
		p := resolveFirstExistingAppData(env,
			[]string{"Code", "User", "globalStorage", "kilocode.kilo-code", "settings", "mcp_settings.json"},
			[]string{"Code - Insiders", "User", "globalStorage", "kilocode.kilo-code", "settings", "mcp_settings.json"},
			[]string{"Cursor", "User", "globalStorage", "kilocode.kilo-code", "settings", "mcp_settings.json"},
			[]string{"Windsurf", "User", "globalStorage", "kilocode.kilo-code", "settings", "mcp_settings.json"},
			[]string{"Kiro", "User", "globalStorage", "kilocode.kilo-code", "settings", "mcp_settings.json"},
			[]string{"Antigravity", "User", "globalStorage", "kilocode.kilo-code", "settings", "mcp_settings.json"},
		)
		return p, formats.FormatJSON, p != ""
	case "windsurf":
		p := env.JoinHome(".codeium", "windsurf", "mcp_config.json")
		return p, formats.FormatJSON, p != ""
	case "zed":
		appPath := env.JoinAppData("Zed", "settings.json")
		xdgPath := env.JoinXDGConfig("zed", "settings.json")
		if env.Kind == envscan.KindWindows && env.AppDataDir != "" {
			if fileExists(appPath) || !fileExists(xdgPath) {
				return appPath, formats.FormatJSONC, appPath != ""
			}
			return xdgPath, formats.FormatJSONC, xdgPath != ""
		}
		if xdgPath != "" {
			return xdgPath, formats.FormatJSONC, true
		}
		return appPath, formats.FormatJSONC, appPath != ""
	case "hermes":
		p := env.JoinHome(".hermes", "config.yaml")
		return p, formats.FormatYAML, p != ""
	case "omp":
		p := env.JoinHome(".omp", "agent", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "kimi":
		primary := env.JoinHome(".kimi-code", "mcp.json")
		alt := env.JoinHome(".kimi", "mcp.json")
		if primary != "" && fileExists(primary) {
			return primary, formats.FormatJSON, true
		}
		if alt != "" && fileExists(alt) {
			return alt, formats.FormatJSON, true
		}
		return primary, formats.FormatJSON, primary != ""
	case "openclaw":
		p := env.JoinHome(".openclaw", "openclaw.json")
		return p, formats.FormatJSONC, p != ""
	case "goose":
		winPath := env.JoinAppData("Block", "goose", "config", "config.yaml")
		xdgPath := env.JoinXDGConfig("goose", "config.yaml")
		if env.Kind == envscan.KindWindows && env.AppDataDir != "" {
			if fileExists(winPath) || !fileExists(xdgPath) {
				return winPath, formats.FormatYAML, winPath != ""
			}
			return xdgPath, formats.FormatYAML, xdgPath != ""
		}
		if xdgPath != "" {
			return xdgPath, formats.FormatYAML, true
		}
		return winPath, formats.FormatYAML, winPath != ""
	case "continue":
		p := env.JoinHome(".continue", "config.yaml")
		return p, formats.FormatYAML, p != ""
	case "workbuddy":
		p := env.JoinHome(".workbuddy", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "codebuddy":
		p := env.JoinHome(".codebuddy", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "zcode":
		p := env.JoinHome(".zcode", "cli", "config.json")
		return p, formats.FormatJSON, p != ""
	default:
		return ecosystemMCPTargetPath(normalizeAgentID(agentID), env)
	}
}

// ImportAllMCPServers 从全部已发现环境中读取并按名称归并现有 MCP 服务器配置
func ImportAllMCPServers(envs []envscan.Environment) ([]appcfg.MCPServerConfig, error) {
	merged := make(map[string]*appcfg.MCPServerConfig)
	var errs []error

	agents := SupportedMCPAgents()
	for _, env := range envs {
		for _, agentID := range agents {
			targetPath, format, ok := MCPTargetPath(agentID, env)
			if !ok {
				continue
			}
			rawBytes, err := os.ReadFile(targetPath)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				errs = append(errs, i18n.NewError("t_err_sync_mcp_read_failed", "Failed to read {agent} ({path}) MCP config", i18n.Args{"agent": agentID, "path": targetPath}, err))
				continue
			}
			entries, err := parseAgentMCPServers(agentID, format, string(rawBytes))
			if err != nil {
				errs = append(errs, i18n.NewError("t_err_sync_mcp_parse_failed", "Failed to parse {agent} ({path}) MCP config", i18n.Args{"agent": agentID, "path": targetPath}, err))
				continue
			}
			for _, parsed := range entries {
				key := mcpServerKey(parsed.server)
				if key == "" {
					continue
				}
				existing, found := merged[key]
				if !found {
					cloned := cloneMCPServer(parsed.server)
					cloned.ID = key
					if strings.TrimSpace(cloned.Name) == "" {
						cloned.Name = key
					}
					cloned.EnabledAgents = map[string]bool{
						agentID: parsed.enabled,
					}
					merged[key] = &cloned
					continue
				}
				if existing.EnabledAgents == nil {
					existing.EnabledAgents = map[string]bool{}
				}
				if parsed.enabled {
					existing.EnabledAgents[agentID] = true
				} else if _, exists := existing.EnabledAgents[agentID]; !exists {
					existing.EnabledAgents[agentID] = false
				}
				backfillMCPServer(existing, parsed.server)
			}
		}
	}

	out := make([]appcfg.MCPServerConfig, 0, len(merged))
	for _, srv := range merged {
		out = append(out, *srv)
	}
	sort.Slice(out, func(i, j int) bool {
		li := strings.ToLower(out[i].Name)
		lj := strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].ID < out[j].ID
	})
	return out, errors.Join(errs...)
}

// SyncMCPServerToAgent 将单个 MCP 服务器按目标 Agent 原生格式写入或移除，并执行快照与原子落盘
func SyncMCPServerToAgent(server appcfg.MCPServerConfig, agentID string, env envscan.Environment, enabled bool, snapDir string, maxSnaps int) SyncReport {
	return syncMCPServerToAgent(server, agentID, env, enabled, snapDir, maxSnaps, true)
}

func syncMCPServerToAgent(server appcfg.MCPServerConfig, agentID string, env envscan.Environment, enabled bool, snapDir string, maxSnaps int, createSnapshot bool) SyncReport {
	normAgent := normalizeAgentID(agentID)
	report := SyncReport{
		AgentID: normAgent,
		EnvID:   env.ID,
		Action:  "upsert",
	}
	if !enabled {
		report.Action = "remove"
	}

	serverID := mcpServerKey(server)
	if serverID == "" {
		report.Error = i18n.T("t_err_sync_mcp_id_empty")
		return report
	}

	targetPath, format, ok := MCPTargetPath(normAgent, env)
	if !ok {
		if !enabled {
			report.Action = "skip"
			report.Success = true
			return report
		}
		report.Error = i18n.Tf("t_err_sync_mcp_unsupported_agent", i18n.Args{"agent": agentID})
		return report
	}
	report.TargetPath = targetPath

	if enabled {
		if err := validateMCPServerForAgent(server, normAgent); err != nil {
			report.Error = err.Error()
			return report
		}
	}

	rawBytes, err := os.ReadFile(targetPath)
	existed := true
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			existed = false
			rawBytes = nil
		} else {
			report.Error = i18n.FormatError(i18n.NewError("t_err_sync_mcp_read_config_failed", "Failed to read configuration file", nil, err))
			return report
		}
	}
	if !enabled && !existed {
		report.Action = "skip"
		report.Success = true
		return report
	}
	report.ExistedBefore = existed

	resolvedServer := ResolveMCPServerSecrets(server)
	rawText := string(rawBytes)
	var updated string
	var changed bool
	switch format {
	case formats.FormatJSON, formats.FormatJSONC:
		updated, changed, err = applyJSONMCPChange(normAgent, format, rawText, serverID, resolvedServer, enabled)
	case formats.FormatTOML:
		updated, changed, err = applyTOMLMCPChange(normAgent, rawText, serverID, resolvedServer, enabled)
	case formats.FormatYAML:
		updated, changed, err = applyYAMLMCPChange(normAgent, rawText, serverID, resolvedServer, enabled)
	default:
		err = i18n.NewError("t_err_sync_mcp_unsupported_format", "Unsupported MCP config format: {format}", i18n.Args{"format": format}, nil)
	}
	if err != nil {
		report.Error = i18n.FormatError(err)
		return report
	}
	if !enabled && !changed {
		report.Action = "skip"
		report.Success = true
		return report
	}

	if err := formats.Validate(format, updated); err != nil {
		report.Error = i18n.FormatError(i18n.NewError("t_err_sync_mcp_validate_failed", "Syntax validation failed before write", nil, err))
		return report
	}
	if existed && createSnapshot {
		meta, serr := appcfg.CreateSnapshot(snapDir, normAgent, targetPath, maxSnaps)
		if serr != nil {
			report.Error = i18n.FormatError(i18n.NewError("t_err_sync_mcp_snapshot_failed", "Failed to create configuration snapshot", nil, serr))
			return report
		}
		report.SnapshotPath = meta.SnapPath
	}
	if err := appcfg.AtomicWriteFile(targetPath, []byte(updated), 0o600); err != nil {
		report.Error = i18n.FormatError(i18n.NewError("t_err_sync_mcp_atomic_write_failed", "Failed to atomically write configuration file", nil, err))
		return report
	}

	report.Success = true
	return report
}

type mcpTargetOp struct {
	order    int
	agentID  string
	serverID string
	server   appcfg.MCPServerConfig
	enabled  bool
}

type mcpTargetBatch struct {
	canonicalKey string
	targetPath   string
	format       formats.Format
	primaryAgent string
	ops          []mcpTargetOp
	fileVersion  mcpFileVersion
	checkVersion bool
	original     map[mcpRemovalScopeKey][32]byte
}

type mcpFileVersion struct {
	exists bool
	hash   [32]byte
}

type orderedSyncReport struct {
	order  int
	report SyncReport
}

const syncAllMCPMaxWorkers = 6

// SyncAllMCPOptions 控制 SyncAllMCPWithOptions 的批量同步语义。
type SyncAllMCPOptions struct {
	// RemoveUnchecked 为 false 时仅写入已勾选且未禁用的目标工具，绝不删除未勾选工具中已存在的同 ID 配置；
	// 为 true 时执行双向对齐，将从已取消勾选或已禁用服务的目标工具中移除同 ID 配置（均先备份快照）。
	RemoveUnchecked bool
	// AllowedRemovals 在 EnforceRemovalScope 为 true 或本列表非空时，显式锁定允许执行删除的精确条目清单；
	// 任何未列入清单的 (Agent / TargetPath, ServerID) 条目一律跳过删除，防止预览到确认期间出现范围漂移。
	AllowedRemovals []MCPPlannedItem
	// EnforceRemovalScope 为 true 时强制按 AllowedRemovals 锁定删除范围（即使 AllowedRemovals 为空也不删任何条目）。
	EnforceRemovalScope bool
	preview             *MCPSyncPlan
}

// MCPPlannedAction 描述全量同步预检中单个 (Agent, Server) 对的磁盘变更类型。
type MCPPlannedAction string

const (
	MCPPlanAdd    MCPPlannedAction = "add"
	MCPPlanUpdate MCPPlannedAction = "update"
	MCPPlanRemove MCPPlannedAction = "remove"
)

// MCPPlannedItem 描述全量同步预检计划中的单条具体变更或预检错误。
type MCPPlannedItem struct {
	AgentID    string           `json:"agentId"`
	AgentName  string           `json:"agentName"`
	TargetPath string           `json:"targetPath"`
	ServerID   string           `json:"serverId"`
	ServerName string           `json:"serverName"`
	Action     MCPPlannedAction `json:"action"`
	Error      string           `json:"error,omitempty"`
}

// MCPAgentSyncPlan 按目标 Agent 聚合的只读同步预检清单。
type MCPAgentSyncPlan struct {
	AgentID    string           `json:"agentId"`
	AgentName  string           `json:"agentName"`
	TargetPath string           `json:"targetPath"`
	Adds       []MCPPlannedItem `json:"adds,omitempty"`
	Updates    []MCPPlannedItem `json:"updates,omitempty"`
	Removes    []MCPPlannedItem `json:"removes,omitempty"`
	Errors     []MCPPlannedItem `json:"errors,omitempty"`
}

// MCPSyncPlan 为 PlanSyncAllMCP 产出的只读变更预览计划，并锁定预检时的服务器快照与目标环境。
type MCPSyncPlan struct {
	EnvID         string                   `json:"envId"`
	EnvLabel      string                   `json:"envLabel"`
	Env           envscan.Environment      `json:"-"`
	Agents        []string                 `json:"agents,omitempty"`
	Servers       []appcfg.MCPServerConfig `json:"-"`
	ByAgent       []MCPAgentSyncPlan       `json:"byAgent,omitempty"`
	Adds          []MCPPlannedItem         `json:"adds,omitempty"`
	Updates       []MCPPlannedItem         `json:"updates,omitempty"`
	Removes       []MCPPlannedItem         `json:"removes,omitempty"`
	Errors        []MCPPlannedItem         `json:"errors,omitempty"`
	files         map[string]mcpFileVersion
	entries       map[mcpRemovalScopeKey][32]byte
	removalHashes map[mcpRemovalScopeKey][32]byte
}

// HasWriteChanges 报告是否存在针对已勾选工具的新增或更新写入。
func (p MCPSyncPlan) HasWriteChanges() bool {
	return len(p.Adds) > 0 || len(p.Updates) > 0
}

// HasRemovals 报告是否存在未勾选工具中真实存在的同 ID 可移除条目。
func (p MCPSyncPlan) HasRemovals() bool {
	return len(p.Removes) > 0
}

// HasAnyChanges 报告是否存在任何新增、更新或潜在移除项。
func (p MCPSyncPlan) HasAnyChanges() bool {
	return p.HasWriteChanges() || p.HasRemovals()
}

// WriteCount 返回新增与更新项总数。
func (p MCPSyncPlan) WriteCount() int {
	return len(p.Adds) + len(p.Updates)
}

// TotalCount 返回在指定 removeUnchecked 模式下将执行的变更总数。
func (p MCPSyncPlan) TotalCount(removeUnchecked bool) int {
	n := p.WriteCount()
	if removeUnchecked {
		n += len(p.Removes)
	}
	return n
}

// Execute 严格按当前预检快照执行同步，并将允许删除的范围精确锁定在 p.Removes 内。
func (p MCPSyncPlan) Execute(snapDir string, maxSnaps int, includeRemovals bool) []SyncReport {
	return ExecuteMCPSyncPlan(p, snapDir, maxSnaps, includeRemovals)
}

// ExecuteMCPSyncPlan 严格按预检快照 plan 执行全量同步：
// 锁定 plan.Servers、plan.Env 与 plan.Agents，并在 includeRemovals 为 true 时仅允许移除 plan.Removes
// 中已向用户展示并确认的精确条目（EnforceRemovalScope: true），杜绝预览期间新增到其他未勾选工具中的同 ID 配置被误删。
func ExecuteMCPSyncPlan(plan MCPSyncPlan, snapDir string, maxSnaps int, includeRemovals bool) []SyncReport {
	servers := make([]appcfg.MCPServerConfig, len(plan.Servers))
	for i, srv := range plan.Servers {
		servers[i] = cloneMCPServer(srv)
	}
	agents := append([]string(nil), plan.Agents...)
	if len(agents) == 0 {
		agents = SupportedMCPAgents()
	}
	removeUnchecked := includeRemovals && len(plan.Removes) > 0
	var allowedRemovals []MCPPlannedItem
	if removeUnchecked {
		allowedRemovals = append([]MCPPlannedItem(nil), plan.Removes...)
	}
	// Recheck all selected targets before any worker starts. In particular a
	// previously identical entry must not turn into an unconfirmed update.
	current := PlanSyncAllMCP(servers, plan.Env, agents)
	for k, hash := range plan.entries {
		if now, ok := current.entries[k]; !ok || now != hash {
			return []SyncReport{mcpPreviewConflict(plan.EnvID, k.agentID, k.canonicalPath)}
		}
	}
	for k := range current.entries {
		if _, ok := plan.entries[k]; !ok {
			return []SyncReport{mcpPreviewConflict(plan.EnvID, k.agentID, k.canonicalPath)}
		}
	}
	for _, it := range allowedRemovals {
		key := mcpRemovalScopeKey{it.AgentID, strings.ToLower(filepath.Clean(it.TargetPath)), it.ServerID}
		if hash, ok := current.removalHashes[key]; !ok || hash != plan.removalHashes[key] {
			return []SyncReport{mcpPreviewConflict(plan.EnvID, it.AgentID, it.TargetPath)}
		}
	}
	return SyncAllMCPWithOptions(servers, plan.Env, agents, snapDir, maxSnaps, SyncAllMCPOptions{
		RemoveUnchecked:     removeUnchecked,
		AllowedRemovals:     allowedRemovals,
		EnforceRemovalScope: true,
		preview:             &current,
	})
}

func mcpPreviewConflict(envID, agentID, path string) SyncReport {
	return SyncReport{EnvID: envID, AgentID: agentID, TargetPath: path, Action: "conflict",
		Error: i18n.Tf("t_err_envmgr_changed", i18n.Args{"name": path})}
}

type mcpRemovalScopeKey struct {
	agentID       string
	canonicalPath string
	serverID      string
}

type mcpRemovalScope struct {
	enforced       bool
	byAgentAndPath map[mcpRemovalScopeKey]bool
	byAgentOnly    map[mcpRemovalScopeKey]bool
	byPathOnly     map[mcpRemovalScopeKey]bool
}

func buildMCPRemovalScope(opts SyncAllMCPOptions) mcpRemovalScope {
	enforced := opts.EnforceRemovalScope || len(opts.AllowedRemovals) > 0
	if !enforced {
		return mcpRemovalScope{}
	}
	sc := mcpRemovalScope{enforced: true}
	for _, it := range opts.AllowedRemovals {
		if it.Action != "" && it.Action != MCPPlanRemove {
			continue
		}
		serverID := strings.TrimSpace(it.ServerID)
		if serverID == "" {
			continue
		}
		normAgent := ""
		if strings.TrimSpace(it.AgentID) != "" {
			normAgent = normalizeAgentID(it.AgentID)
		}
		canonPath := ""
		if p := strings.TrimSpace(it.TargetPath); p != "" {
			canonPath = strings.ToLower(filepath.Clean(p))
		}
		switch {
		case normAgent != "" && canonPath != "":
			if sc.byAgentAndPath == nil {
				sc.byAgentAndPath = make(map[mcpRemovalScopeKey]bool, len(opts.AllowedRemovals))
			}
			sc.byAgentAndPath[mcpRemovalScopeKey{agentID: normAgent, canonicalPath: canonPath, serverID: serverID}] = true
		case normAgent != "":
			if sc.byAgentOnly == nil {
				sc.byAgentOnly = make(map[mcpRemovalScopeKey]bool, len(opts.AllowedRemovals))
			}
			sc.byAgentOnly[mcpRemovalScopeKey{agentID: normAgent, serverID: serverID}] = true
		case canonPath != "":
			if sc.byPathOnly == nil {
				sc.byPathOnly = make(map[mcpRemovalScopeKey]bool, len(opts.AllowedRemovals))
			}
			sc.byPathOnly[mcpRemovalScopeKey{canonicalPath: canonPath, serverID: serverID}] = true
		}
	}
	return sc
}

func (s mcpRemovalScope) allows(at resolvedMCPAgentTarget, serverID string) bool {
	if !s.enforced {
		return true
	}
	if serverID == "" {
		return false
	}
	if s.byAgentAndPath != nil && s.byAgentAndPath[mcpRemovalScopeKey{agentID: at.normAgent, canonicalPath: at.canonicalKey, serverID: serverID}] {
		return true
	}
	if s.byAgentOnly != nil && s.byAgentOnly[mcpRemovalScopeKey{agentID: at.normAgent, serverID: serverID}] {
		return true
	}
	if s.byPathOnly != nil && at.canonicalKey != "" && s.byPathOnly[mcpRemovalScopeKey{canonicalPath: at.canonicalKey, serverID: serverID}] {
		return true
	}
	return false
}

type resolvedMCPAgentTarget struct {
	rawAgent     string
	normAgent    string
	targetPath   string
	canonicalKey string
	format       formats.Format
	ok           bool
}

func resolveMCPAgentTargets(agents []string, env envscan.Environment) []resolvedMCPAgentTarget {
	if len(agents) == 0 {
		agents = SupportedMCPAgents()
	}
	out := make([]resolvedMCPAgentTarget, len(agents))
	for i, agentID := range agents {
		normAgent := normalizeAgentID(agentID)
		targetPath, format, ok := MCPTargetPath(normAgent, env)
		canonicalKey := ""
		if ok && targetPath != "" {
			canonicalKey = strings.ToLower(filepath.Clean(targetPath))
		}
		out[i] = resolvedMCPAgentTarget{
			rawAgent:     agentID,
			normAgent:    normAgent,
			targetPath:   targetPath,
			canonicalKey: canonicalKey,
			format:       format,
			ok:           ok,
		}
	}
	return out
}

func isServerEnabledForTarget(srv appcfg.MCPServerConfig, at resolvedMCPAgentTarget) bool {
	if srv.Disabled {
		return false
	}
	if at.normAgent == "cline" && srv.EnabledAgents["cline_cli"] {
		return true
	}
	if srv.EnabledAgents[at.rawAgent] {
		return true
	}
	if at.normAgent != at.rawAgent && srv.EnabledAgents[at.normAgent] {
		return true
	}
	return false
}

// PlanSyncAllMCP 只读扫描目标环境各 Agent 现有 MCP 配置文件，精确计算将新增、将更新以及未勾选工具中真实存在的同 ID 条目，
// 全程绝不写入或创建任何磁盘文件与快照。
func PlanSyncAllMCP(servers []appcfg.MCPServerConfig, env envscan.Environment, agents []string) MCPSyncPlan {
	effectiveAgents := agents
	if len(effectiveAgents) == 0 {
		effectiveAgents = SupportedMCPAgents()
	} else {
		effectiveAgents = append([]string(nil), effectiveAgents...)
	}
	lockedServers := make([]appcfg.MCPServerConfig, len(servers))
	for i, srv := range servers {
		lockedServers[i] = cloneMCPServer(srv)
	}

	plan := MCPSyncPlan{
		EnvID:         env.ID,
		EnvLabel:      envDisplayLabel(env),
		Env:           env,
		Agents:        effectiveAgents,
		Servers:       lockedServers,
		files:         make(map[string]mcpFileVersion),
		entries:       make(map[mcpRemovalScopeKey][32]byte),
		removalHashes: make(map[mcpRemovalScopeKey][32]byte),
	}
	if len(lockedServers) == 0 {
		return plan
	}

	agentTargets := resolveMCPAgentTargets(effectiveAgents, env)

	type orderedPlanItem struct {
		order int
		item  MCPPlannedItem
	}

	orderedItems := make([]orderedPlanItem, 0)
	batchByPath := make(map[string]*mcpTargetBatch, len(agentTargets))
	batches := make([]*mcpTargetBatch, 0, len(agentTargets))

	order := 0
	for _, srv := range lockedServers {
		serverID := mcpServerKey(srv)
		serverName := strings.TrimSpace(srv.Name)
		if serverName == "" {
			serverName = serverID
		}
		needSecrets := false
		if serverID != "" && !srv.Disabled {
			for _, at := range agentTargets {
				if isServerEnabledForTarget(srv, at) {
					needSecrets = true
					break
				}
			}
		}
		resolvedSrv := srv
		if needSecrets {
			resolvedSrv = ResolveMCPServerSecrets(srv)
		}

		for _, at := range agentTargets {
			enabled := isServerEnabledForTarget(srv, at)
			curOrder := order
			order++

			if serverID == "" {
				if enabled {
					orderedItems = append(orderedItems, orderedPlanItem{
						order: curOrder,
						item: MCPPlannedItem{
							AgentID:   at.normAgent,
							AgentName: agentDisplayName(at.normAgent),
							Action:    MCPPlanAdd,
							Error:     i18n.T("t_err_sync_mcp_id_empty"),
						},
					})
				}
				continue
			}

			if !at.ok || at.targetPath == "" {
				if !enabled {
					continue
				}
				orderedItems = append(orderedItems, orderedPlanItem{
					order: curOrder,
					item: MCPPlannedItem{
						AgentID:    at.normAgent,
						AgentName:  agentDisplayName(at.normAgent),
						ServerID:   serverID,
						ServerName: serverName,
						Action:     MCPPlanAdd,
						Error:      i18n.Tf("t_err_sync_mcp_unsupported_agent", i18n.Args{"agent": at.rawAgent}),
					},
				})
				continue
			}

			batch, exists := batchByPath[at.canonicalKey]
			if !exists {
				batch = &mcpTargetBatch{
					canonicalKey: at.canonicalKey,
					targetPath:   at.targetPath,
					format:       at.format,
					primaryAgent: at.normAgent,
				}
				batchByPath[at.canonicalKey] = batch
				batches = append(batches, batch)
			}
			opSrv := srv
			if enabled {
				opSrv = resolvedSrv
			}
			batch.ops = append(batch.ops, mcpTargetOp{
				order:    curOrder,
				agentID:  at.normAgent,
				serverID: serverID,
				server:   opSrv,
				enabled:  enabled,
			})
		}
	}

	batchResults := make([][]orderedPlanItem, len(batches))
	if len(batches) == 1 {
		for _, it := range planMCPTargetBatch(batches[0]) {
			batchResults[0] = append(batchResults[0], orderedPlanItem{order: it.order, item: it.item})
		}
	} else if len(batches) > 1 {
		workers := len(batches)
		if workers > syncAllMCPMaxWorkers {
			workers = syncAllMCPMaxWorkers
		}
		jobs := make(chan int, len(batches))
		for i := range batches {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					items := planMCPTargetBatch(batches[idx])
					out := make([]orderedPlanItem, len(items))
					for k, it := range items {
						out[k] = orderedPlanItem{order: it.order, item: it.item}
					}
					batchResults[idx] = out
				}
			}()
		}
		wg.Wait()
	}

	for i, res := range batchResults {
		batch := batches[i]
		plan.files[batch.canonicalKey] = batch.fileVersion
		for _, op := range batch.ops {
			key := mcpRemovalScopeKey{op.agentID, batch.canonicalKey, op.serverID}
			hash := batch.fileVersion.hash
			if digest, ok := batch.original[key]; ok && !op.enabled {
				hash = digest
			}
			if op.enabled {
				plan.entries[key] = hash
			} else {
				plan.removalHashes[key] = hash
			}
		}
		orderedItems = append(orderedItems, res...)
	}
	sort.Slice(orderedItems, func(i, j int) bool {
		return orderedItems[i].order < orderedItems[j].order
	})

	byAgentMap := make(map[string]*MCPAgentSyncPlan, len(agentTargets))
	for _, entry := range orderedItems {
		it := entry.item
		agPlan, exists := byAgentMap[it.AgentID]
		if !exists {
			agPlan = &MCPAgentSyncPlan{
				AgentID:    it.AgentID,
				AgentName:  it.AgentName,
				TargetPath: it.TargetPath,
			}
			byAgentMap[it.AgentID] = agPlan
		}
		if agPlan.TargetPath == "" && it.TargetPath != "" {
			agPlan.TargetPath = it.TargetPath
		}
		if it.Error != "" {
			plan.Errors = append(plan.Errors, it)
			agPlan.Errors = append(agPlan.Errors, it)
			continue
		}
		switch it.Action {
		case MCPPlanAdd:
			plan.Adds = append(plan.Adds, it)
			agPlan.Adds = append(agPlan.Adds, it)
		case MCPPlanUpdate:
			plan.Updates = append(plan.Updates, it)
			agPlan.Updates = append(agPlan.Updates, it)
		case MCPPlanRemove:
			plan.Removes = append(plan.Removes, it)
			agPlan.Removes = append(agPlan.Removes, it)
		}
	}

	seenAgent := make(map[string]bool, len(byAgentMap))
	for _, at := range agentTargets {
		if seenAgent[at.normAgent] {
			continue
		}
		if agPlan, ok := byAgentMap[at.normAgent]; ok {
			seenAgent[at.normAgent] = true
			plan.ByAgent = append(plan.ByAgent, *agPlan)
		}
	}
	return plan
}

type orderedPlannedMCPItem struct {
	order int
	item  MCPPlannedItem
}

func makePlannedMCPItem(op mcpTargetOp, targetPath string, action MCPPlannedAction, errMsg string) MCPPlannedItem {
	name := strings.TrimSpace(op.server.Name)
	if name == "" {
		name = op.serverID
	}
	return MCPPlannedItem{
		AgentID:    op.agentID,
		AgentName:  agentDisplayName(op.agentID),
		TargetPath: targetPath,
		ServerID:   op.serverID,
		ServerName: name,
		Action:     action,
		Error:      errMsg,
	}
}

func planMCPTargetBatch(batch *mcpTargetBatch) []orderedPlannedMCPItem {
	out := make([]orderedPlannedMCPItem, 0, len(batch.ops))
	validOps := make([]mcpTargetOp, 0, len(batch.ops))
	hasEnabled := false

	for _, op := range batch.ops {
		if op.enabled {
			if err := validateMCPServerForAgent(op.server, op.agentID); err != nil {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, err.Error()),
				})
				continue
			}
			hasEnabled = true
		}
		validOps = append(validOps, op)
	}
	if len(validOps) == 0 {
		return out
	}

	rawBytes, err := os.ReadFile(batch.targetPath)
	existed := true
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			existed = false
			rawBytes = nil
		} else {
			errMsg := i18n.FormatError(i18n.NewError("t_err_sync_mcp_read_config_failed", "Failed to read configuration file", nil, err))
			for _, op := range validOps {
				if op.enabled {
					out = append(out, orderedPlannedMCPItem{
						order: op.order,
						item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, errMsg),
					})
				}
			}
			return out
		}
	}
	batch.fileVersion = mcpFileVersion{existed, sha256.Sum256(rawBytes)}
	if !existed {
		if !hasEnabled {
			return out
		}
		for _, op := range validOps {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, ""),
				})
			}
		}
		return out
	}

	origText := string(rawBytes)
	switch batch.format {
	case formats.FormatJSON, formats.FormatJSONC:
		out = append(out, planBatchJSONMCPChanges(batch, origText, validOps)...)
	case formats.FormatTOML:
		out = append(out, planBatchTOMLMCPChanges(batch, origText, validOps)...)
	case formats.FormatYAML:
		out = append(out, planBatchYAMLMCPChanges(batch, origText, validOps)...)
	default:
		errMsg := i18n.FormatError(i18n.NewError("t_err_sync_mcp_unsupported_format", "Unsupported MCP config format: {format}", i18n.Args{"format": batch.format}, nil))
		for _, op := range validOps {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, errMsg),
				})
			}
		}
	}
	return out
}

func planBatchJSONMCPChanges(batch *mcpTargetBatch, origText string, ops []mcpTargetOp) []orderedPlannedMCPItem {
	var out []orderedPlannedMCPItem
	if strings.TrimSpace(origText) == "" {
		for _, op := range ops {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, ""),
				})
			}
		}
		return out
	}

	root, err := formats.ParseJSONObject(origText)
	if err != nil {
		errMsg := i18n.FormatError(err)
		for _, op := range ops {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, errMsg),
				})
			}
		}
		return out
	}

	batch.original = make(map[mcpRemovalScopeKey][32]byte, len(ops))
	for _, op := range ops {
		containerPath := jsonMCPContainerPath(op.agentID, root)
		serversMap, _, lookupErr := lookupJSONMCPContainer(root, containerPath, "t_err_sync_mcp_container_not_object")
		if lookupErr != nil {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, i18n.FormatError(lookupErr)),
				})
			}
			continue
		}

		prevRaw, exists := serversMap[op.serverID]
		if exists && !op.enabled {
			if encoded, err := json.Marshal(prevRaw); err == nil {
				batch.original[mcpRemovalScopeKey{op.agentID, batch.canonicalKey, op.serverID}] = sha256.Sum256(encoded)
			}
		}
		if !op.enabled {
			if exists {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanRemove, ""),
				})
			}
			continue
		}

		var prevMap map[string]any
		if casted, ok := prevRaw.(map[string]any); ok {
			prevMap = casted
		}
		newEntry, berr := buildJSONMCPEntry(op.agentID, op.server, prevMap)
		if berr != nil {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, i18n.FormatError(berr)),
			})
			continue
		}
		if !exists {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, ""),
			})
			continue
		}
		if !jsonMCPEntryEqual(prevRaw, newEntry) {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanUpdate, ""),
			})
		}
	}
	return out
}

func jsonMCPEntryEqual(existing any, next map[string]any) bool {
	a, err1 := json.Marshal(existing)
	b, err2 := json.Marshal(next)
	if err1 != nil || err2 != nil {
		return false
	}
	return bytes.Equal(a, b)
}

func tomlMCPEntryExists(agentID string, root map[string]any, serverID string) bool {
	if root == nil {
		return false
	}
	if isTOMLArrayMCPAgent(agentID) {
		return tomlArrayMCPEntryExists(agentID, root, serverID)
	}
	if tbl, ok := root["mcp_servers"].(map[string]any); ok {
		if _, exists := tbl[serverID]; exists {
			return true
		}
	}
	if agentID == "codex" {
		if mcpMap, ok := root["mcp"].(map[string]any); ok {
			if legacy, ok := mcpMap["servers"].(map[string]any); ok {
				if _, exists := legacy[serverID]; exists {
					return true
				}
			}
		}
	}
	return false
}

func planBatchTOMLMCPChanges(batch *mcpTargetBatch, origText string, ops []mcpTargetOp) []orderedPlannedMCPItem {
	var out []orderedPlannedMCPItem
	if strings.TrimSpace(origText) == "" {
		for _, op := range ops {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, ""),
				})
			}
		}
		return out
	}

	root, err := formats.ParseTOML(origText)
	if err != nil {
		errMsg := i18n.FormatError(err)
		for _, op := range ops {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, errMsg),
				})
			}
		}
		return out
	}

	for _, op := range ops {
		exists := tomlMCPEntryExists(op.agentID, root, op.serverID)
		if !op.enabled {
			if !exists {
				continue
			}
			_, changed, aerr := applyTOMLMCPChange(op.agentID, origText, op.serverID, op.server, false)
			if aerr == nil && changed {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanRemove, ""),
				})
			}
			continue
		}

		next, _, aerr := applyTOMLMCPChange(op.agentID, origText, op.serverID, op.server, true)
		if aerr != nil {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, i18n.FormatError(aerr)),
			})
			continue
		}
		if !exists {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, ""),
			})
		} else if next != origText {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanUpdate, ""),
			})
		}
	}
	return out
}

func yamlMCPEntryExists(agentID, raw, serverID string) (bool, error) {
	if agentID == "dsh" {
		return dshYAMLMCPServerExists(raw, serverID)
	}
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return false, i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return false, nil
	}
	rootMap := doc.Content[0]
	if rootMap.Kind == yaml.ScalarNode && (rootMap.Tag == "!!null" || strings.TrimSpace(rootMap.Value) == "") {
		return false, nil
	}
	if rootMap.Kind != yaml.MappingNode {
		return false, i18n.NewError("t_err_formats_yaml_syntax", "YAML root must be a mapping", nil, nil)
	}
	containerNode := yamlMapLookup(rootMap, yamlMCPContainerKey(agentID))
	if containerNode == nil {
		return false, nil
	}
	if agentID == "continue" && containerNode.Kind == yaml.SequenceNode {
		return yamlSeqFindByName(containerNode, serverID) >= 0, nil
	}
	if containerNode.Kind == yaml.MappingNode {
		return yamlMapLookup(containerNode, serverID) != nil, nil
	}
	return false, nil
}

func planBatchYAMLMCPChanges(batch *mcpTargetBatch, origText string, ops []mcpTargetOp) []orderedPlannedMCPItem {
	var out []orderedPlannedMCPItem
	if strings.TrimSpace(origText) == "" {
		for _, op := range ops {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, ""),
				})
			}
		}
		return out
	}

	for _, op := range ops {
		exists, perr := yamlMCPEntryExists(op.agentID, origText, op.serverID)
		if perr != nil {
			if op.enabled {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, i18n.FormatError(perr)),
				})
			}
			continue
		}
		if !op.enabled {
			if !exists {
				continue
			}
			_, changed, aerr := applyYAMLMCPChange(op.agentID, origText, op.serverID, op.server, false)
			if aerr == nil && changed {
				out = append(out, orderedPlannedMCPItem{
					order: op.order,
					item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanRemove, ""),
				})
			}
			continue
		}

		next, _, aerr := applyYAMLMCPChange(op.agentID, origText, op.serverID, op.server, true)
		if aerr != nil {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, i18n.FormatError(aerr)),
			})
			continue
		}
		if !exists {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanAdd, ""),
			})
		} else if next != origText {
			out = append(out, orderedPlannedMCPItem{
				order: op.order,
				item:  makePlannedMCPItem(op, batch.targetPath, MCPPlanUpdate, ""),
			})
		}
	}
	return out
}

// SyncAllMCP 批量将统一 MCP 服务器列表双向同步至目标环境下各支持 Agent（含移除已取消勾选工具中的同 ID 条目）；
// UI 确认流应优先使用 PlanSyncAllMCP + ExecuteMCPSyncPlan 并显式锁定删除范围。
func SyncAllMCP(servers []appcfg.MCPServerConfig, env envscan.Environment, snapDir string, maxSnaps int) []SyncReport {
	return SyncAllMCPWithOptions(servers, env, SupportedMCPAgents(), snapDir, maxSnaps, SyncAllMCPOptions{
		RemoveUnchecked: true,
	})
}

// SyncAllMCPWithOptions 按指定目标 Agent 列表与选项批量同步 MCP 服务器列表；
// 按规范化目标文件路径倒排聚合，每条服务器仅解密一次凭据，每个目标文件仅读取、校验、快照并原子落盘一次，
// 写前字节完全一致时直接跳过无变化写入，并在多个独立目标文件间受限并发执行。
func SyncAllMCPWithOptions(servers []appcfg.MCPServerConfig, env envscan.Environment, agents []string, snapDir string, maxSnaps int, opts SyncAllMCPOptions) []SyncReport {
	if len(servers) == 0 {
		return make([]SyncReport, 0)
	}
	agentTargets := resolveMCPAgentTargets(agents, env)
	removalScope := buildMCPRemovalScope(opts)
	var writes map[mcpRemovalScopeKey]bool
	if plan := opts.preview; plan != nil {
		writes = make(map[mcpRemovalScopeKey]bool)
		for _, items := range [][]MCPPlannedItem{plan.Adds, plan.Updates, plan.Errors} {
			for _, it := range items {
				writes[mcpRemovalScopeKey{it.AgentID, strings.ToLower(filepath.Clean(it.TargetPath)), it.ServerID}] = true
			}
		}
	}

	orderedReports := make([]orderedSyncReport, 0)
	batchByPath := make(map[string]*mcpTargetBatch, len(agentTargets))
	batches := make([]*mcpTargetBatch, 0, len(agentTargets))

	order := 0
	for _, srv := range servers {
		serverID := mcpServerKey(srv)
		needSecrets := false
		if serverID != "" && !srv.Disabled {
			for _, at := range agentTargets {
				if isServerEnabledForTarget(srv, at) {
					needSecrets = true
					break
				}
			}
		}
		resolvedSrv := srv
		if needSecrets {
			resolvedSrv = ResolveMCPServerSecrets(srv)
		}

		for _, at := range agentTargets {
			enabled := isServerEnabledForTarget(srv, at)
			if enabled && writes != nil && !writes[mcpRemovalScopeKey{at.normAgent, at.canonicalKey, serverID}] {
				continue
			}
			if !enabled {
				if !opts.RemoveUnchecked || !removalScope.allows(at, serverID) {
					continue
				}
			}
			curOrder := order
			order++

			if serverID == "" {
				action := "upsert"
				if !enabled {
					action = "remove"
				}
				orderedReports = append(orderedReports, orderedSyncReport{
					order: curOrder,
					report: SyncReport{
						AgentID: at.normAgent,
						EnvID:   env.ID,
						Action:  action,
						Error:   i18n.T("t_err_sync_mcp_id_empty"),
					},
				})
				continue
			}

			if !at.ok || at.targetPath == "" {
				if !enabled {
					continue
				}
				orderedReports = append(orderedReports, orderedSyncReport{
					order: curOrder,
					report: SyncReport{
						AgentID: at.normAgent,
						EnvID:   env.ID,
						Action:  "upsert",
						Error:   i18n.Tf("t_err_sync_mcp_unsupported_agent", i18n.Args{"agent": at.rawAgent}),
					},
				})
				continue
			}

			batch, exists := batchByPath[at.canonicalKey]
			if !exists {
				batch = &mcpTargetBatch{
					canonicalKey: at.canonicalKey,
					targetPath:   at.targetPath,
					format:       at.format,
					primaryAgent: at.normAgent,
				}
				batchByPath[at.canonicalKey] = batch
				batches = append(batches, batch)
			}
			opSrv := srv
			if enabled {
				opSrv = resolvedSrv
			}
			batch.ops = append(batch.ops, mcpTargetOp{
				order:    curOrder,
				agentID:  at.normAgent,
				serverID: serverID,
				server:   opSrv,
				enabled:  enabled,
			})
		}
	}

	if opts.preview != nil {
		for _, batch := range batches {
			version, ok := opts.preview.files[batch.canonicalKey]
			if !ok {
				return []SyncReport{mcpPreviewConflict(env.ID, batch.primaryAgent, batch.targetPath)}
			}
			batch.fileVersion = version
			batch.checkVersion = true
		}
	}
	if len(batches) == 1 {
		orderedReports = append(orderedReports, syncMCPTargetBatch(batches[0], env, snapDir, maxSnaps)...)
	} else if len(batches) > 1 {
		batchResults := make([][]orderedSyncReport, len(batches))
		workers := len(batches)
		if workers > syncAllMCPMaxWorkers {
			workers = syncAllMCPMaxWorkers
		}
		jobs := make(chan int, len(batches))
		for i := range batches {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					batchResults[idx] = syncMCPTargetBatch(batches[idx], env, snapDir, maxSnaps)
				}
			}()
		}
		wg.Wait()

		for _, res := range batchResults {
			orderedReports = append(orderedReports, res...)
		}
	}

	sort.Slice(orderedReports, func(i, j int) bool {
		return orderedReports[i].order < orderedReports[j].order
	})
	reports := make([]SyncReport, 0, len(orderedReports))
	for _, item := range orderedReports {
		reports = append(reports, item.report)
	}
	return reports
}

func syncMCPTargetBatch(batch *mcpTargetBatch, env envscan.Environment, snapDir string, maxSnaps int) []orderedSyncReport {
	out := make([]orderedSyncReport, 0, len(batch.ops))
	validOps := make([]mcpTargetOp, 0, len(batch.ops))
	hasEnabled := false

	for _, op := range batch.ops {
		if op.enabled {
			if err := validateMCPServerForAgent(op.server, op.agentID); err != nil {
				out = append(out, orderedSyncReport{
					order: op.order,
					report: SyncReport{
						AgentID:    op.agentID,
						EnvID:      env.ID,
						TargetPath: batch.targetPath,
						Action:     "upsert",
						Error:      err.Error(),
					},
				})
				continue
			}
			hasEnabled = true
		}
		validOps = append(validOps, op)
	}
	if len(validOps) == 0 {
		return out
	}

	rawBytes, err := os.ReadFile(batch.targetPath)
	existed := true
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			existed = false
			rawBytes = nil
		} else {
			errMsg := i18n.FormatError(i18n.NewError("t_err_sync_mcp_read_config_failed", "Failed to read configuration file", nil, err))
			for _, op := range validOps {
				out = append(out, orderedSyncReport{
					order:  op.order,
					report: makeBatchOpReport(op, env.ID, batch.targetPath, false, "", false, errMsg),
				})
			}
			return out
		}
	}
	if batch.checkVersion && batch.fileVersion != (mcpFileVersion{existed, sha256.Sum256(rawBytes)}) {
		return []orderedSyncReport{{order: validOps[0].order, report: mcpPreviewConflict(env.ID, batch.primaryAgent, batch.targetPath)}}
	}
	if !existed && !hasEnabled {
		return out
	}

	origText := string(rawBytes)
	var curText string
	var appliedOps []mcpTargetOp
	var opFailures []orderedSyncReport

	switch batch.format {
	case formats.FormatJSON, formats.FormatJSONC:
		curText, appliedOps, opFailures = applyBatchJSONMCPChanges(batch, env.ID, existed, origText, validOps)
	case formats.FormatTOML:
		curText, appliedOps, opFailures = applyBatchSequentialMCPChanges(batch, env.ID, existed, origText, validOps, applyTOMLMCPChange)
	case formats.FormatYAML:
		curText, appliedOps, opFailures = applyBatchSequentialMCPChanges(batch, env.ID, existed, origText, validOps, applyYAMLMCPChange)
	default:
		errMsg := i18n.FormatError(i18n.NewError("t_err_sync_mcp_unsupported_format", "Unsupported MCP config format: {format}", i18n.Args{"format": batch.format}, nil))
		for _, op := range validOps {
			opFailures = append(opFailures, orderedSyncReport{
				order:  op.order,
				report: makeBatchOpReport(op, env.ID, batch.targetPath, existed, "", false, errMsg),
			})
		}
	}
	out = append(out, opFailures...)
	if len(appliedOps) == 0 {
		return out
	}

	// 目标文件已存在且写前输出与原文逐字节一致时跳过快照与原子落盘，避免无意义的写盘与客户端重载提示。
	if existed && curText == origText {
		return out
	}

	if err := formats.Validate(batch.format, curText); err != nil {
		errMsg := i18n.FormatError(i18n.NewError("t_err_sync_mcp_validate_failed", "Syntax validation failed before write", nil, err))
		for _, op := range appliedOps {
			out = append(out, orderedSyncReport{
				order:  op.order,
				report: makeBatchOpReport(op, env.ID, batch.targetPath, existed, "", false, errMsg),
			})
		}
		return out
	}

	snapPath := ""
	if existed {
		meta, serr := appcfg.CreateSnapshot(snapDir, batch.primaryAgent, batch.targetPath, maxSnaps)
		if serr != nil {
			errMsg := i18n.FormatError(i18n.NewError("t_err_sync_mcp_snapshot_failed", "Failed to create configuration snapshot", nil, serr))
			for _, op := range appliedOps {
				out = append(out, orderedSyncReport{
					order:  op.order,
					report: makeBatchOpReport(op, env.ID, batch.targetPath, existed, "", false, errMsg),
				})
			}
			return out
		}
		snapPath = meta.SnapPath
	}

	if err := appcfg.AtomicWriteFile(batch.targetPath, []byte(curText), 0o600); err != nil {
		errMsg := i18n.FormatError(i18n.NewError("t_err_sync_mcp_atomic_write_failed", "Failed to atomically write configuration file", nil, err))
		for _, op := range appliedOps {
			out = append(out, orderedSyncReport{
				order:  op.order,
				report: makeBatchOpReport(op, env.ID, batch.targetPath, existed, snapPath, false, errMsg),
			})
		}
		return out
	}

	for _, op := range appliedOps {
		out = append(out, orderedSyncReport{
			order:  op.order,
			report: makeBatchOpReport(op, env.ID, batch.targetPath, existed, snapPath, true, ""),
		})
	}
	return out
}

func makeBatchOpReport(op mcpTargetOp, envID, targetPath string, existed bool, snapPath string, success bool, errMsg string) SyncReport {
	action := "upsert"
	if !op.enabled {
		action = "remove"
	}
	return SyncReport{
		AgentID:       op.agentID,
		EnvID:         envID,
		TargetPath:    targetPath,
		SnapshotPath:  snapPath,
		ExistedBefore: existed,
		Action:        action,
		Success:       success,
		Error:         errMsg,
	}
}

func applyBatchJSONMCPChanges(batch *mcpTargetBatch, envID string, existed bool, origText string, ops []mcpTargetOp) (string, []mcpTargetOp, []orderedSyncReport) {
	curRaw := origText
	if strings.TrimSpace(curRaw) == "" {
		hasEnabled := false
		for _, op := range ops {
			if op.enabled {
				hasEnabled = true
				break
			}
		}
		if !hasEnabled {
			return origText, nil, nil
		}
		curRaw = "{}\n"
	}

	root, err := formats.ParseJSONObject(curRaw)
	if err != nil {
		errMsg := i18n.FormatError(err)
		failures := make([]orderedSyncReport, 0, len(ops))
		for _, op := range ops {
			failures = append(failures, orderedSyncReport{
				order:  op.order,
				report: makeBatchOpReport(op, envID, batch.targetPath, existed, "", false, errMsg),
			})
		}
		return origText, nil, failures
	}

	containers := make(map[string]map[string]any, 1)
	containerPaths := make(map[string][]string, 1)
	containerOrder := make([]string, 0, 1)
	containerChanged := make(map[string]bool, 1)
	containerErrs := make(map[string]string, 1)

	applied := make([]mcpTargetOp, 0, len(ops))
	var failures []orderedSyncReport

	for _, op := range ops {
		containerPath := jsonMCPContainerPath(op.agentID, root)
		pathKey := jsonMCPContainerPathKey(containerPath)
		if errMsg, bad := containerErrs[pathKey]; bad {
			failures = append(failures, orderedSyncReport{
				order:  op.order,
				report: makeBatchOpReport(op, envID, batch.targetPath, existed, "", false, errMsg),
			})
			continue
		}
		serversMap, loaded := containers[pathKey]
		if !loaded {
			existingMap, exists, lookupErr := lookupJSONMCPContainer(root, containerPath, "t_err_sync_mcp_container_not_object")
			if lookupErr != nil {
				errMsg := i18n.FormatError(lookupErr)
				containerErrs[pathKey] = errMsg
				failures = append(failures, orderedSyncReport{
					order:  op.order,
					report: makeBatchOpReport(op, envID, batch.targetPath, existed, "", false, errMsg),
				})
				continue
			}
			if exists && existingMap != nil {
				serversMap = existingMap
			} else {
				serversMap = map[string]any{}
			}
			containers[pathKey] = serversMap
			containerPaths[pathKey] = containerPath
			containerOrder = append(containerOrder, pathKey)
		}

		if op.enabled {
			var existingEntry map[string]any
			if prev, ok := serversMap[op.serverID].(map[string]any); ok {
				existingEntry = prev
			}
			entry, berr := buildJSONMCPEntry(op.agentID, op.server, existingEntry)
			if berr != nil {
				failures = append(failures, orderedSyncReport{
					order:  op.order,
					report: makeBatchOpReport(op, envID, batch.targetPath, existed, "", false, i18n.FormatError(berr)),
				})
				continue
			}
			serversMap[op.serverID] = entry
			containerChanged[pathKey] = true
			applied = append(applied, op)
		} else {
			if _, exists := serversMap[op.serverID]; !exists {
				continue
			}
			delete(serversMap, op.serverID)
			containerChanged[pathKey] = true
			applied = append(applied, op)
		}
	}

	if len(applied) == 0 {
		return origText, nil, failures
	}

	patched := curRaw
	for _, pathKey := range containerOrder {
		if !containerChanged[pathKey] {
			continue
		}
		next, perr := patchJSONMCPContainerPath(batch.format, patched, containerPaths[pathKey], containers[pathKey])
		if perr != nil {
			errMsg := i18n.FormatError(perr)
			for _, op := range applied {
				failures = append(failures, orderedSyncReport{
					order:  op.order,
					report: makeBatchOpReport(op, envID, batch.targetPath, existed, "", false, errMsg),
				})
			}
			return origText, nil, failures
		}
		patched = next
	}

	return patched, applied, failures
}

func patchJSONMCPContainerPath(format formats.Format, raw string, containerPath []string, serversMap map[string]any) (string, error) {
	patched, err := formats.PatchJSONPath(raw, containerPath, serversMap)
	if err != nil {
		return "", err
	}
	if len(containerPath) == 1 && format == formats.FormatJSONC && formats.HasJSONCComments(raw) && !formats.HasJSONCComments(patched) {
		containerKey := containerPath[0]
		if inserted, ok := insertTopLevelJSONCKey(raw, containerKey, serversMap); ok {
			if vErr := formats.Validate(formats.FormatJSONC, inserted); vErr == nil {
				if verified, pErr := formats.ParseJSONObject(inserted); pErr == nil {
					if _, hasKey := verified[containerKey]; hasKey {
						return inserted, nil
					}
				}
			}
		}
	}
	return patched, nil
}

func applyBatchSequentialMCPChanges(
	batch *mcpTargetBatch,
	envID string,
	existed bool,
	origText string,
	ops []mcpTargetOp,
	applyFn func(agentID, raw, serverID string, server appcfg.MCPServerConfig, enabled bool) (string, bool, error),
) (string, []mcpTargetOp, []orderedSyncReport) {
	cur := origText
	applied := make([]mcpTargetOp, 0, len(ops))
	var failures []orderedSyncReport
	for _, op := range ops {
		next, changed, err := applyFn(op.agentID, cur, op.serverID, op.server, op.enabled)
		if err != nil {
			failures = append(failures, orderedSyncReport{
				order:  op.order,
				report: makeBatchOpReport(op, envID, batch.targetPath, existed, "", false, i18n.FormatError(err)),
			})
			continue
		}
		if !op.enabled && !changed {
			continue
		}
		cur = next
		applied = append(applied, op)
	}
	return cur, applied, failures
}

type parsedMCPEntry struct {
	server  appcfg.MCPServerConfig
	enabled bool
}

func parseAgentMCPServers(agentID string, format formats.Format, raw string) ([]parsedMCPEntry, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	switch format {
	case formats.FormatJSON, formats.FormatJSONC:
		root, err := formats.ParseJSONObject(raw)
		if err != nil {
			return nil, err
		}
		serversMap, exists, err := lookupJSONMCPContainer(root, jsonMCPContainerPath(agentID, root), "t_err_sync_mcp_field_not_object")
		if err != nil {
			return nil, err
		}
		if !exists || serversMap == nil {
			return nil, nil
		}
		return parseJSONMCPEntries(agentID, serversMap), nil
	case formats.FormatTOML:
		root, err := formats.ParseTOML(raw)
		if err != nil {
			return nil, err
		}
		if isTOMLArrayMCPAgent(agentID) {
			return parseTOMLArrayAgentMCP(agentID, root), nil
		}
		var out []parsedMCPEntry
		// Codex 容错读取历史错误段落 [mcp.servers]
		if agentID == "codex" {
			if mcpMap, ok := root["mcp"].(map[string]any); ok {
				if legacyServers, ok := mcpMap["servers"].(map[string]any); ok {
					out = append(out, parseTOMLMCPEntries(legacyServers)...)
				}
			}
		}
		if serversMap, ok := root["mcp_servers"].(map[string]any); ok {
			out = append(out, parseTOMLMCPEntries(serversMap)...)
		}
		return out, nil
	case formats.FormatYAML:
		return parseYAMLMCPServers(agentID, raw)
	default:
		return nil, i18n.NewError("t_err_sync_unsupported_format", "Unsupported config format: {format}", i18n.Args{"format": format}, nil)
	}
}

func parseJSONMCPEntries(agentID string, serversMap map[string]any) []parsedMCPEntry {
	keys := sortedMapKeys(serversMap)
	out := make([]parsedMCPEntry, 0, len(keys))
	for _, id := range keys {
		entryMap, ok := serversMap[id].(map[string]any)
		if !ok || entryMap == nil {
			continue
		}
		var parsed parsedMCPEntry
		switch agentID {
		case "opencode", "kilo_cli", "mimo_code":
			parsed, ok = parseOpenCodeMCPEntry(id, entryMap)
		case "zed":
			parsed, ok = parseZedMCPEntry(id, entryMap)
		default:
			parsed, ok = parseStandardJSONMCPEntry(agentID, id, entryMap)
		}
		if ok {
			out = append(out, parsed)
		}
	}
	return out
}

func parseOpenCodeMCPEntry(id string, m map[string]any) (parsedMCPEntry, bool) {
	enabled := true
	if v, ok := m["enabled"].(bool); ok {
		enabled = v
	}
	typ := strings.ToLower(strings.TrimSpace(asString(m["type"])))
	if typ == "" {
		if strings.TrimSpace(asString(m["url"])) != "" {
			typ = "remote"
		} else {
			typ = "local"
		}
	}
	srv := appcfg.MCPServerConfig{
		ID:   id,
		Name: id,
	}
	switch typ {
	case "local", "stdio":
		cmdSlice := asStringSlice(m["command"])
		if len(cmdSlice) == 0 {
			if single := strings.TrimSpace(asString(m["command"])); single != "" {
				cmdSlice = []string{single}
			}
		}
		if len(cmdSlice) == 0 {
			return parsedMCPEntry{}, false
		}
		srv.Transport = "stdio"
		srv.Command = cmdSlice[0]
		if len(cmdSlice) > 1 {
			srv.Args = append([]string{}, cmdSlice[1:]...)
		} else {
			srv.Args = asStringSlice(m["args"])
		}
		srv.Env = asStringMap(m["environment"])
		if len(srv.Env) == 0 {
			srv.Env = asStringMap(m["env"])
		}
	case "remote", "http", "sse":
		u := strings.TrimSpace(asString(m["url"]))
		if u == "" {
			return parsedMCPEntry{}, false
		}
		srv.Transport = "http"
		if typ == "sse" {
			srv.Transport = "sse"
		}
		srv.URL = u
		srv.Headers = asStringMap(m["headers"])
	default:
		return parsedMCPEntry{}, false
	}
	return parsedMCPEntry{server: srv, enabled: enabled}, true
}

func parseStandardJSONMCPEntry(agentID, id string, m map[string]any) (parsedMCPEntry, bool) {
	enabled := true
	if disabled, ok := m["disabled"].(bool); ok && disabled {
		enabled = false
	}
	if dis, ok := m["disable"].(bool); ok && dis {
		enabled = false
	}
	if en, ok := m["enabled"].(bool); ok {
		enabled = en
	}

	rawType := normalizeTransportName(asString(m["type"]))
	httpURL := strings.TrimSpace(asString(m["httpUrl"]))
	serverURL := strings.TrimSpace(asString(m["serverUrl"]))
	rawURL := strings.TrimSpace(asString(m["url"]))
	cmd := strings.TrimSpace(asString(m["command"]))

	srv := appcfg.MCPServerConfig{
		ID:   id,
		Name: id,
	}

	if (agentID == "gemini" || agentID == "qwen_code") && httpURL != "" {
		srv.Transport = "http"
		srv.URL = httpURL
		srv.Headers = asStringMap(m["headers"])
		return parsedMCPEntry{server: srv, enabled: enabled}, true
	}

	effectiveURL := rawURL
	if effectiveURL == "" && serverURL != "" {
		effectiveURL = serverURL
	}
	if effectiveURL == "" && httpURL != "" {
		effectiveURL = httpURL
	}

	transport := rawType
	if transport == "" {
		switch {
		case cmd != "":
			transport = "stdio"
		case (agentID == "gemini" || agentID == "qwen_code") && rawURL != "":
			transport = "sse"
		case effectiveURL != "":
			transport = "http"
		}
	}

	switch transport {
	case "stdio":
		if cmd == "" {
			return parsedMCPEntry{}, false
		}
		srv.Transport = "stdio"
		srv.Command = cmd
		srv.Args = asStringSlice(m["args"])
		srv.Env = asStringMap(m["env"])
	case "http", "sse":
		if effectiveURL == "" {
			return parsedMCPEntry{}, false
		}
		srv.Transport = transport
		srv.URL = effectiveURL
		srv.Headers = asStringMap(m["headers"])
	default:
		return parsedMCPEntry{}, false
	}
	return parsedMCPEntry{server: srv, enabled: enabled}, true
}

func parseTOMLMCPEntries(serversMap map[string]any) []parsedMCPEntry {
	keys := sortedMapKeys(serversMap)
	out := make([]parsedMCPEntry, 0, len(keys))
	for _, id := range keys {
		entryMap, ok := serversMap[id].(map[string]any)
		if !ok || entryMap == nil {
			continue
		}
		enabled := true
		if disabled, ok := entryMap["disabled"].(bool); ok && disabled {
			enabled = false
		}
		if en, ok := entryMap["enabled"].(bool); ok {
			enabled = en
		}
		cmd := strings.TrimSpace(asString(entryMap["command"]))
		rawURL := strings.TrimSpace(asString(entryMap["url"]))
		transport := normalizeTransportName(asString(entryMap["type"]))
		if transport == "" {
			if rawURL != "" {
				transport = "http"
			} else if cmd != "" {
				transport = "stdio"
			}
		}

		srv := appcfg.MCPServerConfig{
			ID:   id,
			Name: id,
		}
		switch transport {
		case "stdio":
			if cmd == "" {
				continue
			}
			srv.Transport = "stdio"
			srv.Command = cmd
			srv.Args = asStringSlice(entryMap["args"])
			srv.Env = asStringMap(entryMap["env"])
		case "http", "sse":
			if rawURL == "" {
				continue
			}
			srv.Transport = transport
			srv.URL = rawURL
			headers := asStringMap(entryMap["http_headers"])
			if len(headers) == 0 {
				headers = asStringMap(entryMap["headers"])
			}
			srv.Headers = headers
		default:
			continue
		}
		out = append(out, parsedMCPEntry{server: srv, enabled: enabled})
	}
	return out
}

func applyJSONMCPChange(agentID string, format formats.Format, raw, serverID string, server appcfg.MCPServerConfig, enabled bool) (string, bool, error) {
	if strings.TrimSpace(raw) == "" {
		if !enabled {
			return raw, false, nil
		}
		raw = "{}\n"
	}
	root, err := formats.ParseJSONObject(raw)
	if err != nil {
		return "", false, err
	}
	containerPath := jsonMCPContainerPath(agentID, root)
	serversMap, exists, err := lookupJSONMCPContainer(root, containerPath, "t_err_sync_mcp_container_not_object")
	if err != nil {
		return "", false, err
	}
	if !exists || serversMap == nil {
		serversMap = map[string]any{}
	}

	if enabled {
		var existingEntry map[string]any
		if prev, ok := serversMap[serverID].(map[string]any); ok {
			existingEntry = prev
		}
		entry, err := buildJSONMCPEntry(agentID, server, existingEntry)
		if err != nil {
			return "", false, err
		}
		serversMap[serverID] = entry
	} else {
		if _, exists := serversMap[serverID]; !exists {
			return raw, false, nil
		}
		delete(serversMap, serverID)
	}

	patched, err := patchJSONMCPContainerPath(format, raw, containerPath, serversMap)
	if err != nil {
		return "", false, err
	}
	return patched, true, nil
}

func buildJSONMCPEntry(agentID string, server appcfg.MCPServerConfig, existing map[string]any) (map[string]any, error) {
	transport := effectiveTransport(server)
	entry := make(map[string]any)
	// 保留已有条目中的扩展字段（例如 timeout、autoApprove），并同步清除旧的禁用标记
	for k, v := range existing {
		if isManagedMCPTransportField(k) {
			continue
		}
		if k == "disabled" {
			if dis, ok := v.(bool); ok && dis {
				continue
			}
		}
		if k == "enabled" {
			if en, ok := v.(bool); ok && !en {
				continue
			}
		}
		entry[k] = v
	}

	switch agentID {
	case "opencode", "kilo_cli", "mimo_code":
		switch transport {
		case "stdio":
			cmdArr := make([]string, 0, 1+len(server.Args))
			cmdArr = append(cmdArr, server.Command)
			cmdArr = append(cmdArr, server.Args...)
			entry["type"] = "local"
			entry["command"] = cmdArr
			if len(server.Env) > 0 {
				entry["environment"] = cloneStringMap(server.Env)
			}
			entry["enabled"] = true
		case "http", "sse":
			entry["type"] = "remote"
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
			entry["enabled"] = true
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "gemini", "qwen_code":
		// Gemini CLI 不使用 type 字段，以 httpUrl 表示 streamable HTTP、url 表示 SSE
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http":
			entry["httpUrl"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		case "sse":
			if agentID == "qwen_code" {
				entry["type"] = "sse"
			}
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "antigravity":
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
			entry["disabled"] = false
		case "http":
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
			entry["disabled"] = false
		default:
			return nil, i18n.NewError("t_err_sync_mcp_antigravity_transport", "Antigravity only supports stdio and http transports, not {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "kiro":
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
			entry["disabled"] = false
		case "http", "sse":
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
			entry["disabled"] = false
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "cursor":
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http", "sse":
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "windsurf":
		// Windsurf 官方采用 mcpServers，远程服务使用 serverUrl 字段
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http", "sse":
			entry["serverUrl"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "zed":
		// Zed 官方使用 context_servers，支持 command/args/env 或远程 url/headers
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http", "sse":
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "cline", "roo", "kilocode":
		// Cline / Cline CLI / Roo Code / Kilo Code 使用 mcpServers + disabled: false，保留 autoApprove / alwaysAllow / timeout
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
			entry["disabled"] = false
		case "http":
			entry["type"] = "streamableHttp"
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
			entry["disabled"] = false
		case "sse":
			entry["type"] = "sse"
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
			entry["disabled"] = false
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "copilot":
		// GitHub Copilot CLI 官方 ~/.copilot/mcp-config.json 使用 type: local|http|sse + tools
		if _, hasTools := entry["tools"]; !hasTools {
			entry["tools"] = []string{"*"}
		}
		switch transport {
		case "stdio":
			entry["type"] = "local"
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http", "sse":
			entry["type"] = transport
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "crush":
		// Crush 使用 mcp 容器，要求 type: stdio|http|sse 与 disabled 标记
		switch transport {
		case "stdio":
			entry["type"] = "stdio"
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
			entry["disabled"] = false
		case "http", "sse":
			entry["type"] = transport
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
			entry["disabled"] = false
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	case "forge":
		// Forge 使用 .mcp.json + "disable" 标记而非 "disabled"
		switch transport {
		case "stdio":
			entry["type"] = "stdio"
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
			entry["disable"] = false
		case "http", "sse":
			entry["type"] = transport
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
			entry["disable"] = false
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil

	default:
		// Claude Code / Claude Desktop / VS Code Copilot / OMP / Kimi / OpenClaw / WorkBuddy / CodeBuddy / ZCode 及标准 JSON Agent 采用标准对象格式
		switch transport {
		case "stdio":
			entry["type"] = "stdio"
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http", "sse":
			entry["type"] = transport
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		default:
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
		}
		return entry, nil
	}
}

func applyTOMLMCPChange(agentID, raw, serverID string, server appcfg.MCPServerConfig, enabled bool) (string, bool, error) {
	if isTOMLArrayMCPAgent(agentID) {
		return applyTOMLArrayMCPChange(agentID, raw, serverID, server, enabled)
	}
	if strings.TrimSpace(raw) != "" {
		if _, err := formats.ParseTOML(raw); err != nil {
			return "", false, err
		}
	}

	cur := raw
	deletedAny := false

	// 仅在禁用/移除时才删除整棵节树；启用/更新时原地修补受管键，完整保留用户自定义的
	// disabled_tools / enabled_tools / bearer_token_env_var / startup_timeout_sec / cwd 等权限与高级字段
	if !enabled {
		var deletedMain bool
		var err error
		cur, deletedMain, err = deleteTOMLSectionTree(cur, []string{"mcp_servers", serverID})
		if err != nil {
			return "", false, err
		}
		deletedAny = deletedMain

		if parsed, pErr := formats.ParseTOML(cur); pErr == nil {
			if tbl, ok := parsed["mcp_servers"].(map[string]any); ok {
				if _, exists := tbl[serverID]; exists {
					cur, err = formats.DeleteTOMLKey(cur, "mcp_servers", serverID)
					if err != nil {
						return "", false, err
					}
					deletedAny = true
				}
			}
		}

		if agentID == "codex" {
			var deletedLegacy bool
			cur, deletedLegacy, err = deleteTOMLSectionTree(cur, []string{"mcp", "servers", serverID})
			if err != nil {
				return "", false, err
			}
			if deletedLegacy {
				deletedAny = true
			}
		}
		return cur, deletedAny, nil
	}

	// 兼容从行内表形式迁移：提取已有额外键后转为标准节表，不丢用户权限配置
	preservedExtra := map[string]any{}
	if parsed, pErr := formats.ParseTOML(cur); pErr == nil {
		if tbl, ok := parsed["mcp_servers"].(map[string]any); ok {
			if existing, exists := tbl[serverID].(map[string]any); exists {
				// 若原条目是 [mcp_servers] 下的行内表，先提取其余键再清理行内表键
				for k, v := range existing {
					preservedExtra[k] = v
				}
			}
		}
	}

	// Codex 清理历史错误节 [mcp.servers.<id>]（不删标准 [mcp_servers.<id>]）
	if agentID == "codex" {
		var err error
		cur, _, err = deleteTOMLSectionTree(cur, []string{"mcp", "servers", serverID})
		if err != nil {
			return "", false, err
		}
	}

	// 若 [mcp_servers] 下存在行内表键，先删除该行内键（下文会在标准表 [mcp_servers.<id>] 中回写受管+保留键）
	hadInlineKey := false
	if parsed, pErr := formats.ParseTOML(cur); pErr == nil {
		if tbl, ok := parsed["mcp_servers"].(map[string]any); ok {
			if _, exists := tbl[serverID]; exists {
				var derr error
				next, derr := formats.DeleteTOMLKey(cur, "mcp_servers", serverID)
				if derr == nil && next != cur {
					cur = next
					hadInlineKey = true
				}
			}
		}
	}

	tablePath := formatTOMLTablePath("mcp_servers", serverID)
	transport := effectiveTransport(server)
	kv := make(map[string]any)
	var keysToDelete []string

	// Codex 与 Grok Build 均不写出 type 字段，按 command 或 url 推断传输类型
	switch transport {
	case "stdio":
		kv["command"] = server.Command
		keysToDelete = append(keysToDelete, "url", "headers", "http_headers")
		if len(server.Args) > 0 {
			kv["args"] = append([]string{}, server.Args...)
		} else {
			keysToDelete = append(keysToDelete, "args")
		}
		if len(server.Env) > 0 {
			kv["env"] = cloneStringMap(server.Env)
		} else {
			keysToDelete = append(keysToDelete, "env")
		}
	case "http", "sse":
		kv["url"] = server.URL
		keysToDelete = append(keysToDelete, "command", "args", "env")
		if len(server.Headers) > 0 {
			if agentID == "grokbuild" {
				kv["headers"] = cloneStringMap(server.Headers)
				keysToDelete = append(keysToDelete, "http_headers")
			} else {
				kv["http_headers"] = cloneStringMap(server.Headers)
				keysToDelete = append(keysToDelete, "headers")
			}
		} else {
			keysToDelete = append(keysToDelete, "headers", "http_headers")
		}
	default:
		return "", false, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
	}

	if hadInlineKey {
		managed := map[string]bool{"command": true, "args": true, "env": true, "url": true, "headers": true, "http_headers": true, "type": true, "enabled": true, "disabled": true}
		for k, v := range preservedExtra {
			if !managed[k] {
				kv[k] = v
			}
		}
	}

	// 启用该服务时同步清除残留的禁用标记：若原先存在 enabled = false 则显式改为 enabled = true，
	// 若原先存在 disabled = true 则删除该键，避免 Codex/Grok 仍按禁用状态忽略该服务
	if en, ok := preservedExtra["enabled"].(bool); ok {
		if !en {
			kv["enabled"] = true
		} else if hadInlineKey {
			kv["enabled"] = true
		}
	}
	if dis, ok := preservedExtra["disabled"].(bool); ok && dis {
		keysToDelete = append(keysToDelete, "disabled")
	} else if dis, ok := preservedExtra["disabled"].(bool); ok && !dis && hadInlineKey {
		kv["disabled"] = false
	}

	// 删除需要清空的冲突/旧受管键（包括子节如 [mcp_servers.<id>.env] / [mcp_servers.<id>.http_headers]）
	for _, dk := range keysToDelete {
		var err error
		cur, err = formats.DeleteTOMLKey(cur, tablePath, dk)
		if err != nil {
			return "", false, err
		}
		if dk == "env" || dk == "headers" || dk == "http_headers" {
			cur, _, err = deleteTOMLSectionTree(cur, []string{"mcp_servers", serverID, dk})
			if err != nil {
				return "", false, err
			}
		}
	}
	// 当新写入 env/headers 时，清理同名子表防止与行内表重复冲突
	if _, hasEnv := kv["env"]; hasEnv {
		var err error
		cur, _, err = deleteTOMLSectionTree(cur, []string{"mcp_servers", serverID, "env"})
		if err != nil {
			return "", false, err
		}
	}
	if _, hasH := kv["headers"]; hasH {
		var err error
		cur, _, err = deleteTOMLSectionTree(cur, []string{"mcp_servers", serverID, "headers"})
		if err != nil {
			return "", false, err
		}
	}
	if _, hasHH := kv["http_headers"]; hasHH {
		var err error
		cur, _, err = deleteTOMLSectionTree(cur, []string{"mcp_servers", serverID, "http_headers"})
		if err != nil {
			return "", false, err
		}
	}

	updated, err := formats.UpsertTOMLTable(cur, tablePath, kv)
	if err != nil {
		return "", false, err
	}
	return updated, true, nil
}

func deleteTOMLSectionTree(src string, prefix []string) (string, bool, error) {
	if strings.TrimSpace(src) == "" || len(prefix) == 0 {
		return src, false, nil
	}
	lineEnding := "\n"
	if strings.Contains(src, "\r\n") {
		lineEnding = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	deleting := false
	deleted := false

	for _, line := range lines {
		if segs, ok := parseTOMLAnyHeaderSegments(line); ok {
			if hasTOMLPathPrefix(segs, prefix) {
				deleting = true
				deleted = true
				// 顺手去除被删节前的多余空行
				if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
					out = out[:len(out)-1]
				}
				continue
			}
			deleting = false
		}
		if deleting {
			continue
		}
		out = append(out, line)
	}
	if !deleted {
		return src, false, nil
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	result := strings.Join(out, lineEnding)
	if result != "" {
		result += lineEnding
	}
	if err := formats.Validate(formats.FormatTOML, result); err != nil {
		return "", false, err
	}
	return result, true, nil
}

func parseTOMLAnyHeaderSegments(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(stripTOMLLineComment(line))
	if len(trimmed) < 3 || trimmed[0] != '[' || trimmed[len(trimmed)-1] != ']' {
		return nil, false
	}
	inner := trimmed[1 : len(trimmed)-1]
	if strings.HasPrefix(trimmed, "[[") && strings.HasSuffix(trimmed, "]]") && len(trimmed) >= 5 {
		inner = trimmed[2 : len(trimmed)-2]
	}
	parts := splitTOMLHeaderSegments(strings.TrimSpace(inner))
	if len(parts) == 0 {
		return nil, false
	}
	return parts, true
}

func stripTOMLLineComment(line string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inDouble {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if ch == '"' {
			inDouble = true
		} else if ch == '\'' {
			inSingle = true
		} else if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func splitTOMLHeaderSegments(path string) []string {
	if path == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	inQuote := byte(0)
	escaped := false
	for i := 0; i < len(path); i++ {
		ch := path[i]
		if inQuote != 0 {
			cur.WriteByte(ch)
			if inQuote == '"' {
				if escaped {
					escaped = false
				} else if ch == '\\' {
					escaped = true
				} else if ch == '"' {
					inQuote = 0
				}
			} else if ch == '\'' {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == '.' {
			out = append(out, unquoteTOMLKey(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		out = append(out, unquoteTOMLKey(cur.String()))
	}
	return out
}

func unquoteTOMLKey(k string) string {
	k = strings.TrimSpace(k)
	if len(k) >= 2 && ((k[0] == '"' && k[len(k)-1] == '"') || (k[0] == '\'' && k[len(k)-1] == '\'')) {
		if unq, err := strconv.Unquote(k); err == nil {
			return unq
		}
		return k[1 : len(k)-1]
	}
	return k
}

func hasTOMLPathPrefix(segs, prefix []string) bool {
	if len(segs) < len(prefix) {
		return false
	}
	for i := range prefix {
		if segs[i] != prefix[i] {
			return false
		}
	}
	return true
}

func formatTOMLTablePath(parts ...string) string {
	encoded := make([]string, len(parts))
	for i, part := range parts {
		if isBareTOMLSegment(part) {
			encoded[i] = part
		} else {
			encoded[i] = strconv.Quote(part)
		}
	}
	return strings.Join(encoded, ".")
}

func isBareTOMLSegment(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

// insertTopLevelJSONCKey 在保留已有 JSONC 注释的前提下向根对象末尾追加一个新键
func insertTopLevelJSONCKey(src, key string, value any) (string, bool) {
	encodedVal, err := json.MarshalIndent(value, "  ", "  ")
	if err != nil {
		return "", false
	}
	encodedKey, err := json.Marshal(key)
	if err != nil {
		return "", false
	}

	closeIdx := findRootJSONCloseBrace(src)
	if closeIdx <= 0 {
		return "", false
	}
	prevTokenIdx := findLastNonCommentTokenBefore(src, closeIdx)
	if prevTokenIdx < 0 {
		return "", false
	}

	var b strings.Builder
	b.Grow(len(src) + len(encodedVal) + 32)
	prevCh := src[prevTokenIdx]
	if prevCh == '{' || prevCh == ',' {
		b.WriteString(src[:closeIdx])
		if closeIdx > 0 && src[closeIdx-1] != '\n' {
			b.WriteByte('\n')
		}
		b.WriteString("  ")
		b.Write(encodedKey)
		b.WriteString(": ")
		b.Write(encodedVal)
		b.WriteByte('\n')
		b.WriteString(src[closeIdx:])
	} else {
		// 紧跟上一个值尾部补逗号，保留值后的行尾或块注释
		b.WriteString(src[:prevTokenIdx+1])
		b.WriteByte(',')
		between := src[prevTokenIdx+1 : closeIdx]
		b.WriteString(between)
		if !strings.HasSuffix(between, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("  ")
		b.Write(encodedKey)
		b.WriteString(": ")
		b.Write(encodedVal)
		b.WriteByte('\n')
		b.WriteString(src[closeIdx:])
	}
	return b.String(), true
}

func findRootJSONCloseBrace(s string) int {
	inString := false
	escaped := false
	inLine := false
	inBlock := false
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inLine {
			if ch == '\n' {
				inLine = false
			}
			continue
		}
		if inBlock {
			if ch == '*' && i+1 < len(s) && s[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == '/' && i+1 < len(s) {
			if s[i+1] == '/' {
				inLine = true
				i++
				continue
			}
			if s[i+1] == '*' {
				inBlock = true
				i++
				continue
			}
		}
		if ch == '{' {
			depth++
		} else if ch == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findLastNonCommentTokenBefore(s string, limit int) int {
	inString := false
	escaped := false
	inLine := false
	inBlock := false
	lastIdx := -1
	for i := 0; i < limit; i++ {
		ch := s[i]
		if inLine {
			if ch == '\n' {
				inLine = false
			}
			continue
		}
		if inBlock {
			if ch == '*' && i+1 < limit && s[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if inString {
			lastIdx = i
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			lastIdx = i
			continue
		}
		if ch == '/' && i+1 < limit {
			if s[i+1] == '/' {
				inLine = true
				i++
				continue
			}
			if s[i+1] == '*' {
				inBlock = true
				i++
				continue
			}
		}
		if ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n' {
			lastIdx = i
		}
	}
	return lastIdx
}

func validateMCPServerForAgent(server appcfg.MCPServerConfig, agentID string) error {
	transport := effectiveTransport(server)
	switch transport {
	case "stdio":
		if strings.TrimSpace(server.Command) == "" {
			return i18n.NewError("t_err_sync_mcp_stdio_missing_cmd", "stdio MCP server is missing command field", nil, nil)
		}
	case "http", "sse":
		if strings.TrimSpace(server.URL) == "" {
			return i18n.NewError("t_err_sync_mcp_missing_url", "{transport} MCP server is missing url field", i18n.Args{"transport": transport}, nil)
		}
		if agentID == "mistral_vibe" && transport == "sse" {
			return i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport: {transport}", i18n.Args{"transport": transport}, nil)
		}
		if agentID == "antigravity" && transport == "sse" {
			return i18n.NewError("t_err_sync_mcp_antigravity_no_sse", "Antigravity only supports stdio and http transports, not sse", nil, nil)
		}
	default:
		return i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
	}
	return nil
}

func jsonMCPContainerKey(agentID string) string {
	switch agentID {
	case "opencode", "kilo_cli", "mimo_code", "crush":
		return "mcp"
	case "vscode_copilot":
		return "servers"
	case "zed":
		return "context_servers"
	case "amp":
		return "amp.mcpServers"
	case "openharness":
		return "mcp_servers"
	default:
		return "mcpServers"
	}
}

func isManagedMCPTransportField(key string) bool {
	switch key {
	case "type", "transport", "command", "args", "env", "environment", "url", "httpUrl", "http_url", "serverUrl", "headers", "http_headers", "enabled", "disabled", "disable":
		return true
	default:
		return false
	}
}

func mcpServerKey(server appcfg.MCPServerConfig) string {
	if id := strings.TrimSpace(server.ID); id != "" {
		return id
	}
	return strings.TrimSpace(server.Name)
}

func effectiveTransport(server appcfg.MCPServerConfig) string {
	if t := normalizeTransportName(server.Transport); t != "" {
		return t
	}
	if strings.TrimSpace(server.URL) != "" {
		return "http"
	}
	return "stdio"
}

func normalizeTransportName(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "stdio", "local":
		return "stdio"
	case "http", "remote", "streamable-http", "streamable_http", "streamablehttp":
		return "http"
	case "sse":
		return "sse"
	default:
		return ""
	}
}

// NormalizeAgentID 将各类 Agent 别名或桌面/CLI 同源标识归并为规范 ID。
func NormalizeAgentID(agentID string) string {
	return normalizeAgentID(agentID)
}

func normalizeAgentID(agentID string) string {
	id := strings.ToLower(strings.TrimSpace(agentID))
	switch id {
	case "grok":
		return "grokbuild"
	case "agy", "antigravity_cli":
		return "antigravity"
	case "kiro_cli":
		return "kiro"
	case "cursor_cli":
		return "cursor"
	case "codex_desktop":
		return "codex"
	case "opencode_desktop":
		return "opencode"
	case "goose_desktop":
		return "goose"
	case "zcode_cli":
		return "zcode"
	case "openclaw_desktop":
		return "openclaw"
	case "trae_cn":
		return "trae"
	case "qoder_cli":
		return "qoder"
	case "cline_cli":
		return "cline"
	case "augment":
		return "auggie"
	case "mimo_desktop":
		return "mimo_code"
	case "amp_ext":
		return "amp"
	case "zeroclaw_desktop":
		return "zeroclaw"
	default:
		return id
	}
}

func agentDisplayName(agentID string) string {
	norm := normalizeAgentID(agentID)
	switch norm {
	case "claude":
		return "Claude Code"
	case "claude_desktop":
		return "Claude Desktop"
	case "codex":
		return "Codex CLI"
	case "gemini":
		return "Gemini CLI"
	case "grokbuild":
		return "Grok Build"
	case "opencode":
		return "OpenCode"
	case "cursor":
		return "Cursor"
	case "kiro":
		return "Kiro"
	case "antigravity":
		return "Antigravity"
	case "copilot":
		return "GitHub Copilot CLI"
	case "vscode_copilot":
		return "VS Code Copilot"
	case "cline":
		return "Cline"
	case "roo":
		return "Roo Code"
	case "kilocode":
		return "Kilo Code"
	case "windsurf":
		return "Windsurf"
	case "zed":
		return "Zed AI"
	case "hermes":
		return "Hermes Agent"
	case "omp":
		return "Oh My Pi"
	case "kimi":
		return "Kimi Code"
	case "openclaw":
		return "OpenClaw"
	case "goose":
		return "Goose"
	case "continue":
		return "Continue"
	case "workbuddy":
		return "WorkBuddy"
	case "codebuddy":
		return "CodeBuddy"
	case "zcode":
		return "ZCode"
	case "agents", "shared":
		return i18n.T("t_err_sync_shared_agents")
	default:
		if spec, ok := registry.FindSpec(norm); ok && strings.TrimSpace(spec.Name) != "" {
			return spec.Name
		}
		if raw := strings.ToLower(strings.TrimSpace(agentID)); raw != "" && raw != norm {
			if spec, ok := registry.FindSpec(raw); ok && strings.TrimSpace(spec.Name) != "" {
				return spec.Name
			}
		}
		if name := ecosystemAgentDisplayName(norm); name != "" {
			return name
		}
		return agentID
	}
}

func envDisplayLabel(env envscan.Environment) string {
	if label := strings.TrimSpace(env.Label); label != "" {
		return label
	}
	if strings.TrimSpace(env.Distro) != "" {
		return "WSL (" + strings.TrimSpace(env.Distro) + ")"
	}
	if strings.TrimSpace(env.ID) != "" {
		return strings.TrimSpace(env.ID)
	}
	return string(env.Kind)
}

func cloneMCPServer(src appcfg.MCPServerConfig) appcfg.MCPServerConfig {
	dst := src
	if len(src.Args) > 0 {
		dst.Args = append([]string{}, src.Args...)
	}
	dst.Env = cloneStringMap(src.Env)
	dst.Headers = cloneStringMap(src.Headers)
	if len(src.EnabledAgents) > 0 {
		dst.EnabledAgents = make(map[string]bool, len(src.EnabledAgents))
		for k, v := range src.EnabledAgents {
			dst.EnabledAgents[k] = v
		}
	}
	return dst
}

func backfillMCPServer(dst *appcfg.MCPServerConfig, src appcfg.MCPServerConfig) {
	if dst.Transport == "" {
		dst.Transport = src.Transport
	}
	if dst.Command == "" {
		dst.Command = src.Command
	}
	if len(dst.Args) == 0 && len(src.Args) > 0 {
		dst.Args = append([]string{}, src.Args...)
	}
	if dst.URL == "" {
		dst.URL = src.URL
	}
	if len(dst.Env) == 0 && len(src.Env) > 0 {
		dst.Env = cloneStringMap(src.Env)
	}
	if dst.URL == src.URL && len(dst.Headers) == 0 && len(src.Headers) > 0 {
		dst.Headers = cloneStringMap(src.Headers)
	}
}

// Only newly supplied header values may follow an endpoint change.
func HeadersForEndpoint(previousURL, nextURL string, previous, next map[string]string) map[string]string {
	if strings.TrimSpace(previousURL) == "" || strings.TrimSpace(previousURL) == strings.TrimSpace(nextURL) || len(previous) == 0 {
		return next
	}
	out := cloneStringMap(next)
	for k, v := range next {
		if strings.EqualFold(k, "Accept") || strings.EqualFold(k, "Content-Type") {
			continue
		}
		for old, value := range previous {
			if strings.EqualFold(old, k) && strings.TrimSpace(v) == strings.TrimSpace(value) {
				delete(out, k)
				break
			}
		}
	}
	return out
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asStringSlice(v any) []string {
	switch arr := v.(type) {
	case []string:
		if len(arr) == 0 {
			return nil
		}
		return append([]string{}, arr...)
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
}

func asStringMap(v any) map[string]string {
	switch m := v.(type) {
	case map[string]string:
		return cloneStringMap(m)
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(filepath.Clean(path))
	return err == nil && info.IsDir()
}

// ResolveMCPServerSecrets 返回将 secretvault 密文透明解密后的 MCP 服务器副本（仅用于写入外部 Agent 配置或运行时体检）。
func ResolveMCPServerSecrets(server appcfg.MCPServerConfig) appcfg.MCPServerConfig {
	out := cloneMCPServer(server)
	if len(out.Env) > 0 {
		for k, v := range out.Env {
			if secretvault.IsProtected(v) {
				if plain, err := secretvault.Unprotect(v); err == nil {
					out.Env[k] = plain
				}
			}
		}
	}
	if len(out.Headers) > 0 {
		for k, v := range out.Headers {
			if secretvault.IsProtected(v) {
				if plain, err := secretvault.Unprotect(v); err == nil {
					out.Headers[k] = plain
				}
			}
		}
	}
	return out
}

func parseZedMCPEntry(id string, m map[string]any) (parsedMCPEntry, bool) {
	enabled := true
	if dis, ok := m["disabled"].(bool); ok && dis {
		enabled = false
	}
	if en, ok := m["enabled"].(bool); ok {
		enabled = en
	}
	// Zed 兼容旧式嵌套 command 对象 {"command": {"path": "...", "args": [...], "env": {...}}}
	if cmdObj, ok := m["command"].(map[string]any); ok {
		cmdPath := strings.TrimSpace(asString(cmdObj["path"]))
		if cmdPath == "" {
			cmdPath = strings.TrimSpace(asString(cmdObj["command"]))
		}
		if cmdPath == "" {
			return parsedMCPEntry{}, false
		}
		srv := appcfg.MCPServerConfig{
			ID:        id,
			Name:      id,
			Transport: "stdio",
			Command:   cmdPath,
			Args:      asStringSlice(cmdObj["args"]),
			Env:       asStringMap(cmdObj["env"]),
		}
		return parsedMCPEntry{server: srv, enabled: enabled}, true
	}
	return parseStandardJSONMCPEntry("zed", id, m)
}

// --- YAML MCP 解析与注释保真写入（Hermes / Goose / Continue） ---

func parseYAMLMCPServers(agentID, raw string) ([]parsedMCPEntry, error) {
	if agentID == "dsh" {
		return parseDSHYAMLMCP(raw)
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var root map[string]any
	if err := yaml.Unmarshal([]byte(raw), &root); err != nil {
		return nil, i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
	}
	if len(root) == 0 {
		return nil, nil
	}
	switch agentID {
	case "hermes":
		m, ok := root["mcp_servers"].(map[string]any)
		if !ok {
			return nil, nil
		}
		return parseJSONMCPEntries("hermes", m), nil
	case "trae_cli":
		m, ok := root["mcp_servers"].(map[string]any)
		if !ok {
			return nil, nil
		}
		return parseTraeCLIMCPYAML(m), nil
	case "goose":
		exts, ok := root["extensions"].(map[string]any)
		if !ok {
			return nil, nil
		}
		return parseGooseYAMLEntries(exts), nil
	case "continue":
		rawVal, exists := root["mcpServers"]
		if !exists || rawVal == nil {
			return nil, nil
		}
		switch typed := rawVal.(type) {
		case map[string]any:
			return parseJSONMCPEntries("continue", typed), nil
		case []any:
			out := make([]parsedMCPEntry, 0, len(typed))
			for idx, item := range typed {
				m, ok := item.(map[string]any)
				if !ok || m == nil {
					continue
				}
				name := strings.TrimSpace(asString(m["name"]))
				if name == "" {
					name = strings.TrimSpace(asString(m["id"]))
				}
				if name == "" {
					name = "mcp_" + strconv.Itoa(idx+1)
				}
				if parsed, ok := parseStandardJSONMCPEntry("continue", name, m); ok {
					out = append(out, parsed)
				}
			}
			return out, nil
		}
	}
	return nil, nil
}

func parseGooseYAMLEntries(exts map[string]any) []parsedMCPEntry {
	keys := sortedMapKeys(exts)
	out := make([]parsedMCPEntry, 0, len(keys))
	for _, id := range keys {
		m, ok := exts[id].(map[string]any)
		if !ok || m == nil {
			continue
		}
		rawType := strings.ToLower(strings.TrimSpace(asString(m["type"])))
		// 跳过 Goose 内置扩展（如 builtin developer / computercontroller）
		if rawType == "builtin" || rawType == "platform" || rawType == "frontend" {
			continue
		}
		enabled := true
		if en, ok := m["enabled"].(bool); ok {
			enabled = en
		}
		cmd := strings.TrimSpace(asString(m["cmd"]))
		if cmd == "" {
			cmd = strings.TrimSpace(asString(m["command"]))
		}
		uri := strings.TrimSpace(asString(m["uri"]))
		if uri == "" {
			uri = strings.TrimSpace(asString(m["url"]))
		}
		transport := normalizeTransportName(rawType)
		if transport == "" {
			if cmd != "" {
				transport = "stdio"
			} else if uri != "" {
				transport = "http"
			}
		}
		srv := appcfg.MCPServerConfig{
			ID:   id,
			Name: id,
		}
		if n := strings.TrimSpace(asString(m["name"])); n != "" {
			srv.Name = n
		}
		switch transport {
		case "stdio":
			if cmd == "" {
				continue
			}
			srv.Transport = "stdio"
			srv.Command = cmd
			srv.Args = asStringSlice(m["args"])
			envs := asStringMap(m["envs"])
			if len(envs) == 0 {
				envs = asStringMap(m["env"])
			}
			srv.Env = envs
		case "http", "sse":
			if uri == "" {
				continue
			}
			srv.Transport = transport
			srv.URL = uri
			srv.Headers = asStringMap(m["headers"])
		default:
			continue
		}
		out = append(out, parsedMCPEntry{server: srv, enabled: enabled})
	}
	return out
}

func yamlMCPContainerKey(agentID string) string {
	switch agentID {
	case "hermes", "trae_cli":
		return "mcp_servers"
	case "goose":
		return "extensions"
	default:
		return "mcpServers"
	}
}

func applyYAMLMCPChange(agentID, raw, serverID string, server appcfg.MCPServerConfig, enabled bool) (string, bool, error) {
	if agentID == "dsh" {
		return applyDSHYAMLMCPChange(raw, serverID, server, enabled)
	}
	var doc yaml.Node
	if strings.TrimSpace(raw) == "" {
		if !enabled {
			return raw, false, nil
		}
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode, Tag: "!!map"},
			},
		}
	} else {
		if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
			return "", false, i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
		}
		if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
			if !enabled {
				return raw, false, nil
			}
			doc = yaml.Node{
				Kind: yaml.DocumentNode,
				Content: []*yaml.Node{
					{Kind: yaml.MappingNode, Tag: "!!map"},
				},
			}
		}
	}

	rootMap := doc.Content[0]
	if rootMap.Kind == yaml.ScalarNode && (rootMap.Tag == "!!null" || strings.TrimSpace(rootMap.Value) == "") {
		if !enabled {
			return raw, false, nil
		}
		rootMap.Kind = yaml.MappingNode
		rootMap.Tag = "!!map"
		rootMap.Value = ""
		rootMap.Content = nil
	}
	if rootMap.Kind != yaml.MappingNode {
		return "", false, i18n.NewError("t_err_formats_yaml_syntax", "YAML root must be a mapping", nil, nil)
	}

	containerKey := yamlMCPContainerKey(agentID)
	containerNode := yamlMapLookup(rootMap, containerKey)

	if !enabled {
		if containerNode == nil {
			return raw, false, nil
		}
		changed := false
		if agentID == "continue" && containerNode.Kind == yaml.SequenceNode {
			changed = yamlSeqDeleteByName(containerNode, serverID)
		} else if containerNode.Kind == yaml.MappingNode {
			changed = yamlMapDeleteKey(containerNode, serverID)
		}
		if !changed {
			return raw, false, nil
		}
		out, err := encodeYAMLNode(&doc)
		return out, true, err
	}

	// 启用 / 更新
	if agentID == "continue" {
		if containerNode == nil {
			containerNode = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			yamlMapSetNode(rootMap, containerKey, containerNode)
		}
		if containerNode.Kind == yaml.SequenceNode {
			var existingMap map[string]any
			idx := yamlSeqFindByName(containerNode, serverID)
			if idx >= 0 {
				_ = containerNode.Content[idx].Decode(&existingMap)
			}
			entry := buildYAMLMCPEntry(agentID, serverID, server, existingMap)
			entryNode, err := toYAMLNode(entry)
			if err != nil {
				return "", false, err
			}
			if idx >= 0 {
				containerNode.Content[idx] = entryNode
			} else {
				containerNode.Content = append(containerNode.Content, entryNode)
			}
			out, err := encodeYAMLNode(&doc)
			return out, true, err
		}
		if containerNode.Kind != yaml.MappingNode {
			return "", false, i18n.NewError("t_err_sync_mcp_container_not_object", "Field {field} in config file is not an object; overwrite refused", i18n.Args{"field": containerKey}, nil)
		}
	}

	if containerNode == nil {
		containerNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlMapSetNode(rootMap, containerKey, containerNode)
	} else if containerNode.Kind != yaml.MappingNode {
		return "", false, i18n.NewError("t_err_sync_mcp_container_not_object", "Field {field} in config file is not an object; overwrite refused", i18n.Args{"field": containerKey}, nil)
	}

	var existingMap map[string]any
	if prev := yamlMapLookup(containerNode, serverID); prev != nil {
		_ = prev.Decode(&existingMap)
	}
	entry := buildYAMLMCPEntry(agentID, serverID, server, existingMap)
	entryNode, err := toYAMLNode(entry)
	if err != nil {
		return "", false, err
	}
	yamlMapSetNode(containerNode, serverID, entryNode)
	out, err := encodeYAMLNode(&doc)
	return out, true, err
}

func buildYAMLMCPEntry(agentID, serverID string, server appcfg.MCPServerConfig, existing map[string]any) map[string]any {
	transport := effectiveTransport(server)
	entry := make(map[string]any)
	for k, v := range existing {
		if isManagedMCPTransportField(k) || k == "cmd" || k == "envs" || k == "uri" || k == "name" {
			continue
		}
		entry[k] = v
	}

	switch agentID {
	case "goose":
		name := strings.TrimSpace(server.Name)
		if name == "" {
			name = serverID
		}
		entry["name"] = name
		entry["enabled"] = true
		switch transport {
		case "stdio":
			entry["type"] = "stdio"
			entry["cmd"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["envs"] = cloneStringMap(server.Env)
			}
		case "http":
			entry["type"] = "streamable_http"
			entry["uri"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		case "sse":
			entry["type"] = "sse"
			entry["uri"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		}
		return entry

	case "continue":
		name := strings.TrimSpace(server.Name)
		if name == "" {
			name = serverID
		}
		entry["name"] = name
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http", "sse":
			entry["type"] = transport
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		}
		return entry

	case "trae_cli":
		// Trae CLI trae_config.yaml: mcp_servers.<id>，使用 http_url 表示 streamable HTTP、url 表示 SSE
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http":
			entry["http_url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		case "sse":
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		}
		return entry

	default:
		// Hermes (mcp_servers.<id>)
		switch transport {
		case "stdio":
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = append([]string{}, server.Args...)
			}
			if len(server.Env) > 0 {
				entry["env"] = cloneStringMap(server.Env)
			}
		case "http", "sse":
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["headers"] = cloneStringMap(server.Headers)
			}
		}
		return entry
	}
}

func yamlMapLookup(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func yamlMapSetNode(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		val,
	)
}

func yamlMapDeleteKey(m *yaml.Node, key string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return true
		}
	}
	return false
}

func yamlSeqFindByName(seq *yaml.Node, name string) int {
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return -1
	}
	for i, item := range seq.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		if n := yamlMapLookup(item, "name"); n != nil && strings.EqualFold(strings.TrimSpace(n.Value), name) {
			return i
		}
		if id := yamlMapLookup(item, "id"); id != nil && strings.EqualFold(strings.TrimSpace(id.Value), name) {
			return i
		}
	}
	return -1
}

func yamlSeqDeleteByName(seq *yaml.Node, name string) bool {
	idx := yamlSeqFindByName(seq, name)
	if idx < 0 {
		return false
	}
	seq.Content = append(seq.Content[:idx], seq.Content[idx+1:]...)
	return true
}

func toYAMLNode(v any) (*yaml.Node, error) {
	raw, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0], nil
	}
	return &doc, nil
}

func encodeYAMLNode(doc *yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// --- JSON 片段智能解析、内置高频 MCP 模板库与智能归并 ---

// ParseMCPJSONSnippet 自动解析 mcpServers / servers / mcp / context_servers 包装对象、命名映射或单条服务器 JSON/JSONC 片段。
func ParseMCPJSONSnippet(raw string) ([]appcfg.MCPServerConfig, error) {
	cleaned := stripMarkdownCodeFence(strings.TrimSpace(raw))
	if cleaned == "" {
		return nil, i18n.NewError("t_err_sync_p2_mcp_snippet_empty", "MCP JSON snippet cannot be empty", nil, nil)
	}
	obj, err := formats.ParseJSONObject(cleaned)
	if err != nil {
		return nil, i18n.NewError("t_err_sync_p2_mcp_snippet_invalid_json", "Invalid MCP JSON snippet", nil, err)
	}

	var parsed []parsedMCPEntry
	// 1. 识别常见包装字段（mcpServers / servers / mcp / context_servers / amp.mcpServers / mcp_servers / tools.mcpServers）
	for _, container := range []struct {
		key     string
		agentID string
	}{
		{"mcpServers", "claude"},
		{"servers", "vscode_copilot"},
		{"mcp", "opencode"},
		{"context_servers", "zed"},
		{"amp.mcpServers", "amp"},
		{"mcp_servers", "openharness"},
	} {
		if val, exists := obj[container.key]; exists && val != nil {
			if m, ok := val.(map[string]any); ok {
				parsed = append(parsed, parseJSONMCPEntries(container.agentID, m)...)
			}
		}
	}
	if len(parsed) == 0 {
		if toolsMap, ok := obj["tools"].(map[string]any); ok {
			if m, ok := toolsMap["mcpServers"].(map[string]any); ok {
				parsed = append(parsed, parseJSONMCPEntries("nanobot", m)...)
			}
		}
	}

	// 2. 单条服务器对象片段（直接包含 command / url / httpUrl / serverUrl）
	if len(parsed) == 0 && looksLikeSingleMCPObject(obj) {
		id := strings.TrimSpace(asString(obj["id"]))
		name := strings.TrimSpace(asString(obj["name"]))
		if id == "" {
			id = name
		}
		if id == "" {
			id = inferMCPIDFromObject(obj)
		}
		if name == "" {
			name = id
		}
		var entry parsedMCPEntry
		var ok bool
		if _, isArr := obj["command"].([]any); isArr {
			entry, ok = parseOpenCodeMCPEntry(id, obj)
		} else if _, isObj := obj["command"].(map[string]any); isObj {
			entry, ok = parseZedMCPEntry(id, obj)
		} else {
			entry, ok = parseStandardJSONMCPEntry("claude", id, obj)
		}
		if ok {
			entry.server.ID = sanitizeMCPID(id)
			entry.server.Name = name
			parsed = append(parsed, entry)
		}
	}

	// 3. 无外层包装的命名映射（例如 {"filesystem": {"command": "npx", ...}}）
	if len(parsed) == 0 {
		for _, k := range sortedMapKeys(obj) {
			sub, ok := obj[k].(map[string]any)
			if !ok || !looksLikeSingleMCPObject(sub) {
				continue
			}
			var entry parsedMCPEntry
			var parsedOK bool
			if _, isArr := sub["command"].([]any); isArr {
				entry, parsedOK = parseOpenCodeMCPEntry(k, sub)
			} else if _, isObj := sub["command"].(map[string]any); isObj {
				entry, parsedOK = parseZedMCPEntry(k, sub)
			} else {
				entry, parsedOK = parseStandardJSONMCPEntry("claude", k, sub)
			}
			if parsedOK {
				parsed = append(parsed, entry)
			}
		}
	}

	if len(parsed) == 0 {
		return nil, i18n.NewError("t_err_sync_p2_mcp_snippet_no_servers", "No valid MCP server definitions found in JSON snippet", nil, nil)
	}

	dedup := make(map[string]appcfg.MCPServerConfig, len(parsed))
	for _, p := range parsed {
		srv := cloneMCPServer(p.server)
		srv.ID = sanitizeMCPID(mcpServerKey(srv))
		if srv.ID == "" {
			continue
		}
		if strings.TrimSpace(srv.Name) == "" {
			srv.Name = srv.ID
		}
		if !p.enabled {
			srv.Disabled = true
		}
		if srv.EnabledAgents == nil {
			srv.EnabledAgents = map[string]bool{"claude": true, "codex": true}
		}
		dedup[srv.ID] = srv
	}

	out := make([]appcfg.MCPServerConfig, 0, len(dedup))
	for _, srv := range dedup {
		out = append(out, srv)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func stripMarkdownCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return s
	}
	start := 1
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end > start && strings.HasPrefix(strings.TrimSpace(lines[end-1]), "```") {
		end--
	}
	return strings.TrimSpace(strings.Join(lines[start:end], "\n"))
}

func looksLikeSingleMCPObject(m map[string]any) bool {
	if m == nil {
		return false
	}
	for _, k := range []string{"command", "url", "httpUrl", "serverUrl"} {
		if v, ok := m[k]; ok && v != nil {
			switch x := v.(type) {
			case string:
				if strings.TrimSpace(x) != "" {
					return true
				}
			case []any, map[string]any:
				return true
			}
		}
	}
	return false
}

func inferMCPIDFromObject(m map[string]any) string {
	for _, arg := range asStringSlice(m["args"]) {
		if strings.HasPrefix(arg, "@") || strings.Contains(arg, "mcp") || strings.Contains(arg, "server-") {
			seg := arg
			if idx := strings.LastIndex(seg, "/"); idx >= 0 {
				seg = seg[idx+1:]
			}
			if idx := strings.Index(seg, "@"); idx > 0 {
				seg = seg[:idx]
			}
			seg = strings.TrimPrefix(seg, "server-")
			seg = strings.TrimPrefix(seg, "mcp-server-")
			seg = strings.TrimSuffix(seg, "-mcp")
			if cleaned := sanitizeMCPID(seg); cleaned != "" {
				return cleaned
			}
		}
	}
	for _, key := range []string{"url", "httpUrl", "serverUrl"} {
		if rawU := strings.TrimSpace(asString(m[key])); rawU != "" {
			if u, err := url.Parse(rawU); err == nil && u.Hostname() != "" {
				host := strings.TrimPrefix(u.Hostname(), "mcp.")
				if dot := strings.IndexByte(host, '.'); dot > 0 {
					host = host[:dot]
				}
				if cleaned := sanitizeMCPID(host); cleaned != "" {
					return cleaned
				}
			}
		}
	}
	if cmd := strings.TrimSpace(asString(m["command"])); cmd != "" {
		base := strings.TrimSuffix(filepath.Base(cmd), filepath.Ext(cmd))
		if cleaned := sanitizeMCPID(base); cleaned != "" && cleaned != "npx" && cleaned != "uvx" && cleaned != "node" && cleaned != "python" {
			return cleaned
		}
	}
	return "custom_mcp"
}

func sanitizeMCPID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ' || r == '.' || r == '/':
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_-")
}

// MCPTemplate 描述内置官方高频 MCP 一键模板
type MCPTemplate struct {
	ID          string                 `json:"id"`
	Name        string                 `json:"name"`
	Category    string                 `json:"category"`
	DescKey     string                 `json:"descKey"`
	DefaultDesc string                 `json:"defaultDesc"`
	DocsURL     string                 `json:"docsUrl,omitempty"`
	RequiredEnv []string               `json:"requiredEnv,omitempty"`
	Server      appcfg.MCPServerConfig `json:"server"`
}

// BuiltinMCPTemplates 返回精选 8 款官方高频 MCP 模板，支持一键加入并编辑参数/密钥。
func BuiltinMCPTemplates() []MCPTemplate {
	return []MCPTemplate{
		{
			ID:          "filesystem",
			Name:        "Filesystem",
			Category:    "core",
			DescKey:     "t_mcp_tpl_filesystem_desc",
			DefaultDesc: "Official local file read/write/search MCP server scoped to allowed directories",
			DocsURL:     "https://github.com/modelcontextprotocol/servers",
			Server: appcfg.MCPServerConfig{
				ID:            "filesystem",
				Name:          "filesystem",
				Transport:     "stdio",
				Command:       "npx",
				Args:          []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
		{
			ID:          "github",
			Name:        "GitHub",
			Category:    "devtools",
			DescKey:     "t_mcp_tpl_github_desc",
			DefaultDesc: "Manage repositories, issues, pull requests, and code search via GitHub API",
			DocsURL:     "https://github.com/modelcontextprotocol/servers",
			RequiredEnv: []string{"GITHUB_PERSONAL_ACCESS_TOKEN"},
			Server: appcfg.MCPServerConfig{
				ID:            "github",
				Name:          "github",
				Transport:     "stdio",
				Command:       "npx",
				Args:          []string{"-y", "@modelcontextprotocol/server-github"},
				Env:           map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": ""},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
		{
			ID:          "fetch",
			Name:        "Fetch",
			Category:    "web",
			DescKey:     "t_mcp_tpl_fetch_desc",
			DefaultDesc: "Fetch web pages and convert HTML into clean Markdown for LLM context",
			DocsURL:     "https://github.com/modelcontextprotocol/servers",
			Server: appcfg.MCPServerConfig{
				ID:            "fetch",
				Name:          "fetch",
				Transport:     "stdio",
				Command:       "uvx",
				Args:          []string{"mcp-server-fetch"},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
		{
			ID:          "context7",
			Name:        "Context7",
			Category:    "docs",
			DescKey:     "t_mcp_tpl_context7_desc",
			DefaultDesc: "Up-to-date official library documentation and code examples injection",
			DocsURL:     "https://context7.com",
			Server: appcfg.MCPServerConfig{
				ID:            "context7",
				Name:          "context7",
				Transport:     "stdio",
				Command:       "npx",
				Args:          []string{"-y", "@upstash/context7-mcp@latest"},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
		{
			ID:          "postgres",
			Name:        "PostgreSQL",
			Category:    "data",
			DescKey:     "t_mcp_tpl_postgres_desc",
			DefaultDesc: "Read-only schema inspection and SQL query execution against PostgreSQL",
			DocsURL:     "https://github.com/modelcontextprotocol/servers",
			Server: appcfg.MCPServerConfig{
				ID:            "postgres",
				Name:          "postgres",
				Transport:     "stdio",
				Command:       "npx",
				Args:          []string{"-y", "@modelcontextprotocol/server-postgres", "postgresql://localhost/mydb"},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
		{
			ID:          "playwright",
			Name:        "Playwright",
			Category:    "web",
			DescKey:     "t_mcp_tpl_playwright_desc",
			DefaultDesc: "Official browser automation, accessibility snapshots, and E2E testing",
			DocsURL:     "https://github.com/microsoft/playwright-mcp",
			Server: appcfg.MCPServerConfig{
				ID:            "playwright",
				Name:          "playwright",
				Transport:     "stdio",
				Command:       "npx",
				Args:          []string{"-y", "@playwright/mcp@latest"},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
		{
			ID:          "memory",
			Name:        "Memory",
			Category:    "core",
			DescKey:     "t_mcp_tpl_memory_desc",
			DefaultDesc: "Persistent local knowledge-graph memory across sessions and tasks",
			DocsURL:     "https://github.com/modelcontextprotocol/servers",
			Server: appcfg.MCPServerConfig{
				ID:            "memory",
				Name:          "memory",
				Transport:     "stdio",
				Command:       "npx",
				Args:          []string{"-y", "@modelcontextprotocol/server-memory"},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
		{
			ID:          "sequential_thinking",
			Name:        "Sequential Thinking",
			Category:    "core",
			DescKey:     "t_mcp_tpl_sequential_desc",
			DefaultDesc: "Structured multi-step reasoning and problem decomposition tool",
			DocsURL:     "https://github.com/modelcontextprotocol/servers",
			Server: appcfg.MCPServerConfig{
				ID:            "sequential_thinking",
				Name:          "sequential-thinking",
				Transport:     "stdio",
				Command:       "npx",
				Args:          []string{"-y", "@modelcontextprotocol/server-sequential-thinking"},
				EnabledAgents: map[string]bool{"claude": true, "codex": true},
			},
		},
	}
}

// MergeMCPServers 将新导入的 MCP 服务器智能归并到已有列表（保留既有配置与自建项，绝不暴力覆盖）。
func MergeMCPServers(existing, incoming []appcfg.MCPServerConfig) (merged []appcfg.MCPServerConfig, added int, updated int) {
	out := make([]appcfg.MCPServerConfig, 0, len(existing)+len(incoming))
	indexByKey := make(map[string]int, len(existing))
	for _, srv := range existing {
		cloned := cloneMCPServer(srv)
		key := strings.ToLower(mcpServerKey(cloned))
		if key != "" {
			indexByKey[key] = len(out)
		}
		out = append(out, cloned)
	}

	for _, inc := range incoming {
		cloned := cloneMCPServer(inc)
		key := strings.ToLower(mcpServerKey(cloned))
		if key == "" {
			continue
		}
		if idx, found := indexByKey[key]; found {
			dst := &out[idx]
			changed := false
			if dst.EnabledAgents == nil {
				dst.EnabledAgents = map[string]bool{}
			}
			for ag, en := range cloned.EnabledAgents {
				if en && !dst.EnabledAgents[ag] {
					dst.EnabledAgents[ag] = true
					changed = true
				} else if _, exists := dst.EnabledAgents[ag]; !exists {
					dst.EnabledAgents[ag] = en
				}
			}
			beforeCmd, beforeURL := dst.Command, dst.URL
			beforeArgs, beforeEnv, beforeHdr := len(dst.Args), len(dst.Env), len(dst.Headers)
			backfillMCPServer(dst, cloned)
			if dst.Command != beforeCmd || dst.URL != beforeURL || len(dst.Args) != beforeArgs || len(dst.Env) != beforeEnv || len(dst.Headers) != beforeHdr {
				changed = true
			}
			if changed {
				updated++
			}
			continue
		}
		indexByKey[key] = len(out)
		out = append(out, cloned)
		added++
	}
	return out, added, updated
}
