package relaydir

import (
	"net"
	"net/url"
	"sort"
	"strings"

	"agent_deck/internal/core/config"
)

// trackingQueryParams 为采集和导入时强制剥离的第三方返佣与追踪参数
var trackingQueryParams = map[string]bool{
	"aff":          true,
	"ref":          true,
	"referral":     true,
	"invite":       true,
	"invitecode":   true,
	"invite_code":  true,
	"code":         true,
	"r":            true,
	"ch":           true,
	"channel":      true,
	"promo":        true,
	"track_id":     true,
	"from":         true,
	"ytag":         true,
	"source":       true,
	"utm_source":   true,
	"utm_medium":   true,
	"utm_campaign": true,
	"utm_content":  true,
	"utm_term":     true,
}

// excludedNonLLMDomains 排除住宅代理 IP、指纹浏览器、CDN、社交/收号广告等非 LLM API 站点
var excludedNonLLMDomains = map[string]bool{
	"bestproxy.com":    true,
	"swiftproxy.net":   true,
	"colaproxy.com":    true,
	"rapidproxy.io":    true,
	"iproyal.com":      true,
	"brightdata.com":   true,
	"oxylabs.io":       true,
	"smartproxy.com":   true,
	"decodo.com":       true,
	"roxybrowser.com":  true,
	"adspower.com":     true,
	"bitbrowser.cn":    true,
	"hubstudio.cn":     true,
	"multilogin.com":   true,
	"veilx.io":         true,
	"axisnow.io":       true,
	"t.me":             true,
	"x.com":            true,
	"twitter.com":      true,
	"discord.gg":       true,
	"qm.qq.com":        true,
	"jq.qq.com":        true,
	"github.com":       true,
	"youtube.com":      true,
	"youtu.be":         true,
	"bilibili.com":     true,
	"shields.io":       true,
	"trendshift.io":    true,
	"star-history.com": true,
	"jetbrains.com":    true,
	"postgresql.org":   true,
	"redis.io":         true,
	"vuejs.org":        true,
	"nodejs.org":       true,
	"golang.org":       true,
	"go.dev":           true,
	"docker.com":       true,
	"npmjs.com":        true,
	"ccswitch.io":      true,
	"router-for.me":    true,
	"sub2api.org":      true,
	"newapi.ai":        true,
	"cherry-ai.com":    true,
	"cherryai.com":     true,
}

// brandDomainAliases 将同一品牌的多个 TLD / 镜像域归并到同一规范 ID
var brandDomainAliases = map[string]string{
	"packyapi.ai":            "packycode",
	"packyapi.com":           "packycode",
	"packycode.com":          "packycode",
	"api.fan":                "packycode",
	"aigocode.net":           "aigocode",
	"aigocode.dev":           "aigocode",
	"dmxapi.cn":              "dmxapi",
	"dmxapi.com":             "dmxapi",
	"sudocode.chat":          "sudocode",
	"sudocode.us":            "sudocode",
	"alltokens.cc":           "alltokens",
	"alltokens.si":           "alltokens",
	"siliconflow.cn":         "siliconflow",
	"siliconflow.com":        "siliconflow",
	"moonshot.cn":            "kimi_coding",
	"moonshot.ai":            "kimi_coding",
	"kimi.com":               "kimi_coding",
	"kimi.ai":                "kimi_coding",
	"bigmodel.cn":            "zhipu_glm",
	"z.ai":                   "zhipu_glm",
	"minimax.cn":             "minimax",
	"minimaxi.com":           "minimax",
	"minimax.io":             "minimax",
	"stepfun.com":            "stepfun",
	"stepfun.ai":             "stepfun",
	"claudecn.ai":            "claudecn",
	"claudecn.top":           "claudecn",
	"runapi.host":            "runapi",
	"runapi.co":              "runapi",
	"302.ai":                 "302_ai",
	"302ai.com":              "302_ai",
	"yunwu.ai":               "yunwu_ai",
	"yunwuai.cc":             "yunwu_ai",
	"closeai-asia.com":       "closeai",
	"openai-proxy.org":       "closeai",
	"itssx.com":              "nexus_llysc",
	"compshare.cn":           "compshare",
	"modelverse.cn":          "compshare",
	"qiniu.com":              "qiniu_ai",
	"qnaigc.com":             "qiniu_ai",
	"dashscope.aliyuncs.com": "aliyun_bailian",
	"qianwenai.com":          "aliyun_bailian",
	"volcengine.com":         "volcengine_ark",
	"volces.com":             "volcengine_ark",
	"bytepluses.com":         "volcengine_ark",
}

// SanitizeURL 剥离第三方返佣、邀请码与统计追踪参数，输出干净透明的 URL
func SanitizeURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	u.User = nil
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			lk := strings.ToLower(strings.TrimSpace(k))
			if trackingQueryParams[lk] || strings.HasPrefix(lk, "utm_") {
				q.Del(k)
			}
		}
		u.RawQuery = q.Encode()
	}
	// 仅保留纯净注册页/官网根，清除带邀请短路径后缀的常见推广链接
	lowPath := strings.ToLower(u.Path)
	if strings.HasPrefix(lowPath, "/register") || strings.HasPrefix(lowPath, "/sign-up") ||
		strings.HasPrefix(lowPath, "/signup") || strings.HasPrefix(lowPath, "/invite/") ||
		strings.HasPrefix(lowPath, "/i/") || strings.HasPrefix(lowPath, "/r/") ||
		strings.HasPrefix(lowPath, "/s/") || strings.HasPrefix(lowPath, "/go/") {
		if u.RawQuery == "" {
			u.Path = ""
			u.Fragment = ""
		}
	}
	out := u.String()
	return strings.TrimRight(out, "/")
}

// NormalizeRootDomain 提取规范化根域名（剥离 www/api/open/cn/node-* 等常见业务子域；对 IPv4/IPv6/localhost 原样保留完整主机名）
func NormalizeRootDomain(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if isLocalOrIPHost(host) {
		return host
	}
	// 保留多层二级后缀（.com.cn / .co.uk 等）
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	// 处理三段常见后缀如 .com.cn / .net.cn / .org.cn / .edu.cn
	lastTwo := parts[len(parts)-2] + "." + parts[len(parts)-1]
	if lastTwo == "com.cn" || lastTwo == "net.cn" || lastTwo == "org.cn" || lastTwo == "co.uk" || lastTwo == "co.jp" {
		if len(parts) >= 3 {
			return strings.Join(parts[len(parts)-3:], ".")
		}
		return host
	}
	return lastTwo
}

func isLocalOrIPHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	return net.ParseIP(h) != nil
}

func nonDefaultPort(u *url.URL) string {
	p := strings.TrimSpace(u.Port())
	if p == "" {
		return ""
	}
	if (strings.EqualFold(u.Scheme, "http") && p == "80") || (strings.EqualFold(u.Scheme, "https") && p == "443") {
		return ""
	}
	return p
}

// IsExcludedNonLLMHost 判断域名是否属于应过滤的非 LLM API 站点
func IsExcludedNonLLMHost(rawURL string) bool {
	root := NormalizeRootDomain(rawURL)
	if root == "" {
		return true
	}
	return excludedNonLLMDomains[root]
}

// endpointIdentity 保留实际服务的协议、完整主机、端口和大小写敏感路由。
func endpointIdentity(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if port := nonDefaultPort(u); port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	u.Host = host
	u.User = nil
	u.Path = strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(u.Path, "/v1") {
		u.Path = strings.TrimSuffix(u.Path, "/v1")
	}
	u.RawPath, u.Fragment = "", ""
	u.RawQuery = u.Query().Encode()
	return u.String()
}

func relayEndpointURLs(entry RelayEntry) []string {
	keys := make([]string, 0, len(entry.Endpoints))
	for k := range entry.Endpoints {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys)+len(entry.EndpointCandidates))
	for _, k := range keys {
		out = append(out, entry.Endpoints[appcfg.Protocol(k)])
	}
	return append(out, entry.EndpointCandidates...)
}

// CanonicalBrandKey 为去重生成稳定的品牌归并键（优先别名表，其次根域；对本地/IP/自定义端口服务保留 host:port+path 防止不同自建实例被错误合并）
func CanonicalBrandKey(entry RelayEntry) string {
	if entry.IsTemplate {
		return "tpl:" + strings.ToLower(strings.TrimSpace(entry.ID))
	}
	endpoints := relayEndpointURLs(entry)
	if entry.UserCustom {
		for _, ep := range endpoints {
			if key := endpointIdentity(ep); key != "" {
				return "self:" + key
			}
		}
	}
	candidates := append([]string{entry.Homepage, entry.APIKeyURL}, endpoints...)
	for _, raw := range candidates {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "://") {
			s = "https://" + s
		}
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			continue
		}
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		port := nonDefaultPort(u)
		if isLocalOrIPHost(host) || port != "" {
			return "self:" + endpointIdentity(s)
		}
		root := NormalizeRootDomain(raw)
		if root == "" {
			continue
		}
		if alias, ok := brandDomainAliases[root]; ok {
			return alias
		}
		return root
	}
	id := strings.ToLower(strings.TrimSpace(entry.ID))
	if id != "" {
		return id
	}
	return strings.ToLower(strings.TrimSpace(entry.Name))
}

// MergeAndDedupe 按层级顺序合并多个中转站列表并去重（靠后权威层级可更新内置端点与默认模型，同层内合并多来源与候选线路）
func MergeAndDedupe(layers ...[]RelayEntry) []RelayEntry {
	order := make([]string, 0, 64)
	byKey := make(map[string]RelayEntry, 64)
	layerByKey := make(map[string]int, 64)

	for layerIdx, layer := range layers {
		for _, raw := range layer {
			e := cloneRelayEntry(raw)
			e.ID = strings.ToLower(strings.TrimSpace(e.ID))
			if e.Homepage != "" && !e.UserCustom {
				if clean := SanitizeURL(e.Homepage); clean != "" {
					e.Homepage = clean
				}
			}
			if e.APIKeyURL != "" && !e.UserCustom {
				if clean := SanitizeURL(e.APIKeyURL); clean != "" {
					e.APIKeyURL = clean
				}
			}
			// 过滤非 LLM 噪音站（用户手工添加与内置模板不受限）
			if !e.UserCustom && !e.IsTemplate && e.Homepage != "" && IsExcludedNonLLMHost(e.Homepage) {
				continue
			}

			key := CanonicalBrandKey(e)
			if key == "" {
				continue
			}
			prev, exists := byKey[key]
			if !exists {
				e.EndpointCandidates = dedupeStrings(e.EndpointCandidates)
				e.Sources = dedupeStrings(e.Sources)
				e.Tags = dedupeStrings(e.Tags)
				if e.CrossSourceCount < len(e.Sources) {
					e.CrossSourceCount = len(e.Sources)
				}
				byKey[key] = e
				layerByKey[key] = layerIdx
				order = append(order, key)
				continue
			}
			laterLayer := layerIdx > layerByKey[key]
			byKey[key] = mergeRelayEntry(prev, e, laterLayer)
			if laterLayer {
				layerByKey[key] = layerIdx
			}
		}
	}

	out := make([]RelayEntry, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

func mergeRelayEntry(base, incoming RelayEntry, laterLayer bool) RelayEntry {
	dst := cloneRelayEntry(base)
	// 来自更高优先级层（如在线更新层覆盖内置层、用户层覆盖全部层）且不低于原可信分层（或同 ID 精确更新）时允许覆盖迁移后的端点与默认模型
	sameID := incoming.ID != "" && dst.ID != "" && strings.EqualFold(incoming.ID, dst.ID)
	canOverride := incoming.UserCustom || (laterLayer && (sameID || incoming.Tier == "" || tierRank(incoming.Tier) <= tierRank(dst.Tier)))

	if incoming.UserCustom {
		dst.UserCustom = true
	}
	if incoming.Name != "" && (dst.Name == "" || incoming.UserCustom || (laterLayer && sameID)) {
		dst.Name = incoming.Name
	}
	if incoming.Vendor != "" && (dst.Vendor == "" || canOverride) {
		dst.Vendor = incoming.Vendor
	}
	if incoming.Description != "" && (dst.Description == "" || canOverride) {
		dst.Description = incoming.Description
	}
	if len(incoming.DescMap) > 0 {
		if dst.DescMap == nil {
			dst.DescMap = map[string]string{}
		}
		for k, v := range incoming.DescMap {
			if v != "" {
				dst.DescMap[k] = v
			}
		}
	}
	if tierRank(incoming.Tier) < tierRank(dst.Tier) || (dst.Tier == "" && incoming.Tier != "") {
		dst.Tier = incoming.Tier
	}
	if dst.Adapter == "" || dst.Adapter == AdapterGeneric || canOverride {
		if incoming.Adapter != "" && incoming.Adapter != AdapterGeneric {
			dst.Adapter = incoming.Adapter
		} else if dst.Adapter == "" && incoming.Adapter != "" {
			dst.Adapter = incoming.Adapter
		}
	}
	if incoming.Homepage != "" && (dst.Homepage == "" || canOverride) {
		dst.Homepage = incoming.Homepage
	}
	if incoming.APIKeyURL != "" && (dst.APIKeyURL == "" || canOverride) {
		dst.APIKeyURL = incoming.APIKeyURL
	}
	if incoming.ClaudeAPIKeyField != "" && (dst.ClaudeAPIKeyField == "" || canOverride) {
		dst.ClaudeAPIKeyField = incoming.ClaudeAPIKeyField
	}
	if incoming.SupportsPublicGroups != "" {
		dst.SupportsPublicGroups = incoming.SupportsPublicGroups
	}
	if incoming.SupportsKeyQuery != "" {
		dst.SupportsKeyQuery = incoming.SupportsKeyQuery
	}
	if incoming.ProbeStatus != "" {
		dst.ProbeStatus = incoming.ProbeStatus
		dst.ProbeLatencyMs = incoming.ProbeLatencyMs
		dst.LastProbeAt = incoming.LastProbeAt
	}

	// 合并协议与端点
	protoSeen := map[appcfg.Protocol]bool{}
	for _, p := range dst.Protocols {
		protoSeen[p] = true
	}
	for _, p := range incoming.Protocols {
		if !protoSeen[p] {
			dst.Protocols = append(dst.Protocols, p)
			protoSeen[p] = true
		}
	}
	if len(incoming.Endpoints) > 0 {
		if dst.Endpoints == nil {
			dst.Endpoints = map[appcfg.Protocol]string{}
		}
		for p, u := range incoming.Endpoints {
			if strings.TrimSpace(u) == "" {
				continue
			}
			if dst.Endpoints[p] == "" || canOverride {
				dst.Endpoints[p] = strings.TrimRight(strings.TrimSpace(u), "/")
			}
		}
	}
	if len(incoming.DefaultModels) > 0 {
		if dst.DefaultModels == nil {
			dst.DefaultModels = map[appcfg.Protocol]string{}
		}
		for p, m := range incoming.DefaultModels {
			if m != "" && (dst.DefaultModels[p] == "" || canOverride) {
				dst.DefaultModels[p] = m
			}
		}
	}
	if len(incoming.FastModels) > 0 {
		if dst.FastModels == nil {
			dst.FastModels = map[appcfg.Protocol]string{}
		}
		for p, m := range incoming.FastModels {
			if m != "" && (dst.FastModels[p] == "" || canOverride) {
				dst.FastModels[p] = m
			}
		}
	}

	// 合并候选测速线路、来源与标签
	cands := append([]string(nil), dst.EndpointCandidates...)
	cands = append(cands, incoming.EndpointCandidates...)
	if incoming.Homepage != "" && incoming.Homepage != dst.Homepage {
		cands = append(cands, incoming.Homepage)
	}
	dst.EndpointCandidates = dedupeStrings(cands)
	dst.Sources = dedupeStrings(append(append([]string(nil), dst.Sources...), incoming.Sources...))
	dst.Tags = dedupeStrings(append(append([]string(nil), dst.Tags...), incoming.Tags...))
	if incoming.CrossSourceCount > dst.CrossSourceCount {
		dst.CrossSourceCount = incoming.CrossSourceCount
	}
	if len(dst.Sources) > dst.CrossSourceCount {
		dst.CrossSourceCount = len(dst.Sources)
	}
	return dst
}

func tierRank(t Tier) int {
	switch t {
	case TierOfficial:
		return 1
	case TierFeaturedEcosystem:
		return 2
	case TierRelayVerified:
		return 3
	case TierCNCloud:
		return 4
	case TierCommunity:
		return 5
	default:
		return 9
	}
}

func cloneRelayEntry(src RelayEntry) RelayEntry {
	dst := src
	if len(src.DescMap) > 0 {
		dst.DescMap = make(map[string]string, len(src.DescMap))
		for k, v := range src.DescMap {
			dst.DescMap[k] = v
		}
	}
	if len(src.Protocols) > 0 {
		dst.Protocols = append([]appcfg.Protocol(nil), src.Protocols...)
	}
	if len(src.Endpoints) > 0 {
		dst.Endpoints = make(map[appcfg.Protocol]string, len(src.Endpoints))
		for k, v := range src.Endpoints {
			dst.Endpoints[k] = v
		}
	}
	if len(src.EndpointCandidates) > 0 {
		dst.EndpointCandidates = append([]string(nil), src.EndpointCandidates...)
	}
	if len(src.DefaultModels) > 0 {
		dst.DefaultModels = make(map[appcfg.Protocol]string, len(src.DefaultModels))
		for k, v := range src.DefaultModels {
			dst.DefaultModels[k] = v
		}
	}
	if len(src.FastModels) > 0 {
		dst.FastModels = make(map[appcfg.Protocol]string, len(src.FastModels))
		for k, v := range src.FastModels {
			dst.FastModels[k] = v
		}
	}
	if len(src.Sources) > 0 {
		dst.Sources = append([]string(nil), src.Sources...)
	}
	if len(src.Tags) > 0 {
		dst.Tags = append([]string(nil), src.Tags...)
	}
	return dst
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		k := strings.ToLower(strings.TrimRight(s, "/"))
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
	}
	return out
}

// sortEntriesByPreference 按层级、地域偏好、跨源置信度与名称稳定排序
func sortEntriesByPreference(entries []RelayEntry, preferCN bool, templatesTop bool) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.UserCustom != b.UserCustom {
			return a.UserCustom
		}
		if templatesTop && a.IsTemplate != b.IsTemplate {
			return a.IsTemplate
		}
		ra, rb := tierSortWeight(a.Tier, preferCN), tierSortWeight(b.Tier, preferCN)
		if ra != rb {
			return ra < rb
		}
		// 同层内按地域亲和度排序
		ga, gb := regionWeight(a.Region, preferCN), regionWeight(b.Region, preferCN)
		if ga != gb {
			return ga < gb
		}
		if a.CrossSourceCount != b.CrossSourceCount {
			return a.CrossSourceCount > b.CrossSourceCount
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
}

func tierSortWeight(t Tier, preferCN bool) int {
	if preferCN {
		switch t {
		case TierFeaturedEcosystem:
			return 1
		case TierRelayVerified:
			return 2
		case TierCNCloud:
			return 3
		case TierOfficial:
			return 4
		case TierCommunity:
			return 5
		default:
			return 9
		}
	}
	switch t {
	case TierOfficial:
		return 1
	case TierRelayVerified:
		return 2
	case TierFeaturedEcosystem:
		return 3
	case TierCNCloud:
		return 4
	case TierCommunity:
		return 5
	default:
		return 9
	}
}

func regionWeight(region string, preferCN bool) int {
	if preferCN {
		switch region {
		case "cn_direct":
			return 1
		case "cn_and_global":
			return 2
		case "global":
			return 3
		default:
			return 4
		}
	}
	switch region {
	case "global":
		return 1
	case "cn_and_global":
		return 2
	case "cn_direct":
		return 3
	default:
		return 4
	}
}
