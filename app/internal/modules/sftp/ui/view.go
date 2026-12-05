package ui

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	sftpfs "agent_deck/internal/modules/sftp"
	"github.com/egoist/mygo/ui"
)

// renderSFTPModule renders the standalone dual-pane SFTP file manager (local <-> remote and remote <-> remote).
func (m *Module) renderSFTPModule(c *ui.Context, p uikit.Palette) {
	d := m.ensureState()
	if !m.isDemo() {
		m.ensureDualBookmarksLoaded()
	}
	m.ensureDualPaneInitialized(&d.Left)
	m.ensureDualPaneInitialized(&d.Right)

	transfers := m.dualTransferSnapshot()
	activeXferCnt := 0
	failedXferCnt := 0
	for _, it := range transfers {
		switch it.State {
		case sftpfs.StateQueued, sftpfs.StateRunning:
			activeXferCnt++
		case sftpfs.StateFailed, sftpfs.StateCanceled:
			failedXferCnt++
		}
	}

	ui.Column(c.Key("module-sftp-dual")).Fill().Background(p.Canvas).Children(func() {
		// 1. Topbar: independent left/right source selectors, swap panes, and transfer queue toggle
		ui.Row(c.Key("sftp-dual-topbar")).Unselectable().Height(42).Shrink(0).Padding(0, 12).Gap(8).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconSFTP).Size(16, 16).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_nav_module_sftp")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)

			ui.Box(c).Width(1).Height(18).Background(p.Divider).Shrink(0)

			m.renderSFTPSourceSelector(c, p, &d.Left, i18n.T("t_sftp_pane_left"))
			if m.renderSFTPTinyBtn(c, p, "dual-swap", uikit.IconSwitch, i18n.T("t_sftp_btn_swap"), false) {
				m.swapDualPanes()
			}
			m.renderSFTPSourceSelector(c, p, &d.Right, i18n.T("t_sftp_pane_right"))

			ui.Spacer(c)

			queueLbl := i18n.T("t_sftp_btn_queue")
			if activeXferCnt > 0 {
				queueLbl = i18n.Tf("t_sftp_btn_queue_active", i18n.Args{"active": activeXferCnt, "total": len(transfers)})
			} else if len(transfers) > 0 {
				queueLbl = i18n.Tf("t_sftp_btn_queue_count", i18n.Args{"total": len(transfers)})
			}
			if uikit.RenderPillButton(c, p, "sftp-dual-queue-tgl", uikit.IconBottomPanel, queueLbl, d.QueueOpen) {
				d.QueueOpen = !d.QueueOpen
			}
		})

		// 2. Resizable split dual-pane workspace
		if d.SplitRatio < 25 || d.SplitRatio > 75 {
			d.SplitRatio = 50
		}
		ui.Box(c).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
			ui.SplitPercent(
				c.Key("sftp-dual-split"),
				&d.SplitRatio,
				func() { m.renderSFTPDualPane(c, p, &d.Left, &d.Right) },
				func() { m.renderSFTPDualPane(c, p, &d.Right, &d.Left) },
			).SplitLimits(ui.SplitLimits{FirstMin: 360, SecondMin: 360}).SplitReset(50).Fill()
		})

		// 3. Active external editor hot-sync watchers strip
		if len(d.ExtEditSessions) > 0 {
			m.renderExtEditSessionsBar(c, p, d.ExtEditSessions)
		}

		// 4. Collapsible bottom transfer queue
		if d.QueueOpen {
			m.renderSFTPDualTransferQueue(c, p, transfers, failedXferCnt)
		}
	})
}

func (m *Module) renderSFTPSourceSelector(c *ui.Context, p uikit.Palette, pane *sftpDualPaneState, sideLabel string) {
	srcLabel := m.dualPaneSourceLabel(pane)
	connected := pane.SourceType == "local" || m.isDualSSHHostConnected(pane.HostID)
	btn := ui.ButtonBase(c.Key("sftp-src-"+pane.Side)).Height(27).Padding(0, 9).Radius(7).
		Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).
		Label(sideLabel + ": " + srcLabel).Shrink(0)
	if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.AccentBorder)
	}
	btn.Children(func() {
		ui.Text(c, sideLabel).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
		dotCol := p.Success
		if pane.SourceType == "ssh" && !connected {
			dotCol = p.Warning
		}
		ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
		if pane.SourceType == "local" {
			ui.Icon(c, uikit.IconFolder).Size(12, 12).TextColor(p.Accent).Shrink(0)
		} else {
			ui.Icon(c, uikit.IconSSH).Size(12, 12).TextColor(p.Cyan).Shrink(0)
		}
		ui.Text(c, uikit.TruncateText(srcLabel, 18)).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
		ui.Icon(c, uikit.IconChevronDown).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
	})
	btn.Menu(func(menu *ui.Menu) {
		if menu.Item(i18n.T("t_sftp_source_local")).Chosen() {
			m.switchDualPaneSource(pane, "local", "")
		}
		hosts := m.sshHosts()
		if len(hosts) > 0 {
			menu.Separator()
			for _, h := range hosts {
				hc := h
				statusTag := i18n.T("t_sftp_host_offline_tag")
				if m.isDualSSHHostConnected(hc.ID) {
					statusTag = i18n.T("t_sftp_host_online_tag")
				}
				lbl := fmt.Sprintf("%s (%s@%s) · %s", hc.Name, hc.User, hc.Host, statusTag)
				if menu.Item(lbl).Chosen() {
					m.switchDualPaneSource(pane, "ssh", hc.ID)
				}
			}
		}
	})
}

func (m *Module) renderSFTPDualPane(c *ui.Context, p uikit.Palette, pane, other *sftpDualPaneState) {
	d := m.ensureState()
	entries := filteredDualPaneEntries(pane)
	selected := selectedDualEntries(pane)
	isSSH := pane.SourceType == "ssh"
	connected := !isSSH || m.isDualSSHHostConnected(pane.HostID)

	ui.Column(c.Key("sftp-pane-"+pane.Side)).Fill().Background(p.Canvas).Border(1, p.Divider).Clip().Children(func() {
		// A. Pane header: source label, connect button, terminal launch, mount, bookmarks, pin dir
		ui.Row(c).Unselectable().Height(34).Shrink(0).Padding(0, 8).Gap(5).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			if isSSH {
				ui.Icon(c, uikit.IconSSH).Size(12.5, 12.5).TextColor(p.Cyan).Shrink(0)
			} else {
				ui.Icon(c, uikit.IconFolder).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
			}
			ui.Text(c, m.dualPaneSourceLabel(pane)).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)

			if isSSH && !connected {
				connLbl := i18n.T("t_sftp_btn_connect")
				if pane.Connecting {
					connLbl = i18n.T("t_sftp_btn_connecting")
				}
				if uikit.RenderPrimaryAction(c, p, "conn-"+pane.Side, uikit.IconLink, connLbl) && !pane.Connecting {
					m.connectDualSFTPHostAsync(pane, pane.HostID)
				}
			}

			ui.Spacer(c)

			if isSSH && pane.HostID != "" {
				if m.renderSFTPTinyBtn(c, p, "term-"+pane.Side, uikit.IconTerminal, i18n.T("t_nav_module_terminal"), false) {
					m.openHostTerminal(pane.HostID)
				}
			}
			if m.renderSFTPTinyBtn(c, p, "mount-"+pane.Side, uikit.IconLayers, i18n.T("t_sftp_btn_mount_wb"), false) {
				m.mountDualPaneToWorkbench(pane)
			}
			bmOpen := d.BookmarksOpen == pane.Side
			if m.renderSFTPTinyBtn(c, p, "bms-"+pane.Side, uikit.IconPin, i18n.T("t_sftp_btn_bookmarks"), bmOpen) {
				if bmOpen {
					d.BookmarksOpen = ""
				} else {
					d.BookmarksOpen = pane.Side
				}
			}
			if m.renderSFTPTinyBtn(c, p, "pin-"+pane.Side, uikit.IconPlus, i18n.T("t_sftp_btn_pin_dir"), false) {
				defName := path.Base(strings.TrimRight(pane.Path, "/"))
				if !isSSH {
					defName = filepath.Base(strings.TrimRight(pane.Path, `/\`))
				}
				m.openDualModal(pane, "bookmark", nil, defName)
			}
		})

		// B. Breadcrumbs / editable path bar + Up + Refresh + Hidden + Remote Search
		ui.Row(c).Unselectable().Height(33).Shrink(0).Padding(0, 8).Gap(4).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			if m.renderSFTPTinyBtn(c, p, "up-"+pane.Side, uikit.IconArrowUp, i18n.T("t_sftp_btn_up"), false) {
				m.loadDualSFTPPaneAsync(pane, m.dualPaneParentPath(pane))
			}

			if pane.EditingPath {
				ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 6).Radius(6).Direction(ui.LeftToRight).
					Background(p.Input).Border(1, p.AccentBorder).AlignItems(ui.Center).Children(func() {
					inp := ui.TextInputBase(c.Key("path-inp-"+pane.Side), &pane.PathInput).Grow(1).MinWidth(0).
						FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).
						Placeholder("/home/user").Label(i18n.T("t_sftp_path_input_label"))
					if inp.Shortcut(0, ui.KeyEnter) {
						pane.EditingPath = false
						m.loadDualSFTPPaneAsync(pane, pane.PathInput)
					}
					if inp.Shortcut(0, ui.KeyEscape) {
						pane.PathInput = pane.Path
						pane.EditingPath = false
					}
				})
				if m.renderSFTPTinyBtn(c, p, "path-go-"+pane.Side, uikit.IconCheck, i18n.T("t_sftp_btn_go"), true) {
					pane.EditingPath = false
					m.loadDualSFTPPaneAsync(pane, pane.PathInput)
				}
			} else {
				crumbs := dualPaneBreadcrumbs(pane)
				ui.ScrollHorizontal(c.Key("bc-"+pane.Side)).Grow(1).MinWidth(0).Height(24).Direction(ui.LeftToRight).Children(func() {
					ui.Row(c).Height(24).AlignItems(ui.Center).Gap(2).Direction(ui.LeftToRight).Children(func() {
						for idx, bc := range crumbs {
							bcCopy := bc
							if idx > 0 {
								ui.Text(c, "/").FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
							}
							b := ui.ButtonBase(c.Key(fmt.Sprintf("bc-%s-%d", pane.Side, idx))).Height(21).Padding(0, 5).Radius(4).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(bcCopy.Path).Shrink(0)
							if b.Hovered() {
								b.Background(p.CardHover)
							}
							b.Children(func() {
								ui.Text(c, bcCopy.Label).FontSize(p.FS(11)).Font(p.Mono()).TextColor(p.Text).SingleLine()
							})
							if b.Clicked() {
								m.loadDualSFTPPaneAsync(pane, bcCopy.Path)
							}
						}
					})
				})
				if m.renderSFTPTinyBtn(c, p, "path-ed-"+pane.Side, uikit.IconEdit, i18n.T("t_sftp_btn_edit_path"), false) {
					pane.PathInput = pane.Path
					pane.EditingPath = true
				}
			}

			if m.renderSFTPTinyBtn(c, p, "ref-"+pane.Side, uikit.IconRefresh, i18n.T("t_sftp_btn_refresh"), false) {
				m.loadDualSFTPPaneAsync(pane, pane.Path)
			}
			if uikit.RenderToggleChip(c, p, "hid-"+pane.Side, i18n.T("t_sftp_btn_hidden"), pane.ShowHidden) {
				pane.ShowHidden = !pane.ShowHidden
			}
			if isSSH {
				if uikit.RenderToggleChip(c, p, "srch-"+pane.Side, i18n.T("t_sftp_btn_remote_search"), pane.SearchOpen) {
					pane.SearchOpen = !pane.SearchOpen
				}
			}
		})

		// C. Collapsible bookmarks strip
		if d.BookmarksOpen == pane.Side {
			ui.Column(c.Key("bm-box-"+pane.Side)).FillWidth().Shrink(0).Padding(6, 8).Gap(5).
				Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_sftp_bookmarks_title")).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if m.renderMiniActionBtn(c, p, "bm-close-"+pane.Side, uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
						d.BookmarksOpen = ""
					}
				})
				if len(d.Bookmarks) == 0 {
					ui.Text(c, i18n.T("t_sftp_bookmarks_empty")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
				} else {
					ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
						for _, bm := range d.Bookmarks {
							bmCopy := bm
							ui.Row(c.Key("bm-chip-"+pane.Side+"-"+bmCopy.ID)).Height(24).Padding(0, 6).Gap(4).Radius(6).
								Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
								goBtn := ui.ButtonBase(c.Key("bm-go-"+pane.Side+"-"+bmCopy.ID)).Height(22).AlignItems(ui.Center).Gap(4).
									Cursor(ui.CursorPointer).Label(bmCopy.Name + " " + bmCopy.Path)
								goBtn.Children(func() {
									if bmCopy.SourceType == "ssh" {
										ui.Icon(c, uikit.IconSSH).Size(10.5, 10.5).TextColor(p.Cyan).Shrink(0)
									} else {
										ui.Icon(c, uikit.IconFolder).Size(10.5, 10.5).TextColor(p.Accent).Shrink(0)
									}
									ui.Text(c, bmCopy.Name).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
								})
								if goBtn.Clicked() {
									m.openDualBookmark(pane, bmCopy)
								}
								if m.renderMiniActionBtn(c, p, "bm-del-"+pane.Side+"-"+bmCopy.ID, uikit.IconClose, i18n.T("t_common_delete"), true) {
									m.deleteDualBookmark(bmCopy.ID)
								}
							})
						}
					})
				}
			})
		}

		// D. Expandable remote find / grep search bar (SSH panes only)
		if isSSH && pane.SearchOpen {
			m.renderSFTPDualRemoteSearchPanel(c, p, pane)
		}

		// E. Filter + batch actions toolbar
		ui.Row(c).Unselectable().Padding(5, 8).Gap(5).Wrap().AlignItems(ui.Center).Shrink(0).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			ui.Row(c).Width(148).Height(24).Padding(0, 6).Radius(6).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
				ui.TextInputBase(c.Key("flt-"+pane.Side), &pane.Filter).Grow(1).MinWidth(0).
					FontSize(p.FS(11)).TextColor(p.Text).
					Placeholder(i18n.T("t_sftp_filter_placeholder")).Label(i18n.T("t_sftp_filter_placeholder"))
			})

			allSelected := len(entries) > 0 && len(selected) == len(entries)
			selAllLbl := i18n.T("t_sftp_btn_select_all")
			if allSelected {
				selAllLbl = i18n.T("t_sftp_btn_clear_sel")
			}
			if m.renderSFTPTinyBtn(c, p, "selall-"+pane.Side, uikit.IconCheck, selAllLbl, allSelected) {
				if pane.Selected == nil {
					pane.Selected = map[string]bool{}
				}
				if allSelected {
					pane.Selected = map[string]bool{}
				} else {
					for _, ent := range entries {
						pane.Selected[ent.Path] = true
					}
				}
			}

			if m.renderSFTPTinyBtn(c, p, "mkdir-"+pane.Side, uikit.IconFolderPlus, i18n.T("t_sftp_btn_new_folder"), false) {
				m.openDualModal(pane, "mkdir", nil, "")
			}
			if m.renderSFTPTinyBtn(c, p, "newf-"+pane.Side, uikit.IconPlus, i18n.T("t_sftp_btn_new_file"), false) {
				m.openDualModal(pane, "newfile", nil, "")
			}

			if len(selected) > 0 {
				xferLbl := m.dualTransferActionLabel(pane, other, len(selected))
				xferIcon := uikit.IconUpload
				if pane.SourceType == "ssh" && other.SourceType == "local" {
					xferIcon = uikit.IconDownload
				} else if pane.SourceType == "ssh" && other.SourceType == "ssh" {
					xferIcon = uikit.IconSwitch
				}
				if uikit.RenderPrimaryAction(c, p, "xfer-"+pane.Side, xferIcon, xferLbl) {
					m.transferDualPaneSelection(pane, other, selected)
				}

				if len(selected) == 1 && !selected[0].IsDir {
					if m.renderSFTPTinyBtn(c, p, "edit-"+pane.Side, uikit.IconEdit, i18n.T("t_sftp_btn_open_editor"), false) {
						m.openDualEntryInEditor(pane, selected[0])
					}
				}

				if isSSH {
					paths := make([]string, 0, len(selected))
					for _, se := range selected {
						paths = append(paths, se.Path)
					}
					if m.renderSFTPTinyBtn(c, p, "chmod-"+pane.Side, uikit.IconShield, i18n.T("t_sftp_btn_chmod"), false) {
						defMode := "644"
						if selected[0].Mode != 0 {
							defMode = sftpfs.FormatPOSIXOctalMode(selected[0].Mode)
						}
						m.openDualModal(pane, "chmod", paths, defMode)
					}
					if m.renderSFTPTinyBtn(c, p, "comp-"+pane.Side, uikit.IconArchive, i18n.T("t_sftp_btn_compress"), false) {
						defArc := "archive.tar.gz"
						if len(selected) == 1 {
							defArc = selected[0].Name + ".tar.gz"
						}
						m.openDualModal(pane, "compress", paths, defArc)
					}
					if len(selected) == 1 && !selected[0].IsDir && isSupportedArchiveName(selected[0].Name) {
						if m.renderSFTPTinyBtn(c, p, "extr-"+pane.Side, uikit.IconPackage, i18n.T("t_sftp_btn_extract"), false) {
							m.extractDualRemoteArchiveAsync(pane, selected[0])
						}
					}
				}

				if uikit.RenderDangerAction(c, p, "del-"+pane.Side, uikit.IconTrash, i18n.Tf("t_sftp_btn_delete_n", i18n.Args{"count": len(selected)})) {
					m.confirmDeleteDualEntries(pane, selected)
				}
			}
		})

		if pane.ErrMsg != "" {
			ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Background(p.WarningSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Warning).Shrink(0)
				ui.Text(c, pane.ErrMsg).FontSize(p.FS(11)).TextColor(p.Warning).Grow(1)
			})
		}

		// F. Sortable column headers
		ui.Row(c).Unselectable().Height(25).Shrink(0).Padding(0, 10).Gap(6).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(18).Shrink(0)
			m.renderSFTPSortHeader(c, p, pane, "name", i18n.T("t_sftp_col_name"), 0, true)
			m.renderSFTPSortHeader(c, p, pane, "size", i18n.T("t_sftp_col_size"), 68, false)
			ui.Text(c, i18n.T("t_sftp_col_perm")).Width(48).FontSize(p.FS(10)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine().Shrink(0)
			m.renderSFTPSortHeader(c, p, pane, "mtime", i18n.T("t_sftp_col_mtime"), 92, false)
		})

		// G. File list with OS file drag-and-drop upload on SSH panes
		dropArea := ui.Column(c.Key("drop-"+pane.Side)).Grow(1).MinHeight(0).FillWidth()
		if isSSH && dropArea.FileDragOver() {
			dropArea.Background(p.AccentSoft).Border(2, p.Accent)
		}
		if isSSH {
			if dropped := dropArea.DroppedFiles(); len(dropped) > 0 && pane.HostID != "" {
				m.uploadDroppedFilesToSSH(pane.HostID, firstNonEmpty(pane.Path, "~"), dropped)
			}
		}
		dropArea.Children(func() {
			if pane.Loading || pane.Connecting {
				ui.Column(c).Fill().Center().Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_ssh_sftp_loading")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				})
				return
			}
			if len(entries) == 0 {
				ui.Column(c).Fill().Center().Gap(6).Padding(20).Children(func() {
					ui.Icon(c, uikit.IconFolder).Size(24, 24).TextColor(p.TextMuted)
					ui.Text(c, i18n.T("t_ssh_sftp_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				})
				return
			}
			iconPack := m.fileIconPack()
			ui.Scroll(c.Key("list-"+pane.Side)).Fill().Children(func() {
				ui.Column(c).FillWidth().Padding(4, 6, 8, 6).Gap(2).Children(func() {
					for _, ent := range entries {
						e := ent
						checked := pane.Selected[e.Path]
						rowBg := ui.Transparent
						rowBorder := ui.Transparent
						if checked {
							rowBg = p.CardSelected
							rowBorder = p.AccentBorder
						}
						ui.Row(c.Key("srow-"+pane.Side+"-"+e.Path)).FillWidth().Height(28).Padding(0, 6).Gap(6).
							Radius(6).Background(rowBg).Border(1, rowBorder).AlignItems(ui.Center).Children(func() {
							if m.renderCheckbox(c, p, "schk-"+pane.Side+"-"+e.Path, checked, e.Name) {
								if pane.Selected == nil {
									pane.Selected = map[string]bool{}
								}
								if checked {
									delete(pane.Selected, e.Path)
								} else {
									pane.Selected[e.Path] = true
								}
							}
							btn := ui.ButtonBase(c.Key("sbtn-"+pane.Side+"-"+e.Path)).Grow(1).MinWidth(0).Height(26).
								Justify(ui.Start).AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(e.Name)
							if !checked && btn.Hovered() {
								btn.Background(p.CardHover).Radius(5)
							}
							btn.Children(func() {
								if e.IsDir {
									uikit.RenderFolderIcon(c, p, iconPack, e.Name, false, false, 14.5)
								} else {
									uikit.RenderFileIcon(c, p, iconPack, e.Name, 14.5)
								}
								ui.Text(c, e.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(500)).Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()

								sizeTxt := "-"
								if !e.IsDir {
									sizeTxt = formatCompactBytes(e.Size)
								}
								ui.Text(c, sizeTxt).Width(68).FontSize(p.FS(10.5)).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine().Shrink(0)

								permTxt := "-"
								if e.Mode != 0 {
									permTxt = sftpfs.FormatPOSIXOctalMode(e.Mode)
								}
								ui.Text(c, permTxt).Width(48).FontSize(p.FS(10)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine().Shrink(0)

								mtimeTxt := "-"
								if !e.ModTime.IsZero() {
									mtimeTxt = e.ModTime.Format("01-02 15:04")
								}
								ui.Text(c, mtimeTxt).Width(92).FontSize(p.FS(10)).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine().Shrink(0)
							})

							switch {
							case btn.DoubleClicked():
								if e.IsDir {
									m.loadDualSFTPPaneAsync(pane, e.Path)
								} else {
									m.openDualEntryInEditor(pane, e)
								}
							case btn.Clicked():
								if pane.Selected == nil {
									pane.Selected = map[string]bool{}
								}
								if checked {
									delete(pane.Selected, e.Path)
								} else {
									pane.Selected[e.Path] = true
								}
							}

							btn.ContextMenu(func(menu *ui.Menu) {
								if e.IsDir {
									if menu.Item(i18n.T("t_ssh_sftp_menu_open_dir")).Chosen() {
										m.loadDualSFTPPaneAsync(pane, e.Path)
									}
								} else {
									if menu.Item(i18n.T("t_sftp_btn_open_editor")).Chosen() {
										m.openDualEntryInEditor(pane, e)
									}
									if isSSH {
										if menu.Item(i18n.T("t_ssh_sftp_menu_ext_edit")).Chosen() {
											m.OpenRemoteFileExternalEditor(pane.HostID, e.Path, "")
										}
									}
								}
								if menu.Item(m.dualTransferActionLabel(pane, other, 1)).Chosen() {
									m.transferDualPaneSelection(pane, other, []sftpfs.Entry{e})
								}
								menu.Separator()
								if menu.Item(i18n.T("t_ssh_sftp_menu_rename")).Chosen() {
									m.openDualModal(pane, "rename", []string{e.Path}, e.Name)
								}
								if isSSH {
									if menu.Item(i18n.T("t_sftp_btn_chmod")).Chosen() {
										defMode := "644"
										if e.Mode != 0 {
											defMode = sftpfs.FormatPOSIXOctalMode(e.Mode)
										}
										m.openDualModal(pane, "chmod", []string{e.Path}, defMode)
									}
									if menu.Item(i18n.T("t_sftp_btn_compress")).Chosen() {
										m.openDualModal(pane, "compress", []string{e.Path}, e.Name+".tar.gz")
									}
									if !e.IsDir && isSupportedArchiveName(e.Name) {
										if menu.Item(i18n.T("t_sftp_btn_extract")).Chosen() {
											m.extractDualRemoteArchiveAsync(pane, e)
										}
									}
								}
								if menu.Item(i18n.T("t_sftp_menu_copy_path")).Chosen() {
									m.copyTextToClipboard(e.Name, e.Path)
								}
								menu.Separator()
								if menu.Item(i18n.T("t_common_delete")).Chosen() {
									m.confirmDeleteDualEntries(pane, []sftpfs.Entry{e})
								}
							})
						})
					}
				})
			})
		})
	})
}

func (m *Module) dualTransferActionLabel(src, dst *sftpDualPaneState, count int) string {
	switch {
	case src.SourceType == "local" && dst.SourceType == "ssh":
		return i18n.Tf("t_sftp_btn_upload_n", i18n.Args{"count": count})
	case src.SourceType == "ssh" && dst.SourceType == "local":
		return i18n.Tf("t_sftp_btn_download_n", i18n.Args{"count": count})
	case src.SourceType == "ssh" && dst.SourceType == "ssh":
		return i18n.Tf("t_sftp_btn_remote_copy_n", i18n.Args{"count": count})
	default:
		return i18n.Tf("t_sftp_btn_copy_other_n", i18n.Args{"count": count})
	}
}

func (m *Module) renderSFTPSortHeader(c *ui.Context, p uikit.Palette, pane *sftpDualPaneState, field, label string, width float32, grow bool) {
	active := pane.SortBy == field
	suffix := ""
	if active {
		if pane.SortDesc {
			suffix = " v"
		} else {
			suffix = " ^"
		}
	}
	btn := ui.ButtonBase(c.Key("sort-"+pane.Side+"-"+field)).Height(20).Justify(ui.Start).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Label(label)
	if grow {
		btn.Grow(1).MinWidth(0)
	} else {
		btn.Width(width).Shrink(0)
	}
	fg := p.TextMuted
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		ui.Text(c, label+suffix).FontSize(p.FS(10)).FontWeight(p.FW(700)).TextColor(fg).SingleLine()
	})
	if btn.Clicked() {
		if pane.SortBy == field {
			pane.SortDesc = !pane.SortDesc
		} else {
			pane.SortBy = field
			pane.SortDesc = false
		}
	}
}

func (m *Module) renderSFTPDualRemoteSearchPanel(c *ui.Context, p uikit.Palette, pane *sftpDualPaneState) {
	ui.Column(c.Key("rsrch-"+pane.Side)).FillWidth().Shrink(0).Padding(6, 8).Gap(5).
		Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			if uikit.RenderToggleChip(c, p, "rs-fn-"+pane.Side, i18n.T("t_sftp_search_mode_name"), !pane.SearchContent) {
				pane.SearchContent = false
			}
			if uikit.RenderToggleChip(c, p, "rs-ct-"+pane.Side, i18n.T("t_sftp_search_mode_content"), pane.SearchContent) {
				pane.SearchContent = true
			}
			ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 7).Radius(6).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInputBase(c.Key("rs-q-"+pane.Side), &pane.SearchQuery).Grow(1).MinWidth(0).
					FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).
					Placeholder(i18n.T("t_sftp_search_placeholder")).Label(i18n.T("t_sftp_btn_remote_search"))
				if inp.Shortcut(0, ui.KeyEnter) {
					m.runDualRemoteSearchAsync(pane)
				}
			})
			if uikit.RenderPrimaryAction(c, p, "rs-go-"+pane.Side, uikit.IconSearch, i18n.T("t_sftp_btn_search_go")) {
				m.runDualRemoteSearchAsync(pane)
			}
			if m.renderMiniActionBtn(c, p, "rs-close-"+pane.Side, uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
				pane.SearchOpen = false
			}
		})

		if pane.SearchLoading {
			ui.Text(c, i18n.T("t_sftp_search_running")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
		} else if pane.SearchErr != "" {
			ui.Text(c, pane.SearchErr).FontSize(p.FS(10.5)).TextColor(p.Danger)
		} else if len(pane.SearchHits) > 0 {
			ui.Scroll(c.Key("rs-hits-"+pane.Side)).FillWidth().MaxHeight(110).Background(p.CodeBg).Radius(6).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Children(func() {
					for idx, hit := range pane.SearchHits {
						hCopy := hit
						row := ui.ButtonBase(c.Key(fmt.Sprintf("rsh-%s-%d", pane.Side, idx))).FillWidth().Height(22).Padding(0, 6).Radius(4).
							Justify(ui.Start).AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(hCopy.Path)
						if row.Hovered() {
							row.Background(p.CardHover)
						}
						row.Children(func() {
							if hCopy.IsDir {
								ui.Icon(c, uikit.IconFolder).Size(11, 11).TextColor(p.Accent).Shrink(0)
							} else {
								ui.Icon(c, uikit.IconFile).Size(11, 11).TextColor(p.TextSecondary).Shrink(0)
							}
							ui.Text(c, hCopy.Path).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
							if hCopy.Line > 0 {
								ui.Textf(c, ":%d", hCopy.Line).FontSize(p.FS(10)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()
							}
							if hCopy.Snippet != "" {
								ui.Text(c, hCopy.Snippet).FontSize(p.FS(10)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
							}
						})
						if row.Clicked() {
							if hCopy.IsDir {
								m.loadDualSFTPPaneAsync(pane, hCopy.Path)
							} else {
								m.openRemoteFileInEditor(pane.HostID, hCopy.Path)
							}
						}
					}
				})
			})
		}
	})
}

func (m *Module) renderExtEditSessionsBar(c *ui.Context, p uikit.Palette, sessions []sftpfs.ExternalEditSession) {
	ui.Row(c.Key("sftp-extedit-bar")).Unselectable().FillWidth().Shrink(0).Padding(5, 12).Gap(6).Wrap().
		Background(p.SurfaceSub).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, uikit.IconExternalLink).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
		ui.Text(c, i18n.Tf("t_ssh_extedit_active_title", i18n.Args{"count": len(sessions)})).
			FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)
		for _, sess := range sessions {
			sCopy := sess
			ui.Row(c.Key("extsess-"+sCopy.ID)).Height(24).Padding(0, 7).Gap(5).Radius(6).
				Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, path.Base(sCopy.RemotePath)).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_extedit_sync_count", i18n.Args{"count": sCopy.SyncCount}))
				if m.renderSFTPTinyBtn(c, p, "extstop-"+sCopy.ID, uikit.IconStop, i18n.T("t_ssh_extedit_stop_btn"), false) {
					m.stopExtEditSessionAsync(sCopy.ID)
				}
			})
		}
	})
}

func (m *Module) renderSFTPDualTransferQueue(c *ui.Context, p uikit.Palette, transfers []sftpfs.TransferItem, failedCnt int) {
	d := m.ensureState()

	ui.Column(c.Key("sftp-dual-queue")).Height(196).Shrink(0).FillWidth().
		Background(p.Drawer).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderStrong).Children(func() {
		// Queue header: conflict policy, resume, pack small files, retry all, clear finished
		ui.Row(c).Unselectable().Padding(6, 12).Gap(6).Wrap().AlignItems(ui.Center).Shrink(0).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			ui.Icon(c, uikit.IconSwitch).Size(13, 13).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.Tf("t_sftp_queue_header", i18n.Args{"count": len(transfers)})).
				FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)

			ui.Box(c).Width(1).Height(14).Background(p.Divider).Shrink(0)

			ui.Text(c, i18n.T("t_sftp_conflict_policy_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine().Shrink(0)
			policies := []struct {
				val   sftpfs.ConflictPolicy
				label string
			}{
				{sftpfs.ConflictOverwrite, i18n.T("t_sftp_policy_overwrite")},
				{sftpfs.ConflictSkip, i18n.T("t_sftp_policy_skip")},
				{sftpfs.ConflictRename, i18n.T("t_sftp_policy_rename")},
				{sftpfs.ConflictOverwriteNewer, i18n.T("t_sftp_policy_newer")},
			}
			for _, pol := range policies {
				if uikit.RenderToggleChip(c, p, "pol-"+string(pol.val), pol.label, d.ConflictPolicy == pol.val) {
					d.ConflictPolicy = pol.val
					m.currentDualTransferOptions()
				}
			}

			ui.Box(c).Width(1).Height(14).Background(p.Divider).Shrink(0)

			if uikit.RenderToggleChip(c, p, "opt-resume", i18n.T("t_sftp_opt_resume"), d.ResumeEnabled) {
				d.ResumeEnabled = !d.ResumeEnabled
				m.currentDualTransferOptions()
			}
			if uikit.RenderToggleChip(c, p, "opt-pack", i18n.T("t_sftp_opt_pack_small"), d.PackSmallFiles) {
				d.PackSmallFiles = !d.PackSmallFiles
				m.currentDualTransferOptions()
			}

			ui.Spacer(c)

			if failedCnt > 0 {
				if m.renderSFTPTinyBtn(c, p, "q-retry-all", uikit.IconRefresh, i18n.Tf("t_sftp_btn_retry_all_n", i18n.Args{"count": failedCnt}), true) {
					m.retryAllFailedDualTransfers()
				}
			} else {
				if m.renderSFTPTinyBtn(c, p, "q-retry-all", uikit.IconRefresh, i18n.T("t_sftp_btn_retry_all"), false) {
					m.retryAllFailedDualTransfers()
				}
			}
			if m.renderSFTPTinyBtn(c, p, "q-clear", uikit.IconTrash, i18n.T("t_sftp_btn_clear_finished"), false) {
				m.clearFinishedDualTransfers()
			}
			if m.renderMiniActionBtn(c, p, "q-collapse", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
				d.QueueOpen = false
			}
		})

		if len(transfers) == 0 {
			ui.Column(c).Fill().Center().Gap(4).Children(func() {
				ui.Text(c, i18n.T("t_sftp_queue_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			})
			return
		}

		ui.Scroll(c.Key("sftp-q-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(6, 12).Gap(5).Children(func() {
				for _, it := range transfers {
					item := it
					ui.Row(c.Key("qx-"+item.ID)).FillWidth().Height(34).Padding(0, 10).Gap(8).
						Radius(7).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
						dirBg, dirFg, dirTxt := p.AccentSoft, p.Accent, i18n.T("t_sftp_dir_upload")
						switch item.Direction {
						case sftpfs.DirectionDownload:
							dirBg, dirFg, dirTxt = p.CyanSoft, p.Cyan, i18n.T("t_sftp_dir_download")
						case sftpfs.DirectionRemoteCopy:
							dirBg, dirFg, dirTxt = p.PurpleSoft, p.Purple, i18n.T("t_sftp_dir_remote_copy")
						}
						uikit.RenderBadge(c, p, dirBg, dirFg, dirTxt)

						ui.Column(c).Width(220).Shrink(0).Gap(1).Children(func() {
							ui.Text(c, item.FileName).FontSize(p.FS(11)).FontWeight(p.FW(600)).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
							route := item.HostName + ":" + item.RemotePath
							if item.Direction == sftpfs.DirectionRemoteCopy {
								route = item.HostName + " -> " + item.DstHostName
							}
							ui.Text(c, route).FontSize(p.FS(9.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
						})

						prog := item.Progress()
						barCol := p.Accent
						switch item.State {
						case sftpfs.StateCompleted:
							barCol = p.Success
						case sftpfs.StateFailed:
							barCol = p.Danger
						case sftpfs.StateCanceled:
							barCol = p.Warning
						}
						ui.Column(c).Grow(1).MinWidth(100).Gap(3).Children(func() {
							ui.Box(c).FillWidth().Height(5).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
								ui.Box(c).WidthPercent(prog * 100).FillHeight().Radius(99).Background(barCol)
							})
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
								ui.Textf(c, "%.0f%% · %s / %s", prog*100, formatCompactBytes(item.DoneBytes), formatCompactBytes(item.TotalBytes)).
									FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
								if item.SpeedBPS > 0 && item.State == sftpfs.StateRunning {
									ui.Text(c, formatCompactBytes(item.SpeedBPS)+"/s").FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.Accent).SingleLine()
								}
								if item.Error != "" {
									ui.Text(c, uikit.TruncateText(item.Error, 46)).FontSize(p.FS(9.5)).TextColor(p.Danger).Grow(1).SingleLine()
								}
							})
						})

						stBg, stFg, stLbl := p.SurfaceSub, p.TextMuted, i18n.T("t_sftp_state_queued")
						switch item.State {
						case sftpfs.StateRunning:
							stBg, stFg, stLbl = p.AccentSoft, p.Accent, i18n.T("t_sftp_state_running")
						case sftpfs.StateCompleted:
							stBg, stFg, stLbl = p.SuccessSoft, p.Success, i18n.T("t_sftp_state_done")
						case sftpfs.StateFailed:
							stBg, stFg, stLbl = p.DangerSoft, p.Danger, i18n.T("t_sftp_state_failed")
						case sftpfs.StateCanceled:
							stBg, stFg, stLbl = p.WarningSoft, p.Warning, i18n.T("t_sftp_state_canceled")
						}
						uikit.RenderBadge(c, p, stBg, stFg, stLbl)

						if item.State == sftpfs.StateQueued || item.State == sftpfs.StateRunning {
							if m.renderSFTPTinyBtn(c, p, "q-can-"+item.ID, uikit.IconStop, i18n.T("t_common_cancel"), false) {
								m.cancelDualTransfer(item.ID)
							}
						} else if item.State == sftpfs.StateFailed || item.State == sftpfs.StateCanceled {
							if m.renderSFTPTinyBtn(c, p, "q-ret-"+item.ID, uikit.IconRefresh, i18n.T("t_sftp_btn_retry"), true) {
								m.retryDualTransfer(item.ID)
							}
						}
					})
				}
			})
		})
	})
}

// --- Local compact widget helpers ---

func (m *Module) renderSFTPTinyBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, label string, accent bool) bool {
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

func (m *Module) renderMiniActionBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, tip string, danger bool) bool {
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

func (m *Module) renderCheckbox(c *ui.Context, p uikit.Palette, key string, checked bool, label string) bool {
	box := ui.ButtonBase(c.Key(key)).Size(16, 16).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).Label(label)
	if checked {
		box.Background(p.Accent).Border(1, p.Accent)
	} else if box.Hovered() {
		box.Background(p.Card).Border(1.5, p.Accent)
	} else {
		box.Background(p.Card).Border(1.5, p.BorderStrong)
	}
	box.Children(func() {
		if checked {
			ui.Icon(c, uikit.IconCheck).Size(10, 10).TextColor(ui.Hex("#FFFFFF"))
		}
	})
	return box.Clicked()
}

func (m *Module) renderLTRInput(c *ui.Context, p uikit.Palette, key string, val *string, placeholder, a11yLabel string, password bool) {
	box := ui.Row(c).FillWidth().MinHeight(32).Padding(4, 9).AlignItems(ui.Center).Direction(ui.LeftToRight)
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp := ui.TextInputBase(c.Key(key), val).Grow(1).MinWidth(0).
			FontSize(p.FS(12.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).
			TextColor(p.Text).Placeholder(placeholder).Label(a11yLabel)
		if password {
			inp.Password()
		}
	})
}
