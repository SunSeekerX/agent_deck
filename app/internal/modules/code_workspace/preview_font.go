package codews

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/andybalholm/brotli"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	maxFontUnpackBytes       = 24 << 20 // 24 MiB safety ceiling for WOFF1/WOFF2 decompression
	maxFontSpecimenTextRunes = 240      // specimen width is clamped to 1600px; cap measured/drawn runes to keep rasterization < 2ms
)

var fontPreviewExts = map[string]bool{
	".ttf":   true,
	".otf":   true,
	".woff":  true,
	".woff2": true,
}

// W3C WOFF2 Section 3.2 known table tag lookup table (indices 0..62).
var woff2KnownTags = [63]string{
	"cmap", "head", "hhea", "hmtx", "maxp", "name", "OS/2", "post",
	"cvt ", "fpgm", "glyf", "loca", "prep", "CFF ", "VORG", "EBDT",
	"EBLC", "gasp", "hdmx", "kern", "LTSH", "PCLT", "VDMX", "vhea",
	"vmtx", "BASE", "GDEF", "GPOS", "GSUB", "EBSC", "JSTF", "MATH",
	"CBDT", "CBLC", "COLR", "CPAL", "SVG ", "sbix", "acnt", "avar",
	"bdat", "bloc", "bsln", "cvar", "fdsc", "feat", "fmtx", "fvar",
	"gvar", "hsty", "just", "lcar", "mort", "morx", "opbd", "prop",
	"trak", "Zapf", "Silf", "Glat", "Gloc", "Feat", "Sill",
}

// IsFontPreviewExt reports whether path is a desktop or web font file.
func IsFontPreviewExt(p string) bool {
	return fontPreviewExts[strings.ToLower(filepath.Ext(p))]
}

// FontPreviewInfo holds parsed font metadata and pre-parsed SFNT outlines for off-thread per-tab specimen rasterization.
type FontPreviewInfo struct {
	Format           string // "TrueType (TTF)" | "OpenType (OTF)" | "WOFF" | "WOFF2"
	ContentSHA256    string // Full-file SHA-256 digest (prevents stale prefix cache collisions)
	Family           string
	Subfamily        string
	FullName         string
	Version          string
	Copyright        string
	Designer         string
	NumGlyphs        int
	NumTables        int
	FileSize         int64
	RenderableSFNT   []byte         // Valid TTF/OTF SFNT bytes rasterizable per-tab without global font registration
	ParsedFont       *opentype.Font // Pre-parsed once in background loader so specimen updates never re-parse SFNT
	WOFF2MetadataOK  bool           // True when real SFNT name/maxp tables were decompressed from WOFF2 Brotli stream
	WOFF2Transformed bool           // True only when a valid WOFF2 font uses transformed glyf/loca tables
	OutlineErr       string         // Non-empty when SFNT outline validation/parsing failed (never confused with WOFF2)
}

func attachParsedSFNT(sfnt []byte, info *FontPreviewInfo) error {
	otFont, err := opentype.Parse(sfnt)
	if err != nil {
		info.ParsedFont = nil
		info.OutlineErr = err.Error()
		if info.Family == "" && info.FullName == "" && info.NumGlyphs == 0 {
			info.RenderableSFNT = nil
			return fmt.Errorf("invalid %s outline: %w", info.Format, err)
		}
		info.RenderableSFNT = sfnt
		return nil
	}
	info.RenderableSFNT = sfnt
	info.ParsedFont = otFont
	return nil
}

// ParseFontPreview parses TTF/OTF/WOFF/WOFF2 font headers, name/maxp tables, and SFNT outlines in pure Go.
func ParseFontPreview(path string, raw []byte) (FontPreviewInfo, error) {
	if len(raw) < 12 {
		return FontPreviewInfo{}, errors.New("truncated font file")
	}
	sum := sha256.Sum256(raw)
	info := FontPreviewInfo{
		FileSize:      int64(len(raw)),
		ContentSHA256: hex.EncodeToString(sum[:]),
	}
	tag := string(raw[0:4])
	switch {
	case tag == "wOFF":
		info.Format = "WOFF"
		sfnt, err := unpackWOFF1ToSFNT(raw)
		if err != nil {
			return info, err
		}
		parseSFNTMetadata(sfnt, &info)
		if err := attachParsedSFNT(sfnt, &info); err != nil {
			return info, err
		}
		return info, nil
	case tag == "wOF2":
		info.Format = "WOFF2"
		if len(raw) < 48 {
			return info, errors.New("truncated WOFF2 header")
		}
		info.NumTables = int(binary.BigEndian.Uint16(raw[12:14]))
		maj := binary.BigEndian.Uint16(raw[24:26])
		minv := binary.BigEndian.Uint16(raw[26:28])
		if maj > 0 || minv > 0 {
			info.Version = fmt.Sprintf("%d.%d", maj, minv)
		}
		transformed, werr := unpackWOFF2MetadataOrSFNT(raw, &info)
		if werr != nil {
			return info, werr
		}
		if len(info.RenderableSFNT) > 0 {
			if err := attachParsedSFNT(info.RenderableSFNT, &info); err != nil {
				return info, err
			}
		} else if transformed {
			info.WOFF2Transformed = true
		}
		if info.Family == "" && info.FullName == "" {
			base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			info.Family = base
			info.FullName = base
		}
		return info, nil
	case tag == "OTTO":
		info.Format = "OpenType (OTF)"
		parseSFNTMetadata(raw, &info)
		if err := attachParsedSFNT(raw, &info); err != nil {
			return info, err
		}
		return info, nil
	case (raw[0] == 0x00 && raw[1] == 0x01 && raw[2] == 0x00 && raw[3] == 0x00) || tag == "true" || tag == "typ1":
		info.Format = "TrueType (TTF)"
		parseSFNTMetadata(raw, &info)
		if err := attachParsedSFNT(raw, &info); err != nil {
			return info, err
		}
		return info, nil
	default:
		return FontPreviewInfo{}, fmt.Errorf("unrecognized font header %q", tag)
	}
}

func truncateSpecimenText(text string) string {
	if strings.TrimSpace(text) == "" {
		return " "
	}
	if len(text) <= maxFontSpecimenTextRunes {
		return text
	}
	runes := []rune(text)
	if len(runes) > maxFontSpecimenTextRunes {
		return string(runes[:maxFontSpecimenTextRunes])
	}
	return text
}

// RenderFontSpecimenFromParsed rasterizes sample text using an already-parsed *opentype.Font
// (zero repeated SFNT parsing, bounded rune length, safe to run in background worker goroutines).
func RenderFontSpecimenFromParsed(otFont *opentype.Font, text string, sizePx float32, fg color.NRGBA) ([]byte, int, int, error) {
	if otFont == nil {
		return nil, 0, 0, errors.New("nil parsed font")
	}
	text = truncateSpecimenText(text)
	face, err := opentype.NewFace(otFont, &opentype.FaceOptions{
		Size:    float64(max(float32(10), min(float32(96), sizePx))),
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, 0, 0, err
	}
	defer func() { _ = face.Close() }()

	metrics := face.Metrics()
	ascent := max(int(sizePx), metrics.Ascent.Ceil())
	descent := max(int(sizePx*0.3), metrics.Descent.Ceil())
	adv := font.MeasureString(face, text).Ceil()
	imgW := max(24, min(1600, adv+8))
	imgH := max(18, min(220, ascent+descent+6))

	rgba := image.NewRGBA(image.Rect(0, 0, imgW, imgH))
	draw.Draw(rgba, rgba.Bounds(), image.Transparent, image.Point{}, draw.Src)
	d := &font.Drawer{
		Dst:  rgba,
		Src:  image.NewUniform(color.RGBA{R: fg.R, G: fg.G, B: fg.B, A: fg.A}),
		Face: face,
		Dot:  fixed.P(2, ascent+2),
	}
	d.DrawString(text)
	pngBytes, err := encodeFastPNG(rgba)
	if err != nil {
		return nil, 0, 0, err
	}
	return pngBytes, imgW, imgH, nil
}

// RenderFontSpecimenPNG rasterizes sample text into a transparent PNG using pure-Go golang.org/x/image/font/opentype
// so font preview tabs never register permanent global font data in MyGo's global font registry.
func RenderFontSpecimenPNG(sfntBytes []byte, text string, sizePx float32, fg color.NRGBA) ([]byte, int, int, error) {
	if len(sfntBytes) == 0 {
		return nil, 0, 0, errors.New("empty SFNT data")
	}
	otFont, err := opentype.Parse(sfntBytes)
	if err != nil {
		return nil, 0, 0, err
	}
	return RenderFontSpecimenFromParsed(otFont, text, sizePx, fg)
}

type sfntTableRec struct {
	tag    string
	offset uint32
	length uint32
	data   []byte
}

func readWOFF2Base128(data []byte, pos int) (val uint32, nextPos int, ok bool) {
	var accum uint32
	for i := 0; i < 5; i++ {
		if pos >= len(data) {
			return 0, pos, false
		}
		b := data[pos]
		pos++
		if i == 0 && b == 0x80 {
			return 0, pos, false
		}
		if accum&0xFE000000 != 0 {
			return 0, pos, false
		}
		accum = (accum << 7) | uint32(b&0x7F)
		if b&0x80 == 0 {
			return accum, pos, true
		}
	}
	return 0, pos, false
}

// unpackWOFF2MetadataOrSFNT parses the WOFF2 UIntBase128 table directory and Brotli stream,
// extracting real SFNT name/maxp metadata for all WOFF2 fonts and reconstructing RenderableSFNT
// whenever all tables use the null transform (such as OpenType CFF WOFF2 fonts).
func unpackWOFF2MetadataOrSFNT(raw []byte, info *FontPreviewInfo) (transformed bool, err error) {
	if len(raw) < 48 || string(raw[0:4]) != "wOF2" {
		return false, errors.New("invalid WOFF2 header")
	}
	flavor := raw[4:8]
	if string(flavor) == "ttcf" {
		return true, nil
	}
	numTables := int(binary.BigEndian.Uint16(raw[12:14]))
	compSize := int(binary.BigEndian.Uint32(raw[20:24]))
	if numTables <= 0 || numTables > 128 || compSize <= 0 {
		return false, errors.New("invalid WOFF2 table directory")
	}

	type w2DirEntry struct {
		tag         string
		payloadLen  uint32
		transformed bool
	}
	entries := make([]w2DirEntry, 0, numTables)
	pos := 48
	var totalPayload int64
	allUntransformed := true
	for i := 0; i < numTables; i++ {
		if pos >= len(raw) {
			return false, errors.New("truncated WOFF2 table directory")
		}
		flags := raw[pos]
		pos++
		tagIdx := int(flags & 0x3F)
		xformVer := (flags >> 6) & 0x03
		var tag string
		if tagIdx < 63 {
			tag = woff2KnownTags[tagIdx]
		} else {
			if pos+4 > len(raw) {
				return false, errors.New("truncated WOFF2 custom table tag")
			}
			tag = string(raw[pos : pos+4])
			pos += 4
		}
		origLen, nextPos, ok := readWOFF2Base128(raw, pos)
		if !ok || origLen > maxFontUnpackBytes {
			return false, errors.New("invalid WOFF2 table length")
		}
		pos = nextPos

		isGlyfOrLoca := tag == "glyf" || tag == "loca"
		isXform := (isGlyfOrLoca && xformVer == 0) || (!isGlyfOrLoca && xformVer != 0)
		payloadLen := origLen
		if isXform {
			allUntransformed = false
			tLen, nextPos2, ok2 := readWOFF2Base128(raw, pos)
			if !ok2 || tLen > maxFontUnpackBytes {
				return false, errors.New("invalid WOFF2 transformed table length")
			}
			pos = nextPos2
			payloadLen = tLen
		}
		totalPayload += int64(payloadLen)
		if totalPayload > maxFontUnpackBytes {
			return false, errors.New("WOFF2 unpacked size exceeds safety limit")
		}
		entries = append(entries, w2DirEntry{tag: tag, payloadLen: payloadLen, transformed: isXform})
	}
	if pos+compSize > len(raw) {
		return false, errors.New("truncated WOFF2 compressed stream")
	}
	br := brotli.NewReader(bytes.NewReader(raw[pos : pos+compSize]))
	unpacked, berr := io.ReadAll(io.LimitReader(br, totalPayload+1))
	if berr != nil || int64(len(unpacked)) < totalPayload {
		return false, errors.New("corrupt WOFF2 Brotli payload")
	}

	var nameTbl, maxpTbl []byte
	tables := make([]sfntTableRec, 0, numTables)
	cur := int64(0)
	for _, e := range entries {
		end := cur + int64(e.payloadLen)
		chunk := unpacked[cur:end]
		cur = end
		if !e.transformed {
			switch e.tag {
			case "name":
				nameTbl = chunk
			case "maxp":
				maxpTbl = chunk
			}
		}
		if allUntransformed {
			tables = append(tables, sfntTableRec{tag: e.tag, length: e.payloadLen, data: chunk})
		}
	}
	if len(nameTbl) > 0 || len(maxpTbl) > 0 {
		parseSFNTNameAndMaxpTables(nameTbl, maxpTbl, info)
		info.WOFF2MetadataOK = info.Family != "" || info.FullName != "" || info.NumGlyphs > 0
	}
	if allUntransformed && len(tables) > 0 {
		sfnt, sferr := buildSFNTFromTables(flavor, tables)
		if sferr != nil {
			return false, sferr
		}
		info.RenderableSFNT = sfnt
		return false, nil
	}
	return !allUntransformed, nil
}

func unpackWOFF1ToSFNT(raw []byte) ([]byte, error) {
	if len(raw) < 44 || string(raw[0:4]) != "wOFF" {
		return nil, errors.New("invalid WOFF header")
	}
	flavor := raw[4:8]
	numTables := int(binary.BigEndian.Uint16(raw[12:14]))
	if numTables <= 0 || numTables > 128 || len(raw) < 44+numTables*20 {
		return nil, errors.New("invalid WOFF table directory")
	}

	tables := make([]sfntTableRec, 0, numTables)
	totalOut := int64(12 + numTables*16)
	for i := 0; i < numTables; i++ {
		off := 44 + i*20
		tTag := string(raw[off : off+4])
		tOff := binary.BigEndian.Uint32(raw[off+4 : off+8])
		compLen := binary.BigEndian.Uint32(raw[off+8 : off+12])
		origLen := binary.BigEndian.Uint32(raw[off+12 : off+16])
		if uint64(tOff)+uint64(compLen) > uint64(len(raw)) || origLen > maxFontUnpackBytes {
			return nil, errors.New("invalid WOFF table bounds")
		}
		chunk := raw[tOff : tOff+compLen]
		var data []byte
		if compLen < origLen {
			zr, err := zlib.NewReader(bytes.NewReader(chunk))
			if err != nil {
				return nil, err
			}
			decompressed, rerr := io.ReadAll(io.LimitReader(zr, int64(origLen)+1))
			_ = zr.Close()
			if rerr != nil {
				return nil, rerr
			}
			data = decompressed
		} else {
			data = chunk
		}
		totalOut += int64((len(data) + 3) &^ 3)
		if totalOut > maxFontUnpackBytes {
			return nil, errors.New("WOFF unpacked size exceeds safety limit")
		}
		tables = append(tables, sfntTableRec{tag: tTag, length: uint32(len(data)), data: data})
	}
	return buildSFNTFromTables(flavor, tables)
}

func buildSFNTFromTables(flavor []byte, tables []sfntTableRec) ([]byte, error) {
	numTables := len(tables)
	if numTables == 0 {
		return nil, errors.New("no SFNT tables")
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i].tag < tables[j].tag })

	totalOut := int64(12 + numTables*16)
	for _, t := range tables {
		totalOut += int64((len(t.data) + 3) &^ 3)
	}
	if totalOut > maxFontUnpackBytes {
		return nil, errors.New("SFNT unpacked size exceeds safety limit")
	}

	searchRange := uint16(16)
	entrySelector := uint16(0)
	for int(searchRange)*2 <= numTables*16 {
		searchRange *= 2
		entrySelector++
	}
	rangeShift := uint16(numTables*16) - searchRange

	var out bytes.Buffer
	out.Grow(int(totalOut))
	out.Write(flavor[:4])
	_ = binary.Write(&out, binary.BigEndian, uint16(numTables))
	_ = binary.Write(&out, binary.BigEndian, searchRange)
	_ = binary.Write(&out, binary.BigEndian, entrySelector)
	_ = binary.Write(&out, binary.BigEndian, rangeShift)

	curOffset := uint32(12 + numTables*16)
	for i := range tables {
		tables[i].offset = curOffset
		out.WriteString(tables[i].tag)
		_ = binary.Write(&out, binary.BigEndian, sfntChecksum(tables[i].data))
		_ = binary.Write(&out, binary.BigEndian, tables[i].offset)
		_ = binary.Write(&out, binary.BigEndian, tables[i].length)
		curOffset += (tables[i].length + 3) &^ 3
	}
	for i := range tables {
		out.Write(tables[i].data)
		if pad := (4 - len(tables[i].data)%4) % 4; pad > 0 {
			out.Write(make([]byte, pad))
		}
	}
	return out.Bytes(), nil
}

func sfntChecksum(b []byte) uint32 {
	var sum uint32
	n := len(b)
	for i := 0; i < n; i += 4 {
		var word uint32
		for j := 0; j < 4 && i+j < n; j++ {
			word |= uint32(b[i+j]) << (24 - 8*j)
		}
		sum += word
	}
	return sum
}

func parseSFNTMetadata(raw []byte, info *FontPreviewInfo) {
	if len(raw) < 12 {
		return
	}
	numTables := int(binary.BigEndian.Uint16(raw[4:6]))
	info.NumTables = numTables
	if numTables <= 0 || len(raw) < 12+numTables*16 {
		return
	}
	var nameTbl, maxpTbl []byte
	for i := 0; i < numTables; i++ {
		off := 12 + i*16
		tTag := string(raw[off : off+4])
		tOff := binary.BigEndian.Uint32(raw[off+8 : off+12])
		tLen := binary.BigEndian.Uint32(raw[off+12 : off+16])
		if uint64(tOff)+uint64(tLen) > uint64(len(raw)) {
			continue
		}
		switch tTag {
		case "name":
			nameTbl = raw[tOff : tOff+tLen]
		case "maxp":
			maxpTbl = raw[tOff : tOff+tLen]
		}
	}
	parseSFNTNameAndMaxpTables(nameTbl, maxpTbl, info)
}

func parseSFNTNameAndMaxpTables(nameTbl, maxpTbl []byte, info *FontPreviewInfo) {
	if len(maxpTbl) >= 6 {
		info.NumGlyphs = int(binary.BigEndian.Uint16(maxpTbl[4:6]))
	}
	if len(nameTbl) < 6 {
		return
	}
	count := int(binary.BigEndian.Uint16(nameTbl[2:4]))
	strOff := int(binary.BigEndian.Uint16(nameTbl[4:6]))
	if strOff > len(nameTbl) || len(nameTbl) < 6+count*12 {
		return
	}
	// Priority: Windows Unicode (platform 3) > Unicode (platform 0) > Mac Roman (platform 1).
	bestPrio := map[uint16]int{}
	bestVal := map[uint16]string{}
	for i := 0; i < count; i++ {
		ro := 6 + i*12
		platID := binary.BigEndian.Uint16(nameTbl[ro : ro+2])
		encID := binary.BigEndian.Uint16(nameTbl[ro+2 : ro+4])
		langID := binary.BigEndian.Uint16(nameTbl[ro+4 : ro+6])
		nameID := binary.BigEndian.Uint16(nameTbl[ro+6 : ro+8])
		length := int(binary.BigEndian.Uint16(nameTbl[ro+8 : ro+10]))
		offset := int(binary.BigEndian.Uint16(nameTbl[ro+10 : ro+12]))
		if nameID > 9 && nameID != 16 && nameID != 17 {
			continue
		}
		start := strOff + offset
		if start < 0 || length <= 0 || start+length > len(nameTbl) {
			continue
		}
		chunk := nameTbl[start : start+length]
		var text string
		prio := 0
		switch platID {
		case 3:
			text = decodeUTF16BE(chunk)
			prio = 30
			if langID == 0x0409 {
				prio = 40
			}
		case 0:
			text = decodeUTF16BE(chunk)
			prio = 25
		case 1:
			if encID == 0 {
				text = strings.TrimSpace(string(chunk))
				prio = 15
			}
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if prio > bestPrio[nameID] {
			bestPrio[nameID] = prio
			bestVal[nameID] = text
		}
	}
	if fam := firstNonEmptyStr(bestVal[16], bestVal[1]); fam != "" {
		info.Family = fam
	}
	if sub := firstNonEmptyStr(bestVal[17], bestVal[2]); sub != "" {
		info.Subfamily = sub
	}
	if full := bestVal[4]; full != "" {
		info.FullName = full
	} else if info.Family != "" {
		info.FullName = strings.TrimSpace(info.Family + " " + info.Subfamily)
	}
	if ver := bestVal[5]; ver != "" {
		info.Version = ver
	}
	if cpy := bestVal[0]; cpy != "" {
		info.Copyright = cpy
	}
	if des := bestVal[9]; des != "" {
		info.Designer = des
	}
}

func decodeUTF16BE(b []byte) string {
	n := len(b) / 2
	u := make([]uint16, n)
	for i := 0; i < n; i++ {
		u[i] = binary.BigEndian.Uint16(b[i*2 : i*2+2])
	}
	return string(utf16.Decode(u))
}
