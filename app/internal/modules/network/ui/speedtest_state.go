package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
)

// speedTestState 集中管理「网络检查 -> 带宽测速」页签的实时状态、双测对比与 DuckDB 持久化历史
type speedTestState struct {
	NodeID      string
	CustomURL   string
	Preset      netcheck.SpeedPreset
	Running     bool
	DualMode    bool
	DualRound   int // 1=直连, 2=代理
	Phase       netcheck.SpeedPhase
	StageLabel  string
	Progress    float32
	CurrentMbps float64
	Live        netcheck.SpeedProgress
	LastResult  *netcheck.SpeedResult
	DualResult  *netcheck.DualSpeedComparison
	History     []netcheck.SpeedResult
	HistoryVer  uint64
	RunSeq      uint64
	Cancel      context.CancelFunc
	CancelSeq   uint64
	CancelMu    sync.Mutex

	chartSamplesCache     []uikit.SpeedSample
	chartSamplesCacheLen  int
	chartSamplesLastMbps  float64
	chartSamplesLastPhase netcheck.SpeedPhase
}

func (sw *speedTestState) convertedChartSamples(samples []netcheck.SpeedSample) []uikit.SpeedSample {
	n := len(samples)
	if n == 0 {
		return nil
	}
	last := samples[n-1]
	if len(sw.chartSamplesCache) == n && sw.chartSamplesCacheLen == n &&
		sw.chartSamplesLastMbps == last.Mbps && sw.chartSamplesLastPhase == last.Phase {
		return sw.chartSamplesCache
	}
	conv := make([]uikit.SpeedSample, n)
	for i, s := range samples {
		conv[i] = uikit.SpeedSample{Mbps: s.Mbps, Phase: uikit.SpeedPhase(s.Phase)}
	}
	sw.chartSamplesCache = conv
	sw.chartSamplesCacheLen = n
	sw.chartSamplesLastMbps = last.Mbps
	sw.chartSamplesLastPhase = last.Phase
	return conv
}

func defaultSpeedTestState() speedTestState {
	return speedTestState{
		NodeID: "cloudflare",
		Preset: netcheck.PresetStandard,
		Phase:  netcheck.PhaseIdle,
	}
}

// CancelSpeedTest 立即中断当前正在运行的带宽测速并断开全部流式连接
func (m *Module) CancelSpeedTest() {
	m.speedWS.CancelMu.Lock()
	cancel := m.speedWS.Cancel
	m.speedWS.Cancel = nil
	m.speedWS.CancelMu.Unlock()
	if cancel != nil {
		cancel()
		uikit.MarkScopedUpdate()
	}
}

// resolveSelectedSpeedNode 按当前选择的节点 ID 或自定义 URL 构造目标 SpeedNode
func (m *Module) resolveSelectedSpeedNode() (netcheck.SpeedNode, error) {
	if m.speedWS.NodeID == "custom" {
		return netcheck.BuildCustomSpeedNode(m.speedWS.CustomURL)
	}
	if n, ok := netcheck.FindSpeedNode(m.speedWS.NodeID); ok {
		return n, nil
	}
	nodes := netcheck.BuiltinSpeedNodes()
	return nodes[0], nil
}

// StartSpeedTestAsync 启动单轮多线程带宽测速（默认使用顶部所选代理模式）
func (m *Module) StartSpeedTestAsync() {
	node, err := m.resolveSelectedSpeedNode()
	if err != nil {
		m.toast(i18n.T("t_speedtest_toast_invalid_node"), i18n.FormatError(err), "warning")
		uikit.MarkScopedUpdate()
		return
	}

	if m.isDemo() {
		m.runDemoSingleSpeedTest(node)
		return
	}

	m.CancelSpeedTest()
	m.speedWS.RunSeq++
	mySeq := m.speedWS.RunSeq
	ctx, cancel := context.WithCancel(context.Background())
	m.speedWS.CancelMu.Lock()
	m.speedWS.Cancel = cancel
	m.speedWS.CancelSeq = mySeq
	m.speedWS.CancelMu.Unlock()

	preset := m.speedWS.Preset
	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	hub := m.hub()

	m.speedWS.Running = true
	m.speedWS.DualMode = false
	m.syncTickNeedFlags()
	m.speedWS.DualRound = 0
	m.speedWS.Phase = netcheck.PhasePing
	m.speedWS.StageLabel = i18n.T("t_speedtest_stage_init")
	m.speedWS.Progress = 0.04
	m.speedWS.CurrentMbps = 0
	m.speedWS.Live = netcheck.SpeedProgress{Phase: netcheck.PhasePing}
	m.speedRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()

	go func() {
		defer func() {
			cancel()
			m.speedWS.CancelMu.Lock()
			if m.speedWS.CancelSeq == mySeq {
				m.speedWS.Cancel = nil
			}
			m.speedWS.CancelMu.Unlock()
		}()

		res := netcheck.RunSpeedTest(ctx, netcheck.SpeedOptions{
			Node:        node,
			Preset:      preset,
			Mode:        mode,
			CustomProxy: customProxy,
		}, func(p netcheck.SpeedProgress) {
			m.updateUI(func() {
				if m.speedWS.RunSeq != mySeq {
					uikit.MarkScopedUpdate()
					return
				}
				m.speedWS.Phase = p.Phase
				m.speedWS.StageLabel = p.Label
				m.speedWS.Progress = p.Progress
				m.speedWS.CurrentMbps = p.CurrentMbps
				m.speedWS.Live = p
				m.speedRev.Bump()
			})
		})

		var savedID int64
		if res.Phase == netcheck.PhaseDone && hub != nil && hub.Analytics != nil {
			if id, serr := hub.Analytics.AppendSpeedTestRecord(speedResultToStorageRecord(res)); serr == nil {
				savedID = id
				res.ID = savedID
			}
		}

		m.updateUI(func() {
			if m.speedWS.RunSeq != mySeq {
				uikit.MarkScopedUpdate()
				return
			}
			m.speedWS.Running = false
			m.speedWS.Phase = res.Phase
			m.syncTickNeedFlags()
			m.speedWS.Progress = 1
			cp := res
			m.speedWS.LastResult = &cp
			switch res.Phase {
			case netcheck.PhaseDone:
				m.speedWS.StageLabel = i18n.Tf("t_speedtest_stage_done_down", i18n.Args{"mbps": fmt.Sprintf("%.1f", res.DownloadMbps)})
				m.speedWS.History = append([]netcheck.SpeedResult{cp}, m.speedWS.History...)
				if len(m.speedWS.History) > 80 {
					m.speedWS.History = m.speedWS.History[:80]
				}
				m.speedWS.HistoryVer++
				msg := i18n.Tf("t_speedtest_toast_done_desc", i18n.Args{
					"ping": fmt.Sprintf("%.1f", res.PingMs),
					"down": fmt.Sprintf("%.1f", res.DownloadMbps),
				})
				if res.SupportsUpload && res.UploadMbps > 0 {
					msg = i18n.Tf("t_speedtest_toast_done_desc_up", i18n.Args{
						"ping": fmt.Sprintf("%.1f", res.PingMs),
						"down": fmt.Sprintf("%.1f", res.DownloadMbps),
						"up":   fmt.Sprintf("%.1f", res.UploadMbps),
					})
				}
				m.toast(i18n.T("t_speedtest_toast_done_title"), msg, "success")
			case netcheck.PhaseCanceled:
				m.speedWS.StageLabel = i18n.T("t_speedtest_stage_stopped")
				m.toast(i18n.T("t_speedtest_toast_stopped_title"), i18n.T("t_speedtest_toast_stopped_desc"), "info")
			default:
				m.speedWS.StageLabel = firstNonEmpty(res.ErrorMsg, i18n.T("t_speedtest_stage_failed"))
				m.toast(i18n.T("t_speedtest_toast_failed_title"), firstNonEmpty(res.ErrorMsg, i18n.T("t_speedtest_toast_failed_fallback")), "error")
			}
			m.speedRev.Bump()
			m.tabRev.Bump()
			uikit.BumpChrome()
		})
	}()
}

// StartDualSpeedTestAsync 启动一键「直连 vs 代理」双轮对比测速
func (m *Module) StartDualSpeedTestAsync() {
	node, err := m.resolveSelectedSpeedNode()
	if err != nil {
		m.toast(i18n.T("t_speedtest_toast_invalid_node"), i18n.FormatError(err), "warning")
		uikit.MarkScopedUpdate()
		return
	}

	if m.isDemo() {
		m.runDemoDualSpeedTest(node)
		return
	}

	// 预先校验代理可用，避免跑完直连才发现无代理
	targetProxyMode := m.netMode
	if targetProxyMode == netcheck.ProxyDirect || targetProxyMode == "" {
		targetProxyMode = netcheck.ProxyAuto
	}
	proxyURL, _, perr := netcheck.ResolveEffectiveProxy(targetProxyMode, strings.TrimSpace(m.netCustomProxy))
	if perr != nil {
		m.toast(i18n.T("t_speedtest_toast_dual_cannot_start"), i18n.FormatError(perr), "warning")
		uikit.MarkScopedUpdate()
		return
	}
	if proxyURL == "" {
		m.toast(i18n.T("t_speedtest_toast_no_proxy_title"), i18n.T("t_speedtest_toast_no_proxy_desc"), "warning")
		uikit.MarkScopedUpdate()
		return
	}

	m.CancelSpeedTest()
	m.speedWS.RunSeq++
	mySeq := m.speedWS.RunSeq
	ctx, cancel := context.WithCancel(context.Background())
	m.speedWS.CancelMu.Lock()
	m.speedWS.Cancel = cancel
	m.speedWS.CancelSeq = mySeq
	m.speedWS.CancelMu.Unlock()

	preset := m.speedWS.Preset
	customProxy := strings.TrimSpace(m.netCustomProxy)
	hub := m.hub()

	m.speedWS.Running = true
	m.speedWS.DualMode = true
	m.syncTickNeedFlags()
	m.speedWS.DualRound = 1
	m.speedWS.Phase = netcheck.PhasePing
	m.speedWS.StageLabel = i18n.T("t_speedtest_stage_dual_init")
	m.speedWS.Progress = 0.03
	m.speedWS.CurrentMbps = 0
	m.speedWS.Live = netcheck.SpeedProgress{Phase: netcheck.PhasePing}
	m.speedRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()

	go func() {
		defer func() {
			cancel()
			m.speedWS.CancelMu.Lock()
			if m.speedWS.CancelSeq == mySeq {
				m.speedWS.Cancel = nil
			}
			m.speedWS.CancelMu.Unlock()
		}()

		comp, derr := netcheck.RunDualSpeedTest(ctx, node, preset, targetProxyMode, customProxy, func(round int, p netcheck.SpeedProgress) {
			m.updateUI(func() {
				if m.speedWS.RunSeq != mySeq {
					uikit.MarkScopedUpdate()
					return
				}
				m.speedWS.DualRound = round
				m.speedWS.Phase = p.Phase
				m.speedWS.StageLabel = p.Label
				m.speedWS.Progress = p.Progress
				m.speedWS.CurrentMbps = p.CurrentMbps
				m.speedWS.Live = p
				m.speedRev.Bump()
			})
		})

		if derr == nil && hub != nil && hub.Analytics != nil {
			if comp.Direct.Phase == netcheck.PhaseDone {
				if id, serr := hub.Analytics.AppendSpeedTestRecord(speedResultToStorageRecord(comp.Direct)); serr == nil {
					comp.Direct.ID = id
				}
			}
			if comp.Proxy.Phase == netcheck.PhaseDone {
				if id, serr := hub.Analytics.AppendSpeedTestRecord(speedResultToStorageRecord(comp.Proxy)); serr == nil {
					comp.Proxy.ID = id
				}
			}
		}

		m.updateUI(func() {
			if m.speedWS.RunSeq != mySeq {
				uikit.MarkScopedUpdate()
				return
			}
			m.applyDualSpeedCompletion(comp, derr)
		})
	}()
}

// applyDualSpeedCompletion 统一处理双测结束状态（两轮均失败明确报失败，单轮成功按有效通道落结果并给出提醒）
func (m *Module) applyDualSpeedCompletion(comp netcheck.DualSpeedComparison, derr error) {
	defer func() {
		m.speedRev.Bump()
		m.tabRev.Bump()
		uikit.BumpChrome()
	}()
	m.speedWS.Running = false
	m.speedWS.DualMode = false
	m.speedWS.Progress = 1
	m.syncTickNeedFlags()

	directOK := comp.Direct.Phase == netcheck.PhaseDone
	proxyOK := comp.Proxy.Phase == netcheck.PhaseDone

	if derr != nil {
		if derr == context.Canceled {
			m.speedWS.Phase = netcheck.PhaseCanceled
			m.speedWS.StageLabel = i18n.T("t_speedtest_stage_dual_stopped")
			m.toast(i18n.T("t_speedtest_toast_dual_stopped"), "", "info")
			return
		}
		if comp.Direct.Phase != "" || comp.Proxy.Phase != "" {
			cp := comp
			m.speedWS.DualResult = &cp
		}
		m.speedWS.Phase = netcheck.PhaseError
		m.speedWS.StageLabel = i18n.FormatError(derr)
		m.toast(i18n.T("t_speedtest_toast_dual_failed"), i18n.FormatError(derr), "error")
		return
	}

	cp := comp
	m.speedWS.DualResult = &cp

	if !directOK && !proxyOK {
		errMsg := firstNonEmpty(comp.Proxy.ErrorMsg, comp.Direct.ErrorMsg, i18n.T("t_speedtest_stage_failed"))
		m.speedWS.Phase = netcheck.PhaseError
		m.speedWS.StageLabel = errMsg
		m.toast(i18n.T("t_speedtest_toast_dual_failed"), errMsg, "error")
		return
	}

	if proxyOK {
		proxyCopy := comp.Proxy
		m.speedWS.LastResult = &proxyCopy
	} else {
		directCopy := comp.Direct
		m.speedWS.LastResult = &directCopy
	}
	m.speedWS.Phase = netcheck.PhaseDone
	m.speedWS.StageLabel = i18n.Tf("t_speedtest_stage_dual_done", i18n.Args{
		"direct": fmt.Sprintf("%.1f", comp.Direct.DownloadMbps),
		"proxy":  fmt.Sprintf("%.1f", comp.Proxy.DownloadMbps),
	})
	if directOK {
		m.speedWS.History = append([]netcheck.SpeedResult{comp.Direct}, m.speedWS.History...)
		m.speedWS.HistoryVer++
	}
	if proxyOK {
		m.speedWS.History = append([]netcheck.SpeedResult{comp.Proxy}, m.speedWS.History...)
		m.speedWS.HistoryVer++
	}
	if len(m.speedWS.History) > 80 {
		m.speedWS.History = m.speedWS.History[:80]
	}
	if directOK && proxyOK {
		m.toast(i18n.T("t_speedtest_toast_dual_done_title"), m.speedWS.StageLabel, "success")
	} else {
		m.toast(i18n.T("t_speedtest_toast_dual_done_title"), m.speedWS.StageLabel, "warning")
	}
}

// loadSpeedHistoryFromHub 冷启动从 DuckDB 2.0 LTS 列存分析库载入测速历史
func (m *Module) loadSpeedHistoryFromHub() {
	h := m.hub()
	if h == nil || h.Analytics == nil {
		return
	}
	rows, err := h.Analytics.ListSpeedTestRecords(50)
	if err != nil || len(rows) == 0 {
		return
	}
	list := make([]netcheck.SpeedResult, 0, len(rows))
	for _, r := range rows {
		list = append(list, storageRecordToSpeedResult(r))
	}
	m.speedWS.History = list
	m.speedWS.HistoryVer++
	if len(list) > 0 && m.speedWS.LastResult == nil {
		cp := list[0]
		m.speedWS.LastResult = &cp
	}
	m.speedRev.Bump()
	m.tabRev.Bump()
}

// DeleteSpeedRecordAsync 删除单条持久化测速历史记录
func (m *Module) DeleteSpeedRecordAsync(id int64, index int) {
	if m.isDemo() {
		if index >= 0 && index < len(m.speedWS.History) {
			m.speedWS.History = append(m.speedWS.History[:index], m.speedWS.History[index+1:]...)
			m.speedWS.HistoryVer++
		}
		m.speedRev.Bump()
		m.tabRev.Bump()
		m.toast(i18n.T("t_speedtest_toast_demo_mode"), i18n.T("t_speedtest_toast_demo_deleted"), "info")
		return
	}
	if index >= 0 && index < len(m.speedWS.History) {
		m.speedWS.History = append(m.speedWS.History[:index], m.speedWS.History[index+1:]...)
		m.speedWS.HistoryVer++
	}
	m.speedRev.Bump()
	m.tabRev.Bump()
	if h := m.hub(); id > 0 && h != nil && h.Analytics != nil {
		analytics := h.Analytics
		go func() {
			_ = analytics.DeleteSpeedTestRecord(id)
		}()
	}
}

// RequestClearSpeedHistory 弹出确认框清空全部历史测速记录
func (m *Module) RequestClearSpeedHistory() {
	if len(m.speedWS.History) == 0 {
		uikit.MarkScopedUpdate()
		return
	}
	uikit.MarkScopedUpdate()
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_speedtest_confirm_clear_title"),
		Message:      i18n.Tf("t_speedtest_confirm_clear_msg", i18n.Args{"count": len(m.speedWS.History)}),
		ConfirmLabel: i18n.T("t_speedtest_confirm_clear_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.speedWS.History = nil
			m.speedWS.DualResult = nil
			m.speedWS.HistoryVer++
			m.speedRev.Bump()
			m.tabRev.Bump()
			if h := m.hub(); !m.isDemo() && h != nil && h.Analytics != nil {
				analytics := h.Analytics
				go func() {
					_ = analytics.ClearSpeedTestRecords()
				}()
			}
			m.toast(i18n.T("t_speedtest_toast_history_cleared"), "", "info")
		},
	})
}

func speedResultToStorageRecord(r netcheck.SpeedResult) storage.SpeedTestRecord {
	return storage.SpeedTestRecord{
		TimestampMs:     r.TimestampMs,
		NodeID:          r.NodeID,
		NodeName:        r.NodeName,
		NodeRegion:      r.NodeRegion,
		ProxyMode:       string(r.ProxyMode),
		EffectiveProxy:  redactProxyForDisplay(r.EffectiveProxy),
		Preset:          string(r.Preset),
		PingMs:          r.PingMs,
		MinPingMs:       r.MinPingMs,
		JitterMs:        r.JitterMs,
		DownloadMbps:    r.DownloadMbps,
		PeakDownMbps:    r.PeakDownMbps,
		UploadMbps:      r.UploadMbps,
		PeakUpMbps:      r.PeakUpMbps,
		DownloadedBytes: r.DownloadedBytes,
		UploadedBytes:   r.UploadedBytes,
		ServerEdge:      r.ServerEdge,
		ClientIP:        r.ClientIP,
		DualGroupID:     r.DualGroupID,
		ErrorMsg:        netcheck.RedactEmbeddedCredentials(r.ErrorMsg),
	}
}

func storageRecordToSpeedResult(r storage.SpeedTestRecord) netcheck.SpeedResult {
	return netcheck.SpeedResult{
		ID:              r.ID,
		TimestampMs:     r.TimestampMs,
		NodeID:          r.NodeID,
		NodeName:        r.NodeName,
		NodeRegion:      r.NodeRegion,
		ProxyMode:       netcheck.ProxyMode(r.ProxyMode),
		EffectiveProxy:  redactProxyForDisplay(r.EffectiveProxy),
		Preset:          netcheck.SpeedPreset(r.Preset),
		Phase:           netcheck.PhaseDone,
		PingMs:          r.PingMs,
		MinPingMs:       r.MinPingMs,
		JitterMs:        r.JitterMs,
		DownloadMbps:    r.DownloadMbps,
		PeakDownMbps:    r.PeakDownMbps,
		UploadMbps:      r.UploadMbps,
		PeakUpMbps:      r.PeakUpMbps,
		SupportsUpload:  r.UploadMbps > 0 || r.NodeID == "cloudflare",
		DownloadedBytes: r.DownloadedBytes,
		UploadedBytes:   r.UploadedBytes,
		ServerEdge:      r.ServerEdge,
		ClientIP:        r.ClientIP,
		DualGroupID:     r.DualGroupID,
		ErrorMsg:        netcheck.RedactEmbeddedCredentials(r.ErrorMsg),
	}
}

// --- 演示模式测速数据与交互仿真 ---

func (m *Module) seedDemoSpeedTest() {
	now := time.Now()
	demoSamples := []netcheck.SpeedSample{
		{Phase: netcheck.PhaseDownload, ElapsedMs: 200, Mbps: 118},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 400, Mbps: 214},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 600, Mbps: 288},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 800, Mbps: 312},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 1000, Mbps: 345},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 1200, Mbps: 332},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 1400, Mbps: 368},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 1600, Mbps: 356},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 1800, Mbps: 341},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 2000, Mbps: 362},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 2200, Mbps: 358},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 2400, Mbps: 374},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 2600, Mbps: 349},
		{Phase: netcheck.PhaseDownload, ElapsedMs: 2800, Mbps: 365},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 200, Mbps: 62},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 400, Mbps: 98},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 600, Mbps: 118},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 800, Mbps: 126},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 1000, Mbps: 132},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 1200, Mbps: 129},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 1400, Mbps: 136},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 1600, Mbps: 124},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 1800, Mbps: 131},
		{Phase: netcheck.PhaseUpload, ElapsedMs: 2000, Mbps: 128},
	}

	cfName := i18n.Lookup("t_net_speed_node_cloudflare_name", i18n.T("t_speedtest_node_cloudflare"))
	cfRegion := i18n.Lookup("t_net_speed_node_cloudflare_region", i18n.T("t_speedtest_region_global"))
	txName := i18n.Lookup("t_net_speed_node_tencent_name", i18n.T("t_speedtest_node_tencent"))
	txRegion := i18n.Lookup("t_net_speed_node_tencent_region", i18n.T("t_speedtest_region_domestic_bgp"))

	directRec := netcheck.SpeedResult{
		ID:              101,
		TimestampMs:     now.Add(-9 * time.Minute).UnixMilli(),
		NodeID:          "cloudflare",
		NodeName:        cfName,
		NodeRegion:      cfRegion,
		ProxyMode:       netcheck.ProxyDirect,
		Preset:          netcheck.PresetStandard,
		Phase:           netcheck.PhaseDone,
		PingMs:          164.2,
		MinPingMs:       151.8,
		JitterMs:        14.6,
		DownloadMbps:    74.8,
		PeakDownMbps:    92.5,
		UploadMbps:      28.4,
		PeakUpMbps:      35.1,
		SupportsUpload:  true,
		DownloadedBytes: 56 << 20,
		UploadedBytes:   18 << 20,
		ServerEdge:      "LAX (US)",
		ClientIP:        "114.242.18.92",
		DualGroupID:     "demo_dual_1",
	}

	proxyRec := netcheck.SpeedResult{
		ID:              102,
		TimestampMs:     now.Add(-8 * time.Minute).UnixMilli(),
		NodeID:          "cloudflare",
		NodeName:        cfName,
		NodeRegion:      cfRegion,
		ProxyMode:       netcheck.ProxyAuto,
		EffectiveProxy:  "http://127.0.0.1:7897",
		Preset:          netcheck.PresetStandard,
		Phase:           netcheck.PhaseDone,
		PingMs:          46.8,
		MinPingMs:       42.5,
		JitterMs:        3.2,
		DownloadMbps:    348.6,
		PeakDownMbps:    374.2,
		UploadMbps:      126.4,
		PeakUpMbps:      136.0,
		SupportsUpload:  true,
		DownloadedBytes: 214 << 20,
		UploadedBytes:   76 << 20,
		ServerEdge:      "SIN (SG)",
		ClientIP:        "104.28.210.45",
		DualGroupID:     "demo_dual_1",
		Samples:         demoSamples,
	}

	tencentRec := netcheck.SpeedResult{
		ID:              103,
		TimestampMs:     now.Add(-24 * time.Minute).UnixMilli(),
		NodeID:          "tencent",
		NodeName:        txName,
		NodeRegion:      txRegion,
		ProxyMode:       netcheck.ProxyDirect,
		Preset:          netcheck.PresetStandard,
		Phase:           netcheck.PhaseDone,
		PingMs:          14.6,
		MinPingMs:       12.8,
		JitterMs:        1.1,
		DownloadMbps:    782.4,
		PeakDownMbps:    864.0,
		SupportsUpload:  false,
		DownloadedBytes: 250 << 20,
		ClientIP:        "114.242.18.92",
	}

	m.speedWS.Phase = netcheck.PhaseDone
	m.speedWS.Progress = 1
	m.speedWS.StageLabel = i18n.Tf("t_speedtest_demo_stage_done", i18n.Args{"mbps": "348.6", "mbs": "43.6"})
	m.speedWS.LastResult = &proxyRec
	m.speedWS.Live = netcheck.SpeedProgress{
		Phase:           netcheck.PhaseDone,
		Label:           m.speedWS.StageLabel,
		Progress:        1,
		CurrentMbps:     proxyRec.DownloadMbps,
		PingMs:          proxyRec.PingMs,
		MinPingMs:       proxyRec.MinPingMs,
		JitterMs:        proxyRec.JitterMs,
		DownloadMbps:    proxyRec.DownloadMbps,
		PeakDownMbps:    proxyRec.PeakDownMbps,
		UploadMbps:      proxyRec.UploadMbps,
		PeakUpMbps:      proxyRec.PeakUpMbps,
		DownloadedBytes: proxyRec.DownloadedBytes,
		UploadedBytes:   proxyRec.UploadedBytes,
		ServerEdge:      proxyRec.ServerEdge,
		ClientIP:        proxyRec.ClientIP,
		Samples:         demoSamples,
	}
	m.speedWS.DualResult = &netcheck.DualSpeedComparison{
		GroupID:   "demo_dual_1",
		NodeName:  cfName,
		Preset:    netcheck.PresetStandard,
		Direct:    directRec,
		Proxy:     proxyRec,
		CreatedAt: now.Add(-8 * time.Minute),
	}
	m.speedWS.History = []netcheck.SpeedResult{proxyRec, directRec, tencentRec}
	m.speedWS.HistoryVer++
}

func (m *Module) runDemoSingleSpeedTest(node netcheck.SpeedNode) {
	now := time.Now()
	down := 352.4
	up := 124.8
	ping := 44.5
	jitter := 2.8
	edge := "SIN (SG)"
	if !node.SupportsUpload {
		down = 746.2
		up = 0
		ping = 16.2
		jitter = 1.3
		edge = ""
	}
	nodeName := speedNodeDisplayName(node.ID, node.Name)
	rec := netcheck.SpeedResult{
		ID:              now.UnixMilli(),
		TimestampMs:     now.UnixMilli(),
		NodeID:          node.ID,
		NodeName:        nodeName,
		NodeRegion:      node.Region,
		ProxyMode:       m.netMode,
		EffectiveProxy:  m.netReport.EffectiveProxy,
		Preset:          m.speedWS.Preset,
		Phase:           netcheck.PhaseDone,
		PingMs:          ping,
		MinPingMs:       ping - 2.4,
		JitterMs:        jitter,
		DownloadMbps:    down,
		PeakDownMbps:    down * 1.12,
		UploadMbps:      up,
		PeakUpMbps:      up * 1.09,
		SupportsUpload:  node.SupportsUpload,
		DownloadedBytes: 180 << 20,
		UploadedBytes:   64 << 20,
		ServerEdge:      edge,
		Samples:         m.speedWS.Live.Samples,
	}
	if m.netMode == netcheck.ProxyDirect {
		rec.EffectiveProxy = ""
	}
	m.speedWS.LastResult = &rec
	m.speedWS.Phase = netcheck.PhaseDone
	m.speedWS.Progress = 1
	m.speedWS.StageLabel = i18n.Tf("t_speedtest_demo_single_stage_done", i18n.Args{
		"node": nodeName,
		"mbps": fmt.Sprintf("%.1f", down),
	})
	m.speedWS.History = append([]netcheck.SpeedResult{rec}, m.speedWS.History...)
	m.speedWS.HistoryVer++
	m.speedRev.Bump()
	m.tabRev.Bump()
	m.toast(i18n.T("t_speedtest_toast_demo_single_done"), i18n.Tf("t_speedtest_toast_demo_single_done_desc", i18n.Args{
		"node": nodeName,
		"ping": fmt.Sprintf("%.1f", ping),
		"down": fmt.Sprintf("%.1f", down),
	}), "success")
}

func (m *Module) runDemoDualSpeedTest(node netcheck.SpeedNode) {
	now := time.Now()
	grp := fmt.Sprintf("demo_dual_%d", now.UnixMilli())
	nodeName := speedNodeDisplayName(node.ID, node.Name)
	d := netcheck.SpeedResult{
		ID:              now.UnixMilli(),
		TimestampMs:     now.UnixMilli(),
		NodeID:          node.ID,
		NodeName:        nodeName,
		NodeRegion:      node.Region,
		ProxyMode:       netcheck.ProxyDirect,
		Preset:          m.speedWS.Preset,
		Phase:           netcheck.PhaseDone,
		PingMs:          158.0,
		MinPingMs:       146.2,
		JitterMs:        12.4,
		DownloadMbps:    82.4,
		PeakDownMbps:    98.2,
		UploadMbps:      30.2,
		PeakUpMbps:      36.5,
		SupportsUpload:  node.SupportsUpload,
		DownloadedBytes: 62 << 20,
		UploadedBytes:   20 << 20,
		DualGroupID:     grp,
	}
	pr := d
	pr.ID = now.UnixMilli() + 1
	pr.ProxyMode = netcheck.ProxyAuto
	pr.EffectiveProxy = firstNonEmpty(m.netReport.EffectiveProxy, "http://127.0.0.1:7897")
	pr.PingMs = 43.2
	pr.MinPingMs = 39.8
	pr.JitterMs = 2.9
	pr.DownloadMbps = 362.8
	pr.PeakDownMbps = 398.4
	pr.UploadMbps = 131.6
	pr.PeakUpMbps = 142.0
	pr.DownloadedBytes = 220 << 20
	pr.UploadedBytes = 78 << 20
	pr.ServerEdge = "HKG (HK)"
	if !node.SupportsUpload {
		d.UploadMbps, d.PeakUpMbps, d.UploadedBytes = 0, 0, 0
		pr.UploadMbps, pr.PeakUpMbps, pr.UploadedBytes = 0, 0, 0
	}
	m.speedWS.DualResult = &netcheck.DualSpeedComparison{
		GroupID:   grp,
		NodeName:  nodeName,
		Preset:    m.speedWS.Preset,
		Direct:    d,
		Proxy:     pr,
		CreatedAt: now,
	}
	m.speedWS.LastResult = &pr
	m.speedWS.History = append([]netcheck.SpeedResult{pr, d}, m.speedWS.History...)
	m.speedWS.HistoryVer++
	m.speedRev.Bump()
	m.tabRev.Bump()
	m.toast(i18n.T("t_speedtest_toast_demo_dual_done"), i18n.Tf("t_speedtest_toast_demo_dual_done_desc", i18n.Args{
		"direct": fmt.Sprintf("%.1f", d.DownloadMbps),
		"proxy":  fmt.Sprintf("%.1f", pr.DownloadMbps),
	}), "success")
}
