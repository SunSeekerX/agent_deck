package ui

import (
	"fmt"
	"sort"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// editorTearOutEntry tracks a code editor tab popped out into an independent OS window
// sharing the live *editor.Buffer with the main workspace tab.
type editorTearOutEntry struct {
	Path    string
	Tab     *codeEditorTab
	State   *editor.State
	Handle  ui.Element
	Window  *mygo.Window
	Pinned  bool
	Closing bool
}

// TearOutEditorTab opens an independent floating editor window sharing tab.EditBuf
// so edits synchronize live between windows with full IntelliSense, Vim, and merge conflict support.
func (m *Module) TearOutEditorTab(tabPath string, pinned, atCursor bool) error {
	tab := m.findWorkspaceCodeTab(tabPath)
	if tab == nil || tab.EditBuf == nil {
		return fmt.Errorf("editor tab not available: %s", tabPath)
	}
	key := canonicalTabPathKey(tab.Path)
	if m.codeWS.EditorTearOuts == nil {
		m.codeWS.EditorTearOuts = map[string]*editorTearOutEntry{}
	}
	if existing := m.codeWS.EditorTearOuts[key]; existing != nil {
		if existing.Window != nil && !existing.Window.IsDestroyed() {
			existing.Window.Show()
			existing.Window.Focus()
		}
		return nil
	}

	diffBase := tab.OrigBuf
	if tab.GitHeadBuf != nil {
		diffBase = tab.GitHeadBuf
	}
	st := &editor.State{
		Buffer:   tab.EditBuf,
		DiffBase: diffBase,
		SoftWrap: tab.SoftWrap,
		ReadOnly: tab.ReadOnly || tab.TruncatedPreview,
	}
	if tab.State != nil {
		st.Indent = tab.State.Indent
		st.TabSize = tab.State.TabSize
	}
	m.configureCodeEditorState(tab, st, false)
	m.applyTabMergeConflictDecorations(tab, st)

	entry := &editorTearOutEntry{
		Path:   tab.Path,
		Tab:    tab,
		State:  st,
		Pinned: pinned,
	}
	m.codeWS.EditorTearOuts[key] = entry

	if m.disableDesktop() || m.isDemo() {
		m.editorRev.Bump()
		return nil
	}

	winTitle := i18n.Tf("t_codews_tearout_win_title", i18n.Args{"file": tab.Name})
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:       winTitle,
		Width:       1020,
		Height:      720,
		AlwaysOnTop: pinned,
		Content: ui.View(func() {
			m.renderEditorTearOutWindow(entry)
		}),
	})
	if atCursor {
		win.SetBounds(computeFloatingWindowBoundsAtCursor(1020, 720))
	}
	_ = uikit.SetWindowCornerPreference(win.NativeHandle(), uikit.WindowCornerRound)
	entry.Window = win

	win.OnFileDrop(func(ev *mygo.FileDropEvent) {
		if ev != nil && len(ev.Paths) > 0 {
			paths := append([]string(nil), ev.Paths...)
			m.updateUI(func() {
				m.HandleEditorDroppedPaths(paths, false)
			})
		}
	})
	win.OnClose(func(ev *mygo.CloseEvent) {
		if m.quitting || entry.Closing {
			return
		}
		ev.PreventDefault()
		m.DockEditorTearOutWindow(entry.Path)
	})
	win.Focus()
	m.editorRev.Bump()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.editor.tearout", "workspace", nil)
	return nil
}

// DockEditorTearOutWindow closes the popped-out editor window and focuses the tab in the main window.
func (m *Module) DockEditorTearOutWindow(tabPath string) {
	key := canonicalTabPathKey(tabPath)
	entry := m.codeWS.EditorTearOuts[key]
	if entry == nil {
		return
	}
	delete(m.codeWS.EditorTearOuts, key)
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Closing = true
		entry.Window.Destroy()
	}
	if entry.Tab != nil {
		m.ensureCodeEditorVisible()
		m.activateCodeTab(entry.Tab.Path)
	}
	if win := m.window(); win != nil && !win.IsDestroyed() {
		win.Show()
		win.Focus()
	}
	m.editorRev.Bump()
}

// closeEditorTearOutWindow silently destroys any floating tear-out window owned by tabPath when a tab is closed.
func (m *Module) closeEditorTearOutWindow(tabPath string) {
	key := canonicalTabPathKey(tabPath)
	if key == "" || len(m.codeWS.EditorTearOuts) == 0 {
		return
	}
	entry := m.codeWS.EditorTearOuts[key]
	if entry == nil {
		return
	}
	delete(m.codeWS.EditorTearOuts, key)
	entry.Closing = true
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Window.Destroy()
	}
}

// rekeyEditorTearOutWindow rebinds a tear-out window map key, path, and title after Save As or file rename.
func (m *Module) rekeyEditorTearOutWindow(oldPath, newPath string) {
	oldKey := canonicalTabPathKey(oldPath)
	newKey := canonicalTabPathKey(newPath)
	if oldKey == "" || newKey == "" || len(m.codeWS.EditorTearOuts) == 0 {
		return
	}
	entry := m.codeWS.EditorTearOuts[oldKey]
	if entry == nil {
		return
	}
	if oldKey != newKey {
		if dup := m.codeWS.EditorTearOuts[newKey]; dup != nil && dup != entry {
			dup.Closing = true
			if dup.Window != nil && !dup.Window.IsDestroyed() {
				dup.Window.Destroy()
			}
		}
		delete(m.codeWS.EditorTearOuts, oldKey)
		m.codeWS.EditorTearOuts[newKey] = entry
	}
	entry.Path = newPath
	if entry.Window != nil && !entry.Window.IsDestroyed() && entry.Tab != nil {
		entry.Window.SetTitle(i18n.Tf("t_codews_tearout_win_title", i18n.Args{"file": entry.Tab.Name}))
	}
}

// syncTearOutWindowForTab keeps an active floating tear-out window synchronized with tab's latest buffer,
// diff base, read-only flag, diagnostics, and merge conflict decorations after reload / encoding reopen / Save As.
func (m *Module) syncTearOutWindowForTab(tab *codeEditorTab) {
	if tab == nil || len(m.codeWS.EditorTearOuts) == 0 {
		return
	}
	entry := m.codeWS.EditorTearOuts[canonicalTabPathKey(tab.Path)]
	if entry == nil || entry.State == nil {
		return
	}
	entry.Tab = tab
	entry.Path = tab.Path
	if tab.EditBuf != nil {
		entry.State.Buffer = tab.EditBuf
	}
	diffBase := tab.OrigBuf
	if tab.GitHeadBuf != nil {
		diffBase = tab.GitHeadBuf
	}
	entry.State.DiffBase = diffBase
	entry.State.SoftWrap = tab.SoftWrap
	entry.State.ReadOnly = tab.ReadOnly || tab.TruncatedPreview
	m.configureCodeEditorState(tab, entry.State, false)
	m.applyTabMergeConflictDecorations(tab, entry.State)
	if tab.EditBuf != nil {
		entry.State.SetDiagnostics(tab.DiagVer, convertEditorDiagnostics(tab.Diagnostics))
	}
	entry.State.Refresh()
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Window.SetTitle(i18n.Tf("t_codews_tearout_win_title", i18n.Args{"file": tab.Name}))
	}
}

// ToggleEditorTearOutPinned toggles AlwaysOnTop for a popped-out editor window.
func (m *Module) ToggleEditorTearOutPinned(tabPath string) {
	key := canonicalTabPathKey(tabPath)
	entry := m.codeWS.EditorTearOuts[key]
	if entry == nil {
		return
	}
	entry.Pinned = !entry.Pinned
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Window.SetAlwaysOnTop(entry.Pinned)
	}
	m.editorRev.Bump()
}

func (m *Module) sortedEditorTearOutKeys() []string {
	if len(m.codeWS.EditorTearOuts) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m.codeWS.EditorTearOuts))
	for k := range m.codeWS.EditorTearOuts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (m *Module) closeAllEditorTearOutWindows() {
	for _, k := range m.sortedEditorTearOutKeys() {
		entry := m.codeWS.EditorTearOuts[k]
		if entry != nil {
			entry.Closing = true
			if entry.Window != nil && !entry.Window.IsDestroyed() {
				entry.Window.Destroy()
			}
		}
		delete(m.codeWS.EditorTearOuts, k)
	}
}

func (m *Module) renderEditorTearOutWindow(entry *editorTearOutEntry) {
	c := ui.Current()
	if entry == nil || entry.Tab == nil || entry.State == nil {
		return
	}
	palMemo := uikit.BindSecondaryWindowChrome(c, m.cfg, &m.editorRev)
	pInit := ui.Untrack(palMemo.Get)

	ui.Shortcut(ui.Cmd, ui.KeyS, uikit.Action(func() {
		if entry.Tab != nil {
			m.saveCodeTab(entry.Tab, false)
		}
	}))
	ui.Shortcut(ui.Shift|ui.Alt, ui.KeyF, uikit.Action(func() {
		if entry.Tab != nil {
			m.FormatCodeTab(entry.Tab)
		}
	}))
	ui.Shortcut(0, ui.KeyF2, uikit.Action(func() {
		if entry.Tab != nil && entry.State != nil {
			m.OpenLSPRenameModalForTab(entry.Tab, entry.State)
		}
	}))
	ui.Shortcut(ui.Cmd, ui.KeyPeriod, uikit.Action(func() {
		if entry.Tab != nil && entry.State != nil {
			m.OpenLSPCodeActionsModalForTab(entry.Tab, entry.State)
		}
	}))
	ui.Shortcut(ui.Shift, ui.KeyF12, uikit.Action(func() {
		if entry.Tab != nil && entry.State != nil {
			m.FindAllReferencesForTab(entry.Tab, entry.State)
		}
	}))

	// 必须追踪 entry.State.Version()（MyGo 中仅 State.Version 注册响应式依赖；EditBuf.Version 不注册追踪，#40），
	// 确保浮窗单独编辑时可靠触发脏状态点亮、诊断、冲突解析、LSP 同步、自动保存与草稿防抖。
	tearOutLastDirty := entry.Tab.modified()
	ui.Watch(func() uint64 {
		if entry.State != nil {
			_ = entry.State.Version()
		}
		if entry.Tab == nil || entry.Tab.EditBuf == nil {
			return 0
		}
		return entry.Tab.EditBuf.Version()
	}, func(ver, prev uint64) {
		if ver == 0 || ver == prev || entry.Tab == nil || entry.Tab.EditBuf == nil {
			return
		}
		nowDirty := entry.Tab.modified()
		if nowDirty != tearOutLastDirty {
			tearOutLastDirty = nowDirty
			m.syncTickNeedFlags()
			m.editorRev.Bump()
		}
		m.onCodeTabBufferEdited(entry.Tab, entry.State, ver)
	})

	// 接入独立浮窗失焦自动保存（#40）。
	winActive := c.WindowActive()
	wasWinActive := winActive.Peek()
	ui.Effect(func() {
		active := winActive.Get()
		if wasWinActive && !active && entry.Tab != nil {
			m.maybeAutoSaveTabOnFocusLoss(entry.Tab)
		}
		wasWinActive = active
	})

	ui.Column().Key("cws-ed-tearout-"+entry.Path).Style(
		style.Width(style.Fill), style.Height(style.Fill),
		style.Background(func() style.Color { return palMemo.Get().Canvas }),
	).Children(func() {
		ui.DynamicOn(func() struct {
			pal      uikit.Palette
			path     string
			name     string
			relPath  string
			untitled bool
			pinned   bool
		} {
			m.editorRev.Track()
			return struct {
				pal      uikit.Palette
				path     string
				name     string
				relPath  string
				untitled bool
				pinned   bool
			}{
				pal:      palMemo.Get(),
				path:     entry.Path,
				name:     entry.Tab.Name,
				relPath:  entry.Tab.RelPath,
				untitled: entry.Tab.Untitled,
				pinned:   entry.Pinned,
			}
		}, func(hdr struct {
			pal      uikit.Palette
			path     string
			name     string
			relPath  string
			untitled bool
			pinned   bool
		}) {
			p := hdr.pal
			ui.Row().Unselectable().Style(
				style.Height(36), style.NoShrink(true), style.Padding(0, 10), style.Gap(6),
				style.Background(p.Card), style.BorderColor(p.Divider), style.Align(style.Center),
				style.BorderWidth(0, 0, 1, 0),
			).DragWindow().Children(func() {
				uikit.RenderFileIcon(p, m.effectiveFileIconPack(), hdr.name, 14)
				ui.Text(func() string {
					m.editorRev.Track()
					if entry.Tab != nil && entry.Tab.modified() {
						return entry.Tab.Name + " ●"
					}
					return hdr.name
				}).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

				ui.Text(hdr.relPath).Style(
					style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted),
					style.Grow(1), style.MinWidth(0), style.SingleLine(true),
				).Direction(ui.LeftToRight)

				uikit.RenderPillButton(p, "cws-eto-save-"+hdr.path, uikit.IconSave, i18n.T("t_common_save"), false, func() {
					if entry.Tab != nil {
						m.saveCodeTab(entry.Tab, false)
					}
				})
				if !hdr.untitled {
					uikit.RenderPillButton(p, "cws-eto-lh-"+hdr.path, uikit.IconHistory, i18n.T("t_codews_lh_title"), false, func() {
						m.OpenLocalHistoryModal(entry.Path)
					})
				}
				pinLbl := i18n.T("t_term_tearout_pin")
				if hdr.pinned {
					pinLbl = i18n.T("t_term_tearout_pinned")
				}
				uikit.RenderPillButton(p, "cws-eto-pin-"+hdr.path, uikit.IconPin, pinLbl, hdr.pinned, func() {
					m.ToggleEditorTearOutPinned(entry.Path)
				})
				uikit.RenderPrimaryAction(p, "cws-eto-dock-"+hdr.path, uikit.IconMonitor, i18n.T("t_codews_tearout_dock_back"), func() {
					m.DockEditorTearOutWindow(entry.Path)
				})
			})
		})

		m.renderTabMergeConflictBanner(pInit, entry.Tab)
		ui.DynamicOn(func() struct {
			buf      *editor.Buffer
			readOnly bool
			path     string
		} {
			m.editorRev.Track()
			var buf *editor.Buffer
			if entry.State != nil {
				buf = entry.State.Buffer
			}
			ro := false
			if entry.Tab != nil {
				ro = entry.Tab.ReadOnly || entry.Tab.TruncatedPreview
			}
			return struct {
				buf      *editor.Buffer
				readOnly bool
				path     string
			}{buf: buf, readOnly: ro, path: entry.Path}
		}, func(ek struct {
			buf      *editor.Buffer
			readOnly bool
			path     string
		}) {
			uikit.RenderEditorWithMinimap(entry.State, pInit, uikit.EditorMinimapOptions{
				Key:                 fmt.Sprintf("cws-eto-ed-%s-%p", ek.path, ek.buf),
				EditorRef:           &entry.Handle,
				SkipAutoGlobalPrefs: true,
				OnFocusChange: func(focused bool) {
					if !focused && entry.Tab != nil {
						m.maybeAutoSaveTabOnFocusLoss(entry.Tab)
					}
				},
				CustomOnInput: func(ev editor.InputEvent) bool {
					return m.handleCodeEditorCustomInput(entry.Tab, entry.State, ev)
				},
			})
		})
	})
}
