package codews

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// EmmetExpansion 描述一条 Emmet 缩写展开结果（含兼容 MyGo editor.ParseSnippet 的占位符模板）。
type EmmetExpansion struct {
	Abbr    string
	Snippet string // 带 $1 / $0 的可跳转模板
	Preview string // 去掉 $N 占位符的纯文本预览
}

// SupportsEmmetForFile 判断文件类型是否支持 HTML/JSX 或 CSS Emmet 缩写。
func SupportsEmmetForFile(filename string) (kind string, ok bool) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch ext {
	case ".html", ".htm", ".xml", ".svg", ".vue", ".svelte", ".astro":
		return "html", true
	case ".jsx", ".tsx":
		return "jsx", true
	case ".css", ".scss", ".sass", ".less":
		return "css", true
	default:
		return "", false
	}
}

// ExtractEmmetTokenAtOffset 从光标左侧提取连续合法 Emmet 表达式片段及其起止字节偏移。
func ExtractEmmetTokenAtOffset(filename, content string, offset int) (expr string, start, end int) {
	kind, ok := SupportsEmmetForFile(filename)
	if !ok || offset <= 0 || offset > len(content) {
		return "", offset, offset
	}
	// 向左扫描至行首或空白
	i := offset
	inBracket := 0
	inBrace := 0
	for i > 0 {
		ch := content[i-1]
		if ch == '\n' || ch == '\r' || ch == '\t' {
			break
		}
		if ch == ']' {
			inBracket++
		} else if ch == '[' && inBracket > 0 {
			inBracket--
		} else if ch == '}' {
			inBrace++
		} else if ch == '{' && inBrace > 0 {
			inBrace--
		} else if ch == ' ' && inBracket == 0 && inBrace == 0 {
			break
		}
		if kind == "css" && (ch == ';' || ch == '{' || ch == ':') && inBrace == 0 {
			break
		}
		if (kind == "html" || kind == "jsx") && (ch == '<' || ch == ';') && inBracket == 0 && inBrace == 0 {
			break
		}
		i--
	}
	expr = content[i:offset]
	if len(expr) == 0 || len(expr) > 160 {
		return "", offset, offset
	}
	return expr, i, offset
}

// ExpandEmmet 按文件类型展开 HTML / JSX / CSS Emmet 缩写。
func ExpandEmmet(filename, expr string) (EmmetExpansion, bool) {
	kind, ok := SupportsEmmetForFile(filename)
	if !ok {
		return EmmetExpansion{}, false
	}
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" || len(trimmed) > 160 {
		return EmmetExpansion{}, false
	}
	if kind == "css" {
		return expandCSSEmmet(trimmed)
	}
	return expandHTMLEmmet(trimmed, kind == "jsx")
}

// --- CSS Emmet ---

var cssExactEmmet = map[string]string{
	"df":   "display: flex;",
	"dif":  "display: inline-flex;",
	"db":   "display: block;",
	"dib":  "display: inline-block;",
	"dn":   "display: none;",
	"dg":   "display: grid;",
	"posr": "position: relative;",
	"posa": "position: absolute;",
	"posf": "position: fixed;",
	"poss": "position: sticky;",
	"jcc":  "justify-content: center;",
	"jcsb": "justify-content: space-between;",
	"jcsa": "justify-content: space-around;",
	"jcfe": "justify-content: flex-end;",
	"jcfs": "justify-content: flex-start;",
	"aic":  "align-items: center;",
	"aifs": "align-items: flex-start;",
	"aife": "align-items: flex-end;",
	"ais":  "align-items: stretch;",
	"fdc":  "flex-direction: column;",
	"fdr":  "flex-direction: row;",
	"fww":  "flex-wrap: wrap;",
	"tac":  "text-align: center;",
	"tal":  "text-align: left;",
	"tar":  "text-align: right;",
	"ovh":  "overflow: hidden;",
	"ova":  "overflow: auto;",
	"ovs":  "overflow: scroll;",
	"cp":   "cursor: pointer;",
	"pe":   "pointer-events: none;",
	"usn":  "user-select: none;",
	"bsb":  "box-sizing: border-box;",
	"w100": "width: 100%;",
	"h100": "height: 100%;",
	"m0a":  "margin: 0 auto;",
}

var cssNumericProps = []struct {
	prefix string
	prop   string
	unit   string
}{
	{"bdrs", "border-radius", "px"},
	{"gap", "gap", "px"},
	{"mt", "margin-top", "px"},
	{"mr", "margin-right", "px"},
	{"mb", "margin-bottom", "px"},
	{"ml", "margin-left", "px"},
	{"mx", "margin-inline", "px"},
	{"my", "margin-block", "px"},
	{"pt", "padding-top", "px"},
	{"pr", "padding-right", "px"},
	{"pb", "padding-bottom", "px"},
	{"pl", "padding-left", "px"},
	{"px", "padding-inline", "px"},
	{"py", "padding-block", "px"},
	{"fz", "font-size", "px"},
	{"fw", "font-weight", ""},
	{"lh", "line-height", ""},
	{"op", "opacity", ""},
	{"miw", "min-width", "px"},
	{"maw", "max-width", "px"},
	{"mih", "min-height", "px"},
	{"mah", "max-height", "px"},
	{"z", "z-index", ""},
	{"w", "width", "px"},
	{"h", "height", "px"},
	{"m", "margin", "px"},
	{"p", "padding", "px"},
	{"t", "top", "px"},
	{"r", "right", "px"},
	{"b", "bottom", "px"},
	{"l", "left", "px"},
}

func formatCSSUnitToken(tok, defaultUnit string) (string, bool) {
	if tok == "" {
		return "", false
	}
	if tok == "a" {
		return "auto", true
	}
	unit := defaultUnit
	numPart := tok
	switch {
	case strings.HasSuffix(tok, "vh"):
		unit, numPart = "vh", strings.TrimSuffix(tok, "vh")
	case strings.HasSuffix(tok, "vw"):
		unit, numPart = "vw", strings.TrimSuffix(tok, "vw")
	case strings.HasSuffix(tok, "rem"):
		unit, numPart = "rem", strings.TrimSuffix(tok, "rem")
	case strings.HasSuffix(tok, "em"):
		unit, numPart = "em", strings.TrimSuffix(tok, "em")
	case strings.HasSuffix(tok, "p"):
		unit, numPart = "%", strings.TrimSuffix(tok, "p")
	case strings.HasSuffix(tok, "px"):
		unit, numPart = "px", strings.TrimSuffix(tok, "px")
	}
	if _, err := strconv.ParseFloat(numPart, 64); err != nil {
		return "", false
	}
	if numPart == "0" {
		return "0", true
	}
	return numPart + unit, true
}

func expandCSSEmmet(expr string) (EmmetExpansion, bool) {
	low := strings.ToLower(expr)
	if out, ok := cssExactEmmet[low]; ok {
		return EmmetExpansion{Abbr: expr, Snippet: out + "$0", Preview: out}, true
	}
	// 颜色缩写：c#333 / bg#fff
	if strings.HasPrefix(low, "c#") && len(expr) >= 5 && len(expr) <= 10 {
		out := "color: " + expr[1:] + ";"
		return EmmetExpansion{Abbr: expr, Snippet: out + "$0", Preview: out}, true
	}
	if strings.HasPrefix(low, "bg#") && len(expr) >= 6 && len(expr) <= 11 {
		out := "background-color: " + expr[2:] + ";"
		return EmmetExpansion{Abbr: expr, Snippet: out + "$0", Preview: out}, true
	}
	// 数值缩写：m10 / m10-20 / w100p / fz14 / fw700 / op0.5
	for _, spec := range cssNumericProps {
		if !strings.HasPrefix(low, spec.prefix) || len(low) <= len(spec.prefix) {
			continue
		}
		rest := low[len(spec.prefix):]
		// 仅接受数字、小数点、负号开头，避免把普通属性单词误触发
		if !(rest[0] >= '0' && rest[0] <= '9') && rest[0] != '-' && rest[0] != '.' {
			continue
		}
		parts := strings.Split(rest, "-")
		vals := make([]string, 0, len(parts))
		valid := true
		for _, p := range parts {
			if p == "" {
				valid = false
				break
			}
			v, ok := formatCSSUnitToken(p, spec.unit)
			if !ok {
				valid = false
				break
			}
			vals = append(vals, v)
		}
		if !valid || len(vals) == 0 || len(vals) > 4 {
			continue
		}
		out := fmt.Sprintf("%s: %s;", spec.prop, strings.Join(vals, " "))
		return EmmetExpansion{Abbr: expr, Snippet: out + "$0", Preview: out}, true
	}
	return EmmetExpansion{}, false
}

// --- HTML / JSX Emmet ---

var htmlVoidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"param": true, "source": true, "track": true, "wbr": true,
}

var htmlCommonTags = map[string]bool{
	"a": true, "abbr": true, "article": true, "aside": true, "audio": true,
	"b": true, "blockquote": true, "body": true, "br": true, "button": true,
	"canvas": true, "caption": true, "code": true, "col": true, "dd": true,
	"details": true, "dialog": true, "div": true, "dl": true, "dt": true,
	"em": true, "fieldset": true, "figcaption": true, "figure": true, "footer": true,
	"form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"head": true, "header": true, "hr": true, "html": true, "i": true, "iframe": true,
	"img": true, "input": true, "label": true, "legend": true, "li": true, "link": true,
	"main": true, "meta": true, "nav": true, "ol": true, "option": true, "p": true,
	"picture": true, "pre": true, "script": true, "section": true, "select": true,
	"small": true, "span": true, "strong": true, "style": true, "summary": true,
	"svg": true, "table": true, "tbody": true, "td": true, "template": true,
	"textarea": true, "tfoot": true, "th": true, "thead": true, "title": true,
	"tr": true, "ul": true, "video": true,
}

type emmetAttr struct {
	Key string
	Val string
}

type emmetNode struct {
	Tag      string
	ID       string
	Classes  []string
	Attrs    []emmetAttr
	Text     string
	Repeat   int
	Children []*emmetNode
	IsGroup  bool
}

func expandHTMLEmmet(expr string, isJSX bool) (EmmetExpansion, bool) {
	if expr == "!" && !isJSX {
		const doc = "<!DOCTYPE html>\n<html lang=\"${1:en}\">\n<head>\n  <meta charset=\"UTF-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\">\n  <title>${2:Document}</title>\n</head>\n<body>\n  $0\n</body>\n</html>"
		return EmmetExpansion{Abbr: "!", Snippet: doc, Preview: stripSnippetPlaceholders(doc)}, true
	}
	// 防止对普通非标签单词误触（必须包含 Emmet 语法符或是标准 HTML 标签名）
	hasOp := strings.ContainsAny(expr, ".#>+^*[]{}$")
	if !hasOp && !htmlCommonTags[strings.ToLower(expr)] {
		return EmmetExpansion{}, false
	}

	p := &emmetParser{src: expr}
	roots, ok := p.parseSeq(0)
	if !ok || p.pos != len(p.src) || len(roots) == 0 {
		return EmmetExpansion{}, false
	}

	var b strings.Builder
	stopNum := 1
	for i, n := range roots {
		if i > 0 {
			b.WriteByte('\n')
		}
		renderEmmetNode(&b, n, "", 0, isJSX, 1, 1, &stopNum)
	}
	snip := b.String()
	if !strings.Contains(snip, "$0") {
		snip += "$0"
	}
	return EmmetExpansion{
		Abbr:    expr,
		Snippet: snip,
		Preview: stripSnippetPlaceholders(snip),
	}, true
}

func stripSnippetPlaceholders(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '$' && i+1 < len(s) {
			if s[i+1] >= '0' && s[i+1] <= '9' {
				i += 2
				for i < len(s) && s[i] >= '0' && s[i] <= '9' {
					i++
				}
				continue
			}
			if s[i+1] == '{' {
				end := strings.IndexByte(s[i+2:], '}')
				if end >= 0 {
					inner := s[i+2 : i+2+end]
					if col := strings.IndexByte(inner, ':'); col >= 0 {
						b.WriteString(inner[col+1:])
					}
					i = i + 2 + end + 1
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

type emmetParser struct {
	src string
	pos int
}

func (p *emmetParser) parseSeq(depth int) ([]*emmetNode, bool) {
	if depth > 12 {
		return nil, false
	}
	var roots []*emmetNode
	var stack []*emmetNode
	for p.pos < len(p.src) {
		if p.src[p.pos] == ')' {
			break
		}
		var cur *emmetNode
		if p.src[p.pos] == '(' {
			p.pos++
			sub, ok := p.parseSeq(depth + 1)
			if !ok || p.pos >= len(p.src) || p.src[p.pos] != ')' {
				return nil, false
			}
			p.pos++
			cur = &emmetNode{IsGroup: true, Repeat: 1, Children: sub}
			if p.pos < len(p.src) && p.src[p.pos] == '*' {
				rep, ok := p.parseRepeat()
				if !ok {
					return nil, false
				}
				cur.Repeat = rep
			}
		} else {
			n, ok := p.parseElement()
			if !ok {
				return nil, false
			}
			cur = n
		}
		if len(stack) == 0 {
			roots = append(roots, cur)
		} else {
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, cur)
		}

		if p.pos >= len(p.src) {
			break
		}
		switch p.src[p.pos] {
		case '>':
			p.pos++
			stack = append(stack, cur)
		case '+':
			p.pos++
		case '^':
			for p.pos < len(p.src) && p.src[p.pos] == '^' {
				p.pos++
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		case ')':
			return roots, true
		default:
			return nil, false
		}
	}
	return roots, len(roots) > 0
}

func isEmmetNameChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == ':' || c == '$'
}

func (p *emmetParser) parseElement() (*emmetNode, bool) {
	n := &emmetNode{Repeat: 1}
	startPos := p.pos

	// 可选标签名
	if p.pos < len(p.src) && ((p.src[p.pos] >= 'a' && p.src[p.pos] <= 'z') || (p.src[p.pos] >= 'A' && p.src[p.pos] <= 'Z')) {
		s := p.pos
		for p.pos < len(p.src) && isEmmetNameChar(p.src[p.pos]) {
			p.pos++
		}
		n.Tag = p.src[s:p.pos]
	}

	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		switch ch {
		case '.':
			p.pos++
			s := p.pos
			for p.pos < len(p.src) && isEmmetNameChar(p.src[p.pos]) {
				p.pos++
			}
			if p.pos == s {
				return nil, false
			}
			n.Classes = append(n.Classes, p.src[s:p.pos])
		case '#':
			p.pos++
			s := p.pos
			for p.pos < len(p.src) && isEmmetNameChar(p.src[p.pos]) {
				p.pos++
			}
			if p.pos == s {
				return nil, false
			}
			n.ID = p.src[s:p.pos]
		case '[':
			p.pos++
			end := strings.IndexByte(p.src[p.pos:], ']')
			if end < 0 {
				return nil, false
			}
			raw := strings.TrimSpace(p.src[p.pos : p.pos+end])
			p.pos += end + 1
			for _, field := range strings.Fields(raw) {
				if eq := strings.IndexByte(field, '='); eq > 0 {
					k := field[:eq]
					v := strings.Trim(field[eq+1:], `"'`)
					n.Attrs = append(n.Attrs, emmetAttr{Key: k, Val: v})
				} else {
					n.Attrs = append(n.Attrs, emmetAttr{Key: field})
				}
			}
		case '{':
			p.pos++
			end := strings.IndexByte(p.src[p.pos:], '}')
			if end < 0 {
				return nil, false
			}
			n.Text = p.src[p.pos : p.pos+end]
			p.pos += end + 1
		case '*':
			rep, ok := p.parseRepeat()
			if !ok {
				return nil, false
			}
			n.Repeat = rep
		default:
			goto done
		}
	}
done:
	if p.pos == startPos {
		return nil, false
	}
	return n, true
}

func (p *emmetParser) parseRepeat() (int, bool) {
	p.pos++ // skip '*'
	s := p.pos
	for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
		p.pos++
	}
	if p.pos == s {
		return 0, false
	}
	n, err := strconv.Atoi(p.src[s:p.pos])
	if err != nil || n < 1 || n > 50 {
		return 0, false
	}
	return n, true
}

func implicitEmmetTag(parentTag string) string {
	switch strings.ToLower(parentTag) {
	case "ul", "ol":
		return "li"
	case "table", "tbody", "thead", "tfoot":
		return "tr"
	case "tr":
		return "td"
	case "select":
		return "option"
	case "p", "span", "a", "button", "label":
		return "span"
	default:
		return "div"
	}
}

func substEmmetCounter(s string, idx, total int) string {
	if !strings.ContainsRune(s, '$') {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '$' {
			count := 0
			for i < len(s) && s[i] == '$' {
				count++
				i++
			}
			val := idx
			if i+1 < len(s) && s[i] == '@' {
				i++
				if i < len(s) && s[i] == '-' {
					val = total - idx + 1
					i++
				} else {
					st := i
					for i < len(s) && s[i] >= '0' && s[i] <= '9' {
						i++
					}
					if base, err := strconv.Atoi(s[st:i]); err == nil {
						val = base + idx - 1
					}
				}
			}
			b.WriteString(fmt.Sprintf("%0*d", count, val))
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func renderEmmetNode(b *strings.Builder, n *emmetNode, parentTag string, indent int, isJSX bool, outerIdx, outerTotal int, stopNum *int) {
	reps := max(1, n.Repeat)
	for r := 1; r <= reps; r++ {
		if r > 1 {
			b.WriteByte('\n')
		}
		curIdx, curTotal := outerIdx, outerTotal
		if reps > 1 {
			curIdx, curTotal = r, reps
		}
		if n.IsGroup {
			for ci, ch := range n.Children {
				if ci > 0 {
					b.WriteByte('\n')
				}
				renderEmmetNode(b, ch, parentTag, indent, isJSX, curIdx, curTotal, stopNum)
			}
			continue
		}

		tag := n.Tag
		if tag == "" {
			tag = implicitEmmetTag(parentTag)
		}
		pad := strings.Repeat("  ", indent)
		b.WriteString(pad)
		b.WriteByte('<')
		b.WriteString(tag)
		if n.ID != "" {
			b.WriteString(` id="`)
			b.WriteString(substEmmetCounter(n.ID, curIdx, curTotal))
			b.WriteByte('"')
		}
		if len(n.Classes) > 0 {
			attrName := "class"
			if isJSX {
				attrName = "className"
			}
			classes := make([]string, len(n.Classes))
			for i, c := range n.Classes {
				classes[i] = substEmmetCounter(c, curIdx, curTotal)
			}
			b.WriteByte(' ')
			b.WriteString(attrName)
			b.WriteString(`="`)
			b.WriteString(strings.Join(classes, " "))
			b.WriteByte('"')
		}
		// 常见标签默认属性占位符
		hasHref, hasSrc, hasType := false, false, false
		for _, a := range n.Attrs {
			b.WriteByte(' ')
			b.WriteString(a.Key)
			if a.Key == "href" {
				hasHref = true
			} else if a.Key == "src" {
				hasSrc = true
			} else if a.Key == "type" {
				hasType = true
			}
			if a.Val != "" {
				b.WriteString(`="`)
				b.WriteString(substEmmetCounter(a.Val, curIdx, curTotal))
				b.WriteByte('"')
			} else {
				b.WriteString(fmt.Sprintf(`="$%d"`, *stopNum))
				*stopNum++
			}
		}
		switch strings.ToLower(tag) {
		case "a":
			if !hasHref {
				b.WriteString(fmt.Sprintf(` href="$%d"`, *stopNum))
				*stopNum++
			}
		case "img":
			if !hasSrc {
				b.WriteString(fmt.Sprintf(` src="$%d" alt="$%d"`, *stopNum, *stopNum+1))
				*stopNum += 2
			}
		case "input":
			if !hasType {
				b.WriteString(fmt.Sprintf(` type="${%d:text}"`, *stopNum))
				*stopNum++
			}
		}

		if htmlVoidTags[strings.ToLower(tag)] {
			if isJSX {
				b.WriteString(" />")
			} else {
				b.WriteByte('>')
			}
			continue
		}
		b.WriteByte('>')
		if n.Text != "" {
			b.WriteString(substEmmetCounter(n.Text, curIdx, curTotal))
		}
		if len(n.Children) > 0 {
			b.WriteByte('\n')
			for ci, ch := range n.Children {
				if ci > 0 {
					b.WriteByte('\n')
				}
				renderEmmetNode(b, ch, tag, indent+1, isJSX, curIdx, curTotal, stopNum)
			}
			b.WriteByte('\n')
			b.WriteString(pad)
		} else if n.Text == "" {
			b.WriteString(fmt.Sprintf("$%d", *stopNum))
			*stopNum++
		}
		b.WriteString("</")
		b.WriteString(tag)
		b.WriteByte('>')
	}
}
