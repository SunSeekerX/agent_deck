package codews

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"golang.org/x/image/webp"
)

const (
	maxPreviewImagePixels    = 64_000_000 // 8000x8000 single-image safety ceiling
	maxPreviewImageDim       = 16384
	maxPreviewICOFrames      = 64         // distinct frame cap per ICO/CUR container
	maxPreviewICOTotalPixels = 16_000_000 // 16 MP cumulative pixel ceiling across all ICO/CUR frames
	maxPreviewICOTotalBytes  = 32 << 20   // 32 MiB cumulative retained frame payload ceiling
)

// ErrImageDimensionsExceeded reports that an image exceeds the safe single-side or total-pixel ceiling.
var ErrImageDimensionsExceeded = errors.New("image dimensions exceed safety limit")

var rasterPreviewExts = map[string]bool{
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".gif":  true,
	".webp": true,
	".bmp":  true,
	".ico":  true,
	".cur":  true,
	".tif":  true,
	".tiff": true,
	".tga":  true,
	".ppm":  true,
	".pgm":  true,
	".pbm":  true,
	".qoi":  true,
}

// IsRasterImageExt reports whether path has a raster image extension supported by the native previewer.
func IsRasterImageExt(path string) bool {
	return rasterPreviewExts[strings.ToLower(filepath.Ext(path))]
}

// PreviewImageFrame holds a single decoded frame (or icon size entry) ready for GPU texture upload.
type PreviewImageFrame struct {
	Width        int
	Height       int
	BitsPerPixel int
	Format       string // "PNG", "DIB", "JPEG", "WEBP", "BMP", "TIFF", "GIF", "TGA", "QOI", "PPM"...
	HotspotX     int
	HotspotY     int
	PNGBytes     []byte // PNG (or JPEG for native passthrough) bytes accepted by ui.DecodeImage
}

// DecodedImagePreview stores decoded image metadata and one or more frames (e.g. multi-size .ico/.cur).
type DecodedImagePreview struct {
	Format   string
	Width    int
	Height   int
	IsCursor bool
	Frames   []PreviewImageFrame
}

// DecodeImagePreview decodes standard, x/image, multi-frame ICO/CUR, TGA, Netpbm, and QOI raster images.
func DecodeImagePreview(path string, raw []byte) (DecodedImagePreview, error) {
	if len(raw) == 0 {
		return DecodedImagePreview{}, errors.New("empty image file")
	}
	ext := strings.ToLower(filepath.Ext(path))

	// 1. Multi-frame ICO / CUR container (also detect by magic header).
	if ext == ".ico" || ext == ".cur" || isICOCURHeader(raw) {
		prev, err := decodeICOCURPreview(raw, ext == ".cur")
		if err == nil && len(prev.Frames) > 0 {
			return prev, nil
		}
		if errors.Is(err, ErrImageDimensionsExceeded) {
			return DecodedImagePreview{}, err
		}
	}

	// 2. Fast passthrough for native PNG / JPEG (no unnecessary re-encode).
	if bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return DecodedImagePreview{}, err
		}
		if err := validateImageDim(cfg.Width, cfg.Height); err != nil {
			return DecodedImagePreview{}, err
		}
		return DecodedImagePreview{
			Format: "PNG",
			Width:  cfg.Width,
			Height: cfg.Height,
			Frames: []PreviewImageFrame{{Width: cfg.Width, Height: cfg.Height, Format: "PNG", PNGBytes: raw}},
		}, nil
	}
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return DecodedImagePreview{}, err
		}
		if err := validateImageDim(cfg.Width, cfg.Height); err != nil {
			return DecodedImagePreview{}, err
		}
		return DecodedImagePreview{
			Format: "JPEG",
			Width:  cfg.Width,
			Height: cfg.Height,
			Frames: []PreviewImageFrame{{Width: cfg.Width, Height: cfg.Height, Format: "JPEG", PNGBytes: raw}},
		}, nil
	}

	// 3. Decode all other formats to image.Image, then encode to fast lossless PNG for GPU rendering.
	var (
		img image.Image
		fmtName string
		err error
	)
	switch {
	case len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP":
		if cfg, cerr := webp.DecodeConfig(bytes.NewReader(raw)); cerr == nil {
			if verr := validateImageDim(cfg.Width, cfg.Height); verr != nil {
				return DecodedImagePreview{}, verr
			}
		}
		img, err = webp.Decode(bytes.NewReader(raw))
		fmtName = "WEBP"
	case ext == ".bmp" || (len(raw) >= 2 && raw[0] == 'B' && raw[1] == 'M'):
		if cfg, cerr := bmp.DecodeConfig(bytes.NewReader(raw)); cerr == nil {
			if verr := validateImageDim(cfg.Width, cfg.Height); verr != nil {
				return DecodedImagePreview{}, verr
			}
		}
		img, err = bmp.Decode(bytes.NewReader(raw))
		fmtName = "BMP"
	case ext == ".tif" || ext == ".tiff" || isTIFFHeader(raw):
		if cfg, cerr := tiff.DecodeConfig(bytes.NewReader(raw)); cerr == nil {
			if verr := validateImageDim(cfg.Width, cfg.Height); verr != nil {
				return DecodedImagePreview{}, verr
			}
		}
		img, err = tiff.Decode(bytes.NewReader(raw))
		fmtName = "TIFF"
	case ext == ".qoi" || (len(raw) >= 14 && string(raw[0:4]) == "qoif"):
		img, err = decodeQOI(raw)
		fmtName = "QOI"
	case ext == ".ppm" || ext == ".pgm" || ext == ".pbm":
		img, fmtName, err = decodeNetpbm(raw)
	case ext == ".tga":
		img, err = decodeTGA(raw)
		fmtName = "TGA"
	default:
		var stdFmt string
		if cfg, _, cerr := image.DecodeConfig(bytes.NewReader(raw)); cerr == nil {
			if verr := validateImageDim(cfg.Width, cfg.Height); verr != nil {
				return DecodedImagePreview{}, verr
			}
		}
		img, stdFmt, err = image.Decode(bytes.NewReader(raw))
		fmtName = strings.ToUpper(stdFmt)
	}
	if err != nil {
		return DecodedImagePreview{}, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if err := validateImageDim(w, h); err != nil {
		return DecodedImagePreview{}, err
	}
	pngBytes, err := encodeFastPNG(img)
	if err != nil {
		return DecodedImagePreview{}, err
	}
	if fmtName == "" {
		fmtName = strings.ToUpper(strings.TrimPrefix(ext, "."))
	}
	return DecodedImagePreview{
		Format: fmtName,
		Width:  w,
		Height: h,
		Frames: []PreviewImageFrame{{Width: w, Height: h, Format: fmtName, PNGBytes: pngBytes}},
	}, nil
}

func validateImageDim(w, h int) error {
	if w <= 0 || h <= 0 || w > maxPreviewImageDim || h > maxPreviewImageDim || int64(w)*int64(h) > maxPreviewImagePixels {
		return fmt.Errorf("%w: %dx%d", ErrImageDimensionsExceeded, w, h)
	}
	return nil
}

func encodeFastPNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isICOCURHeader(data []byte) bool {
	if len(data) < 22 {
		return false
	}
	res := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	cnt := binary.LittleEndian.Uint16(data[4:6])
	return res == 0 && (typ == 1 || typ == 2) && cnt > 0 && cnt <= 256
}

func isTIFFHeader(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	return (data[0] == 'I' && data[1] == 'I' && data[2] == 42 && data[3] == 0) ||
		(data[0] == 'M' && data[1] == 'M' && data[2] == 0 && data[3] == 42)
}

func decodeICOCURPreview(data []byte, preferCur bool) (DecodedImagePreview, error) {
	if len(data) < 6 {
		return DecodedImagePreview{}, errors.New("truncated ICO header")
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || (typ != 1 && typ != 2) || count <= 0 || count > 256 || len(data) < 6+count*16 {
		return DecodedImagePreview{}, errors.New("invalid ICO/CUR directory")
	}
	isCur := typ == 2 || preferCur
	frames := make([]PreviewImageFrame, 0, min(count, maxPreviewICOFrames))
	seenSpan := make(map[[2]int]bool, count)
	var (
		dimErr      error
		totalPixels int64
		totalBytes  int64
	)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		ew := int(data[off])
		eh := int(data[off+1])
		if ew == 0 {
			ew = 256
		}
		if eh == 0 {
			eh = 256
		}
		planesOrHotX := int(binary.LittleEndian.Uint16(data[off+4 : off+6]))
		bppOrHotY := int(binary.LittleEndian.Uint16(data[off+6 : off+8]))
		size := int(binary.LittleEndian.Uint32(data[off+8 : off+12]))
		start := int(binary.LittleEndian.Uint32(data[off+12 : off+16]))
		if start < 0 || size <= 0 || start+size > len(data) {
			continue
		}
		spanKey := [2]int{start, size}
		if seenSpan[spanKey] {
			continue
		}
		seenSpan[spanKey] = true
		if len(frames) >= maxPreviewICOFrames {
			return DecodedImagePreview{}, fmt.Errorf("%w: ICO frame count exceeds %d", ErrImageDimensionsExceeded, maxPreviewICOFrames)
		}
		chunk := data[start : start+size]
		var fr PreviewImageFrame
		if isCur {
			fr.HotspotX = planesOrHotX
			fr.HotspotY = bppOrHotY
		} else {
			fr.BitsPerPixel = bppOrHotY
		}
		if len(chunk) >= 8 && bytes.Equal(chunk[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			cfg, cerr := png.DecodeConfig(bytes.NewReader(chunk))
			if cerr != nil {
				continue
			}
			if verr := validateImageDim(cfg.Width, cfg.Height); verr != nil {
				dimErr = verr
				continue
			}
			totalPixels += int64(cfg.Width) * int64(cfg.Height)
			if totalPixels > maxPreviewICOTotalPixels {
				return DecodedImagePreview{}, fmt.Errorf("%w: cumulative ICO pixels %d exceed limit", ErrImageDimensionsExceeded, totalPixels)
			}
			fr.Width = cfg.Width
			fr.Height = cfg.Height
			if fr.BitsPerPixel == 0 {
				fr.BitsPerPixel = 32
			}
			fr.Format = "PNG"
			fr.PNGBytes = chunk
		} else {
			img, bpp, derr := decodeICODIB(chunk, ew, eh)
			if derr != nil || img == nil {
				continue
			}
			fw, fh := img.Bounds().Dx(), img.Bounds().Dy()
			totalPixels += int64(fw) * int64(fh)
			if totalPixels > maxPreviewICOTotalPixels {
				return DecodedImagePreview{}, fmt.Errorf("%w: cumulative ICO pixels %d exceed limit", ErrImageDimensionsExceeded, totalPixels)
			}
			pngBytes, perr := encodeFastPNG(img)
			if perr != nil {
				continue
			}
			fr.Width = fw
			fr.Height = fh
			fr.BitsPerPixel = bpp
			fr.Format = "BMP"
			fr.PNGBytes = pngBytes
		}
		totalBytes += int64(len(fr.PNGBytes))
		if totalBytes > maxPreviewICOTotalBytes {
			return DecodedImagePreview{}, fmt.Errorf("%w: cumulative ICO bytes %d exceed limit", ErrImageDimensionsExceeded, totalBytes)
		}
		frames = append(frames, fr)
	}
	if len(frames) == 0 {
		if dimErr != nil {
			return DecodedImagePreview{}, dimErr
		}
		return DecodedImagePreview{}, errors.New("no readable icon frames in ICO/CUR")
	}
	sort.SliceStable(frames, func(i, j int) bool {
		ai := frames[i].Width * frames[i].Height
		aj := frames[j].Width * frames[j].Height
		if ai != aj {
			return ai > aj
		}
		return frames[i].BitsPerPixel > frames[j].BitsPerPixel
	})
	fmtName := "ICO"
	if isCur {
		fmtName = "CUR"
	}
	return DecodedImagePreview{
		Format:   fmtName,
		Width:    frames[0].Width,
		Height:   frames[0].Height,
		IsCursor: isCur,
		Frames:   frames,
	}, nil
}

// decodeICODIB decodes 32/24/8/4/1-bit Windows ICON DIB bitmaps with AND transparency mask.
func decodeICODIB(chunk []byte, fallbackW, fallbackH int) (image.Image, int, error) {
	if len(chunk) < 40 {
		return nil, 0, errors.New("truncated DIB header")
	}
	hdrSize := int(binary.LittleEndian.Uint32(chunk[0:4]))
	if hdrSize < 40 || hdrSize > len(chunk) {
		return nil, 0, errors.New("invalid DIB header size")
	}
	w := int(int32(binary.LittleEndian.Uint32(chunk[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(chunk[8:12])))
	bpp := int(binary.LittleEndian.Uint16(chunk[14:16]))
	comp := binary.LittleEndian.Uint32(chunk[16:20])
	clrUsed := int(binary.LittleEndian.Uint32(chunk[32:36]))
	if comp != 0 {
		return nil, 0, fmt.Errorf("unsupported DIB compression %d", comp)
	}
	topDown := false
	if rawH < 0 {
		topDown = true
		rawH = -rawH
	}
	h := rawH / 2
	if w <= 0 {
		w = fallbackW
	}
	if h <= 0 {
		h = fallbackH
	}
	if w <= 0 || h <= 0 || w > 1024 || h > 1024 {
		return nil, 0, errors.New("invalid DIB dimensions")
	}

	var palette []color.NRGBA
	palOffset := hdrSize
	if bpp <= 8 {
		nColors := clrUsed
		if nColors <= 0 || nColors > (1<<uint(bpp)) {
			nColors = 1 << uint(bpp)
		}
		if palOffset+nColors*4 > len(chunk) {
			return nil, 0, errors.New("truncated DIB palette")
		}
		palette = make([]color.NRGBA, nColors)
		for i := 0; i < nColors; i++ {
			po := palOffset + i*4
			palette[i] = color.NRGBA{R: chunk[po+2], G: chunk[po+1], B: chunk[po], A: 255}
		}
		palOffset += nColors * 4
	}

	rowStride := ((w*bpp + 31) / 32) * 4
	xorSize := rowStride * h
	if palOffset+xorSize > len(chunk) {
		return nil, 0, errors.New("truncated DIB pixel data")
	}
	xorBuf := chunk[palOffset : palOffset+xorSize]
	maskStride := ((w + 31) / 32) * 4
	var maskBuf []byte
	if palOffset+xorSize+maskStride*h <= len(chunk) {
		maskBuf = chunk[palOffset+xorSize : palOffset+xorSize+maskStride*h]
	}

	hasAlpha := false
	if bpp == 32 {
		for y := 0; y < h && !hasAlpha; y++ {
			row := xorBuf[y*rowStride:]
			for x := 0; x < w; x++ {
				if row[x*4+3] != 0 {
					hasAlpha = true
					break
				}
			}
		}
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		srcY := h - 1 - y
		if topDown {
			srcY = y
		}
		row := xorBuf[srcY*rowStride:]
		for x := 0; x < w; x++ {
			var px color.NRGBA
			switch bpp {
			case 32:
				off := x * 4
				a := uint8(255)
				if hasAlpha {
					a = row[off+3]
				}
				px = color.NRGBA{R: row[off+2], G: row[off+1], B: row[off], A: a}
			case 24:
				off := x * 3
				px = color.NRGBA{R: row[off+2], G: row[off+1], B: row[off], A: 255}
			case 8:
				idx := int(row[x])
				if idx < len(palette) {
					px = palette[idx]
				}
			case 4:
				b := row[x/2]
				var idx int
				if x%2 == 0 {
					idx = int(b >> 4)
				} else {
					idx = int(b & 0x0F)
				}
				if idx < len(palette) {
					px = palette[idx]
				}
			case 1:
				idx := int((row[x/8] >> (7 - uint(x%8))) & 1)
				if idx < len(palette) {
					px = palette[idx]
				}
			default:
				return nil, 0, fmt.Errorf("unsupported DIB bpp %d", bpp)
			}
			if (bpp != 32 || !hasAlpha) && len(maskBuf) > 0 {
				if (maskBuf[srcY*maskStride+x/8]>>(7-uint(x%8)))&1 == 1 {
					px.A = 0
				}
			}
			out.SetNRGBA(x, y, px)
		}
	}
	return out, bpp, nil
}

// decodeTGA decodes uncompressed and RLE 24/32-bit truecolor and 8-bit grayscale TGA images.
func decodeTGA(data []byte) (image.Image, error) {
	if len(data) < 18 {
		return nil, errors.New("truncated TGA header")
	}
	idLen := int(data[0])
	colorMapType := data[1]
	imgType := data[2]
	cmLen := int(binary.LittleEndian.Uint16(data[5:7]))
	cmEntryBits := int(data[7])
	w := int(binary.LittleEndian.Uint16(data[12:14]))
	h := int(binary.LittleEndian.Uint16(data[14:16]))
	bpp := int(data[16])
	desc := data[17]
	if err := validateImageDim(w, h); err != nil {
		return nil, err
	}
	if colorMapType != 0 && imgType != 2 && imgType != 3 && imgType != 10 && imgType != 11 {
		return nil, fmt.Errorf("unsupported TGA type %d", imgType)
	}
	if imgType != 2 && imgType != 3 && imgType != 10 && imgType != 11 {
		return nil, fmt.Errorf("unsupported TGA type %d", imgType)
	}
	bytesPP := bpp / 8
	if bytesPP != 1 && bytesPP != 3 && bytesPP != 4 {
		return nil, fmt.Errorf("unsupported TGA depth %d", bpp)
	}
	pos := 18 + idLen + cmLen*((cmEntryBits+7)/8)
	if pos > len(data) {
		return nil, errors.New("truncated TGA pixel offset")
	}
	totalPixels := w * h
	pixels := make([]color.NRGBA, totalPixels)
	readPixel := func() (color.NRGBA, error) {
		if pos+bytesPP > len(data) {
			return color.NRGBA{}, io.ErrUnexpectedEOF
		}
		var c color.NRGBA
		switch bytesPP {
		case 1:
			v := data[pos]
			c = color.NRGBA{R: v, G: v, B: v, A: 255}
		case 3:
			c = color.NRGBA{R: data[pos+2], G: data[pos+1], B: data[pos], A: 255}
		case 4:
			c = color.NRGBA{R: data[pos+2], G: data[pos+1], B: data[pos], A: data[pos+3]}
		}
		pos += bytesPP
		return c, nil
	}
	if imgType == 2 || imgType == 3 {
		for i := 0; i < totalPixels; i++ {
			c, err := readPixel()
			if err != nil {
				return nil, err
			}
			pixels[i] = c
		}
	} else {
		for i := 0; i < totalPixels; {
			if pos >= len(data) {
				return nil, io.ErrUnexpectedEOF
			}
			hdr := data[pos]
			pos++
			runLen := int(hdr&0x7F) + 1
			if hdr&0x80 != 0 {
				c, err := readPixel()
				if err != nil {
					return nil, err
				}
				for k := 0; k < runLen && i < totalPixels; k++ {
					pixels[i] = c
					i++
				}
			} else {
				for k := 0; k < runLen && i < totalPixels; k++ {
					c, err := readPixel()
					if err != nil {
						return nil, err
					}
					pixels[i] = c
					i++
				}
			}
		}
	}
	topOrigin := (desc & 0x20) != 0
	rightOrigin := (desc & 0x10) != 0
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		dy := h - 1 - y
		if topOrigin {
			dy = y
		}
		for x := 0; x < w; x++ {
			dx := x
			if rightOrigin {
				dx = w - 1 - x
			}
			out.SetNRGBA(dx, dy, pixels[y*w+x])
		}
	}
	return out, nil
}

// decodeQOI decodes Quite OK Image (.qoi) format per the QOI 1.0 specification.
func decodeQOI(data []byte) (image.Image, error) {
	if len(data) < 22 || string(data[0:4]) != "qoif" {
		return nil, errors.New("invalid QOI header")
	}
	w := int(binary.BigEndian.Uint32(data[4:8]))
	h := int(binary.BigEndian.Uint32(data[8:12]))
	if err := validateImageDim(w, h); err != nil {
		return nil, err
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	var index [64]color.NRGBA
	px := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	pos := 14
	end := len(data) - 8
	run := 0
	for i := 0; i < w*h; i++ {
		if run > 0 {
			run--
		} else if pos < end {
			b1 := data[pos]
			pos++
			if b1 == 0xFE && pos+3 <= len(data) {
				px.R, px.G, px.B = data[pos], data[pos+1], data[pos+2]
				pos += 3
			} else if b1 == 0xFF && pos+4 <= len(data) {
				px.R, px.G, px.B, px.A = data[pos], data[pos+1], data[pos+2], data[pos+3]
				pos += 4
			} else {
				switch b1 & 0xC0 {
				case 0x00:
					px = index[b1]
				case 0x40:
					px.R += ((b1 >> 4) & 0x03) - 2
					px.G += ((b1 >> 2) & 0x03) - 2
					px.B += (b1 & 0x03) - 2
				case 0x80:
					if pos < len(data) {
						b2 := data[pos]
						pos++
						vg := (b1 & 0x3F) - 32
						px.R += vg - 8 + ((b2 >> 4) & 0x0F)
						px.G += vg
						px.B += vg - 8 + (b2 & 0x0F)
					}
				case 0xC0:
					run = int(b1 & 0x3F)
				}
			}
			hash := (int(px.R)*3 + int(px.G)*5 + int(px.B)*7 + int(px.A)*11) & 63
			index[hash] = px
		}
		off := i * 4
		out.Pix[off] = px.R
		out.Pix[off+1] = px.G
		out.Pix[off+2] = px.B
		out.Pix[off+3] = px.A
	}
	return out, nil
}

// decodeNetpbm decodes ASCII/binary PBM (P1/P4), PGM (P2/P5), and PPM (P3/P6) images.
func decodeNetpbm(data []byte) (image.Image, string, error) {
	pos := 0
	nextToken := func() (string, error) {
		for pos < len(data) {
			b := data[pos]
			if b == '#' {
				for pos < len(data) && data[pos] != '\n' {
					pos++
				}
				continue
			}
			if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
				pos++
				continue
			}
			break
		}
		start := pos
		for pos < len(data) {
			b := data[pos]
			if b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '#' {
				break
			}
			pos++
		}
		if start == pos {
			return "", io.ErrUnexpectedEOF
		}
		return string(data[start:pos]), nil
	}
	magic, err := nextToken()
	if err != nil {
		return nil, "", err
	}
	if len(magic) != 2 || magic[0] != 'P' || magic[1] < '1' || magic[1] > '6' {
		return nil, "", fmt.Errorf("unsupported Netpbm magic %q", magic)
	}
	ws, err := nextToken()
	if err != nil {
		return nil, "", err
	}
	hs, err := nextToken()
	if err != nil {
		return nil, "", err
	}
	w, err := strconv.Atoi(ws)
	if err != nil {
		return nil, "", err
	}
	h, err := strconv.Atoi(hs)
	if err != nil {
		return nil, "", err
	}
	if err := validateImageDim(w, h); err != nil {
		return nil, "", err
	}
	maxVal := 1
	if magic != "P1" && magic != "P4" {
		ms, err := nextToken()
		if err != nil {
			return nil, "", err
		}
		maxVal, err = strconv.Atoi(ms)
		if err != nil || maxVal <= 0 || maxVal > 65535 {
			return nil, "", errors.New("invalid Netpbm maxval")
		}
	}
	// Skip single whitespace byte before binary payload.
	if (magic == "P4" || magic == "P5" || magic == "P6") && pos < len(data) {
		pos++
	}
	scale := func(v int) uint8 {
		if maxVal == 255 {
			return uint8(v)
		}
		return uint8(v * 255 / maxVal)
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	switch magic {
	case "P1":
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				tok, terr := nextToken()
				if terr != nil {
					return nil, "", terr
				}
				v := uint8(255)
				if tok == "1" {
					v = 0
				}
				out.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
			}
		}
		return out, "PBM", nil
	case "P4":
		rowBytes := (w + 7) / 8
		if pos+rowBytes*h > len(data) {
			return nil, "", io.ErrUnexpectedEOF
		}
		for y := 0; y < h; y++ {
			row := data[pos+y*rowBytes:]
			for x := 0; x < w; x++ {
				v := uint8(255)
				if (row[x/8]>>(7-uint(x%8)))&1 == 1 {
					v = 0
				}
				out.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
			}
		}
		return out, "PBM", nil
	case "P2":
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				tok, terr := nextToken()
				if terr != nil {
					return nil, "", terr
				}
				iv, _ := strconv.Atoi(tok)
				v := scale(iv)
				out.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
			}
		}
		return out, "PGM", nil
	case "P5":
		bpc := 1
		if maxVal > 255 {
			bpc = 2
		}
		if pos+w*h*bpc > len(data) {
			return nil, "", io.ErrUnexpectedEOF
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				var iv int
				if bpc == 1 {
					iv = int(data[pos])
					pos++
				} else {
					iv = int(binary.BigEndian.Uint16(data[pos : pos+2]))
					pos += 2
				}
				v := scale(iv)
				out.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
			}
		}
		return out, "PGM", nil
	case "P3":
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				rt, e1 := nextToken()
				gt, e2 := nextToken()
				bt, e3 := nextToken()
				if e1 != nil || e2 != nil || e3 != nil {
					return nil, "", io.ErrUnexpectedEOF
				}
				r, _ := strconv.Atoi(rt)
				g, _ := strconv.Atoi(gt)
				b, _ := strconv.Atoi(bt)
				out.SetNRGBA(x, y, color.NRGBA{R: scale(r), G: scale(g), B: scale(b), A: 255})
			}
		}
		return out, "PPM", nil
	case "P6":
		bpc := 1
		if maxVal > 255 {
			bpc = 2
		}
		if pos+w*h*3*bpc > len(data) {
			return nil, "", io.ErrUnexpectedEOF
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				var r, g, b int
				if bpc == 1 {
					r, g, b = int(data[pos]), int(data[pos+1]), int(data[pos+2])
					pos += 3
				} else {
					r = int(binary.BigEndian.Uint16(data[pos : pos+2]))
					g = int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
					b = int(binary.BigEndian.Uint16(data[pos+4 : pos+6]))
					pos += 6
				}
				out.SetNRGBA(x, y, color.NRGBA{R: scale(r), G: scale(g), B: scale(b), A: 255})
			}
		}
		return out, "PPM", nil
	}
	return nil, "", errors.New("unsupported Netpbm format")
}

// ParseSVGDimensions extracts intrinsic width/height (in CSS px) from root <svg> width/height or viewBox attributes.
func ParseSVGDimensions(raw []byte) (w, h float32, ok bool) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	for i := 0; i < 64; i++ {
		tok, err := dec.Token()
		if err != nil {
			return 0, 0, false
		}
		se, isStart := tok.(xml.StartElement)
		if !isStart || !strings.EqualFold(se.Name.Local, "svg") {
			continue
		}
		var attrW, attrH, vbW, vbH float64
		for _, a := range se.Attr {
			switch strings.ToLower(a.Name.Local) {
			case "width":
				attrW = parseSVGLengthPx(a.Value)
			case "height":
				attrH = parseSVGLengthPx(a.Value)
			case "viewbox":
				fields := strings.Fields(strings.ReplaceAll(a.Value, ",", " "))
				if len(fields) == 4 {
					vw, e1 := strconv.ParseFloat(fields[2], 64)
					vh, e2 := strconv.ParseFloat(fields[3], 64)
					if e1 == nil && e2 == nil && vw > 0 && vh > 0 {
						vbW, vbH = vw, vh
					}
				}
			}
		}
		switch {
		case attrW > 0 && attrH > 0:
			return float32(attrW), float32(attrH), true
		case attrW > 0 && vbW > 0 && vbH > 0:
			return float32(attrW), float32(attrW * vbH / vbW), true
		case attrH > 0 && vbW > 0 && vbH > 0:
			return float32(attrH * vbW / vbH), float32(attrH), true
		case vbW > 0 && vbH > 0:
			return float32(vbW), float32(vbH), true
		}
		return 0, 0, false
	}
	return 0, 0, false
}

func parseSVGLengthPx(val string) float64 {
	s := strings.TrimSpace(strings.ToLower(val))
	if s == "" || strings.HasSuffix(s, "%") {
		return 0
	}
	scale := 1.0
	switch {
	case strings.HasSuffix(s, "px"):
		s = strings.TrimSuffix(s, "px")
	case strings.HasSuffix(s, "pt"):
		s = strings.TrimSuffix(s, "pt")
		scale = 96.0 / 72.0
	case strings.HasSuffix(s, "pc"):
		s = strings.TrimSuffix(s, "pc")
		scale = 16.0
	case strings.HasSuffix(s, "in"):
		s = strings.TrimSuffix(s, "in")
		scale = 96.0
	case strings.HasSuffix(s, "cm"):
		s = strings.TrimSuffix(s, "cm")
		scale = 96.0 / 2.54
	case strings.HasSuffix(s, "mm"):
		s = strings.TrimSuffix(s, "mm")
		scale = 96.0 / 25.4
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v * scale
}
