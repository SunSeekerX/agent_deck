package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
)

const (
	doctorEnvSnapshotKind      = "win_env_snapshot"
	doctorPSPolicySnapshotKind = "win_ps_policy_snapshot"
)

type doctorEnvScope string

const (
	doctorScopeUser    doctorEnvScope = "user"
	doctorScopeMachine doctorEnvScope = "machine"
)

type doctorSeverity string

const (
	doctorOK    doctorSeverity = "ok"
	doctorWarn  doctorSeverity = "warn"
	doctorError doctorSeverity = "error"
)

type doctorFixKind string

const (
	fixNone              doctorFixKind = ""
	fixPSExecutionPolicy doctorFixKind = "ps_exec_policy"
	fixCleanEnvConflicts doctorFixKind = "clean_env_conflicts"
	fixSetGitBashPath    doctorFixKind = "set_git_bash_path"
	fixAppendUserPath    doctorFixKind = "append_path"
	fixSwitchNpmMirror   doctorFixKind = "switch_npm_mirror"
	fixRunCommand        doctorFixKind = "run_command"
)

type envConflictItem struct {
	Scope        doctorEnvScope `json:"scope"`
	Name         string         `json:"name"`
	MaskedValue  string         `json:"maskedValue"`
	Targets      []string       `json:"targets,omitempty"`
	Reason       string         `json:"reason"`
	IsPreference bool           `json:"isPreference,omitempty"`
	RequiresUAC  bool           `json:"requiresUac,omitempty"`
}

type doctorCheckItem struct {
	ID          string         `json:"id"`
	Severity    doctorSeverity `json:"severity"`
	Title       string         `json:"title"`
	Detail      string         `json:"detail"`
	FixKind     doctorFixKind  `json:"fixKind,omitempty"`
	FixLabel    string         `json:"fixLabel,omitempty"`
	FixArg      string         `json:"fixArg,omitempty"`
	RequiresUAC bool           `json:"requiresUac,omitempty"`
	SafeAutoFix bool           `json:"safeAutoFix,omitempty"`
}

type doctorReport struct {
	TargetID              string              `json:"targetId"`
	Env                   envscan.Environment `json:"env"`
	CheckedAt             time.Time           `json:"checkedAt"`
	PSExecutionPolicy     string              `json:"psExecutionPolicy,omitempty"`
	DirectClaudeReachable bool                `json:"directClaudeReachable"`
	NpmMirrorReachable    bool                `json:"npmMirrorReachable"`
	RecommendChinaMirror  bool                `json:"recommendChinaMirror"`
	DetectedGitBashPath   string              `json:"detectedGitBashPath,omitempty"`
	Conflicts             []envConflictItem   `json:"conflicts,omitempty"`
	IgnoredConflicts      []envConflictItem   `json:"ignoredConflicts,omitempty"`
	Checks                []doctorCheckItem   `json:"checks"`
	ErrorCount            int                 `json:"errorCount"`
	WarnCount             int                 `json:"warnCount"`
	SafeFixCount          int                 `json:"safeFixCount"`
}

type recommendedInstallPlan struct {
	TargetID    string
	InstallCmd  string
	UpgradeCmd  string
	VerifyCmd   string
	DownloadURL string
	StoreURL    string
	IsDesktop   bool
	UsesMirror  bool
}

type doctorEnvMutationResult struct {
	Summary    string
	TargetPath string
	BackupPath string
	Changed    bool
}

type doctorPathUpdateResult struct {
	Dir        string
	BackupPath string
	Changed    bool
}

type doctorWinEnvSnapshot struct {
	userVals    map[string]string
	machineVals map[string]string
	isAdmin     bool
	loaded      bool
}

type doctorPSPolicySources struct {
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

type doctorPSPolicyState struct {
	EffectivePolicy string
	EffectiveScope  string
	WinPSPolicy     string
	WinPSScope      string
	PwshInstalled   bool
	PwshPolicy      string
	PwshScope       string
	LockedByGPO     bool
	LockedByProcess bool
	BlocksScripts   bool
}

type doctorPSPolicySnapshotPayload struct {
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

type doctorEnvSnapshotPayload struct {
	Timestamp time.Time                `json:"timestamp"`
	Summary   string                   `json:"summary"`
	Scope     string                   `json:"scope"`
	Entries   []doctorEnvSnapshotEntry `json:"entries"`
}

type doctorEnvSnapshotEntry struct {
	Scope   doctorEnvScope `json:"scope"`
	Name    string         `json:"name"`
	Existed bool           `json:"existed"`
	Value   string         `json:"value"`
	RegType string         `json:"regType"`
}

type doctorConflictRule struct {
	targets      []string
	reason       string
	isPreference bool
}

var doctorConflictAllowlist = map[string]doctorConflictRule{
	"ANTHROPIC_API_KEY":                        {targets: []string{"claude", "claude_desktop", "vscode_claude", "opencode", "opencode_desktop", "goose", "goose_desktop", "crush", "pi", "omp", "kimi", "claurst", "claw_code", "mimo_code", "mimo_desktop", "trae_cli", "gptme", "jcode", "ante", "openharness", "universal"}, reason: "dual_auth_401"},
	"ANTHROPIC_AUTH_TOKEN":                     {targets: []string{"claude", "claude_desktop", "vscode_claude", "claurst", "claw_code", "universal"}, reason: "override_config"},
	"ANTHROPIC_BASE_URL":                       {targets: []string{"claude", "claude_desktop", "vscode_claude", "opencode", "opencode_desktop", "goose", "goose_desktop", "crush", "pi", "omp", "kimi", "claurst", "claw_code", "mimo_code", "mimo_desktop", "trae_cli", "gptme", "jcode", "ante", "openharness", "universal"}, reason: "override_config"},
	"ANTHROPIC_MODEL":                          {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_SMALL_FAST_MODEL":               {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_DEFAULT_SONNET_MODEL":           {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_DEFAULT_OPUS_MODEL":             {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"ANTHROPIC_DEFAULT_HAIKU_MODEL":            {targets: []string{"claude", "vscode_claude", "universal"}, reason: "override_config"},
	"API_TIMEOUT_MS":                           {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	"CLAUDE_CODE_DISABLE_1M_CONTEXT":           {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	"CLAUDE_CODE_MAX_OUTPUT_TOKENS":            {targets: []string{"claude", "vscode_claude", "universal"}, reason: "user_preference", isPreference: true},
	"OPENAI_API_KEY":                           {targets: []string{"codex", "codex_desktop", "every_code", "opencode", "opencode_desktop", "qwen_code", "aider", "goose", "goose_desktop", "forge", "crush", "pi", "omp", "kimi", "openhands", "openinterpreter", "cline_cli", "kilo_cli", "mimo_code", "mimo_desktop", "mistral_vibe", "trae_cli", "gptme", "nanocoder", "jcode", "codewhale", "ante", "openharness", "zeroclaw", "zeroclaw_desktop", "picoclaw", "nanobot", "letta_code", "universal"}, reason: "override_config"},
	"OPENAI_BASE_URL":                          {targets: []string{"codex", "codex_desktop", "every_code", "opencode", "opencode_desktop", "qwen_code", "aider", "goose", "goose_desktop", "forge", "crush", "pi", "omp", "kimi", "openhands", "openinterpreter", "cline_cli", "kilo_cli", "mimo_code", "mimo_desktop", "mistral_vibe", "trae_cli", "gptme", "nanocoder", "jcode", "codewhale", "ante", "openharness", "zeroclaw", "zeroclaw_desktop", "picoclaw", "nanobot", "letta_code", "universal"}, reason: "override_config"},
	"OPENAI_API_BASE":                          {targets: []string{"codex", "codex_desktop", "every_code", "aider", "universal"}, reason: "override_config"},
	"NEXUS_OAI_KEY":                            {targets: []string{"codex", "codex_desktop", "universal"}, reason: "stale_proxy_key"},
	"CRS_OAI_KEY":                              {targets: []string{"codex", "codex_desktop", "universal"}, reason: "stale_proxy_key"},
	"GEMINI_API_KEY":                           {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "override_config"},
	"GOOGLE_API_KEY":                           {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "dual_auth_401"},
	"GOOGLE_GEMINI_BASE_URL":                   {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "override_config"},
	"GEMINI_MODEL":                             {targets: []string{"gemini", "antigravity", "antigravity_cli", "universal"}, reason: "override_config"},
	"XAI_API_KEY":                              {targets: []string{"grokbuild"}, reason: "override_config"},
	"XAI_BASE_URL":                             {targets: []string{"grokbuild"}, reason: "override_config"},
}

func filterIgnoredEnvConflicts(items []envConflictItem, ignored []string) (active, ignoredItems []envConflictItem) {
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

func doctorContainsTarget(targets []string, want string) bool {
	for _, t := range targets {
		if t == want {
			return true
		}
	}
	return false
}

func doctorIsSensitiveEnvName(name string) bool {
	u := strings.ToUpper(strings.TrimSpace(name))
	if u == "" {
		return false
	}
	for _, kw := range []string{"API_KEY", "SECRET", "TOKEN", "PASSWORD", "PASSWD", "CREDENTIAL", "PRIVATE_KEY", "COOKIE", "ACCESS_KEY"} {
		if strings.Contains(u, kw) {
			return true
		}
	}
	return strings.HasSuffix(u, "_KEY") || strings.HasSuffix(u, "_AUTH") || strings.HasSuffix(u, "_PWD")
}

func doctorMaskEnvValue(val string) string {
	s := strings.TrimSpace(val)
	if len(s) <= 6 {
		return "••••••"
	}
	return s[:3] + "••••••••" + s[len(s)-3:]
}

func runQuickstartDoctor(ctx context.Context, targetID string, env envscan.Environment, probeNetwork bool, ignoredEnvVars []string) doctorReport {
	if ctx == nil {
		ctx = context.Background()
	}
	target := strings.ToLower(strings.TrimSpace(targetID))
	if target == "" {
		target = "claude"
	}
	isWindows := env.Kind == envscan.KindWindows || (env.Kind == "" && runtime.GOOS == "windows")

	dr := doctorReport{
		TargetID:  target,
		Env:       env,
		CheckedAt: time.Now(),
	}

	needGitBash := isWindows && (target == "claude" || target == "vscode_claude" || target == "universal")
	minNode := doctorRequiredNodeVersion(target)
	needUV := doctorRequiredUV(target)

	// 并行执行所有彼此独立的注册表、子进程与网络探测，并将 Windows 环境变量注册表读取收敛为单次快照
	var (
		wg            sync.WaitGroup
		psState       doctorPSPolicyState
		winEnvSnap    doctorWinEnvSnapshot
		gitInstalled  bool
		gitVersion    string
		bashPath      string
		nodeInstalled bool
		nodeVersion   string
		uvInstalled   bool
		uvVer         string
		claudeOK      bool
		mirrorOK      bool
		hasProxy      bool
	)

	if isWindows {
		wg.Add(2)
		go func() {
			defer wg.Done()
			psState = inspectDoctorPSExecutionPolicy(ctx)
		}()
		go func() {
			defer wg.Done()
			winEnvSnap = loadDoctorWinEnvSnapshot()
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		gitInstalled, gitVersion = probeDoctorToolVersion(ctx, env, "git", "--version")
	}()

	if needGitBash {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bashPath = locateDoctorGitBash(env)
		}()
	}

	if minNode != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			nodeInstalled, nodeVersion = probeDoctorToolVersion(ctx, env, "node", "-v")
		}()
	}

	if needUV {
		wg.Add(1)
		go func() {
			defer wg.Done()
			uvInstalled, uvVer = probeDoctorToolVersion(ctx, env, "uv", "--version")
		}()
	}

	if probeNetwork {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claudeOK, mirrorOK = probeDoctorInstallNetwork(ctx)
			hasProxy = netproxy.DetectProxyConfig().EffectiveProxy != ""
		}()
	}

	wg.Wait()

	// 1. PowerShell ExecutionPolicy（Windows 专属）
	if isWindows {
		if psState.EffectivePolicy != "" {
			dr.PSExecutionPolicy = psState.EffectivePolicy
			if psState.BlocksScripts {
				switch {
				case psState.LockedByGPO:
					dr.Checks = append(dr.Checks, doctorCheckItem{
						ID:       "ps_policy",
						Severity: doctorError,
						Title:    i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
						Detail:   i18n.Tf("t_doctor_ps_policy_gpo_locked", i18n.Args{"policy": psState.EffectivePolicy, "scope": psState.EffectiveScope}),
					})
				case psState.LockedByProcess:
					dr.Checks = append(dr.Checks, doctorCheckItem{
						ID:       "ps_policy",
						Severity: doctorError,
						Title:    i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
						Detail:   i18n.Tf("t_doctor_ps_policy_process_locked", i18n.Args{"policy": psState.EffectivePolicy}),
					})
				default:
					dr.Checks = append(dr.Checks, doctorCheckItem{
						ID:          "ps_policy",
						Severity:    doctorError,
						Title:       i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
						Detail:      i18n.Tf("t_doctor_ps_policy_restricted", i18n.Args{"policy": psState.EffectivePolicy}),
						FixKind:     fixPSExecutionPolicy,
						FixLabel:    i18n.Lookup("t_doctor_fix_ps_policy_btn", "Set RemoteSigned"),
						SafeAutoFix: true,
					})
				}
			} else {
				dr.Checks = append(dr.Checks, doctorCheckItem{
					ID:       "ps_policy",
					Severity: doctorOK,
					Title:    i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"),
					Detail:   i18n.Tf("t_doctor_ps_policy_ok", i18n.Args{"policy": psState.EffectivePolicy}),
				})
			}
		}
	}

	// 2. 遗留冲突环境变量扫描（共享单次 Windows 注册表快照）
	if isWindows {
		rawConflicts := scanDoctorWinEnvConflictsFromSnapshot(target, winEnvSnap)
		conflicts, ignoredItems := filterIgnoredEnvConflicts(rawConflicts, ignoredEnvVars)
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
				if c.Scope == doctorScopeUser {
					anyBlockUser = true
				}
			}
			if len(blockNames) > 0 {
				dr.Checks = append(dr.Checks, doctorCheckItem{
					ID:          "env_conflicts",
					Severity:    doctorError,
					Title:       i18n.Lookup("t_doctor_env_conflicts_title", "Conflicting Legacy Environment Variables"),
					Detail:      i18n.Tf("t_doctor_env_conflicts_found", i18n.Args{"count": len(blockNames), "names": strings.Join(blockNames, ", ")}),
					FixKind:     fixCleanEnvConflicts,
					FixLabel:    i18n.Lookup("t_doctor_fix_clean_env_btn", "Backup & Clean"),
					RequiresUAC: anyBlockUAC,
					SafeAutoFix: anyBlockUser && !anyBlockUAC,
				})
			} else {
				dr.Checks = append(dr.Checks, doctorCheckItem{
					ID:       "env_conflicts",
					Severity: doctorWarn,
					Title:    i18n.Lookup("t_doctor_env_conflicts_title", "Conflicting Legacy Environment Variables"),
					Detail:   i18n.Tf("t_doctor_env_prefs_found", i18n.Args{"count": len(prefNames), "names": strings.Join(prefNames, ", ")}),
				})
			}
		} else {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "env_conflicts",
				Severity: doctorOK,
				Title:    i18n.Lookup("t_doctor_env_conflicts_title", "Conflicting Legacy Environment Variables"),
				Detail:   i18n.Lookup("t_doctor_env_conflicts_ok", "No conflicting AI API environment variables found"),
			})
		}
	}

	// 3. Git 与 Git Bash 体检
	if !gitInstalled {
		sev := doctorWarn
		if needGitBash {
			sev = doctorError
		}
		installCmd := "winget install Git.Git"
		if !isWindows {
			installCmd = "sudo apt-get update && sudo apt-get install -y git"
		}
		dr.Checks = append(dr.Checks, doctorCheckItem{
			ID:       "git",
			Severity: sev,
			Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
			Detail:   i18n.Lookup("t_doctor_git_missing", "Git for Windows is not installed"),
			FixKind:  fixRunCommand,
			FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
			FixArg:   installCmd,
		})
	} else if isWindows && gitVersion != "" {
		if okVer, valid := satisfiesDoctorMinVersion(gitVersion, "2.40.0"); valid && !okVer {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "git",
				Severity: doctorWarn,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Tf("t_doctor_git_too_old", i18n.Args{"version": gitVersion}),
				FixKind:  fixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Upgrade in Terminal"),
				FixArg:   "winget upgrade Git.Git",
			})
		} else {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "git",
				Severity: doctorOK,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Tf("t_doctor_git_ok", i18n.Args{"version": gitVersion}),
			})
		}
	}

	if needGitBash {
		dr.DetectedGitBashPath = bashPath
		curEnvBash := readDoctorWinEnvVarFromSnapshot("CLAUDE_CODE_GIT_BASH_PATH", winEnvSnap)
		if bashPath == "" {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "git_bash",
				Severity: doctorError,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Lookup("t_doctor_git_bash_missing", "Git Bash (bash.exe) not found"),
				FixKind:  fixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
				FixArg:   "winget install Git.Git",
			})
		} else if curEnvBash == "" || !doctorFileExists(curEnvBash) {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:          "git_bash",
				Severity:    doctorWarn,
				Title:       i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:      i18n.Tf("t_doctor_git_bash_env_missing", i18n.Args{"path": bashPath}),
				FixKind:     fixSetGitBashPath,
				FixLabel:    i18n.Lookup("t_doctor_fix_git_bash_btn", "Set Git Bash Env"),
				FixArg:      bashPath,
				SafeAutoFix: true,
			})
		} else {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "git_bash",
				Severity: doctorOK,
				Title:    i18n.Lookup("t_doctor_git_title", "Git & Git Bash"),
				Detail:   i18n.Tf("t_doctor_git_bash_ok", i18n.Args{"path": curEnvBash}),
			})
		}
	}

	// 4. Node.js 版本检查
	if minNode != "" {
		nodeInstallCmd := "winget install OpenJS.NodeJS.LTS"
		if !isWindows {
			nodeInstallCmd = "curl -fsSL https://fnm.vercel.app/install | bash && fnm install --lts"
		}
		if !nodeInstalled {
			sev := doctorError
			if target == "claude" || target == "codex_desktop" || target == "claude_desktop" {
				sev = doctorWarn
			}
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "node",
				Severity: sev,
				Title:    i18n.Lookup("t_doctor_node_title", "Node.js & npm Runtime"),
				Detail:   i18n.Tf("t_doctor_node_missing", i18n.Args{"min": doctorShortMinVersion(minNode)}),
				FixKind:  fixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
				FixArg:   nodeInstallCmd,
			})
		} else if okVer, valid := satisfiesDoctorMinVersion(nodeVersion, minNode); valid && !okVer {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "node",
				Severity: doctorWarn,
				Title:    i18n.Lookup("t_doctor_node_title", "Node.js & npm Runtime"),
				Detail:   i18n.Tf("t_doctor_node_too_old", i18n.Args{"version": nodeVersion, "min": doctorShortMinVersion(minNode)}),
				FixKind:  fixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Upgrade in Terminal"),
				FixArg:   nodeInstallCmd,
			})
		} else {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "node",
				Severity: doctorOK,
				Title:    i18n.Lookup("t_doctor_node_title", "Node.js & npm Runtime"),
				Detail:   i18n.Tf("t_doctor_node_ok", i18n.Args{"version": nodeVersion}),
			})
		}
	}

	// 4b. uv 依赖检查
	if needUV {
		uvInstallCmd := "irm https://astral.sh/uv/install.ps1 | iex"
		if !isWindows {
			uvInstallCmd = "curl -LsSf https://astral.sh/uv/install.sh | sh"
		}
		if !uvInstalled {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "uv",
				Severity: doctorError,
				Title:    i18n.Lookup("t_doctor_uv_title", "uv Python Tool Manager"),
				Detail:   i18n.Lookup("t_doctor_uv_missing", "uv is required to install and run this client"),
				FixKind:  fixRunCommand,
				FixLabel: i18n.Lookup("t_doctor_fix_install_btn", "Install in Terminal"),
				FixArg:   uvInstallCmd,
			})
		} else {
			ver := strings.TrimSpace(uvVer)
			if ver == "" {
				ver = "installed"
			}
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "uv",
				Severity: doctorOK,
				Title:    i18n.Lookup("t_doctor_uv_title", "uv Python Tool Manager"),
				Detail:   i18n.Tf("t_doctor_uv_ok", i18n.Args{"version": ver}),
			})
		}
	}

	// 5. CLI PATH 卫生检查（共享单次 Windows 注册表快照）
	if isWindows {
		missingDirs := detectDoctorMissingUserPathDirsFromSnapshot(env, winEnvSnap)
		if len(missingDirs) > 0 {
			for _, item := range missingDirs {
				dr.Checks = append(dr.Checks, doctorCheckItem{
					ID:          "path_" + item.id,
					Severity:    doctorWarn,
					Title:       i18n.Lookup("t_doctor_path_title", "CLI PATH Hygiene"),
					Detail:      i18n.Tf("t_doctor_path_missing", i18n.Args{"dir": item.dir}),
					FixKind:     fixAppendUserPath,
					FixLabel:    i18n.Lookup("t_doctor_fix_append_path_btn", "Add to User PATH"),
					FixArg:      item.dir,
					SafeAutoFix: true,
				})
			}
		} else {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "path_hygiene",
				Severity: doctorOK,
				Title:    i18n.Lookup("t_doctor_path_title", "CLI PATH Hygiene"),
				Detail:   i18n.Lookup("t_doctor_path_ok", "CLI bin directories are properly exposed in PATH"),
			})
		}
	}

	// 6. 下载网络可达性与国内镜像策略
	if probeNetwork {
		dr.DirectClaudeReachable = claudeOK
		dr.NpmMirrorReachable = mirrorOK
		dr.RecommendChinaMirror = decideDoctorChinaMirror(claudeOK, mirrorOK, i18n.PreferChineseRegion(i18n.Active()), hasProxy)
		if dr.RecommendChinaMirror {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:          "network_mirror",
				Severity:    doctorWarn,
				Title:       i18n.Lookup("t_doctor_network_title", "Download Network & Mirror Strategy"),
				Detail:      i18n.Tf("t_doctor_network_china_mirror", i18n.Args{"url": "https://registry.npmmirror.com/"}),
				FixKind:     fixSwitchNpmMirror,
				FixLabel:    i18n.Lookup("t_doctor_fix_switch_mirror_btn", "Use China Mirror"),
				FixArg:      "https://registry.npmmirror.com/",
				SafeAutoFix: true,
			})
		} else if claudeOK {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "network_mirror",
				Severity: doctorOK,
				Title:    i18n.Lookup("t_doctor_network_title", "Download Network & Mirror Strategy"),
				Detail:   i18n.Lookup("t_doctor_network_direct_ok", "Direct official endpoints reachable"),
			})
		} else {
			dr.Checks = append(dr.Checks, doctorCheckItem{
				ID:       "network_mirror",
				Severity: doctorWarn,
				Title:    i18n.Lookup("t_doctor_network_title", "Download Network & Mirror Strategy"),
				Detail:   i18n.Lookup("t_doctor_network_offline", "Could not reach official installer or npmmirror"),
			})
		}
	}

	for _, c := range dr.Checks {
		switch c.Severity {
		case doctorError:
			dr.ErrorCount++
		case doctorWarn:
			dr.WarnCount++
		}
		if c.SafeAutoFix && c.FixKind != fixNone {
			dr.SafeFixCount++
		}
	}
	return dr
}

func decideDoctorChinaMirror(directClaudeOK, npmMirrorOK, preferCNRegion, hasProxy bool) bool {
	if !directClaudeOK && npmMirrorOK {
		return true
	}
	if preferCNRegion && !hasProxy && !directClaudeOK {
		return true
	}
	return false
}

func probeDoctorInstallNetwork(ctx context.Context) (claudeOK, npmMirrorOK bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 2800*time.Millisecond)
	defer cancel()

	client := &http.Client{Timeout: 2500 * time.Millisecond}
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

var doctorSemverRe = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

func extractDoctorVersion(raw string) string {
	m := doctorSemverRe.FindString(raw)
	return strings.TrimSpace(m)
}

func satisfiesDoctorMinVersion(cur, minVer string) (ok bool, valid bool) {
	c := doctorSemverRe.FindStringSubmatch(cur)
	m := doctorSemverRe.FindStringSubmatch(minVer)
	if len(c) < 3 || len(m) < 3 {
		return false, false
	}
	parse := func(s string) int {
		v, _ := strconv.Atoi(s)
		return v
	}
	cParts := [3]int{parse(c[1]), parse(c[2]), parse(c[3])}
	mParts := [3]int{parse(m[1]), parse(m[2]), parse(m[3])}
	for i := 0; i < 3; i++ {
		if cParts[i] != mParts[i] {
			return cParts[i] > mParts[i], true
		}
	}
	return true, true
}

func doctorShortMinVersion(minVer string) string {
	parts := strings.Split(strings.TrimSpace(minVer), ".")
	if len(parts) >= 2 && parts[1] == "0" {
		return parts[0]
	}
	return minVer
}

func probeDoctorToolVersion(ctx context.Context, env envscan.Environment, bin, flag string) (bool, string) {
	if env.Kind == envscan.KindWSL && strings.TrimSpace(env.Distro) != "" {
		cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, "wsl.exe", "-d", env.Distro, "--", "sh", "-lc", bin+" "+flag)
		hideDoctorCmdWindow(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return false, ""
		}
		return true, extractDoctorVersion(string(out))
	}
	p, err := exec.LookPath(bin)
	if err != nil || strings.TrimSpace(p) == "" {
		return false, ""
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, p, flag)
	hideDoctorCmdWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return true, ""
	}
	return true, extractDoctorVersion(string(out))
}

func setDoctorNpmRegistry(ctx context.Context, env envscan.Environment, registryURL string) error {
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if env.Kind == envscan.KindWSL && strings.TrimSpace(env.Distro) != "" {
		cmd := exec.CommandContext(cctx, "wsl.exe", "-d", env.Distro, "--", "npm", "config", "set", "registry", registryURL)
		hideDoctorCmdWindow(cmd)
		return cmd.Run()
	}
	cmd := exec.CommandContext(cctx, "npm", "config", "set", "registry", registryURL)
	hideDoctorCmdWindow(cmd)
	return cmd.Run()
}

func normalizeDoctorPSPolicy(raw string) (string, bool) {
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

func resolveDoctorPSExecutionPolicy(src doctorPSPolicySources) doctorPSPolicyState {
	valid := func(raw string) (string, bool) {
		p, ok := normalizeDoctorPSPolicy(raw)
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
	state := doctorPSPolicyState{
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

func parseDoctorPwshConfigPolicy(raw []byte) string {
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
				if p, valid := normalizeDoctorPSPolicy(s); valid && p != "Undefined" && p != "Default" {
					return p
				}
			}
		}
	}
	return ""
}

func saveDoctorPSPolicySnapshot(snapDir string, payload doctorPSPolicySnapshotPayload) (string, error) {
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

func saveDoctorEnvSnapshot(snapDir string, payload doctorEnvSnapshotPayload) (string, error) {
	if payload.Timestamp.IsZero() {
		payload.Timestamp = time.Now().UTC()
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	meta, err := appcfg.CreateRawSnapshotBytes(snapDir, "windows_env", `HKCU\Environment`, ".envsnap.json", raw, 30)
	if err != nil {
		return "", err
	}
	return meta.SnapPath, nil
}

func sortDoctorConflicts(out []envConflictItem) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsPreference != out[j].IsPreference {
			return !out[i].IsPreference
		}
		if out[i].Scope != out[j].Scope {
			return out[i].Scope == doctorScopeUser
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
}

func doctorRequiredUV(target string) bool {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "kimi", "aider", "openhands", "openinterpreter",
		"mistral_vibe", "trae_cli", "gptme", "openharness", "nanobot":
		return true
	default:
		return false
	}
}

func doctorRequiredNodeVersion(target string) string {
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

func doctorFileExists(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return false
	}
	info, err := os.Stat(filepath.Clean(s))
	return err == nil && !info.IsDir()
}

type doctorMissingPathDir struct {
	id  string
	dir string
}

// buildRecommendedInstallPlan 根据目标客户端、运行环境与国内镜像策略生成最佳安装方案（覆盖全部内置目标客户端）
func buildRecommendedInstallPlan(targetID string, env envscan.Environment, preferChinaMirror bool) recommendedInstallPlan {
	target := strings.ToLower(strings.TrimSpace(targetID))
	isWin := env.Kind == envscan.KindWindows || (env.Kind == "" && runtime.GOOS == "windows")
	mirrorFlag := ""
	if preferChinaMirror {
		mirrorFlag = " --registry=https://registry.npmmirror.com"
	}

	switch target {
	case "claude":
		if preferChinaMirror {
			return recommendedInstallPlan{
				TargetID:    "claude",
				InstallCmd:  "npm install -g @anthropic-ai/claude-code" + mirrorFlag,
				UpgradeCmd:  "npm install -g @anthropic-ai/claude-code@latest" + mirrorFlag,
				VerifyCmd:   "claude --version",
				DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
				UsesMirror:  true,
			}
		}
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "claude",
				InstallCmd:  "irm https://claude.ai/install.ps1 | iex",
				UpgradeCmd:  "claude update",
				VerifyCmd:   "claude --version",
				DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "claude",
			InstallCmd:  "curl -fsSL https://claude.ai/install.sh | bash",
			UpgradeCmd:  "claude update",
			VerifyCmd:   "claude --version",
			DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
		}
	case "codex":
		return recommendedInstallPlan{
			TargetID:    "codex",
			InstallCmd:  "npm install -g @openai/codex" + mirrorFlag,
			UpgradeCmd:  "npm install -g @openai/codex@latest" + mirrorFlag,
			VerifyCmd:   "codex --version",
			DownloadURL: "https://developers.openai.com/codex/cli",
			UsesMirror:  preferChinaMirror,
		}
	case "codex_desktop":
		return recommendedInstallPlan{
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
		return recommendedInstallPlan{
			TargetID:    "claude_desktop",
			InstallCmd:  cmd,
			UpgradeCmd:  "winget upgrade Anthropic.Claude",
			DownloadURL: "https://claude.ai/download",
			IsDesktop:   true,
		}
	case "gemini":
		return recommendedInstallPlan{
			TargetID:    "gemini",
			InstallCmd:  "npm install -g @google/gemini-cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @google/gemini-cli@latest" + mirrorFlag,
			VerifyCmd:   "gemini --version",
			DownloadURL: "https://geminicli.com/docs",
			UsesMirror:  preferChinaMirror,
		}
	case "opencode":
		return recommendedInstallPlan{
			TargetID:    "opencode",
			InstallCmd:  "npm install -g @opencode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @opencode/cli@latest" + mirrorFlag,
			VerifyCmd:   "opencode --version",
			DownloadURL: "https://opencode.ai/docs",
			UsesMirror:  preferChinaMirror,
		}
	case "opencode_desktop":
		return recommendedInstallPlan{
			TargetID:    "opencode_desktop",
			DownloadURL: "https://opencode.ai/download",
			IsDesktop:   true,
		}
	case "grokbuild":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "grokbuild",
				InstallCmd:  "irm https://x.ai/cli/install.ps1 | iex",
				VerifyCmd:   "grok --version",
				DownloadURL: "https://docs.x.ai",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "grokbuild",
			InstallCmd:  "curl -fsSL https://x.ai/cli/install.sh | bash",
			VerifyCmd:   "grok --version",
			DownloadURL: "https://docs.x.ai",
		}
	case "antigravity", "antigravity_cli":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "antigravity_cli",
				InstallCmd:  "irm https://antigravity.google/cli/install.ps1 | iex",
				VerifyCmd:   "agy --version",
				DownloadURL: "https://antigravity.google/docs/install?tab=cli",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "antigravity_cli",
			InstallCmd:  "curl -fsSL https://antigravity.google/cli/install.sh | bash",
			VerifyCmd:   "agy --version",
			DownloadURL: "https://antigravity.google/docs/install?tab=cli",
		}
	case "droid":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "droid",
				InstallCmd:  "irm https://app.factory.ai/cli/windows | iex",
				VerifyCmd:   "droid --version",
				DownloadURL: "https://www.factory.ai/",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "droid",
			InstallCmd:  "curl -fsSL https://app.factory.ai/cli | sh",
			VerifyCmd:   "droid --version",
			DownloadURL: "https://www.factory.ai/",
		}
	case "pi":
		return recommendedInstallPlan{
			TargetID:    "pi",
			InstallCmd:  "npm install -g @mariozechner/pi-coding-agent" + mirrorFlag,
			UpgradeCmd:  "npm install -g @mariozechner/pi-coding-agent@latest" + mirrorFlag,
			VerifyCmd:   "pi --version",
			DownloadURL: "https://pi.dev/docs/latest/models",
			UsesMirror:  preferChinaMirror,
		}
	case "omp":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "omp",
				InstallCmd:  "irm https://omp.sh/install.ps1 | iex",
				VerifyCmd:   "omp --version",
				DownloadURL: "https://github.com/can1357/oh-my-pi",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "omp",
			InstallCmd:  "curl -fsSL https://omp.sh/install | sh",
			VerifyCmd:   "omp --version",
			DownloadURL: "https://github.com/can1357/oh-my-pi",
		}
	case "kimi":
		return recommendedInstallPlan{
			TargetID:    "kimi",
			InstallCmd:  "uv tool install --python 3.13 kimi-cli",
			UpgradeCmd:  "uv tool upgrade kimi-cli",
			VerifyCmd:   "kimi --version",
			DownloadURL: "https://moonshotai.github.io/kimi-cli/zh/",
		}
	case "qwen_code":
		return recommendedInstallPlan{
			TargetID:    "qwen_code",
			InstallCmd:  "npm install -g @qwen-code/qwen-code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @qwen-code/qwen-code@latest" + mirrorFlag,
			VerifyCmd:   "qwen --version",
			DownloadURL: "https://github.com/QwenLM/qwen-code",
			UsesMirror:  preferChinaMirror,
		}
	case "copilot":
		return recommendedInstallPlan{
			TargetID:    "copilot",
			InstallCmd:  "npm install -g @github/copilot" + mirrorFlag,
			UpgradeCmd:  "npm install -g @github/copilot@latest" + mirrorFlag,
			VerifyCmd:   "copilot --version",
			DownloadURL: "https://docs.github.com/en/copilot/how-tos/copilot-cli/customize-copilot/use-byok-models",
			UsesMirror:  preferChinaMirror,
		}
	case "codebuddy":
		return recommendedInstallPlan{
			TargetID:    "codebuddy",
			InstallCmd:  "npm install -g @tencent-ai/codebuddy-code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @tencent-ai/codebuddy-code@latest" + mirrorFlag,
			VerifyCmd:   "codebuddy --version",
			DownloadURL: "https://www.codebuddy.ai/docs/zh/cli/models",
			UsesMirror:  preferChinaMirror,
		}
	case "crush":
		return recommendedInstallPlan{
			TargetID:    "crush",
			InstallCmd:  "npm install -g @charmland/crush" + mirrorFlag,
			UpgradeCmd:  "npm install -g @charmland/crush@latest" + mirrorFlag,
			VerifyCmd:   "crush --version",
			DownloadURL: "https://github.com/charmbracelet/crush",
			UsesMirror:  preferChinaMirror,
		}
	case "goose":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "goose",
				InstallCmd:  "irm https://github.com/block/goose/releases/download/stable/download_cli.ps1 | iex",
				VerifyCmd:   "goose --version",
				DownloadURL: "https://goose-docs.ai/",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "goose",
			InstallCmd:  "curl -fsSL https://github.com/block/goose/releases/download/stable/download_cli.sh | bash",
			VerifyCmd:   "goose --version",
			DownloadURL: "https://goose-docs.ai/",
		}
	case "goose_desktop":
		return recommendedInstallPlan{
			TargetID:    "goose_desktop",
			DownloadURL: "https://block.github.io/goose/docs/getting-started/installation",
			IsDesktop:   true,
		}
	case "aider":
		return recommendedInstallPlan{
			TargetID:    "aider",
			InstallCmd:  "uv tool install aider-chat",
			UpgradeCmd:  "uv tool upgrade aider-chat",
			VerifyCmd:   "aider --version",
			DownloadURL: "https://aider.chat/docs/install.html",
		}
	case "forge":
		return recommendedInstallPlan{
			TargetID:    "forge",
			InstallCmd:  "npm install -g forgecode" + mirrorFlag,
			UpgradeCmd:  "npm install -g forgecode@latest" + mirrorFlag,
			VerifyCmd:   "forge --version",
			DownloadURL: "https://forgecode.dev/docs/",
			UsesMirror:  preferChinaMirror,
		}
	case "kode":
		return recommendedInstallPlan{
			TargetID:    "kode",
			InstallCmd:  "npm install -g @shareai-lab/kode" + mirrorFlag,
			UpgradeCmd:  "npm install -g @shareai-lab/kode@latest" + mirrorFlag,
			VerifyCmd:   "kode --version",
			DownloadURL: "https://github.com/shareAI-lab/Kode-CLI",
			UsesMirror:  preferChinaMirror,
		}
	case "mcode":
		return recommendedInstallPlan{
			TargetID:    "mcode",
			InstallCmd:  "npm install -g @minimax/mcode" + mirrorFlag,
			UpgradeCmd:  "npm install -g @minimax/mcode@latest" + mirrorFlag,
			VerifyCmd:   "mcode --version",
			DownloadURL: "https://www.minimaxi.com",
			UsesMirror:  preferChinaMirror,
		}
	case "openhands":
		return recommendedInstallPlan{
			TargetID:    "openhands",
			InstallCmd:  "uv tool install openhands-ai",
			UpgradeCmd:  "uv tool upgrade openhands-ai",
			VerifyCmd:   "openhands --version",
			DownloadURL: "https://docs.openhands.dev/openhands/usage/settings/llm-settings",
		}
	case "openinterpreter":
		return recommendedInstallPlan{
			TargetID:    "openinterpreter",
			InstallCmd:  "uv tool install open-interpreter",
			UpgradeCmd:  "uv tool upgrade open-interpreter",
			VerifyCmd:   "interpreter --version",
			DownloadURL: "https://github.com/openinterpreter/openinterpreter",
		}
	case "openclaw":
		return recommendedInstallPlan{
			TargetID:    "openclaw",
			InstallCmd:  "npm install -g openclaw" + mirrorFlag,
			UpgradeCmd:  "npm install -g openclaw@latest" + mirrorFlag,
			VerifyCmd:   "openclaw --version",
			DownloadURL: "https://docs.openclaw.ai",
			UsesMirror:  preferChinaMirror,
		}
	case "openclaw_desktop":
		return recommendedInstallPlan{
			TargetID:    "openclaw_desktop",
			DownloadURL: "https://docs.openclaw.ai",
			IsDesktop:   true,
		}
	case "dsh":
		return recommendedInstallPlan{
			TargetID:    "dsh",
			InstallCmd:  "npm install -g @deepseek-ai/dsh" + mirrorFlag,
			UpgradeCmd:  "npm install -g @deepseek-ai/dsh@latest" + mirrorFlag,
			VerifyCmd:   "dsh --version",
			DownloadURL: "https://github.com/deepseek-ai/deepseek-harness",
			UsesMirror:  preferChinaMirror,
		}
	case "hermes":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "hermes",
				InstallCmd:  "irm https://hermes-agent.nousresearch.com/install.ps1 | iex",
				VerifyCmd:   "hermes --version",
				DownloadURL: "https://hermes-agent.nousresearch.com/docs/integrations/providers",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "hermes",
			InstallCmd:  "curl -fsSL https://hermes-agent.nousresearch.com/install.sh | bash",
			VerifyCmd:   "hermes --version",
			DownloadURL: "https://hermes-agent.nousresearch.com/docs/integrations/providers",
		}
	case "workbuddy":
		return recommendedInstallPlan{
			TargetID:    "workbuddy",
			DownloadURL: "https://www.codebuddy.cn/docs/workbuddy/From-Beginner-to-Expert-Guide/Function-Description/Model",
			IsDesktop:   true,
		}
	case "zcode":
		return recommendedInstallPlan{
			TargetID:    "zcode",
			DownloadURL: "https://zcode.z.ai/cn/docs/configuration",
			IsDesktop:   true,
		}
	case "zcode_cli":
		return recommendedInstallPlan{
			TargetID:    "zcode_cli",
			VerifyCmd:   "zcode --version",
			DownloadURL: registry.ZCodeCLIQuickstartURL,
		}
	case "warp":
		cmd := ""
		if isWin {
			cmd = "winget install Warp.Warp"
		}
		return recommendedInstallPlan{
			TargetID:    "warp",
			InstallCmd:  cmd,
			DownloadURL: "https://www.warp.dev/download",
			IsDesktop:   true,
		}
	case "dyad":
		return recommendedInstallPlan{
			TargetID:    "dyad",
			DownloadURL: "https://www.dyad.sh",
			IsDesktop:   true,
		}
	case "vscode_claude":
		return recommendedInstallPlan{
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
		return recommendedInstallPlan{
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
		return recommendedInstallPlan{
			TargetID:    "zed",
			InstallCmd:  cmd,
			DownloadURL: "https://zed.dev/download",
			IsDesktop:   true,
		}
	case "cline":
		return recommendedInstallPlan{
			TargetID:    "cline",
			InstallCmd:  "npm install -g cline" + mirrorFlag,
			UpgradeCmd:  "npm install -g cline@latest" + mirrorFlag,
			VerifyCmd:   "cline --version",
			DownloadURL: "https://docs.cline.bot",
			UsesMirror:  preferChinaMirror,
		}
	case "roo":
		return recommendedInstallPlan{
			TargetID:    "roo",
			InstallCmd:  "code --install-extension RooVeterinaryInc.roo-cline",
			DownloadURL: "https://roocodeinc.github.io/Roo-Code/",
			IsDesktop:   true,
		}
	case "kilocode":
		return recommendedInstallPlan{
			TargetID:    "kilocode",
			InstallCmd:  "npm install -g @kilocode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @kilocode/cli@latest" + mirrorFlag,
			VerifyCmd:   "kilo --version",
			DownloadURL: "https://kilo.ai/docs/ai-providers/openai-compatible",
			UsesMirror:  preferChinaMirror,
		}
	case "continue":
		return recommendedInstallPlan{
			TargetID:    "continue",
			InstallCmd:  "npm install -g @continuedev/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @continuedev/cli@latest" + mirrorFlag,
			VerifyCmd:   "cn --version",
			DownloadURL: "https://docs.continue.dev/reference",
			UsesMirror:  preferChinaMirror,
		}
	case "trae", "trae_cn":
		return recommendedInstallPlan{
			TargetID:    "trae_cn",
			DownloadURL: "https://docs.trae.cn/ide_models",
			IsDesktop:   true,
		}
	case "qoder":
		return recommendedInstallPlan{
			TargetID:    "qoder",
			DownloadURL: "https://qoder.com",
			IsDesktop:   true,
		}
	case "jetbrains":
		return recommendedInstallPlan{
			TargetID:    "jetbrains",
			DownloadURL: "https://www.jetbrains.com/help/ai-assistant/use-custom-models.html",
			IsDesktop:   true,
		}
	case "cline_cli":
		return recommendedInstallPlan{
			TargetID:    "cline_cli",
			InstallCmd:  "npm install -g cline" + mirrorFlag,
			UpgradeCmd:  "npm install -g cline@latest" + mirrorFlag,
			VerifyCmd:   "cline --version",
			DownloadURL: "https://docs.cline.bot",
			UsesMirror:  preferChinaMirror,
		}
	case "kilo_cli":
		return recommendedInstallPlan{
			TargetID:    "kilo_cli",
			InstallCmd:  "npm install -g @kilocode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @kilocode/cli@latest" + mirrorFlag,
			VerifyCmd:   "kilo --version",
			DownloadURL: "https://kilo.ai/docs/ai-providers/openai-compatible",
			UsesMirror:  preferChinaMirror,
		}
	case "mimo_code":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "mimo_code",
				InstallCmd:  "irm https://mimo.xiaomi.com/install.ps1 | iex",
				VerifyCmd:   "mimo --version",
				DownloadURL: "https://mimo.xiaomi.com/coder",
			}
		}
		return recommendedInstallPlan{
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
		return recommendedInstallPlan{
			TargetID:    "mimo_desktop",
			DownloadURL: dl,
			IsDesktop:   true,
		}
	case "mistral_vibe":
		return recommendedInstallPlan{
			TargetID:    "mistral_vibe",
			InstallCmd:  "uv tool install --python 3.14 mistral-vibe",
			UpgradeCmd:  "uv tool upgrade mistral-vibe",
			VerifyCmd:   "vibe --version",
			DownloadURL: "https://github.com/mistralai/mistral-vibe",
		}
	case "trae_cli":
		return recommendedInstallPlan{
			TargetID:    "trae_cli",
			InstallCmd:  "uv tool install git+https://github.com/bytedance/trae-agent.git",
			UpgradeCmd:  "uv tool upgrade trae-agent",
			VerifyCmd:   "trae-cli --help",
			DownloadURL: "https://github.com/bytedance/trae-agent",
		}
	case "qoder_cli":
		return recommendedInstallPlan{
			TargetID:    "qoder_cli",
			InstallCmd:  "npm install -g @qoder-ai/qodercli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @qoder-ai/qodercli@latest" + mirrorFlag,
			VerifyCmd:   "qodercli --version",
			DownloadURL: "https://qoder.com",
			UsesMirror:  preferChinaMirror,
		}
	case "amp":
		return recommendedInstallPlan{
			TargetID:    "amp",
			InstallCmd:  "npm install -g @ampcode/cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @ampcode/cli@latest" + mirrorFlag,
			VerifyCmd:   "amp --version",
			DownloadURL: "https://ampcode.com/manual",
			UsesMirror:  preferChinaMirror,
		}
	case "auggie":
		return recommendedInstallPlan{
			TargetID:    "auggie",
			InstallCmd:  "npm install -g @augmentcode/auggie" + mirrorFlag,
			UpgradeCmd:  "npm install -g @augmentcode/auggie@latest" + mirrorFlag,
			VerifyCmd:   "auggie --version",
			DownloadURL: "https://docs.augmentcode.com/cli/overview",
			UsesMirror:  preferChinaMirror,
		}
	case "junie":
		return recommendedInstallPlan{
			TargetID:    "junie",
			InstallCmd:  "npm install -g @jetbrains/junie-cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @jetbrains/junie-cli@latest" + mirrorFlag,
			VerifyCmd:   "junie --version",
			DownloadURL: "https://www.jetbrains.com/junie/",
			UsesMirror:  preferChinaMirror,
		}
	case "every_code":
		return recommendedInstallPlan{
			TargetID:    "every_code",
			InstallCmd:  "npm install -g @just-every/code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @just-every/code@latest" + mirrorFlag,
			VerifyCmd:   "coder --version",
			DownloadURL: "https://github.com/just-every/code",
			UsesMirror:  preferChinaMirror,
		}
	case "gptme":
		return recommendedInstallPlan{
			TargetID:    "gptme",
			InstallCmd:  "uv tool install gptme",
			UpgradeCmd:  "uv tool upgrade gptme",
			VerifyCmd:   "gptme --version",
			DownloadURL: "https://gptme.org/docs/getting-started.html",
		}
	case "nanocoder":
		return recommendedInstallPlan{
			TargetID:    "nanocoder",
			InstallCmd:  "npm install -g @nanocollective/nanocoder" + mirrorFlag,
			UpgradeCmd:  "npm install -g @nanocollective/nanocoder@latest" + mirrorFlag,
			VerifyCmd:   "nanocoder --version",
			DownloadURL: "https://github.com/Nano-Collective/nanocoder",
			UsesMirror:  preferChinaMirror,
		}
	case "jcode":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "jcode",
				InstallCmd:  "irm https://jcode.sh/install.ps1 | iex",
				UpgradeCmd:  "jcode update",
				VerifyCmd:   "jcode --version",
				DownloadURL: "https://jcode.sh",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "jcode",
			InstallCmd:  "curl -fsSL https://jcode.sh/install | bash",
			UpgradeCmd:  "jcode update",
			VerifyCmd:   "jcode --version",
			DownloadURL: "https://jcode.sh",
		}
	case "claurst":
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "claurst",
				InstallCmd:  "irm https://github.com/kuberwastaken/claurst/releases/latest/download/install.ps1 | iex",
				UpgradeCmd:  "claurst upgrade",
				VerifyCmd:   "claurst --version",
				DownloadURL: "https://github.com/kuberwastaken/claurst/releases",
			}
		}
		return recommendedInstallPlan{
			TargetID:    "claurst",
			InstallCmd:  "curl -fsSL https://github.com/kuberwastaken/claurst/releases/latest/download/install.sh | bash",
			UpgradeCmd:  "claurst upgrade",
			VerifyCmd:   "claurst --version",
			DownloadURL: "https://github.com/kuberwastaken/claurst/releases",
		}
	case "claw_code":
		return recommendedInstallPlan{
			TargetID:    "claw_code",
			VerifyCmd:   "claw --version",
			DownloadURL: "https://github.com/ultraworkers/claw-code",
		}
	case "codewhale":
		if preferChinaMirror {
			return recommendedInstallPlan{
				TargetID:    "codewhale",
				InstallCmd:  "npm install -g codewhale" + mirrorFlag,
				UpgradeCmd:  "npm install -g codewhale@latest" + mirrorFlag,
				VerifyCmd:   "codewhale --version",
				DownloadURL: "https://codewhale.net/install",
				UsesMirror:  true,
			}
		}
		if isWin {
			return recommendedInstallPlan{
				TargetID:    "codewhale",
				InstallCmd:  "winget install --id HunterBown.CodeWhale --exact --source winget",
				UpgradeCmd:  "codewhale update",
				VerifyCmd:   "codewhale --version",
				DownloadURL: "https://codewhale.net/install",
			}
		}
		return recommendedInstallPlan{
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
		return recommendedInstallPlan{
			TargetID:    "ante",
			InstallCmd:  cmd,
			UpgradeCmd:  upg,
			VerifyCmd:   "ante --version",
			DownloadURL: "https://github.com/AntigmaLabs/ante/releases",
		}
	case "openharness":
		return recommendedInstallPlan{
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
		return recommendedInstallPlan{
			TargetID:    "zeroclaw",
			InstallCmd:  cmd,
			VerifyCmd:   "zeroclaw --version",
			DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases/latest",
		}
	case "zeroclaw_desktop":
		return recommendedInstallPlan{
			TargetID:    "zeroclaw_desktop",
			DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases/latest",
			IsDesktop:   true,
		}
	case "picoclaw":
		return recommendedInstallPlan{
			TargetID:    "picoclaw",
			VerifyCmd:   "picoclaw --version",
			DownloadURL: "https://picoclaw.io",
		}
	case "nanobot":
		return recommendedInstallPlan{
			TargetID:    "nanobot",
			InstallCmd:  "uv tool install nanobot-ai",
			UpgradeCmd:  "uv tool upgrade nanobot-ai",
			VerifyCmd:   "nanobot --version",
			DownloadURL: "https://github.com/HKUDS/nanobot",
		}
	case "letta_code":
		return recommendedInstallPlan{
			TargetID:    "letta_code",
			InstallCmd:  "npm install -g @letta-ai/letta-code" + mirrorFlag,
			UpgradeCmd:  "npm install -g @letta-ai/letta-code@latest" + mirrorFlag,
			VerifyCmd:   "letta --version",
			DownloadURL: "https://github.com/letta-ai/letta-code",
			UsesMirror:  preferChinaMirror,
		}
	case "chatbox":
		return recommendedInstallPlan{
			TargetID:    "chatbox",
			DownloadURL: "https://chatboxai.app",
			IsDesktop:   true,
		}
	case "cherry_studio":
		return recommendedInstallPlan{
			TargetID:    "cherry_studio",
			DownloadURL: "https://cherryai.com/download",
			IsDesktop:   true,
		}
	case "lobehub":
		return recommendedInstallPlan{
			TargetID:    "lobehub",
			DownloadURL: "https://github.com/lobehub/lobehub/releases",
			IsDesktop:   true,
		}
	case "void":
		return recommendedInstallPlan{
			TargetID:    "void",
			DownloadURL: "https://voideditor.com",
			IsDesktop:   true,
		}
	default: // universal
		return recommendedInstallPlan{
			TargetID:    "universal",
			InstallCmd:  "npm install -g @anthropic-ai/claude-code @openai/codex @google/gemini-cli" + mirrorFlag,
			UpgradeCmd:  "npm install -g @anthropic-ai/claude-code@latest @openai/codex@latest @google/gemini-cli@latest" + mirrorFlag,
			VerifyCmd:   "claude --version && codex --version && gemini --version",
			DownloadURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
			UsesMirror:  preferChinaMirror,
		}
	}
}
