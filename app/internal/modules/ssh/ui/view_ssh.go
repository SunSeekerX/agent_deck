package ui

import (
	apphost "agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"fmt"
	"path"
	"strings"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// renderSSHModule 渲染类 MobaXterm 一体化 SSH / SFTP / 端口转发 / 远端监控与多屏终端工作台
func (a *Module) renderSSHModule(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if ws.leftCollapsed {
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			a.renderSSHRightWorkspace(c, p)
		})
		return
	}
	firstMin := float32(232)
	defaultW := float32(296)
	if !a.isCJK() {
		firstMin = 264
		defaultW = 312
	}
	if ws.leftWidth < firstMin || ws.leftWidth > 460 {
		ws.leftWidth = defaultW
	}
	ui.Split(c.Key("ssh-ws-split"), &ws.leftWidth,
		func() { a.renderSSHLeftPanel(c, p) },
		func() { a.renderSSHRightWorkspace(c, p) },
	).SplitLimits(ui.SplitLimits{
		FirstMin:  firstMin,
		FirstMax:  460,
		SecondMin: 380,
	}).SplitReset(defaultW).Grow(1).MinHeight(0)
}

// --- 左侧 MobaXterm 风格四合一面板（会话树 / SFTP 随动 / 端口转发 / 监控与远端 Agent） ---

func (a *Module) renderSSHLeftPanel(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	compactTabs := ws.leftWidth < 290 && !a.isCJK()
	ui.Column(c).Unselectable().Fill().Background(p.Rail).Children(func() {
		// 顶部四功能子页签切换条 + 折叠按钮
		ui.Row(c).Height(38).Shrink(0).Padding(0, 6).Gap(3).AlignItems(ui.Center).Children(func() {
			tabs := []struct {
				idx   int
				label string
				icon  *ui.SVG
			}{
				{0, i18n.T("t_ssh_tab_hosts"), uikit.IconSSH},
				{1, i18n.T("t_ssh_tab_sftp"), uikit.IconSFTP},
				{2, i18n.T("t_ssh_tab_tunnels"), uikit.IconTunnel},
				{3, i18n.T("t_ssh_tab_stats"), uikit.IconMonitor},
			}
			for _, t := range tabs {
				active := ws.leftPanelTab == t.idx
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("ssh-ltab-%d", t.idx))).Grow(1).Height(26).Padding(0, 4).Radius(6).
					Center().Gap(4).Cursor(ui.CursorPointer).Label(t.label)
				if active {
					btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
				} else if btn.Hovered() {
					btn.Background(p.SurfaceSub)
				}
				fg := p.TextSecondary
				if active {
					fg = p.Accent
				}
				btn.Children(func() {
					ui.Icon(c, t.icon).Size(12, 12).TextColor(fg).Shrink(0)
					if !compactTabs {
						ui.Text(c, t.label).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
					}
				})
				if btn.Clicked() {
					a.touchSSHVaultActivity()
					ws.leftPanelTab = t.idx
					if t.idx == 1 && ws.sftpHostID == "" && ws.selectedHostID != "" {
						a.loadSFTPDirAsync(ws.selectedHostID, "~")
					}
				}
			}
			if a.renderCompactIconBtn(c, p, "ssh-collapse-left", uikit.IconSidebar, i18n.T("t_ssh_action_collapse_panel_tip"), false) {
				ws.leftCollapsed = true
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)
		a.renderSSHVaultLockBanner(c, p)

		switch ws.leftPanelTab {
		case 0:
			a.renderSSHSessionTreePanelV2(c, p)
		case 1:
			a.renderSSHSFTPPanel(c, p)
		case 2:
			a.renderSSHTunnelsPanel(c, p)
		case 3:
			a.renderSSHMonitorPanel(c, p)
		}
	})
}

func (a *Module) renderSSHSessionTreePanel(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	q := strings.ToLower(strings.TrimSpace(a.searchQuery()))
	if a.activeModule() != apphost.ModuleSSH {
		q = ""
	}

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// 顶部快速连接栏（支持 user@host:port 回车直连，强制 LTR 防止 RTL 反转）
		ui.Row(c).Padding(8, 8, 6, 8).Gap(5).Shrink(0).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 7).Gap(5).Radius(7).Direction(ui.LeftToRight).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconBolt).Size(11.5, 11.5).TextColor(p.Accent).Shrink(0)
				inp := ui.TextInputBase(c.Key("ssh-quick-conn"), &ws.quickConnectText).Grow(1).MinWidth(0).
					FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).
					Placeholder(i18n.T("t_ssh_quick_connect_placeholder")).Label(i18n.T("t_ssh_quick_connect_label"))
				if inp.Shortcut(0, ui.KeyEnter) {
					a.QuickConnectSSH(ws.quickConnectText)
					ws.quickConnectText = ""
				}
			})
			goBtn := ui.ButtonBase(c.Key("ssh-quick-go")).Height(28).Padding(0, 9).Radius(7).
				Center().Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_quick_connect_go")).Shrink(0)
			if goBtn.Hovered() {
				goBtn.Background(p.AccentHover)
			} else {
				goBtn.Background(p.Accent)
			}
			goBtn.Children(func() {
				ui.Text(c, i18n.T("t_ssh_quick_connect_go")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.AccentText).SingleLine()
			})
			if goBtn.Clicked() {
				a.QuickConnectSSH(ws.quickConnectText)
				ws.quickConnectText = ""
			}
		})

		// 紧凑操作条：新建主机 / 新建分组 / 密钥库 / 导入 / 导出 / 批量测速
		ui.Row(c).Padding(0, 8, 7, 8).Gap(4).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
			if a.renderSSHTinyBtn(c, p, "ssh-add-host", uikit.IconPlus, i18n.T("t_ssh_action_add_host"), false) {
				a.openNewHostModal("")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-add-folder", uikit.IconFolderPlus, i18n.T("t_ssh_action_add_folder"), false) {
				ws.folderModal = sshFolderModalState{Open: true}
			}
			if a.renderSSHTinyBtn(c, p, "ssh-key-vault", uikit.IconKey, i18n.T("t_ssh_action_key_vault"), ws.keyVaultModal.Open) {
				a.openKeyVaultModal()
			}
			if a.renderSSHTinyBtn(c, p, "ssh-import", uikit.IconDownload, i18n.T("t_ssh_action_import"), false) {
				a.openSSHImportModal("paste")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-export", uikit.IconUpload, i18n.T("t_ssh_action_export"), false) {
				a.openSSHExportModal(sshcore.ExportFormatURI)
			}
			probeLbl := i18n.T("t_ssh_action_probe_all")
			if ws.batchTesting {
				probeLbl = i18n.T("t_ssh_action_probing")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-probe-all", uikit.IconMonitor, probeLbl, ws.batchTesting) {
				a.testAllHostsAsync()
			}
			ui.Spacer(c)
			ui.Textf(c, "%d", len(ws.hosts)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		// 层级会话树主体
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(6, 6, 10, 6).Gap(2).Children(func() {
				if len(ws.hosts) == 0 && len(ws.folders) == 0 {
					ui.Column(c).FillWidth().Padding(22, 12).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSSH).Size(24, 24).TextColor(p.TextMuted)
						ui.Text(c, i18n.T("t_ssh_empty_no_hosts_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_ssh_empty_no_hosts_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
					})
					return
				}
				a.renderSSHFolderBranch(c, p, "", 0, map[string]bool{}, q)
			})
		})

		// 底部快捷运维 / AI Agent 命令片段区
		ui.Box(c).Height(1).FillWidth().Background(p.Divider)
		ui.Column(c).Shrink(0).Padding(7, 8).Gap(5).Background(p.SurfaceSub.Alpha(0.5)).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, uikit.IconBolt).Size(12, 12).TextColor(p.Accent).Shrink(0)
				title := i18n.T("t_ssh_snippets_title")
				if ws.broadcastEnabled {
					title = i18n.T("t_ssh_snippets_title_broadcast")
				}
				ui.Text(c, title).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
				if a.renderCompactIconBtn(c, p, "ssh-add-snip", uikit.IconPlus, i18n.T("t_ssh_snippets_add_tip"), false) {
					ws.snippetModal = sshSnippetModalState{Open: true, Category: i18n.T("t_ssh_snippet_default_category"), AutoEnter: true}
				}
			})
			ui.Row(c).Gap(4).Wrap().Children(func() {
				for _, sn := range ws.snippets {
					snCopy := sn
					chip := ui.ButtonBase(c.Key("snip-"+snCopy.ID)).Height(23).Padding(0, 7).Radius(6).
						AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(snCopy.Command)
					if chip.Hovered() {
						chip.Background(p.AccentSoft).Border(1, p.AccentBorder)
					} else {
						chip.Background(p.Card).Border(1, p.Border)
					}
					hasParams := len(sshcore.ParseSnippetParams(snCopy.Command)) > 0
					chip.Children(func() {
						fg := p.TextSecondary
						if chip.Hovered() {
							fg = p.Accent
						}
						ui.Text(c, snCopy.Name).FontSize(p.FS(10.5)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
						if hasParams {
							ui.Text(c, "{}").FontSize(p.FS(9)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Accent).SingleLine()
						}
					})
					if chip.Clicked() {
						a.executeSnippet(snCopy, ws.broadcastEnabled)
					}
					chip.ContextMenu(func(m *ui.Menu) {
						if m.Item(i18n.T("t_ssh_snippets_menu_send_active")).Chosen() {
							a.executeSnippet(snCopy, false)
						}
						if m.Item(i18n.T("t_ssh_snippets_menu_broadcast_all")).Chosen() {
							a.executeSnippet(snCopy, true)
						}
						m.Separator()
						if m.Item(i18n.T("t_ssh_snippets_menu_delete")).Chosen() {
							a.deleteSSHSnippet(snCopy.ID)
						}
					})
				}
			})
		})
	})
}

func (a *Module) renderSSHFolderBranch(c *ui.Context, p uikit.Palette, parentID string, depth int, visited map[string]bool, filterQ string) {
	if visited == nil {
		visited = map[string]bool{}
	}
	if parentID != "" {
		if visited[parentID] {
			return
		}
		visited[parentID] = true
		defer delete(visited, parentID)
	}
	ws := a.sshWS
	indent := float32(min(depth, 8) * 14)

	// 先渲染当前层级的子文件夹
	for _, fld := range ws.folders {
		if fld.ParentID != parentID {
			continue
		}
		f := fld
		if visited[f.ID] {
			continue
		}
		hostCount := a.countHostsInFolderRecursive(f.ID, filterQ, map[string]bool{})
		if filterQ != "" && hostCount == 0 && !strings.Contains(strings.ToLower(f.Name), filterQ) {
			continue
		}
		expanded := ws.folderExpanded[f.ID]
		if filterQ != "" {
			expanded = true
		}

		row := ui.ButtonBase(c.Key("ssh-fld-"+f.ID)).FillWidth().Height(27).Padding(0, 6).PaddingStart(6 + indent).Radius(6).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(f.Name)
		if row.Hovered() {
			row.Background(p.SurfaceSub)
		}
		hovered := row.Hovered()
		var addInFolder, delFolder bool
		row.Children(func() {
			chev := uikit.IconChevronRight
			if expanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(c, chev).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
			ui.Icon(c, uikit.IconFolder).Size(13, 13).TextColor(p.Accent).Shrink(0)
			ui.Text(c, f.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
			if hovered {
				if a.renderMiniActionBtn(c, p, "fld-add-"+f.ID, uikit.IconPlus, i18n.T("t_ssh_folder_add_host"), false) {
					addInFolder = true
				}
				if a.renderMiniActionBtn(c, p, "fld-del-"+f.ID, uikit.IconTrash, i18n.T("t_ssh_folder_delete"), true) {
					delFolder = true
				}
			} else if hostCount > 0 {
				ui.Textf(c, "%d", hostCount).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			}
		})
		if addInFolder {
			a.openNewHostModal(f.ID)
		} else if delFolder {
			a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_folder_title"),
				Message:      i18n.Tf("t_ssh_confirm_delete_folder_msg", i18n.Args{"name": f.Name}),
				ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
				Danger:       true,
				OnConfirm:    func() { a.deleteSSHFolder(f.ID) },
			})
		} else if row.Clicked() {
			ws.folderExpanded[f.ID] = !ws.folderExpanded[f.ID]
		}
		row.ContextMenu(func(m *ui.Menu) {
			if m.Item(i18n.T("t_ssh_folder_add_host")).Chosen() {
				a.openNewHostModal(f.ID)
			}
			if m.Item(i18n.T("t_ssh_folder_add_subfolder")).Chosen() {
				ws.folderModal = sshFolderModalState{Open: true, ParentID: f.ID}
			}
			m.Separator()
			if m.Item(i18n.T("t_ssh_folder_delete")).Chosen() {
				a.deleteSSHFolder(f.ID)
			}
		})

		if expanded {
			a.renderSSHFolderBranch(c, p, f.ID, depth+1, visited, filterQ)
		}
	}

	// 再渲染直属于当前文件夹的主机节点
	for _, host := range ws.hosts {
		if host.FolderID != parentID {
			continue
		}
		h := host
		if filterQ != "" {
			hay := strings.ToLower(h.Name + " " + h.Host + " " + h.User + " " + h.Notes + " " + strings.Join(h.Tags, " "))
			if !strings.Contains(hay, filterQ) {
				continue
			}
		}
		a.renderSSHHostTreeRow(c, p, h, indent)
	}
}

func (a *Module) renderSSHHostTreeRow(c *ui.Context, p uikit.Palette, h sshcore.HostProfile, indent float32) {
	ws := a.sshWS
	selected := ws.selectedHostID == h.ID
	online := ws.activeHostIDs[h.ID]

	card := ui.ButtonBase(c.Key("ssh-host-"+h.ID)).FillWidth().Padding(5, 6).PaddingStart(8 + indent).Radius(7).
		Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(h.Name)
	if selected {
		card.Background(p.CardSelected).Border(1, p.AccentBorder)
	} else if card.Hovered() {
		card.Background(p.CardHover).Border(1, p.Border)
	} else {
		card.Background(ui.Transparent).Border(1, ui.Transparent)
	}

	hovered := card.Hovered()
	var doConn, doSplit, doEdit bool
	card.Children(func() {
		// 在线状态圆点 + OS 品牌图标
		dotCol := p.BorderStrong
		if online {
			dotCol = p.Success
		}
		ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
		uikit.RenderOSIcon(c, p, firstNonEmpty(h.OSFamily, "linux"), 13, p.TextSecondary)

		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
				fw := 500
				fg := p.TextSecondary
				if selected || online {
					fw = 600
					fg = p.Text
				}
				ui.Text(c, firstNonEmpty(h.Name, h.Host)).FontSize(p.FS(12)).FontWeight(p.FW(fw)).TextColor(fg).Grow(1).SingleLine()
				if h.EnvTier != "" {
					a.renderSSHEnvTierBadge(c, p, h.EnvTier)
				}
				if !hovered && !selected {
					if ws.testingHost[h.ID] {
						ui.Box(c).Padding(0, 4).Radius(4).Background(p.AccentSoft).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("t_ssh_host_badge_probing")).FontSize(p.FS(9)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
						})
					} else if tr, hasTR := ws.testResults[h.ID]; hasTR {
						if tr.OK {
							ui.Box(c).Padding(0, 4).Radius(4).Background(p.SuccessSoft).Shrink(0).Children(func() {
								ui.Textf(c, "%dms", tr.TotalMs).FontSize(p.FS(9)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success).SingleLine()
							})
						} else {
							ui.Box(c).Padding(0, 4).Radius(4).Background(p.DangerSoft).Shrink(0).Children(func() {
								ui.Text(c, i18n.T("t_ssh_host_badge_unreachable")).FontSize(p.FS(9)).FontWeight(p.FW(600)).TextColor(p.Danger).SingleLine()
							})
						}
					}
					if h.JumpHostID != "" {
						ui.Box(c).Padding(0, 4).Radius(4).Background(p.AccentSoft).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("t_ssh_host_badge_jump")).FontSize(p.FS(9)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
						})
					}
				}
			})
			ui.Text(c, h.EndpointLabel()).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
		})

		if hovered || selected {
			if a.renderMiniActionBtn(c, p, "hc-"+h.ID, uikit.IconPlay, i18n.T("t_ssh_host_connect_tab_tip"), false) {
				doConn = true
			}
			if a.renderMiniActionBtn(c, p, "hs-"+h.ID, uikit.IconSplitH, i18n.T("t_ssh_host_connect_split_h_tip"), false) {
				doSplit = true
			}
			if a.renderMiniActionBtn(c, p, "he-"+h.ID, uikit.IconEdit, i18n.T("t_ssh_host_edit_tip"), false) {
				doEdit = true
			}
		}
	})

	switch {
	case doConn:
		ws.selectedHostID = h.ID
		a.ConnectSSHHost(h, "", "")
	case doSplit:
		ws.selectedHostID = h.ID
		a.ConnectSSHHost(h, splitHorizontal, "")
	case doEdit:
		a.openEditHostModal(h)
	case card.DoubleClicked():
		ws.selectedHostID = h.ID
		a.ConnectSSHHost(h, "", "")
	case card.Clicked():
		ws.selectedHostID = h.ID
		if ws.sftpFollow && online {
			a.loadSFTPDirAsync(h.ID, "~")
		}
	}

	card.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("t_ssh_host_menu_connect")).Chosen() {
			a.ConnectSSHHost(h, "", "")
		}
		if m.Item(i18n.T("t_ssh_host_menu_split_h")).Chosen() {
			a.ConnectSSHHost(h, splitHorizontal, "")
		}
		if m.Item(i18n.T("t_ssh_host_menu_split_v")).Chosen() {
			a.ConnectSSHHost(h, splitVertical, "")
		}
		m.Separator()
		if m.Item(i18n.T("t_ssh_host_menu_test")).Chosen() {
			a.testSavedHostAsync(h)
		}
		if m.Item(i18n.T("t_ssh_host_menu_browse_sftp")).Chosen() {
			ws.selectedHostID = h.ID
			ws.leftPanelTab = 1
			a.loadSFTPDirAsync(h.ID, "~")
		}
		if m.Item(i18n.T("t_ssh_host_menu_sync_agents")).Chosen() {
			a.SyncRemoteHostAgentsAsync(h.ID)
		}
		m.Separator()
		if m.Item(i18n.T("t_ssh_host_menu_edit")).Chosen() {
			a.openEditHostModal(h)
		}
		if m.Item(i18n.T("t_ssh_host_menu_delete")).Chosen() {
			a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_host_title"),
				Message:      i18n.Tf("t_ssh_confirm_delete_host_msg", i18n.Args{"name": h.Name, "endpoint": h.EndpointLabel()}),
				ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
				Danger:       true,
				OnConfirm:    func() { a.deleteSSHHost(h.ID) },
			})
		}
	})
}

func (a *Module) countHostsInFolderRecursive(folderID, filterQ string, visited map[string]bool) int {
	if visited == nil {
		visited = map[string]bool{}
	}
	if visited[folderID] {
		return 0
	}
	visited[folderID] = true
	defer delete(visited, folderID)
	ws := a.sshWS
	n := 0
	for _, h := range ws.hosts {
		if h.FolderID != folderID {
			continue
		}
		if filterQ != "" {
			hay := strings.ToLower(h.Name + " " + h.Host + " " + h.User + " " + h.Notes)
			if !strings.Contains(hay, filterQ) {
				continue
			}
		}
		n++
	}
	for _, f := range ws.folders {
		if f.ParentID == folderID {
			n += a.countHostsInFolderRecursive(f.ID, filterQ, visited)
		}
	}
	return n
}

// --- 左侧页签 1：SFTP 随动文件管理器与传输队列 ---

func (a *Module) renderSSHSFTPPanel(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	hostName := i18n.T("t_ssh_sftp_no_host_selected")
	if h, ok := a.findSSHHost(ws.sftpHostID); ok {
		hostName = h.Name
	} else if h, ok := a.findSSHHost(ws.selectedHostID); ok {
		hostName = h.Name
		ws.sftpHostID = h.ID
	}

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// 主机归属与随动终端开关
		ui.Row(c).Padding(7, 8, 5, 8).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, uikit.IconSFTP).Size(13, 13).TextColor(p.Accent).Shrink(0)
			ui.Text(c, hostName).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			if uikit.RenderToggleChip(c, p, "sftp-follow", i18n.T("t_ssh_sftp_follow_terminal"), ws.sftpFollow) {
				ws.sftpFollow = !ws.sftpFollow
				if ws.sftpFollow {
					if ft := a.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.HostID != "" {
						a.loadSFTPDirAsync(ft.HostID, firstNonEmpty(ft.CWD, "~"))
					}
				}
			}
		})

		// 活跃外部编辑器热同步条 + SFTP 常用目录书签与远端搜索/目录同步操作条
		a.renderSSHSFTPActiveExtEditsBar(c, p)
		a.renderSSHSFTPBookmarksBar(c, p)

		// 路径导航栏（上级 + 可编辑路径 + 刷新，路径输入框强制 LTR）
		ui.Row(c).Padding(0, 8, 6, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			if a.renderCompactIconBtn(c, p, "sftp-up", uikit.IconArrowUp, i18n.T("t_ssh_sftp_up_dir_tip"), false) {
				parent := path.Dir(firstNonEmpty(ws.sftpPath, "/"))
				a.loadSFTPDirAsync(ws.sftpHostID, parent)
			}
			ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 6).Radius(6).Direction(ui.LeftToRight).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInputBase(c.Key("sftp-path-inp"), &ws.sftpPathInput).Grow(1).MinWidth(0).
					FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).
					Placeholder("/home/user").Label(i18n.T("t_ssh_sftp_remote_path_label"))
				if inp.Shortcut(0, ui.KeyEnter) {
					a.loadSFTPDirAsync(ws.sftpHostID, ws.sftpPathInput)
				}
			})
			if a.renderCompactIconBtn(c, p, "sftp-refresh", uikit.IconRefresh, i18n.T("t_ssh_sftp_refresh_tip"), false) {
				a.loadSFTPDirAsync(ws.sftpHostID, firstNonEmpty(ws.sftpPathInput, ws.sftpPath, "~"))
			}
		})

		// 上传 / 新建文件 / 新建目录操作条
		ui.Row(c).Padding(0, 8, 5, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Wrap().Children(func() {
			if a.renderSSHTinyBtn(c, p, "sftp-up-file", uikit.IconUpload, i18n.T("t_ssh_sftp_upload_file"), false) {
				a.pickAndUploadSFTP(false)
			}
			if a.renderSSHTinyBtn(c, p, "sftp-up-dir", uikit.IconFolderPlus, i18n.T("t_ssh_sftp_upload_dir"), false) {
				a.pickAndUploadSFTP(true)
			}
			if a.renderSSHTinyBtn(c, p, "sftp-new-file", uikit.IconFile, i18n.T("t_ssh_sftp_new_file_btn"), false) {
				a.openSFTPNewFileModal()
			}
			ui.Row(c).Grow(1).MinWidth(72).Height(24).Padding(0, 6).Radius(6).Direction(ui.LeftToRight).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInputBase(c.Key("sftp-mkdir-inp"), &ws.sftpNewDirName).Grow(1).MinWidth(0).
					FontSize(p.FS(10.5)).Direction(ui.LeftToRight).TextColor(p.Text).
					Placeholder(i18n.T("t_ssh_sftp_mkdir_placeholder")).Label(i18n.T("t_ssh_sftp_mkdir_label"))
				if inp.Shortcut(0, ui.KeyEnter) {
					a.createSFTPDirAsync(ws.sftpNewDirName)
				}
			})
		})

		// 过滤搜索 / 隐藏文件开关 / 排序方式
		ui.Row(c).Padding(0, 8, 6, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 6).Gap(4).Radius(6).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(10.5, 10.5).TextColor(p.TextMuted).Shrink(0)
				ui.TextInputBase(c.Key("sftp-filter-inp"), &ws.sftpFilter).Grow(1).MinWidth(0).
					FontSize(p.FS(10.5)).TextColor(p.Text).
					Placeholder(i18n.T("t_ssh_sftp_filter_placeholder")).Label(i18n.T("t_ssh_sftp_filter_placeholder"))
			})
			if uikit.RenderToggleChip(c, p, "sftp-hidden", i18n.T("t_ssh_sftp_show_hidden"), ws.sftpShowHidden) {
				ws.sftpShowHidden = !ws.sftpShowHidden
			}
			sortLbl := i18n.T("t_ssh_sftp_sort_name")
			if ws.sftpSortBy == "size" {
				sortLbl = i18n.T("t_ssh_sftp_sort_size")
			} else if ws.sftpSortBy == "mtime" {
				sortLbl = i18n.T("t_ssh_sftp_sort_time")
			}
			if a.renderSSHTinyBtn(c, p, "sftp-sort", nil, sortLbl, false) {
				switch ws.sftpSortBy {
				case "size":
					ws.sftpSortBy = "mtime"
				case "mtime":
					ws.sftpSortBy = "name"
				default:
					ws.sftpSortBy = "size"
				}
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		if ws.sftpErr != "" {
			ui.Row(c).Padding(8, 10).Gap(6).Background(p.WarningSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Warning).Shrink(0)
				ui.Text(c, ws.sftpErr).FontSize(p.FS(11)).TextColor(p.Warning).Grow(1)
			})
		}

		// 远端目录与文件列表（支持资源管理器直接拖入文件上传）
		sftpDropZone := ui.Column(c.Key("sftp-drop-zone")).Grow(1).MinHeight(0).FillWidth()
		if sftpDropZone.FileDragOver() {
			sftpDropZone.Background(p.AccentSoft).Border(2, p.Accent)
		}
		if dropped := sftpDropZone.DroppedFiles(); len(dropped) > 0 && ws.sftpHostID != "" {
			a.uploadDroppedFilesToSSH(ws.sftpHostID, firstNonEmpty(ws.sftpPath, "~"), dropped)
		}
		sftpDropZone.Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				if ws.sftpLoading {
					ui.Column(c).FillWidth().Padding(24, 12).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_ssh_sftp_loading")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
					})
					return
				}
				entries := a.filteredSortedSFTPEntries()
				if len(entries) == 0 {
					ui.Column(c).FillWidth().Padding(24, 12).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconFolder).Size(22, 22).TextColor(p.TextMuted)
						ui.Text(c, i18n.T("t_ssh_sftp_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
						ui.Text(c, i18n.T("t_ssh_sftp_drop_hint")).FontSize(p.FS(10)).TextColor(p.TextMuted)
					})
					return
				}
				ui.Column(c).FillWidth().Padding(4, 6, 8, 6).Gap(2).Children(func() {
					for _, ent := range entries {
						e := ent
						sel := ws.sftpSelectedPath == e.Path
						row := ui.ButtonBase(c.Key("sftp-e-"+e.Path)).FillWidth().Height(28).Padding(0, 6).Radius(6).
							Justify(ui.Start).AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(e.Name)
						if sel {
							row.Background(p.CardSelected).Border(1, p.AccentBorder)
						} else if row.Hovered() {
							row.Background(p.CardHover)
						}
						hovered := row.Hovered()
						var doEdit, doDown, doDel bool
						row.Children(func() {
							if e.IsDir {
								uikit.RenderFolderIcon(c, p, a.effectiveFileIconPack(), e.Name, false, false, 14.5)
							} else {
								uikit.RenderFileIcon(c, p, a.effectiveFileIconPack(), e.Name, 14.5)
							}
							ui.Text(c, e.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(500)).Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).SingleLine()
							if hovered || sel {
								if !e.IsDir {
									if a.renderMiniActionBtn(c, p, "se-ed-"+e.Path, uikit.IconEdit, i18n.T("t_ssh_sftp_edit_tip"), false) {
										doEdit = true
									}
								}
								if a.renderMiniActionBtn(c, p, "se-dl-"+e.Path, uikit.IconDownload, i18n.T("t_ssh_sftp_download_tip"), false) {
									doDown = true
								}
								if a.renderMiniActionBtn(c, p, "se-rm-"+e.Path, uikit.IconTrash, i18n.T("t_ssh_action_delete"), true) {
									doDel = true
								}
							} else if !e.IsDir {
								ui.Text(c, uikit.FormatBytes(e.Size)).FontSize(p.FS(10)).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
							}
						})
						switch {
						case doEdit:
							a.OpenRemoteFileInEditor(ws.sftpHostID, e.Path)
						case doDown:
							a.pickAndDownloadSFTP(e)
						case doDel:
							a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_sftp_title"),
								Message:      i18n.Tf("t_ssh_confirm_delete_sftp_msg", i18n.Args{"path": e.Path}),
								ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
								Danger:       true,
								OnConfirm:    func() { a.deleteSFTPEntryAsync(e) },
							})
						case row.DoubleClicked():
							if e.IsDir {
								a.loadSFTPDirAsync(ws.sftpHostID, e.Path)
							} else {
								a.OpenRemoteFileInEditor(ws.sftpHostID, e.Path)
							}
						case row.Clicked():
							ws.sftpSelectedPath = e.Path
							if e.IsDir {
								a.loadSFTPDirAsync(ws.sftpHostID, e.Path)
							}
						}
						row.ContextMenu(func(m *ui.Menu) {
							if e.IsDir {
								if m.Item(i18n.T("t_ssh_sftp_menu_open_dir")).Chosen() {
									a.loadSFTPDirAsync(ws.sftpHostID, e.Path)
								}
								if m.Item(i18n.T("t_ssh_sftp_menu_cd_here")).Chosen() {
									a.syncTerminalCDToSFTP(e.Path)
								}
							} else {
								if m.Item(i18n.T("t_ssh_sftp_edit_tip")).Chosen() {
									a.OpenRemoteFileInEditor(ws.sftpHostID, e.Path)
								}
								if m.Item(i18n.T("t_ssh_sftp_menu_ext_edit")).Chosen() {
									a.openRemoteFileExternalEditor(ws.sftpHostID, e.Path, a.sshCfg.SFTPExternalEditor)
								}
								if m.Item(i18n.T("t_ssh_sftp_menu_tail")).Chosen() {
									a.openSFTPTailModal(ws.sftpHostID, e.Path)
								}
								if m.Item(i18n.T("t_ssh_sftp_menu_diff_local")).Chosen() {
									a.openSFTPFileDiffWithLocal(e)
								}
								if m.Item(i18n.T("t_ssh_sftp_menu_cd_parent")).Chosen() {
									a.syncTerminalCDToSFTP(path.Dir(e.Path))
								}
							}
							if m.Item(i18n.T("t_ssh_sftp_download_tip")).Chosen() {
								a.pickAndDownloadSFTP(e)
							}
							m.Separator()
							if m.Item(i18n.T("t_ssh_sftp_menu_rename")).Chosen() {
								a.openSFTPRenameModal(e)
							}
							if m.Item(i18n.T("t_ssh_sftp_menu_chmod")).Chosen() {
								a.openSFTPChmodModal(e)
							}
							if m.Item(i18n.T("t_ssh_sftp_menu_copy_path")).Chosen() {
								a.copyTextToClipboard(i18n.T("t_ssh_sftp_remote_path_label"), e.Path)
							}
							m.Separator()
							if m.Item(i18n.T("t_ssh_action_delete")).Chosen() {
								a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_sftp_title"),
									Message:      i18n.Tf("t_ssh_confirm_delete_sftp_msg", i18n.Args{"path": e.Path}),
									ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
									Danger:       true,
									OnConfirm:    func() { a.deleteSFTPEntryAsync(e) },
								})
							}
						})
					}
				})
			})
		})

		// 底部实时 SFTP 传输队列面板
		if len(ws.sftpTransfers) > 0 {
			ui.Box(c).Height(1).FillWidth().Background(p.Divider)
			ui.Column(c).Shrink(0).MaxHeight(150).Padding(6, 8).Gap(4).Background(p.Card).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.Tf("t_ssh_sftp_transfers_title", i18n.Args{"count": len(ws.sftpTransfers)})).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if a.renderSSHTinyBtn(c, p, "sftp-clr-xf", nil, i18n.T("t_ssh_sftp_clear_finished"), false) && ws.xferQueue != nil {
						ws.xferQueue.ClearFinished()
					}
				})
				ui.Scroll(c).MaxHeight(110).Children(func() {
					ui.Column(c).Gap(4).Children(func() {
						for _, item := range ws.sftpTransfers {
							it := item
							ui.Column(c.Key("xf-"+it.ID)).Padding(5, 7).Gap(3).Radius(6).Background(p.SurfaceSub).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
									dirTag := i18n.T("t_ssh_sftp_dir_download")
									if it.Direction == sftpDirectionUpload {
										dirTag = i18n.T("t_ssh_sftp_dir_upload")
									}
									uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, dirTag)
									ui.Text(c, path.Base(it.RemotePath)).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).SingleLine()
									if it.State == sftpStateRunning && ws.xferQueue != nil {
										if a.renderMiniActionBtn(c, p, "xf-can-"+it.ID, uikit.IconClose, i18n.T("t_ssh_sftp_cancel_transfer_tip"), true) {
											ws.xferQueue.Cancel(it.ID)
										}
									} else {
										ui.Text(c, transferStateLabel(it.State)).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
									}
								})
								pct := it.Progress()
								ui.Box(c).FillWidth().Height(4).Radius(99).Background(p.Border).Clip().Children(func() {
									ui.Box(c).WidthPercent(float32(pct * 100)).FillHeight().Radius(99).Background(p.Accent)
								})
								if it.Error != "" {
									ui.Text(c, it.Error).FontSize(p.FS(9.5)).TextColor(p.Danger).SingleLine()
								} else if it.SpeedBPS > 0 {
									ui.Textf(c, "%s / %s · %s/s", uikit.FormatBytes(it.DoneBytes), uikit.FormatBytes(it.TotalBytes), uikit.FormatBytes(it.SpeedBPS)).
										FontSize(p.FS(9.5)).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
								}
							})
						}
					})
				})
			})
		}
	})
}

func transferStateLabel(st sftpTransferState) string {
	switch st {
	case sftpStateQueued:
		return i18n.T("t_ssh_sftp_state_queued")
	case sftpStateRunning:
		return i18n.T("t_ssh_sftp_state_running")
	case sftpStateCompleted:
		return i18n.T("t_ssh_sftp_state_completed")
	case sftpStateFailed:
		return i18n.T("t_ssh_sftp_state_failed")
	case sftpStateCanceled:
		return i18n.T("t_ssh_sftp_state_canceled")
	default:
		return string(st)
	}
}

// --- 左侧页签 2：端口转发隧道管理（Local -L / Remote -R / Dynamic SOCKS5 -D） ---

func (a *Module) renderSSHTunnelsPanel(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).Padding(8, 8).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, i18n.T("t_ssh_tunnels_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			if a.renderSSHTinyBtn(c, p, "tun-revproxy", uikit.IconSwitch, i18n.T("t_ssh_revproxy_btn"), false) {
				hid := ws.selectedHostID
				if ft := a.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.HostID != "" {
					hid = ft.HostID
				}
				a.openRevProxyModal(hid)
			}
			if a.renderSSHTinyBtn(c, p, "tun-new", uikit.IconPlus, i18n.T("t_ssh_tunnels_new_btn"), true) {
				hostID := ws.selectedHostID
				if hostID == "" && len(ws.hosts) > 0 {
					hostID = ws.hosts[0].ID
				}
				ws.tunnelModal = sshTunnelModalState{
					Open:          true,
					HostID:        hostID,
					Mode:          sshcore.TunnelLocal,
					BindHost:      "127.0.0.1",
					ListenPortTxt: "8080",
					TargetHost:    "127.0.0.1",
					TargetPortTxt: "8080",
				}
			}
		})
		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			if len(ws.tunnelRules) == 0 {
				ui.Column(c).FillWidth().Padding(24, 14).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconTunnel).Size(24, 24).TextColor(p.TextMuted)
					ui.Text(c, i18n.T("t_ssh_tunnels_empty_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
					ui.Text(c, i18n.T("t_ssh_tunnels_empty_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
				})
				return
			}
			ui.Column(c).FillWidth().Padding(8).Gap(7).Children(func() {
				for _, rule := range ws.tunnelRules {
					r := rule
					st, running := a.tunnelStatusSnapshot(r.ID)
					hostLabel := r.HostID
					if h, ok := a.findSSHHost(r.HostID); ok {
						hostLabel = h.Name
					}
					borderCol := p.Border
					if running {
						borderCol = p.Success.Alpha(0.45)
					}
					ui.Column(c.Key("tun-"+r.ID)).FillWidth().Padding(8, 10).Gap(5).Radius(8).
						Background(p.Card).Border(1, borderCol).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							dot := p.TextMuted
							if running {
								dot = p.Success
							}
							ui.Box(c).Size(6.5, 6.5).Radius(99).Background(dot).Shrink(0)
							ui.Text(c, firstNonEmpty(r.Name, string(r.Mode))).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, tunnelModeBadge(r.Mode))
						})
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Text(c, i18n.Tf("t_ssh_tunnels_host_prefix", i18n.Args{"host": hostLabel})).
								FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine().Shrink(0)
							ui.Text(c, "·").FontSize(p.FS(10)).TextColor(p.TextMuted).Shrink(0)
							ui.Text(c, tunnelMappingText(r)).
								FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).SingleLine()
						})
						a.renderSSHTunnelTopologyDiagram(c, p, r, hostLabel, running)
						if running {
							ui.Text(c, i18n.Tf("t_ssh_tunnels_running_stats", i18n.Args{
								"conns": st.ActiveConns,
								"in":    uikit.FormatBytes(st.BytesIn),
								"out":   uikit.FormatBytes(st.BytesOut),
							})).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.Success).SingleLine()
						}
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							actLabel := i18n.T("t_ssh_tunnels_start_btn")
							actIcon := uikit.IconPlay
							if running {
								actLabel = i18n.T("t_ssh_tunnels_stop_btn")
								actIcon = uikit.IconStop
							}
							if a.renderSSHTinyBtn(c, p, "tun-tog-"+r.ID, actIcon, actLabel, !running) {
								a.toggleTunnelAsync(r)
							}
							ui.Spacer(c)
							if a.renderMiniActionBtn(c, p, "tun-del-"+r.ID, uikit.IconTrash, i18n.T("t_ssh_tunnels_delete_tip"), true) {
								a.deleteSSHTunnel(r.ID)
							}
						})
					})
				}
			})
		})
	})
}

func tunnelModeBadge(m sshcore.TunnelMode) string {
	switch m {
	case sshcore.TunnelRemote:
		return i18n.T("t_ssh_tunnels_badge_remote")
	case sshcore.TunnelDynamic:
		return "-D SOCKS5"
	default:
		return i18n.T("t_ssh_tunnels_badge_local")
	}
}

func tunnelMappingText(r sshcore.TunnelRule) string {
	bind := firstNonEmpty(r.BindHost, "127.0.0.1")
	if r.Mode == sshcore.TunnelDynamic {
		return fmt.Sprintf("socks5://%s:%d", bind, r.ListenPort)
	}
	target := firstNonEmpty(r.TargetHost, "127.0.0.1")
	return fmt.Sprintf("%s:%d -> %s:%d", bind, r.ListenPort, target, r.TargetPort)
}

// --- 左侧页签 3：无 Agent 远端资源监控 & 远端 AI Agent 环境联动 ---

func (a *Module) renderSSHMonitorPanel(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	hostID := ws.selectedHostID
	if ft := a.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.HostID != "" {
		hostID = ft.HostID
	}
	host, hasHost := a.findSSHHost(hostID)
	stats, hasStats := ws.statsByHost[hostID]

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).Padding(8, 8).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if hasHost {
				uikit.RenderOSIcon(c, p, firstNonEmpty(host.OSFamily, "linux"), 14, p.Accent)
				ui.Text(c, host.Name).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			} else {
				ui.Text(c, i18n.T("t_ssh_monitor_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			}
			if hasHost {
				if a.renderSSHTinyBtn(c, p, "mon-refresh", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false) {
					a.refreshRemoteStatsAsync(host.ID, false)
				}
			}
		})
		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(8).Gap(8).Children(func() {
				if !hasHost {
					ui.Text(c, i18n.T("t_ssh_monitor_select_host_hint")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
					return
				}

				if !hasStats {
					ui.Column(c).Padding(12).Gap(6).Radius(8).Background(p.Card).Border(1, p.Border).Children(func() {
						ui.Text(c, i18n.T("t_ssh_monitor_no_data_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
						ui.Text(c, i18n.T("t_ssh_monitor_no_data_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
					})
				} else {
					// 系统概况卡片
					ui.Column(c).Padding(9, 10).Gap(4).Radius(8).Background(p.Card).Border(1, p.Border).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, firstNonEmpty(stats.OSPretty, "Linux")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
							if stats.LatencyMs > 0 {
								uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, fmt.Sprintf("%dms", stats.LatencyMs))
							}
						})
						if stats.Kernel != "" {
							ui.Text(c, stats.Kernel).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
						}
						if stats.UptimeSec > 0 {
							ui.Text(c, i18n.Tf("t_ssh_monitor_uptime", i18n.Args{"uptime": formatUptime(stats.UptimeSec)})).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
						}
					})

					// CPU 指标条
					a.renderMetricBarCard(c, p,
						i18n.Tf("t_ssh_monitor_cpu_title", i18n.Args{"cores": max(1, stats.CPUCores)}),
						fmt.Sprintf("%.1f%%", stats.CPUPercent),
						fmt.Sprintf("Load %.2f / %.2f / %.2f", stats.Load1, stats.Load5, stats.Load15),
						stats.CPUPercent/100, p.Accent)

					// 内存指标条
					memPct := 0.0
					if stats.MemTotalMB > 0 {
						memPct = float64(stats.MemUsedMB) / float64(stats.MemTotalMB)
					}
					a.renderMetricBarCard(c, p,
						i18n.T("t_ssh_monitor_mem_title"),
						fmt.Sprintf("%.0f%%", memPct*100),
						fmt.Sprintf("%.1f / %.1f GB", float64(stats.MemUsedMB)/1024, float64(stats.MemTotalMB)/1024),
						memPct, p.Cyan)

					// 磁盘指标条
					a.renderMetricBarCard(c, p,
						i18n.Tf("t_ssh_monitor_disk_title", i18n.Args{"mount": firstNonEmpty(stats.DiskMount, "/")}),
						fmt.Sprintf("%d%%", stats.DiskPercent),
						fmt.Sprintf("%.1f / %.1f GB", stats.DiskUsedGB, stats.DiskTotalGB),
						float64(stats.DiskPercent)/100, p.Warning)

					// 实时网络吞吐卡片
					ui.Column(c).Padding(8, 10).Gap(4).Radius(8).Background(p.Card).Border(1, p.Border).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, i18n.T("t_ssh_monbar_net_title")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1).SingleLine()
							ui.Text(c, fmt.Sprintf("↓ %s/s  ↑ %s/s", formatCompactBytes(stats.NetRxBPS), formatCompactBytes(stats.NetTxBPS))).
								FontSize(p.FS(11)).FontWeight(p.MonoFW(700)).Font(p.Mono()).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.Success).SingleLine()
						})
					})

					// GPU 算力摘要
					if strings.TrimSpace(stats.GPUSummary) != "" {
						ui.Column(c).Padding(9, 10).Gap(3).Radius(8).Background(p.AccentSoft).Border(1, p.AccentBorder).Children(func() {
							ui.Text(c, i18n.T("t_ssh_monitor_gpu_title")).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Accent)
							ui.Text(c, stats.GPUSummary).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text)
						})
					}
				}

				// 远端 AI Agent 环境联动卡片（AgentDeck 专属差异化能力）
				remoteEnvID := "ssh:" + host.ID
				synced := ws.remoteSynced[host.ID]
				ui.Column(c).Padding(10).Gap(7).Radius(8).Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Icon(c, uikit.IconLink).Size(13, 13).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_ssh_monitor_agents_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if synced {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_monitor_agents_synced_badge"))
						}
					})
					ui.Text(c, i18n.T("t_ssh_monitor_agents_desc")).
						FontSize(p.FS(10.5)).TextColor(p.TextSecondary)

					// 展示已同步的该主机远端 Agent 快捷编辑列表
					for _, ag := range a.remoteAgentsForEnv(remoteEnvID) {
						agCopy := ag
						ui.Row(c.Key("rag-"+agCopy.Key)).FillWidth().Padding(5, 7).Gap(6).Radius(6).
							Background(p.SurfaceSub).AlignItems(ui.Center).Children(func() {
							uikit.RenderAgentIcon(c, p, agCopy.Spec.ID, 18)
							ui.Text(c, agCopy.Spec.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
							if a.renderSSHTinyBtn(c, p, "rag-ed-"+agCopy.Key, uikit.IconEdit, i18n.T("t_ssh_action_edit"), false) {
								a.openAgentConfig(agCopy.Key, 0)
							}
						})
					}

					ui.Row(c).Gap(6).Wrap().Children(func() {
						if a.renderSSHTinyBtn(c, p, "sync-rem-ag", uikit.IconRefresh, i18n.T("t_ssh_monitor_sync_agents_btn"), true) {
							a.SyncRemoteHostAgentsAsync(host.ID)
						}
						if synced {
							if a.renderSSHTinyBtn(c, p, "goto-rem-ag", uikit.IconAgents, i18n.T("t_ssh_monitor_view_in_agents_btn"), false) {
								a.navigateWithPayload(apphost.ModuleAgents, remoteEnvID)
							}
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderMetricBarCard(c *ui.Context, p uikit.Palette, title, valStr, sub string, ratio float64, barCol ui.Color) {
	pct := float32(uikit.Clamp01(ratio) * 100)
	ui.Column(c).Padding(8, 10).Gap(4).Radius(8).Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, title).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1).SingleLine()
			ui.Text(c, valStr).FontSize(p.FS(12)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text).SingleLine()
		})
		ui.Box(c).FillWidth().Height(5).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
			ui.Box(c).WidthPercent(pct).FillHeight().Radius(99).Background(barCol)
		})
		if sub != "" {
			ui.Text(c, sub).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
		}
	})
}

func formatUptime(sec int64) string {
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	if d > 0 {
		return i18n.Tf("t_ssh_uptime_days_hours", i18n.Args{"days": d, "hours": h})
	}
	if h > 0 {
		return i18n.Tf("t_ssh_uptime_hours_mins", i18n.Args{"hours": h, "mins": m})
	}
	return i18n.Tf("t_ssh_uptime_mins", i18n.Args{"mins": max(int64(1), m)})
}

// --- 右侧终端工作区（顶层多标签 + 工具条 + 搜索 + MultiExec 广播 + 递归分屏画布 + 状态条） ---

func (a *Module) renderSSHRightWorkspace(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	activeWS := a.activeWorkspaceTab()
	focused := a.focusedTerminalTab()

	ui.Column(c).Fill().Background(p.Canvas).Children(func() {
		// 顶部工作区标签栏 + 类 MobaXterm 快捷工具按钮
		ui.Row(c).Unselectable().Height(38).Shrink(0).Padding(0, 8).Gap(5).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			if ws.leftCollapsed {
				if a.renderCompactIconBtn(c, p, "ssh-expand-left", uikit.IconSidebar, i18n.T("t_ssh_action_expand_panel_tip"), false) {
					ws.leftCollapsed = false
				}
			}

			// 顶层工作区标签列表
			ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Clip().Children(func() {
				var closeWSID string
				for _, w := range ws.workspaces {
					wCopy := w
					isActive := activeWS != nil && activeWS.ID == wCopy.ID
					ids := map[string]bool{}
					collectLeafTabIDs(wCopy.Root, ids)
					anyOnline := false
					for tid := range ids {
						if t, ok := ws.tabs[tid]; ok && t.Connected {
							anyOnline = true
							break
						}
					}

					tabBtn := ui.ButtonBase(c.Key("ssh-wstab-"+wCopy.ID)).Height(27).Padding(0, 8).Radius(6).
						AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(wCopy.Title).Shrink(0)
					tabBtn.Drag(sshWorkspaceTabDrag{WorkspaceID: wCopy.ID})
					if src, over := ui.DragOver[sshWorkspaceTabDrag](tabBtn); over && src.WorkspaceID != "" && src.WorkspaceID != wCopy.ID {
						tabBtn.Border(1.5, p.Accent)
					}
					if src, dropped := ui.Drop[sshWorkspaceTabDrag](tabBtn); dropped && src.WorkspaceID != "" && src.WorkspaceID != wCopy.ID {
						a.reorderWorkspaceTab(src.WorkspaceID, wCopy.ID)
					}
					if isActive {
						tabBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
					} else if tabBtn.Hovered() {
						tabBtn.Background(p.SurfaceSub).Border(1, p.Border)
					} else {
						tabBtn.Background(ui.Transparent).Border(1, ui.Transparent)
					}
					tabBtn.Children(func() {
						if wCopy.Color != "" {
							ui.Box(c).Size(3.5, 13).Radius(99).Background(folderAccentColor(p, wCopy.Color)).Shrink(0)
						}
						dot := p.TextMuted
						if anyOnline {
							dot = p.Success
						}
						ui.Box(c).Size(6, 6).Radius(99).Background(dot).Shrink(0)
						fg := p.TextSecondary
						if isActive {
							fg = p.Accent
						}
						ui.Text(c, uikit.TruncateText(wCopy.Title, 24)).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
						if wCopy.Locked {
							ui.Icon(c, uikit.IconShield).Size(10, 10).TextColor(p.Warning).Shrink(0)
						}
						if len(ids) > 1 {
							ui.Box(c).Padding(0, 4).Radius(99).Background(p.Card).Shrink(0).Children(func() {
								ui.Text(c, i18n.Tn("t_ssh_pane_count_badge", len(ids), nil)).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
							})
						}
						if !wCopy.Locked {
							cls := ui.ButtonBase(c.Key("ssh-wstab-cls-"+wCopy.ID)).Size(16, 16).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_action_close_tab_tip"))
							if cls.Hovered() {
								cls.Background(p.DangerSoft)
							}
							cls.Children(func() {
								ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
							})
							if cls.Clicked() {
								closeWSID = wCopy.ID
							}
						}
					})
					tabBtn.ContextMenu(func(m *ui.Menu) {
						if m.Item(i18n.T("t_ssh_tab_menu_rename_color")).Chosen() {
							a.openTabRenameModal(wCopy)
						}
						lockLbl := i18n.T("t_ssh_tab_menu_lock")
						if wCopy.Locked {
							lockLbl = i18n.T("t_ssh_tab_menu_unlock")
						}
						if m.Item(lockLbl).Chosen() {
							a.toggleWorkspaceTabLock(wCopy.ID)
						}
						if !wCopy.Locked {
							m.Separator()
							if m.Item(i18n.T("t_ssh_action_close_tab_tip")).Chosen() {
								a.CloseWorkspaceTab(wCopy.ID)
							}
						}
					})
					if closeWSID != "" {
						a.CloseWorkspaceTab(closeWSID)
						break
					}
					if tabBtn.Clicked() {
						a.touchSSHVaultActivity()
						ws.activeWSID = wCopy.ID
						if fid := firstLeafTabID(wCopy.Root); fid != "" {
							a.focusSSHTab(fid)
						}
						a.syncTerminalVisibility()
					}
				}
			})

			// 右侧快捷控制工具组（全部带清晰文字标签）
			if a.renderSSHTinyBtn(c, p, "ssh-tb-sph", uikit.IconSplitH, i18n.T("t_ssh_toolbar_split_h_btn"), false) {
				a.DuplicateFocusedTab(splitHorizontal)
			}
			if a.renderSSHTinyBtn(c, p, "ssh-tb-grid", uikit.IconGrid, i18n.T("t_ssh_toolbar_grid2x2_btn"), false) {
				a.applyQuickGrid2x2Layout()
			}
			recActive := ws.macroRecorder != nil && ws.macroRecorder.IsRecording()
			recLbl := i18n.T("t_ssh_toolbar_macro_rec_btn")
			if recActive {
				recLbl = i18n.T("t_ssh_toolbar_macro_stop_btn")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-tb-mrec", uikit.IconPlay, recLbl, recActive) {
				a.toggleMacroRecording()
			}
			if a.renderSSHTinyBtn(c, p, "ssh-tb-ai", uikit.IconSparkle, i18n.T("t_ssh_toolbar_ai_btn"), ws.aiCopilotModal.Open) {
				a.openSSHAIDiagnoseModal(focused, "")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-tb-find", uikit.IconSearch, i18n.T("t_ssh_toolbar_search_btn"), ws.searchOpen) {
				a.touchSSHVaultActivity()
				ws.searchOpen = !ws.searchOpen
			}
			if a.renderSSHTinyBtn(c, p, "ssh-tb-bcast", uikit.IconBroadcast, "MultiExec", ws.broadcastEnabled) {
				a.touchSSHVaultActivity()
				ws.broadcastEnabled = !ws.broadcastEnabled
			}
			if a.renderSSHTinyBtn(c, p, "ssh-tb-pal", uikit.IconBolt, i18n.T("t_ssh_toolbar_palette_btn"), ws.paletteModal.Open) {
				a.openSSHCommandPalette()
			}
			if a.renderSSHTinyBtn(c, p, "ssh-tb-settings", uikit.IconSettings, i18n.T("t_ssh_toolbar_settings_btn"), ws.settingsModalOpen) {
				a.touchSSHVaultActivity()
				ws.settingsModalOpen = !ws.settingsModalOpen
			}
			if focused != nil {
				if a.renderSSHTinyBtn(c, p, "ssh-tb-reconn", uikit.IconRefresh, i18n.T("t_ssh_toolbar_reconnect_btn"), false) {
					a.ReconnectTab(focused)
				}
			}
		})

		// 可选：终端搜索条
		if ws.searchOpen {
			a.renderSSHTerminalSearchBar(c, p, focused)
		}

		// 可选：MultiExec 多终端同步广播控制条
		if ws.broadcastEnabled {
			a.renderSSHMultiExecBar(c, p)
		}

		// 主画布区：空态启动台 或 递归分屏终端画布（支持单窗格临时最大化与四向拖拽分屏落点）
		ui.Box(c).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
			if activeWS == nil || activeWS.Root == nil {
				a.renderSSHEmptyWorkspace(c, p)
			} else if activeWS.ZoomedTabID != "" {
				if zt, ok := ws.tabs[activeWS.ZoomedTabID]; ok && zt != nil {
					a.renderSSHLeafPane(c, p, zt, false)
				} else {
					activeWS.ZoomedTabID = ""
					ids := map[string]bool{}
					collectLeafTabIDs(activeWS.Root, ids)
					a.renderSSHPaneNode(c, p, activeWS.Root, len(ids) > 1)
				}
			} else {
				ids := map[string]bool{}
				collectLeafTabIDs(activeWS.Root, ids)
				a.renderSSHPaneNode(c, p, activeWS.Root, len(ids) > 1)
			}
			a.renderSSHCanvasDropOverlay(c, p)
		})

		// 可选：点击底部监控栏展开的深度运维下钻面板（Top 进程 / 端口转隧道 / Docker / 多盘多卡）
		if ws.inspectDrawer.Open {
			a.renderSSHInspectFloatingPanel(c, p, focused)
		}

		// 底部紧凑遥测条（连接端点 / 实时 CPU 折线 / 内存 / 网卡 / 磁盘 / GPU / 点击下钻）
		a.renderSSHBottomTelemetry(c, p, focused)
	})
}

func (a *Module) renderSSHTerminalSearchBar(c *ui.Context, p uikit.Palette, focused *sshTerminalTab) {
	ws := a.sshWS
	ui.Row(c.Key("ssh-search-bar")).Height(34).Shrink(0).Padding(0, 10).Gap(7).
		Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, uikit.IconSearch).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
		prev := ws.searchQuery
		inp := ui.TextInputBase(c.Key("ssh-search-inp"), &ws.searchQuery).Grow(1).MaxWidth(320).
			FontSize(p.FS(12)).TextColor(p.Text).Placeholder(i18n.T("t_ssh_search_placeholder")).Label(i18n.T("t_ssh_search_label"))
		if ws.searchQuery != prev {
			a.runTerminalSearch()
		}
		if inp.Shortcut(0, ui.KeyEnter) {
			a.stepTerminalSearch(1)
		}
		if inp.Shortcut(0, ui.KeyEscape) {
			ws.searchOpen = false
		}
		if focused != nil && focused.widget != nil && ws.searchQuery != "" {
			cnt := len(focused.widget.searchMatches)
			txt := i18n.T("t_ssh_search_zero_matches")
			if cnt > 0 {
				txt = fmt.Sprintf("%d / %d", focused.widget.searchCurrent+1, cnt)
			}
			ui.Text(c, txt).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		}
		if uikit.RenderToggleChip(c, p, "ssh-find-re", ".*", ws.searchOpts.Regex) {
			ws.searchOpts.Regex = !ws.searchOpts.Regex
			a.runTerminalSearch()
		}
		if uikit.RenderToggleChip(c, p, "ssh-find-cs", "Aa", ws.searchOpts.CaseSensitive) {
			ws.searchOpts.CaseSensitive = !ws.searchOpts.CaseSensitive
			a.runTerminalSearch()
		}
		if uikit.RenderToggleChip(c, p, "ssh-find-ww", i18n.T("t_ssh_search_whole_word"), ws.searchOpts.WholeWord) {
			ws.searchOpts.WholeWord = !ws.searchOpts.WholeWord
			a.runTerminalSearch()
		}
		if ws.searchErrText != "" {
			ui.Text(c, ws.searchErrText).FontSize(p.FS(10.5)).TextColor(p.Danger).SingleLine()
		}
		if a.renderSSHTinyBtn(c, p, "ssh-find-prev", nil, i18n.T("t_ssh_search_prev"), false) {
			a.stepTerminalSearch(-1)
		}
		if a.renderSSHTinyBtn(c, p, "ssh-find-next", nil, i18n.T("t_ssh_search_next"), false) {
			a.stepTerminalSearch(1)
		}
		if a.renderSSHTinyBtn(c, p, "ssh-find-exp", uikit.IconCopy, i18n.T("t_ssh_search_export_btn"), false) {
			a.exportSearchMatchedLines()
		}
		ui.Spacer(c)
		if a.renderCompactIconBtn(c, p, "ssh-find-close", uikit.IconClose, i18n.T("t_ssh_search_close_tip"), false) {
			ws.searchOpen = false
		}
	})
}

func (a *Module) renderSSHMultiExecBar(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	ui.Column(c.Key("ssh-multiexec-bar")).Shrink(0).Padding(6, 10).Gap(5).
		Background(p.WarningSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.35)).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Icon(c, uikit.IconBroadcast).Size(13, 13).TextColor(p.Warning).Shrink(0)
			ui.Text(c, i18n.T("t_ssh_multiexec_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Warning).SingleLine()
			if uikit.RenderToggleChip(c, p, "me-all", i18n.T("t_ssh_multiexec_all_terminals"), ws.broadcastAll) {
				ws.broadcastAll = !ws.broadcastAll
			}
			if !ws.broadcastAll {
				for _, t := range ws.tabs {
					tCopy := t
					on := ws.broadcastMembers[tCopy.ID] && !tCopy.BroadcastMuted
					if uikit.RenderToggleChip(c, p, "me-m-"+tCopy.ID, tCopy.Title, on) {
						ws.broadcastMembers[tCopy.ID] = !on
						if !on {
							tCopy.BroadcastMuted = false
						}
					}
				}
			}
			ui.Spacer(c)
			if a.renderSSHTinyBtn(c, p, "me-off", uikit.IconClose, i18n.T("t_ssh_multiexec_exit_btn"), false) {
				ws.broadcastEnabled = false
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(6).Direction(ui.LeftToRight).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInputBase(c.Key("me-cmd-inp"), &ws.broadcastDraft).Grow(1).MinWidth(0).
					FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).
					Placeholder(i18n.T("t_ssh_multiexec_input_placeholder")).Label(i18n.T("t_ssh_multiexec_input_label"))
				if inp.Shortcut(0, ui.KeyEnter) && strings.TrimSpace(ws.broadcastDraft) != "" {
					a.sendCommandToTerminal(ws.broadcastDraft, true, true)
					ws.broadcastDraft = ""
				}
			})
			if a.renderSSHTinyBtn(c, p, "me-send", uikit.IconBolt, i18n.T("t_ssh_multiexec_send_btn"), true) && strings.TrimSpace(ws.broadcastDraft) != "" {
				a.sendCommandToTerminal(ws.broadcastDraft, true, true)
				ws.broadcastDraft = ""
			}
		})
	})
}

func (a *Module) renderSSHPaneNode(c *ui.Context, p uikit.Palette, node *sshPaneNode, multiPane bool) {
	if node == nil {
		return
	}
	if !node.IsSplit {
		tab := a.sshWS.tabs[node.TabID]
		if tab == nil {
			return
		}
		a.renderSSHLeafPane(c, p, tab, multiPane)
		return
	}
	if node.Ratio < 15 || node.Ratio > 85 {
		node.Ratio = 50
	}
	firstFn := func() { a.renderSSHPaneNode(c, p, node.First, true) }
	secondFn := func() { a.renderSSHPaneNode(c, p, node.Second, true) }
	if node.Direction == splitHorizontal {
		ui.SplitPercent(c.Key("ssh-sp-"+node.ID), &node.Ratio, firstFn, secondFn).
			SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 180}).
			SplitReset(50).Fill()
	} else {
		ui.SplitVerticalPercent(c.Key("ssh-sp-"+node.ID), &node.Ratio, firstFn, secondFn).
			SplitLimits(ui.SplitLimits{FirstMin: 120, SecondMin: 120}).
			SplitReset(50).Fill()
	}
}

func (a *Module) renderSSHLeafPane(c *ui.Context, p uikit.Palette, tab *sshTerminalTab, multiPane bool) {
	ws := a.sshWS
	isFocused := ws.focusedTabID == tab.ID
	borderCol := ui.Transparent
	if multiPane {
		if isFocused {
			borderCol = p.AccentBorder
		} else {
			borderCol = p.Divider
		}
	}
	pane := ui.Column(c.Key("ssh-pane-" + tab.ID)).Fill().Clip()
	if multiPane {
		pane.Border(1, borderCol)
	}
	pane.Children(func() {
		// 生产环境顶部 2px 红色警戒线，一眼识别防手滑
		envTier := ""
		if tab.Profile != nil {
			envTier = tab.Profile.EnvTier
		}
		if envTier == "prod" {
			ui.Box(c).Height(2).FillWidth().Background(p.Danger).Shrink(0)
		} else if envTier == "staging" {
			ui.Box(c).Height(2).FillWidth().Background(p.Warning).Shrink(0)
		}

		// 紧凑窗格头（展示聚焦状态、环境色标、主机/目录、日志录制/导出、单窗格静音广播、分屏与关闭）
		hdrBg := p.SurfaceSub
		if isFocused {
			hdrBg = p.Card
		}
		ui.Row(c).Unselectable().Height(26).Shrink(0).Padding(0, 8).Gap(6).
			Background(hdrBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			dot := p.TextMuted
			if tab.Connecting {
				dot = p.Warning
			} else if tab.Connected {
				dot = p.Success
			}
			ui.Box(c).Size(6, 6).Radius(99).Background(dot).Shrink(0)
			if envTier != "" {
				a.renderSSHEnvTierBadge(c, p, envTier)
			}
			ui.Text(c, tab.Title).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)
			sub := firstNonEmpty(tab.CWD, tab.StatusText)
			if sub != "" {
				subTxt := ui.Text(c, sub).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Grow(1).SingleLine()
				if tab.CWD != "" {
					subTxt.Direction(ui.LeftToRight)
				}
			} else {
				ui.Spacer(c)
			}
			if ws.broadcastEnabled {
				muteLbl := i18n.T("t_ssh_pane_broadcast_on")
				if tab.BroadcastMuted {
					muteLbl = i18n.T("t_ssh_pane_broadcast_muted")
				}
				if a.renderSSHTinyBtn(c, p, "pmute-"+tab.ID, uikit.IconBroadcast, muteLbl, !tab.BroadcastMuted) {
					tab.BroadcastMuted = !tab.BroadcastMuted
				}
			}
			if tab.session != nil {
				logging := tab.session.IsLogging()
				logLbl := i18n.T("t_ssh_log_record_btn")
				if logging {
					logLbl = i18n.T("t_ssh_log_recording_btn")
				}
				logBtn := ui.ButtonBase(c.Key("plog-"+tab.ID)).Height(19).Padding(0, 5).Radius(4).
					AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Shrink(0).Label(logLbl)
				if logging {
					logBtn.Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.5))
				} else if logBtn.Hovered() {
					logBtn.Background(p.SurfaceSub).Border(1, p.Border)
				}
				logBtn.Children(func() {
					dotC := p.TextMuted
					txtC := p.TextMuted
					if logging {
						dotC = p.Danger
						txtC = p.Danger
					}
					ui.Box(c).Size(5, 5).Radius(99).Background(dotC).Shrink(0)
					ui.Text(c, logLbl).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(txtC).SingleLine()
				})
				if logBtn.Clicked() {
					a.toggleTabSessionLogging(tab)
				}

				expBtn := ui.ButtonBase(c.Key("pexp-"+tab.ID)).Height(19).Padding(0, 5).Radius(4).
					AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Shrink(0).Label(i18n.T("t_ssh_log_export_btn"))
				if expBtn.Hovered() {
					expBtn.Background(p.SurfaceSub).Border(1, p.Border)
				}
				expBtn.Children(func() {
					ui.Text(c, i18n.T("t_ssh_log_export_btn")).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
				})
				if expBtn.Clicked() {
					a.exportTabTranscript(tab)
				}
				tsLbl := i18n.T("t_ssh_pane_ts_btn")
				if a.renderSSHTinyBtn(c, p, "pts-"+tab.ID, nil, tsLbl, tab.ShowTimestamps) {
					tab.ShowTimestamps = !tab.ShowTimestamps
				}
				paused := tab.session.IsPaused()
				pauseLbl := i18n.T("t_ssh_pane_freeze_btn")
				if paused {
					pauseLbl = i18n.T("t_ssh_pane_resume_btn")
				}
				if a.renderSSHTinyBtn(c, p, "ppause-"+tab.ID, nil, pauseLbl, paused) {
					tab.session.SetPaused(!paused)
				}
				if a.renderSSHTinyBtn(c, p, "pwatch-"+tab.ID, uikit.IconBell, i18n.T("t_ssh_pane_watch_btn"), tab.WatchCfg.Enabled) {
					a.openTabWatchModal(tab)
				}
				if a.renderSSHTinyBtn(c, p, "preset-"+tab.ID, nil, i18n.T("t_ssh_pane_reset_btn"), false) {
					tab.session.ResetTerminal()
				}
			}
			if aw := a.activeWorkspaceTab(); aw != nil && (multiPane || aw.ZoomedTabID == tab.ID) {
				zoomLbl := i18n.T("t_ssh_pane_zoom_btn")
				if aw.ZoomedTabID == tab.ID {
					zoomLbl = i18n.T("t_ssh_pane_unzoom_btn")
				}
				if a.renderSSHTinyBtn(c, p, "pzoom-"+tab.ID, uikit.IconMaximize, zoomLbl, aw.ZoomedTabID == tab.ID) {
					a.togglePaneZoom(aw, tab.ID)
				}
			}
			if a.renderSSHTinyBtn(c, p, "psph-"+tab.ID, uikit.IconSplitH, i18n.T("t_ssh_pane_split_btn"), false) {
				a.focusSSHTab(tab.ID)
				a.DuplicateFocusedTab(splitHorizontal)
			}
			if !tab.Connected && !tab.Connecting {
				if a.renderSSHTinyBtn(c, p, "prec-"+tab.ID, uikit.IconRefresh, i18n.T("t_ssh_toolbar_reconnect_btn"), false) {
					a.ReconnectTab(tab)
				}
			}
			if a.renderMiniActionBtn(c, p, "pcls-"+tab.ID, uikit.IconClose, i18n.T("t_ssh_pane_close_tip"), true) {
				a.CloseTerminalPane(tab.ID)
			}
		})

		// 可选：Zmodem 传输实时状态条或宏运行进度条
		if tab.Zmodem.Active {
			ui.Row(c).Height(26).Shrink(0).Padding(0, 10).Gap(8).Background(p.AccentSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.AccentBorder).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("Zmodem %s: %s (%s / %s)", tab.Zmodem.Direction, tab.Zmodem.FileName, uikit.FormatBytes(tab.Zmodem.Done), uikit.FormatBytes(tab.Zmodem.Total))).
					FontSize(p.FS(10.5)).FontWeight(p.FW(600)).Direction(ui.LeftToRight).TextColor(p.Accent).Grow(1).SingleLine()
				if a.renderSSHTinyBtn(c, p, "pzm-can-"+tab.ID, uikit.IconStop, i18n.T("t_ssh_action_cancel"), false) {
					a.cancelTabZmodem(tab)
				}
			})
		} else if tab.MacroRunning {
			ui.Row(c).Height(26).Shrink(0).Padding(0, 10).Gap(8).Background(p.WarningSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.4)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("t_ssh_macro_running_title")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Warning).Grow(1).SingleLine()
				if a.renderSSHTinyBtn(c, p, "pmac-stop-"+tab.ID, uikit.IconStop, i18n.T("t_ssh_macro_stop_btn"), false) {
					a.stopTabMacro(tab)
				}
			})
		}

		// 原生 GPU 自绘终端画布（强制 LTR 防止阿拉伯语下终端内容反转）
		ui.Box(c).Direction(ui.LeftToRight).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
			a.renderNativeTerminalPane(c, p, tab, isFocused)
		})
	})
}

func (a *Module) renderSSHEmptyWorkspace(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	ui.Column(c).Fill().Center().Padding(24).Gap(12).Children(func() {
		ui.Box(c).Size(52, 52).Radius(14).Background(p.AccentSoft).Border(1, p.AccentBorder).Center().Children(func() {
			ui.Icon(c, uikit.IconSSH).Size(26, 26).TextColor(p.Accent)
		})
		ui.Text(c, i18n.T("t_ssh_empty_ws_title")).FontSize(p.FS(16)).FontWeight(p.FW(700)).TextColor(p.Text)
		ui.Text(c, i18n.T("t_ssh_empty_ws_desc")).
			FontSize(p.FS(12)).TextColor(p.TextSecondary)
		ui.Row(c).Gap(8).Wrap().Justify(ui.Center).Children(func() {
			if h, ok := a.findSSHHost(ws.selectedHostID); ok {
				if uikit.RenderPrimaryAction(c, p, "ssh-emp-conn", uikit.IconPlay, i18n.Tf("t_ssh_empty_connect_btn", i18n.Args{"name": h.Name})) {
					a.ConnectSSHHost(h, "", "")
				}
			}
			if uikit.RenderPillButton(c, p, "ssh-emp-add", uikit.IconPlus, i18n.T("t_ssh_empty_new_host_btn"), false) {
				a.openNewHostModal("")
			}
			if uikit.RenderPillButton(c, p, "ssh-emp-imp", uikit.IconDownload, i18n.T("t_ssh_empty_import_btn"), false) {
				a.openSSHImportModal("ssh_config")
			}
			if uikit.RenderPillButton(c, p, "ssh-emp-loc", uikit.IconTerminal, i18n.T("t_ssh_empty_local_term_btn"), false) {
				_ = a.OpenLocalTerminalTab(apphost.TerminalLaunchRequest{}, "")
			}
		})
	})
}

func (a *Module) renderSSHBottomTelemetry(c *ui.Context, p uikit.Palette, tab *sshTerminalTab) {
	ws := a.sshWS
	cfg := &a.sshCfg
	isSSHLive := tab != nil && tab.Kind == "ssh"
	barH := float32(28)
	if isSSHLive {
		barH = 34
	}
	ui.Row(c).Unselectable().Height(barH).Shrink(0).Padding(0, 10).Gap(8).
		Background(p.StatusBar).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
		if tab == nil {
			ui.Text(c, i18n.T("t_ssh_telemetry_ready_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1).SingleLine()
			if a.renderSSHTinyBtn(c, p, "ssh-bot-cfg", uikit.IconSettings, i18n.T("t_ssh_toolbar_settings_btn"), ws.settingsModalOpen) {
				ws.settingsModalOpen = true
			}
			return
		}

		// 左侧：主机在线点 + 标题 + 延迟徽标（或本地终端状态）
		dotCol := p.TextMuted
		if tab.Connecting {
			dotCol = p.Warning
		} else if tab.Connected {
			dotCol = p.Success
		}
		ui.Box(c).Size(6.5, 6.5).Radius(99).Background(dotCol).Shrink(0)
		ui.Text(c, uikit.TruncateText(tab.Title, 16)).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)

		if !isSSHLive {
			if tab.StatusText != "" {
				ui.Text(c, tab.StatusText).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
			}
			if tab.CWD != "" {
				ui.Text(c, tab.CWD).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
			} else {
				ui.Spacer(c)
			}
			if tab.widget != nil && tab.widget.lastCols > 0 {
				ui.Textf(c, "%d×%d", tab.widget.lastCols, tab.widget.lastRows).
					FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine().Shrink(0)
			}
			return
		}

		st, hasStats := ws.statsByHost[tab.HostID]
		if hasStats && st.LatencyMs > 0 {
			latBg, latFg := p.SuccessSoft, p.Success
			if st.LatencyMs > 280 {
				latBg, latFg = p.DangerSoft, p.Danger
			} else if st.LatencyMs > 120 {
				latBg, latFg = p.WarningSoft, p.Warning
			}
			ui.Box(c).Padding(1, 5).Radius(4).Background(latBg).Shrink(0).Children(func() {
				ui.Textf(c, "%dms", st.LatencyMs).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(latFg).SingleLine()
			})
		}

		// 中段：MobaXterm 风格动态资源占用条（CPU + GPU 曲线图 / 内存条 / 网卡实时吞吐 / 磁盘条 / GPU / 运行时长）
		winW, _ := c.Size()
		ui.Row(c).Grow(1).MinWidth(0).Gap(7).AlignItems(ui.Center).Clip().Children(func() {
			if !cfg.BottomMonitorEnabled {
				if tab.CWD != "" {
					ui.Text(c, tab.CWD).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
				}
				return
			}
			if !hasStats {
				ui.Text(c, i18n.T("t_ssh_monbar_sampling")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
				return
			}

			// 1. CPU 实时占用 + GPU 实时折线趋势图（点击下钻 Top 进程）
			cpuCol := sshMetricLevelColor(p, st.CPUPercent, p.Accent)
			var cpuHist []float32
			if h := ws.statsHistory[tab.HostID]; h != nil {
				cpuHist = h.CPU
			}
			cpuBtn := ui.ButtonBase(c.Key("mon-cap-cpu")).Height(24).Padding(0, 4).Radius(5).Gap(5).
				AlignItems(ui.Center).Shrink(0).Direction(ui.LeftToRight).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_inspect_tab_procs"))
			if ws.inspectDrawer.Open && ws.inspectDrawer.SubTab == 0 {
				cpuBtn.Background(p.AccentSoft)
			} else if cpuBtn.Hovered() {
				cpuBtn.Background(p.SurfaceSub)
			}
			cpuBtn.Children(func() {
				ui.Text(c, "CPU").FontSize(p.FS(9.5)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
				ui.Textf(c, "%.0f%%", st.CPUPercent).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(cpuCol).SingleLine()
				a.renderSSHMiniSparkline(c, p, "cpu-"+tab.HostID, cpuHist, float32(st.CPUPercent), cpuCol, 38, 18)
			})
			if cpuBtn.Clicked() {
				a.openSSHInspectDrawer(tab.HostID, 0)
			}

			// 2. 内存实时占用 + 迷你进度条（点击下钻 Top 进程）
			memPct := 0.0
			if st.MemTotalMB > 0 {
				memPct = float64(st.MemUsedMB) * 100.0 / float64(st.MemTotalMB)
			}
			memCol := sshMetricLevelColor(p, memPct, p.Cyan)
			memBtn := ui.ButtonBase(c.Key("mon-cap-mem")).Height(24).Padding(0, 4).Radius(5).Gap(5).
				AlignItems(ui.Center).Shrink(0).Direction(ui.LeftToRight).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_inspect_tab_procs"))
			if memBtn.Hovered() {
				memBtn.Background(p.SurfaceSub)
			}
			memBtn.Children(func() {
				ui.Text(c, "MEM").FontSize(p.FS(9.5)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
				ui.Textf(c, "%.1f/%.0fG", float64(st.MemUsedMB)/1024.0, float64(st.MemTotalMB)/1024.0).
					FontSize(p.FS(10)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Text).SingleLine()
				a.renderSSHMiniProgressBar(c, p, memPct, memCol, 26)
			})
			if memBtn.Clicked() {
				a.openSSHInspectDrawer(tab.HostID, 0)
			}

			// 3. 实时网卡吞吐（点击下钻监听端口 + 一键转 -L 隧道）
			netBtn := ui.ButtonBase(c.Key("mon-cap-net")).Height(24).Padding(0, 4).Radius(5).Gap(4).
				AlignItems(ui.Center).Shrink(0).Direction(ui.LeftToRight).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_inspect_tab_ports"))
			if ws.inspectDrawer.Open && ws.inspectDrawer.SubTab == 1 {
				netBtn.Background(p.AccentSoft)
			} else if netBtn.Hovered() {
				netBtn.Background(p.SurfaceSub)
			}
			netBtn.Children(func() {
				ui.Text(c, "NET").FontSize(p.FS(9.5)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
				ui.Text(c, "↓"+formatCompactBytes(st.NetRxBPS)+"/s").FontSize(p.FS(10)).FontWeight(p.MonoFW(600)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.Success).SingleLine()
				ui.Text(c, "↑"+formatCompactBytes(st.NetTxBPS)+"/s").FontSize(p.FS(10)).FontWeight(p.MonoFW(600)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.Accent).SingleLine()
			})
			if netBtn.Clicked() {
				a.openSSHInspectDrawer(tab.HostID, 1)
			}

			// 4. 根磁盘占用 + 迷你进度条（点击下钻多盘/多卡）
			diskCol := sshMetricLevelColor(p, float64(st.DiskPercent), p.TextSecondary)
			diskBtn := ui.ButtonBase(c.Key("mon-cap-disk")).Height(24).Padding(0, 4).Radius(5).Gap(4).
				AlignItems(ui.Center).Shrink(0).Direction(ui.LeftToRight).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_inspect_tab_disks_gpu"))
			if ws.inspectDrawer.Open && ws.inspectDrawer.SubTab == 3 {
				diskBtn.Background(p.AccentSoft)
			} else if diskBtn.Hovered() {
				diskBtn.Background(p.SurfaceSub)
			}
			diskBtn.Children(func() {
				ui.Text(c, "DISK").FontSize(p.FS(9.5)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
				ui.Textf(c, "%d%%", st.DiskPercent).FontSize(p.FS(10)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(diskCol).SingleLine()
				a.renderSSHMiniProgressBar(c, p, float64(st.DiskPercent), diskCol, 20)
			})
			if diskBtn.Clicked() {
				a.openSSHInspectDrawer(tab.HostID, 3)
			}

			// 5. GPU 实时占用徽标（点击下钻多卡 GPU）
			hasGPU := st.GPUUtilPct > 0 || strings.TrimSpace(st.GPUSummary) != ""
			if hasGPU {
				gpuBtn := ui.ButtonBase(c.Key("mon-cap-gpu")).Height(20).Padding(0, 5).Radius(4).
					Background(p.AccentSoft).Border(1, p.AccentBorder).Center().Shrink(0).Direction(ui.LeftToRight).
					Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_inspect_tab_disks_gpu"))
				gpuBtn.Children(func() {
					ui.Textf(c, "GPU %d%%", st.GPUUtilPct).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Accent).SingleLine()
				})
				if gpuBtn.Clicked() {
					a.openSSHInspectDrawer(tab.HostID, 3)
				}
			}

			// 6. 主机运行时长（宽屏或无 GPU 徽标时展示，避免窄窗半字截断）
			if st.UptimeSec > 0 && (winW >= 1500 || (!hasGPU && winW >= 1340)) {
				ui.Text(c, formatCompactUptime(st.UptimeSec)).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine().Shrink(0)
			}
		})

		// 右侧：下钻详情按钮 + 采样频率切换 + 监控开关 + 终端尺寸
		if cfg.BottomMonitorEnabled {
			insBtn := ui.ButtonBase(c.Key("ssh-monbar-inspect")).Height(20).Padding(0, 6).Radius(4).
				AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Shrink(0).Label(i18n.T("t_ssh_inspect_btn"))
			if ws.inspectDrawer.Open {
				insBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
			} else {
				insBtn.Background(p.Card).Border(1, p.Border)
			}
			insBtn.Children(func() {
				fg := p.TextSecondary
				if ws.inspectDrawer.Open {
					fg = p.Accent
				}
				ui.Text(c, i18n.T("t_ssh_inspect_btn")).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
			})
			if insBtn.Clicked() {
				a.openSSHInspectDrawer(tab.HostID, ws.inspectDrawer.SubTab)
			}
		}
		if cfg.BottomMonitorEnabled {
			ivBtn := ui.ButtonBase(c.Key("ssh-monbar-iv")).Height(20).Padding(0, 5).Radius(4).
				Center().Cursor(ui.CursorPointer).Shrink(0).Background(p.Card).Border(1, p.Border).Label(i18n.T("t_ssh_settings_monitor_interval"))
			if ivBtn.Hovered() {
				ivBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
			}
			ivBtn.Children(func() {
				ui.Textf(c, "%ds", cfg.MonitorIntervalSec).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
			})
			if ivBtn.Clicked() {
				switch cfg.MonitorIntervalSec {
				case 2:
					cfg.MonitorIntervalSec = 3
				case 3:
					cfg.MonitorIntervalSec = 5
				default:
					cfg.MonitorIntervalSec = 2
				}
				a.saveSSHConfigAsync()
			}
		}

		monLbl := i18n.T("t_ssh_monbar_live_off")
		if cfg.BottomMonitorEnabled {
			monLbl = i18n.T("t_ssh_monbar_live_on")
		}
		togBtn := ui.ButtonBase(c.Key("ssh-monbar-tog")).Height(20).Padding(0, 6).Radius(4).
			AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Shrink(0).Label(i18n.T("t_ssh_monbar_toggle_tip"))
		if cfg.BottomMonitorEnabled {
			togBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
		} else {
			togBtn.Background(p.Card).Border(1, p.Border)
		}
		togBtn.Children(func() {
			fg := p.TextMuted
			if cfg.BottomMonitorEnabled {
				fg = p.Accent
			}
			ui.Icon(c, uikit.IconMonitor).Size(10.5, 10.5).TextColor(fg).Shrink(0)
			ui.Text(c, monLbl).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
		})
		if togBtn.Clicked() {
			cfg.BottomMonitorEnabled = !cfg.BottomMonitorEnabled
			a.saveSSHConfigAsync()
			if cfg.BottomMonitorEnabled && tab.Connected && !a.isDemo() {
				a.refreshRemoteStatsAsync(tab.HostID, false)
			}
		}

		if tab.widget != nil && tab.widget.lastCols > 0 {
			ui.Textf(c, "%d×%d", tab.widget.lastCols, tab.widget.lastRows).
				FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine().Shrink(0)
		}
	})
}

func sshMetricLevelColor(p uikit.Palette, pct float64, normal ui.Color) ui.Color {
	if pct >= 90 {
		return p.Danger
	}
	if pct >= 75 {
		return p.Warning
	}
	return normal
}

func (a *Module) renderSSHMiniProgressBar(c *ui.Context, p uikit.Palette, pct float64, barCol ui.Color, w float32) {
	clamped := float32(uikit.Clamp01(pct / 100.0))
	ui.Box(c).Size(w, 5).Radius(99).Background(p.Border).Clip().Shrink(0).Children(func() {
		ui.Box(c).WidthPercent(clamped * 100).FillHeight().Radius(99).Background(barCol)
	})
}

// renderSSHMiniSparkline 使用原生 GPU Painter 在底部状态栏绘制 MobaXterm 风格动态趋势微折线图
func (a *Module) renderSSHMiniSparkline(c *ui.Context, p uikit.Palette, key string, points []float32, curVal float32, lineCol ui.Color, w, h float32) {
	pts := points
	if len(pts) == 0 {
		pts = []float32{curVal, curVal}
	} else if len(pts) == 1 {
		pts = []float32{pts[0], pts[0]}
	}
	snap := append([]float32(nil), pts...)
	bgCol := p.Card
	if p.Dark {
		bgCol = ui.RGBA(15, 23, 42, 0.72)
	}
	gridCol := p.Border.Alpha(0.55)
	fillCol := lineCol.Alpha(0.22)
	ui.Box(c.Key("sp-"+key)).Size(w, h).Radius(4).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Fill(r, bgCol, 4)
		pt.Stroke(r, gridCol, 4, 1)
		// 中位 50% 辅助参考线
		midY := r.Y + r.H*0.5
		pt.Line(r.X+2, midY, r.X+r.W-2, midY, 0.7, gridCol)

		n := len(snap)
		if n < 2 {
			return
		}
		padX := float32(2.5)
		padY := float32(2.5)
		plotW := r.W - padX*2
		plotH := r.H - padY*2
		if plotW <= 2 || plotH <= 2 {
			return
		}
		stepX := plotW / float32(n-1)
		pointXY := func(i int) (float32, float32) {
			v := snap[i]
			if v < 0 {
				v = 0
			}
			if v > 100 {
				v = 100
			}
			x := r.X + padX + float32(i)*stepX
			y := r.Y + r.H - padY - (v/100.0)*plotH
			return x, y
		}
		// 柔和垂直柱底阴影 + 连续高亮折线
		for i := 0; i < n; i++ {
			x, y := pointXY(i)
			barH := (r.Y + r.H - padY) - y
			if barH > 0.5 {
				pt.Fill(ui.Rect{X: x - 0.8, Y: y, W: 1.6, H: barH}, fillCol, 0)
			}
			if i > 0 {
				px, py := pointXY(i - 1)
				pt.Line(px, py, x, y, 1.35, lineCol)
			}
		}
		// 最右侧最新采样高亮呼吸点
		lx, ly := pointXY(n - 1)
		pt.Fill(ui.Rect{X: lx - 1.6, Y: ly - 1.6, W: 3.2, H: 3.2}, lineCol, 99)
	})
}

func formatCompactBytes(b int64) string {
	if b < 0 {
		b = 0
	}
	switch {
	case b >= 1024*1024*1024:
		return fmt.Sprintf("%.1fG", float64(b)/(1024*1024*1024))
	case b >= 1024*1024:
		return fmt.Sprintf("%.1fM", float64(b)/(1024*1024))
	case b >= 1024:
		return fmt.Sprintf("%.0fK", float64(b)/1024)
	default:
		return fmt.Sprintf("%dB", b)
	}
}

func formatCompactUptime(sec int64) string {
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	if d > 0 {
		return fmt.Sprintf("%dd%dh", d, h)
	}
	if h > 0 {
		return fmt.Sprintf("%dh%dm", h, m)
	}
	return fmt.Sprintf("%dm", max(int64(1), m))
}

// --- SSH 面板紧凑按钮辅助控件 ---

func (a *Module) renderSSHTinyBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, label string, accent bool) bool {
	btn := ui.ButtonBase(c.Key("st-"+key)).Height(24).Padding(0, 7).Radius(6).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if accent {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if accent {
		fg = p.Accent
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(11.5, 11.5).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (a *Module) renderMiniActionBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, tip string, danger bool) bool {
	btn := ui.ButtonBase(c.Key("ma-"+key)).Size(20, 20).Radius(5).Center().
		Cursor(ui.CursorPointer).Label(tip).Shrink(0)
	if btn.Hovered() {
		if danger {
			btn.Background(p.DangerSoft)
		} else {
			btn.Background(p.AccentSoft)
		}
	}
	col := p.TextMuted
	if btn.Hovered() {
		if danger {
			col = p.Danger
		} else {
			col = p.Accent
		}
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(11, 11).TextColor(col)
	})
	return btn.Clicked()
}
