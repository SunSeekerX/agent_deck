package termkit

import (
	"slices"
	"strings"
)

// SystemFont 表示本机已安装的一个字体族及其本地化显示名与等宽分类标记
type SystemFont struct {
	Family      string `json:"family"`                // DirectWrite / 规范字体族名（写入配置与渲染栈）
	DisplayName string `json:"displayName,omitempty"` // 本机语言下的本地化字体名（如 "微软雅黑"；与 Family 相同时为空）
	Monospace   bool   `json:"monospace"`
}

// Label 返回适合列表展示的字体名称（含中文本地化名时展示为 "微软雅黑 · Microsoft YaHei"）
func (f SystemFont) Label() string {
	disp := strings.TrimSpace(f.DisplayName)
	fam := strings.TrimSpace(f.Family)
	if disp != "" && fam != "" && !strings.EqualFold(disp, fam) {
		return disp + " · " + fam
	}
	if fam != "" {
		return fam
	}
	return disp
}

// MatchesQuery 判断字体是否匹配搜索关键字（同时匹配英文规范族名与中文本地化展示名）
func (f SystemFont) MatchesQuery(q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(f.Family), q) {
		return true
	}
	return f.DisplayName != "" && strings.Contains(strings.ToLower(f.DisplayName), q)
}

// ListSystemFonts 枚举当前操作系统已安装的全部字体（等宽字体优先标记并按名称去重排序）
func ListSystemFonts() []SystemFont {
	return listSystemFontsOS()
}

// IsLikelyMonospaceFont 结合系统标记与主流编程/终端字体名启发式判断是否为等宽字体
func IsLikelyMonospaceFont(family string) bool {
	lower := strings.ToLower(strings.TrimSpace(family))
	if lower == "" {
		return false
	}
	hints := []string{
		"mono", "code", "term", "console", "consolas", "courier", "fixed",
		"nerd", "nf", "cascadia", "fira", "jetbrains", "iosevka", "sarasa",
		"maple", "meslo", "hack", "menlo", "monaco", "inconsolata", "source code",
		"ubuntu mono", "roboto mono", "sf mono", "victor", "geist mono",
		"berkeley", "fantasque", "hermit", "agave", "monaspace", "commitmono",
		"lilex", "intel one", "0xproto", "blex", "caskaydia", "dejavu sans mono",
		"liberation mono", "droid sans mono", "anonymous pro", "simsun", "nsimsun",
		"新宋体", "宋体", "等距更纱", "更纱黑体",
	}
	for _, h := range hints {
		if strings.Contains(lower, h) {
			return true
		}
	}
	return false
}

// NormalizeFontList 对字体列表按大小写不敏感去重，并按“等宽优先 -> 名称字母序”排序
func NormalizeFontList(in []SystemFont) []SystemFont {
	byKey := make(map[string]SystemFont, len(in))
	for _, f := range in {
		name := strings.TrimSpace(f.Family)
		if name == "" || strings.HasPrefix(name, "@") {
			continue
		}
		key := strings.ToLower(name)
		disp := strings.TrimSpace(f.DisplayName)
		if strings.EqualFold(disp, name) {
			disp = ""
		}
		mono := f.Monospace || IsLikelyMonospaceFont(name) || IsLikelyMonospaceFont(disp)
		if prev, exists := byKey[key]; exists {
			if mono && !prev.Monospace {
				prev.Monospace = true
			}
			if prev.DisplayName == "" && disp != "" {
				prev.DisplayName = disp
			}
			byKey[key] = prev
			continue
		}
		byKey[key] = SystemFont{Family: name, DisplayName: disp, Monospace: mono}
	}
	out := make([]SystemFont, 0, len(byKey))
	for _, f := range byKey {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b SystemFont) int {
		if a.Monospace != b.Monospace {
			if a.Monospace {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Family), strings.ToLower(b.Family)); c != 0 {
			return c
		}
		return strings.Compare(a.Family, b.Family)
	})
	return out
}

// ComposeFontStack 将主字体名与回退字体栈拼接并去重，保证中英文与 Nerd Font 图标完整回退
func ComposeFontStack(primary, fallback string) string {
	var parts []string
	seen := map[string]bool{}
	add := func(raw string) {
		for _, seg := range strings.Split(raw, ",") {
			s := strings.TrimSpace(seg)
			if s == "" {
				continue
			}
			key := strings.ToLower(s)
			if seen[key] {
				continue
			}
			seen[key] = true
			parts = append(parts, s)
		}
	}
	add(primary)
	add(fallback)
	if !seen["monospace"] {
		parts = append(parts, "monospace")
	}
	return strings.Join(parts, ", ")
}

// PrimaryFontName 提取字体栈中的第一个主字体名（供 UI 高亮显示当前选中字体）
func PrimaryFontName(stack string) string {
	for _, seg := range strings.Split(stack, ",") {
		if s := strings.TrimSpace(seg); s != "" {
			return s
		}
	}
	return ""
}
