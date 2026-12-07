package uikit

import (
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// FormatRTF is the Windows registered clipboard format name for Rich Text Format (CF_RTF).
const FormatRTF transfer.Format = "Rich Text Format"

type rgbColor struct {
	r, g, b uint8
	set     bool
}

func (c rgbColor) hex() string {
	return fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b)
}

func (c rgbColor) rgbKey() [3]uint8 {
	return [3]uint8{c.r, c.g, c.b}
}

type ansiStyle struct {
	fg        rgbColor
	bg        rgbColor
	bold      bool
	italic    bool
	underline bool
	strike    bool
	reverse   bool
}

type ansiRun struct {
	text  string
	style ansiStyle
}

type resolvedRun struct {
	text      string
	fg        rgbColor
	bg        rgbColor
	bold      bool
	italic    bool
	underline bool
	strike    bool
}

// Standard 16-color Campbell terminal palette for ANSI SGR 30..37, 40..47, 90..97, 100..107.
var ansiBase16Palette = [16]rgbColor{
	{0x0C, 0x0C, 0x0C, true}, // 0 Black
	{0xC5, 0x0F, 0x1F, true}, // 1 Red
	{0x13, 0xA1, 0x0E, true}, // 2 Green
	{0xC1, 0x9C, 0x00, true}, // 3 Yellow
	{0x00, 0x37, 0xDA, true}, // 4 Blue
	{0x88, 0x17, 0x98, true}, // 5 Magenta
	{0x3A, 0x96, 0xDD, true}, // 6 Cyan
	{0xCC, 0xCC, 0xCC, true}, // 7 White
	{0x76, 0x76, 0x76, true}, // 8 Bright Black
	{0xE7, 0x48, 0x56, true}, // 9 Bright Red
	{0x16, 0xC6, 0x0C, true}, // 10 Bright Green
	{0xF9, 0xF1, 0xA5, true}, // 11 Bright Yellow
	{0x3B, 0x78, 0xFF, true}, // 12 Bright Blue
	{0xB4, 0x00, 0x9E, true}, // 13 Bright Magenta
	{0x61, 0xD6, 0xD6, true}, // 14 Bright Cyan
	{0xF2, 0xF2, 0xF2, true}, // 15 Bright White
}

var ansiCubeLevels = [6]uint8{0, 95, 135, 175, 215, 255}

func ansi256Color(idx int) rgbColor {
	if idx < 0 {
		idx = 0
	}
	if idx > 255 {
		idx = 255
	}
	if idx < 16 {
		return ansiBase16Palette[idx]
	}
	if idx < 232 {
		c := idx - 16
		r := ansiCubeLevels[c/36]
		g := ansiCubeLevels[(c/6)%6]
		b := ansiCubeLevels[c%6]
		return rgbColor{r, g, b, true}
	}
	gray := uint8(8 + (idx-232)*10)
	return rgbColor{gray, gray, gray, true}
}

func parseCSSColor(raw string, fallback rgbColor) rgbColor {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	if strings.HasPrefix(s, "#") {
		hex := s[1:]
		if len(hex) == 3 {
			r, err1 := strconv.ParseUint(string([]byte{hex[0], hex[0]}), 16, 8)
			g, err2 := strconv.ParseUint(string([]byte{hex[1], hex[1]}), 16, 8)
			b, err3 := strconv.ParseUint(string([]byte{hex[2], hex[2]}), 16, 8)
			if err1 == nil && err2 == nil && err3 == nil {
				return rgbColor{uint8(r), uint8(g), uint8(b), true}
			}
		} else if len(hex) == 6 || len(hex) == 8 {
			r, err1 := strconv.ParseUint(hex[0:2], 16, 8)
			g, err2 := strconv.ParseUint(hex[2:4], 16, 8)
			b, err3 := strconv.ParseUint(hex[4:6], 16, 8)
			if err1 == nil && err2 == nil && err3 == nil {
				return rgbColor{uint8(r), uint8(g), uint8(b), true}
			}
		}
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "rgb(") && strings.HasSuffix(low, ")") {
		parts := strings.Split(low[4:len(low)-1], ",")
		if len(parts) >= 3 {
			r, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			g, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			b, err3 := strconv.Atoi(strings.TrimSpace(parts[2]))
			if err1 == nil && err2 == nil && err3 == nil {
				return rgbColor{clampU8(r), clampU8(g), clampU8(b), true}
			}
		}
	}
	return fallback
}

func clampU8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// skipEscapeSequence advances past an ANSI escape sequence starting at input[i] == 0x1b.
// It returns the next byte index, whether the sequence was a CSI SGR ('m') sequence, and the raw SGR params.
func skipEscapeSequence(input string, i int) (next int, isSGR bool, sgrParams string) {
	n := len(input)
	if i+1 >= n {
		return n, false, ""
	}
	switch input[i+1] {
	case '[': // CSI: ESC [ params intermediates final
		j := i + 2
		paramStart := j
		for j < n && input[j] >= 0x30 && input[j] <= 0x3F {
			j++
		}
		paramEnd := j
		for j < n && input[j] >= 0x20 && input[j] <= 0x2F {
			j++
		}
		if j < n && input[j] >= 0x40 && input[j] <= 0x7E {
			final := input[j]
			if final == 'm' && paramEnd == j {
				return j + 1, true, input[paramStart:paramEnd]
			}
			return j + 1, false, ""
		}
		return j, false, ""

	case ']': // OSC: terminated by BEL (0x07) or ST (ESC \)
		j := i + 2
		for j < n {
			if input[j] == 0x07 {
				return j + 1, false, ""
			}
			if input[j] == 0x1b && j+1 < n && input[j+1] == '\\' {
				return j + 2, false, ""
			}
			j++
		}
		return n, false, ""

	case 'P', 'X', '^', '_': // DCS / SOS / PM / APC: terminated by ST (ESC \)
		j := i + 2
		for j < n {
			if input[j] == 0x1b && j+1 < n && input[j+1] == '\\' {
				return j + 2, false, ""
			}
			j++
		}
		return n, false, ""

	case '(', ')', '*', '+': // Character set designation (3 bytes)
		if i+2 < n {
			return i + 3, false, ""
		}
		return n, false, ""

	default:
		return i + 2, false, ""
	}
}

// StripANSI removes all ANSI CSI/OSC/DCS/ESC escape sequences and returns plain UTF-8 text.
func StripANSI(ansi string) string {
	if !strings.ContainsRune(ansi, '\x1b') {
		return ansi
	}
	var b strings.Builder
	b.Grow(len(ansi))
	segStart := 0
	for i := 0; i < len(ansi); {
		if ansi[i] != 0x1b {
			i++
			continue
		}
		if i > segStart {
			b.WriteString(ansi[segStart:i])
		}
		next, _, _ := skipEscapeSequence(ansi, i)
		i = next
		segStart = i
	}
	if segStart < len(ansi) {
		b.WriteString(ansi[segStart:])
	}
	return b.String()
}

func applySGR(st *ansiStyle, params string) {
	if params == "" {
		*st = ansiStyle{}
		return
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		tok := parts[i]
		if tok == "" {
			*st = ansiStyle{}
			continue
		}
		if strings.ContainsRune(tok, ':') {
			applyColonSGR(st, tok)
			continue
		}
		code, err := strconv.Atoi(tok)
		if err != nil {
			continue
		}
		switch {
		case code == 0:
			*st = ansiStyle{}
		case code == 1:
			st.bold = true
		case code == 22:
			st.bold = false
		case code == 3:
			st.italic = true
		case code == 23:
			st.italic = false
		case code == 4:
			st.underline = true
		case code == 24:
			st.underline = false
		case code == 7:
			st.reverse = true
		case code == 27:
			st.reverse = false
		case code == 9:
			st.strike = true
		case code == 29:
			st.strike = false
		case code >= 30 && code <= 37:
			st.fg = ansiBase16Palette[code-30]
		case code == 39:
			st.fg = rgbColor{}
		case code >= 40 && code <= 47:
			st.bg = ansiBase16Palette[code-40]
		case code == 49:
			st.bg = rgbColor{}
		case code >= 90 && code <= 97:
			st.fg = ansiBase16Palette[8+(code-90)]
		case code >= 100 && code <= 107:
			st.bg = ansiBase16Palette[8+(code-100)]
		case code == 38 || code == 48:
			isFG := code == 38
			if i+1 >= len(parts) {
				continue
			}
			mode, merr := strconv.Atoi(parts[i+1])
			if merr != nil {
				continue
			}
			if mode == 5 && i+2 < len(parts) {
				if idx, ierr := strconv.Atoi(parts[i+2]); ierr == nil {
					col := ansi256Color(idx)
					if isFG {
						st.fg = col
					} else {
						st.bg = col
					}
				}
				i += 2
			} else if mode == 2 && i+4 < len(parts) {
				r, err1 := strconv.Atoi(parts[i+2])
				g, err2 := strconv.Atoi(parts[i+3])
				b, err3 := strconv.Atoi(parts[i+4])
				if err1 == nil && err2 == nil && err3 == nil {
					col := rgbColor{clampU8(r), clampU8(g), clampU8(b), true}
					if isFG {
						st.fg = col
					} else {
						st.bg = col
					}
				}
				i += 4
			}
		}
	}
}

func applyColonSGR(st *ansiStyle, tok string) {
	sub := strings.Split(tok, ":")
	if len(sub) < 2 {
		return
	}
	code, err := strconv.Atoi(sub[0])
	if err != nil {
		return
	}
	if code == 4 {
		st.underline = sub[1] != "0"
		return
	}
	if code != 38 && code != 48 {
		return
	}
	isFG := code == 38
	mode, merr := strconv.Atoi(sub[1])
	if merr != nil {
		return
	}
	var col rgbColor
	switch {
	case mode == 5 && len(sub) >= 3:
		if idx, ierr := strconv.Atoi(sub[2]); ierr == nil {
			col = ansi256Color(idx)
		}
	case mode == 2 && len(sub) >= 6:
		// ISO 8613-6 form: 38:2:<colorspace>:R:G:B
		r, err1 := strconv.Atoi(sub[3])
		g, err2 := strconv.Atoi(sub[4])
		b, err3 := strconv.Atoi(sub[5])
		if err1 == nil && err2 == nil && err3 == nil {
			col = rgbColor{clampU8(r), clampU8(g), clampU8(b), true}
		}
	case mode == 2 && len(sub) >= 5:
		// Short colon form: 38:2:R:G:B
		r, err1 := strconv.Atoi(sub[2])
		g, err2 := strconv.Atoi(sub[3])
		b, err3 := strconv.Atoi(sub[4])
		if err1 == nil && err2 == nil && err3 == nil {
			col = rgbColor{clampU8(r), clampU8(g), clampU8(b), true}
		}
	}
	if col.set {
		if isFG {
			st.fg = col
		} else {
			st.bg = col
		}
	}
}

func parseANSIRuns(input string) []ansiRun {
	var runs []ansiRun
	var cur ansiStyle
	segStart := 0
	for i := 0; i < len(input); {
		if input[i] != 0x1b {
			i++
			continue
		}
		if i > segStart {
			runs = append(runs, ansiRun{text: input[segStart:i], style: cur})
		}
		next, isSGR, params := skipEscapeSequence(input, i)
		if isSGR {
			applySGR(&cur, params)
		}
		i = next
		segStart = i
	}
	if segStart < len(input) {
		runs = append(runs, ansiRun{text: input[segStart:], style: cur})
	}
	return runs
}

func resolveAndMergeRuns(runs []ansiRun, defFG, defBG rgbColor) []resolvedRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]resolvedRun, 0, len(runs))
	var merged strings.Builder
	merging := false
	flushMerged := func() {
		if merging {
			out[len(out)-1].text = merged.String()
			merged.Reset()
			merging = false
		}
	}
	for _, r := range runs {
		if r.text == "" {
			continue
		}
		fg := r.style.fg
		if !fg.set {
			fg = defFG
		}
		bg := r.style.bg
		if !bg.set {
			bg = defBG
		}
		if r.style.reverse {
			fg, bg = bg, fg
		}
		rr := resolvedRun{
			text:      r.text,
			fg:        fg,
			bg:        bg,
			bold:      r.style.bold,
			italic:    r.style.italic,
			underline: r.style.underline,
			strike:    r.style.strike,
		}
		if len(out) > 0 {
			last := &out[len(out)-1]
			if last.fg == rr.fg && last.bg == rr.bg &&
				last.bold == rr.bold && last.italic == rr.italic &&
				last.underline == rr.underline && last.strike == rr.strike {
				if !merging {
					merged.WriteString(last.text)
					merging = true
				}
				merged.WriteString(rr.text)
				continue
			}
		}
		flushMerged()
		out = append(out, rr)
	}
	flushMerged()
	return out
}

func sanitizeCSSFontFamily(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "Consolas, monospace"
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '"':
			b.WriteByte('\'')
		case ';', '<', '>', '\r', '\n':
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "Consolas, monospace"
	}
	return out
}

func primaryRTFFontName(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, ','); idx >= 0 {
		s = s[:idx]
	}
	s = strings.Trim(strings.TrimSpace(s), `"'`)
	var b strings.Builder
	for _, r := range s {
		if r == '\\' || r == '{' || r == '}' || r == ';' || r == '\r' || r == '\n' {
			continue
		}
		if r >= 0x20 && r <= 0x7E {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "Consolas"
	}
	return out
}

func ansiToHTMLFragment(ansi, fontFamily string, fontSize float32, defaultFG, defaultBG string) string {
	if fontSize <= 0 {
		fontSize = 12
	}
	defFG := parseCSSColor(defaultFG, rgbColor{0xE6, 0xED, 0xF3, true})
	defBG := parseCSSColor(defaultBG, rgbColor{0x0D, 0x11, 0x17, true})
	fam := sanitizeCSSFontFamily(fontFamily)
	runs := resolveAndMergeRuns(parseANSIRuns(ansi), defFG, defBG)

	var b strings.Builder
	b.Grow(len(ansi) + 160)
	fmt.Fprintf(&b,
		`<div style="white-space:pre;font-family:%s;font-size:%.1fpx;line-height:1.4;color:%s;background-color:%s;padding:8px 10px;border-radius:6px;">`,
		fam, fontSize, defFG.hex(), defBG.hex(),
	)

	for _, run := range runs {
		var style strings.Builder
		if run.fg != defFG {
			style.WriteString("color:")
			style.WriteString(run.fg.hex())
			style.WriteByte(';')
		}
		if run.bg != defBG {
			style.WriteString("background-color:")
			style.WriteString(run.bg.hex())
			style.WriteByte(';')
		}
		if run.bold {
			style.WriteString("font-weight:bold;")
		}
		if run.italic {
			style.WriteString("font-style:italic;")
		}
		if run.underline && run.strike {
			style.WriteString("text-decoration:underline line-through;")
		} else if run.underline {
			style.WriteString("text-decoration:underline;")
		} else if run.strike {
			style.WriteString("text-decoration:line-through;")
		}

		escaped := html.EscapeString(strings.ReplaceAll(run.text, "\r\n", "\n"))
		if style.Len() > 0 {
			b.WriteString(`<span style="`)
			b.WriteString(style.String())
			b.WriteString(`">`)
			b.WriteString(escaped)
			b.WriteString(`</span>`)
		} else {
			b.WriteString(escaped)
		}
	}

	b.WriteString(`</div>`)
	return b.String()
}

func wrapCFHTML(fragment string) string {
	const headerFmt = "Version:0.9\r\nStartHTML:%010d\r\nEndHTML:%010d\r\nStartFragment:%010d\r\nEndFragment:%010d\r\n"
	const prefix = "<html><body><!--StartFragment-->"
	const suffix = "<!--EndFragment--></body></html>"
	headerLen := len(fmt.Sprintf(headerFmt, 0, 0, 0, 0))
	startHTML := headerLen
	startFragment := startHTML + len(prefix)
	endFragment := startFragment + len(fragment)
	endHTML := endFragment + len(suffix)
	return fmt.Sprintf(headerFmt, startHTML, endHTML, startFragment, endFragment) + prefix + fragment + suffix
}

// ANSIToHTML converts ANSI SGR formatted terminal text into a complete Windows CF_HTML 0.9 payload
// with exact UTF-8 byte-offset headers, a white-space:pre container, and styled spans.
func ANSIToHTML(ansi string, fontFamily string, fontSize float32, defaultFG, defaultBG string) string {
	return wrapCFHTML(ansiToHTMLFragment(ansi, fontFamily, fontSize, defaultFG, defaultBG))
}

// ANSIToRTF converts ANSI SGR formatted terminal text into standard RTF 1.5 with \fonttbl, \colortbl,
// inline text formatting, and \uN? signed UTF-16 Unicode escapes.
func ANSIToRTF(ansi string, fontFamily string, fontSize float32, defaultFG, defaultBG string) string {
	if fontSize <= 0 {
		fontSize = 12
	}
	halfPts := int(math.Round(float64(fontSize) * 2))
	if halfPts < 12 {
		halfPts = 12
	}
	defFG := parseCSSColor(defaultFG, rgbColor{0xE6, 0xED, 0xF3, true})
	defBG := parseCSSColor(defaultBG, rgbColor{0x0D, 0x11, 0x17, true})
	runs := resolveAndMergeRuns(parseANSIRuns(ansi), defFG, defBG)

	colors := make([]rgbColor, 0, 16)
	colorIdx := make(map[[3]uint8]int, 16)
	registerColor := func(c rgbColor) int {
		k := c.rgbKey()
		if idx, ok := colorIdx[k]; ok {
			return idx
		}
		colors = append(colors, c)
		idx := len(colors) // 1-based because index 0 in \colortbl is auto (leading ';')
		colorIdx[k] = idx
		return idx
	}

	defFGIdx := registerColor(defFG)
	defBGIdx := registerColor(defBG)
	for _, r := range runs {
		registerColor(r.fg)
		registerColor(r.bg)
	}

	var b strings.Builder
	b.Grow(len(ansi)*2 + 256)
	b.WriteString(`{\rtf1\ansi\deff0\uc1`)
	fmt.Fprintf(&b, `{\fonttbl{\f0\fmodern\fcharset0 %s;}}`, primaryRTFFontName(fontFamily))
	b.WriteString(`{\colortbl;`)
	for _, c := range colors {
		fmt.Fprintf(&b, `\red%d\green%d\blue%d;`, c.r, c.g, c.b)
	}
	b.WriteByte('}')
	fmt.Fprintf(&b, `\f0\fs%d\cf%d `, halfPts, defFGIdx)

	for _, run := range runs {
		fgIdx := colorIdx[run.fg.rgbKey()]
		bgIdx := colorIdx[run.bg.rgbKey()]
		styled := fgIdx != defFGIdx || bgIdx != defBGIdx || run.bold || run.italic || run.underline || run.strike
		if styled {
			b.WriteByte('{')
			if run.bold {
				b.WriteString(`\b`)
			}
			if run.italic {
				b.WriteString(`\i`)
			}
			if run.underline {
				b.WriteString(`\ul`)
			}
			if run.strike {
				b.WriteString(`\strike`)
			}
			if fgIdx != defFGIdx {
				fmt.Fprintf(&b, `\cf%d`, fgIdx)
			}
			if bgIdx != defBGIdx {
				fmt.Fprintf(&b, `\highlight%d`, bgIdx)
			}
			b.WriteByte(' ')
		}
		writeRTFEscapedText(&b, run.text)
		if styled {
			b.WriteByte('}')
		}
	}

	b.WriteByte('}')
	return b.String()
}

func writeRTFEscapedText(b *strings.Builder, text string) {
	for _, r := range text {
		switch r {
		case '\r':
			continue
		case '\n':
			b.WriteString(`\line `)
		case '\t':
			b.WriteString(`\tab `)
		case '\\', '{', '}':
			b.WriteByte('\\')
			b.WriteByte(byte(r))
		default:
			if r >= 0x20 && r <= 0x7E {
				b.WriteByte(byte(r))
			} else if r > 0x7F {
				if r <= 0xFFFF {
					fmt.Fprintf(b, `\u%d?`, int16(r))
				} else {
					r1, r2 := utf16.EncodeRune(r)
					fmt.Fprintf(b, `\u%d?\u%d?`, int16(r1), int16(r2))
				}
			}
		}
	}
}

// WriteRichClipboard writes plain text, HTML (converted by MyGo's Windows clipboard backend into CF_HTML),
// and Rich Text Format (CF_RTF) simultaneously in a single multi-format clipboard payload.
func WriteRichClipboard(cb ui.Clipboard, ansi, fontFamily string, fontSize float32, defaultFG, defaultBG string) bool {
	plain := StripANSI(ansi)
	if plain == "" {
		return false
	}
	if cb == (ui.Clipboard{}) {
		return false
	}
	fragment := ansiToHTMLFragment(ansi, fontFamily, fontSize, defaultFG, defaultBG)
	rtf := ANSIToRTF(ansi, fontFamily, fontSize, defaultFG, defaultBG)
	data := transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(plain)),
		transfer.Bytes(transfer.HTML, []byte(fragment)),
		transfer.Bytes(FormatRTF, []byte(rtf)),
	))
	cb.SetData(data)
	return true
}
