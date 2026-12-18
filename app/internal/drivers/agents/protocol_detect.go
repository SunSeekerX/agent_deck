package registry

import (
	"net/url"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
)

// ResolveEffectiveProtocol 按 llysc canonical 协议词表与各官方 CLI 实际线格式，动态解析 Agent 当前真实生效的请求协议。
// 返回值：
//   - code: llysc canonical 协议码（如 claude_messages / openai_responses / openai_chat_completions / grok_responses / gemini_generate / kiro / cursor / windsurf / antigravity_ccpa / glm_messages / deepseek_messages ...）
//   - label: 面向界面的清晰协议展示名（如 Claude Messages / OpenAI Responses / Grok Responses / Amazon Kiro）
//   - wirePath: 实际请求路径或底层传输说明（如 /v1/messages、/v1/responses、/v1/chat/completions、/v1beta/models、AWS EventStream）
func ResolveEffectiveProtocol(agent DiscoveredAgent, auth EndpointAuthInfo) (code, label, wirePath string) {
	return resolveEffectiveProtocol(agent, auth, true)
}

// ResolveEffectiveProtocolNoIO 纯内存解析 Agent 协议（跳过 DetectFromConfig 磁盘读取），
// 专供 UI 渲染帧在缺少预计算字段时安全兜底，确保渲染主线程零磁盘 I/O。
func ResolveEffectiveProtocolNoIO(agent DiscoveredAgent, auth EndpointAuthInfo) (code, label, wirePath string) {
	return resolveEffectiveProtocol(agent, auth, false)
}

func resolveEffectiveProtocol(agent DiscoveredAgent, auth EndpointAuthInfo, allowDiskRead bool) (code, label, wirePath string) {
	// 1. 云厂商托管轨道优先（Bedrock / Vertex / Foundry）
	switch auth.Kind {
	case AuthKindCloudBedrock:
		return "bedrock", "AWS Bedrock", "InvokeModel / Converse"
	case AuthKindCloudVertex:
		return "vertex_ai", "Google Vertex AI", ":streamRawPredict / :generateContent"
	case AuthKindCloudFoundry:
		return "azure_foundry", "Azure Foundry", "/anthropic/v1/messages"
	}

	id := strings.ToLower(strings.TrimSpace(agent.Spec.ID))
	wire := strings.ToLower(strings.TrimSpace(agent.Visual.WireAPI))
	endpoint := strings.TrimSpace(auth.EffectiveEndpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(agent.Visual.BaseURL)
	}

	// 2. 通过驱动注册表解析原生协议与线格式规则（严格对齐 llysc enum_catalog.go 与逆向基准）
	if drv, ok := contract.DefaultRegistry.LookupProtocolProfile(id); ok {
		wp := drv.WireProtocol()
		switch {
		case wp.FixedNative:
			return wp.Code, wp.Label, wp.WirePath
		case wp.GatewayRelayFallback != "":
			if auth.Kind == AuthKindGateway || auth.Kind == AuthKindRelay {
				if wire == "anthropic" || wire == "messages" || wire == "claude_messages" {
					return "claude_messages", "Claude Messages", "/v1/messages"
				}
				if wire == "responses" || wire == "openai_responses" {
					return "openai_responses", "OpenAI Responses", "/v1/responses"
				}
				return "gemini_generate", "Gemini Generate", "/v1beta/models"
			}
			return wp.Code, wp.Label, wp.WirePath
		case wp.AllowChatFallback:
			if wire == "chat" || wire == "chat_completions" || wire == "openai_chat" || wire == "openai_chat_completions" {
				return refineVendorProtocol("openai_chat_completions", "OpenAI Chat", "/v1/chat/completions", endpoint)
			}
			if (wire == "messages" || wire == "anthropic" || wire == "anthropic_messages" || wire == "claude_messages") &&
				containsProtocol(drv.SupportedProtocols(), "anthropic_messages") {
				return refineVendorProtocol("claude_messages", "Claude Messages", "/v1/messages", endpoint)
			}
			if wp.AllowVendorRefine {
				return refineVendorProtocol(wp.Code, wp.Label, wp.WirePath, endpoint)
			}
			return wp.Code, wp.Label, wp.WirePath
		case wp.SupportsInteractions:
			if strings.Contains(strings.ToLower(endpoint), "/interactions") {
				return "gemini_interactions", "Gemini Interactions", "/v1beta/interactions"
			}
			return wp.Code, wp.Label, wp.WirePath
		case wp.DetectFromConfig:
			if allowDiskRead {
				if c, l, w, ok := detectOpenCodeWireProtocol(agent, endpoint); ok {
					return c, l, w
				}
			}
		case wp.Code != "":
			if wp.AllowVendorRefine {
				return refineVendorProtocol(wp.Code, wp.Label, wp.WirePath, endpoint)
			}
			return wp.Code, wp.Label, wp.WirePath
		}
	}

	// 3. 显式 wire_api 覆写（适用于支持多线格式的通用 Agent）
	switch wire {
	case "responses", "openai_responses":
		return refineVendorProtocol("openai_responses", "OpenAI Responses", "/v1/responses", endpoint)
	case "grok_responses":
		return "grok_responses", "Grok Responses", "/v1/responses"
	case "chat", "chat_completions", "openai_chat", "openai_chat_completions":
		return refineVendorProtocol("openai_chat_completions", "OpenAI Chat", "/v1/chat/completions", endpoint)
	case "messages", "anthropic", "anthropic_messages", "claude_messages":
		return refineVendorProtocol("claude_messages", "Claude Messages", "/v1/messages", endpoint)
	case "gemini", "gemini_generate":
		return "gemini_generate", "Gemini Generate", "/v1beta/models"
	case "gemini_interactions":
		return "gemini_interactions", "Gemini Interactions", "/v1beta/interactions"
	}

	// 4. 回退至 Agent 静态主协议并映射到 llysc canonical 词表 + 厂商细化
	switch agent.Spec.Protocol {
	case appcfg.ProtocolAnthropicMessages:
		return refineVendorProtocol("claude_messages", "Claude Messages", "/v1/messages", endpoint)
	case appcfg.ProtocolOpenAIResponses:
		return refineVendorProtocol("openai_responses", "OpenAI Responses", "/v1/responses", endpoint)
	case appcfg.ProtocolGrokResponses:
		return "grok_responses", "Grok Responses", "/v1/responses"
	case appcfg.ProtocolGemini:
		return "gemini_generate", "Gemini Generate", "/v1beta/models"
	default:
		return refineVendorProtocol("openai_chat_completions", "OpenAI Chat", "/v1/chat/completions", endpoint)
	}
}

// WireAPIOption 表示 Agent 基础连接表单中允许用户切换的官方协议选项。
type WireAPIOption struct {
	Value string
	Label string
}

// WireAPIOptionsForAgent 按各官方 CLI 真实支持的线协议返回可选 Wire API 列表。
// 返回 nil 表示该 Agent 为单一固定协议（如 Codex / Claude Code / Gemini CLI / Kiro / Cursor），界面应隐藏 Wire API 选择区。
func WireAPIOptionsForAgent(agentID string) []WireAPIOption {
	canonical := strings.ToLower(strings.TrimSpace(contract.DefaultRegistry.ResolveID(agentID)))
	switch canonical {
	case "grokbuild":
		return []WireAPIOption{
			{Value: "responses", Label: "responses"},
			{Value: "chat_completions", Label: "chat_completions"},
			{Value: "messages", Label: "messages"},
		}
	case "antigravity", "antigravity_cli":
		return []WireAPIOption{
			{Value: "gemini", Label: "gemini"},
			{Value: "anthropic", Label: "anthropic"},
			{Value: "responses", Label: "responses"},
		}
	case "cursor", "cursor_cli":
		return nil
	}
	drv, ok := contract.DefaultRegistry.LookupProtocolProfile(canonical)
	if !ok {
		return nil
	}
	wp := drv.WireProtocol()
	protos := drv.SupportedProtocols()
	if len(protos) <= 1 || wp.FixedNative || wp.DetectFromConfig {
		return nil
	}
	seen := map[string]bool{}
	var opts []WireAPIOption
	add := func(val string) {
		if val == "" || seen[val] {
			return
		}
		seen[val] = true
		opts = append(opts, WireAPIOption{Value: val, Label: val})
	}
	for _, proto := range protos {
		switch strings.ToLower(strings.TrimSpace(proto)) {
		case "openai_responses", "grok_responses":
			add("responses")
		case "openai_chat":
			add("chat")
		case "anthropic_messages":
			add("anthropic")
		case "gemini":
			add("gemini")
		}
	}
	if len(opts) <= 1 {
		return nil
	}
	return opts
}

func containsProtocol(protos []string, target string) bool {
	for _, p := range protos {
		if strings.EqualFold(strings.TrimSpace(p), target) {
			return true
		}
	}
	return false
}

// detectOpenCodeWireProtocol 从 opencode.jsonc 的 model / provider.@ai-sdk npm 包解析真实线协议
func detectOpenCodeWireProtocol(agent DiscoveredAgent, endpoint string) (code, label, wirePath string, ok bool) {
	cfgPath := resolveRolePath(agent, "config")
	if cfgPath == "" {
		return "", "", "", false
	}
	raw, err := readCachedFile(cfgPath)
	if err != nil {
		return "", "", "", false
	}
	obj, err := formats.ParseJSONObject(string(raw))
	if err != nil {
		return "", "", "", false
	}
	model := strings.ToLower(strings.TrimSpace(stringField(obj, "model")))
	provKey := ""
	if p, _, hasSlash := strings.Cut(model, "/"); hasSlash {
		provKey = strings.TrimSpace(p)
	}
	if providers := mapField(obj, "provider"); providers != nil && provKey != "" {
		if entry := mapField(providers, provKey); entry != nil {
			npmPkg := strings.ToLower(strings.TrimSpace(stringField(entry, "npm")))
			switch {
			case strings.Contains(npmPkg, "anthropic"):
				c, l, w := refineVendorProtocol("claude_messages", "Claude Messages", "/v1/messages", endpoint)
				return c, l, w, true
			case strings.Contains(npmPkg, "google"):
				return "gemini_generate", "Gemini Generate", "/v1beta/models", true
			case strings.Contains(npmPkg, "openai-compatible"):
				c, l, w := refineVendorProtocol("openai_chat_completions", "OpenAI Chat", "/v1/chat/completions", endpoint)
				return c, l, w, true
			case strings.Contains(npmPkg, "openai"):
				c, l, w := refineVendorProtocol("openai_responses", "OpenAI Responses", "/v1/responses", endpoint)
				return c, l, w, true
			case strings.Contains(npmPkg, "xai"):
				return "grok_responses", "Grok Responses", "/v1/responses", true
			}
		}
	}
	switch provKey {
	case "anthropic":
		c, l, w := refineVendorProtocol("claude_messages", "Claude Messages", "/v1/messages", endpoint)
		return c, l, w, true
	case "google", "gemini":
		return "gemini_generate", "Gemini Generate", "/v1beta/models", true
	case "openai":
		c, l, w := refineVendorProtocol("openai_responses", "OpenAI Responses", "/v1/responses", endpoint)
		return c, l, w, true
	case "xai":
		return "grok_responses", "Grok Responses", "/v1/responses", true
	}
	return "", "", "", false
}

// refineVendorProtocol 对齐 llysc vendor_protocol.go：当直连特定国产/厂商官方兼容端点时标注精确厂商协议（如 GLM Messages / DeepSeek Chat / Kimi Messages）
func refineVendorProtocol(wireCode, wireLabel, wirePath, endpoint string) (string, string, string) {
	host := ""
	if u, err := url.Parse(strings.TrimSpace(endpoint)); err == nil && u.Host != "" {
		host = strings.ToLower(u.Hostname())
	}
	if host == "" {
		return wireCode, wireLabel, wirePath
	}

	switch {
	case strings.Contains(host, "bigmodel.cn") || host == "api.z.ai" || strings.HasSuffix(host, ".z.ai"):
		if wireCode == "claude_messages" {
			return "glm_messages", "GLM Messages", wirePath
		}
		if wireCode == "openai_chat_completions" {
			return "glm_chat", "GLM Chat", wirePath
		}
	case strings.Contains(host, "deepseek.com"):
		switch wireCode {
		case "claude_messages":
			return "deepseek_messages", "DeepSeek Messages", wirePath
		case "openai_responses":
			return "deepseek_responses", "DeepSeek Responses", wirePath
		default:
			return "deepseek_chat", "DeepSeek Chat", wirePath
		}
	case strings.Contains(host, "moonshot.cn") || strings.Contains(host, "moonshot.ai") || strings.Contains(host, "kimi.com"):
		switch wireCode {
		case "claude_messages":
			return "kimi_messages", "Kimi Messages", wirePath
		case "openai_responses":
			return "kimi_responses", "Kimi Responses", wirePath
		default:
			return "kimi_chat", "Kimi Chat", wirePath
		}
	case strings.Contains(host, "minimaxi.com") || strings.Contains(host, "minimax.io"):
		if wireCode == "claude_messages" {
			return "minimax_messages", "MiniMax Messages", wirePath
		}
		if wireCode == "openai_chat_completions" {
			return "minimax_chat", "MiniMax Chat", wirePath
		}
	case strings.Contains(host, "dashscope.aliyuncs.com") || strings.Contains(host, "dashscope-intl.aliyuncs.com"):
		if wireCode == "openai_responses" {
			return "qwen_responses", "Qwen Responses", wirePath
		}
		if wireCode == "openai_chat_completions" {
			return "qwen_chat", "Qwen Chat", wirePath
		}
	case strings.Contains(host, "mistral.ai"):
		if wireCode == "openai_chat_completions" {
			return "mistral_chat", "Mistral Chat", wirePath
		}
	}
	return wireCode, wireLabel, wirePath
}
