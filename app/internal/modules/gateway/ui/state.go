package ui

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/gateway"
)

// --- host.GatewayRuntimePort 跨模块服务端口实现 ---

// Running 返回本地代理网关当前是否处于运行状态。
func (m *Module) Running() bool {
	if m.isDemo() {
		return m.cfg().Gateway.Enabled
	}
	return m.gw != nil && m.gw.Running()
}

// Addr 返回网关当前实际监听地址（未运行时返回配置中的生效地址）。
func (m *Module) Addr() string {
	if !m.isDemo() && m.gw != nil && m.gw.Running() {
		return m.gw.Addr()
	}
	return m.cfg().EffectiveGatewayAddr()
}

// Start 启动本地协议代理网关、更新配置并广播 GatewayStateChangedEvent。
func (m *Module) Start() error {
	if m.isDemo() {
		m.updateConfig(func(cfg *appcfg.Config) { cfg.Gateway.Enabled = true })
		m.publishGatewayState()
		return nil
	}
	if m.gw == nil {
		m.gw = gateway.NewServer()
	}
	m.ensureGatewayOAuthPoolWired()
	if err := m.gw.Start(m.cfg().Gateway); err != nil {
		return err
	}
	m.updateConfig(func(cfg *appcfg.Config) { cfg.Gateway.Enabled = true })
	m.setGatewayHealthUI(m.gw.HealthSnapshot())
	m.gwLastSyncedReqCount.Store(m.gw.RequestCount())
	m.saveConfigAsync()
	m.publishGatewayState()
	return nil
}

// Stop 优雅停止本地协议代理网关、更新配置并广播 GatewayStateChangedEvent。
func (m *Module) Stop() error {
	if m.isDemo() {
		m.updateConfig(func(cfg *appcfg.Config) { cfg.Gateway.Enabled = false })
		m.publishGatewayState()
		return nil
	}
	if m.gw == nil || !m.gw.Running() {
		m.updateConfig(func(cfg *appcfg.Config) { cfg.Gateway.Enabled = false })
		m.publishGatewayState()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := m.gw.Stop(ctx)
	cancel()
	if err != nil {
		return err
	}
	m.updateConfig(func(cfg *appcfg.Config) { cfg.Gateway.Enabled = false })
	m.saveConfigAsync()
	m.publishGatewayState()
	return nil
}

// Reload 热重载当前网关配置与健康快照并广播 GatewayStateChangedEvent。
func (m *Module) Reload() {
	if m.gw != nil && !m.isDemo() {
		m.gw.ReloadConfig(m.cfg().Gateway)
		m.setGatewayHealthUI(m.gw.HealthSnapshot())
	}
	m.publishGatewayState()
}

// RecentLogs 返回最近网关请求日志快照副本。
func (m *Module) RecentLogs() []model.GatewayLogRow {
	return append([]model.GatewayLogRow(nil), m.gatewayLogs...)
}

// Stats 返回网关聚合指标摘要（请求量、成功/失败数、Token 消耗及延迟分位数）。
func (m *Module) Stats() model.GatewayStatsSummary {
	return m.gatewayStats
}

// HourlyBuckets 返回最近 hours 小时内的预聚合流量与异常桶序列。
func (m *Module) HourlyBuckets(hours int) ([]storage.HourlyBucket, error) {
	if hours <= 0 {
		hours = 24
	}
	if m.isDemo() {
		if len(m.gwHourly) == 0 {
			m.gwHourly = buildDemoGatewayHourlySeries(hours)
		}
		return append([]storage.HourlyBucket(nil), m.gwHourly...), nil
	}
	if st := m.currentStore(); st != nil {
		return st.HourlyBuckets(hours)
	}
	return append([]storage.HourlyBucket(nil), m.gwHourly...), nil
}

func (m *Module) setGatewayHealthUI(health []gateway.UpstreamHealth) {
	m.gwHealth = health
	now := time.Now()
	hasCooldown := false
	for _, h := range health {
		if !h.OpenUntil.IsZero() && now.Before(h.OpenUntil) {
			hasCooldown = true
			break
		}
	}
	m.gwHasActiveCooldown.Store(hasCooldown)
}

func (m *Module) publishGatewayState() {
	m.gwStatsRev.Add(1)
	m.statusRev.Bump()
	m.listRev.Bump()
	uikit.BumpChrome()
	if m.host == nil || m.host.Events() == nil {
		return
	}
	uistore.Publish(m.host.Events(), host.GatewayStateChangedEvent{
		Running: m.Running(),
		Addr:    m.Addr(),
	})
}

// ToggleGateway 切换本地代理网关启停并弹出用户提示。
func (m *Module) ToggleGateway() {
	if m.isDemo() {
		next := !m.cfg().Gateway.Enabled
		m.updateConfig(func(cfg *appcfg.Config) { cfg.Gateway.Enabled = next })
		m.publishGatewayState()
		if next {
			m.toast(
				i18n.T("t_demo_mode_title"),
				i18n.Tf("t_common_gateway_started_demo", i18n.Args{"addr": m.cfg().EffectiveGatewayAddr()}),
				"success",
			)
		} else {
			m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_common_gateway_stopped_title"), "info")
		}
		return
	}
	if m.gw != nil && m.gw.Running() {
		if err := m.Stop(); err != nil {
			m.toast(i18n.T("t_common_gateway_stop_failed"), i18n.FormatError(err), "error")
			return
		}
		m.toast(i18n.T("t_common_gateway_stopped_title"), "", "info")
		return
	}
	if err := m.Start(); err != nil {
		m.toast(i18n.T("t_common_gateway_start_failed"), i18n.FormatError(err), "error")
		return
	}
	m.toast(
		i18n.T("t_common_gateway_started_title"),
		i18n.Tf("t_common_gateway_listening_desc", i18n.Args{"addr": m.Addr()}),
		"success",
	)
}

// --- 服务器挂载、专用 gateway.Store 冷启动与异步日志工作协程 ---

func (m *Module) wireGatewayServer() {
	if m.gw == nil {
		return
	}
	if m.host != nil && m.host.Hub() != nil && m.host.Hub().KV != nil {
		m.gw.SetToolCallStore(m.host.Hub().KV)
	}

	if st := m.currentStore(); !m.isDemo() && st != nil {
		if gwLogs, err := st.RecentLogs(120); err == nil && len(gwLogs) > 0 {
			m.gatewayLogs = gwLogs
		}
		if gwStats, err := st.Stats(); err == nil {
			m.gatewayStats = gwStats
		}
		m.gwByAgent, _ = st.BreakdownByAgent(8)
		m.gwByModel, _ = st.BreakdownByModel(8)
		m.gwStatsRev.Add(1)
	}

	m.startGatewayLogWorker()
	m.gw.SetLogHook(func(l gateway.RequestLog) {
		tsMs := l.Timestamp
		if tsMs <= 0 {
			tsMs = time.Now().UnixMilli()
		} else if tsMs < 1_000_000_000_000 {
			tsMs *= 1000
		}
		row := model.GatewayLogRow{
			ResponseID:       l.ResponseID,
			Timestamp:        tsMs,
			AgentID:          l.AgentID,
			RouteMode:        l.RouteMode,
			SourceProtocol:   l.SourceProtocol,
			TargetProtocol:   l.TargetProtocol,
			UpstreamName:     l.UpstreamName,
			RequestModel:     l.RequestModel,
			UpstreamModel:    l.UpstreamModel,
			StatusCode:       l.StatusCode,
			LatencyMs:        l.LatencyMs,
			InputTokens:      l.InputTokens,
			OutputTokens:     l.OutputTokens,
			CacheReadTokens:  l.CacheReadTokens,
			CacheWriteTokens: l.CacheWriteTokens,
			ReasoningTokens:  l.ReasoningTokens,
			ErrorMsg:         l.ErrorMsg,
		}
		m.enqueueGatewayLog(row)
		m.enqueueGatewayLogUI(row)
	})
	m.gw.SetAlertHook(func(alert gateway.SecurityAlert) {
		m.updateUI(func() {
			if m.host == nil {
				return
			}
			level := "warning"
			if alert.Severity == "high" {
				level = "error"
			}
			m.host.Notify(host.NotificationSpec{
				Category: "gateway",
				Title:    gatewaySecurityAlertTitle(alert.Kind),
				Body:     alert.Detail,
				Level:    level,
				OnClick: func() {
					m.host.ShowAndFocus()
					m.host.Navigate(host.ModuleGateway, RoutePayload{Tab: 2})
				},
			})
		})
	})

	m.ensureGatewayOAuthPoolWired()

	cfg := m.cfg()
	if !m.isDemo() && cfg.Gateway.Enabled && len(cfg.Gateway.Upstreams) > 0 {
		if err := m.gw.Start(cfg.Gateway); err == nil {
			m.setGatewayHealthUI(m.gw.HealthSnapshot())
			m.gwLastSyncedReqCount.Store(m.gw.RequestCount())
			m.publishGatewayState()
		}
	}
}

const (
	gwLogQueueSize               = 512
	gwLogBatchMax                = 128
	gwLogFlushWindow             = 35 * time.Millisecond
	gwLogOverflowCap             = 1024
	gwLogOverflowMemLimit        = 4096
	gwLogDefaultDrainTimeout     = 5 * time.Second
	gwLogDefaultStatsInterval    = 1500 * time.Millisecond
	gwLogDefaultRetryBaseBackoff = 200 * time.Millisecond
	gwLogMaxRetryBackoff         = 10 * time.Second
	gwLogMaxDoubleWriteRetries   = 5
	gwLogUICoalesceWindow        = 100 * time.Millisecond
)

func (m *Module) takePendingLogUILocked() []model.GatewayLogRow {
	if len(m.gwLogUIPending) == 0 {
		return nil
	}
	batch := m.gwLogUIPending
	m.gwLogUIPending = nil
	return batch
}

func (m *Module) stopCoalescedLogUITimer() {
	m.gwLogUIMu.Lock()
	if m.gwLogUITimer != nil {
		m.gwLogUITimer.Stop()
		m.gwLogUITimer = nil
	}
	m.gwLogUIFlushArm = false
	m.gwLogUIPending = nil
	m.gwLogUIMu.Unlock()
}

func (m *Module) enqueueGatewayLogUI(row model.GatewayLogRow) {
	if m.disableDesktop() {
		m.scheduleGatewayLogUIBatch([]model.GatewayLogRow{row})
		return
	}
	m.gwLogUIMu.Lock()
	m.gwLogUIPending = append(m.gwLogUIPending, row)
	if len(m.gwLogUIPending) > 200 {
		drop := len(m.gwLogUIPending) - 200
		copy(m.gwLogUIPending, m.gwLogUIPending[drop:])
		m.gwLogUIPending = m.gwLogUIPending[:200]
	}
	if m.gwLogUIFlushArm {
		m.gwLogUIMu.Unlock()
		return
	}
	now := time.Now()
	if m.gwLogUILastFlush.IsZero() || now.Sub(m.gwLogUILastFlush) >= gwLogUICoalesceWindow {
		batch := m.takePendingLogUILocked()
		m.gwLogUILastFlush = now
		m.gwLogUIMu.Unlock()
		m.scheduleGatewayLogUIBatch(batch)
		return
	}
	m.gwLogUIFlushArm = true
	delay := gwLogUICoalesceWindow - now.Sub(m.gwLogUILastFlush)
	m.gwLogUITimer = time.AfterFunc(delay, func() {
		m.gwLogUIMu.Lock()
		m.gwLogUIFlushArm = false
		m.gwLogUITimer = nil
		batch := m.takePendingLogUILocked()
		if len(batch) > 0 {
			m.gwLogUILastFlush = time.Now()
		}
		m.gwLogUIMu.Unlock()
		if len(batch) > 0 {
			m.scheduleGatewayLogUIBatch(batch)
		}
	})
	m.gwLogUIMu.Unlock()
}

func (m *Module) scheduleGatewayLogUIBatch(batch []model.GatewayLogRow) {
	if len(batch) == 0 {
		return
	}
	m.updateUI(func() {
		// batch is chronological (oldest -> newest); m.gatewayLogs is reverse-chronological (newest -> oldest).
		mergedCap := len(batch) + len(m.gatewayLogs)
		if mergedCap > 200 {
			mergedCap = 200
		}
		merged := make([]model.GatewayLogRow, 0, mergedCap)
		for i := len(batch) - 1; i >= 0 && len(merged) < 200; i-- {
			merged = append(merged, batch[i])
		}
		if rem := 200 - len(merged); rem > 0 && len(m.gatewayLogs) > 0 {
			if len(m.gatewayLogs) > rem {
				merged = append(merged, m.gatewayLogs[:rem]...)
			} else {
				merged = append(merged, m.gatewayLogs...)
			}
		}
		m.gatewayLogs = merged
		if m.gw != nil {
			// 在 UI 线程实时读取最新内存健康快照，避免排队前的陈旧快照覆盖 Reload / 重置熔断器结果。
			m.setGatewayHealthUI(m.gw.HealthSnapshot())
		}
		if m.currentStore() == nil && m.gw != nil {
			st := m.gw.Stats()
			m.gatewayStats = model.GatewayStatsSummary{
				TotalRequests:         st.TotalRequests,
				SuccessRequests:       st.SuccessRequests,
				FailedRequests:        st.FailedRequests,
				TotalInputTokens:      st.TotalInputTokens,
				TotalOutputTokens:     st.TotalOutputTokens,
				TotalCacheReadTokens:  st.TotalCacheReadTokens,
				TotalCacheWriteTokens: st.TotalCacheWriteTokens,
				TotalReasoningTokens:  st.TotalReasoningTokens,
			}
		}
		m.gwStatsRev.Add(1)
	})
}

func (m *Module) gatewayLogOverflowLimit() int {
	if m.gwLogOverflowLimit > 0 {
		return m.gwLogOverflowLimit
	}
	return gwLogOverflowMemLimit
}

func (m *Module) gatewayLogDrainTimeout() time.Duration {
	if m.gwLogDrainTimeout > 0 {
		return m.gwLogDrainTimeout
	}
	return gwLogDefaultDrainTimeout
}

func (m *Module) gatewayLogStatsInterval() time.Duration {
	if m.gwLogStatsInterval > 0 {
		return m.gwLogStatsInterval
	}
	return gwLogDefaultStatsInterval
}

func (m *Module) gatewayLogRetryBaseBackoff() time.Duration {
	if m.gwLogRetryBaseBackoff > 0 {
		return m.gwLogRetryBaseBackoff
	}
	return gwLogDefaultRetryBaseBackoff
}

func (m *Module) hasGatewayLogBacklog() bool {
	m.gwLogMu.Lock()
	hasOverflow := len(m.gwLogOverflow)-m.gwLogOverflowHead > 0
	sp := m.ensureGatewayLogSpillLocked()
	m.gwLogMu.Unlock()
	if hasOverflow {
		return true
	}
	return sp != nil && sp.HasPending()
}

func (m *Module) setActiveBatch(done chan struct{}, rows []model.GatewayLogRow) bool {
	m.gwLogMu.Lock()
	defer m.gwLogMu.Unlock()
	if m.gwLogDone != done || m.gwLogRescueDone {
		return true
	}
	if len(rows) == 0 {
		m.gwLogActiveBatch = nil
		return false
	}
	m.gwLogActiveBatch = ensureGatewayLogEventIDsCopy(rows)
	return false
}

func (m *Module) requeueFailedRowsFrontLocked(rows []model.GatewayLogRow) (requeued int, dropped int) {
	if len(rows) == 0 {
		return 0, 0
	}
	limit := m.gatewayLogOverflowLimit()
	avail := len(m.gwLogOverflow) - m.gwLogOverflowHead
	if avail < 0 {
		avail = 0
	}
	room := limit - avail
	if room < 0 {
		room = 0
	}
	keep := len(rows)
	if keep > room {
		keep = room
	}
	dropped = len(rows) - keep
	if keep > 0 {
		merged := make([]model.GatewayLogRow, 0, keep+avail)
		merged = append(merged, rows[:keep]...)
		if avail > 0 {
			merged = append(merged, m.gwLogOverflow[m.gwLogOverflowHead:]...)
		}
		m.gwLogOverflow = merged
		m.gwLogOverflowHead = 0
		m.recordOverflowPeakLocked()
	}
	return keep, dropped
}

func (m *Module) claimShutdownRescueLocked(done chan struct{}, workerLocalBatch []model.GatewayLogRow) (inFlight, active, chRem, ovRem []model.GatewayLogRow, sp gwLogSpillBackend, claimed bool) {
	if m.gwLogDone != done || m.gwLogRescueDone {
		return nil, nil, nil, nil, nil, false
	}
	m.gwLogRescueDone = true
	if !m.gwLogInFlightFromSpill && len(m.gwLogInFlight) > 0 {
		inFlight = m.gwLogInFlight
	}
	m.gwLogInFlight = nil
	m.gwLogInFlightFromSpill = false
	if len(m.gwLogActiveBatch) > 0 {
		active = m.gwLogActiveBatch
	} else if len(workerLocalBatch) > 0 {
		active = ensureGatewayLogEventIDsCopy(workerLocalBatch)
	}
	m.gwLogActiveBatch = nil
	chRem = drainChannelNonBlocking(m.gwLogCh)
	ovRem = m.takeAllOverflowLocked()
	sp = m.gwLogSpill
	if m.gwLogSpillOverride != nil {
		sp = m.gwLogSpillOverride
	}
	return inFlight, active, chRem, ovRem, sp, true
}

func (m *Module) spillRescuedRows(inFlight, active, chRem, ovRem []model.GatewayLogRow, sp gwLogSpillBackend, reason string) {
	headRem := make([]model.GatewayLogRow, 0, len(inFlight)+len(active))
	headRem = append(headRem, inFlight...)
	headRem = append(headRem, active...)

	tailRem := make([]model.GatewayLogRow, 0, len(chRem)+len(ovRem))
	tailRem = append(tailRem, chRem...)
	tailRem = append(tailRem, ovRem...)

	totalRem := len(headRem) + len(tailRem)
	if totalRem == 0 {
		return
	}
	if sp == nil {
		m.gwLogDroppedRows.Add(int64(totalRem))
		applog.L("gateway.log").Error("gateway shutdown drain could not persist remaining logs without Pebble spill store", "reason", reason, "dropped_rows", totalRem)
		return
	}
	if len(headRem) > 0 {
		var err error
		if sp.HasPending() {
			err = sp.EnqueueFront(headRem)
		} else {
			err = sp.EnqueueBatch(headRem)
		}
		if err != nil {
			m.gwLogDroppedRows.Add(int64(len(headRem)))
			applog.L("gateway.log").Error("failed to spill active gateway log batch on shutdown", "reason", reason, "rows", len(headRem), "error", err)
		} else {
			m.gwLogSpilledRows.Add(int64(len(headRem)))
		}
	}
	if len(tailRem) > 0 {
		if err := sp.EnqueueBatch(tailRem); err != nil {
			m.gwLogDroppedRows.Add(int64(len(tailRem)))
			applog.L("gateway.log").Error("failed to spill remaining memory gateway logs on shutdown", "reason", reason, "rows", len(tailRem), "error", err)
		} else {
			m.gwLogSpilledRows.Add(int64(len(tailRem)))
		}
	}
}

func (m *Module) ensureGatewayLogSpillLocked() gwLogSpillBackend {
	if m.gwLogSpillOverride != nil {
		return m.gwLogSpillOverride
	}
	if m.gwLogSpill != nil {
		return m.gwLogSpill
	}
	if m.host != nil && m.host.Hub() != nil && m.host.Hub().KV != nil {
		m.gwLogSpill = newPebbleLogSpillQueue(m.host.Hub().KV)
	}
	return m.gwLogSpill
}

func (m *Module) currentGatewayLogSpill() gwLogSpillBackend {
	m.gwLogMu.Lock()
	spill := m.ensureGatewayLogSpillLocked()
	m.gwLogMu.Unlock()
	return spill
}

func (m *Module) resetGatewayLogSpill() {
	m.gwLogMu.Lock()
	m.gwLogSpill = nil
	m.gwLogMu.Unlock()
}

func (m *Module) recordOverflowPeakLocked() {
	cur := int64(len(m.gwLogOverflow) - m.gwLogOverflowHead)
	if cur <= 0 {
		return
	}
	for {
		prev := m.gwLogOverflowPeak.Load()
		if cur <= prev {
			return
		}
		if m.gwLogOverflowPeak.CompareAndSwap(prev, cur) {
			return
		}
	}
}

func (m *Module) gatewayLogWriter(st *gateway.Store) func([]model.GatewayLogRow) error {
	if m.gwLogWriteBatchFn != nil {
		return m.gwLogWriteBatchFn
	}
	if st == nil || st.Hub() == nil || st.Hub().Analytics == nil {
		return func([]model.GatewayLogRow) error { return errors.New("gateway analytics unavailable") }
	}
	return st.AppendLogsBatch
}

func (m *Module) gatewayLogDrainDeadline() time.Time {
	m.gwLogMu.Lock()
	d := m.gwLogDrainDeadline
	m.gwLogMu.Unlock()
	return d
}

func drainChannelNonBlocking(ch <-chan model.GatewayLogRow) []model.GatewayLogRow {
	if ch == nil {
		return nil
	}
	var out []model.GatewayLogRow
	for {
		select {
		case row, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, row)
		default:
			return out
		}
	}
}

func (m *Module) compactOverflowLocked() {
	if m.gwLogOverflowHead >= len(m.gwLogOverflow) {
		if cap(m.gwLogOverflow) > gwLogOverflowCap {
			m.gwLogOverflow = nil
		} else {
			m.gwLogOverflow = m.gwLogOverflow[:0]
		}
		m.gwLogOverflowHead = 0
		return
	}
	rem := copy(m.gwLogOverflow, m.gwLogOverflow[m.gwLogOverflowHead:])
	clear(m.gwLogOverflow[rem:])
	m.gwLogOverflow = m.gwLogOverflow[:rem]
	m.gwLogOverflowHead = 0
	if cap(m.gwLogOverflow) > gwLogOverflowCap && rem <= gwLogOverflowCap/2 {
		shrunk := make([]model.GatewayLogRow, rem)
		copy(shrunk, m.gwLogOverflow)
		m.gwLogOverflow = shrunk
	}
}

func (m *Module) takeAllOverflowLocked() []model.GatewayLogRow {
	avail := len(m.gwLogOverflow) - m.gwLogOverflowHead
	if avail <= 0 {
		m.gwLogOverflow = nil
		m.gwLogOverflowHead = 0
		m.gwLogDrainingOverflow = false
		return nil
	}
	out := make([]model.GatewayLogRow, avail)
	copy(out, m.gwLogOverflow[m.gwLogOverflowHead:])
	clear(m.gwLogOverflow[m.gwLogOverflowHead:])
	if cap(m.gwLogOverflow) > gwLogOverflowCap {
		m.gwLogOverflow = nil
	} else {
		m.gwLogOverflow = m.gwLogOverflow[:0]
	}
	m.gwLogOverflowHead = 0
	m.gwLogDrainingOverflow = false
	return out
}

func (m *Module) startGatewayLogWorker() {
	store := m.currentStore()
	m.gwLogMu.Lock()
	if m.gwLogCh != nil && !m.gwLogClosed {
		m.gwLogMu.Unlock()
		return
	}
	chCap := gwLogQueueSize
	if limit := m.gatewayLogOverflowLimit(); limit > 0 && limit < chCap {
		chCap = limit
	}
	ch := make(chan model.GatewayLogRow, chCap)
	wake := make(chan struct{}, 1)
	done := make(chan struct{})
	m.gwLogCh = ch
	m.gwLogWake = wake
	m.gwLogDone = done
	m.gwLogOverflowWG = new(sync.WaitGroup)
	m.gwLogClosed = false
	m.gwLogClosing.Store(false)
	m.gwLogDrainDeadline = time.Time{}
	m.gwLogActiveBatch = nil
	m.gwLogInFlight = nil
	m.gwLogInFlightFromSpill = false
	m.gwLogRescueDone = false
	m.gwLogOverflow = nil
	m.gwLogOverflowHead = 0
	m.gwLogDrainingOverflow = false
	spill := m.ensureGatewayLogSpillLocked()
	write := m.gatewayLogWriter(store)
	hasInitialSpill := spill != nil && spill.HasPending()
	statsMinInterval := m.gatewayLogStatsInterval()
	retryBase := m.gatewayLogRetryBaseBackoff()
	m.gwLogMu.Unlock()

	go func() {
		defer close(done)
		var (
			lastStatsAt     time.Time
			statsDirty      bool
			batch           = make([]model.GatewayLogRow, 0, gwLogBatchMax)
			spillRetryCount int
			doubleFailCount int
			nextRetryAt     time.Time
		)

		flushTimer := time.NewTimer(gwLogFlushWindow)
		if !flushTimer.Stop() {
			select {
			case <-flushTimer.C:
			default:
			}
		}
		defer flushTimer.Stop()
		timerActive := false

		armFlushTimer := func() {
			if timerActive {
				return
			}
			flushTimer.Reset(gwLogFlushWindow)
			timerActive = true
		}
		stopFlushTimer := func() {
			if !timerActive {
				return
			}
			if !flushTimer.Stop() {
				select {
				case <-flushTimer.C:
				default:
				}
			}
			timerActive = false
		}

		// 按需单次统计/重试定时器：默认完全停止，仅在 statsDirty 被节流或存在待重试积压时按精确到期时间设防，空闲 0 Hz 唤醒。
		statsTimer := time.NewTimer(statsMinInterval)
		if !statsTimer.Stop() {
			select {
			case <-statsTimer.C:
			default:
			}
		}
		defer statsTimer.Stop()
		statsTimerActive := false
		var statsTimerDue time.Time

		stopStatsTimer := func() {
			if !statsTimerActive {
				return
			}
			if !statsTimer.Stop() {
				select {
				case <-statsTimer.C:
				default:
				}
			}
			statsTimerActive = false
			statsTimerDue = time.Time{}
		}

		armStatsTimerAt := func(due time.Time) {
			if statsTimerActive && !due.Before(statsTimerDue) {
				return
			}
			stopStatsTimer()
			delay := time.Until(due)
			if delay < time.Millisecond {
				delay = time.Millisecond
			}
			statsTimer.Reset(delay)
			statsTimerActive = true
			statsTimerDue = due
		}

		syncStatsTimer := func() {
			if m.gwLogClosing.Load() {
				stopStatsTimer()
				return
			}
			now := time.Now()
			var nextWake time.Time
			if statsDirty {
				if lastStatsAt.IsZero() {
					nextWake = now
				} else {
					due := lastStatsAt.Add(statsMinInterval)
					if !due.After(now) {
						due = now
					}
					nextWake = due
				}
			}
			if m.hasGatewayLogBacklog() {
				retryDue := nextRetryAt
				if retryDue.IsZero() {
					retryDue = now.Add(retryBase)
				}
				if nextWake.IsZero() || retryDue.Before(nextWake) {
					nextWake = retryDue
				}
			}
			if nextWake.IsZero() {
				stopStatsTimer()
				return
			}
			armStatsTimerAt(nextWake)
		}

		resetRetryBackoff := func() {
			spillRetryCount = 0
			doubleFailCount = 0
			nextRetryAt = time.Time{}
		}

		scheduleSpillRetryBackoff := func() {
			spillRetryCount++
			shift := min(spillRetryCount-1, 5)
			delay := retryBase << shift
			if delay > gwLogMaxRetryBackoff {
				delay = gwLogMaxRetryBackoff
			}
			nextRetryAt = time.Now().Add(delay)
		}

		// writeBatchTracked 在调用底层批量写盘前固化全部 EventID 并在锁内登记 gwLogInFlight，
		// 确保退出宽限期超时时可无损抢救在途批次，且工作协程在被抢救后不再触碰存储或重复记账。
		writeBatchTracked := func(rows []model.GatewayLogRow, fromSpill bool) (error, bool) {
			if len(rows) == 0 {
				return nil, false
			}
			snap := ensureGatewayLogEventIDsCopy(rows)
			m.gwLogMu.Lock()
			if m.gwLogDone != done || m.gwLogRescueDone {
				m.gwLogMu.Unlock()
				return nil, true
			}
			m.gwLogInFlightSeq++
			seq := m.gwLogInFlightSeq
			m.gwLogInFlight = snap
			m.gwLogInFlightFromSpill = fromSpill
			if !fromSpill {
				m.gwLogActiveBatch = nil
			}
			m.gwLogMu.Unlock()

			err := write(snap)

			m.gwLogMu.Lock()
			if m.gwLogDone == done && m.gwLogInFlightSeq == seq {
				m.gwLogInFlight = nil
				m.gwLogInFlightFromSpill = false
			}
			rescued := m.gwLogDone != done || m.gwLogRescueDone
			if err != nil && !rescued && !fromSpill {
				// 写失败瞬间立刻回挂到 gwLogActiveBatch，消除释放锁到后续溢写/重排之间的抢救空窗。
				m.gwLogActiveBatch = snap
			}
			m.gwLogMu.Unlock()
			return err, rescued
		}

		// handleRuntimeWriteFailure 在运行期 DuckDB 写盘失败时尝试溢写 Pebble KV；
		// 若双写失败（Pebble 亦失败或不可用），绝不静默丢弃：在硬上限内插回内存溢出队首做有限次退避重试，
		// 超限部分及耗尽重试批次立即诚实累加 gwLogDroppedRows 并输出错误日志。
		handleRuntimeWriteFailure := func(rows []model.GatewayLogRow) bool {
			snap := ensureGatewayLogEventIDsCopy(rows)
			m.gwLogMu.Lock()
			if m.gwLogDone != done || m.gwLogRescueDone {
				m.gwLogMu.Unlock()
				return true
			}
			sp := spill
			m.gwLogMu.Unlock()

			if sp != nil {
				var serr error
				if sp.HasPending() {
					serr = sp.EnqueueFront(snap)
				} else {
					serr = sp.EnqueueBatch(snap)
				}
				if serr == nil {
					m.gwLogMu.Lock()
					if m.gwLogDone != done || m.gwLogRescueDone {
						m.gwLogMu.Unlock()
						return true
					}
					m.gwLogActiveBatch = nil
					m.gwLogMu.Unlock()
					m.gwLogSpilledRows.Add(int64(len(snap)))
					doubleFailCount = 0
					scheduleSpillRetryBackoff()
					return false
				}
				applog.L("gateway.log").Error("failed to spill gateway log batch to Pebble KV after DuckDB write error", "rows", len(snap), "error", serr)
			}

			doubleFailCount++
			if doubleFailCount < gwLogMaxDoubleWriteRetries {
				m.gwLogMu.Lock()
				if m.gwLogDone != done || m.gwLogRescueDone {
					m.gwLogMu.Unlock()
					return true
				}
				m.gwLogActiveBatch = nil
				requeued, dropped := m.requeueFailedRowsFrontLocked(snap)
				m.gwLogMu.Unlock()
				if dropped > 0 {
					m.gwLogDroppedRows.Add(int64(dropped))
					applog.L("gateway.log").Error("gateway log overflow limit exceeded after double write failure", "dropped", dropped, "requeued", requeued, "attempt", doubleFailCount)
				}
				shift := min(doubleFailCount-1, 5)
				delay := retryBase << shift
				if delay > gwLogMaxRetryBackoff {
					delay = gwLogMaxRetryBackoff
				}
				nextRetryAt = time.Now().Add(delay)
				return false
			}

			m.gwLogMu.Lock()
			if m.gwLogDone != done || m.gwLogRescueDone {
				m.gwLogMu.Unlock()
				return true
			}
			m.gwLogActiveBatch = nil
			m.gwLogMu.Unlock()
			m.gwLogDroppedRows.Add(int64(len(snap)))
			applog.L("gateway.log").Error("dropping gateway log batch after exhausting double-write retries", "dropped", len(snap), "attempts", doubleFailCount)
			doubleFailCount = gwLogMaxDoubleWriteRetries - 1
			nextRetryAt = time.Now().Add(retryBase)
			return false
		}

		drainOverflow := func() []model.GatewayLogRow {
			m.gwLogMu.Lock()
			if m.gwLogDone != done || m.gwLogRescueDone || m.gwLogClosing.Load() {
				m.gwLogMu.Unlock()
				return nil
			}
			// 入队与切换消费队列共用锁，主通道中较早的记录必须先处理。
			if len(ch) > 0 {
				m.gwLogMu.Unlock()
				return nil
			}
			avail := len(m.gwLogOverflow) - m.gwLogOverflowHead
			if avail <= 0 {
				m.gwLogDrainingOverflow = false
				m.gwLogMu.Unlock()
				return nil
			}
			m.gwLogDrainingOverflow = true
			n := avail
			if n > gwLogBatchMax {
				n = gwLogBatchMax
			}
			start := m.gwLogOverflowHead
			out := make([]model.GatewayLogRow, n)
			copy(out, m.gwLogOverflow[start:start+n])
			clear(m.gwLogOverflow[start : start+n])
			m.gwLogOverflowHead = start + n
			if m.gwLogOverflowHead >= len(m.gwLogOverflow) {
				if cap(m.gwLogOverflow) > gwLogOverflowCap {
					m.gwLogOverflow = nil
				} else {
					m.gwLogOverflow = m.gwLogOverflow[:0]
				}
				m.gwLogOverflowHead = 0
			} else if m.gwLogOverflowHead >= gwLogOverflowCap && m.gwLogOverflowHead*2 >= len(m.gwLogOverflow) {
				m.compactOverflowLocked()
			}
			// 出队同时在锁内挂入 gwLogActiveBatch，确保超时抢救零空窗。
			for i := range out {
				if out[i].EventID == "" {
					out[i].EventID = nextGatewayLogEventID()
				}
			}
			m.gwLogActiveBatch = out
			m.gwLogMu.Unlock()
			return out
		}

		takeShutdownBatch := func() ([]model.GatewayLogRow, bool) {
			m.gwLogMu.Lock()
			defer m.gwLogMu.Unlock()
			if m.gwLogDone != done || m.gwLogRescueDone {
				return nil, true
			}
			var out []model.GatewayLogRow
			for len(out) < gwLogBatchMax {
				select {
				case next, open := <-ch:
					if !open {
						goto chDrainDone
					}
					out = append(out, next)
				default:
					goto chDrainDone
				}
			}
		chDrainDone:
			if len(out) == 0 {
				avail := len(m.gwLogOverflow) - m.gwLogOverflowHead
				if avail > 0 {
					n := avail
					if n > gwLogBatchMax {
						n = gwLogBatchMax
					}
					start := m.gwLogOverflowHead
					out = make([]model.GatewayLogRow, n)
					copy(out, m.gwLogOverflow[start:start+n])
					clear(m.gwLogOverflow[start : start+n])
					m.gwLogOverflowHead = start + n
					if m.gwLogOverflowHead >= len(m.gwLogOverflow) {
						m.compactOverflowLocked()
					}
				}
			}
			if len(out) > 0 {
				for i := range out {
					if out[i].EventID == "" {
						out[i].EventID = nextGatewayLogEventID()
					}
				}
				m.gwLogActiveBatch = out
			}
			return out, false
		}

		flushStats := func(force bool) {
			if !statsDirty {
				return
			}
			if !force && !lastStatsAt.IsZero() && time.Since(lastStatsAt) < statsMinInterval {
				return
			}
			st := store
			if st == nil {
				// 无持久化存储时直接清脏标记，避免空转触发统计定时器。
				statsDirty = false
				return
			}
			seq := m.gwStatusSeq.Load()
			gs, gerr := st.StatsCached(statsMinInterval)
			byAgent, _ := st.BreakdownByAgent(8)
			byModel, _ := st.BreakdownByModel(8)
			lastStatsAt = time.Now()
			statsDirty = false
			if gerr == nil && m.gwStatusSeq.Load() == seq {
				m.updateUI(func() {
					if m.gwStatusSeq.Load() != seq || m.currentStore() != store {
						return
					}
					m.gatewayStats = gs
					m.gwByAgent = byAgent
					m.gwByModel = byModel
					if m.gw != nil {
						m.gwLastSyncedReqCount.Store(m.gw.RequestCount())
					}
					m.gwStatsRev.Add(1)
				})
			}
		}

		// drainSpill 优先按 FIFO 排空已溢写到 Pebble KV 的持久化日志批次；
		// 仅在 DuckDB 写入成功后才删除对应 KV 键，配合 EventID 幂等去重确保零丢失零重复。
		drainSpill := func(deadline time.Time) (stop bool, rescued bool) {
			sp := spill
			if sp == nil {
				return false, false
			}
			for sp.HasPending() {
				if deadline.IsZero() && m.gwLogClosing.Load() {
					return true, false
				}
				if !deadline.IsZero() && !time.Now().Before(deadline) {
					return true, false
				}
				seq, rows, ok, err := sp.PeekOldest()
				if err != nil {
					applog.L("gateway.log").Warn("failed to peek spilled gateway log batch", "error", err)
					scheduleSpillRetryBackoff()
					return false, false
				}
				if !ok {
					return false, false
				}
				werr, wasRescued := writeBatchTracked(rows, true)
				if wasRescued {
					return true, true
				}
				if werr != nil {
					applog.L("gateway.log").Warn("failed to flush spilled gateway log batch, retaining in Pebble KV", "seq", seq, "rows", len(rows), "error", werr)
					scheduleSpillRetryBackoff()
					return false, false
				}
				m.gwLogMu.Lock()
				if m.gwLogDone != done || m.gwLogRescueDone {
					m.gwLogMu.Unlock()
					return true, true
				}
				m.gwLogMu.Unlock()
				aerr := sp.AckOldest(seq)
				if aerr != nil {
					applog.L("gateway.log").Warn("failed to acknowledge spilled gateway log batch", "seq", seq, "error", aerr)
					scheduleSpillRetryBackoff()
					return false, false
				}
				resetRetryBackoff()
				m.gwLogRecoveredRows.Add(int64(len(rows)))
				statsDirty = true
			}
			return false, false
		}

		// spillRemainingOnShutdownTimeout 在退出宽限期届满或退出写盘失败时将内存中所有未写完批次转存 Pebble KV，
		// 转存失败或无 Pebble 时诚实累加 gwLogDroppedRows 并记录错误日志。
		spillRemainingOnShutdownTimeout := func(pendingBatch []model.GatewayLogRow, reason string) {
			m.gwLogMu.Lock()
			inFlight, active, chRem, ovRem, sp, claimed := m.claimShutdownRescueLocked(done, pendingBatch)
			m.gwLogMu.Unlock()
			if claimed {
				m.spillRescuedRows(inFlight, active, chRem, ovRem, sp, reason)
			}
		}

		writeActiveBatch := func(deadline time.Time) (ok bool, timedOut bool, rescued bool) {
			if len(batch) == 0 {
				return true, false, false
			}
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				return false, true, false
			}
			stopFlushTimer()
			err, wasRescued := writeBatchTracked(batch, false)
			if wasRescued {
				clear(batch)
				batch = batch[:0]
				return false, false, true
			}
			if err != nil {
				applog.L("gateway.log").Warn("failed to persist gateway log batch", "rows", len(batch), "error", err)
				if !deadline.IsZero() {
					// 退出阶段保留 batch 交由 spillRemainingOnShutdownTimeout 统一转存或计入丢弃。
					return false, false, false
				}
				wasRescued = handleRuntimeWriteFailure(batch)
				clear(batch)
				batch = batch[:0]
				return false, false, wasRescued
			}
			resetRetryBackoff()
			statsDirty = true
			clear(batch)
			batch = batch[:0]
			return true, false, false
		}

		drainAllOverflow := func() bool {
			for {
				if m.gwLogClosing.Load() {
					return false
				}
				if spill != nil && spill.HasPending() {
					stopSpill, rescued := drainSpill(time.Time{})
					if rescued {
						return true
					}
					if stopSpill || spill.HasPending() {
						return false
					}
				}
				if m.gwLogClosing.Load() {
					return false
				}
				extra := drainOverflow()
				if len(extra) == 0 {
					return false
				}
				err, rescued := writeBatchTracked(extra, false)
				if rescued {
					return true
				}
				if err != nil {
					applog.L("gateway.log").Warn("failed to persist overflow gateway log batch", "rows", len(extra), "error", err)
					return handleRuntimeWriteFailure(extra)
				}
				resetRetryBackoff()
				statsDirty = true
			}
		}

		flushBatch := func(drainOverflowNow bool) bool {
			if m.gwLogClosing.Load() {
				return false
			}
			_, _, rescued := writeActiveBatch(time.Time{})
			if rescued {
				return true
			}
			if m.gwLogClosing.Load() {
				return false
			}
			if !nextRetryAt.IsZero() && time.Now().Before(nextRetryAt) {
				flushStats(false)
				return false
			}
			stopSpill, rescued := drainSpill(time.Time{})
			if rescued {
				return true
			}
			if stopSpill {
				return false
			}
			if spill != nil && spill.HasPending() {
				flushStats(false)
				return false
			}
			if drainOverflowNow || len(ch) == 0 {
				if drainAllOverflow() {
					return true
				}
			}
			if !m.gwLogClosing.Load() {
				flushStats(false)
			}
			return false
		}

		shutdownDrain := func() {
			stopFlushTimer()
			stopStatsTimer()
			deadline := m.gatewayLogDrainDeadline()
			if len(batch) > 0 {
				if m.setActiveBatch(done, batch) {
					clear(batch)
					batch = batch[:0]
					return
				}
			}
			for {
				if len(batch) > 0 {
					ok, timedOut, rescued := writeActiveBatch(deadline)
					if rescued {
						clear(batch)
						batch = batch[:0]
						return
					}
					if timedOut || !ok {
						reason := "shutdown_write_failed"
						if timedOut {
							reason = "shutdown_deadline_exceeded"
						}
						spillRemainingOnShutdownTimeout(batch, reason)
						clear(batch)
						batch = batch[:0]
						return
					}
				}
				stopSpill, rescued := drainSpill(deadline)
				if rescued {
					return
				}
				if stopSpill {
					spillRemainingOnShutdownTimeout(nil, "shutdown_spill_drain_timeout")
					return
				}
				if spill != nil && spill.HasPending() {
					// 写盘失败无法在本次退出继续排空，保留 Pebble 队列并将内存残余全部转存。
					spillRemainingOnShutdownTimeout(nil, "shutdown_spill_write_failed")
					return
				}
				nextBatch, rescued := takeShutdownBatch()
				if rescued {
					return
				}
				if len(nextBatch) > 0 {
					batch = append(batch[:0], nextBatch...)
					continue
				}
				if deadline.IsZero() || time.Now().Before(deadline) {
					flushStats(true)
				}
				return
			}
		}

		// 启动后立即续排上次重启遗留的 Pebble 溢写队列（即使尚无新流量到达）。
		if hasInitialSpill {
			_, rescued := drainSpill(time.Time{})
			if rescued {
				return
			}
			flushStats(true)
		}
		syncStatsTimer()

		for {
			if m.gwLogClosing.Load() {
				shutdownDrain()
				return
			}
			select {
			case row, ok := <-ch:
				m.gwLogWorkerWakeups.Add(1)
				if !ok {
					shutdownDrain()
					return
				}
				batch = append(batch, row)
				for len(batch) < gwLogBatchMax {
					select {
					case next, open := <-ch:
						if !open {
							shutdownDrain()
							return
						}
						batch = append(batch, next)
					default:
						goto batchReady
					}
				}
			batchReady:
				if m.setActiveBatch(done, batch) {
					clear(batch)
					batch = batch[:0]
					return
				}
				if len(batch) >= gwLogBatchMax {
					if flushBatch(false) {
						return
					}
				} else {
					armFlushTimer()
				}
				syncStatsTimer()
			case <-wake:
				m.gwLogWorkerWakeups.Add(1)
				if m.gwLogClosing.Load() {
					shutdownDrain()
					return
				}
				if !nextRetryAt.IsZero() && time.Now().Before(nextRetryAt) {
					syncStatsTimer()
					continue
				}
				if spill != nil && spill.HasPending() && spill.PendingBatches() < gwLogBatchMax && len(batch) == 0 {
					armFlushTimer()
					continue
				}
				// 优先排空旧局部批与 Pebble 溢写队列，再按 FIFO 排空主通道与内存溢出缓冲。
				if len(batch) > 0 {
					_, _, rescued := writeActiveBatch(time.Time{})
					if rescued {
						return
					}
				}
				if !nextRetryAt.IsZero() && time.Now().Before(nextRetryAt) {
					flushStats(false)
					syncStatsTimer()
					continue
				}
				_, rescued := drainSpill(time.Time{})
				if rescued {
					return
				}
				if spill != nil && spill.HasPending() {
					flushStats(false)
					syncStatsTimer()
					continue
				}
				for {
					select {
					case next, open := <-ch:
						if !open {
							shutdownDrain()
							return
						}
						batch = append(batch, next)
						if len(batch) >= gwLogBatchMax {
							if m.setActiveBatch(done, batch) {
								clear(batch)
								batch = batch[:0]
								return
							}
							if flushBatch(false) {
								return
							}
						}
					default:
						goto wakeDrainDone
					}
				}
			wakeDrainDone:
				if len(batch) > 0 {
					if m.setActiveBatch(done, batch) {
						clear(batch)
						batch = batch[:0]
						return
					}
				}
				if flushBatch(true) {
					return
				}
				syncStatsTimer()
			case <-flushTimer.C:
				timerActive = false
				m.gwLogWorkerWakeups.Add(1)
				if m.gwLogClosing.Load() {
					shutdownDrain()
					return
				}
				if flushBatch(false) {
					return
				}
				syncStatsTimer()
			case <-statsTimer.C:
				statsTimerActive = false
				statsTimerDue = time.Time{}
				m.gwLogWorkerWakeups.Add(1)
				m.gwLogStatsTimerFires.Add(1)
				if m.gwLogClosing.Load() {
					shutdownDrain()
					return
				}
				if len(batch) > 0 {
					if flushBatch(false) {
						return
					}
				} else if nextRetryAt.IsZero() || !time.Now().Add(5*time.Millisecond).Before(nextRetryAt) {
					_, rescued := drainSpill(time.Time{})
					if rescued {
						return
					}
					if (spill == nil || !spill.HasPending()) && len(ch) == 0 {
						if drainAllOverflow() {
							return
						}
					}
				}
				if statsDirty && (lastStatsAt.IsZero() || time.Since(lastStatsAt)+5*time.Millisecond >= statsMinInterval) {
					flushStats(true)
				}
				syncStatsTimer()
			}
		}
	}()
}

// Persist before handing off to DuckDB. Keep the bounded memory path for
// installations without a journal and for transient journal failures.
func (m *Module) enqueueGatewayLog(row model.GatewayLogRow) {
	ensureGatewayLogEventID(&row)

	m.gwLogMu.Lock()
	if m.gwLogClosed {
		m.gwLogMu.Unlock()
		m.gwLogDroppedRows.Add(1)
		return
	}
	if m.gwLogOverflowWG == nil {
		m.gwLogOverflowWG = new(sync.WaitGroup)
	}
	writers := m.gwLogOverflowWG
	if journal, ok := m.gwLogSpill.(*pebbleLogSpillQueue); ok && m.gwLogCh != nil {
		wake, done := m.gwLogWake, m.gwLogDone
		writers.Add(1)
		m.gwLogMu.Unlock()
		defer writers.Done()
		if err := journal.EnqueueBatch([]model.GatewayLogRow{row}); err == nil {
			m.gwLogSpilledRows.Add(1)
			select {
			case wake <- struct{}{}:
			default:
			}
			return
		} else {
			applog.L("gateway.log").Error("gateway journal unavailable, using bounded fallback", "error", err)
		}
		m.gwLogMu.Lock()
		if m.gwLogClosed || m.gwLogDone != done {
			m.gwLogMu.Unlock()
			m.gwLogDroppedRows.Add(1)
			return
		}
	}
	if m.gwLogCh != nil {
		if !m.gwLogDrainingOverflow && m.gwLogOverflowHead >= len(m.gwLogOverflow) {
			select {
			case m.gwLogCh <- row:
				m.gwLogMu.Unlock()
				return
			default:
			}
		}

		limit := m.gatewayLogOverflowLimit()
		avail := len(m.gwLogOverflow) - m.gwLogOverflowHead
		var fallbackSyncBatch []model.GatewayLogRow
		if avail >= limit {
			// 为保持全局严格 FIFO（Pebble <= ch <= overflow），先将主通道内更旧的条目按序取出与溢出头部一并溢写。
			chRows := drainChannelNonBlocking(m.gwLogCh)
			cut := limit / 2
			if cut < 1 {
				cut = 1
			}
			if cut > avail {
				cut = avail
			}
			toSpill := make([]model.GatewayLogRow, 0, len(chRows)+cut)
			toSpill = append(toSpill, chRows...)
			start := m.gwLogOverflowHead
			toSpill = append(toSpill, m.gwLogOverflow[start:start+cut]...)
			clear(m.gwLogOverflow[start : start+cut])
			m.gwLogOverflowHead = start + cut
			m.compactOverflowLocked()

			fallbackSyncBatch = toSpill
		}

		m.gwLogOverflow = append(m.gwLogOverflow, row)
		m.recordOverflowPeakLocked()
		wake := m.gwLogWake
		var write func([]model.GatewayLogRow) error
		if len(fallbackSyncBatch) > 0 {
			writers.Add(1)
			write = m.gatewayLogWriter(m.currentStore())
		}
		m.gwLogMu.Unlock()

		if len(fallbackSyncBatch) > 0 {
			defer writers.Done()
			if err := write(fallbackSyncBatch); err != nil {
				m.gwLogDroppedRows.Add(int64(len(fallbackSyncBatch)))
				applog.L("gateway.log").Error("fallback sync write failed after memory overflow cap", "rows", len(fallbackSyncBatch), "error", err)
			}
		}
		if wake != nil {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		return
	}
	st := m.currentStore()
	if st != nil {
		writers.Add(1)
		m.gwLogMu.Unlock()
		defer writers.Done()
		if err := st.AppendLog(row); err != nil {
			m.gwLogDroppedRows.Add(1)
			applog.L("gateway.log").Error("direct gateway log append failed", "error", err)
		}
		return
	}
	m.gwLogMu.Unlock()
}

// At the deadline, leave unacknowledged journal entries for replay. Never
// start a blocking disk write after the shutdown budget has expired.
func (m *Module) stopAndDrainGatewayLogWorker() {
	m.drainGatewayLogsUntil(time.Now().Add(m.gatewayLogDrainTimeout()))
}

func (m *Module) drainGatewayLogsUntil(deadline time.Time) {
	m.gwLogMu.Lock()
	ch := m.gwLogCh
	done := m.gwLogDone
	writers := m.gwLogOverflowWG
	alreadyClosed := m.gwLogClosed
	m.gwLogClosed = true
	m.gwLogClosing.Store(true)
	if m.gwLogDrainDeadline.IsZero() {
		m.gwLogDrainDeadline = deadline
	} else {
		deadline = m.gwLogDrainDeadline
	}
	if ch != nil && !alreadyClosed {
		close(ch)
	}
	m.gwLogMu.Unlock()

	remaining := time.Until(deadline)
	if remaining < 0 {
		remaining = 0
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()

	timedOut := false
	if done != nil {
		select {
		case <-done:
		case <-timer.C:
			timedOut = true
			m.gwLogMu.Lock()
			inFlight, active, chRem, ovRem, _, claimed := m.claimShutdownRescueLocked(done, nil)
			m.gwLogMu.Unlock()
			if claimed {
				if lost := len(inFlight) + len(active) + len(chRem) + len(ovRem); lost > 0 {
					m.gwLogDroppedRows.Add(int64(lost))
					applog.L("gateway.log").Error("shutdown deadline reached with unjournaled logs", "rows", lost)
				}
			}
		}
	}

	if !timedOut && writers != nil {
		wgDone := make(chan struct{})
		go func() {
			writers.Wait()
			close(wgDone)
		}()
		select {
		case <-wgDone:
		case <-timer.C:
		}
	}
}

// syncGatewayStatusSnapshot 同步网关健康状态与持久化统计（有 gateway.Store 时绝不用进程计数覆盖历史总量）。
// 内存健康快照在 UI 线程直接实时同步；桌面模式下仅将 DuckDB 聚合查询卸载到后台协程执行，
// 避免阻塞主线程且确保陈旧后台回调绝不覆盖 Reload / 手动重置熔断器更新后的健康状态。
func (m *Module) syncGatewayStatusSnapshot() {
	if m.gw == nil {
		return
	}
	m.setGatewayHealthUI(m.gw.HealthSnapshot())
	m.gwLastSyncedReqCount.Store(m.gw.RequestCount())

	m.storeMu.RLock()
	st := m.store
	paused := m.storePaused
	if paused || st == nil {
		m.storeMu.RUnlock()
		if st == nil {
			procStats := m.gw.Stats()
			m.gatewayStats = model.GatewayStatsSummary{
				TotalRequests:         procStats.TotalRequests,
				SuccessRequests:       procStats.SuccessRequests,
				FailedRequests:        procStats.FailedRequests,
				TotalInputTokens:      procStats.TotalInputTokens,
				TotalOutputTokens:     procStats.TotalOutputTokens,
				TotalCacheReadTokens:  procStats.TotalCacheReadTokens,
				TotalCacheWriteTokens: procStats.TotalCacheWriteTokens,
				TotalReasoningTokens:  procStats.TotalReasoningTokens,
			}
			m.gwStatsRev.Add(1)
		}
		return
	}
	if !m.gwStatusSyncing.CompareAndSwap(false, true) {
		m.storeMu.RUnlock()
		return
	}
	seq := m.gwStatusSeq.Add(1)
	if m.disableDesktop() {
		m.storeMu.RUnlock()
		defer m.gwStatusSyncing.Store(false)
		gs, gerr := st.StatsCached(3 * time.Second)
		byAgent, _ := st.BreakdownByAgent(8)
		byModel, _ := st.BreakdownByModel(8)
		if gerr == nil && m.gwStatusSeq.Load() == seq {
			m.gatewayStats = gs
			m.gwByAgent = byAgent
			m.gwByModel = byModel
			m.gwStatsRev.Add(1)
		}
		return
	}
	// 在持有 storeMu.RLock 期间登记 WaitGroup，确保 BeforeStorageRestore / Shutdown 在 setStore(nil) 后安全 Wait()。
	m.gwStatusWG.Add(1)
	m.storeMu.RUnlock()
	go func() {
		defer m.gwStatusWG.Done()
		defer m.gwStatusSyncing.Store(false)
		gs, gerr := st.StatsCached(3 * time.Second)
		byAgent, _ := st.BreakdownByAgent(8)
		byModel, _ := st.BreakdownByModel(8)
		if m.gwStatusSeq.Load() != seq {
			return
		}
		m.updateUI(func() {
			if m.gwStatusSeq.Load() != seq {
				return
			}
			if gerr == nil {
				m.gatewayStats = gs
				m.gwByAgent = byAgent
				m.gwByModel = byModel
				m.gwStatsRev.Add(1)
			}
		})
	}()
}

// --- 24h 小时级趋势缓存与 Parquet 归档 ---

func (m *Module) ensureGatewayHourlyLoaded(force bool) {
	if m.isDemo() {
		if force || len(m.gwHourly) == 0 {
			m.gwHourly = buildDemoGatewayHourlySeries(24)
			m.gwHourlyLoadedAt = time.Now()
		}
		return
	}
	if !force && !m.gwHourlyLoadedAt.IsZero() && time.Since(m.gwHourlyLoadedAt) < 15*time.Second {
		return
	}
	m.storeMu.RLock()
	st := m.store
	if m.storePaused || st == nil {
		m.storeMu.RUnlock()
		return
	}
	if !m.gwHourlyLoading.CompareAndSwap(false, true) {
		m.storeMu.RUnlock()
		return
	}
	seq := m.gwHourlySeq.Add(1)
	if m.disableDesktop() {
		m.storeMu.RUnlock()
		defer m.gwHourlyLoading.Store(false)
		series, err := st.HourlyBuckets(24)
		if m.gwHourlySeq.Load() == seq {
			m.gwHourlyLoadedAt = time.Now()
			if err == nil {
				m.gwHourly = series
			}
		}
		return
	}
	m.gwHourlyWG.Add(1)
	m.storeMu.RUnlock()
	go func() {
		defer m.gwHourlyWG.Done()
		defer m.gwHourlyLoading.Store(false)
		series, err := st.HourlyBuckets(24)
		if m.gwHourlySeq.Load() != seq {
			return
		}
		m.updateUI(func() {
			if m.gwHourlySeq.Load() != seq {
				return
			}
			m.gwHourlyLoadedAt = time.Now()
			if err == nil {
				m.gwHourly = series
			}
		})
	}()
}

func buildDemoGatewayHourlySeries(hours int) []storage.HourlyBucket {
	if hours <= 0 {
		hours = 24
	}
	nowHour := time.Now().Truncate(time.Hour)
	out := make([]storage.HourlyBucket, 0, hours)
	reqsPattern := []int64{2, 1, 0, 1, 3, 5, 8, 12, 19, 26, 22, 18, 29, 34, 24, 16, 21, 31, 38, 28, 19, 14, 11, 15}
	failPattern := []int64{0, 0, 0, 0, 0, 0, 1, 0, 0, 2, 0, 0, 1, 0, 0, 0, 0, 1, 2, 0, 0, 0, 0, 1}
	for i := 0; i < hours; i++ {
		t := nowHour.Add(-time.Duration(hours-1-i) * time.Hour)
		reqs := reqsPattern[i%len(reqsPattern)]
		fails := failPattern[i%len(failPattern)]
		if fails > reqs {
			fails = reqs
		}
		succ := reqs - fails
		inTok := reqs * 3400
		outTok := reqs * 620
		lat := float64(0)
		if reqs > 0 {
			lat = 460 + float64((i*73)%420)
		}
		out = append(out, storage.HourlyBucket{
			HourBucketMs:    t.UnixMilli(),
			Requests:        reqs,
			Successes:       succ,
			Failures:        fails,
			InputTokens:     inTok,
			OutputTokens:    outTok,
			CacheReadTokens: reqs * 1280,
			ReasoningTokens: reqs * 180,
			AvgLatencyMs:    lat,
		})
	}
	return out
}

func (m *Module) resetUpstreamCircuitBreaker(upstreamID, upstreamName string) {
	if m.isDemo() {
		for i := range m.gwHealth {
			if m.gwHealth[i].UpstreamID == upstreamID {
				m.gwHealth[i].Healthy = true
				m.gwHealth[i].ConsecutiveFailures = 0
				m.gwHealth[i].OpenUntil = time.Time{}
				m.gwHealth[i].LastError = ""
				break
			}
		}
		m.toast(i18n.T("t_gateway_toast_breaker_reset"), upstreamName, "success")
		return
	}
	if m.gw == nil {
		return
	}
	reset := m.gw.ResetCircuitBreaker(upstreamID)
	m.setGatewayHealthUI(m.gw.HealthSnapshot())
	m.gwStatsRev.Add(1)
	if reset {
		m.toast(i18n.T("t_gateway_toast_breaker_reset"), upstreamName, "success")
	} else {
		m.toast(i18n.T("t_gateway_toast_breaker_already_ok"), upstreamName, "info")
	}
}

func (m *Module) archiveAnalyticsAsync() {
	if m.isDemo() {
		m.toast(i18n.T("t_demo_storage_archive_title"), i18n.T("t_demo_storage_archive_desc"), "success")
		return
	}
	if m.host == nil || m.host.Hub() == nil || m.host.Hub().Analytics == nil || m.archiveBusy {
		return
	}
	m.archiveBusy = true
	days := m.cfg().Storage.ArchiveAfterDays
	if days <= 0 {
		days = 30
	}
	analytics := m.host.Hub().Analytics
	go func() {
		res, err := analytics.ArchiveColdDataToParquet(days)
		m.updateUI(func() {
			m.archiveBusy = false
			if err != nil {
				m.toast(i18n.T("t_settings_storage_archive_failed"), i18n.FormatError(err), "error")
				return
			}
			if res.GatewayRowsArchived == 0 && res.SSHRowsArchived == 0 {
				m.toast(
					i18n.T("t_settings_storage_archive_none_title"),
					i18n.Tf("t_settings_storage_archive_none_desc", i18n.Args{"days": days}),
					"info",
				)
				return
			}
			m.toast(
				i18n.T("t_settings_storage_archive_done_title"),
				i18n.Tf("t_settings_storage_archive_done_desc", i18n.Args{
					"gw":  res.GatewayRowsArchived,
					"ssh": res.SSHRowsArchived,
				}),
				"success",
			)
		})
	}()
}

// --- Agent 路由矩阵模式切换 ---

func parseRemoteURI(uri string) (hostID, remotePath string, ok bool) {
	trimmed := strings.TrimSpace(uri)
	if !strings.HasPrefix(strings.ToLower(trimmed), "ssh://") {
		return "", "", false
	}
	rest := trimmed[len("ssh://"):]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return "", "", false
	}
	return rest[:slash], rest[slash:], true
}

func agentSupportsGatewayMatrix(ag registry.DiscoveredAgent) bool {
	if !ag.Installed {
		return false
	}
	if strings.TrimSpace(string(ag.Spec.Protocol)) == "" {
		return false
	}
	if _, _, isRemote := parseRemoteURI(ag.PrimaryConfigPath); isRemote {
		return false
	}
	if strings.EqualFold(ag.Spec.ID, "antigravity") {
		return true
	}
	return strings.TrimSpace(ag.PrimaryConfigPath) != "" || len(ag.Files) > 0
}

func (m *Module) gatewayModeForAgent(ag registry.DiscoveredAgent) appcfg.RouteMode {
	cfg := m.cfg()
	if raw := strings.TrimSpace(cfg.Gateway.AgentModes[ag.Key]); raw != "" {
		return appcfg.RouteMode(strings.ToLower(raw))
	}
	if raw := strings.TrimSpace(cfg.Gateway.AgentModes[ag.Spec.ID]); raw != "" {
		if ag.Visual.GatewayActive || ag.Env.IsPrimary {
			return appcfg.RouteMode(strings.ToLower(raw))
		}
	}
	return appcfg.RouteDirect
}

func (m *Module) gatewayProxyURLForAgent(ag registry.DiscoveredAgent) string {
	key := strings.TrimSpace(ag.Key)
	if key == "" {
		key = ag.Spec.ID
	}
	return "http://" + m.cfg().EffectiveGatewayClientAddr() + "/proxy/" + url.PathEscape(key)
}

func (m *Module) gatewayClientKey() string {
	cfg := m.cfg()
	if cfg.Gateway.RequireAuth && strings.TrimSpace(cfg.Gateway.AuthToken) != "" {
		return strings.TrimSpace(cfg.Gateway.AuthToken)
	}
	return "agentdeck-gateway"
}

func (m *Module) applyAgentGatewayMode(ag registry.DiscoveredAgent, mode appcfg.RouteMode) {
	if m.isDemo() {
		m.updateConfig(func(cfg *appcfg.Config) {
			if cfg.Gateway.AgentModes == nil {
				cfg.Gateway.AgentModes = map[string]string{}
			}
			cfg.Gateway.AgentModes[ag.Key] = string(mode)
		})
		if m.host != nil {
			m.host.RecordChange(appcfg.ChangeRecord{
				Category:    "gateway",
				Action:      i18n.T("t_agents_changelog_gateway_switch"),
				ActionCode:  "gateway_switch",
				AgentID:     ag.Spec.ID,
				AgentName:   ag.Spec.Name,
				EnvID:       ag.Env.ID,
				EnvLabel:    ag.Env.Label,
				TargetPath:  ag.PrimaryConfigPath,
				Summary:     i18n.Tf("t_agents_changelog_gateway_switch_summary", i18n.Args{"mode": string(mode)}),
				CanRollback: true,
			})
		}
		m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_toast_demo_gateway_switched", i18n.Args{
			"name": ag.Spec.Name,
			"env":  ag.Env.Label,
			"mode": string(mode),
		}), "success")
		return
	}

	cfg := m.cfg()
	key := strings.TrimSpace(ag.Key)
	if key == "" {
		key = ag.Spec.ID
	}
	var backup appcfg.DirectEndpointBackup
	hasBackup := false
	if b, ok := cfg.Gateway.DirectBackups[key]; ok {
		backup = b
		hasBackup = true
	} else if b, ok := cfg.Gateway.DirectBackups[ag.Spec.ID]; ok {
		backup = b
		hasBackup = true
	}

	enable := mode != appcfg.RouteDirect
	proxyURL := m.gatewayProxyURLForAgent(ag)
	gwKey := m.gatewayClientKey()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := cfg.EffectiveMaxSnapshots()

	run := func() {
		beforeRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
		var (
			nextBackup *appcfg.DirectEndpointBackup
			err        error
		)
		if enable && !hasBackup && !ag.Visual.GatewayActive {
			b := appcfg.DirectEndpointBackup{
				BaseURL: ag.Visual.BaseURL,
				APIKey:  ag.Visual.APIKey,
			}
			nextBackup = &b
		}
		err = registry.ConfigureGatewayRouteWithAuth(ag, mode, proxyURL, gwKey, backup.BaseURL, backup.APIKey, snapDir, maxSnaps)
		var rec appcfg.ChangeRecord
		var reloadPlan *registry.ClientReloadPlan
		if err == nil {
			afterRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
			diffText, add, del := appcfg.BuildCompactDiff(string(beforeRaw), string(afterRaw), 60)
			snapPath := appcfg.LatestSnapshotPath(snapDir, ag.Spec.ID, ag.PrimaryConfigPath)
			rec, _ = appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "gateway",
				Action:       i18n.T("t_agents_changelog_gateway_switch"),
				ActionCode:   "gateway_switch",
				AgentID:      ag.Spec.ID,
				AgentName:    ag.Spec.Name,
				EnvID:        ag.Env.ID,
				EnvLabel:     ag.Env.Label,
				TargetPath:   ag.PrimaryConfigPath,
				SnapshotPath: snapPath,
				Summary:      i18n.Tf("t_agents_changelog_gateway_switch_summary", i18n.Args{"mode": string(mode)}),
				DiffPreview:  diffText,
				AddedLines:   add,
				RemovedLines: del,
				CanRollback:  snapPath != "",
			})
			if !m.disableDesktop() && string(beforeRaw) != string(afterRaw) {
				removedEnv := false
				if ag.Spec.ID == "claude" {
					removedEnv = registry.DetectClaudeRemovedEnv(string(beforeRaw), string(afterRaw))
				}
				pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
					AgentID:          ag.Spec.ID,
					AgentName:        ag.Spec.Name,
					Env:              ag.Env,
					ChangeKind:       registry.ChangeKindConfig,
					ChangedAt:        time.Now(),
					WrittenPaths:     []string{ag.PrimaryConfigPath},
					ConfigRemovedEnv: removedEnv,
				})
				reloadPlan = &pl
			}
		}

		m.updateUI(func() {
			if err != nil {
				if lockErr, ok := filelock.AsFileLockError(err); ok && m.host != nil {
					m.host.OpenFileLock(host.FileLockSpec{
						Path:       firstNonEmpty(lockErr.Path, ag.PrimaryConfigPath),
						Operation:  firstNonEmpty(lockErr.Operation, i18n.T("t_agents_op_gateway_switch")),
						RetryLabel: i18n.T("t_common_filelock_kill_and_retry"),
						RetryAction: func() error {
							if rerr := registry.ConfigureGatewayRouteWithAuth(ag, mode, proxyURL, gwKey, backup.BaseURL, backup.APIKey, snapDir, maxSnaps); rerr != nil {
								return rerr
							}
							if !m.disableDesktop() {
								afterRetryRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
								rRemovedEnv := ag.Spec.ID == "claude" && registry.DetectClaudeRemovedEnv(string(beforeRaw), string(afterRetryRaw))
								pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
									AgentID:          ag.Spec.ID,
									AgentName:        ag.Spec.Name,
									Env:              ag.Env,
									ChangeKind:       registry.ChangeKindConfig,
									ChangedAt:        time.Now(),
									WrittenPaths:     []string{ag.PrimaryConfigPath},
									ConfigRemovedEnv: rRemovedEnv,
								})
								m.updateUI(func() {
									if agPort, ok := m.agentPort(); ok && agPort != nil {
										agPort.RefreshAgents()
									}
									if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
										reloadPort.PromptClientReload(pl)
									}
								})
							}
							return nil
						},
					})
					return
				}
				m.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": i18n.T("t_agents_op_gateway_switch")}), i18n.FormatError(err), "error")
				return
			}
			m.updateConfig(func(c *appcfg.Config) {
				if c.Gateway.AgentModes == nil {
					c.Gateway.AgentModes = map[string]string{}
				}
				c.Gateway.AgentModes[key] = string(mode)
				if nextBackup != nil {
					if c.Gateway.DirectBackups == nil {
						c.Gateway.DirectBackups = map[string]appcfg.DirectEndpointBackup{}
					}
					c.Gateway.DirectBackups[key] = *nextBackup
				}
			})
			m.Reload()
			m.saveConfigAsync()
			if m.host != nil && rec.ID != "" {
				m.host.RecordChange(rec)
			}
			if agPort, ok := m.agentPort(); ok && agPort != nil {
				agPort.RefreshAgents()
			}
			m.toast(i18n.T("t_agents_toast_gateway_updated"), ag.Spec.Name+" -> "+string(mode), "success")
			if reloadPlan != nil {
				if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
					reloadPort.PromptClientReload(*reloadPlan)
				}
			}
		})
	}
	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

// --- DemoLoader 实现 ---

// LoadDemoData 载入演示模式上游列表、请求流水、多维聚合统计、健康快照与 24h 小时趋势。
func (m *Module) LoadDemoData() {
	m.gwStatusSeq.Add(1)
	m.gwHourlySeq.Add(1)
	nowMs := time.Now().UnixMilli()
	upstreams := []appcfg.GatewayUpstream{
		{
			ID: "up-anthropic", Name: "Anthropic Official", Protocol: appcfg.ProtocolAnthropicMessages,
			BaseURL: "https://api.anthropic.com", APIKey: "sk-ant-demo-0001", DefaultModel: "claude-sonnet-4-5-20250929",
			Models: []string{"claude-sonnet-4-5-20250929", "claude-opus-4-1", "claude-haiku-4-5"}, Priority: 1, Weight: 100, Enabled: true,
		},
		{
			ID: "up-openai", Name: "OpenAI Responses", Protocol: appcfg.ProtocolOpenAIResponses,
			BaseURL: "https://api.openai.com/v1", APIKey: "sk-proj-demo-0002", DefaultModel: "gpt-5.4",
			Models: []string{"gpt-5.4", "gpt-5-codex", "o4-mini"}, Priority: 2, Weight: 100, Enabled: true,
		},
		{
			ID: "up-gemini", Name: "Google Gemini Pro", Protocol: appcfg.ProtocolGemini,
			BaseURL: "https://generativelanguage.googleapis.com", APIKey: "AIza-demo-0003", DefaultModel: "gemini-2.5-pro",
			Models: []string{"gemini-2.5-pro", "gemini-2.5-flash"}, Priority: 3, Weight: 80, Enabled: true,
		},
		{
			ID: "up-grok", Name: "xAI Grok Responses", Protocol: appcfg.ProtocolGrokResponses,
			BaseURL: "https://api.x.ai/v1", APIKey: "xai-demo-0004", DefaultModel: "grok-4.7",
			Models: []string{"grok-4.7"}, Priority: 4, Weight: 60, Enabled: true,
		},
	}

	m.updateConfig(func(cfg *appcfg.Config) {
		cfg.Gateway.Enabled = true
		cfg.Gateway.EnableFailover = true
		if len(cfg.Gateway.Upstreams) == 0 {
			cfg.Gateway.Upstreams = upstreams
		}
		if cfg.Gateway.AgentModes == nil {
			cfg.Gateway.AgentModes = map[string]string{
				"windows:claude": "routing",
				"claude":         "routing",
				"windows:codex":  "direct",
			}
		}
	})

	curUpstreams := m.cfg().Gateway.Upstreams
	if len(curUpstreams) == 0 {
		curUpstreams = upstreams
	}

	m.gatewayLogs = []model.GatewayLogRow{
		{ID: 1, Timestamp: nowMs - 45*1000, AgentID: "claude", RouteMode: "routing", SourceProtocol: "anthropic_messages", TargetProtocol: "openai_responses", UpstreamName: "OpenAI Responses", RequestModel: "claude-sonnet-4-5", UpstreamModel: "gpt-5.4", StatusCode: 200, LatencyMs: 842, InputTokens: 4210, OutputTokens: 618, CacheReadTokens: 1200},
		{ID: 2, Timestamp: nowMs - 190*1000, AgentID: "claude", RouteMode: "routing", SourceProtocol: "anthropic_messages", TargetProtocol: "anthropic_messages", UpstreamName: "Anthropic Official", RequestModel: "claude-sonnet-4-5", UpstreamModel: "claude-sonnet-4-5-20250929", StatusCode: 200, LatencyMs: 615, InputTokens: 6120, OutputTokens: 1094, CacheReadTokens: 2800},
		{ID: 3, Timestamp: nowMs - 520*1000, AgentID: "codex", RouteMode: "aggregation", SourceProtocol: "openai_responses", TargetProtocol: "gemini", UpstreamName: "Google Gemini Pro", RequestModel: "gemini-2.5-pro", UpstreamModel: "gemini-2.5-pro", StatusCode: 200, LatencyMs: 930, InputTokens: 3880, OutputTokens: 742, ReasoningTokens: 420},
		{ID: 4, Timestamp: nowMs - 980*1000, AgentID: "claude", RouteMode: "routing", SourceProtocol: "anthropic_messages", TargetProtocol: "anthropic_messages", UpstreamName: "Anthropic Official", RequestModel: "claude-opus-4-1", UpstreamModel: "claude-opus-4-1", StatusCode: 429, LatencyMs: 210, ErrorMsg: i18n.T("t_demo_gwlog_rate_limit")},
	}
	m.gatewayStats = model.GatewayStatsSummary{
		TotalRequests:        4,
		SuccessRequests:      3,
		FailedRequests:       1,
		TotalInputTokens:     14210,
		TotalOutputTokens:    2454,
		TotalCacheReadTokens: 4000,
		TotalReasoningTokens: 420,
		AvgLatencyMs:         649,
		P50LatencyMs:         728,
		P95LatencyMs:         930,
	}
	m.gwByAgent = []storage.DimensionBreakdown{
		{Key: "claude", Requests: 3, Successes: 2, InputTokens: 10330, OutputTokens: 1712, AvgLatencyMs: 556},
		{Key: "codex", Requests: 1, Successes: 1, InputTokens: 3880, OutputTokens: 742, AvgLatencyMs: 930},
	}
	m.gwByModel = []storage.DimensionBreakdown{
		{Key: "claude-sonnet-4-5-20250929", Requests: 1, Successes: 1, AvgLatencyMs: 615},
		{Key: "gpt-5.4", Requests: 1, Successes: 1, AvgLatencyMs: 842},
	}
	m.gwHealth = demoGatewayHealth(curUpstreams)
	m.gwHourly = buildDemoGatewayHourlySeries(24)
	m.gwHourlyLoadedAt = time.Now()
	m.syncGatewayOAuthPoolProvider()
	m.publishGatewayState()
}

// RefreshDemoLocalizedData 在语言热切换时更新演示日志中的本地化错误信息。
func (m *Module) RefreshDemoLocalizedData() {
	if !m.isDemo() {
		return
	}
	for i := range m.gatewayLogs {
		if m.gatewayLogs[i].ID == 4 && m.gatewayLogs[i].StatusCode == 429 {
			m.gatewayLogs[i].ErrorMsg = i18n.T("t_demo_gwlog_rate_limit")
		}
	}
}

func demoGatewayHealth(upstreams []appcfg.GatewayUpstream) []gateway.UpstreamHealth {
	out := make([]gateway.UpstreamHealth, 0, len(upstreams))
	for i, u := range upstreams {
		out = append(out, gateway.UpstreamHealth{
			UpstreamID:    u.ID,
			UpstreamName:  u.Name,
			Protocol:      u.Protocol,
			Healthy:       u.Enabled,
			LastLatencyMs: int64(420 + i*145),
		})
	}
	return out
}
