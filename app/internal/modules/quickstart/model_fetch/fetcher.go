package modelfetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	registry "agent_deck/internal/drivers/agents"
)

const (
	defaultFetchTimeout = 15 * time.Second
	maxModelPages       = 20
	maxErrorBodyLen     = 320
)

// knownCompatSuffixes 按长度降序排列的 Anthropic/编程套餐兼容子路径，404 时剥离后重试 /v1/models
var knownCompatSuffixes = []string{
	"/api/codex/backend-api/codex",
	"/api/claudecode",
	"/api/anthropic",
	"/apps/anthropic",
	"/api/coding",
	"/claudecode",
	"/anthropic",
	"/step_plan",
	"/gemini_cli",
	"/coding",
	"/claude",
}

// nonChatPrimaryTypes 对齐 new-api 的非对话主接口类型，默认过滤以免小白在编码工具中误选生图/向量模型
var nonChatPrimaryTypes = map[string]bool{
	"image-generation": true,
	"openai-video":     true,
	"embeddings":       true,
	"jina-rerank":      true,
	"audio":            true,
	"tts":              true,
}

// FetchModels 向目标中转站或官方端点按当前 API Key 实时拉取可用模型列表（支持多协议、分页与兼容路径回退）
func FetchModels(ctx context.Context, req FetchRequest) (FetchResult, error) {
	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)
	if baseURL == "" && strings.TrimSpace(req.ModelsURLOverride) == "" {
		return FetchResult{}, errors.New("base URL is required to fetch models")
	}

	candidates, err := BuildModelsURLCandidates(baseURL, req.Protocol, req.ModelsURLOverride)
	if err != nil {
		return FetchResult{}, err
	}

	if req.ProbeCodex && req.Protocol == appcfg.ProtocolOpenAIResponses && baseURL != "" {
		version := strings.TrimPrefix(strings.TrimSpace(req.CodexVersion), "v")
		if version == "" {
			version = registry.CodexCatalogVersion
		}
		candidates = append([]string{registry.CodexCatalogProbeURL(strings.TrimRight(baseURL, "/")+"/models", version)}, candidates...)
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultFetchTimeout
	}
	client := safeAPIClient(req.Client, timeout)

	authStyles := authStylesForProtocol(req.Protocol, apiKey)
	deadHosts := make(map[string]bool, 2)
	var lastErr error

	for _, candidateURL := range candidates {
		if ctx.Err() != nil {
			if lastErr == nil {
				lastErr = ctx.Err()
			}
			break
		}
		hostKey := candidateHostKey(candidateURL)
		if hostKey != "" && deadHosts[hostKey] {
			continue
		}
		for _, authStyle := range authStyles {
			start := time.Now()
			res, status, deadHost, ferr := fetchModelsFromURL(ctx, client, candidateURL, req.Protocol, apiKey, authStyle, req.CustomHeaders, req.IncludeNonChat)
			if ferr == nil {
				res.UsedURL = candidateURL
				res.BaseURL = baseURL
				res.LatencyMs = int(time.Since(start).Milliseconds())
				return res, nil
			}
			if errors.Is(ferr, registry.ErrModelsResponseTooLarge) {
				return FetchResult{}, ferr
			}
			lastErr = ferr
			if deadHost {
				if hostKey != "" {
					deadHosts[hostKey] = true
				}
				break
			}
			// 仅当 401/403 且当前协议允许切换鉴权头（如 Anthropic Bearer <-> x-api-key）时继续试下一种 authStyle
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				continue
			}
			// 404/405 换下一个候选 URL，不必换鉴权头重打同一路径
			if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
				break
			}
			// 网络错误或其他 4xx/5xx 直接终止当前 URL
			break
		}
	}

	if lastErr == nil {
		lastErr = errors.New("failed to fetch models from all candidate endpoints")
	}
	return FetchResult{}, lastErr
}

func candidateHostKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Host)
}

// isTransportDeadHostError reports whether err represents a host-level unreachability
// failure (DNS lookup, TCP dial failure / connection refused / unreachable route, or TLS
// handshake/certificate failure) indicating the host itself cannot be reached.
// Per-endpoint HTTP response/header timeouts (Client.Timeout, context.DeadlineExceeded,
// read timeouts after TCP connect) MUST return false so healthy sibling endpoints on the
// same host can still be attempted.
func isTransportDeadHostError(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if opErr.Op == "dial" {
			return true
		}
		if opErr.Err != nil {
			lowOp := strings.ToLower(opErr.Err.Error())
			if strings.Contains(lowOp, "connection refused") ||
				strings.Contains(lowOp, "actively refused") ||
				strings.Contains(lowOp, "no route to host") ||
				strings.Contains(lowOp, "network is unreachable") ||
				strings.Contains(lowOp, "host is unreachable") ||
				strings.Contains(lowOp, "no such host") {
				return true
			}
		}
	}
	var tlsRecErr tls.RecordHeaderError
	if errors.As(err, &tlsRecErr) {
		return true
	}
	var unknownAuthErr x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthErr) {
		return true
	}
	var hostErr x509.HostnameError
	if errors.As(err, &hostErr) {
		return true
	}
	var certInvalidErr x509.CertificateInvalidError
	if errors.As(err, &certInvalidErr) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "no such host") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "actively refused") ||
		strings.Contains(low, "no route to host") ||
		strings.Contains(low, "network is unreachable") ||
		strings.Contains(low, "host is unreachable") ||
		strings.Contains(low, "dial tcp") ||
		strings.Contains(low, "tls:") ||
		strings.Contains(low, "x509:")
}

// BuildModelsURLCandidates 根据 BaseURL 与协议生成去重后的候选模型发现端点列表
func BuildModelsURLCandidates(baseURL string, proto appcfg.Protocol, override string) ([]string, error) {
	if ov := strings.TrimSpace(override); ov != "" {
		u, err := parseCleanHTTPURL(ov)
		if err != nil {
			return nil, err
		}
		return []string{u.String()}, nil
	}
	u, err := parseCleanHTTPURL(baseURL)
	if err != nil {
		return nil, err
	}

	cleanPath := strings.TrimRight(u.Path, "/")
	seen := map[string]bool{}
	var out []string
	addURL := func(path string, query string) {
		clone := *u
		clone.Path = path
		clone.RawQuery = query
		clone.Fragment = ""
		s := clone.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	if proto == appcfg.ProtocolGemini {
		basePath := cleanPath
		for _, suf := range []string{"/v1beta/openai", "/v1beta", "/v1alpha", "/v1"} {
			if strings.HasSuffix(strings.ToLower(basePath), suf) {
				basePath = basePath[:len(basePath)-len(suf)]
				break
			}
		}
		addURL(basePath+"/v1beta/models", "pageSize=1000")
		addURL(basePath+"/v1/models", "")
		return out, nil
	}

	// OpenAI / Responses / Anthropic / Grok
	lowPath := strings.ToLower(cleanPath)
	if strings.HasSuffix(lowPath, "/models") || strings.HasSuffix(lowPath, "/api/tags") {
		addURL(cleanPath, "")
		return out, nil
	}
	hasVersion := strings.HasSuffix(lowPath, "/v1") ||
		strings.HasSuffix(lowPath, "/v2") ||
		strings.HasSuffix(lowPath, "/v3") ||
		strings.HasSuffix(lowPath, "/v4") ||
		strings.HasSuffix(lowPath, "/v1beta/openai") ||
		strings.HasSuffix(lowPath, "/backend-api/codex") ||
		strings.HasSuffix(lowPath, "/openai")
	if hasVersion {
		addURL(cleanPath+"/models", "")
	} else {
		addURL(cleanPath+"/v1/models", "")
		addURL(cleanPath+"/models", "")
	}

	// 兼容子路径剥离兜底（例如 https://api.deepseek.com/anthropic -> https://api.deepseek.com/v1/models）
	for _, suf := range knownCompatSuffixes {
		if strings.HasSuffix(lowPath, suf) {
			stripped := strings.TrimRight(cleanPath[:len(cleanPath)-len(suf)], "/")
			addURL(stripped+"/v1/models", "")
			addURL(stripped+"/models", "")
			break
		}
	}

	// 本机环回端点支持免 Key 回退至 Ollama /api/tags 拉取本地模型列表
	if isLocalLoopbackURL(baseURL) {
		if strings.HasSuffix(lowPath, "/v1") {
			stripped := strings.TrimRight(cleanPath[:len(cleanPath)-3], "/")
			addURL(stripped+"/api/tags", "")
		}
		addURL(cleanPath+"/api/tags", "")
		if cleanPath != "" {
			addURL("/api/tags", "")
		}
	}
	return out, nil
}

type authHeaderStyle int

const (
	authNone authHeaderStyle = iota
	authBearer
	authAnthropicKey
	authGoogleKey
)

func authStylesForProtocol(proto appcfg.Protocol, apiKey string) []authHeaderStyle {
	if apiKey == "" {
		return []authHeaderStyle{authNone}
	}
	switch proto {
	case appcfg.ProtocolGemini:
		return []authHeaderStyle{authGoogleKey, authBearer}
	case appcfg.ProtocolAnthropicMessages:
		return []authHeaderStyle{authBearer, authAnthropicKey}
	default:
		return []authHeaderStyle{authBearer}
	}
}

func fetchModelsFromURL(
	ctx context.Context,
	client *http.Client,
	firstURL string,
	proto appcfg.Protocol,
	apiKey string,
	authStyle authHeaderStyle,
	customHeaders map[string]string,
	includeNonChat bool,
) (FetchResult, int, bool, error) {
	byID := map[string]ModelInfo{}
	seenCursors := map[string]bool{}
	nextCursor := ""
	filteredNonChat := 0
	protocolScoped := false

	for page := 0; page < maxModelPages; page++ {
		pageURL, err := appendCursorParam(firstURL, proto, nextCursor)
		if err != nil {
			return FetchResult{}, 0, false, err
		}
		var tcpConnected atomic.Bool
		traceCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			ConnectDone: func(_, _ string, cerr error) {
				if cerr == nil {
					tcpConnected.Store(true)
				}
			},
			GotConn: func(_ httptrace.GotConnInfo) {
				tcpConnected.Store(true)
			},
		})
		req, err := http.NewRequestWithContext(traceCtx, http.MethodGet, pageURL, nil)
		if err != nil {
			return FetchResult{}, 0, false, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "AgentDeck-ModelFetch/1.0")
		codexProbe := proto == appcfg.ProtocolOpenAIResponses && req.URL.Query().Get("client_version") != ""
		if codexProbe {
			req.Header.Set("User-Agent", "codex_cli_rs/"+req.URL.Query().Get("client_version"))
		}
		if proto == appcfg.ProtocolAnthropicMessages {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		switch authStyle {
		case authBearer:
			req.Header.Set("Authorization", "Bearer "+apiKey)
		case authAnthropicKey:
			req.Header.Set("x-api-key", apiKey)
		case authGoogleKey:
			req.Header.Set("x-goog-api-key", apiKey)
		}
		for k, v := range customHeaders {
			if tk := strings.TrimSpace(k); tk != "" {
				req.Header.Set(tk, v)
			}
		}

		resp, err := client.Do(req)
		if err != nil {
			deadHost := !tcpConnected.Load() && isTransportDeadHostError(err)
			return FetchResult{}, 0, deadHost, fmt.Errorf("request failed: %s", redactSecret(err.Error(), apiKey))
		}
		body, rerr := registry.ReadModelsResponse(resp.Body)
		_ = resp.Body.Close()
		if rerr != nil {
			return FetchResult{}, resp.StatusCode, false, rerr
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := truncateSnippet(redactSecret(string(body), apiKey), maxErrorBodyLen)
			return FetchResult{}, resp.StatusCode, false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, snippet)
		}

		if codexProbe {
			if models, ok := registry.ParseCodexCatalog(body); ok {
				result := FetchResult{ProtocolScoped: true}
				if len(models) == 0 {
					return result, resp.StatusCode, false, errors.New("empty Codex catalog")
				}
				u := *req.URL
				q := u.Query()
				q.Del("client_version")
				u.RawQuery = q.Encode()
				result.CodexCatalogURL = u.String()
				for _, model := range models {
					result.Models = append(result.Models, ModelInfo{
						ID:                     model.Slug,
						DisplayName:            *model.Name,
						ContextWindow:          int(model.ContextWindow),
						MaxContextWindow:       int(model.MaxContextWindow),
						EffectiveWindowPercent: int(model.EffectivePercent()),
						AutoCompactTokenLimit:  model.AutoCompactTokenLimit,
					})
				}
				return result, resp.StatusCode, false, nil
			}
		}
		parsed, perr := parseModelsPage(body, proto, includeNonChat)
		if perr != nil {
			return FetchResult{}, resp.StatusCode, false, perr
		}
		filteredNonChat += parsed.filteredNonChat
		if parsed.scoped {
			protocolScoped = true
		}
		for _, m := range parsed.models {
			if prev, exists := byID[m.ID]; exists {
				if prev.ContextWindow == 0 && m.ContextWindow > 0 {
					prev.ContextWindow = m.ContextWindow
				}
				if prev.MaxOutputTokens == 0 && m.MaxOutputTokens > 0 {
					prev.MaxOutputTokens = m.MaxOutputTokens
				}
				if prev.OwnedBy == "" && m.OwnedBy != "" {
					prev.OwnedBy = m.OwnedBy
				}
				byID[m.ID] = prev
			} else {
				byID[m.ID] = m
			}
		}

		if parsed.nextCursor == "" || seenCursors[parsed.nextCursor] {
			break
		}
		seenCursors[parsed.nextCursor] = true
		nextCursor = parsed.nextCursor
	}

	models := make([]ModelInfo, 0, len(byID))
	for _, m := range byID {
		models = append(models, m)
	}
	sort.Slice(models, func(i, j int) bool {
		return strings.ToLower(models[i].ID) < strings.ToLower(models[j].ID)
	})
	return FetchResult{
		Models:          models,
		FilteredNonChat: filteredNonChat,
		ProtocolScoped:  protocolScoped,
	}, http.StatusOK, false, nil
}

type parsedModelPage struct {
	models          []ModelInfo
	filteredNonChat int
	nextCursor      string
	scoped          bool
}

func parseModelsPage(raw []byte, proto appcfg.Protocol, includeNonChat bool) (parsedModelPage, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return parsedModelPage{}, fmt.Errorf("invalid models JSON response: %w", err)
	}
	if root == nil {
		return parsedModelPage{}, errors.New("empty models JSON response")
	}

	// 1. Gemini 原生响应格式：{ "models": [ { "name": "models/gemini-2.5-pro", "supportedGenerationMethods": [...] } ], "nextPageToken": "..." }
	if proto == appcfg.ProtocolGemini {
		if rows, ok := root["models"].([]any); ok {
			var out []ModelInfo
			for _, item := range rows {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				name, _ := obj["name"].(string)
				id := strings.TrimPrefix(strings.TrimSpace(name), "models/")
				if id == "" {
					id, _ = obj["id"].(string)
				}
				if id == "" {
					continue
				}
				if methods, ok := obj["supportedGenerationMethods"].([]any); ok && len(methods) > 0 {
					canGen := false
					for _, mv := range methods {
						if ms, ok := mv.(string); ok && (ms == "generateContent" || ms == "streamGenerateContent") {
							canGen = true
							break
						}
					}
					if !canGen {
						continue
					}
				}
				mi := ModelInfo{
					ID:              id,
					DisplayName:     asStr(obj["displayName"]),
					ContextWindow:   asInt(obj["inputTokenLimit"]),
					MaxOutputTokens: asInt(obj["outputTokenLimit"]),
				}
				out = append(out, mi)
			}
			return parsedModelPage{
				models:     out,
				nextCursor: asStr(root["nextPageToken"]),
				scoped:     true,
			}, nil
		}
	}

	// 2. 支持 llysc 扩展协议分类字段（modelsByType）优先限定公开模型 ID 集合
	// 若明确返回了对应协议键（哪怕是空数组 []），必须严格按空集合过滤，绝不回退泄露其他协议模型
	allowedIDs := map[string]bool{}
	hasScoped := false
	if mbt, ok := root["modelsByType"].(map[string]any); ok {
		typeKey := llyscProtocolTypeKey(proto)
		if rawBucket, exists := mbt[typeKey]; exists {
			if rows, ok := rawBucket.([]any); ok {
				hasScoped = true
				for _, row := range rows {
					if id := extractRowModelID(row); id != "" {
						allowedIDs[id] = true
					}
				}
			}
		}
	}

	// 3. 标准 OpenAI / Anthropic / New-API 的 data[] 数组，或 Codex catalog 的 models[] 数组
	var sourceRows []any
	if dataRows, ok := root["data"].([]any); ok {
		sourceRows = dataRows
	} else if modelRows, ok := root["models"].([]any); ok {
		sourceRows = modelRows
	} else {
		return parsedModelPage{}, errors.New("models response missing 'data' or 'models' array")
	}

	out := make([]ModelInfo, 0, len(sourceRows))
	filteredNonChat := 0
	for _, row := range sourceRows {
		id := extractRowModelID(row)
		if id == "" {
			continue
		}
		if hasScoped && !allowedIDs[id] {
			continue
		}
		mi := ModelInfo{ID: id}
		if obj, ok := row.(map[string]any); ok {
			mi.DisplayName = asStr(obj["display_name"])
			if mi.DisplayName == "" {
				mi.DisplayName = asStr(obj["displayName"])
			}
			mi.OwnedBy = asStr(obj["owned_by"])
			if mi.OwnedBy == "" {
				if details, ok := obj["details"].(map[string]any); ok {
					mi.OwnedBy = asStr(details["family"])
				}
				if mi.OwnedBy == "" && (asStr(obj["digest"]) != "" || asStr(obj["modified_at"]) != "") {
					mi.OwnedBy = "ollama"
				}
			}
			mi.ContextWindow = firstPositiveInt(
				asInt(obj["context_length"]),
				asInt(obj["context_window"]),
				asInt(obj["max_context_window"]),
				asInt(obj["input_token_limit"]),
			)
			mi.MaxOutputTokens = firstPositiveInt(
				asInt(obj["max_output_tokens"]),
				asInt(obj["max_tokens"]),
				asInt(obj["output_token_limit"]),
			)
			if types, ok := obj["supported_endpoint_types"].([]any); ok && len(types) > 0 {
				for _, tv := range types {
					if ts, ok := tv.(string); ok && ts != "" {
						mi.EndpointTypes = append(mi.EndpointTypes, ts)
					}
				}
				if len(mi.EndpointTypes) > 0 && nonChatPrimaryTypes[strings.ToLower(mi.EndpointTypes[0])] {
					mi.IsNonChat = true
				}
			}
		}
		if mi.IsNonChat && !includeNonChat {
			filteredNonChat++
			continue
		}
		out = append(out, mi)
	}

	nextCursor := ""
	if hasMore, ok := root["has_more"].(bool); ok && hasMore {
		nextCursor = asStr(root["last_id"])
	}
	return parsedModelPage{
		models:          out,
		filteredNonChat: filteredNonChat,
		nextCursor:      nextCursor,
		scoped:          hasScoped,
	}, nil
}

// RecommendModels 根据协议与当前拉取到的真实模型列表，智能挑选最合适的主模型与轻量快速模型
func RecommendModels(models []ModelInfo, proto appcfg.Protocol) (primary string, fast string) {
	if len(models) == 0 {
		return defaultFallbackModels(proto)
	}
	ids := make([]string, len(models))
	idSet := make(map[string]bool, len(models))
	for i, m := range models {
		ids[i] = m.ID
		idSet[strings.ToLower(m.ID)] = true
	}
	pickFirst := func(prefs []string) string {
		for _, want := range prefs {
			lw := strings.ToLower(want)
			if idSet[lw] {
				for _, orig := range ids {
					if strings.ToLower(orig) == lw {
						return orig
					}
				}
			}
		}
		for _, want := range prefs {
			lw := strings.ToLower(want)
			for _, orig := range ids {
				if strings.Contains(strings.ToLower(orig), lw) {
					return orig
				}
			}
		}
		return ""
	}

	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		primary = pickFirst([]string{
			"claude-sonnet-5-5", "claude-sonnet-5", "claude-sonnet-4-6", "claude-sonnet-4-5",
			"claude-opus-5-5", "claude-opus-4-6", "claude-opus-4-5", "claude-sonnet", "claude-",
		})
		fast = pickFirst([]string{
			"claude-haiku-5-5", "claude-haiku-4-5", "claude-haiku", "haiku",
		})
	case appcfg.ProtocolOpenAIResponses:
		primary = pickFirst([]string{
			"gpt-6-astra", "gpt-6.1-sol", "gpt-6-sol", "gpt-5.6-sol", "gpt-5.4", "gpt-5.3-codex", "gpt-5.2", "gpt-5", "codex",
		})
		fast = pickFirst([]string{
			"gpt-5.4-mini", "gpt-5-mini", "gpt-4.1-mini", "mini",
		})
	case appcfg.ProtocolGemini:
		primary = pickFirst([]string{
			"gemini-4-argon", "gemini-3.8-flash", "gemini-2.5-pro", "gemini-2.5-flash", "gemini-",
		})
		fast = pickFirst([]string{
			"gemini-3.8-flash", "gemini-2.5-flash", "flash",
		})
	case appcfg.ProtocolGrokResponses:
		primary = pickFirst([]string{
			"grok-4.7", "grok-4.6", "grok-4.5", "grok-4", "grok-",
		})
		fast = pickFirst([]string{
			"grok-4-fast", "grok-3-mini",
		})
	default:
		primary = pickFirst([]string{
			"claude-sonnet-4-5", "gpt-5.4", "deepseek-reasoner", "deepseek-chat", "qwen3-coder",
		})
		fast = pickFirst([]string{
			"gpt-5-mini", "claude-haiku-4-5", "deepseek-chat", "flash", "mini",
		})
	}
	if primary == "" {
		primary = ids[0]
	}
	if fast == "" {
		fast = primary
	}
	return primary, fast
}

func defaultFallbackModels(proto appcfg.Protocol) (string, string) {
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		return "claude-sonnet-4-5", "claude-haiku-4-5"
	case appcfg.ProtocolOpenAIResponses:
		return "gpt-5.4", "gpt-5-mini"
	case appcfg.ProtocolGemini:
		return "gemini-2.5-pro", "gemini-2.5-flash"
	case appcfg.ProtocolGrokResponses:
		return "grok-4.7", "grok-4-fast"
	default:
		return "gpt-5.4", "gpt-5-mini"
	}
}

func parseCleanHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid HTTP(S) URL: %q", raw)
	}
	return u, nil
}

// safeAPIClient 克隆或构建防跨域凭证泄露的 HTTP 客户端：禁止将携带 API Key 的请求重定向到不同域或降级协议
func safeAPIClient(base *http.Client, timeout time.Duration) *http.Client {
	c := &http.Client{Timeout: timeout}
	if base != nil {
		cp := *base
		if cp.Timeout <= 0 && timeout > 0 {
			cp.Timeout = timeout
		}
		c = &cp
	}
	prevCheck := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("stopped after 5 redirects")
		}
		if len(via) > 0 && via[0] != nil && via[0].URL != nil && req.URL != nil {
			orig := via[0].URL
			sameHost := strings.EqualFold(orig.Host, req.URL.Host)
			downgraded := strings.EqualFold(orig.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https")
			if !sameHost || downgraded {
				req.Header.Del("Authorization")
				req.Header.Del("x-api-key")
				req.Header.Del("x-goog-api-key")
				return fmt.Errorf("cross-origin redirect blocked: %s -> %s", orig.Host, req.URL.Host)
			}
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		return nil
	}
	return c
}

func appendCursorParam(rawURL string, proto appcfg.Protocol, cursor string) (string, error) {
	if cursor == "" {
		return rawURL, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if proto == appcfg.ProtocolGemini {
		q.Set("pageToken", cursor)
	} else {
		q.Set("after_id", cursor)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func llyscProtocolTypeKey(proto appcfg.Protocol) string {
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		return "claude_code"
	case appcfg.ProtocolOpenAIResponses:
		return "codex"
	case appcfg.ProtocolGemini:
		return "gemini"
	default:
		return "openai"
	}
}

func extractRowModelID(row any) string {
	if s, ok := row.(string); ok {
		return strings.TrimSpace(s)
	}
	obj, ok := row.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range []string{"id", "slug"} {
		if s := asStr(obj[key]); s != "" {
			return s
		}
	}
	if name := asStr(obj["name"]); strings.HasPrefix(name, "models/") {
		return strings.TrimPrefix(name, "models/")
	}
	if m := asStr(obj["model"]); m != "" {
		return m
	}
	if name := asStr(obj["name"]); name != "" {
		return name
	}
	return ""
}

func asStr(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

func firstPositiveInt(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func redactSecret(s, secret string) string {
	if secret != "" && len(secret) >= 4 {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
	}
	return s
}

func truncateSnippet(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
