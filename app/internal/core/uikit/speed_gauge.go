package uikit

import (
	"fmt"
	"math"

	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SpeedPhase 表示测速仪表盘与折线图的阶段状态（与业务网络模块解耦）
type SpeedPhase string

const (
	SpeedPhaseIdle     SpeedPhase = "idle"
	SpeedPhasePing     SpeedPhase = "ping"
	SpeedPhaseDownload SpeedPhase = "download"
	SpeedPhaseUpload   SpeedPhase = "upload"
	SpeedPhaseDone     SpeedPhase = "done"
	SpeedPhaseCanceled SpeedPhase = "canceled"
	SpeedPhaseError    SpeedPhase = "error"
)

// SpeedSample 描述测速折线图的单个采样点
type SpeedSample struct {
	Mbps  float64
	Phase SpeedPhase
}

const (
	gaugeStartDeg = 150.0 // 左下角 8 点钟方向
	gaugeSweepDeg = 240.0 // 顺时针扫过 240 度至右下角 4 点钟方向
)

// speedGaugeTicks 定义经典 Speedtest 风格非均匀刻度锚点，兼顾低速与千兆宽带分辨力
var speedGaugeTicks = []struct {
	mbps  float64
	label string
}{
	{0, "0"},
	{5, "5"},
	{10, "10"},
	{50, "50"},
	{100, "100"},
	{250, "250"},
	{500, "500"},
	{750, "750"},
	{1000, "1G"},
}

// SpeedMbpsToGaugeNorm 将真实速率（Mbps）按分段非线性刻度映射到 [0, 1] 仪表盘归一化区间
func SpeedMbpsToGaugeNorm(mbps float64) float32 {
	if mbps <= 0 {
		return 0
	}
	n := len(speedGaugeTicks) - 1
	last := speedGaugeTicks[n].mbps
	if mbps >= last {
		return 1
	}
	for i := 0; i < n; i++ {
		lo := speedGaugeTicks[i].mbps
		hi := speedGaugeTicks[i+1].mbps
		if mbps <= hi {
			seg := (mbps - lo) / (hi - lo)
			return float32((float64(i) + seg) / float64(n))
		}
	}
	return 1
}

// buildArcPath 构造圆弧矢量路径（圆头端点，用于仪表盘底轨与三层霓虹发光弧）
func buildArcPath(cx, cy, radius, startDeg, sweepDeg float64, steps int) *ui.Path {
	if steps < 8 {
		steps = 8
	}
	path := &ui.Path{}
	path.Cap(ui.RoundCap)
	for i := 0; i <= steps; i++ {
		deg := startDeg + sweepDeg*float64(i)/float64(steps)
		rad := deg * math.Pi / 180.0
		x := float32(cx + radius*math.Cos(rad))
		y := float32(cy + radius*math.Sin(rad))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	return path
}

// RenderSpeedometerGauge 绘制原生 GPU 次世代科技圆弧测速仪表盘（三层霓虹光弧 + 弹簧物理指针 + 雷达光晕 + GO/STOP 交互）
func RenderSpeedometerGauge(p Palette, displayMbps float64, phase SpeedPhase, running bool, onStart, onCancel func()) {
	targetNorm := SpeedMbpsToGaugeNorm(displayMbps)
	if running && phase == SpeedPhasePing {
		targetNorm = 0.04
	}

	arcFrom, arcMid, arcTo := p.Accent, p.Cyan, p.Success
	glowColor := p.Cyan
	phaseTag := "READY"
	phaseTagBg, phaseTagFg := p.SurfaceSub, p.TextMuted

	switch phase {
	case SpeedPhasePing:
		arcFrom, arcMid, arcTo = p.Accent, p.Cyan, p.Cyan
		glowColor = p.Accent
		phaseTag = "PING"
		phaseTagBg, phaseTagFg = p.AccentSoft, p.Accent
	case SpeedPhaseDownload:
		arcFrom, arcMid, arcTo = style.Hex("#0EA5E9"), style.Hex("#06B6D4"), style.Hex("#10B981")
		glowColor = style.Hex("#06B6D4")
		phaseTag = "DOWNLOAD"
		phaseTagBg, phaseTagFg = p.SuccessSoft, p.Success
	case SpeedPhaseUpload:
		arcFrom, arcMid, arcTo = style.Hex("#6366F1"), style.Hex("#A855F7"), style.Hex("#EC4899")
		glowColor = style.Hex("#A855F7")
		phaseTag = "UPLOAD"
		phaseTagBg, phaseTagFg = p.PurpleSoft, p.Purple
	case SpeedPhaseDone:
		arcFrom, arcMid, arcTo = style.Hex("#0EA5E9"), style.Hex("#06B6D4"), style.Hex("#10B981")
		glowColor = style.Hex("#0EA5E9")
		phaseTag = "COMPLETED"
		phaseTagBg, phaseTagFg = p.SuccessSoft, p.Success
	case SpeedPhaseError:
		arcFrom, arcMid, arcTo = p.Warning, p.Danger, p.Danger
		glowColor = p.Danger
		phaseTag = "ERROR"
		phaseTagBg, phaseTagFg = p.DangerSoft, p.Danger
	case SpeedPhaseCanceled:
		phaseTag = "STOPPED"
		phaseTagBg, phaseTagFg = p.WarningSoft, p.Warning
	}

	gaugeBox := ui.Column().Key("speed-gauge-shell").Style(style.Width(308), style.Height(274), style.NoShrink(true), style.Align(style.Center), style.Justify(style.End), style.Padding(0, 0, 6, 0))

	needleNorm := Clamp01Float32(targetNorm)

	gaugeBox.Draw(func(pt *ui.Painter, r ui.Rect) {
		cx := float64(r.X + r.W/2)
		cy := float64(r.Y + 128)
		outerR := 96.0
		innerDecorR := 68.0

		glowAlpha := float32(0.11)
		if p.Dark {
			glowAlpha = 0.23
		}
		if running {
			pt.AnimationFrame()
			sec := float64(pt.Now().UnixMilli()%1800) / 1800.0
			pulse := 0.5 + 0.5*math.Sin(sec*2*math.Pi)
			glowAlpha += float32(0.08 * pulse)

			scanR := innerDecorR + (outerR-innerDecorR+16)*sec
			scanAlpha := float32((1.0 - sec) * 0.34)
			scanRing := &ui.Path{}
			scanRing.Circle(float32(cx), float32(cy), float32(scanR))
			pt.StrokePath(scanRing, 1.5, glowColor.Alpha(scanAlpha))
		}
		pt.FillRadialGradient(
			ui.Rect{X: float32(cx - 118), Y: float32(cy - 118), W: 236, H: 236},
			ui.RadialGradient{
				Center: ui.Point{X: 0.5, Y: 0.5},
				Radius: 114,
				Oklab:  true,
				Stops: []ui.GradientStop{
					{Color: glowColor.Alpha(glowAlpha), At: 0},
					{Color: glowColor.Alpha(glowAlpha * 0.36), At: 0.54},
					{Color: style.Transparent, At: 1},
				},
			},
			118,
		)

		outerBezel := buildArcPath(cx, cy, outerR+8.5, gaugeStartDeg, gaugeSweepDeg, 56)
		pt.StrokePath(outerBezel, 1.0, p.BorderStrong.Alpha(0.32))

		innerArc := buildArcPath(cx, cy, innerDecorR, gaugeStartDeg, gaugeSweepDeg, 48)
		innerArc.Dash(0, 3, 5)
		pt.StrokePath(innerArc, 1.25, p.BorderStrong.Alpha(0.55))

		for _, cDeg := range []float64{180, 270, 360} {
			rad := cDeg * math.Pi / 180.0
			r0 := innerDecorR - 6.0
			r1 := innerDecorR - 1.5
			pt.Line(
				float32(cx+r0*math.Cos(rad)), float32(cy+r0*math.Sin(rad)),
				float32(cx+r1*math.Cos(rad)), float32(cy+r1*math.Sin(rad)),
				1.2, p.TextMuted.Alpha(0.42),
			)
		}

		trackPath := buildArcPath(cx, cy, outerR, gaugeStartDeg, gaugeSweepDeg, 64)
		trackCol := style.Hex("#DCE4F0")
		if p.Dark {
			trackCol = style.Hex("#1B2436")
		}
		pt.StrokePath(trackPath, 12, trackCol)
		pt.StrokePath(trackPath, 1.0, p.Border.Alpha(0.65))

		if needleNorm > 0.005 {
			activeSweep := gaugeSweepDeg * float64(needleNorm)
			steps := int(math.Max(12, math.Round(64*float64(needleNorm))))
			activeArc := buildArcPath(cx, cy, outerR, gaugeStartDeg, activeSweep, steps)
			grad := ui.LinearGradient{
				Angle: 90,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: arcFrom, At: 0},
					{Color: arcMid, At: 0.52},
					{Color: arcTo, At: 1},
				},
			}
			pt.StrokePath(activeArc, 20, glowColor.Alpha(0.18))
			pt.StrokePathGradient(activeArc, 11.5, grad)
			pt.StrokePath(activeArc, 2.2, style.Hex("#FFFFFF").Alpha(0.42))
		}

		totalTicks := (len(speedGaugeTicks) - 1) * 4
		for i := 0; i <= totalTicks; i++ {
			frac := float64(i) / float64(totalTicks)
			deg := gaugeStartDeg + gaugeSweepDeg*frac
			rad := deg * math.Pi / 180.0
			isMajor := i%4 == 0
			lit := float32(frac) <= needleNorm+0.008 && needleNorm > 0.01

			rOut := outerR - 9.5
			rIn := rOut - 5.5
			strokeW := float32(1.1)
			if isMajor {
				rIn = rOut - 10.5
				strokeW = 1.9
			}
			col := p.TextMuted.Alpha(0.45)
			if isMajor {
				col = p.TextMuted.Alpha(0.75)
			}
			if lit {
				col = arcMid
				if isMajor {
					col = arcTo
				}
			}
			x0 := float32(cx + rIn*math.Cos(rad))
			y0 := float32(cy + rIn*math.Sin(rad))
			x1 := float32(cx + rOut*math.Cos(rad))
			y1 := float32(cy + rOut*math.Sin(rad))
			pt.Line(x0, y0, x1, y1, strokeW, col)
		}

		for i, tk := range speedGaugeTicks {
			frac := float64(i) / float64(len(speedGaugeTicks)-1)
			deg := gaugeStartDeg + gaugeSweepDeg*frac
			rad := deg * math.Pi / 180.0
			labelR := outerR + 17.5
			lx := float32(cx + labelR*math.Cos(rad))
			ly := float32(cy + labelR*math.Sin(rad))
			lit := float32(frac) <= needleNorm+0.01 && needleNorm > 0.01
			col := p.TextMuted
			if lit {
				col = p.Text
			}
			tl := pt.ShapeText(tk.label, style.FontSize(10), 60)
			pt.Text(tl, lx-tl.Width/2, ly-5.5, col)
		}

		needleDeg := gaugeStartDeg + gaugeSweepDeg*float64(needleNorm)
		nRad := needleDeg * math.Pi / 180.0
		perpRad := nRad + math.Pi/2

		tipR := outerR - 13.0
		tailR := -12.0
		halfBase := 3.2

		tipX := float32(cx + tipR*math.Cos(nRad))
		tipY := float32(cy + tipR*math.Sin(nRad))
		leftX := float32(cx + halfBase*math.Cos(perpRad))
		leftY := float32(cy + halfBase*math.Sin(perpRad))
		rightX := float32(cx - halfBase*math.Cos(perpRad))
		rightY := float32(cy - halfBase*math.Sin(perpRad))
		tailX := float32(cx + tailR*math.Cos(nRad))
		tailY := float32(cy + tailR*math.Sin(nRad))

		needleGlow := &ui.Path{}
		needleGlow.MoveTo(tipX, tipY)
		needleGlow.LineTo(leftX, leftY)
		needleGlow.LineTo(tailX, tailY)
		needleGlow.LineTo(rightX, rightY)
		needleGlow.Close()
		pt.StrokePath(needleGlow, 4, glowColor.Alpha(0.28))

		needleCol := arcTo
		if !running && displayMbps <= 0 {
			needleCol = p.Accent
		}
		pt.FillPath(needleGlow, needleCol)

		tipDot := &ui.Path{}
		tipDot.Circle(tipX, tipY, 2.4)
		pt.FillPath(tipDot, style.Hex("#FFFFFF").Alpha(0.92))

		hubOuter := &ui.Path{}
		hubOuter.Circle(float32(cx), float32(cy), 9.5)
		pt.FillPath(hubOuter, p.Card)
		pt.StrokePath(hubOuter, 2.2, needleCol)

		hubInner := &ui.Path{}
		hubInner.Circle(float32(cx), float32(cy), 3.6)
		pt.FillPath(hubInner, needleCol)
	})

	gaugeBox.Children(func() {
		ui.Column().Style(style.Align(style.Center), style.Gap(2)).Children(func() {
			RenderTinyTag(p, phaseTagBg, phaseTagFg, phaseTag)

			valStr := "0.0"
			if displayMbps >= 1000 {
				valStr = fmt.Sprintf("%.0f", displayMbps)
			} else if displayMbps > 0 {
				valStr = fmt.Sprintf("%.1f", displayMbps)
			}
			ui.Row().Style(style.Align(style.End), style.Gap(4)).Children(func() {
				ui.Text(valStr).Style(style.FontSize(p.FS(26)), style.FontWeight(style.Weight(p.MonoFW(700))), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true))
				ui.Text("Mbps").Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.Padding(0, 0, 4, 0), style.SingleLine(true))
			})

			subStr := i18n.T("t_speedtest_gauge_ready_hint")
			if displayMbps > 0 {
				subStr = fmt.Sprintf("%.1f MB/s", displayMbps/8.0)
			} else if running {
				subStr = i18n.T("t_speedtest_gauge_handshaking")
			}
			ui.Text(subStr).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true))

			ui.Box().Style(style.Height(3))
			if running {
				btn := ui.ButtonBase().Key("gauge-stop-btn").Style(style.Height(30), style.Padding(0, 20), style.Radius(99), style.Align(style.Center), style.Gap(6), style.Cursor(style.CursorPointer), style.Background(p.Danger), style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 10, Spread: 0, Color: p.Danger.Alpha(0.38)})).Label(i18n.T("t_speedtest_btn_stop"))

				btn.Children(func() {
					ui.Icon(IconStop).Style(style.Width(11), style.Height(11), style.TextColor(p.AccentText))
					ui.Text(i18n.T("t_speedtest_gauge_stop_cta")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.LetterSpacing(0.6), style.TextColor(p.AccentText), style.SingleLine(true))
				})
				if onCancel != nil {
					btn.OnClick(Action(onCancel))
				}
			} else {
				btn := ui.ButtonBase().Key("gauge-go-btn").Style(style.Height(30), style.Padding(0, 24), style.Radius(99), style.Align(style.Center), style.Gap(6), style.Cursor(style.CursorPointer), ui.GradientFill(ui.LinearGradient{
					Angle: 90,
					Oklab: true,
					From:  p.Accent,
					To:    p.Cyan,
				}), style.Shadow(style.BoxShadow{X: 0, Y: 3, Blur: 12, Spread: 0, Color: p.Accent.Alpha(0.35)})).Label(i18n.T("t_speedtest_gauge_go_cta"))

				btn.Children(func() {
					ui.Icon(IconBolt).Style(style.Width(12.5), style.Height(12.5), style.TextColor(p.AccentText))
					ui.Text(i18n.T("t_speedtest_gauge_go_cta")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.LetterSpacing(0.6), style.TextColor(p.AccentText), style.SingleLine(true))
				})
				if onStart != nil {
					btn.OnClick(Action(onStart))
				}
			}
		})
	})
}

// RenderSpeedAreaChart 使用原生 GPU Painter 绘制平滑霓虹渐变面积折线实时遥测曲线（区分下行青绿与上行星云紫）
func RenderSpeedAreaChart(p Palette, samples []SpeedSample, running bool) {
	const maxPoints = 40
	visible := samples
	if len(visible) > maxPoints {
		visible = visible[len(visible)-maxPoints:]
	}
	maxMbps := 20.0
	for _, s := range visible {
		if s.Mbps > maxMbps {
			maxMbps = s.Mbps
		}
	}
	niceMax := NiceChartMax(maxMbps)

	chart := ui.Box().Key("speed-area-chart").Style(style.Width(style.Fill), style.Height(120), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip))

	chart.Draw(func(pt *ui.Painter, r ui.Rect) {
		padL := float32(36)
		padR := float32(12)
		padT := float32(14)
		padB := float32(14)
		plotX := r.X + padL
		plotY := r.Y + padT
		plotW := r.W - padL - padR
		plotH := r.H - padT - padB
		if plotW <= 10 || plotH <= 10 {
			return
		}

		for step := 0; step <= 2; step++ {
			frac := float32(step) / 2.0
			gy := plotY + plotH*(1-frac)
			gridPath := &ui.Path{}
			gridPath.MoveTo(plotX, gy)
			gridPath.LineTo(plotX+plotW, gy)
			if step > 0 {
				gridPath.Dash(0, 3, 4)
			}
			pt.StrokePath(gridPath, 1, p.Border.Alpha(0.6))
			lbl := fmt.Sprintf("%.0f", niceMax*float64(frac))
			ll := pt.ShapeText(lbl, style.FontSize(9), 48)
			pt.Text(ll, plotX-ll.Width-6, gy-5, p.TextMuted.Alpha(0.85))
		}

		if len(visible) == 0 {
			return
		}

		type ptXY struct {
			x, y  float32
			phase SpeedPhase
		}
		pts := make([]ptXY, len(visible))
		denom := float32(max(1, len(visible)-1))
		for i, s := range visible {
			x := plotX + plotW*float32(i)/denom
			if len(visible) == 1 {
				x = plotX + plotW*0.5
			}
			ratio := float32(s.Mbps / niceMax)
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
			y := plotY + plotH*(1-ratio)
			pts[i] = ptXY{x: x, y: y, phase: s.Phase}
		}

		drawSegment := func(seg []ptXY, strokeCol style.Color) {
			if len(seg) < 2 {
				return
			}
			baseY := plotY + plotH
			area := &ui.Path{}
			line := &ui.Path{}
			line.Cap(ui.RoundCap)

			area.MoveTo(seg[0].x, baseY)
			area.LineTo(seg[0].x, seg[0].y)
			line.MoveTo(seg[0].x, seg[0].y)

			for i := 1; i < len(seg); i++ {
				prev := seg[i-1]
				cur := seg[i]
				midX := (prev.x + cur.x) / 2
				area.CubeTo(midX, prev.y, midX, cur.y, cur.x, cur.y)
				line.CubeTo(midX, prev.y, midX, cur.y, cur.x, cur.y)
			}
			area.LineTo(seg[len(seg)-1].x, baseY)
			area.Close()

			topAlpha := float32(0.28)
			if p.Dark {
				topAlpha = 0.36
			}
			pt.FillPathGradient(area, ui.LinearGradient{
				Angle: 180,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: strokeCol.Alpha(topAlpha), At: 0},
					{Color: strokeCol.Alpha(0.02), At: 1},
				},
			})
			pt.StrokePath(line, 6, strokeCol.Alpha(0.22))
			pt.StrokePath(line, 2.2, strokeCol)
		}

		segStart := 0
		curPhase := pts[0].phase
		for i := 1; i <= len(pts); i++ {
			if i == len(pts) || pts[i].phase != curPhase {
				seg := pts[segStart:i]
				col := style.Hex("#10B981")
				if curPhase == SpeedPhaseUpload {
					col = style.Hex("#A855F7")
				}
				drawSegment(seg, col)
				if i < len(pts) {
					splitX := (pts[i-1].x + pts[i].x) / 2
					divPath := &ui.Path{}
					divPath.MoveTo(splitX, plotY)
					divPath.LineTo(splitX, plotY+plotH)
					divPath.Dash(0, 3, 3)
					pt.StrokePath(divPath, 1.0, p.BorderStrong.Alpha(0.7))
					pt.Text(pt.ShapeText("↓ DL", style.FontSize(8.5), 40), plotX+4, plotY+2, style.Hex("#10B981").Alpha(0.82))
					pt.Text(pt.ShapeText("↑ UL", style.FontSize(8.5), 40), splitX+5, plotY+2, style.Hex("#A855F7").Alpha(0.85))
					segStart = i
					curPhase = pts[i].phase
				}
			}
		}

		last := pts[len(pts)-1]
		dotCol := style.Hex("#10B981")
		if last.phase == SpeedPhaseUpload {
			dotCol = style.Hex("#A855F7")
		}
		if running {
			pt.AnimationFrame()
			sec := float64(pt.Now().UnixMilli()%1000) / 1000.0
			halo := &ui.Path{}
			halo.Circle(last.x, last.y, float32(5+6*sec))
			pt.StrokePath(halo, 1.5, dotCol.Alpha(float32((1-sec)*0.65)))
		}
		outerDot := &ui.Path{}
		outerDot.Circle(last.x, last.y, 4.5)
		pt.FillPath(outerDot, dotCol.Alpha(0.32))
		innerDot := &ui.Path{}
		innerDot.Circle(last.x, last.y, 2.6)
		pt.FillPath(innerDot, dotCol)
	})

	if len(visible) == 0 {
		chart.Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Text(i18n.T("t_speedtest_chart_empty_hint")).
					Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
			})
		})
	}
}

// NiceChartMax 将最大值向上取整至整洁的刻度上限
func NiceChartMax(v float64) float64 {
	steps := []float64{20, 50, 100, 200, 300, 500, 800, 1000, 1500, 2000, 5000}
	for _, s := range steps {
		if v*1.12 <= s {
			return s
		}
	}
	return math.Ceil(v/500.0) * 500.0
}

// RenderCompactSpeedProgress 渲染驾驶舱底部紧凑渐变进度条
func RenderCompactSpeedProgress(p Palette, progress float32) {
	const trackW = float32(150)
	bar := ui.Box().Key("sp-cockpit-prog").Style(style.Width(trackW), style.Height(6), style.Radius(99), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Overflow(style.Clip), style.NoShrink(true))
	anim := Clamp01Float32(progress)
	bar.Children(func() {
		w := trackW * anim
		if w < 10 {
			w = 10
		}
		ui.Box().Style(style.Width(w), style.Height(style.Fill), style.Radius(99), ui.GradientFill(ui.LinearGradient{
			Angle: 90,
			Oklab: true,
			From:  p.Accent,
			To:    p.Cyan,
		}))
	})
}
