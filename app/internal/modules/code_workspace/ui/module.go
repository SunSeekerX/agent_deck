package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// RoutePayload describes structured navigation arguments when jumping into the code workspace module.
type RoutePayload struct {
	Path      string
	Line      int
	Col       int
	Layout    codews.LayoutMode
	GitReview string
	Worktrees string
}

// Module implements the standalone vertical UI feature for Code Workspace + Git Workspace.
type Module struct {
	host            host.HostContext
	focusContext    *ui.Context
	radarRunner     uistore.LatestRunner
	lastRadarPollAt time.Time

	codeWS   codeWorkspaceUIState
	cwsPower *codeWorkspacePowerState
	gitUI    *gitWorkspaceUIState
	term     embeddedTermState

	// Async jump state for terminal error links / external JumpToLocation calls.
	pendingJumpPath string
	pendingJumpLine int
	pendingJumpCol  int
	pendingJumpGen  uint64

	// Local quit/runtime guards.
	quitting        bool
	quitSaveBusy    bool
	quitApproved    bool
	cachedThemeDark bool

	// Debounced workspace save state and lock-free TickNeedChecker flags (kept on *Module to avoid value copies).
	wsSaveMu            sync.Mutex
	historyStoreMu      sync.Mutex
	historyAllowed      atomic.Bool
	historySeedEnabled  atomic.Bool
	historyReloadEnv    atomic.Bool
	wsSaveDebounceTimer *time.Timer
	wsSaveDebounceGen   uint64
	wsSaveDueNano       atomic.Int64
	canvasSaveDueNano   atomic.Int64
	editorStop          chan struct{}
	editorWrites        atomic.Int32
	editorDisk          chan struct{}
	quittingAtomic      atomic.Bool
	demoModeAtomic      atomic.Bool
	hasOpenTabsAtomic   atomic.Bool
	idleFallbackAtomic  atomic.Bool
	hasRadarTermAtomic  atomic.Bool
	lastRadarPollNano   atomic.Int64

	// Coalesced batching for concurrent async DirMeta probes (avoids 50+ separate UIRev storms on cold start).
	dirMetaBatchMu        sync.Mutex
	dirMetaPending        []dirMetaBatchItem
	dirMetaFlushScheduled bool
	treeWatches           map[string]*sidebarWatch

	// SaveCoordinator participants backed by uistore.SerialSaveQueue.
	stateSavePart *host.SerialSaveParticipant[codeWorkspaceSaveSnap]

	// Optional hook used by tests to capture/step UI-thread async callbacks deterministically.
	uiUpdateHook func(func())

	// Scoped fine-grained reactive revisions (zero global UIRev crosstalk).
	sidebarRev uikit.Rev
	editorRev  uikit.Rev
	dockRev    uikit.Rev
	canvasRev  uikit.Rev
	gitRev     uikit.Rev
	modalRev   uikit.Rev
	termRev    uikit.Rev
	orchRev    uikit.Rev

	unsubLocale func()
	unsubConfig func()
	unsubOrch   func()
}

var (
	_ host.Feature               = (*Module)(nil)
	_ host.OverlayProvider       = (*Module)(nil)
	_ host.LifecycleHook         = (*Module)(nil)
	_ host.BackgroundTicker      = (*Module)(nil)
	_ host.TickNeedChecker       = (*Module)(nil)
	_ host.ExternalNavProvider   = (*Module)(nil)
	_ host.CommandProvider       = (*Module)(nil)
	_ host.ShortcutProvider      = (*Module)(nil)
	_ host.DemoLoader            = (*Module)(nil)
	_ host.RouteReceiver         = (*Module)(nil)
	_ host.AwakeActivityProvider = (*Module)(nil)
	_ host.CodeWorkspacePort     = (*Module)(nil)
	_ host.ActiveTerminalTarget  = (*Module)(nil)
)

// New creates a standalone Code Workspace vertical feature module.
func New() *Module {
	m := &Module{editorStop: make(chan struct{}), editorDisk: make(chan struct{}, 1)}
	m.initCodeWorkspaceState()
	m.initEmbeddedTerminalState()
	return m
}

// ID returns the canonical module identifier.
func (m *Module) ID() host.ModuleID {
	return host.ModuleCodeWorkspace
}

// Meta returns module metadata (Hidden: true as Code Workspace is hosted via sidebar workspace mode).
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:       host.ModuleCodeWorkspace,
		Group:    host.GroupTools,
		LabelKey: "t_codews_mode_workbench",
		DescKey:  "t_codews_sidebar_subtitle",
		Icon:     uikit.IconCode,
		Hidden:   true,
	}
}

// Init binds the host context, registers CodeWorkspacePort and save queues, and loads workspace state.
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	m.quitting = false
	if m.quittingAtomic.Swap(false) || m.editorStop == nil {
		m.editorStop = make(chan struct{})
	}
	if m.editorDisk == nil {
		m.editorDisk = make(chan struct{}, 1)
	}
	m.quitSaveBusy = false
	m.quitApproved = false

	m.initEmbeddedTerminalState()
	m.refreshHistoryPolicy()
	m.loadCodeWorkspaceData()
	m.syncInitialGlobalEditorPrefs()
	m.registerSaveQueues(h)

	if h != nil {
		host.ProvideService[host.CodeWorkspacePort](h, m)
		if bus := h.Events(); bus != nil {
			m.unsubLocale = uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
				if m.isDemo() {
					m.RefreshDemoLocalizedData()
				}
			})
			m.unsubConfig = uistore.Subscribe(bus, func(ev host.ConfigChangedEvent) {
				m.refreshHistoryPolicy()
				if ev.Reason == "privacy_mask" {
					m.bumpWorkspaceAll()
					return
				}
				if ev.Reason == "editor_prefs" || ev.Reason == "backup_restore" || ev.Reason == "" {
					m.syncEditorPrefsFromGlobalConfig()
				}
				m.syncTerminalAppearanceOnConfigChange(ev.Reason)
				m.syncTickNeedFlags()
			})
			m.unsubOrch = uistore.Subscribe(bus, func(_ host.ReviewLoopChangedEvent) {
				m.updateUI(func() {
					m.orchRev.Bump()
				})
			})
		}
	}
	m.syncTickNeedFlags()
	return nil
}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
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

// Render renders the main Code Workspace editing/terminal/canvas stage.
func (m *Module) Render(p uikit.Palette) {
	c := ui.Current()
	m.focusContext = c
	m.cachedThemeDark = p.Dark
	m.syncGitPalette(p)
	m.flushPendingStartupOpenFiles()
	frameOwned := m.beginCodeWorkspaceFrame()
	defer m.endCodeWorkspaceFrame(frameOwned)
	m.tryApplyPendingWorkspaceJump()
	m.renderCodeWorkspaceMainArea(p)
	m.syncTickNeedFlags()
}

// RegisterOverlays registers all Code Workspace and Git Workspace modals onto the host OverlayStack.
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:     "codews.quick_open",
		Kind:   uistore.OverlayModal,
		Order:  36,
		IsOpen: func() bool { return m.codeWS.QuickOpen.Open },
		OnEscape: func() bool {
			if !m.codeWS.QuickOpen.Open {
				return false
			}
			m.codeWS.QuickOpen.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderQuickOpenModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "codews.import",
		Kind:   uistore.OverlayModal,
		Order:  37,
		IsOpen: func() bool { return m.codeWS.ImportModal.Open },
		OnEscape: func() bool {
			if !m.codeWS.ImportModal.Open {
				return false
			}
			if m.codeWS.ImportModal.Committing {
				uikit.TriggerDialogMaskShake("cws-imp")
				return true
			}
			m.codeWS.ImportModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderWorkspaceImportModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "codews.create",
		Kind:   uistore.OverlayModal,
		Order:  38,
		IsOpen: func() bool { return m.codeWS.CreateModal.Open },
		OnEscape: func() bool {
			if !m.codeWS.CreateModal.Open {
				return false
			}
			if m.codeWS.CreateModal.Busy {
				uikit.TriggerDialogMaskShake("cws-new")
				return true
			}
			m.codeWS.CreateModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderWorkspaceCreateModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "codews.rename_folder",
		Kind:   uistore.OverlayModal,
		Order:  39,
		IsOpen: func() bool { return m.codeWS.RenameModal.Open },
		OnEscape: func() bool {
			if !m.codeWS.RenameModal.Open {
				return false
			}
			m.codeWS.RenameModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderWorkspaceRenameFolderModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "codews.delete_folder",
		Kind:   uistore.OverlayModal,
		Order:  45,
		IsOpen: func() bool { return m.codeWS.DeleteFolderModal.Open },
		OnEscape: func() bool {
			if !m.codeWS.DeleteFolderModal.Open {
				return false
			}
			if m.codeWS.DeleteFolderModal.Deleting || m.codeWS.DeleteFolderModal.Releasing {
				uikit.TriggerDialogMaskShake("cws-delproj")
				return true
			}
			m.codeWS.DeleteFolderModal.dismiss()
			m.bumpOverlayVisibility(&m.modalRev)
			return true
		},
		Render: m.renderWorkspaceDeleteFolderModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.search",
		Kind:  uistore.OverlayModal,
		Order: 40,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.SearchModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.SearchModal.Open {
				return false
			}
			if m.cwsPower.SearchModal.Replacing {
				uikit.TriggerDialogMaskShake("cws-search")
				return true
			}
			m.closeWorkspaceSearchModal()
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderWorkspaceSearchModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.external_diff",
		Kind:  uistore.OverlayModal,
		Order: 41,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.ExtDiffModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.ExtDiffModal.Open {
				return false
			}
			m.cwsPower.ExtDiffModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderExternalDiffModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.tree_entry",
		Kind:  uistore.OverlayModal,
		Order: 42,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.TreeModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.TreeModal.Open {
				return false
			}
			if m.cwsPower.TreeModal.Busy {
				uikit.TriggerDialogMaskShake("cws-tree-crud")
				return true
			}
			m.cwsPower.TreeModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderTreeEntryInputModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.scene_presets",
		Kind:  uistore.OverlayModal,
		Order: 43,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.SceneModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.SceneModal.Open {
				return false
			}
			m.cwsPower.SceneModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderScenePresetsModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.outline",
		Kind:  uistore.OverlayModal,
		Order: 43,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.OutlineModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.OutlineModal.Open {
				return false
			}
			m.closeOutlineModal(true)
			return true
		},
		Render: m.renderOutlineModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.compare_diff",
		Kind:  uistore.OverlayModal,
		Order: 44,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.CompareModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.CompareModal.Open {
				return false
			}
			m.cwsPower.CompareModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderCompareDiffModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.problems",
		Kind:  uistore.OverlayModal,
		Order: 44,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.ProblemsModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.ProblemsModal.Open {
				return false
			}
			m.cwsPower.ProblemsModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderProblemsModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.def_picker",
		Kind:  uistore.OverlayModal,
		Order: 45,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.DefPickerModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.DefPickerModal.Open {
				return false
			}
			m.cwsPower.DefPickerModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderDefinitionPickerModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.git_review",
		Kind:  uistore.OverlayModal,
		Order: 44,
		IsOpen: func() bool {
			return m.gitUI != nil && m.gitUI.Review.Open
		},
		OnEscape: func() bool {
			if m.gitUI == nil || !m.gitUI.Review.Open {
				return false
			}
			if m.gitUI.Review.Committing || m.gitUI.Review.ActionBusy {
				uikit.TriggerDialogMaskShake("git-review")
				return true
			}
			m.gitUI.Review.Open = false
			m.bumpOverlayVisibility(&m.gitRev)
			return true
		},
		Render: m.renderGitReviewModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.git_worktree",
		Kind:  uistore.OverlayModal,
		Order: 45,
		IsOpen: func() bool {
			return m.gitUI != nil && m.gitUI.Worktree.Open
		},
		OnEscape: func() bool {
			if m.gitUI == nil || !m.gitUI.Worktree.Open {
				return false
			}
			if m.gitUI.Worktree.Busy {
				uikit.TriggerDialogMaskShake("git-wt")
				return true
			}
			m.gitUI.Worktree.Open = false
			m.bumpOverlayVisibility(&m.gitRev)
			return true
		},
		Render: m.renderWorktreeManagerModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.git_file_history",
		Kind:  uistore.OverlayModal,
		Order: 46,
		IsOpen: func() bool {
			return m.gitUI != nil && m.gitUI.FileHistory.Open
		},
		OnEscape: func() bool {
			if m.gitUI == nil || !m.gitUI.FileHistory.Open {
				return false
			}
			m.gitUI.FileHistory.Open = false
			m.bumpOverlayVisibility(&m.gitRev)
			return true
		},
		Render: m.renderFileGitHistoryModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.command_history_modal",
		Kind:  uistore.OverlayModal,
		Order: 45,
		IsOpen: func() bool {
			return m.term.CommandHistoryModal.Open
		},
		OnEscape: func() bool {
			if !m.term.CommandHistoryModal.Open {
				return false
			}
			m.CloseEmbeddedCommandHistoryModal()
			return true
		},
		Render: m.renderEmbeddedCommandHistoryModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "codews.term_paste_confirm",
		Kind:   uistore.OverlayModal,
		Order:  46,
		IsOpen: func() bool { return m.term.PasteConfirm.Open },
		OnEscape: func() bool {
			if !m.term.PasteConfirm.Open {
				return false
			}
			m.closePasteConfirmModal()
			return true
		},
		Render: m.renderTerminalPasteConfirmModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.local_history",
		Kind:  uistore.OverlayModal,
		Order: 45,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.LocalHistoryModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.LocalHistoryModal.Open {
				return false
			}
			m.cwsPower.LocalHistoryModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderLocalHistoryModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.mount_ssh",
		Kind:  uistore.OverlayModal,
		Order: 45,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.MountSSHModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.MountSSHModal.Open {
				return false
			}
			if m.cwsPower.MountSSHModal.Busy {
				uikit.TriggerDialogMaskShake("cws-mssh")
				return true
			}
			m.cwsPower.MountSSHModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderMountRemoteSSHModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.lsp_extensions",
		Kind:  uistore.OverlayModal,
		Order: 46,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.LSPExtModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.LSPExtModal.Open {
				return false
			}
			m.cwsPower.LSPExtModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderLSPExtensionsModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.lsp_rename",
		Kind:  uistore.OverlayModal,
		Order: 47,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.LSPRenameModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.LSPRenameModal.Open {
				return false
			}
			if m.cwsPower.LSPRenameModal.Busy {
				uikit.TriggerDialogMaskShake("cws-lspr")
				return true
			}
			m.cwsPower.LSPRenameModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderLSPRenameModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "codews.lsp_actions",
		Kind:  uistore.OverlayModal,
		Order: 47,
		IsOpen: func() bool {
			return m.cwsPower != nil && m.cwsPower.LSPActionsModal.Open
		},
		OnEscape: func() bool {
			if m.cwsPower == nil || !m.cwsPower.LSPActionsModal.Open {
				return false
			}
			m.cwsPower.LSPActionsModal.Open = false
			m.bumpOverlayVisibility()
			return true
		},
		Render: m.renderLSPCodeActionsModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "codews.term_link_confirm",
		Kind:   uistore.OverlayModal,
		Order:  47,
		IsOpen: func() bool { return m.term.LinkConfirm.Open },
		OnEscape: func() bool {
			if !m.term.LinkConfirm.Open {
				return false
			}
			m.closeLinkConfirmModal()
			return true
		},
		Render: m.renderTerminalLinkConfirmModal,
	})
}

// --- host.LifecycleHook ---

func (m *Module) OnEnter() {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	m.flushPendingStartupOpenFiles()
	if !m.isDemo() {
		if m.shouldRunWorkspaceIOAsync() {
			m.refreshManagedWorkspacesAsync()
		} else {
			m.refreshManagedWorkspaces()
		}
	}
	m.syncTickNeedFlags()
}

func (m *Module) OnLeave() {}

func (m *Module) RunningTerminalCount() int {
	live := make(map[*embeddedTermPane]struct{})
	count := func(s *embeddedTermSession) {
		if s == nil {
			return
		}
		for _, p := range s.Panes {
			if p != nil && p.Running && !p.Exited {
				live[p] = struct{}{}
			}
		}
	}
	for _, s := range m.term.Sessions {
		count(s)
	}
	for _, w := range m.term.TearOutWindows {
		if w != nil {
			count(w.Session)
		}
	}
	return len(live)
}

// BeforeQuit flushes source drafts, code_workspace.json, and active .deck_ws.json before exiting.
// Returns a QuitBlocker if an operation is in progress or persistence fails (e.g. read-only mode with unsaved drafts).
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	if m.isDemo() {
		return nil
	}
	hasDrafts := m.HasUnsavedDrafts()
	if m.editorWrites.Load() != 0 {
		return &host.QuitBlocker{ModuleID: host.ModuleCodeWorkspace, Reason: i18n.FormatError(workspaceOperationBusyError()), HasUnsaved: hasDrafts, WaitOnly: true}
	}
	if m.codeWS.Operation != nil {
		return &host.QuitBlocker{
			ModuleID:   host.ModuleCodeWorkspace,
			Reason:     i18n.FormatError(workspaceOperationBusyError()),
			HasUnsaved: hasDrafts,
			RetrySave:  m.retryLatestCodeWorkspaceSave,
			Discard:    m.discardPendingCodeWorkspaceSave,
			Export:     m.exportWorkspaceSnapshotViaDialog,
		}
	}
	if err := m.flushCodeWorkspaceSync(); err != nil {
		return &host.QuitBlocker{
			ModuleID:   host.ModuleCodeWorkspace,
			Reason:     err.Error(),
			HasUnsaved: hasDrafts,
			RetrySave:  m.retryLatestCodeWorkspaceSave,
			Discard:    m.discardPendingCodeWorkspaceSave,
			Export:     m.exportWorkspaceSnapshotViaDialog,
		}
	}
	return nil
}

// Shutdown cancels background runners, unsubscribes events, and terminates all embedded workspace PTYs.
func (m *Module) Shutdown(_ context.Context) error {
	pendingDirty := m.wsSaveDueNano.Load() > 0 || m.codeWS.CanvasDirty
	m.quitting = true
	if !m.quittingAtomic.Swap(true) && m.editorStop != nil {
		close(m.editorStop)
	}
	m.codeWS.DeleteFolderModal.dismiss()
	m.stopSidebarWatches()
	m.cancelDebouncedCodeWorkspaceSave()
	m.cancelWorkspaceSearchDebounce()
	m.cancelCodeTabFindDebounce()
	m.cancelAllDiagTimers()
	for _, t := range m.codeWS.Tabs {
		if t != nil {
			t.releasePreviewResources()
		}
	}
	m.radarRunner.Cancel()
	m.focusContext = nil
	if pendingDirty && !m.isDemo() && m.writable() {
		m.saveCodeWorkspaceNow()
	}
	for _, s := range m.term.Sessions {
		if s != nil {
			for _, p := range s.Panes {
				p.cleanupActiveSeedFile()
			}
		}
	}
	for _, w := range m.term.TearOutWindows {
		if w != nil && w.Session != nil {
			for _, p := range w.Session.Panes {
				p.cleanupActiveSeedFile()
			}
		}
	}
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		termkit.PruneHistorySeedFiles(filepath.Join(d, "tmp", "shell_init"))
	}
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
	if m.unsubOrch != nil {
		m.unsubOrch()
		m.unsubOrch = nil
	}
	if m.cwsPower != nil && m.cwsPower.SearchModal.cancel != nil {
		m.cwsPower.SearchModal.cancel()
		m.cwsPower.SearchModal.cancel = nil
	}
	if m.gitUI != nil {
		m.gitUI.StatusRunner.CancelAll()
		m.gitUI.ReviewRunner.Cancel()
		m.gitUI.DiffRunner.Cancel()
		m.gitUI.AIMsgRunner.Cancel()
		m.gitUI.WorktreeRunner.Cancel()
	}
	m.closePasteConfirmModal()
	m.closeLinkConfirmModal()
	m.closeAllEditorTearOutWindows()
	m.closeAllWorkspaceTearOutWindows()
	m.closeAllEmbeddedTerminals()
	m.shutdownLSPManager()
	m.codeWS.activeSaveWG.Wait()
	m.closeSFTPManager()
	m.closeLocalHistoryWorker(0)
	if m.stateSavePart != nil {
		_ = m.stateSavePart.Flush()
		m.stateSavePart.Discard()
	} else if m.codeWS.wsSaveQueue != nil {
		_ = m.codeWS.wsSaveQueue.Flush()
		m.codeWS.wsSaveQueue.DiscardPending()
	}
	if m.codeWS.WSFileQueue != nil {
		_ = m.codeWS.WSFileQueue.FlushAll(m.codeWS.Data.ActiveWorkspaceFile)
		m.codeWS.WSFileQueue.DiscardPending()
	}
	return nil
}

// --- host.BackgroundTicker & host.TickNeedChecker ---

func (m *Module) syncTickNeedFlags() {
	m.quittingAtomic.Store(m.quitting)
	m.demoModeAtomic.Store(m.isDemo())
	m.hasOpenTabsAtomic.Store(len(m.codeWS.Tabs) > 0)
	m.idleFallbackAtomic.Store(m.cfg().Terminal.IdleAttentionFallback)
	hasRadar := false
	for _, sess := range m.term.Sessions {
		if sess == nil || sess.IsService {
			continue
		}
		pane := sess.activePane()
		if pane != nil && pane.Running && !pane.Exited && pane.OutputPreview != nil {
			hasRadar = true
			break
		}
	}
	m.hasRadarTermAtomic.Store(hasRadar)
	if m.codeWS.CanvasDirty && !m.codeWS.CanvasSaveDue.IsZero() {
		m.canvasSaveDueNano.Store(m.codeWS.CanvasSaveDue.UnixNano())
	} else {
		m.canvasSaveDueNano.Store(0)
	}
}

// NeedsUITick reports whether OnTick needs a UI-thread wakeup at (now, tick),
// avoiding idle 1Hz GPU wakeups when no timers, open tabs, or active radar sessions exist.
func (m *Module) NeedsUITick(now time.Time, tick uint64) bool {
	if m.quittingAtomic.Load() {
		return false
	}
	nowNano := now.UnixNano()
	if due := m.wsSaveDueNano.Load(); due > 0 && nowNano >= due {
		return true
	}
	if due := m.canvasSaveDueNano.Load(); due > 0 && nowNano >= due {
		return true
	}
	if m.demoModeAtomic.Load() {
		return false
	}
	if tick%3 == 0 && m.hasOpenTabsAtomic.Load() {
		return true
	}
	if m.idleFallbackAtomic.Load() && m.hasRadarTermAtomic.Load() && !m.radarRunner.Running() {
		last := m.lastRadarPollNano.Load()
		if last == 0 || nowNano-last >= int64(embeddedRadarInterval) {
			return true
		}
	}
	return false
}

func (m *Module) OnTick(now time.Time, tickCount int) {
	if m.quitting {
		return
	}
	m.pollEmbeddedTerminalRadar(now)
	m.lastRadarPollNano.Store(m.lastRadarPollAt.UnixNano())
	m.flushDebouncedCanvasSave()
	m.flushDebouncedCodeWorkspaceSave(now)
	if tickCount%3 == 0 {
		m.pollCodeWorkspaceOpenTabsDiskChanges()
	}
	m.syncTickNeedFlags()
}

// --- host.ExternalNavProvider ---

// HasUnsavedDrafts returns true if any open code editor tab has unsaved modifications.
func (m *Module) HasUnsavedDrafts() bool {
	for _, tab := range m.codeWS.Tabs {
		if tab != nil && tab.modified() {
			return true
		}
	}
	return false
}

// --- host.DemoLoader ---

func (m *Module) LoadDemoData() {
	m.initCodeWorkspaceState()
	m.initEmbeddedTerminalState()
	m.seedDemoCodeWorkspace()
	m.seedDemoEmbeddedTerminals()
	m.syncWorkspaceFoldersToTerminalProjects()
	m.syncTickNeedFlags()
}

func (m *Module) RefreshDemoLocalizedData() {
	if !m.isDemo() {
		return
	}
	m.refreshTerminalProfiles()
	for i := range m.codeWS.Data.Canvas.Windows {
		if m.codeWS.Data.Canvas.Windows[i].ID == "cv-note-demo-1" {
			m.codeWS.Data.Canvas.Windows[i].Title = i18n.T("t_codews_canvas_note_title")
			m.codeWS.Data.Canvas.Windows[i].NoteText = i18n.T("t_codews_canvas_demo_note")
		}
	}
}

// --- host.AwakeActivityProvider ---

// AwakeActivityReason reports whether any embedded workspace terminal pane is actively running.
func (m *Module) AwakeActivityReason() (bool, string) {
	for _, sess := range m.term.Sessions {
		if sess != nil && sess.hasRunningPane() {
			return true, "terminal"
		}
	}
	for _, entry := range m.term.TearOutWindows {
		if entry != nil && entry.Session != nil && entry.Session.hasRunningPane() {
			return true, "terminal"
		}
	}
	return false, ""
}

// --- host.RouteReceiver ---

func (m *Module) OnNavigate(payload any) {
	switch v := payload.(type) {
	case host.WorkspaceRoutePayload:
		m.handleWorkspaceRoutePayload(v)
	case *host.WorkspaceRoutePayload:
		if v != nil {
			m.handleWorkspaceRoutePayload(*v)
		}
	case map[string]any:
		m.handleWorkspaceRoutePayload(workspaceRoutePayloadFromMap(v))
	case RoutePayload:
		if v.Layout != "" {
			m.setWorkspaceLayoutMode(v.Layout)
		}
		if strings.TrimSpace(v.Path) != "" {
			m.JumpToLocation(v.Path, v.Line, v.Col)
		}
		if strings.TrimSpace(v.GitReview) != "" {
			m.OpenGitReviewModal(v.GitReview)
		}
		if strings.TrimSpace(v.Worktrees) != "" {
			m.OpenWorktreeManagerModal(v.Worktrees)
		}
	case *RoutePayload:
		if v != nil {
			m.OnNavigate(*v)
		}
	case string:
		if p := strings.TrimSpace(v); p != "" {
			m.JumpToLocation(p, 0, 0)
		}
	}
}

func (m *Module) handleWorkspaceRoutePayload(v host.WorkspaceRoutePayload) {
	if mode, ok := parseWorkspaceLayoutMode(v.Layout); ok {
		m.setWorkspaceLayoutMode(mode)
	}
	if sid := strings.TrimSpace(v.FocusSessionID); sid != "" {
		m.FocusTerminalSession(sid)
	}
	if act := strings.ToLower(strings.TrimSpace(v.GitAction)); act != "" {
		if m.host != nil {
			m.host.SetSidebarMode("workspace")
		}
		switch act {
		case "review":
			m.OpenGitReviewModal(v.Path)
		case "merge", "worktrees", "worktree":
			m.OpenWorktreeManagerModal(v.Path)
		}
	} else if p := strings.TrimSpace(v.Path); p != "" {
		m.JumpToLocation(p, v.Line, v.Col)
	}
}

func parseWorkspaceLayoutMode(raw string) (codews.LayoutMode, bool) {
	switch mode := codews.LayoutMode(strings.ToLower(strings.TrimSpace(raw))); mode {
	case codews.LayoutBento, codews.LayoutCanvas, codews.LayoutStrip, codews.LayoutStage,
		codews.LayoutMatrix, codews.LayoutDock, codews.LayoutSplitH, codews.LayoutSplitV,
		codews.LayoutCodeOnly, codews.LayoutTermOnly:
		return mode, true
	default:
		return "", false
	}
}

func workspaceRoutePayloadFromMap(mp map[string]any) host.WorkspaceRoutePayload {
	if len(mp) == 0 {
		return host.WorkspaceRoutePayload{}
	}
	strVal := func(keys ...string) string {
		for _, k := range keys {
			if raw, ok := mp[k]; ok {
				if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}
	intVal := func(keys ...string) int {
		for _, k := range keys {
			if raw, ok := mp[k]; ok {
				switch n := raw.(type) {
				case int:
					return n
				case int64:
					return int(n)
				case float64:
					return int(n)
				}
			}
		}
		return 0
	}
	return host.WorkspaceRoutePayload{
		Path:           strVal("path"),
		Line:           intVal("line"),
		Col:            intVal("col"),
		GitAction:      strVal("gitAction", "git_action"),
		Branch:         strVal("branch"),
		FocusSessionID: strVal("focusSessionID", "sessionId", "sessionID", "focus_session_id"),
		Layout:         strVal("layout"),
	}
}

// --- host.CodeWorkspacePort ---

func (m *Module) IsWorkspaceMode() bool {
	return m.isWorkspaceMode()
}

// ActiveTerminalContext 返回代码工作台当前活跃终端（或激活项目目录）的只读上下文，
// 供命令速查准确感知当前工作台 Agent、目录、Win/WSL 环境与目标 Shell 族。
func (m *Module) ActiveTerminalContext() host.ActiveTerminalContext {
	if sess := m.workspaceActiveTerminalSession(); sess != nil {
		if pane := sess.activePane(); pane != nil {
			isWSL := pane.Spec.IsWSL || isSessionWSL(sess) || pane.Env.Kind == envscan.KindWSL || sess.Env.Kind == envscan.KindWSL
			distro := firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro, sess.Env.Distro)
			env := pane.Env
			if env.ID == "" {
				env = sess.Env
			}
			if env.ID == "" {
				env = m.resolveWorkspaceEnv(isWSL, distro)
			}
			return host.ActiveTerminalContext{
				SessionID:    sess.ID,
				PaneID:       pane.ID,
				Title:        sess.displayTitle(),
				AgentID:      detectWorkspaceSessionAgentID(sess, pane),
				WorkDir:      pane.currentDir(),
				Env:          env,
				ProfileID:    pane.Profile.ID,
				ShellFamily:  detectWorkspaceShellFamily(pane.Profile.Program, isWSL),
				ShellProgram: pane.Profile.Program,
				IsWSL:        isWSL,
				Distro:       distro,
				HasActive:    true,
			}
		}
	}

	ctx := host.ActiveTerminalContext{}
	if folder := m.activeCodeFolder(); folder != nil && strings.TrimSpace(folder.Path) != "" {
		ctx.WorkDir = strings.TrimSpace(folder.Path)
		if d, _, ok := envscan.ToWSLUnixPath(ctx.WorkDir); ok {
			ctx.IsWSL = true
			ctx.Distro = d
			ctx.Env = m.resolveWorkspaceEnv(true, d)
			ctx.ShellFamily = "bash"
			return ctx
		}
	}
	if prof, isWSL, env, err := m.workspaceResolveTerminalTarget(""); err == nil {
		ctx.IsWSL = isWSL
		ctx.Distro = firstNonEmpty(prof.Distro, env.Distro)
		ctx.Env = env
		ctx.ProfileID = prof.ID
		ctx.ShellFamily = detectWorkspaceShellFamily(prof.Program, isWSL)
		ctx.ShellProgram = prof.Program
	}
	return ctx
}

// PasteToActiveTerminal 将命令文本安全粘贴到代码工作台当前活跃内嵌终端，绝不误发往后台终端指挥塔。
func (m *Module) PasteToActiveTerminal(text string) error {
	sess := m.workspaceActiveTerminalSession()
	if sess == nil {
		return fmt.Errorf("no active workspace terminal session")
	}
	pane := sess.activePane()
	if pane == nil {
		return fmt.Errorf("no active workspace terminal pane")
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return fmt.Errorf("active workspace terminal is read-only")
	}
	if pane.Term != nil {
		m.handleEmbeddedTerminalPasteText(sess.ID, pane, text)
		return nil
	}
	if m.isDemo() || m.disableDesktop() {
		pane.DemoLines = append(pane.DemoLines, "$ "+strings.TrimSpace(text))
		return nil
	}
	return fmt.Errorf("active workspace terminal is not attached")
}

// Open 在代码工作台内按给定项目目录与环境启动新终端会话并执行命令。
func (m *Module) Open(req host.TerminalLaunchRequest) error {
	if req.ExactProfile {
		sess, err := m.openEmbeddedTerminal(req)
		if err != nil {
			return err
		}
		m.finishWorkspaceTerminalLaunch(sess, isSessionWSL(sess), "")
		return nil
	}
	targetOverride := ""
	if strings.TrimSpace(req.ProfileID) != "" {
		if len(m.term.Profiles) == 0 {
			m.refreshTerminalProfiles()
		}
		for _, p := range m.term.Profiles {
			if strings.EqualFold(p.ID, req.ProfileID) {
				targetOverride = "profile:" + p.ID
				break
			}
		}
	}
	if targetOverride == "" {
		switch req.Env.Kind {
		case envscan.KindWSL:
			if d := strings.TrimSpace(req.Env.Distro); d != "" {
				targetOverride = "wsl:" + d
			} else {
				targetOverride = "wsl"
			}
		case envscan.KindWindows:
			targetOverride = "win"
		}
	}
	if _, _, _, err := m.workspaceResolveTerminalTarget(targetOverride); err != nil {
		return err
	}
	_ = m.launchWorkspaceTerminalCustom(m.activeCodeFolder(), req.WorkDir, req.AgentID, req.Command, req.Title, targetOverride, req.ForceExternal, "")
	return nil
}

func (m *Module) PrepareCommandLaunch(req host.TerminalLaunchRequest) (host.TerminalLaunchRequest, host.ActiveTerminalContext, error) {
	target := ""
	if req.ProfileID != "" {
		target = "profile:" + req.ProfileID
	} else if req.Env.Kind == envscan.KindWSL {
		target = "wsl:" + req.Env.Distro
	} else if req.Env.Kind == envscan.KindWindows {
		target = "win"
	}
	p, isWSL, env, err := m.workspaceResolveTerminalTarget(target)
	if err != nil {
		return req, host.ActiveTerminalContext{}, err
	}
	if _, ok := m.findTerminalProfile(p.ID); !ok {
		m.term.Profiles = append(m.term.Profiles, p)
	}
	if isWSL {
		if _, dir, ok := envscan.ToWSLUnixPath(req.WorkDir); ok {
			req.WorkDir = dir
		} else if dir, ok := termkit.WindowsToWSLPath(req.WorkDir); ok {
			req.WorkDir = dir
		}
	}
	req.ProfileID, req.Env, req.ExactProfile, req.StrictWorkDir = p.ID, env, true, req.WorkDir != ""
	if folder := m.activeCodeFolder(); folder != nil {
		req.ProjectID = m.resolveOrSyncProjectIDForFolder(folder)
	}
	return req, host.ActiveTerminalContext{ProfileID: p.ID, ShellFamily: termkit.ShellFamily(p.Program, isWSL), ShellProgram: p.Program, WorkDir: req.WorkDir, Env: env, IsWSL: isWSL, Distro: firstNonEmpty(p.Distro, env.Distro)}, nil
}

func (m *Module) resolveWorkspaceEnv(isWSL bool, distro string) envscan.Environment {
	envs := m.environments()
	for _, e := range envs {
		if isWSL {
			if e.Kind == envscan.KindWSL && (distro == "" || strings.EqualFold(e.Distro, distro)) {
				return e
			}
		} else if e.Kind == envscan.KindWindows {
			return e
		}
	}
	if isWSL {
		return envscan.Environment{
			ID:     "wsl:" + strings.ToLower(firstNonEmpty(distro, "default")),
			Kind:   envscan.KindWSL,
			Distro: distro,
			Label:  firstNonEmpty(distro, "WSL"),
		}
	}
	return envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", IsPrimary: true}
}

func detectWorkspaceSessionAgentID(sess *embeddedTermSession, pane *embeddedTermPane) string {
	if sess == nil {
		return ""
	}
	probes := []string{sess.AgentID, sess.CustomTitle}
	if pane != nil {
		probes = append(probes, strings.Join(pane.Spec.Command, " "), pane.Title)
		if pane.Term != nil {
			probes = append(probes, pane.Term.Title())
		}
	}
	for _, raw := range probes {
		low := strings.ToLower(strings.TrimSpace(raw))
		if low == "" || low == "shell" {
			continue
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
		}
	}
	return ""
}

func detectWorkspaceShellFamily(program string, isWSL bool) string {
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

// FocusTerminalSession activates and focuses an embedded terminal session inside Code Workspace.
// Returns false cleanly when sessionID does not belong to Code Workspace's embedded sessions.
func (m *Module) FocusTerminalSession(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	sess := m.workspaceFindSessionByID(sid)
	if sess == nil || !m.sessionBelongsToActiveWorkspace(sess) {
		return false
	}
	if m.host != nil {
		m.host.SetSidebarMode("workspace")
	}
	if m.IsTerminalOnlyLayout() {
		m.focusAndJumpToWorkspaceSession(sess)
		m.bumpTerminalLayout()
		return true
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutCodeOnly {
		m.setWorkspaceLayoutMode(codews.LayoutBento)
	}

	hostID := m.findCardHostForSession(sess.ID)
	if hostID != "" && hostID != sess.ID {
		m.selectCardTab(hostID, sess.ID)
	}

	if !m.codeWS.Data.ShowAllTerminals {
		visible := false
		for _, s := range m.workspaceFilteredTerminals() {
			if s != nil && s.ID == sess.ID {
				visible = true
				break
			}
		}
		if !visible {
			m.codeWS.Data.ShowAllTerminals = true
		}
	}

	m.codeWS.ActiveTermID = sess.ID
	if isSessionWSL(sess) {
		m.codeWS.ActiveWSLTermID = sess.ID
	} else {
		m.codeWS.ActiveWinTermID = sess.ID
	}
	m.selectTerminalSession(sess.ID)

	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutCanvas:
		m.ensureCanvasSynced()
		targetHost := hostID
		if targetHost == "" {
			targetHost = sess.ID
		}
		foundWin := false
		for i := range m.codeWS.Data.Canvas.Windows {
			w := &m.codeWS.Data.Canvas.Windows[i]
			if w.Kind == "term" && (w.SessionID == sess.ID || w.SessionID == targetHost) {
				m.raiseCanvasWindow(w.ID)
				m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 0.95)
				foundWin = true
				break
			}
		}
		if !foundWin {
			if hs := m.workspaceFindSessionByID(targetHost); hs != nil {
				m.attachTerminalToCanvas(hs, true)
			} else {
				m.attachTerminalToCanvas(sess, true)
			}
		}
	case codews.LayoutDock:
		m.ensureDockSynced()
		targetHost := hostID
		if targetHost == "" {
			targetHost = sess.ID
		}
		// 若按项目隔离开启且目标终端归属另一项目文件夹，自动切入该项目工作区保持隔离体验
		if m.codeWS.Data.Dock.BottomScopeProject {
			idx := m.ensureFolderIndex()
			if af := m.activeCodeFolder(); af == nil || !m.sessionMatchesFolderWithIndex(idx, sess, af) {
				matchedFolderID := m.ownerFolderIDForSessionWithIndex(idx, sess)
				if matchedFolderID == "" {
					for i := range m.codeWS.Data.Folders {
						f := &m.codeWS.Data.Folders[i]
						if m.sessionMatchesFolderWithIndex(idx, sess, f) {
							matchedFolderID = f.ID
							break
						}
					}
				}
				if matchedFolderID != "" {
					m.codeWS.Data.ActiveFolderID = matchedFolderID
					m.codeWS.Data.ActiveSubDir = ""
				} else {
					m.codeWS.Data.Dock.BottomScopeProject = false
				}
			}
		}
		if m.codeWS.DockPlacement[targetHost] == "bottom" {
			m.codeWS.Data.Dock.BottomCollapsed = false
			m.selectDockBottomPane("", targetHost)
		} else {
			m.codeWS.Data.Dock.BottomMaximized = false
			m.codeWS.Data.Dock.TopMode = "stack"
			m.selectDockTopSession(sess.ID)
		}
	case codews.LayoutStrip:
		m.codeWS.StripFocusKey = sess.ID
		m.codeWS.StripScrollIntoKey = sess.ID
	case codews.LayoutStage:
		m.codeWS.StageTarget = "term:" + sess.ID
		if m.codeWS.StagePeekTermID == sess.ID {
			m.codeWS.StagePeekTermID = ""
		}
	}

	m.codeWS.ActiveTermID = sess.ID
	m.term.ActiveSessionID = sess.ID
	m.markSessionSeen(sess)
	if ap := sess.activePane(); ap != nil {
		ap.requestFocus()
	}
	return true
}

// JumpToLocation opens absPath in the code workspace editor and positions the cursor at 1-based line/col,
// queuing an async pending jump when the file loads in the background.
func (m *Module) isCodeEditorCurrentlyVisible() bool {
	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutDock:
		return m.codeWS.Data.Dock.TopMode == "code" && !m.codeWS.Data.Dock.BottomMaximized
	case codews.LayoutStrip:
		return m.codeWS.StripFocusKey == "" || m.codeWS.StripFocusKey == "code"
	case codews.LayoutTermOnly:
		return false
	case codews.LayoutCanvas:
		return m.codeWS.Data.Canvas.CodePanelOpen
	case codews.LayoutStage:
		return !strings.HasPrefix(m.codeWS.StageTarget, "term:")
	case codews.LayoutMatrix:
		return m.codeWS.MatrixCodeDrawerOpen
	default:
		return true
	}
}

func (m *Module) ensureCodeEditorVisible() {
	m.SetProjectTerminalMode(false)
	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutDock:
		if m.codeWS.Data.Dock.TopMode != "code" || m.codeWS.Data.Dock.BottomMaximized {
			m.codeWS.Data.Dock.TopMode = "code"
			m.codeWS.Data.Dock.BottomMaximized = false
			m.dockRev.Bump()
		}
	case codews.LayoutStrip:
		m.codeWS.StripFocusKey = "code"
		m.codeWS.StripScrollIntoKey = "code"
		m.dockRev.Bump()
	case codews.LayoutCanvas:
		if !m.codeWS.Data.Canvas.CodePanelOpen {
			m.codeWS.Data.Canvas.CodePanelOpen = true
			m.canvasRev.Bump()
		}
	case codews.LayoutStage:
		if m.codeWS.StageTarget != "code" {
			m.codeWS.StageTarget = "code"
			m.dockRev.Bump()
		}
	case codews.LayoutMatrix:
		if !m.codeWS.MatrixCodeDrawerOpen {
			m.codeWS.MatrixCodeDrawerOpen = true
			m.dockRev.Bump()
		}
	}
}

func (m *Module) JumpToLocation(absPath string, line, col int) {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" || clean == "." {
		return
	}
	if m.host != nil {
		m.host.SetSidebarMode("workspace")
	}
	m.ensureCodeEditorVisible()
	m.pendingJumpGen++
	m.pendingJumpPath = clean
	m.pendingJumpLine = line
	m.pendingJumpCol = col
	m.openWorkspaceFileAtLine(clean, line, col)
	m.tryApplyPendingWorkspaceJump()
}

func (m *Module) OpenQuickOpen() {
	m.OpenQuickOpenModal()
}

func (m *Module) RenderSidebar(p uikit.Palette) {
	m.cachedThemeDark = p.Dark
	m.syncGitPalette(p)
	m.flushPendingStartupOpenFiles()
	frameOwned := m.beginCodeWorkspaceFrame()
	defer m.endCodeWorkspaceFrame(frameOwned)
	m.renderCodeWorkspaceSidebar(p)
}

func (m *Module) SidebarWidth() float32 {
	if m.codeWS.Data.SidebarWidth < 200 || m.codeWS.Data.SidebarWidth > 440 {
		m.codeWS.Data.SidebarWidth = 262
	}
	return m.codeWS.Data.SidebarWidth
}

func (m *Module) SetSidebarWidth(w float32) {
	if w < 200 {
		w = 200
	}
	if w > 440 {
		w = 440
	}
	if m.codeWS.Data.SidebarWidth == w {
		return
	}
	m.codeWS.Data.SidebarWidth = w
	m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
}

func (m *Module) IsTerminalOnlyLayout() bool {
	return m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
}

// SetProjectTerminalMode 仅改变当前工作区的视图，所有布局共享会话和未保存的编辑器。
func (m *Module) SetProjectTerminalMode(enabled bool) {
	if enabled == m.IsTerminalOnlyLayout() {
		return
	}
	if enabled {
		m.setWorkspaceLayoutMode(codews.LayoutTermOnly)
		return
	}
	layout := m.codeWS.Data.WorkbenchLayout
	if layout == "" || layout == codews.LayoutTermOnly {
		layout = codews.LayoutBento
	}
	m.setWorkspaceLayoutMode(layout)
}

func (m *Module) HasFocusedTerminal() bool {
	return m.hasFocusedEmbeddedTerminal()
}

// --- host.CommandProvider ---

func (m *Module) Commands() []host.CommandAction {
	catAction := i18n.T("t_palette_cat_action")
	catWS := i18n.T("t_codews_mode_workbench")
	cmds := []host.CommandAction{
		{
			ID:       "codews.quick_open",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_quick_open"),
			Subtitle: "Ctrl+P",
			Badge:    catAction,
			Keywords: "quick open file jump workspace ctrl+p",
			Icon:     uikit.IconSearch,
			Priority: 84,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenQuickOpenModal()
			},
		},
		{
			ID:       "codews.terminal_command_history",
			Category: catWS,
			Title:    i18n.T("t_term_hist_title"),
			Subtitle: "Ctrl+Shift+H",
			Badge:    catAction,
			Keywords: "terminal command history search recent window directory ctrl+shift+h",
			Icon:     uikit.IconHistory,
			Priority: 83,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenEmbeddedCommandHistoryModal(nil, nil)
			},
		},
		{
			ID:       "codews.open_file_dialog",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_open_file"),
			Subtitle: "Ctrl+O",
			Badge:    catAction,
			Keywords: "open file disk browse dialog ctrl+o",
			Icon:     uikit.IconFolderOpen,
			Priority: 84,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenFileDialogAsync()
			},
		},
		{
			ID:       "codews.new_untitled",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_new_untitled"),
			Subtitle: "Ctrl+N",
			Badge:    catAction,
			Keywords: "new untitled scratch file buffer ctrl+n",
			Icon:     uikit.IconFilePlus,
			Priority: 83,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.NewUntitledCodeTab()
			},
		},
		{
			ID:       "codews.save_as",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_save_as"),
			Subtitle: "Ctrl+Shift+S",
			Badge:    catAction,
			Keywords: "save as export file ctrl+shift+s",
			Icon:     uikit.IconSave,
			Priority: 82,
			Execute: func() {
				m.SaveActiveCodeTabAs()
			},
		},
		{
			ID:       "codews.workspace_symbols",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_ws_symbols"),
			Subtitle: "Ctrl+T",
			Badge:    catAction,
			Keywords: "workspace symbol goto # function class struct ctrl+t",
			Icon:     uikit.IconCode,
			Priority: 81,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenWorkspaceSymbolsModal()
			},
		},
		{
			ID:       "codews.problems_panel",
			Category: catWS,
			Title:    i18n.T("t_codews_problems_title"),
			Subtitle: "Ctrl+Shift+M",
			Badge:    catAction,
			Keywords: "problems diagnostics errors warnings lint ctrl+shift+m",
			Icon:     uikit.IconAlert,
			Priority: 80,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenProblemsModal("current")
			},
		},
		{
			ID:       "codews.bookmarks_panel",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_show_bookmarks"),
			Subtitle: "Alt+F2",
			Badge:    catAction,
			Keywords: "bookmarks list gutter jump",
			Icon:     uikit.IconPin,
			Priority: 77,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenProblemsModal("bookmarks")
			},
		},
		{
			ID:       "codews.toggle_bookmark",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_toggle_bookmark"),
			Subtitle: "Ctrl+Alt+K",
			Badge:    catAction,
			Keywords: "bookmark toggle line gutter ctrl+alt+k",
			Icon:     uikit.IconPin,
			Priority: 76,
			Execute: func() {
				m.ToggleBookmarkAtCursor()
			},
		},
		{
			ID:       "codews.goto_definition",
			Category: catWS,
			Title:    i18n.T("t_codews_ctx_goto_def"),
			Subtitle: "F12",
			Badge:    catAction,
			Keywords: "definition goto symbol jump f12",
			Icon:     uikit.IconCode,
			Priority: 76,
			Execute: func() {
				m.GoToDefinitionAtCursor()
			},
		},
		{
			ID:       "codews.find_references",
			Category: catWS,
			Title:    i18n.T("t_codews_ctx_find_refs"),
			Subtitle: "Shift+F12",
			Badge:    catAction,
			Keywords: "references find usages symbol shift+f12",
			Icon:     uikit.IconSearch,
			Priority: 75,
			Execute: func() {
				m.FindAllReferencesAtCursor()
			},
		},
		{
			ID:       "codews.next_problem",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_next_problem"),
			Subtitle: "F8",
			Badge:    catAction,
			Keywords: "next problem error warning diagnostic f8",
			Icon:     uikit.IconAlert,
			Priority: 74,
			Execute: func() {
				m.JumpToNextDiagnostic(1)
			},
		},
		{
			ID:       "codews.md_split_preview",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_md_split"),
			Subtitle: "Markdown",
			Badge:    catAction,
			Keywords: "markdown split preview side by side live",
			Icon:     uikit.IconSplitH,
			Priority: 74,
			Execute: func() {
				m.ToggleActiveMarkdownSplit()
			},
		},
		{
			ID:       "codews.zen_mode",
			Category: catWS,
			Title:    i18n.T("t_codews_zen_mode_title"),
			Subtitle: "Ctrl+Alt+Enter",
			Badge:    catAction,
			Keywords: "zen mode focus distraction free fullscreen editor",
			Icon:     uikit.IconFocus,
			Priority: 73,
			Execute: func() {
				m.ToggleZenMode()
			},
		},
		{
			ID:       "codews.toggle_readonly",
			Category: catWS,
			Title:    i18n.T("t_codews_view_readonly"),
			Subtitle: i18n.T("t_codews_mode_workbench"),
			Badge:    catAction,
			Keywords: "read only lock file protect",
			Icon:     uikit.IconEye,
			Priority: 70,
			Execute: func() {
				m.ToggleActiveTabReadOnly()
			},
		},
		{
			ID:       "codews.fold_all",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_fold_all"),
			Subtitle: i18n.T("t_codews_ctx_fold_menu"),
			Badge:    catAction,
			Keywords: "fold all collapse code blocks",
			Icon:     uikit.IconLayers,
			Priority: 69,
			Execute:  func() { m.RunActiveEditorCommand(editor.FoldAll) },
		},
		{
			ID:       "codews.unfold_all",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_unfold_all"),
			Subtitle: i18n.T("t_codews_ctx_fold_menu"),
			Badge:    catAction,
			Keywords: "unfold all expand code blocks",
			Icon:     uikit.IconLayers,
			Priority: 69,
			Execute:  func() { m.RunActiveEditorCommand(editor.UnfoldAll) },
		},
		{
			ID:       "codews.sort_lines",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_sort_lines"),
			Subtitle: i18n.T("t_codews_ctx_transform_menu"),
			Badge:    catAction,
			Keywords: "sort lines ascending alphabetical",
			Icon:     uikit.IconSortAsc,
			Priority: 68,
			Execute:  func() { m.RunActiveEditorCommand(editor.SortLines) },
		},
		{
			ID:       "codews.unique_lines",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_unique_lines"),
			Subtitle: i18n.T("t_codews_ctx_transform_menu"),
			Badge:    catAction,
			Keywords: "unique deduplicate remove duplicate lines",
			Icon:     uikit.IconEdit,
			Priority: 67,
			Execute:  func() { m.RunActiveEditorCommand(editor.UniqueLines) },
		},
		{
			ID:       "codews.trim_trailing",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_trim_trailing"),
			Subtitle: i18n.T("t_codews_ctx_transform_menu"),
			Badge:    catAction,
			Keywords: "trim trailing whitespace spaces",
			Icon:     uikit.IconEdit,
			Priority: 67,
			Execute:  func() { m.RunActiveEditorCommand(editor.TrimTrailingWhitespace) },
		},
		{
			ID:       "codews.uppercase",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_uppercase"),
			Subtitle: i18n.T("t_codews_ctx_transform_menu"),
			Badge:    catAction,
			Keywords: "transform uppercase case",
			Icon:     uikit.IconEdit,
			Priority: 66,
			Execute:  func() { m.RunActiveEditorCommand(editor.Uppercase) },
		},
		{
			ID:       "codews.lowercase",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_lowercase"),
			Subtitle: i18n.T("t_codews_ctx_transform_menu"),
			Badge:    catAction,
			Keywords: "transform lowercase case",
			Icon:     uikit.IconEdit,
			Priority: 66,
			Execute:  func() { m.RunActiveEditorCommand(editor.Lowercase) },
		},
		{
			ID:       "codews.global_search",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_global_search"),
			Subtitle: "Ctrl+Shift+F",
			Badge:    catAction,
			Keywords: "search grep workspace content find ctrl+shift+f",
			Icon:     uikit.IconSearch,
			Priority: 82,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenWorkspaceSearchModal()
			},
		},
		{
			ID:       "codews.global_replace",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_global_replace"),
			Subtitle: "Ctrl+Shift+H",
			Badge:    catAction,
			Keywords: "replace workspace refactor find ctrl+shift+h",
			Icon:     uikit.IconEdit,
			Priority: 81,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenWorkspaceReplaceModal()
			},
		},
		{
			ID:       "codews.outline",
			Category: catWS,
			Title:    i18n.T("t_codews_outline_title"),
			Subtitle: "Ctrl+Shift+O",
			Badge:    catAction,
			Keywords: "outline symbol goto function struct class heading ctrl+shift+o",
			Icon:     uikit.IconList,
			Priority: 80,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenOutlineModal()
			},
		},
		{
			ID:       "codews.nav_back",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_nav_back"),
			Subtitle: "Alt+Left",
			Badge:    catAction,
			Keywords: "navigate back history cursor previous alt+left",
			Icon:     uikit.IconChevronLeft,
			Priority: 75,
			Execute: func() {
				m.NavigateHistoryBack()
			},
		},
		{
			ID:       "codews.nav_forward",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_nav_forward"),
			Subtitle: "Alt+Right",
			Badge:    catAction,
			Keywords: "navigate forward history cursor next alt+right",
			Icon:     uikit.IconChevronRight,
			Priority: 74,
			Execute: func() {
				m.NavigateHistoryForward()
			},
		},
		{
			ID:       "codews.split_editor",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_split_editor"),
			Subtitle: `Ctrl+\`,
			Badge:    catAction,
			Keywords: "split editor dual pane side by side compare",
			Icon:     uikit.IconLayers,
			Priority: 73,
			Execute: func() {
				m.ToggleSplitEditor()
			},
		},
		{
			ID:       "codews.reopen_tab",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_reopen_tab"),
			Subtitle: "Ctrl+Shift+T",
			Badge:    catAction,
			Keywords: "reopen closed tab undo close ctrl+shift+t",
			Icon:     uikit.IconRefresh,
			Priority: 73,
			Execute: func() {
				m.ReopenLastClosedCodeTab()
			},
		},
		{
			ID:       "codews.save_all",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_save_all"),
			Subtitle: "Ctrl+Alt+S",
			Badge:    catAction,
			Keywords: "save all files tabs dirty ctrl+alt+s",
			Icon:     uikit.IconCheck,
			Priority: 73,
			Execute: func() {
				m.saveAllDirtyCodeTabs()
			},
		},
		{
			ID:       "codews.format_doc",
			Category: catWS,
			Title:    i18n.T("t_codews_cmd_format_doc"),
			Subtitle: "Shift+Alt+F",
			Badge:    catAction,
			Keywords: "format document gofmt prettier json shift+alt+f",
			Icon:     uikit.IconSparkle,
			Priority: 73,
			Execute: func() {
				m.FormatActiveCodeTab()
			},
		},
		{
			ID:       "codews.reveal_active_file",
			Category: catWS,
			Title:    i18n.T("t_codews_reveal_in_tree"),
			Subtitle: i18n.T("t_codews_mode_workbench"),
			Badge:    catAction,
			Keywords: "reveal active file explorer sidebar tree locate",
			Icon:     uikit.IconFocus,
			Priority: 72,
			Execute: func() {
				if tab := m.activeCodeTab(); tab != nil {
					m.revealPathInSidebarTree(tab.Path)
				}
			},
		},
		{
			ID:       "codews.git_review",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_git_review"),
			Subtitle: i18n.T("t_git_review_title"),
			Badge:    catAction,
			Keywords: "git diff review stage commit status",
			Icon:     uikit.IconDiff,
			Priority: 78,
			Execute: func() {
				folder := ""
				if af := m.activeCodeFolder(); af != nil {
					folder = af.Path
				}
				m.OpenGitReviewModal(folder)
			},
		},
		{
			ID:       "codews.git_worktrees",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_worktrees"),
			Subtitle: i18n.T("t_git_wt_title"),
			Badge:    catAction,
			Keywords: "git worktree branch merge isolate parallel",
			Icon:     uikit.IconLayers,
			Priority: 76,
			Execute: func() {
				folder := ""
				if af := m.activeCodeFolder(); af != nil {
					folder = af.Path
				}
				m.OpenWorktreeManagerModal(folder)
			},
		},
		{
			ID:       "codews.git_file_blame",
			Category: catWS,
			Title:    i18n.T("t_git_blame_open"),
			Subtitle: i18n.T("t_git_blame_tab"),
			Badge:    catAction,
			Keywords: "git blame author commit line history",
			Icon:     uikit.IconUser,
			Priority: 74,
			Execute: func() {
				if tab := m.activeCodeTab(); tab != nil {
					m.OpenFileGitHistoryModal(tab.Path, true)
				}
			},
		},
		{
			ID:       "codews.git_file_timeline",
			Category: catWS,
			Title:    i18n.T("t_git_timeline_open"),
			Subtitle: i18n.T("t_git_timeline_tab"),
			Badge:    catAction,
			Keywords: "git timeline file history log commits diff",
			Icon:     uikit.IconHistory,
			Priority: 74,
			Execute: func() {
				if tab := m.activeCodeTab(); tab != nil {
					m.OpenFileGitHistoryModal(tab.Path, false)
				}
			},
		},
		{
			ID:       "codews.scene_presets",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_scene_presets"),
			Subtitle: i18n.T("t_codews_scene_modal_subtitle"),
			Badge:    catAction,
			Keywords: "scene preset layout snapshot canvas dock restore",
			Icon:     uikit.IconArchive,
			Priority: 72,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenScenePresetsModal()
			},
		},
		{
			ID:       "codews.import_workspace",
			Category: catWS,
			Title:    i18n.T("t_codews_btn_import_ws"),
			Subtitle: i18n.T("t_codews_import_modal_subtitle"),
			Badge:    catAction,
			Keywords: "import workspace vscode sublime sln go.work pnpm",
			Icon:     uikit.IconLayers,
			Priority: 68,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenWorkspaceImportModal()
			},
		},
		{
			ID:       "codews.lsp_extensions",
			Category: catWS,
			Title:    i18n.T("t_codews_lsp_ext_title"),
			Subtitle: "LSP 3.17",
			Badge:    catAction,
			Keywords: "lsp language server extensions gopls vtsls pyright rust-analyzer clangd install",
			Icon:     uikit.IconCode,
			Priority: 81,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenLSPExtensionsModal()
			},
		},
		{
			ID:       "codews.lsp_rename",
			Category: catWS,
			Title:    i18n.T("t_codews_lsp_rename_title"),
			Subtitle: "F2",
			Badge:    catAction,
			Keywords: "rename symbol refactor lsp f2",
			Icon:     uikit.IconEdit,
			Priority: 79,
			Execute: func() {
				m.OpenLSPRenameModal()
			},
		},
		{
			ID:       "codews.lsp_code_actions",
			Category: catWS,
			Title:    i18n.T("t_codews_lsp_actions_title"),
			Subtitle: "Ctrl+.",
			Badge:    catAction,
			Keywords: "quick fix code actions refactor organize imports lsp",
			Icon:     uikit.IconSparkle,
			Priority: 79,
			Execute: func() {
				m.OpenLSPCodeActionsModal()
			},
		},
		{
			ID:       "codews.local_history",
			Category: catWS,
			Title:    i18n.T("t_codews_lh_title"),
			Subtitle: "Ctrl+Alt+L",
			Badge:    catAction,
			Keywords: "local history timeline snapshots restore diff backup",
			Icon:     uikit.IconHistory,
			Priority: 78,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenLocalHistoryModal("")
			},
		},
		{
			ID:       "codews.mount_ssh",
			Category: catWS,
			Title:    i18n.T("t_codews_ssh_mount_title"),
			Subtitle: "SSH / SFTP",
			Badge:    catAction,
			Keywords: "remote ssh sftp mount folder server workspace",
			Icon:     uikit.IconGlobe,
			Priority: 77,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenMountRemoteSSHModal()
			},
		},
		{
			ID:       "codews.toggle_vim",
			Category: catWS,
			Title:    i18n.T("t_codews_vim_mode"),
			Subtitle: "Vim",
			Badge:    catAction,
			Keywords: "vim modal keybindings normal insert visual",
			Icon:     uikit.IconTerminal,
			Priority: 75,
			Execute: func() {
				m.ToggleVimMode()
			},
		},
		{
			ID:       "codews.tearout_editor",
			Category: catWS,
			Title:    i18n.T("t_codews_tearout_open"),
			Subtitle: i18n.T("t_codews_mode_workbench"),
			Badge:    catAction,
			Keywords: "pop out tear out floating independent editor window",
			Icon:     uikit.IconExternalLink,
			Priority: 75,
			Execute: func() {
				if tab := m.focusedCodeTab(); tab != nil {
					_ = m.TearOutEditorTab(tab.Path, false, false)
				}
			},
		},
		{
			ID:       "codews.open_user_snippets",
			Category: catWS,
			Title:    i18n.T("t_codews_snippets_open_user"),
			Subtitle: ".code-snippets",
			Badge:    catAction,
			Keywords: "snippets user custom template code-snippets",
			Icon:     uikit.IconFilePlus,
			Priority: 72,
			Execute: func() {
				m.OpenUserSnippetsFile()
			},
		},
		{
			ID:       "codews.toggle_inlay_hints",
			Category: catWS,
			Title:    i18n.T("t_codews_lsp_inlay_hints"),
			Subtitle: "LSP",
			Badge:    catAction,
			Keywords: "inlay hints type parameter inline lsp",
			Icon:     uikit.IconEye,
			Priority: 71,
			Execute: func() {
				m.ToggleInlayHints()
			},
		},
		{
			ID:       "codews.new_workspace",
			Category: catWS,
			Title:    i18n.T("t_codews_menu_new_ws"),
			Subtitle: i18n.T("t_codews_create_modal_title"),
			Badge:    catAction,
			Keywords: "create new workspace deck_ws",
			Icon:     uikit.IconFolderPlus,
			Priority: 66,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.OpenCreateWorkspaceModal()
			},
		},
	}

	// Dynamic open tab shortcuts
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		tPath := tab.Path
		tName := tab.Name
		tRel := tab.RelPath
		cmds = append(cmds, host.CommandAction{
			ID:       "codews.tab." + tPath,
			Category: catWS,
			Title:    tName,
			Subtitle: tRel,
			Keywords: tName + " " + tRel,
			Icon:     uikit.IconFile,
			Priority: 52,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.openWorkspaceFile(tPath)
			},
		})
	}

	if af := m.activeCodeFolder(); af != nil && af.Source != "ssh" && !codews.IsRemoteSSHURI(af.Path) {
		afID := af.ID
		afName := af.Name
		subScopeDir := ""
		if scopeDir, isSub := codews.ResolveSmartTerminalScopeDir(af.Path, m.activeWorkingDir(), codews.SmartScopeCallbacks{
			IsContainer:        m.isDirProjectContainer,
			IsOwnProjectSubdir: m.isDirOwnProjectSubdir,
			HasDedicatedTerm:   m.dirHasDirectTerminal,
			IsExplicitScope:    m.isDirExplicitTerminalScope,
		}); isSub && scopeDir != "" && !equalPath(scopeDir, af.Path) {
			subScopeDir = scopeDir
		}
		cmdTitle := i18n.T("t_codews_menu_delete_project_folder")
		cmdSub := afName
		cmdKw := "delete project folder disk recycle permanent remove " + afName
		if subScopeDir != "" {
			subBase := filepath.Base(strings.TrimRight(subScopeDir, `/\`))
			if subBase != "" {
				cmdSub = subBase + " · " + afName
				cmdKw += " " + subBase
			}
		}
		cmds = append(cmds, host.CommandAction{
			ID:       "codews.delete_active_project",
			Category: catWS,
			Title:    cmdTitle,
			Subtitle: cmdSub,
			Badge:    catAction,
			Keywords: cmdKw,
			Icon:     uikit.IconTrash,
			Priority: 60,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				if subScopeDir != "" {
					m.OpenDeleteSubFolderModal(subScopeDir)
					return
				}
				m.OpenDeleteWorkspaceProjectModal(afID)
			},
		})
	}

	// Dynamic workspace folder shortcuts
	for _, folder := range m.codeWS.Data.Folders {
		fCopy := folder
		cmds = append(cmds, host.CommandAction{
			ID:       "codews.folder." + fCopy.ID,
			Category: catWS,
			Title:    fCopy.Name,
			Subtitle: fCopy.Path,
			Keywords: fCopy.Name + " " + fCopy.Path,
			Icon:     uikit.IconFolder,
			Priority: 48,
			Execute: func() {
				if m.host != nil {
					m.host.SetSidebarMode("workspace")
				}
				m.codeWS.Data.ActiveFolderID = fCopy.ID
				m.codeWS.Data.ExpandedDirs[fCopy.Path] = true
				m.ensureDirLoaded(fCopy.Path)
				m.bumpFolderSelection()
			},
		})
	}
	return cmds
}

// --- host.ShortcutProvider ---

func (m *Module) HandleShortcut() bool {
	return false
}

// registerWorkspaceShortcuts binds MyGo 1.0 reactive shortcuts scoped to the mounted workspace view.
func (m *Module) registerWorkspaceShortcuts() {
	guard := func(fn func()) func() {
		return uikit.Action(func() {
			if !m.isWorkspaceMode() || m.hasBlockingOverlay() {
				return
			}
			fn()
		})
	}
	// End any active Ctrl+Tab MRU cycle as soon as Ctrl is released (or window loses keyboard).
	if c := ui.Current(); c != nil {
		ui.Effect(func() {
			mods := c.Modifiers()
			if len(m.codeWS.mruCycleOrder) > 0 && mods&ui.Ctrl == 0 {
				m.commitActiveMRUCycle()
			}
		})
	}

	ui.Shortcut(ui.Cmd, ui.KeyP, guard(func() {
		m.OpenQuickOpenModal()
	}))
	ui.Shortcut(ui.Cmd, ui.KeyN, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.NewUntitledCodeTab()
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyO, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.OpenFileDialogAsync()
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyS, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal && m.focusedCodeTab() != nil {
			m.SaveActiveCodeTabAs()
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyT, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.OpenWorkspaceSymbolsModal()
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyM, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.OpenProblemsModal("current")
		}
	}))
	ui.Shortcut(0, ui.KeyF8, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.JumpToNextDiagnostic(1)
		}
	}))
	ui.Shortcut(ui.Shift, ui.KeyF8, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.JumpToNextDiagnostic(-1)
		}
	}))
	ui.Shortcut(ui.Shift, ui.KeyF12, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.FindAllReferencesAtCursor()
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyK, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.ToggleBookmarkAtCursor()
		}
	}))
	ui.Shortcut(ui.Alt, ui.KeyF2, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.JumpToNextBookmark(1)
		}
	}))
	ui.Shortcut(ui.Shift|ui.Alt, ui.KeyF2, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.JumpToNextBookmark(-1)
		}
	}))
	ui.Shortcut(0, ui.KeyF2, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.OpenLSPRenameModal()
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyPeriod, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.OpenLSPCodeActionsModal()
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeySpace, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			if tab, isSec := m.focusedCodeTabWithPane(); tab != nil {
				st := tab.State
				if isSec && tab.SecondaryState != nil {
					st = tab.SecondaryState
				}
				m.TriggerSignatureHelpAtCursor(tab, st)
			}
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyL, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() && m.focusedCodeTab() != nil {
			m.OpenLocalHistoryModal("")
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyEnter, guard(func() {
		m.ToggleZenMode()
	}))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyF, guard(func() {
		m.OpenWorkspaceSearchModal()
	}))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyH, guard(func() {
		m.OpenWorkspaceReplaceModal()
	}))
	ui.Shortcut(ui.Cmd, ui.KeyH, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal && m.focusedCodeTab() != nil {
			m.OpenCodeEditorReplaceBar()
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyO, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal && m.focusedCodeTab() != nil {
			m.OpenOutlineModal()
		}
	}))
	ui.Shortcut(ui.Alt, ui.KeyLeft, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.NavigateHistoryBack()
		}
	}))
	ui.Shortcut(ui.Alt, ui.KeyRight, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.NavigateHistoryForward()
		}
	}))
	ui.Shortcut(ui.Alt, ui.Key1, guard(func() { m.setWorkspaceLayoutMode(codews.LayoutBento) }))
	ui.Shortcut(ui.Alt, ui.Key2, guard(func() { m.setWorkspaceLayoutMode(codews.LayoutCanvas) }))
	ui.Shortcut(ui.Alt, ui.Key3, guard(func() { m.setWorkspaceLayoutMode(codews.LayoutStrip) }))
	ui.Shortcut(ui.Alt, ui.Key4, guard(func() { m.setWorkspaceLayoutMode(codews.LayoutStage) }))
	ui.Shortcut(ui.Alt, ui.Key5, guard(func() { m.setWorkspaceLayoutMode(codews.LayoutMatrix) }))
	ui.Shortcut(ui.Alt, ui.Key6, guard(func() { m.setWorkspaceLayoutMode(codews.LayoutDock) }))
	ui.Shortcut(ui.Alt, ui.KeyBracketLeft, guard(func() { m.cycleWorkspaceStackLayer(-1) }))
	ui.Shortcut(ui.Alt, ui.KeyBracketRight, guard(func() { m.cycleWorkspaceStackLayer(1) }))
	ui.Shortcut(ui.Alt|ui.Shift, ui.KeyBracketLeft, guard(func() { m.cycleFocusedWorkspaceCardTab(-1) }))
	ui.Shortcut(ui.Ctrl|ui.Alt, ui.KeyLeft, guard(func() { m.cycleFocusedWorkspaceCardTab(-1) }))
	ui.Shortcut(ui.Alt|ui.Shift, ui.KeyBracketRight, guard(func() { m.cycleFocusedWorkspaceCardTab(1) }))
	ui.Shortcut(ui.Ctrl|ui.Alt, ui.KeyRight, guard(func() { m.cycleFocusedWorkspaceCardTab(1) }))
	ui.Shortcut(ui.Alt, ui.KeyEqual, guard(func() {
		if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.setCanvasZoomAroundCenter(m.codeWS.Data.Canvas.Zoom + 0.15)
		}
	}))
	ui.Shortcut(ui.Alt, ui.KeyMinus, guard(func() {
		if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.setCanvasZoomAroundCenter(m.codeWS.Data.Canvas.Zoom - 0.15)
		}
	}))
	ui.Shortcut(ui.Alt, ui.Key0, guard(func() {
		if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.setCanvasZoomAroundCenter(1.0)
		}
	}))
	ui.Shortcut(ui.Ctrl, ui.KeyBackquote, guard(func() {
		if m.codeWS.Data.LayoutMode == codews.LayoutCodeOnly {
			m.setWorkspaceLayoutMode(codews.LayoutBento)
		} else {
			m.setWorkspaceLayoutMode(codews.LayoutCodeOnly)
		}
		m.trackFeature(telemetry.CategoryShortcut, "workspace.toggle_term_shortcut", "workspace", nil)
	}))
	ui.Shortcut(ui.Cmd, ui.KeyS, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal && m.focusedCodeTab() != nil {
			m.saveActiveCodeTab()
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyS, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.saveAllDirtyCodeTabs()
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyW, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal && m.activeCodeTab() != nil {
			m.CloseActiveCodeTab()
		}
	}))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyT, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.ReopenLastClosedCodeTab()
		}
	}))
	ui.Shortcut(ui.Ctrl, ui.KeyTab, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.CycleCodeTabMRU(1)
		}
	}))
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.CycleCodeTabMRU(-1)
		}
	}))
	ui.Shortcut(ui.Ctrl, ui.KeyPageUp, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.StepCodeTabLinear(-1)
		}
	}))
	ui.Shortcut(ui.Ctrl, ui.KeyPageDown, guard(func() {
		if !m.hasFocusedEmbeddedTerminal() {
			m.StepCodeTabLinear(1)
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal && m.activeCodeTab() != nil {
			m.ToggleSplitEditor()
		}
	}))
	ui.Shortcut(ui.Shift|ui.Alt, ui.KeyF, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal && m.focusedCodeTab() != nil {
			m.FormatActiveCodeTab()
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyF, guard(func() {
		inTerminal := m.hasFocusedEmbeddedTerminal() || m.codeWS.Data.LayoutMode == codews.LayoutTermOnly
		if !inTerminal {
			if m.focusedCodeTab() != nil {
				m.OpenCodeEditorFindBar()
			}
			return
		}
		if sess := m.workspaceActiveTerminalSession(); sess != nil {
			m.openEmbeddedTerminalSearch(sess)
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyV, guard(func() {
		curCtx := ui.Current()
		if m.codeWS.Data.LayoutMode == codews.LayoutTermOnly || m.cfg().SidebarCollapsed {
			return
		}
		if m.hasFocusedEmbeddedTerminal() || m.isAnyCodeEditorFocused() || (curCtx != nil && curCtx.FocusTakesText()) {
			return
		}
		if targetDir := m.selectedTreePasteTargetDir(); targetDir != "" {
			m.handleSidebarTreePaste(curCtx, targetDir)
		}
	}))
	copySelectedOrTabPath := func(relative bool) {
		if m.hasFocusedEmbeddedTerminal() {
			return
		}
		if m.isAnyCodeEditorFocused() {
			if tab := m.focusedCodeTab(); tab != nil && strings.TrimSpace(tab.Path) != "" {
				m.CopyTreeEntryPath(m.workspaceFolderRootForPath(tab.Path), tab.Path, relative)
				return
			}
		}
		if root, sel, ok := m.selectedTreeEntryForCopy(); ok {
			m.CopyTreeEntryPath(root, sel, relative)
			return
		}
		if tab := m.activeCodeTab(); tab != nil && strings.TrimSpace(tab.Path) != "" {
			m.CopyTreeEntryPath(m.workspaceFolderRootForPath(tab.Path), tab.Path, relative)
		}
	}
	ui.Shortcut(ui.Shift|ui.Alt, ui.KeyC, guard(func() {
		copySelectedOrTabPath(false)
	}))
	ui.Shortcut(ui.Cmd|ui.Shift|ui.Alt, ui.KeyC, guard(func() {
		copySelectedOrTabPath(true)
	}))
	ui.Shortcut(0, ui.KeyEscape, guard(func() {
		if sess := m.workspaceActiveTerminalSession(); sess != nil && sess.isSearchOpen() {
			m.closeEmbeddedTerminalSearch(sess)
			return
		}
		if tab := m.focusedCodeTab(); tab != nil && tab.LSPSigText != "" {
			tab.LSPSigText = ""
			tab.LSPSigParam = ""
			m.editorRev.Bump()
			return
		}
		if m.cwsPower != nil && m.cwsPower.FindBar.Open {
			m.closeCodeEditorFindBar()
			return
		}
		if m.codeWS.StagePeekTermID != "" {
			m.codeWS.StagePeekTermID = ""
			m.dockRev.Bump()
			return
		}
		if m.codeWS.MatrixCodeDrawerOpen {
			m.codeWS.MatrixCodeDrawerOpen = false
			m.dockRev.Bump()
			return
		}
	}))
}

// --- SaveCoordinator integration ---

func (m *Module) registerSaveQueues(h host.HostContext) {
	if h == nil || h.SaveQueues() == nil {
		return
	}
	factory := func() *uistore.SerialSaveQueue[codeWorkspaceSaveSnap] {
		return uistore.NewSerialSaveQueue[codeWorkspaceSaveSnap](
			func(s codeWorkspaceSaveSnap) error {
				fn := m.codeWS.wsSaveFn
				if fn == nil {
					fn = codews.SaveStateAtomic
				}
				return fn(s.Path, s.State)
			},
			nil,
		)
	}
	m.stateSavePart = host.NewSerialSaveParticipant[codeWorkspaceSaveSnap](m.ensureStateSaveQueue(), factory)
	h.SaveQueues().Register("code_workspace_state", m.stateSavePart)
	h.SaveQueues().Register("code_workspace_file", host.FuncSaveParticipant{
		FlushFn: func() error {
			return m.flushActiveWorkspaceFileOnQuit()
		},
		RetryFn: func() error {
			return m.flushActiveWorkspaceFileOnQuit()
		},
		DiscardFn: func() {
			if m.codeWS.WSFileQueue != nil {
				m.codeWS.WSFileQueue.DiscardPending()
			}
		},
		ReopenFn: func() {
			if m.codeWS.WSFileQueue != nil {
				m.codeWS.WSFileQueue.Reopen()
			}
		},
	})
}

func (m *Module) exportWorkspaceSnapshotViaDialog() error {
	snap := m.snapshotCodeWorkspaceForSave()
	defaultDir := m.dataDir()
	if p := m.cfgPath(); p != "" {
		defaultDir = filepath.Dir(p)
	}
	if m.disableDesktop() || m.isDemo() {
		if defaultDir == "" {
			return fmt.Errorf("export directory unavailable")
		}
		dst := filepath.Join(defaultDir, fmt.Sprintf("code_workspace_export_%d.json", time.Now().Unix()))
		return codews.SaveStateAtomic(dst, snap)
	}
	dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:            m.window(),
		Title:             i18n.T("t_config_exit_export"),
		DefaultPath:       filepath.Join(defaultDir, "code_workspace_export.json"),
		Filters:           []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		CreateDirectories: true,
	})
	if err != nil || strings.TrimSpace(dst) == "" {
		return err
	}
	return codews.SaveStateAtomic(dst, snap)
}

// --- Host bridge helpers ---

func (m *Module) cfg() appcfg.Config {
	if m.host != nil {
		return m.host.Config()
	}
	return appcfg.DefaultConfig()
}

func (m *Module) updateConfig(fn func(*appcfg.Config)) {
	if m.host != nil {
		m.host.UpdateConfig(fn)
	}
}

func (m *Module) saveAppConfigAsync() {
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) writable() bool {
	if m.host == nil {
		return true
	}
	return m.host.Writable()
}

func (m *Module) disableDesktop() bool {
	if m.host == nil {
		return true
	}
	return m.host.DisableDesktop()
}

func (m *Module) dataDir() string {
	if m.host != nil {
		return m.host.DataDir()
	}
	return ""
}

func (m *Module) cfgPath() string {
	if m.host != nil {
		return m.host.ConfigPath()
	}
	return ""
}

func (m *Module) window() *mygo.Window {
	if m.host != nil {
		return m.host.Window()
	}
	return nil
}

func (m *Module) environments() []envscan.Environment {
	if m.host != nil {
		return m.host.Environments()
	}
	return nil
}

func (m *Module) isRTL() bool {
	return m.host != nil && m.host.IsRTL()
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (m *Module) effectiveFileIconPack() uikit.FileIconPackID {
	return uikit.ParseFileIconPack(m.cfg().FileIconTheme)
}

func (m *Module) updateUI(fn func()) {
	if fn == nil || m.quittingAtomic.Load() {
		return
	}
	if m.uiUpdateHook != nil {
		m.uiUpdateHook(fn)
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

func (m *Module) notify(spec host.NotificationSpec) {
	if m.host != nil {
		m.host.Notify(spec)
	}
}

func (m *Module) confirm(spec host.ConfirmSpec) {
	if m.host != nil {
		m.host.Confirm(spec)
	}
}

func (m *Module) openFileLock(spec host.FileLockSpec) {
	if m.host != nil {
		m.host.OpenFileLock(spec)
	}
}

func (m *Module) handlePossibleFileLockError(err error, fallbackPath, op string, retryFn func() error) {
	if err == nil {
		return
	}
	if lockErr, ok := filelock.AsFileLockError(err); ok {
		m.openFileLock(host.FileLockSpec{
			Path:        firstNonEmpty(lockErr.Path, fallbackPath),
			Operation:   firstNonEmpty(lockErr.Operation, op),
			RetryLabel:  i18n.T("t_common_filelock_kill_and_retry"),
			RetryAction: retryFn,
		})
		return
	}
	m.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": op}), i18n.FormatError(err), "error")
}

func (m *Module) copyToClipboard(text string) {
	if m.host != nil {
		m.host.CopyToClipboard(text)
		return
	}
	if !m.disableDesktop() {
		mygo.Clipboard.WriteText(text)
	}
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

func (m *Module) hasBlockingOverlay() bool {
	if m.hasCodeWorkspaceModalOpen() || m.hasCodeWorkspacePowerModalOpen() || m.hasGitWorkspaceModalOpen() || m.codeWS.QuickOpen.Open ||
		m.term.PasteConfirm.Open || m.term.LinkConfirm.Open {
		return true
	}
	if m.host != nil && m.host.Overlays() != nil && m.host.Overlays().HasBlockingModal() {
		return true
	}
	return false
}

func (m *Module) coreModalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	if c != nil {
		winW := c.Size().Peek().Width
		if winW > 0 && winW-32 < w {
			w = max(float32(300), winW-32)
		}
	}
	return w
}

func (m *Module) isGatewayRunning() bool {
	if gw, ok := host.UseService[host.GatewayRuntimePort](m.host); ok && gw != nil {
		return gw.Running()
	}
	return false
}

func (m *Module) gatewayClientAddr() string {
	if gw, ok := host.UseService[host.GatewayRuntimePort](m.host); ok && gw != nil {
		if addr := strings.TrimSpace(gw.Addr()); addr != "" {
			return addr
		}
	}
	return m.cfg().EffectiveGatewayClientAddr()
}

func (m *Module) gatewayClientKey() string {
	cfg := m.cfg()
	if cfg.Gateway.RequireAuth && strings.TrimSpace(cfg.Gateway.AuthToken) != "" {
		return strings.TrimSpace(cfg.Gateway.AuthToken)
	}
	return "agentdeck-gateway"
}

func (m *Module) isCommandGuideDrawerOpen() bool {
	if cg, ok := host.UseService[host.CommandGuidePort](m.host); ok && cg != nil {
		return cg.IsDrawerOpen()
	}
	return false
}

func (m *Module) toggleCommandGuideDrawer() {
	if cg, ok := host.UseService[host.CommandGuidePort](m.host); ok && cg != nil {
		cg.ToggleDrawer()
		return
	}
	if m.host != nil && m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.OpenCommandGuideDrawerEvent{})
	}
}

func (m *Module) setSidebarMode(mode string) {
	if m.host != nil {
		m.host.SetSidebarMode(mode)
	}
}

func (m *Module) openSettingsPage(tab string) {
	if m.host == nil {
		return
	}
	m.host.SetSidebarMode("console")
	m.host.Navigate(host.ModuleSettings, tab)
}

func (m *Module) renderFileIcon(p uikit.Palette, name string, size float32) {
	uikit.RenderFileIcon(p, m.effectiveFileIconPack(), name, size)
}

func (m *Module) renderFolderIcon(p uikit.Palette, name string, isRoot, open bool, size float32) {
	uikit.RenderFolderIcon(p, m.effectiveFileIconPack(), name, isRoot, open, size)
}

func renderWorkspaceCheckbox(p uikit.Palette, key string, checked bool, label string, onClick func()) ui.Element {
	bg := p.Card
	borderW := float32(1.5)
	borderCol := p.BorderStrong
	hoverStyle := style.Hover(style.BorderColor(p.Accent))
	if checked {
		bg = p.Accent
		borderW = 1
		borderCol = p.Accent
		hoverStyle = style.Of()
	}
	box := ui.ButtonBase().Key(key).Style(
		uikit.SizeAttr(16, 16), style.Radius(4),
		style.Background(bg), style.BorderWidth(borderW), style.BorderColor(borderCol), hoverStyle,
		style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
	).Label(label)
	box.Children(func() {
		if checked {
			ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10, 10), style.TextColor(style.Hex("#FFFFFF")))
		}
	})
	if onClick != nil {
		box.OnClick(uikit.Action(onClick))
	}
	return box
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
