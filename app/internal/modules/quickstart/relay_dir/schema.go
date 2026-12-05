package relaydir

import (
	"time"

	"agent_deck/internal/core/config"
)

// SchemaVersion 为中转站目录 JSON 协议主版本
const SchemaVersion = 1

// ProtocolScheme 为 AgentDeck 自有 DeepLink URL Scheme
const ProtocolScheme = "agentdeck"

// Tier 标识中转站或供应商在目录中的信度与生态分层
type Tier string

const (
	TierOfficial          Tier = "official"
	TierFeaturedEcosystem Tier = "featured_ecosystem"
	TierRelayVerified     Tier = "relay_verified"
	TierCNCloud           Tier = "cn_cloud"
	TierCommunity         Tier = "community"
)

// AdapterKind 标识中转站后台生态适配器类型，用于增强余额、分组与线路识别
type AdapterKind string

const (
	AdapterGeneric     AdapterKind = "generic"
	AdapterLLYSC       AdapterKind = "llysc"
	AdapterNewAPI      AdapterKind = "new_api"
	AdapterSub2API     AdapterKind = "sub2api"
	AdapterOpenRouter  AdapterKind = "openrouter"
	AdapterSiliconFlow AdapterKind = "siliconflow"
	AdapterDeepSeek    AdapterKind = "deepseek"
)

// DirectoryBundle 为内置基线、在线同步包与用户自定义导出的统一 JSON/YAML 格式
type DirectoryBundle struct {
	SchemaVersion int          `json:"schema_version" yaml:"schema_version"`
	Version       string       `json:"version" yaml:"version"`
	UpdatedAt     string       `json:"updated_at,omitempty" yaml:"updated_at,omitempty"`
	Providers     []RelayEntry `json:"providers" yaml:"providers"`
}

// RelayEntry 描述单个中转站、聚合网关、大厂套餐或官方直连条目
type RelayEntry struct {
	ID                   string                     `json:"id" yaml:"id"`
	Name                 string                     `json:"name" yaml:"name"`
	Vendor               string                     `json:"vendor,omitempty" yaml:"vendor,omitempty"`
	Description          string                     `json:"description,omitempty" yaml:"description,omitempty"`
	DescMap              map[string]string          `json:"desc_map,omitempty" yaml:"desc_map,omitempty"`
	Tier                 Tier                       `json:"tier" yaml:"tier"`
	Adapter              AdapterKind                `json:"adapter,omitempty" yaml:"adapter,omitempty"`
	Region               string                     `json:"region,omitempty" yaml:"region,omitempty"` // cn_direct | cn_and_global | global | local
	Homepage             string                     `json:"homepage,omitempty" yaml:"homepage,omitempty"`
	APIKeyURL            string                     `json:"api_key_url,omitempty" yaml:"api_key_url,omitempty"`
	Protocols            []appcfg.Protocol          `json:"protocols" yaml:"protocols"`
	Endpoints            map[appcfg.Protocol]string `json:"endpoints,omitempty" yaml:"endpoints,omitempty"`
	EndpointCandidates   []string                   `json:"endpoint_candidates,omitempty" yaml:"endpoint_candidates,omitempty"`
	DefaultModels        map[appcfg.Protocol]string `json:"default_models,omitempty" yaml:"default_models,omitempty"`
	FastModels           map[appcfg.Protocol]string `json:"fast_models,omitempty" yaml:"fast_models,omitempty"`
	ClaudeAPIKeyField    string                     `json:"claude_api_key_field,omitempty" yaml:"claude_api_key_field,omitempty"` // ANTHROPIC_AUTH_TOKEN | ANTHROPIC_API_KEY
	SupportsPublicGroups string                     `json:"supports_public_groups,omitempty" yaml:"supports_public_groups,omitempty"`
	SupportsKeyQuery     string                     `json:"supports_key_query,omitempty" yaml:"supports_key_query,omitempty"`
	IsTemplate           bool                       `json:"is_template,omitempty" yaml:"is_template,omitempty"`
	IsSponsor            bool                       `json:"is_sponsor,omitempty" yaml:"is_sponsor,omitempty"`
	SponsorNote          string                     `json:"sponsor_note,omitempty" yaml:"sponsor_note,omitempty"`
	Sources              []string                   `json:"sources,omitempty" yaml:"sources,omitempty"`
	CrossSourceCount     int                        `json:"cross_source_count,omitempty" yaml:"cross_source_count,omitempty"`
	ProbeStatus          string                     `json:"probe_status,omitempty" yaml:"probe_status,omitempty"` // ok | degraded | down | unknown
	ProbeLatencyMs       int                        `json:"probe_latency_ms,omitempty" yaml:"probe_latency_ms,omitempty"`
	LastProbeAt          string                     `json:"last_probe_at,omitempty" yaml:"last_probe_at,omitempty"`
	Tags                 []string                   `json:"tags,omitempty" yaml:"tags,omitempty"`
	UserCustom           bool                       `json:"user_custom,omitempty" yaml:"user_custom,omitempty"`
}

// DirectoryManifest 描述在线中转站目录清单 JSON/YAML（支持 ETag 304 增量检查与 SHA256 校验）
type DirectoryManifest struct {
	SchemaVersion int    `json:"schema_version" yaml:"schema_version"`
	Version       string `json:"version" yaml:"version"`
	MinAppVersion string `json:"min_app_version,omitempty" yaml:"min_app_version,omitempty"`
	BundleURL     string `json:"bundle_url" yaml:"bundle_url"`
	SHA256        string `json:"sha256,omitempty" yaml:"sha256,omitempty"`
	EntryCount    int    `json:"entry_count,omitempty" yaml:"entry_count,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty" yaml:"updated_at,omitempty"`
	Changelog     string `json:"changelog,omitempty" yaml:"changelog,omitempty"`
}

// OnlineDirectoryMeta 记录本地已缓存的在线中转站目录元信息
type OnlineDirectoryMeta struct {
	Version    string    `json:"version"`
	FeedURL    string    `json:"feed_url"`
	ETag       string    `json:"etag,omitempty"`
	SHA256     string    `json:"sha256,omitempty"`
	FetchedAt  time.Time `json:"fetched_at"`
	EntryCount int       `json:"entry_count"`
}

// DirectoryStatus 汇总当前三层中转站目录状态供界面展示
type DirectoryStatus struct {
	BuiltinVersion string
	BuiltinCount   int
	OnlineVersion  string
	OnlineCount    int
	OnlineFetched  time.Time
	UserCount      int
	TotalCount     int
	FeedURL        string
}

// FilterOptions 控制目录筛选与排序行为
type FilterOptions struct {
	Tier         Tier
	Protocol     appcfg.Protocol
	Query        string
	PreferCN     bool
	IncludeDown  bool
	TemplatesTop bool
}

// LineProbeResult 记录对中转站单条候选线路的实时延迟测试结果
type LineProbeResult struct {
	URL        string `json:"url"`
	Reachable  bool   `json:"reachable"`
	StatusCode int    `json:"statusCode"`
	LatencyMs  int    `json:"latencyMs"`
	Error      string `json:"error,omitempty"`
}

// EffectiveDescription 按当前语言返回本地化简介，缺失时按 en -> zh-Hans -> Description 回退
func (e RelayEntry) EffectiveDescription(locale string) string {
	if len(e.DescMap) > 0 {
		if v := e.DescMap[locale]; v != "" {
			return v
		}
		if locale == "zh-Hant" {
			if v := e.DescMap["zh-Hans"]; v != "" {
				return v
			}
		}
		if v := e.DescMap["en"]; v != "" {
			return v
		}
		if v := e.DescMap["zh-Hans"]; v != "" {
			return v
		}
	}
	return e.Description
}

// EndpointForProtocol 返回条目针对指定协议的接入 BaseURL（严格区分 OpenAI Chat 与 OpenAI Responses，避免把纯 Chat 站误推给 Codex）
func (e RelayEntry) EndpointForProtocol(proto appcfg.Protocol) string {
	if len(e.Endpoints) == 0 {
		return ""
	}
	if u := e.Endpoints[proto]; u != "" {
		return u
	}
	// 仅当条目明确声明支持 openai_responses 时，才允许复用其 openai_chat 同根 /v1 地址
	if proto == appcfg.ProtocolOpenAIResponses && e.hasDeclaredProtocol(appcfg.ProtocolOpenAIResponses) {
		if u := e.Endpoints[appcfg.ProtocolOpenAIChat]; u != "" {
			return u
		}
	}
	if proto == appcfg.ProtocolOpenAIChat && e.hasDeclaredProtocol(appcfg.ProtocolOpenAIChat) {
		if u := e.Endpoints[appcfg.ProtocolOpenAIResponses]; u != "" {
			return u
		}
	}
	return ""
}

func (e RelayEntry) hasDeclaredProtocol(proto appcfg.Protocol) bool {
	for _, p := range e.Protocols {
		if p == proto {
			return true
		}
	}
	return false
}

// SupportsProtocol 判断条目是否明确支持目标协议（绝不将仅支持 Chat Completions 的站点误判为支持 OpenAI Responses）
func (e RelayEntry) SupportsProtocol(proto appcfg.Protocol) bool {
	if proto == "" {
		return true
	}
	if e.hasDeclaredProtocol(proto) {
		return true
	}
	if len(e.Endpoints) > 0 && e.Endpoints[proto] != "" {
		return true
	}
	return false
}
