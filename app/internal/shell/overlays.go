package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/syspower"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (maxNotifications = 100; smartAwakeGracePeriod = 30 * time.Second)
type (
	confirmModalState struct {
		Open, Danger                                       bool
		Title, Message, MaskedMessage, Details, ConfirmLabel, RetriggerKey string
		OnConfirm, OnCancel                                func()
		RetriggerRect                                      ui.Rect
	}
	fileLockModalState struct {
		Open, Busy                             bool
		Path, Operation, StatusMsg, RetryLabel string
		Lockers                                []filelock.LockerProcess
		RetryAction                            func() error
	}
	quitModalState struct {
		Open, Busy bool
		Terminals  int
		Retry      bool
		Error      string
		Blockers   []host.QuitBlocker
	}
	notificationEntry struct {
		ID, Category, Title, Body, Level string
		At                               time.Time
		Read                             bool
		OnClick                          func()
	}
	shellHubState struct {
		PaletteOpen, ShortcutsOpen, LangPopoverOpen, NotifyOpen, AwakePopoverOpen, AwakeActive      bool
		PaletteQuery, PaletteCategory, paletteLastKey, palettePreviewID, AwakeReasonKey, AwakeError string
		PaletteSelected, UnreadCount                                                                int
		PaletteInput                                                                                *ui.TextInputElement
		paletteQuerySig                                                                             *ui.Signal[string]
		paletteSelectedSig                                                                          *ui.Signal[int]
		paletteScroll                                                                               *ui.ScrollState
		palettePreviewCancel                                                                        func()
		paletteCache                                                                                host.CommandPaletteCache
		Notifications                                                                               []notificationEntry
		NotifySeq, PaletteOpenSeq                                                                   uint64
		AwakeTimerUntil, AwakeGraceUntil                                                            time.Time
	}
)

var smartAwakeModuleReason = map[host.ModuleID]string{host.ModuleDisk: "disk", host.ModuleSFTP: "sftp", host.ModuleNetwork: "speed"}

func (a *App) registerShellOverlays() {
	reg := func(id string, kind uistore.OverlayKind, order int, open *bool, render func(uikit.Palette)) {
		a.overlays.Register(host.OverlaySpec{ID: id, Kind: kind, Order: order, SkipRenderWhenClosed: true, IsOpen: func() bool { return *open }, OnEscape: func() bool { *open = false; uikit.BumpUI(); return true }, Render: render})
	}
	a.overlays.Register(host.OverlaySpec{ID: "shell_toasts", Kind: uistore.OverlayPassive, Order: 10, IsOpen: func() bool { return true }, Render: a.renderToastViewport})
	reg("shell_notify_drawer", uistore.OverlayDrawer, 38, &a.hubUI.NotifyOpen, a.renderNotificationDrawer)
	reg("shell_awake_popover", uistore.OverlayModal, 39, &a.hubUI.AwakePopoverOpen, a.renderAwakePopover)
	reg("shell_lang_popover", uistore.OverlayModal, 40, &a.hubUI.LangPopoverOpen, a.renderLanguagePopover)
	reg("shell_shortcuts_modal", uistore.OverlayModal, 42, &a.hubUI.ShortcutsOpen, a.renderShortcutsModal)
	a.overlays.Register(host.OverlaySpec{ID: "shell_command_palette", Kind: uistore.OverlayModal, Order: 44, SkipRenderWhenClosed: true, IsOpen: func() bool { return a.hubUI.PaletteOpen }, OnEscape: func() bool { a.closeCommandPalette(true); return true }, Render: a.renderCommandPaletteModal})
	a.overlays.Register(host.OverlaySpec{ID: "shell_filelock_modal", Kind: uistore.OverlayCritical, Order: 46, SkipRenderWhenClosed: true, IsOpen: func() bool { return a.fileLockModal.Open }, OnEscape: a.handleFileLockEscape, Render: a.renderFileLockModal})
	a.overlays.Register(host.OverlaySpec{ID: "shell_confirm_modal", Kind: uistore.OverlayCritical, Order: 48, SkipRenderWhenClosed: true, IsOpen: func() bool { return a.confirmModal.Open }, OnEscape: func() bool { a.finishConfirmation(false); return true }, Render: a.renderConfirmModal})
	a.overlays.Register(host.OverlaySpec{ID: "shell_quit_save_modal", Kind: uistore.OverlayCritical, Order: 50, SkipRenderWhenClosed: true, IsOpen: func() bool { return a.quitModal.Open || a.quitModal.Busy }, OnEscape: a.handleQuitModalEscape, Render: a.renderQuitSaveModal})
}
func (a *App) handleFileLockEscape() bool { if a.fileLockModal.Busy { uikit.TriggerDialogMaskShake("filelock"); return true }; a.fileLockModal.Open = false; uikit.BumpUI(); return true }
func (a *App) handleQuitModalEscape() bool { if a.quitModal.Busy { uikit.TriggerDialogMaskShake("quit-save"); return true }; a.cancelPendingQuit(); return true }
func (a *App) cancelPalettePreview() { fn := a.hubUI.palettePreviewCancel; a.hubUI.palettePreviewCancel, a.hubUI.palettePreviewID = nil, ""; onClick(fn != nil, fn) }
func (a *App) closeCommandPalette(revert bool) {
	a.hubUI.PaletteOpen = false
	a.hubUI.paletteCache.Invalidate()
	if revert { a.cancelPalettePreview() } else { a.hubUI.palettePreviewCancel, a.hubUI.palettePreviewID = nil, "" }
	uikit.BumpUI()
}
func (a *App) closeHubPopovers() { a.cancelPalettePreview(); a.hubUI.PaletteOpen, a.hubUI.ShortcutsOpen, a.hubUI.AwakePopoverOpen, a.hubUI.NotifyOpen, a.hubUI.LangPopoverOpen = false, false, false, false, false }
func (a *App) togglePopover(flag *bool)  { open := !*flag; a.closeHubPopovers(); *flag = open; uikit.BumpUI() }
func (a *App) OpenShortcutsModal()       { a.closeHubPopovers(); a.hubUI.ShortcutsOpen = true; uikit.BumpUI() }
func (a *App) ToggleNotificationCenter() { a.togglePopover(&a.hubUI.NotifyOpen) }
func (a *App) Confirm(s host.ConfirmSpec) {
	if !s.Danger && a.confirmModal.Open && s.RetriggerKey != "" && a.confirmModal.RetriggerKey == s.RetriggerKey { a.finishConfirmation(true); return }
	a.finishConfirmation(false)
	a.confirmModal = confirmModalState{Open: true, Danger: s.Danger, Title: s.Title, Message: s.Message, MaskedMessage: s.MaskedMessage, Details: s.Details, ConfirmLabel: s.ConfirmLabel, OnConfirm: s.OnConfirm, OnCancel: s.OnCancel, RetriggerRect: pick(s.Danger, ui.Rect{}, s.RetriggerRect), RetriggerKey: pick(s.Danger, "", s.RetriggerKey)}
	uikit.BumpUI()
}
func (a *App) finishConfirmation(accepted bool) { if !a.confirmModal.Open { return }; fn := pick(accepted, a.confirmModal.OnConfirm, a.confirmModal.OnCancel); a.confirmModal = confirmModalState{}; uikit.BumpUI(); if fn != nil { fn() } }
func (a *App) OpenFileLock(s host.FileLockSpec) { a.fileLockModal = fileLockModalState{Open: true, Path: s.Path, Operation: s.Operation, RetryLabel: s.RetryLabel, RetryAction: s.RetryAction}; a.InspectAndShowFileLocks(s.Path); uikit.BumpUI() }
func (a *App) resetPaletteSelectionAndScroll() {
	a.hubUI.PaletteSelected = 0
	if a.hubUI.paletteSelectedSig != nil && a.hubUI.paletteSelectedSig.Peek() != 0 { a.hubUI.paletteSelectedSig.Set(0) }
	if a.hubUI.paletteScroll != nil { a.hubUI.paletteScroll.ScrollTo(0, 0) }
}
func (a *App) SetPaletteQuery(q string) {
	a.hubUI.PaletteQuery = q
	if a.hubUI.paletteQuerySig != nil && a.hubUI.paletteQuerySig.Peek() != q { a.hubUI.paletteQuerySig.Set(q) }
	a.resetPaletteSelectionAndScroll()
	uikit.BumpUI()
}
func (a *App) OpenCommandPalette() { a.OpenCommandPaletteWithQuery("") }
func (a *App) OpenCommandPaletteWithQuery(initialQuery string) {
	a.closeHubPopovers()
	a.hubUI.paletteCache.Invalidate()
	a.hubUI.PaletteOpenSeq++
	a.hubUI.PaletteOpen, a.hubUI.PaletteQuery, a.hubUI.PaletteCategory, a.hubUI.paletteLastKey = true, initialQuery, "all", "all\x00"
	a.resetPaletteSelectionAndScroll()
	if a.hubUI.paletteQuerySig != nil { a.hubUI.paletteQuerySig.Set(initialQuery) }
	if a.hubUI.PaletteInput != nil && a.hubUI.PaletteInput.Valid() { uikit.ReplaceAndSelectAllInput(a.hubUI.PaletteInput, initialQuery) }
	a.TrackFeature(string(telemetry.CategoryShortcut), "shell.command_palette.open", string(a.activeModule), nil)
	uikit.BumpUI()
}

func (a *App) notifySpec(s host.NotificationSpec) {
	title, body := strings.TrimSpace(s.Title), strings.TrimSpace(s.Body)
	if title == "" {
		if body == "" { return }
		title, body = body, ""
	}
	now, lvl := time.Now(), strings.ToLower(strings.TrimSpace(s.Level))
	a.hubUI.NotifySeq++
	id, lvl := fmt.Sprintf("ntf-%d-%d", now.UnixMilli(), a.hubUI.NotifySeq), pick(lvl == "success" || lvl == "warning" || lvl == "error", lvl, "info")
	if len(a.hubUI.Notifications) >= maxNotifications && !a.hubUI.Notifications[maxNotifications-1].Read { a.hubUI.UnreadCount = max(0, a.hubUI.UnreadCount-1) }
	a.hubUI.Notifications = append([]notificationEntry{{ID: id, Category: firstNonEmpty(strings.ToLower(strings.TrimSpace(s.Category)), "system"), Title: title, Body: body, Level: lvl, At: now, OnClick: s.OnClick}}, a.hubUI.Notifications[:min(len(a.hubUI.Notifications), maxNotifications-1)]...)
	a.hubUI.UnreadCount++
	dedupeID := strings.TrimSpace(s.ID)
	if a.isMainWindowInteractable() || a.opts.DisableDesktop {
		spec := host.ToastSpec{ID: pick(dedupeID != "", dedupeID, "hub-"+id), Title: title, Description: body, Kind: firstNonEmpty(strings.ToLower(strings.TrimSpace(s.ToastKind)), lvl), Timeout: pick(s.Timeout > 0, s.Timeout, 3800*time.Millisecond)}
		if s.OnClick != nil { spec.Action, spec.OnAction = firstNonEmpty(s.ActionLabel, i18n.T("t_shell_notify_action_view")), func() { a.markNotificationRead(id); s.OnClick() } }
		a.Toast(spec)
	} else {
		if a.cfg.NotifyDesktop && !a.opts.Demo {
			opts := mygo.NotificationOptions{ID: "agent-deck-" + pick(dedupeID != "", dedupeID, id), Title: title, Body: firstNonEmpty(body, title), Silent: s.Silent}
			onActivate := func() { a.UpdateUI(func() { a.ShowAndFocus(); a.markNotificationRead(id); onClick(s.OnClick != nil, s.OnClick) }) }
			if a.desktopNotifyHook != nil { a.desktopNotifyHook(opts, onActivate) } else { n := mygo.NewNotification(opts); n.OnClick(onActivate); go func() { _ = n.Show() }() }
		}
		if s.FlashFrame && !a.opts.Demo && !a.opts.DisableDesktop && !a.hidden.Load() && a.win != nil { a.win.FlashFrame(true) }
	}
	uikit.BumpUI()
}
func (a *App) markNotificationRead(id string) {
	for i := range a.hubUI.Notifications {
		if a.hubUI.Notifications[i].ID == id && !a.hubUI.Notifications[i].Read { a.hubUI.Notifications[i].Read, a.hubUI.UnreadCount = true, max(0, a.hubUI.UnreadCount-1); uikit.BumpUI(); return }
	}
}

func (a *App) SetAwakeMode(mode string) {
	m := strings.ToLower(strings.TrimSpace(mode))
	a.cfg.AwakeMode, a.hubUI.AwakeTimerUntil = pick(m == appcfg.AwakeModeOff || m == appcfg.AwakeModeAlways, m, appcfg.AwakeModeSmart), time.Time{}
	a.hubUI.AwakeGraceUntil = pick(a.cfg.AwakeMode == appcfg.AwakeModeOff, time.Time{}, a.hubUI.AwakeGraceUntil)
	a.SaveConfigAsync(); a.evaluateSmartAwakeAt(time.Now()); a.WakeScheduler(); uikit.BumpUI()
}
func (a *App) StartAwakeTimer(d time.Duration) {
	now := time.Now()
	a.hubUI.AwakeTimerUntil = pick(d > 0, now.Add(d), time.Time{})
	a.evaluateSmartAwakeAt(now); a.WakeScheduler(); uikit.BumpUI()
}
func (a *App) releaseAwakeOnQuit() {
	a.hubUI.AwakeTimerUntil, a.hubUI.AwakeGraceUntil, a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey, a.hubUI.AwakeError = time.Time{}, time.Time{}, false, "", ""
	a.awakeTimerUntilUnix.Store(0); a.awakeGraceUntilUnix.Store(0)
	if !a.opts.Demo && !a.opts.DisableDesktop { _ = syspower.ClearAwake() }
}
func (a *App) evaluateSmartAwakeAt(now time.Time) bool {
	prevActive, prevReason, prevErr := a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey, a.hubUI.AwakeError
	want, reason, nextTimer, nextGrace := host.EvaluateSmartAwake(now, a.cfg.NormalizedAwakeMode(), a.hubUI.AwakeTimerUntil, a.hubUI.AwakeGraceUntil, smartAwakeGracePeriod, a.registry, smartAwakeModuleReason)
	a.hubUI.AwakeTimerUntil, a.hubUI.AwakeGraceUntil, a.hubUI.AwakeReasonKey = nextTimer, nextGrace, reason
	a.awakeTimerUntilUnix.Store(pick(!nextTimer.IsZero(), nextTimer.Unix(), int64(0)))
	a.awakeGraceUntilUnix.Store(pick(!nextGrace.IsZero(), nextGrace.Unix(), int64(0)))
	if want != a.hubUI.AwakeActive || a.hubUI.AwakeError != "" {
		if !a.opts.Demo && !a.opts.DisableDesktop {
			if err := pick(want, func() error { return syspower.SetAwake(false) }, syspower.ClearAwake)(); err != nil { a.hubUI.AwakeError = err.Error(); return true }
		}
		a.hubUI.AwakeActive, a.hubUI.AwakeError = want, ""
	}
	return a.hubUI.AwakeActive != prevActive || a.hubUI.AwakeReasonKey != prevReason || a.hubUI.AwakeError != prevErr
}

func (a *App) renderStatusBarAwakePill(p uikit.Palette) {
	rem := max(time.Until(a.hubUI.AwakeTimerUntil), 0)
	lbl, dot, bg, bd, fg := i18n.T(pick(a.cfg.NormalizedAwakeMode() == appcfg.AwakeModeOff, "t_shell_awake_pill_off", "t_shell_awake_pill_smart")), p.TextMuted, style.Transparent, style.Transparent, p.TextSecondary
	if a.hubUI.AwakeActive && rem > 0 { lbl, dot, bg, bd, fg = i18n.Tf("t_shell_awake_pill_timer", i18n.Args{"left": formatCountdown(rem)}), p.Warning, p.WarningSoft, p.Warning, p.Warning } else if a.hubUI.AwakeActive || a.hubUI.AwakePopoverOpen { lbl, dot, bg, bd, fg = pick(a.hubUI.AwakeActive, i18n.T("t_shell_awake_pill_active"), lbl), pick(a.hubUI.AwakeActive, p.Success, dot), p.AccentSoft, p.AccentBorder, p.Accent }
	uikit.RenderBarPill(p, true, "sb-awake", lbl, lbl, dot, bg, bd, fg, uikit.IconBolt, "", func() { a.togglePopover(&a.hubUI.AwakePopoverOpen) })
}
func (a *App) renderNotifyPill(p uikit.Palette, compact bool, key string) {
	u, nLbl := a.hubUI.UnreadCount, i18n.T("t_shell_notify_pill_label")
	uikit.RenderBarPill(p, compact, key, nLbl, nLbl, style.Transparent, pick(a.hubUI.NotifyOpen, p.AccentSoft, pick(u > 0, p.Card, style.Transparent)), pick(a.hubUI.NotifyOpen, p.AccentBorder, pick(u > 0, p.Danger.Alpha(0.38), style.Transparent)), pick(a.hubUI.NotifyOpen, p.Accent, pick(u > 0, p.Text, p.TextSecondary)), uikit.IconBell, pick(u > 99, "99+", pick(u > 0, fmt.Sprintf("%d", u), "")), a.ToggleNotificationCenter)
}

func confirmRetriggerHit(r ui.Rect, pt ui.Point) bool { return r.W > 0 && r.H > 0 && pt.X >= r.X-4 && pt.X <= r.X+r.W+4 && pt.Y >= r.Y-4 && pt.Y <= r.Y+r.H+4 }

func (a *App) renderSheet(p uikit.Palette, key string, z, mode int, w, maxH float32, title string, icon *ui.SVG, onBack, body func()) { a.renderSheetWithMask(p, key, z, mode, w, maxH, title, icon, onBack, nil, ui.Rect{}, nil, body) }
func (a *App) renderSheetWithMask(p uikit.Palette, key string, z, mode int, w, maxH float32, title string, icon *ui.SVG, onBack func(), maskOpts *uikit.DialogMaskLockOptions, r ui.Rect, onRetrigger, body func()) {
	c := ui.Current()
	ui.Overlay(func() {
		var mask *uikit.DialogMaskLock
		if maskOpts != nil { mask = uikit.NewDialogMaskLock(key, *maskOpts) }
		bgAttrs := []style.Attr{style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.ZIndex(z)}
		if mode != 2 { bgAttrs = append(bgAttrs, style.Background(p.Backdrop), uikit.BackdropMotion) }
		bg := ui.Box().Key(key + "-back").Style(bgAttrs...)
		bg.OnPointer(func(ev ui.PointerEvent) { if onRetrigger != nil && ev.Kind == ui.PointerPress && ev.Button == 0 && confirmRetriggerHit(r, ev.Window) { uikit.Action(onRetrigger)() } })
		if mask != nil { mask.BindBackdrop(bg) }
		if onRetrigger != nil && r.W > 0 && r.H > 0 {
			hx, hy := max(float32(0), r.X-4), max(float32(0), r.Y-4)
			hot := ui.Box().Key(key+"-retrigger").Style(style.Position(style.Absolute), style.Left(hx), style.Top(hy), style.Width(r.W+(r.X-hx)+4), style.Height(r.H+(r.Y-hy)+4), style.Radius(6), style.ZIndex(z), style.Cursor(style.CursorPointer), style.Hover(style.Background(p.DangerSoft.Alpha(0.55)), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.65))))
			hot.OnPointer(func(ev ui.PointerEvent) { if ev.Kind == ui.PointerPress && ev.Button == 0 { uikit.Action(onRetrigger)() } })
		}
		if mask != nil { mask.RenderHint(p, z) }
		newPanel := func() ui.Element {
			pAttrs := []style.Attr{style.Width(w), style.Overflow(style.Clip), style.ZIndex(z + 1)}
			if maxH > 0 { pAttrs = append(pAttrs, style.MaxHeight(pick(mask != nil, uikit.OverlayMaxHeightLockedFunc(c, maxH, 24), uikit.OverlayMaxHeightFunc(c, maxH, 24)))) }
			panel := ui.Column().Key(key + "-panel").Selectable().Style(pAttrs...).Modal().Role(ui.RoleDialog).Label(title)
			if mask != nil { mask.BindPanel(panel) } else if onBack != nil { panel.OnPressOutside(uikit.Action(onBack)) }
			return panel
		}
		fill := func() {
			if icon != nil {
				ui.Row().Unselectable().Style(style.Padding(9, 13), style.Gap(7), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
					ui.Icon(icon).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(title).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
					if onBack != nil { uikit.RenderIconButton(p, key+"-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, onBack) }
				})
			}
			body()
		}
		if mode >= 2 {
			posAttrs := []style.Attr{style.Position(style.Absolute), style.InsetEnd(pick(mode == 3, float32(10), float32(14))), pick(mode == 3, a.drawerTransition(), uikit.ModalMotion)}
			if mode == 3 { posAttrs = append(posAttrs, style.Top(effectiveTopBarHeight(c.TitleBar().Peek())+8), style.Bottom(10)) } else if a.inConversation() { posAttrs = append(posAttrs, style.Top(effectiveTopBarHeight(c.TitleBar().Peek())+6)) } else { posAttrs = append(posAttrs, style.Bottom(max(float32(statusBarH), p.FS(statusBarH))+6)) }
			uikit.StyleFloatingPanel(newPanel().Style(posAttrs...), p, pick(mode == 3, float32(14), float32(12)), true).Children(fill)
			return
		}
		wrapAttrs := []style.Attr{style.Position(style.Absolute), style.Left(0), style.Right(0), style.ZIndex(z + 1), uikit.ModalMotion}
		if mode == 1 { wrapAttrs = append(wrapAttrs, style.Top(max(float32(54), uikit.OverlaySafeTop(c)+6)), style.Align(style.Center)) } else { wrapAttrs = append(wrapAttrs, style.Top(uikit.OverlaySafeTop(c)), style.Bottom(pick(mask != nil, uikit.DialogMaskHintReserve, float32(0))), style.Padding(8, 12, 12, 12), style.Align(style.Center), style.Justify(style.Center)) }
		ui.Column().Style(wrapAttrs...).PassThrough(true).Children(func() { uikit.StyleFloatingPanel(newPanel(), p, 13, false).Children(fill) })
	})
}
func renderModalFooter(p uikit.Palette, body func()) { ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.Wrap(true), style.BorderWidth(1, 0, 0, 0)).Children(body) }
func rowBtnVisualAttrs(p uikit.Palette, selected, card bool) []style.Attr {
	if selected { return []style.Attr{style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder)} }
	if card { return []style.Attr{style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Hover(style.Background(p.CardHover))} }
	return []style.Attr{style.BorderWidth(1), style.BorderColor(style.Transparent), style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.Border))}
}
func renderRowBtn(p uikit.Palette, key, title, sub, badge string, icon *ui.SVG, selected, card bool, onTap func()) ui.Element { return renderRowBtnCore(p, key, title, sub, badge, icon, card, selected, nil, onTap) }
func renderRowBtnCore(p uikit.Palette, key, title, sub, badge string, icon *ui.SVG, card, selected bool, isSel func() bool, onTap func()) ui.Element {
	attrs := []style.Attr{style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Justify(style.Start), style.Align(style.Center), style.Gap(8), style.Cursor(style.CursorPointer)}
	if isSel != nil {
		attrs = append(attrs, style.BorderWidth(1), style.Background(func() style.Color { return pick(isSel(), p.AccentSoft, style.Transparent) }), style.BorderColor(func() style.Color { return pick(isSel(), p.AccentBorder, style.Transparent) }), style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.Border)))
	} else { attrs = append(attrs, rowBtnVisualAttrs(p, selected, card)...) }
	row := ui.ButtonBase().Key(key).Style(attrs...).Label(title)
	if isSel != nil { row.Selected(isSel) }
	fgFn := func() style.Color { return pick(pick(isSel != nil, isSel, func() bool { return selected })(), p.Accent, p.Text) }
	row.Children(func() {
		if icon != nil { ui.Icon(icon).Style(uikit.SizeAttr(14, 14), style.TextColor(fgFn), style.NoShrink(true)) }
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
			ui.Text(title).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fgFn), style.SingleLine(true))
			if sub != "" { ui.Text(sub).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.MaxLines(2)) }
		})
		if badge != "" { uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, badge) }
	})
	if onTap != nil { row.OnClick(uikit.Action(onTap)) }
	return row
}

func (a *App) renderToastViewport(_ uikit.Palette) {
	ui.ToastViewportBase(func(vp ui.Element) {
		vp.Style(style.Position(style.Absolute), style.Bottom(36), style.InsetEnd(16), style.Align(style.End), style.Gap(8)).
			OverlayShortcut(ui.Cmd|ui.Alt, ui.KeyP, uikit.Action(func() { if !a.isTerminalFocused() { host.TogglePrivacyMask(a) } }))
	}, func(tb ui.ToastParts) {
		uikit.RenderToast(a.currentPalette(ui.Current()), tb, a.cfg.PrivacyMask)
	})
}
func (a *App) confirmText(raw, masked string) func() string {
	return func() string {
		_ = uikit.ChromeRev().Get()
		if !a.cfg.PrivacyMask { return raw }
		if masked != "" { return masked }
		return privacy.MaskFreeText(raw)
	}
}
func (a *App) renderConfirmModal(_ uikit.Palette) {
	ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); r := a.confirmModal.RetriggerRect; return fmt.Sprintf("%s|%s|%s|%v|%.1f,%.1f,%.1f,%.1f|%s", a.confirmModal.Title, a.confirmModal.Message, a.confirmModal.Details, a.confirmModal.Danger, r.X, r.Y, r.W, r.H, a.paletteKey()) }, func(_ string) {
		p := a.currentPalette(ui.Current())
		confirmMask := uikit.DialogMaskLockOptions{Strict: a.confirmModal.Danger, OnClose: uikit.Action(func() { a.finishConfirmation(false) })}
		retrigRect, retrigFn := ui.Rect{}, func() { a.finishConfirmation(true) }
		if a.confirmModal.Danger { retrigFn = nil } else { retrigRect = a.confirmModal.RetriggerRect }
		a.renderSheetWithMask(p, "confirm", 48, 0, a.modalWidth(420, 32), 0, a.confirmModal.Title, nil, func() { a.finishConfirmation(false) }, &confirmMask, retrigRect, retrigFn, func() {
			ui.Column().Style(style.Padding(16, 18), style.Gap(8)).Children(func() {
				ui.Text(a.confirmText(a.confirmModal.Title, "")).Style(style.FontSize(p.FS(14.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
				ui.Text(a.confirmText(a.confirmModal.Message, a.confirmModal.MaskedMessage)).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextSecondary))
				if a.confirmModal.Details != "" {
					ui.ScrollView().Style(style.Height(160), style.Width(style.Fill)).Children(func() {
						ui.Text(a.confirmText(a.confirmModal.Details, "")).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
					})
				}
			})
			renderModalFooter(p, func() {
				ui.Spacer()
				uikit.RenderPillButton(p, "cfm-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() { a.finishConfirmation(false) })
				lbl := firstNonEmpty(a.confirmModal.ConfirmLabel, i18n.T("t_modals_action_confirm"))
				if a.confirmModal.Danger { uikit.RenderDangerAction(p, "cfm-ok", uikit.IconCheck, lbl, func() { a.finishConfirmation(true) }) } else { uikit.RenderPrimaryAction(p, "cfm-ok", uikit.IconCheck, lbl, func() { a.finishConfirmation(true) }) }
			})
		})
	})
}

func (a *App) handlePossibleFileLockError(err error, fallbackPath, op string, retryFn func() error) {
	if lockErr, ok := filelock.AsFileLockError(err); ok {
		a.fileLockModal = fileLockModalState{Open: true, Path: firstNonEmpty(lockErr.Path, fallbackPath), Operation: firstNonEmpty(lockErr.Operation, op), Lockers: lockErr.Lockers, StatusMsg: i18n.FormatError(lockErr), RetryLabel: i18n.T("t_common_filelock_kill_and_retry"), RetryAction: retryFn}
		uikit.BumpUI()
	} else if err != nil {
		a.pushToast(i18n.Tf("t_common_op_failed", i18n.Args{"op": op}), i18n.FormatError(err), "error")
	}
}
func (a *App) InspectAndShowFileLocks(targetPath string) { a.runFileLock(targetPath, "t_common_filelock_inspecting", nil, false) }
func (a *App) runFileLock(path, statusKey string, kill []filelock.LockerProcess, retry bool) {
	if strings.TrimSpace(path) == "" { return }
	retryFn := a.fileLockModal.RetryAction
	a.fileLockModal.Open, a.fileLockModal.Path, a.fileLockModal.Busy, a.fileLockModal.StatusMsg = true, path, true, i18n.T(statusKey)
	uikit.BumpUI()
	go func() {
		ended, failed := 0, []string(nil)
		if len(kill) > 0 {
			for _, r := range filelock.TerminateLockers(kill, true) {
				if r.Success { ended++ } else if r.Error != "" { failed = append(failed, fmt.Sprintf("PID %d: %s", r.PID, r.Error)) }
			}
			time.Sleep(250 * time.Millisecond)
		}
		rem, err := filelock.InspectFileLocks(path)
		var rErr error
		if len(kill) > 0 && retry && retryFn != nil && len(rem) == 0 { rErr = retryFn() }
		a.UpdateUI(func() {
			a.fileLockModal.Busy, a.fileLockModal.Lockers = false, rem
			switch {
			case len(kill) == 0 && err != nil: a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_inspect_err", i18n.Args{"err": i18n.FormatError(err)})
			case len(kill) == 0: a.fileLockModal.StatusMsg = pick(len(rem) == 0, i18n.T("t_common_filelock_none_found"), i18n.Tf("t_common_filelock_found_count", i18n.Args{"count": len(rem)}))
			case rErr != nil: a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_retry_failed", i18n.Args{"err": i18n.FormatError(rErr)})
			case len(failed) > 0: a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_partial_failed", i18n.Args{"ended": ended, "errors": strings.Join(failed, "; ")})
			case len(rem) > 0: a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_remaining_status", i18n.Args{"ended": ended, "remaining": len(rem)})
			default:
				retried := retry && retryFn != nil
				a.fileLockModal.Open, a.fileLockModal.StatusMsg = !retried, i18n.Tf("t_common_filelock_released_status", i18n.Args{"ended": ended})
				a.pushToast(i18n.T(pick(retried, "t_common_filelock_unlocked_retried", "t_common_filelock_released_toast")), filepath.Base(path), "success")
			}
		})
	}()
}
func (a *App) renderFileLockModal(_ uikit.Palette) {
	ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); return fmt.Sprintf("%s|%v|%d|%s|%s", a.fileLockModal.Path, a.fileLockModal.Busy, len(a.fileLockModal.Lockers), a.fileLockModal.StatusMsg, a.paletteKey()) }, func(_ string) {
		p := a.currentPalette(ui.Current())
		closeFL := func() { a.fileLockModal.Open = a.fileLockModal.Busy }
		a.renderSheetWithMask(p, "filelock", 46, 0, a.modalWidth(540, 40), 520, i18n.Tf("t_modals_filelock_title", i18n.Args{"file": filepath.Base(a.fileLockModal.Path)}), uikit.IconAlert, closeFL, &uikit.DialogMaskLockOptions{Strict: true}, ui.Rect{}, nil, func() {
			var killable []filelock.LockerProcess
			ui.Column().Style(style.Padding(12, 16), style.Gap(8), style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Text(a.fileLockModal.Path+"\n"+a.fileLockModal.StatusMsg).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))
				if len(a.fileLockModal.Lockers) == 0 && !a.fileLockModal.Busy {
					ui.Text(i18n.T("t_modals_filelock_no_lockers")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Success))
				} else if len(a.fileLockModal.Lockers) > 0 {
					ui.ScrollView().Style(style.MaxHeight(220)).Children(func() {
						for _, proc := range a.fileLockModal.Lockers {
							pr := proc
							canKill := !pr.Critical && !pr.IsSelf
							if canKill { killable = append(killable, pr) }
							renderRowBtn(p, fmt.Sprintf("flp-%d", pr.PID), pr.DisplayLabel(), "", pick(canKill, i18n.T("t_modals_filelock_kill_process"), ""), uikit.IconStop, false, true, func() {
								if canKill { a.runFileLock(a.fileLockModal.Path, "t_common_filelock_terminating", []filelock.LockerProcess{pr}, false) }
							})
						}
					})
				}
			})
			renderModalFooter(p, func() {
				uikit.RenderPillButton(p, "fl-recheck", uikit.IconRefresh, i18n.T("t_modals_filelock_recheck"), false, func() { a.InspectAndShowFileLocks(a.fileLockModal.Path) })
				ui.Spacer()
				uikit.RenderPillButton(p, "fl-dismiss", nil, i18n.T("t_modals_action_close"), false, closeFL)
				if len(killable) > 0 && !a.fileLockModal.Busy {
					killCopy := append([]filelock.LockerProcess(nil), killable...)
					uikit.RenderDangerAction(p, "fl-kill-all", uikit.IconBolt, firstNonEmpty(a.fileLockModal.RetryLabel, i18n.T("t_modals_filelock_kill_all")), func() { a.runFileLock(a.fileLockModal.Path, "t_common_filelock_terminating", killCopy, a.fileLockModal.RetryAction != nil) })
				}
			})
		})
	})
}

func (a *App) renderQuitSaveModal(_ uikit.Palette) {
	ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); return fmt.Sprintf("%v|%d|%d|%s|%s", a.quitModal.Busy, a.quitModal.Terminals, len(a.quitModal.Blockers), a.quitModal.Error, a.paletteKey()) }, func(_ string) {
		p := a.currentPalette(ui.Current())
		if n := a.quitModal.Terminals; n > 0 {
			title := i18n.T("t_nav_tray_quit")
			a.renderSheetWithMask(p, "quit-terminals", 50, 0, a.modalWidth(460, 40), 0, title, uikit.IconTerminal, a.cancelPendingQuit, &uikit.DialogMaskLockOptions{Strict: true}, ui.Rect{}, nil, func() {
				ui.Column().Style(style.Padding(20), style.Gap(10)).Children(func() {
					ui.Text(i18n.Tf("t_config_exit_terminals", i18n.Args{"count": n})).Style(style.FontSize(p.FS(13)), style.TextColor(p.Text))
				})
				renderModalFooter(p, func() {
					ui.Spacer()
					uikit.RenderPillButton(p, "q-keep-terminals", nil, i18n.T("t_config_exit_keep_open"), false, a.cancelPendingQuit)
					uikit.RenderDangerAction(p, "q-close-terminals", uikit.IconClose, title, a.confirmTerminalQuit)
				})
			})
			return
		}
		a.renderSheetWithMask(p, "quit-save", 50, 0, a.modalWidth(540, 56), 0, i18n.T("t_config_exit_title"), nil, nil, &uikit.DialogMaskLockOptions{Strict: true}, ui.Rect{}, nil, func() {
			ui.Column().Style(style.Padding(20), style.Gap(10)).Children(func() {
				ui.Text(i18n.T("t_config_exit_title")).Style(style.FontSize(p.FS(16)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
				ui.Text(i18n.T(pick(a.quitModal.Busy, "t_config_exit_busy", "t_config_exit_message"))).Style(style.FontSize(p.FS(13)), style.TextColor(pick(a.quitModal.Busy, p.TextSecondary, p.Text)))
				if !a.quitModal.Busy {
					var lines []string
					if a.quitModal.Error != "" { lines = append(lines, a.quitModal.Error) }
					for _, b := range a.quitModal.Blockers {
						if b.Reason != "" { lines = append(lines, fmt.Sprintf("• [%s] %s", b.ModuleID, b.Reason)) }
					}
					if len(lines) > 0 { ui.Text(strings.Join(lines, "\n")).Style(style.FontSize(p.FS(12)), style.TextColor(pick(a.quitModal.Error != "", p.Danger, p.Warning))) }
				}
			})
			if !a.quitModal.Busy {
				renderModalFooter(p, func() {
					if !host.HasWaitOnlyBlocker(a.quitModal.Blockers) {
						uikit.RenderPrimaryAction(p, "q-retry", uikit.IconRefresh, i18n.T("t_config_exit_retry"), func() {
							for _, b := range a.quitModal.Blockers {
								if b.RetrySave != nil { if err := b.RetrySave(); err != nil { a.quitModal.Error = err.Error(); return } }
							}
							a.quitBlockersBypass = true
							a.requestSavedQuit(true)
						})
						uikit.RenderPillButton(p, "q-export", uikit.IconDownload, i18n.T("t_config_exit_export"), false, a.exportUnsavedSettings)
					}
					uikit.RenderPillButton(p, "q-cancel", nil, i18n.T("t_config_exit_keep_open"), false, a.cancelPendingQuit)
					if !host.HasWaitOnlyBlocker(a.quitModal.Blockers) {
						uikit.RenderDangerAction(p, "q-discard", uikit.IconClose, i18n.T("t_config_exit_discard"), func() {
							a.quitModal.Open = false
							a.Confirm(host.ConfirmSpec{Title: i18n.T("t_config_exit_discard_title"), Message: i18n.T("t_config_exit_discard_message"), ConfirmLabel: i18n.T("t_config_exit_discard"), Danger: true, OnConfirm: a.discardAndQuit, OnCancel: a.cancelPendingQuit})
						})
					}
				})
			}
		})
	})
}

func normalizePaletteCategory(it host.CommandAction) string {
	cat := strings.TrimSpace(it.Category)
	lower := strings.ToLower(cat)
	switch {
	case lower == "module" || lower == "agent" || lower == "action": return lower
	case strings.EqualFold(cat, i18n.T("t_palette_cat_module")): return "module"
	case strings.EqualFold(cat, i18n.T("t_palette_cat_agent")) || strings.HasPrefix(it.ID, "agents.") || strings.HasPrefix(it.ID, "agent:"): return "agent"
	case strings.EqualFold(cat, i18n.T("t_palette_cat_action")): return "action"
	case strings.HasSuffix(it.ID, ".open"): return "module"
	default: return "action"
	}
}
func (a *App) CollectCommandPaletteItems() []host.CommandAction {
	ws := a.isWorkspaceMode()
	items := []host.CommandAction{{ID: pick(ws, "mod:console", "mod:workspace"), Category: "module", Title: i18n.T(pick(ws, "t_palette_mod_switch_console", "t_palette_mod_switch_workspace")), Badge: i18n.T(pick(ws, "t_palette_cat_module", "t_palette_cat_workspace")), Keywords: "workspace console editor", Icon: pick(ws, uikit.IconAgents, uikit.IconCode), Priority: 98, Execute: func() { if ws { a.showConsole() } else { a.SetSidebarMode("workspace") } }}}
	for idx, f := range a.registry.All() {
		if m := f.Meta(); !m.Hidden {
			id := m.ID
			items = append(items, host.CommandAction{ID: "mod:" + string(id), Category: "module", Title: m.DisplayLabel(), Subtitle: m.DisplayDescription(), Badge: firstNonEmpty(m.ShortcutHint, i18n.T("t_palette_cat_module")), Keywords: string(id) + " " + string(m.Group), Icon: m.Icon, Priority: 92 - idx, Execute: func() { a.SetActiveModule(id) }})
		}
	}
	for _, cmd := range a.registry.CollectCommands() {
		cmd.Category = normalizePaletteCategory(cmd)
		items = append(items, cmd)
	}
	return append(items,
		host.CommandAction{ID: "act:refresh", Category: "action", Title: i18n.T("t_palette_act_refresh_all"), Badge: "Ctrl+R", Keywords: "refresh scan", Icon: uikit.IconRefresh, Priority: 65, Execute: func() { a.RefreshAll() }},
		host.CommandAction{ID: "act:privacy", Category: "action", Title: i18n.T(pick(a.cfg.PrivacyMask, "t_palette_act_privacy_disable", "t_palette_act_privacy_enable")), Subtitle: i18n.T("t_palette_act_privacy_desc"), LanguageNeutralName: "Toggle Privacy Mode", Badge: "Ctrl+Alt+P", Keywords: "privacy mask hide screenshot oauth email key secret", Icon: pick(a.cfg.PrivacyMask, uikit.IconEyeOff, uikit.IconEye), Priority: 64, Execute: func() { host.TogglePrivacyMask(a) }},
		host.CommandAction{ID: "act:appearance", Category: "action", Title: i18n.T("t_palette_act_cycle_appearance"), Badge: "Ctrl+Shift+D", Keywords: "theme light dark", Icon: uikit.IconThemeAuto, Priority: 62, Execute: func() { a.CycleAppearance() }},
		host.CommandAction{ID: "act:notify", Category: "action", Title: i18n.T("t_palette_act_notifications"), Keywords: "alerts notifications", Icon: uikit.IconBell, Priority: 60, Execute: func() { a.ToggleNotificationCenter() }},
		host.CommandAction{ID: "act:keys", Category: "action", Title: i18n.T("t_palette_act_shortcuts"), Badge: "?", Keywords: "keys shortcuts", Icon: uikit.IconSliders, Priority: 58, Execute: func() { a.OpenShortcutsModal() }},
		host.CommandAction{ID: "act:always_on_top", Category: "action", Title: i18n.T("t_shell_cmd_always_on_top"), LanguageNeutralName: "Toggle Window Always on Top", Keywords: "pin top window float always on top", Icon: uikit.IconPin, Priority: 56, Execute: func() { a.SetAlwaysOnTop(!a.IsAlwaysOnTop()) }},
		host.CommandAction{ID: "act:fullscreen", Category: "action", Title: i18n.T("t_shell_cmd_fullscreen"), LanguageNeutralName: "Toggle Window Fullscreen", Badge: "F11", Keywords: "fullscreen maximize window", Icon: uikit.IconMaximize, Priority: 55, Execute: func() { a.ToggleFullScreen() }},
		host.CommandAction{ID: "act:quake", Category: "action", Title: i18n.T("t_shell_cmd_quake"), LanguageNeutralName: "Toggle Quake Drop-Down Terminal", Badge: a.cfg.Terminal.QuakeShortcut, Keywords: "quake dropdown terminal shell", Icon: uikit.IconTerminal, Priority: 54, Execute: func() {
			if td, ok := host.LookupService[host.TerminalCommandDispatchPort](a.services); ok { td.ToggleQuakeTerminal() }
		}},
		host.CommandAction{ID: "act:restore_closed", Category: "action", Title: i18n.T("t_shell_cmd_restore_closed"), LanguageNeutralName: "Restore Last Closed Terminal", Badge: "Ctrl+Shift+T", Keywords: "undo reopen restore closed terminal pane", Icon: uikit.IconHistory, Priority: 53, Execute: func() { a.Navigate(host.ModuleTerminal, "restore_closed") }},
		host.CommandAction{ID: "act:quit", Category: "action", Title: i18n.T("t_nav_tray_quit"), LanguageNeutralName: "Quit AgentDeck", Keywords: "quit exit", Icon: uikit.IconClose, Priority: 20, Execute: a.quitApp},
	)
}
func filterAndRankCommands(items []host.CommandAction, category, query string) []host.CommandAction { return host.FilterAndRankCommands(items, category, query, 60) }
func (a *App) resolvePaletteState() (isCLI bool, hits []host.CommandAction, rawCmd, sum string, valErr error, td host.TerminalCommandDispatchPort, hasTD bool) {
	sh := &a.hubUI
	trimmedQ := strings.TrimSpace(sh.PaletteQuery)
	isCLI = strings.HasPrefix(trimmedQ, ">")
	td, hasTD = host.LookupService[host.TerminalCommandDispatchPort](a.services)
	if isCLI {
		a.cancelPalettePreview()
		rawCmd = strings.TrimSpace(strings.TrimPrefix(trimmedQ, ">"))
		if rawCmd != "" && hasTD { sum, valErr = td.ValidateTerminalCommandLine(rawCmd) }
		return
	}
	hits = sh.paletteCache.Resolve(a.EffectiveLocale(), a.isWorkspaceMode(), a.registry.Version(), sh.PaletteCategory, sh.PaletteQuery, 60, a.CollectCommandPaletteItems)
	if key := sh.PaletteCategory + "\x00" + sh.PaletteQuery; key != sh.paletteLastKey { sh.paletteLastKey, sh.PaletteSelected = key, 0 }
	sh.PaletteSelected = pick(len(hits) == 0, 0, min(sh.PaletteSelected, max(0, len(hits)-1)))
	return
}
func (a *App) executePaletteHit(hit host.CommandAction) {
	if a.hubUI.palettePreviewID != "" && a.hubUI.palettePreviewID != hit.ID { a.cancelPalettePreview() }
	a.closeCommandPalette(false)
	onClick(hit.Execute != nil, hit.Execute)
}
func (a *App) executePaletteCLI(rawCmd string, valErr error, td host.TerminalCommandDispatchPort, hasTD bool) {
	if rawCmd == "" || !hasTD || valErr != nil { return }
	a.closeCommandPalette(false)
	if err := td.DispatchTerminalCommandLine(rawCmd); err != nil { a.pushToast(i18n.T("t_palette_title"), err.Error(), "error") }
}
func (a *App) executePaletteEnter() {
	isCLI, hits, rawCmd, _, valErr, td, hasTD := a.resolvePaletteState()
	if isCLI { a.executePaletteCLI(rawCmd, valErr, td, hasTD); return }
	if len(hits) > 0 { a.executePaletteHit(hits[a.hubUI.PaletteSelected]) }
}
func (a *App) movePaletteSelection(delta int) {
	sh := &a.hubUI
	isCLI, hits, _, _, _, _, _ := a.resolvePaletteState()
	if isCLI || len(hits) == 0 { return }
	sh.PaletteSelected = (sh.PaletteSelected + delta + len(hits)) % len(hits)
	if sh.paletteSelectedSig != nil { sh.paletteSelectedSig.Set(sh.PaletteSelected) }
}
func (a *App) syncPalettePreview(hits []host.CommandAction, idx int) {
	sh := &a.hubUI
	if !sh.PaletteOpen || len(hits) == 0 || idx < 0 || idx >= len(hits) { a.cancelPalettePreview(); return }
	if sel := hits[idx]; sel.ID != sh.palettePreviewID {
		a.cancelPalettePreview()
		if sel.OnPreview != nil { sel.OnPreview(); sh.palettePreviewCancel, sh.palettePreviewID = sel.OnCancelPreview, sel.ID }
	}
}
func (a *App) handlePaletteTextKey(k ui.TextKey) bool {
	switch k.Key {
	case ui.KeyDown: a.movePaletteSelection(1); return true
	case ui.KeyUp: a.movePaletteSelection(-1); return true
	case ui.KeyEnter: uikit.Action(a.executePaletteEnter)(); return true
	case ui.KeyEscape: a.closeCommandPalette(true); return true
	}
	return false
}
func (a *App) renderPaletteCLIMode(pal uikit.Palette, rawCmd, sum string, valErr error, td host.TerminalCommandDispatchPort, hasTD bool) {
	ui.Column().Style(style.Padding(10, 14), style.Gap(8), style.BorderColor(pal.Divider), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		if rawCmd == "" { ui.Text(i18n.T("t_shell_palette_cli_hint")).Style(style.FontSize(pal.FS(12)), style.TextColor(pal.TextMuted)) } else if valErr != nil {
			ui.Row().Key("sh-pal-cli-err").Style(style.Width(style.Fill), style.Padding(10, 12), style.Radius(8), style.Gap(8), style.Align(style.Center), style.Background(pal.DangerSoft), style.BorderWidth(1), style.BorderColor(pal.Danger.Alpha(0.4))).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(pal.Danger), style.NoShrink(true))
				ui.Text(i18n.Tf("t_shell_palette_cli_err", i18n.Args{"err": valErr.Error()})).Style(style.FontSize(pal.FS(12)), style.TextColor(pal.Danger), style.Grow(1))
			})
		} else { renderRowBtn(pal, "sh-pal-cli-run", i18n.Tf("t_shell_palette_cli_preview", i18n.Args{"summary": firstNonEmpty(sum, rawCmd)}), i18n.T("t_shell_palette_cli_exec"), "Enter", uikit.IconTerminal, true, true, func() { a.executePaletteCLI(rawCmd, valErr, td, hasTD) }) }
	})
}
func (a *App) renderCommandPaletteModal(p uikit.Palette) {
	sh := &a.hubUI
	qSig, selSig, scroll := ui.NewSignal(sh.PaletteQuery), ui.NewSignal(sh.PaletteSelected), ui.NewScrollState()
	sh.paletteQuerySig, sh.paletteSelectedSig, sh.paletteScroll = qSig, selSig, scroll
	ui.OnCleanup(func() {
		if sh.paletteQuerySig == qSig { sh.paletteQuerySig = nil }
		if sh.paletteSelectedSig == selSig { sh.paletteSelectedSig = nil }
		if sh.paletteScroll == scroll { sh.paletteScroll = nil }; sh.PaletteInput = nil
	})
	a.renderSheet(p, "palette", 44, 1, a.modalWidth(640, 56), 0, i18n.T("t_palette_title"), nil, func() { a.closeCommandPalette(true) }, func() {
		ui.Shortcut(0, ui.KeyEnter, uikit.Action(a.executePaletteEnter))
		ui.Shortcut(0, ui.KeyDown, func() { a.movePaletteSelection(1) })
		ui.Shortcut(0, ui.KeyUp, func() { a.movePaletteSelection(-1) })
		ui.Row().Unselectable().Style(style.Padding(10, 14), style.Gap(8), style.Align(style.Center), style.Background(p.Card)).Children(func() {
			ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
			inp := ui.TextInputBase(qSig).Placeholder(i18n.T("t_palette_placeholder")).OnChange(func() { sh.PaletteQuery = qSig.Peek(); a.resetPaletteSelectionAndScroll(); uikit.BumpUI() }).OnSubmit(uikit.Action(a.executePaletteEnter)).OnTextKey(a.handlePaletteTextKey)
			inp.Key("sh-pal-input").Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(13.5)), style.TextColor(p.Text)).Label(i18n.T("t_palette_title"))
			uikit.AutoFocusAndSelectAll(inp)
			sh.PaletteInput = inp
			uikit.RenderIconButton(p, "sh-pal-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() { a.closeCommandPalette(true) })
		})
		ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); return fmt.Sprintf("%d|%v|%s|%s|%s", sh.PaletteOpenSeq, a.cfg.PrivacyMask, sh.PaletteQuery, sh.PaletteCategory, a.paletteKey()) }, func(_ string) {
			pal := a.currentPalette(ui.Current())
			isCLI, hits, rawCmd, sum, valErr, td, hasTD := a.resolvePaletteState()
			if isCLI { a.renderPaletteCLIMode(pal, rawCmd, sum, valErr, td, hasTD); return }
			ui.Row().Unselectable().Style(style.Padding(6, 14), style.Gap(5), style.Wrap(true), style.Align(style.Center), style.Background(pal.TopBar), style.BorderColor(pal.Divider), style.BorderWidth(1, 0, 1, 0)).Children(func() {
				for _, cat := range [][2]string{{"all", "t_palette_cat_all"}, {"module", "t_palette_cat_module"}, {"agent", "t_palette_cat_agent"}, {"action", "t_palette_cat_action"}} {
					catID := cat[0]
					uikit.RenderToggleChip(pal, "sh-pal-cat-"+catID, i18n.T(cat[1]), sh.PaletteCategory == catID, func() { sh.PaletteCategory = catID; a.resetPaletteSelectionAndScroll() })
				}
				ui.Spacer()
				ui.Text(i18n.Tf("t_palette_result_count", i18n.Args{"count": len(hits)})).Style(style.FontSize(pal.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(pal.TextMuted), style.SingleLine(true))
			})
			rowEls := make([]ui.Element, len(hits))
			sv := ui.ScrollView().Key("sh-pal-scroll").Style(style.MaxHeight(360), style.Padding(6, 8))
			uikit.AttachResponsiveWheelScroll(sv, scroll)
			sv.Children(func() {
				if len(hits) == 0 { ui.Text(i18n.T("t_palette_empty_title")).Style(style.Padding(20), style.FontSize(pal.FS(12.5)), style.TextColor(pal.TextMuted)) }
				for idx, hit := range hits {
					hIdx, h := idx, hit
					rowEls[hIdx] = renderRowBtnCore(pal, fmt.Sprintf("sh-pal-%d-%s", hIdx, h.ID), h.Title, h.Subtitle, h.Badge, pick(h.Icon != nil, h.Icon, uikit.IconBolt), false, false, func() bool { return selSig.Get() == hIdx }, func() { sh.PaletteSelected = hIdx; a.executePaletteHit(h) })
				}
			})
			ui.Effect(func() { a.applyPaletteSelectionEffect(hits, rowEls, selSig.Get(), scroll) })
			ui.Row().Unselectable().Style(style.Padding(6, 14), style.Background(pal.TopBar), style.BorderColor(pal.Divider), style.BorderWidth(1, 0, 0, 0)).Children(func() { ui.Text(i18n.T("t_shell_palette_cli_hint")).Style(style.FontSize(pal.FS(10.5)), style.TextColor(pal.TextMuted), style.SingleLine(true)) })
		})
	})
}
func (a *App) applyPaletteSelectionEffect(hits []host.CommandAction, rowEls []ui.Element, idx int, scroll *ui.ScrollState) {
	if len(hits) == 0 { a.cancelPalettePreview(); scroll.ScrollTo(0, 0); return }
	if idx < 0 || idx >= len(hits) { idx = 0 }
	a.syncPalettePreview(hits, idx)
	if idx == 0 { scroll.ScrollTo(0, 0); return }
	if rowEls[idx].Valid() { rowEls[idx].ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true}) }
}

func (a *App) renderShortcutsModal(p uikit.Palette) {
	a.renderSheet(p, "shortcuts", 42, 0, a.modalWidth(520, 48), 500, i18n.T("t_shortcuts_title"), uikit.IconSliders, func() { a.hubUI.ShortcutsOpen = false }, func() {
		ui.Column().Style(style.Padding(12, 16), style.Gap(7)).Children(func() {
			for i, it := range [][2]string{{"Ctrl+K", "t_shortcuts_item_palette"}, {"Ctrl+Alt+P", "t_shortcuts_item_privacy"}, {"Ctrl+/ · ?", "t_shortcuts_item_cheatsheet"}, {"Ctrl+F · /", "t_shortcuts_item_search"}, {"Ctrl+,", "t_shortcuts_item_settings"}, {"Ctrl+Shift+D", "t_shortcuts_item_appearance"}, {"Ctrl+R", "t_shortcuts_item_refresh"}, {"Ctrl++ / - / 0", "t_shortcuts_item_zoom"}, {"Esc", "t_shortcuts_item_escape"}} {
				ui.Row().Key(fmt.Sprintf("sh-ki-%d", i)).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Text(i18n.T(it[1])).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary), style.Grow(1))
					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, it[0])
				})
			}
		})
	})
}
func (a *App) renderLanguagePopover(p uikit.Palette) {
	setLang := func(tag string) { a.SetLanguage(tag); a.hubUI.LangPopoverOpen = false }
	a.renderSheet(p, "lang", 40, 2, 240, 420, i18n.T("t_settings_lang_title"), uikit.IconGlobe, func() { a.hubUI.LangPopoverOpen = false }, func() {
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 8)).Children(func() {
			isAuto, active := a.cfg.NormalizedLanguage() == "auto", a.EffectiveLocale()
			uikit.RenderPillButton(p, "lang-auto", uikit.IconGlobe, i18n.T("t_settings_lang_follow_system"), isAuto, func() { setLang("auto") })
			for _, loc := range i18n.SupportedLocales {
				tag := loc.Tag
				renderRowBtn(p, "lang-"+tag, loc.NativeName, "", tag, nil, !isAuto && active == tag, false, func() { setLang(tag) })
			}
		})
	})
}
func (a *App) renderAwakePopover(_ uikit.Palette) {
	ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); return fmt.Sprintf("%s|%s|%s|%d|%s", a.cfg.NormalizedAwakeMode(), a.hubUI.AwakeReasonKey, a.hubUI.AwakeError, int(max(time.Until(a.hubUI.AwakeTimerUntil), 0)/time.Second), a.paletteKey()) }, func(_ string) {
		p := a.currentPalette(ui.Current())
		a.renderSheet(p, "awake", 39, 2, 330, 0, i18n.T("t_shell_awake_title"), uikit.IconBolt, func() { a.hubUI.AwakePopoverOpen = false }, func() {
			mode, rem := a.cfg.NormalizedAwakeMode(), max(time.Until(a.hubUI.AwakeTimerUntil), 0)
			reason := pick(a.hubUI.AwakeReasonKey == "timer", i18n.Tf("t_shell_awake_reason_timer", i18n.Args{"left": formatCountdown(rem)}), pick(a.hubUI.AwakeReasonKey != "", i18n.T("t_shell_awake_reason_"+a.hubUI.AwakeReasonKey), i18n.T(pick(mode == appcfg.AwakeModeOff, "t_shell_awake_reason_off", "t_shell_awake_reason_idle"))))
			ui.Column().Style(style.Padding(12, 14), style.Gap(10)).Children(func() {
				ui.Text(reason).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				if a.hubUI.AwakeError != "" { ui.Text(a.hubUI.AwakeError).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger)) }
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true)).Children(func() {
					for _, m := range [][2]string{{appcfg.AwakeModeOff, "t_shell_awake_mode_off"}, {appcfg.AwakeModeSmart, "t_shell_awake_mode_smart"}, {appcfg.AwakeModeAlways, "t_shell_awake_mode_always"}} {
						mv := m[0]
						uikit.RenderToggleChip(p, "sh-aw-"+mv, i18n.T(m[1]), rem == 0 && mode == mv, func() { a.SetAwakeMode(mv) })
					}
					for i, d := range []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour} {
						dur := d
						uikit.RenderPillButton(p, fmt.Sprintf("sh-aw-t%d", i), uikit.IconHistory, i18n.T([]string{"t_shell_awake_timer_30m", "t_shell_awake_timer_1h", "t_shell_awake_timer_2h"}[i]), false, func() { a.StartAwakeTimer(dur) })
					}
					if rem > 0 { uikit.RenderPillButton(p, "sh-aw-cancel", uikit.IconClose, i18n.T("t_shell_awake_timer_cancel"), true, func() { a.StartAwakeTimer(0) }) }
				})
			})
		})
	})
}
func (a *App) markAllNotificationsRead() {
	for i := range a.hubUI.Notifications { a.hubUI.Notifications[i].Read = true }
	a.hubUI.UnreadCount = 0
}
func (a *App) activateNotification(it notificationEntry) {
	a.markNotificationRead(it.ID)
	if it.OnClick != nil { a.hubUI.NotifyOpen = false; it.OnClick() }
}
func (a *App) renderNotificationDrawer(p uikit.Palette) {
	sh := &a.hubUI
	a.renderSheet(p, "sh-notify", 38, 3, a.modalWidth(400, 20), 0, i18n.T("t_shell_notify_title"), uikit.IconBell, func() { sh.NotifyOpen = false }, func() {
		ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); return fmt.Sprintf("%d|%d", len(sh.Notifications), sh.UnreadCount) }, func(_ string) {
			if len(sh.Notifications) > 0 {
				ui.Row().Unselectable().Style(style.Padding(6, 12), style.Gap(6), style.Background(p.TopBar), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
					if sh.UnreadCount > 0 { uikit.RenderPillButton(p, "sh-ntf-read", uikit.IconCheck, i18n.T("t_shell_notify_mark_all_read"), false, a.markAllNotificationsRead) }
					uikit.RenderPillButton(p, "sh-ntf-clr", uikit.IconTrash, i18n.T("t_shell_notify_clear"), false, func() { sh.Notifications, sh.UnreadCount = nil, 0 })
				})
			}
		})
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Padding(10, 12)).Children(func() {
			ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); uikit.TrackChrome(); return fmt.Sprintf("%d|%d|%d|%v", sh.NotifySeq, sh.UnreadCount, len(sh.Notifications), a.cfg.PrivacyMask) }, func(_ string) {
				if len(sh.Notifications) == 0 { ui.Text(i18n.T("t_shell_notify_empty_title")).Style(style.Padding(28), style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted)) }
				now := time.Now()
				for _, item := range sh.Notifications {
					it := item
					renderRowBtn(p, "sh-ntf-"+it.ID, pick(a.cfg.PrivacyMask, privacy.MaskFreeText(it.Title), it.Title), pick(a.cfg.PrivacyMask, privacy.MaskFreeText(it.Body), it.Body), i18n.FormatRelativeTime(it.At, now), nil, false, true, func() { a.activateNotification(it) })
				}
			})
		})
	})
}
func formatCountdown(d time.Duration) string {
	sec := int((max(d, 0) + 500*time.Millisecond) / time.Second)
	return pick(sec >= 3600, fmt.Sprintf("%d:%02d:%02d", sec/3600, (sec%3600)/60, sec%60), fmt.Sprintf("%02d:%02d", (sec%3600)/60, sec%60))
}
