package ui

import (
	"agent_deck/internal/core/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) bumpSidebar() { m.sidebarRev.Bump() }
func (m *Module) bumpMain()    { m.mainRev.Bump() }
func (m *Module) bumpAppear()  { m.appearRev.Bump() }
func (m *Module) bumpCmd()     { m.cmdRev.Bump() }
func (m *Module) bumpModal()   { m.modalRev.Bump() }
func (m *Module) bumpQuake()   { m.quakeRev.Bump() }
func (m *Module) bumpTearout() { m.tearoutRev.Bump() }

// bumpSessionsAndChrome notifies sidebar, main workspace, and Shell chrome badges/dots
// without waking unrelated modules via global UIRev.
func (m *Module) bumpSessionsAndChrome() {
	uikit.BatchUI(func() {
		m.sidebarRev.Bump()
		m.mainRev.Bump()
		m.quakeRev.Bump()
		m.tearoutRev.Bump()
		uikit.BumpChrome()
	})
}

// bumpServicesAndChrome notifies sidebar service lamps, main toolbar counters, service drawer, and Shell chrome.
func (m *Module) bumpServicesAndChrome() {
	uikit.BatchUI(func() {
		m.sidebarRev.Bump()
		m.mainRev.Bump()
		m.cmdRev.Bump()
		uikit.BumpChrome()
	})
}

// bumpAppearanceAndViews notifies appearance controls and all terminal views (main, quake, tear-out).
// Service drawer background and VT mount already track appearRev directly, so cmdRev is not bumped unnecessarily.
func (m *Module) bumpAppearanceAndViews() {
	uikit.BatchUI(func() {
		m.appearRev.Bump()
		m.mainRev.Bump()
		m.quakeRev.Bump()
		m.tearoutRev.Bump()
	})
}

// serviceSessionsStateHash computes a lightweight FNV-1a fingerprint of service sessions
// so sidebar/service-tab DynamicOn keys only rebuild on actual service state changes.
func (m *Module) serviceSessionsStateHash() uint64 {
	var h uint64 = 14695981039346656037
	mixByte := func(b byte) {
		h ^= uint64(b)
		h *= 1099511628211
	}
	mixStr := func(v string) {
		for i := 0; i < len(v); i++ {
			mixByte(v[i])
		}
		mixByte(0xff)
	}
	mixInt := func(v int) {
		u := uint64(v)
		for i := 0; i < 8; i++ {
			mixByte(byte(u >> (i * 8)))
		}
	}
	mixInt(len(m.ws.ServiceSessions))
	for _, svc := range m.ws.ServiceSessions {
		if svc == nil {
			continue
		}
		mixStr(svc.ID)
		mixStr(svc.ProjectID)
		mixStr(svc.ServiceID)
		mixStr(svc.AutoTitle)
		if svc.hasRunningPane() {
			mixByte(1)
		} else {
			mixByte(0)
		}
		if ap := svc.activePane(); ap != nil {
			mixInt(ap.ExitCode)
		}
	}
	return h
}

func (m *Module) bumpAllTerminalViews() {
	uikit.BatchUI(func() {
		m.sidebarRev.Bump()
		m.mainRev.Bump()
		m.appearRev.Bump()
		m.cmdRev.Bump()
		m.modalRev.Bump()
		m.quakeRev.Bump()
		m.tearoutRev.Bump()
		uikit.BumpChrome()
	})
}

func (m *Module) bumpKeybindings() {
	m.kbConfigRev++
	m.appearRev.Bump()
}

// renderCompactIconBtnReactive mounts a 26x26 icon button once with reactive active styling and accessible label.
func (m *Module) renderCompactIconBtnReactive(p uikit.Palette, key string, icon *ui.SVG, tipFn func() string, activeFn func() bool, onClick func()) ui.Element {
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

// renderPillButtonReactive mounts a secondary pill button once with reactive label and active styling.
func renderPillButtonReactive(p uikit.Palette, key string, icon *ui.SVG, labelFn func() string, activeFn func() bool, onClick func()) ui.Element {
	accentFG := p.AccentActiveFG
	if accentFG.A == 0 {
		accentFG = p.Accent
	}
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key("pb-"+key).Style(
		s.MinHeight(28), s.Padding(4, 10), s.Radius(p.ControlRadius),
		s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1), uikit.ControlMotion,
		s.Background(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.CardHover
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
	fgFn := func() s.Color {
		if activeFn != nil && activeFn() {
			return accentFG
		}
		return p.TextSecondary
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(fgFn), s.NoShrink(true))
		}
		ui.Text(labelFn).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fgFn), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderTermTinyBtnReactive mounts a 22px compact toolbar button once with reactive icon, label, and active state.
func renderTermTinyBtnReactive(p uikit.Palette, key string, iconFn func() *ui.SVG, labelFn func() string, activeFn func() bool, onClick func()) ui.Element {
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key("ttb-"+key).Style(
		s.Height(22), s.Padding(0, 7), s.Radius(5), s.Align(s.Center), s.Gap(4),
		s.Cursor(s.CursorPointer), s.NoShrink(true), s.BorderWidth(1),
		s.Background(func() s.Color {
			if activeFn != nil && activeFn() {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.CardHover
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
	fgFn := func() s.Color {
		if activeFn != nil && activeFn() {
			return p.Accent
		}
		return p.TextSecondary
	}
	btn.Children(func() {
		if iconFn != nil {
			ui.Icon(iconFn).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(fgFn), s.NoShrink(true))
		}
		if labelFn != nil {
			ui.Text(labelFn).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fgFn), s.SingleLine(true))
		}
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderToggleChipReactive mounts a toggle chip once with reactive label and active state.
func renderToggleChipReactive(p uikit.Palette, key string, labelFn func() string, activeFn func() bool, onClick func()) ui.Element {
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

// renderBadgeReactive mounts a rounded pill badge once with reactive text.
func renderBadgeReactive(p uikit.Palette, bg, fg s.Color, textFn func() string) {
	ui.Box().Style(s.Padding(2, 7), s.Radius(99), s.Background(bg), s.NoShrink(true)).Children(func() {
		ui.Text(textFn).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
	})
}

// renderTerminalSwitchReactive mounts a Switch once and keeps its signal synchronized with a scoped Rev.
func renderTerminalSwitchReactive(key, a11yLabel string, rev *uikit.Rev, get func() bool, onChange func(bool)) {
	sig := ui.NewSignal(get())
	first := true
	syncingFromExt := false
	ui.Watch(sig.Get, func(next, _ bool) {
		if first {
			first = false
			return
		}
		if syncingFromExt {
			return
		}
		if onChange != nil {
			uikit.BatchUI(func() {
				onChange(next)
				if rev != nil {
					rev.Bump()
				}
			})
		}
	})
	firstSync := true
	ui.Watch(func() bool {
		if rev != nil {
			rev.Track()
		}
		return get()
	}, func(ext, _ bool) {
		if firstSync {
			firstSync = false
			return
		}
		if sig.Peek() != ext {
			syncingFromExt = true
			sig.Set(ext)
			syncingFromExt = false
		}
	})
	ui.Switch(sig, "").Key(key).Label(a11yLabel)
}
