package registry

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// ClientChangeKind 标识触发客户端重载评估的变更类型。
type ClientChangeKind string

const (
	ChangeKindConfig  ClientChangeKind = "config"
	ChangeKindAccount ClientChangeKind = "account"
	ChangeKindMCP     ClientChangeKind = "mcp"
)

// AffectedClientKind 区分受同一配置文件/凭证影响的运行中客户端形态。
type AffectedClientKind string

const (
	ClientKindDesktopApp   AffectedClientKind = "desktop_app"
	ClientKindDaemon       AffectedClientKind = "daemon"
	ClientKindIDEExtension AffectedClientKind = "ide_extension"
	ClientKindIDEHost      AffectedClientKind = "ide_host"
	ClientKindCLISession   AffectedClientKind = "cli_session"
)

// ClientActionMode 定义针对单个受影响客户端的推荐生效操作。
type ClientActionMode string

const (
	ActionRestartApp     ClientActionMode = "restart_app"
	ActionKillOnly       ClientActionMode = "kill_only"
	ActionRestartDaemon  ClientActionMode = "restart_daemon"
	ActionKillWorker     ClientActionMode = "kill_worker"
	ActionReloadIDEGuide ClientActionMode = "reload_ide_guide"
	ActionNewCLISession  ClientActionMode = "new_cli_session"
)

// ProcessRecord 抽象跨平台纯 Go 进程快照单条记录（零子进程枚举，便于单测注入）。
type ProcessRecord struct {
	PID               int
	ParentPID         int
	Name              string // 小写基础可执行名，如 "chatgpt.exe" / "codex.exe" / "code.exe"
	ExePath           string
	CmdLine           string
	Args              []string
	InspectionUnknown bool
	StdoutPipe        bool
	ExtensionOrigin   string
	StartedAt         time.Time
	CreationFiletime  uint64
	BootID            string
	StartTicks        uint64
	StartText         string
	IsWSL             bool
	IsGUI             bool
	GUIKnown          bool
	PackageFamilyName string
}

// DaemonPIDRecord 描述本机或 WSL 中检测到的 Codex 托管守护进程记录。
type DaemonPIDRecord struct {
	PID         int
	StartedAt   time.Time
	RawFiletime uint64
	Alive       bool
	pidRecord   string
	IsWSL       bool
	HomeDir     string
	ExePath     string
	BootID      string
	StartTicks  uint64
	StartText   string
}

// ClientReloadEnv 封装可注入的系统进程与扩展探测依赖，供单元测试完整模拟 Windows/WSL 场景。
type ClientReloadEnv struct {
	ListProcesses      func(env envscan.Environment) ([]ProcessRecord, error)
	ReadCodexDaemon    func(req ClientReloadRequest, processes []ProcessRecord) (*DaemonPIDRecord, error)
	DetectIDEExtension func(env envscan.Environment, ideID, extPrefix string) bool
	FindAppAlias       func(aliasName string) string
	Now                func() time.Time
}

// ClientReloadRequest 描述一次配置、方案、快速引导、MCP 或 OAuth 账号变更后的运行态检查请求。
type ClientReloadRequest struct {
	AgentID            string
	AgentName          string
	Env                envscan.Environment
	ChangeKind         ClientChangeKind
	ChangedAt          time.Time
	WrittenPaths       []string
	ConfigRemovedEnv   bool
	SyncVSCodePlugin   bool
	SubRequests        []ClientReloadRequest
	daemonHomeDir      string
	daemonHomeConflict bool
}

// AffectedRunningClient 表示单个正在运行且受本次配置/账号变更影响的客户端进程组。
type AffectedRunningClient struct {
	ID                string              `json:"id"`
	AgentID           string              `json:"agentId"`
	Env               envscan.Environment `json:"env"`
	ChangedAt         time.Time           `json:"-"`
	ObservedAt        time.Time           `json:"-"`
	ManuallyConfirmed bool                `json:"-"`
	Kind              AffectedClientKind  `json:"kind"`
	DisplayName       string              `json:"displayName"`
	ProcessName       string              `json:"processName,omitempty"`
	HostIDEName       string              `json:"hostIdeName,omitempty"`
	PIDs              []int               `json:"pids,omitempty"`
	PIDStartTimes     map[int]time.Time   `json:"-"`
	PIDFiletimes      map[int]uint64      `json:"-"`
	DaemonFiletime    uint64              `json:"-"`
	DaemonBootID      string              `json:"-"`
	DaemonStartTicks  uint64              `json:"-"`
	DaemonStartText   string              `json:"-"`
	DaemonExePath     string              `json:"-"`
	DaemonHomeDir     string              `json:"-"`
	StartedAt         time.Time           `json:"startedAt,omitempty"`
	Stale             bool                `json:"stale"`
	Required          bool                `json:"required"`
	ActionMode        ClientActionMode    `json:"actionMode"`
	CanRestartApp     bool                `json:"canRestartApp,omitempty"`
	CanKillOnly       bool                `json:"canKillOnly,omitempty"`
	LaunchPath        string              `json:"launchPath,omitempty"`
	PackageFamilyName string              `json:"packageFamilyName,omitempty"`
	AppExecutionAlias string              `json:"appExecutionAlias,omitempty"`
	CLICommand        string              `json:"cliCommand,omitempty"`
	ReasonKey         string              `json:"reasonKey,omitempty"`
	ReasonArgs        i18n.Args           `json:"-"`
	ReasonText        string              `json:"reasonText,omitempty"`
	GuideHintKey      string              `json:"guideHintKey,omitempty"`
	GuideHintArgs     i18n.Args           `json:"-"`
	GuideHintText     string              `json:"guideHintText,omitempty"`
	IsWSLDaemon       bool                `json:"isWslDaemon,omitempty"`
}

// LocalizedReason 按当前全局活跃语言返回该客户端需重启的原因文案（支持 16 语热切换）。
func (c AffectedRunningClient) LocalizedReason() string {
	if strings.TrimSpace(c.ReasonKey) != "" {
		if len(c.ReasonArgs) > 0 {
			return i18n.Tf(c.ReasonKey, c.ReasonArgs)
		}
		return i18n.T(c.ReasonKey)
	}
	return c.ReasonText
}

// LocalizedGuideHint 按当前全局活跃语言返回该客户端的操作指引文案（支持 16 语热切换）。
func (c AffectedRunningClient) LocalizedGuideHint() string {
	if strings.TrimSpace(c.GuideHintKey) != "" {
		if len(c.GuideHintArgs) > 0 {
			return i18n.Tf(c.GuideHintKey, c.GuideHintArgs)
		}
		return i18n.T(c.GuideHintKey)
	}
	return c.GuideHintText
}

// ClientReloadPlan 汇总一次配置/账号切换后检出的全部受影响运行中客户端。
type ClientReloadPlan struct {
	AgentID           string                   `json:"agentId"`
	AgentName         string                   `json:"agentName"`
	Env               envscan.Environment      `json:"env"`
	ChangeKind        ClientChangeKind         `json:"changeKind"`
	ChangedAt         time.Time                `json:"changedAt"`
	WrittenPaths      []string                 `json:"writtenPaths,omitempty"`
	ConfigRemovedEnv  bool                     `json:"configRemovedEnv,omitempty"`
	SyncVSCodePlugin  bool                     `json:"syncVscodePlugin,omitempty"`
	SourceRequests    []ClientReloadRequest    `json:"-"`
	ConfirmedRequests []ClientReloadRequest    `json:"-"`
	ProbeErrors       []ClientReloadProbeError `json:"-"`
	Clients           []AffectedRunningClient  `json:"clients,omitempty"`
}

type ClientReloadProbeError struct {
	Request ClientReloadRequest
	Message string
}

// ClientReloadActionResult 描述执行结束进程/重启客户端/重启守护进程后的明确回执。
type ClientReloadActionResult struct {
	Success    bool   `json:"success"`
	NotRunning bool   `json:"notRunning,omitempty"`
	Message    string `json:"message"`
	Error      string `json:"error,omitempty"`
}

// HasActionableClients 判断是否存在任意受影响的运行中客户端。
func (p ClientReloadPlan) HasActionableClients() bool {
	return len(p.Clients) > 0 || len(p.ProbeErrors) > 0
}

// RequiredBlockingCount 统计仍处于陈旧状态且必须重启/结束才能生效的非 CLI 客户端数量。
func (p ClientReloadPlan) RequiredBlockingCount() int {
	n := 0
	for _, cl := range p.Clients {
		if cl.Required && cl.Stale && !cl.ManuallyConfirmed && cl.Kind != ClientKindCLISession {
			n++
		}
	}
	return n
}

// ShouldPromptModal 判断是否应在配置/账号切换完成后立即弹出重启处理弹窗：
// 仅当检测到至少 1 个「在变更前启动、且必须重启/结束进程或重载插件才能生效」的桌面软件、守护进程、编辑器插件或 IDE 时才弹窗，
// 零运行中桌面/插件进程或仅热加载场景完全静默不打扰。
func (p ClientReloadPlan) ShouldPromptModal() bool {
	return p.RequiredBlockingCount() > 0 || len(p.ProbeErrors) > 0
}

// Request 返回用于“重新检测进程”的原检查请求。
func (p ClientReloadPlan) Request() ClientReloadRequest {
	req := ClientReloadRequest{
		AgentID:          p.AgentID,
		AgentName:        p.AgentName,
		Env:              p.Env,
		ChangeKind:       p.ChangeKind,
		ChangedAt:        p.ChangedAt,
		WrittenPaths:     append([]string(nil), p.WrittenPaths...),
		ConfigRemovedEnv: p.ConfigRemovedEnv,
		SyncVSCodePlugin: p.SyncVSCodePlugin,
	}
	if len(p.SourceRequests) > 0 {
		req.SubRequests = cloneClientReloadRequests(p.SourceRequests)
	}
	return req
}

// NormalizeTargetToAgentIDs 将快速引导或跨端目标 ID 映射为对应的标准内置 Agent ID 列表。
func NormalizeTargetToAgentIDs(targetID string) []string {
	switch strings.ToLower(strings.TrimSpace(targetID)) {
	case "universal":
		return []string{"claude", "codex", "gemini"}
	case "codex_desktop", "chatgpt", "chatgpt_desktop":
		return []string{"codex"}
	case "vscode_claude", "claude_vscode":
		return []string{"claude"}
	case "":
		return nil
	default:
		return []string{strings.ToLower(strings.TrimSpace(targetID))}
	}
}

// EvaluateClientReload 使用真实本机进程快照评估配置/账号变更后的运行中客户端重启需求。
func EvaluateClientReload(req ClientReloadRequest) ClientReloadPlan {
	return EvaluateClientReloadWithEnv(req, defaultClientReloadEnv())
}

// EvaluateClientReloadWithEnv 使用可注入的环境依赖评估受影响的运行中客户端。
func EvaluateClientReloadWithEnv(req ClientReloadRequest, probeEnv ClientReloadEnv) ClientReloadPlan {
	nowFn := probeEnv.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	changedAt := req.ChangedAt
	if changedAt.IsZero() {
		changedAt = nowFn()
	}
	changeKind := req.ChangeKind
	if changeKind == "" {
		changeKind = ChangeKindConfig
	}

	// 合并计划（如 universal、全量 MCP 或多 Agent 累积待处理队列）复检时逐项重新评估并共享同一次进程快照
	if len(req.SubRequests) > 0 {
		sharedEnv := cacheReloadProcessSnapshots(probeEnv)
		plans := make([]ClientReloadPlan, 0, len(req.SubRequests))
		for _, sub := range req.SubRequests {
			sub.SubRequests = nil
			if sub.ChangedAt.IsZero() {
				sub.ChangedAt = changedAt
			}
			if sub.ChangeKind == "" {
				sub.ChangeKind = changeKind
			}
			plans = append(plans, EvaluateClientReloadWithEnv(sub, sharedEnv))
		}
		title := strings.TrimSpace(req.AgentName)
		if title == "" {
			title = strings.TrimSpace(req.AgentID)
		}
		return MergeClientReloadPlans(title, req.Env, changeKind, changedAt, plans...)
	}

	rawID := strings.ToLower(strings.TrimSpace(req.AgentID))
	agentIDs := NormalizeTargetToAgentIDs(rawID)
	if len(agentIDs) > 1 {
		sharedEnv := cacheReloadProcessSnapshots(probeEnv)
		plans := make([]ClientReloadPlan, 0, len(agentIDs))
		for _, id := range agentIDs {
			subReq := req
			subReq.AgentID = id
			subReq.SubRequests = nil
			subReq.ChangedAt = changedAt
			subReq.ChangeKind = changeKind
			if sp, ok := FindSpec(id); ok {
				subReq.AgentName = sp.Name
			}
			plans = append(plans, EvaluateClientReloadWithEnv(subReq, sharedEnv))
		}
		title := strings.TrimSpace(req.AgentName)
		if title == "" {
			title = rawID
		}
		return MergeClientReloadPlans(title, req.Env, changeKind, changedAt, plans...)
	}

	agentID := rawID
	if len(agentIDs) == 1 {
		agentID = agentIDs[0]
	}
	req = canonicalClientReloadRequest(req)
	req.ChangeKind = changeKind
	req.ChangedAt = changedAt
	agentName := strings.TrimSpace(req.AgentName)
	spec, hasSpec := FindSpec(agentID)
	if agentName == "" && hasSpec {
		agentName = spec.Name
	}
	if agentName == "" {
		agentName = agentID
	}

	leafReq := ClientReloadRequest{
		daemonHomeDir:      req.daemonHomeDir,
		daemonHomeConflict: req.daemonHomeConflict,
		AgentID:            agentID,
		AgentName:          agentName,
		Env:                req.Env,
		ChangeKind:         changeKind,
		ChangedAt:          changedAt,
		WrittenPaths:       append([]string(nil), req.WrittenPaths...),
		ConfigRemovedEnv:   req.ConfigRemovedEnv,
		SyncVSCodePlugin:   req.SyncVSCodePlugin,
	}
	plan := ClientReloadPlan{
		AgentID:          rawID,
		AgentName:        agentName,
		Env:              req.Env,
		ChangeKind:       changeKind,
		ChangedAt:        changedAt,
		WrittenPaths:     append([]string(nil), req.WrittenPaths...),
		ConfigRemovedEnv: req.ConfigRemovedEnv,
		SyncVSCodePlugin: req.SyncVSCodePlugin,
		SourceRequests:   []ClientReloadRequest{leafReq},
	}

	// SSH 远端主机不检查本机 Windows 进程
	if req.Env.Kind == envscan.KindSSH {
		return plan
	}

	observedAt := nowFn()
	var procs []ProcessRecord
	if probeEnv.ListProcesses != nil {
		var err error
		procs, err = probeEnv.ListProcesses(req.Env)
		if err != nil {
			plan.ProbeErrors = append(plan.ProbeErrors, ClientReloadProbeError{Request: leafReq, Message: err.Error()})
			return plan
		}
	}
	if req.Env.Kind == envscan.KindWSL {
		target := make([]ProcessRecord, 0, len(procs))
		for _, pr := range procs {
			if pr.IsWSL {
				target = append(target, pr)
			}
		}
		procs = target
	}
	byPID := make(map[int]ProcessRecord, len(procs))
	for _, pr := range procs {
		if pr.PID > 0 {
			byPID[pr.PID] = pr
		}
	}

	switch agentID {
	case "codex":
		var err error
		plan.Clients, err = detectCodexAffectedClients(req, changedAt, procs, byPID, probeEnv)
		if err != nil {
			plan.ProbeErrors = append(plan.ProbeErrors, ClientReloadProbeError{Request: leafReq, Message: err.Error()})
		}
	case "claude":
		plan.Clients = detectClaudeAffectedClients(req, changedAt, procs, byPID, probeEnv)
	case "claude_desktop":
		plan.Clients = detectClaudeDesktopAffectedClients(req, changedAt, procs, probeEnv)
	case "antigravity":
		plan.Clients = detectAntigravityAffectedClients(req, changedAt, procs)
	case "antigravity_cli":
		plan.Clients = detectAntigravityCLIAffectedClients(req, changedAt, procs)
	case "kiro":
		plan.Clients = detectKiroAffectedClients(req, changedAt, procs)
	case "kiro_cli":
		plan.Clients = detectKiroCLIAffectedClients(req, changedAt, procs)
	case "cursor_cli":
		plan.Clients = detectCursorCLIAffectedClients(req, changedAt, procs)
	case "cursor", "windsurf", "zed", "trae", "qoder", "jetbrains", "void":
		plan.Clients = detectIDECoreAffectedClients(agentID, spec, req, changedAt, procs)
	case "opencode", "opencode_desktop", "goose", "goose_desktop", "zcode", "zcode_cli", "openclaw", "openclaw_desktop", "dsh", "workbuddy",
		"warp", "dyad", "mimo_code", "mimo_desktop", "zeroclaw", "zeroclaw_desktop", "chatbox", "cherry_studio", "lobehub":
		plan.Clients = detectHybridOrDesktopAgentClients(agentID, spec, req, changedAt, procs)
	case "cline", "roo", "kilocode", "vscode_copilot", "continue", "cody", "amazon_q", "amp_ext", "augment", "comate", "twinny":
		plan.Clients = detectExtensionHostAffectedClients(agentID, spec, req, changedAt, procs, probeEnv)
	default:
		if hasSpec {
			plan.Clients = detectGenericAgentClients(spec, req, changedAt, procs)
		}
	}

	if req.Env.Kind != envscan.KindWSL && (agentID == "codex" || (agentID == "claude" && claudeClientRequiresReload(req))) {
		for _, process := range procs {
			if (agentID == "codex" && !isCodexBinaryName(process.Name)) || (agentID == "claude" && !isClaudeBinaryName(process.Name)) || isProcessGUI(process) {
				continue
			}
			args := reloadProcessArguments(process)
			possibleWorker := process.CmdLine == "" || (agentID == "codex" && codexReloadSubcommand(args) == "app-server") ||
				(agentID == "claude" && (reloadHasOptionValue(args, "--output-format", "stream-json") || reloadHasOptionValue(args, "--input-format", "stream-json")))
			if possibleWorker && (process.CmdLine == "" || process.InspectionUnknown) && !hasInteractiveShellAncestor(process.PID, byPID) && findAncestorIDEHost(process.PID, byPID) != "" {
				plan.ProbeErrors = append(plan.ProbeErrors, ClientReloadProbeError{Request: leafReq, Message: fmt.Sprintf("cannot verify %s worker PID %d transport", agentName, process.PID)})
				break
			}
		}
	}
	for i := range plan.Clients {
		if plan.Clients[i].IsWSLDaemon {
			plan.SourceRequests[0].daemonHomeDir = plan.Clients[i].DaemonHomeDir
		}
		plan.Clients[i].Env = req.Env
		plan.Clients[i].ChangedAt = changedAt
		plan.Clients[i].ObservedAt = observedAt
		if req.Env.Kind == envscan.KindWSL && (plan.Clients[i].Kind == ClientKindIDEExtension || plan.Clients[i].Kind == ClientKindIDEHost) {
			plan.Clients[i].ActionMode = ActionReloadIDEGuide
			plan.Clients[i].CanKillOnly = false
			plan.Clients[i].CanRestartApp = false
			plan.Clients[i].GuideHintKey = "t_client_reload_guide_wsl_extension"
			plan.Clients[i].GuideHintArgs = i18n.Args{"ide": plan.Clients[i].HostIDEName, "env": firstNonEmptyStr(req.Env.Label, req.Env.ID)}
		}
	}
	plan.ApplyConfirmations()
	sortAffectedClients(plan.Clients)
	return plan
}

// MergeClientReloadPlans 合并多个 Agent 的客户端重载检测结果并按客户端 ID 去重，同时保留全部原始子请求以支持复检。
func MergeClientReloadPlans(title string, env envscan.Environment, kind ClientChangeKind, changedAt time.Time, plans ...ClientReloadPlan) ClientReloadPlan {
	merged := ClientReloadPlan{
		AgentID:    "multi",
		AgentName:  strings.TrimSpace(title),
		Env:        env,
		ChangeKind: kind,
		ChangedAt:  changedAt,
	}
	indexByID := make(map[string]int)
	seenPaths := make(map[string]bool)
	seenReqKey := make(map[string]int)
	appendSourceReq := func(r ClientReloadRequest) {
		r = canonicalClientReloadRequest(r)
		r.SubRequests = nil
		aid := strings.ToLower(strings.TrimSpace(r.AgentID))
		if aid == "" || aid == "multi" {
			return
		}
		key := aid + "\x00" + clientReloadEnvironmentKey(r.Env)
		if idx, ok := seenReqKey[key]; ok {
			prev := &merged.SourceRequests[idx]
			if prev.daemonHomeDir == "" {
				prev.daemonHomeDir = r.daemonHomeDir
			}
			prev.daemonHomeConflict = prev.daemonHomeConflict || r.daemonHomeConflict || (r.daemonHomeDir != "" && prev.daemonHomeDir != r.daemonHomeDir)
			if r.ChangedAt.After(prev.ChangedAt) {
				prev.ChangedAt = r.ChangedAt
			}
			if r.ChangeKind == ChangeKindAccount {
				prev.ChangeKind = ChangeKindAccount
			} else if prev.ChangeKind != ChangeKindAccount && r.ChangeKind == ChangeKindMCP {
				prev.ChangeKind = ChangeKindMCP
			} else if prev.ChangeKind == "" {
				prev.ChangeKind = r.ChangeKind
			}
			prev.ConfigRemovedEnv = prev.ConfigRemovedEnv || r.ConfigRemovedEnv
			prev.SyncVSCodePlugin = prev.SyncVSCodePlugin || r.SyncVSCodePlugin
			if prev.Env.HomeDir == "" && r.Env.HomeDir != "" {
				prev.Env = r.Env
			}
			pathSet := make(map[string]bool, len(prev.WrittenPaths)+len(r.WrittenPaths))
			for _, p := range prev.WrittenPaths {
				pathSet[p] = true
			}
			for _, p := range r.WrittenPaths {
				if p != "" && !pathSet[p] {
					pathSet[p] = true
					prev.WrittenPaths = append(prev.WrittenPaths, p)
				}
			}
			return
		}
		seenReqKey[key] = len(merged.SourceRequests)
		merged.SourceRequests = append(merged.SourceRequests, cloneSingleClientReloadRequest(r))
	}
	for _, pl := range plans {
		merged.ProbeErrors = append(merged.ProbeErrors, pl.ProbeErrors...)
		merged.ConfirmedRequests = append(merged.ConfirmedRequests, cloneClientReloadRequests(pl.ConfirmedRequests)...)
		if merged.ChangedAt.IsZero() || (!pl.ChangedAt.IsZero() && pl.ChangedAt.After(merged.ChangedAt)) {
			merged.ChangedAt = pl.ChangedAt
		}
		if len(pl.SourceRequests) > 0 {
			for _, sr := range pl.SourceRequests {
				appendSourceReq(sr)
			}
		} else if pl.AgentID != "" && pl.AgentID != "multi" {
			appendSourceReq(pl.Request())
		}
		for _, wp := range pl.WrittenPaths {
			if wp != "" && !seenPaths[wp] {
				seenPaths[wp] = true
				merged.WrittenPaths = append(merged.WrittenPaths, wp)
			}
		}
		for _, cl := range pl.Clients {
			if cl.Env.Kind == "" {
				cl.Env = pl.Env
			}
			key := cl.Key()
			if idx, exists := indexByID[key]; exists {
				existing := &merged.Clients[idx]
				newer := cl.ChangedAt.After(existing.ChangedAt) || (cl.ChangedAt.Equal(existing.ChangedAt) && cl.ObservedAt.After(existing.ObservedAt))
				older := cl.ChangedAt.Before(existing.ChangedAt) || (cl.ChangedAt.Equal(existing.ChangedAt) && cl.ObservedAt.Before(existing.ObservedAt))
				if newer {
					confirmed := existing.ManuallyConfirmed && !cl.ChangedAt.After(existing.ChangedAt)
					required := cl.Required || (existing.Required && !existing.ManuallyConfirmed && isProcessStale(cl.StartedAt, existing.ChangedAt))
					*existing = cloneAffectedClient(cl)
					existing.Required = required
					existing.ManuallyConfirmed = existing.ManuallyConfirmed || confirmed
					continue
				}
				if older {
					continue
				}
				existing.PIDs = mergeUniqueInts(existing.PIDs, cl.PIDs)
				if existing.PIDStartTimes == nil && len(cl.PIDStartTimes) > 0 {
					existing.PIDStartTimes = make(map[int]time.Time, len(cl.PIDStartTimes))
				}
				for pid, st := range cl.PIDStartTimes {
					if !st.IsZero() {
						existing.PIDStartTimes[pid] = st
					}
				}
				if existing.PIDFiletimes == nil && len(cl.PIDFiletimes) > 0 {
					existing.PIDFiletimes = make(map[int]uint64, len(cl.PIDFiletimes))
				}
				for pid, ft := range cl.PIDFiletimes {
					if ft != 0 {
						existing.PIDFiletimes[pid] = ft
					}
				}
				if existing.DaemonFiletime == 0 && cl.DaemonFiletime != 0 {
					existing.DaemonFiletime = cl.DaemonFiletime
				}
				existing.Required = existing.Required || cl.Required
				existing.Stale = existing.Stale || cl.Stale
				if existing.LaunchPath == "" {
					existing.LaunchPath = cl.LaunchPath
				}
				if existing.PackageFamilyName == "" {
					existing.PackageFamilyName = cl.PackageFamilyName
				}
				if existing.AppExecutionAlias == "" {
					existing.AppExecutionAlias = cl.AppExecutionAlias
				}
				existing.CanRestartApp = existing.CanRestartApp || cl.CanRestartApp
				continue
			}
			indexByID[key] = len(merged.Clients)
			merged.Clients = append(merged.Clients, cloneAffectedClient(cl))
		}
	}
	for _, sr := range merged.SourceRequests {
		if sr.daemonHomeConflict {
			merged.ProbeErrors = append(merged.ProbeErrors, ClientReloadProbeError{Request: sr, Message: codexHomeConflictMessage})
			kept := merged.Clients[:0]
			for _, cl := range merged.Clients {
				if !cl.IsWSLDaemon || !sr.MatchesClient(cl) {
					kept = append(kept, cl)
				}
			}
			merged.Clients = kept
		}
	}
	merged.ApplyConfirmations()
	sortAffectedClients(merged.Clients)
	return merged
}

// ExecuteClientReloadAction 针对用户明确确认的单个运行中客户端执行安全结束/重启/守护进程重载。
func ExecuteClientReloadAction(client AffectedRunningClient, mode ClientActionMode, env envscan.Environment) ClientReloadActionResult {
	if client.Kind == ClientKindCLISession {
		return ClientReloadActionResult{Error: "interactive CLI sessions cannot be terminated by client reload"}
	}
	if client.Env.Kind != "" {
		env = client.Env
	}
	if client.IsWSLDaemon && (env.Kind != envscan.KindWSL || strings.TrimSpace(env.Distro) == "" || strings.TrimSpace(env.HomeDir) == "") {
		return ClientReloadActionResult{Error: "the target WSL environment is incomplete"}
	}
	if env.Kind == envscan.KindWSL && mode != ActionRestartDaemon {
		return ClientReloadActionResult{Error: "reload WSL extensions from their editor window"}
	}
	return executeClientReloadActionOS(client, mode, env)
}

// InferChangeKindForProfileSwitch 根据配置方案改动的文件集合与切换前后 OAuth 账号状态推断变更类型。
// 若涉及凭据/账号文件（如 .credentials.json / auth.json / oauth_creds.json / kiro-auth-token.json）或 OAuth 账号身份发生变化，返回 ChangeKindAccount。
func InferChangeKindForProfileSwitch(agentID string, touchedPaths []string, beforeOAuth, afterOAuth *OAuthAccount) ClientChangeKind {
	if oauthAccountChanged(beforeOAuth, afterOAuth) || writtenPathsContainAuthFiles(touchedPaths) {
		return ChangeKindAccount
	}
	if len(touchedPaths) > 0 && allPathsContainAny(touchedPaths, "mcp_settings.json", "cline_mcp_settings.json", "mcp_config.json", "/mcp.json", `\mcp.json`, ".claude.json") {
		return ChangeKindMCP
	}
	_ = agentID
	return ChangeKindConfig
}

func oauthAccountChanged(before, after *OAuthAccount) bool {
	if before == nil && after == nil {
		return false
	}
	if (before == nil) != (after == nil) {
		return true
	}
	return before.Active != after.Active ||
		!strings.EqualFold(strings.TrimSpace(before.Account), strings.TrimSpace(after.Account)) ||
		strings.TrimSpace(before.Fingerprint) != strings.TrimSpace(after.Fingerprint) ||
		strings.TrimSpace(before.Provider) != strings.TrimSpace(after.Provider) ||
		strings.TrimSpace(before.Plan) != strings.TrimSpace(after.Plan) ||
		strings.TrimSpace(before.SourcePath) != strings.TrimSpace(after.SourcePath)
}

func writtenPathsContainAuthFiles(paths []string) bool {
	for _, p := range paths {
		low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
		if low == "" {
			continue
		}
		base := filepath.Base(low)
		switch base {
		case ".credentials.json", "credentials.json", "auth.json", "oauth_creds.json",
			"kiro-auth-token.json", "accounts.json", "auth_profiles.json", "state.vscdb":
			return true
		}
		if strings.Contains(low, "/sso/cache/") || strings.Contains(low, "oauth") && strings.HasSuffix(base, ".json") {
			return true
		}
	}
	return false
}

func cloneSingleClientReloadRequest(r ClientReloadRequest) ClientReloadRequest {
	cp := r
	if len(r.WrittenPaths) > 0 {
		cp.WrittenPaths = append([]string(nil), r.WrittenPaths...)
	}
	cp.SubRequests = nil
	return cp
}

func cloneClientReloadRequests(list []ClientReloadRequest) []ClientReloadRequest {
	if len(list) == 0 {
		return nil
	}
	out := make([]ClientReloadRequest, len(list))
	for i, r := range list {
		out[i] = cloneSingleClientReloadRequest(r)
	}
	return out
}

// DetectClaudeRemovedEnv 检查 Claude Code settings.json 保存前后是否移除了关键路由/认证/模型环境变量。
// 官方 Claude Code (onChangeAppState.ts) 的 settings.env 热加载为 additive-only，已删除的键仍滞留于运行中进程 env。
func DetectClaudeRemovedEnv(beforeContent, afterContent string) bool {
	beforeEnv := extractJSONEnvStrings(beforeContent)
	if len(beforeEnv) == 0 {
		return false
	}
	afterEnv := extractJSONEnvStrings(afterContent)
	watchedKeys := []string{
		"ANTHROPIC_BASE_URL",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_API_KEY",
		"ANTHROPIC_MODEL",
		"ANTHROPIC_SMALL_FAST_MODEL",
		"ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_OPUS_MODEL",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL",
		"CLAUDE_CODE_SUBAGENT_MODEL",
		"ANTHROPIC_REASONING_MODEL",
		"CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_VERTEX",
		"CLAUDE_CODE_USE_FOUNDRY",
		"HTTP_PROXY",
		"HTTPS_PROXY",
	}
	for _, k := range watchedKeys {
		prev := strings.TrimSpace(beforeEnv[k])
		if prev == "" {
			continue
		}
		if strings.TrimSpace(afterEnv[k]) == "" {
			return true
		}
	}
	return false
}

func extractJSONEnvStrings(raw string) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return nil
	}
	envRaw, ok := doc["env"].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(envRaw))
	for k, v := range envRaw {
		if s, ok := v.(string); ok {
			out[strings.ToUpper(strings.TrimSpace(k))] = s
		}
	}
	return out
}

// --- 各生态客户端精确检测逻辑 ---

func isProcessStale(startedAt, changedAt time.Time) bool {
	if startedAt.IsZero() || changedAt.IsZero() {
		return true
	}
	return !startedAt.After(changedAt)
}

type ideHostDef struct {
	ID        string
	Name      string
	ExeNames  []string
	ExtDirRel string
}

var knownIDEHosts = []ideHostDef{
	{ID: "vscode", Name: "VS Code", ExeNames: []string{"code.exe", "code"}, ExtDirRel: ".vscode/extensions"},
	{ID: "vscode_insiders", Name: "VS Code Insiders", ExeNames: []string{"code - insiders.exe", "code-insiders"}, ExtDirRel: ".vscode-insiders/extensions"},
	{ID: "cursor", Name: "Cursor", ExeNames: []string{"cursor.exe", "cursor"}, ExtDirRel: ".cursor/extensions"},
	{ID: "windsurf", Name: "Windsurf", ExeNames: []string{"windsurf.exe", "windsurf"}, ExtDirRel: ".windsurf/extensions"},
	{ID: "kiro", Name: "Kiro", ExeNames: []string{"kiro.exe", "kiro"}, ExtDirRel: ".kiro/extensions"},
	{ID: "antigravity", Name: "Antigravity", ExeNames: []string{"antigravity ide.exe", "antigravity ide"}, ExtDirRel: ".antigravity/extensions"},
}

func detectCodexAffectedClients(
	req ClientReloadRequest,
	changedAt time.Time,
	procs []ProcessRecord,
	byPID map[int]ProcessRecord,
	probeEnv ClientReloadEnv,
) ([]AffectedRunningClient, error) {
	var out []AffectedRunningClient
	var daemonErr error

	// 1. 识别 ChatGPT Desktop (MSIX OpenAI.Codex -> ChatGPT.exe) 与独立 Codex Desktop (Codex.exe GUI)
	//    同时归并其衍生的 app/resources/codex.exe app-server 与 codex-code-mode-host.exe 子进程。
	var desktopProcs []ProcessRecord
	desktopPIDSet := make(map[int]bool)
	for _, pr := range procs {
		if isChatGPTDesktopMainProcess(pr) {
			desktopProcs = append(desktopProcs, pr)
			desktopPIDSet[pr.PID] = true
		}
	}
	for _, pr := range procs {
		if desktopPIDSet[pr.PID] {
			continue
		}
		if isCodexChildOfDesktop(pr, desktopPIDSet, byPID) {
			desktopProcs = append(desktopProcs, pr)
			desktopPIDSet[pr.PID] = true
		}
	}
	if len(desktopProcs) > 0 && req.Env.Kind != envscan.KindWSL {
		launchPath, pfn := pickDesktopLaunchInfo(desktopProcs, []string{"chatgpt.exe", "codex.exe"})
		alias := ""
		if probeEnv.FindAppAlias != nil {
			alias = probeEnv.FindAppAlias("chatgpt-desktop.exe")
		}
		reasonKey := "t_client_reload_reason_codex_desktop_config"
		if req.ChangeKind == ChangeKindAccount {
			reasonKey = "t_client_reload_reason_codex_desktop_account"
		}
		started, pids, startMap, ftMap := summarizeProcessGroup(desktopProcs)
		out = append(out, AffectedRunningClient{
			ID:                "codex_chatgpt_desktop",
			AgentID:           "codex",
			Kind:              ClientKindDesktopApp,
			DisplayName:       "ChatGPT Desktop (Codex)",
			ProcessName:       primaryProcessName(desktopProcs, "ChatGPT.exe"),
			PIDs:              pids,
			PIDStartTimes:     startMap,
			PIDFiletimes:      ftMap,
			StartedAt:         started,
			Stale:             anyProcessStale(desktopProcs, changedAt),
			Required:          true,
			ActionMode:        ActionRestartApp,
			CanRestartApp:     launchPath != "" || pfn != "" || alias != "",
			CanKillOnly:       true,
			LaunchPath:        launchPath,
			PackageFamilyName: pfn,
			AppExecutionAlias: alias,
			ReasonKey:         reasonKey,
			ReasonText:        i18n.T(reasonKey),
			GuideHintKey:      "t_client_reload_guide_electron_quit",
			GuideHintText:     i18n.T("t_client_reload_guide_electron_quit"),
		})
	}

	// 2. 识别 Codex Managed Daemon (codex app-server --managed-daemon 或 daemon.pid)
	var daemonPIDs []int
	daemonStartTimes := make(map[int]time.Time)
	daemonFiletimes := make(map[int]uint64)
	var daemonStarted time.Time
	var daemonFiletime uint64
	var daemonBootID, daemonStartText, daemonExePath, daemonHomeDir string
	var daemonStartTicks uint64
	isWSLDaemon := false
	if probeEnv.ReadCodexDaemon != nil {
		rec, err := probeEnv.ReadCodexDaemon(req, procs)
		daemonErr = err
		if rec != nil && rec.Alive && rec.PID > 0 {
			daemonPIDs = append(daemonPIDs, rec.PID)
			daemonStarted = rec.StartedAt
			daemonFiletime = rec.RawFiletime
			isWSLDaemon = rec.IsWSL
			daemonBootID, daemonStartText, daemonStartTicks = rec.BootID, rec.StartText, rec.StartTicks
			daemonExePath = strings.TrimSpace(rec.ExePath)
			daemonHomeDir = strings.TrimSpace(rec.HomeDir)
			if !rec.StartedAt.IsZero() {
				daemonStartTimes[rec.PID] = rec.StartedAt
			}
			if rec.RawFiletime != 0 {
				daemonFiletimes[rec.PID] = rec.RawFiletime
			}
		}
	}
	daemonPIDSet := make(map[int]bool, len(daemonPIDs))
	for _, pid := range daemonPIDs {
		daemonPIDSet[pid] = true
	}
	// 只操作 daemon.pid 已核验的实例，不把命令行中出现相同词语的 CLI 或其他配置目录的 daemon 并入。
	for _, process := range procs {
		if !daemonPIDSet[process.PID] {
			continue
		}
		if !process.StartedAt.IsZero() {
			daemonStartTimes[process.PID] = process.StartedAt
		}
		if process.CreationFiletime != 0 {
			daemonFiletimes[process.PID] = process.CreationFiletime
		}
		if daemonExePath == "" {
			exe := strings.TrimSpace(process.ExePath)
			if exe != "" && !strings.HasSuffix(exe, " (deleted)") {
				daemonExePath = exe
			}
		}
	}

	if len(daemonPIDs) > 0 {
		sort.Ints(daemonPIDs)
		guideKey := ""
		guide := ""
		if isWSLDaemon {
			guideKey = "t_client_reload_guide_wsl_daemon"
			guide = i18n.T("t_client_reload_guide_wsl_daemon")
		}
		out = append(out, AffectedRunningClient{
			ID:               "codex_managed_daemon",
			AgentID:          "codex",
			Kind:             ClientKindDaemon,
			DisplayName:      "Codex Managed Daemon",
			ProcessName:      "codex app-server --managed-daemon",
			PIDs:             daemonPIDs,
			PIDStartTimes:    daemonStartTimes,
			PIDFiletimes:     daemonFiletimes,
			DaemonFiletime:   daemonFiletime,
			DaemonBootID:     daemonBootID,
			DaemonStartTicks: daemonStartTicks,
			DaemonStartText:  daemonStartText,
			DaemonExePath:    daemonExePath,
			DaemonHomeDir:    daemonHomeDir,
			StartedAt:        daemonStarted,
			Stale:            isProcessStale(daemonStarted, changedAt),
			Required:         true,
			ActionMode:       ActionRestartDaemon,
			CanKillOnly:      !isWSLDaemon,
			CLICommand:       formatCodexDaemonManualCommand(req.Env, daemonHomeDir, isWSLDaemon),
			ReasonKey:        "t_client_reload_reason_codex_daemon",
			ReasonText:       i18n.T("t_client_reload_reason_codex_daemon"),
			GuideHintKey:     guideKey,
			GuideHintText:    guide,
			IsWSLDaemon:      isWSLDaemon,
		})
	}

	// 3. 识别本机 Windows 侧 VS Code / Cursor / Windsurf / Antigravity / Kiro 中的 Codex 插件 (openai.chatgpt)
	// 修改 WSL 环境配置时不选中无关的 Windows 本地插件进程，避免误中断 Windows 工作流
	extWorkersByIDE := make(map[string][]ProcessRecord)
	extWorkerPIDSet := make(map[int]bool)
	{
		for _, pr := range procs {
			if desktopPIDSet[pr.PID] || daemonPIDSet[pr.PID] || !isCodexBinaryName(pr.Name) {
				continue
			}
			if hostID, ok := matchCodexExtensionWorker(pr, byPID); ok {
				extWorkersByIDE[hostID] = append(extWorkersByIDE[hostID], pr)
				extWorkerPIDSet[pr.PID] = true
			}
		}
		for _, hostDef := range knownIDEHosts {
			if workers := extWorkersByIDE[hostDef.ID]; len(workers) > 0 {
				started, pids, startMap, ftMap := summarizeProcessGroup(workers)
				out = append(out, AffectedRunningClient{
					ID:            "codex_ext_" + hostDef.ID,
					AgentID:       "codex",
					Kind:          ClientKindIDEExtension,
					DisplayName:   hostDef.Name + " · Codex",
					ProcessName:   primaryProcessName(workers, "codex.exe"),
					HostIDEName:   hostDef.Name,
					PIDs:          pids,
					PIDStartTimes: startMap,
					PIDFiletimes:  ftMap,
					StartedAt:     started,
					Stale:         anyProcessStale(workers, changedAt),
					Required:      true,
					ActionMode:    ActionKillWorker,
					CanKillOnly:   true,
					ReasonKey:     "t_client_reload_reason_codex_ext_worker",
					ReasonArgs:    i18n.Args{"ide": hostDef.Name},
					ReasonText:    i18n.Tf("t_client_reload_reason_codex_ext_worker", i18n.Args{"ide": hostDef.Name}),
					GuideHintKey:  "t_client_reload_guide_vscode_reload",
					GuideHintArgs: i18n.Args{"ide": hostDef.Name},
					GuideHintText: i18n.Tf("t_client_reload_guide_vscode_reload", i18n.Args{"ide": hostDef.Name}),
				})
				continue
			}
			hostProcs := findRunningIDEHostProcesses(procs, hostDef)
			if len(hostProcs) > 0 && probeEnv.DetectIDEExtension != nil && probeEnv.DetectIDEExtension(req.Env, hostDef.ID, "openai.chatgpt-") {
				started, pids, startMap, ftMap := summarizeProcessGroup(hostProcs)
				launchPath, pfn := pickDesktopLaunchInfo(hostProcs, hostDef.ExeNames)
				out = append(out, AffectedRunningClient{
					ID:                "codex_ext_host_" + hostDef.ID,
					AgentID:           "codex",
					Kind:              ClientKindIDEHost,
					DisplayName:       hostDef.Name + " · Codex",
					ProcessName:       primaryProcessName(hostProcs, hostDef.ExeNames[0]),
					HostIDEName:       hostDef.Name,
					PIDs:              pids,
					PIDStartTimes:     startMap,
					PIDFiletimes:      ftMap,
					StartedAt:         started,
					Stale:             isIDEWindowReloadStale(hostProcs, changedAt),
					Required:          true,
					ActionMode:        ActionReloadIDEGuide,
					CanRestartApp:     launchPath != "" || pfn != "",
					LaunchPath:        launchPath,
					PackageFamilyName: pfn,
					ReasonKey:         "t_client_reload_reason_codex_ext_host",
					ReasonArgs:        i18n.Args{"ide": hostDef.Name},
					ReasonText:        i18n.Tf("t_client_reload_reason_codex_ext_host", i18n.Args{"ide": hostDef.Name}),
					GuideHintKey:      "t_client_reload_guide_vscode_reload",
					GuideHintArgs:     i18n.Args{"ide": hostDef.Name},
					GuideHintText:     i18n.Tf("t_client_reload_guide_vscode_reload", i18n.Args{"ide": hostDef.Name}),
				})
			}
		}
	}

	// 4. 其余控制台 Codex CLI 交互式会话（绝不强杀，仅温和提示新开会话）
	{
		var cliProcs []ProcessRecord
		for _, pr := range procs {
			if desktopPIDSet[pr.PID] || daemonPIDSet[pr.PID] || extWorkerPIDSet[pr.PID] {
				continue
			}
			if isCodexBinaryName(pr.Name) && !isProcessGUI(pr) {
				cliProcs = append(cliProcs, pr)
			}
		}
		if len(cliProcs) > 0 {
			started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
			out = append(out, AffectedRunningClient{
				ID:            "codex_cli_sessions",
				AgentID:       "codex",
				Kind:          ClientKindCLISession,
				DisplayName:   "Codex CLI",
				ProcessName:   primaryProcessName(cliProcs, "codex.exe"),
				PIDs:          pids,
				PIDStartTimes: startMap,
				PIDFiletimes:  ftMap,
				StartedAt:     started,
				Stale:         anyProcessStale(cliProcs, changedAt),
				Required:      false,
				ActionMode:    ActionNewCLISession,
				CLICommand:    "codex",
				ReasonKey:     "t_client_reload_reason_cli_session",
				ReasonArgs:    i18n.Args{"count": len(pids), "name": "Codex CLI"},
				ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": "Codex CLI"}),
			})
		}
	}
	return out, daemonErr
}

func claudeClientRequiresReload(req ClientReloadRequest) bool {
	return req.ConfigRemovedEnv ||
		req.ChangeKind == ChangeKindAccount ||
		req.ChangeKind == ChangeKindMCP ||
		req.SyncVSCodePlugin ||
		strings.EqualFold(req.AgentID, "vscode_claude") ||
		writtenPathsContainAuthFiles(req.WrittenPaths)
}

func detectClaudeAffectedClients(
	req ClientReloadRequest,
	changedAt time.Time,
	procs []ProcessRecord,
	byPID map[int]ProcessRecord,
	probeEnv ClientReloadEnv,
) []AffectedRunningClient {
	// Claude Code CLI 对 settings.json 的增量 env 修改会自动热重载，
	// 但以下情况运行中进程不会完全热生效：
	// 1. 删除/清空了 ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY 等 env（官方 additive-only）
	// 2. 切换 OAuth 账号（.credentials.json 等凭据文件）
	// 3. 修改 MCP（.claude.json）
	// 4. 显式配置了 VS Code 插件联动（vscode_claude / SyncVSCodePlugin）
	if !claudeClientRequiresReload(req) {
		return nil
	}

	var out []AffectedRunningClient
	extWorkersByIDE := make(map[string][]ProcessRecord)
	extWorkerPIDSet := make(map[int]bool)

	for _, pr := range procs {
		if !isClaudeBinaryName(pr.Name) || isClaudeDesktopProcess(pr) {
			continue
		}
		if hostID, ok := matchClaudeExtensionWorker(pr, byPID); ok {
			extWorkersByIDE[hostID] = append(extWorkersByIDE[hostID], pr)
			extWorkerPIDSet[pr.PID] = true
		}
	}

	for _, hostDef := range knownIDEHosts {
		if workers := extWorkersByIDE[hostDef.ID]; len(workers) > 0 {
			started, pids, startMap, ftMap := summarizeProcessGroup(workers)
			out = append(out, AffectedRunningClient{
				ID:            "claude_ext_" + hostDef.ID,
				AgentID:       "claude",
				Kind:          ClientKindIDEExtension,
				DisplayName:   hostDef.Name + " · Claude Code",
				ProcessName:   primaryProcessName(workers, "claude.exe"),
				HostIDEName:   hostDef.Name,
				PIDs:          pids,
				PIDStartTimes: startMap,
				PIDFiletimes:  ftMap,
				StartedAt:     started,
				Stale:         anyProcessStale(workers, changedAt),
				Required:      true,
				ActionMode:    ActionKillWorker,
				CanKillOnly:   true,
				ReasonKey:     "t_client_reload_reason_claude_ext_worker",
				ReasonArgs:    i18n.Args{"ide": hostDef.Name},
				ReasonText:    i18n.Tf("t_client_reload_reason_claude_ext_worker", i18n.Args{"ide": hostDef.Name}),
				GuideHintKey:  "t_client_reload_guide_vscode_reload",
				GuideHintArgs: i18n.Args{"ide": hostDef.Name},
				GuideHintText: i18n.Tf("t_client_reload_guide_vscode_reload", i18n.Args{"ide": hostDef.Name}),
			})
			continue
		}
		hostProcs := findRunningIDEHostProcesses(procs, hostDef)
		if len(hostProcs) > 0 && probeEnv.DetectIDEExtension != nil && probeEnv.DetectIDEExtension(req.Env, hostDef.ID, "anthropic.claude-code-") {
			started, pids, startMap, ftMap := summarizeProcessGroup(hostProcs)
			launchPath, pfn := pickDesktopLaunchInfo(hostProcs, hostDef.ExeNames)
			out = append(out, AffectedRunningClient{
				ID:                "claude_ext_host_" + hostDef.ID,
				AgentID:           "claude",
				Kind:              ClientKindIDEHost,
				DisplayName:       hostDef.Name + " · Claude Code",
				ProcessName:       primaryProcessName(hostProcs, hostDef.ExeNames[0]),
				HostIDEName:       hostDef.Name,
				PIDs:              pids,
				PIDStartTimes:     startMap,
				PIDFiletimes:      ftMap,
				StartedAt:         started,
				Stale:             isIDEWindowReloadStale(hostProcs, changedAt),
				Required:          true,
				ActionMode:        ActionReloadIDEGuide,
				CanRestartApp:     launchPath != "" || pfn != "",
				LaunchPath:        launchPath,
				PackageFamilyName: pfn,
				ReasonKey:         "t_client_reload_reason_claude_ext_host",
				ReasonArgs:        i18n.Args{"ide": hostDef.Name},
				ReasonText:        i18n.Tf("t_client_reload_reason_claude_ext_host", i18n.Args{"ide": hostDef.Name}),
				GuideHintKey:      "t_client_reload_guide_vscode_reload",
				GuideHintArgs:     i18n.Args{"ide": hostDef.Name},
				GuideHintText:     i18n.Tf("t_client_reload_guide_vscode_reload", i18n.Args{"ide": hostDef.Name}),
			})
		}
	}

	var cliProcs []ProcessRecord
	for _, pr := range procs {
		if extWorkerPIDSet[pr.PID] || !isClaudeBinaryName(pr.Name) || isClaudeDesktopProcess(pr) {
			continue
		}
		cliProcs = append(cliProcs, pr)
	}
	if len(cliProcs) > 0 {
		started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
		reasonKey := "t_client_reload_reason_claude_cli_account"
		if req.ConfigRemovedEnv {
			reasonKey = "t_client_reload_reason_claude_cli_env_removed"
		}
		out = append(out, AffectedRunningClient{
			ID:            "claude_cli_sessions",
			AgentID:       "claude",
			Kind:          ClientKindCLISession,
			DisplayName:   "Claude Code CLI",
			ProcessName:   primaryProcessName(cliProcs, "claude.exe"),
			PIDs:          pids,
			PIDStartTimes: startMap,
			PIDFiletimes:  ftMap,
			StartedAt:     started,
			Stale:         anyProcessStale(cliProcs, changedAt),
			Required:      false,
			ActionMode:    ActionNewCLISession,
			CLICommand:    "claude",
			ReasonKey:     reasonKey,
			ReasonText:    i18n.T(reasonKey),
		})
	}

	return out
}

func detectClaudeDesktopAffectedClients(
	req ClientReloadRequest,
	changedAt time.Time,
	procs []ProcessRecord,
	probeEnv ClientReloadEnv,
) []AffectedRunningClient {
	if req.Env.Kind == envscan.KindWSL {
		return nil
	}
	var desktopProcs []ProcessRecord
	for _, pr := range procs {
		if isClaudeDesktopProcess(pr) {
			desktopProcs = append(desktopProcs, pr)
		}
	}
	if len(desktopProcs) == 0 {
		return nil
	}
	launchPath, pfn := pickDesktopLaunchInfo(desktopProcs, []string{"claude.exe", "claude-desktop"})
	alias := ""
	if pfn != "" && probeEnv.FindAppAlias != nil {
		alias = probeEnv.FindAppAlias("claude.exe")
	}
	started, pids, startMap, ftMap := summarizeProcessGroup(desktopProcs)
	return []AffectedRunningClient{{
		ID:                "claude_desktop_app",
		AgentID:           "claude_desktop",
		Kind:              ClientKindDesktopApp,
		DisplayName:       "Claude Desktop",
		ProcessName:       primaryProcessName(desktopProcs, "Claude.exe"),
		PIDs:              pids,
		PIDStartTimes:     startMap,
		PIDFiletimes:      ftMap,
		StartedAt:         started,
		Stale:             anyProcessStale(desktopProcs, changedAt),
		Required:          true,
		ActionMode:        ActionRestartApp,
		CanRestartApp:     launchPath != "" || pfn != "" || alias != "",
		CanKillOnly:       true,
		LaunchPath:        launchPath,
		PackageFamilyName: pfn,
		AppExecutionAlias: alias,
		ReasonKey:         "t_client_reload_reason_claude_desktop",
		ReasonText:        i18n.T("t_client_reload_reason_claude_desktop"),
		GuideHintKey:      "t_client_reload_guide_electron_quit",
		GuideHintText:     i18n.T("t_client_reload_guide_electron_quit"),
	}}
}

func detectAntigravityAffectedClients(req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	var out []AffectedRunningClient
	var deskProcs, cliProcs []ProcessRecord
	for _, pr := range procs {
		switch pr.Name {
		case "antigravity ide.exe", "antigravity ide":
			deskProcs = append(deskProcs, pr)
		case "agy.exe", "agy":
			cliProcs = append(cliProcs, pr)
		}
	}
	// Antigravity 是基于 VS Code 的完整编辑器/IDE：标记为 ClientKindIDEHost，禁止进入批量一键重启且点击重启必须二次确认防未保存编辑丢失
	if len(deskProcs) > 0 && req.Env.Kind != envscan.KindWSL {
		launchPath, pfn := pickDesktopLaunchInfo(deskProcs, []string{"antigravity ide.exe", "antigravity ide"})
		started, pids, startMap, ftMap := summarizeProcessGroup(deskProcs)
		out = append(out, AffectedRunningClient{
			ID:                "antigravity_desktop",
			AgentID:           "antigravity",
			Kind:              ClientKindIDEHost,
			DisplayName:       "Antigravity IDE",
			ProcessName:       primaryProcessName(deskProcs, "Antigravity IDE.exe"),
			HostIDEName:       "Antigravity",
			PIDs:              pids,
			PIDStartTimes:     startMap,
			PIDFiletimes:      ftMap,
			StartedAt:         started,
			Stale:             anyProcessStale(deskProcs, changedAt),
			Required:          true,
			ActionMode:        ActionRestartApp,
			CanRestartApp:     launchPath != "" || pfn != "",
			CanKillOnly:       true,
			LaunchPath:        launchPath,
			PackageFamilyName: pfn,
			ReasonKey:         "t_client_reload_reason_antigravity_desktop",
			ReasonText:        i18n.T("t_client_reload_reason_antigravity_desktop"),
			GuideHintKey:      "t_client_reload_guide_electron_quit",
			GuideHintText:     i18n.T("t_client_reload_guide_electron_quit"),
		})
	}
	if len(cliProcs) > 0 && req.Env.Kind != envscan.KindWSL {
		started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
		out = append(out, AffectedRunningClient{
			ID:            "antigravity_cli",
			AgentID:       "antigravity",
			Kind:          ClientKindCLISession,
			DisplayName:   "Antigravity CLI (agy)",
			ProcessName:   primaryProcessName(cliProcs, "agy.exe"),
			PIDs:          pids,
			PIDStartTimes: startMap,
			PIDFiletimes:  ftMap,
			StartedAt:     started,
			Stale:         anyProcessStale(cliProcs, changedAt),
			Required:      false,
			ActionMode:    ActionNewCLISession,
			CLICommand:    "agy",
			ReasonKey:     "t_client_reload_reason_cli_session",
			ReasonArgs:    i18n.Args{"count": len(pids), "name": "agy"},
			ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": "agy"}),
		})
	}
	return out
}

func detectAntigravityCLIAffectedClients(req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	if req.Env.Kind == envscan.KindWSL {
		return nil
	}
	var cliProcs []ProcessRecord
	for _, pr := range procs {
		if pr.Name == "agy.exe" || pr.Name == "agy" {
			cliProcs = append(cliProcs, pr)
		}
	}
	if len(cliProcs) == 0 {
		return nil
	}
	started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
	return []AffectedRunningClient{{
		ID:            "antigravity_cli",
		AgentID:       "antigravity_cli",
		Kind:          ClientKindCLISession,
		DisplayName:   "Antigravity CLI (agy)",
		ProcessName:   primaryProcessName(cliProcs, "agy.exe"),
		PIDs:          pids,
		PIDStartTimes: startMap,
		PIDFiletimes:  ftMap,
		StartedAt:     started,
		Stale:         anyProcessStale(cliProcs, changedAt),
		Required:      false,
		ActionMode:    ActionNewCLISession,
		CLICommand:    "agy",
		ReasonKey:     "t_client_reload_reason_cli_session",
		ReasonArgs:    i18n.Args{"count": len(pids), "name": "agy"},
		ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": "agy"}),
	}}
}

func detectKiroCLIAffectedClients(req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	if req.Env.Kind == envscan.KindWSL {
		return nil
	}
	var cliProcs []ProcessRecord
	for _, pr := range procs {
		if pr.Name == "kiro-cli.exe" || pr.Name == "kiro-cli" {
			cliProcs = append(cliProcs, pr)
		}
	}
	if len(cliProcs) == 0 {
		return nil
	}
	started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
	return []AffectedRunningClient{{
		ID:            "kiro_cli",
		AgentID:       "kiro_cli",
		Kind:          ClientKindCLISession,
		DisplayName:   "Kiro CLI",
		ProcessName:   primaryProcessName(cliProcs, "kiro-cli.exe"),
		PIDs:          pids,
		PIDStartTimes: startMap,
		PIDFiletimes:  ftMap,
		StartedAt:     started,
		Stale:         anyProcessStale(cliProcs, changedAt),
		Required:      false,
		ActionMode:    ActionNewCLISession,
		CLICommand:    "kiro-cli",
		ReasonKey:     "t_client_reload_reason_cli_session",
		ReasonArgs:    i18n.Args{"count": len(pids), "name": "kiro-cli"},
		ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": "kiro-cli"}),
	}}
}

func detectKiroAffectedClients(req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	var out []AffectedRunningClient
	var ideProcs, cliProcs []ProcessRecord
	for _, pr := range procs {
		switch pr.Name {
		case "kiro.exe", "kiro":
			ideProcs = append(ideProcs, pr)
		case "kiro-cli.exe", "kiro-cli":
			cliProcs = append(cliProcs, pr)
		}
	}
	// Kiro IDE 热加载 mcp.json，但切换 OAuth 账号或核心设置/端点时内存缓存旧 accessToken，必须重启 IDE（且经二次确认防未保存编辑丢失）
	if len(ideProcs) > 0 && req.Env.Kind != envscan.KindWSL && req.ChangeKind != ChangeKindMCP {
		launchPath, pfn := pickDesktopLaunchInfo(ideProcs, []string{"kiro.exe", "kiro"})
		started, pids, startMap, ftMap := summarizeProcessGroup(ideProcs)
		isAuthChange := req.ChangeKind == ChangeKindAccount || writtenPathsContainAuthFiles(req.WrittenPaths)
		out = append(out, AffectedRunningClient{
			ID:                "kiro_ide",
			AgentID:           "kiro",
			Kind:              ClientKindIDEHost,
			DisplayName:       "Kiro IDE",
			ProcessName:       primaryProcessName(ideProcs, "Kiro.exe"),
			HostIDEName:       "Kiro",
			PIDs:              pids,
			PIDStartTimes:     startMap,
			PIDFiletimes:      ftMap,
			StartedAt:         started,
			Stale:             anyProcessStale(ideProcs, changedAt),
			Required:          isAuthChange,
			ActionMode:        ActionRestartApp,
			CanRestartApp:     launchPath != "" || pfn != "",
			CanKillOnly:       true,
			LaunchPath:        launchPath,
			PackageFamilyName: pfn,
			ReasonKey:         "t_client_reload_reason_kiro_ide_auth",
			ReasonText:        i18n.T("t_client_reload_reason_kiro_ide_auth"),
			GuideHintKey:      "t_client_reload_guide_electron_quit",
			GuideHintText:     i18n.T("t_client_reload_guide_electron_quit"),
		})
	}
	if len(cliProcs) > 0 && req.Env.Kind != envscan.KindWSL {
		started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
		out = append(out, AffectedRunningClient{
			ID:            "kiro_cli",
			AgentID:       "kiro",
			Kind:          ClientKindCLISession,
			DisplayName:   "Kiro CLI",
			ProcessName:   primaryProcessName(cliProcs, "kiro-cli.exe"),
			PIDs:          pids,
			PIDStartTimes: startMap,
			PIDFiletimes:  ftMap,
			StartedAt:     started,
			Stale:         anyProcessStale(cliProcs, changedAt),
			Required:      false,
			ActionMode:    ActionNewCLISession,
			CLICommand:    "kiro-cli",
			ReasonKey:     "t_client_reload_reason_cli_session",
			ReasonArgs:    i18n.Args{"count": len(pids), "name": "kiro-cli"},
			ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": "kiro-cli"}),
		})
	}
	return out
}

func detectIDECoreAffectedClients(agentID string, spec AgentSpec, req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	// Cursor / Windsurf / Zed 日常热加载 settings/mcp，但切 OAuth 账号时需重载窗口或重启
	if req.Env.Kind == envscan.KindWSL || (req.ChangeKind != ChangeKindAccount && !writtenPathsContainAuthFiles(req.WrittenPaths)) {
		return nil
	}
	matched := matchProcessRecordsByNames(procs, spec.ProcessNames)
	if len(matched) == 0 {
		return nil
	}
	launchPath, pfn := pickDesktopLaunchInfo(matched, spec.ProcessNames)
	started, pids, startMap, ftMap := summarizeProcessGroup(matched)
	return []AffectedRunningClient{{
		ID:                agentID + "_ide",
		AgentID:           agentID,
		Kind:              ClientKindIDEHost,
		DisplayName:       spec.Name,
		ProcessName:       primaryProcessName(matched, spec.ProcessNames[0]),
		HostIDEName:       spec.Name,
		PIDs:              pids,
		PIDStartTimes:     startMap,
		PIDFiletimes:      ftMap,
		StartedAt:         started,
		Stale:             isIDEWindowReloadStale(matched, changedAt),
		Required:          true,
		ActionMode:        ActionReloadIDEGuide,
		CanRestartApp:     launchPath != "" || pfn != "",
		LaunchPath:        launchPath,
		PackageFamilyName: pfn,
		ReasonKey:         "t_client_reload_reason_ide_account",
		ReasonArgs:        i18n.Args{"name": spec.Name},
		ReasonText:        i18n.Tf("t_client_reload_reason_ide_account", i18n.Args{"name": spec.Name}),
		GuideHintKey:      "t_client_reload_guide_vscode_reload",
		GuideHintArgs:     i18n.Args{"ide": spec.Name},
		GuideHintText:     i18n.Tf("t_client_reload_guide_vscode_reload", i18n.Args{"ide": spec.Name}),
	}}
}

func detectCursorCLIAffectedClients(req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	if req.Env.Kind == envscan.KindWSL {
		return nil
	}
	var cliProcs []ProcessRecord
	for _, pr := range procs {
		if isCursorCLIProcessRecord(pr) {
			cliProcs = append(cliProcs, pr)
		}
	}
	if len(cliProcs) == 0 {
		return nil
	}
	started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
	return []AffectedRunningClient{{
		ID:            "cursor_cli",
		AgentID:       "cursor_cli",
		Kind:          ClientKindCLISession,
		DisplayName:   "Cursor CLI",
		ProcessName:   primaryProcessName(cliProcs, "cursor-agent"),
		PIDs:          pids,
		PIDStartTimes: startMap,
		PIDFiletimes:  ftMap,
		StartedAt:     started,
		Stale:         anyProcessStale(cliProcs, changedAt),
		Required:      false,
		ActionMode:    ActionNewCLISession,
		CLICommand:    "cursor-agent",
		ReasonKey:     "t_client_reload_reason_cli_session",
		ReasonArgs:    i18n.Args{"count": len(pids), "name": "cursor-agent"},
		ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": "cursor-agent"}),
	}}
}

func detectHybridOrDesktopAgentClients(agentID string, spec AgentSpec, req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	if req.Env.Kind == envscan.KindWSL {
		return nil
	}
	// WorkBuddy 自动热加载 models.json，仅修改非 models.json 或显式切号时提示
	if agentID == "workbuddy" && req.ChangeKind == ChangeKindConfig && onlyTouchesFileName(req.WrittenPaths, "models.json") {
		return nil
	}
	matched := matchProcessRecordsByNames(procs, spec.ProcessNames)
	if len(matched) == 0 {
		return nil
	}
	isShared := isSharedExeNameAgent(agentID)
	isDeskSpec := isDesktopOrIDECategory(spec.Category)
	var deskProcs, cliProcs []ProcessRecord
	for _, pr := range matched {
		if isProcessDefinitelyConsole(pr) {
			// 已明确识别为控制台 CLI 进程时，严禁归入可终止的桌面重启列表，避免桌面版重启误杀同名交互式 CLI 会话
			if !isDeskSpec {
				cliProcs = append(cliProcs, pr)
			}
			continue
		}
		if isShared && !isConfirmedDesktopProcess(pr) {
			if !isDeskSpec {
				cliProcs = append(cliProcs, pr)
			}
			continue
		}
		if isProcessGUI(pr) {
			deskProcs = append(deskProcs, pr)
			continue
		}
		if spec.ReloadKind == ReloadAppRestart || spec.Category == "Desktop" {
			deskProcs = append(deskProcs, pr)
		} else {
			cliProcs = append(cliProcs, pr)
		}
	}
	var out []AffectedRunningClient
	if len(deskProcs) > 0 {
		launchPath, pfn := pickDesktopLaunchInfo(deskProcs, spec.ProcessNames)
		started, pids, startMap, ftMap := summarizeProcessGroup(deskProcs)
		out = append(out, AffectedRunningClient{
			ID:                agentID + "_desktop",
			AgentID:           agentID,
			Kind:              ClientKindDesktopApp,
			DisplayName:       spec.Name,
			ProcessName:       primaryProcessName(deskProcs, spec.Name),
			PIDs:              pids,
			PIDStartTimes:     startMap,
			PIDFiletimes:      ftMap,
			StartedAt:         started,
			Stale:             anyProcessStale(deskProcs, changedAt),
			Required:          true,
			ActionMode:        ActionRestartApp,
			CanRestartApp:     launchPath != "" || pfn != "",
			CanKillOnly:       true,
			LaunchPath:        launchPath,
			PackageFamilyName: pfn,
			ReasonKey:         "t_client_reload_reason_desktop_generic",
			ReasonArgs:        i18n.Args{"name": spec.Name},
			ReasonText:        i18n.Tf("t_client_reload_reason_desktop_generic", i18n.Args{"name": spec.Name}),
			GuideHintKey:      "t_client_reload_guide_electron_quit",
			GuideHintText:     i18n.T("t_client_reload_guide_electron_quit"),
		})
	}
	if len(cliProcs) > 0 {
		started, pids, startMap, ftMap := summarizeProcessGroup(cliProcs)
		out = append(out, AffectedRunningClient{
			ID:            agentID + "_cli",
			AgentID:       agentID,
			Kind:          ClientKindCLISession,
			DisplayName:   spec.Name + " CLI",
			ProcessName:   primaryProcessName(cliProcs, spec.CLICommand),
			PIDs:          pids,
			PIDStartTimes: startMap,
			PIDFiletimes:  ftMap,
			StartedAt:     started,
			Stale:         anyProcessStale(cliProcs, changedAt),
			Required:      false,
			ActionMode:    ActionNewCLISession,
			CLICommand:    spec.CLICommand,
			ReasonKey:     "t_client_reload_reason_cli_session",
			ReasonArgs:    i18n.Args{"count": len(pids), "name": spec.Name},
			ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": spec.Name}),
		})
	}
	return out
}

func detectExtensionHostAffectedClients(
	agentID string,
	spec AgentSpec,
	req ClientReloadRequest,
	changedAt time.Time,
	procs []ProcessRecord,
	probeEnv ClientReloadEnv,
) []AffectedRunningClient {
	// WSL 环境下不匹配 Windows 侧 IDE 宿主扩展
	// MCP 配置文件对 Cline / Roo / Kilo / VS Code Copilot / Continue 均支持自动热监听，
	// 但修改供应商/认证配置（providers.json / globalState.json / cody_settings.json / config.yaml / 切号）时往往需要重载编辑器窗口。
	if req.ChangeKind == ChangeKindMCP {
		return nil
	}
	// 若仅修改了 mcp 文件，不弹窗打扰
	if len(req.WrittenPaths) > 0 && allPathsContainAny(req.WrittenPaths, "mcp_settings.json", "cline_mcp_settings.json", "/mcp.json", `\mcp.json`) {
		return nil
	}

	extPrefixByAgent := map[string]string{
		"cline":          "saoudrizwan.claude-dev-",
		"roo":            "rooveterinaryinc.roo-cline-",
		"kilocode":       "kilocode.kilo-code-",
		"vscode_copilot": "github.copilot-chat-",
		"continue":       "continue.continue-",
		"cody":           "sourcegraph.cody-ai-",
		"amazon_q":       "amazonwebservices.amazon-q-vscode-",
		"amp_ext":        "sourcegraph.amp-",
		"augment":        "augment.vscode-augment-",
		"comate":         "baidu.comate-",
		"twinny":         "rjmacarthy.twinny-",
	}
	extPrefix := extPrefixByAgent[agentID]
	targetHostID := inferIDEHostFromPaths(req.WrittenPaths)

	var out []AffectedRunningClient
	for _, hostDef := range knownIDEHosts {
		if targetHostID != "" && hostDef.ID != targetHostID {
			continue
		}
		hostProcs := findRunningIDEHostProcesses(procs, hostDef)
		if len(hostProcs) == 0 {
			continue
		}
		if targetHostID == "" && extPrefix != "" && probeEnv.DetectIDEExtension != nil {
			if !probeEnv.DetectIDEExtension(req.Env, hostDef.ID, extPrefix) {
				continue
			}
		}
		started, pids, startMap, ftMap := summarizeProcessGroup(hostProcs)
		launchPath, pfn := pickDesktopLaunchInfo(hostProcs, hostDef.ExeNames)
		out = append(out, AffectedRunningClient{
			ID:                agentID + "_host_" + hostDef.ID,
			AgentID:           agentID,
			Kind:              ClientKindIDEHost,
			DisplayName:       hostDef.Name + " · " + spec.Name,
			ProcessName:       primaryProcessName(hostProcs, hostDef.ExeNames[0]),
			HostIDEName:       hostDef.Name,
			PIDs:              pids,
			PIDStartTimes:     startMap,
			PIDFiletimes:      ftMap,
			StartedAt:         started,
			Stale:             isIDEWindowReloadStale(hostProcs, changedAt),
			Required:          true,
			ActionMode:        ActionReloadIDEGuide,
			CanRestartApp:     launchPath != "" || pfn != "",
			LaunchPath:        launchPath,
			PackageFamilyName: pfn,
			ReasonKey:         "t_client_reload_reason_ide_ext_generic",
			ReasonArgs:        i18n.Args{"ide": hostDef.Name, "name": spec.Name},
			ReasonText:        i18n.Tf("t_client_reload_reason_ide_ext_generic", i18n.Args{"ide": hostDef.Name, "name": spec.Name}),
			GuideHintKey:      "t_client_reload_guide_vscode_reload",
			GuideHintArgs:     i18n.Args{"ide": hostDef.Name},
			GuideHintText:     i18n.Tf("t_client_reload_guide_vscode_reload", i18n.Args{"ide": hostDef.Name}),
		})
	}
	return out
}

func detectGenericAgentClients(spec AgentSpec, req ClientReloadRequest, changedAt time.Time, procs []ProcessRecord) []AffectedRunningClient {
	if req.Env.Kind == envscan.KindWSL || len(spec.ProcessNames) == 0 {
		return nil
	}
	matched := matchProcessRecordsByNames(procs, spec.ProcessNames)
	if len(matched) == 0 {
		return nil
	}
	if spec.ReloadKind == ReloadAppRestart {
		isShared := isSharedExeNameAgent(spec.ID)
		deskMatched := make([]ProcessRecord, 0, len(matched))
		for _, pr := range matched {
			if isProcessDefinitelyConsole(pr) {
				continue
			}
			if isShared && !isConfirmedDesktopProcess(pr) {
				continue
			}
			deskMatched = append(deskMatched, pr)
		}
		if len(deskMatched) == 0 {
			return nil
		}
		launchPath, pfn := pickDesktopLaunchInfo(deskMatched, spec.ProcessNames)
		started, pids, startMap, ftMap := summarizeProcessGroup(deskMatched)
		return []AffectedRunningClient{{
			ID:                spec.ID + "_app",
			AgentID:           spec.ID,
			Kind:              ClientKindDesktopApp,
			DisplayName:       spec.Name,
			ProcessName:       primaryProcessName(deskMatched, spec.Name),
			PIDs:              pids,
			PIDStartTimes:     startMap,
			PIDFiletimes:      ftMap,
			StartedAt:         started,
			Stale:             anyProcessStale(deskMatched, changedAt),
			Required:          true,
			ActionMode:        ActionRestartApp,
			CanRestartApp:     launchPath != "" || pfn != "",
			CanKillOnly:       true,
			LaunchPath:        launchPath,
			PackageFamilyName: pfn,
			ReasonKey:         "t_client_reload_reason_desktop_generic",
			ReasonArgs:        i18n.Args{"name": spec.Name},
			ReasonText:        i18n.Tf("t_client_reload_reason_desktop_generic", i18n.Args{"name": spec.Name}),
			GuideHintKey:      "t_client_reload_guide_electron_quit",
			GuideHintText:     i18n.T("t_client_reload_guide_electron_quit"),
		}}
	}
	if spec.ReloadKind == ReloadCLIRestart {
		started, pids, startMap, ftMap := summarizeProcessGroup(matched)
		guideKey := ""
		guide := ""
		if spec.ID == "pi" {
			guideKey = "t_client_reload_guide_pi_reload"
			guide = i18n.T("t_client_reload_guide_pi_reload")
		}
		return []AffectedRunningClient{{
			ID:            spec.ID + "_cli",
			AgentID:       spec.ID,
			Kind:          ClientKindCLISession,
			DisplayName:   spec.Name,
			ProcessName:   primaryProcessName(matched, spec.CLICommand),
			PIDs:          pids,
			PIDStartTimes: startMap,
			PIDFiletimes:  ftMap,
			StartedAt:     started,
			Stale:         anyProcessStale(matched, changedAt),
			Required:      false,
			ActionMode:    ActionNewCLISession,
			CLICommand:    spec.CLICommand,
			ReasonKey:     "t_client_reload_reason_cli_session",
			ReasonArgs:    i18n.Args{"count": len(pids), "name": spec.Name},
			ReasonText:    i18n.Tf("t_client_reload_reason_cli_session", i18n.Args{"count": len(pids), "name": spec.Name}),
			GuideHintKey:  guideKey,
			GuideHintText: guide,
		}}
	}
	return nil
}

// --- 进程精准归类辅助函数 ---

func isCodexBinaryName(name string) bool {
	n := normalizeProcessName(name)
	return n == "codex.exe" || n == "codex"
}

func isClaudeBinaryName(name string) bool {
	n := normalizeProcessName(name)
	return n == "claude.exe" || n == "claude"
}

// sharedExeNameAgents 标识桌面 GUI 与 CLI 共用同名可执行文件（仅大小写或路径不同）的 Agent 集合，
// 进程匹配与桌面重启判定时必须校验 PE Subsystem / 路径以严格隔离桌面进程与终端进程。
var sharedExeNameAgents = map[string]bool{
	"claude":           true,
	"claude_desktop":   true,
	"codex":            true,
	"codex_desktop":    true,
	"opencode":         true,
	"opencode_desktop": true,
	"goose":            true,
	"goose_desktop":    true,
	"zcode":            true,
	"zcode_cli":        true,
	"openclaw":         true,
	"openclaw_desktop": true,
	"mimo_code":        true,
	"mimo_desktop":     true,
	"zeroclaw":         true,
	"zeroclaw_desktop": true,
}

func isSharedExeNameAgent(agentID string) bool {
	return sharedExeNameAgents[strings.ToLower(strings.TrimSpace(agentID))]
}

func isCLIInstallPath(exePath string) bool {
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(exePath), `\`, "/"))
	if low == "" {
		return false
	}
	return strings.Contains(low, "/.local/bin/") ||
		strings.Contains(low, "/node_modules/") ||
		strings.Contains(low, "/npm/") ||
		strings.Contains(low, "/cargo/bin/") ||
		strings.Contains(low, "/scoop/shims/") ||
		strings.Contains(low, "/kiro-cli/") ||
		strings.Contains(low, "/cursor-agent/") ||
		strings.Contains(low, "/.gemini/antigravity-cli/") ||
		strings.Contains(low, "/.opencode/bin/") ||
		strings.Contains(low, "/.grok/bin/")
}

func isProcessDefinitelyConsole(pr ProcessRecord) bool {
	if pr.GUIKnown && !pr.IsGUI {
		return true
	}
	return isCLIInstallPath(pr.ExePath)
}

func isConfirmedDesktopProcess(pr ProcessRecord) bool {
	return pr.GUIKnown && pr.IsGUI && !isCLIInstallPath(pr.ExePath)
}

func isCursorCLIExePath(exePath string) bool {
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(exePath), `\`, "/"))
	if low == "" || !strings.Contains(low, "/cursor-agent/") {
		return false
	}
	base := strings.ToLower(filepath.Base(low))
	return base == "node.exe" || base == "node" || base == "cursor-agent.exe" || base == "cursor-agent" || base == "agent.exe" || base == "agent"
}

func isCursorCLIProcessRecord(pr ProcessRecord) bool {
	name := normalizeProcessName(pr.Name)
	if name == "cursor-agent.exe" || name == "cursor-agent" {
		return true
	}
	if name == "node.exe" || name == "node" {
		if isCursorCLIExePath(pr.ExePath) {
			return true
		}
		lowCmd := strings.ToLower(strings.ReplaceAll(pr.CmdLine, `\`, "/"))
		if strings.Contains(lowCmd, "/cursor-agent/") {
			return true
		}
	}
	return false
}

func isProcessGUI(pr ProcessRecord) bool {
	if pr.GUIKnown {
		return pr.IsGUI
	}
	if isCLIInstallPath(pr.ExePath) {
		return false
	}
	low := strings.ToLower(strings.ReplaceAll(pr.ExePath, `\`, "/"))
	return strings.Contains(low, "/windowsapps/") || strings.Contains(low, "anthropicclaude") || strings.Contains(low, "/programs/")
}

func isChatGPTDesktopMainProcess(pr ProcessRecord) bool {
	name := normalizeProcessName(pr.Name)
	if name == "chatgpt.exe" || name == "chatgpt" {
		return (pr.GUIKnown && pr.IsGUI) || strings.HasPrefix(strings.ToLower(pr.PackageFamilyName), "openai.codex_")
	}
	return isCodexBinaryName(name) && pr.GUIKnown && pr.IsGUI
}

func isCodexChildOfDesktop(pr ProcessRecord, desktopPIDSet map[int]bool, byPID map[int]ProcessRecord) bool {
	name := normalizeProcessName(pr.Name)
	if isCodexBinaryName(name) {
		args := reloadProcessArguments(pr)
		if codexReloadSubcommand(args) != "app-server" || reloadHasArgument(args, "--managed-daemon") {
			return false
		}
	} else if name != "codex-code-mode-host.exe" && name != "codex-command-runner.exe" {
		return false
	}
	// 包身份与安装路径不证明归属；只跟随真实桌面父链，且不能穿过终端 Shell。
	current := pr
	for depth := 0; depth < 12; depth++ {
		parent, ok := byPID[current.ParentPID]
		if !ok || parent.PID == current.PID {
			return false
		}
		if !pr.StartedAt.IsZero() && !parent.StartedAt.IsZero() && parent.StartedAt.After(pr.StartedAt) {
			return false
		}
		if desktopPIDSet[parent.PID] {
			return true
		}
		if interactiveShellProcessNames[normalizeProcessName(parent.Name)] {
			return false
		}
		current = parent
	}
	return false
}

func matchCodexExtensionWorker(pr ProcessRecord, byPID map[int]ProcessRecord) (string, bool) {
	if !pr.StdoutPipe {
		return "", false
	}
	if hasInteractiveShellAncestor(pr.PID, byPID) {
		return "", false
	}
	args := reloadProcessArguments(pr)
	if codexReloadSubcommand(args) != "app-server" || reloadHasArgument(args, "--managed-daemon") {
		return "", false
	}
	lowPath := strings.ToLower(strings.ReplaceAll(pr.ExePath, `\`, "/"))
	if strings.Contains(lowPath, "/.codex/plugins/") {
		return "", false
	}
	host := findAncestorIDEHost(pr.PID, byPID)
	return host, host != ""
}

func matchClaudeExtensionWorker(pr ProcessRecord, byPID map[int]ProcessRecord) (string, bool) {
	if !pr.StdoutPipe {
		return "", false
	}
	// 路径不能证明进程用途；同时要求 SDK 参数与明确 IDE 祖先，保护直接启动的终端会话。
	if hasInteractiveShellAncestor(pr.PID, byPID) {
		return "", false
	}
	args := reloadProcessArguments(pr)
	if !reloadHasOptionValue(args, "--output-format", "stream-json") && !reloadHasOptionValue(args, "--input-format", "stream-json") && !(pr.IsWSL && pr.ExtensionOrigin == "claude-vscode") {
		return "", false
	}
	host := findAncestorIDEHost(pr.PID, byPID)
	return host, host != ""
}

var interactiveShellProcessNames = map[string]bool{
	"pwsh.exe":        true,
	"pwsh":            true,
	"powershell.exe":  true,
	"cmd.exe":         true,
	"bash.exe":        true,
	"bash":            true,
	"sh.exe":          true,
	"sh":              true,
	"zsh":             true,
	"fish":            true,
	"git-bash.exe":    true,
	"mintty.exe":      true,
	"wt.exe":          true,
	"openconsole.exe": true,
	"conhost.exe":     true,
	"wsl.exe":         true,
	"alacritty.exe":   true,
	"wezterm-gui.exe": true,
}

func hasInteractiveShellAncestor(pid int, byPID map[int]ProcessRecord) bool {
	cur := pid
	for depth := 0; depth < 12; depth++ {
		rec, ok := byPID[cur]
		if !ok || rec.ParentPID <= 0 || rec.ParentPID == cur {
			return false
		}
		parent, pok := byPID[rec.ParentPID]
		if !pok {
			return false
		}
		if interactiveShellProcessNames[normalizeProcessName(parent.Name)] {
			return true
		}
		for _, ide := range knownIDEHosts {
			for _, name := range ide.ExeNames {
				if normalizeProcessName(parent.Name) == normalizeProcessName(name) {
					return false
				}
			}
		}
		if isRemoteIDEHostProcess(parent) {
			return false
		}
		cur = parent.PID
	}
	return false
}

func isClaudeDesktopProcess(pr ProcessRecord) bool {
	name := normalizeProcessName(pr.Name)
	if name == "claude-desktop" {
		return true
	}
	if name != "claude.exe" && name != "claude" {
		return false
	}
	if !isConfirmedDesktopProcess(pr) {
		return false
	}
	pfn := strings.ToLower(strings.TrimSpace(pr.PackageFamilyName))
	if strings.HasPrefix(pfn, "claude_") {
		return true
	}
	lowPath := strings.ToLower(strings.ReplaceAll(pr.ExePath, `\`, "/"))
	if strings.Contains(lowPath, "anthropic.claude-code") || strings.Contains(lowPath, "/extensions/") {
		return false
	}
	if strings.Contains(lowPath, "anthropicclaude") || strings.Contains(lowPath, "claude-desktop") || strings.Contains(lowPath, "/windowsapps/") {
		return true
	}
	return pr.GUIKnown && pr.IsGUI
}

func hasAncestorInSet(pid int, targetSet map[int]bool, byPID map[int]ProcessRecord) bool {
	cur := pid
	for depth := 0; depth < 12; depth++ {
		rec, ok := byPID[cur]
		if !ok || rec.ParentPID <= 0 || rec.ParentPID == cur {
			return false
		}
		if targetSet[rec.ParentPID] {
			return true
		}
		cur = rec.ParentPID
	}
	return false
}

func findAncestorIDEHost(pid int, byPID map[int]ProcessRecord) string {
	original := byPID[pid]
	cur := pid
	for depth := 0; depth < 12; depth++ {
		rec, ok := byPID[cur]
		if !ok || rec.ParentPID <= 0 || rec.ParentPID == cur {
			return ""
		}
		parent, pok := byPID[rec.ParentPID]
		if !pok {
			return ""
		}
		if !original.StartedAt.IsZero() && !parent.StartedAt.IsZero() && parent.StartedAt.After(original.StartedAt) {
			return ""
		}
		if remoteID := remoteIDEHostID(parent); remoteID != "" {
			return remoteID
		}
		for _, hostDef := range knownIDEHosts {
			for _, exe := range hostDef.ExeNames {
				if normalizeProcessName(parent.Name) == normalizeProcessName(exe) {
					return hostDef.ID
				}
			}
		}
		cur = parent.PID
	}
	return ""
}

func findRunningIDEHostProcesses(procs []ProcessRecord, hostDef ideHostDef) []ProcessRecord {
	var out []ProcessRecord
	for _, pr := range procs {
		if remoteIDEHostID(pr) == hostDef.ID {
			out = append(out, pr)
			continue
		}
		for _, exe := range hostDef.ExeNames {
			if normalizeProcessName(pr.Name) == normalizeProcessName(exe) {
				out = append(out, pr)
				break
			}
		}
	}
	return out
}

func inferIDEHostFromPaths(paths []string) string {
	for _, p := range paths {
		if id := inferIDEHostFromPathString(strings.ToLower(strings.ReplaceAll(p, `\`, "/"))); id != "" {
			return id
		}
	}
	return ""
}

func inferIDEHostFromPathString(lowSlash string) string {
	switch {
	case strings.Contains(lowSlash, "/.vscode-insiders/"), strings.Contains(lowSlash, "/code - insiders/"):
		return "vscode_insiders"
	case strings.Contains(lowSlash, "/.cursor/"), strings.Contains(lowSlash, "/cursor/"):
		return "cursor"
	case strings.Contains(lowSlash, "/.windsurf/"), strings.Contains(lowSlash, "/windsurf/"):
		return "windsurf"
	case strings.Contains(lowSlash, "/.kiro/"), strings.Contains(lowSlash, "/kiro/"):
		return "kiro"
	case strings.Contains(lowSlash, "/.antigravity/"), strings.Contains(lowSlash, "/antigravity/"):
		return "antigravity"
	case strings.Contains(lowSlash, "/.vscode/"), strings.Contains(lowSlash, "/code/user/"):
		return "vscode"
	default:
		return ""
	}
}

func matchProcessRecordsByNames(procs []ProcessRecord, names []string) []ProcessRecord {
	if len(procs) == 0 || len(names) == 0 {
		return nil
	}
	want := make(map[string]bool, len(names)*2)
	for _, n := range names {
		norm := normalizeProcessName(n)
		if norm == "" {
			continue
		}
		want[norm] = true
		want[strings.TrimSuffix(norm, ".exe")] = true
	}
	var out []ProcessRecord
	for _, pr := range procs {
		norm := normalizeProcessName(pr.Name)
		if want[norm] || want[strings.TrimSuffix(norm, ".exe")] {
			out = append(out, pr)
		}
	}
	return out
}

func pickDesktopLaunchInfo(procs []ProcessRecord, preferredNames []string) (launchPath string, pfn string) {
	want := make(map[string]bool, len(preferredNames))
	for _, n := range preferredNames {
		want[normalizeProcessName(n)] = true
	}
	for _, pr := range procs {
		if pfn == "" && strings.TrimSpace(pr.PackageFamilyName) != "" {
			pfn = strings.TrimSpace(pr.PackageFamilyName)
		}
		if want[normalizeProcessName(pr.Name)] && strings.TrimSpace(pr.ExePath) != "" {
			if launchPath == "" {
				launchPath = pr.ExePath
			}
		}
	}
	if launchPath == "" {
		for _, pr := range procs {
			if strings.TrimSpace(pr.ExePath) != "" {
				launchPath = pr.ExePath
				break
			}
		}
	}
	return launchPath, pfn
}

func summarizeProcessGroup(procs []ProcessRecord) (earliest time.Time, pids []int, startMap map[int]time.Time, ftMap map[int]uint64) {
	startMap = make(map[int]time.Time, len(procs))
	ftMap = make(map[int]uint64, len(procs))
	seen := make(map[int]bool, len(procs))
	for _, pr := range procs {
		if pr.PID > 0 && !seen[pr.PID] {
			seen[pr.PID] = true
			pids = append(pids, pr.PID)
			if !pr.StartedAt.IsZero() {
				startMap[pr.PID] = pr.StartedAt
				if earliest.IsZero() || pr.StartedAt.Before(earliest) {
					earliest = pr.StartedAt
				}
			}
			if pr.CreationFiletime != 0 {
				ftMap[pr.PID] = pr.CreationFiletime
			}
		}
	}
	sort.Ints(pids)
	return earliest, pids, startMap, ftMap
}

func anyProcessStale(procs []ProcessRecord, changedAt time.Time) bool {
	for _, pr := range procs {
		if isProcessStale(pr.StartedAt, changedAt) {
			return true
		}
	}
	return false
}

// 只有全部可识别窗口或扩展宿主均在变更后启动才自动确认；其他新子进程不构成重载证据。
func isIDEWindowReloadStale(hostProcs []ProcessRecord, changedAt time.Time) bool {
	if !anyProcessStale(hostProcs, changedAt) {
		return false
	}
	if changedAt.IsZero() {
		return true
	}
	pidSet := make(map[int]bool, len(hostProcs))
	for _, process := range hostProcs {
		pidSet[process.PID] = true
	}
	sawWindow := false
	for _, process := range hostProcs {
		command := strings.ToLower(process.CmdLine)
		window := strings.Contains(command, "--type=renderer") || strings.Contains(command, "extensionhost")
		if window {
			sawWindow = true
			if isProcessStale(process.StartedAt, changedAt) {
				return true
			}
		} else if pidSet[process.ParentPID] && isProcessStale(process.StartedAt, changedAt) {
			// Node utility 可能承载 extensionHost；未确认职责的旧进程不能被新窗口掩盖。
			knownHelper := strings.Contains(command, "--type=gpu-process") || strings.Contains(command, "--type=crashpad-handler") ||
				(strings.Contains(command, "--type=utility") && strings.Contains(command, "--utility-sub-type=") && !strings.Contains(command, "node.mojom.nodeservice"))
			if !knownHelper {
				return true
			}
		}
	}
	return !sawWindow
}

func primaryProcessName(procs []ProcessRecord, fallback string) string {
	for _, pr := range procs {
		if strings.TrimSpace(pr.ExePath) != "" {
			return filepath.Base(pr.ExePath)
		}
		if strings.TrimSpace(pr.Name) != "" {
			return pr.Name
		}
	}
	return fallback
}

func onlyTouchesFileName(paths []string, fileName string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if !strings.EqualFold(filepath.Base(strings.TrimSpace(p)), fileName) {
			return false
		}
	}
	return true
}

func allPathsContainAny(paths []string, tokens ...string) bool {
	for _, p := range paths {
		low := strings.ToLower(strings.TrimSpace(p))
		matched := false
		for _, tok := range tokens {
			if strings.Contains(low, strings.ToLower(tok)) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func mergeUniqueInts(a, b []int) []int {
	seen := make(map[int]bool, len(a)+len(b))
	out := make([]int, 0, len(a)+len(b))
	for _, v := range a {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, v := range b {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

func sortAffectedClients(clients []AffectedRunningClient) {
	priority := func(k AffectedClientKind) int {
		switch k {
		case ClientKindDesktopApp:
			return 0
		case ClientKindDaemon:
			return 1
		case ClientKindIDEExtension:
			return 2
		case ClientKindIDEHost:
			return 3
		default:
			return 4
		}
	}
	sort.SliceStable(clients, func(i, j int) bool {
		if clients[i].Required != clients[j].Required {
			return clients[i].Required
		}
		pi, pj := priority(clients[i].Kind), priority(clients[j].Kind)
		if pi != pj {
			return pi < pj
		}
		return clients[i].DisplayName < clients[j].DisplayName
	})
}

// parseWindowsFiletimeToTime 将 Windows 100ns FILETIME 整数转换为 UTC time.Time。
func parseWindowsFiletimeToTime(ft uint64) time.Time {
	const epochDiff100ns uint64 = 116444736000000000
	if ft <= epochDiff100ns {
		return time.Time{}
	}
	ns100 := ft - epochDiff100ns
	sec := int64(ns100 / 10_000_000)
	nsec := int64((ns100 % 10_000_000) * 100)
	return time.Unix(sec, nsec).UTC()
}

const codexHomeConflictMessage = "multiple Codex homes changed; restart each manually"

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func psSingleQuote(s string) string {
	// PowerShell 也将弯引号视作字符串分隔符。
	return "'" + strings.NewReplacer("'", "''", "‘", "'+[char]8216+'", "’", "'+[char]8217+'", "‚", "'+[char]8218+'", "‛", "'+[char]8219+'").Replace(s) + "'"
}

func toWSLUnixCodexHome(env envscan.Environment, daemonHomeDir string) string {
	raw := strings.TrimSpace(daemonHomeDir)
	if raw != "" {
		if _, u, ok := envscan.ToWSLUnixPath(raw); ok && strings.HasPrefix(u, "/") {
			return strings.TrimRight(u, "/")
		}
		if strings.HasPrefix(raw, "/") && !strings.ContainsAny(raw, "\r\n\x00") {
			return strings.TrimRight(raw, "/")
		}
	}
	if _, u, ok := envscan.ToWSLUnixPath(env.HomeDir); ok && strings.HasPrefix(u, "/") {
		return strings.TrimRight(u, "/") + "/.codex"
	}
	return ""
}

// 固定目标目录，避免终端自己的 CODEX_HOME 影响目标或被永久改写。
func formatCodexDaemonManualCommand(env envscan.Environment, daemonHomeDir string, isWSLDaemon bool) string {
	const baseCmd = "codex app-server daemon restart"
	if isWSLDaemon || env.Kind == envscan.KindWSL {
		if target := toWSLUnixCodexHome(env, daemonHomeDir); target != "" {
			return "CODEX_HOME=" + posixSingleQuote(target) + " " + baseCmd
		}
		return ""
	}
	if daemonHomeDir == "" {
		return baseCmd
	}
	if env.Kind != envscan.KindWindows {
		return "CODEX_HOME=" + posixSingleQuote(daemonHomeDir) + " " + baseCmd
	}
	return "& { $old = $env:CODEX_HOME; try { $env:CODEX_HOME = " + psSingleQuote(filepath.Clean(daemonHomeDir)) + "; " + baseCmd + " } finally { $env:CODEX_HOME = $old } }"
}
