package registry

import (
	"bytes"
	"encoding/json"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"gopkg.in/yaml.v3"
)

const gatewayPlaceholderAPIKey = "agentdeck-gateway"

var claudeCloudTrackEnvKeys = []string{
	"CLAUDE_CODE_USE_BEDROCK",
	"ANTHROPIC_BEDROCK_BASE_URL",
	"AWS_BEARER_TOKEN_BEDROCK",
	"CLAUDE_CODE_USE_VERTEX",
	"ANTHROPIC_VERTEX_BASE_URL",
	"ANTHROPIC_VERTEX_PROJECT_ID",
	"CLAUDE_CODE_USE_FOUNDRY",
	"ANTHROPIC_FOUNDRY_BASE_URL",
	"ANTHROPIC_FOUNDRY_RESOURCE",
	"ANTHROPIC_FOUNDRY_API_KEY",
	"ANTHROPIC_FOUNDRY_AUTH_TOKEN",
}

// HasClaudeCloudTrack 判断 Claude 扩展环境变量中是否启用了云托管认证轨道（Bedrock / Vertex / Foundry）。
func HasClaudeCloudTrack(extra map[string]string) bool {
	if len(extra) == 0 {
		return false
	}
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		switch strings.ToLower(strings.TrimSpace(extra[k])) {
		case "1", "true", "yes", "on":
			return true
		}
	}
	return false
}

// clearGeminiAuthKeysInExtraEnv 清除 Gemini 扩展环境变量中的历史密钥（GOOGLE_API_KEY / GEMINI_API_KEY），
// 防止更换上游或重置凭据后被 ExtraEnv 写回残留旧密钥。
func clearGeminiAuthKeysInExtraEnv(extra map[string]string) map[string]string {
	if len(extra) == 0 {
		return extra
	}
	out := make(map[string]string, len(extra))
	for k, v := range extra {
		if strings.EqualFold(strings.TrimSpace(k), "GOOGLE_API_KEY") || strings.EqualFold(strings.TrimSpace(k), "GEMINI_API_KEY") {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func clearClaudeCloudTrackInExtraEnv(extra map[string]string) map[string]string {
	if extra == nil {
		extra = map[string]string{}
	}
	for _, k := range claudeCloudTrackEnvKeys {
		extra[k] = ""
	}
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		extra[k] = "0"
	}
	return extra
}

var codexReservedProviders = map[string]bool{
	"openai":                 true,
	"ollama":                 true,
	"lmstudio":               true,
	"amazon-bedrock":         true,
	"amazon-bedrock-runtime": true,
}

var (
	visualConfigReaders = map[string]func(DiscoveredAgent) VisualConfig{
		"claude":           readClaudeVisual,
		"codex":            readCodexVisual,
		"codex_desktop":    readCodexVisual,
		"gemini":           readGeminiVisual,
		"grokbuild":        readGrokVisual,
		"opencode":         readOpenCodeVisual,
		"opencode_desktop": readOpenCodeVisual,
		"antigravity":      readAntigravityVisual,
		"antigravity_cli":  readAntigravityVisual,
	}
	visualConfigWriters = map[string]func(DiscoveredAgent, VisualConfig, string, int) error{
		"claude":           applyClaudeVisual,
		"codex":            applyCodexVisual,
		"codex_desktop":    applyCodexVisual,
		"gemini":           applyGeminiVisual,
		"grokbuild":        applyGrokVisual,
		"opencode":         applyOpenCodeVisual,
		"opencode_desktop": applyOpenCodeVisual,
		"antigravity":      applyAntigravityVisual,
		"antigravity_cli":  applyAntigravityVisual,
	}
)

// ReadVisualConfig 从指定 Agent 的实际配置文件解析出可视化表单模型字段
func ReadVisualConfig(agent DiscoveredAgent) VisualConfig {
	var visual VisualConfig
	canonicalID := contract.DefaultRegistry.ResolveID(agent.Spec.ID)
	if drv, ok := contract.DefaultRegistry.LookupVisualConfig(canonicalID); ok {
		if data, handled := drv.ReadVisual(toAgentDescriptor(agent)); handled {
			visual = fromVisualConfigData(data)
			visual.GatewayActive = isGatewayEndpoint(visual.BaseURL, visual.APIKey)
			return visual
		}
	}
	if editor, matched := providerEditors[canonicalID]; matched {
		if editor.read != nil {
			visual = editor.read(agent)
		}
	} else if reader, ok := visualConfigReaders[canonicalID]; ok {
		visual = reader(agent)
	} else {
		visual = readGenericVisual(agent)
	}
	visual.GatewayActive = isGatewayEndpoint(visual.BaseURL, visual.APIKey)
	return visual
}

// ApplyVisualConfig 将可视化配置以保真局部补丁方式写回目标 Agent 的配置文件
func ApplyVisualConfig(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	// 只有明确编辑阈值的操作才能提交系统环境。合成方案时读回的值不代表写入意图。
	if visual.AutoCompactEdited && agent.configDraft == nil {
		if spec, ok := LookupAutoCompactSpec(agent.Spec.ID); ok && spec.StorageKind == contract.AutoCompactStorageEnv {
			draft, err := LoadConfigDraft(agent)
			if err != nil {
				return err
			}
			if err := draft.ApplyVisual(visual); err != nil {
				return err
			}
			_, err = draft.Save(snapDir, maxSnaps)
			return err
		}
	}
	canonicalID := contract.DefaultRegistry.ResolveID(agent.Spec.ID)
	if drv, ok := contract.DefaultRegistry.LookupVisualConfig(canonicalID); ok {
		return drv.ApplyVisual(toAgentDescriptor(agent), toVisualConfigData(visual), snapDir, maxSnaps)
	}
	if editor, matched := providerEditors[canonicalID]; matched {
		if editor.apply == nil {
			return i18n.NewError("t_provider_raw_only", "Use the file editor or the client's own settings to configure this connection.", nil, nil)
		}
		return editor.apply(agent, visual, snapDir, maxSnaps)
	}
	if writer, ok := visualConfigWriters[canonicalID]; ok {
		return writer(agent, visual, snapDir, maxSnaps)
	}
	return applyGenericVisual(agent, visual, snapDir, maxSnaps)
}

// ApplyProviderProfile 将已保存的供应商方案一键应用到目标 Agent
func ApplyProviderProfile(agent DiscoveredAgent, profile appcfg.ProviderProfile, snapDir string, maxSnaps int) error {
	visual := VisualConfig{
		ReplaceProviderAuth: true,
		BaseURL:             strings.TrimSpace(profile.BaseURL),
		APIKey:              strings.TrimSpace(profile.APIKey),
		Model:               strings.TrimSpace(profile.Model),
		FastModel:           strings.TrimSpace(profile.FastModel),
		WireAPI:             strings.TrimSpace(profile.WireAPI),
		ExtraEnv:            cloneStringMap(profile.Env),
	}
	if profile.Official && visual.BaseURL == "" && visual.APIKey == "" {
		visual.AuthMode = defaultOfficialAuthMode(agent.Spec.ID)
	}
	return ApplyVisualConfig(agent, visual, snapDir, maxSnaps)
}

// SaveRawConfig 先做语法校验，再自动留存历史快照，最后原子落盘原始配置文本
func SaveRawConfig(agentID, path string, format formats.Format, content string, snapDir string, maxSnaps int) error {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return i18n.NewError("t_err_mapper_config_path_empty", "Configuration file path cannot be empty", nil, nil)
	}
	if format == "" {
		format = formats.Detect(cleanPath)
	}
	if err := formats.Validate(format, content); err != nil {
		return i18n.NewError("t_err_mapper_syntax_validation_failed", "Configuration syntax validation failed", nil, err)
	}
	if _, err := appcfg.CreateSnapshot(snapDir, agentID, cleanPath, maxSnaps); err != nil {
		return i18n.NewError("t_err_mapper_snapshot_failed", "Failed to create configuration snapshot", nil, err)
	}
	if err := appcfg.AtomicWriteFile(cleanPath, []byte(content), 0o600); err != nil {
		return i18n.NewError("t_err_mapper_write_failed", "Failed to write configuration file", nil, err)
	}
	InvalidateAgentFileCache(cleanPath)
	return nil
}

// ConfigureGatewayRoute 切换目标 Agent 的本地路由/聚合网关接入或回退至直连上游
func ConfigureGatewayRoute(agent DiscoveredAgent, mode appcfg.RouteMode, gatewayBaseURL, directFallbackURL, directAPIKey string, snapDir string, maxSnaps int) error {
	return ConfigureGatewayRouteWithAuth(agent, mode, gatewayBaseURL, gatewayPlaceholderAPIKey, directFallbackURL, directAPIKey, snapDir, maxSnaps)
}

// ConfigureGatewayRouteWithAuth 切换目标 Agent 的本地网关接入（支持传入本地网关鉴权 Key）或回退至直连上游
func ConfigureGatewayRouteWithAuth(agent DiscoveredAgent, mode appcfg.RouteMode, gatewayBaseURL, gatewayKey, directFallbackURL, directAPIKey string, snapDir string, maxSnaps int) error {
	cur := ReadVisualConfig(agent)
	cur.ReplaceProviderAuth = true
	switch mode {
	case appcfg.RouteRouting, appcfg.RouteAggregation:
		gw := strings.TrimRight(strings.TrimSpace(gatewayBaseURL), "/")
		if gw == "" {
			return i18n.NewError("t_err_mapper_gateway_addr_empty", "Gateway address cannot be empty", nil, nil)
		}
		key := strings.TrimSpace(gatewayKey)
		if key == "" {
			key = gatewayPlaceholderAPIKey
		}
		cur.BaseURL = gw
		cur.APIKey = key
		cur.GatewayActive = true
		cur.AuthMode = defaultAPIKeyAuthMode(agent.Spec.ID)
		if strings.EqualFold(agent.Spec.ID, "claude") {
			cur.ExtraEnv = clearClaudeCloudTrackInExtraEnv(cur.ExtraEnv)
		}
		return ApplyVisualConfig(agent, cur, snapDir, maxSnaps)

	case appcfg.RouteDirect, "":
		fbURL := strings.TrimSpace(directFallbackURL)
		fbKey := strings.TrimSpace(directAPIKey)
		// 若未提供直连恢复参数且当前并非本地网关代理端点，则保留用户现有第三方 BaseURL/APIKey，绝不误清空
		if fbURL == "" && fbKey == "" && !LooksLikeLocalGatewayEndpoint(cur.BaseURL, cur.APIKey, gatewayBaseURL, gatewayKey) {
			cur.GatewayActive = false
			return nil
		}
		cur.BaseURL = fbURL
		cur.APIKey = fbKey
		cur.GatewayActive = false
		if cur.BaseURL == "" && cur.APIKey == "" {
			cur.AuthMode = defaultOfficialAuthMode(agent.Spec.ID)
		} else {
			cur.AuthMode = defaultAPIKeyAuthMode(agent.Spec.ID)
		}
		return ApplyVisualConfig(agent, cur, snapDir, maxSnaps)

	default:
		return i18n.NewError("t_err_mapper_unsupported_route_mode", "Unsupported gateway routing mode: {mode}", i18n.Args{"mode": mode}, nil)
	}
}

// LooksLikeLocalGatewayEndpoint 判断当前 BaseURL / APIKey 是否指向本地 AgentDeck 网关端点
func LooksLikeLocalGatewayEndpoint(baseURL, apiKey, gatewayURL, gatewayKey string) bool {
	key := strings.TrimSpace(apiKey)
	if key == gatewayPlaceholderAPIKey {
		return true
	}
	if gk := strings.TrimSpace(gatewayKey); gk != "" && key == gk {
		return true
	}
	u := strings.ToLower(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if u == "" {
		return false
	}
	if gw := strings.ToLower(strings.TrimRight(strings.TrimSpace(gatewayURL), "/")); gw != "" && strings.HasPrefix(u, gw) {
		return true
	}
	return strings.Contains(u, "/proxy/") &&
		(strings.HasPrefix(u, "http://127.0.0.1") || strings.HasPrefix(u, "http://localhost") || strings.HasPrefix(u, "http://[::1]"))
}

// --- Claude Code 读写映射 ---

func readClaudeVisual(agent DiscoveredAgent) VisualConfig {
	path := resolveRolePath(agent, "settings")
	raw, err := readAgentConfigFile(agent, path)
	if err != nil {
		return VisualConfig{}
	}
	obj, err := formats.ParseJSONObject(string(raw))
	if err != nil {
		return VisualConfig{}
	}

	var v VisualConfig
	v.Model = stringField(obj, "model")
	if envMap := mapField(obj, "env"); envMap != nil {
		v.BaseURL = stringField(envMap, "ANTHROPIC_BASE_URL")
		authToken := stringField(envMap, "ANTHROPIC_AUTH_TOKEN")
		apiKey := stringField(envMap, "ANTHROPIC_API_KEY")
		if authToken != "" {
			v.APIKey = authToken
			v.AuthMode = "auth_token"
		} else if apiKey != "" {
			v.APIKey = apiKey
			v.AuthMode = "api_key"
		} else {
			v.AuthMode = "oauth"
		}
		if v.Model == "" {
			v.Model = stringField(envMap, "ANTHROPIC_MODEL")
		}
		v.FastModel = stringField(envMap, "ANTHROPIC_SMALL_FAST_MODEL")
		v.SonnetModel = stringField(envMap, "ANTHROPIC_DEFAULT_SONNET_MODEL")
		v.OpusModel = stringField(envMap, "ANTHROPIC_DEFAULT_OPUS_MODEL")
		v.HaikuModel = stringField(envMap, "ANTHROPIC_DEFAULT_HAIKU_MODEL")
		v.SubagentModel = stringField(envMap, "CLAUDE_CODE_SUBAGENT_MODEL")
		v.ReasoningModel = stringField(envMap, "ANTHROPIC_REASONING_MODEL")
		v.AutoCompactThreshold = stringField(envMap, "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE")
		if v.FastModel == "" {
			v.FastModel = v.HaikuModel
		}

		extra := map[string]string{}
		for k, val := range envMap {
			switch k {
			case "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY",
				"ANTHROPIC_SMALL_FAST_MODEL", "ANTHROPIC_MODEL",
				"ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL",
				"ANTHROPIC_DEFAULT_HAIKU_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL",
				"ANTHROPIC_REASONING_MODEL", "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE":
				continue
			}
			if s, ok := val.(string); ok {
				extra[k] = s
			}
		}
		if len(extra) > 0 {
			v.ExtraEnv = extra
		}
	} else {
		v.AuthMode = "oauth"
	}
	return v
}

func applyClaudeVisual(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	path := resolveRolePath(agent, "settings")
	if path == "" {
		return i18n.NewError("t_err_mapper_claude_path_not_found", "Claude Code configuration file path not found", nil, nil)
	}
	src := readAgentConfigOrDefault(agent, path, "{}\n")
	obj, err := formats.ParseJSONObject(src)
	if err != nil {
		return i18n.NewError("t_err_mapper_claude_parse_failed", "Failed to parse Claude settings.json", nil, err)
	}

	envMap := mapField(obj, "env")
	if envMap == nil {
		envMap = map[string]any{}
	}

	prev := readClaudeVisual(agent)
	baseURL := strings.TrimSpace(visual.BaseURL)
	baseURLChanged := baseURL != strings.TrimSpace(prev.BaseURL)
	authChanged := visual.ReplaceProviderAuth ||
		strings.TrimSpace(visual.APIKey) != strings.TrimSpace(prev.APIKey) ||
		strings.TrimSpace(visual.AuthMode) != strings.TrimSpace(prev.AuthMode)

	if baseURL != "" {
		envMap["ANTHROPIC_BASE_URL"] = baseURL
		// 仅在新增/变更上游端点或显式替换供应商认证时清除云托管轨道开关，避免仅调压缩阈值等非连接项时破坏原有 Bedrock / Vertex / Foundry 配置
		if baseURLChanged || visual.ReplaceProviderAuth {
			for _, ck := range claudeCloudTrackEnvKeys {
				delete(envMap, ck)
			}
			for _, ck := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
				envMap[ck] = "0"
			}
		}
	} else {
		delete(envMap, "ANTHROPIC_BASE_URL")
	}

	if authChanged {
		useAPIKey := visual.AuthMode == "api_key" ||
			(visual.AuthMode == "" && stringField(envMap, "ANTHROPIC_API_KEY") != "" && stringField(envMap, "ANTHROPIC_AUTH_TOKEN") == "")

		apiKey := strings.TrimSpace(visual.APIKey)
		if apiKey == "" {
			delete(envMap, "ANTHROPIC_AUTH_TOKEN")
			delete(envMap, "ANTHROPIC_API_KEY")
		} else if useAPIKey {
			envMap["ANTHROPIC_API_KEY"] = apiKey
			delete(envMap, "ANTHROPIC_AUTH_TOKEN")
		} else {
			envMap["ANTHROPIC_AUTH_TOKEN"] = apiKey
			if visual.AuthMode == "auth_token" {
				delete(envMap, "ANTHROPIC_API_KEY")
			}
		}
	}

	if model := strings.TrimSpace(visual.Model); model != "" {
		obj["model"] = model
	} else {
		delete(obj, "model")
	}

	if fast := strings.TrimSpace(visual.FastModel); fast != "" {
		envMap["ANTHROPIC_SMALL_FAST_MODEL"] = fast
	} else {
		delete(envMap, "ANTHROPIC_SMALL_FAST_MODEL")
	}

	setOptEnv := func(key, val string) {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			envMap[key] = trimmed
		} else {
			delete(envMap, key)
		}
	}
	setOptEnv("ANTHROPIC_DEFAULT_SONNET_MODEL", visual.SonnetModel)
	setOptEnv("ANTHROPIC_DEFAULT_OPUS_MODEL", visual.OpusModel)
	setOptEnv("ANTHROPIC_DEFAULT_HAIKU_MODEL", visual.HaikuModel)
	setOptEnv("CLAUDE_CODE_SUBAGENT_MODEL", visual.SubagentModel)
	setOptEnv("ANTHROPIC_REASONING_MODEL", visual.ReasoningModel)

	if compactRaw := strings.TrimSpace(visual.AutoCompactThreshold); compactRaw != "" {
		if spec, ok := LookupAutoCompactSpec("claude"); ok {
			norm, cerr := NormalizeAutoCompactValue(spec, compactRaw)
			if cerr != nil {
				return cerr
			}
			envMap[spec.KeyName] = norm
		}
	} else if visual.AutoCompactEdited {
		delete(envMap, "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE")
	}

	for k, val := range visual.ExtraEnv {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if strings.TrimSpace(val) == "" {
			delete(envMap, key)
		} else {
			envMap[key] = val
		}
	}

	if len(envMap) > 0 {
		obj["env"] = envMap
	} else {
		delete(obj, "env")
	}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return err
	}
	return saveAgentConfigFile(agent, path, formats.FormatJSON, out, snapDir, maxSnaps)
}

// --- Codex CLI 读写映射 ---

func readCodexVisual(agent DiscoveredAgent) VisualConfig {
	var v VisualConfig
	configPath := resolveRolePath(agent, "config")
	var provider map[string]any
	providerID := ""
	if raw, err := readAgentConfigFile(agent, configPath); err == nil {
		if doc, err := formats.ParseTOML(string(raw)); err == nil {
			v.Model = stringField(doc, "model")
			v.ModelContextWindow = intTokenStringField(doc, "model_context_window")
			v.AutoCompactThreshold = intTokenStringField(doc, "model_auto_compact_token_limit")
			providerID = stringField(doc, "model_provider")
			provider = mapField(mapField(doc, "model_providers"), providerID)
			v.BaseURL = stringField(provider, "base_url")
			v.WireAPI = firstNonEmptyStr(stringField(provider, "wire_api"), stringField(doc, "wire_api"))
			if providerID == "" || providerID == "openai" {
				v.BaseURL = firstNonEmptyStr(v.BaseURL, stringField(doc, "openai_base_url"))
			}
		}
	}
	switch {
	case stringField(provider, "env_key") != "":
		v.AuthMode = "env_key"
		return v
	case stringField(provider, "experimental_bearer_token") != "":
		v.AuthMode = "bearer_token"
		v.APIKey = stringField(provider, "experimental_bearer_token")
		return v
	case provider["auth"] != nil || provider["aws"] != nil || provider["gateway_oauth"] != nil:
		v.AuthMode = "provider"
		return v
	case !codexRequiresOpenAIAuth(providerID, provider):
		v.AuthMode = "none"
		return v
	}
	if raw, err := readAgentConfigFile(agent, resolveCodexAuthPath(agent, configPath)); err == nil {
		if obj, err := formats.ParseJSONObject(string(raw)); err == nil {
			v.APIKey = stringField(obj, "OPENAI_API_KEY")
			v.AuthMode = stringField(obj, "auth_mode")
			if v.AuthMode == "" {
				if v.APIKey != "" {
					v.AuthMode = "api_key"
				} else if obj["tokens"] != nil {
					v.AuthMode = "chatgpt"
				}
			}
		}
	}
	return v
}

func buildCodexModelCatalogURL(baseURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", err
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(strings.ToLower(cleanPath), "/models") {
		u = u.JoinPath("models")
	} else {
		u.Path = cleanPath
	}
	return u.String(), nil
}

func codexCatalogNeedsSync(prevURL, nextCatalogURL string) bool {
	nextParsed, err := url.Parse(nextCatalogURL)
	if err != nil || nextParsed == nil {
		return true
	}
	prevCatalog, prevErr := buildCodexModelCatalogURL(prevURL)
	if prevErr != nil {
		return true
	}
	prevParsed, err := url.Parse(prevCatalog)
	if err != nil || prevParsed == nil {
		return true
	}
	nextParsed.Scheme = strings.ToLower(nextParsed.Scheme)
	nextParsed.Host = strings.ToLower(nextParsed.Host)
	prevParsed.Scheme = strings.ToLower(prevParsed.Scheme)
	prevParsed.Host = strings.ToLower(prevParsed.Host)
	return prevParsed.String() != nextParsed.String()
}

func intTokenStringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch n := v.(type) {
	case int64:
		if n > 0 {
			return strconv.FormatInt(n, 10)
		}
	case int:
		if n > 0 {
			return strconv.Itoa(n)
		}
	case uint64:
		if n > 0 {
			return strconv.FormatUint(n, 10)
		}
	case float64:
		if n > 0 {
			return strconv.FormatInt(int64(n), 10)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil && i > 0 {
			return strconv.FormatInt(i, 10)
		}
	case string:
		return strings.TrimSpace(n)
	}
	return ""
}

func patchCodexContextWindow(tomlSrc string, visual VisualConfig, prevWindow string, cleanedStale bool) (string, error) {
	windowRaw := strings.TrimSpace(visual.ModelContextWindow)
	prevTrim := strings.TrimSpace(prevWindow)
	if !visual.ContextWindowEdited {
		if cleanedStale || windowRaw == "" || windowRaw == prevTrim {
			return tomlSrc, nil
		}
	}
	if windowRaw != "" {
		norm, err := NormalizeCodexContextWindow(windowRaw)
		if err != nil {
			return "", err
		}
		limit, err := strconv.ParseInt(norm, 10, 64)
		if err != nil {
			return "", err
		}
		return formats.PatchTOMLKey(tomlSrc, "", "model_context_window", limit)
	}
	return formats.DeleteTOMLKey(tomlSrc, "", "model_context_window")
}

func ensureCodexCatalogDiscoveryEnabled(tomlSrc string, parsed map[string]any, force bool) (string, error) {
	features := mapField(parsed, "features")
	explicitFalse := false
	if features != nil {
		if v, ok := features["api_key_model_discovery"].(bool); ok && !v {
			explicitFalse = true
		}
	}
	if !force && !explicitFalse {
		return tomlSrc, nil
	}
	return formats.PatchTOMLKey(tomlSrc, "features", "api_key_model_discovery", true)
}

func patchCodexAutoCompact(tomlSrc string, visual VisualConfig, prevThreshold string, cleanedStale bool) (string, error) {
	compactRaw := strings.TrimSpace(visual.AutoCompactThreshold)
	prevTrim := strings.TrimSpace(prevThreshold)
	if !visual.AutoCompactEdited {
		if cleanedStale || compactRaw == "" || compactRaw == prevTrim {
			return tomlSrc, nil
		}
	}
	if compactRaw != "" {
		spec, ok := LookupAutoCompactSpec("codex")
		if !ok {
			return tomlSrc, nil
		}
		norm, err := NormalizeAutoCompactValue(spec, compactRaw)
		if err != nil {
			return "", err
		}
		limit, err := strconv.ParseInt(norm, 10, 64)
		if err != nil {
			return "", err
		}
		return formats.PatchTOMLKey(tomlSrc, "", spec.KeyName, limit)
	}
	return formats.DeleteTOMLKey(tomlSrc, "", "model_auto_compact_token_limit")
}

func cleanCodexStaleCatalogAndWindowKeys(tomlSrc string, parsed map[string]any) (string, error) {
	var err error
	for _, key := range []string{"model_catalog_json", "model_context_window", "model_auto_compact_token_limit"} {
		if _, exists := parsed[key]; exists {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, "", key)
			if err != nil {
				return "", err
			}
		}
	}
	return tomlSrc, nil
}

func applyCodexVisual(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	configPath := resolveRolePath(agent, "config")
	if configPath == "" {
		return i18n.NewError("t_err_mapper_codex_path_not_found", "Codex config.toml path not found", nil, nil)
	}
	tomlSrc := readAgentConfigOrDefault(agent, configPath, "")
	parsed, err := formats.ParseTOML(tomlSrc)
	if err != nil {
		return i18n.NewError("t_err_mapper_codex_parse_failed", "Failed to parse Codex config.toml", nil, err)
	}

	if model := strings.TrimSpace(visual.Model); model != "" {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, "", "model", model)
		if err != nil {
			return err
		}
	}

	previous := readCodexVisual(agent)
	prevURL := strings.TrimSpace(previous.BaseURL)
	nextURL := strings.TrimSpace(visual.BaseURL)
	urlChanged := prevURL != nextURL
	endpointChanged := !SameModelEndpoint(prevURL, nextURL)
	cleanedStale := false
	upstreamChanged := IsDifferentUpstreamEndpoint(prevURL, nextURL)
	authChanged := visual.ReplaceProviderAuth || strings.TrimSpace(visual.APIKey) != previous.APIKey || normalizeCodexAuthMode(visual.AuthMode) != normalizeCodexAuthMode(previous.AuthMode)
	replaceAuth := upstreamChanged || authChanged
	if upstreamChanged && !authChanged {
		visual.APIKey, visual.AuthMode = "", "none"
	}
	authMode := normalizeCodexAuthMode(visual.AuthMode)
	if strings.TrimSpace(visual.APIKey) != "" && strings.TrimSpace(visual.APIKey) != previous.APIKey {
		authMode = "api_key"
	}
	if replaceAuth && authMode != "chatgpt" && strings.TrimSpace(visual.APIKey) == "" {
		authMode = "none"
	}
	existingProvider := stringField(parsed, "model_provider")
	baseURL := strings.TrimSpace(visual.BaseURL)
	if replaceAuth && baseURL == "" && authMode == "none" {
		baseURL = "https://api.openai.com/v1"
	}
	verifiedCatalogURL := strings.TrimSpace(visual.CodexCatalogURL)
	catalogUnsupported := visual.CodexCatalogUnsupported

	if !urlChanged && !replaceAuth {
		if existingProvider != "" && !codexReservedProviders[strings.ToLower(existingProvider)] {
			tablePath := "model_providers." + formatTOMLSegment(existingProvider)
			var existingTable map[string]any
			if providers := mapField(parsed, "model_providers"); providers != nil {
				existingTable = mapField(providers, existingProvider)
			}
			if previous.WireAPI != "" && !strings.EqualFold(previous.WireAPI, "responses") {
				tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "wire_api", "responses")
				if err != nil {
					return err
				}
			}
			existingCatalog := ""
			if existingTable != nil {
				existingCatalog = strings.TrimSpace(stringField(existingTable, "model_catalog_url"))
			}
			// 仅在主动选择在线目录时覆盖静态目录或用户指定的目录地址。
			if verifiedCatalogURL != "" && (visual.UseOnlineCatalog || (existingCatalog == "" && stringField(parsed, "model_catalog_json") == "")) {
				tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "model_catalog_url", verifiedCatalogURL)
				if err != nil {
					return err
				}
				tomlSrc, err = ensureCodexCatalogDiscoveryEnabled(tomlSrc, parsed, visual.UseOnlineCatalog)
				if err != nil {
					return err
				}
				if visual.UseOnlineCatalog && stringField(parsed, "model_catalog_json") != "" {
					tomlSrc, err = cleanCodexStaleCatalogAndWindowKeys(tomlSrc, parsed)
					if err != nil {
						return err
					}
					cleanedStale = true
				}
			} else if existingCatalog != "" && catalogUnsupported && !codexCatalogNeedsSync(prevURL, existingCatalog) {
				tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "model_catalog_url")
				if err != nil {
					return err
				}
			}
		}
		tomlSrc, err = patchCodexContextWindow(tomlSrc, visual, previous.ModelContextWindow, cleanedStale)
		if err != nil {
			return err
		}
		tomlSrc, err = patchCodexAutoCompact(tomlSrc, visual, previous.AutoCompactThreshold, cleanedStale)
		if err != nil {
			return err
		}
		return saveAgentConfigFile(agent, configPath, formats.FormatTOML, tomlSrc, snapDir, maxSnaps)
	}
	if !replaceAuth && urlChanged && !endpointChanged && baseURL != "" && (existingProvider == "" || strings.EqualFold(existingProvider, "openai")) && stringField(parsed, "openai_base_url") != "" {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, "", "openai_base_url", baseURL)
		if err != nil {
			return err
		}
		tomlSrc, err = patchCodexContextWindow(tomlSrc, visual, previous.ModelContextWindow, cleanedStale)
		if err != nil {
			return err
		}
		tomlSrc, err = patchCodexAutoCompact(tomlSrc, visual, previous.AutoCompactThreshold, cleanedStale)
		if err != nil {
			return err
		}
		return saveAgentConfigFile(agent, configPath, formats.FormatTOML, tomlSrc, snapDir, maxSnaps)
	}

	if baseURL != "" {
		providerID := "custom"
		if existingProvider != "" && !codexReservedProviders[strings.ToLower(existingProvider)] {
			providerID = existingProvider
		}
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, "", "model_provider", providerID)
		if err != nil {
			return err
		}
		tablePath := "model_providers." + formatTOMLSegment(providerID)

		var existingTable map[string]any
		if providers := mapField(parsed, "model_providers"); providers != nil {
			existingTable = mapField(providers, providerID)
		}
		if existingTable == nil || stringField(existingTable, "name") == "" {
			name := "Custom"
			if providerID != "custom" {
				name = providerID
			}
			tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "name", name)
			if err != nil {
				return err
			}
		}
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "base_url", baseURL)
		if err != nil {
			return err
		}
		existingCatalog := ""
		if existingTable != nil {
			existingCatalog = strings.TrimSpace(stringField(existingTable, "model_catalog_url"))
		}
		switch {
		case verifiedCatalogURL != "":
			if (endpointChanged || visual.UseOnlineCatalog || (existingCatalog == "" && stringField(parsed, "model_catalog_json") == "")) && existingCatalog != verifiedCatalogURL {
				tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "model_catalog_url", verifiedCatalogURL)
				if err != nil {
					return err
				}
				tomlSrc, err = ensureCodexCatalogDiscoveryEnabled(tomlSrc, parsed, visual.UseOnlineCatalog)
				if err != nil {
					return err
				}
			} else if visual.UseOnlineCatalog {
				tomlSrc, err = ensureCodexCatalogDiscoveryEnabled(tomlSrc, parsed, true)
				if err != nil {
					return err
				}
			}
		case existingCatalog != "" && (endpointChanged || (catalogUnsupported && !codexCatalogNeedsSync(prevURL, existingCatalog))):
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "model_catalog_url")
			if err != nil {
				return err
			}
		}
		// 仅在真正切换端点/分组（urlChanged）或已验证启用 Codex 在线目录且存在冲突静态目录时清理旧覆盖键；
		// 同上游仅轮换密钥（!urlChanged）严格保留用户主动配置的窗口与本地目录。
		if endpointChanged || (visual.UseOnlineCatalog && verifiedCatalogURL != "" && stringField(parsed, "model_catalog_json") != "") {
			tomlSrc, err = cleanCodexStaleCatalogAndWindowKeys(tomlSrc, parsed)
			if err != nil {
				return err
			}
			cleanedStale = true
		}
		// 写入自定义 model_provider 时移除遗留顶层 openai_base_url，避免冲突
		if stringField(parsed, "openai_base_url") != "" {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, "", "openai_base_url")
			if err != nil {
				return err
			}
		}
		// Codex CLI 仅支持 responses 线协议
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "wire_api", "responses")
		if err != nil {
			return err
		}
		if replaceAuth {
			tomlSrc, err = clearCodexProviderCredentials(tomlSrc, tablePath, existingTable)
			if err != nil {
				return err
			}
			tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "requires_openai_auth", authMode != "none")
			if err != nil {
				return err
			}
		}

	} else {
		if existingProvider != "" && existingProvider != "openai" {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, "", "model_provider")
			if err != nil {
				return err
			}
		}
		if stringField(parsed, "openai_base_url") != "" {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, "", "openai_base_url")
			if err != nil {
				return err
			}
		}
		if chatBase := stringField(parsed, "chatgpt_base_url"); chatBase != "" && !isOfficialEndpointHost("codex", chatBase) {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, "", "chatgpt_base_url")
			if err != nil {
				return err
			}
		}
		if upstreamChanged {
			tomlSrc, err = cleanCodexStaleCatalogAndWindowKeys(tomlSrc, parsed)
			if err != nil {
				return err
			}
			cleanedStale = true
		}
	}

	tomlSrc, err = patchCodexContextWindow(tomlSrc, visual, previous.ModelContextWindow, cleanedStale)
	if err != nil {
		return err
	}
	tomlSrc, err = patchCodexAutoCompact(tomlSrc, visual, previous.AutoCompactThreshold, cleanedStale)
	if err != nil {
		return err
	}

	files := []ConfigProfileFile{{Role: "config", Format: formats.FormatTOML, Exists: true, Content: tomlSrc}}
	if replaceAuth && (baseURL == "" || authMode != "none") {
		authPath := resolveCodexAuthPath(agent, configPath)
		authSrc := readAgentConfigOrDefault(agent, authPath, "{}\n")
		authObj, aerr := formats.ParseJSONObject(authSrc)
		if aerr != nil {
			return i18n.NewError("t_err_mapper_codex_auth_parse_failed", "Failed to parse Codex auth.json", nil, aerr)
		}
		if authMode == "chatgpt" {
			authObj["OPENAI_API_KEY"] = nil
			authObj["auth_mode"] = "chatgpt"
		} else if key := strings.TrimSpace(visual.APIKey); key != "" {
			authObj["OPENAI_API_KEY"] = key
			authObj["auth_mode"] = "apikey"
		} else {
			delete(authObj, "OPENAI_API_KEY")
			delete(authObj, "auth_mode")
		}
		authOut, err := marshalPrettyJSON(authObj)
		if err != nil {
			return err
		}
		files = append(files, ConfigProfileFile{Role: "auth", Format: formats.FormatJSON, Exists: true, Content: authOut})
	}
	_, err = SwitchToConfigProfile("", snapDir, maxSnaps, ConfigProfile{AgentID: agent.Spec.ID, EnvID: agent.Env.ID, Files: files}, agent)
	return err
}

func resolveCodexAuthPath(agent DiscoveredAgent, configPath string) string {
	if f, ok := agent.FileByRole("auth"); ok && strings.TrimSpace(f.AbsPath) != "" {
		return f.AbsPath
	}
	if configPath != "" {
		return filepath.Join(filepath.Dir(configPath), "auth.json")
	}
	return ""
}

// --- Gemini CLI 读写映射 ---

func readGeminiVisual(agent DiscoveredAgent) VisualConfig {
	var v VisualConfig
	envPath := resolveRolePath(agent, "env")
	if raw, err := readAgentConfigFile(agent, envPath); err == nil {
		envMap := formats.ParseEnv(string(raw))
		v.APIKey = envMap["GEMINI_API_KEY"]
		if v.APIKey == "" {
			v.APIKey = envMap["GOOGLE_API_KEY"]
		}
		v.BaseURL = envMap["GOOGLE_GEMINI_BASE_URL"]
		v.Model = envMap["GEMINI_MODEL"]
		extra := map[string]string{}
		for k, val := range envMap {
			switch k {
			case "GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "GEMINI_MODEL":
				continue
			}
			extra[k] = val
		}
		if len(extra) > 0 {
			v.ExtraEnv = extra
		}
	}

	settingsPath := resolveGeminiSettingsPath(agent, envPath)
	if raw, err := readAgentConfigFile(agent, settingsPath); err == nil {
		if obj, perr := formats.ParseJSONObject(string(raw)); perr == nil {
			if sec := mapField(obj, "security"); sec != nil {
				if auth := mapField(sec, "auth"); auth != nil {
					v.AuthMode = stringField(auth, "selectedType")
				}
			}
			if v.Model == "" {
				if mObj := mapField(obj, "model"); mObj != nil {
					v.Model = stringField(mObj, "name")
				} else {
					v.Model = stringField(obj, "model")
				}
			}
		}
	}
	if v.AuthMode == "" {
		if v.APIKey != "" {
			v.AuthMode = "gemini-api-key"
		} else {
			v.AuthMode = "oauth-personal"
		}
	}
	return v
}

func applyGeminiVisual(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	envPath := resolveRolePath(agent, "env")
	if envPath == "" {
		return i18n.NewError("t_err_mapper_gemini_env_not_found", "Gemini .env path not found", nil, nil)
	}
	envSrc := readAgentConfigOrDefault(agent, envPath, "")
	updates := map[string]string{}
	var deletes []string

	setOrDelete := func(key, val string) {
		trimmed := strings.TrimSpace(val)
		if trimmed != "" {
			updates[key] = trimmed
		} else {
			deletes = append(deletes, key)
		}
	}
	setOrDelete("GEMINI_API_KEY", visual.APIKey)
	setOrDelete("GOOGLE_GEMINI_BASE_URL", visual.BaseURL)
	setOrDelete("GEMINI_MODEL", visual.Model)
	if visual.ReplaceProviderAuth {
		// 替换/清理认证来源时一并移除历史遗留的 GOOGLE_API_KEY，避免凭据跨上游泄漏
		if strings.TrimSpace(visual.ExtraEnv["GOOGLE_API_KEY"]) == "" {
			deletes = append(deletes, "GOOGLE_API_KEY")
		}
	}

	for k, val := range visual.ExtraEnv {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if strings.TrimSpace(val) == "" {
			deletes = append(deletes, key)
		} else {
			updates[key] = val
		}
	}

	patchedEnv := formats.PatchEnv(envSrc, updates, deletes)
	if err := saveAgentConfigFile(agent, envPath, formats.FormatEnv, patchedEnv, snapDir, maxSnaps); err != nil {
		return err
	}

	settingsPath := resolveGeminiSettingsPath(agent, envPath)
	if settingsPath != "" {
		settingsSrc := readAgentConfigOrDefault(agent, settingsPath, "{}\n")
		obj, err := formats.ParseJSONObject(settingsSrc)
		if err != nil {
			return i18n.NewError("t_err_mapper_gemini_settings_parse_failed", "Failed to parse Gemini settings.json", nil, err)
		}
		selectedType := strings.TrimSpace(visual.AuthMode)
		if selectedType == "" {
			if strings.TrimSpace(visual.APIKey) != "" {
				selectedType = "gemini-api-key"
			} else {
				selectedType = "oauth-personal"
			}
		}
		sec := mapField(obj, "security")
		if sec == nil {
			sec = map[string]any{}
			obj["security"] = sec
		}
		auth := mapField(sec, "auth")
		if auth == nil {
			auth = map[string]any{}
			sec["auth"] = auth
		}
		auth["selectedType"] = selectedType

		if model := strings.TrimSpace(visual.Model); model != "" {
			if mObj := mapField(obj, "model"); mObj != nil {
				mObj["name"] = model
			}
		}

		out, merr := marshalPrettyJSON(obj)
		if merr != nil {
			return merr
		}
		if err := saveAgentConfigFile(agent, settingsPath, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
			return err
		}
	}
	return nil
}

func resolveGeminiSettingsPath(agent DiscoveredAgent, envPath string) string {
	if f, ok := agent.FileByRole("settings"); ok && strings.TrimSpace(f.AbsPath) != "" {
		return f.AbsPath
	}
	if envPath != "" {
		return filepath.Join(filepath.Dir(envPath), "settings.json")
	}
	return ""
}

// --- Grok Build 读写映射 ---

func readGrokVisual(agent DiscoveredAgent) VisualConfig {
	path := resolveRolePath(agent, "config")
	raw, err := readAgentConfigFile(agent, path)
	if err != nil {
		return VisualConfig{AuthMode: "oauth"}
	}
	doc, err := formats.ParseTOML(string(raw))
	if err != nil {
		return VisualConfig{}
	}

	var v VisualConfig
	var profileName string
	if modelsTable := mapField(doc, "models"); modelsTable != nil {
		profileName = stringField(modelsTable, "default")
	}
	modelEntries := mapField(doc, "model")
	var selected map[string]any
	if modelEntries != nil {
		if profileName != "" {
			selected = mapField(modelEntries, profileName)
		}
		if selected == nil {
			keys := sortedMapKeys(modelEntries)
			for _, k := range keys {
				if tbl := mapField(modelEntries, k); tbl != nil {
					profileName = k
					selected = tbl
					break
				}
			}
		}
	}

	if selected == nil {
		v.Model = profileName
		v.AuthMode = "oauth"
		return v
	}
	v.Model = stringField(selected, "model")
	if v.Model == "" {
		v.Model = profileName
	}
	v.BaseURL = stringField(selected, "base_url")
	v.APIKey = stringField(selected, "api_key")
	v.WireAPI = stringField(selected, "api_backend")
	envKey := stringField(selected, "env_key")
	switch {
	case v.APIKey != "":
		v.AuthMode = "api_key"
	case envKey != "":
		v.AuthMode = "env_key"
		v.ExtraEnv = map[string]string{"env_key": envKey}
	default:
		v.AuthMode = "oauth"
	}
	return v
}

func applyGrokVisual(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	path := resolveRolePath(agent, "config")
	if path == "" {
		return i18n.NewError("t_err_mapper_grok_path_not_found", "Grok Build config.toml path not found", nil, nil)
	}
	tomlSrc := readAgentConfigOrDefault(agent, path, "")
	parsed, err := formats.ParseTOML(tomlSrc)
	if err != nil {
		return i18n.NewError("t_err_mapper_grok_parse_failed", "Failed to parse Grok Build config.toml", nil, err)
	}

	baseURL := strings.TrimSpace(visual.BaseURL)
	apiKey := strings.TrimSpace(visual.APIKey)
	modelName := strings.TrimSpace(visual.Model)

	var existingProfile string
	if modelsTable := mapField(parsed, "models"); modelsTable != nil {
		existingProfile = stringField(modelsTable, "default")
	}

	// 显式切回官方 OAuth 且未指定自定义地址与密钥时，清理模型表并保留其余节（如 mcp_servers）
	if visual.AuthMode == "oauth" && baseURL == "" && apiKey == "" {
		if existingProfile != "" {
			tomlSrc, err = formats.DeleteTOMLTable(tomlSrc, "model."+formatTOMLSegment(existingProfile))
			if err != nil {
				return err
			}
		}
		tomlSrc, err = formats.DeleteTOMLTable(tomlSrc, "models")
		if err != nil {
			return err
		}
		return saveAgentConfigFile(agent, path, formats.FormatTOML, tomlSrc, snapDir, maxSnaps)
	}

	profileName := existingProfile
	if profileName == "" {
		profileName = modelName
	}
	if profileName == "" {
		profileName = "grok-4.7"
	}
	if modelName == "" {
		modelName = profileName
	}

	tomlSrc, err = formats.PatchTOMLKey(tomlSrc, "models", "default", profileName)
	if err != nil {
		return err
	}

	tablePath := "model." + formatTOMLSegment(profileName)
	var existingEntry map[string]any
	if modelEntries := mapField(parsed, "model"); modelEntries != nil {
		existingEntry = mapField(modelEntries, profileName)
	}

	tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "model", modelName)
	if err != nil {
		return err
	}
	if baseURL != "" {
		if existingEntry != nil && IsDifferentUpstreamEndpoint(stringField(existingEntry, "base_url"), baseURL) {
			if !visual.ReplaceProviderAuth && apiKey == stringField(existingEntry, "api_key") {
				apiKey = ""
			}
			visual.ReplaceProviderAuth = true
		}
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "base_url", baseURL)
		if err != nil {
			return err
		}
	}
	if existingEntry == nil || stringField(existingEntry, "name") == "" {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "name", profileName)
		if err != nil {
			return err
		}
	}
	if apiKey != "" {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "api_key", apiKey)
		if err != nil {
			return err
		}
		if visual.ReplaceProviderAuth && existingEntry != nil && stringField(existingEntry, "env_key") != "" {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "env_key")
			if err != nil {
				return err
			}
		}
	} else if envKey := strings.TrimSpace(visual.ExtraEnv["env_key"]); envKey != "" {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "env_key", envKey)
		if err != nil {
			return err
		}
		if visual.ReplaceProviderAuth && existingEntry != nil && stringField(existingEntry, "api_key") != "" {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "api_key")
			if err != nil {
				return err
			}
		}
	} else if visual.ReplaceProviderAuth && existingEntry != nil {
		if stringField(existingEntry, "api_key") != "" {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "api_key")
			if err != nil {
				return err
			}
		}
		if stringField(existingEntry, "env_key") != "" {
			tomlSrc, err = formats.DeleteTOMLKey(tomlSrc, tablePath, "env_key")
			if err != nil {
				return err
			}
		}
	}
	backend := normalizeGrokAPIBackend(visual.WireAPI)
	if strings.TrimSpace(visual.WireAPI) == "" && existingEntry != nil {
		if existingBackend := stringField(existingEntry, "api_backend"); existingBackend != "" {
			backend = normalizeGrokAPIBackend(existingBackend)
		}
	}
	tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "api_backend", backend)
	if err != nil {
		return err
	}
	if existingEntry == nil || existingEntry["context_window"] == nil {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, tablePath, "context_window", 500000)
		if err != nil {
			return err
		}
	}

	return saveAgentConfigFile(agent, path, formats.FormatTOML, tomlSrc, snapDir, maxSnaps)
}

func normalizeGrokAPIBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "responses", "openai_responses", "grok_responses":
		return "responses"
	case "chat", "openai_chat", "chat_completions", "openai_chat_completions":
		return "chat_completions"
	case "anthropic", "anthropic_messages", "claude_messages", "messages":
		return "messages"
	default:
		return strings.TrimSpace(raw)
	}
}

// --- OpenCode 读写映射 ---

func readOpenCodeVisual(agent DiscoveredAgent) VisualConfig {
	path := resolveRolePath(agent, "config")
	raw, err := readAgentConfigFile(agent, path)
	if err != nil {
		return VisualConfig{}
	}
	obj, err := formats.ParseJSONObject(string(raw))
	if err != nil {
		return VisualConfig{}
	}

	var v VisualConfig
	v.Model = stringField(obj, "model")
	v.FastModel = stringField(obj, "small_model")

	providerID := ""
	if p, _, ok := strings.Cut(v.Model, "/"); ok {
		providerID = strings.TrimSpace(p)
	}

	v2Providers := mapField(obj, "providers")
	v1Providers := mapField(obj, "provider")

	var entry map[string]any
	if providerID != "" {
		if v2Providers != nil {
			entry = mapField(v2Providers, providerID)
		}
		if entry == nil && v1Providers != nil {
			entry = mapField(v1Providers, providerID)
		}
	}
	if entry == nil && v2Providers != nil {
		for _, k := range sortedMapKeys(v2Providers) {
			if m := mapField(v2Providers, k); m != nil {
				providerID = k
				entry = m
				break
			}
		}
	}
	if entry == nil && v1Providers != nil {
		for _, k := range sortedMapKeys(v1Providers) {
			if m := mapField(v1Providers, k); m != nil {
				providerID = k
				entry = m
				break
			}
		}
	}

	if entry != nil {
		if settings := mapField(entry, "settings"); settings != nil {
			v.BaseURL = firstNonEmpty(
				stringField(settings, "baseURL"),
				stringField(settings, "base_url"),
			)
			v.APIKey = firstNonEmpty(
				stringField(settings, "apiKey"),
				stringField(settings, "api_key"),
			)
		}
		if opts := mapField(entry, "options"); opts != nil {
			if v.BaseURL == "" {
				v.BaseURL = firstNonEmpty(
					stringField(opts, "baseURL"),
					stringField(opts, "base_url"),
				)
			}
			if v.APIKey == "" {
				v.APIKey = firstNonEmpty(
					stringField(opts, "apiKey"),
					stringField(opts, "api_key"),
				)
			}
		}
		if v.BaseURL == "" {
			v.BaseURL = firstNonEmpty(
				stringField(entry, "baseURL"),
				stringField(entry, "base_url"),
				stringField(entry, "api"),
			)
		}
		if v.APIKey == "" {
			v.APIKey = firstNonEmpty(
				stringField(entry, "apiKey"),
				stringField(entry, "api_key"),
			)
		}
	}

	// 若主配置未内联密钥，回退检查 ~/.local/share/opencode/auth.json
	if v.APIKey == "" && providerID != "" {
		if authFile, ok := agent.FileByRole("auth"); ok && authFile.AbsPath != "" {
			if authRaw, aerr := readAgentConfigFile(agent, authFile.AbsPath); aerr == nil {
				if authObj, perr := formats.ParseJSONObject(string(authRaw)); perr == nil {
					if pAuth := mapField(authObj, providerID); pAuth != nil {
						v.APIKey = firstNonEmpty(
							stringField(pAuth, "key"),
							stringField(pAuth, "apiKey"),
							stringField(pAuth, "token"),
						)
					}
				}
			}
		}
	}
	return v
}

func applyOpenCodeVisual(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	path := resolveRolePath(agent, "config")
	if path == "" {
		return i18n.NewError("t_err_mapper_opencode_path_not_found", "OpenCode configuration file path not found", nil, nil)
	}
	src := readAgentConfigOrDefault(agent, path, "{\n  \"$schema\": \"https://opencode.ai/config.json\"\n}\n")
	obj, err := formats.ParseJSONObject(src)
	if err != nil {
		return i18n.NewError("t_err_mapper_opencode_parse_failed", "Failed to parse OpenCode configuration", nil, err)
	}

	v2Providers := mapField(obj, "providers")
	v1Providers := mapField(obj, "provider")

	providerID := ""
	existingModel := stringField(obj, "model")
	if p, _, ok := strings.Cut(existingModel, "/"); ok {
		providerID = strings.TrimSpace(p)
	}

	modelVal := strings.TrimSpace(visual.Model)
	if modelVal != "" {
		if p, _, ok := strings.Cut(modelVal, "/"); ok && strings.TrimSpace(p) != "" {
			providerID = strings.TrimSpace(p)
		} else {
			if providerID == "" {
				providerID = firstOpenCodeProviderID(v2Providers, v1Providers)
			}
			modelVal = providerID + "/" + modelVal
		}
	} else if providerID == "" {
		providerID = firstOpenCodeProviderID(v2Providers, v1Providers)
	}

	useV2 := v2Providers != nil && mapField(v2Providers, providerID) != nil
	var baseURLPath, apiKeyPath []string
	if useV2 {
		pEntry := mapField(v2Providers, providerID)
		if opts := mapField(pEntry, "options"); opts != nil && (opts["baseURL"] != nil || opts["base_url"] != nil) {
			baseURLPath = []string{"providers", providerID, "options", "baseURL"}
		} else {
			baseURLPath = []string{"providers", providerID, "settings", "baseURL"}
		}
		if pEntry["apiKey"] != nil {
			apiKeyPath = []string{"providers", providerID, "apiKey"}
		} else {
			apiKeyPath = []string{"providers", providerID, "options", "apiKey"}
		}
	} else {
		baseURLPath = []string{"provider", providerID, "options", "baseURL"}
		apiKeyPath = []string{"provider", providerID, "options", "apiKey"}
	}

	rootKey := "provider"
	if useV2 {
		rootKey = "providers"
	}

	cur := src
	if modelVal != "" {
		cur, err = patchJSONCPath(cur, []string{"model"}, modelVal)
		if err != nil {
			return err
		}
	}
	if fast := strings.TrimSpace(visual.FastModel); fast != "" {
		cur, err = patchJSONCPath(cur, []string{"small_model"}, fast)
		if err != nil {
			return err
		}
	}
	if baseURL := strings.TrimSpace(visual.BaseURL); baseURL != "" {
		cur, err = patchJSONCPath(cur, baseURLPath, baseURL)
		if err != nil {
			return err
		}
	} else if providerID != "" {
		// 切回官方 Direct 或清空 BaseURL 时，删除目标 provider 下的端点覆写字段，避免残留本地网关地址
		for _, p := range [][]string{
			baseURLPath,
			{rootKey, providerID, "options", "baseURL"},
			{rootKey, providerID, "options", "base_url"},
			{rootKey, providerID, "settings", "baseURL"},
			{rootKey, providerID, "settings", "base_url"},
			{rootKey, providerID, "baseURL"},
			{rootKey, providerID, "base_url"},
			{rootKey, providerID, "api"},
		} {
			cur, err = deleteJSONPathIfPresent(cur, p)
			if err != nil {
				return err
			}
		}
	}
	if apiKey := strings.TrimSpace(visual.APIKey); apiKey != "" {
		cur, err = patchJSONCPath(cur, apiKeyPath, apiKey)
		if err != nil {
			return err
		}
	} else if providerID != "" {
		// 清空 APIKey 时同步删除配置中的密钥覆写字段
		for _, p := range [][]string{
			apiKeyPath,
			{rootKey, providerID, "options", "apiKey"},
			{rootKey, providerID, "options", "api_key"},
			{rootKey, providerID, "settings", "apiKey"},
			{rootKey, providerID, "settings", "api_key"},
			{rootKey, providerID, "apiKey"},
			{rootKey, providerID, "api_key"},
		} {
			cur, err = deleteJSONPathIfPresent(cur, p)
			if err != nil {
				return err
			}
		}
	}
	if strings.TrimSpace(visual.BaseURL) == "" && strings.TrimSpace(visual.APIKey) == "" && providerID != "" {
		// 若删除网关覆写后产生空壳容器（options/settings/provider.<id>/provider），逐层清理保持原配置文件洁净
		cur, err = pruneEmptyJSONObjects(cur,
			[]string{rootKey, providerID, "options"},
			[]string{rootKey, providerID, "settings"},
			[]string{rootKey, providerID},
			[]string{rootKey},
		)
		if err != nil {
			return err
		}
	}

	saveFmt := formats.FormatJSON
	if strings.HasSuffix(strings.ToLower(path), ".jsonc") || formats.HasJSONCComments(cur) {
		saveFmt = formats.FormatJSONC
	}
	return saveAgentConfigFile(agent, path, saveFmt, cur, snapDir, maxSnaps)
}

func deleteJSONPathIfPresent(src string, path []string) (string, error) {
	if len(path) == 0 || strings.TrimSpace(src) == "" {
		return src, nil
	}
	obj, err := formats.ParseJSONObject(src)
	if err != nil {
		return src, err
	}
	if !hasNestedJSONKey(obj, path) {
		return src, nil
	}
	return formats.DeleteJSONPath(src, path)
}

func pruneEmptyJSONObjects(src string, paths ...[]string) (string, error) {
	// 空对象内部也可能保留用户说明；JSONC 删除字段后保留这些容器，避免连同注释一起裁掉。
	if formats.HasJSONCComments(src) {
		return src, nil
	}
	cur := src
	for _, p := range paths {
		if len(p) == 0 {
			continue
		}
		obj, err := formats.ParseJSONObject(cur)
		if err != nil {
			return cur, err
		}
		val, ok := getNestedJSONValue(obj, p)
		if !ok {
			continue
		}
		if m, isMap := val.(map[string]any); isMap && len(m) == 0 {
			cur, err = formats.DeleteJSONPath(cur, p)
			if err != nil {
				return cur, err
			}
		}
	}
	return cur, nil
}

func hasNestedJSONKey(root map[string]any, path []string) bool {
	_, ok := getNestedJSONValue(root, path)
	return ok
}

func getNestedJSONValue(root map[string]any, path []string) (any, bool) {
	cur := root
	for i := 0; i < len(path)-1; i++ {
		next, ok := cur[path[i]].(map[string]any)
		if !ok || next == nil {
			return nil, false
		}
		cur = next
	}
	v, ok := cur[path[len(path)-1]]
	return v, ok
}

func firstOpenCodeProviderID(v2Providers, v1Providers map[string]any) string {
	if v2Providers != nil {
		for _, k := range sortedMapKeys(v2Providers) {
			if mapField(v2Providers, k) != nil {
				return k
			}
		}
	}
	if v1Providers != nil {
		for _, k := range sortedMapKeys(v1Providers) {
			if mapField(v1Providers, k) != nil {
				return k
			}
		}
	}
	return "custom"
}

// --- Antigravity 读写映射 ---

func readAntigravityVisual(agent DiscoveredAgent) VisualConfig {
	var v VisualConfig
	gwPath := resolveRolePath(agent, "gateway")
	if raw, err := readAgentConfigFile(agent, gwPath); err == nil {
		if obj, perr := formats.ParseJSONObject(string(raw)); perr == nil {
			if gw := mapField(obj, "gateway"); gw != nil {
				v.BaseURL = stringField(gw, "url")
				v.APIKey = stringField(gw, "apiKey")
				v.WireAPI = stringField(gw, "wireProtocol")
				if enabled, ok := gw["enabled"].(bool); ok && enabled {
					v.AuthMode = "gateway"
				}
			}
			if models := mapField(obj, "models"); models != nil {
				v.Model = stringField(models, "defaultModelId")
			}
		}
	}
	if v.Model == "" {
		if settingsFile, ok := agent.FileByRole("settings"); ok && settingsFile.AbsPath != "" {
			if raw, err := readAgentConfigFile(agent, settingsFile.AbsPath); err == nil {
				if obj, perr := formats.ParseJSONObject(string(raw)); perr == nil {
					v.Model = stringField(obj, "model")
				}
			}
		}
	}
	if spec, ok := LookupAutoCompactSpec(agent.Spec.ID); ok && spec.StorageKind == contract.AutoCompactStorageEnv {
		if d := agent.configDraft; d != nil {
			v.AutoCompactThreshold = d.autoCompact
		} else {
			v.AutoCompactThreshold = ReadAutoCompactEnv(agent.Env, spec.KeyName)
		}
	}
	return v
}

func applyAntigravityVisual(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	spec, ok := LookupAutoCompactSpec(agent.Spec.ID)
	hasEnvCompact := ok && spec.StorageKind == contract.AutoCompactStorageEnv
	prev := readAntigravityVisual(agent)
	if d := agent.configDraft; d != nil && hasEnvCompact && visual.AutoCompactEdited {
		norm, err := NormalizeAutoCompactValue(spec, visual.AutoCompactThreshold)
		if err != nil {
			return err
		}
		d.autoCompact = norm
	}
	fileFieldsChanged := strings.TrimSpace(visual.BaseURL) != strings.TrimSpace(prev.BaseURL) ||
		strings.TrimSpace(visual.APIKey) != strings.TrimSpace(prev.APIKey) ||
		strings.TrimSpace(visual.Model) != strings.TrimSpace(prev.Model) ||
		strings.TrimSpace(visual.WireAPI) != strings.TrimSpace(prev.WireAPI) ||
		strings.TrimSpace(visual.AuthMode) != strings.TrimSpace(prev.AuthMode) ||
		visual.ReplaceProviderAuth
	if hasEnvCompact && !fileFieldsChanged {
		return nil
	}

	gwPath := resolveRolePath(agent, "gateway")
	if gwPath == "" {
		return i18n.NewError("t_err_mapper_antigravity_path_not_found", "Antigravity config.json path not found", nil, nil)
	}
	src := readAgentConfigOrDefault(agent, gwPath, "{}\n")
	obj, err := formats.ParseJSONObject(src)
	if err != nil {
		return i18n.NewError("t_err_mapper_antigravity_parse_failed", "Failed to parse Antigravity config.json", nil, err)
	}

	gw := mapField(obj, "gateway")
	if gw == nil {
		gw = map[string]any{}
		obj["gateway"] = gw
	}
	baseURL := strings.TrimSpace(visual.BaseURL)
	apiKey := strings.TrimSpace(visual.APIKey)
	if baseURL != "" || apiKey != "" {
		gw["enabled"] = true
		if baseURL != "" {
			gw["url"] = baseURL
		}
		if apiKey != "" {
			gw["apiKey"] = apiKey
		}
		if wire := strings.TrimSpace(visual.WireAPI); wire != "" {
			gw["wireProtocol"] = wire
		}
	} else {
		gw["enabled"] = false
		delete(gw, "url")
		delete(gw, "apiKey")
	}
	if model := strings.TrimSpace(visual.Model); model != "" {
		models := mapField(obj, "models")
		if models == nil {
			models = map[string]any{}
			obj["models"] = models
		}
		models["defaultModelId"] = model
	}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return err
	}
	return saveAgentConfigFile(agent, gwPath, formats.FormatJSON, out, snapDir, maxSnaps)
}

// --- 通用 JSON/JSONC/TOML/YAML/.env 回退读写 ---

func readGenericVisual(agent DiscoveredAgent) VisualConfig {
	pf, ok := agent.PrimaryFile()
	if !ok || pf.AbsPath == "" {
		return VisualConfig{}
	}
	raw, err := readAgentConfigFile(agent, pf.AbsPath)
	if err != nil {
		return VisualConfig{}
	}
	src := string(raw)
	fmtType := pf.Format
	if fmtType == "" {
		fmtType = formats.Detect(pf.AbsPath)
	}

	switch fmtType {
	case formats.FormatJSON, formats.FormatJSONC:
		obj, perr := formats.ParseJSONObject(src)
		if perr != nil {
			return VisualConfig{}
		}
		return extractVisualFromMap(obj)
	case formats.FormatTOML:
		doc, perr := formats.ParseTOML(src)
		if perr != nil {
			return VisualConfig{}
		}
		return extractVisualFromMap(doc)
	case formats.FormatYAML:
		var doc map[string]any
		if perr := yaml.Unmarshal([]byte(src), &doc); perr == nil && doc != nil {
			return extractVisualFromMap(doc)
		}
		var seq []any
		if perr := yaml.Unmarshal([]byte(src), &seq); perr == nil && len(seq) > 0 {
			return extractVisualFromYAMLSequence(seq)
		}
		return VisualConfig{}
	case formats.FormatEnv:
		envMap := formats.ParseEnv(src)
		return extractVisualFromEnv(envMap)
	default:
		return VisualConfig{}
	}
}

func applyGenericVisual(agent DiscoveredAgent, visual VisualConfig, snapDir string, maxSnaps int) error {
	pf, ok := agent.PrimaryFile()
	if !ok || pf.AbsPath == "" {
		return i18n.NewError("t_err_mapper_no_writable_primary_config", "Agent {agent} has no writable primary configuration file", i18n.Args{"agent": agent.Spec.ID}, nil)
	}
	fmtType := pf.Format
	if fmtType == "" {
		fmtType = formats.Detect(pf.AbsPath)
	}
	src := readAgentConfigOrDefault(agent, pf.AbsPath, "")

	switch fmtType {
	case formats.FormatJSON, formats.FormatJSONC:
		if strings.EqualFold(agent.Spec.ID, "continue") {
			return applyContinueJSONVisual(agent, pf.AbsPath, fmtType, src, visual, snapDir, maxSnaps)
		}
		if strings.TrimSpace(src) == "" {
			src = "{}\n"
		}
		cur := src
		var err error
		if visual.BaseURL != "" {
			cur, err = patchJSONCPath(cur, []string{"baseUrl"}, strings.TrimSpace(visual.BaseURL))
			if err != nil {
				return err
			}
		}
		if visual.APIKey != "" {
			cur, err = patchJSONCPath(cur, []string{"apiKey"}, strings.TrimSpace(visual.APIKey))
			if err != nil {
				return err
			}
		}
		if visual.Model != "" {
			cur, err = patchJSONCPath(cur, []string{"model"}, strings.TrimSpace(visual.Model))
			if err != nil {
				return err
			}
		}
		return saveAgentConfigFile(agent, pf.AbsPath, fmtType, cur, snapDir, maxSnaps)

	case formats.FormatTOML:
		cur := src
		var err error
		if visual.BaseURL != "" {
			cur, err = formats.PatchTOMLKey(cur, "", "base_url", strings.TrimSpace(visual.BaseURL))
			if err != nil {
				return err
			}
		}
		if visual.APIKey != "" {
			cur, err = formats.PatchTOMLKey(cur, "", "api_key", strings.TrimSpace(visual.APIKey))
			if err != nil {
				return err
			}
		}
		if visual.Model != "" {
			cur, err = formats.PatchTOMLKey(cur, "", "model", strings.TrimSpace(visual.Model))
			if err != nil {
				return err
			}
		}
		return saveAgentConfigFile(agent, pf.AbsPath, formats.FormatTOML, cur, snapDir, maxSnaps)

	case formats.FormatYAML:
		patched, err := patchYAMLVisualForAgent(agent.Spec.ID, src, visual)
		if err != nil {
			return err
		}
		return saveAgentConfigFile(agent, pf.AbsPath, formats.FormatYAML, patched, snapDir, maxSnaps)

	case formats.FormatEnv:
		updates := map[string]string{}
		if v := strings.TrimSpace(visual.BaseURL); v != "" {
			updates["BASE_URL"] = v
		}
		if v := strings.TrimSpace(visual.APIKey); v != "" {
			updates["API_KEY"] = v
		}
		if v := strings.TrimSpace(visual.Model); v != "" {
			updates["MODEL"] = v
		}
		for k, val := range visual.ExtraEnv {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(val) != "" {
				updates[strings.TrimSpace(k)] = val
			}
		}
		patched := formats.PatchEnv(src, updates, nil)
		return saveAgentConfigFile(agent, pf.AbsPath, formats.FormatEnv, patched, snapDir, maxSnaps)

	default:
		return i18n.NewError("t_err_mapper_visual_write_unsupported", "Format {format} does not support visual form write-back; please save raw text instead", i18n.Args{"format": fmtType}, nil)
	}
}

func extractVisualFromMap(doc map[string]any) VisualConfig {
	var v VisualConfig
	v.BaseURL = firstNonEmpty(
		stringField(doc, "baseUrl"),
		stringField(doc, "base_url"),
		stringField(doc, "baseURL"),
		stringField(doc, "apiBase"),
		stringField(doc, "api_base"),
		stringField(doc, "openai-api-base"),
		stringField(doc, "url"),
	)
	v.APIKey = firstNonEmpty(
		stringField(doc, "apiKey"),
		stringField(doc, "api_key"),
		stringField(doc, "openai-api-key"),
		stringField(doc, "anthropic-api-key"),
		stringField(doc, "token"),
	)
	v.Model = firstNonEmpty(
		stringField(doc, "model"),
		stringField(doc, "defaultModel"),
		stringField(doc, "default_model"),
	)
	v.FastModel = firstNonEmpty(
		stringField(doc, "fastModel"),
		stringField(doc, "fast_model"),
		stringField(doc, "small_model"),
	)
	v.WireAPI = firstNonEmpty(
		stringField(doc, "wire_api"),
		stringField(doc, "wireApi"),
	)
	if modelObj := mapField(doc, "model"); modelObj != nil {
		if v.Model == "" {
			v.Model = firstNonEmpty(stringField(modelObj, "default"), stringField(modelObj, "name"))
		}
		if v.BaseURL == "" {
			v.BaseURL = firstNonEmpty(stringField(modelObj, "base_url"), stringField(modelObj, "baseUrl"))
		}
		if v.APIKey == "" {
			v.APIKey = firstNonEmpty(stringField(modelObj, "api_key"), stringField(modelObj, "apiKey"))
		}
	}
	if envObj := mapField(doc, "env"); envObj != nil {
		envStr := map[string]string{}
		for k, val := range envObj {
			if s, ok := val.(string); ok {
				envStr[k] = s
			}
		}
		fromEnv := extractVisualFromEnv(envStr)
		if v.BaseURL == "" {
			v.BaseURL = fromEnv.BaseURL
		}
		if v.APIKey == "" {
			v.APIKey = fromEnv.APIKey
		}
		if v.Model == "" {
			v.Model = fromEnv.Model
		}
	}
	// 兼容 Continue 等 models[] 数组配置结构（读取首个模型项）
	if modelsArr, ok := doc["models"].([]any); ok && len(modelsArr) > 0 {
		if m0, ok := modelsArr[0].(map[string]any); ok {
			if v.BaseURL == "" {
				v.BaseURL = firstNonEmpty(stringField(m0, "apiBase"), stringField(m0, "baseUrl"), stringField(m0, "base_url"))
			}
			if v.APIKey == "" {
				v.APIKey = firstNonEmpty(stringField(m0, "apiKey"), stringField(m0, "api_key"))
			}
			if v.Model == "" {
				v.Model = firstNonEmpty(stringField(m0, "model"), stringField(m0, "title"), stringField(m0, "name"))
			}
		}
	}
	return v
}

func extractVisualFromEnv(envMap map[string]string) VisualConfig {
	var v VisualConfig
	for _, k := range sortedStringKeys(envMap) {
		val := strings.TrimSpace(envMap[k])
		if val == "" {
			continue
		}
		upper := strings.ToUpper(k)
		switch {
		case v.BaseURL == "" && (upper == "BASE_URL" || strings.HasSuffix(upper, "_BASE_URL")):
			v.BaseURL = val
		case v.APIKey == "" && (upper == "API_KEY" || strings.HasSuffix(upper, "_API_KEY") || strings.HasSuffix(upper, "_AUTH_TOKEN")):
			v.APIKey = val
		case v.Model == "" && (upper == "MODEL" || strings.HasSuffix(upper, "_MODEL")):
			v.Model = val
		}
	}
	return v
}

func applyContinueJSONVisual(agent DiscoveredAgent, path string, fmtType formats.Format, src string, visual VisualConfig, snapDir string, maxSnaps int) error {
	if strings.TrimSpace(src) == "" {
		src = "{}\n"
	}
	obj, err := formats.ParseJSONObject(src)
	if err != nil {
		return i18n.NewError("t_err_mapper_continue_parse_failed", "Failed to parse Continue configuration", nil, err)
	}
	modelsArr, _ := obj["models"].([]any)
	var m0 map[string]any
	if len(modelsArr) > 0 {
		m0, _ = modelsArr[0].(map[string]any)
	}
	if m0 == nil {
		m0 = map[string]any{
			"title":    firstNonEmpty(strings.TrimSpace(visual.Model), "Default"),
			"provider": "openai",
		}
		if len(modelsArr) == 0 {
			modelsArr = []any{m0}
		} else {
			modelsArr[0] = m0
		}
		obj["models"] = modelsArr
	}
	if u := strings.TrimSpace(visual.BaseURL); u != "" {
		m0["apiBase"] = u
	}
	if k := strings.TrimSpace(visual.APIKey); k != "" {
		m0["apiKey"] = k
	}
	if m := strings.TrimSpace(visual.Model); m != "" {
		m0["model"] = m
	}
	out, merr := marshalPrettyJSON(obj)
	if merr != nil {
		return merr
	}
	return saveAgentConfigFile(agent, path, formats.FormatJSON, out, snapDir, maxSnaps)
}

func patchYAMLVisualForAgent(agentID, src string, visual VisualConfig) (string, error) {
	var doc yaml.Node
	if strings.TrimSpace(src) != "" {
		if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
			return "", i18n.NewError("t_err_mapper_yaml_parse_failed", "Failed to parse YAML", nil, err)
		}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode, Tag: "!!map"},
			},
		}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		if root.Kind == yaml.ScalarNode && (root.Tag == "!!null" || strings.TrimSpace(root.Value) == "") {
			root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			doc.Content[0] = root
		} else if root.Kind == yaml.SequenceNode {
			return patchYAMLSequenceVisualForAgent(agentID, &doc, root, src, visual)
		} else {
			// 非 mapping / 非 sequence 的合法 YAML（如标量）原样保留，避免报错或破坏原结构
			return src, nil
		}
	}

	aid := strings.ToLower(strings.TrimSpace(agentID))
	switch {
	case aid == "aider":
		// Aider 官方字段名为 openai-api-base / openai-api-key / model
		if u := strings.TrimSpace(visual.BaseURL); u != "" {
			setYAMLMapScalar(root, "openai-api-base", u)
		}
		if k := strings.TrimSpace(visual.APIKey); k != "" {
			setYAMLMapScalar(root, "openai-api-key", k)
		}
		if m := strings.TrimSpace(visual.Model); m != "" {
			setYAMLMapScalar(root, "model", m)
		}
	case aid == "continue":
		// Continue config.yaml 使用 models[] 列表项的 apiBase / apiKey / model
		modelsNode := findYAMLMapValue(root, "models")
		if modelsNode == nil || modelsNode.Kind != yaml.SequenceNode {
			modelsNode = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			root.Content = append(root.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "models"},
				modelsNode,
			)
		}
		var firstModel *yaml.Node
		if len(modelsNode.Content) > 0 && modelsNode.Content[0].Kind == yaml.MappingNode {
			firstModel = modelsNode.Content[0]
		} else {
			firstModel = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setYAMLMapScalar(firstModel, "name", firstNonEmpty(strings.TrimSpace(visual.Model), "Default"))
			setYAMLMapScalar(firstModel, "provider", "openai")
			modelsNode.Content = append([]*yaml.Node{firstModel}, modelsNode.Content...)
		}
		if u := strings.TrimSpace(visual.BaseURL); u != "" {
			setYAMLMapScalar(firstModel, "apiBase", u)
		}
		if k := strings.TrimSpace(visual.APIKey); k != "" {
			setYAMLMapScalar(firstModel, "apiKey", k)
		}
		if m := strings.TrimSpace(visual.Model); m != "" {
			setYAMLMapScalar(firstModel, "model", m)
		}
	case findYAMLMapValue(root, "model") != nil && findYAMLMapValue(root, "model").Kind == yaml.MappingNode:
		// Hermes 风格嵌套 model 映射
		modelNode := findYAMLMapValue(root, "model")
		if m := strings.TrimSpace(visual.Model); m != "" {
			setYAMLMapScalar(modelNode, "default", m)
		}
		if u := strings.TrimSpace(visual.BaseURL); u != "" {
			setYAMLMapScalar(modelNode, "base_url", u)
		}
		if k := strings.TrimSpace(visual.APIKey); k != "" {
			setYAMLMapScalar(modelNode, "api_key", k)
		}
	default:
		if u := strings.TrimSpace(visual.BaseURL); u != "" {
			setYAMLMapScalar(root, "base_url", u)
		}
		if k := strings.TrimSpace(visual.APIKey); k != "" {
			setYAMLMapScalar(root, "api_key", k)
		}
		if m := strings.TrimSpace(visual.Model); m != "" {
			setYAMLMapScalar(root, "model", m)
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return "", err
	}
	_ = enc.Close()
	return buf.String(), nil
}

func patchYAMLVisual(src string, visual VisualConfig) (string, error) {
	return patchYAMLVisualForAgent("", src, visual)
}

func extractVisualFromYAMLSequence(seq []any) VisualConfig {
	// 优先识别 DSH cordis.patch.yml 序列中的 llm-pi-ai 插件条目
	for _, item := range seq {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(stringField(m, "id"), "llm-pi-ai") {
			cfg := mapField(m, "config")
			provs := mapField(cfg, "providers")
			if provs != nil {
				prov := mapField(provs, "relay")
				if prov == nil {
					for _, rawP := range provs {
						if pm, ok := rawP.(map[string]any); ok {
							prov = pm
							break
						}
					}
				}
				if prov != nil {
					var v VisualConfig
					v.BaseURL = firstNonEmpty(stringField(prov, "baseURL"), stringField(prov, "base_url"))
					v.APIKey = firstNonEmpty(stringField(prov, "apiKey"), stringField(prov, "api_key"))
					if models, ok := prov["models"].([]any); ok && len(models) > 0 {
						if mm, ok := models[0].(map[string]any); ok {
							v.Model = firstNonEmpty(stringField(mm, "id"), stringField(mm, "model"), stringField(mm, "name"))
						}
					}
					if v.BaseURL != "" || v.APIKey != "" || v.Model != "" {
						return v
					}
				}
			}
		}
	}
	for _, item := range seq {
		if m, ok := item.(map[string]any); ok {
			v := extractVisualFromMap(m)
			if v.BaseURL != "" || v.APIKey != "" || v.Model != "" {
				return v
			}
		}
	}
	return VisualConfig{}
}

func patchYAMLSequenceVisualForAgent(agentID string, doc *yaml.Node, root *yaml.Node, src string, visual VisualConfig) (string, error) {
	aid := strings.ToLower(strings.TrimSpace(agentID))

	// 查找 DSH cordis.patch.yml 风格的 llm-pi-ai 序列条目
	var llmEntry *yaml.Node
	for _, item := range root.Content {
		if item == nil || item.Kind != yaml.MappingNode {
			continue
		}
		if idNode := findYAMLMapValue(item, "id"); idNode != nil && strings.EqualFold(strings.TrimSpace(idNode.Value), "llm-pi-ai") {
			llmEntry = item
			break
		}
	}

	if llmEntry == nil && aid != "dsh" {
		// 非 DSH 的通用序列 YAML 不强行改写为 mapping，原样返回以防破坏原结构
		return src, nil
	}

	if llmEntry == nil {
		llmEntry = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setYAMLMapScalar(llmEntry, "id", "llm-pi-ai")
		root.Content = append(root.Content, llmEntry)
	}

	cfgNode := ensureYAMLMapChild(llmEntry, "config")
	provsNode := ensureYAMLMapChild(cfgNode, "providers")
	provNode := findYAMLMapValue(provsNode, "relay")
	if provNode == nil || provNode.Kind != yaml.MappingNode {
		for i := 0; i+1 < len(provsNode.Content); i += 2 {
			if provsNode.Content[i+1] != nil && provsNode.Content[i+1].Kind == yaml.MappingNode {
				provNode = provsNode.Content[i+1]
				break
			}
		}
	}
	if provNode == nil || provNode.Kind != yaml.MappingNode {
		provNode = ensureYAMLMapChild(provsNode, "relay")
	}

	if u := strings.TrimSpace(visual.BaseURL); u != "" {
		setYAMLMapScalar(provNode, "baseURL", u)
	}
	if m := strings.TrimSpace(visual.Model); m != "" {
		modelsNode := findYAMLMapValue(provNode, "models")
		if modelsNode == nil || modelsNode.Kind != yaml.SequenceNode {
			modelsNode = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			setYAMLMapNode(provNode, "models", modelsNode)
		}
		var firstModel *yaml.Node
		if len(modelsNode.Content) > 0 && modelsNode.Content[0].Kind == yaml.MappingNode {
			firstModel = modelsNode.Content[0]
		} else {
			firstModel = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			modelsNode.Content = append([]*yaml.Node{firstModel}, modelsNode.Content...)
		}
		setYAMLMapScalar(firstModel, "id", m)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	_ = enc.Close()
	return buf.String(), nil
}

func ensureYAMLMapChild(mapping *yaml.Node, key string) *yaml.Node {
	if existing := findYAMLMapValue(mapping, key); existing != nil && existing.Kind == yaml.MappingNode {
		return existing
	}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	setYAMLMapNode(mapping, key, child)
	return child
}

func setYAMLMapNode(mapping *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = val
			return
		}
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		val,
	)
}

func findYAMLMapValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func setYAMLMapScalar(mapping *yaml.Node, key, val string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1].Kind = yaml.ScalarNode
			mapping.Content[i+1].Tag = "!!str"
			mapping.Content[i+1].Value = val
			return
		}
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val},
	)
}

// --- 递归保注释 JSONC 定点补丁器 ---

// patchJSONCPath 在保留全部单行/块注释与无关字段的前提下，定点更新或插入嵌套 JSONC 路径
func patchJSONCPath(src string, path []string, value any) (string, error) {
	if len(path) == 0 {
		return "", i18n.NewError("t_err_mapper_jsonc_patch_path_empty", "JSONC patch path cannot be empty", nil, nil)
	}
	if strings.TrimSpace(src) == "" {
		src = "{}\n"
	}
	if formats.HasJSONCComments(src) {
		if patched, ok := patchJSONCObjectSpan(src, 0, len(src), path, value, 0); ok {
			if err := formats.Validate(formats.FormatJSONC, patched); err == nil {
				return patched, nil
			}
		}
	}
	return formats.PatchJSONPath(src, path, value)
}

func patchJSONCObjectSpan(src string, regionStart, regionEnd int, path []string, value any, depth int) (string, bool) {
	openIdx := skipJSONCWSComments(src, regionStart, regionEnd)
	if openIdx >= regionEnd || src[openIdx] != '{' {
		return "", false
	}
	closeIdx, ok := findMatchingJSONCBrace(src, openIdx, regionEnd)
	if !ok {
		return "", false
	}

	targetKey := path[0]
	i := openIdx + 1
	hasEntries := false
	lastValEnd := -1
	hasTrailingComma := false

	for i < closeIdx {
		i = skipJSONCWSComments(src, i, closeIdx)
		if i >= closeIdx {
			break
		}
		if src[i] == ',' {
			hasTrailingComma = true
			i++
			continue
		}
		if src[i] != '"' {
			return "", false
		}
		kEnd, decodedKey, ok := readJSONCString(src, i, closeIdx)
		if !ok {
			return "", false
		}
		i = skipJSONCWSComments(src, kEnd, closeIdx)
		if i >= closeIdx || src[i] != ':' {
			return "", false
		}
		valStart := skipJSONCWSComments(src, i+1, closeIdx)
		valEnd, ok := skipJSONCValue(src, valStart, closeIdx)
		if !ok {
			return "", false
		}

		if decodedKey == targetKey {
			if len(path) == 1 {
				encoded, err := json.Marshal(value)
				if err != nil {
					return "", false
				}
				return src[:valStart] + string(encoded) + src[valEnd:], true
			}
			if valStart < valEnd && src[valStart] == '{' {
				return patchJSONCObjectSpan(src, valStart, valEnd, path[1:], value, depth+1)
			}
			nested := buildNestedJSONObject(path[1:], value)
			encoded, err := marshalIndentedValue(nested, strings.Repeat("  ", depth+1))
			if err != nil {
				return "", false
			}
			return src[:valStart] + encoded + src[valEnd:], true
		}

		hasEntries = true
		lastValEnd = valEnd
		hasTrailingComma = false
		i = valEnd
	}

	// 当前对象缺少目标键：在闭括号前安全插入并保留原注释与缩进风格
	var insertVal any
	if len(path) == 1 {
		insertVal = value
	} else {
		insertVal = buildNestedJSONObject(path[1:], value)
	}
	childIndent := strings.Repeat("  ", depth+1)
	closeIndent := strings.Repeat("  ", depth)
	keyJSON, err := json.Marshal(targetKey)
	if err != nil {
		return "", false
	}
	valJSON, err := marshalIndentedValue(insertVal, childIndent)
	if err != nil {
		return "", false
	}
	entryText := childIndent + string(keyJSON) + ": " + valJSON

	if !hasEntries {
		return src[:closeIdx] + "\n" + entryText + "\n" + closeIndent + src[closeIdx:], true
	}

	// 定位闭括号所在行的行首，避免插入到注释内部
	lineStart := closeIdx
	for lineStart > openIdx+1 && (src[lineStart-1] == ' ' || src[lineStart-1] == '\t') {
		lineStart--
	}
	prefixNeedsNewline := lineStart > 0 && src[lineStart-1] != '\n'

	if hasTrailingComma {
		sep := ""
		if prefixNeedsNewline {
			sep = "\n"
		}
		return src[:lineStart] + sep + entryText + ",\n" + src[lineStart:], true
	}

	// 末条值后无逗号：紧跟末条值尾部补逗号（在同行注释之前），再在闭括号前插入新键
	before := src[:lastValEnd] + "," + src[lastValEnd:lineStart]
	sep := ""
	if prefixNeedsNewline {
		sep = "\n"
	}
	return before + sep + entryText + "\n" + src[lineStart:], true
}

func buildNestedJSONObject(path []string, value any) any {
	if len(path) == 0 {
		return value
	}
	cur := value
	for i := len(path) - 1; i >= 0; i-- {
		cur = map[string]any{path[i]: cur}
	}
	return cur
}

func marshalIndentedValue(val any, baseIndent string) (string, error) {
	raw, err := json.MarshalIndent(val, baseIndent, "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func skipJSONCWSComments(s string, i, limit int) int {
	for i < limit {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '/':
			if i+1 < limit && s[i+1] == '/' {
				i += 2
				for i < limit && s[i] != '\n' {
					i++
				}
			} else if i+1 < limit && s[i+1] == '*' {
				i += 2
				for i+1 < limit && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				if i+1 < limit {
					i += 2
				}
			} else {
				return i
			}
		default:
			return i
		}
	}
	return i
}

func readJSONCString(s string, start, limit int) (int, string, bool) {
	if start >= limit || s[start] != '"' {
		return 0, "", false
	}
	escaped := false
	for i := start + 1; i < limit; i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			var decoded string
			if err := json.Unmarshal([]byte(s[start:i+1]), &decoded); err != nil {
				return 0, "", false
			}
			return i + 1, decoded, true
		}
	}
	return 0, "", false
}

func findMatchingJSONCBrace(s string, openIdx, limit int) (int, bool) {
	if openIdx >= limit || (s[openIdx] != '{' && s[openIdx] != '[') {
		return 0, false
	}
	openCh := s[openIdx]
	closeCh := byte('}')
	if openCh == '[' {
		closeCh = ']'
	}
	depth := 0
	for i := openIdx; i < limit; {
		i = skipJSONCWSComments(s, i, limit)
		if i >= limit {
			return 0, false
		}
		if s[i] == '"' {
			end, _, ok := readJSONCString(s, i, limit)
			if !ok {
				return 0, false
			}
			i = end
			continue
		}
		if s[i] == openCh {
			depth++
		} else if s[i] == closeCh {
			depth--
			if depth == 0 {
				return i, true
			}
		}
		i++
	}
	return 0, false
}

func skipJSONCValue(s string, start, limit int) (int, bool) {
	i := skipJSONCWSComments(s, start, limit)
	if i >= limit {
		return 0, false
	}
	switch s[i] {
	case '"':
		end, _, ok := readJSONCString(s, i, limit)
		return end, ok
	case '{', '[':
		closeIdx, ok := findMatchingJSONCBrace(s, i, limit)
		if !ok {
			return 0, false
		}
		return closeIdx + 1, true
	default:
		for i < limit && s[i] != ',' && s[i] != '}' && s[i] != ']' && s[i] != '\r' && s[i] != '\n' && s[i] != '/' {
			i++
		}
		end := i
		for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
			end--
		}
		return end, end > start
	}
}

// --- 辅助工具 ---

func isGatewayEndpoint(baseURL, apiKey string) bool {
	trimmedKey := strings.TrimSpace(apiKey)
	if trimmedKey == gatewayPlaceholderAPIKey || trimmedKey == "agentdeck-local-gateway" || trimmedKey == "PROXY_MANAGED" {
		return true
	}
	trimmedURL := strings.TrimSpace(baseURL)
	if trimmedURL == "" {
		return false
	}
	parsed, err := url.Parse(trimmedURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	port := parsed.Port()
	// 排除 Ollama (11434) 与 LM Studio (1234) 本地模型推理端口
	if port == "11434" || port == "1234" {
		return false
	}
	if port == "18787" {
		return true
	}
	lowerPath := strings.ToLower(parsed.Path)
	return strings.Contains(lowerPath, "/gateway") || strings.Contains(lowerPath, "/agentdeck")
}

func defaultOfficialAuthMode(agentID string) string {
	if policy, ok := contract.DefaultRegistry.LookupAuthPolicy(agentID); ok {
		return policy.DefaultOfficialAuthMode()
	}
	return ""
}

func defaultAPIKeyAuthMode(agentID string) string {
	if policy, ok := contract.DefaultRegistry.LookupAuthPolicy(agentID); ok {
		if mode := policy.DefaultAPIKeyAuthMode(); mode != "" {
			return mode
		}
	}
	return "api_key"
}

func resolveRolePath(agent DiscoveredAgent, role string) string {
	if f, ok := agent.FileByRole(role); ok && strings.TrimSpace(f.AbsPath) != "" {
		return f.AbsPath
	}
	if strings.TrimSpace(agent.PrimaryConfigPath) != "" {
		return agent.PrimaryConfigPath
	}
	if pf, ok := agent.PrimaryFile(); ok {
		return pf.AbsPath
	}
	return ""
}

func readFileOrDefault(path, fallback string) string {
	raw, err := readCachedFile(path)
	if err != nil {
		return fallback
	}
	return string(raw)
}

func marshalPrettyJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", i18n.NewError("t_err_mapper_json_marshal_failed", "Failed to serialize JSON", nil, err)
	}
	return string(b) + "\n", nil
}

func mapField(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, ok := m[key].(map[string]any)
	if !ok {
		return nil
	}
	return v
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, ok := m[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func formatTOMLSegment(seg string) string {
	if isBareTOMLSegment(seg) {
		return seg
	}
	return strconv.Quote(seg)
}

func isBareTOMLSegment(seg string) bool {
	if seg == "" {
		return false
	}
	for i := 0; i < len(seg); i++ {
		ch := seg[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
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

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
