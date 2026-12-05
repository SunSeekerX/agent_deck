package appicon

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// RenderAppIconPNG 使用 4x 超采样绘制 AgentDeck 极简 Nexus 几何中枢应用图标
func RenderAppIconPNG(size int) []byte {
	return renderIconPNG(size, false)
}

// RenderDevAppIconPNG 使用 4x 超采样绘制带醒目 DEV 徽章角标的开发版应用图标
func RenderDevAppIconPNG(size int) []byte {
	return renderIconPNG(size, true)
}

func renderIconPNG(size int, devBadge bool) []byte {
	if size <= 0 {
		size = 256
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const ss = 4
	invSS := 1.0 / float64(ss)
	invSamples := 1.0 / float64(ss*ss)

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					u := ((float64(x)+(float64(sx)+0.5)*invSS)/float64(size))*2 - 1
					v := ((float64(y)+(float64(sy)+0.5)*invSS)/float64(size))*2 - 1
					r, g, b, a := sampleAppIcon(u, v)
					if devBadge {
						r, g, b, a = compositeDevBadge(u, v, r, g, b, a)
					}
					rSum += r * a
					gSum += g * a
					bSum += b * a
					aSum += a
				}
			}
			a := aSum * invSamples
			if a <= 1e-4 {
				continue
			}
			img.SetNRGBA(x, y, color.NRGBA{
				R: toByte(rSum * invSamples / a),
				G: toByte(gSum * invSamples / a),
				B: toByte(bSum * invSamples / a),
				A: toByte(a),
			})
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func sampleAppIcon(u, v float64) (r, g, b, a float64) {
	const half = 0.88
	const corner = 0.40
	dBox := sdRoundedBox(u, v, half, half, corner)
	if dBox > 0 {
		return 0, 0, 0, 0
	}

	gradT := clamp01((u*0.65 + v*0.85 + 1.32) / 2.64)
	r = lerp(13, 21, gradT) / 255.0
	g = lerp(22, 41, gradT) / 255.0
	b = lerp(42, 78, gradT) / 255.0
	a = 1.0

	coreDist := math.Hypot(u*0.95, v*0.95)
	if coreDist < 0.92 {
		halo := math.Pow(1-coreDist/0.92, 2.4) * 0.24
		r = lerp(r, 24.0/255.0, halo)
		g = lerp(g, 130.0/255.0, halo)
		b = lerp(b, 224.0/255.0, halo)
	}

	if dBox > -0.032 {
		rim := lerp(0.24, 0.08, clamp01((v+half)/(2*half)))
		r = lerp(r, 0.92, rim)
		g = lerp(g, 0.96, rim)
		b = lerp(b, 1.00, rim)
	}

	const armSpan = 0.43
	const barRadius = 0.115
	const weaveGap = 0.044

	dPrimary := sdSegment(u, v, -armSpan, -armSpan, armSpan, armSpan) - barRadius
	dCross := sdSegment(u, v, -armSpan, armSpan, armSpan, -armSpan) - barRadius

	if dCross < 0 && dPrimary >= 0 {
		if dPrimary < weaveGap {
			return r, g, b, a
		}
		shT := clamp01((dPrimary - weaveGap) / 0.18)
		smooth := shT * shT * (3 - 2*shT)
		shade := lerp(0.76, 1.0, smooth)

		if u-v > 0 {
			t := clamp01((u - v) / (2 * armSpan))
			cr := lerp(14, 56, t) / 255.0
			cg := lerp(165, 220, t) / 255.0
			cb := lerp(233, 250, t) / 255.0
			return cr * shade, cg * shade, cb * shade, a
		}
		t := clamp01((v - u) / (2 * armSpan))
		cr := lerp(59, 102, t) / 255.0
		cg := lerp(130, 172, t) / 255.0
		cb := lerp(246, 252, t) / 255.0
		return cr * shade, cg * shade, cb * shade, a
	}

	if dPrimary < 0 {
		t := clamp01((u + v + 2*armSpan) / (4 * armSpan))
		cr := lerp(252, 228, t) / 255.0
		cg := lerp(254, 240, t) / 255.0
		cb := lerp(255, 252, t) / 255.0
		return cr, cg, cb, a
	}

	return r, g, b, a
}

// compositeDevBadge 在图标底部叠加高对比度琥珀橙 DEV 标识带，便于任务栏与任务管理器一眼区分开发版
func compositeDevBadge(u, v, r, g, b, a float64) (float64, float64, float64, float64) {
	const (
		cx     = 0.0
		cy     = 0.56
		halfW  = 0.78
		halfH  = 0.29
		radius = 0.16
	)
	d := sdRoundedBox(u-cx, v-cy, halfW, halfH, radius)
	if d > 0.06 {
		return r, g, b, a
	}
	if d > 0 {
		if a > 0 {
			sh := (1.0 - d/0.06) * 0.36
			return r * (1 - sh), g * (1 - sh), b * (1 - sh), a
		}
		return r, g, b, a
	}

	gt := clamp01((u + halfW) / (2 * halfW))
	br := lerp(245, 234, gt) / 255.0
	bg := lerp(158, 88, gt) / 255.0
	bb := lerp(11, 12, gt) / 255.0

	if d > -0.035 {
		br = lerp(br, 1.0, 0.24)
		bg = lerp(bg, 0.96, 0.24)
		bb = lerp(bb, 0.85, 0.24)
	}

	if sampleDEVLetters(u-cx, v-cy) < 0 {
		return 0.07, 0.09, 0.14, 1.0
	}
	return br, bg, bb, 1.0
}

func sampleDEVLetters(x, y float64) float64 {
	const (
		h = 0.155
		t = 0.044
	)
	best := 1e9
	addSeg := func(ax, ay, bx, by float64) {
		d := sdSegment(x, y, ax, ay, bx, by) - t
		if d < best {
			best = d
		}
	}

	// 字母 D
	const dx = -0.47
	addSeg(dx, -h, dx, h)
	addSeg(dx, -h, dx+0.13, -h)
	addSeg(dx, h, dx+0.13, h)
	addSeg(dx+0.13, -h, dx+0.22, -h*0.48)
	addSeg(dx+0.22, -h*0.48, dx+0.22, h*0.48)
	addSeg(dx+0.22, h*0.48, dx+0.13, h)

	// 字母 E
	const ex = -0.10
	addSeg(ex, -h, ex, h)
	addSeg(ex, -h, ex+0.20, -h)
	addSeg(ex, 0, ex+0.16, 0)
	addSeg(ex, h, ex+0.20, h)

	// 字母 V
	const vx = 0.24
	addSeg(vx, -h, vx+0.115, h)
	addSeg(vx+0.23, -h, vx+0.115, h)

	return best
}

func sdRoundedBox(x, y, bx, by, r float64) float64 {
	qx := math.Abs(x) - bx + r
	qy := math.Abs(y) - by + r
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
}

func sdSegment(px, py, ax, ay, bx, by float64) float64 {
	pax, pay := px-ax, py-ay
	bax, bay := bx-ax, by-ay
	den := bax*bax + bay*bay
	h := 0.0
	if den > 0 {
		h = clamp01((pax*bax + pay*bay) / den)
	}
	return math.Hypot(pax-bax*h, pay-bay*h)
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func toByte(v float64) uint8 {
	v = clamp01(v)
	return uint8(math.Round(v * 255))
}
