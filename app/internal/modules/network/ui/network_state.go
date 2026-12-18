package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
)

const (
	netSnapshotKVNamespace = "netcheck"
	netSnapshotKVKey       = "last_report_v1"
)

// cachedNetworkSnapshot 持久化在 Pebble v2 KV 中的最近一次网络诊断快照（支持 Stale-While-Revalidate 秒显）
type cachedNetworkSnapshot struct {
	SavedAt time.Time            `json:"savedAt"`
	Report  netcheck.CheckReport `json:"report"`
}

// 自定义地址只在本次会话使用。读取历史快照时同样排除旧版本留下的自定义目标。
func networkSnapshotResults(rows []netcheck.ProbeResult) []netcheck.ProbeResult {
	clean := make([]netcheck.ProbeResult, 0, len(rows))
	for _, r := range rows {
		if r.Target.Category == netcheck.CatCustom || strings.HasPrefix(r.Target.ID, "custom:") ||
			r.Status == netcheck.StatusPending || r.Status == netcheck.StatusRunning {
			continue
		}
		clean = append(clean, netcheck.SanitizeProbeResult(r))
	}
	return clean
}

// loadNetworkSnapshotFromHub 冷启动从 Pebble v2 KV 载入最近一次完整网络诊断快照，实现重启即秒显
func (m *Module) loadNetworkSnapshotFromHub() {
	h := m.hub()
	if m.isDemo() || h == nil || h.KV == nil {
		return
	}
	raw, ok, err := h.KV.GetCompressed(netSnapshotKVNamespace, netSnapshotKVKey)
	if err != nil || !ok || len(raw) == 0 {
		return
	}
	var snap cachedNetworkSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil || len(snap.Report.Results) == 0 {
		return
	}
	// 清理可能残留的未完成占位项，逐行全字段脱敏旧快照代理凭据，并按当前语言环境重算摘要结论
	cleanResults := networkSnapshotResults(snap.Report.Results)
	for _, r := range cleanResults {
		if r.Target.AgentID != "" {
			m.netAgentResults[r.Target.AgentID] = r
		}
	}
	if len(cleanResults) == 0 {
		return
	}
	snap.Report.Results = cleanResults
	snap.Report.EffectiveProxy = redactProxyForDisplay(snap.Report.EffectiveProxy)
	snap.Report.Summary = netcheck.BuildSummary(cleanResults, snap.Report.EffectiveProxy, snap.Report.ProxySource)
	m.netReport = snap.Report
	m.netReportRev.Bump()
	m.netSnapshotCached = true
	if !snap.SavedAt.IsZero() {
		m.netSnapshotAt = snap.SavedAt
	} else {
		m.netSnapshotAt = snap.Report.FinishedAt
	}
	m.probeRev.Bump()
	m.mapRev.Bump()
	m.publishProbeUpdated()
}

// saveNetworkSnapshotAsync 在后台协程将最新网络诊断快照 zstd 压缩写入 Pebble v2 KV
func (m *Module) saveNetworkSnapshotAsync(rep netcheck.CheckReport) {
	h := m.hub()
	if m.isDemo() || h == nil || h.KV == nil || len(rep.Results) == 0 {
		return
	}
	kv := h.KV
	// 拷贝干净切片避免后台序列化与主线程并发读写冲突
	clean := networkSnapshotResults(rep.Results)
	if len(clean) == 0 {
		return
	}
	cp := rep
	cp.EffectiveProxy = redactProxyForDisplay(cp.EffectiveProxy)
	cp.Results = clean
	savedAt := cp.FinishedAt
	if savedAt.IsZero() {
		savedAt = time.Now()
	}
	go func() {
		cp.Summary = netcheck.BuildSummary(clean, cp.EffectiveProxy, cp.ProxySource)
		raw, err := json.Marshal(cachedNetworkSnapshot{
			SavedAt: savedAt,
			Report:  cp,
		})
		if err != nil {
			return
		}
		_ = kv.PutCompressed(netSnapshotKVNamespace, netSnapshotKVKey, raw)
	}()
}

// ensureNetworkChecked 切入「网络检查」模块或冷启动时按需自动触发首次实时探测（含 --dev 与 SWR 快照刷新）
func (m *Module) ensureNetworkChecked() {
	if m.isDemo() || m.netRunning || m.netLiveChecked {
		return
	}
	m.RunNetworkCheckAsync(false, false)
}

// CancelNetworkCheck 安全取消当前正在进行的批量网络检测
func (m *Module) CancelNetworkCheck() {
	m.netCancelMu.Lock()
	cancel := m.netCancel
	m.netCancel = nil
	m.netCancelMu.Unlock()
	if cancel != nil {
		cancel()
		uikit.MarkScopedUpdate()
		return
	}
	// 兜底：若取消句柄已空但运行态仍滞留，立即复位运行状态避免停止按钮失效
	if m.netRunning {
		m.netRunning = false
		m.netCurrentLabel = ""
		m.resetRunningNetworkRowsToPending()
		m.syncTickNeedFlags()
		m.probeRev.Bump()
		uikit.BumpChrome()
	}
}

func (m *Module) resetRunningNetworkRowsToPending() {
	changed := false
	for i := range m.netReport.Results {
		if m.netReport.Results[i].Status == netcheck.StatusRunning {
			m.netReport.Results[i].Status = netcheck.StatusPending
			changed = true
		}
	}
	if changed {
		m.netReport.Summary = netcheck.BuildSummary(m.netReport.Results, m.netReport.EffectiveProxy, m.netReport.ProxySource)
		m.netReportRev.Bump()
	}
}

func (m *Module) cancelDiagnosticContext() {
	m.netTargetProbes.CancelAll()
	m.CancelNetworkCheck()
	m.netRunSeq++
	m.netCustomSeq++
	m.netCustomRunning = false
	m.netRunning = false
	m.netCurrentLabel = ""
	m.resetRunningNetworkRowsToPending()
	m.syncTickNeedFlags()
}

// SetNetworkProxyMode 切换网络诊断/测速/链路地图共享代理模式：无条件取消旧检测与旧出口体检、推进代次并复位陈旧结果，防止旧代理结论覆盖新模式
func (m *Module) SetNetworkProxyMode(mode netcheck.ProxyMode) {
	if m.netMode == mode {
		return
	}
	m.netMode = mode
	m.cancelDiagnosticContext()
	m.clearDiagnosticExit()
	if mode == netcheck.ProxyAuto {
		m.refreshAutoProxySnapshot()
	}
	if m.netTab == netTabDiag && (mode == netcheck.ProxyAuto || mode == netcheck.ProxyDirect) {
		m.RunNetworkCheckAsync(false, false)
	}
	if ms := m.mapWS; ms != nil {
		hadAuditActivity := ms.ExitAuditLoaded || ms.ExitAuditRunning
		m.invalidateMapProxyContext()
		if (hadAuditActivity || m.netTab == netTabDiag || m.netTab == netTabMap) &&
			(mode == netcheck.ProxyAuto || mode == netcheck.ProxyDirect) {
			m.RefreshExitAuditAsync()
		}
	}
	m.invalidateIPAuditProxyContext()
	m.tabRev.Bump()
	m.probeRev.Bump()
	m.speedRev.Bump()
	m.mapRev.Bump()
	m.ipAuditRev.Bump()
	uikit.BumpChrome()
}

// prepareNetworkProbePlaceholders 按当前状态预填充或原地置为「探测中」态；若处于启动 SWR 快照后台刷新则保留旧值原地流式替换
func (m *Module) prepareNetworkProbePlaceholders(targets []netcheck.ProbeTarget, agentsOnly bool, keepCachedForSWR bool) {
	proxyHint := ""
	sourceHint := "direct"
	if m.netMode == netcheck.ProxyCustom {
		proxyHint = redactProxyForDisplay(strings.TrimSpace(m.netCustomProxy))
		sourceHint = "custom"
	} else if m.netMode == netcheck.ProxyAuto && m.netReport.Mode == netcheck.ProxyAuto {
		proxyHint = redactProxyForDisplay(m.netReport.EffectiveProxy)
		sourceHint = m.netReport.ProxySource
	}

	// 1. 尚无任何历史结果（冷启动无缓存）：立即预填全部内置目标为「探测中」态，首帧即满屏可见
	if len(m.netReport.Results) == 0 {
		m.netReport = netcheck.CheckReport{
			Mode:           m.netMode,
			EffectiveProxy: proxyHint,
			ProxySource:    sourceHint,
			StartedAt:      time.Now(),
			Results:        netcheck.PendingResults(targets, netcheck.StatusRunning),
		}
		m.netReport.Summary = netcheck.BuildSummary(m.netReport.Results, proxyHint, sourceHint)
		m.netReportRev.Bump()
		return
	}

	// 2. 启动 SWR 静默后台刷新：保留已秒显的缓存延迟与出口 IP，仅补全目录新增目标，后续节点测完即原地替换
	if keepCachedForSWR {
		existing := make(map[string]bool, len(m.netReport.Results))
		for _, r := range m.netReport.Results {
			existing[r.Target.ID] = true
		}
		for _, t := range targets {
			if !existing[t.ID] {
				m.netReport.Results = append(m.netReport.Results, netcheck.ProbeResult{
					Target: t,
					Status: netcheck.StatusRunning,
				})
			}
		}
		m.netReportRev.Bump()
		return
	}

	// 3. 手动重测或切换代理模式：将本次目标行置为「探测中」态，给用户清晰的即时反馈
	targetMap := make(map[string]netcheck.ProbeTarget, len(targets))
	for _, t := range targets {
		targetMap[t.ID] = t
	}
	if m.netMode != m.netReport.Mode {
		m.netReport.ExitIP = netcheck.ExitIPInfo{}
	}
	m.netReport.Mode = m.netMode
	m.netReport.EffectiveProxy = proxyHint
	m.netReport.ProxySource = sourceHint
	m.netReport.StartedAt = time.Now()

	seen := make(map[string]bool, len(m.netReport.Results))
	updated := make([]netcheck.ProbeResult, 0, max(len(m.netReport.Results), len(targets)))
	for _, old := range m.netReport.Results {
		if t, ok := targetMap[old.Target.ID]; ok {
			updated = append(updated, netcheck.ProbeResult{
				Target: t,
				Status: netcheck.StatusRunning,
			})
			seen[old.Target.ID] = true
		} else if agentsOnly {
			updated = append(updated, old)
			seen[old.Target.ID] = true
		}
	}
	for _, t := range targets {
		if !seen[t.ID] {
			updated = append(updated, netcheck.ProbeResult{
				Target: t,
				Status: netcheck.StatusRunning,
			})
		}
	}
	m.netReport.Results = updated
	m.netReport.Summary = netcheck.BuildSummary(updated, proxyHint, sourceHint)
	m.netReportRev.Bump()
}

// applyStreamingNetworkBatch 将后台流式返回的一批探测结果原地合入主列表并重算摘要
func (m *Module) applyStreamingNetworkBatch(batch []netcheck.ProbeResult, exitIP *netcheck.ExitIPInfo, done, total int, lastLabel string) {
	if exitIP != nil {
		if exitIP.DomesticIP != "" {
			m.netReport.ExitIP.DomesticIP = exitIP.DomesticIP
			m.netReport.ExitIP.DomesticLoc = exitIP.DomesticLoc
		}
		if exitIP.GlobalIP != "" {
			m.netReport.ExitIP.GlobalIP = exitIP.GlobalIP
			m.netReport.ExitIP.GlobalLoc = exitIP.GlobalLoc
			m.netReport.ExitIP.GlobalColo = exitIP.GlobalColo
		}
	}
	if len(batch) > 0 {
		idxByID := make(map[string]int, len(m.netReport.Results))
		for i, r := range m.netReport.Results {
			idxByID[r.Target.ID] = i
		}
		for _, item := range batch {
			if item.Target.ID == "" {
				continue
			}
			if item.Target.AgentID != "" {
				m.netAgentResults[item.Target.AgentID] = item
			}
			if item.ViaProxy != "" && m.netReport.EffectiveProxy == "" {
				m.netReport.EffectiveProxy = redactProxyForDisplay(item.ViaProxy)
			}
			if idx, ok := idxByID[item.Target.ID]; ok {
				m.netReport.Results[idx] = item
			} else {
				idxByID[item.Target.ID] = len(m.netReport.Results)
				m.netReport.Results = append(m.netReport.Results, item)
			}
		}
		m.netReport.Summary = netcheck.BuildSummary(m.netReport.Results, m.netReport.EffectiveProxy, m.netReport.ProxySource)
		m.netReportRev.Bump()
	}
	if done > 0 {
		m.netDone = done
	}
	if total > 0 {
		m.netTotal = total
	}
	if lastLabel != "" {
		m.netCurrentLabel = lastLabel
	}
}

// RunNetworkCheckAsync 并发执行全量分层网络或仅 Agent 官网可达性检测（支持首帧占位、流式实时刷出与 SWR 快照刷新）
func (m *Module) RunNetworkCheckAsync(agentsOnly bool, notify bool) {
	if m.isDemo() {
		if notify {
			m.toast(i18n.T("t_network_toast_demo_refreshed"), i18n.Tf("t_network_toast_demo_refreshed_desc", i18n.Args{
				"ok":    m.netReport.Summary.Reachable,
				"total": m.netReport.Summary.Total,
			}), "info")
		}
		uikit.MarkScopedUpdate()
		return
	}

	m.CancelNetworkCheck()
	m.netTargetProbes.CancelAll()
	m.netCustomSeq++
	m.netCustomRunning = false

	catalog := registry.Catalog()
	var targets []netcheck.ProbeTarget
	if agentsOnly {
		targets = netcheck.AgentSiteTargets(catalog)
	} else {
		targets = netcheck.BuiltinTargets(catalog)
	}

	opts := netcheck.Options{
		Mode:          m.netMode,
		CustomProxy:   strings.TrimSpace(m.netCustomProxy),
		Timeout:       5 * time.Second,
		Concurrency:   12,
		IncludeExitIP: !agentsOnly,
	}

	m.netRunSeq++
	mySeq := m.netRunSeq
	proxyKey := m.currentProxyContextKey()
	if !agentsOnly {
		m.netExitKey = ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.netCancelMu.Lock()
	m.netCancel = cancel
	m.netCancelSeq = mySeq
	m.netCancelMu.Unlock()

	keepCachedForSWR := !notify && !agentsOnly && m.netSnapshotCached && m.netMode == m.netReport.Mode
	m.prepareNetworkProbePlaceholders(targets, agentsOnly, keepCachedForSWR)

	m.netRunning = true
	m.netDone = 0
	m.netTotal = len(targets)
	m.netCurrentLabel = i18n.T("t_network_progress_initializing")
	m.syncTickNeedFlags()
	m.probeRev.Bump()
	uikit.BumpChrome()

	go func() {
		defer func() {
			cancel()
			m.netCancelMu.Lock()
			if m.netCancelSeq == mySeq {
				m.netCancel = nil
			}
			m.netCancelMu.Unlock()
		}()

		start := m.observeAutoProxy(opts.Mode)
		opts.AutoProxy = start.route
		var (
			batchMu       sync.Mutex
			pendingBatch  []netcheck.ProbeResult
			pendingExitIP *netcheck.ExitIPInfo
			pendingDone   int
			pendingTotal  = len(targets)
		)

		flushPending := func() {
			batchMu.Lock()
			if len(pendingBatch) == 0 && pendingExitIP == nil {
				batchMu.Unlock()
				return
			}
			flushBatch := pendingBatch
			pendingBatch = nil
			exitCopy := pendingExitIP
			pendingExitIP = nil
			done, total := pendingDone, pendingTotal
			batchMu.Unlock()

			lastLabel := ""
			if len(flushBatch) > 0 {
				lastLabel = networkTargetName(flushBatch[len(flushBatch)-1].Target)
			}
			m.updateUI(func() {
				if m.netRunSeq != mySeq {
					uikit.MarkScopedUpdate()
					return
				}
				if (opts.Mode == netcheck.ProxyAuto && m.autoProxyKnown && start.route.Key() != m.autoProxyKey) ||
					(opts.Mode != netcheck.ProxyAuto && proxyKey != m.currentProxyContextKey()) {
					uikit.MarkScopedUpdate()
					return
				}
				m.applyStreamingNetworkBatch(flushBatch, exitCopy, done, total, lastLabel)
				m.probeRev.Bump()
				uikit.BumpChrome()
			})
		}

		// 160ms 节流合并刷出协程：避免 12 路并发回包高频抢占 UI 线程与触发全局外壳重绘
		stopFlusher := make(chan struct{})
		flusherDone := make(chan struct{})
		go func() {
			defer close(flusherDone)
			ticker := time.NewTicker(160 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopFlusher:
					return
				case <-ticker.C:
					flushPending()
				}
			}
		}()

		runner := m.netCheckRunner
		if runner == nil {
			runner = netcheck.RunCheck
		}
		report := runner(ctx, targets, opts, func(ev netcheck.ProgressEvent) {
			batchMu.Lock()
			if ev.Latest.Target.ID != "" {
				pendingBatch = append(pendingBatch, ev.Latest)
			}
			if ev.ExitIP != nil {
				cp := *ev.ExitIP
				pendingExitIP = &cp
			}
			if ev.Done > pendingDone {
				pendingDone = ev.Done
			}
			if ev.Total > 0 {
				pendingTotal = ev.Total
			}
			immediate := ev.ExitIP != nil || (ev.Total > 0 && ev.Done == ev.Total)
			batchMu.Unlock()

			if immediate {
				flushPending()
			}
		})

		close(stopFlusher)
		<-flusherDone
		flushPending()

		// 在 defer cancel() 之前捕获真实取消状态，避免异步 UI 回调执行时误判 ctx.Err() != nil
		wasCanceled := ctx.Err() != nil
		end := m.observeAutoProxy(opts.Mode)

		m.updateUI(func() {
			if m.netRunSeq != mySeq {
				uikit.MarkScopedUpdate()
				return
			}
			m.netRunning = false
			m.netCurrentLabel = ""

			if !m.acceptsProxyResult(opts.Mode, proxyKey, start.route, end) {
				m.clearDiagnosticExit()
				m.resetRunningNetworkRowsToPending()
				m.netLiveChecked = false
				m.flushAutoProxyRecheck()
				m.syncTickNeedFlags()
				m.probeRev.Bump()
				uikit.BumpChrome()
				return
			}

			// 更新所有 Agent 官网映射（联动「支持的 Agent」卡片徽章与 NetworkProbePort）
			for _, r := range report.Results {
				if r.Target.AgentID != "" {
					m.netAgentResults[r.Target.AgentID] = r
				}
			}

			if agentsOnly && len(m.netReport.Results) > 0 {
				// 仅测 Agent 官网时合并回既有完整报告，不丢失国内/国际/AI API 分组结果
				byID := map[string]netcheck.ProbeResult{}
				for _, r := range report.Results {
					byID[r.Target.ID] = r
				}
				merged := make([]netcheck.ProbeResult, 0, len(m.netReport.Results))
				seen := map[string]bool{}
				for _, old := range m.netReport.Results {
					if upd, ok := byID[old.Target.ID]; ok {
						merged = append(merged, upd)
						seen[old.Target.ID] = true
					} else {
						merged = append(merged, old)
						seen[old.Target.ID] = true
					}
				}
				for _, r := range report.Results {
					if !seen[r.Target.ID] {
						merged = append(merged, r)
					}
				}
				m.netReport.Results = merged
				m.netReport.FinishedAt = report.FinishedAt
				m.netReport.EffectiveProxy = redactProxyForDisplay(report.EffectiveProxy)
				m.netReport.ProxySource = report.ProxySource
				m.netReport.Summary = netcheck.BuildSummary(merged, m.netReport.EffectiveProxy, report.ProxySource)
			} else {
				report.EffectiveProxy = redactProxyForDisplay(report.EffectiveProxy)
				if report.Summary.Total == 0 && len(report.Results) > 0 {
					report.Summary = netcheck.BuildSummary(report.Results, report.EffectiveProxy, report.ProxySource)
				}
				m.netReport = report
			}
			if !agentsOnly && !wasCanceled {
				m.netExitKey = m.currentProxyContextKey()
			}

			if !wasCanceled {
				m.netLiveChecked = true
				m.netSnapshotCached = false
				m.netSnapshotAt = report.FinishedAt
				m.saveNetworkSnapshotAsync(m.netReport)
			}
			m.netReportRev.Bump()
			m.syncTickNeedFlags()
			m.probeRev.Bump()
			m.mapRev.Bump()
			m.flushAutoProxyRecheck()

			m.publishProbeUpdated()

			if notify {
				if wasCanceled {
					m.toast(i18n.T("t_network_toast_stopped"), i18n.Tf("t_network_toast_stopped_desc", i18n.Args{"done": m.netDone, "total": m.netTotal}), "info")
				} else if m.netReport.Summary.Failed == 0 {
					m.toast(i18n.T("t_network_toast_done"), m.netReport.Summary.Headline, "success")
				} else {
					m.toast(i18n.T("t_network_toast_done_with_errors"), m.netReport.Summary.Headline, "warning")
				}
			}
		})
	}()
}

// ProbeSingleNetworkTargetAsync 对列表中的单个目标发起快速重测
func (m *Module) ProbeSingleNetworkTargetAsync(target netcheck.ProbeTarget) {
	tName := m.displayTargetName(target)
	if m.isDemo() {
		m.toast(i18n.T("t_network_toast_demo_mode"), i18n.Tf("t_network_toast_demo_retest_desc", i18n.Args{"name": tName}), "info")
		uikit.MarkScopedUpdate()
		return
	}
	mySeq := m.netRunSeq
	ctx, targetSeq := m.netTargetProbes.Begin(target.ID, context.Background())
	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)

	// 立即将该行置为「探测中」提供即时反馈
	for i := range m.netReport.Results {
		if m.netReport.Results[i].Target.ID == target.ID {
			m.netReport.Results[i].Target = target
			m.netReport.Results[i].Status = netcheck.StatusRunning
			m.netReportRev.Bump()
			m.probeRev.Bump()
			break
		}
	}

	go func() {
		proxyURL, proxySrc, noProxy, sysOverride, err := netcheck.ResolveEffectiveProxyWithBypass(mode, customProxy)
		redactedProxy := redactProxyForDisplay(proxyURL)
		var res netcheck.ProbeResult
		if err != nil {
			res = netcheck.ProbeResult{
				Target:    target,
				Status:    netcheck.StatusFail,
				ErrorCode: "proxy_config",
				ErrorKind: i18n.T("t_network_err_proxy_config"),
				CheckedAt: time.Now(),
			}
			netcheck.AttachLocalizedError(&res, err)
		} else if client, cerr := netcheck.BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, 5*time.Second); cerr != nil {
			res = netcheck.ProbeResult{
				Target:    target,
				Status:    netcheck.StatusFail,
				ErrorCode: "proxy_init",
				ErrorKind: i18n.T("t_network_err_proxy_init"),
				ViaProxy:  redactedProxy,
				CheckedAt: time.Now(),
			}
			netcheck.AttachLocalizedError(&res, cerr)
		} else {
			defer client.CloseIdleConnections()
			res = netcheck.ProbeOne(ctx, client, target, proxyURL, 5*time.Second)
		}

		m.updateUI(func() {
			// 校验轮次、单目标代次与代理上下文：若期间已切换代理模式、发起新批量检测或同目标/同主机新路径检测，丢弃迟到结果
			if !m.netTargetProbes.Finish(target.ID, targetSeq) || m.netRunSeq != mySeq || m.netMode != mode || strings.TrimSpace(m.netCustomProxy) != customProxy {
				uikit.MarkScopedUpdate()
				return
			}
			if target.AgentID != "" {
				m.netAgentResults[target.AgentID] = res
			}
			replaced := false
			for i := range m.netReport.Results {
				if m.netReport.Results[i].Target.ID == target.ID {
					m.netReport.Results[i] = res
					replaced = true
					break
				}
			}
			if !replaced {
				m.netReport.Results = append(m.netReport.Results, res)
			}
			actualProxy := redactProxyForDisplay(res.ViaProxy)
			actualSrc := proxySrc
			if actualProxy == "" {
				for _, r := range m.netReport.Results {
					if strings.TrimSpace(r.ViaProxy) != "" {
						actualProxy = redactProxyForDisplay(r.ViaProxy)
						break
					}
				}
				if actualProxy == "" {
					actualSrc = "direct"
				}
			}
			m.netReport.EffectiveProxy = actualProxy
			m.netReport.ProxySource = actualSrc
			m.netReport.Summary = netcheck.BuildSummary(m.netReport.Results, actualProxy, actualSrc)
			m.netReportRev.Bump()
			m.probeRev.Bump()
			m.mapRev.Bump()
			m.saveNetworkSnapshotAsync(m.netReport)
			m.publishProbeUpdated()
			dispName := m.displayTargetName(target)
			if res.Reachable {
				m.toast(i18n.Tf("t_network_toast_target_ok_title", i18n.Args{"name": dispName}),
					i18n.Tf("t_network_toast_target_ok_desc", i18n.Args{"status": netcheck.LocalizedResultStatus(res), "ms": res.TotalMs}), "success")
			} else {
				m.toast(i18n.Tf("t_network_toast_target_fail_title", i18n.Args{"name": dispName}),
					firstNonEmpty(netcheck.LocalizedResultErrorKind(res), i18n.T("t_network_err_probe_failed"))+": "+m.displayProbeErrorDetail(res), "warning")
			}
		})
	}()
}

// ProbeCustomURLAsync 对用户输入的任意域名或网址发起即时单点诊断
func (m *Module) ProbeCustomURLAsync(raw string) {
	target, err := netcheck.NormalizeUserTarget(raw)
	if err != nil {
		m.toast(i18n.T("t_network_toast_invalid_url"), m.displayInvalidProbeURLError(raw, err), "warning")
		uikit.MarkScopedUpdate()
		return
	}
	if m.isDemo() {
		res := netcheck.ProbeResult{
			Target:      target,
			Status:      netcheck.StatusOK,
			Reachable:   true,
			StatusCode:  200,
			StatusLabel: i18n.Tf("t_network_demo_status_ok", i18n.Args{"code": 200}),
			DNSms:       14,
			TCPms:       32,
			TLSms:       48,
			TTFBms:      118,
			TotalMs:     126,
			ResolvedIP:  "104.18.32.47",
			ViaProxy:    m.netReport.EffectiveProxy,
			CheckedAt:   time.Now(),
		}
		m.netCustomResult = &res
		m.probeRev.Bump()
		m.toast(i18n.T("t_network_toast_demo_custom_done"), i18n.Tf("t_network_toast_demo_custom_done_desc", i18n.Args{"name": m.displayTargetName(target), "ms": 126}), "success")
		return
	}

	m.netCustomSeq++
	myCustomSeq := m.netCustomSeq
	ctx, targetSeq := m.netTargetProbes.Begin(target.ID, context.Background())
	m.netCustomRunning = true
	for i := range m.netReport.Results {
		if m.netReport.Results[i].Target.ID == target.ID {
			m.netReport.Results[i].Target = target
			m.netReport.Results[i].Status = netcheck.StatusRunning
			m.netReportRev.Bump()
			break
		}
	}
	m.syncTickNeedFlags()
	m.probeRev.Bump()
	mySeq := m.netRunSeq
	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)

	go func() {
		proxyURL, _, noProxy, sysOverride, perr := netcheck.ResolveEffectiveProxyWithBypass(mode, customProxy)
		var res netcheck.ProbeResult
		if perr != nil {
			res = netcheck.ProbeResult{
				Target:    target,
				Status:    netcheck.StatusFail,
				ErrorCode: "proxy_config",
				ErrorKind: i18n.T("t_network_err_proxy_config"),
				CheckedAt: time.Now(),
			}
			netcheck.AttachLocalizedError(&res, perr)
		} else if client, cerr := netcheck.BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, 6*time.Second); cerr != nil {
			res = netcheck.ProbeResult{
				Target:    target,
				Status:    netcheck.StatusFail,
				ErrorCode: "proxy_init",
				ErrorKind: i18n.T("t_network_err_proxy_init"),
				ViaProxy:  redactProxyForDisplay(proxyURL),
				CheckedAt: time.Now(),
			}
			netcheck.AttachLocalizedError(&res, cerr)
		} else {
			defer client.CloseIdleConnections()
			res = netcheck.ProbeOne(ctx, client, target, proxyURL, 6*time.Second)
		}

		m.updateUI(func() {
			if m.netCustomSeq == myCustomSeq {
				m.netCustomRunning = false
			}
			m.syncTickNeedFlags()
			if !m.netTargetProbes.Finish(target.ID, targetSeq) || m.netRunSeq != mySeq || m.netMode != mode || strings.TrimSpace(m.netCustomProxy) != customProxy {
				m.probeRev.Bump()
				return
			}
			if m.netCustomSeq == myCustomSeq {
				cp := res
				m.netCustomResult = &cp
			}
			// 同步记录到结果列表中，方便筛选查看
			replaced := false
			for i := range m.netReport.Results {
				if m.netReport.Results[i].Target.ID == target.ID {
					m.netReport.Results[i] = res
					replaced = true
					break
				}
			}
			if !replaced {
				m.netReport.Results = append([]netcheck.ProbeResult{res}, m.netReport.Results...)
			}
			m.netReport.Summary = netcheck.BuildSummary(m.netReport.Results, m.netReport.EffectiveProxy, m.netReport.ProxySource)
			m.netReportRev.Bump()
			m.probeRev.Bump()
			m.mapRev.Bump()
			m.saveNetworkSnapshotAsync(m.netReport)
			m.publishProbeUpdated()
		})
	}()
}

func (m *Module) networkModuleBadge() string {
	if m.netRunning && m.netTotal > 0 {
		return fmt.Sprintf("%d/%d", m.netDone, m.netTotal)
	}
	if m.netReport.Summary.Total == 0 || (m.netReport.Summary.Reachable == 0 && m.netReport.Summary.Failed == 0) {
		return ""
	}
	if m.netReport.Summary.Failed > 0 {
		return i18n.Tf("t_network_badge_fail_count", i18n.Args{"count": m.netReport.Summary.Failed})
	}
	return fmt.Sprintf("%d/%d", m.netReport.Summary.Reachable, m.netReport.Summary.Total)
}

// seedDemoNetwork 构造覆盖 5 大分层 + 全部内置 Agent 官网的演示网络检测报告
func (m *Module) seedDemoNetwork() {
	now := time.Now()
	allTargets := netcheck.BuiltinTargets(registry.Catalog())
	results := make([]netcheck.ProbeResult, 0, len(allTargets))
	if m.netAgentResults == nil {
		m.netAgentResults = map[string]netcheck.ProbeResult{}
	}
	for i, tg := range allTargets {
		res := netcheck.ProbeResult{
			Target:      tg,
			Status:      netcheck.StatusOK,
			Reachable:   true,
			StatusCode:  200,
			StatusLabel: i18n.Tf("t_network_demo_status_ok", i18n.Args{"code": 200}),
			DNSms:       int64(8 + (i*5)%22),
			TCPms:       int64(18 + (i*11)%65),
			TLSms:       int64(28 + (i*13)%90),
			TotalMs:     int64(75 + (i*29)%260),
			ResolvedIP:  fmt.Sprintf("104.18.%d.%d", 10+i%40, 20+(i*7)%200),
			ViaProxy:    "http://127.0.0.1:7897",
			CheckedAt:   now,
		}
		switch tg.Category {
		case netcheck.CatDomestic:
			res.DNSms = int64(5 + i*2)
			res.TCPms = int64(12 + i*4)
			res.TLSms = int64(18 + i*5)
			res.TotalMs = int64(36 + i*14)
			res.ResolvedIP = fmt.Sprintf("39.156.%d.%d", 60+i, 10+i*9)
			res.ViaProxy = ""
		case netcheck.CatAIAPI:
			if tg.ID == "api-openai" || tg.ID == "api-anthropic" || tg.ID == "api-xai" {
				res.Status = netcheck.StatusAuthOK
				res.StatusCode = 401
				res.StatusLabel = i18n.T("t_network_demo_status_401")
			}
		case netcheck.CatAgentSite:
			// 演示两项常见状态：1 项 WAF 403 但可达、1 项超时不可达，完整覆盖异常 UI 验收态
			if tg.AgentID == "claude_desktop" {
				res.Status = netcheck.StatusAuthOK
				res.StatusCode = 403
				res.StatusLabel = i18n.T("t_network_demo_status_403")
			} else if tg.AgentID == "grokbuild" {
				res.Status = netcheck.StatusFail
				res.Reachable = false
				res.StatusCode = 0
				res.TotalMs = 5000
				res.ErrorCode = "timeout"
				res.ErrorKind = i18n.T("t_network_demo_err_timeout")
				res.StatusLabel = i18n.T("t_network_demo_err_timeout")
				res.ErrorDetail = i18n.T("t_network_demo_err_timeout_detail")
			}
		}
		if res.TTFBms == 0 && res.Reachable {
			res.TTFBms = res.TotalMs - 4
		}
		results = append(results, res)
		if tg.AgentID != "" {
			m.netAgentResults[tg.AgentID] = res
		}
	}

	m.netReport = netcheck.CheckReport{
		Mode:           netcheck.ProxyAuto,
		EffectiveProxy: "http://127.0.0.1:7897",
		ProxySource:    "windows_system",
		StartedAt:      now.Add(-1420 * time.Millisecond),
		FinishedAt:     now,
		ElapsedMs:      1420,
		ExitIP: netcheck.ExitIPInfo{
			DomesticIP: "114.242.18.92",
			GlobalIP:   "104.28.210.45",
			GlobalLoc:  "SG",
			GlobalColo: "SIN",
		},
		Results: results,
		Summary: netcheck.BuildSummary(results, "http://127.0.0.1:7897", "windows_system"),
	}
	m.netReportRev.Bump()
}
