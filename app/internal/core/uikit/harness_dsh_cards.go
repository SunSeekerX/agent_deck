package uikit

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// HarnessContextPillProps configures a compact context meter pill with an inline fill bar.
type HarnessContextPillProps struct {
	Key          string
	Label        string
	Tooltip      string
	Percent      int // 0..100
	Compacted    bool
	CompactedTag string
	OpenSig      *ui.Signal[bool] // optional for PopoverMenuButton binding
	OnClick      func()
}

// RenderHarnessContextPill renders a compact context utilization pill with a slim horizontal meter bar.
func RenderHarnessContextPill(p Palette, props HarnessContextPillProps) ui.Element {
	key := props.Key
	if key == "" {
		key = "context"
	}
	pct := clampHarnessPercent(props.Percent)
	meterColor, tintBg, tintBorder := harnessContextColors(p, pct)

	ariaLabel := props.Label
	if ariaLabel == "" {
		ariaLabel = fmt.Sprintf("%d%%", pct)
	}

	attrs := []style.Attr{
		style.MinHeight(24),
		style.Padding(3, 8),
		style.Radius(p.ChipRadius),
		style.Align(style.Center),
		style.Gap(6),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.BorderWidth(1),
		ControlMotion,
	}
	if props.OpenSig != nil {
		openSig := props.OpenSig
		attrs = append(attrs,
			style.Background(func() style.Color {
				if openSig.Get() {
					return p.AccentSoft
				}
				return tintBg
			}),
			style.BorderColor(func() style.Color {
				if openSig.Get() {
					return p.AccentBorder.Alpha(0.55)
				}
				return tintBorder
			}),
			style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
		)
	} else {
		attrs = append(attrs,
			style.Background(tintBg),
			style.BorderColor(tintBorder),
			style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
		)
	}

	btn := ui.ButtonBase().Key("hctx-" + key).Style(attrs...).Label(ariaLabel)
	if props.Tooltip != "" {
		btn.Tooltip(props.Tooltip)
	}

	labelColor := p.TextSecondary
	if pct >= 85 {
		labelColor = p.Danger
	} else if pct >= 65 {
		labelColor = p.Warning
	}

	btn.Children(func() {
		ui.Icon(IconLayers).Style(SizeAttr(11.5, 11.5), style.TextColor(meterColor), style.NoShrink(true))
		if props.Label != "" {
			ui.Text(props.Label).Style(
				style.FontSize(p.FS(11)),
				style.FontWeight(style.Weight(p.FW(500))),
				style.FontFeatures("tnum"),
				style.TextColor(labelColor),
				style.SingleLine(true),
			)
		}
		renderHarnessSlimBar(34, 4, pct, meterColor, p.Border.Alpha(0.55))
		if props.Compacted && props.CompactedTag != "" {
			RenderTinyTag(p, p.CyanSoft, p.Cyan, props.CompactedTag)
		}
		if props.OpenSig != nil {
			ui.Icon(IconChevronDown).Style(SizeAttr(10, 10), style.TextColor(p.TextMuted), style.NoShrink(true))
		}
	})
	if props.OnClick != nil {
		btn.OnClick(Action(props.OnClick))
	}
	return btn
}

// HarnessPlanProps configures a Plan Mode review card with Markdown preview and approval controls.
type HarnessPlanProps struct {
	Key                 string
	Title               string
	StatusTag           string
	PlanMarkdown        string
	MarkdownOpts        *markdown.Options
	AwaitingApproval    bool
	Approved            bool
	ApproveLabel        string
	ReviseLabel         string
	FeedbackPlaceholder string
	OnApprove           func()
	OnRevise            func(feedback string)
}

// RenderHarnessPlanCard renders a structured plan review card with Markdown preview and approve/revise actions.
func RenderHarnessPlanCard(p Palette, props HarnessPlanProps) {
	key := props.Key
	if key == "" {
		key = "plan"
	}

	accent := p.Purple
	barColor := p.Purple
	cardBg := p.PurpleSoft.Alpha(0.36)
	cardBorder := p.Purple.Alpha(0.32)
	tagBg, tagFg := p.PurpleSoft, p.Purple
	titleIcon := IconRules

	switch {
	case props.Approved:
		accent = p.Success
		barColor = p.Success
		cardBg = p.SuccessSoft.Alpha(0.38)
		cardBorder = p.Success.Alpha(0.38)
		tagBg, tagFg = p.SuccessSoft, p.Success
		titleIcon = IconCheck
	case props.AwaitingApproval:
		accent = activeAccentFG(p)
		barColor = p.Accent
		cardBg = p.AccentSoft.Alpha(0.40)
		cardBorder = p.AccentBorder.Alpha(0.55)
		tagBg, tagFg = p.AccentSoft, accent
		titleIcon = IconRules
	}

	feedbackSig := ui.NewSignal("")

	ui.Column().Key("hplan-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(10, 12),
		style.Gap(8),
		style.Radius(12),
		style.Background(cardBg),
		style.BorderWidth(1),
		style.BorderColor(cardBorder),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
			ui.Box().Style(SizeAttr(3, 14), style.Radius(99), style.Background(barColor), style.NoShrink(true))
			ui.Icon(titleIcon).Style(SizeAttr(14, 14), style.TextColor(accent), style.NoShrink(true))
			if props.Title != "" {
				ui.Text(props.Title).Style(
					style.FontSize(p.FS(12.5)),
					style.FontWeight(style.Weight(p.FW(700))),
					style.TextColor(p.Text),
					style.Grow(1),
					style.MinWidth(0),
					style.SingleLine(true),
				)
			} else {
				ui.Spacer()
			}
			if props.StatusTag != "" {
				RenderBadge(p, tagBg, tagFg, props.StatusTag)
			}
		})

		if strings.TrimSpace(props.PlanMarkdown) != "" {
			mdOpts := props.MarkdownOpts
			if mdOpts == nil {
				mdOpts = MarkdownOptions(p, MarkdownCodeLabels{}, MarkdownCodeCallbacks{})
			}
			renderMD := func() {
				markdown.View(props.PlanMarkdown, mdOpts).Key("hplan-md-" + key)
			}
			ui.Box().Selectable().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.Padding(8, 10),
				style.Radius(9),
				style.Background(p.Card.Alpha(0.94)),
				style.BorderWidth(1),
				style.BorderColor(p.Border),
			).Children(func() {
				if isLongHarnessText(props.PlanMarkdown, 600, 12) {
					sv := ui.ScrollView().Key("hplan-sv-"+key).Style(
						style.Width(style.Fill),
						style.MinWidth(0),
						style.MaxHeight(p.FS(320)),
						style.MinHeight(0),
					)
					AttachResponsiveWheelScroll(sv, nil)
					sv.Children(renderMD)
					return
				}
				renderMD()
			})
		}

		if props.AwaitingApproval && !props.Approved {
			showRevise := props.ReviseLabel != "" || props.OnRevise != nil || props.FeedbackPlaceholder != ""
			submitRevise := func() {
				if props.OnRevise == nil {
					return
				}
				fb := strings.TrimSpace(feedbackSig.Peek())
				props.OnRevise(fb)
			}

			if showRevise && (props.FeedbackPlaceholder != "" || props.OnRevise != nil) {
				inpBox := ui.Row().Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.MinHeight(30),
					style.Padding(3, 9),
					style.Align(style.Center),
				)
				StyleInputBox(inpBox, p, false)
				inpBox.Children(func() {
					aria := props.FeedbackPlaceholder
					if aria == "" {
						aria = props.ReviseLabel
					}
					inp := ui.TextInputBase(feedbackSig).
						Placeholder(props.FeedbackPlaceholder).
						OnSubmit(func() { RunCoalescedUI(submitRevise) })
					inp.Key("hplan-fb-"+key).
						Label(aria).
						Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text))
				})
			}

			if props.ApproveLabel != "" || props.ReviseLabel != "" {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true), style.Padding(1, 0, 0, 0)).Children(func() {
					if props.ApproveLabel != "" {
						RenderPrimaryAction(p, "hplan-ok-"+key, IconCheck, props.ApproveLabel, props.OnApprove)
					}
					if props.ReviseLabel != "" {
						RenderPillButton(p, "hplan-rev-"+key, IconEdit, props.ReviseLabel, false, submitRevise)
					}
				})
			}
		}
	})
}

// HarnessTodoItem represents one live checklist entry inside a DSH todo bar.
type HarnessTodoItem struct {
	ID      string
	Content string
	Status  string // "pending" | "in_progress" | "completed"
}

// HarnessTodoBarProps configures a compact collapsible live todo checklist bar.
type HarnessTodoBarProps struct {
	Key         string
	Title       string
	Items       []HarnessTodoItem
	DefaultOpen bool
	Expanded    *bool
	OnToggle    func(open bool)
}

// RenderHarnessTodoBar renders a scannable collapsible task checklist with live progress feedback.
func RenderHarnessTodoBar(p Palette, props HarnessTodoBarProps) {
	initOpen := props.DefaultOpen
	if props.Expanded != nil {
		initOpen = *props.Expanded
	}
	expSig := ui.NewSignal(initOpen)
	key := props.Key
	if key == "" {
		key = "todo"
	}

	total := len(props.Items)
	doneCount := 0
	inProgressCount := 0
	activeText := ""
	for _, it := range props.Items {
		switch it.Status {
		case "completed":
			doneCount++
		case "in_progress":
			inProgressCount++
			if activeText == "" {
				activeText = strings.TrimSpace(it.Content)
			}
		}
	}

	accent := p.Accent
	cardBorder := p.Border
	switch {
	case total > 0 && doneCount == total:
		accent = p.Success
		cardBorder = p.Success.Alpha(0.34)
	case inProgressCount > 0:
		accent = p.Accent
		cardBorder = p.AccentBorder.Alpha(0.50)
	}

	pct := 0
	if total > 0 {
		pct = (doneCount * 100) / total
	}

	ui.Column().Key("htodo-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(7, 10),
		style.Gap(6),
		style.Radius(10),
		style.Background(p.SurfaceSub.Alpha(0.88)),
		style.BorderWidth(1),
		style.BorderColor(cardBorder),
	).Children(func() {
		hdr := ui.ButtonBase().Key("htodo-hdr-"+key).Style(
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
			ui.Box().Style(SizeAttr(2.5, 13), style.Radius(99), style.Background(accent.Alpha(0.85)), style.NoShrink(true))
			switch {
			case inProgressCount > 0:
				RenderLoadingDots("htodo-"+key, accent, 3)
			case total > 0 && doneCount == total:
				ui.Icon(IconCheck).Style(SizeAttr(12.5, 12.5), style.TextColor(p.Success), style.NoShrink(true))
			default:
				ui.Icon(IconList).Style(SizeAttr(12.5, 12.5), style.TextColor(accent), style.NoShrink(true))
			}

			if activeText != "" {
				ui.Text(props.Title).Style(
					style.FontSize(p.FS(11.5)),
					style.FontWeight(style.Weight(p.FW(600))),
					style.TextColor(p.Text),
					style.SingleLine(true),
					style.NoShrink(true),
				)
				ui.Show(func() bool { return !expSig.Get() }, func() {
					ui.Text(activeText).Style(
						style.FontSize(p.FS(11)),
						style.TextColor(p.TextMuted),
						style.Grow(1),
						style.MinWidth(0),
						style.SingleLine(true),
					)
				}, func() {
					ui.Spacer()
				})
			} else {
				ui.Text(props.Title).Style(
					style.FontSize(p.FS(11.5)),
					style.FontWeight(style.Weight(p.FW(600))),
					style.TextColor(p.Text),
					style.Grow(1),
					style.MinWidth(0),
					style.SingleLine(true),
				)
			}

			if total > 0 {
				renderHarnessSlimBar(44, 4, pct, accent, p.Card)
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

		ui.Show(func() bool {
			return expSig.Get() && len(props.Items) > 0
		}, func() {
			renderItems := func() {
				ui.Column().Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.Gap(4),
					style.Padding(6, 0, 1, 0),
					style.BorderWidth(1, 0, 0, 0),
					style.BorderColor(p.Divider),
				).Children(func() {
					for idx, it := range props.Items {
						itemKey := it.ID
						if itemKey == "" {
							itemKey = fmt.Sprintf("%d", idx)
						}
						rowAttrs := []style.Attr{
							style.Width(style.Fill),
							style.MinWidth(0),
							style.Align(style.Center),
							style.Gap(7),
							style.Radius(6),
						}
						if it.Status == "in_progress" {
							rowAttrs = append(rowAttrs, style.Padding(4, 7), style.Background(p.AccentSoft.Alpha(0.42)))
						} else {
							rowAttrs = append(rowAttrs, style.Padding(2, 7))
						}
						ui.Row().Key("htodo-it-"+key+"-"+itemKey).Style(rowAttrs...).Children(func() {
							ui.Box().Style(SizeAttr(16, 16), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
								switch it.Status {
								case "completed":
									ui.Box().Style(
										SizeAttr(14, 14),
										style.Radius(99),
										style.Background(p.SuccessSoft),
										style.Align(style.Center),
										style.Justify(style.Center),
									).Children(func() {
										ui.Icon(IconCheck).Style(SizeAttr(9.5, 9.5), style.TextColor(p.Success))
									})
								case "in_progress":
									RenderLoadingDots("htodo-dot-"+key+"-"+itemKey, p.Accent, 2.5)
								default:
									ui.Box().Style(
										SizeAttr(11, 11),
										style.Radius(99),
										style.BorderWidth(1.25),
										style.BorderColor(p.BorderStrong),
									)
								}
							})

							txtColor := p.TextSecondary
							txtWeight := p.FW(400)
							switch it.Status {
							case "completed":
								txtColor = p.TextMuted
							case "in_progress":
								txtColor = p.Text
								txtWeight = p.FW(600)
							}
							ui.Text(it.Content).Selectable().Style(
								style.FontSize(p.FS(11.5)),
								style.FontWeight(style.Weight(txtWeight)),
								style.TextColor(txtColor),
								style.Grow(1),
								style.MinWidth(0),
							)
						})
					}
				})
			}

			if len(props.Items) > 10 {
				sv := ui.ScrollView().Key("htodo-sv-"+key).Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.MaxHeight(p.FS(220)),
					style.MinHeight(0),
				)
				AttachResponsiveWheelScroll(sv, nil)
				sv.Children(renderItems)
			} else {
				renderItems()
			}
		})
	})
}

// HarnessQuestionProps configures an interactive single- or multi-select question card.
type HarnessQuestionProps struct {
	Key               string
	Header            string
	Question          string
	Options           []string
	MultiSelect       bool
	Answered          bool
	AnsweredText      string
	CustomPlaceholder string
	SubmitLabel       string
	OnSubmit          func(selected []string, custom string)
}

// RenderHarnessQuestionCard renders an interactive user decision card with selectable chips and custom input.
func RenderHarnessQuestionCard(p Palette, props HarnessQuestionProps) {
	key := props.Key
	if key == "" {
		key = "question"
	}

	if props.Answered {
		ui.Column().Key("hq-"+key).Selectable().Style(
			style.Width(style.Fill),
			style.MinWidth(0),
			style.Padding(10, 12),
			style.Gap(6),
			style.Radius(12),
			style.Background(p.SuccessSoft.Alpha(0.45)),
			style.BorderWidth(1),
			style.BorderColor(p.Success.Alpha(0.38)),
		).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(7)).Children(func() {
				ui.Box().Style(SizeAttr(3, 14), style.Radius(99), style.Background(p.Success), style.NoShrink(true))
				ui.Icon(IconCheck).Style(SizeAttr(14, 14), style.TextColor(p.Success), style.NoShrink(true))
				if props.Header != "" {
					ui.Text(props.Header).Style(
						style.FontSize(p.FS(12)),
						style.FontWeight(style.Weight(p.FW(700))),
						style.TextColor(p.Success),
						style.Grow(1),
						style.MinWidth(0),
						style.SingleLine(true),
					)
				}
			})
			if props.Question != "" {
				ui.Text(props.Question).Selectable().Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.FontSize(p.FS(12.5)),
					style.TextColor(p.TextSecondary),
				)
			}
			if props.AnsweredText != "" {
				ui.Row().Selectable().Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.Padding(6, 9),
					style.Radius(8),
					style.Align(style.Center),
					style.Gap(6),
					style.Background(p.Card.Alpha(0.90)),
					style.BorderWidth(1),
					style.BorderColor(p.Success.Alpha(0.30)),
				).Children(func() {
					ui.Icon(IconCheck).Style(SizeAttr(12, 12), style.TextColor(p.Success), style.NoShrink(true))
					ui.Text(props.AnsweredText).Selectable().Style(
						style.FontSize(p.FS(12)),
						style.FontWeight(style.Weight(p.FW(600))),
						style.TextColor(p.Text),
						style.Grow(1),
						style.MinWidth(0),
					)
				})
			}
		})
		return
	}

	accentFG := activeAccentFG(p)
	selRev := ui.NewSignal(0)
	selected := make(map[int]bool, len(props.Options))
	customSig := ui.NewSignal("")

	submit := func() {
		if props.OnSubmit == nil {
			return
		}
		var picked []string
		for i, opt := range props.Options {
			if selected[i] {
				picked = append(picked, opt)
			}
		}
		custom := strings.TrimSpace(customSig.Peek())
		props.OnSubmit(picked, custom)
	}

	ui.Column().Key("hq-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(10, 12),
		style.Gap(8),
		style.Radius(12),
		style.Background(p.AccentSoft.Alpha(0.42)),
		style.BorderWidth(1),
		style.BorderColor(p.AccentBorder.Alpha(0.55)),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(7)).Children(func() {
			ui.Box().Style(SizeAttr(3, 14), style.Radius(99), style.Background(p.Accent), style.NoShrink(true))
			ui.Icon(IconInfo).Style(SizeAttr(14, 14), style.TextColor(accentFG), style.NoShrink(true))
			if props.Header != "" {
				ui.Text(props.Header).Style(
					style.FontSize(p.FS(12)),
					style.FontWeight(style.Weight(p.FW(700))),
					style.TextColor(accentFG),
					style.Grow(1),
					style.MinWidth(0),
					style.SingleLine(true),
				)
			}
		})

		if props.Question != "" {
			ui.Text(props.Question).Selectable().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.FontSize(p.FS(13)),
				style.FontWeight(style.Weight(p.FW(600))),
				style.TextColor(p.Text),
			)
		}

		if len(props.Options) > 0 {
			ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Wrap(true), style.Gap(6)).Children(func() {
				for idx, opt := range props.Options {
					optIdx := idx
					optLabel := opt
					isPicked := func() bool {
						_ = selRev.Get()
						return selected[optIdx]
					}
					chip := ui.ButtonBase().Key(fmt.Sprintf("hq-opt-%s-%d", key, optIdx)).Style(
						style.MinHeight(28),
						style.Padding(4, 10),
						style.Radius(p.ChipRadius),
						style.Align(style.Center),
						style.Gap(6),
						style.Cursor(style.CursorPointer),
						style.BorderWidth(1),
						style.Dynamic(func() style.Attr {
							if isPicked() {
								return style.Of(
									style.Background(p.AccentSoft),
									style.BorderColor(p.AccentBorder.Alpha(0.85)),
								)
							}
							return style.Of(
								style.Background(p.Card.Alpha(0.92)),
								style.BorderColor(p.Border),
								style.Hover(style.Background(p.CardHover), style.BorderColor(p.AccentBorder.Alpha(0.55))),
							)
						}),
						ControlMotion,
					).Label(optLabel)

					chip.Children(func() {
						indRadius := float32(99)
						if props.MultiSelect {
							indRadius = 3.5
						}
						ui.Box().Style(
							SizeAttr(13, 13),
							style.Radius(indRadius),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.BorderWidth(1.25),
							style.NoShrink(true),
							style.Dynamic(func() style.Attr {
								if isPicked() {
									return style.Of(style.Background(p.Accent), style.BorderColor(p.Accent))
								}
								return style.Of(style.Background(style.Transparent), style.BorderColor(p.BorderStrong))
							}),
						).Children(func() {
							ui.Show(isPicked, func() {
								if props.MultiSelect {
									ui.Icon(IconCheck).Style(SizeAttr(9, 9), style.TextColor(p.AccentText))
								} else {
									ui.Box().Style(SizeAttr(5, 5), style.Radius(99), style.Background(p.AccentText))
								}
							})
						})

						ui.Text(optLabel).Style(
							style.FontSize(p.FS(12)),
							style.Dynamic(func() style.Attr {
								if isPicked() {
									return style.Of(
										style.FontWeight(style.Weight(p.FW(600))),
										style.TextColor(accentFG),
									)
								}
								return style.Of(
									style.FontWeight(style.Weight(p.FW(500))),
									style.TextColor(p.Text),
								)
							}),
						)
					})

					chip.OnClick(func() {
						if props.MultiSelect {
							if selected[optIdx] {
								delete(selected, optIdx)
							} else {
								selected[optIdx] = true
							}
						} else {
							was := selected[optIdx]
							clear(selected)
							if !was {
								selected[optIdx] = true
							}
						}
						selRev.Set(selRev.Peek() + 1)
					})
				}
			})
		}

		if props.CustomPlaceholder != "" || props.OnSubmit != nil {
			inpBox := ui.Row().Style(
				style.Width(style.Fill),
				style.MinWidth(0),
				style.MinHeight(30),
				style.Padding(3, 9),
				style.Align(style.Center),
			)
			StyleInputBox(inpBox, p, false)
			inpBox.Children(func() {
				aria := props.CustomPlaceholder
				if aria == "" {
					aria = props.Header
				}
				inp := ui.TextInputBase(customSig).
					Placeholder(props.CustomPlaceholder).
					OnSubmit(func() { RunCoalescedUI(submit) })
				inp.Key("hq-custom-"+key).
					Label(aria).
					Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text))
			})
		}

		if props.SubmitLabel != "" {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(1, 0, 0, 0)).Children(func() {
				RenderPrimaryAction(p, "hq-sub-"+key, IconCheck, props.SubmitLabel, submit)
			})
		}
	})
}

// HarnessTeamTask represents a single task node inside an Agent Team DAG card.
type HarnessTeamTask struct {
	ID        string
	Title     string
	Assignee  string
	Status    string // "pending" | "in_progress" | "done" | "failed"
	DependsOn []string
}

// HarnessTeamCardProps configures a compact collapsible Agent Team DAG card.
type HarnessTeamCardProps struct {
	Key         string
	Title       string
	Tasks       []HarnessTeamTask
	DefaultOpen bool
	Expanded    *bool
	OnToggle    func(open bool)
}

// RenderHarnessTeamCard renders a collapsible multi-agent task DAG card with assignees and dependency badges.
func RenderHarnessTeamCard(p Palette, props HarnessTeamCardProps) {
	initOpen := props.DefaultOpen
	if props.Expanded != nil {
		initOpen = *props.Expanded
	}
	expSig := ui.NewSignal(initOpen)
	key := props.Key
	if key == "" {
		key = "team"
	}

	total := len(props.Tasks)
	doneCount := 0
	runningCount := 0
	failedCount := 0
	for _, task := range props.Tasks {
		switch task.Status {
		case "done":
			doneCount++
		case "in_progress":
			runningCount++
		case "failed":
			failedCount++
		}
	}

	accent := p.Cyan
	cardBorder := p.Border
	switch {
	case failedCount > 0:
		accent = p.Danger
		cardBorder = p.Danger.Alpha(0.42)
	case runningCount > 0:
		accent = p.Cyan
		cardBorder = p.Cyan.Alpha(0.42)
	case total > 0 && doneCount == total:
		accent = p.Success
		cardBorder = p.Success.Alpha(0.36)
	}

	pct := 0
	if total > 0 {
		pct = (doneCount * 100) / total
	}
	levels := computeHarnessTeamLevels(props.Tasks)

	ui.Column().Key("hteam-"+key).Selectable().Style(
		style.Width(style.Fill),
		style.MinWidth(0),
		style.Padding(7, 10),
		style.Gap(6),
		style.Radius(10),
		style.Background(p.SurfaceSub.Alpha(0.88)),
		style.BorderWidth(1),
		style.BorderColor(cardBorder),
	).Children(func() {
		hdr := ui.ButtonBase().Key("hteam-hdr-"+key).Style(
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
			ui.Box().Style(SizeAttr(2.5, 14), style.Radius(99), style.Background(accent), style.NoShrink(true))
			if runningCount > 0 {
				RenderLoadingDots("hteam-"+key, accent, 3)
			} else {
				ui.Icon(IconGateway).Style(SizeAttr(13, 13), style.TextColor(accent), style.NoShrink(true))
			}
			ui.Text(props.Title).Style(
				style.FontSize(p.FS(11.5)),
				style.FontWeight(style.Weight(p.FW(600))),
				style.TextColor(p.Text),
				style.Grow(1),
				style.MinWidth(0),
				style.SingleLine(true),
			)
			if total > 0 {
				barColor := accent
				if doneCount == total && failedCount == 0 {
					barColor = p.Success
				}
				renderHarnessSlimBar(44, 4, pct, barColor, p.Card)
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

		ui.Show(func() bool {
			return expSig.Get() && len(props.Tasks) > 0
		}, func() {
			renderTasks := func() {
				ui.Column().Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.Gap(5),
					style.Padding(6, 0, 1, 0),
					style.BorderWidth(1, 0, 0, 0),
					style.BorderColor(p.Divider),
				).Children(func() {
					for idx, task := range props.Tasks {
						taskKey := task.ID
						if taskKey == "" {
							taskKey = fmt.Sprintf("%d", idx)
						}
						stFg, stBg, rowBorder, stIcon := harnessTeamTaskVisuals(p, task.Status)
						depth := levels[idx]
						if depth > 3 {
							depth = 3
						}

						renderNode := func() {
							ui.Row().Key("hteam-n-"+key+"-"+taskKey).Selectable().Style(
								style.Width(style.Fill),
								style.MinWidth(0),
								style.Padding(5, 8),
								style.Gap(7),
								style.Radius(8),
								style.Align(style.Center),
								style.Background(p.Card.Alpha(0.92)),
								style.BorderWidth(1),
								style.BorderColor(rowBorder),
							).Children(func() {
								if task.Status == "in_progress" {
									RenderLoadingDots("hteam-t-"+key+"-"+taskKey, stFg, 2.5)
								} else {
									ui.Box().Style(
										SizeAttr(16, 16),
										style.Radius(99),
										style.Background(stBg),
										style.Align(style.Center),
										style.Justify(style.Center),
										style.NoShrink(true),
									).Children(func() {
										if stIcon != nil {
											ui.Icon(stIcon).Style(SizeAttr(10, 10), style.TextColor(stFg))
										}
									})
								}

								if task.ID != "" {
									ui.Box().Style(
										style.Padding(1, 5),
										style.Radius(5),
										style.Background(p.SurfaceSub),
										style.NoShrink(true),
									).Children(func() {
										ui.Text(task.ID).Style(
											style.Font(p.Mono()),
											style.FontSize(p.FS(9.5)),
											style.FontWeight(style.Weight(p.MonoFW(600))),
											style.TextColor(p.TextMuted),
											style.SingleLine(true),
										).Direction(ui.LeftToRight)
									})
								}

								titleColor := p.Text
								titleWeight := p.FW(500)
								switch task.Status {
								case "done":
									titleColor = p.TextMuted
								case "in_progress":
									titleWeight = p.FW(600)
								case "failed":
									titleColor = p.Danger
									titleWeight = p.FW(600)
								}
								ui.Text(task.Title).Selectable().Style(
									style.FontSize(p.FS(11.5)),
									style.FontWeight(style.Weight(titleWeight)),
									style.TextColor(titleColor),
									style.Grow(1),
									style.MinWidth(0),
								)

								if len(task.DependsOn) > 0 {
									ui.Row().Style(style.Align(style.Center), style.Gap(4), style.Wrap(true), style.NoShrink(true)).Children(func() {
										for _, dep := range task.DependsOn {
											if strings.TrimSpace(dep) == "" {
												continue
											}
											ui.Box().Style(
												style.Padding(1, 5),
												style.Radius(5),
												style.Background(p.SurfaceSub),
												style.BorderWidth(1),
												style.BorderColor(p.Border),
												style.NoShrink(true),
											).Children(func() {
												ui.Text("← "+dep).Style(
													style.Font(p.Mono()),
													style.FontSize(p.FS(9.5)),
													style.FontWeight(style.Weight(p.MonoWeight())),
													style.TextColor(p.TextMuted),
													style.SingleLine(true),
												).Direction(ui.LeftToRight)
											})
										}
									})
								}

								if task.Assignee != "" {
									ui.Row().Style(
										style.Padding(1, 6),
										style.Radius(99),
										style.Align(style.Center),
										style.Gap(4),
										style.Background(p.CyanSoft),
										style.NoShrink(true),
									).Children(func() {
										ui.Icon(IconUser).Style(SizeAttr(9.5, 9.5), style.TextColor(p.Cyan), style.NoShrink(true))
										ui.Text(task.Assignee).Style(
											style.FontSize(p.FS(10)),
											style.FontWeight(style.Weight(p.FW(600))),
											style.TextColor(p.Cyan),
											style.SingleLine(true),
										)
									})
								}
							})
						}

						if depth > 0 {
							ui.Row().Style(
								style.Width(style.Fill),
								style.MinWidth(0),
								style.Padding(0, 0, 0, float32(depth)*12),
								style.Align(style.Center),
								style.Gap(6),
							).Children(func() {
								ui.Box().Style(SizeAttr(2, 18), style.Radius(99), style.Background(p.BorderStrong.Alpha(0.70)), style.NoShrink(true))
								ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(renderNode)
							})
						} else {
							renderNode()
						}
					}
				})
			}

			if len(props.Tasks) > 8 {
				sv := ui.ScrollView().Key("hteam-sv-"+key).Style(
					style.Width(style.Fill),
					style.MinWidth(0),
					style.MaxHeight(p.FS(260)),
					style.MinHeight(0),
				)
				AttachResponsiveWheelScroll(sv, nil)
				sv.Children(renderTasks)
			} else {
				renderTasks()
			}
		})
	})
}

func clampHarnessPercent(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func harnessContextColors(p Palette, pct int) (meter, bg, border style.Color) {
	switch {
	case pct >= 85:
		return p.Danger, p.DangerSoft.Alpha(0.50), p.Danger.Alpha(0.36)
	case pct >= 65:
		return p.Warning, p.WarningSoft.Alpha(0.50), p.Warning.Alpha(0.34)
	default:
		return p.Accent, p.SurfaceSub.Alpha(0.76), style.Transparent
	}
}

func renderHarnessSlimBar(w, h float32, pct int, fg, track style.Color) {
	pct = clampHarnessPercent(pct)
	fillPct := float32(pct)
	if pct > 0 && fillPct < 6 {
		fillPct = 6
	}
	ui.Box().Style(
		style.Width(w),
		style.Height(h),
		style.Radius(99),
		style.Background(track),
		style.Overflow(style.Clip),
		style.NoShrink(true),
	).Direction(ui.LeftToRight).Children(func() {
		if fillPct > 0 {
			ui.Box().Style(
				style.Width(style.Percent(fillPct)),
				style.Height(style.Fill),
				style.Radius(99),
				style.Background(fg),
			)
		}
	})
}

func harnessTeamTaskVisuals(p Palette, status string) (fg, bg, border style.Color, icon *ui.SVG) {
	switch status {
	case "done":
		return p.Success, p.SuccessSoft, p.Border, IconCheck
	case "in_progress":
		return p.Accent, p.AccentSoft, p.AccentBorder.Alpha(0.55), nil
	case "failed":
		return p.Danger, p.DangerSoft, p.Danger.Alpha(0.42), IconAlert
	default:
		return p.TextMuted, p.SurfaceSub, p.Border, IconClock
	}
}

// computeHarnessTeamLevels computes a cycle-safe DAG depth for each task node.
func computeHarnessTeamLevels(tasks []HarnessTeamTask) []int {
	levels := make([]int, len(tasks))
	if len(tasks) == 0 {
		return levels
	}
	indexByID := make(map[string]int, len(tasks))
	for i, t := range tasks {
		if t.ID != "" {
			if _, exists := indexByID[t.ID]; !exists {
				indexByID[t.ID] = i
			}
		}
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make([]uint8, len(tasks))
	var depthOf func(i int) int
	depthOf = func(i int) int {
		if state[i] == visited {
			return levels[i]
		}
		if state[i] == visiting {
			return 0
		}
		state[i] = visiting
		best := 0
		for _, depID := range tasks[i].DependsOn {
			if depIdx, ok := indexByID[depID]; ok && depIdx != i {
				d := depthOf(depIdx) + 1
				if d > best {
					best = d
				}
			}
		}
		levels[i] = best
		state[i] = visited
		return best
	}

	for i := range tasks {
		depthOf(i)
	}
	return levels
}
