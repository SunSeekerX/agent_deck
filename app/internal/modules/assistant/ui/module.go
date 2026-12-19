package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var (
	_ host.Feature               = (*Module)(nil)
	_ host.OverlayProvider       = (*Module)(nil)
	_ host.LifecycleHook         = (*Module)(nil)
	_ host.CommandProvider       = (*Module)(nil)
	_ host.RouteReceiver         = (*Module)(nil)
	_ host.ShortcutProvider      = (*Module)(nil)
	_ host.AwakeActivityProvider = (*Module)(nil)
	_ host.StorageLifecycleHook  = (*Module)(nil)
)

type markdownOptionsCacheKey struct {
	dark          bool
	presetID      string
	locale        string
	monoFont      string
	fontScale     float32
	fontWeight    int
	monoWeight    int
	controlRadius float32
}

// Module implements the single-canvas Native Agent Harness UI vertical feature.
type Module struct {
	chatState

	h host.HostContext

	// Fine-grained reactive revision signals (zero root DynamicOn rebuilds).
	railRev     uikit.Rev
	headerRev   uikit.Rev
	chatRev     uikit.Rev
	liveRev     uikit.Rev
	composerRev uikit.Rev
	paletteRev  uikit.Rev
	drawerRev   uikit.Rev

	// Off-UI-thread caches for context breakdown, installed skills, and @ workspace file mentions.
	ctxBreakdown         assistant.ContextBreakdownInfo
	ctxBreakdownThreadID string
	ctxBreakdownReady    bool
	ctxBreakdownSerial   uint64

	cachedSkills        []assistant.SkillRef
	cachedSkillsWorkDir string
	skillsLoaded        bool
	skillsSerial        uint64

	cachedGlobDir   string
	cachedGlobAt    time.Time
	cachedGlobFiles []string
	globLoading     bool
	globSerial      uint64

	// Inline Memory viewer/editor state inside Settings drawer.
	memoryEditorOpen    bool
	memoryScope         assistant.MemoryScope
	memoryLoadedScope   assistant.MemoryScope
	memoryLoadedWorkDir string
	memoryLoadedSerial  uint64
	memoryContent       string
	memoryPath          string
	memoryLoading       bool
	memorySaving        bool
	memorySerial        uint64

	// Model catalog grouped cleanly: Gateway / Configured / Custom / Local Agent Reuse, plus opt-in CLI delegates.
	rt                    *assistant.Runtime
	sources               []assistant.Source
	gatewaySources        []assistant.Source
	configuredSources     []assistant.Source
	localAgentSources     []assistant.Source
	discoveredLocalAgents []string
	customSources         []assistant.Source
	extras                []assistant.Source
	custom                inference.Model
	setup                 inference.Model
	customKey             string

	// Scheduled tasks state & linked-reply index.
	state        assistant.Snapshot
	currentIndex map[string]int
	linked       map[string][]int
	problem      string
	saving       bool
	discovering  bool
	opened       bool

	// Right slide-out Schedule Drawer (Order 32) state.
	schedDrawerOpen     bool
	schedTools          scheduleToolSelection
	schedSelectedID     string
	schedHistoryIdx     int
	schedEditMode       string // "" | "promote" | "proposal" | "edit" | "manual"
	schedEditTask       assistant.Task
	schedEditProposal   *assistant.ScheduleProposal
	schedEditThreadID   string
	schedEditTurnID     string
	schedEditStepID     string
	schedManualInstr    string
	schedManualEngine   string
	schedManualReviewer string
	schedRepeat         string
	schedClock          string
	schedDay            string
	schedChannel        assistant.Channel
	schedAddress        string
	schedSMTPServer     string
	schedSMTPAccount    string
	schedSMTPPassword   string
	schedWebhookSecret  string
	schedAuto           bool

	// Right slide-out Settings & Tools Drawer (Order 33) state.
	settings              assistant.Settings
	settingsReady         bool
	loadingSettings       bool
	settingsDrawerOpen    bool
	settingsSaved         bool
	settingsDirty         bool
	settingsCorrupt       bool
	settingsScroll        *ui.ScrollState
	syncSysPrompt         func()
	settingsSaveGen       uint64
	settingsSaveMu        sync.Mutex
	pendingSettings       *assistant.Settings
	pendingSettingsGen    uint64
	settingsDebounceMu    sync.Mutex
	settingsDebounceTimer *time.Timer
	cfgAddingTool         bool
	cfgToolKind           string // "command" | "http"
	cfgToolMethod         string // "GET" | "POST"
	cfgToolName           string
	cfgToolDesc           string
	cfgToolCmd            string
	cfgToolURL            string
	cfgToolParams         string
	cfgToolErr            string

	// Right slide-out Model Setup Drawer (Order 34) state.
	setupDrawerOpen bool

	// Memoized Markdown options and O(1) ContextStats cache.
	mdOptsKey        markdownOptionsCacheKey
	mdOptsCache      *markdown.Options
	ctxStatsKey      ctxStatsCacheKey
	ctxStatsVal      assistant.ContextStats
	ctxStatsValid    bool
	ctxStatsComputes uint64

	unsubs []func()

	// Concurrency-safe activity counters for AwakeActivityReason & Meta().Loading.
	liveBusyCount   atomic.Int32
	taskBusyCount   atomic.Int32
	taskPendingAttn atomic.Bool
	chatPendingAttn atomic.Bool
	pendingAttn     atomic.Bool

	// Concurrency-safe snapshot of normalized paths referenced by UI drafts
	// (m.chatDraft + m.drafts), published on the UI thread for Chats artifact cleanup.
	draftArtifactRefs atomic.Pointer[map[string]bool]

	// Lifecycle hooks may run from storage restoration workers.
	mu           sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	service      *assistant.Service
	book         *assistant.Chats
	loadingChats bool
	trackedLive  map[string]struct{}
	workers      sync.WaitGroup
}

func New() *Module {
	def := assistant.DefaultSettings()
	return &Module{
		chatState: chatState{
			permMode:     def.PermissionMode,
			reasoning:    def.Reasoning,
			allowCLI:     def.CLIDelegateEnabled(),
			todoExpanded: true,
			teamExpanded: false,
		},
		rt:              assistant.NewRuntime(),
		settings:        def,
		settingsScroll:  ui.NewScrollState(),
		memoryScope:     assistant.MemoryGlobal,
		cfgToolKind:     "command",
		cfgToolMethod:   "GET",
		schedHistoryIdx: -1,
		schedRepeat:     "weekly",
		schedClock:      "17:00",
		schedDay:        "5",
	}
}

func (*Module) ID() host.ModuleID { return host.ModuleAssistant }

func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:        host.ModuleAssistant,
		Group:     host.GroupAgents,
		Hidden:    true,
		LabelKey:  "t_assistant_name",
		DescKey:   "t_assistant_intro",
		Icon:      uikit.IconSparkle,
		Loading:   m.isAnyBusy,
		AccentDot: m.hasPendingAttention,
	}
}

func tr(k string) string { return i18n.T("t_assistant_" + k) }

func (m *Module) Init(h host.HostContext) error {
	m.h = h
	if m.permMode == "" {
		m.permMode = assistant.PermAuto
	}
	if m.reasoning == "" {
		m.reasoning = assistant.ReasoningAuto
	}
	if m.rt != nil {
		m.rt.SetSkillProvider(m.collectHostSkills)
	}
	if bus := h.Events(); bus != nil {
		m.unsubs = []func(){
			uistore.Subscribe(bus, func(host.RefreshRequestedEvent) { m.start() }),
			uistore.Subscribe(bus, func(host.ReviewLoopChangedEvent) {
				if m.h != nil {
					m.h.UpdateUI(func() {
						m.railRev.Bump()
					})
				}
			}),
			uistore.Subscribe(bus, func(host.AgentsRefreshedEvent) {
				m.catalog()
				m.refreshClients()
				m.syncHostMCPServers()
				m.refreshSkillsAsync(m.chatDraft.WorkDir)
			}),
			uistore.Subscribe(bus, func(ev host.ConfigChangedEvent) {
				if ev.Reason == "privacy_mask" {
					uikit.BatchUI(func() {
						m.chatRev.Bump()
						m.composerRev.Bump()
						m.drawerRev.Bump()
					})
					return
				}
				m.catalog()
				m.syncHostMCPServers()
				uikit.BatchUI(func() {
					m.chatRev.Bump()
					m.composerRev.Bump()
					m.drawerRev.Bump()
				})
			}),
			uistore.Subscribe(bus, func(host.GatewayStateChangedEvent) { m.catalog() }),
		}
	}
	return nil
}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.h)
}

func (m *Module) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

func (m *Module) maskEndpoint(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskEndpoint(raw)
}

func (m *Module) maskFreeText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskFreeText(privacy.MaskPath(raw))
}

func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "assistant.open",
			Title:    tr("name"),
			Subtitle: tr("intro"),
			Icon:     uikit.IconSparkle,
			Category: "action",
			Keywords: "assistant harness chat agent workflow",
			Execute:  func() { m.h.Navigate(m.ID(), "chat") },
		},
		{
			ID:       "assistant.schedules",
			Title:    tr("drawer_schedules"),
			Subtitle: tr("name"),
			Icon:     uikit.IconClock,
			Category: "action",
			Keywords: "assistant schedule task cron reminder",
			Execute:  func() { m.h.Navigate(m.ID(), "schedules") },
		},
		{
			ID:       "assistant.settings",
			Title:    tr("cfg_title"),
			Subtitle: tr("name"),
			Icon:     uikit.IconSettings,
			Category: "action",
			Keywords: "assistant settings tools prompt yolo reasoning",
			Execute:  func() { m.h.Navigate(m.ID(), "settings") },
		},
	}
}

func (m *Module) OnNavigate(payload any) {
	route, _ := payload.(string)
	switch route {
	case "orchestrate":
		uikit.BatchUI(func() {
			m.startChats()
			m.hideHistory = false
			if m.orchPane() != nil {
				m.railTab = railTabOrchestrate
			}
			m.railRev.Bump()
		})
	case "schedules":
		uikit.BatchUI(func() {
			m.startChats()
			m.hideHistory = false
			m.railTab = 1
			m.railRev.Bump()
		})
	case "settings":
		m.startChats()
		m.openSettingsDrawer()
	case "setup":
		m.startChats()
		m.openSetupDrawer()
	default:
		uikit.BatchUI(func() {
			m.schedDrawerOpen = false
			m.settingsDrawerOpen = false
			m.setupDrawerOpen = false
			m.startChats()
			m.drawerRev.Bump()
		})
	}
}

func (m *Module) OnEnter() {
	m.opened = true
	m.start()
	m.startChats()
	m.bumpAll()
}

func (*Module) OnLeave() {}

func (m *Module) HandleShortcut() bool {
	if ui.Current() == nil || m.h == nil {
		return false
	}
	ui.Shortcut(ui.Cmd, ui.KeyN, func() {
		if m.h == nil || m.h.ActiveModule() != m.ID() {
			return
		}
		uikit.BatchUI(func() {
			m.newChat()
		})
	})
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		if m.h == nil || m.h.ActiveModule() != m.ID() {
			return
		}
		uikit.BatchUI(func() {
			if m.hideHistory || m.railTab != 0 {
				m.hideHistory = false
				m.railTab = 0
				m.railRev.Bump()
			}
			uikit.FocusAndSelectAllInput(m.searchInputRef)
		})
	})
	return false
}

func (m *Module) AwakeActivityReason() (bool, string) {
	if m.isAnyBusy() {
		return true, "t_assistant_name"
	}
	return false, ""
}

func (m *Module) isAnyBusy() bool {
	return m.sending || m.liveBusyCount.Load() > 0 || m.taskBusyCount.Load() > 0
}

func (m *Module) orchPane() host.OrchestrationPanePort {
	if m.h == nil {
		return nil
	}
	p, ok := host.LookupService[host.OrchestrationPanePort](m.h.Services())
	if !ok {
		return nil
	}
	return p
}

func (m *Module) hasPendingAttention() bool {
	if orch := m.orchPane(); orch != nil && orch.AttentionBadgeCount() > 0 {
		return true
	}
	return m.taskPendingAttn.Load() || m.chatPendingAttn.Load() || m.pendingAttn.Load()
}

func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:     "assistant.schedules",
		Kind:   uistore.OverlayDrawer,
		Order:  32,
		IsOpen: func() bool { return m.schedDrawerOpen },
		OnEscape: func() bool {
			if !m.schedDrawerOpen {
				return false
			}
			if m.saving {
				uikit.TriggerDialogMaskShake("as-sched")
				return true
			}
			m.closeScheduleDrawer()
			return true
		},
		Render: m.renderScheduleDrawer,
	})
	stack.Register(host.OverlaySpec{
		ID:     "assistant.settings",
		Kind:   uistore.OverlayDrawer,
		Order:  33,
		IsOpen: func() bool { return m.settingsDrawerOpen },
		OnEscape: func() bool {
			if !m.settingsDrawerOpen {
				return false
			}
			if m.memorySaving {
				uikit.TriggerDialogMaskShake("as-cfg")
				return true
			}
			m.closeSettingsDrawer()
			return true
		},
		Render: m.renderSettingsDrawer,
	})
	stack.Register(host.OverlaySpec{
		ID:     "assistant.setup",
		Kind:   uistore.OverlayDrawer,
		Order:  34,
		IsOpen: func() bool { return m.setupDrawerOpen },
		OnEscape: func() bool {
			if !m.setupDrawerOpen {
				return false
			}
			if m.saving {
				uikit.TriggerDialogMaskShake("as-setup")
				return true
			}
			m.closeSetupDrawer()
			return true
		},
		Render: m.renderSetupDrawer,
	})
}

func (m *Module) BeforeQuit(bool) *host.QuitBlocker {
	if m.state.SaveFailed || m.chatData.SaveFailed {
		return &host.QuitBlocker{
			ModuleID:   m.ID(),
			HasUnsaved: true,
			Reason:     tr("error_store"),
			RetrySave: func() error {
				svc := m.svc()
				if svc == nil {
					return assistant.ErrStore
				}
				return m.retryRecords(svc)
			},
		}
	}
	return nil
}

func (m *Module) Shutdown(ctx context.Context) error {
	for _, off := range m.unsubs {
		off()
	}
	m.unsubs = nil
	return m.close(ctx)
}

func (m *Module) BeforeStorageRestore(ctx context.Context) error { return m.close(ctx) }

func (m *Module) AfterStorageRestore(_ *storage.Hub) {
	m.h.UpdateUI(func() {
		uikit.BatchUI(func() {
			m.state = assistant.Snapshot{}
			m.currentIndex = nil
			m.linked = nil
			m.problem = ""
			m.setup = inference.Model{}
			m.custom = inference.Model{}
			m.customKey = ""
			m.sources = nil
			m.gatewaySources = nil
			m.configuredSources = nil
			m.localAgentSources = nil
			m.discoveredLocalAgents = nil
			m.customSources = nil
			m.extras = nil
			m.schedDrawerOpen = false
			m.schedSelectedID = ""
			m.schedEditMode = ""
			m.schedEditProposal = nil
			m.schedAddress = ""
			m.schedSMTPServer = ""
			m.schedSMTPAccount = ""
			m.clearScheduleSecrets()
			m.settings = assistant.DefaultSettings()
			m.settingsReady = false
			m.settingsDrawerOpen = false
			m.settingsSaved = false
			m.settingsDirty = false
			m.settingsCorrupt = false
			m.resetCustomToolForm()
			m.setupDrawerOpen = false
			m.ctxBreakdown = assistant.ContextBreakdownInfo{}
			m.ctxBreakdownThreadID = ""
			m.ctxBreakdownReady = false
			m.ctxStatsValid = false
			m.cachedSkills = nil
			m.cachedSkillsWorkDir = ""
			m.skillsLoaded = false
			m.cachedGlobDir = ""
			m.cachedGlobAt = time.Time{}
			m.cachedGlobFiles = nil
			m.globLoading = false
			m.memoryEditorOpen = false
			m.memoryLoadedScope = ""
			m.memoryLoadedWorkDir = ""
			m.memoryLoadedSerial = 0
			m.memoryContent = ""
			m.memoryPath = ""
			m.memoryLoading = false
			m.memorySaving = false
			m.rt = assistant.NewRuntime()
			m.rt.SetSkillProvider(m.collectHostSkills)
			m.resetChats()
			m.saving = false
			m.discovering = false
			m.liveBusyCount.Store(0)
			m.taskBusyCount.Store(0)
			m.taskPendingAttn.Store(false)
			m.chatPendingAttn.Store(false)
			m.pendingAttn.Store(false)
			m.start()
			m.startChats()
			m.bumpAll()
		})
	})
}

func (m *Module) bumpAll() {
	uikit.BatchUI(func() {
		m.railRev.Bump()
		m.headerRev.Bump()
		m.chatRev.Bump()
		m.liveRev.Bump()
		m.composerRev.Bump()
		m.paletteRev.Bump()
		m.drawerRev.Bump()
	})
}

func (m *Module) svc() *assistant.Service {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.service
}

func (m *Module) close(ctx context.Context) error {
	m.flushSettingsSaveSync()
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
	}
	svc, book := m.service, m.book
	m.service, m.book = nil, nil
	m.trackedLive = nil
	m.mu.Unlock()

	m.rt.SetTaskLister(nil)

	var shutdownErr error
	if svc != nil {
		shutdownErr = svc.Shutdown(ctx)
	}
	if book != nil {
		shutdownErr = errors.Join(shutdownErr, book.Shutdown(ctx))
	}
	if m.rt != nil {
		shutdownErr = errors.Join(shutdownErr, m.rt.Close())
	}
	done := make(chan struct{})
	go func() { m.workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	m.mu.Lock()
	m.cancel = nil
	m.loadingChats = false
	m.mu.Unlock()
	return shutdownErr
}

func (m *Module) start() {
	if m.h == nil || m.h.IsDemo() || !m.h.DisableDesktop() && m.h.Window() == nil || m.h.DisableDesktop() && m.h.Hub() == nil || !m.h.Writable() || m.h.DataDir() == "" || m.h.Hub() != nil && m.h.Hub().ReadOnly() {
		return
	}
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.ctx, m.cancel = ctx, cancel
	m.workers.Add(1)
	m.mu.Unlock()

	m.loadingSettings = true
	m.drawerRev.Bump()
	m.syncHostMCPServers()
	dir := m.h.DataDir()
	go func() {
		defer m.workers.Done()
		model, modelErr := assistant.LoadModel(dir)
		loadedSettings, settingsErr := assistant.LoadSettings(dir)
		delegates := registry.InstalledDelegates()
		if ctx.Err() != nil {
			return
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			uikit.BatchUI(func() {
				if modelErr != nil {
					m.problem = tr("error_store")
					m.headerRev.Bump()
				}
				m.custom = model
				if m.setupDrawerOpen {
					m.loadSetupForm()
				}
				m.extras = nil
				for _, d := range delegates {
					m.extras = append(m.extras, assistant.DelegateSource(d, dir))
				}
				m.settingsCorrupt = settingsErr != nil
				m.loadingSettings = false
				m.settingsReady = true
				m.applyLoadedSettings(loadedSettings)
				m.catalog()
				if m.settingsCorrupt {
					m.headerRev.Bump()
				}
				m.syncHostMCPServers()
				m.refreshSkillsAsync(m.chatDraft.WorkDir)
				m.mu.Lock()
				if ctx.Err() != nil {
					m.mu.Unlock()
					return
				}
				m.workers.Add(1)
				m.mu.Unlock()
				go m.openService(ctx, dir)
				m.startChats()
			})
		})
	}()
}

func (m *Module) openService(ctx context.Context, dir string) {
	defer m.workers.Done()
	service, e := assistant.Open(dir, m.rt)
	if e != nil {
		m.h.UpdateUI(func() {
			if ctx.Err() == nil {
				m.problem = tr("error_store")
				m.headerRev.Bump()
			}
		})
		return
	}
	m.mu.Lock()
	if ctx.Err() != nil {
		m.mu.Unlock()
		_ = service.Shutdown(context.Background())
		return
	}
	m.service = service
	m.mu.Unlock()

	// Wire read-only task lister so Harness tools (list_schedules) can inspect schedules.
	m.rt.SetTaskLister(func() []assistant.Task {
		return service.Snapshot().Tasks
	})

	previous := map[string]assistant.Phase{}
	first := true
	for {
		next := service.Snapshot()
		index := make(map[string]int, len(next.Tasks))
		linked := make(map[string][]int)
		phases := make(map[string]assistant.Phase, len(next.Tasks))
		var notices []assistant.Task
		var busyCnt int32
		needAttn := false
		for i, t := range next.Tasks {
			index[t.ID] = i
			if origin := t.Request.OriginReply; origin != "" {
				linked[origin] = append(linked[origin], i)
			}
			p := t.Current.Phase
			phases[t.ID] = p
			if p.Busy() {
				busyCnt++
			}
			if p == assistant.Review || p == assistant.Uncertain {
				needAttn = true
			}
			old, seen := previous[t.ID]
			if old == p || first && p != assistant.Grace {
				continue
			}
			if p == assistant.Grace || (!p.Busy() && (old.Busy() || !seen || p == assistant.Review || p == assistant.Uncertain)) {
				notices = append(notices, t)
			}
		}
		first = false
		previous = phases
		m.taskBusyCount.Store(busyCnt)
		m.setTaskPendingAttention(needAttn)

		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			uikit.BatchUI(func() {
				m.state = next
				m.currentIndex = index
				m.linked = linked
				m.railRev.Bump()
				m.headerRev.Bump()
				m.drawerRev.Bump()
				m.chatRev.Bump()
				uikit.BumpChrome()
			})
			for _, t := range notices {
				id := t.ID
				runID := t.Current.ID
				n := host.NotificationSpec{
					ID:       "assistant_" + id,
					Category: "assistant",
					Title:    tr("name"),
					Body:     phaseLabel(t.Current.Phase),
					Level:    "info",
					OnClick: func() {
						m.h.Navigate(m.ID(), "schedules")
						m.openScheduleDrawerTask(id)
					},
				}
				if t.Current.Phase == assistant.Grace {
					n.Level = "warning"
					n.Body = tr("grace")
					n.Timeout = assistant.SendDelay
					n.ActionLabel = tr("stop")
					n.OnClick = func() {
						m.do(assistant.Command{ID: id, RunID: runID, Op: assistant.Stop})
					}
				}
				m.h.Notify(n)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-service.Changes():
		}
	}
}

func (m *Module) setTaskPendingAttention(taskAttn bool) {
	m.taskPendingAttn.Store(taskAttn)
	m.pendingAttn.Store(m.taskPendingAttn.Load() || m.chatPendingAttn.Load())
}

func (m *Module) setChatPendingAttention(chatAttn bool) {
	m.chatPendingAttn.Store(chatAttn)
	m.pendingAttn.Store(m.taskPendingAttn.Load() || m.chatPendingAttn.Load())
}

// refreshChatPendingAttention must ONLY be called on the UI main thread.
func (m *Module) refreshChatPendingAttention() {
	chatAttn := false
	for _, lv := range m.liveTurns {
		if lv.WaitingApproval || lv.WaitingPlan || lv.WaitingQuestion {
			chatAttn = true
			break
		}
	}
	m.setChatPendingAttention(chatAttn)
}

func (m *Module) collectHostSkills() []assistant.SkillRef {
	if m.h == nil {
		return nil
	}
	var entries []model.SkillEntry
	if rp, ok := host.UseService[host.RulesRuntimePort](m.h); ok && rp != nil {
		entries = rp.Skills()
	}
	if len(entries) == 0 {
		if ap, ok := host.UseService[registry.AgentRuntimePort](m.h); ok && ap != nil {
			entries = ap.Skills()
		}
	}
	if len(entries) == 0 {
		return nil
	}
	out := make([]assistant.SkillRef, 0, len(entries))
	for _, se := range entries {
		slug := assistant.NormalizeSkillSlug(firstNonEmpty(se.Name, se.ID))
		if slug == "" {
			continue
		}
		out = append(out, assistant.SkillRef{
			Slug:        slug,
			Name:        firstNonEmpty(se.Name, slug),
			Description: se.Description,
			Source:      firstNonEmpty(se.AgentName, se.EnvLabel, "host"),
			FilePath:    se.SkillMDPath,
			Content:     se.Content,
		})
	}
	return out
}

func (m *Module) syncHostMCPServers() {
	if m.h == nil || m.rt == nil || m.h.IsDemo() {
		return
	}
	var servers []appcfg.MCPServerConfig
	servers = m.h.Config().MCPServers
	if len(servers) == 0 {
		if rp, ok := host.UseService[host.RulesRuntimePort](m.h); ok && rp != nil {
			servers = rp.MCPServers()
		}
	}
	if len(servers) == 0 {
		if ap, ok := host.UseService[registry.AgentRuntimePort](m.h); ok && ap != nil {
			servers = ap.MCPServers()
		}
	}
	m.rt.SyncMCPServers(servers)
}

func (m *Module) settingsPending() bool {
	return !m.settingsReady && m.h != nil && !m.h.IsDemo() && m.h.DataDir() != ""
}

// localAgentReuseAllowed reports whether local installed Agent configs may be exposed
// to the Assistant runtime right now. Until persisted settings.json has been loaded from disk,
// it fails closed so startup discovery events can never transiently expose disabled local agents.
func (m *Module) localAgentReuseAllowed() bool {
	return !m.settingsPending() && !m.settingsCorrupt && m.settings.LocalAgentReuseEnabled()
}

func (m *Module) catalog() {
	if m.h == nil || m.h.IsDemo() {
		return
	}
	var addr string
	if gw, ok := host.UseService[host.GatewayRuntimePort](m.h); ok && gw.Running() {
		addr = gw.Addr()
		if addr == "" {
			addr = m.h.Config().EffectiveGatewayClientAddr()
		}
	}

	seen := make(map[string]bool)
	var gwList, cfgList, customList, detectedLocalList []assistant.Source
	addUnique := func(dst *[]assistant.Source, model inference.Model) {
		src, ok := assistant.ModelSource(model)
		if !ok || seen[src.ID] {
			return
		}
		seen[src.ID] = true
		*dst = append(*dst, src)
	}

	if m.custom.Valid() {
		addUnique(&customList, m.custom)
	}
	for _, model := range inference.ConfiguredModels(m.h.Config(), addr) {
		if strings.HasPrefix(model.ID, "gateway:") {
			addUnique(&gwList, model)
		} else {
			addUnique(&cfgList, model)
		}
	}
	if a, ok := host.UseService[registry.AgentRuntimePort](m.h); ok {
		for _, ag := range a.Agents() {
			model, ok := registry.AssistantModel(ag)
			if !ok {
				continue
			}
			addUnique(&detectedLocalList, model)
		}
	}

	var localList []assistant.Source
	if m.localAgentReuseAllowed() {
		localList = detectedLocalList
	}

	// Ordering: Gateway -> Configured -> Custom -> Local Agent Reuse; CLI delegates stay strictly opt-in in m.extras!
	models := make([]assistant.Source, 0, len(gwList)+len(cfgList)+len(customList)+len(localList))
	models = append(models, gwList...)
	models = append(models, cfgList...)
	models = append(models, customList...)
	models = append(models, localList...)

	m.gatewaySources = gwList
	m.configuredSources = cfgList
	m.customSources = customList
	m.discoveredLocalAgents = make([]string, len(detectedLocalList))
	for i, src := range detectedLocalList {
		m.discoveredLocalAgents[i] = src.ID
	}
	m.localAgentSources = localList
	m.sources = append(models, m.extras...)
	m.rt.SetSources(m.sources)

	// Only auto-select defaultModelID on brand-new/empty conversations;
	// for existing non-empty conversations, preserve the conversation's engine
	// so prior history is never silently routed to another model.
	c := m.currentChat()
	hasHistory := c.ID != "" && len(c.Turns) > 0
	if !hasHistory {
		cur := m.source(m.chatDraft.Engine)
		if cur.ID == "" || cur.CLI || !m.draftEngineExplicit {
			m.chatDraft.Engine = m.defaultModelID()
			if cur.ID == "" || cur.CLI {
				m.draftEngineExplicit = false
			}
		}
	} else if strings.TrimSpace(m.chatDraft.Engine) == "" {
		m.chatDraft.Engine = conversationLastEngine(c.Turns)
	}
	if m.chatDraft.Reviewer != "" {
		if rev := m.source(m.chatDraft.Reviewer); rev.ID == "" || rev.CLI {
			m.chatDraft.Reviewer = ""
		}
	}
	// Restore saved DefaultReviewer once the catalog becomes available after settings load.
	if !hasHistory && m.chatDraft.Reviewer == "" && strings.TrimSpace(m.settings.DefaultReviewer) != "" {
		if rev := m.source(m.settings.DefaultReviewer); rev.ID != "" && !rev.CLI {
			m.chatDraft.Reviewer = rev.ID
		}
	}
	// Strip revoked reviewers from stashed per-thread drafts so switching back never blocks sending.
	for tid, draft := range m.drafts {
		if draft.Reviewer != "" {
			if rev := m.source(draft.Reviewer); rev.ID == "" || rev.CLI {
				draft.Reviewer = ""
				m.drafts[tid] = draft
			}
		}
	}
	m.composerRev.Bump()
	m.drawerRev.Bump()
}

func (m *Module) defaultModelID() string {
	if def := strings.TrimSpace(m.settings.DefaultEngine); def != "" {
		if src := m.source(def); src.ID != "" && !src.CLI {
			return src.ID
		}
	}
	for _, s := range m.gatewaySources {
		return s.ID
	}
	for _, s := range m.configuredSources {
		return s.ID
	}
	for _, s := range m.customSources {
		return s.ID
	}
	for _, s := range m.localAgentSources {
		return s.ID
	}
	for _, s := range m.sources {
		if !s.CLI {
			return s.ID
		}
	}
	return ""
}

func (m *Module) nonCLISources() []assistant.Source {
	total := len(m.gatewaySources) + len(m.configuredSources) + len(m.customSources) + len(m.localAgentSources)
	if total > 0 {
		out := make([]assistant.Source, 0, total)
		out = append(out, m.gatewaySources...)
		out = append(out, m.configuredSources...)
		out = append(out, m.customSources...)
		out = append(out, m.localAgentSources...)
		return out
	}
	var out []assistant.Source
	for _, src := range m.sources {
		if !src.CLI {
			out = append(out, src)
		}
	}
	return out
}

func (m *Module) selectModelSource(id string) {
	if m.settingsPending() {
		return
	}
	src := m.source(id)
	if src.ID == "" || src.CLI {
		return
	}
	uikit.BatchUI(func() {
		m.chatDraft.Engine = src.ID
		m.draftEngineExplicit = true
		m.settings.DefaultEngine = src.ID
		m.composerRev.Bump()
		m.drawerRev.Bump()
	})
	m.saveSettingsAsync()
}

func (m *Module) setLocalAgentReuse(enabled bool) {
	if m.settingsPending() || m.settingsCorrupt {
		return
	}
	if m.settingsReady && m.settings.LocalAgentReuseEnabled() == enabled {
		return
	}
	var revokedIDs []string
	if !enabled {
		for _, src := range m.localAgentSources {
			if src.ID != "" {
				revokedIDs = append(revokedIDs, src.ID)
			}
		}
	}
	uikit.BatchUI(func() {
		m.settings.DisableLocalAgentReuse = !enabled
		if !enabled {
			if cur := m.source(m.settings.DefaultEngine); cur.Origin == assistant.SourceOriginLocalAgent {
				m.settings.DefaultEngine = ""
			}
			if cur := m.source(m.settings.DefaultReviewer); cur.Origin == assistant.SourceOriginLocalAgent {
				m.settings.DefaultReviewer = ""
			}
		}
		m.catalog()
		m.composerRev.Bump()
		m.drawerRev.Bump()
	})
	if len(revokedIDs) > 0 {
		if book := m.chats(); book != nil {
			book.RevokeEngines(revokedIDs...)
		}
		if svc := m.svc(); svc != nil {
			svc.RevokeEngines(revokedIDs...)
		}
	}
	m.saveSettingsAsync()
}

func (m *Module) clearCustomModel() {
	if m.saving || !m.custom.Valid() || m.h == nil {
		return
	}
	dir := m.h.DataDir()
	if m.h.IsDemo() || !m.h.Writable() || dir == "" {
		m.report(assistant.ErrStore)
		return
	}
	customSrc, _ := assistant.ModelSource(m.custom)
	m.saving = m.background(func(ctx context.Context) {
		err := assistant.DeleteModel(dir)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			m.saving = false
			if err != nil {
				m.report(err)
				m.drawerRev.Bump()
				return
			}
			uikit.BatchUI(func() {
				m.custom = inference.Model{}
				m.setup = inference.Model{Upstream: ir.UpstreamSpec{Protocol: ir.ProtocolOpenAIChat}}
				m.customKey = ""
				if customSrc.ID != "" {
					if m.settings.DefaultEngine == customSrc.ID {
						m.settings.DefaultEngine = ""
					}
					if m.settings.DefaultReviewer == customSrc.ID {
						m.settings.DefaultReviewer = ""
					}
				}
				m.catalog()
				if customSrc.ID != "" {
					if book := m.chats(); book != nil {
						book.RevokeEngines(customSrc.ID)
					}
					if svc := m.svc(); svc != nil {
						svc.RevokeEngines(customSrc.ID)
					}
				}
				m.composerRev.Bump()
				m.drawerRev.Bump()
			})
			m.saveSettingsAsync()
			m.h.Toast(host.ToastSpec{Title: tr("service_drawer_title"), Description: tr("service_custom_cleared"), Kind: "success"})
		})
	})
	m.drawerRev.Bump()
}

func (m *Module) source(id string) assistant.Source {
	for _, src := range m.sources {
		if src.ID == id {
			return src
		}
	}
	return assistant.Source{}
}

func (m *Module) report(e error) {
	if e == nil || m.h == nil {
		return
	}
	if errors.Is(e, assistant.ErrChatFull) {
		m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("chat_blocked"), Kind: "warning"})
		return
	}
	if errors.Is(e, assistant.ErrModelChanged) {
		m.h.Toast(host.ToastSpec{Title: tr("model_switch_title"), Description: tr("model_switch_notice"), Kind: "warning"})
		return
	}
	if errors.Is(e, assistant.ErrConflict) {
		m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("error_conflict"), Kind: "error"})
		return
	}
	var f assistant.Fault
	if !errors.As(e, &f) {
		f = assistant.ErrInvalid
	}
	m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("error_" + string(f)), Kind: "error"})
}

func (m *Module) do(c assistant.Command) {
	svc := m.svc()
	if svc == nil {
		return
	}
	m.background(func(ctx context.Context) {
		err := svc.Control(c)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || svc != m.svc() {
				return
			}
			if err != nil {
				m.report(err)
				return
			}
			uikit.BatchUI(func() {
				if c.Op == assistant.Forget && m.schedSelectedID == c.ID {
					m.schedSelectedID = ""
					m.schedHistoryIdx = -1
				}
				if c.Op == assistant.Repeat {
					m.schedEditMode = ""
				}
				m.railRev.Bump()
				m.drawerRev.Bump()
				m.headerRev.Bump()
				m.chatRev.Bump()
			})
		})
	})
}

func (m *Module) openSetupDrawer() {
	m.flushDebouncedSettingsSave()
	uikit.BatchUI(func() {
		m.schedDrawerOpen = false
		m.settingsDrawerOpen = false
		m.loadSetupForm()
		m.setupDrawerOpen = true
		m.drawerRev.Bump()
	})
}

func (m *Module) loadSetupForm() {
	m.setup = m.custom
	if m.setup.Upstream.Protocol == "" {
		m.setup.Upstream.Protocol = ir.ProtocolOpenAIChat
	}
	m.customKey = m.setup.Upstream.APIKey
	m.setup.Upstream.APIKey = ""
}

func (m *Module) closeSetupDrawer() {
	uikit.BatchUI(func() {
		m.setupDrawerOpen = false
		m.setup = inference.Model{}
		m.customKey = ""
		m.drawerRev.Bump()
	})
}

func sameCustomEndpoint(a, b string) bool {
	na := strings.TrimRight(strings.TrimSpace(a), "/")
	nb := strings.TrimRight(strings.TrimSpace(b), "/")
	return na != "" && na == nb
}

func (m *Module) saveModel() {
	if m.saving || m.settingsPending() {
		return
	}
	candidate := m.setup
	if candidate.Upstream.Protocol == "" {
		candidate.Upstream.Protocol = ir.ProtocolOpenAIChat
	}
	candidate.Upstream.BaseURL = strings.TrimSpace(candidate.Upstream.BaseURL)
	candidate.Name = strings.TrimSpace(candidate.Name)
	// Per DEC.md: preserve existing secret when only model/protocol/metadata change on the same endpoint;
	// never reuse the old key when switching to a different upstream BaseURL.
	if candidate.Upstream.APIKey == "" && sameCustomEndpoint(candidate.Upstream.BaseURL, m.custom.Upstream.BaseURL) {
		candidate.Upstream.APIKey = m.customKey
	}
	candidate.ID = "local_setup"
	candidate.Label = tr("model_group_custom")
	if !candidate.Valid() {
		m.report(assistant.ErrInput)
		return
	}
	m.syncHostMCPServers()
	dir := m.h.DataDir()
	if m.h.IsDemo() || !m.h.Writable() || dir == "" {
		m.report(assistant.ErrStore)
		return
	}
	m.saving = m.background(func(ctx context.Context) {
		err := assistant.SaveModel(dir, candidate)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			m.saving = false
			if err != nil {
				m.report(err)
				m.drawerRev.Bump()
				return
			}
			uikit.BatchUI(func() {
				m.custom = candidate
				m.setup = inference.Model{}
				m.customKey = ""
				m.setupDrawerOpen = false
				m.catalog()
				if src, ok := assistant.ModelSource(candidate); ok {
					m.chatDraft.Engine = src.ID
					m.draftEngineExplicit = true
					m.settings.DefaultEngine = src.ID
					m.saveSettingsAsync()
				}
				m.composerRev.Bump()
				m.drawerRev.Bump()
			})
		})
	})
	m.drawerRev.Bump()
}

func (m *Module) drawerMotion() s.Attr {
	if m.h != nil && m.h.IsRTL() {
		return uikit.DrawerMotionRTL
	}
	return uikit.DrawerMotion
}

func (m *Module) markdownOptions(p uikit.Palette) *markdown.Options {
	key := markdownOptionsCacheKey{
		dark:          p.Dark,
		presetID:      p.PresetID,
		locale:        i18n.Active(),
		monoFont:      p.MonoFont,
		fontScale:     p.FontScale,
		fontWeight:    p.FontWeight,
		monoWeight:    p.MonoFontWeight,
		controlRadius: p.ControlRadius,
	}
	if m.mdOptsCache != nil && m.mdOptsKey == key {
		return m.mdOptsCache
	}
	opts := uikit.MarkdownOptions(p, uikit.MarkdownCodeLabels{
		Copy:            tr("copy"),
		Copied:          tr("copied"),
		PasteToTerminal: tr("code_paste"),
		RunInTerminal:   tr("code_run"),
	}, uikit.MarkdownCodeCallbacks{
		OnPaste: m.pasteMarkdownCodeToTerminal,
		OnRun:   m.runMarkdownCodeInTerminal,
	})
	m.mdOptsKey = key
	m.mdOptsCache = opts
	return opts
}

func (m *Module) pasteMarkdownCodeToTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.h == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.h.Services()); ok && dp != nil {
		if dp.PasteIntoActiveTerminal(clean) {
			return
		}
	}
	if tc, ok := host.LookupService[host.TerminalControlPort](m.h.Services()); ok && tc != nil {
		if err := tc.PasteToActive(clean); err == nil {
			return
		}
	}
	if bus := m.h.Events(); bus != nil {
		uistore.Publish(bus, host.TerminalPasteRequestEvent{Text: clean})
	}
}

func (m *Module) runMarkdownCodeInTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.h == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.h.Services()); ok && dp != nil {
		if dp.RunInNewTerminal(clean) {
			return
		}
	}
	req := host.TerminalLaunchRequest{
		Title:   uikit.TruncateText(strings.Join(strings.Fields(clean), " "), 36),
		WorkDir: strings.TrimSpace(m.chatDraft.WorkDir),
		Command: clean,
	}
	if tc, ok := host.LookupService[host.TerminalControlPort](m.h.Services()); ok && tc != nil {
		if err := tc.Open(req); err == nil {
			return
		}
	}
	if tp, ok := host.LookupService[host.TerminalPort](m.h.Services()); ok && tp != nil {
		if err := tp.Open(req); err == nil {
			return
		}
	}
	if tp := m.h.Terminal(); tp != nil {
		_ = tp.Open(req)
	}
}

func phaseLabel(ph assistant.Phase) string { return tr("phase_" + string(ph)) }

func channelName(c assistant.Channel) string {
	switch c {
	case assistant.Draft:
		return tr("draft")
	case assistant.Organize:
		return tr("organize")
	case assistant.Submit:
		return tr("submit")
	case assistant.WeCom:
		return tr("wecom")
	case assistant.Feishu:
		return tr("feishu")
	case assistant.DingTalk:
		return tr("ding")
	case assistant.SMTP:
		return "SMTP"
	}
	return "Webhook"
}

func taskTitle(t assistant.Task) string {
	text := strings.Join(strings.Fields(t.Request.Instruction), " ")
	if t.Request.Delivery.Channel == assistant.Organize {
		return tr("organize")
	}
	if text == "" {
		return tr("chat_task")
	}
	return uikit.TruncateText(text, 64)
}

func formatScheduleBadge(plan assistant.Schedule) string {
	if !plan.Valid() {
		return ""
	}
	clock := fmt.Sprintf("%02d:%02d", plan.Hour, plan.Minute)
	switch plan.Repeat {
	case "weekly":
		return fmt.Sprintf("%s %s %s", tr("weekly"), tr(fmt.Sprintf("day_%d", plan.Day)), clock)
	case "monthly":
		return fmt.Sprintf("%s %d · %s", tr("monthly"), plan.Day, clock)
	default:
		return fmt.Sprintf("%s %s", tr(plan.Repeat), clock)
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

func shortModelName(src assistant.Source) string {
	if src.ID == "" {
		return ""
	}
	name := src.Label
	if _, model, ok := strings.Cut(name, " · "); ok && !src.CLI {
		name = model
	}
	return uikit.TruncateText(name, 28)
}

func (m *Module) selectedTask() (assistant.Task, bool) {
	if i, ok := m.currentIndex[m.schedSelectedID]; ok && i < len(m.state.Tasks) {
		return m.state.Tasks[i], true
	}
	return assistant.Task{}, false
}

func (m *Module) scheduledTaskCount() int {
	n := 0
	for _, t := range m.state.Tasks {
		if t.Schedule.Valid() && !t.Paused {
			n++
		}
	}
	return n
}

func (m *Module) removeAttachment(index int) {
	if index < 0 || index >= len(m.chatDraft.Paths) {
		return
	}
	m.chatDraft.Paths = slices.Delete(m.chatDraft.Paths, index, index+1)
	m.syncDraftArtifactRefs()
	m.composerRev.Bump()
}

func (m *Module) retryAllRecords() {
	if svc := m.svc(); svc != nil {
		m.background(func(ctx context.Context) {
			if err := m.retryRecords(svc); err != nil {
				m.h.UpdateUI(func() {
					if ctx.Err() == nil {
						m.report(err)
					}
				})
			}
		})
		return
	}
	m.chatOperation((*assistant.Chats).RetrySave, nil)
}
