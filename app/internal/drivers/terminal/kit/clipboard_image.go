package termkit

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/bits"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	clipboardImageDirName       = "clipboard_images"
	clipboardImagePrefix        = "clipboard_"
	clipboardImageMaxKeepFiles  = 100
	clipboardImageMaxKeepPeriod = 7 * 24 * time.Hour
)

var (
	pngMagicHeader         = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	seqKittyPasteEventsOn  = []byte("\x1b[?5522h")
	seqKittyPasteEventsOff = []byte("\x1b[?5522l")
	seqKittySoftReset      = []byte("\x1b[!p")

	// ErrInvalidClipboardPNG 表示剪贴板图像不是有效的 PNG 数据。
	ErrInvalidClipboardPNG = errors.New("termkit: invalid clipboard PNG data")
	// ErrInvalidClipboardImage 表示剪贴板图像不是受支持的有效图片格式。
	ErrInvalidClipboardImage = errors.New("termkit: invalid clipboard image data")
)

// ClipboardImagePayload 表示从系统或框架剪贴板提取出的图片载荷与推荐扩展名。
type ClipboardImagePayload struct {
	Bytes []byte
	Ext   string
}

// IsValidPNG 校验字节切片是否包含合法的 PNG 文件头与最小有效长度。
func IsValidPNG(data []byte) bool {
	return len(data) >= 24 && bytes.HasPrefix(data, pngMagicHeader)
}

// DetectClipboardImageFormat 校验字节切片是否为受支持的常见图片格式（PNG/JPEG/GIF/WebP/BMP/SVG）并返回规范扩展名。
func DetectClipboardImageFormat(data []byte) (string, bool) {
	if IsValidPNG(data) {
		return ".png", true
	}
	if len(data) >= 4 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return ".jpg", true
	}
	if len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))) {
		return ".gif", true
	}
	if len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return ".webp", true
	}
	if len(data) >= 18 && data[0] == 'B' && data[1] == 'M' {
		return ".bmp", true
	}
	if len(data) >= 16 && len(data) <= 16<<20 {
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
		headLen := min(len(trimmed), 512)
		headLower := strings.ToLower(string(trimmed[:headLen]))
		if strings.HasPrefix(headLower, "<svg") || (strings.HasPrefix(headLower, "<?xml") && strings.Contains(headLower, "<svg")) {
			return ".svg", true
		}
	}
	return "", false
}

// DefaultClipboardImageFilename 生成无空格、下划线连接的默认剪贴板图像文件名。
func DefaultClipboardImageFilename(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return fmt.Sprintf("%s%s.png", clipboardImagePrefix, now.Format("20060102_150405"))
}

// NextAvailableImagePath 在 dir 目录下生成不覆盖已有文件的唯一图片路径（如 image.png、image_1.png、image_2.png）。
func NextAvailableImagePath(dir, baseName, ext string) (string, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return "", errors.New("termkit: target directory is empty")
	}
	name := strings.TrimSpace(baseName)
	if name == "" {
		name = "image"
	}
	suffix := strings.TrimSpace(ext)
	if suffix == "" {
		suffix = ".png"
	}
	if !strings.HasPrefix(suffix, ".") {
		suffix = "." + suffix
	}
	first := filepath.Join(cleanDir, name+suffix)
	if _, err := os.Stat(first); os.IsNotExist(err) {
		return first, nil
	}
	for i := 1; i <= 9999; i++ {
		cand := filepath.Join(cleanDir, fmt.Sprintf("%s_%d%s", name, i, suffix))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand, nil
		}
	}
	return filepath.Join(cleanDir, fmt.Sprintf("%s_%d%s", name, time.Now().UnixNano(), suffix)), nil
}

// ReserveAndSaveClipboardImagePayload 校验任意受支持剪贴板图片格式（PNG/JPEG/GIF/WebP/BMP/SVG）并以 O_CREATE|O_EXCL 原子保存。
func ReserveAndSaveClipboardImagePayload(dir, baseName string, payload ClipboardImagePayload) (string, error) {
	detectedExt, ok := DetectClipboardImageFormat(payload.Bytes)
	if !ok {
		return "", ErrInvalidClipboardImage
	}
	data := payload.Bytes
	ext := detectedExt
	// 若为原始 BMP 载荷，自动无损转为 PNG 以获得更佳体积与兼容性
	if detectedExt == ".bmp" {
		if converted, err := BMPBytesToPNG(data); err == nil && IsValidPNG(converted) {
			data = converted
			ext = ".png"
		}
	}
	if ext == "" {
		ext = strings.TrimSpace(payload.Ext)
	}
	return reserveAndWriteUniqueFile(dir, baseName, ext, data)
}

// ReserveAndSaveClipboardImage atomically claims the next free image filename
// (image.png, image_1.png, ...) via O_CREATE|O_EXCL before writing pngBytes so
// concurrent image pastes can never pick the same name or overwrite each other.
func ReserveAndSaveClipboardImage(dir, baseName, ext string, pngBytes []byte) (string, error) {
	if !IsValidPNG(pngBytes) {
		return "", ErrInvalidClipboardPNG
	}
	return reserveAndWriteUniqueFile(dir, baseName, ext, pngBytes)
}

func reserveAndWriteUniqueFile(dir, baseName, ext string, data []byte) (string, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return "", errors.New("termkit: target directory is empty")
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return "", err
	}
	name := strings.TrimSpace(baseName)
	if name == "" {
		name = "image"
	}
	suffix := strings.TrimSpace(ext)
	if suffix == "" {
		suffix = ".png"
	}
	if !strings.HasPrefix(suffix, ".") {
		suffix = "." + suffix
	}

	tryCreate := func(cand string) (*os.File, error) {
		return os.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	}

	var f *os.File
	var chosen string
	var err error

	first := filepath.Join(cleanDir, name+suffix)
	f, err = tryCreate(first)
	if err == nil {
		chosen = first
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if f == nil {
		for i := 1; i <= 9999; i++ {
			cand := filepath.Join(cleanDir, fmt.Sprintf("%s_%d%s", name, i, suffix))
			f, err = tryCreate(cand)
			if err == nil {
				chosen = cand
				break
			}
			if !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
	}
	if f == nil {
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		cand := filepath.Join(cleanDir, fmt.Sprintf("%s_%d_%s%s", name, time.Now().UnixNano(), hex.EncodeToString(rnd[:]), suffix))
		f, err = tryCreate(cand)
		if err != nil {
			return "", err
		}
		chosen = cand
	}

	if _, werr := f.Write(data); werr != nil {
		_ = f.Close()
		_ = os.Remove(chosen)
		return "", werr
	}
	if cerr := f.Close(); cerr != nil {
		_ = os.Remove(chosen)
		return "", cerr
	}
	return chosen, nil
}

// SaveClipboardImageAtomic 校验 PNG 合法性后通过同目录临时文件原子写入目标路径。
func SaveClipboardImageAtomic(targetPath string, pngBytes []byte) error {
	if !IsValidPNG(pngBytes) {
		return ErrInvalidClipboardPNG
	}
	cleanTarget := filepath.Clean(strings.TrimSpace(targetPath))
	if cleanTarget == "" || cleanTarget == "." {
		return errors.New("termkit: target path is empty")
	}
	parent := filepath.Dir(cleanTarget)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".agentdeck_img_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(pngBytes); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, cleanTarget); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// SaveClipboardImageToTemp 将剪贴板 PNG 原子保存到可控临时目录并返回绝对路径，同时按条数与时间窗自动清理过期截图。
func SaveClipboardImageToTemp(baseDir string, pngBytes []byte, now time.Time) (string, error) {
	if !IsValidPNG(pngBytes) {
		return "", ErrInvalidClipboardPNG
	}
	if now.IsZero() {
		now = time.Now()
	}
	dir := strings.TrimSpace(baseDir)
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "agentdeck_clipboard")
	} else {
		dir = filepath.Join(filepath.Clean(dir), clipboardImageDirName)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	fileName := fmt.Sprintf("%s%s_%s.png", clipboardImagePrefix, now.Format("20060102_150405"), hex.EncodeToString(rnd[:]))
	target := filepath.Join(dir, fileName)
	if err := SaveClipboardImageAtomic(target, pngBytes); err != nil {
		return "", err
	}
	PruneClipboardImageDir(dir, now, clipboardImageMaxKeepFiles, clipboardImageMaxKeepPeriod)
	return target, nil
}

// PruneClipboardImageDir 清理目录内过期或超限的 AgentDeck 临时剪贴板截图（仅触及 clipboard_*.png）。
func PruneClipboardImageDir(dir string, now time.Time, maxFiles int, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	type item struct {
		path    string
		modTime time.Time
	}
	kept := make([]item, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, clipboardImagePrefix) || !strings.HasSuffix(strings.ToLower(name), ".png") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, name)
		if maxAge > 0 && now.Sub(info.ModTime()) > maxAge {
			_ = os.Remove(full)
			continue
		}
		kept = append(kept, item{path: full, modTime: info.ModTime()})
	}
	if maxFiles > 0 && len(kept) > maxFiles {
		sort.Slice(kept, func(i, j int) bool {
			return kept[i].modTime.After(kept[j].modTime)
		})
		for _, stale := range kept[maxFiles:] {
			_ = os.Remove(stale.path)
		}
	}
}

// ResolveDialogDefaultDirForTerminal 将终端当前工作目录转换为 Windows 文件保存对话框可直接打开的本机/WSL UNC 目录。
func ResolveDialogDefaultDirForTerminal(curDir string, isWSL bool, distro string) string {
	raw := strings.TrimSpace(curDir)
	if raw == "" {
		return ""
	}
	// Windows 盘符或 UNC 路径直接返回
	if strings.HasPrefix(raw, `\\`) || (len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z'))) {
		return filepath.Clean(raw)
	}
	if strings.HasPrefix(raw, "/") {
		norm := strings.TrimRight(strings.ReplaceAll(raw, `\`, "/"), "/")
		if norm == "" {
			norm = "/"
		}
		// /mnt/<drive> 或 /mnt/<drive>/... -> <DRIVE>:\...
		low := strings.ToLower(norm)
		if len(norm) >= 6 && strings.HasPrefix(low, "/mnt/") && ((norm[5] >= 'a' && norm[5] <= 'z') || (norm[5] >= 'A' && norm[5] <= 'Z')) && (len(norm) == 6 || norm[6] == '/') {
			drive := strings.ToUpper(norm[5:6])
			rest := ""
			if len(norm) > 7 {
				rest = strings.ReplaceAll(norm[7:], "/", `\`)
			}
			if rest == "" {
				return drive + `:\`
			}
			return drive + `:\` + rest
		}
		if isWSL && strings.TrimSpace(distro) != "" {
			sub := strings.ReplaceAll(strings.TrimPrefix(norm, "/"), "/", `\`)
			if sub == "" {
				return `\\wsl.localhost\` + strings.TrimSpace(distro)
			}
			return `\\wsl.localhost\` + strings.TrimSpace(distro) + `\` + sub
		}
	}
	return ""
}

// HasKittyPasteEventsMode 检测终端输出块中是否包含 Kitty 剪贴板协议（DECSET/DECRST 5522）或软重置（DECSTR）序列。
func HasKittyPasteEventsMode(chunk []byte) (active bool, found bool) {
	if len(chunk) == 0 {
		return false, false
	}
	onIdx := bytes.LastIndex(chunk, seqKittyPasteEventsOn)
	offIdx := bytes.LastIndex(chunk, seqKittyPasteEventsOff)
	if resetIdx := bytes.LastIndex(chunk, seqKittySoftReset); resetIdx > offIdx {
		offIdx = resetIdx
	}
	if onIdx < 0 && offIdx < 0 {
		return false, false
	}
	return onIdx > offIdx, true
}

// ClipboardTextMatchesFiles 判断剪贴板纯文本是否仅由文件列表路径组成（按行忽略大小写与规范化分隔符比对），
// 使同时携带 CF_HDROP 与纯文本路径的剪贴板在粘贴到 WSL/PowerShell/CMD 终端时自动走安全路径转换与转义。
func ClipboardTextMatchesFiles(txt string, files []string) bool {
	if len(files) == 0 {
		return false
	}
	normTxt := strings.TrimSpace(strings.ReplaceAll(txt, "\r\n", "\n"))
	if normTxt == "" {
		return true
	}
	lines := strings.Split(normTxt, "\n")
	if len(lines) != len(files) {
		return false
	}
	for i, f := range files {
		a := filepath.Clean(strings.TrimSpace(lines[i]))
		b := filepath.Clean(strings.TrimSpace(f))
		if a == "" || b == "" || !strings.EqualFold(a, b) {
			return false
		}
	}
	return true
}

const (
	dibCompRGB            = 0
	dibCompBitfields      = 3
	dibCompJPEG           = 4
	dibCompPNG            = 5
	dibCompAlphaBitfields = 6
	maxClipboardPixelMem  = 64 << 20
	maxClipboardHTMLBytes = 32 << 20
)

func extractMaskedChannel(v, mask uint32) uint8 {
	if mask == 0 {
		return 0
	}
	shift := bits.TrailingZeros32(mask)
	maxVal := mask >> shift
	if maxVal == 0 {
		return 0
	}
	raw := (v & mask) >> shift
	if maxVal == 255 {
		return uint8(raw)
	}
	return uint8((raw*255 + maxVal/2) / maxVal)
}

func checkClipboardImageDimensions(width, height int) bool {
	return width > 0 && height > 0 &&
		width <= maxClipboardPixelMem/4 &&
		height <= maxClipboardPixelMem/(4*width)
}

func decodeJPEGToPNG(raw []byte) ([]byte, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if !checkClipboardImageDimensions(cfg.Width, cfg.Height) {
		return nil, ErrInvalidClipboardImage
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// DecodeDIBToPNG 将 Windows CF_DIB / CF_DIBV5（兼容 CORE/V1/V3/V4/V5 头、1/4/8/16/24/32 位、BI_RGB/BI_BITFIELDS/BI_PNG/BI_JPEG）解码并编码为 PNG。
func DecodeDIBToPNG(dib []byte) ([]byte, error) {
	return decodeDIBToPNG(dib, -1)
}

func decodeDIBToPNG(dib []byte, explicitPixelOffset int) ([]byte, error) {
	if len(dib) < 12 {
		return nil, ErrInvalidClipboardImage
	}
	le := binary.LittleEndian
	headerSize := int(le.Uint32(dib[0:4]))
	if headerSize < 12 || headerSize > len(dib) {
		return nil, ErrInvalidClipboardImage
	}

	var (
		width, height     int
		bpp               int
		compression       uint32
		clrUsed           uint32
		rMask, gMask      uint32
		bMask, aMask      uint32
		hasAlphaMask      bool
		explicitAlphaMask bool
		paletteEntry      = 4
	)

	if headerSize == 12 {
		// BITMAPCOREHEADER
		width = int(le.Uint16(dib[4:6]))
		height = int(le.Uint16(dib[6:8]))
		bpp = int(le.Uint16(dib[10:12]))
		paletteEntry = 3
	} else {
		if headerSize < 40 || len(dib) < 40 {
			return nil, ErrInvalidClipboardImage
		}
		width = int(int32(le.Uint32(dib[4:8])))
		height = int(int32(le.Uint32(dib[8:12])))
		bpp = int(le.Uint16(dib[14:16]))
		compression = le.Uint32(dib[16:20])
		clrUsed = le.Uint32(dib[32:36])
	}

	if compression == dibCompPNG {
		dataOff := headerSize
		if explicitPixelOffset >= 0 {
			if explicitPixelOffset < headerSize || explicitPixelOffset > len(dib) {
				return nil, ErrInvalidClipboardImage
			}
			dataOff = explicitPixelOffset
		}
		payload := dib[dataOff:]
		if IsValidPNG(payload) {
			return bytes.Clone(payload), nil
		}
		return nil, ErrInvalidClipboardImage
	}
	if compression == dibCompJPEG {
		dataOff := headerSize
		if explicitPixelOffset >= 0 {
			if explicitPixelOffset < headerSize || explicitPixelOffset > len(dib) {
				return nil, ErrInvalidClipboardImage
			}
			dataOff = explicitPixelOffset
		}
		return decodeJPEGToPNG(dib[dataOff:])
	}

	if width <= 0 || height == 0 {
		return nil, ErrInvalidClipboardImage
	}
	bottomUp := height > 0
	if !bottomUp {
		if height == -2147483648 {
			return nil, ErrInvalidClipboardImage
		}
		height = -height
	}
	if !checkClipboardImageDimensions(width, height) {
		return nil, ErrInvalidClipboardImage
	}
	if compression != dibCompRGB && compression != dibCompBitfields && compression != dibCompAlphaBitfields {
		return nil, ErrInvalidClipboardImage
	}

	offset := headerSize
	// 读取掩码（BI_BITFIELDS / BI_ALPHABITFIELDS 或 BITMAPV2+ 头部内嵌掩码）
	if compression == dibCompBitfields || compression == dibCompAlphaBitfields {
		maskCount := 3
		if compression == dibCompAlphaBitfields {
			maskCount = 4
		}
		if headerSize == 40 {
			if offset+maskCount*4 > len(dib) {
				return nil, ErrInvalidClipboardImage
			}
			rMask = le.Uint32(dib[offset : offset+4])
			gMask = le.Uint32(dib[offset+4 : offset+8])
			bMask = le.Uint32(dib[offset+8 : offset+12])
			if maskCount == 4 {
				aMask = le.Uint32(dib[offset+12 : offset+16])
				if aMask != 0 {
					hasAlphaMask = true
					explicitAlphaMask = true
				}
			}
			offset += maskCount * 4
		} else if headerSize >= 52 {
			rMask = le.Uint32(dib[40:44])
			gMask = le.Uint32(dib[44:48])
			bMask = le.Uint32(dib[48:52])
			if headerSize >= 56 {
				aMask = le.Uint32(dib[52:56])
				if aMask != 0 {
					hasAlphaMask = true
					explicitAlphaMask = true
				}
			}
		}
	}

	// 计算调色板条目与偏移
	var palette []color.NRGBA
	if bpp == 1 || bpp == 4 || bpp == 8 {
		numColors := int(clrUsed)
		if numColors == 0 {
			numColors = 1 << bpp
			if explicitPixelOffset >= 0 && explicitPixelOffset < offset+numColors*paletteEntry {
				if explicitPixelOffset < offset {
					return nil, ErrInvalidClipboardImage
				}
				avail := (explicitPixelOffset - offset) / paletteEntry
				if avail <= 0 {
					return nil, ErrInvalidClipboardImage
				}
				numColors = avail
			}
		}
		if numColors > 256 || offset+numColors*paletteEntry > len(dib) {
			return nil, ErrInvalidClipboardImage
		}
		palette = make([]color.NRGBA, numColors)
		for i := 0; i < numColors; i++ {
			base := offset + i*paletteEntry
			palette[i] = color.NRGBA{R: dib[base+2], G: dib[base+1], B: dib[base], A: 255}
		}
		offset += numColors * paletteEntry
	} else if clrUsed > 0 && headerSize == 40 {
		palBytes := int(clrUsed) * 4
		if palBytes > 0 && offset+palBytes <= len(dib) {
			offset += palBytes
		}
	}

	if bpp != 1 && bpp != 4 && bpp != 8 && bpp != 16 && bpp != 24 && bpp != 32 {
		return nil, ErrInvalidClipboardImage
	}
	stride := ((width*bpp + 31) / 32) * 4
	if stride <= 0 {
		return nil, ErrInvalidClipboardImage
	}

	if explicitPixelOffset >= 0 {
		if explicitPixelOffset < offset || explicitPixelOffset > len(dib) {
			return nil, ErrInvalidClipboardImage
		}
		offset = explicitPixelOffset
	} else if headerSize == 124 && compression == dibCompBitfields && offset+12 <= len(dib) &&
		// 兼容 Windows 合成 CF_DIBV5 在 124 字节头后重复追加 12 字节掩码的已知系统怪癖
		bytes.Equal(dib[offset:offset+12], dib[40:52]) &&
		len(dib)-(offset+12) >= height*stride {
		offset += 12
	}

	if offset > len(dib) || height > (len(dib)-offset)/stride {
		return nil, ErrInvalidClipboardImage
	}

	// 未显式指定掩码时的默认掩码
	if bpp == 16 && rMask == 0 && gMask == 0 && bMask == 0 {
		rMask, gMask, bMask = 0x7C00, 0x03E0, 0x001F
		if headerSize >= 56 && compression == dibCompRGB {
			if hdrAlpha := le.Uint32(dib[52:56]); hdrAlpha != 0 {
				aMask = hdrAlpha
				hasAlphaMask = true
				explicitAlphaMask = true
			}
		}
	}
	if bpp == 32 && rMask == 0 && gMask == 0 && bMask == 0 {
		rMask, gMask, bMask = 0x00FF0000, 0x0000FF00, 0x000000FF
		if headerSize >= 56 && compression == dibCompRGB {
			if hdrAlpha := le.Uint32(dib[52:56]); hdrAlpha != 0 {
				// 头部显式声明了 Alpha 掩码（bV4AlphaMask/bV5AlphaMask），严格保留透明像素
				aMask = hdrAlpha
				hasAlphaMask = true
				explicitAlphaMask = true
			} else {
				// V4/V5 BI_RGB 32 位 DIB 未显式声明 Alpha 掩码时，第 4 字节可能是有效 Alpha 或全 0 填充
				aMask = 0xFF000000
				hasAlphaMask = true
			}
		}
	}

	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	seenAlpha := false
	for y := 0; y < height; y++ {
		srcY := y
		if bottomUp {
			srcY = height - 1 - y
		}
		line := dib[offset+srcY*stride:]
		switch bpp {
		case 32:
			for x := 0; x < width; x++ {
				px := le.Uint32(line[x*4 : x*4+4])
				r := extractMaskedChannel(px, rMask)
				g := extractMaskedChannel(px, gMask)
				b := extractMaskedChannel(px, bMask)
				a := uint8(255)
				if hasAlphaMask {
					a = extractMaskedChannel(px, aMask)
					if a != 0 {
						seenAlpha = true
					}
				}
				img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
			}
		case 24:
			for x := 0; x < width; x++ {
				p := line[x*3:]
				img.SetNRGBA(x, y, color.NRGBA{R: p[2], G: p[1], B: p[0], A: 255})
			}
		case 16:
			for x := 0; x < width; x++ {
				px := uint32(le.Uint16(line[x*2 : x*2+2]))
				r := extractMaskedChannel(px, rMask)
				g := extractMaskedChannel(px, gMask)
				b := extractMaskedChannel(px, bMask)
				a := uint8(255)
				if hasAlphaMask {
					a = extractMaskedChannel(px, aMask)
					if a != 0 {
						seenAlpha = true
					}
				}
				img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
			}
		case 8:
			for x := 0; x < width; x++ {
				idx := int(line[x])
				if idx < len(palette) {
					img.SetNRGBA(x, y, palette[idx])
				} else {
					img.SetNRGBA(x, y, color.NRGBA{A: 255})
				}
			}
		case 4:
			for x := 0; x < width; x++ {
				b := line[x/2]
				idx := int((b >> 4) & 0x0F)
				if x&1 == 1 {
					idx = int(b & 0x0F)
				}
				if idx < len(palette) {
					img.SetNRGBA(x, y, palette[idx])
				} else {
					img.SetNRGBA(x, y, color.NRGBA{A: 255})
				}
			}
		case 1:
			for x := 0; x < width; x++ {
				idx := int((line[x/8] >> uint(7-(x&7))) & 1)
				if idx < len(palette) {
					img.SetNRGBA(x, y, palette[idx])
				} else {
					img.SetNRGBA(x, y, color.NRGBA{A: 255})
				}
			}
		}
	}
	// 仅对未显式提供 Alpha 掩码的推断型 32 位 V4/V5 BI_RGB 在全 0 Alpha 时按不透明 BGRX 回退；
	// 显式声明 Alpha 掩码的 DIB（BI_ALPHABITFIELDS 或 bV3-V5 AlphaMask != 0）严格保留透明像素。
	if hasAlphaMask && !explicitAlphaMask && !seenAlpha {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// BMPBytesToPNG 将完整 BMP 文件字节（含 14 字节 BITMAPFILEHEADER，按 bfOffBits 定位像素起点）转为 PNG。
func BMPBytesToPNG(bmp []byte) ([]byte, error) {
	if len(bmp) < 26 || bmp[0] != 'B' || bmp[1] != 'M' {
		return nil, ErrInvalidClipboardImage
	}
	bfOffBits := int(binary.LittleEndian.Uint32(bmp[10:14]))
	if bfOffBits < 14 || bfOffBits > len(bmp) {
		return nil, ErrInvalidClipboardImage
	}
	return decodeDIBToPNG(bmp[14:], bfOffBits-14)
}

// ClipboardImagePayloadToPNG 尝试将任意受支持剪贴板图片（PNG/JPEG/BMP）统一转为 PNG 字节，供仅接受 PNG 的路径复用。
func ClipboardImagePayloadToPNG(payload ClipboardImagePayload) ([]byte, bool) {
	if IsValidPNG(payload.Bytes) {
		return payload.Bytes, true
	}
	ext, ok := DetectClipboardImageFormat(payload.Bytes)
	if !ok {
		return nil, false
	}
	switch ext {
	case ".bmp":
		if out, err := BMPBytesToPNG(payload.Bytes); err == nil && IsValidPNG(out) {
			return out, true
		}
	case ".jpg":
		if out, err := decodeJPEGToPNG(payload.Bytes); err == nil && IsValidPNG(out) {
			return out, true
		}
	}
	return nil, false
}

// ExtractDataURIImageFromHTML 从 CF_HTML / HTML 剪贴板片段中提取内嵌 data:image/...;base64,... 图片载荷。
func ExtractDataURIImageFromHTML(htmlBytes []byte) (ClipboardImagePayload, bool) {
	if len(htmlBytes) == 0 || len(htmlBytes) > maxClipboardHTMLBytes {
		return ClipboardImagePayload{}, false
	}
	marker := []byte("data:image/")
	idx := bytes.Index(htmlBytes, marker)
	if idx < 0 {
		// 兼容大小写混合场景仅在命中 "DATA:IMAGE/" 前缀时做小范围匹配
		low := bytes.ToLower(htmlBytes)
		idx = bytes.Index(low, marker)
		if idx < 0 {
			return ClipboardImagePayload{}, false
		}
	}
	rest := htmlBytes[idx+len(marker):]
	semi := bytes.Index(rest, []byte(";base64,"))
	if semi <= 0 || semi > 40 {
		return ClipboardImagePayload{}, false
	}
	b64Start := semi + len(";base64,")
	b64Rest := rest[b64Start:]
	end := len(b64Rest)
	for i, ch := range b64Rest {
		if ch == '"' || ch == '\'' || ch == '<' || ch == '>' || ch == ')' || ch == 0 {
			end = i
			break
		}
	}
	rawB64 := bytes.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, b64Rest[:end])
	if len(rawB64) < 16 {
		return ClipboardImagePayload{}, false
	}
	decoded, err := base64.StdEncoding.DecodeString(string(rawB64))
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(string(rawB64))
		if err != nil {
			return ClipboardImagePayload{}, false
		}
	}
	ext, ok := DetectClipboardImageFormat(decoded)
	if !ok {
		return ClipboardImagePayload{}, false
	}
	return ClipboardImagePayload{Bytes: decoded, Ext: ext}, true
}
