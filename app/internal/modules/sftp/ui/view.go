package ui

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	sftpfs "agent_deck/internal/modules/sftp"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderSFTPModule renders the standalone dual-pane SFTP file manager (local <-> remote and remote <-> remote).
func (m *Module) renderSFTPModule(p uikit.Palette) {
	m.trackMountedView()
	d := m.ensureState()
	if !m.isDemo() {
		m.ensureDualBookmarksLoaded()
	}
	m.initDualPaneSilent(&d.Left)
	m.initDualPaneSilent(&d.Right)

	if d.SplitRatio < 25 || d.SplitRatio > 75 {
		d.SplitRatio = 50
	}

	ui.Column().Key("module-sftp-dual").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
		// 1. Topbar (mounted once; source selectors and queue counter bind reactively)
		ui.Row().Key("sftp-dual-topbar").Unselectable().Style(s.Height(42), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(uikit.IconSFTP).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_nav_module_sftp")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
			ui.Box().Style(s.Width(1), s.Height(18), s.Background(p.Divider), s.NoShrink(true))

			m.renderSFTPSourceSelector(p, &d.Left, i18n.T("t_sftp_pane_left"))
			m.renderSFTPTinyBtn(p, "dual-swap", uikit.IconSwitch, i18n.T("t_sftp_btn_swap"), false, func() {
				m.swapDualPanes()
			})
			m.renderSFTPSourceSelector(p, &d.Right, i18n.T("t_sftp_pane_right"))

			if m.host != nil {
				if cmp, ok := host.LookupService[host.ComparePort](m.host.Services()); ok {
					m.renderSFTPTinyBtn(p, "dual-compare", uikit.IconCompare, i18n.T("t_compare_sftp_compare_panes"), false, func() {
						req := host.CompareRoutePayload{
							SessionKind: "folder",
							Left:        d.Left.Path,
							Right:       d.Right.Path,
						}
						if d.Left.SourceType == "ssh" {
							req.LeftHostID = d.Left.HostID
						}
						if d.Right.SourceType == "ssh" {
							req.RightHostID = d.Right.HostID
						}
						cmp.OpenCompare(req)
					})
				}
			}

			ui.Spacer()

			ui.DynamicOn(func() struct {
				mask   bool
				locale string
			} {
				m.transferRev.Track()
				return struct {
					mask   bool
					locale string
				}{m.privacyMask(), i18n.Active()}
			}, func(pk struct {
				mask   bool
				locale string
			}) {
				uikit.RenderPrivacyToggleButton(p, "sftp-privacy", pk.mask, true, m.togglePrivacyMask)
			})

			queueBtn := ui.ButtonBase().Key("pb-sftp-dual-queue-tgl").Style(
				s.MinHeight(28),
				s.Padding(4, 10),
				s.Radius(p.ControlRadius),
				s.Align(s.Center),
				s.Gap(5),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					m.transferRev.Track()
					if d.QueueOpen {
						return s.Of(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
					}
					return s.Of(
						s.Background(p.Card),
						s.BorderColor(p.Border),
						s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
					)
				}),
			).Label(i18n.T("t_sftp_btn_queue"))
			queueBtn.Children(func() {
				fgFn := func() s.Color {
					m.transferRev.Track()
					if d.QueueOpen {
						if p.AccentActiveFG.A > 0 {
							return p.AccentActiveFG
						}
						return p.Accent
					}
					return p.TextSecondary
				}
				ui.Icon(uikit.IconBottomPanel).Style(s.Width(13), s.Height(13), s.TextColor(fgFn), s.NoShrink(true))
				ui.Text(func() string {
					m.transferRev.Track()
					transfers := m.dualTransferOrder()
					activeXferCnt := m.activeTransferCount()
					if activeXferCnt > 0 {
						return i18n.Tf("t_sftp_btn_queue_active", i18n.Args{"active": activeXferCnt, "total": len(transfers)})
					}
					if len(transfers) > 0 {
						return i18n.Tf("t_sftp_btn_queue_count", i18n.Args{"total": len(transfers)})
					}
					return i18n.T("t_sftp_btn_queue")
				}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fgFn), s.SingleLine(true))
			})
			queueBtn.OnClick(m.transferRev.Action(func() {
				d.QueueOpen = !d.QueueOpen
			}))
		})

		// 2. Resizable split dual-pane workspace (stably mounted so filter inputs and virtualized lists keep focus/scroll)
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.SplitPercent(
				uikit.BindFloat32(&d.SplitRatio),
				func() { m.renderSFTPDualPane(p, &d.Left, &d.Right) },
				func() { m.renderSFTPDualPane(p, &d.Right, &d.Left) },
			).Limits(ui.SplitLimits{FirstMin: 360, SecondMin: 360}).Reset(50).Key("sftp-dual-split").Style(s.Width(s.Fill), s.Height(s.Fill))
		})

		// 3. External editor hot-sync watchers strip
		ui.Show(func() bool {
			m.transferRev.Track()
			return len(d.ExtEditSessions) > 0
		}, func() {
			m.renderExtEditSessionsBar(p)
		})

		// 4. Collapsible bottom transfer queue (ScrollView stays mounted across live progress ticks)
		ui.Show(func() bool {
			m.transferRev.Track()
			return d.QueueOpen
		}, func() {
			m.renderSFTPDualTransferQueue(p)
		})
	})
}

func (m *Module) renderSFTPSourceSelector(p uikit.Palette, pane *sftpDualPaneState, sideLabel string) {
	paneRev := m.paneRev(pane)

	btn := ui.ButtonBase().Key("sftp-src-"+pane.Side).Style(
		s.Height(27),
		s.Padding(0, 9),
		s.Radius(7),
		s.Background(p.SurfaceSub),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.AccentBorder)),
		s.Align(s.Center),
		s.Gap(6),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	).Label(sideLabel)
	btn.Children(func() {
		ui.Text(sideLabel).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.SingleLine(true))
		ui.Box().Style(
			uikit.SizeAttr(6, 6), s.Radius(99), s.NoShrink(true),
			s.Background(func() s.Color {
				paneRev.Track()
				if pane.SourceType == "ssh" && !m.isDualSSHHostConnected(pane.HostID) {
					return p.Warning
				}
				return p.Success
			}),
		)

		ui.Show(func() bool {
			paneRev.Track()
			return pane.SourceType == "local"
		}, func() {
			ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
		}, func() {
			ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Cyan), s.NoShrink(true))
		})

		ui.Text(func() string {
			paneRev.Track()
			return uikit.TruncateText(m.dualPaneSourceLabel(pane), 18)
		}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	btn.Menu(func(menu *ui.Menu) {
		menu.Item(i18n.T("t_sftp_source_local")).OnClick(paneRev.Action(func() {
			m.switchDualPaneSource(pane, "local", "")
		}))
		hosts := m.sshHosts()
		if len(hosts) > 0 {
			menu.Separator()
			for _, h := range hosts {
				hc := h
				statusTag := i18n.T("t_sftp_host_offline_tag")
				if m.isDualSSHHostConnected(hc.ID) {
					statusTag = i18n.T("t_sftp_host_online_tag")
				}
				ep := m.maskSSHEndpoint(hc.User, hc.Host, 0)
				lbl := fmt.Sprintf("%s (%s) · %s", hc.Name, ep, statusTag)
				menu.Item(lbl).OnClick(paneRev.Action(func() {
					m.switchDualPaneSource(pane, "ssh", hc.ID)
				}))
			}
		}
	})
}

func (m *Module) renderSFTPDualPane(p uikit.Palette, pane, other *sftpDualPaneState) {
	d := m.ensureState()
	paneRev := m.paneRev(pane)
	otherRev := m.paneRev(other)

	filterSig := ui.NewSignal(pane.Filter)
	ui.Watch(filterSig.Get, func(v, _ string) {
		if pane.Filter != v {
			pane.Filter = v
		}
	})
	ui.Watch(func() string {
		paneRev.Track()
		return pane.Filter
	}, func(v, _ string) {
		if filterSig.Peek() != v {
			filterSig.Set(v)
		}
	})

	ui.Column().Key("sftp-pane-"+pane.Side).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Divider), s.Overflow(s.Clip)).Children(func() {
		// A. Pane header: source label, connect button, terminal launch, mount, bookmarks, pin dir
		ui.Row().Unselectable().Style(s.Height(34), s.NoShrink(true), s.Padding(0, 8), s.Gap(5), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Show(func() bool {
				paneRev.Track()
				return pane.SourceType == "ssh"
			}, func() {
				ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Cyan), s.NoShrink(true))
			}, func() {
				ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
			})
			ui.Text(func() string {
				paneRev.Track()
				return m.dualPaneSourceLabel(pane)
			}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))

			ui.Show(func() bool {
				paneRev.Track()
				return pane.SourceType == "ssh" && !m.isDualSSHHostConnected(pane.HostID)
			}, func() {
				ui.DynamicOn(func() bool {
					paneRev.Track()
					return pane.Connecting
				}, func(connecting bool) {
					connLbl := i18n.T("t_sftp_btn_connect")
					if connecting {
						connLbl = i18n.T("t_sftp_btn_connecting")
					}
					uikit.RenderPrimaryAction(p, "conn-"+pane.Side, uikit.IconLink, connLbl, func() {
						if !pane.Connecting {
							m.connectDualSFTPHostAsync(pane, pane.HostID)
						}
					})
				})
			})

			ui.Spacer()

			ui.Show(func() bool {
				paneRev.Track()
				return pane.SourceType == "ssh" && pane.HostID != ""
			}, func() {
				m.renderSFTPTinyBtn(p, "term-"+pane.Side, uikit.IconTerminal, i18n.T("t_nav_module_terminal"), false, func() {
					m.openHostTerminal(pane.HostID)
					uikit.MarkScopedUpdate()
				})
			})
			m.renderSFTPTinyBtn(p, "mount-"+pane.Side, uikit.IconLayers, i18n.T("t_sftp_btn_mount_wb"), false, func() {
				m.mountDualPaneToWorkbench(pane)
				uikit.MarkScopedUpdate()
			})
			ui.DynamicOn(func() bool {
				m.modalRev.Track()
				return d.BookmarksOpen == pane.Side
			}, func(bmOpen bool) {
				m.renderSFTPTinyBtn(p, "bms-"+pane.Side, uikit.IconPin, i18n.T("t_sftp_btn_bookmarks"), bmOpen, func() {
					if d.BookmarksOpen == pane.Side {
						d.BookmarksOpen = ""
					} else {
						d.BookmarksOpen = pane.Side
					}
					m.modalRev.Bump()
				})
			})
			m.renderSFTPTinyBtn(p, "pin-"+pane.Side, uikit.IconPlus, i18n.T("t_sftp_btn_pin_dir"), false, func() {
				defName := path.Base(strings.TrimRight(pane.Path, "/"))
				if pane.SourceType != "ssh" {
					defName = uikit.DisplayFileName(filepath.Base(strings.TrimRight(pane.Path, `/\`)))
				}
				m.openDualModal(pane, "bookmark", nil, defName)
			})
		})

		// B. Breadcrumbs / editable path bar + Up + Refresh + Hidden + Remote Search
		ui.Row().Unselectable().Style(s.Height(33), s.NoShrink(true), s.Padding(0, 8), s.Gap(4), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			m.renderSFTPTinyBtn(p, "up-"+pane.Side, uikit.IconArrowUp, i18n.T("t_sftp_btn_up"), false, func() {
				m.loadDualSFTPPaneAsync(pane, m.dualPaneParentPath(pane))
			})

			ui.Show(func() bool {
				paneRev.Track()
				return pane.EditingPath
			}, func() {
				pathSig := ui.NewSignal(pane.PathInput)
				ui.Watch(pathSig.Get, func(v, _ string) {
					pane.PathInput = v
				})
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 6), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Align(s.Center)).Direction(ui.LeftToRight).
					Children(func() {
						ui.TextInputBase(pathSig).
							Placeholder("/home/user").
							Password(func() bool {
								paneRev.Track()
								v := pathSig.Get()
								return m.privacyMask() && m.maskPath(v) != v
							}).
							OnSubmit(paneRev.Action(func() {
								pane.EditingPath = false
								m.loadDualSFTPPaneAsync(pane, pane.PathInput)
							})).
							OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape && k.Mods == 0 {
									paneRev.Action(func() {
										pane.PathInput = pane.Path
										pane.EditingPath = false
									})()
									return true
								}
								return false
							}).
							Key("path-inp-"+pane.Side).
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
							Direction(ui.LeftToRight).
							Label(i18n.T("t_sftp_path_input_label")).
							AutoFocus()
					})
				m.renderSFTPTinyBtn(p, "path-go-"+pane.Side, uikit.IconCheck, i18n.T("t_sftp_btn_go"), true, func() {
					pane.EditingPath = false
					m.loadDualSFTPPaneAsync(pane, pane.PathInput)
					paneRev.Bump()
				})
			}, func() {
				// Breadcrumbs ScrollView stays mounted outside DynamicOn so scroll position is preserved
				ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0), s.Height(24)).Key("bc-" + pane.Side).Direction(ui.LeftToRight).Children(func() {
					ui.Row().Style(s.Height(24), s.Align(s.Center), s.Gap(2)).Direction(ui.LeftToRight).Children(func() {
						type breadcrumbKey struct {
							srcType     string
							path        string
							privacyMask bool
						}
						ui.DynamicOn(func() breadcrumbKey {
							paneRev.Track()
							return breadcrumbKey{srcType: pane.SourceType, path: pane.Path, privacyMask: m.privacyMask()}
						}, func(_ breadcrumbKey) {
							crumbs := dualPaneBreadcrumbs(pane)
							for idx, bc := range crumbs {
								bcCopy := bc
								if idx > 0 {
									ui.Text("/").Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
								}
								dispLabel := m.maskBreadcrumbLabel(bcCopy.Path, bcCopy.Label)
								b := ui.ButtonBase().Key(fmt.Sprintf("bc-%s-%d", pane.Side, idx)).Style(
									s.Height(21),
									s.Padding(0, 5),
									s.Radius(4),
									s.Hover(s.Background(p.CardHover)),
									s.Align(s.Center),
									s.Cursor(s.CursorPointer),
									s.NoShrink(true),
								).Label(uikit.DisplayFileName(m.maskPath(bcCopy.Path)))
								b.Children(func() {
									ui.Text(dispLabel).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
								})
								b.OnClick(paneRev.Action(func() {
									m.loadDualSFTPPaneAsync(pane, bcCopy.Path)
								}))
							}
						})
					})
				})
				m.renderSFTPTinyBtn(p, "path-ed-"+pane.Side, uikit.IconEdit, i18n.T("t_sftp_btn_edit_path"), false, func() {
					pane.PathInput = pane.Path
					pane.EditingPath = true
					paneRev.Bump()
				})
			})

			m.renderSFTPTinyBtn(p, "ref-"+pane.Side, uikit.IconRefresh, i18n.T("t_sftp_btn_refresh"), false, func() {
				m.loadDualSFTPPaneAsync(pane, pane.Path)
			})
			ui.DynamicOn(func() bool {
				paneRev.Track()
				return pane.ShowHidden
			}, func(showHidden bool) {
				uikit.RenderToggleChip(p, "hid-"+pane.Side, i18n.T("t_sftp_btn_hidden"), showHidden, func() {
					pane.ShowHidden = !pane.ShowHidden
					paneRev.Bump()
				})
			})
			ui.Show(func() bool {
				paneRev.Track()
				return pane.SourceType == "ssh"
			}, func() {
				ui.DynamicOn(func() bool {
					paneRev.Track()
					return pane.SearchOpen
				}, func(searchOpen bool) {
					uikit.RenderToggleChip(p, "srch-"+pane.Side, i18n.T("t_sftp_btn_remote_search"), searchOpen, func() {
						pane.SearchOpen = !pane.SearchOpen
						paneRev.Bump()
					})
				})
			})
		})

		// C. Collapsible bookmarks strip
		ui.Show(func() bool {
			m.modalRev.Track()
			return d.BookmarksOpen == pane.Side
		}, func() {
			ui.Column().Key("bm-box-"+pane.Side).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 8), s.Gap(5), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_sftp_bookmarks_title")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					m.renderMiniActionBtn(p, "bm-close-"+pane.Side, uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
						d.BookmarksOpen = ""
						m.modalRev.Bump()
					})
				})
				type bookmarksListKey struct {
					rev uint64
					n   int
				}
				ui.DynamicOn(func() bookmarksListKey {
					m.modalRev.Track()
					return bookmarksListKey{rev: d.BookmarksRev, n: len(d.Bookmarks)}
				}, func(_ bookmarksListKey) {
					if len(d.Bookmarks) == 0 {
						ui.Text(i18n.T("t_sftp_bookmarks_empty")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
						return
					}
					ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
						for _, bm := range d.Bookmarks {
							bmCopy := bm
							ui.Row().Key("bm-chip-"+pane.Side+"-"+bmCopy.ID).Style(s.Height(24), s.Padding(0, 6), s.Gap(4), s.Radius(6), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								goBtn := ui.ButtonBase().Key("bm-go-"+pane.Side+"-"+bmCopy.ID).Style(s.Height(22), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer)).Label(bmCopy.Name + " " + bmCopy.Path)
								goBtn.Children(func() {
									if bmCopy.SourceType == "ssh" {
										ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.Cyan), s.NoShrink(true))
									} else {
										ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.Accent), s.NoShrink(true))
									}
									ui.Text(bmCopy.Name).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
								})
								goBtn.OnClick(uikit.BatchAction(func() {
									m.openDualBookmark(pane, bmCopy)
								}, paneRev, &m.modalRev))
								m.renderMiniActionBtn(p, "bm-del-"+pane.Side+"-"+bmCopy.ID, uikit.IconClose, i18n.T("t_common_delete"), true, func() {
									m.deleteDualBookmark(bmCopy.ID)
								})
							})
						}
					})
				})
			})
		})

		// D. Expandable remote find / grep search bar (SSH panes only)
		ui.Show(func() bool {
			paneRev.Track()
			return pane.SourceType == "ssh" && pane.SearchOpen
		}, func() {
			m.renderSFTPDualRemoteSearchPanel(p, pane)
		})

		// E. Filter + batch actions toolbar (filter input stays mounted outside DynamicOn so typing keeps focus)
		ui.Row().Unselectable().Style(s.Padding(5, 8), s.Gap(5), s.Wrap(true), s.Align(s.Center), s.NoShrink(true), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Row().Style(s.Width(148), s.Height(24), s.Padding(0, 6), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.TextInputBase(filterSig).
					Placeholder(i18n.T("t_sftp_filter_placeholder")).
					Key("flt-"+pane.Side).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.TextColor(p.Text)).
					Label(i18n.T("t_sftp_filter_placeholder"))
			})

			type toolbarKey struct {
				srcType       string
				otherSrcType  string
				entriesRev    uint64
				filter        string
				showHidden    bool
				visibleCount  int
				selCount      int
				firstSelPath  string
				firstSelIsDir bool
				firstSelMode  uint32
			}
			ui.DynamicOn(func() toolbarKey {
				paneRev.Track()
				otherRev.Track()
				flt := filterSig.Get()
				if pane.Filter != flt {
					pane.Filter = flt
				}
				rows := cachedDualPaneRows(pane)
				selected := selectedDualEntries(pane)
				k := toolbarKey{
					srcType:      pane.SourceType,
					otherSrcType: other.SourceType,
					entriesRev:   pane.EntriesRev,
					filter:       flt,
					showHidden:   pane.ShowHidden,
					visibleCount: len(rows),
					selCount:     len(selected),
				}
				if len(selected) > 0 {
					k.firstSelPath = selected[0].Path
					k.firstSelIsDir = selected[0].IsDir
					k.firstSelMode = uint32(selected[0].Mode)
				}
				return k
			}, func(_ toolbarKey) {
				isSSH := pane.SourceType == "ssh"
				_ = cachedDualPaneRows(pane)
				entries := pane.listCache.entries
				selected := selectedDualEntries(pane)

				allSelected := len(entries) > 0 && len(selected) == len(entries)
				selAllLbl := i18n.T("t_sftp_btn_select_all")
				if allSelected {
					selAllLbl = i18n.T("t_sftp_btn_clear_sel")
				}
				m.renderSFTPTinyBtn(p, "selall-"+pane.Side, uikit.IconCheck, selAllLbl, allSelected, func() {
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
					paneRev.Bump()
				})

				m.renderSFTPTinyBtn(p, "mkdir-"+pane.Side, uikit.IconFolderPlus, i18n.T("t_sftp_btn_new_folder"), false, func() {
					m.openDualModal(pane, "mkdir", nil, "")
				})
				m.renderSFTPTinyBtn(p, "newf-"+pane.Side, uikit.IconPlus, i18n.T("t_sftp_btn_new_file"), false, func() {
					m.openDualModal(pane, "newfile", nil, "")
				})

				if len(selected) > 0 {
					xferLbl := m.dualTransferActionLabel(pane, other, len(selected))
					xferIcon := uikit.IconUpload
					if pane.SourceType == "ssh" && other.SourceType == "local" {
						xferIcon = uikit.IconDownload
					} else if pane.SourceType == "ssh" && other.SourceType == "ssh" {
						xferIcon = uikit.IconSwitch
					}
					uikit.RenderPrimaryAction(p, "xfer-"+pane.Side, xferIcon, xferLbl, func() {
						m.transferDualPaneSelection(pane, other, selected)
					})

					if len(selected) == 1 && !selected[0].IsDir {
						m.renderSFTPTinyBtn(p, "edit-"+pane.Side, uikit.IconEdit, i18n.T("t_sftp_btn_open_editor"), false, func() {
							m.openDualEntryInEditor(pane, selected[0])
							uikit.MarkScopedUpdate()
						})
					}

					if isSSH {
						paths := make([]string, 0, len(selected))
						for _, se := range selected {
							paths = append(paths, se.Path)
						}
						m.renderSFTPTinyBtn(p, "chmod-"+pane.Side, uikit.IconShield, i18n.T("t_sftp_btn_chmod"), false, func() {
							defMode := "644"
							if selected[0].Mode != 0 {
								defMode = sftpfs.FormatPOSIXOctalMode(selected[0].Mode)
							}
							m.openDualModal(pane, "chmod", paths, defMode)
						})
						m.renderSFTPTinyBtn(p, "comp-"+pane.Side, uikit.IconArchive, i18n.T("t_sftp_btn_compress"), false, func() {
							defArc := "archive.tar.gz"
							if len(selected) == 1 {
								defArc = selected[0].Name + ".tar.gz"
							}
							m.openDualModal(pane, "compress", paths, defArc)
						})
						if len(selected) == 1 && !selected[0].IsDir && isSupportedArchiveName(selected[0].Name) {
							m.renderSFTPTinyBtn(p, "extr-"+pane.Side, uikit.IconPackage, i18n.T("t_sftp_btn_extract"), false, func() {
								m.extractDualRemoteArchiveAsync(pane, selected[0])
								uikit.MarkScopedUpdate()
							})
						}
					}

					uikit.RenderDangerAction(p, "del-"+pane.Side, uikit.IconTrash, i18n.Tf("t_sftp_btn_delete_n", i18n.Args{"count": len(selected)}), func() {
						m.confirmDeleteDualEntries(pane, selected)
						uikit.MarkScopedUpdate()
					})
				}
			})
		})

		ui.Show(func() bool {
			paneRev.Track()
			return pane.ErrMsg != ""
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Background(p.WarningSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Warning), s.NoShrink(true))
				ui.Text(func() string {
					paneRev.Track()
					return pane.ErrMsg
				}).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning), s.Grow(1))
			})
		})

		// F. Sortable column headers (mounted once; sort indicator text & color bind reactively)
		ui.Row().Unselectable().Style(s.Height(25), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Box().Style(s.Width(18), s.NoShrink(true))
			m.renderSFTPSortHeader(p, pane, "name", i18n.T("t_sftp_col_name"), 0, true)
			m.renderSFTPSortHeader(p, pane, "size", i18n.T("t_sftp_col_size"), 68, false)
			ui.Text(i18n.T("t_sftp_col_perm")).Style(s.Width(48), s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true))
			m.renderSFTPSortHeader(p, pane, "mtime", i18n.T("t_sftp_col_mtime"), 92, false)
		})

		// G. Virtualized file list with OS file drag-and-drop upload on SSH panes
		dragOver := ui.NewSignal(false)
		dropArea := ui.Column().Key("drop-"+pane.Side).Style(
			s.Grow(1),
			s.MinHeight(0),
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				if dragOver.Get() && pane.SourceType == "ssh" {
					return s.Of(s.Background(p.AccentSoft), s.BorderWidth(2), s.BorderColor(p.Accent))
				}
				return s.Attr{}
			}),
		)
		dropArea.OnFileDragOver(func(over bool) {
			dragOver.Set(over && pane.SourceType == "ssh")
		})
		dropArea.OnFileDrop(func(files []string) {
			dragOver.Set(false)
			if pane.SourceType == "ssh" && len(files) > 0 && pane.HostID != "" {
				m.transferRev.Action(func() {
					m.uploadDroppedFilesToSSH(pane.HostID, firstNonEmpty(pane.Path, "~"), files)
				})()
			}
		})
		dropArea.Children(func() {
			type listPhaseKey struct {
				phase    int // 0=loading, 1=empty, 2=list
				iconPack uikit.FileIconPackID
			}
			ui.DynamicOn(func() listPhaseKey {
				paneRev.Track()
				flt := filterSig.Get()
				if pane.Filter != flt {
					pane.Filter = flt
				}
				pack := m.fileIconPack()
				if pane.Loading || pane.Connecting {
					return listPhaseKey{phase: 0, iconPack: pack}
				}
				if len(cachedDualPaneRows(pane)) == 0 {
					return listPhaseKey{phase: 1, iconPack: pack}
				}
				return listPhaseKey{phase: 2, iconPack: pack}
			}, func(k listPhaseKey) {
				switch k.phase {
				case 0:
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
						ui.Text(i18n.T("t_ssh_sftp_loading")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
					})
					return
				case 1:
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(20)).Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_ssh_sftp_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
					})
					return
				}

				iconPack := k.iconPack
				ui.List(
					func() []sftpDualCachedRow {
						paneRev.Track()
						flt := filterSig.Get()
						if pane.Filter != flt {
							pane.Filter = flt
						}
						return cachedDualPaneRows(pane)
					},
					func(cr sftpDualCachedRow) string { return cr.Entry.Path },
					func(cr sftpDualCachedRow, _ ui.ListRow) {
						e := cr.Entry
						dispName := cr.DispName
						isChecked := func() bool {
							paneRev.Track()
							return pane.Selected[e.Path]
						}
						toggleSelect := func() {
							if pane.Selected == nil {
								pane.Selected = map[string]bool{}
							}
							if pane.Selected[e.Path] {
								delete(pane.Selected, e.Path)
							} else {
								pane.Selected[e.Path] = true
							}
							paneRev.Bump()
						}

						ui.Row().Key("srow-"+pane.Side+"-"+e.Path).Style(
							s.Width(s.Fill),
							s.Height(28),
							s.Padding(0, 6),
							s.Gap(6),
							s.Radius(6),
							s.BorderWidth(1),
							s.Align(s.Center),
							s.Dynamic(func() s.Attr {
								if isChecked() {
									return s.Of(s.Background(p.CardSelected), s.BorderColor(p.AccentBorder))
								}
								return s.Of(s.Background(s.Transparent), s.BorderColor(s.Transparent))
							}),
						).Children(func() {
							m.renderCheckbox(p, "schk-"+pane.Side+"-"+e.Path, isChecked, dispName, toggleSelect)

							btn := ui.ButtonBase().Key("sbtn-"+pane.Side+"-"+e.Path).Style(
								s.Grow(1),
								s.MinWidth(0),
								s.Height(26),
								s.Radius(5),
								s.Hover(s.Background(p.CardHover)),
								s.Justify(s.Start),
								s.Align(s.Center),
								s.Gap(6),
								s.Cursor(s.CursorPointer),
							).Label(dispName)
							btn.Children(func() {
								if e.IsDir {
									uikit.RenderFolderIcon(p, iconPack, dispName, false, false, 14.5)
								} else {
									uikit.RenderFileIcon(p, iconPack, dispName, 14.5)
								}
								ui.Text(dispName).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(cr.SizeTxt).Style(s.Width(68), s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
								ui.Text(cr.PermTxt).Style(s.Width(48), s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
								ui.Text(cr.MtimeTxt).Style(s.Width(92), s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
							})
							btn.OnPointer(func(ev ui.PointerEvent) {
								if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
									paneRev.Action(func() {
										if e.IsDir {
											m.loadDualSFTPPaneAsync(pane, e.Path)
										} else {
											m.openDualEntryInEditor(pane, e)
										}
									})()
								}
							})
							btn.OnClick(paneRev.Action(toggleSelect))
							btn.ContextMenu(func(menu *ui.Menu) {
								isSSHNow := pane.SourceType == "ssh"
								if e.IsDir {
									menu.Item(i18n.T("t_ssh_sftp_menu_open_dir")).OnClick(paneRev.Action(func() {
										m.loadDualSFTPPaneAsync(pane, e.Path)
									}))
								} else {
									menu.Item(i18n.T("t_sftp_btn_open_editor")).OnClick(func() {
										m.openDualEntryInEditor(pane, e)
									})
									if isSSHNow {
										menu.Item(i18n.T("t_ssh_sftp_menu_ext_edit")).OnClick(func() {
											m.OpenRemoteFileExternalEditor(pane.HostID, e.Path, "")
										})
									}
								}
								menu.Item(m.dualTransferActionLabel(pane, other, 1)).OnClick(func() {
									m.transferDualPaneSelection(pane, other, []sftpfs.Entry{e})
								})
								menu.Separator()
								menu.Item(i18n.T("t_ssh_sftp_menu_rename")).OnClick(func() {
									m.openDualModal(pane, "rename", []string{e.Path}, e.Name)
								})
								if isSSHNow {
									menu.Item(i18n.T("t_sftp_btn_chmod")).OnClick(func() {
										defMode := "644"
										if e.Mode != 0 {
											defMode = sftpfs.FormatPOSIXOctalMode(e.Mode)
										}
										m.openDualModal(pane, "chmod", []string{e.Path}, defMode)
									})
									menu.Item(i18n.T("t_sftp_btn_compress")).OnClick(func() {
										m.openDualModal(pane, "compress", []string{e.Path}, e.Name+".tar.gz")
									})
									if !e.IsDir && isSupportedArchiveName(e.Name) {
										menu.Item(i18n.T("t_sftp_btn_extract")).OnClick(func() {
											m.extractDualRemoteArchiveAsync(pane, e)
										})
									}
								}
								menu.Item(i18n.T("t_sftp_menu_copy_path")).OnClick(func() {
									m.copyTextToClipboard(e.Name, e.Path)
								})
								menu.Separator()
								menu.Item(i18n.T("t_common_delete")).OnClick(func() {
									m.confirmDeleteDualEntries(pane, []sftpfs.Entry{e})
								})
							})
						})
					},
				).RowHeight(28).Key("list-"+pane.Side).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(4, 6, 8, 6), s.Gap(2))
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

func (m *Module) renderSFTPSortHeader(p uikit.Palette, pane *sftpDualPaneState, field, label string, width float32, grow bool) {
	paneRev := m.paneRev(pane)
	sizeAttr := s.Of(s.Width(width), s.NoShrink(true))
	if grow {
		sizeAttr = s.Of(s.Grow(1), s.MinWidth(0))
	}
	btn := ui.ButtonBase().Key("sort-"+pane.Side+"-"+field).Style(s.Height(20), sizeAttr, s.Justify(s.Start), s.Align(s.Center), s.Cursor(s.CursorPointer)).Label(label)
	btn.Children(func() {
		ui.Text(func() string {
			paneRev.Track()
			if pane.SortBy != field {
				return label
			}
			if pane.SortDesc {
				return label + " v"
			}
			return label + " ^"
		}).Style(
			s.FontSize(p.FS(10)),
			s.FontWeight(s.Weight(p.FW(700))),
			s.TextColor(func() s.Color {
				paneRev.Track()
				if pane.SortBy == field {
					return p.Accent
				}
				return p.TextMuted
			}),
			s.SingleLine(true),
		)
	})
	btn.OnClick(paneRev.Action(func() {
		if pane.SortBy == field {
			pane.SortDesc = !pane.SortDesc
		} else {
			pane.SortBy = field
			pane.SortDesc = false
		}
	}))
}

func (m *Module) renderSFTPDualRemoteSearchPanel(p uikit.Palette, pane *sftpDualPaneState) {
	paneRev := m.paneRev(pane)
	searchSig := ui.NewSignal(pane.SearchQuery)
	ui.Watch(searchSig.Get, func(v, _ string) {
		if pane.SearchQuery != v {
			pane.SearchQuery = v
		}
	})
	ui.Watch(func() string {
		paneRev.Track()
		return pane.SearchQuery
	}, func(v, _ string) {
		if searchSig.Peek() != v {
			searchSig.Set(v)
		}
	})

	ui.Column().Key("rsrch-"+pane.Side).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 8), s.Gap(5), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(func() bool {
				paneRev.Track()
				return pane.SearchContent
			}, func(searchContent bool) {
				uikit.RenderToggleChip(p, "rs-fn-"+pane.Side, i18n.T("t_sftp_search_mode_name"), !searchContent, func() {
					pane.SearchContent = false
					paneRev.Bump()
				})
				uikit.RenderToggleChip(p, "rs-ct-"+pane.Side, i18n.T("t_sftp_search_mode_content"), searchContent, func() {
					pane.SearchContent = true
					paneRev.Bump()
				})
			})

			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 7), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.TextInputBase(searchSig).
					Placeholder(i18n.T("t_sftp_search_placeholder")).
					OnSubmit(paneRev.Action(func() {
						m.runDualRemoteSearchAsync(pane)
					})).
					Key("rs-q-"+pane.Side).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text)).
					Direction(ui.LeftToRight).
					Label(i18n.T("t_sftp_btn_remote_search"))
			})
			uikit.RenderPrimaryAction(p, "rs-go-"+pane.Side, uikit.IconSearch, i18n.T("t_sftp_btn_search_go"), func() {
				m.runDualRemoteSearchAsync(pane)
			})
			m.renderMiniActionBtn(p, "rs-close-"+pane.Side, uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
				pane.SearchOpen = false
				paneRev.Bump()
			})
		})

		ui.Show(func() bool {
			paneRev.Track()
			return pane.SearchLoading
		}, func() {
			ui.Text(i18n.T("t_sftp_search_running")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Show(func() bool {
			paneRev.Track()
			return !pane.SearchLoading && pane.SearchErr != ""
		}, func() {
			ui.Text(func() string {
				paneRev.Track()
				return pane.SearchErr
			}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger))
		})

		// Search hits ScrollView stays mounted outside DynamicOn to preserve scroll position
		ui.Show(func() bool {
			paneRev.Track()
			return !pane.SearchLoading && pane.SearchErr == "" && len(pane.SearchHits) > 0
		}, func() {
			ui.ScrollView().Key("rs-hits-"+pane.Side).Style(s.Width(s.Fill), s.MaxHeight(110), s.Background(p.CodeBg), s.Radius(6)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 6), s.Gap(2)).Children(func() {
					type remoteSearchHitsKey struct {
						seq       uint64
						n         int
						firstPath string
					}
					ui.DynamicOn(func() remoteSearchHitsKey {
						paneRev.Track()
						k := remoteSearchHitsKey{seq: pane.SearchSeq, n: len(pane.SearchHits)}
						if len(pane.SearchHits) > 0 {
							k.firstPath = pane.SearchHits[0].Path
						}
						return k
					}, func(_ remoteSearchHitsKey) {
						for idx, hit := range pane.SearchHits {
							hCopy := hit
							row := ui.ButtonBase().Key(fmt.Sprintf("rsh-%s-%d", pane.Side, idx)).Style(
								s.Width(s.Fill),
								s.Height(22),
								s.Padding(0, 6),
								s.Radius(4),
								s.Hover(s.Background(p.CardHover)),
								s.Justify(s.Start),
								s.Align(s.Center),
								s.Gap(6),
								s.Cursor(s.CursorPointer),
							).Label(hCopy.Path)
							row.Children(func() {
								if hCopy.IsDir {
									ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
								} else {
									ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextSecondary), s.NoShrink(true))
								}
								ui.Text(hCopy.Path).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
								if hCopy.Line > 0 {
									ui.Textf(":%d", hCopy.Line).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
								}
								if hCopy.Snippet != "" {
									ui.Text(hCopy.Snippet).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
								}
							})
							row.OnClick(paneRev.Action(func() {
								if hCopy.IsDir {
									m.loadDualSFTPPaneAsync(pane, hCopy.Path)
								} else {
									m.openRemoteFileInEditor(pane.HostID, hCopy.Path)
								}
							}))
						}
					})
				})
			})
		})
	})
}

func (m *Module) findExtEditSessionByID(id string) (sftpfs.ExternalEditSession, bool) {
	if m.dual == nil {
		return sftpfs.ExternalEditSession{}, false
	}
	for _, sess := range m.dual.ExtEditSessions {
		if sess.ID == id {
			return sess, true
		}
	}
	return sftpfs.ExternalEditSession{}, false
}

func (m *Module) renderExtEditSessionsBar(p uikit.Palette) {
	d := m.ensureState()
	ui.Row().Key("sftp-extedit-bar").Unselectable().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(5, 12), s.Gap(6), s.Wrap(true), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(func() string {
			m.transferRev.Track()
			return i18n.Tf("t_ssh_extedit_active_title", i18n.Args{"count": len(d.ExtEditSessions)})
		}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))

		ui.DynamicOn(func() string {
			m.transferRev.Track()
			var b strings.Builder
			for i, sess := range d.ExtEditSessions {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(sess.ID)
			}
			return b.String()
		}, func(_ string) {
			for _, sess := range d.ExtEditSessions {
				sCopy := sess
				ui.Row().Key("extsess-"+sCopy.ID).Style(s.Height(24), s.Padding(0, 7), s.Gap(5), s.Radius(6), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(path.Base(sCopy.RemotePath)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
					ui.Box().Style(s.Padding(2, 7), s.Radius(99), s.Background(p.AccentSoft), s.NoShrink(true)).Children(func() {
						ui.Text(func() string {
							m.transferRev.Track()
							cnt := sCopy.SyncCount
							if cur, ok := m.findExtEditSessionByID(sCopy.ID); ok {
								cnt = cur.SyncCount
							}
							return i18n.Tf("t_ssh_extedit_sync_count", i18n.Args{"count": cnt})
						}).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
					})
					m.renderSFTPTinyBtn(p, "extstop-"+sCopy.ID, uikit.IconStop, i18n.T("t_ssh_extedit_stop_btn"), false, func() {
						m.stopExtEditSessionAsync(sCopy.ID)
					})
				})
			}
		})
	})
}

func (m *Module) findTransferByID(id string) (sftpfs.TransferItem, bool) {
	if m.isDemo() {
		for _, it := range m.ensureState().DemoTransfers {
			if it.ID == id {
				return it, true
			}
		}
		return sftpfs.TransferItem{}, false
	}
	if m.xferQueue == nil {
		return sftpfs.TransferItem{}, false
	}
	m.xferSnapMu.RLock()
	item, ok := m.xferSnapByID[id]
	m.xferSnapMu.RUnlock()
	return item, ok
}

func (m *Module) failedTransferCount() int {
	if m.isDemo() {
		cnt := 0
		for _, it := range m.ensureState().DemoTransfers {
			if it.State == sftpfs.StateFailed || it.State == sftpfs.StateCanceled {
				cnt++
			}
		}
		return cnt
	}
	if m.xferQueue == nil {
		return 0
	}
	m.xferSnapMu.RLock()
	defer m.xferSnapMu.RUnlock()
	return m.xferFailedCnt
}

func (m *Module) renderSFTPDualTransferQueue(p uikit.Palette) {
	d := m.ensureState()

	ui.Column().Key("sftp-dual-queue").Style(s.Height(196), s.NoShrink(true), s.Width(s.Fill), s.Background(p.Drawer), s.BorderColor(p.BorderStrong), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		// Queue header: conflict policy, resume, pack small files, retry all, clear finished
		ui.Row().Unselectable().Style(s.Padding(6, 12), s.Gap(6), s.Wrap(true), s.Align(s.Center), s.NoShrink(true), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(uikit.IconSwitch).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(func() string {
				m.transferRev.Track()
				return i18n.Tf("t_sftp_queue_header", i18n.Args{"count": len(m.dualTransferOrder())})
			}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))

			ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.Divider), s.NoShrink(true))

			ui.Text(i18n.T("t_sftp_conflict_policy_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true))
			policies := []struct {
				val   sftpfs.ConflictPolicy
				label string
			}{
				{sftpfs.ConflictOverwrite, i18n.T("t_sftp_policy_overwrite")},
				{sftpfs.ConflictSkip, i18n.T("t_sftp_policy_skip")},
				{sftpfs.ConflictRename, i18n.T("t_sftp_policy_rename")},
				{sftpfs.ConflictOverwriteNewer, i18n.T("t_sftp_policy_newer")},
			}
			ui.DynamicOn(func() sftpfs.ConflictPolicy {
				m.transferRev.Track()
				return d.ConflictPolicy
			}, func(activePol sftpfs.ConflictPolicy) {
				for _, pol := range policies {
					polCopy := pol
					uikit.RenderToggleChip(p, "pol-"+string(polCopy.val), polCopy.label, activePol == polCopy.val, func() {
						d.ConflictPolicy = polCopy.val
						m.currentDualTransferOptions()
						m.transferRev.Bump()
					})
				}
			})

			ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.Divider), s.NoShrink(true))

			ui.DynamicOn(func() [3]bool {
				m.transferRev.Track()
				return [3]bool{d.ResumeEnabled, d.PackSmallFiles, d.VerifySHA256}
			}, func(opts [3]bool) {
				uikit.RenderToggleChip(p, "opt-resume", i18n.T("t_sftp_opt_resume"), opts[0], func() {
					d.ResumeEnabled = !d.ResumeEnabled
					m.currentDualTransferOptions()
					m.transferRev.Bump()
				})
				uikit.RenderToggleChip(p, "opt-pack", i18n.T("t_sftp_opt_pack_small"), opts[1], func() {
					d.PackSmallFiles = !d.PackSmallFiles
					m.currentDualTransferOptions()
					m.transferRev.Bump()
				})
				uikit.RenderToggleChip(p, "opt-sha256", i18n.T("t_sftp_opt_verify_sha256"), opts[2], func() {
					d.VerifySHA256 = !d.VerifySHA256
					m.currentDualTransferOptions()
					m.transferRev.Bump()
				})
			})

			ui.Spacer()

			ui.DynamicOn(func() int {
				m.transferRev.Track()
				return m.failedTransferCount()
			}, func(failedCnt int) {
				if failedCnt > 0 {
					m.renderSFTPTinyBtn(p, "q-retry-all", uikit.IconRefresh, i18n.Tf("t_sftp_btn_retry_all_n", i18n.Args{"count": failedCnt}), true, func() {
						m.retryAllFailedDualTransfers()
					})
				} else {
					m.renderSFTPTinyBtn(p, "q-retry-all", uikit.IconRefresh, i18n.T("t_sftp_btn_retry_all"), false, func() {
						m.retryAllFailedDualTransfers()
					})
				}
			})
			m.renderSFTPTinyBtn(p, "q-clear", uikit.IconTrash, i18n.T("t_sftp_btn_clear_finished"), false, func() {
				m.clearFinishedDualTransfers()
			})
			m.renderMiniActionBtn(p, "q-collapse", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
				d.QueueOpen = false
				m.transferRev.Bump()
			})
		})

		ui.Show(func() bool {
			m.transferRev.Track()
			return len(m.dualTransferOrder()) == 0
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
				ui.Text(i18n.T("t_sftp_queue_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			})
		}, func() {
			order := func() []sftpfs.TransferItem {
				if m.isDemo() {
					m.transferRev.Track()
				} else {
					m.xferOrderRev.Get()
				}
				return m.dualTransferOrder()
			}
			ui.Show(func() bool { return len(order()) > 60 }, func() {
				ui.List(order,
					func(it sftpfs.TransferItem) string { return it.ID },
					func(it sftpfs.TransferItem, _ ui.ListRow) { m.renderTransferQueueRow(p, it) },
				).RowHeight(34).Key("sftp-q-list").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(6, 12), s.Gap(5))
			}, func() {
				ui.ScrollView().Key("sftp-q-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(6, 12), s.Gap(5)).Children(func() {
						ui.DynamicOn(func() string {
							var ids strings.Builder
							for _, it := range order() {
								ids.WriteString(it.ID)
								ids.WriteByte(',')
							}
							return ids.String()
						}, func(_ string) {
							for _, it := range m.dualTransferOrder() {
								m.renderTransferQueueRow(p, it)
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderTransferQueueRow(p uikit.Palette, initial sftpfs.TransferItem) {
	itemID := initial.ID
	currentItem := func() sftpfs.TransferItem {
		m.transferRev.Track()
		if cur, ok := m.findTransferByID(itemID); ok {
			return cur
		}
		return initial
	}

	ui.Row().Key("qx-"+itemID).Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Gap(8), s.Radius(7), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
		dirBg, dirFg, dirTxt := p.AccentSoft, p.Accent, i18n.T("t_sftp_dir_upload")
		switch initial.Direction {
		case sftpfs.DirectionDownload:
			dirBg, dirFg, dirTxt = p.CyanSoft, p.Cyan, i18n.T("t_sftp_dir_download")
		case sftpfs.DirectionRemoteCopy:
			dirBg, dirFg, dirTxt = p.PurpleSoft, p.Purple, i18n.T("t_sftp_dir_remote_copy")
		}
		uikit.RenderBadge(p, dirBg, dirFg, dirTxt)

		ui.Column().Style(s.Width(220), s.NoShrink(true), s.Gap(1)).Children(func() {
			ui.Text(uikit.DisplayFileName(initial.FileName)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Text(func() string {
				m.transferRev.Track()
				if initial.Direction == sftpfs.DirectionRemoteCopy {
					return initial.HostName + " -> " + initial.DstHostName
				}
				return initial.HostName + ":" + m.maskPath(initial.RemotePath)
			}).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(100), s.Gap(3)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(5), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
				ui.Box().Style(
					s.Width(func() s.Length {
						return s.Percent(currentItem().Progress() * 100)
					}),
					s.Height(s.Fill),
					s.Radius(99),
					s.Background(func() s.Color {
						switch currentItem().State {
						case sftpfs.StateCompleted:
							return p.Success
						case sftpfs.StateFailed:
							return p.Danger
						case sftpfs.StateCanceled:
							return p.Warning
						default:
							return p.Accent
						}
					}),
				)
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
				ui.Text(func() string {
					it := currentItem()
					return fmt.Sprintf("%.0f%% · %s / %s", it.Progress()*100, formatCompactBytes(it.DoneBytes), formatCompactBytes(it.TotalBytes))
				}).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))

				ui.Show(func() bool {
					it := currentItem()
					return it.SpeedBPS > 0 && it.State == sftpfs.StateRunning
				}, func() {
					ui.Text(func() string {
						return formatCompactBytes(currentItem().SpeedBPS) + "/s"
					}).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true))
				})

				ui.Show(func() bool {
					return currentItem().TransportMode == "scp"
				}, func() {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "SCP")
				})

				ui.DynamicOn(func() string {
					return currentItem().IntegrityStatus
				}, func(ist string) {
					if ist == sftpfs.IntegrityVerified {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, "SHA-256 ✓")
					} else if ist == sftpfs.IntegritySizeOnly {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sftp_integrity_size_only"))
					}
				})

				ui.Show(func() bool {
					return currentItem().Error != ""
				}, func() {
					ui.Text(func() string {
						return uikit.TruncateText(m.maskFreeText(currentItem().Error), 46)
					}).Style(s.FontSize(p.FS(9.5)), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
				})
			})
		})

		ui.Box().Style(
			s.Padding(2, 7), s.Radius(99), s.NoShrink(true),
			s.Background(func() s.Color {
				switch currentItem().State {
				case sftpfs.StateRunning:
					return p.AccentSoft
				case sftpfs.StateCompleted:
					return p.SuccessSoft
				case sftpfs.StateFailed:
					return p.DangerSoft
				case sftpfs.StateCanceled:
					return p.WarningSoft
				default:
					return p.SurfaceSub
				}
			}),
		).Children(func() {
			ui.Text(func() string {
				switch currentItem().State {
				case sftpfs.StateRunning:
					return i18n.T("t_sftp_state_running")
				case sftpfs.StateCompleted:
					return i18n.T("t_sftp_state_done")
				case sftpfs.StateFailed:
					return i18n.T("t_sftp_state_failed")
				case sftpfs.StateCanceled:
					return i18n.T("t_sftp_state_canceled")
				default:
					return i18n.T("t_sftp_state_queued")
				}
			}).Style(
				s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.SingleLine(true),
				s.TextColor(func() s.Color {
					switch currentItem().State {
					case sftpfs.StateRunning:
						return p.Accent
					case sftpfs.StateCompleted:
						return p.Success
					case sftpfs.StateFailed:
						return p.Danger
					case sftpfs.StateCanceled:
						return p.Warning
					default:
						return p.TextMuted
					}
				}),
			)
		})

		ui.DynamicOn(func() sftpfs.TransferState {
			return currentItem().State
		}, func(st sftpfs.TransferState) {
			if st == sftpfs.StateQueued || st == sftpfs.StateRunning {
				m.renderSFTPTinyBtn(p, "q-can-"+itemID, uikit.IconStop, i18n.T("t_common_cancel"), false, func() {
					m.cancelDualTransfer(itemID)
				})
			} else if st == sftpfs.StateFailed || st == sftpfs.StateCanceled {
				m.renderSFTPTinyBtn(p, "q-ret-"+itemID, uikit.IconRefresh, i18n.T("t_sftp_btn_retry"), true, func() {
					m.retryDualTransfer(itemID)
				})
			}
		})
	})
}

// --- Local compact widget helpers ---

func (m *Module) renderSFTPTinyBtn(p uikit.Palette, key string, icon *ui.SVG, label string, accent bool, onClick func()) {
	bg, border := p.Card, p.Border
	hoverBg, hoverBorder := p.CardHover, p.BorderStrong
	fg := p.TextSecondary
	if accent {
		bg, border = p.AccentSoft, p.AccentBorder
		hoverBg, hoverBorder = p.AccentSoft, p.AccentBorder
		fg = p.Accent
	}
	btn := ui.ButtonBase().Key("st-"+key).Style(
		s.Height(24),
		s.Padding(0, 7),
		s.Radius(6),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(border),
		s.Hover(s.Background(hoverBg), s.BorderColor(hoverBorder)),
		s.Align(s.Center),
		s.Gap(4),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(fg), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) renderMiniActionBtn(p uikit.Palette, key string, icon *ui.SVG, tip string, danger bool, onClick func()) {
	hoverBg := p.AccentSoft
	hoverCol := p.Accent
	if danger {
		hoverBg = p.DangerSoft
		hoverCol = p.Danger
	}
	btn := ui.ButtonBase().Key("ma-"+key).Style(
		uikit.SizeAttr(20, 20),
		s.Radius(5),
		s.TextColor(p.TextMuted),
		s.Hover(s.Background(hoverBg), s.TextColor(hoverCol)),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	).Label(tip)
	btn.Children(func() {
		ui.Icon(icon).Style(uikit.SizeAttr(11, 11))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) renderCheckbox(p uikit.Palette, key string, checked func() bool, label string, onClick func()) {
	box := ui.ButtonBase().Key(key).Style(
		uikit.SizeAttr(16, 16),
		s.Radius(4),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			if checked() {
				return s.Of(s.Background(p.Accent), s.BorderWidth(1), s.BorderColor(p.Accent))
			}
			return s.Of(s.Background(p.Card), s.BorderWidth(1.5), s.BorderColor(p.BorderStrong))
		}),
		s.Hover(s.BorderColor(p.Accent)),
	).Label(label)
	box.Children(func() {
		ui.Show(checked, func() {
			ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10, 10), s.TextColor(s.Hex("#FFFFFF")))
		})
	})
	if onClick != nil {
		box.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) renderLTRInputSignal(p uikit.Palette, key string, val *ui.Signal[string], placeholder, a11yLabel string, password bool, onSubmit func()) {
	box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center)).Direction(ui.LeftToRight)
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp := ui.TextInputBase(val).Placeholder(placeholder).Password(password)
		if onSubmit != nil {
			inp.OnSubmit(uikit.Action(onSubmit))
		}
		inp.Key(key).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.FontSize(p.FS(12.5)),
			s.Font(p.Mono()),
			s.FontWeight(s.Weight(p.MonoWeight())),
			s.TextColor(p.Text),
		).Direction(ui.LeftToRight).Label(a11yLabel)
	})
}
