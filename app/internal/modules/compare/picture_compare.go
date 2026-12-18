package compare

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// PictureStats summarizes pixel-level visual comparison metrics.
type PictureStats struct {
	LeftWidth       int     `json:"leftWidth"`
	LeftHeight      int     `json:"leftHeight"`
	RightWidth      int     `json:"rightWidth"`
	RightHeight     int     `json:"rightHeight"`
	CanvasWidth     int     `json:"canvasWidth"`
	CanvasHeight    int     `json:"canvasHeight"`
	TotalPixels     int     `json:"totalPixels"`
	ExactMatch      int     `json:"exactMatch"`
	WithinTolerance int     `json:"withinTolerance"`
	DiffPixels      int     `json:"diffPixels"`
	DiffPercent     float64 `json:"diffPercent"`
	MaxDelta        int     `json:"maxDelta"`
	PSNR            float64 `json:"psnr"` // dB; 999 for identical
	LeftFormat      string  `json:"leftFormat"`
	RightFormat     string  `json:"rightFormat"`
}

// PixelProbe describes the RGBA values at a single pixel coordinate (x, y).
type PixelProbe struct {
	X        int         `json:"x"`
	Y        int         `json:"y"`
	HasLeft  bool        `json:"hasLeft"`
	HasRight bool        `json:"hasRight"`
	Left     color.NRGBA `json:"left"`
	Right    color.NRGBA `json:"right"`
	Delta    int         `json:"delta"`
}

// PictureCompareResult carries normalized NRGBA images, rendered diff bitmap, and metrics.
type PictureCompareResult struct {
	LeftImg  *image.NRGBA `json:"-"`
	RightImg *image.NRGBA `json:"-"`
	DiffImg  *image.NRGBA `json:"-"`
	Stats    PictureStats `json:"stats"`
}

// DecodePictureBytes decodes PNG, JPEG, GIF, WebP, BMP, or TIFF bytes into normalized *image.NRGBA.
func DecodePictureBytes(raw []byte) (*image.NRGBA, string, error) {
	if len(raw) == 0 {
		return nil, "", fmt.Errorf("empty image data")
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	return toNRGBA(img), format, nil
}

func toNRGBA(src image.Image) *image.NRGBA {
	if n, ok := src.(*image.NRGBA); ok && n.Rect.Min.X == 0 && n.Rect.Min.Y == 0 {
		return n
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.Set(x, y, color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)))
		}
	}
	return dst
}

// TransformPicture applies 90-degree rotation (0/90/180/270) and optional horizontal flip.
func TransformPicture(src *image.NRGBA, rotDeg int, flipH bool) *image.NRGBA {
	if src == nil {
		return nil
	}
	rot := ((rotDeg % 360) + 360) % 360
	if rot == 0 && !flipH {
		return src
	}
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := sw, sh
	if rot == 90 || rot == 270 {
		dw, dh = sh, sw
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			sx := x
			if flipH {
				sx = sw - 1 - x
			}
			var dx, dy int
			switch rot {
			case 90:
				dx, dy = sh-1-y, sx
			case 180:
				dx, dy = sw-1-sx, sh-1-y
			case 270:
				dx, dy = y, sw-1-sx
			default:
				dx, dy = sx, y
			}
			offS := y*src.Stride + x*4
			offD := dy*dst.Stride + dx*4
			copy(dst.Pix[offD:offD+4], src.Pix[offS:offS+4])
		}
	}
	return dst
}

// ComparePictures renders the Beyond Compare Picture Compare visualization (Tolerance / Mismatch Range / Blend / Swipe)
// and computes exact pixel similarity metrics (Diff %, Max Delta, PSNR).
func ComparePictures(leftRaw, rightRaw *image.NRGBA, leftFmt, rightFmt string, cfg PictureRuleConfig) *PictureCompareResult {
	left := TransformPicture(leftRaw, cfg.RotateLeft, cfg.FlipLeftH)
	right := TransformPicture(rightRaw, cfg.RotateRight, cfg.FlipRightH)

	var lw, lh, rw, rh int
	if left != nil {
		lw, lh = left.Rect.Dx(), left.Rect.Dy()
	}
	if right != nil {
		rw, rh = right.Rect.Dx(), right.Rect.Dy()
	}
	ox, oy := min(0, cfg.OffsetX), min(0, cfg.OffsetY)
	cw := max(lw, rw+cfg.OffsetX) - ox
	ch := max(lh, rh+cfg.OffsetY) - oy
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}

	diffImg := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	tol := clampInt(cfg.Tolerance, 0, 255)
	blend := cfg.BlendRatio
	if blend < 0 {
		blend = 0
	}
	if blend > 1 {
		blend = 1
	}
	swipe := cfg.SwipePosition
	if swipe < 0 {
		swipe = 0
	}
	if swipe > 1 {
		swipe = 1
	}
	swipeCutX := int(float32(cw) * swipe)
	swipeCutY := int(float32(ch) * swipe)

	var exactMatch, withinTol, diffCount, maxDelta int
	var sumSqErr float64
	total := cw * ch

	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			var lc, rc color.NRGBA
			lx, ly := x+ox, y+oy
			hasL := left != nil && lx >= 0 && ly >= 0 && lx < lw && ly < lh
			if hasL {
				off := ly*left.Stride + lx*4
				lc = color.NRGBA{left.Pix[off], left.Pix[off+1], left.Pix[off+2], left.Pix[off+3]}
			}
			rx, ry := lx-cfg.OffsetX, ly-cfg.OffsetY
			hasR := right != nil && rx >= 0 && rx < rw && ry >= 0 && ry < rh
			if hasR {
				off := ry*right.Stride + rx*4
				rc = color.NRGBA{right.Pix[off], right.Pix[off+1], right.Pix[off+2], right.Pix[off+3]}
			}

			if !hasL && !hasR {
				total--
				continue
			}
			var d int
			if hasL && hasR {
				dr := absInt(int(lc.R) - int(rc.R))
				dg := absInt(int(lc.G) - int(rc.G))
				db := absInt(int(lc.B) - int(rc.B))
				da := 0
				if !cfg.IgnoreAlpha {
					da = absInt(int(lc.A) - int(rc.A))
				}
				d = max(max(dr, dg), max(db, da))
				sumSqErr += float64(dr*dr+dg*dg+db*db) / 3.0
			} else if hasL || hasR {
				d = 255
				sumSqErr += 255.0 * 255.0
			}

			if d > maxDelta {
				maxDelta = d
			}
			switch {
			case d == 0:
				exactMatch++
			case d <= tol:
				withinTol++
			default:
				diffCount++
			}

			var out color.NRGBA
			switch cfg.Mode {
			case PicModeBlend:
				out = blendNRGBA(lc, hasL, rc, hasR, blend, cfg.Checkerboard, x, y)
			case PicModeSwipe:
				useLeft := x < swipeCutX
				if cfg.SwipeVertical {
					useLeft = y < swipeCutY
				}
				if useLeft {
					out = compositeOnBg(lc, hasL, cfg.Checkerboard, x, y)
				} else {
					out = compositeOnBg(rc, hasR, cfg.Checkerboard, x, y)
				}
				// Crisp 1px divider line along the swipe curtain.
				if (!cfg.SwipeVertical && x == swipeCutX) || (cfg.SwipeVertical && y == swipeCutY) {
					out = color.NRGBA{56, 189, 248, 255}
				}
			case PicModeMismatch:
				if d == 0 {
					gray := grayscaleByte(lc, hasL)
					v := uint8(24 + int(gray)/3)
					out = color.NRGBA{v, v, v, 255}
				} else {
					out = heatmapColor(d)
				}
			default: // PicModeTolerance (classic Beyond Compare: gray=same, blue=within tolerance, red=mismatch)
				switch {
				case d == 0:
					gray := grayscaleByte(lc, hasL)
					v := uint8(190 + int(gray)/4)
					out = color.NRGBA{v, v, v, 255}
				case d <= tol:
					out = color.NRGBA{59, 130, 246, 255}
				default:
					out = color.NRGBA{239, 68, 68, 255}
				}
			}

			offD := y*diffImg.Stride + x*4
			diffImg.Pix[offD] = out.R
			diffImg.Pix[offD+1] = out.G
			diffImg.Pix[offD+2] = out.B
			diffImg.Pix[offD+3] = out.A
		}
	}

	psnr := 999.0
	if total > 0 && sumSqErr > 0 {
		mse := sumSqErr / float64(total)
		psnr = 10.0 * math.Log10((255.0*255.0)/mse)
	}
	diffPct := 0.0
	if total > 0 {
		diffPct = float64(diffCount) * 100.0 / float64(total)
	}

	return &PictureCompareResult{
		LeftImg:  left,
		RightImg: right,
		DiffImg:  diffImg,
		Stats: PictureStats{
			LeftWidth:       lw,
			LeftHeight:      lh,
			RightWidth:      rw,
			RightHeight:     rh,
			CanvasWidth:     cw,
			CanvasHeight:    ch,
			TotalPixels:     total,
			ExactMatch:      exactMatch,
			WithinTolerance: withinTol,
			DiffPixels:      diffCount,
			DiffPercent:     diffPct,
			MaxDelta:        maxDelta,
			PSNR:            psnr,
			LeftFormat:      leftFmt,
			RightFormat:     rightFmt,
		},
	}
}

// ProbePicturePixel inspects left/right RGBA and channel delta at (x, y).
func ProbePicturePixel(res *PictureCompareResult, x, y int, cfg PictureRuleConfig) PixelProbe {
	pr := PixelProbe{X: x, Y: y}
	if res == nil || x < 0 || y < 0 {
		return pr
	}
	x += min(0, cfg.OffsetX)
	y += min(0, cfg.OffsetY)
	if res.LeftImg != nil && x >= 0 && y >= 0 && x < res.LeftImg.Rect.Dx() && y < res.LeftImg.Rect.Dy() {
		off := y*res.LeftImg.Stride + x*4
		pr.HasLeft = true
		pr.Left = color.NRGBA{res.LeftImg.Pix[off], res.LeftImg.Pix[off+1], res.LeftImg.Pix[off+2], res.LeftImg.Pix[off+3]}
	}
	rx, ry := x-cfg.OffsetX, y-cfg.OffsetY
	if res.RightImg != nil && rx >= 0 && rx < res.RightImg.Rect.Dx() && ry >= 0 && ry < res.RightImg.Rect.Dy() {
		off := ry*res.RightImg.Stride + rx*4
		pr.HasRight = true
		pr.Right = color.NRGBA{res.RightImg.Pix[off], res.RightImg.Pix[off+1], res.RightImg.Pix[off+2], res.RightImg.Pix[off+3]}
	}
	if pr.HasLeft && pr.HasRight {
		dr := absInt(int(pr.Left.R) - int(pr.Right.R))
		dg := absInt(int(pr.Left.G) - int(pr.Right.G))
		db := absInt(int(pr.Left.B) - int(pr.Right.B))
		da := 0
		if !cfg.IgnoreAlpha {
			da = absInt(int(pr.Left.A) - int(pr.Right.A))
		}
		pr.Delta = max(max(dr, dg), max(db, da))
	} else if pr.HasLeft || pr.HasRight {
		pr.Delta = 255
	}
	return pr
}

// EncodeDiffPNG encodes the rendered diff visualization as PNG bytes.
func EncodeDiffPNG(img image.Image) ([]byte, error) {
	if img == nil {
		return nil, fmt.Errorf("nil image")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// AutoAlignPictureOffset searches offsets within [-maxShift, +maxShift] on a downsampled grid to minimize pixel MAD.
func AutoAlignPictureOffset(leftRaw, rightRaw *image.NRGBA, maxShift int) (bestX, bestY int) {
	if leftRaw == nil || rightRaw == nil {
		return 0, 0
	}
	if maxShift <= 0 {
		maxShift = 16
	}
	lw, lh := leftRaw.Rect.Dx(), leftRaw.Rect.Dy()
	rw, rh := rightRaw.Rect.Dx(), rightRaw.Rect.Dy()
	if lw == 0 || lh == 0 || rw == 0 || rh == 0 {
		return 0, 0
	}
	step := max(1, max(lw, lh)/96)
	bestScore := math.MaxFloat64
	for dy := -maxShift; dy <= maxShift; dy++ {
		for dx := -maxShift; dx <= maxShift; dx++ {
			var errSum int64
			var samples int64
			for y := 0; y < lh; y += step {
				ry := y - dy
				if ry < 0 || ry >= rh {
					continue
				}
				for x := 0; x < lw; x += step {
					rx := x - dx
					if rx < 0 || rx >= rw {
						continue
					}
					lo := y*leftRaw.Stride + x*4
					ro := ry*rightRaw.Stride + rx*4
					errSum += int64(absInt(int(leftRaw.Pix[lo])-int(rightRaw.Pix[ro])) +
						absInt(int(leftRaw.Pix[lo+1])-int(rightRaw.Pix[ro+1])) +
						absInt(int(leftRaw.Pix[lo+2])-int(rightRaw.Pix[ro+2])))
					samples++
				}
			}
			if samples == 0 {
				continue
			}
			score := float64(errSum) / float64(samples)
			if score < bestScore || score == bestScore && absInt(dx)+absInt(dy) < absInt(bestX)+absInt(bestY) {
				bestScore = score
				bestX, bestY = dx, dy
			}
		}
	}
	return bestX, bestY
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func grayscaleByte(c color.NRGBA, ok bool) uint8 {
	if !ok {
		return 128
	}
	return uint8((299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000)
}

func heatmapColor(delta int) color.NRGBA {
	t := float64(clampInt(delta, 1, 255)) / 255.0
	// Blue -> Cyan -> Yellow -> Red gradient for fine visual mismatch inspection.
	switch {
	case t < 0.33:
		u := t / 0.33
		return color.NRGBA{0, uint8(120 + 135*u), 255, 255}
	case t < 0.66:
		u := (t - 0.33) / 0.33
		return color.NRGBA{uint8(255 * u), 255, uint8(255 * (1 - u)), 255}
	default:
		u := (t - 0.66) / 0.34
		return color.NRGBA{255, uint8(255 * (1 - u)), 0, 255}
	}
}

func checkerColor(x, y int) color.NRGBA {
	if ((x/8)+(y/8))%2 == 0 {
		return color.NRGBA{215, 220, 228, 255}
	}
	return color.NRGBA{180, 186, 196, 255}
}

func compositeOnBg(c color.NRGBA, ok, checker bool, x, y int) color.NRGBA {
	bg := color.NRGBA{24, 28, 36, 255}
	if checker {
		bg = checkerColor(x, y)
	}
	if !ok {
		return bg
	}
	a := float32(c.A) / 255.0
	return color.NRGBA{
		R: uint8(float32(c.R)*a + float32(bg.R)*(1-a)),
		G: uint8(float32(c.G)*a + float32(bg.G)*(1-a)),
		B: uint8(float32(c.B)*a + float32(bg.B)*(1-a)),
		A: 255,
	}
}

func blendNRGBA(lc color.NRGBA, hasL bool, rc color.NRGBA, hasR bool, ratio float32, checker bool, x, y int) color.NRGBA {
	c1 := compositeOnBg(lc, hasL, checker, x, y)
	c2 := compositeOnBg(rc, hasR, checker, x, y)
	return color.NRGBA{
		R: uint8(float32(c1.R)*(1-ratio) + float32(c2.R)*ratio),
		G: uint8(float32(c1.G)*(1-ratio) + float32(c2.G)*ratio),
		B: uint8(float32(c1.B)*(1-ratio) + float32(c2.B)*ratio),
		A: 255,
	}
}
