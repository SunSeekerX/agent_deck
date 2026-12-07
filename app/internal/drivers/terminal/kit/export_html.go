package termkit

import (
	"fmt"
	"html"
	"strconv"
	"strings"
)

const maxHTMLExportBytes = 64 * 1024 * 1024

type sgrState struct {
	fg        string
	bg        string
	bold      bool
	dim       bool
	italic    bool
	underline bool
	strike    bool
}

func (s sgrState) isDefault() bool {
	return s.fg == "" && s.bg == "" && !s.bold && !s.dim && !s.italic && !s.underline && !s.strike
}

func (s sgrState) cssStyle() string {
	var parts []string
	if s.fg != "" {
		parts = append(parts, "color:"+s.fg)
	}
	if s.bg != "" {
		parts = append(parts, "background:"+s.bg)
	}
	if s.bold {
		parts = append(parts, "font-weight:700")
	}
	if s.dim {
		parts = append(parts, "opacity:0.65")
	}
	if s.italic {
		parts = append(parts, "font-style:italic")
	}
	var decs []string
	if s.underline {
		decs = append(decs, "underline")
	}
	if s.strike {
		decs = append(decs, "line-through")
	}
	if len(decs) > 0 {
		parts = append(parts, "text-decoration:"+strings.Join(decs, " "))
	}
	return strings.Join(parts, ";")
}

// ExportTerminalHTML 将原始 ANSI 终端输出安全转换为独立可离线查看的 HTML 快照文档：
// 内置严格 CSP、全量 HTML 实体转义、Bidi 隔离防视觉伪装与 64 MiB 体积上限，不输出任意 OSC 原始链接。
func ExportTerminalHTML(title, rawANSI string, darkTheme bool) string {
	if len(rawANSI) > maxHTMLExportBytes {
		rawANSI = rawANSI[len(rawANSI)-maxHTMLExportBytes:]
	}
	safeTitle := html.EscapeString(strings.TrimSpace(title))
	if safeTitle == "" {
		safeTitle = "AgentDeck Terminal Snapshot"
	}

	bgColor, fgColor, borderCol, headerBg := "#0E121A", "#E2E8F0", "#243044", "#151B27"
	if !darkTheme {
		bgColor, fgColor, borderCol, headerBg = "#F5F7FA", "#1E293B", "#CBD5E1", "#ECEFF4"
	}

	var body strings.Builder
	body.Grow(len(rawANSI) + 512)
	renderANSIToSafeHTML(&body, rawANSI, darkTheme)

	var doc strings.Builder
	doc.Grow(body.Len() + 1024)
	doc.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n")
	doc.WriteString("<meta charset=\"utf-8\">\n")
	doc.WriteString("<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; style-src 'unsafe-inline';\">\n")
	doc.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	doc.WriteString("<title>" + safeTitle + "</title>\n")
	doc.WriteString("<style>\n")
	fmt.Fprintf(&doc, "body{margin:0;background:%s;color:%s;font-family:ui-monospace,'JetBrains Mono',Consolas,monospace;font-size:13px;line-height:1.45;}\n", bgColor, fgColor)
	fmt.Fprintf(&doc, "header{padding:10px 16px;background:%s;border-bottom:1px solid %s;font-weight:600;}\n", headerBg, borderCol)
	doc.WriteString("pre{margin:0;padding:14px 16px;white-space:pre-wrap;word-break:break-word;unicode-bidi:isolate;}\n")
	doc.WriteString(".ln{display:block;unicode-bidi:isolate;min-height:1.45em;}\n")
	doc.WriteString("</style>\n</head>\n<body>\n")
	doc.WriteString("<header>" + safeTitle + "</header>\n<pre>")
	doc.WriteString(body.String())
	doc.WriteString("</pre>\n</body>\n</html>\n")
	return doc.String()
}

func renderANSIToSafeHTML(out *strings.Builder, raw string, dark bool) {
	var st sgrState
	spanOpen := false
	closeSpan := func() {
		if spanOpen {
			out.WriteString("</span>")
			spanOpen = false
		}
	}
	openSpan := func() {
		if !st.isDefault() {
			out.WriteString(`<span style="` + st.cssStyle() + `">`)
			spanOpen = true
		}
	}

	out.WriteString(`<span class="ln">`)
	i := 0
	for i < len(raw) {
		b := raw[i]
		if b == '\r' {
			i++
			continue
		}
		if b == '\n' {
			closeSpan()
			out.WriteString("</span><span class=\"ln\">")
			openSpan()
			i++
			continue
		}
		if b == 0x1b {
			if i+1 >= len(raw) {
				break
			}
			next := raw[i+1]
			switch next {
			case '[': // CSI
				j := i + 2
				for j < len(raw) && !(raw[j] >= 0x40 && raw[j] <= 0x7e) {
					j++
				}
				if j < len(raw) {
					if raw[j] == 'm' {
						closeSpan()
						applySGRParams(&st, raw[i+2:j], dark)
						openSpan()
					}
					i = j + 1
				} else {
					i = len(raw)
				}
			case ']': // OSC -> 剥离（绝不将不可信链接直出为 <a>）
				j := i + 2
				for j < len(raw) {
					if raw[j] == 0x07 {
						j++
						break
					}
					if raw[j] == 0x1b && j+1 < len(raw) && raw[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			default:
				i += 2
			}
			continue
		}
		// 跳过其余控制字符，保留 Tab 与可打印文本
		if b < 0x20 && b != '\t' {
			i++
			continue
		}
		if !spanOpen && !st.isDefault() {
			openSpan()
		}
		switch b {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '"':
			out.WriteString("&quot;")
		default:
			out.WriteByte(b)
		}
		i++
	}
	closeSpan()
	out.WriteString("</span>")
}

func applySGRParams(st *sgrState, params string, dark bool) {
	if strings.TrimSpace(params) == "" {
		*st = sgrState{}
		return
	}
	parts := strings.Split(params, ";")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			nums = append(nums, 0)
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			continue
		}
		nums = append(nums, n)
	}
	for i := 0; i < len(nums); i++ {
		code := nums[i]
		switch {
		case code == 0:
			*st = sgrState{}
		case code == 1:
			st.bold = true
		case code == 2:
			st.dim = true
		case code == 3:
			st.italic = true
		case code == 4:
			st.underline = true
		case code == 9:
			st.strike = true
		case code == 22:
			st.bold = false
			st.dim = false
		case code == 23:
			st.italic = false
		case code == 24:
			st.underline = false
		case code == 29:
			st.strike = false
		case code == 39:
			st.fg = ""
		case code == 49:
			st.bg = ""
		case code >= 30 && code <= 37:
			st.fg = ansi16Color(code-30, dark)
		case code >= 90 && code <= 97:
			st.fg = ansi16Color(code-90+8, dark)
		case code >= 40 && code <= 47:
			st.bg = ansi16Color(code-40, dark)
		case code >= 100 && code <= 107:
			st.bg = ansi16Color(code-100+8, dark)
		case (code == 38 || code == 48) && i+1 < len(nums):
			isFG := code == 38
			mode := nums[i+1]
			if mode == 5 && i+2 < len(nums) {
				col := ansi256Color(nums[i+2], dark)
				if isFG {
					st.fg = col
				} else {
					st.bg = col
				}
				i += 2
			} else if mode == 2 && i+4 < len(nums) {
				r, g, b := clampByte(nums[i+2]), clampByte(nums[i+3]), clampByte(nums[i+4])
				col := fmt.Sprintf("#%02x%02x%02x", r, g, b)
				if isFG {
					st.fg = col
				} else {
					st.bg = col
				}
				i += 4
			}
		}
	}
}

func clampByte(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

var (
	ansi16Dark = [16]string{
		"#1E293B", "#F87171", "#4ADE80", "#FACC15", "#60A5FA", "#C084FC", "#22D3EE", "#E2E8F0",
		"#64748B", "#FCA5A5", "#86EFAC", "#FDE047", "#93C5FD", "#D8B4FE", "#67E8F9", "#F8FAFC",
	}
	ansi16Light = [16]string{
		"#0F172A", "#DC2626", "#16A34A", "#CA8A04", "#2563EB", "#9333EA", "#0891B2", "#475569",
		"#64748B", "#EF4444", "#22C55E", "#EAB308", "#3B82F6", "#A855F7", "#06B6D4", "#94A3B8",
	}
)

func ansi16Color(idx int, dark bool) string {
	if idx < 0 || idx > 15 {
		return ""
	}
	if dark {
		return ansi16Dark[idx]
	}
	return ansi16Light[idx]
}

func ansi256Color(idx int, dark bool) string {
	if idx < 0 || idx > 255 {
		return ""
	}
	if idx < 16 {
		return ansi16Color(idx, dark)
	}
	if idx >= 232 {
		v := 8 + (idx-232)*10
		return fmt.Sprintf("#%02x%02x%02x", v, v, v)
	}
	c := idx - 16
	r, g, b := c/36, (c/6)%6, c%6
	scale := func(n int) int {
		if n == 0 {
			return 0
		}
		return 55 + n*40
	}
	return fmt.Sprintf("#%02x%02x%02x", scale(r), scale(g), scale(b))
}
