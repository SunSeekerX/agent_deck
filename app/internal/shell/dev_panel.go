//go:build !mygo_noinspector

package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

type devNetworkPanelState struct {
	open, onlyErrors, revealSecrets bool
	splitRatio, detailSplitRatio    float32
	selectedID, replayingID         uint64
	detailTab                       int
	query                           string
	unsub                           func()
}

func (a *App) initDevNetworkSubscription() {
	if !a.opts.DevMode || a.opts.DisableDesktop {
		return
	}
	devnet.InstallDefaultTransport()
	devnet.Enable(true)
	a.stopDevNetworkSubscription()
	a.devNet.unsub = devnet.Subscribe(func() {
		if !a.quitting && a.win != nil && !a.win.IsDestroyed() {
			a.win.Invalidate()
		}
	})
}
func (a *App) stopDevNetworkSubscription() {
	if a.devNet.unsub != nil {
		a.devNet.unsub()
		a.devNet.unsub = nil
	}
}
func (a *App) ToggleDevNetworkPanel() { a.devNet.open = a.opts.DevMode && !a.devNet.open }
func (a *App) handleDevNetworkShortcut(c *ui.Context) {
	onClick(a.opts.DevMode && c.Shortcut(ui.Cmd|ui.Shift, ui.KeyL), func() { a.devNet.open = !a.devNet.open })
}
func (a *App) closeDevNetworkOnEscape() bool {
	open := a.opts.DevMode && a.devNet.open
	a.devNet.open = false
	return open
}

func (a *App) renderTopBarDevNetworkPill(c *ui.Context, p uikit.Palette) {
	if !a.opts.DevMode {
		return
	}
	st := devnet.StatsSummary()
	lbl := pick(st.Errors > 0, i18n.Tf("t_devnet_pill_count_err", i18n.Args{"total": st.Total, "errors": st.Errors}), i18n.Tf("t_devnet_pill_count", i18n.Args{"total": st.Total}))
	onClick(renderBarPill(c, p, false, "topbar_dev_net", lbl, i18n.T("t_devnet_pill_tooltip"), pick(!st.Recording, p.TextMuted, pick(st.Errors > 0, p.Danger, p.Cyan)), pick(a.devNet.open, p.AccentSoft, pick(st.Errors > 0, p.DangerSoft, ui.Transparent)), pick(a.devNet.open, p.AccentBorder, pick(st.Errors > 0, p.Danger.Alpha(0.35), ui.Transparent)), pick(a.devNet.open, p.Accent, pick(st.Errors > 0, p.Danger, p.TextSecondary)), nil, ""), func() { a.devNet.open = !a.devNet.open })
}

func (a *App) renderMainContentWithDevNetwork(c *ui.Context, p uikit.Palette) {
	if !a.opts.DevMode || !a.devNet.open {
		a.renderActiveModule(c, p)
		return
	}
	a.devNet.splitRatio = pick(a.devNet.splitRatio > 10 && a.devNet.splitRatio < 90, a.devNet.splitRatio, float32(62))
	a.devNet.detailSplitRatio = pick(a.devNet.detailSplitRatio > 15 && a.devNet.detailSplitRatio < 85, a.devNet.detailSplitRatio, float32(52))
	ui.SplitVerticalPercent(c.Key("dev_net_dock_split"), &a.devNet.splitRatio,
		func() {
			ui.Column(c.Key("dev_net_main_top")).Fill().MinHeight(0).Children(func() { a.renderActiveModule(c, p) })
		},
		func() { a.renderDevNetworkPanel(c, p) },
	).SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 170}).SplitReset(62).Grow(1).MinHeight(0).FillWidth()
}

func (a *App) renderDevNetworkPanel(c *ui.Context, p uikit.Palette) {
	all, st, q := devnet.Snapshot(), devnet.StatsSummary(), strings.ToLower(strings.TrimSpace(a.devNet.query))
	var filtered []devnet.Entry
	var sel *devnet.Entry
	maxMs := 1.0
	for _, e := range all {
		if (a.devNet.onlyErrors && !e.IsError()) || (q != "" && !strings.Contains(strings.ToLower(fmt.Sprintf("%s %s %s %d %s", e.Source, e.Method, e.URL, e.StatusCode, e.Error)), q)) {
			continue
		}
		filtered, maxMs = append(filtered, e), max(maxMs, e.Timing.TotalMs)
		if e.ID == a.devNet.selectedID {
			sel = &filtered[len(filtered)-1]
		}
	}
	if sel == nil && len(filtered) > 0 {
		sel, a.devNet.selectedID = &filtered[0], filtered[0].ID
	}
	ui.Column(c.Key("dev_net_panel")).Fill().Background(p.Drawer).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderStrong).Clip().Children(func() {
		ui.Row(c.Key("dev_net_toolbar")).Unselectable().FillWidth().Wrap().Shrink(0).Padding(5, 10).Gap(5).AlignItems(ui.Center).Background(p.TopBar).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			ui.Text(c, "Network").FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)
			onClick(uikit.RenderPillButton(c, p, "dn-rec", pick(st.Recording, uikit.IconStop, uikit.IconPlay), i18n.T(pick(st.Recording, "t_devnet_btn_recording", "t_devnet_btn_paused")), st.Recording), func() { devnet.SetRecording(!st.Recording) })
			onClick(uikit.RenderPillButton(c, p, "dn-clr", uikit.IconTrash, i18n.T("t_devnet_btn_clear"), false), func() { devnet.Clear(); a.devNet.selectedID = 0 })
			ui.Row(c).Width(170).Height(24).Padding(0, 6).AlignItems(ui.Center).Radius(p.ControlRadius).Background(p.Input).Border(1, p.Border).Children(func() {
				ui.TextInputBase(c.Key("dev_net_filter"), &a.devNet.query).Grow(1).MinWidth(0).FontSize(p.FS(11.5)).TextColor(p.Text).Placeholder(i18n.T("t_devnet_filter_placeholder")).Label(i18n.T("t_devnet_filter_a11y"))
			})
			onClick(uikit.RenderToggleChip(c, p, "dn-err", i18n.Tf("t_devnet_filter_only_errors", i18n.Args{"count": st.Errors}), a.devNet.onlyErrors), func() { a.devNet.onlyErrors = !a.devNet.onlyErrors })
			ui.Spacer(c)
			ui.Textf(c, "%d/%d", len(filtered), st.Total).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine().Shrink(0)
			onClick(uikit.RenderPillButton(c, p, "dn-sec", uikit.IconEye, i18n.T(pick(a.devNet.revealSecrets, "t_devnet_btn_plain_headers", "t_devnet_btn_masked")), a.devNet.revealSecrets), func() { a.devNet.revealSecrets = !a.devNet.revealSecrets })
			onClick(uikit.RenderIconButton(c, p, "dn-close", uikit.IconClose, i18n.T("t_devnet_btn_close_tip"), false), func() { a.devNet.open = false })
		})
		if len(filtered) == 0 {
			ui.Column(c).Fill().Center().Padding(16).Children(func() {
				ui.Text(c, i18n.T(pick(len(all) > 0, "t_devnet_empty_filtered", "t_devnet_empty_title"))).FontSize(p.FS(12.5)).TextColor(p.TextSecondary)
			})
			return
		}
		ui.SplitPercent(c.Key("dev_net_inner_split"), &a.devNet.detailSplitRatio, func() {
			ui.Scroll(c.Key("dev_net_list_scroll")).Fill().Children(func() {
				for _, e := range filtered {
					row := ui.ButtonBase(c.Key(fmt.Sprintf("dn_row_%d", e.ID))).FillWidth().Height(28).Padding(0, 8).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.5))
					row.Background(pick(e.ID == a.devNet.selectedID, p.CardSelected, pick(row.Hovered(), p.CardHover, ui.Transparent)))
					row.Children(func() {
						bad := e.Error != "" || e.StatusCode == 0 || e.StatusCode >= 500
						uikit.RenderBadge(c, p, pick(e.Pending, p.AccentSoft, pick(bad, p.DangerSoft, pick(e.StatusCode >= 400, p.WarningSoft, p.SuccessSoft))), pick(e.Pending, p.Accent, pick(bad, p.Danger, pick(e.StatusCode >= 400, p.Warning, p.Success))), pick(e.Pending, "...", pick(e.Error != "" || e.StatusCode == 0, "ERR", strconv.Itoa(e.StatusCode))))
						ui.Text(c, e.Method).Width(40).Font(p.Mono()).FontSize(p.FS(10.5)).FontWeight(p.MonoFW(700)).TextColor(p.Accent).SingleLine().Shrink(0)
						ui.Text(c, devnet.SanitizeURL(e.URL, a.devNet.revealSecrets)).Grow(1).MinWidth(0).Font(p.Mono()).FontSize(p.FS(11)).TextColor(p.Text).SingleLine()
						ui.Text(c, fmt.Sprintf("%.0fms", e.Timing.TotalMs)).Width(46).Font(p.Mono()).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine().Shrink(0)
						ui.Box(c).Width(52).Height(7).Radius(3).Background(p.SurfaceSub).Clip().Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
							pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: min(max(float32(2), r.W*float32(e.Timing.TotalMs/maxMs)), r.W), H: r.H}, p.Accent, 2)
						})
					})
					onClick(row.Clicked(), func() { a.devNet.selectedID = e.ID })
				}
			})
		}, func() { a.renderDevNetDetail(c, p, *sel) }).SplitLimits(ui.SplitLimits{FirstMin: 240, SecondMin: 240}).SplitReset(52).Grow(1).MinHeight(0).FillWidth()
	})
}

func (a *App) renderDevNetDetail(c *ui.Context, p uikit.Palette, e devnet.Entry) {
	rev := a.devNet.revealSecrets
	ui.Column(c.Key("dev_net_detail_col")).Fill().Background(p.Canvas).Children(func() {
		ui.Row(c).Unselectable().FillWidth().Wrap().Padding(5, 8).Gap(6).AlignItems(ui.Center).Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			for idx, title := range []string{"Headers", "Payload", "Response", "Timing"} {
				onClick(uikit.RenderToggleChip(c, p, fmt.Sprintf("dn-tab-%d", idx), title, a.devNet.detailTab == idx), func() { a.devNet.detailTab = idx })
			}
			ui.Spacer(c)
			onClick(uikit.RenderPillButton(c, p, "dn-ai", uikit.IconSparkle, i18n.T("t_devnet_btn_copy_ai"), false), func() { a.copyTextToClipboard(i18n.T("t_devnet_copy_ai_label"), devnet.FormatForAI(e, rev)) })
			onClick(uikit.RenderPillButton(c, p, "dn-curl", uikit.IconCode, "cURL", false), func() { a.copyTextToClipboard(i18n.T("t_devnet_copy_curl_label"), devnet.FormatCurl(e, rev)) })
			if rep := a.devNet.replayingID == e.ID; uikit.RenderPillButton(c, p, "dn-replay", uikit.IconRefresh, i18n.T(pick(rep, "t_devnet_btn_replaying", "t_devnet_btn_replay")), rep) && !rep {
				a.devNet.replayingID = e.ID
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					newID, err := devnet.Replay(ctx, e)
					a.UpdateUI(func() {
						a.devNet.replayingID = pick(a.devNet.replayingID == e.ID, uint64(0), a.devNet.replayingID)
						a.devNet.selectedID = pick(newID != 0, newID, a.devNet.selectedID)
						a.pushToast(i18n.T(pick(err != nil, "t_devnet_toast_replay_failed", "t_devnet_toast_replayed")), pick(err != nil, fmt.Sprint(err), e.Method+" "+uikit.TruncateText(devnet.SanitizeURL(e.URL, a.devNet.revealSecrets), 60)), pick(err != nil, "error", "success"))
					})
				}()
			}
		})
		ui.Scroll(c.Key("dev_net_detail_scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Text(c, devnet.FormatDetailTab(e, a.devNet.detailTab, rev, i18n.T("t_devnet_body_empty"))).Selectable().Padding(10, 12).Font(p.Mono()).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.Text)
		})
	})
}
