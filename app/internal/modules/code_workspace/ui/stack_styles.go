package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	stackCascadeStepX     = float32(28)
	stackCascadeStepY     = float32(34)
	stackSpineWidth       = float32(48)
	stackSpineGap         = float32(4)
	stackCascadeMaxCanvas = 6
	stackCascadeMaxDock   = 5
)

func stackCascadeVisibleWindow(total, activeIdx, maxSlots int) (start, end int) {
	if total <= 0 {
		return 0, 0
	}
	if maxSlots <= 0 || total <= maxSlots {
		return 0, total
	}
	if activeIdx < 0 {
		activeIdx = 0
	}
	if activeIdx >= total {
		activeIdx = total - 1
	}
	half := maxSlots / 2
	start = activeIdx - half
	if start < 0 {
		start = 0
	}
	end = start + maxSlots
	if end > total {
		end = total
		start = end - maxSlots
	}
	return start, end
}

func (m *Module) effectiveStackStyle() codews.StackStyle {
	switch m.codeWS.Data.StackStyle {
	case codews.StackStyleVertical, codews.StackStyleSpine, codews.StackStyleCascade:
		return m.codeWS.Data.StackStyle
	default:
		return codews.StackStyleCascade
	}
}

func (m *Module) setStackStyle(style codews.StackStyle) {
	switch style {
	case codews.StackStyleVertical, codews.StackStyleSpine, codews.StackStyleCascade:
	default:
		style = codews.StackStyleCascade
	}
	if m.codeWS.Data.StackStyle == style {
		return
	}
	m.codeWS.Data.StackStyle = style
	if m.codeWS.Data.LayoutMode == codews.LayoutCanvas && len(m.codeWS.Data.Canvas.Zones) > 0 {
		m.relayoutCanvasZonesKeepingWindows()
	}
	m.saveCodeWorkspaceAsync()
	uikit.BatchUI(func() {
		m.dockRev.Bump()
		m.canvasRev.Bump()
	})
	m.trackFeature(telemetry.CategorySwitch, "workspace.stack.style", "workspace", map[string]string{"style": string(style)})
}

func (m *Module) renderStackStyleSwitcher(p uikit.Palette, keyPrefix string) {
	cur := m.effectiveStackStyle()
	opts := []struct {
		style    codews.StackStyle
		labelKey string
	}{
		{codews.StackStyleCascade, "t_codews_stack_style_cascade"},
		{codews.StackStyleVertical, "t_codews_stack_style_vertical"},
		{codews.StackStyleSpine, "t_codews_stack_style_spine"},
	}

	ui.Row().Key(keyPrefix+"-ss-grp").Style(mygostyle.Gap(3), mygostyle.Padding(2, 3), mygostyle.Radius(7), mygostyle.Background(p.SurfaceSub), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
		for _, opt := range opts {
			optCopy := opt
			active := cur == optCopy.style
			lbl := i18n.T(optCopy.labelKey)
			btnStyle := []mygostyle.Attr{
				mygostyle.Height(20), mygostyle.Padding(0, 7), mygostyle.Radius(5),
				mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
				mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
			}
			if active {
				btnStyle = append(btnStyle, mygostyle.Background(p.Card), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder))
			} else {
				btnStyle = append(btnStyle, mygostyle.Hover(mygostyle.Background(p.CardHover)))
			}
			btn := ui.ButtonBase().Key(keyPrefix + "-ss-" + string(optCopy.style)).Style(btnStyle...).Label(lbl)
			btn.Children(func() {
				fg := p.TextSecondary
				fw := 500
				if active {
					fg = p.Accent
					fw = 600
				}

				ui.Text(lbl).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(fw))), mygostyle.TextColor(fg), mygostyle.SingleLine(true))
			})
			btn.OnClick(uikit.Action(func() {
				m.setStackStyle(optCopy.style)
			}))
		}
	})
}

func formatSpineVerticalTitle(raw string, maxLines int) string {
	s := strings.TrimSpace(raw)
	for _, pref := range []string{"[WSL] ", "[Win] ", "[WSL]", "[Win]", "WSL ", "Win "} {
		s = strings.TrimPrefix(s, pref)
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "T"
	}
	runes := []rune(s)
	var lines []string
	i := 0
	for i < len(runes) && len(lines) < maxLines {
		r := runes[i]
		if r == ' ' || r == '·' || r == '-' {
			i++
			continue
		}
		if r > 127 {
			lines = append(lines, string(r))
			i++
		} else {
			end := i + 3
			if end > len(runes) {
				end = len(runes)
			}
			for j := i; j < end; j++ {
				if runes[j] > 127 || runes[j] == ' ' || runes[j] == '·' {
					end = j
					break
				}
			}
			if end == i {
				end = i + 1
			}
			lines = append(lines, string(runes[i:end]))
			i = end
		}
	}
	if len(lines) == 0 {
		return "T"
	}
	return strings.Join(lines, "\n")
}

func (m *Module) cardTabSummary(hostSess *embeddedTermSession, sessByID map[string]*embeddedTermSession) (tabCount int, dispSess *embeddedTermSession, hasAlert bool) {
	if hostSess == nil {
		return 0, nil, false
	}
	g := m.codeWS.CardTabGroups[hostSess.ID]
	if g == nil || len(g.Tabs) <= 1 {
		return 1, hostSess, m.hasVisibleTerminalAlert(hostSess)
	}
	var lastSess *embeddedTermSession
	for _, id := range g.Tabs {
		var s *embeddedTermSession
		if sessByID != nil {
			s = sessByID[id]
		} else {
			s = m.workspaceFindSessionByID(id)
		}
		if s == nil {
			continue
		}
		tabCount++
		lastSess = s
		if id == g.ActiveID {
			dispSess = s
		}
		if !hasAlert && m.hasVisibleTerminalAlert(s) {
			hasAlert = true
		}
	}
	if tabCount == 0 {
		return 1, hostSess, m.hasVisibleTerminalAlert(hostSess)
	}
	if dispSess == nil {
		dispSess = lastSess
	}
	return tabCount, dispSess, hasAlert
}

func (m *Module) cardHasExplicitAlert(hostSess *embeddedTermSession) bool {
	_, _, hasAlert := m.cardTabSummary(hostSess, nil)
	return hasAlert
}

type stackOccludedViewState struct {
	layerNum      int
	tabCount      int
	titleAtBottom bool
	hasAlert      bool
	isWSL         bool
	title         string
	tail          string
	dotColor      mygostyle.Color
}

func (m *Module) buildStackOccludedViewState(p uikit.Palette, host *embeddedTermSession, sessByID map[string]*embeddedTermSession, layerNum int, titleAtBottom, withTail bool) stackOccludedViewState {
	if host == nil {
		return stackOccludedViewState{dotColor: p.TextMuted}
	}
	tabCount, dispSess, hasAlert := m.cardTabSummary(host, sessByID)
	if dispSess == nil {
		dispSess = host
	}
	tail := ""
	if withTail {
		if lines := terminalTailPreviewLines(dispSess, 1); len(lines) > 0 {
			tail = lines[0]
		}
	}
	return stackOccludedViewState{
		layerNum:      layerNum,
		tabCount:      tabCount,
		titleAtBottom: titleAtBottom,
		hasAlert:      hasAlert,
		isWSL:         isSessionWSL(dispSess),
		title:         dispSess.displayTitle(),
		tail:          tail,
		dotColor:      m.workspaceTerminalStatusDot(p, dispSess),
	}
}

func (m *Module) renderStackSpineStripReactive(p uikit.Palette, key string, allowClose bool, trackFn func(), resolve func() stackOccludedViewState, onClick func(), onClose func(ui.Rect)) {
	hovered := ui.NewSignal(false)
	stateMemo := ui.NewMemo(func() stackOccludedViewState {
		trackFn()
		return resolve()
	})

	spine := ui.ButtonBase().Key(key).Style(
		mygostyle.Width(stackSpineWidth), mygostyle.NoShrink(true), mygostyle.Height(mygostyle.Fill), mygostyle.Radius(8),
		mygostyle.Background(func() mygostyle.Color {
			if hovered.Get() {
				return p.CardHover
			}
			return p.SurfaceSub
		}),
		mygostyle.BorderWidth(1.2),
		mygostyle.BorderColor(func() mygostyle.Color {
			if hovered.Get() {
				return p.AccentBorder
			}
			if stateMemo.Get().hasAlert {
				return p.Warning.Alpha(0.55)
			}
			return p.BorderStrong
		}),
		mygostyle.Overflow(mygostyle.Clip), mygostyle.Cursor(mygostyle.CursorPointer),
	).Label(func() string {
		if t := stateMemo.Get().title; t != "" {
			return t
		}
		return key
	})
	spine.OnHover(hovered.Set)

	spine.Children(func() {
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.Padding(0), mygostyle.Align(mygostyle.Center)).Children(func() {
			ui.Box().Style(
				mygostyle.Width(mygostyle.Fill), mygostyle.Height(3), mygostyle.NoShrink(true),
				mygostyle.Background(func() mygostyle.Color {
					if stateMemo.Get().isWSL {
						return p.Cyan
					}
					return p.Accent
				}),
			)
			ui.Column().Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.Padding(7, 4, 6, 4), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center)).Children(func() {
				ui.Row().Style(mygostyle.Gap(3), mygostyle.Align(mygostyle.Center)).Children(func() {
					ui.Box().Style(
						uikit.SizeAttr(6.5, 6.5), mygostyle.Radius(99), mygostyle.NoShrink(true),
						mygostyle.Background(func() mygostyle.Color {
							return stateMemo.Get().dotColor
						}),
					)
					ui.Text(func() string {
						num := stateMemo.Get().layerNum
						if num <= 0 {
							return ""
						}
						return fmt.Sprintf("#%d", num)
					}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
				})
				ui.Box().Style(
					mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.NoShrink(true),
					mygostyle.Background(func() mygostyle.Color {
						if stateMemo.Get().isWSL {
							return p.CyanSoft
						}
						return p.AccentSoft
					}),
				).Children(func() {
					ui.Text(func() string {
						if stateMemo.Get().isWSL {
							return "WSL"
						}
						return "Win"
					}).Style(
						mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.SingleLine(true),
						mygostyle.TextColor(func() mygostyle.Color {
							if stateMemo.Get().isWSL {
								return p.Cyan
							}
							return p.Accent
						}),
					)
				})
				ui.Show(func() bool {
					return stateMemo.Get().tabCount > 1
				}, func() {
					ui.Box().Style(mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.Background(p.SurfaceSub), mygostyle.NoShrink(true)).Children(func() {
						ui.Text(func() string {
							return i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": stateMemo.Get().tabCount})
						}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
					})
				})
				ui.Show(func() bool {
					return stateMemo.Get().hasAlert
				}, func() {
					ui.Box().Style(uikit.SizeAttr(18, 18), mygostyle.Radius(99), mygostyle.Background(p.WarningSoft), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Warning.Alpha(0.45)), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.Warning))
					})
				})
				ui.Text(func() string {
					if t := stateMemo.Get().title; t != "" {
						return formatSpineVerticalTitle(t, 8)
					}
					return ""
				}).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.TextAlign(mygostyle.Center))
				ui.Spacer()
				if allowClose {
					cls := ui.ButtonBase().Key(key+"-cls").Style(
						uikit.SizeAttr(20, 20), mygostyle.Radius(4),
						mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
						mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer),
					).Label(i18n.T("t_common_close"))
					cls.Children(func() {
						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted))
					})
					if onClose != nil {
						cls.OnClick(uikit.Action(func() {
							onClose(cls.Bounds())
						}))
					}
				}
			})
		})
	})

	if onClick != nil {
		spine.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) renderStackCascadeOccludedReactive(p uikit.Palette, key string, shell ui.Element, trackFn func(), resolve func() stackOccludedViewState, onClick func(), onClose func(ui.Rect)) {
	hovered := ui.NewSignal(false)
	stateMemo := ui.NewMemo(func() stackOccludedViewState {
		trackFn()
		return resolve()
	})

	shell.Style(
		mygostyle.Radius(10), mygostyle.Background(p.SurfaceSub), mygostyle.BorderWidth(1.2),
		mygostyle.BorderColor(func() mygostyle.Color {
			if hovered.Get() {
				return p.AccentBorder
			}
			if stateMemo.Get().hasAlert {
				return p.Warning.Alpha(0.55)
			}
			return p.BorderStrong
		}),
		mygostyle.Shadow(mygostyle.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: p.ShadowCard}),
		mygostyle.Overflow(mygostyle.Clip), mygostyle.Cursor(mygostyle.CursorPointer),
	).Label(func() string {
		if t := stateMemo.Get().title; t != "" {
			return t
		}
		return key
	})
	shell.OnHover(hovered.Set)

	renderBar := func(titleAtBottom bool) {
		bwTop, bwBot := float32(0), float32(1)
		if titleAtBottom {
			bwTop, bwBot = 1, 0
		}

		ui.Row().Unselectable().Style(mygostyle.Height(stackCascadeStepY), mygostyle.NoShrink(true), mygostyle.Padding(0, 10), mygostyle.Gap(6), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Card), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(bwTop, 0, bwBot, 0)).Children(func() {
			ui.Box().Style(
				uikit.SizeAttr(6.5, 6.5), mygostyle.Radius(99), mygostyle.NoShrink(true),
				mygostyle.Background(func() mygostyle.Color {
					return stateMemo.Get().dotColor
				}),
			)
			ui.Text(func() string {
				num := stateMemo.Get().layerNum
				if num <= 0 {
					return ""
				}
				return fmt.Sprintf("#%d", num)
			}).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
			ui.Box().Style(
				mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.NoShrink(true),
				mygostyle.Background(func() mygostyle.Color {
					if stateMemo.Get().isWSL {
						return p.CyanSoft
					}
					return p.AccentSoft
				}),
			).Children(func() {
				ui.Text(func() string {
					if stateMemo.Get().isWSL {
						return "WSL"
					}
					return "Win"
				}).Style(
					mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.SingleLine(true),
					mygostyle.TextColor(func() mygostyle.Color {
						if stateMemo.Get().isWSL {
							return p.Cyan
						}
						return p.Accent
					}),
				)
			})
			ui.Show(func() bool {
				return stateMemo.Get().tabCount > 1
			}, func() {
				ui.Box().Style(mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.Background(p.AccentSoft), mygostyle.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						return i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": stateMemo.Get().tabCount})
					}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
				})
			})
			ui.Text(func() string {
				return stateMemo.Get().title
			}).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextSecondary), mygostyle.MaxWidth(240), mygostyle.SingleLine(true))
			ui.Show(func() bool {
				return stateMemo.Get().tail != ""
			}, func() {
				ui.Text("·").Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
			})
			ui.Text(func() string {
				return stateMemo.Get().tail
			}).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())), mygostyle.TextColor(p.TextMuted), mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Show(func() bool {
				return stateMemo.Get().hasAlert
			}, func() {
				m.renderGentleAlertTag(p)
			})
			cls := ui.ButtonBase().Key(key+"-cls").Style(
				uikit.SizeAttr(18, 18), mygostyle.Radius(4),
				mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
				mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer),
			).Label(i18n.T("t_common_close"))
			cls.Children(func() {
				ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted))
			})
			if onClose != nil {
				cls.OnClick(uikit.Action(func() {
					onClose(cls.Bounds())
				}))
			}
		})
	}

	sideColFn := func(alpha float32) func() mygostyle.Color {
		return func() mygostyle.Color {
			if stateMemo.Get().isWSL {
				return p.Cyan.Alpha(alpha)
			}
			return p.Accent.Alpha(alpha)
		}
	}

	renderBody := func(titleAtBottom bool) {
		ui.Row().Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.Align(mygostyle.Stretch)).Children(func() {
			if titleAtBottom {
				ui.Box().Style(mygostyle.Grow(1), mygostyle.Height(mygostyle.Fill), mygostyle.Background(p.Canvas.Alpha(0.35)))
				ui.Box().Style(mygostyle.Width(stackCascadeStepX-3), mygostyle.Height(mygostyle.Fill), mygostyle.Background(sideColFn(0.06)), mygostyle.NoShrink(true))
				ui.Box().Style(mygostyle.Width(3), mygostyle.Height(mygostyle.Fill), mygostyle.Background(sideColFn(0.75)), mygostyle.NoShrink(true))
			} else {
				ui.Box().Style(mygostyle.Width(3), mygostyle.Height(mygostyle.Fill), mygostyle.Background(sideColFn(0.75)), mygostyle.NoShrink(true))
				ui.Box().Style(mygostyle.Width(stackCascadeStepX-3), mygostyle.Height(mygostyle.Fill), mygostyle.Background(sideColFn(0.06)), mygostyle.NoShrink(true))
				ui.Box().Style(mygostyle.Grow(1), mygostyle.Height(mygostyle.Fill), mygostyle.Background(p.Canvas.Alpha(0.35)))
			}
		})
	}

	shell.Children(func() {
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() bool {
				return stateMemo.Get().titleAtBottom
			}, func(atBottom bool) {
				if atBottom {
					renderBody(true)
					renderBar(true)
				} else {
					renderBar(false)
					renderBody(false)
				}
			})
		})
	})

	if onClick != nil {
		shell.OnClick(uikit.Action(onClick))
	}
}

// --- Per-Card Horizontal Sub-Tabs ---

func (m *Module) syncCardTabGroups() {
	if len(m.codeWS.CardTabGroups) == 0 {
		return
	}
	alive := make(map[string]bool, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		alive[s.ID] = true
	}

	type rekeyItem struct {
		oldHost string
		newHost string
		group   *termCardTabGroup
	}
	var rekeys []rekeyItem
	var deletes []string

	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil {
			deletes = append(deletes, hostID)
			continue
		}
		seen := make(map[string]bool, len(g.Tabs))
		surviving := make([]string, 0, len(g.Tabs))
		prevActiveIdx := -1
		for idx, id := range g.Tabs {
			if id == g.ActiveID {
				prevActiveIdx = idx
			}
			if alive[id] && !seen[id] {
				seen[id] = true
				surviving = append(surviving, id)
			}
		}
		if len(surviving) == 0 {
			deletes = append(deletes, hostID)
			continue
		}
		g.Tabs = surviving
		if !seen[g.ActiveID] {
			pick := prevActiveIdx
			if pick < 0 {
				pick = 0
			}
			if pick >= len(surviving) {
				pick = len(surviving) - 1
			}
			g.ActiveID = surviving[pick]
		}
		newHost := surviving[0]
		if newHost != hostID {
			g.HostID = newHost
			rekeys = append(rekeys, rekeyItem{oldHost: hostID, newHost: newHost, group: g})
		} else if len(surviving) <= 1 {
			deletes = append(deletes, hostID)
		}
	}

	for _, id := range deletes {
		delete(m.codeWS.CardTabGroups, id)
	}
	for _, rk := range rekeys {
		delete(m.codeWS.CardTabGroups, rk.oldHost)
		for _, st := range m.codeWS.DockTopStacks {
			if st == nil {
				continue
			}
			for i, id := range st.Order {
				if id == rk.oldHost {
					st.Order[i] = rk.newHost
				}
			}
			if st.ActiveID == rk.oldHost {
				st.ActiveID = rk.newHost
			}
		}
		for i := range m.codeWS.Data.Canvas.Windows {
			if m.codeWS.Data.Canvas.Windows[i].Kind == "term" && m.codeWS.Data.Canvas.Windows[i].SessionID == rk.oldHost {
				m.codeWS.Data.Canvas.Windows[i].SessionID = rk.newHost
			}
		}
		if m.codeWS.DockPlacement != nil {
			if slot, ok := m.codeWS.DockPlacement[rk.oldHost]; ok {
				m.codeWS.DockPlacement[rk.newHost] = slot
				if slot == "top" {
					delete(m.codeWS.DockBottomVisible, rk.newHost)
				} else if slot == "bottom" {
					if m.codeWS.DockBottomVisible == nil {
						m.codeWS.DockBottomVisible = map[string]bool{}
					}
					if vis, had := m.codeWS.DockBottomVisible[rk.oldHost]; had {
						m.codeWS.DockBottomVisible[rk.newHost] = vis
					} else {
						m.codeWS.DockBottomVisible[rk.newHost] = true
					}
					if m.codeWS.DockFocusedBottomID == rk.oldHost {
						m.codeWS.DockFocusedBottomID = rk.newHost
					}
					for _, z := range m.codeWS.DockBottomZones {
						if z == nil {
							continue
						}
						for i, id := range z.PaneIDs {
							if id == rk.oldHost {
								z.PaneIDs[i] = rk.newHost
							}
						}
						if z.ActivePaneID == rk.oldHost {
							z.ActivePaneID = rk.newHost
						}
					}
				}
			}
		}
		if len(rk.group.Tabs) > 1 {
			m.codeWS.CardTabGroups[rk.newHost] = rk.group
		}
	}
}

func (m *Module) isCardSecondaryTab(sessID string) bool {
	if sessID == "" || len(m.codeWS.CardTabGroups) == 0 {
		return false
	}
	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil || hostID == sessID {
			continue
		}
		for _, id := range g.Tabs {
			if id == sessID {
				return true
			}
		}
	}
	return false
}

func (m *Module) findCardHostForSession(sessID string) string {
	if sessID == "" {
		return ""
	}
	if _, ok := m.codeWS.CardTabGroups[sessID]; ok {
		return sessID
	}
	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil {
			continue
		}
		for _, id := range g.Tabs {
			if id == sessID {
				return hostID
			}
		}
	}
	return sessID
}

func (m *Module) workspaceCardHostSession(sess *embeddedTermSession) *embeddedTermSession {
	if sess != nil {
		if hostID := m.findCardHostForSession(sess.ID); hostID != sess.ID {
			if host := m.workspaceFindSessionByID(hostID); host != nil {
				return host
			}
		}
	}
	return sess
}

func (m *Module) cardTabSessions(hostSess *embeddedTermSession) (tabs []*embeddedTermSession, activeIdx int, activeSess *embeddedTermSession) {
	if hostSess == nil {
		return nil, 0, nil
	}
	g := m.codeWS.CardTabGroups[hostSess.ID]
	if g == nil || len(g.Tabs) <= 1 {
		return []*embeddedTermSession{hostSess}, 0, hostSess
	}
	tabs = make([]*embeddedTermSession, 0, len(g.Tabs))
	activeIdx = -1
	for _, id := range g.Tabs {
		if s := m.workspaceFindSessionByID(id); s != nil {
			if id == g.ActiveID {
				activeIdx = len(tabs)
			}
			tabs = append(tabs, s)
		}
	}
	if len(tabs) == 0 {
		return []*embeddedTermSession{hostSess}, 0, hostSess
	}
	if activeIdx < 0 || activeIdx >= len(tabs) {
		activeIdx = len(tabs) - 1
	}
	return tabs, activeIdx, tabs[activeIdx]
}

func (m *Module) cardHasAnyAttention(hostSess *embeddedTermSession) bool {
	tabs, _, _ := m.cardTabSessions(hostSess)
	for _, s := range tabs {
		if s != nil && s.NeedsAttention {
			return true
		}
	}
	return false
}

func (m *Module) attachSessionAsCardTab(hostID, newSessID string) {
	if hostID == "" || newSessID == "" || hostID == newSessID {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	if m.codeWS.CardTabGroups == nil {
		m.codeWS.CardTabGroups = map[string]*termCardTabGroup{}
	}
	g := m.codeWS.CardTabGroups[hostID]
	if g == nil {
		g = &termCardTabGroup{
			HostID:   hostID,
			Tabs:     []string{hostID},
			ActiveID: hostID,
		}
		m.codeWS.CardTabGroups[hostID] = g
	}
	exists := false
	for _, id := range g.Tabs {
		if id == newSessID {
			exists = true
			break
		}
	}
	if !exists {
		g.Tabs = append(g.Tabs, newSessID)
	}
	g.ActiveID = newSessID

	if m.codeWS.DockPlacement == nil {
		m.codeWS.DockPlacement = map[string]string{}
	}
	hostSlot := m.codeWS.DockPlacement[hostID]
	if hostSlot != "bottom" {
		hostSlot = "top"
	}
	m.codeWS.DockPlacement[newSessID] = hostSlot
	delete(m.codeWS.DockBottomVisible, newSessID)
	m.removePaneFromDockBottomZones(newSessID)
	m.invalidateDockSync()
	m.codeWS.ActiveTermID = newSessID
	m.term.ActiveSessionID = newSessID
}

func (m *Module) selectCardTab(hostID, tabSessID string) {
	if hostID == "" || tabSessID == "" {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	g := m.codeWS.CardTabGroups[hostID]
	if g == nil {
		return
	}
	found := false
	for _, id := range g.Tabs {
		if id == tabSessID {
			found = true
			break
		}
	}
	if !found {
		return
	}

	ts := m.workspaceFindSessionByID(tabSessID)
	if ts != nil && ts.isLazyStandby() {
		m.materializeLazySession(ts)
	}
	wasAlert := ts != nil && (ts.NeedsAttention || ts.Activity == "attention")
	sameSelection := g.ActiveID == tabSessID && m.codeWS.ActiveTermID == tabSessID && m.term.ActiveSessionID == tabSessID
	dockChanged := false
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		switch m.codeWS.DockPlacement[hostID] {
		case "bottom":
			if m.codeWS.DockFocusedBottomID != hostID {
				m.codeWS.DockFocusedBottomID = hostID
				dockChanged = true
			}
			if oz := m.findDockBottomZoneByPane(hostID); oz != nil {
				if m.codeWS.DockActiveBottomZoneID != oz.ID || oz.ActivePaneID != hostID {
					m.codeWS.DockActiveBottomZoneID = oz.ID
					oz.ActivePaneID = hostID
					dockChanged = true
				}
			}
		case "top":
			if m.codeWS.DockFocusedBottomID != "" {
				m.codeWS.DockFocusedBottomID = ""
				dockChanged = true
			}
		}
	}
	g.ActiveID = tabSessID
	m.codeWS.ActiveTermID = tabSessID
	m.term.ActiveSessionID = tabSessID
	if ts != nil {
		m.markSessionSeen(ts)
		if ap := ts.activePane(); ap != nil {
			ap.requestFocus()
		}
	}
	if sameSelection && !wasAlert && !dockChanged {
		uikit.MarkScopedUpdate()
		return
	}
	m.trackFeature(telemetry.CategorySwitch, "workspace.card.switch_tab", "workspace", map[string]string{"via": "click"})
	m.bumpTerminalFocusChange()
}

func (m *Module) cycleCardTab(hostID string, delta int) {
	if hostID == "" || delta == 0 {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	g := m.codeWS.CardTabGroups[hostID]
	if g == nil || len(g.Tabs) < 2 {
		return
	}
	n := len(g.Tabs)
	cur := 0
	for i, id := range g.Tabs {
		if id == g.ActiveID {
			cur = i
			break
		}
	}
	next := (cur + delta%n + n) % n
	nextID := g.Tabs[next]
	g.ActiveID = nextID
	m.codeWS.ActiveTermID = nextID
	m.term.ActiveSessionID = nextID
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		switch m.codeWS.DockPlacement[hostID] {
		case "bottom":
			m.codeWS.DockFocusedBottomID = hostID
		case "top":
			m.codeWS.DockFocusedBottomID = ""
		}
	}
	if ts := m.workspaceFindSessionByID(nextID); ts != nil {
		if ts.isLazyStandby() {
			m.materializeLazySession(ts)
		}
		m.markSessionSeen(ts)
		if ap := ts.activePane(); ap != nil {
			ap.requestFocus()
		}
	}
	dir := "next"
	if delta < 0 {
		dir = "prev"
	}
	m.trackFeature(telemetry.CategorySwitch, "workspace.card.switch_tab", "workspace", map[string]string{"via": "cycle", "dir": dir})
	m.bumpTerminalFocusChange()
}

func (m *Module) cycleFocusedWorkspaceCardTab(delta int) {
	if delta == 0 {
		return
	}
	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutDock:
		if m.codeWS.Data.Dock.TopMode == "stack" {
			st := m.ensureDefaultDockTopStack()
			if st != nil && st.ActiveID != "" {
				m.cycleCardTab(st.ActiveID, delta)
				return
			}
		}
		if m.codeWS.DockFocusedBottomID != "" {
			m.cycleCardTab(m.codeWS.DockFocusedBottomID, delta)
		}
	case codews.LayoutCanvas:
		cv := &m.codeWS.Data.Canvas
		targetHost := ""
		if m.codeWS.CanvasFocusedWinID != "" {
			for _, w := range cv.Windows {
				if w.ID == m.codeWS.CanvasFocusedWinID && w.Kind == "term" && w.SessionID != "" {
					targetHost = w.SessionID
					break
				}
			}
		}
		if targetHost == "" && m.codeWS.ActiveTermID != "" {
			actHost := m.findCardHostForSession(m.codeWS.ActiveTermID)
			for _, w := range cv.Windows {
				if w.Kind == "term" && w.SessionID == actHost {
					targetHost = w.SessionID
					break
				}
			}
		}
		if targetHost == "" {
			bestZ := -1
			for _, w := range cv.Windows {
				if w.Kind == "term" && w.SessionID != "" && w.Z >= bestZ {
					bestZ = w.Z
					targetHost = w.SessionID
				}
			}
		}
		if targetHost != "" {
			m.cycleCardTab(targetHost, delta)
		}
	}
}

func (m *Module) cardGroupCloseStats(hostID string) (title string, tabCount, runningCount int) {
	if hostID == "" {
		return "", 0, 0
	}
	hostID = m.findCardHostForSession(hostID)
	ids := []string{hostID}
	if g := m.codeWS.CardTabGroups[hostID]; g != nil && len(g.Tabs) > 0 {
		ids = append([]string(nil), g.Tabs...)
	}
	for _, id := range ids {
		s := m.workspaceFindSessionByID(id)
		if s == nil {
			continue
		}
		if title == "" {
			title = s.displayTitle()
		}
		tabCount++
		if s.hasRunningPane() {
			runningCount++
		}
	}
	if tabCount == 0 {
		tabCount = len(ids)
	}
	return title, tabCount, runningCount
}

// requestCloseCardGroupSessions 在叠放层包含多个标签页（>=2）时弹出二次确认，防止误关整层会话；仅 1 个终端时直接关闭。
func (m *Module) requestCloseCardGroupSessions(hostID string) {
	m.requestCloseCardGroupSessionsAt(hostID, ui.Rect{})
}

func (m *Module) requestCloseCardGroupSessionsAt(hostID string, triggerRect ui.Rect) {
	if hostID == "" {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	title, tabCount, runningCount := m.cardGroupCloseStats(hostID)
	if tabCount < 2 {
		m.closeCardGroupSessions(hostID)
		return
	}
	if title == "" {
		title = hostID
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_codews_stack_close_layer_confirm_title"),
		Message: i18n.Tf("t_codews_stack_close_layer_confirm_msg", i18n.Args{
			"title":   title,
			"tabs":    tabCount,
			"running": runningCount,
		}),
		ConfirmLabel:  i18n.T("t_codews_stack_close_layer_confirm_btn"),
		Danger:        true,
		RetriggerRect: triggerRect,
		RetriggerKey:  "close_layer:" + hostID,
		OnConfirm: func() {
			m.closeCardGroupSessions(hostID)
		},
	})
}

func (m *Module) closeCardGroupSessions(hostID string) {
	if hostID == "" {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	ids := []string{hostID}
	if g := m.codeWS.CardTabGroups[hostID]; g != nil && len(g.Tabs) > 0 {
		ids = append([]string(nil), g.Tabs...)
	}
	delete(m.codeWS.CardTabGroups, hostID)
	for _, id := range ids {
		m.closeTerminalSession(id)
	}
}

func (m *Module) launchCardSubTab(hostSess *embeddedTermSession, targetOverride, agentID, customCmd, titleOverride string) *embeddedTermSession {
	if hostSess == nil {
		return nil
	}
	_, _, curSess := m.cardTabSessions(hostSess)
	if curSess == nil {
		curSess = hostSess
	}

	dockDefault := m.codeWS.Data.Dock.TopDefault
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		hostID := m.findCardHostForSession(hostSess.ID)
		if m.codeWS.DockPlacement[hostID] == "bottom" {
			dockDefault = m.codeWS.Data.Dock.BottomDefault
		}
	}

	target := strings.TrimSpace(targetOverride)
	if target == "" {
		if m.codeWS.Data.LayoutMode == codews.LayoutDock && strings.TrimSpace(dockDefault.Target) != "" {
			target = dockDefault.Target
		} else if isSessionWSL(curSess) {
			if curSess.Profile.Distro != "" {
				target = "wsl:" + curSess.Profile.Distro
			} else {
				target = "wsl"
			}
		} else {
			target = "win"
		}
	}
	agent := strings.TrimSpace(agentID)
	if agent == "" {
		if m.codeWS.Data.LayoutMode == codews.LayoutDock && strings.TrimSpace(dockDefault.AgentID) != "" {
			agent = dockDefault.AgentID
		} else {
			agent = "shell"
		}
	}

	prof, isWSL, env, err := m.workspaceResolveTerminalTarget(target)
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return nil
	}

	projID := curSess.ProjectID
	projName := ""
	workDir := ""
	if ap := curSess.activePane(); ap != nil {
		rawDir := strings.TrimSpace(ap.currentDir())
		if rawDir != "" {
			if isWSL {
				if strings.HasPrefix(rawDir, "/") {
					workDir = rawDir
				} else if wslDir, ok := termkit.WindowsToWSLPath(rawDir); ok {
					workDir = wslDir
				} else {
					workDir = rawDir
				}
			} else {
				sourceEnv := ap.Env
				if sourceEnv.Distro == "" {
					sourceEnv.Distro = curSess.Profile.Distro
				}
				workDir = resolveSafeWindowsWorkDir(rawDir, sourceEnv)
			}
		}
	}
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == projID {
			projName = f.Name
			if workDir == "" {
				if isWSL {
					if wslDir, ok := termkit.WindowsToWSLPath(f.Path); ok {
						workDir = wslDir
					} else {
						workDir = f.Path
					}
				} else {
					workDir = resolveSafeWindowsWorkDir(f.Path, env)
				}
			} else if !equalPath(workDir, f.Path) {
				if wslRoot, ok := termkit.WindowsToWSLPath(f.Path); !ok || !strings.EqualFold(strings.TrimRight(workDir, "/"), strings.TrimRight(wslRoot, "/")) {
					if base := filepath.Base(strings.TrimRight(workDir, `/\`)); base != "" && base != "." {
						projName = base
					}
				}
			}
			break
		}
	}
	if workDir == "" {
		if af := m.activeCodeFolder(); af != nil {
			if projID == "" {
				projID = af.ID
			}
			if projName == "" {
				projName = af.Name
			}
			if isWSL {
				if wslDir, ok := termkit.WindowsToWSLPath(af.Path); ok {
					workDir = wslDir
				} else {
					workDir = af.Path
				}
			} else {
				workDir = resolveSafeWindowsWorkDir(af.Path, env)
			}
		}
	}
	if !isWSL {
		workDir = resolveSafeWindowsWorkDir(workDir, env)
	}
	if projName == "" && workDir != "" {
		projName = filepath.Base(strings.TrimRight(workDir, `/\`))
	}

	if !isWSL && m.confirmCompatibleWindowsShell(prof, workDir, func(profileID string) {
		m.launchCardSubTab(hostSess, "profile:"+profileID, agentID, customCmd, titleOverride)
	}) {
		return nil
	}

	cmd := strings.TrimSpace(customCmd)
	preset := termkit.FindAgentPreset(agent)
	if cmd == "" && agent != "" && agent != "shell" {
		cmd = preset.Command
	}
	envTag := "Win"
	if isWSL {
		envTag = "WSL"
	}
	title := strings.TrimSpace(titleOverride)
	if title == "" {
		base := preset.ShortLabel
		if base == "" {
			if prof.Name != "" && (agent == "" || agent == "shell") {
				base = prof.Name
			} else {
				base = "Shell"
			}
		}
		if projName != "" {
			title = fmt.Sprintf("[%s] %s · %s", envTag, base, projName)
		} else {
			title = fmt.Sprintf("[%s] %s", envTag, base)
		}
	}

	sess, err := m.openEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:             title,
		WorkDir:           workDir,
		Command:           cmd,
		Env:               env,
		ProfileID:         prof.ID,
		ProjectID:         projID,
		AgentID:           agent,
		StayInCurrentView: true,
	})
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return nil
	}
	if sess != nil {
		if hostSess != nil && hostSess.WorkspaceKey != "" {
			sess.WorkspaceKey = hostSess.WorkspaceKey
		}
		m.attachSessionAsCardTab(hostSess.ID, sess.ID)
		m.trackFeature(telemetry.CategoryLaunch, "workspace.card.new_tab", "workspace", map[string]string{
			"env":   strings.ToLower(envTag),
			"agent": strings.ToLower(agent),
		})
	}
	return sess
}

func (m *Module) buildTerminalEnvAgentMenu(menu *ui.Menu, onPick func(target, agentID string)) {
	winProfs := m.workspaceAvailableWinProfiles()
	wslProfs := m.workspaceAvailableWSLProfiles()
	menu.Submenu("Windows", func(sm *ui.Menu) {
		if len(winProfs) == 0 {
			sm.Item(i18n.T("t_codews_dock_env_win")).Icon(uikit.MenuIconForTool("powershell")).OnClick(uikit.Action(func() {
				onPick("win", "shell")
			}))
		} else {
			for _, wp := range winProfs {
				wpCopy := wp
				ico := uikit.MenuIconForShellProfile(wpCopy.Kind, wpCopy.Name, wpCopy.Program, wpCopy.OSFamily)
				sm.Item(wpCopy.Name).Icon(ico).OnClick(uikit.Action(func() {
					onPick("profile:"+wpCopy.ID, "shell")
				}))
			}
		}
		sm.Separator()
		for _, ap := range termkit.BuiltinAgentPresets() {
			if strings.EqualFold(ap.ID, "shell") {
				continue
			}
			apCopy := ap
			ico := uikit.MenuIconForAgent(firstNonEmpty(apCopy.BrandIconID, apCopy.ID))
			sm.Item(apCopy.ShortLabel).Icon(ico).OnClick(uikit.Action(func() {
				onPick("win", apCopy.ID)
			}))
		}
	}).Icon(uikit.MenuIconForOS("windows11"))
	for _, wslp := range wslProfs {
		wslCopy := wslp
		osFam := firstNonEmpty(wslCopy.OSFamily, uikit.ResolveOSFamilyFromName(wslCopy.Distro))
		menu.Submenu("WSL · "+wslCopy.Distro, func(sm *ui.Menu) {
			target := "wsl:" + wslCopy.Distro
			sm.Item(i18n.T("t_codews_dock_tool_shell")).Icon(uikit.MenuIconForTool("shell")).OnClick(uikit.Action(func() {
				onPick(target, "shell")
			}))
			sm.Separator()
			for _, ap := range termkit.BuiltinAgentPresets() {
				if strings.EqualFold(ap.ID, "shell") {
					continue
				}
				apCopy := ap
				ico := uikit.MenuIconForAgent(firstNonEmpty(apCopy.BrandIconID, apCopy.ID))
				sm.Item(apCopy.ShortLabel).Icon(ico).OnClick(uikit.Action(func() {
					onPick(target, apCopy.ID)
				}))
			}
		}).Icon(uikit.MenuIconForOS(osFam))
	}
}

func (m *Module) isCardGroupRenaming(hostSess *embeddedTermSession) bool {
	if hostSess == nil || m.codeWS.RenamingTermID == "" {
		return false
	}
	if m.codeWS.RenamingTermID == hostSess.ID {
		return true
	}
	tabs, _, _ := m.cardTabSessions(hostSess)
	for _, ts := range tabs {
		if ts != nil && ts.ID == m.codeWS.RenamingTermID {
			return true
		}
	}
	return false
}

func (m *Module) renderCardHeaderTabArea(p uikit.Palette, keyPrefix string, hostSess *embeddedTermSession, onClose func(tabID string)) {
	if hostSess == nil {
		return
	}
	hostID := hostSess.ID

	ui.DynamicOn(func() bool {
		m.termRev.Track()
		_ = m.dockRev.Get()
		_ = m.canvasRev.Get()
		curHost := m.workspaceFindSessionByID(hostID)
		if curHost == nil {
			return false
		}
		tabs, _, _ := m.cardTabSessions(curHost)
		return len(tabs) > 1
	}, func(multi bool) {
		if !multi {
			type singleCardTabKey struct {
				sessID   string
				isWSL    bool
				renaming bool
				locale   string
			}
			ui.DynamicOn(func() singleCardTabKey {
				m.termRev.Track()
				_ = m.dockRev.Get()
				_ = m.canvasRev.Get()
				curHost := m.workspaceFindSessionByID(hostID)
				if curHost == nil {
					return singleCardTabKey{}
				}
				_, _, activeSess := m.cardTabSessions(curHost)
				if activeSess == nil {
					activeSess = curHost
				}
				return singleCardTabKey{
					sessID:   activeSess.ID,
					isWSL:    isSessionWSL(activeSess),
					renaming: m.renamingWorkspaceTermAt(activeSess.ID, termRenameCard),
					locale:   i18n.Active(),
				}
			}, func(sk singleCardTabKey) {
				if sk.sessID == "" {
					return
				}
				activeSess := m.workspaceFindSessionByID(sk.sessID)
				if activeSess == nil {
					return
				}
				if sk.isWSL {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "WSL")
				} else {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "Win")
				}
				if sk.renaming {
					ui.Row().Key(keyPrefix+"-rn-box-"+activeSess.ID).Style(mygostyle.Grow(1), mygostyle.MinWidth(90), mygostyle.Height(22), mygostyle.Padding(0, 6), mygostyle.Radius(5), mygostyle.Background(p.Input), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder), mygostyle.Align(mygostyle.Center)).Children(func() {
						m.renderInlineRenameTermInput(p, keyPrefix+"-rn-"+activeSess.ID, activeSess, p.FS(11.5))
					})
				} else {
					sid := activeSess.ID
					titleRow := ui.Row().Key(keyPrefix+"-stitle-"+sid).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Align(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer))
					titleRow.Children(func() {
						ui.Text(func() string {
							m.termRev.Track()
							_ = m.dockRev.Get()
							_ = m.canvasRev.Get()
							if cur := m.workspaceFindSessionByID(sid); cur != nil {
								return cur.displayTitle()
							}
							return ""
						}).Style(mygostyle.FontSize(p.FS(12)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text), mygostyle.Grow(1), mygostyle.SingleLine(true))
					})
					sTitleCtx := ui.Current()
					sTitleDraggingOut := false
					titleRow.OnPointer(func(ev ui.PointerEvent) {
						switch ev.Kind {
						case ui.PointerPress:
							if ev.Button == 0 && ev.Clicks == 1 && !m.renamingWorkspaceTermAt(sid, termRenameCard) {
								sTitleDraggingOut = true
							}
						case ui.PointerMove:
							if sTitleDraggingOut && isPointerOutsideWindow(ev, sTitleCtx) {
								sTitleDraggingOut = false
								uikit.Action(func() {
									_ = m.TearOutWorkspaceSession(sid, true, true)
								})()
							}
						case ui.PointerRelease, ui.PointerCancel:
							sTitleDraggingOut = false
						}
					})
				}
			})
			return
		}

		ui.ScrollView().Style(mygostyle.Direction(mygostyle.Horizontal), mygostyle.Overflow(mygostyle.ScrollX), mygostyle.Height(26), mygostyle.Grow(1), mygostyle.MinWidth(0)).Children(func() {
			ui.Row().Style(mygostyle.Height(26), mygostyle.Gap(4), mygostyle.Align(mygostyle.Center)).Children(func() {
				// 使用按 tabID 持久键控的 ui.For + 零分配响应式样式闭包：
				// 点击切换横向子标签时 0 个标签节点销毁重建，彻底消除卡顿与横向滚条抖动。
				ui.For(func() []string {
					m.termRev.Track()
					_ = m.dockRev.Get()
					_ = m.canvasRev.Get()
					curHost := m.workspaceFindSessionByID(hostID)
					if curHost == nil {
						return nil
					}
					tabs, _, _ := m.cardTabSessions(curHost)
					ids := make([]string, 0, len(tabs))
					for _, ts := range tabs {
						if ts != nil {
							ids = append(ids, ts.ID)
						}
					}
					return ids
				}, func(id string) string { return id }, func(tabID string) {
					tid := tabID
					ui.DynamicOn(func() bool {
						m.termRev.Track()
						return m.renamingWorkspaceTermAt(tid, termRenameCard)
					}, func(renaming bool) {
						if renaming {
							if ts := m.workspaceFindSessionByID(tid); ts != nil {
								ui.Row().Key(keyPrefix+"-ctab-rn-box-"+tid).Style(mygostyle.Width(150), mygostyle.Height(23), mygostyle.Padding(0, 6), mygostyle.Radius(6), mygostyle.Background(p.Input), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
									m.renderInlineRenameTermInput(p, keyPrefix+"-ctab-rn-"+tid, ts, p.FS(11))
								})
							}
							return
						}

						isCurTab := func() bool {
							curHost := m.workspaceFindSessionByID(hostID)
							if curHost == nil {
								return false
							}
							_, _, activeSess := m.cardTabSessions(curHost)
							return activeSess != nil && activeSess.ID == tid
						}
						tabHovered := ui.NewSignal(false)
						tabBtn := ui.ButtonBase().Key(keyPrefix + "-ctab-" + tid).Style(
							mygostyle.Height(23), mygostyle.Padding(0, 6, 0, 8), mygostyle.Radius(6),
							mygostyle.Align(mygostyle.Center), mygostyle.Gap(4),
							mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.BorderWidth(1),
							mygostyle.Background(func() mygostyle.Color {
								m.termRev.Track()
								_ = m.dockRev.Get()
								if isCurTab() {
									return p.Accent
								}
								if tabHovered.Get() {
									return p.CardHover
								}
								if ts := m.workspaceFindSessionByID(tid); ts != nil && m.hasVisibleTerminalAlert(ts) {
									return p.WarningSoft.Alpha(0.75)
								}
								return p.SurfaceSub.Alpha(0.72)
							}),
							mygostyle.BorderColor(func() mygostyle.Color {
								m.termRev.Track()
								_ = m.dockRev.Get()
								if isCurTab() {
									return mygostyle.Transparent
								}
								if tabHovered.Get() {
									return p.Border
								}
								if ts := m.workspaceFindSessionByID(tid); ts != nil && m.hasVisibleTerminalAlert(ts) {
									return p.Warning.Alpha(0.45)
								}
								return mygostyle.Transparent
							}),
						).Label(func() string {
							m.termRev.Track()
							if ts := m.workspaceFindSessionByID(tid); ts != nil {
								return ts.displayTitle()
							}
							return tid
						})
						tabBtn.OnHover(tabHovered.Set)
						{
							tabCtx := ui.Current()
							tabDraggingOut := false
							tabBtn.OnPointer(func(ev ui.PointerEvent) {
								switch ev.Kind {
								case ui.PointerPress:
									if ev.Button == 0 && ev.Clicks == 1 && !m.renamingWorkspaceTermAt(tid, termRenameCard) {
										tabDraggingOut = true
									}
								case ui.PointerMove:
									if tabDraggingOut && isPointerOutsideWindow(ev, tabCtx) {
										tabDraggingOut = false
										uikit.Action(func() {
											_ = m.TearOutWorkspaceSession(tid, true, true)
										})()
									}
								case ui.PointerRelease, ui.PointerCancel:
									tabDraggingOut = false
								}
							})
						}

						tabBtn.Children(func() {
							ui.Show(func() bool {
								m.termRev.Track()
								_ = m.dockRev.Get()
								if isCurTab() {
									return false
								}
								ts := m.workspaceFindSessionByID(tid)
								return ts != nil && m.hasVisibleTerminalAlert(ts)
							}, func() {
								ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
							})
							ui.Show(func() bool {
								m.termRev.Track()
								_ = m.dockRev.Get()
								if isCurTab() {
									return true
								}
								ts := m.workspaceFindSessionByID(tid)
								return ts == nil || !m.hasVisibleTerminalAlert(ts)
							}, func() {
								ui.Box().Style(uikit.SizeAttr(6, 6), mygostyle.Radius(99), mygostyle.NoShrink(true), mygostyle.Background(func() mygostyle.Color {
									m.termRev.Track()
									_ = m.dockRev.Get()
									ts := m.workspaceFindSessionByID(tid)
									if isCurTab() {
										if ts != nil && !ts.hasRunningPane() {
											return p.AccentText.Alpha(0.55)
										}
										return p.AccentText
									}
									return m.workspaceTerminalStatusDot(p, ts)
								}))
							})

							ui.Text(func() string {
								m.termRev.Track()
								if ts := m.workspaceFindSessionByID(tid); ts != nil && isSessionWSL(ts) {
									return "WSL"
								}
								return "Win"
							}).Style(
								mygostyle.FontSize(p.FS(9)),
								mygostyle.FontWeight(mygostyle.Weight(p.FW(700))),
								mygostyle.SingleLine(true),
								mygostyle.TextColor(func() mygostyle.Color {
									m.termRev.Track()
									_ = m.dockRev.Get()
									if isCurTab() {
										return p.AccentText.Alpha(0.85)
									}
									if ts := m.workspaceFindSessionByID(tid); ts != nil && isSessionWSL(ts) {
										return p.Cyan
									}
									return p.Accent
								}),
							)

							ui.Text(func() string {
								m.termRev.Track()
								if ts := m.workspaceFindSessionByID(tid); ts != nil {
									return ts.displayTitle()
								}
								return tid
							}).Style(
								mygostyle.FontSize(p.FS(11)),
								mygostyle.MaxWidth(170),
								mygostyle.SingleLine(true),
								mygostyle.FontWeight(func() mygostyle.Weight {
									m.termRev.Track()
									_ = m.dockRev.Get()
									if isCurTab() {
										return mygostyle.Weight(p.FW(700))
									}
									if ts := m.workspaceFindSessionByID(tid); ts != nil && m.hasVisibleTerminalAlert(ts) {
										return mygostyle.Weight(p.FW(600))
									}
									return mygostyle.Weight(p.FW(500))
								}),
								mygostyle.TextColor(func() mygostyle.Color {
									m.termRev.Track()
									_ = m.dockRev.Get()
									if isCurTab() {
										return p.AccentText
									}
									if ts := m.workspaceFindSessionByID(tid); ts != nil && m.hasVisibleTerminalAlert(ts) {
										return p.Text
									}
									return p.TextSecondary
								}),
							)

							clsHovered := ui.NewSignal(false)
							tCls := ui.ButtonBase().Key(keyPrefix+"-ctab-cls-"+tid).Style(
								uikit.SizeAttr(15, 15), mygostyle.Radius(4),
								mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
								mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
								mygostyle.Background(func() mygostyle.Color {
									if !clsHovered.Get() {
										return mygostyle.Transparent
									}
									m.termRev.Track()
									_ = m.dockRev.Get()
									if isCurTab() {
										return p.AccentText.Alpha(0.22)
									}
									return p.DangerSoft
								}),
							).Label(i18n.T("t_codews_card_close_tab"))
							tCls.OnHover(clsHovered.Set)
							tCls.Children(func() {
								ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(8.5, 8.5), mygostyle.TextColor(func() mygostyle.Color {
									m.termRev.Track()
									_ = m.dockRev.Get()
									if isCurTab() {
										return p.AccentText.Alpha(0.85)
									}
									return p.TextMuted
								}))
							})
							if onClose != nil {
								tCls.OnClick(uikit.Action(func() {
									onClose(tid)
								}))
							}
						})
						tabBtn.OnClick(uikit.Action(func() {
							m.selectCardTab(hostID, tid)
						}))
					})
				})
			})
		})
	})

	m.renderCardAddSubTabButton(p, keyPrefix, hostSess)

	ui.Show(func() bool {
		m.termRev.Track()
		_ = m.dockRev.Get()
		_ = m.canvasRev.Get()
		curHost := m.workspaceFindSessionByID(hostID)
		if curHost == nil {
			return false
		}
		tabs, _, _ := m.cardTabSessions(curHost)
		return len(tabs) <= 1
	}, func() {
		cls := ui.ButtonBase().Key(keyPrefix+"-ccls-"+hostID).Style(
			uikit.SizeAttr(18, 18), mygostyle.Radius(4),
			mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
			mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
			mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
		).Label(i18n.T("t_common_close"))
		cls.Children(func() {
			ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted))
		})
		if onClose != nil {
			cls.OnClick(uikit.Action(func() {
				curHost := m.workspaceFindSessionByID(hostID)
				if curHost == nil {
					return
				}
				_, _, activeSess := m.cardTabSessions(curHost)
				if activeSess == nil {
					activeSess = curHost
				}
				onClose(activeSess.ID)
			}))
		}
	})
}

// renderCardAddSubTabButton 在叠放卡片/底部卡片/画布卡片标题栏提供清晰紧凑的「+ 标签 | ▾」同层新增子标签组合按钮：
// 单击主按钮即按当前区域默认预设在本层卡片内新建子标签并自动切过去，点右侧箭头可选任意 Windows/WSL/Agent。
func (m *Module) renderCardAddSubTabButton(p uikit.Palette, keyPrefix string, hostSess *embeddedTermSession) {
	if hostSess == nil {
		return
	}
	hostID := hostSess.ID
	resolveDefPreset := func() codews.TerminalLaunchPreset {
		defPreset := m.codeWS.Data.Dock.TopDefault
		if m.codeWS.Data.LayoutMode == codews.LayoutDock {
			hid := m.findCardHostForSession(hostID)
			if m.codeWS.DockPlacement[hid] == "bottom" {
				defPreset = m.codeWS.Data.Dock.BottomDefault
			}
		}
		return defPreset
	}
	lbl := i18n.T("t_codews_card_add_tab_short")

	ui.Row().Key(keyPrefix+"-addtab-grp-"+hostID).Style(mygostyle.Height(20), mygostyle.Radius(5), mygostyle.Background(p.SurfaceSub.Alpha(0.75)), mygostyle.Align(mygostyle.Center), mygostyle.Overflow(mygostyle.Clip), mygostyle.NoShrink(true)).Children(func() {
		addHovered := ui.NewSignal(false)
		addBtn := ui.ButtonBase().Key(keyPrefix+"-addtab-"+hostID).Style(
			mygostyle.Height(18), mygostyle.Padding(0, 5, 0, 5),
			mygostyle.Hover(mygostyle.Background(p.AccentSoft)),
			mygostyle.Align(mygostyle.Center), mygostyle.Gap(3),
			mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
		).Label(i18n.T("t_codews_dock_card_add_subtab"))
		addBtn.OnHover(func(in bool) { addHovered.Set(in) })
		addBtn.Children(func() {
			fgFn := func() mygostyle.Color {
				if addHovered.Get() {
					return p.Accent
				}
				return p.TextSecondary
			}

			ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(fgFn), mygostyle.NoShrink(true))

			ui.Text(lbl).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(fgFn), mygostyle.SingleLine(true))
		})
		addBtn.OnClick(uikit.Action(func() {
			curHost := m.workspaceFindSessionByID(hostID)
			if curHost == nil {
				return
			}
			defPreset := resolveDefPreset()
			m.launchCardSubTab(curHost, defPreset.Target, defPreset.AgentID, "", "")
		}))

		ui.Box().Style(mygostyle.Width(1), mygostyle.Height(11), mygostyle.Background(p.Divider), mygostyle.NoShrink(true))

		dropBtn := ui.ButtonBase().Key(keyPrefix+"-addtab-menu-"+hostID).Style(
			mygostyle.Height(18), mygostyle.Padding(0, 4),
			mygostyle.Hover(mygostyle.Background(p.AccentSoft)),
			mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
			mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
		).Label(i18n.T("t_codews_dock_launch_menu_aria"))
		dropBtn.Children(func() {

			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(8.5, 8.5), mygostyle.TextColor(p.TextMuted))
		})
		dropBtn.Menu(func(menu *ui.Menu) {
			curHost := m.workspaceFindSessionByID(hostID)
			if curHost == nil {
				return
			}
			defPreset := resolveDefPreset()
			defLbl := i18n.Tf("t_codews_menu_open_default_fmt", i18n.Args{"preset": m.dockPresetSummary(defPreset)})
			menu.Item(defLbl).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
				m.launchCardSubTab(curHost, defPreset.Target, defPreset.AgentID, "", "")
			}))
			menu.Separator()
			m.buildTerminalEnvAgentMenu(menu, func(target, agentID string) {
				m.launchCardSubTab(curHost, target, agentID, "", "")
			})
		})
	})
}

func (m *Module) renderGentleAlertTag(p uikit.Palette) {

	ui.Row().Style(mygostyle.Height(18), mygostyle.Padding(0, 6), mygostyle.Gap(3), mygostyle.Radius(99), mygostyle.Background(p.WarningSoft.Alpha(0.78)), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Warning.Alpha(0.38)), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {

		ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))

		ui.Text(i18n.T("t_term_alert_badge_short")).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Warning), mygostyle.SingleLine(true))
	})
}
