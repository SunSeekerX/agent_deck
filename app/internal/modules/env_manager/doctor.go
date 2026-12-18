package envmgr

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// PSPolicySnapshotKind 标识写入全局变更审计与回滚引擎的 PowerShell 执行策略快照类型
const PSPolicySnapshotKind = "win_ps_policy_snapshot"

// PSPolicySnapshotPayload 记录修复 PowerShell 执行策略前的注册表与 pwsh 配置快照，供一键回退
type PSPolicySnapshotPayload struct {
	Timestamp             time.Time `json:"timestamp"`
	Summary               string    `json:"summary"`
	RegKeyPath            string    `json:"regKeyPath"`
	RegExisted            bool      `json:"regExisted"`
	RegPrevValue          string    `json:"regPrevValue,omitempty"`
	PwshConfigPath        string    `json:"pwshConfigPath,omitempty"`
	PwshConfigExisted     bool      `json:"pwshConfigExisted,omitempty"`
	PwshConfigPrevContent string    `json:"pwshConfigPrevContent,omitempty"`
	NewPolicy             string    `json:"newPolicy"`
}

// PSExecutionPolicySources 收集各层 PowerShell 执行策略来源，供纯函数按官方优先级裁定有效策略
type PSExecutionPolicySources struct {
	MachinePolicy     string
	UserPolicy        string
	ProcessPolicy     string
	CurrentUser       string
	LocalMachine      string
	PwshInstalled     bool
	PwshMachinePolicy string
	PwshUserPolicy    string
	PwshCurrentUser   string
	PwshLocalMachine  string
}

// PSExecutionPolicyState 描述 Windows PowerShell 5.1 与 PowerShell 7 的有效执行策略及阻断来源
type PSExecutionPolicyState struct {
	EffectivePolicy string `json:"effectivePolicy"`
	EffectiveScope  string `json:"effectiveScope"`
	WinPSPolicy     string `json:"winPsPolicy,omitempty"`
	WinPSScope      string `json:"winPsScope,omitempty"`
	PwshInstalled   bool   `json:"pwshInstalled,omitempty"`
	PwshPolicy      string `json:"pwshPolicy,omitempty"`
	PwshScope       string `json:"pwshScope,omitempty"`
	LockedByGPO     bool   `json:"lockedByGpo,omitempty"`
	LockedByProcess bool   `json:"lockedByProcess,omitempty"`
	BlocksScripts   bool   `json:"blocksScripts,omitempty"`
}

// DoctorSeverity 表示环境体检单项的健康级别
type DoctorSeverity string

const (
	DoctorOK    DoctorSeverity = "ok"
	DoctorWarn  DoctorSeverity = "warn"
	DoctorError DoctorSeverity = "error"
)

// DoctorFixKind 表示单项体检可触发的标准化修复动作
type DoctorFixKind string

const (
	FixNone              DoctorFixKind = ""
	FixPSExecutionPolicy DoctorFixKind = "ps_exec_policy"
	FixCleanEnvConflicts DoctorFixKind = "clean_env_conflicts"
	FixSetGitBashPath    DoctorFixKind = "set_git_bash_path"
	FixAppendUserPath    DoctorFixKind = "append_path"
	FixSwitchNpmMirror   DoctorFixKind = "switch_npm_mirror"
	FixRunCommand        DoctorFixKind = "run_command"
)

// EnvConflictItem 描述一条可能覆盖配置文件或属于用户自定义的 AI 环境变量
type EnvConflictItem struct {
	Scope        EnvVarScope `json:"scope"`
	Name         string      `json:"name"`
	MaskedValue  string      `json:"maskedValue"`
	Targets      []string    `json:"targets,omitempty"`
	Reason       string      `json:"reason"` // override_config | dual_auth_401 | stale_proxy_key | user_preference
	IsPreference bool        `json:"isPreference,omitempty"`
	RequiresUAC  bool        `json:"requiresUac,omitempty"`
}

// DoctorCheckItem 描述新手快速引导环境体检中的单条检查项
type DoctorCheckItem struct {
	ID          string         `json:"id"`
	Severity    DoctorSeverity `json:"severity"`
	Title       string         `json:"title"`
	Detail      string         `json:"detail"`
	FixKind     DoctorFixKind  `json:"fixKind,omitempty"`
	FixLabel    string         `json:"fixLabel,omitempty"`
	FixArg      string         `json:"fixArg,omitempty"`
	RequiresUAC bool           `json:"requiresUac,omitempty"`
	SafeAutoFix bool           `json:"safeAutoFix,omitempty"`
}

// DoctorReport 汇总新手引导针对指定目标客户端的环境体检结果与推荐镜像策略
type DoctorReport struct {
	TargetID              string              `json:"targetId"`
	Env                   envscan.Environment `json:"env"`
	CheckedAt             time.Time           `json:"checkedAt"`
	PSExecutionPolicy     string              `json:"psExecutionPolicy,omitempty"`
	DirectClaudeReachable bool                `json:"directClaudeReachable"`
	NpmMirrorReachable    bool                `json:"npmMirrorReachable"`
	RecommendChinaMirror  bool                `json:"recommendChinaMirror"`
	DetectedGitBashPath   string              `json:"detectedGitBashPath,omitempty"`
	Conflicts             []EnvConflictItem   `json:"conflicts,omitempty"`
	IgnoredConflicts      []EnvConflictItem   `json:"ignoredConflicts,omitempty"`
	Checks                []DoctorCheckItem   `json:"checks"`
	ErrorCount            int                 `json:"errorCount"`
	WarnCount             int                 `json:"warnCount"`
	SafeFixCount          int                 `json:"safeFixCount"`
}

type conflictRule struct {
	targets      []string
	reason       string
	isPreference bool
}

// exactConflictAllowlist 严格采用精确白名单匹配，绝不通配误伤 ANTHROPIC_VERTEX_* / AWS_* / BEDROCK_* / CLAUDE_CODE_GIT_BASH_PATH 等变量
var exactConflictAllowlist = map[string]conflictRule{
	// Claude Code / Claude Desktop / VS Code Claude（认证与路由变量）
	"ANTHROPIC_API_KEY":              {targets: []string{"claude", "claude_desktop", "vscode_claude", "opencode", "opencode_desktop", "goose", "goose_desktop", "crush", "pi", "omp", "kimi", "claurst", "claw_code", "mimo_code", "mimo_desktop", "trae_cli", "gptme", "jcode", "ante", "openharness", "universal"}, reason: "dual_auth_401"},
	"ANTHROPIC_AUTH_TOKEN":           {targets: []string{"claude", "claude_desktop", "vscode_claude", "claurst", "claw_code", "universal"}, reason: "override_config"},
	"ANTHROPIC_BASE_URL":             {targets: []string{"claude", "claude_desktop", "vscode_claude", "opencode", "opencode_desktop", "goose", "goose_desktop", "crush", "pi", "omp", "kimi", "claurst", "claw_code", "mimo_code", "mimo_desktop", "trae_cli", "gptme", "jcode", "ante", "openharness", "universal"}, reason: "override_config"},
	"ANTHROPIC_MODEL":                {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_SMALL_FAST_MODEL":     {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_DEFAULT_SONNET_MODEL": {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_DEFAULT_OPUS_MODEL":   {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_DEFAULT_HAIKU_MODEL":  {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	// Claude Code 行为/调优偏好变量（绝不视为 401 阻塞错误，默认保留由用户自选）
	"API_TIMEOUT_MS": {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	"CLAUDE_CODE_DISABLE_1M_CONTEXT":           {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	"CLAUDE_CODE_MAX_OUTPUT_TOKENS":            {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	// Codex CLI / Codex Desktop / OpenAI-compatible CLIs
	"OPENAI_API_KEY":  {targets: []string{"codex", "codex_desktop", "every_code", "opencode", "opencode_desktop", "qwen_code", "aider", "goose", "goose_desktop", "forge", "crush", "pi", "omp", "kimi", "openhands", "openinterpreter", "cline_cli", "kilo_cli", "mimo_code", "mimo_desktop", "mistral_vibe", "trae_cli", "gptme", "nanocoder", "jcode", "codewhale", "ante", "openharness", "zeroclaw", "zeroclaw_desktop", "picoclaw", "nanobot", "letta_code", "universal"}, reason: "override_config"},
	"OPENAI_BASE_URL": {targets: []string{"codex", "codex_desktop", "every_code", "opencode", "opencode_desktop", "qwen_code", "aider", "goose", "goose_desktop", "forge", "crush", "pi", "omp", "kimi", "openhands", "openinterpreter", "cline_cli", "kilo_cli", "mimo_code", "mimo_desktop", "mistral_vibe", "trae_cli", "gptme", "nanocoder", "jcode", "codewhale", "ante", "openharness", "zeroclaw", "zeroclaw_desktop", "picoclaw", "nanobot", "letta_code", "universal"}, reason: "override_config"},
	"OPENAI_API_BASE": {targets: []string{"codex", "codex_desktop", "every_code", "aider", "universal"}, reason: "override_config"},
	"NEXUS_OAI_KEY":   {targets: []string{"codex", "codex_desktop", "universal"}, reason: "stale_proxy_key"},
	"CRS_OAI_KEY":     {targets: []string{"codex", "codex_desktop", "universal"}, reason: "stale_proxy_key"},
	// Gemini CLI / Antigravity
	"GEMINI_API_KEY":         {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "override_config"},
	"GOOGLE_API_KEY":         {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "dual_auth_401"},
	"GOOGLE_GEMINI_BASE_URL": {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "override_config"},
	"GEMINI_MODEL":           {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "override_config"},
	// Grok Build
	"XAI_API_KEY":  {targets: []string{"grokbuild"}, reason: "override_config"},
	"XAI_BASE_URL": {targets: []string{"grokbuild"}, reason: "override_config"},
}

// ScanAgentEnvConflicts 基于精确白名单扫描 Windows 用户与系统级环境变量中可能覆盖目标 Agent 配置文件的冲突项
func ScanAgentEnvConflicts(targetID string, state WinEnvState) []EnvConflictItem {
	target := strings.ToLower(strings.TrimSpace(targetID))
	var out []EnvConflictItem
	for _, v := range state.Vars {
		upper := strings.ToUpper(strings.TrimSpace(v.Name))
		rule, ok := exactConflictAllowlist[upper]
		if !ok {
			continue
		}
		if target != "" && target != "all" && !containsTarget(rule.targets, target) {
			continue
		}
		masked := v.Value
		if IsSensitiveEnvName(v.Name) || v.IsSecret {
			masked = MaskEnvValue(v.Value)
		}
		out = append(out, EnvConflictItem{
			Scope:        v.Scope,
			Name:         v.Name,
			MaskedValue:  masked,
			Targets:      append([]string(nil), rule.targets...),
			Reason:       rule.reason,
			IsPreference: rule.isPreference,
			RequiresUAC:  v.Scope == ScopeMachine && !state.IsAdmin,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsPreference != out[j].IsPreference {
			return !out[i].IsPreference
		}
		if out[i].Scope != out[j].Scope {
			return out[i].Scope == ScopeUser
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// FilterIgnoredEnvConflicts 按用户自行保留的忽略列表拆分活跃变量与已忽略变量
func FilterIgnoredEnvConflicts(items []EnvConflictItem, ignored []string) (active, ignoredItems []EnvConflictItem) {
	if len(ignored) == 0 {
		return items, nil
	}
	set := make(map[string]bool, len(ignored))
	for _, name := range ignored {
		if n := strings.ToUpper(strings.TrimSpace(name)); n != "" {
			set[n] = true
		}
	}
	for _, it := range items {
		if set[strings.ToUpper(strings.TrimSpace(it.Name))] {
			ignoredItems = append(ignoredItems, it)
		} else {
			active = append(active, it)
		}
	}
	return active, ignoredItems
}

func containsTarget(targets []string, want string) bool {
	for _, t := range targets {
		if t == want {
			return true
		}
	}
	return false
}

// CleanAgentEnvConflicts 对指定的冲突环境变量执行"快照备份 -> 删除 -> 广播刷新"（HKLM 变量按需触发单次 UAC）
func CleanAgentEnvConflicts(items []EnvConflictItem, snapDir string) (EnvMutationResult, error) {
	if len(items) == 0 {
		return EnvMutationResult{Changed: false}, nil
	}
	changes := make([]EnvVarChange, 0, len(items))
	names := make([]string, 0, len(items))
	for _, it := range items {
		changes = append(changes, EnvVarChange{
			Scope:  it.Scope,
			Name:   it.Name,
			Delete: true,
		})
		names = append(names, it.Name)
	}
	summary := "Quickstart clean conflicting env: " + strings.Join(names, ", ")
	return ApplyEnvBatchWithBackup(changes, summary, snapDir)
}

// RunQuickstartDoctor 执行新手快速引导的乱环境专项体检（PowerShell 执行策略、遗留环境变量冲突、Git/Git Bash、Node 版本与遮蔽、PATH 卫生、安装镜像可达性）
func RunQuickstartDoctor(ctx context.Context, targetID string, env envscan.Environment, report *EnvReport, probeNetwork bool) DoctorReport {
	return RunQuickstartDoctorWithOptions(ctx, targetID, env, report, probeNetwork, nil)
}

// RunQuickstartDoctorWithOptions 执行环境体检并尊重用户自定义的永久忽略环境变量列表
func RunQuickstartDoctorWithOptions(ctx context.Context, targetID string, env envscan.Environment, report *EnvReport, probeNetwork bool, ignoredEnvVars []string) DoctorReport {
	if ctx == nil {
		ctx = context.Background()
	}
	target := strings.ToLower(strings.TrimSpace(targetID))
	if target == "" {
		target = "claude"
	}
	isWindows := env.Kind == envscan.KindWindows || (env.Kind == "" && runtime.GOOS == "windows")

	dr := DoctorReport{
		TargetID:  target,
		Env:       env,
		CheckedAt: time.Now(),
	}

	var winEnv WinEnvState
	if report != nil {
		winEnv = report.WinEnv
	} else if isWindows {
		winEnv = ReadWinEnvState()
	}

	// 1. PowerShell ExecutionPolicy（Windows 专属：按 Microsoft 官方优先级 MachinePolicy -> UserPolicy -> Process -> CurrentUser -> LocalMachine 检测，并同时覆盖 pwsh 7）
	if isWindows {
		psState := InspectPowerShellExecutionPolicy(ctx)
		if psState.EffectivePolicy != "" {
			dr.PSExecutionPolicy = psState.EffectivePolicy
			if psState.BlocksScripts {
				switch {
				case psState.LockedByGPO:
					dr.Checks = append(dr.Checks, DoctorCheckItem{
						ID:          "ps_policy",
						Severity:    DoctorError,
						Title:       i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
						Detail:      i18n.Tf("t_doctor_ps_policy_gpo_locked", i18n.Args{"policy": psState.EffectivePolicy, "scope": psState.EffectiveScope}),
						FixKind:     FixNone,
						SafeAutoFix: false,
					})
				case psState.LockedByProcess:
					dr.Checks = append(dr.Checks, DoctorCheckItem{
						ID:          "ps_policy",
						Severity:    DoctorError,
						Title:       i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
						Detail:      i18n.Tf("t_doctor_ps_policy_process_locked", i18n.Args{"policy": psState.EffectivePolicy}),
						FixKind:     FixNone,
						SafeAutoFix: false,
					})
				default:
					dr.Checks = append(dr.Checks, DoctorCheckItem{
						ID:          "ps_policy",
						Severity:    DoctorError,
						Title:       i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
						Detail:      i18n.Tf("t_doctor_ps_policy_restricted", i18n.Args{"policy": psState.EffectivePolicy}),
						FixKind:     FixPSExecutionPolicy,
						FixLabel:    i18n.Lookup("t_doctor_fix_ps_policy_btn", "Set RemoteSigned"),
						SafeAutoFix: true,
					})
				}
			} else {
				dr.Checks = append(dr.Checks, DoctorCheckItem{
					ID:       "ps_policy",
					Severity: DoctorOK,
					Title:    i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
					Detail:   i18n.Tf("t_doctor_ps_policy_ok", i18n.Args{"policy": psState.EffectivePolicy}),
				})
			}
		}
	}

	// 2. 遗留冲突环境变量扫描（严格精确白名单 + 区分认证冲突与用户偏好变量 + 尊重永久忽略列表）
	if isWindows {
		rawConflicts := ScanAgentEnvConflicts(target, winEnv)
		conflicts, ignoredItems := FilterIgnoredEnvConflicts(rawConflicts, ignoredEnvVars)
		dr.Conflicts = conflicts
		dr.IgnoredConflicts = ignoredItems
		if len(conflicts) > 0 {
			var blockNames, prefNames []string
			anyBlockUAC := false
			anyBlockUser := false
			for _, c := range conflicts {
				if c.IsPreference {
					prefNames = append(prefNames, c.Name)
					continue
				}
				blockNames = append(blockNames, c.Name)
				if c.RequiresUAC {
					anyBlockUAC = true
				}
				if c.Scope == ScopeUser {
					anyBlockUser = true
				}
			}
			if len(blockNames) > 0 {
				dr.Checks = append(dr.Checks, DoctorCheckItem{
					ID:          "env_conflicts",
					Severity:    DoctorError,
					Title:       i18n.Lookup("t_doctor_env_conflicts_title", "Conflicting Legacy Environment Variables"),
					Detail:      i18n.Tf("t_doctor_env_conflicts_found", i18n.Args{"count": len(blockNames), "names": strings.Join(blockNames, ", ")}),
					FixKind:     FixCleanEnvConflicts,
					FixLabel:    i18n.Lookup("t_doctor_fix_clean_env_btn", "Backup & Clean"),
					RequiresUAC: anyBlockUAC,
					SafeAutoFix: anyBlockUser && !anyBlockUAC,
				})
			} else {
				dr.Checks = append(dr.Checks, DoctorCheckItem{
					ID:       "env_conflicts",
					Severity: DoctorWarn,
					Title:    i18n.Lookup("t_doctor_env_conflicts_title", "Conflicting Legacy Environment Variables"),
					Detail:   i18n.Tf("t_doctor_env_prefs_found", i18n.Args{"count": len(prefNames), "names": strings.Join(prefNames, ", ")}),
				})
			}
		} else {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "env_conflicts",
				Severity: DoctorOK,
				Title:    i18n.Lookup("t_doctor_env_conflicts_title", "Conflicting Legacy Environment Variables"),
				Detail:   i18n.Lookup("t_doctor_env_conflicts_ok", "No conflicting AI API environment variables found"),
			})
		}
	}

	// 3. Git 版本与 Windows Git Bash 体检
	needGitBash := isWindows && (target == "claude" || target == "vscode_claude" || target == "universal")
	var gitTool ToolInfo
	var gitBashTool ToolInfo
	if report != nil {
		gitTool, _ = report.FindTool("git")
		gitBashTool, _ = report.FindTool("git_bash")
	}
	if !gitTool.Installed {
		sev := DoctorWarn
		if needGitBash {
			sev = DoctorError
		}
		installCmd := "winget install Git.Git"
		if !isWindows {
			installCmd = "sudo apt-get update && sudo apt-get install -y git"
		}
		dr.Checks = append(dr.Checks, DoctorCheckItem{
			ID:       "git",
			Severity: sev,
			Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
			Detail:   i18n.Lookup("t_doctor_git_missing", "Git for Windows is not installed"),
			FixKind:  FixRunCommand,
			FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
			FixArg:   installCmd,
		})
	} else if isWindows && gitTool.Version != "" {
		// Git <= 2.24 在中文路径下 cygpath.exe 会损坏路径；2.40+ 体验稳定
		if okVer, valid := SatisfiesVersionConstraint(gitTool.Version, "2.40.0"); valid && !okVer {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "git",
				Severity: DoctorWarn,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Tf("t_doctor_git_too_old", i18n.Args{"version": gitTool.Version}),
				FixKind:  FixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Upgrade in Terminal"),
				FixArg:   "winget upgrade Git.Git",
			})
		} else {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "git",
				Severity: DoctorOK,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Tf("t_doctor_git_ok", i18n.Args{"version": gitTool.Version}),
			})
		}
	}

	if needGitBash {
		bashPath := strings.TrimSpace(gitBashTool.Path)
		if bashPath == "" {
			bashPath = LocateGitBash(env)
		}
		dr.DetectedGitBashPath = bashPath
		curEnvBash := findWinEnvVarValue(winEnv, "CLAUDE_CODE_GIT_BASH_PATH")
		if bashPath == "" {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "git_bash",
				Severity: DoctorError,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Lookup("t_doctor_git_bash_missing", "Git Bash (bash.exe) not found"),
				FixKind:  FixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
				FixArg:   "winget install Git.Git",
			})
		} else if curEnvBash == "" || !fileExistsOnDisk(curEnvBash) {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:          "git_bash",
				Severity:    DoctorWarn,
				Title:       i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:      i18n.Tf("t_doctor_git_bash_env_missing", i18n.Args{"path": bashPath}),
				FixKind:     FixSetGitBashPath,
				FixLabel:    i18n.Lookup("t_doctor_fix_git_bash_btn", "Set Git Bash Env"),
				FixArg:      bashPath,
				SafeAutoFix: true,
			})
		} else {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "git_bash",
				Severity: DoctorOK,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Tf("t_doctor_git_bash_ok", i18n.Args{"path": curEnvBash}),
			})
		}
	}

	// 4. Node.js 版本与 PATH 遮蔽检查
	minNode := requiredNodeVersion(target)
	if minNode != "" {
		var nodeTool ToolInfo
		if report != nil {
			nodeTool, _ = report.FindTool("node")
		}
		nodeInstallCmd := "winget install OpenJS.NodeJS.LTS"
		if !isWindows {
			nodeInstallCmd = "curl -fsSL https://fnm.vercel.app/install | bash && fnm install --lts"
		}
		if !nodeTool.Installed {
			sev := DoctorError
			if target == "claude" || target == "codex_desktop" || target == "claude_desktop" {
				sev = DoctorWarn
			}
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "node",
				Severity: sev,
				Title:    i18n.Lookup("t_doctor_node_title", "Node.js & npm Runtime"),
				Detail:   i18n.Tf("t_doctor_node_missing", i18n.Args{"min": FormatMinVersionShort(minNode)}),
				FixKind:  FixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
				FixArg:   nodeInstallCmd,
			})
		} else if okVer, valid := SatisfiesVersionConstraint(nodeTool.Version, minNode); valid && !okVer {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "node",
				Severity: DoctorWarn,
				Title:    i18n.Lookup("t_doctor_node_title", "Node.js & npm Runtime"),
				Detail:   i18n.Tf("t_doctor_node_too_old", i18n.Args{"version": nodeTool.Version, "min": FormatMinVersionShort(minNode)}),
				FixKind:  FixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Upgrade in Terminal"),
				FixArg:   nodeInstallCmd,
			})
		} else {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "node",
				Severity: DoctorOK,
				Title:    i18n.Lookup("t_doctor_node_title", "Node.js & npm Runtime"),
				Detail:   i18n.Tf("t_doctor_node_ok", i18n.Args{"version": nodeTool.Version}),
			})
		}

		// 检查 node 命令 PATH 多命中遮蔽
		if report != nil {
			for _, sh := range report.Shadows {
				if strings.EqualFold(sh.Command, "node") && sh.HasConflict {
					dr.Checks = append(dr.Checks, DoctorCheckItem{
						ID:       "node_shadow",
						Severity: DoctorWarn,
						Title:    i18n.Lookup("t_doctor_node_shadow_title", "Duplicate Node.js PATH Shadow"),
						Detail:   i18n.Tf("t_doctor_node_shadow_warn", i18n.Args{"count": len(sh.Candidates), "active": sh.ActivePath}),
					})
					break
				}
			}
		}
	}

	// 4b. uv 工具链依赖检查（Kimi / Aider / OpenHands / Open Interpreter 安装命令均依赖 uv）
	if requiredUV(target) {
		var uvTool ToolInfo
		if report != nil {
			uvTool, _ = report.FindTool("uv")
		} else if p, err := exec.LookPath("uv"); err == nil && strings.TrimSpace(p) != "" {
			uvTool = ToolInfo{ID: "uv", Installed: true, InPath: true, Path: p}
		}
		uvInstallCmd := "irm https://astral.sh/uv/install.ps1 | iex"
		if !isWindows {
			uvInstallCmd = "curl -LsSf https://astral.sh/uv/install.sh | sh"
		}
		if !uvTool.Installed {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "uv",
				Severity: DoctorError,
				Title:    i18n.Lookup("t_doctor_uv_title", "uv Python Tool Manager"),
				Detail:   i18n.Lookup("t_doctor_uv_missing", "uv is required to install and run this client"),
				FixKind:  FixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
				FixArg:   uvInstallCmd,
			})
		} else {
			ver := strings.TrimSpace(uvTool.Version)
			if ver == "" {
				ver = "installed"
			}
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "uv",
				Severity: DoctorOK,
				Title:    i18n.Lookup("t_doctor_uv_title", "uv Python Tool Manager"),
				Detail:   i18n.Tf("t_doctor_uv_ok", i18n.Args{"version": ver}),
			})
		}
	}

	// 5. CLI PATH 卫生检查（%APPDATA%\npm 与 %USERPROFILE%\.local\bin）
	if isWindows && report != nil {
		missingPathFound := false
		for _, pd := range report.PathDiags {
			if (pd.ID == "win_npm" || pd.ID == "win_local_bin") && pd.CanAutoFix {
				missingPathFound = true
				dr.Checks = append(dr.Checks, DoctorCheckItem{
					ID:          "path_" + pd.ID,
					Severity:    DoctorWarn,
					Title:       i18n.Lookup("t_doctor_path_title", "CLI PATH Hygiene"),
					Detail:      i18n.Tf("t_doctor_path_missing", i18n.Args{"dir": pd.Dir}),
					FixKind:     FixAppendUserPath,
					FixLabel:    i18n.Lookup("t_doctor_fix_append_path_btn", "Add to User PATH"),
					FixArg:      pd.Dir,
					SafeAutoFix: true,
				})
			}
		}
		if !missingPathFound {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "path_hygiene",
				Severity: DoctorOK,
				Title:    i18n.Lookup("t_doctor_path_title", "CLI PATH Hygiene"),
				Detail:   i18n.Lookup("t_doctor_path_ok", "CLI bin directories are properly exposed in PATH"),
			})
		}
	}

	// 6. 下载网络可达性与国内镜像策略（仅在 probeNetwork=true 时发起有界并行探测）
	if probeNetwork {
		claudeOK, mirrorOK := ProbeInstallNetwork(ctx)
		dr.DirectClaudeReachable = claudeOK
		dr.NpmMirrorReachable = mirrorOK
		dr.RecommendChinaMirror = DecideChinaMirror(claudeOK, mirrorOK, i18n.PreferChineseRegion(i18n.Active()), report != nil && report.Proxy.EffectiveProxy != "")
		if dr.RecommendChinaMirror {
			alreadyMirror := report != nil && strings.Contains(strings.ToLower(report.NpmRegistry), "npmmirror")
			item := DoctorCheckItem{
				ID:       "network_mirror",
				Severity: DoctorWarn,
				Title:    i18n.Lookup("t_doctor_network_title", "Download Network & Mirror Strategy"),
				Detail:   i18n.Tf("t_doctor_network_china_mirror", i18n.Args{"url": "https://registry.npmmirror.com/"}),
			}
			if !alreadyMirror {
				item.FixKind = FixSwitchNpmMirror
				item.FixLabel = i18n.Lookup("t_doctor_fix_switch_mirror_btn", "Use China Mirror")
				item.FixArg = "https://registry.npmmirror.com/"
				item.SafeAutoFix = true
			} else {
				item.Severity = DoctorOK
			}
			dr.Checks = append(dr.Checks, item)
		} else if claudeOK {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "network_mirror",
				Severity: DoctorOK,
				Title:    i18n.Lookup("t_doctor_network_title", "Download Network & Mirror Strategy"),
				Detail:   i18n.Lookup("t_doctor_network_direct_ok", "Direct official endpoints reachable"),
			})
		} else {
			dr.Checks = append(dr.Checks, DoctorCheckItem{
				ID:       "network_mirror",
				Severity: DoctorWarn,
				Title:    i18n.Lookup("t_doctor_network_title", "Download Network & Mirror Strategy"),
				Detail:   i18n.Lookup("t_doctor_network_offline", "Could not reach official installer or npmmirror"),
			})
		}
	}

	for _, c := range dr.Checks {
		switch c.Severity {
		case DoctorError:
			dr.ErrorCount++
		case DoctorWarn:
			dr.WarnCount++
		}
		if c.SafeAutoFix && c.FixKind != FixNone {
			dr.SafeFixCount++
		}
	}
	return dr
}

// DecideChinaMirror 综合官方直连可达性、npmmirror 可达性、中文区域与代理状态决定是否推荐国内镜像安装方案
func DecideChinaMirror(directClaudeOK, npmMirrorOK, preferCNRegion, hasProxy bool) bool {
	if !directClaudeOK && npmMirrorOK {
		return true
	}
	if preferCNRegion && !hasProxy && !directClaudeOK {
		return true
	}
	return false
}

// ProbeInstallNetwork 并行做 2.5s 有界 HEAD 探测，判断 claude.ai 与 registry.npmmirror.com 的连通状态
func ProbeInstallNetwork(ctx context.Context) (claudeOK, npmMirrorOK bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 2800*time.Millisecond)
	defer cancel()

	client := &http.Client{
		Timeout: 2500 * time.Millisecond,
	}
	probe := func(rawURL string) bool {
		req, err := http.NewRequestWithContext(pctx, http.MethodHead, rawURL, nil)
		if err != nil {
			return false
		}
		req.Header.Set("User-Agent", "AgentDeck/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode > 0 && resp.StatusCode < 500
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		claudeOK = probe("https://claude.ai/install.ps1")
	}()
	go func() {
		defer wg.Done()
		npmMirrorOK = probe("https://registry.npmmirror.com/")
	}()
	wg.Wait()
	return claudeOK, npmMirrorOK
}

// RecommendedInstallPlan 为 Step 3 返回按目标客户端、运行环境与国内镜像策略智能选择的安装命令与商店链接
type RecommendedInstallPlan struct {
	TargetID    string
	InstallCmd  string
	UpgradeCmd  string
	VerifyCmd   string
	DownloadURL string
	StoreURL    string
	IsDesktop   bool
	UsesMirror  bool
}

// BuildRecommendedInstallPlan 根据目标客户端、环境与是否处于国内直连网络生成最佳安装方案
func BuildRecommendedInstallPlan(targetID string, env envscan.Environment, preferChinaMirror bool) RecommendedInstallPlan {
	target := strings.ToLower(strings.TrimSpace(targetID))
	isWin := env.Kind == envscan.KindWindows || (env.Kind == "" && runtime.GOOS == "windows")
	mirrorFlag := ""
	if preferChinaMirror {
		mirrorFlag = " --registry=https://registry.npmmirror.com"
	}

	switch target {
	case "claude":
		if preferChinaMirror {
			return RecommendedInstallPlan{
				TargetID:    "claude",
				InstallCmd:  "npm install -g @anthropic-ai/claude-code" + mirrorFlag,
				UpgradeCmd:  "npm install -g @anthropic-ai/claude-code@latest" + mirrorFlag,
				VerifyCmd:   "claude --version",
				DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
				UsesMirror:  true,
			}
		}
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "claude",
				InstallCmd:  "irm https://claude.ai/install.ps1 | iex",
				UpgradeCmd:  "claude update",
				VerifyCmd:   "claude --version",
				DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "claude",
			InstallCmd:  "curl -fsSL https://claude.ai/install.sh | bash",
			UpgradeCmd:  "claude update",
			VerifyCmd:   "claude --version",
			DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
		}
	case "codex":
		return RecommendedInstallPlan{
			TargetID:    "codex",
			InstallCmd:  "npm install -g @openai/codex" + mirrorFlag,
			UpgradeCmd:  "npm install -g @openai/codex@latest" + mirrorFlag,
			VerifyCmd:   "codex --version",
			DownloadURL: "https://developers.openai.com/codex/cli",
			UsesMirror:  preferChinaMirror,
		}
	case "codex_desktop":
		return RecommendedInstallPlan{
			TargetID:    "codex_desktop",
			InstallCmd:  "winget install 9PLM9XGG6VKS --source msstore --accept-package-agreements --accept-source-agreements",
			UpgradeCmd:  "winget upgrade 9PLM9XGG6VKS --source msstore",
			DownloadURL: "https://apps.microsoft.com/detail/9PLM9XGG6VKS",
			StoreURL:    "ms-windows-store://pdp/?ProductId=9PLM9XGG6VKS",
			IsDesktop:   true,
		}
	case "claude_desktop":
		cmd := "winget install Anthropic.Claude"
		if !isWin {
			cmd = ""
		}
		return RecommendedInstallPlan{
			TargetID:    "claude_desktop",
			InstallCmd:  cmd,
			UpgradeCmd:  "winget upgrade Anthropic.Claude",
			DownloadURL: "https://claude.ai/download",
			IsDesktop:   true,
		}
	case "gemini":
		return RecommendedInstallPlan{
			TargetID:    "gemini",
			InstallCmd:  "npm install -g @google/gemini-cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @google/gemini-cli@latest" + mirrorFlag,
			VerifyCmd:   "gemini --version",
			DownloadURL: "https://geminicli.com/docs",
			UsesMirror:  preferChinaMirror,
		}
	case "opencode":
		return RecommendedInstallPlan{
			TargetID:    "opencode",
			InstallCmd:  "npm install -g @opencode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @opencode/cli@latest" + mirrorFlag,
			VerifyCmd:   "opencode --version",
			DownloadURL: "https://opencode.ai/docs",
			UsesMirror:  preferChinaMirror,
		}
	case "opencode_desktop":
		return RecommendedInstallPlan{
			TargetID:    "opencode_desktop",
			DownloadURL: "https://opencode.ai/download",
			IsDesktop:   true,
		}
	case "grokbuild":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "grokbuild",
				InstallCmd:  "irm https://x.ai/cli/install.ps1 | iex",
				VerifyCmd:   "grok --version",
				DownloadURL: "https://docs.x.ai",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "grokbuild",
			InstallCmd:  "curl -fsSL https://x.ai/cli/install.sh | bash",
			VerifyCmd:   "grok --version",
			DownloadURL: "https://docs.x.ai",
		}
	case "antigravity", "antigravity_cli":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "antigravity_cli",
				InstallCmd:  "irm https://antigravity.google/cli/install.ps1 | iex",
				VerifyCmd:   "agy --version",
				DownloadURL: "https://antigravity.google/docs/install?tab=cli",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "antigravity_cli",
			InstallCmd:  "curl -fsSL https://antigravity.google/cli/install.sh | bash",
			VerifyCmd:   "agy --version",
			DownloadURL: "https://antigravity.google/docs/install?tab=cli",
		}
	case "droid":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "droid",
				InstallCmd:  "irm https://app.factory.ai/cli/windows | iex",
				VerifyCmd:   "droid --version",
				DownloadURL: "https://www.factory.ai/",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "droid",
			InstallCmd:  "curl -fsSL https://app.factory.ai/cli | sh",
			VerifyCmd:   "droid --version",
			DownloadURL: "https://www.factory.ai/",
		}
	case "pi":
		return RecommendedInstallPlan{
			TargetID:    "pi",
			InstallCmd:  "npm install -g @mariozechner/pi-coding-agent" + mirrorFlag,
			UpgradeCmd:  "npm install -g @mariozechner/pi-coding-agent@latest" + mirrorFlag,
			VerifyCmd:   "pi --version",
			DownloadURL: "https://pi.dev/docs/latest/models",
			UsesMirror:  preferChinaMirror,
		}
	case "omp":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "omp",
				InstallCmd:  "irm https://omp.sh/install.ps1 | iex",
				VerifyCmd:   "omp --version",
				DownloadURL: "https://github.com/can1357/oh-my-pi",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "omp",
			InstallCmd:  "curl -fsSL https://omp.sh/install | sh",
			VerifyCmd:   "omp --version",
			DownloadURL: "https://github.com/can1357/oh-my-pi",
		}
	case "kimi":
		return RecommendedInstallPlan{
			TargetID:    "kimi",
			InstallCmd:  "uv tool install --python 3.13 kimi-cli",
			UpgradeCmd:  "uv tool upgrade kimi-cli",
			VerifyCmd:   "kimi --version",
			DownloadURL: "https://moonshotai.github.io/kimi-cli/zh/",
		}
	case "qwen_code":
		return RecommendedInstallPlan{
			TargetID:    "qwen_code",
			InstallCmd:  "npm install -g @qwen-code/qwen-code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @qwen-code/qwen-code@latest" + mirrorFlag,
			VerifyCmd:   "qwen --version",
			DownloadURL: "https://github.com/QwenLM/qwen-code",
			UsesMirror:  preferChinaMirror,
		}
	case "copilot":
		return RecommendedInstallPlan{
			TargetID:    "copilot",
			InstallCmd:  "npm install -g @github/copilot" + mirrorFlag,
			UpgradeCmd:  "npm install -g @github/copilot@latest" + mirrorFlag,
			VerifyCmd:   "copilot --version",
			DownloadURL: "https://docs.github.com/en/copilot/how-tos/copilot-cli/customize-copilot/use-byok-models",
			UsesMirror:  preferChinaMirror,
		}
	case "codebuddy":
		return RecommendedInstallPlan{
			TargetID:    "codebuddy",
			InstallCmd:  "npm install -g @tencent-ai/codebuddy-code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @tencent-ai/codebuddy-code@latest" + mirrorFlag,
			VerifyCmd:   "codebuddy --version",
			DownloadURL: "https://www.codebuddy.ai/docs/zh/cli/models",
			UsesMirror:  preferChinaMirror,
		}
	case "crush":
		return RecommendedInstallPlan{
			TargetID:    "crush",
			InstallCmd:  "npm install -g @charmland/crush" + mirrorFlag,
			UpgradeCmd:  "npm install -g @charmland/crush@latest" + mirrorFlag,
			VerifyCmd:   "crush --version",
			DownloadURL: "https://github.com/charmbracelet/crush",
			UsesMirror:  preferChinaMirror,
		}
	case "goose":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "goose",
				InstallCmd:  "irm https://github.com/block/goose/releases/download/stable/download_cli.ps1 | iex",
				VerifyCmd:   "goose --version",
				DownloadURL: "https://goose-docs.ai/",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "goose",
			InstallCmd:  "curl -fsSL https://github.com/block/goose/releases/download/stable/download_cli.sh | bash",
			VerifyCmd:   "goose --version",
			DownloadURL: "https://goose-docs.ai/",
		}
	case "goose_desktop":
		return RecommendedInstallPlan{
			TargetID:    "goose_desktop",
			DownloadURL: "https://block.github.io/goose/docs/getting-started/installation",
			IsDesktop:   true,
		}
	case "aider":
		return RecommendedInstallPlan{
			TargetID:    "aider",
			InstallCmd:  "uv tool install aider-chat",
			UpgradeCmd:  "uv tool upgrade aider-chat",
			VerifyCmd:   "aider --version",
			DownloadURL: "https://aider.chat/docs/install.html",
		}
	case "forge":
		return RecommendedInstallPlan{
			TargetID:    "forge",
			InstallCmd:  "npm install -g forgecode" + mirrorFlag,
			UpgradeCmd:  "npm install -g forgecode@latest" + mirrorFlag,
			VerifyCmd:   "forge --version",
			DownloadURL: "https://forgecode.dev/docs/",
			UsesMirror:  preferChinaMirror,
		}
	case "kode":
		return RecommendedInstallPlan{
			TargetID:    "kode",
			InstallCmd:  "npm install -g @shareai-lab/kode" + mirrorFlag,
			UpgradeCmd:  "npm install -g @shareai-lab/kode@latest" + mirrorFlag,
			VerifyCmd:   "kode --version",
			DownloadURL: "https://github.com/shareAI-lab/Kode-CLI",
			UsesMirror:  preferChinaMirror,
		}
	case "mcode":
		return RecommendedInstallPlan{
			TargetID:    "mcode",
			InstallCmd:  "npm install -g @minimax/mcode" + mirrorFlag,
			UpgradeCmd:  "npm install -g @minimax/mcode@latest" + mirrorFlag,
			VerifyCmd:   "mcode --version",
			DownloadURL: "https://www.minimaxi.com",
			UsesMirror:  preferChinaMirror,
		}
	case "openhands":
		return RecommendedInstallPlan{
			TargetID:    "openhands",
			InstallCmd:  "uv tool install openhands-ai",
			UpgradeCmd:  "uv tool upgrade openhands-ai",
			VerifyCmd:   "openhands --version",
			DownloadURL: "https://docs.openhands.dev/openhands/usage/settings/llm-settings",
		}
	case "openinterpreter":
		return RecommendedInstallPlan{
			TargetID:    "openinterpreter",
			InstallCmd:  "uv tool install open-interpreter",
			UpgradeCmd:  "uv tool upgrade open-interpreter",
			VerifyCmd:   "interpreter --version",
			DownloadURL: "https://github.com/openinterpreter/openinterpreter",
		}
	case "openclaw":
		return RecommendedInstallPlan{
			TargetID:    "openclaw",
			InstallCmd:  "npm install -g openclaw" + mirrorFlag,
			UpgradeCmd:  "npm install -g openclaw@latest" + mirrorFlag,
			VerifyCmd:   "openclaw --version",
			DownloadURL: "https://docs.openclaw.ai",
			UsesMirror:  preferChinaMirror,
		}
	case "openclaw_desktop":
		return RecommendedInstallPlan{
			TargetID:    "openclaw_desktop",
			DownloadURL: "https://docs.openclaw.ai",
			IsDesktop:   true,
		}
	case "dsh":
		return RecommendedInstallPlan{
			TargetID:    "dsh",
			InstallCmd:  "npm install -g @deepseek-ai/dsh" + mirrorFlag,
			UpgradeCmd:  "npm install -g @deepseek-ai/dsh@latest" + mirrorFlag,
			VerifyCmd:   "dsh --version",
			DownloadURL: "https://github.com/deepseek-ai/deepseek-harness",
			UsesMirror:  preferChinaMirror,
		}
	case "hermes":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "hermes",
				InstallCmd:  "irm https://hermes-agent.nousresearch.com/install.ps1 | iex",
				VerifyCmd:   "hermes --version",
				DownloadURL: "https://hermes-agent.nousresearch.com/docs/integrations/providers",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "hermes",
			InstallCmd:  "curl -fsSL https://hermes-agent.nousresearch.com/install.sh | bash",
			VerifyCmd:   "hermes --version",
			DownloadURL: "https://hermes-agent.nousresearch.com/docs/integrations/providers",
		}
	case "workbuddy":
		return RecommendedInstallPlan{
			TargetID:    "workbuddy",
			DownloadURL: "https://www.codebuddy.cn/docs/workbuddy/From-Beginner-to-Expert-Guide/Function-Description/Model",
			IsDesktop:   true,
		}
	case "zcode":
		return RecommendedInstallPlan{
			TargetID:    "zcode",
			DownloadURL: "https://zcode.z.ai/cn/docs/configuration",
			IsDesktop:   true,
		}
	case "zcode_cli":
		return RecommendedInstallPlan{
			TargetID:    "zcode_cli",
			VerifyCmd:   "zcode --version",
			DownloadURL: "https://github.com/zai-org/ZCode/blob/main/apps/zcode-cli/docs/usage/01-quickstart.md",
		}
	case "warp":
		cmd := ""
		if isWin {
			cmd = "winget install Warp.Warp"
		}
		return RecommendedInstallPlan{
			TargetID:    "warp",
			InstallCmd:  cmd,
			DownloadURL: "https://www.warp.dev/download",
			IsDesktop:   true,
		}
	case "dyad":
		return RecommendedInstallPlan{
			TargetID:    "dyad",
			DownloadURL: "https://www.dyad.sh",
			IsDesktop:   true,
		}
	case "vscode_claude":
		return RecommendedInstallPlan{
			TargetID:    "vscode_claude",
			InstallCmd:  "code --install-extension anthropic.claude-code",
			DownloadURL: "https://marketplace.visualstudio.com/items?itemName=anthropic.claude-code",
			IsDesktop:   true,
		}
	case "cursor":
		cmd := ""
		if isWin {
			cmd = "winget install Anysphere.Cursor"
		}
		return RecommendedInstallPlan{
			TargetID:    "cursor",
			InstallCmd:  cmd,
			DownloadURL: "https://cursor.com/downloads",
			IsDesktop:   true,
		}
	case "zed":
		cmd := ""
		if isWin {
			cmd = "winget install ZedIndustries.Zed"
		}
		return RecommendedInstallPlan{
			TargetID:    "zed",
			InstallCmd:  cmd,
			DownloadURL: "https://zed.dev/download",
			IsDesktop:   true,
		}
	case "cline":
		return RecommendedInstallPlan{
			TargetID:    "cline",
			InstallCmd:  "npm install -g cline" + mirrorFlag,
			UpgradeCmd:  "npm install -g cline@latest" + mirrorFlag,
			VerifyCmd:   "cline --version",
			DownloadURL: "https://docs.cline.bot",
			UsesMirror:  preferChinaMirror,
		}
	case "roo":
		return RecommendedInstallPlan{
			TargetID:    "roo",
			InstallCmd:  "code --install-extension RooVeterinaryInc.roo-cline",
			DownloadURL: "https://roocodeinc.github.io/Roo-Code/",
			IsDesktop:   true,
		}
	case "kilocode":
		return RecommendedInstallPlan{
			TargetID:    "kilocode",
			InstallCmd:  "npm install -g @kilocode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @kilocode/cli@latest" + mirrorFlag,
			VerifyCmd:   "kilo --version",
			DownloadURL: "https://kilo.ai/docs/ai-providers/openai-compatible",
			UsesMirror:  preferChinaMirror,
		}
	case "continue":
		return RecommendedInstallPlan{
			TargetID:    "continue",
			InstallCmd:  "npm install -g @continuedev/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @continuedev/cli@latest" + mirrorFlag,
			VerifyCmd:   "cn --version",
			DownloadURL: "https://docs.continue.dev/reference",
			UsesMirror:  preferChinaMirror,
		}
	case "trae", "trae_cn":
		return RecommendedInstallPlan{
			TargetID:    "trae_cn",
			DownloadURL: "https://docs.trae.cn/ide_models",
			IsDesktop:   true,
		}
	case "qoder":
		return RecommendedInstallPlan{
			TargetID:    "qoder",
			DownloadURL: "https://qoder.com",
			IsDesktop:   true,
		}
	case "jetbrains":
		return RecommendedInstallPlan{
			TargetID:    "jetbrains",
			DownloadURL: "https://www.jetbrains.com/help/ai-assistant/use-custom-models.html",
			IsDesktop:   true,
		}
	case "cline_cli":
		return RecommendedInstallPlan{
			TargetID:    "cline_cli",
			InstallCmd:  "npm install -g cline" + mirrorFlag,
			UpgradeCmd:  "npm install -g cline@latest" + mirrorFlag,
			VerifyCmd:   "cline --version",
			DownloadURL: "https://docs.cline.bot",
			UsesMirror:  preferChinaMirror,
		}
	case "kilo_cli":
		return RecommendedInstallPlan{
			TargetID:    "kilo_cli",
			InstallCmd:  "npm install -g @kilocode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @kilocode/cli@latest" + mirrorFlag,
			VerifyCmd:   "kilo --version",
			DownloadURL: "https://kilo.ai/docs/ai-providers/openai-compatible",
			UsesMirror:  preferChinaMirror,
		}
	case "mimo_code":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "mimo_code",
				InstallCmd:  "irm https://mimo.xiaomi.com/install.ps1 | iex",
				VerifyCmd:   "mimo --version",
				DownloadURL: "https://mimo.xiaomi.com/coder",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "mimo_code",
			InstallCmd:  "curl -fsSL https://mimo.xiaomi.com/install | bash",
			VerifyCmd:   "mimo --version",
			DownloadURL: "https://mimo.xiaomi.com/coder",
		}
	case "mimo_desktop":
		dl := "https://mimo-ai.xiaomimimo.com/desktop/"
		if preferChinaMirror {
			dl = "https://mimo.xiaomimimo.com/desktop/"
		}
		return RecommendedInstallPlan{
			TargetID:    "mimo_desktop",
			DownloadURL: dl,
			IsDesktop:   true,
		}
	case "mistral_vibe":
		return RecommendedInstallPlan{
			TargetID:    "mistral_vibe",
			InstallCmd:  "uv tool install --python 3.14 mistral-vibe",
			UpgradeCmd:  "uv tool upgrade mistral-vibe",
			VerifyCmd:   "vibe --version",
			DownloadURL: "https://github.com/mistralai/mistral-vibe",
		}
	case "trae_cli":
		return RecommendedInstallPlan{
			TargetID:    "trae_cli",
			InstallCmd:  "uv tool install git+https://github.com/bytedance/trae-agent.git",
			UpgradeCmd:  "uv tool upgrade trae-agent",
			VerifyCmd:   "trae-cli --help",
			DownloadURL: "https://github.com/bytedance/trae-agent",
		}
	case "qoder_cli":
		return RecommendedInstallPlan{
			TargetID:    "qoder_cli",
			InstallCmd:  "npm install -g @qoder-ai/qodercli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @qoder-ai/qodercli@latest" + mirrorFlag,
			VerifyCmd:   "qodercli --version",
			DownloadURL: "https://qoder.com",
			UsesMirror:  preferChinaMirror,
		}
	case "amp":
		return RecommendedInstallPlan{
			TargetID:    "amp",
			InstallCmd:  "npm install -g @ampcode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @ampcode/cli@latest" + mirrorFlag,
			VerifyCmd:   "amp --version",
			DownloadURL: "https://ampcode.com/manual",
			UsesMirror:  preferChinaMirror,
		}
	case "auggie":
		return RecommendedInstallPlan{
			TargetID:    "auggie",
			InstallCmd:  "npm install -g @augmentcode/auggie" + mirrorFlag,
			UpgradeCmd:  "npm install -g @augmentcode/auggie@latest" + mirrorFlag,
			VerifyCmd:   "auggie --version",
			DownloadURL: "https://docs.augmentcode.com/cli/overview",
			UsesMirror:  preferChinaMirror,
		}
	case "junie":
		return RecommendedInstallPlan{
			TargetID:    "junie",
			InstallCmd:  "npm install -g @jetbrains/junie-cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @jetbrains/junie-cli@latest" + mirrorFlag,
			VerifyCmd:   "junie --version",
			DownloadURL: "https://www.jetbrains.com/junie/",
			UsesMirror:  preferChinaMirror,
		}
	case "every_code":
		return RecommendedInstallPlan{
			TargetID:    "every_code",
			InstallCmd:  "npm install -g @just-every/code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @just-every/code@latest" + mirrorFlag,
			VerifyCmd:   "coder --version",
			DownloadURL: "https://github.com/just-every/code",
			UsesMirror:  preferChinaMirror,
		}
	case "gptme":
		return RecommendedInstallPlan{
			TargetID:    "gptme",
			InstallCmd:  "uv tool install gptme",
			UpgradeCmd:  "uv tool upgrade gptme",
			VerifyCmd:   "gptme --version",
			DownloadURL: "https://gptme.org/docs/getting-started.html",
		}
	case "nanocoder":
		return RecommendedInstallPlan{
			TargetID:    "nanocoder",
			InstallCmd:  "npm install -g @nanocollective/nanocoder" + mirrorFlag,
			UpgradeCmd:  "npm install -g @nanocollective/nanocoder@latest" + mirrorFlag,
			VerifyCmd:   "nanocoder --version",
			DownloadURL: "https://github.com/Nano-Collective/nanocoder",
			UsesMirror:  preferChinaMirror,
		}
	case "jcode":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "jcode",
				InstallCmd:  "irm https://jcode.sh/install.ps1 | iex",
				UpgradeCmd:  "jcode update",
				VerifyCmd:   "jcode --version",
				DownloadURL: "https://jcode.sh",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "jcode",
			InstallCmd:  "curl -fsSL https://jcode.sh/install | bash",
			UpgradeCmd:  "jcode update",
			VerifyCmd:   "jcode --version",
			DownloadURL: "https://jcode.sh",
		}
	case "claurst":
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "claurst",
				InstallCmd:  "irm https://github.com/kuberwastaken/claurst/releases/latest/download/install.ps1 | iex",
				UpgradeCmd:  "claurst upgrade",
				VerifyCmd:   "claurst --version",
				DownloadURL: "https://github.com/kuberwastaken/claurst/releases",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "claurst",
			InstallCmd:  "curl -fsSL https://github.com/kuberwastaken/claurst/releases/latest/download/install.sh | bash",
			UpgradeCmd:  "claurst upgrade",
			VerifyCmd:   "claurst --version",
			DownloadURL: "https://github.com/kuberwastaken/claurst/releases",
		}
	case "claw_code":
		return RecommendedInstallPlan{
			TargetID:    "claw_code",
			VerifyCmd:   "claw --version",
			DownloadURL: "https://github.com/ultraworkers/claw-code",
		}
	case "codewhale":
		if preferChinaMirror {
			return RecommendedInstallPlan{
				TargetID:    "codewhale",
				InstallCmd:  "npm install -g codewhale" + mirrorFlag,
				UpgradeCmd:  "npm install -g codewhale@latest" + mirrorFlag,
				VerifyCmd:   "codewhale --version",
				DownloadURL: "https://codewhale.net/install",
				UsesMirror:  true,
			}
		}
		if isWin {
			return RecommendedInstallPlan{
				TargetID:    "codewhale",
				InstallCmd:  "winget install --id HunterBown.CodeWhale --exact --source winget",
				UpgradeCmd:  "codewhale update",
				VerifyCmd:   "codewhale --version",
				DownloadURL: "https://codewhale.net/install",
			}
		}
		return RecommendedInstallPlan{
			TargetID:    "codewhale",
			InstallCmd:  "curl -fsSL https://codewhale.net/install.sh | sh",
			UpgradeCmd:  "codewhale update",
			VerifyCmd:   "codewhale --version",
			DownloadURL: "https://codewhale.net/install",
		}
	case "ante":
		cmd := "curl -fsSL https://ante.run/install.sh | bash"
		upg := "ante update"
		if isWin {
			cmd = ""
		}
		return RecommendedInstallPlan{
			TargetID:    "ante",
			InstallCmd:  cmd,
			UpgradeCmd:  upg,
			VerifyCmd:   "ante --version",
			DownloadURL: "https://github.com/AntigmaLabs/ante/releases",
		}
	case "openharness":
		return RecommendedInstallPlan{
			TargetID:    "openharness",
			InstallCmd:  "uv tool install openharness-ai",
			UpgradeCmd:  "uv tool upgrade openharness-ai",
			VerifyCmd:   "oh --version",
			DownloadURL: "https://github.com/HKUDS/OpenHarness",
		}
	case "zeroclaw":
		cmd := "curl -fsSL https://raw.githubusercontent.com/zeroclaw-labs/zeroclaw/master/install.sh | sh"
		if isWin {
			cmd = ""
		}
		return RecommendedInstallPlan{
			TargetID:    "zeroclaw",
			InstallCmd:  cmd,
			VerifyCmd:   "zeroclaw --version",
			DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases/latest",
		}
	case "zeroclaw_desktop":
		return RecommendedInstallPlan{
			TargetID:    "zeroclaw_desktop",
			DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases/latest",
			IsDesktop:   true,
		}
	case "picoclaw":
		return RecommendedInstallPlan{
			TargetID:    "picoclaw",
			VerifyCmd:   "picoclaw --version",
			DownloadURL: "https://picoclaw.io",
		}
	case "nanobot":
		return RecommendedInstallPlan{
			TargetID:    "nanobot",
			InstallCmd:  "uv tool install nanobot-ai",
			UpgradeCmd:  "uv tool upgrade nanobot-ai",
			VerifyCmd:   "nanobot --version",
			DownloadURL: "https://github.com/HKUDS/nanobot",
		}
	case "letta_code":
		return RecommendedInstallPlan{
			TargetID:    "letta_code",
			InstallCmd:  "npm install -g @letta-ai/letta-code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @letta-ai/letta-code@latest" + mirrorFlag,
			VerifyCmd:   "letta --version",
			DownloadURL: "https://github.com/letta-ai/letta-code",
			UsesMirror:  preferChinaMirror,
		}
	case "chatbox":
		return RecommendedInstallPlan{
			TargetID:    "chatbox",
			DownloadURL: "https://chatboxai.app",
			IsDesktop:   true,
		}
	case "cherry_studio":
		return RecommendedInstallPlan{
			TargetID:    "cherry_studio",
			DownloadURL: "https://cherryai.com/download",
			IsDesktop:   true,
		}
	case "lobehub":
		return RecommendedInstallPlan{
			TargetID:    "lobehub",
			DownloadURL: "https://github.com/lobehub/lobehub/releases",
			IsDesktop:   true,
		}
	case "void":
		return RecommendedInstallPlan{
			TargetID:    "void",
			DownloadURL: "https://voideditor.com",
			IsDesktop:   true,
		}
	default: // universal
		return RecommendedInstallPlan{
			TargetID:    "universal",
			InstallCmd:  "npm install -g @anthropic-ai/claude-code @openai/codex @google/gemini-cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @anthropic-ai/claude-code@latest @openai/codex@latest @google/gemini-cli@latest" + mirrorFlag,
			VerifyCmd:   "claude --version && codex --version && gemini --version",
			DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
			UsesMirror:  preferChinaMirror,
		}
	}
}

// NormalizePSExecutionPolicy 严格校验并规范化 PowerShell 执行策略枚举值，杜绝异常输出或编码乱码漏入界面
func NormalizePSExecutionPolicy(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "restricted":
		return "Restricted", true
	case "allsigned":
		return "AllSigned", true
	case "remotesigned":
		return "RemoteSigned", true
	case "unrestricted":
		return "Unrestricted", true
	case "bypass":
		return "Bypass", true
	case "default":
		return "Default", true
	case "undefined":
		return "Undefined", true
	default:
		return "", false
	}
}

// ResolvePSExecutionPolicy 按 Microsoft 官方优先级裁定 Windows PowerShell 5.1 与 PowerShell 7 的实际有效执行策略：
// 严格遵循 MachinePolicy -> UserPolicy -> Process -> CurrentUser -> LocalMachine -> Default(Restricted)
func ResolvePSExecutionPolicy(src PSExecutionPolicySources) PSExecutionPolicyState {
	valid := func(raw string) (string, bool) {
		p, ok := NormalizePSExecutionPolicy(raw)
		if !ok || p == "Undefined" || p == "Default" {
			return "", false
		}
		return p, true
	}
	isBlocking := func(p string) bool {
		low := strings.ToLower(strings.TrimSpace(p))
		return low == "restricted" || low == "allsigned"
	}

	resolveChain := func(machinePol, userPol, procPol, curUser, localMachine, curScope, locScope string) (policy, scope string, gpoLocked, procLocked bool) {
		if p, ok := valid(machinePol); ok {
			return p, "MachinePolicy", true, false
		}
		if p, ok := valid(userPol); ok {
			return p, "UserPolicy", true, false
		}
		if p, ok := valid(procPol); ok {
			return p, "Process", false, true
		}
		if p, ok := valid(curUser); ok {
			return p, curScope, false, false
		}
		if p, ok := valid(localMachine); ok {
			return p, locScope, false, false
		}
		return "Restricted", "Default", false, false
	}

	winPol, winScope, winGPO, winProc := resolveChain(
		src.MachinePolicy, src.UserPolicy, src.ProcessPolicy,
		src.CurrentUser, src.LocalMachine,
		"CurrentUser", "LocalMachine",
	)
	state := PSExecutionPolicyState{
		EffectivePolicy: winPol,
		EffectiveScope:  winScope,
		WinPSPolicy:     winPol,
		WinPSScope:      winScope,
		PwshInstalled:   src.PwshInstalled,
		LockedByGPO:     winGPO,
		LockedByProcess: winProc,
		BlocksScripts:   isBlocking(winPol),
	}

	if src.PwshInstalled {
		pwshPol, pwshScope, pwshGPO, pwshProc := resolveChain(
			src.PwshMachinePolicy, src.PwshUserPolicy, src.ProcessPolicy,
			src.PwshCurrentUser, src.PwshLocalMachine,
			"PwshCurrentUser", "PwshLocalMachine",
		)
		state.PwshPolicy = pwshPol
		state.PwshScope = pwshScope
		pwshBlocks := isBlocking(pwshPol)
		// 若任一实际可用 PowerShell 运行时阻断脚本，必须如实暴露阻断状态；pwsh 存在阻断而 5.1 正常时优先展示 pwsh 阻断来源
		if pwshBlocks && !state.BlocksScripts {
			state.EffectivePolicy = pwshPol
			state.EffectiveScope = pwshScope
			state.LockedByGPO = pwshGPO
			state.LockedByProcess = pwshProc
			state.BlocksScripts = true
		} else if pwshBlocks && pwshGPO {
			state.LockedByGPO = true
		}
	}
	return state
}

// ParsePwshConfigExecutionPolicy 从 PowerShell 7 的 powershell.config.json 提取执行策略字段
func ParsePwshConfigExecutionPolicy(raw []byte) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\xef\xbb\xbf"))
	if trimmed == "" {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return ""
	}
	for k, v := range obj {
		if strings.EqualFold(strings.TrimSpace(k), "Microsoft.PowerShell:ExecutionPolicy") {
			if s, ok := v.(string); ok {
				if p, valid := NormalizePSExecutionPolicy(s); valid && p != "Undefined" && p != "Default" {
					return p
				}
			}
		}
	}
	return ""
}

// SavePSPolicySnapshot 将 PowerShell 执行策略变更前的注册表与 pwsh 配置状态固化为可回滚快照
func SavePSPolicySnapshot(snapDir string, payload PSPolicySnapshotPayload) (string, error) {
	if payload.Timestamp.IsZero() {
		payload.Timestamp = time.Now().UTC()
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	target := strings.TrimSpace(payload.RegKeyPath)
	if target == "" {
		target = `HKCU\SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell\ExecutionPolicy`
	}
	meta, err := appcfg.CreateRawSnapshotBytes(snapDir, "windows_env", target, ".pspolicysnap.json", raw, 30)
	if err != nil {
		return "", err
	}
	return meta.SnapPath, nil
}

func requiredUV(target string) bool {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "kimi", "aider", "openhands", "openinterpreter",
		"mistral_vibe", "trae_cli", "gptme", "openharness", "nanobot":
		return true
	default:
		return false
	}
}

func requiredNodeVersion(target string) string {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "nanocoder", "letta_code":
		return "22.0.0"
	case "codex", "gemini", "universal", "pi", "qwen_code", "copilot", "codebuddy", "openclaw", "cline", "cline_cli", "kilocode", "kilo_cli", "continue",
		"qoder_cli", "amp", "auggie", "junie", "every_code":
		return "20.0.0"
	case "claude", "vscode_claude", "opencode", "crush", "forge", "kode", "mcode", "dsh":
		return "18.0.0"
	default:
		return ""
	}
}

func findWinEnvVarValue(state WinEnvState, name string) string {
	var machineVal string
	for _, v := range state.Vars {
		if strings.EqualFold(v.Name, name) {
			if v.Scope == ScopeUser {
				return strings.TrimSpace(v.Expanded)
			}
			machineVal = strings.TrimSpace(v.Expanded)
		}
	}
	if machineVal != "" {
		return machineVal
	}
	return strings.TrimSpace(os.Getenv(name))
}

func fileExistsOnDisk(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return false
	}
	info, err := os.Stat(filepath.Clean(s))
	return err == nil && !info.IsDir()
}
