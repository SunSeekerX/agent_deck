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
	"agent_deck/internal/kit/syspower"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	maxNotifications      = 100
	smartAwakeGracePeriod = 30 * time.Second
)

type (
	confirmModalState struct {
		Open, Danger                          bool
		Title, Message, Details, ConfirmLabel string
		OnConfirm                             func()
	}
	fileLockModalState struct {
		Open, Busy                             bool
		Path, Operation, StatusMsg, RetryLabel string
		Lockers                                []filelock.LockerProcess
		RetryAction                            func() error
	}
	quitModalState struct {
		Open, Busy bool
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
		PaletteOpen, ShortcutsOpen, LangPopoverOpen, NotifyOpen, AwakePopoverOpen, AwakeActive bool
		PaletteQuery, PaletteCategory, paletteLastKey, AwakeReasonKey, AwakeError              string
		PaletteSelected, UnreadCount                                                           int
		PaletteInput                                                                           ui.Handle
		Notifications                                                                          []notificationEntry
		NotifySeq                                                                              uint64
		AwakeTimerUntil, AwakeGraceUntil                                                       time.Time
	}
)

var smartAwakeModuleReason = map[host.ModuleID]string{host.ModuleDisk: "disk", host.ModuleSFTP: "sftp", host.ModuleNetwork: "speed"}

func (a *App) registerShellOverlays() {
	reg := func(id string, kind uistore.OverlayKind, order int, open *bool, render func(*ui.Context, uikit.Palette)) {
		a.overlays.Register(host.OverlaySpec{ID: id, Kind: kind, Order: order, SkipRenderWhenClosed: true, IsOpen: func() bool { return *open }, OnEscape: func() bool { *open = false; return true }, Render: render})
	}
	a.overlays.Register(host.OverlaySpec{ID: "shell_toasts", Kind: uistore.OverlayPassive, Order: 10, IsOpen: func() bool { return true }, Render: a.renderToastViewport})
	reg("shell_notify_drawer", uistore.OverlayDrawer, 38, &a.hubUI.NotifyOpen, a.renderNotificationDrawer)
	reg("shell_awake_popover", uistore.OverlayModal, 39, &a.hubUI.AwakePopoverOpen, a.renderAwakePopover)
	reg("shell_lang_popover", uistore.OverlayModal, 40, &a.hubUI.LangPopoverOpen, a.renderLanguagePopover)
	reg("shell_shortcuts_modal", uistore.OverlayModal, 42, &a.hubUI.ShortcutsOpen, a.renderShortcutsModal)
	reg("shell_command_palette", uistore.OverlayModal, 44, &a.hubUI.PaletteOpen, a.renderCommandPaletteModal)
	a.overlays.Register(host.OverlaySpec{ID: "shell_filelock_modal", Kind: uistore.OverlayCritical, Order: 46, SkipRenderWhenClosed: true, IsOpen: func() bool { return a.fileLockModal.Open }, OnEscape: func() bool { a.fileLockModal.Open = a.fileLockModal.Busy; return true }, Render: a.renderFileLockModal})
	reg("shell_confirm_modal", uistore.OverlayCritical, 48, &a.confirmModal.Open, a.renderConfirmModal)
	a.overlays.Register(host.OverlaySpec{ID: "shell_quit_save_modal", Kind: uistore.OverlayCritical, Order: 50, SkipRenderWhenClosed: true, IsOpen: func() bool { return a.quitModal.Open || a.quitModal.Busy }, OnEscape: func() bool {
		onClick(!a.quitModal.Busy, func() { a.quitModal.Open, a.quitBlockersBypass = false, false })
		return true
	}, Render: a.renderQuitSaveModal})
}

func (a *App) closeHubPopovers() {
	a.hubUI.PaletteOpen, a.hubUI.ShortcutsOpen, a.hubUI.AwakePopoverOpen, a.hubUI.NotifyOpen, a.hubUI.LangPopoverOpen = false, false, false, false, false
}
func (a *App) togglePopover(flag *bool)  { open := !*flag; a.closeHubPopovers(); *flag = open }
func (a *App) OpenShortcutsModal()       { a.closeHubPopovers(); a.hubUI.ShortcutsOpen = true }
func (a *App) ToggleNotificationCenter() { a.togglePopover(&a.hubUI.NotifyOpen) }
func (a *App) Confirm(s host.ConfirmSpec) {
	a.confirmModal = confirmModalState{Open: true, Danger: s.Danger, Title: s.Title, Message: s.Message, Details: s.Details, ConfirmLabel: s.ConfirmLabel, OnConfirm: s.OnConfirm}
}
func (a *App) OpenFileLock(s host.FileLockSpec) {
	a.fileLockModal = fileLockModalState{Open: true, Path: s.Path, Operation: s.Operation, RetryLabel: s.RetryLabel, RetryAction: s.RetryAction}
	a.InspectAndShowFileLocks(s.Path)
}
func (a *App) OpenCommandPalette() {
	a.closeHubPopovers()
	a.hubUI.PaletteOpen, a.hubUI.PaletteQuery, a.hubUI.PaletteCategory, a.hubUI.PaletteSelected, a.hubUI.paletteLastKey = true, "", "all", 0, "all\x00"
	a.hubUI.PaletteInput.SelectAll()
	a.TrackFeature(string(telemetry.CategoryShortcut), "shell.command_palette.open", string(a.activeModule), nil)
}

func (a *App) notifySpec(s host.NotificationSpec) {
	title, body := strings.TrimSpace(s.Title), strings.TrimSpace(s.Body)
	if title == "" {
		if body == "" {
			return
		}
		title, body = body, ""
	}
	now, lvl := time.Now(), strings.ToLower(strings.TrimSpace(s.Level))
	a.hubUI.NotifySeq++
	id, lvl := fmt.Sprintf("ntf-%d-%d", now.UnixMilli(), a.hubUI.NotifySeq), pick(lvl == "success" || lvl == "warning" || lvl == "error", lvl, "info")
	if len(a.hubUI.Notifications) >= maxNotifications && !a.hubUI.Notifications[maxNotifications-1].Read {
		a.hubUI.UnreadCount = max(0, a.hubUI.UnreadCount-1)
	}
	a.hubUI.Notifications = append([]notificationEntry{{ID: id, Category: firstNonEmpty(strings.ToLower(strings.TrimSpace(s.Category)), "system"), Title: title, Body: body, Level: lvl, At: now, OnClick: s.OnClick}}, a.hubUI.Notifications[:min(len(a.hubUI.Notifications), maxNotifications-1)]...)
	a.hubUI.UnreadCount++
	dedupeID := strings.TrimSpace(s.ID)
	if a.isMainWindowInteractable() || a.opts.DisableDesktop {
		spec := host.ToastSpec{ID: pick(dedupeID != "", dedupeID, "hub-"+id), Title: title, Description: body, Kind: firstNonEmpty(strings.ToLower(strings.TrimSpace(s.ToastKind)), lvl), Timeout: pick(s.Timeout > 0, s.Timeout, 3800*time.Millisecond)}
		if s.OnClick != nil {
			spec.Action, spec.OnAction = firstNonEmpty(s.ActionLabel, i18n.T("t_shell_notify_action_view")), func() { a.markNotificationRead(id); s.OnClick() }
		}
		a.Toast(spec)
	} else {
		if a.cfg.NotifyDesktop && !a.opts.Demo {
			opts := mygo.NotificationOptions{ID: "agent-deck-" + pick(dedupeID != "", dedupeID, id), Title: title, Body: firstNonEmpty(body, title), Silent: s.Silent}
			onActivate := func() { a.UpdateUI(func() { a.ShowAndFocus(); a.markNotificationRead(id); onClick(s.OnClick != nil, s.OnClick) }) }
			if a.desktopNotifyHook != nil {
				a.desktopNotifyHook(opts, onActivate)
			} else {
				n := mygo.NewNotification(opts)
				n.OnClick(onActivate)
				go func() { _ = n.Show() }()
			}
		}
		if s.FlashFrame && !a.opts.Demo && !a.opts.DisableDesktop && !a.hidden.Load() && a.win != nil {
			a.win.FlashFrame(true)
		}
	}
}
func (a *App) markNotificationRead(id string) {
	for i := range a.hubUI.Notifications {
		if a.hubUI.Notifications[i].ID == id && !a.hubUI.Notifications[i].Read {
			a.hubUI.Notifications[i].Read, a.hubUI.UnreadCount = true, max(0, a.hubUI.UnreadCount-1)
			return
		}
	}
}

func (a *App) SetAwakeMode(mode string) {
	m := strings.ToLower(strings.TrimSpace(mode))
	a.cfg.AwakeMode, a.hubUI.AwakeTimerUntil = pick(m == appcfg.AwakeModeOff || m == appcfg.AwakeModeAlways, m, appcfg.AwakeModeSmart), time.Time{}
	a.hubUI.AwakeGraceUntil = pick(a.cfg.AwakeMode == appcfg.AwakeModeOff, time.Time{}, a.hubUI.AwakeGraceUntil)
	a.SaveConfigAsync()
	a.evaluateSmartAwakeAt(time.Now())
}
func (a *App) StartAwakeTimer(d time.Duration) {
	now := time.Now()
	a.hubUI.AwakeTimerUntil = pick(d > 0, now.Add(d), time.Time{})
	a.evaluateSmartAwakeAt(now)
}
func (a *App) releaseAwakeOnQuit() {
	a.hubUI.AwakeTimerUntil, a.hubUI.AwakeGraceUntil, a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey, a.hubUI.AwakeError = time.Time{}, time.Time{}, false, "", ""
	if !a.opts.Demo && !a.opts.DisableDesktop {
		_ = syspower.ClearAwake()
	}
}
func (a *App) evaluateSmartAwakeAt(now time.Time) {
	want, reason := false, ""
	switch mode := a.cfg.NormalizedAwakeMode(); {
	case a.hubUI.AwakeTimerUntil.After(now):
		want, reason = true, "timer"
	case mode == appcfg.AwakeModeAlways:
		a.hubUI.AwakeTimerUntil, want, reason = time.Time{}, true, "always"
	case mode == appcfg.AwakeModeSmart:
		a.hubUI.AwakeTimerUntil = time.Time{}
		for _, f := range a.registry.All() {
			if ap, ok := f.(host.AwakeActivityProvider); ok {
				if active, r := ap.AwakeActivityReason(); active {
					a.hubUI.AwakeGraceUntil, want, reason = now.Add(smartAwakeGracePeriod), true, firstNonEmpty(r, smartAwakeModuleReason[f.ID()], "terminal")
					break
				}
			}
			if m := f.Meta(); m.Loading != nil && m.Loading() {
				a.hubUI.AwakeGraceUntil, want, reason = now.Add(smartAwakeGracePeriod), true, firstNonEmpty(smartAwakeModuleReason[m.ID], "terminal")
				break
			}
		}
		if !want && a.hubUI.AwakeGraceUntil.After(now) {
			want, reason = true, "grace"
		}
	default:
		a.hubUI.AwakeTimerUntil, a.hubUI.AwakeGraceUntil = time.Time{}, time.Time{}
	}
	a.hubUI.AwakeReasonKey = reason
	if want == a.hubUI.AwakeActive && a.hubUI.AwakeError == "" {
		return
	}
	if !a.opts.Demo && !a.opts.DisableDesktop {
		if err := pick(want, func() error { return syspower.SetAwake(false) }, syspower.ClearAwake)(); err != nil {
			a.hubUI.AwakeError = err.Error()
			return
		}
	}
	a.hubUI.AwakeActive, a.hubUI.AwakeError = want, ""
}

func (a *App) renderTopBarAwakeAndNotifyPills(c *ui.Context, p uikit.Palette) {
	rem := max(time.Until(a.hubUI.AwakeTimerUntil), 0)
	lbl, dot, bg, bd, fg := i18n.T(pick(a.cfg.NormalizedAwakeMode() == appcfg.AwakeModeOff, "t_shell_awake_pill_off", "t_shell_awake_pill_smart")), p.TextMuted, ui.Transparent, ui.Transparent, p.TextSecondary
	if a.hubUI.AwakeActive && rem > 0 {
		lbl, dot, bg, bd, fg = i18n.Tf("t_shell_awake_pill_timer", i18n.Args{"left": formatCountdown(rem)}), p.Warning, p.WarningSoft, p.Warning.Alpha(0.38), p.Warning
	} else if a.hubUI.AwakeActive || a.hubUI.AwakePopoverOpen {
		lbl, dot, bg, bd, fg = pick(a.hubUI.AwakeActive, i18n.T("t_shell_awake_pill_active"), lbl), pick(a.hubUI.AwakeActive, p.Success, dot), p.AccentSoft, p.AccentBorder, p.Accent
	}
	onClick(renderBarPill(c, p, false, "topbar-awake", lbl, lbl, dot, bg, bd, fg, uikit.IconBolt, ""), func() { a.togglePopover(&a.hubUI.AwakePopoverOpen) })
	u, nLbl := a.hubUI.UnreadCount, i18n.T("t_shell_notify_pill_label")
	onClick(renderBarPill(c, p, false, "topbar-notify", nLbl, nLbl, ui.Transparent, pick(a.hubUI.NotifyOpen, p.AccentSoft, pick(u > 0, p.Card, ui.Transparent)), pick(a.hubUI.NotifyOpen, p.AccentBorder, pick(u > 0, p.Danger.Alpha(0.38), ui.Transparent)), pick(a.hubUI.NotifyOpen, p.Accent, pick(u > 0, p.Text, p.TextSecondary)), uikit.IconBell, pick(u > 99, "99+", pick(u > 0, fmt.Sprintf("%d", u), ""))), a.ToggleNotificationCenter)
}

func (a *App) renderSheet(c *ui.Context, p uikit.Palette, key string, z, mode int, w, maxH float32, title string, icon *ui.SVG, onBack, body func()) {
	ui.Overlay(c, func() {
		ui.Box(c.Key(key + "-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(z).Children(func() {
			bg := ui.Box(c.Key(key + "-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(1)
			onClick(mode != 2, func() { bg.Background(p.Backdrop).Transition(uikit.BackdropMotion) })
			onClick(bg.Clicked() && onBack != nil, onBack)
			newPanel := func() ui.Element {
				panel := ui.Column(c.Key(key + "-panel")).Selectable().Width(w).Clip().ZIndex(2).Modal().Role(ui.RoleDialog).Label(title)
				onClick(maxH > 0, func() { panel.MaxHeight(maxH) })
				return panel
			}
			fill := func() {
				if icon != nil {
					ui.Row(c).Unselectable().Padding(9, 13).Gap(7).AlignItems(ui.Center).Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, icon).Size(14, 14).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						onClick(onBack != nil && uikit.RenderIconButton(c, p, key+"-close", uikit.IconClose, i18n.T("t_modals_action_close"), false), onBack)
					})
				}
				body()
			}
			if mode >= 2 {
				panel := newPanel()
				panel.Absolute().Top(effectiveTopBarHeight(c.TitleBar()) + pick(mode == 3, float32(8), float32(6))).End(pick(mode == 3, float32(10), float32(14))).Transition(pick(mode == 3, a.drawerTransition(), uikit.ModalMotion))
				onClick(mode == 3, func() { panel.Bottom(10) })
				uikit.StyleFloatingPanel(panel, p, pick(mode == 3, float32(14), float32(12)), true).Children(fill)
				return
			}
			wrap := ui.Column(c).Absolute().Left(0).Right(0).ZIndex(2).PassThrough()
			pick(mode == 1, func() { wrap.Top(54).AlignItems(ui.Center) }, func() { wrap.Top(0).Bottom(0).Center() })()
			wrap.Children(func() { uikit.StyleFloatingPanel(newPanel().Transition(uikit.ModalMotion), p, 13, false).Children(fill) })
		})
	})
}
func renderModalFooter(c *ui.Context, p uikit.Palette, body func()) {
	ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Wrap().Children(body)
}
func renderRowBtn(c *ui.Context, p uikit.Palette, key, title, sub, badge string, icon *ui.SVG, selected, card bool) bool {
	row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(8, 10).Radius(8).Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(title)
	if selected {
		row.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if card || row.Hovered() {
		row.Background(pick(card, pick(row.Hovered(), p.CardHover, p.Card), p.SurfaceSub)).Border(1, p.Border)
	}
	fg := pick(selected, p.Accent, p.Text)
	row.Children(func() {
		onClick(icon != nil, func() { ui.Icon(c, icon).Size(14, 14).TextColor(fg).Shrink(0) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, title).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
			onClick(sub != "", func() { ui.Text(c, sub).FontSize(p.FS(10.5)).TextColor(p.TextMuted).MaxLines(2) })
		})
		onClick(badge != "", func() { uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, badge) })
	})
	return row.Clicked()
}

func (a *App) renderToastViewport(c *ui.Context, p uikit.Palette) {
	ui.ToastViewportBase(c, func(vp ui.Element, toasts []ui.Toast) {
		vp.Padding(12, 16, 36, 16).AlignItems(ui.End).Gap(8)
		for _, t := range toasts {
			tb := ui.ToastBase(c, t)
			col := pick(t.Type == "success", p.Success, pick(t.Type == "warning", p.Warning, pick(t.Type == "error", p.Danger, p.Accent)))
			ico := pick(t.Type == "success", uikit.IconCheck, pick(t.Type == "warning" || t.Type == "error", uikit.IconAlert, pick(t.Type == "bell", uikit.IconBell, uikit.IconSparkle)))
			uikit.StyleFloatingPanel(tb.Root.Row().MaxWidth(370).Padding(9, 12).Gap(9).AlignItems(ui.Center), p, max(p.CardRadius, 8), false).Children(func() {
				ui.Icon(c, ico).Size(14, 14).TextColor(col).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, t.Title).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
					onClick(t.Description != "", func() { ui.Text(c, t.Description).FontSize(p.FS(11)).TextColor(p.TextSecondary).MaxLines(2) })
				})
				onClick(t.Action != "", func() {
					tb.ActionButton().Height(24).Padding(0, 8).Radius(6).Center().Background(p.AccentSoft).Border(1, p.AccentBorder).Cursor(ui.CursorPointer).Label(t.Action).Shrink(0).Children(func() { ui.Text(c, t.Action).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine() })
				})
				tb.CloseButton().Size(20, 20).Radius(5).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_modals_toast_close_aria")).Children(func() { ui.Icon(c, uikit.IconClose).Size(11, 11).TextColor(p.TextMuted) })
			})
		}
	})
}

func (a *App) renderConfirmModal(c *ui.Context, p uikit.Palette) {
	a.renderSheet(c, p, "confirm", 48, 0, a.modalWidth(c, 420, 32), 0, a.confirmModal.Title, nil, func() { a.confirmModal.Open = false }, func() {
		ui.Column(c).Padding(16, 18).Gap(8).Children(func() {
			ui.Text(c, a.confirmModal.Title).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, a.confirmModal.Message).FontSize(p.FS(12.5)).TextColor(p.TextSecondary)
			onClick(a.confirmModal.Details != "", func() {
				ui.Scroll(c).Height(160).FillWidth().Children(func() {
					ui.Text(c, a.confirmModal.Details).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextSecondary)
				})
			})
		})
		renderModalFooter(c, p, func() {
			ui.Spacer(c)
			onClick(uikit.RenderPillButton(c, p, "cfm-cancel", nil, i18n.T("t_modals_action_cancel"), false), func() { a.confirmModal.Open = false })
			onClick(pick(a.confirmModal.Danger, uikit.RenderDangerAction, uikit.RenderPrimaryAction)(c, p, "cfm-ok", uikit.IconCheck, firstNonEmpty(a.confirmModal.ConfirmLabel, i18n.T("t_modals_action_confirm"))), func() { fn := a.confirmModal.OnConfirm; a.confirmModal.Open = false; onClick(fn != nil, fn) })
		})
	})
}

func (a *App) handlePossibleFileLockError(err error, fallbackPath, op string, retryFn func() error) {
	if lockErr, ok := filelock.AsFileLockError(err); ok {
		a.fileLockModal = fileLockModalState{Open: true, Path: firstNonEmpty(lockErr.Path, fallbackPath), Operation: firstNonEmpty(lockErr.Operation, op), Lockers: lockErr.Lockers, StatusMsg: i18n.FormatError(lockErr), RetryLabel: i18n.T("t_common_filelock_kill_and_retry"), RetryAction: retryFn}
	} else if err != nil {
		a.pushToast(i18n.Tf("t_common_op_failed", i18n.Args{"op": op}), i18n.FormatError(err), "error")
	}
}
func (a *App) InspectAndShowFileLocks(targetPath string) {
	a.runFileLock(targetPath, "t_common_filelock_inspecting", nil, false)
}
func (a *App) runFileLock(path, statusKey string, kill []filelock.LockerProcess, retry bool) {
	if strings.TrimSpace(path) == "" {
		return
	}
	retryFn := a.fileLockModal.RetryAction
	a.fileLockModal.Open, a.fileLockModal.Path, a.fileLockModal.Busy, a.fileLockModal.StatusMsg = true, path, true, i18n.T(statusKey)
	go func() {
		ended, failed := 0, []string(nil)
		if len(kill) > 0 {
			for _, r := range filelock.TerminateLockers(kill, true) {
				if r.Success {
					ended++
				} else if r.Error != "" {
					failed = append(failed, fmt.Sprintf("PID %d: %s", r.PID, r.Error))
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
		rem, err := filelock.InspectFileLocks(path)
		var rErr error
		if len(kill) > 0 && retry && retryFn != nil && len(rem) == 0 {
			rErr = retryFn()
		}
		a.UpdateUI(func() {
			a.fileLockModal.Busy, a.fileLockModal.Lockers = false, rem
			switch {
			case len(kill) == 0 && err != nil:
				a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_inspect_err", i18n.Args{"err": i18n.FormatError(err)})
			case len(kill) == 0:
				a.fileLockModal.StatusMsg = pick(len(rem) == 0, i18n.T("t_common_filelock_none_found"), i18n.Tf("t_common_filelock_found_count", i18n.Args{"count": len(rem)}))
			case rErr != nil:
				a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_retry_failed", i18n.Args{"err": i18n.FormatError(rErr)})
			case len(failed) > 0:
				a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_partial_failed", i18n.Args{"ended": ended, "errors": strings.Join(failed, "; ")})
			case len(rem) > 0:
				a.fileLockModal.StatusMsg = i18n.Tf("t_common_filelock_remaining_status", i18n.Args{"ended": ended, "remaining": len(rem)})
			default:
				retried := retry && retryFn != nil
				a.fileLockModal.Open, a.fileLockModal.StatusMsg = !retried, i18n.Tf("t_common_filelock_released_status", i18n.Args{"ended": ended})
				a.pushToast(i18n.T(pick(retried, "t_common_filelock_unlocked_retried", "t_common_filelock_released_toast")), filepath.Base(path), "success")
			}
		})
	}()
}
func (a *App) renderFileLockModal(c *ui.Context, p uikit.Palette) {
	closeFL := func() { a.fileLockModal.Open = a.fileLockModal.Busy }
	a.renderSheet(c, p, "filelock", 46, 0, a.modalWidth(c, 540, 40), 520, i18n.Tf("t_modals_filelock_title", i18n.Args{"file": filepath.Base(a.fileLockModal.Path)}), uikit.IconAlert, closeFL, func() {
		var killable []filelock.LockerProcess
		ui.Column(c).Padding(12, 16).Gap(8).Grow(1).MinHeight(0).Children(func() {
			ui.Text(c, a.fileLockModal.Path+"\n"+a.fileLockModal.StatusMsg).FontSize(p.FS(12)).TextColor(p.Text)
			if len(a.fileLockModal.Lockers) == 0 && !a.fileLockModal.Busy {
				ui.Text(c, i18n.T("t_modals_filelock_no_lockers")).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Success)
			} else if len(a.fileLockModal.Lockers) > 0 {
				ui.Scroll(c).MaxHeight(220).Children(func() {
					for _, proc := range a.fileLockModal.Lockers {
						canKill := !proc.Critical && !proc.IsSelf
						if canKill {
							killable = append(killable, proc)
						}
						onClick(renderRowBtn(c, p, fmt.Sprintf("flp-%d", proc.PID), proc.DisplayLabel(), "", pick(canKill, i18n.T("t_modals_filelock_kill_process"), ""), uikit.IconStop, false, true) && canKill, func() {
							a.runFileLock(a.fileLockModal.Path, "t_common_filelock_terminating", []filelock.LockerProcess{proc}, false)
						})
					}
				})
			}
		})
		renderModalFooter(c, p, func() {
			onClick(uikit.RenderPillButton(c, p, "fl-recheck", uikit.IconRefresh, i18n.T("t_modals_filelock_recheck"), false), func() { a.InspectAndShowFileLocks(a.fileLockModal.Path) })
			ui.Spacer(c)
			onClick(uikit.RenderPillButton(c, p, "fl-dismiss", nil, i18n.T("t_modals_action_close"), false), closeFL)
			onClick(len(killable) > 0 && !a.fileLockModal.Busy && uikit.RenderDangerAction(c, p, "fl-kill-all", uikit.IconBolt, firstNonEmpty(a.fileLockModal.RetryLabel, i18n.T("t_modals_filelock_kill_all"))), func() {
				a.runFileLock(a.fileLockModal.Path, "t_common_filelock_terminating", killable, a.fileLockModal.RetryAction != nil)
			})
		})
	})
}

func (a *App) renderQuitSaveModal(c *ui.Context, p uikit.Palette) {
	a.renderSheet(c, p, "quit-save", 50, 0, a.modalWidth(c, 540, 56), 0, i18n.T("t_config_exit_title"), nil, nil, func() {
		ui.Column(c).Padding(20).Gap(10).Children(func() {
			ui.Text(c, i18n.T("t_config_exit_title")).FontSize(p.FS(16)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T(pick(a.quitModal.Busy, "t_config_exit_busy", "t_config_exit_message"))).FontSize(p.FS(13)).TextColor(pick(a.quitModal.Busy, p.TextSecondary, p.Text))
			if !a.quitModal.Busy {
				var lines []string
				onClick(a.quitModal.Error != "", func() { lines = append(lines, a.quitModal.Error) })
				for _, b := range a.quitModal.Blockers {
					onClick(b.Reason != "", func() { lines = append(lines, fmt.Sprintf("• [%s] %s", b.ModuleID, b.Reason)) })
				}
				onClick(len(lines) > 0, func() {
					ui.Text(c, strings.Join(lines, "\n")).FontSize(p.FS(12)).TextColor(pick(a.quitModal.Error != "", p.Danger, p.Warning))
				})
			}
		})
		if !a.quitModal.Busy {
			renderModalFooter(c, p, func() {
				onClick(uikit.RenderPrimaryAction(c, p, "q-retry", uikit.IconRefresh, i18n.T("t_config_exit_retry")), func() {
					for _, b := range a.quitModal.Blockers {
						if b.RetrySave != nil {
							if err := b.RetrySave(); err != nil {
								a.quitModal.Error = err.Error()
								return
							}
						}
					}
					a.quitBlockersBypass = true
					a.requestSavedQuit(true)
				})
				onClick(uikit.RenderPillButton(c, p, "q-export", uikit.IconDownload, i18n.T("t_config_exit_export"), false), a.exportUnsavedSettings)
				onClick(uikit.RenderPillButton(c, p, "q-cancel", nil, i18n.T("t_config_exit_keep_open"), false), func() { a.quitModal.Open, a.quitBlockersBypass = false, false })
				onClick(uikit.RenderDangerAction(c, p, "q-discard", uikit.IconClose, i18n.T("t_config_exit_discard")), func() {
					a.quitModal.Open = false
					a.Confirm(host.ConfirmSpec{Title: i18n.T("t_config_exit_discard_title"), Message: i18n.T("t_config_exit_discard_message"), ConfirmLabel: i18n.T("t_config_exit_discard"), Danger: true, OnConfirm: a.discardAndQuit})
				})
			})
		}
	})
}

func (a *App) CollectCommandPaletteItems() []host.CommandAction {
	ws := a.isWorkspaceMode()
	items := []host.CommandAction{{ID: pick(ws, "mod:console", "mod:workspace"), Category: "module", Title: i18n.T(pick(ws, "t_palette_mod_switch_console", "t_palette_mod_switch_workspace")), Badge: i18n.T(pick(ws, "t_palette_cat_module", "t_palette_cat_workspace")), Keywords: "workspace console editor", Icon: pick(ws, uikit.IconAgents, uikit.IconCode), Priority: 98, Execute: func(*ui.Context) { a.SetSidebarMode(pick(ws, "console", "workspace")) }}}
	for idx, f := range a.registry.All() {
		if m := f.Meta(); !m.Hidden {
			id := m.ID
			items = append(items, host.CommandAction{ID: "mod:" + string(id), Category: "module", Title: m.DisplayLabel(), Subtitle: m.DisplayDescription(), Badge: firstNonEmpty(m.ShortcutHint, i18n.T("t_palette_cat_module")), Keywords: string(id) + " " + string(m.Group), Icon: m.Icon, Priority: 92 - idx, Execute: func(*ui.Context) { a.SetActiveModule(id) }})
		}
	}
	return append(append(items, a.registry.CollectCommands()...),
		host.CommandAction{ID: "act:refresh", Category: "action", Title: i18n.T("t_palette_act_refresh_all"), Badge: "Ctrl+R", Keywords: "refresh scan", Icon: uikit.IconRefresh, Priority: 65, Execute: func(*ui.Context) { a.RefreshAll() }},
		host.CommandAction{ID: "act:appearance", Category: "action", Title: i18n.T("t_palette_act_cycle_appearance"), Badge: "Ctrl+Shift+D", Keywords: "theme light dark", Icon: uikit.IconThemeAuto, Priority: 62, Execute: func(*ui.Context) { a.CycleAppearance() }},
		host.CommandAction{ID: "act:notify", Category: "action", Title: i18n.T("t_palette_act_notifications"), Keywords: "alerts notifications", Icon: uikit.IconBell, Priority: 60, Execute: func(*ui.Context) { a.ToggleNotificationCenter() }},
		host.CommandAction{ID: "act:keys", Category: "action", Title: i18n.T("t_palette_act_shortcuts"), Badge: "?", Keywords: "keys shortcuts", Icon: uikit.IconSliders, Priority: 58, Execute: func(*ui.Context) { a.OpenShortcutsModal() }},
	)
}
func filterAndRankCommands(items []host.CommandAction, category, query string) []host.CommandAction {
	return host.FilterAndRankCommands(items, category, query, 60)
}
func (a *App) renderCommandPaletteModal(c *ui.Context, p uikit.Palette) {
	sh := &a.hubUI
	hits := filterAndRankCommands(a.CollectCommandPaletteItems(), sh.PaletteCategory, sh.PaletteQuery)
	if key := sh.PaletteCategory + "\x00" + sh.PaletteQuery; key != sh.paletteLastKey {
		sh.paletteLastKey, sh.PaletteSelected = key, 0
	}
	sh.PaletteSelected = pick(len(hits) == 0, 0, min(sh.PaletteSelected, max(0, len(hits)-1)))
	runHit := func(hit host.CommandAction) {
		sh.PaletteOpen = false
		onClick(hit.Execute != nil, func() { hit.Execute(c) })
	}
	a.renderSheet(c, p, "palette", 44, 1, a.modalWidth(c, 640, 56), 0, i18n.T("t_palette_title"), nil, func() { sh.PaletteOpen = false }, func() {
		ui.Row(c).Unselectable().Padding(10, 14).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
			ui.Icon(c, uikit.IconSearch).Size(15, 15).TextColor(p.Accent).Shrink(0)
			inp := ui.TextInputBase(c.Key("sh-pal-input"), &sh.PaletteQuery).Bind(&sh.PaletteInput).Grow(1).MinWidth(0).FontSize(p.FS(13.5)).TextColor(p.Text).Placeholder(i18n.T("t_palette_placeholder")).Label(i18n.T("t_palette_title"))
			hitKey := func(k ui.Key) bool { return len(hits) > 0 && (inp.Shortcut(0, k) || c.Shortcut(0, k)) }
			onClick(hitKey(ui.KeyDown), func() { sh.PaletteSelected = (sh.PaletteSelected + 1) % len(hits) })
			onClick(hitKey(ui.KeyUp), func() { sh.PaletteSelected = (sh.PaletteSelected - 1 + len(hits)) % len(hits) })
			onClick(hitKey(ui.KeyEnter), func() { runHit(hits[sh.PaletteSelected]) })
			onClick(uikit.RenderIconButton(c, p, "sh-pal-close", uikit.IconClose, i18n.T("t_modals_action_close"), false), func() { sh.PaletteOpen = false })
		})
		ui.Row(c).Unselectable().Padding(6, 14).Gap(5).Wrap().AlignItems(ui.Center).Background(p.TopBar).BorderWidth(1, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			for _, cat := range [][2]string{{"all", "t_palette_cat_all"}, {"module", "t_palette_cat_module"}, {"agent", "t_palette_cat_agent"}, {"action", "t_palette_cat_action"}} {
				onClick(uikit.RenderToggleChip(c, p, "sh-pal-cat-"+cat[0], i18n.T(cat[1]), sh.PaletteCategory == cat[0]), func() { sh.PaletteCategory, sh.PaletteSelected = cat[0], 0 })
			}
			ui.Spacer(c)
			ui.Text(c, i18n.Tf("t_palette_result_count", i18n.Args{"count": len(hits)})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		})
		ui.Scroll(c).MaxHeight(360).Padding(6, 8).Children(func() {
			onClick(len(hits) == 0, func() {
				ui.Text(c, i18n.T("t_palette_empty_title")).Padding(20).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
			})
			for idx, hit := range hits {
				onClick(renderRowBtn(c, p, fmt.Sprintf("sh-pal-%d-%s", idx, hit.ID), hit.Title, hit.Subtitle, hit.Badge, pick(hit.Icon != nil, hit.Icon, uikit.IconBolt), idx == sh.PaletteSelected, false), func() { sh.PaletteSelected = idx; runHit(hit) })
			}
		})
	})
}

func (a *App) renderShortcutsModal(c *ui.Context, p uikit.Palette) {
	a.renderSheet(c, p, "shortcuts", 42, 0, a.modalWidth(c, 520, 48), 500, i18n.T("t_shortcuts_title"), uikit.IconSliders, func() { a.hubUI.ShortcutsOpen = false }, func() {
		ui.Column(c).Padding(12, 16).Gap(7).Children(func() {
			for i, it := range [][2]string{{"Ctrl+K", "t_shortcuts_item_palette"}, {"Ctrl+/ · ?", "t_shortcuts_item_cheatsheet"}, {"Ctrl+F · /", "t_shortcuts_item_search"}, {"Ctrl+,", "t_shortcuts_item_settings"}, {"Ctrl+Shift+D", "t_shortcuts_item_appearance"}, {"Ctrl+R", "t_shortcuts_item_refresh"}, {"Ctrl++ / - / 0", "t_shortcuts_item_zoom"}, {"Esc", "t_shortcuts_item_escape"}} {
				ui.Row(c.Key(fmt.Sprintf("sh-ki-%d", i))).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T(it[1])).FontSize(p.FS(12)).TextColor(p.TextSecondary).Grow(1)
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, it[0])
				})
			}
		})
	})
}
func (a *App) renderLanguagePopover(c *ui.Context, p uikit.Palette) {
	setLang := func(tag string) { a.SetLanguage(tag); a.hubUI.LangPopoverOpen = false }
	a.renderSheet(c, p, "lang", 40, 2, 240, 420, i18n.T("t_settings_lang_title"), uikit.IconGlobe, func() { a.hubUI.LangPopoverOpen = false }, func() {
		ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 8).Children(func() {
			isAuto, active := a.cfg.NormalizedLanguage() == "auto", a.EffectiveLocale()
			onClick(uikit.RenderPillButton(c, p, "lang-auto", uikit.IconGlobe, i18n.T("t_settings_lang_follow_system"), isAuto), func() { setLang("auto") })
			for _, loc := range i18n.SupportedLocales {
				onClick(renderRowBtn(c, p, "lang-"+loc.Tag, loc.NativeName, "", loc.Tag, nil, !isAuto && active == loc.Tag, false), func() { setLang(loc.Tag) })
			}
		})
	})
}
func (a *App) renderAwakePopover(c *ui.Context, p uikit.Palette) {
	a.renderSheet(c, p, "awake", 39, 2, 330, 0, i18n.T("t_shell_awake_title"), uikit.IconBolt, func() { a.hubUI.AwakePopoverOpen = false }, func() {
		mode, rem := a.cfg.NormalizedAwakeMode(), max(time.Until(a.hubUI.AwakeTimerUntil), 0)
		reason := pick(a.hubUI.AwakeReasonKey == "timer", i18n.Tf("t_shell_awake_reason_timer", i18n.Args{"left": formatCountdown(rem)}), pick(a.hubUI.AwakeReasonKey != "", i18n.T("t_shell_awake_reason_"+a.hubUI.AwakeReasonKey), i18n.T(pick(mode == appcfg.AwakeModeOff, "t_shell_awake_reason_off", "t_shell_awake_reason_idle"))))
		ui.Column(c).Padding(12, 14).Gap(10).Children(func() {
			ui.Text(c, reason).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			onClick(a.hubUI.AwakeError != "", func() { ui.Text(c, a.hubUI.AwakeError).FontSize(p.FS(10.5)).TextColor(p.Danger) })
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				for _, m := range [][2]string{{appcfg.AwakeModeOff, "t_shell_awake_mode_off"}, {appcfg.AwakeModeSmart, "t_shell_awake_mode_smart"}, {appcfg.AwakeModeAlways, "t_shell_awake_mode_always"}} {
					onClick(uikit.RenderToggleChip(c, p, "sh-aw-"+m[0], i18n.T(m[1]), rem == 0 && mode == m[0]), func() { a.SetAwakeMode(m[0]) })
				}
				for i, d := range []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour} {
					onClick(uikit.RenderPillButton(c, p, fmt.Sprintf("sh-aw-t%d", i), uikit.IconHistory, i18n.T([]string{"t_shell_awake_timer_30m", "t_shell_awake_timer_1h", "t_shell_awake_timer_2h"}[i]), false), func() { a.StartAwakeTimer(d) })
				}
				onClick(rem > 0 && uikit.RenderPillButton(c, p, "sh-aw-cancel", uikit.IconClose, i18n.T("t_shell_awake_timer_cancel"), true), func() { a.StartAwakeTimer(0) })
			})
		})
	})
}
func (a *App) renderNotificationDrawer(c *ui.Context, p uikit.Palette) {
	sh := &a.hubUI
	a.renderSheet(c, p, "sh-notify", 38, 3, a.modalWidth(c, 400, 20), 0, i18n.T("t_shell_notify_title"), uikit.IconBell, func() { sh.NotifyOpen = false }, func() {
		if len(sh.Notifications) > 0 {
			ui.Row(c).Unselectable().Padding(6, 12).Gap(6).Background(p.TopBar).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
				onClick(sh.UnreadCount > 0 && uikit.RenderPillButton(c, p, "sh-ntf-read", uikit.IconCheck, i18n.T("t_shell_notify_mark_all_read"), false), func() {
					for i := range sh.Notifications {
						sh.Notifications[i].Read = true
					}
					sh.UnreadCount = 0
				})
				onClick(uikit.RenderPillButton(c, p, "sh-ntf-clr", uikit.IconTrash, i18n.T("t_shell_notify_clear"), false), func() { sh.Notifications, sh.UnreadCount = nil, 0 })
			})
		}
		ui.Scroll(c).Grow(1).MinHeight(0).Padding(10, 12).Children(func() {
			onClick(len(sh.Notifications) == 0, func() {
				ui.Text(c, i18n.T("t_shell_notify_empty_title")).Padding(28).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
			})
			now := time.Now()
			for _, item := range sh.Notifications {
				onClick(renderRowBtn(c, p, "sh-ntf-"+item.ID, item.Title, item.Body, i18n.FormatRelativeTime(item.At, now), nil, false, true), func() {
					a.markNotificationRead(item.ID)
					onClick(item.OnClick != nil, func() { sh.NotifyOpen = false; item.OnClick() })
				})
			}
		})
	})
}
func formatCountdown(d time.Duration) string {
	sec := int((max(d, 0) + 500*time.Millisecond) / time.Second)
	return pick(sec >= 3600, fmt.Sprintf("%d:%02d:%02d", sec/3600, (sec%3600)/60, sec%60), fmt.Sprintf("%02d:%02d", (sec%3600)/60, sec%60))
}
