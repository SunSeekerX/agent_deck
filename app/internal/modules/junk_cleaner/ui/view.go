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

func clnSelectionSig(sel *uistore.SelectionSet) uint64 {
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

func clnBoolMapSig(mp map[string]bool) uint64 {
	if len(mp) == 0 {
		return 0
	}
	var acc uint64
	for k, v := range mp {
		if !v {
			continue
		}
		h := fnv.New64a()
		_, _ = h.Write([]byte(k))
		acc ^= h.Sum64() + 0x9e3779b97f4a7c15
	}
	return acc
}

func clnActiveAccentFG(p uikit.Palette) s.Color {
	if p.AccentActiveFG.A > 0 {
		return p.AccentActiveFG
	}
	return p.Accent
}

type cleanerHeaderKey struct {
	rev         uint64
	scanned     bool
	scanning    bool
	cleaning    bool
	cancelling  bool
	heavyBusy   bool
	scanStage   string
	scanPct     int
	cleanStage  string
	cleanPct    int
	heavyLabel  string
	scanErr     string
	deleteMode  string
	safeBytes   int64
	reviewBytes int64
	freedBytes  int64
	selCnt      int
	selBytes    int64
	locale      string
}

type cleanerTabSlotKey struct {
	tab        int
	regularReady bool
	locale     string
}

func (m *Module) renderCleanerModule(p uikit.Palette) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(10, 14), s.Gap(8)).Children(func() {
		// 1 & 1.5 顶部态势横幅与动态加载进度卡（仅随 headerRev 更新）
		ui.DynamicOn(func() cleanerHeaderKey {
			m.headerRev.Track()
			selCnt, selBytes := m.selectedRegularBytes()
			return cleanerHeaderKey{
				rev:         m.headerRev.Peek(),
				scanned:     m.ws.Scanned,
				scanning:    m.ws.Scanning,
				cleaning:    m.ws.Cleaning,
				cancelling:  m.ws.Cancelling,
				heavyBusy:   m.ws.HeavyBusy,
				scanStage:   m.ws.ScanStage,
				scanPct:     int(m.ws.ScanPct),
				cleanStage:  m.ws.CleanStage,
				cleanPct:    int(m.ws.CleanPct),
				heavyLabel:  m.ws.HeavyLabel,
				scanErr:     m.ws.ScanErr,
				deleteMode:  m.ws.cfg.DeleteMode,
				safeBytes:   m.ws.Report.SafeTotalBytes,
				reviewBytes: m.ws.Report.ReviewTotalBytes,
				freedBytes:  m.ws.cfg.TotalFreedBytes,
				selCnt:      selCnt,
				selBytes:    selBytes,
				locale:      i18n.Active(),
			}
		}, func(hk cleanerHeaderKey) {
			ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(10), s.Radius(11), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(230), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconBroom).Style(uikit.SizeAttr(15.5, 15.5), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_cleaner_title")).Style(s.FontSize(p.FS(14.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
						if m.ws.Scanned {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_cleaner_badge_safe_avail", i18n.Args{"size": formatBytesClean(m.ws.Report.SafeTotalBytes)}))
							if m.ws.Report.ReviewTotalBytes > 0 {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_cleaner_badge_review_avail", i18n.Args{"size": formatBytesClean(m.ws.Report.ReviewTotalBytes)}))
							}
						}
						if m.ws.cfg.TotalFreedBytes > 0 {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_cleaner_badge_total_freed", i18n.Args{"size": formatBytesClean(m.ws.cfg.TotalFreedBytes)}))
						}
					})
					ui.Text(i18n.T("t_cleaner_subtitle")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
				})

				ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
					modeLbl := i18n.T("t_cleaner_mode_recycle")
					if m.ws.cfg.DeleteMode == "permanent" {
						modeLbl = i18n.T("t_cleaner_mode_permanent")
					}
					uikit.RenderPillButton(p, "cln-mode", uikit.IconShield, modeLbl, m.ws.cfg.DeleteMode == "recycle", func() {
						if m.ws.cfg.DeleteMode == "recycle" {
							m.ws.cfg.DeleteMode = "permanent"
						} else {
							m.ws.cfg.DeleteMode = "recycle"
						}
						m.saveModuleConfig()
						m.headerRev.Bump()
					})

					uikit.RenderPillButton(p, "cln-scan", uikit.IconRefresh, i18n.T("t_cleaner_btn_scan_now"), m.ws.Scanning, func() {
						m.ScanAllAsync()
					})

					if m.ws.Scanned && m.ws.Report.SafeTotalBytes > 0 {
						uikit.RenderPrimaryAction(p, "cln-safe-go", uikit.IconSparkle, i18n.Tf("t_cleaner_btn_clean_safe", i18n.Args{"size": formatBytesClean(m.ws.Report.SafeTotalBytes)}), func() {
							m.OpenCleanPreview(true)
						})
					}
					if hk.selCnt > 0 {
						uikit.RenderDangerAction(p, "cln-sel-go", uikit.IconTrash, i18n.Tf("t_cleaner_btn_clean_selected", i18n.Args{"count": hk.selCnt, "size": formatBytesClean(hk.selBytes)}), func() {
							m.OpenCleanPreview(false)
						})
					}
				})
			})

			// 1.5 动态加载进度卡（支持取消）
			if m.ws.Scanning {
				uikit.RenderBusyLoadingCard(p, "cln-scan-busy", i18n.T("t_cleaner_busy_scanning"), m.ws.ScanStage, "", "", true, m.ws.ScanPct, "", nil)
			} else if m.ws.Cleaning {
				if m.ws.Cancelling {
					uikit.RenderBusyLoadingCard(p, "cln-cancel-busy", i18n.T("t_cleaner_busy_cancelling"), "", "", "", false, 0, "", nil)
				} else {
					uikit.RenderBusyLoadingCard(p, "cln-run-busy", i18n.T("t_cleaner_busy_cleaning"), m.ws.CleanStage, "", "", true, m.ws.CleanPct, i18n.T("t_common_cancel"), m.CancelActiveClean)
				}
			} else if m.ws.HeavyBusy {
				uikit.RenderBusyLoadingCard(p, "cln-heavy-busy", m.ws.HeavyLabel, i18n.T("t_cleaner_busy_heavy_hint"), "", "", false, 0, "", nil)
			} else if m.ws.ScanErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(9), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)), s.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(m.ws.ScanErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			}
		})

		// 2. 四大子页签导航（永久挂载一次）
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
			tabs := []struct {
				idx      int
				icon     *ui.SVG
				labelFn  func() string
				a11yKey  string
			}{
				{cleanerTabRegular, uikit.IconBroom, func() string { return i18n.T("t_cleaner_tab_regular") }, "t_cleaner_tab_regular"},
				{cleanerTabArtifacts, uikit.IconFolder, func() string { return fmt.Sprintf("%s (%d)", i18n.T("t_cleaner_tab_artifacts"), len(m.ws.ArtifactHits)) }, "t_cleaner_tab_artifacts"},
				{cleanerTabHeavy, uikit.IconShield, func() string { return i18n.T("t_cleaner_tab_heavy") }, "t_cleaner_tab_heavy"},
				{cleanerTabHistory, uikit.IconHistory, func() string { return i18n.T("t_cleaner_tab_history") }, "t_cleaner_tab_history"},
			}
			activeFG := clnActiveAccentFG(p)
			for _, tb := range tabs {
				tabIdx := tb.idx
				ico := tb.icon
				lblFn := tb.labelFn
				btn := ui.ButtonBase().Key(fmt.Sprintf("pb-cln-tab-%d", tabIdx)).Style(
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
					if tabIdx == cleanerTabHeavy || tabIdx == cleanerTabHistory {
						m.refreshLightMeta()
					}
				}))
			}
		})

		// 3. 当前子页签内容（各子页签 ScrollView 挂载在内部 DynamicOn 之外，不随筛选/勾选/刷新重置滚动）
		ui.DynamicOn(func() cleanerTabSlotKey {
			m.tabRev.Track()
			m.headerRev.Track()
			return cleanerTabSlotKey{
				tab:          m.ws.Tab,
				regularReady: m.ws.Scanned || m.ws.Scanning,
				locale:       i18n.Active(),
			}
		}, func(tk cleanerTabSlotKey) {
			switch tk.tab {
			case cleanerTabRegular:
				m.renderRegularTab(p, tk.regularReady)
			case cleanerTabArtifacts:
				m.renderArtifactsTab(p)
			case cleanerTabHeavy:
				m.renderHeavyTab(p)
			case cleanerTabHistory:
				m.renderHistoryTab(p)
			}
		})
	})
}
