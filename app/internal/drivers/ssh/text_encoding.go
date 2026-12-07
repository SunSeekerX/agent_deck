package sshcore

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	xunicode "golang.org/x/text/encoding/unicode"
)

// DecodeImportBytes 自动探测常见文本编码（UTF-8 / BOM / UTF-16 LE&BE / GB18030 / Big5 / Shift_JIS / EUC-KR / Windows-1252）
// 并无损转换为合法 UTF-8 字符串，避免 MobaXterm/PuTTY/Xshell 等 Windows 本地编码文件乱码或触发 Turso UTF-8 校验报错。
func DecodeImportBytes(raw []byte) (string, string) {
	return decodeImportBytesWithPreferred(raw, systemANSIEncoding())
}

func decodeImportBytesWithPreferred(raw []byte, preferredANSI string) (string, string) {
	if len(raw) == 0 {
		return "", "UTF-8"
	}

	// 1. UTF-8 BOM
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		body := raw[3:]
		if utf8.Valid(body) && bytes.IndexByte(body, 0) < 0 {
			return string(body), "UTF-8"
		}
		raw = body
	}

	// 2. UTF-16 LE / BE BOM
	if len(raw) >= 2 {
		if raw[0] == 0xFF && raw[1] == 0xFE {
			if dec, err := decodeWithEncoding(raw, xunicode.UTF16(xunicode.LittleEndian, xunicode.UseBOM)); err == nil {
				return sanitizeImportedText(dec), "UTF-16 LE"
			}
		}
		if raw[0] == 0xFE && raw[1] == 0xFF {
			if dec, err := decodeWithEncoding(raw, xunicode.UTF16(xunicode.BigEndian, xunicode.UseBOM)); err == nil {
				return sanitizeImportedText(dec), "UTF-16 BE"
			}
		}
	}

	// 3. 无 BOM 的 UTF-16 启发式检测（如部分 Windows 注册表/工具导出文件）
	if endian, ok := detectBOMlessUTF16(raw); ok {
		if dec, err := decodeWithEncoding(raw, xunicode.UTF16(endian, xunicode.IgnoreBOM)); err == nil {
			if endian == xunicode.LittleEndian {
				return sanitizeImportedText(dec), "UTF-16 LE"
			}
			return sanitizeImportedText(dec), "UTF-16 BE"
		}
	}

	// 4. 合法 UTF-8 零转换快路径
	if utf8.Valid(raw) {
		if bytes.IndexByte(raw, 0) < 0 {
			return string(raw), "UTF-8"
		}
		return sanitizeImportedText(string(raw)), "UTF-8"
	}

	// 5. 非 UTF-8 传统编码打分自动选择（提取含非 ASCII 行的代表性样本加速大文件探测）
	sample := extractEncodingSample(raw, 32*1024)
	type encCand struct {
		name      string
		enc       encoding.Encoding
		gbBonus   bool
		big5Bonus bool
		eucKR     bool
	}
	cands := []encCand{
		{name: "GB18030", enc: simplifiedchinese.GB18030, gbBonus: true},
		{name: "Big5", enc: traditionalchinese.Big5, big5Bonus: true},
		{name: "Shift_JIS", enc: japanese.ShiftJIS},
		{name: "EUC-KR", enc: korean.EUCKR, eucKR: true},
		{name: "Windows-1252", enc: charmap.Windows1252},
	}

	bestIdx := 0
	bestScore := -1 << 30
	for i, c := range cands {
		decSample, err := decodeWithEncoding(sample, c.enc)
		if err != nil {
			continue
		}
		score := scoreDecodedSample(decSample, sample, c.gbBonus, c.big5Bonus, c.eucKR, preferredANSI != "" && c.name == preferredANSI)
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}

	chosen := cands[bestIdx]
	if dec, err := decodeWithEncoding(raw, chosen.enc); err == nil {
		return sanitizeImportedText(dec), chosen.name
	}
	return sanitizeImportedText(string(raw)), "UTF-8"
}

// DecodeImportString 对已经读成 string 的待导入内容做编码检测与修复。
// 若输入已是干净 UTF-8，零分配直接返回。
func DecodeImportString(s string) (string, string) {
	if s == "" {
		return "", "UTF-8"
	}
	if !strings.HasPrefix(s, "\uFEFF") &&
		!strings.HasPrefix(s, "\xff\xfe") &&
		!strings.HasPrefix(s, "\xfe\xff") &&
		strings.IndexByte(s, 0) < 0 &&
		utf8.ValidString(s) {
		return s, "UTF-8"
	}
	return DecodeImportBytes([]byte(s))
}

// sanitizeDBText 确保写入 Turso Rust 核心库的文本为合法 UTF-8 且不含 NUL 字节。
// 合法字符串走零分配快路径。
func sanitizeDBText(s string) string {
	if s == "" {
		return ""
	}
	hasNul := strings.IndexByte(s, 0) >= 0
	if !hasNul && utf8.ValidString(s) {
		return s
	}
	if hasNul {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	return s
}

func sanitizeImportedText(s string) string {
	s = strings.TrimPrefix(s, "\uFEFF")
	return sanitizeDBText(s)
}

func decodeWithEncoding(raw []byte, enc encoding.Encoding) (string, error) {
	out, err := enc.NewDecoder().Bytes(raw)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func detectBOMlessUTF16(raw []byte) (xunicode.Endianness, bool) {
	if len(raw) < 4 || bytes.IndexByte(raw, 0) < 0 {
		return xunicode.LittleEndian, false
	}
	n := min(len(raw), 4096)
	pairs := n / 2
	if pairs < 2 {
		return xunicode.LittleEndian, false
	}
	evenNul := 0
	oddNul := 0
	for i := 0; i < pairs*2; i += 2 {
		if raw[i] == 0 {
			evenNul++
		}
		if raw[i+1] == 0 {
			oddNul++
		}
	}
	if oddNul*5 >= pairs && evenNul*20 <= pairs {
		return xunicode.LittleEndian, true
	}
	if evenNul*5 >= pairs && oddNul*20 <= pairs {
		return xunicode.BigEndian, true
	}
	return xunicode.LittleEndian, false
}

func extractEncodingSample(raw []byte, maxBytes int) []byte {
	if len(raw) <= maxBytes {
		return raw
	}
	// 优先收集包含非 ASCII 字节的行，确保大文件中后部的中文/多字节内容充分参与编码打分
	var buf bytes.Buffer
	buf.Grow(maxBytes)
	start := 0
	for start < len(raw) && buf.Len() < maxBytes {
		end := bytes.IndexByte(raw[start:], '\n')
		if end < 0 {
			end = len(raw)
		} else {
			end = start + end + 1
		}
		line := raw[start:end]
		hasHigh := false
		for _, b := range line {
			if b >= 0x80 {
				hasHigh = true
				break
			}
		}
		if hasHigh {
			remain := maxBytes - buf.Len()
			if len(line) > remain {
				line = line[:remain]
			}
			buf.Write(line)
		}
		start = end
	}
	if buf.Len() == 0 {
		return raw[:maxBytes]
	}
	return buf.Bytes()
}

func scoreDecodedSample(decoded string, raw []byte, gbBonus, big5Bonus, isEUCKR, isSystemACP bool) int {
	score := 0
	nonASCII := 0
	runeErrors := 0
	cjkCount := 0
	hangulCount := 0
	for _, r := range decoded {
		if r < 0x80 {
			if r < 0x20 && r != '\r' && r != '\n' && r != '\t' {
				score -= 250
			}
			continue
		}
		nonASCII++
		switch {
		case r == utf8.RuneError:
			runeErrors++
			score -= 1000
		case r >= 0x80 && r <= 0x9F:
			score -= 300
		case r >= 0xE000 && r <= 0xF8FF:
			// 私用区极少出现在正常会话配置中，往往是错编码副产物
			score -= 180
		case r >= 0xFF61 && r <= 0xFF9F:
			// 半角片假名常是 GBK/Big5 误解为 Shift_JIS 的典型症状
			score -= 60
		case (r >= 0x3040 && r <= 0x309F) || (r >= 0x30A0 && r <= 0x30FF):
			// 全角日文平/片假名
			score += 30
		case r >= 0xAC00 && r <= 0xD7AF:
			// 现代韩文音节（与 GB2312 0xB0A1..0xC8FE 字节重叠，避免压倒常用汉字）
			hangulCount++
			score += 24
		case r >= 0x4E00 && r <= 0x9FFF:
			// 常用 CJK 统一表意文字
			cjkCount++
			score += 24
		case (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF01 && r <= 0xFF5E):
			// 全角标点与全角 ASCII
			score += 14
		case unicode.IsLetter(r):
			// 西欧/拉丁等合法字母（Windows-1252 在其他多字节编码报错时凭 0 错误胜出）
			score += 8
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			score += 1
		default:
			score -= 25
		}
	}
	if nonASCII == 0 {
		return 0
	}
	// GBK 汉字在 0xCA..0xFD 区间落入 EUC-KR 时会变成夹杂生僻 Hanja 汉字的混合串，而真韩文会话名几乎不混用 Hanja
	if isEUCKR && hangulCount > 0 && cjkCount > 0 {
		score -= cjkCount * 30
	}
	// 当 Windows 本机默认 ANSI 代码页解码零替换错误时给予温和先验加权，打破 GBK / Big5 / EUC-KR 同构字节重叠歧义
	if isSystemACP && runeErrors == 0 {
		score += nonASCII * 4
	}
	// 区分简体 GB2312 常用区（0xB0..0xF7 + 0xA1..0xFE）与 GBK 罕见扩展区（0x81..0xA0，恰为 Shift_JIS 常见首字节区间）
	if gbBonus || big5Bonus {
		gbPrimaryPairs := 0
		gbRareLeadPairs := 0
		big5PrimaryPairs := 0
		for i := 0; i+1 < len(raw); i++ {
			b1, b2 := raw[i], raw[i+1]
			if b1 < 0x80 {
				continue
			}
			if b1 >= 0xB0 && b1 <= 0xD7 && b2 >= 0xA1 && b2 <= 0xFE {
				gbPrimaryPairs++
			} else if b1 >= 0x81 && b1 <= 0xA0 && b2 >= 0x40 && b2 <= 0xFE {
				gbRareLeadPairs++
			}
			if b1 >= 0xA4 && b1 <= 0xC6 && ((b2 >= 0x40 && b2 <= 0x7E) || (b2 >= 0xA1 && b2 <= 0xFE)) {
				big5PrimaryPairs++
			}
			i++
		}
		if gbBonus {
			score += gbPrimaryPairs * 3
			score -= gbRareLeadPairs * 14
		}
		if big5Bonus && big5PrimaryPairs > gbPrimaryPairs {
			score += (big5PrimaryPairs - gbPrimaryPairs) * 3
		}
	}
	return score
}
