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
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(8, 14), s.Gap(6)).Children(func() {
		// 1. 单行紧凑顶栏：左侧永久挂载四大子页签，右侧按需渲染删除模式/扫描/清理操作，省出整行垂直高度
		ui.Row().Selectable().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
			tabs := []struct {
				idx     int
				icon    *ui.SVG
				labelFn func() string
				a11yKey string
			}{
				{cleanerTabRegular, uikit.IconBroom, func() string { return i18n.T("t_cleaner_tab_regular") }, "t_cleaner_tab_regular"},
				{cleanerTabArtifacts, uikit.IconFolder, func() string { return fmt.Sprintf("%s (%d)", i18n.T("t_cleaner_tab_artifacts"), len(m.ws.ArtifactHits)) }, "t_cleaner_tab_artifacts"},
				{cleanerTabHeavy, uikit.IconShield, func() string { return i18n.T("t_cleaner_tab_heavy") }, "t_cleaner_tab_heavy"},
				{cleanerTabHistory, uikit.IconHistory, func() string { return i18n.T("t_cleaner_tab_history") }, "t_cleaner_tab_history"},
			}
			activeFG := clnActiveAccentFG(p)
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
				for _, tb := range tabs {
					tabIdx := tb.idx
					ico := tb.icon
					lblFn := tb.labelFn
					btn := ui.ButtonBase().Key(fmt.Sprintf("pb-cln-tab-%d", tabIdx)).Style(
						s.MinHeight(26),
						s.Padding(3, 9),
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
							ui.Icon(ico).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(fg), s.NoShrink(true))
						}
						ui.Text(func() string {
							m.tabRev.Track()
							return lblFn()
						}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
					})
					btn.OnClick(m.tabRev.Action(func() {
						m.ws.Tab = tabIdx
						if tabIdx == cleanerTabHeavy || tabIdx == cleanerTabHistory {
							m.refreshLightMeta()
						}
					}))
				}
			})

			ui.Spacer()

			type cleanerActionKey struct {
				rev        uint64
				listRev    uint64
				tab        int
				scanned    bool
				scanning   bool
				deleteMode string
				safeBytes  int64
				selCnt     int
				selBytes   int64
				locale     string
			}
			ui.DynamicOn(func() cleanerActionKey {
				m.headerRev.Track()
				m.tabRev.Track()
				m.listRev.Track()
				var selCnt int
				var selBytes int64
				switch m.ws.Tab {
				case cleanerTabRegular:
					selCnt, selBytes = m.selectedRegularBytes()
				case cleanerTabArtifacts:
					selCnt, selBytes = m.selectedArtifactBytes()
				}
				return cleanerActionKey{
					rev:        m.headerRev.Peek(),
					listRev:    m.listRev.Peek(),
					tab:        m.ws.Tab,
					scanned:    m.ws.Scanned,
					scanning:   m.ws.Scanning,
					deleteMode: m.ws.cfg.DeleteMode,
					safeBytes:  m.ws.Report.SafeTotalBytes,
					selCnt:     selCnt,
					selBytes:   selBytes,
					locale:     i18n.Active(),
				}
			}, func(ak cleanerActionKey) {
				ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
					modeLbl := i18n.T("t_cleaner_mode_recycle")
					if ak.deleteMode == "permanent" {
						modeLbl = i18n.T("t_cleaner_mode_permanent")
					}
					uikit.RenderPillButton(p, "cln-mode", uikit.IconShield, modeLbl, ak.deleteMode == "recycle", func() {
						if m.ws.cfg.DeleteMode == "recycle" {
							m.ws.cfg.DeleteMode = "permanent"
						} else {
							m.ws.cfg.DeleteMode = "recycle"
						}
						m.saveModuleConfig()
						m.headerRev.Bump()
					})

					uikit.RenderPillButton(p, "cln-scan", uikit.IconRefresh, i18n.T("t_cleaner_btn_scan_now"), ak.scanning, func() {
						m.ScanAllAsync()
					})

					if ak.tab == cleanerTabRegular && ak.scanned && ak.safeBytes > 0 {
						uikit.RenderPrimaryAction(p, "cln-safe-go", uikit.IconSparkle, i18n.Tf("t_cleaner_btn_clean_safe", i18n.Args{"size": formatBytesClean(ak.safeBytes)}), func() {
							m.OpenCleanPreview(true)
						})
					}
					if ak.selCnt > 0 {
						uikit.RenderDangerAction(p, "cln-sel-go", uikit.IconTrash, i18n.Tf("t_cleaner_btn_clean_selected", i18n.Args{"count": ak.selCnt, "size": formatBytesClean(ak.selBytes)}), func() {
							if ak.tab == cleanerTabArtifacts {
								m.RequestCleanSelectedArtifacts()
							} else if ak.tab == cleanerTabRegular {
								m.OpenCleanPreview(false)
							}
						})
					}
				})
			})
		})

		// 1.5 按需态势摘要与进度横幅（无数据时 0 高度占位）
		ui.DynamicOn(func() cleanerHeaderKey {
			m.headerRev.Track()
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
				safeBytes:   m.ws.Report.SafeTotalBytes,
				reviewBytes: m.ws.Report.ReviewTotalBytes,
				freedBytes:  m.ws.cfg.TotalFreedBytes,
				locale:      i18n.Active(),
			}
		}, func(hk cleanerHeaderKey) {
			if hk.scanned || hk.freedBytes > 0 {
				ui.Row().Selectable().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
					if hk.scanned {
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_cleaner_badge_safe_avail", i18n.Args{"size": formatBytesClean(hk.safeBytes)}))
						if hk.reviewBytes > 0 {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_cleaner_badge_review_avail", i18n.Args{"size": formatBytesClean(hk.reviewBytes)}))
						}
					}
					if hk.freedBytes > 0 {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_cleaner_badge_total_freed", i18n.Args{"size": formatBytesClean(hk.freedBytes)}))
					}
				})
			}
			if hk.scanning {
				uikit.RenderBusyLoadingCard(p, "cln-scan-busy", i18n.T("t_cleaner_busy_scanning"), hk.scanStage, "", "", true, m.ws.ScanPct, "", nil)
			} else if hk.cleaning {
				if hk.cancelling {
					uikit.RenderBusyLoadingCard(p, "cln-cancel-busy", i18n.T("t_cleaner_busy_cancelling"), "", "", "", false, 0, "", nil)
				} else {
					uikit.RenderBusyLoadingCard(p, "cln-run-busy", i18n.T("t_cleaner_busy_cleaning"), hk.cleanStage, "", "", true, m.ws.CleanPct, i18n.T("t_common_cancel"), m.CancelActiveClean)
				}
			} else if hk.heavyBusy {
				uikit.RenderBusyLoadingCard(p, "cln-heavy-busy", hk.heavyLabel, i18n.T("t_cleaner_busy_heavy_hint"), "", "", false, 0, "", nil)
			} else if hk.scanErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(9), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)), s.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(hk.scanErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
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
