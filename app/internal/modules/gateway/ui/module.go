package ui

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/gateway"
	"github.com/egoist/mygo/ui"
)

// RoutePayload 描述跳转至本地协议网关模块时的结构化路由参数。
type RoutePayload struct {
	Tab             int
	OpenAddUpstream bool
	OpenOAuthPool   bool
	OpenModelTest   bool
	UpstreamID      string
}

// Module 实现「本地协议路由与多上游聚合代理网关」垂直业务积木，
// 独占管理 *gateway.Server、专用 *gateway.Store、异步日志落盘工作协程及全部网关弹窗，
// 并向微内核宿主注册 host.GatewayRuntimePort 跨模块服务端口。
type Module struct {
	host        host.HostContext
	gw          *gateway.Server
	storeMu     sync.RWMutex
	store       *gateway.Store
	storePaused bool

	// 运行期流水、聚合统计与健康快照
	gatewayLogs  []model.GatewayLogRow
	gatewayStats model.GatewayStatsSummary
	gwByAgent    []storage.DimensionBreakdown
	gwByModel    []storage.DimensionBreakdown
	gwHealth     []gateway.UpstreamHealth

	// 24h 小时级趋势与状态统计异步缓存（所有跨线程序列号与加载态均为原子操作，杜绝数据竞争）
	gwHourly         []storage.HourlyBucket
	gwHourlyLoading  atomic.Bool
	gwHourlyLoadedAt time.Time
	gwHourlyHoverIdx int
	gwHourlySeq      atomic.Uint64
	gwHourlyWG       sync.WaitGroup
	gwStatusSeq      atomic.Uint64
	gwStatusSyncing  atomic.Bool
	gwStatusWG       sync.WaitGroup

	// 跨模块统计版本号与空闲节拍守卫（均采用原子变量，供壳层后台节拍线程并发安全读取）
	gwStatsRev           atomic.Uint64
	demoMode             atomic.Bool
	gwLastSyncedReqCount atomic.Int64
	gwHasActiveCooldown  atomic.Bool

	// 无锁 OAuth 账号池凭据快照缓存（在账号/配置变更时立即刷新，避免热路径重复查库与 DPAPI 解密）
	oauthPoolCache    atomic.Pointer[map[string][]cachedOAuthCred]
	oauthPoolCacheRev atomic.Uint64

	// 异步网关日志微批落盘队列（有界内存溢出 + Pebble KV 无损持久溢写 + 有界宽限期退出）
	gwLogMu                sync.Mutex
	gwLogCh                chan model.GatewayLogRow
	gwLogWake              chan struct{}
	gwLogDone              chan struct{}
	gwLogClosed            bool
	gwLogClosing           atomic.Bool
	gwLogDrainDeadline     time.Time
	gwLogActiveBatch       []model.GatewayLogRow
	gwLogInFlight          []model.GatewayLogRow
	gwLogInFlightFromSpill bool
	gwLogInFlightSeq       uint64
	gwLogRescueDone        bool
	gwLogOverflow          []model.GatewayLogRow
	gwLogOverflowHead      int
	gwLogDrainingOverflow  bool
	gwLogOverflowWG        *sync.WaitGroup
	gwLogOverflowLimit     int
	gwLogDrainTimeout      time.Duration
	gwLogStatsInterval     time.Duration
	gwLogRetryBaseBackoff  time.Duration
	gwLogSpill             gwLogSpillBackend
	gwLogSpillOverride     gwLogSpillBackend
	gwLogWriteBatchFn      func(rows []model.GatewayLogRow) error
	gwLogOverflowPeak      atomic.Int64
	gwLogSpilledRows       atomic.Int64
	gwLogRecoveredRows     atomic.Int64
	gwLogDroppedRows       atomic.Int64
	gwLogWorkerWakeups     atomic.Int64
	gwLogStatsTimerFires   atomic.Int64
	restoreWasRunning      bool

	// 高频请求流水 UI 合并刷新缓冲（流量活跃时最高每 100ms 刷新一次 UI）
	gwLogUIMu        sync.Mutex
	gwLogUIPending   []model.GatewayLogRow
	gwLogUIFlushArm  bool
	gwLogUILastFlush time.Time
	gwLogUITimer     *time.Timer

	// 视图状态与高级治理草稿
	gatewayTab         int // 0=上游与健康, 1=Agent路由矩阵, 2=实时请求流水
	gwLogQuery         string
	gwLogErrorsOnly    bool
	gwLogAgentFilter   string
	gwExpandedLogKey   string
	routeModelDraft    string
	routeUpstreamDraft string
	expandedCaptureID  string
	oauthPoolWired     bool
	archiveBusy        bool

	// 三个注册至宿主统一浮层栈的模态弹窗状态
	upstreamModal        upstreamModalState
	upstreamModalWasOpen bool
	upstreamModalEditIdx int
	upstreamModalOpenSeq uint64
	oauthPoolModal       oauthPoolModalState
	modelTestModal       modelTestModalState
	modelTestSyncSeq     uint64
	routeDraftClearSeq   uint64

	// 细粒度子域响应式版本号
	statusRev uikit.Rev
	tabRev    uikit.Rev
	listRev   uikit.Rev
	modalRev  uikit.Rev

	// 可选测试 HTTP 客户端覆盖（用于模型连通性探测单测）
	probeHTTPClient *http.Client

	// 事件总线退订句柄
	unsubLocale func()
	unsubAgents func()
	unsubConfig func()
}

var (
	_ host.Feature                 = (*Module)(nil)
	_ host.OverlayProvider         = (*Module)(nil)
	_ host.LifecycleHook           = (*Module)(nil)
	_ host.StorageLifecycleHook    = (*Module)(nil)
	_ host.BackgroundTicker        = (*Module)(nil)
	_ host.TickNeedChecker         = (*Module)(nil)
	_ host.CommandProvider         = (*Module)(nil)
	_ host.RouteReceiver           = (*Module)(nil)
	_ host.DemoLoader              = (*Module)(nil)
	_ host.GatewayRuntimePort      = (*Module)(nil)
	_ host.GatewayRevisionProvider = (*Module)(nil)
)

// New 创建独立的本地协议网关垂直业务积木实例。
func New() *Module {
	return &Module{
		gw:                   gateway.NewServer(),
		gwHourlyHoverIdx:     -1,
		gwLogAgentFilter:     "all",
		upstreamModalEditIdx: -2,
	}
}

// Server 返回底层本地代理网关服务实例（供同域测试或诊断检验使用）。
func (m *Module) Server() *gateway.Server {
	return m.gw
}

// Store 返回专用网关分析存储适配器实例（基于 gateway.OpenStore，零 sessions 依赖）。
func (m *Module) Store() *gateway.Store {
	return m.currentStore()
}

func (m *Module) currentStore() *gateway.Store {
	m.storeMu.RLock()
	st := m.store
	m.storeMu.RUnlock()
	return st
}

func (m *Module) setStore(st *gateway.Store, paused bool) {
	m.storeMu.Lock()
	m.store = st
	m.storePaused = paused
	m.storeMu.Unlock()
}

func (m *Module) pauseStoreReads() {
	m.storeMu.Lock()
	m.storePaused = true
	m.storeMu.Unlock()
}

// ID 返回模块全局唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleGateway
}

// Meta 返回侧栏导航轨展示、快捷键与运行中呼吸绿点/徽章元数据。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleGateway,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_gateway",
		DescKey:      "t_nav_module_gateway_desc",
		Icon:         uikit.IconGateway,
		ShortcutKey:  ui.Key5,
		ShortcutHint: "Ctrl+5",
		AccentDot: func() bool {
			return m.Running()
		},
		Badge: func() string {
			if m.Running() {
				return i18n.T("t_common_status_on")
			}
			return ""
		},
	}
}

// Init 绑定宿主上下文、打开专用 gateway.Store、注册 GatewayRuntimePort 服务端口、挂接异步日志工作协程与事件订阅。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if m.gw == nil {
		m.gw = gateway.NewServer()
	}
	if h == nil {
		return nil
	}
	m.demoMode.Store(h.IsDemo())

	m.setStore(gateway.OpenStore(h.Hub()), false)
	host.ProvideService[host.GatewayRuntimePort](h, m)

	m.wireGatewayServer()

	m.clearSubscriptions()
	if bus := h.Events(); bus != nil {
		m.unsubLocale = uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
			if m.isDemo() {
				m.RefreshDemoLocalizedData()
			}
		})
		m.unsubAgents = uistore.Subscribe(bus, func(_ host.AgentsRefreshedEvent) {
			m.syncGatewayOAuthPoolProvider()
		})
		m.unsubConfig = uistore.Subscribe(bus, func(ev host.ConfigChangedEvent) {
			if ev.Reason == "privacy_mask" {
				m.statusRev.Bump()
				m.listRev.Bump()
				m.modalRev.Bump()
				return
			}
			if m.gw != nil && !m.isDemo() {
				m.gw.ReloadConfig(m.cfg().Gateway)
				m.syncGatewayOAuthPoolProvider()
				m.updateUI(func() {
					if m.gw != nil && !m.isDemo() {
						m.setGatewayHealthUI(m.gw.HealthSnapshot())
						m.gwStatsRev.Add(1)
					}
				})
			}
			m.statusRev.Bump()
			m.listRev.Bump()
			m.modalRev.Bump()
		})
	}
	return nil
}

// Render 绘制本地协议网关主页面。
func (m *Module) Render(p uikit.Palette) {
	m.renderGatewayModule(p)
}

// RegisterOverlays 向宿主统一浮层栈注册上游配置弹窗、OAuth 账号池检视弹窗与模型连通性测试弹窗。
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:     "gateway_upstream_modal",
		Kind:   uistore.OverlayModal,
		Order:  30,
		IsOpen: func() bool { return m.upstreamModal.Open },
		OnEscape: func() bool {
			if !m.upstreamModal.Open {
				return false
			}
			m.upstreamModal.Open = false
			m.upstreamModalWasOpen = false
			m.upstreamModalEditIdx = -2
			m.modalRev.Bump()
			return true
		},
		Render: m.renderUpstreamModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "gateway_oauth_pool_modal",
		Kind:   uistore.OverlayModal,
		Order:  31,
		IsOpen: func() bool { return m.oauthPoolModal.Open },
		OnEscape: func() bool {
			if !m.oauthPoolModal.Open {
				return false
			}
			m.oauthPoolModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderOAuthPoolModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "gateway_model_test_modal",
		Kind:   uistore.OverlayModal,
		Order:  32,
		IsOpen: func() bool { return m.modelTestModal.Open },
		OnEscape: func() bool {
			if !m.modelTestModal.Open {
				return false
			}
			if m.modelTestModal.Busy {
				uikit.TriggerDialogMaskShake("gateway_model_test_modal")
				return true
			}
			m.modelTestModal.Open = false
			m.modelTestModal.Seq++
			m.modalRev.Bump()
			return true
		},
		Render: m.renderModelTestModal,
	})
}

// OnEnter 切入网关模块时按需加载 24h 小时级趋势并确保 OAuth 账号池回调已挂载。
func (m *Module) OnEnter() {
	m.ensureGatewayHourlyLoaded(false)
	m.ensureGatewayOAuthPoolWired()
	if !m.isDemo() {
		m.syncGatewayStatusSnapshot()
	}
}

// OnLeave 切出网关模块时回调。
func (m *Module) OnLeave() {}

// BeforeQuit 网关模块不持有需要阻塞退出的未保存文档草稿。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown 优雅关停网关服务（5 秒超时排空在途请求）并在生产者彻底停止后排空异步日志写入队列。
func (m *Module) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	drainCtx, cancel := context.WithTimeout(ctx, m.gatewayLogDrainTimeout())
	defer cancel()
	deadline, _ := drainCtx.Deadline()
	m.clearSubscriptions()
	m.gwHourlySeq.Add(1)
	m.gwStatusSeq.Add(1)
	m.modelTestModal.Seq++

	var stopErr error
	if m.gw != nil && m.gw.Running() {
		stopErr = m.gw.Stop(drainCtx)
		m.publishGatewayState()
	}

	// 必须在网关 HTTP 生产者彻底停止后再关闭日志通道并等待全部缓冲与溢出写入落库，确保零流水丢失。
	m.stopCoalescedLogUITimer()
	m.pauseStoreReads()
	m.drainGatewayLogsUntil(deadline)
	readsDone := make(chan struct{})
	go func() {
		m.gwStatusWG.Wait()
		m.gwHourlyWG.Wait()
		close(readsDone)
	}()
	select {
	case <-readsDone:
	case <-drainCtx.Done():
	}
	return stopErr
}

// BeforeStorageRestore pauses the gateway server, drains async log writes, and releases Hub/Store handles before backup restore.
func (m *Module) BeforeStorageRestore(ctx context.Context) error {
	m.gwHourlySeq.Add(1)
	m.gwStatusSeq.Add(1)
	if m.isDemo() {
		m.restoreWasRunning = false
		return nil
	}
	wasRunning := m.gw != nil && m.gw.Running()
	m.restoreWasRunning = wasRunning

	var stopErr error
	if wasRunning {
		stopCtx := ctx
		var cancel context.CancelFunc
		if stopCtx == nil {
			stopCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		}
		stopErr = m.gw.Stop(stopCtx)
		if cancel != nil {
			cancel()
		}
		m.publishGatewayState()
	}

	m.stopCoalescedLogUITimer()
	m.stopAndDrainGatewayLogWorker()
	m.resetGatewayLogSpill()
	m.setStore(nil, true)
	m.gwStatusWG.Wait()
	m.gwHourlyWG.Wait()
	if m.gw != nil {
		m.gw.SetToolCallStore(nil)
	}
	return stopErr
}

// AfterStorageRestore reattaches gateway.Store and KV tool-call storage to the reopened Hub and restarts the server if previously active.
func (m *Module) AfterStorageRestore(hub *storage.Hub) {
	wasRunning := m.restoreWasRunning
	m.restoreWasRunning = false
	if m.isDemo() {
		return
	}

	st := gateway.OpenStore(hub)
	m.setStore(st, false)
	m.resetGatewayLogSpill()
	if m.gw != nil {
		if hub != nil && hub.KV != nil {
			m.gw.SetToolCallStore(hub.KV)
		} else {
			m.gw.SetToolCallStore(nil)
		}
	}
	m.startGatewayLogWorker()

	var (
		gwLogs  []model.GatewayLogRow
		gwStats model.GatewayStatsSummary
		byAgent []storage.DimensionBreakdown
		byModel []storage.DimensionBreakdown
	)
	if st != nil {
		gwLogs, _ = st.RecentLogs(120)
		gwStats, _ = st.Stats()
		byAgent, _ = st.BreakdownByAgent(8)
		byModel, _ = st.BreakdownByModel(8)
	}
	m.gwHourlySeq.Add(1)
	m.gwStatusSeq.Add(1)
	m.syncGatewayOAuthPoolProvider()
	m.updateUI(func() {
		m.gatewayLogs = gwLogs
		m.gatewayStats = gwStats
		m.gwByAgent = byAgent
		m.gwByModel = byModel
		m.gwHourly = nil
		m.gwHourlyLoadedAt = time.Time{}
		m.gwStatsRev.Add(1)
	})

	if wasRunning && m.gw != nil {
		m.ensureGatewayOAuthPoolWired()
		if err := m.gw.Start(m.cfg().Gateway); err == nil {
			m.updateUI(func() {
				if m.gw != nil {
					m.setGatewayHealthUI(m.gw.HealthSnapshot())
					m.gwStatsRev.Add(1)
				}
			})
			m.publishGatewayState()
		}
	}
}

// NeedsUITick reports whether the gateway module needs a UI-thread OnTick at (now, tick).
// Concurrency-safe for the shell background timer goroutine; returns false during static idle
// to avoid unnecessary 1Hz GPU repaints.
func (m *Module) NeedsUITick(_ time.Time, tick uint64) bool {
	if m == nil || m.demoMode.Load() || m.gw == nil {
		return false
	}
	if tick == 0 || tick%3 != 0 || !m.gw.Running() {
		return false
	}
	if m.gwHasActiveCooldown.Load() {
		return true
	}
	return m.gw.RequestCount() != m.gwLastSyncedReqCount.Load()
}

// GatewayStatsRevision returns a monotonic revision counter incremented whenever gateway
// stats, recent logs, health, or running state change.
func (m *Module) GatewayStatsRevision() uint64 {
	if m == nil {
		return 0
	}
	return m.gwStatsRev.Load()
}

// OnTick 响应宿主低频后台节拍：定期同步网关健康快照与持久化聚合统计。
func (m *Module) OnTick(_ time.Time, tickCount int) {
	if m.host == nil || m.isDemo() || m.gw == nil {
		return
	}
	if tickCount > 0 && tickCount%3 == 0 && m.gw.Running() {
		m.syncGatewayStatusSnapshot()
	}
}

// OnNavigate 响应其他模块或壳层发来的网关路由跳转参数。
func (m *Module) OnNavigate(payload any) {
	switch v := payload.(type) {
	case RoutePayload:
		if v.Tab >= 0 && v.Tab <= 2 {
			m.gatewayTab = v.Tab
		}
		if v.OpenAddUpstream {
			m.OpenUpstreamModal(-1)
		}
		if v.OpenOAuthPool {
			m.OpenOAuthPoolModal()
		}
		if v.OpenModelTest {
			m.OpenModelTestModal(v.UpstreamID)
		}
	case *RoutePayload:
		if v != nil {
			m.OnNavigate(*v)
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "upstreams":
			m.gatewayTab = 0
		case "matrix":
			m.gatewayTab = 1
		case "logs":
			m.gatewayTab = 2
		case "add_upstream":
			m.gatewayTab = 0
			m.OpenUpstreamModal(-1)
		case "oauth_pool":
			m.OpenOAuthPoolModal()
		case "model_test":
			m.OpenModelTestModal("")
		}
	}
	m.tabRev.Bump()
	m.listRev.Bump()
}

// Commands 向全局命令面板贡献网关开关、新增上游、OAuth 账号池与模型连通性测试指令。
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_palette_cat_action")
	badge := i18n.T("t_nav_module_gateway")
	toggleTitle := i18n.T("t_gateway_btn_start")
	toggleIcon := uikit.IconPlay
	if m.Running() {
		toggleTitle = i18n.T("t_gateway_btn_stop")
		toggleIcon = uikit.IconStop
	}
	return []host.CommandAction{
		{
			ID:       "gateway.open",
			Category: cat,
			Title:    i18n.T("t_nav_module_gateway"),
			Subtitle: i18n.T("t_nav_module_gateway_desc"),
			Badge:    badge,
			Keywords: "gateway proxy route failover upstream anthropic openai gemini grok",
			Icon:     uikit.IconGateway,
			Priority: 74,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleGateway, nil)
				}
			},
		},
		{
			ID:       "gateway.toggle",
			Category: cat,
			Title:    toggleTitle,
			Subtitle: m.maskEndpoint("http://" + m.Addr()),
			Badge:    badge,
			Keywords: "gateway start stop toggle proxy server",
			Icon:     toggleIcon,
			Priority: 72,
			Execute: func() {
				m.ToggleGateway()
			},
		},
		{
			ID:       "gateway.add_upstream",
			Category: cat,
			Title:    i18n.T("t_gateway_btn_add_upstream"),
			Subtitle: i18n.T("t_modals_upstream_title_add"),
			Badge:    badge,
			Keywords: "gateway add upstream channel api key model map",
			Icon:     uikit.IconPlus,
			Priority: 70,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleGateway, RoutePayload{Tab: 0, OpenAddUpstream: true})
				} else {
					m.OpenUpstreamModal(-1)
				}
			},
		},
		{
			ID:       "gateway.oauth_pool",
			Category: cat,
			Title:    i18n.T("t_gateway_pro_oauth_pool_title"),
			Subtitle: i18n.T("t_gateway_pro_oauth_pool_desc"),
			Badge:    badge,
			Keywords: "gateway oauth pool multi account rotate cooldown",
			Icon:     uikit.IconShield,
			Priority: 68,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleGateway, RoutePayload{Tab: 0, OpenOAuthPool: true})
				} else {
					m.OpenOAuthPoolModal()
				}
			},
		},
		{
			ID:       "gateway.model_test",
			Category: cat,
			Title:    i18n.T("t_quickstart_btn_fetch_models"),
			Subtitle: i18n.T("t_gateway_header_title"),
			Badge:    badge,
			Keywords: "gateway upstream test model connectivity probe",
			Icon:     uikit.IconBolt,
			Priority: 66,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleGateway, RoutePayload{Tab: 0, OpenModelTest: true})
				} else {
					m.OpenModelTestModal("")
				}
			},
		},
	}
}

// --- 宿主安全访问辅助 ---

func (m *Module) clearSubscriptions() {
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	if m.unsubAgents != nil {
		m.unsubAgents()
		m.unsubAgents = nil
	}
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
}

func (m *Module) cfg() appcfg.Config {
	if m.host == nil {
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Module) updateConfig(fn func(*appcfg.Config)) {
	if m.host == nil || fn == nil {
		return
	}
	m.host.UpdateConfig(fn)
}

func (m *Module) saveConfigAsync() {
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
}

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

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	wrapped := func() {
		fn()
		m.statusRev.Bump()
		m.listRev.Bump()
		m.modalRev.Bump()
	}
	if m.host != nil {
		m.host.UpdateUI(wrapped)
		return
	}
	wrapped()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{Title: title, Description: desc, Kind: kind})
	}
}

func (m *Module) copyToClipboard(label, value string) {
	if m.host == nil {
		return
	}
	m.host.CopyToClipboard(value)
	m.toast(i18n.T("t_common_copied"), label, "info")
}

func (m *Module) agentPort() (registry.AgentRuntimePort, bool) {
	if m.host == nil {
		return nil, false
	}
	return host.UseService[registry.AgentRuntimePort](m.host)
}

func (m *Module) discoveredAgents() []registry.DiscoveredAgent {
	if p, ok := m.agentPort(); ok && p != nil {
		return p.Agents()
	}
	return nil
}

func (m *Module) savedAccounts() []registry.SavedOAuthAccount {
	if p, ok := m.agentPort(); ok && p != nil {
		return p.SavedAccounts()
	}
	return nil
}

func (m *Module) formatShortTime(ms int64) string {
	loc := m.cfg().EffectiveLocation()
	return uikit.FormatShortTime(ms, loc)
}

func (m *Module) kvLabelWidth(cjkW, nonCJKW float32) float32 {
	locale := i18n.Active()
	if m.host != nil && m.host.EffectiveLocale() != "" {
		locale = m.host.EffectiveLocale()
	}
	return uikit.KVLabelWidth(locale, cjkW, nonCJKW)
}

func (m *Module) modalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if m.host != nil && !m.host.IsCJK() {
		w += nonCJKDelta
	}
	winW := c.Size().Get().Width
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

func (m *Module) privacyMask() bool {
	return m.cfg().PrivacyMask
}

func (m *Module) togglePrivacyMask() {
	host.TogglePrivacyMask(m.host)
}

func (m *Module) maskEndpoint(raw string) string {
	if m.privacyMask() {
		return privacy.MaskEndpoint(raw)
	}
	return raw
}

func (m *Module) maskEnvLabel(raw string) string {
	if m.privacyMask() {
		return privacy.MaskEnvLabel(raw)
	}
	return raw
}

func (m *Module) maskFreeText(raw string) string {
	if m.privacyMask() {
		return privacy.MaskFreeText(raw)
	}
	return raw
}

func (m *Module) maskConfigText(raw string) string {
	if m.privacyMask() {
		return privacy.RedactConfigText(raw)
	}
	return raw
}

func (m *Module) maskPoolLabel(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, " ") {
		masked := privacy.MaskFreeText(s)
		if masked != s {
			return masked
		}
	}
	return privacy.MaskAccount(s)
}
