package uikit

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// MarkdownCodeLabels supplies localized captions for fenced code block toolbar buttons.
// Callers inject translated strings so uikit remains free of hardcoded CJK or unregistered i18n keys.
type MarkdownCodeLabels struct {
	Copy            string
	Copied          string
	PasteToTerminal string
	RunInTerminal   string
}

// MarkdownCodeCallbacks wires code block toolbar actions into the host terminal.
// Leaving a callback nil automatically hides the corresponding button.
type MarkdownCodeCallbacks struct {
	OnPaste func(code string)
	OnRun   func(code string)
}

// MarkdownOptions builds MyGo markdown.Options styled with palette and an enhanced code block header
// featuring language badge, Copy, optional Paste-to-Terminal (without newline), and optional Run buttons.
func MarkdownOptions(palette Palette, labels MarkdownCodeLabels, cb MarkdownCodeCallbacks) *markdown.Options {
	codeBg := palette.CodeBg
	if codeBg.A == 0 {
		codeBg = palette.SurfaceSub
	}
	radius := palette.ControlRadius + 1
	if radius < 6 {
		radius = 6
	}
	copyLbl := strings.TrimSpace(labels.Copy)
	if copyLbl == "" {
		copyLbl = "Copy"
	}
	copiedLbl := strings.TrimSpace(labels.Copied)
	if copiedLbl == "" {
		copiedLbl = "Copied"
	}
	pasteLbl := strings.TrimSpace(labels.PasteToTerminal)
	if pasteLbl == "" {
		pasteLbl = "Paste"
	}
	runLbl := strings.TrimSpace(labels.RunInTerminal)
	if runLbl == "" {
		runLbl = "Run"
	}

	return &markdown.Options{
		Theme: &markdown.Theme{
			Text:                palette.Text,
			Muted:               palette.TextMuted,
			Link:                palette.Accent,
			Strong:              palette.Text,
			Code:                palette.Text,
			CodeFont:            palette.Mono(),
			CodeBackground:      palette.SurfaceSub,
			CodeBlockBackground: codeBg,
			CodeBlockBorder:     palette.Border,
			CodeBlockRadius:     radius,
			QuoteBar:            palette.BorderStrong,
			QuoteText:           palette.TextSecondary,
			Rule:                palette.Divider,
			TableBorder:         palette.Border,
			TableHeader:         palette.SurfaceSub,
			Checkbox:            palette.Accent,
		},
		CodeBlock: func(b *markdown.CodeBlockView) {
			renderEnhancedCodeBlock(b, palette, codeBg, radius, copyLbl, copiedLbl, pasteLbl, runLbl, cb)
		},
	}
}

func renderEnhancedCodeBlock(
	b *markdown.CodeBlockView,
	p Palette,
	codeBg s.Color,
	radius float32,
	copyLbl, copiedLbl, pasteLbl, runLbl string,
	cb MarkdownCodeCallbacks,
) {
	c := ui.Current()
	lang := strings.TrimSpace(b.Language)
	ariaLabel := "Code"
	if lang != "" {
		ariaLabel = "Code, " + lang
	}

	box := ui.Column().Direction(ui.LeftToRight).Style(
		s.Background(codeBg),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Radius(radius),
		s.AlignSelf(s.Stretch),
		s.Overflow(s.Clip),
	)
	box.Role(ui.RoleGroup).Label(ariaLabel)
	box.Children(func() {
		head := ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(5),
			s.Padding(4, 8, 4, 10),
			s.Background(p.SurfaceSub),
			s.BorderColor(p.Divider),
			s.BorderWidth(0, 0, 1, 0),
		)
		head.Children(func() {
			badgeText := strings.ToLower(lang)
			if badgeText == "" {
				badgeText = "code"
			}
			ui.Box().Style(
				s.Padding(1, 6),
				s.Radius(4),
				s.Background(p.Card),
				s.BorderWidth(1),
				s.BorderColor(p.Border),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(badgeText).Style(
					s.Font(p.Mono()),
					s.FontSize(p.FS(10)),
					s.FontWeight(s.Weight(p.MonoWeight())),
					s.TextColor(p.TextMuted),
					s.SingleLine(true),
				).Unselectable()
			})

			ui.Spacer()

			copied := ui.NewSignal(false)
			var cancelCopied func()
			ui.OnCleanup(func() {
				if cancelCopied != nil {
					cancelCopied()
				}
			})

			copyBtn := ui.ButtonBase().
				Disabled(b.Open).
				Label(func() string {
					if copied.Get() {
						return copiedLbl
					}
					return copyLbl
				}).
				Style(
					s.MinHeight(22),
					s.Padding(2, 7),
					s.Radius(5),
					s.Align(s.Center),
					s.Gap(4),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.BorderWidth(1),
					s.Dynamic(func() s.Attr {
						if copied.Get() {
							return s.Of(s.Background(p.SuccessSoft), s.BorderColor(p.Success.Alpha(0.35)))
						}
						return s.Of(
							s.Background(p.Card),
							s.BorderColor(p.Border),
							s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder)),
						)
					}),
				)
			copyBtn.Children(func() {
				fg := func() s.Color {
					if copied.Get() {
						return p.Success
					}
					return p.TextSecondary
				}
				ui.Icon(func() *ui.SVG {
					if copied.Get() {
						return IconCheck
					}
					return IconCopy
				}).Style(s.Width(11), s.Height(11), s.TextColor(fg), s.NoShrink(true))
				ui.Text(func() string {
					if copied.Get() {
						return copiedLbl
					}
					return copyLbl
				}).Style(
					s.FontSize(p.FS(10.5)),
					s.FontWeight(s.Weight(p.FW(500))),
					s.TextColor(fg),
					s.SingleLine(true),
				).Unselectable()
			})
			copyBtn.OnClick(func() {
				c.WriteClipboard(b.Code())
				copied.Set(true)
				if cancelCopied != nil {
					cancelCopied()
				}
				cancelCopied = c.After(2*time.Second, func() {
					copied.Set(false)
				})
			})

			if cb.OnPaste != nil {
				pasteBtn := ui.ButtonBase().
					Label(pasteLbl).
					Disabled(b.Open).
					Style(
						s.MinHeight(22),
						s.Padding(2, 7),
						s.Radius(5),
						s.Align(s.Center),
						s.Gap(4),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Background(p.Card),
						s.BorderWidth(1),
						s.BorderColor(p.Border),
						s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder)),
					)
				pasteBtn.Children(func() {
					ui.Icon(IconTerminal).Style(s.Width(11), s.Height(11), s.TextColor(p.TextSecondary), s.NoShrink(true))
					ui.Text(pasteLbl).Style(
						s.FontSize(p.FS(10.5)),
						s.FontWeight(s.Weight(p.FW(500))),
						s.TextColor(p.TextSecondary),
						s.SingleLine(true),
					).Unselectable()
				})
				pasteBtn.OnClick(func() {
					cb.OnPaste(strings.TrimRight(b.Code(), "\r\n"))
				})
			}

			if cb.OnRun != nil {
				runFG := activeAccentFG(p)
				runBtn := ui.ButtonBase().
					Label(runLbl).
					Disabled(b.Open).
					Style(
						s.MinHeight(22),
						s.Padding(2, 7),
						s.Radius(5),
						s.Align(s.Center),
						s.Gap(4),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Background(p.AccentSoft),
						s.BorderWidth(1),
						s.BorderColor(p.AccentBorder),
						s.Hover(s.Background(p.Accent), s.BorderColor(p.Accent), s.TextColor(p.AccentText)),
					)
				runBtn.Children(func() {
					ui.Icon(IconPlay).Style(s.Width(10.5), s.Height(10.5), s.TextColor(runFG), s.NoShrink(true))
					ui.Text(runLbl).Style(
						s.FontSize(p.FS(10.5)),
						s.FontWeight(s.Weight(p.FW(600))),
						s.TextColor(runFG),
						s.SingleLine(true),
					).Unselectable()
				})
				runBtn.OnClick(func() {
					cb.OnRun(strings.TrimRight(b.Code(), "\r\n"))
				})
			}
		})

		b.Body()
	})
}
