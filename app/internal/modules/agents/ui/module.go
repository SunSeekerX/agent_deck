package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

// RoutePayload 描述跳转至 Agent 配置页时的结构化路由参数。
type RoutePayload struct {
	AgentKey   string
	EnvFilter  string
	FormFilter string
	OpenEditor bool
	SubTab     int
	FileIndex  int
}

// Module 实现「Agent 配置管理、快捷方案切换与官方更新」垂直业务积木，
// 并向宿主注册 L2 registry.AgentRuntimePort 服务端口与 Supported Agents 轻量视图。
type Module struct {
	host host.HostContext

	// 实时发现数据与只读缓存（通过 AgentRuntimePort 向其他业务积木暴露）
	agents         []registry.DiscoveredAgent
	agentVersions  map[string]registry.AgentVersionInfo
	configProfiles []registry.ConfigProfile
	savedAccounts  []registry.SavedOAuthAccount
	mcpServers     []appcfg.MCPServerConfig
	ruleFiles      []model.RuleFile
	skills         []model.SkillEntry

	// 配置方案按 (envID, agentID) 预构建索引，避免 View() 中 O(A × P) 线性遍历
	configProfilesByAgent    map[string][]registry.ConfigProfile
	configProfilesIndexLen   int
	configProfilesIndexFirst *registry.ConfigProfile
	lastActiveProfileByAgent map[string]string

	// 扫描状态
	scanning   bool
	scanStage  string
	scanSeq    uint64
	discoverFn func([]envscan.Environment, []appcfg.CustomConfigEntry, map[string]string) []registry.DiscoveredAgent

	// 后台重启与 0Hz Tick 需求判定原子快照
	restartingAgentCount atomic.Int32
	gracefulRestartFn    func(registry.AgentSpec) error
	tickDemo             atomic.Bool
	tickWatchIntervalSec atomic.Int32

	// 版本探测与更新追踪状态
	agentVersionGen         uint64
	agentVersionAppliedGen  map[string]uint64
	agentVersionChecking    bool
	agentVersionChecked     bool
	pendingAgentUpdates     map[string]time.Time
	pendingAgentUpdateCount atomic.Int32
	agentPendingRefreshing  bool
	agentVersionCheckFn     func(context.Context, []registry.DiscoveredAgent, registry.VersionCheckOptions) map[string]registry.AgentVersionInfo
	agentUpdatePreflightFn  func(registry.DiscoveredAgent, registry.UpdateOption) (registry.AgentUpdatePreflight, error)

	versionCancelMu sync.Mutex
	versionCancel   context.CancelFunc

	// 页面多维正交筛选状态
	agentEnvFilter     string
	agentFilter        string
	agentFormFilter    string
	agentCoreOnly      bool
	agentRunningOnly   bool
	agentUpdatableOnly bool
	supportedFilter    string

	// 编辑抽屉与文件外部修改监听快照
	editorDrawer       editorDrawerState
	agentEditorLoadGen uint64
	editorWatchMu      sync.Mutex
	editorWatchOpen    bool
	editorWatchRem     bool
	editorWatchPath    string
	editorWatchMtime   time.Time
	editorWatchClosed  bool

	// 模态弹窗与内联端点工具状态
	profileModal          configProfileModalState
	localTplModal         localTemplatesModalState
	agentUpdateModal      agentUpdateModalState
	customCfgModal        customConfigModalState
	clientReloadModal     clientReloadModalState
	uninstallModal        agentUninstallModalState
	installModal          agentInstallModalState
	pendingAgentLifecycle map[string]pendingLifecycleEntry
	pendingLifecycleCount atomic.Int32
	inspectUninstallFn    func(context.Context, registry.DiscoveredAgent, []registry.DiscoveredAgent) registry.AgentUninstallInspection
	executeUninstallFn    func(context.Context, registry.DiscoveredAgent, registry.AgentUninstallPlan, registry.UninstallExecOptions) registry.AgentUninstallResult
	clientReloadPlanSeq   uint64
	pendingReloadPlan     *registry.ClientReloadPlan
	clientReloadEvalFn    func(registry.ClientReloadRequest) registry.ClientReloadPlan
	clientReloadExecFn    func(registry.AffectedRunningClient, registry.ClientActionMode, envscan.Environment) registry.ClientReloadActionResult
	editorTools           endpointToolState
	profileTools          endpointToolState
	endpointOpSeq         uint64
	fetchModelsFn         func(context.Context, appcfg.Protocol, string, string) (endpointFetchResult, error)

	// 演示模式内存态文件映射
	demoFiles map[string]string

	// 按子域拆分的细粒度响应式版本号（彻底替代粗粒度全局 UIRev 串扰）
	listRev            uikit.Rev
	editorRev          uikit.Rev
	modalRev           uikit.Rev
	localTplPreviewRev uikit.Rev
	versionRev         uikit.Rev
	uninstallRev       uikit.Rev

	// 事件总线退订句柄
	unsubLocale     func()
	unsubConfig     func()
	unsubRelock     func()
	unsubGateway    func()
	unsubRefresh    func()
	unsubRemoteSync func()
}

func (m *Module) bumpList() {
	m.listRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpEditor() {
	m.syncEditorBasicDraft()
	m.reconcileEditorProfileSync()
	m.editorRev.Bump()
}

func (m *Module) bumpModal() {
	m.modalRev.Bump()
}

func (m *Module) bumpVersions() {
	m.versionRev.Bump()
	m.listRev.Bump()
}

var (
	_ host.Feature              = (*Module)(nil)
	_ host.OverlayProvider      = (*Module)(nil)
	_ host.LifecycleHook        = (*Module)(nil)
	_ host.BackgroundTicker     = (*Module)(nil)
	_ host.TickNeedChecker      = (*Module)(nil)
	_ host.CommandProvider      = (*Module)(nil)
	_ host.RouteReceiver        = (*Module)(nil)
	_ host.DemoLoader           = (*Module)(nil)
	_ registry.AgentRuntimePort = (*Module)(nil)
	_ registry.ClientReloadPort = (*Module)(nil)
	_ host.EditorPort           = (*Module)(nil)
)

// New 创建独立的 Agent 配置与生态管理垂直业务积木实例。
func New() *Module {
	return &Module{
		agentEnvFilter:         "all",
		agentFilter:            "all",
		agentFormFilter:        "all",
		supportedFilter:        "all",
		agentVersions:            map[string]registry.AgentVersionInfo{},
		agentVersionAppliedGen:   map[string]uint64{},
		pendingAgentUpdates:      map[string]time.Time{},
		pendingAgentLifecycle:    map[string]pendingLifecycleEntry{},
		demoFiles:                map[string]string{},
		lastActiveProfileByAgent: map[string]string{},
		editorDrawer: editorDrawerState{
			SoftWrap: true,
		},
		customCfgModal: customConfigModalState{
			EditIndex: -1,
			Format:    "json",
		},
	}
}

// ID 返回模块全局唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleAgents
}

// Meta 返回侧栏导航轨展示、快捷键与已检出 Agent 数量角标。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleAgents,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_agents",
		DescKey:      "t_nav_module_agents_desc",
		Icon:         uikit.IconAgents,
		ShortcutKey:  ui.Key1,
		ShortcutHint: "Ctrl+1",
		Loading: func() bool {
			return m.scanning
		},
		Badge: func() string {
			if n := m.installedAgentCount(); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			return ""
		},
	}
}

// Init 绑定宿主上下文、注册 L2 AgentRuntimePort 跨模块服务、载入初始配置方案并订阅全局事件。
func (m *Module) Init(h host.HostContext) error {
	m.clearSubscriptions()
	m.host = h
	if m.agentVersions == nil {
		m.agentVersions = map[string]registry.AgentVersionInfo{}
	}
	if m.agentVersionAppliedGen == nil {
		m.agentVersionAppliedGen = map[string]uint64{}
	}
	if m.pendingAgentUpdates == nil {
		m.pendingAgentUpdates = map[string]time.Time{}
	}
	if m.pendingAgentLifecycle == nil {
		m.pendingAgentLifecycle = map[string]pendingLifecycleEntry{}
	}
	if m.demoFiles == nil {
		m.demoFiles = map[string]string{}
	}
	if m.lastActiveProfileByAgent == nil {
		m.lastActiveProfileByAgent = map[string]string{}
	}
	if m.agentEnvFilter == "" {
		m.agentEnvFilter = "all"
	}
	if m.agentFilter == "" {
		m.agentFilter = "all"
	}
	if m.agentFormFilter == "" {
		m.agentFormFilter = "all"
	}
	if m.supportedFilter == "" {
		m.supportedFilter = "all"
	}
	if m.customCfgModal.Format == "" {
		m.customCfgModal.EditIndex = -1
		m.customCfgModal.Format = "json"
	}

	m.editorWatchMu.Lock()
	m.editorWatchClosed = false
	m.editorWatchMu.Unlock()

	if h == nil {
		return nil
	}

	host.ProvideService[registry.AgentRuntimePort](h, m)
	host.ProvideService[registry.ClientReloadPort](h, m)
	m.registerRemoteFileRollback()
	m.mcpServers = append([]appcfg.MCPServerConfig(nil), h.Config().MCPServers...)
	m.syncTickConfigAtoms()

	if bus := h.Events(); bus != nil {
		m.unsubLocale = uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
			if m.isDemo() {
				m.RefreshDemoLocalizedData()
			}
			m.listRev.Bump()
			m.editorRev.Bump()
			m.modalRev.Bump()
			m.uninstallRev.Bump()
		})
		m.unsubRelock = uistore.Subscribe(bus, func(host.PrivacyRelockEvent) { m.relockPrivacy() })
		m.unsubConfig = uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
			if m.host != nil {
				m.mcpServers = append([]appcfg.MCPServerConfig(nil), m.host.Config().MCPServers...)
			}
			if m.privacyMask() {
				m.editorDrawer.ShowAPIKey = false
				m.editorDrawer.RevealRawForEdit = false
				m.profileModal.ShowAPIKey = false
			}
			m.syncTickConfigAtoms()
			m.listRev.Bump()
			m.editorRev.Bump()
			m.modalRev.Bump()
			m.uninstallRev.Bump()
		})
		m.unsubGateway = uistore.Subscribe(bus, func(_ host.GatewayStateChangedEvent) {
			// 网关启停时保持界面立即响应，无需同步阻塞扫描
			m.listRev.Bump()
			m.editorRev.Bump()
		})
		m.unsubRefresh = uistore.Subscribe(bus, func(ev host.RefreshRequestedEvent) {
			if m.isDemo() {
				return
			}
			m.RefreshAgentsForEnvsAsync(ev.Environments)
		})
		m.unsubRemoteSync = uistore.Subscribe(bus, func(ev host.RemoteHostSyncEvent) {
			if m.isDemo() {
				return
			}
			m.mergeRemoteAgentsForEnv(ev.Env.ID)
		})
	}

	if h.IsDemo() {
		m.LoadDemoData()
		return nil
	}

	if dataDir := m.dataDir(); dataDir != "" {
		if profs, err := registry.ListConfigProfiles(dataDir); err == nil {
			m.configProfiles = profs
			m.rebuildConfigProfilesIndexLocked()
		}
		if accs, err := registry.ListSavedAccounts(dataDir); err == nil {
			m.savedAccounts = accs
		}
	}
	return nil
}

// Render 渲染「Agent 配置管理」主页面视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderAgentsModule(p)
}

// RegisterOverlays 向宿主统一浮层栈注册编辑弹窗、配置方案弹窗、官方更新弹窗与自定义配置纳管弹窗。
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "agents_editor_drawer",
		Kind:  uistore.OverlayDrawer,
		Order: 20,
		IsOpen: func() bool {
			return m.editorDrawer.Open
		},
		OnEscape: func() bool {
			if !m.editorDrawer.Open {
				return false
			}
			if m.editorDrawer.Saving || m.editorDrawer.Loading {
				uikit.TriggerDialogMaskShake("agents_editor_drawer")
				return true
			}
			m.CloseEditorDrawer()
			if m.editorDrawer.Open {
				uikit.TriggerDialogMaskShake("agents_editor_drawer")
			}
			return true
		},
		Render: m.renderEditorDrawer,
	})
	stack.Register(host.OverlaySpec{
		ID:    "agents_profile_modal",
		Kind:  uistore.OverlayModal,
		Order: 32,
		IsOpen: func() bool {
			return m.profileModal.Open
		},
		OnEscape: func() bool {
			if !m.profileModal.Open {
				return false
			}
			m.closeProfileModal()
			m.bumpModal()
			return true
		},
		Render: m.renderConfigProfileModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "agents_update_modal",
		Kind:  uistore.OverlayModal,
		Order: 33,
		IsOpen: func() bool {
			return m.agentUpdateModal.Open
		},
		OnEscape: func() bool {
			if !m.agentUpdateModal.Open {
				return false
			}
			m.agentUpdateModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderAgentUpdateModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "agents_install_modal",
		Kind:  uistore.OverlayModal,
		Order: 34,
		IsOpen: func() bool {
			return m.installModal.Open
		},
		OnEscape: func() bool {
			if !m.installModal.Open {
				return false
			}
			m.closeInstallModal()
			return true
		},
		Render: m.renderAgentInstallModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "agents_custom_cfg_modal",
		Kind:  uistore.OverlayModal,
		Order: 36,
		IsOpen: func() bool {
			return m.customCfgModal.Open
		},
		OnEscape: func() bool {
			if !m.customCfgModal.Open {
				return false
			}
			m.customCfgModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderCustomConfigModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "agents_local_templates_modal",
		Kind:  uistore.OverlayModal,
		Order: 37,
		IsOpen: func() bool {
			return m.localTplModal.Open
		},
		OnEscape: func() bool {
			if !m.localTplModal.Open {
				return false
			}
			m.localTplModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderLocalTemplatesModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "agents_client_reload_modal",
		Kind:  uistore.OverlayModal,
		Order: 38,
		IsOpen: func() bool {
			return m.clientReloadModal.Open
		},
		OnEscape: func() bool {
			if !m.clientReloadModal.Open {
				return false
			}
			if m.clientReloadModal.BusyClientID != "" || m.clientReloadModal.BatchBusy {
				uikit.TriggerDialogMaskShake("agents_client_reload_modal")
				return true
			}
			m.closeClientReloadModal()
			return true
		},
		Render: m.renderClientReloadModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "agents_uninstall_modal",
		Kind:  uistore.OverlayModal,
		Order: 39,
		IsOpen: func() bool {
			return m.uninstallModal.Open
		},
		OnEscape: func() bool {
			if !m.uninstallModal.Open {
				return false
			}
			if m.uninstallModal.Running {
				uikit.TriggerDialogMaskShake("agents_uninstall_modal")
				return true
			}
			m.closeUninstallModal()
			return true
		},
		Render: m.renderAgentUninstallModal,
	})
}

// OnEnter 切入 Agent 配置页时按需触发版本探测并刷新待追踪的官方更新状态。
func (m *Module) OnEnter() {
	m.ensureAgentVersionsProbed()
	m.refreshPendingAgentVersionsAsync()
}

// OnLeave 切出 Agent 配置页时回调。
func (m *Module) OnLeave() { m.relockPrivacy() }

func (m *Module) relockPrivacy() {
	if m.editorDrawer.ShowAPIKey || m.editorDrawer.RevealRawForEdit {
		m.editorDrawer.ShowAPIKey = false
		m.editorDrawer.RevealRawForEdit = false
		m.editorRev.Bump()
	}
	if m.profileModal.ShowAPIKey {
		m.profileModal.ShowAPIKey = false
		m.modalRev.Bump()
	}
}

// BeforeQuit 正在执行 Agent 卸载时阻塞退出，防止中断包管理器或文件移除；其余状态无阻塞草稿。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	if m.uninstallModal.Running {
		return &host.QuitBlocker{
			ModuleID: host.ModuleAgents,
			Reason:   i18n.T("t_agents_uninst_quit_blocker"),
			WaitOnly: true,
		}
	}
	return nil
}

// Shutdown 取消在途版本探测与文件外部变更监听，推进异步代次并释放总线订阅。
func (m *Module) Shutdown(_ context.Context) error {
	m.cancelVersionChecks()
	m.scanSeq++
	m.uninstallModal.InspectSeq++
	m.pendingLifecycleCount.Store(0)
	m.agentEditorLoadGen++
	m.cancelEndpointAutoFetch(&m.editorTools)
	m.editorTools.ProbeSeq++
	m.cancelEndpointAutoFetch(&m.profileTools)
	m.profileTools.ProbeSeq++
	m.agentVersionChecking = false
	m.agentPendingRefreshing = false
	m.scanning = false

	m.editorWatchMu.Lock()
	m.editorWatchClosed = true
	m.editorWatchOpen = false
	m.editorWatchMu.Unlock()

	m.clearSubscriptions()
	return nil
}

func (m *Module) syncTickConfigAtoms() {
	m.tickDemo.Store(m.isDemo())
	interval := m.cfg().WatchIntervalSec
	if interval < 2 {
		interval = 4
	} else if interval > 60 {
		interval = 60
	}
	m.tickWatchIntervalSec.Store(int32(interval))
}

func (m *Module) hasActiveEditorWatch() bool {
	m.editorWatchMu.Lock()
	active := !m.editorWatchClosed && m.editorWatchOpen && !m.editorWatchRem &&
		m.editorWatchPath != "" && !m.editorWatchMtime.IsZero()
	m.editorWatchMu.Unlock()
	return active
}

// NeedsUITick 实现 host.TickNeedChecker：空闲状态返回 false（0Hz 零唤醒），
// 仅在编辑抽屉监听本地文件到期、存在待复检官方更新或存在后台优雅重启任务时才允许唤醒 OnTick。
func (m *Module) NeedsUITick(_ time.Time, tick uint64) bool {
	if m == nil || m.tickDemo.Load() {
		return false
	}
	if m.restartingAgentCount.Load() > 0 {
		return true
	}
	if tick > 0 && tick%5 == 0 && (m.pendingAgentUpdateCount.Load() > 0 || m.pendingLifecycleCount.Load() > 0) {
		return true
	}
	watchInterval := int(m.tickWatchIntervalSec.Load())
	if watchInterval < 2 {
		watchInterval = 4
	} else if watchInterval > 60 {
		watchInterval = 60
	}
	if tick > 0 && tick%uint64(watchInterval) == 0 && m.hasActiveEditorWatch() {
		return true
	}
	return false
}

// OnTick 响应宿主低频后台节拍：按 WatchIntervalSec 检测编辑抽屉文件外部改动，并定期复检待追踪的官方更新。
func (m *Module) OnTick(_ time.Time, tickCount int) {
	if m.host == nil || m.isDemo() {
		return
	}
	watchInterval := m.cfg().WatchIntervalSec
	if watchInterval < 2 {
		watchInterval = 4
	} else if watchInterval > 60 {
		watchInterval = 60
	}
	if tickCount > 0 && tickCount%watchInterval == 0 {
		m.checkEditorExternalChangeAsync()
	}
	if tickCount > 0 && tickCount%5 == 0 && m.pendingAgentUpdateCount.Load() > 0 {
		m.refreshPendingAgentVersionsAsync()
	}
	if tickCount > 0 && tickCount%5 == 0 && m.pendingLifecycleCount.Load() > 0 {
		m.pollPendingLifecycleAsync()
	}
}

// OnNavigate 接收来自其他模块或壳层的结构化路由跳转与直达编辑请求。
func (m *Module) OnNavigate(payload any) {
	switch v := payload.(type) {
	case RoutePayload:
		if strings.TrimSpace(v.EnvFilter) != "" {
			m.agentEnvFilter = strings.TrimSpace(v.EnvFilter)
		}
		if strings.TrimSpace(v.FormFilter) != "" {
			m.agentFormFilter = strings.TrimSpace(v.FormFilter)
		}
		if v.OpenEditor && strings.TrimSpace(v.AgentKey) != "" {
			m.openAgentEditorAt(v.AgentKey, v.SubTab, v.FileIndex)
		}
		m.bumpList()
		m.bumpEditor()
	case *RoutePayload:
		if v != nil {
			m.OnNavigate(*v)
		}
	case host.EditorOpenRequest:
		_ = m.OpenFile(v)
	case *host.EditorOpenRequest:
		if v != nil {
			_ = m.OpenFile(*v)
		}
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return
		}
		switch strings.ToLower(trimmed) {
		case "custom_config", "custom_configs":
			m.OpenCustomConfigModal(-1)
			m.bumpModal()
			return
		case "local_templates", "local_models":
			m.OpenLocalTemplatesModal("", "")
			return
		case "all", "windows", "wsl", "ssh":
			m.agentEnvFilter = strings.ToLower(trimmed)
			m.bumpList()
			return
		}
		if _, _, ok := m.findAgentByKey(trimmed); ok {
			m.OpenAgentEditor(trimmed, 0)
			m.bumpEditor()
		}
	}
}

// Commands 向全局命令面板贡献 Agent 配置管理、版本检查、自定义配置与各已检出 Agent 及方案快捷命令。
func (m *Module) Commands() []host.CommandAction {
	const cat = "agent"
	badge := i18n.T("t_nav_module_agents")
	profileBadge := i18n.T("t_profiles_card_label")
	cmds := []host.CommandAction{
		{
			ID:                  "agents.open",
			Category:            cat,
			Title:               i18n.T("t_nav_module_agents"),
			Subtitle:            i18n.T("t_nav_module_agents_desc"),
			Badge:               badge,
			Keywords:            "agents config claude codex gemini grok kiro cursor opencode antigravity",
			LanguageNeutralName: "Agent Configs",
			Icon:                uikit.IconAgents,
			Priority:            78,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAgents, nil)
				}
			},
		},
		{
			ID:                  "agents.check_versions",
			Category:            cat,
			Title:               i18n.T("t_agents_ver_check_btn"),
			Subtitle:            i18n.T("t_agents_ver_modal_title"),
			Badge:               badge,
			Keywords:            "agent version check update upgrade official cli",
			LanguageNeutralName: "Check Agent Updates",
			Icon:                uikit.IconRefresh,
			Priority:            72,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAgents, nil)
				}
				m.checkAgentVersionsAsync(true, false)
				m.bumpVersions()
			},
		},
		{
			ID:                  "agents.custom_configs",
			Category:            cat,
			Title:               i18n.T("t_custom_cfg_modal_title"),
			Subtitle:            i18n.T("t_custom_cfg_list_title"),
			Badge:               badge,
			Keywords:            "custom config file json toml yaml dotenv manage",
			LanguageNeutralName: "Manage Custom Config Files",
			Icon:                uikit.IconSliders,
			Priority:            66,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAgents, nil)
				}
				m.OpenCustomConfigModal(-1)
				m.bumpModal()
			},
		},
		{
			ID:                  "agents.local_templates",
			Category:            cat,
			Title:               i18n.T("t_local_tpl_modal_title"),
			Subtitle:            i18n.T("t_local_tpl_modal_subtitle"),
			Badge:               badge,
			Keywords:            "local model llm template strata llama.cpp ollama lmstudio vllm sglang gguf claude codex opencode",
			LanguageNeutralName: "Local Model Templates",
			Icon:                uikit.IconBolt,
			Priority:            68,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAgents, nil)
				}
				m.OpenLocalTemplatesModal("", "")
			},
		},
		{
			ID:                  "agents.toggle_view_mode",
			Category:            cat,
			Title:               i18n.T("t_agents_cmd_toggle_view_title"),
			Subtitle:            i18n.T("t_agents_cmd_toggle_view_sub"),
			Badge:               badge,
			Keywords:            "view mode grid cards list table layout toggle",
			LanguageNeutralName: "Toggle Agent View Mode",
			Icon:                uikit.IconList,
			Priority:            67,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAgents, nil)
				}
				if m.cfg().NormalizedViewMode() == appcfg.ViewList {
					m.setAgentViewMode(appcfg.ViewGrid)
				} else {
					m.setAgentViewMode(appcfg.ViewList)
				}
			},
		},
		{
			ID:                  "agents.open_supported",
			Category:            cat,
			Title:               i18n.T("t_nav_module_supported"),
			Subtitle:            i18n.T("t_nav_module_supported_desc"),
			Badge:               badge,
			Keywords:            "supported agents catalog cli ide extension install",
			LanguageNeutralName: "Supported Agents Catalog",
			Icon:                uikit.IconLayers,
			Priority:            64,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSupported, nil)
				}
			},
		},
	}

	// 先过滤已安装 Agent 再稳定排序，避免未安装占位项占用配额导致后排 WSL/Windows 已安装 Agent 无法搜到
	installed := make([]registry.DiscoveredAgent, 0, len(m.agents))
	for _, ag := range m.agents {
		if ag.Installed {
			installed = append(installed, ag)
		}
	}
	sort.SliceStable(installed, func(i, j int) bool {
		a, b := installed[i], installed[j]
		if a.Running != b.Running {
			return a.Running
		}
		aCore, bCore := a.Spec.Tier == registry.TierCore, b.Spec.Tier == registry.TierCore
		if aCore != bCore {
			return aCore
		}
		if a.Env.IsPrimary != b.Env.IsPrimary {
			return a.Env.IsPrimary
		}
		return false
	})

	for _, ag := range installed {
		agCopy := ag
		envKw := strings.TrimSpace(agCopy.Env.ID + " " + agCopy.Env.Label + " " + string(agCopy.Env.Kind) + " " + agCopy.Env.Distro)
		cmds = append(cmds, host.CommandAction{
			ID:                  "agents.edit." + agCopy.Key,
			Category:            cat,
			Title:               agCopy.Spec.Name + " · " + i18n.T("t_agents_action_edit"),
			Subtitle:            m.maskEnvLabel(agCopy.Env.Label) + " · " + m.maskPath(agCopy.PrimaryConfigPath),
			Badge:               badge,
			Keywords:            agCopy.Spec.ID + " " + agCopy.Spec.Name + " " + envKw + " config edit",
			LanguageNeutralName: agCopy.Spec.Name + " Edit Config (" + agCopy.Env.Label + ")",
			Icon:                uikit.IconEdit,
			AgentBrand:          agCopy.Spec.ID,
			Priority:            58,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAgents, nil)
				}
				m.OpenAgentEditor(agCopy.Key, 0)
				m.bumpEditor()
			},
		})
		if isAgentRemoteSFTP(agCopy) || len(registry.ProfileTargetFiles(agCopy)) == 0 {
			continue
		}
		for _, prof := range m.configProfilesForAgent(agCopy.Env.ID, agCopy.Spec.ID) {
			profCopy := prof
			cmds = append(cmds, host.CommandAction{
				ID:                  "agents.profile." + agCopy.Key + "." + profCopy.ID,
				Category:            cat,
				Title:               agCopy.Spec.Name + " · " + m.maskFreeText(profCopy.Name),
				Subtitle:            m.maskEnvLabel(agCopy.Env.Label) + " · " + firstNonEmpty(profCopy.Model, m.maskEndpoint(profCopy.BaseURL), i18n.T("t_profiles_action_switch")),
				Badge:               profileBadge,
				Keywords:            agCopy.Spec.ID + " " + agCopy.Spec.Name + " " + profCopy.Name + " " + profCopy.Model + " " + profCopy.BaseURL + " " + envKw + " profile switch",
				LanguageNeutralName: agCopy.Spec.Name + " Switch Profile " + profCopy.Name + " (" + agCopy.Env.Label + ")",
				Icon:                uikit.IconSwitch,
				AgentBrand:          agCopy.Spec.ID,
				Priority:            56,
				Execute: func() {
					if m.host != nil {
						m.host.Navigate(host.ModuleAgents, nil)
					}
					m.switchConfigProfileAsync(agCopy, profCopy)
				},
			})
		}
	}
	return cmds
}

// --- host.EditorPort 实现（供壳层将 HostContext.Editor() 委派至编辑抽屉） ---

// OpenAgentConfig 打开指定 Agent 的配置编辑弹窗并定位到目标配置文件索引。
func (m *Module) OpenAgentConfig(agentKey string, fileIndex int) error {
	if _, _, ok := m.findAgentByKey(agentKey); !ok {
		return fmt.Errorf("agent not found: %s", agentKey)
	}
	m.openAgentEditorAt(agentKey, 0, fileIndex)
	return nil
}

// OpenFile 按 EditorOpenRequest 打开匹配的 Agent 配置文件（优先远端 SFTP 文件，其次按 AgentKey，最后按绝对路径匹配）。
func (m *Module) OpenFile(req host.EditorOpenRequest) error {
	if rh, rp := strings.TrimSpace(req.RemoteHost), strings.TrimSpace(req.RemotePath); rh != "" && rp != "" {
		err := m.OpenRemoteFileInEditor(rh, req.Title, rp, req.SubTab)
		if err == nil {
			m.bumpEditor()
		}
		return err
	}
	if rh, rp, isRemote := parseRemoteURI(strings.TrimSpace(req.Path)); isRemote {
		err := m.OpenRemoteFileInEditor(rh, req.Title, rp, req.SubTab)
		if err == nil {
			m.bumpEditor()
		}
		return err
	}
	if key := strings.TrimSpace(req.AgentKey); key != "" {
		if _, _, ok := m.findAgentByKey(key); ok {
			m.openAgentEditorAt(key, req.SubTab, req.FileIndex)
			return nil
		}
	}
	if targetPath := strings.TrimSpace(req.Path); targetPath != "" {
		for _, ag := range m.agents {
			for idx, f := range ag.Files {
				if strings.EqualFold(strings.TrimSpace(f.AbsPath), targetPath) {
					m.openAgentEditorAt(ag.Key, req.SubTab, idx)
					return nil
				}
			}
		}
	}
	return fmt.Errorf("agent config file not found: %s", firstNonEmpty(req.AgentKey, req.Path))
}

// --- registry.AgentRuntimePort 实现 ---

// Agents 返回已发现 Agent 列表的浅拷贝快照。
func (m *Module) Agents() []registry.DiscoveredAgent {
	return append([]registry.DiscoveredAgent(nil), m.agents...)
}

// AgentVersions 返回版本探测结果映射副本。
func (m *Module) AgentVersions() map[string]registry.AgentVersionInfo {
	out := make(map[string]registry.AgentVersionInfo, len(m.agentVersions))
	for k, v := range m.agentVersions {
		out[k] = v
	}
	return out
}

// ConfigProfiles 返回已保存完整配置方案列表副本。
func (m *Module) ConfigProfiles() []registry.ConfigProfile {
	return append([]registry.ConfigProfile(nil), m.configProfiles...)
}

// SavedAccounts 返回已收藏 OAuth 多账号列表副本。
func (m *Module) SavedAccounts() []registry.SavedOAuthAccount {
	return append([]registry.SavedOAuthAccount(nil), m.savedAccounts...)
}

// MCPServers 返回当前 MCP 服务器配置列表副本（本地为空时委托 RulesRuntimePort）。
func (m *Module) MCPServers() []appcfg.MCPServerConfig {
	if len(m.mcpServers) > 0 {
		return append([]appcfg.MCPServerConfig(nil), m.mcpServers...)
	}
	if rp, ok := host.UseService[host.RulesRuntimePort](m.host); ok && rp != nil {
		if list := rp.MCPServers(); len(list) > 0 {
			return list
		}
	}
	if m.host != nil {
		return append([]appcfg.MCPServerConfig(nil), m.host.Config().MCPServers...)
	}
	return nil
}

// RuleFiles 返回已同步的规则文件快照副本（本地为空时委托 RulesRuntimePort）。
func (m *Module) RuleFiles() []model.RuleFile {
	if len(m.ruleFiles) > 0 {
		return append([]model.RuleFile(nil), m.ruleFiles...)
	}
	if rp, ok := host.UseService[host.RulesRuntimePort](m.host); ok && rp != nil {
		return rp.RuleFiles()
	}
	return nil
}

// Skills 返回已同步的 Skills 快照副本（本地为空时委托 RulesRuntimePort）。
func (m *Module) Skills() []model.SkillEntry {
	if len(m.skills) > 0 {
		return append([]model.SkillEntry(nil), m.skills...)
	}
	if rp, ok := host.UseService[host.RulesRuntimePort](m.host); ok && rp != nil {
		return rp.Skills()
	}
	return nil
}

// RefreshAgents 异步重新扫描全环境 Agent、配置方案与 OAuth 账号库，并发布 AgentsRefreshedEvent。
func (m *Module) RefreshAgents() {
	m.RefreshAgentsAsync()
}

// RefreshProfiles 异步重载本地已保存的完整配置方案并刷新当前命中指纹。
func (m *Module) RefreshProfiles() {
	if m.isDemo() {
		m.syncAgentActiveProfilesLocked()
		m.publishAgentsRefreshed()
		return
	}
	dataDir := m.dataDir()
	if dataDir == "" {
		return
	}
	run := func() {
		list, err := registry.ListConfigProfiles(dataDir)
		if err != nil {
			return
		}
		m.updateUI(func() {
			m.configProfiles = list
			m.syncAgentActiveProfilesLocked()
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
		})
	}
	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

// RefreshAccounts 异步重载本地已收藏 OAuth 账号库并发布 AgentsRefreshedEvent。
func (m *Module) RefreshAccounts() {
	if m.isDemo() {
		m.publishAgentsRefreshed()
		return
	}
	dataDir := m.dataDir()
	if dataDir == "" {
		return
	}
	run := func() {
		list, err := registry.ListSavedAccounts(dataDir)
		if err != nil {
			return
		}
		m.updateUI(func() {
			m.savedAccounts = list
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
		})
	}
	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

// --- 供壳层或单测注入/同步外部扫描结果的受控辅助方法 ---

// SetAgents 同步已发现的 Agent 列表并刷新方案指纹、预计算协议元数据与事件通知。
func (m *Module) SetAgents(list []registry.DiscoveredAgent) {
	m.agents = append([]registry.DiscoveredAgent(nil), list...)
	populateAgentsProtocolNoIO(m.agents)
	m.syncAgentActiveProfilesLocked()
	m.publishAgentsRefreshed()
	m.bumpList()
}

// SetMCPServers 同步 MCP 服务器只读快照（供 AgentRuntimePort 暴露）。
func (m *Module) SetMCPServers(list []appcfg.MCPServerConfig) {
	m.mcpServers = append([]appcfg.MCPServerConfig(nil), list...)
}

// SetRuleFiles 同步 Rules 只读快照（供 AgentRuntimePort 暴露）。
func (m *Module) SetRuleFiles(list []model.RuleFile) {
	m.ruleFiles = append([]model.RuleFile(nil), list...)
}

// SetSkills 同步 Skills 只读快照（供 AgentRuntimePort 暴露）。
func (m *Module) SetSkills(list []model.SkillEntry) {
	m.skills = append([]model.SkillEntry(nil), list...)
}

// SetConfigProfiles 设置配置方案快照并同步命中状态。
func (m *Module) SetConfigProfiles(list []registry.ConfigProfile) {
	m.configProfiles = append([]registry.ConfigProfile(nil), list...)
	m.rebuildConfigProfilesIndexLocked()
	m.syncAgentActiveProfilesLocked()
	m.bumpList()
	m.bumpEditor()
}

// SetSavedAccounts 设置已收藏账号快照。
func (m *Module) SetSavedAccounts(list []registry.SavedOAuthAccount) {
	m.savedAccounts = append([]registry.SavedOAuthAccount(nil), list...)
	m.bumpList()
	m.bumpEditor()
}

// SetVersionCheckFunc 注入自定义版本探测函数（便于离线单元测试）。
func (m *Module) SetVersionCheckFunc(fn func(context.Context, []registry.DiscoveredAgent, registry.VersionCheckOptions) map[string]registry.AgentVersionInfo) {
	m.agentVersionCheckFn = fn
}

// SetDiscoverFunc 注入自定义 Agent 发现函数（便于离线单元测试）。
func (m *Module) SetDiscoverFunc(fn func([]envscan.Environment, []appcfg.CustomConfigEntry, map[string]string) []registry.DiscoveredAgent) {
	m.discoverFn = fn
}

// --- 第二轻量 Feature：Supported Agents（「支持的 Agent」生态目录页） ---

// SupportedFeature 共享主 Module 的已发现 Agent 状态与网络诊断端口，独立注册为 host.ModuleSupported。
type SupportedFeature struct {
	owner *Module
}

var (
	_ host.Feature         = (*SupportedFeature)(nil)
	_ host.LifecycleHook   = (*SupportedFeature)(nil)
	_ host.RouteReceiver   = (*SupportedFeature)(nil)
	_ host.CommandProvider = (*SupportedFeature)(nil)
)

// NewSupportedFeature 创建与主 Agents Module 共享状态的「支持的 Agent」轻量业务积木。
func NewSupportedFeature(owner *Module) *SupportedFeature {
	return &SupportedFeature{owner: owner}
}

// ID 返回「支持的 Agent」模块唯一标识。
func (f *SupportedFeature) ID() host.ModuleID {
	return host.ModuleSupported
}

// Meta 返回导航轨元数据、快捷键及内置生态支持总数徽标。
func (f *SupportedFeature) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleSupported,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_supported",
		DescKey:      "t_nav_module_supported_desc",
		Icon:         uikit.IconLayers,
		ShortcutKey:  ui.Key7,
		ShortcutHint: "Ctrl+7",
		Badge: func() string {
			return fmt.Sprintf("%d", registry.CatalogCount())
		},
	}
}

// Init 确认共享主模块绑定了宿主上下文。
func (f *SupportedFeature) Init(h host.HostContext) error {
	if f.owner != nil && f.owner.host == nil {
		f.owner.host = h
	}
	return nil
}

// Render 渲染「支持的 Agent」生态矩阵卡片流。
func (f *SupportedFeature) Render(p uikit.Palette) {
	if f.owner == nil {
		return
	}
	f.owner.renderSupportedAgentsModule(p)
}

// OnEnter 切入生态目录页时通知网络诊断端口按需探测 Agent 官网可达性。
func (f *SupportedFeature) OnEnter() {
	if f.owner == nil {
		return
	}
	if np, ok := f.owner.networkProbe(); ok {
		np.EnsureChecked()
	}
}

// OnLeave 离开生态目录页时回调。
func (f *SupportedFeature) OnLeave() {}

// BeforeQuit 生态目录页为只读视图，无退出阻塞项。
func (f *SupportedFeature) BeforeQuit(_ bool) *host.QuitBlocker { return nil }

// Shutdown 无额外资源需释放（由主 Module 统一清理）。
func (f *SupportedFeature) Shutdown(_ context.Context) error { return nil }

// OnNavigate 支持按分类筛选词直达（如 installed / core / net_fail / cli / ide）。
func (f *SupportedFeature) OnNavigate(payload any) {
	if f.owner == nil {
		return
	}
	if s, ok := payload.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "all", "core", "extended", "installed", "opensource", "cli", "ide", "desktop", "extension", "net_fail":
			f.owner.supportedFilter = strings.ToLower(strings.TrimSpace(s))
			f.owner.bumpList()
		}
	}
}

// Commands 向全局命令面板贡献生态目录筛选快捷指令。
func (f *SupportedFeature) Commands() []host.CommandAction {
	const cat = "agent"
	badge := i18n.T("t_nav_module_supported")
	return []host.CommandAction{
		{
			ID:                  "supported.browse_catalog",
			Category:            cat,
			Title:               i18n.T("t_supported_header_title"),
			Subtitle:            i18n.T("t_nav_module_supported_desc"),
			Badge:               badge,
			Keywords:            "supported agents catalog official docs install cli ide",
			LanguageNeutralName: "Supported Agents Catalog",
			Icon:                uikit.IconLayers,
			Priority:            60,
			Execute: func() {
				if f.owner != nil && f.owner.host != nil {
					f.owner.host.Navigate(host.ModuleSupported, "all")
				}
			},
		},
	}
}

// --- 内部宿主窄端口与辅助封装 ---

func (m *Module) clearSubscriptions() {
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
	if m.unsubGateway != nil {
		m.unsubGateway()
		m.unsubGateway = nil
	}
	if m.unsubRefresh != nil {
		m.unsubRefresh()
		m.unsubRefresh = nil
	}
	if m.unsubRemoteSync != nil {
		m.unsubRemoteSync()
		m.unsubRemoteSync = nil
	}
}

func (m *Module) cancelVersionChecks() {
	m.versionCancelMu.Lock()
	cancel := m.versionCancel
	m.versionCancel = nil
	m.versionCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Module) newVersionCheckContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	m.versionCancelMu.Lock()
	prev := m.versionCancel
	m.versionCancel = cancel
	m.versionCancelMu.Unlock()
	if prev != nil {
		prev()
	}
	return ctx, func() {
		cancel()
		m.versionCancelMu.Lock()
		m.versionCancel = nil
		m.versionCancelMu.Unlock()
	}
}

func (m *Module) publishAgentsRefreshed() {
	m.bumpList()
	m.bumpEditor()
	if m.host == nil || m.host.Events() == nil {
		return
	}
	uistore.Publish(m.host.Events(), host.AgentsRefreshedEvent{
		At:    time.Now(),
		Count: m.installedAgentCount(),
	})
}

func (m *Module) gatewayPort() (host.GatewayRuntimePort, bool) {
	return host.UseService[host.GatewayRuntimePort](m.host)
}

func (m *Module) networkProbe() (host.NetworkProbePort, bool) {
	return host.UseService[host.NetworkProbePort](m.host)
}

func (m *Module) cmdGuidePort() (host.CommandGuidePort, bool) {
	return host.UseService[host.CommandGuidePort](m.host)
}

func (m *Module) envDoctorPort() (host.EnvDoctorPort, bool) {
	return host.UseService[host.EnvDoctorPort](m.host)
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
}

func (m *Module) isRTL() bool {
	if m.host != nil {
		return m.host.IsRTL()
	}
	return i18n.IsRTL(i18n.Active())
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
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
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Module) environments() []envscan.Environment {
	if m.host == nil {
		return nil
	}
	return m.host.Environments()
}

func (m *Module) query() string {
	if m.host == nil {
		return ""
	}
	return m.host.Query()
}

func (m *Module) setQuery(q string) {
	if m.host != nil {
		m.host.SetQuery(q)
	}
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

func (m *Module) trackFeature(cat telemetry.EventCategory, action, target string, props map[string]string) {
	if m.host == nil {
		return
	}
	var anyProps map[string]any
	if len(props) > 0 {
		anyProps = make(map[string]any, len(props))
		for k, v := range props {
			anyProps[k] = v
		}
	}
	m.host.TrackFeature(string(cat), action, target, anyProps)
}

func (m *Module) recordChange(rec appcfg.ChangeRecord) {
	if m.host == nil {
		return
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	if rec.ID == "" {
		rec.ID = fmt.Sprintf("chg-%d", time.Now().UnixNano())
	}
	if rec.ActionCode == "" {
		rec.ActionCode = appcfg.NormalizeActionCode(rec.Action, rec.Category)
	}
	m.host.RecordChange(rec)
}

func (m *Module) privacyMask() bool {
	return m.cfg().PrivacyMask
}

func (m *Module) togglePrivacyMask() {
	host.TogglePrivacyMask(m.host)
}

func (m *Module) formatAccountDisplay(raw string) string {
	if m.privacyMask() {
		return registry.MaskAccountPrivacy(raw)
	}
	return raw
}

func (m *Module) maskEndpoint(raw string) string {
	if m.privacyMask() {
		return privacy.MaskEndpoint(raw)
	}
	return raw
}

func (m *Module) maskPath(raw string) string {
	if m.privacyMask() {
		return privacy.MaskPath(raw)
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

func (m *Module) displayEnvChipLabel(env envscan.Environment) string {
	return m.maskEnvLabel(shortEnvChipLabel(env))
}

func (m *Module) formatDateTimeWithTZ(t time.Time) string {
	cfg := m.cfg()
	return uikit.FormatDateTimeWithTZ(t, cfg.EffectiveLocation(), cfg.NormalizedTimeZone())
}

func (m *Module) copyTextToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil && !m.disableDesktop() {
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

func (m *Module) coreModalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	winW := c.Size().Peek().Width
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

func (m *Module) coreModalWidthFunc(cjkW, nonCJKDelta float32) func() float32 {
	winSize := ui.Current().Size()
	return func() float32 {
		w := cjkW
		if !m.isCJK() {
			w += nonCJKDelta
		}
		winW := winSize.Get().Width
		if winW > 0 && winW-32 < w {
			w = max(float32(300), winW-32)
		}
		return w
	}
}

func (m *Module) resolveEnvOSFamily(envID, envLabel string) string {
	id := strings.ToLower(strings.TrimSpace(envID))
	switch id {
	case "wsl", "ssh":
		return "linux"
	}
	for _, env := range m.environments() {
		if strings.EqualFold(env.ID, id) {
			if env.OSFamily != "" {
				return env.OSFamily
			}
			fam, _ := envscan.ResolveOSInfo(env.Kind, env.Distro, env.ID, env.Label, envscan.OSReleaseInfo{})
			return fam
		}
	}
	if id == "windows" {
		for _, env := range m.environments() {
			if env.Kind == envscan.KindWindows && env.OSFamily != "" {
				return env.OSFamily
			}
		}
		return "windows10"
	}
	kind := envscan.KindLinux
	if strings.HasPrefix(id, "wsl:") {
		kind = envscan.KindWSL
	}
	fam, _ := envscan.ResolveOSInfo(kind, "", envID, envLabel, envscan.OSReleaseInfo{})
	return fam
}
