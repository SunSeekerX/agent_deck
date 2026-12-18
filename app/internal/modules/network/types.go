package netcheck

import (
	"time"

	"agent_deck/internal/kit/i18n"
)

// Category 标识分层网络诊断中的目标分组
type Category string

const (
	CatDomestic  Category = "domestic"
	CatGlobal    Category = "global"
	CatRegistry  Category = "registry"
	CatAIAPI     Category = "ai_api"
	CatAgentSite Category = "agent_site"
	CatCustom    Category = "custom"
)

// CategoryLabel 返回分组本地化显示名
func CategoryLabel(cat Category) string {
	switch cat {
	case CatDomestic:
		return i18n.T("t_net_cat_domestic")
	case CatGlobal:
		return i18n.T("t_net_cat_global")
	case CatRegistry:
		return i18n.T("t_net_cat_registry")
	case CatAIAPI:
		return i18n.T("t_net_cat_ai_api")
	case CatAgentSite:
		return i18n.T("t_net_cat_agent_site")
	case CatCustom:
		return i18n.T("t_net_cat_custom")
	default:
		return string(cat)
	}
}

// AllCategories 定义默认分组列表（保留向后兼容）
var AllCategories = []Category{
	CatDomestic,
	CatGlobal,
	CatRegistry,
	CatAIAPI,
	CatAgentSite,
}

// OrderedCategories 按当前活跃语言的区域偏好返回分层诊断展示顺序
func OrderedCategories() []Category {
	if i18n.PreferChineseRegion(i18n.Active()) {
		return []Category{CatDomestic, CatGlobal, CatRegistry, CatAIAPI, CatAgentSite}
	}
	return []Category{CatGlobal, CatAIAPI, CatAgentSite, CatRegistry, CatDomestic}
}

// ProxyMode 控制网络检测所采用的代理模式
type ProxyMode string

const (
	ProxyAuto   ProxyMode = "auto"   // 跟随系统/环境代理
	ProxyDirect ProxyMode = "direct" // 强制直连（绕过代理）
	ProxyCustom ProxyMode = "custom" // 使用用户指定的 HTTP/HTTPS/SOCKS5 代理
)

// ProbeStatus 表示单条网络探测结果的状态级别
type ProbeStatus string

const (
	StatusPending ProbeStatus = "pending"
	StatusRunning ProbeStatus = "running"
	StatusOK      ProbeStatus = "ok"      // 2xx / 3xx 正常连通
	StatusAuthOK  ProbeStatus = "auth_ok" // 400/401/403/404/405 等：链路与 TLS 畅通，仅服务端鉴权/防护响应
	StatusWarn    ProbeStatus = "warn"    // 429 / 5xx 或超高延迟
	StatusFail    ProbeStatus = "fail"    // DNS / TCP / TLS / 超时 / 代理异常
)

// ProbeTarget 描述单个网络连通性探测目标
type ProbeTarget struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    Category `json:"category"`
	URL         string   `json:"url"`
	AgentID     string   `json:"agentId,omitempty"`
	PreferGET   bool     `json:"preferGet,omitempty"`
	Description string   `json:"description,omitempty"`
}

// ProbeResult 记录单次探测的分段耗时、状态码、解析 IP 与失败分类
type ProbeResult struct {
	Target          ProbeTarget       `json:"target"`
	Status          ProbeStatus       `json:"status"`
	Reachable       bool              `json:"reachable"`
	StatusCode      int               `json:"statusCode,omitempty"`
	StatusLabel     string            `json:"statusLabel,omitempty"`
	DNSms           int64             `json:"dnsMs,omitempty"`
	TCPms           int64             `json:"tcpMs,omitempty"`
	TLSms           int64             `json:"tlsMs,omitempty"`
	TTFBms          int64             `json:"ttfbMs,omitempty"`
	TotalMs         int64             `json:"totalMs,omitempty"`
	ResolvedIP      string            `json:"resolvedIp,omitempty"`
	ErrorCode       string            `json:"errorCode,omitempty"`
	ErrorKind       string            `json:"errorKind,omitempty"`
	ErrorDetail     string            `json:"errorDetail,omitempty"`
	ErrorDetailKey  string            `json:"errorDetailKey,omitempty"`
	ErrorDetailArgs map[string]string `json:"errorDetailArgs,omitempty"`
	ErrorCause      string            `json:"errorCause,omitempty"`
	ViaProxy        string            `json:"viaProxy,omitempty"`
	CheckedAt       time.Time         `json:"checkedAt"`
}

// ExitIPInfo 记录轻量探测到的国内外出口 IP 与地区概览
type ExitIPInfo struct {
	DomesticIP  string `json:"domesticIp,omitempty"`
	DomesticLoc string `json:"domesticLoc,omitempty"`
	GlobalIP    string `json:"globalIp,omitempty"`
	GlobalLoc   string `json:"globalLoc,omitempty"`
	GlobalColo  string `json:"globalColo,omitempty"`
}

// CategorySummary 汇总单个分组的连通率与平均耗时
type CategorySummary struct {
	Category  Category `json:"category"`
	Label     string   `json:"label"`
	Total     int      `json:"total"`
	Reachable int      `json:"reachable"`
	Failed    int      `json:"failed"`
	Pending   int      `json:"pending,omitempty"`
	AvgMs     int64    `json:"avgMs"`
}

// CheckSummary 汇总一次全量网络检查的全局统计与中文诊断建议
type CheckSummary struct {
	Total      int                          `json:"total"`
	Reachable  int                          `json:"reachable"`
	Failed     int                          `json:"failed"`
	Pending    int                          `json:"pending,omitempty"`
	AvgMs      int64                        `json:"avgMs"`
	ByCategory map[Category]CategorySummary `json:"byCategory"`
	Headline   string                       `json:"headline"`
	Advice     string                       `json:"advice"`
}

// CheckReport 完整记录一次网络分层与 Agent 官网检测快照
type CheckReport struct {
	Mode           ProxyMode     `json:"mode"`
	EffectiveProxy string        `json:"effectiveProxy,omitempty"`
	ProxySource    string        `json:"proxySource,omitempty"`
	StartedAt      time.Time     `json:"startedAt"`
	FinishedAt     time.Time     `json:"finishedAt"`
	ElapsedMs      int64         `json:"elapsedMs"`
	ExitIP         ExitIPInfo    `json:"exitIp"`
	Results        []ProbeResult `json:"results"`
	Summary        CheckSummary  `json:"summary"`
}

// Options 控制单次或批量网络检查行为
type Options struct {
	AutoProxy     *AutoProxySnapshot `json:"-"`
	Mode          ProxyMode
	CustomProxy   string
	Timeout       time.Duration
	Concurrency   int
	IncludeExitIP bool
}

// ProgressEvent 用于在并发检测期间实时向 UI 回传单条进度或提前就绪的出口 IP
type ProgressEvent struct {
	Done   int
	Total  int
	Latest ProbeResult
	ExitIP *ExitIPInfo
}
