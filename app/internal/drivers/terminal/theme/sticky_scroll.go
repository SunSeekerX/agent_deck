package termtheme

import (
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxAnchorMenuItems = 40

type stickyBarStateKey struct {
	show         bool
	anchorID     uint64
	row          int
	cmd          string
	copyable     bool
	running      bool
	hasExitCode  bool
	exitCode     int
	totalAnchors int
	maxLines     int
	atBottom     bool
	dark         bool
	locale       string
}

type backBottomStateKey struct {
	show   bool
	dark   bool
	locale string
}

func stickyStatusColor(running, hasExit bool, exitCode int, dark bool) s.Color {
	if running {
		if dark {
			return s.Hex("#60A5FA")
		}
		return s.Hex("#2563EB")
	}
	if hasExit {
		if exitCode == 0 {
			if dark {
				return s.Hex("#34D399")
			}
			return s.Hex("#059669")
		}
		if dark {
			return s.Hex("#F87171")
		}
		return s.Hex("#DC2626")
	}
	if dark {
		return s.Hex("#94A3B8")
	}
	return s.Hex("#64748B")
}

func formatStickyCommandLines(raw string, maxLines int) []string {
	if maxLines < 1 {
		maxLines = 1
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	parts := strings.Split(raw, "\n")
	lines := make([]string, 0, min(len(parts), maxLines))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		lines = append(lines, trimmed)
		if len(lines) >= maxLines {
			break
		}
	}
	if len(lines) == 0 {
		return nil
	}
	if len(parts) > len(lines) && len(lines) == maxLines {
		last := lines[len(lines)-1]
		if !strings.HasSuffix(last, "...") {
			lines[len(lines)-1] = last + " ..."
		}
	}
	return lines
}

func formatAnchorDuration(started, finished time.Time) string {
	if started.IsZero() || finished.IsZero() || finished.Before(started) {
		return ""
	}
	d := finished.Sub(started)
	if d < time.Second {
		return ""
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", mins, secs)
}

func truncateStickyLabel(text string, maxRunes int) string {
	text = strings.Join(strings.Fields(text), " ")
	if maxRunes <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:max(1, maxRunes-1)]) + "…"
}

// drawScrollbarCommandMarks paints thin overview ticks along the scrollbar track
// indicating where each executed command starts and whether it succeeded, failed, or is running.
func drawScrollbarCommandMarks(p *ui.Painter, r ui.Rect, barStyle ui.ScrollbarStyle, total, viewRows int, anchors []terminal.CommandAnchor, dark bool) {
	if total <= viewRows || len(anchors) == 0 || barStyle.TrackWidth < 2 || r.H <= 12 {
		return
	}
	inset := float32(2)
	if barStyle.Flush {
		inset = 0
	}
	usableH := r.H - 2*inset
	if usableH <= 4 {
		return
	}
	markW := max(float32(3), min(barStyle.TrackWidth-2, barStyle.ThumbWidth+2))
	markX := r.X + r.W - barStyle.TrackWidth + (barStyle.TrackWidth-markW)/2
	denom := float32(max(1, total))

	// Coalesce marks that map to the same vertical pixel bucket to avoid overdraw on dense histories.
	lastY := float32(-10)
	for _, a := range anchors {
		if a.Row < 0 || a.Row >= total {
			continue
		}
		y := r.Y + inset + (float32(a.Row)/denom)*usableH
		if y > r.Y+r.H-inset-2 {
			y = r.Y + r.H - inset - 2
		}
		if y-lastY < 2.0 && !a.Running && !(a.HasExitCode && a.ExitCode != 0) {
			continue
		}
		lastY = y
		col := stickyStatusColor(a.Running, a.HasExitCode, a.ExitCode, dark).Alpha(0.78)
		p.Fill(ui.Rect{X: markX, Y: y, W: markW, H: 2}, col, 1)
	}
}

// renderTerminalStickyOverlay mounts the VS Code-style sticky command header and return-to-bottom pill
// directly inside the terminal host box. It is strictly driven by term.ViewportRev() (0 FPS idle).
func renderTerminalStickyOverlay(
	key string,
	term *terminal.Terminal,
	getView func() ui.Element,
	tc appcfg.TerminalConfig,
	barStyle ui.ScrollbarStyle,
	baseTheme *ui.Theme,
	dark bool,
) {
	if term == nil {
		return
	}
	vpRev := term.ViewportRev()
	if vpRev == nil {
		return
	}
	baseFont := float32(12)
	if baseTheme != nil && baseTheme.FontSize > 0 {
		baseFont = baseTheme.FontSize
	}
	fs := func(v float32) float32 {
		return v * baseFont / 12
	}
	rightInset := float32(0)
	if tc.NormalizedScrollbarMode() != "hidden" {
		rightInset = max(barStyle.TrackWidth, 10)
	}
	focusTerm := func() {
		if getView != nil {
			if tv := getView(); tv.Valid() {
				tv.Focus()
			}
		}
	}

	// Keep the anchors popover menu open signal in the stable outer scope so moving the pointer
	// onto the menu can never unmount its anchor (TestArchGuardHoverShowMenuLifetime).
	anchorsMenuOpen := ui.NewSignal(false)

	if tc.StickyScrollEnabled() {
		maxLines := tc.EffectiveStickyScrollMaxLines()
		ui.DynamicOn(func() stickyBarStateKey {
			_ = vpRev.Get()
			pos := term.ScrollPosition()
			if pos.AltScreen || pos.Height < 4 {
				return stickyBarStateKey{}
			}
			anchor, total, ok := term.StickyCommandAtTop()
			if !ok {
				return stickyBarStateKey{}
			}
			cmd := anchor.DisplayCommand()
			copyable := !anchor.Suppressed && cmd != "" && cmd != "***"
			if cmd == "" {
				cmd = i18n.Tf("t_term_sticky_empty_cmd", i18n.Args{"num": anchor.ID})
			}
			return stickyBarStateKey{
				show:         true,
				anchorID:     anchor.ID,
				row:          anchor.Row,
				cmd:          cmd,
				copyable:     copyable,
				running:      anchor.Running,
				hasExitCode:  anchor.HasExitCode,
				exitCode:     anchor.ExitCode,
				totalAnchors: total,
				maxLines:     maxLines,
				atBottom:     pos.AtBottom,
				dark:         dark,
				locale:       i18n.Active(),
			}
		}, func(sk stickyBarStateKey) {
			if !sk.show {
				return
			}
			statusCol := stickyStatusColor(sk.running, sk.hasExitCode, sk.exitCode, sk.dark)
			var barBg, barBorder, textCol, mutedCol, btnBg, btnHover, btnBorder s.Color
			if sk.dark {
				barBg = s.RGBA(20, 27, 40, 0.94)
				barBorder = s.RGBA(148, 163, 184, 0.22)
				textCol = s.Hex("#E2E8F0")
				mutedCol = s.Hex("#94A3B8")
				btnBg = s.RGBA(255, 255, 255, 0.06)
				btnHover = s.RGBA(255, 255, 255, 0.13)
				btnBorder = s.RGBA(148, 163, 184, 0.22)
			} else {
				barBg = s.RGBA(244, 247, 252, 0.95)
				barBorder = s.RGBA(15, 23, 42, 0.14)
				textCol = s.Hex("#0F172A")
				mutedCol = s.Hex("#475569")
				btnBg = s.RGBA(15, 23, 42, 0.05)
				btnHover = s.RGBA(15, 23, 42, 0.11)
				btnBorder = s.RGBA(15, 23, 42, 0.14)
			}

			lines := formatStickyCommandLines(sk.cmd, sk.maxLines)
			if len(lines) == 0 {
				lines = []string{sk.cmd}
			}

			bar := ui.Row().Key("tsticky-"+key).Direction(ui.LeftToRight).Style(
				s.Position(s.Absolute),
				s.Top(0),
				s.Left(0),
				s.Right(rightInset),
				s.MinHeight(26),
				s.Padding(3, 8, 3, 0),
				s.Gap(6),
				s.Align(s.Center),
				s.Background(barBg),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(barBorder),
				s.ZIndex(6),
			)
			bar.Children(func() {
				// Left 2.5px status accent bar.
				ui.Box().Style(
					s.Width(3),
					s.Height(s.Fill),
					s.MinHeight(18),
					s.Background(statusCol),
					s.NoShrink(true),
				)

				// Clickable command anchor target: jumps smoothly to command start row & flashes it.
				jumpBtn := ui.ButtonBase().Key("tsticky-jump-"+key).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Padding(2, 6),
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Start),
					s.Gap(6),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(btnHover)),
					uikit.ControlMotion,
				).Label(lines[0]).Tooltip(sk.cmd + "\n" + i18n.T("t_term_sticky_click_tip"))
				jumpBtn.OnClick(uikit.Action(func() {
					term.ScrollToRowAndHighlight(sk.row)
					focusTerm()
				}))
				jumpBtn.ContextMenu(func(menu *ui.Menu) {
					menu.Item(i18n.T("t_term_sticky_ctx_jump")).Icon(uikit.MenuIconForSVG(uikit.IconArrowUp)).OnClick(uikit.Action(func() {
						term.ScrollToRowAndHighlight(sk.row)
						focusTerm()
					}))
					if sk.copyable {
						menu.Item(i18n.T("t_term_sticky_ctx_copy")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
							if c := ui.Current(); c != nil {
								c.Clipboard().SetText(sk.cmd)
							}
						}))
					}
					menu.Separator()
					menu.Item(i18n.T("t_term_sticky_ctx_prev")).OnClick(uikit.Action(func() {
						term.JumpPrompt(-1)
						focusTerm()
					}))
					menu.Item(i18n.T("t_term_sticky_ctx_next")).OnClick(uikit.Action(func() {
						term.JumpPrompt(1)
						focusTerm()
					}))
					if !sk.atBottom {
						menu.Separator()
						menu.Item(i18n.T("t_term_sticky_ctx_bottom")).OnClick(uikit.Action(func() {
							term.ScrollToBottom()
							focusTerm()
						}))
					}
				})
				jumpBtn.Children(func() {
					// Status dot.
					ui.Box().Style(
						uikit.SizeAttr(7, 7),
						s.Radius(99),
						s.Background(statusCol),
						s.NoShrink(true),
					)
					// Command text (1..5 lines).
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						for idx, ln := range lines {
							col := textCol
							if idx > 0 {
								col = mutedCol
							}
							ui.Text(ln).Style(
								s.FontSize(fs(11.5)),
								s.FontWeight(s.Weight(500)),
								s.TextColor(col),
								s.SingleLine(true),
							)
						}
					})
					// Compact status pill (running or non-zero exit code).
					if sk.running {
						ui.Box().Style(
							s.Padding(1, 6),
							s.Radius(99),
							s.Background(statusCol.Alpha(0.16)),
							s.NoShrink(true),
						).Children(func() {
							ui.Text(i18n.T("t_term_sticky_running")).Style(
								s.FontSize(fs(10)),
								s.FontWeight(s.Weight(600)),
								s.TextColor(statusCol),
								s.SingleLine(true),
							)
						})
					} else if sk.hasExitCode && sk.exitCode != 0 {
						ui.Box().Style(
							s.Padding(1, 6),
							s.Radius(99),
							s.Background(statusCol.Alpha(0.16)),
							s.NoShrink(true),
						).Children(func() {
							ui.Text(i18n.Tf("t_term_sticky_exit_code", i18n.Args{"code": sk.exitCode})).Style(
								s.FontSize(fs(10)),
								s.FontWeight(s.Weight(600)),
								s.TextColor(statusCol),
								s.SingleLine(true),
							)
						})
					}
				})

				// Right compact labeled action controls (no icon-only buttons).
				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					renderMiniStickyBtn := func(btnKey, label string, onClick func()) ui.Element {
						b := ui.ButtonBase().Key(btnKey).Style(
							s.Height(20),
							s.Padding(0, 6),
							s.Radius(5),
							s.Background(btnBg),
							s.BorderWidth(1),
							s.BorderColor(btnBorder),
							s.Hover(s.Background(btnHover)),
							s.Align(s.Center),
							s.Gap(3),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
							uikit.ControlMotion,
						).Label(label)
						b.Children(func() {
							ui.Text(label).Style(
								s.FontSize(fs(10.5)),
								s.FontWeight(s.Weight(500)),
								s.TextColor(mutedCol),
								s.SingleLine(true),
							)
						})
						if onClick != nil {
							b.OnClick(uikit.Action(onClick))
						}
						return b
					}

					if sk.totalAnchors > 1 {
						renderMiniStickyBtn("tsticky-prev-"+key, i18n.T("t_term_sticky_prev_btn"), func() {
							term.JumpPrompt(-1)
							focusTerm()
						})
						renderMiniStickyBtn("tsticky-next-"+key, i18n.T("t_term_sticky_next_btn"), func() {
							term.JumpPrompt(1)
							focusTerm()
						})
					}

					anchorsLabel := i18n.Tf("t_term_sticky_anchors_btn", i18n.Args{"count": sk.totalAnchors})
					anchorsBtn := renderMiniStickyBtn("tsticky-list-"+key, anchorsLabel+" ▾", nil)
					anchorsBtn.PopoverMenuButton(func(menu *ui.Menu) {
						menu.MaxWidth(360)
						anchors := term.CommandAnchors()
						addAnchorItem := func(dst *ui.Menu, idx int) {
							item := anchors[idx]
							cmdLbl := item.DisplayCommand()
							if cmdLbl == "" {
								cmdLbl = i18n.Tf("t_term_sticky_empty_cmd", i18n.Args{"num": item.ID})
							}
							prefix := "○ "
							if item.Running {
								prefix = "● "
							} else if item.HasExitCode {
								if item.ExitCode == 0 {
									prefix = "✓ "
								} else {
									prefix = "✗ "
								}
							}
							trailing := ""
							if item.Running {
								trailing = i18n.T("t_term_sticky_running")
							} else if item.HasExitCode && item.ExitCode != 0 {
								trailing = fmt.Sprintf("exit %d", item.ExitCode)
							} else if dur := formatAnchorDuration(item.StartedAt, item.FinishedAt); dur != "" {
								trailing = dur
							}
							targetRow := item.Row
							mi := dst.Item(prefix + truncateStickyLabel(cmdLbl, 46)).Checked(item.ID == sk.anchorID)
							if trailing != "" {
								mi.Trailing(trailing)
							}
							mi.OnClick(uikit.Action(func() {
								term.ScrollToRowAndHighlight(targetRow)
								focusTerm()
							}))
						}
						recentStart := 0
						if len(anchors) > maxAnchorMenuItems {
							recentStart = len(anchors) - maxAnchorMenuItems
						}
						for i := len(anchors) - 1; i >= recentStart; i-- {
							addAnchorItem(menu, i)
						}
						if recentStart > 0 {
							menu.Separator()
							for hi := recentStart - 1; hi >= 0; hi -= maxAnchorMenuItems {
								lo := max(0, hi-maxAnchorMenuItems+1)
								subHi, subLo := hi, lo
								menu.Submenu(fmt.Sprintf("#%d - #%d", anchors[subHi].ID, anchors[subLo].ID), func(sub *ui.Menu) {
									sub.MaxWidth(360)
									for j := subHi; j >= subLo; j-- {
										addAnchorItem(sub, j)
									}
								})
							}
						}
						if !sk.atBottom {
							menu.Separator()
							menu.Item(i18n.T("t_term_sticky_ctx_bottom")).OnClick(uikit.Action(func() {
								term.ScrollToBottom()
								focusTerm()
							}))
						}
					}, ui.PopoverMenuButtonOptions{Open: anchorsMenuOpen})
				})
			})
		})
	}

	// Floating "Return to Bottom" pill whenever the user scrolled up into scrollback.
	ui.DynamicOn(func() backBottomStateKey {
		_ = vpRev.Get()
		pos := term.ScrollPosition()
		show := !pos.AltScreen && !pos.AtBottom && pos.Total > pos.Height
		return backBottomStateKey{
			show:   show,
			dark:   dark,
			locale: i18n.Active(),
		}
	}, func(bk backBottomStateKey) {
		if !bk.show {
			return
		}
		var bg, bd, fg, hoverBg s.Color
		if bk.dark {
			bg = s.RGBA(24, 34, 52, 0.94)
			hoverBg = s.RGBA(37, 53, 82, 0.96)
			bd = s.RGBA(96, 165, 250, 0.45)
			fg = s.Hex("#93C5FD")
		} else {
			bg = s.RGBA(248, 250, 252, 0.95)
			hoverBg = s.RGBA(239, 246, 255, 0.98)
			bd = s.RGBA(37, 99, 235, 0.35)
			fg = s.Hex("#1D4ED8")
		}
		lbl := i18n.T("t_term_sticky_back_bottom")
		btn := ui.ButtonBase().Key("tback-bot-"+key).Style(
			s.Position(s.Absolute),
			s.Right(rightInset+10),
			s.Bottom(10),
			s.Height(26),
			s.Padding(0, 10),
			s.Radius(99),
			s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(bd),
			s.Hover(s.Background(hoverBg)),
			s.Align(s.Center),
			s.Gap(4),
			s.Cursor(s.CursorPointer),
			s.ZIndex(6),
			uikit.ControlMotion,
		).Label(lbl)
		btn.Children(func() {
			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11, 11), s.TextColor(fg), s.NoShrink(true))
			ui.Text(lbl).Style(
				s.FontSize(fs(11)),
				s.FontWeight(s.Weight(600)),
				s.TextColor(fg),
				s.SingleLine(true),
			)
		})
		btn.OnClick(uikit.Action(func() {
			term.ScrollToBottom()
			focusTerm()
		}))
	})
}
