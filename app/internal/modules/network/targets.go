package netcheck

import (
	"net/url"
	"strings"

	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/agents"
)

// LocalizedTargetName 按当前活跃语言返回探测目标展示名
func LocalizedTargetName(t ProbeTarget) string {
	if t.ID == "" {
		return t.Name
	}
	return i18n.Lookup("t_net_target_"+strings.ReplaceAll(t.ID, "-", "_")+"_name", t.Name)
}

// LocalizedTargetDesc 按当前活跃语言返回探测目标说明
func LocalizedTargetDesc(t ProbeTarget) string {
	if t.ID == "" {
		return t.Description
	}
	return i18n.Lookup("t_net_target_"+strings.ReplaceAll(t.ID, "-", "_")+"_desc", t.Description)
}

func coreTarget(id, fallbackName string, cat Category, targetURL string, preferGET bool, fallbackDesc string) ProbeTarget {
	keyID := strings.ReplaceAll(id, "-", "_")
	return ProbeTarget{
		ID:          id,
		Name:        i18n.Lookup("t_net_target_"+keyID+"_name", fallbackName),
		Category:    cat,
		URL:         targetURL,
		PreferGET:   preferGET,
		Description: i18n.Lookup("t_net_target_"+keyID+"_desc", fallbackDesc),
	}
}

// BuiltinCoreTargets 返回各界网络分层基线目标（国内、国际、包源镜像、AI 模型 API）
func BuiltinCoreTargets() []ProbeTarget {
	return []ProbeTarget{
		// 中国大陆基础网络
		coreTarget("dom-baidu", "Baidu", CatDomestic, "https://www.baidu.com", false, "China mainland baseline connectivity"),
		coreTarget("dom-aliyun", "Alibaba Cloud", CatDomestic, "https://www.aliyun.com", false, "Domestic cloud and backbone connectivity"),
		coreTarget("dom-qq", "Tencent", CatDomestic, "https://www.qq.com", false, "Mainstream domestic internet node connectivity"),
		coreTarget("dom-tuna", "Tsinghua TUNA Mirror", CatDomestic, "https://mirrors.tuna.tsinghua.edu.cn", false, "Domestic open-source and system software mirror"),

		// 国际互联网与云基础
		coreTarget("glb-cf", "Cloudflare", CatGlobal, "https://www.cloudflare.com/cdn-cgi/trace", true, "Global Anycast CDN edge node and exit probe"),
		coreTarget("glb-google", "Google", CatGlobal, "https://www.google.com/generate_204", true, "Standard global HTTP 204 connectivity probe"),
		coreTarget("glb-ms", "Microsoft", CatGlobal, "https://www.microsoft.com", false, "Windows Update, WinGet, and Microsoft cloud baseline"),
		coreTarget("glb-github", "GitHub", CatGlobal, "https://github.com", false, "Source repositories, release downloads, and install scripts"),
		coreTarget("glb-gh-api", "GitHub API", CatGlobal, "https://api.github.com", false, "GitHub CLI, release check, and plugin update API"),

		// 开发者包源与工具镜像
		coreTarget("reg-npm", "npm Official Registry", CatRegistry, "https://registry.npmjs.org", false, "Required for installing Codex, Gemini, OpenCode, Copilot CLIs"),
		coreTarget("reg-npmmirror", "Alibaba npmmirror", CatRegistry, "https://registry.npmmirror.com", false, "High-speed domestic npm mirror in China"),
		coreTarget("reg-pypi", "PyPI Official", CatRegistry, "https://pypi.org/simple/", false, "Package index for Aider and Python MCP tools"),
		coreTarget("reg-crates", "crates.io", CatRegistry, "https://crates.io", false, "Rust Cargo package registry"),
		coreTarget("reg-gh-raw", "GitHub Raw", CatRegistry, "https://raw.githubusercontent.com", false, "Direct host for one-line install scripts and config files"),

		// AI 模型 API 端点
		coreTarget("api-openai", "OpenAI API", CatAIAPI, "https://api.openai.com/v1/models", false, "Codex CLI and OpenAI Responses / Chat API"),
		coreTarget("api-anthropic", "Anthropic API", CatAIAPI, "https://api.anthropic.com", false, "Claude Code and Claude Messages API"),
		coreTarget("api-gemini", "Google Gemini API", CatAIAPI, "https://generativelanguage.googleapis.com", false, "Gemini CLI and Google Generative Language API"),
		coreTarget("api-xai", "xAI Grok API", CatAIAPI, "https://api.x.ai/v1", false, "Grok Build and xAI Responses API"),
		coreTarget("api-deepseek", "DeepSeek API", CatAIAPI, "https://api.deepseek.com", false, "DeepSeek official model inference API"),
		coreTarget("api-moonshot", "Moonshot (Kimi) API", CatAIAPI, "https://api.moonshot.cn", false, "Moonshot Kimi official API endpoint"),
		coreTarget("api-zhipu", "Zhipu BigModel API", CatAIAPI, "https://open.bigmodel.cn", false, "Zhipu GLM and ZCode official API endpoint"),
		coreTarget("api-openrouter", "OpenRouter API", CatAIAPI, "https://openrouter.ai/api/v1", false, "Multi-model aggregation routing API"),
	}
}

// AgentSiteTargets 从注册表动态构建全部支持 Agent 的官网探测列表
func AgentSiteTargets(catalog []registry.AgentSpec) []ProbeTarget {
	out := make([]ProbeTarget, 0, len(catalog))
	for _, spec := range catalog {
		u := strings.TrimSpace(spec.Homepage)
		if u == "" {
			continue
		}
		out = append(out, ProbeTarget{
			ID:          "agent:" + spec.ID,
			Name:        spec.Name,
			Category:    CatAgentSite,
			URL:         u,
			AgentID:     spec.ID,
			Description: i18n.Tf("t_net_target_agent_site_desc", i18n.Args{"name": spec.Name, "vendor": spec.Vendor, "category": spec.Category}),
		})
	}
	return out
}

// BuiltinTargets 返回完整的分层网络检查目标（核心各界网络 + 全部支持 Agent 官网）
func BuiltinTargets(catalog []registry.AgentSpec) []ProbeTarget {
	core := BuiltinCoreTargets()
	agents := AgentSiteTargets(catalog)
	out := make([]ProbeTarget, 0, len(core)+len(agents))
	out = append(out, core...)
	out = append(out, agents...)
	return out
}

// NormalizeUserTarget 将用户输入的自定义域名或 URL 规范化为合法 ProbeTarget
func NormalizeUserTarget(raw string) (ProbeTarget, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ProbeTarget{}, i18n.NewError("t_err_net_empty_target", "Please enter a domain or URL to test", nil, nil)
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || strings.TrimSpace(u.Host) == "" {
		return ProbeTarget{}, i18n.NewError("t_err_net_invalid_url", "Invalid URL format: {url}", i18n.Args{"url": RedactURLForSnapshot(raw)}, nil)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ProbeTarget{}, i18n.NewError("t_err_net_invalid_scheme", "Only http and https protocols are supported", nil, nil)
	}
	return ProbeTarget{
		ID:          "custom:" + strings.ToLower(u.Host),
		Name:        u.Host,
		Category:    CatCustom,
		URL:         u.String(),
		Description: i18n.T("t_net_target_custom_desc"),
	}, nil
}
