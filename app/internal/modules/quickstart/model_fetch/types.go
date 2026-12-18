package modelfetch

import (
	"net/http"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/modules/quickstart/relay_dir"
)

// ModelInfo 描述从上游或中转站发现的单个模型及其能力元数据
type ModelInfo struct {
	ID                     string   `json:"id"`
	DisplayName            string   `json:"displayName,omitempty"`
	OwnedBy                string   `json:"ownedBy,omitempty"`
	ContextWindow          int      `json:"contextWindow,omitempty"`
	MaxContextWindow       int      `json:"maxContextWindow,omitempty"`
	EffectiveWindowPercent int      `json:"effectiveWindowPercent,omitempty"`
	AutoCompactTokenLimit  *int64   `json:"autoCompactTokenLimit,omitempty"`
	MaxOutputTokens        int      `json:"maxOutputTokens,omitempty"`
	ReasoningLevels        []string `json:"reasoningLevels,omitempty"`
	EndpointTypes          []string `json:"endpointTypes,omitempty"`
	IsNonChat              bool     `json:"isNonChat,omitempty"`
}

// FetchRequest 控制向上游中转站拉取模型列表或探活的请求参数
type FetchRequest struct {
	ProbeCodex        bool
	CodexVersion      string
	BaseURL           string
	APIKey            string
	Model             string
	Protocol          appcfg.Protocol
	ModelsURLOverride string
	IncludeNonChat    bool
	CustomHeaders     map[string]string
	Timeout           time.Duration
	Client            *http.Client
}

// FetchResult 返回规范化去重后的模型列表及诊断元数据
type FetchResult struct {
	BaseURL         string
	CodexCatalogURL string
	Models          []ModelInfo `json:"models"`
	FilteredNonChat int         `json:"filteredNonChat"`
	UsedURL         string      `json:"usedUrl"`
	LatencyMs       int         `json:"latencyMs"`
	ProtocolScoped  bool        `json:"protocolScoped"`
}

// BalanceInfo 表示通过中转站或官方余额接口查到的 Key 有效性及余额状态
type BalanceInfo struct {
	Supported     bool                 `json:"supported"`
	Valid         bool                 `json:"valid"`
	InvalidReason string               `json:"invalidReason,omitempty"`
	Currency      string               `json:"currency,omitempty"` // USD | CNY
	Remaining     float64              `json:"remaining"`
	Total         float64              `json:"total"`
	Used          float64              `json:"used"`
	Unlimited     bool                 `json:"unlimited,omitempty"`
	ExpireAt      string               `json:"expireAt,omitempty"`
	Adapter       relaydir.AdapterKind `json:"adapter,omitempty"`
}

// RelayGroupInfo 描述支持多分组中转站（如 llysc/Nexus）下可供用户一键选择的分组路由
type RelayGroupInfo struct {
	ID             string                     `json:"id"`
	Slug           string                     `json:"slug"`
	Name           string                     `json:"name"`
	Description    string                     `json:"description,omitempty"`
	Unified        bool                       `json:"unified,omitempty"`
	Endpoints      map[appcfg.Protocol]string `json:"endpoints,omitempty"`
	AccEndpoints   map[appcfg.Protocol]string `json:"accEndpoints,omitempty"`
	Models         []string                   `json:"models,omitempty"`
	ClaudeCodeOnly bool                       `json:"claudeCodeOnly,omitempty"`
}

// KeyInspectResult 聚合一次 Key 深度探测得到的余额、分组路由与加速域名信息
type KeyInspectResult struct {
	Adapter        relaydir.AdapterKind `json:"adapter"`
	Balance        BalanceInfo          `json:"balance"`
	Groups         []RelayGroupInfo     `json:"groups,omitempty"`
	UnifiedBaseURL string               `json:"unifiedBaseUrl,omitempty"`
	UnifiedAccURL  string               `json:"unifiedAccUrl,omitempty"`
	LatencyMs      int                  `json:"latencyMs"`
}

// ProbeCategory 对端到端连通性检测失败原因做统一语义归类，便于界面给小白清晰排障提示
type ProbeCategory string

const (
	ProbeOK          ProbeCategory = "ok"
	ProbeAuth        ProbeCategory = "auth"
	ProbeQuota       ProbeCategory = "quota"
	ProbeNotFound    ProbeCategory = "not_found"
	ProbeRateLimit   ProbeCategory = "rate_limit"
	ProbeServerError ProbeCategory = "server_error"
	ProbeNetwork     ProbeCategory = "network"
)

// ProbeResult 描述一次轻量级连通性与鉴权验证的结果
type ProbeResult struct {
	OK         bool          `json:"ok"`
	StatusCode int           `json:"statusCode"`
	LatencyMs  int           `json:"latencyMs"`
	Category   ProbeCategory `json:"category"`
	UsedURL    string        `json:"usedUrl,omitempty"`
	ModelCount int           `json:"modelCount,omitempty"`
	Detail     string        `json:"detail,omitempty"`
	ErrorCode  string        `json:"errorCode,omitempty"`
}
