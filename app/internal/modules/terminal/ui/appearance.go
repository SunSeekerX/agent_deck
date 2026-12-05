package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// terminalThemeCatalogItem 描述终端配色目录中的单条可预览配色（内置护眼 / 自定义导入 / 600+ Ghostty 主题）
type terminalThemeCatalogItem struct {
	ID         string
	Name       string
	Source     string // builtin | ghostty | wt | iterm2 | alacritty | wezterm | kitty | vscode | xresources | custom
	Featured   bool
	IsDark     bool
	Background ui.Color
	Foreground ui.Color
	Cursor     ui.Color
	Swatches   [8]ui.Color
	Custom     *termkit.ColorScheme
}

// terminalAppearanceState 持有右侧滑出式「终端外观与配色中心」抽屉及导入弹窗状态
type terminalAppearanceState struct {
	Open            bool
	Tab             int    // 0=配色方案, 1=文字与字体, 2=光标与交互
	ThemeSearch     string
	ThemeFilter     string // all | featured | custom | dark | light
	DualSlot        string // light | dark（日夜独立双配色模式下当前正在挑选的槽位）
	FontSearch      string
	FontOnlyMono    bool
	ImportModalOpen bool
	ImportNameDraft string
	ImportTextDraft string
	ImportErr       string
	ThemeListState  ui.ListState
	FontListState   ui.ListState
}

var featuredGhosttyThemeNames = map[string]bool{
	"Catppuccin Mocha":               true,
	"Catppuccin Macchiato":           true,
	"Catppuccin Frappe":              true,
	"Catppuccin Latte":               true,
	"TokyoNight":                     true,
	"TokyoNight Storm":               true,
	"TokyoNight Day":                 true,
	"One Half Dark":                  true,
	"One Half Light":                 true,
	"Gruvbox Dark":                   true,
	"Gruvbox Light":                  true,
	"Nord":                           true,
	"Nord Light":                     true,
	"Dracula":                        true,
	"Rose Pine":                      true,
	"Rose Pine Moon":                 true,
	"Rose Pine Dawn":                 true,
	"Everforest Dark Hard":           true,
	"Everforest Light Med":           true,
	"Solarized Dark Higher Contrast": true,
	"Solarized Light":                true,
	"Kanagawa Wave":                  true,
	"Kanagawa Dragon":                true,
	"Ayu":                            true,
	"Ayu Light":                      true,
	"Nightfox":                       true,
	"Dayfox":                         true,
	"GitHub Dark":                    true,
	"GitHub":                         true,
	"Atom One Dark":                  true,
	"Atom One Light":                 true,
	"Monokai Pro":                    true,
	"Snazzy":                         true,
	"Vesper":                         true,
	"Flexoki Dark":                   true,
	"Flexoki Light":                  true,
}

func colorFromHexOr(hex string, fallback ui.Color) ui.Color {
	if r, g, b, ok := termkit.ParseHexRGB(hex); ok {
		return ui.RGB(r, g, b)
	}
	return fallback
}

func isDarkUIColor(c ui.Color) bool {
	return 299*int(c.R)+587*int(c.G)+114*int(c.B) < 128000
}

func colorSchemeToTerminalTheme(s termkit.ColorScheme) *terminal.Theme {
	base := agentDeckDarkTerminalTheme()
	if !s.IsDark {
		base = agentDeckLightTerminalTheme()
	}
	th := *base
	th.Background = colorFromHexOr(s.Background, base.Background)
	th.Foreground = colorFromHexOr(s.Foreground, base.Foreground)
	if s.Cursor != "" {
		th.Cursor = colorFromHexOr(s.Cursor, base.Cursor)
	}
	if s.CursorText != "" {
		th.CursorText = colorFromHexOr(s.CursorText, base.CursorText)
	}
	if s.Selection != "" {
		c := colorFromHexOr(s.Selection, base.Selection)
		th.Selection = ui.RGBA(c.R, c.G, c.B, 0.32)
	}
	if s.SelectionText != "" {
		th.SelectionText = colorFromHexOr(s.SelectionText, base.SelectionText)
	}
	for i := range 16 {
		if s.Palette[i] != "" {
			th.Palette[i] = colorFromHexOr(s.Palette[i], base.Palette[i])
		}
	}
	return &th
}

func terminalThemeToColorScheme(id, name, source string, th *terminal.Theme) termkit.ColorScheme {
	toHex := func(c ui.Color) string {
		if c.A == 0 {
			return ""
		}
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
	var s termkit.ColorScheme
	s.ID = id
	s.Name = name
	s.Source = source
	s.Background = toHex(th.Background)
	s.Foreground = toHex(th.Foreground)
	s.Cursor = toHex(th.Cursor)
	s.CursorText = toHex(th.CursorText)
	s.Selection = toHex(th.Selection)
	s.SelectionText = toHex(th.SelectionText)
	for i := range 16 {
		s.Palette[i] = toHex(th.Palette[i])
	}
	s.IsDark = isDarkUIColor(th.Background)
	return s
}

func catalogItemFromTerminalTheme(id, name, source string, featured bool, th *terminal.Theme, custom *termkit.ColorScheme) terminalThemeCatalogItem {
	cursor := th.Cursor
	if cursor.A == 0 {
		cursor = th.Foreground
	}
	sw := [8]ui.Color{
		th.Palette[1], th.Palette[2], th.Palette[3], th.Palette[4],
		th.Palette[5], th.Palette[6], th.Palette[9], th.Palette[12],
	}
	return terminalThemeCatalogItem{
		ID:         id,
		Name:       name,
		Source:     source,
		Featured:   featured,
		IsDark:     isDarkUIColor(th.Background),
		Background: th.Background,
		Foreground: th.Foreground,
		Cursor:     cursor,
		Swatches:   sw,
		Custom:     custom,
	}
}

func (m *Module) customSchemesFilePath() string {
	if m.host != nil {
		if cp := strings.TrimSpace(m.host.ConfigPath()); cp != "" {
			return filepath.Join(filepath.Dir(cp), "terminal_themes.json")
		}
		if dd := strings.TrimSpace(m.host.DataDir()); dd != "" {
			return filepath.Join(dd, "config", "terminal_themes.json")
		}
	}
	return ""
}

// loadCustomTerminalSchemes 加载用户导入保存的自定义终端配色库（演示模式使用隔离示例）
func (m *Module) loadCustomTerminalSchemes() {
	if m.isDemo() {
		m.ws.CustomSchemes = []termkit.ColorScheme{
			{
				ID:         "custom:campbell-wt",
				Name:       "Campbell (Windows Terminal)",
				Source:     "wt",
				Background: "#0C0C0C",
				Foreground: "#CCCCCC",
				Cursor:     "#FFFFFF",
				Selection:  "#264F78",
				Palette: [16]string{
					"#0C0C0C", "#C50F1F", "#13A10E", "#C19C00",
					"#0037DA", "#881798", "#3A96DD", "#CCCCCC",
					"#767676", "#E74856", "#16C60C", "#F9F1A5",
					"#3B78FF", "#B4009E", "#61D6D6", "#F2F2F2",
				},
				IsDark: true,
			},
		}
		m.ws.ThemeCatalog = nil
		return
	}
	p := m.customSchemesFilePath()
	m.ws.CustomSchemesPath = p
	if p != "" {
		if schemes, err := termkit.LoadCustomSchemes(p); err == nil {
			m.ws.CustomSchemes = schemes
		}
	}
	m.ws.ThemeCatalog = nil
}

func (m *Module) saveCustomTerminalSchemesAsync() {
	if !m.writable() || m.isDemo() {
		return
	}
	path := m.ws.CustomSchemesPath
	if path == "" {
		path = m.customSchemesFilePath()
		m.ws.CustomSchemesPath = path
	}
	if path == "" {
		return
	}
	copied := append([]termkit.ColorScheme(nil), m.ws.CustomSchemes...)
	go func() {
		if err := termkit.SaveCustomSchemesAtomic(path, copied); err != nil {
			m.updateUI(func() {
				m.toast(i18n.T("t_terminal_toast_save_custom_themes_failed"), i18n.FormatError(err), "error")
			})
		}
	}()
}

// ensureThemeCatalogBuilt 懒构建并缓存「内置护眼 + 自定义导入 + 全部 Ghostty 主题」完整色卡目录
func (m *Module) ensureThemeCatalogBuilt() []terminalThemeCatalogItem {
	if len(m.ws.ThemeCatalog) > 0 {
		return m.ws.ThemeCatalog
	}
	ghosttyNames := terminal.GhosttyThemes()
	items := make([]terminalThemeCatalogItem, 0, len(ghosttyNames)+len(m.ws.CustomSchemes)+2)

	items = append(items, catalogItemFromTerminalTheme("auto", "AgentDeck Eye-Care Dark", "builtin", true, agentDeckDarkTerminalTheme(), nil))
	items = append(items, catalogItemFromTerminalTheme("auto:light", "AgentDeck Eye-Care Light", "builtin", true, agentDeckLightTerminalTheme(), nil))

	for i := range m.ws.CustomSchemes {
		sc := m.ws.CustomSchemes[i]
		scCopy := sc
		th := colorSchemeToTerminalTheme(sc)
		items = append(items, catalogItemFromTerminalTheme(sc.ID, sc.Name, sc.Source, true, th, &scCopy))
	}

	for _, name := range ghosttyNames {
		th, err := terminal.GhosttyTheme(name)
		if err != nil || th == nil {
			continue
		}
		items = append(items, catalogItemFromTerminalTheme(name, name, "ghostty", featuredGhosttyThemeNames[name], th, nil))
	}

	m.ws.ThemeCatalog = items
	return items
}

// ensureSystemFontsLoaded 枚举本机全部已安装系统字体并缓存（真机异步零卡顿，无头测试同步返回）
func (m *Module) ensureSystemFontsLoaded(force bool) {
	if m.ws.FontsLoading {
		return
	}
	if m.ws.FontsLoaded && !force {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.ws.SystemFonts = termkit.NormalizeFontList([]termkit.SystemFont{
			{Family: "Maple Mono NF CN", Monospace: true},
			{Family: "Sarasa Term SC Nerd", Monospace: true},
			{Family: "Cascadia Code", Monospace: true},
			{Family: "Cascadia Mono", Monospace: true},
			{Family: "JetBrains Mono", Monospace: true},
			{Family: "Fira Code", Monospace: true},
			{Family: "Consolas", Monospace: true},
			{Family: "Courier New", Monospace: true},
			{Family: "Microsoft YaHei UI", Monospace: false},
			{Family: "Segoe UI", Monospace: false},
			{Family: "HarmonyOS Sans SC", Monospace: false},
		})
		m.ws.FontsLoaded = true
		return
	}
	m.ws.FontsLoading = true
	go func() {
		fonts := termkit.ListSystemFonts()
		m.updateUI(func() {
			m.ws.SystemFonts = fonts
			m.ws.FontsLoaded = true
			m.ws.FontsLoading = false
		})
	}()
}

// ensureTerminalAppearanceReady 幂等初始化终端外观面板的默认过滤态并预热主题库与字体列表
func (m *Module) ensureTerminalAppearanceReady() {
	if m.ws.Appearance.ThemeFilter == "" {
		m.ws.Appearance.ThemeFilter = "all"
	}
	if m.ws.Appearance.DualSlot == "" {
		if m.effectiveDark(false) {
			m.ws.Appearance.DualSlot = "dark"
		} else {
			m.ws.Appearance.DualSlot = "light"
		}
	}
	m.ensureThemeCatalogBuilt()
	m.ensureSystemFontsLoaded(false)
}

// OpenTerminalAppearanceDrawer 打开右侧「终端外观与配色中心」抽屉并预加载全量字体与主题目录
func (m *Module) OpenTerminalAppearanceDrawer(tab int) {
	if tab < 0 || tab > 2 {
		tab = 0
	}
	m.ws.Appearance.Open = true
	m.ws.Appearance.Tab = tab
	m.ensureTerminalAppearanceReady()
}

func (m *Module) resolveSingleTerminalTheme(id string, fallbackDark bool) *terminal.Theme {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		if fallbackDark {
			return agentDeckDarkTerminalTheme()
		}
		return agentDeckLightTerminalTheme()
	}
	if strings.EqualFold(trimmed, "auto:light") {
		return agentDeckLightTerminalTheme()
	}
	if strings.EqualFold(trimmed, "auto:dark") {
		return agentDeckDarkTerminalTheme()
	}
	for _, sc := range m.ws.CustomSchemes {
		if strings.EqualFold(sc.ID, trimmed) || strings.EqualFold(sc.Name, trimmed) {
			return colorSchemeToTerminalTheme(sc)
		}
	}
	if gt, err := terminal.GhosttyTheme(trimmed); err == nil && gt != nil {
		return gt
	}
	if fallbackDark {
		return agentDeckDarkTerminalTheme()
	}
	return agentDeckLightTerminalTheme()
}

// applyBrightnessToTerminalTheme 按全局界面亮度百分比（70..130，100 为原样）同步调节终端配色明暗层次，
// 始终克隆主题值，绝不修改 Ghostty 共享配色对象，确保日夜均保持清晰对比度。
func applyBrightnessToTerminalTheme(src *terminal.Theme, brightness int) *terminal.Theme {
	if src == nil {
		return nil
	}
	brightness = appcfg.ClampThemeBrightness(brightness)
	if brightness == appcfg.DefaultThemeBrightness {
		return src
	}

	th := *src
	delta := float32(brightness-100) / 100.0 // [-0.30, +0.30]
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

	if isDarkUIColor(th.Background) {
		if delta < 0 {
			mag := -delta
			th.Background = shift(th.Background, deepBlack, mag*1.90)
			th.Foreground = shift(th.Foreground, th.Background, mag*0.26)
			th.Cursor = shift(th.Cursor, deepBlack, mag*0.30)
			th.CursorText = shift(th.CursorText, deepBlack, mag*0.40)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], deepBlack, mag*0.34)
			}
		} else {
			mag := delta
			liftTarget := ui.RGB(190, 200, 215).Mix(th.Foreground, 0.32)
			th.Background = shift(th.Background, liftTarget, mag*0.50)
			th.Foreground = shift(th.Foreground, white, mag*0.35)
			th.Cursor = shift(th.Cursor, white, mag*0.28)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], white, mag*0.25)
			}
		}
	} else {
		if delta < 0 {
			mag := -delta
			dimTarget := ui.RGB(22, 26, 36).Mix(th.Foreground, 0.22)
			th.Background = shift(th.Background, dimTarget, mag*0.85)
			th.Foreground = shift(th.Foreground, deepBlack, mag*0.20)
			th.Cursor = shift(th.Cursor, deepBlack, mag*0.22)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], deepBlack, mag*0.22)
			}
		} else {
			mag := delta
			th.Background = shift(th.Background, white, mag*1.95)
		}
	}
	return &th
}

func (m *Module) resolveTerminalThemes() (light, dark *terminal.Theme) {
	cfg := m.cfg()
	brightness := cfg.EffectiveThemeBrightness()
	mode := strings.ToLower(strings.TrimSpace(cfg.Terminal.ThemeMode))
	switch mode {
	case "dual":
		light = m.resolveSingleTerminalTheme(cfg.Terminal.LightThemePreset, false)
		dark = m.resolveSingleTerminalTheme(cfg.Terminal.DarkThemePreset, true)
	case "single":
		id := strings.TrimSpace(cfg.Terminal.ThemePreset)
		if id == "" || strings.EqualFold(id, "auto") {
			light, dark = agentDeckLightTerminalTheme(), agentDeckDarkTerminalTheme()
		} else {
			th := m.resolveSingleTerminalTheme(id, true)
			light, dark = th, th
		}
	default:
		id := strings.TrimSpace(cfg.Terminal.ThemePreset)
		if id != "" && !strings.EqualFold(id, "auto") {
			th := m.resolveSingleTerminalTheme(id, true)
			light, dark = th, th
		} else {
			light, dark = agentDeckLightTerminalTheme(), agentDeckDarkTerminalTheme()
		}
	}
	return applyBrightnessToTerminalTheme(light, brightness), applyBrightnessToTerminalTheme(dark, brightness)
}

func (m *Module) resolveTerminalFont() terminal.Font {
	cfg := m.cfg()
	primary := strings.TrimSpace(cfg.Terminal.FontFamily)
	if primary == "" {
		primary = "Maple Mono NF CN"
	}
	fallback := strings.TrimSpace(cfg.Terminal.FallbackFonts)
	if fallback == "" {
		fallback = "Cascadia Code, Consolas, Microsoft YaHei UI, monospace"
	}
	sz := cfg.Terminal.FontSize
	if sz < 10 || sz > 24 {
		sz = 13.5
	}
	weight := cfg.Terminal.FontWeight
	if weight < 100 || weight > 900 {
		weight = 400
	}
	lh := cfg.Terminal.LineHeight
	if lh < 0.95 || lh > 1.80 {
		lh = 1.15
	}
	cw := cfg.Terminal.CellWidth
	if cw < 0.90 || cw > 1.30 {
		cw = 1.00
	}

	var features []string
	if cfg.Terminal.DisableLigatures {
		features = append(features, "-calt", "-liga")
	}
	if extra := strings.TrimSpace(cfg.Terminal.FontFeatures); extra != "" {
		for _, tok := range strings.FieldsFunc(extra, func(r rune) bool {
			return r == ',' || r == ' ' || r == ';'
		}) {
			if t := strings.TrimSpace(tok); t != "" {
				features = append(features, t)
			}
		}
	}

	return terminal.Font{
		Family:     termkit.ComposeFontStack(primary, fallback),
		Size:       sz,
		Weight:     weight,
		LineHeight: lh,
		CellWidth:  cw,
		Features:   features,
	}
}

func (m *Module) resolveTerminalCursorStyle() terminal.CursorStyle {
	switch strings.ToLower(strings.TrimSpace(m.cfg().Terminal.CursorStyle)) {
	case "block":
		return terminal.CursorBlock
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBar
	}
}

func (m *Module) resolveTerminalPadding() terminal.Padding {
	switch strings.ToLower(strings.TrimSpace(m.cfg().Terminal.PaddingPreset)) {
	case "compact":
		return terminal.Padding{X: 6, Y: 4}
	case "spacious":
		return terminal.Padding{X: 16, Y: 12}
	default:
		return terminal.Padding{X: 10, Y: 8}
	}
}

func (m *Module) resolveTerminalRightClick() terminal.RightClickAction {
	switch strings.ToLower(strings.TrimSpace(m.cfg().Terminal.RightClickAction)) {
	case "copy_or_paste":
		return terminal.RightClickCopyOrPaste
	case "paste":
		return terminal.RightClickPaste
	default:
		return terminal.RightClickContextMenu
	}
}

func (m *Module) resolveTerminalCopyOnSelect() terminal.CopyOnSelect {
	if m.cfg().Terminal.CopyOnSelect {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

func (m *Module) resolveTerminalContrast() float32 {
	mc := m.cfg().Terminal.MinimumContrast
	if mc < 1.0 || mc > 21.0 {
		return 3.5
	}
	return mc
}

// ApplyTerminalCursorToAll 通过标准 DECSCUSR 序列向运行中终端实时更新光标形状与闪烁状态
func (m *Module) ApplyTerminalCursorToAll() {
	noBlink := m.cfg().Terminal.CursorNoBlink
	var code byte
	switch m.resolveTerminalCursorStyle() {
	case terminal.CursorBlock:
		if noBlink {
			code = '2'
		} else {
			code = '1'
		}
	case terminal.CursorUnderline:
		if noBlink {
			code = '4'
		} else {
			code = '3'
		}
	default:
		if noBlink {
			code = '6'
		} else {
			code = '5'
		}
	}
	seq := []byte{'\x1b', '[', code, ' ', 'q'}
	for _, s := range m.allManagedTerminalSessions() {
		for _, p := range s.Panes {
			if p != nil && p.Term != nil {
				p.Term.Feed(seq)
			}
		}
	}
}

// ApplyTerminalInteractionToAll 将对比度、选中即复制与光标样式实时同步到所有已打开终端
func (m *Module) ApplyTerminalInteractionToAll() {
	mc := m.resolveTerminalContrast()
	cos := m.resolveTerminalCopyOnSelect()
	for _, s := range m.allManagedTerminalSessions() {
		for _, p := range s.Panes {
			if p != nil && p.Term != nil {
				p.Term.SetMinimumContrast(mc)
				p.Term.SetCopyOnSelect(cos)
			}
		}
	}
	m.ApplyTerminalCursorToAll()
}

// ApplyTerminalThemeSelection 根据当前模式（auto/single/dual）应用选中的配色 ID
func (m *Module) ApplyTerminalThemeSelection(themeID string) {
	dualSlot := m.ws.Appearance.DualSlot
	m.updateCfg(func(cfg *appcfg.Config) {
		if strings.EqualFold(themeID, "auto") && cfg.Terminal.ThemeMode != "dual" {
			cfg.Terminal.ThemeMode = "auto"
			cfg.Terminal.ThemePreset = "auto"
		} else if cfg.Terminal.ThemeMode == "dual" {
			if dualSlot == "light" {
				cfg.Terminal.LightThemePreset = themeID
			} else {
				cfg.Terminal.DarkThemePreset = themeID
			}
		} else {
			cfg.Terminal.ThemeMode = "single"
			cfg.Terminal.ThemePreset = themeID
		}
	})
	m.ApplyTerminalThemeToAll()
	m.saveConfigAsync()
}

// terminalThemeDisplayName 按当前语言返回配色方案展示名（保留 Ghostty 专业主题原名，本地化内置护眼方案）
func terminalThemeDisplayName(it terminalThemeCatalogItem) string {
	switch strings.ToLower(strings.TrimSpace(it.ID)) {
	case "auto":
		return i18n.T("t_terminal_theme_builtin_dark")
	case "auto:light":
		return i18n.T("t_terminal_theme_builtin_light")
	default:
		return it.Name
	}
}

// terminalSchemeSourceLabel 返回配色方案来源标签（保留第三方终端品牌名，本地化自定义标签）
func terminalSchemeSourceLabel(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case "wt", "iterm2", "ghostty", "alacritty", "wezterm", "kitty", "vscode", "xresources":
		return termkit.SchemeSourceLabel(src)
	default:
		return i18n.T("t_terminal_theme_source_custom")
	}
}

// ImportSchemesFromLocalWT 一键扫描并导入本机 Windows Terminal settings.json 中的全部配色方案
func (m *Module) ImportSchemesFromLocalWT() {
	if m.isDemo() {
		m.toast(i18n.T("t_terminal_toast_demo_mode"), i18n.T("t_terminal_toast_demo_import_wt_desc"), "info")
		return
	}
	go func() {
		schemes, path, err := termkit.DiscoverWindowsTerminalSchemes()
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_terminal_toast_import_wt_skipped"), i18n.FormatError(err), "warning")
				return
			}
			m.commitImportedSchemes(schemes, "Windows Terminal ("+filepath.Base(path)+")", true)
		})
	}()
}

// OpenImportSchemesFileDialog 唤起系统原生多选文件对话框导入任意主流终端配色文件
func (m *Module) OpenImportSchemesFileDialog() {
	if m.isDemo() || m.disableDesktop() {
		m.ws.Appearance.ImportModalOpen = true
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	dialogTitle := i18n.T("t_terminal_dialog_import_themes_title")
	filterAll := i18n.T("t_terminal_dialog_filter_all_themes")
	filterITerm := i18n.T("t_terminal_dialog_filter_iterm2")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   parent,
			Title:    dialogTitle,
			Multiple: true,
			Filters: []mygo.FileFilter{
				{Name: filterAll, Extensions: []string{"json", "jsonc", "itermcolors", "toml", "yaml", "yml", "conf", "xresources", "txt", "*"}},
				{Name: "Windows Terminal / VS Code (JSON)", Extensions: []string{"json", "jsonc"}},
				{Name: filterITerm, Extensions: []string{"itermcolors"}},
				{Name: "Alacritty / WezTerm (TOML/YAML)", Extensions: []string{"toml", "yaml", "yml"}},
				{Name: "Kitty / Ghostty / Xresources", Extensions: []string{"conf", "xresources", "*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		var all []termkit.ColorScheme
		var errs []string
		for _, p := range paths {
			list, _, perr := termkit.ImportColorSchemesFromFile(p)
			if perr != nil {
				errs = append(errs, filepath.Base(p)+": "+i18n.FormatError(perr))
				continue
			}
			all = append(all, list...)
		}
		m.updateUI(func() {
			if len(all) == 0 {
				msg := i18n.T("t_terminal_toast_no_valid_theme")
				if len(errs) > 0 {
					msg = strings.Join(errs, i18n.T("t_terminal_list_sep"))
				}
				m.toast(i18n.T("t_terminal_toast_import_theme_failed"), msg, "error")
				return
			}
			m.commitImportedSchemes(all, i18n.Tn("t_terminal_theme_files_count", len(paths), nil), true)
		})
	}()
}

// ImportSchemesFromText 解析并导入粘贴的任意终端配色文本
func (m *Module) ImportSchemesFromText(rawText, nameHint string) error {
	list, src, err := termkit.ImportColorSchemes([]byte(rawText), nameHint)
	if err != nil {
		return err
	}
	if nameHint = strings.TrimSpace(nameHint); nameHint != "" && len(list) == 1 {
		list[0].Name = nameHint
		list[0].ID = ""
	}
	m.commitImportedSchemes(list, terminalSchemeSourceLabel(src), true)
	return nil
}

func (m *Module) commitImportedSchemes(incoming []termkit.ColorScheme, sourceDesc string, applyFirst bool) {
	merged, added, updated := termkit.MergeColorSchemes(m.ws.CustomSchemes, incoming)
	m.ws.CustomSchemes = merged
	m.ws.ThemeCatalog = nil
	m.ensureThemeCatalogBuilt()
	m.saveCustomTerminalSchemesAsync()

	if applyFirst && len(incoming) > 0 {
		firstName := incoming[0].Name
		for _, sc := range m.ws.CustomSchemes {
			if strings.EqualFold(sc.Name, firstName) {
				m.ApplyTerminalThemeSelection(sc.ID)
				break
			}
		}
	}
	m.ws.Appearance.ThemeFilter = "custom"
	m.toast(
		i18n.T("t_terminal_toast_import_theme_success"),
		i18n.Tf("t_terminal_toast_import_theme_success_desc", i18n.Args{"source": sourceDesc, "added": added, "updated": updated}),
		"success",
	)
}

// DeleteCustomTerminalScheme 删除一条已导入的自定义配色方案
func (m *Module) DeleteCustomTerminalScheme(id string) {
	kept := make([]termkit.ColorScheme, 0, len(m.ws.CustomSchemes))
	removed := false
	for _, sc := range m.ws.CustomSchemes {
		if strings.EqualFold(sc.ID, id) {
			removed = true
			continue
		}
		kept = append(kept, sc)
	}
	if !removed {
		return
	}
	m.ws.CustomSchemes = kept
	m.ws.ThemeCatalog = nil
	m.ensureThemeCatalogBuilt()
	m.updateCfg(func(cfg *appcfg.Config) {
		if strings.EqualFold(cfg.Terminal.ThemePreset, id) {
			cfg.Terminal.ThemePreset = "auto"
			cfg.Terminal.ThemeMode = "auto"
		}
		if strings.EqualFold(cfg.Terminal.LightThemePreset, id) {
			cfg.Terminal.LightThemePreset = "auto"
		}
		if strings.EqualFold(cfg.Terminal.DarkThemePreset, id) {
			cfg.Terminal.DarkThemePreset = "auto"
		}
	})
	m.ApplyTerminalThemeToAll()
	m.saveConfigAsync()
	m.saveCustomTerminalSchemesAsync()
	m.toast(i18n.T("t_terminal_toast_custom_theme_deleted"), "", "info")
}

func (m *Module) currentThemeLabel() string {
	cfg := m.cfg()
	switch cfg.Terminal.ThemeMode {
	case "dual":
		return i18n.Tf("t_terminal_theme_dual_summary", i18n.Args{
			"light": shortThemeName(cfg.Terminal.LightThemePreset),
			"dark":  shortThemeName(cfg.Terminal.DarkThemePreset),
		})
	case "single":
		return shortThemeName(cfg.Terminal.ThemePreset)
	default:
		return i18n.T("t_terminal_theme_mode_auto")
	}
}

func shortThemeName(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || strings.EqualFold(s, "auto") {
		return i18n.T("t_terminal_theme_short_default")
	}
	if strings.EqualFold(s, "auto:light") {
		return i18n.T("t_terminal_theme_short_light")
	}
	if strings.EqualFold(s, "auto:dark") {
		return i18n.T("t_terminal_theme_short_dark")
	}
	return strings.TrimPrefix(s, "custom:")
}
