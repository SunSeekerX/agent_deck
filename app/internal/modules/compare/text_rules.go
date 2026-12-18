package compare

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// FileFormatSpec mirrors Beyond Compare File Format definitions (masks, grammar rules, conversion).
type FileFormatSpec struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Kind        SessionKind      `json:"kind"`
	Masks       []string         `json:"masks"`
	LineComment string           `json:"lineComment,omitempty"`
	BlockStart  string           `json:"blockStart,omitempty"`
	BlockEnd    string           `json:"blockEnd,omitempty"`
	DefaultEnc  string           `json:"defaultEncoding,omitempty"`
	ConvertMode string           `json:"convertMode,omitempty"` // "" | "docx" | "pdf" | "json_pretty"
	Grammar     []GrammarElement `json:"grammar,omitempty"`
	BuiltIn     bool             `json:"builtIn,omitempty"`
}

// BuiltInFileFormats returns the default Beyond Compare-grade file format catalog.
func BuiltInFileFormats() []FileFormatSpec {
	return []FileFormatSpec{
		{ID: "go", Name: "Go Source", Kind: SessionText, Masks: []string{"*.go"}, LineComment: "//", BlockStart: "/*", BlockEnd: "*/", BuiltIn: true},
		{ID: "c_family", Name: "C / C++ / C# / Java / Rust", Kind: SessionText, Masks: []string{"*.c", "*.h", "*.cpp", "*.hpp", "*.cc", "*.cs", "*.java", "*.rs", "*.swift", "*.kt"}, LineComment: "//", BlockStart: "/*", BlockEnd: "*/", BuiltIn: true},
		{ID: "js_ts", Name: "JavaScript / TypeScript", Kind: SessionText, Masks: []string{"*.js", "*.jsx", "*.ts", "*.tsx", "*.mjs", "*.cjs", "*.css", "*.scss"}, LineComment: "//", BlockStart: "/*", BlockEnd: "*/", BuiltIn: true},
		{ID: "python_shell", Name: "Python / YAML / TOML / Shell", Kind: SessionText, Masks: []string{"*.py", "*.yaml", "*.yml", "*.toml", "*.sh", "*.bash", "*.zsh", "*.ps1", "*.rb", "*.env"}, LineComment: "#", BuiltIn: true},
		{ID: "sql", Name: "SQL Scripts", Kind: SessionText, Masks: []string{"*.sql"}, LineComment: "--", BlockStart: "/*", BlockEnd: "*/", BuiltIn: true},
		{ID: "xml_html", Name: "XML / HTML / SVG", Kind: SessionText, Masks: []string{"*.xml", "*.html", "*.htm", "*.xhtml", "*.csproj", "*.nsi"}, BlockStart: "<!--", BlockEnd: "-->", BuiltIn: true},
		{ID: "json", Name: "JSON / JSONC", Kind: SessionText, Masks: []string{"*.json", "*.jsonc", "*.jsonl"}, LineComment: "//", BlockStart: "/*", BlockEnd: "*/", BuiltIn: true},
		{ID: "ini", Name: "INI / Config", Kind: SessionText, Masks: []string{"*.ini", "*.cfg", "*.conf", "*.properties"}, LineComment: ";", BuiltIn: true},
		{ID: "markdown", Name: "Markdown / Text", Kind: SessionText, Masks: []string{"*.md", "*.markdown", "*.txt", "*.log"}, BuiltIn: true},
		{ID: "docx", Name: "Microsoft Word (.docx)", Kind: SessionText, Masks: []string{"*.docx"}, ConvertMode: "docx", BuiltIn: true},
		{ID: "pdf", Name: "PDF Document (.pdf)", Kind: SessionText, Masks: []string{"*.pdf"}, ConvertMode: "pdf", BuiltIn: true},
		{ID: "table", Name: "CSV / TSV / Excel Data", Kind: SessionTable, Masks: []string{"*.csv", "*.tsv", "*.xlsx"}, BuiltIn: true},
		{ID: "picture", Name: "Images (PNG/JPG/WebP/BMP/GIF)", Kind: SessionPicture, Masks: []string{"*.png", "*.jpg", "*.jpeg", "*.gif", "*.webp", "*.bmp", "*.tif", "*.tiff", "*.ico"}, BuiltIn: true},
		{ID: "audio", Name: "Audio Metadata (MP3/FLAC/WAV)", Kind: SessionMP3, Masks: []string{"*.mp3", "*.flac", "*.wav", "*.ogg", "*.m4a"}, BuiltIn: true},
		{ID: "version", Name: "Executable Version (PE/DLL/ELF)", Kind: SessionVersion, Masks: []string{"*.exe", "*.dll", "*.sys", "*.ocx", "*.so", "*.dylib"}, BuiltIn: true},
		{ID: "registry", Name: "Windows Registry (.reg)", Kind: SessionRegistry, Masks: []string{"*.reg"}, BuiltIn: true},
		{ID: "hex", Name: "Binary / Hex", Kind: SessionHex, Masks: []string{"*.bin", "*.dat", "*.wasm", "*.db", "*.sqlite", "*.sqlite3"}, BuiltIn: true},
	}
}

// MatchFileFormat finds the first matching FileFormatSpec for filename.
func MatchFileFormat(filename string, custom []FileFormatSpec) FileFormatSpec {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(filename)))
	checkList := func(list []FileFormatSpec) (FileFormatSpec, bool) {
		for _, f := range list {
			for _, m := range f.Masks {
				if ok, err := filepath.Match(strings.ToLower(m), base); err == nil && ok {
					return f, true
				}
			}
		}
		return FileFormatSpec{}, false
	}
	if f, ok := checkList(custom); ok {
		return f
	}
	if f, ok := checkList(BuiltInFileFormats()); ok {
		return f
	}
	return FileFormatSpec{ID: "plain", Name: "Plain Text", Kind: SessionText}
}

// SupportedEncodings returns all selectable text encodings in canonical order.
func SupportedEncodings() []string {
	return []string{
		"auto",
		"utf-8",
		"utf-8-bom",
		"utf-16le",
		"utf-16be",
		"gb18030",
		"gbk",
		"shift-jis",
		"euc-kr",
		"windows-1252",
		"iso-8859-1",
	}
}

// LineEndingStyle identifies dominant line endings in a text buffer.
type LineEndingStyle string

const (
	EOLUnknown LineEndingStyle = "none"
	EOLLF      LineEndingStyle = "LF"
	EOLCRLF    LineEndingStyle = "CRLF"
	EOLCR      LineEndingStyle = "CR"
	EOLMixed   LineEndingStyle = "Mixed"
)

// DetectLineEnding inspects a text string and returns its line-ending convention.
func DetectLineEnding(text string) LineEndingStyle {
	var crlf, lf, cr int
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				crlf++
				i++
			} else {
				cr++
			}
		case '\n':
			lf++
		}
	}
	kinds := 0
	if crlf > 0 {
		kinds++
	}
	if lf > 0 {
		kinds++
	}
	if cr > 0 {
		kinds++
	}
	if kinds == 0 {
		return EOLUnknown
	}
	if kinds > 1 {
		return EOLMixed
	}
	if crlf > 0 {
		return EOLCRLF
	}
	if cr > 0 {
		return EOLCR
	}
	return EOLLF
}

// ConvertLineEndings converts all line breaks in text to target (LF, CRLF, CR).
func ConvertLineEndings(text string, target LineEndingStyle) string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	switch target {
	case EOLCRLF:
		return strings.ReplaceAll(norm, "\n", "\r\n")
	case EOLCR:
		return strings.ReplaceAll(norm, "\n", "\r")
	default:
		return norm
	}
}

// DecodeTextWithEncoding decodes raw bytes using an explicit encoding or auto-detection.
func DecodeTextWithEncoding(raw []byte, encName string) (text string, detected string) {
	if len(raw) == 0 {
		return "", "utf-8"
	}
	enc := strings.ToLower(strings.TrimSpace(encName))
	if enc == "" || enc == "auto" {
		switch {
		case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
			return string(raw[3:]), "utf-8-bom"
		case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
			return decodeUTF16(raw[2:], true), "utf-16le"
		case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
			return decodeUTF16(raw[2:], false), "utf-16be"
		case isLikelyUTF16LE(raw):
			return decodeUTF16(raw, true), "utf-16le-no-bom"
		case isLikelyUTF16BE(raw):
			return decodeUTF16(raw, false), "utf-16be-no-bom"
		case utf8.Valid(raw):
			return string(raw), "utf-8"
		default:
			// Heuristic: check for null-byte cadence (UTF-16 without BOM), else try GB18030 then Windows-1252.
			if dec, name, ok := legacyText(raw); ok {
				return dec, name
			}
			return string(raw), "utf-8"
		}
	}

	switch enc {
	case "utf-8":
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
			return string(raw[3:]), "utf-8"
		}
		return string(raw), "utf-8"
	case "utf-8-bom":
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
			return string(raw[3:]), "utf-8-bom"
		}
		return string(raw), "utf-8-bom"
	case "utf-16le":
		if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
			raw = raw[2:]
		}
		return decodeUTF16(raw, true), "utf-16le"
	case "utf-16be":
		if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
			raw = raw[2:]
		}
		return decodeUTF16(raw, false), "utf-16be"
	case "gbk":
		if dec, ok := decodeWithXText(raw, simplifiedchinese.GBK); ok {
			return dec, "gbk"
		}
	case "gb18030":
		if dec, ok := decodeWithXText(raw, simplifiedchinese.GB18030); ok {
			return dec, "gb18030"
		}
	case "shift-jis":
		if dec, ok := decodeWithXText(raw, japanese.ShiftJIS); ok {
			return dec, "shift-jis"
		}
	case "euc-kr":
		if dec, ok := decodeWithXText(raw, korean.EUCKR); ok {
			return dec, "euc-kr"
		}
	case "windows-1252":
		if dec, ok := decodeWithXText(raw, charmap.Windows1252); ok {
			return dec, "windows-1252"
		}
	case "iso-8859-1", "latin1":
		if dec, ok := decodeWithXText(raw, charmap.ISO8859_1); ok {
			return dec, "iso-8859-1"
		}
	}
	return string(raw), "utf-8"
}

// EncodeTextWithEncoding encodes text back into raw bytes using the selected target encoding.
func EncodeTextWithEncoding(text string, encName string) []byte {
	b, _ := EncodeTextChecked(text, encName)
	return b
}
func EncodeTextChecked(text string, encName string) ([]byte, error) {
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("invalid text")
	}
	if text == "" {
		switch encName {
		case "utf-8-bom", "utf-16le", "utf-16be":
		default:
			return []byte{}, nil
		}
	}
	b := encodeText(text, encName)
	if b == nil {
		return nil, fmt.Errorf("content cannot be encoded as %s", encName)
	}
	return b, nil
}
func encodeText(text string, encName string) []byte {
	enc := strings.ToLower(strings.TrimSpace(encName))
	switch enc {
	case "", "auto", "utf-8":
		return []byte(text)
	case "utf-8-bom":
		out := make([]byte, 0, len(text)+3)
		out = append(out, 0xEF, 0xBB, 0xBF)
		return append(out, text...)
	case "utf-16le-no-bom":
		return encodeUTF16(text, true)[2:]
	case "utf-16be-no-bom":
		return encodeUTF16(text, false)[2:]
	case "utf-16le":
		return encodeUTF16(text, true)
	case "utf-16be":
		return encodeUTF16(text, false)
	case "gbk":
		if b, ok := encodeWithXText(text, simplifiedchinese.GBK); ok {
			return b
		}
	case "gb18030":
		if b, ok := encodeWithXText(text, simplifiedchinese.GB18030); ok {
			return b
		}
	case "shift-jis":
		if b, ok := encodeWithXText(text, japanese.ShiftJIS); ok {
			return b
		}
	case "euc-kr":
		if b, ok := encodeWithXText(text, korean.EUCKR); ok {
			return b
		}
	case "windows-1252":
		if b, ok := encodeWithXText(text, charmap.Windows1252); ok {
			return b
		}
	case "iso-8859-1", "latin1":
		if b, ok := encodeWithXText(text, charmap.ISO8859_1); ok {
			return b
		}
	}
	return nil
}

func decodeWithXText(raw []byte, enc encoding.Encoding) (string, bool) {
	b, _, err := transform.Bytes(enc.NewDecoder(), raw)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func encodeWithXText(text string, enc encoding.Encoding) ([]byte, bool) {
	b, _, err := transform.Bytes(enc.NewEncoder(), []byte(text))
	if err != nil {
		return nil, false
	}
	return b, true
}

func decodeUTF16(raw []byte, le bool) string {
	n := len(raw) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		if le {
			u16[i] = binary.LittleEndian.Uint16(raw[i*2:])
		} else {
			u16[i] = binary.BigEndian.Uint16(raw[i*2:])
		}
	}
	return string(utf16.Decode(u16))
}

func encodeUTF16(text string, le bool) []byte {
	u16 := utf16.Encode([]rune(text))
	out := make([]byte, 2+len(u16)*2)
	if le {
		out[0], out[1] = 0xFF, 0xFE
		for i, v := range u16 {
			binary.LittleEndian.PutUint16(out[2+i*2:], v)
		}
	} else {
		out[0], out[1] = 0xFE, 0xFF
		for i, v := range u16 {
			binary.BigEndian.PutUint16(out[2+i*2:], v)
		}
	}
	return out
}

func isLikelyUTF16LE(raw []byte) bool {
	sample := min(len(raw), 512)
	if sample < 4 || len(raw)%2 != 0 {
		return false
	}
	oddZero, evenZero := 0, 0
	for i := 0; i+1 < sample; i += 2 {
		if raw[i] == 0 {
			evenZero++
		}
		if raw[i+1] == 0 {
			oddZero++
		}
	}
	return oddZero > sample/6 && evenZero*4 < oddZero
}

// ExtractDocumentText converts DOCX or PDF bytes into comparable plain text (matching BC Pro document conversion).
func ExtractDocumentText(filename string, raw []byte, encName string) (text string, detected string) {
	low := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case strings.HasSuffix(low, ".docx"):
		if txt, ok := extractDOCXText(raw); ok {
			return txt, "docx-xml"
		}
	case strings.HasSuffix(low, ".pdf"):
		if txt, ok := extractPDFTextPureGo(raw); ok {
			return txt, "pdf-text"
		}
	}
	return DecodeTextWithEncoding(raw, encName)
}

func extractDOCXText(raw []byte) (string, bool) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", false
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", false
		}
		defer rc.Close()
		dec := xml.NewDecoder(rc)
		var out strings.Builder
		var para strings.Builder
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "tab":
					para.WriteByte('\t')
				case "br":
					para.WriteByte('\n')
				}
			case xml.CharData:
				para.Write(t)
			case xml.EndElement:
				if t.Name.Local == "p" {
					out.WriteString(para.String())
					out.WriteByte('\n')
					para.Reset()
				}
			}
		}
		if para.Len() > 0 {
			out.WriteString(para.String())
		}
		return out.String(), true
	}
	return "", false
}

// extractPDFTextPureGo extracts text operators (Tj / TJ) from uncompressed and FlateDecode PDF content streams.
func extractPDFTextPureGo(raw []byte) (string, bool) {
	if !bytes.HasPrefix(raw, []byte("%PDF-")) {
		return "", false
	}
	var out strings.Builder
	extractFromStream := func(stream []byte) {
		inBT := false
		for i := 0; i < len(stream); i++ {
			if !inBT {
				if i+2 <= len(stream) && stream[i] == 'B' && stream[i+1] == 'T' &&
					(i == 0 || isPDFDelim(stream[i-1])) && (i+2 == len(stream) || isPDFDelim(stream[i+2])) {
					inBT = true
					i++
				}
				continue
			}
			if i+2 <= len(stream) && stream[i] == 'E' && stream[i+1] == 'T' &&
				isPDFDelim(stream[i-1]) && (i+2 == len(stream) || isPDFDelim(stream[i+2])) {
				inBT = false
				if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
				i++
				continue
			}
			if stream[i] == '(' {
				var s strings.Builder
				depth := 1
				i++
				for i < len(stream) && depth > 0 {
					c := stream[i]
					if c == '\\' && i+1 < len(stream) {
						i++
						switch stream[i] {
						case 'n':
							s.WriteByte('\n')
						case 'r':
							s.WriteByte('\r')
						case 't':
							s.WriteByte('\t')
						default:
							s.WriteByte(stream[i])
						}
					} else if c == '(' {
						depth++
						s.WriteByte(c)
					} else if c == ')' {
						depth--
						if depth > 0 {
							s.WriteByte(c)
						}
					} else if c >= 0x20 && c <= 0x7e {
						s.WriteByte(c)
					}
					i++
				}
				i--
				if s.Len() > 0 {
					out.WriteString(s.String())
				}
			}
		}
	}

	// Scan stream ... endstream blocks.
	pos := 0
	for {
		idx := bytes.Index(raw[pos:], []byte("stream"))
		if idx < 0 {
			break
		}
		start := pos + idx + len("stream")
		if start < len(raw) && raw[start] == '\r' {
			start++
		}
		if start < len(raw) && raw[start] == '\n' {
			start++
		}
		endIdx := bytes.Index(raw[start:], []byte("endstream"))
		if endIdx < 0 {
			break
		}
		chunk := raw[start : start+endIdx]
		pos = start + endIdx + len("endstream")
		// Try zlib inflate first, else treat as raw PDF content stream.
		if zr, err := zlib.NewReader(bytes.NewReader(chunk)); err == nil {
			dec, derr := io.ReadAll(io.LimitReader(zr, 8*1024*1024))
			_ = zr.Close()
			if derr == nil && len(dec) > 0 {
				extractFromStream(dec)
				continue
			}
		}
		extractFromStream(chunk)
	}
	res := strings.TrimSpace(out.String())
	if res == "" {
		return "", false
	}
	return res + "\n", true
}

func isPDFDelim(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '/' || b == '[' || b == ']' || b == '(' || b == ')'
}

// --- Text Line Normalizer (Importance / Grammar / Replacement Rules) ---

var (
	reQuotedStrings = regexp.MustCompile(`"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'`)
	reMultiSpace    = regexp.MustCompile(`[ \t]+`)
)

type compiledTextRules struct {
	cfg            TextRuleConfig
	format         FileFormatSpec
	unimportantRes []*regexp.Regexp
	replacements   []compiledReplacement
}

type compiledReplacement struct {
	find        string
	replace     string
	re          *regexp.Regexp
	caseSens    bool
	unimportant bool
}

func compileTextRules(cfg TextRuleConfig, filename string) *compiledTextRules {
	tr := &compiledTextRules{
		cfg:    cfg,
		format: MatchFileFormat(filename, cfg.CustomFormats),
	}
	if cfg.FormatID != "" {
		for _, bf := range append(append([]FileFormatSpec(nil), cfg.CustomFormats...), BuiltInFileFormats()...) {
			if bf.ID == cfg.FormatID {
				tr.format = bf
				break
			}
		}
	}
	for _, pat := range cfg.CustomUnimportantRe {
		if p := strings.TrimSpace(pat); p != "" {
			if re, err := regexp.Compile(p); err == nil {
				tr.unimportantRes = append(tr.unimportantRes, re)
			}
		}
	}
	for _, rep := range cfg.Replacements {
		if !rep.Enabled || rep.Find == "" {
			continue
		}
		cr := compiledReplacement{
			find:        rep.Find,
			replace:     rep.Replace,
			caseSens:    rep.CaseSens,
			unimportant: rep.Unimportant,
		}
		if rep.Regex {
			flags := ""
			if !rep.CaseSens {
				flags = "(?i)"
			}
			if re, err := regexp.Compile(flags + rep.Find); err == nil {
				cr.re = re
			}
		}
		tr.replacements = append(tr.replacements, cr)
	}
	return tr
}

// normalizeLine produces the comparison key for a single line given grammar/importance rules.
func (tr *compiledTextRules) normalizeLine(line string, isLeft bool) string {
	s := line
	if tr.cfg.IgnoreLineEndings {
		s = strings.TrimRight(s, "\r")
	}
	if isLeft && len(tr.replacements) > 0 {
		for _, rep := range tr.replacements {
			if rep.re != nil {
				s = rep.re.ReplaceAllString(s, rep.replace)
			} else if rep.caseSens {
				s = strings.ReplaceAll(s, rep.find, rep.replace)
			} else {
				// Case-insensitive literal replace.
				if re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(rep.find)); err == nil {
					s = re.ReplaceAllString(s, rep.replace)
				}
			}
		}
	}

	if tr.cfg.IgnoreStrings {
		s = reQuotedStrings.ReplaceAllString(s, `""`)
	}
	for _, re := range tr.unimportantRes {
		s = re.ReplaceAllString(s, "")
	}
	if tr.cfg.IgnoreAllWS {
		s = reMultiSpace.ReplaceAllString(strings.TrimSpace(s), "")
	} else {
		if tr.cfg.IgnoreLeadingWS {
			s = strings.TrimLeft(s, " \t")
		}
		if tr.cfg.IgnoreTrailingWS {
			s = strings.TrimRight(s, " \t")
		}
	}
	if tr.cfg.IgnoreCase {
		s = strings.ToLower(s)
	}
	return s
}

func isLikelyUTF16BE(raw []byte) bool {
	if len(raw) < 4 || len(raw)%2 != 0 {
		return false
	}
	sample := min(len(raw), 512)
	even, odd := 0, 0
	for i := 0; i < sample; i += 2 {
		if raw[i] == 0 {
			even++
		}
		if raw[i+1] == 0 {
			odd++
		}
	}
	return even > sample/6 && odd*4 < even
}

func legacyText(raw []byte) (string, string, bool) {
	best := -1 << 30
	var text, name string
	for _, candidate := range []struct {
		enc  encoding.Encoding
		name string
	}{
		{simplifiedchinese.GB18030, "gb18030"}, {japanese.ShiftJIS, "shift-jis"}, {korean.EUCKR, "euc-kr"}, {charmap.Windows1252, "windows-1252"}, {charmap.ISO8859_1, "latin1"},
	} {
		dec, ok := decodeWithXText(raw, candidate.enc)
		if !ok || strings.ContainsRune(dec, utf8.RuneError) {
			continue
		}
		b, ok := encodeWithXText(dec, candidate.enc)
		if !ok || !bytes.Equal(b, raw) {
			continue
		}
		score := 0
		for _, r := range dec {
			if r < 128 {
				continue
			}
			switch {
			case unicode.Is(unicode.Hiragana, r) || r >= 0x30a0 && r <= 0x30ff:
				score += 6
			case unicode.Is(unicode.Hangul, r):
				score += 4
			case unicode.Is(unicode.Han, r):
				score += 3
			case unicode.Is(unicode.Latin, r):
				score++
			case unicode.IsControl(r):
				score -= 10
			}
		}
		if score > best {
			best = score
			text, name = dec, candidate.name
		}
	}
	return text, name, name != ""
}

func (tr *compiledTextRules) normalizeLines(lines []string, left bool) []string {
	keys := make([]string, len(lines))
	block := false
	for i, line := range lines {
		if tr.cfg.IgnoreComments {
			line = removeComments(line, tr.format, &block)
		}
		keys[i] = tr.normalizeLine(line, left)
	}
	return keys
}
func removeComments(line string, f FileFormatSpec, block *bool) string {
	var out strings.Builder
	quote := byte(0)
	for i := 0; i < len(line); {
		if *block {
			if f.BlockEnd == "" {
				return out.String()
			}
			j := strings.Index(line[i:], f.BlockEnd)
			if j < 0 {
				break
			}
			i += j + len(f.BlockEnd)
			*block = false
			continue
		}
		if quote == 0 {
			if f.LineComment != "" && strings.HasPrefix(line[i:], f.LineComment) {
				break
			}
			if f.BlockStart != "" && f.BlockEnd != "" && strings.HasPrefix(line[i:], f.BlockStart) {
				*block = true
				i += len(f.BlockStart)
				continue
			}
			if line[i] == '"' || line[i] == '\'' || line[i] == 96 {
				quote = line[i]
			}
		} else if line[i] == '\\' && i+1 < len(line) {
			out.WriteByte(line[i])
			i++
		} else if line[i] == quote {
			quote = 0
		}
		out.WriteByte(line[i])
		i++
	}
	return out.String()
}
