package netcheck

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/drivers/sysnet"
	"golang.org/x/net/html"
)

// CNSendStatus 描述单个 IP 或代理出口的“送中（被误判为中国大陆）”与归属漂移结论
type CNSendStatus string

const (
	CNSendPending    CNSendStatus = "pending"
	CNSendRunning    CNSendStatus = "running"
	CNSendClean      CNSendStatus = "clean"           // 正常海外（多源一致或同出口实测未送中）
	CNSendConfirmed  CNSendStatus = "sent_cn"         // 已确认送中（服务自身的同 IP 证据与 CN 归属同时成立）
	CNSendSuspected  CNSendStatus = "suspected_cn"    // 疑似送中（当前通道 Google/YouTube 判 CN 或两者含 CN 冲突，但无法排除规则分流/动态出口）
	CNSendGeoCN      CNSendStatus = "geo_cn_drift"    // IP 库含 CN（海外注册/归属但部分第三方 GeoIP 判 CN）
	CNSendBroadcast  CNSendStatus = "broadcast_drift" // 广播/跨区漂移（非 CN，RIR 注册地与定位地或各库不一致）
	CNSendNativeCN   CNSendStatus = "native_cn"       // 中国大陆原生 IP（非送中）
	CNSendPrivate    CNSendStatus = "private"         // 内网/保留/组播/文档/Fake-IP
	CNSendUnverified CNSendStatus = "unverified"      // 探测失败、单源不足、多出口分裂或触发风控无法验证
)

// IPAuditInputKind 标识批量体检输入条目的来源类型
type IPAuditInputKind string

const (
	IPAuditKindIP          IPAuditInputKind = "ip"
	IPAuditKindProxy       IPAuditInputKind = "proxy"
	IPAuditKindDomain      IPAuditInputKind = "domain"
	IPAuditKindCurrentExit IPAuditInputKind = "current_exit"
)

// MaxBatchIPAuditTargets 限制单次批量 IP 体检最大条目数，避免误贴大文件导致资源放大
const MaxBatchIPAuditTargets = 200

// IPAuditInput 描述规范化后的单条体检输入
type IPAuditInput struct {
	ID            string           `json:"id"`
	Kind          IPAuditInputKind `json:"kind"`
	DisplayTarget string           `json:"displayTarget"`   // 展示用安全目标（已脱敏凭据、查询参数与片段）
	Target        string           `json:"target"`          // IP 或域名（代理模式下为脱敏地址）
	Label         string           `json:"label,omitempty"` // 已脱敏的用户备注
	RawProxy      string           `json:"-"`               // 仅内存瞬时连接用，严禁序列化或展示
}

// IPAuditParseSummary 统计批量输入解析结果
type IPAuditParseSummary struct {
	Total       int
	IPCount     int
	ProxyCount  int
	DomainCount int
	Duplicates  int
	Invalid     int
	Truncated   int
}

// GeoSourceVerdict 记录单一情报源（YouTube/Google/Cloudflare/IPWhois/IPinfo/IP.SB/RDAP）的独立判定结果
type GeoSourceVerdict struct {
	Source      string `json:"source"`
	Label       string `json:"label"`
	CountryCode string `json:"countryCode,omitempty"`
	Country     string `json:"country,omitempty"`
	City        string `json:"city,omitempty"`
	ASN         string `json:"asn,omitempty"`
	Org         string `json:"org,omitempty"`
	RIR         string `json:"rir,omitempty"`
	Anycast     bool   `json:"anycast,omitempty"`
	LiveProbe   bool   `json:"liveProbe,omitempty"`
	Challenge   bool   `json:"challenge,omitempty"`
	Available   *bool  `json:"available,omitempty"`
	Error       string `json:"error,omitempty"`
}

// probeRouteObservation 记录单次实测请求的实际代理/直连路由观测
type probeRouteObservation struct {
	Attempted bool
	Decided   bool
	UsedProxy bool
	Mixed     bool
	ProxyURL  string
	TargetURL string
}

// GoogleExitProbeResult 记录通过当前出口或代理实测 Google 主站与 YouTube 内部归属的独立结果
type GoogleExitProbeResult struct {
	YouTubeGL        string `json:"youtubeGl,omitempty"`        // YouTube INNERTUBE_CONTEXT_GL
	YouTubePremiumOK *bool  `json:"youtubePremiumOk,omitempty"` // nil=未验证, true=有明确订阅页证据, false=明确不可用
	GoogleRegion     string `json:"googleRegion,omitempty"`     // Google 主站识别地区码（仅明确信号，绝不借用 YouTube）
	GoogleCaptcha    bool   `json:"googleCaptcha,omitempty"`    // 是否触发 Google / YouTube 人机验证风控
	GoogleStatusCode int    `json:"googleStatusCode,omitempty"`
	YouTubeStatus    int    `json:"youtubeStatus,omitempty"`
	Error            string `json:"error,omitempty"`

	// 与地区信号来自同一服务的客户端地址。当前网页不提供该证据，不能用回显站或代理主机替代。
	ytObservedIP, gObservedIP netip.Addr
	ytRoute                   probeRouteObservation
	gRoute                    probeRouteObservation
}

// CNSendEvidence 汇总送中判定所需的全部独立证据维度，确保判定逻辑显式、可审计、零隐式假设
type CNSendEvidence struct {
	IP             string
	LiveMode       bool
	SameExitProven bool // 仅允许归属服务自身核验过客户端地址的实测证据
	ExitSplit      bool // 双回显明确观测到不同出口 IP（规则分流/动态轮换/双栈混用）
	RouteSplit     bool // 出口探测与 Google/YouTube 实际走了不同代理/直连路由（如命中 NO_PROXY/ProxyOverride 例外）
	Sources        []GeoSourceVerdict
	Google         GoogleExitProbeResult
}

// IPAuditResult 描述单条 IP / 域名 / 代理出口的送中识别与多源归属体检结果
type IPAuditResult struct {
	Input             IPAuditInput       `json:"input"`
	Status            CNSendStatus       `json:"status"`
	ReasonCode        string             `json:"reasonCode,omitempty"`
	LiveMode          bool               `json:"liveMode"`
	SameExitProven    bool               `json:"sameExitProven,omitempty"`
	ExitSplit         bool               `json:"exitSplit,omitempty"`
	ResolvedIP        string             `json:"resolvedIp,omitempty"`
	AltExitIP         string             `json:"altExitIp,omitempty"`
	ConsensusCountry  string             `json:"consensusCountry,omitempty"`
	RIR               string             `json:"rir,omitempty"`
	RIRCountry        string             `json:"rirCountry,omitempty"`
	City              string             `json:"city,omitempty"`
	ASN               string             `json:"asn,omitempty"`
	Org               string             `json:"org,omitempty"`
	ISP               string             `json:"isp,omitempty"`
	RouteTag          string             `json:"routeTag,omitempty"`
	NetworkType       string             `json:"networkType,omitempty"`
	Anycast           bool               `json:"anycast,omitempty"`
	Colo              string             `json:"colo,omitempty"`
	YouTubeRegionCode string             `json:"youtubeRegionCode,omitempty"`
	GoogleRegionCode  string             `json:"googleRegionCode,omitempty"`
	YouTubePremiumOK  *bool              `json:"youtubePremiumOk,omitempty"`
	GoogleCaptcha     bool               `json:"googleCaptcha,omitempty"`
	Sources           []GeoSourceVerdict `json:"sources,omitempty"`
	LatencyMs         int64              `json:"latencyMs,omitempty"`
	ErrorCode         string             `json:"errorCode,omitempty"`
	CheckedAt         time.Time          `json:"checkedAt"`
}

// IPAuditProgress 用于批量体检并发期间流式回传进度（按 Input.ID 对齐，不依赖可变切片下标）
type IPAuditProgress struct {
	Done   int
	Total  int
	Index  int
	Latest IPAuditResult
}

// IPAuditSummary 汇总一批 IP 体检结果的各状态分布
type IPAuditSummary struct {
	Total      int
	Running    int
	SentCN     int
	Suspected  int
	GeoCN      int
	Broadcast  int
	Clean      int
	NativeCN   int
	Private    int
	Unverified int
}

// IPAuditEndpoints 控制多源 GeoIP/RDAP、DoH 与 Google/YouTube 探针端点（支持单元测试离线注入）
type IPAuditEndpoints struct {
	CFTraceURL        string
	FallbackIPURL     string
	YouTubePremiumURL string
	GoogleCheckURL    string
	IPWhoisFmt        string
	IPInfoFmt         string
	IPSBFmt           string
	RDAPFmt           string
	DoHURL            string
}

func defaultIPAuditEndpoints() IPAuditEndpoints {
	return IPAuditEndpoints{
		CFTraceURL:        "https://www.cloudflare.com/cdn-cgi/trace",
		FallbackIPURL:     "https://api.ip.sb/ip",
		YouTubePremiumURL: "https://www.youtube.com/premium",
		GoogleCheckURL:    "https://www.google.com/",
		IPWhoisFmt:        "https://ipwho.is/%s",
		IPInfoFmt:         "https://ipinfo.io/%s/json",
		IPSBFmt:           "https://api.ip.sb/geoip/%s",
		RDAPFmt:           "https://rdap.org/ip/%s",
		DoHURL:            "https://cloudflare-dns.com/dns-query",
	}
}

func (e IPAuditEndpoints) isEmpty() bool {
	return strings.TrimSpace(e.CFTraceURL) == "" &&
		strings.TrimSpace(e.FallbackIPURL) == "" &&
		strings.TrimSpace(e.YouTubePremiumURL) == "" &&
		strings.TrimSpace(e.GoogleCheckURL) == "" &&
		strings.TrimSpace(e.IPWhoisFmt) == "" &&
		strings.TrimSpace(e.IPInfoFmt) == "" &&
		strings.TrimSpace(e.IPSBFmt) == "" &&
		strings.TrimSpace(e.RDAPFmt) == "" &&
		strings.TrimSpace(e.DoHURL) == ""
}

// resolveFor 在真实生产客户端（hasCustomClient==false）下补全默认公网 HTTPS 端点；
// 在注入了隔离测试客户端（hasCustomClient==true）时仅使用显式配置的端点，严禁测试静默访问真实公网。
func (e IPAuditEndpoints) resolveFor(hasCustomClient bool) IPAuditEndpoints {
	if hasCustomClient {
		return e
	}
	def := defaultIPAuditEndpoints()
	if strings.TrimSpace(e.CFTraceURL) == "" {
		e.CFTraceURL = def.CFTraceURL
	}
	if strings.TrimSpace(e.FallbackIPURL) == "" {
		e.FallbackIPURL = def.FallbackIPURL
	}
	if strings.TrimSpace(e.YouTubePremiumURL) == "" {
		e.YouTubePremiumURL = def.YouTubePremiumURL
	}
	if strings.TrimSpace(e.GoogleCheckURL) == "" {
		e.GoogleCheckURL = def.GoogleCheckURL
	}
	if strings.TrimSpace(e.IPWhoisFmt) == "" {
		e.IPWhoisFmt = def.IPWhoisFmt
	}
	if strings.TrimSpace(e.IPInfoFmt) == "" {
		e.IPInfoFmt = def.IPInfoFmt
	}
	if strings.TrimSpace(e.IPSBFmt) == "" {
		e.IPSBFmt = def.IPSBFmt
	}
	if strings.TrimSpace(e.RDAPFmt) == "" {
		e.RDAPFmt = def.RDAPFmt
	}
	if strings.TrimSpace(e.DoHURL) == "" {
		e.DoHURL = def.DoHURL
	}
	return e
}

// IPAuditOptions 控制单次与批量 IP 送中体检参数
type IPAuditOptions struct {
	AutoProxy        *AutoProxySnapshot `json:"-"`
	Mode             ProxyMode
	CustomProxy      string
	NoProxy          string
	SysOverride      string
	Timeout          time.Duration
	Concurrency      int
	Endpoints        IPAuditEndpoints
	TUNActive        bool // 若调用方已明确观测到 TUN 可置 true；默认由 AdaptersFunc 实时探测以区分“无 TUN”与“未知”
	AdaptersFunc     func() ([]sysnet.LocalAdapterInfo, error)
	Client           *http.Client // 可选覆盖默认通道 HTTP 客户端（用于隔离测试）
	ProxyClientBuild func(proxyURL string, timeout time.Duration) (*http.Client, error)
	LookupIPFunc     func(ctx context.Context, host string) ([]net.IP, error)
}

var (
	ytInnertubeGLRe = regexp.MustCompile(`\\?"INNERTUBE_CONTEXT_GL\\?"\s*:\s*\\?"([A-Z]{2})\\?"`)
	domainLabelRe   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$`)
	anyURLSchemeRe  = regexp.MustCompile(`(?i)\b(?:https?|socks5h?)://[^\s"<>]+`)
	ipv4InTextRe    = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	bracketedIPv6Re = regexp.MustCompile(`\[([0-9a-fA-F:.]+)\]`)
	ipv6CandidateRe = regexp.MustCompile(`[0-9a-fA-F:.]{2,}`)
	commonWebPorts  = map[string]bool{"80": true, "443": true, "22": true, "53": true}
)

// SanitizeAuditURL 剥离 URL（含省略协议头的代理串）中的认证凭据（userinfo）、查询参数（?query）与片段（#fragment），防止密码或 token 泄露
func SanitizeAuditURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return SanitizeAuditLabel(s)
	}
	if !strings.Contains(s, "://") {
		// 兼容省略协议头的代理写法，如 alice:ExamplePassword@proxy.example.com:8080?token=1#frag
		if strings.ContainsAny(s, "@?#") {
			if u, err := url.Parse("http://" + s); err == nil && u.Host != "" {
				u.User = nil
				u.RawQuery = ""
				u.ForceQuery = false
				u.Fragment = ""
				u.RawFragment = ""
				if u.Path != "" && u.Path != "/" {
					return u.Host + u.Path
				}
				return u.Host
			}
			// 兜底：密码中含特殊字符导致 url.Parse 失败时，严格剥离最后一个 @ 之前内容及 ?# 后缀
			clean := s
			if at := strings.LastIndex(clean, "@"); at >= 0 {
				clean = clean[at+1:]
			}
			if idx := strings.IndexAny(clean, "?#"); idx >= 0 {
				clean = clean[:idx]
			}
			return clean
		}
		return RedactEmbeddedCredentials(s)
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		s = RedactEmbeddedCredentials(s)
		// 兜底处理非标准字符导致正则未匹配的 scheme://user:pass@host
		if idx := strings.Index(s, "://"); idx >= 0 {
			rest := s[idx+3:]
			if at := strings.LastIndex(rest, "@"); at >= 0 {
				slash := strings.IndexAny(rest, "/?#")
				if slash < 0 || at < slash {
					s = s[:idx+3] + rest[at+1:]
				}
			}
		}
		if idx := strings.IndexAny(s, "?#"); idx >= 0 {
			s = s[:idx]
		}
		return s
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// SanitizeAuditLabel 对备注文本中的任意带协议或无协议头凭据 URL 剥离凭据、查询参数与片段，防止凭据误落入备注后明文展示或导出
func SanitizeAuditLabel(raw string) string {
	return redactAuditText(strings.TrimSpace(raw))
}

func redactAuditText(s string) string {
	if s == "" {
		return ""
	}
	s = anyURLSchemeRe.ReplaceAllStringFunc(s, func(match string) string {
		return SanitizeAuditURL(match)
	})
	s = RedactEmbeddedCredentials(s)
	return redactSchemelessCredentials(s)
}

func redactSchemelessCredentials(s string) string {
	if !strings.Contains(s, "@") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] != ' ' && s[j] != '\t' && s[j] != '\r' && s[j] != '\n' {
			j++
		}
		tok := s[i:j]
		if strings.Contains(tok, "@") && !strings.Contains(tok, "://") {
			if cleaned, ok := stripSchemelessCredToken(tok); ok {
				b.WriteString(cleaned)
			} else {
				b.WriteString(tok)
			}
		} else {
			b.WriteString(tok)
		}
		i = j
	}
	return b.String()
}

func stripSchemelessCredToken(tok string) (string, bool) {
	// 允许包裹在 key=alice:pw@host:8080 等键值前缀后
	prefix := ""
	cand := tok
	if eq := strings.IndexByte(cand, '='); eq >= 0 && eq < strings.IndexByte(cand, ':') && eq < strings.LastIndexByte(cand, '@') {
		prefix = cand[:eq+1]
		cand = cand[eq+1:]
	}
	at := strings.LastIndexByte(cand, '@')
	if at <= 0 || at >= len(cand)-1 {
		return tok, false
	}
	userPart := cand[:at]
	hostPart := cand[at+1:]
	if idx := strings.IndexAny(hostPart, "/?#"); idx >= 0 {
		hostPart = hostPart[:idx]
	}
	hostPart = strings.TrimRight(hostPart, ",;)]}\"'")
	if hostPart == "" {
		return tok, false
	}
	// 判断是否为代理/主机凭据：含 user:pass@ 或 host 含 :port / IP / [ipv6]
	hasPass := strings.Contains(userPart, ":")
	_, port, splitErr := net.SplitHostPort(hostPart)
	hasHostPort := splitErr == nil && port != ""
	isIPHost := net.ParseIP(strings.Trim(hostPart, "[]")) != nil
	if !hasPass && !hasHostPort && !isIPHost {
		return tok, false
	}
	return prefix + SanitizeAuditURL(cand), true
}

// MaskIPsInText 在隐私打码模式下对文本中的全部 IPv4 及 IPv6（含方括号、键值内嵌、URL 内嵌形态）打码
func MaskIPsInText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return raw
	}
	// 1. 先处理方括号包裹的 IPv6（如 节点=[2001:db8::1234]:8080、https://[2001:db8::1234]:443）
	s := bracketedIPv6Re.ReplaceAllStringFunc(raw, func(m string) string {
		inner := m[1 : len(m)-1]
		if addr, err := netip.ParseAddr(inner); err == nil && addr.Is6() {
			if addr.Is4In6() {
				return "[" + MaskIPPrivacy(addr.Unmap().String()) + "]"
			}
			return "[" + MaskIPPrivacy(addr.String()) + "]"
		}
		return m
	})
	// 2. 处理非方括号包裹的任意内嵌 IPv6（如 出口=2001:db8::1234、出口:2001:db8::1234、空格分隔等）
	s = ipv6CandidateRe.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Count(m, ":") < 2 {
			return m
		}
		lead, core, trail := "", m, ""
		if strings.HasPrefix(core, ":") && !strings.HasPrefix(core, "::") {
			lead = ":"
			core = core[1:]
		}
		if strings.HasSuffix(core, ":") && !strings.HasSuffix(core, "::") {
			trail = ":"
			core = core[:len(core)-1]
		}
		if strings.HasSuffix(core, ".") {
			trail = "." + trail
			core = core[:len(core)-1]
		}
		if strings.Count(core, ":") < 2 {
			return m
		}
		// 标签尾部也可能是十六进制字符，例如 v6:2001:db8:1:2:3:4:5:6。
		// 仅尝试最长 IPv6 字面量宽度内的后缀，避免反复解析长串。
		if len(core) > 45 {
			lead += core[:len(core)-45]
			core = core[len(core)-45:]
		}
		for strings.Count(core, ":") >= 2 {
			if addr, err := netip.ParseAddr(core); err == nil && addr.Is6() {
				return lead + MaskIPPrivacy(addr.Unmap().String()) + trail
			}
			i := strings.IndexByte(core, ':')
			lead += core[:i+1]
			core = core[i+1:]
		}
		return m
	})
	// 3. 最后处理 IPv4（如 出口=1.2.3.4、http://1.2.3.4:8080 等）
	s = ipv4InTextRe.ReplaceAllStringFunc(s, func(m string) string {
		if ip := net.ParseIP(m); ip != nil {
			return MaskIPPrivacy(ip.String())
		}
		return m
	})
	return s
}

// ParseBatchIPTargets 解析多行/逗号/分号/制表符/空白混合分隔输入（支持 IPv4/IPv6、代理 URL、proxy: 显式前缀、域名与行内备注）
func ParseBatchIPTargets(raw string) ([]IPAuditInput, IPAuditParseSummary) {
	var (
		out     []IPAuditInput
		summary IPAuditParseSummary
		seen    = make(map[string]bool, 32)
	)

	addItem := func(item IPAuditInput) {
		item.Label = SanitizeAuditLabel(item.Label)
		dedupeKey := canonicalInputDedupeKey(item)
		if seen[dedupeKey] {
			summary.Duplicates++
			return
		}
		if len(out) >= MaxBatchIPAuditTargets {
			summary.Truncated++
			return
		}
		seen[dedupeKey] = true
		item.ID = fmt.Sprintf("ip-%d", len(out)+1)
		out = append(out, item)
		summary.Total++
		switch item.Kind {
		case IPAuditKindIP:
			summary.IPCount++
		case IPAuditKindProxy:
			summary.ProxyCount++
		case IPAuditKindDomain:
			summary.DomainCount++
		}
	}

	parseFieldSequence := func(fields []string, rowComment string) {
		if len(fields) == 0 {
			return
		}
		var (
			curItem     *IPAuditInput
			labelTokens []string
		)
		flushCur := func() {
			if curItem == nil {
				return
			}
			lbl := strings.TrimSpace(strings.Join(labelTokens, " "))
			if rowComment != "" {
				if lbl != "" {
					lbl += " · " + rowComment
				} else {
					lbl = rowComment
				}
			}
			curItem.Label = lbl
			addItem(*curItem)
			curItem = nil
			labelTokens = nil
		}

		inInvalidSpan := false
		for _, tok := range fields {
			if item, ok := parseSingleIPAuditToken(tok, ""); ok {
				flushCur()
				cp := item
				curItem = &cp
				inInvalidSpan = false
			} else if curItem != nil {
				labelTokens = append(labelTokens, tok)
			} else if !inInvalidSpan {
				summary.Invalid++
				inInvalidSpan = true
			}
		}
		flushCur()
	}

	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}

		// 分离行尾显式注释（仅空白后的 # 视为注释，不破坏 URL）
		comment := ""
		if idx := strings.Index(line, " #"); idx > 0 {
			comment = strings.TrimSpace(line[idx+2:])
			line = strings.TrimSpace(line[:idx])
		} else if idx := strings.Index(line, "\t#"); idx > 0 {
			comment = strings.TrimSpace(line[idx+2:])
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}

		if strings.ContainsAny(line, ",;\t") {
			parts := splitDelimitedLine(line)
			if len(parts) > 0 {
				// 仅当严格 2 段、第 1 段为单目标且第 2 段完全不包含合法目标时，识别为 "目标,备注" CSV 写法
				if len(parts) == 2 && len(strings.Fields(parts[0])) == 1 && isValidIPAuditToken(parts[0]) && !segmentHasValidTarget(parts[1]) {
					item, _ := parseSingleIPAuditToken(parts[0], "")
					lbl := strings.TrimSpace(parts[1])
					if comment != "" {
						lbl += " · " + comment
					}
					item.Label = lbl
					addItem(item)
					continue
				}
				// 其余多分隔段对每段独立执行空白序列提取，兼容 "1.1.1.1, 8.8.8.8 9.9.9.9" 与 "1.1.1.1 CF, 8.8.8.8 Google"
				for _, part := range parts {
					parseFieldSequence(strings.Fields(part), comment)
				}
				continue
			}
		}

		parseFieldSequence(strings.Fields(line), comment)
	}

	return out, summary
}

func canonicalInputDedupeKey(item IPAuditInput) string {
	if item.Kind == IPAuditKindProxy {
		return string(item.Kind) + "|" + canonicalProxyDedupeKey(item.RawProxy)
	}
	return string(item.Kind) + "|" + strings.ToLower(strings.TrimSpace(item.Target))
}

// canonicalProxyDedupeKey 仅规范化 scheme 与 host:port 大小写，严格保留用户名与密码原始大小写，避免不同凭据被错误去重合并
func canonicalProxyDedupeKey(rawProxy string) string {
	s := strings.TrimSpace(rawProxy)
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return s
	}
	cp := *u
	cp.Scheme = strings.ToLower(cp.Scheme)
	cp.Host = strings.ToLower(cp.Host)
	return cp.String()
}

func segmentHasValidTarget(seg string) bool {
	for _, f := range strings.Fields(seg) {
		if isValidIPAuditToken(f) {
			return true
		}
	}
	return false
}

// splitDelimitedLine 在单次扫描中仅保护代理认证段的分隔符。
func splitDelimitedLine(line string) []string {
	var out []string
	start := 0
	appendPart := func(end int) {
		if tr := strings.TrimSpace(line[start:end]); tr != "" {
			out = append(out, tr)
		}
		start = end + 1
	}
	for i := 0; i < len(line); {
		if line[i] == ',' || line[i] == ';' || line[i] == '\t' {
			appendPart(i)
			i++
			continue
		}
		if line[i] == ' ' {
			i++
			continue
		}
		end := i
		for end < len(line) && line[end] != ' ' && line[end] != '\t' {
			end++
		}
		// 同一词中多个代理 URL 单独处理，后一个代理的 @ 不能保护前一条的逗号。
		for i < end {
			next := i
			userStart, userEnd := i, -1
			inAuthority, hasScheme := true, false
			for next < end {
				ch := line[next]
				if (ch == ',' || ch == ';') && (userEnd >= 0 || startsAuditURL(line[next+1:end])) {
					break
				}
				if ch == ':' && next+2 < end && line[next+1:next+3] == "//" {
					inAuthority, hasScheme = true, true
					next += 3
					continue
				}
				if inAuthority {
					switch ch {
					case '/', '?', '#':
						inAuthority = false
					case '@':
						// 无协议头的凭据也可能出现在备注或 proxy: 前缀之后。
						// 用户名之前的分隔符仍然划分目标。
						if !hasScheme {
							if colon := strings.IndexByte(line[i:next], ':'); colon >= 0 {
								userStart = i + strings.LastIndexAny(line[i:i+colon], ",;") + 1
							} else {
								userStart = next
							}
						}
						userEnd = next
						inAuthority = false
					}
				}
				next++
			}
			for ; i < next; i++ {
				if (line[i] == ',' || line[i] == ';') && (i < userStart || i > userEnd) {
					appendPart(i)
				}
			}
			if i < end {
				appendPart(i)
				i++
			}
		}
	}
	appendPart(len(line))
	return out
}

func startsAuditURL(s string) bool {
	for _, scheme := range []string{"http://", "https://", "socks5://", "socks5h://", "proxy:"} {
		if len(s) >= len(scheme) && strings.EqualFold(s[:len(scheme)], scheme) {
			return true
		}
	}
	return false
}

func isValidIPAuditToken(token string) bool {
	_, ok := parseSingleIPAuditToken(token, "")
	return ok
}

func parseSingleIPAuditToken(rawToken, label string) (IPAuditInput, bool) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return IPAuditInput{}, false
	}

	// 0. 支持显式 proxy: 前缀强制识别为代理（例如 proxy:https://proxy.example.com:443 / proxy:127.0.0.1:7890）
	forceProxy := false
	if len(trimmed) > 6 && strings.EqualFold(trimmed[:6], "proxy:") {
		forceProxy = true
		trimmed = strings.TrimSpace(trimmed[6:])
		if trimmed == "" {
			return IPAuditInput{}, false
		}
	}

	// 仅剥离外层引号/尖括号/圆括号，保留 https://[2001:db8::1] 与 [2606:4700::1111]:443 中的 IPv6 方括号；
	// 仅当整个 token 被成对方括号包裹（如 [2606:4700::1111]）时剥离外层方括号。
	tok := strings.Trim(trimmed, "\"'`<>()")
	if strings.HasPrefix(tok, "[") && strings.HasSuffix(tok, "]") {
		tok = tok[1 : len(tok)-1]
	}
	if tok == "" {
		return IPAuditInput{}, false
	}

	if forceProxy {
		return parseExplicitProxyToken(tok, label)
	}

	// 1. 直接公网/私网 IPv4 或 IPv6
	if ip := net.ParseIP(tok); ip != nil {
		clean := ip.String()
		return IPAuditInput{
			Kind:          IPAuditKindIP,
			DisplayTarget: clean,
			Target:        clean,
			Label:         SanitizeAuditLabel(label),
		}, true
	}

	// 2. 带协议头的代理 URL 或 Web URL
	if strings.Contains(tok, "://") {
		u, err := url.Parse(tok)
		if err != nil || strings.TrimSpace(u.Hostname()) == "" {
			return IPAuditInput{}, false
		}
		scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
		host := strings.TrimSpace(u.Hostname())
		port := strings.TrimSpace(u.Port())

		if scheme == "socks5" || scheme == "socks5h" {
			if port == "" {
				return IPAuditInput{}, false
			}
			safe := SanitizeAuditURL(tok)
			return IPAuditInput{
				Kind:          IPAuditKindProxy,
				DisplayTarget: safe,
				Target:        safe,
				RawProxy:      tok,
				Label:         SanitizeAuditLabel(label),
			}, true
		}

		if scheme == "http" || scheme == "https" {
			noSubPath := u.Path == "" || u.Path == "/"
			// 仅当以下明确信号之一成立时视为代理，绝不把普通 https://example.com:8443 误判成代理：
			// 1) 带认证凭据 user:pass@；
			// 2) 本地/私网主机带非标准端口（如 http://127.0.0.1:7890）；
			// 3) 明文 http:// 带非 80/443 端口且无子路径（如 http://1.2.3.4:8080）。
			isProxy := u.User != nil ||
				(noSubPath && port != "" && !commonWebPorts[port] && isLoopbackOrPrivateHost(host)) ||
				(scheme == "http" && noSubPath && port != "" && !commonWebPorts[port])
			if isProxy {
				if port == "" {
					return IPAuditInput{}, false
				}
				safe := SanitizeAuditURL(tok)
				return IPAuditInput{
					Kind:          IPAuditKindProxy,
					DisplayTarget: safe,
					Target:        safe,
					RawProxy:      tok,
					Label:         SanitizeAuditLabel(label),
				}, true
			}
			// 普通 Web URL：提取主机（若主机是 IP 则按 IP，否则按域名解析）
			if ip := net.ParseIP(host); ip != nil {
				clean := ip.String()
				return IPAuditInput{
					Kind:          IPAuditKindIP,
					DisplayTarget: clean,
					Target:        clean,
					Label:         SanitizeAuditLabel(label),
				}, true
			}
			if isValidAuditDomain(host) {
				lowerHost := strings.ToLower(host)
				return IPAuditInput{
					Kind:          IPAuditKindDomain,
					DisplayTarget: lowerHost,
					Target:        lowerHost,
					Label:         SanitizeAuditLabel(label),
				}, true
			}
		}
		return IPAuditInput{}, false
	}

	// 3. host:port 形态：本机回环带非标准端口（如 127.0.0.1:7890 / [::1]:10809）自动识别为本地 HTTP 代理；其余剥离端口检查目标主机
	if h, port, err := net.SplitHostPort(tok); err == nil && strings.TrimSpace(h) != "" && strings.TrimSpace(port) != "" {
		cleanH := strings.Trim(strings.TrimSpace(h), "[]")
		if isLoopbackHost(cleanH) && !commonWebPorts[port] {
			rawProxy := "http://" + net.JoinHostPort(cleanH, port)
			return IPAuditInput{
				Kind:          IPAuditKindProxy,
				DisplayTarget: rawProxy,
				Target:        rawProxy,
				RawProxy:      rawProxy,
				Label:         SanitizeAuditLabel(label),
			}, true
		}
		if ip := net.ParseIP(cleanH); ip != nil {
			clean := ip.String()
			return IPAuditInput{
				Kind:          IPAuditKindIP,
				DisplayTarget: clean,
				Target:        clean,
				Label:         SanitizeAuditLabel(label),
			}, true
		}
		if isValidAuditDomain(cleanH) {
			lowerHost := strings.ToLower(cleanH)
			return IPAuditInput{
				Kind:          IPAuditKindDomain,
				DisplayTarget: lowerHost,
				Target:        lowerHost,
				Label:         SanitizeAuditLabel(label),
			}, true
		}
		return IPAuditInput{}, false
	}

	// 4. 纯域名（剥离尾斜杠/路径）
	hostPart := tok
	if idx := strings.IndexAny(hostPart, "/?#"); idx >= 0 {
		hostPart = hostPart[:idx]
	}
	hostPart = strings.TrimSuffix(strings.TrimSpace(hostPart), ".")
	if isValidAuditDomain(hostPart) {
		lowerHost := strings.ToLower(hostPart)
		return IPAuditInput{
			Kind:          IPAuditKindDomain,
			DisplayTarget: lowerHost,
			Target:        lowerHost,
			Label:         SanitizeAuditLabel(label),
		}, true
	}

	return IPAuditInput{}, false
}

func parseExplicitProxyToken(tok, label string) (IPAuditInput, bool) {
	rawProxy := tok
	if !strings.Contains(rawProxy, "://") {
		hostPort := rawProxy[strings.LastIndexByte(rawProxy, '@')+1:]
		if _, _, err := net.SplitHostPort(hostPort); err != nil {
			return IPAuditInput{}, false
		}
		rawProxy = "http://" + rawProxy
	}
	u, err := url.Parse(rawProxy)
	if err != nil || strings.TrimSpace(u.Hostname()) == "" {
		return IPAuditInput{}, false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return IPAuditInput{}, false
	}
	if strings.TrimSpace(u.Port()) == "" {
		if scheme == "http" {
			u.Host = net.JoinHostPort(u.Hostname(), "80")
			rawProxy = u.String()
		} else if scheme == "https" {
			u.Host = net.JoinHostPort(u.Hostname(), "443")
			rawProxy = u.String()
		} else {
			return IPAuditInput{}, false
		}
	}
	safe := SanitizeAuditURL(rawProxy)
	return IPAuditInput{
		Kind:          IPAuditKindProxy,
		DisplayTarget: safe,
		Target:        safe,
		RawProxy:      rawProxy,
		Label:         SanitizeAuditLabel(label),
	}, true
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSpace(host), "localhost") {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func isLoopbackOrPrivateHost(host string) bool {
	if isLoopbackHost(host) {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// isNonPublicOrReservedIP 对照 IANA 特殊用途地址登记表识别非公网/特殊保留地址（排除 192.0.0.9/10 等全球可达 Anycast 例外）
func isNonPublicOrReservedIP(ipStr string) (org, tag string, reserved bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return "", "", false
	}
	addr = addr.Unmap()
	for _, pub := range globallyReachableSpecialExceptions {
		if pub.Contains(addr) {
			return "", "", false
		}
	}
	if pt, ok := classifySpecialIPGeo(addr.String(), DefaultLocalAnchor()); ok {
		return pt.Org, pt.RouteTag, true
	}
	if addr.IsMulticast() || addr.IsInterfaceLocalMulticast() || addr.IsLinkLocalMulticast() {
		return "Multicast Address", "Multicast", true
	}
	if addr.IsUnspecified() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
		return "Reserved / Private", "Reserved", true
	}
	for _, pref := range reservedSpecialPrefixes {
		if pref.Contains(addr) {
			return pref.org, pref.tag, true
		}
	}
	return "", "", false
}

// globallyReachableSpecialExceptions 列举 IANA 特殊用途地址段中明确标为 Globally Reachable = True 的单播/Anycast 地址
var globallyReachableSpecialExceptions = []netip.Prefix{
	netip.MustParsePrefix("192.0.0.9/32"),  // Port Control Protocol Anycast (RFC 7723)
	netip.MustParsePrefix("192.0.0.10/32"), // Traversal Using Relays around NAT Anycast (RFC 8155)
}

type reservedPrefixSpec struct {
	prefix netip.Prefix
	org    string
	tag    string
}

func (r reservedPrefixSpec) Contains(a netip.Addr) bool {
	return r.prefix.Contains(a)
}

var reservedSpecialPrefixes = []reservedPrefixSpec{
	{netip.MustParsePrefix("0.0.0.0/8"), "This-Network (RFC 1122)", "Reserved"},
	{netip.MustParsePrefix("192.0.0.0/24"), "IETF Protocol Assignments", "Reserved"},
	{netip.MustParsePrefix("192.0.2.0/24"), "TEST-NET-1 Documentation", "Documentation"},
	{netip.MustParsePrefix("198.51.100.0/24"), "TEST-NET-2 Documentation", "Documentation"},
	{netip.MustParsePrefix("203.0.113.0/24"), "TEST-NET-3 Documentation", "Documentation"},
	{netip.MustParsePrefix("224.0.0.0/4"), "Multicast (RFC 5771)", "Multicast"},
	{netip.MustParsePrefix("240.0.0.0/4"), "Reserved Future Use", "Reserved"},
	{netip.MustParsePrefix("255.255.255.255/32"), "Limited Broadcast", "Broadcast"},
	{netip.MustParsePrefix("192.88.99.2/32"), "6a44 Relay Anycast", "Reserved"},
	{netip.MustParsePrefix("64:ff9b:1::/48"), "Local IPv4/IPv6 Translation", "Reserved"},
	{netip.MustParsePrefix("100:0:0:1::/64"), "Dummy IPv6 Prefix", "Reserved"},
	{netip.MustParsePrefix("5f00::/16"), "SRv6 SID", "Reserved"},
	{netip.MustParsePrefix("100::/64"), "Discard-Only (RFC 6666)", "Reserved"},
	{netip.MustParsePrefix("2001:2::/48"), "IPv6 Benchmarking (RFC 5180)", "Reserved"},
	{netip.MustParsePrefix("2001:db8::/32"), "IPv6 Documentation", "Documentation"},
	{netip.MustParsePrefix("3fff::/20"), "IPv6 Documentation (RFC 9637)", "Documentation"},
	{netip.MustParsePrefix("fc00::/7"), "Unique Local Address", "ULA"},
	{netip.MustParsePrefix("ff00::/8"), "IPv6 Multicast", "Multicast"},
}

func isValidAuditDomain(host string) bool {
	if len(host) < 3 || len(host) > 253 {
		return false
	}
	if !strings.Contains(host, ".") {
		return false
	}
	if !domainLabelRe.MatchString(host) {
		return false
	}
	parts := strings.Split(host, ".")
	tld := parts[len(parts)-1]
	if len(tld) < 2 {
		return false
	}
	allDigits := true
	for _, r := range tld {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

// PendingIPAuditResults 生成流式体检首帧待测占位列表
func PendingIPAuditResults(inputs []IPAuditInput) []IPAuditResult {
	out := make([]IPAuditResult, len(inputs))
	for i, in := range inputs {
		out[i] = IPAuditResult{
			Input:    in,
			Status:   CNSendPending,
			LiveMode: in.Kind == IPAuditKindProxy || in.Kind == IPAuditKindCurrentExit,
		}
	}
	return out
}

// BuildIPAuditSummary 统计一批体检结果的各状态分布
func BuildIPAuditSummary(results []IPAuditResult) IPAuditSummary {
	var sum IPAuditSummary
	sum.Total = len(results)
	for _, r := range results {
		switch r.Status {
		case CNSendPending, CNSendRunning:
			sum.Running++
		case CNSendConfirmed:
			sum.SentCN++
		case CNSendSuspected:
			sum.Suspected++
		case CNSendGeoCN:
			sum.GeoCN++
		case CNSendBroadcast:
			sum.Broadcast++
		case CNSendClean:
			sum.Clean++
		case CNSendNativeCN:
			sum.NativeCN++
		case CNSendPrivate:
			sum.Private++
		default:
			sum.Unverified++
		}
	}
	return sum
}

// sourceCircuitBreaker 为同批次的第三方 GeoIP/RDAP 源提供带半开冷却恢复的故障熔断，
// 仅统计真实上游不可用/限流/5xx，不因上层取消、预算耗尽或目标 404 永久熔断正常源。
type sourceCircuitBreaker struct {
	mu           sync.Mutex
	fails        map[string]int
	oks          map[string]int
	trippedUntil map[string]time.Time
	cooldown     time.Duration
}

func newSourceCircuitBreaker() *sourceCircuitBreaker {
	return &sourceCircuitBreaker{
		fails:        make(map[string]int, 4),
		oks:          make(map[string]int, 4),
		trippedUntil: make(map[string]time.Time, 4),
		cooldown:     15 * time.Second,
	}
}

func (b *sourceCircuitBreaker) allow(source string) bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	until, ok := b.trippedUntil[source]
	if !ok || until.IsZero() {
		return true
	}
	if time.Now().After(until) {
		// 半开恢复：放行探针并短暂延后窗口避免并发风暴，一旦成功立即彻底恢复
		b.trippedUntil[source] = time.Now().Add(3 * time.Second)
		return true
	}
	return false
}

func (b *sourceCircuitBreaker) recordOK(source string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.oks[source]++
	b.fails[source] = 0
	delete(b.trippedUntil, source)
	b.mu.Unlock()
}

func (b *sourceCircuitBreaker) recordUpstreamFail(source string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.fails[source]++
	if (b.oks[source] == 0 && b.fails[source] >= 6) || b.fails[source] >= 12 {
		b.trippedUntil[source] = time.Now().Add(b.cooldown)
	}
	b.mu.Unlock()
}

func isParentContextEnded(parent context.Context, err error) bool {
	if parent != nil && parent.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled)
}

// resolveAuditTUNState 实时探测本机代理 TUN 状态，严格区分“确认无 TUN (false, true)”与“枚举失败未知 (false, false)”
func resolveAuditTUNState(opts IPAuditOptions) (tunActive, tunKnown bool) {
	if opts.TUNActive {
		return true, true
	}
	adaptersFn := opts.AdaptersFunc
	if adaptersFn == nil {
		adaptersFn = sysnet.ListLocalAdapters
	}
	adapters, err := adaptersFn()
	if err != nil {
		return false, false
	}
	for _, ad := range adapters {
		if ad.Up && ad.Kind == sysnet.AdapterProxyTUN {
			return true, true
		}
	}
	return false, true
}

func resolveAuditBaseChannel(opts IPAuditOptions) (baseClient *http.Client, ownBase bool, effectiveProxy, noProxy, sysOverride string, proxyConfigErr bool) {
	noProxy = strings.TrimSpace(opts.NoProxy)
	sysOverride = strings.TrimSpace(opts.SysOverride)
	if opts.Client != nil {
		baseClient = opts.Client
		if opts.Mode == ProxyCustom || (opts.Mode == ProxyAuto && opts.AutoProxy != nil) {
			effectiveProxy, _, bypass, override, err := opts.AutoProxy.resolve(opts.Mode, opts.CustomProxy)
			return baseClient, false, effectiveProxy, firstNonEmptyNet(noProxy, bypass), firstNonEmptyNet(sysOverride, override), err != nil
		}
		return baseClient, false, effectiveProxy, noProxy, sysOverride, proxyConfigErr
	}
	proxyURL, _, resolvedNoProxy, resolvedSysOverride, perr := opts.AutoProxy.resolve(opts.Mode, opts.CustomProxy)
	effectiveProxy = strings.TrimSpace(proxyURL)
	if noProxy == "" {
		noProxy = resolvedNoProxy
	}
	if sysOverride == "" {
		sysOverride = resolvedSysOverride
	}
	if perr != nil {
		return nil, false, effectiveProxy, noProxy, sysOverride, true
	}
	built, berr := BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, opts.Timeout)
	if berr != nil {
		return nil, false, effectiveProxy, noProxy, sysOverride, true
	}
	return built, true, effectiveProxy, noProxy, sysOverride, false
}

// RunBatchIPAudit 并发执行批量 IP / 域名 / 代理出口的送中识别与多源归属体检，并通过 onProgress 实时回传单条完成事件
func RunBatchIPAudit(ctx context.Context, inputs []IPAuditInput, opts IPAuditOptions, onProgress func(IPAuditProgress)) []IPAuditResult {
	if len(inputs) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 7 * time.Second
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 6
	}
	if opts.Concurrency > 12 {
		opts.Concurrency = 12
	}
	if opts.Mode == "" {
		opts.Mode = ProxyAuto
	}
	hasCustomClient := opts.Client != nil || opts.ProxyClientBuild != nil
	opts.Endpoints = opts.Endpoints.resolveFor(hasCustomClient)

	baseClient, ownBase, effectiveProxy, noProxy, sysOverride, proxyConfigErr := resolveAuditBaseChannel(opts)
	if ownBase && baseClient != nil {
		defer baseClient.CloseIdleConnections()
	}

	hasLiveInput := false
	for _, in := range inputs {
		if in.Kind == IPAuditKindProxy || in.Kind == IPAuditKindCurrentExit {
			hasLiveInput = true
			break
		}
	}
	tunActive, tunKnown := false, false
	if hasLiveInput {
		tunActive, tunKnown = resolveAuditTUNState(opts)
	}

	results := make([]IPAuditResult, len(inputs))
	breaker := newSourceCircuitBreaker()

	workers := opts.Concurrency
	if workers > len(inputs) {
		workers = len(inputs)
	}

	type job struct {
		idx   int
		input IPAuditInput
	}
	jobCh := make(chan job, len(inputs))
	for i, in := range inputs {
		jobCh <- job{idx: i, input: in}
	}
	close(jobCh)

	var (
		wg      sync.WaitGroup
		doneCnt atomic.Int32
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for jb := range jobCh {
				if ctx.Err() != nil {
					res := IPAuditResult{
						Input:      jb.input,
						Status:     CNSendUnverified,
						ReasonCode: "canceled",
						LiveMode:   jb.input.Kind == IPAuditKindProxy || jb.input.Kind == IPAuditKindCurrentExit,
						ErrorCode:  "canceled",
						CheckedAt:  time.Now(),
					}
					results[jb.idx] = res
					continue
				}
				res := auditSingleIPTargetInternal(ctx, jb.input, opts, baseClient, effectiveProxy, noProxy, sysOverride, proxyConfigErr, hasCustomClient, tunActive, tunKnown, breaker)
				results[jb.idx] = res
				done := int(doneCnt.Add(1))
				if onProgress != nil {
					onProgress(IPAuditProgress{
						Done:   done,
						Total:  len(inputs),
						Index:  jb.idx,
						Latest: res,
					})
				}
			}
		}()
	}
	wg.Wait()
	return results
}

// AuditSingleIPTarget 对单个 IP / 域名 / 代理 URL / 当前出口执行送中与多源归属体检
func AuditSingleIPTarget(ctx context.Context, input IPAuditInput, opts IPAuditOptions) IPAuditResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 7 * time.Second
	}
	if opts.Mode == "" {
		opts.Mode = ProxyAuto
	}
	hasCustomClient := opts.Client != nil || opts.ProxyClientBuild != nil
	opts.Endpoints = opts.Endpoints.resolveFor(hasCustomClient)

	baseClient, ownBase, effectiveProxy, noProxy, sysOverride, proxyConfigErr := resolveAuditBaseChannel(opts)
	if ownBase && baseClient != nil {
		defer baseClient.CloseIdleConnections()
	}
	tunActive, tunKnown := false, false
	if input.Kind == IPAuditKindProxy || input.Kind == IPAuditKindCurrentExit {
		tunActive, tunKnown = resolveAuditTUNState(opts)
	}
	return auditSingleIPTargetInternal(ctx, input, opts, baseClient, effectiveProxy, noProxy, sysOverride, proxyConfigErr, hasCustomClient, tunActive, tunKnown, nil)
}

func auditSingleIPTargetInternal(
	parent context.Context,
	input IPAuditInput,
	opts IPAuditOptions,
	baseClient *http.Client,
	effectiveProxy string,
	noProxy string,
	sysOverride string,
	proxyConfigErr bool,
	hasCustomClient bool,
	tunActive bool,
	tunKnown bool,
	breaker *sourceCircuitBreaker,
) IPAuditResult {
	started := time.Now()
	liveMode := input.Kind == IPAuditKindProxy || input.Kind == IPAuditKindCurrentExit
	res := IPAuditResult{
		Input:    input,
		Status:   CNSendUnverified,
		LiveMode: liveMode,
	}

	// 1. 决定目标探测客户端、代理通道与目标 IP
	probeClient := baseClient
	ownProbeClient := false
	activeProxyURL := effectiveProxy
	activeNoProxy := noProxy
	activeSysOverride := sysOverride
	targetIP := ""
	var (
		cfVerdict      *GeoSourceVerdict
		sameExitProven bool
		exitSplit      bool
		routeSplit     bool
		altExitIP      string
	)

	// 阶段独立超时预算：避免慢代理耗尽整个行预算导致后续 GeoIP/RDAP 被迫超时并误触发熔断
	liveBudget := opts.Timeout
	geoBudget := min(opts.Timeout, 5*time.Second)

	switch input.Kind {
	case IPAuditKindProxy:
		proxyRaw := strings.TrimSpace(input.RawProxy)
		if proxyRaw == "" {
			res.ReasonCode = "proxy_invalid"
			res.ErrorCode = "proxy_invalid"
			res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
			res.CheckedAt = time.Now()
			return res
		}
		activeProxyURL = proxyRaw
		activeNoProxy = ""
		activeSysOverride = ""
		var err error
		if opts.ProxyClientBuild != nil {
			probeClient, err = opts.ProxyClientBuild(proxyRaw, liveBudget)
		} else {
			probeClient, err = BuildHTTPClientWithBypass(proxyRaw, "", "", liveBudget)
		}
		if err != nil || probeClient == nil {
			res.ReasonCode = "proxy_invalid"
			res.ErrorCode = "proxy_invalid"
			res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
			res.CheckedAt = time.Now()
			return res
		}
		ownProbeClient = opts.ProxyClientBuild == nil

	case IPAuditKindCurrentExit:
		if proxyConfigErr || probeClient == nil {
			res.ReasonCode = "proxy_invalid"
			res.ErrorCode = "proxy_invalid"
			res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
			res.CheckedAt = time.Now()
			return res
		}

	case IPAuditKindDomain:
		// 显式选择自定义代理但配置无效时，严禁静默回退本机系统 DNS，直接报 proxy_invalid
		if proxyConfigErr || baseClient == nil {
			res.ReasonCode = "proxy_invalid"
			res.ErrorCode = "proxy_invalid"
			res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
			res.CheckedAt = time.Now()
			return res
		}
		viaProxy := activeProxyURL != "" || opts.Mode == ProxyCustom
		dnsCtx, dnsCancel := context.WithTimeout(parent, min(opts.Timeout, 4*time.Second))
		ips, err := resolveDomainForAudit(dnsCtx, input.Target, baseClient, viaProxy, opts)
		dnsCancel()
		if err != nil || len(ips) == 0 {
			res.ReasonCode = "dns_failed"
			res.ErrorCode = "dns_failed"
			res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
			res.CheckedAt = time.Now()
			return res
		}
		targetIP = pickPreferredResolvedIP(ips)
		res.ResolvedIP = targetIP

	default:
		targetIP = strings.TrimSpace(input.Target)
		res.ResolvedIP = targetIP
	}

	if ownProbeClient && probeClient != nil {
		defer probeClient.CloseIdleConnections()
	}

	// 2. 实测模式：先独立双源探测出口 IP 与一致性，再在同协议族下实测 Google / YouTube 内部归属，并全程核验四请求路由
	var (
		googleProbe GoogleExitProbeResult
		sources     []GeoSourceVerdict
	)
	if liveMode {
		liveCtx, liveCancel := context.WithTimeout(parent, liveBudget)
		exitRes := probeDualExitIPViaClient(liveCtx, probeClient, opts.Endpoints)
		targetIP = exitRes.PrimaryIP
		altExitIP = exitRes.AltIP
		exitSplit = exitRes.SplitDetected
		res.ResolvedIP = targetIP
		res.AltExitIP = altExitIP
		res.Colo = exitRes.CFColo
		if exitRes.CFLoc != "" {
			cfVerdict = &GeoSourceVerdict{
				Source:      "cloudflare",
				Label:       "Cloudflare",
				CountryCode: exitRes.CFLoc,
				LiveProbe:   true,
			}
		}

		// 直连模式下按测得出口 IP 的协议族锁定 Google/YouTube 探针，防止本机双栈 v4/v6 分裂
		googleClient := probeClient
		var ownGoogleClient bool
		if !hasCustomClient && activeProxyURL == "" && targetIP != "" {
			if pinned, ok := buildFamilyPinnedDirectClient(targetIP, liveBudget); ok {
				googleClient = pinned
				ownGoogleClient = true
			}
		}
		googleProbe = ProbeGoogleExitRegion(liveCtx, googleClient, opts.Endpoints)
		if ownGoogleClient {
			googleClient.CloseIdleConnections()
		}
		liveCancel()

		res.YouTubeRegionCode = googleProbe.YouTubeGL
		res.GoogleRegionCode = googleProbe.GoogleRegion
		res.YouTubePremiumOK = googleProbe.YouTubePremiumOK
		res.GoogleCaptcha = googleProbe.GoogleCaptcha

		// 若完全无法通过该通道获取出口 IP 且无 Google/YouTube 响应，直接诚实返回不可达
		if targetIP == "" && googleProbe.YouTubeGL == "" && googleProbe.GoogleRegion == "" && !googleProbe.GoogleCaptcha && googleProbe.YouTubeStatus == 0 && googleProbe.GoogleStatusCode == 0 {
			res.ReasonCode = "proxy_unreachable"
			if exitRes.ErrorCode != "" {
				res.ErrorCode = exitRes.ErrorCode
			} else {
				res.ErrorCode = "proxy_unreachable"
			}
			res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
			res.CheckedAt = time.Now()
			return res
		}

		sameExitProven, routeSplit = assessSameExitEvidence(exitRes, googleProbe, activeProxyURL, activeNoProxy, activeSysOverride, tunActive, tunKnown)
		res.SameExitProven = sameExitProven
		res.ExitSplit = exitSplit || routeSplit
	}

	// 3. 非公网 / 保留 / 组播 / 广播 / 文档 / Fake-IP 快速拦截（零外网请求）
	if targetIP != "" {
		if org, tag, reserved := isNonPublicOrReservedIP(targetIP); reserved {
			res.Status = CNSendPrivate
			res.ReasonCode = "private_ip"
			res.RouteTag = tag
			res.Org = org
			if pt, ok := classifySpecialIPGeo(targetIP, DefaultLocalAnchor()); ok {
				res.NetworkType = pt.NetworkType
			}
			res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
			res.CheckedAt = time.Now()
			return res
		}
	}

	// 4. 多源 GeoIP + RIR (RDAP) 并发交叉核验：
	//    - 对代理行（IPAuditKindProxy）始终复用该行自身的 probeClient（同通道闭环，不借直连泄露本机公网地址）；
	//    - 使用独立 geoBudget，避免慢代理实测耗尽 GeoIP 预算并误触发熔断器。
	geoClient := baseClient
	if input.Kind == IPAuditKindProxy && probeClient != nil {
		geoClient = probeClient
	} else if geoClient == nil {
		geoClient = probeClient
	}

	var multiGeo multiSourceGeoBundle
	if proxyConfigErr && input.Kind == IPAuditKindIP {
		res.ReasonCode, res.ErrorCode = "proxy_invalid", "proxy_invalid"
		res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
		res.CheckedAt = time.Now()
		return res
	}
	if targetIP != "" && geoClient != nil && parent.Err() == nil {
		geoCtx, geoCancel := context.WithTimeout(parent, geoBudget)
		// 对指定代理行不写入共享熔断器（避免某条坏代理污染其他正常行的共享熔断状态）
		var rowBreaker *sourceCircuitBreaker
		if input.Kind != IPAuditKindProxy {
			rowBreaker = breaker
		}
		multiGeo = QueryMultiSourceGeo(geoCtx, geoClient, targetIP, opts.Endpoints, rowBreaker)
		geoCancel()
	}

	// 5. 组装按可读性排序的独立情报源明细（实测来源置前，第三方库随后）
	if liveMode {
		if googleProbe.YouTubeGL != "" || googleProbe.YouTubePremiumOK != nil {
			sources = append(sources, GeoSourceVerdict{
				Source:      "youtube",
				Label:       "YouTube",
				CountryCode: googleProbe.YouTubeGL,
				LiveProbe:   true,
				Available:   googleProbe.YouTubePremiumOK,
			})
		}
		if googleProbe.GoogleRegion != "" || googleProbe.GoogleCaptcha {
			sources = append(sources, GeoSourceVerdict{
				Source:      "google",
				Label:       "Google",
				CountryCode: googleProbe.GoogleRegion,
				LiveProbe:   true,
				Challenge:   googleProbe.GoogleCaptcha,
			})
		}
		if cfVerdict != nil {
			sources = append(sources, *cfVerdict)
		}
	}
	sources = append(sources, multiGeo.Sources...)

	verdict, reasonCode, consensusCC := EvaluateCNSendVerdict(CNSendEvidence{
		IP:             targetIP,
		LiveMode:       liveMode,
		SameExitProven: sameExitProven,
		ExitSplit:      exitSplit,
		RouteSplit:     routeSplit,
		Sources:        sources,
		Google:         googleProbe,
	})

	// 确定性按共识国家对齐城市/ASN/运营商元数据，彻底杜绝并发响应先后导致的跨国拼装（如 Shanghai, JP）
	city, asn, org, isp := selectConsistentGeoMetadata(multiGeo.Sources, multiGeo.ISPBySource, consensusCC)
	res.Sources = sources
	res.City = city
	res.ASN = asn
	res.Org = org
	res.ISP = isp
	res.RIR = multiGeo.RIR
	res.RIRCountry = multiGeo.RIRCountry
	res.Anycast = multiGeo.Anycast
	res.RouteTag = ClassifyRouteTag(targetIP, asn, org, isp)
	// 仅在存在真实元数据或路由标签时推断网络类型；无数据目标绝不默认标成 datacenter（机房 IDC）
	if asn != "" || org != "" || isp != "" || res.RouteTag != "" {
		res.NetworkType = classifyNetworkType(targetIP, false, false, res.RouteTag, org, isp)
	}

	res.Status = verdict
	res.ReasonCode = reasonCode
	res.ConsensusCountry = consensusCC
	res.LatencyMs = max(int64(1), time.Since(started).Milliseconds())
	res.CheckedAt = time.Now()
	return res
}

type dualExitProbeResult struct {
	PrimaryIP      string
	AltIP          string
	CFLoc          string
	CFColo         string
	DualMatched    bool
	SplitDetected  bool
	ErrorCode      string
	TLSVersion     string
	HTTP2Supported bool
	CFRoute        probeRouteObservation
	AltRoute       probeRouteObservation
}

// 回显只接受 HTTP 200、完整读取且未超出上限的公网地址。
func readExitBody(resp *http.Response, limit int64) string {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > int(limit) || (resp.ContentLength > 0 && resp.ContentLength != int64(len(b))) {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func exitIP(raw string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || addr.Zone() != "" {
		return ""
	}
	ip := addr.Unmap().String()
	if _, _, reserved := isNonPublicOrReservedIP(ip); reserved {
		return ""
	}
	return ip
}

func (t *proxyRouteTracker) observation(target string) probeRouteObservation {
	decided, usedProxy, mixed, proxyURL := t.snapshot()
	return probeRouteObservation{Attempted: true, Decided: decided, UsedProxy: usedProxy, Mixed: mixed, ProxyURL: proxyURL, TargetURL: target}
}

type exitEcho struct {
	ip, loc, colo, tlsVersion string
	http2                     bool
	route                     probeRouteObservation
}

func readExitEcho(parent context.Context, client *http.Client, endpoint string, trace bool) (out exitEcho) {
	if !isSafeGeoEndpoint(endpoint) {
		return
	}
	timeout, agent, limit := 3600*time.Millisecond, "curl/8.0", int64(256)
	if trace {
		timeout, agent, limit = 3800*time.Millisecond, defaultUserAgent, 4096
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	ctx, tracker := withProxyRouteTracker(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", agent)
	resp, err := cloneClientNoRedirect(client).Do(req)
	out.route = tracker.observation(endpoint)
	if err != nil {
		return
	}
	raw := readExitBody(resp, limit)
	if !trace {
		out.ip = exitIP(raw)
		return
	}
	kv := parseCFTraceKV(raw)
	if out.ip = exitIP(kv["ip"]); out.ip == "" {
		return
	}
	out.loc = normalizeCountryCode(kv["loc"])
	out.colo = strings.ToUpper(strings.TrimSpace(kv["colo"]))
	if resp.TLS != nil {
		out.tlsVersion = formatTLSVersion(resp.TLS.Version)
	}
	out.http2 = resp.ProtoMajor >= 2
	return
}

// probeDualExitIPViaClient 分开保存两次回显，仅在两次都有效时比较出口。
func probeDualExitIPViaClient(parent context.Context, client *http.Client, ep IPAuditEndpoints) dualExitProbeResult {
	var out dualExitProbeResult
	if client == nil {
		out.ErrorCode = "client_nil"
		return out
	}
	var cf, alt exitEcho
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); cf = readExitEcho(parent, client, ep.CFTraceURL, true) }()
	go func() { defer wg.Done(); alt = readExitEcho(parent, client, ep.FallbackIPURL, false) }()
	wg.Wait()
	out.PrimaryIP = firstNonEmptyNet(cf.ip, alt.ip)
	out.CFRoute, out.AltRoute = cf.route, alt.route
	out.CFLoc, out.CFColo = cf.loc, cf.colo
	out.TLSVersion, out.HTTP2Supported = cf.tlsVersion, cf.http2
	if out.PrimaryIP == "" {
		out.ErrorCode = "exit_ip_unavailable"
	}
	if cf.ip != "" && alt.ip != "" {
		if cf.ip != alt.ip {
			out.SplitDetected = true
			out.AltIP = alt.ip
		} else if !sameProbeOrigin(ep.CFTraceURL, ep.FallbackIPURL) {
			out.DualMatched = true
		}
	}
	return out
}

func probeEffectiveRoute(obs probeRouteObservation, configuredProxy, noProxy, sysOverride string) (route string, mixed bool, active bool) {
	if !obs.Attempted {
		return "", false, false
	}
	if obs.Decided {
		if obs.Mixed {
			return "", true, true
		}
		if obs.UsedProxy {
			return firstNonEmptyNet(obs.ProxyURL, RedactProxyURL(configuredProxy)), false, true
		}
		return "", false, true
	}
	safeProxy := RedactProxyURL(configuredProxy)
	if safeProxy == "" {
		return "", false, true
	}
	if strings.TrimSpace(noProxy) != "" || strings.TrimSpace(sysOverride) != "" {
		if u, err := url.Parse(obs.TargetURL); err == nil && u.Host != "" {
			if shouldBypassProxy(effectiveRequestHostPort(u), noProxy, sysOverride) {
				return "", false, true
			}
		}
	}
	return safeProxy, false, true
}

// 只接受给出地区结论的服务自身观测到的客户端 IP。代理路由相同不能排除二次分流。
func (g GoogleExitProbeResult) confirmsIP(raw string) bool {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return false
	}
	matched := false
	for _, signal := range []struct {
		cc       string
		observed netip.Addr
	}{{g.YouTubeGL, g.ytObservedIP}, {g.GoogleRegion, g.gObservedIP}} {
		if signal.cc == "" {
			continue
		}
		if !signal.observed.IsValid() || signal.observed.Unmap() != ip.Unmap() {
			return false
		}
		matched = true
	}
	return matched
}

func assessSameExitEvidence(
	exitRes dualExitProbeResult,
	googleProbe GoogleExitProbeResult,
	proxyURL, noProxy, sysOverride string,
	tunActive, tunKnown bool,
) (sameExit bool, routeSplit bool) {
	rawProxy := strings.TrimSpace(proxyURL)
	safeProxy := RedactProxyURL(rawProxy)

	observations := []probeRouteObservation{
		exitRes.CFRoute,
		exitRes.AltRoute,
		googleProbe.ytRoute,
		googleProbe.gRoute,
	}
	distinctRoutes := make(map[string]bool, 2)
	allObserved := true
	allUsedConfiguredProxy := true
	anyUsedProxy := false
	for _, obs := range observations {
		route, mixed, active := probeEffectiveRoute(obs, rawProxy, noProxy, sysOverride)
		if !active || !obs.Decided {
			allObserved = false
		}
		if !active {
			continue
		}
		if mixed {
			return false, true
		}
		distinctRoutes[route] = true
		if route != "" {
			anyUsedProxy = true
		}
		if safeProxy != "" && route != safeProxy {
			allUsedConfiguredProxy = false
		}
	}
	if len(distinctRoutes) > 1 {
		return false, true
	}

	if !allObserved || !exitRes.DualMatched || exitRes.SplitDetected || !googleProbe.confirmsIP(exitRes.PrimaryIP) {
		return false, false
	}
	if !tunKnown || tunActive {
		return false, false
	}
	if rawProxy == "" {
		return !anyUsedProxy, false
	}
	return allUsedConfiguredProxy, false
}

func buildFamilyPinnedDirectClient(exitIP string, timeout time.Duration) (*http.Client, bool) {
	ip := net.ParseIP(strings.TrimSpace(exitIP))
	if ip == nil {
		return nil, false
	}
	network := "tcp6"
	if ip.To4() != nil {
		network = "tcp4"
	}
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 0}
	tr := &http.Transport{
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, true
}

func resolveDomainForAudit(ctx context.Context, host string, client *http.Client, viaProxy bool, opts IPAuditOptions) ([]net.IP, error) {
	if opts.LookupIPFunc != nil {
		return opts.LookupIPFunc(ctx, host)
	}
	// 代理模式下严格仅通过代理通道执行 DoH（覆盖 A 与 AAAA 记录），绝不回退本机 net.DefaultResolver 防 DNS 泄漏/Fake-IP 污染
	if viaProxy || opts.Client != nil || opts.ProxyClientBuild != nil {
		if client == nil {
			return nil, errors.New("proxy_client_unavailable")
		}
		if !isSafeGeoEndpoint(opts.Endpoints.DoHURL) {
			return nil, errors.New("doh_endpoint_unavailable")
		}
		return lookupIPViaDoH(ctx, client, opts.Endpoints.DoHURL, host)
	}
	return defaultLookupIP(ctx, host)
}

func lookupIPViaDoH(ctx context.Context, client *http.Client, dohURL, host string) ([]net.IP, error) {
	ipsA, errA := lookupIPViaDoHRecordType(ctx, client, dohURL, host, "A")
	if errA == nil && len(ipsA) > 0 {
		return ipsA, nil
	}
	// 当目标为纯 IPv6（AAAA-only）或 A 记录无结果时，继续经代理 DoH 查询 AAAA
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	ipsAAAA, errAAAA := lookupIPViaDoHRecordType(ctx, client, dohURL, host, "AAAA")
	if errAAAA == nil && len(ipsAAAA) > 0 {
		return ipsAAAA, nil
	}
	if errA != nil {
		return nil, errA
	}
	if errAAAA != nil {
		return nil, errAAAA
	}
	return nil, errors.New("doh no ip answers")
}

func lookupIPViaDoHRecordType(ctx context.Context, client *http.Client, dohURL, host, qtype string) ([]net.IP, error) {
	u, err := url.Parse(dohURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("name", host)
	q.Set("type", qtype)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := cloneClientNoRedirect(client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("doh http %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Status    int  `json:"Status"`
		Truncated bool `json:"TC"`
		Answer    []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload.Status != 0 || payload.Truncated {
		return nil, errors.New("doh invalid answer")
	}
	var ips []net.IP
	for _, ans := range payload.Answer {
		ip := net.ParseIP(strings.TrimSpace(ans.Data))
		if ip != nil && ((qtype == "A" && ans.Type == 1 && ip.To4() != nil) || (qtype == "AAAA" && ans.Type == 28 && ip.To4() == nil)) {
			ips = append(ips, ip)
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("doh no ip answers")
	}
	return ips, nil
}

func defaultLookupIP(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if a.IP != nil {
			ips = append(ips, a.IP)
		}
	}
	return ips, nil
}

func pickPreferredResolvedIP(ips []net.IP) string {
	for _, ip := range ips {
		if ip != nil && ip.To4() != nil {
			return ip.String()
		}
	}
	for _, ip := range ips {
		if ip != nil {
			return ip.String()
		}
	}
	return ""
}

// ProbeGoogleExitRegion 通过指定出口客户端并发实测 YouTube Premium (INNERTUBE_CONTEXT_GL) 与 Google 主站地区/风控状态
func ProbeGoogleExitRegion(parent context.Context, client *http.Client, ep IPAuditEndpoints) GoogleExitProbeResult {
	var out GoogleExitProbeResult
	if client == nil {
		out.Error = "client_nil"
		return out
	}

	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)

	// 探针 A: YouTube Premium 页面提取 INNERTUBE_CONTEXT_GL 与严谨的地区可用性信号，并追踪每次重定向的真实代理路由
	if isSafeGeoEndpoint(ep.YouTubePremiumURL) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(parent, 4200*time.Millisecond)
			defer cancel()
			ctx, tracker := withProxyRouteTracker(ctx)

			ytClient := cloneClientWithSafeRedirects(client, ep.YouTubePremiumURL, 2)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.YouTubePremiumURL, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			req.Header.Set("Accept-Language", "en-US,en;q=0.9")
			resp, err := ytClient.Do(req)
			obs := tracker.observation(ep.YouTubePremiumURL)
			if err != nil {
				mu.Lock()
				out.ytRoute = obs
				mu.Unlock()
				return
			}
			defer resp.Body.Close()
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 384*1024))
			if readErr != nil {
				raw = nil
			}
			finalURL := ""
			if resp.Request != nil && resp.Request.URL != nil {
				finalURL = resp.Request.URL.String()
			}
			if finalURL != "" && !sameProbeOrigin(ep.YouTubePremiumURL, finalURL) {
				raw = nil
			}
			gl, premOK, captcha := ParseYouTubePremiumSignal(resp.StatusCode, resp.Header.Get("Location"), finalURL, string(raw))

			mu.Lock()
			out.ytRoute = obs
			out.YouTubeStatus = resp.StatusCode
			if gl != "" {
				out.YouTubeGL = gl
			}
			if premOK != nil {
				out.YouTubePremiumOK = premOK
			}
			if captcha {
				out.GoogleCaptcha = true
			}
			mu.Unlock()
		}()
	}

	// 探针 B: Google 主站不跟随跳转，检查 /sorry/ 风控与明确 CN 跳转信号（绝不绕过人机验证），并追踪真实路由
	if isSafeGeoEndpoint(ep.GoogleCheckURL) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(parent, 3200*time.Millisecond)
			defer cancel()
			ctx, tracker := withProxyRouteTracker(ctx)

			noRedirClient := cloneClientNoRedirect(client)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.GoogleCheckURL, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			req.Header.Set("Accept-Language", "en-US,en;q=0.9")
			resp, err := noRedirClient.Do(req)
			obs := tracker.observation(ep.GoogleCheckURL)
			if err != nil {
				mu.Lock()
				out.gRoute = obs
				mu.Unlock()
				return
			}
			defer resp.Body.Close()
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			if readErr != nil {
				raw = nil
			}
			gRegion, captcha := ParseGoogleHomeSignal(resp.StatusCode, resp.Header.Get("Location"), string(raw))

			mu.Lock()
			out.gRoute = obs
			out.GoogleStatusCode = resp.StatusCode
			if gRegion != "" {
				out.GoogleRegion = gRegion
			}
			if captcha {
				out.GoogleCaptcha = true
			}
			mu.Unlock()
		}()
	}

	wg.Wait()
	return out
}

// ParseYouTubePremiumSignal 严格仅从 HTTP 200 且非风控/非同意页响应中提取 INNERTUBE_CONTEXT_GL 与可证实的 Premium 可用状态
func ParseYouTubePremiumSignal(statusCode int, location, finalURL, body string) (gl string, premiumOK *bool, captcha bool) {
	locLower := strings.ToLower(strings.TrimSpace(location))
	finalLower := strings.ToLower(strings.TrimSpace(finalURL))
	lower := strings.ToLower(body)

	// 1. 风控/人机验证页：立刻返回 captcha=true 并清零所有地区/可用性结论
	if statusCode == http.StatusTooManyRequests ||
		strings.Contains(locLower, "/sorry/") ||
		strings.Contains(finalLower, "/sorry/") ||
		strings.Contains(lower, "/sorry/index") ||
		strings.Contains(lower, "unusual traffic from your computer network") ||
		strings.Contains(lower, "g-recaptcha") {
		return "", nil, true
	}

	// 2. 欧盟同意页或登录拦截页：无可靠地区证据，诚实返回空
	if strings.Contains(locLower, "consent.youtube.com") ||
		strings.Contains(finalLower, "consent.youtube.com") ||
		strings.Contains(locLower, "accounts.google.com") ||
		strings.Contains(finalLower, "accounts.google.com") {
		return "", nil, false
	}

	// 3. 严格限制仅 HTTP 200 才解析正文（403/404/500 等错误页一律丢弃）
	if statusCode != http.StatusOK {
		return "", nil, false
	}

	if m := ytInnertubeGLRe.FindStringSubmatch(body); len(m) == 2 {
		gl = normalizeCountryCode(m[1])
	}

	return gl, premiumOfferStatus(lower, gl), false
}

// 仅采信套餐控件或显式的地区拒绝，忽略导航和脚本中的普通宣传文案。
func premiumOfferStatus(body, gl string) *bool {
	yes, no := true, false
	if strings.Contains(body, `"unlimitednotavailablerenderer":{`) {
		return &no
	}
	renderedOffer := strings.Contains(body, `"unlimitedoffersrenderer":{`) && strings.Contains(body, `"unlimitedofferbutton":{`)
	z := html.NewTokenizer(strings.NewReader(body))
	var visible strings.Builder
	var skip string
	var action, hasPremiumCTA, hasTrialCTA, inHeading, offerHeading bool
	for {
		t := z.Next()
		if t == html.ErrorToken {
			break
		}
		if t == html.StartTagToken || t == html.EndTagToken {
			tag, _ := z.TagName()
			name := string(tag)
			if skip != "" {
				if t == html.EndTagToken && name == skip {
					skip = ""
				}
				continue
			}
			switch name {
			case "script", "style", "nav", "noscript", "template", "title":
				if t == html.StartTagToken {
					skip = name
				}
			case "h1", "h2":
				inHeading = t == html.StartTagToken
			case "button", "yt-offer-module":
				action = t == html.StartTagToken
				for action {
					key, val, more := z.TagAttr()
					if string(key) == "disabled" || string(key) == "hidden" || (string(key) == "aria-disabled" && string(val) == "true") {
						action = false
					}
					if !more {
						break
					}
				}
			case "yt-unlimited-not-available":
				if t == html.StartTagToken {
					return &no
				}
			}
			continue
		}
		if t != html.TextToken || skip != "" {
			continue
		}
		txt := strings.TrimSpace(string(z.Text()))
		if txt == "" {
			continue
		}
		visible.WriteString(txt)
		visible.WriteByte(' ')
		switch txt {
		case "get youtube premium", "try youtube premium", "subscribe to youtube premium":
			hasPremiumCTA = hasPremiumCTA || action
			offerHeading = offerHeading || inHeading
		case "try it free", "try 1 month free":
			hasTrialCTA = hasTrialCTA || action
		}
	}
	text := strings.Join(strings.Fields(visible.String()), " ")
	for _, denial := range []string{
		"youtube premium is not available in your country", "youtube premium is not available in your region",
		"youtube premium 在您所在的国家/地区尚未推出", "youtube premium 在您所在的國家/地區尚未推出",
		"youtube premium 在您所在的地区不可用", "youtube premium 在您所在的地區無法使用",
		"youtube premium はお住まいの国ではご利用いただけません", "youtube premium은 현재 국가에서 이용할 수 없습니다",
		"youtube premium ist in deinem land nicht verfügbar", "youtube premium n'est pas disponible dans votre pays",
		"youtube premium no está disponible en tu país", "o youtube premium não está disponível no seu país",
		"подписка youtube premium недоступна в вашей стране",
	} {
		if strings.Contains(text, denial) {
			return &no
		}
	}
	if gl != "" && gl != "CN" && (renderedOffer || hasPremiumCTA || (offerHeading && hasTrialCTA)) {
		return &yes
	}
	return nil
}

// ParseGoogleHomeSignal 仅从 3xx 重定向头提取明确的 CN 信号，或从 429/sorry 响应识别人机验证风控（不误判普通 HK 跳转，不从错误页提取地区）
func ParseGoogleHomeSignal(statusCode int, location, body string) (region string, captcha bool) {
	locTrim := strings.TrimSpace(location)
	locLower := strings.ToLower(locTrim)
	lower := strings.ToLower(body)

	if statusCode == http.StatusTooManyRequests ||
		strings.Contains(locLower, "/sorry/") ||
		strings.Contains(lower, "/sorry/index") ||
		strings.Contains(lower, "unusual traffic from your computer network") {
		return "", true
	}

	// 仅解析标准 3xx 重定向中的显式 CN 地区信号
	switch statusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if u, err := url.Parse(locTrim); err == nil && (u.Scheme == "" || u.Scheme == "http" || u.Scheme == "https") && u.User == nil {
			host := strings.ToLower(u.Hostname())
			q := u.Query()
			if host == "google.cn" || strings.HasSuffix(host, ".google.cn") {
				return "CN", false
			}
			if (host == "" || host == "google.com" || strings.HasSuffix(host, ".google.com") || host == "google.com.hk" || strings.HasSuffix(host, ".google.com.hk")) &&
				(strings.EqualFold(q.Get("gws_rd"), "cn") || strings.EqualFold(q.Get("gl"), "cn")) {
				return "CN", false
			}
		}
	}

	return "", false
}

type multiSourceGeoBundle struct {
	Sources     []GeoSourceVerdict
	ISPBySource map[string]string
	City        string
	ASN         string
	Org         string
	ISP         string
	RIR         string
	RIRCountry  string
	Anycast     bool
}

type ipSBResp struct {
	IP              string `json:"ip"`
	Country         string `json:"country"`
	CountryCode     string `json:"country_code"`
	City            string `json:"city"`
	ASN             int    `json:"asn"`
	ASNOrganization string `json:"asn_organization"`
	Organization    string `json:"organization"`
	ISP             string `json:"isp"`
}

type rdapIPResp struct {
	Country string `json:"country"`
	Name    string `json:"name"`
	Handle  string `json:"handle"`
	Port43  string `json:"port43"`
}

// QueryMultiSourceGeo 并发查询 IPWhois / IPinfo / IP.SB (MaxMind) / RDAP (RIR) 四套独立 HTTPS 情报源
func QueryMultiSourceGeo(parent context.Context, client *http.Client, ipStr string, ep IPAuditEndpoints, breaker *sourceCircuitBreaker) multiSourceGeoBundle {
	var bundle multiSourceGeoBundle
	ipStr = exitIP(ipStr)
	if client == nil || ipStr == "" {
		return bundle
	}
	geoClient := cloneClientNoRedirect(client)
	matchesTarget := func(reported string) bool {
		return reported == "" || exitIP(reported) == ipStr
	}

	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		bySource    = make(map[string]GeoSourceVerdict, 4)
		ispBySource = make(map[string]string, 4)
		rirName     string
		rirCC       string
		isAnycast   bool
	)

	recordHTTPFail := func(source string, status int) {
		if status == http.StatusTooManyRequests || status >= 500 {
			breaker.recordUpstreamFail(source)
		}
	}
	recordNetFail := func(source string, err error) {
		if !isParentContextEnded(parent, err) {
			breaker.recordUpstreamFail(source)
		}
	}

	// 1. IPWhois
	if isSafeGeoEndpoint(ep.IPWhoisFmt) && breaker.allow("ipwhois") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			endpoint := fmt.Sprintf(ep.IPWhoisFmt, url.PathEscape(ipStr))
			if !isSafeGeoEndpoint(endpoint) {
				return
			}
			ctx, cancel := context.WithTimeout(parent, 3200*time.Millisecond)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			resp, err := geoClient.Do(req)
			if err != nil {
				recordNetFail("ipwhois", err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				recordHTTPFail("ipwhois", resp.StatusCode)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
			if err != nil {
				recordNetFail("ipwhois", err)
				return
			}
			var item ipWhoisResp
			if err := json.Unmarshal(raw, &item); err != nil {
				breaker.recordUpstreamFail("ipwhois")
				return
			}
			// 目标无记录/保留 IP 返回 success:false 不计为数据源故障
			if !item.Success {
				return
			}
			cc := normalizeCountryCode(item.CountryCode)
			if cc == "" || !matchesTarget(item.IP) {
				return
			}
			asn := ""
			if item.Connection.ASN > 0 {
				asn = fmt.Sprintf("AS%d", item.Connection.ASN)
			}
			org := firstNonEmptyNet(item.Connection.Org, item.Connection.ISP)
			breaker.recordOK("ipwhois")
			mu.Lock()
			bySource["ipwhois"] = GeoSourceVerdict{
				Source:      "ipwhois",
				Label:       "IPWhois",
				CountryCode: cc,
				Country:     strings.TrimSpace(item.Country),
				City:        strings.TrimSpace(item.City),
				ASN:         asn,
				Org:         org,
			}
			if isp := strings.TrimSpace(item.Connection.ISP); isp != "" {
				ispBySource["ipwhois"] = isp
			}
			mu.Unlock()
		}()
	}

	// 2. IPinfo
	if isSafeGeoEndpoint(ep.IPInfoFmt) && breaker.allow("ipinfo") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			endpoint := fmt.Sprintf(ep.IPInfoFmt, url.PathEscape(ipStr))
			if !isSafeGeoEndpoint(endpoint) {
				return
			}
			ctx, cancel := context.WithTimeout(parent, 3200*time.Millisecond)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			req.Header.Set("Accept", "application/json")
			resp, err := geoClient.Do(req)
			if err != nil {
				recordNetFail("ipinfo", err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				recordHTTPFail("ipinfo", resp.StatusCode)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
			if err != nil {
				recordNetFail("ipinfo", err)
				return
			}
			var item struct {
				IP      string `json:"ip"`
				City    string `json:"city"`
				Region  string `json:"region"`
				Country string `json:"country"`
				Org     string `json:"org"`
				Anycast bool   `json:"anycast"`
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				breaker.recordUpstreamFail("ipinfo")
				return
			}
			cc := normalizeCountryCode(item.Country)
			if cc == "" || !matchesTarget(item.IP) {
				return
			}
			asn, org := splitASField(item.Org)
			breaker.recordOK("ipinfo")
			mu.Lock()
			bySource["ipinfo"] = GeoSourceVerdict{
				Source:      "ipinfo",
				Label:       "IPinfo",
				CountryCode: cc,
				City:        strings.TrimSpace(item.City),
				ASN:         asn,
				Org:         org,
				Anycast:     item.Anycast,
			}
			if item.Anycast {
				isAnycast = true
			}
			mu.Unlock()
		}()
	}

	// 3. IP.SB (MaxMind 生态)
	if isSafeGeoEndpoint(ep.IPSBFmt) && breaker.allow("ipsb") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			endpoint := fmt.Sprintf(ep.IPSBFmt, url.PathEscape(ipStr))
			if !isSafeGeoEndpoint(endpoint) {
				return
			}
			ctx, cancel := context.WithTimeout(parent, 3200*time.Millisecond)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			req.Header.Set("Accept", "application/json")
			resp, err := geoClient.Do(req)
			if err != nil {
				recordNetFail("ipsb", err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				recordHTTPFail("ipsb", resp.StatusCode)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
			if err != nil {
				recordNetFail("ipsb", err)
				return
			}
			var item ipSBResp
			if err := json.Unmarshal(raw, &item); err != nil {
				breaker.recordUpstreamFail("ipsb")
				return
			}
			cc := normalizeCountryCode(item.CountryCode)
			if cc == "" || !matchesTarget(item.IP) {
				return
			}
			asn := ""
			if item.ASN > 0 {
				asn = fmt.Sprintf("AS%d", item.ASN)
			}
			org := firstNonEmptyNet(item.ASNOrganization, item.Organization, item.ISP)
			breaker.recordOK("ipsb")
			mu.Lock()
			bySource["ipsb"] = GeoSourceVerdict{
				Source:      "ipsb",
				Label:       "IP.SB",
				CountryCode: cc,
				Country:     strings.TrimSpace(item.Country),
				City:        strings.TrimSpace(item.City),
				ASN:         asn,
				Org:         org,
			}
			if isp := strings.TrimSpace(item.ISP); isp != "" {
				ispBySource["ipsb"] = isp
			}
			mu.Unlock()
		}()
	}

	// 4. RDAP (RIR 权威注册国家，识别原生注册地与广播漂移)
	if isSafeGeoEndpoint(ep.RDAPFmt) && breaker.allow("rdap") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			endpoint := fmt.Sprintf(ep.RDAPFmt, url.PathEscape(ipStr))
			if !isSafeGeoEndpoint(endpoint) {
				return
			}
			ctx, cancel := context.WithTimeout(parent, 3600*time.Millisecond)
			defer cancel()
			rdapClient := cloneClientWithSafeRedirects(client, endpoint, 3)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			req.Header.Set("Accept", "application/rdap+json, application/json")
			resp, err := rdapClient.Do(req)
			if err != nil {
				recordNetFail("rdap", err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				recordHTTPFail("rdap", resp.StatusCode)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			if err != nil {
				recordNetFail("rdap", err)
				return
			}
			var item rdapIPResp
			if err := json.Unmarshal(raw, &item); err != nil {
				breaker.recordUpstreamFail("rdap")
				return
			}
			cc := normalizeCountryCode(item.Country)
			finalHost := ""
			if resp.Request != nil && resp.Request.URL != nil {
				finalHost = resp.Request.URL.Hostname()
			}
			rir := detectRIRName(finalHost, item.Port43, item.Handle)
			if cc == "" && rir == "" {
				return
			}
			label := "RDAP"
			if rir != "" {
				label = "RIR · " + rir
			}
			breaker.recordOK("rdap")
			mu.Lock()
			bySource["rdap"] = GeoSourceVerdict{
				Source:      "rdap",
				Label:       label,
				CountryCode: cc,
				Org:         strings.TrimSpace(item.Name),
				RIR:         rir,
			}
			rirName = rir
			rirCC = cc
			mu.Unlock()
		}()
	}

	wg.Wait()

	for _, key := range []string{"ipwhois", "ipinfo", "ipsb", "rdap"} {
		if v, ok := bySource[key]; ok {
			bundle.Sources = append(bundle.Sources, v)
		}
	}
	geoCounts := make(map[string]int, 3)
	for _, key := range []string{"ipwhois", "ipinfo", "ipsb"} {
		if v, ok := bySource[key]; ok {
			if cc := normalizeCountryCode(v.CountryCode); cc != "" && !isRegionalMacroCode(cc) {
				geoCounts[cc]++
			}
		}
	}
	geoConsensusCC := pickConsensusCountry(geoCounts, "", normalizeCountryCode(rirCC))
	city, asn, org, isp := selectConsistentGeoMetadata(bundle.Sources, ispBySource, geoConsensusCC)
	bundle.ISPBySource = ispBySource
	bundle.City = city
	bundle.ASN = asn
	bundle.Org = org
	bundle.ISP = isp
	bundle.RIR = rirName
	bundle.RIRCountry = rirCC
	bundle.Anycast = isAnycast
	return bundle
}

// selectConsistentGeoMetadata 按固定数据源优先级（ipwhois -> ipsb -> ipinfo -> rdap）确定性选取元数据，
// 且城市严格要求来自与共识国家一致的情报源，杜绝网络返回顺序随机导致的跨国拼接（如 Shanghai, JP）。
func selectConsistentGeoMetadata(sources []GeoSourceVerdict, ispBySource map[string]string, consensusCC string) (city, asn, org, isp string) {
	byKey := make(map[string]GeoSourceVerdict, len(sources))
	for _, src := range sources {
		byKey[src.Source] = src
	}
	priority := []string{"ipwhois", "ipsb", "ipinfo", "rdap"}
	normCons := normalizeCountryCode(consensusCC)

	// 第一轮：仅从与共识国家一致的源按固定优先级提取城市、ASN、Org、ISP
	if normCons != "" {
		for _, key := range priority {
			src, ok := byKey[key]
			if !ok {
				continue
			}
			if normalizeCountryCode(src.CountryCode) != normCons {
				continue
			}
			if city == "" && strings.TrimSpace(src.City) != "" {
				city = strings.TrimSpace(src.City)
			}
			if asn == "" && strings.TrimSpace(src.ASN) != "" {
				asn = strings.TrimSpace(src.ASN)
			}
			if org == "" && strings.TrimSpace(src.Org) != "" {
				org = strings.TrimSpace(src.Org)
			}
			if isp == "" && ispBySource != nil && strings.TrimSpace(ispBySource[key]) != "" {
				isp = strings.TrimSpace(ispBySource[key])
			}
		}
	}

	// 第二轮：若共识国家源缺少 ASN/Org/ISP（路由层属性），按固定优先级补全，但绝不跨国借用 City
	for _, key := range priority {
		src, ok := byKey[key]
		if !ok {
			continue
		}
		if normCons == "" && city == "" && strings.TrimSpace(src.City) != "" {
			city = strings.TrimSpace(src.City)
		}
		if asn == "" && strings.TrimSpace(src.ASN) != "" {
			asn = strings.TrimSpace(src.ASN)
		}
		if org == "" && strings.TrimSpace(src.Org) != "" {
			org = strings.TrimSpace(src.Org)
		}
		if isp == "" && ispBySource != nil && strings.TrimSpace(ispBySource[key]) != "" {
			isp = strings.TrimSpace(ispBySource[key])
		}
	}
	return city, asn, org, isp
}

// EvaluateCNSendVerdict 基于显式证据评估送中、广播漂移与原生归属结论：
//   - 未知目标 IP 绝不下任何确定性归属结论；
//   - 明确观测到路由分裂（NO_PROXY/例外分流）或双回显出口分裂时禁止合并归因至单一 IP；
//   - 归因“已送中/疑似送中”要求实际定位源（GeoIP/Cloudflare）多数指向海外，单一 RDAP 注册地或少数海外冲突绝不误报送中；
//   - Google 与 YouTube 独立评估，任一判 CN 绝不判 clean，风控 CAPTCHA 时绝不判 clean；
//   - 实测与纯多库模式均要求 >= 2 个具体国家码独立源且零国家冲突（含 Cloudflare 非 CN 冲突）才可判 clean。
func EvaluateCNSendVerdict(ev CNSendEvidence) (status CNSendStatus, reasonCode string, consensusCC string) {
	ipStr := strings.TrimSpace(ev.IP)
	if net.ParseIP(ipStr) == nil {
		return CNSendUnverified, "exit_ip_unavailable", ""
	}
	if _, _, reserved := isNonPublicOrReservedIP(ipStr); reserved {
		return CNSendPrivate, "private_ip", ""
	}

	var (
		rirCC          string // 仅具体国家码（排除 EU/AP 宏区）
		geoCounts      = make(map[string]int, 4)
		cnGeoCount     int
		nonCNGeoCount  int
		cfCC           string
		specificSrcCnt int // 具体国家码独立非 Google/YouTube 源数量
	)
	seenSources := make(map[string]bool, 5)
	for _, src := range ev.Sources {
		cc := normalizeCountryCode(src.CountryCode)
		if cc == "" || isRegionalMacroCode(cc) || seenSources[src.Source] {
			continue
		}
		seenSources[src.Source] = true
		switch src.Source {
		case "rdap":
			rirCC = cc
			specificSrcCnt++
		case "ipwhois", "ipinfo", "ipsb":
			geoCounts[cc]++
			specificSrcCnt++
			if cc == "CN" {
				cnGeoCount++
			} else {
				nonCNGeoCount++
			}
		case "cloudflare":
			cfCC = cc
			specificSrcCnt++
		}
	}

	consensusCC = pickConsensusCountry(geoCounts, cfCC, rirCC)
	proven := ev.SameExitProven && ev.Google.confirmsIP(ipStr)

	// 区分“实际定位源（GeoIP + Cloudflare）”与“注册国家（RIR/RDAP）”：
	// 注册国家本身不能证明物理出口在海外，仅当实际定位源多数指向海外时才构成强海外出口前提
	locNonCNCount := nonCNGeoCount
	locCNCount := cnGeoCount
	if cfCC != "" {
		if cfCC == "CN" {
			locCNCount++
		} else {
			locNonCNCount++
		}
	}
	overseasLocationMajority := locNonCNCount > locCNCount

	cnEvidenceCount := locCNCount
	if rirCC == "CN" {
		cnEvidenceCount++
	}
	overseasEvidenceCount := locNonCNCount
	if rirCC != "" && rirCC != "CN" {
		overseasEvidenceCount++
	}

	// 中国大陆原生 IP 需满足：至少 2 个独立源支持 CN 且明显多于海外源（且 RIR=CN 或零海外源冲突）
	isNativeCN := cnEvidenceCount >= 2 && cnEvidenceCount > overseasEvidenceCount && (rirCC == "CN" || overseasEvidenceCount == 0)

	ytCC := normalizeCountryCode(ev.Google.YouTubeGL)
	gCC := normalizeCountryCode(ev.Google.GoogleRegion)
	if isRegionalMacroCode(ytCC) {
		ytCC = ""
	}
	if isRegionalMacroCode(gCC) {
		gCC = ""
	}
	anyGoogleCN := ytCC == "CN" || gCC == "CN"
	googleYouTubeConflict := ytCC != "" && gCC != "" && ytCC != gCC

	// 1. 实测模式若明确观测到代理/直连路由分裂或双回显出口分裂，禁止合并归因至单一 IP
	if ev.LiveMode && ev.RouteSplit {
		return CNSendUnverified, "route_split_detected", consensusCC
	}
	if ev.LiveMode && ev.ExitSplit {
		return CNSendUnverified, "split_exit_detected", consensusCC
	}

	// 2. 明确的中国大陆原生 IP（国内宽带/机房），绝不误报为“送中”
	if isNativeCN {
		return CNSendNativeCN, "native_cn_ip", "CN"
	}

	// 3. 实测模式：检查 Google 主站与 YouTube 的独立 CN 信号（要求实际定位多数在海外，绝不让 RDAP=US 覆盖全量 CN 定位）
	if ev.LiveMode {
		if anyGoogleCN && overseasLocationMajority {
			if googleYouTubeConflict {
				return CNSendSuspected, "google_youtube_cn_conflict", consensusCC
			}
			if proven && !ev.Google.GoogleCaptcha && consensusCC != "CN" && locNonCNCount >= 2 {
				return CNSendConfirmed, "google_cn_on_overseas_ip", consensusCC
			}
			return CNSendSuspected, "channel_google_cn_unproven_exit", consensusCC
		}
		if ev.Google.GoogleCaptcha {
			return CNSendUnverified, "google_captcha", consensusCC
		}
	}

	// 4. 第三方 GeoIP / Cloudflare 出现 CN 冲突（主流定位/综合证据在海外，但已有部分库标成 CN）
	if (overseasLocationMajority || (nonCNGeoCount > 0 && overseasEvidenceCount > cnEvidenceCount)) && (cnGeoCount > 0 || cfCC == "CN") {
		if ev.LiveMode && !anyGoogleCN && (ytCC != "" || gCC != "") && !googleYouTubeConflict {
			return CNSendGeoCN, "geo_db_cn_google_ok", consensusCC
		}
		return CNSendGeoCN, "geo_db_cn_conflict", consensusCC
	}

	// 5. 实测模式下未拿到 Google / YouTube 实测地区码时，绝不虚报“已验证未送中”
	if ev.LiveMode && ytCC == "" && gCC == "" {
		if overseasLocationMajority || overseasEvidenceCount > 0 {
			return CNSendUnverified, "google_probe_unavailable", consensusCC
		}
		return CNSendUnverified, "probe_failed", consensusCC
	}

	// 6. 实测模式下 Google 与 YouTube 彼此地区冲突 -> 跨区漂移
	if ev.LiveMode && googleYouTubeConflict {
		return CNSendBroadcast, "google_region_drift", consensusCC
	}

	// 7. 广播 / 跨区漂移检测（含各 GeoIP 库不一致、Cloudflare 地区与共识国家冲突、RIR 注册地与定位地不同）
	if len(geoCounts) > 1 {
		return CNSendBroadcast, "geo_country_mismatch", consensusCC
	}
	if cfCC != "" && (cfCC != consensusCC || (len(geoCounts) > 0 && geoCounts[cfCC] == 0)) {
		return CNSendBroadcast, "geo_country_mismatch", consensusCC
	}
	if rirCC != "" && consensusCC != "" && rirCC != consensusCC {
		return CNSendBroadcast, "rir_broadcast_drift", consensusCC
	}
	liveCC := ytCC
	if gCC != "" {
		liveCC = gCC
	}
	if ev.LiveMode && liveCC != "" && consensusCC != "" && liveCC != consensusCC && liveCC != "CN" {
		return CNSendBroadcast, "google_region_drift", consensusCC
	}

	// 8. 正常海外判定：实测与纯多库模式均严格要求 >= 2 个具体国家码独立非 Google 源且实际定位多数在海外
	if ev.LiveMode {
		if liveCC != "" && liveCC != "CN" && overseasLocationMajority && specificSrcCnt >= 2 {
			if consensusCC == "" {
				consensusCC = liveCC
			}
			if proven {
				return CNSendClean, "live_google_clean", consensusCC
			}
			return CNSendClean, "channel_google_clean", consensusCC
		}
		return CNSendUnverified, "single_source_only", consensusCC
	}

	// 纯多库模式（!liveMode）：严格要求至少 2 个独立具体国家码源交叉一致且实际定位在海外
	if specificSrcCnt >= 2 && overseasLocationMajority {
		return CNSendClean, "geo_consensus_overseas", consensusCC
	}
	if specificSrcCnt == 1 {
		return CNSendUnverified, "single_source_only", consensusCC
	}
	return CNSendUnverified, "no_verdict_sources", consensusCC
}

func pickConsensusCountry(geoCounts map[string]int, cfCC, rirCC string) string {
	// 实际定位票优先。平票先看回显，再看注册地，最终按国家码稳定排序。
	if len(geoCounts) == 0 && cfCC == "" {
		return rirCC
	}
	counts := make(map[string]int, len(geoCounts)+1)
	nonCN := 0
	for cc, n := range geoCounts {
		counts[cc] = n
		if cc != "CN" {
			nonCN += n
		}
	}
	if cfCC != "" {
		counts[cfCC]++
		if cfCC != "CN" {
			nonCN++
		}
	}
	best := ""
	rank := func(cc string) int {
		if cc == cfCC {
			return 2
		}
		if cc == rirCC {
			return 1
		}
		return 0
	}
	for cc, n := range counts {
		if cc == "CN" && nonCN > n {
			continue
		}
		if best == "" || n > counts[best] || (n == counts[best] && (rank(cc) > rank(best) || (rank(cc) == rank(best) && cc < best))) {
			best = cc
		}
	}
	return best
}

func isRegionalMacroCode(cc string) bool {
	return cc == "EU" || cc == "AP"
}

func normalizeCountryCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if len(s) != 2 {
		return ""
	}
	if s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return ""
	}
	if s == "XX" || s == "ZZ" || s == "T1" {
		return ""
	}
	return s
}

func detectRIRName(host, port43, handle string) string {
	hay := strings.ToLower(host + " " + port43 + " " + handle)
	switch {
	case strings.Contains(hay, "arin"):
		return "ARIN"
	case strings.Contains(hay, "apnic"):
		return "APNIC"
	case strings.Contains(hay, "ripe"):
		return "RIPE"
	case strings.Contains(hay, "lacnic"):
		return "LACNIC"
	case strings.Contains(hay, "afrinic"):
		return "AFRINIC"
	default:
		return ""
	}
}

func cloneClientNoRedirect(base *http.Client) *http.Client {
	cp := *base
	cp.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cp
}

func cloneClientWithSafeRedirects(base *http.Client, originEndpoint string, maxHops int) *http.Client {
	bootstrap := sameProbeOrigin(originEndpoint, "https://rdap.org")
	cp := *base
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxHops || req.URL == nil || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		allowed := sameProbeOrigin(originEndpoint, req.URL.String())
		if !allowed && bootstrap && req.URL.Scheme == "https" && (req.URL.Port() == "" || req.URL.Port() == "443") {
			// IANA IPv4/IPv6 RDAP bootstrap 的 HTTPS 注册局。其他探针仅允许同源跳转。
			switch strings.ToLower(req.URL.Hostname()) {
			case "rdap.afrinic.net", "rdap.apnic.net", "rdap.arin.net", "rdap.db.ripe.net", "rdap.lacnic.net":
				allowed = true
			}
		}
		if !allowed {
			return http.ErrUseLastResponse
		}
		// 通用诊断客户端默认停在第一跳。这里已完成逐跳校验。
		return nil
	}
	return &cp
}

// FormatIPAuditReport 生成脱敏的纯文本多行检测报告（全量剥离代理凭据、查询参数及可选隐私打码）
func FormatIPAuditReport(results []IPAuditResult, privacyMask bool) string {
	var b strings.Builder
	sum := BuildIPAuditSummary(results)
	fmt.Fprintf(&b, "AgentDeck IP Audit Report (%d total | sent_cn=%d suspected=%d geo_cn=%d broadcast=%d clean=%d native_cn=%d unverified=%d private=%d running=%d)\n",
		sum.Total, sum.SentCN, sum.Suspected, sum.GeoCN, sum.Broadcast, sum.Clean, sum.NativeCN, sum.Unverified, sum.Private, sum.Running)
	for _, r := range results {
		target := formatAuditTargetSafe(r.Input, privacyMask)
		label := formatAuditLabelSafe(r.Input.Label, privacyMask)
		ipDisp := r.ResolvedIP
		if privacyMask && ipDisp != "" {
			ipDisp = MaskIPPrivacy(ipDisp)
		}
		var srcParts []string
		for _, src := range r.Sources {
			if src.CountryCode != "" {
				srcParts = append(srcParts, src.Label+":"+src.CountryCode)
			} else if src.Challenge {
				srcParts = append(srcParts, src.Label+":CAPTCHA")
			}
		}
		mode := "DB"
		if r.LiveMode {
			mode = "LIVE"
		}
		fmt.Fprintf(&b, "- [%s][%s] %s", strings.ToUpper(string(r.Status)), mode, target)
		if ipDisp != "" && ipDisp != target {
			fmt.Fprintf(&b, " -> %s", ipDisp)
		}
		if label != "" {
			fmt.Fprintf(&b, " (%s)", label)
		}
		if r.ReasonCode != "" {
			fmt.Fprintf(&b, " | reason=%s", r.ReasonCode)
		}
		if r.LiveMode {
			fmt.Fprintf(&b, " | same_exit_proven=%t", r.SameExitProven)
		}
		if r.ConsensusCountry != "" {
			fmt.Fprintf(&b, " | region=%s", r.ConsensusCountry)
		}
		if r.YouTubeRegionCode != "" {
			fmt.Fprintf(&b, " | youtube=%s", r.YouTubeRegionCode)
		}
		if r.GoogleRegionCode != "" {
			fmt.Fprintf(&b, " | google=%s", r.GoogleRegionCode)
		}
		if r.ASN != "" || r.Org != "" {
			fmt.Fprintf(&b, " | %s %s", formatAuditLabelSafe(r.ASN, privacyMask), formatAuditLabelSafe(r.Org, privacyMask))
		}
		if len(srcParts) > 0 {
			fmt.Fprintf(&b, " | %s", strings.Join(srcParts, ", "))
		}
		if r.LatencyMs > 0 {
			fmt.Fprintf(&b, " | %dms", r.LatencyMs)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// FormatIPAuditCSV 生成脱敏的 CSV 文本，便于直接粘贴至表格软件做批量筛选
func FormatIPAuditCSV(results []IPAuditResult, privacyMask bool) string {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{
		"target", "label", "mode", "same_exit_proven", "resolved_ip", "status", "reason",
		"consensus_country", "youtube_region", "google_region", "rir", "rir_country",
		"asn", "org", "network_type", "sources", "latency_ms",
	})
	for _, r := range results {
		target := formatAuditTargetSafe(r.Input, privacyMask)
		label := formatAuditLabelSafe(r.Input.Label, privacyMask)
		ipDisp := r.ResolvedIP
		if privacyMask && ipDisp != "" {
			ipDisp = MaskIPPrivacy(ipDisp)
		}
		mode := "ip_db"
		if r.LiveMode {
			mode = "live_exit"
		}
		var srcParts []string
		for _, src := range r.Sources {
			if src.CountryCode != "" {
				srcParts = append(srcParts, src.Source+"="+src.CountryCode)
			} else if src.Challenge {
				srcParts = append(srcParts, src.Source+"=captcha")
			}
		}
		row := []string{
			target,
			label,
			mode,
			fmt.Sprintf("%v", r.SameExitProven),
			ipDisp,
			string(r.Status),
			r.ReasonCode,
			r.ConsensusCountry,
			r.YouTubeRegionCode,
			r.GoogleRegionCode,
			r.RIR,
			r.RIRCountry,
			redactAuditText(r.ASN),
			redactAuditText(r.Org),
			r.NetworkType,
			strings.Join(srcParts, ";"),
			fmt.Sprintf("%d", r.LatencyMs),
		}
		for i := range row {
			if privacyMask {
				row[i] = MaskIPsInText(row[i])
			}
			row[i] = sanitizeCSVCell(row[i])
		}
		_ = w.Write(row)
	}
	w.Flush()
	return strings.TrimRight(b.String(), "\n")
}

// sanitizeCSVCell 中和电子表格公式注入（以 =/+/-/ @ / 制表符 / 回车开头的单元格统一加单引号前缀）
func sanitizeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	first := s[0]
	trimmedLeft := strings.TrimLeft(s, " \t\r\n")
	if first == '=' || first == '+' || first == '-' || first == '@' || first == '\t' || first == '\r' ||
		(trimmedLeft != "" && (trimmedLeft[0] == '=' || trimmedLeft[0] == '+' || trimmedLeft[0] == '-' || trimmedLeft[0] == '@')) {
		return "'" + s
	}
	return s
}

func formatAuditTargetSafe(in IPAuditInput, privacyMask bool) string {
	disp := SanitizeAuditURL(in.DisplayTarget)
	if !privacyMask {
		return disp
	}
	if net.ParseIP(disp) != nil {
		return MaskIPPrivacy(disp)
	}
	if host, port, err := net.SplitHostPort(disp); err == nil && net.ParseIP(strings.Trim(host, "[]")) != nil {
		return net.JoinHostPort(MaskIPPrivacy(strings.Trim(host, "[]")), port)
	}
	if strings.Contains(disp, "://") {
		if u, err := url.Parse(disp); err == nil && net.ParseIP(u.Hostname()) != nil {
			maskedHost := MaskIPPrivacy(u.Hostname())
			if p := u.Port(); p != "" {
				u.Host = net.JoinHostPort(maskedHost, p)
			} else {
				u.Host = maskedHost
			}
			return u.String()
		}
	}
	return MaskIPsInText(disp)
}

func formatAuditLabelSafe(label string, privacyMask bool) string {
	clean := SanitizeAuditLabel(label)
	if privacyMask {
		clean = MaskIPsInText(clean)
	}
	return clean
}
