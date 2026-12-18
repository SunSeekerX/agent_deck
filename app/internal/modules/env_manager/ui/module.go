package ui

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/ui"
)

// RoutePayload 描述其他模块通过 HostContext.Navigate(host.ModuleEnv, payload) 跳转时的结构化目标参数
type RoutePayload struct {
	Tab       int
	SubTab    int
	AgentID   string
	RuntimeID string
	ManagerID string
}

// Module 实现「开发环境管理」垂直业务积木，整合多版本 SDK、工具商店、环境变量与 PATH、
// 生态缓存与项目版本绑定、WSL2 治理中心、工具链扫描、镜像与代理配置以及安装医生。
type Module struct {
	host host.HostContext

	activeTab       int
	selectedEnvID   string
	selectedAgentID string
	selectedMethod  map[string]int
	toolFilter      string
	proxyDraft      string
	npmRegDraft     string

	reports       map[string]envmgr.EnvReport
	scanning      map[string]bool
	envRefreshGen map[string]uint64

	ws     envMgrUIState
	doctor envDoctorState
	wsl    wslGovernorState

	headerRev           uikit.Rev
	tabRev              uikit.Rev
	bodyRev             uikit.Rev
	modalRev            uikit.Rev
	globalPkgElapsedRev uikit.Rev

	onGlobalPkgRowRender func(pkgName string)

	unsubLocale    func()
	unsubConfig    func()
	unsubRelock    func()
	proxyMu        sync.Mutex
	proxyRefreshMu sync.Mutex
	proxyCacheCfg  netproxy.ProxyConfig
	proxyCacheKey  string
	proxyCacheAt   time.Time
	proxyProbing   bool
}

var (
	_ host.Feature         = (*Module)(nil)
	_ host.OverlayProvider = (*Module)(nil)
	_ host.LifecycleHook   = (*Module)(nil)
	_ host.RouteReceiver   = (*Module)(nil)
	_ host.CommandProvider = (*Module)(nil)
	_ host.DemoLoader      = (*Module)(nil)
	_ host.EnvDoctorPort   = (*Module)(nil)
	_ host.EcoCachePort    = (*Module)(nil)
)

// New 创建独立的开发环境管理垂直积木实例
func New() *Module {
	return &Module{
		activeTab:       3, // 默认进入「多版本与 SDK 管理」页签
		selectedAgentID: "claude",
		selectedMethod:  map[string]int{},
		toolFilter:      "all",
		reports:         map[string]envmgr.EnvReport{},
		scanning:        map[string]bool{},
		envRefreshGen:   map[string]uint64{},
		ws:              newEnvMgrUIState(),
		wsl:             newWSLGovernorState(),
	}
}

// ID 返回模块唯一标识
func (m *Module) ID() host.ModuleID { return host.ModuleEnv }

// Meta 返回导航轨元数据、快捷键及动态角标/加载指示器
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleEnv,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_env",
		DescKey:      "t_nav_module_env_desc",
		Icon:         uikit.IconEnv,
		ShortcutHint: "Ctrl+Shift+E",
		Loading:      m.isLoading,
		Badge:        m.moduleBadge,
	}
}

// Init 绑定宿主上下文，注册 EnvDoctorPort 跨域窄服务，并按需初始化演示数据与事件订阅
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if h == nil {
		return nil
	}
	host.ProvideService[host.EnvDoctorPort](h, m)
	host.ProvideService[host.EcoCachePort](h, m)
	if h.IsDemo() {
		m.LoadDemoData()
	}
	if bus := h.Events(); bus != nil {
		m.unsubLocale = uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
			if m.isDemo() {
				m.RefreshDemoLocalizedData()
			}
		})
		m.unsubRelock = uistore.Subscribe(bus, func(host.PrivacyRelockEvent) { m.relockPrivacy() })
		m.unsubConfig = uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
			if m.privacyMask() && len(m.ws.RevealedSecrets) > 0 {
				clear(m.ws.RevealedSecrets)
			}
			m.headerRev.Bump()
			m.tabRev.Bump()
			m.bodyRev.Bump()
			m.modalRev.Bump()
		})
	}
	return nil
}

// RegisterOverlays 向宿主统一浮层栈注册环境变量新增/编辑模态弹窗
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "env_var_modal",
		Kind:  uistore.OverlayModal,
		Order: 32,
		IsOpen: func() bool { return m.ws.VarModal.Open },
		OnEscape: func() bool {
			if !m.ws.VarModal.Open {
				return false
			}
			m.ws.VarModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderEnvVarModal,
	})
}

// OnEnter 切入环境管理视图时惰性触发当前环境扫描与快照列表刷新
func (m *Module) OnEnter() {
	m.ensureSelectedEnvScanned()
	m.refreshEnvSnapshots()
}

// OnLeave 离开环境管理视图时回调
func (m *Module) OnLeave() { m.relockPrivacy() }

func (m *Module) relockPrivacy() {
	if len(m.ws.RevealedSecrets) != 0 {
		clear(m.ws.RevealedSecrets)
		m.bodyRev.Bump()
	}
}

// BeforeQuit 退出前守卫（环境管理无阻塞性未保存草稿）
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker { return nil }

// Shutdown 有序取消所有后台远程拉取、下载、更新检查与 WSL 扫描任务
func (m *Module) Shutdown(_ context.Context) error {
	m.CancelRuntimeDownload()
	for k, cancel := range m.ws.RemoteCancel {
		if cancel != nil {
			cancel()
		}
		delete(m.ws.RemoteCancel, k)
	}
	for k, cancel := range m.ws.StoreUpdCancel {
		if cancel != nil {
			cancel()
		}
		delete(m.ws.StoreUpdCancel, k)
	}
	for k, cancel := range m.ws.GlobalPkgUpdCancel {
		if cancel != nil {
			cancel()
		}
		delete(m.ws.GlobalPkgUpdCancel, k)
	}
	m.wsl.Runner.Cancel()
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	if m.unsubRelock != nil {
		m.unsubRelock()
		m.unsubRelock = nil
	}
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
	return nil
}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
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

func (m *Module) maskFreeText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskFreeText(privacy.MaskPath(raw))
}

// OnNavigate 处理来自其他模块的带参路由跳转
func (m *Module) OnNavigate(payload any) {
	m.relockPrivacy()
	switch v := payload.(type) {
	case RoutePayload:
		if v.Tab >= 0 && v.Tab <= 6 {
			m.activeTab = v.Tab
		}
		if v.AgentID != "" {
			m.selectedAgentID = strings.TrimSpace(v.AgentID)
		}
		if v.RuntimeID != "" {
			m.ws.SelectedRuntimeID = strings.TrimSpace(v.RuntimeID)
			if v.ManagerID != "" {
				m.ws.GlobalPkgMgrByRT[m.ws.SelectedRuntimeID] = v.ManagerID
				m.ws.VersionsSubTab = 3
			} else if v.SubTab >= 0 && v.SubTab <= 3 {
				m.ws.VersionsSubTab = v.SubTab
			}
		} else if m.activeTab == 5 && v.SubTab >= 0 && v.SubTab <= 2 {
			m.ws.CacheProjectSubTab = v.SubTab
		} else if m.activeTab == 4 && v.SubTab >= 0 && v.SubTab <= 3 {
			m.ws.VarSubTab = v.SubTab
		}
	case *RoutePayload:
		if v != nil {
			m.OnNavigate(*v)
		}
	case int:
		if v >= 0 && v <= 6 {
			m.activeTab = v
		}
	case string:
		raw := strings.TrimSpace(v)
		if raw == "" {
			return
		}
		low := strings.ToLower(raw)
		switch {
		case strings.HasPrefix(low, "agent:"):
			m.OpenAgentDoctor(strings.TrimPrefix(raw, raw[:6]))
		case strings.HasPrefix(low, "runtime:"):
			m.OpenVersionsForRuntime(strings.TrimPrefix(raw, raw[:8]))
		case low == "versions":
			m.activeTab = 3
		case low == "store":
			m.activeTab = 6
		case low == "vars" || low == "path":
			m.activeTab = 4
		case low == "cache":
			m.activeTab = 5
			m.ws.CacheProjectSubTab = 0
		case low == "project" || low == "pins":
			m.activeTab = 5
			m.ws.CacheProjectSubTab = 1
		case low == "wsl" || low == "wsl2":
			m.activeTab = 5
			m.ws.CacheProjectSubTab = 2
		case low == "tools":
			m.activeTab = 1
		case low == "mirrors" || low == "proxy":
			m.activeTab = 2
		case low == "doctor" || low == "preflight":
			m.activeTab = 0
		case isKnownRuntimeID(low):
			m.OpenVersionsForRuntime(low)
		default:
			m.OpenAgentDoctor(raw)
		}
	}
	m.tabRev.Bump()
	m.bodyRev.Bump()
}

// Commands 向全局命令面板贡献环境管理快捷命令
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_nav_module_env")
	navTo := func(tab int, sub int) func() {
		return uikit.Action(func() {
			m.activeTab = tab
			if tab == 5 && sub >= 0 {
				m.ws.CacheProjectSubTab = sub
			}
			if m.host != nil {
				m.host.Navigate(host.ModuleEnv, nil)
			}
		})
	}
	return []host.CommandAction{
		{
			ID:       "env.open_versions",
			Category: cat,
			Title:    i18n.T("t_env_tab_versions"),
			Subtitle: i18n.T("t_nav_module_env_desc"),
			Keywords: "env runtime sdk node python go java rust versions",
			Icon:     uikit.IconLayers,
			Priority: 60,
			Execute:  navTo(3, -1),
		},
		{
			ID:       "env.open_store",
			Category: cat,
			Title:    i18n.T("t_env_tab_store"),
			Subtitle: i18n.T("t_env_header_title"),
			Keywords: "env store winget scoop install upgrade tools",
			Icon:     uikit.IconGrid,
			Priority: 58,
			Execute:  navTo(6, -1),
		},
		{
			ID:       "env.open_vars",
			Category: cat,
			Title:    i18n.T("t_env_tab_env_vars"),
			Subtitle: i18n.T("t_env_header_title"),
			Keywords: "env path variables shadows snapshots windows",
			Icon:     uikit.IconSliders,
			Priority: 56,
			Execute:  navTo(4, -1),
		},
		{
			ID:       "env.open_cache",
			Category: cat,
			Title:    i18n.T("t_env_tab_cache_project"),
			Subtitle: i18n.T("t_env_cache_title"),
			Keywords: "env cache clean project pin nvmrc mise",
			Icon:     uikit.IconArchive,
			Priority: 54,
			Execute:  navTo(5, 0),
		},
		{
			ID:       "env.open_wsl_governor",
			Category: cat,
			Title:    i18n.T("t_sysops_wsl_title"),
			Subtitle: i18n.T("t_sysops_wsl_tab"),
			Keywords: "wsl wsl2 wslconfig vhdx migrate export shutdown",
			Icon:     uikit.IconTerminal,
			Priority: 52,
			Execute:  navTo(5, 2),
		},
		{
			ID:       "env.open_preflight",
			Category: cat,
			Title:    i18n.T("t_env_tab_preflight"),
			Subtitle: i18n.T("t_env_doctor_title"),
			Keywords: "env doctor preflight agent cli dependency",
			Icon:     uikit.IconSparkle,
			Priority: 50,
			Execute:  navTo(0, -1),
		},
		{
			ID:       "env.rescan",
			Category: cat,
			Title:    i18n.T("t_env_btn_scan_now"),
			Subtitle: i18n.T("t_env_header_title"),
			Keywords: "env rescan scan refresh runtime",
			Icon:     uikit.IconRefresh,
			Priority: 48,
			Execute: uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleEnv, nil)
				}
				m.ScanSelectedEnvAsync(true)
			}),
		},
		{
			ID:       "env.refresh_windows_env",
			Category: cat,
			Title:    i18n.T("t_env_vars_btn_refresh_env"),
			Subtitle: i18n.T("t_env_header_title"),
			Keywords: "windows env refresh broadcast path settingchange",
			Icon:     uikit.IconBroadcast,
			Priority: 46,
			Execute: uikit.Action(func() {
				m.RefreshWindowsEnvNowAsync()
			}),
		},
	}
}

// OpenAgentDoctor 实现 host.EnvDoctorPort：跳转至「Agent 安装体检与安装医生」并定位目标 Agent
func (m *Module) OpenAgentDoctor(agentID string) {
	m.relockPrivacy()
	if id := strings.TrimSpace(agentID); id != "" {
		m.selectedAgentID = id
	}
	m.activeTab = 0
	if m.host != nil && m.host.ActiveModule() != host.ModuleEnv {
		m.host.Navigate(host.ModuleEnv, nil)
	}
	m.ensureSelectedEnvScanned()
	m.tabRev.Bump()
	m.bodyRev.Bump()
}

// OpenVersionsForRuntime 实现 host.EnvDoctorPort：跳转至「多版本与 SDK 管理」并选中指定语言运行时
func (m *Module) OpenVersionsForRuntime(runtimeID string) {
	m.relockPrivacy()
	if id := strings.TrimSpace(runtimeID); id != "" {
		m.ws.SelectedRuntimeID = id
	}
	m.ws.VersionsSubTab = 0
	m.activeTab = 3
	if m.host != nil && m.host.ActiveModule() != host.ModuleEnv {
		m.host.Navigate(host.ModuleEnv, nil)
	}
	m.ensureSelectedEnvScanned()
	m.tabRev.Bump()
	m.bodyRev.Bump()
}

// ActiveTab 返回当前激活子页签索引（便于测试与外部状态核验）
func (m *Module) ActiveTab() int { return m.activeTab }

// SetActiveTab 切换子页签（0..6）
func (m *Module) SetActiveTab(tab int) {
	if tab >= 0 && tab <= 6 {
		if m.activeTab != tab {
			m.relockPrivacy()
		}
		m.activeTab = tab
		m.tabRev.Bump()
	}
}

// SelectedAgentID 返回当前体检页选中的 Agent ID
func (m *Module) SelectedAgentID() string { return m.selectedAgentID }

// SelectedRuntimeID 返回当前多版本页选中的运行时 ID
func (m *Module) SelectedRuntimeID() string { return m.ws.SelectedRuntimeID }

// --- 宿主窄端口辅助方法（严禁绕过 HostContext） ---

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

func (m *Module) cfg() appcfg.Config {
	if m.host == nil {
		return appcfg.Config{}
	}
	return m.host.Config()
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	wrapped := func() {
		fn()
		m.headerRev.Bump()
		m.bodyRev.Bump()
		uikit.BumpChrome()
	}
	if m.host != nil {
		m.host.UpdateUI(wrapped)
		return
	}
	wrapped()
}

// runScopedUI 在 UI 主线程执行局部细粒度信号更新并标记 scoped update，
// 防止 250ms 计时类更新触发整页 bodyRev/headerRev/ChromeRev/UIRev 失效。
func (m *Module) runScopedUI(fn func()) {
	if fn == nil {
		return
	}
	wrapped := func() {
		uikit.MarkScopedUpdate()
		fn()
	}
	if m.host != nil {
		m.host.UpdateUI(wrapped)
		return
	}
	uikit.RunCoalescedUI(wrapped)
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

func (m *Module) effectiveLocale() string {
	if m.host != nil {
		if loc := m.host.EffectiveLocale(); loc != "" {
			return loc
		}
	}
	return i18n.Active()
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (m *Module) kvLabelWidth(cjkW, nonCJKW float32) float32 {
	return uikit.KVLabelWidth(m.effectiveLocale(), cjkW, nonCJKW)
}

func (m *Module) coreModalWidth(cjkW, nonCJKDelta float32) float32 {
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	if c := ui.Current(); c != nil {
		winW := c.Size().Get().Width
		if winW > 0 && winW-32 < w {
			w = max(float32(300), winW-32)
		}
	}
	return w
}

func (m *Module) formatDateTime(t time.Time) string {
	loc := time.Local
	if m.host != nil {
		loc = m.host.Config().EffectiveLocation()
	}
	return uikit.FormatDateTime(t, loc)
}

func (m *Module) moduleQuery() string {
	if m.host == nil || m.host.ActiveModule() != host.ModuleEnv {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.host.Query()))
}

func (m *Module) copyToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.cfg().PrivacyMask {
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

func (m *Module) openLocalPathInExplorer(p string) {
	target := strings.TrimSpace(p)
	if target == "" {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_env_toast_open_dir_demo"), target, "info")
		return
	}
	if err := registry.OpenInExplorer(target); err != nil {
		m.toast(i18n.T("t_env_toast_open_dir_failed"), i18n.FormatError(err), "warning")
	}
}

func (m *Module) runInstallCommandInTerminal(title, command string, env envscan.Environment, external bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return
	}
	if m.host == nil || m.host.Terminal() == nil {
		return
	}
	req := host.TerminalLaunchRequest{
		Title:         title,
		WorkDir:       env.HomeDir,
		Command:       cmd,
		Env:           env,
		ForceExternal: external,
	}
	if err := m.host.Terminal().Open(req); err != nil {
		m.toast(i18n.T("t_env_toast_term_launch_failed"), i18n.FormatError(err), "error")
		return
	}
	if external {
		m.toast(i18n.T("t_env_toast_term_ext_started"), i18n.Tf("t_env_toast_term_ext_desc", i18n.Args{"title": title}), "info")
	} else {
		m.toast(i18n.T("t_env_toast_term_emb_started"), i18n.Tf("t_env_toast_term_emb_desc", i18n.Args{"title": title}), "info")
	}
}

func (m *Module) ensureProxyConfigBackground() netproxy.ProxyConfig {
	m.proxyMu.Lock()
	if !m.proxyCacheAt.IsZero() && time.Since(m.proxyCacheAt) <= 30*time.Second {
		cfg := m.proxyCacheCfg
		m.proxyMu.Unlock()
		return cfg
	}
	m.proxyMu.Unlock()

	m.proxyRefreshMu.Lock()
	defer m.proxyRefreshMu.Unlock()

	m.proxyMu.Lock()
	if !m.proxyCacheAt.IsZero() && time.Since(m.proxyCacheAt) <= 30*time.Second {
		cfg := m.proxyCacheCfg
		m.proxyMu.Unlock()
		return cfg
	}
	m.proxyMu.Unlock()

	cfg := netproxy.DetectProxyConfig()
	key := strings.TrimSpace(cfg.EffectiveProxy)

	m.proxyMu.Lock()
	changed := m.proxyCacheKey != "" && m.proxyCacheKey != key
	m.proxyCacheCfg = cfg
	m.proxyCacheKey = key
	m.proxyCacheAt = time.Now()
	m.proxyMu.Unlock()

	if changed {
		m.updateUI(func() { m.bodyRev.Bump() })
	}
	return cfg
}

func (m *Module) cachedProxyKeyNonBlocking() string {
	m.proxyMu.Lock()
	key := m.proxyCacheKey
	needRefresh := !m.proxyProbing && (m.proxyCacheAt.IsZero() || time.Since(m.proxyCacheAt) > 30*time.Second)
	if needRefresh {
		m.proxyProbing = true
	}
	m.proxyMu.Unlock()

	if needRefresh {
		go func() {
			defer func() {
				m.proxyMu.Lock()
				m.proxyProbing = false
				m.proxyMu.Unlock()
			}()
			_ = m.ensureProxyConfigBackground()
		}()
	}
	return key
}

func (m *Module) lookupOrQueueSiteFavicon(request uikit.SiteFaviconRequest) (ui.ImageSource, bool) {
	if img, ok := uikit.LookupOrQueueSiteFavicon(request, uikit.SiteFaviconLookupOptions{Disabled: true}); ok {
		return img, true
	}
	if m.isDemo() || m.disableDesktop() {
		return nil, false
	}
	proxyKey := m.cachedProxyKeyNonBlocking()
	return uikit.LookupOrQueueSiteFavicon(request, uikit.SiteFaviconLookupOptions{
		Disabled:      false,
		DataDir:       m.dataDir(),
		ProxyCacheKey: proxyKey,
		BuildClient: func() (*http.Client, error) {
			proxyURL := strings.TrimSpace(m.ensureProxyConfigBackground().EffectiveProxy)
			tr := &http.Transport{}
			if proxyURL != "" {
				if parsed, err := url.Parse(proxyURL); err == nil {
					tr.Proxy = http.ProxyURL(parsed)
				}
			} else {
				tr.Proxy = http.ProxyFromEnvironment
			}
			return &http.Client{Transport: tr, Timeout: 4500 * time.Millisecond}, nil
		},
		OnLoaded: func() { m.updateUI(func() {}) },
	})
}

func (m *Module) renderEnvToolIcon(p uikit.Palette, id, name, agentID, homepage, exePath string, boxSize float32) {
	uikit.RenderEnvToolIcon(p, id, name, agentID, homepage, exePath, boxSize, uikit.EnvToolIconCallbacks{
		LookupFavicon: m.lookupOrQueueSiteFavicon,
	})
}

func (m *Module) resolveEnvOSFamily(envID, envLabel string) string {
	id := strings.ToLower(strings.TrimSpace(envID))
	switch id {
	case "wsl", "ssh":
		return "linux"
	}
	if m.host != nil {
		for _, env := range m.host.Environments() {
			if strings.EqualFold(env.ID, id) {
				if env.OSFamily != "" {
					return env.OSFamily
				}
				fam, _ := envscan.ResolveOSInfo(env.Kind, env.Distro, env.ID, env.Label, envscan.OSReleaseInfo{})
				return fam
			}
		}
		if id == "windows" {
			for _, env := range m.host.Environments() {
				if env.Kind == envscan.KindWindows && env.OSFamily != "" {
					return env.OSFamily
				}
			}
			return "windows10"
		}
	}
	kind := envscan.KindLinux
	if strings.HasPrefix(id, "wsl:") {
		kind = envscan.KindWSL
	}
	fam, _ := envscan.ResolveOSInfo(kind, "", envID, envLabel, envscan.OSReleaseInfo{})
	return fam
}

func (m *Module) windowsHostEnv() envscan.Environment {
	if m.host != nil {
		for _, e := range m.host.Environments() {
			if e.Kind == envscan.KindWindows {
				return e
			}
		}
	}
	return envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
}

func (m *Module) hasDiscoveredAgentInEnv(envID, agentID string) bool {
	agentSvc, ok := host.UseService[registry.AgentRuntimePort](m.host)
	if !ok || agentSvc == nil {
		return false
	}
	for _, ag := range agentSvc.Agents() {
		if ag.Installed && ag.Env.ID == envID && ag.Spec.ID == agentID {
			return true
		}
	}
	return false
}

func isKnownRuntimeID(id string) bool {
	switch id {
	case "node", "python", "go", "java", "rust", "php", "dotnet", "bun", "swift", "android":
		return true
	default:
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func envStoreStatusExePath(st envmgr.DevStoreStatus) string {
	p := strings.TrimSpace(st.InstallPath)
	if strings.HasSuffix(strings.ToLower(p), ".exe") {
		return p
	}
	return ""
}

func formatCountBadge(n int) string {
	return fmt.Sprintf("%d", n)
}

// ScanWindowsEcoCaches 实现 host.EcoCachePort，向垃圾清理等模块暴露零水平依赖的开发生态缓存摘要。
func (m *Module) ScanWindowsEcoCaches(parent context.Context) []host.EcoCacheItemSummary {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	rep := envmgr.ScanEcoCaches(ctx, m.windowsHostEnv())
	out := make([]host.EcoCacheItemSummary, 0, len(rep.Entries))
	for _, e := range rep.Entries {
		if !e.Exists || e.SizeBytes <= 0 {
			continue
		}
		out = append(out, host.EcoCacheItemSummary{
			ID:             e.ID,
			Name:           e.Name,
			Ecosystem:      e.Ecosystem,
			Path:           e.Path,
			SizeBytes:      e.SizeBytes,
			FileCount:      e.FileCount,
			CleanCmd:       e.CleanCmd,
			Caution:        e.Caution,
			CanDirectClean: e.CanDirectClean,
		})
	}
	return out
}

// CleanWindowsEcoCache 实现 host.EcoCachePort，委托原生开发生态清理命令或安全缓存清理。
func (m *Module) CleanWindowsEcoCache(parent context.Context, id string) (int64, error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	winEnv := m.windowsHostEnv()
	rep := envmgr.ScanEcoCaches(ctx, winEnv)
	for _, e := range rep.Entries {
		if e.ID == id {
			res, err := envmgr.CleanEcoCache(ctx, winEnv, e)
			return res.FreedBytes, err
		}
	}
	return 0, fmt.Errorf("eco cache entry not found: %s", id)
}
