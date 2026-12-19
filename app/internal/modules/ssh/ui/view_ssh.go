package ui

import (
	apphost "agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"fmt"
	"path"
	"strings"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderSSHModule 渲染类 MobaXterm 一体化 SSH / SFTP / 端口转发 / 远端监控与多屏终端工作台
func (a *Module) renderSSHModule(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}

	ui.DynamicOn(func() bool {
		a.treeRev.Track()
		return ws.leftCollapsed
	}, func(collapsed bool) {
		if collapsed {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				a.renderSSHRightWorkspace(p)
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
		prevCompact := ws.leftWidth < 290 && !a.isCJK()
		leftWidthSig := uikit.BindFloat32(&ws.leftWidth, func(v float32) {
			compact := v < 290 && !a.isCJK()
			if compact != prevCompact {
				prevCompact = compact
				a.bumpTree()
			}
		})
		ui.Split(leftWidthSig,
			func() { a.renderSSHLeftPanel(p) },
			func() { a.renderSSHRightWorkspace(p) },
		).Limits(ui.SplitLimits{
			FirstMin:  firstMin,
			FirstMax:  460,
			SecondMin: 380,
		}).Reset(defaultW).Key("ssh-ws-split").Style(s.Grow(1), s.MinHeight(0))
	})
}

// --- 左侧 MobaXterm 风格四合一面板（会话树 / SFTP 随动 / 端口转发 / 监控与远端 Agent） ---

func (a *Module) renderSSHLeftPanel(p uikit.Palette) {
	ws := a.sshWS

	ui.Column().Unselectable().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Rail)).Children(func() {
		// 顶部四功能子页签切换条 + 折叠按钮（稳定挂载，仅响应式更新活跃态与窄宽标签显隐）
		ui.Row().Style(s.Height(38), s.NoShrink(true), s.Padding(0, 6), s.Gap(3), s.Align(s.Center)).Children(func() {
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
			for _, tabItem := range tabs {
				t := tabItem
				hovered := ui.NewSignal(false)
				isActive := func() bool {
					a.treeRev.Track()
					return ws.leftPanelTab == t.idx
				}
				btn := ui.ButtonBase().Key(fmt.Sprintf("ssh-ltab-%d", t.idx)).Style(
					s.Grow(1), s.Height(26), s.Padding(0, 4), s.Radius(6),
					s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
					s.Background(func() s.Color {
						if isActive() {
							return p.AccentSoft
						}
						if hovered.Get() {
							return p.SurfaceSub
						}
						return s.Transparent
					}),
				).Label(t.label)
				btn.OnHover(func(in bool) { hovered.Set(in) })
				fgFn := func() s.Color {
					if isActive() {
						return p.Accent
					}
					return p.TextSecondary
				}
				btn.Children(func() {
					ui.Icon(t.icon).Style(uikit.SizeAttr(12, 12), s.TextColor(fgFn), s.NoShrink(true))
					ui.Show(func() bool {
						a.treeRev.Track()
						return !(ws.leftWidth < 290 && !a.isCJK())
					}, func() {
						ui.Text(t.label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fgFn), s.SingleLine(true))
					})
				})
				btn.OnClick(uikit.Action(func() {
					a.touchSSHVaultActivity()
					ws.leftPanelTab = t.idx
					a.bumpTree()
					if t.idx == 1 && ws.sftpHostID == "" && ws.selectedHostID != "" {
						a.loadSFTPDirAsync(ws.selectedHostID, "~")
					}
				}))
			}
			a.renderCompactIconBtn(p, "ssh-collapse-left", uikit.IconSidebar, i18n.T("t_ssh_action_collapse_panel_tip"), false, func() {
				ws.leftCollapsed = true
				a.bumpTree()
			})
		})

		a.renderSSHVaultLockBanner(p)

		ui.DynamicOn(func() int {
			a.treeRev.Track()
			return ws.leftPanelTab
		}, func(tabIdx int) {
			switch tabIdx {
			case 0:
				a.renderSSHSessionTreePanelV2(p)
			case 1:
				a.renderSSHSFTPPanel(p)
			case 2:
				a.renderSSHTunnelsPanel(p)
			case 3:
				a.renderSSHMonitorPanel(p)
			}
		})
	})
}

func (a *Module) renderSSHSessionTreePanel(p uikit.Palette) {
	ws := a.sshWS
	q := strings.ToLower(strings.TrimSpace(a.searchQuery()))
	if a.activeModule() != apphost.ModuleSSH {
		q = ""
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		// 紧凑操作条：新建主机 / 新建分组 / 密钥库 / 导入 / 导出 / 批量测速
		ui.Row().Style(s.Padding(6, 8, 6, 8), s.Gap(4), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
			a.renderSSHTinyBtn(p, "ssh-add-host", uikit.IconPlus, i18n.T("t_ssh_action_add_host"), false, func() {
				a.openNewHostModal("")
			})
			a.renderSSHTinyBtn(p, "ssh-add-folder", uikit.IconFolderPlus, i18n.T("t_ssh_action_add_folder"), false, func() {
				ws.folderModal = sshFolderModalState{Open: true}
			})
			a.renderSSHTinyBtn(p, "ssh-key-vault", uikit.IconKey, i18n.T("t_ssh_action_key_vault"), ws.keyVaultModal.Open, func() {
				a.openKeyVaultModal()
			})
			a.renderSSHTinyBtn(p, "ssh-import", uikit.IconDownload, i18n.T("t_ssh_action_import"), false, func() {
				a.openSSHImportModal("paste")
			})
			a.renderSSHTinyBtn(p, "ssh-export", uikit.IconUpload, i18n.T("t_ssh_action_export"), false, func() {
				a.openSSHExportModal(sshcore.ExportFormatURI)
			})
			probeLbl := i18n.T("t_ssh_action_probe_all")
			if ws.batchTesting {
				probeLbl = i18n.T("t_ssh_action_probing")
			}
			a.renderSSHTinyBtn(p, "ssh-probe-all", uikit.IconMonitor, probeLbl, ws.batchTesting, func() {
				a.testAllHostsAsync()
			})
			ui.Spacer()

			ui.Textf("%d", len(ws.hosts)).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		// 层级会话树主体
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(6, 6, 10, 6), s.Gap(2)).Children(func() {
				if len(ws.hosts) == 0 && len(ws.folders) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(22, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_ssh_empty_no_hosts_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
						ui.Text(i18n.T("t_ssh_empty_no_hosts_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
					})
					return
				}
				a.renderSSHFolderBranch(p, "", 0, map[string]bool{}, q)
			})
		})
	})
}

func (a *Module) renderSSHFolderBranch(p uikit.Palette, parentID string, depth int, visited map[string]bool, filterQ string) {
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

		hoveredSig := ui.NewSignal(false)
		row := ui.ButtonBase().Key("ssh-fld-"+f.ID).Style(
			s.Width(s.Fill), s.Height(27), s.Padding(0, 6), s.PaddingStart(6+indent), s.Radius(6),
			s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.SurfaceSub)),
		).Label(f.Name)
		row.OnHover(func(in bool) { hoveredSig.Set(in) })
		row.Children(func() {
			chev := uikit.IconChevronRight
			if expanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(chev).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(f.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			ui.Show(hoveredSig.Get, func() {
				a.renderMiniActionBtn(p, "fld-add-"+f.ID, uikit.IconPlus, i18n.T("t_ssh_folder_add_host"), false, func() {
					a.openNewHostModal(f.ID)
				})
				a.renderMiniActionBtn(p, "fld-del-"+f.ID, uikit.IconTrash, i18n.T("t_ssh_folder_delete"), true, func() {
					a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_folder_title"),
						Message:      i18n.Tf("t_ssh_confirm_delete_folder_msg", i18n.Args{"name": f.Name}),
						ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
						Danger:       true,
						OnConfirm:    func() { a.deleteSSHFolder(f.ID) },
					})
				})
			}, func() {
				if hostCount > 0 {
					ui.Textf("%d", hostCount).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
				}
			})
		})
		row.OnClick(uikit.Action(func() {
			ws.folderExpanded[f.ID] = !ws.folderExpanded[f.ID]
		}))
		row.ContextMenu(func(m *ui.Menu) {
			m.Item(i18n.T("t_ssh_folder_add_host")).OnClick(uikit.Action(func() {
				a.openNewHostModal(f.ID)
			}))
			m.Item(i18n.T("t_ssh_folder_add_subfolder")).OnClick(uikit.Action(func() {
				ws.folderModal = sshFolderModalState{Open: true, ParentID: f.ID}
			}))
			m.Separator()
			m.Item(i18n.T("t_ssh_folder_delete")).OnClick(uikit.Action(func() {
				a.deleteSSHFolder(f.ID)
			}))
		})

		if expanded {
			a.renderSSHFolderBranch(p, f.ID, depth+1, visited, filterQ)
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
		a.renderSSHHostTreeRow(p, h, indent)
	}
}

func (a *Module) renderSSHHostTreeRow(p uikit.Palette, h sshcore.HostProfile, indent float32) {
	ws := a.sshWS
	selected := ws.selectedHostID == h.ID
	online := ws.activeHostIDs[h.ID]

	hoveredSig := ui.NewSignal(false)
	cardAttrs := []s.Attr{
		s.Width(s.Fill), s.Padding(5, 6), s.PaddingStart(8 + indent), s.Radius(7),
		s.Justify(s.Start), s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
	}
	if selected {
		cardAttrs = append(cardAttrs, s.Background(p.CardSelected), s.BorderColor(p.AccentBorder))
	} else {
		cardAttrs = append(cardAttrs, s.Background(s.Transparent), s.BorderColor(s.Transparent), s.Hover(s.Background(p.CardHover), s.BorderColor(p.Border)))
	}
	card := ui.ButtonBase().Key("ssh-host-"+h.ID).Style(cardAttrs...).Label(a.sshHostLabel(h))
	card.OnHover(func(in bool) { hoveredSig.Set(in) })
	card.Children(func() {
		// 在线状态圆点 + OS 品牌图标
		dotCol := p.BorderStrong
		if online {
			dotCol = p.Success
		}

		ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
		uikit.RenderOSIcon(p, firstNonEmpty(h.OSFamily, "linux"), 13, p.TextSecondary)

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
				fw := 500
				fg := p.TextSecondary
				if selected || online {
					fw = 600
					fg = p.Text
				}

				ui.Text(a.sshHostLabel(h)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(fw))), s.TextColor(fg), s.Grow(1), s.SingleLine(true))
				if h.EnvTier != "" {
					a.renderSSHEnvTierBadge(p, h.EnvTier)
				}

				ui.Show(func() bool { return !hoveredSig.Get() && !selected }, func() {
					if ws.testingHost[h.ID] {
						ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(p.AccentSoft), s.NoShrink(true)).Children(func() {
							ui.Text(i18n.T("t_ssh_host_badge_probing")).Style(s.FontSize(p.FS(9)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
						})
					} else if tr, hasTR := ws.testResults[h.ID]; hasTR {
						if tr.OK {
							ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(p.SuccessSoft), s.NoShrink(true)).Children(func() {
								ui.Textf("%dms", tr.TotalMs).Style(s.FontSize(p.FS(9)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Success), s.SingleLine(true))
							})
						} else {
							ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(p.DangerSoft), s.NoShrink(true)).Children(func() {
								ui.Text(i18n.T("t_ssh_host_badge_unreachable")).Style(s.FontSize(p.FS(9)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Danger), s.SingleLine(true))
							})
						}
					}
					if h.JumpHostID != "" {
						ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(p.AccentSoft), s.NoShrink(true)).Children(func() {
							ui.Text(i18n.T("t_ssh_host_badge_jump")).Style(s.FontSize(p.FS(9)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
						})
					}
				})
			})

			ui.Text(a.maskSSHEndpoint(h.EndpointLabel())).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
		})

		ui.Show(func() bool { return hoveredSig.Get() || selected }, func() {
			a.renderMiniActionBtn(p, "hc-"+h.ID, uikit.IconPlay, i18n.T("t_ssh_host_connect_tab_tip"), false, func() {
				ws.selectedHostID = h.ID
				a.ConnectSSHHost(h, "", "")
			})
			a.renderMiniActionBtn(p, "hs-"+h.ID, uikit.IconSplitH, i18n.T("t_ssh_host_connect_split_h_tip"), false, func() {
				ws.selectedHostID = h.ID
				a.ConnectSSHHost(h, splitHorizontal, "")
			})
			a.renderMiniActionBtn(p, "he-"+h.ID, uikit.IconEdit, i18n.T("t_ssh_host_edit_tip"), false, func() {
				a.openEditHostModal(h)
			})
		})
	})

	card.OnClick(uikit.Action(func() {
		ws.selectedHostID = h.ID
		if ws.sftpFollow && online {
			a.loadSFTPDirAsync(h.ID, "~")
		}
	}))
	card.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
			uikit.Action(func() {
				ws.selectedHostID = h.ID
				a.ConnectSSHHost(h, "", "")
			})()
		}
	})

	card.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("t_ssh_host_menu_connect")).OnClick(uikit.Action(func() {
			a.ConnectSSHHost(h, "", "")
		}))
		m.Item(i18n.T("t_ssh_host_menu_split_h")).OnClick(uikit.Action(func() {
			a.ConnectSSHHost(h, splitHorizontal, "")
		}))
		m.Item(i18n.T("t_ssh_host_menu_split_v")).OnClick(uikit.Action(func() {
			a.ConnectSSHHost(h, splitVertical, "")
		}))
		m.Separator()
		m.Item(i18n.T("t_ssh_host_menu_test")).OnClick(uikit.Action(func() {
			a.testSavedHostAsync(h)
		}))
		if h.EffectiveProtocol() == sshcore.ProtocolSSH {
			m.Item(i18n.T("t_ssh_host_menu_reset_fp")).OnClick(uikit.Action(func() {
				a.confirm(apphost.ConfirmSpec{
					Title:        i18n.T("t_ssh_confirm_reset_fp_title"),
					Message:      i18n.Tf("t_ssh_confirm_reset_fp_msg", i18n.Args{"name": a.sshHostLabel(h), "endpoint": a.maskSSHEndpoint(h.EndpointLabel())}),
					ConfirmLabel: i18n.T("t_ssh_action_confirm_reset_fp"),
					Danger:       true,
					OnConfirm:    func() { a.resetHostKnownKey(h, nil) },
				})
			}))
		}
		m.Item(i18n.T("t_ssh_host_menu_browse_sftp")).OnClick(uikit.Action(func() {
			ws.selectedHostID = h.ID
			ws.leftPanelTab = 1
			a.loadSFTPDirAsync(h.ID, "~")
		}))
		m.Item(i18n.T("t_ssh_host_menu_sync_agents")).OnClick(uikit.Action(func() {
			a.SyncRemoteHostAgentsAsync(h.ID)
		}))
		m.Separator()
		m.Item(i18n.T("t_ssh_host_menu_edit")).OnClick(uikit.Action(func() {
			a.openEditHostModal(h)
		}))
		m.Item(i18n.T("t_ssh_host_menu_delete")).OnClick(uikit.Action(func() {
			a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_host_title"),
				Message:      i18n.Tf("t_ssh_confirm_delete_host_msg", i18n.Args{"name": h.Name, "endpoint": a.maskSSHEndpoint(h.EndpointLabel())}),
				ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
				Danger:       true,
				OnConfirm:    func() { a.deleteSSHHost(h.ID) },
			})
		}))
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

func (a *Module) renderSSHSFTPPanel(p uikit.Palette) {
	ws := a.sshWS
	filterRev := ui.NewSignal(uint64(0))
	sftpDragOver := ui.NewSignal(false)

	pathSig := uikit.BindString(&ws.sftpPathInput)
	mkdirSig := uikit.BindString(&ws.sftpNewDirName)
	filterSig := uikit.BindString(&ws.sftpFilter, func(_ string) {
		filterRev.Set(filterRev.Peek() + 1)
	})
	ui.Watch(func() [3]string {
		a.sftpRev.Track()
		return [3]string{ws.sftpPathInput, ws.sftpNewDirName, ws.sftpFilter}
	}, func(next, _ [3]string) {
		if pathSig.Peek() != next[0] {
			pathSig.Set(next[0])
		}
		if mkdirSig.Peek() != next[1] {
			mkdirSig.Set(next[1])
		}
		if filterSig.Peek() != next[2] {
			filterSig.Set(next[2])
		}
	})

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		// 主机归属与随动终端开关 + 活跃外部编辑器热同步条 + SFTP 常用目录书签与远端搜索/目录同步操作条
		ui.Row().Style(s.Padding(7, 8, 5, 8), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(uikit.IconSFTP).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(func() string {
				a.sftpRev.Track()
				a.treeRev.Track()
				if h, ok := a.findSSHHost(ws.sftpHostID); ok {
					return h.Name
				}
				if h, ok := a.findSSHHost(ws.selectedHostID); ok {
					return h.Name
				}
				return i18n.T("t_ssh_sftp_no_host_selected")
			}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			renderSSHToggleChipReactive(p, "sftp-follow",
				func() string { return i18n.T("t_ssh_sftp_follow_terminal") },
				func() bool { a.sftpRev.Track(); return ws.sftpFollow },
				func() {
					ws.sftpFollow = !ws.sftpFollow
					a.bumpSFTP()
					if ws.sftpFollow {
						if ft := a.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.HostID != "" {
							a.loadSFTPDirAsync(ft.HostID, firstNonEmpty(ft.CWD, "~"))
						}
					}
				})
		})

		a.renderSSHSFTPActiveExtEditsBar(p)
		a.renderSSHSFTPBookmarksBar(p)

		// 路径导航栏（上级 + 可编辑路径 + 刷新，路径输入框强制 LTR，常驻避免输入丢焦）
		ui.Row().Style(s.Padding(0, 8, 6, 8), s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			a.renderCompactIconBtn(p, "sftp-up", uikit.IconArrowUp, i18n.T("t_ssh_sftp_up_dir_tip"), false, func() {
				parent := path.Dir(firstNonEmpty(ws.sftpPath, "/"))
				a.loadSFTPDirAsync(ws.sftpHostID, parent)
			})

			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 6), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight).
				Children(func() {
					ui.TextInputBase(pathSig).
						Placeholder("/home/user").
						OnSubmit(uikit.Action(func() {
							a.loadSFTPDirAsync(ws.sftpHostID, ws.sftpPathInput)
						})).
						Key("sftp-path-inp").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(
						p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight).
						Label(i18n.T("t_ssh_sftp_remote_path_label"))
				})
			a.renderCompactIconBtn(p, "sftp-refresh", uikit.IconRefresh, i18n.T("t_ssh_sftp_refresh_tip"), false, func() {
				a.loadSFTPDirAsync(ws.sftpHostID, firstNonEmpty(ws.sftpPathInput, ws.sftpPath, "~"))
			})
		})

		// 上传 / 新建文件 / 新建目录操作条
		ui.Row().Style(s.Padding(0, 8, 5, 8), s.Gap(4), s.Align(s.Center), s.NoShrink(true), s.Wrap(true)).Children(func() {
			a.renderSSHTinyBtn(p, "sftp-up-file", uikit.IconUpload, i18n.T("t_ssh_sftp_upload_file"), false, func() {
				a.pickAndUploadSFTP(false)
			})
			a.renderSSHTinyBtn(p, "sftp-up-dir", uikit.IconFolderPlus, i18n.T("t_ssh_sftp_upload_dir"), false, func() {
				a.pickAndUploadSFTP(true)
			})
			a.renderSSHTinyBtn(p, "sftp-new-file", uikit.IconFile, i18n.T("t_ssh_sftp_new_file_btn"), false, func() {
				a.openSFTPNewFileModal()
			})

			ui.Row().Style(s.Grow(1), s.MinWidth(72), s.Height(24), s.Padding(0, 6), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight).
				Children(func() {
					ui.TextInputBase(mkdirSig).
						Placeholder(i18n.T("t_ssh_sftp_mkdir_placeholder")).
						OnSubmit(uikit.Action(func() {
							a.createSFTPDirAsync(ws.sftpNewDirName)
						})).
						Key("sftp-mkdir-inp").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
						Label(i18n.T("t_ssh_sftp_mkdir_label"))
				})
		})

		// 过滤搜索 / 隐藏文件开关 / 排序方式
		ui.Row().Style(s.Padding(0, 8, 6, 8), s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 6), s.Gap(4), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.TextInputBase(filterSig).
					Placeholder(i18n.T("t_ssh_sftp_filter_placeholder")).Key("sftp-filter-inp").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.TextColor(p.Text)).
					Label(i18n.T("t_ssh_sftp_filter_placeholder"))
			})
			renderSSHToggleChipReactive(p, "sftp-hidden",
				func() string { return i18n.T("t_ssh_sftp_show_hidden") },
				func() bool { a.sftpRev.Track(); return ws.sftpShowHidden },
				func() {
					ws.sftpShowHidden = !ws.sftpShowHidden
					a.bumpSFTP()
				})

			a.renderSSHTinyBtnReactive(p, "sftp-sort", nil,
				func() string {
					a.sftpRev.Track()
					if ws.sftpSortBy == "size" {
						return i18n.T("t_ssh_sftp_sort_size")
					}
					if ws.sftpSortBy == "mtime" {
						return i18n.T("t_ssh_sftp_sort_time")
					}
					return i18n.T("t_ssh_sftp_sort_name")
				},
				nil,
				func() {
					switch ws.sftpSortBy {
					case "size":
						ws.sftpSortBy = "mtime"
					case "mtime":
						ws.sftpSortBy = "name"
					default:
						ws.sftpSortBy = "size"
					}
					a.bumpSFTP()
				})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		ui.Show(func() bool {
			a.sftpRev.Track()
			return ws.sftpErr != ""
		}, func() {
			ui.Row().Style(s.Padding(8, 10), s.Gap(6), s.Background(p.WarningSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Warning), s.NoShrink(true))
				ui.Text(func() string {
					a.sftpRev.Track()
					return ws.sftpErr
				}).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning), s.Grow(1))
			})
		})

		// 远端目录与文件列表（支持资源管理器直接拖入文件上传）
		sftpDropZone := ui.Column().Key("sftp-drop-zone").Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
			s.BorderWidth(2),
			s.Background(func() s.Color {
				if sftpDragOver.Get() {
					return p.AccentSoft
				}
				return s.Transparent
			}),
			s.BorderColor(func() s.Color {
				if sftpDragOver.Get() {
					return p.Accent
				}
				return s.Transparent
			}),
		)
		sftpDropZone.OnFileDragOver(func(over bool) {
			sftpDragOver.Set(over)
		})
		sftpDropZone.OnFileDrop(func(dropped []string) {
			sftpDragOver.Set(false)
			if len(dropped) > 0 && ws.sftpHostID != "" {
				uikit.Action(func() {
					a.uploadDroppedFilesToSSH(ws.sftpHostID, firstNonEmpty(ws.sftpPath, "~"), dropped)
				})()
			}
		})
		sftpDropZone.Children(func() {
			type sftpListModeKey struct {
				loading  bool
				empty    bool
				iconPack uikit.FileIconPackID
			}
			ui.DynamicOn(func() sftpListModeKey {
				a.sftpRev.Track()
				_ = filterRev.Get()
				if ws.sftpLoading {
					return sftpListModeKey{loading: true}
				}
				return sftpListModeKey{
					loading:  false,
					empty:    len(a.cachedSortedSFTPEntries()) == 0,
					iconPack: a.effectiveFileIconPack(),
				}
			}, func(mode sftpListModeKey) {
				if mode.loading {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24, 12), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_ssh_sftp_loading")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
					})
					return
				}
				if mode.empty {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24, 12), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(22, 22), s.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_ssh_sftp_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_ssh_sftp_drop_hint")).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted))
					})
					return
				}
				iconPack := mode.iconPack
				ui.List(func() []sshSFTPCachedRow {
					a.sftpRev.Track()
					_ = filterRev.Get()
					return a.cachedSortedSFTPEntries()
				}, func(cr sshSFTPCachedRow) string { return cr.Entry.Path }, func(cr sshSFTPCachedRow, _ ui.ListRow) {
					e := cr.Entry
					hoveredSig := ui.NewSignal(false)
					isSel := func() bool {
						a.sftpRev.Track()
						return ws.sftpSelectedPath == e.Path
					}
					row := ui.ButtonBase().Key("sftp-e-"+e.Path).Style(
						s.Width(s.Fill), s.Height(28), s.Padding(0, 6), s.Radius(6),
						s.Justify(s.Start), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
						s.BorderWidth(1),
						s.Background(func() s.Color {
							if isSel() {
								return p.CardSelected
							}
							if hoveredSig.Get() {
								return p.CardHover
							}
							return s.Transparent
						}),
						s.BorderColor(func() s.Color {
							if isSel() {
								return p.AccentBorder
							}
							return s.Transparent
						}),
					).Label(e.Name)
					row.OnHover(func(in bool) { hoveredSig.Set(in) })
					row.Children(func() {
						if e.IsDir {
							uikit.RenderFolderIcon(p, iconPack, e.Name, false, false, 14.5)
						} else {
							uikit.RenderFileIcon(p, iconPack, e.Name, 14.5)
						}

						ui.Text(e.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)

						ui.Show(func() bool { return isSel() || hoveredSig.Get() }, func() {
							if !e.IsDir {
								a.renderMiniActionBtn(p, "se-ed-"+e.Path, uikit.IconEdit, i18n.T("t_ssh_sftp_edit_tip"), false, func() {
									a.OpenRemoteFileInEditor(ws.sftpHostID, e.Path)
								})
							}
							a.renderMiniActionBtn(p, "se-dl-"+e.Path, uikit.IconDownload, i18n.T("t_ssh_sftp_download_tip"), false, func() {
								a.pickAndDownloadSFTP(e)
							})
							a.renderMiniActionBtn(p, "se-rm-"+e.Path, uikit.IconTrash, i18n.T("t_ssh_action_delete"), true, func() {
								a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_sftp_title"),
									Message:      i18n.Tf("t_ssh_confirm_delete_sftp_msg", i18n.Args{"path": e.Path}),
									ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
									Danger:       true,
									OnConfirm:    func() { a.deleteSFTPEntryAsync(e) },
								})
							})
						}, func() {
							if !e.IsDir {
								ui.Text(cr.SizeTxt).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
							}
						})
					})
					row.OnClick(uikit.Action(func() {
						ws.sftpSelectedPath = e.Path
						a.bumpSFTP()
						if e.IsDir {
							a.loadSFTPDirAsync(ws.sftpHostID, e.Path)
						}
					}))
					row.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
							uikit.Action(func() {
								if e.IsDir {
									a.loadSFTPDirAsync(ws.sftpHostID, e.Path)
								} else {
									a.OpenRemoteFileInEditor(ws.sftpHostID, e.Path)
								}
								a.bumpSFTP()
							})()
						}
					})
					row.ContextMenu(func(m *ui.Menu) {
						if e.IsDir {
							m.Item(i18n.T("t_ssh_sftp_menu_open_dir")).OnClick(uikit.Action(func() {
								a.loadSFTPDirAsync(ws.sftpHostID, e.Path)
							}))
							m.Item(i18n.T("t_ssh_sftp_menu_cd_here")).OnClick(uikit.Action(func() {
								a.syncTerminalCDToSFTP(e.Path)
							}))
						} else {
							m.Item(i18n.T("t_ssh_sftp_edit_tip")).OnClick(uikit.Action(func() {
								a.OpenRemoteFileInEditor(ws.sftpHostID, e.Path)
							}))
							m.Item(i18n.T("t_ssh_sftp_menu_ext_edit")).OnClick(uikit.Action(func() {
								a.openRemoteFileExternalEditor(ws.sftpHostID, e.Path, a.sshCfg.SFTPExternalEditor)
							}))
							m.Item(i18n.T("t_ssh_sftp_menu_tail")).OnClick(uikit.Action(func() {
								a.openSFTPTailModal(ws.sftpHostID, e.Path)
								a.bumpModal()
							}))
							m.Item(i18n.T("t_ssh_sftp_menu_diff_local")).OnClick(uikit.Action(func() {
								a.openSFTPFileDiffWithLocal(e)
								a.bumpModal()
							}))
							m.Item(i18n.T("t_ssh_sftp_menu_cd_parent")).OnClick(uikit.Action(func() {
								a.syncTerminalCDToSFTP(path.Dir(e.Path))
							}))
						}
						m.Item(i18n.T("t_ssh_sftp_download_tip")).OnClick(uikit.Action(func() {
							a.pickAndDownloadSFTP(e)
						}))
						m.Separator()
						m.Item(i18n.T("t_ssh_sftp_menu_rename")).OnClick(uikit.Action(func() {
							a.openSFTPRenameModal(e)
							a.bumpModal()
						}))
						m.Item(i18n.T("t_ssh_sftp_menu_chmod")).OnClick(uikit.Action(func() {
							a.openSFTPChmodModal(e)
							a.bumpModal()
						}))
						m.Item(i18n.T("t_ssh_sftp_menu_copy_path")).OnClick(uikit.Action(func() {
							a.copyTextToClipboard(i18n.T("t_ssh_sftp_remote_path_label"), e.Path)
						}))
						m.Separator()
						m.Item(i18n.T("t_ssh_action_delete")).OnClick(uikit.Action(func() {
							a.confirm(apphost.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_sftp_title"),
								Message:      i18n.Tf("t_ssh_confirm_delete_sftp_msg", i18n.Args{"path": e.Path}),
								ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
								Danger:       true,
								OnConfirm:    func() { a.deleteSFTPEntryAsync(e) },
							})
						}))
					})
				}).RowHeight(30).Key("ssh-sftp-list").
					Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(4, 6, 8, 6), s.Gap(2))
			})
		})

		// 底部实时 SFTP 传输队列面板（ScrollView 常驻外层防滚回顶部）
		ui.Show(func() bool {
			a.sftpRev.Track()
			return len(ws.sftpTransfers) > 0
		}, func() {
			ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

			ui.Column().Style(s.NoShrink(true), s.MaxHeight(150), s.Padding(6, 8), s.Gap(4), s.Background(p.Card)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(func() string {
						a.sftpRev.Track()
						return i18n.Tf("t_ssh_sftp_transfers_title", i18n.Args{"count": len(ws.sftpTransfers)})
					}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					a.renderSSHTinyBtn(p, "sftp-clr-xf", nil, i18n.T("t_ssh_sftp_clear_finished"), false, func() {
						if ws.xferQueue != nil {
							ws.xferQueue.ClearFinished()
						}
						a.bumpSFTP()
					})
				})
				ui.ScrollView().Style(s.MaxHeight(110)).Children(func() {
					ui.DynamicOn(func() uint64 {
						a.sftpRev.Track()
						h := newSSHHash64()
						h.writeInt(len(ws.sftpTransfers))
						for _, it := range ws.sftpTransfers {
							h.writeString(it.ID)
							h.writeString(string(it.Direction))
							h.writeString(it.RemotePath)
							h.writeString(string(it.State))
							h.writeInt64(it.DoneBytes)
							h.writeInt64(it.TotalBytes)
							h.writeInt64(it.SpeedBPS)
							h.writeString(it.Error)
						}
						return h.sum()
					}, func(_ uint64) {
						ui.Column().Style(s.Gap(4)).Children(func() {
							for _, item := range ws.sftpTransfers {
								it := item
								ui.Column().Key("xf-"+it.ID).Style(s.Padding(5, 7), s.Gap(3), s.Radius(6), s.Background(p.SurfaceSub)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
										dirTag := i18n.T("t_ssh_sftp_dir_download")
										if it.Direction == sftpDirectionUpload {
											dirTag = i18n.T("t_ssh_sftp_dir_upload")
										}
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, dirTag)

										ui.Text(path.Base(it.RemotePath)).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
										if it.State == sftpStateRunning && ws.xferQueue != nil {
											a.renderMiniActionBtn(p, "xf-can-"+it.ID, uikit.IconClose, i18n.T("t_ssh_sftp_cancel_transfer_tip"), true, func() {
												ws.xferQueue.Cancel(it.ID)
												a.bumpSFTP()
											})
										} else {
											ui.Text(transferStateLabel(it.State)).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
										}
									})
									pct := it.Progress()
									ui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(99), s.Background(p.Border), s.Overflow(s.Clip)).Children(func() {
										ui.Box().Style(s.Width(s.Percent(float32(pct*100))), s.Height(s.Fill), s.Radius(99), s.Background(p.Accent))
									})
									if it.Error != "" {
										ui.Text(it.Error).Style(s.FontSize(p.FS(9.5)), s.TextColor(p.Danger), s.SingleLine(true))
									} else if it.SpeedBPS > 0 {
										ui.Textf("%s / %s · %s/s", uikit.FormatBytes(it.DoneBytes), uikit.FormatBytes(it.TotalBytes), uikit.FormatBytes(it.SpeedBPS)).
											Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
									}
								})
							}
						})
					})
				})
			})
		})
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

func (a *Module) renderSSHTunnelsPanel(p uikit.Palette) {
	ws := a.sshWS
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Padding(8, 8), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(i18n.T("t_ssh_tunnels_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			a.renderSSHTinyBtn(p, "tun-revproxy", uikit.IconSwitch, i18n.T("t_ssh_revproxy_btn"), false, func() {
				hid := ws.selectedHostID
				if ft := a.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.HostID != "" {
					hid = ft.HostID
				}
				a.openRevProxyModal(hid)
				a.bumpModal()
			})
			a.renderSSHTinyBtn(p, "tun-new", uikit.IconPlus, i18n.T("t_ssh_tunnels_new_btn"), true, func() {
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
				a.bumpModal()
			})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() uint64 {
				a.portRev.Track()
				a.treeRev.Track()
				h := newSSHHash64()
				h.writeBool(a.privacyMask())
				h.writeInt(len(ws.tunnelRules))
				for _, r := range ws.tunnelRules {
					st, running := a.tunnelStatusSnapshot(r.ID)
					h.writeString(r.ID)
					h.writeString(r.Name)
					h.writeString(r.HostID)
					h.writeString(string(r.Mode))
					h.writeString(r.BindHost)
					h.writeInt(r.ListenPort)
					h.writeString(r.TargetHost)
					h.writeInt(r.TargetPort)
					h.writeBool(running)
					if running {
						h.writeInt64(st.ActiveConns)
						h.writeInt64(st.BytesIn)
						h.writeInt64(st.BytesOut)
					}
					if host, ok := a.findSSHHost(r.HostID); ok {
						h.writeString(host.Name)
					}
				}
				return h.sum()
			}, func(_ uint64) {
				if len(ws.tunnelRules) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24, 14), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconTunnel).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_ssh_tunnels_empty_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
						ui.Text(i18n.T("t_ssh_tunnels_empty_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
					})
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(8), s.Gap(7)).Children(func() {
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

						ui.Column().Key("tun-"+r.ID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(borderCol)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								dot := p.TextMuted
								if running {
									dot = p.Success
								}
								ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(dot), s.NoShrink(true))
								ui.Text(firstNonEmpty(r.Name, string(r.Mode))).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, tunnelModeBadge(r.Mode))
							})
							ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
								ui.Text(i18n.Tf("t_ssh_tunnels_host_prefix", i18n.Args{"host": hostLabel})).
									Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true))
								ui.Text("·").Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.NoShrink(true))
								ui.Text(a.maskTunnelMappingText(r)).
									Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
							})
							a.renderSSHTunnelTopologyDiagram(p, r, hostLabel, running)
							if running {
								ui.Text(i18n.Tf("t_ssh_tunnels_running_stats", i18n.Args{
									"conns": st.ActiveConns,
									"in":    uikit.FormatBytes(st.BytesIn),
									"out":   uikit.FormatBytes(st.BytesOut),
								})).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.Success), s.SingleLine(true))
							}
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								actLabel := i18n.T("t_ssh_tunnels_start_btn")
								actIcon := uikit.IconPlay
								if running {
									actLabel = i18n.T("t_ssh_tunnels_stop_btn")
									actIcon = uikit.IconStop
								}
								a.renderSSHTinyBtn(p, "tun-tog-"+r.ID, actIcon, actLabel, !running, func() {
									a.toggleTunnelAsync(r)
									a.bumpPort()
								})
								ui.Spacer()
								a.renderMiniActionBtn(p, "tun-del-"+r.ID, uikit.IconTrash, i18n.T("t_ssh_tunnels_delete_tip"), true, func() {
									a.deleteSSHTunnel(r.ID)
									a.bumpPort()
								})
							})
						})
					}
				})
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

func (a *Module) maskTunnelMappingText(r sshcore.TunnelRule) string {
	bind := a.maskHostOrDomain(firstNonEmpty(r.BindHost, "127.0.0.1"))
	if r.Mode == sshcore.TunnelDynamic {
		return fmt.Sprintf("socks5://%s:%d", bind, r.ListenPort)
	}
	target := a.maskHostOrDomain(firstNonEmpty(r.TargetHost, "127.0.0.1"))
	return fmt.Sprintf("%s:%d -> %s:%d", bind, r.ListenPort, target, r.TargetPort)
}

// --- 左侧页签 3：无 Agent 远端资源监控 & 远端 AI Agent 环境联动 ---

func (a *Module) renderSSHMonitorPanel(p uikit.Palette) {
	ws := a.sshWS
	resolveMonitorHost := func() (string, sshcore.HostProfile, bool) {
		hostID := ws.selectedHostID
		if ft := a.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.HostID != "" {
			hostID = ft.HostID
		}
		h, ok := a.findSSHHost(hostID)
		return hostID, h, ok
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.DynamicOn(func() [3]string {
			a.termRev.Track()
			a.treeRev.Track()
			_, host, hasHost := resolveMonitorHost()
			if !hasHost {
				return [3]string{}
			}
			return [3]string{host.ID, host.Name, firstNonEmpty(host.OSFamily, "linux")}
		}, func(k [3]string) {
			hasHost := k[0] != ""
			ui.Row().Style(s.Padding(8, 8), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if hasHost {
					uikit.RenderOSIcon(p, k[2], 14, p.Accent)
					ui.Text(k[1]).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					hostID := k[0]
					a.renderSSHTinyBtn(p, "mon-refresh", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false, func() {
						a.refreshRemoteStatsAsync(hostID, false)
						a.bumpTerm()
					})
				} else {
					ui.Text(i18n.T("t_ssh_monitor_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
				}
			})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() uint64 {
				a.termRev.Track()
				a.treeRev.Track()
				hostID, host, hasHost := resolveMonitorHost()
				h := newSSHHash64()
				h.writeBool(hasHost)
				if !hasHost {
					return h.sum()
				}
				h.writeString(hostID)
				h.writeString(host.Name)
				stats, hasStats := ws.statsByHost[hostID]
				h.writeBool(hasStats)
				if hasStats {
					h.writeString(stats.OSPretty)
					h.writeString(stats.Kernel)
					h.writeInt(int(stats.LatencyMs))
					h.writeInt64(stats.UptimeSec / 60)
					h.writeInt(stats.CPUCores)
					h.writeInt(int(stats.CPUPercent * 10))
					h.writeInt(int(stats.Load1 * 100))
					h.writeInt(int(stats.Load5 * 100))
					h.writeInt(int(stats.Load15 * 100))
					h.writeInt64(stats.MemUsedMB)
					h.writeInt64(stats.MemTotalMB)
					h.writeString(stats.DiskMount)
					h.writeInt(stats.DiskPercent)
					h.writeInt(int(stats.DiskUsedGB * 10))
					h.writeInt(int(stats.DiskTotalGB * 10))
					h.writeInt64(stats.NetRxBPS)
					h.writeInt64(stats.NetTxBPS)
					h.writeString(stats.GPUSummary)
				}
				h.writeBool(ws.remoteSynced[host.ID])
				rags := a.remoteAgentsForEnv("ssh:" + host.ID)
				h.writeInt(len(rags))
				for _, ag := range rags {
					h.writeString(ag.Key)
					h.writeString(ag.Spec.Name)
				}
				return h.sum()
			}, func(_ uint64) {
				hostID, host, hasHost := resolveMonitorHost()
				stats, hasStats := ws.statsByHost[hostID]
				ui.Column().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8)).Children(func() {
					if !hasHost {
						ui.Text(i18n.T("t_ssh_monitor_select_host_hint")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
						return
					}

					if !hasStats {
						ui.Column().Style(s.Padding(12), s.Gap(6), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Text(i18n.T("t_ssh_monitor_no_data_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
							ui.Text(i18n.T("t_ssh_monitor_no_data_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
						})
					} else {
						// 系统概况卡片
						ui.Column().Style(s.Padding(9, 10), s.Gap(4), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								ui.Text(firstNonEmpty(stats.OSPretty, "Linux")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
								if stats.LatencyMs > 0 {
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, fmt.Sprintf("%dms", stats.LatencyMs))
								}
							})
							if stats.Kernel != "" {
								ui.Text(stats.Kernel).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
							}
							if stats.UptimeSec > 0 {
								ui.Text(i18n.Tf("t_ssh_monitor_uptime", i18n.Args{"uptime": formatUptime(stats.UptimeSec)})).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
							}
						})

						// CPU 指标条
						a.renderMetricBarCard(p,
							i18n.Tf("t_ssh_monitor_cpu_title", i18n.Args{"cores": max(1, stats.CPUCores)}),
							fmt.Sprintf("%.1f%%", stats.CPUPercent),
							fmt.Sprintf("Load %.2f / %.2f / %.2f", stats.Load1, stats.Load5, stats.Load15),
							stats.CPUPercent/100, p.Accent)

						// 内存指标条
						memPct := 0.0
						if stats.MemTotalMB > 0 {
							memPct = float64(stats.MemUsedMB) / float64(stats.MemTotalMB)
						}
						a.renderMetricBarCard(p,
							i18n.T("t_ssh_monitor_mem_title"),
							fmt.Sprintf("%.0f%%", memPct*100),
							fmt.Sprintf("%.1f / %.1f GB", float64(stats.MemUsedMB)/1024, float64(stats.MemTotalMB)/1024),
							memPct, p.Cyan)

						// 磁盘指标条
						a.renderMetricBarCard(p,
							i18n.Tf("t_ssh_monitor_disk_title", i18n.Args{"mount": firstNonEmpty(stats.DiskMount, "/")}),
							fmt.Sprintf("%d%%", stats.DiskPercent),
							fmt.Sprintf("%.1f / %.1f GB", stats.DiskUsedGB, stats.DiskTotalGB),
							float64(stats.DiskPercent)/100, p.Warning)

						// 实时网络吞吐卡片
						ui.Column().Style(s.Padding(8, 10), s.Gap(4), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								ui.Text(i18n.T("t_ssh_monbar_net_title")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
								ui.Textf("↓ %s/s  ↑ %s/s", formatCompactBytes(stats.NetRxBPS), formatCompactBytes(stats.NetTxBPS)).
									Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Success), s.SingleLine(true)).Direction(ui.LeftToRight)
							})
						})

						// GPU 算力摘要
						if strings.TrimSpace(stats.GPUSummary) != "" {
							ui.Column().Style(s.Padding(9, 10), s.Gap(3), s.Radius(8), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
								ui.Text(i18n.T("t_ssh_monitor_gpu_title")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent))
								ui.Text(stats.GPUSummary).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
							})
						}
					}

					// 远端 AI Agent 环境联动卡片（AgentDeck 专属差异化能力）
					remoteEnvID := "ssh:" + host.ID
					synced := ws.remoteSynced[host.ID]

					ui.Column().Style(s.Padding(10), s.Gap(7), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Icon(uikit.IconLink).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(i18n.T("t_ssh_monitor_agents_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							if synced {
								uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_monitor_agents_synced_badge"))
							}
						})

						ui.Text(i18n.T("t_ssh_monitor_agents_desc")).
							Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary))

						// 展示已同步的该主机远端 Agent 快捷编辑列表
						for _, ag := range a.remoteAgentsForEnv(remoteEnvID) {
							agCopy := ag
							ui.Row().Key("rag-"+agCopy.Key).Style(s.Width(s.Fill), s.Padding(5, 7), s.Gap(6), s.Radius(6), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
								uikit.RenderAgentIcon(p, agCopy.Spec.ID, 18)
								ui.Text(agCopy.Spec.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
								a.renderSSHTinyBtn(p, "rag-ed-"+agCopy.Key, uikit.IconEdit, i18n.T("t_ssh_action_edit"), false, func() {
									a.openAgentConfig(agCopy.Key, 0)
								})
							})
						}

						ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
							a.renderSSHTinyBtn(p, "sync-rem-ag", uikit.IconRefresh, i18n.T("t_ssh_monitor_sync_agents_btn"), true, func() {
								a.SyncRemoteHostAgentsAsync(host.ID)
							})
							if synced {
								a.renderSSHTinyBtn(p, "goto-rem-ag", uikit.IconAgents, i18n.T("t_ssh_monitor_view_in_agents_btn"), false, func() {
									a.navigateWithPayload(apphost.ModuleAgents, remoteEnvID)
								})
							}
						})
					})
				})
			})
		})
	})
}

func (a *Module) renderMetricBarCard(p uikit.Palette, title, valStr, sub string, ratio float64, barCol s.Color) {
	pct := float32(uikit.Clamp01(ratio) * 100)

	ui.Column().Style(s.Padding(8, 10), s.Gap(4), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

			ui.Text(title).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))

			ui.Text(valStr).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true))
		})

		ui.Box().Style(s.Width(s.Fill), s.Height(5), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
			ui.Box().Style(s.Width(s.Percent(pct)), s.Height(s.Fill), s.Radius(99), s.Background(barCol))
		})
		if sub != "" {

			ui.Text(sub).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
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

func (a *Module) sshPaneLayoutKey() string {
	ws := a.sshWS
	activeWS := a.activeWorkspaceTab()
	if activeWS == nil || activeWS.Root == nil {
		return "empty"
	}
	if activeWS.ZoomedTabID != "" {
		if zt, ok := ws.tabs[activeWS.ZoomedTabID]; ok && zt != nil {
			return "zoom:" + activeWS.ID + ":" + activeWS.ZoomedTabID
		}
	}
	var sb strings.Builder
	sb.WriteString("tree:")
	sb.WriteString(activeWS.ID)
	sb.WriteByte(':')
	appendSSHPaneLayoutSig(&sb, activeWS.Root)
	return sb.String()
}

func appendSSHPaneLayoutSig(sb *strings.Builder, n *sshPaneNode) {
	if n == nil {
		sb.WriteString("nil")
		return
	}
	if !n.IsSplit {
		sb.WriteString("L(")
		sb.WriteString(n.TabID)
		sb.WriteByte(')')
		return
	}
	sb.WriteString("S(")
	sb.WriteString(n.ID)
	sb.WriteByte(',')
	sb.WriteString(string(n.Direction))
	sb.WriteByte(',')
	appendSSHPaneLayoutSig(sb, n.First)
	sb.WriteByte(',')
	appendSSHPaneLayoutSig(sb, n.Second)
	sb.WriteByte(')')
}

func (a *Module) renderSSHRightWorkspace(p uikit.Palette) {
	ws := a.sshWS

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
		// 顶部工作区标签栏 + 类 MobaXterm 快捷工具按钮（工具栏与按钮稳定挂载）
		ui.Row().Unselectable().Style(s.Height(38), s.NoShrink(true), s.Padding(0, 8), s.Gap(5), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Show(func() bool {
				a.treeRev.Track()
				return ws.leftCollapsed
			}, func() {
				a.renderCompactIconBtn(p, "ssh-expand-left", uikit.IconSidebar, i18n.T("t_ssh_action_expand_panel_tip"), false, func() {
					ws.leftCollapsed = false
					a.bumpTree()
				})
			})

			// 顶层工作区标签列表（按语义快照指纹更新，避免无关刷新重建）
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
				ui.DynamicOn(func() uint64 {
					a.termRev.Track()
					h := newSSHHash64()
					activeWS := a.activeWorkspaceTab()
					if activeWS != nil {
						h.writeString(activeWS.ID)
					}
					h.writeBool(a.privacyMask())
					h.writeInt(len(ws.workspaces))
					for _, w := range ws.workspaces {
						h.writeString(w.ID)
						h.writeString(w.Title)
						h.writeString(w.Color)
						h.writeBool(w.Locked)
						ids := map[string]bool{}
						collectLeafTabIDs(w.Root, ids)
						h.writeInt(len(ids))
						anyOnline := false
						for tid := range ids {
							if t, ok := ws.tabs[tid]; ok && t.Connected {
								anyOnline = true
								break
							}
						}
						h.writeBool(anyOnline)
					}
					return h.sum()
				}, func(_ uint64) {
					activeWS := a.activeWorkspaceTab()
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

						dragOverSig := ui.NewSignal(false)
						tabAttrs := []s.Attr{
							s.Height(27), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Gap(6),
							s.Cursor(s.CursorPointer), s.NoShrink(true),
							s.BorderWidth(1),
						}
						if isActive {
							tabAttrs = append(tabAttrs,
								s.Background(p.AccentSoft),
								s.BorderColor(func() s.Color {
									if dragOverSig.Get() {
										return p.Accent
									}
									return p.AccentBorder
								}),
							)
						} else {
							tabAttrs = append(tabAttrs,
								s.Background(s.Transparent),
								s.BorderColor(func() s.Color {
									if dragOverSig.Get() {
										return p.Accent
									}
									return s.Transparent
								}),
								s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.Border)),
							)
						}
						title := a.maskFreeText(wCopy.Title)
						tabBtn := ui.ButtonBase().Key("ssh-wstab-"+wCopy.ID).Style(tabAttrs...).Label(title)
						tabBtn.Drag(sshWorkspaceTabDrag{WorkspaceID: wCopy.ID})
						tabBtn.OnDragOver(func(src sshWorkspaceTabDrag, over bool) {
							dragOverSig.Set(over && src.WorkspaceID != "" && src.WorkspaceID != wCopy.ID)
						})
						tabBtn.OnDrop(func(src sshWorkspaceTabDrag, _ ui.Point) {
							dragOverSig.Set(false)
							if src.WorkspaceID != "" && src.WorkspaceID != wCopy.ID {
								uikit.Action(func() {
									a.reorderWorkspaceTab(src.WorkspaceID, wCopy.ID)
									a.bumpTerm()
								})()
							}
						})
						tabBtn.Children(func() {
							if wCopy.Color != "" {
								ui.Box().Style(uikit.SizeAttr(3.5, 13), s.Radius(99), s.Background(folderAccentColor(p, wCopy.Color)), s.NoShrink(true))
							}
							dot := p.TextMuted
							if anyOnline {
								dot = p.Success
							}

							ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(dot), s.NoShrink(true))
							fg := p.TextSecondary
							if isActive {
								fg = p.Accent
							}

							ui.Text(uikit.TruncateText(title, 24)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
							if wCopy.Locked {
								ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(10, 10), s.TextColor(p.Warning), s.NoShrink(true))
							}
							if len(ids) > 1 {
								ui.Box().Style(s.Padding(0, 4), s.Radius(99), s.Background(p.Card), s.NoShrink(true)).Children(func() {
									ui.Text(i18n.Tn("t_ssh_pane_count_badge", len(ids), nil)).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
								})
							}
							if !wCopy.Locked {
								cls := ui.ButtonBase().Key("ssh-wstab-cls-"+wCopy.ID).Style(
									uikit.SizeAttr(16, 16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
									s.Hover(s.Background(p.DangerSoft)),
								).Label(i18n.T("t_ssh_action_close_tab_tip"))
								cls.Children(func() {
									ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
								})
								cls.OnClick(uikit.Action(func() {
									a.CloseWorkspaceTab(wCopy.ID)
									a.bumpTermAndChrome()
								}))
							}
						})
						tabBtn.ContextMenu(func(m *ui.Menu) {
							m.Item(i18n.T("t_ssh_tab_menu_rename_color")).OnClick(uikit.Action(func() {
								a.openTabRenameModal(wCopy)
								a.bumpModal()
							}))
							lockLbl := i18n.T("t_ssh_tab_menu_lock")
							if wCopy.Locked {
								lockLbl = i18n.T("t_ssh_tab_menu_unlock")
							}
							m.Item(lockLbl).OnClick(uikit.Action(func() {
								a.toggleWorkspaceTabLock(wCopy.ID)
								a.bumpTerm()
							}))
							if !wCopy.Locked {
								m.Separator()
								m.Item(i18n.T("t_ssh_action_close_tab_tip")).OnClick(uikit.Action(func() {
									a.CloseWorkspaceTab(wCopy.ID)
									a.bumpTermAndChrome()
								}))
							}
						})
						tabBtn.OnClick(uikit.Action(func() {
							a.touchSSHVaultActivity()
							ws.activeWSID = wCopy.ID
							if fid := firstLeafTabID(wCopy.Root); fid != "" {
								a.focusSSHTab(fid)
							}
							a.syncTerminalVisibility()
							a.bumpTerm()
						}))
					}
				})
			})

			// 右侧快捷控制工具组（全部常驻挂载并带清晰文字标签）
			a.renderSSHTinyBtn(p, "ssh-tb-sph", uikit.IconSplitH, i18n.T("t_ssh_toolbar_split_h_btn"), false, func() {
				a.DuplicateFocusedTab(splitHorizontal)
				a.bumpTermAndChrome()
			})
			a.renderSSHTinyBtn(p, "ssh-tb-grid", uikit.IconGrid, i18n.T("t_ssh_toolbar_grid2x2_btn"), false, func() {
				a.applyQuickGrid2x2Layout()
				a.bumpTerm()
			})
			a.renderSSHTinyBtnReactive(p, "ssh-tb-mrec",
				func() *ui.SVG { return uikit.IconPlay },
				func() string {
					a.termRev.Track()
					if ws.macroRecorder != nil && ws.macroRecorder.IsRecording() {
						return i18n.T("t_ssh_toolbar_macro_stop_btn")
					}
					return i18n.T("t_ssh_toolbar_macro_rec_btn")
				},
				func() bool {
					a.termRev.Track()
					return ws.macroRecorder != nil && ws.macroRecorder.IsRecording()
				},
				func() {
					a.toggleMacroRecording()
					a.bumpTerm()
				})
			a.renderSSHTinyBtnReactive(p, "ssh-tb-ai",
				func() *ui.SVG { return uikit.IconSparkle },
				func() string { return i18n.T("t_ssh_toolbar_ai_btn") },
				func() bool { a.modalRev.Track(); return ws.aiCopilotModal.Open },
				func() {
					a.openSSHAIDiagnoseModal(a.focusedTerminalTab(), "")
					a.bumpModal()
				})
			a.renderSSHTinyBtnReactive(p, "ssh-tb-find",
				func() *ui.SVG { return uikit.IconSearch },
				func() string { return i18n.T("t_ssh_toolbar_search_btn") },
				func() bool { a.termRev.Track(); return ws.searchOpen },
				func() {
					a.touchSSHVaultActivity()
					ws.searchOpen = !ws.searchOpen
					a.bumpTerm()
				})
			ui.Show(func() bool {
				a.termRev.Track()
				return a.focusedTerminalTab() != nil
			}, func() {
				a.renderSSHTinyBtn(p, "ssh-tb-copy-all", uikit.IconCopy, i18n.T("t_terminal_copy_all_short"), false, func() {
					if ft := a.focusedTerminalTab(); ft != nil {
						a.copySSHTabAllText(ft)
					}
				})
			})
			a.renderSSHTinyBtnReactive(p, "ssh-tb-bcast",
				func() *ui.SVG { return uikit.IconBroadcast },
				func() string { return "MultiExec" },
				func() bool { a.termRev.Track(); return ws.broadcastEnabled },
				func() {
					a.touchSSHVaultActivity()
					ws.broadcastEnabled = !ws.broadcastEnabled
					a.bumpTerm()
				})
			a.renderSSHTinyBtnReactive(p, "ssh-tb-pal",
				func() *ui.SVG { return uikit.IconBolt },
				func() string { return i18n.T("t_ssh_toolbar_palette_btn") },
				func() bool { a.modalRev.Track(); return ws.paletteModal.Open },
				func() {
					a.openSSHCommandPalette()
					a.bumpModal()
				})
			a.renderSSHTinyBtnReactive(p, "ssh-tb-settings",
				func() *ui.SVG { return uikit.IconSettings },
				func() string { return i18n.T("t_ssh_toolbar_settings_btn") },
				func() bool { a.modalRev.Track(); return ws.settingsModalOpen },
				func() {
					a.touchSSHVaultActivity()
					ws.settingsModalOpen = !ws.settingsModalOpen
					a.bumpModal()
				})
			ui.Show(func() bool {
				a.termRev.Track()
				ft := a.focusedTerminalTab()
				return ft != nil && ft.serialStream != nil
			}, func() {
				a.renderSSHTinyBtn(p, "ssh-tb-break", uikit.IconBolt, i18n.T("t_ssh_serial_break_btn"), false, func() {
					if ft := a.focusedTerminalTab(); ft != nil {
						a.sendSerialBreakAsync(ft)
					}
				})
			})
			ui.Show(func() bool {
				a.termRev.Track()
				return a.focusedTerminalTab() != nil
			}, func() {
				a.renderSSHTinyBtn(p, "ssh-tb-reconn", uikit.IconRefresh, i18n.T("t_ssh_toolbar_reconnect_btn"), false, func() {
					if ft := a.focusedTerminalTab(); ft != nil {
						a.ReconnectTab(ft)
						a.bumpTerm()
					}
				})
			})
		})

		// 可选：终端搜索条（输入框常驻不随刷新卸载）
		ui.Show(func() bool {
			a.termRev.Track()
			return ws.searchOpen
		}, func() {
			a.renderSSHTerminalSearchBar(p)
		})

		// 可选：MultiExec 多终端同步广播控制条（输入框常驻不随刷新卸载）
		ui.Show(func() bool {
			a.termRev.Track()
			return ws.broadcastEnabled
		}, func() {
			a.renderSSHMultiExecBar(p)
		})

		// 主画布区：空态启动台 或 递归分屏终端画布（仅在布局树结构变更时重建，严禁随普通刷新重挂载终端）
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(func() string {
				a.termRev.Track()
				return a.sshPaneLayoutKey()
			}, func(_ string) {
				activeWS := a.activeWorkspaceTab()
				if activeWS == nil || activeWS.Root == nil {
					a.renderSSHEmptyWorkspace(p)
				} else if activeWS.ZoomedTabID != "" {
					if zt, ok := ws.tabs[activeWS.ZoomedTabID]; ok && zt != nil {
						a.renderSSHLeafPane(p, zt, false)
					} else {
						activeWS.ZoomedTabID = ""
						ids := map[string]bool{}
						collectLeafTabIDs(activeWS.Root, ids)
						a.renderSSHPaneNode(p, activeWS.Root, len(ids) > 1)
					}
				} else {
					ids := map[string]bool{}
					collectLeafTabIDs(activeWS.Root, ids)
					a.renderSSHPaneNode(p, activeWS.Root, len(ids) > 1)
				}
			})
			a.renderSSHCanvasDropOverlay(p)
		})

		// 可选：点击底部监控栏展开的深度运维下钻面板（Top 进程 / 端口转隧道 / Docker / 多盘多卡）
		ui.Show(func() bool {
			a.termRev.Track()
			return ws.inspectDrawer.Open
		}, func() {
			a.renderSSHInspectFloatingPanel(p)
		})

		// 底部紧凑遥测条（按遥测语义快照键更新，避免无关 BumpUI 重建）
		ui.DynamicOn(func() uint64 {
			a.termRev.Track()
			a.modalRev.Track()
			return a.sshBottomTelemetryKey()
		}, func(_ uint64) {
			a.renderSSHBottomTelemetry(p, a.focusedTerminalTab())
		})
	})
}

func (a *Module) sshBottomTelemetryKey() uint64 {
	ws := a.sshWS
	cfg := &a.sshCfg
	tab := a.focusedTerminalTab()
	h := newSSHHash64()
	h.writeBool(ws.settingsModalOpen)
	h.writeBool(cfg.BottomMonitorEnabled)
	h.writeInt(cfg.MonitorIntervalSec)
	h.writeBool(ws.inspectDrawer.Open)
	h.writeInt(ws.inspectDrawer.SubTab)
	if tab == nil {
		h.writeBool(false)
		return h.sum()
	}
	h.writeBool(true)
	h.writeString(tab.ID)
	h.writeString(tab.Kind)
	h.writeString(tab.HostID)
	h.writeString(tab.Title)
	h.writeString(tab.StatusText)
	h.writeString(tab.CWD)
	h.writeBool(tab.Connected)
	h.writeBool(tab.Connecting)
	if tab.Kind == "ssh" {
		st, hasStats := ws.statsByHost[tab.HostID]
		h.writeBool(hasStats)
		if hasStats {
			h.writeInt(int(st.LatencyMs))
			h.writeInt(int(st.CPUPercent))
			h.writeInt64(st.MemUsedMB)
			h.writeInt64(st.MemTotalMB)
			h.writeInt64(st.NetRxBPS)
			h.writeInt64(st.NetTxBPS)
			h.writeInt(st.DiskPercent)
			h.writeInt(st.GPUUtilPct)
			h.writeBool(strings.TrimSpace(st.GPUSummary) != "")
			h.writeInt64(st.UptimeSec / 60)
		}
		if hist := ws.statsHistory[tab.HostID]; hist != nil {
			h.writeInt(len(hist.CPU))
			if n := len(hist.CPU); n > 0 {
				h.writeInt(int(hist.CPU[n-1]))
			}
		}
	}
	return h.sum()
}

func (a *Module) openSSHTerminalSearchFromWidget(tab *sshTerminalTab, w *terminalWidgetState) {
	ws := a.sshWS
	seeded := false
	if tab != nil && tab.session != nil && w != nil && w.hasSel {
		if sel, ok := w.selectedText(tab.session); ok {
			sel = strings.TrimSpace(sel)
			if sel != "" && len(sel) <= 120 && !strings.ContainsAny(sel, "\r\n") {
				ws.searchQuery = sel
				seeded = true
			}
		}
	}
	wasOpen := ws.searchOpen
	ws.searchOpen = true
	if wasOpen && ws.searchInput != nil && ws.searchInput.Valid() {
		if seeded {
			uikit.ReplaceAndSelectAllInput(ws.searchInput, ws.searchQuery)
			a.runTerminalSearchDebounced(0)
		} else {
			uikit.FocusAndSelectAllInput(ws.searchInput)
		}
	} else if seeded {
		a.runTerminalSearchDebounced(0)
	}
	a.bumpTerm()
}

func (a *Module) closeSSHTerminalSearch() {
	ws := a.sshWS
	if !ws.searchOpen {
		return
	}
	ws.searchOpen = false
	if focused := a.focusedTerminalTab(); focused != nil && focused.widget != nil && focused.widget.handle.Valid() {
		focused.widget.handle.Focus()
	}
	a.bumpTerm()
}

func (a *Module) renderSSHTerminalSearchBar(p uikit.Palette) {
	ws := a.sshWS
	searchSig := uikit.BindString(&ws.searchQuery, func(_ string) {
		a.runTerminalSearchDebounced(65 * time.Millisecond)
	})
	ui.Watch(func() string {
		a.termRev.Track()
		return ws.searchQuery
	}, func(next, _ string) {
		if searchSig.Peek() != next {
			searchSig.Set(next)
		}
	})

	ui.Row().Key("ssh-search-bar").Style(s.Height(34), s.NoShrink(true), s.Padding(0, 10), s.Gap(7), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))

		var sshSearchInp *ui.TextInputElement
		sshSearchInp = ui.TextInputBase(searchSig).
			Placeholder(i18n.T("t_ssh_search_placeholder")).
			OnSubmit(uikit.Action(func() {
				a.stepTerminalSearch(1)
				a.bumpTerm()
			})).
			OnTextKey(func(k ui.TextKey) bool {
				if (k.Mods == ui.Ctrl || k.Mods == ui.Cmd || k.Mods == (ui.Ctrl|ui.Shift) || k.Mods == (ui.Cmd|ui.Shift)) && k.Key == ui.KeyF {
					uikit.FocusAndSelectAllInput(sshSearchInp)
					return true
				}
				switch k.Key {
				case ui.KeyEscape:
					if k.Mods == 0 {
						uikit.Action(func() {
							a.closeSSHTerminalSearch()
						})()
						return true
					}
				case ui.KeyEnter:
					if k.Mods&ui.Shift != 0 {
						uikit.Action(func() {
							a.stepTerminalSearch(-1)
							a.bumpTerm()
						})()
						return true
					}
				case ui.KeyF3:
					delta := 1
					if k.Mods&ui.Shift != 0 {
						delta = -1
					}
					uikit.Action(func() {
						a.stepTerminalSearch(delta)
						a.bumpTerm()
					})()
					return true
				}
				return false
			})
		sshSearchInp.Key("ssh-search-inp").Style(s.Grow(1), s.MaxWidth(320), s.FontSize(p.FS(12)), s.TextColor(p.Text)).Label(i18n.T("t_ssh_search_label"))
		uikit.AutoFocusAndSelectAll(sshSearchInp)
		ws.searchInput = sshSearchInp

		ui.Show(func() bool {
			a.termRev.Track()
			focused := a.focusedTerminalTab()
			return focused != nil && focused.widget != nil && ws.searchQuery != ""
		}, func() {
			ui.Text(func() string {
				a.termRev.Track()
				focused := a.focusedTerminalTab()
				if focused == nil || focused.widget == nil {
					return ""
				}
				cnt := len(focused.widget.searchMatches)
				if cnt > 0 {
					return fmt.Sprintf("%d / %d", focused.widget.searchCurrent+1, cnt)
				}
				return i18n.T("t_ssh_search_zero_matches")
			}).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
		renderSSHToggleChipReactive(p, "ssh-find-re",
			func() string { return ".*" },
			func() bool { a.termRev.Track(); return ws.searchOpts.Regex },
			func() {
				ws.searchOpts.Regex = !ws.searchOpts.Regex
				a.runTerminalSearchDebounced(0)
				a.bumpTerm()
			})
		renderSSHToggleChipReactive(p, "ssh-find-cs",
			func() string { return "Aa" },
			func() bool { a.termRev.Track(); return ws.searchOpts.CaseSensitive },
			func() {
				ws.searchOpts.CaseSensitive = !ws.searchOpts.CaseSensitive
				a.runTerminalSearchDebounced(0)
				a.bumpTerm()
			})
		renderSSHToggleChipReactive(p, "ssh-find-ww",
			func() string { return i18n.T("t_ssh_search_whole_word") },
			func() bool { a.termRev.Track(); return ws.searchOpts.WholeWord },
			func() {
				ws.searchOpts.WholeWord = !ws.searchOpts.WholeWord
				a.runTerminalSearchDebounced(0)
				a.bumpTerm()
			})

		ui.Show(func() bool {
			a.termRev.Track()
			return ws.searchErrText != ""
		}, func() {
			ui.Text(func() string {
				a.termRev.Track()
				return ws.searchErrText
			}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger), s.SingleLine(true))
		})
		a.renderSSHTinyBtn(p, "ssh-find-prev", nil, i18n.T("t_ssh_search_prev"), false, func() {
			a.stepTerminalSearch(-1)
			a.bumpTerm()
		})
		a.renderSSHTinyBtn(p, "ssh-find-next", nil, i18n.T("t_ssh_search_next"), false, func() {
			a.stepTerminalSearch(1)
			a.bumpTerm()
		})
		a.renderSSHTinyBtn(p, "ssh-find-exp", uikit.IconCopy, i18n.T("t_ssh_search_export_btn"), false, func() {
			a.exportSearchMatchedLines()
		})
		ui.Spacer()
		a.renderCompactIconBtn(p, "ssh-find-close", uikit.IconClose, i18n.T("t_ssh_search_close_tip"), false, func() {
			a.closeSSHTerminalSearch()
		})
	})
}

func (a *Module) renderSSHMultiExecBar(p uikit.Palette) {
	ws := a.sshWS
	draftSig := uikit.BindString(&ws.broadcastDraft)
	ui.Watch(func() string {
		a.termRev.Track()
		return ws.broadcastDraft
	}, func(next, _ string) {
		if draftSig.Peek() != next {
			draftSig.Set(next)
		}
	})
	sendDraft := uikit.Action(func() {
		if strings.TrimSpace(ws.broadcastDraft) != "" {
			a.sendCommandToTerminal(ws.broadcastDraft, true, true)
			ws.broadcastDraft = ""
			draftSig.Set("")
			a.bumpTerm()
		}
	})

	ui.Column().Key("ssh-multiexec-bar").Style(s.NoShrink(true), s.Padding(6, 10), s.Gap(5), s.Background(p.WarningSoft), s.BorderColor(p.Warning.Alpha(0.35)), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconBroadcast).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Warning), s.NoShrink(true))
			ui.Text(i18n.T("t_ssh_multiexec_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Warning), s.SingleLine(true))
			renderSSHToggleChipReactive(p, "me-all",
				func() string { return i18n.T("t_ssh_multiexec_all_terminals") },
				func() bool { a.termRev.Track(); return ws.broadcastAll },
				func() {
					ws.broadcastAll = !ws.broadcastAll
					a.bumpTerm()
				})

			ui.Show(func() bool {
				a.termRev.Track()
				return !ws.broadcastAll
			}, func() {
				ui.DynamicOn(func() uint64 {
					a.termRev.Track()
					h := newSSHHash64()
					h.writeInt(len(ws.tabs))
					for _, t := range ws.tabs {
						h.writeString(t.ID)
						h.writeString(t.Title)
						h.writeBool(ws.broadcastMembers[t.ID] && !t.BroadcastMuted)
					}
					return h.sum()
				}, func(_ uint64) {
					for _, t := range ws.tabs {
						tCopy := t
						on := ws.broadcastMembers[tCopy.ID] && !tCopy.BroadcastMuted
						uikit.RenderToggleChip(p, "me-m-"+tCopy.ID, tCopy.Title, on, func() {
							ws.broadcastMembers[tCopy.ID] = !on
							if !on {
								tCopy.BroadcastMuted = false
							}
							a.bumpTerm()
						})
					}
				})
			})
			ui.Spacer()
			a.renderSSHTinyBtn(p, "me-off", uikit.IconClose, i18n.T("t_ssh_multiexec_exit_btn"), false, func() {
				ws.broadcastEnabled = false
				a.bumpTerm()
			})
		})
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 8), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight).
				Children(func() {
					ui.TextInputBase(draftSig).
						Placeholder(i18n.T("t_ssh_multiexec_input_placeholder")).
						OnSubmit(sendDraft).
						Key("me-cmd-inp").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(
						p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight).
						Label(i18n.T("t_ssh_multiexec_input_label"))
				})
			a.renderSSHTinyBtn(p, "me-send", uikit.IconBolt, i18n.T("t_ssh_multiexec_send_btn"), true, sendDraft)
		})
	})
}

func (a *Module) renderSSHPaneNode(p uikit.Palette, node *sshPaneNode, multiPane bool) {
	if node == nil {
		return
	}
	if !node.IsSplit {
		tab := a.sshWS.tabs[node.TabID]
		if tab == nil {
			return
		}
		a.renderSSHLeafPane(p, tab, multiPane)
		return
	}
	if node.Ratio < 15 || node.Ratio > 85 {
		node.Ratio = 50
	}
	firstFn := func() { a.renderSSHPaneNode(p, node.First, true) }
	secondFn := func() { a.renderSSHPaneNode(p, node.Second, true) }
	ratioSig := uikit.BindFloat32(&node.Ratio)

	if node.Direction == splitHorizontal {
		ui.SplitPercent(ratioSig, firstFn, secondFn).
			Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 180}).
			Reset(50).Key("ssh-sp-"+node.ID).Style(s.Width(s.Fill), s.Height(s.Fill))
	} else {
		ui.SplitVerticalPercent(ratioSig, firstFn, secondFn).
			Limits(ui.SplitLimits{FirstMin: 120, SecondMin: 120}).
			Reset(50).Key("ssh-sp-"+node.ID).Style(s.Width(s.Fill), s.Height(s.Fill))
	}
}

func (a *Module) renderSSHLeafPane(p uikit.Palette, tab *sshTerminalTab, multiPane bool) {
	ws := a.sshWS
	paneAttrs := []s.Attr{s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)}
	if multiPane {
		paneAttrs = append(paneAttrs, s.BorderWidth(1), s.BorderColor(func() s.Color {
			a.termRev.Track()
			if ws.focusedTabID == tab.ID {
				return p.AccentBorder
			}
			return p.Divider
		}))
	}
	pane := ui.Column().Key("ssh-pane-"+tab.ID).Style(paneAttrs...)
	pane.Children(func() {
		envTierOf := func() string {
			if tab.Profile != nil {
				return tab.Profile.EnvTier
			}
			return ""
		}
		// 生产/预发环境顶部 2px 警戒线
		ui.Show(func() bool {
			a.termRev.Track()
			et := envTierOf()
			return et == "prod" || et == "staging"
		}, func() {
			ui.Box().Style(s.Height(2), s.Width(s.Fill), s.Background(func() s.Color {
				a.termRev.Track()
				if envTierOf() == "prod" {
					return p.Danger
				}
				return p.Warning
			}), s.NoShrink(true))
		})

		// 紧凑窗格头（稳定挂载，仅响应式更新聚焦状态、连接点、标题、目录与按钮态）
		ui.Row().Unselectable().Style(
			s.Height(26), s.NoShrink(true), s.Padding(0, 8), s.Gap(6),
			s.Background(func() s.Color {
				a.termRev.Track()
				if ws.focusedTabID == tab.ID {
					return p.Card
				}
				return p.SurfaceSub
			}),
			s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(func() s.Color {
				a.termRev.Track()
				if tab.Connecting {
					return p.Warning
				}
				if tab.Connected {
					return p.Success
				}
				return p.TextMuted
			}), s.NoShrink(true))
			ui.DynamicOn(func() string {
				a.termRev.Track()
				return envTierOf()
			}, func(et string) {
				if et != "" {
					a.renderSSHEnvTierBadge(p, et)
				}
			})

			ui.Text(func() string {
				a.termRev.Track()
				return a.maskFreeText(tab.Title)
			}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))

			ui.Show(func() bool {
				a.termRev.Track()
				return firstNonEmpty(tab.CWD, tab.StatusText) != ""
			}, func() {
				ui.Text(func() string {
					a.termRev.Track()
					if tab.CWD != "" {
						return tab.CWD
					}
					return a.sshTabStatus(tab)
				}).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
			}, func() {
				ui.Spacer()
			})

			ui.Show(func() bool {
				a.termRev.Track()
				return ws.broadcastEnabled
			}, func() {
				a.renderSSHTinyBtnReactive(p, "pmute-"+tab.ID,
					func() *ui.SVG { return uikit.IconBroadcast },
					func() string {
						a.termRev.Track()
						if tab.BroadcastMuted {
							return i18n.T("t_ssh_pane_broadcast_muted")
						}
						return i18n.T("t_ssh_pane_broadcast_on")
					},
					func() bool {
						a.termRev.Track()
						return !tab.BroadcastMuted
					},
					func() {
						tab.BroadcastMuted = !tab.BroadcastMuted
						a.bumpTerm()
					})
			})

			ui.Show(func() bool {
				a.termRev.Track()
				return tab.session != nil
			}, func() {
				logHovered := ui.NewSignal(false)
				isLogging := func() bool {
					a.termRev.Track()
					return tab.session != nil && tab.session.IsLogging()
				}
				logLblFn := func() string {
					if isLogging() {
						return i18n.T("t_ssh_log_recording_btn")
					}
					return i18n.T("t_ssh_log_record_btn")
				}
				logBtn := ui.ButtonBase().Key("plog-"+tab.ID).Style(
					s.Height(19), s.Padding(0, 5), s.Radius(4), s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						if isLogging() {
							return p.DangerSoft
						}
						if logHovered.Get() {
							return p.SurfaceSub
						}
						return s.Transparent
					}),
					s.BorderColor(func() s.Color {
						if isLogging() {
							return p.Danger.Alpha(0.5)
						}
						if logHovered.Get() {
							return p.Border
						}
						return s.Transparent
					}),
				).Label(logLblFn)
				logBtn.OnHover(func(in bool) { logHovered.Set(in) })
				logColorFn := func() s.Color {
					if isLogging() {
						return p.Danger
					}
					return p.TextMuted
				}
				logBtn.Children(func() {
					ui.Box().Style(uikit.SizeAttr(5, 5), s.Radius(99), s.Background(logColorFn), s.NoShrink(true))
					ui.Text(logLblFn).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(logColorFn), s.SingleLine(true))
				})
				logBtn.OnClick(uikit.Action(func() {
					a.toggleTabSessionLogging(tab)
					a.bumpTerm()
				}))

				expBtn := ui.ButtonBase().Key("pexp-"+tab.ID).Style(
					s.Height(19), s.Padding(0, 5), s.Radius(4), s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.BorderWidth(1), s.Background(s.Transparent), s.BorderColor(s.Transparent),
					s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.Border)),
				).Label(i18n.T("t_ssh_log_export_btn"))
				expBtn.Children(func() {
					ui.Text(i18n.T("t_ssh_log_export_btn")).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
				expBtn.OnClick(uikit.Action(func() {
					a.exportTabTranscript(tab)
				}))
				a.renderSSHTinyBtnReactive(p, "pts-"+tab.ID, nil,
					func() string { return i18n.T("t_ssh_pane_ts_btn") },
					func() bool { a.termRev.Track(); return tab.ShowTimestamps },
					func() {
						tab.ShowTimestamps = !tab.ShowTimestamps
						a.bumpTerm()
					})
				a.renderSSHTinyBtnReactive(p, "ppause-"+tab.ID, nil,
					func() string {
						a.termRev.Track()
						if tab.session != nil && tab.session.IsPaused() {
							return i18n.T("t_ssh_pane_resume_btn")
						}
						return i18n.T("t_ssh_pane_freeze_btn")
					},
					func() bool {
						a.termRev.Track()
						return tab.session != nil && tab.session.IsPaused()
					},
					func() {
						if tab.session != nil {
							tab.session.SetPaused(!tab.session.IsPaused())
							a.bumpTerm()
						}
					})
				a.renderSSHTinyBtnReactive(p, "pwatch-"+tab.ID,
					func() *ui.SVG { return uikit.IconBell },
					func() string { return i18n.T("t_ssh_pane_watch_btn") },
					func() bool { a.termRev.Track(); return tab.WatchCfg.Enabled },
					func() {
						a.openTabWatchModal(tab)
						a.bumpModal()
					})
				a.renderSSHTinyBtn(p, "preset-"+tab.ID, nil, i18n.T("t_ssh_pane_reset_btn"), false, func() {
					if tab.session != nil {
						tab.session.ResetTerminal()
					}
				})
			})

			ui.Show(func() bool {
				a.termRev.Track()
				aw := a.activeWorkspaceTab()
				return aw != nil && (multiPane || aw.ZoomedTabID == tab.ID)
			}, func() {
				a.renderSSHTinyBtnReactive(p, "pzoom-"+tab.ID,
					func() *ui.SVG { return uikit.IconMaximize },
					func() string {
						a.termRev.Track()
						if aw := a.activeWorkspaceTab(); aw != nil && aw.ZoomedTabID == tab.ID {
							return i18n.T("t_ssh_pane_unzoom_btn")
						}
						return i18n.T("t_ssh_pane_zoom_btn")
					},
					func() bool {
						a.termRev.Track()
						aw := a.activeWorkspaceTab()
						return aw != nil && aw.ZoomedTabID == tab.ID
					},
					func() {
						if aw := a.activeWorkspaceTab(); aw != nil {
							a.togglePaneZoom(aw, tab.ID)
							a.bumpTerm()
						}
					})
			})
			a.renderSSHTinyBtn(p, "psph-"+tab.ID, uikit.IconSplitH, i18n.T("t_ssh_pane_split_btn"), false, func() {
				a.focusSSHTab(tab.ID)
				a.DuplicateFocusedTab(splitHorizontal)
				a.bumpTermAndChrome()
			})
			ui.Show(func() bool {
				a.termRev.Track()
				return !tab.Connected && !tab.Connecting
			}, func() {
				a.renderSSHTinyBtn(p, "prec-"+tab.ID, uikit.IconRefresh, i18n.T("t_ssh_toolbar_reconnect_btn"), false, func() {
					a.ReconnectTab(tab)
					a.bumpTerm()
				})
			})
			a.renderMiniActionBtn(p, "pcls-"+tab.ID, uikit.IconClose, i18n.T("t_ssh_pane_close_tip"), true, func() {
				a.CloseTerminalPane(tab.ID)
				a.bumpTermAndChrome()
			})
		})

		// 主机公钥指纹变更内联警示条（异常态左侧 3px 危险能量条 + 1 步直达核验弹窗并重连）
		ui.Show(func() bool {
			a.termRev.Track()
			return !tab.Connected && !tab.Connecting && tab.HostKeyChanged != nil
		}, func() {
			ui.Row().Selectable().Key("phk-bar-"+tab.ID).Style(
				s.MinHeight(32), s.NoShrink(true), s.Padding(4, 10), s.Gap(8),
				s.Background(p.DangerSoft), s.Align(s.Center),
				s.BorderColor(p.Danger), s.BorderWidth(0, 0, 0, 3),
			).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
				ui.Text(func() string {
					a.termRev.Track()
					hk := tab.HostKeyChanged
					if hk == nil {
						return ""
					}
					hostDisp := a.formatHostKeyDisplay(hk.HostName, hk.HostAddr)
					if hk.IsJumpHost {
						return i18n.Tf("t_ssh_pane_hostkey_jump_banner", i18n.Args{"host": hostDisp})
					}
					return i18n.Tf("t_ssh_pane_hostkey_banner", i18n.Args{"host": hostDisp})
				}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Danger), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				a.renderSSHTinyBtn(p, "phk-cp-"+tab.ID, uikit.IconCopy, i18n.T("t_ssh_hostkey_copy_new_btn"), false, func() {
					if tab.HostKeyChanged != nil {
						a.copyTextToClipboard(a.maskSSHEndpoint(tab.HostKeyChanged.HostAddr), tab.HostKeyChanged.NewFingerprint)
					}
				})
				uikit.RenderDangerAction(p, "phk-ver-"+tab.ID, uikit.IconShield, i18n.T("t_ssh_pane_verify_fp_btn"), func() {
					a.ReconnectTab(tab)
					a.bumpTerm()
				})
			})
		})

		// 可选：Zmodem 传输实时状态条或宏运行进度条
		ui.Show(func() bool {
			a.termRev.Track()
			return tab.Zmodem.Active
		}, func() {
			ui.Row().Style(s.Height(26), s.NoShrink(true), s.Padding(0, 10), s.Gap(8), s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Text(func() string {
					a.termRev.Track()
					return fmt.Sprintf("Zmodem %s: %s (%s / %s)", tab.Zmodem.Direction, tab.Zmodem.FileName, uikit.FormatBytes(tab.Zmodem.Done), uikit.FormatBytes(tab.Zmodem.Total))
				}).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
				a.renderSSHTinyBtn(p, "pzm-can-"+tab.ID, uikit.IconStop, i18n.T("t_ssh_action_cancel"), false, func() {
					a.cancelTabZmodem(tab)
					a.bumpTerm()
				})
			})
		})
		ui.Show(func() bool {
			a.termRev.Track()
			return !tab.Zmodem.Active && tab.MacroRunning
		}, func() {
			ui.Row().Style(s.Height(26), s.NoShrink(true), s.Padding(0, 10), s.Gap(8), s.Background(p.WarningSoft), s.BorderColor(p.Warning.Alpha(0.4)), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Text(i18n.T("t_ssh_macro_running_title")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Warning), s.Grow(1), s.SingleLine(true))
				a.renderSSHTinyBtn(p, "pmac-stop-"+tab.ID, uikit.IconStop, i18n.T("t_ssh_macro_stop_btn"), false, func() {
					a.stopTabMacro(tab)
					a.bumpTerm()
				})
			})
		})

		// 原生 GPU 自绘终端画布（常驻于动态区外部，强制 LTR 防止阿拉伯语下终端内容反转）
		ui.Box().Direction(ui.LeftToRight).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			a.renderNativeTerminalPane(p, tab)
		})
	})
}

func (a *Module) renderSSHEmptyWorkspace(p uikit.Palette) {
	ws := a.sshWS
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(12)).Children(func() {
		ui.Box().Style(uikit.SizeAttr(52, 52), s.Radius(14), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(26, 26), s.TextColor(p.Accent))
		})
		ui.Text(i18n.T("t_ssh_empty_ws_title")).Style(s.FontSize(p.FS(16)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
		ui.Text(i18n.T("t_ssh_empty_ws_desc")).
			Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
		ui.Row().Style(s.Gap(8), s.Wrap(true), s.Justify(s.Center)).Children(func() {
			ui.DynamicOn(func() [2]string {
				a.treeRev.Track()
				if h, ok := a.findSSHHost(ws.selectedHostID); ok {
					return [2]string{h.ID, h.Name}
				}
				return [2]string{}
			}, func(k [2]string) {
				if k[0] == "" {
					return
				}
				uikit.RenderPrimaryAction(p, "ssh-emp-conn", uikit.IconPlay, i18n.Tf("t_ssh_empty_connect_btn", i18n.Args{"name": k[1]}), func() {
					if h, ok := a.findSSHHost(k[0]); ok {
						a.ConnectSSHHost(h, "", "")
						a.bumpTermAndChrome()
					}
				})
			})
			uikit.RenderPillButton(p, "ssh-emp-add", uikit.IconPlus, i18n.T("t_ssh_empty_new_host_btn"), false, func() {
				a.openNewHostModal("")
				a.bumpModal()
			})
			uikit.RenderPillButton(p, "ssh-emp-imp", uikit.IconDownload, i18n.T("t_ssh_empty_import_btn"), false, func() {
				a.openSSHImportModal("ssh_config")
				a.bumpModal()
			})
			uikit.RenderPillButton(p, "ssh-emp-loc", uikit.IconTerminal, i18n.T("t_ssh_empty_local_term_btn"), false, func() {
				_ = a.OpenLocalTerminalTab(apphost.TerminalLaunchRequest{}, "")
				a.bumpTermAndChrome()
			})
		})
	})
}

func (a *Module) renderSSHBottomTelemetry(p uikit.Palette, tab *sshTerminalTab) {
	c := ui.Current()
	ws := a.sshWS
	cfg := &a.sshCfg
	isSSHLive := tab != nil && tab.Kind == "ssh"
	barH := float32(28)
	if isSSHLive {
		barH = 34
	}

	ui.Row().Unselectable().Style(s.Height(barH), s.NoShrink(true), s.Padding(0, 10), s.Gap(8), s.Background(p.StatusBar), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0)).Children(func() {

		if tab == nil {
			ui.Text(i18n.T("t_ssh_telemetry_ready_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
			a.renderSSHTinyBtn(p, "ssh-bot-cfg", uikit.IconSettings, i18n.T("t_ssh_toolbar_settings_btn"), ws.settingsModalOpen, func() {
				ws.settingsModalOpen = true
				a.bumpModal()
			})
			return
		}

		// 左侧：主机在线点 + 标题 + 延迟徽标（或本地终端状态）
		dotCol := p.TextMuted
		if tab.Connecting {
			dotCol = p.Warning
		} else if tab.Connected {
			dotCol = p.Success
		}

		ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))

		ui.Text(uikit.TruncateText(a.maskFreeText(tab.Title), 16)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))

		if !isSSHLive {
			if tab.StatusText != "" {

				ui.Text(a.sshTabStatus(tab)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			}
			if tab.CWD != "" {

				ui.Text(tab.CWD).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
			} else {
				ui.Spacer()
			}
			ui.Text(func() string {
				a.termRev.Track()
				if tab.widget != nil && tab.widget.lastCols > 0 {
					return fmt.Sprintf("%d×%d", tab.widget.lastCols, tab.widget.lastRows)
				}
				return ""
			}).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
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

			ui.Box().Style(s.Padding(1, 5), s.Radius(4), s.Background(latBg), s.NoShrink(true)).Children(func() {

				ui.Textf("%dms", st.LatencyMs).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(latFg), s.SingleLine(true)).Direction(ui.LeftToRight)
			})
		}

		// 中段：MobaXterm 风格动态资源占用条（CPU + GPU 曲线图 / 内存条 / 网卡实时吞吐 / 磁盘条 / GPU / 运行时长）
		winW := c.Size().Peek().Width
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(7), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {

			if !cfg.BottomMonitorEnabled {
				if tab.CWD != "" {
					ui.Text(tab.CWD).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
				}
				return
			}

			if !hasStats {
				ui.Text(i18n.T("t_ssh_monbar_sampling")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
				return
			}

			// 1. CPU 实时占用 + GPU 实时折线趋势图（点击下钻 Top 进程）
			cpuCol := sshMetricLevelColor(p, st.CPUPercent, p.Accent)
			var cpuHist []float32
			if h := ws.statsHistory[tab.HostID]; h != nil {
				cpuHist = h.CPU
			}
			cpuAttrs := []s.Attr{s.Height(24), s.Padding(0, 4), s.Radius(5), s.Gap(5), s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer)}
			if ws.inspectDrawer.Open && ws.inspectDrawer.SubTab == 0 {
				cpuAttrs = append(cpuAttrs, s.Background(p.AccentSoft))
			} else {
				cpuAttrs = append(cpuAttrs, s.Hover(s.Background(p.SurfaceSub)))
			}
			cpuBtn := ui.ButtonBase().Key("mon-cap-cpu").Style(cpuAttrs...).Direction(ui.LeftToRight).Label(i18n.T("t_ssh_inspect_tab_procs"))
			cpuBtn.Children(func() {
				ui.Text("CPU").Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
				ui.Textf("%.0f%%", st.CPUPercent).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(cpuCol), s.SingleLine(true))
				a.renderSSHMiniSparkline(p, "cpu-"+tab.HostID, cpuHist, float32(st.CPUPercent), cpuCol, 38, 18)
			})
			cpuBtn.OnClick(uikit.Action(func() {
				a.openSSHInspectDrawer(tab.HostID, 0)
				a.bumpTerm()
			}))

			// 2. 内存实时占用 + 迷你进度条（点击下钻 Top 进程）
			memPct := 0.0
			if st.MemTotalMB > 0 {
				memPct = float64(st.MemUsedMB) * 100.0 / float64(st.MemTotalMB)
			}
			memCol := sshMetricLevelColor(p, memPct, p.Cyan)
			memBtn := ui.ButtonBase().Key("mon-cap-mem").Style(
				s.Height(24), s.Padding(0, 4), s.Radius(5), s.Gap(5), s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(p.SurfaceSub)),
			).Direction(ui.LeftToRight).Label(i18n.T("t_ssh_inspect_tab_procs"))
			memBtn.Children(func() {
				ui.Text("MEM").Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
				ui.Textf("%.1f/%.0fG", float64(st.MemUsedMB)/1024.0, float64(st.MemTotalMB)/1024.0).
					Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true))
				a.renderSSHMiniProgressBar(p, memPct, memCol, 26)
			})
			memBtn.OnClick(uikit.Action(func() {
				a.openSSHInspectDrawer(tab.HostID, 0)
				a.bumpTerm()
			}))

			// 3. 实时网卡吞吐（点击下钻监听端口 + 一键转 -L 隧道）
			netAttrs := []s.Attr{s.Height(24), s.Padding(0, 4), s.Radius(5), s.Gap(4), s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer)}
			if ws.inspectDrawer.Open && ws.inspectDrawer.SubTab == 1 {
				netAttrs = append(netAttrs, s.Background(p.AccentSoft))
			} else {
				netAttrs = append(netAttrs, s.Hover(s.Background(p.SurfaceSub)))
			}
			netBtn := ui.ButtonBase().Key("mon-cap-net").Style(netAttrs...).Direction(ui.LeftToRight).Label(i18n.T("t_ssh_inspect_tab_ports"))
			netBtn.Children(func() {
				ui.Text("NET").Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
				ui.Text("↓"+formatCompactBytes(st.NetRxBPS)+"/s").Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.MonoFW(600))), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Success), s.SingleLine(true))
				ui.Text("↑"+formatCompactBytes(st.NetTxBPS)+"/s").Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.MonoFW(600))), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true))
			})
			netBtn.OnClick(uikit.Action(func() {
				a.openSSHInspectDrawer(tab.HostID, 1)
				a.bumpTerm()
			}))

			// 4. 根磁盘占用 + 迷你进度条（点击下钻多盘/多卡）
			diskCol := sshMetricLevelColor(p, float64(st.DiskPercent), p.TextSecondary)
			diskAttrs := []s.Attr{s.Height(24), s.Padding(0, 4), s.Radius(5), s.Gap(4), s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer)}
			if ws.inspectDrawer.Open && ws.inspectDrawer.SubTab == 3 {
				diskAttrs = append(diskAttrs, s.Background(p.AccentSoft))
			} else {
				diskAttrs = append(diskAttrs, s.Hover(s.Background(p.SurfaceSub)))
			}
			diskBtn := ui.ButtonBase().Key("mon-cap-disk").Style(diskAttrs...).Direction(ui.LeftToRight).Label(i18n.T("t_ssh_inspect_tab_disks_gpu"))
			diskBtn.Children(func() {
				ui.Text("DISK").Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
				ui.Textf("%d%%", st.DiskPercent).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(diskCol), s.SingleLine(true))
				a.renderSSHMiniProgressBar(p, float64(st.DiskPercent), diskCol, 20)
			})
			diskBtn.OnClick(uikit.Action(func() {
				a.openSSHInspectDrawer(tab.HostID, 3)
				a.bumpTerm()
			}))

			// 5. GPU 实时占用徽标（点击下钻多卡 GPU）
			hasGPU := st.GPUUtilPct > 0 || strings.TrimSpace(st.GPUSummary) != ""

			if hasGPU {
				gpuBtn := ui.ButtonBase().Key("mon-cap-gpu").Style(s.Height(20), s.Padding(0, 5), s.Radius(4), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer)).Direction(ui.LeftToRight).
					Label(i18n.T("t_ssh_inspect_tab_disks_gpu"))
				gpuBtn.Children(func() {
					ui.Textf("GPU %d%%", st.GPUUtilPct).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true))
				})
				gpuBtn.OnClick(uikit.Action(func() {
					a.openSSHInspectDrawer(tab.HostID, 3)
					a.bumpTerm()
				}))
			}

			// 6. 主机运行时长（宽屏或无 GPU 徽标时展示，避免窄窗半字截断）
			if st.UptimeSec > 0 && (winW >= 1500 || (!hasGPU && winW >= 1340)) {
				ui.Text(formatCompactUptime(st.UptimeSec)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
			}
		})

		// 右侧：下钻详情按钮 + 采样频率切换 + 监控开关 + 终端尺寸
		if cfg.BottomMonitorEnabled {
			insBg, insBorder := p.Card, p.Border
			if ws.inspectDrawer.Open {
				insBg, insBorder = p.AccentSoft, p.AccentBorder
			}
			insBtn := ui.ButtonBase().Key("ssh-monbar-inspect").Style(
				s.Height(20), s.Padding(0, 6), s.Radius(4), s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Background(insBg), s.BorderWidth(1), s.BorderColor(insBorder),
			).Label(i18n.T("t_ssh_inspect_btn"))
			insBtn.Children(func() {
				fg := p.TextSecondary
				if ws.inspectDrawer.Open {
					fg = p.Accent
				}
				ui.Text(i18n.T("t_ssh_inspect_btn")).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
			})
			insBtn.OnClick(uikit.Action(func() {
				a.openSSHInspectDrawer(tab.HostID, ws.inspectDrawer.SubTab)
				a.bumpTerm()
			}))
		}

		if cfg.BottomMonitorEnabled {
			ivBtn := ui.ButtonBase().Key("ssh-monbar-iv").Style(
				s.Height(20), s.Padding(0, 5), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
				s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder)),
			).Label(i18n.T("t_ssh_settings_monitor_interval"))
			ivBtn.Children(func() {
				ui.Textf("%ds", cfg.MonitorIntervalSec).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			})
			ivBtn.OnClick(uikit.Action(func() {
				switch cfg.MonitorIntervalSec {
				case 2:
					cfg.MonitorIntervalSec = 3
				case 3:
					cfg.MonitorIntervalSec = 5
				default:
					cfg.MonitorIntervalSec = 2
				}
				a.saveSSHConfigAsync()
				a.bumpTerm()
			}))
		}

		monLbl := i18n.T("t_ssh_monbar_live_off")
		if cfg.BottomMonitorEnabled {
			monLbl = i18n.T("t_ssh_monbar_live_on")
		}
		togBg, togBorder := p.Card, p.Border
		if cfg.BottomMonitorEnabled {
			togBg, togBorder = p.AccentSoft, p.AccentBorder
		}
		togBtn := ui.ButtonBase().Key("ssh-monbar-tog").Style(
			s.Height(20), s.Padding(0, 6), s.Radius(4), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Background(togBg), s.BorderWidth(1), s.BorderColor(togBorder),
		).Label(i18n.T("t_ssh_monbar_toggle_tip"))
		togBtn.Children(func() {
			fg := p.TextMuted
			if cfg.BottomMonitorEnabled {
				fg = p.Accent
			}
			ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(fg), s.NoShrink(true))
			ui.Text(monLbl).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
		})
		togBtn.OnClick(uikit.Action(func() {
			cfg.BottomMonitorEnabled = !cfg.BottomMonitorEnabled
			a.saveSSHConfigAsync()
			if cfg.BottomMonitorEnabled && tab.Connected && !a.isDemo() {
				a.refreshRemoteStatsAsync(tab.HostID, false)
			}
			a.bumpTerm()
		}))

		ui.Text(func() string {
			a.termRev.Track()
			if tab.widget != nil && tab.widget.lastCols > 0 {
				return fmt.Sprintf("%d×%d", tab.widget.lastCols, tab.widget.lastRows)
			}
			return ""
		}).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
	})
}

func sshMetricLevelColor(p uikit.Palette, pct float64, normal s.Color) s.Color {
	if pct >= 90 {
		return p.Danger
	}
	if pct >= 75 {
		return p.Warning
	}
	return normal
}

func (a *Module) renderSSHMiniProgressBar(p uikit.Palette, pct float64, barCol s.Color, w float32) {
	clamped := float32(uikit.Clamp01(pct / 100.0))

	ui.Box().Style(uikit.SizeAttr(w, 5), s.Radius(99), s.Background(p.Border), s.Overflow(s.Clip), s.NoShrink(true)).Children(func() {

		ui.Box().Style(s.Width(s.Percent(clamped*100)), s.Height(s.Fill), s.Radius(99), s.Background(barCol))
	})
}

// renderSSHMiniSparkline 使用原生 GPU Painter 在底部状态栏绘制 MobaXterm 风格动态趋势微折线图
func (a *Module) renderSSHMiniSparkline(p uikit.Palette, key string, points []float32, curVal float32, lineCol s.Color, w, h float32) {
	pts := points
	if len(pts) == 0 {
		pts = []float32{curVal, curVal}
	} else if len(pts) == 1 {
		pts = []float32{pts[0], pts[0]}
	}
	snap := append([]float32(nil), pts...)
	bgCol := p.Card
	if p.Dark {
		bgCol = s.RGBA(15, 23, 42, 0.72)
	}
	gridCol := p.Border.Alpha(0.55)
	fillCol := lineCol.Alpha(0.22)
	ui.Box().Key("sp-"+key).Style(uikit.SizeAttr(w, h), s.Radius(4), s.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Fill(r, bgCol, 4)
		pt.Border(r, gridCol, 1, 4)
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

func (a *Module) renderSSHTinyBtn(p uikit.Palette, key string, icon *ui.SVG, label string, accent bool, onClick ...func()) ui.Element {
	bg, border := p.SurfaceSub.Alpha(0.75), s.Transparent
	fg := p.TextSecondary
	if accent {
		bg, border, fg = p.AccentSoft, p.AccentBorder.Alpha(0.5), p.Accent
	}
	attrs := []s.Attr{
		s.Height(24), s.Padding(0, 7), s.Radius(6),
		s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
	}
	if !accent {
		attrs = append(attrs, s.Hover(s.Background(p.CardHover), s.BorderColor(p.Border)))
	}
	btn := ui.ButtonBase().Key("st-"+key).Style(attrs...).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(fg), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

func (a *Module) renderMiniActionBtn(p uikit.Palette, key string, icon *ui.SVG, tip string, danger bool, onClick ...func()) ui.Element {
	hoverBg, hoverFg := p.AccentSoft, p.Accent
	if danger {
		hoverBg, hoverFg = p.DangerSoft, p.Danger
	}
	btn := ui.ButtonBase().Key("ma-"+key).Style(
		uikit.SizeAttr(20, 20), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.TextColor(p.TextMuted),
		s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)),
	).Label(tip)
	btn.Children(func() {
		ui.Icon(icon).Style(uikit.SizeAttr(11, 11))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}
