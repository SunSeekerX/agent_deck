//go:build !mygo_noinspector

package shell

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type devNetworkPanelState struct {
	open, onlyErrors, revealSecrets bool
	splitRatio, detailSplitRatio    float32
	selectedID, replayingID         uint64
	detailTab                       int
	query                           string
	unsub                           func()
	rev                             *ui.Signal[uint64]
	dirty                           atomic.Bool
	cache                           host.DevNetPanelCache
}

func (a *App) devNetRev() *ui.Signal[uint64] {
	if a.devNet.rev == nil { a.devNet.rev = ui.NewSignal[uint64](0) }
	return a.devNet.rev
}
func (a *App) bumpDevNet() { sig := a.devNetRev(); sig.Set(sig.Peek() + 1) }

func (a *App) initDevNetworkSubscription() {
	if !a.opts.DevMode || a.opts.DisableDesktop { return }
	devnet.InstallDefaultTransport()
	devnet.Enable(true)
	a.stopDevNetworkSubscription()
	a.devNet.cache.SetSubscribed(true)
	a.devNet.unsub = devnet.Subscribe(func() {
		a.devNet.cache.MarkDirty()
		if a.quitting || a.win == nil || a.win.IsDestroyed() || !a.devNet.dirty.CompareAndSwap(false, true) { return }
		time.AfterFunc(250*time.Millisecond, func() {
			a.devNet.dirty.Store(false)
			if !a.quitting && a.win != nil && !a.win.IsDestroyed() { a.win.Update(a.bumpDevNet) }
		})
	})
}
func (a *App) stopDevNetworkSubscription() {
	if a.devNet.unsub != nil { a.devNet.unsub(); a.devNet.unsub = nil }
	a.devNet.dirty.Store(false)
	a.devNet.cache.SetSubscribed(false)
}
func (a *App) ToggleDevNetworkPanel() { a.devNet.open = a.opts.DevMode && !a.devNet.open; uikit.BumpUI() }
func (a *App) registerDevNetworkShortcuts() {
	if a.opts.DevMode { ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyL, uikit.Action(func() { a.devNet.open = !a.devNet.open })) }
}
func (a *App) closeDevNetworkOnEscape() bool {
	open := a.opts.DevMode && a.devNet.open
	a.devNet.open = false
	if open { uikit.BumpUI() }
	return open
}

func (a *App) renderTopBarDevNetworkPill() {
	if !a.opts.DevMode { return }
	type devPillKey struct { total, errs int; rec, open bool; pal string }
	ui.DynamicOn(func() devPillKey {
		_ = a.devNetRev().Get(); _ = uikit.UIRev().Get()
		st := a.devNet.cache.Stats()
		return devPillKey{st.Total, st.Errors, st.Recording, a.devNet.open, a.paletteKey()}
	}, func(k devPillKey) {
		p := a.currentPalette(ui.Current())
		lbl := i18n.Tf("t_devnet_pill_count", i18n.Args{"total": k.total})
		if k.errs > 0 { lbl = i18n.Tf("t_devnet_pill_count_err", i18n.Args{"total": k.total, "errors": k.errs}) }
		uikit.RenderBarPill(p, false, "topbar_dev_net", lbl, i18n.T("t_devnet_pill_tooltip"), pick(!k.rec, p.TextMuted, pick(k.errs > 0, p.Danger, p.Cyan)), pick(k.open, p.AccentSoft, pick(k.errs > 0, p.DangerSoft, s.Transparent)), pick(k.open, p.AccentBorder, pick(k.errs > 0, p.Danger.Alpha(0.35), s.Transparent)), pick(k.open, p.Accent, pick(k.errs > 0, p.Danger, p.TextSecondary)), nil, "", func() { a.devNet.open = !a.devNet.open })
	})
}

func (a *App) renderMainContentWithDevNetwork() {
	ui.DynamicOn(func() bool { _ = uikit.UIRev().Get(); return a.opts.DevMode && a.devNet.open }, func(devOpen bool) {
		if !devOpen { a.renderActiveModuleSlot(); return }
		a.devNet.splitRatio = pick(a.devNet.splitRatio > 10 && a.devNet.splitRatio < 90, a.devNet.splitRatio, float32(62))
		a.devNet.detailSplitRatio = pick(a.devNet.detailSplitRatio > 15 && a.devNet.detailSplitRatio < 85, a.devNet.detailSplitRatio, float32(52))
		sp := ui.SplitVerticalPercent(uikit.BindFloat32(&a.devNet.splitRatio), func() {
			ui.Column().Key("dev_net_main_top").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(a.renderActiveModuleSlot)
		}, a.renderDevNetworkPanel).Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 170}).Reset(62)
		sp.Key("dev_net_dock_split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	})
}

func (a *App) renderDevNetworkPanel() {
	p0 := a.currentPalette(ui.Current())
	ui.Column().Key("dev_net_panel").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p0.Drawer), s.BorderColor(p0.BorderStrong), s.Overflow(s.Clip), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Row().Key("dev_net_toolbar").Unselectable().Style(s.Width(s.Fill), s.Wrap(true), s.NoShrink(true), s.Padding(5, 10), s.Gap(5), s.Align(s.Center), s.Background(p0.TopBar), s.BorderColor(p0.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text("Network").Style(s.FontSize(p0.FS(12)), s.FontWeight(s.Weight(p0.FW(700))), s.TextColor(p0.Text), s.SingleLine(true), s.NoShrink(true))
			ui.DynamicOn(func() [2]uint64 { return [2]uint64{a.devNetRev().Get(), uikit.UIRev().Get()} }, func(_ [2]uint64) {
				p, st := a.currentPalette(ui.Current()), a.devNet.cache.Stats()
				uikit.RenderPillButton(p, "dn-rec", pick(st.Recording, uikit.IconStop, uikit.IconPlay), i18n.T(pick(st.Recording, "t_devnet_btn_recording", "t_devnet_btn_paused")), st.Recording, func() { devnet.SetRecording(!st.Recording); a.devNet.cache.MarkDirty(); a.bumpDevNet() })
				uikit.RenderPillButton(p, "dn-clr", uikit.IconTrash, i18n.T("t_devnet_btn_clear"), false, func() { devnet.Clear(); a.devNet.selectedID = 0; a.devNet.cache.MarkDirty(); a.bumpDevNet() })
			})
			ui.Row().Style(s.Width(170), s.Height(24), s.Padding(0, 6), s.Align(s.Center), s.Radius(p0.ControlRadius), s.Background(p0.Input), s.BorderWidth(1), s.BorderColor(p0.Border)).Children(func() {
				ui.TextInputBase(uikit.BindString(&a.devNet.query, func(string) { a.bumpDevNet() })).Placeholder(i18n.T("t_devnet_filter_placeholder")).Key("dev_net_filter").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p0.FS(11.5)), s.TextColor(p0.Text)).Label(i18n.T("t_devnet_filter_a11y"))
			})
			ui.DynamicOn(func() [2]uint64 { return [2]uint64{a.devNetRev().Get(), uikit.UIRev().Get()} }, func(_ [2]uint64) {
				p := a.currentPalette(ui.Current())
				view := a.devNet.cache.View(a.devNet.query, a.devNet.onlyErrors, a.devNet.revealSecrets)
				st := view.Stats
				uikit.RenderToggleChip(p, "dn-err", i18n.Tf("t_devnet_filter_only_errors", i18n.Args{"count": st.Errors}), a.devNet.onlyErrors, func() { a.devNet.onlyErrors = !a.devNet.onlyErrors })
				ui.Spacer()
				ui.Textf("%d/%d", len(view.Filtered), st.Total).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true))
				uikit.RenderPillButton(p, "dn-sec", uikit.IconEye, i18n.T(pick(a.devNet.revealSecrets, "t_devnet_btn_plain_headers", "t_devnet_btn_masked")), a.devNet.revealSecrets, func() { a.devNet.revealSecrets = !a.devNet.revealSecrets })
				uikit.RenderIconButton(p, "dn-close", uikit.IconClose, i18n.T("t_devnet_btn_close_tip"), false, func() { a.devNet.open = false })
			})
		})
		ui.DynamicOn(func() [2]uint64 { return [2]uint64{a.devNetRev().Get(), uikit.UIRev().Get()} }, func(_ [2]uint64) {
			p := a.currentPalette(ui.Current())
			view := a.devNet.cache.View(a.devNet.query, a.devNet.onlyErrors, a.devNet.revealSecrets)
			filtered, urls, maxMs := view.Filtered, view.SanitizedURLs, view.MaxMs
			var sel *devnet.Entry
			for i := range filtered {
				if filtered[i].ID == a.devNet.selectedID { sel = &filtered[i]; break }
			}
			if sel == nil && len(filtered) > 0 { sel, a.devNet.selectedID = &filtered[0], filtered[0].ID }
			if len(filtered) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(16)).Children(func() {
					ui.Text(i18n.T(pick(view.TotalAll > 0, "t_devnet_empty_filtered", "t_devnet_empty_title"))).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextSecondary))
				})
				return
			}
			sp := ui.SplitPercent(uikit.BindFloat32(&a.devNet.detailSplitRatio), func() {
				ui.ScrollView().Key("dev_net_list_scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					for idx, e := range filtered {
						entry := e
						bgAttr, hoverAttr := s.Background(s.Transparent), s.Hover(s.Background(p.CardHover))
						if entry.ID == a.devNet.selectedID { bgAttr, hoverAttr = s.Background(p.CardSelected), s.Hover(s.Background(p.CardSelected)) }
						row := ui.ButtonBase().Key(fmt.Sprintf("dn_row_%d", entry.ID)).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.Cursor(s.CursorPointer), s.BorderColor(p.Divider.Alpha(0.5)), s.BorderWidth(0, 0, 1, 0), bgAttr, hoverAttr)
						row.Children(func() {
							bad := entry.Error != "" || entry.StatusCode == 0 || entry.StatusCode >= 500
							uikit.RenderBadge(p, pick(entry.Pending, p.AccentSoft, pick(bad, p.DangerSoft, pick(entry.StatusCode >= 400, p.WarningSoft, p.SuccessSoft))), pick(entry.Pending, p.Accent, pick(bad, p.Danger, pick(entry.StatusCode >= 400, p.Warning, p.Success))), pick(entry.Pending, "...", pick(entry.Error != "" || entry.StatusCode == 0, "ERR", strconv.Itoa(entry.StatusCode))))
							ui.Text(entry.Method).Style(s.Width(40), s.Font(p.Mono()), s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(p.Accent), s.SingleLine(true), s.NoShrink(true))
							ui.Text(urls[idx]).Style(s.Grow(1), s.MinWidth(0), s.Font(p.Mono()), s.FontSize(p.FS(11)), s.TextColor(p.Text), s.SingleLine(true))
							ui.Textf("%.0fms", entry.Timing.TotalMs).Style(s.Width(46), s.Font(p.Mono()), s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true))
							totMs := entry.Timing.TotalMs
							ui.Box().Style(s.Width(52), s.Height(7), s.Radius(3), s.Background(p.SurfaceSub), s.Overflow(s.Clip), s.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
								pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: min(max(float32(2), r.W*float32(totMs/maxMs)), r.W), H: r.H}, p.Accent, 2)
							})
						})
						row.OnClick(uikit.Action(func() { a.devNet.selectedID = entry.ID }))
					}
				})
			}, func() { a.renderDevNetDetail(p, *sel) }).Limits(ui.SplitLimits{FirstMin: 240, SecondMin: 240}).Reset(52)
			sp.Key("dev_net_inner_split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		})
	})
}

func (a *App) renderDevNetDetail(p uikit.Palette, e devnet.Entry) {
	rev := a.devNet.revealSecrets
	ui.Column().Key("dev_net_detail_col").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
		ui.Row().Unselectable().Style(s.Width(s.Fill), s.Wrap(true), s.Padding(5, 8), s.Gap(6), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			for idx, title := range []string{"Headers", "Payload", "Response", "Timing"} {
				tabIdx := idx
				uikit.RenderToggleChip(p, fmt.Sprintf("dn-tab-%d", tabIdx), title, a.devNet.detailTab == tabIdx, func() { a.devNet.detailTab = tabIdx })
			}
			ui.Spacer()
			uikit.RenderPillButton(p, "dn-ai", uikit.IconSparkle, i18n.T("t_devnet_btn_copy_ai"), false, func() { a.copyTextToClipboard(i18n.T("t_devnet_copy_ai_label"), devnet.FormatForAI(e, rev)) })
			uikit.RenderPillButton(p, "dn-curl", uikit.IconCode, "cURL", false, func() { a.copyTextToClipboard(i18n.T("t_devnet_copy_curl_label"), devnet.FormatCurl(e, rev)) })
			rep := a.devNet.replayingID == e.ID
			uikit.RenderPillButton(p, "dn-replay", uikit.IconRefresh, i18n.T(pick(rep, "t_devnet_btn_replaying", "t_devnet_btn_replay")), rep, func() {
				if a.devNet.replayingID == e.ID { return }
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
			})
		})
		ui.ScrollView().Key("dev_net_detail_scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Text(a.devNet.cache.FormatDetail(e, a.devNet.detailTab, rev, i18n.T("t_devnet_body_empty"))).Selectable().Style(s.Padding(10, 12), s.Font(p.Mono()), s.FontSize(p.FS(11.5)), s.FontFeatures("tnum"), s.TextColor(p.Text))
		})
	})
}
