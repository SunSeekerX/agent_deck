package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

// LocalEngineSpec 描述内置本地推理引擎的默认连接与运行规格。
type LocalEngineSpec struct {
	ID                    string
	NameKey               string
	DescKey               string
	Vendor                string
	DefaultPort           int
	DefaultModel          string
	DefaultToken          string
	DefaultContextWindow  int
	DefaultMaxOutput      int
	AnthropicBaseURL      string
	OpenAIBaseURL         string
	DefaultWireAPI        string
	SupportsAnthropic     bool
	SupportsResponses     bool
	SupportsChat          bool
	SingleSlotRecommended bool
	Tags                  []string
}

// LocalTemplateParams 表示用户在本地模型模板库中可自由修改的参数集合。
type LocalTemplateParams struct {
	EngineID        string
	AgentID         string
	ProviderID      string
	BaseURL         string
	Model           string
	APIKey          string
	ContextWindow   int
	MaxOutputTokens int
	ReasoningEffort string
	SingleSlotSafe  bool
}

// LocalClientTemplate 表示面向目标 Agent 的可复制/可克隆客户端接入模板。
type LocalClientTemplate struct {
	EngineID        string
	AgentID         string
	TitleKey        string
	FilePathHint    string
	Format          formats.Format
	Snippet         string
	TipKeys         []string
	CanCloneProfile bool
}

// LocalServerTemplate 表示对应本地推理引擎的服务端参考配置与启动命令模板（供复制修改）。
type LocalServerTemplate struct {
	EngineID         string
	ConfigFileHint   string
	ConfigFormat     formats.Format
	ConfigSnippet    string
	LaunchTitleKey   string
	LaunchFormat     string
	LaunchCommand    string
	HighlightTipKeys []string
}

var builtinLocalEngines = []LocalEngineSpec{
	{
		ID:                    "strata",
		NameKey:               "t_local_tpl_engine_strata_name",
		DescKey:               "t_local_tpl_engine_strata_desc",
		Vendor:                "Strata",
		DefaultPort:           8080,
		DefaultModel:          "qwen4-35b-a3b-dealignai",
		DefaultToken:          "strata-local",
		DefaultContextWindow:  262144,
		DefaultMaxOutput:      32768,
		AnthropicBaseURL:      "http://127.0.0.1:8080",
		OpenAIBaseURL:         "http://127.0.0.1:8080/v1",
		DefaultWireAPI:        "responses",
		SupportsAnthropic:     true,
		SupportsResponses:     true,
		SupportsChat:          true,
		SingleSlotRecommended: true,
		Tags:                  []string{"strata", "qwen4", "mtp", "vision"},
	},
	{
		ID:                    "llamacpp",
		NameKey:               "t_local_tpl_engine_llamacpp_name",
		DescKey:               "t_local_tpl_engine_llamacpp_desc",
		Vendor:                "llama.cpp",
		DefaultPort:           8080,
		DefaultModel:          "local-gguf-model",
		DefaultToken:          "sk-local",
		DefaultContextWindow:  65536,
		DefaultMaxOutput:      16384,
		AnthropicBaseURL:      "http://127.0.0.1:8080",
		OpenAIBaseURL:         "http://127.0.0.1:8080/v1",
		DefaultWireAPI:        "responses",
		SupportsAnthropic:     true,
		SupportsResponses:     true,
		SupportsChat:          true,
		SingleSlotRecommended: true,
		Tags:                  []string{"gguf", "ik_llama", "cuda"},
	},
	{
		ID:                    "ollama",
		NameKey:               "t_local_tpl_engine_ollama_name",
		DescKey:               "t_local_tpl_engine_ollama_desc",
		Vendor:                "Ollama",
		DefaultPort:           11434,
		DefaultModel:          "qwen3-coder:30b",
		DefaultToken:          "ollama",
		DefaultContextWindow:  65536,
		DefaultMaxOutput:      16384,
		AnthropicBaseURL:      "http://127.0.0.1:11434",
		OpenAIBaseURL:         "http://127.0.0.1:11434/v1",
		DefaultWireAPI:        "responses",
		SupportsAnthropic:     true,
		SupportsResponses:     true,
		SupportsChat:          true,
		SingleSlotRecommended: true,
		Tags:                  []string{"ollama", "local"},
	},
	{
		ID:                    "lmstudio",
		NameKey:               "t_local_tpl_engine_lmstudio_name",
		DescKey:               "t_local_tpl_engine_lmstudio_desc",
		Vendor:                "LM Studio",
		DefaultPort:           1234,
		DefaultModel:          "local-model",
		DefaultToken:          "lm-studio",
		DefaultContextWindow:  32768,
		DefaultMaxOutput:      8192,
		AnthropicBaseURL:      "http://127.0.0.1:1234",
		OpenAIBaseURL:         "http://127.0.0.1:1234/v1",
		DefaultWireAPI:        "responses",
		SupportsAnthropic:     true,
		SupportsResponses:     true,
		SupportsChat:          true,
		SingleSlotRecommended: true,
		Tags:                  []string{"lmstudio", "gui"},
	},
	{
		ID:                    "vllm",
		NameKey:               "t_local_tpl_engine_vllm_name",
		DescKey:               "t_local_tpl_engine_vllm_desc",
		Vendor:                "vLLM",
		DefaultPort:           8000,
		DefaultModel:          "Qwen/Qwen3-Coder-30B-A3B-Instruct",
		DefaultToken:          "EMPTY",
		DefaultContextWindow:  131072,
		DefaultMaxOutput:      16384,
		AnthropicBaseURL:      "http://127.0.0.1:8000",
		OpenAIBaseURL:         "http://127.0.0.1:8000/v1",
		DefaultWireAPI:        "responses",
		SupportsAnthropic:     true,
		SupportsResponses:     true,
		SupportsChat:          true,
		SingleSlotRecommended: false,
		Tags:                  []string{"vllm", "server", "multi-slot"},
	},
	{
		ID:                    "sglang",
		NameKey:               "t_local_tpl_engine_sglang_name",
		DescKey:               "t_local_tpl_engine_sglang_desc",
		Vendor:                "SGLang",
		DefaultPort:           30000,
		DefaultModel:          "Qwen/Qwen3-Coder-30B-A3B-Instruct",
		DefaultToken:          "EMPTY",
		DefaultContextWindow:  131072,
		DefaultMaxOutput:      16384,
		AnthropicBaseURL:      "http://127.0.0.1:30000",
		OpenAIBaseURL:         "http://127.0.0.1:30000/v1",
		DefaultWireAPI:        "responses",
		SupportsAnthropic:     true,
		SupportsResponses:     true,
		SupportsChat:          true,
		SingleSlotRecommended: false,
		Tags:                  []string{"sglang", "server", "radix"},
	},
}

// LocalEngineSpecs 返回全部内置本地推理引擎规格的只读深拷贝列表。
func LocalEngineSpecs() []LocalEngineSpec {
	out := make([]LocalEngineSpec, len(builtinLocalEngines))
	for i, e := range builtinLocalEngines {
		cp := e
		if len(e.Tags) > 0 {
			cp.Tags = append([]string(nil), e.Tags...)
		}
		out[i] = cp
	}
	return out
}

// FindLocalEngineSpec 按引擎 ID 查找内置本地引擎规格。
func FindLocalEngineSpec(id string) (LocalEngineSpec, bool) {
	key := strings.ToLower(strings.TrimSpace(id))
	for _, e := range builtinLocalEngines {
		if e.ID == key {
			cp := e
			if len(e.Tags) > 0 {
				cp.Tags = append([]string(nil), e.Tags...)
			}
			return cp, true
		}
	}
	return LocalEngineSpec{}, false
}

// LocalClientTargetSpecs 返回内置本地模板支持的客户端目标标识顺序。
func LocalClientTargetIDs() []string {
	return []string{"claude", "codex", "opencode", "cline", "openai_generic"}
}

// LocalClientTargetCanClone 返回指定客户端目标是否具备与预览一致的文件级配置方案克隆能力。
func LocalClientTargetCanClone(agentID string) bool {
	switch normalizeLocalTargetAgent(agentID) {
	case "claude", "codex", "opencode":
		return true
	default:
		return false
	}
}

func normalizeLocalTargetAgent(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude":
		return "claude"
	case "codex", "codex_desktop":
		return "codex"
	case "opencode":
		return "opencode"
	case "cline", "roo", "roocode", "roo_code":
		return "cline"
	case "", "openai_generic", "generic":
		return "openai_generic"
	default:
		return strings.ToLower(strings.TrimSpace(agentID))
	}
}

func localCompactThreshold(contextWindow, maxOutput int) int {
	if contextWindow <= 4096 {
		return 2048
	}
	inputLimit := contextWindow - maxOutput
	if inputLimit < 4096 {
		inputLimit = contextWindow / 2
	}
	// 对齐 Strata harness.py 实测比例（约 52% 输入窗口触发自动压缩，避免压缩摘要超窗）
	at := int(float64(inputLimit) * 0.52)
	if at < 15000 && inputLimit > 16000 {
		at = 15000
	}
	if at >= inputLimit-1024 {
		at = inputLimit - 1024
	}
	return at
}

func sanitizeLocalProviderID(raw, engineID string) string {
	src := strings.ToLower(strings.TrimSpace(raw))
	if src == "" {
		src = strings.ToLower(strings.TrimSpace(engineID)) + "_local"
	}
	var b strings.Builder
	for _, r := range src {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else if r == '-' || r == ' ' || r == '.' {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "local_llm"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "local_" + out
	}
	return out
}

func normalizeAnthropicRootURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if strings.HasSuffix(strings.ToLower(u), "/v1") {
		u = strings.TrimRight(u[:len(u)-3], "/")
	}
	return u
}

func normalizeOpenAIBaseURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return ""
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return u
	}
	if parsed.Path == "" || parsed.Path == "/" {
		return u + "/v1"
	}
	return u
}

// DefaultLocalTemplateParams 返回指定本地引擎与目标 Agent 的最佳实践初始参数。
func DefaultLocalTemplateParams(engineID, agentID string) LocalTemplateParams {
	eng, ok := FindLocalEngineSpec(engineID)
	if !ok {
		eng = builtinLocalEngines[0]
	}
	target := normalizeLocalTargetAgent(agentID)
	baseURL := eng.OpenAIBaseURL
	if target == "claude" {
		baseURL = eng.AnthropicBaseURL
	}
	return LocalTemplateParams{
		EngineID:        eng.ID,
		AgentID:         target,
		ProviderID:      eng.ID + "_local",
		BaseURL:         baseURL,
		Model:           eng.DefaultModel,
		APIKey:          eng.DefaultToken,
		ContextWindow:   eng.DefaultContextWindow,
		MaxOutputTokens: eng.DefaultMaxOutput,
		ReasoningEffort: "low",
		SingleSlotSafe:  eng.SingleSlotRecommended,
	}
}

// NormalizeLocalTemplateParams 规范化用户输入的模板参数并兜底缺失字段。
func NormalizeLocalTemplateParams(in LocalTemplateParams) LocalTemplateParams {
	eng, ok := FindLocalEngineSpec(in.EngineID)
	if !ok {
		eng = builtinLocalEngines[0]
	}
	out := in
	out.EngineID = eng.ID
	out.AgentID = normalizeLocalTargetAgent(in.AgentID)
	out.ProviderID = sanitizeLocalProviderID(in.ProviderID, eng.ID)
	if strings.TrimSpace(out.Model) == "" {
		out.Model = eng.DefaultModel
	} else {
		out.Model = stripSingleLineControls(out.Model)
	}
	if strings.TrimSpace(out.APIKey) == "" {
		out.APIKey = eng.DefaultToken
	} else {
		out.APIKey = stripSingleLineControls(out.APIKey)
	}
	if out.ContextWindow < 4096 {
		out.ContextWindow = eng.DefaultContextWindow
	}
	if out.MaxOutputTokens < 1024 {
		out.MaxOutputTokens = max(4096, out.ContextWindow/8)
		if out.MaxOutputTokens > 32768 {
			out.MaxOutputTokens = 32768
		}
	}
	if out.MaxOutputTokens >= out.ContextWindow {
		out.MaxOutputTokens = out.ContextWindow / 4
	}
	switch strings.ToLower(strings.TrimSpace(out.ReasoningEffort)) {
	case "off", "low", "medium", "high", "xhigh":
		out.ReasoningEffort = strings.ToLower(strings.TrimSpace(out.ReasoningEffort))
	default:
		out.ReasoningEffort = "low"
	}
	if strings.TrimSpace(out.BaseURL) == "" {
		if out.AgentID == "claude" {
			out.BaseURL = eng.AnthropicBaseURL
		} else {
			out.BaseURL = eng.OpenAIBaseURL
		}
	} else {
		out.BaseURL = strings.TrimSpace(out.BaseURL)
	}
	if out.AgentID == "claude" {
		out.BaseURL = normalizeAnthropicRootURL(out.BaseURL)
	} else {
		out.BaseURL = normalizeOpenAIBaseURL(out.BaseURL)
	}
	return out
}

// RenderLocalClientTemplate 按当前参数实时生成面向目标客户端的完整可复制防踩坑配置模板。
func RenderLocalClientTemplate(in LocalTemplateParams) LocalClientTemplate {
	p := NormalizeLocalTemplateParams(in)
	eng, _ := FindLocalEngineSpec(p.EngineID)

	switch p.AgentID {
	case "claude":
		return renderClaudeLocalTemplate(eng, p)
	case "codex":
		return renderCodexLocalTemplate(eng, p)
	case "opencode":
		return renderOpenCodeLocalTemplate(eng, p)
	case "cline":
		return renderClineLocalTemplate(eng, p)
	default:
		return renderGenericOpenAILocalTemplate(eng, p)
	}
}

func renderClaudeLocalTemplate(_ LocalEngineSpec, p LocalTemplateParams) LocalClientTemplate {
	envObj := map[string]any{
		"ANTHROPIC_BASE_URL":                       p.BaseURL,
		"ANTHROPIC_AUTH_TOKEN":                     p.APIKey,
		"ANTHROPIC_MODEL":                          p.Model,
		"ANTHROPIC_SMALL_FAST_MODEL":               p.Model,
		"ANTHROPIC_DEFAULT_SONNET_MODEL":           p.Model,
		"ANTHROPIC_DEFAULT_OPUS_MODEL":             p.Model,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":            p.Model,
		"CLAUDE_CODE_SUBAGENT_MODEL":               p.Model,
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS":           strconv.Itoa(p.ContextWindow),
		"CLAUDE_CODE_MAX_OUTPUT_TOKENS":            strconv.Itoa(p.MaxOutputTokens),
		"API_TIMEOUT_MS":                           "3000000",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"DISABLE_AUTOUPDATER":                      "1",
		"DISABLE_TELEMETRY":                        "1",
		"CLAUDE_CODE_USE_BEDROCK":                  "0",
		"CLAUDE_CODE_USE_VERTEX":                   "0",
		"CLAUDE_CODE_USE_FOUNDRY":                  "0",
	}
	if p.SingleSlotSafe {
		envObj["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "1"
	}
	doc := map[string]any{
		"model": p.Model,
		"env":   envObj,
	}
	if p.ReasoningEffort == "off" {
		doc["alwaysThinkingEnabled"] = false
	} else if p.ReasoningEffort != "" {
		doc["effortLevel"] = p.ReasoningEffort
		doc["alwaysThinkingEnabled"] = true
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	tips := []string{
		"t_local_tpl_tip_claude_no_v1",
		"t_local_tpl_tip_claude_token",
		"t_local_tpl_tip_claude_ctx",
	}
	if p.SingleSlotSafe {
		tips = append(tips, "t_local_tpl_tip_single_slot")
	}
	return LocalClientTemplate{
		EngineID:        p.EngineID,
		AgentID:         "claude",
		TitleKey:        "t_local_tpl_target_claude",
		FilePathHint:    "~/.claude/settings.json",
		Format:          formats.FormatJSON,
		Snippet:         string(raw) + "\n",
		TipKeys:         tips,
		CanCloneProfile: true,
	}
}

func codexReasoningEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "off", "none":
		return "none"
	case "low", "medium", "high", "xhigh":
		return strings.ToLower(strings.TrimSpace(effort))
	default:
		return "low"
	}
}

func renderCodexLocalTemplate(eng LocalEngineSpec, p LocalTemplateParams) LocalClientTemplate {
	compactAt := localCompactThreshold(p.ContextWindow, p.MaxOutputTokens)
	// Codex CLI 已移除 wire_api = "chat"，所有本地与兼容端点必须显式使用 responses 协议。
	const wireAPI = "responses"
	var b strings.Builder
	fmt.Fprintf(&b, "model = %q\n", p.Model)
	fmt.Fprintf(&b, "model_provider = %q\n", p.ProviderID)
	fmt.Fprintf(&b, "model_context_window = %d\n", p.ContextWindow)
	fmt.Fprintf(&b, "model_auto_compact_token_limit = %d\n", compactAt)
	fmt.Fprintf(&b, "model_reasoning_effort = %q\n", codexReasoningEffort(p.ReasoningEffort))
	b.WriteString("model_reasoning_summary = \"auto\"\n\n")

	if p.SingleSlotSafe {
		b.WriteString("[agents]\n")
		b.WriteString("max_threads = 1\n\n")
	}

	b.WriteString("[features]\n")
	if p.SingleSlotSafe {
		b.WriteString("memories = false\n")
	}
	b.WriteString("enable_request_compression = false\n")
	b.WriteString("responses_websockets_v2 = false\n\n")

	if p.SingleSlotSafe {
		b.WriteString("[desktop]\n")
		b.WriteString("ambient-suggestions-enabled = false\n\n")
	}

	fmt.Fprintf(&b, "[model_providers.%s]\n", p.ProviderID)
	fmt.Fprintf(&b, "name = %q\n", eng.Vendor+" (Local)")
	fmt.Fprintf(&b, "base_url = %q\n", p.BaseURL)
	fmt.Fprintf(&b, "model_catalog_url = %q\n", strings.TrimRight(p.BaseURL, "/")+"/models")
	fmt.Fprintf(&b, "wire_api = %q\n", wireAPI)
	b.WriteString("requires_openai_auth = false\n")
	if p.APIKey != "" {
		fmt.Fprintf(&b, "experimental_bearer_token = %q\n", p.APIKey)
	}
	b.WriteString("supports_websockets = false\n")
	b.WriteString("stream_idle_timeout_ms = 600000\n\n")

	fmt.Fprintf(&b, "[model_providers.%s.capabilities]\n", p.ProviderID)
	b.WriteString("remote_compaction = \"unsupported\"\n")

	tips := []string{
		"t_local_tpl_tip_codex_compact",
		"t_local_tpl_tip_codex_transport",
		"t_local_tpl_tip_codex_v1",
	}
	if p.SingleSlotSafe {
		tips = append(tips, "t_local_tpl_tip_single_slot")
	}
	return LocalClientTemplate{
		EngineID:        p.EngineID,
		AgentID:         "codex",
		TitleKey:        "t_local_tpl_target_codex",
		FilePathHint:    "~/.codex/config.toml",
		Format:          formats.FormatTOML,
		Snippet:         b.String(),
		TipKeys:         tips,
		CanCloneProfile: true,
	}
}

func renderOpenCodeLocalTemplate(eng LocalEngineSpec, p LocalTemplateParams) LocalClientTemplate {
	inputLimit := max(4096, p.ContextWindow-p.MaxOutputTokens)
	compactAt := localCompactThreshold(p.ContextWindow, p.MaxOutputTokens)
	buffer := max(1024, inputLimit-compactAt)
	doc := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"model":   p.ProviderID + "/" + p.Model,
		"compaction": map[string]any{
			"auto":   true,
			"buffer": buffer,
		},
		"share": "disabled",
		"providers": map[string]any{
			p.ProviderID: map[string]any{
				"package": "@opencode/ai/providers/openai-compatible",
				"name":    eng.Vendor + " (Local)",
				"settings": map[string]any{
					"baseURL": p.BaseURL,
					"apiKey":  p.APIKey,
				},
				"models": map[string]any{
					p.Model: map[string]any{
						"name": p.Model + " (" + eng.Vendor + " Local)",
						"type": "chat",
						"capabilities": map[string]any{
							"tools":  true,
							"input":  []string{"text"},
							"output": []string{"text"},
							"reasoning": map[string]any{
								"supported": true,
								"effort":    []string{"low", "medium", "high"},
								"toggle":    true,
							},
						},
						"compatibility": map[string]any{
							"reasoningField": "reasoning_content",
						},
						"limit": map[string]any{
							"context": p.ContextWindow,
							"input":   inputLimit,
							"output":  p.MaxOutputTokens,
						},
					},
				},
			},
		},
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	return LocalClientTemplate{
		EngineID:     p.EngineID,
		AgentID:      "opencode",
		TitleKey:     "t_local_tpl_target_opencode",
		FilePathHint: "~/.config/opencode/opencode.json",
		Format:       formats.FormatJSON,
		Snippet:      string(raw) + "\n",
		TipKeys: []string{
			"t_local_tpl_tip_opencode_limit",
			"t_local_tpl_tip_opencode_reasoning",
		},
		CanCloneProfile: true,
	}
}

func renderClineLocalTemplate(_ LocalEngineSpec, p LocalTemplateParams) LocalClientTemplate {
	doc := map[string]any{
		"apiProvider":   "openai",
		"openAiBaseUrl": p.BaseURL,
		"openAiApiKey":  p.APIKey,
		"openAiModelId": p.Model,
		"openAiModelInfo": map[string]any{
			"maxTokens":           p.MaxOutputTokens,
			"contextWindow":       p.ContextWindow,
			"supportsImages":      true,
			"supportsPromptCache": true,
			"inputPrice":          0,
			"outputPrice":         0,
		},
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	return LocalClientTemplate{
		EngineID:     p.EngineID,
		AgentID:      "cline",
		TitleKey:     "t_local_tpl_target_cline",
		FilePathHint: "VS Code -> Cline / Roo Code (OpenAI Compatible)",
		Format:       formats.FormatJSON,
		Snippet:      string(raw) + "\n",
		TipKeys: []string{
			"t_local_tpl_tip_cline_vision",
			"t_local_tpl_tip_claude_token",
		},
		CanCloneProfile: false,
	}
}

func renderGenericOpenAILocalTemplate(_ LocalEngineSpec, p LocalTemplateParams) LocalClientTemplate {
	var b strings.Builder
	fmt.Fprintf(&b, "OPENAI_BASE_URL=%s\n", p.BaseURL)
	fmt.Fprintf(&b, "OPENAI_API_KEY=%s\n", p.APIKey)
	fmt.Fprintf(&b, "OPENAI_MODEL=%s\n", p.Model)
	fmt.Fprintf(&b, "ANTHROPIC_BASE_URL=%s\n", normalizeAnthropicRootURL(p.BaseURL))
	fmt.Fprintf(&b, "ANTHROPIC_AUTH_TOKEN=%s\n", p.APIKey)
	fmt.Fprintf(&b, "MAX_CONTEXT_TOKENS=%d\n", p.ContextWindow)
	return LocalClientTemplate{
		EngineID:     p.EngineID,
		AgentID:      "openai_generic",
		TitleKey:     "t_local_tpl_target_generic",
		FilePathHint: ".env / OpenAI-Compatible Client",
		Format:       formats.FormatEnv,
		Snippet:      b.String(),
		TipKeys: []string{
			"t_local_tpl_tip_generic_compat",
		},
		CanCloneProfile: false,
	}
}

// RenderLocalServerTemplate 生成对应本地引擎的服务端参考配置与启动命令（仅展示与复制修改）。
func RenderLocalServerTemplate(in LocalTemplateParams) LocalServerTemplate {
	p := NormalizeLocalTemplateParams(in)
	eng, _ := FindLocalEngineSpec(p.EngineID)
	port := extractPortOrDefault(p.BaseURL, eng.DefaultPort)
	bindHost := extractBindHostOrLocal(p.BaseURL)
	serverKey := effectiveServerAPIKey(p.APIKey)

	switch p.EngineID {
	case "strata":
		strataThinking := "on"
		strataEffort := p.ReasoningEffort
		if p.ReasoningEffort == "off" {
			strataThinking = "off"
			strataEffort = "none"
		}
		cfgObj := map[string]any{
			"exe": `D:\llm\strata\engines\q4_lite\strata.exe`,
			"args": []string{
				"--pack", `D:\llm\strata\prepared\model\pack`,
				"--native", `D:\llm\strata\prepared\model\trunk40.gguf`,
				"--native-dense-gguf", `D:\llm\strata\prepared\model\trunk40.gguf`,
				"--ple-gguf", `D:\llm\models\Qwen4-35B-A3B-Q4_K_M.gguf`,
				"--expert-profile", `D:\llm\strata\prepared\model\expert-profile-40x256.bin`,
				"--expert-cache", "auto",
				"--prefill", "auto",
				"--vram-reserve-mib", "1152",
				"--kv", "int8",
				"--vision",
				"--mtp", `D:\llm\strata\prepared\model\mtp-rt`,
				"--mtp-q4", "head",
				"--mtp-draft-vocab", `D:\llm\strata\prepared\model\mtp-rt\draft_vocab.bin`,
				"--spec", "4",
				"--spec-min-p", "0.5",
				"--max-context", strconv.Itoa(p.ContextWindow),
				"--kv-resident", "20480",
				"--conversation-cache-mib", "4096",
				"--conversation-cache-min-tokens", "2048",
				"--conversation-cache-slots", "8",
				"--conversation-cache-park-gain", "512",
				"--conversation-spill-dir", `D:\llm\strata\conv-spill`,
				"--prompt-cache-spread",
			},
			"cwd":        `D:\llm\strata\terminal\current`,
			"tokenizer":  `D:\llm\strata\prepared\model\pack\tokenizer`,
			"model_name": p.Model,
			"arch":       "qwen4exp_q4_lite",
			"log":        `D:\llm\strata\strata-model.log`,
			"lib_dirs": []string{
				`D:\llm\strata\engines\q4_lite`,
				`D:\DevTools\CUDA\v12.8\bin`,
			},
			"host":               bindHost,
			"port":               port,
			"drafting":           "mtp",
			"anthropic_thinking": "on_request",
			"vision": map[string]any{
				"exe":        `D:\llm\strata\engines\q4_lite\strata-vision.exe`,
				"mmproj":     `D:\llm\models\mmproj-Qwen4-35B-A3B-BF16.gguf`,
				"model":      `D:\llm\strata\prepared\model\trunk40.gguf`,
				"gpu":        false,
				"max_tokens": 1024,
				"threads":    8,
			},
			"effort":   strataEffort,
			"thinking": strataThinking,
		}
		if serverKey != "" {
			cfgObj["api_key"] = serverKey
		}
		raw, _ := json.MarshalIndent(cfgObj, "", "  ")
		authFlag := ""
		if serverKey != "" {
			authFlag = " --api-key " + quoteWindowsCMDArg(serverKey)
		} else if !isLoopbackBindHost(bindHost) {
			authFlag = ` --api-key "CHANGE_ME_LOCAL_SECRET"`
		}
		launch := fmt.Sprintf(
			"setlocal DisableDelayedExpansion\nset \"STRATA_DATA_DIR=D:\\llm\\strata\"\ncd /d D:\\llm\\strata\\terminal\\current\n\"D:\\llm\\strata\\terminal\\current\\python\\python.exe\" -m serve.server --engine strata --config \"D:\\llm\\strata\\model.json\" --host %s --port %d%s\n",
			quoteWindowsCMDArgIfNeeded(bindHost), port, authFlag,
		)
		return LocalServerTemplate{
			EngineID:       "strata",
			ConfigFileHint: `D:\llm\strata\model.json`,
			ConfigFormat:   formats.FormatJSON,
			ConfigSnippet:  string(raw) + "\n",
			LaunchTitleKey: "t_local_tpl_srv_launch_batch",
			LaunchFormat:   "CMD (.cmd)",
			LaunchCommand:  launch,
			HighlightTipKeys: []string{
				"t_local_tpl_srv_tip_strata_mtp",
				"t_local_tpl_srv_tip_strata_anth",
			},
		}

	case "llamacpp":
		keyLine := ""
		authFlag := ""
		if serverKey != "" {
			keyLine = fmt.Sprintf("API_KEY=%s\n", serverKey)
			authFlag = " ^\n  --api-key " + quoteWindowsCMDArg(serverKey)
		}
		cfgText := fmt.Sprintf(
			"# llama-server / ik_llama.cpp 推荐配置参考\nHOST=%s\nPORT=%d\n%sMODEL_PATH=D:\\llm\\models\\your-model-Q4_K_M.gguf\nMMPROJ_PATH=D:\\llm\\models\\mmproj-BF16.gguf\nCTX_SIZE=%d\nPARALLEL_SLOTS=1\nKV_CACHE_TYPE=q8_0\n",
			bindHost, port, keyLine, p.ContextWindow,
		)
		launch := fmt.Sprintf(
			"setlocal DisableDelayedExpansion\nllama-server.exe ^\n  -m \"D:\\llm\\models\\your-model-Q4_K_M.gguf\" ^\n  --alias %s ^\n  --host %s --port %d%s ^\n  -c %d -np 1 -ngl 99 -fa on -ctk q8_0 -ctv q8_0 ^\n  --jinja --metrics\n",
			quoteWindowsCMDArg(p.Model), quoteWindowsCMDArgIfNeeded(bindHost), port, authFlag, p.ContextWindow,
		)
		return LocalServerTemplate{
			EngineID:       "llamacpp",
			ConfigFileHint: "llama_server.env",
			ConfigFormat:   formats.FormatEnv,
			ConfigSnippet:  cfgText,
			LaunchTitleKey: "t_local_tpl_srv_launch_batch",
			LaunchFormat:   "CMD (.cmd)",
			LaunchCommand:  launch,
			HighlightTipKeys: []string{
				"t_local_tpl_srv_tip_llamacpp_kv",
				"t_local_tpl_srv_tip_llamacpp_jinja",
			},
		}

	case "ollama":
		cfgText := fmt.Sprintf(
			"OLLAMA_HOST=%s\nOLLAMA_CONTEXT_LENGTH=%d\nOLLAMA_FLASH_ATTENTION=1\nOLLAMA_KV_CACHE_TYPE=q8_0\nOLLAMA_NUM_PARALLEL=1\nOLLAMA_KEEP_ALIVE=30m\n",
			net.JoinHostPort(bindHost, strconv.Itoa(port)), p.ContextWindow,
		)
		launch := fmt.Sprintf("setlocal DisableDelayedExpansion\nollama pull %s\nollama serve\n", quoteWindowsCMDArgIfNeeded(p.Model))
		return LocalServerTemplate{
			EngineID:       "ollama",
			ConfigFileHint: "Ollama Environment Variables",
			ConfigFormat:   formats.FormatEnv,
			ConfigSnippet:  cfgText,
			LaunchTitleKey: "t_local_tpl_srv_launch_batch",
			LaunchFormat:   "CMD (.cmd)",
			LaunchCommand:  launch,
			HighlightTipKeys: []string{
				"t_local_tpl_srv_tip_ollama_ctx",
			},
		}

	case "lmstudio":
		cfgText := fmt.Sprintf(
			"{\n  \"host\": %q,\n  \"port\": %d,\n  \"contextLength\": %d,\n  \"flashAttention\": true,\n  \"kvCacheQuantization\": \"Q8_0\",\n  \"enableCORS\": false\n}\n",
			bindHost, port, p.ContextWindow,
		)
		launch := fmt.Sprintf("setlocal DisableDelayedExpansion\nlms load %s --context-length %d\nlms server start --port %d\n", quoteWindowsCMDArgIfNeeded(p.Model), p.ContextWindow, port)
		return LocalServerTemplate{
			EngineID:       "lmstudio",
			ConfigFileHint: "LM Studio Server Preset",
			ConfigFormat:   formats.FormatJSON,
			ConfigSnippet:  cfgText,
			LaunchTitleKey: "t_local_tpl_srv_launch_batch",
			LaunchFormat:   "CMD (.cmd)",
			LaunchCommand:  launch,
			HighlightTipKeys: []string{
				"t_local_tpl_srv_tip_lmstudio_ctx",
			},
		}

	case "vllm":
		toolParser, reasoningParser := resolveLocalParsers("vllm", p.Model)
		keyLine := ""
		authFlag := ""
		if serverKey != "" {
			keyLine = fmt.Sprintf("VLLM_API_KEY=%s\n", serverKey)
			authFlag = " \\\n  --api-key " + quotePOSIXArg(serverKey)
		}
		reasoningFlag := ""
		if reasoningParser != "" {
			reasoningFlag = fmt.Sprintf(" \\\n  --reasoning-parser %s", reasoningParser)
		}
		cfgText := fmt.Sprintf(
			"VLLM_HOST=%s\nVLLM_PORT=%d\n%sMODEL=%s\nMAX_MODEL_LEN=%d\nGPU_MEMORY_UTILIZATION=0.90\n",
			bindHost, port, keyLine, p.Model, p.ContextWindow,
		)
		launch := fmt.Sprintf(
			"vllm serve %s \\\n  --host %s --port %d%s \\\n  --max-model-len %d \\\n  --gpu-memory-utilization 0.90 \\\n  --enable-auto-tool-choice \\\n  --tool-call-parser %s%s\n",
			quotePOSIXArgIfNeeded(p.Model), quotePOSIXArgIfNeeded(bindHost), port, authFlag, p.ContextWindow, toolParser, reasoningFlag,
		)
		return LocalServerTemplate{
			EngineID:       "vllm",
			ConfigFileHint: "vllm.env",
			ConfigFormat:   formats.FormatEnv,
			ConfigSnippet:  cfgText,
			LaunchTitleKey: "t_local_tpl_srv_launch_cmd",
			LaunchFormat:   "SH",
			LaunchCommand:  launch,
			HighlightTipKeys: []string{
				"t_local_tpl_srv_tip_vllm_tools",
			},
		}

	default: // sglang
		toolParser, reasoningParser := resolveLocalParsers("sglang", p.Model)
		keyLine := ""
		authFlag := ""
		if serverKey != "" {
			keyLine = fmt.Sprintf("SGLANG_API_KEY=%s\n", serverKey)
			authFlag = " \\\n  --api-key " + quotePOSIXArg(serverKey)
		}
		reasoningFlag := ""
		if reasoningParser != "" {
			reasoningFlag = fmt.Sprintf(" \\\n  --reasoning-parser %s", reasoningParser)
		}
		cfgText := fmt.Sprintf(
			"SGLANG_HOST=%s\nSGLANG_PORT=%d\n%sMODEL_PATH=%s\nCONTEXT_LENGTH=%d\n",
			bindHost, port, keyLine, p.Model, p.ContextWindow,
		)
		launch := fmt.Sprintf(
			"python -m sglang.launch_server \\\n  --model-path %s \\\n  --host %s --port %d%s \\\n  --context-length %d \\\n  --tool-call-parser %s%s\n",
			quotePOSIXArgIfNeeded(p.Model), quotePOSIXArgIfNeeded(bindHost), port, authFlag, p.ContextWindow, toolParser, reasoningFlag,
		)
		return LocalServerTemplate{
			EngineID:       "sglang",
			ConfigFileHint: "sglang.env",
			ConfigFormat:   formats.FormatEnv,
			ConfigSnippet:  cfgText,
			LaunchTitleKey: "t_local_tpl_srv_launch_cmd",
			LaunchFormat:   "SH",
			LaunchCommand:  launch,
			HighlightTipKeys: []string{
				"t_local_tpl_srv_tip_vllm_tools",
			},
		}
	}
}

func stripSingleLineControls(s string) string {
	s = strings.TrimSpace(s)
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, s)
}

func extractBindHostOrLocal(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "127.0.0.1"
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" || strings.EqualFold(host, "localhost") {
		return "127.0.0.1"
	}
	// 严格保留用户显式填写的 IPv4 / IPv6 / 带作用域 IPv6（如 fe80::1234%12），禁止扩成 0.0.0.0 或强转协议族。
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.String()
	}
	return "127.0.0.1"
}

func isLoopbackBindHost(bindHost string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(bindHost))
	return err == nil && addr.IsLoopback()
}

func effectiveServerAPIKey(raw string) string {
	k := stripSingleLineControls(raw)
	switch strings.ToLower(k) {
	case "", "empty", "none":
		return ""
	default:
		return k
	}
}

// quoteWindowsArgvW 按 Windows CommandLineToArgvW 精确规则加双引号：
// 反斜杠仅在紧邻双引号或末尾闭合引号前才翻倍，普通路径/密钥中的反斜杠保持原字面值。
func quoteWindowsArgvW(s string) string {
	s = stripSingleLineControls(s)
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			slashes++
			continue
		}
		if c == '"' {
			for j := 0; j < slashes*2+1; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			slashes = 0
			continue
		}
		for j := 0; j < slashes; j++ {
			b.WriteByte('\\')
		}
		slashes = 0
		b.WriteByte(c)
	}
	for j := 0; j < slashes*2; j++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}

// quoteWindowsCMDArg 同时防护外层 cmd.exe 批处理解析与内层 CommandLineToArgvW：
//  1. 纯安全字符保持简洁双引号（如 "probe\literal"）；
//  2. 一旦包含 " & | < > ( ) ^ % ! 等 CMD 元字符，先按 CommandLineToArgvW 封装，再对外层所有
//     CMD 元字符（含外层双引号）逐字符 ^ 转义并将 % 翻倍为 %%——配合脚本首行 setlocal DisableDelayedExpansion，
//     无论外部是否开启延迟展开均保证零命令注入、零环境变量/参数改写且不破坏 ^ 续行。
func quoteWindowsCMDArg(s string) string {
	s = stripSingleLineControls(s)
	quoted := quoteWindowsArgvW(s)
	if !strings.ContainsAny(s, `"&|<>()^%!`) {
		return quoted
	}
	var b strings.Builder
	b.Grow(len(quoted) * 2)
	for i := 0; i < len(quoted); i++ {
		c := quoted[i]
		switch c {
		case '%':
			b.WriteString("%%")
		case '^', '"', '&', '|', '<', '>', '(', ')':
			b.WriteByte('^')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func quoteWindowsCMDArgIfNeeded(s string) string {
	s = stripSingleLineControls(s)
	if s == "" {
		return `""`
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == ':' || c == '-' || c == '_' || c == '/'
		if !safe {
			return quoteWindowsCMDArg(s)
		}
	}
	return s
}

// quotePOSIXArg 使用 POSIX 单引号逐字保护参数（含反斜杠、$、双引号等），避免 Shell 改写密钥字面值。
func quotePOSIXArg(s string) string {
	s = stripSingleLineControls(s)
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quotePOSIXArgIfNeeded(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '/' || c == '.' || c == '_' || c == '-' || c == ':'
		if !safe {
			return quotePOSIXArg(s)
		}
	}
	if s == "" {
		return "''"
	}
	return s
}

func resolveLocalParsers(engineID, model string) (toolParser, reasoningParser string) {
	lower := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(lower, "qwen4"),
		strings.Contains(lower, "qwen-4"),
		strings.Contains(lower, "qwen_4"):
		return "qwen4", "qwen4"
	case strings.Contains(lower, "qwen3-coder"),
		strings.Contains(lower, "qwen3_coder"),
		strings.Contains(lower, "qwen3.5"),
		strings.Contains(lower, "qwen3.6"):
		return "qwen3_coder", ""
	case strings.Contains(lower, "deepseek"):
		return "deepseek_v3", ""
	case strings.Contains(lower, "llama"):
		if engineID == "sglang" {
			return "llama3", ""
		}
		return "llama3_json", ""
	default:
		if engineID == "sglang" {
			return "qwen25", ""
		}
		return "hermes", ""
	}
}

func extractPortOrDefault(rawURL string, fallback int) int {
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && u.Port() != "" {
		if n, err := strconv.Atoi(u.Port()); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	return fallback
}

// CreateLocalTemplateProfile 在隔离临时目录中基于当前 Agent 磁盘配置安全合并本地模型防踩坑补丁，
// 生成完整多文件配置方案并加密存入保险库，绝不直接修改当前磁盘配置文件，保留所有既有权限/Hooks/MCP/项目列表。
func CreateLocalTemplateProfile(dataDir string, agent DiscoveredAgent, in LocalTemplateParams, profileName, note string) (ConfigProfile, error) {
	p := NormalizeLocalTemplateParams(in)
	p.AgentID = normalizeLocalTargetAgent(agent.Spec.ID)
	p = NormalizeLocalTemplateParams(p)
	eng, _ := FindLocalEngineSpec(p.EngineID)

	if !LocalClientTargetCanClone(p.AgentID) {
		return ConfigProfile{}, i18n.NewError(
			"t_err_profiles_template_clone_unsupported",
			"Target client \"{agent}\" does not support direct local-template cloning; copy the snippet manually.",
			i18n.Args{"agent": firstNonEmpty(agent.Spec.Name, agent.Spec.ID)},
			nil,
		)
	}

	targets := ProfileTargetFiles(agent)
	if len(targets) == 0 {
		return ConfigProfile{}, i18n.NewError(
			"t_err_profiles_no_target_files",
			"Target agent has no editable local config files",
			nil,
			nil,
		)
	}
	for _, f := range targets {
		if isRemoteProfilePath(f.AbsPath) {
			return ConfigProfile{}, i18n.NewError(
				"t_err_profiles_remote_unsupported",
				"Remote SFTP config profiles are not supported for local switching",
				nil,
				nil,
			)
		}
	}

	tmpRoot, err := appcfg.MkdirTemp("agentdeck_local_tpl_*")
	if err != nil {
		return ConfigProfile{}, err
	}
	defer os.RemoveAll(tmpRoot)

	cfgDir := filepath.Join(tmpRoot, "cfg")
	snapDir := filepath.Join(tmpRoot, "snaps")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return ConfigProfile{}, err
	}

	shadowFiles := make([]DiscoveredFile, len(targets))
	usedRel := make(map[string]bool, len(targets))
	shadowPrimary := ""
	for i, f := range targets {
		relName := filepath.Clean(filepath.FromSlash(strings.TrimSpace(f.Spec.RelPath)))
		if relName == "" || relName == "." || filepath.IsAbs(relName) || strings.HasPrefix(relName, "..") {
			relName = filepath.Base(f.AbsPath)
		}
		if relName == "" || relName == "." || usedRel[strings.ToLower(relName)] {
			relName = fmt.Sprintf("file_%d_%s", i, filepath.Base(f.AbsPath))
		}
		usedRel[strings.ToLower(relName)] = true

		dstPath := filepath.Join(cfgDir, relName)
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
			return ConfigProfile{}, err
		}
		sf := f
		sf.AbsPath = dstPath
		sf.Exists = false
		if f.Spec.Role == "claude_oauth_patch" {
			if patchContent, ok, rerr := readClaudeOAuthPatchJSON(f.AbsPath); rerr == nil && ok {
				if werr := os.WriteFile(dstPath, []byte(patchContent), 0o600); werr != nil {
					return ConfigProfile{}, werr
				}
				sf.Exists = true
			} else if rerr != nil {
				return ConfigProfile{}, fmt.Errorf("read %s: %w", f.AbsPath, rerr)
			}
			shadowFiles[i] = sf
			continue
		}
		if raw, rerr := os.ReadFile(f.AbsPath); rerr == nil {
			if werr := os.WriteFile(dstPath, raw, 0o600); werr != nil {
				return ConfigProfile{}, werr
			}
			sf.Exists = true
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return ConfigProfile{}, fmt.Errorf("read %s: %w", f.AbsPath, rerr)
		}
		if f.Spec.Primary && shadowPrimary == "" {
			shadowPrimary = dstPath
		}
		shadowFiles[i] = sf
	}
	if shadowPrimary == "" && len(shadowFiles) > 0 {
		shadowPrimary = shadowFiles[0].AbsPath
	}

	shadowAgent := agent
	shadowAgent.Files = shadowFiles
	shadowAgent.PrimaryConfigPath = shadowPrimary

	if err := applyLocalTemplateToShadow(shadowAgent, eng, p, snapDir); err != nil {
		return ConfigProfile{}, err
	}

	bundle := make([]ConfigProfileFile, 0, len(targets))
	for i, orig := range targets {
		fmtType := effectiveDiscoveredFormat(orig)
		pf := ConfigProfileFile{
			Role:    orig.Spec.Role,
			Label:   orig.Spec.Label,
			RelPath: orig.Spec.RelPath,
			Format:  fmtType,
		}
		if raw, rerr := os.ReadFile(shadowFiles[i].AbsPath); rerr == nil {
			content := string(raw)
			if verr := formats.Validate(fmtType, content); verr != nil {
				return ConfigProfile{}, i18n.NewError(
					"t_err_profiles_invalid_syntax",
					"Profile file {file} failed syntax validation (switch aborted)",
					i18n.Args{"file": filepath.Base(orig.AbsPath)},
					verr,
				)
			}
			pf.Exists = true
			pf.Content = content
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return ConfigProfile{}, fmt.Errorf("read synthesized %s: %w", orig.Spec.RelPath, rerr)
		}
		bundle = append(bundle, pf)
	}

	finalVisual := ReadVisualConfig(shadowAgent)
	if strings.TrimSpace(finalVisual.Model) == "" {
		finalVisual.Model = p.Model
	}
	if strings.TrimSpace(finalVisual.BaseURL) == "" {
		finalVisual.BaseURL = p.BaseURL
	}
	authSummary := buildProfileAuthSummary(finalVisual, agent.OAuth)
	name := strings.TrimSpace(profileName)
	if name == "" {
		name = fmt.Sprintf("%s · %s", eng.Vendor, p.Model)
	}
	now := time.Now().UTC()

	prof := ConfigProfile{
		ID:          newProfileID(),
		AgentID:     agent.Spec.ID,
		AgentName:   agent.Spec.Name,
		EnvID:       agent.Env.ID,
		EnvLabel:    agent.Env.Label,
		Name:        name,
		Note:        strings.TrimSpace(note),
		Kind:        "custom",
		Model:       strings.TrimSpace(finalVisual.Model),
		BaseURL:     strings.TrimSpace(finalVisual.BaseURL),
		AuthSummary: authSummary,
		Fingerprint: ComputeConfigFilesFingerprint(bundle),
		SavedAt:     now,
		UpdatedAt:   now,
		LastUsedAt:  now,
		Files:       bundle,
	}
	populateConfigProfileFileHashes(&prof)

	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return ConfigProfile{}, err
	}
	prof.SortOrder = nextProfileSortOrderLocked(list, agent.Env.ID, agent.Spec.ID)
	list = append(list, prof)
	if err := saveConfigProfilesLocked(dataDir, list); err != nil {
		return ConfigProfile{}, err
	}
	return prof, nil
}

func applyLocalTemplateToShadow(shadowAgent DiscoveredAgent, eng LocalEngineSpec, p LocalTemplateParams, snapDir string) error {
	switch normalizeLocalTargetAgent(shadowAgent.Spec.ID) {
	case "claude":
		return applyClaudeLocalPatch(shadowAgent, p, snapDir)
	case "codex":
		return applyCodexLocalPatch(shadowAgent, eng, p)
	case "opencode":
		return applyOpenCodeLocalPatch(shadowAgent, eng, p)
	default:
		return i18n.NewError(
			"t_err_profiles_template_clone_unsupported",
			"Target client \"{agent}\" does not support direct local-template cloning; copy the snippet manually.",
			i18n.Args{"agent": firstNonEmpty(shadowAgent.Spec.Name, shadowAgent.Spec.ID)},
			nil,
		)
	}
}

func applyClaudeLocalPatch(shadowAgent DiscoveredAgent, p LocalTemplateParams, snapDir string) error {
	// 1. 先走官方 VisualConfig 合成，保证认证模式、云轨道清零与基础字段一致
	visual := ReadVisualConfig(shadowAgent)
	visual.ReplaceProviderAuth = true
	visual.ExtraEnv = clearClaudeCloudTrackInExtraEnv(visual.ExtraEnv)
	visual.BaseURL = p.BaseURL
	visual.APIKey = p.APIKey
	visual.AuthMode = "auth_token"
	visual.Model = p.Model
	visual.FastModel = p.Model
	visual.SonnetModel = p.Model
	visual.OpusModel = p.Model
	visual.HaikuModel = p.Model
	visual.SubagentModel = p.Model
	visual.GatewayActive = false
	if err := ApplyVisualConfig(shadowAgent, visual, snapDir, 1); err != nil {
		return err
	}

	// 2. 在保留全部用户权限/Hooks/插件的前提下，安全补丁写入本地模型防踩坑字段
	settingsPath := resolveRolePath(shadowAgent, "settings")
	if settingsPath == "" {
		settingsPath = shadowAgent.PrimaryConfigPath
	}
	src := "{}\n"
	if raw, err := os.ReadFile(settingsPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		src = string(raw)
	}

	patches := []struct {
		path []string
		val  any
	}{
		{[]string{"model"}, p.Model},
		{[]string{"env", "ANTHROPIC_BASE_URL"}, p.BaseURL},
		{[]string{"env", "ANTHROPIC_AUTH_TOKEN"}, p.APIKey},
		{[]string{"env", "ANTHROPIC_MODEL"}, p.Model},
		{[]string{"env", "ANTHROPIC_SMALL_FAST_MODEL"}, p.Model},
		{[]string{"env", "ANTHROPIC_DEFAULT_SONNET_MODEL"}, p.Model},
		{[]string{"env", "ANTHROPIC_DEFAULT_OPUS_MODEL"}, p.Model},
		{[]string{"env", "ANTHROPIC_DEFAULT_HAIKU_MODEL"}, p.Model},
		{[]string{"env", "CLAUDE_CODE_SUBAGENT_MODEL"}, p.Model},
		{[]string{"env", "CLAUDE_CODE_MAX_CONTEXT_TOKENS"}, strconv.Itoa(p.ContextWindow)},
		{[]string{"env", "CLAUDE_CODE_MAX_OUTPUT_TOKENS"}, strconv.Itoa(p.MaxOutputTokens)},
		{[]string{"env", "API_TIMEOUT_MS"}, "3000000"},
		{[]string{"env", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"}, "1"},
		{[]string{"env", "DISABLE_AUTOUPDATER"}, "1"},
		{[]string{"env", "DISABLE_TELEMETRY"}, "1"},
		{[]string{"env", "CLAUDE_CODE_USE_BEDROCK"}, "0"},
		{[]string{"env", "CLAUDE_CODE_USE_VERTEX"}, "0"},
		{[]string{"env", "CLAUDE_CODE_USE_FOUNDRY"}, "0"},
	}
	if p.SingleSlotSafe {
		patches = append(patches, struct {
			path []string
			val  any
		}{[]string{"env", "CLAUDE_CODE_DISABLE_AUTO_MEMORY"}, "1"})
	}
	if p.ReasoningEffort == "off" {
		patches = append(patches, struct {
			path []string
			val  any
		}{[]string{"alwaysThinkingEnabled"}, false})
	} else if p.ReasoningEffort != "" {
		patches = append(patches,
			struct {
				path []string
				val  any
			}{[]string{"effortLevel"}, p.ReasoningEffort},
			struct {
				path []string
				val  any
			}{[]string{"alwaysThinkingEnabled"}, true},
		)
	}

	var err error
	for _, pt := range patches {
		src, err = formats.PatchJSONPath(src, pt.path, pt.val)
		if err != nil {
			return fmt.Errorf("patch claude %s: %w", strings.Join(pt.path, "."), err)
		}
	}
	if p.ReasoningEffort == "off" {
		if cleaned, derr := formats.DeleteJSONPath(src, []string{"effortLevel"}); derr == nil {
			src = cleaned
		}
	}
	if err := formats.Validate(formats.FormatJSON, src); err != nil {
		return err
	}
	return os.WriteFile(settingsPath, []byte(src), 0o600)
}

func applyCodexLocalPatch(shadowAgent DiscoveredAgent, eng LocalEngineSpec, p LocalTemplateParams) error {
	cfgPath := resolveRolePath(shadowAgent, "config")
	if cfgPath == "" {
		cfgPath = shadowAgent.PrimaryConfigPath
	}
	src := ""
	if raw, err := os.ReadFile(cfgPath); err == nil {
		src = string(raw)
	}

	compactAt := localCompactThreshold(p.ContextWindow, p.MaxOutputTokens)
	// Codex CLI 已移除 wire_api = "chat"，统一强制使用 responses 协议。
	const wireAPI = "responses"

	topPatches := []struct {
		table string
		key   string
		val   any
	}{
		{"", "model", p.Model},
		{"", "model_provider", p.ProviderID},
		{"", "model_context_window", int64(p.ContextWindow)},
		{"", "model_auto_compact_token_limit", int64(compactAt)},
		{"", "model_reasoning_effort", codexReasoningEffort(p.ReasoningEffort)},
		{"", "model_reasoning_summary", "auto"},
		{"features", "enable_request_compression", false},
		{"features", "responses_websockets_v2", false},
	}
	if p.SingleSlotSafe {
		topPatches = append(topPatches,
			struct {
				table string
				key   string
				val   any
			}{"features", "memories", false},
			struct {
				table string
				key   string
				val   any
			}{"agents", "max_threads", int64(1)},
			struct {
				table string
				key   string
				val   any
			}{"desktop", "ambient-suggestions-enabled", false},
		)
	}

	var err error
	for _, pt := range topPatches {
		src, err = formats.PatchTOMLKey(src, pt.table, pt.key, pt.val)
		if err != nil {
			return fmt.Errorf("patch codex %s.%s: %w", pt.table, pt.key, err)
		}
	}

	providerTable := "model_providers." + formatTOMLSegment(p.ProviderID)
	providerKV := map[string]any{
		"name":                   eng.Vendor + " (Local)",
		"base_url":               p.BaseURL,
		"model_catalog_url":      strings.TrimRight(p.BaseURL, "/") + "/models",
		"wire_api":               wireAPI,
		"requires_openai_auth":   false,
		"supports_websockets":    false,
		"stream_idle_timeout_ms": int64(600000),
	}
	if p.APIKey != "" {
		providerKV["experimental_bearer_token"] = p.APIKey
	}
	src, err = formats.UpsertTOMLTable(src, providerTable, providerKV)
	if err != nil {
		return fmt.Errorf("upsert codex provider table: %w", err)
	}

	capTable := providerTable + ".capabilities"
	src, err = formats.UpsertTOMLTable(src, capTable, map[string]any{
		"remote_compaction": "unsupported",
	})
	if err != nil {
		return fmt.Errorf("upsert codex capabilities table: %w", err)
	}

	if err := formats.Validate(formats.FormatTOML, src); err != nil {
		return err
	}
	if parsed, perr := formats.ParseTOML(src); perr == nil && stringField(parsed, "openai_base_url") != "" {
		if cleaned, derr := formats.DeleteTOMLKey(src, "", "openai_base_url"); derr == nil {
			src = cleaned
		}
	}
	return os.WriteFile(cfgPath, []byte(src), 0o600)
}

func applyOpenCodeLocalPatch(shadowAgent DiscoveredAgent, eng LocalEngineSpec, p LocalTemplateParams) error {
	cfgPath := shadowAgent.PrimaryConfigPath
	src := "{}\n"
	if raw, err := os.ReadFile(cfgPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		src = string(raw)
	}
	inputLimit := max(4096, p.ContextWindow-p.MaxOutputTokens)
	compactAt := localCompactThreshold(p.ContextWindow, p.MaxOutputTokens)
	buffer := max(1024, inputLimit-compactAt)

	providerObj := map[string]any{
		"package": "@opencode/ai/providers/openai-compatible",
		"name":    eng.Vendor + " (Local)",
		"settings": map[string]any{
			"baseURL": p.BaseURL,
			"apiKey":  p.APIKey,
		},
		"models": map[string]any{
			p.Model: map[string]any{
				"name": p.Model + " (" + eng.Vendor + " Local)",
				"type": "chat",
				"capabilities": map[string]any{
					"tools":  true,
					"input":  []string{"text"},
					"output": []string{"text"},
					"reasoning": map[string]any{
						"supported": true,
						"effort":    []string{"low", "medium", "high"},
						"toggle":    true,
					},
				},
				"compatibility": map[string]any{
					"reasoningField": "reasoning_content",
				},
				"limit": map[string]any{
					"context": p.ContextWindow,
					"input":   inputLimit,
					"output":  p.MaxOutputTokens,
				},
			},
		},
	}

	patches := []struct {
		path []string
		val  any
	}{
		{[]string{"model"}, p.ProviderID + "/" + p.Model},
		{[]string{"compaction", "auto"}, true},
		{[]string{"compaction", "buffer"}, buffer},
		{[]string{"providers", p.ProviderID}, providerObj},
	}
	var err error
	for _, pt := range patches {
		src, err = formats.PatchJSONPath(src, pt.path, pt.val)
		if err != nil {
			return fmt.Errorf("patch opencode %s: %w", strings.Join(pt.path, "."), err)
		}
	}
	if err := formats.Validate(formats.FormatJSON, src); err != nil {
		return err
	}
	return os.WriteFile(cfgPath, []byte(src), 0o600)
}
