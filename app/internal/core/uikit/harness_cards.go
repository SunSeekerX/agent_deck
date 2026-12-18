package uikit

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	harnessInlineDiffMaxLines = 160
	harnessMonoPreviewMaxRune = 16000
)

// HarnessThinkingProps configures a compact collapsible reasoning block for the Agent Harness.
type HarnessThinkingProps struct {
	Key         string
	Title       string
	Content     string
	Streaming   bool
	DefaultOpen bool
	Expanded    *bool
	OnToggle    func(open bool)
}

// RenderHarnessThinkingCard renders a calm, compact collapsible thinking card with optional live streaming dots.
func RenderHarnessThinkingCard(p Palette, props HarnessThinkingProps) {
	initOpen := props.DefaultOpen
	if props.Expanded != nil {
		initOpen = *props.Expanded
	}
	expSig := ui.NewSignal(initOpen)
	key := props.Key
	if key == "" {
		key = "thinking"
	}

	ui.Column().Key("hthk-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(7, 10),
		style.Gap(6),
		style.Radius(10),
		style.Background(p.PurpleSoft.Alpha(0.72)),
		style.BorderWidth(1),
		style.BorderColor(p.Purple.Alpha(0.24)),
	).Children(func() {
		hdr := ui.ButtonBase().Key("hthk-hdr-"+key).Style(
			style.Width(style.Fill),
			style.MinWidth(0),
			style.Padding(1, 2),
			style.Radius(6),
			style.Align(style.Center),
			style.Justify(style.Start),
			style.Gap(7),
			style.Cursor(style.CursorPointer),
			ControlMotion,
		).Label(props.Title)
		hdr.Children(func() {
			ui.Box().Style(SizeAttr(2.5, 13), style.Radius(99), style.Background(p.Purple.Alpha(0.78)), style.NoShrink(true))
			if props.Streaming {
				RenderLoadingDots("hthk-"+key, p.Purple, 3)
			} else {
				ui.Icon(IconSparkle).Style(SizeAttr(12, 12), style.TextColor(p.Purple), style.NoShrink(true))
			}
			ui.Text(props.Title).Style(
				style.FontSize(p.FS(11.5)),
				style.FontWeight(style.Weight(p.FW(600))),
				style.TextColor(p.Purple),
				style.Grow(1),
				style.MinWidth(0),
				style.SingleLine(true),
			)
			ui.Show(expSig.Get, func() {
				ui.Icon(IconChevronDown).Style(SizeAttr(12, 12), style.TextColor(p.Purple.Alpha(0.82)), style.NoShrink(true))
			}, func() {
				ui.Icon(IconChevronRight).Style(SizeAttr(12, 12), style.TextColor(p.Purple.Alpha(0.82)), style.NoShrink(true))
			})
		})
		hdr.OnClick(func() {
			next := !expSig.Peek()
			if props.Expanded != nil {
				*props.Expanded = next
			}
			expSig.Set(next)
			if props.OnToggle != nil {
				props.OnToggle(next)
			}
		})

		ui.Show(func() bool {
			return expSig.Get() && strings.TrimSpace(props.Content) != ""
		}, func() {
			bodyText := capHarnessRunes(props.Content, harnessMonoPreviewMaxRune)
			bodyBox := ui.Box().Selectable().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.Padding(2, 4, 2, 10),
				style.BorderWidth(0, 0, 0, 2),
				style.BorderColor(p.Purple.Alpha(0.32)),
			)
			renderText := func() {
				ui.Text(bodyText).Selectable().Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.FontSize(p.FS(12)),
					style.FontWeight(style.Weight(p.FW(400))),
					style.TextColor(p.TextSecondary),
				)
			}
			bodyBox.Children(func() {
				if isLongHarnessText(bodyText, 800, 12) {
					sv := ui.ScrollView().Key("hthk-sv-"+key).Style(style.Width(style.Fill), style.MinWidth(0), style.MaxHeight(p.FS(240)), style.MinHeight(0))
					AttachResponsiveWheelScroll(sv, nil)
					sv.Children(renderText)
					return
				}
				renderText()
			})
		})
	})
}

// HarnessToolStatus represents the execution lifecycle state of an Agent Harness tool invocation.
type HarnessToolStatus string

const (
	HarnessToolRunning HarnessToolStatus = "running"
	HarnessToolWaiting HarnessToolStatus = "waiting"
	HarnessToolDone    HarnessToolStatus = "done"
	HarnessToolError   HarnessToolStatus = "error"
	HarnessToolDenied  HarnessToolStatus = "denied"
)

// HarnessToolProps configures a compact collapsible tool-execution card inside the conversation stream.
type HarnessToolProps struct {
	Key          string
	Status       HarnessToolStatus
	KindLabel    string
	ToolName     string
	Summary      string
	StatusLabel  string
	DurationText string
	InputText    string
	OutputText   string
	DiffText     string
	InputLabel   string
	OutputLabel  string
	CopyLabel    string
	UndoLabel    string
	OnUndo       func()
	OnCopy       func(text string)
	Expanded     *bool
	OnToggle     func(open bool)
}

// RenderHarnessToolCard renders a sleek 1-line scannable tool card that expands to inline diff, input, and output blocks.
func RenderHarnessToolCard(p Palette, props HarnessToolProps) {
	initOpen := false
	if props.Expanded != nil {
		initOpen = *props.Expanded
	}
	expSig := ui.NewSignal(initOpen)
	key := props.Key
	if key == "" {
		key = "tool"
	}

	accent, softBg, cardBorder, statusIcon := harnessToolVisuals(p, props.Status)
	hasDiff := strings.TrimSpace(props.DiffText) != ""
	hasInput := strings.TrimSpace(props.InputText) != ""
	hasOutput := strings.TrimSpace(props.OutputText) != ""
	hasDetails := hasDiff || hasInput || hasOutput

	kindBg, kindFg := p.CyanSoft, p.Cyan
	if props.Status == HarnessToolError {
		kindBg, kindFg = p.DangerSoft, p.Danger
	} else if props.Status == HarnessToolWaiting {
		kindBg, kindFg = p.WarningSoft, p.Warning
	}

	headerLabel := props.Summary
	if headerLabel == "" {
		headerLabel = props.ToolName
	}
	if headerLabel == "" {
		headerLabel = props.KindLabel
	}

	ui.Column().Key("htool-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(7, 10),
		style.Gap(6),
		style.Radius(10),
		style.Background(p.SurfaceSub.Alpha(0.88)),
		style.BorderWidth(1),
		style.BorderColor(cardBorder),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(6)).Children(func() {
			hdr := ui.ButtonBase().Key("htool-hdr-"+key).Style(
				style.Grow(1),
				style.MinWidth(0),
				style.Padding(1, 2),
				style.Radius(6),
				style.Align(style.Center),
				style.Justify(style.Start),
				style.Gap(7),
				style.Cursor(style.CursorPointer),
				ControlMotion,
			).Label(headerLabel)
			hdr.Children(func() {
				ui.Box().Style(SizeAttr(2.5, 14), style.Radius(99), style.Background(accent.Alpha(0.82)), style.NoShrink(true))
				if props.Status == HarnessToolRunning {
					RenderLoadingDots("htool-"+key, accent, 3)
				} else if statusIcon != nil {
					ui.Icon(statusIcon).Style(SizeAttr(12.5, 12.5), style.TextColor(accent), style.NoShrink(true))
				}
				if props.KindLabel != "" {
					RenderTinyTag(p, kindBg, kindFg, props.KindLabel)
				}
				if props.Summary != "" {
					ui.Text(props.Summary).Style(
						style.FontSize(p.FS(12)),
						style.FontWeight(style.Weight(p.FW(600))),
						style.TextColor(p.Text),
						style.Grow(1),
						style.MinWidth(0),
						style.SingleLine(true),
					)
				}
				if props.ToolName != "" {
					if props.Summary == "" {
						ui.Text(props.ToolName).Style(
							style.FontSize(p.FS(12)),
							style.Font(p.Mono()),
							style.FontWeight(style.Weight(p.MonoFW(600))),
							style.TextColor(p.Text),
							style.Grow(1),
							style.MinWidth(0),
							style.SingleLine(true),
						).Direction(ui.LeftToRight)
					} else {
						ui.Text(props.ToolName).Style(
							style.FontSize(p.FS(10.5)),
							style.Font(p.Mono()),
							style.FontWeight(style.Weight(p.MonoWeight())),
							style.TextColor(p.TextMuted),
							style.MaxWidth(p.FS(180)),
							style.SingleLine(true),
							style.NoShrink(true),
						).Direction(ui.LeftToRight)
					}
				}
				if props.StatusLabel != "" {
					RenderTinyTag(p, softBg, accent, props.StatusLabel)
				}
				if props.DurationText != "" {
					ui.Text(props.DurationText).Style(
						style.FontSize(p.FS(10.5)),
						style.FontFeatures("tnum"),
						style.TextColor(p.TextMuted),
						style.SingleLine(true),
						style.NoShrink(true),
					).Direction(ui.LeftToRight)
				}
				ui.Show(expSig.Get, func() {
					ui.Icon(IconChevronDown).Style(SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
				}, func() {
					ui.Icon(IconChevronRight).Style(SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
				})
			})
			hdr.OnClick(func() {
				next := !expSig.Peek()
				if props.Expanded != nil {
					*props.Expanded = next
				}
				expSig.Set(next)
				if props.OnToggle != nil {
					props.OnToggle(next)
				}
			})

			if props.OnUndo != nil && props.UndoLabel != "" {
				renderHarnessMiniAction(p, "htool-undo-"+key, IconHistory, props.UndoLabel, props.OnUndo)
			}
		})

		ui.Show(func() bool {
			return expSig.Get() && hasDetails
		}, func() {
			ui.Column().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.Gap(7),
				style.Padding(6, 0, 1, 0),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(p.Divider),
			).Children(func() {
				if hasDiff {
					RenderHarnessInlineDiff(p, key+"-diff", props.DiffText, props.CopyLabel, props.OnCopy)
				}
				if hasInput {
					renderHarnessMonoBlock(p, key+"-in", props.InputLabel, props.InputText, props.CopyLabel, p.TextSecondary, props.OnCopy)
				}
				if hasOutput {
					outColor := p.Text
					if props.Status == HarnessToolError {
						outColor = p.Danger
					}
					renderHarnessMonoBlock(p, key+"-out", props.OutputLabel, props.OutputText, props.CopyLabel, outColor, props.OnCopy)
				}
			})
		})
	})
}

// HarnessApprovalProps configures a crisp inline permission approval card inside the conversation stream.
type HarnessApprovalProps struct {
	Key               string
	Title             string
	ActionSummary     string
	Detail            string
	DiffText          string
	Danger            bool
	AllowOnceLabel    string
	AllowSessionLabel string
	DenyLabel         string
	OnAllowOnce       func()
	OnAllowSession    func()
	OnDeny            func()
}

// RenderHarnessApprovalCard renders a 1-click inline approval card with amber or danger visual cue.
func RenderHarnessApprovalCard(p Palette, props HarnessApprovalProps) {
	key := props.Key
	if key == "" {
		key = "approval"
	}

	accent := p.Warning
	softBg := p.WarningSoft.Alpha(0.58)
	borderCol := p.Warning.Alpha(0.42)
	titleIcon := IconShield
	if props.Danger {
		accent = p.Danger
		softBg = p.DangerSoft.Alpha(0.58)
		borderCol = p.Danger.Alpha(0.45)
		titleIcon = IconAlert
	}

	ui.Column().Key("happr-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(10, 12),
		style.Gap(8),
		style.Radius(12),
		style.Background(softBg),
		style.BorderWidth(1),
		style.BorderColor(borderCol),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(7)).Children(func() {
			ui.Box().Style(SizeAttr(3, 14), style.Radius(99), style.Background(accent), style.NoShrink(true))
			ui.Icon(titleIcon).Style(SizeAttr(14, 14), style.TextColor(accent), style.NoShrink(true))
			ui.Text(props.Title).Style(
				style.FontSize(p.FS(12)),
				style.FontWeight(style.Weight(p.FW(700))),
				style.TextColor(accent),
				style.Grow(1),
				style.MinWidth(0),
				style.SingleLine(true),
			)
		})
		if props.ActionSummary != "" {
			ui.Text(props.ActionSummary).Selectable().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.FontSize(p.FS(13)),
				style.FontWeight(style.Weight(p.FW(600))),
				style.TextColor(p.Text),
			)
		}
		if strings.TrimSpace(props.Detail) != "" {
			ui.Box().Selectable().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.Padding(6, 9),
				style.Radius(7),
				style.Background(p.CodeBg),
				style.BorderWidth(1),
				style.BorderColor(p.Border),
			).Children(func() {
				ui.Text(props.Detail).Selectable().Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.Font(p.Mono()),
					style.FontWeight(style.Weight(p.MonoWeight())),
					style.FontSize(p.FS(11.5)),
					style.TextColor(p.Text),
				).Direction(ui.LeftToRight)
			})
		}
		if strings.TrimSpace(props.DiffText) != "" {
			RenderHarnessInlineDiff(p, key+"-diff", props.DiffText, "", nil)
		}
		if props.AllowOnceLabel != "" || props.AllowSessionLabel != "" || props.DenyLabel != "" {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true), style.Padding(2, 0, 0, 0)).Children(func() {
				if props.AllowOnceLabel != "" {
					if props.Danger {
						RenderDangerAction(p, "happr-once-"+key, IconCheck, props.AllowOnceLabel, props.OnAllowOnce)
					} else {
						RenderPrimaryAction(p, "happr-once-"+key, IconCheck, props.AllowOnceLabel, props.OnAllowOnce)
					}
				}
				if props.AllowSessionLabel != "" {
					RenderPillButton(p, "happr-sess-"+key, IconShield, props.AllowSessionLabel, false, props.OnAllowSession)
				}
				if props.DenyLabel != "" {
					RenderPillButton(p, "happr-deny-"+key, IconClose, props.DenyLabel, false, props.OnDeny)
				}
			})
		}
	})
}

// HarnessScheduleProposalProps configures an inline scheduled-task proposal card inside chat.
type HarnessScheduleProposalProps struct {
	Key          string
	Title        string
	Summary      string
	ScheduleText string
	ChannelText  string
	ConfirmLabel string
	EditLabel    string
	DismissLabel string
	Confirmed    bool
	ConfirmedTag string
	OnConfirm    func()
	OnEdit       func()
	OnDismiss    func()
}

// RenderHarnessScheduleProposalCard renders an accent-tinted schedule proposal card with 1-click confirmation.
func RenderHarnessScheduleProposalCard(p Palette, props HarnessScheduleProposalProps) {
	key := props.Key
	if key == "" {
		key = "schedule"
	}

	accent := activeAccentFG(p)
	cardBg := p.AccentSoft.Alpha(0.60)
	cardBorder := p.AccentBorder.Alpha(0.55)
	if props.Confirmed {
		accent = p.Success
		cardBg = p.SuccessSoft.Alpha(0.55)
		cardBorder = p.Success.Alpha(0.38)
	}

	ui.Column().Key("hsched-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(10, 12),
		style.Gap(7),
		style.Radius(12),
		style.Background(cardBg),
		style.BorderWidth(1),
		style.BorderColor(cardBorder),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
			ui.Box().Style(SizeAttr(3, 14), style.Radius(99), style.Background(accent), style.NoShrink(true))
			ui.Icon(IconClock).Style(SizeAttr(14, 14), style.TextColor(accent), style.NoShrink(true))
			ui.Text(props.Title).Style(
				style.FontSize(p.FS(12.5)),
				style.FontWeight(style.Weight(p.FW(700))),
				style.TextColor(p.Text),
				style.Grow(1),
				style.MinWidth(0),
				style.SingleLine(true),
			)
			if props.ScheduleText != "" {
				RenderBadge(p, p.Card.Alpha(0.90), accent, props.ScheduleText)
			}
			if props.Confirmed && props.ConfirmedTag != "" {
				RenderBadge(p, p.SuccessSoft, p.Success, props.ConfirmedTag)
			}
		})
		if props.Summary != "" {
			ui.Text(props.Summary).Selectable().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.FontSize(p.FS(12.5)),
				style.FontWeight(style.Weight(p.FW(400))),
				style.TextColor(p.TextSecondary),
			)
		}
		if props.ChannelText != "" {
			ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Icon(IconBroadcast).Style(SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text(props.ChannelText).Selectable().Style(
					style.FontSize(p.FS(11.5)),
					style.TextColor(p.TextMuted),
					style.Grow(1),
					style.MinWidth(0),
					style.SingleLine(true),
				)
			})
		}
		if !props.Confirmed && (props.ConfirmLabel != "" || props.EditLabel != "" || props.DismissLabel != "") {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true), style.Padding(2, 0, 0, 0)).Children(func() {
				if props.ConfirmLabel != "" {
					RenderPrimaryAction(p, "hsched-ok-"+key, IconCheck, props.ConfirmLabel, props.OnConfirm)
				}
				if props.EditLabel != "" {
					RenderPillButton(p, "hsched-ed-"+key, IconEdit, props.EditLabel, false, props.OnEdit)
				}
				if props.DismissLabel != "" {
					RenderPillButton(p, "hsched-no-"+key, IconClose, props.DismissLabel, false, props.OnDismiss)
				}
			})
		}
	})
}

// RenderHarnessInlineDiff renders a compact, LTR-locked, selectable colorized unified diff preview (<=160 lines).
func RenderHarnessInlineDiff(p Palette, key, diffText, copyLabel string, onCopy func(string)) {
	if strings.TrimSpace(diffText) == "" {
		return
	}
	if key == "" {
		key = "diff"
	}

	normalized := strings.ReplaceAll(diffText, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	added, removed := 0, 0
	for _, ln := range lines {
		switch {
		case strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---"):
		case strings.HasPrefix(ln, "+"):
			added++
		case strings.HasPrefix(ln, "-"):
			removed++
		}
	}

	truncated := 0
	if len(lines) > harnessInlineDiffMaxLines {
		truncated = len(lines) - harnessInlineDiffMaxLines
		lines = lines[:harnessInlineDiffMaxLines]
	}

	showCopy := onCopy != nil && copyLabel != ""
	showBar := added > 0 || removed > 0 || showCopy

	ui.Column().Key("hdiff-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Radius(8),
		style.Background(p.CodeBg),
		style.BorderWidth(1),
		style.BorderColor(p.Border),
		style.Overflow(style.Clip),
	).Children(func() {
		if showBar {
			ui.Row().Style(
				style.Width(style.Fill),
				style.Padding(4, 8),
				style.Gap(6),
				style.Align(style.Center),
				style.Background(p.SurfaceSub.Alpha(0.68)),
				style.BorderWidth(0, 0, 1, 0),
				style.BorderColor(p.Divider),
			).Children(func() {
				ui.Icon(IconDiff).Style(SizeAttr(11.5, 11.5), style.TextColor(p.Cyan), style.NoShrink(true))
				if added > 0 {
					ui.Textf("+%d", added).Style(
						style.FontSize(p.FS(10.5)),
						style.FontWeight(style.Weight(p.FW(600))),
						style.FontFeatures("tnum"),
						style.TextColor(p.Success),
						style.NoShrink(true),
					).Direction(ui.LeftToRight)
				}
				if removed > 0 {
					ui.Textf("-%d", removed).Style(
						style.FontSize(p.FS(10.5)),
						style.FontWeight(style.Weight(p.FW(600))),
						style.FontFeatures("tnum"),
						style.TextColor(p.Danger),
						style.NoShrink(true),
					).Direction(ui.LeftToRight)
				}
				ui.Spacer()
				if showCopy {
					renderHarnessCopyPill(p, "hdiff-cp-"+key, copyLabel, diffText, onCopy)
				}
			})
		}

		renderLines := func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(5, 6), style.Gap(1)).Direction(ui.LeftToRight).Children(func() {
				for _, ln := range lines {
					bg := style.Transparent
					fg := p.TextSecondary
					fw := p.MonoWeight()
					switch {
					case strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---") || strings.HasPrefix(ln, "@@") || strings.HasPrefix(ln, "diff --git"):
						bg = p.CyanSoft.Alpha(0.55)
						fg = p.Cyan
						fw = p.MonoFW(600)
					case strings.HasPrefix(ln, "+"):
						bg = p.SuccessSoft.Alpha(0.75)
						fg = p.Success
					case strings.HasPrefix(ln, "-"):
						bg = p.DangerSoft.Alpha(0.75)
						fg = p.Danger
					}
					rowAttrs := []style.Attr{style.Width(style.Fill), style.Padding(1, 5), style.Radius(3)}
					if bg != style.Transparent {
						rowAttrs = append(rowAttrs, style.Background(bg))
					}
					display := ln
					if display == "" {
						display = " "
					}
					ui.Box().Style(rowAttrs...).Children(func() {
						ui.Text(display).Selectable().Style(
							style.Font(p.Mono()),
							style.FontWeight(style.Weight(fw)),
							style.FontSize(p.FS(11)),
							style.TextColor(fg),
						).Direction(ui.LeftToRight)
					})
				}
				if truncated > 0 {
					ui.Text(fmt.Sprintf("... +%d", truncated)).Style(
						style.FontSize(p.FS(10.5)),
						style.Font(p.Mono()),
						style.FontFeatures("tnum"),
						style.TextColor(p.TextMuted),
						style.Padding(4, 5, 1, 5),
					).Direction(ui.LeftToRight)
				}
			})
		}

		if len(lines) > 14 {
			sv := ui.ScrollView().Key("hdiff-sv-"+key).Style(style.Width(style.Fill), style.MinWidth(0), style.MaxHeight(p.FS(260)), style.MinHeight(0))
			AttachResponsiveWheelScroll(sv, nil)
			sv.Children(renderLines)
		} else {
			renderLines()
		}
	})
}

func harnessToolVisuals(p Palette, status HarnessToolStatus) (accent, softBg, border style.Color, icon *ui.SVG) {
	switch status {
	case HarnessToolRunning:
		return p.Accent, p.AccentSoft, p.AccentBorder.Alpha(0.55), nil
	case HarnessToolWaiting:
		return p.Warning, p.WarningSoft, p.Warning.Alpha(0.40), IconAlert
	case HarnessToolDone:
		return p.Success, p.SuccessSoft, p.Border, IconCheck
	case HarnessToolError:
		return p.Danger, p.DangerSoft, p.Danger.Alpha(0.42), IconAlert
	case HarnessToolDenied:
		return p.TextMuted, p.SurfaceSub, p.Border, IconClose
	default:
		return p.TextSecondary, p.SurfaceSub, p.Border, IconTerminal
	}
}

func renderHarnessMonoBlock(p Palette, key, label, text, copyLabel string, fg style.Color, onCopy func(string)) {
	showCopy := onCopy != nil && copyLabel != ""
	display := capHarnessRunes(text, harnessMonoPreviewMaxRune)

	ui.Column().Key("hmono-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Gap(4),
	).Children(func() {
		if label != "" || showCopy {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				if label != "" {
					ui.Text(label).Style(
						style.FontSize(p.FS(10.5)),
						style.FontWeight(style.Weight(p.FW(600))),
						style.TextColor(p.TextMuted),
						style.Grow(1),
						style.MinWidth(0),
						style.SingleLine(true),
					)
				} else {
					ui.Spacer()
				}
				if showCopy {
					renderHarnessCopyPill(p, "hmono-cp-"+key, copyLabel, text, onCopy)
				}
			})
		}

		renderBody := func() {
			ui.Text(display).Selectable().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.Font(p.Mono()),
				style.FontWeight(style.Weight(p.MonoWeight())),
				style.FontSize(p.FS(11.5)),
				style.TextColor(fg),
			).Direction(ui.LeftToRight)
		}

		box := ui.Box().Selectable().Style(
			style.Width(style.Fill),
			style.MinWidth(0),
			style.Padding(6, 8),
			style.Radius(7),
			style.Background(p.CodeBg),
			style.BorderWidth(1),
			style.BorderColor(p.Border),
		)
		box.Children(func() {
			if isLongHarnessText(display, 360, 8) {
				sv := ui.ScrollView().Key("hmono-sv-"+key).Style(style.Width(style.Fill), style.MinWidth(0), style.MaxHeight(p.FS(260)), style.MinHeight(0))
				AttachResponsiveWheelScroll(sv, nil)
				sv.Children(renderBody)
				return
			}
			renderBody()
		})
	})
}

func renderHarnessCopyPill(p Palette, key, label, payload string, onCopy func(string)) {
	btn := ui.ButtonBase().Key(key).Style(
		style.MinHeight(22),
		style.Padding(2, 7),
		style.Radius(6),
		style.Align(style.Center),
		style.Gap(4),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Background(p.SurfaceSub.Alpha(0.76)),
		style.BorderWidth(1),
		style.BorderColor(style.Transparent),
		style.TextColor(p.TextSecondary),
		style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder.Alpha(0.45)), style.TextColor(activeAccentFG(p))),
		ControlMotion,
	).Label(label)
	btn.Children(func() {
		ui.Icon(IconCopy).Style(SizeAttr(11, 11), style.NoShrink(true))
		ui.Text(label).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(500))), style.SingleLine(true))
	})
	if onCopy != nil {
		btn.OnClick(func() { BatchUI(func() { onCopy(payload) }) })
	}
}

func renderHarnessMiniAction(p Palette, key string, icon *ui.SVG, label string, onTap func()) {
	btn := ui.ButtonBase().Key(key).Style(
		style.MinHeight(22),
		style.Padding(2, 8),
		style.Radius(6),
		style.Align(style.Center),
		style.Gap(4),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Background(p.Card.Alpha(0.85)),
		style.BorderWidth(1),
		style.BorderColor(p.Border),
		style.TextColor(p.TextSecondary),
		style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder.Alpha(0.45)), style.TextColor(activeAccentFG(p))),
		ControlMotion,
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(SizeAttr(11, 11), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(500))), style.SingleLine(true))
	})
	if onTap != nil {
		btn.OnClick(Action(onTap))
	}
}

func isLongHarnessText(s string, maxBytes, maxNewlines int) bool {
	if len(s) > maxBytes {
		return true
	}
	return strings.Count(s, "\n") > maxNewlines
}

func capHarnessRunes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
