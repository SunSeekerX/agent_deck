package ui

import (
	"context"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	syncbundle "agent_deck/internal/modules/settings/sync_bundle"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	overlaySettingsDrawer     = "settings_drawer"
	overlayUIFontPicker       = "settings_ui_font_picker_modal"
	overlayMonoFontPicker     = "settings_mono_font_picker_modal"
	overlayRoleOnboarding     = "settings_role_onboarding_modal"
	overlaySyncBundleModal    = "settings_sync_bundle_modal"
	overlayHistoryDeleteModal = "settings_history_delete_modal"
)

// GlobalShortcutPreset 描述可选的全局唤起热键预设
type GlobalShortcutPreset struct {
	ID       string
	Label    string
	LabelKey string
	Value    string
}

// DisplayLabel 返回当前活跃语言下的快捷键预设显示名
func (p GlobalShortcutPreset) DisplayLabel() string {
	if p.LabelKey != "" {
		return i18n.T(p.LabelKey)
	}
	return p.Label
}

// PresetGlobalShortcuts 提供不与常见系统工具冲突的全局唤起快捷键预设
var PresetGlobalShortcuts = []GlobalShortcutPreset{
	{ID: "off", LabelKey: "t_settings_shortcut_off", Value: ""},
	{ID: "alt_shift_a", Label: "Alt+Shift+A", Value: "Alt+Shift+A"},
	{ID: "ctrl_alt_a", Label: "Ctrl+Alt+A", Value: "Ctrl+Alt+A"},
	{ID: "alt_shift_d", Label: "Alt+Shift+D", Value: "Alt+Shift+D"},
}

// PresetQuakeShortcuts 提供用于一键唤起/收起 Quake 下拉终端的全局热键预设
var PresetQuakeShortcuts = []GlobalShortcutPreset{
	{ID: "off", LabelKey: "t_settings_shortcut_off", Value: ""},
	{ID: "alt_shift_q", Label: "Alt+Shift+Q", Value: "Alt+Shift+Q"},
	{ID: "ctrl_alt_t", Label: "Ctrl+Alt+T", Value: "Ctrl+Alt+T"},
	{ID: "alt_backquote", Label: "Alt+Backquote", Value: "Alt+Backquote"},
}

// RoutePayload 支持以结构化参数跳转到设置指定分区或直接打开指定浮层
type RoutePayload struct {
	Section string
	Drawer  bool
	Overlay string
}

// Controller 承载设置、变更审计历史、功能热力图与关于页的共享状态与控制器
type Controller struct {
	host host.HostContext

	initOnce    sync.Once
	unsubEvents []func()
	shutDown    bool

	// 偏好设置主页面与抽屉状态
	settingsSection            string
	settingsDrawerFilter       string
	settingsOpen               bool
	pageScroll                 *ui.ScrollState
	prevModuleBeforeSettings   host.ModuleID
	winWidthInput              string
	winHeightInput             string
	scrollbackMBInput          string
	editorRulersInput          string
	editorRulersErr            string
	editorTabSizeInput         string
	editorFontFeaturesInput    string
	editorInputsInited         bool
	editorPreviewOpen          bool
	editorPreviewBuf           *editor.Buffer
	editorPreviewSt            *editor.State
	settingsUIFontPickerOpen   bool
	settingsUIFontModalOpen    bool
	settingsUIFontSearch       string
	settingsUIFontOnlyMono     bool
	settingsMonoFontPickerOpen bool
	settingsMonoFontModalOpen  bool
	settingsMonoFontSearch     string
	settingsMonoFontOnlyMono   bool

	// 系统字体异步枚举缓存
	systemFonts  []termkit.SystemFont
	fontsLoaded  bool
	fontsLoading bool

	// 开机自启检测状态
	autoStartChecked bool
	autoStartBusy    bool
	autoStartEnabled bool

	// 资源管理器右键菜单注册状态（HKCU 免 UAC）
	explorerMenuChecked    bool
	explorerMenuBusy       bool
	explorerMenuRegistered bool

	// 五层存储统计与历史备份包状态
	storageStats        storage.HubStats
	runtimeUsage        runtimeUsageSnapshot
	storageStatsLoading bool
	storageStatsPending bool
	storageBusy         bool
	backups             []storage.BackupInfo
	backupsLoaded       bool
	backupsLoading      bool
	backupErr           string
	backupBusyDir       string
	backupRestoring     bool
	backupVerify        map[string]BackupVerifyState

	// 应用内版本更新状态机（单一真源，同时通过 host.AppUpdaterPort 暴露给壳层与代码工作台）
	appUpdate appUpdateState

	// 变更审计历史与异步快照核验缓存
	changeLogs              []appcfg.ChangeRecord
	historyFilter           string
	selectedChangeID        string
	historyRevealKey        string
	historyRelock           uikit.Rev
	historySummaryRecID     string
	historySummaryText      string
	historySummaryEditor    *editor.State
	historySnapCache        map[string]HistorySnapStatus
	historySnapCheckBusy    map[string]bool
	historyFullDiffCache    map[string]*historyFullDiffEntry
	historyFullDiffBusy     map[string]bool
	historyFullDiffFile     map[string]string
	historyDiffModeOverride map[string]string
	historyDiffLayout       editor.DiffLayout
	historyDiffWrap         bool
	historyDiffGen          uint64
	historySelectMode       bool
	historySelectedIDs      map[string]bool
	historyDeleteBusy       bool
	historyDeleteModal      historyDeleteModalState
	changeLogReloadMu      sync.Mutex
	changeLogGen           uint64
	changeLogAppendedSeq   uint64
	changeLogReloadTimer   *time.Timer
	changeLogReloadRunning bool
	changeLogReloadDirty   bool
	changeLogReloadClosed  bool

	// 脱敏功能热力图与角色画像引导状态
	telemetry              *telemetry.Collector
	ownsTelemetry          bool
	heatmapCategory        string
	heatmapSnapValid       bool
	heatmapSnapCol         *telemetry.Collector
	heatmapSnapTotal       int64
	heatmapSnapAt          time.Time
	heatmapSnapCache       telemetry.Snapshot
	telemetryUploading     bool
	telemetryLastUploadMsg string
	telemetryLastUploadErr string
	roleOnboardingOpen     bool

	// 关于页构建信息与依赖虚拟列表
	about     aboutUIState
	openURLFn func(string) error

	// 运行日志、崩溃历史与脱敏诊断包导出状态
	logs logsUIState

	// 加密配置迁移包（.agentdeck_bundle）与 WebDAV 同步状态
	syncBundle          syncBundleUIState
	syncBundleModalOpen bool

	// 细粒度响应式版本修订号（按子域隔离，避免整树重建）
	settingsRev uikit.Rev
	historyRev  uikit.Rev
	heatmapRev  uikit.Rev
	logsRev     uikit.Rev
	modalRev    uikit.Rev
}

func (m *Controller) bumpAllScoped() {
	m.settingsRev.Bump()
	m.historyRev.Bump()
	m.heatmapRev.Bump()
	m.logsRev.Bump()
	m.modalRev.Bump()
	uikit.BumpChrome()
}

// NewController 创建一个新的设置域共享控制器
func NewController() *Controller {
	return &Controller{
		settingsSection:      "general",
		settingsDrawerFilter: "all",
		historyFilter:        "all",
		heatmapCategory:      "all",
		backupVerify:         map[string]BackupVerifyState{},
		historySnapCache:        map[string]HistorySnapStatus{},
		historySnapCheckBusy:    map[string]bool{},
		historyFullDiffCache:    map[string]*historyFullDiffEntry{},
		historyFullDiffBusy:     map[string]bool{},
		historyFullDiffFile:     map[string]string{},
		historyDiffModeOverride: map[string]string{},
		historySelectedIDs:      map[string]bool{},
		historyDiffLayout:       editor.DiffSplit,
		historyDiffWrap:         true,
		syncBundle: syncBundleUIState{
			ExportIncludeSecrets: true,
			ImportOpts:           syncbundle.DefaultImportOptions(),
		},
	}
}

// NewFeatureSet 一次性构建共享同一控制器的 Settings、History、Heatmap 三个 Feature 积木
func NewFeatureSet() (*SettingsFeature, *HistoryFeature, *HeatmapFeature) {
	ctrl := NewController()
	return NewSettingsFeature(ctrl), NewHistoryFeature(ctrl), NewHeatmapFeature(ctrl)
}

func (m *Controller) attachHost(h host.HostContext) {
	if h == nil {
		return
	}
	m.initOnce.Do(func() {
		m.host = h
		m.syncWindowSizeInputs()
		m.initTelemetry()
		m.registerOverlaysTo(h.Overlays())
		m.subscribeEvents()
		m.initLogSubscription()
		m.initAppUpdater()
		m.refreshStorageStatsAsync()
		if !h.IsDemo() {
			m.reloadChangeLogsAsync(true)
		}
	})
}

func resolveController(h host.HostContext, explicit *Controller) *Controller {
	if explicit != nil {
		if h != nil {
			if _, ok := host.UseService[*Controller](h); !ok {
				host.ProvideService[*Controller](h, explicit)
			}
			explicit.attachHost(h)
		}
		return explicit
	}
	if h != nil {
		if existing, ok := host.UseService[*Controller](h); ok && existing != nil {
			existing.attachHost(h)
			return existing
		}
		created := NewController()
		host.ProvideService[*Controller](h, created)
		created.attachHost(h)
		return created
	}
	return NewController()
}

func (m *Controller) registerOverlaysTo(stack *uistore.OverlayStack[uikit.Palette]) {
	if stack == nil {
		return
	}
	stack.Register(uistore.OverlaySpec[uikit.Palette]{
		ID:     overlaySettingsDrawer,
		Kind:   uistore.OverlayDrawer,
		Order:  22,
		IsOpen: func() bool { return m.settingsOpen },
		OnEscape: func() bool {
			m.CloseDrawer()
			return true
		},
		Render: m.renderSettingsDrawer,
	})
	stack.Register(uistore.OverlaySpec[uikit.Palette]{
		ID:     overlayUIFontPicker,
		Kind:   uistore.OverlayModal,
		Order:  48,
		IsOpen: func() bool { return m.settingsUIFontModalOpen },
		OnEscape: func() bool {
			m.settingsUIFontModalOpen = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderUIFontPickerModal,
	})
	stack.Register(uistore.OverlaySpec[uikit.Palette]{
		ID:     overlayMonoFontPicker,
		Kind:   uistore.OverlayModal,
		Order:  49,
		IsOpen: func() bool { return m.settingsMonoFontModalOpen },
		OnEscape: func() bool {
			m.settingsMonoFontModalOpen = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderMonoFontPickerModal,
	})
	stack.Register(uistore.OverlaySpec[uikit.Palette]{
		ID:     overlaySyncBundleModal,
		Kind:   uistore.OverlayModal,
		Order:  50,
		IsOpen: func() bool { return m.syncBundleModalOpen },
		OnEscape: func() bool {
			if m.syncBundle.ImportApplying {
				uikit.TriggerDialogMaskShake(overlaySyncBundleModal)
				return true
			}
			m.syncBundleModalOpen = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderSyncBundleModal,
	})
	stack.Register(uistore.OverlaySpec[uikit.Palette]{
		ID:     overlayRoleOnboarding,
		Kind:   uistore.OverlayModal,
		Order:  52,
		IsOpen: func() bool { return m.roleOnboardingOpen },
		OnEscape: func() bool {
			m.roleOnboardingOpen = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderRoleOnboardingModal,
	})
	stack.Register(uistore.OverlaySpec[uikit.Palette]{
		ID:     overlayAppUpdateModal,
		Kind:   uistore.OverlayModal,
		Order:  54,
		IsOpen: func() bool { return m.appUpdate.modalOpen },
		OnEscape: func() bool {
			if m.appUpdate.phase == host.AppUpdateApplying {
				uikit.TriggerDialogMaskShake(overlayAppUpdateModal)
				return true
			}
			m.CloseUpdateModal()
			return true
		},
		Render: m.renderAppUpdateModal,
	})
	stack.Register(uistore.OverlaySpec[uikit.Palette]{
		ID:     overlayHistoryDeleteModal,
		Kind:   uistore.OverlayModal,
		Order:  55,
		IsOpen: func() bool { return m.historyDeleteModal.Open },
		OnEscape: func() bool {
			if m.historyDeleteBusy {
				uikit.TriggerDialogMaskShake(overlayHistoryDeleteModal)
				return true
			}
			m.closeHistoryDeleteModal()
			return true
		},
		Render: m.renderHistoryDeleteModal,
	})
}

func (m *Controller) subscribeEvents() {
	if m.host == nil || m.host.Events() == nil {
		return
	}
	unsubChg := uistore.Subscribe(m.host.Events(), func(ev host.ChangeLogAppendedEvent) {
		m.changeLogReloadMu.Lock()
		m.changeLogAppendedSeq++
		m.changeLogReloadMu.Unlock()
		if ev.RecordID != "" {
			delete(m.historySnapCache, ev.RecordID)
		}
		m.resetHistoryDiffCache()
		if !m.isDemo() {
			m.scheduleChangeLogsReload()
		}
	})
	unsubCfg := uistore.Subscribe(m.host.Events(), func(ev host.ConfigChangedEvent) {
		if ev.Reason == "editor_prefs" {
			m.syncEditorInputsFromConfig()
			m.settingsRev.Bump()
			return
		}
		if ev.Reason == "privacy_mask" {
			m.resetHistoryDiffCache()
			m.relockHistory()
			m.logs.liveCacheValid = false
			m.settingsRev.Bump()
			m.historyRev.Bump()
			m.logsRev.Bump()
			m.heatmapRev.Bump()
			m.modalRev.Bump()
			m.bumpLiveLogs()
			return
		}
		m.syncWindowSizeInputs()
		cfg := m.cfg()
		if m.telemetry != nil {
			m.telemetry.SetEnabled(cfg.Telemetry.Enabled)
			if role := cfg.NormalizedUserRole(); role != "" {
				m.telemetry.SetUserRole(role)
			}
			m.invalidateTelemetrySnapCache()
		}
		m.resetHistoryDiffCache()
		m.relockHistory()
		m.logs.liveCacheValid = false
		m.settingsRev.Bump()
		m.historyRev.Bump()
		m.heatmapRev.Bump()
		m.logsRev.Bump()
		m.bumpLiveLogs()
		m.onUpdaterConfigChanged()
	})
	unsubRelock := uistore.Subscribe(m.host.Events(), func(host.PrivacyRelockEvent) { m.relockHistory() })
	m.unsubEvents = append(m.unsubEvents, unsubChg, unsubCfg, unsubRelock)
}

func (m *Controller) shutdown() {
	m.shutDown = true
	m.stopAppUpdater()
	m.stopChangeLogsReload()
	m.stopLogSubscription()
	for _, fn := range m.unsubEvents {
		if fn != nil {
			fn()
		}
	}
	m.unsubEvents = nil
	if m.telemetry != nil {
		if m.ownsTelemetry {
			m.telemetry.Close()
		}
		m.telemetry = nil
		m.ownsTelemetry = false
		m.invalidateTelemetrySnapCache()
	}
}

// Telemetry 返回模块托管的脱敏热力采集器（可能为 nil）
func (m *Controller) Telemetry() *telemetry.Collector {
	return m.telemetry
}

func (m *Controller) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
}

func (m *Controller) togglePrivacyMask() {
	host.TogglePrivacyMask(m.host)
}

func (m *Controller) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

func (m *Controller) maskEnvLabel(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskEnvLabel(raw)
}

func (m *Controller) maskFreeText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskFreeText(privacy.MaskPath(raw))
}

func (m *Controller) maskConfigText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.RedactConfigText(raw)
}

// OpenDrawer 打开右侧设置抽屉
func (m *Controller) OpenDrawer() {
	m.syncWindowSizeInputs()
	m.settingsOpen = true
	if m.settingsDrawerFilter == "" {
		m.settingsDrawerFilter = "all"
	}
	m.modalRev.Bump()
}

// CloseDrawer 关闭右侧设置抽屉
func (m *Controller) CloseDrawer() {
	m.settingsOpen = false
	m.syncLogsWatchState(false)
	m.modalRev.Bump()
}

// ToggleDrawer 切换右侧设置抽屉开关状态
func (m *Controller) ToggleDrawer() {
	if m.settingsOpen {
		m.CloseDrawer()
	} else {
		m.OpenDrawer()
	}
}

// IsDrawerOpen 返回设置抽屉当前是否打开
func (m *Controller) IsDrawerOpen() bool {
	return m.settingsOpen
}

// OpenUIFontPickerModal 打开系统界面字体选择弹窗
func (m *Controller) OpenUIFontPickerModal() {
	m.ensureSystemFontsLoaded(false)
	m.settingsUIFontModalOpen = true
	m.modalRev.Bump()
}

// OpenMonoFontPickerModal 打开系统等宽代码字体选择弹窗
func (m *Controller) OpenMonoFontPickerModal() {
	m.ensureSystemFontsLoaded(false)
	m.settingsMonoFontOnlyMono = true
	m.settingsMonoFontModalOpen = true
	m.modalRev.Bump()
}

// OpenRoleOnboarding 打开首次/切换角色画像引导弹窗
func (m *Controller) OpenRoleOnboarding() {
	m.roleOnboardingOpen = true
	m.modalRev.Bump()
}

// OpenSyncBundleModal 打开加密配置迁移包预览与选择性导入弹窗
func (m *Controller) OpenSyncBundleModal() {
	m.syncBundleModalOpen = true
	m.modalRev.Bump()
}

// JumpSection 切换到指定设置分区（支持 "sync" 映射到 "storage" 并预加载 WebDAV 凭据）
func (m *Controller) JumpSection(section string) {
	sec := strings.ToLower(strings.TrimSpace(section))
	switch sec {
	case "", "general":
		m.settingsSection = "general"
	case "appearance", "theme", "fonts":
		m.settingsSection = "appearance"
		m.ensureSystemFontsLoaded(false)
	case "editor", "code_editor", "code":
		m.settingsSection = "editor"
		m.syncEditorInputsFromConfig()
		m.ensureSystemFontsLoaded(false)
	case "terminal", "env":
		m.settingsSection = "terminal"
	case "gateway", "desktop":
		m.settingsSection = "gateway"
	case "storage", "backup", "backups", "updater":
		m.settingsSection = "storage"
		m.refreshStorageStatsAsync()
		m.ensureBackupListLoaded()
	case "sync", "sync_bundle", "webdav":
		m.settingsSection = "storage"
		m.refreshStorageStatsAsync()
		m.ensureBackupListLoaded()
		m.ensureWebDAVPasswordLoaded()
	case "logs", "log", "crash", "crashes", "diagnostics":
		m.settingsSection = "logs"
		m.refreshLogsAndCrashesAsync()
	case "heatmap", "telemetry":
		m.settingsSection = "heatmap"
	case "about":
		m.settingsSection = "about"
		m.refreshAboutSnapshot()
	case "drawer":
		m.OpenDrawer()
	case "role_onboarding", "onboarding":
		m.OpenRoleOnboarding()
	case "ui_font_picker":
		m.OpenUIFontPickerModal()
	case "mono_font_picker":
		m.OpenMonoFontPickerModal()
	default:
		m.settingsSection = "general"
	}
	m.settingsRev.Bump()
}

func (m *Controller) handleRoutePayload(payload any) {
	switch v := payload.(type) {
	case string:
		m.JumpSection(v)
	case RoutePayload:
		if v.Section != "" {
			m.JumpSection(v.Section)
		}
		if v.Drawer {
			m.OpenDrawer()
		}
		switch strings.ToLower(strings.TrimSpace(v.Overlay)) {
		case "drawer":
			m.OpenDrawer()
		case "ui_font":
			m.OpenUIFontPickerModal()
		case "mono_font":
			m.OpenMonoFontPickerModal()
		case "role_onboarding":
			m.OpenRoleOnboarding()
		case "sync_bundle":
			m.OpenSyncBundleModal()
		}
	case map[string]string:
		if sec := v["section"]; sec != "" {
			m.JumpSection(sec)
		}
		if v["drawer"] == "true" {
			m.OpenDrawer()
		}
		if ov := v["overlay"]; ov != "" {
			m.JumpSection(ov)
		}
	}
}

// =========================================================================
// Feature 1: SettingsFeature (host.ModuleSettings)
// =========================================================================

// SettingsFeature 实现「偏好设置」主内容区、右侧设置抽屉、字体选择器、同步包与关于页积木
type SettingsFeature struct {
	ctrl *Controller
}

// NewSettingsFeature 创建设置业务积木；若未显式传入 Controller，则在同一 HostContext 下自动复用共享实例
func NewSettingsFeature(ctrl ...*Controller) *SettingsFeature {
	var c *Controller
	if len(ctrl) > 0 {
		c = ctrl[0]
	}
	return &SettingsFeature{ctrl: c}
}

// Controller 返回关联的共享控制器
func (f *SettingsFeature) Controller() *Controller { return f.ctrl }

func (f *SettingsFeature) ID() host.ModuleID { return host.ModuleSettings }

func (f *SettingsFeature) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:       host.ModuleSettings,
		Group:    host.GroupTools,
		LabelKey: "t_settings_title",
		DescKey:  "t_settings_sec_general_desc",
		Icon:     uikit.IconSettings,
		Hidden:   true,
	}
}

func (f *SettingsFeature) Init(h host.HostContext) error {
	f.ctrl = resolveController(h, f.ctrl)
	return nil
}

func (f *SettingsFeature) Render(p uikit.Palette) {
	if f.ctrl == nil {
		return
	}
	f.ctrl.renderSettingsPage(p)
}

func (f *SettingsFeature) RegisterOverlays(stack *uistore.OverlayStack[uikit.Palette]) {
	if f.ctrl == nil {
		return
	}
	f.ctrl.registerOverlaysTo(stack)
}

func (f *SettingsFeature) OnEnter() {
	if f.ctrl == nil {
		return
	}
	f.ctrl.syncWindowSizeInputs()
	if f.ctrl.settingsSection == "about" {
		f.ctrl.refreshAboutSnapshot()
	} else if f.ctrl.settingsSection == "storage" {
		f.ctrl.refreshStorageStatsAsync()
		f.ctrl.ensureBackupListLoaded()
	} else if f.ctrl.settingsSection == "logs" {
		f.ctrl.refreshLogsAndCrashesAsync()
	}
}

func (f *SettingsFeature) OnLeave() {
	if f.ctrl != nil {
		f.ctrl.syncLogsWatchState(false)
	}
}

func (f *SettingsFeature) BeforeQuit(sessionEnding bool) *host.QuitBlocker {
	if f.ctrl == nil {
		return nil
	}
	return f.ctrl.QuitBlockerForUpdate()
}

func (f *SettingsFeature) Shutdown(ctx context.Context) error {
	if f.ctrl != nil {
		f.ctrl.shutdown()
	}
	return nil
}

func (f *SettingsFeature) OnNavigate(payload any) {
	if f.ctrl == nil {
		return
	}
	f.ctrl.handleRoutePayload(payload)
}

func (f *SettingsFeature) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "settings.open",
			Category: "settings",
			Title:    i18n.T("t_settings_title"),
			Subtitle: i18n.T("t_settings_sec_general_desc"),
			Keywords: "settings preferences theme language font",
			Icon:     uikit.IconSettings,
			Priority: 60,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.host.Navigate(host.ModuleSettings, "general")
				}
			},
		},
		{
			ID:       "settings.editor",
			Category: "settings",
			Title:    i18n.T("t_settings_sec_editor"),
			Subtitle: i18n.T("t_settings_sec_editor_desc"),
			Keywords: "editor tab tabsize indent rulers guide wrap lineheight minimap ligatures vim lsp autosave format diff",
			Icon:     uikit.IconCode,
			Priority: 57,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.host.Navigate(host.ModuleSettings, "editor")
				}
			},
		},
		{
			ID:       "settings.toggle_drawer",
			Category: "settings",
			Title:    i18n.T("t_settings_btn_switch_drawer"),
			Subtitle: i18n.T("t_settings_layout_drawer_desc"),
			Keywords: "settings drawer quick",
			Icon:     uikit.IconSidebar,
			Priority: 55,
			Execute: func() {
				if f.ctrl != nil {
					f.ctrl.ToggleDrawer()
				}
			},
		},
		{
			ID:       "settings.check_updates",
			Category: "action",
			Title:    i18n.T("t_settings_updater_cmd_title"),
			Subtitle: i18n.T("t_settings_updater_cmd_desc"),
			Keywords: "update upgrade check version release download restart",
			Icon:     uikit.IconDownload,
			Priority: 58,
			Execute: func() {
				if f.ctrl != nil {
					f.ctrl.OpenUpdateModal()
					f.ctrl.CheckNow(true)
				}
			},
		},
		{
			ID:       "settings.about",
			Category: "settings",
			Title:    i18n.T("t_settings_sec_about"),
			Subtitle: i18n.T("t_settings_sec_about_desc"),
			Keywords: "about version build diagnostics",
			Icon:     uikit.IconInfo,
			Priority: 50,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.host.Navigate(host.ModuleSettings, "about")
				}
			},
		},
		{
			ID:       "settings.storage",
			Category: "settings",
			Title:    i18n.T("t_settings_sec_storage"),
			Subtitle: i18n.T("t_settings_sec_storage_desc"),
			Keywords: "storage backup sync bundle webdav update",
			Icon:     uikit.IconDisk,
			Priority: 52,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.host.Navigate(host.ModuleSettings, "storage")
				}
			},
		},
		{
			ID:       "settings.logs",
			Category: "settings",
			Title:    i18n.T("t_logs_cmd_open_logs_title"),
			Subtitle: i18n.T("t_logs_cmd_open_logs_desc"),
			Keywords: "logs crash panic error diagnostics debug jsonl stack",
			Icon:     uikit.IconFile,
			Priority: 53,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.host.Navigate(host.ModuleSettings, "logs")
				}
			},
		},
		{
			ID:       "settings.export_diagnostics",
			Category: "action",
			Title:    i18n.T("t_logs_cmd_export_bundle_title"),
			Subtitle: i18n.T("t_logs_cmd_export_bundle_desc"),
			Keywords: "diagnostics export zip logs crash report bundle",
			Icon:     uikit.IconDownload,
			Priority: 51,
			Execute: func() {
				if f.ctrl != nil {
					f.ctrl.exportDiagnosticBundleAsync()
				}
			},
		},
	}
}

func (f *SettingsFeature) AwakeActivityReason() (bool, string) {
	if f.ctrl == nil {
		return false, ""
	}
	return f.ctrl.AwakeActivityReason()
}

func (f *SettingsFeature) LoadDemoData() {
	if f.ctrl != nil {
		f.ctrl.loadDemoData()
	}
}

func (f *SettingsFeature) RefreshDemoLocalizedData() {
	if f.ctrl != nil {
		f.ctrl.seedDemoChangeLogs()
		f.ctrl.refreshAboutSnapshot()
	}
}

// =========================================================================
// Feature 2: HistoryFeature (host.ModuleHistory)
// =========================================================================

// HistoryFeature 实现「变更记录与快照回滚」垂直业务积木
type HistoryFeature struct {
	ctrl *Controller
}

// NewHistoryFeature 创建变更审计历史积木
func NewHistoryFeature(ctrl ...*Controller) *HistoryFeature {
	var c *Controller
	if len(ctrl) > 0 {
		c = ctrl[0]
	}
	return &HistoryFeature{ctrl: c}
}

// Controller 返回关联的共享控制器
func (f *HistoryFeature) Controller() *Controller { return f.ctrl }

func (f *HistoryFeature) ID() host.ModuleID { return host.ModuleHistory }

func (f *HistoryFeature) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:       host.ModuleHistory,
		Group:    host.GroupTools,
		LabelKey: "t_nav_module_history",
		DescKey:  "t_nav_module_history_desc",
		Icon:     uikit.IconHistory,
		Badge: func() string {
			if f.ctrl == nil || len(f.ctrl.changeLogs) == 0 {
				return ""
			}
			return formatCountBadge(len(f.ctrl.changeLogs))
		},
	}
}

func (f *HistoryFeature) Init(h host.HostContext) error {
	f.ctrl = resolveController(h, f.ctrl)
	return nil
}

func (f *HistoryFeature) Render(p uikit.Palette) {
	if f.ctrl == nil {
		return
	}
	f.ctrl.renderHistoryModule(p)
}

func (f *HistoryFeature) OnEnter() {
	if f.ctrl == nil || f.ctrl.host == nil || f.ctrl.host.IsDemo() {
		return
	}
	if len(f.ctrl.changeLogs) == 0 {
		f.ctrl.reloadChangeLogsAsync(true)
	}
}

func (f *HistoryFeature) OnLeave() {
	if f.ctrl != nil {
		f.ctrl.relockHistory()
	}
}

func (m *Controller) relockHistory() {
	m.historyRevealKey = ""
	m.historySummaryRecID, m.historySummaryText, m.historySummaryEditor = "", "", nil
	m.historyRelock.Bump()
}

func (f *HistoryFeature) OnRoute(payload any) {
	if f.ctrl == nil || payload == nil {
		return
	}
	if cat, ok := payload.(string); ok {
		cat = strings.TrimSpace(cat)
		if cat != "" {
			f.ctrl.historyFilter = cat
			f.ctrl.historyRev.Bump()
		}
	}
}

func (f *HistoryFeature) BeforeQuit(sessionEnding bool) *host.QuitBlocker { return nil }

func (f *HistoryFeature) Shutdown(ctx context.Context) error { return nil }

func (f *HistoryFeature) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "history.open",
			Category: "history",
			Title:    i18n.T("t_nav_module_history"),
			Subtitle: i18n.T("t_nav_module_history_desc"),
			Keywords: "history changelog audit rollback snapshot",
			Icon:     uikit.IconHistory,
			Priority: 54,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.host.Navigate(host.ModuleHistory, nil)
				}
			},
		},
	}
}

func (f *HistoryFeature) LoadDemoData() {
	if f.ctrl != nil {
		f.ctrl.loadDemoData()
	}
}

func (f *HistoryFeature) RefreshDemoLocalizedData() {
	if f.ctrl != nil {
		f.ctrl.seedDemoChangeLogs()
	}
}

// =========================================================================
// Feature 3: HeatmapFeature (host.ModuleHeatmap)
// =========================================================================

// HeatmapFeature 实现「功能使用热力图与角色画像」垂直业务积木
type HeatmapFeature struct {
	ctrl *Controller
}

// NewHeatmapFeature 创建功能热力图积木
func NewHeatmapFeature(ctrl ...*Controller) *HeatmapFeature {
	var c *Controller
	if len(ctrl) > 0 {
		c = ctrl[0]
	}
	return &HeatmapFeature{ctrl: c}
}

// Controller 返回关联的共享控制器
func (f *HeatmapFeature) Controller() *Controller { return f.ctrl }

func (f *HeatmapFeature) ID() host.ModuleID { return host.ModuleHeatmap }

func (f *HeatmapFeature) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:       host.ModuleHeatmap,
		Group:    host.GroupTools,
		LabelKey: "t_nav_module_heatmap",
		DescKey:  "t_nav_module_heatmap_desc",
		Icon:     uikit.IconMonitor,
		Hidden:   true,
	}
}

func (f *HeatmapFeature) Init(h host.HostContext) error {
	f.ctrl = resolveController(h, f.ctrl)
	return nil
}

func (f *HeatmapFeature) Render(p uikit.Palette) {
	if f.ctrl == nil {
		return
	}
	f.ctrl.renderHeatmapModule(p)
}

func (f *HeatmapFeature) OnEnter() {
	if f.ctrl != nil && f.ctrl.telemetry != nil {
		f.ctrl.telemetry.Flush()
	}
}

func (f *HeatmapFeature) OnLeave() {}

func (f *HeatmapFeature) BeforeQuit(sessionEnding bool) *host.QuitBlocker { return nil }

func (f *HeatmapFeature) Shutdown(ctx context.Context) error { return nil }

func (f *HeatmapFeature) OnNavigate(payload any) {
	if f.ctrl == nil {
		return
	}
	if s, ok := payload.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "onboarding", "role_onboarding":
			f.ctrl.OpenRoleOnboarding()
		case "nav", "click", "switch", "launch", "workspace", "shortcut", "all":
			f.ctrl.heatmapCategory = strings.ToLower(strings.TrimSpace(s))
			f.ctrl.heatmapRev.Bump()
		}
	}
}

func (f *HeatmapFeature) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "heatmap.open",
			Category: "heatmap",
			Title:    i18n.T("t_nav_module_heatmap"),
			Subtitle: i18n.T("t_nav_module_heatmap_desc"),
			Keywords: "heatmap telemetry analytics role usage",
			Icon:     uikit.IconMonitor,
			Priority: 50,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.host.Navigate(host.ModuleHeatmap, nil)
				}
			},
		},
		{
			ID:       "heatmap.role_onboarding",
			Category: "heatmap",
			Title:    i18n.T("t_heatmap_feat_role_select"),
			Subtitle: i18n.T("t_onboarding_subtitle"),
			Keywords: "role persona onboarding",
			Icon:     uikit.IconSparkle,
			Priority: 48,
			Execute: func() {
				if f.ctrl != nil {
					f.ctrl.OpenRoleOnboarding()
				}
			},
		},
	}
}

func (f *HeatmapFeature) LoadDemoData() {
	if f.ctrl != nil {
		f.ctrl.loadDemoData()
	}
}

func (f *HeatmapFeature) RefreshDemoLocalizedData() {}

// 编译期接口契约守卫
var (
	_ host.Feature               = (*SettingsFeature)(nil)
	_ host.OverlayProvider       = (*SettingsFeature)(nil)
	_ host.LifecycleHook         = (*SettingsFeature)(nil)
	_ host.RouteReceiver         = (*SettingsFeature)(nil)
	_ host.CommandProvider       = (*SettingsFeature)(nil)
	_ host.DemoLoader            = (*SettingsFeature)(nil)
	_ host.AwakeActivityProvider = (*SettingsFeature)(nil)
	_ host.AppUpdaterPort        = (*Controller)(nil)

	_ host.Feature         = (*HistoryFeature)(nil)
	_ host.LifecycleHook   = (*HistoryFeature)(nil)
	_ host.CommandProvider = (*HistoryFeature)(nil)
	_ host.DemoLoader      = (*HistoryFeature)(nil)

	_ host.Feature         = (*HeatmapFeature)(nil)
	_ host.LifecycleHook   = (*HeatmapFeature)(nil)
	_ host.RouteReceiver   = (*HeatmapFeature)(nil)
	_ host.CommandProvider = (*HeatmapFeature)(nil)
	_ host.DemoLoader      = (*HeatmapFeature)(nil)
)
