package uikit

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FocusAndSelectAllInput focuses inp (when mounted) and selects its entire text so
// immediate typing or Ctrl+V replaces the previous query in one keystroke.
func FocusAndSelectAllInput(inp *ui.TextInputElement) {
	if inp == nil || !inp.Valid() {
		return
	}
	inp.Focus()
	inp.SetTextSelection(0, math.MaxInt)
}

// ReplaceAndSelectAllInput replaces inp's text synchronously (keeping the underlying
// signal in sync without letting BindString's Effect collapse the selection), focuses
// it, and selects all text.
func ReplaceAndSelectAllInput(inp *ui.TextInputElement, text string) {
	if inp == nil || !inp.Valid() {
		return
	}
	inp.ReplaceText(0, math.MaxInt, text)
	inp.Focus()
	inp.SetTextSelection(0, math.MaxInt)
}

// AutoFocusAndSelectAll configures a freshly mounted TextInputElement to auto-focus
// and select all existing text so reopening a search bar lets Ctrl+V overwrite immediately.
func AutoFocusAndSelectAll(inp *ui.TextInputElement) *ui.TextInputElement {
	if inp == nil {
		return nil
	}
	inp.AutoFocus()
	inp.SetTextSelection(0, math.MaxInt)
	return inp
}

// FloatingFindBarProps configures a Windows Terminal-style compact floating search overlay
// anchored at the top-right corner of a terminal or viewport container without causing layout shifts.
type FloatingFindBarProps struct {
	Key           string
	Query         *ui.Signal[string]
	InputRef      **ui.TextInputElement
	Placeholder   string
	AriaLabel     string
	StatusText    func() string
	StatusIsEmpty func() bool
	PrevLabel     string
	NextLabel     string
	CloseTip      string
	TopOffset     float32
	RightOffset   float32
	ZIndex        int
	OnNext        func()
	OnPrev        func()
	OnClose       func()
}

// RenderFloatingFindOverlay renders a compact top-right floating search card inside the parent Box.
// Because it uses Absolute positioning, opening or closing it never changes the underlying viewport height
// and therefore prevents terminal PTY resize/reflow jumps.
func RenderFloatingFindOverlay(p Palette, props FloatingFindBarProps) ui.Element {
	topOff := props.TopOffset
	if topOff <= 0 {
		topOff = 8
	}
	rightOff := props.RightOffset
	if rightOff <= 0 {
		rightOff = 18
	}
	zIdx := props.ZIndex
	if zIdx <= 0 {
		zIdx = 18
	}
	qSig := props.Query
	if qSig == nil {
		qSig = ui.NewSignal("")
	}

	surfaceBg := p.Drawer
	if surfaceBg.A == 0 {
		surfaceBg = p.Card
	}
	borderCol := p.BorderStrong
	if borderCol.A == 0 {
		borderCol = p.Border
	}

	card := ui.Row().Key("float-find-"+props.Key).Style(
		s.Position(s.Absolute),
		s.Top(topOff),
		s.Right(rightOff),
		s.ZIndex(zIdx),
		s.MaxWidth(440),
		s.Padding(5, 8),
		s.Gap(6),
		s.Radius(10),
		s.Background(surfaceBg),
		s.BorderWidth(1),
		s.BorderColor(borderCol),
		s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 22, Spread: 0, Color: p.ShadowDrawer}),
		s.Align(s.Center),
		s.NoShrink(true),
		FloatingFindMotion,
	)
	// Isolate pointer interactions so clicking inside the floating search box never falls through to the terminal.
	card.OnPointer(func(ui.PointerEvent) {})

	card.Children(func() {
		inpWrap := ui.Row().Style(
			s.Width(200),
			s.MinWidth(120),
			s.Height(26),
			s.Padding(0, 8),
			s.Gap(6),
			s.Radius(7),
			s.Background(p.Input),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
			s.Align(s.Center),
		)
		inpWrap.Children(func() {
			ui.Icon(IconSearch).Style(s.Width(12.5), s.Height(12.5), s.TextColor(p.Accent), s.NoShrink(true))
			var inp *ui.TextInputElement
			inp = ui.TextInputBase(qSig).
				Placeholder(props.Placeholder).
				OnSubmit(func() {
					if props.OnNext != nil {
						props.OnNext()
					}
				}).
				OnTextKey(func(k ui.TextKey) bool {
					if (k.Mods == ui.Ctrl || k.Mods == ui.Cmd) && k.Key == ui.KeyF {
						FocusAndSelectAllInput(inp)
						return true
					}
					switch k.Key {
					case ui.KeyEscape:
						if props.OnClose != nil {
							props.OnClose()
						}
						return true
					case ui.KeyEnter:
						if k.Mods&ui.Shift != 0 {
							if props.OnPrev != nil {
								props.OnPrev()
							}
						} else if props.OnNext != nil {
							props.OnNext()
						}
						return true
					case ui.KeyF3:
						if k.Mods&ui.Shift != 0 {
							if props.OnPrev != nil {
								props.OnPrev()
							}
						} else if props.OnNext != nil {
							props.OnNext()
						}
						return true
					}
					return false
				})
			inp.Key("float-find-inp-"+props.Key).
				Label(props.AriaLabel).
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
			AutoFocusAndSelectAll(inp)
			if props.InputRef != nil {
				*props.InputRef = inp
			}
		})

		if props.StatusText != nil {
			ui.Show(func() bool { return props.StatusText() != "" }, func() {
				ui.Text(props.StatusText).Style(
					s.FontSize(p.FS(10.5)),
					s.FontFeatures("tnum"),
					s.SingleLine(true),
					s.NoShrink(true),
					s.Padding(0, 2),
					s.TextColor(func() s.Color {
						if props.StatusIsEmpty != nil && props.StatusIsEmpty() {
							return p.Warning
						}
						return p.TextMuted
					}),
				)
			})
		}

		renderCompactFindBtn(p, "prev-"+props.Key, IconChevronLeft, props.PrevLabel, props.OnPrev)
		renderCompactFindBtn(p, "next-"+props.Key, IconChevronRight, props.NextLabel, props.OnNext)

		closeBtn := ui.ButtonBase().Key("float-find-close-"+props.Key).
			Label(props.CloseTip).
			Style(
				s.Width(24),
				s.Height(24),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Hover(s.Background(p.SurfaceSub)),
			)
		closeBtn.Children(func() {
			ui.Icon(IconClose).Style(s.Width(12), s.Height(12), s.TextColor(p.TextSecondary))
		})
		if props.OnClose != nil {
			closeBtn.OnClick(props.OnClose)
		}
	})

	return card
}

func renderCompactFindBtn(p Palette, key string, icon *ui.SVG, label string, onClick func()) {
	btn := ui.ButtonBase().Key("float-find-"+key).
		Label(label).
		Style(
			s.Height(24),
			s.Padding(0, 7),
			s.Gap(3),
			s.Radius(6),
			s.Background(p.Card),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
		)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(11), s.Height(11), s.TextColor(p.TextSecondary), s.NoShrink(true))
		}
		ui.Text(label).Style(
			s.FontSize(p.FS(10.5)),
			s.FontWeight(s.Weight(p.FW(500))),
			s.TextColor(p.TextSecondary),
			s.SingleLine(true),
		)
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}
