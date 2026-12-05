package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/ui"
)

// Module 是「网络检查、带宽测速与系统网络工具」垂直业务积木的独立 UI 入口。
type Module struct {
	host host.HostContext

	// 顶部子页签：0=连通性诊断, 1=带宽测速, 2=端口与进程, 3=Hosts方案, 4=系统代理与工具箱
	netTab int

	// 连通性诊断状态
	netMode           netcheck.ProxyMode
	netCustomProxy    string
	netCatFilter      string // all | domestic | global | registry | ai_api | agent_site | custom
	netStatusFilter   string // all | fail | ok
	netCustomURL      string
	netCustomResult   *netcheck.ProbeResult
	netCustomRunning  bool
	netRunning        bool
	netDone           int
	netTotal          int
	netCurrentLabel   string
	netRunSeq         uint64
	netLiveChecked    bool
	netSnapshotCached bool
	netSnapshotAt     time.Time
	netReport         netcheck.CheckReport
	netAgentResults   map[string]netcheck.ProbeResult
	netCancel         context.CancelFunc
	netCancelSeq      uint64
	netCancelMu       sync.Mutex
	netCheckRunner    func(context.Context, []netcheck.ProbeTarget, netcheck.Options, func(netcheck.ProgressEvent)) netcheck.CheckReport

	// 多线程带宽测速状态
	speedWS speedTestState

	// 系统网络工具状态（端口进程 / Hosts / WinINet代理 / DNS / TCPing / TLS / 网卡）
	sysNetUI *sysNetUIState

	// 事件总线退订句柄
	unsubLocale func()
}

var (
	_ host.Feature          = (*Module)(nil)
	_ host.LifecycleHook    = (*Module)(nil)
	_ host.BackgroundTicker = (*Module)(nil)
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
			return m.netRunning || m.speedWS.Running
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
		m.unsubLocale = uistore.Subscribe(h.Events(), func(_ host.LocaleChangedEvent) {
			if m.isDemo() {
				m.RefreshDemoLocalizedData()
				return
			}
			if len(m.netReport.Results) > 0 {
				m.netReport.Summary = netcheck.BuildSummary(m.netReport.Results, m.netReport.EffectiveProxy, m.netReport.ProxySource)
			}
		})
		if h.IsDemo() {
			m.LoadDemoData()
		} else {
			m.loadNetworkSnapshotFromHub()
			m.loadSpeedHistoryFromHub()
		}
	}
	return nil
}

// Render 渲染网络检查、带宽测速与系统网络工具箱主视图。
func (m *Module) Render(c *ui.Context, p uikit.Palette) {
	m.renderNetworkModule(c, p)
}

// OnEnter 在切入本模块时按需触发实时网络探测或懒加载当前子页签数据。
func (m *Module) OnEnter() {
	m.EnsureChecked()
	switch m.netTab {
	case 2:
		m.ensureSysNetPortsLoaded(false)
	case 3:
		m.ensureSysNetHostsLoaded(false)
	case 4:
		m.ensureSysNetToolsLoaded(false)
	}
}

// OnLeave 在切出本模块时将 Hosts 编辑器缓冲区改动回写至内存方案对象。
func (m *Module) OnLeave() {
	if m.sysNetUI != nil {
		m.sysNetUI.syncHostsEditorBufferBack()
	}
}

// BeforeQuit 网络模块无阻塞退出项。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown 有序取消全部在途网络探测、带宽测速与系统网络后台任务并退订总线事件。
func (m *Module) Shutdown(_ context.Context) error {
	m.CancelNetworkCheck()
	m.CancelSpeedTest()
	m.cancelSysNetRunners()
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	return nil
}

// OnTick 在「端口与进程」页签活跃时低频轻量刷新本机 CPU/内存/GPU 与开发进程遥测。
func (m *Module) OnTick(now time.Time, _ int) {
	if m.host == nil || m.isDemo() {
		return
	}
	if m.host.ActiveModule() != host.ModuleNetwork || m.netTab != 2 {
		return
	}
	st := m.sysNetUI
	if st == nil || !st.PortsLoaded || st.PortsScanning || st.PerfRefreshing {
		return
	}
	if !st.LastPerfRefresh.IsZero() && now.Sub(st.LastPerfRefresh) < 10*time.Second {
		return
	}
	m.refreshSysNetPerfAsync(now)
}

// OnNavigate 接收跨模块路由参数（支持子页签整数索引 0..4 或语义名称）。
func (m *Module) OnNavigate(payload any) {
	switch v := payload.(type) {
	case int:
		if v >= 0 && v <= 4 {
			m.setActiveTab(v)
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "diag", "connectivity", "0":
			m.setActiveTab(0)
		case "speed", "speedtest", "1":
			m.setActiveTab(1)
		case "ports", "processes", "2":
			m.setActiveTab(2)
		case "hosts", "3":
			m.setActiveTab(3)
		case "tools", "proxy", "4":
			m.setActiveTab(4)
		}
	}
}

func (m *Module) setActiveTab(tab int) {
	m.netTab = tab
	switch tab {
	case 0:
		m.EnsureChecked()
	case 2:
		m.ensureSysNetPortsLoaded(false)
	case 3:
		m.ensureSysNetHostsLoaded(false)
	case 4:
		m.ensureSysNetToolsLoaded(false)
	}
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
			Execute: func(_ *ui.Context) {
				m.netTab = 0
				m.navigateSelf()
				m.RunNetworkCheckAsync(false, true)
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
			Execute: func(_ *ui.Context) {
				m.netTab = 0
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
			Execute: func(_ *ui.Context) {
				m.netTab = 1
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
			Execute: func(_ *ui.Context) {
				m.netTab = 1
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
			Execute: func(_ *ui.Context) {
				m.setActiveTab(2)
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
			Execute: func(_ *ui.Context) {
				m.setActiveTab(3)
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
			Execute: func(_ *ui.Context) {
				m.setActiveTab(4)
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
			Execute: func(_ *ui.Context) {
				m.flushSystemDNSAsync()
			},
		},
	}
}

// LoadDemoData 载入覆盖连通性诊断、带宽测速与系统网络工具的演示数据。
func (m *Module) LoadDemoData() {
	m.seedDemoNetwork()
	m.seedDemoSpeedTest()
	st := m.ensureSysNetUI()
	m.seedDemoSysNetPorts(st)
	m.seedDemoSysNetHosts(st)
	m.seedDemoSysNetTools(st)
	m.publishProbeUpdated()
}

// RefreshDemoLocalizedData 在语言热切换时重新本地化演示模式的网络诊断与测速文案。
func (m *Module) RefreshDemoLocalizedData() {
	m.seedDemoNetwork()
	m.seedDemoSpeedTest()
	m.publishProbeUpdated()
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
}

func (m *Module) openExternalURL(title, rawURL string) {
	if m.isDemo() {
		m.toast(i18n.T("t_supported_toast_demo_mode"), title+": "+rawURL, "info")
		return
	}
	if err := registry.OpenURL(rawURL); err != nil {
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
		OnLoaded: func() { m.updateUI(func() {}) },
	})
}

func (m *Module) renderNetTargetIcon(c *ui.Context, p uikit.Palette, target netcheck.ProbeTarget, boxSize float32) {
	req := netTargetFaviconRequest(target)
	spec := uikit.NetTargetIconSpec{
		ID:              target.ID,
		Name:            netcheck.LocalizedTargetName(target),
		URL:             target.URL,
		AgentID:         target.AgentID,
		AllowThirdParty: req.AllowThirdParty,
	}
	uikit.RenderNetTargetIcon(c, p, spec, boxSize, m.lookupOrQueueSiteFavicon)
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
