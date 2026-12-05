package termkit

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agent_deck/internal/kit/formats"
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// ColorScheme 表示一个标准化、可持久化且跨终端通用的 16 色配色方案
type ColorScheme struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Source        string     `json:"source"` // wt | iterm2 | ghostty | alacritty | wezterm | kitty | vscode | xresources | custom
	Background    string     `json:"background"`
	Foreground    string     `json:"foreground"`
	Cursor        string     `json:"cursor,omitempty"`
	CursorText    string     `json:"cursorText,omitempty"`
	Selection     string     `json:"selection,omitempty"`
	SelectionText string     `json:"selectionText,omitempty"`
	Palette       [16]string `json:"palette"`
	IsDark        bool       `json:"isDark"`
}

// SchemeSourceLabel 返回配色方案来源的中文可读标签
func SchemeSourceLabel(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case "wt":
		return "Windows Terminal"
	case "iterm2":
		return "iTerm2"
	case "ghostty":
		return "Ghostty"
	case "alacritty":
		return "Alacritty"
	case "wezterm":
		return "WezTerm"
	case "kitty":
		return "Kitty"
	case "vscode":
		return "VS Code"
	case "xresources":
		return "Xresources"
	default:
		return "自定义"
	}
}

// NormalizeHexColor 解析常见终端十六进制颜色格式（#rgb / #rrggbb / #rrggbbaa / 0xrrggbb / rgb:rr/gg/bb）为大写 #RRGGBB
func NormalizeHexColor(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	if s == "" {
		return "", false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "rgb:") {
		parts := strings.Split(lower[4:], "/")
		if len(parts) == 3 {
			vals := make([]byte, 3)
			for i, p := range parts {
				if len(p) == 1 {
					p += p
				} else if len(p) > 2 {
					p = p[:2]
				}
				v, err := strconv.ParseUint(p, 16, 8)
				if err != nil {
					return "", false
				}
				vals[i] = byte(v)
			}
			return fmt.Sprintf("#%02X%02X%02X", vals[0], vals[1], vals[2]), true
		}
		return "", false
	}
	s = strings.TrimPrefix(s, "#")
	s = strings.TrimPrefix(s, "0x")
	s = strings.TrimPrefix(s, "0X")
	switch len(s) {
	case 3:
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	case 6:
		// OK
	case 8:
		s = s[:6]
	default:
		return "", false
	}
	if _, err := strconv.ParseUint(s, 16, 32); err != nil {
		return "", false
	}
	return "#" + strings.ToUpper(s), true
}

// ParseHexRGB 将 #RRGGBB 解析为 (r, g, b)
func ParseHexRGB(hex string) (r, g, b uint8, ok bool) {
	norm, valid := NormalizeHexColor(hex)
	if !valid {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(norm[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(v >> 16), uint8((v >> 8) & 0xFF), uint8(v & 0xFF), true
}

// IsDarkHex 基于感知亮度判定背景色是否为暗色
func IsDarkHex(hex string) bool {
	r, g, b, ok := ParseHexRGB(hex)
	if !ok {
		return true
	}
	return 299*int(r)+587*int(g)+114*int(b) < 128000
}

var (
	defaultDarkPalette = [16]string{
		"#1E293B", "#F87171", "#34D399", "#FBBF24",
		"#60A5FA", "#C084FC", "#38BDF8", "#CBD5E1",
		"#64748B", "#FCA5A5", "#6EE7B7", "#FDE68A",
		"#93C5FD", "#D8B4FE", "#7DD3FC", "#F8FAFC",
	}
	defaultLightPalette = [16]string{
		"#1E293B", "#C81E1E", "#0E8A5D", "#A16207",
		"#2563EB", "#7C3AED", "#0284C7", "#475569",
		"#64748B", "#DC2626", "#059669", "#B45309",
		"#1D4ED8", "#6D28D9", "#0369A1", "#0F172A",
	}
)

// finalizeScheme 规范化并补齐缺失通道，生成稳定 ID
func finalizeScheme(s ColorScheme, fallbackName, source string) (ColorScheme, bool) {
	bg, hasBG := NormalizeHexColor(s.Background)
	fg, hasFG := NormalizeHexColor(s.Foreground)

	paletteSet := 0
	for i := range 16 {
		if c, ok := NormalizeHexColor(s.Palette[i]); ok {
			s.Palette[i] = c
			paletteSet++
		} else {
			s.Palette[i] = ""
		}
	}
	// 至少需要包含背景/前景或 4 个以上调色板色，防止误解析非配色文件
	if !hasBG && !hasFG && paletteSet < 4 {
		return ColorScheme{}, false
	}

	isDark := true
	if hasBG {
		isDark = IsDarkHex(bg)
	} else if hasFG {
		isDark = !IsDarkHex(fg)
	}
	if !hasBG {
		if isDark {
			bg = "#0E121A"
		} else {
			bg = "#F5F7FA"
		}
	}
	if !hasFG {
		if isDark {
			fg = "#E6EDF7"
		} else {
			fg = "#1B2230"
		}
	}
	s.Background = bg
	s.Foreground = fg
	s.IsDark = isDark

	if c, ok := NormalizeHexColor(s.Cursor); ok {
		s.Cursor = c
	} else {
		s.Cursor = ""
	}
	if c, ok := NormalizeHexColor(s.CursorText); ok {
		s.CursorText = c
	} else {
		s.CursorText = ""
	}
	if c, ok := NormalizeHexColor(s.Selection); ok {
		s.Selection = c
	} else {
		s.Selection = ""
	}
	if c, ok := NormalizeHexColor(s.SelectionText); ok {
		s.SelectionText = c
	} else {
		s.SelectionText = ""
	}

	defPal := defaultDarkPalette
	if !isDark {
		defPal = defaultLightPalette
	}
	for i := range 16 {
		if s.Palette[i] == "" {
			s.Palette[i] = defPal[i]
		}
	}

	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	if name == "" {
		name = "导入配色方案"
	}
	s.Name = name
	if strings.TrimSpace(s.Source) == "" {
		s.Source = firstNonEmpty(source, "custom")
	}
	if strings.TrimSpace(s.ID) == "" {
		s.ID = buildSchemeID(s.Name)
	}
	return s, true
}

func buildSchemeID(name string) string {
	var b strings.Builder
	b.WriteString("custom:")
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "custom:" || id == "custom" {
		return "custom:imported"
	}
	return id
}

// ImportColorSchemes 自动嗅探并解析主流终端配色格式：
// 支持 Windows Terminal JSON/JSONC、iTerm2 .itermcolors、Ghostty、Alacritty (TOML/YAML)、WezTerm (TOML)、Kitty (.conf)、VS Code JSON 与 Xresources
func ImportColorSchemes(raw []byte, fileNameHint string) ([]ColorScheme, string, error) {
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, "", fmt.Errorf("配色内容为空")
	}

	baseName := cleanFileNameHint(fileNameHint)
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(fileNameHint)))

	// 1. iTerm2 XML plist (.itermcolors)
	if ext == ".itermcolors" || strings.Contains(trimmed, "<plist") || (strings.HasPrefix(trimmed, "<?xml") && strings.Contains(trimmed, "Ansi 0 Color")) {
		if schemes, err := parseITerm2Colors([]byte(trimmed), baseName); err == nil && len(schemes) > 0 {
			return schemes, "iterm2", nil
		}
	}

	// 2. JSON / JSONC（Windows Terminal settings.json / schemes / 单对象，以及 VS Code terminal.* 配色）
	if ext == ".json" || ext == ".jsonc" || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if schemes, src, err := parseJSONColorSchemes(trimmed, baseName); err == nil && len(schemes) > 0 {
			return schemes, src, nil
		}
	}

	// 3. TOML（Alacritty 新版 / WezTerm）
	if ext == ".toml" || strings.Contains(trimmed, "[colors") {
		if schemes, src, err := parseTOMLColorSchemes(trimmed, baseName); err == nil && len(schemes) > 0 {
			return schemes, src, nil
		}
	}

	// 4. Ghostty 主题格式（palette = 0=#... / background = #...）
	if schemes, err := parseGhosttyScheme(trimmed, baseName); err == nil && len(schemes) > 0 {
		return schemes, "ghostty", nil
	}

	// 5. Kitty .conf 格式（color0 #... / foreground #...）
	if schemes, err := parseKittyScheme(trimmed, baseName); err == nil && len(schemes) > 0 {
		return schemes, "kitty", nil
	}

	// 6. Xresources 格式（*.color0: #...）
	if schemes, err := parseXresourcesScheme(trimmed, baseName); err == nil && len(schemes) > 0 {
		return schemes, "xresources", nil
	}

	// 7. Alacritty YAML（老版 colors: primary: ...）
	if ext == ".yml" || ext == ".yaml" || strings.Contains(trimmed, "colors:") {
		if schemes, err := parseAlacrittyYAML(trimmed, baseName); err == nil && len(schemes) > 0 {
			return schemes, "alacritty", nil
		}
	}

	return nil, "", fmt.Errorf("未识别的终端配色格式，支持 Windows Terminal JSON/JSONC、iTerm2 (.itermcolors)、Ghostty、Alacritty (TOML/YAML)、WezTerm (TOML)、Kitty (.conf)、VS Code 与 Xresources")
}

// ImportColorSchemesFromFile 从本地磁盘读取并自动识别导入配色方案
func ImportColorSchemesFromFile(path string) ([]ColorScheme, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("读取配色文件失败: %w", err)
	}
	return ImportColorSchemes(data, filepath.Base(path))
}

func cleanFileNameHint(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	base := filepath.Base(s)
	ext := filepath.Ext(base)
	if ext != "" && len(ext) <= 14 {
		base = strings.TrimSuffix(base, ext)
	}
	base = strings.ReplaceAll(base, "_", " ")
	return strings.TrimSpace(base)
}

// --- 1. iTerm2 .itermcolors XML plist 解析 ---

func parseITerm2Colors(data []byte, fallbackName string) ([]ColorScheme, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	// 查找顶层 <dict>
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "dict" {
			top, err := decodePlistDict(dec)
			if err != nil {
				return nil, err
			}
			var s ColorScheme
			s.Name = fallbackName
			s.Source = "iterm2"
			for k, v := range top {
				colorMap, ok := v.(map[string]any)
				if !ok {
					continue
				}
				hex, ok := plistColorToHex(colorMap)
				if !ok {
					continue
				}
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "background color":
					s.Background = hex
				case "foreground color":
					s.Foreground = hex
				case "cursor color":
					s.Cursor = hex
				case "cursor text color":
					s.CursorText = hex
				case "selection color":
					s.Selection = hex
				case "selected text color":
					s.SelectionText = hex
				default:
					if idx, ok := parseITermAnsiIndex(k); ok {
						s.Palette[idx] = hex
					}
				}
			}
			fin, ok := finalizeScheme(s, fallbackName, "iterm2")
			if !ok {
				return nil, fmt.Errorf("未解析到有效的 iTerm2 配色字段")
			}
			return []ColorScheme{fin}, nil
		}
	}
}

func decodePlistDict(dec *xml.Decoder) (map[string]any, error) {
	m := map[string]any{}
	var curKey string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return m, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == "dict" {
				return m, nil
			}
		case xml.StartElement:
			switch t.Name.Local {
			case "key":
				var k string
				if err := dec.DecodeElement(&k, &t); err != nil {
					return nil, err
				}
				curKey = k
			case "dict":
				sub, err := decodePlistDict(dec)
				if err != nil {
					return nil, err
				}
				if curKey != "" {
					m[curKey] = sub
					curKey = ""
				}
			case "real", "integer", "string":
				var val string
				if err := dec.DecodeElement(&val, &t); err != nil {
					return nil, err
				}
				if curKey != "" {
					m[curKey] = strings.TrimSpace(val)
					curKey = ""
				}
			default:
				_ = dec.Skip()
			}
		}
	}
}

func plistColorToHex(m map[string]any) (string, bool) {
	rStr, okR := m["Red Component"].(string)
	gStr, okG := m["Green Component"].(string)
	bStr, okB := m["Blue Component"].(string)
	if !okR || !okG || !okB {
		return "", false
	}
	rf, errR := strconv.ParseFloat(rStr, 64)
	gf, errG := strconv.ParseFloat(gStr, 64)
	bf, errB := strconv.ParseFloat(bStr, 64)
	if errR != nil || errG != nil || errB != nil {
		return "", false
	}
	toByte := func(v float64) uint8 {
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		return uint8(math.Round(v * 255))
	}
	return fmt.Sprintf("#%02X%02X%02X", toByte(rf), toByte(gf), toByte(bf)), true
}

func parseITermAnsiIndex(key string) (int, bool) {
	lower := strings.ToLower(strings.TrimSpace(key))
	if !strings.HasPrefix(lower, "ansi ") || !strings.HasSuffix(lower, " color") {
		return 0, false
	}
	mid := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(lower, "ansi "), " color"))
	n, err := strconv.Atoi(mid)
	if err != nil || n < 0 || n >= 16 {
		return 0, false
	}
	return n, true
}

// --- 2. Windows Terminal JSON/JSONC 与 VS Code 终端配色 JSON 解析 ---

func parseJSONColorSchemes(text, fallbackName string) ([]ColorScheme, string, error) {
	cleaned := formats.StripJSONCComments(text)
	var raw any
	if err := json.Unmarshal([]byte(cleaned), &raw); err != nil {
		return nil, "", err
	}

	switch node := raw.(type) {
	case []any:
		out := parseWTSchemeArray(node)
		if len(out) > 0 {
			return out, "wt", nil
		}
	case map[string]any:
		// 2a. 整份 Windows Terminal settings.json（含 schemes 数组）
		if arr, ok := node["schemes"].([]any); ok {
			out := parseWTSchemeArray(arr)
			if len(out) > 0 {
				return out, "wt", nil
			}
		}
		// 2b. VS Code settings.json（workbench.colorCustomizations）或平铺 terminal.* 对象
		if cc, ok := node["workbench.colorCustomizations"].(map[string]any); ok {
			if s, ok := parseVSCodeColorMap(cc, fallbackName); ok {
				return []ColorScheme{s}, "vscode", nil
			}
		}
		if colors, ok := node["colors"].(map[string]any); ok {
			name := firstNonEmpty(stringField(node, "name"), fallbackName)
			if s, ok := parseVSCodeColorMap(colors, name); ok {
				return []ColorScheme{s}, "vscode", nil
			}
		}
		if s, ok := parseVSCodeColorMap(node, fallbackName); ok {
			return []ColorScheme{s}, "vscode", nil
		}
		// 2c. 单个 Windows Terminal scheme 对象
		if s, ok := parseSingleWTScheme(node, fallbackName); ok {
			return []ColorScheme{s}, "wt", nil
		}
	}
	return nil, "", fmt.Errorf("JSON 中未包含可识别的终端配色字段")
}

func parseWTSchemeArray(arr []any) []ColorScheme {
	out := make([]ColorScheme, 0, len(arr))
	for i, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if s, ok := parseSingleWTScheme(m, fmt.Sprintf("WT Scheme %d", i+1)); ok {
			out = append(out, s)
		}
	}
	return out
}

func parseSingleWTScheme(m map[string]any, fallbackName string) (ColorScheme, bool) {
	lowerMap := make(map[string]string, len(m))
	for k, v := range m {
		if sv, ok := v.(string); ok {
			lowerMap[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(sv)
		}
	}
	var s ColorScheme
	s.Name = firstNonEmpty(lowerMap["name"], fallbackName)
	s.Source = "wt"
	s.Background = lowerMap["background"]
	s.Foreground = lowerMap["foreground"]
	s.Cursor = firstNonEmpty(lowerMap["cursorcolor"], lowerMap["cursor"])
	s.Selection = firstNonEmpty(lowerMap["selectionbackground"], lowerMap["selection"])

	wtKeys := [16][]string{
		{"black"}, {"red"}, {"green"}, {"yellow"},
		{"blue"}, {"purple", "magenta"}, {"cyan"}, {"white"},
		{"brightblack"}, {"brightred"}, {"brightgreen"}, {"brightyellow"},
		{"brightblue"}, {"brightpurple", "brightmagenta"}, {"brightcyan"}, {"brightwhite"},
	}
	for i, keys := range wtKeys {
		for _, k := range keys {
			if v := lowerMap[k]; v != "" {
				s.Palette[i] = v
				break
			}
		}
	}
	return finalizeScheme(s, fallbackName, "wt")
}

func parseVSCodeColorMap(m map[string]any, fallbackName string) (ColorScheme, bool) {
	get := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	hasTermKey := false
	for k := range m {
		if strings.HasPrefix(k, "terminal.") || strings.HasPrefix(k, "terminalCursor.") {
			hasTermKey = true
			break
		}
	}
	if !hasTermKey {
		return ColorScheme{}, false
	}

	var s ColorScheme
	s.Name = fallbackName
	s.Source = "vscode"
	s.Background = get("terminal.background", "editor.background")
	s.Foreground = get("terminal.foreground", "editor.foreground")
	s.Cursor = get("terminalCursor.foreground")
	s.CursorText = get("terminalCursor.background")
	s.Selection = get("terminal.selectionBackground")
	s.SelectionText = get("terminal.selectionForeground")
	ansiKeys := [16]string{
		"terminal.ansiBlack", "terminal.ansiRed", "terminal.ansiGreen", "terminal.ansiYellow",
		"terminal.ansiBlue", "terminal.ansiMagenta", "terminal.ansiCyan", "terminal.ansiWhite",
		"terminal.ansiBrightBlack", "terminal.ansiBrightRed", "terminal.ansiBrightGreen", "terminal.ansiBrightYellow",
		"terminal.ansiBrightBlue", "terminal.ansiBrightMagenta", "terminal.ansiBrightCyan", "terminal.ansiBrightWhite",
	}
	for i, k := range ansiKeys {
		s.Palette[i] = get(k)
	}
	return finalizeScheme(s, fallbackName, "vscode")
}

// --- 3. Alacritty TOML & WezTerm TOML 解析 ---

type tomlThemeDoc struct {
	Metadata struct {
		Name string `toml:"name"`
	} `toml:"metadata"`
	Colors struct {
		// WezTerm 平铺字段
		Foreground  string   `toml:"foreground"`
		Background  string   `toml:"background"`
		CursorBG    string   `toml:"cursor_bg"`
		CursorFG    string   `toml:"cursor_fg"`
		SelectionBG string   `toml:"selection_bg"`
		SelectionFG string   `toml:"selection_fg"`
		ANSI        []string `toml:"ansi"`
		Brights     []string `toml:"brights"`

		// Alacritty 分节字段
		Primary struct {
			Background string `toml:"background"`
			Foreground string `toml:"foreground"`
		} `toml:"primary"`
		Cursor struct {
			Text   string `toml:"text"`
			Cursor string `toml:"cursor"`
		} `toml:"cursor"`
		Selection struct {
			Text       string `toml:"text"`
			Background string `toml:"background"`
		} `toml:"selection"`
		Normal alacrittyColorGroup `toml:"normal"`
		Bright alacrittyColorGroup `toml:"bright"`
	} `toml:"colors"`
}

type alacrittyColorGroup struct {
	Black   string `toml:"black" yaml:"black"`
	Red     string `toml:"red" yaml:"red"`
	Green   string `toml:"green" yaml:"green"`
	Yellow  string `toml:"yellow" yaml:"yellow"`
	Blue    string `toml:"blue" yaml:"blue"`
	Magenta string `toml:"magenta" yaml:"magenta"`
	Cyan    string `toml:"cyan" yaml:"cyan"`
	White   string `toml:"white" yaml:"white"`
}

func parseTOMLColorSchemes(text, fallbackName string) ([]ColorScheme, string, error) {
	var doc tomlThemeDoc
	if _, err := toml.Decode(text, &doc); err != nil {
		return nil, "", err
	}
	name := firstNonEmpty(doc.Metadata.Name, fallbackName)

	// 优先识别 WezTerm（ansi / brights 数组或顶层 foreground/background）
	if len(doc.Colors.ANSI) > 0 || len(doc.Colors.Brights) > 0 || doc.Colors.Background != "" || doc.Colors.Foreground != "" {
		var s ColorScheme
		s.Name = name
		s.Source = "wezterm"
		s.Background = doc.Colors.Background
		s.Foreground = doc.Colors.Foreground
		s.Cursor = doc.Colors.CursorBG
		s.CursorText = doc.Colors.CursorFG
		s.Selection = doc.Colors.SelectionBG
		s.SelectionText = doc.Colors.SelectionFG
		for i := 0; i < len(doc.Colors.ANSI) && i < 8; i++ {
			s.Palette[i] = doc.Colors.ANSI[i]
		}
		for i := 0; i < len(doc.Colors.Brights) && i < 8; i++ {
			s.Palette[8+i] = doc.Colors.Brights[i]
		}
		if fin, ok := finalizeScheme(s, name, "wezterm"); ok {
			return []ColorScheme{fin}, "wezterm", nil
		}
	}

	// Alacritty TOML
	var s ColorScheme
	s.Name = name
	s.Source = "alacritty"
	s.Background = doc.Colors.Primary.Background
	s.Foreground = doc.Colors.Primary.Foreground
	s.Cursor = doc.Colors.Cursor.Cursor
	s.CursorText = doc.Colors.Cursor.Text
	s.Selection = doc.Colors.Selection.Background
	s.SelectionText = doc.Colors.Selection.Text
	fillAlacrittyPalette(&s, doc.Colors.Normal, doc.Colors.Bright)
	if fin, ok := finalizeScheme(s, name, "alacritty"); ok {
		return []ColorScheme{fin}, "alacritty", nil
	}
	return nil, "", fmt.Errorf("TOML 中未包含有效终端配色")
}

// --- 4. Alacritty YAML 解析 ---

type alacrittyYAMLDoc struct {
	Colors struct {
		Primary struct {
			Background string `yaml:"background"`
			Foreground string `yaml:"foreground"`
		} `yaml:"primary"`
		Cursor struct {
			Text   string `yaml:"text"`
			Cursor string `yaml:"cursor"`
		} `yaml:"cursor"`
		Selection struct {
			Text       string `yaml:"text"`
			Background string `yaml:"background"`
		} `yaml:"selection"`
		Normal alacrittyColorGroup `yaml:"normal"`
		Bright alacrittyColorGroup `yaml:"bright"`
	} `yaml:"colors"`
}

func parseAlacrittyYAML(text, fallbackName string) ([]ColorScheme, error) {
	var doc alacrittyYAMLDoc
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	var s ColorScheme
	s.Name = fallbackName
	s.Source = "alacritty"
	s.Background = doc.Colors.Primary.Background
	s.Foreground = doc.Colors.Primary.Foreground
	s.Cursor = doc.Colors.Cursor.Cursor
	s.CursorText = doc.Colors.Cursor.Text
	s.Selection = doc.Colors.Selection.Background
	s.SelectionText = doc.Colors.Selection.Text
	fillAlacrittyPalette(&s, doc.Colors.Normal, doc.Colors.Bright)
	fin, ok := finalizeScheme(s, fallbackName, "alacritty")
	if !ok {
		return nil, fmt.Errorf("YAML 中未包含有效 Alacritty 配色")
	}
	return []ColorScheme{fin}, nil
}

func fillAlacrittyPalette(s *ColorScheme, norm, bright alacrittyColorGroup) {
	s.Palette[0] = norm.Black
	s.Palette[1] = norm.Red
	s.Palette[2] = norm.Green
	s.Palette[3] = norm.Yellow
	s.Palette[4] = norm.Blue
	s.Palette[5] = norm.Magenta
	s.Palette[6] = norm.Cyan
	s.Palette[7] = norm.White
	s.Palette[8] = bright.Black
	s.Palette[9] = bright.Red
	s.Palette[10] = bright.Green
	s.Palette[11] = bright.Yellow
	s.Palette[12] = bright.Blue
	s.Palette[13] = bright.Magenta
	s.Palette[14] = bright.Cyan
	s.Palette[15] = bright.White
}

// --- 5. Ghostty 主题格式解析 ---

func parseGhosttyScheme(text, fallbackName string) ([]ColorScheme, error) {
	var s ColorScheme
	s.Name = fallbackName
	s.Source = "ghostty"
	hits := 0

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "background":
			s.Background = v
			hits++
		case "foreground":
			s.Foreground = v
			hits++
		case "cursor-color":
			s.Cursor = v
			hits++
		case "cursor-text":
			s.CursorText = v
			hits++
		case "selection-background":
			s.Selection = v
			hits++
		case "selection-foreground":
			s.SelectionText = v
			hits++
		case "palette":
			idxStr, colStr, ok := strings.Cut(v, "=")
			if !ok {
				continue
			}
			idx, err := strconv.Atoi(strings.TrimSpace(idxStr))
			if err == nil && idx >= 0 && idx < 16 {
				s.Palette[idx] = strings.TrimSpace(colStr)
				hits++
			}
		}
	}
	if hits < 2 {
		return nil, fmt.Errorf("非 Ghostty 主题格式")
	}
	fin, ok := finalizeScheme(s, fallbackName, "ghostty")
	if !ok {
		return nil, fmt.Errorf("未解析到有效 Ghostty 配色")
	}
	return []ColorScheme{fin}, nil
}

// --- 6. Kitty .conf 配色解析 ---

func parseKittyScheme(text, fallbackName string) ([]ColorScheme, error) {
	var s ColorScheme
	s.Name = fallbackName
	s.Source = "kitty"
	hits := 0

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "=") {
			continue // 避开 Ghostty/TOML 行
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		k := strings.ToLower(fields[0])
		v := fields[1]
		switch k {
		case "background":
			s.Background = v
			hits++
		case "foreground":
			s.Foreground = v
			hits++
		case "cursor":
			s.Cursor = v
			hits++
		case "cursor_text_color":
			s.CursorText = v
			hits++
		case "selection_background":
			s.Selection = v
			hits++
		case "selection_foreground":
			s.SelectionText = v
			hits++
		default:
			if strings.HasPrefix(k, "color") {
				if idx, err := strconv.Atoi(strings.TrimPrefix(k, "color")); err == nil && idx >= 0 && idx < 16 {
					s.Palette[idx] = v
					hits++
				}
			}
		}
	}
	if hits < 2 {
		return nil, fmt.Errorf("非 Kitty 配色格式")
	}
	fin, ok := finalizeScheme(s, fallbackName, "kitty")
	if !ok {
		return nil, fmt.Errorf("未解析到有效 Kitty 配色")
	}
	return []ColorScheme{fin}, nil
}

// --- 7. Xresources / .Xdefaults 解析 ---

func parseXresourcesScheme(text, fallbackName string) ([]ColorScheme, error) {
	var s ColorScheme
	s.Name = fallbackName
	s.Source = "xresources"
	hits := 0

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "!") || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if idx := strings.LastIndexAny(k, ".*"); idx >= 0 {
			k = k[idx+1:]
		}
		v = strings.TrimSpace(v)
		switch k {
		case "background":
			s.Background = v
			hits++
		case "foreground":
			s.Foreground = v
			hits++
		case "cursorcolor":
			s.Cursor = v
			hits++
		default:
			if strings.HasPrefix(k, "color") {
				if idx, err := strconv.Atoi(strings.TrimPrefix(k, "color")); err == nil && idx >= 0 && idx < 16 {
					s.Palette[idx] = v
					hits++
				}
			}
		}
	}
	if hits < 2 {
		return nil, fmt.Errorf("非 Xresources 格式")
	}
	fin, ok := finalizeScheme(s, fallbackName, "xresources")
	if !ok {
		return nil, fmt.Errorf("未解析到有效 Xresources 配色")
	}
	return []ColorScheme{fin}, nil
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// --- 导出与本地持久化 ---

// ExportGhosttyFormat 将配色方案导出为标准 Ghostty 主题文本
func ExportGhosttyFormat(s ColorScheme) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (exported by AgentDeck)\n", s.Name)
	for i, c := range s.Palette {
		if c != "" {
			fmt.Fprintf(&b, "palette = %d=%s\n", i, c)
		}
	}
	fmt.Fprintf(&b, "background = %s\n", s.Background)
	fmt.Fprintf(&b, "foreground = %s\n", s.Foreground)
	if s.Cursor != "" {
		fmt.Fprintf(&b, "cursor-color = %s\n", s.Cursor)
	}
	if s.CursorText != "" {
		fmt.Fprintf(&b, "cursor-text = %s\n", s.CursorText)
	}
	if s.Selection != "" {
		fmt.Fprintf(&b, "selection-background = %s\n", s.Selection)
	}
	if s.SelectionText != "" {
		fmt.Fprintf(&b, "selection-foreground = %s\n", s.SelectionText)
	}
	return b.String()
}

// ExportWindowsTerminalJSON 将配色方案导出为 Windows Terminal schemes 条目 JSON
func ExportWindowsTerminalJSON(s ColorScheme) string {
	obj := map[string]string{
		"name":         s.Name,
		"background":   s.Background,
		"foreground":   s.Foreground,
		"black":        s.Palette[0],
		"red":          s.Palette[1],
		"green":        s.Palette[2],
		"yellow":       s.Palette[3],
		"blue":         s.Palette[4],
		"purple":       s.Palette[5],
		"cyan":         s.Palette[6],
		"white":        s.Palette[7],
		"brightBlack":  s.Palette[8],
		"brightRed":    s.Palette[9],
		"brightGreen":  s.Palette[10],
		"brightYellow": s.Palette[11],
		"brightBlue":   s.Palette[12],
		"brightPurple": s.Palette[13],
		"brightCyan":   s.Palette[14],
		"brightWhite":  s.Palette[15],
	}
	if s.Cursor != "" {
		obj["cursorColor"] = s.Cursor
	}
	if s.Selection != "" {
		obj["selectionBackground"] = s.Selection
	}
	raw, _ := json.MarshalIndent(obj, "", "  ")
	return string(raw)
}

// MergeColorSchemes 将导入方案并入现有自定义主题库（同名/同 ID 更新，新方案追加）
func MergeColorSchemes(existing, incoming []ColorScheme) (merged []ColorScheme, added, updated int) {
	merged = append([]ColorScheme(nil), existing...)
	indexByID := make(map[string]int, len(merged))
	indexByName := make(map[string]int, len(merged))
	for i, s := range merged {
		indexByID[strings.ToLower(s.ID)] = i
		indexByName[strings.ToLower(s.Name)] = i
	}
	for _, item := range incoming {
		fin, ok := finalizeScheme(item, item.Name, item.Source)
		if !ok {
			continue
		}
		if idx, ok := indexByID[strings.ToLower(fin.ID)]; ok {
			merged[idx] = fin
			updated++
			continue
		}
		if idx, ok := indexByName[strings.ToLower(fin.Name)]; ok {
			fin.ID = merged[idx].ID
			merged[idx] = fin
			updated++
			continue
		}
		indexByID[strings.ToLower(fin.ID)] = len(merged)
		indexByName[strings.ToLower(fin.Name)] = len(merged)
		merged = append(merged, fin)
		added++
	}
	return merged, added, updated
}

// LoadCustomSchemes 读取用户导入保存的自定义终端配色库
func LoadCustomSchemes(path string) ([]ColorScheme, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []ColorScheme
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]ColorScheme, 0, len(list))
	for _, item := range list {
		if fin, ok := finalizeScheme(item, item.Name, item.Source); ok {
			out = append(out, fin)
		}
	}
	return out, nil
}

// SaveCustomSchemesAtomic 通过临时文件原子替换保存自定义终端配色库
func SaveCustomSchemesAtomic(path string, schemes []ColorScheme) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(schemes, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
