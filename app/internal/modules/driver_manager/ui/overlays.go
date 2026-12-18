package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/windrv"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type drvDetailKey struct {
	rev       uint64
	kind      string
	id        string
	fileCnt   int
	protected bool
	busy      bool
	locale    string
}

type drvDeleteKey struct {
	rev        uint64
	open       bool
	targetCnt  int
	totalBytes int64
	hasInUse   bool
	backup     bool
	rp         bool
	uninstall  bool
	running    bool
	errMsg     string
	locale     string
}

type drvRestoreKey struct {
	rev      uint64
	open     bool
	pkgCnt   int
	selSig   uint64
	rp       bool
	running  bool
	errMsg   string
	locale   string
}

func (m *Module) renderDetailDrawer(p uikit.Palette) {
	ui.Show(func() bool { m.detailRev.Track(); return m.ws.DetailOpen }, func() {
		ui.Overlay(func() {
			back := ui.Box().Key("drv-det-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(34)).Style(uikit.BackdropMotion)
			back.OnClick(m.detailRev.Action(func() {
				m.ws.DetailOpen = false
			}))

			motion := uikit.DrawerMotion
			if m.host != nil && m.host.IsRTL() {
				motion = uikit.DrawerMotionRTL
			}

			panel := ui.Column().Key("drv-det-panel").Selectable().Style(
				s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.InsetEnd(0), s.Width(460), s.ZIndex(35),
				s.Background(p.Card), s.BorderColor(p.Border), s.BorderWidth(s.Pad(0, 0, 0, 1).Logical()),
				s.Shadow(s.BoxShadow{X: -6, Y: 0, Blur: 20, Spread: 0, Color: p.ShadowCard}),
				motion,
			)
				panel.Children(func() {
					// 抽屉标题栏（持久挂载，标题文字响应 detailRev）
					ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.BorderColor(p.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconDriver).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(func() string {
							m.detailRev.Track()
							if m.ws.DetailKind == "package" {
								return m.ws.DetailPackage.OriginalName
							}
							return m.ws.DetailDevice.DisplayName()
						}).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "drv-det-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							m.ws.DetailOpen = false
							m.detailRev.Bump()
						})
					})

					// 详情滚动区（ScrollView 挂载在 DynamicOn 外部，永不随异步文件列表加载重置滚动）
					ui.ScrollView().Key("drv-det-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							ui.DynamicOn(func() drvDetailKey {
								m.detailRev.Track()
								m.headerRev.Track()
								id := m.ws.DetailDevice.InstanceID
								if m.ws.DetailKind == "package" {
									id = m.ws.DetailPackage.PublishedName
								}
								return drvDetailKey{
									rev:       m.detailRev.Peek(),
									kind:      m.ws.DetailKind,
									id:        id,
									fileCnt:   len(m.ws.DetailPackageFile),
									protected: m.ws.DetailPackage.Protected,
									busy:      m.ws.ActionBusy,
									locale:    i18n.Active(),
								}
							}, func(dk drvDetailKey) {
								if dk.kind == "device" {
									m.renderDeviceDetailBody(p, m.ws.DetailDevice)
								} else {
									m.renderPackageDetailBody(p, m.ws.DetailPackage)
								}
							})
						})
					})
				})
		})
	})
}

func (m *Module) renderDeviceDetailBody(p uikit.Palette, dev windrv.DeviceInfo) {
	renderKV := func(label, val string) {
		if strings.TrimSpace(val) == "" {
			return
		}

		ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Padding(6, 9), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {

			ui.Text(label).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))

			ui.Text(val).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text)).Direction(ui.LeftToRight)
		})
	}
	renderKV(i18n.T("t_driver_field_instance_id"), dev.InstanceID)
	renderKV(i18n.T("t_driver_field_manufacturer"), dev.Manufacturer)
	renderKV(i18n.T("t_driver_field_provider"), dev.Provider)
	renderKV(i18n.T("t_driver_field_version"), formatVersionMeta(dev.DriverVersion, dev.FriendlyVer))
	if !dev.DriverDate.IsZero() {
		renderKV(i18n.T("t_driver_field_date"), dev.DriverDate.Format("2006-01-02"))
	}
	renderKV(i18n.T("t_driver_field_inf"), dev.DriverInf)
	if len(dev.ExtendedInfs) > 0 {
		renderKV(i18n.T("t_driver_field_ext_infs"), strings.Join(dev.ExtendedInfs, ", "))
	}
	if dev.HWMatch != nil {
		if dev.HWMatch.VendorName != "" {
			renderKV(i18n.T("t_driver_field_pci_vendor"), fmt.Sprintf("%s (%s:%s)", dev.HWMatch.VendorName, dev.HWMatch.VendorID, dev.HWMatch.DeviceID))
		}
		if dev.HWMatch.SubVendorName != "" {
			renderKV(i18n.T("t_driver_field_subvendor"), fmt.Sprintf("%s (%s:%s)", dev.HWMatch.SubVendorName, dev.HWMatch.SubVendorID, dev.HWMatch.SubDeviceID))
		}
	}
	if len(dev.HardwareIDs) > 0 {
		renderKV(i18n.T("t_driver_field_hwids"), strings.Join(dev.HardwareIDs, "\n"))
	}

	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Padding(6, 0, 0, 0)).Children(func() {
		if dev.Present {
			uikit.RenderPillButton(p, "det-prop", uikit.IconSettings, i18n.T("t_driver_btn_properties"), false, func() {
				_ = windrv.OpenNativeDeviceProperties(dev.InstanceID)
			})

			uikit.RenderPillButton(p, "det-rb", uikit.IconHistory, i18n.T("t_driver_btn_rollback"), false, func() {
				m.RequestRollbackDevice(dev)
			})

			if dev.ProblemCode == 22 {
				uikit.RenderPrimaryAction(p, "det-en", uikit.IconPlay, i18n.T("t_driver_btn_enable_device"), func() {
					m.RequestToggleDevice(dev, true)
				})

			} else {
				uikit.RenderDangerAction(p, "det-dis", uikit.IconStop, i18n.T("t_driver_btn_disable_device"), func() {
					m.RequestToggleDevice(dev, false)
				})

			}
		}
		if dev.HWMatch != nil && dev.HWMatch.OfficialSupport != nil {
			uikit.RenderPillButton(p, "det-web", uikit.IconExternalLink, i18n.T("t_driver_btn_vendor_site"), false, func() {
				m.openURL(dev.HWMatch.OfficialSupport.URL)
			})

		}
	})
}

func (m *Module) renderPackageDetailBody(p uikit.Palette, pkg windrv.DriverPackage) {
	renderKV := func(label, val string) {
		if strings.TrimSpace(val) == "" {
			return
		}

		ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Padding(6, 9), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {

			ui.Text(label).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))

			ui.Text(val).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text)).Direction(ui.LeftToRight)
		})
	}
	renderKV(i18n.T("t_driver_field_published"), pkg.PublishedName)
	renderKV(i18n.T("t_driver_field_provider"), pkg.Provider)
	renderKV(i18n.T("t_driver_field_version"), pkg.Version.String())
	renderKV(i18n.T("t_driver_field_signer"), pkg.SignerLabel+" · "+pkg.SignerName)
	renderKV(i18n.T("t_driver_field_folder"), pkg.StoreFolder)
	if pkg.SupersededBy != "" {
		renderKV(i18n.T("t_driver_field_superseded_by"), pkg.SupersededBy)
	}
	if len(pkg.Devices) > 0 {
		var lines []string
		for _, d := range pkg.Devices {
			tag := ""
			if d.IsExtension {
				tag = " [Ext]"
			}
			lines = append(lines, d.Name+tag)
		}
		renderKV(i18n.T("t_driver_field_bound_devices"), strings.Join(lines, "\n"))
	}
	if len(m.ws.DetailPackageFile) > 0 {
		maxShow := min(40, len(m.ws.DetailPackageFile))
		renderKV(i18n.Tf("t_driver_field_files", i18n.Args{"count": len(m.ws.DetailPackageFile)}), strings.Join(m.ws.DetailPackageFile[:maxShow], "\n"))
	}

	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Padding(6, 0, 0, 0)).Children(func() {
		uikit.RenderPillButton(p, "det-open-dir", uikit.IconFolder, i18n.T("t_driver_btn_open_folder"), false, func() {
			m.openPath(pkg.StoreFolder)
		})

		if m.host != nil && pkg.StoreFolder != "" {
			uikit.RenderPillButton(p, "det-disk", uikit.IconDisk, i18n.T("t_driver_btn_open_disklens"), false, func() {
				m.ws.DetailOpen = false
				m.detailRev.Bump()
				m.host.Navigate(host.ModuleDisk, pkg.StoreFolder)
			})
		}
		uikit.RenderPillButton(p, "det-bk-one", uikit.IconArchive, i18n.T("t_driver_btn_export_one"), m.ws.ActionBusy, func() {
			m.BackupPackagesAsync([]windrv.DriverPackage{pkg})
		})

	})
}

func (m *Module) renderDeleteModal(p uikit.Palette) {
	ui.Show(func() bool { m.modalRev.Track(); return m.ws.DeleteModal.Open }, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("driver.delete_modal", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("drv-del-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(42)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 42)

			ui.Column().Key("drv-del-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(43), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("drv-del-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(520, 48) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_driver_del_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
						dm := &m.ws.DeleteModal
						delKey := func() drvDeleteKey {
							m.modalRev.Track()
							return drvDeleteKey{
								rev:        m.modalRev.Peek(),
								open:       dm.Open,
								targetCnt:  len(dm.Targets),
								totalBytes: dm.TotalBytes,
								hasInUse:   dm.HasInUse,
								backup:     dm.BackupBeforeDelete,
								rp:         dm.CreateRestorePoint,
								uninstall:  dm.UninstallDevices,
								running:    dm.Running,
								errMsg:     dm.Error,
								locale:     i18n.Active(),
							}
						}

						// 头部持久挂载
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderColor(p.Danger.Alpha(0.30)), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))
							ui.Text(func() string {
								m.modalRev.Track()
								return i18n.Tf("t_driver_del_modal_header", i18n.Args{"count": len(dm.Targets), "size": formatBytesGB(dm.TotalBytes)})
							}).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							uikit.RenderIconButton(p, "drv-del-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								if !dm.Running {
									dm.Open = false
									m.modalRev.Bump()
								}
							})
						})

						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							ui.Text(i18n.T("t_driver_del_modal_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

							// 待删目标列表（ScrollView 挂载在 DynamicOn 外部，选项点击不跳回顶部）
							ui.Column().Style(s.Width(s.Fill), s.MaxHeight(180), s.Gap(4)).Children(func() {
								ui.ScrollView().Key("drv-del-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
									ui.Column().Style(s.Gap(4)).Children(func() {
										ui.DynamicOn(func() struct {
											rev       uint64
											targetCnt int
										} {
											m.modalRev.Track()
											return struct {
												rev       uint64
												targetCnt int
											}{rev: m.modalRev.Peek(), targetCnt: len(dm.Targets)}
										}, func(_ struct {
											rev       uint64
											targetCnt int
										}) {
											for _, t := range dm.Targets {
												ui.Row().Key("dm-t-"+t.PublishedName).Style(s.Width(s.Fill), s.Padding(5, 8), s.Gap(8), s.Radius(6), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
													ui.Text(t.OriginalName).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
													ui.Text(t.PublishedName+" · "+formatBytesGB(t.SizeBytes)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.NoShrink(true))
												})
											}
										})
									})
								})
							})

							ui.DynamicOn(delKey, func(_ drvDeleteKey) {
								if dm.HasInUse {
									ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(7), s.Background(p.WarningSoft), s.Align(s.Center)).Children(func() {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
										ui.Text(i18n.Tf("t_driver_del_inuse_warn", i18n.Args{"count": dm.InUseCount})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
									})
								}

								ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "dm-bk", i18n.T("t_driver_opt_backup_before_del"), dm.BackupBeforeDelete, func() {
										if !dm.Running {
											dm.BackupBeforeDelete = !dm.BackupBeforeDelete
											m.modalRev.Bump()
										}
									})
									uikit.RenderToggleChip(p, "dm-rp", i18n.T("t_driver_opt_create_rp"), dm.CreateRestorePoint, func() {
										if !dm.Running {
											dm.CreateRestorePoint = !dm.CreateRestorePoint
											m.modalRev.Bump()
										}
									})
									if dm.HasInUse {
										uikit.RenderToggleChip(p, "dm-uninst", i18n.T("t_driver_opt_uninstall_inuse"), dm.UninstallDevices, func() {
											if !dm.Running {
												dm.UninstallDevices = !dm.UninstallDevices
												dm.Error = ""
												m.modalRev.Bump()
											}
										})
									}
								})

								if dm.Error != "" {
									ui.Text(dm.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
								}

								ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
									uikit.RenderPillButton(p, "dm-cancel", nil, i18n.T("t_common_cancel"), false, func() {
										if !dm.Running {
											dm.Open = false
											m.modalRev.Bump()
										}
									})
									lbl := i18n.T("t_driver_btn_confirm_delete")
									if dm.Running {
										lbl = i18n.T("t_driver_busy_deleting")
									}
									uikit.RenderDangerAction(p, "dm-go", uikit.IconTrash, lbl, func() {
										if !dm.Running {
											m.ConfirmDeleteModalAsync()
										}
									})
								})
							})
						})
					})
				})
		})
	})
}

func (m *Module) renderRestoreModal(p uikit.Palette) {
	ui.Show(func() bool { m.modalRev.Track(); return m.ws.RestoreModal.Open }, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("driver.restore_modal", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("drv-rst-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(43)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 43)

			ui.Column().Key("drv-rst-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(44), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("drv-rst-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(540, 48) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_driver_rst_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
						rm := &m.ws.RestoreModal
						rstKey := func() drvRestoreKey {
							m.modalRev.Track()
							return drvRestoreKey{
								rev:     m.modalRev.Peek(),
								open:    rm.Open,
								pkgCnt:  len(rm.Manifest.Packages),
								selSig:  drvSelectionSig(&rm.Selected),
								rp:      rm.CreateRestorePoint,
								running: rm.Running,
								errMsg:  rm.Error,
								locale:  i18n.Active(),
							}
						}

						// 头部持久挂载
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.BorderColor(p.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(func() string {
								m.modalRev.Track()
								return i18n.Tf("t_driver_rst_modal_header", i18n.Args{"count": len(rm.Manifest.Packages)})
							}).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							uikit.RenderIconButton(p, "drv-rst-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								if !rm.Running {
									rm.Open = false
									m.modalRev.Bump()
								}
							})
						})

						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							// 恢复清单（ScrollView 挂载在 DynamicOn 外部，勾选不滚回顶部）
							ui.Column().Style(s.Width(s.Fill), s.MaxHeight(220)).Children(func() {
								ui.ScrollView().Key("drv-rst-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
									ui.Column().Style(s.Gap(4)).Children(func() {
										ui.DynamicOn(rstKey, func(_ drvRestoreKey) {
											for _, pkg := range rm.Manifest.Packages {
												pub := pkg.Published
												verr := rm.VerifyErrors[pub]
												bad := verr != ""
												checked := !bad && rm.Selected.Has(pub)

												ui.Row().Key("rm-p-"+pub).Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.Radius(6), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
													uikit.RenderCheckbox(p, "rm-chk-"+pub, checked, bad || rm.Running, pkg.Inf, func() {
														rm.Selected.Toggle(pub)
														m.modalRev.Bump()
													})
													ui.Text(pkg.Inf).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
													ui.Text(pkg.Version).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.NoShrink(true))
													if bad {
														uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_driver_bk_corrupt"))
													} else {
														uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, "SHA-256")
													}
												})
											}
										})
									})
								})
							})

							ui.DynamicOn(rstKey, func(_ drvRestoreKey) {
								uikit.RenderToggleChip(p, "rm-rp", i18n.T("t_driver_opt_create_rp"), rm.CreateRestorePoint, func() {
									if !rm.Running {
										rm.CreateRestorePoint = !rm.CreateRestorePoint
										m.modalRev.Bump()
									}
								})

								if rm.Error != "" {
									ui.Text(rm.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
								}

								ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
									uikit.RenderPillButton(p, "rm-cancel", nil, i18n.T("t_common_cancel"), false, func() {
										if !rm.Running {
											rm.Open = false
											m.modalRev.Bump()
										}
									})
									lbl := i18n.Tf("t_driver_btn_confirm_restore", i18n.Args{"count": rm.Selected.Count()})
									if rm.Running {
										lbl = i18n.T("t_driver_busy_restoring")
									}
									uikit.RenderPrimaryAction(p, "rm-go", uikit.IconHistory, lbl, func() {
										if !rm.Running {
											m.ConfirmRestoreModalAsync()
										}
									})
								})
							})
						})
					})
				})
		})
	})
}
