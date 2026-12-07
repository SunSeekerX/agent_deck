package i18n

import (
	"strings"

	mygoi18n "github.com/egoist/mygo/i18n"
)

// LocaleInfo 描述应用内置支持的单个语言/地区及其渲染特性
type LocaleInfo struct {
	Tag           string // 标准 BCP 47 标签（唯一标识）
	NativeName    string // 母语自称（在语言选择器中恒定展示，避免切换后找不到切回入口）
	EnglishName   string // 英文名称（便于搜索、CLI 与日志）
	RTL           bool   // 是否从右向左书写与镜像布局（阿拉伯语等）
	CJK           bool   // 是否中日韩表意文字（影响窄列宽与默认紧凑排版）
	ChineseRegion bool   // 是否大中华区域语言（用于网络诊断与镜像源智能排序）
}

// SupportedLocales 定义 AgentDeck 全量内置支持的 16 种全球主流语言（含 RTL 阿拉伯语）
var SupportedLocales = []LocaleInfo{
	{Tag: "zh-Hans", NativeName: "简体中文", EnglishName: "Simplified Chinese", CJK: true, ChineseRegion: true},
	{Tag: "en", NativeName: "English", EnglishName: "English"},
	{Tag: "zh-Hant", NativeName: "繁體中文", EnglishName: "Traditional Chinese", CJK: true, ChineseRegion: true},
	{Tag: "ja", NativeName: "日本語", EnglishName: "Japanese", CJK: true},
	{Tag: "ko", NativeName: "한국어", EnglishName: "Korean", CJK: true},
	{Tag: "de", NativeName: "Deutsch", EnglishName: "German"},
	{Tag: "fr", NativeName: "Français", EnglishName: "French"},
	{Tag: "es", NativeName: "Español", EnglishName: "Spanish"},
	{Tag: "pt-BR", NativeName: "Português (Brasil)", EnglishName: "Portuguese (Brazil)"},
	{Tag: "ru", NativeName: "Русский", EnglishName: "Russian"},
	{Tag: "it", NativeName: "Italiano", EnglishName: "Italian"},
	{Tag: "pl", NativeName: "Polski", EnglishName: "Polish"},
	{Tag: "vi", NativeName: "Tiếng Việt", EnglishName: "Vietnamese"},
	{Tag: "id", NativeName: "Bahasa Indonesia", EnglishName: "Indonesian"},
	{Tag: "tr", NativeName: "Türkçe", EnglishName: "Turkish"},
	{Tag: "ar", NativeName: "العربية", EnglishName: "Arabic", RTL: true},
}

var (
	supportedTags, localeInfoByTag = buildLocaleIndex()
)

func buildLocaleIndex() ([]string, map[string]LocaleInfo) {
	tags := make([]string, len(SupportedLocales))
	byTag := make(map[string]LocaleInfo, len(SupportedLocales))
	for i, info := range SupportedLocales {
		tags[i] = info.Tag
		byTag[info.Tag] = info
	}
	return tags, byTag
}

// SupportedTags 返回传给 mygo.App.SetLanguages 的全部 BCP 47 语言标签（英文置顶作为未支持系统语言的兜底，与 ResolveLocale 保持一致）
func SupportedTags() []string {
	out := make([]string, 0, len(supportedTags))
	out = append(out, "en")
	for _, tag := range supportedTags {
		if tag != "en" {
			out = append(out, tag)
		}
	}
	return out
}

// IsAutoLocale 判断输入参数是否显式请求跟随操作系统语言（"auto" / "system"）
func IsAutoLocale(raw string) bool {
	s := strings.TrimSpace(raw)
	return strings.EqualFold(s, "auto") || strings.EqualFold(s, "system")
}

// InfoFor 返回指定语言的元数据，未知时回退 en
func InfoFor(tag string) LocaleInfo {
	if info, ok := localeInfoByTag[tag]; ok {
		return info
	}
	norm := NormalizeLocale(tag)
	if info, ok := localeInfoByTag[norm]; ok {
		return info
	}
	return localeInfoByTag["en"]
}

// NormalizeLocale 将任意大小写、下划线或区域变体规范化为本应用支持的 16 个标准 BCP 47 标签之一；
// 传入 "" 或 "auto" 时返回 ""（表示跟随系统）。
func NormalizeLocale(raw string) string {
	if _, ok := localeInfoByTag[raw]; ok {
		return raw
	}
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "auto") || strings.EqualFold(s, "system") {
		return ""
	}
	s = strings.ReplaceAll(s, "_", "-")
	lower := strings.ToLower(s)

	// 常见中文地区别名精确归类（简中 vs 繁中）
	switch {
	case lower == "zh" || lower == "zh-cn" || lower == "zh-sg" || lower == "zh-hans" || strings.HasPrefix(lower, "zh-hans-"):
		return "zh-Hans"
	case lower == "zh-tw" || lower == "zh-hk" || lower == "zh-mo" || lower == "zh-hant" || strings.HasPrefix(lower, "zh-hant-"):
		return "zh-Hant"
	case lower == "pt" || strings.HasPrefix(lower, "pt-"):
		return "pt-BR"
	case lower == "in" || lower == "id" || strings.HasPrefix(lower, "id-"):
		return "id"
	}

	if norm := mygoi18n.Normalize(s); norm != "" {
		if _, ok := localeInfoByTag[norm]; ok {
			return norm
		}
		if matched := mygoi18n.Match([]string{norm}, supportedTags); matched != "" {
			// Match 在完全不匹配时会回退到 supported[0]，此处只在主语言前缀相同时接受
			if strings.EqualFold(mygoi18n.Base(norm), mygoi18n.Base(matched)) {
				return matched
			}
		}
	}

	base := strings.ToLower(mygoi18n.Base(s))
	for _, info := range SupportedLocales {
		if strings.EqualFold(mygoi18n.Base(info.Tag), base) {
			return info.Tag
		}
	}
	return ""
}

// ResolveLocale 按优先级（CLI/环境覆盖 > 用户配置 > 操作系统首选语言 > 默认回退）解析生效语言标签；
// 当 override 显式为 "auto"/"system" 时，强制覆盖已保存配置并直接跟随操作系统首选语言。
func ResolveLocale(override, configured string, preferred []string) string {
	if tag := NormalizeLocale(override); tag != "" {
		return tag
	}
	if !IsAutoLocale(override) {
		if tag := NormalizeLocale(configured); tag != "" {
			return tag
		}
	}
	for _, pref := range preferred {
		if tag := NormalizeLocale(pref); tag != "" {
			return tag
		}
	}
	// 存在系统偏好语言但均不在支持列表中（如 sv-SE）时，统一回退英文
	if len(preferred) > 0 {
		return "en"
	}
	return "zh-Hans"
}

// HostLocaleTarget 计算应同步给 mygo.App.SetLocale 的目标参数：
// 显式指定语言时返回规范标签；跟随系统（auto）且宿主匹配结果与 ResolveLocale 一致时返回 "" 以保留 OS 动态变更能力，否则返回解析后的精确标签确保业务界面与 MyGo 控件零偏差。
func HostLocaleTarget(override, configured string, preferred []string) string {
	resolved := ResolveLocale(override, configured, preferred)
	if tag := NormalizeLocale(override); tag != "" {
		return tag
	}
	if !IsAutoLocale(override) {
		if tag := NormalizeLocale(configured); tag != "" {
			return tag
		}
	}
	if len(preferred) > 0 {
		hostTags := SupportedTags()
		matched := mygoi18n.Match(preferred, hostTags)
		if matched == "" && len(hostTags) > 0 {
			matched = hostTags[0]
		}
		if matched == resolved {
			return ""
		}
	}
	return resolved
}

// FallbackChain 返回指定语言的词条回退链
func FallbackChain(tag string) []string {
	norm := NormalizeLocale(tag)
	switch norm {
	case "zh-Hans":
		return []string{"zh-Hans", "en"}
	case "zh-Hant":
		return []string{"zh-Hant", "zh-Hans", "en"}
	case "en", "":
		return []string{"en", "zh-Hans"}
	default:
		return []string{norm, "en", "zh-Hans"}
	}
}

// IsRTL 判断指定语言是否使用右到左镜像排版
func IsRTL(tag string) bool {
	return InfoFor(tag).RTL
}

// IsCJK 判断指定语言是否为中日韩表意文字
func IsCJK(tag string) bool {
	return InfoFor(tag).CJK
}

// PreferChineseRegion 判断是否优先排序中国大陆网络节点与国内镜像源
func PreferChineseRegion(tag string) bool {
	return InfoFor(tag).ChineseRegion
}

// 内嵌开源 OFL 1.1 圆润可变字体注册名（由 workbench 通过 ui.RegisterFont 自动注册）
const (
	BuiltinFontNunito = "AgentDeck Nunito"
	BuiltinFontRubik  = "AgentDeck Rubik"
)

// DefaultFontStack 返回按各国审美习惯优化的圆润界面字体栈（末尾保留 CJK 防缺字回退）：
// 12 种非 CJK 语言置顶内嵌开源圆润体（Nunito / Rubik）开箱即圆润；简/繁/日/韩置顶各国国民圆润体。
func DefaultFontStack(tag string) string {
	switch NormalizeLocale(tag) {
	case "zh-Hans":
		return "圆体-简, Yuanti SC, 源泉圓體月 M, GenSenRounded2 JP M, 幼圆, YouYuan, HarmonyOS Sans SC, " + BuiltinFontNunito + ", Microsoft YaHei UI"
	case "zh-Hant":
		return "jf-openhuninn-2.1, jf-openhuninn-2.0, GenSenRounded2 TW M, GenSenRounded TW M, 源泉圓體月 M, PingFang TC, Noto Sans TC, " + BuiltinFontNunito + ", Microsoft JhengHei UI"
	case "ja":
		return "M PLUS Rounded 1c, Zen Maru Gothic, Kosugi Maru, HGMaruGothicMPRO, Hiragino Maru Gothic ProN, BIZ UDPGothic, " + BuiltinFontNunito + ", Yu Gothic UI, Meiryo UI, Microsoft YaHei UI"
	case "ko":
		return "NanumSquareRound, NanumSquareRoundB, Pretendard, SUIT, Spoqa Han Sans Neo, Noto Sans KR, " + BuiltinFontNunito + ", Malgun Gothic, Microsoft YaHei UI"
	case "ar":
		return BuiltinFontRubik + ", Tajawal, Readex Pro, Cairo, IBM Plex Sans Arabic, Segoe UI, Tahoma, Arial, Microsoft YaHei UI"
	case "vi":
		return BuiltinFontNunito + ", Be Vietnam Pro, Plus Jakarta Sans, Segoe UI Variable Text, Segoe UI, HarmonyOS Sans SC, Microsoft YaHei UI"
	case "ru":
		return BuiltinFontNunito + ", " + BuiltinFontRubik + ", Golos Text, Manrope, Segoe UI Variable Text, Segoe UI, HarmonyOS Sans SC, Microsoft YaHei UI"
	default:
		return BuiltinFontNunito + ", " + BuiltinFontRubik + ", SF Pro Rounded, Plus Jakarta Sans, Inter, Segoe UI Variable Text, Segoe UI, HarmonyOS Sans SC, Microsoft YaHei UI"
	}
}

// SystemFontStack 返回“系统默认”风格下按各国现代清晰习惯优化的原生字体栈
func SystemFontStack(tag string) string {
	switch NormalizeLocale(tag) {
	case "zh-Hans":
		return "Segoe UI, HarmonyOS Sans SC, Microsoft YaHei UI"
	case "zh-Hant":
		return "Segoe UI, Noto Sans TC, Microsoft JhengHei UI, Microsoft YaHei UI"
	case "ja":
		return "BIZ UDPGothic, Yu Gothic UI, Meiryo UI, Segoe UI, Microsoft YaHei UI"
	case "ko":
		return "Pretendard, SUIT, Malgun Gothic, Segoe UI, Microsoft YaHei UI"
	case "ar":
		return "IBM Plex Sans Arabic, Cairo, Segoe UI, Tahoma, Arial, Microsoft YaHei UI"
	case "vi":
		return "Be Vietnam Pro, Segoe UI Variable Text, Segoe UI, Microsoft YaHei UI"
	case "ru":
		return "Golos Text, Inter, Segoe UI Variable Text, Segoe UI, Microsoft YaHei UI"
	default:
		return "Segoe UI Variable Text, Inter, Segoe UI, Microsoft YaHei UI"
	}
}
