package netcheck

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
)

// SpeedPreset 控制测速并发数、持续时长与单次最大流量软上限
type SpeedPreset string

const (
	PresetLight    SpeedPreset = "light"
	PresetStandard SpeedPreset = "standard"
	PresetHigh     SpeedPreset = "high"
)

// SpeedPresetSpec 描述单个测速档位的具体执行参数
type SpeedPresetSpec struct {
	ID               SpeedPreset
	Label            string
	Hint             string
	Threads          int
	PingCount        int
	DownloadDuration time.Duration
	UploadDuration   time.Duration
	MaxDownloadBytes int64
	MaxUploadBytes   int64
	CFChunkBytes     int64
	UploadChunkBytes int64
}

// GetSpeedPresetSpec 返回对应档位的测速参数（默认回退 standard）
func GetSpeedPresetSpec(p SpeedPreset) SpeedPresetSpec {
	switch p {
	case PresetLight:
		return SpeedPresetSpec{
			ID:               PresetLight,
			Label:            i18n.T("t_net_speed_preset_light_label"),
			Hint:             i18n.T("t_net_speed_preset_light_hint"),
			Threads:          2,
			PingCount:        4,
			DownloadDuration: 4 * time.Second,
			UploadDuration:   3 * time.Second,
			// 轻量档总上下行合计严格收敛在 60 MiB 内（42 MiB 下载 + 18 MiB 上传 = 60 MiB），与界面“上限约 60 MB”一致
			MaxDownloadBytes: 42 << 20,
			MaxUploadBytes:   18 << 20,
			CFChunkBytes:     8_000_000,
			UploadChunkBytes: 2 << 20,
		}
	case PresetHigh:
		return SpeedPresetSpec{
			ID:               PresetHigh,
			Label:            i18n.T("t_net_speed_preset_high_label"),
			Hint:             i18n.T("t_net_speed_preset_high_hint"),
			Threads:          8,
			PingCount:        6,
			DownloadDuration: 10 * time.Second,
			UploadDuration:   8 * time.Second,
			MaxDownloadBytes: 1200 << 20,
			MaxUploadBytes:   400 << 20,
			CFChunkBytes:     50_000_000,
			UploadChunkBytes: 8 << 20,
		}
	default:
		return SpeedPresetSpec{
			ID:               PresetStandard,
			Label:            i18n.T("t_net_speed_preset_standard_label"),
			Hint:             i18n.T("t_net_speed_preset_standard_hint"),
			Threads:          4,
			PingCount:        5,
			DownloadDuration: 6 * time.Second,
			UploadDuration:   5 * time.Second,
			MaxDownloadBytes: 250 << 20,
			MaxUploadBytes:   100 << 20,
			CFChunkBytes:     25_000_000,
			UploadChunkBytes: 4 << 20,
		}
	}
}

// AllSpeedPresets 列出全部可选测速档位
var AllSpeedPresets = []SpeedPreset{PresetLight, PresetStandard, PresetHigh}

// SpeedPhase 表示测速当前所处阶段
type SpeedPhase string

const (
	PhaseIdle     SpeedPhase = "idle"
	PhasePing     SpeedPhase = "ping"
	PhaseDownload SpeedPhase = "download"
	PhaseUpload   SpeedPhase = "upload"
	PhaseDone     SpeedPhase = "done"
	PhaseCanceled SpeedPhase = "canceled"
	PhaseError    SpeedPhase = "error"
)

// SpeedNode 定义一个内置或自定义测速节点
type SpeedNode struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Region         string   `json:"region"`
	Description    string   `json:"description"`
	SupportsUpload bool     `json:"supportsUpload"`
	PingURL        string   `json:"pingUrl"`
	TraceURL       string   `json:"traceUrl,omitempty"`
	DownloadURLs   []string `json:"downloadUrls"`
	UploadURL      string   `json:"uploadUrl,omitempty"`
}

// BuiltinSpeedNodes 返回内置全球/国内高速测速节点（全部经真实可达核验）
func BuiltinSpeedNodes() []SpeedNode {
	return []SpeedNode{
		{
			ID:             "cloudflare",
			Name:           i18n.Lookup("t_net_speed_node_cloudflare_name", "Cloudflare Global Edge"),
			Region:         i18n.Lookup("t_net_speed_node_cloudflare_region", "Global / Proxy Recommended"),
			Description:    i18n.Lookup("t_net_speed_node_cloudflare_desc", "Cloudflare public speed endpoint with ping/jitter, multi-thread down/up, and edge colo detection"),
			SupportsUpload: true,
			PingURL:        "https://speed.cloudflare.com/__down?bytes=0",
			TraceURL:       "https://speed.cloudflare.com/cdn-cgi/trace",
			DownloadURLs:   []string{"https://speed.cloudflare.com/__down?bytes=25000000"},
			UploadURL:      "https://speed.cloudflare.com/__up",
		},
		{
			ID:             "tencent",
			Name:           i18n.Lookup("t_net_speed_node_tencent_name", "Tencent Cloud Mirror"),
			Region:         i18n.Lookup("t_net_speed_node_tencent_region", "China BGP"),
			Description:    i18n.Lookup("t_net_speed_node_tencent_desc", "Tencent Cloud multi-line BGP CDN, ideal for measuring domestic direct download bandwidth"),
			SupportsUpload: false,
			PingURL:        "https://mirrors.cloud.tencent.com/",
			DownloadURLs: []string{
				"https://mirrors.cloud.tencent.com/centos-vault/7.9.2009/isos/x86_64/CentOS-7-x86_64-Minimal-2009.iso",
			},
		},
		{
			ID:             "huawei",
			Name:           i18n.Lookup("t_net_speed_node_huawei_name", "Huawei Cloud Mirror"),
			Region:         i18n.Lookup("t_net_speed_node_huawei_region", "China BGP"),
			Description:    i18n.Lookup("t_net_speed_node_huawei_desc", "Huawei Cloud open-source mirror, suitable for multi-carrier download benchmarking"),
			SupportsUpload: false,
			PingURL:        "https://mirrors.huaweicloud.com/",
			DownloadURLs: []string{
				"https://mirrors.huaweicloud.com/centos-vault/7.9.2009/isos/x86_64/CentOS-7-x86_64-Minimal-2009.iso",
				"https://mirrors.huaweicloud.com/ubuntu-releases/22.04/ubuntu-22.04.5-live-server-amd64.iso",
			},
		},
		{
			ID:             "tuna",
			Name:           i18n.Lookup("t_net_speed_node_tuna_name", "Tsinghua TUNA Mirror"),
			Region:         i18n.Lookup("t_net_speed_node_tuna_region", "China CERNET / High-Speed"),
			Description:    i18n.Lookup("t_net_speed_node_tuna_desc", "Tsinghua University open-source mirror high-bandwidth node"),
			SupportsUpload: false,
			PingURL:        "https://mirrors.tuna.tsinghua.edu.cn/",
			DownloadURLs: []string{
				"https://mirrors.tuna.tsinghua.edu.cn/centos-vault/7.9.2009/isos/x86_64/CentOS-7-x86_64-Minimal-2009.iso",
				"https://mirrors.tuna.tsinghua.edu.cn/ubuntu-releases/22.04/ubuntu-22.04.5-live-server-amd64.iso",
			},
		},
		{
			ID:             "aliyun",
			Name:           i18n.Lookup("t_net_speed_node_aliyun_name", "Alibaba Cloud Mirror"),
			Region:         i18n.Lookup("t_net_speed_node_aliyun_region", "China BGP"),
			Description:    i18n.Lookup("t_net_speed_node_aliyun_desc", "Alibaba Cloud OSS CDN open-source mirror node (auto-follows 302 edge redirects)"),
			SupportsUpload: false,
			PingURL:        "https://mirrors.aliyun.com/",
			DownloadURLs: []string{
				"https://mirrors.aliyun.com/centos-vault/7.9.2009/isos/x86_64/CentOS-7-x86_64-Minimal-2009.iso",
				"https://mirrors.aliyun.com/centos/7.9.2009/isos/x86_64/CentOS-7-x86_64-Minimal-2009.iso",
			},
		},
	}
}

// FindSpeedNode 按 ID 查找内置测速节点
func FindSpeedNode(id string) (SpeedNode, bool) {
	for _, n := range BuiltinSpeedNodes() {
		if strings.EqualFold(n.ID, strings.TrimSpace(id)) {
			return n, true
		}
	}
	return SpeedNode{}, false
}

// BuildCustomSpeedNode 将用户输入的任意直链 URL 构造为合法自定义测速节点
func BuildCustomSpeedNode(rawURL string) (SpeedNode, error) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return SpeedNode{}, i18n.NewError("t_err_net_speed_empty_url", "Please enter a custom speed test file URL", nil, nil)
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || strings.TrimSpace(u.Host) == "" {
		return SpeedNode{}, i18n.NewError("t_err_net_speed_invalid_url", "Invalid speed test URL: {url}", i18n.Args{"url": rawURL}, nil)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return SpeedNode{}, i18n.NewError("t_err_net_speed_invalid_scheme", "Custom speed test only supports http/https URLs", nil, nil)
	}
	return SpeedNode{
		ID:             "custom",
		Name:           i18n.Tf("t_net_speed_node_custom_name", i18n.Args{"host": u.Host}),
		Region:         i18n.T("t_net_speed_node_custom_region"),
		Description:    u.String(),
		SupportsUpload: false,
		PingURL:        u.String(),
		DownloadURLs:   []string{u.String()},
	}, nil
}

// SpeedSample 记录单个时间窗的瞬时测速采样点（供 UI 实时波形图绘制）
type SpeedSample struct {
	Phase     SpeedPhase `json:"phase"`
	ElapsedMs int64      `json:"elapsedMs"`
	Mbps      float64    `json:"mbps"`
}

// SpeedOptions 控制一次测速执行参数
type SpeedOptions struct {
	Node        SpeedNode
	Preset      SpeedPreset
	Mode        ProxyMode
	CustomProxy string
	DualGroupID string
	StagePrefix string // 如 "[1/2 直连] " 或 "[2/2 代理] "
}

// SpeedProgress 用于测速过程中每 200ms 向 UI 推送实时仪表数据与波形
type SpeedProgress struct {
	Phase           SpeedPhase
	Label           string
	Progress        float32
	CurrentMbps     float64
	PingMs          float64
	MinPingMs       float64
	JitterMs        float64
	DownloadMbps    float64
	PeakDownMbps    float64
	UploadMbps      float64
	PeakUpMbps      float64
	DownloadedBytes int64
	UploadedBytes   int64
	ServerEdge      string
	ClientIP        string
	Samples         []SpeedSample
}

// SpeedResult 记录一次完整测速的最终结果
type SpeedResult struct {
	ID              int64         `json:"id,omitempty"`
	TimestampMs     int64         `json:"timestampMs"`
	NodeID          string        `json:"nodeId"`
	NodeName        string        `json:"nodeName"`
	NodeRegion      string        `json:"nodeRegion"`
	ProxyMode       ProxyMode     `json:"proxyMode"`
	EffectiveProxy  string        `json:"effectiveProxy,omitempty"`
	Preset          SpeedPreset   `json:"preset"`
	Phase           SpeedPhase    `json:"phase"`
	PingMs          float64       `json:"pingMs"`
	MinPingMs       float64       `json:"minPingMs"`
	JitterMs        float64       `json:"jitterMs"`
	DownloadMbps    float64       `json:"downloadMbps"`
	PeakDownMbps    float64       `json:"peakDownMbps"`
	UploadMbps      float64       `json:"uploadMbps"`
	PeakUpMbps      float64       `json:"peakUpMbps"`
	SupportsUpload  bool          `json:"supportsUpload"`
	DownloadedBytes int64         `json:"downloadedBytes"`
	UploadedBytes   int64         `json:"uploadedBytes"`
	ElapsedMs       int64         `json:"elapsedMs"`
	ServerEdge      string        `json:"serverEdge,omitempty"`
	ClientIP        string        `json:"clientIp,omitempty"`
	DualGroupID     string        `json:"dualGroupId,omitempty"`
	Samples         []SpeedSample `json:"samples,omitempty"`
	ErrorMsg        string        `json:"errorMsg,omitempty"`
}

// DualSpeedComparison 汇总「直连 vs 代理」一键双测对比结果
type DualSpeedComparison struct {
	GroupID   string      `json:"groupId"`
	NodeName  string      `json:"nodeName"`
	Preset    SpeedPreset `json:"preset"`
	Direct    SpeedResult `json:"direct"`
	Proxy     SpeedResult `json:"proxy"`
	CreatedAt time.Time   `json:"createdAt"`
}

// BuildSpeedHTTPClient 构建专用于高吞吐多线程测速的 HTTP 客户端（禁用透明压缩、遵守 NO_PROXY / ProxyOverride 例外）
func BuildSpeedHTTPClient(proxyURL string, maxConns int) (*http.Client, error) {
	noProxy, sysOverride := detectDefaultBypassRules(proxyURL)
	return BuildSpeedHTTPClientWithBypass(proxyURL, noProxy, sysOverride, maxConns)
}

// BuildSpeedHTTPClientWithBypass 构建带显式代理例外规则的高吞吐测速客户端
func BuildSpeedHTTPClientWithBypass(proxyURL, noProxy, sysOverride string, maxConns int) (*http.Client, error) {
	if maxConns < 4 {
		maxConns = 8
	}
	dialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		// 严禁透明 gzip 解压，保证下载字节统计反映真实线上流量而非解压后膨胀体量
		DisableCompression:    true,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          maxConns * 2,
		MaxIdleConnsPerHost:   maxConns * 2,
		MaxConnsPerHost:       maxConns * 2,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		DialContext:           dialer.DialContext,
	}

	if err := applyProxyToTransport(tr, dialer, proxyURL, noProxy, sysOverride); err != nil {
		return nil, err
	}

	rawProxy := strings.TrimSpace(proxyURL)
	capOpts := devnet.CaptureOptions{MetadataOnly: true, ProxyPolicy: devnet.ProxyPolicyDirect}
	if rawProxy != "" {
		capOpts = devnet.CaptureOptions{
			MetadataOnly: true,
			ProxyPolicy:  devnet.ProxyPolicyCustom,
			ProxyURL:     rawProxy,
			ResolveProxy: buildDevNetProxyResolver(rawProxy, noProxy, sysOverride),
		}
	}
	return &http.Client{
		Transport: devnet.WrapTransport(devnet.SourceSpeedTest, tr, capOpts),
	}, nil
}

// RunSpeedTest 执行单轮完整带宽测速（Ping/抖动 -> 多线程下行 -> 可选多线程上行），通过 onProgress 实时推送采样
func RunSpeedTest(ctx context.Context, opts SpeedOptions, onProgress func(SpeedProgress)) (res SpeedResult) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec := GetSpeedPresetSpec(opts.Preset)
	node := opts.Node
	if node.ID == "" {
		node = BuiltinSpeedNodes()[0]
	}
	mode := opts.Mode
	if mode == "" {
		mode = ProxyAuto
	}

	started := time.Now()
	res = SpeedResult{
		TimestampMs:    started.UnixMilli(),
		NodeID:         node.ID,
		NodeName:       node.Name,
		NodeRegion:     node.Region,
		ProxyMode:      mode,
		Preset:         spec.ID,
		Phase:          PhasePing,
		SupportsUpload: node.SupportsUpload,
		DualGroupID:    opts.DualGroupID,
	}

	proxyURL, _, noProxy, sysOverride, perr := ResolveEffectiveProxyWithBypass(mode, opts.CustomProxy)
	res.EffectiveProxy = RedactProxyURL(proxyURL)
	if perr != nil {
		res.Phase = PhaseError
		res.ErrorMsg = redactEmbeddedCreds(perr.Error())
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}

	client, cerr := BuildSpeedHTTPClientWithBypass(proxyURL, noProxy, sysOverride, spec.Threads+4)
	if cerr != nil {
		res.Phase = PhaseError
		res.ErrorMsg = redactEmbeddedCreds(cerr.Error())
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}
	defer client.CloseIdleConnections()

	var routeTracker *proxyRouteTracker
	ctx, routeTracker = withProxyRouteTracker(ctx)
	defer func() {
		if routeTracker != nil {
			res.EffectiveProxy = routeTracker.route(res.EffectiveProxy)
		}
	}()

	samples := make([]SpeedSample, 0, 64)
	emit := func(phase SpeedPhase, label string, prog float32, curMbps float64) {
		if onProgress == nil {
			return
		}
		cp := make([]SpeedSample, len(samples))
		copy(cp, samples)
		onProgress(SpeedProgress{
			Phase:           phase,
			Label:           opts.StagePrefix + label,
			Progress:        prog,
			CurrentMbps:     curMbps,
			PingMs:          res.PingMs,
			MinPingMs:       res.MinPingMs,
			JitterMs:        res.JitterMs,
			DownloadMbps:    res.DownloadMbps,
			PeakDownMbps:    res.PeakDownMbps,
			UploadMbps:      res.UploadMbps,
			PeakUpMbps:      res.PeakUpMbps,
			DownloadedBytes: res.DownloadedBytes,
			UploadedBytes:   res.UploadedBytes,
			ServerEdge:      res.ServerEdge,
			ClientIP:        res.ClientIP,
			Samples:         cp,
		})
	}

	// 可选并行读取节点边缘机房与出口 IP（如 Cloudflare trace）
	if node.TraceURL != "" {
		edge, ip := fetchSpeedTrace(ctx, client, node.TraceURL)
		res.ServerEdge = edge
		res.ClientIP = ip
	}

	// === 阶段 1：Ping & 抖动探测 ===
	emit(PhasePing, i18n.Tf("t_net_speed_progress_pinging", i18n.Args{"node": node.Name}), 0.05, 0)
	pingAvg, pingMin, jitter, pingErr := measureSpeedPing(ctx, client, node.PingURL, spec.PingCount)
	if ctx.Err() != nil {
		res.Phase = PhaseCanceled
		res.ErrorMsg = i18n.T("t_net_speed_err_canceled")
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}
	if pingErr != nil {
		res.Phase = PhaseError
		res.ErrorMsg = i18n.Tf("t_net_speed_err_ping_failed", i18n.Args{"err": i18n.FormatError(pingErr)})
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}
	res.PingMs = round1(pingAvg)
	res.MinPingMs = round1(pingMin)
	res.JitterMs = round1(jitter)
	emit(PhasePing, i18n.Tf("t_net_speed_progress_ping_done", i18n.Args{
		"ping":   fmt.Sprintf("%.1f", res.PingMs),
		"jitter": fmt.Sprintf("%.1f", res.JitterMs),
	}), 0.16, 0)

	// 选择首个可用下载 URL（兼容阿里云/华为/清华多候选自动回退与 Cloudflare 动态 chunk 参数）
	dlURL, dlErr := selectWorkingDownloadURL(ctx, client, node, spec.CFChunkBytes)
	if ctx.Err() != nil {
		res.Phase = PhaseCanceled
		res.ErrorMsg = i18n.T("t_net_speed_err_canceled")
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}
	if dlErr != nil {
		res.Phase = PhaseError
		res.ErrorMsg = i18n.Tf("t_net_speed_err_download_node_unavailable", i18n.Args{"err": i18n.FormatError(dlErr)})
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}

	// === 阶段 2：多线程下行带宽测速 ===
	dlBaseProg := float32(0.18)
	dlSpanProg := float32(0.78)
	if node.SupportsUpload && node.UploadURL != "" {
		dlSpanProg = 0.42
	}
	emit(PhaseDownload, i18n.Tf("t_net_speed_progress_download_start", i18n.Args{
		"threads": spec.Threads,
		"preset":  spec.Label,
	}), dlBaseProg, 0)

	dlMbps, dlPeak, dlBytes, dlSamples, downErr := measureDownloadSpeed(ctx, client, dlURL, spec, func(frac float32, curMbps, avgMbps, peakMbps float64, bytes int64, s SpeedSample) {
		res.DownloadMbps = round2(avgMbps)
		res.PeakDownMbps = round2(peakMbps)
		res.DownloadedBytes = bytes
		samples = append(samples, s)
		emit(PhaseDownload, i18n.Tf("t_net_speed_progress_downloading", i18n.Args{
			"mbps": fmt.Sprintf("%.1f", curMbps),
			"mbs":  fmt.Sprintf("%.1f", curMbps/8.0),
		}), dlBaseProg+dlSpanProg*frac, curMbps)
	})
	if ctx.Err() != nil {
		res.Phase = PhaseCanceled
		res.ErrorMsg = i18n.T("t_net_speed_err_canceled")
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}
	if downErr != nil && dlBytes == 0 {
		res.Phase = PhaseError
		res.ErrorMsg = i18n.Tf("t_net_speed_err_download_failed", i18n.Args{"err": i18n.FormatError(downErr)})
		res.ElapsedMs = time.Since(started).Milliseconds()
		return res
	}
	res.DownloadMbps = round2(dlMbps)
	res.PeakDownMbps = round2(dlPeak)
	res.DownloadedBytes = dlBytes
	if len(samples) == 0 && len(dlSamples) > 0 {
		samples = append(samples, dlSamples...)
	}

	// === 阶段 3：多线程上行带宽测速（支持上传的节点，如 Cloudflare） ===
	if node.SupportsUpload && node.UploadURL != "" {
		upBaseProg := float32(0.62)
		upSpanProg := float32(0.36)
		emit(PhaseUpload, i18n.Tf("t_net_speed_progress_upload_start", i18n.Args{"threads": spec.Threads}), upBaseProg, 0)

		upMbps, upPeak, upBytes, upErr := measureUploadSpeed(ctx, client, node.UploadURL, spec, func(frac float32, curMbps, avgMbps, peakMbps float64, bytes int64, s SpeedSample) {
			res.UploadMbps = round2(avgMbps)
			res.PeakUpMbps = round2(peakMbps)
			res.UploadedBytes = bytes
			samples = append(samples, s)
			emit(PhaseUpload, i18n.Tf("t_net_speed_progress_uploading", i18n.Args{
				"mbps": fmt.Sprintf("%.1f", curMbps),
				"mbs":  fmt.Sprintf("%.1f", curMbps/8.0),
			}), upBaseProg+upSpanProg*frac, curMbps)
		})
		if ctx.Err() != nil {
			res.Phase = PhaseCanceled
			res.ErrorMsg = i18n.T("t_net_speed_err_canceled")
			res.ElapsedMs = time.Since(started).Milliseconds()
			return res
		}
		if upErr != nil && upBytes == 0 {
			// 所有上传请求均被拒绝或失败时清零虚高上行数据，明确标记错误而非伪报成功
			res.UploadMbps = 0
			res.PeakUpMbps = 0
			res.UploadedBytes = 0
			res.ErrorMsg = i18n.Tf("t_net_speed_err_upload_limited", i18n.Args{"err": redactEmbeddedCreds(i18n.FormatError(upErr))})
			res.Samples = samples
			res.Phase = PhaseError
			res.ElapsedMs = time.Since(started).Milliseconds()
			emit(PhaseError, res.ErrorMsg, 1.0, res.DownloadMbps)
			return res
		}
		res.UploadMbps = round2(upMbps)
		res.PeakUpMbps = round2(upPeak)
		res.UploadedBytes = upBytes
	}

	res.Samples = samples
	res.Phase = PhaseDone
	res.ElapsedMs = time.Since(started).Milliseconds()
	emit(PhaseDone, i18n.Tf("t_net_speed_progress_done", i18n.Args{"mbps": fmt.Sprintf("%.1f", res.DownloadMbps)}), 1.0, res.DownloadMbps)
	return res
}

// RunDualSpeedTest 连续执行「直连 vs 代理」双轮对比测速（复用相同节点与档位，关联同一 DualGroupID）
func RunDualSpeedTest(ctx context.Context, node SpeedNode, preset SpeedPreset, proxyMode ProxyMode, customProxy string, onProgress func(round int, p SpeedProgress)) (DualSpeedComparison, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetProxyMode := proxyMode
	if targetProxyMode == ProxyDirect || targetProxyMode == "" {
		targetProxyMode = ProxyAuto
	}
	proxyURL, _, err := ResolveEffectiveProxy(targetProxyMode, customProxy)
	if err != nil {
		return DualSpeedComparison{}, err
	}
	if proxyURL == "" {
		return DualSpeedComparison{}, i18n.NewError("t_err_net_speed_no_proxy_for_dual", "No proxy detected; enable system/environment proxy or set a custom proxy before running direct vs proxy comparison", nil, nil)
	}

	groupID := fmt.Sprintf("dual_%d", time.Now().UnixMilli())
	comp := DualSpeedComparison{
		GroupID:   groupID,
		NodeName:  node.Name,
		Preset:    preset,
		CreatedAt: time.Now(),
	}

	// 第 1 轮：强制直连
	comp.Direct = RunSpeedTest(ctx, SpeedOptions{
		Node:        node,
		Preset:      preset,
		Mode:        ProxyDirect,
		DualGroupID: groupID,
		StagePrefix: i18n.T("t_net_speed_dual_stage_direct"),
	}, func(p SpeedProgress) {
		if onProgress != nil {
			p.Progress = p.Progress * 0.5
			onProgress(1, p)
		}
	})
	if ctx.Err() != nil {
		return comp, context.Canceled
	}

	// 第 2 轮：经由代理
	comp.Proxy = RunSpeedTest(ctx, SpeedOptions{
		Node:        node,
		Preset:      preset,
		Mode:        targetProxyMode,
		CustomProxy: customProxy,
		DualGroupID: groupID,
		StagePrefix: i18n.T("t_net_speed_dual_stage_proxy"),
	}, func(p SpeedProgress) {
		if onProgress != nil {
			p.Progress = 0.5 + p.Progress*0.5
			onProgress(2, p)
		}
	})
	if ctx.Err() != nil {
		return comp, context.Canceled
	}
	if comp.Direct.Phase != PhaseDone && comp.Proxy.Phase != PhaseDone {
		dMsg := firstNonEmptyStrSpeed(comp.Direct.ErrorMsg, string(comp.Direct.Phase))
		pMsg := firstNonEmptyStrSpeed(comp.Proxy.ErrorMsg, string(comp.Proxy.Phase))
		return comp, fmt.Errorf("direct: %s; proxy: %s", redactEmbeddedCreds(dMsg), redactEmbeddedCreds(pMsg))
	}
	return comp, nil
}

func firstNonEmptyStrSpeed(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func fetchSpeedTrace(parent context.Context, client *http.Client, traceURL string) (edge, ip string) {
	ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, traceURL, nil)
	if err != nil {
		return "", ""
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var colo, loc string
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "ip":
			ip = v
		case "colo":
			colo = v
		case "loc":
			loc = v
		}
	}
	if colo != "" && loc != "" {
		edge = colo + " (" + loc + ")"
	} else if colo != "" {
		edge = colo
	}
	return edge, ip
}

func measureSpeedPing(parent context.Context, client *http.Client, targetURL string, count int) (avgMs, minMs, jitterMs float64, err error) {
	if count < 2 {
		count = 4
	}
	samples := make([]float64, 0, count)
	var lastErr error
	for i := 0; i < count; i++ {
		if parent.Err() != nil {
			return 0, 0, 0, parent.Err()
		}
		ctx, cancel := context.WithTimeout(parent, 4*time.Second)
		method := http.MethodGet
		if !strings.Contains(targetURL, "bytes=0") {
			method = http.MethodHead
		}
		req, rerr := http.NewRequestWithContext(ctx, method, targetURL, nil)
		if rerr != nil {
			cancel()
			return 0, 0, 0, rerr
		}
		req.Header.Set("User-Agent", defaultUserAgent)
		req.Header.Set("Cache-Control", "no-store")
		t0 := time.Now()
		resp, derr := client.Do(req)
		elapsed := float64(time.Since(t0).Microseconds()) / 1000.0
		if derr != nil {
			cancel()
			lastErr = derr
			continue
		}
		_, _ = io.CopyN(io.Discard, resp.Body, 256)
		_ = resp.Body.Close()
		cancel()

		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		samples = append(samples, elapsed)
	}
	if len(samples) == 0 {
		if lastErr != nil {
			return 0, 0, 0, lastErr
		}
		return 0, 0, 0, i18n.NewError("t_err_net_speed_all_pings_failed", "All latency probes failed", nil, nil)
	}

	// 跳过首次建连热身（若采样 >= 3），提高稳态延迟与抖动精度
	calc := samples
	if len(samples) >= 3 {
		calc = samples[1:]
	}
	minMs = calc[0]
	sum := 0.0
	for _, v := range calc {
		sum += v
		if v < minMs {
			minMs = v
		}
	}
	avgMs = sum / float64(len(calc))
	if len(calc) >= 2 {
		diffSum := 0.0
		for i := 1; i < len(calc); i++ {
			diffSum += math.Abs(calc[i] - calc[i-1])
		}
		jitterMs = diffSum / float64(len(calc)-1)
	}
	return avgMs, minMs, jitterMs, nil
}

func selectWorkingDownloadURL(parent context.Context, client *http.Client, node SpeedNode, cfChunk int64) (string, error) {
	if node.ID == "cloudflare" && cfChunk > 0 {
		return fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d", cfChunk), nil
	}
	if len(node.DownloadURLs) == 0 {
		return "", i18n.NewError("t_err_net_speed_no_download_url", "No download test URL configured for node", nil, nil)
	}
	if len(node.DownloadURLs) == 1 {
		return node.DownloadURLs[0], nil
	}
	var lastErr error
	for _, u := range node.DownloadURLs {
		ctx, cancel := context.WithTimeout(parent, 4*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", defaultUserAgent)
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode >= 200 && resp.StatusCode < 400 {
			return u, nil
		}
		lastErr = fmt.Errorf("HTTP %d (%s)", resp.StatusCode, u)
	}
	if lastErr != nil {
		return "", lastErr
	}
	return node.DownloadURLs[0], nil
}

func measureDownloadSpeed(
	parent context.Context,
	client *http.Client,
	dlURL string,
	spec SpeedPresetSpec,
	onTick func(frac float32, curMbps, avgMbps, peakMbps float64, totalBytes int64, s SpeedSample),
) (avgMbps, peakMbps float64, totalBytes int64, samples []SpeedSample, retErr error) {
	ctx, cancel := context.WithTimeout(parent, spec.DownloadDuration)
	defer cancel()

	var (
		bytesAtomic atomic.Int64
		firstErrMu  sync.Mutex
		firstErr    error
		wg          sync.WaitGroup
		start       = time.Now()
	)
	setErr := func(err error) {
		if err == nil || parent.Err() != nil {
			return
		}
		firstErrMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		firstErrMu.Unlock()
	}

	for w := 0; w < spec.Threads; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			buf := make([]byte, 64*1024)
			for ctx.Err() == nil {
				if spec.MaxDownloadBytes > 0 && bytesAtomic.Load() >= spec.MaxDownloadBytes {
					cancel()
					return
				}
				reqURL := dlURL
				if strings.Contains(reqURL, "speed.cloudflare.com/__down") {
					reqURL = fmt.Sprintf("%s&r=%d_%d", dlURL, workerID, time.Now().UnixNano())
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
				if err != nil {
					setErr(err)
					return
				}
				req.Header.Set("User-Agent", defaultUserAgent)
				req.Header.Set("Cache-Control", "no-store")
				req.Header.Set("Accept-Encoding", "identity")
				resp, err := client.Do(req)
				if err != nil {
					setErr(err)
					return
				}
				if resp.StatusCode < 200 || resp.StatusCode >= 400 {
					_ = resp.Body.Close()
					setErr(i18n.NewError("t_err_net_speed_download_status", "Download returned HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil))
					return
				}
				for ctx.Err() == nil {
					n, rerr := resp.Body.Read(buf)
					if n > 0 {
						cur := bytesAtomic.Add(int64(n))
						if spec.MaxDownloadBytes > 0 && cur >= spec.MaxDownloadBytes {
							_ = resp.Body.Close()
							cancel()
							return
						}
					}
					if rerr != nil {
						if rerr != io.EOF {
							setErr(rerr)
						}
						break
					}
				}
				_ = resp.Body.Close()
			}
		}(w)
	}

	// 每 200ms 采样瞬时速率并更新峰值与稳态均速（跳过前 400ms TCP 慢启动预热）
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()

	var (
		prevBytes       int64
		prevTime        = start
		warmupRecorded  bool
		warmupBytes     int64
		warmupTime      time.Time
		warmupThreshold = 400 * time.Millisecond
	)

	recordTick := func(now time.Time) {
		curBytes := bytesAtomic.Load()
		dt := now.Sub(prevTime).Seconds()
		elapsed := now.Sub(start)
		if !warmupRecorded && elapsed >= warmupThreshold {
			warmupRecorded = true
			warmupBytes = curBytes
			warmupTime = now
		}
		var curMbps float64
		if dt > 0.02 {
			curMbps = float64(curBytes-prevBytes) * 8.0 / (dt * 1e6)
			if curMbps > peakMbps {
				peakMbps = curMbps
			}
		}
		prevBytes = curBytes
		prevTime = now

		curAvg := calcSustainedMbps(start, now, curBytes, warmupRecorded, warmupTime, warmupBytes)
		frac := float32(elapsed.Seconds() / spec.DownloadDuration.Seconds())
		if frac > 1 {
			frac = 1
		}
		s := SpeedSample{Phase: PhaseDownload, ElapsedMs: elapsed.Milliseconds(), Mbps: round2(curMbps)}
		samples = append(samples, s)
		if onTick != nil {
			onTick(frac, curMbps, curAvg, peakMbps, curBytes, s)
		}
	}

loop:
	for {
		select {
		case <-doneCh:
			break loop
		case now := <-ticker.C:
			recordTick(now)
		}
	}

	end := time.Now()
	totalBytes = bytesAtomic.Load()
	avgMbps = calcSustainedMbps(start, end, totalBytes, warmupRecorded, warmupTime, warmupBytes)
	if avgMbps > peakMbps {
		peakMbps = avgMbps
	}
	return avgMbps, peakMbps, totalBytes, samples, firstErr
}

// reserveUploadBudget 原子扣减单调递增物理流量预算（绝不回退），保证并发多线程总发送字节严格 <= maxTotal
func reserveUploadBudget(counter *atomic.Int64, maxTotal, want int64) int64 {
	if want <= 0 {
		return 0
	}
	if maxTotal <= 0 {
		counter.Add(want)
		return want
	}
	for {
		cur := counter.Load()
		rem := maxTotal - cur
		if rem <= 0 {
			return 0
		}
		take := want
		if take > rem {
			take = rem
		}
		if counter.CompareAndSwap(cur, cur+take) {
			return take
		}
	}
}

// countingUploadReader 从共享不可压缩字节块流式吐出指定字节数，物理发送计数器单调递增永不回退，与有效吞吐计数器彻底分离
type countingUploadReader struct {
	ctx          context.Context
	payload      []byte
	remaining    int64
	offset       int
	wireCounter  *atomic.Int64
	validCounter *atomic.Int64
	reqCounter   *atomic.Int64
	maxTotal     int64
}

func (r *countingUploadReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	toCopy := int64(len(p))
	if toCopy > r.remaining {
		toCopy = r.remaining
	}
	avail := int64(len(r.payload) - r.offset)
	if avail <= 0 {
		r.offset = 0
		avail = int64(len(r.payload))
	}
	if toCopy > avail {
		toCopy = avail
	}
	if r.wireCounter != nil {
		toCopy = reserveUploadBudget(r.wireCounter, r.maxTotal, toCopy)
		if toCopy <= 0 {
			return 0, io.EOF
		}
	}
	n := int(toCopy)
	copy(p[:n], r.payload[r.offset:r.offset+n])
	r.offset += n
	r.remaining -= toCopy
	if r.reqCounter != nil {
		r.reqCounter.Add(toCopy)
	}
	if r.validCounter != nil {
		r.validCounter.Add(toCopy)
	}
	return n, nil
}

func makeIncompressibleBlock(size int) []byte {
	b := make([]byte, size)
	var state uint64 = 0x9e3779b97f4a7c15
	for i := 0; i < size; i++ {
		state ^= state >> 12
		state ^= state << 25
		state ^= state >> 27
		b[i] = byte((state * 2685821657736338717) >> 56)
	}
	return b
}

func measureUploadSpeed(
	parent context.Context,
	client *http.Client,
	upURL string,
	spec SpeedPresetSpec,
	onTick func(frac float32, curMbps, avgMbps, peakMbps float64, totalBytes int64, s SpeedSample),
) (avgMbps, peakMbps float64, totalBytes int64, retErr error) {
	ctx, cancel := context.WithTimeout(parent, spec.UploadDuration)
	defer cancel()

	// 共享 1MB 不可压缩块，避免被压缩代理虚高上行速率同时零 GC 抖动
	sharedBlock := makeIncompressibleBlock(1 << 20)

	var (
		wireBudgetAtomic atomic.Int64 // 单调物理流量配额预留，绝不因拒绝/失败回退返还
		wireSentAtomic   atomic.Int64 // 单调物理实际发出字节，绝不回退
		validBytesAtomic atomic.Int64 // 有效/在途上传字节，用于实时仪表展示，失败/被拒时回滚
		acceptedReqs     atomic.Int64
		acceptedBytes    atomic.Int64
		rejectedReqs     atomic.Int64
		firstErrMu       sync.Mutex
		firstErr         error
		wg               sync.WaitGroup
		start            = time.Now()
	)
	setErr := func(err error) {
		if err == nil || parent.Err() != nil {
			return
		}
		firstErrMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		firstErrMu.Unlock()
	}
	rollbackValidBytes := func(delta int64) {
		if delta <= 0 {
			return
		}
		for {
			cur := validBytesAtomic.Load()
			next := cur - delta
			if next < 0 {
				next = 0
			}
			if validBytesAtomic.CompareAndSwap(cur, next) {
				return
			}
		}
	}

	chunkSize := spec.UploadChunkBytes
	if chunkSize <= 0 {
		chunkSize = 4 << 20
	}

	for w := 0; w < spec.Threads; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for ctx.Err() == nil {
				reqChunk := reserveUploadBudget(&wireBudgetAtomic, spec.MaxUploadBytes, chunkSize)
				if reqChunk <= 0 {
					// 物理流量额度已全部分配，退出当前工作协程并允许已在途请求安全收尾
					return
				}
				var reqSent atomic.Int64
				reader := &countingUploadReader{
					ctx:          ctx,
					payload:      sharedBlock,
					remaining:    reqChunk,
					offset:       (workerID * 4096) % len(sharedBlock),
					wireCounter:  &wireSentAtomic,
					validCounter: &validBytesAtomic,
					reqCounter:   &reqSent,
					maxTotal:     spec.MaxUploadBytes,
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, upURL, reader)
				if err != nil {
					setErr(err)
					return
				}
				req.Header.Set("User-Agent", defaultUserAgent)
				req.Header.Set("Content-Type", "application/octet-stream")
				req.ContentLength = reqChunk
				resp, err := client.Do(req)
				if err != nil {
					rollbackValidBytes(reqSent.Load())
					if ctx.Err() == nil {
						rejectedReqs.Add(1)
						setErr(err)
					} else if parent.Err() == nil {
						setErr(err)
					}
					return
				}
				_, _ = io.CopyN(io.Discard, resp.Body, 512)
				_ = resp.Body.Close()
				if resp.StatusCode < 200 || resp.StatusCode >= 400 {
					rollbackValidBytes(reqSent.Load())
					rejectedReqs.Add(1)
					setErr(i18n.NewError("t_err_net_speed_upload_status", "Upload returned HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil))
					return
				}
				acceptedReqs.Add(1)
				acceptedBytes.Add(reqSent.Load())
			}
		}(w)
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()

	var (
		prevBytes       int64
		prevTime        = start
		warmupRecorded  bool
		warmupBytes     int64
		warmupTime      time.Time
		warmupThreshold = 400 * time.Millisecond
	)

loop:
	for {
		select {
		case <-doneCh:
			break loop
		case now := <-ticker.C:
			curBytes := validBytesAtomic.Load()
			dt := now.Sub(prevTime).Seconds()
			elapsed := now.Sub(start)
			if !warmupRecorded && elapsed >= warmupThreshold {
				warmupRecorded = true
				warmupBytes = curBytes
				warmupTime = now
			}
			var curMbps float64
			delta := curBytes - prevBytes
			if delta < 0 {
				delta = 0
			}
			if dt > 0.02 {
				curMbps = float64(delta) * 8.0 / (dt * 1e6)
				if curMbps > peakMbps {
					peakMbps = curMbps
				}
			}
			prevBytes = curBytes
			prevTime = now
			curAvg := calcSustainedMbps(start, now, curBytes, warmupRecorded, warmupTime, warmupBytes)
			frac := float32(elapsed.Seconds() / spec.UploadDuration.Seconds())
			if frac > 1 {
				frac = 1
			}
			s := SpeedSample{Phase: PhaseUpload, ElapsedMs: elapsed.Milliseconds(), Mbps: round2(curMbps)}
			if onTick != nil {
				onTick(frac, curMbps, curAvg, peakMbps, curBytes, s)
			}
		}
	}

	end := time.Now()
	if parent.Err() != nil {
		return 0, 0, 0, parent.Err()
	}
	firstErrMu.Lock()
	err := firstErr
	firstErrMu.Unlock()
	// 必须至少收到 1 个服务端 2xx/3xx 有效响应；超时未响应或全部被拒时严禁伪报成功或正数速率
	if acceptedReqs.Load() == 0 {
		if err == nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			} else {
				err = context.DeadlineExceeded
			}
		}
		return 0, 0, 0, err
	}
	totalBytes = acceptedBytes.Load()
	avgMbps = calcSustainedMbps(start, end, totalBytes, warmupRecorded, warmupTime, warmupBytes)
	if avgMbps > peakMbps {
		peakMbps = avgMbps
	}
	return avgMbps, peakMbps, totalBytes, err
}

func calcSustainedMbps(start, now time.Time, totalBytes int64, warmed bool, warmTime time.Time, warmBytes int64) float64 {
	if totalBytes <= 0 {
		return 0
	}
	if warmed && now.Sub(warmTime) >= 400*time.Millisecond && totalBytes > warmBytes {
		return float64(totalBytes-warmBytes) * 8.0 / (now.Sub(warmTime).Seconds() * 1e6)
	}
	dt := now.Sub(start).Seconds()
	if dt < 0.001 {
		dt = 0.001
	}
	return float64(totalBytes) * 8.0 / (dt * 1e6)
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// FormatSpeedReport 生成单次测速结果的结构化本地化报告
func FormatSpeedReport(r SpeedResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", i18n.T("t_net_speed_report_title"))
	fmt.Fprintf(&b, "- %s: %s (%s)\n", i18n.T("t_net_speed_report_node"), r.NodeName, r.NodeRegion)
	if r.ServerEdge != "" {
		fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_net_speed_report_edge"), r.ServerEdge)
	}
	if safeProxy := RedactProxyURL(r.EffectiveProxy); safeProxy != "" {
		fmt.Fprintf(&b, "- %s: %s (%s)\n", i18n.T("t_net_speed_report_channel"), i18n.T("t_net_speed_report_proxy"), safeProxy)
	} else {
		fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_net_speed_report_channel"), i18n.T("t_net_report_direct"))
	}
	fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_net_speed_report_preset"), GetSpeedPresetSpec(r.Preset).Label)
	fmt.Fprintf(&b, "- %s\n", i18n.Tf("t_net_speed_report_latency_line", i18n.Args{
		"ping":   fmt.Sprintf("%.1f", r.PingMs),
		"min":    fmt.Sprintf("%.1f", r.MinPingMs),
		"jitter": fmt.Sprintf("%.1f", r.JitterMs),
	}))
	fmt.Fprintf(&b, "- %s\n", i18n.Tf("t_net_speed_report_download_line", i18n.Args{
		"mbps": fmt.Sprintf("%.2f", r.DownloadMbps),
		"mbs":  fmt.Sprintf("%.2f", r.DownloadMbps/8.0),
		"peak": fmt.Sprintf("%.2f", r.PeakDownMbps),
		"mb":   fmt.Sprintf("%.1f", float64(r.DownloadedBytes)/(1<<20)),
	}))
	if r.SupportsUpload {
		fmt.Fprintf(&b, "- %s\n", i18n.Tf("t_net_speed_report_upload_line", i18n.Args{
			"mbps": fmt.Sprintf("%.2f", r.UploadMbps),
			"mbs":  fmt.Sprintf("%.2f", r.UploadMbps/8.0),
			"peak": fmt.Sprintf("%.2f", r.PeakUpMbps),
			"mb":   fmt.Sprintf("%.1f", float64(r.UploadedBytes)/(1<<20)),
		}))
	}
	if r.ErrorMsg != "" {
		fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_net_speed_report_note"), r.ErrorMsg)
	}
	return b.String()
}

// FormatDualSpeedReport 生成「直连 vs 代理」双测对比本地化报告
func FormatDualSpeedReport(c DualSpeedComparison) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", i18n.T("t_net_speed_dual_report_title"))
	fmt.Fprintf(&b, "- %s\n", i18n.Tf("t_net_speed_dual_node_preset", i18n.Args{
		"node":   c.NodeName,
		"preset": GetSpeedPresetSpec(c.Preset).Label,
	}))
	fmt.Fprintf(&b, "- %s", i18n.Tf("t_net_speed_dual_direct_line", i18n.Args{
		"ping":   fmt.Sprintf("%.1f", c.Direct.PingMs),
		"jitter": fmt.Sprintf("%.1f", c.Direct.JitterMs),
		"mbps":   fmt.Sprintf("%.2f", c.Direct.DownloadMbps),
		"mbs":    fmt.Sprintf("%.2f", c.Direct.DownloadMbps/8.0),
	}))
	if c.Direct.SupportsUpload {
		fmt.Fprintf(&b, " · %s", i18n.Tf("t_net_speed_dual_upload_part", i18n.Args{"mbps": fmt.Sprintf("%.2f", c.Direct.UploadMbps)}))
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "- %s", i18n.Tf("t_net_speed_dual_proxy_line", i18n.Args{
		"proxy":  RedactProxyURL(c.Proxy.EffectiveProxy),
		"ping":   fmt.Sprintf("%.1f", c.Proxy.PingMs),
		"jitter": fmt.Sprintf("%.1f", c.Proxy.JitterMs),
		"mbps":   fmt.Sprintf("%.2f", c.Proxy.DownloadMbps),
		"mbs":    fmt.Sprintf("%.2f", c.Proxy.DownloadMbps/8.0),
	}))
	if c.Proxy.SupportsUpload {
		fmt.Fprintf(&b, " · %s", i18n.Tf("t_net_speed_dual_upload_part", i18n.Args{"mbps": fmt.Sprintf("%.2f", c.Proxy.UploadMbps)}))
	}
	b.WriteString("\n")
	if c.Direct.DownloadMbps > 0 && c.Proxy.DownloadMbps > 0 {
		fmt.Fprintf(&b, "- %s\n", i18n.Tf("t_net_speed_dual_ratio_line", i18n.Args{
			"ratio": fmt.Sprintf("%.2f", c.Proxy.DownloadMbps/c.Direct.DownloadMbps),
		}))
	}
	return b.String()
}
