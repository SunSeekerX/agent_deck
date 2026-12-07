package syncmgr

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

// ClaudeHookEvents 列出 Claude Code 官方支持的 4 类核心 Hook 生命周期事件
var ClaudeHookEvents = []string{"PreToolUse", "PostToolUse", "Notification", "Stop"}

// CodexApprovalPolicies 列出 Codex CLI 官方支持的操作审批策略选项（空字符串表示继承默认值）
var CodexApprovalPolicies = []string{"", "untrusted", "on-failure", "on-request", "never"}

// CodexSandboxModes 列出 Codex CLI 官方支持的沙箱权限模式选项（空字符串表示继承默认值）
var CodexSandboxModes = []string{"", "read-only", "workspace-write", "danger-full-access"}

// CodexWindowsSandboxModes 列出 Codex CLI 在 Windows 上供界面切换的 [windows].sandbox 模式选项（空字符串表示继承默认值）
var CodexWindowsSandboxModes = []string{"", "unelevated", "elevated"}

// codexAllowedWindowsSandboxModes 覆盖官方 codex-rs 支持的全部 [windows].sandbox 枚举值（含企业托管 mxc）
var codexAllowedWindowsSandboxModes = []string{"", "unelevated", "elevated", "mxc"}

// ClaudePermissions 对应 Claude Code settings.json 中的 permissions 权限控制列表
type ClaudePermissions struct {
	Allow []string `json:"allow,omitempty"`
	Ask   []string `json:"ask,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// ClaudeHookCommand 对应单条 Claude Code Hook 动作定义（完整兼容 command / prompt / agent / http 及扩展字段）
type ClaudeHookCommand struct {
	Type      string         `json:"type"`
	Command   string         `json:"command,omitempty"`
	URL       string         `json:"url,omitempty"`
	Prompt    string         `json:"prompt,omitempty"`
	Timeout   int            `json:"timeout,omitempty"`
	RawFields map[string]any `json:"-"`
}

// ClaudeHookMatcher 对应某一生命周期事件下带工具匹配表达式的 Hook 组
type ClaudeHookMatcher struct {
	Matcher    string              `json:"matcher,omitempty"`
	Hooks      []ClaudeHookCommand `json:"hooks"`
	Extra      map[string]any      `json:"-"`
	legacyFlat bool
}

// ClaudeSecurityConfig 汇总 Claude Code settings.json 中的权限与 Hooks 配置视图
type ClaudeSecurityConfig struct {
	Path        string                         `json:"path"`
	Exists      bool                           `json:"exists"`
	Permissions ClaudePermissions              `json:"permissions"`
	Hooks       map[string][]ClaudeHookMatcher `json:"hooks"`

	loadedHooks map[string][]ClaudeHookMatcher
}

// CodexSecurityConfig 汇总 Codex CLI config.toml 中的审批策略、沙箱模式与 Windows 沙箱实现视图
type CodexSecurityConfig struct {
	Path           string `json:"path"`
	Exists         bool   `json:"exists"`
	ApprovalPolicy string `json:"approvalPolicy"`
	SandboxMode    string `json:"sandboxMode"`
	WindowsSandbox string `json:"windowsSandbox,omitempty"`
}

// SecurityPreset 描述一条开箱即用的 Agent 安全与联动预设
type SecurityPreset struct {
	ID             string                         `json:"id"`
	Target         string                         `json:"target"`   // claude | codex
	Category       string                         `json:"category"` // permissions | hooks | sandbox
	TitleKey       string                         `json:"titleKey"`
	DefaultTitle   string                         `json:"defaultTitle"`
	DescKey        string                         `json:"descKey"`
	DefaultDesc    string                         `json:"defaultDesc"`
	ClaudeDeny     []string                       `json:"claudeDeny,omitempty"`
	ClaudeAsk      []string                       `json:"claudeAsk,omitempty"`
	ClaudeHooks    map[string][]ClaudeHookMatcher `json:"claudeHooks,omitempty"`
	CodexApproval  string                         `json:"codexApproval,omitempty"`
	CodexSandbox   string                         `json:"codexSandbox,omitempty"`
}

// ClaudeSettingsPath 返回全局（~/.claude/settings.json）或项目级（<projectDir>/.claude/settings.json）的 Claude settings 路径。
func ClaudeSettingsPath(env envscan.Environment, projectDir string) string {
	if p := strings.TrimSpace(projectDir); p != "" {
		return filepath.Join(filepath.Clean(p), ".claude", "settings.json")
	}
	return env.JoinHome(".claude", "settings.json")
}

// CodexConfigPath 返回指定环境下的 Codex CLI 配置文件路径（~/.codex/config.toml）。
func CodexConfigPath(env envscan.Environment) string {
	return env.JoinHome(".codex", "config.toml")
}

// LoadClaudeSecurityConfig 安全读取 Claude Code settings.json 中的 permissions 与 hooks。
// 文件不存在时返回空配置且不报错；文件存在但 JSON 语法损坏时返回明确错误。
func LoadClaudeSecurityConfig(path string) (ClaudeSecurityConfig, error) {
	cleanPath := strings.TrimSpace(path)
	cfg := ClaudeSecurityConfig{
		Path:  cleanPath,
		Hooks: make(map[string][]ClaudeHookMatcher),
	}
	if cleanPath == "" {
		return cfg, i18n.NewError("t_err_sync_p2_security_path_empty", "Security config path cannot be empty", nil, nil)
	}

	rawBytes, err := os.ReadFile(cleanPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	cfg.Exists = true
	if strings.TrimSpace(string(rawBytes)) == "" {
		return cfg, nil
	}

	root, err := formats.ParseJSONObject(string(rawBytes))
	if err != nil {
		return cfg, err
	}

	if rawPerm, ok := root["permissions"].(map[string]any); ok && rawPerm != nil {
		cfg.Permissions.Allow = dedupeNonEmptyStrings(asStringSlice(rawPerm["allow"]))
		cfg.Permissions.Ask = dedupeNonEmptyStrings(asStringSlice(rawPerm["ask"]))
		cfg.Permissions.Deny = dedupeNonEmptyStrings(asStringSlice(rawPerm["deny"]))
	}

	if rawHooks, ok := root["hooks"].(map[string]any); ok && rawHooks != nil {
		for _, eventName := range sortedMapKeys(rawHooks) {
			matchers := parseClaudeHookMatchers(rawHooks[eventName])
			if len(matchers) > 0 {
				cfg.Hooks[eventName] = matchers
			}
		}
	}
	cfg.loadedHooks = cloneClaudeHookMatchersMap(cfg.Hooks)
	return cfg, nil
}

// SaveClaudeSecurityConfig 保留 settings.json 内全部无关顶层字段、permissions 扩展字段与其他自定义事件，
// 仅定点更新 permissions(allow/ask/deny) 与 hooks，并严格执行「语法校验 -> 快照备份 -> 原子替换」。
func SaveClaudeSecurityConfig(path string, cfg ClaudeSecurityConfig, snapDir string, maxSnaps int) (SyncReport, error) {
	cleanPath := strings.TrimSpace(path)
	report := SyncReport{
		AgentID:    "claude",
		TargetPath: cleanPath,
		Action:     "upsert",
	}
	if cleanPath == "" {
		err := i18n.NewError("t_err_sync_p2_security_path_empty", "Security config path cannot be empty", nil, nil)
		report.Error = i18n.FormatError(err)
		return report, err
	}

	root := map[string]any{}
	existed := false
	rawBytes, err := os.ReadFile(cleanPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			report.Error = err.Error()
			return report, err
		}
	} else {
		existed = true
		if strings.TrimSpace(string(rawBytes)) != "" {
			parsed, pErr := formats.ParseJSONObject(string(rawBytes))
			if pErr != nil {
				report.Error = i18n.FormatError(pErr)
				return report, pErr
			}
			root = parsed
		}
	}
	report.ExistedBefore = existed

	// 1. 无损合并 permissions（保留 defaultMode / additionalDirectories 等非受管字段）
	permMap := map[string]any{}
	if existingPerm, exists := root["permissions"]; exists && existingPerm != nil {
		casted, ok := existingPerm.(map[string]any)
		if !ok {
			fieldErr := i18n.NewError("t_err_sync_mcp_container_not_object", "Field {field} in config file is not an object; overwrite refused", i18n.Args{"field": "permissions"}, nil)
			report.Error = i18n.FormatError(fieldErr)
			return report, fieldErr
		}
		for k, v := range casted {
			permMap[k] = v
		}
	}
	setOrDeleteStringSlice(permMap, "allow", dedupeNonEmptyStrings(cfg.Permissions.Allow))
	setOrDeleteStringSlice(permMap, "ask", dedupeNonEmptyStrings(cfg.Permissions.Ask))
	setOrDeleteStringSlice(permMap, "deny", dedupeNonEmptyStrings(cfg.Permissions.Deny))
	if len(permMap) > 0 {
		root["permissions"] = permMap
	} else {
		delete(root, "permissions")
	}

	// 2. 无损合并 hooks：若 Hooks 无实质变更则直接原样保留原文件 hooks 节点；
	// 即便某事件有增删改，也逐事件保真未修改事件及所有 Hook 类型（command/prompt/agent/http）与全部扩展字段。
	var (
		rawHooksJSON json.RawMessage
		rawEventJSON map[string]json.RawMessage
	)
	if existed && len(rawBytes) > 0 {
		var rawTop map[string]json.RawMessage
		if json.Unmarshal(rawBytes, &rawTop) == nil {
			if rh, ok := rawTop["hooks"]; ok && len(rh) > 0 && json.Valid(rh) {
				rawHooksJSON = rh
				var evRaw map[string]json.RawMessage
				if json.Unmarshal(rh, &evRaw) == nil {
					rawEventJSON = evRaw
				}
			}
		}
	}

	hooksMap := map[string]any{}
	diskHooks := map[string][]ClaudeHookMatcher{}
	if existingHooks, exists := root["hooks"]; exists && existingHooks != nil {
		casted, ok := existingHooks.(map[string]any)
		if !ok {
			fieldErr := i18n.NewError("t_err_sync_mcp_container_not_object", "Field {field} in config file is not an object; overwrite refused", i18n.Args{"field": "hooks"}, nil)
			report.Error = i18n.FormatError(fieldErr)
			return report, fieldErr
		}
		for k, v := range casted {
			hooksMap[k] = v
			if parsedMatchers := parseClaudeHookMatchers(v); len(parsedMatchers) > 0 {
				diskHooks[k] = parsedMatchers
			}
		}
	}

	if cfg.Hooks == nil || claudeHookEventsEquivalent(cfg.Hooks, diskHooks) {
		if len(rawHooksJSON) > 0 {
			root["hooks"] = rawHooksJSON
		} else if len(hooksMap) > 0 {
			root["hooks"] = hooksMap
		} else {
			delete(root, "hooks")
		}
	} else {
		managedEvents := make(map[string]bool, len(ClaudeHookEvents)+len(cfg.Hooks)+len(cfg.loadedHooks))
		for _, ev := range ClaudeHookEvents {
			managedEvents[ev] = true
		}
		for ev := range cfg.Hooks {
			if strings.TrimSpace(ev) != "" {
				managedEvents[ev] = true
			}
		}
		for ev := range cfg.loadedHooks {
			if strings.TrimSpace(ev) != "" {
				managedEvents[ev] = true
			}
		}
		for ev := range hooksMap {
			if !managedEvents[ev] {
				if rawEv, ok := rawEventJSON[ev]; ok && len(rawEv) > 0 && json.Valid(rawEv) {
					hooksMap[ev] = rawEv
				}
			}
		}
		for ev := range managedEvents {
			if claudeHookMatchersEquivalent(cfg.Hooks[ev], diskHooks[ev]) {
				if rawEv, ok := rawEventJSON[ev]; ok && len(rawEv) > 0 && json.Valid(rawEv) {
					hooksMap[ev] = rawEv
				}
				continue
			}
			serialized := serializeClaudeHookMatchersWithDiskFallback(cfg.Hooks[ev], diskHooks[ev])
			if len(serialized) > 0 {
				hooksMap[ev] = serialized
			} else {
				delete(hooksMap, ev)
			}
		}
		if len(hooksMap) > 0 {
			root["hooks"] = hooksMap
		} else {
			delete(root, "hooks")
		}
	}

	encodedBytes, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		report.Error = err.Error()
		return report, err
	}
	updated := string(encodedBytes) + "\n"

	if err := formats.Validate(formats.FormatJSON, updated); err != nil {
		vErr := i18n.NewError("t_err_sync_mcp_validate_failed", "Syntax validation failed before write", nil, err)
		report.Error = i18n.FormatError(vErr)
		return report, vErr
	}
	if existed && strings.TrimSpace(snapDir) != "" {
		meta, sErr := appcfg.CreateSnapshot(snapDir, "claude", cleanPath, maxSnaps)
		if sErr != nil {
			wrapErr := i18n.NewError("t_err_sync_mcp_snapshot_failed", "Failed to create configuration snapshot", nil, sErr)
			report.Error = i18n.FormatError(wrapErr)
			return report, wrapErr
		}
		report.SnapshotPath = meta.SnapPath
	}
	if err := appcfg.AtomicWriteFile(cleanPath, []byte(updated), 0o600); err != nil {
		wErr := i18n.NewError("t_err_sync_mcp_atomic_write_failed", "Failed to atomically write configuration file", nil, err)
		report.Error = i18n.FormatError(wErr)
		return report, wErr
	}
	report.Success = true
	return report, nil
}

// LoadCodexSecurityConfig 安全读取 Codex config.toml 顶层的 approval_policy 与 sandbox_mode。
func LoadCodexSecurityConfig(path string) (CodexSecurityConfig, error) {
	cleanPath := strings.TrimSpace(path)
	cfg := CodexSecurityConfig{Path: cleanPath}
	if cleanPath == "" {
		return cfg, i18n.NewError("t_err_sync_p2_security_path_empty", "Security config path cannot be empty", nil, nil)
	}
	rawBytes, err := os.ReadFile(cleanPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	cfg.Exists = true
	if strings.TrimSpace(string(rawBytes)) == "" {
		return cfg, nil
	}
	parsed, err := formats.ParseTOML(string(rawBytes))
	if err != nil {
		return cfg, err
	}
	cfg.ApprovalPolicy = strings.TrimSpace(asString(parsed["approval_policy"]))
	cfg.SandboxMode = strings.TrimSpace(asString(parsed["sandbox_mode"]))
	if winTbl, ok := parsed["windows"].(map[string]any); ok {
		cfg.WindowsSandbox = strings.TrimSpace(asString(winTbl["sandbox"]))
	}
	return cfg, nil
}

// SaveCodexSecurityConfig 使用 formats.PatchTOMLKey / DeleteTOMLKey 定点更新 Codex config.toml 的
// approval_policy、sandbox_mode 与 [windows].sandbox，完整保留注释、空行与全部其他节表，并执行「校验 -> 快照 -> 原子写」。
func SaveCodexSecurityConfig(path string, cfg CodexSecurityConfig, snapDir string, maxSnaps int) (SyncReport, error) {
	cleanPath := strings.TrimSpace(path)
	report := SyncReport{
		AgentID:    "codex",
		TargetPath: cleanPath,
		Action:     "upsert",
	}
	if cleanPath == "" {
		err := i18n.NewError("t_err_sync_p2_security_path_empty", "Security config path cannot be empty", nil, nil)
		report.Error = i18n.FormatError(err)
		return report, err
	}
	approval := strings.TrimSpace(cfg.ApprovalPolicy)
	sandbox := strings.TrimSpace(cfg.SandboxMode)
	winSandbox := strings.TrimSpace(cfg.WindowsSandbox)
	if !isAllowedStringOption(approval, CodexApprovalPolicies) {
		err := i18n.NewError("t_err_sync_p2_codex_invalid_policy", "Unsupported Codex approval_policy value: {value}", i18n.Args{"value": approval}, nil)
		report.Error = i18n.FormatError(err)
		return report, err
	}
	if !isAllowedStringOption(sandbox, CodexSandboxModes) {
		err := i18n.NewError("t_err_sync_p2_codex_invalid_sandbox", "Unsupported Codex sandbox_mode value: {value}", i18n.Args{"value": sandbox}, nil)
		report.Error = i18n.FormatError(err)
		return report, err
	}
	if !isAllowedStringOption(winSandbox, codexAllowedWindowsSandboxModes) {
		err := i18n.NewError("t_err_sync_p2_codex_invalid_win_sandbox", "Unsupported Codex [windows].sandbox value: {value}", i18n.Args{"value": winSandbox}, nil)
		report.Error = i18n.FormatError(err)
		return report, err
	}

	cur := ""
	existed := false
	rawBytes, err := os.ReadFile(cleanPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			report.Error = err.Error()
			return report, err
		}
	} else {
		existed = true
		cur = string(rawBytes)
		if strings.TrimSpace(cur) != "" {
			if _, pErr := formats.ParseTOML(cur); pErr != nil {
				report.Error = i18n.FormatError(pErr)
				return report, pErr
			}
		}
	}
	report.ExistedBefore = existed

	if approval != "" {
		cur, err = formats.PatchTOMLKey(cur, "", "approval_policy", approval)
	} else if existed {
		cur, err = formats.DeleteTOMLKey(cur, "", "approval_policy")
	}
	if err != nil {
		report.Error = i18n.FormatError(err)
		return report, err
	}

	if sandbox != "" {
		cur, err = formats.PatchTOMLKey(cur, "", "sandbox_mode", sandbox)
	} else if existed {
		cur, err = formats.DeleteTOMLKey(cur, "", "sandbox_mode")
	}
	if err != nil {
		report.Error = i18n.FormatError(err)
		return report, err
	}

	if winSandbox != "" {
		cur, err = formats.PatchTOMLKey(cur, "windows", "sandbox", winSandbox)
	} else if existed {
		cur, err = formats.DeleteTOMLKey(cur, "windows", "sandbox")
	}
	if err != nil {
		report.Error = i18n.FormatError(err)
		return report, err
	}

	if err := formats.Validate(formats.FormatTOML, cur); err != nil {
		vErr := i18n.NewError("t_err_sync_mcp_validate_failed", "Syntax validation failed before write", nil, err)
		report.Error = i18n.FormatError(vErr)
		return report, vErr
	}
	if existed && strings.TrimSpace(snapDir) != "" {
		meta, sErr := appcfg.CreateSnapshot(snapDir, "codex", cleanPath, maxSnaps)
		if sErr != nil {
			wrapErr := i18n.NewError("t_err_sync_mcp_snapshot_failed", "Failed to create configuration snapshot", nil, sErr)
			report.Error = i18n.FormatError(wrapErr)
			return report, wrapErr
		}
		report.SnapshotPath = meta.SnapPath
	}
	if err := appcfg.AtomicWriteFile(cleanPath, []byte(cur), 0o600); err != nil {
		wErr := i18n.NewError("t_err_sync_mcp_atomic_write_failed", "Failed to atomically write configuration file", nil, err)
		report.Error = i18n.FormatError(wErr)
		return report, wErr
	}
	report.Success = true
	return report, nil
}

// BuiltinSecurityPresets 返回 4 组开箱即用的安全防线、自动格式化、AgentDeck 雷达通知与 Codex 沙箱策略预设。
func BuiltinSecurityPresets() []SecurityPreset {
	return []SecurityPreset{
		{
			ID:           "danger_command_guard",
			Target:       "claude",
			Category:     "permissions",
			TitleKey:     "t_sec_preset_danger_title",
			DefaultTitle: "Dangerous Command Guard",
			DescKey:      "t_sec_preset_danger_desc",
			DefaultDesc:  "Deny destructive shell commands (rm -rf, git push --force, git reset --hard, DROP TABLE)",
			ClaudeDeny: []string{
				"Bash(rm -rf *)",
				"Bash(rm -rf /*)",
				"Bash(git push --force*)",
				"Bash(git push -f *)",
				"Bash(git reset --hard*)",
				"Bash(DROP TABLE*)",
				"Bash(DROP DATABASE*)",
				"Bash(mkfs*)",
				"Bash(dd if=*)",
			},
		},
		{
			ID:           "credential_exfil_guard",
			Target:       "claude",
			Category:     "permissions",
			TitleKey:     "t_sec_preset_cred_exfil_title",
			DefaultTitle: "Credential & Sensitive Path Exfiltration Guard",
			DescKey:      "t_sec_preset_cred_exfil_desc",
			DefaultDesc:  "Block reading .env, SSH/AWS/Kube keys and piping remote scripts to shell or PowerShell",
			ClaudeDeny: []string{
				"Read(.env)",
				"Read(.env.*)",
				"Read(~/.ssh/*)",
				"Read(~/.aws/*)",
				"Read(~/.kube/*)",
				"Bash(curl *|*)",
				"Bash(wget *|*)",
				"Bash(irm *|*)",
				"Bash(iwr *|*)",
				"Bash(powershell *-enc*)",
				"Bash(pwsh *-enc*)",
			},
		},
		{
			ID:           "auto_format_on_edit",
			Target:       "claude",
			Category:     "hooks",
			TitleKey:     "t_sec_preset_format_title",
			DefaultTitle: "Auto-Format After Code Edit",
			DescKey:      "t_sec_preset_format_desc",
			DefaultDesc:  "Run gofmt or prettier automatically on PostToolUse after Edit/Write tool calls",
			ClaudeHooks: map[string][]ClaudeHookMatcher{
				"PostToolUse": {
					{
						Matcher: "Edit|Write|MultiEdit",
						Hooks: []ClaudeHookCommand{
							{
								Type:    "command",
								Command: autoFormatHookCommand,
								Timeout: 15,
							},
						},
					},
				},
			},
		},
		{
			ID:           "agentdeck_radar_notify",
			Target:       "claude",
			Category:     "hooks",
			TitleKey:     "t_sec_preset_radar_title",
			DefaultTitle: "AgentDeck Radar Notification Hook",
			DescKey:      "t_sec_preset_radar_desc",
			DefaultDesc:  "Trigger AgentDeck desktop/bell notification when Claude pauses for input or completes a turn",
			ClaudeHooks: map[string][]ClaudeHookMatcher{
				"Notification": {
					{
						Matcher: "",
						Hooks: []ClaudeHookCommand{
							{
								Type:    "command",
								Command: `agent_deck.exe notify --source claude --event notification 2>/dev/null || printf '\a'`,
								Timeout: 5,
							},
						},
					},
				},
				"Stop": {
					{
						Matcher: "",
						Hooks: []ClaudeHookCommand{
							{
								Type:    "command",
								Command: `agent_deck.exe notify --source claude --event stop 2>/dev/null || printf '\a'`,
								Timeout: 5,
							},
						},
					},
				},
			},
		},
		{
			ID:            "codex_safe_workspace",
			Target:        "codex",
			Category:      "sandbox",
			TitleKey:      "t_sec_preset_codex_title",
			DefaultTitle:  "Codex Safe Workspace Policy",
			DescKey:       "t_sec_preset_codex_desc",
			DefaultDesc:   "Set Codex approval_policy = on-request and sandbox_mode = workspace-write",
			CodexApproval: "on-request",
			CodexSandbox:  "workspace-write",
		},
	}
}

// ApplySecurityPresetToClaude 将指定 Claude 预设以幂等去重方式合并到 ClaudeSecurityConfig 中。
func ApplySecurityPresetToClaude(cfg ClaudeSecurityConfig, presetID string) (ClaudeSecurityConfig, bool) {
	out := cloneClaudeSecurityConfig(cfg)
	var target *SecurityPreset
	for _, p := range BuiltinSecurityPresets() {
		if p.ID == presetID && p.Target == "claude" {
			cp := p
			target = &cp
			break
		}
	}
	if target == nil {
		return out, false
	}

	changed := false
	for _, rule := range target.ClaudeDeny {
		if AddClaudePermissionRule(&out, "deny", rule) {
			changed = true
		}
	}
	for _, rule := range target.ClaudeAsk {
		if AddClaudePermissionRule(&out, "ask", rule) {
			changed = true
		}
	}
	for ev, matchers := range target.ClaudeHooks {
		for _, m := range matchers {
			for _, h := range m.Hooks {
				if AddClaudeHookEntry(&out, ev, m.Matcher, h.Command, h.Timeout) {
					changed = true
				}
			}
		}
	}
	return out, changed
}

// ApplySecurityPresetToCodex 将指定 Codex 预设应用到 CodexSecurityConfig 中。
func ApplySecurityPresetToCodex(cfg CodexSecurityConfig, presetID string) (CodexSecurityConfig, bool) {
	out := cfg
	for _, p := range BuiltinSecurityPresets() {
		if p.ID == presetID && p.Target == "codex" {
			changed := false
			if p.CodexApproval != "" && out.ApprovalPolicy != p.CodexApproval {
				out.ApprovalPolicy = p.CodexApproval
				changed = true
			}
			if p.CodexSandbox != "" && out.SandboxMode != p.CodexSandbox {
				out.SandboxMode = p.CodexSandbox
				changed = true
			}
			return out, changed
		}
	}
	return out, false
}

// AddClaudePermissionRule 向 allow / ask / deny 规则列表去重添加一条规则。
func AddClaudePermissionRule(cfg *ClaudeSecurityConfig, bucket, rule string) bool {
	if cfg == nil {
		return false
	}
	r := strings.TrimSpace(rule)
	if r == "" {
		return false
	}
	var target *[]string
	switch strings.ToLower(strings.TrimSpace(bucket)) {
	case "allow":
		target = &cfg.Permissions.Allow
	case "ask":
		target = &cfg.Permissions.Ask
	case "deny":
		target = &cfg.Permissions.Deny
	default:
		return false
	}
	for _, existing := range *target {
		if existing == r {
			return false
		}
	}
	*target = append(*target, r)
	return true
}

// RemoveClaudePermissionRule 从 allow / ask / deny 规则列表按索引删除一条规则。
func RemoveClaudePermissionRule(cfg *ClaudeSecurityConfig, bucket string, idx int) bool {
	if cfg == nil || idx < 0 {
		return false
	}
	var target *[]string
	switch strings.ToLower(strings.TrimSpace(bucket)) {
	case "allow":
		target = &cfg.Permissions.Allow
	case "ask":
		target = &cfg.Permissions.Ask
	case "deny":
		target = &cfg.Permissions.Deny
	default:
		return false
	}
	if idx >= len(*target) {
		return false
	}
	*target = append((*target)[:idx], (*target)[idx+1:]...)
	return true
}

// AddClaudeHookEntry 向指定生命周期事件幂等追加一条 command Hook（相同 matcher+command 不重复添加）。
func AddClaudeHookEntry(cfg *ClaudeSecurityConfig, event, matcher, command string, timeoutSec int) bool {
	if cfg == nil {
		return false
	}
	ev := strings.TrimSpace(event)
	cmd := strings.TrimSpace(command)
	if ev == "" || cmd == "" {
		return false
	}
	mat := strings.TrimSpace(matcher)
	if cfg.Hooks == nil {
		cfg.Hooks = make(map[string][]ClaudeHookMatcher)
	}
	list := cfg.Hooks[ev]
	for i := range list {
		if strings.TrimSpace(list[i].Matcher) == mat {
			for _, h := range list[i].Hooks {
				hType := strings.TrimSpace(h.Type)
				if (hType == "" || hType == "command") && strings.TrimSpace(h.Command) == cmd {
					return false
				}
			}
			list[i].Hooks = append(list[i].Hooks, ClaudeHookCommand{
				Type:    "command",
				Command: cmd,
				Timeout: timeoutSec,
			})
			list[i].legacyFlat = false
			cfg.Hooks[ev] = list
			return true
		}
	}
	cfg.Hooks[ev] = append(list, ClaudeHookMatcher{
		Matcher: mat,
		Hooks: []ClaudeHookCommand{
			{
				Type:    "command",
				Command: cmd,
				Timeout: timeoutSec,
			},
		},
	})
	return true
}

// RemoveClaudeHookEntry 从指定生命周期事件移除一条 Hook 命令（若该 matcher 下已无命令则一并清理空 matcher）。
func RemoveClaudeHookEntry(cfg *ClaudeSecurityConfig, event string, matcherIdx, hookIdx int) bool {
	if cfg == nil || cfg.Hooks == nil {
		return false
	}
	list := cfg.Hooks[event]
	if matcherIdx < 0 || matcherIdx >= len(list) {
		return false
	}
	hooks := list[matcherIdx].Hooks
	if hookIdx < 0 || hookIdx >= len(hooks) {
		return false
	}
	hooks = append(hooks[:hookIdx], hooks[hookIdx+1:]...)
	if len(hooks) == 0 {
		list = append(list[:matcherIdx], list[matcherIdx+1:]...)
	} else {
		list[matcherIdx].Hooks = hooks
	}
	if len(list) == 0 {
		delete(cfg.Hooks, event)
	} else {
		cfg.Hooks[event] = list
	}
	return true
}

const autoFormatHookCommand = `sh -c 'payload=""; if [ ! -t 0 ]; then payload=$(cat 2>/dev/null || true); fi; f=""; if [ -n "$payload" ]; then if [ -z "$f" ] && command -v jq >/dev/null 2>&1; then f=$(printf "%s" "$payload" | jq -r ".tool_input.file_path // .tool_input.path // .file_path // empty" 2>/dev/null || true); fi; if [ -z "$f" ] && command -v python3 >/dev/null 2>&1; then f=$(printf "%s" "$payload" | python3 -c "import json,sys; d=json.load(sys.stdin); d=d if isinstance(d,dict) else {}; ti=d.get(\"tool_input\"); ti=ti if isinstance(ti,dict) else {}; p=ti.get(\"file_path\") or ti.get(\"path\") or d.get(\"file_path\") or \"\"; sys.stdout.write(p if isinstance(p,str) else \"\")" 2>/dev/null || true); fi; if [ -z "$f" ] && command -v python >/dev/null 2>&1; then f=$(printf "%s" "$payload" | python -c "import json,sys; d=json.load(sys.stdin); d=d if isinstance(d,dict) else {}; ti=d.get(\"tool_input\"); ti=ti if isinstance(ti,dict) else {}; p=ti.get(\"file_path\") or ti.get(\"path\") or d.get(\"file_path\") or \"\"; sys.stdout.write(p if isinstance(p,str) else \"\")" 2>/dev/null || true); fi; if [ -z "$f" ] && command -v node >/dev/null 2>&1; then f=$(printf "%s" "$payload" | node -e "const fs=require(\"fs\"); const d=JSON.parse(fs.readFileSync(0,\"utf8\")); const ti=(d&&typeof d.tool_input===\"object\"&&d.tool_input)||{}; const p=ti.file_path||ti.path||(d&&d.file_path)||\"\"; if(typeof p===\"string\") process.stdout.write(p);" 2>/dev/null || true); fi; fi; f=$(printf "%s" "$f" | tr -d "\r" 2>/dev/null || printf "%s" "$f"); if [ -z "$f" ]; then f="${CLAUDE_FILE_PATH:-}"; fi; if [ -z "$f" ] || [ ! -f "$f" ]; then exit 0; fi; case "$f" in *.go) gofmt -w "$f" 2>/dev/null || true ;; *.ts|*.tsx|*.js|*.jsx|*.json|*.css|*.md) npx --no-install prettier --write "$f" 2>/dev/null || true ;; *.py) ruff format "$f" 2>/dev/null || true ;; *.rs) rustfmt "$f" 2>/dev/null || true ;; esac'`

func cloneClaudeSecurityConfig(src ClaudeSecurityConfig) ClaudeSecurityConfig {
	return ClaudeSecurityConfig{
		Path:   src.Path,
		Exists: src.Exists,
		Permissions: ClaudePermissions{
			Allow: append([]string{}, src.Permissions.Allow...),
			Ask:   append([]string{}, src.Permissions.Ask...),
			Deny:  append([]string{}, src.Permissions.Deny...),
		},
		Hooks:       cloneClaudeHookMatchersMap(src.Hooks),
		loadedHooks: cloneClaudeHookMatchersMap(src.loadedHooks),
	}
}

func cloneClaudeHookMatchersMap(src map[string][]ClaudeHookMatcher) map[string][]ClaudeHookMatcher {
	if src == nil {
		return nil
	}
	dst := make(map[string][]ClaudeHookMatcher, len(src))
	for ev, matchers := range src {
		cpMatchers := make([]ClaudeHookMatcher, len(matchers))
		for i, m := range matchers {
			cpHooks := make([]ClaudeHookCommand, len(m.Hooks))
			for j, h := range m.Hooks {
				hCopy := h
				hCopy.RawFields = deepCloneJSONMap(h.RawFields)
				cpHooks[j] = hCopy
			}
			cpMatchers[i] = ClaudeHookMatcher{
				Matcher:    m.Matcher,
				Hooks:      cpHooks,
				Extra:      deepCloneJSONMap(m.Extra),
				legacyFlat: m.legacyFlat,
			}
		}
		dst[ev] = cpMatchers
	}
	return dst
}

func parseClaudeHookMatchers(raw any) []ClaudeHookMatcher {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]ClaudeHookMatcher, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok || len(m) == 0 {
			continue
		}
		matcher := strings.TrimSpace(asString(m["matcher"]))
		var cmds []ClaudeHookCommand
		var extra map[string]any
		legacyFlat := false

		if rawHooksVal, hasHooksKey := m["hooks"]; hasHooksKey {
			for k, v := range m {
				if k == "matcher" || k == "hooks" {
					continue
				}
				if extra == nil {
					extra = make(map[string]any)
				}
				extra[k] = deepCloneJSONValue(v)
			}
			if rawList, ok := rawHooksVal.([]any); ok {
				for _, hItem := range rawList {
					hm, ok := hItem.(map[string]any)
					if !ok || len(hm) == 0 {
						continue
					}
					cmds = append(cmds, parseClaudeHookCommand(hm))
				}
			}
		} else {
			// 兼容旧式平铺格式（或无 hooks 数组但含 command/url/prompt/type 的对象）
			flatHook := make(map[string]any, len(m))
			for k, v := range m {
				if k == "matcher" {
					continue
				}
				flatHook[k] = deepCloneJSONValue(v)
			}
			if len(flatHook) > 0 {
				legacyFlat = true
				cmds = append(cmds, parseClaudeHookCommand(flatHook))
			}
		}
		if len(cmds) > 0 || len(extra) > 0 {
			out = append(out, ClaudeHookMatcher{
				Matcher:    matcher,
				Hooks:      cmds,
				Extra:      extra,
				legacyFlat: legacyFlat,
			})
		}
	}
	return out
}

func parseClaudeHookCommand(hm map[string]any) ClaudeHookCommand {
	rawCopy := deepCloneJSONMap(hm)
	typ := strings.TrimSpace(asString(hm["type"]))
	cmd := strings.TrimSpace(asString(hm["command"]))
	urlVal := strings.TrimSpace(asString(hm["url"]))
	promptVal := strings.TrimSpace(asString(hm["prompt"]))
	if typ == "" && cmd != "" {
		typ = "command"
	}
	timeout, _ := parsePositiveInt(hm["timeout"])
	return ClaudeHookCommand{
		Type:      typ,
		Command:   cmd,
		URL:       urlVal,
		Prompt:    promptVal,
		Timeout:   timeout,
		RawFields: rawCopy,
	}
}

func serializeClaudeHookCommand(h ClaudeHookCommand) (map[string]any, bool) {
	typ := strings.TrimSpace(h.Type)
	cmd := strings.TrimSpace(h.Command)
	urlVal := strings.TrimSpace(h.URL)
	promptVal := strings.TrimSpace(h.Prompt)

	if len(h.RawFields) == 0 {
		if cmd == "" && urlVal == "" && promptVal == "" {
			return nil, false
		}
		if typ == "" {
			switch {
			case urlVal != "" && cmd == "":
				typ = "http"
			case promptVal != "" && cmd == "":
				typ = "prompt"
			default:
				typ = "command"
			}
		}
		item := map[string]any{
			"type": typ,
		}
		if cmd != "" {
			item["command"] = cmd
		}
		if urlVal != "" {
			item["url"] = urlVal
		}
		if promptVal != "" {
			item["prompt"] = promptVal
		}
		if h.Timeout > 0 {
			item["timeout"] = h.Timeout
		}
		return item, true
	}

	// 以原始 RawFields 为底无损回写：完整保留 async、statusMessage、headers、allowedEnvVars、model、once 等所有扩展字段
	item := deepCloneJSONMap(h.RawFields)
	origType := strings.TrimSpace(asString(item["type"]))
	if typ != "" {
		if origType != "" || typ != "command" {
			item["type"] = typ
		} else if _, hadType := item["type"]; hadType {
			item["type"] = typ
		}
	}
	if cmd != "" {
		if strings.TrimSpace(asString(item["command"])) != cmd {
			item["command"] = cmd
		}
	} else if _, hadCmd := item["command"]; hadCmd && (origType == "" || origType == "command") {
		delete(item, "command")
	}
	if urlVal != "" && strings.TrimSpace(asString(item["url"])) != urlVal {
		item["url"] = urlVal
	}
	if promptVal != "" && strings.TrimSpace(asString(item["prompt"])) != promptVal {
		item["prompt"] = promptVal
	}
	if h.Timeout > 0 {
		if origTimeout, ok := parsePositiveInt(item["timeout"]); !ok || origTimeout != h.Timeout {
			item["timeout"] = h.Timeout
		}
	} else if origTimeout, ok := parsePositiveInt(item["timeout"]); ok && origTimeout > 0 {
		delete(item, "timeout")
	}
	if len(item) == 0 {
		return nil, false
	}
	return item, true
}

func serializeClaudeHookMatchers(matchers []ClaudeHookMatcher) []any {
	return serializeClaudeHookMatchersWithDiskFallback(matchers, nil)
}

func serializeClaudeHookMatchersWithDiskFallback(matchers []ClaudeHookMatcher, diskMatchers []ClaudeHookMatcher) []any {
	out := make([]any, 0, len(matchers))
	// 为被浅拷贝剥离 Extra 的同 matcher 项建立唯一磁盘回退映射
	diskExtraByMatcher := map[string]map[string]any{}
	diskMatcherCount := map[string]int{}
	for _, dm := range diskMatchers {
		key := strings.TrimSpace(dm.Matcher)
		diskMatcherCount[key]++
		if len(dm.Extra) > 0 {
			diskExtraByMatcher[key] = dm.Extra
		}
	}

	for _, m := range matchers {
		if m.legacyFlat && len(m.Hooks) == 1 && len(m.Extra) == 0 {
			if item, ok := serializeClaudeHookCommand(m.Hooks[0]); ok {
				if strings.TrimSpace(m.Matcher) != "" {
					item["matcher"] = strings.TrimSpace(m.Matcher)
				}
				out = append(out, item)
			}
			continue
		}

		cmds := make([]any, 0, len(m.Hooks))
		for _, h := range m.Hooks {
			if item, ok := serializeClaudeHookCommand(h); ok {
				cmds = append(cmds, item)
			}
		}

		var entry map[string]any
		if len(m.Extra) > 0 {
			entry = deepCloneJSONMap(m.Extra)
		} else {
			key := strings.TrimSpace(m.Matcher)
			if diskMatcherCount[key] == 1 && len(diskExtraByMatcher[key]) > 0 {
				entry = deepCloneJSONMap(diskExtraByMatcher[key])
			} else {
				entry = map[string]any{}
			}
		}

		if len(cmds) == 0 && len(entry) == 0 {
			continue
		}
		entry["hooks"] = cmds
		if strings.TrimSpace(m.Matcher) != "" {
			entry["matcher"] = strings.TrimSpace(m.Matcher)
		}
		out = append(out, entry)
	}
	return out
}

func claudeHookEventsEquivalent(a, b map[string][]ClaudeHookMatcher) bool {
	keys := make(map[string]bool, len(a)+len(b))
	for k, v := range a {
		if len(v) > 0 {
			keys[k] = true
		}
	}
	for k, v := range b {
		if len(v) > 0 {
			keys[k] = true
		}
	}
	for k := range keys {
		if !claudeHookMatchersEquivalent(a[k], b[k]) {
			return false
		}
	}
	return true
}

func claudeHookMatchersEquivalent(a, b []ClaudeHookMatcher) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i].Matcher) != strings.TrimSpace(b[i].Matcher) {
			return false
		}
		if a[i].Extra != nil && !reflect.DeepEqual(normalizeJSONValue(a[i].Extra), normalizeJSONValue(b[i].Extra)) {
			return false
		}
		if len(a[i].Hooks) != len(b[i].Hooks) {
			return false
		}
		for j := range a[i].Hooks {
			sa, okA := serializeClaudeHookCommand(a[i].Hooks[j])
			sb, okB := serializeClaudeHookCommand(b[i].Hooks[j])
			if okA != okB {
				return false
			}
			if !reflect.DeepEqual(normalizeJSONValue(sa), normalizeJSONValue(sb)) {
				return false
			}
		}
	}
	return true
}

func deepCloneJSONMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = deepCloneJSONValue(v)
	}
	return dst
}

func deepCloneJSONValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		cp := make(map[string]any, len(val))
		for k, elem := range val {
			cp[k] = deepCloneJSONValue(elem)
		}
		return cp
	case []any:
		cp := make([]any, len(val))
		for i, elem := range val {
			cp[i] = deepCloneJSONValue(elem)
		}
		return cp
	default:
		return v
	}
}

func normalizeJSONValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, elem := range val {
			out[k] = normalizeJSONValue(elem)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = normalizeJSONValue(elem)
		}
		return out
	case int:
		return float64(val)
	case int64:
		return float64(val)
	case int32:
		return float64(val)
	case float32:
		return float64(val)
	case json.Number:
		if f, err := val.Float64(); err == nil {
			return f
		}
		return val.String()
	default:
		return v
	}
}

func parsePositiveInt(raw any) (int, bool) {
	switch v := raw.(type) {
	case float64:
		if v > 0 {
			return int(v), true
		}
	case int:
		if v > 0 {
			return v, true
		}
	case int64:
		if v > 0 {
			return int(v), true
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && n > 0 {
			return int(n), true
		}
	}
	return 0, false
}

func setOrDeleteStringSlice(m map[string]any, key string, vals []string) {
	if len(vals) == 0 {
		delete(m, key)
		return
	}
	m[key] = vals
}

func dedupeNonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isAllowedStringOption(val string, allowed []string) bool {
	for _, opt := range allowed {
		if val == opt {
			return true
		}
	}
	return false
}
