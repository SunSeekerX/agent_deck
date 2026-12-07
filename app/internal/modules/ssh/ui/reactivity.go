package ui

import (
	"math"

	"agent_deck/internal/core/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) bumpTree() {
	if m == nil {
		return
	}
	m.treeRev.Bump()
}

func (m *Module) bumpTreeAndChrome() {
	if m == nil {
		return
	}
	uikit.BatchUI(func() {
		m.treeRev.Bump()
		uikit.BumpChrome()
	})
}

func (m *Module) bumpTerm() {
	if m == nil {
		return
	}
	m.termRev.Bump()
}

func (m *Module) bumpTermAndChrome() {
	if m == nil {
		return
	}
	uikit.BatchUI(func() {
		m.termRev.Bump()
		uikit.BumpChrome()
	})
}

func (m *Module) bumpSFTP() {
	if m == nil {
		return
	}
	m.sftpRev.Bump()
}

func (m *Module) bumpModal() {
	if m == nil {
		return
	}
	m.modalRev.Bump()
}

func (m *Module) bumpPort() {
	if m == nil {
		return
	}
	m.portRev.Bump()
}

func (m *Module) bumpAllSSH() {
	if m == nil {
		return
	}
	uikit.BatchUI(func() {
		m.treeRev.Bump()
		m.termRev.Bump()
		m.sftpRev.Bump()
		m.modalRev.Bump()
		m.portRev.Bump()
		uikit.BumpChrome()
	})
}

// sshHash64 builds compact comparable semantic keys for variable-length UI lists.
type sshHash64 struct {
	h uint64
}

func newSSHHash64() sshHash64 {
	return sshHash64{h: 14695981039346656037}
}

func (x *sshHash64) writeUint64(v uint64) {
	for i := 0; i < 8; i++ {
		x.h ^= uint64(byte(v >> (i * 8)))
		x.h *= 1099511628211
	}
}

func (x *sshHash64) writeInt(v int) {
	x.writeUint64(uint64(v))
}

func (x *sshHash64) writeInt64(v int64) {
	x.writeUint64(uint64(v))
}

func (x *sshHash64) writeFloat64(v float64) {
	x.writeUint64(math.Float64bits(v))
}

func (x *sshHash64) writeBool(b bool) {
	if b {
		x.writeUint64(1)
	} else {
		x.writeUint64(0)
	}
}

func (x *sshHash64) writeString(str string) {
	x.writeUint64(uint64(len(str)))
	for i := 0; i < len(str); i++ {
		x.h ^= uint64(str[i])
		x.h *= 1099511628211
	}
}

func (x sshHash64) sum() uint64 {
	return x.h
}

// renderSSHCompactIconBtnReactive mounts a 26x26 icon button once with reactive active/hover styling.
func (a *Module) renderSSHCompactIconBtnReactive(p uikit.Palette, key string, icon *ui.SVG, tipFn func() string, activeFn func() bool, onClick func()) ui.Element {
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key("cib-"+key).Style(
		uikit.SizeAttr(26, 26), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), s.BorderWidth(1),
		s.Background(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.SurfaceSub
			}
			return s.Transparent
		}),
		s.BorderColor(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentBorder
			}
			return s.Transparent
		}),
	).Label(tipFn)
	btn.OnHover(func(in bool) { hovered.Set(in) })
	btn.Children(func() {
		ui.Icon(icon).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.Accent
			}
			return p.TextSecondary
		}))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderSSHTinyBtnReactive mounts a 24px SSH toolbar button once with reactive icon, label, and accent state.
func (a *Module) renderSSHTinyBtnReactive(p uikit.Palette, key string, iconFn func() *ui.SVG, labelFn func() string, accentFn func() bool, onClick func()) ui.Element {
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key("st-"+key).Style(
		s.Height(24), s.Padding(0, 7), s.Radius(6),
		s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			if accentFn != nil && accentFn() {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.CardHover
			}
			return p.Card
		}),
		s.BorderColor(func() s.Color {
			if accentFn != nil && accentFn() {
				return p.AccentBorder
			}
			if hovered.Get() {
				return p.BorderStrong
			}
			return p.Border
		}),
	).Label(labelFn)
	btn.OnHover(func(in bool) { hovered.Set(in) })
	fgFn := func() s.Color {
		if accentFn != nil && accentFn() {
			return p.Accent
		}
		return p.TextSecondary
	}
	btn.Children(func() {
		if iconFn != nil {
			ui.Icon(iconFn).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(fgFn), s.NoShrink(true))
		}
		ui.Text(labelFn).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fgFn), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderSSHToggleChipReactive mounts a toggle chip once with reactive label and active state.
func renderSSHToggleChipReactive(p uikit.Palette, key string, labelFn func() string, activeFn func() bool, onClick func()) ui.Element {
	accentFG := p.AccentActiveFG
	if accentFG.A == 0 {
		accentFG = p.Accent
	}
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key("chip-"+key).Style(
		s.MinHeight(25), s.Padding(3, 9), s.Radius(p.ChipRadius),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.NoShrink(true), s.BorderWidth(1), uikit.ControlMotion,
		s.Background(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.SurfaceSub
			}
			return p.Card
		}),
		s.BorderColor(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentBorder
			}
			if hovered.Get() {
				return p.BorderStrong
			}
			return p.Border
		}),
	).Label(labelFn)
	btn.OnHover(func(in bool) { hovered.Set(in) })
	btn.Children(func() {
		ui.Text(labelFn).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(func() s.Weight {
				if activeFn != nil && activeFn() {
					return s.Weight(p.FW(600))
				}
				return s.Weight(p.FW(500))
			}),
			s.TextColor(func() s.Color {
				if activeFn != nil && activeFn() {
					return accentFG
				}
				return p.TextSecondary
			}),
			s.SingleLine(true),
		)
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderSSHTreeMiniChipReactive mounts a 21px tree filter mini-chip once with reactive active state.
func (a *Module) renderSSHTreeMiniChipReactive(p uikit.Palette, key, label string, activeFn func() bool, onClick func()) ui.Element {
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key("tc-"+key).Style(
		s.Height(21), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), s.NoShrink(true), s.BorderWidth(1),
		s.Background(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.SurfaceSub
			}
			return p.Card
		}),
		s.BorderColor(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentBorder
			}
			if hovered.Get() {
				return p.BorderStrong
			}
			return p.Border
		}),
	).Label(label)
	btn.OnHover(func(in bool) { hovered.Set(in) })
	btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FS(10)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(func() s.Color {
				if activeFn != nil && activeFn() {
					return p.Accent
				}
				return p.TextSecondary
			}),
			s.SingleLine(true),
		)
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderSSHPillButtonReactive mounts a secondary pill button once with reactive label.
func renderSSHPillButtonReactive(p uikit.Palette, key string, icon *ui.SVG, labelFn func() string, onClick func()) ui.Element {
	btn := ui.ButtonBase().Key("pb-"+key).Style(
		s.MinHeight(28), s.Padding(4, 10), s.Radius(p.ControlRadius),
		s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), uikit.ControlMotion,
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	).Label(labelFn)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(p.TextSecondary), s.NoShrink(true))
		}
		ui.Text(labelFn).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextSecondary), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderSSHBadgeReactive mounts a rounded pill badge once with reactive text.
func renderSSHBadgeReactive(p uikit.Palette, bg, fg s.Color, textFn func() string) {
	ui.Box().Style(s.Padding(2, 7), s.Radius(99), s.Background(bg), s.NoShrink(true)).Children(func() {
		ui.Text(textFn).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
	})
}
