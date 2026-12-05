package uikit

import (
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// 通用浮层与抽屉过渡动画预设，供壳层与各垂直模块共享一致动效
var (
	BackdropMotion = ui.ElementTransition{
		Duration:     160 * time.Millisecond,
		ExitDuration: 130 * time.Millisecond,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
	DrawerMotion = ui.ElementTransition{
		Animation:    &ui.Snappy,
		ExitDuration: 160 * time.Millisecond,
		ExitEase:     ui.EaseInOut,
		Enter:        &ui.Motion{Opacity: 0.5, XPercent: 100},
		Exit:         &ui.Motion{Opacity: 0, XPercent: 100},
	}
	DrawerMotionRTL = ui.ElementTransition{
		Animation:    &ui.Snappy,
		ExitDuration: 160 * time.Millisecond,
		ExitEase:     ui.EaseInOut,
		Enter:        &ui.Motion{Opacity: 0.5, XPercent: -100},
		Exit:         &ui.Motion{Opacity: 0, XPercent: -100},
	}
	ModalMotion = ui.ElementTransition{
		Animation:    &ui.Snappy,
		ExitDuration: 130 * time.Millisecond,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.93, Y: 12},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.96, Y: 6},
	}
)

// FrostedSurfaceMaterial 将 MyGo 原生高斯背景模糊着色器与半透明表面色彩/光泽融合，
// 让液态玻璃、苹果毛玻璃与墨玉透光卡片在真实 GPU 与 2x 截图下均具备深度层次，同时保证文字高对比度。
type FrostedSurfaceMaterial struct {
	Blur       float32
	Fill       ui.Color
	GradTop    ui.Color
	GradBottom ui.Color
	GradAngle  float32
}

// PaintMaterial 实现 ui.Material 接口，叠加背景模糊与半透明色面/渐变
func (m FrostedSurfaceMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	if m.Blur > 0 {
		glass.Blur{Radius: m.Blur}.PaintMaterial(p, box, radii)
	}
	if m.GradTop.A > 0 && m.GradBottom.A > 0 {
		ang := m.GradAngle
		if ang == 0 {
			ang = 180
		}
		p.FillGradient(box, ui.LinearGradient{
			From:  m.GradTop,
			To:    m.GradBottom,
			Angle: ang,
		}, radii[0])
		return
	}
	if m.Fill.A > 0 {
		p.FillRadii(box, radii, m.Fill)
	}
}

// finalizeThemeMorphology 为 17 套主题补齐差异化圆角几何、独立侧栏体系、原生 GPU 材质与纹饰令牌
func finalizeThemeMorphology(p Palette, id string) Palette {
	p.PresetID = id

	if p.Radius <= 0 {
		p.Radius = 8
	}
	p.CardRadius = p.Radius + 3
	p.ControlRadius = max(4, p.Radius-1)
	p.ChipRadius = 99
	p.CardShadowY = 1.5
	p.CardShadowBlur = 4

	p.NavDark = p.Dark
	p.NavBg = p.Rail
	p.NavText = p.Text
	p.NavTextSecondary = p.TextSecondary
	p.NavTextMuted = p.TextMuted
	p.NavActiveBg = p.Card
	p.NavActiveBorder = p.Border
	p.NavActiveText = p.Text
	p.NavActiveAccent = p.Accent
	p.NavHoverBg = p.SurfaceSub
	p.NavDivider = p.Divider
	p.NavBadgeBg = p.SurfaceSub
	p.NavBadgeFg = p.TextMuted

	white := ui.RGB(255, 255, 255)
	black := ui.RGB(0, 0, 0)

	switch id {
	case "default":
		p.CardRadius = 11
		p.ControlRadius = 7
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#EFF3F8")
			p.CanvasGradTo = ui.Hex("#E7ECF3")
			p.Orb1 = ui.RGBA(59, 130, 246, 0.06)
			p.Orb2 = ui.RGBA(14, 165, 233, 0.05)
		} else {
			p.CanvasGradFrom = ui.Hex("#101520")
			p.CanvasGradTo = ui.Hex("#0B0F17")
			p.Orb1 = ui.RGBA(56, 189, 248, 0.07)
			p.Orb2 = ui.RGBA(99, 102, 241, 0.06)
		}

	case "liquid_glass":
		p.CardDecor = "liquid_glass"
		p.CardRadius = 14
		p.ControlRadius = 9
		p.Radius = 10
		p.UseLiquidGlass = true
		p.CardBlurRadius = 12
		p.DrawerBlurRadius = 18
		p.CardShadowY = 4
		p.CardShadowBlur = 14
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#E6EFFB")
			p.CanvasGradTo = ui.Hex("#EEF1FA")
			p.Orb1 = ui.RGBA(56, 152, 255, 0.24)
			p.Orb2 = ui.RGBA(168, 120, 255, 0.20)
			p.Orb3 = ui.RGBA(45, 212, 191, 0.16)
			p.CardGradTop = ui.RGBA(255, 255, 255, 0.80)
			p.CardGradBottom = ui.RGBA(246, 250, 255, 0.66)
			p.CardBorderGrad = ui.RGBA(255, 255, 255, 0.92)
			p.InnerGlow = ui.RGBA(255, 255, 255, 0.95)
			p.PrimaryGradTop = ui.Hex("#359BFF")
			p.OrnamentColor = ui.RGBA(255, 255, 255, 0.92)
			p.ShadowCard = ui.RGBA(20, 50, 100, 0.08)
			p.ShadowHover = ui.RGBA(0, 122, 255, 0.16)
		} else {
			p.CanvasGradFrom = ui.Hex("#0B1322")
			p.CanvasGradTo = ui.Hex("#0D0F1E")
			p.Orb1 = ui.RGBA(14, 145, 255, 0.26)
			p.Orb2 = ui.RGBA(139, 92, 246, 0.22)
			p.Orb3 = ui.RGBA(20, 184, 166, 0.16)
			p.CardGradTop = ui.RGBA(34, 48, 74, 0.72)
			p.CardGradBottom = ui.RGBA(18, 28, 46, 0.64)
			p.CardBorderGrad = ui.RGBA(180, 218, 255, 0.34)
			p.InnerGlow = ui.RGBA(210, 234, 255, 0.22)
			p.PrimaryGradTop = ui.Hex("#3B9EFF")
			p.OrnamentColor = ui.RGBA(190, 224, 255, 0.28)
			p.ShadowCard = ui.RGBA(0, 0, 0, 0.36)
			p.ShadowHover = ui.RGBA(10, 132, 255, 0.24)
		}

	case "macos":
		p.CardDecor = "macos"
		p.CardRadius = 12
		p.ControlRadius = 8
		p.DrawerBlurRadius = 18
		p.CardShadowY = 3
		p.CardShadowBlur = 10
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#F2F2F6")
			p.CanvasGradTo = ui.Hex("#EAEAF0")
			p.Orb1 = ui.RGBA(0, 122, 255, 0.07)
			p.Orb2 = ui.RGBA(175, 82, 222, 0.05)
			p.CardGradTop = ui.Hex("#FCFCFE")
			p.CardGradBottom = ui.Hex("#F6F6FA")
			p.PrimaryGradTop = ui.Hex("#2892FF")
			p.ShadowCard = ui.RGBA(0, 0, 0, 0.055)
		} else {
			p.CanvasGradFrom = ui.Hex("#1A1A1E")
			p.CanvasGradTo = ui.Hex("#141417")
			p.Orb1 = ui.RGBA(10, 132, 255, 0.09)
			p.CardGradTop = ui.Hex("#232327")
			p.CardGradBottom = ui.Hex("#1C1C20")
			p.PrimaryGradTop = ui.Hex("#2F96FF")
			p.ShadowCard = ui.RGBA(0, 0, 0, 0.34)
		}

	case "azure":
		p.CardDecor = "azure"
		p.CardRadius = 12
		p.ControlRadius = 8
		p.DrawerBlurRadius = 14
		p.CardShadowY = 3
		p.CardShadowBlur = 11
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#DFF1FF")
			p.CanvasGradTo = ui.Hex("#EEF7FF")
			p.Orb1 = ui.RGBA(56, 189, 248, 0.24)
			p.Orb2 = ui.RGBA(37, 99, 235, 0.14)
			p.CardGradTop = ui.Hex("#FFFFFF")
			p.CardGradBottom = ui.Hex("#F4FAFF")
			p.PrimaryGradTop = ui.Hex("#3B82F6")
			p.ShadowCard = ui.RGBA(37, 99, 235, 0.075)
			p.ShadowHover = ui.RGBA(37, 99, 235, 0.16)
		} else {
			p.CanvasGradFrom = ui.Hex("#121D36")
			p.CanvasGradTo = ui.Hex("#0E1528")
			p.Orb1 = ui.RGBA(56, 189, 248, 0.18)
			p.Orb2 = ui.RGBA(37, 99, 235, 0.16)
			p.CardGradTop = ui.Hex("#1F2B47")
			p.CardGradBottom = ui.Hex("#17213A")
			p.PrimaryGradTop = ui.Hex("#60A5FA")
			p.ShadowCard = ui.RGBA(4, 10, 26, 0.36)
		}

	case "smartisan":
		p.CardDecor = "smartisan"
		p.CardRadius = 5
		p.ControlRadius = 4
		p.ChipRadius = 5
		p.Radius = 5
		p.CardShadowY = 2
		p.CardShadowBlur = 6
		p.NavDark = true
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#EDE5DC")
			p.CanvasGradTo = ui.Hex("#E3D9CE")
			p.CardGradTop = ui.Hex("#FAF6F1")
			p.CardGradBottom = ui.Hex("#EFE8DF")
			p.InnerGlow = ui.RGBA(255, 255, 255, 0.85)
			p.InputInsetShadow = ui.RGBA(44, 32, 22, 0.15)
			p.PrimaryGradTop = ui.Hex("#D84A3A")
			p.PrimaryBorder = ui.Hex("#9E2B20")
			p.ShadowCard = ui.RGBA(44, 32, 22, 0.10)
			p.NavBg = ui.Hex("#342820")
			p.NavGradFrom = ui.Hex("#3E3128")
			p.NavGradTo = ui.Hex("#281D15")
			p.NavText = ui.Hex("#F6EDE3")
			p.NavTextSecondary = ui.Hex("#D5C7B8")
			p.NavTextMuted = ui.Hex("#A89888")
			p.NavActiveBg = ui.RGBA(192, 57, 43, 0.28)
			p.NavActiveBorder = ui.RGBA(231, 76, 60, 0.48)
			p.NavActiveText = ui.Hex("#FFF7F0")
			p.NavActiveAccent = ui.Hex("#F06557")
			p.NavHoverBg = ui.RGBA(255, 245, 235, 0.08)
			p.NavDivider = ui.RGBA(255, 235, 215, 0.12)
			p.NavBadgeBg = ui.RGBA(255, 245, 235, 0.12)
			p.NavBadgeFg = ui.Hex("#DFD3C6")
		} else {
			p.CanvasGradFrom = ui.Hex("#1B140F")
			p.CanvasGradTo = ui.Hex("#130E0A")
			p.CardGradTop = ui.Hex("#32261C")
			p.CardGradBottom = ui.Hex("#251C14")
			p.InnerGlow = ui.RGBA(255, 235, 210, 0.10)
			p.InputInsetShadow = ui.RGBA(0, 0, 0, 0.34)
			p.PrimaryGradTop = ui.Hex("#F05D4E")
			p.PrimaryBorder = ui.Hex("#B83528")
			p.ShadowCard = ui.RGBA(0, 0, 0, 0.36)
			p.NavBg = ui.Hex("#1F1711")
			p.NavGradFrom = ui.Hex("#261D15")
			p.NavGradTo = ui.Hex("#150F0B")
			p.NavText = ui.Hex("#EFE5DA")
			p.NavTextSecondary = ui.Hex("#C5B6A6")
			p.NavTextMuted = ui.Hex("#8E7E70")
			p.NavActiveBg = ui.RGBA(231, 76, 60, 0.24)
			p.NavActiveBorder = ui.RGBA(231, 76, 60, 0.45)
			p.NavActiveText = ui.Hex("#FFF5EB")
			p.NavActiveAccent = ui.Hex("#F06A5E")
			p.NavHoverBg = ui.RGBA(255, 240, 220, 0.07)
			p.NavDivider = ui.RGBA(255, 230, 200, 0.10)
			p.NavBadgeBg = ui.RGBA(255, 240, 220, 0.10)
			p.NavBadgeFg = ui.Hex("#C5B6A6")
		}

	case "neon_hk":
		p.CardDecor = "neon_hk"
		p.CardRadius = 9
		p.ControlRadius = 6
		p.CardShadowY = 3
		p.CardShadowBlur = 12
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#FCE9EE")
			p.CanvasGradTo = ui.Hex("#F4EEF8")
			p.Orb1 = ui.RGBA(230, 57, 80, 0.17)
			p.Orb2 = ui.RGBA(6, 182, 212, 0.14)
			p.CardGradTop = ui.Hex("#FFFBFD")
			p.CardGradBottom = ui.Hex("#FDF3F6")
			p.PrimaryGradTop = ui.Hex("#E84A6A")
			p.PrimaryBorder = ui.RGBA(200, 56, 90, 0.65)
			p.OrnamentColor = ui.RGBA(218, 48, 86, 0.72)
			p.OrnamentAltColor = ui.RGBA(8, 175, 205, 0.62)
			p.ShadowCard = ui.RGBA(200, 56, 90, 0.08)
		} else {
			p.CanvasGradFrom = ui.Hex("#110B1F")
			p.CanvasGradTo = ui.Hex("#080B18")
			p.Orb1 = ui.RGBA(236, 48, 88, 0.25)
			p.Orb2 = ui.RGBA(0, 229, 255, 0.18)
			p.Orb3 = ui.RGBA(147, 51, 234, 0.16)
			p.CardGradTop = ui.Hex("#1E1432")
			p.CardGradBottom = ui.Hex("#140E24")
			p.PrimaryGradTop = ui.Hex("#FF5470")
			p.PrimaryBorder = ui.RGBA(255, 107, 129, 0.65)
			p.OrnamentColor = ui.RGBA(255, 72, 105, 0.85)
			p.OrnamentAltColor = ui.RGBA(0, 229, 255, 0.72)
			p.ShadowCard = ui.RGBA(230, 57, 80, 0.16)
			p.ShadowHover = ui.RGBA(0, 229, 255, 0.20)
		}

	case "celadon":
		p.CardDecor = "celadon"
		p.CardRadius = 14
		p.ControlRadius = 9
		p.Radius = 10
		p.CardShadowY = 3
		p.CardShadowBlur = 10
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#E8F4F5")
			p.CanvasGradTo = ui.Hex("#D5E9EC")
			p.Orb1 = ui.RGBA(112, 176, 182, 0.22)
			p.Orb2 = ui.RGBA(255, 255, 255, 0.42)
			p.CardGradTop = ui.Hex("#FAFEFE")
			p.CardGradBottom = ui.Hex("#EFF7F8")
			p.InnerGlow = ui.RGBA(255, 255, 255, 0.90)
			p.PrimaryGradTop = ui.Hex("#679DA2")
			p.OrnamentColor = ui.RGBA(82, 133, 138, 0.34)
			p.ShadowCard = ui.RGBA(56, 108, 114, 0.08)
		} else {
			p.CanvasGradFrom = ui.Hex("#102427")
			p.CanvasGradTo = ui.Hex("#0A171A")
			p.Orb1 = ui.RGBA(127, 194, 198, 0.16)
			p.Orb2 = ui.RGBA(56, 132, 140, 0.14)
			p.CardGradTop = ui.Hex("#18373C")
			p.CardGradBottom = ui.Hex("#11292E")
			p.InnerGlow = ui.RGBA(184, 232, 236, 0.14)
			p.PrimaryGradTop = ui.Hex("#B2DBDE")
			p.OrnamentColor = ui.RGBA(168, 218, 222, 0.34)
			p.ShadowCard = ui.RGBA(0, 12, 14, 0.34)
		}

	case "cinnabar":
		p.CardDecor = "cinnabar"
		p.CardRadius = 7
		p.ControlRadius = 5
		p.Radius = 7
		p.CardShadowY = 2
		p.CardShadowBlur = 8
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#F4EAE4")
			p.CanvasGradTo = ui.Hex("#E7D8D0")
			p.Orb1 = ui.RGBA(184, 74, 74, 0.12)
			p.Orb2 = ui.RGBA(212, 162, 92, 0.14)
			p.CardGradTop = ui.Hex("#FCF6F2")
			p.CardGradBottom = ui.Hex("#F3E8E2")
			p.InputInsetShadow = ui.RGBA(90, 32, 28, 0.12)
			p.PrimaryGradTop = ui.Hex("#CC5B5B")
			p.PrimaryBorder = ui.RGBA(206, 158, 92, 0.78)
			p.OrnamentColor = ui.RGBA(202, 152, 84, 0.72)
			p.ShadowCard = ui.RGBA(90, 28, 28, 0.08)
		} else {
			p.CanvasGradFrom = ui.Hex("#1E0C0A")
			p.CanvasGradTo = ui.Hex("#130605")
			p.Orb1 = ui.RGBA(196, 78, 70, 0.18)
			p.Orb2 = ui.RGBA(218, 168, 96, 0.13)
			p.CardGradTop = ui.Hex("#331815")
			p.CardGradBottom = ui.Hex("#24100E")
			p.InputInsetShadow = ui.RGBA(0, 0, 0, 0.32)
			p.PrimaryGradTop = ui.Hex("#EE8A8A")
			p.PrimaryBorder = ui.RGBA(224, 178, 108, 0.72)
			p.OrnamentColor = ui.RGBA(226, 180, 108, 0.68)
			p.ShadowCard = ui.RGBA(0, 0, 0, 0.38)
		}

	case "jade":
		p.CardDecor = "jade"
		p.CardRadius = 11
		p.ControlRadius = 7
		p.CardBlurRadius = 12
		p.DrawerBlurRadius = 18
		p.CardShadowY = 3
		p.CardShadowBlur = 12
		if RelativeLuminance(p.Canvas) > 0.03 {
			p.CanvasGradFrom = ui.Hex("#265638")
			p.CanvasGradTo = ui.Hex("#1B3F28")
			p.Orb1 = ui.RGBA(126, 214, 156, 0.24)
			p.Orb2 = ui.RGBA(68, 168, 114, 0.20)
			p.CardGradTop = ui.RGBA(240, 255, 245, 0.16)
			p.CardGradBottom = ui.RGBA(215, 248, 228, 0.10)
			p.InnerGlow = ui.RGBA(220, 255, 232, 0.22)
			p.PrimaryGradTop = ui.Hex("#82C495")
			p.OrnamentColor = ui.RGBA(186, 242, 204, 0.34)
		} else {
			p.CanvasGradFrom = ui.Hex("#0D2114")
			p.CanvasGradTo = ui.Hex("#08140C")
			p.Orb1 = ui.RGBA(106, 178, 130, 0.20)
			p.Orb2 = ui.RGBA(52, 132, 86, 0.16)
			p.CardGradTop = ui.RGBA(24, 62, 38, 0.74)
			p.CardGradBottom = ui.RGBA(14, 40, 24, 0.66)
			p.InnerGlow = ui.RGBA(170, 230, 190, 0.15)
			p.PrimaryGradTop = ui.Hex("#82BA92")
			p.OrnamentColor = ui.RGBA(142, 208, 164, 0.30)
		}

	case "indigo":
		p.CardDecor = "indigo"
		p.CardRadius = 9
		p.ControlRadius = 6
		p.CardDashedBorder = true
		p.CardShadowY = 2
		p.CardShadowBlur = 7
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#F7F3EC")
			p.CanvasGradTo = ui.Hex("#EDE7DC")
			p.Orb1 = ui.RGBA(58, 90, 140, 0.10)
			p.Orb2 = ui.RGBA(106, 138, 184, 0.08)
			p.CardGradTop = ui.Hex("#FFFEFA")
			p.CardGradBottom = ui.Hex("#FAF6EE")
			p.PrimaryGradTop = ui.Hex("#4D71A8")
			p.OrnamentColor = ui.RGBA(58, 90, 140, 0.62)
		} else {
			p.CanvasGradFrom = ui.Hex("#0D0F24")
			p.CanvasGradTo = ui.Hex("#070816")
			p.Orb1 = ui.RGBA(96, 136, 204, 0.18)
			p.Orb2 = ui.RGBA(58, 90, 140, 0.14)
			p.CardGradTop = ui.Hex("#1A1F42")
			p.CardGradBottom = ui.Hex("#121633")
			p.PrimaryGradTop = ui.Hex("#83A6DA")
			p.OrnamentColor = ui.RGBA(134, 168, 224, 0.60)
		}

	case "amber":
		p.CardDecor = "amber"
		p.CardRadius = 10
		p.ControlRadius = 7
		p.CardShadowY = 2.5
		p.CardShadowBlur = 9
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#F7EFE0")
			p.CanvasGradTo = ui.Hex("#EDE0C6")
			p.Orb1 = ui.RGBA(218, 165, 48, 0.22)
			p.Orb2 = ui.RGBA(245, 198, 92, 0.16)
			p.CardGradTop = ui.Hex("#FFFDF5")
			p.CardGradBottom = ui.Hex("#FCF4E0")
			p.PrimaryGradTop = ui.Hex("#CCA032")
			p.PrimaryBorder = ui.RGBA(175, 128, 24, 0.65)
			p.OrnamentColor = ui.RGBA(228, 172, 48, 0.26)
			p.ShadowCard = ui.RGBA(140, 100, 18, 0.08)
		} else {
			p.CanvasGradFrom = ui.Hex("#1B1609")
			p.CanvasGradTo = ui.Hex("#120F05")
			p.Orb1 = ui.RGBA(228, 180, 68, 0.18)
			p.Orb2 = ui.RGBA(184, 134, 32, 0.12)
			p.CardGradTop = ui.Hex("#2F2712")
			p.CardGradBottom = ui.Hex("#221C0D")
			p.PrimaryGradTop = ui.Hex("#F0C86B")
			p.PrimaryBorder = ui.RGBA(240, 200, 107, 0.60)
			p.OrnamentColor = ui.RGBA(236, 188, 72, 0.22)
			p.ShadowCard = ui.RGBA(0, 0, 0, 0.36)
		}

	case "rouge":
		p.CardDecor = "rouge"
		p.CardRadius = 15
		p.ControlRadius = 10
		p.Radius = 10
		p.CardShadowY = 3
		p.CardShadowBlur = 12
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#FEF0F4")
			p.CanvasGradTo = ui.Hex("#F8E1E8")
			p.Orb1 = ui.RGBA(224, 128, 152, 0.20)
			p.Orb2 = ui.RGBA(248, 178, 198, 0.18)
			p.CardGradTop = ui.Hex("#FFFDFF")
			p.CardGradBottom = ui.Hex("#FFF4F7")
			p.InnerGlow = ui.RGBA(255, 255, 255, 0.92)
			p.PrimaryGradTop = ui.Hex("#CC6E7E")
			p.OrnamentColor = ui.RGBA(216, 128, 150, 0.22)
			p.ShadowCard = ui.RGBA(168, 80, 102, 0.07)
		} else {
			p.CanvasGradFrom = ui.Hex("#1D0F16")
			p.CanvasGradTo = ui.Hex("#14090F")
			p.Orb1 = ui.RGBA(216, 122, 144, 0.18)
			p.Orb2 = ui.RGBA(168, 86, 112, 0.14)
			p.CardGradTop = ui.Hex("#2D1822")
			p.CardGradBottom = ui.Hex("#221119")
			p.InnerGlow = ui.RGBA(255, 210, 224, 0.12)
			p.PrimaryGradTop = ui.Hex("#E690A0")
			p.OrnamentColor = ui.RGBA(232, 148, 168, 0.20)
		}

	case "slate":
		p.CardRadius = 9
		p.ControlRadius = 7
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#EBF0F6")
			p.CanvasGradTo = ui.Hex("#E3E9F0")
			p.NavDark = true
			p.NavBg = ui.Hex("#1E293B")
			p.NavGradFrom = ui.Hex("#233046")
			p.NavGradTo = ui.Hex("#172033")
			p.NavText = ui.Hex("#F1F5F9")
			p.NavTextSecondary = ui.Hex("#CBD5E1")
			p.NavTextMuted = ui.Hex("#94A3B8")
			p.NavActiveBg = ui.RGBA(99, 102, 241, 0.26)
			p.NavActiveBorder = ui.RGBA(129, 140, 248, 0.45)
			p.NavActiveText = ui.Hex("#FFFFFF")
			p.NavActiveAccent = ui.Hex("#818CF8")
			p.NavHoverBg = ui.RGBA(255, 255, 255, 0.07)
			p.NavDivider = ui.RGBA(148, 163, 184, 0.16)
			p.NavBadgeBg = ui.RGBA(255, 255, 255, 0.10)
			p.NavBadgeFg = ui.Hex("#CBD5E1")
		}

	case "emerald":
		p.CardRadius = 9
		p.ControlRadius = 7
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#E2ECE6")
			p.CanvasGradTo = ui.Hex("#D8E4DD")
			p.NavDark = true
			p.NavBg = ui.Hex("#192D24")
			p.NavGradFrom = ui.Hex("#1F372C")
			p.NavGradTo = ui.Hex("#13231C")
			p.NavText = ui.Hex("#EEF5F1")
			p.NavTextSecondary = ui.Hex("#BDD4C8")
			p.NavTextMuted = ui.Hex("#89A898")
			p.NavActiveBg = ui.RGBA(36, 156, 113, 0.28)
			p.NavActiveBorder = ui.RGBA(52, 211, 153, 0.44)
			p.NavActiveText = ui.Hex("#FFFFFF")
			p.NavActiveAccent = ui.Hex("#34D399")
			p.NavHoverBg = ui.RGBA(238, 245, 241, 0.07)
			p.NavDivider = ui.RGBA(189, 212, 200, 0.15)
			p.NavBadgeBg = ui.RGBA(238, 245, 241, 0.10)
			p.NavBadgeFg = ui.Hex("#BDD4C8")
		}

	case "classic":
		p.CardRadius = 5
		p.ControlRadius = 4
		p.ChipRadius = 5
		p.Radius = 5
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#E5E9F0")
			p.CanvasGradTo = ui.Hex("#DCE1EA")
			p.NavDark = true
			p.NavBg = ui.Hex("#283647")
			p.NavGradFrom = ui.Hex("#2E3E52")
			p.NavGradTo = ui.Hex("#202C3B")
			p.NavText = ui.Hex("#F2F5F9")
			p.NavTextSecondary = ui.Hex("#C2CFDE")
			p.NavTextMuted = ui.Hex("#8FA2B8")
			p.NavActiveBg = ui.RGBA(75, 144, 239, 0.28)
			p.NavActiveBorder = ui.RGBA(104, 164, 245, 0.46)
			p.NavActiveText = ui.Hex("#FFFFFF")
			p.NavActiveAccent = ui.Hex("#68A4F5")
			p.NavHoverBg = ui.RGBA(242, 245, 249, 0.07)
			p.NavDivider = ui.RGBA(194, 207, 222, 0.15)
			p.NavBadgeBg = ui.RGBA(242, 245, 249, 0.10)
			p.NavBadgeFg = ui.Hex("#C2CFDE")
		}

	case "muted":
		p.CardRadius = 5
		p.ControlRadius = 4
		p.ChipRadius = 5
		p.Radius = 5
		if !p.Dark {
			p.CanvasGradFrom = ui.Hex("#E9E5DF")
			p.CanvasGradTo = ui.Hex("#E0DBD3")
			p.NavDark = true
			p.NavBg = ui.Hex("#282522")
			p.NavGradFrom = ui.Hex("#2F2B28")
			p.NavGradTo = ui.Hex("#1F1C1A")
			p.NavText = ui.Hex("#F2EEE8")
			p.NavTextSecondary = ui.Hex("#C5BEB6")
			p.NavTextMuted = ui.Hex("#958D84")
			p.NavActiveBg = ui.RGBA(151, 140, 128, 0.28)
			p.NavActiveBorder = ui.RGBA(182, 171, 159, 0.45)
			p.NavActiveText = ui.Hex("#FFFFFF")
			p.NavActiveAccent = ui.Hex("#D4C9BC")
			p.NavHoverBg = ui.RGBA(242, 238, 232, 0.07)
			p.NavDivider = ui.RGBA(197, 190, 182, 0.14)
			p.NavBadgeBg = ui.RGBA(242, 238, 232, 0.10)
			p.NavBadgeFg = ui.Hex("#C5BEB6")
		}

	case "zinc":
		p.CardRadius = 6
		p.ControlRadius = 5
		p.ChipRadius = 6
		p.Radius = 6
		p.CardShadowY = 1
		p.CardShadowBlur = 2
	}

	if p.PrimaryGradTop.A == 0 {
		if p.Dark {
			p.PrimaryGradTop = p.Accent.Mix(white, 0.12)
		} else {
			p.PrimaryGradTop = p.Accent.Mix(white, 0.14)
		}
	}
	if p.CardGradTop.A == 0 && p.CardDecor != "" {
		if p.Dark {
			p.CardGradTop = p.Card.Mix(white, 0.04)
			p.CardGradBottom = p.Card.Mix(black, 0.04)
		} else {
			p.CardGradTop = p.Card.Mix(white, 0.20)
			p.CardGradBottom = p.Card
		}
	}
	return p
}

// PaintCanvasAtmosphere 绘制当前主题专属的原生 GPU 画布底纹与氛围光晕
func PaintCanvasAtmosphere(p *ui.Painter, r ui.Rect, pal Palette) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	if pal.CanvasGradFrom.A > 0 && pal.CanvasGradTo.A > 0 {
		p.FillGradient(r, ui.LinearGradient{
			From:  pal.CanvasGradFrom,
			To:    pal.CanvasGradTo,
			Angle: 145,
		}, 0)
	} else {
		p.Fill(r, pal.Canvas, 0)
	}

	if pal.Orb1.A > 0 {
		p.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: 0.12, Y: 0.08},
			Radius: max(r.W, r.H) * 0.56,
			Stops: []ui.GradientStop{
				{Color: pal.Orb1, At: 0},
				{Color: pal.Orb1.Alpha(0), At: 1},
			},
		}, 0)
	}
	if pal.Orb2.A > 0 {
		p.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: 0.88, Y: 0.86},
			Radius: max(r.W, r.H) * 0.52,
			Stops: []ui.GradientStop{
				{Color: pal.Orb2, At: 0},
				{Color: pal.Orb2.Alpha(0), At: 1},
			},
		}, 0)
	}
	if pal.Orb3.A > 0 {
		p.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: 0.78, Y: 0.18},
			Radius: max(r.W, r.H) * 0.38,
			Stops: []ui.GradientStop{
				{Color: pal.Orb3, At: 0},
				{Color: pal.Orb3.Alpha(0), At: 1},
			},
		}, 0)
	}
}

// StyleNavSidebar 为左侧主导航栏应用主题专属背景（胡桃木渐变、对比深色侧栏或原生毛玻璃）
func StyleNavSidebar(el ui.Element, p Palette) ui.Element {
	if p.NavGradFrom.A > 0 && p.NavGradTo.A > 0 {
		el.Gradient(p.NavGradFrom, p.NavGradTo, 180)
		if p.PresetID == "smartisan" {
			el.InsetShadow(-1, 0, 0, 0, ui.RGBA(0, 0, 0, 0.25))
		}
		return el
	}
	if p.DrawerBlurRadius > 0 && (p.PresetID == "liquid_glass" || p.PresetID == "macos" || p.PresetID == "jade") {
		fill := p.NavBg.Alpha(0.76)
		if p.PresetID == "liquid_glass" {
			fill = p.NavBg.Alpha(0.68)
		}
		el.Material(FrostedSurfaceMaterial{
			Blur: p.DrawerBlurRadius,
			Fill: fill,
		})
		return el
	}
	el.Background(p.NavBg)
	return el
}

// StyleTopBar 为顶栏应用主题匹配材质（液态玻璃/苹果模式采用半透明磨砂，其余保持干练清晰）
func StyleTopBar(el ui.Element, p Palette) ui.Element {
	if p.PresetID == "liquid_glass" || p.PresetID == "macos" {
		el.Material(FrostedSurfaceMaterial{
			Blur: 14,
			Fill: p.TopBar.Alpha(0.74),
		})
		return el
	}
	if p.CanvasGradFrom.A > 0 {
		el.Background(p.TopBar.Alpha(0.82))
		return el
	}
	el.Background(p.TopBar)
	return el
}

// StyleCard 为工作台业务卡片与横幅注入当前主题专属的原生 GPU 几何、材质、光影与纹饰
func StyleCard(el ui.Element, p Palette, selected, hovered bool) ui.Element {
	r := p.CardRadius
	if r <= 0 {
		r = 10
	}
	el.Radius(r)

	borderCol := p.Border
	if selected {
		borderCol = p.BorderAccent
	} else if hovered {
		borderCol = p.BorderStrong
	}
	el.Border(1, borderCol)
	if p.CardDashedBorder && !selected {
		el.BorderStyle(ui.BorderDashed)
	}

	switch {
	case selected:
		if p.CardBlurRadius > 0 {
			el.Material(FrostedSurfaceMaterial{
				Blur: p.CardBlurRadius,
				Fill: p.CardSelected.Alpha(0.84),
			})
		} else {
			el.Background(p.CardSelected)
		}
	case p.CardBlurRadius > 0:
		top := p.CardGradTop
		bot := p.CardGradBottom
		if hovered {
			if p.Dark {
				top = top.Mix(ui.RGB(255, 255, 255), 0.08)
				bot = bot.Mix(ui.RGB(255, 255, 255), 0.06)
			} else {
				top = top.Mix(ui.RGB(255, 255, 255), 0.35)
				bot = bot.Mix(ui.RGB(255, 255, 255), 0.25)
			}
		}
		el.Material(FrostedSurfaceMaterial{
			Blur:       p.CardBlurRadius,
			GradTop:    top,
			GradBottom: bot,
			GradAngle:  165,
		})
	case p.CardGradTop.A > 0 && p.CardGradBottom.A > 0:
		top := p.CardGradTop
		bot := p.CardGradBottom
		if hovered {
			if p.Dark {
				top = top.Mix(ui.RGB(255, 255, 255), 0.06)
				bot = bot.Mix(ui.RGB(255, 255, 255), 0.04)
			} else {
				top = top.Mix(ui.RGB(255, 255, 255), 0.35)
				bot = bot.Mix(ui.RGB(255, 255, 255), 0.25)
			}
		}
		el.Gradient(top, bot, 180)
	case hovered:
		el.Background(p.CardHover)
	default:
		el.Background(p.Card)
	}

	if p.PresetID == "smartisan" {
		el.InsetShadow(0, 1, 0, 0, p.InnerGlow)
		if !p.Dark {
			el.InsetShadow(0, -1, 0, 0, ui.RGBA(44, 32, 22, 0.06))
		}
	} else if p.PresetID == "liquid_glass" || p.PresetID == "celadon" || p.PresetID == "jade" || p.PresetID == "rouge" {
		if p.InnerGlow.A > 0 {
			el.InsetShadow(0, 1, 0, 0, p.InnerGlow)
		}
	}

	shY := p.CardShadowY
	shBlur := p.CardShadowBlur
	shCol := p.ShadowCard
	if hovered {
		shY += 1.5
		shBlur += 4
		if p.ShadowHover.A > 0 {
			shCol = p.ShadowHover
		}
	}
	if shCol.A > 0 {
		el.Shadow(0, shY, shBlur, 0, shCol)
	}

	if decor := p.CardDecor; decor != "" {
		pal := p
		switch decor {
		case "cinnabar", "celadon", "indigo", "amber", "neon_hk", "liquid_glass", "rouge":
			el.DrawOver(func(pt *ui.Painter, box ui.Rect) {
				PaintCardOrnament(pt, box, pal)
			})
		}
	}
	return el
}

// PaintCardOrnament 在卡片边缘与角落叠加主题专属细微矢量纹饰（不遮挡正文且自动裁剪在圆角内）
func PaintCardOrnament(pt *ui.Painter, r ui.Rect, p Palette) {
	if r.W < 40 || r.H < 24 {
		return
	}
	rad := p.CardRadius
	switch p.CardDecor {
	case "cinnabar":
		lineW := r.W * 0.78
		lineX := r.X + (r.W-lineW)/2
		gold := p.OrnamentColor
		pt.FillGradient(ui.Rect{X: lineX, Y: r.Y + 1, W: lineW, H: 1.5}, ui.LinearGradient{
			Angle: 90,
			Stops: []ui.GradientStop{
				{Color: gold.Alpha(0), At: 0},
				{Color: gold, At: 0.25},
				{Color: gold, At: 0.75},
				{Color: gold.Alpha(0), At: 1},
			},
		}, 0)

	case "celadon":
		pt.Clip(r, rad, func() {
			col := p.OrnamentColor
			var cracks ui.Path
			x1 := r.X + r.W
			y0 := r.Y
			cracks.MoveTo(x1-32, y0+1).LineTo(x1-21, y0+11).LineTo(x1-10, y0+14).LineTo(x1-2, y0+24)
			cracks.MoveTo(x1-21, y0+11).LineTo(x1-16, y0+22)
			cracks.MoveTo(x1-12, y0+2).LineTo(x1-10, y0+14)
			pt.StrokePath(&cracks, 0.9, col)
		})

	case "indigo":
		col := p.OrnamentColor
		arm := min(float32(14), min(r.W, r.H)*0.22)
		off := float32(4.5)
		var corners ui.Path
		corners.MoveTo(r.X+off, r.Y+off+arm).LineTo(r.X+off, r.Y+off).LineTo(r.X+off+arm, r.Y+off)
		corners.MoveTo(r.X+r.W-off-arm, r.Y+r.H-off).LineTo(r.X+r.W-off, r.Y+r.H-off).LineTo(r.X+r.W-off, r.Y+r.H-off-arm)
		pt.StrokePath(&corners, 1.25, col)

	case "amber":
		pt.Clip(r, rad, func() {
			col := p.OrnamentColor
			pt.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: 0.08, Y: 0.06},
				Radius: min(r.W, r.H) * 0.72,
				Stops: []ui.GradientStop{
					{Color: col, At: 0},
					{Color: col.Alpha(0), At: 1},
				},
			}, rad)
		})

	case "neon_hk":
		arm := min(float32(15), min(r.W, r.H)*0.22)
		off := float32(3.5)
		var tl ui.Path
		tl.MoveTo(r.X+off, r.Y+off+arm).LineTo(r.X+off, r.Y+off).LineTo(r.X+off+arm, r.Y+off)
		pt.StrokePath(&tl, 1.5, p.OrnamentColor)
		var br ui.Path
		br.MoveTo(r.X+r.W-off-arm, r.Y+r.H-off).LineTo(r.X+r.W-off, r.Y+r.H-off).LineTo(r.X+r.W-off, r.Y+r.H-off-arm)
		pt.StrokePath(&br, 1.5, p.OrnamentAltColor)

	case "liquid_glass":
		sheen := p.OrnamentColor
		w := r.W * 0.72
		x := r.X + (r.W-w)/2
		pt.FillGradient(ui.Rect{X: x, Y: r.Y + 1, W: w, H: 1.5}, ui.LinearGradient{
			Angle: 90,
			Stops: []ui.GradientStop{
				{Color: sheen.Alpha(0), At: 0},
				{Color: sheen, At: 0.35},
				{Color: sheen, At: 0.65},
				{Color: sheen.Alpha(0), At: 1},
			},
		}, 0)

	case "rouge":
		pt.Clip(r, rad, func() {
			col := p.OrnamentColor
			pt.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: 0.92, Y: 0.92},
				Radius: min(r.W, r.H) * 0.62,
				Stops: []ui.GradientStop{
					{Color: col, At: 0},
					{Color: col.Alpha(0), At: 1},
				},
			}, rad)
		})
	}
}

// StyleFloatingPanel 为右侧抽屉、确认弹窗与 Toast 应用主题专属玻璃折射/毛玻璃与圆角阴影
func StyleFloatingPanel(el ui.Element, p Palette, radius float32, drawer bool) ui.Element {
	if radius <= 0 {
		radius = max(p.CardRadius+2, 10)
	}
	if p.PresetID == "smartisan" || p.PresetID == "classic" || p.PresetID == "muted" {
		radius = min(radius, 8)
	}
	el.Radius(radius).Border(1, p.BorderStrong)

	switch {
	case p.UseLiquidGlass:
		tint := ui.RGBA(255, 255, 255, 0.56)
		if p.Dark {
			tint = ui.RGBA(14, 22, 38, 0.68)
		}
		el.Material(glass.Glass{
			Style:   glass.Regular,
			Tint:    tint,
			Clarity: 0.22,
		})
	case p.DrawerBlurRadius > 0:
		el.Material(FrostedSurfaceMaterial{
			Blur: p.DrawerBlurRadius,
			Fill: p.Drawer.Alpha(0.84),
		})
	default:
		el.Background(p.Drawer)
	}

	if p.InnerGlow.A > 0 {
		el.InsetShadow(0, 1, 0, 0, p.InnerGlow)
	}
	if drawer {
		el.Shadow(-8, 12, 32, 0, p.ShadowDrawer)
	} else {
		el.Shadow(0, 14, 38, 0, p.ShadowDrawer)
	}
	return el
}

// StyleInputBox 为输入框容器应用主题圆角与拟物内凹阴影（锤子/朱砂）
func StyleInputBox(el ui.Element, p Palette, focused bool) ui.Element {
	bg := p.Input
	border := p.Border
	if focused {
		bg = p.InputFocus
		border = p.BorderAccent
	}
	el.Radius(p.ControlRadius).Background(bg).Border(1, border)
	if p.InputInsetShadow.A > 0 && !focused {
		el.InsetShadow(0, 1.5, 3.5, 0, p.InputInsetShadow)
	}
	return el
}

// StylePrimaryButton 为主动作按钮注入主题专属光泽渐变、鎏金描边与强调投影
func StylePrimaryButton(el ui.Element, p Palette, hovered, pressed bool) ui.Element {
	el.Radius(p.ControlRadius)
	if pressed {
		el.Background(p.AccentPressed)
	} else if hovered {
		if p.PrimaryGradTop.A > 0 {
			el.Gradient(p.PrimaryGradTop.Mix(ui.RGB(255, 255, 255), 0.10), p.AccentHover, 180)
		} else {
			el.Background(p.AccentHover)
		}
	} else if p.PrimaryGradTop.A > 0 && (p.PresetID == "liquid_glass" || p.PresetID == "azure" || p.PresetID == "smartisan" || p.PresetID == "neon_hk" || p.PresetID == "cinnabar" || p.PresetID == "amber" || p.PresetID == "macos") {
		el.Gradient(p.PrimaryGradTop, p.Accent, 180)
	} else {
		el.Background(p.Accent)
	}

	if p.PrimaryBorder.A > 0 {
		el.Border(1, p.PrimaryBorder)
	}
	if p.PresetID == "liquid_glass" || p.PresetID == "smartisan" || p.PresetID == "azure" {
		el.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.30))
	}
	if p.PresetID == "liquid_glass" || p.PresetID == "neon_hk" || p.PresetID == "azure" {
		el.Shadow(0, 2, 8, 0, p.Accent.Alpha(0.28))
	}
	return el
}
