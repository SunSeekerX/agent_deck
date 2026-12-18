package ui

import (
	"context"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
)

// Module 是 Windows 调优与系统运维（WinTweak / Defender 开发者排除 / 开机启动项）的独立垂直业务积木。
type Module struct {
	host        host.HostContext
	wtWS        winTweakState
	sysOps      *sysOpsUIState
	advisor     *advisorUIState
	headerRev   uikit.Rev
	tabRev      uikit.Rev
	bodyRev     uikit.Rev
	defenderRev uikit.Rev
	startupRev  uikit.Rev
	advisorRev  uikit.Rev
}

func (m *Module) bumpHeader() {
	m.headerRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpBody() {
	m.bodyRev.Bump()
}

func (m *Module) bumpAll() {
	m.headerRev.Bump()
	m.bodyRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpDefender() {
	m.defenderRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpStartup() {
	m.startupRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpAdvisor() {
	m.advisorRev.Bump()
	uikit.BumpChrome()
}

var (
	_ host.Feature         = (*Module)(nil)
	_ host.LifecycleHook   = (*Module)(nil)
	_ host.CommandProvider = (*Module)(nil)
	_ host.DemoLoader      = (*Module)(nil)
	_ host.RouteReceiver   = (*Module)(nil)
)

// New 创建独立的 Windows 调优与系统运维 UI 积木实例。
func New() *Module {
	return &Module{
		wtWS:    defaultWinTweakState(),
		sysOps:  defaultSysOpsUIState(),
		advisor: defaultAdvisorUIState(),
	}
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleWinTweak
}

// Meta 返回导航轨元数据、快捷键提示与实时加载/修改计数徽标。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleWinTweak,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_wintweak",
		DescKey:      "t_nav_module_wintweak_desc",
		Icon:         uikit.IconSliders,
		ShortcutHint: "Ctrl+Shift+W",
		Loading: func() bool {
			return m.IsLoading()
		},
		AccentDot: func() bool {
			mod, _ := m.countModifiedWinTweaks()
			return mod > 0
		},
		Badge: func() string {
			return m.winTweakModuleBadge()
		},
	}
}

// Init 绑定宿主受控上下文并按运行模式初始化演示或真实后端服务。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if m.wtWS.Expanded == nil {
		m.wtWS.Expanded = map[string]bool{}
	}
	if m.wtWS.DemoSnapStore == nil {
		m.wtWS.DemoSnapStore = map[string]map[string]string{}
	}
	if m.wtWS.RiskFilter == "" {
		m.wtWS.RiskFilter = "all"
	}
	m.ensureSysOpsUI()
	m.ensureAdvisorUI()

	if m.isDemo() {
		m.LoadDemoData()
		return nil
	}
	m.initWinTweakReal()
	if h != nil && !h.DisableDesktop() && h.ActiveModule() == host.ModuleWinTweak {
		m.EnsureScanned()
	}
	return nil
}

// Render 渲染 Windows 调优、Defender 开发者排除与开机启动项管理主视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderWinTweakModule(p)
}

// OnEnter 在切入模块时按需触发系统态势扫描与当前子页签数据加载。
func (m *Module) OnEnter() {
	m.EnsureScanned()
	switch m.wtWS.Tab {
	case winTweakTabTools:
		m.RefreshIMECleanupAsync(false)
	case winTweakTabDefender:
		m.ensureDefenderExclusionsLoaded()
	case winTweakTabStartup:
		m.ensureStartupItemsLoaded()
	case winTweakTabAdvisor:
		m.ensureAdvisorLoaded()
	}
}

// OnLeave 在切出模块时保留状态以便快速切回。
func (m *Module) OnLeave() {}

// BeforeQuit 在输入法变更和快照写入完成前保护当前操作。
func (m *Module) BeforeQuit(sessionEnding bool) *host.QuitBlocker {
	if !sessionEnding && m.sysOps != nil && m.sysOps.IMEBusy {
		return &host.QuitBlocker{ModuleID: host.ModuleWinTweak, WaitOnly: true, Reason: i18n.T("t_sysops_ime_card_title") + " · " + i18n.T("t_wintweak_ui_busy")}
	}
	return nil
}

// Shutdown 有序取消模块内活跃的后台探测任务。
func (m *Module) Shutdown(_ context.Context) error {
	if m.sysOps != nil {
		m.sysOps.DefenderRunner.Cancel()
		m.sysOps.StartupRunner.Cancel()
		m.sysOps.IMERunner.Cancel()
	}
	if m.advisor != nil {
		m.advisor.ScanRunner.Cancel()
		m.advisor.ApplyRunner.Cancel()
	}
	return nil
}

// OnNavigate 支持通过路由参数直达指定子页签（整型索引或语义名称）。
func (m *Module) OnNavigate(payload any) {
	switch v := payload.(type) {
	case int:
		if v >= winTweakTabOverview && v <= winTweakTabAdvisor {
			m.wtWS.Tab = v
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "overview":
			m.wtWS.Tab = winTweakTabOverview
		case "ui", "explorer":
			m.wtWS.Tab = winTweakTabUI
		case "privacy", "ai":
			m.wtWS.Tab = winTweakTabPrivacy
		case "system", "dev", "perf":
			m.wtWS.Tab = winTweakTabSystem
		case "apps", "appx", "winget":
			m.wtWS.Tab = winTweakTabApps
		case "tools", "cleanup", "snapshots":
			m.wtWS.Tab = winTweakTabTools
		case "defender", "exclusions":
			m.wtWS.Tab = winTweakTabDefender
			m.ensureDefenderExclusionsLoaded()
		case "startup", "autorun":
			m.wtWS.Tab = winTweakTabStartup
			m.ensureStartupItemsLoaded()
		case "advisor", "health", "diagnose":
			m.wtWS.Tab = winTweakTabAdvisor
			m.ensureAdvisorLoaded()
		}
	}
	m.tabRev.Bump()
}

// LoadDemoData 加载演示模式下的 WinTweak、Defender 与开机启动项数据。
func (m *Module) LoadDemoData() {
	m.initWinTweakDemo()
	st := m.ensureSysOpsUI()
	st.DefenderLoaded = false
	st.StartupLoaded = false
	m.ensureDefenderExclusionsLoaded()
	m.ensureStartupItemsLoaded()
	m.loadAdvisorDemoData()
	m.bumpAll()
	m.defenderRev.Bump()
	m.startupRev.Bump()
	m.advisorRev.Bump()
}

// RefreshDemoLocalizedData 在语言热切换时重新本地化演示数据。
func (m *Module) RefreshDemoLocalizedData() {
	m.refreshDemoWinTweakLocalized()
	m.bumpAll()
	m.tabRev.Bump()
	m.defenderRev.Bump()
	m.startupRev.Bump()
	m.advisorRev.Bump()
}

// Commands 向全局命令面板贡献 Windows 调优与系统运维快捷动作。
func (m *Module) Commands() []host.CommandAction {
	catAction := "action"
	badgeAction := i18n.T("t_palette_cat_action")
	return []host.CommandAction{
		{
			ID:       "wintweak.scan",
			Category: catAction,
			Title:    i18n.T("t_nav_module_wintweak") + " · " + i18n.T("t_sysops_start_btn_refresh"),
			Subtitle: i18n.T("t_nav_module_wintweak_desc"),
			Badge:    badgeAction,
			Keywords: "wintweak windows scan refresh tweak optimize ucpd",
			Icon:     uikit.IconSliders,
			Priority: 76,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleWinTweak, nil)
				}
				m.ScanWinTweakAsync(true)
			},
		},
		{
			ID:       "wintweak.restart_explorer",
			Category: catAction,
			Title:    i18n.T("t_wintweak_ui_btn_restart_explorer"),
			Subtitle: i18n.T("t_wintweak_msg_exp_title"),
			Badge:    badgeAction,
			Keywords: "explorer restart taskbar shell windows wintweak",
			Icon:     uikit.IconRefresh,
			Priority: 74,
			Execute: func() {
				m.RequestRestartExplorer()
			},
		},
		{
			ID:       "wintweak.flush_dns",
			Category: catAction,
			Title:    i18n.T("t_wintweak_ui_btn_flush_dns"),
			Subtitle: i18n.T("t_wintweak_ui_quicktools_title"),
			Badge:    badgeAction,
			Keywords: "dns flush cache ipconfig network windows wintweak",
			Icon:     uikit.IconNetwork,
			Priority: 72,
			Execute: func() {
				m.RunFlushDNSAsync()
			},
		},
		{
			ID:       "wintweak.refresh_icon_cache",
			Category: catAction,
			Title:    i18n.T("t_wintweak_ui_btn_refresh_icon"),
			Subtitle: i18n.T("t_wintweak_ui_quicktools_title"),
			Badge:    badgeAction,
			Keywords: "icon cache rebuild refresh windows wintweak",
			Icon:     uikit.IconRefresh,
			Priority: 70,
			Execute: func() {
				m.RunRefreshIconCacheAsync()
			},
		},
		{
			ID:       "wintweak.create_restore_point",
			Category: catAction,
			Title:    i18n.T("t_wintweak_ui_btn_restore_point"),
			Subtitle: i18n.T("t_wintweak_msg_rp_title"),
			Badge:    badgeAction,
			Keywords: "restore point checkpoint backup windows recovery wintweak",
			Icon:     uikit.IconShield,
			Priority: 73,
			Execute: func() {
				m.RequestCreateRestorePoint()
			},
		},
		{
			ID:       "wintweak.defender_exclusions",
			Category: catAction,
			Title:    i18n.T("t_sysops_def_title"),
			Subtitle: i18n.T("t_sysops_def_desc"),
			Badge:    badgeAction,
			Keywords: "defender exclusion antivirus dev speed cargo gradle gobuild windows",
			Icon:     uikit.IconShield,
			Priority: 75,
			Execute: func() {
				m.wtWS.Tab = winTweakTabDefender
				if m.host != nil {
					m.host.Navigate(host.ModuleWinTweak, "defender")
				}
				m.ensureDefenderExclusionsLoaded()
			},
		},
		{
			ID:       "wintweak.startup_items",
			Category: catAction,
			Title:    i18n.T("t_sysops_start_title"),
			Subtitle: i18n.T("t_sysops_start_desc"),
			Badge:    badgeAction,
			Keywords: "startup autorun boot registry run hkcu hklm windows",
			Icon:     uikit.IconPlay,
			Priority: 74,
			Execute: func() {
				m.wtWS.Tab = winTweakTabStartup
				if m.host != nil {
					m.host.Navigate(host.ModuleWinTweak, "startup")
				}
				m.ensureStartupItemsLoaded()
			},
		},
		{
			ID:       "wintweak.advisor_scan",
			Category: catAction,
			Title:    i18n.T("t_winopt_tab_advisor"),
			Subtitle: i18n.T("t_winopt_cmd_subtitle"),
			Badge:    badgeAction,
			Keywords: "advisor health diagnose bufferbloat usb browser pagefile optimize windows",
			Icon:     uikit.IconMonitor,
			Priority: 77,
			Execute: func() {
				m.wtWS.Tab = winTweakTabAdvisor
				if m.host != nil {
					m.host.Navigate(host.ModuleWinTweak, "advisor")
				}
				m.ensureAdvisorLoaded()
			},
		},
	}
}

// --- 宿主上下文轻量封装 ---

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
}

func (m *Module) snapDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.SnapDir()
}

func (m *Module) dataDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.DataDir()
}

func (m *Module) config() appcfg.Config {
	if m.host == nil {
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Module) updateUI(fn func()) {
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	if fn != nil {
		fn()
	}
}

func (m *Module) toast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{
			Title:       title,
			Description: desc,
			Kind:        kind,
		})
	}
}

func (m *Module) confirm(spec host.ConfirmSpec) {
	if m.host != nil {
		m.host.Confirm(spec)
	}
}

func (m *Module) copyText(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if !m.disableDesktop() {
		mygo.Clipboard.WriteText(val)
	}
	if m.host != nil {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.config().PrivacyMask {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
}

func (m *Module) formatDateTimeWithTZ(t time.Time) string {
	cfg := m.config()
	return uikit.FormatDateTimeWithTZ(t, cfg.EffectiveLocation(), cfg.NormalizedTimeZone())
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

func (m *Module) runCommandInTerminal(title, command string, env envscan.Environment, external bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return
	}
	if m.host == nil || m.host.Terminal() == nil {
		m.toast(i18n.T("t_env_toast_term_launch_failed"), i18n.T("t_cmdguide_toast_no_term_title"), "error")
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
