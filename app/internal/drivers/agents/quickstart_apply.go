package registry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

// QuickstartApplyRequest 描述新手快速引导第 5 步要安全写入的目标客户端与完整参数
type QuickstartApplyRequest struct {
	PreviewPath    string
	ZeroClawAgent  string
	TargetID       string // claude | codex | codex_desktop | claude_desktop | gemini | opencode | grokbuild | universal
	Env            envscan.Environment
	ProviderID     string // 用于 Codex [model_providers.<id>] 或显示名，如 "nexus" / "packycode" / "custom"
	ProviderName   string // 展示名，如 "Nexus (llysc)" / "DeepSeek"
	BaseURL        string
	ClaudeBaseURL  string // universal 模式下可分别指定各协议 BaseURL
	CodexBaseURL   string
	GeminiBaseURL  string
	APIKey         string
	Model          string
	FastModel      string
	CodexModel     string // universal 模式专用
	GeminiModel    string // universal 模式专用
	ClaudeAuthMode string // "" | "auth_token" | "api_key"
	// 实用最佳实践开关
	SyncVSCodePlugin         bool   // Claude Code 同步写入 ~/.claude/config.json {"primaryApiKey":"crs"}
	DisableClaude1M          bool   // 写入 CLAUDE_CODE_DISABLE_1M_CONTEXT=1
	CodexReasoningEffort     string // "" | "low" | "medium" | "high" | "xhigh"
	CodexContextWindow       string
	CodexContextWindowEdited bool   // 显式留空恢复目录，未操作时保留同端点已有值
	CodexSandboxMode         string // "" | "workspace-write" | "danger-full-access" | "read-only"
	CodexApprovalPolicy      string // "" | "on-request" | "untrusted" | "never"
	CodexWindowsSandbox      string // "" | "unelevated" | "elevated" | "mxc"（Windows 留空且未配置时默认写入 "unelevated"）
	WireAPI                  string // 默认 "responses"
	CodexCatalogURL          string // 可选：经在线探测确认的 Codex 原生目录地址
	CodexCatalogUnsupported  bool   // 可选：明确不支持 Codex 原生目录，禁止写入 model_catalog_url
}

// QuickstartApplyResult 记录快速引导原子落盘的全部文件、快照与回滚明细
type QuickstartApplyResult struct {
	TargetID         string                     `json:"targetId"`
	WrittenPaths     []string                   `json:"writtenPaths"`
	BackupPaths      []string                   `json:"backupPaths,omitempty"`
	RollbackFiles    []appcfg.RollbackFileEntry `json:"rollbackFiles,omitempty"`
	ReloadHint       string                     `json:"reloadHint,omitempty"`
	ClaudeRemovedEnv bool                       `json:"claudeRemovedEnv,omitempty"`
}

var quickstartDynamicPreviewers = map[string]func(req QuickstartApplyRequest, add func(string)){
	"claude_desktop": func(req QuickstartApplyRequest, add func(string)) {
		dir, _ := ResolveClaudeDesktop3PDir(req.Env)
		if dir != "" {
			add(filepath.Join(dir, "claude_desktop_config.json"))
			add(filepath.Join(dir, "configLibrary", "_meta.json"))
			add(filepath.Join(dir, "configLibrary", StableClaudeDesktopProfileUUID(req.ProviderName)+".json"))
		}
	},
	"goose": func(req QuickstartApplyRequest, add func(string)) {
		cfg, sec := resolveGoosePaths(req.Env)
		add(cfg)
		add(sec)
	},
	"goose_desktop": func(req QuickstartApplyRequest, add func(string)) {
		cfg, sec := resolveGoosePaths(req.Env)
		add(cfg)
		add(sec)
	},
	"hermes": func(req QuickstartApplyRequest, add func(string)) {
		cfg, envFile := resolveHermesPaths(req.Env)
		add(cfg)
		add(envFile)
	},
	"zed": func(req QuickstartApplyRequest, add func(string)) {
		add(resolveZedSettingsPath(req.Env))
	},
	"kimi":         func(req QuickstartApplyRequest, add func(string)) { add(resolveKimiConfigPath(req.Env)) },
	"claurst":      func(req QuickstartApplyRequest, add func(string)) { add(resolveClaurstPath(req.Env)) },
	"mimo_code":    previewOpenCodeFamily,
	"mimo_desktop": previewOpenCodeFamily,
	"kilo_cli":     previewOpenCodeFamily,
	"kilocode":     previewOpenCodeFamily,
	"nanocoder": func(req QuickstartApplyRequest, add func(string)) {
		add(resolveNanocoderPath(req.Env))
	},
	"universal": func(req QuickstartApplyRequest, add func(string)) {
		add(req.Env.JoinHome(".claude", "settings.json"))
		if req.SyncVSCodePlugin {
			add(req.Env.JoinHome(".claude", "config.json"))
		}
		add(req.Env.JoinHome(".codex", "config.toml"))
		add(req.Env.JoinHome(".codex", "auth.json"))
		add(req.Env.JoinHome(".gemini", ".env"))
		add(req.Env.JoinHome(".gemini", "settings.json"))
	},
}

// PreviewQuickstartTargetPaths 返回即将被修改的精确文件路径列表，供第 5 步写前透明预览
func PreviewQuickstartTargetPaths(req QuickstartApplyRequest) []string {
	return previewQuickstartPaths(req, true)
}
func StaticQuickstartPaths(req QuickstartApplyRequest) []string {
	return previewQuickstartPaths(req, false)
}
func previewQuickstartPaths(req QuickstartApplyRequest, resolve bool) []string {
	if req.Env.Kind == envscan.KindSSH {
		return nil
	}
	target := normalizeQuickstartTarget(req.TargetID)
	env := req.Env
	var paths []string
	add := func(p string) {
		if strings.TrimSpace(p) != "" {
			paths = append(paths, filepath.Clean(p))
		}
	}
	if fn, ok := quickstartDynamicPreviewers[target]; ok && resolve {
		fn(req, add)
		return paths
	}
	if spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(target); ok {
		for _, ps := range spec.PreviewPaths {
			if ps.RequireSyncVSCode && !req.SyncVSCodePlugin {
				continue
			}
			parts := strings.Split(ps.RelPath, "/")
			switch strings.ToLower(strings.TrimSpace(ps.BaseDir)) {
			case "xdg_config":
				add(env.JoinXDGConfig(parts...))
			case "xdg_data":
				add(env.JoinXDGData(parts...))
			case "appdata":
				add(env.JoinAppData(parts...))
			case "local_appdata", "localappdata":
				add(env.JoinLocalAppData(parts...))
			default:
				add(env.JoinHome(parts...))
			}
		}
	}
	return paths
}

// QuickstartTargetPreview is resolved off the render thread, scoped to the requested environment.
type QuickstartTargetPreview struct {
	Paths      []string
	AgentNames []string
}

func NeedsQuickstartInspection(target string) bool {
	id := QuickstartAgentID(target)
	return quickstartDynamicPreviewers[id] != nil || id == "zeroclaw" || id == "zeroclaw_desktop"
}

func InspectQuickstartTarget(req QuickstartApplyRequest) (QuickstartTargetPreview, error) {
	p := QuickstartTargetPreview{Paths: PreviewQuickstartTargetPaths(req)}
	id := QuickstartAgentID(req.TargetID)
	if (id == "zeroclaw" || id == "zeroclaw_desktop") && len(p.Paths) > 0 {
		_, doc, err := loadZeroClaw(p.Paths[0])
		if err != nil {
			return p, err
		}
		p.AgentNames, err = zeroClawAgentNames(doc)
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

// ApplyQuickstartConfig 按“全量写前校验 -> 自动快照 -> 临时文件原子替换 -> 失败自动回滚”安全写入目标客户端最佳配置
func ApplyQuickstartConfig(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res, err := applyQuickstartConfig(req, snapDir, maxSnaps)
	if err != nil {
		return rollbackQuickstartResult(res, err)
	}
	return res, nil
}

type quickstartTargetApplier func(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error)

var coreQuickstartAppliers = map[string]quickstartTargetApplier{
	"claude":         applyQuickstartClaude,
	"codex":          applyQuickstartCodex,
	"codex_desktop":  applyQuickstartCodex,
	"claude_desktop": applyQuickstartClaudeDesktop,
	"gemini":         applyQuickstartGemini,
	"grokbuild": func(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
		return applyQuickstartViaVisual("grokbuild", req, snapDir, maxSnaps)
	},
	"opencode": func(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
		return applyQuickstartViaVisual("opencode", req, snapDir, maxSnaps)
	},
	"opencode_desktop": func(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
		return applyQuickstartViaVisual("opencode_desktop", req, snapDir, maxSnaps)
	},
	"universal": applyQuickstartUniversal,
}

func applyQuickstartClaudeDesktop(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "claude_desktop"}
	cdRes, err := applyClaudeDesktop3P(req.Env, ClaudeDesktop3POptions{
		BaseURL:               firstNonEmpty(req.BaseURL, req.ClaudeBaseURL),
		APIKey:                req.APIKey,
		ProfileName:           firstNonEmpty(req.ProviderName, "AgentDeck Relay"),
		DisableAutoModeChecks: true,
		EnableArtifacts:       true,
		CoworkAllowAllHosts:   true,
	}, snapDir, maxSnaps)
	res.WrittenPaths = cdRes.WrittenPaths
	res.BackupPaths = cdRes.BackupPaths
	res.RollbackFiles = cdRes.RollbackFiles
	if err != nil {
		return res, err
	}
	if sp, ok := FindSpec("claude_desktop"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartUniversal(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "universal"}
	merge := func(sub QuickstartApplyResult) {
		res.WrittenPaths = append(res.WrittenPaths, sub.WrittenPaths...)
		res.BackupPaths = append(res.BackupPaths, sub.BackupPaths...)
		res.RollbackFiles = append(res.RollbackFiles, sub.RollbackFiles...)
		res.ClaudeRemovedEnv = res.ClaudeRemovedEnv || sub.ClaudeRemovedEnv
		if res.ReloadHint == "" {
			res.ReloadHint = sub.ReloadHint
		}
	}
	// 依次安全配置 Claude Code + Codex + Gemini CLI；任一失败自动全量回滚已写入文件，绝不留半套配置
	cReq := req
	cReq.TargetID = "claude"
	cReq.BaseURL = firstNonEmpty(req.ClaudeBaseURL, req.BaseURL)
	if sub, err := applyQuickstartClaude(cReq, snapDir, maxSnaps); err != nil {
		merge(sub)
		return res, err
	} else {
		merge(sub)
	}

	xReq := req
	xReq.TargetID = "codex"
	xReq.BaseURL = firstNonEmpty(req.CodexBaseURL, req.BaseURL)
	xReq.Model = firstNonEmpty(req.CodexModel, "gpt-5.4")
	if sub, err := applyQuickstartCodex(xReq, snapDir, maxSnaps); err != nil {
		merge(sub)
		return res, err
	} else {
		merge(sub)
	}

	gReq := req
	gReq.TargetID = "gemini"
	gReq.BaseURL = firstNonEmpty(req.GeminiBaseURL, req.BaseURL)
	gReq.Model = firstNonEmpty(req.GeminiModel, "gemini-2.5-pro")
	if sub, err := applyQuickstartGemini(gReq, snapDir, maxSnaps); err != nil {
		merge(sub)
		return res, err
	} else {
		merge(sub)
	}
	return res, nil
}

func applyQuickstartConfig(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	target := normalizeQuickstartTarget(req.TargetID)
	if req.Env.Kind == envscan.KindSSH {
		return QuickstartApplyResult{TargetID: target}, i18n.NewError(
			"t_err_quickstart_ssh_unsupported",
			"Quickstart local file writer does not support SSH remote environments; configure remote agents inside the SSH workspace",
			nil,
			nil,
		)
	}
	if maxSnaps <= 0 {
		maxSnaps = 30
	}
	if req.PreviewPath != "" {
		paths := PreviewQuickstartTargetPaths(req)
		if len(paths) == 0 || paths[0] != req.PreviewPath {
			return QuickstartApplyResult{}, i18n.NewError("t_agents_drawer_external_modified", "Config file changed externally. Reload from disk before saving.", nil, nil)
		}
	}
	resolved := contract.DefaultRegistry.ResolveID(target)
	if applier, ok := coreQuickstartAppliers[target]; ok {
		return applier(req, snapDir, maxSnaps)
	}
	if applier, ok := coreQuickstartAppliers[resolved]; ok {
		return applier(req, snapDir, maxSnaps)
	}
	if extRes, handled, err := applyExtendedQuickstartConfig(target, req, snapDir, maxSnaps); handled {
		return extRes, err
	}
	return QuickstartApplyResult{TargetID: target}, i18n.NewError("t_err_quickstart_unsupported_target", "Unsupported quickstart target: {target}", i18n.Args{"target": req.TargetID}, nil)
}

func applyQuickstartClaude(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "claude"}
	settingsPath := req.Env.JoinHome(".claude", "settings.json")
	if settingsPath == "" {
		return res, i18n.NewError("t_err_mapper_claude_path_not_found", "Claude Code configuration file path not found", nil, nil)
	}
	beforeSettingsRaw, _ := os.ReadFile(settingsPath)
	obj, err := parseExistingJSONObjectOrEmpty(settingsPath)
	if err != nil {
		return res, i18n.NewError("t_err_mapper_claude_parse_failed", "Failed to parse Claude settings.json", nil, err)
	}
	envMap := mapField(obj, "env")
	if envMap == nil {
		envMap = map[string]any{}
	}

	if baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"); baseURL != "" {
		envMap["ANTHROPIC_BASE_URL"] = baseURL
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey != "" {
		if strings.EqualFold(strings.TrimSpace(req.ClaudeAuthMode), "api_key") {
			envMap["ANTHROPIC_API_KEY"] = apiKey
			delete(envMap, "ANTHROPIC_AUTH_TOKEN")
		} else {
			envMap["ANTHROPIC_AUTH_TOKEN"] = apiKey
			delete(envMap, "ANTHROPIC_API_KEY")
		}
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		obj["model"] = model
	}
	if fast := strings.TrimSpace(req.FastModel); fast != "" {
		envMap["ANTHROPIC_SMALL_FAST_MODEL"] = fast
	}
	// 新手最佳实践：防止长思考超时 + 禁用非必要遥测流量；Windows 下启用原生 PowerShell 工具提升体验
	if stringField(envMap, "API_TIMEOUT_MS") == "" {
		envMap["API_TIMEOUT_MS"] = "3000000"
	}
	envMap["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	if req.Env.Kind == envscan.KindWindows {
		envMap["CLAUDE_CODE_USE_POWERSHELL_TOOL"] = "1"
	}
	if req.DisableClaude1M {
		envMap["CLAUDE_CODE_DISABLE_1M_CONTEXT"] = "1"
	}
	obj["env"] = envMap

	// 写前全量解析所有目标文件（若 VS Code 插件配置损坏，先报错，绝不先写 settings.json 留半套配置）
	var pluginPath string
	var pObj map[string]any
	if req.SyncVSCodePlugin {
		pluginPath = req.Env.JoinHome(".claude", "config.json")
		var perr error
		pObj, perr = parseExistingJSONObjectOrEmpty(pluginPath)
		if perr != nil {
			return res, i18n.NewError("t_err_mapper_claude_parse_failed", "Failed to parse ~/.claude/config.json", nil, perr)
		}
		if stringField(pObj, "primaryApiKey") == "" {
			pObj["primaryApiKey"] = "crs"
		}
	}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	var pOut string
	if req.SyncVSCodePlugin {
		var merr error
		pOut, merr = marshalPrettyJSON(pObj)
		if merr != nil {
			return res, merr
		}
	}

	rb, err := saveRawConfigWithRollback("claude", settingsPath, formats.FormatJSON, out, snapDir, maxSnaps)
	if err != nil {
		return res, err
	}
	res.ClaudeRemovedEnv = DetectClaudeRemovedEnv(string(beforeSettingsRaw), out)
	res.WrittenPaths = append(res.WrittenPaths, settingsPath)
	if rb.SnapshotPath != "" {
		res.BackupPaths = append(res.BackupPaths, rb.SnapshotPath)
	}
	res.RollbackFiles = append(res.RollbackFiles, rb)

	// 可选同步 VS Code / Cursor 的 Claude Code 扩展绕过官方登录弹窗
	if req.SyncVSCodePlugin {
		prb, werr := saveRawConfigWithRollback("claude", pluginPath, formats.FormatJSON, pOut, snapDir, maxSnaps)
		if werr != nil {
			return res, werr
		}
		res.WrittenPaths = append(res.WrittenPaths, pluginPath)
		if prb.SnapshotPath != "" {
			res.BackupPaths = append(res.BackupPaths, prb.SnapshotPath)
		}
		res.RollbackFiles = append(res.RollbackFiles, prb)
	}
	if sp, ok := FindSpec("claude"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartCodex(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: normalizeQuickstartTarget(req.TargetID)}
	configPath := req.Env.JoinHome(".codex", "config.toml")
	authPath := req.Env.JoinHome(".codex", "auth.json")
	if configPath == "" {
		return res, i18n.NewError("t_err_mapper_codex_path_not_found", "Codex config.toml path not found", nil, nil)
	}

	tomlSrc := readFileOrDefault(configPath, "")
	parsed, err := formats.ParseTOML(tomlSrc)
	if err != nil {
		return res, i18n.NewError("t_err_mapper_codex_parse_failed", "Failed to parse Codex config.toml", nil, err)
	}

	patch := func(table, key string, val any) error {
		var perr error
		tomlSrc, perr = formats.PatchTOMLKey(tomlSrc, table, key, val)
		return perr
	}

	if model := strings.TrimSpace(req.Model); model != "" {
		if err := patch("", "model", model); err != nil {
			return res, err
		}
	}
	if effort := strings.TrimSpace(req.CodexReasoningEffort); effort != "" {
		if err := patch("", "model_reasoning_effort", effort); err != nil {
			return res, err
		}
	}
	if sandbox := strings.TrimSpace(req.CodexSandboxMode); sandbox != "" {
		if err := patch("", "sandbox_mode", sandbox); err != nil {
			return res, err
		}
	}
	if approval := strings.TrimSpace(req.CodexApprovalPolicy); approval != "" {
		if err := patch("", "approval_policy", approval); err != nil {
			return res, err
		}
	}

	// 写前先解析 auth.json（若损坏立即中止，绝不先写 config.toml 留半套配置）
	apiKey := strings.TrimSpace(req.APIKey)
	var authOut string
	if apiKey != "" {
		authObj, aerr := parseExistingJSONObjectOrEmpty(authPath)
		if aerr != nil {
			return res, i18n.NewError("t_err_mapper_codex_auth_parse_failed", "Failed to parse Codex auth.json", nil, aerr)
		}
		authObj["OPENAI_API_KEY"] = apiKey
		authObj["auth_mode"] = "apikey"
		var merr error
		authOut, merr = marshalPrettyJSON(authObj)
		if merr != nil {
			return res, merr
		}
	}

	// Codex Responses 接口直接拼接 /responses，根地址自动规范化补全 /v1（保留 /backend-api/codex 与已有 /v1..v4）
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if baseURL != "" {
		providerID := sanitizeCodexProviderID(req.ProviderID)
		if existing := stringField(parsed, "model_provider"); providerID == "custom" && existing != "" && !codexReservedProviders[strings.ToLower(existing)] {
			providerID = existing
		}
		if err := patch("", "model_provider", providerID); err != nil {
			return res, err
		}
		tablePath := "model_providers." + formatTOMLSegment(providerID)
		// 严格写 name = "OpenAI"（对齐官方 codex-rs RemoteCompactionSupport::V2 精确大小写匹配！）
		if err := patch(tablePath, "name", "OpenAI"); err != nil {
			return res, err
		}
		var existingTable map[string]any
		if providers := mapField(parsed, "model_providers"); providers != nil {
			existingTable = mapField(providers, providerID)
		}
		active := stringField(parsed, "model_provider")
		prevBaseURL := stringField(mapField(mapField(parsed, "model_providers"), active), "base_url")
		if active == "" || active == "openai" {
			prevBaseURL = stringField(parsed, "openai_base_url")
		}
		urlChanged := !SameModelEndpoint(prevBaseURL, baseURL)
		if err := patch(tablePath, "base_url", baseURL); err != nil {
			return res, err
		}
		existingCatalog := stringField(existingTable, "model_catalog_url")
		if catalog := strings.TrimSpace(req.CodexCatalogURL); catalog != "" && (urlChanged || (existingCatalog == "" && stringField(parsed, "model_catalog_json") == "")) {
			if err := patch(tablePath, "model_catalog_url", catalog); err != nil {
				return res, err
			}
		} else if existingCatalog != "" && ((req.CodexCatalogUnsupported && !codexCatalogNeedsSync(baseURL, existingCatalog)) || !SameModelEndpoint(stringField(existingTable, "base_url"), baseURL)) {
			if tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "model_catalog_url"); err != nil {
				return res, err
			}
		}
		if urlChanged {
			if tomlSrc, err = cleanCodexStaleCatalogAndWindowKeys(tomlSrc, parsed); err != nil {
				return res, err
			}
		}
		if err := patch(tablePath, "wire_api", "responses"); err != nil {
			return res, err
		}
		// 配合 auth.json 中的 OPENAI_API_KEY + auth_mode="apikey" 使用；必须清除高优先级旧凭据字段（env_key / experimental_bearer_token），避免官方 codex-rs 忽略新 auth.json
		if err := patch(tablePath, "requires_openai_auth", true); err != nil {
			return res, err
		}
		if tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "env_key"); err != nil {
			return res, err
		}
		if tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "experimental_bearer_token"); err != nil {
			return res, err
		}
		for _, key := range []string{"auth", "aws", "gateway_oauth"} {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, key)
			if err != nil {
				return res, err
			}
			provider := mapField(mapField(parsed, "model_providers"), providerID)
			tomlSrc, err = deleteQuickstartTOMLTree(tomlSrc, tablePath+"."+key, mapField(provider, key))
			if err != nil {
				return res, err
			}
		}
		// usage_url is only valid with provider-owned authentication.
		tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "usage_url")
		if err != nil {
			return res, err
		}
		cleaned, checkErr := formats.ParseTOML(tomlSrc)
		if checkErr != nil {
			return res, checkErr
		}
		cleanProvider := mapField(mapField(cleaned, "model_providers"), providerID)
		for _, key := range []string{"auth", "aws", "gateway_oauth", "env_key", "experimental_bearer_token", "usage_url"} {
			if _, exists := cleanProvider[key]; exists {
				return res, fmt.Errorf("cannot safely replace provider authentication field %s", key)
			}
		}
		// 绝大多数中转站仅反代 HTTP SSE，显式关闭 websockets 防止握手超时
		if err := patch(tablePath, "supports_websockets", false); err != nil {
			return res, err
		}
		// 开启 API Key 动态模型目录发现与关闭非受信工具输出兼容选项
		if err := patch("features", "api_key_model_discovery", true); err != nil {
			return res, err
		}
		if err := patch("features", "untrusted_as_tool_output", false); err != nil {
			return res, err
		}
	}

	if req.CodexContextWindowEdited || req.CodexContextWindow != "" {
		tomlSrc, err = patchCodexContextWindow(tomlSrc, VisualConfig{
			ModelContextWindow: req.CodexContextWindow, ContextWindowEdited: true,
		}, "", false)
		if err != nil {
			return res, err
		}
	}

	if req.Env.Kind == envscan.KindWindows {
		winSandbox := strings.TrimSpace(req.CodexWindowsSandbox)
		if winSandbox != "" {
			if err := patch("windows", "sandbox", winSandbox); err != nil {
				return res, err
			}
		} else {
			// 仅在尚未配置 [windows].sandbox 时设置默认的 unelevated 沙箱，避免从 ~ 启动时 elevated 递归重写 NTFS ACL 引发卡顿
			hasWinSandbox := false
			if winTbl := mapField(parsed, "windows"); winTbl != nil && stringField(winTbl, "sandbox") != "" {
				hasWinSandbox = true
			}
			if !hasWinSandbox {
				if err := patch("windows", "sandbox", "unelevated"); err != nil {
					return res, err
				}
			}
		}
	}

	rb1, err := saveRawConfigWithRollback("codex", configPath, formats.FormatTOML, tomlSrc, snapDir, maxSnaps)
	if err != nil {
		return res, err
	}
	res.WrittenPaths = append(res.WrittenPaths, configPath)
	if rb1.SnapshotPath != "" {
		res.BackupPaths = append(res.BackupPaths, rb1.SnapshotPath)
	}
	res.RollbackFiles = append(res.RollbackFiles, rb1)

	if apiKey != "" {
		rb2, werr := saveRawConfigWithRollback("codex", authPath, formats.FormatJSON, authOut, snapDir, maxSnaps)
		if werr != nil {
			return res, werr
		}
		res.WrittenPaths = append(res.WrittenPaths, authPath)
		if rb2.SnapshotPath != "" {
			res.BackupPaths = append(res.BackupPaths, rb2.SnapshotPath)
		}
		res.RollbackFiles = append(res.RollbackFiles, rb2)
	}

	if sp, ok := FindSpec(res.TargetID); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartGemini(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "gemini"}
	envPath := req.Env.JoinHome(".gemini", ".env")
	settingsPath := req.Env.JoinHome(".gemini", "settings.json")
	if envPath == "" {
		return res, i18n.NewError("t_err_mapper_gemini_env_not_found", "Gemini .env path not found", nil, nil)
	}

	// 写前先解析并校验 settings.json，绝不吞掉损坏错误或先写 .env 留下半套配置
	sObj, serr := parseExistingJSONObjectOrEmpty(settingsPath)
	if serr != nil {
		return res, i18n.NewError("t_err_mapper_gemini_parse_failed", "Failed to parse Gemini settings.json", nil, serr)
	}
	sec := mapField(sObj, "security")
	if sec == nil {
		sec = map[string]any{}
		sObj["security"] = sec
	}
	auth := mapField(sec, "auth")
	if auth == nil {
		auth = map[string]any{}
		sec["auth"] = auth
	}
	auth["selectedType"] = "gemini-api-key"
	sOut, merr := marshalPrettyJSON(sObj)
	if merr != nil {
		return res, merr
	}

	envSrc := readFileOrDefault(envPath, "")
	updates := map[string]string{}
	if v := strings.TrimSpace(req.APIKey); v != "" {
		updates["GEMINI_API_KEY"] = v
	}
	if v := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"); v != "" {
		updates["GOOGLE_GEMINI_BASE_URL"] = v
	}
	if v := strings.TrimSpace(req.Model); v != "" {
		updates["GEMINI_MODEL"] = v
	}
	patchedEnv := formats.PatchEnv(envSrc, updates, nil)
	rb1, err := saveRawConfigWithRollback("gemini", envPath, formats.FormatEnv, patchedEnv, snapDir, maxSnaps)
	if err != nil {
		return res, err
	}
	res.WrittenPaths = append(res.WrittenPaths, envPath)
	if rb1.SnapshotPath != "" {
		res.BackupPaths = append(res.BackupPaths, rb1.SnapshotPath)
	}
	res.RollbackFiles = append(res.RollbackFiles, rb1)

	rb2, werr := saveRawConfigWithRollback("gemini", settingsPath, formats.FormatJSON, sOut, snapDir, maxSnaps)
	if werr != nil {
		return res, werr
	}
	res.WrittenPaths = append(res.WrittenPaths, settingsPath)
	if rb2.SnapshotPath != "" {
		res.BackupPaths = append(res.BackupPaths, rb2.SnapshotPath)
	}
	res.RollbackFiles = append(res.RollbackFiles, rb2)
	if sp, ok := FindSpec("gemini"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartViaVisual(targetID string, req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: targetID}
	spec, ok := FindSpec(targetID)
	if !ok {
		return res, i18n.NewError("t_err_quickstart_unsupported_target", "Unsupported quickstart target: {target}", i18n.Args{"target": targetID}, nil)
	}
	agent := buildSyntheticAgent(spec, req.Env)
	// 记录写前存在性与快照，供全局回滚
	primaryPath := agent.PrimaryConfigPath
	existed := fileExists(primaryPath)
	var preSnap string
	if existed {
		if sm, serr := appcfg.CreateSnapshot(snapDir, targetID, primaryPath, maxSnaps); serr == nil {
			preSnap = sm.SnapPath
		}
	}
	err := ApplyVisualConfig(agent, VisualConfig{
		BaseURL:   strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"),
		APIKey:    strings.TrimSpace(req.APIKey),
		Model:     strings.TrimSpace(req.Model),
		FastModel: strings.TrimSpace(req.FastModel),
		WireAPI:   strings.TrimSpace(req.WireAPI),
	}, snapDir, maxSnaps)
	if err != nil {
		return res, err
	}
	if primaryPath != "" {
		res.WrittenPaths = append(res.WrittenPaths, primaryPath)
		if preSnap != "" {
			res.BackupPaths = append(res.BackupPaths, preSnap)
		}
		res.RollbackFiles = append(res.RollbackFiles, appcfg.RollbackFileEntry{
			TargetPath:    primaryPath,
			SnapshotPath:  preSnap,
			ExistedBefore: existed,
			Kind:          "file",
		})
	}
	res.ReloadHint = localizedReloadHint(spec)
	return res, nil
}

func buildSyntheticAgent(spec AgentSpec, env envscan.Environment) DiscoveredAgent {
	files := make([]DiscoveredFile, 0, len(spec.ConfigFiles))
	primary := ""
	for _, cf := range spec.ConfigFiles {
		abs := joinSpecPath(env, cf.BaseDir, cf.RelPath)
		if cf.Primary && primary == "" {
			primary = abs
		}
		files = append(files, DiscoveredFile{
			Spec:    cf,
			AbsPath: abs,
			Exists:  fileExists(abs),
			Format:  cf.Format,
		})
	}
	return DiscoveredAgent{
		Key:               env.ID + ":" + spec.ID,
		Spec:              spec,
		Env:               env,
		Files:             files,
		PrimaryConfigPath: primary,
	}
}

func saveRawConfigWithRollback(agentID, path string, format formats.Format, content string, snapDir string, maxSnaps int) (appcfg.RollbackFileEntry, error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_mapper_config_path_empty", "Configuration file path cannot be empty", nil, nil)
	}
	if format == "" {
		format = formats.Detect(cleanPath)
	}
	if err := formats.Validate(format, content); err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_mapper_syntax_validation_failed", "Configuration syntax validation failed", nil, err)
	}
	existed := fileExists(cleanPath)
	snapMeta, err := appcfg.CreateSnapshot(snapDir, agentID, cleanPath, maxSnaps)
	if err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_mapper_snapshot_failed", "Failed to create configuration snapshot", nil, err)
	}
	if err := appcfg.AtomicWriteFile(cleanPath, []byte(content), 0o600); err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_mapper_write_failed", "Failed to write configuration file", nil, err)
	}
	return appcfg.RollbackFileEntry{
		TargetPath:    cleanPath,
		SnapshotPath:  snapMeta.SnapPath,
		ExistedBefore: existed,
		Kind:          "file",
	}, nil
}

func QuickstartAgentID(target string) string {
	if id := contract.DefaultRegistry.ResolveID(target); id != "" {
		return id
	}
	return target
}

func normalizeQuickstartTarget(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "claude"
	}
	return s
}

func sanitizeCodexProviderID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else if r == '-' || r == '.' || r == ' ' {
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" || codexReservedProviders[out] {
		return "custom"
	}
	return out
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func localizedReloadHint(sp AgentSpec) string {
	return strings.TrimSpace(i18n.Lookup("t_registry_agent_"+sp.ID+"_reload_hint", sp.ReloadHint))
}

func deleteQuickstartTOMLTree(src, table string, values map[string]any) (string, error) {
	var err error
	for key, value := range values {
		if child, ok := value.(map[string]any); ok {
			src, err = deleteQuickstartTOMLTree(src, table+"."+formatTOMLSegment(key), child)
			if err != nil {
				return "", err
			}
		}
	}
	return formats.DeleteTOMLTable(src, table)
}

// rollbackQuickstartFiles 尝试恢复全部已写文件，返回未恢复项及其快照，供重试和变更历史使用。
func rollbackQuickstartFiles(files []appcfg.RollbackFileEntry) ([]appcfg.RollbackFileEntry, error) {
	var remaining []appcfg.RollbackFileEntry
	var failures []error
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		var err error
		if strings.TrimSpace(f.TargetPath) == "" {
			err = errors.New("rollback target is empty")
		} else if !f.ExistedBefore {
			err = os.Remove(f.TargetPath)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		} else if strings.TrimSpace(f.SnapshotPath) == "" {
			err = errors.New("rollback snapshot is missing")
		} else {
			var raw []byte
			raw, err = os.ReadFile(f.SnapshotPath)
			if err == nil {
				err = appcfg.AtomicWriteFile(f.TargetPath, raw, 0o600)
			}
		}
		if err != nil {
			remaining = append(remaining, f)
			failures = append(failures, fmt.Errorf("%s (snapshot %s): %w", f.TargetPath, f.SnapshotPath, err))
		}
	}
	// Preserve write order for subsequent reverse rollback.
	for l, r := 0, len(remaining)-1; l < r; l, r = l+1, r-1 {
		remaining[l], remaining[r] = remaining[r], remaining[l]
	}
	return remaining, errors.Join(failures...)
}

func rollbackQuickstartResult(res QuickstartApplyResult, cause error) (QuickstartApplyResult, error) {
	remaining, rollbackErr := rollbackQuickstartFiles(res.RollbackFiles)
	res.WrittenPaths, res.BackupPaths, res.RollbackFiles = nil, nil, remaining
	for _, f := range remaining {
		res.WrittenPaths = append(res.WrittenPaths, f.TargetPath)
		if f.SnapshotPath != "" {
			res.BackupPaths = append(res.BackupPaths, f.SnapshotPath)
		}
	}
	if rollbackErr != nil {
		cause = i18n.NewError("t_err_quickstart_rollback_incomplete", "Configuration failed; automatic rollback is incomplete. Recover these files from change history: {files}. {error}", i18n.Args{"files": strings.Join(res.WrittenPaths, ", "), "error": errors.Join(cause, rollbackErr).Error()}, errors.Join(cause, rollbackErr))
	}
	return res, cause
}
