package ui

import (
	"fmt"
	"hash/fnv"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func drvSelectionSig(sel *uistore.SelectionSet) uint64 {
	if sel == nil || sel.Count() == 0 {
		return 0
	}
	h := fnv.New64a()
	for _, id := range sel.IDs() {
		_, _ = h.Write([]byte(id))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

func drvActiveAccentFG(p uikit.Palette) s.Color {
	if p.AccentActiveFG.A > 0 {
		return p.AccentActiveFG
	}
	return p.Accent
}

type drvHeaderKey struct {
	rev             uint64
	loaded          bool
	scanning        bool
	actionBusy      bool
	actionLabel     string
	checkingUpdates bool
	layoutVerified  bool
	layoutError     string
	scanErr         string
	rebootRequired  bool
	elapsedMs       int64
	problemCnt      int
	oldPkgCnt       int
	oldPkgBytes     int64
	locale          string
}

type drvTabSlotKey struct {
	tab    int
	locale string
}

func (m *Module) renderDriverModule(p uikit.Palette) {
	if !m.ws.Loaded && !m.ws.Scanning {
		ui.Current().After(0, m.ensureScanned)
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(10, 14), s.Gap(8)).Children(func() {
		// 1 & 1.5 顶部态势横幅、加载条、异常与重启提醒（仅随 headerRev 更新）
		ui.DynamicOn(func() drvHeaderKey {
			m.headerRev.Track()
			snap := m.ws.Snapshot
			return drvHeaderKey{
				rev:             m.headerRev.Peek(),
				loaded:          m.ws.Loaded,
				scanning:        m.ws.Scanning,
				actionBusy:      m.ws.ActionBusy,
				actionLabel:     m.ws.ActionLabel,
				checkingUpdates: m.ws.CheckingUpdates,
				layoutVerified:  snap.LayoutVerified,
				layoutError:     snap.LayoutError,
				scanErr:         m.ws.ScanErr,
				rebootRequired:  m.ws.RebootRequired,
				elapsedMs:       snap.ElapsedMs,
				problemCnt:      snap.ProblemDeviceCount,
				oldPkgCnt:       snap.OldPackagesCount,
				oldPkgBytes:     snap.OldPackagesBytes,
				locale:          i18n.Active(),
			}
		}, func(_ drvHeaderKey) {
			snap := m.ws.Snapshot
			ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(10), s.Radius(11), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(230), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconDriver).Style(uikit.SizeAttr(15.5, 15.5), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_driver_title")).Style(s.FontSize(p.FS(14.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
						if m.ws.Loaded {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_driver_badge_scanned_ms", i18n.Args{"ms": snap.ElapsedMs}))
						}
						if snap.ProblemDeviceCount > 0 {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_driver_badge_problems", i18n.Args{"count": snap.ProblemDeviceCount}))
						}
						if snap.OldPackagesCount > 0 {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_driver_badge_old_pkgs", i18n.Args{"count": snap.OldPackagesCount, "size": formatBytesGB(snap.OldPackagesBytes)}))
						}
					})
					ui.Text(i18n.T("t_driver_subtitle")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
				})

				ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
					uikit.RenderPillButton(p, "drv-refresh", uikit.IconRefresh, i18n.T("t_driver_btn_refresh"), m.ws.Scanning, func() {
						m.ScanAsync(true)
					})
					uikit.RenderPillButton(p, "drv-rescan-hw", uikit.IconBolt, i18n.T("t_driver_btn_rescan_hw"), false, func() {
						m.ReenumerateHardwareAsync()
					})
					uikit.RenderPillButton(p, "drv-backup-all", uikit.IconArchive, i18n.T("t_driver_btn_backup_all"), m.ws.ActionBusy, func() {
						m.BackupPackagesAsync(m.ws.Snapshot.Packages)
					})
					uikit.RenderPillButton(p, "drv-install-inf", uikit.IconUpload, i18n.T("t_driver_btn_install_inf"), m.ws.ActionBusy, func() {
						m.PickAndInstallLocalInf()
					})
					uikit.RenderPillButton(p, "drv-restore-pt", uikit.IconShield, i18n.T("t_driver_btn_restore_point"), m.ws.ActionBusy, func() {
						m.CreateRestorePointAsync()
					})
				})
			})

			if m.ws.Scanning || m.ws.ActionBusy || m.ws.CheckingUpdates {
				title := i18n.T("t_driver_busy_scanning")
				if m.ws.ActionBusy && m.ws.ActionLabel != "" {
					title = m.ws.ActionLabel
				} else if m.ws.CheckingUpdates {
					title = i18n.T("t_driver_busy_checking_updates")
				}
				uikit.RenderBusyLoadingCard(p, "drv-busy", title, i18n.T("t_driver_busy_hint"), "", "", false, 0, "", nil)
			} else if !snap.LayoutVerified && m.ws.Loaded {
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(9), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)), s.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(i18n.Tf("t_driver_layout_err_banner", i18n.Args{"err": snap.LayoutError})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			} else if m.ws.ScanErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(9), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)), s.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(m.ws.ScanErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			}

			if m.ws.RebootRequired {
				ui.Row().Style(s.Width(s.Fill), s.Padding(7, 12), s.Gap(8), s.Radius(9), s.Align(s.Center), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(i18n.T("t_driver_reboot_banner")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
					uikit.RenderPillButton(p, "drv-rb-dismiss", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
						m.ws.RebootRequired = false
						m.headerRev.Bump()
					})
				})
			}
		})

		// 2. 五大子页签导航栏（持久挂载一次）
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
			tabs := []struct {
				idx     int
				icon    *ui.SVG
				labelFn func() string
				a11yKey string
			}{
				{driverTabDevices, uikit.IconDriver, func() string { return fmt.Sprintf("%s (%d)", i18n.T("t_driver_tab_devices"), len(m.ws.Snapshot.Devices)) }, "t_driver_tab_devices"},
				{driverTabStore, uikit.IconLayers, func() string { return fmt.Sprintf("%s (%d · %s)", i18n.T("t_driver_tab_store"), len(m.ws.Snapshot.Packages), formatBytesGB(m.ws.Snapshot.TotalPackagesBytes)) }, "t_driver_tab_store"},
				{driverTabUpdates, uikit.IconGlobe, func() string { return i18n.T("t_driver_tab_updates") }, "t_driver_tab_updates"},
				{driverTabBackups, uikit.IconArchive, func() string { return fmt.Sprintf("%s (%d)", i18n.T("t_driver_tab_backups"), len(m.ws.Backups)) }, "t_driver_tab_backups"},
				{driverTabDiagnosis, uikit.IconAlert, func() string { return fmt.Sprintf("%s (%d)", i18n.T("t_driver_tab_diagnosis"), m.ws.Snapshot.ProblemDeviceCount) }, "t_driver_tab_diagnosis"},
			}
			activeFG := drvActiveAccentFG(p)
			for _, tb := range tabs {
				tabIdx := tb.idx
				ico := tb.icon
				lblFn := tb.labelFn
				btn := ui.ButtonBase().Key(fmt.Sprintf("pb-drv-tab-%d", tabIdx)).Style(
					s.MinHeight(28),
					s.Padding(4, 10),
					s.Radius(p.ControlRadius),
					s.Align(s.Center),
					s.Gap(5),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						m.tabRev.Track()
						if m.ws.Tab == tabIdx {
							return p.AccentSoft
						}
						return p.Card
					}),
					s.BorderColor(func() s.Color {
						m.tabRev.Track()
						if m.ws.Tab == tabIdx {
							return p.AccentBorder
						}
						return p.Border
					}),
					s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
				).Label(i18n.T(tb.a11yKey))
				btn.Children(func() {
					fg := func() s.Color {
						m.tabRev.Track()
						if m.ws.Tab == tabIdx {
							return activeFG
						}
						return p.TextSecondary
					}
					if ico != nil {
						ui.Icon(ico).Style(uikit.SizeAttr(13, 13), s.TextColor(fg), s.NoShrink(true))
					}
					ui.Text(func() string {
						m.tabRev.Track()
						return lblFn()
					}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
				})
				btn.OnClick(m.tabRev.Action(func() {
					m.ws.Tab = tabIdx
					if tabIdx == driverTabBackups {
						m.refreshBackupsAsync()
					}
				}))
			}
		})

		// 3. 当前子页签内容区（按 tab 挂载一次，内部 ScrollView 永不随刷新/勾选重建）
		ui.DynamicOn(func() drvTabSlotKey {
			m.tabRev.Track()
			return drvTabSlotKey{tab: m.ws.Tab, locale: i18n.Active()}
		}, func(tk drvTabSlotKey) {
			switch tk.tab {
			case driverTabDevices:
				m.renderDevicesTab(p)
			case driverTabStore:
				m.renderStoreTab(p)
			case driverTabUpdates:
				m.renderUpdatesTab(p)
			case driverTabBackups:
				m.renderBackupsTab(p)
			case driverTabDiagnosis:
				m.renderDiagnosisTab(p)
			}
		})
	})
}
