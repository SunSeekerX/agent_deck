package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func (m *Module) renderCodeWorkspaceSidebar(p uikit.Palette) {
	type wsSwitcherSig struct {
		name, file, loadErr, corruptPath string
		folders, managed, recent         int
		sortMode                         codews.FolderSortMode
		blocked, corrupt                 bool
		iconPack                         uikit.FileIconPackID
		runTerms                         int
		locale                           string
	}
	ui.DynamicOn(func() wsSwitcherSig {
		m.sidebarRev.Track()
		_ = m.termRev.Get()
		runTerms := 0
		for _, s := range m.term.Sessions {
			if s != nil && s.hasRunningPane() {
				runTerms++
			}
		}
		return wsSwitcherSig{
			name:        m.activeWorkspaceDisplayName(),
			file:        strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile),
			loadErr:     m.codeWS.ActiveFileLoadErr,
			corruptPath: m.codeWS.ActiveCorruptPath,
			folders:     len(m.codeWS.Data.Folders),
			managed:     len(m.codeWS.ManagedWorkspaces),
			recent:      len(m.codeWS.Data.RecentWorkspaces),
			sortMode:    m.codeWS.Data.FolderSortMode,
			blocked:     m.workspaceChangesBlocked(),
			corrupt:     m.codeWS.ActiveFileCorrupt,
			iconPack:    m.effectiveFileIconPack(),
			runTerms:    runTerms,
			locale:      i18n.Active(),
		}
	}, func(_ wsSwitcherSig) {
		m.renderWorkspaceSwitcherBar(p)
	})

	filterSig := uikit.BindString(&m.codeWS.TreeFilter, func(string) {
		m.sidebarRev.Bump()
	})
	ui.Row().Style(mygostyle.Padding(6, 8, 6, 8), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
		ui.Row().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Height(27), mygostyle.Padding(0, 8), mygostyle.Gap(5), mygostyle.Radius(7), mygostyle.Background(p.Input), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border), mygostyle.Align(mygostyle.Center)).Children(func() {
			ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))

			ui.TextInputBase(filterSig).
				Placeholder(i18n.T("t_codews_filter_placeholder")).Key("cws-tree-filter").
				Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.FontSize(p.FS(11.5)), mygostyle.TextColor(p.Text)).
				Label(i18n.T("t_codews_filter_aria"))

			ui.Show(func() bool { return filterSig.Get() != "" }, func() {
				clr := ui.ButtonBase().Key("cws-tree-filter-clr").Style(uikit.SizeAttr(16, 16), mygostyle.Radius(99), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer)).Label(i18n.T("t_common_clear"))
				clr.Children(func() {
					ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.TextMuted))
				})
				clr.OnClick(m.sidebarRev.Action(func() {
					m.codeWS.TreeFilter = ""
					filterSig.Set("")
				}))
			})
		})

		ui.Show(func() bool {
			m.sidebarRev.Track()
			return len(m.codeWS.Data.ExpandedDirs) > 0 || len(m.codeWS.ExpandedFolderTerms) > 0 || len(m.codeWS.ExpandedDirTerms) > 0
		}, func() {
			colBtn := ui.ButtonBase().Key("cws-tree-collapse-all").Style(
				mygostyle.Height(27), mygostyle.Padding(0, 7), mygostyle.Radius(7),
				mygostyle.Align(mygostyle.Center), mygostyle.Gap(3), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
				mygostyle.Background(p.NavHoverBg),
				mygostyle.Hover(mygostyle.Background(p.NavActiveBg)),
			).Label(i18n.T("t_codews_tree_collapse_all"))
			colBtn.Children(func() {
				ui.Icon(uikit.IconArrowUp).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.NavTextSecondary), mygostyle.NoShrink(true))
				ui.Text(i18n.T("t_codews_tree_collapse_short")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.NavTextSecondary), mygostyle.SingleLine(true))
			})
			colBtn.OnClick(uikit.Action(func() {
				m.CollapseAllWorkspaceDirs()
			}))
		})
	})

	// Compact explorer action strip: New File / New Folder / Reveal Active File / Refresh
	m.codeWS.treeSelectionCount = ui.NewSignal(len(m.codeWS.treeSelection.keys))
	ui.Show(func() bool { return m.codeWS.treeSelectionCount.Get() > 1 }, func() {
		ui.Row().Unselectable().Style(mygostyle.Padding(0, 8, 4, 8), mygostyle.Gap(4), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
			renderTreeMiniBtn := func(key string, icon *ui.SVG, label string, onTap func()) {
				b := ui.ButtonBase().Key(key).Style(
					mygostyle.Height(22), mygostyle.Padding(0, 6), mygostyle.Radius(5),
					mygostyle.Align(mygostyle.Center), mygostyle.Gap(3), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
					mygostyle.Background(p.NavHoverBg.Alpha(0.75)),
					mygostyle.Hover(mygostyle.Background(p.NavActiveBg)), uikit.ControlMotion,
				).Label(label)
				b.Children(func() {
					if icon != nil {
						ui.Icon(icon).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.NavTextSecondary), mygostyle.NoShrink(true))
					}
					ui.Text(label).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.NavTextSecondary), mygostyle.SingleLine(true))
				})
				b.OnClick(uikit.Action(onTap))
			}
			ui.DynamicOn(m.codeWS.treeSelectionCount.Get, func(count int) {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_common_selected_count", i18n.Args{"count": count}))
				renderTreeMiniBtn("cws-tree-copy", uikit.IconCopy, i18n.T("t_common_copy"), func() {
					m.copySelectedTreeItems(false)
					m.focusSidebarTree()
				})
				renderTreeMiniBtn("cws-tree-cancel", nil, i18n.T("t_common_cancel"), func() {
					m.collapseTreeSelection()
				})
			})
		})
	})

	fileDragOver := ui.NewSignal(false)
	dropContainer := ui.Column().Key("cws-tree-dropzone").Unselectable().TabStop(false).FocusRing(false).Style(
		mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Width(mygostyle.Fill),
		mygostyle.Background(func() mygostyle.Color {
			if fileDragOver.Get() {
				return p.NavActiveBg.Alpha(0.65)
			}
			return mygostyle.Transparent
		}),
		mygostyle.BorderWidth(func() float32 {
			if fileDragOver.Get() {
				return 1.5
			}
			return 0
		}),
		mygostyle.BorderColor(func() mygostyle.Color {
			if fileDragOver.Get() {
				return p.Accent
			}
			return mygostyle.Transparent
		}),
	)
	m.codeWS.TreeContainerHandle = dropContainer
	dropContainer.OnFileDragOver(fileDragOver.Set)
	dropContainer.OnFileDrop(func(dropped []string) {
		fileDragOver.Set(false)
		if len(dropped) > 0 {
			uikit.Action(func() {
				m.HandleWorkspaceSidebarDroppedPaths(dropped)
			})()
		}
	})
	dropContainer.OnKey(func(ev ui.KeyEvent) bool {
		if ui.Untrack(ui.Current().FocusTakesText) {
			return false
		}
		if (ev.Key == ui.KeyUp || ev.Key == ui.KeyDown) && (ev.Mods == 0 || ev.Mods == ui.Shift) {
			delta := 1
			if ev.Key == ui.KeyUp {
				delta = -1
			}
			return m.stepSidebarTreeSelection(delta, ev.Mods)
		}
		if ev.Key == ui.KeyA && (ev.Mods == ui.Cmd || ev.Mods == ui.Ctrl) {
			return m.selectTreeSiblings()
		}
		if ev.Mods == 0 {
			switch ev.Key {
			case ui.KeyEscape:
				return m.collapseTreeSelection()
			case ui.KeyRight:
				handled := false
				uikit.Action(func() {
					handled = m.handleSidebarTreeHorizontalKey(true)
				})()
				return handled
			case ui.KeyLeft:
				handled := false
				uikit.Action(func() {
					handled = m.handleSidebarTreeHorizontalKey(false)
				})()
				return handled
			case ui.KeyF2:
				if len(m.codeWS.treeSelection.keys) > 1 {
					return true
				}
				if sel := strings.TrimSpace(m.codeWS.TreeSelectedPath); sel != "" && m.pathBelongsToWorkspaceFolders(filepath.Clean(sel)) {
					if rf := m.workspaceRootFolderByPath(sel); rf != nil {
						if !m.workspaceChangesBlocked() {
							rfID := rf.ID
							uikit.Action(func() {
								m.OpenRenameWorkspaceFolderModal(rfID)
							})()
						}
						return true
					}
					uikit.Action(func() {
						m.OpenTreeRenameModal(sel, m.codeWS.TreeSelectedIsDir)
					})()
					return true
				}
			case ui.KeyDelete:
				if len(m.codeWS.treeSelection.keys) > 1 {
					uikit.Action(m.confirmDeleteTreeSelection)()
					return true
				}
				if sel := strings.TrimSpace(m.codeWS.TreeSelectedPath); sel != "" && m.pathBelongsToWorkspaceFolders(filepath.Clean(sel)) {
					// 严禁按 Delete 键误删工作区根项目目录本身
					if m.workspaceRootFolderByPath(sel) != nil {
						return false
					}
					uikit.Action(func() {
						m.ConfirmDeleteTreeEntry(sel, m.codeWS.TreeSelectedIsDir)
					})()
					return true
				}
			case ui.KeyEnter:
				handled := false
				uikit.Action(func() {
					handled = m.activateSelectedTreeRow()
				})()
				return handled
			}
		}
		if (ev.Mods == ui.Cmd || ev.Mods == ui.Ctrl) && ev.Key == ui.KeyC {
			if len(m.codeWS.treeSelection.keys) > 1 {
				m.copySelectedTreeItems(false)
				return true
			}
			if _, sel, ok := m.selectedTreeEntryForCopy(); ok {
				uikit.Action(func() { m.CopyTreeEntryToInternalClipboard(sel) })()
				return true
			}
		}
		if ev.Mods == ui.Shift|ui.Alt && ev.Key == ui.KeyC {
			if len(m.codeWS.treeSelection.keys) > 1 {
				m.copySelectedTreePaths(false)
				return true
			}
			if root, sel, ok := m.selectedTreeEntryForCopy(); ok {
				uikit.Action(func() { m.CopyTreeEntryPath(root, sel, false) })()
				return true
			}
		}
		if (ev.Mods == ui.Cmd|ui.Shift|ui.Alt || ev.Mods == ui.Ctrl|ui.Shift|ui.Alt) && ev.Key == ui.KeyC {
			if len(m.codeWS.treeSelection.keys) > 1 {
				m.copySelectedTreePaths(true)
				return true
			}
			if root, sel, ok := m.selectedTreeEntryForCopy(); ok {
				uikit.Action(func() { m.CopyTreeEntryPath(root, sel, true) })()
				return true
			}
		}
		if (ev.Mods == ui.Cmd || ev.Mods == ui.Ctrl) && ev.Key == ui.KeyX {
			if len(m.codeWS.treeSelection.keys) > 1 {
				m.copySelectedTreeItems(true)
				return true
			}
			if sel := strings.TrimSpace(m.codeWS.TreeSelectedPath); sel != "" && m.pathBelongsToWorkspaceFolders(filepath.Clean(sel)) {
				// 工作区根项目目录不支持剪切移动
				if m.workspaceRootFolderByPath(sel) != nil {
					return false
				}
				uikit.Action(func() { m.CutTreeEntryToInternalClipboard(sel) })()
				return true
			}
		}
		if ((ev.Mods == ui.Cmd || ev.Mods == ui.Ctrl) && ev.Key == ui.KeyV) || (ev.Mods == ui.Shift && ev.Key == ui.KeyInsert) {
			targetDir := m.selectedTreePasteTargetDir()
			if targetDir == "" {
				return false
			}
			curCtx := ui.Current()
			handled := false
			uikit.Action(func() {
				handled = m.handleSidebarTreePaste(curCtx, targetDir)
			})()
			return handled
		}
		return false
	})

	dropContainer.ContextMenu(func(menu *ui.Menu) {
		if targetDir := m.selectedTreePasteTargetDir(); targetDir != "" {
			menu.Item(i18n.T("t_codews_menu_new_file")).Icon(uikit.MenuIconForSVG(uikit.IconFilePlus)).OnClick(uikit.Action(func() {
				m.OpenTreeNewFileModal(targetDir)
			}))
			menu.Item(i18n.T("t_codews_menu_new_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).OnClick(uikit.Action(func() {
				m.OpenTreeNewFolderModal(targetDir)
			}))
			m.appendTreePasteMenuItems(menu, targetDir)
			menu.Separator()
		}
		menu.Item(i18n.T("t_codews_btn_add_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).Disabled(m.workspaceChangesBlocked()).OnClick(uikit.Action(func() {
			m.BrowseAndAddWorkspaceFolderAsync()
		}))
		menu.Item(i18n.T("t_codews_ssh_mount_title")).Icon(uikit.MenuIconForSVG(uikit.IconGlobe)).Disabled(m.workspaceChangesBlocked()).OnClick(uikit.Action(func() {
			m.OpenMountRemoteSSHModal()
		}))
		menu.Item(i18n.T("t_codews_btn_import_ws")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Disabled(m.workspaceChangesBlocked()).OnClick(uikit.Action(func() {
			m.OpenWorkspaceImportModal()
		}))
		menu.Separator()
		menu.Item(i18n.T("t_codews_tree_collapse_all")).Icon(uikit.MenuIconForSVG(uikit.IconArrowUp)).OnClick(uikit.Action(func() {
			m.CollapseAllWorkspaceDirs()
		}))
		menu.Item(i18n.T("t_common_refresh")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
			m.RefreshCodeWorkspaceTree()
		}))
		menu.Item(i18n.T("t_codews_btn_show_hidden")).Icon(uikit.MenuIconForSVG(uikit.IconEye)).Checked(m.codeWS.Data.ShowHiddenFiles).OnClick(uikit.Action(func() {
			m.ToggleWorkspaceShowHiddenFiles()
		}))
		menu.Item(i18n.T("t_codews_btn_show_git_dir")).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).Checked(m.codeWS.Data.ShowHiddenFiles && m.codeWS.Data.ShowGitDir).OnClick(uikit.Action(func() {
			m.ToggleWorkspaceShowGitDir()
		}))
		menu.Separator()
		menu.Item(i18n.T("t_codews_tree_compact_folders")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Checked(!m.codeWS.Data.DisableCompactFolders).OnClick(uikit.Action(func() {
			m.codeWS.Data.DisableCompactFolders = !m.codeWS.Data.DisableCompactFolders
			m.codeWS.TreeRevision++
			m.saveCodeWorkspaceAsync()
			m.sidebarRev.Bump()
		}))
		menu.Item(i18n.T("t_codews_tree_auto_reveal")).Icon(uikit.MenuIconForSVG(uikit.IconFocus)).Checked(!m.codeWS.Data.DisableAutoReveal).OnClick(uikit.Action(func() {
			m.codeWS.Data.DisableAutoReveal = !m.codeWS.Data.DisableAutoReveal
			m.saveCodeWorkspaceAsync()
			m.sidebarRev.Bump()
		}))
	})

	folders := m.sortedCodeFolders()
	// 初始快照聚合，后续由 renderVirtualizedWorkspaceTree 响应式刷新
	folderTermsMap, folderRunMap, dirTermsMap, dirRunMap := m.aggregateSidebarDirSessions(folders)

	dropContainer.Children(func() {
		ui.Show(fileDragOver.Get, func() {
			ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Padding(7, 10), mygostyle.Gap(6), mygostyle.Background(p.AccentSoft), mygostyle.BorderColor(p.AccentBorder), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Icon(uikit.IconUpload).Style(uikit.SizeAttr(13, 13), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
				ui.Text(i18n.T("t_codews_drop_folders_hint")).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Accent), mygostyle.Grow(1), mygostyle.SingleLine(true))
			})
		})

		m.renderVirtualizedWorkspaceTree(p, folders, folderTermsMap, folderRunMap, dirTermsMap, dirRunMap)
	})

	m.renderSidebarOrchestrationTasks(p)
}

func (m *Module) renderWorkspaceSwitcherBar(p uikit.Palette) {
	wsName := m.activeWorkspaceDisplayName()
	wsFile := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)

	ui.Row().Unselectable().Style(
		mygostyle.Height(34), mygostyle.Padding(0, 8), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center),
		mygostyle.NoShrink(true), mygostyle.Overflow(mygostyle.Clip),
		mygostyle.BorderColor(p.NavDivider), mygostyle.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		btn := ui.ButtonBase().Key("cws-ws-switcher").Disabled(m.workspaceChangesBlocked()).Style(
			mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Height(24), mygostyle.Padding(0, 7),
			mygostyle.Radius(6), mygostyle.Justify(mygostyle.Start), mygostyle.Align(mygostyle.Center),
			mygostyle.Gap(5), mygostyle.Cursor(mygostyle.CursorPointer),
			mygostyle.Background(p.NavActiveBg.Alpha(0.75)), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.NavDivider),
			mygostyle.Hover(mygostyle.Background(p.NavActiveBg), mygostyle.BorderColor(p.NavActiveBorder)),
		).Label(wsName)
		btn.Children(func() {
			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.NavActiveAccent), mygostyle.NoShrink(true))
			ui.Text(wsName).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.NavText), mygostyle.Grow(1), mygostyle.SingleLine(true))
			ui.Textf("%d", len(m.codeWS.Data.Folders)).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.NavTextMuted), mygostyle.NoShrink(true))
			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.NavTextMuted), mygostyle.NoShrink(true))
		})

		btn.Menu(func(menu *ui.Menu) {
			seen := map[string]bool{}
			if len(m.codeWS.ManagedWorkspaces) > 0 {
				for _, ws := range m.codeWS.ManagedWorkspaces {
					wsCopy := ws
					seen[codews.PathKey(wsCopy.Path)] = true
					isCur := wsFile != "" && equalPath(wsFile, wsCopy.Path)
					lbl := fmt.Sprintf("%s (%d)", wsCopy.Name, wsCopy.FolderCount)
					it := menu.Item(lbl).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Checked(isCur)
					if runCnt := m.runningTermCountForWorkspacePath(wsCopy.Path); runCnt > 0 {
						it.Trailing(i18n.Tf("t_codews_ws_running_terms_badge", i18n.Args{"count": runCnt}))
					}
					it.OnClick(uikit.Action(func() {
						m.SwitchWorkspaceFileAsync(wsCopy.Path)
					}))
				}
			}

			var extRecent []string
			for _, rp := range m.codeWS.Data.RecentWorkspaces {
				norm := codews.PathKey(rp)
				if seen[norm] {
					continue
				}
				seen[norm] = true
				extRecent = append(extRecent, rp)
			}
			if len(extRecent) > 0 {
				if len(m.codeWS.ManagedWorkspaces) > 0 {
					menu.Separator()
				}
				for _, rp := range extRecent {
					rpCopy := rp
					isCur := wsFile != "" && equalPath(wsFile, rpCopy)
					lbl := filepath.Base(rpCopy)
					it := menu.Item(lbl).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).Checked(isCur)
					if runCnt := m.runningTermCountForWorkspacePath(rpCopy); runCnt > 0 {
						it.Trailing(i18n.Tf("t_codews_ws_running_terms_badge", i18n.Args{"count": runCnt}))
					}
					it.OnClick(uikit.Action(func() {
						m.SwitchWorkspaceFileAsync(rpCopy)
					}))
				}
			}

			if len(m.codeWS.ManagedWorkspaces) > 0 || len(extRecent) > 0 {
				menu.Separator()
			}
			menu.Item(i18n.T("t_codews_btn_add_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).Disabled(m.workspaceChangesBlocked()).OnClick(uikit.Action(func() {
				m.BrowseAndAddWorkspaceFolderAsync()
			}))
			menu.Item(i18n.T("t_codews_menu_new_ws")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
				m.OpenCreateWorkspaceModal()
			}))
			menu.Item(i18n.T("t_codews_menu_open_ws_file")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
				m.OpenWorkspaceFileDialogAsync()
			}))
			menu.Item(i18n.T("t_codews_menu_import_ws_dialog")).Icon(uikit.MenuIconForSVG(uikit.IconDownload)).OnClick(uikit.Action(func() {
				m.OpenWorkspaceImportModal()
			}))
			menu.Separator()
			menu.Item(i18n.T("t_codews_menu_save_ws_as")).Icon(uikit.MenuIconForSVG(uikit.IconSave)).OnClick(uikit.Action(func() {
				m.SaveWorkspaceAsDialogAsync()
			}))
			menu.Item(i18n.T("t_codews_menu_export_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
				m.ExportVSCodeWorkspaceDialogAsync()
			}))
			if wsFile != "" {
				menu.Item(i18n.T("t_codews_menu_reveal_ws_file")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.Action(func() {
					_ = registry.OpenInExplorer(wsFile)
				}))
			}
			menu.Separator()
			if tab := m.activeCodeTab(); tab != nil {
				tabPath := tab.Path
				menu.Item(i18n.T("t_codews_tree_btn_locate_short")).Icon(uikit.MenuIconForSVG(uikit.IconFocus)).OnClick(uikit.Action(func() {
					m.revealPathInSidebarTree(tabPath)
				}))
			}
			menu.Item(i18n.T("t_common_refresh")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
				m.RefreshCodeWorkspaceTree()
			}))
			packName := "Material"
			nextPack := uikit.FileIconPackCatppuccin
			if m.effectiveFileIconPack() == uikit.FileIconPackCatppuccin {
				packName = "Catppuccin"
				nextPack = uikit.FileIconPackMaterial
			}
			menu.Item(i18n.Tf("t_codews_icon_pack_btn", i18n.Args{"pack": packName})).Icon(uikit.MenuIconForSVG(uikit.IconPalette)).OnClick(uikit.Action(func() {
				m.updateConfig(func(cfg *appcfg.Config) {
					cfg.FileIconTheme = string(nextPack)
				})
				m.saveAppConfigAsync()
				m.trackFeature(telemetry.CategorySwitch, "settings.file_icon_theme", "workspace", map[string]string{"pack": string(nextPack)})
			}))
		})

		m.renderWorkspaceSortMenuButton(p)
	})

	if m.codeWS.ActiveFileCorrupt {
		ui.Column().Key("cws-corrupt-banner").Unselectable().Style(mygostyle.Padding(6, 8), mygostyle.Gap(5), mygostyle.Background(p.DangerSoft), mygostyle.BorderColor(p.Danger.Alpha(0.35)), mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Row().Style(mygostyle.Gap(5), mygostyle.Align(mygostyle.Center)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.Danger), mygostyle.NoShrink(true))
				ui.Text(i18n.T("t_codews_corrupt_banner_title")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Danger), mygostyle.Grow(1), mygostyle.SingleLine(true))
			})
			if m.codeWS.ActiveFileLoadErr != "" {
				ui.Text(m.codeWS.ActiveFileLoadErr).Style(mygostyle.FontSize(p.FS(10)), mygostyle.TextColor(p.TextSecondary), mygostyle.SingleLine(true))
			}
			ui.Row().Style(mygostyle.Gap(5), mygostyle.Wrap(true)).Children(func() {
				uikit.RenderPillButton(p, "cws-corrupt-reload", uikit.IconRefresh, i18n.T("t_codews_btn_reload_file"), false, func() {
					m.RefreshCodeWorkspaceTree()
				})
				if m.codeWS.ActiveCorruptPath != "" {
					uikit.RenderPillButton(p, "cws-corrupt-reveal", uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false, func() {
						_ = registry.OpenInExplorer(m.codeWS.ActiveCorruptPath)
					})
				}
			})
		})
	}
}

func (m *Module) renderWorkspaceSortMenuButton(p uikit.Palette) {
	curMode := m.codeWS.Data.FolderSortMode
	active := curMode != codews.FolderSortManual
	bgCol := mygostyle.Transparent
	borderCol := p.NavDivider
	hoverAttr := mygostyle.Hover(mygostyle.Background(p.NavHoverBg))
	if active {
		bgCol = p.AccentSoft
		borderCol = p.AccentBorder
		hoverAttr = mygostyle.Hover(mygostyle.Background(p.AccentSoft))
	}
	btn := ui.ButtonBase().Key("cws-sort-btn").Disabled(m.workspaceChangesBlocked()).Style(
		mygostyle.Height(28), mygostyle.Padding(0, 8), mygostyle.Radius(7),
		mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
		mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
	).Label(i18n.T("t_codews_btn_sort"))
	fg := p.NavTextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(fg), mygostyle.NoShrink(true))
		ui.Text(i18n.T("t_codews_btn_sort")).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(fg), mygostyle.SingleLine(true))
	})
	btn.Menu(func(menu *ui.Menu) {
		modes := []struct {
			mode codews.FolderSortMode
			icon *ui.SVG
		}{
			{codews.FolderSortManual, uikit.IconSliders},
			{codews.FolderSortNameAsc, uikit.IconSortAsc},
			{codews.FolderSortNameDesc, uikit.IconSortDesc},
			{codews.FolderSortRecent, uikit.IconHistory},
			{codews.FolderSortPath, uikit.IconFolder},
		}
		for _, item := range modes {
			modeCopy := item.mode
			menu.Item(m.folderSortModeLabel(modeCopy)).Icon(uikit.MenuIconForSVG(item.icon)).Radio(curMode == modeCopy).OnClick(uikit.Action(func() {
				m.SetWorkspaceFolderSortMode(modeCopy)
			}))
		}
		menu.Separator()
		menu.Item(i18n.T("t_codews_sort_apply_name_asc")).Icon(uikit.MenuIconForSVG(uikit.IconSortAsc)).OnClick(uikit.Action(func() {
			m.ApplyPermanentWorkspaceFolderSort(codews.FolderSortNameAsc)
		}))
		menu.Item(i18n.T("t_codews_sort_apply_name_desc")).Icon(uikit.MenuIconForSVG(uikit.IconSortDesc)).OnClick(uikit.Action(func() {
			m.ApplyPermanentWorkspaceFolderSort(codews.FolderSortNameDesc)
		}))
	})
}

func (m *Module) appendWorkspaceDirDockMenus(menu *ui.Menu, p uikit.Palette, folderID, targetDir string) {
	dk := m.codeWS.Data.Dock
	topDefLbl := i18n.Tf("t_codews_menu_open_default_fmt", i18n.Args{"preset": m.dockPresetSummary(dk.TopDefault)})
	btmDefLbl := i18n.Tf("t_codews_menu_open_default_fmt", i18n.Args{"preset": m.dockPresetSummary(dk.BottomDefault)})

	menu.Submenu(i18n.T("t_codews_menu_open_top_dock"), func(sub *ui.Menu) {
		sub.Item(topDefLbl).Icon(uikit.MenuIconForOS(m.dockPresetOSFamily(dk.TopDefault))).OnClick(uikit.Action(func() {
			m.LaunchDockTerminalInDir(folderID, targetDir, "top", "", "")
		}))
		sub.Separator()
		m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
			m.LaunchDockTerminalInDir(folderID, targetDir, "top", agentID, target)
		})
	}).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).IconColor(p.Accent)

	menu.Submenu(i18n.T("t_codews_menu_open_bottom_dock"), func(sub *ui.Menu) {
		sub.Item(btmDefLbl).Icon(uikit.MenuIconForOS(m.dockPresetOSFamily(dk.BottomDefault))).OnClick(uikit.Action(func() {
			m.LaunchDockTerminalInDir(folderID, targetDir, "bottom", "", "")
		}))
		sub.Separator()
		m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
			m.LaunchDockTerminalInDir(folderID, targetDir, "bottom", agentID, target)
		})
	}).Icon(uikit.MenuIconForSVG(uikit.IconBottomPanel)).IconColor(p.Cyan)
}

func workspaceLayoutMeta(mode codews.LayoutMode) (labelKey string, icon *ui.SVG) {
	switch mode {
	case codews.LayoutBento:
		return "t_codews_layout_bento", uikit.IconGrid
	case codews.LayoutCanvas:
		return "t_codews_layout_canvas", uikit.IconLayers
	case codews.LayoutStrip:
		return "t_codews_layout_strip", uikit.IconSplitH
	case codews.LayoutStage:
		return "t_codews_layout_stage", uikit.IconFocus
	case codews.LayoutMatrix:
		return "t_codews_layout_matrix", uikit.IconMonitor
	case codews.LayoutDock:
		return "t_codews_layout_dock", uikit.IconBottomPanel
	case codews.LayoutSplitH:
		return "t_codews_layout_split_h", uikit.IconSplitH
	case codews.LayoutSplitV:
		return "t_codews_layout_split_v", uikit.IconSplitV
	case codews.LayoutCodeOnly:
		return "t_codews_layout_code_only", uikit.IconCode
	case codews.LayoutTermOnly:
		return "t_codews_layout_term_only", uikit.IconTerminal
	default:
		return "t_codews_layout_dock", uikit.IconBottomPanel
	}
}

func (m *Module) aggregateSidebarFolderSessions(folders []codews.WorkspaceFolder) (map[string][]*embeddedTermSession, map[string]int) {
	folderTermsMap := make(map[string][]*embeddedTermSession, len(folders))
	folderRunMap := make(map[string]int, len(folders))
	if len(m.term.Sessions) == 0 || len(folders) == 0 {
		return folderTermsMap, folderRunMap
	}
	idx := m.ensureFolderIndex()
	for _, s := range m.term.Sessions {
		if s == nil || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		ownerSess := m.workspaceCardHostSession(s)
		ownerID := m.ownerFolderIDForSessionWithIndex(idx, ownerSess)
		if ownerID == "" {
			continue
		}
		folderTermsMap[ownerID] = append(folderTermsMap[ownerID], s)
		if s.hasRunningPane() {
			folderRunMap[ownerID]++
		}
	}
	return folderTermsMap, folderRunMap
}

func renderCompactTopBarPill(p uikit.Palette, key string, icon *ui.SVG, label string, active bool, maxTextW float32, onClick ...func()) ui.Element {
	bgCol := p.Canvas
	borderCol := p.Border
	hoverAttr := mygostyle.Hover(mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.BorderStrong))
	if active {
		bgCol = p.AccentSoft
		borderCol = p.AccentBorder
		hoverAttr = mygostyle.Hover(mygostyle.Background(p.AccentSoft), mygostyle.BorderColor(p.AccentBorder))
	}
	btn := ui.ButtonBase().Key(key).Style(
		mygostyle.Height(24), mygostyle.Padding(0, 6), mygostyle.Radius(6),
		mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
		mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
	).Label(label)
	btn.Children(func() {
		fg := p.TextSecondary
		icoCol := p.TextSecondary
		if active {
			fg = p.Accent
			icoCol = p.Accent
		}

		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(11.5, 11.5), mygostyle.TextColor(icoCol), mygostyle.NoShrink(true))
		}

		txtAttrs := []mygostyle.Attr{
			mygostyle.FontSize(p.FS(11)),
			mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
			mygostyle.TextColor(fg),
			mygostyle.SingleLine(true),
		}
		if maxTextW > 0 {
			txtAttrs = append(txtAttrs, mygostyle.MaxWidth(maxTextW))
		}
		ui.Text(label).Style(txtAttrs...)
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

func (m *Module) renderWorkspaceLayoutMenuButton(p uikit.Palette, compact, ultraCompact bool) {
	cur := m.codeWS.Data.LayoutMode
	lblKey, ico := workspaceLayoutMeta(cur)
	lbl := i18n.T(lblKey)

	padAttr := mygostyle.Padding(0, 8)
	gapAttr := mygostyle.Gap(5)
	if compact {
		padAttr = mygostyle.Padding(0, 6)
		gapAttr = mygostyle.Gap(4)
	}
	btn := ui.ButtonBase().Key("cws-layout-picker").Style(
		mygostyle.Height(24), mygostyle.Radius(6), mygostyle.Align(mygostyle.Center),
		mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
		padAttr, gapAttr,
		mygostyle.Background(p.Canvas), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border),
		mygostyle.Hover(mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.BorderStrong)),
	).Label(lbl)
	btn.Children(func() {
		ui.Icon(ico).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))

		txtAttrs := []mygostyle.Attr{
			mygostyle.FontSize(p.FS(11)),
			mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
			mygostyle.TextColor(p.Text),
			mygostyle.SingleLine(true),
		}
		if ultraCompact {
			txtAttrs = append(txtAttrs, mygostyle.MaxWidth(54))
		} else if compact {
			txtAttrs = append(txtAttrs, mygostyle.MaxWidth(66))
		}
		ui.Text(lbl).Style(txtAttrs...)

		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
	})
	btn.Menu(func(menu *ui.Menu) {
		spatial := []codews.LayoutMode{
			codews.LayoutDock,
			codews.LayoutCanvas,
			codews.LayoutBento,
			codews.LayoutStrip,
			codews.LayoutStage,
			codews.LayoutMatrix,
		}
		for _, mode := range spatial {
			mCopy := mode
			lk, ic := workspaceLayoutMeta(mCopy)
			menu.Item(i18n.T(lk)).Icon(uikit.MenuIconForSVG(ic)).Radio(cur == mCopy).OnClick(uikit.Action(func() {
				m.setWorkspaceLayoutMode(mCopy)
			}))
		}
		menu.Separator()
		classic := []codews.LayoutMode{
			codews.LayoutSplitH,
			codews.LayoutSplitV,
			codews.LayoutCodeOnly,
			codews.LayoutTermOnly,
		}
		for _, mode := range classic {
			mCopy := mode
			lk, ic := workspaceLayoutMeta(mCopy)
			menu.Item(i18n.T(lk)).Icon(uikit.MenuIconForSVG(ic)).Radio(cur == mCopy).OnClick(uikit.Action(func() {
				m.setWorkspaceLayoutMode(mCopy)
			}))
		}
	})
}

func (m *Module) renderCodeWorkspaceMainArea(p uikit.Palette) {
	c := ui.Current()

	ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).ObserveInput(func(ev ui.InputEvent) {
		if len(m.codeWS.mruCycleOrder) == 0 {
			return
		}
		switch ev.Kind {
		case ui.InputKeyUp:
			if ev.Mods&ui.Ctrl == 0 || ev.Code == ui.CodeControlLeft || ev.Code == ui.CodeControlRight {
				m.commitActiveMRUCycle()
			}
		case ui.InputKeyDown:
			if ev.Mods&ui.Ctrl == 0 || (ev.Key != ui.KeyTab && ev.Key != ui.KeyUnknown) {
				m.commitActiveMRUCycle()
			}
		case ui.InputPointerDown:
			m.commitActiveMRUCycle()
		}
	}).OnKeyUp(func(ev ui.KeyEvent) bool {
		if len(m.codeWS.mruCycleOrder) > 0 && (ev.Mods&ui.Ctrl == 0 || ev.Code == ui.CodeControlLeft || ev.Code == ui.CodeControlRight) {
			m.commitActiveMRUCycle()
		}
		return false
	}).Children(func() {
		m.registerWorkspaceShortcuts()

		type wsTopBarKey struct {
			compact, ultra            bool
			folderID, folderName      string
			subRel, activeDir         string
			layout                    codews.LayoutMode
			searchOpen                bool
			dockTopMode               string
			dockTopCnt, dockTopAlerts int
			dockBotCollapsed          bool
			dockBotCnt                int
			dockScopeProj             bool
			dockTileAll               bool
			dockStackStyle            codews.StackStyle
			dockStacksLen             int
			showHidden, showGitDir    bool
			stageDockCollapsed        bool
			codeVisible               bool
			locale                    string
		}
		ui.DynamicOn(func() wsTopBarKey {
			m.dockRev.Track()
			_ = m.sidebarRev.Get()
			_ = m.termRev.Get()
			_ = m.modalRev.Get()
			winW := c.Size().Get().Width
			isDock := m.codeWS.Data.LayoutMode == codews.LayoutDock
			availW := float32(0)
			if m.codeWS.TopBarW > 0 && (winW <= 0 || m.codeWS.TopBarWinW == winW) {
				availW = m.codeWS.TopBarW
			} else if winW > 0 {
				sbW := m.codeWS.Data.SidebarWidth
				if sbW <= 0 {
					sbW = 262
				}
				availW = winW - sbW
			}
			af := m.activeCodeFolder()
			activeDir := m.activeWorkingDir()
			activeFolderPath := activeDir
			if activeFolderPath == "" && af != nil {
				activeFolderPath = af.Path
			}
			k := wsTopBarKey{
				compact:            isDock && availW > 0 && availW < 920,
				ultra:              isDock && availW > 0 && availW < 620,
				subRel:             m.activeWorkingDirRel(),
				activeDir:          activeFolderPath,
				layout:             m.codeWS.Data.LayoutMode,
				searchOpen:         m.cwsPower != nil && m.cwsPower.SearchModal.Open,
				showHidden:         m.codeWS.Data.ShowHiddenFiles,
				showGitDir:         m.codeWS.Data.ShowGitDir,
				stageDockCollapsed: m.codeWS.Data.StageDockCollapsed,
				codeVisible:        m.isCodeEditorCurrentlyVisible(),
				locale:             i18n.Active(),
			}
			if af != nil {
				k.folderID = af.ID
				k.folderName = af.Name
			}
			if isDock {
				dk := &m.codeWS.Data.Dock
				k.dockTopMode = dk.TopMode
				k.dockBotCollapsed = dk.BottomCollapsed
				k.dockScopeProj = dk.BottomScopeProject
				k.dockTileAll = dk.BottomTileAll
				k.dockStackStyle = m.effectiveStackStyle()
				k.dockStacksLen = len(m.codeWS.DockTopStacks)
				_, visTop, _ := m.dockTopScopedView()
				k.dockTopCnt = len(visTop)
				for _, s := range visTop {
					if m.cardHasExplicitAlert(s) {
						k.dockTopAlerts++
					}
				}
				if dk.BottomCollapsed {
					_, visBtm, _, _, _ := m.dockBottomScopedView()
					k.dockBotCnt = len(visBtm)
				}
			}
			return k
		}, func(k wsTopBarKey) {
			af := m.activeCodeFolder()
			activeDir := m.activeWorkingDir()
			if activeDir != "" {
				m.ensureQuickCmdsLoaded(activeDir)
			}
			activeFolderPath := k.activeDir
			isDock := k.layout == codews.LayoutDock
			winW := c.Size().Peek().Width
			compactBar := k.compact
			ultraCompact := k.ultra

			topPad := mygostyle.Padding(0, 8)
			topGap := mygostyle.Gap(6)
			if compactBar {
				topPad = mygostyle.Padding(0, 6)
				topGap = mygostyle.Gap(4)
			}
			topBarRow := ui.Row().Key("cws-main-topbar").Unselectable().Style(
				mygostyle.Height(34), mygostyle.Align(mygostyle.Center),
				mygostyle.Background(p.Card), mygostyle.BorderColor(p.Divider),
				mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0),
				topPad, topGap,
			)
			topBarRow.Children(func() {
				if isDock {
					m.renderDockMergedTopBarLeft(p, compactBar)
				}
				if k.subRel != "" && (!isDock || k.dockTopMode == "stack") && !ultraCompact {
					subName := filepath.Base(strings.ReplaceAll(k.subRel, "/", string(filepath.Separator)))
					subMaxW := float32(110)
					if compactBar {
						subMaxW = 58
					}
					ui.Row().Key("cws-subscope-pill").Style(
						mygostyle.Height(22), mygostyle.Padding(0, 5), mygostyle.Radius(5),
						mygostyle.Align(mygostyle.Center), mygostyle.Gap(3),
						mygostyle.Shrink(1), mygostyle.MinWidth(0), mygostyle.Overflow(mygostyle.Clip),
						mygostyle.Background(p.AccentSoft), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder),
					).Children(func() {
						ui.Icon(uikit.IconFolderOpen).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
						ui.Text(subName).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Accent), mygostyle.Shrink(1), mygostyle.MinWidth(0), mygostyle.MaxWidth(subMaxW), mygostyle.SingleLine(true))
						clrBtn := ui.ButtonBase().Key("cws-crumb-clear").Style(
							mygostyle.Height(16), mygostyle.Padding(0, 3), mygostyle.Radius(4),
							mygostyle.Align(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.Hover(mygostyle.Background(p.SurfaceSub)),
						).Label(i18n.T("t_codews_crumb_back_root"))
						clrBtn.Children(func() {
							ui.Text("×").Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Accent))
						})
						clrBtn.OnClick(uikit.Action(func() {
							m.clearActiveSubDir()
						}))
					})
				}

				ui.Spacer()

				if isDock {
					m.renderDockMergedTopBarRight(p, compactBar)
					if k.dockTopMode == "stack" || k.dockBotCollapsed {
						ui.Box().Style(mygostyle.Width(1), mygostyle.Height(14), mygostyle.Background(p.Divider), mygostyle.NoShrink(true))
					}
				}

				if !compactBar {
					uikit.RenderPillButton(p, "cws-tb-git", uikit.IconDiff, i18n.T("t_codews_btn_git_short"), false, func() {
						m.OpenGitReviewModal(activeFolderPath)
					})
				}

				m.renderWorkspaceLayoutMenuButton(p, compactBar, ultraCompact)

				morePad := mygostyle.Padding(0, 8)
				if compactBar {
					morePad = mygostyle.Padding(0, 6)
				}
				moreBtn := ui.ButtonBase().Key("cws-tb-more").Style(
					mygostyle.Height(24), mygostyle.Radius(6), mygostyle.Align(mygostyle.Center),
					mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
					morePad,
					mygostyle.Background(p.Canvas), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border),
					mygostyle.Hover(mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.BorderStrong)),
				).Label(i18n.T("t_codews_toolbar_more"))
				moreBtn.Children(func() {
					ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.TextSecondary), mygostyle.NoShrink(true))
					moreAttrs := []mygostyle.Attr{
						mygostyle.FontSize(p.FS(11)),
						mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
						mygostyle.TextColor(p.TextSecondary),
						mygostyle.SingleLine(true),
					}
					if compactBar {
						moreAttrs = append(moreAttrs, mygostyle.MaxWidth(42))
					}
					ui.Text(i18n.T("t_codews_toolbar_more")).Style(moreAttrs...)
				})
				moreBtn.Menu(func(menu *ui.Menu) {
					menu.Item(i18n.T("t_codews_btn_search_short")).Icon(uikit.MenuIconForSVG(uikit.IconSearch)).OnClick(uikit.Action(func() {
						m.OpenWorkspaceSearchModal()
					}))
					if compactBar {
						menu.Item(i18n.T("t_codews_btn_git_short")).Icon(uikit.MenuIconForSVG(uikit.IconDiff)).OnClick(uikit.Action(func() {
							m.OpenGitReviewModal(activeFolderPath)
						}))
						if isDock && af != nil {
							dk := &m.codeWS.Data.Dock
							menu.Item(i18n.T("t_codews_dock_scope_proj_short")).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).Checked(dk.BottomScopeProject).OnClick(m.dockRev.Action(func() {
								dk.BottomScopeProject = !dk.BottomScopeProject
								dk.BottomTileAll = false
								m.saveCodeWorkspaceAsync()
							}))
						}
					}
					menu.Separator()
					menu.Item(i18n.T("t_codews_btn_worktrees")).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).OnClick(uikit.Action(func() {
						m.OpenWorktreeManagerModal(activeFolderPath)
					}))
					menu.Item(i18n.T("t_codews_btn_scene_presets")).Icon(uikit.MenuIconForSVG(uikit.IconArchive)).OnClick(uikit.Action(func() {
						m.OpenScenePresetsModal()
					}))
					menu.Separator()
					menu.Item(i18n.T("t_codews_btn_show_hidden")).Icon(uikit.MenuIconForSVG(uikit.IconEye)).Checked(m.codeWS.Data.ShowHiddenFiles).OnClick(uikit.Action(func() {
						m.ToggleWorkspaceShowHiddenFiles()
					}))
					menu.Item(i18n.T("t_codews_btn_show_git_dir")).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).Checked(m.codeWS.Data.ShowHiddenFiles && m.codeWS.Data.ShowGitDir).OnClick(uikit.Action(func() {
						m.ToggleWorkspaceShowGitDir()
					}))
					menu.Item(i18n.T("t_codews_btn_terminal_scrollbar_settings")).Icon(uikit.MenuIconForSVG(uikit.IconSliders)).OnClick(uikit.Action(func() {
						if tp, ok := host.UseService[host.TerminalAppearancePort](m.host); ok && tp != nil {
							tp.OpenAppearanceDrawer(2)
						}
					}))
					if isDock {
						menu.Separator()
						menu.Submenu(i18n.T("t_codews_dock_stack_style_menu"), func(sub *ui.Menu) {
							cur := m.effectiveStackStyle()
							for _, opt := range []struct {
								style    codews.StackStyle
								labelKey string
							}{
								{codews.StackStyleCascade, "t_codews_stack_style_cascade"},
								{codews.StackStyleVertical, "t_codews_stack_style_vertical"},
								{codews.StackStyleSpine, "t_codews_stack_style_spine"},
							} {
								stCopy := opt.style
								sub.Item(i18n.T(opt.labelKey)).Radio(cur == stCopy).OnClick(uikit.Action(func() {
									m.setStackStyle(stCopy)
								}))
							}
						}).Icon(uikit.MenuIconForSVG(uikit.IconLayers))
						if len(m.codeWS.DockTopStacks) < 4 {
							menu.Item(i18n.T("t_codews_dock_add_stack")).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).OnClick(uikit.Action(func() {
								m.addDockTopStack()
							}))
						}
						if len(m.dockTopSessions()) > 0 {
							menu.Separator()
							m.appendDockTopCloseMenuItems(menu)
						}
					}
					if m.codeWS.Data.LayoutMode == codews.LayoutStage {
						menu.Separator()
						menu.Item(i18n.T("t_codews_stage_dock_toggle")).Icon(uikit.MenuIconForSVG(uikit.IconSidebar)).Checked(!m.codeWS.Data.StageDockCollapsed).OnClick(m.dockRev.Action(func() {
							m.codeWS.Data.StageDockCollapsed = !m.codeWS.Data.StageDockCollapsed
							m.saveCodeWorkspaceAsync()
						}))
					}
				})
			})
			if b := topBarRow.Bounds(); b.W > 0 {
				m.codeWS.TopBarW = b.W
				m.codeWS.TopBarWinW = winW
			}
		})

		// 方案 C：工作台主栏正下方常驻全宽已打开文件标签栏（无论切代码、终端还是其他布局始终可见，点击即直达对应文件）。
		ui.Show(func() bool {
			m.editorRev.Track()
			_ = m.dockRev.Get()
			_ = m.canvasRev.Get()
			if len(m.codeWS.Tabs) == 0 {
				return false
			}
			return m.effectiveEditorTabMode() == codews.EditorTabHorizontal || !m.isCodeEditorCurrentlyVisible()
		}, func() {
			m.renderEditorHorizontalTabBar(p)
		})

		ui.DynamicOn(func() codews.LayoutMode {
			m.dockRev.Track()
			return m.codeWS.Data.LayoutMode
		}, func(mode codews.LayoutMode) {
			switch mode {
			case codews.LayoutBento:
				m.renderWorkspaceBentoLayout(p)
			case codews.LayoutCanvas:
				m.renderWorkspaceCanvasLayout(p)
			case codews.LayoutStrip:
				m.renderWorkspaceStripLayout(p)
			case codews.LayoutStage:
				m.renderWorkspaceStageLayout(p)
			case codews.LayoutMatrix:
				m.renderWorkspaceMatrixLayout(p)
			case codews.LayoutDock:
				m.renderWorkspaceDockLayout(p)
			case codews.LayoutCodeOnly:
				ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
					m.renderCodeWorkspaceEditorPaneCore(p, true)
				})
			case codews.LayoutTermOnly:
				ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
					m.renderCodeWorkspaceTerminalPane(p)
				})
			case codews.LayoutSplitV:
				ui.SplitVerticalPercent(
					uikit.BindFloat32(&m.codeWS.Data.SplitPercent, func(float32) {
						m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
					}),
					func() { m.renderCodeWorkspaceEditorPaneCore(p, true) },
					func() { m.renderCodeWorkspaceTerminalPane(p) },
				).Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 160}).Reset(54).
					Key("cws-main-split-v").Style(mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Width(mygostyle.Fill))
			default:
				ui.SplitPercent(
					uikit.BindFloat32(&m.codeWS.Data.SplitPercent, func(float32) {
						m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
					}),
					func() { m.renderCodeWorkspaceEditorPaneCore(p, true) },
					func() { m.renderCodeWorkspaceTerminalPane(p) },
				).Limits(ui.SplitLimits{FirstMin: 260, SecondMin: 280}).Reset(52).
					Key("cws-main-split-h").Style(mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Width(mygostyle.Fill))
			}
		})
	})
}

type codeEditorBodyKey struct {
	path      string
	statePtr  *editor.State
	loading   bool
	loadErr   string
	tooLarge  bool
	isBinary  bool
	isImage   bool
	imgReady  bool
	imgZoom   float32
	imgFit    bool
	imgBg     string
	imgFrame  int
	mdPrev    bool
	mdSplit   bool
	svgSplit  bool
	csvTable  bool
	csvRev    uint64
	csvLoad   bool
	isArchive bool
	arcPtr    *codews.ArchivePreview
	arcTrunc  bool
	arcSelIdx int
	arcLoad   bool
	arcGen    uint64
	isSQLite  bool
	sqlTable  string
	sqlSubTab string
	sqlPage   int
	sqlLoad   bool
	sqlErr    string
	isFont    bool
	fontHash  string
	hexOff    int64
	hexLoad   bool
	hexSHA    string
	hexHash   bool
	truncPrev bool
	prevMode  string
	locale    string
}

func buildCodeEditorBodyKey(tab *codeEditorTab) codeEditorBodyKey {
	if tab == nil {
		return codeEditorBodyKey{locale: i18n.Active()}
	}
	var hexOff int64
	if tab.HexPage != nil {
		hexOff = tab.HexPage.Offset
	}
	var fontHash string
	if tab.FontInfo != nil {
		fontHash = tab.FontInfo.ContentSHA256
	}
	var arcTrunc bool
	if tab.ArchiveData != nil {
		arcTrunc = tab.ArchiveData.Truncated
	}
	zoom, fit, bg := tab.ImageZoom, tab.ImageFitMode, tab.ImageBgMode
	if tab.isSVGSplitActive() {
		zoom, fit, bg = 0, false, ""
	}
	return codeEditorBodyKey{
		path:      tab.Path,
		statePtr:  tab.State,
		loading:   tab.Loading,
		loadErr:   tab.LoadErr,
		tooLarge:  tab.TooLarge,
		isBinary:  tab.IsBinary,
		isImage:   tab.isImageFile(),
		imgReady:  tab.ImageSource != nil || len(tab.ImageFrames) > 0,
		imgZoom:   zoom,
		imgFit:    fit,
		imgBg:     bg,
		imgFrame:  tab.ImageSelectedFrame,
		mdPrev:    tab.isMarkdown() && tab.MarkdownPrev && tab.EditBuf != nil,
		mdSplit:   tab.isMarkdown() && tab.MarkdownSplit && !tab.MarkdownPrev && tab.EditBuf != nil,
		svgSplit:  tab.isSVGSplitActive(),
		csvTable:  tab.isCSVTableActive(),
		csvRev:    tab.TableRenderRev,
		csvLoad:   tab.TableLoading,
		isArchive: tab.IsArchive && tab.ArchiveData != nil,
		arcPtr:    tab.ArchiveData,
		arcTrunc:  arcTrunc,
		arcSelIdx: tab.ArchiveSelectedIdx,
		arcLoad:   tab.ArchiveEntryLoading,
		arcGen:    tab.ArchiveEntryGen,
		isSQLite:  tab.IsSQLite,
		sqlTable:  tab.SQLiteSelectedTable,
		sqlSubTab: tab.SQLiteSubTab,
		sqlPage:   tab.SQLitePage.Page,
		sqlLoad:   tab.SQLiteTableLoading,
		sqlErr:    tab.SQLiteTableErr,
		isFont:    tab.IsFont && tab.FontInfo != nil,
		fontHash:  fontHash,
		hexOff:    hexOff,
		hexLoad:   tab.HexLoading,
		hexSHA:    tab.HexSHA256,
		hexHash:   tab.HexHashing,
		truncPrev: tab.TruncatedPreview,
		prevMode:  tab.PreviewMode,
		locale:    i18n.Active(),
	}
}

func (m *Module) renderCodeWorkspaceEditorPane(p uikit.Palette) {
	m.renderCodeWorkspaceEditorPaneCore(p, false)
}

func (m *Module) renderCodeWorkspaceEditorPaneCore(p uikit.Palette, skipHorizTabs bool) {
	type editorChromeModeKey struct {
		hasTabs bool
		tabMode codews.EditorTabMode
	}
	dragOver := ui.NewSignal(false)
	dragSplit := ui.NewSignal(false)
	var lastFileDragSplit bool
	pane := ui.Column().Key("cws-editor-dropzone").Style(mygostyle.Position(mygostyle.Relative), mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Background(p.Canvas))
	pane.OnFileDragOver(func(over bool) {
		dragOver.Set(over)
		if !over {
			// 仅隐藏视觉高亮，保留 lastFileDragSplit（不设 500ms 过期，避免悬停思考超过 500ms 后松开失效，#39）。
			dragSplit.Set(false)
		}
	})
	pane.OnFileDragMove(func(at ui.Point) {
		allowSplit := len(m.codeWS.Tabs) > 0 && !m.isSplitEditorActive()
		split := allowSplit && isPointInEditorSplitDropZone(pane.Bounds(), at)
		dragSplit.Set(split)
		lastFileDragSplit = split
	})
	pane.OnFileDrop(func(files []string) {
		splitActive := dragSplit.Peek() || lastFileDragSplit
		splitRight := splitActive && len(m.codeWS.Tabs) > 0 && !m.isSplitEditorActive()
		lastFileDragSplit = false
		dragOver.Set(false)
		dragSplit.Set(false)
		uikit.Action(func() {
			m.HandleEditorDroppedPaths(files, splitRight)
		})()
	})
	pane.OnDragOver(func(src treeEntryDrag, over bool) {
		if src.IsDir {
			dragOver.Set(false)
			dragSplit.Set(false)
			return
		}
		dragOver.Set(over)
		if !over {
			dragSplit.Set(false)
		}
	})
	pane.OnDragMove(func(src treeEntryDrag, at ui.Point) {
		if src.IsDir {
			return
		}
		allowSplit := len(m.codeWS.Tabs) > 0 && !m.isSplitEditorActive()
		dragSplit.Set(allowSplit && isPointInEditorSplitDropZone(pane.Bounds(), at))
	})
	pane.OnDrop(func(src treeEntryDrag, at ui.Point) {
		dragOver.Set(false)
		dragSplit.Set(false)
		if src.IsDir || strings.TrimSpace(src.Path) == "" {
			return
		}
		splitRight := len(m.codeWS.Tabs) > 0 && !m.isSplitEditorActive() && isPointInEditorSplitDropZone(pane.Bounds(), at)
		uikit.Action(func() {
			if splitRight {
				m.OpenFileInSecondarySplit(src.Path)
			} else {
				m.openWorkspaceFile(src.Path)
			}
			m.PromotePreviewCodeTab(src.Path)
			m.ensureCodeEditorVisible()
		})()
	})
	pane.OnDragOver(func(src editorTabDrag, over bool) {
		if strings.TrimSpace(src.Path) == "" || len(m.codeWS.Tabs) == 0 || m.isSplitEditorActive() {
			dragOver.Set(false)
			dragSplit.Set(false)
			return
		}
		dragOver.Set(over)
		if !over {
			dragSplit.Set(false)
		}
	})
	pane.OnDragMove(func(src editorTabDrag, at ui.Point) {
		if strings.TrimSpace(src.Path) == "" || len(m.codeWS.Tabs) == 0 || m.isSplitEditorActive() {
			return
		}
		dragSplit.Set(isPointInEditorSplitDropZone(pane.Bounds(), at))
	})
	pane.OnDrop(func(src editorTabDrag, at ui.Point) {
		dragOver.Set(false)
		dragSplit.Set(false)
		if strings.TrimSpace(src.Path) == "" {
			return
		}
		if len(m.codeWS.Tabs) > 0 && !m.isSplitEditorActive() && isPointInEditorSplitDropZone(pane.Bounds(), at) {
			uikit.Action(func() {
				m.OpenFileInSecondarySplit(src.Path)
			})()
		}
	})
	pane.Children(func() {
		ui.DynamicOn(func() editorChromeModeKey {
			m.editorRev.Track()
			return editorChromeModeKey{
				hasTabs: len(m.codeWS.Tabs) > 0,
				tabMode: m.effectiveEditorTabMode(),
			}
		}, func(mk editorChromeModeKey) {
			if !mk.hasTabs {
				m.renderCodeWorkspaceEditorBody(p)
				return
			}
			if mk.tabMode == codews.EditorTabVertical {
				railW := m.effectiveEditorTabRailWidth()
				sp := ui.Split(uikit.BindFloat32(&railW, func(v float32) {
					m.setEditorTabRailWidth(v)
				}), func() {
					m.renderEditorVerticalTabRail(p)
				}, func() {
					ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
						m.renderCodeWorkspaceEditorBody(p)
					})
				}).Limits(ui.SplitLimits{FirstMin: editorTabRailMinW, FirstMax: editorTabRailMaxW, SecondMin: 260}).Reset(editorTabRailDefaultW)
				sp.Key("cws-vtabs-split").Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
				return
			}
			if !skipHorizTabs {
				m.renderEditorHorizontalTabBar(p)
			}
			m.renderCodeWorkspaceEditorBody(p)
		})
		ui.Show(dragOver.Get, func() {
			allowSplit := len(m.codeWS.Tabs) > 0 && !m.isSplitEditorActive()
			ui.DynamicOn(dragSplit.Get, func(sp bool) {
				renderEditorDropOverlay(p, sp, allowSplit, false)
			})
		})
	})
}

func (m *Module) renderCodeWorkspaceEditorBody(p uikit.Palette) {
	ui.DynamicOn(func() string {
		m.editorRev.Track()
		if len(m.codeWS.Tabs) == 0 {
			return ""
		}
		return m.codeWS.Data.SplitEditorMode
	}, func(splitMode string) {
		switch splitMode {
		case "horizontal":
			if m.codeWS.Data.SplitEditorPercent < 15 || m.codeWS.Data.SplitEditorPercent > 85 {
				m.codeWS.Data.SplitEditorPercent = 50
			}
			ui.SplitPercent(
				uikit.BindFloat32(&m.codeWS.Data.SplitEditorPercent, func(float32) {
					m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
				}),
				func() {
					ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).
						OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind == ui.PointerPress {
								m.codeWS.FocusedSplitPane = 0
							}
						}).Children(func() {
						m.renderPrimaryCodeEditorBody(p)
					})
				},
				func() { m.renderSecondarySplitEditorPane(p) },
			).Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).Reset(50).
				Key("cws-ed-split-h").Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
		case "vertical":
			if m.codeWS.Data.SplitEditorPercent < 15 || m.codeWS.Data.SplitEditorPercent > 85 {
				m.codeWS.Data.SplitEditorPercent = 50
			}
			ui.SplitVerticalPercent(
				uikit.BindFloat32(&m.codeWS.Data.SplitEditorPercent, func(float32) {
					m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
				}),
				func() {
					ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).
						OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind == ui.PointerPress {
								m.codeWS.FocusedSplitPane = 0
							}
						}).Children(func() {
						m.renderPrimaryCodeEditorBody(p)
					})
				},
				func() { m.renderSecondarySplitEditorPane(p) },
			).Limits(ui.SplitLimits{FirstMin: 160, SecondMin: 160}).Reset(50).
				Key("cws-ed-split-v").Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
		default:
			m.renderPrimaryCodeEditorBody(p)
		}
	})
}

func (m *Module) renderPrimaryCodeEditorBody(p uikit.Palette) {
	ui.DynamicOn(func() string {
		m.editorRev.Track()
		if tab := m.activeCodeTab(); tab != nil {
			return tab.Path
		}
		return ""
	}, func(tabPath string) {
			tab := m.activeCodeTab()
			if tabPath == "" || tab == nil {
				type emptyEditorKey struct {
					canvasHide bool
					hasFolders bool
					locale     string
				}
				ui.DynamicOn(func() emptyEditorKey {
					m.editorRev.Track()
					_ = m.sidebarRev.Get()
					_ = m.canvasRev.Get()
					_ = m.dockRev.Get()
					return emptyEditorKey{
						canvasHide: m.codeWS.Data.LayoutMode == codews.LayoutCanvas && m.codeWS.Data.Canvas.CodePanelOpen,
						hasFolders: len(m.codeWS.Data.Folders) > 0,
						locale:     i18n.Active(),
					}
				}, func(_ emptyEditorKey) {
					if m.codeWS.Data.LayoutMode == codews.LayoutCanvas && m.codeWS.Data.Canvas.CodePanelOpen {
						ui.Row().Unselectable().Style(mygostyle.Height(33), mygostyle.NoShrink(true), mygostyle.Padding(0, 10), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Text(i18n.T("t_codews_canvas_code_panel")).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.Grow(1), mygostyle.SingleLine(true))
							uikit.RenderPillButton(p, "cws-code-hide-empty", uikit.IconClose, i18n.T("t_codews_canvas_hide_code"), false, func() {
								m.codeWS.Data.Canvas.CodePanelOpen = false
								m.saveCodeWorkspaceAsync()
								m.canvasRev.Bump()
							})
						})
					}
					ui.Column().Selectable().Style(mygostyle.Grow(1), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(10), mygostyle.Padding(24)).Children(func() {
						ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(28, 28), mygostyle.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_codews_editor_empty_title")).Style(mygostyle.FontSize(p.FS(13.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text))
						ui.Text(i18n.T("t_codews_editor_empty_desc")).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.TextColor(p.TextMuted))
						ui.Row().Style(mygostyle.Gap(7), mygostyle.Wrap(true)).Children(func() {
							uikit.RenderPrimaryAction(p, "cws-empty-open-file", uikit.IconFolderOpen, i18n.T("t_codews_btn_open_file"), func() {
								m.OpenFileDialogAsync()
							})
							uikit.RenderPillButton(p, "cws-empty-new-file", uikit.IconFilePlus, i18n.T("t_codews_btn_new_untitled"), false, func() {
								m.NewUntitledCodeTab()
							})
							if len(m.codeWS.Data.Folders) > 0 {
								uikit.RenderPillButton(p, "cws-empty-qo", uikit.IconSearch, i18n.T("t_codews_btn_quick_open"), false, func() {
									m.OpenQuickOpenModal()
								})
							}
							uikit.RenderPillButton(p, "cws-empty-imp", uikit.IconLayers, i18n.T("t_codews_btn_import_ws"), false, func() {
								m.OpenWorkspaceImportModal()
							})
							uikit.RenderPillButton(p, "cws-empty-add", uikit.IconFolderPlus, i18n.T("t_codews_btn_add_folder"), false, func() {
								m.BrowseAndAddWorkspaceFolderAsync()
							})
						})
					})
				})
				return
			}

			type editorToolbarKey struct {
				relPath    string
				hasState   bool
				modified   bool
				isMD       bool
				mdPrev     bool
				mdSplit    bool
				isSVG      bool
				svgMode    string
				isCSV      bool
				csvSrc     bool
				untitled   bool
				truncPrev  bool
				prevMode   string
				autoReload bool
				extChanged bool
				locale     string
			}
			ui.DynamicOn(func() editorToolbarKey {
				m.editorRev.Track()
				return editorToolbarKey{
					relPath:    tab.RelPath,
					hasState:   tab.State != nil,
					modified:   tab.modified(),
					isMD:       tab.isMarkdown(),
					mdPrev:     tab.MarkdownPrev,
					mdSplit:    tab.MarkdownSplit,
					isSVG:      tab.isSVGFile(),
					svgMode:    tab.effectiveSVGMode(),
					isCSV:      tab.isCSVTableFile(),
					csvSrc:     tab.TableSourceMode,
					untitled:   tab.Untitled,
					truncPrev:  tab.TruncatedPreview,
					prevMode:   tab.PreviewMode,
					autoReload: !tab.AutoReloadedAt.IsZero() && time.Since(tab.AutoReloadedAt) < editorAutoReloadHintTTL,
					extChanged: tab.ExternalChanged,
					locale:     i18n.Active(),
				}
			}, func(tk editorToolbarKey) {
				// 24px 极简轻面包屑条：去按钮墙，仅在脏态显示保存主按钮与上下文格式切换，不重复放「更多」菜单。
				ui.Row().Key("cws-editor-breadcrumb-bar").Unselectable().Style(mygostyle.MinHeight(24), mygostyle.Padding(2, 10), mygostyle.Gap(6), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Canvas), mygostyle.BorderColor(p.Divider), mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
					m.renderEditorBreadcrumbs(p, tab)

					if tk.autoReload {
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_codews_ext_synced_badge"))
					}

					if tk.hasState && !tk.truncPrev && tk.modified {
						tabCopy := tab
						saveBtn := ui.ButtonBase().Key("cws-save-file").Style(
							mygostyle.Height(20), mygostyle.Padding(0, 7), mygostyle.Radius(5),
							mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.Background(p.Accent), mygostyle.Hover(mygostyle.Background(p.AccentHover)), uikit.ControlMotion,
						).Label(i18n.T("t_codews_btn_save_file"))
						saveBtn.Children(func() {
							ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.AccentText), mygostyle.NoShrink(true))
							ui.Text(i18n.T("t_codews_btn_save_file")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.AccentText), mygostyle.SingleLine(true))
						})
						saveBtn.OnClick(uikit.Action(func() {
							m.saveCodeTab(tabCopy, false)
						}))
					}

					if tk.hasState {
						m.renderEditorSendToTaskButton(p, tab)
					}

					renderModePill := func(key, label string, active bool, onTap func()) {
						bg, fg := mygostyle.Transparent, p.TextSecondary
						if active {
							bg, fg = p.AccentSoft, p.Accent
						}
						b := ui.ButtonBase().Key(key).Style(
							mygostyle.Height(20), mygostyle.Padding(0, 6), mygostyle.Radius(4),
							mygostyle.Align(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.Background(bg), mygostyle.Hover(mygostyle.Background(p.CardHover)), uikit.ControlMotion,
						).Label(label)
						b.Children(func() {
							ui.Text(label).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(fg), mygostyle.SingleLine(true))
						})
						b.OnClick(uikit.Action(onTap))
					}

					if tk.hasState && tk.isMD {
						ui.Row().Key("cws-md-modes").Style(mygostyle.Gap(2), mygostyle.Padding(1), mygostyle.Radius(5), mygostyle.Background(p.SurfaceSub), mygostyle.NoShrink(true)).Children(func() {
							renderModePill("cws-md-mode-src", i18n.T("t_codews_btn_md_source"), !tk.mdPrev && !tk.mdSplit, func() {
								tab.MarkdownPrev = false
								tab.MarkdownSplit = false
								m.editorRev.Bump()
							})
							renderModePill("cws-md-mode-split", i18n.T("t_codews_btn_md_split"), tk.mdSplit, func() {
								tab.MarkdownPrev = false
								tab.MarkdownSplit = true
								m.editorRev.Bump()
							})
							renderModePill("cws-md-mode-prev", i18n.T("t_codews_btn_md_preview"), tk.mdPrev, func() {
								tab.MarkdownPrev = true
								tab.MarkdownSplit = false
								m.editorRev.Bump()
							})
						})
					}
					if tk.hasState && tk.isSVG {
						ui.Row().Key("cws-svg-modes").Style(mygostyle.Gap(2), mygostyle.Padding(1), mygostyle.Radius(5), mygostyle.Background(p.SurfaceSub), mygostyle.NoShrink(true)).Children(func() {
							renderModePill("cws-svg-mode-src", i18n.T("t_codews_btn_md_source"), tk.svgMode == "source", func() {
								tab.SVGViewMode = "source"
								m.editorRev.Bump()
							})
							renderModePill("cws-svg-mode-split", i18n.T("t_codews_btn_md_split"), tk.svgMode == "split", func() {
								tab.SVGViewMode = "split"
								m.editorRev.Bump()
							})
							renderModePill("cws-svg-mode-prev", i18n.T("t_codews_btn_md_preview"), tk.svgMode == "preview", func() {
								tab.SVGViewMode = "preview"
								m.editorRev.Bump()
							})
						})
					}
					if tk.hasState && tk.isCSV {
						ui.Row().Key("cws-csv-modes").Style(mygostyle.Gap(2), mygostyle.Padding(1), mygostyle.Radius(5), mygostyle.Background(p.SurfaceSub), mygostyle.NoShrink(true)).Children(func() {
							renderModePill("cws-csv-mode-tbl", i18n.T("t_codews_preview_mode_table"), !tk.csvSrc, func() {
								tab.TableSourceMode = false
								m.editorRev.Bump()
							})
							renderModePill("cws-csv-mode-src", i18n.T("t_codews_btn_md_source"), tk.csvSrc, func() {
								tab.TableSourceMode = true
								m.editorRev.Bump()
							})
						})
					}
				})

				m.renderCodeTabExternalConflictBanner(p, tab)
				if tk.truncPrev {
					ui.Row().Key("cws-trunc-banner").Unselectable().Style(
						mygostyle.Padding(6, 12), mygostyle.Gap(8), mygostyle.Align(mygostyle.Center),
						mygostyle.Background(p.WarningSoft), mygostyle.BorderColor(p.Warning.Alpha(0.35)),
						mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
						modeLbl := i18n.T("t_codews_large_preview_head_banner")
						if tk.prevMode == "tail" {
							modeLbl = i18n.T("t_codews_large_preview_tail_banner")
						}
						ui.Text(fmt.Sprintf("%s (%s)", modeLbl, uikit.FormatBytes(tab.Size))).Style(
							mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
							mygostyle.TextColor(p.Warning), mygostyle.Grow(1), mygostyle.SingleLine(true),
						)
						if tk.prevMode == "tail" {
							uikit.RenderPillButton(p, "cws-trunc-head", uikit.IconArrowUp, i18n.T("t_codews_btn_preview_head"), false, func() {
								m.OpenLargeFilePreviewSlice(tab, false)
							})
						} else {
							uikit.RenderPillButton(p, "cws-trunc-tail", uikit.IconChevronDown, i18n.T("t_codews_btn_preview_tail"), false, func() {
								m.OpenLargeFilePreviewSlice(tab, true)
							})
						}
						uikit.RenderPillButton(p, "cws-trunc-saveas", uikit.IconSave, i18n.T("t_codews_btn_save_as"), false, func() {
							m.SaveCodeTabAsDialogAsync(tab)
						})
					})
				}
			})

			m.renderCodeTabFindReplaceBar(p, tab)

			ui.DynamicOn(func() codeEditorBodyKey {
				m.editorRev.Track()
				return buildCodeEditorBodyKey(tab)
			}, func(bk codeEditorBodyKey) {
				switch {
				case bk.loading:
					ui.Column().Style(mygostyle.Grow(1), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(8), mygostyle.Padding(20)).Children(func() {
						ui.Text(i18n.T("t_common_loading")).Style(mygostyle.FontSize(p.FS(12)), mygostyle.TextColor(p.TextMuted))
					})
				case bk.loadErr != "":
					ui.Column().Style(mygostyle.Grow(1), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(8), mygostyle.Padding(20)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(24, 24), mygostyle.TextColor(p.Danger))
						ui.Text(bk.loadErr).Style(mygostyle.FontSize(p.FS(12)), mygostyle.TextColor(p.Danger))
					})
				case bk.tooLarge:
					ui.Column().Style(mygostyle.Grow(1), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(10), mygostyle.Padding(20)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(24, 24), mygostyle.TextColor(p.Warning))
						ui.Text(i18n.Tf("t_codews_file_too_large", i18n.Args{"size": uikit.FormatBytes(tab.Size)})).Style(mygostyle.FontSize(p.FS(12.5)), mygostyle.TextColor(p.Text))
						ui.Row().Style(mygostyle.Gap(8), mygostyle.Wrap(true)).Children(func() {
							uikit.RenderPrimaryAction(p, "cws-big-head", uikit.IconEye, i18n.T("t_codews_btn_preview_head"), func() {
								m.OpenLargeFilePreviewSlice(tab, false)
							})
							uikit.RenderPillButton(p, "cws-big-tail", uikit.IconChevronDown, i18n.T("t_codews_btn_preview_tail"), false, func() {
								m.OpenLargeFilePreviewSlice(tab, true)
							})
							uikit.RenderPillButton(p, "cws-big-dir", uikit.IconFolder, i18n.T("t_codews_menu_reveal_dir"), false, func() {
								_ = registry.OpenInExplorer(tab.Path)
								uikit.MarkScopedUpdate()
							})
						})
					})
				case bk.isArchive:
					m.renderArchiveFilePreview(p, tab)
				case bk.isSQLite:
					m.renderSQLiteFilePreview(p, tab)
				case bk.isFont:
					m.renderFontFilePreview(p, tab)
				case bk.isImage:
					m.renderImageFilePreview(p, tab)
				case bk.isBinary:
					m.renderBinaryHexPreview(p, tab)
				case bk.csvTable:
					m.renderCSVTablePreview(p, tab)
				case bk.mdPrev:
					ui.ScrollView().Selectable().Style(mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Padding(14, 18)).Children(func() {
						ui.DynamicOn(func() uint64 {
							m.editorRev.Track()
							if tab.EditBuf != nil {
								return tab.EditBuf.Version()
							}
							return 0
						}, func(_ uint64) {
							mdOpts := uikit.MarkdownOptions(p, uikit.MarkdownCodeLabels{
								Copy:            i18n.T("t_md_code_copy"),
								Copied:          i18n.T("t_md_code_copied"),
								PasteToTerminal: i18n.T("t_md_code_paste_terminal"),
								RunInTerminal:   i18n.T("t_md_code_run_terminal"),
							}, uikit.MarkdownCodeCallbacks{
								OnPaste: func(code string) {
									m.handleMarkdownCodePaste(code)
								},
								OnRun: func(code string) {
									m.handleMarkdownCodeRun(code)
								},
							})
							markdown.View(tab.markdownText(), mdOpts)
						})
					})
				case bk.statePtr != nil:
					tab.State.SoftWrap = tab.SoftWrap
					initSnap := ui.Untrack(func() editorLiveSnap { return computeEditorLiveSnap(tab) })
					liveSnapSig := ui.NewSignal(initSnap)
					topLineSig := ui.NewSignal(1)
					lastDirty := tab.modified()
					lastNavLine := initSnap.line

					ui.Effect(func() {
						m.editorRev.Track()
						if tab.State != nil {
							tab.State.SoftWrap = tab.SoftWrap
						}
						lastDirty = tab.modified()
					})
					renderPrimaryEditorCore := func() {
						m.renderTabMergeConflictBanner(p, tab)
						m.renderTabSignatureHelpBanner(p, tab)
						m.renderEditorStickyScroll(p, tab, topLineSig)
						uikit.RenderEditorWithMinimap(tab.State, p, uikit.EditorMinimapOptions{
							Key:                 "cws-ed-" + tab.Path,
							CursorLine:          func() int { return liveSnapSig.Peek().line },
							EditorRef:           &tab.EditorHandle,
							SkipAutoGlobalPrefs: true,
							OnFocusChange: func(focused bool) {
								if focused {
									m.codeWS.FocusedSplitPane = 0
								} else {
									m.maybeAutoSaveTabOnFocusLoss(tab)
								}
							},
							OnScrollChange: func(scrollY float64) {
								if tab.EditBuf == nil || tab.State == nil {
									return
								}
								approxTop := ui.Untrack(func() int { return editorTopLogicalLine(tab.State, scrollY) })
								if topLineSig.Peek() != approxTop {
									topLineSig.Set(approxTop)
								}
							},
							CustomOnInput: func(ev editor.InputEvent) bool {
								return m.handleCodeEditorCustomInput(tab, tab.State, ev)
							},
						})
					}
					if bk.mdSplit {
						if tab.InnerSplitPct < 15 || tab.InnerSplitPct > 85 {
							tab.InnerSplitPct = 52
						}
						ui.SplitPercent(
							uikit.BindFloat32(&tab.InnerSplitPct, nil),
							func() {
								ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(renderPrimaryEditorCore)
							},
							func() {
								ui.ScrollView().Key("cws-md-live-"+tab.Path).Selectable().Style(
									mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill),
									mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Padding(14, 18),
									mygostyle.Background(p.Canvas),
								).Children(func() {
									ui.DynamicOn(func() uint64 {
										m.editorRev.Track()
										return liveSnapSig.Get().bufVer
									}, func(_ uint64) {
										mdOpts := uikit.MarkdownOptions(p, uikit.MarkdownCodeLabels{
											Copy:            i18n.T("t_md_code_copy"),
											Copied:          i18n.T("t_md_code_copied"),
											PasteToTerminal: i18n.T("t_md_code_paste_terminal"),
											RunInTerminal:   i18n.T("t_md_code_run_terminal"),
										}, uikit.MarkdownCodeCallbacks{
											OnPaste: func(code string) { m.handleMarkdownCodePaste(code) },
											OnRun:   func(code string) { m.handleMarkdownCodeRun(code) },
										})
										markdown.View(tab.markdownText(), mdOpts)
									})
								})
							},
						).Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).Reset(52).
							Key("cws-md-split-"+tab.Path).Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.MinHeight(0))
					} else if bk.svgSplit {
						if tab.InnerSplitPct < 15 || tab.InnerSplitPct > 85 {
							tab.InnerSplitPct = 50
						}
						ui.SplitPercent(
							uikit.BindFloat32(&tab.InnerSplitPct, nil),
							func() {
								ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(renderPrimaryEditorCore)
							},
							func() {
								type svgSplitPaneKey struct {
									rev  uint64
									zoom float32
									fit  bool
									bg   string
								}
								ui.DynamicOn(func() svgSplitPaneKey {
									m.editorRev.Track()
									if !m.shouldRunWorkspaceIOAsync() {
										_ = liveSnapSig.Get()
										m.scheduleSVGPreviewParse(tab)
									}
									return svgSplitPaneKey{
										rev:  tab.svgRenderRev,
										zoom: tab.ImageZoom,
										fit:  tab.ImageFitMode,
										bg:   tab.ImageBgMode,
									}
								}, func(_ svgSplitPaneKey) {
									m.renderVisualImagePane(p, tab, true)
								})
							},
						).Limits(ui.SplitLimits{FirstMin: 200, SecondMin: 200}).Reset(50).
							Key("cws-svg-split-"+tab.Path).Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.MinHeight(0))
					} else {
						renderPrimaryEditorCore()
					}
					ui.Watch(func() editorLiveSnap {
						return computeEditorLiveSnap(tab)
					}, func(cur, prev editorLiveSnap) {
						liveSnapSig.Set(cur)
						if absInt(cur.line-lastNavLine) >= 12 {
							lastNavLine = cur.line
							m.recordNavLocation(tab.Path, cur.line+1, cur.col+1)
						}
						if cur.bufVer != prev.bufVer {
							if tab.isSVGFile() {
								m.scheduleSVGPreviewParse(tab)
							}
							nowDirty := tab.modified()
							if nowDirty != lastDirty {
								lastDirty = nowDirty
								m.syncTickNeedFlags()
								m.editorRev.Bump()
							}
							m.onCodeTabBufferEdited(tab, tab.State, cur.bufVer)
						}
					})
					m.renderEditorStatusBar(p, tab, liveSnapSig)
				}
			})
		})
}

func (m *Module) renderCodeWorkspaceTerminalPane(p uikit.Palette) {
	ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Background(p.Canvas)).Children(func() {
		type termPaneEnvKey struct {
			target   string
			cmdGuide bool
			wslHash  uint64
			qcHash   uint64
			locale   string
		}
		ui.DynamicOn(func() termPaneEnvKey {
			m.termRev.Track()
			_ = m.dockRev.Get()
			_ = m.sidebarRev.Get()
			return termPaneEnvKey{
				target:   m.codeWS.Data.TerminalTarget,
				cmdGuide: m.isCommandGuideDrawerOpen(),
				wslHash:  hashWSLProfiles(m.workspaceAvailableWSLProfiles()),
				qcHash:   hashQuickCmds(m.activeQuickCommands()),
				locale:   i18n.Active(),
			}
		}, func(_ termPaneEnvKey) {
			wslProfs := m.workspaceAvailableWSLProfiles()
			quickCmds := m.activeQuickCommands()

			ui.Column().Unselectable().Style(mygostyle.Padding(6, 10), mygostyle.Gap(5), mygostyle.Background(p.Card), mygostyle.BorderColor(p.Divider), mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(5), mygostyle.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_codews_term_env_label")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
					isWin := !strings.HasPrefix(strings.ToLower(m.codeWS.Data.TerminalTarget), "wsl:")
					renderWorkspaceOSQuickBtn(p, "cws-env-win", "windows11", i18n.T("t_codews_env_win"), isWin, func() {
						m.codeWS.Data.TerminalTarget = "win"
						m.saveCodeWorkspaceAsync()
						m.dockRev.Bump()
						m.trackFeature(telemetry.CategorySwitch, "workspace.term_env.win", "workspace", nil)
					})
					for _, wp := range wslProfs {
						targetVal := "wsl:" + wp.Distro
						lbl := "WSL · " + firstNonEmpty(wp.Distro, wp.Name)
						active := strings.EqualFold(m.codeWS.Data.TerminalTarget, targetVal)
						osFam := firstNonEmpty(wp.OSFamily, uikit.ResolveOSFamilyFromName(firstNonEmpty(wp.Distro, wp.Name)))
						renderWorkspaceOSQuickBtn(p, "cws-env-"+wp.ID, osFam, lbl, active, func() {
							m.codeWS.Data.TerminalTarget = targetVal
							m.saveCodeWorkspaceAsync()
							m.dockRev.Bump()
							m.trackFeature(telemetry.CategorySwitch, "workspace.term_env.wsl", "workspace", nil)
						})
					}
					ui.Spacer()

					if len(quickCmds) > 0 {
						btn := ui.ButtonBase().Key("cws-scripts-btn").Style(mygostyle.Height(24), mygostyle.Padding(0, 8), mygostyle.Radius(6), mygostyle.Background(p.AccentSoft), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder), mygostyle.Align(mygostyle.Center), mygostyle.Gap(5), mygostyle.Cursor(mygostyle.CursorPointer)).Label(i18n.T("t_codews_btn_scripts"))
						btn.Children(func() {
							ui.Icon(uikit.IconPlay).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
							ui.Text(i18n.Tf("t_codews_btn_scripts_count", i18n.Args{"count": len(quickCmds)})).
								Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
						})
						btn.Menu(func(menu *ui.Menu) {
							for _, qc := range quickCmds {
								qcCopy := qc
								menu.Item(qcCopy.Label + " (" + qcCopy.Source + ")").Icon(uikit.MenuIconForSVG(uikit.IconPlay)).IconColor(p.Accent).OnClick(uikit.Action(func() {
									m.LaunchWorkspaceTerminal("shell", qcCopy.Command, qcCopy.Label, qcCopy.PreferEnv, false)
								}))
							}
						})
					}
				})

				ui.Row().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(5), mygostyle.Wrap(true)).Children(func() {
					for _, preset := range termkit.BuiltinAgentPresets() {
						pCopy := preset
						lbl := "+ " + pCopy.ShortLabel
						renderWorkspaceAgentQuickBtn(p, "cws-run-"+pCopy.ID, firstNonEmpty(pCopy.BrandIconID, pCopy.ID), lbl, pCopy.ID == "shell", func() {
							m.LaunchWorkspaceTerminal(pCopy.ID, "", "", "", false)
						})
					}
					uikit.RenderPillButton(p, "cws-run-wt", uikit.IconExternalLink, i18n.T("t_agents_action_external_wt_short"), false, func() {
						m.LaunchWorkspaceTerminal("shell", "", "", "", true)
					})
					uikit.RenderPillButton(p, "cws-cmdguide-drawer", uikit.IconBook, i18n.T("t_cmdguide_btn_drawer_short"), m.isCommandGuideDrawerOpen(), func() {
						m.toggleCommandGuideDrawer()
					})
				})
			})
		})

		ui.Row().Unselectable().Style(mygostyle.Height(32), mygostyle.Padding(0, 8), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.Divider), mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
			type termScopeKey struct {
				showAll bool
				filtCnt int
				allCnt  int
				locale  string
			}
			ui.DynamicOn(func() termScopeKey {
				m.termRev.Track()
				_ = m.dockRev.Get()
				_ = m.sidebarRev.Get()
				return termScopeKey{
					showAll: m.codeWS.Data.ShowAllTerminals,
					filtCnt: len(m.workspaceFilteredTerminals()),
					allCnt:  len(m.activeWorkspaceSessions()),
					locale:  i18n.Active(),
				}
			}, func(sk termScopeKey) {
				scopeLbl := i18n.Tf("t_codews_term_scope_proj", i18n.Args{"count": sk.filtCnt})
				if m.IsTerminalOnlyLayout() {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, scopeLbl)
					return
				}
				if sk.showAll {
					scopeLbl = i18n.Tf("t_codews_term_scope_all", i18n.Args{"count": sk.allCnt})
				}
				uikit.RenderToggleChip(p, "cws-tscope", scopeLbl, sk.showAll, func() {
					m.codeWS.Data.ShowAllTerminals = !m.codeWS.Data.ShowAllTerminals
					m.saveCodeWorkspaceAsync()
					m.dockRev.Bump()
				})
			})

			ui.ScrollView().Style(mygostyle.Direction(mygostyle.Horizontal), mygostyle.Overflow(mygostyle.ScrollX), mygostyle.Grow(1), mygostyle.MinWidth(0)).Children(func() {
				type termTabStripKey struct {
					sessHash uint64
					locale   string
				}
				ui.DynamicOn(func() termTabStripKey {
					m.termRev.Track()
					_ = m.dockRev.Get()
					_ = m.sidebarRev.Get()
					sessions := m.workspaceFilteredTerminals()
					activeID := ""
					if activeSess := m.workspaceActiveTerminalSession(); activeSess != nil {
						activeID = activeSess.ID
					}
					return termTabStripKey{
						sessHash: m.hashSessionList(sessions, activeID),
						locale:   i18n.Active(),
					}
				}, func(_ termTabStripKey) {
					sessions := m.workspaceFilteredTerminals()
					activeSess := m.workspaceActiveTerminalSession()
					ui.Row().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(4)).Children(func() {
						for _, s := range sessions {
							sCopy := s
							active := activeSess != nil && sCopy.ID == activeSess.ID
							running := sCopy.hasRunningPane()
							hasAlert := m.hasVisibleTerminalAlert(sCopy)
							dotCol := p.TextMuted
							if hasAlert {
								dotCol = p.Warning
							} else if running {
								dotCol = p.Success
							}

							bgCol := p.Canvas.Alpha(0.6)
							borderCol := p.Border.Alpha(0.65)
							hoverAttr := mygostyle.Hover(mygostyle.Background(p.CardHover), mygostyle.BorderColor(p.BorderStrong))
							if active {
								bgCol = p.Accent
								borderCol = p.Accent
								hoverAttr = mygostyle.Hover(mygostyle.Background(p.Accent), mygostyle.BorderColor(p.Accent))
							} else if hasAlert {
								bgCol = p.Card
								borderCol = p.Warning.Alpha(0.5)
							}

							tbtn := ui.ButtonBase().Key("cwst-"+sCopy.ID).Style(
								mygostyle.Height(24), mygostyle.Padding(0, 8), mygostyle.Radius(6),
								mygostyle.Align(mygostyle.Center), mygostyle.Gap(5), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
								mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
							).Label(sCopy.displayTitle())
							tbtn.Children(func() {
								if hasAlert && !active {
									ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
								} else {
									dc := dotCol
									if active {
										dc = p.AccentText
										if !running {
											dc = p.AccentText.Alpha(0.55)
										}
									}
									ui.Box().Style(uikit.SizeAttr(6, 6), mygostyle.Radius(99), mygostyle.Background(dc), mygostyle.NoShrink(true))
								}
								fg := p.TextSecondary
								fw := 500
								if active {
									fg = p.AccentText
									fw = 700
								} else if hasAlert {
									fg = p.Text
									fw = 600
								}
								ui.Text(uikit.TruncateText(sCopy.displayTitle(), 22)).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(fw))), mygostyle.TextColor(fg), mygostyle.SingleLine(true))

								clsHover := p.DangerSoft
								clsCol := p.TextMuted
								if active {
									clsHover = p.AccentText.Alpha(0.22)
									clsCol = p.AccentText.Alpha(0.8)
								}
								cls := ui.ButtonBase().Key("cwst-cls-"+sCopy.ID).Style(
									uikit.SizeAttr(15, 15), mygostyle.Radius(4), mygostyle.Align(mygostyle.Center),
									mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer),
									mygostyle.Hover(mygostyle.Background(clsHover)),
								).Label(i18n.T("t_common_close"))
								cls.Children(func() {
									ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9, 9), mygostyle.TextColor(clsCol))
								})
								cls.OnClick(uikit.Action(func() {
									m.closeTerminalSession(sCopy.ID)
								}))
							})
							tbtn.OnClick(uikit.Action(func() {
								m.codeWS.ActiveTermID = sCopy.ID
								m.selectTerminalSession(sCopy.ID)
								if m.IsTerminalOnlyLayout() {
									m.selectCardTab(m.findCardHostForSession(sCopy.ID), sCopy.ID)
								}
								m.termRev.Bump()
							}))
						}
					})
				})
			})
		})

		ui.DynamicOn(func() string {
			m.termRev.Track()
			_ = m.dockRev.Get()
			_ = m.sidebarRev.Get()
			if s := m.workspaceActiveTerminalSession(); s != nil {
				return s.ID
			}
			return ""
		}, func(activeID string) {
			if activeID == "" {
				type emptyTermKey struct {
					wslTarget string
					locale    string
				}
				ui.DynamicOn(func() emptyTermKey {
					m.termRev.Track()
					return emptyTermKey{
						wslTarget: firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
						locale:    i18n.Active(),
					}
				}, func(ek emptyTermKey) {
					ui.Column().Selectable().Style(mygostyle.Grow(1), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(10), mygostyle.Padding(20)).Children(func() {
						ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(28, 28), mygostyle.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_codews_term_empty_title")).Style(mygostyle.FontSize(p.FS(13)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text))
						ui.Text(i18n.T("t_codews_term_empty_desc")).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.TextColor(p.TextMuted))
						ui.Row().Style(mygostyle.Gap(7), mygostyle.Wrap(true)).Children(func() {
							uikit.RenderPrimaryAction(p, "cws-te-win", uikit.IconTerminal, i18n.T("t_codews_btn_start_win_dev"), func() {
								m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
							})
							if ek.wslTarget != "" {
								tgt := ek.wslTarget
								uikit.RenderPillButton(p, "cws-te-wsl", uikit.IconSparkle, i18n.T("t_codews_btn_start_wsl_agent"), true, func() {
									m.LaunchWorkspaceTerminal("claude", "", "", tgt, false)
								})
							}
						})
					})
				})
				return
			}
			activeSess := m.workspaceFindSessionByID(activeID)
			if activeSess == nil {
				return
			}
			ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
				m.renderTerminalSplitNode(p, activeSess, activeSess.Root)
			})
		})
	})
}

func (m *Module) renderQuickOpenModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.codeWS.QuickOpen.Open
	}, func() {
		ui.Overlay(func() {
			back := ui.Box().Key("cws-qo-back").Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Left(0), mygostyle.Top(0), mygostyle.Right(0), mygostyle.Bottom(0), mygostyle.Background(p.Backdrop), mygostyle.ZIndex(36), uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				m.codeWS.QuickOpen.Open = false
				m.bumpOverlayVisibility()
			}))

			ui.Column().Key("cws-qo-wrap").Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Left(0), mygostyle.Top(60), mygostyle.Right(0), mygostyle.Align(mygostyle.Center), mygostyle.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-qo-panel").Selectable().Style(mygostyle.Width(m.coreModalWidth(560, 40)), mygostyle.MaxHeight(460), mygostyle.Overflow(mygostyle.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_btn_quick_open"))
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					qoSig := uikit.BindString(&m.codeWS.QuickOpen.Query, func(q string) {
						m.refreshQuickOpenHits(q)
						m.modalRev.Bump()
					})

					ui.Row().Style(mygostyle.Padding(10, 14), mygostyle.Gap(8), mygostyle.Align(mygostyle.Center)).Children(func() {
						ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(14, 14), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))

						inp := ui.TextInputBase(qoSig).
							Placeholder(i18n.T("t_codews_qo_placeholder")).
							OnTextKey(func(k ui.TextKey) bool {
								switch k.Key {
								case ui.KeyEscape:
									uikit.Action(func() {
										m.codeWS.QuickOpen.Open = false
										m.bumpOverlayVisibility()
									})()
									return true
								case ui.KeyDown:
									m.modalRev.Action(func() {
										parsed := codews.ParseQuickOpenQuery(m.codeWS.QuickOpen.Query)
										if parsed.Mode == codews.QuickOpenModeWorkspaceSymbol {
											if m.cwsPower != nil && len(m.cwsPower.WSSymbolHits) > 0 {
												m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx + 1) % len(m.cwsPower.WSSymbolHits)
											}
											return
										}
										if parsed.Mode == codews.QuickOpenModeSymbol {
											if tab := m.activeCodeTab(); tab != nil {
												if syms := codews.FilterDocumentSymbols(m.ensureTabSymbols(tab), parsed.Query, 120); len(syms) > 0 {
													m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx + 1) % len(syms)
												}
											}
											return
										}
										if n := len(m.codeWS.QuickOpen.Hits); n > 0 {
											m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx + 1) % n
										}
									})()
									return true
								case ui.KeyUp:
									m.modalRev.Action(func() {
										parsed := codews.ParseQuickOpenQuery(m.codeWS.QuickOpen.Query)
										if parsed.Mode == codews.QuickOpenModeWorkspaceSymbol {
											if m.cwsPower != nil && len(m.cwsPower.WSSymbolHits) > 0 {
												n := len(m.cwsPower.WSSymbolHits)
												m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx - 1 + n) % n
											}
											return
										}
										if parsed.Mode == codews.QuickOpenModeSymbol {
											if tab := m.activeCodeTab(); tab != nil {
												if syms := codews.FilterDocumentSymbols(m.ensureTabSymbols(tab), parsed.Query, 120); len(syms) > 0 {
													m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx - 1 + len(syms)) % len(syms)
												}
											}
											return
										}
										if n := len(m.codeWS.QuickOpen.Hits); n > 0 {
											m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx - 1 + n) % n
										}
									})()
									return true
								case ui.KeyEnter:
									uikit.Action(func() {
										parsed := codews.ParseQuickOpenQuery(k.Text())
										switch parsed.Mode {
										case codews.QuickOpenModeCommand:
											m.codeWS.QuickOpen.Open = false
											m.bumpOverlayVisibility()
											m.openHostCommandPaletteWithQuery(parsed.Query)
											return
										case codews.QuickOpenModeLine:
											if parsed.HasLineCol {
												if tab := m.activeCodeTab(); tab != nil {
													m.codeWS.QuickOpen.Open = false
													m.openWorkspaceFileAtLine(tab.Path, parsed.Line, parsed.Col)
													m.bumpOverlayVisibility(&m.editorRev)
												}
											}
											return
										case codews.QuickOpenModeSymbol:
											if tab := m.activeCodeTab(); tab != nil {
												syms := codews.FilterDocumentSymbols(m.ensureTabSymbols(tab), parsed.Query, 120)
												if len(syms) > 0 {
													idx := m.codeWS.QuickOpen.SelectedIdx
													if idx < 0 || idx >= len(syms) {
														idx = 0
													}
													m.codeWS.QuickOpen.Open = false
													m.openWorkspaceFileAtLine(tab.Path, syms[idx].Line, 1)
													m.bumpOverlayVisibility(&m.editorRev)
												}
											}
											return
										case codews.QuickOpenModeWorkspaceSymbol:
											if m.cwsPower != nil && len(m.cwsPower.WSSymbolHits) > 0 {
												idx := m.codeWS.QuickOpen.SelectedIdx
												if idx < 0 || idx >= len(m.cwsPower.WSSymbolHits) {
													idx = 0
												}
												sym := m.cwsPower.WSSymbolHits[idx]
												m.codeWS.QuickOpen.Open = false
												m.recordCurrentCursorForNav()
												m.openWorkspaceFileAtLine(sym.AbsPath, sym.Symbol.Line, 1)
												m.bumpOverlayVisibility(&m.editorRev)
											}
											return
										}
										if n := len(m.codeWS.QuickOpen.Hits); n > 0 {
											idx := m.codeWS.QuickOpen.SelectedIdx
											if idx < 0 || idx >= n {
												idx = 0
											}
											hit := m.codeWS.QuickOpen.Hits[idx]
											m.codeWS.QuickOpen.Open = false
											if parsed.HasLineCol {
												m.openWorkspaceFileAtLine(hit.AbsPath, parsed.Line, parsed.Col)
											} else {
												m.recordCurrentCursorForNav()
												m.openWorkspaceFile(hit.AbsPath)
											}
											m.bumpOverlayVisibility(&m.editorRev)
										}
									})()
									return true
								}
								return false
							})
						inp.Key("cws-qo-inp").
							Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.FontSize(p.FS(13)), mygostyle.TextColor(p.Text)).
							Label(i18n.T("t_codews_btn_quick_open"))
						// 若以 '#'/'@'/':'/'>' 触发特定检索模式（如 Ctrl+T 工作区符号），将光标置于前缀末尾，避免首键输入覆盖模式前缀。
						initQ := m.codeWS.QuickOpen.Query
						if len(initQ) == 1 && (initQ == "#" || initQ == "@" || initQ == ":" || initQ == ">") {
							inp.AutoFocus()
							inp.SetTextSelection(1, 1)
						} else {
							uikit.AutoFocusAndSelectAll(inp)
						}
						m.codeWS.QuickOpen.Input = inp

						uikit.RenderPillButton(p, "cws-qo-close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
							m.codeWS.QuickOpen.Open = false
							m.bumpOverlayVisibility()
						})
					})

					ui.Box().Style(mygostyle.Height(1), mygostyle.Width(mygostyle.Fill), mygostyle.Background(p.Divider))

					type quickOpenHitsKey struct {
						query          string
						searching      bool
						selectedIdx    int
						hitsHash       uint64
						wsSymHash      uint64
						wsSymSearching bool
						iconPack       uikit.FileIconPackID
						locale         string
					}
					ui.ScrollView().Style(mygostyle.MaxHeight(360)).Children(func() {
						ui.DynamicOn(func() quickOpenHitsKey {
							m.modalRev.Track()
							h := uint64(fnvOffset64)
							h = fnvMixInt(h, len(m.codeWS.QuickOpen.Hits))
							for _, hit := range m.codeWS.QuickOpen.Hits {
								h = fnvMixStr(h, hit.AbsPath)
							}
							sh := uint64(fnvOffset64)
							wsSearching := false
							if m.cwsPower != nil {
								wsSearching = m.cwsPower.WSSymbolSearching
								sh = fnvMixInt(sh, len(m.cwsPower.WSSymbolHits))
								for _, sym := range m.cwsPower.WSSymbolHits {
									sh = fnvMixStr(sh, sym.AbsPath)
									sh = fnvMixInt(sh, sym.Symbol.Line)
								}
							}
							return quickOpenHitsKey{
								query:          m.codeWS.QuickOpen.Query,
								searching:      m.codeWS.QuickOpen.Searching,
								selectedIdx:    m.codeWS.QuickOpen.SelectedIdx,
								hitsHash:       h,
								wsSymHash:      sh,
								wsSymSearching: wsSearching,
								iconPack:       m.effectiveFileIconPack(),
								locale:         i18n.Active(),
							}
						}, func(qk quickOpenHitsKey) {
							parsed := codews.ParseQuickOpenQuery(qk.query)
							ui.Column().Style(mygostyle.Padding(6, 8), mygostyle.Gap(3)).Children(func() {
								switch parsed.Mode {
								case codews.QuickOpenModeCommand:
									btn := ui.ButtonBase().Key("qo-cmd-handoff").Style(
										mygostyle.Width(mygostyle.Fill), mygostyle.Padding(8, 10), mygostyle.Radius(7),
										mygostyle.Justify(mygostyle.Start), mygostyle.Align(mygostyle.Center),
										mygostyle.Gap(8), mygostyle.Cursor(mygostyle.CursorPointer),
										mygostyle.Background(p.AccentSoft), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder),
									).Label(i18n.T("t_codews_qo_mode_command"))
									btn.Children(func() {
										ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(14, 14), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
										ui.Text(i18n.Tf("t_codews_qo_mode_command_hint", i18n.Args{"query": parsed.Query})).Style(mygostyle.FontSize(p.FS(12)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.Grow(1), mygostyle.SingleLine(true))
									})
									btn.OnClick(uikit.Action(func() {
										m.codeWS.QuickOpen.Open = false
										m.bumpOverlayVisibility()
										m.openHostCommandPaletteWithQuery(parsed.Query)
									}))
									return
								case codews.QuickOpenModeLine:
									tab := m.activeCodeTab()
									if tab == nil {
										ui.Text(i18n.T("t_codews_qo_no_active_file")).Style(mygostyle.FontSize(p.FS(12)), mygostyle.TextColor(p.TextMuted), mygostyle.Padding(14, 10))
										return
									}
									lbl := i18n.T("t_codews_qo_mode_line_prompt")
									if parsed.HasLineCol {
										lbl = i18n.Tf("t_codews_qo_mode_line_jump", i18n.Args{"file": tab.Name, "line": parsed.Line, "col": parsed.Col})
									}
									btn := ui.ButtonBase().Key("qo-line-jump").Style(
										mygostyle.Width(mygostyle.Fill), mygostyle.Padding(8, 10), mygostyle.Radius(7),
										mygostyle.Justify(mygostyle.Start), mygostyle.Align(mygostyle.Center),
										mygostyle.Gap(8), mygostyle.Cursor(mygostyle.CursorPointer),
										mygostyle.Background(p.AccentSoft), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder),
									).Label(lbl)
									btn.Children(func() {
										ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(14, 14), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
										ui.Text(lbl).Style(mygostyle.FontSize(p.FS(12)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.Grow(1), mygostyle.SingleLine(true))
									})
									btn.OnClick(uikit.Action(func() {
										if parsed.HasLineCol {
											m.codeWS.QuickOpen.Open = false
											m.openWorkspaceFileAtLine(tab.Path, parsed.Line, parsed.Col)
											m.bumpOverlayVisibility(&m.editorRev)
										}
									}))
									return
								case codews.QuickOpenModeSymbol:
									tab := m.activeCodeTab()
									if tab == nil {
										ui.Text(i18n.T("t_codews_qo_no_active_file")).Style(mygostyle.FontSize(p.FS(12)), mygostyle.TextColor(p.TextMuted), mygostyle.Padding(14, 10))
										return
									}
									syms := codews.FilterDocumentSymbols(m.ensureTabSymbols(tab), parsed.Query, 120)
									if len(syms) == 0 {
										ui.Text(i18n.T("t_codews_outline_empty")).Style(mygostyle.FontSize(p.FS(12)), mygostyle.TextColor(p.TextMuted), mygostyle.Padding(14, 10))
										return
									}
									if m.codeWS.QuickOpen.SelectedIdx < 0 || m.codeWS.QuickOpen.SelectedIdx >= len(syms) {
										m.codeWS.QuickOpen.SelectedIdx = 0
									}
									for idx, sym := range syms {
										sCopy := sym
										isSel := idx == m.codeWS.QuickOpen.SelectedIdx
										bgCol, bdCol := mygostyle.Transparent, mygostyle.Transparent
										hov := mygostyle.Hover(mygostyle.Background(p.CardHover))
										if isSel {
											bgCol, bdCol = p.AccentSoft, p.AccentBorder
											hov = mygostyle.Hover(mygostyle.Background(p.AccentSoft))
										}
										lbl, bBg, bFg := symbolKindBadge(p, sCopy.Kind)
										row := ui.ButtonBase().Key(fmt.Sprintf("qosym-%d-%s", sCopy.Line, sCopy.Name)).Style(
											mygostyle.Width(mygostyle.Fill), mygostyle.Padding(6, 10), mygostyle.Radius(7),
											mygostyle.Justify(mygostyle.Start), mygostyle.Align(mygostyle.Center),
											mygostyle.Gap(7), mygostyle.Cursor(mygostyle.CursorPointer),
											mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(bdCol), hov,
										).Label(sCopy.Name)
										row.Children(func() {
											ui.Box().Style(uikit.SizeAttr(17, 17), mygostyle.Radius(4), mygostyle.Background(bBg), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
												ui.Text(lbl).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoFW(700))), mygostyle.TextColor(bFg))
											})
											ui.Text(sCopy.Name).Style(mygostyle.FontSize(p.FS(12)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.Grow(1), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
											ui.Textf(":%d", sCopy.Line).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
										})
										row.OnClick(uikit.Action(func() {
											m.codeWS.QuickOpen.Open = false
											m.openWorkspaceFileAtLine(tab.Path, sCopy.Line, 1)
											m.bumpOverlayVisibility(&m.editorRev)
										}))
									}
									return
								case codews.QuickOpenModeWorkspaceSymbol:
									var wsSyms []codews.WorkspaceSymbolHit
									if m.cwsPower != nil {
										wsSyms = m.cwsPower.WSSymbolHits
									}
									if len(wsSyms) == 0 {
										msg := i18n.T("t_codews_ws_sym_empty")
										if qk.wsSymSearching {
											msg = i18n.T("t_codews_qo_searching")
										}
										ui.Text(msg).Style(mygostyle.FontSize(p.FS(12)), mygostyle.TextColor(p.TextMuted), mygostyle.Padding(14, 10))
										return
									}
									if m.codeWS.QuickOpen.SelectedIdx < 0 || m.codeWS.QuickOpen.SelectedIdx >= len(wsSyms) {
										m.codeWS.QuickOpen.SelectedIdx = 0
									}
									for idx, sym := range wsSyms {
										sCopy := sym
										isSel := idx == m.codeWS.QuickOpen.SelectedIdx
										bgCol, bdCol := mygostyle.Transparent, mygostyle.Transparent
										hov := mygostyle.Hover(mygostyle.Background(p.CardHover))
										if isSel {
											bgCol, bdCol = p.AccentSoft, p.AccentBorder
											hov = mygostyle.Hover(mygostyle.Background(p.AccentSoft))
										}
										lbl, bBg, bFg := symbolKindBadge(p, sCopy.Symbol.Kind)
										row := ui.ButtonBase().Key(fmt.Sprintf("qowssym-%d-%s-%d", idx, sCopy.AbsPath, sCopy.Symbol.Line)).Style(
											mygostyle.Width(mygostyle.Fill), mygostyle.Padding(6, 10), mygostyle.Radius(7),
											mygostyle.Justify(mygostyle.Start), mygostyle.Align(mygostyle.Center),
											mygostyle.Gap(7), mygostyle.Cursor(mygostyle.CursorPointer),
											mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(bdCol), hov,
										).Label(sCopy.Symbol.Name)
										row.Children(func() {
											ui.Box().Style(uikit.SizeAttr(17, 17), mygostyle.Radius(4), mygostyle.Background(bBg), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
												ui.Text(lbl).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoFW(700))), mygostyle.TextColor(bFg))
											})
											ui.Text(sCopy.Symbol.Name).Style(mygostyle.FontSize(p.FS(12)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.NoShrink(true)).Direction(ui.LeftToRight)
											ui.Text(fmt.Sprintf("%s:%d", sCopy.RelPath, sCopy.Symbol.Line)).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()), mygostyle.TextColor(p.TextMuted), mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
										})
										row.OnClick(uikit.Action(func() {
											m.codeWS.QuickOpen.Open = false
											m.recordCurrentCursorForNav()
											m.openWorkspaceFileAtLine(sCopy.AbsPath, sCopy.Symbol.Line, 1)
											m.bumpOverlayVisibility(&m.editorRev)
										}))
									}
									return
								}
								if len(m.codeWS.QuickOpen.Hits) == 0 {
									msg := i18n.T("t_codews_qo_empty")
									if m.codeWS.QuickOpen.Searching {
										msg = i18n.T("t_codews_qo_searching")
									}
									ui.Text(msg).Style(mygostyle.FontSize(p.FS(12)), mygostyle.TextColor(p.TextMuted), mygostyle.Padding(14, 10))
									return
								}
								if m.codeWS.QuickOpen.SelectedIdx < 0 || m.codeWS.QuickOpen.SelectedIdx >= len(m.codeWS.QuickOpen.Hits) {
									m.codeWS.QuickOpen.SelectedIdx = 0
								}

								for idx, hit := range m.codeWS.QuickOpen.Hits {
									hCopy := hit
									isSel := idx == m.codeWS.QuickOpen.SelectedIdx
									bgCol := mygostyle.Transparent
									borderCol := mygostyle.Transparent
									hoverAttr := mygostyle.Hover(mygostyle.Background(p.CardHover))
									if isSel {
										bgCol = p.AccentSoft
										borderCol = p.AccentBorder
										hoverAttr = mygostyle.Hover(mygostyle.Background(p.AccentSoft))
									}
									row := ui.ButtonBase().Key("qohit-"+hCopy.AbsPath).Style(
										mygostyle.Width(mygostyle.Fill), mygostyle.Padding(7, 10), mygostyle.Radius(7),
										mygostyle.Justify(mygostyle.Start), mygostyle.Align(mygostyle.Center),
										mygostyle.Gap(8), mygostyle.Cursor(mygostyle.CursorPointer),
										mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
									).Label(hCopy.RelPath)
									row.Children(func() {
										m.renderFileIcon(p, hCopy.FileName, 14.5)
										ui.Text(hCopy.FileName).Style(mygostyle.FontSize(p.FS(12)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.SingleLine(true))
										if parsed.HasLineCol {
											uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf(":%d:%d", parsed.Line, parsed.Col))
										}
										ui.Text(hCopy.FolderName+"/"+hCopy.RelPath).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())), mygostyle.TextColor(p.TextMuted), mygostyle.Grow(1), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
									})
									row.OnClick(uikit.Action(func() {
										m.codeWS.QuickOpen.Open = false
										if parsed.HasLineCol {
											m.openWorkspaceFileAtLine(hCopy.AbsPath, parsed.Line, parsed.Col)
										} else {
											m.recordCurrentCursorForNav()
											m.openWorkspaceFile(hCopy.AbsPath)
										}
										m.bumpOverlayVisibility(&m.editorRev)
									}))
								}
							})
						})
					})
				})
			})
		})
	})
}
