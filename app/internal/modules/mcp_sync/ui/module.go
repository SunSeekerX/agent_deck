package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// ProjectFolder describes a lightweight workspace project root used by Project Assets and Security Scope.
type ProjectFolder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// MCPRoutePayload describes structured navigation parameters targeting ModuleMCP.
type MCPRoutePayload struct {
	Tab       int // 0=MCP Servers, 1=Hooks & Permissions Security
	OpenModal string
}

// RulesRoutePayload describes structured navigation parameters targeting ModuleRules.
type RulesRoutePayload struct {
	Tab       int // 0=Rules, 1=Skills, 2=Project Assets, 3=Hooks & Security
	EnvFilter string
	RuleID    string
	SkillID   string
}

// Controller holds shared state for both MCPFeature (host.ModuleMCP) and RulesFeature (host.ModuleRules).
type Controller struct {
	securityClosed   atomic.Bool
	skillStageRunner uistore.LatestRunner
	skillStageMu     sync.Mutex
	skillStageDone   chan struct{}
	skillStageReady  *syncmgr.StagedSkillSnapshot
	skillCleanupWG   sync.WaitGroup
	host             host.HostContext
	initialized      bool
	scanning         bool

	// Shared MCP / Rules / Skills data
	mcpServers []appcfg.MCPServerConfig
	ruleFiles  []syncmgr.RuleFile
	skills     []syncmgr.SkillEntry
	folders    []ProjectFolder

	// MCP sub-tab (0=MCP Servers, 1=Hooks & Permissions Security) + editor/preview modals
	mcpTab      int
	mcpModal    mcpModalState
	syncPreview mcpSyncPreviewModalState
	secModal    bool

	// Rules / Skills sub-tab & editor state
	rulesTab        int // 0=Rules, 1=Skills, 2=Project Assets, 3=Hooks & Security
	rulesEnvFilter  string
	selectedRuleID  string
	selectedSkillID string
	skillCopyTarget string
	ruleBuf         *editor.Buffer
	ruleEditor      *editor.State
	ruleDirty       bool
	ruleDrafts      map[string]*ruleDraftState
	rulesQuitOpen   bool
	rulesQuitBusy   bool
	rulesQuitBypass bool
	rulesQuitError  string

	// Cross-agent rule sync inline panel state
	ruleSyncOpen     bool
	ruleSyncSourceID string
	ruleSyncTargets  map[string]bool
	ruleSyncBusy     bool

	// MCP audit, paste/template modals, new skill modal, project assets, hooks & permissions security
	secUI *mcpSecurityUIState

	// Event bus subscriptions & scan generation
	scanSeq         uint64
	unsubAgents     func()
	unsubConfig     func()
	unsubRelock     func()
	unsubRefresh    func()
	unsubRemoteSync func()

	// 细粒度响应式版本修订号（按子域隔离，避免整树重建）
	mcpRev    uikit.Rev
	rulesRev  uikit.Rev
	skillsRev uikit.Rev
	assetsRev uikit.Rev
	secRev    uikit.Rev
	modalRev  uikit.Rev
}

func (ctrl *Controller) bumpAllScoped() {
	ctrl.mcpRev.Bump()
	ctrl.rulesRev.Bump()
	ctrl.skillsRev.Bump()
	ctrl.assetsRev.Bump()
	ctrl.secRev.Bump()
	ctrl.modalRev.Bump()
	uikit.BumpChrome()
}

var _ host.RulesRuntimePort = (*Controller)(nil)

// NewController constructs a shared controller for MCPFeature and RulesFeature.
func NewController() *Controller {
	return &Controller{
		rulesEnvFilter:  "all",
		skillCopyTarget: "claude",
		ruleDrafts:      make(map[string]*ruleDraftState),
		ruleSyncTargets: make(map[string]bool),
	}
}

func (ctrl *Controller) init(h host.HostContext) error {
	if ctrl.initialized && ctrl.host == h && !ctrl.securityClosed.Load() {
		return nil
	}
	ctrl.host = h
	ctrl.initialized = true
	ctrl.securityClosed.Store(false)
	if ctrl.ruleDrafts == nil {
		ctrl.ruleDrafts = make(map[string]*ruleDraftState)
	}
	if ctrl.ruleSyncTargets == nil {
		ctrl.ruleSyncTargets = make(map[string]bool)
	}
	ctrl.ensureMCPSecUI()
	if h == nil {
		return nil
	}

	host.ProvideService[host.RulesRuntimePort](h, ctrl)

	if h.IsDemo() {
		ctrl.loadDemoData()
	} else {
		ctrl.syncFromHostSources()
		ctrl.refreshLocalDiscoveryAsync()
	}

	if bus := h.Events(); bus != nil {
		if ctrl.unsubAgents == nil {
			ctrl.unsubAgents = uistore.Subscribe(bus, func(_ host.AgentsRefreshedEvent) {
				if !ctrl.isDemo() {
					ctrl.syncFromHostSources()
					ctrl.refreshLocalDiscoveryAsync()
				}
			})
		}
		if ctrl.unsubConfig == nil {
			ctrl.unsubRelock = uistore.Subscribe(bus, func(host.PrivacyRelockEvent) { ctrl.relockPrivacy() })
			ctrl.unsubConfig = uistore.Subscribe(bus, func(ev host.ConfigChangedEvent) {
				if ctrl.privacyMask() && ctrl.secUI != nil {
					ctrl.secUI.ModalRevealSecrets = false
				}
				if ev.Reason != "privacy_mask" && !ctrl.isDemo() && ctrl.host != nil {
					cfgMCP := ctrl.host.Config().MCPServers
					if len(cfgMCP) > 0 || len(ctrl.mcpServers) == 0 {
						ctrl.mcpServers = cloneConfiguredMCPServers(cfgMCP)
					}
				}
				ctrl.mcpRev.Bump()
				ctrl.rulesRev.Bump()
				ctrl.skillsRev.Bump()
				ctrl.assetsRev.Bump()
				ctrl.secRev.Bump()
				ctrl.modalRev.Bump()
				uikit.BumpChrome()
			})
		}
		if ctrl.unsubRefresh == nil {
			ctrl.unsubRefresh = uistore.Subscribe(bus, func(ev host.RefreshRequestedEvent) {
				if !ctrl.isDemo() {
					ctrl.refreshLocalDiscoveryForEnvsAsync(ev.Environments)
				}
			})
		}
		if ctrl.unsubRemoteSync == nil {
			ctrl.unsubRemoteSync = uistore.Subscribe(bus, func(ev host.RemoteHostSyncEvent) {
				if !ctrl.isDemo() {
					ctrl.mergeRemoteHostSync(ev)
				}
			})
		}
	}
	return nil
}

func (ctrl *Controller) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ctrl.shutdownContext(ctx)
}

func (ctrl *Controller) shutdownContext(ctx context.Context) error {
	ctrl.securityClosed.Store(true)
	stageErr := ctrl.stopSkillStaging(ctx)
	ctrl.scanSeq++
	ctrl.scanning = false
	if ctrl.secUI != nil && ctrl.secUI.PendingSkillSnapshot != nil {
		ctrl.secUI.PendingSkillSnapshot.Cleanup()
		ctrl.secUI.PendingSkillSnapshot = nil
	}
	if ctrl.unsubAgents != nil {
		ctrl.unsubAgents()
		ctrl.unsubAgents = nil
	}
	if ctrl.unsubRelock != nil {
		ctrl.unsubRelock()
		ctrl.unsubRelock = nil
	}
	if ctrl.unsubConfig != nil {
		ctrl.unsubConfig()
		ctrl.unsubConfig = nil
	}
	if ctrl.unsubRefresh != nil {
		ctrl.unsubRefresh()
		ctrl.unsubRefresh = nil
	}
	if ctrl.unsubRemoteSync != nil {
		ctrl.unsubRemoteSync()
		ctrl.unsubRemoteSync = nil
	}
	return stageErr
}

func resolveSharedController(h host.HostContext, current *Controller) *Controller {
	if h != nil {
		if existing, ok := host.UseService[*Controller](h); ok && existing != nil {
			return existing
		}
		if current == nil {
			current = NewController()
		}
		host.ProvideService[*Controller](h, current)
		return current
	}
	if current == nil {
		return NewController()
	}
	return current
}

// --- MCPFeature (host.ModuleMCP) ---

// MCPFeature implements the MCP Servers + Hooks/Permissions Security vertical feature.
type MCPFeature struct {
	ctrl *Controller
}

var (
	_ host.Feature             = (*MCPFeature)(nil)
	_ host.OverlayProvider     = (*MCPFeature)(nil)
	_ host.LifecycleHook       = (*MCPFeature)(nil)
	_ host.ExternalNavProvider = (*MCPFeature)(nil)
	_ host.CommandProvider     = (*MCPFeature)(nil)
	_ host.RouteReceiver       = (*MCPFeature)(nil)
	_ host.DemoLoader          = (*MCPFeature)(nil)
)

// NewMCPFeature constructs the MCP Servers feature, optionally sharing an explicit Controller.
func NewMCPFeature(ctrl ...*Controller) *MCPFeature {
	var c *Controller
	if len(ctrl) > 0 && ctrl[0] != nil {
		c = ctrl[0]
	} else {
		c = NewController()
	}
	return &MCPFeature{ctrl: c}
}

// Controller returns the underlying shared module controller.
func (f *MCPFeature) Controller() *Controller { return f.ctrl }

// ID returns host.ModuleMCP.
func (f *MCPFeature) ID() host.ModuleID { return host.ModuleMCP }

// Meta returns navigation rail metadata for MCP Servers.
func (f *MCPFeature) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleMCP,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_mcp",
		DescKey:      "t_nav_module_mcp_desc",
		Icon:         uikit.IconMCP,
		ShortcutKey:  ui.Key3,
		ShortcutHint: "Ctrl+3",
		Badge: func() string {
			if f.ctrl != nil && len(f.ctrl.mcpServers) > 0 {
				return fmt.Sprintf("%d", len(f.ctrl.mcpServers))
			}
			return ""
		},
	}
}

// Init binds or shares Controller on HostContext.
func (f *MCPFeature) Init(h host.HostContext) error {
	f.ctrl = resolveSharedController(h, f.ctrl)
	return f.ctrl.init(h)
}

// Render draws the MCP Servers + Hooks/Permissions Security view.
func (f *MCPFeature) Render(p uikit.Palette) {
	f.ctrl.renderMCPModule(p)
}

// RegisterOverlays registers MCP add/edit, JSON paste, official templates, and Hooks/Security modals.
func (f *MCPFeature) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "mcp_editor_modal",
		Kind:  uistore.OverlayModal,
		Order: 30,
		IsOpen: func() bool {
			return f.ctrl != nil && f.ctrl.mcpModal.Open
		},
		OnEscape: func() bool {
			if f.ctrl == nil || !f.ctrl.mcpModal.Open {
				return false
			}
			f.ctrl.closeMCPModal()
			f.ctrl.modalRev.Bump()
			return true
		},
		Render: func(p uikit.Palette) {
			f.ctrl.renderMCPModal(p)
		},
	})
	stack.Register(host.OverlaySpec{
		ID:    "mcp_paste_modal",
		Kind:  uistore.OverlayModal,
		Order: 31,
		IsOpen: func() bool {
			return f.ctrl != nil && f.ctrl.secUI != nil && f.ctrl.secUI.PasteModalOpen
		},
		OnEscape: func() bool {
			if f.ctrl == nil || f.ctrl.secUI == nil || !f.ctrl.secUI.PasteModalOpen {
				return false
			}
			f.ctrl.secUI.PasteModalOpen = false
			f.ctrl.modalRev.Bump()
			return true
		},
		Render: func(p uikit.Palette) {
			f.ctrl.renderMCPPasteModal(p, f.ctrl.ensureMCPSecUI())
		},
	})
	stack.Register(host.OverlaySpec{
		ID:    "mcp_template_modal",
		Kind:  uistore.OverlayModal,
		Order: 32,
		IsOpen: func() bool {
			return f.ctrl != nil && f.ctrl.secUI != nil && f.ctrl.secUI.TemplateModalOpen
		},
		OnEscape: func() bool {
			if f.ctrl == nil || f.ctrl.secUI == nil || !f.ctrl.secUI.TemplateModalOpen {
				return false
			}
			f.ctrl.secUI.TemplateModalOpen = false
			f.ctrl.modalRev.Bump()
			return true
		},
		Render: func(p uikit.Palette) {
			f.ctrl.renderMCPTemplateModal(p, f.ctrl.ensureMCPSecUI())
		},
	})
	stack.Register(host.OverlaySpec{
		ID:    "mcp_hooks_security_modal",
		Kind:  uistore.OverlayModal,
		Order: 33,
		IsOpen: func() bool {
			return f.ctrl != nil && f.ctrl.secModal
		},
		OnEscape: func() bool {
			if f.ctrl == nil || !f.ctrl.secModal {
				return false
			}
			f.ctrl.secModal = false
			f.ctrl.modalRev.Bump()
			return true
		},
		Render: func(p uikit.Palette) {
			f.ctrl.renderHooksSecurityModal(p)
		},
	})
	stack.Register(host.OverlaySpec{
		ID:    "mcp_sync_preview_modal",
		Kind:  uistore.OverlayModal,
		Order: 35,
		IsOpen: func() bool {
			return f.ctrl != nil && f.ctrl.syncPreview.Open
		},
		OnEscape: func() bool {
			if f.ctrl == nil || !f.ctrl.syncPreview.Open {
				return false
			}
			if f.ctrl.syncPreview.Executing {
				uikit.TriggerDialogMaskShake("mcp_sync_preview_modal")
				return true
			}
			f.ctrl.syncPreview.Open = false
			f.ctrl.modalRev.Bump()
			return true
		},
		Render: func(p uikit.Palette) {
			f.ctrl.renderMCPSyncPreviewModal(p)
		},
	})
}

// OnEnter ensures security config is ready if the Hooks/Security tab is active.
func (f *MCPFeature) OnEnter() {
	if f.ctrl != nil && f.ctrl.mcpTab == 1 {
		f.ctrl.ensureSecurityConfigLoaded(false)
	}
}

// OnLeave runs when leaving ModuleMCP.
func (f *MCPFeature) OnLeave() {
	if f.ctrl != nil {
		f.ctrl.relockPrivacy()
	}
}

func (ctrl *Controller) relockPrivacy() {
	if ctrl.secUI != nil && ctrl.secUI.ModalRevealSecrets {
		ctrl.secUI.ModalRevealSecrets = false
		ctrl.modalRev.Bump()
	}
}

func (ctrl *Controller) closeMCPModal() {
	ctrl.mcpModal.Open = false
	if ctrl.secUI != nil {
		ctrl.secUI.ModalRevealSecrets = false
		ctrl.secUI.ModalHydratedOpen = false
	}
}

// BeforeQuit delegates quit blocking strictly to RulesFeature to avoid duplicate blockers.
func (f *MCPFeature) BeforeQuit(_ bool) *host.QuitBlocker { return nil }

// Shutdown cleans up subscriptions on the shared controller.
func (f *MCPFeature) Shutdown(ctx context.Context) error {
	if f.ctrl != nil {
		return f.ctrl.shutdownContext(ctx)
	}
	return nil
}

// HasUnsavedDrafts reports whether the shared controller holds any unsaved rule drafts.
func (f *MCPFeature) HasUnsavedDrafts() bool {
	return f.ctrl != nil && f.ctrl.HasUnsavedDrafts()
}

// OnNavigate handles string or MCPRoutePayload parameters.
func (f *MCPFeature) OnNavigate(payload any) {
	if f.ctrl == nil || payload == nil {
		return
	}
	switch v := payload.(type) {
	case MCPRoutePayload:
		f.ctrl.mcpTab = v.Tab
		switch strings.ToLower(strings.TrimSpace(v.OpenModal)) {
		case "add":
			f.ctrl.OpenAddMCPModal()
		case "paste":
			f.ctrl.OpenPasteMCPModal()
		case "templates":
			f.ctrl.OpenTemplateMCPModal()
		case "security":
			f.ctrl.OpenHooksSecurityModal()
		}
	case *MCPRoutePayload:
		if v != nil {
			f.OnNavigate(*v)
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "security", "hooks":
			f.ctrl.mcpTab = 1
			f.ctrl.ensureSecurityConfigLoaded(false)
		case "servers", "mcp":
			f.ctrl.mcpTab = 0
		case "add":
			f.ctrl.OpenAddMCPModal()
		case "paste":
			f.ctrl.OpenPasteMCPModal()
		case "templates":
			f.ctrl.OpenTemplateMCPModal()
		}
	}
	f.ctrl.mcpRev.Bump()
	f.ctrl.secRev.Bump()
	f.ctrl.modalRev.Bump()
}

// Commands exposes MCP quick actions to the command palette.
func (f *MCPFeature) Commands() []host.CommandAction {
	cat := i18n.T("t_nav_module_mcp")
	return []host.CommandAction{
		{
			ID:       "mcp.open",
			Category: cat,
			Title:    i18n.T("t_nav_module_mcp"),
			Subtitle: i18n.T("t_nav_module_mcp_desc"),
			Keywords: "mcp server sync stdio http sse claude codex cursor",
			Icon:     uikit.IconMCP,
			Priority: 74,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.mcpTab = 0
					f.ctrl.host.Navigate(host.ModuleMCP, nil)
					f.ctrl.mcpRev.Bump()
				}
			},
		},
		{
			ID:       "mcp.add",
			Category: cat,
			Title:    i18n.T("t_mcp_btn_add"),
			Subtitle: i18n.T("t_modals_mcp_title_add"),
			Keywords: "mcp add new create server",
			Icon:     uikit.IconPlus,
			Priority: 66,
			Execute: func() {
				if f.ctrl != nil {
					if f.ctrl.host != nil {
						f.ctrl.host.Navigate(host.ModuleMCP, nil)
					}
					f.ctrl.OpenAddMCPModal()
				}
			},
		},
		{
			ID:       "mcp.sync_all",
			Category: cat,
			Title:    i18n.T("t_mcp_btn_sync_all"),
			Subtitle: i18n.T("t_mcp_header_subtitle"),
			Keywords: "mcp sync push all agents",
			Icon:     uikit.IconRefresh,
			Priority: 62,
			Execute: func() {
				if f.ctrl != nil {
					if f.ctrl.host != nil {
						f.ctrl.host.Navigate(host.ModuleMCP, nil)
					}
					f.ctrl.guardedSyncAllMCP()
				}
			},
		},
		{
			ID:       "mcp.security_hooks",
			Category: cat,
			Title:    i18n.T("t_rules_tab_security"),
			Subtitle: i18n.T("t_sec_header_subtitle"),
			Keywords: "hooks permissions sandbox security claude codex",
			Icon:     uikit.IconShield,
			Priority: 60,
			Execute: func() {
				if f.ctrl != nil {
					f.ctrl.mcpTab = 1
					f.ctrl.ensureSecurityConfigLoaded(false)
					if f.ctrl.host != nil {
						f.ctrl.host.Navigate(host.ModuleMCP, nil)
					}
					f.ctrl.mcpRev.Bump()
					f.ctrl.secRev.Bump()
				}
			},
		},
	}
}

// LoadDemoData populates shared demo MCP servers, rules, skills, and security presets.
func (f *MCPFeature) LoadDemoData() {
	if f.ctrl != nil {
		f.ctrl.loadDemoData()
	}
}

// RefreshDemoLocalizedData refreshes localized strings in shared demo data.
func (f *MCPFeature) RefreshDemoLocalizedData() {
	if f.ctrl != nil {
		f.ctrl.refreshDemoLocalizedData()
	}
}

// --- RulesFeature (host.ModuleRules) ---

// RulesFeature implements the Rules Editor, Skills Library, Project Assets, and Cross-Agent Rule Sync vertical feature.
type RulesFeature struct {
	ctrl *Controller
}

var (
	_ host.Feature             = (*RulesFeature)(nil)
	_ host.OverlayProvider     = (*RulesFeature)(nil)
	_ host.LifecycleHook       = (*RulesFeature)(nil)
	_ host.ExternalNavProvider = (*RulesFeature)(nil)
	_ host.CommandProvider     = (*RulesFeature)(nil)
	_ host.RouteReceiver       = (*RulesFeature)(nil)
	_ host.DemoLoader          = (*RulesFeature)(nil)
)

// NewRulesFeature constructs the Rules & Skills feature, optionally sharing an explicit Controller.
func NewRulesFeature(ctrl ...*Controller) *RulesFeature {
	var c *Controller
	if len(ctrl) > 0 && ctrl[0] != nil {
		c = ctrl[0]
	} else {
		c = NewController()
	}
	return &RulesFeature{ctrl: c}
}

// Controller returns the underlying shared module controller.
func (f *RulesFeature) Controller() *Controller { return f.ctrl }

// ID returns host.ModuleRules.
func (f *RulesFeature) ID() host.ModuleID { return host.ModuleRules }

// Meta returns navigation rail metadata for Rules & Skills.
func (f *RulesFeature) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleRules,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_rules",
		DescKey:      "t_nav_module_rules_desc",
		Icon:         uikit.IconRules,
		ShortcutKey:  ui.Key4,
		ShortcutHint: "Ctrl+4",
		Badge: func() string {
			if f.ctrl == nil {
				return ""
			}
			if n := len(f.ctrl.ruleFiles) + len(f.ctrl.skills); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			return ""
		},
	}
}

// Init binds or shares Controller on HostContext.
func (f *RulesFeature) Init(h host.HostContext) error {
	f.ctrl = resolveSharedController(h, f.ctrl)
	return f.ctrl.init(h)
}

// Render draws the Rules Editor, Skills Library, Project Assets, and Hooks/Security tabs.
func (f *RulesFeature) Render(p uikit.Palette) {
	f.ctrl.renderRulesModule(p)
}

// RegisterOverlays registers the New Skill modal and Rule Draft Quit Guard modal.
func (f *RulesFeature) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "rules_new_skill_modal",
		Kind:  uistore.OverlayModal,
		Order: 34,
		IsOpen: func() bool {
			return f.ctrl != nil && f.ctrl.secUI != nil && f.ctrl.secUI.NewSkillOpen
		},
		OnEscape: func() bool {
			if f.ctrl == nil || f.ctrl.secUI == nil || !f.ctrl.secUI.NewSkillOpen {
				return false
			}
			f.ctrl.secUI.NewSkillOpen = false
			f.ctrl.modalRev.Bump()
			return true
		},
		Render: func(p uikit.Palette) {
			f.ctrl.renderNewSkillModal(p)
		},
	})
	stack.Register(host.OverlaySpec{
		ID:    "rules_draft_quit_modal",
		Kind:  uistore.OverlayModal,
		Order: 49,
		IsOpen: func() bool {
			return f.ctrl != nil && f.ctrl.rulesQuitOpen
		},
		OnEscape: func() bool {
			if f.ctrl == nil || !f.ctrl.rulesQuitOpen {
				return false
			}
			if f.ctrl.rulesQuitBusy {
				uikit.TriggerDialogMaskShake("rules_draft_quit_modal")
				return true
			}
			f.ctrl.returnToRuleDrafts()
			return true
		},
		Render: func(p uikit.Palette) {
			f.ctrl.renderRuleDraftQuitModal(p)
		},
	})
}

// OnEnter refreshes lazy tab caches when navigating into ModuleRules.
func (f *RulesFeature) OnEnter() {
	if f.ctrl == nil {
		return
	}
	switch f.ctrl.rulesTab {
	case 2:
		f.ctrl.ensureProjectAssetsLoaded(false)
	case 3:
		f.ctrl.ensureSecurityConfigLoaded(false)
	}
}

// OnLeave remembers the current editor draft when leaving ModuleRules.
func (f *RulesFeature) OnLeave() {
	if f.ctrl != nil {
		f.ctrl.rememberCurrentRuleDraft()
	}
}

// BeforeQuit returns a QuitBlocker if any unsaved rule drafts remain.
func (f *RulesFeature) BeforeQuit(sessionEnding bool) *host.QuitBlocker {
	if f.ctrl == nil {
		return nil
	}
	return f.ctrl.beforeQuitRules(sessionEnding)
}

// Shutdown cleans up subscriptions on the shared controller.
func (f *RulesFeature) Shutdown(ctx context.Context) error {
	if f.ctrl != nil {
		return f.ctrl.shutdownContext(ctx)
	}
	return nil
}

// HasUnsavedDrafts reports whether any edited rule file has unsaved modifications.
func (f *RulesFeature) HasUnsavedDrafts() bool {
	return f.ctrl != nil && f.ctrl.HasUnsavedDrafts()
}

// OnNavigate handles structured or string payloads targeting Rules / Skills / Assets / Security.
func (f *RulesFeature) OnNavigate(payload any) {
	if f.ctrl == nil || payload == nil {
		return
	}
	switch v := payload.(type) {
	case RulesRoutePayload:
		if v.Tab >= 0 && v.Tab <= 3 {
			f.ctrl.rulesTab = v.Tab
		}
		if strings.TrimSpace(v.EnvFilter) != "" {
			f.ctrl.setRulesEnvFilter(v.EnvFilter)
		}
		if id := strings.TrimSpace(v.RuleID); id != "" {
			for _, rf := range f.ctrl.ruleFiles {
				if rf.ID == id {
					f.ctrl.selectRuleFile(rf)
					break
				}
			}
		}
		if id := strings.TrimSpace(v.SkillID); id != "" {
			f.ctrl.selectedSkillID = id
		}
	case *RulesRoutePayload:
		if v != nil {
			f.OnNavigate(*v)
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "rules":
			f.ctrl.rulesTab = 0
		case "skills":
			f.ctrl.rulesTab = 1
		case "projects", "assets":
			f.ctrl.rulesTab = 2
			f.ctrl.ensureProjectAssetsLoaded(false)
		case "security", "hooks":
			f.ctrl.rulesTab = 3
			f.ctrl.ensureSecurityConfigLoaded(false)
		}
	}
	f.ctrl.rulesRev.Bump()
	f.ctrl.skillsRev.Bump()
	f.ctrl.assetsRev.Bump()
	f.ctrl.secRev.Bump()
}

// Commands exposes Rules & Skills actions to the command palette.
func (f *RulesFeature) Commands() []host.CommandAction {
	cat := i18n.T("t_nav_module_rules")
	return []host.CommandAction{
		{
			ID:       "rules.open",
			Category: cat,
			Title:    i18n.T("t_nav_module_rules"),
			Subtitle: i18n.T("t_nav_module_rules_desc"),
			Keywords: "rules claude.md agents.md gemini.md skills sync",
			Icon:     uikit.IconRules,
			Priority: 72,
			Execute: func() {
				if f.ctrl != nil && f.ctrl.host != nil {
					f.ctrl.rulesTab = 0
					f.ctrl.host.Navigate(host.ModuleRules, nil)
					f.ctrl.rulesRev.Bump()
				}
			},
		},
		{
			ID:       "rules.open_skills",
			Category: cat,
			Title:    i18n.T("t_rules_skill_btn_new"),
			Subtitle: i18n.T("t_rules_skill_new_modal_title"),
			Keywords: "skill create new ssot distribute symlink",
			Icon:     uikit.IconPlus,
			Priority: 60,
			Execute: func() {
				if f.ctrl != nil {
					f.ctrl.rulesTab = 1
					if f.ctrl.host != nil {
						f.ctrl.host.Navigate(host.ModuleRules, nil)
					}
					f.ctrl.openNewSkillModal()
					f.ctrl.rulesRev.Bump()
					f.ctrl.modalRev.Bump()
				}
			},
		},
		{
			ID:       "rules.open_security",
			Category: cat,
			Title:    i18n.T("t_rules_tab_security"),
			Subtitle: i18n.T("t_sec_header_subtitle"),
			Keywords: "security hooks permissions sandbox claude codex",
			Icon:     uikit.IconShield,
			Priority: 58,
			Execute: func() {
				if f.ctrl != nil {
					f.ctrl.rulesTab = 3
					f.ctrl.ensureSecurityConfigLoaded(false)
					if f.ctrl.host != nil {
						f.ctrl.host.Navigate(host.ModuleRules, nil)
					}
					f.ctrl.rulesRev.Bump()
					f.ctrl.secRev.Bump()
				}
			},
		},
	}
}

// LoadDemoData populates shared demo data.
func (f *RulesFeature) LoadDemoData() {
	if f.ctrl != nil {
		f.ctrl.loadDemoData()
	}
}

// RefreshDemoLocalizedData refreshes localized strings in shared demo data.
func (f *RulesFeature) RefreshDemoLocalizedData() {
	if f.ctrl != nil {
		f.ctrl.refreshDemoLocalizedData()
	}
}

// NewFeaturePair constructs both MCPFeature and RulesFeature sharing one Controller.
func NewFeaturePair() (*MCPFeature, *RulesFeature) {
	ctrl := NewController()
	return NewMCPFeature(ctrl), NewRulesFeature(ctrl)
}

// --- Shared HostContext narrow helpers ---

func (ctrl *Controller) isDemo() bool {
	return ctrl.host != nil && ctrl.host.IsDemo()
}

func (ctrl *Controller) dataDir() string {
	if ctrl.host == nil {
		return ""
	}
	return ctrl.host.DataDir()
}

func (ctrl *Controller) snapDir() string {
	if ctrl.host == nil {
		return ""
	}
	return ctrl.host.SnapDir()
}

func (ctrl *Controller) cfg() appcfg.Config {
	if ctrl.host == nil {
		return appcfg.DefaultConfig()
	}
	return ctrl.host.Config()
}

func (ctrl *Controller) environments() []envscan.Environment {
	if ctrl.host == nil {
		return nil
	}
	return ctrl.host.Environments()
}

func (ctrl *Controller) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if ctrl.host != nil {
		ctrl.host.UpdateUI(func() {
			fn()
			ctrl.bumpAllScoped()
		})
		return
	}
	fn()
	ctrl.bumpAllScoped()
}

func (ctrl *Controller) toast(title, desc, kind string) {
	if ctrl.host == nil {
		return
	}
	ctrl.host.Toast(host.ToastSpec{
		Title:       title,
		Description: desc,
		Kind:        kind,
	})
}

func (ctrl *Controller) confirm(spec host.ConfirmSpec) {
	if ctrl.host == nil {
		return
	}
	ctrl.host.Confirm(spec)
}

func (ctrl *Controller) recordChange(rec appcfg.ChangeRecord) {
	if ctrl.host == nil {
		return
	}
	ctrl.host.RecordChange(rec)
}

func (ctrl *Controller) saveMCPServersToConfig() {
	if ctrl.host == nil {
		return
	}
	cloned := make([]appcfg.MCPServerConfig, len(ctrl.mcpServers))
	for i, srv := range ctrl.mcpServers {
		cloned[i] = deepCloneMCPServer(srv)
	}
	ctrl.host.UpdateConfig(func(c *appcfg.Config) {
		c.MCPServers = cloned
	})
	ctrl.host.SaveConfigAsync()
}

func (ctrl *Controller) handlePossibleFileLockError(err error, fallbackPath, op string, retryFn func() error) {
	if err == nil {
		return
	}
	if lockErr, ok := filelock.AsFileLockError(err); ok && ctrl.host != nil {
		ctrl.host.OpenFileLock(host.FileLockSpec{
			Path:        firstNonEmpty(lockErr.Path, fallbackPath),
			Operation:   firstNonEmpty(lockErr.Operation, op),
			RetryLabel:  i18n.T("t_common_filelock_kill_and_retry"),
			RetryAction: retryFn,
		})
		return
	}
	ctrl.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": op}), i18n.FormatError(err), "error")
}

func (ctrl *Controller) isCJK() bool {
	if ctrl.host != nil {
		return ctrl.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (ctrl *Controller) coreModalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if !ctrl.isCJK() {
		w += nonCJKDelta
	}
	winW := c.Size().Peek().Width
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

func (ctrl *Controller) copyToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if ctrl.host != nil {
		ctrl.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if ctrl.cfg().PrivacyMask {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	ctrl.toast(title, preview, "success")
}

func (ctrl *Controller) resolveEnvOSFamily(envID, envLabel string) string {
	id := strings.ToLower(strings.TrimSpace(envID))
	switch id {
	case "wsl", "ssh":
		return "linux"
	}
	for _, env := range ctrl.environments() {
		if strings.EqualFold(env.ID, id) {
			if env.OSFamily != "" {
				return env.OSFamily
			}
			fam, _ := envscan.ResolveOSInfo(env.Kind, env.Distro, env.ID, env.Label, envscan.OSReleaseInfo{})
			return fam
		}
	}
	if id == "windows" {
		for _, env := range ctrl.environments() {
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

func (ctrl *Controller) agentRuntime() (registry.AgentRuntimePort, bool) {
	return host.UseService[registry.AgentRuntimePort](ctrl.host)
}

func (ctrl *Controller) privacyMask() bool {
	return ctrl.cfg().PrivacyMask
}

func (ctrl *Controller) togglePrivacyMask() {
	host.TogglePrivacyMask(ctrl.host)
}

func (ctrl *Controller) maskEndpoint(raw string) string {
	if ctrl.privacyMask() {
		return privacy.MaskEndpoint(raw)
	}
	return raw
}

func (ctrl *Controller) maskPath(raw string) string {
	if ctrl.privacyMask() {
		return privacy.MaskPath(raw)
	}
	return raw
}

func (ctrl *Controller) maskEnvLabel(raw string) string {
	if ctrl.privacyMask() {
		return privacy.MaskEnvLabel(raw)
	}
	return raw
}

func (ctrl *Controller) maskFreeText(raw string) string {
	if ctrl.privacyMask() {
		return privacy.MaskFreeText(raw)
	}
	return raw
}

func (ctrl *Controller) maskConfigText(raw string) string {
	if ctrl.privacyMask() {
		return privacy.RedactConfigText(raw)
	}
	return raw
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
