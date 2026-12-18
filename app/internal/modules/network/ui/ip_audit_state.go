package ui

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/network"
)

type ipAuditSummaryKey struct {
	rev        uint64
	resultsLen int
	running    bool
}

type ipAuditFilterKey struct {
	rev         uint64
	resultsLen  int
	filter      string
	search      string
	globalQuery string
	locale      string
}

// ipAuditUIState 承载「IP 送中识别与批量归属体检」子页签的输入、筛选、流式并发进度与结果状态
type ipAuditUIState struct {
	RawInput      string
	ImportedInput string
	ExitBatch     bool   // 自动导入的出口结果只对原代理配置有效
	Filter        string // all | sent_cn | suspected_cn | geo_cn_drift | broadcast_drift | clean | native_cn | unverified
	Search        string
	Running       bool
	ActiveSingles map[string]uint64 // 按 rowID 记录活跃单行任务最新 seq，彻底杜绝重复点击取消旧任务导致计数泄漏与永久忙碌
	BatchRowIDs   map[string]bool   // 记录当前批量/重测批次接管的行 ID（含 current-exit），确保停止按钮精准复位
	RowGen        map[string]uint64 // 每行单调代次，防止旧批量重测覆盖后启动的独立当前出口检测
	Done          int
	Total         int
	CurrentTarget string
	BatchSeq      uint64
	Results       []netcheck.IPAuditResult
	ResultsRev    uistore.Revision
	LastCheckedAt time.Time
	ProxyContext  string
	ParseMemo     uistore.Memo[string, netcheck.IPAuditParseSummary]
	SummaryMemo   uistore.Memo[ipAuditSummaryKey, netcheck.IPAuditSummary]
	FilteredMemo  uistore.Memo[ipAuditFilterKey, []netcheck.IPAuditResult]
	Runner        uistore.LatestRunner
	SingleRunners uistore.KeyedLatestRunner[string]
}

func (st *ipAuditUIState) hasActiveSingles() bool {
	return st != nil && len(st.ActiveSingles) > 0
}

func (st *ipAuditUIState) bumpRowGen(id string) uint64 {
	if st.RowGen == nil {
		st.RowGen = make(map[string]uint64, 8)
	}
	st.RowGen[id]++
	return st.RowGen[id]
}

func (st *ipAuditUIState) isRowGenCurrent(id string, gen uint64) bool {
	return st != nil && st.RowGen != nil && st.RowGen[id] == gen
}

// 只清除由应用回填的明文，保留用户自己的输入草稿。
func (st *ipAuditUIState) clearImportedInput() bool {
	if st == nil || st.ImportedInput == "" {
		return false
	}
	matches := st.RawInput == st.ImportedInput
	st.ImportedInput = ""
	if matches {
		st.RawInput = ""
	}
	return matches
}

func (m *Module) ensureIPAuditUI() *ipAuditUIState {
	if m.ipAuditUI == nil {
		m.ipAuditUI = &ipAuditUIState{
			Filter:       "all",
			ProxyContext: m.currentProxyContextKey(),
		}
	}
	if m.privacyMask() {
		m.ipAuditUI.clearImportedInput()
	}
	if m.ipAuditUI.Filter == "" {
		m.ipAuditUI.Filter = "all"
	}
	return m.ipAuditUI
}

func (m *Module) cancelIPAuditRunners() {
	st := m.ipAuditUI
	if st == nil {
		return
	}
	st.Runner.Cancel()
	st.SingleRunners.CancelAll()
	st.Running = false
	st.ActiveSingles = nil
	st.BatchRowIDs = nil
	st.CurrentTarget = ""
	m.syncTickNeedFlags()
}

// invalidateIPAuditProxyContext 在全局代理模式或自定义代理地址变化时立即取消依赖当前通道的在途任务并清理过期的「当前出口」旧记录
func (m *Module) invalidateIPAuditProxyContext() {
	st := m.ipAuditUI
	if st == nil {
		return
	}
	curKey := m.currentProxyContextKey()
	if st.ProxyContext == curKey {
		return
	}
	st.ProxyContext = curKey
	st.clearImportedInput()
	owned := st.BatchRowIDs
	m.cancelIPAuditRunners()

	// 移除旧代理上下文下的「当前出口」结果，以及中止中的 pending/running 占位，避免代理 B 下仍展示代理 A 出口
	changed := false
	kept := make([]netcheck.IPAuditResult, 0, len(st.Results))
	for _, r := range st.Results {
		if st.ExitBatch || r.Input.Kind == netcheck.IPAuditKindCurrentExit {
			st.bumpRowGen(r.Input.ID)
			changed = true
			continue
		}
		if r.Status == netcheck.CNSendPending || r.Status == netcheck.CNSendRunning ||
			r.Input.Kind == netcheck.IPAuditKindDomain || (owned[r.Input.ID] && r.Input.Kind != netcheck.IPAuditKindProxy) {
			st.bumpRowGen(r.Input.ID)
			r = resetAuditRow(r.Input, netcheck.CNSendUnverified, "canceled")
			changed = true
		}
		kept = append(kept, r)
	}
	st.ExitBatch = false
	if changed {
		st.Results = kept
		st.ResultsRev.Bump()
	}
	m.syncTickNeedFlags()
	m.ipAuditRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) ipAuditParseSummary(raw string) netcheck.IPAuditParseSummary {
	st := m.ensureIPAuditUI()
	return st.ParseMemo.Get(raw, func() netcheck.IPAuditParseSummary {
		_, sum := netcheck.ParseBatchIPTargets(raw)
		return sum
	})
}

func (m *Module) ipAuditSummary(st *ipAuditUIState) netcheck.IPAuditSummary {
	key := ipAuditSummaryKey{
		rev:        st.ResultsRev.Value(),
		resultsLen: len(st.Results),
		running:    st.Running,
	}
	return st.SummaryMemo.Get(key, func() netcheck.IPAuditSummary {
		return netcheck.BuildIPAuditSummary(st.Results)
	})
}

func (m *Module) filteredIPAuditResults(st *ipAuditUIState, globalQ string) []netcheck.IPAuditResult {
	key := ipAuditFilterKey{
		rev:         st.ResultsRev.Value(),
		resultsLen:  len(st.Results),
		filter:      st.Filter,
		search:      strings.ToLower(strings.TrimSpace(st.Search)),
		globalQuery: strings.ToLower(strings.TrimSpace(globalQ)),
		locale:      m.effectiveLocale(),
	}
	return st.FilteredMemo.Get(key, func() []netcheck.IPAuditResult {
		q := key.search
		if q == "" {
			q = key.globalQuery
		}
		out := make([]netcheck.IPAuditResult, 0, len(st.Results))
		for _, item := range st.Results {
			if !matchIPAuditFilter(item.Status, st.Filter) {
				continue
			}
			if q != "" && !matchIPAuditSearch(item, q) {
				continue
			}
			out = append(out, item)
		}
		return out
	})
}

func matchIPAuditFilter(status netcheck.CNSendStatus, filter string) bool {
	switch filter {
	case "", "all":
		return true
	case string(netcheck.CNSendConfirmed):
		return status == netcheck.CNSendConfirmed
	case string(netcheck.CNSendSuspected):
		return status == netcheck.CNSendSuspected
	case string(netcheck.CNSendGeoCN):
		return status == netcheck.CNSendGeoCN
	case string(netcheck.CNSendBroadcast):
		return status == netcheck.CNSendBroadcast
	case string(netcheck.CNSendClean):
		return status == netcheck.CNSendClean
	case string(netcheck.CNSendNativeCN):
		return status == netcheck.CNSendNativeCN
	case string(netcheck.CNSendUnverified):
		return status == netcheck.CNSendUnverified || status == netcheck.CNSendPrivate
	default:
		return true
	}
}

func matchIPAuditSearch(item netcheck.IPAuditResult, q string) bool {
	var b strings.Builder
	b.WriteString(item.Input.DisplayTarget)
	b.WriteByte(' ')
	b.WriteString(item.Input.Label)
	b.WriteByte(' ')
	b.WriteString(item.ResolvedIP)
	b.WriteByte(' ')
	b.WriteString(item.AltExitIP)
	b.WriteByte(' ')
	b.WriteString(item.ConsensusCountry)
	b.WriteByte(' ')
	b.WriteString(item.YouTubeRegionCode)
	b.WriteByte(' ')
	b.WriteString(item.GoogleRegionCode)
	b.WriteByte(' ')
	b.WriteString(item.City)
	b.WriteByte(' ')
	b.WriteString(item.ASN)
	b.WriteByte(' ')
	b.WriteString(item.Org)
	b.WriteByte(' ')
	b.WriteString(item.ISP)
	b.WriteByte(' ')
	b.WriteString(item.RouteTag)
	b.WriteByte(' ')
	b.WriteString(item.RIR)
	b.WriteByte(' ')
	b.WriteString(item.RIRCountry)
	b.WriteByte(' ')
	b.WriteString(localizedCNSendStatus(item.Status))
	for _, src := range item.Sources {
		b.WriteByte(' ')
		b.WriteString(src.Label)
		b.WriteByte(':')
		b.WriteString(src.CountryCode)
	}
	return strings.Contains(strings.ToLower(b.String()), q)
}

func (m *Module) currentExitDisplayTarget() string {
	switch m.netMode {
	case netcheck.ProxyCustom:
		if norm := netproxy.NormalizeProxyURL(m.netCustomProxy, "http"); norm != "" {
			if s := netcheck.SanitizeAuditURL(norm); s != "" {
				return s
			}
		}
		if s := netcheck.SanitizeAuditURL(m.netCustomProxy); s != "" {
			return s
		}
	case netcheck.ProxyDirect:
		return i18n.T("t_network_proxy_direct")
	case netcheck.ProxyAuto:
		if m.autoProxyKnown {
			if m.lastAutoProxy != "" {
				return m.lastAutoProxy
			}
			return i18n.T("t_network_proxy_direct")
		}
		if m.netReport.Mode == netcheck.ProxyAuto {
			if s := netcheck.SanitizeAuditURL(m.netReport.EffectiveProxy); s != "" {
				return s
			}
		}
	}
	return i18n.T("t_netip_current_exit_target")
}

// netReportMatchesCurrentProxy 判断诊断报告中缓存的 ExitIP 是否仍属于当前代理上下文，防止代理切换后误导入旧代理出口
func (m *Module) netReportMatchesCurrentProxy() bool {
	return m.netReport.Mode == m.netMode && m.netExitKey != "" && m.netExitKey == m.currentProxyContextKey()
}

func resetAuditRow(in netcheck.IPAuditInput, status netcheck.CNSendStatus, reason string) netcheck.IPAuditResult {
	return netcheck.IPAuditResult{Input: in, Status: status, ReasonCode: reason, LiveMode: in.Kind == netcheck.IPAuditKindCurrentExit || in.Kind == netcheck.IPAuditKindProxy}
}

func updateIPAuditResultByID(results []netcheck.IPAuditResult, res netcheck.IPAuditResult) bool {
	for i := range results {
		if results[i].Input.ID == res.Input.ID {
			results[i] = res
			return true
		}
	}
	return false
}

// StartBatchIPAuditAsync 解析输入框中的单个或批量目标并并发流式执行送中与多源归属体检
func (m *Module) StartBatchIPAuditAsync() {
	st := m.ensureIPAuditUI()
	auto := m.refreshAutoProxySnapshot()
	m.startIPAuditText(st.RawInput, auto, st.ExitBatch && st.ImportedInput != "" && st.RawInput == st.ImportedInput)
}

func (m *Module) startIPAuditText(raw string, auto *netcheck.AutoProxySnapshot, exitBatch bool) {
	inputs, parseSum := netcheck.ParseBatchIPTargets(raw)
	if len(inputs) == 0 {
		m.toast(i18n.T("t_netip_toast_empty_title"), i18n.T("t_netip_toast_empty_desc"), "warning")
		uikit.MarkScopedUpdate()
		return
	}
	if parseSum.Truncated > 0 {
		m.toast(
			i18n.T("t_netip_toast_truncated_title"),
			i18n.Tf("t_netip_toast_truncated_desc", i18n.Args{"max": netcheck.MaxBatchIPAuditTargets, "dropped": parseSum.Truncated}),
			"info",
		)
	}
	m.ensureIPAuditUI().ExitBatch = exitBatch
	m.runIPAuditInputsAsync(inputs, auto)
}

// StartCurrentExitIPAuditAsync 立即对当前代理/直连通道的真实国际出口执行实测送中体检（按不可变 ID + 行级代次更新，与批量任务零错位、零覆盖）
func (m *Module) StartCurrentExitIPAuditAsync() {
	st := m.ensureIPAuditUI()
	if m.isDemo() {
		m.seedDemoIPAudit()
		m.ipAuditRev.Bump()
		m.tabRev.Bump()
		return
	}

	auto := m.refreshAutoProxySnapshot()
	proxyKey := m.currentProxyContextKey()
	st.ProxyContext = proxyKey
	disp := m.currentExitDisplayTarget()
	const currentExitRowID = "current-exit"

	input := netcheck.IPAuditInput{
		ID:            currentExitRowID,
		Kind:          netcheck.IPAuditKindCurrentExit,
		DisplayTarget: disp,
		Target:        disp,
		Label:         i18n.T("t_netip_current_exit_label"),
	}

	placeholder := netcheck.IPAuditResult{
		Input:    input,
		Status:   netcheck.CNSendRunning,
		LiveMode: true,
	}
	if !updateIPAuditResultByID(st.Results, placeholder) {
		st.Results = append([]netcheck.IPAuditResult{placeholder}, st.Results...)
	}
	// 推进该行单调代次并将控制权从在途批量重测中收回，确保旧批量回调绝不能回写覆盖本次更新的当前出口检测
	rowGen := st.bumpRowGen(currentExitRowID)
	delete(st.BatchRowIDs, currentExitRowID)

	ctx, seq := st.SingleRunners.Begin(currentExitRowID, context.Background())
	if st.ActiveSingles == nil {
		st.ActiveSingles = make(map[string]uint64, 4)
	}
	st.ActiveSingles[currentExitRowID] = seq
	st.ResultsRev.Bump()
	st.Filter = "all"
	m.syncTickNeedFlags()
	m.ipAuditRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()

	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	singleFn := m.ipAuditSingleRunner
	if singleFn == nil {
		singleFn = netcheck.AuditSingleIPTarget
	}

	go func() {
		res := singleFn(ctx, input, netcheck.IPAuditOptions{
			AutoProxy:   auto,
			Mode:        mode,
			CustomProxy: customProxy,
			Timeout:     7 * time.Second,
		})
		end := m.observeAutoProxy(mode)
		m.updateUI(func() {
			cur := m.ensureIPAuditUI()
			if !cur.SingleRunners.Finish(currentExitRowID, seq) {
				uikit.MarkScopedUpdate()
				return
			}
			if cur.ActiveSingles[currentExitRowID] == seq {
				delete(cur.ActiveSingles, currentExitRowID)
			}
			if !m.acceptsProxyResult(mode, proxyKey, auto, end) {
				m.invalidateIPAuditProxyContext()
				m.syncTickNeedFlags()
				return
			}
			if !cur.isRowGenCurrent(currentExitRowID, rowGen) {
				m.syncTickNeedFlags()
				m.ipAuditRev.Bump()
				m.tabRev.Bump()
				uikit.BumpChrome()
				return
			}
			updateIPAuditResultByID(cur.Results, res)
			cur.LastCheckedAt = time.Now()
			cur.ResultsRev.Bump()
			m.syncTickNeedFlags()
			m.ipAuditRev.Bump()
			m.tabRev.Bump()
			uikit.BumpChrome()
		})
	}()
}

// runIPAuditInputsAsync 执行给定输入列表的并发批量体检（全程按不可变 Input.ID + 行级代次精准合并，不因头部插入当前出口错位或抹除）
func (m *Module) runIPAuditInputsAsync(inputs []netcheck.IPAuditInput, auto *netcheck.AutoProxySnapshot) {
	st := m.ensureIPAuditUI()
	if len(inputs) == 0 {
		return
	}
	if m.isDemo() {
		m.seedDemoIPAudit()
		m.ipAuditRev.Bump()
		m.tabRev.Bump()
		return
	}

	proxyKey := m.currentProxyContextKey()
	st.ProxyContext = proxyKey
	st.SingleRunners.CancelAll()
	st.ActiveSingles = nil
	st.RowGen = make(map[string]uint64, len(inputs)+1)
	st.BatchSeq++
	batchTag := st.BatchSeq
	taggedInputs := make([]netcheck.IPAuditInput, len(inputs))
	batchIDs := make(map[string]bool, len(inputs))
	batchGens := make(map[string]uint64, len(inputs))
	for i, in := range inputs {
		in.ID = fmt.Sprintf("b%d-%d", batchTag, i+1)
		taggedInputs[i] = in
		batchIDs[in.ID] = true
		batchGens[in.ID] = st.bumpRowGen(in.ID)
	}
	st.BatchRowIDs = batchIDs

	st.Results = netcheck.PendingIPAuditResults(taggedInputs)
	st.ResultsRev.Bump()
	st.Running = true
	st.Done = 0
	st.Total = len(taggedInputs)
	st.CurrentTarget = taggedInputs[0].DisplayTarget
	m.syncTickNeedFlags()
	m.ipAuditRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()

	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	batchFn := m.ipAuditBatchRunner
	if batchFn == nil {
		batchFn = netcheck.RunBatchIPAudit
	}

	ctx, seq := st.Runner.Begin(context.Background())
	go func() {
		finalResults := batchFn(ctx, taggedInputs, netcheck.IPAuditOptions{
			AutoProxy:   auto,
			Mode:        mode,
			CustomProxy: customProxy,
			Timeout:     7 * time.Second,
			Concurrency: 6,
		}, func(ev netcheck.IPAuditProgress) {
			m.updateUI(func() {
				cur := m.ensureIPAuditUI()
				if !cur.Runner.IsCurrent(seq) || m.currentProxyContextKey() != proxyKey {
					uikit.MarkScopedUpdate()
					return
				}
				if cur.isRowGenCurrent(ev.Latest.Input.ID, batchGens[ev.Latest.Input.ID]) {
					updateIPAuditResultByID(cur.Results, ev.Latest)
				}
				if ev.Done > cur.Done {
					cur.Done = ev.Done
					cur.Total = ev.Total
					cur.CurrentTarget = ev.Latest.Input.DisplayTarget
				}
				cur.ResultsRev.Bump()
				m.ipAuditRev.Bump()
				m.tabRev.Bump()
			})
		})

		end := m.observeAutoProxy(mode)

		m.updateUI(func() {
			cur := m.ensureIPAuditUI()
			if !cur.Runner.Finish(seq) {
				uikit.MarkScopedUpdate()
				return
			}
			if m.acceptsProxyResult(mode, proxyKey, auto, end) {
				// 按 Input.ID + 行级代次合并最终结果，绝不整批覆盖而抹掉中途插入的「当前出口」行
				for _, res := range finalResults {
					if cur.isRowGenCurrent(res.Input.ID, batchGens[res.Input.ID]) {
						updateIPAuditResultByID(cur.Results, res)
					}
				}
				cur.Done = len(finalResults)
				cur.Total = len(finalResults)
				cur.LastCheckedAt = time.Now()
				cur.ResultsRev.Bump()
			}
			cur.Running = false
			cur.BatchRowIDs = nil
			cur.CurrentTarget = ""
			m.syncTickNeedFlags()
			m.ipAuditRev.Bump()
			m.tabRev.Bump()
			uikit.BumpChrome()
		})
	}()
}

// StopBatchIPAudit 立即中止进行中的批量 IP 体检，并精准复位属于该批次的全部待测/检测中条目（含批量重测中的 current_exit）
func (m *Module) StopBatchIPAudit() {
	st := m.ensureIPAuditUI()
	st.Runner.Cancel()
	st.Running = false
	st.CurrentTarget = ""
	batchIDs := st.BatchRowIDs
	st.BatchRowIDs = nil
	changed := false
	for i := range st.Results {
		id := st.Results[i].Input.ID
		if !batchIDs[id] {
			continue
		}
		if st.Results[i].Status == netcheck.CNSendPending || st.Results[i].Status == netcheck.CNSendRunning {
			st.bumpRowGen(id)
			st.Results[i] = resetAuditRow(st.Results[i].Input, netcheck.CNSendUnverified, "canceled")
			changed = true
		}
	}
	if changed {
		st.ResultsRev.Bump()
	}
	m.syncTickNeedFlags()
	m.ipAuditRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()
}

// RetestSingleIPAuditAsync 原地重测指定行的 IP/代理送中状态（当前出口重测时同步刷新目标为当前代理，避免显示旧代理名称）
func (m *Module) RetestSingleIPAuditAsync(rowID string) {
	st := m.ensureIPAuditUI()
	if st.Running {
		// 批量运行中不允许同时单行重测同一列表，避免进度计数与单行状态竞争
		uikit.MarkScopedUpdate()
		return
	}
	idx := -1
	for i := range st.Results {
		if st.Results[i].Input.ID == rowID {
			idx = i
			break
		}
	}
	if idx < 0 {
		uikit.MarkScopedUpdate()
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_supported_toast_demo_mode"), st.Results[idx].Input.DisplayTarget, "info")
		uikit.MarkScopedUpdate()
		return
	}

	wasCurrent := st.Results[idx].Input.Kind == netcheck.IPAuditKindCurrentExit
	auto := m.refreshAutoProxySnapshot()
	if m.netMode == netcheck.ProxyAuto {
		// 自动代理变化时，当前出口和旧通道导入的 IP 都可能被移除。
		idx = -1
		for i := range st.Results {
			if st.Results[i].Input.ID == rowID {
				idx = i
				break
			}
		}
		if idx < 0 {
			if wasCurrent {
				m.StartCurrentExitIPAuditAsync()
			}
			return
		}
	}
	proxyKey := m.currentProxyContextKey()
	st.ProxyContext = proxyKey
	input := st.Results[idx].Input
	if input.Kind == netcheck.IPAuditKindCurrentExit {
		// 重测「当前出口」时务必按最新生效代理同步 DisplayTarget，防止保留旧代理 A 名称却实际测代理 B
		disp := m.currentExitDisplayTarget()
		input.DisplayTarget = disp
		input.Target = disp
	}
	st.Results[idx] = resetAuditRow(input, netcheck.CNSendRunning, "")
	m.tabRev.Bump()
	rowGen := st.bumpRowGen(rowID)
	ctx, seq := st.SingleRunners.Begin(rowID, context.Background())
	if st.ActiveSingles == nil {
		st.ActiveSingles = make(map[string]uint64, 4)
	}
	st.ActiveSingles[rowID] = seq
	st.ResultsRev.Bump()
	m.syncTickNeedFlags()
	m.ipAuditRev.Bump()
	uikit.BumpChrome()

	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	singleFn := m.ipAuditSingleRunner
	if singleFn == nil {
		singleFn = netcheck.AuditSingleIPTarget
	}

	go func() {
		res := singleFn(ctx, input, netcheck.IPAuditOptions{
			AutoProxy:   auto,
			Mode:        mode,
			CustomProxy: customProxy,
			Timeout:     7 * time.Second,
		})
		end := m.observeAutoProxy(mode)
		m.updateUI(func() {
			cur := m.ensureIPAuditUI()
			if !cur.SingleRunners.Finish(rowID, seq) {
				uikit.MarkScopedUpdate()
				return
			}
			if cur.ActiveSingles[rowID] == seq {
				delete(cur.ActiveSingles, rowID)
			}
			if !m.acceptsProxyResult(mode, proxyKey, auto, end) || !cur.isRowGenCurrent(rowID, rowGen) {
				m.syncTickNeedFlags()
				m.ipAuditRev.Bump()
				m.tabRev.Bump()
				uikit.BumpChrome()
				return
			}
			updateIPAuditResultByID(cur.Results, res)
			cur.LastCheckedAt = time.Now()
			cur.ResultsRev.Bump()
			m.syncTickNeedFlags()
			m.ipAuditRev.Bump()
			m.tabRev.Bump()
			uikit.BumpChrome()
		})
	}()
}

// RetryFailedIPAuditsAsync 仅对当前列表中未验证/失败的条目重新执行批量并发检测（按 Input.ID + 行级代次隔离回写，兼容停止复位与独立当前出口检测）
func (m *Module) RetryFailedIPAuditsAsync() {
	st := m.ensureIPAuditUI()
	if st.Running {
		uikit.MarkScopedUpdate()
		return
	}
	auto := m.refreshAutoProxySnapshot()
	var retryInputs []netcheck.IPAuditInput
	for i := range st.Results {
		if st.Results[i].Status == netcheck.CNSendUnverified {
			in := st.Results[i].Input
			if in.Kind == netcheck.IPAuditKindCurrentExit {
				disp := m.currentExitDisplayTarget()
				in.DisplayTarget = disp
				in.Target = disp
				st.Results[i].Input = in
			}
			retryInputs = append(retryInputs, in)
		}
	}
	if len(retryInputs) == 0 {
		uikit.MarkScopedUpdate()
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_supported_toast_demo_mode"), "", "info")
		uikit.MarkScopedUpdate()
		return
	}

	proxyKey := m.currentProxyContextKey()
	st.ProxyContext = proxyKey
	retryIDSet := make(map[string]bool, len(retryInputs))
	retryGens := make(map[string]uint64, len(retryInputs))
	for _, in := range retryInputs {
		st.SingleRunners.Cancel(in.ID)
		delete(st.ActiveSingles, in.ID)
		retryIDSet[in.ID] = true
		retryGens[in.ID] = st.bumpRowGen(in.ID)
	}
	st.BatchRowIDs = retryIDSet
	for i := range st.Results {
		if retryIDSet[st.Results[i].Input.ID] {
			st.Results[i] = resetAuditRow(st.Results[i].Input, netcheck.CNSendPending, "")
		}
	}
	st.ResultsRev.Bump()
	st.Running = true
	st.Done = 0
	st.Total = len(retryInputs)
	st.CurrentTarget = retryInputs[0].DisplayTarget
	m.syncTickNeedFlags()
	m.ipAuditRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()

	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	batchFn := m.ipAuditBatchRunner
	if batchFn == nil {
		batchFn = netcheck.RunBatchIPAudit
	}

	ctx, seq := st.Runner.Begin(context.Background())
	go func() {
		finalSlice := batchFn(ctx, retryInputs, netcheck.IPAuditOptions{
			AutoProxy:   auto,
			Mode:        mode,
			CustomProxy: customProxy,
			Timeout:     7 * time.Second,
			Concurrency: 6,
		}, func(ev netcheck.IPAuditProgress) {
			m.updateUI(func() {
				cur := m.ensureIPAuditUI()
				if !cur.Runner.IsCurrent(seq) || m.currentProxyContextKey() != proxyKey {
					uikit.MarkScopedUpdate()
					return
				}
				if cur.isRowGenCurrent(ev.Latest.Input.ID, retryGens[ev.Latest.Input.ID]) {
					updateIPAuditResultByID(cur.Results, ev.Latest)
				}
				if ev.Done > cur.Done {
					cur.Done = ev.Done
					cur.Total = ev.Total
					cur.CurrentTarget = ev.Latest.Input.DisplayTarget
				}
				cur.ResultsRev.Bump()
				m.ipAuditRev.Bump()
				m.tabRev.Bump()
			})
		})

		end := m.observeAutoProxy(mode)

		m.updateUI(func() {
			cur := m.ensureIPAuditUI()
			if !cur.Runner.Finish(seq) {
				uikit.MarkScopedUpdate()
				return
			}
			if m.acceptsProxyResult(mode, proxyKey, auto, end) {
				cur.Done = len(finalSlice)
				for _, res := range finalSlice {
					if cur.isRowGenCurrent(res.Input.ID, retryGens[res.Input.ID]) {
						updateIPAuditResultByID(cur.Results, res)
					}
				}
				cur.LastCheckedAt = time.Now()
				cur.ResultsRev.Bump()
			}
			cur.Running = false
			cur.BatchRowIDs = nil
			cur.CurrentTarget = ""
			m.syncTickNeedFlags()
			m.ipAuditRev.Bump()
			m.tabRev.Bump()
			uikit.BumpChrome()
		})
	}()
}

// JumpToIPAudit 从诊断列表或出口画像一键跳转到「IP 体检」页签，并可选自动开始检测；
// 开启隐私打码时绝不将真实公网出口 IP 回填至可见明文输入框，而是直接触发脱敏结果体检。
func (m *Module) JumpToIPAudit(targets ...string) {
	var lines []string
	seen := map[string]bool{}
	for _, raw := range targets {
		tr := strings.TrimSpace(raw)
		if tr == "" || seen[tr] {
			continue
		}
		seen[tr] = true
		lines = append(lines, tr)
	}
	auto := m.setActiveTab(netTabIPAudit)
	if len(lines) == 0 {
		return
	}
	m.useIPAuditTargets(strings.Join(lines, "\n"), auto, false)
}

// 只在核对最新代理身份后读取出口，避免使用旧卡片回调捕获的地址。
func (m *Module) openExitIPAudit() {
	auto := m.setActiveTab(netTabIPAudit)
	ms := m.ensureRouteMapUI()
	if ms.ExitAuditLoaded && ms.ExitAuditProxyKey == m.currentProxyContextKey() && ms.ExitAudit.GlobalExit.IP != "" {
		m.useIPAuditTargets(ms.ExitAudit.GlobalExit.IP, auto, true)
	}
}

func (m *Module) useIPAuditTargets(raw string, auto *netcheck.AutoProxySnapshot, exitBatch bool) {
	st := m.ensureIPAuditUI()
	st.Filter = "all"
	if !m.privacyMask() {
		st.RawInput, st.ImportedInput = raw, raw
	}
	m.ipAuditRev.Bump()
	m.startIPAuditText(raw, auto, exitBatch)
}

// ImportDetectedExitsToIPAudit 将当前有效代理上下文下已探测到的国内外公网出口 IP 导入体检：
// 1. 严禁导入已因代理切换而过期的旧出口 IP；
// 2. 严禁把含凭据的自定义代理写入明文输入域；
// 3. 开启隐私打码时绝不把真实公网出口 IP 回填到可见明文输入框，而是直接启动体检并在结果行统一打码展示。
func (m *Module) ImportDetectedExitsToIPAudit() {
	auto := m.refreshAutoProxySnapshot()
	ms := m.ensureRouteMapUI()
	curKey := m.currentProxyContextKey()
	exitAuditFresh := ms.ExitAuditLoaded && ms.ExitAuditProxyKey == curKey
	netReportFresh := m.netReportMatchesCurrentProxy()

	var lines []string
	seen := map[string]bool{}
	addIP := func(val, label string) {
		v := strings.TrimSpace(val)
		if v == "" || seen[v] || net.ParseIP(v) == nil {
			return
		}
		seen[v] = true
		if label != "" {
			lines = append(lines, v+" "+label)
		} else {
			lines = append(lines, v)
		}
	}

	if exitAuditFresh && strings.TrimSpace(ms.ExitAudit.GlobalExit.IP) != "" {
		addIP(ms.ExitAudit.GlobalExit.IP, i18n.T("t_netexit_global_label"))
	} else if netReportFresh && strings.TrimSpace(m.netReport.ExitIP.GlobalIP) != "" {
		addIP(m.netReport.ExitIP.GlobalIP, i18n.T("t_netexit_global_label"))
	}
	if exitAuditFresh && strings.TrimSpace(ms.ExitAudit.DomesticExit.IP) != "" {
		addIP(ms.ExitAudit.DomesticExit.IP, i18n.T("t_netexit_domestic_label"))
	} else if netReportFresh && strings.TrimSpace(m.netReport.ExitIP.DomesticIP) != "" {
		addIP(m.netReport.ExitIP.DomesticIP, i18n.T("t_netexit_domestic_label"))
	}

	if len(lines) == 0 {
		m.StartCurrentExitIPAuditAsync()
		return
	}
	m.useIPAuditTargets(strings.Join(lines, "\n"), auto, true)
}

// FillIPAuditSample 填入覆盖 IPv4/IPv6/域名/本地代理的多样化示例，帮助用户快速上手批量格式
func (m *Module) FillIPAuditSample() {
	st := m.ensureIPAuditUI()
	st.ImportedInput = ""
	st.RawInput = strings.Join([]string{
		"1.1.1.1 Cloudflare",
		"8.8.8.8 Google DNS",
		"2606:4700:4700::1111 Cloudflare IPv6",
		"223.5.5.5 Aliyun DNS",
		"api.openai.com",
	}, "\n")
	m.ipAuditRev.Bump()
}

func (m *Module) seedDemoIPAudit() {
	st := m.ensureIPAuditUI()
	okTrue := true
	okFalse := false
	now := time.Now()
	st.ExitBatch = false
	st.ImportedInput = ""
	st.RawInput = strings.Join([]string{
		"socks5://127.0.0.1:7890 Tokyo-Node",
		"http://127.0.0.1:10809 US-LA-Node",
		"104.28.192.45 SG-Edge",
		"45.134.142.18 HK-Broadcast",
		"116.231.42.88 Shanghai-CT",
	}, "\n")
	st.Running = false
	st.ActiveSingles = nil
	st.BatchRowIDs = nil
	st.Done = 5
	st.Total = 5
	st.LastCheckedAt = now
	st.Results = []netcheck.IPAuditResult{
		{
			Input: netcheck.IPAuditInput{
				ID:            "demo-1",
				Kind:          netcheck.IPAuditKindProxy,
				DisplayTarget: "socks5://127.0.0.1:7890",
				Target:        "socks5://127.0.0.1:7890",
				Label:         "Tokyo-Node",
			},
			Status:            netcheck.CNSendClean,
			ReasonCode:        "channel_google_clean",
			LiveMode:          true,
			ResolvedIP:        "103.152.220.44",
			ConsensusCountry:  "JP",
			RIR:               "APNIC",
			RIRCountry:        "JP",
			City:              "Tokyo",
			ASN:               "AS20473",
			Org:               "Vultr Tokyo Edge",
			RouteTag:          "Vultr",
			NetworkType:       "datacenter",
			Colo:              "NRT",
			YouTubeRegionCode: "JP",
			YouTubePremiumOK:  &okTrue,
			Sources: []netcheck.GeoSourceVerdict{
				{Source: "youtube", Label: "YouTube", CountryCode: "JP", LiveProbe: true, Available: &okTrue},
				{Source: "cloudflare", Label: "Cloudflare", CountryCode: "JP", LiveProbe: true},
				{Source: "ipwhois", Label: "IPWhois", CountryCode: "JP"},
				{Source: "ipinfo", Label: "IPinfo", CountryCode: "JP"},
				{Source: "ipsb", Label: "IP.SB", CountryCode: "JP"},
				{Source: "rdap", Label: "RIR · APNIC", CountryCode: "JP", RIR: "APNIC"},
			},
			LatencyMs: 312,
			CheckedAt: now,
		},
		{
			Input: netcheck.IPAuditInput{
				ID:            "demo-2",
				Kind:          netcheck.IPAuditKindProxy,
				DisplayTarget: "http://127.0.0.1:10809",
				Target:        "http://127.0.0.1:10809",
				Label:         "US-LA-Node",
			},
			Status:            netcheck.CNSendSuspected,
			ReasonCode:        "channel_google_cn_unproven_exit",
			LiveMode:          true,
			ResolvedIP:        "38.147.160.22",
			ConsensusCountry:  "US",
			RIR:               "ARIN",
			RIRCountry:        "US",
			City:              "Los Angeles",
			ASN:               "AS174",
			Org:               "Cogent Communications",
			RouteTag:          "Cogent",
			NetworkType:       "datacenter",
			Colo:              "LAX",
			YouTubeRegionCode: "CN",
			YouTubePremiumOK:  &okFalse,
			Sources: []netcheck.GeoSourceVerdict{
				{Source: "youtube", Label: "YouTube", CountryCode: "CN", LiveProbe: true, Available: &okFalse},
				{Source: "cloudflare", Label: "Cloudflare", CountryCode: "US", LiveProbe: true},
				{Source: "ipwhois", Label: "IPWhois", CountryCode: "US"},
				{Source: "ipinfo", Label: "IPinfo", CountryCode: "US"},
				{Source: "ipsb", Label: "IP.SB", CountryCode: "US"},
				{Source: "rdap", Label: "RIR · ARIN", CountryCode: "US", RIR: "ARIN"},
			},
			LatencyMs: 428,
			CheckedAt: now,
		},
		{
			Input: netcheck.IPAuditInput{
				ID:            "demo-3",
				Kind:          netcheck.IPAuditKindIP,
				DisplayTarget: "104.28.192.45",
				Target:        "104.28.192.45",
				Label:         "SG-Edge",
			},
			Status:           netcheck.CNSendGeoCN,
			ReasonCode:       "geo_db_cn_conflict",
			LiveMode:         false,
			ResolvedIP:       "104.28.192.45",
			ConsensusCountry: "SG",
			RIR:              "ARIN",
			RIRCountry:       "US",
			City:             "Singapore",
			ASN:              "AS13335",
			Org:              "Cloudflare, Inc.",
			RouteTag:         "Cloudflare",
			NetworkType:      "cdn",
			Anycast:          true,
			Sources: []netcheck.GeoSourceVerdict{
				{Source: "ipwhois", Label: "IPWhois", CountryCode: "SG"},
				{Source: "ipinfo", Label: "IPinfo", CountryCode: "CN"},
				{Source: "ipsb", Label: "IP.SB", CountryCode: "SG"},
				{Source: "rdap", Label: "RIR · ARIN", CountryCode: "US", RIR: "ARIN"},
			},
			LatencyMs: 245,
			CheckedAt: now,
		},
		{
			Input: netcheck.IPAuditInput{
				ID:            "demo-4",
				Kind:          netcheck.IPAuditKindIP,
				DisplayTarget: "45.134.142.18",
				Target:        "45.134.142.18",
				Label:         "HK-Broadcast",
			},
			Status:           netcheck.CNSendBroadcast,
			ReasonCode:       "rir_broadcast_drift",
			LiveMode:         false,
			ResolvedIP:       "45.134.142.18",
			ConsensusCountry: "HK",
			RIR:              "RIPE",
			RIRCountry:       "GB",
			City:             "Hong Kong",
			ASN:              "AS58453",
			Org:              "China Mobile International",
			RouteTag:         "CMI",
			NetworkType:      "backbone",
			Sources: []netcheck.GeoSourceVerdict{
				{Source: "ipwhois", Label: "IPWhois", CountryCode: "HK"},
				{Source: "ipinfo", Label: "IPinfo", CountryCode: "HK"},
				{Source: "ipsb", Label: "IP.SB", CountryCode: "HK"},
				{Source: "rdap", Label: "RIR · RIPE", CountryCode: "GB", RIR: "RIPE"},
			},
			LatencyMs: 289,
			CheckedAt: now,
		},
		{
			Input: netcheck.IPAuditInput{
				ID:            "demo-5",
				Kind:          netcheck.IPAuditKindIP,
				DisplayTarget: "116.231.42.88",
				Target:        "116.231.42.88",
				Label:         "Shanghai-CT",
			},
			Status:           netcheck.CNSendNativeCN,
			ReasonCode:       "native_cn_ip",
			LiveMode:         false,
			ResolvedIP:       "116.231.42.88",
			ConsensusCountry: "CN",
			RIR:              "APNIC",
			RIRCountry:       "CN",
			City:             "Shanghai",
			ASN:              "AS4812",
			Org:              "China Telecom Shanghai",
			RouteTag:         "CT 163",
			NetworkType:      "residential",
			Sources: []netcheck.GeoSourceVerdict{
				{Source: "ipwhois", Label: "IPWhois", CountryCode: "CN"},
				{Source: "ipinfo", Label: "IPinfo", CountryCode: "CN"},
				{Source: "ipsb", Label: "IP.SB", CountryCode: "CN"},
				{Source: "rdap", Label: "RIR · APNIC", CountryCode: "CN", RIR: "APNIC"},
			},
			LatencyMs: 210,
			CheckedAt: now,
		},
	}
	st.ResultsRev.Bump()
}

func localizedCNSendStatus(status netcheck.CNSendStatus) string {
	switch status {
	case netcheck.CNSendPending:
		return i18n.T("t_netip_status_pending")
	case netcheck.CNSendRunning:
		return i18n.T("t_netip_status_running")
	case netcheck.CNSendConfirmed:
		return i18n.T("t_netip_status_sent_cn")
	case netcheck.CNSendSuspected:
		return i18n.T("t_netip_status_suspected_cn")
	case netcheck.CNSendGeoCN:
		return i18n.T("t_netip_status_geo_cn")
	case netcheck.CNSendBroadcast:
		return i18n.T("t_netip_status_broadcast")
	case netcheck.CNSendClean:
		return i18n.T("t_netip_status_clean")
	case netcheck.CNSendNativeCN:
		return i18n.T("t_netip_status_native_cn")
	case netcheck.CNSendPrivate:
		return i18n.T("t_netip_status_private")
	default:
		return i18n.T("t_netip_status_unverified")
	}
}

func localizedCNSendReason(code string) string {
	switch code {
	case "google_cn_on_overseas_ip":
		return i18n.T("t_netip_reason_google_cn")
	case "channel_google_cn_unproven_exit":
		return i18n.T("t_netip_reason_channel_cn")
	case "google_youtube_cn_conflict":
		return i18n.T("t_netip_reason_google_yt_conflict")
	case "route_split_detected":
		return i18n.T("t_netip_reason_route_split")
	case "split_exit_detected":
		return i18n.T("t_netip_reason_split_exit")
	case "exit_ip_unavailable":
		return i18n.T("t_netip_reason_exit_ip_missing")
	case "single_source_only":
		return i18n.T("t_netip_reason_single_source")
	case "youtube_premium_cn_blocked":
		return i18n.T("t_netip_reason_yt_blocked")
	case "geo_db_cn_conflict":
		return i18n.T("t_netip_reason_geo_cn")
	case "geo_db_cn_google_ok":
		return i18n.T("t_netip_reason_geo_cn_google_ok")
	case "rir_broadcast_drift":
		return i18n.T("t_netip_reason_rir_broadcast")
	case "geo_country_mismatch":
		return i18n.T("t_netip_reason_geo_mismatch")
	case "google_region_drift":
		return i18n.T("t_netip_reason_google_drift")
	case "live_google_clean":
		return i18n.T("t_netip_reason_live_clean")
	case "channel_google_clean":
		return i18n.T("t_netip_reason_channel_clean")
	case "geo_consensus_overseas":
		return i18n.T("t_netip_reason_geo_clean")
	case "native_cn_ip":
		return i18n.T("t_netip_reason_native_cn")
	case "private_ip":
		return i18n.T("t_netip_reason_private")
	case "google_captcha":
		return i18n.T("t_netip_reason_captcha")
	case "google_probe_unavailable":
		return i18n.T("t_netip_reason_google_unavail")
	case "dns_failed":
		return i18n.T("t_netip_reason_dns_failed")
	case "proxy_invalid":
		return i18n.T("t_netip_reason_proxy_invalid")
	case "proxy_unreachable":
		return i18n.T("t_netip_reason_proxy_unreachable")
	case "canceled":
		return i18n.T("t_netip_reason_canceled")
	default:
		return i18n.T("t_netip_reason_unverified")
	}
}

func formatAuditRowDisplayIP(raw string, privacy bool) string {
	ipStr := netcheck.SanitizeAuditURL(strings.TrimSpace(raw))
	if ipStr == "" {
		return ""
	}
	if !privacy {
		return ipStr
	}
	if net.ParseIP(ipStr) != nil {
		return netcheck.MaskIPPrivacy(ipStr)
	}
	return netcheck.MaskIPsInText(maskTextIfIP(ipStr, true))
}

func formatAuditRowLabel(raw string, privacy bool) string {
	clean := netcheck.SanitizeAuditLabel(raw)
	if privacy {
		clean = netcheck.MaskIPsInText(clean)
	}
	return clean
}
