package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func (m *Module) renderSidebarModeSwitch(c *ui.Context, p uikit.Palette) {
	isWS := m.isWorkspaceMode()
	ui.Row(c).Unselectable().Padding(7, 8, 5, 8).Gap(5).Shrink(0).Children(func() {
		renderModeBtn := func(key, mode string, icon *ui.SVG, label string, active bool) {
			btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(28).Padding(0, 7).Radius(max(5, p.ControlRadius)).
				Center().Gap(5).Cursor(ui.CursorPointer).Label(label)
			if active {
				btn.Background(p.NavActiveBg).Border(1, p.NavActiveBorder)
			} else if btn.Hovered() {
				btn.Background(p.NavHoverBg).Border(1, p.NavDivider)
			} else {
				btn.Background(ui.Transparent).Border(1, p.NavDivider.Alpha(0.75))
			}
			fg := p.NavTextSecondary
			ic := p.NavTextMuted
			fw := 500
			if active {
				fg = p.NavActiveText
				ic = p.NavActiveAccent
				fw = 700
			}
			btn.Children(func() {
				ui.Icon(c, icon).Size(12.5, 12.5).TextColor(ic).Shrink(0)
				ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
			})
			if btn.Clicked() {
				m.setSidebarMode(mode)
			}
		}
		renderModeBtn("sb-mode-ws", "workspace", uikit.IconCode, i18n.T("t_codews_mode_workbench"), isWS)
		renderModeBtn("sb-mode-con", "console", uikit.IconSliders, i18n.T("t_codews_mode_console"), !isWS)
	})
	ui.Box(c).Height(1).FillWidth().Background(p.NavDivider)
}

func (m *Module) renderCodeWorkspaceSidebar(c *ui.Context, p uikit.Palette) {
	bar := c.TitleBar()
	barH := effectiveTopBarHeight(bar)

	brandRow := ui.Row(c).Unselectable().Height(barH).Shrink(0).Gap(9).AlignItems(ui.Center).Clip().DragWindow()
	if m.isRTL() && bar.Right > 0 {
		brandRow.PaddingLeft(10).PaddingRight(bar.Right + 8)
	} else {
		brandRow.Padding(0, 12)
	}
	brandRow.Children(func() {
		ui.Box(c).Size(26, 26).Radius(p.ControlRadius).Center().Shadow(0, 2, 6, 0, p.ShadowCard).Shrink(0).Children(func() {
			ui.Image(c, uikit.IconBrand).Size(26, 26)
		})
		if !(m.isRTL() && bar.Right > 0) {
			ui.Column(c).Grow(1).MinWidth(0).Gap(0).Children(func() {
				ui.Text(c, "AGENTDECK").FontSize(p.FS(12.5)).FontWeight(p.FW(700)).LetterSpacing(1.1).TextColor(p.NavText).SingleLine()
				ui.Text(c, i18n.T("t_codews_sidebar_subtitle")).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(p.NavTextMuted).SingleLine()
			})
		}
	})
	ui.Box(c).Height(1).FillWidth().Background(p.NavDivider)

	m.renderSidebarModeSwitch(c, p)
	m.renderWorkspaceSwitcherBar(c, p)

	ui.Row(c).Disabled(m.workspaceChangesBlocked()).Unselectable().Padding(4, 8, 4, 8).Gap(5).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
		if uikit.RenderPillButton(c, p, "cws-add-dir", uikit.IconFolderPlus, i18n.T("t_codews_btn_add_folder"), false) {
			m.BrowseAndAddWorkspaceFolderAsync()
		}
		if uikit.RenderPillButton(c, p, "cws-imp-ws", uikit.IconLayers, i18n.T("t_codews_btn_import_ws"), false) {
			m.OpenWorkspaceImportModal()
		}
	})

	ui.Row(c).Padding(2, 8, 6, 8).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Height(27).Padding(0, 8).Gap(5).Radius(7).
			Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
			ui.TextInputBase(c.Key("cws-tree-filter"), &m.codeWS.TreeFilter).
				Grow(1).MinWidth(0).FontSize(p.FS(11.5)).TextColor(p.Text).
				Placeholder(i18n.T("t_codews_filter_placeholder")).Label(i18n.T("t_codews_filter_aria"))
			if m.codeWS.TreeFilter != "" {
				clr := ui.ButtonBase(c.Key("cws-tree-filter-clr")).Size(16, 16).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_clear"))
				clr.Children(func() {
					ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
				})
				if clr.Clicked() {
					m.codeWS.TreeFilter = ""
				}
			}
		})
		if uikit.RenderPillButton(c, p, "cws-refresh", uikit.IconRefresh, i18n.T("t_common_refresh"), false) {
			m.RefreshCodeWorkspaceTree()
		}
	})

	folders := m.sortedCodeFolders()
	dropContainer := ui.Column(c.Key("cws-tree-dropzone")).Unselectable().Grow(1).MinHeight(0).FillWidth()
	fileDragOver := dropContainer.FileDragOver()
	if dropped := dropContainer.DroppedFiles(); len(dropped) > 0 {
		m.HandleWorkspaceSidebarDroppedPaths(dropped)
	}
	if fileDragOver {
		dropContainer.Background(p.NavActiveBg.Alpha(0.65)).Border(1.5, p.Accent)
	}

	dropContainer.Children(func() {
		if fileDragOver {
			ui.Row(c).FillWidth().Padding(7, 10).Gap(6).Background(p.AccentSoft).
				BorderWidth(0, 0, 1, 0).BorderColor(p.AccentBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconUpload).Size(13, 13).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_codews_drop_folders_hint")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Accent).Grow(1).SingleLine()
			})
		}

		ui.Scroll(c).Unselectable().Grow(1).MinHeight(0).FillWidth().Children(func() {
			if len(folders) == 0 {
				ui.Column(c).Padding(18, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconFolder).Size(24, 24).TextColor(p.NavTextMuted)
					ui.Text(c, i18n.T("t_codews_empty_folders_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.NavText)
					ui.Text(c, i18n.T("t_codews_empty_folders_desc")).FontSize(p.FS(10.5)).TextColor(p.NavTextMuted)
				})
				return
			}
			indexByID := make(map[string]int, len(folders))
			for idx, f := range folders {
				indexByID[f.ID] = idx
			}
			ui.Column(c).Padding(2, 6, 12, 6).Gap(2).Children(func() {
				for idx, f := range folders {
					m.renderWorkspaceRootNode(c, p, f, idx, indexByID)
				}
			})
		})
	})

	ui.Box(c).Height(1).FillWidth().Background(p.NavDivider)
	ui.Column(c).Padding(8).Gap(2).Shrink(0).Children(func() {
		packName := "Material"
		nextPack := uikit.FileIconPackCatppuccin
		if m.effectiveFileIconPack() == uikit.FileIconPackCatppuccin {
			packName = "Catppuccin"
			nextPack = uikit.FileIconPackMaterial
		}
		renderSidebarAction(c, p, "ws-icon-pack", i18n.Tf("t_codews_icon_pack_btn", i18n.Args{"pack": packName}), uikit.IconPalette, func() {
			m.updateConfig(func(cfg *appcfg.Config) {
				cfg.FileIconTheme = string(nextPack)
			})
			m.saveAppConfigAsync()
			m.trackFeature(telemetry.CategorySwitch, "settings.file_icon_theme", "workspace", map[string]string{"pack": string(nextPack)})
		})
		renderSidebarAction(c, p, "ws-open-settings", i18n.T("t_nav_action_settings"), uikit.IconSettings, func() {
			m.openSettingsPage("")
		})
	})
}

func (m *Module) renderWorkspaceSwitcherBar(c *ui.Context, p uikit.Palette) {
	wsName := m.activeWorkspaceDisplayName()
	wsFile := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)

	ui.Row(c).Unselectable().Padding(6, 8, 2, 8).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
		btn := ui.ButtonBase(c.Key("cws-ws-switcher")).Disabled(m.workspaceChangesBlocked()).Grow(1).MinWidth(0).Height(28).Padding(0, 8).Radius(7).
			Justify(ui.Start).AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(wsName)
		if btn.Hovered() {
			btn.Background(p.NavActiveBg).Border(1, p.NavActiveBorder)
		} else {
			btn.Background(p.NavActiveBg.Alpha(0.75)).Border(1, p.NavDivider)
		}
		btn.Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(12, 12).TextColor(p.NavActiveAccent).Shrink(0)
			ui.Text(c, wsName).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.NavText).Grow(1).SingleLine()
			ui.Textf(c, "%d", len(m.codeWS.Data.Folders)).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.NavTextMuted).Shrink(0)
			ui.Icon(c, uikit.IconChevronDown).Size(10.5, 10.5).TextColor(p.NavTextMuted).Shrink(0)
		})

		btn.Menu(func(menu *ui.Menu) {
			seen := map[string]bool{}
			if len(m.codeWS.ManagedWorkspaces) > 0 {
				for _, ws := range m.codeWS.ManagedWorkspaces {
					wsCopy := ws
					seen[codews.PathKey(wsCopy.Path)] = true
					prefix := "   "
					if wsFile != "" && equalPath(wsFile, wsCopy.Path) {
						prefix = "✓ "
					}
					lbl := fmt.Sprintf("%s%s (%d)", prefix, wsCopy.Name, wsCopy.FolderCount)
					if menu.Item(lbl).Chosen() {
						m.SwitchWorkspaceFileAsync(wsCopy.Path)
					}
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
					prefix := "   "
					if wsFile != "" && equalPath(wsFile, rpCopy) {
						prefix = "✓ "
					}
					lbl := prefix + filepath.Base(rpCopy)
					if menu.Item(lbl).Chosen() {
						m.SwitchWorkspaceFileAsync(rpCopy)
					}
				}
			}

			if len(m.codeWS.ManagedWorkspaces) > 0 || len(extRecent) > 0 {
				menu.Separator()
			}
			if menu.Item(i18n.T("t_codews_menu_new_ws")).Chosen() {
				m.OpenCreateWorkspaceModal()
			}
			if menu.Item(i18n.T("t_codews_menu_open_ws_file")).Chosen() {
				m.OpenWorkspaceFileDialogAsync()
			}
			if menu.Item(i18n.T("t_codews_menu_import_ws_dialog")).Chosen() {
				m.OpenWorkspaceImportModal()
			}
			menu.Separator()
			if menu.Item(i18n.T("t_codews_menu_save_ws_as")).Chosen() {
				m.SaveWorkspaceAsDialogAsync()
			}
			if menu.Item(i18n.T("t_codews_menu_export_vscode")).Chosen() {
				m.ExportVSCodeWorkspaceDialogAsync()
			}
			if wsFile != "" {
				if menu.Item(i18n.T("t_codews_menu_reveal_ws_file")).Chosen() {
					_ = registry.OpenInExplorer(wsFile)
				}
			}
		})

		m.renderWorkspaceSortMenuButton(c, p)
	})

	if m.codeWS.ActiveFileCorrupt {
		ui.Column(c.Key("cws-corrupt-banner")).Unselectable().Padding(6, 8).Gap(5).
			Background(p.DangerSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Danger.Alpha(0.35)).Shrink(0).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(12, 12).TextColor(p.Danger).Shrink(0)
				ui.Text(c, i18n.T("t_codews_corrupt_banner_title")).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.Danger).Grow(1).SingleLine()
			})
			if m.codeWS.ActiveFileLoadErr != "" {
				ui.Text(c, m.codeWS.ActiveFileLoadErr).FontSize(p.FS(10)).TextColor(p.TextSecondary).SingleLine()
			}
			ui.Row(c).Gap(5).Wrap().Children(func() {
				if uikit.RenderPillButton(c, p, "cws-corrupt-reload", uikit.IconRefresh, i18n.T("t_codews_btn_reload_file"), false) {
					m.RefreshCodeWorkspaceTree()
				}
				if m.codeWS.ActiveCorruptPath != "" {
					if uikit.RenderPillButton(c, p, "cws-corrupt-reveal", uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false) {
						_ = registry.OpenInExplorer(m.codeWS.ActiveCorruptPath)
					}
				}
			})
		})
	}
}

func (m *Module) renderWorkspaceSortMenuButton(c *ui.Context, p uikit.Palette) {
	curMode := m.codeWS.Data.FolderSortMode
	active := curMode != codews.FolderSortManual
	btn := ui.ButtonBase(c.Key("cws-sort-btn")).Disabled(m.workspaceChangesBlocked()).Height(28).Padding(0, 8).Radius(7).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(i18n.T("t_codews_btn_sort")).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.NavHoverBg).Border(1, p.NavDivider)
	} else {
		btn.Background(ui.Transparent).Border(1, p.NavDivider)
	}
	fg := p.NavTextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		ui.Icon(c, uikit.IconSliders).Size(11, 11).TextColor(fg).Shrink(0)
		ui.Text(c, i18n.T("t_codews_btn_sort")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	btn.Menu(func(menu *ui.Menu) {
		modes := []codews.FolderSortMode{
			codews.FolderSortManual,
			codews.FolderSortNameAsc,
			codews.FolderSortNameDesc,
			codews.FolderSortRecent,
			codews.FolderSortPath,
		}
		for _, mode := range modes {
			modeCopy := mode
			prefix := "   "
			if curMode == modeCopy {
				prefix = "✓ "
			}
			if menu.Item(prefix + m.folderSortModeLabel(modeCopy)).Chosen() {
				m.SetWorkspaceFolderSortMode(modeCopy)
			}
		}
		menu.Separator()
		if menu.Item(i18n.T("t_codews_sort_apply_name_asc")).Chosen() {
			m.ApplyPermanentWorkspaceFolderSort(codews.FolderSortNameAsc)
		}
		if menu.Item(i18n.T("t_codews_sort_apply_name_desc")).Chosen() {
			m.ApplyPermanentWorkspaceFolderSort(codews.FolderSortNameDesc)
		}
	})
}

func (m *Module) renderWorkspaceRootNode(c *ui.Context, p uikit.Palette, f codews.WorkspaceFolder, curIdx int, indexByID map[string]int) {
	isActive := f.ID == m.codeWS.Data.ActiveFolderID
	expanded := m.codeWS.Data.ExpandedDirs[f.Path]
	runTerms := m.runningTermCountForFolder(f)

	topLine := ui.Box(c.Key("cws-drop-top-" + f.ID)).FillWidth().Height(0).Radius(99)

	btn := ui.ButtonBase(c.Key("cws-root-"+f.ID)).FillWidth().Height(28).Padding(0, 7).Radius(6).
		Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(f.Name)
	if !m.workspaceChangesBlocked() {
		btn.Drag(workspaceFolderDrag{ID: f.ID})
	}

	dragOverInsertTop := false
	dragOverInsertBottom := false
	if src, over := ui.DragOver[workspaceFolderDrag](btn); over && src.ID != "" && src.ID != f.ID {
		if srcIdx, ok := indexByID[src.ID]; ok && srcIdx < curIdx {
			dragOverInsertBottom = true
		} else {
			dragOverInsertTop = true
		}
	}
	if src, dropped := ui.Drop[workspaceFolderDrag](btn); dropped && src.ID != "" && src.ID != f.ID {
		insertAfter := false
		if srcIdx, ok := indexByID[src.ID]; ok && srcIdx < curIdx {
			insertAfter = true
		}
		m.ReorderWorkspaceFolder(src.ID, f.ID, insertAfter)
	}

	if dragOverInsertTop {
		topLine.Height(2).Background(p.Accent)
	}

	if btn.Dragging() {
		btn.Background(p.NavHoverBg.Alpha(0.45)).Border(1, p.AccentBorder)
	} else if isActive {
		btn.Background(p.NavActiveBg).Border(1, p.NavActiveBorder)
	} else if btn.Hovered() {
		btn.Background(p.NavHoverBg)
	}

	fg := p.NavTextSecondary
	fw := 600
	if isActive {
		fg = p.NavActiveText
		fw = 700
	}
	btn.Children(func() {
		chev := uikit.IconChevronRight
		if expanded {
			chev = uikit.IconChevronDown
		}
		ui.Icon(c, chev).Size(11, 11).TextColor(p.NavTextMuted).Shrink(0)
		m.renderFolderIcon(c, p, f.Name, true, expanded, 15)
		if f.Pinned {
			ui.Icon(c, uikit.IconPin).Size(10, 10).TextColor(p.NavActiveAccent).Shrink(0)
		}
		ui.Text(c, f.Name).FontSize(p.FS(12)).FontWeight(p.FW(fw)).TextColor(fg).Grow(1).SingleLine()
		m.renderWorkspaceFolderGitBadge(c, p, f.Path)
		if runTerms > 0 {
			ui.Row(c).Padding(1, 5).Radius(99).Background(p.SuccessSoft).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Box(c).Size(5, 5).Radius(99).Background(p.Success)
				ui.Textf(c, "%d", runTerms).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Success)
			})
		}
	})

	botLine := ui.Box(c.Key("cws-drop-bot-" + f.ID)).FillWidth().Height(0).Radius(99)
	if dragOverInsertBottom {
		botLine.Height(2).Background(p.Accent)
	}

	if btn.Clicked() {
		m.codeWS.Data.ActiveFolderID = f.ID
		nowTS := time.Now().UTC().Format(time.RFC3339)
		for i := range m.codeWS.Data.Folders {
			if m.codeWS.Data.Folders[i].ID == f.ID {
				m.codeWS.Data.Folders[i].LastOpenedAt = nowTS
				break
			}
		}
		m.ensureQuickCmdsLoaded(f.Path)
		m.toggleWorkspaceDirExpanded(f.Path)
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.select", "workspace", nil)
	}

	btn.ContextMenu(func(menu *ui.Menu) {
		pinLbl := i18n.T("t_codews_menu_pin")
		if f.Pinned {
			pinLbl = i18n.T("t_codews_menu_unpin")
		}
		if menu.Item(pinLbl).Disabled(m.workspaceChangesBlocked()).Chosen() {
			m.TogglePinWorkspaceFolder(f.ID)
		}
		if menu.Item(i18n.T("t_codews_menu_move_up")).Disabled(m.workspaceChangesBlocked()).Chosen() {
			m.StepWorkspaceFolder(f.ID, -1)
		}
		if menu.Item(i18n.T("t_codews_menu_move_down")).Disabled(m.workspaceChangesBlocked()).Chosen() {
			m.StepWorkspaceFolder(f.ID, 1)
		}
		if menu.Item(i18n.T("t_codews_menu_move_top")).Disabled(m.workspaceChangesBlocked()).Chosen() {
			m.MoveWorkspaceFolderEdge(f.ID, true)
		}
		if menu.Item(i18n.T("t_codews_menu_move_bottom")).Disabled(m.workspaceChangesBlocked()).Chosen() {
			m.MoveWorkspaceFolderEdge(f.ID, false)
		}
		if menu.Item(i18n.T("t_codews_menu_rename_alias")).Disabled(m.workspaceChangesBlocked()).Chosen() {
			m.OpenRenameWorkspaceFolderModal(f.ID)
		}
		menu.Separator()
		if menu.Item(i18n.T("t_codews_menu_new_file")).Chosen() {
			m.OpenTreeNewFileModal(f.Path)
		}
		if menu.Item(i18n.T("t_codews_menu_new_folder")).Chosen() {
			m.OpenTreeNewFolderModal(f.Path)
		}
		if menu.Item(i18n.T("t_codews_btn_git_review")).Chosen() {
			m.OpenGitReviewModal(f.Path)
		}
		if menu.Item(i18n.T("t_codews_btn_worktrees")).Chosen() {
			m.OpenWorktreeManagerModal(f.Path)
		}
		menu.Separator()
		if menu.Item(i18n.T("t_codews_menu_open_win_shell")).Chosen() {
			m.codeWS.Data.ActiveFolderID = f.ID
			m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
		}
		wslProfs := m.workspaceAvailableWSLProfiles()
		if len(wslProfs) > 0 {
			if menu.Item(i18n.T("t_codews_menu_open_wsl_claude")).Chosen() {
				m.codeWS.Data.ActiveFolderID = f.ID
				m.LaunchWorkspaceTerminal("claude", "", "", "wsl:"+wslProfs[0].Distro, false)
			}
		}
		if menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Chosen() {
			m.CopyTreeEntryPath(f.Path, f.Path, false)
		}
		if menu.Item(i18n.T("t_codews_menu_open_vscode")).Chosen() {
			_ = registry.OpenInVSCode(registry.VSCodeOpenOptions{Path: f.Path})
		}
		if menu.Item(i18n.T("t_codews_menu_reveal_dir")).Chosen() {
			_ = registry.OpenInExplorer(f.Path)
		}
		menu.Separator()
		if menu.Item(i18n.T("t_codews_menu_remove_folder")).Disabled(m.workspaceChangesBlocked()).Chosen() {
			m.RemoveWorkspaceFolder(f.ID)
		}
	})

	if expanded {
		m.ensureDirLoaded(f.Path)
		m.renderWorkspaceDirChildren(c, p, f.ID, f.Path, f.Path, 1)
	}
}

func (m *Module) renderWorkspaceDirChildren(c *ui.Context, p uikit.Palette, folderID, rootPath, dirPath string, depth int) {
	if depth > 40 {
		return
	}
	if errMsg := m.codeWS.DirErrors[dirPath]; errMsg != "" {
		ui.Text(c, errMsg).FontSize(p.FS(10)).TextColor(p.Danger).PaddingLeft(float32(depth*12 + 12)).SingleLine()
		return
	}
	entries, loaded := m.codeWS.DirCache[dirPath]
	if !loaded {
		if m.codeWS.DirLoading[dirPath] {
			ui.Text(c, i18n.T("t_common_loading")).FontSize(p.FS(10.5)).TextColor(p.NavTextMuted).
				PaddingLeft(float32(depth*12 + 12)).SingleLine()
		}
		return
	}
	if len(entries) == 0 {
		return
	}
	visible := make([]codews.DirEntry, 0, len(entries))
	for _, ent := range entries {
		if ent.Hidden && !m.codeWS.Data.ShowHiddenFiles {
			continue
		}
		visible = append(visible, ent)
	}
	if len(visible) == 0 {
		return
	}
	limit := 120
	if custom := m.codeWS.DirDisplayLimit[dirPath]; custom > limit {
		limit = custom
	}
	if limit > len(visible) {
		limit = len(visible)
	}
	indent := float32(min(depth, 16)*12 + 8)
	buildEntryMenu := func(ent codews.DirEntry) func(menu *ui.Menu) {
		parentDir := filepath.Dir(ent.Path)
		if ent.IsDir {
			parentDir = ent.Path
		}
		return func(menu *ui.Menu) {
			if menu.Item(i18n.T("t_codews_menu_new_file")).Chosen() {
				m.OpenTreeNewFileModal(parentDir)
			}
			if menu.Item(i18n.T("t_codews_menu_new_folder")).Chosen() {
				m.OpenTreeNewFolderModal(parentDir)
			}
			if menu.Item(i18n.T("t_codews_menu_rename_entry")).Chosen() {
				m.OpenTreeRenameModal(ent.Path, ent.IsDir)
			}
			if menu.Item(i18n.T("t_codews_menu_delete_entry")).Chosen() {
				m.ConfirmDeleteTreeEntry(ent.Path, ent.IsDir)
			}
			menu.Separator()
			if menu.Item(i18n.T("t_codews_menu_copy_rel_path")).Chosen() {
				m.CopyTreeEntryPath(rootPath, ent.Path, true)
			}
			if menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Chosen() {
				m.CopyTreeEntryPath(rootPath, ent.Path, false)
			}
			if menu.Item(i18n.T("t_codews_menu_reveal_dir")).Chosen() {
				m.RevealTreeEntryInExplorer(ent.Path)
			}
			menu.Separator()
			if menu.Item(i18n.T("t_codews_menu_open_agent_here")).Chosen() {
				m.LaunchAgentTerminalInDir(folderID, parentDir, "", "")
			}
			if menu.Item(i18n.T("t_codews_menu_open_shell_here")).Chosen() {
				m.LaunchAgentTerminalInDir(folderID, parentDir, "shell", "")
			}
		}
	}
	for i := 0; i < limit; i++ {
		ent := visible[i]
		relPath := ent.Name
		if rootPath != "" {
			if r, err := filepath.Rel(rootPath, ent.Path); err == nil && !strings.HasPrefix(r, "..") {
				relPath = filepath.ToSlash(r)
			}
		}
		gitCode, gitCol := m.workspaceFileGitBadge(rootPath, relPath)
		if ent.IsDir {
			exp := m.codeWS.Data.ExpandedDirs[ent.Path]
			row := ui.ButtonBase(c.Key("cws-d-" + ent.Path)).FillWidth().Height(24).PaddingLeft(indent).PaddingRight(6).Radius(5).
				Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(ent.Name)
			if row.Hovered() {
				row.Background(p.NavHoverBg)
			}
			dirFg := p.NavTextSecondary
			if gitCode != "" && gitCol != (ui.Color{}) {
				dirFg = gitCol
			}
			row.Children(func() {
				chev := uikit.IconChevronRight
				if exp {
					chev = uikit.IconChevronDown
				}
				ui.Icon(c, chev).Size(10, 10).TextColor(p.NavTextMuted).Shrink(0)
				m.renderFolderIcon(c, p, ent.Name, false, exp, 14)
				ui.Text(c, ent.Name).FontSize(p.FS(11.5)).TextColor(dirFg).Grow(1).SingleLine()
				if gitCode != "" {
					badgeCol := gitCol
					if badgeCol == (ui.Color{}) {
						badgeCol = p.Accent
					}
					ui.Text(c, gitCode).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.FW(700)).TextColor(badgeCol).Shrink(0).SingleLine()
				}
			})
			row.ContextMenu(buildEntryMenu(ent))
			if row.Clicked() {
				m.codeWS.Data.ActiveFolderID = folderID
				m.toggleWorkspaceDirExpanded(ent.Path)
			}
			if exp {
				m.ensureDirLoaded(ent.Path)
				m.renderWorkspaceDirChildren(c, p, folderID, rootPath, ent.Path, depth+1)
			}
			continue
		}

		activeFile := equalPath(m.codeWS.ActiveTabPath, ent.Path)
		row := ui.ButtonBase(c.Key("cws-f-" + ent.Path)).FillWidth().Height(24).PaddingLeft(indent + 12).PaddingRight(6).Radius(5).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(ent.Name)
		if activeFile {
			row.Background(p.NavActiveBg)
		} else if row.Hovered() {
			row.Background(p.NavHoverBg)
		}
		fg := p.NavTextSecondary
		fw := 400
		if activeFile {
			fg = p.NavActiveText
			fw = 600
		} else if gitCode != "" && gitCol != (ui.Color{}) {
			fg = gitCol
		}
		row.Children(func() {
			m.renderFileIcon(c, p, ent.Name, 14)
			ui.Text(c, ent.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(fw)).TextColor(fg).Grow(1).SingleLine()
			if gitCode != "" {
				badgeCol := gitCol
				if badgeCol == (ui.Color{}) {
					badgeCol = p.Accent
				}
				ui.Text(c, gitCode).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.FW(700)).TextColor(badgeCol).Shrink(0).SingleLine()
			}
		})
		row.ContextMenu(buildEntryMenu(ent))
		if row.Clicked() {
			m.codeWS.Data.ActiveFolderID = folderID
			m.openWorkspaceFile(ent.Path)
		}
	}
	if remaining := len(visible) - limit; remaining > 0 {
		moreLbl := i18n.Tf("t_codews_tree_show_more", i18n.Args{"count": remaining})
		moreBtn := ui.ButtonBase(c.Key("cws-more-" + dirPath)).FillWidth().Height(24).PaddingLeft(indent + 12).PaddingRight(8).Radius(5).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(moreLbl)
		if moreBtn.Hovered() {
			moreBtn.Background(p.NavHoverBg)
		}
		moreBtn.Children(func() {
			ui.Icon(c, uikit.IconPlus).Size(10, 10).TextColor(p.Accent).Shrink(0)
			ui.Text(c, moreLbl).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
		})
		if moreBtn.Clicked() {
			if m.codeWS.DirDisplayLimit == nil {
				m.codeWS.DirDisplayLimit = map[string]int{}
			}
			m.codeWS.DirDisplayLimit[dirPath] = limit + 200
		}
	}
}

func (m *Module) renderCodeWorkspaceMainArea(c *ui.Context, p uikit.Palette) {
	af := m.activeCodeFolder()
	if af != nil {
		m.ensureQuickCmdsLoaded(af.Path)
	}

	ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
		activeFolderPath := ""
		if af != nil {
			activeFolderPath = af.Path
		}
		ui.Row(c).Unselectable().Padding(6, 12).Gap(6).AlignItems(ui.Center).Wrap().
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			if af != nil {
				m.renderFolderIcon(c, p, af.Name, true, true, 15)
				ui.Text(c, af.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
			} else {
				ui.Text(c, i18n.T("t_codews_no_active_project")).FontSize(p.FS(12)).TextColor(p.TextMuted).SingleLine()
			}

			ui.Box(c).Width(1).Height(14).Background(p.Divider).Shrink(0)

			if uikit.RenderPillButton(c, p, "cws-tb-search", uikit.IconSearch, i18n.T("t_codews_btn_global_search"), m.cwsPower != nil && m.cwsPower.SearchModal.Open) {
				m.OpenWorkspaceSearchModal()
			}
			if uikit.RenderPillButton(c, p, "cws-tb-git", uikit.IconDiff, i18n.T("t_codews_btn_git_review"), false) {
				m.OpenGitReviewModal(activeFolderPath)
			}
			if uikit.RenderPillButton(c, p, "cws-tb-wt", uikit.IconLayers, i18n.T("t_codews_btn_worktrees"), false) {
				m.OpenWorktreeManagerModal(activeFolderPath)
			}
			if uikit.RenderPillButton(c, p, "cws-tb-scene", uikit.IconArchive, i18n.T("t_codews_btn_scene_presets"), m.cwsPower != nil && m.cwsPower.SceneModal.Open) {
				m.OpenScenePresetsModal()
			}

			ui.Spacer(c)

			boldLayouts := []struct {
				mode     codews.LayoutMode
				labelKey string
			}{
				{codews.LayoutBento, "t_codews_layout_bento"},
				{codews.LayoutCanvas, "t_codews_layout_canvas"},
				{codews.LayoutStrip, "t_codews_layout_strip"},
				{codews.LayoutStage, "t_codews_layout_stage"},
				{codews.LayoutMatrix, "t_codews_layout_matrix"},
				{codews.LayoutDock, "t_codews_layout_dock"},
			}
			for _, lm := range boldLayouts {
				if uikit.RenderToggleChip(c, p, "cws-lay-"+string(lm.mode), i18n.T(lm.labelKey), m.codeWS.Data.LayoutMode == lm.mode) {
					m.setWorkspaceLayoutMode(lm.mode)
				}
			}

			ui.Box(c).Width(1).Height(14).Background(p.Divider).Shrink(0)

			classicLayouts := []struct {
				mode     codews.LayoutMode
				labelKey string
			}{
				{codews.LayoutSplitH, "t_codews_layout_split_h"},
				{codews.LayoutSplitV, "t_codews_layout_split_v"},
				{codews.LayoutCodeOnly, "t_codews_layout_code_only"},
				{codews.LayoutTermOnly, "t_codews_layout_term_only"},
			}
			for _, lm := range classicLayouts {
				if uikit.RenderToggleChip(c, p, "cws-lay-"+string(lm.mode), i18n.T(lm.labelKey), m.codeWS.Data.LayoutMode == lm.mode) {
					m.setWorkspaceLayoutMode(lm.mode)
				}
			}

			if uikit.RenderToggleChip(c, p, "cws-show-hidden", i18n.T("t_codews_btn_show_hidden"), m.codeWS.Data.ShowHiddenFiles) {
				m.ToggleWorkspaceShowHiddenFiles()
			}

			if m.codeWS.Data.LayoutMode == codews.LayoutStage {
				if uikit.RenderToggleChip(c, p, "cws-stage-dock-tgl", i18n.T("t_codews_stage_dock_toggle"), !m.codeWS.Data.StageDockCollapsed) {
					m.codeWS.Data.StageDockCollapsed = !m.codeWS.Data.StageDockCollapsed
					m.saveCodeWorkspaceAsync()
				}
			}
		})

		switch m.codeWS.Data.LayoutMode {
		case codews.LayoutBento:
			m.renderWorkspaceBentoLayout(c, p)
		case codews.LayoutCanvas:
			m.renderWorkspaceCanvasLayout(c, p)
		case codews.LayoutStrip:
			m.renderWorkspaceStripLayout(c, p)
		case codews.LayoutStage:
			m.renderWorkspaceStageLayout(c, p)
		case codews.LayoutMatrix:
			m.renderWorkspaceMatrixLayout(c, p)
		case codews.LayoutDock:
			m.renderWorkspaceDockLayout(c, p)
		case codews.LayoutCodeOnly:
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				m.renderCodeWorkspaceEditorPane(c, p)
			})
		case codews.LayoutTermOnly:
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				m.renderCodeWorkspaceTerminalPane(c, p)
			})
		case codews.LayoutSplitV:
			sp := ui.SplitVerticalPercent(
				c.Key("cws-main-split-v"),
				&m.codeWS.Data.SplitPercent,
				func() { m.renderCodeWorkspaceEditorPane(c, p) },
				func() { m.renderCodeWorkspaceTerminalPane(c, p) },
			).SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 160}).SplitReset(54).Grow(1).MinHeight(0).FillWidth()
			if sp.Changed() {
				m.saveCodeWorkspaceAsync()
			}
		default:
			sp := ui.SplitPercent(
				c.Key("cws-main-split-h"),
				&m.codeWS.Data.SplitPercent,
				func() { m.renderCodeWorkspaceEditorPane(c, p) },
				func() { m.renderCodeWorkspaceTerminalPane(c, p) },
			).SplitLimits(ui.SplitLimits{FirstMin: 260, SecondMin: 280}).SplitReset(52).Grow(1).MinHeight(0).FillWidth()
			if sp.Changed() {
				m.saveCodeWorkspaceAsync()
			}
		}
	})
}

func (m *Module) renderCodeWorkspaceEditorPane(c *ui.Context, p uikit.Palette) {
	tab := m.activeCodeTab()

	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(p.Canvas).Children(func() {
		if len(m.codeWS.Tabs) > 0 {
			ui.Row(c).Unselectable().Height(33).Shrink(0).Padding(0, 8).Gap(6).AlignItems(ui.Center).
				Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
				ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).Unselectable().Height(31).Gap(4).AlignItems(ui.Center).Children(func() {
						var closePath, closeOtherPath string
						var closeAll bool
						for _, t := range m.codeWS.Tabs {
							tCopy := t
							active := equalPath(tCopy.Path, m.codeWS.ActiveTabPath)
							btn := ui.ButtonBase(c.Key("cwstab-"+tCopy.Path)).Height(26).Padding(0, 8).Radius(6).
								AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(tCopy.Name).Shrink(0)
							if active {
								btn.Background(p.Card).Border(1, p.AccentBorder)
							} else if btn.Hovered() {
								btn.Background(p.CardHover)
							}
							closeClicked := false
							btn.Children(func() {
								m.renderFileIcon(c, p, tCopy.Name, 13.5)
								if tCopy.modified() {
									ui.Box(c).Size(6, 6).Radius(99).Background(p.Warning).Shrink(0)
								}
								fg := p.TextSecondary
								fw := 500
								if active {
									fg = p.Text
									fw = 600
								}
								ui.Text(c, tCopy.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
								cls := ui.ButtonBase(c.Key("cwstab-cls-"+tCopy.Path)).Size(16, 16).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
								if cls.Hovered() {
									cls.Background(p.DangerSoft)
								}
								cls.Children(func() {
									ui.Icon(c, uikit.IconClose).Size(9.5, 9.5).TextColor(p.TextMuted)
								})
								if cls.Clicked() {
									closeClicked = true
									closePath = tCopy.Path
								}
							})
							if btn.Clicked() && !closeClicked {
								m.codeWS.ActiveTabPath = tCopy.Path
								m.saveCodeWorkspaceAsync()
							}
							btn.ContextMenu(func(menu *ui.Menu) {
								if menu.Item(i18n.T("t_codews_tab_close_others")).Chosen() {
									closeOtherPath = tCopy.Path
								}
								if menu.Item(i18n.T("t_codews_tab_close_all")).Chosen() {
									closeAll = true
								}
							})
						}
						if closeAll {
							m.closeAllCodeTabs()
						} else if closeOtherPath != "" {
							m.closeOtherCodeTabs(closeOtherPath)
						} else if closePath != "" {
							m.closeCodeTab(closePath)
						}
					})
				})
				if m.codeWS.Data.LayoutMode == codews.LayoutCanvas && m.codeWS.Data.Canvas.CodePanelOpen {
					if uikit.RenderPillButton(c, p, "cws-code-hide-canvas", uikit.IconClose, i18n.T("t_codews_canvas_hide_code"), false) {
						m.codeWS.Data.Canvas.CodePanelOpen = false
						m.saveCodeWorkspaceAsync()
					}
				}
			})
		}

		if tab == nil {
			if m.codeWS.Data.LayoutMode == codews.LayoutCanvas && m.codeWS.Data.Canvas.CodePanelOpen {
				ui.Row(c).Unselectable().Height(33).Shrink(0).Padding(0, 10).AlignItems(ui.Center).
					Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
					ui.Text(c, i18n.T("t_codews_canvas_code_panel")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
					if uikit.RenderPillButton(c, p, "cws-code-hide-empty", uikit.IconClose, i18n.T("t_codews_canvas_hide_code"), false) {
						m.codeWS.Data.Canvas.CodePanelOpen = false
						m.saveCodeWorkspaceAsync()
					}
				})
			}
			ui.Column(c).Selectable().Grow(1).Center().Gap(10).Padding(24).Children(func() {
				ui.Icon(c, uikit.IconCode).Size(28, 28).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_codews_editor_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_codews_editor_empty_desc")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
				ui.Row(c).Gap(7).Wrap().Children(func() {
					if len(m.codeWS.Data.Folders) > 0 {
						if uikit.RenderPrimaryAction(c, p, "cws-empty-qo", uikit.IconSearch, i18n.T("t_codews_btn_quick_open")) {
							m.OpenQuickOpenModal()
						}
					}
					if uikit.RenderPillButton(c, p, "cws-empty-imp", uikit.IconLayers, i18n.T("t_codews_btn_import_ws"), false) {
						m.OpenWorkspaceImportModal()
					}
					if uikit.RenderPillButton(c, p, "cws-empty-add", uikit.IconFolderPlus, i18n.T("t_codews_btn_add_folder"), false) {
						m.BrowseAndAddWorkspaceFolderAsync()
					}
				})
			})
			return
		}

		ui.Row(c).Unselectable().Padding(5, 10).Gap(6).AlignItems(ui.Center).Wrap().
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Text(c, tab.RelPath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).MinWidth(100).SingleLine()

			if !tab.AutoReloadedAt.IsZero() && time.Since(tab.AutoReloadedAt) < editorAutoReloadHintTTL {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_codews_ext_synced_badge"))
			}

			if tab.State != nil {
				if tab.modified() {
					if uikit.RenderPrimaryAction(c, p, "cws-save-file", uikit.IconCheck, i18n.T("t_codews_btn_save_file")) {
						m.saveActiveCodeTab()
					}
				} else {
					if uikit.RenderPillButton(c, p, "cws-save-file", uikit.IconCheck, i18n.T("t_common_save"), false) {
						m.saveActiveCodeTab()
					}
				}
				findOpen := m.cwsPower != nil && m.cwsPower.FindBar.Open
				if uikit.RenderPillButton(c, p, "cws-find-file", uikit.IconSearch, i18n.T("t_codews_btn_find_in_file"), findOpen) {
					if findOpen {
						m.closeCodeEditorFindBar()
					} else {
						m.OpenCodeEditorFindBar()
					}
				}
				if uikit.RenderPillButton(c, p, "cws-reload-file", uikit.IconRefresh, i18n.T("t_codews_btn_reload_file"), false) {
					m.reloadCodeTab(tab)
				}
				if uikit.RenderToggleChip(c, p, "cws-wrap-file", i18n.T("t_agents_raw_soft_wrap"), tab.SoftWrap) {
					tab.SoftWrap = !tab.SoftWrap
				}
				if tab.isMarkdown() {
					mdLbl := i18n.T("t_codews_btn_md_preview")
					if tab.MarkdownPrev {
						mdLbl = i18n.T("t_codews_btn_md_source")
					}
					if uikit.RenderToggleChip(c, p, "cws-md-prev", mdLbl, tab.MarkdownPrev) {
						tab.MarkdownPrev = !tab.MarkdownPrev
					}
				}
			}
			if uikit.RenderPillButton(c, p, "cws-copy-fpath", uikit.IconCopy, i18n.T("t_common_copy"), false) {
				m.copyToClipboard(tab.Path)
				m.toast(i18n.T("t_common_copied"), tab.Name, "info")
			}
			if uikit.RenderPillButton(c, p, "cws-reveal-file", uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false) {
				_ = registry.OpenInExplorer(tab.Path)
			}
		})

		m.renderCodeTabExternalConflictBanner(c, p, tab)
		m.renderCodeTabFindReplaceBar(c, p, tab)

		switch {
		case tab.Loading:
			ui.Column(c).Grow(1).Center().Gap(8).Padding(20).Children(func() {
				ui.Text(c, i18n.T("t_common_loading")).FontSize(p.FS(12)).TextColor(p.TextMuted)
			})
		case tab.LoadErr != "":
			ui.Column(c).Grow(1).Center().Gap(8).Padding(20).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(24, 24).TextColor(p.Danger)
				ui.Text(c, tab.LoadErr).FontSize(p.FS(12)).TextColor(p.Danger)
			})
		case tab.TooLarge:
			ui.Column(c).Grow(1).Center().Gap(8).Padding(20).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(24, 24).TextColor(p.Warning)
				ui.Text(c, i18n.Tf("t_codews_file_too_large", i18n.Args{"size": uikit.FormatBytes(tab.Size)})).FontSize(p.FS(12.5)).TextColor(p.Text)
				if uikit.RenderPillButton(c, p, "cws-big-dir", uikit.IconFolder, i18n.T("t_codews_menu_reveal_dir"), false) {
					_ = registry.OpenInExplorer(tab.Path)
				}
			})
		case tab.IsBinary:
			ui.Column(c).Grow(1).Center().Gap(8).Padding(20).Children(func() {
				ui.Icon(c, uikit.IconFile).Size(24, 24).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_codews_file_binary")).FontSize(p.FS(12.5)).TextColor(p.Text)
				if uikit.RenderPillButton(c, p, "cws-bin-dir", uikit.IconFolder, i18n.T("t_codews_menu_reveal_dir"), false) {
					_ = registry.OpenInExplorer(tab.Path)
				}
			})
		case tab.isMarkdown() && tab.MarkdownPrev && tab.EditBuf != nil:
			ui.Scroll(c).Selectable().Grow(1).MinHeight(0).Padding(14, 18).Children(func() {
				markdown.View(c, tab.EditBuf.String(), nil)
			})
		case tab.State != nil:
			tab.State.SoftWrap = tab.SoftWrap
			tab.State.Font = ui.Font{Family: p.Mono(), Size: p.FS(13), Weight: p.MonoWeight()}
			ui.Column(c).Grow(1).MinHeight(0).FillWidth().Direction(ui.LeftToRight).Children(func() {
				editor.View(c.Key("cws-ed-"+tab.Path), tab.State).Grow(1).FillWidth()
			})
			pos := tab.State.CursorPos()
			ui.Row(c).Height(22).Shrink(0).Padding(0, 10).Gap(10).Background(p.StatusBar).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.Tf("t_agents_raw_cursor_pos", i18n.Args{"line": pos.Line + 1, "col": pos.Col + 1})).
					FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted)
				if tab.modified() {
					ui.Text(c, i18n.T("t_agents_raw_modified")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Warning)
				}
				ui.Spacer(c)
				ui.Text(c, uikit.FormatBytes(tab.Size)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted)
			})
		}
	})
}

func (m *Module) renderCodeWorkspaceTerminalPane(c *ui.Context, p uikit.Palette) {
	af := m.activeCodeFolder()
	wslProfs := m.workspaceAvailableWSLProfiles()
	sessions := m.workspaceFilteredTerminals()
	activeSess := m.workspaceActiveTerminalSession()
	var quickCmds []codews.ProjectQuickCommand
	if af != nil {
		quickCmds = m.ensureQuickCmdsLoaded(af.Path)
	}

	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(p.Canvas).Children(func() {
		ui.Column(c).Unselectable().Padding(6, 10).Gap(5).Background(p.Card).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_codews_term_env_label")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
				isWin := !strings.HasPrefix(strings.ToLower(m.codeWS.Data.TerminalTarget), "wsl:")
				if uikit.RenderToggleChip(c, p, "cws-env-win", i18n.T("t_codews_env_win"), isWin) {
					m.codeWS.Data.TerminalTarget = "win"
					m.saveCodeWorkspaceAsync()
					m.trackFeature(telemetry.CategorySwitch, "workspace.term_env.win", "workspace", nil)
				}
				for _, wp := range wslProfs {
					targetVal := "wsl:" + wp.Distro
					lbl := "WSL · " + firstNonEmpty(wp.Distro, wp.Name)
					active := strings.EqualFold(m.codeWS.Data.TerminalTarget, targetVal)
					if uikit.RenderToggleChip(c, p, "cws-env-"+wp.ID, lbl, active) {
						m.codeWS.Data.TerminalTarget = targetVal
						m.saveCodeWorkspaceAsync()
						m.trackFeature(telemetry.CategorySwitch, "workspace.term_env.wsl", "workspace", nil)
					}
				}
				ui.Spacer(c)
				if len(quickCmds) > 0 {
					btn := ui.ButtonBase(c.Key("cws-scripts-btn")).Height(24).Padding(0, 8).Radius(6).
						Background(p.AccentSoft).Border(1, p.AccentBorder).
						AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(i18n.T("t_codews_btn_scripts"))
					btn.Children(func() {
						ui.Icon(c, uikit.IconPlay).Size(10.5, 10.5).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.Tf("t_codews_btn_scripts_count", i18n.Args{"count": len(quickCmds)})).
							FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
					})
					btn.Menu(func(menu *ui.Menu) {
						for _, qc := range quickCmds {
							qcCopy := qc
							if menu.Item(qcCopy.Label + " (" + qcCopy.Source + ")").Chosen() {
								m.LaunchWorkspaceTerminal("shell", qcCopy.Command, qcCopy.Label, qcCopy.PreferEnv, false)
							}
						}
					})
				}
			})

			ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
				for _, preset := range termkit.BuiltinAgentPresets() {
					pCopy := preset
					lbl := "+ " + pCopy.ShortLabel
					if uikit.RenderPillButton(c, p, "cws-run-"+pCopy.ID, uikit.IconTerminal, lbl, pCopy.ID == "shell") {
						m.LaunchWorkspaceTerminal(pCopy.ID, "", "", "", false)
					}
				}
				if uikit.RenderPillButton(c, p, "cws-run-wt", uikit.IconExternalLink, i18n.T("t_agents_action_external_wt_short"), false) {
					m.LaunchWorkspaceTerminal("shell", "", "", "", true)
				}
				if uikit.RenderPillButton(c, p, "cws-cmdguide-drawer", uikit.IconBook, i18n.T("t_cmdguide_btn_drawer_short"), m.isCommandGuideDrawerOpen()) {
					m.toggleCommandGuideDrawer()
				}
			})
		})

		ui.Row(c).Unselectable().Height(32).Padding(0, 8).Gap(5).AlignItems(ui.Center).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			scopeLbl := i18n.Tf("t_codews_term_scope_proj", i18n.Args{"count": len(sessions)})
			if m.codeWS.Data.ShowAllTerminals {
				scopeLbl = i18n.Tf("t_codews_term_scope_all", i18n.Args{"count": len(m.term.Sessions)})
			}
			if uikit.RenderToggleChip(c, p, "cws-tscope", scopeLbl, m.codeWS.Data.ShowAllTerminals) {
				m.codeWS.Data.ShowAllTerminals = !m.codeWS.Data.ShowAllTerminals
				m.saveCodeWorkspaceAsync()
			}
			ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
					var closeID string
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

						tbtn := ui.ButtonBase(c.Key("cwst-"+sCopy.ID)).Height(24).Padding(0, 8).Radius(6).
							AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(sCopy.displayTitle()).Shrink(0)
						if active {
							tbtn.Background(p.Accent).Border(1, p.Accent)
						} else if tbtn.Hovered() {
							tbtn.Background(p.CardHover).Border(1, p.BorderStrong)
						} else if hasAlert {
							tbtn.Background(p.Card).Border(1, p.Warning.Alpha(0.5))
						} else {
							tbtn.Background(p.Canvas.Alpha(0.6)).Border(1, p.Border.Alpha(0.65))
						}
						clsClicked := false
						tbtn.Children(func() {
							if hasAlert && !active {
								ui.Icon(c, uikit.IconBell).Size(9.5, 9.5).TextColor(p.Warning).Shrink(0)
							} else {
								dc := dotCol
								if active {
									dc = p.AccentText
									if !running {
										dc = p.AccentText.Alpha(0.55)
									}
								}
								ui.Box(c).Size(6, 6).Radius(99).Background(dc).Shrink(0)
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
							ui.Text(c, uikit.TruncateText(sCopy.displayTitle(), 22)).FontSize(p.FS(11)).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
							cls := ui.ButtonBase(c.Key("cwst-cls-"+sCopy.ID)).Size(15, 15).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
							if cls.Hovered() {
								if active {
									cls.Background(p.AccentText.Alpha(0.22))
								} else {
									cls.Background(p.DangerSoft)
								}
							}
							clsCol := p.TextMuted
							if active {
								clsCol = p.AccentText.Alpha(0.8)
							}
							cls.Children(func() {
								ui.Icon(c, uikit.IconClose).Size(9, 9).TextColor(clsCol)
							})
							if cls.Clicked() {
								clsClicked = true
								closeID = sCopy.ID
							}
						})
						if tbtn.Clicked() && !clsClicked {
							m.codeWS.ActiveTermID = sCopy.ID
							m.selectTerminalSession(sCopy.ID)
						}
					}
					if closeID != "" {
						m.closeTerminalSession(closeID)
					}
				})
			})
		})

		if activeSess == nil {
			ui.Column(c).Selectable().Grow(1).Center().Gap(10).Padding(20).Children(func() {
				ui.Icon(c, uikit.IconTerminal).Size(28, 28).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_codews_term_empty_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_codews_term_empty_desc")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
				ui.Row(c).Gap(7).Wrap().Children(func() {
					if uikit.RenderPrimaryAction(c, p, "cws-te-win", uikit.IconTerminal, i18n.T("t_codews_btn_start_win_dev")) {
						m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
					}
					if len(wslProfs) > 0 {
						if uikit.RenderPillButton(c, p, "cws-te-wsl", uikit.IconSparkle, i18n.T("t_codews_btn_start_wsl_agent"), true) {
							m.LaunchWorkspaceTerminal("claude", "", "", "wsl:"+wslProfs[0].Distro, false)
						}
					}
				})
			})
			return
		}

		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			if activeSess.Root != nil {
				m.renderTerminalSplitNode(c, p, activeSess, activeSess.Root)
			}
		})
	})
}

func (m *Module) renderQuickOpenModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-qo-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.codeWS.QuickOpen.Open {
				return
			}
			back := ui.Box(c.Key("cws-qo-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.codeWS.QuickOpen.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(60).Right(0).AlignItems(ui.Center).ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-qo-panel")).Width(m.coreModalWidth(c, 560, 40)).MaxHeight(460).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_btn_quick_open")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					prevQ := m.codeWS.QuickOpen.Query
					ui.Row(c).Padding(10, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSearch).Size(14, 14).TextColor(p.Accent).Shrink(0)
						inp := ui.TextInputBase(c.Key("cws-qo-inp"), &m.codeWS.QuickOpen.Query).
							Bind(&m.codeWS.QuickOpen.Input).Grow(1).MinWidth(0).FontSize(p.FS(13)).TextColor(p.Text).
							Placeholder(i18n.T("t_codews_qo_placeholder")).Label(i18n.T("t_codews_btn_quick_open"))
						inp.OnTextKey(func(k ui.TextKey) bool {
							switch k.Key {
							case ui.KeyEscape:
								m.codeWS.QuickOpen.Open = false
								return true
							case ui.KeyDown:
								if n := len(m.codeWS.QuickOpen.Hits); n > 0 {
									m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx + 1) % n
								}
								return true
							case ui.KeyUp:
								if n := len(m.codeWS.QuickOpen.Hits); n > 0 {
									m.codeWS.QuickOpen.SelectedIdx = (m.codeWS.QuickOpen.SelectedIdx - 1 + n) % n
								}
								return true
							case ui.KeyEnter:
								if n := len(m.codeWS.QuickOpen.Hits); n > 0 {
									idx := m.codeWS.QuickOpen.SelectedIdx
									if idx < 0 || idx >= n {
										idx = 0
									}
									hit := m.codeWS.QuickOpen.Hits[idx]
									m.codeWS.QuickOpen.Open = false
									m.openWorkspaceFile(hit.AbsPath)
								}
								return true
							}
							return false
						})
						if uikit.RenderPillButton(c, p, "cws-qo-close", uikit.IconClose, i18n.T("t_common_close"), false) {
							m.codeWS.QuickOpen.Open = false
						}
					})
					if m.codeWS.QuickOpen.Query != prevQ {
						m.refreshQuickOpenHits(m.codeWS.QuickOpen.Query)
					}

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).MaxHeight(360).Children(func() {
						ui.Column(c).Padding(6, 8).Gap(3).Children(func() {
							if len(m.codeWS.QuickOpen.Hits) == 0 {
								msg := i18n.T("t_codews_qo_empty")
								if m.codeWS.QuickOpen.Searching {
									msg = i18n.T("t_codews_qo_searching")
								}
								ui.Text(c, msg).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(14, 10)
								return
							}
							if m.codeWS.QuickOpen.SelectedIdx < 0 || m.codeWS.QuickOpen.SelectedIdx >= len(m.codeWS.QuickOpen.Hits) {
								m.codeWS.QuickOpen.SelectedIdx = 0
							}
							for idx, hit := range m.codeWS.QuickOpen.Hits {
								hCopy := hit
								isSel := idx == m.codeWS.QuickOpen.SelectedIdx
								row := ui.ButtonBase(c.Key("qohit-"+hCopy.AbsPath)).FillWidth().Padding(7, 10).Radius(7).
									Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(hCopy.RelPath)
								if isSel {
									row.Background(p.AccentSoft).Border(1, p.AccentBorder)
								} else if row.Hovered() {
									row.Background(p.CardHover)
								}
								row.Children(func() {
									m.renderFileIcon(c, p, hCopy.FileName, 14.5)
									ui.Text(c, hCopy.FileName).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
									ui.Text(c, hCopy.FolderName+"/"+hCopy.RelPath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
										TextColor(p.TextMuted).Direction(ui.LeftToRight).Grow(1).SingleLine()
								})
								if row.Clicked() {
									m.codeWS.QuickOpen.Open = false
									m.openWorkspaceFile(hCopy.AbsPath)
								}
							}
						})
					})
				})
			})
		})
	})
}
