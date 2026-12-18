package registry

import (
	"bytes"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// QuickstartManualGuide 描述需在 IDE/桌面图形界面或终端环境变量中完成配置的引导参数
type QuickstartManualGuide struct {
	IsManualOnly bool   // true 表示该客户端不读取明文磁盘配置文件，仅展示 GUI/环境变量引导
	MenuPath     string // 如 "Ctrl+Shift+J -> Models -> OpenAI API Key"
	BaseURL      string // 已按该客户端 SDK 规则规范化后的 Base URL（自动补或去 /v1）
	APIKey       string
	Model        string
	EnvSnippet   string // 可一键复制的 PowerShell / Bash 环境变量设置片段（如 Copilot / Zed / DSH）
	Note         string // 简短补充提示（如 Roo Code 自动导入键名）
}

// IsQuickstartManualTarget 判断目标客户端是否为纯 GUI 或纯环境变量配置（不写磁盘配置文件）
func IsQuickstartManualTarget(targetID string) bool {
	spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(normalizeQuickstartTarget(targetID))
	return ok && spec.ManualOnly
}

// BuildQuickstartManualGuide 为 GUI 专属客户端或附带环境变量步骤的客户端生成精确可复制参数
func BuildQuickstartManualGuide(req QuickstartApplyRequest) QuickstartManualGuide {
	target := normalizeQuickstartTarget(req.TargetID)
	spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(target)
	if !ok || spec.ManualMenuPath == "" {
		return QuickstartManualGuide{}
	}
	isWin := req.Env.Kind == envscan.KindWindows
	rawURL := strings.TrimSpace(req.BaseURL)
	openAIURL := ensureOpenAIV1BaseURL(rawURL)
	anthropicURL := stripTrailingV1(rawURL)
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		apiKey = "sk-your-api-key"
	}
	model := firstNonEmpty(strings.TrimSpace(req.Model), defaultModelForQuickstartTarget(target))

	envPair := func(pairs [][2]string) string {
		var lines []string
		for _, kv := range pairs {
			cleanVal := sanitizeEnvValue(kv[1])
			if isWin {
				// PowerShell 单引号字面量绝对不解析 $()、$var 或反引号表达式，彻底杜绝命令注入
				lines = append(lines, fmt.Sprintf(`$env:%s = %s`, kv[0], quotePowerShellSingle(cleanVal)))
			} else {
				// POSIX 单引号字面量绝对不解析 $()、反引号或变量展开
				lines = append(lines, fmt.Sprintf(`export %s=%s`, kv[0], quotePosixSingle(cleanVal)))
			}
		}
		return strings.Join(lines, "\n")
	}

	if spec.CopilotBYOKEnv {
		proto := "openai"
		ep := openAIURL
		if looksAnthropicModel(model) && strings.Contains(strings.ToLower(rawURL), "anthropic") {
			proto = "anthropic"
			ep = anthropicURL
		}
		return QuickstartManualGuide{
			IsManualOnly: spec.ManualOnly,
			MenuPath:     spec.ManualMenuPath,
			BaseURL:      ep,
			APIKey:       apiKey,
			Model:        model,
			EnvSnippet: envPair([][2]string{
				{"COPILOT_PROVIDER_TYPE", proto},
				{"COPILOT_PROVIDER_BASE_URL", ep},
				{"COPILOT_PROVIDER_API_KEY", apiKey},
				{"COPILOT_MODEL", model},
			}),
		}
	}

	note := ""
	if target == "amp" || target == "auggie" || target == "junie" || target == "qoder_cli" {
		note = i18n.T("t_quickstart_manual_account")
	}
	snippet := spec.ManualStaticSnippet
	if snippet == "" && spec.RuntimeAPIKeyEnvVar != "" {
		snippet = envPair([][2]string{{spec.RuntimeAPIKeyEnvVar, apiKey}})
	}
	return QuickstartManualGuide{
		IsManualOnly: spec.ManualOnly,
		MenuPath:     spec.ManualMenuPath,
		BaseURL:      openAIURL,
		APIKey:       apiKey,
		Model:        model,
		EnvSnippet:   snippet,
		Note:         note,
	}
}

// QuickstartRuntimeEnv 返回启动依赖环境变量的客户端（Copilot / DSH / Zed / Dyad）时需直接注入到目标进程的键值对
func QuickstartRuntimeEnv(req QuickstartApplyRequest) map[string]string {
	target := normalizeQuickstartTarget(req.TargetID)
	spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(target)
	if !ok {
		return nil
	}
	if target == "trae_cli" {
		path := req.Env.JoinHome(".trae", "trae_config.yaml")
		if req.Env.Kind == envscan.KindWSL {
			if _, unix, ok := envscan.ToWSLUnixPath(path); ok {
				path = unix
			}
		}
		return map[string]string{"TRAE_CONFIG_FILE": path}
	}
	apiKey := sanitizeEnvValue(req.APIKey)
	if apiKey == "" {
		return nil
	}
	if spec.CopilotBYOKEnv {
		rawURL := strings.TrimSpace(req.BaseURL)
		openAIURL := sanitizeEnvValue(ensureOpenAIV1BaseURL(rawURL))
		anthropicURL := sanitizeEnvValue(stripTrailingV1(rawURL))
		model := sanitizeEnvValue(firstNonEmpty(strings.TrimSpace(req.Model), defaultModelForQuickstartTarget(target)))
		proto := "openai"
		ep := openAIURL
		if looksAnthropicModel(model) && strings.Contains(strings.ToLower(rawURL), "anthropic") {
			proto = "anthropic"
			ep = anthropicURL
		}
		return map[string]string{
			"COPILOT_PROVIDER_TYPE":     proto,
			"COPILOT_PROVIDER_BASE_URL": ep,
			"COPILOT_PROVIDER_API_KEY":  apiKey,
			"COPILOT_MODEL":             model,
		}
	}
	if spec.RuntimeAPIKeyEnvVar != "" {
		return map[string]string{spec.RuntimeAPIKeyEnvVar: apiKey}
	}
	return nil
}

// AgentCLIStartup is shared by the agent card and Quickstart. A CLI binary name is still used for discovery.
func AgentCLIStartup(agentID, command string, env envscan.Environment) (string, map[string]string) {
	if QuickstartAgentID(agentID) != "trae_cli" || strings.TrimSpace(command) == "" {
		return command, nil
	}
	return command + " interactive", QuickstartRuntimeEnv(QuickstartApplyRequest{TargetID: agentID, Env: env})
}

// QuickstartProtocol 使用与各客户端配置生成器相同的协议选择条件。
func QuickstartProtocol(req QuickstartApplyRequest) appcfg.Protocol {
	target := normalizeQuickstartTarget(req.TargetID)
	spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(target)
	if !ok {
		return appcfg.ProtocolOpenAIChat
	}
	model := firstNonEmpty(strings.TrimSpace(req.Model), defaultModelForQuickstartTarget(target))
	raw := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")

	switch spec.ProtocolRule {
	case contract.QSProtocolFixed:
		if spec.FixedProtocol != "" {
			return appcfg.Protocol(spec.FixedProtocol)
		}
	case contract.QSProtocolAnthropicOnURL:
		if looksAnthropicModel(model) && strings.Contains(strings.ToLower(raw), "anthropic") {
			return appcfg.ProtocolAnthropicMessages
		}
	case contract.QSProtocolAnthropicNoV1:
		if looksAnthropicModel(model) && !strings.HasSuffix(raw, "/v1") {
			return appcfg.ProtocolAnthropicMessages
		}
	case contract.QSProtocolAnthropicOrCodex:
		if looksAnthropicModel(model) && !strings.HasSuffix(raw, "/v1") {
			return appcfg.ProtocolAnthropicMessages
		}
		if looksCodexResponsesModel(model) {
			return appcfg.ProtocolOpenAIResponses
		}
	}
	return appcfg.ProtocolOpenAIChat
}

// QuickstartProbeBaseURL 与保存后客户端所用的接口根地址保持一致。
func QuickstartProbeBaseURL(req QuickstartApplyRequest) string {
	p := QuickstartProtocol(req)
	if p == appcfg.ProtocolOpenAIChat || p == appcfg.ProtocolOpenAIResponses {
		return ensureOpenAIV1BaseURL(req.BaseURL)
	}
	if p == appcfg.ProtocolAnthropicMessages {
		if spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(normalizeQuickstartTarget(req.TargetID)); ok {
			switch spec.AnthropicProbeMode {
			case contract.QSProbeEnsureV1:
				return ensureOpenAIV1BaseURL(req.BaseURL)
			case contract.QSProbeKeepRaw:
				return strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
			}
		}
		return stripTrailingV1(req.BaseURL)
	}
	return strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
}

func sanitizeEnvValue(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\x00", "")
	return s
}

func quotePowerShellSingle(s string) string {
	return QuotePowerShellLiteral(s)
}

// QuotePowerShellLiteral 对齐 PowerShell IsSingleQuote，保留原值并转义全部五种单引号。
func QuotePowerShellLiteral(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

func quotePosixSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var extendedQuickstartAppliers = map[string]quickstartTargetApplier{
	"vscode_claude": func(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
		vReq := req
		vReq.SyncVSCodePlugin = true
		sub, err := applyQuickstartClaude(vReq, snapDir, maxSnaps)
		sub.TargetID = "vscode_claude"
		return sub, err
	},
	"antigravity":     applyQuickstartAntigravity,
	"antigravity_cli": applyQuickstartAntigravity,
	"droid":       applyQuickstartDroid,
	"pi":          applyQuickstartPi,
	"omp":         applyQuickstartOMP,
	"kimi":        applyQuickstartKimi,
	"qwen_code":   applyQuickstartQwenCode,
	"codebuddy":   applyQuickstartCodeBuddy,
	"crush":       applyQuickstartCrush,
	"goose":            applyQuickstartGoose,
	"goose_desktop":    applyQuickstartGoose,
	"aider":       applyQuickstartAider,
	"forge":       applyQuickstartForge,
	"kode":        applyQuickstartKode,
	"mcode": func(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
		return applyQuickstartViaVisual("mcode", req, snapDir, maxSnaps)
	},
	"openhands":       applyQuickstartOpenHands,
	"openinterpreter": applyQuickstartOpenInterpreter,
	"openclaw":         applyQuickstartOpenClaw,
	"openclaw_desktop": applyQuickstartOpenClaw,
	"workbuddy":        applyQuickstartWorkBuddy,
	"zcode":            applyQuickstartZCode,
	"zcode_cli":        applyQuickstartZCode,
	"dsh":             applyQuickstartDSH,
	"hermes":          applyQuickstartHermes,
	"zed":             applyQuickstartZed,
	"cline":           applyQuickstartCline,
	"cline_cli":       applyQuickstartCline,
	"roo":             applyQuickstartRoo,
	"kilocode":        applyQuickstartKiloCode,
	"kilo_cli":        applyQuickstartKiloCode,
	"continue":        applyQuickstartContinue,
}

func applyExtendedQuickstartConfig(target string, req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, bool, error) {
	if applier, ok := extendedQuickstartAppliers[target]; ok {
		res, err := applier(req, snapDir, maxSnaps)
		return res, true, err
	}
	if applier, ok := ecosystemQuickstartAppliers[target]; ok {
		res, err := applier(req, snapDir, maxSnaps)
		return res, true, err
	}
	resolved := contract.DefaultRegistry.ResolveID(target)
	if resolved != "" && resolved != target {
		if applier, ok := extendedQuickstartAppliers[resolved]; ok {
			res, err := applier(req, snapDir, maxSnaps)
			return res, true, err
		}
		if applier, ok := ecosystemQuickstartAppliers[resolved]; ok {
			res, err := applier(req, snapDir, maxSnaps)
			return res, true, err
		}
	}
	if spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(target); ok && spec.ManualOnly {
		return QuickstartApplyResult{
			TargetID:   target,
			ReloadHint: i18n.Lookup("t_quickstart_manual_apply_hint", "Copy the prepared URL, API Key, and model into the client settings panel."),
		}, true, nil
	}
	return QuickstartApplyResult{}, false, nil
}

// --- 各生态客户端精确原子落盘适配器（严格遵循官方配置文件路径与字段） ---

func applyQuickstartAntigravity(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	// Antigravity Quickstart 实际写入 Antigravity CLI（agy）配置，TargetID 与重载提示统一归属 antigravity_cli
	target := "antigravity_cli"
	res := QuickstartApplyResult{TargetID: target}
	settingsPath := req.Env.JoinHome(".gemini", "antigravity-cli", "settings.json")
	envPath := req.Env.JoinHome(".gemini", ".env")
	model := strings.TrimPrefix(firstNonEmpty(strings.TrimSpace(req.Model), "gemini-2.5-pro"), "models/")

	obj, err := parseExistingJSONObjectOrEmpty(settingsPath)
	if err != nil {
		return res, err
	}
	obj["modelProvider"] = "gemini"
	cmc := mapField(obj, "customModelsConfig")
	if cmc == nil {
		cmc = map[string]any{}
		obj["customModelsConfig"] = cmc
	}
	cm := mapField(cmc, "customModels")
	if cm == nil {
		cm = map[string]any{}
		cmc["customModels"] = cm
	}
	cm["relay"] = map[string]any{
		"modelName": "gemini-api://models/" + model,
		"label":     model,
	}
	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, target, settingsPath, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}

	envSrc := readFileOrDefault(envPath, "")
	updates := map[string]string{"GEMINI_MODEL": model}
	if u := stripTrailingV1(req.BaseURL); u != "" {
		updates["GOOGLE_GEMINI_BASE_URL"] = u
	}
	if k := strings.TrimSpace(req.APIKey); k != "" {
		updates["GEMINI_API_KEY"] = k
	}
	patchedEnv := formats.PatchEnv(envSrc, updates, nil)
	if err := writeQuickstartFile(&res, target, envPath, formats.FormatEnv, patchedEnv, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec(target); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartDroid(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "droid"}
	path := req.Env.JoinHome(".factory", "settings.json")
	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	provider := "openai"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		provider = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}
	label := firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay")
	entry := map[string]any{
		"displayName":     fmt.Sprintf("%s [%s]", model, label),
		"model":           model,
		"baseUrl":         baseURL,
		"apiKey":          strings.TrimSpace(req.APIKey),
		"provider":        provider,
		"maxOutputTokens": 16384,
	}
	existing, _ := obj["customModels"].([]any)
	next := make([]any, 0, len(existing)+1)
	for _, it := range existing {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "model"), model) {
			continue
		}
		next = append(next, it)
	}
	next = append(next, entry)
	obj["customModels"] = next
	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "droid", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("droid"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartPi(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "pi"}
	modelsPath := req.Env.JoinHome(".pi", "agent", "models.json")
	settingsPath := req.Env.JoinHome(".pi", "agent", "settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "gpt-5.4")

	// 避开内置 provider id（openai/anthropic），统一使用 relay 防止 auth.json 凭证覆盖
	apiType := "openai-completions"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		apiType = "anthropic-messages"
		baseURL = stripTrailingV1(req.BaseURL)
	} else if looksCodexResponsesModel(model) {
		apiType = "openai-responses"
	}

	// 写前先全量解析两份 JSON，防止 models.json 写入后因 settings.json 损坏留半套配置
	mObj, err := parseExistingJSONObjectOrEmpty(modelsPath)
	if err != nil {
		return res, err
	}
	sObj, err := parseExistingJSONObjectOrEmpty(settingsPath)
	if err != nil {
		return res, err
	}
	providers := mapField(mObj, "providers")
	if providers == nil {
		providers = map[string]any{}
		mObj["providers"] = providers
	}
	providers["relay"] = map[string]any{
		"name":    firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay"),
		"baseUrl": baseURL,
		"api":     apiType,
		"apiKey":  strings.TrimSpace(req.APIKey),
		"models": []any{
			map[string]any{
				"id":        model,
				"name":      model,
				"reasoning": true,
				"input":     []string{"text", "image"},
			},
		},
	}
	mOut, err := marshalPrettyJSON(mObj)
	if err != nil {
		return res, err
	}
	sObj["defaultProvider"] = "relay"
	sObj["defaultModel"] = model
	sOut, err := marshalPrettyJSON(sObj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "pi", modelsPath, formats.FormatJSON, mOut, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "pi", settingsPath, formats.FormatJSON, sOut, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("pi"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartOMP(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "omp"}
	modelsPath := req.Env.JoinHome(".omp", "agent", "models.yml")
	cfgPath := req.Env.JoinHome(".omp", "agent", "config.yml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "gpt-5.4")

	apiType := "openai-completions"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		apiType = "anthropic-messages"
		baseURL = stripTrailingV1(req.BaseURL)
	} else if looksCodexResponsesModel(model) {
		apiType = "openai-responses"
	}

	doc, err := parseExistingYAMLMapOrEmpty(modelsPath)
	if err != nil {
		return res, err
	}
	cfgDoc, err := parseExistingYAMLMapOrEmpty(cfgPath)
	if err != nil {
		return res, err
	}
	providers, _ := doc["providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
		doc["providers"] = providers
	}
	providers["relay"] = map[string]any{
		"baseUrl": baseURL,
		"api":     apiType,
		"apiKey":  strings.TrimSpace(req.APIKey),
		"auth":    "apiKey",
		"models": []any{
			map[string]any{
				"id":        model,
				"name":      model,
				"reasoning": apiType == "openai-responses",
				"input":     []string{"text"},
			},
		},
	}
	out, err := marshalYAMLDoc(doc)
	if err != nil {
		return res, err
	}

	// 同步在 ~/.omp/agent/config.yml 启用 modelRoles.default = "relay/<model>"，确保启动即使用新模型
	roles, _ := cfgDoc["modelRoles"].(map[string]any)
	if roles == nil {
		roles = map[string]any{}
		cfgDoc["modelRoles"] = roles
	}
	roles["default"] = "relay/" + model
	cfgOut, err := marshalYAMLDoc(cfgDoc)
	if err != nil {
		return res, err
	}

	if err := writeQuickstartFile(&res, "omp", modelsPath, formats.FormatYAML, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "omp", cfgPath, formats.FormatYAML, cfgOut, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("omp"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func resolveKimiConfigPath(env envscan.Environment) string {
	legacyPath := env.JoinHome(".kimi", "config.toml")
	newDir := env.JoinHome(".kimi-code")
	if fileExists(legacyPath) && !isExistingDir(newDir) {
		return legacyPath
	}
	return env.JoinHome(".kimi-code", "config.toml")
}

func applyQuickstartKimi(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "kimi"}
	path := resolveKimiConfigPath(req.Env)
	model := firstNonEmpty(strings.TrimSpace(req.Model), "kimi-k2.5")

	provType := "openai"
	if path == req.Env.JoinHome(".kimi", "config.toml") {
		provType = "openai_legacy"
	}
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	maxCtx := 262144
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		provType = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
		maxCtx = 200000
	}

	tomlSrc, err := readOptionalConfig(path, "")
	if err != nil {
		return res, err
	}
	if _, err := formats.ParseTOML(tomlSrc); err != nil {
		return res, err
	}
	for _, p := range []struct {
		tbl, key string
		val      any
	}{
		{"", "default_model", "relay"},
		{"", "default_thinking", false},
		{"providers.relay", "type", provType},
		{"providers.relay", "base_url", baseURL},
		{"providers.relay", "api_key", strings.TrimSpace(req.APIKey)},
		{"models.relay", "provider", "relay"},
		{"models.relay", "model", model},
		{"models.relay", "max_context_size", maxCtx},
	} {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, p.tbl, p.key, p.val)
		if err != nil {
			return res, err
		}
	}
	if err := writeQuickstartFile(&res, "kimi", path, formats.FormatTOML, tomlSrc, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("kimi"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartQwenCode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "qwen_code"}
	path := req.Env.JoinHome(".qwen", "settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "gpt-5.4")
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	mp, err := checkedChild(obj, "modelProviders")
	if err != nil {
		return res, err
	}
	list, ok := mp["openai"].([]any)
	if !ok && mp["openai"] != nil {
		return res, invalidProviderConfig()
	}
	p := nestedProvider{qwenModels: list, qwenIndex: -1, modelPath: []string{"model", "name"}}
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return res, invalidProviderConfig()
		}
		if stringField(entry, "id") == model && stringField(entry, "baseUrl") == baseURL {
			if p.qwenIndex >= 0 {
				return res, invalidProviderConfig()
			}
			p.qwenIndex = i
		}
	}
	p.keyPath = []string{"env", qwenCredentialKey(obj, p.qwenIndex)}
	fields, err := patchQwenSelection(p, obj, VisualConfig{Model: model, BaseURL: baseURL})
	if err != nil {
		return res, err
	}
	if version, _ := obj["$version"].(float64); version < 4 {
		fields = append(fields, providerPatch{[]string{"$version"}, 4})
	}
	if key := strings.TrimSpace(req.APIKey); key != "" {
		fields = append(fields, providerPatch{p.keyPath, key})
	}
	raw, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	out, err := patchProviderFields(raw, fields)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "qwen_code", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("qwen_code"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartCodeBuddy(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "codebuddy"}
	modelsPath := req.Env.JoinHome(".codebuddy", "models.json")
	settingsPath := req.Env.JoinHome(".codebuddy", "settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	openAIURL := ensureOpenAIV1BaseURL(req.BaseURL)
	chatURL := openAIURL + "/chat/completions"

	mObj, err := parseExistingJSONObjectOrEmpty(modelsPath)
	if err != nil {
		return res, err
	}
	sObj, err := parseExistingJSONObjectOrEmpty(settingsPath)
	if err != nil {
		return res, err
	}
	existing, _ := mObj["models"].([]any)
	next := make([]any, 0, len(existing)+1)
	for _, it := range existing {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "id"), model) {
			continue
		}
		next = append(next, it)
	}
	next = append(next, map[string]any{
		"id":               model,
		"name":             model + " relay",
		"vendor":           "OpenAI",
		"url":              chatURL,
		"apiKey":           strings.TrimSpace(req.APIKey),
		"maxInputTokens":   200000,
		"maxOutputTokens":  32000,
		"supportsToolCall": true,
		"supportsImages":   true,
	})
	mObj["models"] = next
	mObj["availableModels"] = []string{model}
	mOut, err := marshalPrettyJSON(mObj)
	if err != nil {
		return res, err
	}
	sObj["model"] = model
	envMap := mapField(sObj, "env")
	if envMap == nil {
		envMap = map[string]any{}
		sObj["env"] = envMap
	}
	envMap["CODEBUDDY_BASE_URL"] = openAIURL
	if k := strings.TrimSpace(req.APIKey); k != "" {
		envMap["CODEBUDDY_API_KEY"] = k
	}
	sOut, err := marshalPrettyJSON(sObj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "codebuddy", modelsPath, formats.FormatJSON, mOut, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "codebuddy", settingsPath, formats.FormatJSON, sOut, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("codebuddy"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartCrush(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "crush"}
	path := req.Env.JoinXDGConfig("crush", "crush.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	smallModel := firstNonEmpty(strings.TrimSpace(req.FastModel), model)
	provID := sanitizeCodexProviderID(req.ProviderID)
	if provID == "custom" {
		provID = "relay"
	}

	provType := "openai-compat"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		provType = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	obj["$schema"] = "https://charm.land/crush.json"
	providers := mapField(obj, "providers")
	if providers == nil {
		providers = map[string]any{}
		obj["providers"] = providers
	}
	modelItem := map[string]any{
		"id":                     model,
		"name":                   model,
		"context_window":         200000,
		"default_max_tokens":     32000,
		"can_reason":             true,
		"supports_attachments":   true,
		"cost_per_1m_in":         0,
		"cost_per_1m_out":        0,
		"cost_per_1m_in_cached":  0,
		"cost_per_1m_out_cached": 0,
	}
	if provType == "openai-compat" {
		modelItem["reasoning_levels"] = []string{"low", "medium", "high"}
		modelItem["default_reasoning_effort"] = "medium"
	}
	providers[provID] = map[string]any{
		"name":     firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay"),
		"type":     provType,
		"base_url": baseURL,
		"api_key":  strings.TrimSpace(req.APIKey),
		"models":   []any{modelItem},
	}
	models := mapField(obj, "models")
	if models == nil {
		models = map[string]any{}
		obj["models"] = models
	}
	models["large"] = map[string]any{"model": model, "provider": provID}
	models["small"] = map[string]any{"model": smallModel, "provider": provID}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "crush", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("crush"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func resolveGoosePaths(env envscan.Environment) (configPath, secretsPath string) {
	if env.Kind == envscan.KindWindows {
		return env.JoinAppData("Block", "goose", "config", "config.yaml"),
			env.JoinAppData("Block", "goose", "config", "secrets.yaml")
	}
	return env.JoinXDGConfig("goose", "config.yaml"),
		env.JoinXDGConfig("goose", "secrets.yaml")
}

func applyQuickstartGoose(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	target := "goose"
	if normalizeQuickstartTarget(req.TargetID) == "goose_desktop" {
		target = "goose_desktop"
	}
	res := QuickstartApplyResult{TargetID: target}
	cfgPath, secPath := resolveGoosePaths(req.Env)
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	useAnthropic := looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1")
	provName := "openai"
	if useAnthropic {
		provName = "anthropic"
	}

	cfgDoc, err := parseExistingYAMLMapOrEmpty(cfgPath)
	if err != nil {
		return res, err
	}
	var secOut string
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey != "" {
		secDoc, serr := parseExistingYAMLMapOrEmpty(secPath)
		if serr != nil {
			return res, serr
		}
		if useAnthropic {
			secDoc["ANTHROPIC_API_KEY"] = apiKey
		} else {
			secDoc["OPENAI_API_KEY"] = apiKey
		}
		var merr error
		secOut, merr = marshalYAMLDoc(secDoc)
		if merr != nil {
			return res, merr
		}
	}
	cfgDoc["active_provider"] = provName
	cfgDoc["GOOSE_DISABLE_KEYRING"] = true
	providers, _ := cfgDoc["providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
		cfgDoc["providers"] = providers
	}
	providers[provName] = map[string]any{
		"enabled":    true,
		"model":      model,
		"configured": true,
	}
	if useAnthropic {
		cfgDoc["ANTHROPIC_HOST"] = stripTrailingV1(req.BaseURL)
	} else {
		cfgDoc["OPENAI_BASE_URL"] = ensureOpenAIV1BaseURL(req.BaseURL)
	}
	cfgOut, err := marshalYAMLDoc(cfgDoc)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, target, cfgPath, formats.FormatYAML, cfgOut, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if apiKey != "" {
		if err := writeQuickstartFile(&res, target, secPath, formats.FormatYAML, secOut, snapDir, maxSnaps); err != nil {
			return res, err
		}
	}
	if sp, ok := FindSpec(target); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartAider(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "aider"}
	path := req.Env.JoinHome(".aider.conf.yml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	if !strings.Contains(model, "/") {
		model = "openai/" + model
	}

	doc, err := parseExistingYAMLMapOrEmpty(path)
	if err != nil {
		return res, err
	}
	doc["model"] = model
	if u := ensureOpenAIV1BaseURL(req.BaseURL); u != "" {
		doc["openai-api-base"] = u
	}
	if k := strings.TrimSpace(req.APIKey); k != "" {
		doc["openai-api-key"] = k
	}
	doc["show-model-warnings"] = false

	out, err := marshalYAMLDoc(doc)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "aider", path, formats.FormatYAML, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("aider"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartForge(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "forge"}
	tomlPath := req.Env.JoinHome(".forge", ".forge.toml")
	envPath := req.Env.JoinHome(".forge", ".env")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	respType := "OpenAI"
	chatPath := "chat/completions"
	if looksAnthropicModel(model) && strings.Contains(strings.ToLower(req.BaseURL), "anthropic") {
		respType = "Anthropic"
		chatPath = "messages"
	}

	// 严格解析已有 .forge.toml，损坏即报错不静默覆盖，并保留其他自定义 providers 与顶层字段
	existingRaw := readFileOrDefault(tomlPath, "")
	doc, err := formats.ParseTOML(existingRaw)
	if err != nil {
		return res, err
	}
	var nextProviders []map[string]any
	if rawList, ok := doc["providers"].([]map[string]any); ok {
		for _, item := range rawList {
			if strings.EqualFold(fmt.Sprint(item["id"]), "relay") {
				continue
			}
			nextProviders = append(nextProviders, item)
		}
	} else if rawAny, ok := doc["providers"].([]any); ok {
		for _, it := range rawAny {
			if m, ok := it.(map[string]any); ok {
				if strings.EqualFold(fmt.Sprint(m["id"]), "relay") {
					continue
				}
				nextProviders = append(nextProviders, m)
			}
		}
	}
	nextProviders = append(nextProviders, map[string]any{
		"id":            "relay",
		"url":           baseURL + "/" + chatPath,
		"models":        baseURL + "/models",
		"response_type": respType,
		"api_key_var":   "RELAY_API_KEY",
		"auth_methods":  []string{"api_key"},
	})
	doc["providers"] = nextProviders
	sess, _ := doc["session"].(map[string]any)
	if sess == nil {
		sess = map[string]any{}
	}
	sess["provider_id"] = "relay"
	sess["model_id"] = model
	doc["session"] = sess

	var tomlBuf bytes.Buffer
	if err := toml.NewEncoder(&tomlBuf).Encode(doc); err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "forge", tomlPath, formats.FormatTOML, tomlBuf.String(), snapDir, maxSnaps); err != nil {
		return res, err
	}

	envSrc := readFileOrDefault(envPath, "")
	updates := map[string]string{
		"OPENAI_URL": baseURL,
	}
	if k := strings.TrimSpace(req.APIKey); k != "" {
		updates["RELAY_API_KEY"] = k
		updates["OPENAI_API_KEY"] = k
	}
	patchedEnv := formats.PatchEnv(envSrc, updates, nil)
	if err := writeQuickstartFile(&res, "forge", envPath, formats.FormatEnv, patchedEnv, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("forge"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartKode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "kode"}
	path := req.Env.JoinHome(".kode.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	prov := "custom-openai"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		prov = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	existing, _ := obj["modelProfiles"].([]any)
	next := make([]any, 0, len(existing)+1)
	for _, it := range existing {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "modelName"), model) {
			continue
		}
		next = append(next, it)
	}
	next = append(next, map[string]any{
		"name":          firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay") + " " + model,
		"provider":      prov,
		"modelName":     model,
		"baseURL":       baseURL,
		"apiKey":        strings.TrimSpace(req.APIKey),
		"maxTokens":     32768,
		"contextLength": 200000,
		"isActive":      true,
		"createdAt":     time.Now().UnixMilli(),
	})
	obj["modelProfiles"] = next
	obj["modelPointers"] = map[string]any{
		"main":    model,
		"task":    model,
		"compact": model,
		"quick":   model,
	}
	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "kode", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("kode"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartOpenHands(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "openhands"}
	path := req.Env.JoinHome(".openhands", "profiles", "relay.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	if !strings.Contains(model, "/") {
		model = "openai/" + model
	}
	// 先解析已有 profile，损坏即拒绝覆盖并保留用户其他无关字段
	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	obj["model"] = model
	obj["base_url"] = ensureOpenAIV1BaseURL(req.BaseURL)
	obj["api_key"] = strings.TrimSpace(req.APIKey)
	if _, ok := obj["max_input_tokens"]; !ok {
		obj["max_input_tokens"] = 200000
	}
	if _, ok := obj["max_output_tokens"]; !ok {
		obj["max_output_tokens"] = 64000
	}
	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "openhands", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("openhands"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartOpenInterpreter(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "openinterpreter"}
	path := req.Env.JoinHome(".openinterpreter", "config.toml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	wire := "chat"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		wire = "messages"
		baseURL = stripTrailingV1(req.BaseURL)
	} else if looksCodexResponsesModel(model) {
		wire = "responses"
	}

	tomlSrc := readFileOrDefault(path, "")
	if _, err := formats.ParseTOML(tomlSrc); err != nil {
		return res, err
	}
	var err error
	patches := []struct {
		tbl, key string
		val      any
	}{
		{"", "model_provider", "relay"},
		{"", "model", model},
		{"", "model_context_window", 200000},
		{"model_providers.relay", "name", firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay")},
		{"model_providers.relay", "base_url", baseURL},
		{"model_providers.relay", "experimental_bearer_token", strings.TrimSpace(req.APIKey)},
		{"model_providers.relay", "wire_api", wire},
	}
	if wire == "messages" {
		patches = append(patches, struct {
			tbl, key string
			val      any
		}{"", "harness", "claude-code"})
	}
	for _, p := range patches {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, p.tbl, p.key, p.val)
		if err != nil {
			return res, err
		}
	}
	if err := writeQuickstartFile(&res, "openinterpreter", path, formats.FormatTOML, tomlSrc, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("openinterpreter"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartOpenClaw(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	target := "openclaw"
	if normalizeQuickstartTarget(req.TargetID) == "openclaw_desktop" {
		target = "openclaw_desktop"
	}
	res := QuickstartApplyResult{TargetID: target}
	path := req.Env.JoinHome(".openclaw", "openclaw.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	provID := sanitizeCodexProviderID(req.ProviderID)
	if provID == "custom" {
		provID = "relay"
	}

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	modelsSec := mapField(obj, "models")
	if modelsSec == nil {
		modelsSec = map[string]any{}
		obj["models"] = modelsSec
	}
	modelsSec["mode"] = "merge"
	providers := mapField(modelsSec, "providers")
	if providers == nil {
		providers = map[string]any{}
		modelsSec["providers"] = providers
	}
	providers[provID] = map[string]any{
		"baseUrl": ensureOpenAIV1BaseURL(req.BaseURL),
		"apiKey":  strings.TrimSpace(req.APIKey),
		"api":     "openai-completions",
		"models": []any{
			map[string]any{
				"id":            model,
				"name":          model,
				"contextWindow": 200000,
				"maxTokens":     64000,
				"reasoning":     true,
				"input":         []string{"text", "image"},
			},
		},
	}
	agentsSec := mapField(obj, "agents")
	if agentsSec == nil {
		agentsSec = map[string]any{}
		obj["agents"] = agentsSec
	}
	defaults := mapField(agentsSec, "defaults")
	if defaults == nil {
		defaults = map[string]any{}
		agentsSec["defaults"] = defaults
	}
	mRef := mapField(defaults, "model")
	if mRef == nil {
		mRef = map[string]any{}
		defaults["model"] = mRef
	}
	mRef["primary"] = provID + "/" + model

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, target, path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec(target); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartWorkBuddy(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "workbuddy"}
	path := req.Env.JoinHome(".workbuddy", "models.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	endpoint := ensureOpenAIV1BaseURL(req.BaseURL) + "/chat/completions"

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	existing, _ := obj["models"].([]any)
	next := make([]any, 0, len(existing)+1)
	for _, it := range existing {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "id"), model) {
			continue
		}
		next = append(next, it)
	}
	next = append(next, map[string]any{
		"id":                model,
		"name":              model,
		"url":               endpoint,
		"apiKey":            strings.TrimSpace(req.APIKey),
		"supportsToolCall":  true,
		"useCustomProtocol": false,
		"maxInputTokens":    200000,
		"maxOutputTokens":   64000,
	})
	obj["models"] = next
	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "workbuddy", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("workbuddy"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartZCode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	target := "zcode"
	if normalizeQuickstartTarget(req.TargetID) == "zcode_cli" {
		target = "zcode_cli"
	}
	res := QuickstartApplyResult{TargetID: target}
	path := req.Env.JoinHome(".zcode", "v2", "provider_config.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	provID := sanitizeCodexProviderID(req.ProviderID)
	if provID == "custom" {
		provID = "relay"
	}

	// 严格对齐 ZCode 官方 provider-config-file-codec.ts Zod .strict() 契约：
	// { schemaVersion: 1, config: { providerOrder, providerConfigRules: { providerRules }, modelConfigRules: { providerModelRules, manualProviderModelRules }, defaultModelSelection } }
	existing, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	if len(existing) > 0 {
		if sv, exists := existing["schemaVersion"]; exists {
			if svFloat, ok := sv.(float64); !ok || svFloat != 1 {
				return res, i18n.NewError("t_err_mapper_syntax_validation_failed", "Unsupported ZCode provider_config.json schemaVersion", nil, nil)
			}
		} else {
			return res, i18n.NewError("t_err_mapper_syntax_validation_failed", "Existing ZCode provider_config.json missing schemaVersion", nil, nil)
		}
	}

	cfg := mapField(existing, "config")
	if cfg == nil {
		cfg = map[string]any{}
	}

	// 确定 ZCode 官方 providerApiTypeDataSchema 枚举值
	apiType := "openai-chat-completions"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		apiType = "anthropic-messages"
		baseURL = stripTrailingV1(req.BaseURL)
	} else if looksCodexResponsesModel(model) {
		apiType = "openai-responses"
	}

	// 合并 providerConfigRules.providerRules（保留其他 provider 规则且保证 providerId 唯一）
	pcr := mapField(cfg, "providerConfigRules")
	var existingPRules []any
	if pcr != nil {
		existingPRules, _ = pcr["providerRules"].([]any)
	}
	nextPRules := make([]any, 0, len(existingPRules)+1)
	for _, it := range existingPRules {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "providerId"), provID) {
			continue
		}
		nextPRules = append(nextPRules, it)
	}
	nextPRules = append(nextPRules, map[string]any{
		"providerId":   provID,
		"providerName": firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay"),
		"enabled":      true,
		"config": map[string]any{
			"group": "standard-personal",
			"access": map[string]any{
				"type":   "api-key",
				"apiKey": strings.TrimSpace(req.APIKey),
			},
			"api": map[string]any{
				"type":    apiType,
				"baseUrl": baseURL,
			},
			"personalModelIds": []string{model},
			"modelOrder":       []string{model},
			"visibility":       "visible",
		},
	})

	// 合并 modelConfigRules（严格防止同一 (providerId, modelId) 同时出现在 smart 与 manual 规则中）
	mcr := mapField(cfg, "modelConfigRules")
	var existingSmart, existingManual []any
	if mcr != nil {
		existingSmart, _ = mcr["providerModelRules"].([]any)
		existingManual, _ = mcr["manualProviderModelRules"].([]any)
	}
	nextSmart := make([]any, 0, len(existingSmart)+1)
	for _, it := range existingSmart {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "providerId"), provID) && strings.EqualFold(stringField(m, "modelId"), model) {
			continue
		}
		nextSmart = append(nextSmart, it)
	}
	nextSmart = append(nextSmart, map[string]any{
		"providerId": provID,
		"modelId":    model,
		"config": map[string]any{
			"enabled": true,
		},
	})
	nextManual := make([]any, 0, len(existingManual))
	for _, it := range existingManual {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "providerId"), provID) && strings.EqualFold(stringField(m, "modelId"), model) {
			continue
		}
		nextManual = append(nextManual, it)
	}

	// 合并 providerOrder
	var nextOrder []string
	seenOrder := false
	if rawOrder, ok := cfg["providerOrder"].([]any); ok {
		for _, it := range rawOrder {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				nextOrder = append(nextOrder, s)
				if strings.EqualFold(s, provID) {
					seenOrder = true
				}
			}
		}
	}
	if !seenOrder {
		nextOrder = append(nextOrder, provID)
	}

	// 严格仅输出 Zod .strict() 允许的键，零非法多余顶层字段
	strictDoc := map[string]any{
		"schemaVersion": 1,
		"config": map[string]any{
			"providerOrder": nextOrder,
			"providerConfigRules": map[string]any{
				"providerRules": nextPRules,
			},
			"modelConfigRules": map[string]any{
				"providerModelRules":       nextSmart,
				"manualProviderModelRules": nextManual,
			},
			"defaultModelSelection": map[string]any{
				"providerId": provID,
				"modelId":    model,
			},
		},
	}

	out, err := marshalPrettyJSON(strictDoc)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, target, path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec(target); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartDSH(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "dsh"}
	path := req.Env.JoinHome(".dsh", "profiles", "web", "cordis.patch.yml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "deepseek-chat")
	apiType := "openai-completions"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		apiType = "anthropic-messages"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	// 严格解析已有 cordis.patch.yml，损坏 YAML 立即报错不静默覆盖，并保留用户其他插件条目与其他供应商
	var entries []map[string]any
	if src := strings.TrimSpace(readFileOrDefault(path, "")); src != "" {
		if err := yaml.Unmarshal([]byte(src), &entries); err != nil {
			return res, i18n.NewError("t_err_mapper_yaml_parse_failed", "Failed to parse DSH cordis.patch.yml", nil, err)
		}
	}

	relayProvider := map[string]any{
		"displayName": firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay"),
		"apiKeyEnv":   "DSH_RELAY_KEY",
		"api":         apiType,
		"baseURL":     baseURL,
		"models": []any{
			map[string]any{
				"id":    model,
				"input": []string{"text"},
			},
		},
	}

	foundLLM := false
	foundLog := false
	for i, item := range entries {
		id := strings.TrimSpace(fmt.Sprint(item["id"]))
		switch id {
		case "llm-pi-ai":
			foundLLM = true
			cfg, _ := item["config"].(map[string]any)
			if cfg == nil {
				cfg = map[string]any{}
				item["config"] = cfg
			}
			provs, _ := cfg["providers"].(map[string]any)
			if provs == nil {
				provs = map[string]any{}
				cfg["providers"] = provs
			}
			provs["relay"] = relayProvider
			entries[i] = item
		case "session-log-deepseek":
			foundLog = true
		}
	}
	if !foundLLM {
		entries = append(entries, map[string]any{
			"id": "llm-pi-ai",
			"config": map[string]any{
				"providers": map[string]any{
					"relay": relayProvider,
				},
			},
		})
	}
	if !foundLog {
		entries = append(entries, map[string]any{
			"id":     "session-log-deepseek",
			"config": map[string]any{"enabled": false},
		})
	}

	content, err := marshalYAMLDoc(entries)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "dsh", path, formats.FormatYAML, content, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("dsh"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func resolveHermesPaths(env envscan.Environment) (configPath, envPath string) {
	if env.Kind == envscan.KindWindows {
		if base := strings.TrimSpace(env.LocalAppDataDir); base != "" {
			return filepath.Join(base, "hermes", "config.yaml"),
				filepath.Join(base, "hermes", ".env")
		}
		return env.JoinHome("AppData", "Local", "hermes", "config.yaml"),
			env.JoinHome("AppData", "Local", "hermes", ".env")
	}
	return env.JoinHome(".hermes", "config.yaml"),
		env.JoinHome(".hermes", ".env")
}

func applyQuickstartHermes(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "hermes"}
	cfgPath, envPath := resolveHermesPaths(req.Env)
	model := firstNonEmpty(strings.TrimSpace(req.Model), "gpt-5.4")
	transport := "chat_completions"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"), "/v1") {
		transport = "anthropic_messages"
		baseURL = stripTrailingV1(req.BaseURL)
	} else if looksCodexResponsesModel(model) {
		transport = "codex_responses"
	}

	doc, err := parseExistingYAMLMapOrEmpty(cfgPath)
	if err != nil {
		return res, err
	}
	providers, _ := doc["providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
		doc["providers"] = providers
	}
	providers["relay"] = map[string]any{
		"api":           baseURL,
		"key_env":       "HERMES_RELAY_KEY",
		"transport":     transport,
		"default_model": model,
	}
	doc["model"] = map[string]any{
		"provider": "custom:relay",
		"default":  model,
	}
	out, err := marshalYAMLDoc(doc)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "hermes", cfgPath, formats.FormatYAML, out, snapDir, maxSnaps); err != nil {
		return res, err
	}

	if k := strings.TrimSpace(req.APIKey); k != "" {
		envSrc := readFileOrDefault(envPath, "")
		patchedEnv := formats.PatchEnv(envSrc, map[string]string{"HERMES_RELAY_KEY": k}, nil)
		if err := writeQuickstartFile(&res, "hermes", envPath, formats.FormatEnv, patchedEnv, snapDir, maxSnaps); err != nil {
			return res, err
		}
	}
	if sp, ok := FindSpec("hermes"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func resolveZedSettingsPath(env envscan.Environment) string {
	if env.Kind == envscan.KindWindows {
		return env.JoinAppData("Zed", "settings.json")
	}
	return env.JoinXDGConfig("zed", "settings.json")
}

func applyQuickstartZed(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "zed"}
	path := resolveZedSettingsPath(req.Env)
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	src := readFileOrDefault(path, "{}\n")

	providerCfg := map[string]any{
		"api_url": baseURL,
		"available_models": []any{
			map[string]any{
				"name":         model,
				"display_name": model + " relay",
				"max_tokens":   200000,
				"capabilities": map[string]any{
					"tools":            true,
					"images":           true,
					"chat_completions": true,
				},
			},
		},
	}
	cur, err := patchJSONCPath(src, []string{"language_models", "openai_compatible", "relay"}, providerCfg)
	if err != nil {
		return res, err
	}
	cur, err = patchJSONCPath(cur, []string{"agent", "default_model"}, map[string]any{
		"provider": "relay",
		"model":    model,
	})
	if err != nil {
		return res, err
	}
	saveFmt := formats.FormatJSON
	if formats.HasJSONCComments(cur) {
		saveFmt = formats.FormatJSONC
	}
	if err := writeQuickstartFile(&res, "zed", path, saveFmt, cur, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("zed"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func newClineProvider(provider, model, base, key string) map[string]any {
	return map[string]any{
		"settings":  map[string]any{"provider": provider, "apiKey": key, "model": model, "baseUrl": base, "contextWindow": 200000, "maxTokens": 32000},
		"updatedAt": time.Now().UTC().Format(time.RFC3339), "tokenSource": "manual",
	}
}

func applyQuickstartCline(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	target := "cline"
	if normalizeQuickstartTarget(req.TargetID) == "cline_cli" {
		target = "cline_cli"
	}
	res := QuickstartApplyResult{TargetID: target}
	path := req.Env.JoinHome(".cline", "data", "settings", "providers.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	// Cline 中 openai-compatible 与 anthropic 两种协议均要求带 /v1
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	provID := "openai-compatible"
	if looksAnthropicModel(model) && strings.Contains(strings.ToLower(req.BaseURL), "anthropic") {
		provID = "anthropic"
	}

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	obj["version"] = 1
	obj["lastUsedProvider"] = provID
	providers := mapField(obj, "providers")
	if providers == nil {
		providers = map[string]any{}
		obj["providers"] = providers
	}
	providers[provID] = newClineProvider(provID, model, baseURL, strings.TrimSpace(req.APIKey))
	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, target, path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec(target); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartRoo(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "roo"}
	path := req.Env.JoinHome("roo-code-settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	// 严格先解析已有配置，损坏 JSON 直接报错不静默覆盖，并保留用户原有其他 apiConfigs 与设置项
	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	pp := mapField(obj, "providerProfiles")
	if pp == nil {
		pp = map[string]any{}
		obj["providerProfiles"] = pp
	}
	apiConfigs := mapField(pp, "apiConfigs")
	if apiConfigs == nil {
		apiConfigs = map[string]any{}
		pp["apiConfigs"] = apiConfigs
	}
	apiConfigs["relay"] = map[string]any{
		"id":                     "relay0001",
		"apiProvider":            "openai",
		"openAiBaseUrl":          ensureOpenAIV1BaseURL(req.BaseURL),
		"openAiApiKey":           strings.TrimSpace(req.APIKey),
		"openAiModelId":          model,
		"openAiStreamingEnabled": true,
		"includeMaxTokens":       false,
		"openAiCustomModelInfo": map[string]any{
			"contextWindow":       200000,
			"maxTokens":           64000,
			"supportsImages":      true,
			"supportsPromptCache": false,
			"inputPrice":          0,
			"outputPrice":         0,
		},
	}
	pp["currentApiConfigName"] = "relay"

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "roo", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("roo"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartKiloCode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	return applyQuickstartOpenCodeFamily(req, snapDir, maxSnaps)
}

func applyQuickstartContinue(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "continue"}
	path := req.Env.JoinHome(".continue", "config.yaml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)

	doc, err := parseExistingYAMLMapOrEmpty(path)
	if err != nil {
		return res, err
	}
	if _, ok := doc["name"]; !ok {
		doc["name"] = "AgentDeck Relay Config"
	}
	if _, ok := doc["version"]; !ok {
		doc["version"] = "1.0.0"
	}
	doc["schema"] = "v1"

	entry := map[string]any{
		"name":         firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay") + " " + model,
		"provider":     "openai",
		"model":        model,
		"apiBase":      baseURL,
		"apiKey":       strings.TrimSpace(req.APIKey),
		"roles":        []string{"chat", "edit", "apply", "summarize"},
		"capabilities": []string{"tool_use", "image_input"},
		"defaultCompletionOptions": map[string]any{
			"contextLength": 200000,
			"maxTokens":     64000,
		},
	}
	existing, _ := doc["models"].([]any)
	next := make([]any, 0, len(existing)+1)
	next = append(next, entry)
	for _, it := range existing {
		if m, ok := it.(map[string]any); ok {
			if strings.EqualFold(fmt.Sprint(m["model"]), model) && strings.EqualFold(fmt.Sprint(m["apiBase"]), baseURL) {
				continue
			}
		}
		next = append(next, it)
	}
	doc["models"] = next

	out, err := marshalYAMLDoc(doc)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "continue", path, formats.FormatYAML, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("continue"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

// --- 共享辅助函数 ---

func writeQuickstartFile(res *QuickstartApplyResult, agentID, path string, format formats.Format, content, snapDir string, maxSnaps int) error {
	if strings.TrimSpace(path) == "" {
		return i18n.NewError("t_err_mapper_config_path_empty", "Configuration file path cannot be empty", nil, nil)
	}
	rb, err := saveRawConfigWithRollback(agentID, filepath.Clean(path), format, content, snapDir, maxSnaps)
	if err != nil {
		return err
	}
	res.WrittenPaths = append(res.WrittenPaths, filepath.Clean(path))
	if rb.SnapshotPath != "" {
		res.BackupPaths = append(res.BackupPaths, rb.SnapshotPath)
	}
	res.RollbackFiles = append(res.RollbackFiles, rb)
	return nil
}

func parseExistingYAMLMapOrEmpty(path string) (map[string]any, error) {
	src := strings.TrimSpace(readFileOrDefault(path, ""))
	if src == "" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := yaml.Unmarshal([]byte(src), &out); err != nil {
		return nil, i18n.NewError("t_err_mapper_yaml_parse_failed", "Failed to parse YAML", nil, err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func marshalYAMLDoc(doc any) (string, error) {
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	_ = enc.Close()
	return b.String(), nil
}

func ensureOpenAIV1BaseURL(raw string) string {
	return NormalizeQuickstartOpenAIBaseURL(raw)
}

// NormalizeQuickstartOpenAIBaseURL 统一预览、保存与启动使用的 OpenAI 兼容地址。
func NormalizeQuickstartOpenAIBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return s
	}
	p := strings.TrimRight(u.Path, "/")
	low := strings.ToLower(p)
	for _, suf := range []string{"/chat/completions", "/responses"} {
		if strings.HasSuffix(low, suf) {
			p = strings.TrimRight(p[:len(p)-len(suf)], "/")
			low = strings.ToLower(p)
		}
	}
	if !strings.HasSuffix(low, "/v1") && !strings.HasSuffix(low, "/v2") && !strings.HasSuffix(low, "/v3") && !strings.HasSuffix(low, "/v4") && !strings.HasSuffix(low, "/backend-api/codex") && !strings.HasSuffix(low, "/v1beta/openai") {
		p += "/v1"
	}
	u.Path, u.RawPath, u.Fragment = p, "", ""
	return u.String()
}

func stripTrailingV1(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	low := strings.ToLower(u)
	if strings.HasSuffix(low, "/v1") {
		return strings.TrimRight(u[:len(u)-3], "/")
	}
	return u
}

func looksAnthropicModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "claude")
}

func looksCodexResponsesModel(model string) bool {
	low := strings.ToLower(model)
	return strings.Contains(low, "codex") || strings.HasPrefix(low, "gpt-5") || strings.HasPrefix(low, "o3") || strings.HasPrefix(low, "o4")
}

func defaultModelForQuickstartTarget(target string) string {
	if spec, ok := contract.DefaultRegistry.LookupQuickstartSpec(target); ok && spec.DefaultModel != "" {
		return spec.DefaultModel
	}
	return "claude-sonnet-4-5"
}
