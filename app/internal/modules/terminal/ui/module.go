package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/kit"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const topBarHeight = float32(46)

// Module 是「原生 GPU 终端指挥塔」垂直业务积木（ConPTY + Ghostty + 垂直项目侧栏 + 2×2 监工网格 +
// 常驻开发服务抽屉 + 600+ 配色与字体外观中心 + 注意力状态雷达 + 独立 GPU VT 终端控件引擎）。
type Module struct {
	host         host.HostContext
	focusContext *ui.Context
	ws           terminalWorkspaceState

	wsSavePart     *host.SerialSaveParticipant[workspacesSavePayload]
	arcSavePart    *host.SerialSaveParticipant[archivesSavePayload]
	themesSavePart *host.SerialSaveParticipant[customSchemesSavePayload]

	stopCh        chan struct{}
	stopOnce      sync.Once
	quitting      bool
	quitDiscarded bool
	windowHidden  atomic.Bool

	radarTickMu     sync.Mutex
	lastRadarPollAt time.Time
	radarPolling    atomic.Bool

	unsubPaste     func()
	unsubLocale    func()
	unsubConfig    func()
	unsubAgentHook func()

	settlementMu            sync.Mutex
	settlementTimers        map[string]*time.Timer
	settlementTokens        map[string]uint64
	settlementGraceOverride time.Duration

	themeCache          termtheme.Cache
	scrollbarThemeCache termtheme.ScopedTerminalThemeCache
	customSchemesRev    uint64
	lastThemeFP         string
	lastFontFP          string
	lastCursorFP        string
	lastInterFP         string

	bgImgCache           terminalBGImageCache
	broadcastMu          sync.RWMutex
	historyStoreMu       sync.Mutex
	historyAllowed       atomic.Bool
	historySeedEnabled   atomic.Bool
	historyReloadEnv     atomic.Bool
	readOnlyToastAt      time.Time
	lastSessionPersistAt time.Time
	sessionPersisting    atomic.Bool
	sessionSaveMu        sync.Mutex
	sessionSaveSeq       atomic.Uint64
	previewBackup        *terminalAppearancePreviewBackup

	// Scoped fine-grained reactive revision signals (MyGo 1.0 retained-mode reactivity).
	sidebarRev      uikit.Rev
	mainRev         uikit.Rev
	appearRev       uikit.Rev
	cmdRev          uikit.Rev
	modalRev        uikit.Rev
	quakeRev        uikit.Rev
	tearoutRev      uikit.Rev
	pasteConfirmSeq uint64
	linkConfirmSeq  uint64
	kbConfigRev     uint64

	// Concurrency-safe atomic hints mirrored from UI state for host.TickNeedChecker (0Hz idle wakeup).
	quittingFlag           atomic.Bool
	demoFlag               atomic.Bool
	disableDesktopFlag     atomic.Bool
	hasRadarUpdateUI       atomic.Bool
	hasPersistableSessions atomic.Bool
	hasRunningRadar        atomic.Bool
	hasWorkingSession      atomic.Bool
	hasUnbaselinedRadar    atomic.Bool
	hasFallbackRadar       atomic.Bool
	previewWriteSeq        atomic.Uint64
	lastRadarWriteSeq      atomic.Uint64
	bellFlashUntilNano     atomic.Int64
	lastSessionPersistNano atomic.Int64
}

type terminalAppearancePreviewBackup struct {
	ThemeMode        string
	ThemePreset      string
	LightThemePreset string
	DarkThemePreset  string
	ShaderPreset     string
}

var (
	_ host.Feature                      = (*Module)(nil)
	_ host.OverlayProvider              = (*Module)(nil)
	_ host.LifecycleHook                = (*Module)(nil)
	_ host.BackgroundTicker             = (*Module)(nil)
	_ host.TickNeedChecker              = (*Module)(nil)
	_ host.CommandProvider              = (*Module)(nil)
	_ host.ShortcutProvider             = (*Module)(nil)
	_ host.RouteReceiver                = (*Module)(nil)
	_ host.DemoLoader                   = (*Module)(nil)
	_ host.AwakeActivityProvider        = (*Module)(nil)
	_ host.TerminalPort                 = (*Module)(nil)
	_ host.TerminalControlPort          = (*Module)(nil)
	_ host.TerminalAppearancePort       = (*Module)(nil)
	_ host.TerminalCommandDispatchPort  = (*Module)(nil)
	_ host.ProjectTerminalOccupancyPort = (*Module)(nil)
)

// New 创建独立的终端指挥塔垂直业务积木实例。
func New() *Module {
	m := &Module{
		stopCh: make(chan struct{}),
	}
	m.initTerminalWorkspace()
	return m
}

// ID 返回模块全局唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleTerminal
}

// Meta 返回导航轨展示元数据、快捷键提示与运行态状态指示器。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleTerminal,
		Group:        host.GroupConnect,
		LabelKey:     "t_nav_module_terminal",
		DescKey:      "t_nav_module_terminal_desc",
		Icon:         uikit.IconTerminal,
		ShortcutKey:  ui.Key9,
		ShortcutHint: "Ctrl+9",
		AccentDot: func() bool {
			return m.activeTerminalCount() > 0 || m.runningServiceCount() > 0
		},
		Badge: func() string {
			if n := len(m.ws.Sessions); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			return ""
		},
	}
}

// Init 绑定宿主上下文，注册 TerminalControlPort / TerminalPort、串行落盘参与者及事件总线订阅。
func (m *Module) Init(h host.HostContext) error {
	m.unsubscribeAll()
	m.host = h
	m.quitting = false
	m.quittingFlag.Store(false)
	m.quitDiscarded = false
	m.bellFlashUntilNano.Store(0)
	m.lastSessionPersistAt = time.Time{}
	m.lastSessionPersistNano.Store(0)
	if m.stopCh == nil {
		m.stopCh = make(chan struct{})
	}
	m.initTerminalWorkspace()
	m.refreshHistoryPolicy()
	m.registerSaveParticipants()

	if h != nil {
		host.ProvideService[host.TerminalControlPort](h, m)
		host.ProvideService[host.TerminalPort](h, m)
		host.ProvideService[host.TerminalAppearancePort](h, m)
		host.ProvideService[host.TerminalCommandDispatchPort](h, m)
		host.ProvideService[host.ProjectTerminalOccupancyPort](h, m)
		m.captureAppliedAppearanceFingerprints()

		if bus := h.Events(); bus != nil {
			m.unsubPaste = uistore.Subscribe(bus, func(ev host.TerminalPasteRequestEvent) {
				if strings.TrimSpace(ev.Text) == "" {
					return
				}
				if err := m.PasteToActive(ev.Text); err != nil {
					m.copyToClipboard(ev.Text)
					m.toast(
						i18n.T("t_cmdguide_toast_no_term_title"),
						i18n.Tf("t_cmdguide_toast_no_term_desc", i18n.Args{"cmd": uikit.TruncateText(ev.Text, 60)}),
						"info",
					)
				}
			})
			m.unsubLocale = uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
				m.RefreshDemoLocalizedData()
			})
			m.unsubConfig = uistore.Subscribe(bus, func(ev host.ConfigChangedEvent) {
				m.refreshHistoryPolicy()
				if ev.Reason == "privacy_mask" {
					m.bumpAllTerminalViews()
					return
				}
				m.syncAppearanceOnConfigChange(ev.Reason)
			})
			m.unsubAgentHook = uistore.Subscribe(bus, func(ev host.AgentProgramHookEvent) {
				m.onAgentProgramHook(ev)
			})
		}
	}

	m.loadCustomTerminalSchemes()
	if m.isDemo() {
		m.LoadDemoData()
	} else {
		m.loadTerminalCommanderData()
	}
	m.syncTickHints()
	return nil
}

// RegisterOverlays 向宿主统一浮层栈注册终端外观抽屉、配色导入、任务启动/批量拆需求、项目分组、常驻服务、归档回看与高危确认弹窗。
func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
}

func (m *Module) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

func (m *Module) RegisterOverlays(stack *uistore.OverlayStack[uikit.Palette]) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "terminal.appearance_drawer",
		Kind:  uistore.OverlayDrawer,
		Order: 23,
		IsOpen: func() bool {
			_ = m.appearRev.Get()
			return m.ws.Appearance.Open
		},
		OnEscape: func() bool {
			if !m.ws.Appearance.Open {
				return false
			}
			if m.ws.Appearance.KeybindCapturing {
				m.ws.Appearance.KeybindCapturing = false
				m.bumpAppear()
				uikit.TriggerDialogMaskShake("term-appearance")
				return true
			}
			m.ws.Appearance.Open = false
			m.bumpAppear()
			m.bumpMain()
			return true
		},
		Render: m.renderTerminalAppearanceDrawer,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.import_modal",
		Kind:  uistore.OverlayModal,
		Order: 36,
		IsOpen: func() bool {
			_ = m.appearRev.Get()
			return m.ws.Appearance.ImportModalOpen
		},
		OnEscape: func() bool {
			if !m.ws.Appearance.ImportModalOpen {
				return false
			}
			m.ws.Appearance.ImportModalOpen = false
			m.bumpAppear()
			return true
		},
		Render: m.renderTerminalImportModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.task_modal",
		Kind:  uistore.OverlayModal,
		Order: 38,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.TaskModal.Open
		},
		OnEscape: func() bool {
			if !m.ws.TaskModal.Open {
				return false
			}
			if m.ws.TaskModal.Launching {
				uikit.TriggerDialogMaskShake("term-task")
				return true
			}
			m.ws.TaskModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderTerminalTaskModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.project_modal",
		Kind:  uistore.OverlayModal,
		Order: 40,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.ProjectModal.Open
		},
		OnEscape: func() bool {
			if !m.ws.ProjectModal.Open {
				return false
			}
			m.ws.ProjectModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderTerminalProjectModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.service_modal",
		Kind:  uistore.OverlayModal,
		Order: 41,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.ServiceModal.Open
		},
		OnEscape: func() bool {
			if !m.ws.ServiceModal.Open {
				return false
			}
			m.ws.ServiceModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderTerminalServiceModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.archive_modal",
		Kind:  uistore.OverlayModal,
		Order: 42,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.ArchiveViewModal.Open
		},
		OnEscape: func() bool {
			if !m.ws.ArchiveViewModal.Open {
				return false
			}
			m.ws.ArchiveViewModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderTerminalArchiveModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.danger_confirm_modal",
		Kind:  uistore.OverlayModal,
		Order: 46,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.LocalParity.DangerConfirm.Open
		},
		OnEscape: func() bool {
			if !m.ws.LocalParity.DangerConfirm.Open {
				return false
			}
			m.ws.LocalParity.DangerConfirm.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderLocalDangerConfirmModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.paste_confirm_modal",
		Kind:  uistore.OverlayModal,
		Order: 47,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.PasteConfirm.Open
		},
		OnEscape: func() bool {
			if !m.ws.PasteConfirm.Open {
				return false
			}
			m.closePasteConfirmModal()
			return true
		},
		Render: m.renderPasteConfirmModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.link_confirm_modal",
		Kind:  uistore.OverlayModal,
		Order: 48,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.LinkConfirm.Open
		},
		OnEscape: func() bool {
			if !m.ws.LinkConfirm.Open {
				return false
			}
			m.ws.LinkConfirm.clear()
			m.bumpModal()
			return true
		},
		Render: m.renderLinkConfirmModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.keybind_conflict_modal",
		Kind:  uistore.OverlayModal,
		Order: 49,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.KeybindConflict.Open
		},
		OnEscape: func() bool {
			if !m.ws.KeybindConflict.Open {
				return false
			}
			m.ws.KeybindConflict.clear()
			m.bumpModal()
			return true
		},
		Render: m.renderKeybindConflictModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.mru_switcher_modal",
		Kind:  uistore.OverlayModal,
		Order: 50,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.MRUSwitcher.Open
		},
		OnEscape: func() bool {
			if !m.ws.MRUSwitcher.Open {
				return false
			}
			m.ws.MRUSwitcher.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderMRUSwitcherModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.save_snippet_modal",
		Kind:  uistore.OverlayModal,
		Order: 51,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.SaveSnippet.Open
		},
		OnEscape: func() bool {
			if !m.ws.SaveSnippet.Open {
				return false
			}
			m.ws.SaveSnippet.clear()
			m.bumpModal()
			return true
		},
		Render: m.renderSaveSnippetModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "terminal.command_history_modal",
		Kind:  uistore.OverlayModal,
		Order: 45,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.ws.CommandHistory.Open
		},
		OnEscape: func() bool {
			if !m.ws.CommandHistory.Open {
				return false
			}
			m.CloseCommandHistoryModal()
			return true
		},
		Render: m.renderCommandHistoryModal,
	})
}

// Render 渲染原生 GPU 终端指挥塔主视图。
func (m *Module) Render(p uikit.Palette) {
	c := ui.Current()
	m.focusContext = c
	m.clearExpiredVisualBellFlash(time.Now())
	m.triggerAutoStartServicesOnce()
	m.renderTerminalModule(p)
	m.syncTickHints()
}

// OnEnter 切入终端模块时确保本机 Profile 列表与 AutoStart 服务护栏已就绪。
func (m *Module) OnEnter() {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	m.triggerAutoStartServicesOnce()
}

// OnLeave 切出终端模块时保留全部运行中的 PTY 会话与分屏布局。
func (m *Module) OnLeave() {}

func (m *Module) RunningTerminalCount() int {
	live := make(map[*terminalPane]struct{})
	for _, s := range m.allManagedTerminalSessions() {
		if s == nil {
			continue
		}
		for _, p := range s.Panes {
			if p != nil && p.Running && !p.Exited {
				live[p] = struct{}{}
			}
		}
	}
	return len(live)
}

// BeforeQuit 退出前采集未归档次抛对话快照、同步落盘终端会话持久化布局与滚动缓冲，并冲刷项目分组与归档落盘队列；失败时返回 QuitBlocker 允许重试或显式放弃。
func (m *Module) BeforeQuit(sessionEnding bool) *host.QuitBlocker {
	saveErr := m.saveTerminalSessionStateSync()
	m.prepareTerminalQuitArchives()
	err := errors.Join(saveErr, m.FlushTerminalCommanderSaves())
	if err == nil {
		return nil
	}
	if sessionEnding {
		applog.L("terminal").Error("terminal save failed during system shutdown", "error", err)
		return nil
	}
	return &host.QuitBlocker{
		ModuleID:   host.ModuleTerminal,
		Reason:     err.Error(),
		HasUnsaved: true,
		RetrySave: func() error {
			return errors.Join(m.saveTerminalSessionStateSync(), m.RetryLatestTerminalCommanderSaves())
		},
		Discard: m.DiscardTerminalCommanderSaves,
	}
}

// Shutdown 有序退订事件、冲刷落盘队列、停止全部本地录制器并优雅关闭全部 ConPTY 子进程与独立窗口。
func (m *Module) Shutdown(_ context.Context) error {
	m.quitting = true
	m.quittingFlag.Store(true)
	m.bellFlashUntilNano.Store(0)
	m.unsubscribeAll()
	m.cancelAllAgentTurnSettlements()
	m.stopOnce.Do(func() {
		if m.stopCh != nil {
			close(m.stopCh)
		}
	})
	m.stopAllLocalTermRecordings()

	var flushErr error
	if !m.quitDiscarded {
		if err := m.saveTerminalSessionStateSync(); err != nil && flushErr == nil {
			flushErr = err
		}
		m.prepareTerminalQuitArchives()
		if err := m.FlushTerminalCommanderSaves(); err != nil && flushErr == nil {
			flushErr = err
		}
	}
	// 归档已在退出检查阶段落盘或被用户明确放弃，销毁阶段不得再次触发保存
	for _, sess := range m.ws.Sessions {
		if sess != nil {
			sess.Archived = true
			for _, p := range sess.Panes {
				p.cleanupActiveSeedFile()
			}
		}
	}
	for _, tw := range m.ws.TearOutWindows {
		if tw != nil && tw.Session != nil {
			for _, p := range tw.Session.Panes {
				p.cleanupActiveSeedFile()
			}
		}
	}
	m.closeAllTerminals()
	if td := m.terminalShellTempDir(); td != "" {
		termkit.PruneHistorySeedFiles(td)
	}
	return flushErr
}

func (m *Module) newOutputPreview() *terminalOutputPreview {
	return &terminalOutputPreview{onWrite: &m.previewWriteSeq}
}

func (m *Module) recordVisualBellFlash(until time.Time) {
	if m == nil || until.IsZero() {
		return
	}
	ns := until.UnixNano()
	for {
		cur := m.bellFlashUntilNano.Load()
		if cur >= ns {
			return
		}
		if m.bellFlashUntilNano.CompareAndSwap(cur, ns) {
			return
		}
	}
}

func (m *Module) clearExpiredVisualBellFlash(now time.Time) {
	if m == nil {
		return
	}
	if until := m.bellFlashUntilNano.Load(); until > 0 && now.UnixNano() >= until {
		m.bellFlashUntilNano.CompareAndSwap(until, 0)
	}
}

func (m *Module) syncTickHints() {
	if m == nil {
		return
	}
	m.quittingFlag.Store(m.quitting)
	m.demoFlag.Store(m.isDemo())
	m.disableDesktopFlag.Store(m.disableDesktop())
	m.hasRadarUpdateUI.Store(m.ws.RadarUpdateUI != nil)
	m.hasPersistableSessions.Store(len(m.ws.Sessions) > 0 || len(m.ws.TearOutWindows) > 0)

	hasRunning := false
	hasWorking := false
	hasUnbaselined := false
	hasFallback := false
	for _, s := range m.ws.Sessions {
		if s == nil {
			continue
		}
		ap := s.activePane()
		if ap == nil || !ap.Running || ap.Exited {
			continue
		}
		hasRunning = true
		if s.Activity == "working" {
			hasWorking = true
		}
		if ap.OutputPreview != nil {
			if s.RadarPane != ap || !s.RadarHasPreviewSeq {
				hasUnbaselined = true
			} else if ap.OutputPreview.onWrite == nil {
				hasFallback = true
			}
		} else if ap.Term != nil || (m.ws.RadarUpdateUI != nil && len(ap.DemoLines) > 0) {
			hasFallback = true
		}
	}
	m.hasRunningRadar.Store(hasRunning)
	m.hasWorkingSession.Store(hasWorking)
	m.hasUnbaselinedRadar.Store(hasUnbaselined)
	m.hasFallbackRadar.Store(hasFallback)
}

// NeedsUITick reports whether the terminal module needs a UI-thread OnTick at (now, tick).
// Concurrency-safe for the shell background timer goroutine; returns false during static idle
// to avoid unnecessary 1Hz GPU repaints.
func (m *Module) NeedsUITick(now time.Time, _ uint64) bool {
	if m == nil || m.quittingFlag.Load() || m.demoFlag.Load() {
		return false
	}
	if m.bellFlashUntilNano.Load() > 0 {
		return true
	}
	if m.hasPersistableSessions.Load() {
		lastPersist := m.lastSessionPersistNano.Load()
		if lastPersist == 0 || now.Sub(time.Unix(0, lastPersist)) >= 5*time.Minute {
			return true
		}
	}
	if m.disableDesktopFlag.Load() && !m.hasRadarUpdateUI.Load() {
		return false
	}
	needsRadar := m.hasWorkingSession.Load() ||
		m.hasUnbaselinedRadar.Load() ||
		m.hasFallbackRadar.Load() ||
		(m.hasRunningRadar.Load() && m.previewWriteSeq.Load() != m.lastRadarWriteSeq.Load())
	if !needsRadar || m.radarPolling.Load() {
		return false
	}
	m.radarTickMu.Lock()
	due := m.lastRadarPollAt.IsZero() || now.Sub(m.lastRadarPollAt) >= 2*time.Second
	m.radarTickMu.Unlock()
	return due
}

// OnTick 每 2 秒执行一次非阻塞终端注意力雷达轮询，并每 5 分钟异步落盘一次终端会话布局与滚动缓冲。
func (m *Module) OnTick(now time.Time, _ int) {
	if m.quitting || m.isDemo() {
		return
	}
	m.clearExpiredVisualBellFlash(now)
	if len(m.ws.Sessions) > 0 || len(m.ws.TearOutWindows) > 0 {
		if m.lastSessionPersistAt.IsZero() {
			m.lastSessionPersistAt = now
			m.lastSessionPersistNano.Store(now.UnixNano())
		} else if now.Sub(m.lastSessionPersistAt) >= 5*time.Minute {
			m.lastSessionPersistAt = now
			m.lastSessionPersistNano.Store(now.UnixNano())
			m.saveTerminalSessionStateAsync()
		}
	}
	if m.disableDesktop() && m.ws.RadarUpdateUI == nil {
		m.syncTickHints()
		return
	}
	m.radarTickMu.Lock()
	due := m.lastRadarPollAt.IsZero() || now.Sub(m.lastRadarPollAt) >= 2*time.Second
	if due {
		m.lastRadarPollAt = now
	}
	m.radarTickMu.Unlock()
	if !due {
		m.syncTickHints()
		return
	}
	if !m.radarPolling.CompareAndSwap(false, true) {
		return
	}
	sampledWriteSeq := m.previewWriteSeq.Load()
	if m.ws.RadarUpdateUI != nil {
		defer m.radarPolling.Store(false)
		m.pollTerminalRadar()
		m.lastRadarWriteSeq.Store(sampledWriteSeq)
		m.syncTickHints()
		return
	}

	targets := m.collectTerminalRadarTargetsLocked()
	if len(targets) == 0 {
		m.lastRadarWriteSeq.Store(sampledWriteSeq)
		m.syncTickHints()
		m.radarPolling.Store(false)
		return
	}
	needsWorker := false
	for _, t := range targets {
		if !t.unchanged {
			needsWorker = true
			break
		}
	}
	if !needsWorker {
		samples := m.sampleTerminalRadarTargets(targets)
		m.applyTerminalRadarSamples(samples, now)
		m.lastRadarWriteSeq.Store(sampledWriteSeq)
		m.syncTickHints()
		m.radarPolling.Store(false)
		return
	}
	stopCh := m.stopCh
	go func() {
		defer m.radarPolling.Store(false)
		samples := m.sampleTerminalRadarTargets(targets)
		if len(samples) == 0 {
			m.lastRadarWriteSeq.Store(sampledWriteSeq)
			return
		}
		if stopCh != nil {
			select {
			case <-stopCh:
				return
			default:
			}
		}
		sampledAt := time.Now()
		m.updateUI(func() {
			if m.quitting {
				return
			}
			m.applyTerminalRadarSamples(samples, sampledAt)
			m.lastRadarWriteSeq.Store(sampledWriteSeq)
			m.syncTickHints()
			m.bumpSessionsAndChrome()
		})
	}()
}

// HandleShortcut 响应终端指挥塔专属全局与页面级快捷键（Alt+N / Alt+G / Ctrl+` / Ctrl+Shift+B）。
func (m *Module) HandleShortcut() bool {
	c := ui.Current()
	if c == nil {
		return false
	}
	ui.Shortcut(ui.Alt, ui.KeyN, func() {
		if m.AttentionTerminalCount() > 0 && m.JumpToNextAttentionTerminal() {
			m.bumpSessionsAndChrome()
		}
	})
	canHandleLocal := func() bool {
		if m.activeModule() != host.ModuleTerminal || m.ws.Appearance.Open {
			return false
		}
		if m.host != nil && m.host.Overlays() != nil && m.host.Overlays().HasBlockingModal() {
			return false
		}
		return true
	}
	ui.Shortcut(ui.Alt, ui.KeyG, func() {
		if canHandleLocal() {
			m.ToggleTerminalGridMode()
			m.bumpSidebar()
			m.bumpMain()
		}
	})
	ui.Shortcut(ui.Ctrl, ui.KeyBackquote, func() {
		if canHandleLocal() {
			m.ToggleServiceDrawer()
			m.bumpServicesAndChrome()
		}
	})
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyB, func() {
		if canHandleLocal() {
			m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
			m.bumpModal()
		}
	})
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyT, func() {
		if canHandleLocal() && m.RestoreLastClosedTerminal() {
			m.bumpSessionsAndChrome()
		}
	})
	ui.Shortcut(ui.Ctrl, ui.KeyTab, func() {
		if canHandleLocal() {
			m.openMRUSwitcher(1)
			m.bumpModal()
		}
	})
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab, func() {
		if canHandleLocal() {
			m.openMRUSwitcher(-1)
			m.bumpModal()
		}
	})
	return false
}

// OnNavigate 接收来自其他模块的终端启动或子功能直达路由参数。
func (m *Module) OnNavigate(payload any) {
	if payload == nil {
		return
	}
	switch v := payload.(type) {
	case host.TerminalLaunchRequest:
		_ = m.Open(v)
	case *host.TerminalLaunchRequest:
		if v != nil {
			_ = m.Open(*v)
		}
	case string:
		raw := strings.TrimSpace(v)
		switch strings.ToLower(raw) {
		case "":
			return
		case "appearance":
			m.OpenTerminalAppearanceDrawer(0)
		case "task":
			m.OpenNewTaskModal(m.activeTerminalProjectID(), false)
		case "batch":
			m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
		case "grid":
			m.ToggleTerminalGridMode()
		case "services":
			m.ToggleServiceDrawer()
		default:
			if m.findTerminalSession(raw) != nil {
				m.SelectTerminalSession(raw)
			}
		}
	}
}

func (m *Module) beginAppearancePreview() {
	if m.previewBackup != nil {
		return
	}
	tc := m.cfg().Terminal
	m.previewBackup = &terminalAppearancePreviewBackup{
		ThemeMode:        tc.ThemeMode,
		ThemePreset:      tc.ThemePreset,
		LightThemePreset: tc.LightThemePreset,
		DarkThemePreset:  tc.DarkThemePreset,
		ShaderPreset:     tc.ShaderPreset,
	}
}

func (m *Module) cancelAppearancePreview() {
	if m.previewBackup == nil {
		return
	}
	bk := *m.previewBackup
	m.previewBackup = nil
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.ThemeMode = bk.ThemeMode
		ac.Terminal.ThemePreset = bk.ThemePreset
		ac.Terminal.LightThemePreset = bk.LightThemePreset
		ac.Terminal.DarkThemePreset = bk.DarkThemePreset
		ac.Terminal.ShaderPreset = bk.ShaderPreset
	})
	m.ApplyTerminalThemeToAll()
}

// Commands 向全局命令面板贡献终端指挥塔高频动作（含双语 LanguageNeutralName 与实时预览回滚主题/着色器指令）。
func (m *Module) Commands() []host.CommandAction {
	items := []host.CommandAction{
		{
			ID:                  "terminal.new_task",
			Category:            "action",
			Title:               i18n.T("t_termcmd_action_quick_launch_task"),
			Subtitle:            i18n.T("t_nav_module_terminal_desc"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal new agent task launch claude codex agy",
			LanguageNeutralName: "Terminal: New Agent Task",
			Icon:                uikit.IconBolt,
			Priority:            88,
			Execute: func() {
				if m.host != nil && m.host.ActiveModule() != host.ModuleTerminal {
					m.host.Navigate(host.ModuleTerminal, nil)
				}
				m.OpenNewTaskModal(m.activeTerminalProjectID(), false)
			},
		},
		{
			ID:                  "terminal.batch_split",
			Category:            "action",
			Title:               i18n.T("t_termcmd_action_batch_split"),
			Subtitle:            i18n.T("t_termcmd_task_modal_batch_hint"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal batch split parallel worktree grid tasks",
			LanguageNeutralName: "Terminal: Batch Split Parallel Tasks",
			Icon:                uikit.IconLayers,
			Priority:            84,
			Execute: func() {
				if m.host != nil && m.host.ActiveModule() != host.ModuleTerminal {
					m.host.Navigate(host.ModuleTerminal, nil)
				}
				m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
			},
		},
		{
			ID:                  "terminal.toggle_quake",
			Category:            "action",
			Title:               i18n.T("t_term_act_quake_open"),
			Subtitle:            i18n.T("t_term_quake_title"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal quake dropdown panel top overlay",
			LanguageNeutralName: "Terminal: Toggle Quake Drop-Down Window",
			Icon:                uikit.IconTerminal,
			Priority:            82,
			Execute: func() {
				m.ToggleQuakeTerminal()
			},
		},
		{
			ID:                  "terminal.command_history",
			Category:            "action",
			Title:               i18n.T("t_term_hist_title"),
			Subtitle:            "Ctrl+Shift+H",
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal command history search recent window directory",
			LanguageNeutralName: "Terminal: Search Command History",
			Icon:                uikit.IconHistory,
			Priority:            81,
			Execute: func() {
				if m.host != nil && m.host.ActiveModule() != host.ModuleTerminal {
					m.host.Navigate(host.ModuleTerminal, nil)
				}
				m.OpenCommandHistoryModal(nil, nil)
			},
		},
		{
			ID:                  "terminal.restore_last_closed",
			Category:            "action",
			Title:               i18n.T("t_term_btn_undo_closed"),
			Subtitle:            "Ctrl+Shift+T",
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal undo reopen restore last closed tab pane",
			LanguageNeutralName: "Terminal: Reopen Last Closed Tab or Pane",
			Icon:                uikit.IconHistory,
			Priority:            80,
			Execute: func() {
				m.RestoreLastClosedTerminalWithToast()
			},
		},
		{
			ID:                  "terminal.toggle_grid",
			Category:            "action",
			Title:               i18n.T("t_termcmd_action_grid_mode"),
			Subtitle:            i18n.T("t_termcmd_shortcut_grid"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal monitor grid 2x2 split quad",
			LanguageNeutralName: "Terminal: Toggle 2x2 Monitor Grid",
			Icon:                uikit.IconGrid,
			Priority:            78,
			Execute: func() {
				if m.host != nil && m.host.ActiveModule() != host.ModuleTerminal {
					m.host.Navigate(host.ModuleTerminal, nil)
				}
				m.ToggleTerminalGridMode()
			},
		},
		{
			ID:                  "terminal.toggle_services",
			Category:            "action",
			Title:               i18n.T("t_termcmd_action_svc_drawer"),
			Subtitle:            i18n.T("t_termcmd_shortcut_svc_drawer"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal service drawer logs dev server backend",
			LanguageNeutralName: "Terminal: Toggle Background Service Drawer",
			Icon:                uikit.IconBottomPanel,
			Priority:            75,
			Execute: func() {
				if m.host != nil && m.host.ActiveModule() != host.ModuleTerminal {
					m.host.Navigate(host.ModuleTerminal, nil)
				}
				m.ToggleServiceDrawer()
			},
		},
		{
			ID:                  "terminal.open_appearance",
			Category:            "action",
			Title:               i18n.T("t_terminal_appearance_title"),
			Subtitle:            i18n.T("t_terminal_appearance_open_tip"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal appearance theme font ghostty palette cursor",
			LanguageNeutralName: "Terminal: Open Appearance and Themes",
			Icon:                uikit.IconPalette,
			Priority:            72,
			Execute: func() {
				m.OpenTerminalAppearanceDrawer(0)
			},
		},
		{
			ID:                  "terminal.mru_switcher",
			Category:            "action",
			Title:               i18n.T("t_term_act_mru_switcher"),
			Subtitle:            "Ctrl+Tab",
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal switch session tab mru recent",
			LanguageNeutralName: "Terminal: Switch Recent Session",
			Icon:                uikit.IconList,
			Priority:            70,
			Execute: func() {
				m.openMRUSwitcher(1)
			},
		},
		{
			ID:                  "terminal.toggle_debug_tap",
			Category:            "action",
			Title:               i18n.T("t_term_act_debug_tap"),
			Subtitle:            "VT Raw Stream Inspector",
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal debug tap vt raw ansi escape stream",
			LanguageNeutralName: "Terminal: Toggle VT Debug Tap Split",
			Icon:                uikit.IconCode,
			Priority:            68,
			Execute: func() {
				m.ToggleDebugTapForActive()
			},
		},
		{
			ID:                  "terminal.toggle_readonly",
			Category:            "action",
			Title:               i18n.T("t_term_act_readonly"),
			Subtitle:            i18n.T("t_term_badge_readonly"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal read only lock protect input",
			LanguageNeutralName: "Terminal: Toggle Pane Read-Only Lock",
			Icon:                uikit.IconShield,
			Priority:            66,
			Execute: func() {
				if sess := m.activeTerminalSession(); sess != nil {
					m.ToggleActivePaneReadOnly(sess, sess.activePane())
				}
			},
		},
		{
			ID:                  "terminal.toggle_broadcast",
			Category:            "action",
			Title:               i18n.T("t_term_act_broadcast"),
			Subtitle:            i18n.T("t_term_badge_broadcast"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal broadcast sync input panes",
			LanguageNeutralName: "Terminal: Toggle Broadcast Input to All Panes",
			Icon:                uikit.IconBroadcast,
			Priority:            65,
			Execute: func() {
				if sess := m.activeTerminalSession(); sess != nil {
					m.ToggleSessionBroadcast(sess)
				}
			},
		},
		{
			ID:                  "terminal.tear_out_tab",
			Category:            "action",
			Title:               i18n.T("t_term_act_tear_out"),
			Subtitle:            i18n.T("t_nav_module_terminal"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal tear out detach popout window",
			LanguageNeutralName: "Terminal: Tear Out Session to Standalone Window",
			Icon:                uikit.IconMonitor,
			Priority:            64,
			Execute: func() {
				if sess := m.activeTerminalSession(); sess != nil {
					_ = m.TearOutSession(sess.ID)
				}
			},
		},
		{
			ID:                  "terminal.ai_diagnose",
			Category:            "action",
			Title:               i18n.T("t_term_act_ai_diagnose"),
			Subtitle:            i18n.T("t_nav_module_terminal"),
			Badge:               i18n.T("t_nav_module_terminal"),
			Keywords:            "terminal ai diagnose error output analyze",
			LanguageNeutralName: "Terminal: AI Diagnose Output",
			Icon:                uikit.IconSparkle,
			Priority:            63,
			Execute: func() {
				if sess := m.activeTerminalSession(); sess != nil {
					m.DiagnoseActivePaneWithAI(sess.activePane())
				}
			},
		},
	}

	// 着色器预设实时预览指令（支持 OnPreview / OnCancelPreview 无损回滚）
	for _, sh := range []struct {
		id      string
		labelID string
		neutral string
	}{
		{"none", "t_term_cfg_shader_none", "Terminal Shader: None"},
		{"retro_crt", "t_term_cfg_shader_crt", "Terminal Shader: Retro CRT"},
		{"soft_glow", "t_term_cfg_shader_glow", "Terminal Shader: Soft Glow"},
	} {
		presetID := sh.id
		items = append(items, host.CommandAction{
			ID:                  "terminal.shader." + presetID,
			Category:            "appearance",
			Title:               i18n.T("t_term_cfg_shader_preset") + ": " + i18n.T(sh.labelID),
			Subtitle:            i18n.T("t_term_cfg_sec_visual_fx"),
			Badge:               i18n.T("t_term_cfg_shader_preset"),
			Keywords:            "terminal shader effect crt glow " + presetID,
			LanguageNeutralName: sh.neutral,
			Icon:                uikit.IconSparkle,
			Priority:            54,
			OnPreview: func() {
				m.beginAppearancePreview()
				m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ShaderPreset = presetID })
			},
			OnCancelPreview: func() {
				m.cancelAppearancePreview()
			},
			Execute: func() {
				m.previewBackup = nil
				m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ShaderPreset = presetID })
				m.saveTerminalConfigAndNotify("terminal_appearance")
			},
		})
	}

	// 精选终端配色实时预览指令（悬停/方向键即时预览，Esc 自动回滚）
	for _, thSpec := range []struct {
		id      string
		display string
	}{
		{"auto:dark", "AgentDeck Eye-Care Dark"},
		{"auto:light", "AgentDeck Eye-Care Light"},
		{"Catppuccin Mocha", "Catppuccin Mocha"},
		{"TokyoNight", "TokyoNight"},
		{"Dracula", "Dracula"},
		{"Gruvbox Dark", "Gruvbox Dark"},
		{"Nord", "Nord"},
		{"GitHub Dark", "GitHub Dark"},
		{"Solarized Light", "Solarized Light"},
	} {
		themeID := thSpec.id
		displayName := thSpec.display
		items = append(items, host.CommandAction{
			ID:                  "terminal.theme." + strings.ToLower(strings.ReplaceAll(themeID, " ", "_")),
			Category:            "appearance",
			Title:               i18n.T("t_terminal_appearance_tab_themes") + ": " + displayName,
			Subtitle:            i18n.T("t_terminal_appearance_title"),
			Badge:               i18n.T("t_terminal_appearance_tab_themes"),
			Keywords:            "terminal theme color scheme palette " + strings.ToLower(displayName),
			LanguageNeutralName: "Terminal Theme: " + displayName,
			Icon:                uikit.IconPalette,
			Priority:            50,
			OnPreview: func() {
				m.beginAppearancePreview()
				resolved := m.resolveSingleTerminalTheme(themeID, true)
				isDark := resolved != nil && termtheme.IsDarkColor(resolved.Background)
				m.updateCfg(func(ac *appcfg.Config) {
					ac.Terminal.ThemePreset = themeID
					if isDark {
						ac.Terminal.ThemeMode = "dark"
						ac.Terminal.DarkThemePreset = themeID
					} else {
						ac.Terminal.ThemeMode = "light"
						ac.Terminal.LightThemePreset = themeID
					}
				})
				m.ApplyTerminalThemeToAll()
			},
			OnCancelPreview: func() {
				m.cancelAppearancePreview()
			},
			Execute: func() {
				m.previewBackup = nil
				m.ApplyTerminalThemeSelection(themeID)
			},
		})
	}

	if attn := m.AttentionTerminalCount(); attn > 0 {
		items = append(items, host.CommandAction{
			ID:                  "terminal.next_attention",
			Category:            "action",
			Title:               i18n.Tf("t_termcmd_radar_banner_count", i18n.Args{"count": attn}),
			Subtitle:            i18n.T("t_termcmd_shortcut_next_attn"),
			Badge:               i18n.T("t_term_alert_badge_short"),
			Keywords:            "terminal attention alert bell radar ready next",
			LanguageNeutralName: "Terminal: Jump to Next Attention Session",
			Icon:                uikit.IconBell,
			Priority:            95,
			Execute: func() {
				m.JumpToNextAttentionTerminal()
			},
		})
	}
	return items
}

// LoadDemoData 加载演示模式下的项目分组、并发 Agent 会话、常驻服务、配色方案与归档快照。
func (m *Module) LoadDemoData() {
	m.closeAllTerminals()
	m.loadCustomTerminalSchemes()
	m.refreshTerminalProfiles()
	m.seedDemoTerminalCommander()
}

// RefreshDemoLocalizedData 在语言热切换时同步刷新演示数据中的本地化文本。
func (m *Module) RefreshDemoLocalizedData() {
	m.refreshDemoTerminalCommanderLocalized()
}

// AwakeActivityReason 向宿主智能防休眠报告当前是否存在正在运行的终端或常驻服务会话。
func (m *Module) AwakeActivityReason() (bool, string) {
	if m.activeTerminalCount() > 0 || m.runningServiceCount() > 0 {
		return true, "terminal"
	}
	return false, ""
}

// --- host.TerminalPort / host.TerminalControlPort / host.ActiveTerminalTarget 跨模块窄端口实现 ---

var _ host.ActiveTerminalTarget = (*Module)(nil)

// Open 按用户终端偏好在内嵌原生终端或外部 Windows Terminal 中打开会话。
func (m *Module) Open(req host.TerminalLaunchRequest) error {
	return m.dispatchTerminalLaunch(req)
}

func (m *Module) PrepareCommandLaunch(req host.TerminalLaunchRequest) (host.TerminalLaunchRequest, host.ActiveTerminalContext, error) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	cfg := m.cfg()
	if req.ProfileID == "" && !cfg.PreferEmbeddedTerminal() && req.Env.Kind != envscan.KindWSL {
		family := strings.ToLower(strings.TrimSpace(cfg.TerminalProfile))
		if family == "gitbash" {
			family = "bash"
		}
		if family == "cmd" || family == "pwsh" || family == "powershell" || family == "bash" {
			for _, p := range m.ws.Profiles {
				if !isWSLTermProfile(p) && termkit.ShellFamily(p.Program, false) == family {
					req.ProfileID = p.ID
					break
				}
			}
			if req.ProfileID == "" {
				return req, host.ActiveTerminalContext{}, fmt.Errorf("terminal shell profile %q is unavailable", family)
			}
		}
	}
	p, err := termkit.SelectCommandProfile(m.ws.Profiles, req.ProfileID, m.cfg().Terminal.DefaultProfileID, req.Env)
	if err != nil {
		return req, host.ActiveTerminalContext{}, err
	}
	if _, ok := m.findTerminalProfile(p.ID); !ok {
		m.ws.Profiles = append(m.ws.Profiles, p)
	}
	req.ProfileID, req.ExactProfile, req.StrictWorkDir = p.ID, true, req.WorkDir != ""
	isWSL := isWSLTermProfile(p) || req.Env.Kind == envscan.KindWSL
	return req, host.ActiveTerminalContext{ProfileID: p.ID, ShellFamily: termkit.ShellFamily(p.Program, isWSL), ShellProgram: p.Program, WorkDir: req.WorkDir, Env: req.Env, IsWSL: isWSL, Distro: firstNonEmpty(p.Distro, req.Env.Distro)}, nil
}

// ActiveTerminalContext 返回终端指挥塔当前活跃终端的只读上下文（项目目录、环境、Shell 族与 Agent）。
func (m *Module) ActiveTerminalContext() host.ActiveTerminalContext {
	sess := m.activeTerminalSession()
	if sess == nil {
		return host.ActiveTerminalContext{}
	}
	pane := sess.activePane()
	if pane == nil {
		return host.ActiveTerminalContext{}
	}
	isWSL := pane.Spec.IsWSL || isWSLTermProfile(pane.Profile) || pane.Env.Kind == envscan.KindWSL || sess.Env.Kind == envscan.KindWSL
	distro := firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro, sess.Env.Distro)
	env := pane.Env
	if env.ID == "" {
		env = sess.Env
	}
	if env.ID == "" && m.host != nil {
		for _, e := range m.host.Environments() {
			if isWSL {
				if e.Kind == envscan.KindWSL && (distro == "" || strings.EqualFold(e.Distro, distro)) {
					env = e
					break
				}
			} else if e.Kind == envscan.KindWindows {
				env = e
				break
			}
		}
	}
	if env.ID == "" && isWSL {
		env = envscan.Environment{
			ID:     "wsl:" + strings.ToLower(firstNonEmpty(distro, "default")),
			Kind:   envscan.KindWSL,
			Distro: distro,
			Label:  firstNonEmpty(distro, "WSL"),
		}
	}
	return host.ActiveTerminalContext{
		SessionID:    sess.ID,
		PaneID:       pane.ID,
		Title:        sess.displayTitle(),
		AgentID:      m.ActiveAgentID(),
		WorkDir:      pane.currentDir(),
		Env:          env,
		ProfileID:    pane.Profile.ID,
		ShellFamily:  detectTerminalShellFamily(pane.Profile.Program, isWSL),
		ShellProgram: pane.Profile.Program,
		IsWSL:        isWSL,
		Distro:       distro,
		HasActive:    true,
	}
}

// PasteToActiveTerminal 实现 host.ActiveTerminalTarget，委托给当前活跃终端粘贴逻辑。
func (m *Module) PasteToActiveTerminal(text string) error {
	return m.PasteToActive(text)
}

func detectTerminalShellFamily(program string, isWSL bool) string {
	if isWSL {
		return "bash"
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(program))), ".exe")
	switch base {
	case "pwsh", "powershell", "cmd", "bash", "zsh", "sh":
		return base
	case "git-bash":
		return "bash"
	default:
		return ""
	}
}

// ActiveAgentID 根据当前活跃终端会话的 AgentID、启动命令或窗口标题推断所属 Agent 规范标识。
func (m *Module) ActiveAgentID() string {
	sess := m.activeTerminalSession()
	if sess == nil {
		return ""
	}
	if norm := normalizeTerminalAgentID(sess.AgentID); norm != "" {
		return norm
	}
	probes := []string{sess.CustomTitle}
	if pane := sess.activePane(); pane != nil {
		probes = append(probes, strings.Join(pane.Spec.Command, " "), pane.Title)
		if pane.Term != nil {
			probes = append(probes, pane.Term.Title())
		}
	}
	for _, raw := range probes {
		if norm := normalizeTerminalAgentID(raw); norm != "" {
			return norm
		}
	}
	return ""
}

func normalizeTerminalAgentID(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" || low == "shell" {
		return ""
	}
	switch {
	case strings.Contains(low, "codex"):
		return "codex"
	case strings.Contains(low, "claude"):
		return "claude"
	case strings.Contains(low, "antigravity") || low == "agy" || strings.Contains(low, "agy "):
		return "antigravity"
	case strings.Contains(low, "gemini"):
		return "gemini"
	case strings.Contains(low, "grok"):
		return "grokbuild"
	case strings.Contains(low, "opencode"):
		return "opencode"
	case strings.Contains(low, "kiro"):
		return "kiro"
	case strings.Contains(low, "cursor"):
		return "cursor"
	default:
		return ""
	}
}

// PasteToActive 将命令文本安全粘贴到当前活跃终端光标处（不自动附带回车防止误执行）。
func (m *Module) PasteToActive(text string) error {
	sess := m.activeTerminalSession()
	if sess == nil {
		return errors.New("no active terminal session")
	}
	pane := sess.activePane()
	if pane == nil {
		return errors.New("no active terminal pane")
	}
	if pane.Term != nil {
		wire := text
		if !pane.kittyPasteMode.Load() {
			wire = termkit.NormalizePasteForTerminalInput(wire)
		}
		if wire != "" {
			pane.Term.Paste(wire)
			pane.ViewHandle.Focus()
		}
		return nil
	}
	if m.isDemo() || m.disableDesktop() {
		pane.DemoLines = append(pane.DemoLines, "$ "+strings.TrimSpace(text))
		return nil
	}
	return errors.New("active terminal is not attached")
}

// HasFocusedTerminal 检测当前帧焦点是否正落在任一内嵌终端或 SSH 终端画布内。
func (m *Module) HasFocusedTerminal() bool {
	for _, s := range m.allManagedTerminalSessions() {
		if s == nil {
			continue
		}
		for _, p := range s.Panes {
			if p != nil && (p.ViewHandle.Focused() || p.ViewHandle.FocusWithin()) {
				return true
			}
		}
	}
	if sshPort, ok := host.UseService[sshcore.WorkspacePort](m.host); ok && sshPort != nil && sshPort.HasFocusedTerminal() {
		return true
	}
	return false
}

// OpenLocalTerminalTab 打开本地 PowerShell / CMD / WSL 终端标签；若目标环境为 SSH 主机则路由至 SSH 端口。
func (m *Module) OpenLocalTerminalTab(req host.TerminalLaunchRequest, splitDir string) error {
	if req.Env.Kind == envscan.KindSSH {
		if sshPort, ok := host.UseService[sshcore.WorkspacePort](m.host); ok && sshPort != nil {
			hostID := strings.TrimPrefix(req.Env.ID, "ssh:")
			if hostID != "" {
				return sshPort.OpenHostTerminal(hostID)
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(splitDir)) {
	case "horizontal", "right", "h":
		if m.activeTerminalSession() != nil {
			return m.SplitActiveTerminalPane(termkit.SplitHorizontal, req.ProfileID)
		}
	case "vertical", "bottom", "v":
		if m.activeTerminalSession() != nil {
			return m.SplitActiveTerminalPane(termkit.SplitVertical, req.ProfileID)
		}
	}
	_, err := m.OpenEmbeddedTerminal(req)
	return err
}

// --- 宿主上下文轻量封装 ---

func (m *Module) unsubscribeAll() {
	if m.unsubPaste != nil {
		m.unsubPaste()
		m.unsubPaste = nil
	}
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
	if m.unsubAgentHook != nil {
		m.unsubAgentHook()
		m.unsubAgentHook = nil
	}
}

func (m *Module) cfg() appcfg.Config {
	if m.host != nil {
		return m.host.Config()
	}
	return appcfg.DefaultConfig()
}

func (m *Module) updateCfg(fn func(*appcfg.Config)) {
	if m.host != nil && fn != nil {
		m.host.UpdateConfig(fn)
	}
}

func (m *Module) saveConfigAsync() {
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
}

func (m *Module) publishConfigChanged(reason string) {
	if m.host != nil && m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.ConfigChangedEvent{Reason: reason})
	}
}

// saveTerminalConfigAndNotify 异步落盘配置并广播 ConfigChangedEvent，确保工作台/SSH 等已打开终端实时同步配色、字体与交互设置。
func (m *Module) saveTerminalConfigAndNotify(reason string) {
	m.saveConfigAsync()
	m.publishConfigChanged(reason)
	m.bumpAppearanceAndViews()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
}

func (m *Module) writable() bool {
	if m.host == nil {
		return false
	}
	return m.host.Writable()
}

func (m *Module) isRTL() bool {
	return m.host != nil && m.host.IsRTL()
}

func (m *Module) effectiveLocale() string {
	if m.host != nil {
		if loc := m.host.EffectiveLocale(); loc != "" {
			return loc
		}
	}
	return i18n.Active()
}

func (m *Module) kvLabelWidth(cjkW, nonCJKW float32) float32 {
	return uikit.KVLabelWidth(m.effectiveLocale(), cjkW, nonCJKW)
}

func (m *Module) effectiveDark(sysDark bool) bool {
	switch m.cfg().Appearance() {
	case appcfg.AppearanceLight:
		return false
	case appcfg.AppearanceDark:
		return true
	default:
		return sysDark
	}
}

func (m *Module) envs() []envscan.Environment {
	if m.host != nil {
		return m.host.Environments()
	}
	return nil
}

func (m *Module) activeModule() host.ModuleID {
	if m.host != nil {
		return m.host.ActiveModule()
	}
	return host.ModuleTerminal
}

func (m *Module) hostQuery() string {
	if m.host != nil {
		return m.host.Query()
	}
	return ""
}

func (m *Module) isWorkspaceMode() bool {
	if cwPort, ok := host.UseService[host.CodeWorkspacePort](m.host); ok && cwPort != nil {
		return cwPort.IsWorkspaceMode()
	}
	return false
}

func (m *Module) isCommandGuideDrawerOpen() bool {
	if cgPort, ok := host.UseService[host.CommandGuidePort](m.host); ok && cgPort != nil {
		return cgPort.IsDrawerOpen()
	}
	return false
}

func (m *Module) toggleCommandGuideDrawer() {
	if cgPort, ok := host.UseService[host.CommandGuidePort](m.host); ok && cgPort != nil {
		cgPort.ToggleDrawer()
		return
	}
	if m.host != nil && m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.OpenCommandGuideDrawerEvent{AgentID: m.ActiveAgentID()})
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
	if m.host != nil {
		m.host.Toast(host.ToastSpec{
			Title:       title,
			Description: desc,
			Kind:        kind,
		})
	}
}

func (m *Module) toastSpec(spec host.ToastSpec) {
	if m.host != nil {
		m.host.Toast(spec)
	}
}

func (m *Module) notify(spec host.NotificationSpec) {
	if m.host != nil {
		m.host.Notify(spec)
	}
}

func (m *Module) copyToClipboard(text string) {
	if m.focusContext != nil {
		m.focusContext.WriteClipboard(text)
	} else if !m.disableDesktop() {
		mygo.Clipboard.WriteText(text)
	}
	if m.host != nil {
		m.host.CopyToClipboard(text)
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
