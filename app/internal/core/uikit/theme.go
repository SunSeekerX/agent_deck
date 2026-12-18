package uikit

import (
	"math"
	"strings"
	"sync"

	"agent_deck/assets"
	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	registerNunitoFontOnce sync.Once
	registerRubikFontOnce  sync.Once
)

// ensureBuiltinRoundedFonts 注册随应用打包的开源 OFL 圆润可变字体：
// Nunito 覆盖拉丁/越/俄，Rubik 仅在阿拉伯语/RTL 激活时惰性注册，降低启动开销。
func ensureBuiltinRoundedFonts(locale string) {
	registerNunitoFontOnce.Do(func() {
		if len(assets.FontNunitoTTF) > 0 {
			_ = ui.RegisterFont(assets.FontNunitoTTF, i18n.BuiltinFontNunito)
		}
	})
	if i18n.IsRTL(locale) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "ar") {
		registerRubikFontOnce.Do(func() {
			if len(assets.FontRubikTTF) > 0 {
				_ = ui.RegisterFont(assets.FontRubikTTF, i18n.BuiltinFontRubik)
			}
		})
	}
}

// MonoFontFamily 优先使用圆润编程等宽字体，自动回退系统等宽字体
const MonoFontFamily = "Maple Mono NF CN, Cascadia Code, Consolas, monospace"

// FontFamilyForLocale 按字体偏好与当前界面语言返回 DirectWrite 字体栈（保留 CJK 防缺字回退）
func FontFamilyForLocale(style appcfg.FontStyle, locale string) string {
	ensureBuiltinRoundedFonts(locale)
	switch style {
	case appcfg.FontGenSen:
		return "源泉圓體月 M, GenSenRounded2 JP M, 源泉圓體月 R, 圆体-简, 幼圆, Microsoft YaHei UI"
	case appcfg.FontWenKai:
		return "霞鹜文楷, LXGW WenKai, HarmonyOS Sans SC, Microsoft YaHei UI"
	case appcfg.FontHarmony:
		return "HarmonyOS Sans SC, Segoe UI, Microsoft YaHei UI"
	case appcfg.FontSarasa:
		return "Sarasa UI SC, Sarasa Gothic SC, HarmonyOS Sans SC, Microsoft YaHei UI"
	case appcfg.FontPingFang:
		return "PingFang SC, Hiragino Sans GB, HarmonyOS Sans SC, Microsoft YaHei UI"
	case appcfg.FontYaHei:
		return "Microsoft YaHei UI, Microsoft YaHei, Segoe UI"
	case appcfg.FontSystem:
		return i18n.SystemFontStack(locale)
	default:
		return i18n.DefaultFontStack(locale)
	}
}

// FontFamilyFor 按字体偏好与当前活跃语言返回 DirectWrite 字体栈
func FontFamilyFor(style appcfg.FontStyle) string {
	return FontFamilyForLocale(style, i18n.Active())
}

// EffectiveUIFontFamilyForLocale 返回指定语言下最终生效的界面显示字体栈（支持自定义字体名置顶并保留防缺字回退）
func EffectiveUIFontFamilyForLocale(style appcfg.FontStyle, custom, locale string) string {
	base := FontFamilyForLocale(style, locale)
	c := strings.TrimSpace(custom)
	if c == "" {
		return base
	}
	if strings.EqualFold(c, base) {
		return base
	}
	return c + ", " + base
}

// EffectiveUIFontFamily 返回最终生效的界面显示字体栈（支持自定义字体名置顶并保留中文防缺字回退）
func EffectiveUIFontFamily(style appcfg.FontStyle, custom string) string {
	return EffectiveUIFontFamilyForLocale(style, custom, i18n.Active())
}

// EffectiveMonoFontFamily 返回最终生效的等宽字体栈（支持自定义等宽字体并保留安全回退）
func EffectiveMonoFontFamily(custom string) string {
	c := strings.TrimSpace(custom)
	if c == "" || strings.EqualFold(c, MonoFontFamily) {
		return MonoFontFamily
	}
	return c + ", " + MonoFontFamily
}

// FontStyleLabel 返回当前活跃语言下的字体风格名称
func FontStyleLabel(style appcfg.FontStyle) string {
	switch style {
	case appcfg.FontGenSen:
		return i18n.T("t_font_style_gensen")
	case appcfg.FontWenKai:
		return i18n.T("t_font_style_wenkai")
	case appcfg.FontHarmony:
		return i18n.T("t_font_style_harmony")
	case appcfg.FontSarasa:
		return i18n.T("t_font_style_sarasa")
	case appcfg.FontPingFang:
		return i18n.T("t_font_style_pingfang")
	case appcfg.FontYaHei:
		return i18n.T("t_font_style_yahei")
	case appcfg.FontSystem:
		return i18n.T("t_font_style_system")
	default:
		return i18n.T("t_font_style_rounded")
	}
}

// AllFontStyles 列出所有内置界面字体风格预设
var AllFontStyles = []appcfg.FontStyle{
	appcfg.FontRounded,
	appcfg.FontGenSen,
	appcfg.FontWenKai,
	appcfg.FontHarmony,
	appcfg.FontSarasa,
	appcfg.FontPingFang,
	appcfg.FontYaHei,
	appcfg.FontSystem,
}

// MonoFontPreset 描述一个界面等宽字体预设项
type MonoFontPreset struct {
	ID       string
	Label    string
	LabelKey string
	Family   string
}

// DisplayLabel 返回当前活跃语言下的等宽字体预设显示名
func (m MonoFontPreset) DisplayLabel() string {
	if m.LabelKey != "" {
		return i18n.T(m.LabelKey)
	}
	return m.Label
}

// UIMonoFontPresets 列出常用等宽代码/日志显示字体快选
var UIMonoFontPresets = []MonoFontPreset{
	{ID: "default", LabelKey: "t_font_mono_default", Family: ""},
	{ID: "cascadia", Label: "Cascadia Code", Family: "Cascadia Code"},
	{ID: "jetbrains", Label: "JetBrains Mono", Family: "JetBrains Mono"},
	{ID: "sarasa", Label: "Sarasa Mono SC", Family: "Sarasa Mono SC"},
	{ID: "consolas", Label: "Consolas", Family: "Consolas"},
}

// ThemePresetMeta 描述一套可切换主题的元数据、质感特征与色块预览（涵盖护眼默认与全部 16 套精选主题）
type ThemePresetMeta struct {
	ID            string
	Name          string
	GroupID       string
	Group         string
	StyleHint     string
	PreviewBg     mygostyle.Color
	PreviewCard   mygostyle.Color
	PreviewAccent mygostyle.Color
}

// AllThemePresets 保存内置全部 17 套主题的静态元数据基线
var AllThemePresets = []ThemePresetMeta{
	// 现代质感
	{ID: "default", GroupID: "modern", PreviewBg: mygostyle.Hex("#ECEFF4"), PreviewCard: mygostyle.Hex("#F5F7FA"), PreviewAccent: mygostyle.Hex("#2563EB")},
	{ID: "liquid_glass", GroupID: "modern", PreviewBg: mygostyle.Hex("#DCE9F8"), PreviewCard: mygostyle.Hex("#FFFFFF"), PreviewAccent: mygostyle.Hex("#007AFF")},
	{ID: "macos", GroupID: "modern", PreviewBg: mygostyle.Hex("#F5F5F7"), PreviewCard: mygostyle.Hex("#FFFFFF"), PreviewAccent: mygostyle.Hex("#007AFF")},
	{ID: "azure", GroupID: "modern", PreviewBg: mygostyle.Hex("#DFF1FE"), PreviewCard: mygostyle.Hex("#F8FCFF"), PreviewAccent: mygostyle.Hex("#2563EB")},
	{ID: "smartisan", GroupID: "modern", PreviewBg: mygostyle.Hex("#3C3028"), PreviewCard: mygostyle.Hex("#F5F0EB"), PreviewAccent: mygostyle.Hex("#C0392B")},
	{ID: "neon_hk", GroupID: "modern", PreviewBg: mygostyle.Hex("#110D1E"), PreviewCard: mygostyle.Hex("#1E1530"), PreviewAccent: mygostyle.Hex("#E63950")},

	// 国风雅韵
	{ID: "celadon", GroupID: "guofeng", PreviewBg: mygostyle.Hex("#D4EAEC"), PreviewCard: mygostyle.Hex("#F6FBFC"), PreviewAccent: mygostyle.Hex("#52858A")},
	{ID: "cinnabar", GroupID: "guofeng", PreviewBg: mygostyle.Hex("#E8DBD5"), PreviewCard: mygostyle.Hex("#F8F0EB"), PreviewAccent: mygostyle.Hex("#B84A4A")},
	{ID: "jade", GroupID: "guofeng", PreviewBg: mygostyle.Hex("#1F4A30"), PreviewCard: mygostyle.Hex("#356649"), PreviewAccent: mygostyle.Hex("#7EB08C")},
	{ID: "indigo", GroupID: "guofeng", PreviewBg: mygostyle.Hex("#F0ECE4"), PreviewCard: mygostyle.Hex("#FFFDF8"), PreviewAccent: mygostyle.Hex("#3A5A8C")},
	{ID: "amber", GroupID: "guofeng", PreviewBg: mygostyle.Hex("#F0E4CC"), PreviewCard: mygostyle.Hex("#FFFAEB"), PreviewAccent: mygostyle.Hex("#C49A3A")},
	{ID: "rouge", GroupID: "guofeng", PreviewBg: mygostyle.Hex("#FCE8EC"), PreviewCard: mygostyle.Hex("#FFFCFE"), PreviewAccent: mygostyle.Hex("#B85A6A")},

	// 管理端经典
	{ID: "slate", GroupID: "classic", PreviewBg: mygostyle.Hex("#1E293B"), PreviewCard: mygostyle.Hex("#F6F7F9"), PreviewAccent: mygostyle.Hex("#585CE5")},
	{ID: "zinc", GroupID: "classic", PreviewBg: mygostyle.Hex("#E2E3E7"), PreviewCard: mygostyle.Hex("#F2F2F4"), PreviewAccent: mygostyle.Hex("#32353E")},
	{ID: "emerald", GroupID: "classic", PreviewBg: mygostyle.Hex("#192D24"), PreviewCard: mygostyle.Hex("#EEF4F0"), PreviewAccent: mygostyle.Hex("#167554")},
	{ID: "classic", GroupID: "classic", PreviewBg: mygostyle.Hex("#283647"), PreviewCard: mygostyle.Hex("#F2F4F7"), PreviewAccent: mygostyle.Hex("#1F64BA")},
	{ID: "muted", GroupID: "classic", PreviewBg: mygostyle.Hex("#282522"), PreviewCard: mygostyle.Hex("#F3F0EA"), PreviewAccent: mygostyle.Hex("#675E56")},
}

// ThemePresetGroups 返回稳定主题分组 ID 顺序，用于设置抽屉井然展示全部主题
var ThemePresetGroups = []string{"modern", "guofeng", "classic"}

// ThemeGroupLabel 返回当前活跃语言下的主题分组标题
func ThemeGroupLabel(groupID string) string {
	switch groupID {
	case "modern":
		return i18n.T("t_theme_group_modern")
	case "guofeng":
		return i18n.T("t_theme_group_guofeng")
	case "classic":
		return i18n.T("t_theme_group_classic")
	default:
		return groupID
	}
}

// ThemePresets 返回所有内置主题元数据（共 17 套，动态填充当前语言文案）
func ThemePresets() []ThemePresetMeta {
	out := make([]ThemePresetMeta, len(AllThemePresets))
	for i, m := range AllThemePresets {
		m.Name = ThemePresetName(m.ID)
		m.Group = ThemeGroupLabel(m.GroupID)
		m.StyleHint = ThemePresetHint(m.ID)
		out[i] = m
	}
	return out
}

// ThemePresetName 返回指定主题 ID 在当前活跃语言下的显示名
func ThemePresetName(preset string) string {
	id := normalizePresetKey(preset)
	for _, m := range AllThemePresets {
		if m.ID == id {
			return i18n.T("t_theme_preset_" + m.ID + "_name")
		}
	}
	return i18n.T("t_theme_preset_default_name")
}

// ThemePresetHint 返回指定主题 ID 在当前活跃语言下的材质/质感特征说明
func ThemePresetHint(preset string) string {
	id := normalizePresetKey(preset)
	for _, m := range AllThemePresets {
		if m.ID == id {
			return i18n.T("t_theme_preset_" + m.ID + "_hint")
		}
	}
	return i18n.T("t_theme_preset_default_hint")
}

func normalizePresetKey(preset string) string {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "", "default", "soft", "obsidian":
		return "default"
	case "neonhk", "neon-hk", "neon_hk":
		return "neon_hk"
	case "liquidglass", "liquid-glass", "liquid_glass":
		return "liquid_glass"
	default:
		return strings.ToLower(strings.TrimSpace(preset))
	}
}

// Palette 定义长期盯屏友好的护眼日夜视觉色板与原生 GPU 材质、几何和光影令牌
type Palette struct {
	PresetID       string
	Dark           bool
	Radius         float32
	FontScale      float32
	FontWeight     int
	MonoFont       string
	MonoFontWeight int

	// 差异化形态几何令牌（决定每套主题独特的轮廓语言与阴影层次）
	CardRadius     float32
	ControlRadius  float32
	ChipRadius     float32
	CardShadowY    float32
	CardShadowBlur float32

	// 背景层级：避免日间大面积刺眼纯白与夜间高反差死黑
	Canvas       mygostyle.Color
	Rail         mygostyle.Color
	TopBar       mygostyle.Color
	Card         mygostyle.Color
	CardHover    mygostyle.Color
	CardSelected mygostyle.Color
	SurfaceSub   mygostyle.Color
	Input        mygostyle.Color
	InputFocus   mygostyle.Color
	Drawer       mygostyle.Color
	StatusBar    mygostyle.Color
	CodeBg       mygostyle.Color

	// 主侧边栏独立视觉体系（锤子胡桃木、岩灰紫/松烟绿/经典蓝/莫兰迪深色对比侧栏）
	NavDark          bool
	NavBg            mygostyle.Color
	NavGradFrom      mygostyle.Color
	NavGradTo        mygostyle.Color
	NavText          mygostyle.Color
	NavTextSecondary mygostyle.Color
	NavTextMuted     mygostyle.Color
	NavActiveBg      mygostyle.Color
	NavActiveBorder  mygostyle.Color
	NavActiveText    mygostyle.Color
	NavActiveAccent  mygostyle.Color
	NavHoverBg       mygostyle.Color
	NavDivider       mygostyle.Color
	NavBadgeBg       mygostyle.Color
	NavBadgeFg       mygostyle.Color

	// 原生 GPU 材质、光晕与纹饰令牌
	CardDecor        string
	CanvasGradFrom   mygostyle.Color
	CanvasGradTo     mygostyle.Color
	Orb1             mygostyle.Color
	Orb2             mygostyle.Color
	Orb3             mygostyle.Color
	CardGradTop      mygostyle.Color
	CardGradBottom   mygostyle.Color
	CardBorderGrad   mygostyle.Color
	CardDashedBorder bool
	CardBlurRadius   float32
	DrawerBlurRadius float32
	UseLiquidGlass   bool
	InputInsetShadow mygostyle.Color
	PrimaryGradTop   mygostyle.Color
	PrimaryBorder    mygostyle.Color
	OrnamentColor    mygostyle.Color
	OrnamentAltColor mygostyle.Color

	// 描边与分隔线
	Border       mygostyle.Color
	BorderStrong mygostyle.Color
	BorderAccent mygostyle.Color
	InnerGlow    mygostyle.Color
	Divider      mygostyle.Color

	// 文字层级
	Text          mygostyle.Color
	TextSecondary mygostyle.Color
	TextMuted     mygostyle.Color

	// 次世代科技强调色
	Accent         mygostyle.Color
	AccentHover    mygostyle.Color
	AccentPressed  mygostyle.Color
	AccentSoft     mygostyle.Color
	AccentBorder   mygostyle.Color
	AccentText     mygostyle.Color
	AccentGradEnd  mygostyle.Color
	AccentActiveFG mygostyle.Color

	// 语义色（金额/健康绿、数量/信息蓝、耗时青、警告琥珀、错误红、思考紫）
	Cyan        mygostyle.Color
	CyanSoft    mygostyle.Color
	Success     mygostyle.Color
	SuccessSoft mygostyle.Color
	Warning     mygostyle.Color
	WarningSoft mygostyle.Color
	Danger      mygostyle.Color
	DangerSoft  mygostyle.Color
	Purple      mygostyle.Color
	PurpleSoft  mygostyle.Color

	// 遮罩与阴影
	ShadowCard   mygostyle.Color
	ShadowHover  mygostyle.Color
	ShadowDrawer mygostyle.Color
	Backdrop     mygostyle.Color
}

// FS 将基准字号按当前用户配置的界面字号比例缩放（默认 14px 时原样返回）
func (p Palette) FS(base float32) float32 {
	scale := p.FontScale
	if scale <= 0 {
		scale = 1
	}
	v := base * scale
	if v < 9 {
		v = 9
	}
	return v
}

// Mono 返回当前生效的等宽字体栈
func (p Palette) Mono() string {
	if strings.TrimSpace(p.MonoFont) != "" {
		return p.MonoFont
	}
	return MonoFontFamily
}

// FW 将语义基准字重（400 正文 / 500 中等 / 600 半粗 / 700 粗体）按当前用户配置的界面字重平滑偏移并夹紧到 [100, 900]
func (p Palette) FW(base int) int {
	if base <= 0 {
		base = appcfg.DefaultFontWeight
	}
	cur := p.FontWeight
	if cur <= 0 {
		cur = appcfg.DefaultFontWeight
	}
	w := base + (cur - appcfg.DefaultFontWeight)
	if w < appcfg.MinFontWeight {
		return appcfg.MinFontWeight
	}
	if w > appcfg.MaxFontWeight {
		return appcfg.MaxFontWeight
	}
	return w
}

// MonoWeight 返回当前生效的代码与等宽文本字重（100..900，默认 400）
func (p Palette) MonoWeight() int {
	if p.MonoFontWeight >= appcfg.MinFontWeight && p.MonoFontWeight <= appcfg.MaxFontWeight {
		return p.MonoFontWeight
	}
	return appcfg.DefaultFontWeight
}

// MonoFW 按等宽字体字重配置偏移语义基准字重并夹紧到有效范围
func (p Palette) MonoFW(base int) int {
	return min(appcfg.MaxFontWeight, max(appcfg.MinFontWeight, base+p.MonoWeight()-appcfg.DefaultFontWeight))
}

// SoftLightPalette 返回柔和冷雾纸白日间色板（禁用大面积刺眼 #FFFFFF）
func SoftLightPalette() Palette {
	return finalizeThemeMorphology(Palette{
		PresetID:  "default",
		Dark:      false,
		Radius:    8,
		FontScale: 1,
		MonoFont:  MonoFontFamily,

		Canvas:       mygostyle.Hex("#EDF0F5"),
		Rail:         mygostyle.Hex("#E6EAF1"),
		TopBar:       mygostyle.Hex("#EDF0F5"),
		Card:         mygostyle.Hex("#F8FAFC"),
		CardHover:    mygostyle.Hex("#FBFDFF"),
		CardSelected: mygostyle.Hex("#EDF3FC"),
		SurfaceSub:   mygostyle.Hex("#E7ECF4"),
		Input:        mygostyle.Hex("#E5E9F1"),
		InputFocus:   mygostyle.Hex("#F8FAFD"),
		Drawer:       mygostyle.Hex("#F4F6FA"),
		StatusBar:    mygostyle.Hex("#E6EAF1"),
		CodeBg:       mygostyle.Hex("#EAEFF6"),

		Border:       mygostyle.RGBA(15, 23, 42, 0.085),
		BorderStrong: mygostyle.RGBA(15, 23, 42, 0.16),
		BorderAccent: mygostyle.RGBA(37, 99, 235, 0.42),
		InnerGlow:    mygostyle.RGBA(255, 255, 255, 0.78),
		Divider:      mygostyle.RGBA(15, 23, 42, 0.055),

		Text:          mygostyle.Hex("#1B2230"),
		TextSecondary: mygostyle.Hex("#4D596E"),
		TextMuted:     mygostyle.Hex("#748096"),

		Accent:        mygostyle.Hex("#2563EB"),
		AccentHover:   mygostyle.Hex("#1D4ED8"),
		AccentPressed: mygostyle.Hex("#1E40AF"),
		AccentSoft:    mygostyle.RGBA(37, 99, 235, 0.10),
		AccentBorder:  mygostyle.RGBA(37, 99, 235, 0.28),
		AccentText:    mygostyle.Hex("#FFFFFF"),
		AccentGradEnd: mygostyle.Hex("#0284C7"),

		Cyan:        mygostyle.Hex("#0369A1"),
		CyanSoft:    mygostyle.RGBA(2, 132, 199, 0.11),
		Success:     mygostyle.Hex("#0E8A5D"),
		SuccessSoft: mygostyle.RGBA(14, 138, 93, 0.12),
		Warning:     mygostyle.Hex("#B45309"),
		WarningSoft: mygostyle.RGBA(217, 119, 6, 0.13),
		Danger:      mygostyle.Hex("#C81E1E"),
		DangerSoft:  mygostyle.RGBA(220, 38, 38, 0.11),
		Purple:      mygostyle.Hex("#6D28D9"),
		PurpleSoft:  mygostyle.RGBA(109, 40, 217, 0.10),

		ShadowCard:   mygostyle.RGBA(15, 23, 42, 0.045),
		ShadowHover:  mygostyle.RGBA(37, 99, 235, 0.10),
		ShadowDrawer: mygostyle.RGBA(15, 23, 42, 0.14),
		Backdrop:     mygostyle.RGBA(15, 23, 42, 0.24),
	}, "default")
}

// ObsidianDarkPalette 返回深邃曜石蓝灰护眼夜间色板（全层级 WCAG AA 高对比可读）
func ObsidianDarkPalette() Palette {
	return finalizeThemeMorphology(Palette{
		PresetID:  "default",
		Dark:      true,
		Radius:    8,
		FontScale: 1,
		MonoFont:  MonoFontFamily,

		Canvas:       mygostyle.Hex("#131823"),
		Rail:         mygostyle.Hex("#10151F"),
		TopBar:       mygostyle.Hex("#131823"),
		Card:         mygostyle.Hex("#1B2232"),
		CardHover:    mygostyle.Hex("#242E43"),
		CardSelected: mygostyle.Hex("#1E314F"),
		SurfaceSub:   mygostyle.Hex("#222B3F"),
		Input:        mygostyle.Hex("#0E131E"),
		InputFocus:   mygostyle.Hex("#172033"),
		Drawer:       mygostyle.Hex("#181F2F"),
		StatusBar:    mygostyle.Hex("#10151F"),
		CodeBg:       mygostyle.Hex("#111723"),

		Border:       mygostyle.RGBA(148, 174, 214, 0.135),
		BorderStrong: mygostyle.RGBA(168, 194, 234, 0.24),
		BorderAccent: mygostyle.RGBA(96, 165, 250, 0.52),
		InnerGlow:    mygostyle.RGBA(255, 255, 255, 0.065),
		Divider:      mygostyle.RGBA(148, 174, 214, 0.085),

		Text:          mygostyle.Hex("#EEF3FA"),
		TextSecondary: mygostyle.Hex("#C2CEE0"),
		TextMuted:     mygostyle.Hex("#96A7C2"),

		Accent:        mygostyle.Hex("#3B82F6"),
		AccentHover:   mygostyle.Hex("#73B3FF"),
		AccentPressed: mygostyle.Hex("#2563EB"),
		AccentSoft:    mygostyle.RGBA(96, 165, 250, 0.18),
		AccentBorder:  mygostyle.RGBA(96, 165, 250, 0.48),
		AccentText:    mygostyle.Hex("#FFFFFF"),
		AccentGradEnd: mygostyle.Hex("#2563EB"),

		Cyan:        mygostyle.Hex("#56CCF2"),
		CyanSoft:    mygostyle.RGBA(86, 204, 242, 0.17),
		Success:     mygostyle.Hex("#4ADE80"),
		SuccessSoft: mygostyle.RGBA(74, 222, 128, 0.17),
		Warning:     mygostyle.Hex("#FCD34D"),
		WarningSoft: mygostyle.RGBA(252, 211, 77, 0.17),
		Danger:      mygostyle.Hex("#FB7185"),
		DangerSoft:  mygostyle.RGBA(251, 113, 133, 0.18),
		Purple:      mygostyle.Hex("#C4B5FD"),
		PurpleSoft:  mygostyle.RGBA(196, 181, 253, 0.17),

		ShadowCard:   mygostyle.RGBA(0, 0, 0, 0.28),
		ShadowHover:  mygostyle.RGBA(96, 165, 250, 0.18),
		ShadowDrawer: mygostyle.RGBA(0, 0, 0, 0.52),
		Backdrop:     mygostyle.RGBA(2, 6, 15, 0.58),
	}, "default")
}

type paletteCacheKey struct {
	id         string
	dark       bool
	brightness int
}

var (
	paletteCacheMu sync.RWMutex
	paletteCache   = map[paletteCacheKey]Palette{}
)

// PaletteFor 按明暗状态返回默认护眼色板（保持向后兼容）
func PaletteFor(dark bool) Palette {
	return PaletteForOptions("default", dark, appcfg.DefaultThemeBrightness)
}

// PaletteForOptions 按主题预设、日夜模式与亮度百分比生成完整原生 GPU 色板与材质令牌（按值键缓存并返回副本）
func PaletteForOptions(preset string, dark bool, brightness int) Palette {
	id := normalizePresetKey(preset)
	brightness = appcfg.ClampThemeBrightness(brightness)
	key := paletteCacheKey{id: id, dark: dark, brightness: brightness}

	paletteCacheMu.RLock()
	if cached, ok := paletteCache[key]; ok {
		paletteCacheMu.RUnlock()
		return cached
	}
	paletteCacheMu.RUnlock()

	var p Palette
	if id == "default" {
		if dark {
			p = ObsidianDarkPalette()
		} else {
			p = SoftLightPalette()
		}
		p = applyBrightness(p, brightness)
	} else if spec, ok := lookupThemeSpec(id, dark); !ok {
		return PaletteForOptions("default", dark, brightness)
	} else {
		p = buildPaletteFromSpec(spec)
		p.PresetID = id
		p = finalizeThemeMorphology(p, id)
		p = applyBrightness(p, brightness)
	}

	paletteCacheMu.Lock()
	paletteCache[key] = p
	paletteCacheMu.Unlock()
	return p
}

type themeColorSpec struct {
	Dark          bool
	Radius        float32
	Canvas        mygostyle.Color
	Rail          mygostyle.Color
	Card          mygostyle.Color
	Border        mygostyle.Color
	Text          mygostyle.Color
	TextSecondary mygostyle.Color
	Accent        mygostyle.Color
	AccentHover   mygostyle.Color
	AccentGradEnd mygostyle.Color
	InnerGlow     mygostyle.Color
	Success       mygostyle.Color
	Warning       mygostyle.Color
	Danger        mygostyle.Color
}

func lookupThemeSpec(id string, dark bool) (themeColorSpec, bool) {
	switch id {
	// 现代质感主题
	case "liquid_glass":
		if !dark {
			canvas := mygostyle.Hex("#ECF1F6")
			card := mygostyle.RGBA(255, 255, 255, 0.78).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        10,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#E3EAF2"),
				Card:          card,
				Border:        mygostyle.RGBA(148, 168, 192, 0.44).Over(card),
				Text:          mygostyle.Hex("#0A1628"),
				TextSecondary: mygostyle.Hex("#3A4A66"),
				Accent:        mygostyle.Hex("#007AFF"),
				AccentHover:   mygostyle.Hex("#0066D6"),
				AccentGradEnd: mygostyle.Hex("#0EA5E9"),
				InnerGlow:     mygostyle.RGBA(255, 255, 255, 0.88),
			}, true
		}
		canvas := mygostyle.Hex("#0C1218")
		card := mygostyle.RGBA(22, 32, 48, 0.84).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        10,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#090E14"),
			Card:          card,
			Border:        mygostyle.RGBA(180, 210, 255, 0.26).Over(card),
			Text:          mygostyle.Hex("#F5F9FF"),
			TextSecondary: mygostyle.Hex("#B8C9E2"),
			Accent:        mygostyle.Hex("#0A84FF"),
			AccentHover:   mygostyle.Hex("#409CFF"),
			AccentGradEnd: mygostyle.Hex("#38BDF8"),
			InnerGlow:     mygostyle.RGBA(200, 230, 255, 0.16),
		}, true

	case "macos":
		if !dark {
			canvas := mygostyle.Hex("#EFEFF2")
			card := mygostyle.Hex("#F9F9FB")
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#E6E6EB"),
				Card:          card,
				Border:        mygostyle.Hex("#D4D4DA"),
				Text:          mygostyle.Hex("#1D1D1F"),
				TextSecondary: mygostyle.Hex("#636369"),
				Accent:        mygostyle.Hex("#007AFF"),
				AccentHover:   mygostyle.Hex("#0066D6"),
				AccentGradEnd: mygostyle.Hex("#3B82F6"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        mygostyle.Hex("#161618"),
			Rail:          mygostyle.Hex("#111113"),
			Card:          mygostyle.Hex("#1E1E21"),
			Border:        mygostyle.Hex("#323237"),
			Text:          mygostyle.Hex("#F5F5F7"),
			TextSecondary: mygostyle.Hex("#98989D"),
			Accent:        mygostyle.Hex("#0A84FF"),
			AccentHover:   mygostyle.Hex("#409CFF"),
			AccentGradEnd: mygostyle.Hex("#60A5FA"),
		}, true

	case "azure":
		if !dark {
			canvas := mygostyle.Hex("#E8F4FE")
			card := mygostyle.RGBA(255, 255, 255, 0.85).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#DCEEFB"),
				Card:          card,
				Border:        mygostyle.RGBA(37, 99, 235, 0.22).Over(card),
				Text:          mygostyle.Hex("#1E3A5F"),
				TextSecondary: mygostyle.Hex("#556E8A"),
				Accent:        mygostyle.Hex("#2563EB"),
				AccentHover:   mygostyle.Hex("#1D4ED8"),
				AccentGradEnd: mygostyle.Hex("#3B82F6"),
			}, true
		}
		canvas := mygostyle.Hex("#141B30")
		card := mygostyle.RGBA(30, 38, 60, 0.82).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#0F1526"),
			Card:          card,
			Border:        mygostyle.Hex("#2B3858"),
			Text:          mygostyle.Hex("#F2F6FC"),
			TextSecondary: mygostyle.Hex("#9FB2CE"),
			Accent:        mygostyle.Hex("#3B82F6"),
			AccentHover:   mygostyle.Hex("#60A5FA"),
			AccentGradEnd: mygostyle.Hex("#2563EB"),
		}, true

	case "smartisan":
		if !dark {
			canvas := mygostyle.Hex("#E8E0D8")
			card := mygostyle.RGBA(245, 240, 235, 0.90).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        5,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#DDD3C8"),
				Card:          card,
				Border:        mygostyle.Hex("#C4B9AE"),
				Text:          mygostyle.Hex("#2C2016"),
				TextSecondary: mygostyle.Hex("#6B5B4F"),
				Accent:        mygostyle.Hex("#C0392B"),
				AccentHover:   mygostyle.Hex("#A93226"),
				AccentGradEnd: mygostyle.Hex("#E74C3C"),
				Success:       mygostyle.Hex("#22884D"),
				Warning:       mygostyle.Hex("#B8740A"),
				Danger:        mygostyle.Hex("#C0392B"),
			}, true
		}
		canvas := mygostyle.Hex("#18120E")
		card := mygostyle.RGBA(44, 32, 22, 0.86).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        5,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#110C08"),
			Card:          card,
			Border:        mygostyle.Hex("#443828"),
			Text:          mygostyle.Hex("#DDD3C8"),
			TextSecondary: mygostyle.Hex("#A5968A"),
			Accent:        mygostyle.Hex("#E74C3C"),
			AccentHover:   mygostyle.Hex("#F06A5E"),
			AccentGradEnd: mygostyle.Hex("#FF6B6B"),
			Success:       mygostyle.Hex("#2ECC71"),
			Warning:       mygostyle.Hex("#F1C40F"),
			Danger:        mygostyle.Hex("#F06A5E"),
		}, true

	case "neon_hk":
		if !dark {
			canvas := mygostyle.Hex("#FCECEF")
			card := mygostyle.RGBA(255, 255, 255, 0.88).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#F8DFE5"),
				Card:          card,
				Border:        mygostyle.RGBA(200, 56, 90, 0.24).Over(card),
				Text:          mygostyle.Hex("#3A0D1A"),
				TextSecondary: mygostyle.Hex("#8B5060"),
				Accent:        mygostyle.Hex("#C8385A"),
				AccentHover:   mygostyle.Hex("#A62343"),
				AccentGradEnd: mygostyle.Hex("#E8637A"),
			}, true
		}
		canvas := mygostyle.Hex("#0B0814")
		card := mygostyle.RGBA(22, 14, 38, 0.88).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#08060F"),
			Card:          card,
			Border:        mygostyle.RGBA(230, 57, 80, 0.30).Over(card),
			Text:          mygostyle.Hex("#FFF0F4"),
			TextSecondary: mygostyle.Hex("#D49AA8"),
			Accent:        mygostyle.Hex("#E63950"),
			AccentHover:   mygostyle.Hex("#FF6B81"),
			AccentGradEnd: mygostyle.Hex("#FF6B81"),
		}, true

	// 国风雅韵主题
	case "celadon":
		if !dark {
			canvas := mygostyle.Hex("#E2F0F1")
			card := mygostyle.RGBA(255, 255, 255, 0.85).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        10,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#D5E9EB"),
				Card:          card,
				Border:        mygostyle.RGBA(127, 170, 175, 0.34).Over(card),
				Text:          mygostyle.Hex("#1A3A3C"),
				TextSecondary: mygostyle.Hex("#4B787D"),
				Accent:        mygostyle.Hex("#52858A"),
				AccentHover:   mygostyle.Hex("#416E73"),
				AccentGradEnd: mygostyle.Hex("#7FAAAF"),
			}, true
		}
		canvas := mygostyle.Hex("#0E1E20")
		card := mygostyle.RGBA(20, 50, 55, 0.80).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        10,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#0A1618"),
			Card:          card,
			Border:        mygostyle.RGBA(159, 202, 205, 0.25).Over(card),
			Text:          mygostyle.Hex("#DCF5F8"),
			TextSecondary: mygostyle.Hex("#9CC8CD"),
			Accent:        mygostyle.Hex("#9FCACD"),
			AccentHover:   mygostyle.Hex("#B8E0E3"),
			AccentGradEnd: mygostyle.Hex("#7DAAAE"),
		}, true

	case "cinnabar":
		if !dark {
			canvas := mygostyle.Hex("#EFE4DF")
			card := mygostyle.RGBA(248, 240, 235, 0.92).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#E6D7D0"),
				Card:          card,
				Border:        mygostyle.RGBA(120, 40, 40, 0.28).Over(card),
				Text:          mygostyle.Hex("#3A1515"),
				TextSecondary: mygostyle.Hex("#825042"),
				Accent:        mygostyle.Hex("#B84A4A"),
				AccentHover:   mygostyle.Hex("#963737"),
				AccentGradEnd: mygostyle.Hex("#D97878"),
			}, true
		}
		canvas := mygostyle.Hex("#180907")
		card := mygostyle.RGBA(45, 20, 18, 0.88).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#100505"),
			Card:          card,
			Border:        mygostyle.RGBA(180, 80, 60, 0.36).Over(card),
			Text:          mygostyle.Hex("#F0DCD2"),
			TextSecondary: mygostyle.Hex("#C29A87"),
			Accent:        mygostyle.Hex("#E47A7A"),
			AccentHover:   mygostyle.Hex("#F09898"),
			AccentGradEnd: mygostyle.Hex("#AB5A5A"),
		}, true

	case "jade":
		if !dark {
			canvas := mygostyle.Hex("#234C32")
			card := mygostyle.RGBA(240, 255, 245, 0.14).Over(canvas)
			return themeColorSpec{
				Dark:          true,
				Radius:        8,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#1B3F28"),
				Card:          card,
				Border:        mygostyle.RGBA(185, 235, 200, 0.22).Over(card),
				Text:          mygostyle.Hex("#F4FFF8"),
				TextSecondary: mygostyle.Hex("#BFE5CD"),
				Accent:        mygostyle.Hex("#6FB082"),
				AccentHover:   mygostyle.Hex("#88C79A"),
				AccentGradEnd: mygostyle.Hex("#4A7C59"),
			}, true
		}
		canvas := mygostyle.Hex("#0A1A0E")
		card := mygostyle.RGBA(18, 46, 28, 0.82).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        8,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#071208"),
			Card:          card,
			Border:        mygostyle.RGBA(106, 156, 121, 0.28).Over(card),
			Text:          mygostyle.Hex("#EEFFF4"),
			TextSecondary: mygostyle.Hex("#9CC8AC"),
			Accent:        mygostyle.Hex("#6A9C79"),
			AccentHover:   mygostyle.Hex("#86B995"),
			AccentGradEnd: mygostyle.Hex("#9ED0AC"),
		}, true

	case "indigo":
		if !dark {
			canvas := mygostyle.Hex("#F4F0E9")
			card := mygostyle.RGBA(255, 253, 248, 0.90).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#ECE6DC"),
				Card:          card,
				Border:        mygostyle.RGBA(60, 90, 140, 0.24).Over(card),
				Text:          mygostyle.Hex("#1A2A44"),
				TextSecondary: mygostyle.Hex("#526384"),
				Accent:        mygostyle.Hex("#3A5A8C"),
				AccentHover:   mygostyle.Hex("#2A4066"),
				AccentGradEnd: mygostyle.Hex("#6A8AB8"),
			}, true
		}
		canvas := mygostyle.Hex("#0A0A1A")
		card := mygostyle.RGBA(22, 24, 52, 0.86).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#070714"),
			Card:          card,
			Border:        mygostyle.RGBA(90, 122, 172, 0.30).Over(card),
			Text:          mygostyle.Hex("#EDF2FF"),
			TextSecondary: mygostyle.Hex("#A2B6DC"),
			Accent:        mygostyle.Hex("#6A8EC4"),
			AccentHover:   mygostyle.Hex("#89A9D8"),
			AccentGradEnd: mygostyle.Hex("#4A6086"),
		}, true

	case "amber":
		if !dark {
			canvas := mygostyle.Hex("#F4EBD7")
			card := mygostyle.RGBA(255, 250, 235, 0.88).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#ECE0C7"),
				Card:          card,
				Border:        mygostyle.RGBA(180, 140, 40, 0.30).Over(card),
				Text:          mygostyle.Hex("#3A2A08"),
				TextSecondary: mygostyle.Hex("#7B6124"),
				Accent:        mygostyle.Hex("#B38620"),
				AccentHover:   mygostyle.Hex("#8B6914"),
				AccentGradEnd: mygostyle.Hex("#D9AE4E"),
			}, true
		}
		canvas := mygostyle.Hex("#171307")
		card := mygostyle.RGBA(42, 36, 16, 0.86).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#100D04"),
			Card:          card,
			Border:        mygostyle.RGBA(200, 160, 50, 0.30).Over(card),
			Text:          mygostyle.Hex("#FFF5D4"),
			TextSecondary: mygostyle.Hex("#CEB172"),
			Accent:        mygostyle.Hex("#E4BA5A"),
			AccentHover:   mygostyle.Hex("#F2CF78"),
			AccentGradEnd: mygostyle.Hex("#AB8934"),
		}, true

	case "rouge":
		if !dark {
			canvas := mygostyle.Hex("#FCEBF0")
			card := mygostyle.RGBA(255, 252, 254, 0.82).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        10,
				Canvas:        canvas,
				Rail:          mygostyle.Hex("#F7DFE6"),
				Card:          card,
				Border:        mygostyle.RGBA(200, 145, 162, 0.35).Over(card),
				Text:          mygostyle.Hex("#4A2030"),
				TextSecondary: mygostyle.Hex("#8B5B6B"),
				Accent:        mygostyle.Hex("#B85A6A"),
				AccentHover:   mygostyle.Hex("#943E4E"),
				AccentGradEnd: mygostyle.Hex("#D88292"),
			}, true
		}
		canvas := mygostyle.Hex("#190D13")
		card := mygostyle.RGBA(40, 21, 30, 0.84).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        10,
			Canvas:        canvas,
			Rail:          mygostyle.Hex("#12080E"),
			Card:          card,
			Border:        mygostyle.RGBA(200, 140, 160, 0.26).Over(card),
			Text:          mygostyle.Hex("#FFF0F5"),
			TextSecondary: mygostyle.Hex("#CCA0B2"),
			Accent:        mygostyle.Hex("#D87A8A"),
			AccentHover:   mygostyle.Hex("#E896A4"),
			AccentGradEnd: mygostyle.Hex("#AA5A6A"),
		}, true

	// 管理端经典主题
	case "slate":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        mygostyle.Hex("#E7ECF2"),
				Rail:          mygostyle.Hex("#DCE3EC"),
				Card:          mygostyle.Hex("#F6F7F9"),
				Border:        mygostyle.Hex("#D1DAE5"),
				Text:          mygostyle.Hex("#1A2230"),
				TextSecondary: mygostyle.Hex("#465366"),
				Accent:        mygostyle.Hex("#585CE5"),
				AccentHover:   mygostyle.Hex("#484BD1"),
				AccentGradEnd: mygostyle.Hex("#7679EE"),
				Success:       mygostyle.Hex("#1B8A4B"),
				Warning:       mygostyle.Hex("#B36B09"),
				Danger:        mygostyle.Hex("#CF3D3D"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        mygostyle.Hex("#0F172A"),
			Rail:          mygostyle.Hex("#0B1120"),
			Card:          mygostyle.Hex("#1E293B"),
			Border:        mygostyle.Hex("#334155"),
			Text:          mygostyle.Hex("#E2E8F0"),
			TextSecondary: mygostyle.Hex("#94A3B8"),
			Accent:        mygostyle.Hex("#818CF8"),
			AccentHover:   mygostyle.Hex("#A5B4FC"),
			AccentGradEnd: mygostyle.Hex("#6366F1"),
			Success:       mygostyle.Hex("#4ADE80"),
			Warning:       mygostyle.Hex("#FBBF24"),
			Danger:        mygostyle.Hex("#F87171"),
		}, true

	case "zinc":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        mygostyle.Hex("#E2E3E7"),
				Rail:          mygostyle.Hex("#D9DBE0"),
				Card:          mygostyle.Hex("#F2F2F4"),
				Border:        mygostyle.Hex("#C9CBD3"),
				Text:          mygostyle.Hex("#1C1D22"),
				TextSecondary: mygostyle.Hex("#464852"),
				Accent:        mygostyle.Hex("#32353E"),
				AccentHover:   mygostyle.Hex("#454956"),
				AccentGradEnd: mygostyle.Hex("#525665"),
				Success:       mygostyle.Hex("#1A7F46"),
				Warning:       mygostyle.Hex("#A4650C"),
				Danger:        mygostyle.Hex("#C53636"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        mygostyle.Hex("#14151A"),
			Rail:          mygostyle.Hex("#101116"),
			Card:          mygostyle.Hex("#1E2026"),
			Border:        mygostyle.Hex("#3C404D"),
			Text:          mygostyle.Hex("#E3E4E8"),
			TextSecondary: mygostyle.Hex("#A9ACB8"),
			Accent:        mygostyle.Hex("#828CA0"),
			AccentHover:   mygostyle.Hex("#9AA4B8"),
			AccentGradEnd: mygostyle.Hex("#6A7387"),
			Success:       mygostyle.Hex("#2CA868"),
			Warning:       mygostyle.Hex("#C98E20"),
			Danger:        mygostyle.Hex("#E05E5E"),
		}, true

	case "emerald":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        mygostyle.Hex("#DDE7E1"),
				Rail:          mygostyle.Hex("#D1DFD7"),
				Card:          mygostyle.Hex("#EEF4F0"),
				Border:        mygostyle.Hex("#BFD1C6"),
				Text:          mygostyle.Hex("#182820"),
				TextSecondary: mygostyle.Hex("#40564B"),
				Accent:        mygostyle.Hex("#167554"),
				AccentHover:   mygostyle.Hex("#115D42"),
				AccentGradEnd: mygostyle.Hex("#249C71"),
				Success:       mygostyle.Hex("#1A7F4B"),
				Warning:       mygostyle.Hex("#A5650C"),
				Danger:        mygostyle.Hex("#C53A3A"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        mygostyle.Hex("#0F1714"),
			Rail:          mygostyle.Hex("#0B110F"),
			Card:          mygostyle.Hex("#17231E"),
			Border:        mygostyle.Hex("#2F453B"),
			Text:          mygostyle.Hex("#DCE8E1"),
			TextSecondary: mygostyle.Hex("#A2B9AD"),
			Accent:        mygostyle.Hex("#249C71"),
			AccentHover:   mygostyle.Hex("#35B486"),
			AccentGradEnd: mygostyle.Hex("#34D399"),
			Success:       mygostyle.Hex("#2CA868"),
			Warning:       mygostyle.Hex("#C98C20"),
			Danger:        mygostyle.Hex("#DF5C5C"),
		}, true

	case "classic":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        5,
				Canvas:        mygostyle.Hex("#E1E5EC"),
				Rail:          mygostyle.Hex("#D5DCE6"),
				Card:          mygostyle.Hex("#F2F4F7"),
				Border:        mygostyle.Hex("#C7CFD9"),
				Text:          mygostyle.Hex("#202630"),
				TextSecondary: mygostyle.Hex("#4B5563"),
				Accent:        mygostyle.Hex("#1F64BA"),
				AccentHover:   mygostyle.Hex("#195299"),
				AccentGradEnd: mygostyle.Hex("#3B82D6"),
				Success:       mygostyle.Hex("#227C40"),
				Warning:       mygostyle.Hex("#A5630B"),
				Danger:        mygostyle.Hex("#C73A3A"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        5,
			Canvas:        mygostyle.Hex("#14171D"),
			Rail:          mygostyle.Hex("#101318"),
			Card:          mygostyle.Hex("#1D222B"),
			Border:        mygostyle.Hex("#374050"),
			Text:          mygostyle.Hex("#E0E6EF"),
			TextSecondary: mygostyle.Hex("#A4AEBD"),
			Accent:        mygostyle.Hex("#4B90EF"),
			AccentHover:   mygostyle.Hex("#68A4F5"),
			AccentGradEnd: mygostyle.Hex("#2F78DB"),
			Success:       mygostyle.Hex("#30A65A"),
			Warning:       mygostyle.Hex("#C98A1E"),
			Danger:        mygostyle.Hex("#E05D5D"),
		}, true

	case "muted":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        5,
				Canvas:        mygostyle.Hex("#E5E1DB"),
				Rail:          mygostyle.Hex("#DAD4CC"),
				Card:          mygostyle.Hex("#F3F0EA"),
				Border:        mygostyle.Hex("#CAC4BB"),
				Text:          mygostyle.Hex("#292522"),
				TextSecondary: mygostyle.Hex("#544E49"),
				Accent:        mygostyle.Hex("#675E56"),
				AccentHover:   mygostyle.Hex("#514A43"),
				AccentGradEnd: mygostyle.Hex("#857A70"),
				Success:       mygostyle.Hex("#307650"),
				Warning:       mygostyle.Hex("#9E6514"),
				Danger:        mygostyle.Hex("#B4423D"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        5,
			Canvas:        mygostyle.Hex("#171514"),
			Rail:          mygostyle.Hex("#12100F"),
			Card:          mygostyle.Hex("#221F1D"),
			Border:        mygostyle.Hex("#433E39"),
			Text:          mygostyle.Hex("#E0DCD6"),
			TextSecondary: mygostyle.Hex("#AEA79F"),
			Accent:        mygostyle.Hex("#978C80"),
			AccentHover:   mygostyle.Hex("#ADA296"),
			AccentGradEnd: mygostyle.Hex("#7C7268"),
			Success:       mygostyle.Hex("#3CA16B"),
			Warning:       mygostyle.Hex("#C48D2B"),
			Danger:        mygostyle.Hex("#D86661"),
		}, true
	}

	return themeColorSpec{}, false
}

func buildPaletteFromSpec(s themeColorSpec) Palette {
	base := SoftLightPalette()
	if s.Dark {
		base = ObsidianDarkPalette()
	}

	rad := s.Radius
	if rad <= 0 {
		rad = 8
	}

	white := mygostyle.RGB(255, 255, 255)
	black := mygostyle.RGB(0, 0, 0)

	var (
		cardHover    mygostyle.Color
		cardSelected mygostyle.Color
		surfaceSub   mygostyle.Color
		inputBg      mygostyle.Color
		inputFocus   mygostyle.Color
		drawerBg     mygostyle.Color
		codeBg       mygostyle.Color
		borderStrong mygostyle.Color
		divider      mygostyle.Color
		textMuted    mygostyle.Color
		accentHover  mygostyle.Color
		accentPress  mygostyle.Color
		accentSoft   mygostyle.Color
		accentBorder mygostyle.Color
		borderAccent mygostyle.Color
		innerGlow    mygostyle.Color
		shadowCard   mygostyle.Color
		shadowHover  mygostyle.Color
		shadowDrawer mygostyle.Color
		backdrop     mygostyle.Color
	)

	if !s.Dark {
		cardHover = s.Card.Mix(white, 0.45)
		cardSelected = s.Card.Mix(s.Accent, 0.085)
		surfaceSub = s.Canvas.Mix(s.Border, 0.30)
		inputBg = s.Canvas.Mix(s.Border, 0.24)
		inputFocus = s.Card.Mix(white, 0.55)
		drawerBg = s.Card.Mix(s.Canvas, 0.24)
		codeBg = s.Canvas.Mix(s.Card, 0.30)
		borderStrong = s.Border.Mix(s.Text, 0.16)
		divider = s.Border.Mix(s.Canvas, 0.35).Alpha(0.55)
		textMuted = s.TextSecondary.Mix(s.Canvas, 0.24)
		accentHover = s.AccentHover
		if accentHover.A == 0 {
			accentHover = s.Accent.Mix(black, 0.14)
		}
		accentPress = s.Accent.Mix(black, 0.26)
		accentSoft = s.Accent.Alpha(0.11)
		accentBorder = s.Accent.Alpha(0.28)
		borderAccent = s.Accent.Alpha(0.46)
		innerGlow = s.InnerGlow
		if innerGlow.A == 0 {
			innerGlow = mygostyle.RGBA(255, 255, 255, 0.72)
		}
		shadowCard = s.Text.Alpha(0.05)
		shadowHover = s.Accent.Alpha(0.11)
		shadowDrawer = s.Text.Alpha(0.15)
		backdrop = s.Text.Alpha(0.24)
	} else {
		cardHover = s.Card.Mix(white, 0.06)
		cardSelected = s.Card.Mix(s.Accent, 0.14)
		surfaceSub = s.Card.Mix(white, 0.065)
		inputBg = s.Canvas.Mix(s.Card, 0.48)
		inputFocus = s.Card.Mix(s.Accent, 0.08)
		drawerBg = s.Card.Mix(s.Canvas, 0.28)
		codeBg = s.Canvas.Mix(s.Card, 0.38)
		borderStrong = s.Border.Mix(s.Text, 0.22)
		divider = s.Border.Mix(s.Canvas, 0.30).Alpha(0.52)
		textMuted = s.TextSecondary.Mix(s.Canvas, 0.16)
		accentHover = s.AccentHover
		if accentHover.A == 0 {
			accentHover = s.Accent.Mix(white, 0.15)
		}
		accentPress = s.Accent.Mix(black, 0.16)
		accentSoft = s.Accent.Alpha(0.15)
		accentBorder = s.Accent.Alpha(0.34)
		borderAccent = s.Accent.Alpha(0.48)
		innerGlow = s.InnerGlow
		if innerGlow.A == 0 {
			innerGlow = mygostyle.RGBA(255, 255, 255, 0.07)
		}
		shadowCard = mygostyle.RGBA(0, 0, 0, 0.26)
		shadowHover = s.Accent.Alpha(0.16)
		shadowDrawer = mygostyle.RGBA(0, 0, 0, 0.50)
		backdrop = mygostyle.RGBA(2, 6, 15, 0.56)
	}

	accentGradEnd := s.AccentGradEnd
	if accentGradEnd.A == 0 {
		accentGradEnd = accentHover
	}

	success := base.Success
	if s.Success.A != 0 {
		success = s.Success
	}
	warning := base.Warning
	if s.Warning.A != 0 {
		warning = s.Warning
	}
	danger := base.Danger
	if s.Danger.A != 0 {
		danger = s.Danger
	}

	softAlpha := float32(0.12)
	if s.Dark {
		softAlpha = 0.14
	}

	return Palette{
		Dark:      s.Dark,
		Radius:    rad,
		FontScale: 1,
		MonoFont:  MonoFontFamily,

		Canvas:       s.Canvas,
		Rail:         s.Rail,
		TopBar:       s.Canvas,
		Card:         s.Card,
		CardHover:    cardHover,
		CardSelected: cardSelected,
		SurfaceSub:   surfaceSub,
		Input:        inputBg,
		InputFocus:   inputFocus,
		Drawer:       drawerBg,
		StatusBar:    s.Rail,
		CodeBg:       codeBg,

		Border:       s.Border,
		BorderStrong: borderStrong,
		BorderAccent: borderAccent,
		InnerGlow:    innerGlow,
		Divider:      divider,

		Text:          s.Text,
		TextSecondary: s.TextSecondary,
		TextMuted:     textMuted,

		Accent:        s.Accent,
		AccentHover:   accentHover,
		AccentPressed: accentPress,
		AccentSoft:    accentSoft,
		AccentBorder:  accentBorder,
		AccentText:    contrastTextFor(s.Accent),
		AccentGradEnd: accentGradEnd,

		Cyan:        base.Cyan,
		CyanSoft:    base.CyanSoft,
		Success:     success,
		SuccessSoft: success.Alpha(softAlpha),
		Warning:     warning,
		WarningSoft: warning.Alpha(softAlpha),
		Danger:      danger,
		DangerSoft:  danger.Alpha(softAlpha),
		Purple:      base.Purple,
		PurpleSoft:  base.PurpleSoft,

		ShadowCard:   shadowCard,
		ShadowHover:  shadowHover,
		ShadowDrawer: shadowDrawer,
		Backdrop:     backdrop,
	}
}

// applyBrightness 按亮度百分比（70..130，100 为原样）平滑调节界面明暗层次，并保持文字高对比可读
func applyBrightness(p Palette, brightness int) Palette {
	brightness = appcfg.ClampThemeBrightness(brightness)
	if brightness == appcfg.DefaultThemeBrightness {
		return p
	}

	delta := float32(brightness-100) / 100.0
	white := mygostyle.RGB(255, 255, 255)
	deepBlack := mygostyle.RGB(3, 4, 7)

	shift := func(c, target mygostyle.Color, t float32) mygostyle.Color {
		if c.A == 0 || t <= 0 {
			return c
		}
		if t > 0.92 {
			t = 0.92
		}
		a := c.A
		out := c.Mix(target, t)
		out.A = a
		return out
	}

	contrastingNav := !p.Dark && p.NavDark

	if !p.Dark {
		if delta < 0 {
			mag := -delta
			dimTarget := mygostyle.RGB(22, 26, 36).Mix(p.Text, 0.22)
			surfT := mag * 0.85
			borderT := mag * 0.96

			p.Canvas = shift(p.Canvas, dimTarget, surfT)
			p.CanvasGradFrom = shift(p.CanvasGradFrom, dimTarget, surfT)
			p.CanvasGradTo = shift(p.CanvasGradTo, dimTarget, surfT)
			p.Rail = shift(p.Rail, dimTarget, surfT)
			p.TopBar = shift(p.TopBar, dimTarget, surfT)
			p.Card = shift(p.Card, dimTarget, surfT*0.92)
			p.CardGradTop = shift(p.CardGradTop, dimTarget, surfT*0.90)
			p.CardGradBottom = shift(p.CardGradBottom, dimTarget, surfT*0.94)
			p.CardHover = shift(p.CardHover, dimTarget, surfT*0.88)
			p.CardSelected = shift(p.CardSelected, dimTarget, surfT*0.88)
			p.SurfaceSub = shift(p.SurfaceSub, dimTarget, surfT*0.95)
			p.Input = shift(p.Input, dimTarget, surfT*0.95)
			p.InputFocus = shift(p.InputFocus, dimTarget, surfT*0.88)
			p.Drawer = shift(p.Drawer, dimTarget, surfT*0.92)
			p.StatusBar = shift(p.StatusBar, dimTarget, surfT)
			p.CodeBg = shift(p.CodeBg, dimTarget, surfT*0.95)

			p.Border = shift(p.Border, dimTarget, borderT)
			p.BorderStrong = shift(p.BorderStrong, dimTarget, borderT)
			p.Divider = shift(p.Divider, dimTarget, borderT)

			p.TextSecondary = shift(p.TextSecondary, p.Text, mag*0.35)
			p.TextMuted = shift(p.TextMuted, p.Text, mag*0.52)

			if contrastingNav {
				p.NavBg = shift(p.NavBg, deepBlack, mag*0.95)
				p.NavGradFrom = shift(p.NavGradFrom, deepBlack, mag*0.95)
				p.NavGradTo = shift(p.NavGradTo, deepBlack, mag*0.95)
			} else {
				p.NavBg = p.Rail
				p.NavGradFrom = shift(p.NavGradFrom, dimTarget, surfT)
				p.NavGradTo = shift(p.NavGradTo, dimTarget, surfT)
				p.NavText = p.Text
				p.NavTextSecondary = p.TextSecondary
				p.NavTextMuted = p.TextMuted
				p.NavActiveBg = p.Card
				if p.NavActiveBorder.A > 0 {
					p.NavActiveBorder = p.Border
				}
				p.NavActiveText = p.Text
				p.NavHoverBg = p.SurfaceSub
				p.NavDivider = p.Divider
				p.NavBadgeBg = p.SurfaceSub
				p.NavBadgeFg = p.TextMuted
			}
		} else {
			mag := delta
			surfT := mag * 1.95
			borderT := mag * 0.45

			p.Canvas = shift(p.Canvas, white, surfT)
			p.CanvasGradFrom = shift(p.CanvasGradFrom, white, surfT)
			p.CanvasGradTo = shift(p.CanvasGradTo, white, surfT)
			p.Rail = shift(p.Rail, white, surfT*0.92)
			p.TopBar = shift(p.TopBar, white, surfT)
			p.Card = shift(p.Card, white, surfT*1.10)
			p.CardGradTop = shift(p.CardGradTop, white, surfT*1.12)
			p.CardGradBottom = shift(p.CardGradBottom, white, surfT*1.05)
			p.CardHover = shift(p.CardHover, white, surfT*1.15)
			p.CardSelected = shift(p.CardSelected, white, surfT*0.85)
			p.SurfaceSub = shift(p.SurfaceSub, white, surfT*0.88)
			p.Input = shift(p.Input, white, surfT*0.85)
			p.InputFocus = shift(p.InputFocus, white, surfT*1.05)
			p.Drawer = shift(p.Drawer, white, surfT*0.96)
			p.StatusBar = shift(p.StatusBar, white, surfT*0.92)
			p.CodeBg = shift(p.CodeBg, white, surfT*0.85)

			p.Border = shift(p.Border, white, borderT)
			p.BorderStrong = shift(p.BorderStrong, white, borderT*0.85)
			p.Divider = shift(p.Divider, white, borderT)

			if contrastingNav {
				liftNav := mygostyle.RGB(185, 195, 210)
				p.NavBg = shift(p.NavBg, liftNav, mag*0.28)
				p.NavGradFrom = shift(p.NavGradFrom, liftNav, mag*0.28)
				p.NavGradTo = shift(p.NavGradTo, liftNav, mag*0.28)
			} else {
				p.NavBg = p.Rail
				p.NavGradFrom = shift(p.NavGradFrom, white, surfT*0.92)
				p.NavGradTo = shift(p.NavGradTo, white, surfT*0.92)
				p.NavActiveBg = p.Card
				if p.NavActiveBorder.A > 0 {
					p.NavActiveBorder = p.Border
				}
				p.NavHoverBg = p.SurfaceSub
				p.NavDivider = p.Divider
				p.NavBadgeBg = p.SurfaceSub
			}
		}
		p.AccentActiveFG = computeActiveAccentFG(p)
		return p
	}

	if delta < 0 {
		mag := -delta
		surfT := mag * 1.65
		borderT := mag * 0.85

		p.Canvas = shift(p.Canvas, deepBlack, surfT)
		p.CanvasGradFrom = shift(p.CanvasGradFrom, deepBlack, surfT)
		p.CanvasGradTo = shift(p.CanvasGradTo, deepBlack, surfT)
		p.Rail = shift(p.Rail, deepBlack, surfT*1.05)
		p.NavBg = shift(p.NavBg, deepBlack, surfT*1.05)
		p.NavGradFrom = shift(p.NavGradFrom, deepBlack, surfT*1.05)
		p.NavGradTo = shift(p.NavGradTo, deepBlack, surfT*1.05)
		p.TopBar = shift(p.TopBar, deepBlack, surfT)
		p.Card = shift(p.Card, deepBlack, surfT*0.95)
		p.CardGradTop = shift(p.CardGradTop, deepBlack, surfT*0.92)
		p.CardGradBottom = shift(p.CardGradBottom, deepBlack, surfT*0.98)
		p.CardHover = shift(p.CardHover, deepBlack, surfT*0.90)
		p.CardSelected = shift(p.CardSelected, deepBlack, surfT*0.88)
		p.SurfaceSub = shift(p.SurfaceSub, deepBlack, surfT*0.92)
		p.Input = shift(p.Input, deepBlack, surfT*0.98)
		p.InputFocus = shift(p.InputFocus, deepBlack, surfT*0.90)
		p.Drawer = shift(p.Drawer, deepBlack, surfT*0.95)
		p.StatusBar = shift(p.StatusBar, deepBlack, surfT*1.05)
		p.CodeBg = shift(p.CodeBg, deepBlack, surfT*0.98)

		p.Border = shift(p.Border, deepBlack, borderT)
		p.BorderStrong = shift(p.BorderStrong, deepBlack, borderT*0.90)
		p.Divider = shift(p.Divider, deepBlack, borderT)
		p.NavDivider = shift(p.NavDivider, deepBlack, borderT)

		p.Text = shift(p.Text, p.TextSecondary, mag*0.30)
		p.NavText = shift(p.NavText, p.NavTextSecondary, mag*0.25)
	} else {
		mag := delta
		liftTarget := mygostyle.RGB(190, 200, 215).Mix(p.Text, 0.32)
		surfT := mag * 0.50
		borderT := mag * 0.62

		p.Canvas = shift(p.Canvas, liftTarget, surfT)
		p.CanvasGradFrom = shift(p.CanvasGradFrom, liftTarget, surfT)
		p.CanvasGradTo = shift(p.CanvasGradTo, liftTarget, surfT)
		p.Rail = shift(p.Rail, liftTarget, surfT*0.92)
		p.NavBg = shift(p.NavBg, liftTarget, surfT*0.92)
		p.NavGradFrom = shift(p.NavGradFrom, liftTarget, surfT*0.92)
		p.NavGradTo = shift(p.NavGradTo, liftTarget, surfT*0.92)
		p.TopBar = shift(p.TopBar, liftTarget, surfT)
		p.Card = shift(p.Card, liftTarget, surfT*1.08)
		p.CardGradTop = shift(p.CardGradTop, liftTarget, surfT*1.10)
		p.CardGradBottom = shift(p.CardGradBottom, liftTarget, surfT*1.04)
		p.CardHover = shift(p.CardHover, liftTarget, surfT*1.12)
		p.CardSelected = shift(p.CardSelected, liftTarget, surfT*0.95)
		p.SurfaceSub = shift(p.SurfaceSub, liftTarget, surfT*1.05)
		p.Input = shift(p.Input, liftTarget, surfT*0.96)
		p.InputFocus = shift(p.InputFocus, liftTarget, surfT*1.04)
		p.Drawer = shift(p.Drawer, liftTarget, surfT*1.04)
		p.StatusBar = shift(p.StatusBar, liftTarget, surfT*0.92)
		p.CodeBg = shift(p.CodeBg, liftTarget, surfT*0.96)

		p.Border = shift(p.Border, liftTarget, borderT)
		p.BorderStrong = shift(p.BorderStrong, liftTarget, borderT)
		p.Divider = shift(p.Divider, liftTarget, borderT*0.90)
		p.NavDivider = shift(p.NavDivider, liftTarget, borderT*0.90)

		p.Text = shift(p.Text, white, mag*0.35)
		p.TextSecondary = shift(p.TextSecondary, white, mag*0.42)
		p.TextMuted = shift(p.TextMuted, white, mag*0.50)
		p.NavText = shift(p.NavText, white, mag*0.28)
	}
	p.AccentActiveFG = computeActiveAccentFG(p)
	return p
}

func computeActiveAccentFG(p Palette) mygostyle.Color {
	if p.Dark && p.AccentHover.A > 0 && ContrastRatio(p.Card, p.AccentHover) > ContrastRatio(p.Card, p.Accent) {
		return p.AccentHover
	}
	return p.Accent
}

// RelativeLuminance 计算 sRGB 相对亮度 [0, 1]（WCAG 2.1 标准）
func RelativeLuminance(c mygostyle.Color) float64 {
	lin := func(u uint8) float64 {
		v := float64(u) / 255.0
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// ContrastRatio 计算两个颜色之间的 WCAG 对比度（1.0 ~ 21.0）
func ContrastRatio(a, b mygostyle.Color) float64 {
	la := RelativeLuminance(a)
	lb := RelativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// contrastTextFor 为强调色实心底（如主操作按钮「启动」、高亮胶囊）选择前景文字色：
// 当纯白（#FFFFFF）对比度满足 WCAG 大号/UI 组件 >= 3.0 时优先使用纯白（对齐 macOS / iOS / Fluent 主按钮视觉规范），
// 仅在浅粉/高明度强调色（如暗色青瓷、暗色琥珀）下切换深炭色保障可读性。
func contrastTextFor(bg mygostyle.Color) mygostyle.Color {
	whiteText := mygostyle.Hex("#FFFFFF")
	darkText := mygostyle.Hex("#141922")
	whiteCR := ContrastRatio(bg, whiteText)
	if whiteCR >= 3.0 {
		return whiteText
	}
	if ContrastRatio(bg, darkText) > whiteCR {
		return darkText
	}
	return whiteText
}

// BuildUITheme 将色板与圆润字体映射到 MyGo ui.Theme，统一全工作台原生控件与右键菜单字号
func BuildUITheme(p Palette, fontStyle appcfg.FontStyle) *ui.Theme {
	return BuildUIThemeWithOptions(p, FontFamilyFor(fontStyle), p.FS(12))
}

// BuildUIThemeWithOptions 按自定义显示字体栈与基准字号构建 MyGo 原生 ui.Theme
func BuildUIThemeWithOptions(p Palette, fontFamily string, fontSize float32) *ui.Theme {
	scrollThumb := mygostyle.RGBA(15, 23, 42, 0.22)
	scrollHover := mygostyle.RGBA(15, 23, 42, 0.36)
	inverseBg := mygostyle.Hex("#1E2534")
	inverseText := mygostyle.Hex("#F1F5F9")
	if p.Dark {
		scrollThumb = mygostyle.RGBA(226, 232, 242, 0.34)
		scrollHover = mygostyle.RGBA(226, 232, 242, 0.52)
		inverseBg = p.CardHover
		inverseText = p.Text
	}
	rad := p.Radius
	if rad <= 0 {
		rad = 8
	}
	if fontSize < 9 {
		fontSize = p.FS(12)
	}
	if strings.TrimSpace(fontFamily) == "" {
		fontFamily = FontFamilyFor(appcfg.FontRounded)
	}

	return &ui.Theme{
		Dark:            p.Dark,
		Background:      p.Canvas,
		Surface:         p.Card,
		SurfaceHover:    p.CardHover,
		SurfacePressed:  p.CardSelected,
		Border:          p.Border,
		Text:            p.Text,
		TextMuted:       p.TextMuted,
		Accent:          p.Accent,
		AccentHover:     p.AccentHover,
		AccentPressed:   p.AccentPressed,
		AccentText:      p.AccentText,
		InactiveAccent:  p.Accent,
		Danger:          p.Danger,
		Warning:         p.Warning,
		Success:         p.Success,
		Selection:       p.AccentSoft,
		Focus:           p.BorderAccent,
		FocusRingWidth:  1.5,
		FocusRingOffset: 1,
		Inverse:         inverseBg,
		InverseText:     inverseText,
		Scrollbar:       scrollThumb,
		ScrollbarWidth:  6,
		ScrollbarStyle: ui.ScrollbarStyle{
			ThumbWidth: 5,
			TrackWidth: 8,
			Hover:      scrollHover,
			MinLength:  28,
		},
		Radius:   rad,
		Spacing:  3.5,
		FontSize: fontSize,
		Font:     fontFamily,
	}
}

type secondaryWinThemeKey struct {
	preset     string
	appearance appcfg.AppearanceMode
	brightness int
	fontSize   int
	fontWeight int
	fontStyle  appcfg.FontStyle
	customFont string
	monoFont   string
	monoWeight int
	uiScale    int
	locale     string
}

// BindSecondaryWindowChrome 为独立浮窗/Quake 窗绑定响应式的全局主题、字号、缩放与 PopoverMenus，
// 当主窗口调整全局字号、字体、主题、明暗外观或语言时，已打开的副窗口即时热更新且不触发未追踪信号读。
func BindSecondaryWindowChrome(c *ui.Context, cfgFn func() appcfg.Config, extraRevs ...*Rev) *ui.Memo[Palette] {
	readKey := func() secondaryWinThemeKey {
		_ = UIRev().Get()
		for _, r := range extraRevs {
			if r != nil {
				_ = r.Get()
			}
		}
		cfg := cfgFn()
		return secondaryWinThemeKey{
			preset:     cfg.NormalizedThemePreset(),
			appearance: cfg.Appearance(),
			brightness: cfg.EffectiveThemeBrightness(),
			fontSize:   cfg.EffectiveFontSize(),
			fontWeight: cfg.EffectiveFontWeight(),
			fontStyle:  cfg.NormalizedFontStyle(),
			customFont: cfg.CustomFontFamily,
			monoFont:   cfg.MonoFontFamily,
			monoWeight: cfg.EffectiveMonoFontWeight(),
			uiScale:    cfg.EffectiveUIScale(),
			locale:     i18n.Active(),
		}
	}
	buildPal := func(k secondaryWinThemeKey, dark bool) Palette {
		cfg := cfgFn()
		p := PaletteForOptions(k.preset, dark, k.brightness)
		p.FontScale, p.FontWeight = cfg.EffectiveFontScale(), k.fontWeight
		p.MonoFont, p.MonoFontWeight = EffectiveMonoFontFamily(k.monoFont), k.monoWeight
		return p
	}
	apply := func(k secondaryWinThemeKey) {
		if c == nil {
			return
		}
		cfg := cfgFn()
		uiFont := EffectiveUIFontFamilyForLocale(k.fontStyle, k.customFont, k.locale)
		lightP, darkP := buildPal(k, false), buildPal(k, true)
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetZoom(cfg.EffectiveUIScaleFactor())
		switch k.appearance {
		case appcfg.AppearanceLight:
			c.SetTheme(BuildUIThemeWithOptions(lightP, uiFont, lightP.FS(12)))
		case appcfg.AppearanceDark:
			c.SetTheme(BuildUIThemeWithOptions(darkP, uiFont, darkP.FS(12)))
		default:
			c.SetThemes(
				BuildUIThemeWithOptions(lightP, uiFont, lightP.FS(12)),
				BuildUIThemeWithOptions(darkP, uiFont, darkP.FS(12)),
			)
		}
	}
	apply(ui.Untrack(readKey))
	ui.Watch(readKey, func(next, _ secondaryWinThemeKey) {
		apply(next)
	})
	return ui.NewMemo(func() Palette {
		k := readKey()
		dark := false
		switch k.appearance {
		case appcfg.AppearanceLight:
			dark = false
		case appcfg.AppearanceDark:
			dark = true
		default:
			if c != nil {
				if th := c.Theme(); th != nil {
					dark = th.Dark
				}
			}
		}
		return buildPal(k, dark)
	})
}

// AgentTint 为各主流 AI Agent 返回克制的低饱和品牌色与简写标识
func (p Palette) AgentTint(agentID string) (bg, fg mygostyle.Color, monogram string) {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude", "claude_desktop":
		if p.Dark {
			return mygostyle.RGBA(251, 146, 60, 0.16), mygostyle.Hex("#FDBA74"), "CC"
		}
		return mygostyle.RGBA(217, 119, 6, 0.12), mygostyle.Hex("#B45309"), "CC"
	case "codex", "codex_desktop":
		if p.Dark {
			return mygostyle.RGBA(52, 211, 153, 0.16), mygostyle.Hex("#34D399"), "CX"
		}
		return mygostyle.RGBA(14, 138, 93, 0.12), mygostyle.Hex("#0E8A5D"), "CX"
	case "gemini":
		if p.Dark {
			return mygostyle.RGBA(56, 189, 248, 0.16), mygostyle.Hex("#38BDF8"), "GM"
		}
		return mygostyle.RGBA(2, 132, 199, 0.12), mygostyle.Hex("#0369A1"), "GM"
	case "grokbuild":
		if p.Dark {
			return mygostyle.RGBA(226, 232, 242, 0.14), mygostyle.Hex("#E2E8F2"), "GK"
		}
		return mygostyle.RGBA(30, 41, 59, 0.11), mygostyle.Hex("#1E293B"), "GK"
	case "opencode", "opencode_desktop":
		if p.Dark {
			return mygostyle.RGBA(96, 165, 250, 0.16), mygostyle.Hex("#60A5FA"), "OC"
		}
		return mygostyle.RGBA(37, 99, 235, 0.12), mygostyle.Hex("#1D4ED8"), "OC"
	case "kiro", "kiro_cli":
		if p.Dark {
			return mygostyle.RGBA(192, 132, 252, 0.16), mygostyle.Hex("#C084FC"), "KR"
		}
		return mygostyle.RGBA(109, 40, 217, 0.11), mygostyle.Hex("#6D28D9"), "KR"
	case "cursor", "cursor_cli":
		if p.Dark {
			return mygostyle.RGBA(45, 212, 191, 0.16), mygostyle.Hex("#2DD4BF"), "CR"
		}
		return mygostyle.RGBA(13, 148, 136, 0.11), mygostyle.Hex("#0F766E"), "CR"
	case "antigravity", "antigravity_cli":
		if p.Dark {
			return mygostyle.RGBA(129, 140, 248, 0.18), mygostyle.Hex("#A5B4FC"), "AG"
		}
		return mygostyle.RGBA(79, 70, 229, 0.11), mygostyle.Hex("#4338CA"), "AG"
	case "amp", "amp_ext":
		if p.Dark {
			return mygostyle.RGBA(243, 78, 63, 0.18), mygostyle.Hex("#FCA5A5"), "AM"
		}
		return mygostyle.RGBA(243, 78, 63, 0.12), mygostyle.Hex("#DC2626"), "AM"
	case "auggie", "augment":
		if p.Dark {
			return mygostyle.RGBA(129, 140, 248, 0.16), mygostyle.Hex("#A5B4FC"), "AU"
		}
		return mygostyle.RGBA(79, 70, 229, 0.11), mygostyle.Hex("#4338CA"), "AU"
	case "mimo_code", "mimo_desktop":
		if p.Dark {
			return mygostyle.RGBA(255, 105, 0, 0.18), mygostyle.Hex("#FDBA74"), "MM"
		}
		return mygostyle.RGBA(255, 105, 0, 0.12), mygostyle.Hex("#C2410C"), "MM"
	case "mistral_vibe":
		if p.Dark {
			return mygostyle.RGBA(255, 130, 5, 0.18), mygostyle.Hex("#FCD34D"), "MV"
		}
		return mygostyle.RGBA(250, 80, 15, 0.12), mygostyle.Hex("#C2410C"), "MV"
	case "junie", "jetbrains":
		if p.Dark {
			return mygostyle.RGBA(34, 197, 94, 0.16), mygostyle.Hex("#4ADE80"), "JN"
		}
		return mygostyle.RGBA(22, 163, 74, 0.12), mygostyle.Hex("#15803D"), "JN"
	case "comate":
		if p.Dark {
			return mygostyle.RGBA(59, 130, 246, 0.16), mygostyle.Hex("#60A5FA"), "CM"
		}
		return mygostyle.RGBA(37, 99, 235, 0.12), mygostyle.Hex("#1D4ED8"), "CM"
	case "codebuff":
		if p.Dark {
			return mygostyle.RGBA(34, 197, 94, 0.16), mygostyle.Hex("#4ADE80"), "CB"
		}
		return mygostyle.RGBA(22, 163, 74, 0.12), mygostyle.Hex("#15803D"), "CB"
	case "letta_code":
		if p.Dark {
			return mygostyle.RGBA(167, 139, 250, 0.16), mygostyle.Hex("#C4B5FD"), "LT"
		}
		return mygostyle.RGBA(109, 40, 217, 0.11), mygostyle.Hex("#6D28D9"), "LT"
	case "void":
		if p.Dark {
			return mygostyle.RGBA(148, 163, 184, 0.18), mygostyle.Hex("#E2E8F0"), "VD"
		}
		return mygostyle.RGBA(51, 65, 85, 0.12), mygostyle.Hex("#334155"), "VD"
	case "trae", "trae_cn", "trae_cli":
		if p.Dark {
			return mygostyle.RGBA(50, 240, 140, 0.16), mygostyle.Hex("#34D399"), "TR"
		}
		return mygostyle.RGBA(16, 185, 129, 0.12), mygostyle.Hex("#047857"), "TR"
	case "qoder", "qoder_cli":
		if p.Dark {
			return mygostyle.RGBA(45, 212, 191, 0.16), mygostyle.Hex("#2DD4BF"), "QD"
		}
		return mygostyle.RGBA(13, 148, 136, 0.12), mygostyle.Hex("#0F766E"), "QD"
	case "qwen_code":
		if p.Dark {
			return mygostyle.RGBA(96, 165, 250, 0.16), mygostyle.Hex("#60A5FA"), "QW"
		}
		return mygostyle.RGBA(8, 45, 255, 0.11), mygostyle.Hex("#1D4ED8"), "QW"
	case "cline", "cline_cli":
		if p.Dark {
			return mygostyle.RGBA(147, 197, 253, 0.16), mygostyle.Hex("#93C5FD"), "CL"
		}
		return mygostyle.RGBA(37, 99, 235, 0.11), mygostyle.Hex("#1E40AF"), "CL"
	case "kilocode", "kilo_cli":
		if p.Dark {
			return mygostyle.RGBA(250, 204, 21, 0.18), mygostyle.Hex("#FDE047"), "KC"
		}
		return mygostyle.RGBA(202, 138, 4, 0.13), mygostyle.Hex("#A16207"), "KC"
	case "warp", "warp_cli":
		if p.Dark {
			return mygostyle.RGBA(56, 189, 248, 0.16), mygostyle.Hex("#38BDF8"), "WP"
		}
		return mygostyle.RGBA(2, 132, 199, 0.12), mygostyle.Hex("#0369A1"), "WP"
	case "zeroclaw", "zeroclaw_desktop":
		if p.Dark {
			return mygostyle.RGBA(220, 50, 47, 0.18), mygostyle.Hex("#FB7185"), "ZC"
		}
		return mygostyle.RGBA(220, 50, 47, 0.12), mygostyle.Hex("#DC2626"), "ZC"
	case "lobehub", "lobehub_cli":
		if p.Dark {
			return mygostyle.RGBA(192, 132, 252, 0.16), mygostyle.Hex("#E879F9"), "LH"
		}
		return mygostyle.RGBA(139, 77, 206, 0.12), mygostyle.Hex("#7E22CE"), "LH"
	case "plandex":
		if p.Dark {
			return mygostyle.RGBA(167, 139, 250, 0.16), mygostyle.Hex("#C4B5FD"), "PX"
		}
		return mygostyle.RGBA(124, 58, 237, 0.12), mygostyle.Hex("#6D28D9"), "PX"
	case "openharness":
		if p.Dark {
			return mygostyle.RGBA(34, 211, 238, 0.16), mygostyle.Hex("#22D3EE"), "OH"
		}
		return mygostyle.RGBA(8, 145, 178, 0.12), mygostyle.Hex("#0E7490"), "OH"
	case "nanobot":
		if p.Dark {
			return mygostyle.RGBA(244, 169, 73, 0.18), mygostyle.Hex("#FDBA74"), "NB"
		}
		return mygostyle.RGBA(225, 109, 34, 0.12), mygostyle.Hex("#C2410C"), "NB"
	case "nanoclaw":
		if p.Dark {
			return mygostyle.RGBA(45, 212, 191, 0.16), mygostyle.Hex("#2DD4BF"), "NC"
		}
		return mygostyle.RGBA(13, 148, 136, 0.12), mygostyle.Hex("#0F766E"), "NC"
	case "picoclaw":
		if p.Dark {
			return mygostyle.RGBA(56, 189, 248, 0.16), mygostyle.Hex("#38BDF8"), "PC"
		}
		return mygostyle.RGBA(30, 78, 121, 0.12), mygostyle.Hex("#1E4E79"), "PC"
	case "chatbox":
		if p.Dark {
			return mygostyle.RGBA(34, 139, 230, 0.18), mygostyle.Hex("#60A5FA"), "CH"
		}
		return mygostyle.RGBA(34, 139, 230, 0.12), mygostyle.Hex("#1D4ED8"), "CH"
	case "cherry_studio":
		if p.Dark {
			return mygostyle.RGBA(234, 94, 93, 0.18), mygostyle.Hex("#FB7185"), "CS"
		}
		return mygostyle.RGBA(234, 94, 93, 0.12), mygostyle.Hex("#BE123C"), "CS"
	case "tabby":
		if p.Dark {
			return mygostyle.RGBA(217, 138, 60, 0.18), mygostyle.Hex("#FBBF24"), "TB"
		}
		return mygostyle.RGBA(179, 101, 34, 0.12), mygostyle.Hex("#B45309"), "TB"
	case "twinny":
		if p.Dark {
			return mygostyle.RGBA(167, 139, 250, 0.16), mygostyle.Hex("#C4B5FD"), "TW"
		}
		return mygostyle.RGBA(109, 40, 217, 0.11), mygostyle.Hex("#6D28D9"), "TW"
	case "ante":
		if p.Dark {
			return mygostyle.RGBA(234, 85, 24, 0.18), mygostyle.Hex("#FB923C"), "AT"
		}
		return mygostyle.RGBA(234, 85, 24, 0.12), mygostyle.Hex("#C2410C"), "AT"
	case "claurst":
		if p.Dark {
			return mygostyle.RGBA(222, 93, 53, 0.18), mygostyle.Hex("#FB923C"), "CT"
		}
		return mygostyle.RGBA(222, 93, 53, 0.12), mygostyle.Hex("#C2410C"), "CT"
	case "claw_code":
		if p.Dark {
			return mygostyle.RGBA(239, 68, 68, 0.18), mygostyle.Hex("#F87171"), "CK"
		}
		return mygostyle.RGBA(239, 68, 68, 0.12), mygostyle.Hex("#DC2626"), "CK"
	case "every_code":
		if p.Dark {
			return mygostyle.RGBA(236, 72, 153, 0.18), mygostyle.Hex("#F472B6"), "EC"
		}
		return mygostyle.RGBA(236, 72, 153, 0.12), mygostyle.Hex("#BE185D"), "EC"
	case "codewhale":
		if p.Dark {
			return mygostyle.RGBA(96, 165, 250, 0.16), mygostyle.Hex("#60A5FA"), "CW"
		}
		return mygostyle.RGBA(20, 35, 82, 0.12), mygostyle.Hex("#1E3A8A"), "CW"
	case "gptme":
		if p.Dark {
			return mygostyle.RGBA(148, 163, 184, 0.18), mygostyle.Hex("#CBD5E1"), "GM"
		}
		return mygostyle.RGBA(0, 41, 56, 0.12), mygostyle.Hex("#0F4C5C"), "GM"
	case "nanocoder":
		if p.Dark {
			return mygostyle.RGBA(129, 140, 248, 0.16), mygostyle.Hex("#A5B4FC"), "NR"
		}
		return mygostyle.RGBA(79, 70, 229, 0.11), mygostyle.Hex("#4338CA"), "NR"
	case "jcode":
		if p.Dark {
			return mygostyle.RGBA(148, 163, 184, 0.18), mygostyle.Hex("#E2E8F0"), "JC"
		}
		return mygostyle.RGBA(51, 65, 85, 0.12), mygostyle.Hex("#334155"), "JC"
	case "fx":
		if p.Dark {
			return mygostyle.RGBA(226, 232, 240, 0.16), mygostyle.Hex("#F1F5F9"), "FX"
		}
		return mygostyle.RGBA(15, 23, 42, 0.11), mygostyle.Hex("#0F172A"), "FX"
	default:
		label := strings.ToUpper(strings.TrimSpace(agentID))
		if len(label) > 2 {
			label = label[:2]
		}
		if label == "" {
			label = "AI"
		}
		if p.Dark {
			return mygostyle.RGBA(148, 163, 184, 0.16), mygostyle.Hex("#CBD5E1"), label
		}
		return mygostyle.RGBA(71, 85, 105, 0.11), mygostyle.Hex("#334155"), label
	}
}
