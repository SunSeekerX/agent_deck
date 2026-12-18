package ui

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	sftpdrv "agent_deck/internal/drivers/sftp"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const compareStoreParticipantName = "compare_sessions_store"

// Module implements the full-featured Beyond Compare Pro-equivalent Compare Studio vertical UI feature.
type Module struct {
	host host.HostContext
	st   *compareUIState

	runner      uistore.KeyedLatestRunner[string]
	savePart    *host.SerialSaveParticipant[compare.SessionStoreData]
	activeOps   atomic.Int32
	writeOps    atomic.Int32
	workers     sync.WaitGroup
	storeErr    error
	saveTargets map[string]bool

	sshOnce sync.Once

	sftpMgr    *sftpdrv.Manager
	sshHostsMu sync.RWMutex
	sshHosts   []sshcore.HostProfile

	ctxMu       sync.RWMutex
	baseCtx     context.Context
	baseCancel  context.CancelFunc
	unsubLocale func()

	shellRev   uikit.Rev // tabs bar, home view, explorer status
	contentRev uikit.Rev // active session canvas, toolbars, lists
	modalRev   uikit.Rev // overlay dialogs
}

var (
	_ host.Feature               = (*Module)(nil)
	_ host.OverlayProvider       = (*Module)(nil)
	_ host.LifecycleHook         = (*Module)(nil)
	_ host.RouteReceiver         = (*Module)(nil)
	_ host.CommandProvider       = (*Module)(nil)
	_ host.ShortcutProvider      = (*Module)(nil)
	_ host.DemoLoader            = (*Module)(nil)
	_ host.ExternalNavProvider   = (*Module)(nil)
	_ host.AwakeActivityProvider = (*Module)(nil)
	_ host.ComparePort           = (*Module)(nil)
)

// New constructs a new Compare Studio vertical module instance.
func New() *Module {
	ctx, cancel := context.WithCancel(context.Background())
	return &Module{
		baseCtx:    ctx,
		baseCancel: cancel,
	}
}

func (m *Module) ID() host.ModuleID { return host.ModuleCompare }

func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleCompare,
		Group:        host.GroupConnect,
		LabelKey:     "t_nav_module_compare",
		DescKey:      "t_nav_module_compare_desc",
		Icon:         uikit.IconCompare,
		ShortcutHint: "Ctrl+Alt+D",
		Loading: func() bool {
			return m.activeOps.Load() > 0
		},
		Badge: func() string {
			if m.st != nil && len(m.st.Tabs) > 0 {
				return fmt.Sprintf("%d", len(m.st.Tabs))
			}
			return ""
		},
	}
}

func (m *Module) Init(h host.HostContext) error {
	m.host = h
	st := m.ensureState()
	if h != nil {
		host.RegisterService[host.ComparePort](h.Services(), m)
		if bus := h.Events(); bus != nil {
			m.unsubLocale = uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
				if m.isDemo() {
					m.RefreshDemoLocalizedData()
				}
				m.shellRev.Bump()
				m.contentRev.Bump()
			})
		}
		if h.IsDemo() {
			m.LoadDemoData()
		} else {
			m.initStorePersistence()
			st.PendingLeftPath = compare.LoadPendingLeftPath(h.DataDir())
			st.ExplorerMenu = compare.QueryExplorerCompareMenu()
		}
	}
	return nil
}

func (m *Module) initStorePersistence() {
	if m.host == nil || !m.host.Writable() || m.host.DataDir() == "" {
		return
	}
	storePath := filepath.Join(m.host.DataDir(), "config", "compare_sessions.json")
	if loaded, err := compare.LoadSessionStore(storePath); err == nil {
		m.ensureState().Store = loaded
	} else {
		m.storeErr = err
		m.notifyToast(i18n.T("t_compare_read_only"), err.Error(), "error")
		return
	}
	if m.host.SaveQueues() != nil {
		factory := func() *uistore.SerialSaveQueue[compare.SessionStoreData] {
			return uistore.NewSerialSaveQueue(
				func(data compare.SessionStoreData) error {
					return compare.SaveSessionStore(storePath, data)
				},
				nil,
			)
		}
		m.savePart = host.NewSerialSaveParticipant[compare.SessionStoreData](nil, factory)
		m.host.SaveQueues().Register(compareStoreParticipantName, m.savePart)
	}
}

func (m *Module) scheduleSaveStore() {
	if m.isDemo() || m.savePart == nil {
		return
	}
	st := m.ensureState()
	snap := st.Store
	snap.Saved = append([]compare.SavedSession(nil), st.Store.Saved...)
	snap.Recent = append([]compare.SavedSession(nil), st.Store.Recent...)
	snap.CustomFormats = append([]compare.FileFormatSpec(nil), st.Store.CustomFormats...)
	snap.SavedScripts = append([]compare.SavedScript(nil), st.Store.SavedScripts...)
	if q := m.savePart.Queue(); q != nil {
		q.Enqueue(snap, 350*time.Millisecond)
	}
}

func (m *Module) Render(p uikit.Palette) {
	m.renderCompareModule(p)
}

func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "compare.modal",
		Kind:  uistore.OverlayModal,
		Order: 48,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.st != nil && m.st.Modal.Open
		},
		OnEscape: func() bool {
			if m.st == nil || !m.st.Modal.Open {
				return false
			}
			if m.st.Modal.Busy {
				uikit.TriggerDialogMaskShake("cmp-modal")
				return true
			}
			m.st.Modal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderCompareModal,
	})
}

func (m *Module) OnEnter() {
	m.refreshSSHHosts()
	if !m.isDemo() {
		m.ensureState().ExplorerMenu = compare.QueryExplorerCompareMenu()
		m.shellRev.Bump()
	}
}

func (m *Module) OnLeave() {}

func (m *Module) HasUnsavedDrafts() bool {
	if m.st == nil {
		return false
	}
	for _, t := range m.st.Tabs {
		if t.dirty() {
			return true
		}
	}
	return false
}

func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	if m.writeOps.Load() > 0 {
		return &host.QuitBlocker{ModuleID: host.ModuleCompare, Reason: i18n.T("t_compare_working"), WaitOnly: true}
	}
	if m.savePart != nil {
		if err := m.savePart.Flush(); err != nil {
			return &host.QuitBlocker{
				ModuleID:   host.ModuleCompare,
				Reason:     i18n.Tf("t_compare_save_store_failed", i18n.Args{"err": err.Error()}),
				HasUnsaved: true,
				RetrySave: func() error {
					if err := m.savePart.RetryLatest(); err != nil {
						return err
					}
					return m.retryEdits()
				},
			}
		}
	}
	if m.HasUnsavedDrafts() {
		return &host.QuitBlocker{
			ModuleID:   host.ModuleCompare,
			Reason:     i18n.T("t_compare_unsaved_quit_reason"),
			HasUnsaved: true,
			RetrySave:  m.retryEdits,
			Discard: func() {
				for _, t := range m.ensureState().Tabs {
					t.DirtyLeft = false
					t.DirtyRight = false
					t.DirtyOut = false
					if t.DiffViewState != nil {
						if t.DiffViewState.Old != nil {
							t.leftVersion = t.DiffViewState.Old.Version()
						}
						if t.DiffViewState.New != nil {
							t.rightVersion = t.DiffViewState.New.Version()
						}
					}
					if t.MergeOutEdState != nil && t.MergeOutEdState.Buffer != nil {
						t.outputVersion = t.MergeOutEdState.Buffer.Version()
					}
				}
			},
		}
	}
	return nil
}

func (m *Module) Shutdown(_ context.Context) error {
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	m.ctxMu.Lock()
	if m.baseCancel != nil {
		m.baseCancel()
		m.baseCancel = nil
	}
	m.ctxMu.Unlock()
	m.runner.CancelAll()
	m.workers.Wait()
	if m.sftpMgr != nil {
		m.sftpMgr.CloseAll()
	}

	return nil
}

func (m *Module) AwakeActivityReason() (bool, string) {
	if m.activeOps.Load() > 0 {
		return true, "t_compare_awake_reason"
	}
	return false, ""
}

// --- host.ComparePort & host.RouteReceiver ---

func (m *Module) OpenCompare(req host.CompareRoutePayload) {
	if m.host != nil {
		m.host.Navigate(host.ModuleCompare, req)
	} else {
		m.OnNavigate(req)
	}
}

func (m *Module) SetPendingLeft(path, hostID string) {
	st := m.ensureState()
	st.PendingLeftPath = strings.TrimSpace(path)
	st.PendingLeftHost = strings.TrimSpace(hostID)
	if m.host != nil && !m.isDemo() {
		_ = compare.SavePendingLeftPath(m.host.DataDir(), st.PendingLeftPath)
	}
	m.notifyToast(i18n.T("t_compare_left_selected_title"), compare.SafeLabel(st.PendingLeftPath), "info")
	m.shellRev.Bump()
}

func (m *Module) PendingLeft() (string, string) {
	st := m.ensureState()
	return st.PendingLeftPath, st.PendingLeftHost
}

func (m *Module) HandleDroppedPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	st := m.ensureState()
	// Avoid double-handling when a child drop target (e.g., Left/Right path box or pane) just consumed the same OS drop.
	if !st.lastElemDropAt.IsZero() && time.Since(st.lastElemDropAt) < 250*time.Millisecond && st.lastDropKey == strings.Join(cleanDroppedPaths(paths), "\x00") {
		return
	}
	m.handleExternalFileDrop(paths)
}

func (m *Module) OnNavigate(payload any) {
	if payload == nil {
		return
	}
	req, ok := payload.(host.CompareRoutePayload)
	if !ok {
		if ptr, okPtr := payload.(*host.CompareRoutePayload); okPtr && ptr != nil {
			req = *ptr
		} else {
			return
		}
	}
	st := m.ensureState()
	if req.SelectLeft && strings.TrimSpace(req.Left) != "" {
		m.SetPendingLeft(req.Left, req.LeftHostID)
		return
	}
	if req.SessionKind == "home" {
		st.ShowHome = true
		m.shellRev.Bump()
		return
	}
	if req.Clipboard {
		m.openClipboardCompare(req.LeftText)
		return
	}
	kind := compare.SessionKind(strings.TrimSpace(req.SessionKind))
	if kind == "" {
		kind = compare.SessionAuto
	}
	tab := m.openNewTab(kind, req.Left, req.Right, req.Base, req.Output)
	if req.Title != "" {
		tab.Title = req.Title
	}
	tab.LeftHostID = req.LeftHostID
	tab.RightHostID = req.RightHostID
	if req.LeftText != "" || req.RightText != "" || req.BaseText != "" {
		tab.accepted = tab.input()
		tab.LeftText = req.LeftText
		tab.RightText = req.RightText
		tab.BaseText = req.BaseText
		if tab.Kind == compare.SessionTextMerge {
			tab.TextMerge = compare.MergeText3Way(tab.LeftText, tab.BaseText, tab.RightText, tab.TextRules)
			tab.OutputText = tab.TextMerge.BuildOutput()
			tab.syncMergeOutputBuffer()
		} else {
			tab.recomputeTextDiff()
		}
		m.contentRev.Bump()
		return
	}
	if tab.LeftPath != "" || tab.RightPath != "" {
		m.runTabCompare(tab)
	}
}

func (m *Module) openClipboardCompare(leftOverride string) {
	clip := ""
	if !m.isDemo() {
		clip = mygo.Clipboard.ReadText()
	}
	tab := m.openNewTab(compare.SessionText, "", "", "", "")
	tab.accepted = tab.input()
	tab.Title = i18n.T("t_compare_clipboard_title")
	if leftOverride != "" {
		tab.LeftText = leftOverride
		tab.RightText = clip
	} else {
		tab.LeftText = clip
		tab.RightText = clip
	}
	tab.recomputeTextDiff()
	m.contentRev.Bump()
}

// Commands exposes Compare Studio session launchers to the global command palette (Ctrl+K).
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_nav_module_compare")
	actions := []host.CommandAction{
		{
			ID: "compare.home", Category: cat, Title: i18n.T("t_compare_cmd_home"),
			Keywords: "compare diff merge sync beyond compare bcompare", Icon: uikit.IconCompare,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: "home"}) },
		},
		{
			ID: "compare.folder", Category: cat, Title: i18n.T("t_compare_kind_folder"),
			Keywords: "folder compare directory diff", Icon: uikit.IconFolder,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionFolder)}) },
		},
		{
			ID: "compare.folder_sync", Category: cat, Title: i18n.T("t_compare_kind_folder_sync"),
			Keywords: "folder sync mirror update", Icon: uikit.IconSwitch,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionFolderSync)}) },
		},
		{
			ID: "compare.folder_merge", Category: cat, Title: i18n.T("t_compare_kind_folder_merge"),
			Keywords: "folder merge 3-way three way", Icon: uikit.IconMerge,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionFolderMerge)}) },
		},
		{
			ID: "compare.text", Category: cat, Title: i18n.T("t_compare_kind_text"),
			Keywords: "text diff file compare", Icon: uikit.IconDiff,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionText)}) },
		},
		{
			ID: "compare.text_merge", Category: cat, Title: i18n.T("t_compare_kind_text_merge"),
			Keywords: "text merge 3-way conflict", Icon: uikit.IconMerge,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionTextMerge)}) },
		},
		{
			ID: "compare.clipboard", Category: cat, Title: i18n.T("t_compare_clipboard_title"),
			Keywords: "clipboard compare paste diff", Icon: uikit.IconClipboard,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{Clipboard: true}) },
		},
		{
			ID: "compare.table", Category: cat, Title: i18n.T("t_compare_kind_table"),
			Keywords: "table csv excel xlsx data compare", Icon: uikit.IconTable,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionTable)}) },
		},
		{
			ID: "compare.hex", Category: cat, Title: i18n.T("t_compare_kind_hex"),
			Keywords: "hex binary compare bytes", Icon: uikit.IconHex,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionHex)}) },
		},
		{
			ID: "compare.picture", Category: cat, Title: i18n.T("t_compare_kind_picture"),
			Keywords: "picture image visual pixel diff", Icon: uikit.IconImage,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionPicture)}) },
		},
		{
			ID: "compare.registry", Category: cat, Title: i18n.T("t_compare_kind_registry"),
			Keywords: "registry reg hkcu hklm compare", Icon: uikit.IconRegistry,
			Execute: func() { m.OpenCompare(host.CompareRoutePayload{SessionKind: string(compare.SessionRegistry)}) },
		},
		{
			ID: "compare.script", Category: cat, Title: i18n.T("t_compare_btn_script"),
			Keywords: "script automation batch bcompare", Icon: uikit.IconScript,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleCompare, nil)
				}
				m.openScriptModal()
			},
		},
	}
	return actions
}

// HandleShortcut registers global and Compare Studio shortcuts (Ctrl+Alt+D, F5, F7, Shift+F7).
func (m *Module) HandleShortcut() bool {
	c := ui.Current()
	if c == nil || m.host == nil {
		return false
	}
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyD, uikit.Action(func() {
		m.host.SetSidebarMode("console")
		m.host.Navigate(host.ModuleCompare, nil)
	}))
	return false
}
func (m *Module) registerTabShortcuts() {
	if m.host != nil {
		ui.Shortcut(0, ui.KeyF6, func() {
			if t := m.activeTab(); t != nil && t.TextDiff != nil && t.ActiveRowIdx >= 0 && t.ActiveRowIdx < len(t.TextDiff.Rows) {
				row := t.TextDiff.Rows[t.ActiveRowIdx]
				if row.LeftLineNum > 0 {
					t.PendingAlignLeft = row.LeftLineNum - 1
					m.contentRev.Bump()
					m.notifyToast(i18n.T("t_compare_align_pick_right"), fmt.Sprint(row.LeftLineNum), "info")
				}
			}
		})

		ui.Shortcut(0, ui.KeyF5, func() {
			if tab := m.activeTab(); tab != nil {
				m.runTabCompare(tab)
			}
		})
		ui.Shortcut(0, ui.KeyF7, func() {
			if tab := m.activeTab(); tab != nil {
				m.jumpDiff(tab, +1)
			}
		})
		ui.Shortcut(ui.Shift, ui.KeyF7, func() {
			if tab := m.activeTab(); tab != nil {
				m.jumpDiff(tab, -1)
			}
		})
		ui.Shortcut(ui.Cmd, ui.KeyS, func() {
			tab := m.activeTab()
			if tab == nil {
				return
			}
			if tab.Kind == compare.SessionTextMerge {
				m.saveMergeOutput(tab)
				return
			}
			if tab.TextEditorMode {
				m.syncLiveEditorBack(tab)
			}
			m.saveSides(tab, tab.DirtyLeft, tab.DirtyRight)
		})
		ui.Shortcut(0, ui.KeyEscape, func() {
			if tab := m.activeTab(); tab != nil && tab.Loading {
				m.cancelTabCompare(tab)
			}
		})
	}
}

func (m *Module) jumpDiff(tab *compareTab, delta int) {
	if tab == nil {
		return
	}
	switch tab.Kind {
	case compare.SessionFolder:
		if tab.FolderResult == nil || len(tab.FolderResult.Flat) == 0 {
			return
		}
		var diffNodes []*compare.FolderNode
		for _, n := range tab.FolderResult.Flat {
			if !n.IsDir && n.Status != compare.StatusSame {
				diffNodes = append(diffNodes, n)
			}
		}
		if len(diffNodes) == 0 {
			return
		}
		cur := -1
		for i, n := range diffNodes {
			if n.RelPath == tab.FolderActive {
				cur = i
				break
			}
		}
		next := (cur + delta) % len(diffNodes)
		if next < 0 {
			next += len(diffNodes)
		}
		picked := diffNodes[next]
		tab.revealFolder = true
		tab.viewVersion++
		for dir := path.Dir(picked.RelPath); dir != "." && dir != "/"; dir = path.Dir(dir) {
			tab.FolderExpanded[dir] = true
		}
		tab.DisplayFilter = compare.DisplayAll
		tab.SearchQuery = ""
		tab.FolderActive = picked.RelPath
		if tab.FolderShowPreview {
			m.loadFolderQuickPreview(tab, picked)
		}
		m.contentRev.Bump()
	case compare.SessionText:
		if tab.TextDiff == nil || len(tab.TextDiff.Hunks) == 0 {
			return
		}
		n := len(tab.TextDiff.Hunks)
		next := (tab.ActiveHunkIdx + delta + n) % n
		tab.ActiveHunkIdx = next
		tab.ActiveRowIdx = tab.TextDiff.Hunks[next].RowStart
		tab.revealText = true
		if tab.DisplayFilter == compare.DisplaySame {
			tab.DisplayFilter = compare.DisplayAll
		}
		if tab.TextEditorMode && tab.DiffViewState != nil {
			tab.DiffViewState.GoToHunk(next)
		}
		m.contentRev.Bump()
	case compare.SessionTextMerge:
		if tab.TextMerge == nil {
			return
		}
		var confs []int
		for _, ch := range tab.TextMerge.Chunks {
			if ch.Kind == compare.MergeChunkConflict {
				confs = append(confs, ch.Index)
			}
		}
		if len(confs) == 0 {
			return
		}
		cur := 0
		for i, id := range confs {
			if id == tab.ActiveConflict {
				cur = i
				break
			}
		}
		tab.revealMerge = true
		tab.ActiveConflict = confs[(cur+delta+len(confs))%len(confs)]
		m.contentRev.Bump()
	case compare.SessionHex:
		if tab.HexResult == nil || len(tab.HexResult.DiffRowIdxs) == 0 {
			return
		}
		bpl := max(1, tab.HexResult.BytesPerLine)
		curRow := int(tab.HexActiveOffset) / bpl
		target := tab.HexResult.DiffRowIdxs[0]
		if delta > 0 {
			for _, r := range tab.HexResult.DiffRowIdxs {
				if r > curRow {
					target = r
					break
				}
			}
		} else {
			target = tab.HexResult.DiffRowIdxs[len(tab.HexResult.DiffRowIdxs)-1]
			for i := len(tab.HexResult.DiffRowIdxs) - 1; i >= 0; i-- {
				if tab.HexResult.DiffRowIdxs[i] < curRow {
					target = tab.HexResult.DiffRowIdxs[i]
					break
				}
			}
		}
		tab.HexReveal = true
		if target < tab.HexResult.Stats.TotalRows && tab.HexResult.RowAt(target).LeftOffset >= 0 {
			tab.HexActiveOffset = tab.HexResult.RowAt(target).LeftOffset
		} else {
			tab.HexActiveOffset = int64(target * bpl)
		}
		m.contentRev.Bump()
	}
}

func (m *Module) NeedsUITick(_ time.Time, _ uint64) bool { return m.activeOps.Load() > 0 }
func (m *Module) OnTick(_ time.Time, _ int) {
	if t := m.activeTab(); t != nil && t.Loading {
		m.contentRev.Bump()
	}
}

func (m *Module) retryEdits() error {
	if m.writeOps.Load() > 0 {
		return errors.New(i18n.T("t_compare_working"))
	}
	for _, t := range m.ensureState().Tabs {
		if !t.dirty() {
			continue
		}
		if t.TextEditorMode {
			m.syncLiveEditorBack(t)
		}
		if t.Kind == compare.SessionTextMerge || t.DirtyOut || t.DirtyLeft && t.LeftPath == "" || t.DirtyRight && t.RightPath == "" {
			continue
		}
		if t.DirtyLeft || t.DirtyRight {
			m.saveSides(t, t.DirtyLeft, t.DirtyRight)
		}
	}
	if m.writeOps.Load() > 0 {
		return errors.New(i18n.T("t_compare_working"))
	}
	if m.HasUnsavedDrafts() {
		return errors.New(i18n.T("t_compare_unsaved_quit_reason"))
	}
	return nil
}
