package codews

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

const (
	EncodingUTF8        = "utf-8"
	EncodingUTF8BOM     = "utf-8-bom"
	EncodingGB18030     = "gb18030"
	EncodingGBK         = "gbk"
	EncodingUTF16LE     = "utf-16le"
	EncodingUTF16BE     = "utf-16be"
	EncodingShiftJIS    = "shift_jis"
	EncodingWindows1252 = "windows-1252"
	EncodingISO88591    = "iso-8859-1"

	DefaultLargeFilePreviewBytes = 2 * 1024 * 1024 // 2 MiB 只读切片窗口
)

// EncodingInfo 描述支持的文本字符编码及其展示名称。
type EncodingInfo struct {
	ID    string
	Label string
}

var supportedEncodings = []EncodingInfo{
	{ID: EncodingUTF8, Label: "UTF-8"},
	{ID: EncodingUTF8BOM, Label: "UTF-8 with BOM"},
	{ID: EncodingGB18030, Label: "GB18030"},
	{ID: EncodingGBK, Label: "GBK"},
	{ID: EncodingUTF16LE, Label: "UTF-16 LE"},
	{ID: EncodingUTF16BE, Label: "UTF-16 BE"},
	{ID: EncodingShiftJIS, Label: "Shift JIS"},
	{ID: EncodingWindows1252, Label: "Windows-1252"},
	{ID: EncodingISO88591, Label: "ISO 8859-1 (Latin-1)"},
}

// SupportedEncodings 返回全部内置支持的文本文件编码列表。
func SupportedEncodings() []EncodingInfo {
	out := make([]EncodingInfo, len(supportedEncodings))
	copy(out, supportedEncodings)
	return out
}

// NormalizeEncoding 将编码标识规范化为内部 Canonical ID。
func NormalizeEncoding(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "", "utf8", "utf-8":
		return EncodingUTF8
	case "utf8-bom", "utf-8-bom", "utf-8 with bom", "utf8bom":
		return EncodingUTF8BOM
	case "gb18030":
		return EncodingGB18030
	case "gbk", "gb2312", "cp936":
		return EncodingGBK
	case "utf-16le", "utf16le", "utf-16 le", "utf-16":
		return EncodingUTF16LE
	case "utf-16be", "utf16be", "utf-16 be":
		return EncodingUTF16BE
	case "shift_jis", "shift-jis", "sjis", "cp932":
		return EncodingShiftJIS
	case "windows-1252", "cp1252":
		return EncodingWindows1252
	case "latin1", "iso-8859-1", "iso8859-1", "iso_8859_1":
		return EncodingISO88591
	default:
		return EncodingUTF8
	}
}

// EncodingDisplayName 返回状态栏与菜单展示用的简洁编码名称。
func EncodingDisplayName(id string) string {
	norm := NormalizeEncoding(id)
	for _, info := range supportedEncodings {
		if info.ID == norm {
			return info.Label
		}
	}
	return "UTF-8"
}

func textEncodingFor(encID string) encoding.Encoding {
	switch NormalizeEncoding(encID) {
	case EncodingGB18030:
		return simplifiedchinese.GB18030
	case EncodingGBK:
		return simplifiedchinese.GBK
	case EncodingUTF16LE:
		return unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
	case EncodingUTF16BE:
		return unicode.UTF16(unicode.BigEndian, unicode.UseBOM)
	case EncodingShiftJIS:
		return japanese.ShiftJIS
	case EncodingWindows1252:
		return charmap.Windows1252
	case EncodingISO88591:
		return charmap.ISO8859_1
	default:
		return nil
	}
}

func detectBOMlessUTF16(sample []byte) (string, bool) {
	if len(sample) < 6 {
		return "", false
	}
	n := len(sample)
	if n > 4096 {
		n = 4096
	}
	evenNulls, oddNulls := 0, 0
	evenNonNull, oddNonNull := 0, 0
	pairs := n / 2
	for i := 0; i < pairs*2; i += 2 {
		if sample[i] == 0 {
			evenNulls++
		} else {
			evenNonNull++
		}
		if sample[i+1] == 0 {
			oddNulls++
		} else {
			oddNonNull++
		}
	}
	if pairs == 0 {
		return "", false
	}
	// UTF-16 LE 文本（ASCII 占主导）：高字节（奇数位）大量为 0 且低字节（偶数位）几乎不为 0。
	if oddNulls*10 >= pairs*6 && evenNulls*20 <= pairs && evenNonNull > 0 {
		return EncodingUTF16LE, true
	}
	// UTF-16 BE 文本（ASCII 占主导）：高字节（偶数位）大量为 0 且低字节（奇数位）几乎不为 0。
	if evenNulls*10 >= pairs*6 && oddNulls*20 <= pairs && oddNonNull > 0 {
		return EncodingUTF16BE, true
	}
	return "", false
}

// DetectAndDecodeText 自动检测字节流编码（UTF-8 / UTF-8 BOM / UTF-16 LE/BE / GB18030 / Windows-1252）或识别二进制文件。
func DetectAndDecodeText(raw []byte) (content string, encID string, isBinary bool) {
	if len(raw) == 0 {
		return "", EncodingUTF8, false
	}
	// 1. 显式 BOM 优先（UTF-8 BOM / UTF-16 LE / UTF-16 BE），不误判 UTF-16 为二进制
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		body := raw[3:]
		probeLen := min(len(body), 8192)
		if bytes.IndexByte(body[:probeLen], 0) >= 0 {
			return "", EncodingUTF8BOM, true
		}
		return string(body), EncodingUTF8BOM, false
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) && !(len(raw) >= 4 && raw[2] == 0x00 && raw[3] == 0x00) {
		if dec, err := DecodeBytesWithEncoding(raw, EncodingUTF16LE); err == nil {
			return dec, EncodingUTF16LE, false
		}
	}
	if bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		if dec, err := DecodeBytesWithEncoding(raw, EncodingUTF16BE); err == nil {
			return dec, EncodingUTF16BE, false
		}
	}

	probeLen := min(len(raw), 8192)
	probe := raw[:probeLen]
	if bytes.IndexByte(probe, 0) >= 0 {
		if utf16Enc, ok := detectBOMlessUTF16(probe); ok {
			if dec, err := DecodeBytesWithEncoding(raw, utf16Enc); err == nil {
				return dec, utf16Enc, false
			}
		}
		return "", EncodingUTF8, true
	}

	if utf8.Valid(raw) {
		return string(raw), EncodingUTF8, false
	}

	// 非 UTF-8 文本：综合对比 Shift-JIS / GBK / GB18030 的有效字节语法与日文假名/CJK 得分，避免日文 Shift-JIS 被 GB18030 误解码，
	// 同时严防 GB18030 汉字字节（落入 0xA1..0xDF）被误判为 Shift-JIS 半角片假名（如 ﾖﾐﾎﾄ）。
	sjDec, sjOK := decodeWithQuality(raw, japanese.ShiftJIS)
	gbDec, gbOK := decodeWithQuality(raw, simplifiedchinese.GB18030)
	gbkDec, gbkOK := decodeWithQuality(raw, simplifiedchinese.GBK)

	sjHasRealKana := sjDec.kana > 0 && sjDec.halfKana <= sjDec.kana+sjDec.cjk
	if sjOK && sjHasRealKana && (sjDec.kana > gbDec.kana || sjDec.repl < gbDec.repl || !gbOK) {
		return sjDec.text, EncodingShiftJIS, false
	}
	if sjOK && isValidShiftJISBytes(raw) && !isValidGB18030Bytes(raw) && sjDec.repl <= gbDec.repl {
		return sjDec.text, EncodingShiftJIS, false
	}
	if gbOK && isValidGB18030Bytes(raw) {
		// GBK 是 GB18030 的严格子集，两者双字节码位完全一致；仅当需要区分且包含扩展四字节时使用 GB18030。
		if gbkOK && gbkDec.repl == 0 && gbDec.repl == 0 && hasFourByteGB18030(raw) {
			return gbDec.text, EncodingGB18030, false
		}
		return gbDec.text, EncodingGB18030, false
	}
	if gbkOK && gbkDec.repl == 0 && gbkDec.cjk > 0 {
		return gbkDec.text, EncodingGBK, false
	}
	if sjOK && sjDec.repl == 0 && (sjDec.kana > 0 || (sjDec.cjk > 0 && sjDec.halfKana == 0)) {
		return sjDec.text, EncodingShiftJIS, false
	}
	if dec, err := charmap.Windows1252.NewDecoder().Bytes(raw); err == nil {
		return string(dec), EncodingWindows1252, false
	}
	return string(raw), EncodingUTF8, false
}

type decodedQuality struct {
	text     string
	runes    int
	repl     int
	kana     int // 全角平假名/片假名 U+3040..U+30FF
	halfKana int // 半角片假名 U+FF61..U+FF9F（与 GBK/GB18030 高位字节区重叠，不能单独作为 Shift-JIS 强信号）
	cjk      int
}

func decodeWithQuality(raw []byte, enc encoding.Encoding) (decodedQuality, bool) {
	dec, err := enc.NewDecoder().Bytes(raw)
	if err != nil {
		return decodedQuality{}, false
	}
	s := string(dec)
	q := decodedQuality{text: s}
	for _, r := range s {
		q.runes++
		switch {
		case r == '\uFFFD':
			q.repl++
		case r >= 0x3040 && r <= 0x30FF:
			q.kana++
		case r >= 0xFF61 && r <= 0xFF9F:
			q.halfKana++
		case (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF):
			q.cjk++
		}
	}
	if q.runes == 0 {
		return q, false
	}
	return q, q.repl*25 <= q.runes
}

func isValidShiftJISBytes(raw []byte) bool {
	nonASCII := false
	hasMultiByte := false
	for i := 0; i < len(raw); {
		b := raw[i]
		if b < 0x80 {
			i++
			continue
		}
		nonASCII = true
		if b >= 0xA1 && b <= 0xDF {
			// Half-width katakana
			i++
			continue
		}
		if (b >= 0x81 && b <= 0x9F) || (b >= 0xE0 && b <= 0xFC) {
			if i+1 >= len(raw) {
				return false
			}
			b2 := raw[i+1]
			if (b2 >= 0x40 && b2 <= 0x7E) || (b2 >= 0x80 && b2 <= 0xFC) {
				hasMultiByte = true
				i += 2
				continue
			}
			return false
		}
		return false
	}
	return nonASCII && hasMultiByte
}

func isValidGB18030Bytes(raw []byte) bool {
	nonASCII := false
	for i := 0; i < len(raw); {
		b := raw[i]
		if b < 0x80 {
			i++
			continue
		}
		nonASCII = true
		if b < 0x81 || b > 0xFE || i+1 >= len(raw) {
			return false
		}
		b2 := raw[i+1]
		if (b2 >= 0x40 && b2 <= 0x7E) || (b2 >= 0x80 && b2 <= 0xFE) {
			i += 2
			continue
		}
		if b2 >= 0x30 && b2 <= 0x39 && i+3 < len(raw) {
			b3, b4 := raw[i+2], raw[i+3]
			if b3 >= 0x81 && b3 <= 0xFE && b4 >= 0x30 && b4 <= 0x39 {
				i += 4
				continue
			}
		}
		return false
	}
	return nonASCII
}

func hasFourByteGB18030(raw []byte) bool {
	for i := 0; i < len(raw); {
		b := raw[i]
		if b < 0x80 {
			i++
			continue
		}
		if b >= 0x81 && b <= 0xFE && i+1 < len(raw) {
			b2 := raw[i+1]
			if b2 >= 0x30 && b2 <= 0x39 && i+3 < len(raw) {
				b3, b4 := raw[i+2], raw[i+3]
				if b3 >= 0x81 && b3 <= 0xFE && b4 >= 0x30 && b4 <= 0x39 {
					return true
				}
			}
			i += 2
			continue
		}
		i++
	}
	return false
}

// DecodeBytesWithEncoding 按指定编码将原始字节解码为 UTF-8 字符串。
func DecodeBytesWithEncoding(raw []byte, encID string) (string, error) {
	norm := NormalizeEncoding(encID)
	switch norm {
	case EncodingUTF8:
		return string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), nil
	case EncodingUTF8BOM:
		return string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), nil
	case EncodingUTF16LE:
		dec := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
		out, err := dec.Bytes(raw)
		if err != nil {
			return "", err
		}
		return strings.TrimPrefix(string(out), "\uFEFF"), nil
	case EncodingUTF16BE:
		dec := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder()
		out, err := dec.Bytes(raw)
		if err != nil {
			return "", err
		}
		return strings.TrimPrefix(string(out), "\uFEFF"), nil
	default:
		enc := textEncodingFor(norm)
		if enc == nil {
			return string(raw), nil
		}
		out, err := enc.NewDecoder().Bytes(raw)
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
}

// EncodeTextWithEncoding 按指定编码将 UTF-8 文本编码为磁盘字节流。
func EncodeTextWithEncoding(content, encID string) ([]byte, error) {
	norm := NormalizeEncoding(encID)
	switch norm {
	case EncodingUTF8:
		return []byte(content), nil
	case EncodingUTF8BOM:
		out := make([]byte, 3+len(content))
		out[0], out[1], out[2] = 0xEF, 0xBB, 0xBF
		copy(out[3:], content)
		return out, nil
	case EncodingUTF16LE:
		enc := unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewEncoder()
		return enc.Bytes([]byte(content))
	case EncodingUTF16BE:
		enc := unicode.UTF16(unicode.BigEndian, unicode.ExpectBOM).NewEncoder()
		return enc.Bytes([]byte(content))
	default:
		enc := textEncodingFor(norm)
		if enc == nil {
			return []byte(content), nil
		}
		return enc.NewEncoder().Bytes([]byte(content))
	}
}

// ReadEditableTextFileWithEncoding 读取源码文件并按自动探测或强制指定编码解码。
func ReadEditableTextFileWithEncoding(absPath string, maxBytes int64, forcedEncoding string) (TextFileReadResult, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxEditableFileBytes
	}
	clean := filepath.Clean(strings.TrimSpace(absPath))
	info, err := os.Stat(clean)
	if err != nil {
		return TextFileReadResult{}, err
	}
	if info.IsDir() {
		return TextFileReadResult{}, fmt.Errorf("target path is a directory")
	}
	res := TextFileReadResult{
		Size:     info.Size(),
		ModTime:  info.ModTime().UTC(),
		Encoding: EncodingUTF8,
	}
	if info.Size() > maxBytes {
		if strings.TrimSpace(forcedEncoding) == "" {
			if isBin, berr := SniffFileIsBinary(clean); berr == nil && isBin {
				res.IsBinary = true
				return res, nil
			}
		}
		res.TooLarge = true
		return res, nil
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return TextFileReadResult{}, err
	}
	if strings.TrimSpace(forcedEncoding) != "" {
		norm := NormalizeEncoding(forcedEncoding)
		dec, derr := DecodeBytesWithEncoding(raw, norm)
		if derr != nil {
			return TextFileReadResult{}, derr
		}
		res.Content = dec
		res.Encoding = norm
		return res, nil
	}
	content, detectedEnc, isBin := DetectAndDecodeText(raw)
	res.IsBinary = isBin
	res.Encoding = detectedEnc
	if !isBin {
		res.Content = content
	}
	return res, nil
}

func trimProbeWindowTail(head []byte, truncated bool) []byte {
	if !truncated || len(head) < 4 {
		return head
	}
	if bytes.HasPrefix(head, []byte{0xFF, 0xFE}) || bytes.HasPrefix(head, []byte{0xFE, 0xFF}) || bytes.IndexByte(head, 0) >= 0 {
		return head[:len(head)&^1]
	}
	// Trim up to 3 trailing bytes if an incomplete valid UTF-8 sequence was cut at the 8 KiB boundary.
	for trim := 0; trim <= 3 && len(head)-trim > 0; trim++ {
		if utf8.Valid(head[:len(head)-trim]) {
			return head[:len(head)-trim]
		}
	}
	return head
}

// SniffFileIsBinary inspects only the leading 8 KiB of absPath to classify >4 MiB binary files
// so they open in the paged Hex+ASCII inspector instead of the text-too-large screen,
// while preserving valid UTF-8, UTF-16LE/BE (BOM and BOM-less), and CJK/legacy text files as text.
func SniffFileIsBinary(absPath string) (bool, error) {
	f, err := os.Open(filepath.Clean(strings.TrimSpace(absPath)))
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	var buf [8192]byte
	n, rerr := f.Read(buf[:])
	if rerr != nil && rerr != io.EOF {
		return false, rerr
	}
	head := buf[:n]
	if len(head) == 0 {
		return false, nil
	}
	if HasBinaryMagicSignature(head) {
		return true, nil
	}
	sample := trimProbeWindowTail(head, n == len(buf))
	decoded, _, isBin := DetectAndDecodeText(sample)
	if isBin {
		return true, nil
	}
	ctrl, total := 0, 0
	for _, r := range decoded {
		total++
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r' && r != '\f' && r != 0x1B) || r == 0xFFFD {
			ctrl++
		}
	}
	return total > 0 && ctrl > 0 && ctrl*20 >= total, nil
}

// ReadLargeFilePreviewSlice 仅读取超大文件头部或尾部有限窗口（默认 2 MiB）供只读浏览，避免撑爆内存。
func ReadLargeFilePreviewSlice(absPath string, maxSliceBytes int64, tail bool, forcedEncoding string) (TextFileReadResult, error) {
	if maxSliceBytes <= 0 {
		maxSliceBytes = DefaultLargeFilePreviewBytes
	}
	clean := filepath.Clean(strings.TrimSpace(absPath))
	f, err := os.Open(clean)
	if err != nil {
		return TextFileReadResult{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return TextFileReadResult{}, err
	}
	if info.IsDir() {
		return TextFileReadResult{}, fmt.Errorf("target path is a directory")
	}

	// 先探测文件头 64 字节用于判定 UTF-16 BOM / 无 BOM UTF-16，确保尾部切片按 2 字节对齐不产生奇数字节错位。
	var header [64]byte
	hn, _ := f.ReadAt(header[:], 0)
	headSample := header[:hn]
	detectedHeadEnc := ""
	bomLen := int64(0)
	switch {
	case len(headSample) >= 3 && headSample[0] == 0xEF && headSample[1] == 0xBB && headSample[2] == 0xBF:
		detectedHeadEnc = EncodingUTF8BOM
		bomLen = 3
	case len(headSample) >= 2 && headSample[0] == 0xFF && headSample[1] == 0xFE && !(len(headSample) >= 4 && headSample[2] == 0x00 && headSample[3] == 0x00):
		detectedHeadEnc = EncodingUTF16LE
		bomLen = 2
	case len(headSample) >= 2 && headSample[0] == 0xFE && headSample[1] == 0xFF:
		detectedHeadEnc = EncodingUTF16BE
		bomLen = 2
	default:
		if utf16Enc, ok := detectBOMlessUTF16(headSample); ok {
			detectedHeadEnc = utf16Enc
		}
	}
	sliceEnc := detectedHeadEnc
	if strings.TrimSpace(forcedEncoding) != "" {
		sliceEnc = NormalizeEncoding(forcedEncoding)
	}
	isUTF16 := sliceEnc == EncodingUTF16LE || sliceEnc == EncodingUTF16BE

	res := TextFileReadResult{
		Size:             info.Size(),
		ModTime:          info.ModTime().UTC(),
		Encoding:         EncodingUTF8,
		TruncatedPreview: info.Size() > maxSliceBytes,
		PreviewMode:      "head",
	}
	if tail {
		res.PreviewMode = "tail"
		if info.Size() > maxSliceBytes {
			seekOff := info.Size() - maxSliceBytes
			if isUTF16 && (seekOff-bomLen)%2 != 0 {
				if seekOff+1 < info.Size() {
					seekOff++
				} else if seekOff > bomLen {
					seekOff--
				}
			}
			if _, serr := f.Seek(seekOff, io.SeekStart); serr != nil {
				return TextFileReadResult{}, serr
			}
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSliceBytes))
	if err != nil {
		return TextFileReadResult{}, err
	}
	if isUTF16 {
		if tail && res.TruncatedPreview {
			// 在偶数边界上查找 2 字节 UTF-16 换行符，避免奇数字节错位导致全文乱码。
			for i := 0; i+1 < len(raw); i += 2 {
				if (sliceEnc == EncodingUTF16LE && raw[i] == '\n' && raw[i+1] == 0) ||
					(sliceEnc == EncodingUTF16BE && raw[i] == 0 && raw[i+1] == '\n') {
					if i+2 < len(raw) {
						raw = raw[i+2:]
					}
					break
				}
			}
		}
		if len(raw)%2 == 1 {
			raw = raw[:len(raw)-1]
		}
		// 头部切片若尾部停在 UTF-16 高代理项（0xD800..0xDBFF），回退 2 字节避免残缺代理对。
		if !tail && res.TruncatedPreview && len(raw) >= 2 {
			var u16 uint16
			if sliceEnc == EncodingUTF16LE {
				u16 = uint16(raw[len(raw)-2]) | uint16(raw[len(raw)-1])<<8
			} else {
				u16 = uint16(raw[len(raw)-2])<<8 | uint16(raw[len(raw)-1])
			}
			if u16 >= 0xD800 && u16 <= 0xDBFF {
				raw = raw[:len(raw)-2]
			}
		}
		dec, derr := DecodeBytesWithEncoding(raw, sliceEnc)
		if derr != nil {
			return TextFileReadResult{}, derr
		}
		res.Content = dec
		res.Encoding = sliceEnc
		return res, nil
	}

	// 尾部切片对齐到首个完整换行后，避免首行残缺半个 UTF-8 字符
	if tail && res.TruncatedPreview {
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 && idx+1 < len(raw) {
			raw = raw[idx+1:]
		}
	}
	// 头部切片仅回退末尾真正被截断的 UTF-8 残缺序列（最多 3 字节），严禁误删连续中文字符。
	if !tail && res.TruncatedPreview {
		raw = trimIncompleteTrailingUTF8(raw)
	}
	if strings.TrimSpace(forcedEncoding) != "" {
		norm := NormalizeEncoding(forcedEncoding)
		dec, derr := DecodeBytesWithEncoding(raw, norm)
		if derr != nil {
			return TextFileReadResult{}, derr
		}
		res.Content = dec
		res.Encoding = norm
		return res, nil
	}
	content, detectedEnc, isBin := DetectAndDecodeText(raw)
	if tail && detectedHeadEnc == EncodingUTF8BOM && detectedEnc == EncodingUTF8 {
		detectedEnc = EncodingUTF8BOM
	}
	res.IsBinary = isBin
	res.Encoding = detectedEnc
	if !isBin {
		res.Content = content
	}
	return res, nil
}

// trimIncompleteTrailingUTF8 仅移除切片末尾被截断的不完整 UTF-8 多字节序列（0..3 字节），不损伤有效多字节字符。
func trimIncompleteTrailingUTF8(raw []byte) []byte {
	n := len(raw)
	if n == 0 {
		return raw
	}
	// 末尾为 ASCII 字节，必然完整。
	if raw[n-1] < 0x80 {
		return raw
	}
	// 向前最多回溯 3 个续字节（0x80..0xBF）定位最后一个起始字节。
	start := n - 1
	for start > 0 && n-start < 4 && (raw[start]&0xC0) == 0x80 {
		start--
	}
	lead := raw[start]
	var want int
	switch {
	case lead < 0x80:
		return raw
	case (lead & 0xE0) == 0xC0:
		want = 2
	case (lead & 0xF0) == 0xE0:
		want = 3
	case (lead & 0xF8) == 0xF0:
		want = 4
	default:
		// 末尾不是合法 UTF-8 起始字节（可能是 GB18030/Shift-JIS/Windows-1252），原样保留交由编码探测处理。
		return raw
	}
	if n-start < want {
		return raw[:start]
	}
	return raw
}

// SaveTextFileAtomicWithEncodingInfo 按目标编码原子写回磁盘，返回最新修改时间与实际写入的编码后字节数。
func SaveTextFileAtomicWithEncodingInfo(absPath, content, encID string) (time.Time, int64, error) {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" || clean == "." {
		return time.Time{}, 0, fmt.Errorf("file path is empty")
	}
	encoded, err := EncodeTextWithEncoding(content, encID)
	if err != nil {
		return time.Time{}, 0, err
	}
	perm := os.FileMode(0o644)
	if info, err := os.Stat(clean); err == nil && !info.IsDir() {
		perm = info.Mode().Perm()
	}
	if err := appcfg.AtomicWriteFile(clean, encoded, perm); err != nil {
		return time.Time{}, 0, err
	}
	if info, err := os.Stat(clean); err == nil {
		return info.ModTime().UTC(), info.Size(), nil
	}
	return time.Now().UTC(), int64(len(encoded)), nil
}

// SaveTextFileAtomicWithEncoding 按目标编码将编辑器内容原子写回磁盘并返回最新修改时间。
func SaveTextFileAtomicWithEncoding(absPath, content, encID string) (time.Time, error) {
	mtime, _, err := SaveTextFileAtomicWithEncodingInfo(absPath, content, encID)
	return mtime, err
}
