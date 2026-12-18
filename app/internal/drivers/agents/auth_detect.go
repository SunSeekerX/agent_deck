package registry

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
)

// DetectEndpointAuth 按各官方 Agent 规范与凭据优先级，只读识别当前真实生效的上游端点与登录/认证方式。
func DetectEndpointAuth(agent DiscoveredAgent) EndpointAuthInfo {
	realHome, _ := os.UserHomeDir()
	var envFn func(string) string
	if isHostEnvironment(agent.Env, cleanComparePath(realHome)) {
		envFn = os.Getenv
	} else if agent.Env.Kind == envscan.KindWSL {
		envFn = buildWSLEnvLookup(agent.Env)
	}
	info := detectEndpointAuthWithEnv(agent, envFn)
	if agent.Env.Kind == envscan.KindWSL && envFn == nil {
		info.EnvironmentUnknown = true
		info.Kind = AuthKindUnknown
		info.KeyPresent = false
		info.EffectiveEndpoint = ""
	}
	return info
}

var endpointAuthDetectors = map[string]func(DiscoveredAgent, func(string) string) EndpointAuthInfo{
	"claude":           detectClaudeEndpointAuth,
	"codex":            detectCodexEndpointAuth,
	"codex_desktop":    detectCodexEndpointAuth,
	"gemini":           detectGeminiEndpointAuth,
	"grokbuild":        detectGrokEndpointAuth,
	"kiro":             func(a DiscoveredAgent, _ func(string) string) EndpointAuthInfo { return detectKiroEndpointAuth(a) },
	"kiro_cli":         func(a DiscoveredAgent, _ func(string) string) EndpointAuthInfo { return detectKiroEndpointAuth(a) },
	"antigravity":      detectAntigravityEndpointAuth,
	"antigravity_cli":  detectAntigravityEndpointAuth,
	"cursor":           func(a DiscoveredAgent, _ func(string) string) EndpointAuthInfo { return detectCursorEndpointAuth(a) },
	"cursor_cli":       detectCursorCLIEndpointAuth,
	"opencode":         detectOpenCodeEndpointAuth,
	"opencode_desktop": detectOpenCodeEndpointAuth,
	"copilot":          detectCopilotEndpointAuth,
	"vscode_copilot":   detectCopilotEndpointAuth,
}

func detectEndpointAuthWithEnv(agent DiscoveredAgent, getenv func(string) string) EndpointAuthInfo {
	lookupEnv := func(key string) string {
		if getenv == nil || strings.TrimSpace(key) == "" {
			return ""
		}
		return strings.TrimSpace(getenv(key))
	}

	var info EndpointAuthInfo
	canonicalID := contract.DefaultRegistry.ResolveID(agent.Spec.ID)
	if detector, ok := endpointAuthDetectors[canonicalID]; ok {
		info = detector(agent, lookupEnv)
	} else {
		info = detectGenericEndpointAuth(agent, lookupEnv)
	}
	if (agent.Spec.ID == "codex" || agent.Spec.ID == "codex_desktop") && info.Kind == AuthKindRelay && isOfficialEndpointHost("codex", info.EffectiveEndpoint) {
		info.IsOfficial = true
		switch info.MethodCode {
		case "env_key":
			info.Kind = AuthKindOfficialEnvKey
		case "api_key":
			info.Kind = AuthKindOfficialAPIKey
		case "auth_token":
			info.Kind = AuthKindOfficialToken
		case "chatgpt_oauth":
			info.Kind = AuthKindOfficialOAuth
		case "api_key_helper":
			info.Kind = AuthKindOfficialHelper
		default:
			info.Kind = AuthKindOfficialDefault
		}
	}
	info.ProtocolCode, info.ProtocolLabel, info.ProtocolWirePath = ResolveEffectiveProtocol(agent, info)
	return info
}

func detectClaudeEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	const officialEndpoint = "https://api.anthropic.com"

	settingsPath := resolveRolePath(agent, "settings")
	var settingsObj map[string]any
	var settingsEnv map[string]any
	if raw, err := readCachedFile(settingsPath); err == nil {
		if obj, perr := formats.ParseJSONObject(string(raw)); perr == nil {
			settingsObj = obj
			settingsEnv = mapField(obj, "env")
		}
	}

	// 读取配置字段并保留来源（settings.json > 宿主环境变量）
	readVar := func(key string) (val, src string, fromEnv bool) {
		if settingsEnv != nil {
			if s := stringField(settingsEnv, key); s != "" {
				return s, "settings.json", false
			}
		}
		if s := lookupEnv(key); s != "" {
			return s, "ENV:" + key, true
		}
		return "", "", false
	}

	isTruthy := func(s string) bool {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "1", "true", "yes", "on":
			return true
		default:
			return false
		}
	}

	baseURL, baseSrc, baseFromEnv := readVar("ANTHROPIC_BASE_URL")
	if baseURL == "" {
		baseURL = strings.TrimSpace(agent.Visual.BaseURL)
		if baseURL != "" {
			baseSrc = "settings.json"
		}
	}
	authToken, authTokSrc, authTokEnv := readVar("ANTHROPIC_AUTH_TOKEN")
	apiKey, apiKeySrc, apiKeyEnv := readVar("ANTHROPIC_API_KEY")
	oauthEnvTok, oauthEnvSrc, oauthFromEnv := readVar("CLAUDE_CODE_OAUTH_TOKEN")
	apiKeyHelper := stringField(settingsObj, "apiKeyHelper")

	// 1. 本地 AgentDeck 网关
	if agent.Visual.GatewayActive || isGatewayEndpoint(baseURL, firstNonEmptyStr(authToken, apiKey, agent.Visual.APIKey)) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: firstNonEmptyStr(baseURL, agent.Visual.BaseURL),
			CredentialSource:  firstNonEmptyStr(authTokSrc, apiKeySrc, baseSrc, "settings.json"),
			MaskedCredential:  maskKeyHint(firstNonEmptyStr(authToken, apiKey, agent.Visual.APIKey)),
			KeyPresent:        true,
			HasEnvOverride:    baseFromEnv,
		}
	}

	// 2. 云托管轨道：AWS Bedrock / Google Vertex AI / Microsoft Foundry（对齐官方 Claude Code 环境变量规范）
	if v, src, fromEnv := readVar("CLAUDE_CODE_USE_BEDROCK"); isTruthy(v) {
		ep, _, _ := readVar("ANTHROPIC_BEDROCK_BASE_URL")
		if ep == "" {
			if region, _, _ := readVar("AWS_REGION"); region != "" {
				ep = "AWS Bedrock (" + region + ")"
			} else {
				ep = "AWS Bedrock"
			}
		}
		detail := "AWS IAM / SSO"
		credSrc := src
		masked := ""
		if bt, bsrc, _ := readVar("AWS_BEARER_TOKEN_BEDROCK"); bt != "" {
			detail = "AWS_BEARER_TOKEN_BEDROCK"
			credSrc = bsrc
			masked = maskKeyHint(bt)
		}
		return EndpointAuthInfo{
			Kind:              AuthKindCloudBedrock,
			IsOfficial:        true,
			ProviderLabel:     "AWS Bedrock",
			MethodCode:        "bedrock",
			MethodDetail:      detail,
			EffectiveEndpoint: ep,
			CredentialSource:  credSrc,
			MaskedCredential:  masked,
			KeyPresent:        true,
			HasEnvOverride:    fromEnv,
		}
	}
	if v, src, fromEnv := readVar("CLAUDE_CODE_USE_VERTEX"); isTruthy(v) {
		ep, _, _ := readVar("ANTHROPIC_VERTEX_BASE_URL")
		proj, _, _ := readVar("ANTHROPIC_VERTEX_PROJECT_ID")
		if proj == "" {
			proj, _, _ = readVar("GOOGLE_CLOUD_PROJECT")
		}
		if ep == "" {
			if proj != "" {
				ep = "Google Vertex AI (" + proj + ")"
			} else {
				ep = "Google Vertex AI"
			}
		}
		return EndpointAuthInfo{
			Kind:              AuthKindCloudVertex,
			IsOfficial:        true,
			ProviderLabel:     "Google Vertex AI",
			MethodCode:        "vertex",
			MethodDetail:      firstNonEmptyStr(proj, "GCP ADC"),
			EffectiveEndpoint: ep,
			CredentialSource:  src,
			KeyPresent:        true,
			HasEnvOverride:    fromEnv,
		}
	}
	if v, src, fromEnv := readVar("CLAUDE_CODE_USE_FOUNDRY"); isTruthy(v) {
		ep, _, _ := readVar("ANTHROPIC_FOUNDRY_BASE_URL")
		if ep == "" {
			if res, _, _ := readVar("ANTHROPIC_FOUNDRY_RESOURCE"); res != "" {
				ep = "Microsoft Foundry (" + res + ")"
			} else {
				ep = "Microsoft Foundry"
			}
		}
		key, ksrc, _ := readVar("ANTHROPIC_FOUNDRY_API_KEY")
		if key == "" {
			key, ksrc, _ = readVar("ANTHROPIC_FOUNDRY_AUTH_TOKEN")
		}
		return EndpointAuthInfo{
			Kind:              AuthKindCloudFoundry,
			IsOfficial:        true,
			ProviderLabel:     "Microsoft Foundry",
			MethodCode:        "foundry",
			MethodDetail:      "Azure / Entra",
			EffectiveEndpoint: ep,
			CredentialSource:  firstNonEmptyStr(ksrc, src),
			MaskedCredential:  maskKeyHint(key),
			KeyPresent:        true,
			HasEnvOverride:    fromEnv,
		}
	}

	// 3. 第三方自定义 / 中转站端点
	if baseURL != "" && !isOfficialEndpointHost("claude", baseURL) {
		info := EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     extractHostLabel(baseURL),
			EffectiveEndpoint: baseURL,
			HasEnvOverride:    baseFromEnv,
		}
		switch {
		case authToken != "":
			info.MethodCode = "auth_token"
			info.MethodDetail = "ANTHROPIC_AUTH_TOKEN"
			info.CredentialSource = authTokSrc
			info.MaskedCredential = maskKeyHint(authToken)
			info.KeyPresent = true
			info.HasEnvOverride = info.HasEnvOverride || authTokEnv
		case apiKey != "":
			info.MethodCode = "api_key"
			info.MethodDetail = "ANTHROPIC_API_KEY"
			info.CredentialSource = apiKeySrc
			info.MaskedCredential = maskKeyHint(apiKey)
			info.KeyPresent = true
			info.HasEnvOverride = info.HasEnvOverride || apiKeyEnv
		case apiKeyHelper != "":
			info.MethodCode = "api_key_helper"
			info.MethodDetail = "apiKeyHelper"
			info.CredentialSource = "settings.json"
			info.KeyPresent = true
		case agent.Visual.APIKey != "":
			info.MethodCode = "auth_token"
			info.CredentialSource = "settings.json"
			info.MaskedCredential = maskKeyHint(agent.Visual.APIKey)
			info.KeyPresent = true
		default:
			info.MethodCode = "none"
			info.CredentialSource = baseSrc
		}
		return info
	}

	// 4. 官方 Anthropic 端点：按 Claude Code 真实认证优先级识别
	ep := firstNonEmptyStr(baseURL, officialEndpoint)
	if apiKeyHelper != "" {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialHelper,
			IsOfficial:        true,
			ProviderLabel:     "Anthropic",
			MethodCode:        "api_key_helper",
			MethodDetail:      "apiKeyHelper",
			EffectiveEndpoint: ep,
			CredentialSource:  "settings.json",
			KeyPresent:        true,
		}
	}
	if apiKey != "" {
		kind := AuthKindOfficialAPIKey
		if apiKeyEnv {
			kind = AuthKindOfficialEnvKey
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        true,
			ProviderLabel:     "Anthropic API",
			MethodCode:        "api_key",
			MethodDetail:      "ANTHROPIC_API_KEY",
			EffectiveEndpoint: ep,
			CredentialSource:  apiKeySrc,
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
			HasEnvOverride:    apiKeyEnv,
		}
	}
	if authToken != "" {
		kind := AuthKindOfficialToken
		if authTokEnv {
			kind = AuthKindOfficialEnvKey
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        true,
			ProviderLabel:     "Anthropic API",
			MethodCode:        "auth_token",
			MethodDetail:      "ANTHROPIC_AUTH_TOKEN",
			EffectiveEndpoint: ep,
			CredentialSource:  authTokSrc,
			MaskedCredential:  maskKeyHint(authToken),
			KeyPresent:        true,
			HasEnvOverride:    authTokEnv,
		}
	}
	if oauthEnvTok != "" {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     "Anthropic Claude",
			MethodCode:        "claude_oauth",
			MethodDetail:      "CLAUDE_CODE_OAUTH_TOKEN",
			EffectiveEndpoint: ep,
			CredentialSource:  oauthEnvSrc,
			MaskedCredential:  maskKeyHint(oauthEnvTok),
			KeyPresent:        true,
			HasEnvOverride:    oauthFromEnv,
		}
	}
	if agent.OAuth != nil && agent.OAuth.Active {
		credSrc := filepath.Base(agent.OAuth.SourcePath)
		if credSrc == "" || credSrc == "." {
			credSrc = ".credentials.json"
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     "Anthropic Claude",
			MethodCode:        "claude_oauth",
			MethodDetail:      agent.OAuth.Plan,
			EffectiveEndpoint: ep,
			CredentialSource:  credSrc,
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "Anthropic",
		MethodCode:        "none",
		EffectiveEndpoint: ep,
		KeyPresent:        false,
	}
}

func detectCodexEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	const (
		officialAPIEndpoint     = "https://api.openai.com/v1"
		officialChatGPTEndpoint = "https://chatgpt.com/backend-api/codex"
	)

	configPath := resolveRolePath(agent, "config")
	var (
		providerID     string
		providerBase   string
		providerEnvKey string
		requiresAuth   = true
		providerValues map[string]any
		openaiBaseURL  string
		chatgptBaseURL string
		baseFromEnv    bool
	)
	if raw, err := readCachedFile(configPath); err == nil {
		if doc, perr := formats.ParseTOML(string(raw)); perr == nil {
			providerID = stringField(doc, "model_provider")
			requiresAuth = providerID == "" || providerID == "openai"
			openaiBaseURL = stringField(doc, "openai_base_url")
			chatgptBaseURL = stringField(doc, "chatgpt_base_url")
			if providers := mapField(doc, "model_providers"); providers != nil && providerID != "" {
				if pTable := mapField(providers, providerID); pTable != nil {
					providerValues = pTable
					requiresAuth = codexRequiresOpenAIAuth(providerID, pTable)
					providerBase = stringField(pTable, "base_url")
					providerEnvKey = stringField(pTable, "env_key")
					if b, ok := pTable["requires_openai_auth"].(bool); ok {
						requiresAuth = b
					}
				}
			}
		}
	}
	if providerBase == "" && openaiBaseURL != "" {
		providerBase = openaiBaseURL
	}
	if providerBase == "" {
		if envBase := lookupEnv("OPENAI_BASE_URL"); envBase != "" {
			providerBase = envBase
			baseFromEnv = true
		}
	}
	if providerBase == "" {
		providerBase = strings.TrimSpace(agent.Visual.BaseURL)
	}

	authPath := resolveCodexAuthPath(agent, configPath)
	var (
		authMode      string
		authAPIKey    string
		hasAuthTokens bool
	)
	if raw, err := readCachedFile(authPath); err == nil {
		if authObj, perr := formats.ParseJSONObject(string(raw)); perr == nil {
			authMode = strings.ToLower(strings.TrimSpace(stringField(authObj, "auth_mode")))
			authAPIKey = stringField(authObj, "OPENAI_API_KEY")
			hasAuthTokens = authObj["tokens"] != nil
		}
	}
	if authAPIKey == "" && agent.Visual.APIKey != "" {
		authAPIKey = strings.TrimSpace(agent.Visual.APIKey)
	}
	if authMode == "" {
		authMode = strings.ToLower(strings.TrimSpace(agent.Visual.AuthMode))
	}
	envOpenAIKey := lookupEnv("OPENAI_API_KEY")
	// 对齐官方 codex-rs：tui/src/lib.rs:717 与 app-server/src/lib.rs:610 均禁用 CODEX_API_KEY，
	// 仅 exec/src/lib.rs:886 启用；因此 codex_desktop 绝不读取 CODEX_API_KEY，codex CLI 仅作无 OAuth/OPENAI_API_KEY 时的 exec 回退，不覆盖交互式 OAuth。
	isCodexDesktop := strings.EqualFold(contract.DefaultRegistry.ResolveID(agent.Spec.ID), "codex_desktop")
	envCodexKey := ""
	if !isCodexDesktop {
		envCodexKey = lookupEnv("CODEX_API_KEY")
	}

	// 1. 本地 AgentDeck 网关
	if agent.Visual.GatewayActive || isGatewayEndpoint(providerBase, authAPIKey) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: firstNonEmptyStr(providerBase, agent.Visual.BaseURL),
			CredentialSource:  "config.toml + auth.json",
			MaskedCredential:  maskKeyHint(authAPIKey),
			KeyPresent:        true,
		}
	}

	// 2. 内置本地/云端 provider（对齐 codex-rs 内置保留 provider）
	lowProv := strings.ToLower(strings.TrimSpace(providerID))
	switch lowProv {
	case "ollama", "lmstudio":
		return EndpointAuthInfo{
			Kind:              AuthKindLocalProvider,
			IsOfficial:        false,
			ProviderLabel:     providerID,
			MethodCode:        "local",
			MethodDetail:      lowProv,
			EffectiveEndpoint: firstNonEmptyStr(providerBase, "http://localhost ("+lowProv+")"),
			CredentialSource:  "config.toml",
			KeyPresent:        true,
		}
	case "amazon-bedrock", "amazon-bedrock-runtime":
		return EndpointAuthInfo{
			Kind:              AuthKindCloudBedrock,
			IsOfficial:        true,
			ProviderLabel:     "AWS Bedrock",
			MethodCode:        "bedrock",
			MethodDetail:      "AWS IAM / SSO",
			EffectiveEndpoint: firstNonEmptyStr(providerBase, "AWS Bedrock"),
			CredentialSource:  "config.toml",
			KeyPresent:        true,
		}
	}

	// 3. 第三方自定义 model_provider 或非官方 base_url / openai_base_url
	if (providerID != "" && providerID != "openai") || (providerBase != "" && !isOfficialEndpointHost("codex", providerBase)) {
		info := EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     firstNonEmptyStr(extractHostLabel(providerBase), providerID),
			EffectiveEndpoint: providerBase,
			HasEnvOverride:    baseFromEnv,
		}
		if providerEnvKey != "" {
			envVal := lookupEnv(providerEnvKey)
			info.MethodCode = "env_key"
			info.MethodDetail = providerEnvKey
			info.CredentialSource = "ENV:" + providerEnvKey
			info.MaskedCredential = maskKeyHint(envVal)
			info.KeyPresent = envVal != ""
			info.HasEnvOverride = info.HasEnvOverride || envVal != ""
			if !info.KeyPresent && authAPIKey != "" {
				info.CredentialSource = "config.toml (" + providerEnvKey + ")"
			}
			return info
		}
		if token := stringField(providerValues, "experimental_bearer_token"); token != "" {
			info.MethodCode = "auth_token"
			info.CredentialSource = "config.toml"
			info.MaskedCredential = maskKeyHint(token)
			info.KeyPresent = true
			return info
		}
		if providerValues["auth"] != nil || providerValues["gateway_oauth"] != nil {
			info.MethodCode = "api_key_helper"
			info.CredentialSource = "config.toml"
			info.KeyPresent = true
			return info
		}
		if !requiresAuth {
			info.MethodCode = "local"
			info.MethodDetail = "no_auth"
			info.CredentialSource = "config.toml"
			info.KeyPresent = true
			return info
		}
		hasOAuth := hasAuthTokens || (agent.OAuth != nil && agent.OAuth.Active)
		oauthPlan := ""
		oauthAccount := ""
		if agent.OAuth != nil {
			oauthPlan = agent.OAuth.Plan
			oauthAccount = agent.OAuth.Account
		}
		// 对齐官方 codex-rs：requires_openai_auth=true 且 auth_mode=chatgpt/chatgptauthtokens 时走 auth.json OAuth tokens
		if (authMode == "chatgpt" || authMode == "chatgptauthtokens") && hasOAuth {
			info.MethodCode = "chatgpt_oauth"
			info.MethodDetail = firstNonEmptyStr(oauthPlan, "ChatGPT OAuth")
			info.CredentialSource = "auth.json"
			info.AccountLabel = oauthAccount
			info.KeyPresent = true
			return info
		}
		if authAPIKey != "" {
			info.MethodCode = "api_key"
			info.MethodDetail = "OPENAI_API_KEY"
			info.CredentialSource = "auth.json"
			info.MaskedCredential = maskKeyHint(authAPIKey)
			info.KeyPresent = true
			return info
		}
		if envOpenAIKey != "" {
			info.MethodCode = "env_key"
			info.MethodDetail = "OPENAI_API_KEY"
			info.CredentialSource = "ENV:OPENAI_API_KEY"
			info.MaskedCredential = maskKeyHint(envOpenAIKey)
			info.KeyPresent = true
			info.HasEnvOverride = true
			return info
		}
		if hasOAuth {
			info.MethodCode = "chatgpt_oauth"
			info.MethodDetail = firstNonEmptyStr(oauthPlan, "ChatGPT OAuth")
			info.CredentialSource = "auth.json"
			info.AccountLabel = oauthAccount
			info.KeyPresent = true
			return info
		}
		if envCodexKey != "" {
			info.MethodCode = "env_key"
			info.MethodDetail = "CODEX_API_KEY (exec)"
			info.CredentialSource = "ENV:CODEX_API_KEY"
			info.MaskedCredential = maskKeyHint(envCodexKey)
			info.KeyPresent = true
			info.HasEnvOverride = true
			return info
		}
		info.MethodCode = "none"
		info.CredentialSource = ternaryStr(baseFromEnv, "ENV:OPENAI_BASE_URL", "config.toml")
		return info
	}

	// 4. 官方 OpenAI / ChatGPT（对齐 codex-rs/tui、app-server 与 exec 认证差异）
	if authMode == "apikey" || authMode == "api_key" || (authAPIKey != "" && !hasAuthTokens && (agent.OAuth == nil || !agent.OAuth.Active)) {
		if authAPIKey != "" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialAPIKey,
				IsOfficial:        true,
				ProviderLabel:     "OpenAI API",
				MethodCode:        "api_key",
				MethodDetail:      "OPENAI_API_KEY",
				EffectiveEndpoint: firstNonEmptyStr(providerBase, officialAPIEndpoint),
				CredentialSource:  "auth.json",
				MaskedCredential:  maskKeyHint(authAPIKey),
				KeyPresent:        true,
			}
		}
		if envOpenAIKey != "" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialEnvKey,
				IsOfficial:        true,
				ProviderLabel:     "OpenAI API",
				MethodCode:        "env_key",
				MethodDetail:      "OPENAI_API_KEY",
				EffectiveEndpoint: firstNonEmptyStr(providerBase, officialAPIEndpoint),
				CredentialSource:  "ENV:OPENAI_API_KEY",
				MaskedCredential:  maskKeyHint(envOpenAIKey),
				KeyPresent:        true,
				HasEnvOverride:    true,
			}
		}
	}

	if (agent.OAuth != nil && agent.OAuth.Active) || authMode == "chatgpt" || authMode == "chatgptauthtokens" || hasAuthTokens {
		ep := officialChatGPTEndpoint
		if chatgptBaseURL != "" {
			ep = strings.TrimRight(chatgptBaseURL, "/") + "/codex"
		}
		plan := ""
		account := ""
		if agent.OAuth != nil {
			plan = agent.OAuth.Plan
			account = agent.OAuth.Account
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     "OpenAI ChatGPT",
			MethodCode:        "chatgpt_oauth",
			MethodDetail:      plan,
			EffectiveEndpoint: ep,
			CredentialSource:  "auth.json",
			AccountLabel:      account,
			KeyPresent:        true,
		}
	}

	if envOpenAIKey != "" {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialEnvKey,
			IsOfficial:        true,
			ProviderLabel:     "OpenAI API",
			MethodCode:        "env_key",
			MethodDetail:      "OPENAI_API_KEY",
			EffectiveEndpoint: firstNonEmptyStr(providerBase, officialAPIEndpoint),
			CredentialSource:  "ENV:OPENAI_API_KEY",
			MaskedCredential:  maskKeyHint(envOpenAIKey),
			KeyPresent:        true,
			HasEnvOverride:    true,
		}
	}

	if envCodexKey != "" {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialEnvKey,
			IsOfficial:        true,
			ProviderLabel:     "OpenAI API",
			MethodCode:        "env_key",
			MethodDetail:      "CODEX_API_KEY (exec)",
			EffectiveEndpoint: firstNonEmptyStr(providerBase, officialAPIEndpoint),
			CredentialSource:  "ENV:CODEX_API_KEY",
			MaskedCredential:  maskKeyHint(envCodexKey),
			KeyPresent:        true,
			HasEnvOverride:    true,
		}
	}

	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "OpenAI",
		MethodCode:        "none",
		EffectiveEndpoint: firstNonEmptyStr(providerBase, officialAPIEndpoint),
		KeyPresent:        false,
	}
}

func detectGeminiEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	const (
		officialAPIEndpoint   = "https://generativelanguage.googleapis.com"
		officialOAuthEndpoint = "https://cloudcode-pa.googleapis.com"
	)

	envPath := resolveRolePath(agent, "env")
	var envMap map[string]string
	if raw, err := readCachedFile(envPath); err == nil {
		envMap = formats.ParseEnv(string(raw))
	}
	readVar := func(key string) (val, src string, fromEnv bool) {
		if envMap != nil {
			if v := strings.TrimSpace(envMap[key]); v != "" {
				return v, ".env", false
			}
		}
		if v := lookupEnv(key); v != "" {
			return v, "ENV:" + key, true
		}
		return "", "", false
	}

	baseURL, baseSrc, baseFromEnv := readVar("GOOGLE_GEMINI_BASE_URL")
	if baseURL == "" {
		baseURL = strings.TrimSpace(agent.Visual.BaseURL)
		if baseURL != "" {
			baseSrc = ".env"
		}
	}
	apiKey, keySrc, keyFromEnv := readVar("GEMINI_API_KEY")
	if apiKey == "" {
		apiKey, keySrc, keyFromEnv = readVar("GOOGLE_API_KEY")
	}
	if apiKey == "" && agent.Visual.APIKey != "" {
		apiKey = strings.TrimSpace(agent.Visual.APIKey)
		keySrc = ".env"
	}

	selectedType := strings.ToLower(strings.TrimSpace(agent.Visual.AuthMode))
	if settingsPath := resolveGeminiSettingsPath(agent, envPath); settingsPath != "" {
		if raw, err := readCachedFile(settingsPath); err == nil {
			if obj, perr := formats.ParseJSONObject(string(raw)); perr == nil {
				if sec := mapField(obj, "security"); sec != nil {
					if auth := mapField(sec, "auth"); auth != nil {
						if st := strings.ToLower(strings.TrimSpace(stringField(auth, "selectedType"))); st != "" {
							selectedType = st
						}
					}
				}
			}
		}
	}

	// 1. 优先尊重 settings.json 显式选择的认证轨道（对齐官方 Gemini CLI：selectedType=oauth-personal 时走 Code Assist，不受 .env 残留 GOOGLE_GEMINI_BASE_URL 干扰）
	if selectedType == "oauth-personal" || selectedType == "login-with-google" {
		codeAssistEP, _, caFromEnv := readVar("CODE_ASSIST_ENDPOINT")
		ep := firstNonEmptyStr(codeAssistEP, officialOAuthEndpoint)
		if agent.OAuth != nil && agent.OAuth.Active {
			credSrc := filepath.Base(agent.OAuth.SourcePath)
			if credSrc == "" || credSrc == "." {
				credSrc = "oauth_creds.json"
			}
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialOAuth,
				IsOfficial:        true,
				ProviderLabel:     "Google OAuth",
				MethodCode:        "google_oauth",
				MethodDetail:      "Code Assist",
				EffectiveEndpoint: ep,
				CredentialSource:  credSrc,
				AccountLabel:      agent.OAuth.Account,
				KeyPresent:        true,
				HasEnvOverride:    caFromEnv,
			}
		}
		return EndpointAuthInfo{
			Kind:              AuthKindUnauthenticated,
			IsOfficial:        true,
			ProviderLabel:     "Google OAuth",
			MethodCode:        "none",
			EffectiveEndpoint: ep,
			CredentialSource:  "settings.json",
			KeyPresent:        false,
			HasEnvOverride:    caFromEnv,
		}
	}

	useVertex, vSrc, vFromEnv := readVar("GOOGLE_GENAI_USE_VERTEXAI")
	if selectedType == "vertex-ai" || (selectedType != "gemini-api-key" && (strings.EqualFold(useVertex, "true") || useVertex == "1")) {
		proj, _, _ := readVar("GOOGLE_CLOUD_PROJECT")
		ep := "Google Vertex AI"
		if proj != "" {
			ep = "Google Vertex AI (" + proj + ")"
		}
		return EndpointAuthInfo{
			Kind:              AuthKindCloudVertex,
			IsOfficial:        true,
			ProviderLabel:     "Google Vertex AI",
			MethodCode:        "vertex",
			MethodDetail:      firstNonEmptyStr(proj, "GCP ADC"),
			EffectiveEndpoint: ep,
			CredentialSource:  firstNonEmptyStr(vSrc, "settings.json"),
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
			HasEnvOverride:    vFromEnv,
		}
	}
	if selectedType == "cloud-shell" || selectedType == "compute-default-credentials" {
		return EndpointAuthInfo{
			Kind:              AuthKindCloudVertex,
			IsOfficial:        true,
			ProviderLabel:     "Google Cloud",
			MethodCode:        "vertex",
			MethodDetail:      selectedType,
			EffectiveEndpoint: officialOAuthEndpoint,
			CredentialSource:  "settings.json",
			KeyPresent:        true,
		}
	}

	// 2. 本地 AgentDeck 网关
	if agent.Visual.GatewayActive || isGatewayEndpoint(baseURL, apiKey) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: firstNonEmptyStr(baseURL, agent.Visual.BaseURL),
			CredentialSource:  firstNonEmptyStr(keySrc, baseSrc, ".env"),
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
			HasEnvOverride:    baseFromEnv,
		}
	}

	// 3. 自定义中转站端点（仅在 API Key / 未指定 OAuth 轨道时生效）
	if baseURL != "" && !isOfficialEndpointHost("gemini", baseURL) {
		return EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     extractHostLabel(baseURL),
			MethodCode:        ternaryStr(apiKey != "", "api_key", "none"),
			MethodDetail:      ternaryStr(apiKey != "", "GEMINI_API_KEY", ""),
			EffectiveEndpoint: baseURL,
			CredentialSource:  firstNonEmptyStr(keySrc, baseSrc),
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        apiKey != "",
			HasEnvOverride:    baseFromEnv || keyFromEnv,
		}
	}

	// 4. 明确选中 Gemini API Key 或仅配了 API Key
	if selectedType == "gemini-api-key" && apiKey != "" {
		kind := AuthKindOfficialAPIKey
		if keyFromEnv {
			kind = AuthKindOfficialEnvKey
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        true,
			ProviderLabel:     "Google AI Studio",
			MethodCode:        "api_key",
			MethodDetail:      "GEMINI_API_KEY",
			EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
			CredentialSource:  firstNonEmptyStr(keySrc, ".env"),
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
			HasEnvOverride:    keyFromEnv,
		}
	}

	// 5. 未显式指定 selectedType 时，回退检测已登录 Google OAuth 个人账号
	if agent.OAuth != nil && agent.OAuth.Active {
		credSrc := filepath.Base(agent.OAuth.SourcePath)
		if credSrc == "" || credSrc == "." {
			credSrc = "oauth_creds.json"
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     "Google OAuth",
			MethodCode:        "google_oauth",
			MethodDetail:      "Code Assist",
			EffectiveEndpoint: officialOAuthEndpoint,
			CredentialSource:  credSrc,
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}

	// 6. 回退检查 API Key
	if apiKey != "" {
		kind := AuthKindOfficialAPIKey
		if keyFromEnv {
			kind = AuthKindOfficialEnvKey
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        true,
			ProviderLabel:     "Google AI Studio",
			MethodCode:        "api_key",
			MethodDetail:      "GEMINI_API_KEY",
			EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
			CredentialSource:  firstNonEmptyStr(keySrc, ".env"),
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
			HasEnvOverride:    keyFromEnv,
		}
	}

	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "Google Gemini",
		MethodCode:        "none",
		EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
		KeyPresent:        false,
	}
}

func detectGrokEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	const (
		officialAPIEndpoint  = "https://api.x.ai/v1"
		officialOIDCEndpoint = "https://cli-chat-proxy.grok.com/v1"
	)

	baseURL := strings.TrimSpace(agent.Visual.BaseURL)
	apiKey := strings.TrimSpace(agent.Visual.APIKey)
	envKeyName := ""
	if agent.Visual.ExtraEnv != nil {
		envKeyName = strings.TrimSpace(agent.Visual.ExtraEnv["env_key"])
	}

	// 1. 本地 AgentDeck 网关
	if agent.Visual.GatewayActive || isGatewayEndpoint(baseURL, apiKey) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: baseURL,
			CredentialSource:  "config.toml",
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
		}
	}

	// 2. 第三方自定义 / 中转站端点
	if baseURL != "" && !isOfficialEndpointHost("grokbuild", baseURL) {
		info := EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     extractHostLabel(baseURL),
			EffectiveEndpoint: baseURL,
		}
		if apiKey != "" {
			info.MethodCode = "api_key"
			info.CredentialSource = "config.toml"
			info.MaskedCredential = maskKeyHint(apiKey)
			info.KeyPresent = true
			return info
		}
		if envKeyName != "" {
			v := lookupEnv(envKeyName)
			info.MethodCode = "env_key"
			info.MethodDetail = envKeyName
			info.CredentialSource = "ENV:" + envKeyName
			info.MaskedCredential = maskKeyHint(v)
			info.KeyPresent = v != ""
			info.HasEnvOverride = v != ""
			return info
		}
		info.MethodCode = "none"
		info.CredentialSource = "config.toml"
		return info
	}

	cfgPath := resolveRolePath(agent, "config")
	if cfgPath == "" && agent.Env.HomeDir != "" {
		cfgPath = agent.Env.JoinHome(".grok", "config.toml")
	}
	var raw []byte
	if cfgPath != "" {
		var err error
		raw, err = readCachedFileTrimBOM(cfgPath)
		if err != nil && !os.IsNotExist(err) {
			return EndpointAuthInfo{Kind: AuthKindUnknown}
		}
	}
	policy, ok := grokAuthPolicy(raw, lookupEnv)
	if !ok {
		return EndpointAuthInfo{Kind: AuthKindUnknown}
	}
	allowKeys := !policy.DisableAPIKeyAuth && policy.PreferredMethod != "oidc"
	// 3. 官方 Grok Build 认证优先级（对齐 xai-grok-login：GROK_DEPLOYMENT_KEY > config api_key / env_key > XAI_API_KEY > OIDC auth.json）
	if depKey := lookupEnv("GROK_DEPLOYMENT_KEY"); depKey != "" {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialEnvKey,
			IsOfficial:        true,
			ProviderLabel:     "xAI Enterprise",
			MethodCode:        "env_key",
			MethodDetail:      "GROK_DEPLOYMENT_KEY",
			EffectiveEndpoint: firstNonEmptyStr(baseURL, officialOIDCEndpoint),
			CredentialSource:  "ENV:GROK_DEPLOYMENT_KEY",
			MaskedCredential:  maskKeyHint(depKey),
			KeyPresent:        true,
			HasEnvOverride:    true,
		}
	}
	if allowKeys {
		if apiKey != "" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialAPIKey,
				IsOfficial:        true,
				ProviderLabel:     "xAI API",
				MethodCode:        "api_key",
				MethodDetail:      "config.toml",
				EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
				CredentialSource:  "config.toml",
				MaskedCredential:  maskKeyHint(apiKey),
				KeyPresent:        true,
			}
		}
		if envKeyName != "" {
			if v := lookupEnv(envKeyName); v != "" {
				return EndpointAuthInfo{
					Kind:              AuthKindOfficialEnvKey,
					IsOfficial:        true,
					ProviderLabel:     "xAI API",
					MethodCode:        "env_key",
					MethodDetail:      envKeyName,
					EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
					CredentialSource:  "ENV:" + envKeyName,
					MaskedCredential:  maskKeyHint(v),
					KeyPresent:        true,
					HasEnvOverride:    true,
				}
			}
		}
		for _, kName := range []string{"XAI_API_KEY", "GROK_CODE_XAI_API_KEY"} {
			if v := lookupEnv(kName); v != "" {
				return EndpointAuthInfo{
					Kind:              AuthKindOfficialEnvKey,
					IsOfficial:        true,
					ProviderLabel:     "xAI API",
					MethodCode:        "env_key",
					MethodDetail:      kName,
					EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
					CredentialSource:  "ENV:" + kName,
					MaskedCredential:  maskKeyHint(v),
					KeyPresent:        true,
					HasEnvOverride:    true,
				}
			}
		}
	}
	if agent.OAuth != nil && agent.OAuth.Active && (policy.PreferredMethod == "" || policy.PreferredMethod == agent.OAuth.AuthMethod) && (allowKeys || agent.OAuth.AuthMethod != "api_key") {
		method := strings.ToLower(strings.TrimSpace(agent.OAuth.AuthMethod))
		if method == "api_key" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialAPIKey,
				IsOfficial:        true,
				ProviderLabel:     "xAI API",
				MethodCode:        "auth_json_api_key",
				MethodDetail:      "API Key",
				EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
				CredentialSource:  "auth.json",
				AccountLabel:      agent.OAuth.Account,
				KeyPresent:        true,
			}
		}
		if method == "external" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialOAuth,
				IsOfficial:        true,
				ProviderLabel:     "xAI External",
				MethodCode:        "xai_external",
				MethodDetail:      firstNonEmptyStr(agent.OAuth.Plan, "EXTERNAL"),
				EffectiveEndpoint: firstNonEmptyStr(baseURL, officialOIDCEndpoint),
				CredentialSource:  "auth.json",
				AccountLabel:      agent.OAuth.Account,
				KeyPresent:        true,
			}
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     "xAI OIDC",
			MethodCode:        "xai_oidc",
			MethodDetail:      agent.OAuth.Plan,
			EffectiveEndpoint: officialOIDCEndpoint,
			CredentialSource:  "auth.json",
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "xAI",
		MethodCode:        "none",
		EffectiveEndpoint: firstNonEmptyStr(baseURL, officialAPIEndpoint),
		KeyPresent:        false,
	}
}

func detectKiroEndpointAuth(agent DiscoveredAgent) EndpointAuthInfo {
	const officialEndpoint = "AWS Kiro / CodeWhisperer"
	if agent.OAuth != nil && agent.OAuth.Active {
		methodCode := "kiro_social"
		if strings.EqualFold(agent.OAuth.AuthMethod, "IdC") || strings.Contains(strings.ToLower(agent.OAuth.Provider), "builder") || strings.Contains(strings.ToLower(agent.OAuth.Provider), "enterprise") {
			methodCode = "kiro_idc"
		}
		credSrc := filepath.Base(agent.OAuth.SourcePath)
		if credSrc == "" || credSrc == "." {
			if strings.EqualFold(agent.Spec.ID, "kiro_cli") {
				credSrc = "data.sqlite3"
			} else {
				credSrc = "kiro-auth-token.json"
			}
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     agent.OAuth.Provider,
			MethodCode:        methodCode,
			MethodDetail:      agent.OAuth.Plan,
			EffectiveEndpoint: officialEndpoint,
			CredentialSource:  credSrc,
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "AWS Kiro",
		MethodCode:        "none",
		EffectiveEndpoint: officialEndpoint,
		KeyPresent:        false,
	}
}

func detectAntigravityEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	const officialEndpoint = "Google Antigravity (CCPA / AICode)"
	baseURL := strings.TrimSpace(agent.Visual.BaseURL)
	apiKey := strings.TrimSpace(agent.Visual.APIKey)

	if agent.Visual.GatewayActive || isGatewayEndpoint(baseURL, apiKey) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: baseURL,
			CredentialSource:  "config.json",
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
		}
	}
	if baseURL != "" && strings.EqualFold(agent.Visual.AuthMode, "gateway") {
		return EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     extractHostLabel(baseURL),
			MethodCode:        ternaryStr(apiKey != "", "api_key", "none"),
			MethodDetail:      firstNonEmptyStr(agent.Visual.WireAPI, "gateway"),
			EffectiveEndpoint: baseURL,
			CredentialSource:  "config.json",
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        apiKey != "",
		}
	}
	if agent.OAuth != nil && agent.OAuth.Active {
		credSrc := filepath.Base(agent.OAuth.SourcePath)
		if credSrc == "" || credSrc == "." {
			credSrc = "antigravity-oauth-token"
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     agent.OAuth.Provider,
			MethodCode:        "google_oauth",
			MethodDetail:      firstNonEmptyStr(agent.OAuth.Plan, "Antigravity"),
			EffectiveEndpoint: officialEndpoint,
			CredentialSource:  credSrc,
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	if gk := lookupEnv("GEMINI_API_KEY"); gk != "" {
		ep := firstNonEmptyStr(lookupEnv("GOOGLE_GEMINI_BASE_URL"), "https://generativelanguage.googleapis.com")
		kind := AuthKindOfficialEnvKey
		isOff := isOfficialEndpointHost("gemini", ep)
		if !isOff {
			kind = AuthKindRelay
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        isOff,
			ProviderLabel:     ternaryStr(isOff, "Google Gemini API", extractHostLabel(ep)),
			MethodCode:        "env_key",
			MethodDetail:      "GEMINI_API_KEY",
			EffectiveEndpoint: ep,
			CredentialSource:  "ENV:GEMINI_API_KEY",
			MaskedCredential:  maskKeyHint(gk),
			KeyPresent:        true,
			HasEnvOverride:    true,
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "Google Antigravity",
		MethodCode:        "none",
		EffectiveEndpoint: officialEndpoint,
		KeyPresent:        false,
	}
}

func detectCursorEndpointAuth(agent DiscoveredAgent) EndpointAuthInfo {
	const officialEndpoint = "https://api2.cursor.sh"
	if base := strings.TrimSpace(agent.Visual.BaseURL); base != "" && !isOfficialEndpointHost("cursor", base) {
		return EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     extractHostLabel(base),
			MethodCode:        ternaryStr(agent.Visual.APIKey != "", "api_key", "none"),
			EffectiveEndpoint: base,
			CredentialSource:  "settings.json",
			MaskedCredential:  maskKeyHint(agent.Visual.APIKey),
			KeyPresent:        agent.Visual.APIKey != "",
		}
	}
	if agent.OAuth != nil && agent.OAuth.Active {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     "Cursor Account",
			MethodCode:        "cursor_session",
			MethodDetail:      agent.OAuth.Plan,
			EffectiveEndpoint: officialEndpoint,
			CredentialSource:  "state.vscdb",
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "Cursor",
		MethodCode:        "none",
		EffectiveEndpoint: officialEndpoint,
		KeyPresent:        false,
	}
}

func detectCursorCLIEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	const officialEndpoint = "https://api2.cursor.sh"
	ep := firstNonEmptyStr(lookupEnv("CURSOR_API_ENDPOINT"), strings.TrimSpace(agent.Visual.BaseURL))
	apiKey := lookupEnv("CURSOR_API_KEY")
	fromEnvKey := apiKey != ""
	if apiKey == "" {
		apiKey = strings.TrimSpace(agent.Visual.APIKey)
	}
	if ep != "" && !isOfficialEndpointHost("cursor_cli", ep) {
		return EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     extractHostLabel(ep),
			MethodCode:        ternaryStr(fromEnvKey, "env_key", ternaryStr(apiKey != "", "api_key", "none")),
			MethodDetail:      ternaryStr(fromEnvKey, "CURSOR_API_KEY", ""),
			EffectiveEndpoint: ep,
			CredentialSource:  ternaryStr(fromEnvKey, "ENV:CURSOR_API_KEY", "cli-config.json"),
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        apiKey != "",
			HasEnvOverride:    lookupEnv("CURSOR_API_ENDPOINT") != "" || fromEnvKey,
		}
	}
	if apiKey != "" {
		kind := AuthKindOfficialAPIKey
		if fromEnvKey {
			kind = AuthKindOfficialEnvKey
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        true,
			ProviderLabel:     "Cursor CLI",
			MethodCode:        ternaryStr(fromEnvKey, "env_key", "api_key"),
			MethodDetail:      ternaryStr(fromEnvKey, "CURSOR_API_KEY", "cli-config.json"),
			EffectiveEndpoint: firstNonEmptyStr(ep, officialEndpoint),
			CredentialSource:  ternaryStr(fromEnvKey, "ENV:CURSOR_API_KEY", "cli-config.json"),
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
			HasEnvOverride:    fromEnvKey,
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindOfficialDefault,
		IsOfficial:        true,
		ProviderLabel:     "Cursor CLI",
		MethodCode:        "app_managed",
		EffectiveEndpoint: firstNonEmptyStr(ep, officialEndpoint),
		KeyPresent:        false,
	}
}

func detectOpenCodeEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	baseURL := strings.TrimSpace(agent.Visual.BaseURL)
	apiKey := strings.TrimSpace(agent.Visual.APIKey)

	providerID := ""
	if p, _, ok := strings.Cut(strings.TrimSpace(agent.Visual.Model), "/"); ok {
		providerID = strings.TrimSpace(p)
	}

	if agent.Visual.GatewayActive || isGatewayEndpoint(baseURL, apiKey) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: baseURL,
			CredentialSource:  "opencode.jsonc",
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
		}
	}
	if baseURL != "" {
		isOff := isOfficialEndpointHost("claude", baseURL) || isOfficialEndpointHost("codex", baseURL) || isOfficialEndpointHost("gemini", baseURL) || isOfficialEndpointHost("grokbuild", baseURL)
		kind := AuthKindRelay
		if isOff {
			kind = AuthKindOfficialAPIKey
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        isOff,
			ProviderLabel:     firstNonEmptyStr(providerID, extractHostLabel(baseURL)),
			MethodCode:        ternaryStr(apiKey != "", "api_key", "none"),
			EffectiveEndpoint: baseURL,
			CredentialSource:  "opencode.jsonc",
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        apiKey != "",
		}
	}
	if agent.OAuth != nil && agent.OAuth.Active {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     "OpenCode OAuth",
			MethodCode:        "oauth",
			MethodDetail:      agent.OAuth.Account,
			EffectiveEndpoint: firstNonEmptyStr(providerID, "OpenCode Providers"),
			CredentialSource:  "auth.json",
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	if apiKey != "" {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialAPIKey,
			IsOfficial:        true,
			ProviderLabel:     firstNonEmptyStr(providerID, "OpenCode"),
			MethodCode:        "api_key",
			EffectiveEndpoint: firstNonEmptyStr(providerID, "OpenCode Providers"),
			CredentialSource:  "opencode.jsonc / auth.json",
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
		}
	}
	for _, envVar := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY"} {
		if v := lookupEnv(envVar); v != "" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialEnvKey,
				IsOfficial:        true,
				ProviderLabel:     firstNonEmptyStr(providerID, "OpenCode"),
				MethodCode:        "env_key",
				MethodDetail:      envVar,
				EffectiveEndpoint: firstNonEmptyStr(providerID, "OpenCode Providers"),
				CredentialSource:  "ENV:" + envVar,
				MaskedCredential:  maskKeyHint(v),
				KeyPresent:        true,
				HasEnvOverride:    true,
			}
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     firstNonEmptyStr(providerID, "OpenCode"),
		MethodCode:        "none",
		EffectiveEndpoint: firstNonEmptyStr(providerID, "OpenCode Providers"),
		KeyPresent:        false,
	}
}

func detectCopilotEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	const officialEndpoint = "https://api.githubcopilot.com"
	base := strings.TrimSpace(agent.Visual.BaseURL)
	if agent.Visual.GatewayActive || isGatewayEndpoint(base, agent.Visual.APIKey) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: base,
			CredentialSource:  "providers.json",
			MaskedCredential:  maskKeyHint(agent.Visual.APIKey),
			KeyPresent:        true,
		}
	}
	if base != "" && !isOfficialEndpointHost("copilot", base) {
		return EndpointAuthInfo{
			Kind:              AuthKindRelay,
			IsOfficial:        false,
			ProviderLabel:     extractHostLabel(base),
			MethodCode:        ternaryStr(agent.Visual.APIKey != "", "api_key", "none"),
			MethodDetail:      "BYOK",
			EffectiveEndpoint: base,
			CredentialSource:  "providers.json",
			MaskedCredential:  maskKeyHint(agent.Visual.APIKey),
			KeyPresent:        agent.Visual.APIKey != "",
		}
	}
	if agent.OAuth != nil && agent.OAuth.Active {
		credSrc := filepath.Base(agent.OAuth.SourcePath)
		if credSrc == "" || credSrc == "." {
			credSrc = "hosts.json"
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     agent.OAuth.Provider,
			MethodCode:        "github_oauth",
			EffectiveEndpoint: officialEndpoint,
			CredentialSource:  credSrc,
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	for _, envVar := range []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
		if v := lookupEnv(envVar); v != "" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialEnvKey,
				IsOfficial:        true,
				ProviderLabel:     "GitHub Copilot",
				MethodCode:        "env_key",
				MethodDetail:      envVar,
				EffectiveEndpoint: officialEndpoint,
				CredentialSource:  "ENV:" + envVar,
				MaskedCredential:  maskKeyHint(v),
				KeyPresent:        true,
				HasEnvOverride:    true,
			}
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindUnauthenticated,
		IsOfficial:        true,
		ProviderLabel:     "GitHub Copilot",
		MethodCode:        "none",
		EffectiveEndpoint: officialEndpoint,
		KeyPresent:        false,
	}
}

func detectGenericEndpointAuth(agent DiscoveredAgent, lookupEnv func(string) string) EndpointAuthInfo {
	baseURL := strings.TrimSpace(agent.Visual.BaseURL)
	apiKey := strings.TrimSpace(agent.Visual.APIKey)
	defaultEP := defaultOfficialEndpointForAgent(agent.Spec)
	primaryName := filepath.Base(strings.TrimSpace(agent.PrimaryConfigPath))
	if primaryName == "" || primaryName == "." {
		primaryName = "config"
	}

	if agent.Visual.GatewayActive || isGatewayEndpoint(baseURL, apiKey) {
		return EndpointAuthInfo{
			Kind:              AuthKindGateway,
			IsOfficial:        false,
			ProviderLabel:     "AgentDeck Gateway",
			MethodCode:        "gateway",
			EffectiveEndpoint: baseURL,
			CredentialSource:  primaryName,
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
		}
	}
	if baseURL != "" {
		isOff := isOfficialEndpointHost(agent.Spec.ID, baseURL)
		kind := AuthKindRelay
		if isOff {
			kind = AuthKindOfficialAPIKey
		}
		return EndpointAuthInfo{
			Kind:              kind,
			IsOfficial:        isOff,
			ProviderLabel:     extractHostLabel(baseURL),
			MethodCode:        ternaryStr(apiKey != "", "api_key", "none"),
			EffectiveEndpoint: baseURL,
			CredentialSource:  primaryName,
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        apiKey != "",
		}
	}
	if agent.OAuth != nil && agent.OAuth.Active {
		credSrc := filepath.Base(agent.OAuth.SourcePath)
		if credSrc == "" || credSrc == "." {
			credSrc = primaryName
		}
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialOAuth,
			IsOfficial:        true,
			ProviderLabel:     agent.OAuth.Provider,
			MethodCode:        "oauth",
			MethodDetail:      agent.OAuth.Plan,
			EffectiveEndpoint: defaultEP,
			CredentialSource:  credSrc,
			AccountLabel:      agent.OAuth.Account,
			KeyPresent:        true,
		}
	}
	if apiKey != "" {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialAPIKey,
			IsOfficial:        true,
			ProviderLabel:     firstNonEmptyStr(agent.Spec.Vendor, agent.Spec.Name),
			MethodCode:        "api_key",
			EffectiveEndpoint: defaultEP,
			CredentialSource:  primaryName,
			MaskedCredential:  maskKeyHint(apiKey),
			KeyPresent:        true,
		}
	}
	for _, envVar := range knownEnvKeysForAgent(agent.Spec.ID) {
		if v := lookupEnv(envVar); v != "" {
			return EndpointAuthInfo{
				Kind:              AuthKindOfficialEnvKey,
				IsOfficial:        true,
				ProviderLabel:     firstNonEmptyStr(agent.Spec.Vendor, agent.Spec.Name),
				MethodCode:        "env_key",
				MethodDetail:      envVar,
				EffectiveEndpoint: defaultEP,
				CredentialSource:  "ENV:" + envVar,
				MaskedCredential:  maskKeyHint(v),
				KeyPresent:        true,
				HasEnvOverride:    true,
			}
		}
	}

	// 桌面端/IDE/扩展自身管理凭据时标记为 official_default（区分于明确未登录的 CLI）
	k := agent.EffectiveInstallKind()
	if k == InstallKindDesktop || k == InstallKindIDE || k == InstallKindExtension {
		return EndpointAuthInfo{
			Kind:              AuthKindOfficialDefault,
			IsOfficial:        true,
			ProviderLabel:     firstNonEmptyStr(agent.Spec.Vendor, agent.Spec.Name),
			MethodCode:        "app_managed",
			EffectiveEndpoint: defaultEP,
			KeyPresent:        false,
		}
	}
	return EndpointAuthInfo{
		Kind:              AuthKindOfficialDefault,
		IsOfficial:        true,
		ProviderLabel:     firstNonEmptyStr(agent.Spec.Vendor, agent.Spec.Name),
		MethodCode:        "default",
		EffectiveEndpoint: defaultEP,
		KeyPresent:        false,
	}
}

func defaultOfficialEndpointForAgent(spec AgentSpec) string {
	if policy, ok := contract.DefaultRegistry.LookupAuthPolicy(spec.ID); ok {
		if eps := policy.OfficialEndpoints(); len(eps) > 0 && strings.TrimSpace(eps[0]) != "" {
			return eps[0]
		}
	}
	if h := strings.TrimSpace(spec.Homepage); h != "" {
		return extractHostLabel(h)
	}
	return spec.Name
}

func knownEnvKeysForAgent(agentID string) []string {
	if policy, ok := contract.DefaultRegistry.LookupAuthPolicy(agentID); ok {
		return policy.EnvKeyNames()
	}
	return nil
}

func isOfficialEndpointHost(agentID, rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	policy, ok := contract.DefaultRegistry.LookupAuthPolicy(agentID)
	if !ok {
		return false
	}
	for _, ep := range policy.OfficialEndpoints() {
		trimmed := strings.ToLower(strings.TrimSpace(ep))
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "*.") {
			if strings.HasSuffix(host, trimmed[1:]) {
				return true
			}
			continue
		}
		if eu, parseErr := url.Parse(trimmed); parseErr == nil && eu.Host != "" {
			if host == strings.ToLower(eu.Hostname()) {
				return true
			}
		}
	}
	return false
}

func extractHostLabel(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return u.Host
	}
	return s
}

func maskKeyHint(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

func ternaryStr(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

// RefreshAgentAuthInfo 根据当前配置与 OAuth 状态刷新并返回最新 EndpointAuthInfo（供写盘/切方案后调用）
func RefreshAgentAuthInfo(agent *DiscoveredAgent) {
	if agent == nil {
		return
	}
	agent.AuthInfo = DetectEndpointAuth(*agent)
}

// Unused helper guard for envscan import check if needed in future expansions
var _ = envscan.KindWindows
