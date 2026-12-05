package ui

import (
	"math"
	"strings"
	"time"
	"unicode"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/kit/i18n"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	termPadX                 = float32(8)
	termPadY                 = float32(6)
	termScrollbarW           = float32(7)
	termTimestampCols        = 11 // "[15:04:05] " 等宽时间前缀占用列数
	termBlinkInterval        = 530 * time.Millisecond
	termGlyphCacheCap        = 2048
	defaultSSHWordSeparators = " \t\"'()[]{}<>,;="
)

// TermThemePalette 定义护眼日夜双模式终端 16 色与画布基础色
type TermThemePalette struct {
	Bg        ui.Color
	Fg        ui.Color
	Cursor    ui.Color
	CursorFg  ui.Color
	Selection ui.Color
	SearchBg  ui.Color
	SearchCur ui.Color
	Ansi16    [16]ui.Color
}

// TerminalPaletteFor 根据明暗模式与预设名称返回 VT 终端 16 色板。
func TerminalPaletteFor(dark bool, preset string) TermThemePalette {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "tokyonight":
		return TermThemePalette{
			Bg:        ui.Hex("#1A1B26"),
			Fg:        ui.Hex("#C0CAF5"),
			Cursor:    ui.Hex("#7AA2F7"),
			CursorFg:  ui.Hex("#1A1B26"),
			Selection: ui.RGBA(122, 162, 247, 0.30),
			SearchBg:  ui.RGBA(224, 175, 104, 0.30),
			SearchCur: ui.RGBA(224, 175, 104, 0.58),
			Ansi16: [16]ui.Color{
				ui.Hex("#414868"), ui.Hex("#F7768E"), ui.Hex("#9ECE6A"), ui.Hex("#E0AF68"),
				ui.Hex("#7AA2F7"), ui.Hex("#BB9AF7"), ui.Hex("#7DCFFF"), ui.Hex("#A9B1D6"),
				ui.Hex("#565F89"), ui.Hex("#FF899D"), ui.Hex("#B9F27C"), ui.Hex("#FF9E64"),
				ui.Hex("#7DA6FF"), ui.Hex("#C0A7FF"), ui.Hex("#89DDFF"), ui.Hex("#C0CAF5"),
			},
		}
	case "dracula":
		return TermThemePalette{
			Bg:        ui.Hex("#282A36"),
			Fg:        ui.Hex("#F8F8F2"),
			Cursor:    ui.Hex("#BD93F9"),
			CursorFg:  ui.Hex("#282A36"),
			Selection: ui.RGBA(189, 147, 249, 0.30),
			SearchBg:  ui.RGBA(241, 250, 140, 0.28),
			SearchCur: ui.RGBA(241, 250, 140, 0.55),
			Ansi16: [16]ui.Color{
				ui.Hex("#44475A"), ui.Hex("#FF5555"), ui.Hex("#50FA7B"), ui.Hex("#F1FA8C"),
				ui.Hex("#BD93F9"), ui.Hex("#FF79C6"), ui.Hex("#8BE9FD"), ui.Hex("#F8F8F2"),
				ui.Hex("#6272A4"), ui.Hex("#FF6E6E"), ui.Hex("#69FF94"), ui.Hex("#FFFFA5"),
				ui.Hex("#D6ACFF"), ui.Hex("#FF92DF"), ui.Hex("#A4FFFF"), ui.Hex("#FFFFFF"),
			},
		}
	case "catppuccin":
		return TermThemePalette{
			Bg:        ui.Hex("#1E1E2E"),
			Fg:        ui.Hex("#CDD6F4"),
			Cursor:    ui.Hex("#89B4FA"),
			CursorFg:  ui.Hex("#1E1E2E"),
			Selection: ui.RGBA(137, 180, 250, 0.28),
			SearchBg:  ui.RGBA(249, 226, 175, 0.28),
			SearchCur: ui.RGBA(249, 226, 175, 0.55),
			Ansi16: [16]ui.Color{
				ui.Hex("#45475A"), ui.Hex("#F38BA8"), ui.Hex("#A6E3A1"), ui.Hex("#F9E2AF"),
				ui.Hex("#89B4FA"), ui.Hex("#F5C2E7"), ui.Hex("#94E2D5"), ui.Hex("#BAC2DE"),
				ui.Hex("#585B70"), ui.Hex("#F38BA8"), ui.Hex("#A6E3A1"), ui.Hex("#F9E2AF"),
				ui.Hex("#89B4FA"), ui.Hex("#F5C2E7"), ui.Hex("#94E2D5"), ui.Hex("#A6ADC8"),
			},
		}
	case "light_slate":
		return TermThemePalette{
			Bg:        ui.Hex("#F8FAFC"),
			Fg:        ui.Hex("#1E293B"),
			Cursor:    ui.Hex("#0284C7"),
			CursorFg:  ui.Hex("#FFFFFF"),
			Selection: ui.RGBA(2, 132, 199, 0.22),
			SearchBg:  ui.RGBA(245, 158, 11, 0.26),
			SearchCur: ui.RGBA(245, 158, 11, 0.52),
			Ansi16: [16]ui.Color{
				ui.Hex("#334155"), ui.Hex("#DC2626"), ui.Hex("#059669"), ui.Hex("#B45309"),
				ui.Hex("#2563EB"), ui.Hex("#9333EA"), ui.Hex("#0891B2"), ui.Hex("#475569"),
				ui.Hex("#64748B"), ui.Hex("#EF4444"), ui.Hex("#10B981"), ui.Hex("#D97706"),
				ui.Hex("#3B82F6"), ui.Hex("#A855F7"), ui.Hex("#06B6D4"), ui.Hex("#0F172A"),
			},
		}
	case "obsidian":
		dark = true
	}
	if !dark {
		return TermThemePalette{
			Bg:        ui.Hex("#161D2B"),
			Fg:        ui.Hex("#E4EBF5"),
			Cursor:    ui.Hex("#38BDF8"),
			CursorFg:  ui.Hex("#0E121A"),
			Selection: ui.RGBA(56, 189, 248, 0.30),
			SearchBg:  ui.RGBA(251, 191, 36, 0.30),
			SearchCur: ui.RGBA(251, 191, 36, 0.58),
			Ansi16: [16]ui.Color{
				ui.Hex("#263042"), ui.Hex("#F87171"), ui.Hex("#34D399"), ui.Hex("#FBBF24"),
				ui.Hex("#60A5FA"), ui.Hex("#C084FC"), ui.Hex("#38BDF8"), ui.Hex("#CBD5E1"),
				ui.Hex("#64748B"), ui.Hex("#FCA5A5"), ui.Hex("#6EE7B7"), ui.Hex("#FDE68A"),
				ui.Hex("#93C5FD"), ui.Hex("#D8B4FE"), ui.Hex("#7DD3FC"), ui.Hex("#F8FAFC"),
			},
		}
	}
	return TermThemePalette{
		Bg:        ui.Hex("#0B1018"),
		Fg:        ui.Hex("#DCE5F2"),
		Cursor:    ui.Hex("#38BDF8"),
		CursorFg:  ui.Hex("#0B1018"),
		Selection: ui.RGBA(56, 189, 248, 0.28),
		SearchBg:  ui.RGBA(251, 191, 36, 0.26),
		SearchCur: ui.RGBA(251, 191, 36, 0.55),
		Ansi16: [16]ui.Color{
			ui.Hex("#1E293B"), ui.Hex("#F87171"), ui.Hex("#34D399"), ui.Hex("#FBBF24"),
			ui.Hex("#60A5FA"), ui.Hex("#C084FC"), ui.Hex("#38BDF8"), ui.Hex("#CBD5E1"),
			ui.Hex("#64748B"), ui.Hex("#FCA5A5"), ui.Hex("#6EE7B7"), ui.Hex("#FDE68A"),
			ui.Hex("#93C5FD"), ui.Hex("#D8B4FE"), ui.Hex("#7DD3FC"), ui.Hex("#F8FAFC"),
		},
	}
}

// ResolveTermColor 解析 16 色 / 256 色 / TrueColor 终端色值。
func ResolveTermColor(c termemu.CellColor, fallback ui.Color, tp TermThemePalette) ui.Color {
	if c.Default {
		return fallback
	}
	if c.Indexed {
		idx := c.Index
		if idx < 16 {
			return tp.Ansi16[idx]
		}
		if idx < 232 {
			n := int(idx) - 16
			r := n / 36
			g := (n / 6) % 6
			b := n % 6
			levels := [6]uint8{0, 95, 135, 175, 215, 255}
			return ui.RGB(levels[r], levels[g], levels[b])
		}
		gray := uint8(8 + (int(idx)-232)*10)
		return ui.RGB(gray, gray, gray)
	}
	return ui.RGB(c.R, c.G, c.B)
}

// TermCellPos 表示 VT 终端绝对行号与列索引。
type TermCellPos struct {
	Line int
	Col  int
}

type cachedGlyphRun struct {
	glyphs []ui.Glyph
	x      float32
	color  ui.Color
}

type cachedHighlightBg struct {
	startCol int
	endCol   int
	color    ui.Color
}

type cachedLinePaint struct {
	hash       uint64
	dark       bool
	themeKey   string
	hlEnabled  bool
	hlSig      string
	fontSize   float32
	fontFamily string
	runs       []cachedGlyphRun
	hlBgs      []cachedHighlightBg
	urlSpans   [][2]int
}

// TerminalWidgetState 持有单个原生 GPU VT 终端视口的排版缓存、选区、IME 与搜索态。
type TerminalWidgetState struct {
	Handle       ui.Handle
	PendingFocus bool
	fontFamily   string
	fontSize     float32
	cellW        float32
	cellH        float32
	ascent       float32
	lastCols     int
	lastRows     int
	lastW        float32
	lastH        float32
	blinkBase    time.Time

	showTimestamps         bool
	timeLoc                *time.Location
	suppressRightClickMenu bool

	selecting bool
	hasSel    bool
	rectSel   bool
	selAnchor TermCellPos
	selHead   TermCellPos

	preeditText  string
	preeditCaret int

	lineCache          map[uint64]cachedLinePaint
	lineCacheOrder     []uint64
	cachedHighlightSig string
	lastSnap           termemu.FrameSnapshot

	SearchMatches []termemu.SearchMatch
	SearchCurrent int
}

// NewTerminalWidgetState 创建带行级字形排版缓存的原生 GPU VT 终端视口状态。
func NewTerminalWidgetState() *TerminalWidgetState {
	return &TerminalWidgetState{
		fontSize:  13,
		blinkBase: time.Now(),
		lineCache: map[uint64]cachedLinePaint{},
	}
}

// VTWidgetTarget 描述供 RenderVTWidgetPane 渲染的抽象终端会话视图目标（解耦 SSH/本地具体结构）。
type VTWidgetTarget struct {
	ID             string
	Kind           string
	Connected      bool
	Connecting     bool
	StatusText     string
	ShowTimestamps bool
	Session        *termemu.Session
	Widget         *TerminalWidgetState
}

// VTWidgetCallbacks 为独立 VT 终端视口注入交互、剪贴板、高亮、宏与上下文菜单回调。
type VTWidgetCallbacks struct {
	FontSize            float32
	ThemePreset         string
	CursorStyle         string
	CursorBlink         bool
	LogHighlightEnabled bool
	HighlightProfile    string
	CustomHighlight     []sshcore.HighlightRule
	CopyOnSelect        bool
	RightClickPaste     bool
	MiddleClickPaste    bool
	WordSeparators      string
	BackspaceMode       string
	TimeLoc             *time.Location
	DisableDesktop      bool

	OnFocus           func()
	OnDropFiles       func(files []string)
	OnCopySilent      func(text string)
	OnPaste           func()
	OnPasteText       func(text string)
	OnDispatchText    func(text string)
	OnDispatchRaw     func(data []byte)
	OnDispatchKey     func(ev uv.KeyPressEvent)
	OnGuardSubmit     func(ev uv.KeyPressEvent) bool
	OnRecordCommand   func(cmd string)
	OnTrackKey        func(ev ui.InputEvent)
	OnRecordMacroText func(text string)
	OnRecordMacroKey  func(ev ui.InputEvent)
	OnFontSizeChanged func(size float32)
	OnToggleSearch    func()
	OnOpenPalette     func()
	OnReconnect       func()
	OnAIDiagnose      func(selection string)
	OnAICommandGen    func()
	OnOpenWatch       func()
	OnExportText      func()
	OnToast           func(title, desc, kind string)
}

func (w *TerminalWidgetState) ensureMetrics(monoFont string) {
	if strings.TrimSpace(monoFont) == "" {
		monoFont = uikit.MonoFontFamily
	}
	if w.fontSize < 10 {
		w.fontSize = 13
	}
	if w.fontFamily != monoFont {
		w.fontFamily = monoFont
		w.cellW = 0
		w.cellH = 0
		clear(w.lineCache)
		w.lineCacheOrder = w.lineCacheOrder[:0]
	}
	if w.cellW > 0 && w.cellH > 0 {
		return
	}
	f := ui.Font{Family: monoFont, Size: w.fontSize, Weight: 400}
	mt := f.Metrics()
	gs := ui.Shape("M", f)
	cw := float32(8)
	if len(gs) > 0 && gs[0].Advance > 2 {
		cw = float32(math.Round(float64(gs[0].Advance)))
	}
	ch := float32(math.Ceil(float64(mt.Ascent + mt.Descent + mt.LineGap + 2)))
	if ch < w.fontSize+4 {
		ch = w.fontSize + 4
	}
	w.cellW = cw
	w.cellH = ch
	w.ascent = mt.Ascent + 1
}

// SetFontSize 更新视口字号并失效行字形排版缓存。
func (w *TerminalWidgetState) SetFontSize(sz float32) {
	if sz < 10 {
		sz = 10
	}
	if sz > 24 {
		sz = 24
	}
	if w.fontSize == sz {
		return
	}
	w.fontSize = sz
	w.cellW = 0
	w.cellH = 0
	clear(w.lineCache)
	w.lineCacheOrder = w.lineCacheOrder[:0]
}

func (w *TerminalWidgetState) timestampPrefixWidth(snap termemu.FrameSnapshot) float32 {
	if !w.showTimestamps || snap.AltScreen {
		return 0
	}
	w.ensureMetrics(w.fontFamily)
	return float32(termTimestampCols) * w.cellW
}

func (w *TerminalWidgetState) hitCell(x, y float32, snap termemu.FrameSnapshot) TermCellPos {
	w.ensureMetrics(w.fontFamily)
	tsPrefixW := w.timestampPrefixWidth(snap)
	col := int((x - termPadX - tsPrefixW) / w.cellW)
	row := int((y - termPadY) / w.cellH)
	if col < 0 {
		col = 0
	}
	if col >= snap.Cols && snap.Cols > 0 {
		col = snap.Cols - 1
	}
	if row < 0 {
		row = 0
	}
	if row >= snap.Rows && snap.Rows > 0 {
		row = snap.Rows - 1
	}
	absLine := (snap.ScrollbackLen - snap.ScrollOffset) + row
	if absLine < 0 {
		absLine = 0
	}
	return TermCellPos{Line: absLine, Col: col}
}

func (w *TerminalWidgetState) normalizedSel() (a, b TermCellPos, ok bool) {
	if !w.hasSel {
		return a, b, false
	}
	a, b = w.selAnchor, w.selHead
	if a.Line > b.Line || (a.Line == b.Line && a.Col > b.Col) {
		a, b = b, a
	}
	if a == b {
		return a, b, false
	}
	return a, b, true
}

func (w *TerminalWidgetState) normalizedRectSel() (minLine, maxLine, minCol, maxCol int, ok bool) {
	if !w.hasSel || w.selAnchor == w.selHead {
		return 0, 0, 0, 0, false
	}
	minLine, maxLine = w.selAnchor.Line, w.selHead.Line
	if minLine > maxLine {
		minLine, maxLine = maxLine, minLine
	}
	minCol, maxCol = w.selAnchor.Col, w.selHead.Col
	if minCol > maxCol {
		minCol, maxCol = maxCol, minCol
	}
	return minLine, maxLine, minCol, maxCol, true
}

func (w *TerminalWidgetState) selectionColsForAbsLine(absLine, maxCols int) (int, int, bool) {
	if w.rectSel {
		minLine, maxLine, minCol, maxCol, ok := w.normalizedRectSel()
		if !ok || absLine < minLine || absLine > maxLine {
			return 0, 0, false
		}
		start := max(0, minCol)
		end := min(maxCols, maxCol+1)
		if end <= start {
			return 0, 0, false
		}
		return start, end, true
	}
	a, b, ok := w.normalizedSel()
	if !ok || absLine < a.Line || absLine > b.Line {
		return 0, 0, false
	}
	start := 0
	end := maxCols
	if absLine == a.Line {
		start = a.Col
	}
	if absLine == b.Line {
		end = b.Col + 1
	}
	if end > maxCols {
		end = maxCols
	}
	if end <= start {
		return 0, 0, false
	}
	return start, end, true
}

// RenderVTWidgetPane 使用 MyGo Painter 在原生 GPU 画布上直接绘制 VT 终端网格。
func RenderVTWidgetPane(c *ui.Context, p uikit.Palette, target *VTWidgetTarget, focusedPane bool, cb VTWidgetCallbacks) {
	if target == nil || target.Widget == nil {
		return
	}
	w := target.Widget
	if cb.FontSize >= 10 && cb.FontSize <= 24 && w.fontSize != cb.FontSize {
		w.SetFontSize(cb.FontSize)
	}
	monoFont := p.Mono()
	w.ensureMetrics(monoFont)
	w.showTimestamps = target.ShowTimestamps
	w.timeLoc = cb.TimeLoc
	themePreset := cb.ThemePreset
	if themePreset == "" {
		themePreset = "auto"
	}
	tp := TerminalPaletteFor(p.Dark, themePreset)

	hlProfile := normalizeHighlightProfile(cb.HighlightProfile)
	hlSig := highlightRulesSignature(hlProfile, cb.CustomHighlight)
	if w.cachedHighlightSig != hlSig {
		clear(w.lineCache)
		w.lineCacheOrder = w.lineCacheOrder[:0]
		w.cachedHighlightSig = hlSig
	}

	var snap termemu.FrameSnapshot
	if target.Session != nil {
		snap = target.Session.Snapshot()
		w.lastSnap = snap
	}

	tsPrefixW := w.timestampPrefixWidth(snap)
	caretRect := ui.Rect{
		X: termPadX + tsPrefixW + float32(snap.CursorX)*w.cellW,
		Y: termPadY + float32(snap.CursorY)*w.cellH,
		W: max(w.cellW, 2),
		H: w.cellH,
	}

	box := ui.Box(c.Key("term-canvas-" + target.ID)).Bind(&w.Handle).
		Direction(ui.LeftToRight).
		Fill().Background(tp.Bg).Cursor(ui.CursorText).
		Focusable().TextCaret(caretRect).InputMethod(true).
		Clip()
	if w.PendingFocus {
		w.PendingFocus = false
		w.Handle.Focus()
	}

	dragOver := false
	if target.Kind == "ssh" && target.Connected && cb.OnDropFiles != nil {
		dragOver = box.FileDragOver()
		if dropped := box.DroppedFiles(); len(dropped) > 0 {
			cb.OnDropFiles(dropped)
		}
	}

	box.HandleInput(func(ev ui.InputEvent) bool {
		return handleVTInput(target, ev, cb)
	})

	box.ContextMenu(func(menu *ui.Menu) {
		buildVTContextMenu(menu, target, cb)
	})

	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		w.drawTerminal(pt, r, target, tp, p.Dark, themePreset, monoFont, focusedPane && w.Handle.Focused(c), cb.CursorStyle, cb.CursorBlink, cb.LogHighlightEnabled, hlProfile, hlSig, cb.CustomHighlight, dragOver)
	})
}

func buildVTContextMenu(menu *ui.Menu, target *VTWidgetTarget, cb VTWidgetCallbacks) {
	if target == nil || target.Widget == nil {
		return
	}
	w := target.Widget
	if cb.RightClickPaste && w.suppressRightClickMenu {
		return
	}
	selText, hasSel := w.SelectedText(target.Session)
	hasSess := target.Session != nil

	if menu.Item(i18n.T("t_ssh_ctx_copy")).Disabled(!hasSel).Chosen() {
		copySilentWithCB(selText, cb)
		w.hasSel = false
	}
	if menu.Item(i18n.T("t_ssh_ctx_paste")).Disabled(!hasSess).Chosen() {
		pasteWithCB(target, cb)
	}
	if cb.OnAIDiagnose != nil || cb.OnAICommandGen != nil {
		menu.Separator()
		if cb.OnAIDiagnose != nil && menu.Item(i18n.T("t_ssh_ctx_ai_diagnose")).Disabled(!hasSess).Chosen() {
			cb.OnAIDiagnose(selText)
		}
		if cb.OnAICommandGen != nil && menu.Item(i18n.T("t_ssh_ctx_ai_cmdgen")).Chosen() {
			cb.OnAICommandGen()
		}
	}
	menu.Separator()
	if cb.OnOpenWatch != nil && menu.Item(i18n.T("t_ssh_ctx_watch")).Disabled(!hasSess).Chosen() {
		cb.OnOpenWatch()
	}
	paused := hasSess && target.Session.IsPaused()
	freezeLbl := i18n.T("t_ssh_ctx_freeze")
	if paused {
		freezeLbl = i18n.T("t_ssh_ctx_resume")
	}
	if menu.Item(freezeLbl).Disabled(!hasSess).Chosen() {
		target.Session.SetPaused(!paused)
	}
	menu.Separator()
	if menu.Item(i18n.T("t_ssh_ctx_reset")).Disabled(!hasSess).Chosen() {
		target.Session.ResetTerminal()
	}
	if menu.Item(i18n.T("t_ssh_ctx_clear_scrollback")).Disabled(!hasSess).Chosen() {
		target.Session.ClearScrollback()
	}
	if cb.OnExportText != nil && menu.Item(i18n.T("t_ssh_ctx_export_text")).Disabled(!hasSess).Chosen() {
		cb.OnExportText()
	}
}

func (w *TerminalWidgetState) drawTerminal(pt *ui.Painter, r ui.Rect, target *VTWidgetTarget, tp TermThemePalette, dark bool, themeKey, monoFont string, hasFocus bool, cursorPref string, cursorBlink bool, hlEnabled bool, hlProfile, hlSig string, customRules []sshcore.HighlightRule, dragOver bool) {
	w.ensureMetrics(monoFont)
	pt.Fill(r, tp.Bg, 0)

	snap := w.lastSnap
	if target.Session != nil && len(snap.Lines) == 0 {
		snap = target.Session.Snapshot()
		w.lastSnap = snap
	}

	tsPrefixW := float32(0)
	if target.ShowTimestamps && !snap.AltScreen {
		tsPrefixW = float32(termTimestampCols) * w.cellW
	}

	availW := r.W - termPadX*2 - tsPrefixW - termScrollbarW - 2
	availH := r.H - termPadY*2
	if availW > w.cellW*10 && availH > w.cellH*4 {
		newCols := int(availW / w.cellW)
		newRows := int(availH / w.cellH)
		if newCols != w.lastCols || newRows != w.lastRows {
			w.lastCols = newCols
			w.lastRows = newRows
			w.lastW = r.W
			w.lastH = r.H
			if target.Session != nil {
				target.Session.Resize(newCols, newRows)
			}
		}
	}

	if target.Session == nil {
		msg := target.StatusText
		if msg == "" {
			msg = i18n.T("t_terminal_widget_connecting")
		}
		pt.Text(r.X+16, r.Y+24, msg, 13, tp.Fg)
		return
	}

	originX := r.X + termPadX + tsPrefixW

	var searchByLine map[int][]int
	if len(w.SearchMatches) > 0 {
		searchByLine = make(map[int][]int, 16)
		for idx, mt := range w.SearchMatches {
			searchByLine[mt.AbsLine] = append(searchByLine[mt.AbsLine], idx)
		}
	}

	baseFont := ui.Font{Family: w.fontFamily, Size: w.fontSize, Weight: 400}
	boldFont := ui.Font{Family: w.fontFamily, Size: w.fontSize, Weight: 700}

	loc := w.timeLoc
	if loc == nil {
		loc = time.Local
	}
	tsCol := tp.Fg.Alpha(0.42)
	if tsPrefixW > 0 {
		sepX := originX - w.cellW*0.5
		pt.Line(sepX, r.Y+termPadY, sepX, r.Y+r.H-termPadY, 1, tp.Fg.Alpha(0.10))
	}
	var prevTSSec int64 = -1
	var prevTSGlyphs []ui.Glyph

	for rowIdx, line := range snap.Lines {
		rowY := r.Y + termPadY + float32(rowIdx)*w.cellH
		if rowY > r.Y+r.H {
			break
		}
		baselineY := rowY + w.ascent

		if tsPrefixW > 0 && line.Timestamp > 0 {
			sec := line.Timestamp / 1000
			if sec != prevTSSec || len(prevTSGlyphs) == 0 {
				tsStr := time.UnixMilli(line.Timestamp).In(loc).Format("[15:04:05]")
				gs := ui.Shape(tsStr, baseFont)
				for i := range gs {
					gs[i].X = float32(gs[i].Cluster) * w.cellW
				}
				prevTSSec = sec
				prevTSGlyphs = gs
			}
			pt.Glyphs(prevTSGlyphs, r.X+termPadX, baselineY, tsCol)
		}

		runStart := -1
		var runBg ui.Color
		flushBg := func(endCol int) {
			if runStart >= 0 && endCol > runStart {
				bgRect := ui.Rect{
					X: originX + float32(runStart)*w.cellW,
					Y: rowY,
					W: float32(endCol-runStart) * w.cellW,
					H: w.cellH,
				}
				pt.Fill(bgRect, runBg, 0)
			}
			runStart = -1
		}
		for col, cell := range line.Cells {
			fg := ResolveTermColor(cell.Fg, tp.Fg, tp)
			bg := ResolveTermColor(cell.Bg, tp.Bg, tp)
			hasCustomBg := !cell.Bg.Default
			if cell.Reverse {
				fg, bg = bg, fg
				hasCustomBg = true
			}
			_ = fg
			if hasCustomBg {
				if runStart >= 0 && runBg == bg {
					continue
				}
				flushBg(col)
				runStart = col
				runBg = bg
			} else {
				flushBg(col)
			}
		}
		flushBg(len(line.Cells))

		cached := w.cachedRunsForLine(line, tp, dark, themeKey, hlEnabled && !snap.AltScreen, hlProfile, hlSig, customRules, baseFont, boldFont)
		for _, hbg := range cached.hlBgs {
			pt.Fill(ui.Rect{
				X: originX + float32(hbg.startCol)*w.cellW,
				Y: rowY,
				W: float32(hbg.endCol-hbg.startCol) * w.cellW,
				H: w.cellH,
			}, hbg.color, 2)
		}

		if searchByLine != nil {
			for _, mIdx := range searchByLine[line.AbsIndex] {
				mt := w.SearchMatches[mIdx]
				colBg := tp.SearchBg
				if mIdx == w.SearchCurrent {
					colBg = tp.SearchCur
				}
				pt.Fill(ui.Rect{
					X: originX + float32(mt.StartCol)*w.cellW,
					Y: rowY,
					W: float32(max(1, mt.EndCol-mt.StartCol)) * w.cellW,
					H: w.cellH,
				}, colBg, 2)
			}
		}

		if s0, s1, ok := w.selectionColsForAbsLine(line.AbsIndex, len(line.Cells)); ok {
			pt.Fill(ui.Rect{
				X: originX + float32(s0)*w.cellW,
				Y: rowY,
				W: float32(s1-s0) * w.cellW,
				H: w.cellH,
			}, tp.Selection, 2)
		}

		for _, gr := range cached.runs {
			pt.Glyphs(gr.glyphs, originX+gr.x, baselineY, gr.color)
		}

		for _, sp := range cached.urlSpans {
			x0 := originX + float32(sp[0])*w.cellW
			x1 := originX + float32(sp[1])*w.cellW
			pt.Line(x0, rowY+w.cellH-1.5, x1, rowY+w.cellH-1.5, 1, tp.Ansi16[6].Alpha(0.75))
		}

		for col, cell := range line.Cells {
			if !cell.Underline && !cell.Strike && cell.LinkURL == "" {
				continue
			}
			fg := ResolveTermColor(cell.Fg, tp.Fg, tp)
			if cell.Reverse {
				fg = ResolveTermColor(cell.Bg, tp.Bg, tp)
			}
			spanW := float32(max(1, cell.Width)) * w.cellW
			cx := originX + float32(col)*w.cellW
			if cell.Underline || cell.LinkURL != "" {
				pt.Line(cx, rowY+w.cellH-1.5, cx+spanW, rowY+w.cellH-1.5, 1, fg)
			}
			if cell.Strike {
				pt.Line(cx, rowY+w.cellH*0.52, cx+spanW, rowY+w.cellH*0.52, 1, fg)
			}
		}
	}

	if snap.CursorVisible && snap.CursorY >= 0 && snap.CursorY < snap.Rows && snap.CursorX >= 0 && snap.CursorX < snap.Cols {
		cx := originX + float32(snap.CursorX)*w.cellW
		cy := r.Y + termPadY + float32(snap.CursorY)*w.cellH
		showCursor := true
		if hasFocus && cursorBlink {
			phase := pt.Now().Sub(w.blinkBase)
			if phase < 0 {
				phase = 0
			}
			showCursor = (phase/termBlinkInterval)%2 == 0
			pt.After(termBlinkInterval - phase%termBlinkInterval)
		}
		if showCursor {
			if !hasFocus {
				pt.Stroke(ui.Rect{X: cx, Y: cy, W: w.cellW, H: w.cellH}, tp.Cursor.Alpha(0.75), 1, 1)
			} else {
				effectiveStyle := snap.CursorStyle
				switch cursorPref {
				case "underline":
					effectiveStyle = vt.CursorUnderline
				case "bar":
					effectiveStyle = vt.CursorBar
				case "block":
					effectiveStyle = vt.CursorBlock
				}
				switch effectiveStyle {
				case vt.CursorUnderline:
					pt.Fill(ui.Rect{X: cx, Y: cy + w.cellH - 2, W: w.cellW, H: 2}, tp.Cursor, 0)
				case vt.CursorBar:
					pt.Fill(ui.Rect{X: cx, Y: cy + 1, W: 2, H: w.cellH - 2}, tp.Cursor, 0)
				default:
					pt.Fill(ui.Rect{X: cx, Y: cy, W: w.cellW, H: w.cellH}, tp.Cursor.Alpha(0.85), 1)
					if snap.CursorY < len(snap.Lines) && snap.CursorX < len(snap.Lines[snap.CursorY].Cells) {
						ch := snap.Lines[snap.CursorY].Cells[snap.CursorX].Text
						if ch != "" && ch != " " {
							gs := ui.Shape(ch, baseFont)
							pt.Glyphs(gs, cx, cy+w.ascent, tp.CursorFg)
						}
					}
				}
			}
		}
	}

	if w.preeditText != "" && snap.CursorY >= 0 && snap.CursorY < snap.Rows {
		px := originX + float32(snap.CursorX)*w.cellW
		py := r.Y + termPadY + float32(snap.CursorY)*w.cellH
		imeFont := ui.Font{Family: w.fontFamily, Size: w.fontSize, Weight: 500}
		gs := ui.Shape(w.preeditText, imeFont)
		boxW := float32(len([]rune(w.preeditText)))*w.cellW + 8
		if len(gs) > 0 {
			last := gs[len(gs)-1]
			if last.X+last.Advance+8 > boxW {
				boxW = last.X + last.Advance + 8
			}
		}
		if px+boxW > r.X+r.W-4 {
			px = max(r.X+4, r.X+r.W-boxW-4)
		}
		imeRect := ui.Rect{X: px, Y: py, W: boxW, H: w.cellH}
		pt.Fill(imeRect, ui.Hex("#1E293B"), 3)
		pt.Stroke(imeRect, tp.Cursor, 3, 1)
		pt.Glyphs(gs, px+4, py+w.ascent, ui.Hex("#F8FAFC"))
		pt.Line(px+3, py+w.cellH-1.5, px+boxW-3, py+w.cellH-1.5, 1.5, tp.Cursor)
	}

	if snap.ScrollbackLen > 0 && !snap.AltScreen {
		total := float32(snap.ScrollbackLen + snap.Rows)
		trackH := r.H - 8
		if trackH > 20 && total > 0 {
			thumbH := max(22, trackH*(float32(snap.Rows)/total))
			ratio := 1 - float32(snap.ScrollOffset)/float32(snap.ScrollbackLen)
			thumbY := r.Y + 4 + (trackH-thumbH)*ratio
			trackX := r.X + r.W - termScrollbarW - 2
			pt.Fill(ui.Rect{X: trackX, Y: r.Y + 4, W: termScrollbarW - 2, H: trackH}, ui.RGBA(255, 255, 255, 0.06), 3)
			pt.Fill(ui.Rect{X: trackX, Y: thumbY, W: termScrollbarW - 2, H: thumbH}, ui.RGBA(148, 163, 184, 0.45), 3)
		}
	}

	if dragOver {
		pt.Fill(r, tp.Cursor.Alpha(0.10), 0)
		pt.Stroke(ui.Rect{X: r.X + 3, Y: r.Y + 3, W: r.W - 6, H: r.H - 6}, tp.Cursor, 6, 2)
	}
}

func (w *TerminalWidgetState) cachedRunsForLine(line termemu.SnapshotLine, tp TermThemePalette, dark bool, themeKey string, hlEnabled bool, hlProfile, hlSig string, customRules []sshcore.HighlightRule, baseFont, boldFont ui.Font) cachedLinePaint {
	if cached, ok := w.lineCache[line.Hash]; ok && cached.fontSize == w.fontSize && cached.dark == dark && cached.themeKey == themeKey && cached.hlEnabled == hlEnabled && cached.hlSig == hlSig && cached.fontFamily == w.fontFamily {
		return cached
	}

	var customHL []CustomCellHighlight
	var urlSpans [][2]int
	var hlBgs []cachedHighlightBg
	if hlEnabled {
		customHL = ComputeLineCustomHighlights(line.Cells, hlProfile, customRules, tp)
		if customHL != nil {
			urlStart := -1
			bgStart := -1
			var bgColor ui.Color
			flushHLBg := func(endCol int) {
				if bgStart >= 0 && endCol > bgStart {
					hlBgs = append(hlBgs, cachedHighlightBg{startCol: bgStart, endCol: endCol, color: bgColor})
				}
				bgStart = -1
			}
			for i, hl := range customHL {
				if hl.isURL {
					if urlStart < 0 {
						urlStart = i
					}
				} else if urlStart >= 0 {
					urlSpans = append(urlSpans, [2]int{urlStart, i})
					urlStart = -1
				}
				if hl.hasBg {
					if bgStart >= 0 && bgColor == hl.bg {
						continue
					}
					flushHLBg(i)
					bgStart = i
					bgColor = hl.bg
				} else {
					flushHLBg(i)
				}
			}
			if urlStart >= 0 {
				urlSpans = append(urlSpans, [2]int{urlStart, len(customHL)})
			}
			flushHLBg(len(customHL))
		}
	}

	cellColor := func(idx int, cell termemu.SnapshotCell) ui.Color {
		fg := ResolveTermColor(cell.Fg, tp.Fg, tp)
		if cell.Reverse {
			fg = ResolveTermColor(cell.Bg, tp.Bg, tp)
		} else if customHL != nil && idx < len(customHL) && customHL[idx].hasFg {
			fg = customHL[idx].fg
		}
		if cell.Faint {
			fg = fg.Alpha(0.62)
		}
		return fg
	}
	cellBold := func(idx int, cell termemu.SnapshotCell) bool {
		if cell.Bold {
			return true
		}
		return customHL != nil && idx < len(customHL) && customHL[idx].bold
	}

	var runs []cachedGlyphRun
	col := 0
	n := len(line.Cells)
	for col < n {
		cell := line.Cells[col]
		if cell.Width == 0 || cell.Text == "" || cell.Text == " " {
			col++
			continue
		}
		fg := cellColor(col, cell)
		isBold := cellBold(col, cell)
		f := baseFont
		if isBold {
			f = boldFont
		}
		if cell.Italic {
			f.Italic = true
		}

		if cell.Width == 1 && isPlainASCII(cell.Text) {
			startCol := col
			var sb strings.Builder
			for col < n {
				c2 := line.Cells[col]
				if c2.Width != 1 || !isPlainASCII(c2.Text) {
					break
				}
				fg2 := cellColor(col, c2)
				b2 := cellBold(col, c2)
				if fg2 != fg || b2 != isBold || c2.Italic != cell.Italic {
					break
				}
				sb.WriteString(c2.Text)
				col++
			}
			txt := sb.String()
			gs := ui.Shape(txt, f)
			for i := range gs {
				gs[i].X = float32(gs[i].Cluster) * w.cellW
			}
			runs = append(runs, cachedGlyphRun{
				glyphs: gs,
				x:      float32(startCol) * w.cellW,
				color:  fg,
			})
			continue
		}

		gs := ui.Shape(cell.Text, f)
		runs = append(runs, cachedGlyphRun{
			glyphs: gs,
			x:      float32(col) * w.cellW,
			color:  fg,
		})
		step := cell.Width
		if step < 1 {
			step = 1
		}
		col += step
	}

	entry := cachedLinePaint{
		hash:       line.Hash,
		dark:       dark,
		themeKey:   themeKey,
		hlEnabled:  hlEnabled,
		hlSig:      hlSig,
		fontSize:   w.fontSize,
		fontFamily: w.fontFamily,
		runs:       runs,
		hlBgs:      hlBgs,
		urlSpans:   urlSpans,
	}
	if len(w.lineCache) >= termGlyphCacheCap && len(w.lineCacheOrder) > 0 {
		evict := w.lineCacheOrder[0]
		w.lineCacheOrder = w.lineCacheOrder[1:]
		delete(w.lineCache, evict)
	}
	w.lineCache[line.Hash] = entry
	w.lineCacheOrder = append(w.lineCacheOrder, line.Hash)
	return entry
}

func isPlainASCII(s string) bool {
	if len(s) != 1 {
		return false
	}
	b := s[0]
	return b >= 0x21 && b <= 0x7e
}

func copySilentWithCB(value string, cb VTWidgetCallbacks) {
	if value == "" {
		return
	}
	if cb.OnCopySilent != nil {
		cb.OnCopySilent(value)
		return
	}
	if !cb.DisableDesktop {
		mygo.Clipboard.WriteText(value)
	}
}

func pasteWithCB(target *VTWidgetTarget, cb VTWidgetCallbacks) {
	if cb.OnPaste != nil {
		cb.OnPaste()
		return
	}
	if target == nil || target.Session == nil || cb.DisableDesktop {
		return
	}
	txt := mygo.Clipboard.ReadText()
	if txt == "" {
		return
	}
	if cb.OnPasteText != nil {
		cb.OnPasteText(txt)
	} else {
		target.Session.Paste(txt)
	}
}

func handleVTInput(target *VTWidgetTarget, ev ui.InputEvent, cb VTWidgetCallbacks) bool {
	if target == nil || target.Widget == nil {
		return false
	}
	w := target.Widget
	w.blinkBase = ev.Time

	switch ev.Kind {
	case ui.InputPointerDown:
		if cb.OnFocus != nil {
			cb.OnFocus()
		}
		if ev.Button == 1 {
			shift := ev.Mods&ui.Shift != 0
			if cb.RightClickPaste && !shift {
				w.suppressRightClickMenu = true
				if text, ok := w.SelectedText(target.Session); ok {
					copySilentWithCB(text, cb)
					w.hasSel = false
					return true
				}
				pasteWithCB(target, cb)
				return true
			}
			w.suppressRightClickMenu = false
			return false
		}
		if ev.Button == 2 {
			if cb.MiddleClickPaste {
				pasteWithCB(target, cb)
			}
			return true
		}
		if ev.Button == 0 && target.Session != nil {
			pos := w.hitCell(ev.X, ev.Y, w.lastSnap)
			if ev.Mods&ui.Ctrl != 0 {
				if rawURL := DetectURLAtPosition(w.lastSnap, pos); rawURL != "" {
					if !cb.DisableDesktop {
						if err := registry.OpenURL(rawURL); err != nil {
							if cb.OnToast != nil {
								cb.OnToast(i18n.T("t_ssh_sftp_op_failed"), err.Error(), "error")
							}
							return true
						}
					}
					if cb.OnToast != nil {
						cb.OnToast(i18n.T("t_ssh_toast_url_opened"), rawURL, "info")
					}
					return true
				}
			}
			if ev.Clicks == 2 {
				w.SelectWordAt(pos, w.lastSnap, cb.WordSeparators)
				if cb.CopyOnSelect {
					if text, ok := w.SelectedText(target.Session); ok {
						copySilentWithCB(text, cb)
					}
				}
				return true
			}
			w.selecting = true
			w.rectSel = ev.Mods&ui.Alt != 0
			w.hasSel = false
			w.selAnchor = pos
			w.selHead = pos
			return true
		}
		return true

	case ui.InputPointerMove:
		if w.selecting && ev.Button == 0 {
			if ev.Mods&ui.Alt != 0 {
				w.rectSel = true
			}
			pos := w.hitCell(ev.X, ev.Y, w.lastSnap)
			w.selHead = pos
			w.hasSel = pos != w.selAnchor
			return true
		}
		return false

	case ui.InputPointerUp:
		if ev.Button == 1 && w.suppressRightClickMenu {
			return true
		}
		if w.selecting {
			w.selecting = false
			if cb.CopyOnSelect {
				if text, ok := w.SelectedText(target.Session); ok {
					copySilentWithCB(text, cb)
				}
			}
			return true
		}
		return false

	case ui.InputScroll:
		if ev.Mods&ui.Ctrl != 0 {
			if ev.DY == 0 {
				return true
			}
			nextSz := w.fontSize
			if ev.DY < 0 {
				nextSz = min(float32(24), nextSz+1)
			} else {
				nextSz = max(float32(10), nextSz-1)
			}
			if nextSz != w.fontSize {
				w.SetFontSize(nextSz)
				if cb.OnFontSizeChanged != nil {
					cb.OnFontSizeChanged(nextSz)
				}
			}
			return true
		}
		if target.Session == nil {
			return false
		}
		lines := int(math.Round(float64(-ev.DY / 24)))
		if lines == 0 {
			if ev.DY < 0 {
				lines = 3
			} else if ev.DY > 0 {
				lines = -3
			}
		}
		if w.lastSnap.AltScreen {
			btn := vt.MouseWheelUp
			if lines < 0 {
				btn = vt.MouseWheelDown
			}
			pos := w.hitCell(ev.X, ev.Y, w.lastSnap)
			target.Session.SendMouse(vt.MouseWheel{
				X:      pos.Col,
				Y:      max(0, pos.Line-w.lastSnap.ScrollbackLen),
				Button: btn,
			})
			return true
		}
		target.Session.ScrollBy(lines)
		return true

	case ui.InputCompose:
		w.preeditText = ev.Text
		w.preeditCaret = ev.Caret
		return true

	case ui.InputText:
		w.preeditText = ""
		if ev.Text == "" {
			return false
		}
		w.hasSel = false
		if cb.OnRecordMacroText != nil {
			cb.OnRecordMacroText(ev.Text)
		}
		if strings.ContainsAny(ev.Text, "\r\n") {
			if cb.OnPasteText != nil {
				cb.OnPasteText(ev.Text)
			} else if target.Session != nil {
				target.Session.Paste(ev.Text)
			}
		} else {
			if cb.OnDispatchText != nil {
				cb.OnDispatchText(ev.Text)
			} else if target.Session != nil {
				target.Session.SendText(ev.Text)
			}
		}
		return true

	case ui.InputCommand:
		switch ev.Text {
		case "copy":
			if text, ok := w.SelectedText(target.Session); ok {
				copySilentWithCB(text, cb)
				w.hasSel = false
				return true
			}
		case "paste", "pasteAndMatchStyle":
			pasteWithCB(target, cb)
			return true
		}
		return false

	case ui.InputKeyDown:
		return handleVTKeyDown(target, ev, cb)
	}
	return false
}

// SelectedText 提取当前流式选区或矩形列选文本。
func (w *TerminalWidgetState) SelectedText(sess *termemu.Session) (string, bool) {
	if sess == nil {
		return "", false
	}
	if w.rectSel {
		minLine, maxLine, minCol, maxCol, ok := w.normalizedRectSel()
		if !ok {
			return "", false
		}
		var sb strings.Builder
		for line := minLine; line <= maxLine; line++ {
			sb.WriteString(sess.ExtractText(line, minCol, line, maxCol))
			if line < maxLine {
				sb.WriteByte('\n')
			}
		}
		txt := sb.String()
		if txt == "" {
			return "", false
		}
		return txt, true
	}
	a, b, ok := w.normalizedSel()
	if !ok {
		return "", false
	}
	txt := sess.ExtractText(a.Line, a.Col, b.Line, b.Col)
	if txt == "" {
		return "", false
	}
	return txt, true
}

// SelectWordAt 按自定义分词符双击选中路径、IP:Port 或标识符。
func (w *TerminalWidgetState) SelectWordAt(pos TermCellPos, snap termemu.FrameSnapshot, separators string) {
	w.rectSel = false
	rowIdx := pos.Line - (snap.ScrollbackLen - snap.ScrollOffset)
	if rowIdx < 0 || rowIdx >= len(snap.Lines) {
		return
	}
	cells := snap.Lines[rowIdx].Cells
	if pos.Col < 0 || pos.Col >= len(cells) {
		return
	}
	if separators == "" {
		separators = defaultSSHWordSeparators
	}
	isWord := func(idx int) bool {
		if idx < 0 || idx >= len(cells) {
			return false
		}
		t := cells[idx].Text
		if t == "" {
			return false
		}
		for _, r := range t {
			if unicode.IsSpace(r) || strings.ContainsRune(separators, r) {
				return false
			}
		}
		return true
	}
	if !isWord(pos.Col) {
		return
	}
	l, r := pos.Col, pos.Col
	for l > 0 && isWord(l-1) {
		l--
	}
	for r+1 < len(cells) && isWord(r+1) {
		r++
	}
	w.selAnchor = TermCellPos{Line: pos.Line, Col: l}
	w.selHead = TermCellPos{Line: pos.Line, Col: r}
	w.hasSel = true
}

func isVTSubmission(k uv.KeyPressEvent) bool {
	if k.Code == vt.KeyEnter {
		return true
	}
	return k.Mod&vt.ModCtrl != 0 && (k.Code == 'j' || k.Code == 'm')
}

func handleVTKeyDown(target *VTWidgetTarget, ev ui.InputEvent, cb VTWidgetCallbacks) bool {
	w := target.Widget
	ctrl := ev.Mods&ui.Ctrl != 0
	shift := ev.Mods&ui.Shift != 0
	alt := ev.Mods&ui.Alt != 0

	if ctrl && shift && ev.Key == ui.KeyC {
		if text, ok := w.SelectedText(target.Session); ok {
			copySilentWithCB(text, cb)
			w.hasSel = false
		}
		return true
	}
	if (ctrl && shift && ev.Key == ui.KeyV) || (shift && ev.Key == ui.KeyInsert) {
		pasteWithCB(target, cb)
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyC {
		if text, ok := w.SelectedText(target.Session); ok {
			copySilentWithCB(text, cb)
			w.hasSel = false
			return true
		}
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyEqual {
		nextSz := min(float32(24), w.fontSize+1)
		w.SetFontSize(nextSz)
		if cb.OnFontSizeChanged != nil {
			cb.OnFontSizeChanged(nextSz)
		}
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyMinus {
		nextSz := max(float32(10), w.fontSize-1)
		w.SetFontSize(nextSz)
		if cb.OnFontSizeChanged != nil {
			cb.OnFontSizeChanged(nextSz)
		}
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.Key0 {
		w.SetFontSize(13)
		if cb.OnFontSizeChanged != nil {
			cb.OnFontSizeChanged(13)
		}
		return true
	}
	if ctrl && shift && ev.Key == ui.KeyF && cb.OnToggleSearch != nil {
		cb.OnToggleSearch()
		return true
	}
	if ctrl && shift && ev.Key == ui.KeyP && cb.OnOpenPalette != nil {
		cb.OnOpenPalette()
		return true
	}
	if !target.Connected && !target.Connecting && !ctrl && !shift && !alt && ev.Key == ui.KeyEnter && cb.OnReconnect != nil {
		cb.OnReconnect()
		return true
	}
	if shift && !ctrl && !alt && ev.Key == ui.KeyPageUp && target.Session != nil {
		target.Session.ScrollBy(max(5, w.lastRows-2))
		return true
	}
	if shift && !ctrl && !alt && ev.Key == ui.KeyPageDown && target.Session != nil {
		target.Session.ScrollBy(-max(5, w.lastRows-2))
		return true
	}

	submitKey, hasKey := MygoKeyToUVKey(ev)
	isSubmit := hasKey && isVTSubmission(submitKey)
	if isSubmit && cb.OnGuardSubmit != nil && cb.OnGuardSubmit(submitKey) {
		return true
	}

	if isSubmit {
		if cb.OnRecordCommand != nil && target.Session != nil {
			snap := target.Session.Snapshot()
			prompt, cmd, ok := ExtractTerminalPromptAndCommand(snap)
			if ok && !isSensitiveTerminalPrompt(prompt) && !isMaskedSecretEcho(cmd) && !IsSensitiveCommandText(cmd) {
				cb.OnRecordCommand(cmd)
			}
		}
	} else if cb.OnTrackKey != nil {
		cb.OnTrackKey(ev)
	}

	if ev.Key == ui.KeyBackspace && !ctrl && !alt && cb.BackspaceMode == "ctrl_h" {
		w.hasSel = false
		if cb.OnRecordMacroKey != nil {
			cb.OnRecordMacroKey(ev)
		}
		if cb.OnDispatchRaw != nil {
			cb.OnDispatchRaw([]byte{0x08})
		} else if target.Session != nil {
			target.Session.SendRaw([]byte{0x08})
		}
		return true
	}

	if kev, ok := MygoKeyToUVKey(ev); ok {
		w.hasSel = false
		if cb.OnRecordMacroKey != nil {
			cb.OnRecordMacroKey(ev)
		}
		if cb.OnDispatchKey != nil {
			cb.OnDispatchKey(kev)
		} else if target.Session != nil {
			target.Session.SendKey(kev)
		}
		return true
	}
	return false
}

// MacroKeyNameFromInput 将键盘事件转换为标准宏按键名。
func MacroKeyNameFromInput(ev ui.InputEvent) string {
	ctrl := ev.Mods&ui.Ctrl != 0
	shift := ev.Mods&ui.Shift != 0
	alt := ev.Mods&ui.Alt != 0
	if !ctrl && !alt {
		switch ev.Key {
		case ui.KeyEnter:
			return "enter"
		case ui.KeyTab:
			if shift {
				return "shift+tab"
			}
			return "tab"
		case ui.KeyBackspace:
			return "backspace"
		case ui.KeyDelete:
			return "delete"
		case ui.KeyEscape:
			return "esc"
		case ui.KeyUp:
			return "up"
		case ui.KeyDown:
			return "down"
		case ui.KeyLeft:
			return "left"
		case ui.KeyRight:
			return "right"
		case ui.KeyHome:
			return "home"
		case ui.KeyEnd:
			return "end"
		case ui.KeyPageUp:
			return "pgup"
		case ui.KeyPageDown:
			return "pgdn"
		}
	}
	if ctrl && !alt {
		if r, ok := keyToLowerRune(ev.Key); ok && r >= 'a' && r <= 'z' {
			return "ctrl+" + string(r)
		}
		switch ev.Key {
		case ui.KeyBracketLeft:
			return "ctrl+["
		case ui.KeyBackslash:
			return "ctrl+\\"
		case ui.KeyBracketRight:
			return "ctrl+]"
		}
	}
	return ""
}

// MygoKeyToUVKey 将 MyGo 键盘事件编码为 Ultraviolet / VT 键位事件。
func MygoKeyToUVKey(ev ui.InputEvent) (uv.KeyPressEvent, bool) {
	var mod uv.KeyMod
	if ev.Mods&ui.Shift != 0 {
		mod |= vt.ModShift
	}
	if ev.Mods&ui.Alt != 0 {
		mod |= vt.ModAlt
	}
	if ev.Mods&ui.Ctrl != 0 {
		mod |= vt.ModCtrl
	}

	switch ev.Key {
	case ui.KeyEnter:
		return uv.KeyPressEvent{Code: vt.KeyEnter, Mod: mod}, true
	case ui.KeyBackspace:
		return uv.KeyPressEvent{Code: vt.KeyBackspace, Mod: mod}, true
	case ui.KeyTab:
		return uv.KeyPressEvent{Code: vt.KeyTab, Mod: mod}, true
	case ui.KeyEscape:
		return uv.KeyPressEvent{Code: vt.KeyEscape, Mod: mod}, true
	case ui.KeyUp:
		return uv.KeyPressEvent{Code: vt.KeyUp, Mod: mod}, true
	case ui.KeyDown:
		return uv.KeyPressEvent{Code: vt.KeyDown, Mod: mod}, true
	case ui.KeyLeft:
		return uv.KeyPressEvent{Code: vt.KeyLeft, Mod: mod}, true
	case ui.KeyRight:
		return uv.KeyPressEvent{Code: vt.KeyRight, Mod: mod}, true
	case ui.KeyHome:
		return uv.KeyPressEvent{Code: vt.KeyHome, Mod: mod}, true
	case ui.KeyEnd:
		return uv.KeyPressEvent{Code: vt.KeyEnd, Mod: mod}, true
	case ui.KeyInsert:
		return uv.KeyPressEvent{Code: vt.KeyInsert, Mod: mod}, true
	case ui.KeyDelete:
		return uv.KeyPressEvent{Code: vt.KeyDelete, Mod: mod}, true
	case ui.KeyPageUp:
		return uv.KeyPressEvent{Code: vt.KeyPgUp, Mod: mod}, true
	case ui.KeyPageDown:
		return uv.KeyPressEvent{Code: vt.KeyPgDown, Mod: mod}, true
	case ui.KeyF1:
		return uv.KeyPressEvent{Code: vt.KeyF1, Mod: mod}, true
	case ui.KeyF2:
		return uv.KeyPressEvent{Code: vt.KeyF2, Mod: mod}, true
	case ui.KeyF3:
		return uv.KeyPressEvent{Code: vt.KeyF3, Mod: mod}, true
	case ui.KeyF4:
		return uv.KeyPressEvent{Code: vt.KeyF4, Mod: mod}, true
	case ui.KeyF5:
		return uv.KeyPressEvent{Code: vt.KeyF5, Mod: mod}, true
	case ui.KeyF6:
		return uv.KeyPressEvent{Code: vt.KeyF6, Mod: mod}, true
	case ui.KeyF7:
		return uv.KeyPressEvent{Code: vt.KeyF7, Mod: mod}, true
	case ui.KeyF8:
		return uv.KeyPressEvent{Code: vt.KeyF8, Mod: mod}, true
	case ui.KeyF9:
		return uv.KeyPressEvent{Code: vt.KeyF9, Mod: mod}, true
	case ui.KeyF10:
		return uv.KeyPressEvent{Code: vt.KeyF10, Mod: mod}, true
	case ui.KeyF11:
		return uv.KeyPressEvent{Code: vt.KeyF11, Mod: mod}, true
	case ui.KeyF12:
		return uv.KeyPressEvent{Code: vt.KeyF12, Mod: mod}, true
	}

	if ev.Mods&(ui.Ctrl|ui.Alt) != 0 {
		if r, ok := keyToLowerRune(ev.Key); ok {
			return uv.KeyPressEvent{Code: r, Mod: mod}, true
		}
		if ev.Key == ui.KeySpace && ev.Mods&ui.Ctrl != 0 {
			return uv.KeyPressEvent{Code: vt.KeySpace, Mod: mod}, true
		}
		if ev.Key == ui.KeyBracketLeft && ev.Mods&ui.Ctrl != 0 {
			return uv.KeyPressEvent{Code: '[', Mod: mod}, true
		}
		if ev.Key == ui.KeyBracketRight && ev.Mods&ui.Ctrl != 0 {
			return uv.KeyPressEvent{Code: ']', Mod: mod}, true
		}
		if ev.Key == ui.KeyBackslash && ev.Mods&ui.Ctrl != 0 {
			return uv.KeyPressEvent{Code: '\\', Mod: mod}, true
		}
	}
	return uv.KeyPressEvent{}, false
}

func keyToLowerRune(k ui.Key) (rune, bool) {
	if k >= ui.KeyA && k <= ui.KeyZ {
		return rune('a' + (k - ui.KeyA)), true
	}
	if k >= ui.Key0 && k <= ui.Key9 {
		return rune('0' + (k - ui.Key0)), true
	}
	return 0, false
}
