package ui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/ui"
)

const (
	netTabDiag    = 0
	netTabMap     = 1
	netTabSpeed   = 2
	netTabPorts   = 3
	netTabHosts   = 4
	netTabTools   = 5
	netTabIPAudit = 6
)

type netSummaryCacheKey struct {
	rev            uint64
	resultsLen     int
	finishedNs     int64
	effectiveProxy string
	proxySource    string
	total          int
	reachable      int
	failed         int
	pending        int
	locale         string
}

type netFilteredCacheKey struct {
	rev          uint64
	resultsLen   int
	finishedNs   int64
	catFilter    string
	statusFilter string
	query        string
	locale       string
}

// Module 是「网络检查、链路地图、带宽测速与系统网络工具」垂直业务积木的独立 UI 入口。
type Module struct {
	host host.HostContext

	// 顶部子页签：0=连通性诊断, 1=链路地图, 2=带宽测速, 3=端口与进程, 4=Hosts方案, 5=系统代理与工具箱, 6=IP送中体检
	netTab int

	// 连通性诊断状态
	netMode           netcheck.ProxyMode
	netCustomProxy    string
	netCatFilter      string // all | domestic | global | registry | ai_api | agent_site | custom
	netStatusFilter   string // all | fail | ok
	netCustomURL      string
	netCustomResult   *netcheck.ProbeResult
	netCustomRunning  bool
	netCustomSeq      uint64
	netRunning        bool
	netDone           int
	netTotal          int
	netCurrentLabel   string
	netRunSeq         uint64
	netTargetProbes   uistore.KeyedLatestRunner[string]
	netLiveChecked    bool
	netSnapshotCached bool
	netSnapshotAt     time.Time
	netReport         netcheck.CheckReport
	netReportRev      uistore.Revision
	netResultIdxRev   uint64
	netResultIdx      map[string]int
	netSummaryMemo    uistore.Memo[netSummaryCacheKey, netcheck.CheckSummary]
	netFilteredMemo   uistore.Memo[netFilteredCacheKey, []netcheck.ProbeResult]
	netAgentResults   map[string]netcheck.ProbeResult
	netCancel         context.CancelFunc
	netCancelSeq      uint64
	netCancelMu       sync.Mutex
	netCheckRunner    func(context.Context, []netcheck.ProbeTarget, netcheck.Options, func(netcheck.ProgressEvent)) netcheck.CheckReport

	// 全球链路地图、路由追踪 MTR、本机实时外连与出口体检状态
	mapWS            *routeMapState
	routeTraceRunner func(context.Context, netcheck.RouteTraceOptions, *netcheck.GeoResolver, func(netcheck.RouteTraceSession)) netcheck.RouteTraceSession
	exitAuditRunner  func(context.Context, netcheck.ExitAuditOptions, *netcheck.GeoResolver) netcheck.ExitAuditReport
	liveConnsLister  func(context.Context, bool) ([]sysnet.ActiveConnection, error)

	// 多线程带宽测速状态
	speedWS speedTestState

	// 系统网络工具状态（端口进程 / Hosts / WinINet代理 / DNS / TCPing / TLS / 网卡）
	sysNetUI *sysNetUIState

	// IP 送中识别与批量归属体检状态
	ipAuditUI           *ipAuditUIState
	ipAuditBatchRunner  func(context.Context, []netcheck.IPAuditInput, netcheck.IPAuditOptions, func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult
	ipAuditSingleRunner func(context.Context, netcheck.IPAuditInput, netcheck.IPAuditOptions) netcheck.IPAuditResult

	// 自动代理模式最新观测快照（仅在交互动作或后台回调刷新，Render 零系统调用）
	autoProxyKnown        bool
	autoProxyNeedsRecheck bool
	lastAutoProxy         string
	autoProxyKey       string
	autoObservationSeq atomic.Uint64
	autoAppliedSeq     uint64
	netExitKey         string
	autoProxyResolver  func() (proxyURL, source, noProxy, sysOverride string, err error)

	// 跨线程只读原子节拍守卫状态（供后台定时器协程安全调用 NeedsUITick 实现静置 0Hz 唤醒）
	enterSeq              atomic.Uint64
	tickDemo              atomic.Bool
	tickActiveNetwork     atomic.Bool
	tickNetTab            atomic.Int32
	tickActiveProbe       atomic.Bool
	tickMapAnimActive     atomic.Bool
	tickMapLiveAuto       atomic.Bool
	tickMapLiveLastNano   atomic.Int64
	tickPortsPerfReady    atomic.Bool
	tickPortsPerfLastNano atomic.Int64
	tickNeedFast          atomic.Bool

	// MyGo 1.0 细粒度响应式子域修订号（严格替代粗粒度全局 UIRev）
	tabRev     uikit.Rev
	probeRev   uikit.Rev
	speedRev   uikit.Rev
	mapRev     uikit.Rev
	sysnetRev  uikit.Rev
	ipAuditRev uikit.Rev

	// 只通知使用同一图标的可见行。
	readyFavicons *ui.Set[uikit.SiteFaviconRequest]

	// 事件总线退订句柄
	unsubLocale    func()
	unsubIPPrivacy func()
}

func (m *Module) bumpAllRevs() {
	m.tabRev.Bump()
	m.probeRev.Bump()
	m.speedRev.Bump()
	m.mapRev.Bump()
	m.sysnetRev.Bump()
	m.ipAuditRev.Bump()
}

var (
	_ host.Feature          = (*Module)(nil)
	_ host.LifecycleHook    = (*Module)(nil)
	_ host.BackgroundTicker = (*Module)(nil)
	_ host.TickNeedChecker  = (*Module)(nil)
	_ host.CommandProvider  = (*Module)(nil)
	_ host.RouteReceiver    = (*Module)(nil)
	_ host.DemoLoader       = (*Module)(nil)
	_ host.NetworkProbePort = (*Module)(nil)
)

// New 创建网络诊断与工具箱垂直业务积木实例。
func New() *Module {
	return &Module{
		netMode:         netcheck.ProxyAuto,
		netCatFilter:    "all",
		netStatusFilter: "all",
		netAgentResults: map[string]netcheck.ProbeResult{},
		speedWS:         defaultSpeedTestState(),
	}
}

// ID 返回模块全局唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleNetwork
}

// Meta 返回侧栏导航轨展示与动态状态指示器元数据。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleNetwork,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_network",
		DescKey:      "t_nav_module_network_desc",
		Icon:         uikit.IconNetwork,
		ShortcutHint: "Ctrl+Shift+N",
		Loading: func() bool {
			mapBusy := m.mapWS != nil && (m.mapWS.TraceRunning || m.mapWS.ExitAuditRunning)
			ipBusy := m.ipAuditUI != nil && (m.ipAuditUI.Running || m.ipAuditUI.hasActiveSingles())
			return m.netRunning || m.speedWS.Running || mapBusy || ipBusy
		},
		AccentDot: func() bool {
			return m.netReport.Summary.Total > 0 && m.netReport.Summary.Pending == 0 && m.netReport.Summary.Failed == 0
		},
		Badge: func() string {
			return m.networkModuleBadge()
		},
	}
}

// Init 绑定宿主上下文、注册 NetworkProbePort 跨模块窄端口并恢复持久化缓存快照与测速历史。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if m.netAgentResults == nil {
		m.netAgentResults = map[string]netcheck.ProbeResult{}
	}
	if m.netMode == "" {
		m.netMode = netcheck.ProxyAuto
	}
	if m.netCatFilter == "" {
		m.netCatFilter = "all"
	}
	if m.netStatusFilter == "" {
		m.netStatusFilter = "all"
	}
	if m.speedWS.NodeID == "" {
		m.speedWS = defaultSpeedTestState()
	}

	if h != nil {
		host.ProvideService[host.NetworkProbePort](h, m)
		m.ensureSysNetUI()
		m.ensureRouteMapUI()
		lastPrivacy := m.privacyMask()
		m.unsubIPPrivacy = uistore.Subscribe(h.Events(), func(ev host.ConfigChangedEvent) {
			curPrivacy := m.privacyMask()
			if curPrivacy && m.ipAuditUI.clearImportedInput() || curPrivacy != lastPrivacy || ev.Reason == "privacy_mask" {
				lastPrivacy = curPrivacy
				m.bumpAllRevs()
			}
		})
		m.unsubLocale = uistore.Subscribe(h.Events(), func(_ host.LocaleChangedEvent) {
			if m.isDemo() {
				m.RefreshDemoLocalizedData()
				return
			}
			if len(m.netReport.Results) > 0 {
				m.netReport.Summary = netcheck.BuildSummary(m.netReport.Results, m.netReport.EffectiveProxy, m.netReport.ProxySource)
				m.netReportRev.Bump()
			}
			m.bumpAllRevs()
			uikit.BumpChrome()
		})
		if h.IsDemo() {
			m.LoadDemoData()
		} else {
			m.loadNetworkSnapshotFromHub()
			m.loadSpeedHistoryFromHub()
		}
	}
	m.syncTickNeedFlags()
	return nil
}

// Render 渲染网络检查、带宽测速与系统网络工具箱主视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderNetworkModule(p)
	m.syncTickNeedFlags()
}

// OnEnter 在切入本模块时按需触发实时网络探测或懒加载当前子页签数据。
// 真实桌面环境下避让 140ms 切页淡入动效后再启动后台代理观测与探测，消除切入瞬间的首帧掉帧感。
func (m *Module) OnEnter() {
	if m.host != nil && !m.isNetworkVisible() {
		m.tickActiveNetwork.Store(false)
		return
	}
	m.tickActiveNetwork.Store(true)
	seq := m.enterSeq.Add(1)
	startWork := func() {
		if m.netMode == netcheck.ProxyAuto {
			m.refreshAutoProxySnapshotAsync()
			m.flushAutoProxyRecheck()
		}
		m.EnsureChecked()
		m.EnsureExitAuditLoaded(false)
		switch m.netTab {
		case netTabMap:
			ms := m.ensureRouteMapUI()
			if ms.Mode == mapModeTopology {
				m.EnsureTopoGeoEnriched(false)
			} else if ms.Mode == mapModeConnections {
				m.RefreshLiveConnectionsAsync(false)
			}
		case netTabPorts:
			m.ensureSysNetPortsLoaded(false)
		case netTabHosts:
			m.ensureSysNetHostsLoaded(false)
		case netTabTools:
			m.ensureSysNetToolsLoaded(false)
		}
		m.syncTickNeedFlags()
	}
	if m.disableDesktop() || m.isDemo() {
		startWork()
		return
	}
	m.syncTickNeedFlags()
	time.AfterFunc(160*time.Millisecond, func() {
		if m.enterSeq.Load() != seq || !m.tickActiveNetwork.Load() {
			return
		}
		m.updateUI(func() {
			if m.enterSeq.Load() != seq || !m.tickActiveNetwork.Load() || (m.host != nil && !m.isNetworkVisible()) {
				uikit.MarkScopedUpdate()
				return
			}
			startWork()
		})
	})
}

// OnLeave 在切出本模块时回写 Hosts 编辑器草稿，并立即停止持续追踪/MTR 与实时外连后台采样。
func (m *Module) OnLeave() {
	m.enterSeq.Add(1)
	m.tickActiveNetwork.Store(false)
	m.stopRouteMapBackgroundWork()
	if m.sysNetUI != nil {
		m.sysNetUI.syncHostsEditorBufferBack()
	}
	m.syncTickNeedFlags()
}

// BeforeQuit 网络模块无阻塞退出项。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown 有序取消全部在途网络探测、链路追踪、带宽测速、IP 体检与系统网络后台任务并退订总线事件。
func (m *Module) Shutdown(_ context.Context) error {
	m.tickActiveNetwork.Store(false)
	m.enterSeq.Add(1)
	m.cancelDiagnosticContext()
	m.cancelRouteMapRunners()
	m.CancelSpeedTest()
	m.cancelIPAuditRunners()
	m.cancelSysNetRunners()
	if m.unsubIPPrivacy != nil {
		m.unsubIPPrivacy()
		m.unsubIPPrivacy = nil
	}
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	m.syncTickNeedFlags()
	return nil
}

func (m *Module) isNetworkVisible() bool {
	return m.host != nil && m.host.ActiveModule() == host.ModuleNetwork && m.cfg().NormalizedSidebarMode() != "workspace"
}

// syncTickNeedFlags 将 UI 线程状态同步到并发安全的原子标志，供后台定时协程调用 NeedsUITick 时零锁无竞态判定。
func (m *Module) syncTickNeedFlags() {
	if m == nil {
		return
	}
	demo := m.isDemo()
	m.tickDemo.Store(demo)
	activeNet := m.tickActiveNetwork.Load()
	if m.host != nil {
		activeNet = m.isNetworkVisible()
		m.tickActiveNetwork.Store(activeNet)
	}
	m.tickNetTab.Store(int32(m.netTab))

	ms := m.mapWS
	st := m.sysNetUI
	activeProbe := m.netCustomRunning || m.speedWS.Running
	if ms != nil && ms.TraceRunning {
		activeProbe = true
	}
	if st != nil && (st.PingRunning || st.TraceRunning || st.TCPingRunning) {
		activeProbe = true
	}
	m.tickActiveProbe.Store(activeProbe)

	mapAnimActive := m.netTab == netTabMap && ms != nil && !ms.AnimPaused && ms.lastSceneArcCount > 0
	m.tickMapAnimActive.Store(mapAnimActive)

	mapLiveAuto := ms != nil && ms.Mode == mapModeConnections && ms.LiveAutoRefresh && !ms.LiveScanning
	m.tickMapLiveAuto.Store(mapLiveAuto)
	if ms != nil && !ms.LiveLastAt.IsZero() {
		m.tickMapLiveLastNano.Store(ms.LiveLastAt.UnixNano())
	} else {
		m.tickMapLiveLastNano.Store(0)
	}

	portsReady := st != nil && st.PortsLoaded && !st.PortsScanning && !st.PerfRefreshing
	m.tickPortsPerfReady.Store(portsReady)
	if st != nil && !st.LastPerfRefresh.IsZero() {
		m.tickPortsPerfLastNano.Store(st.LastPerfRefresh.UnixNano())
	} else {
		m.tickPortsPerfLastNano.Store(0)
	}

	needFast := !demo && activeNet && (activeProbe || mapAnimActive ||
		(m.netTab == netTabMap && mapLiveAuto) ||
		(m.netTab == netTabPorts && portsReady))
	if wasFast := m.tickNeedFast.Swap(needFast); !wasFast && needFast {
		if w, ok := m.host.(interface{ WakeScheduler() }); ok {
			w.WakeScheduler()
		}
	}
}

// NeedsUITick 实现 host.TickNeedChecker，使闲置的网络页面达到 0Hz 唤醒，
// 仅在活跃探针（Ping/Traceroute/测速/网络检测）、持续监控到点（实时外连 3s / 进程遥测 10s）或活跃地图流光动画期间唤醒。
func (m *Module) NeedsUITick(now time.Time, _ uint64) bool {
	if m == nil || m.tickDemo.Load() {
		return false
	}
	if !m.tickActiveNetwork.Load() {
		return false
	}
	if m.tickActiveProbe.Load() || m.tickMapAnimActive.Load() {
		return true
	}
	switch int(m.tickNetTab.Load()) {
	case netTabMap:
		if !m.tickMapLiveAuto.Load() {
			return false
		}
		lastNano := m.tickMapLiveLastNano.Load()
		return lastNano == 0 || now.Sub(time.Unix(0, lastNano)) >= 3*time.Second
	case netTabPorts:
		if !m.tickPortsPerfReady.Load() {
			return false
		}
		lastNano := m.tickPortsPerfLastNano.Load()
		return lastNano == 0 || now.Sub(time.Unix(0, lastNano)) >= 10*time.Second
	default:
		return false
	}
}

// probeResultByID 按目标 ID O(1) 检索当前最新探测结果（随 netReportRev 惰性重建哈希索引），供虚拟化列表单行增量刷新复用。
func (m *Module) probeResultByID(id string) (netcheck.ProbeResult, bool) {
	rev := m.netReportRev.Value()
	if m.netResultIdx == nil || m.netResultIdxRev != rev || len(m.netResultIdx) != len(m.netReport.Results) {
		idx := make(map[string]int, len(m.netReport.Results))
		for i, r := range m.netReport.Results {
			idx[r.Target.ID] = i
		}
		m.netResultIdx = idx
		m.netResultIdxRev = rev
	}
	if i, ok := m.netResultIdx[id]; ok && i >= 0 && i < len(m.netReport.Results) && m.netReport.Results[i].Target.ID == id {
		return m.netReport.Results[i], true
	}
	return netcheck.ProbeResult{}, false
}

// localizedReportSummary 按 (report revision + summary metrics + locale) 缓存 LocalizedSummary，避免每帧全量重算。
func (m *Module) localizedReportSummary(rep netcheck.CheckReport) netcheck.CheckSummary {
	key := netSummaryCacheKey{
		rev:            m.netReportRev.Value(),
		resultsLen:     len(rep.Results),
		finishedNs:     rep.FinishedAt.UnixNano(),
		effectiveProxy: rep.EffectiveProxy,
		proxySource:    rep.ProxySource,
		total:          rep.Summary.Total,
		reachable:      rep.Summary.Reachable,
		failed:         rep.Summary.Failed,
		pending:        rep.Summary.Pending,
		locale:         i18n.Active(),
	}
	return m.netSummaryMemo.Get(key, func() netcheck.CheckSummary {
		return netcheck.LocalizedSummary(rep)
	})
}

// filteredOrderedResults 按 (report revision + filters + query + locale) 缓存筛选与排序后的结果切片。
func (m *Module) filteredOrderedResults(rep netcheck.CheckReport, q string) []netcheck.ProbeResult {
	key := netFilteredCacheKey{
		rev:          m.netReportRev.Value(),
		resultsLen:   len(rep.Results),
		finishedNs:   rep.FinishedAt.UnixNano(),
		catFilter:    m.netCatFilter,
		statusFilter: m.netStatusFilter,
		query:        q,
		locale:       m.effectiveLocale(),
	}
	return m.netFilteredMemo.Get(key, func() []netcheck.ProbeResult {
		cats := m.orderedNetworkCategories()
		rawFiltered := make([]netcheck.ProbeResult, 0, len(rep.Results))
		for _, item := range rep.Results {
			if m.netCatFilter != "all" && string(item.Target.Category) != m.netCatFilter {
				continue
			}
			switch m.netStatusFilter {
			case "fail":
				if item.Reachable || item.Status == netcheck.StatusPending || item.Status == netcheck.StatusRunning {
					continue
				}
			case "ok":
				if !item.Reachable {
					continue
				}
			}
			if q != "" {
				tName := networkTargetName(item.Target)
				tDesc := networkTargetDesc(item.Target)
				catLbl := networkCategoryLabel(item.Target.Category)
				locStatus := netcheck.LocalizedResultStatus(item)
				locErrKind := netcheck.LocalizedResultErrorKind(item)
				hay := strings.ToLower(tName + " " + tDesc + " " + item.Target.Name + " " + item.Target.Description + " " +
					item.Target.URL + " " + item.Target.AgentID + " " + locStatus + " " + locErrKind + " " +
					item.ResolvedIP + " " + catLbl + " " + netcheck.CategoryLabel(item.Target.Category))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			rawFiltered = append(rawFiltered, item)
		}

		filtered := make([]netcheck.ProbeResult, 0, len(rawFiltered))
		for _, item := range rawFiltered {
			if item.Target.Category == netcheck.CatCustom {
				filtered = append(filtered, item)
			}
		}
		seenCat := make(map[netcheck.Category]bool, len(cats)+1)
		seenCat[netcheck.CatCustom] = true
		for _, cat := range cats {
			seenCat[cat] = true
			for _, item := range rawFiltered {
				if item.Target.Category == cat {
					filtered = append(filtered, item)
				}
			}
		}
		for _, item := range rawFiltered {
			if !seenCat[item.Target.Category] {
				filtered = append(filtered, item)
			}
		}
		return filtered
	})
}

// OnTick 在「端口与进程」页签活跃时低频刷新本机遥测，或在「链路地图-本机实时连接」活跃时每 3 秒增量刷新外连。
func (m *Module) OnTick(now time.Time, _ int) {
	defer m.syncTickNeedFlags()
	uikit.MarkScopedUpdate()
	if m.host == nil || m.isDemo() {
		return
	}
	if !m.isNetworkVisible() {
		return
	}
	switch m.netTab {
	case netTabMap:
		ms := m.mapWS
		if ms == nil || ms.Mode != mapModeConnections || !ms.LiveAutoRefresh || ms.LiveScanning {
			return
		}
		if !ms.LiveLastAt.IsZero() && now.Sub(ms.LiveLastAt) < 3*time.Second {
			return
		}
		m.RefreshLiveConnectionsAsync(true)
	case netTabPorts:
		st := m.sysNetUI
		if st == nil || !st.PortsLoaded || st.PortsScanning || st.PerfRefreshing {
			return
		}
		if !st.LastPerfRefresh.IsZero() && now.Sub(st.LastPerfRefresh) < 10*time.Second {
			return
		}
		m.refreshSysNetPerfAsync(now)
	}
}

// OnNavigate 接收跨模块路由参数（支持子页签整数索引 0..6 或语义名称）。
func (m *Module) OnNavigate(payload any) {
	switch v := payload.(type) {
	case int:
		if v >= netTabDiag && v <= netTabIPAudit {
			m.setActiveTab(v)
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "diag", "connectivity", "0":
			m.setActiveTab(netTabDiag)
		case "agent_site":
			m.netCatFilter = string(netcheck.CatAgentSite)
			m.probeRev.Bump()
			m.setActiveTab(netTabDiag)
		case "map", "route", "traceroute", "mtr", "1":
			m.setActiveTab(netTabMap)
		case "speed", "speedtest", "2":
			m.setActiveTab(netTabSpeed)
		case "ports", "processes", "3":
			m.setActiveTab(netTabPorts)
		case "hosts", "4":
			m.setActiveTab(netTabHosts)
		case "tools", "proxy", "5":
			m.setActiveTab(netTabTools)
		case "ip", "ip_audit", "cn_send", "cnsend", "6":
			m.setActiveTab(netTabIPAudit)
		}
	}
}

func (m *Module) setActiveTab(tab int) *netcheck.AutoProxySnapshot {
	var auto *netcheck.AutoProxySnapshot
	if tab == netTabIPAudit {
		auto = m.refreshAutoProxySnapshot()
	} else if m.netMode == netcheck.ProxyAuto && (tab == netTabDiag || tab == netTabMap) {
		m.refreshAutoProxySnapshotAsync()
	}
	prevTab := m.netTab
	if prevTab == netTabMap && tab != netTabMap {
		m.stopRouteMapBackgroundWork()
	}
	m.netTab = tab
	switch tab {
	case netTabDiag:
		m.EnsureChecked()
		m.EnsureExitAuditLoaded(false)
	case netTabMap:
		m.EnsureExitAuditLoaded(false)
		ms := m.ensureRouteMapUI()
		if ms.Mode == mapModeTopology {
			m.EnsureChecked()
			m.EnsureTopoGeoEnriched(false)
		} else if ms.Mode == mapModeConnections {
			m.RefreshLiveConnectionsAsync(false)
		}
	case netTabPorts:
		m.ensureSysNetPortsLoaded(false)
	case netTabHosts:
		m.ensureSysNetHostsLoaded(false)
	case netTabTools:
		m.ensureSysNetToolsLoaded(false)
	}
	m.syncTickNeedFlags()
	m.tabRev.Bump()
	return auto
}

// Commands 向全局命令面板贡献网络诊断、测速与系统网络工具快捷命令。
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_palette_cat_action")
	badge := i18n.T("t_nav_module_network")
	return []host.CommandAction{
		{
			ID:       "network.run_all",
			Category: cat,
			Title:    i18n.T("t_network_btn_run_all"),
			Subtitle: i18n.T("t_nav_module_network_desc"),
			Badge:    badge,
			Keywords: "network check probe connectivity api agent sites ping",
			Icon:     uikit.IconNetwork,
			Priority: 70,
			Execute: func() {
				m.setActiveTab(netTabDiag)
				m.navigateSelf()
				m.RunNetworkCheckAsync(false, true)
			},
		},
		{
			ID:       "network.ip_audit",
			Category: cat,
			Title:    i18n.T("t_network_tab_ip_audit"),
			Subtitle: i18n.T("t_netip_cmd_subtitle"),
			Badge:    badge,
			Keywords: "ip audit cn send google youtube region geoip rir rdap batch proxy",
			Icon:     uikit.IconShield,
			Priority: 69,
			Execute: func() {
				m.setActiveTab(netTabIPAudit)
				m.navigateSelf()
			},
		},
		{
			ID:       "network.open_map",
			Category: cat,
			Title:    i18n.T("t_network_tab_map"),
			Subtitle: i18n.T("t_netmap_title"),
			Badge:    badge,
			Keywords: "map geo route traceroute mtr packet hop topology connections",
			Icon:     uikit.IconGlobe,
			Priority: 68,
			Execute: func() {
				m.setActiveTab(netTabMap)
				m.navigateSelf()
			},
		},
		{
			ID:       "network.exit_audit",
			Category: cat,
			Title:    i18n.T("t_netexit_title"),
			Subtitle: i18n.T("t_netexit_subtitle"),
			Badge:    badge,
			Keywords: "exit ip ipv6 dns leak tun fakeip openai claude gemini unlock region",
			Icon:     uikit.IconShield,
			Priority: 67,
			Execute: func() {
				m.setActiveTab(netTabDiag)
				m.navigateSelf()
				m.ensureRouteMapUI().ExitAuditExpanded = true
				m.RefreshExitAuditAsync()
			},
		},
		{
			ID:       "network.run_agents",
			Category: cat,
			Title:    i18n.T("t_network_btn_run_agents"),
			Subtitle: i18n.T("t_network_diag_title"),
			Badge:    badge,
			Keywords: "network agents official sites probe check",
			Icon:     uikit.IconGlobe,
			Priority: 66,
			Execute: func() {
				m.setActiveTab(netTabDiag)
				m.navigateSelf()
				m.RunNetworkCheckAsync(true, true)
			},
		},
		{
			ID:       "network.speedtest_start",
			Category: cat,
			Title:    i18n.T("t_network_tab_speed"),
			Subtitle: i18n.T("t_speedtest_cockpit_title"),
			Badge:    badge,
			Keywords: "speedtest bandwidth download upload cloudflare throughput",
			Icon:     uikit.IconBolt,
			Priority: 65,
			Execute: func() {
				m.setActiveTab(netTabSpeed)
				m.navigateSelf()
				m.StartSpeedTestAsync()
			},
		},
		{
			ID:       "network.speedtest_dual",
			Category: cat,
			Title:    i18n.T("t_speedtest_btn_dual"),
			Subtitle: i18n.T("t_speedtest_dual_title"),
			Badge:    badge,
			Keywords: "speedtest dual direct proxy compare",
			Icon:     uikit.IconSwitch,
			Priority: 64,
			Execute: func() {
				m.setActiveTab(netTabSpeed)
				m.navigateSelf()
				m.StartDualSpeedTestAsync()
			},
		},
		{
			ID:       "network.open_ports",
			Category: cat,
			Title:    i18n.T("t_sysnet_tab_ports"),
			Subtitle: i18n.T("t_sysnet_perf_dev_procs"),
			Badge:    badge,
			Keywords: "ports listening process kill pid wsl tcp",
			Icon:     uikit.IconMonitor,
			Priority: 62,
			Execute: func() {
				m.setActiveTab(netTabPorts)
				m.navigateSelf()
			},
		},
		{
			ID:       "network.open_hosts",
			Category: cat,
			Title:    i18n.T("t_sysnet_tab_hosts"),
			Subtitle: i18n.T("t_sysnet_hosts_title"),
			Badge:    badge,
			Keywords: "hosts profiles dns override system",
			Icon:     uikit.IconFile,
			Priority: 61,
			Execute: func() {
				m.setActiveTab(netTabHosts)
				m.navigateSelf()
			},
		},
		{
			ID:       "network.open_tools",
			Category: cat,
			Title:    i18n.T("t_sysnet_tab_proxy_tools"),
			Subtitle: i18n.T("t_sysnet_proxy_title"),
			Badge:    badge,
			Keywords: "wininet system proxy dns tcping tls certificate adapters",
			Icon:     uikit.IconSliders,
			Priority: 60,
			Execute: func() {
				m.setActiveTab(netTabTools)
				m.navigateSelf()
			},
		},
		{
			ID:       "network.flush_dns",
			Category: cat,
			Title:    i18n.T("t_sysnet_hosts_btn_flush_dns"),
			Subtitle: i18n.T("t_sysnet_hosts_title"),
			Badge:    badge,
			Keywords: "flush dns cache ipconfig",
			Icon:     uikit.IconBolt,
			Priority: 58,
			Execute: func() {
				m.flushSystemDNSAsync()
			},
		},
	}
}

// LoadDemoData 载入覆盖连通性诊断、IP 体检、全球链路地图、带宽测速与系统网络工具的演示数据。
func (m *Module) LoadDemoData() {
	m.seedDemoNetwork()
	m.seedDemoRouteMap()
	m.seedDemoIPAudit()
	m.seedDemoSpeedTest()
	st := m.ensureSysNetUI()
	m.seedDemoSysNetPorts(st)
	m.seedDemoSysNetHosts(st)
	m.seedDemoSysNetTools(st)
	m.publishProbeUpdated()
	m.bumpAllRevs()
}

// RefreshDemoLocalizedData 在语言热切换时重新本地化演示模式的网络诊断、IP 体检、链路地图与测速文案。
func (m *Module) RefreshDemoLocalizedData() {
	m.seedDemoNetwork()
	m.seedDemoRouteMap()
	m.seedDemoIPAudit()
	m.seedDemoSpeedTest()
	m.publishProbeUpdated()
	m.bumpAllRevs()
}

// --- host.NetworkProbePort 跨模块窄端口实现 ---

// AgentProbeResults 返回全部已探测 Agent 官网的轻量只读连通性快照。
func (m *Module) AgentProbeResults() map[string]host.NetProbeInfo {
	out := make(map[string]host.NetProbeInfo, len(m.netAgentResults))
	for k, r := range m.netAgentResults {
		out[k] = host.NetProbeInfo{
			TargetID:  r.Target.ID,
			URL:       r.Target.URL,
			OK:        r.Status == netcheck.StatusOK || r.Status == netcheck.StatusAuthOK,
			LatencyMs: r.TotalMs,
			Status:    r.StatusCode,
			ErrorCode: r.ErrorCode,
			CheckedAt: r.CheckedAt,
		}
	}
	return out
}

// Summary 返回当前网络诊断结果的总数、进行中数与失败数摘要。
func (m *Module) Summary() (total, pending, failed int) {
	s := m.netReport.Summary
	return s.Total, s.Pending, s.Failed
}

// EnsureChecked 按需触发首次实时网络诊断（演示态或已完成过实时探测时幂等跳过）。
func (m *Module) EnsureChecked() {
	m.ensureNetworkChecked()
}

// publishProbeUpdated 在网络探测状态刷新时通过事件总线通知底部状态栏及其他业务模块。
func (m *Module) publishProbeUpdated() {
	uikit.BumpChrome()
	if m.host == nil {
		return
	}
	s := m.netReport.Summary
	uistore.Publish(m.host.Events(), host.NetworkProbeUpdatedEvent{
		Total:  s.Total,
		Failed: s.Failed,
	})
}

// --- 宿主上下文安全便捷包装 ---

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
}

func (m *Module) dataDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.DataDir()
}

func (m *Module) snapDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.SnapDir()
}

func (m *Module) hub() *storage.Hub {
	if m.host == nil {
		return nil
	}
	return m.host.Hub()
}

func (m *Module) cfg() appcfg.Config {
	if m.host == nil {
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Module) effectiveLocale() string {
	if m.host != nil {
		if loc := m.host.EffectiveLocale(); loc != "" {
			return loc
		}
	}
	return i18n.Active()
}

func (m *Module) effectiveTimeLocation() *time.Location {
	return m.cfg().EffectiveLocation()
}

func (m *Module) kvLabelWidth(cjkW, nonCJKW float32) float32 {
	return uikit.KVLabelWidth(m.effectiveLocale(), cjkW, nonCJKW)
}

func (m *Module) formatShortTime(ms int64) string {
	return uikit.FormatShortTime(ms, m.effectiveTimeLocation())
}

func (m *Module) privacyMask() bool {
	return m.cfg().PrivacyMask
}

func (m *Module) togglePrivacyMask() {
	host.TogglePrivacyMask(m.host)
}

func (m *Module) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

func (m *Module) maskIP(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskIP(raw)
}

func (m *Module) maskCIDR(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	if ip, prefix, ok := strings.Cut(strings.TrimSpace(raw), "/"); ok {
		return privacy.MaskIP(ip) + "/" + prefix
	}
	return privacy.MaskIP(raw)
}

func (m *Module) maskMAC(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	s := strings.TrimSpace(raw)
	if len(s) < 8 {
		return privacy.MaskPlaceholder
	}
	sep := ":"
	if strings.Contains(s, "-") {
		sep = "-"
	}
	parts := strings.Split(s, sep)
	if len(parts) == 6 {
		return parts[0] + sep + parts[1] + sep + "**" + sep + "**" + sep + "**" + sep + parts[5]
	}
	return privacy.MaskPlaceholder
}

func (m *Module) maskEndpoint(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskEndpoint(raw)
}

func (m *Module) maskReportText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskFreeText(privacy.MaskPath(netcheck.RedactTextForSnapshot(raw)))
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	fn()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host == nil {
		return
	}
	m.host.Toast(host.ToastSpec{
		Title:       title,
		Description: desc,
		Kind:        kind,
	})
}

func (m *Module) confirm(spec host.ConfirmSpec) {
	if m.host == nil {
		return
	}
	m.host.Confirm(spec)
}

func (m *Module) navigateSelf() {
	if m.host == nil {
		return
	}
	if m.host.ActiveModule() != host.ModuleNetwork {
		m.host.Navigate(host.ModuleNetwork, nil)
	}
}

func (m *Module) copyTextToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil && !m.host.DisableDesktop() {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.privacyMask() {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
	uikit.MarkScopedUpdate()
}

func normalizeProbeURLForPrivacy(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "://") || strings.HasPrefix(s, "/") || strings.ContainsAny(s, " \t\\") {
		return s, false
	}
	if strings.ContainsAny(s, "@/?#") {
		return "https://" + s, true
	}
	return s, false
}

func isPrivateProbeURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.ContainsAny(s, " \t\r\n\\@?#") {
		return true
	}
	norm, _ := normalizeProbeURLForPrivacy(s)
	return privacy.IsPrivateEndpoint(norm)
}

func (m *Module) displayProbeURL(raw string) string {
	if !m.privacyMask() {
		return netcheck.RedactEmbeddedCredentials(raw)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, " \t\r\n\\") {
		return privacy.MaskPlaceholder
	}
	sanitized := netcheck.RedactURLForSnapshot(s)
	norm, added := normalizeProbeURLForPrivacy(sanitized)
	masked := privacy.MaskEndpoint(norm)
	if added {
		masked = strings.TrimPrefix(masked, "https://")
	}
	if strings.Contains(masked, "://***") || masked == "***" {
		return privacy.MaskPlaceholder
	}
	return masked
}

func (m *Module) displayTargetName(t netcheck.ProbeTarget) string {
	name := networkTargetName(t)
	if m.privacyMask() && t.Category == netcheck.CatCustom {
		return m.displayProbeURL(name)
	}
	return name
}

func (m *Module) displayProbeErrorDetail(res netcheck.ProbeResult) string {
	detail := netcheck.LocalizedResultErrorDetail(res)
	if !m.privacyMask() || detail == "" {
		return detail
	}
	if res.Target.Category == netcheck.CatCustom {
		return firstNonEmpty(netcheck.LocalizedResultErrorKind(res), i18n.T("t_network_err_probe_failed"))
	}
	return privacy.MaskFreeText(netcheck.RedactTextForSnapshot(detail))
}

func (m *Module) displayInvalidProbeURLError(raw string, err error) string {
	if !m.privacyMask() {
		return i18n.FormatError(err)
	}
	var le *i18n.LocalizedError
	if errors.As(err, &le) && le != nil && le.Code == "t_err_net_invalid_url" {
		return i18n.Tf("t_err_net_invalid_url", i18n.Args{"url": privacy.MaskPlaceholder})
	}
	return privacy.MaskFreeText(netcheck.RedactTextForSnapshot(i18n.FormatError(err)))
}

func (m *Module) openExternalURL(title, rawURL string) {
	uikit.MarkScopedUpdate()
	if m.privacyMask() && isPrivateProbeURL(rawURL) {
		m.toast(i18n.T("t_privacy_toast_on_title"), i18n.T("t_privacy_toast_on_desc"), "info")
		return
	}
	safeURL := netcheck.RedactEmbeddedCredentials(rawURL)
	if m.isDemo() {
		m.toast(i18n.T("t_supported_toast_demo_mode"), title+": "+m.displayProbeURL(safeURL), "info")
		return
	}
	if err := registry.OpenURL(safeURL); err != nil {
		m.toast(i18n.T("t_supported_toast_open_url_failed"), i18n.FormatError(err), "error")
	}
}

var (
	netBuiltinURLsOnce sync.Once
	netBuiltinURLs     map[string]string
)

func netTargetFaviconRequest(target netcheck.ProbeTarget) uikit.SiteFaviconRequest {
	netBuiltinURLsOnce.Do(func() {
		netBuiltinURLs = make(map[string]string)
		for _, t := range netcheck.BuiltinCoreTargets() {
			netBuiltinURLs[t.ID] = t.URL
		}
	})
	if original, ok := netBuiltinURLs[target.ID]; ok && original == target.URL {
		return uikit.SiteFaviconRequest{
			Origin:          uikit.FaviconOrigin("https://" + uikit.NetTargetFaviconHost(target.ID, target.URL)),
			AllowThirdParty: true,
		}
	}
	return uikit.SiteFaviconRequest{Origin: uikit.FaviconOrigin(target.URL)}
}

func (m *Module) lookupOrQueueSiteFavicon(request uikit.SiteFaviconRequest) (ui.ImageSource, bool) {
	mode, proxy := m.netMode, m.netCustomProxy
	proxyKey := fmt.Sprintf("%s|%x", mode, sha256.Sum256([]byte(proxy)))
	return uikit.LookupOrQueueSiteFavicon(request, uikit.SiteFaviconLookupOptions{
		Disabled:      m.isDemo() || m.disableDesktop(),
		DataDir:       m.dataDir(),
		ProxyCacheKey: proxyKey,
		BuildClient: func() (*http.Client, error) {
			proxyURL, _, noProxy, sysOverride, err := netcheck.ResolveEffectiveProxyWithBypass(mode, proxy)
			if err != nil {
				return nil, err
			}
			return netcheck.BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, 4500*time.Millisecond)
		},
		OnLoaded: func() {
			m.updateUI(func() {
				m.readyFavicons.Add(request)
				uikit.MarkScopedUpdate()
			})
		},
	})
}

func (m *Module) renderNetTargetIcon(p uikit.Palette, target netcheck.ProbeTarget, boxSize float32) {
	req := netTargetFaviconRequest(target)
	spec := uikit.NetTargetIconSpec{
		ID:              target.ID,
		Name:            netcheck.LocalizedTargetName(target),
		URL:             target.URL,
		AgentID:         target.AgentID,
		AllowThirdParty: req.AllowThirdParty,
	}
	if m.readyFavicons == nil {
		m.readyFavicons = ui.NewSet[uikit.SiteFaviconRequest]()
	}
	ui.DynamicOn(func() bool {
		return m.readyFavicons.Has(req)
	}, func(bool) {
		uikit.RenderNetTargetIcon(p, spec, boxSize, m.lookupOrQueueSiteFavicon)
	})
}

func redactProxyForDisplay(raw string) string {
	return netproxy.RedactProxyURL(raw)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// bindSyncedStringOn 创建一个与结构体字符串字段双向同步的 *ui.Signal[string]：
// 用户在输入框内键入时只回写字段并触发可选 onUserChange（不卸载输入框、不丢焦点）；
// 外部预设按钮、重置操作或异步加载更新字段并触发指定子域 Rev.Bump() 时，自动同步最新文本回输入框。
func bindSyncedStringOn(rev *uikit.Rev, field *string, onUserChange ...func(string)) *ui.Signal[string] {
	sig := ui.NewSignal(*field)
	ui.Watch(sig.Get, func(v, _ string) {
		if *field != v {
			*field = v
			for _, fn := range onUserChange {
				if fn != nil {
					fn(v)
				}
			}
		}
	})
	ui.Watch(func() string {
		rev.Track()
		return *field
	}, func(v, _ string) {
		if sig.Peek() != v {
			sig.Set(v)
		}
	})
	return sig
}
