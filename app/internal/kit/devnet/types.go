package devnet

import (
	"net/http"
	"time"
)

const (
	// DefaultMaxBodyBytes 默认单个请求/响应体预览上限（64KB）
	DefaultMaxBodyBytes = 64 * 1024
	// DefaultMaxEntries 默认环形缓冲区容量
	DefaultMaxEntries = 500

	SourceGateway   = "gateway"
	SourceNetCheck  = "netcheck"
	SourceSpeedTest = "speedtest"
	SourceUpdater   = "updater"
	SourceHTTP      = "http"
	SourceReplay    = "replay"

	// ProxyPolicyEnv 跟随进程环境变量代理（http.ProxyFromEnvironment）
	ProxyPolicyEnv = "env"
	// ProxyPolicyDirect 强制直连（忽略环境变量代理）
	ProxyPolicyDirect = "direct"
	// ProxyPolicyCustom 使用显式指定的 HTTP/HTTPS/SOCKS5 代理地址
	ProxyPolicyCustom = "custom"
)

// CaptureOptions 控制单条 Transport 的捕获粒度与路由代理元信息
type CaptureOptions struct {
	// MetadataOnly 仅记录请求元数据与分段耗时，不读取/拷贝请求与响应体（用于多线程带宽测速大包）
	MetadataOnly bool
	// MaxBodyBytes 单条请求/响应体最大预览字节数，默认 64KB
	MaxBodyBytes int
	// ProxyPolicy 记录该客户端使用的代理路径（env | direct | custom），用于重放复现
	ProxyPolicy string
	// ProxyURL 当 ProxyPolicy 为 custom 时记录代理地址（支持 http/https/socks5/socks5h，内存态保留认证供重放，展示/导出自动脱敏）
	ProxyURL string
	// ResolveProxy 可选按请求解析本次实际生效的代理路径（例如遵守 NO_PROXY / Windows ProxyOverride 例外）
	ResolveProxy func(req *http.Request) (policy string, proxyURL string)
}

// Timing 记录基于 httptrace 采集的精确分段网络耗时（毫秒）
type Timing struct {
	DNSMs      float64 `json:"dnsMs"`
	TCPMs      float64 `json:"tcpMs"`
	TLSMs      float64 `json:"tlsMs"`
	TTFBMs     float64 `json:"ttfbMs"`
	DownloadMs float64 `json:"downloadMs"`
	TotalMs    float64 `json:"totalMs"`
	ReusedConn bool    `json:"reusedConn"`
}

// Entry 表示捕获到的一条完整或进行中的 HTTP 网络请求记录
type Entry struct {
	ID              uint64      `json:"id"`
	Seq             uint64      `json:"seq"`
	Source          string      `json:"source"`
	Method          string      `json:"method"`
	URL             string      `json:"url"`
	Scheme          string      `json:"scheme"`
	Host            string      `json:"host"`
	Path            string      `json:"path"`
	Protocol        string      `json:"protocol"`
	RemoteAddr      string      `json:"remoteAddr"`
	TLSVersion      string      `json:"tlsVersion"`
	ProxyPolicy     string      `json:"proxyPolicy,omitempty"`
	ProxyURL        string      `json:"proxyUrl,omitempty"`
	StatusCode      int         `json:"statusCode"`
	StatusText      string      `json:"statusText"`
	Error           string      `json:"error,omitempty"`
	StartedAt       time.Time   `json:"startedAt"`
	CompletedAt     time.Time   `json:"completedAt,omitempty"`
	Pending         bool        `json:"pending"`
	MetadataOnly    bool        `json:"metadataOnly"`
	Timing          Timing      `json:"timing"`
	ReqHeaders      http.Header `json:"reqHeaders,omitempty"`
	RespHeaders     http.Header `json:"respHeaders,omitempty"`
	ReqContentType  string      `json:"reqContentType,omitempty"`
	RespContentType string      `json:"respContentType,omitempty"`
	ReqBytes        int64       `json:"reqBytes"`
	RespBytes       int64       `json:"respBytes"`
	ReqBody         string      `json:"reqBody,omitempty"`
	RespBody        string      `json:"respBody,omitempty"`
	ReqHasBody      bool        `json:"reqHasBody,omitempty"`
	ReqBodyComplete bool        `json:"reqBodyComplete,omitempty"`
	ReqTruncated    bool        `json:"reqTruncated,omitempty"`
	RespTruncated   bool        `json:"respTruncated,omitempty"`
	ReqBinary       bool        `json:"reqBinary,omitempty"`
	RespBinary      bool        `json:"respBinary,omitempty"`
}

// IsError 返回该请求是否传输报错或返回 4xx/5xx 状态码
func (e Entry) IsError() bool {
	if e.Error != "" {
		return true
	}
	return !e.Pending && e.StatusCode >= 400
}

// Stats 汇总当前缓冲区的实时请求数与异常数（用于顶栏 Dev 胶囊徽标）
type Stats struct {
	Total     int
	Pending   int
	Errors    int
	Recording bool
	Enabled   bool
}
