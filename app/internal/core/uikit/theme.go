package uikit

import (
	"math"
	"strings"
	"sync"

	"agent_deck/assets"
	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

var registerBuiltinFontsOnce sync.Once

// ensureBuiltinRoundedFonts 注册随应用打包的开源 OFL 圆润可变字体（Nunito 覆盖全拉丁/越/俄，Rubik 覆盖阿文圆润连写），
// 使 12 种非 CJK 语言在任意纯净 Windows 上开箱即享圆润无衬线渲染。
func ensureBuiltinRoundedFonts() {
	registerBuiltinFontsOnce.Do(func() {
		if len(assets.FontNunitoTTF) > 0 {
			_ = ui.RegisterFont(assets.FontNunitoTTF, i18n.BuiltinFontNunito)
		}
		if len(assets.FontRubikTTF) > 0 {
			_ = ui.RegisterFont(assets.FontRubikTTF, i18n.BuiltinFontRubik)
		}
	})
}

// MonoFontFamily 优先使用圆润编程等宽字体，自动回退系统等宽字体
const MonoFontFamily = "Maple Mono NF CN, Cascadia Code, Consolas, monospace"

// FontFamilyForLocale 按字体偏好与当前界面语言返回 DirectWrite 字体栈（保留 CJK 防缺字回退）
func FontFamilyForLocale(style appcfg.FontStyle, locale string) string {
	ensureBuiltinRoundedFonts()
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
	PreviewBg     ui.Color
	PreviewCard   ui.Color
	PreviewAccent ui.Color
}

// AllThemePresets 保存内置全部 17 套主题的静态元数据基线
var AllThemePresets = []ThemePresetMeta{
	// 现代质感
	{ID: "default", GroupID: "modern", PreviewBg: ui.Hex("#ECEFF4"), PreviewCard: ui.Hex("#F5F7FA"), PreviewAccent: ui.Hex("#2563EB")},
	{ID: "liquid_glass", GroupID: "modern", PreviewBg: ui.Hex("#DCE9F8"), PreviewCard: ui.Hex("#FFFFFF"), PreviewAccent: ui.Hex("#007AFF")},
	{ID: "macos", GroupID: "modern", PreviewBg: ui.Hex("#F5F5F7"), PreviewCard: ui.Hex("#FFFFFF"), PreviewAccent: ui.Hex("#007AFF")},
	{ID: "azure", GroupID: "modern", PreviewBg: ui.Hex("#DFF1FE"), PreviewCard: ui.Hex("#F8FCFF"), PreviewAccent: ui.Hex("#2563EB")},
	{ID: "smartisan", GroupID: "modern", PreviewBg: ui.Hex("#3C3028"), PreviewCard: ui.Hex("#F5F0EB"), PreviewAccent: ui.Hex("#C0392B")},
	{ID: "neon_hk", GroupID: "modern", PreviewBg: ui.Hex("#110D1E"), PreviewCard: ui.Hex("#1E1530"), PreviewAccent: ui.Hex("#E63950")},

	// 国风雅韵
	{ID: "celadon", GroupID: "guofeng", PreviewBg: ui.Hex("#D4EAEC"), PreviewCard: ui.Hex("#F6FBFC"), PreviewAccent: ui.Hex("#52858A")},
	{ID: "cinnabar", GroupID: "guofeng", PreviewBg: ui.Hex("#E8DBD5"), PreviewCard: ui.Hex("#F8F0EB"), PreviewAccent: ui.Hex("#B84A4A")},
	{ID: "jade", GroupID: "guofeng", PreviewBg: ui.Hex("#1F4A30"), PreviewCard: ui.Hex("#356649"), PreviewAccent: ui.Hex("#7EB08C")},
	{ID: "indigo", GroupID: "guofeng", PreviewBg: ui.Hex("#F0ECE4"), PreviewCard: ui.Hex("#FFFDF8"), PreviewAccent: ui.Hex("#3A5A8C")},
	{ID: "amber", GroupID: "guofeng", PreviewBg: ui.Hex("#F0E4CC"), PreviewCard: ui.Hex("#FFFAEB"), PreviewAccent: ui.Hex("#C49A3A")},
	{ID: "rouge", GroupID: "guofeng", PreviewBg: ui.Hex("#FCE8EC"), PreviewCard: ui.Hex("#FFFCFE"), PreviewAccent: ui.Hex("#B85A6A")},

	// 管理端经典
	{ID: "slate", GroupID: "classic", PreviewBg: ui.Hex("#1E293B"), PreviewCard: ui.Hex("#F6F7F9"), PreviewAccent: ui.Hex("#585CE5")},
	{ID: "zinc", GroupID: "classic", PreviewBg: ui.Hex("#E2E3E7"), PreviewCard: ui.Hex("#F2F2F4"), PreviewAccent: ui.Hex("#32353E")},
	{ID: "emerald", GroupID: "classic", PreviewBg: ui.Hex("#192D24"), PreviewCard: ui.Hex("#EEF4F0"), PreviewAccent: ui.Hex("#167554")},
	{ID: "classic", GroupID: "classic", PreviewBg: ui.Hex("#283647"), PreviewCard: ui.Hex("#F2F4F7"), PreviewAccent: ui.Hex("#1F64BA")},
	{ID: "muted", GroupID: "classic", PreviewBg: ui.Hex("#282522"), PreviewCard: ui.Hex("#F3F0EA"), PreviewAccent: ui.Hex("#675E56")},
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
	Canvas       ui.Color
	Rail         ui.Color
	TopBar       ui.Color
	Card         ui.Color
	CardHover    ui.Color
	CardSelected ui.Color
	SurfaceSub   ui.Color
	Input        ui.Color
	InputFocus   ui.Color
	Drawer       ui.Color
	StatusBar    ui.Color
	CodeBg       ui.Color

	// 主侧边栏独立视觉体系（锤子胡桃木、岩灰紫/松烟绿/经典蓝/莫兰迪深色对比侧栏）
	NavDark          bool
	NavBg            ui.Color
	NavGradFrom      ui.Color
	NavGradTo        ui.Color
	NavText          ui.Color
	NavTextSecondary ui.Color
	NavTextMuted     ui.Color
	NavActiveBg      ui.Color
	NavActiveBorder  ui.Color
	NavActiveText    ui.Color
	NavActiveAccent  ui.Color
	NavHoverBg       ui.Color
	NavDivider       ui.Color
	NavBadgeBg       ui.Color
	NavBadgeFg       ui.Color

	// 原生 GPU 材质、光晕与纹饰令牌
	CardDecor        string
	CanvasGradFrom   ui.Color
	CanvasGradTo     ui.Color
	Orb1             ui.Color
	Orb2             ui.Color
	Orb3             ui.Color
	CardGradTop      ui.Color
	CardGradBottom   ui.Color
	CardBorderGrad   ui.Color
	CardDashedBorder bool
	CardBlurRadius   float32
	DrawerBlurRadius float32
	UseLiquidGlass   bool
	InputInsetShadow ui.Color
	PrimaryGradTop   ui.Color
	PrimaryBorder    ui.Color
	OrnamentColor    ui.Color
	OrnamentAltColor ui.Color

	// 描边与分隔线
	Border       ui.Color
	BorderStrong ui.Color
	BorderAccent ui.Color
	InnerGlow    ui.Color
	Divider      ui.Color

	// 文字层级
	Text          ui.Color
	TextSecondary ui.Color
	TextMuted     ui.Color

	// 次世代科技强调色
	Accent        ui.Color
	AccentHover   ui.Color
	AccentPressed ui.Color
	AccentSoft    ui.Color
	AccentBorder  ui.Color
	AccentText    ui.Color
	AccentGradEnd ui.Color

	// 语义色（金额/健康绿、数量/信息蓝、耗时青、警告琥珀、错误红、思考紫）
	Cyan        ui.Color
	CyanSoft    ui.Color
	Success     ui.Color
	SuccessSoft ui.Color
	Warning     ui.Color
	WarningSoft ui.Color
	Danger      ui.Color
	DangerSoft  ui.Color
	Purple      ui.Color
	PurpleSoft  ui.Color

	// 遮罩与阴影
	ShadowCard   ui.Color
	ShadowHover  ui.Color
	ShadowDrawer ui.Color
	Backdrop     ui.Color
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

		Canvas:       ui.Hex("#ECEFF4"),
		Rail:         ui.Hex("#E4E8F0"),
		TopBar:       ui.Hex("#ECEFF4"),
		Card:         ui.Hex("#F5F7FA"),
		CardHover:    ui.Hex("#FAFBFD"),
		CardSelected: ui.Hex("#EDF3FC"),
		SurfaceSub:   ui.Hex("#E7ECF3"),
		Input:        ui.Hex("#E5E9F1"),
		InputFocus:   ui.Hex("#F7F9FC"),
		Drawer:       ui.Hex("#F2F4F8"),
		StatusBar:    ui.Hex("#E5E9F0"),
		CodeBg:       ui.Hex("#EAEFF6"),

		Border:       ui.Hex("#D5DCE7"),
		BorderStrong: ui.Hex("#C1CCDC"),
		BorderAccent: ui.RGBA(37, 99, 235, 0.45),
		InnerGlow:    ui.RGBA(255, 255, 255, 0.72),
		Divider:      ui.Hex("#D8DFEA"),

		Text:          ui.Hex("#1B2230"),
		TextSecondary: ui.Hex("#4D596E"),
		TextMuted:     ui.Hex("#748096"),

		Accent:        ui.Hex("#2563EB"),
		AccentHover:   ui.Hex("#1D4ED8"),
		AccentPressed: ui.Hex("#1E40AF"),
		AccentSoft:    ui.RGBA(37, 99, 235, 0.10),
		AccentBorder:  ui.RGBA(37, 99, 235, 0.28),
		AccentText:    ui.Hex("#F8FAFC"),
		AccentGradEnd: ui.Hex("#0284C7"),

		Cyan:        ui.Hex("#0369A1"),
		CyanSoft:    ui.RGBA(2, 132, 199, 0.11),
		Success:     ui.Hex("#0E8A5D"),
		SuccessSoft: ui.RGBA(14, 138, 93, 0.12),
		Warning:     ui.Hex("#B45309"),
		WarningSoft: ui.RGBA(217, 119, 6, 0.13),
		Danger:      ui.Hex("#C81E1E"),
		DangerSoft:  ui.RGBA(220, 38, 38, 0.11),
		Purple:      ui.Hex("#6D28D9"),
		PurpleSoft:  ui.RGBA(109, 40, 217, 0.10),

		ShadowCard:   ui.RGBA(15, 23, 42, 0.045),
		ShadowHover:  ui.RGBA(37, 99, 235, 0.10),
		ShadowDrawer: ui.RGBA(15, 23, 42, 0.14),
		Backdrop:     ui.RGBA(15, 23, 42, 0.24),
	}, "default")
}

// ObsidianDarkPalette 返回深邃曜石蓝灰护眼夜间色板
func ObsidianDarkPalette() Palette {
	return finalizeThemeMorphology(Palette{
		PresetID:  "default",
		Dark:      true,
		Radius:    8,
		FontScale: 1,
		MonoFont:  MonoFontFamily,

		Canvas:       ui.Hex("#0E121A"),
		Rail:         ui.Hex("#0A0D14"),
		TopBar:       ui.Hex("#0E121A"),
		Card:         ui.Hex("#151B27"),
		CardHover:    ui.Hex("#1B2333"),
		CardSelected: ui.Hex("#172336"),
		SurfaceSub:   ui.Hex("#1A2232"),
		Input:        ui.Hex("#111722"),
		InputFocus:   ui.Hex("#161E2D"),
		Drawer:       ui.Hex("#121824"),
		StatusBar:    ui.Hex("#0A0E16"),
		CodeBg:       ui.Hex("#101622"),

		Border:       ui.Hex("#232C3E"),
		BorderStrong: ui.Hex("#323F58"),
		BorderAccent: ui.RGBA(56, 189, 248, 0.45),
		InnerGlow:    ui.RGBA(255, 255, 255, 0.065),
		Divider:      ui.Hex("#1E2636"),

		Text:          ui.Hex("#E2E8F2"),
		TextSecondary: ui.Hex("#95A2B8"),
		TextMuted:     ui.Hex("#66748D"),

		Accent:        ui.Hex("#3B82F6"),
		AccentHover:   ui.Hex("#60A5FA"),
		AccentPressed: ui.Hex("#2563EB"),
		AccentSoft:    ui.RGBA(56, 189, 248, 0.13),
		AccentBorder:  ui.RGBA(56, 189, 248, 0.30),
		AccentText:    ui.Hex("#F8FAFC"),
		AccentGradEnd: ui.Hex("#0EA5E9"),

		Cyan:        ui.Hex("#38BDF8"),
		CyanSoft:    ui.RGBA(56, 189, 248, 0.13),
		Success:     ui.Hex("#34D399"),
		SuccessSoft: ui.RGBA(52, 211, 153, 0.14),
		Warning:     ui.Hex("#FBBF24"),
		WarningSoft: ui.RGBA(251, 191, 36, 0.14),
		Danger:      ui.Hex("#F87171"),
		DangerSoft:  ui.RGBA(248, 113, 113, 0.14),
		Purple:      ui.Hex("#C084FC"),
		PurpleSoft:  ui.RGBA(192, 132, 252, 0.14),

		ShadowCard:   ui.RGBA(0, 0, 0, 0.24),
		ShadowHover:  ui.RGBA(56, 189, 248, 0.14),
		ShadowDrawer: ui.RGBA(0, 0, 0, 0.48),
		Backdrop:     ui.RGBA(2, 6, 15, 0.54),
	}, "default")
}

// PaletteFor 按明暗状态返回默认护眼色板（保持向后兼容）
func PaletteFor(dark bool) Palette {
	return PaletteForOptions("default", dark, appcfg.DefaultThemeBrightness)
}

// PaletteForOptions 按主题预设、日夜模式与亮度百分比生成完整原生 GPU 色板与材质令牌
func PaletteForOptions(preset string, dark bool, brightness int) Palette {
	id := normalizePresetKey(preset)
	brightness = appcfg.ClampThemeBrightness(brightness)

	var p Palette
	if id == "default" {
		if dark {
			p = ObsidianDarkPalette()
		} else {
			p = SoftLightPalette()
		}
		p.PresetID = "default"
		p = finalizeThemeMorphology(p, "default")
		return applyBrightness(p, brightness)
	}

	spec, ok := lookupThemeSpec(id, dark)
	if !ok {
		if dark {
			p = ObsidianDarkPalette()
		} else {
			p = SoftLightPalette()
		}
		p.PresetID = "default"
		p = finalizeThemeMorphology(p, "default")
		return applyBrightness(p, brightness)
	}
	p = buildPaletteFromSpec(spec)
	p.PresetID = id
	p = finalizeThemeMorphology(p, id)
	return applyBrightness(p, brightness)
}

type themeColorSpec struct {
	Dark          bool
	Radius        float32
	Canvas        ui.Color
	Rail          ui.Color
	Card          ui.Color
	Border        ui.Color
	Text          ui.Color
	TextSecondary ui.Color
	Accent        ui.Color
	AccentHover   ui.Color
	AccentGradEnd ui.Color
	InnerGlow     ui.Color
	Success       ui.Color
	Warning       ui.Color
	Danger        ui.Color
}

func lookupThemeSpec(id string, dark bool) (themeColorSpec, bool) {
	switch id {
	// 现代质感主题
	case "liquid_glass":
		if !dark {
			canvas := ui.Hex("#ECF1F6")
			card := ui.RGBA(255, 255, 255, 0.78).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        10,
				Canvas:        canvas,
				Rail:          ui.Hex("#E3EAF2"),
				Card:          card,
				Border:        ui.RGBA(148, 168, 192, 0.44).Over(card),
				Text:          ui.Hex("#0A1628"),
				TextSecondary: ui.Hex("#3A4A66"),
				Accent:        ui.Hex("#007AFF"),
				AccentHover:   ui.Hex("#0066D6"),
				AccentGradEnd: ui.Hex("#0EA5E9"),
				InnerGlow:     ui.RGBA(255, 255, 255, 0.88),
			}, true
		}
		canvas := ui.Hex("#0C1218")
		card := ui.RGBA(22, 32, 48, 0.84).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        10,
			Canvas:        canvas,
			Rail:          ui.Hex("#090E14"),
			Card:          card,
			Border:        ui.RGBA(180, 210, 255, 0.26).Over(card),
			Text:          ui.Hex("#F5F9FF"),
			TextSecondary: ui.Hex("#B8C9E2"),
			Accent:        ui.Hex("#0A84FF"),
			AccentHover:   ui.Hex("#409CFF"),
			AccentGradEnd: ui.Hex("#38BDF8"),
			InnerGlow:     ui.RGBA(200, 230, 255, 0.16),
		}, true

	case "macos":
		if !dark {
			canvas := ui.Hex("#EFEFF2")
			card := ui.Hex("#F9F9FB")
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          ui.Hex("#E6E6EB"),
				Card:          card,
				Border:        ui.Hex("#D4D4DA"),
				Text:          ui.Hex("#1D1D1F"),
				TextSecondary: ui.Hex("#636369"),
				Accent:        ui.Hex("#007AFF"),
				AccentHover:   ui.Hex("#0066D6"),
				AccentGradEnd: ui.Hex("#3B82F6"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        ui.Hex("#161618"),
			Rail:          ui.Hex("#111113"),
			Card:          ui.Hex("#1E1E21"),
			Border:        ui.Hex("#323237"),
			Text:          ui.Hex("#F5F5F7"),
			TextSecondary: ui.Hex("#98989D"),
			Accent:        ui.Hex("#0A84FF"),
			AccentHover:   ui.Hex("#409CFF"),
			AccentGradEnd: ui.Hex("#60A5FA"),
		}, true

	case "azure":
		if !dark {
			canvas := ui.Hex("#E8F4FE")
			card := ui.RGBA(255, 255, 255, 0.85).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          ui.Hex("#DCEEFB"),
				Card:          card,
				Border:        ui.RGBA(37, 99, 235, 0.22).Over(card),
				Text:          ui.Hex("#1E3A5F"),
				TextSecondary: ui.Hex("#556E8A"),
				Accent:        ui.Hex("#2563EB"),
				AccentHover:   ui.Hex("#1D4ED8"),
				AccentGradEnd: ui.Hex("#3B82F6"),
			}, true
		}
		canvas := ui.Hex("#141B30")
		card := ui.RGBA(30, 38, 60, 0.82).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          ui.Hex("#0F1526"),
			Card:          card,
			Border:        ui.Hex("#2B3858"),
			Text:          ui.Hex("#F2F6FC"),
			TextSecondary: ui.Hex("#9FB2CE"),
			Accent:        ui.Hex("#3B82F6"),
			AccentHover:   ui.Hex("#60A5FA"),
			AccentGradEnd: ui.Hex("#2563EB"),
		}, true

	case "smartisan":
		if !dark {
			canvas := ui.Hex("#E8E0D8")
			card := ui.RGBA(245, 240, 235, 0.90).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        5,
				Canvas:        canvas,
				Rail:          ui.Hex("#DDD3C8"),
				Card:          card,
				Border:        ui.Hex("#C4B9AE"),
				Text:          ui.Hex("#2C2016"),
				TextSecondary: ui.Hex("#6B5B4F"),
				Accent:        ui.Hex("#C0392B"),
				AccentHover:   ui.Hex("#A93226"),
				AccentGradEnd: ui.Hex("#E74C3C"),
				Success:       ui.Hex("#22884D"),
				Warning:       ui.Hex("#B8740A"),
				Danger:        ui.Hex("#C0392B"),
			}, true
		}
		canvas := ui.Hex("#18120E")
		card := ui.RGBA(44, 32, 22, 0.86).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        5,
			Canvas:        canvas,
			Rail:          ui.Hex("#110C08"),
			Card:          card,
			Border:        ui.Hex("#443828"),
			Text:          ui.Hex("#DDD3C8"),
			TextSecondary: ui.Hex("#A5968A"),
			Accent:        ui.Hex("#E74C3C"),
			AccentHover:   ui.Hex("#F06A5E"),
			AccentGradEnd: ui.Hex("#FF6B6B"),
			Success:       ui.Hex("#2ECC71"),
			Warning:       ui.Hex("#F1C40F"),
			Danger:        ui.Hex("#F06A5E"),
		}, true

	case "neon_hk":
		if !dark {
			canvas := ui.Hex("#FCECEF")
			card := ui.RGBA(255, 255, 255, 0.88).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          ui.Hex("#F8DFE5"),
				Card:          card,
				Border:        ui.RGBA(200, 56, 90, 0.24).Over(card),
				Text:          ui.Hex("#3A0D1A"),
				TextSecondary: ui.Hex("#8B5060"),
				Accent:        ui.Hex("#C8385A"),
				AccentHover:   ui.Hex("#A62343"),
				AccentGradEnd: ui.Hex("#E8637A"),
			}, true
		}
		canvas := ui.Hex("#0B0814")
		card := ui.RGBA(22, 14, 38, 0.88).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          ui.Hex("#08060F"),
			Card:          card,
			Border:        ui.RGBA(230, 57, 80, 0.30).Over(card),
			Text:          ui.Hex("#FFF0F4"),
			TextSecondary: ui.Hex("#D49AA8"),
			Accent:        ui.Hex("#E63950"),
			AccentHover:   ui.Hex("#FF6B81"),
			AccentGradEnd: ui.Hex("#FF6B81"),
		}, true

	// 国风雅韵主题
	case "celadon":
		if !dark {
			canvas := ui.Hex("#E2F0F1")
			card := ui.RGBA(255, 255, 255, 0.85).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        10,
				Canvas:        canvas,
				Rail:          ui.Hex("#D5E9EB"),
				Card:          card,
				Border:        ui.RGBA(127, 170, 175, 0.34).Over(card),
				Text:          ui.Hex("#1A3A3C"),
				TextSecondary: ui.Hex("#4B787D"),
				Accent:        ui.Hex("#52858A"),
				AccentHover:   ui.Hex("#416E73"),
				AccentGradEnd: ui.Hex("#7FAAAF"),
			}, true
		}
		canvas := ui.Hex("#0E1E20")
		card := ui.RGBA(20, 50, 55, 0.80).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        10,
			Canvas:        canvas,
			Rail:          ui.Hex("#0A1618"),
			Card:          card,
			Border:        ui.RGBA(159, 202, 205, 0.25).Over(card),
			Text:          ui.Hex("#DCF5F8"),
			TextSecondary: ui.Hex("#9CC8CD"),
			Accent:        ui.Hex("#9FCACD"),
			AccentHover:   ui.Hex("#B8E0E3"),
			AccentGradEnd: ui.Hex("#7DAAAE"),
		}, true

	case "cinnabar":
		if !dark {
			canvas := ui.Hex("#EFE4DF")
			card := ui.RGBA(248, 240, 235, 0.92).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        canvas,
				Rail:          ui.Hex("#E6D7D0"),
				Card:          card,
				Border:        ui.RGBA(120, 40, 40, 0.28).Over(card),
				Text:          ui.Hex("#3A1515"),
				TextSecondary: ui.Hex("#825042"),
				Accent:        ui.Hex("#B84A4A"),
				AccentHover:   ui.Hex("#963737"),
				AccentGradEnd: ui.Hex("#D97878"),
			}, true
		}
		canvas := ui.Hex("#180907")
		card := ui.RGBA(45, 20, 18, 0.88).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        canvas,
			Rail:          ui.Hex("#100505"),
			Card:          card,
			Border:        ui.RGBA(180, 80, 60, 0.36).Over(card),
			Text:          ui.Hex("#F0DCD2"),
			TextSecondary: ui.Hex("#C29A87"),
			Accent:        ui.Hex("#E47A7A"),
			AccentHover:   ui.Hex("#F09898"),
			AccentGradEnd: ui.Hex("#AB5A5A"),
		}, true

	case "jade":
		if !dark {
			canvas := ui.Hex("#234C32")
			card := ui.RGBA(240, 255, 245, 0.14).Over(canvas)
			return themeColorSpec{
				Dark:          true,
				Radius:        8,
				Canvas:        canvas,
				Rail:          ui.Hex("#1B3F28"),
				Card:          card,
				Border:        ui.RGBA(185, 235, 200, 0.22).Over(card),
				Text:          ui.Hex("#F4FFF8"),
				TextSecondary: ui.Hex("#BFE5CD"),
				Accent:        ui.Hex("#6FB082"),
				AccentHover:   ui.Hex("#88C79A"),
				AccentGradEnd: ui.Hex("#4A7C59"),
			}, true
		}
		canvas := ui.Hex("#0A1A0E")
		card := ui.RGBA(18, 46, 28, 0.82).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        8,
			Canvas:        canvas,
			Rail:          ui.Hex("#071208"),
			Card:          card,
			Border:        ui.RGBA(106, 156, 121, 0.28).Over(card),
			Text:          ui.Hex("#EEFFF4"),
			TextSecondary: ui.Hex("#9CC8AC"),
			Accent:        ui.Hex("#6A9C79"),
			AccentHover:   ui.Hex("#86B995"),
			AccentGradEnd: ui.Hex("#9ED0AC"),
		}, true

	case "indigo":
		if !dark {
			canvas := ui.Hex("#F4F0E9")
			card := ui.RGBA(255, 253, 248, 0.90).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          ui.Hex("#ECE6DC"),
				Card:          card,
				Border:        ui.RGBA(60, 90, 140, 0.24).Over(card),
				Text:          ui.Hex("#1A2A44"),
				TextSecondary: ui.Hex("#526384"),
				Accent:        ui.Hex("#3A5A8C"),
				AccentHover:   ui.Hex("#2A4066"),
				AccentGradEnd: ui.Hex("#6A8AB8"),
			}, true
		}
		canvas := ui.Hex("#0A0A1A")
		card := ui.RGBA(22, 24, 52, 0.86).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          ui.Hex("#070714"),
			Card:          card,
			Border:        ui.RGBA(90, 122, 172, 0.30).Over(card),
			Text:          ui.Hex("#EDF2FF"),
			TextSecondary: ui.Hex("#A2B6DC"),
			Accent:        ui.Hex("#6A8EC4"),
			AccentHover:   ui.Hex("#89A9D8"),
			AccentGradEnd: ui.Hex("#4A6086"),
		}, true

	case "amber":
		if !dark {
			canvas := ui.Hex("#F4EBD7")
			card := ui.RGBA(255, 250, 235, 0.88).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        9,
				Canvas:        canvas,
				Rail:          ui.Hex("#ECE0C7"),
				Card:          card,
				Border:        ui.RGBA(180, 140, 40, 0.30).Over(card),
				Text:          ui.Hex("#3A2A08"),
				TextSecondary: ui.Hex("#7B6124"),
				Accent:        ui.Hex("#B38620"),
				AccentHover:   ui.Hex("#8B6914"),
				AccentGradEnd: ui.Hex("#D9AE4E"),
			}, true
		}
		canvas := ui.Hex("#171307")
		card := ui.RGBA(42, 36, 16, 0.86).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        9,
			Canvas:        canvas,
			Rail:          ui.Hex("#100D04"),
			Card:          card,
			Border:        ui.RGBA(200, 160, 50, 0.30).Over(card),
			Text:          ui.Hex("#FFF5D4"),
			TextSecondary: ui.Hex("#CEB172"),
			Accent:        ui.Hex("#E4BA5A"),
			AccentHover:   ui.Hex("#F2CF78"),
			AccentGradEnd: ui.Hex("#AB8934"),
		}, true

	case "rouge":
		if !dark {
			canvas := ui.Hex("#FCEBF0")
			card := ui.RGBA(255, 252, 254, 0.82).Over(canvas)
			return themeColorSpec{
				Dark:          false,
				Radius:        10,
				Canvas:        canvas,
				Rail:          ui.Hex("#F7DFE6"),
				Card:          card,
				Border:        ui.RGBA(200, 145, 162, 0.35).Over(card),
				Text:          ui.Hex("#4A2030"),
				TextSecondary: ui.Hex("#8B5B6B"),
				Accent:        ui.Hex("#B85A6A"),
				AccentHover:   ui.Hex("#943E4E"),
				AccentGradEnd: ui.Hex("#D88292"),
			}, true
		}
		canvas := ui.Hex("#190D13")
		card := ui.RGBA(40, 21, 30, 0.84).Over(canvas)
		return themeColorSpec{
			Dark:          true,
			Radius:        10,
			Canvas:        canvas,
			Rail:          ui.Hex("#12080E"),
			Card:          card,
			Border:        ui.RGBA(200, 140, 160, 0.26).Over(card),
			Text:          ui.Hex("#FFF0F5"),
			TextSecondary: ui.Hex("#CCA0B2"),
			Accent:        ui.Hex("#D87A8A"),
			AccentHover:   ui.Hex("#E896A4"),
			AccentGradEnd: ui.Hex("#AA5A6A"),
		}, true

	// 管理端经典主题
	case "slate":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        ui.Hex("#E7ECF2"),
				Rail:          ui.Hex("#DCE3EC"),
				Card:          ui.Hex("#F6F7F9"),
				Border:        ui.Hex("#D1DAE5"),
				Text:          ui.Hex("#1A2230"),
				TextSecondary: ui.Hex("#465366"),
				Accent:        ui.Hex("#585CE5"),
				AccentHover:   ui.Hex("#484BD1"),
				AccentGradEnd: ui.Hex("#7679EE"),
				Success:       ui.Hex("#1B8A4B"),
				Warning:       ui.Hex("#B36B09"),
				Danger:        ui.Hex("#CF3D3D"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        ui.Hex("#0F172A"),
			Rail:          ui.Hex("#0B1120"),
			Card:          ui.Hex("#1E293B"),
			Border:        ui.Hex("#334155"),
			Text:          ui.Hex("#E2E8F0"),
			TextSecondary: ui.Hex("#94A3B8"),
			Accent:        ui.Hex("#818CF8"),
			AccentHover:   ui.Hex("#A5B4FC"),
			AccentGradEnd: ui.Hex("#6366F1"),
			Success:       ui.Hex("#4ADE80"),
			Warning:       ui.Hex("#FBBF24"),
			Danger:        ui.Hex("#F87171"),
		}, true

	case "zinc":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        ui.Hex("#E2E3E7"),
				Rail:          ui.Hex("#D9DBE0"),
				Card:          ui.Hex("#F2F2F4"),
				Border:        ui.Hex("#C9CBD3"),
				Text:          ui.Hex("#1C1D22"),
				TextSecondary: ui.Hex("#464852"),
				Accent:        ui.Hex("#32353E"),
				AccentHover:   ui.Hex("#454956"),
				AccentGradEnd: ui.Hex("#525665"),
				Success:       ui.Hex("#1A7F46"),
				Warning:       ui.Hex("#A4650C"),
				Danger:        ui.Hex("#C53636"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        ui.Hex("#14151A"),
			Rail:          ui.Hex("#101116"),
			Card:          ui.Hex("#1E2026"),
			Border:        ui.Hex("#3C404D"),
			Text:          ui.Hex("#E3E4E8"),
			TextSecondary: ui.Hex("#A9ACB8"),
			Accent:        ui.Hex("#828CA0"),
			AccentHover:   ui.Hex("#9AA4B8"),
			AccentGradEnd: ui.Hex("#6A7387"),
			Success:       ui.Hex("#2CA868"),
			Warning:       ui.Hex("#C98E20"),
			Danger:        ui.Hex("#E05E5E"),
		}, true

	case "emerald":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        7,
				Canvas:        ui.Hex("#DDE7E1"),
				Rail:          ui.Hex("#D1DFD7"),
				Card:          ui.Hex("#EEF4F0"),
				Border:        ui.Hex("#BFD1C6"),
				Text:          ui.Hex("#182820"),
				TextSecondary: ui.Hex("#40564B"),
				Accent:        ui.Hex("#167554"),
				AccentHover:   ui.Hex("#115D42"),
				AccentGradEnd: ui.Hex("#249C71"),
				Success:       ui.Hex("#1A7F4B"),
				Warning:       ui.Hex("#A5650C"),
				Danger:        ui.Hex("#C53A3A"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        7,
			Canvas:        ui.Hex("#0F1714"),
			Rail:          ui.Hex("#0B110F"),
			Card:          ui.Hex("#17231E"),
			Border:        ui.Hex("#2F453B"),
			Text:          ui.Hex("#DCE8E1"),
			TextSecondary: ui.Hex("#A2B9AD"),
			Accent:        ui.Hex("#249C71"),
			AccentHover:   ui.Hex("#35B486"),
			AccentGradEnd: ui.Hex("#34D399"),
			Success:       ui.Hex("#2CA868"),
			Warning:       ui.Hex("#C98C20"),
			Danger:        ui.Hex("#DF5C5C"),
		}, true

	case "classic":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        5,
				Canvas:        ui.Hex("#E1E5EC"),
				Rail:          ui.Hex("#D5DCE6"),
				Card:          ui.Hex("#F2F4F7"),
				Border:        ui.Hex("#C7CFD9"),
				Text:          ui.Hex("#202630"),
				TextSecondary: ui.Hex("#4B5563"),
				Accent:        ui.Hex("#1F64BA"),
				AccentHover:   ui.Hex("#195299"),
				AccentGradEnd: ui.Hex("#3B82D6"),
				Success:       ui.Hex("#227C40"),
				Warning:       ui.Hex("#A5630B"),
				Danger:        ui.Hex("#C73A3A"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        5,
			Canvas:        ui.Hex("#14171D"),
			Rail:          ui.Hex("#101318"),
			Card:          ui.Hex("#1D222B"),
			Border:        ui.Hex("#374050"),
			Text:          ui.Hex("#E0E6EF"),
			TextSecondary: ui.Hex("#A4AEBD"),
			Accent:        ui.Hex("#4B90EF"),
			AccentHover:   ui.Hex("#68A4F5"),
			AccentGradEnd: ui.Hex("#2F78DB"),
			Success:       ui.Hex("#30A65A"),
			Warning:       ui.Hex("#C98A1E"),
			Danger:        ui.Hex("#E05D5D"),
		}, true

	case "muted":
		if !dark {
			return themeColorSpec{
				Dark:          false,
				Radius:        5,
				Canvas:        ui.Hex("#E5E1DB"),
				Rail:          ui.Hex("#DAD4CC"),
				Card:          ui.Hex("#F3F0EA"),
				Border:        ui.Hex("#CAC4BB"),
				Text:          ui.Hex("#292522"),
				TextSecondary: ui.Hex("#544E49"),
				Accent:        ui.Hex("#675E56"),
				AccentHover:   ui.Hex("#514A43"),
				AccentGradEnd: ui.Hex("#857A70"),
				Success:       ui.Hex("#307650"),
				Warning:       ui.Hex("#9E6514"),
				Danger:        ui.Hex("#B4423D"),
			}, true
		}
		return themeColorSpec{
			Dark:          true,
			Radius:        5,
			Canvas:        ui.Hex("#171514"),
			Rail:          ui.Hex("#12100F"),
			Card:          ui.Hex("#221F1D"),
			Border:        ui.Hex("#433E39"),
			Text:          ui.Hex("#E0DCD6"),
			TextSecondary: ui.Hex("#AEA79F"),
			Accent:        ui.Hex("#978C80"),
			AccentHover:   ui.Hex("#ADA296"),
			AccentGradEnd: ui.Hex("#7C7268"),
			Success:       ui.Hex("#3CA16B"),
			Warning:       ui.Hex("#C48D2B"),
			Danger:        ui.Hex("#D86661"),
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

	white := ui.RGB(255, 255, 255)
	black := ui.RGB(0, 0, 0)

	var (
		cardHover    ui.Color
		cardSelected ui.Color
		surfaceSub   ui.Color
		inputBg      ui.Color
		inputFocus   ui.Color
		drawerBg     ui.Color
		codeBg       ui.Color
		borderStrong ui.Color
		divider      ui.Color
		textMuted    ui.Color
		accentHover  ui.Color
		accentPress  ui.Color
		accentSoft   ui.Color
		accentBorder ui.Color
		borderAccent ui.Color
		innerGlow    ui.Color
		shadowCard   ui.Color
		shadowHover  ui.Color
		shadowDrawer ui.Color
		backdrop     ui.Color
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
		divider = s.Border.Mix(s.Canvas, 0.22)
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
			innerGlow = ui.RGBA(255, 255, 255, 0.72)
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
		borderStrong = s.Border.Mix(s.Text, 0.16)
		divider = s.Border.Mix(s.Canvas, 0.30)
		textMuted = s.TextSecondary.Mix(s.Canvas, 0.28)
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
			innerGlow = ui.RGBA(255, 255, 255, 0.07)
		}
		shadowCard = ui.RGBA(0, 0, 0, 0.26)
		shadowHover = s.Accent.Alpha(0.16)
		shadowDrawer = ui.RGBA(0, 0, 0, 0.50)
		backdrop = ui.RGBA(2, 6, 15, 0.56)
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
	white := ui.RGB(255, 255, 255)
	deepBlack := ui.RGB(3, 4, 7)

	shift := func(c, target ui.Color, t float32) ui.Color {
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
			dimTarget := ui.RGB(22, 26, 36).Mix(p.Text, 0.22)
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
				p.NavActiveBorder = p.Border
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
				liftNav := ui.RGB(185, 195, 210)
				p.NavBg = shift(p.NavBg, liftNav, mag*0.28)
				p.NavGradFrom = shift(p.NavGradFrom, liftNav, mag*0.28)
				p.NavGradTo = shift(p.NavGradTo, liftNav, mag*0.28)
			} else {
				p.NavBg = p.Rail
				p.NavGradFrom = shift(p.NavGradFrom, white, surfT*0.92)
				p.NavGradTo = shift(p.NavGradTo, white, surfT*0.92)
				p.NavActiveBg = p.Card
				p.NavActiveBorder = p.Border
				p.NavHoverBg = p.SurfaceSub
				p.NavDivider = p.Divider
				p.NavBadgeBg = p.SurfaceSub
			}
		}
		return p
	}

	if delta < 0 {
		mag := -delta
		surfT := mag * 1.90
		borderT := mag * 1.45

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
		liftTarget := ui.RGB(190, 200, 215).Mix(p.Text, 0.32)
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
	return p
}

// RelativeLuminance 计算 sRGB 相对亮度 [0, 1]（WCAG 2.1 标准）
func RelativeLuminance(c ui.Color) float64 {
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
func ContrastRatio(a, b ui.Color) float64 {
	la := RelativeLuminance(a)
	lb := RelativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func contrastTextFor(bg ui.Color) ui.Color {
	lightText := ui.Hex("#F8FAFC")
	darkText := ui.Hex("#141922")
	if ContrastRatio(bg, darkText) > ContrastRatio(bg, lightText) {
		return darkText
	}
	return lightText
}

// BuildUITheme 将色板与圆润字体映射到 MyGo ui.Theme，统一全工作台原生控件
func BuildUITheme(p Palette, fontStyle appcfg.FontStyle) *ui.Theme {
	return BuildUIThemeWithOptions(p, FontFamilyFor(fontStyle), 13.5)
}

// BuildUIThemeWithOptions 按自定义显示字体栈与基准字号构建 MyGo 原生 ui.Theme
func BuildUIThemeWithOptions(p Palette, fontFamily string, fontSize float32) *ui.Theme {
	scrollThumb := ui.RGBA(15, 23, 42, 0.22)
	scrollHover := ui.RGBA(15, 23, 42, 0.36)
	inverseBg := ui.Hex("#1E2534")
	inverseText := ui.Hex("#F1F5F9")
	if p.Dark {
		scrollThumb = ui.RGBA(226, 232, 242, 0.22)
		scrollHover = ui.RGBA(226, 232, 242, 0.38)
		inverseBg = p.CardHover
		inverseText = p.Text
	}
	rad := p.Radius
	if rad <= 0 {
		rad = 8
	}
	if fontSize < 10 {
		fontSize = 13.5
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

// AgentTint 为各主流 AI Agent 返回克制的低饱和品牌色与简写标识
func (p Palette) AgentTint(agentID string) (bg, fg ui.Color, monogram string) {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude", "claude_desktop":
		if p.Dark {
			return ui.RGBA(251, 146, 60, 0.16), ui.Hex("#FDBA74"), "CC"
		}
		return ui.RGBA(217, 119, 6, 0.12), ui.Hex("#B45309"), "CC"
	case "codex":
		if p.Dark {
			return ui.RGBA(52, 211, 153, 0.16), ui.Hex("#34D399"), "CX"
		}
		return ui.RGBA(14, 138, 93, 0.12), ui.Hex("#0E8A5D"), "CX"
	case "gemini":
		if p.Dark {
			return ui.RGBA(56, 189, 248, 0.16), ui.Hex("#38BDF8"), "GM"
		}
		return ui.RGBA(2, 132, 199, 0.12), ui.Hex("#0369A1"), "GM"
	case "grokbuild":
		if p.Dark {
			return ui.RGBA(226, 232, 242, 0.14), ui.Hex("#E2E8F2"), "GK"
		}
		return ui.RGBA(30, 41, 59, 0.11), ui.Hex("#1E293B"), "GK"
	case "opencode":
		if p.Dark {
			return ui.RGBA(96, 165, 250, 0.16), ui.Hex("#60A5FA"), "OC"
		}
		return ui.RGBA(37, 99, 235, 0.12), ui.Hex("#1D4ED8"), "OC"
	case "kiro":
		if p.Dark {
			return ui.RGBA(192, 132, 252, 0.16), ui.Hex("#C084FC"), "KR"
		}
		return ui.RGBA(109, 40, 217, 0.11), ui.Hex("#6D28D9"), "KR"
	case "cursor":
		if p.Dark {
			return ui.RGBA(45, 212, 191, 0.16), ui.Hex("#2DD4BF"), "CR"
		}
		return ui.RGBA(13, 148, 136, 0.11), ui.Hex("#0F766E"), "CR"
	case "antigravity":
		if p.Dark {
			return ui.RGBA(129, 140, 248, 0.18), ui.Hex("#A5B4FC"), "AG"
		}
		return ui.RGBA(79, 70, 229, 0.11), ui.Hex("#4338CA"), "AG"
	default:
		label := strings.ToUpper(strings.TrimSpace(agentID))
		if len(label) > 2 {
			label = label[:2]
		}
		if label == "" {
			label = "AI"
		}
		if p.Dark {
			return ui.RGBA(148, 163, 184, 0.16), ui.Hex("#CBD5E1"), label
		}
		return ui.RGBA(71, 85, 105, 0.11), ui.Hex("#334155"), label
	}
}
