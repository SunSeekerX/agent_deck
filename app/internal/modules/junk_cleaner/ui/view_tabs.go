package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/winclean"
	"agent_deck/internal/kit/i18n"
	junkcleaner "agent_deck/internal/modules/junk_cleaner"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type cleanerRegularKey struct {
	rev         uint64
	wsRev       uint64
	cat         string
	tier        string
	query       string
	checkedSig  uint64
	expandedSig uint64
	itemCnt     int
	locale      string
}

type cleanerArtifactsKey struct {
	rev      uint64
	wsRev    uint64
	query    string
	scanning bool
	scanned  int
	minDays  int
	rootCnt  int
	hitCnt   int
	selSig   uint64
	locale   string
}

type cleanerHeavyKey struct {
	rev        uint64
	wsRev      uint64
	heavyBusy  bool
	scanMSI    bool
	msiLoaded  bool
	msiBlocked bool
	msiCnt     int
	msiSelSig  uint64
	quarCnt    int
	wslCnt     int
	winsxs     int64
	winold     int64
	locale     string
}

type cleanerHistoryKey struct {
	rev        uint64
	wsRev      uint64
	winapp2    string
	w2Parsed   int
	auditCnt   int
	freedBytes int64
	locale     string
}

func (m *Module) cleanerQuery() string {
	if m.host != nil {
		return strings.TrimSpace(m.host.Query())
	}
	return ""
}

func (m *Module) renderRegularTab(p uikit.Palette, ready bool) {
	if !ready {
		// 冷启动未扫描欢迎卡片（明确承诺：零注册表清理、不碰登录态、默认移入回收站）
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(12), s.Radius(12), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
			ui.Icon(uikit.IconBroom).Style(uikit.SizeAttr(36, 36), s.TextColor(p.Accent))
			ui.Text(i18n.T("t_cleaner_welcome_title")).Style(s.FontSize(p.FS(16)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			ui.Text(i18n.T("t_cleaner_welcome_desc")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_cleaner_promise_no_reg"))
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cleaner_promise_keep_login"))
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_cleaner_promise_recycle_first"))
			})
			uikit.RenderPrimaryAction(p, "cln-welcome-scan", uikit.IconSparkle, i18n.T("t_cleaner_btn_scan_now"), func() {
				m.ScanAllAsync()
			})
		})
		return
	}

	regKey := func() cleanerRegularKey {
		m.listRev.Track()
		uikit.TrackQuery()
		return cleanerRegularKey{
			rev:         m.listRev.Peek(),
			wsRev:       m.ws.rev.Value(),
			cat:         m.ws.CatFilter,
			tier:        m.ws.TierFilter,
			query:       m.cleanerQuery(),
			checkedSig:  clnSelectionSig(&m.ws.CheckedIDs),
			expandedSig: clnBoolMapSig(m.ws.ExpandedIDs),
			itemCnt:     len(m.ws.Report.Items),
			locale:      i18n.Active(),
		}
	}

	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch), s.Gap(9), uikit.PageEnterMotion).Children(func() {
		// 左侧分类导航（固定 205px，外层容器持久挂载）
		ui.Column().Style(s.Width(205), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip), s.Padding(8), s.Gap(4), s.Radius(10), s.Background(p.Card)).Children(func() {
			ui.DynamicOn(regKey, func(_ cleanerRegularKey) {
				catTotals := m.categoryTotals()
				cats := []struct {
					id    string
					key   string
					bytes int64
				}{
					{"all", "t_cleaner_cat_all", m.ws.Report.SafeTotalBytes + m.ws.Report.ReviewTotalBytes},
					{string(winclean.CatSystem), "t_cleaner_cat_system", catTotals[winclean.CatSystem]},
					{string(winclean.CatBrowser), "t_cleaner_cat_browser", catTotals[winclean.CatBrowser]},
					{string(winclean.CatApps), "t_cleaner_cat_apps", catTotals[winclean.CatApps]},
					{string(winclean.CatDevEco), "t_cleaner_cat_dev_eco", catTotals[winclean.CatDevEco]},
					{string(winclean.CatDrivers), "t_cleaner_cat_drivers", catTotals[winclean.CatDrivers]},
					{string(winclean.CatCommunity), "t_cleaner_cat_community", catTotals[winclean.CatCommunity]},
				}

				for _, ct := range cats {
					catID := ct.id
					active := m.ws.CatFilter == catID
					btnAttrs := []s.Attr{s.Width(s.Fill), s.Padding(7, 9), s.Radius(7), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer), s.BorderWidth(1)}
					if active {
						btnAttrs = append(btnAttrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
					} else {
						btnAttrs = append(btnAttrs, s.BorderColor(s.Transparent), s.Hover(s.Background(p.CardHover)))
					}
					btn := ui.ButtonBase().Key("cln-cat-" + catID).Style(btnAttrs...).Label(i18n.T(ct.key))
					btn.Children(func() {
						fg := p.Text
						if active {
							fg = p.Accent
						}
						ui.Text(i18n.T(ct.key)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.Grow(1), s.SingleLine(true))
						if ct.bytes > 0 {
							ui.Text(formatBytesClean(ct.bytes)).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true))
						}
					})
					btn.OnClick(m.listRev.Action(func() {
						m.ws.CatFilter = catID
						m.ws.rev.Bump()
					}))
				}
				ui.Spacer()
				// 风险等级筛选
				ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(6, 0, 0, 0), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0)).Children(func() {
					for _, tf := range []struct{ id, key string }{
						{"all", "t_cleaner_tier_all"},
						{"safe", "t_cleaner_tier_safe"},
						{"review", "t_cleaner_tier_review"},
					} {
						tid := tf.id
						uikit.RenderToggleChip(p, "cln-tier-"+tid, i18n.T(tf.key), m.ws.TierFilter == tid, func() {
							m.ws.TierFilter = tid
							m.ws.rev.Bump()
							m.listRev.Bump()
						})
					}
				})
			})
		})

		// 右侧可解释清理清单（ScrollView 挂载在 DynamicOn 外部，明确占满父行高度，永不因点击/筛选重建）
		regSV := ui.ScrollView().Key("cln-scroll-regular").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0))
		m.ws.regularScroll = uikit.AttachResponsiveWheelScroll(regSV, m.ws.regularScroll)
		regSV.Children(func() {
			ui.Column().Selectable().Style(s.Width(s.Fill), s.Gap(7), s.Padding(0, 2, 16, 0)).Children(func() {
				ui.DynamicOn(regKey, func(_ cleanerRegularKey) {
					items := m.filteredRegularItems()
					if len(items) == 0 {
						ui.Row().Style(s.Width(s.Fill), s.Padding(24), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text(i18n.T("t_cleaner_empty_items")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
						})
						return
					}
					for _, it := range items {
						m.renderCleanerItemCard(p, it)
					}
				})
			})
		})
	})
}

func (m *Module) renderCleanerItemCard(p uikit.Palette, it junkcleaner.ScannedItem) {
	checked := m.ws.CheckedIDs.Has(it.Rule.ID)
	hasConflict := len(it.RunningConflicts) > 0
	expanded := m.ws.ExpandedIDs[it.Rule.ID]

	card := ui.Column().Key("cln-it-"+it.Rule.ID).Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(6))
	uikit.StyleCard(card, p, checked, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			uikit.RenderCheckbox(p, "cln-chk-"+it.Rule.ID, checked, hasConflict || it.SizeBytes == 0, ruleDisplayTitle(it.Rule), func() {
				m.ws.CheckedIDs.Toggle(it.Rule.ID)
				m.bumpList()
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(ruleDisplayTitle(it.Rule)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					if it.Rule.Tier == winclean.TierSafe {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_cleaner_tier_safe"))
					} else {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_cleaner_tier_review"))
					}
					if it.Rule.NeedsAdmin {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, "UAC")
					}
					if hasConflict {
						uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_cleaner_badge_running", i18n.Args{"proc": strings.Join(it.RunningConflicts, ", ")}))
					}
					if it.LockedSkipped > 0 {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_cleaner_badge_locked_n", i18n.Args{"count": it.LockedSkipped}))
					}
				})
				// 透明三段式摘要（What + Effect）

				ui.Text(i18n.T(it.Rule.WhatKey)+" · "+i18n.T(it.Rule.EffectKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
			})

			ui.Column().Style(s.Align(s.End), s.Gap(1), s.NoShrink(true)).Children(func() {

				ui.Text(formatBytesClean(it.SizeBytes)).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Text))
				if it.FileCount > 0 {

					ui.Text(i18n.Tf("t_cleaner_file_count", i18n.Args{"count": it.FileCount})).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				}
			})

			if it.Rule.Kind == junkcleaner.KindOldDrivers && m.host != nil {
				uikit.RenderPillButton(p, "cln-go-drv", uikit.IconDriver, i18n.T("t_cleaner_btn_open_driver_mgr"), false, func() {
					m.host.Navigate(host.ModuleDrivers, "store:old")
				})

			}
			expLbl := i18n.T("t_cleaner_btn_explain")
			if expanded {
				expLbl = i18n.T("t_cleaner_btn_collapse")
			}
			uikit.RenderPillButton(p, "cln-exp-"+it.Rule.ID, nil, expLbl, expanded, func() {
				m.ws.ExpandedIDs[it.Rule.ID] = !expanded
				m.listRev.Bump()
			})

		})

		if expanded {

			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {

				ui.Text(i18n.T("t_cleaner_lbl_what")+": "+i18n.T(it.Rule.WhatKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.Text))

				ui.Text(i18n.T("t_cleaner_lbl_why")+": "+i18n.T(it.Rule.WhyKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))

				ui.Text(i18n.T("t_cleaner_lbl_effect")+": "+i18n.T(it.Rule.EffectKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.Success))
				if len(it.SamplePaths) > 0 {

					ui.Text(strings.Join(it.SamplePaths, "\n")).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
				}
			})
		}
	})
}

func (m *Module) renderArtifactsTab(p uikit.Palette) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8), uikit.PageEnterMotion).Children(func() {
		ui.DynamicOn(func() cleanerArtifactsKey {
			m.listRev.Track()
			uikit.TrackQuery()
			return cleanerArtifactsKey{
				rev:      m.listRev.Peek(),
				wsRev:    m.ws.rev.Value(),
				query:    m.cleanerQuery(),
				scanning: m.ws.ScanningArtifacts,
				scanned:  m.ws.ArtifactsScanned,
				minDays:  m.ws.cfg.ArtifactMinDays,
				rootCnt:  len(m.ws.cfg.ArtifactRoots),
				hitCnt:   len(m.ws.ArtifactHits),
				selSig:   clnSelectionSig(&m.ws.ArtifactSelection),
				locale:   i18n.Active(),
			}
		}, func(_ cleanerArtifactsKey) {
			hits := m.filteredArtifacts()
			visibleIDs := make([]string, 0, len(hits))
			for _, h := range hits {
				visibleIDs = append(visibleIDs, h.ID)
			}

			// 扫描根目录管理与活跃天数筛选条
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(8), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_cleaner_art_roots_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					uikit.RenderPillButton(p, "art-add-root", uikit.IconFolderPlus, i18n.T("t_cleaner_btn_add_project_root"), false, func() {
						m.PickAddArtifactRoot()
					})
					uikit.RenderPrimaryAction(p, "art-scan", uikit.IconRefresh, i18n.T("t_cleaner_btn_scan_artifacts"), func() {
						m.ScanArtifactsAsync()
					})
					ui.Spacer()
					for _, d := range []struct {
						days int
						key  string
					}{
						{0, "t_cleaner_days_all"},
						{30, "t_cleaner_days_30"},
						{60, "t_cleaner_days_60"},
						{90, "t_cleaner_days_90"},
					} {
						days := d.days
						uikit.RenderToggleChip(p, fmt.Sprintf("art-d-%d", days), i18n.T(d.key), m.ws.cfg.ArtifactMinDays == days, func() {
							m.ws.cfg.ArtifactMinDays = days
							m.saveModuleConfig()
							m.ws.rev.Bump()
							m.listRev.Bump()
						})
					}
				})

				if len(m.ws.cfg.ArtifactRoots) > 0 {
					ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
						for _, r := range m.ws.cfg.ArtifactRoots {
							root := r
							uikit.RenderPillButton(p, "art-rm-"+root, uikit.IconClose, root, false, func() {
								m.RemoveArtifactRoot(root)
							})
						}
					})
				} else {
					ui.Text(i18n.T("t_cleaner_art_roots_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				}
			})

			if m.ws.ScanningArtifacts {
				uikit.RenderBusyLoadingCard(p, "art-busy", i18n.T("t_cleaner_busy_scanning_art"),
					i18n.Tf("t_cleaner_art_scanned_dirs", i18n.Args{"count": m.ws.ArtifactsScanned}), "", "", false, 0, "", nil)
			}

			if m.ws.ArtifactSelection.Count() > 0 {
				uikit.RenderSelectionBar(p, "art-selbar", &m.ws.ArtifactSelection, visibleIDs, func() {
					uikit.RenderDangerAction(p, "art-clean-go", uikit.IconTrash, i18n.T("t_cleaner_btn_clean_selected_short"), func() {
						m.RequestCleanSelectedArtifacts()
					})
				})
			}

			// 虚拟化构建产物列表
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Children(func() {
				if len(hits) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
						ui.Text(i18n.T("t_cleaner_art_empty")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
					})
					return
				}
				ui.List(hits, func(h winclean.ArtifactHit) string { return h.ID }, func(h winclean.ArtifactHit, _ ui.ListRow) {
					checked := m.ws.ArtifactSelection.Has(h.ID)
					rowAttrs := []s.Attr{s.Width(s.Fill), s.Padding(8, 12), s.Gap(9), s.Align(s.Center), s.BorderColor(p.Divider.Alpha(0.5)), s.BorderWidth(0, 0, 1, 0)}
					if checked {
						rowAttrs = append(rowAttrs, s.Background(p.AccentSoft))
					}
					row := ui.Row().Key("art-row-" + h.ID).Style(rowAttrs...)
					row.Children(func() {
						uikit.RenderCheckbox(p, "art-chk-"+h.ID, checked, false, h.ArtifactPath, func() {
							m.ws.ArtifactSelection.Toggle(h.ID)
							m.listRev.Bump()
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
								ui.Text(h.ProjectName+"/"+h.ArtifactName).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text)).Direction(ui.LeftToRight)
								uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, strings.ToUpper(h.Ecosystem))
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_cleaner_art_inactive_days", i18n.Args{"days": h.InactiveDays}))
								if h.HasHardlinks {
									uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_cleaner_art_pnpm_hardlink"))
								}
							})
							ui.Text(h.ArtifactPath).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						})
						ui.Text(formatBytesClean(h.SizeBytes)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Text), s.NoShrink(true))
						if m.host != nil {
							uikit.RenderPillButton(p, "art-disk-"+h.ID, uikit.IconDisk, i18n.T("t_cleaner_btn_open_disklens"), false, func() {
								m.host.Navigate(host.ModuleDisk, h.ArtifactPath)
							})
						}
					})
				}).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			})
		})
	})
}

func (m *Module) renderHeavyTab(p uikit.Palette) {
	heavySV := ui.ScrollView().Key("cln-scroll-heavy").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), uikit.PageEnterMotion)
	uikit.AttachResponsiveWheelScroll(heavySV, nil)
	heavySV.Children(func() {
		ui.Column().Selectable().Style(s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() cleanerHeavyKey {
				m.listRev.Track()
				return cleanerHeavyKey{
					rev:        m.listRev.Peek(),
					wsRev:      m.ws.rev.Value(),
					heavyBusy:  m.ws.HeavyBusy,
					scanMSI:    m.ws.ScanningMSI,
					msiLoaded:  m.ws.MSILoaded,
					msiBlocked: m.ws.MSIReport.Blocked,
					msiCnt:     len(m.ws.MSIReport.Items),
					msiSelSig:  clnSelectionSig(&m.ws.MSISelection),
					quarCnt:    len(m.ws.QuarantineItems),
					wslCnt:     len(m.ws.WSLVHDXList),
					winsxs:     m.ws.Report.WinSxSBytes,
					winold:     m.ws.Report.WindowsOldBytes,
					locale:     i18n.Active(),
				}
			}, func(_ cleanerHeavyKey) {
			// 1. WinSxS 组件清理 (DISM)
			m.renderHeavyCard(p, "heavy-winsxs",
				i18n.T("t_cleaner_heavy_winsxs_title"),
				i18n.T("t_cleaner_heavy_winsxs_desc"),
				formatBytesClean(m.ws.Report.WinSxSBytes),
				i18n.T("t_cleaner_btn_run_now"),
				false,
				m.RequestRunDISMCleanup,
			)

			// 2. Windows.old 官方 COM 安全清理（绝不用 takeown /R）
			m.renderHeavyCard(p, "heavy-winold",
				i18n.T("t_cleaner_heavy_winold_title"),
				i18n.T("t_cleaner_heavy_winold_desc"),
				formatBytesClean(m.ws.Report.WindowsOldBytes),
				i18n.T("t_cleaner_btn_run_now"),
				true,
				m.RequestPurgeWindowsOld,
			)

			// 3. WSL ext4.vhdx 稀疏压缩引导（经 DiskLensBridgePort 联动）

			ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				uikit.RenderSectionHeader(p, i18n.T("t_cleaner_heavy_wsl_title"), i18n.T("t_cleaner_heavy_wsl_desc"))

				if len(m.ws.WSLVHDXList) == 0 {

					ui.Text(i18n.T("t_cleaner_heavy_wsl_none")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				} else {
					for _, w := range m.ws.WSLVHDXList {
						item := w

						ui.Row().Key("wsl-vhdx-"+item.Distro).Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {

								ui.Text(item.Distro+" · "+formatBytesClean(item.SizeBytes)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))

								ui.Text(item.VHDXPath).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
							})
							uikit.RenderPillButton(p, "wsl-cmp-"+item.Distro, uikit.IconTerminal, i18n.T("t_cleaner_btn_wsl_sparse"), false, func() {
								m.LaunchWSLSparseCompact(item.Distro)
							})

						})
					}
				}
			})

			// 4. C:\Windows\Installer 孤立 .msi/.msp 双源体检与安全隔离区

			ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {

						ui.Text(i18n.T("t_cleaner_heavy_msi_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

						ui.Text(i18n.T("t_cleaner_heavy_msi_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
					uikit.RenderPillButton(p, "msi-scan", uikit.IconRefresh, i18n.T("t_cleaner_btn_scan_msi"), m.ws.ScanningMSI, func() {
						m.ScanMSIOrphansAsync()
					})

					if m.ws.MSISelection.Count() > 0 {
						uikit.RenderPrimaryAction(p, "msi-quar", uikit.IconArchive, i18n.T("t_cleaner_btn_move_quarantine"), func() {
							m.RequestQuarantineSelectedMSI()
						})

					}
				})

				if m.ws.MSILoaded {
					if m.ws.MSIReport.Blocked {

						ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(7), s.Background(p.WarningSoft), s.Align(s.Center)).Children(func() {

							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))

							ui.Text(i18n.Tf("t_cleaner_msi_blocked", i18n.Args{"reason": m.ws.MSIReport.BlockReason})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning))
						})
					} else if len(m.ws.MSIReport.Items) == 0 {

						ui.Text(i18n.T("t_cleaner_msi_none")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Success))
					} else {
						for _, mi := range m.ws.MSIReport.Items {
							item := mi
							checked := m.ws.MSISelection.Has(item.Path)

							ui.Row().Key("msi-it-"+item.FileName).Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
								uikit.RenderCheckbox(p, "msi-chk-"+item.FileName, checked, false, item.FileName, func() {
									m.ws.MSISelection.Toggle(item.Path)
									m.listRev.Bump()
								})

								ui.Text(item.FileName).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1)).Direction(ui.LeftToRight)

								ui.Text(formatBytesClean(item.SizeBytes)).Style(s.FontSize(p.FS(11.5)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.NoShrink(true))
							})
						}
					}
				}

				// 已隔离 MSI 列表（支持一键还原或确认永久清空）

				if len(m.ws.QuarantineItems) > 0 {

					ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(8, 0, 0, 0), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {

							ui.Text(i18n.Tf("t_cleaner_msi_quarantine_list", i18n.Args{"count": len(m.ws.QuarantineItems)})).
								Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderDangerAction(p, "msi-purge-q", uikit.IconTrash, i18n.T("t_cleaner_btn_purge_quarantine"), func() {
								m.RequestPurgeMSIQuarantine()
							})

						})
						for _, qi := range m.ws.QuarantineItems {
							item := qi

							ui.Row().Key("msiq-"+item.ID).Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {

								ui.Text(item.FileName+" · "+formatBytesClean(item.SizeBytes)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1)).Direction(ui.LeftToRight)
								uikit.RenderPillButton(p, "msiq-rst-"+item.ID, uikit.IconHistory, i18n.T("t_cleaner_btn_restore_msi"), m.ws.HeavyBusy, func() {
									m.RequestRestoreMSIQuarantine(item)
								})

							})
						}
					})
				}
			})
			})
		})
	})
}

func (m *Module) renderHeavyCard(p uikit.Palette, key, title, desc, sizeText, btnLabel string, danger bool, onRun func()) {

	ui.Row().Key(key).Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(10), s.Radius(10), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(title).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, "UAC")
				if sizeText != "" && sizeText != "0 B" {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, sizeText)
				}
			})

			ui.Text(desc).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
		})
		if danger {
			uikit.RenderDangerAction(p, key+"-btn", uikit.IconTrash, btnLabel, func() {
				if !m.ws.HeavyBusy {
					onRun()
				}
			})

		} else {
			uikit.RenderPrimaryAction(p, key+"-btn", uikit.IconBolt, btnLabel, func() {
				if !m.ws.HeavyBusy {
					onRun()
				}
			})

		}
	})
}

func (m *Module) renderHistoryTab(p uikit.Palette) {
	histSV := ui.ScrollView().Key("cln-scroll-history").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), uikit.PageEnterMotion)
	uikit.AttachResponsiveWheelScroll(histSV, nil)
	histSV.Children(func() {
		ui.Column().Selectable().Style(s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() cleanerHistoryKey {
				m.listRev.Track()
				return cleanerHistoryKey{
					rev:        m.listRev.Peek(),
					wsRev:      m.ws.rev.Value(),
					winapp2:    m.ws.cfg.Winapp2Path,
					w2Parsed:   m.ws.Report.Winapp2Stats.TotalParsed,
					auditCnt:   len(m.ws.AuditRecords),
					freedBytes: m.ws.cfg.TotalFreedBytes,
					locale:     i18n.Active(),
				}
			}, func(_ cleanerHistoryKey) {
			// 可选外部 Winapp2.ini 严筛扩展导入区

			ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {

						ui.Text(i18n.T("t_cleaner_winapp2_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

						ui.Text(i18n.T("t_cleaner_winapp2_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
					uikit.RenderPillButton(p, "w2-import", uikit.IconUpload, i18n.T("t_cleaner_btn_import_winapp2"), false, func() {
						m.PickWinapp2File()
					})

					if m.ws.cfg.Winapp2Path != "" {
						uikit.RenderDangerAction(p, "w2-clear", uikit.IconClose, i18n.T("t_cleaner_btn_clear_winapp2"), func() {
							m.ClearWinapp2File()
						})

					}
				})

				if m.ws.cfg.Winapp2Path != "" {

					ui.Text(m.ws.cfg.Winapp2Path).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
					st := m.ws.Report.Winapp2Stats
					if st.TotalParsed > 0 {

						ui.Text(i18n.Tf("t_cleaner_winapp2_stats", i18n.Args{
							"accepted": st.Accepted,
							"total":    st.TotalParsed,
							"reg":      st.RejectedReg,
							"risk":     st.RejectedRisk,
						})).Style(s.FontSize(p.FS(11)), s.TextColor(p.Success))
					}
				}
			})

			// 清理操作审计记录

			ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(7), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				uikit.RenderSectionHeader(p, i18n.T("t_cleaner_audit_title"), i18n.Tf("t_cleaner_badge_total_freed", i18n.Args{"size": formatBytesClean(m.ws.cfg.TotalFreedBytes)}))

				if len(m.ws.AuditRecords) == 0 {

					ui.Text(i18n.T("t_cleaner_audit_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				} else {
					for idx, rec := range m.ws.AuditRecords {
						if idx >= 25 {
							break
						}

						ui.Row().Key(fmt.Sprintf("cln-aud-%d", idx)).Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, rec.Action)

							ui.Text(rec.Summary).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							if rec.FreedBytes > 0 {

								ui.Text(formatBytesClean(rec.FreedBytes)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Success), s.NoShrink(true))
							}

							ui.Text(uikit.FormatDateTime(rec.Timestamp, nil)).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true))
						})
					}
				}
			})
			})
		})
	})
}
