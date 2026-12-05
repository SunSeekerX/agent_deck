package relaydir

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"agent_deck/internal/core/config"
)

// ImportPayload 表示从 agentdeck://v1/import 或兼容的 ccswitch://v1/import 链接解析出的导入载荷
type ImportPayload struct {
	Scheme      string          `json:"scheme"`      // agentdeck | ccswitch
	App         string          `json:"app"`         // claude | codex | gemini | grokbuild | opencode | claude_desktop | codex_desktop | universal
	Name        string          `json:"name"`
	Homepage    string          `json:"homepage,omitempty"`
	Endpoint    string          `json:"endpoint"`
	APIKey      string          `json:"apiKey"`
	Protocol    appcfg.Protocol `json:"protocol,omitempty"`
	Model       string          `json:"model,omitempty"`
	FastModel   string          `json:"fastModel,omitempty"`
	HaikuModel  string          `json:"haikuModel,omitempty"`
	SonnetModel string          `json:"sonnetModel,omitempty"`
	OpusModel   string          `json:"opusModel,omitempty"`
	Group       string          `json:"group,omitempty"`
	UsageURL    string          `json:"usageUrl,omitempty"`
	Notes       string          `json:"notes,omitempty"`
	RawConfig   string          `json:"rawConfig,omitempty"`
}

var usageURLRegex = regexp.MustCompile(`url\s*:\s*["'](https?://[^"']+)["']`)

// ParseImportURI 解析 agentdeck://v1/import?... 与兼容的 ccswitch://v1/import?... 一键导入链接
func ParseImportURI(raw string) (ImportPayload, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ImportPayload{}, errors.New("import URI is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ImportPayload{}, fmt.Errorf("invalid import URI: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != ProtocolScheme && scheme != "ccswitch" {
		return ImportPayload{}, fmt.Errorf("unsupported import URI scheme %q (expected agentdeck:// or ccswitch://)", scheme)
	}

	q := u.Query()
	appName := normalizeImportApp(q.Get("app"))
	if appName == "" {
		appName = "claude"
	}

	rawEndpoint := strings.TrimSpace(q.Get("endpoint"))
	if rawEndpoint == "" {
		rawEndpoint = strings.TrimSpace(q.Get("baseUrl"))
	}
	if rawEndpoint == "" {
		rawEndpoint = strings.TrimSpace(q.Get("base_url"))
	}
	if cleanedEP := SanitizeURL(rawEndpoint); cleanedEP != "" {
		rawEndpoint = cleanedEP
	} else {
		rawEndpoint = strings.TrimRight(rawEndpoint, "/")
	}

	p := ImportPayload{
		Scheme:      scheme,
		App:         appName,
		Name:        strings.TrimSpace(q.Get("name")),
		Homepage:    SanitizeURL(q.Get("homepage")),
		Endpoint:    rawEndpoint,
		APIKey:      strings.TrimSpace(q.Get("apiKey")),
		Model:       strings.TrimSpace(q.Get("model")),
		FastModel:   strings.TrimSpace(q.Get("fastModel")),
		HaikuModel:  strings.TrimSpace(q.Get("haikuModel")),
		SonnetModel: strings.TrimSpace(q.Get("sonnetModel")),
		OpusModel:   strings.TrimSpace(q.Get("opusModel")),
		Group:       strings.TrimSpace(q.Get("group")),
		Notes:       strings.TrimSpace(q.Get("notes")),
	}
	if p.APIKey == "" {
		p.APIKey = strings.TrimSpace(q.Get("api_key"))
	}

	// 解析可选 base64 编码的 config（如 cc-switch / llysc 导出时携带的完整模型/配置 JSON）
	if cfgB64 := strings.TrimSpace(q.Get("config")); cfgB64 != "" {
		if decoded, derr := decodeBase64Flexible(cfgB64); derr == nil {
			p.RawConfig = string(decoded)
			enrichPayloadFromConfigJSON(&p, decoded)
		}
	}

	// 从 usageScript（Base64 或明文）提取余额/Key 查询端点（如 llysc 的 /relay/key-query）
	if us := strings.TrimSpace(q.Get("usageScript")); us != "" {
		scriptText := us
		if decoded, derr := decodeBase64Flexible(us); derr == nil && strings.Contains(string(decoded), "http") {
			scriptText = string(decoded)
		}
		if m := usageURLRegex.FindStringSubmatch(scriptText); len(m) == 2 {
			p.UsageURL = strings.TrimSpace(m[1])
		}
	}
	if uurl := strings.TrimSpace(q.Get("usageUrl")); uurl != "" {
		p.UsageURL = uurl
	}

	if proto := strings.TrimSpace(q.Get("protocol")); proto != "" {
		p.Protocol = appcfg.Protocol(proto)
	} else {
		p.Protocol = defaultProtocolForApp(p.App)
	}

	if p.Endpoint == "" && p.APIKey == "" {
		return ImportPayload{}, errors.New("import URI contains neither endpoint nor apiKey")
	}
	if p.Endpoint != "" && !strings.HasPrefix(p.Endpoint, "http://") && !strings.HasPrefix(p.Endpoint, "https://") {
		return ImportPayload{}, fmt.Errorf("invalid endpoint URL %q", p.Endpoint)
	}
	if p.Name == "" && p.Endpoint != "" {
		p.Name = NormalizeRootDomain(p.Endpoint)
	}
	return p, nil
}

// BuildAgentDeckImportURI 构造标准 agentdeck://v1/import?... 分享/导入链接
func BuildAgentDeckImportURI(p ImportPayload) string {
	q := url.Values{}
	q.Set("resource", "provider")
	if p.App != "" {
		q.Set("app", normalizeImportApp(p.App))
	}
	if p.Name != "" {
		q.Set("name", p.Name)
	}
	if p.Homepage != "" {
		q.Set("homepage", SanitizeURL(p.Homepage))
	}
	if p.Endpoint != "" {
		q.Set("endpoint", strings.TrimRight(strings.TrimSpace(p.Endpoint), "/"))
	}
	if p.APIKey != "" {
		q.Set("apiKey", strings.TrimSpace(p.APIKey))
	}
	if p.Model != "" {
		q.Set("model", strings.TrimSpace(p.Model))
	}
	if p.FastModel != "" {
		q.Set("fastModel", strings.TrimSpace(p.FastModel))
	}
	if p.HaikuModel != "" {
		q.Set("haikuModel", strings.TrimSpace(p.HaikuModel))
	}
	if p.SonnetModel != "" {
		q.Set("sonnetModel", strings.TrimSpace(p.SonnetModel))
	}
	if p.OpusModel != "" {
		q.Set("opusModel", strings.TrimSpace(p.OpusModel))
	}
	if p.Group != "" {
		q.Set("group", strings.TrimSpace(p.Group))
	}
	if proto := strings.TrimSpace(string(p.Protocol)); proto != "" {
		q.Set("protocol", proto)
	}
	if usageURL := strings.TrimSpace(p.UsageURL); usageURL != "" {
		if cleaned := SanitizeURL(usageURL); cleaned != "" {
			q.Set("usageUrl", cleaned)
		} else {
			q.Set("usageUrl", strings.TrimRight(usageURL, "/"))
		}
	}
	if p.Notes != "" {
		q.Set("notes", strings.TrimSpace(p.Notes))
	}
	return ProtocolScheme + "://v1/import?" + q.Encode()
}

// FindImportURIInArgs 从命令行参数列表中提取首个 agentdeck:// 或 ccswitch:// 导入链接
func FindImportURIInArgs(args []string) string {
	for _, arg := range args {
		s := strings.TrimSpace(arg)
		low := strings.ToLower(s)
		if strings.HasPrefix(low, ProtocolScheme+"://") || strings.HasPrefix(low, "ccswitch://") {
			return s
		}
	}
	return ""
}

func normalizeImportApp(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "claude", "claude_code", "claudecode", "cc":
		return "claude"
	case "claude_desktop", "claudedesktop", "claude-desktop":
		return "claude_desktop"
	case "codex", "codex_cli", "codex-cli":
		return "codex"
	case "codex_desktop", "codex_app", "codex-app":
		return "codex_desktop"
	case "gemini", "gemini_cli", "gemini-cli":
		return "gemini"
	case "grok", "grokbuild", "grok_build", "grok-build":
		return "grokbuild"
	case "opencode", "open_code":
		return "opencode"
	case "universal", "all":
		return "universal"
	default:
		return s
	}
}

func defaultProtocolForApp(app string) appcfg.Protocol {
	switch app {
	case "claude", "claude_desktop":
		return appcfg.ProtocolAnthropicMessages
	case "codex", "codex_desktop":
		return appcfg.ProtocolOpenAIResponses
	case "gemini":
		return appcfg.ProtocolGemini
	case "grokbuild":
		return appcfg.ProtocolGrokResponses
	default:
		return appcfg.ProtocolOpenAIChat
	}
}

func decodeBase64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64 payload")
}

func enrichPayloadFromConfigJSON(p *ImportPayload, raw []byte) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}
	readStr := func(m map[string]any, keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if envMap, ok := obj["env"].(map[string]any); ok {
		if p.Endpoint == "" {
			p.Endpoint = strings.TrimRight(readStr(envMap, "ANTHROPIC_BASE_URL", "GOOGLE_GEMINI_BASE_URL", "OPENAI_BASE_URL"), "/")
		}
		if p.APIKey == "" {
			p.APIKey = readStr(envMap, "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY")
		}
		if p.Model == "" {
			p.Model = readStr(envMap, "ANTHROPIC_MODEL", "GEMINI_MODEL")
		}
		if p.HaikuModel == "" {
			p.HaikuModel = readStr(envMap, "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_SMALL_FAST_MODEL")
		}
		if p.SonnetModel == "" {
			p.SonnetModel = readStr(envMap, "ANTHROPIC_DEFAULT_SONNET_MODEL")
		}
		if p.OpusModel == "" {
			p.OpusModel = readStr(envMap, "ANTHROPIC_DEFAULT_OPUS_MODEL")
		}
	}
	if p.Model == "" {
		p.Model = readStr(obj, "model")
	}
	if p.Endpoint == "" {
		p.Endpoint = strings.TrimRight(readStr(obj, "base_url", "baseUrl", "inferenceGatewayBaseUrl"), "/")
	}
	if p.APIKey == "" {
		p.APIKey = readStr(obj, "api_key", "apiKey", "OPENAI_API_KEY", "inferenceGatewayApiKey")
	}
}
