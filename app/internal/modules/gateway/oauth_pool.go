package gateway

import (
	"net/url"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
)

const (
	// defaultOAuthPoolCooldown 为 OAuth 账号遇到 429/401/402/403 且无 Retry-After 时的默认冷却时长
	defaultOAuthPoolCooldown = 60 * time.Second
)

// OAuthPoolCredential 描述显式 OAuth 账号池中的单条可用凭据
type OAuthPoolCredential struct {
	AccountID    string            `json:"accountId"`
	Label        string            `json:"label"`
	AgentID      string            `json:"agentId"`
	Provider     string            `json:"provider,omitempty"`
	BaseURL      string            `json:"baseUrl"`
	Protocol     appcfg.Protocol   `json:"protocol"`
	AuthHeader   string            `json:"authHeader"`
	Token        string            `json:"token"`
	ExtraHeaders map[string]string `json:"extraHeaders,omitempty"`
}

// oauthPoolAccountState 记录单个 OAuth 池账号的限流冷却与失败状态
type oauthPoolAccountState struct {
	cooldownUntil       time.Time
	consecutiveFailures int
	lastError           string
}

// oauthPoolManager 管理显式 OAuth 账号池的提供器、轮询游标与按账号冷却状态
type oauthPoolManager struct {
	mu       sync.Mutex
	provider func(agentID string) []OAuthPoolCredential
	states   map[string]*oauthPoolAccountState
	rrCursor map[string]int
	nowFunc  func() time.Time
}

func newOAuthPoolManager() *oauthPoolManager {
	return &oauthPoolManager{
		states:   make(map[string]*oauthPoolAccountState),
		rrCursor: make(map[string]int),
		nowFunc:  time.Now,
	}
}

// SetOAuthPoolProvider 注册显式 OAuth 账号池凭证提供器；仅在网关配置显式开启 OAuthPoolEnabled 且命中 OAuthPoolAgents 时生效
func (s *Server) SetOAuthPoolProvider(fn func(agentID string) []OAuthPoolCredential) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.oauthPool == nil {
		s.oauthPool = newOAuthPoolManager()
	}
	pool := s.oauthPool
	s.mu.Unlock()

	pool.mu.Lock()
	pool.provider = fn
	pool.mu.Unlock()
}

// ResetOAuthPoolCooldowns 手动清除 OAuth 账号池中所有账号的冷却状态
func (s *Server) ResetOAuthPoolCooldowns() {
	if s == nil {
		return
	}
	s.mu.RLock()
	pool := s.oauthPool
	s.mu.RUnlock()
	if pool == nil {
		return
	}
	pool.mu.Lock()
	pool.states = make(map[string]*oauthPoolAccountState)
	pool.mu.Unlock()
}

// isOAuthPoolActiveForAgent 严格判定 OAuth 账号池是否针对指定 Agent 显式启用（默认关闭）
func isOAuthPoolActiveForAgent(cfg appcfg.GatewayConfig, agentID string) bool {
	if !cfg.OAuthPoolEnabled || len(cfg.OAuthPoolAgents) == 0 {
		return false
	}
	normAgent := strings.ToLower(strings.TrimSpace(agentID))
	if normAgent == "" {
		return false
	}
	base := normalizeOAuthPoolAgentID(baseAgentID(normAgent))
	for _, entry := range cfg.OAuthPoolAgents {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		if e == normAgent || normalizeOAuthPoolAgentID(e) == base {
			return true
		}
	}
	return false
}

func normalizeOAuthPoolAgentID(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	switch s {
	case "grok":
		return "grokbuild"
	case "codex_desktop":
		return "codex"
	case "opencode_desktop":
		return "opencode"
	case "kiro_cli":
		return "kiro"
	case "antigravity_cli":
		return "antigravity"
	case "cursor_cli":
		return "cursor"
	default:
		return s
	}
}

func normalizeOAuthPoolProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "openai", "codex", "chatgpt":
		return "openai"
	case "anthropic", "claude":
		return "anthropic"
	case "xai", "x-ai", "grok", "grokbuild":
		return "xai"
	case "kiro", "aws-kiro", "codewhisperer":
		return "kiro"
	case "google", "gemini", "google-vertex", "vertex", "vertex_ai", "antigravity":
		return "google"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func providerForBaseURLHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	switch {
	case h == "api.openai.com" || h == "chatgpt.com":
		return "openai"
	case h == "api.anthropic.com":
		return "anthropic"
	case h == "api.x.ai" || h == "cli-chat-proxy.grok.com":
		return "xai"
	case (strings.HasSuffix(h, ".amazonaws.com") && (strings.HasPrefix(h, "codewhisperer.") || strings.HasPrefix(h, "q."))) ||
		(strings.HasPrefix(h, "runtime.") && strings.HasSuffix(h, ".kiro.dev")):
		return "kiro"
	case h == "generativelanguage.googleapis.com":
		return "google"
	default:
		return ""
	}
}

func providerForProtocol(proto appcfg.Protocol) string {
	switch canonicalProtocol(proto) {
	case appcfg.ProtocolAnthropicMessages:
		return "anthropic"
	case appcfg.ProtocolOpenAIResponses:
		return "openai"
	case appcfg.ProtocolGrokResponses:
		return "xai"
	case appcfg.ProtocolKiroEventStream:
		return "kiro"
	case appcfg.ProtocolGemini:
		return "google"
	default:
		return ""
	}
}

func isOpenAIReasoningModelName(m string) bool {
	if len(m) < 2 || m[0] != 'o' || (m[1] != '1' && m[1] != '3' && m[1] != '4') {
		return false
	}
	return len(m) == 2 || m[2] == '-' || m[2] == '.' || m[2] == '_'
}

func inferProviderFromModel(reqModel string) string {
	m := strings.ToLower(strings.TrimSpace(reqModel))
	if m == "" {
		return ""
	}
	if prefix, rest, ok := strings.Cut(m, "/"); ok {
		prefix = strings.TrimSpace(prefix)
		if prefix != "" {
			if norm := normalizeOAuthPoolProvider(prefix); norm != "" {
				return norm
			}
		}
		m = strings.TrimSpace(rest)
		if m == "" {
			return ""
		}
	}
	switch {
	case strings.HasPrefix(m, "claude"):
		return "anthropic"
	case strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "gpt4") || strings.HasPrefix(m, "gpt5") ||
		strings.HasPrefix(m, "chatgpt-") || strings.HasPrefix(m, "codex") || isOpenAIReasoningModelName(m):
		return "openai"
	case strings.HasPrefix(m, "grok"):
		return "xai"
	case strings.HasPrefix(m, "gemini"):
		return "google"
	default:
		return ""
	}
}

func effectiveCredentialProvider(cred OAuthPoolCredential) string {
	if p := normalizeOAuthPoolProvider(cred.Provider); p != "" {
		return p
	}
	if u, err := url.Parse(strings.TrimSpace(cred.BaseURL)); err == nil && u.Host != "" {
		if p := providerForBaseURLHost(u.Hostname()); p != "" {
			return p
		}
	}
	if p := providerForProtocol(cred.Protocol); p != "" {
		return p
	}
	switch normalizeOAuthPoolAgentID(baseAgentID(cred.AgentID)) {
	case "claude":
		return "anthropic"
	case "codex":
		return "openai"
	case "grokbuild":
		return "xai"
	case "kiro":
		return "kiro"
	default:
		return ""
	}
}

func isValidOAuthPoolCredential(cred OAuthPoolCredential) bool {
	if cred.AccountID == "" || cred.Token == "" || cred.BaseURL == "" {
		return false
	}
	u, err := url.Parse(cred.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	loopback := isLoopbackHost(host)
	agentBase := normalizeOAuthPoolAgentID(baseAgentID(cred.AgentID))

	// 拦截尚未提供 Code Assist / CCPA 协议转换器的原生 Google OAuth 令牌误发至公开 Gemini API
	if (agentBase == "gemini" || agentBase == "antigravity") &&
		(cred.Protocol == appcfg.ProtocolGemini || host == "generativelanguage.googleapis.com") {
		return false
	}

	prov := normalizeOAuthPoolProvider(cred.Provider)
	hostProv := providerForBaseURLHost(host)
	protoProv := providerForProtocol(cred.Protocol)
	authHdr := strings.TrimSpace(cred.AuthHeader)

	if prov != "" {
		switch prov {
		case "openai":
			if cred.Protocol != appcfg.ProtocolOpenAIResponses && cred.Protocol != appcfg.ProtocolOpenAIChat {
				return false
			}
			if authHdr != "" && !strings.EqualFold(authHdr, "Authorization") {
				return false
			}
		case "anthropic":
			if cred.Protocol != appcfg.ProtocolAnthropicMessages {
				return false
			}
			if authHdr != "" && !strings.EqualFold(authHdr, "Authorization") && !strings.EqualFold(authHdr, "x-api-key") {
				return false
			}
		case "xai":
			if cred.Protocol != appcfg.ProtocolGrokResponses && cred.Protocol != appcfg.ProtocolOpenAIChat {
				return false
			}
			if authHdr != "" && !strings.EqualFold(authHdr, "Authorization") {
				return false
			}
		case "kiro":
			if canonicalProtocol(cred.Protocol) != appcfg.ProtocolKiroEventStream {
				return false
			}
			if authHdr != "" && !strings.EqualFold(authHdr, "Authorization") {
				return false
			}
		default:
			return false
		}
		if !loopback && hostProv != prov {
			return false
		}
		return true
	}

	// 兼容未显式填写 Provider 的历史凭据，仍校验端点、协议与 Agent 之间无明显冲突
	if !loopback && hostProv != "" && protoProv != "" && hostProv != protoProv {
		return false
	}
	if agentBase == "kiro" && cred.Protocol != "" && canonicalProtocol(cred.Protocol) != appcfg.ProtocolKiroEventStream {
		return false
	}
	return true
}

func resolveTargetOAuthPoolProvider(sourceProto appcfg.Protocol, reqModel string) string {
	if modelProv := inferProviderFromModel(reqModel); modelProv != "" {
		return modelProv
	}
	return providerForProtocol(sourceProto)
}

// selectOAuthPoolCandidates 返回当前可参与调度的健康 OAuth 账号列表（按轮询游标平滑轮转）
func (s *Server) selectOAuthPoolCandidates(cfg appcfg.GatewayConfig, agentID string) []OAuthPoolCredential {
	return s.selectOAuthPoolCandidatesForRequest(cfg, agentID, "", "")
}

// selectOAuthPoolCandidatesForRequest 结合入站协议与请求模型返回协议/厂商严格隔离的健康 OAuth 账号列表
func (s *Server) selectOAuthPoolCandidatesForRequest(
	cfg appcfg.GatewayConfig,
	agentID string,
	sourceProto appcfg.Protocol,
	reqModel string,
) []OAuthPoolCredential {
	if !isOAuthPoolActiveForAgent(cfg, agentID) {
		return nil
	}
	s.mu.RLock()
	pool := s.oauthPool
	s.mu.RUnlock()
	if pool == nil {
		return nil
	}

	pool.mu.Lock()
	provider := pool.provider
	pool.mu.Unlock()
	if provider == nil {
		return nil
	}

	rawCreds := provider(agentID)
	if len(rawCreds) == 0 {
		if base := baseAgentID(agentID); base != "" && !strings.EqualFold(base, agentID) {
			rawCreds = provider(base)
		}
	}
	if len(rawCreds) == 0 {
		return nil
	}

	pool.mu.Lock()
	defer pool.mu.Unlock()
	now := pool.nowFunc()
	healthy := make([]OAuthPoolCredential, 0, len(rawCreds))
	seen := make(map[string]struct{}, len(rawCreds))
	provSet := make(map[string]struct{}, 4)
	for _, cred := range rawCreds {
		cred.AccountID = strings.TrimSpace(cred.AccountID)
		cred.Token = strings.TrimSpace(cred.Token)
		cred.BaseURL = strings.TrimSpace(cred.BaseURL)
		cred.AuthHeader = strings.TrimSpace(cred.AuthHeader)
		cred.Provider = normalizeOAuthPoolProvider(cred.Provider)
		if !isValidOAuthPoolCredential(cred) {
			continue
		}
		if _, dup := seen[cred.AccountID]; dup {
			continue
		}
		seen[cred.AccountID] = struct{}{}
		if st := pool.states[cred.AccountID]; st != nil && now.Before(st.cooldownUntil) {
			continue
		}
		if p := effectiveCredentialProvider(cred); p != "" {
			provSet[p] = struct{}{}
		}
		healthy = append(healthy, cred)
	}
	if len(healthy) == 0 {
		return nil
	}

	baseAgent := normalizeOAuthPoolAgentID(baseAgentID(agentID))
	rrKey := baseAgent
	hasReqHint := sourceProto != "" || strings.TrimSpace(reqModel) != ""
	if (baseAgent == "opencode" || len(provSet) > 1) && hasReqHint {
		wantProv := resolveTargetOAuthPoolProvider(sourceProto, reqModel)
		if wantProv == "" {
			return nil
		}
		filtered := make([]OAuthPoolCredential, 0, len(healthy))
		for _, cred := range healthy {
			if effectiveCredentialProvider(cred) == wantProv {
				filtered = append(filtered, cred)
			}
		}
		if len(filtered) == 0 {
			return nil
		}
		healthy = filtered
		rrKey = baseAgent + ":" + wantProv
	}

	if len(healthy) <= 1 {
		return healthy
	}

	start := pool.rrCursor[rrKey] % len(healthy)
	pool.rrCursor[rrKey] = (start + 1) % len(healthy)

	rotated := make([]OAuthPoolCredential, 0, len(healthy))
	rotated = append(rotated, healthy[start:]...)
	rotated = append(rotated, healthy[:start]...)
	return rotated
}

// recordOAuthPoolFailure 为遇限流/鉴权异常的 OAuth 池账号设置冷却窗口
func (s *Server) recordOAuthPoolFailure(cfg appcfg.GatewayConfig, accountID string, retryAfter time.Duration, errMsg string) {
	id := strings.TrimSpace(accountID)
	if s == nil || id == "" {
		return
	}
	s.mu.RLock()
	pool := s.oauthPool
	s.mu.RUnlock()
	if pool == nil {
		return
	}

	cooldown := retryAfter
	if cooldown <= 0 {
		if cfg.BreakerCooldownSec > 0 {
			cooldown = time.Duration(cfg.BreakerCooldownSec) * time.Second
		} else {
			cooldown = defaultOAuthPoolCooldown
		}
	}
	if cooldown > maxRetryAfterCooldown {
		cooldown = maxRetryAfterCooldown
	}

	pool.mu.Lock()
	defer pool.mu.Unlock()
	st, ok := pool.states[id]
	if !ok {
		st = &oauthPoolAccountState{}
		pool.states[id] = st
	}
	st.consecutiveFailures++
	st.lastError = errMsg
	until := pool.nowFunc().Add(cooldown)
	if until.After(st.cooldownUntil) {
		st.cooldownUntil = until
	}
}

// recordOAuthPoolSuccess 在 OAuth 池账号成功响应后重置其冷却与错误计数
func (s *Server) recordOAuthPoolSuccess(accountID string) {
	id := strings.TrimSpace(accountID)
	if s == nil || id == "" {
		return
	}
	s.mu.RLock()
	pool := s.oauthPool
	s.mu.RUnlock()
	if pool == nil {
		return
	}

	pool.mu.Lock()
	defer pool.mu.Unlock()
	if st, ok := pool.states[id]; ok {
		st.consecutiveFailures = 0
		st.cooldownUntil = time.Time{}
		st.lastError = ""
	}
}

// oauthCredentialToUpstream 将单条 OAuthPoolCredential 适配为网关内部上游结构
func oauthCredentialToUpstream(cred OAuthPoolCredential, fallbackProto appcfg.Protocol) appcfg.GatewayUpstream {
	proto := cred.Protocol
	if proto == "" {
		proto = fallbackProto
	}
	label := strings.TrimSpace(cred.Label)
	if label == "" {
		label = cred.AccountID
	}
	headers := make(map[string]string, 2+len(cred.ExtraHeaders))
	for k, v := range cred.ExtraHeaders {
		if tk := strings.TrimSpace(k); tk != "" && strings.TrimSpace(v) != "" {
			headers[tk] = strings.TrimSpace(v)
		}
	}
	authHeader := strings.TrimSpace(cred.AuthHeader)
	tok := strings.TrimSpace(cred.Token)
	apiKey := tok

	switch {
	case strings.EqualFold(authHeader, "Authorization"):
		val := tok
		if !strings.HasPrefix(strings.ToLower(val), "bearer ") && !strings.HasPrefix(strings.ToLower(val), "basic ") {
			val = "Bearer " + tok
		}
		headers["Authorization"] = val
		apiKey = ""
	case authHeader != "":
		headers[authHeader] = tok
		if !strings.EqualFold(authHeader, "x-api-key") && !strings.EqualFold(authHeader, "x-goog-api-key") {
			apiKey = ""
		}
	default:
		// 默认 OAuth 访问令牌走 Authorization Bearer，避免与厂商 x-api-key 冲突
		val := tok
		if !strings.HasPrefix(strings.ToLower(val), "bearer ") {
			val = "Bearer " + tok
		}
		headers["Authorization"] = val
		apiKey = ""
	}

	return appcfg.GatewayUpstream{
		ID:           "oauth-pool:" + cred.AccountID,
		Name:         "OAuth Pool (" + label + ")",
		Protocol:     proto,
		BaseURL:      strings.TrimSpace(cred.BaseURL),
		APIKey:       apiKey,
		Enabled:      true,
		ExtraHeaders: headers,
	}
}
