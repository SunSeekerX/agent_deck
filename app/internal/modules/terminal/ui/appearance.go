package ui

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// terminalThemeCatalogItem 描述终端配色目录中的单条可预览配色（内置护眼 / 自定义导入 / 600+ Ghostty 主题）
type terminalThemeCatalogItem struct {
	ID         string
	Name       string
	Source     string // builtin | ghostty | wt | iterm2 | alacritty | wezterm | kitty | vscode | xresources | custom
	Featured   bool
	IsDark     bool
	Background style.Color
	Foreground style.Color
	Cursor     style.Color
	Swatches   [8]style.Color
	Custom     *termkit.ColorScheme
}

// terminalAppearanceState 持有右侧滑出式「终端外观与配色中心」抽屉及导入弹窗状态
type terminalAppearanceState struct {
	Open                  bool
	Tab                   int // 0=配色方案, 1=文字与字体, 2=光标与交互
	ThemeSearch           string
	ThemeFilter           string // all | featured | custom | dark | light
	DualSlot              string // light | dark（日夜独立双配色模式下当前正在挑选的槽位）
	FontSearch            string
	FontOnlyMono          bool
	ScrollbackCustomDraft string
	ImportModalOpen       bool
	ImportNameDraft       string
	ImportTextDraft       string
	ImportErr             string

	KeybindFormOpen    bool
	KeybindEditID      string
	KeybindKeysDraft   string
	KeybindActionDraft string
	KeybindInputDraft  string
	KeybindLabelDraft  string
	KeybindCapturing   bool
	KeybindCaptureH    ui.Element
	KeybindErr         string

	PreviewTerm      *terminal.Terminal
	PreviewConn      *appearancePreviewConn
	PreviewScrollbar *termkit.ScrollbarTracker
	PreviewFailed    bool
}

// appearancePreviewConn 是外观抽屉实时真终端预览用的只读内存 VT 流（零子进程、零磁盘开销）。
type appearancePreviewConn struct {
	mu      sync.Mutex
	pending []byte
	closed  chan struct{}
	isDone  bool
}

func newAppearancePreviewConn(initial []byte) *appearancePreviewConn {
	cp := make([]byte, len(initial))
	copy(cp, initial)
	return &appearancePreviewConn{
		pending: cp,
		closed:  make(chan struct{}),
	}
}

func (c *appearancePreviewConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		c.mu.Unlock()
		return n, nil
	}
	done := c.closed
	c.mu.Unlock()
	<-done
	return 0, io.EOF
}

func (c *appearancePreviewConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *appearancePreviewConn) Resize(_, _ int) error       { return nil }
func (c *appearancePreviewConn) Close() error {
	c.mu.Lock()
	if !c.isDone {
		c.isDone = true
		close(c.closed)
	}
	c.mu.Unlock()
	return nil
}

const appearanceLivePreviewSampleANSI = "" +
	"\x1b[90m[03:18:01] Starting AgentDeck GPU VT preview (scrollback enabled)...\x1b[0m\r\n" +
	"\x1b[36mINFO\x1b[0m  workspace loaded: \x1b[1mD:\\code\\ssx\\agent_deck\x1b[0m (52 projects)\r\n" +
	"\x1b[36mINFO\x1b[0m  storage hub ready: Turso + Pebble v2 + DuckDB 2.0 + Zvec (87ms)\r\n" +
	"\x1b[36mINFO\x1b[0m  conpty.dll loaded with grapheme width support\r\n" +
	"\x1b[32mPASS\x1b[0m  TestArchGuardFourLayerDAG (0.04s)\r\n" +
	"\x1b[32mPASS\x1b[0m  TestVirtualizedSidebarTreeZeroJump (0.12s)\r\n" +
	"\x1b[32mPASS\x1b[0m  TestTerminalScrollbarConfigSync (0.05s)\r\n" +
	"\x1b[33mWARN\x1b[0m  optional plugin cache warmed in background\r\n" +
	"\x1b[90m──────────────────────────────────────────────────────────\x1b[0m\r\n" +
	"\x1b[1;32mssx@win\x1b[0m \x1b[1;34m~/agent_deck\x1b[0m \x1b[35m(main)\x1b[0m $ git diff --stat\r\n" +
	"\x1b[32m+ func HotSwapConPTY() error { return conn.Restart() }\x1b[0m\r\n" +
	"\x1b[31m- // legacy 400ms polling recorder removed\x1b[0m\r\n" +
	"\x1b[33mWARN\x1b[0m \x1b[31mERR\x1b[0m \x1b[36mINFO\x1b[0m \x1b[92m✓\x1b[0m \x1b[1mOSC 133 · GPU Live Preview\x1b[0m  " +
	"\x1b[40m  \x1b[41m  \x1b[42m  \x1b[43m  \x1b[44m  \x1b[45m  \x1b[46m  \x1b[47m  \x1b[0m\r\n" +
	"\x1b[35mPS>\x1b[0m "

func (m *Module) ensureAppearancePreviewTerminal() *terminal.Terminal {
	if m.disableDesktop() || m.isDemo() {
		return nil
	}
	ap := &m.ws.Appearance
	if ap.PreviewTerm != nil {
		return ap.PreviewTerm
	}
	if ap.PreviewFailed {
		return nil
	}
	conn := newAppearancePreviewConn([]byte(appearanceLivePreviewSampleANSI))
	previewTracker := termkit.NewScrollbarTracker()
	previewTracker.FeedBytes([]byte(appearanceLivePreviewSampleANSI))
	lightTh, darkTh := m.resolveTerminalThemes()
	cfg := m.cfg()
	term, err := terminal.New(terminal.Options{
		Conn:            conn,
		NoExitMessage:   true,
		Font:            m.resolveTerminalFont(),
		Theme:           lightTh,
		DarkTheme:       darkTh,
		Cursor:          m.resolveTerminalCursorStyle(),
		NoBlink:         cfg.Terminal.CursorNoBlink,
		Scrollback:      64 << 10,
		Padding:         terminal.Padding{X: 8, Y: 6},
		PaddingColor:    terminal.PaddingExtend,
		MinimumContrast: m.resolveTerminalContrast(),
		OnScroll: func(rows int) bool {
			previewTracker.ObserveWheelScroll(rows)
			return false
		},
	})
	if err != nil {
		_ = conn.Close()
		ap.PreviewFailed = true
		return nil
	}
	ap.PreviewConn = conn
	ap.PreviewScrollbar = previewTracker
	ap.PreviewTerm = term
	return term
}

func (m *Module) syncAppearancePreviewTerminal() {
	term := m.ws.Appearance.PreviewTerm
	if term == nil {
		return
	}
	lightTh, darkTh := m.resolveTerminalThemes()
	term.SetTheme(lightTh, darkTh)
	term.SetFont(m.resolveTerminalFont())
	term.SetMinimumContrast(m.resolveTerminalContrast())
	sm := m.cfg().Terminal.EffectiveScrollMultiplier()
	term.SetScrollMultiplier(terminal.ScrollMultiplier{Precision: sm, Discrete: sm})
}

func (m *Module) closeAppearancePreviewTerminal() {
	ap := &m.ws.Appearance
	if ap.PreviewTerm != nil {
		_ = ap.PreviewTerm.Close()
		ap.PreviewTerm = nil
	}
	if ap.PreviewConn != nil {
		_ = ap.PreviewConn.Close()
		ap.PreviewConn = nil
	}
	ap.PreviewScrollbar = nil
	ap.PreviewFailed = false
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

func isDarkUIColor(c style.Color) bool {
	return termtheme.IsDarkColor(c)
}

func colorSchemeToTerminalTheme(s termkit.ColorScheme) *terminal.Theme {
	return termtheme.ColorSchemeToTerminalTheme(s)
}

func terminalThemeToColorScheme(id, name, source string, th *terminal.Theme) termkit.ColorScheme {
	return termtheme.TerminalThemeToColorScheme(id, name, source, th)
}

func catalogItemFromTerminalTheme(id, name, source string, featured bool, th *terminal.Theme, custom *termkit.ColorScheme) terminalThemeCatalogItem {
	cursor := th.Cursor
	if cursor.A == 0 {
		cursor = th.Foreground
	}
	sw := [8]style.Color{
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

var saveCustomSchemesAtomicFn = termkit.SaveCustomSchemesAtomic

func (m *Module) saveCustomTerminalSchemesAsync() {
	if !m.writable() || m.isDemo() {
		// Demo 或只读模式无磁盘写入，直接广播通知
		m.publishConfigChanged("terminal_themes")
		return
	}
	path := m.ws.CustomSchemesPath
	if path == "" {
		path = m.customSchemesFilePath()
		m.ws.CustomSchemesPath = path
	}
	if path == "" {
		m.publishConfigChanged("terminal_themes")
		return
	}
	m.registerSaveParticipants()
	q := m.themesSavePart.Queue()
	if q == nil {
		return
	}
	copied := append([]termkit.ColorScheme(nil), m.ws.CustomSchemes...)
	q.Enqueue(customSchemesSavePayload{path: path, list: copied}, 0)
}

// ensureThemeCatalogBuilt 懒构建并缓存「内置护眼 + 自定义导入 + 全部 Ghostty 主题」完整色卡目录
func (m *Module) ensureThemeCatalogBuilt() []terminalThemeCatalogItem {
	if len(m.ws.ThemeCatalog) > 0 {
		return m.ws.ThemeCatalog
	}
	ghosttyNames := terminal.GhosttyThemes()
	items := make([]terminalThemeCatalogItem, 0, len(ghosttyNames)+len(m.ws.CustomSchemes)+2)

	items = append(items, catalogItemFromTerminalTheme("auto:dark", "AgentDeck Eye-Care Dark", "builtin", true, agentDeckDarkTerminalTheme(), nil))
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
			m.bumpAppear()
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

// OpenAppearanceDrawer 实现 host.TerminalAppearancePort。
func (m *Module) OpenAppearanceDrawer(tab int) {
	m.OpenTerminalAppearanceDrawer(tab)
}

func (m *Module) resolveSingleTerminalTheme(id string, fallbackDark bool) *terminal.Theme {
	return termtheme.ResolveSingle(id, fallbackDark, m.ws.CustomSchemes)
}

func (m *Module) resolveTerminalThemes() (light, dark *terminal.Theme) {
	return m.themeCache.Resolve(m.cfg(), m.ws.CustomSchemes, m.customSchemesRev)
}

func (m *Module) activeTerminalBackground(appDark bool) style.Color {
	lightTh, darkTh := m.resolveTerminalThemes()
	return termtheme.Active(lightTh, darkTh, appDark).Background
}

func (m *Module) activeTerminalForeground(appDark bool) style.Color {
	lightTh, darkTh := m.resolveTerminalThemes()
	return termtheme.Active(lightTh, darkTh, appDark).Foreground
}

func (m *Module) captureAppliedAppearanceFingerprints() {
	cfg := m.cfg()
	m.lastThemeFP = cfg.Terminal.ThemeFingerprint(cfg.EffectiveThemeBrightness())
	m.lastFontFP = cfg.Terminal.FontFingerprint()
	m.lastCursorFP = cfg.Terminal.CursorFingerprint()
	m.lastInterFP = cfg.Terminal.InteractionFingerprint()
}

func (m *Module) syncAppearanceOnConfigChange(reason string) {
	cfg := m.cfg()
	themeFP := cfg.Terminal.ThemeFingerprint(cfg.EffectiveThemeBrightness())
	fontFP := cfg.Terminal.FontFingerprint()
	cursorFP := cfg.Terminal.CursorFingerprint()
	interFP := cfg.Terminal.InteractionFingerprint()

	if reason == "terminal_themes" {
		m.themeCache.Invalidate()
		m.ApplyTerminalThemeToAll()
	} else if themeFP != m.lastThemeFP {
		m.ApplyTerminalThemeToAll()
	}
	if fontFP != m.lastFontFP {
		m.ApplyTerminalFontToAll()
	}
	if interFP != m.lastInterFP {
		m.ApplyTerminalInteractionOnlyToAll()
	}
	if cursorFP != m.lastCursorFP {
		m.ApplyTerminalCursorToAll()
	}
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
		sz = appcfg.DefaultTerminalFontSize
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
	m.lastCursorFP = m.cfg().Terminal.CursorFingerprint()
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
	if m.ws.Appearance.PreviewTerm != nil {
		m.ws.Appearance.PreviewTerm.Feed(seq)
	}
}

// ApplyTerminalInteractionOnlyToAll 仅将对比度、滚轮倍率与选中即复制实时同步到所有已打开终端（不向 PTY 重复发送光标序列）。
func (m *Module) ApplyTerminalInteractionOnlyToAll() {
	m.lastInterFP = m.cfg().Terminal.InteractionFingerprint()
	mc := m.resolveTerminalContrast()
	cos := m.resolveTerminalCopyOnSelect()
	sm := m.cfg().Terminal.EffectiveScrollMultiplier()
	scrollMult := terminal.ScrollMultiplier{Precision: sm, Discrete: sm}
	for _, s := range m.allManagedTerminalSessions() {
		for _, p := range s.Panes {
			if p != nil && p.Term != nil {
				p.Term.SetMinimumContrast(mc)
				p.Term.SetCopyOnSelect(cos)
				p.Term.SetScrollMultiplier(scrollMult)
			}
		}
	}
	m.syncAppearancePreviewTerminal()
}

// ApplyTerminalInteractionToAll 将对比度、选中即复制与光标样式实时同步到所有已打开终端
func (m *Module) ApplyTerminalInteractionToAll() {
	m.ApplyTerminalInteractionOnlyToAll()
	m.ApplyTerminalCursorToAll()
}

// ApplyTerminalThemeSelection 根据当前模式（auto/dark/light/dual/single）应用选中的配色 ID。
// 选中暗色配色自动切为始终暗色（dark），选中浅色配色自动切为始终浅色（light），日夜双配色模式则写入对应槽位。
func (m *Module) ApplyTerminalThemeSelection(themeID string) {
	dualSlot := m.ws.Appearance.DualSlot
	resolved := m.resolveSingleTerminalTheme(themeID, true)
	isDark := resolved != nil && termtheme.IsDarkColor(resolved.Background)
	m.updateCfg(func(cfg *appcfg.Config) {
		if cfg.Terminal.NormalizedThemeMode() == "dual" {
			if dualSlot == "light" {
				cfg.Terminal.LightThemePreset = themeID
			} else {
				cfg.Terminal.DarkThemePreset = themeID
			}
			return
		}
		cfg.Terminal.ThemePreset = themeID
		if isDark {
			cfg.Terminal.ThemeMode = "dark"
			cfg.Terminal.DarkThemePreset = themeID
		} else {
			cfg.Terminal.ThemeMode = "light"
			cfg.Terminal.LightThemePreset = themeID
		}
	})
	m.ApplyTerminalThemeToAll()
	m.saveTerminalConfigAndNotify("terminal_appearance")
}

// terminalThemeDisplayName 按当前语言返回配色方案展示名（保留 Ghostty 专业主题原名，本地化内置护眼方案）
func terminalThemeDisplayName(it terminalThemeCatalogItem) string {
	switch strings.ToLower(strings.TrimSpace(it.ID)) {
	case "auto", "auto:dark":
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
	m.customSchemesRev++
	m.themeCache.Invalidate()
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
	m.customSchemesRev++
	m.themeCache.Invalidate()
	m.ws.ThemeCatalog = nil
	m.ensureThemeCatalogBuilt()
	m.updateCfg(func(cfg *appcfg.Config) {
		if strings.EqualFold(cfg.Terminal.ThemePreset, id) {
			cfg.Terminal.ThemePreset = "auto"
			cfg.Terminal.ThemeMode = "auto"
		}
		if strings.EqualFold(cfg.Terminal.LightThemePreset, id) {
			cfg.Terminal.LightThemePreset = "auto:light"
		}
		if strings.EqualFold(cfg.Terminal.DarkThemePreset, id) {
			cfg.Terminal.DarkThemePreset = "auto:dark"
		}
	})
	m.ApplyTerminalThemeToAll()
	m.saveTerminalConfigAndNotify("terminal_appearance")
	m.saveCustomTerminalSchemesAsync()
	m.toast(i18n.T("t_terminal_toast_custom_theme_deleted"), "", "info")
}

func (m *Module) currentThemeLabel() string {
	cfg := m.cfg()
	switch cfg.Terminal.NormalizedThemeMode() {
	case "dark":
		return i18n.T("t_terminal_theme_mode_dark") + " · " + shortThemeName(cfg.Terminal.DarkThemePreset)
	case "light":
		return i18n.T("t_terminal_theme_mode_light") + " · " + shortThemeName(cfg.Terminal.LightThemePreset)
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

// --- 自定义终端快捷键 CRUD 与 Windows Terminal 导入 ---

// OpenNewTerminalKeybindingForm 打开新增自定义终端快捷键内联表单。
func (m *Module) OpenNewTerminalKeybindingForm() {
	ap := &m.ws.Appearance
	ap.KeybindFormOpen = true
	ap.KeybindEditID = ""
	ap.KeybindKeysDraft = ""
	ap.KeybindActionDraft = termkit.KeyActionInsertNewline
	ap.KeybindInputDraft = `\x1b\r`
	ap.KeybindLabelDraft = ""
	ap.KeybindCapturing = false
	ap.KeybindErr = ""
}

// OpenEditTerminalKeybindingForm 载入指定快捷键规则到编辑草稿。
func (m *Module) OpenEditTerminalKeybindingForm(kb appcfg.TerminalKeybinding) {
	ap := &m.ws.Appearance
	ap.KeybindFormOpen = true
	ap.KeybindEditID = kb.ID
	ap.KeybindKeysDraft = termkit.FormatKeyChordLabel(kb.Keys)
	if ap.KeybindKeysDraft == "" {
		ap.KeybindKeysDraft = kb.Keys
	}
	ap.KeybindActionDraft = kb.Action
	if ap.KeybindActionDraft == "" {
		ap.KeybindActionDraft = termkit.KeyActionSendInput
	}
	if ap.KeybindActionDraft == termkit.KeyActionMultipleActions {
		ap.KeybindInputDraft = strings.Join(kb.Actions, ", ")
	} else {
		ap.KeybindInputDraft = termkit.EncodeSendInputDisplay(string(termkit.DecodeSendInput(kb.Input)))
	}
	ap.KeybindLabelDraft = kb.Label
	ap.KeybindCapturing = false
	ap.KeybindErr = ""
}

// ApplyTerminalKeybindingPreset 将常用模板快速填入表单草稿。
func (m *Module) ApplyTerminalKeybindingPreset(keys, action, inputDisplay, label string) {
	ap := &m.ws.Appearance
	ap.KeybindFormOpen = true
	ap.KeybindKeysDraft = keys
	ap.KeybindActionDraft = action
	ap.KeybindInputDraft = inputDisplay
	ap.KeybindLabelDraft = label
	ap.KeybindCapturing = false
	ap.KeybindErr = ""
}

// SaveTerminalKeybindingDraft 校验快捷键冲突并保存当前新增/编辑中的终端快捷键规则。
func (m *Module) SaveTerminalKeybindingDraft() bool {
	return m.saveTerminalKeybindingDraftInternal(false)
}

func (m *Module) saveTerminalKeybindingDraftInternal(forceOverwrite bool) bool {
	ap := &m.ws.Appearance
	chord, ok := termkit.ParseKeyChord(ap.KeybindKeysDraft)
	if !ok {
		ap.KeybindErr = i18n.T("t_terminal_kb_err_invalid_keys")
		return false
	}
	action := strings.ToLower(strings.TrimSpace(ap.KeybindActionDraft))
	if !termkit.IsValidTerminalKeyAction(action) {
		action = termkit.KeyActionSendInput
	}
	inputVal := ""
	var subActions []string
	if action == termkit.KeyActionSendInput {
		decoded := termkit.DecodeSendInput(ap.KeybindInputDraft)
		if len(decoded) == 0 {
			ap.KeybindErr = i18n.T("t_terminal_kb_err_empty_input")
			return false
		}
		inputVal = termkit.EncodeSendInputDisplay(string(decoded))
	} else if action == termkit.KeyActionMultipleActions {
		for _, part := range strings.Split(ap.KeybindInputDraft, ",") {
			tok := strings.ToLower(strings.TrimSpace(part))
			if tok != "" && termkit.IsValidTerminalKeyAction(tok) && tok != termkit.KeyActionMultipleActions {
				subActions = append(subActions, tok)
			}
		}
		if len(subActions) == 0 {
			ap.KeybindErr = i18n.T("t_terminal_kb_err_empty_input")
			return false
		}
	}
	normKeys := chord.String()
	editID := strings.TrimSpace(ap.KeybindEditID)
	if !forceOverwrite {
		if conflict, hasConflict := termkit.FindKeybindingConflict(m.cfg().Terminal.Keybindings, normKeys, editID); hasConflict {
			m.ws.KeybindConflict = keybindConflictModalState{
				Open:           true,
				KeysLabel:      termkit.FormatKeyChordLabel(normKeys),
				ExistingAction: terminalKeyActionLabel(conflict.Action),
			}
			return false
		}
	}
	label := strings.TrimSpace(ap.KeybindLabelDraft)
	if editID == "" {
		editID = fmt.Sprintf("kb_%d", time.Now().UnixNano())
	}

	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.KeybindingsInitialized = true
		existing := append([]appcfg.TerminalKeybinding(nil), ac.Terminal.Keybindings...)
		out := make([]appcfg.TerminalKeybinding, 0, len(existing)+1)
		updated := false
		for _, item := range existing {
			if item.ID == editID {
				item.Keys = normKeys
				item.Action = action
				item.Input = inputVal
				item.Actions = subActions
				item.Label = label
				out = append(out, item)
				updated = true
				continue
			}
			// 避免同一按键组合出现两条重复规则
			if c2, ok2 := termkit.ParseKeyChord(item.Keys); ok2 && c2.String() == normKeys {
				if !updated {
					item.Keys = normKeys
					item.Action = action
					item.Input = inputVal
					item.Actions = subActions
					if label != "" {
						item.Label = label
					}
					item.Disabled = false
					out = append(out, item)
					updated = true
				}
				continue
			}
			out = append(out, item)
		}
		if !updated {
			out = append(out, appcfg.TerminalKeybinding{
				ID:       editID,
				Keys:     normKeys,
				Action:   action,
				Input:    inputVal,
				Actions:  subActions,
				Label:    label,
				Disabled: false,
			})
		}
		ac.Terminal.Keybindings = out
	})
	m.saveTerminalConfigAndNotify("terminal_appearance")
	ap.KeybindFormOpen = false
	ap.KeybindCapturing = false
	ap.KeybindErr = ""
	m.toast(i18n.T("t_terminal_kb_toast_saved"), termkit.FormatKeyChordLabel(normKeys), "success")
	return true
}

// ToggleTerminalKeybinding 切换单条终端快捷键的启用状态。
func (m *Module) ToggleTerminalKeybinding(id string, enabled bool) {
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.KeybindingsInitialized = true
		list := append([]appcfg.TerminalKeybinding(nil), ac.Terminal.Keybindings...)
		for i := range list {
			if list[i].ID == id {
				list[i].Disabled = !enabled
				break
			}
		}
		ac.Terminal.Keybindings = list
	})
	m.saveTerminalConfigAndNotify("terminal_appearance")
}

// DeleteTerminalKeybinding 删除一条自定义终端快捷键。
func (m *Module) DeleteTerminalKeybinding(id string) {
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.KeybindingsInitialized = true
		kept := make([]appcfg.TerminalKeybinding, 0, len(ac.Terminal.Keybindings))
		for _, item := range ac.Terminal.Keybindings {
			if item.ID == id {
				continue
			}
			kept = append(kept, item)
		}
		ac.Terminal.Keybindings = kept
	})
	if m.ws.Appearance.KeybindEditID == id {
		m.ws.Appearance.KeybindFormOpen = false
		m.ws.Appearance.KeybindEditID = ""
		m.ws.Appearance.KeybindCapturing = false
	}
	m.saveTerminalConfigAndNotify("terminal_appearance")
	m.toast(i18n.T("t_terminal_kb_toast_deleted"), "", "info")
}

// ResetDefaultTerminalKeybindings 恢复默认终端快捷键（内置 Shift+Enter 换行）。
func (m *Module) ResetDefaultTerminalKeybindings() {
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.KeybindingsInitialized = true
		ac.Terminal.Keybindings = appcfg.DefaultTerminalKeybindings()
	})
	m.ws.Appearance.KeybindFormOpen = false
	m.ws.Appearance.KeybindCapturing = false
	m.ws.Appearance.KeybindErr = ""
	m.saveTerminalConfigAndNotify("terminal_appearance")
	m.toast(i18n.T("t_terminal_kb_toast_reset"), i18n.T("t_terminal_kb_toast_reset_desc"), "info")
}

// ImportKeybindingsFromLocalWT 从本机 Windows Terminal settings.json 一键扫描并合并自定义快捷键。
func (m *Module) ImportKeybindingsFromLocalWT() {
	if m.isDemo() {
		demoIncoming := []appcfg.TerminalKeybinding{
			{ID: "wt_demo_newline", Keys: "shift+enter", Action: termkit.KeyActionInsertNewline, Label: "Windows Terminal · Shift+Enter"},
			{ID: "wt_demo_split", Keys: "alt+shift+d", Action: termkit.KeyActionSplitH, Label: "Windows Terminal · splitPane"},
		}
		var added, updated int
		m.updateCfg(func(ac *appcfg.Config) {
			ac.Terminal.KeybindingsInitialized = true
			ac.Terminal.Keybindings, added, updated = termkit.MergeTerminalKeybindings(ac.Terminal.Keybindings, demoIncoming)
		})
		m.saveTerminalConfigAndNotify("terminal_appearance")
		m.toast(
			i18n.T("t_terminal_kb_toast_wt_import_ok"),
			i18n.Tf("t_terminal_kb_toast_wt_import_desc", i18n.Args{"added": added, "updated": updated}),
			"success",
		)
		return
	}

	kbs, _, err := termkit.DiscoverWindowsTerminalKeybindings()
	if err != nil {
		m.toast(i18n.T("t_terminal_kb_toast_wt_import_failed"), i18n.FormatError(err), "error")
		return
	}
	if len(kbs) == 0 {
		m.toast(i18n.T("t_terminal_kb_toast_wt_import_empty"), "", "info")
		return
	}
	var added, updated int
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.KeybindingsInitialized = true
		ac.Terminal.Keybindings, added, updated = termkit.MergeTerminalKeybindings(ac.Terminal.Keybindings, kbs)
	})
	m.saveTerminalConfigAndNotify("terminal_appearance")
	m.toast(
		i18n.T("t_terminal_kb_toast_wt_import_ok"),
		i18n.Tf("t_terminal_kb_toast_wt_import_desc", i18n.Args{"added": added, "updated": updated}),
		"success",
	)
}
