package ui

import (
	"agent_deck/internal/core/uikit"
	"math"
	"strings"
	"time"
	"unicode"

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

// termThemePalette 定义护眼日夜双模式终端 16 色与画布基础色
type termThemePalette struct {
	Bg        ui.Color
	Fg        ui.Color
	Cursor    ui.Color
	CursorFg  ui.Color
	Selection ui.Color
	SearchBg  ui.Color
	SearchCur ui.Color
	Ansi16    [16]ui.Color
}

func terminalPaletteFor(dark bool, preset string) termThemePalette {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "tokyonight":
		return termThemePalette{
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
		return termThemePalette{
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
		return termThemePalette{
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
		return termThemePalette{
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
		// 柔和日间护眼深墨蓝终端背景，避免全白终端伤眼且保证 ANSI 彩字清晰可读
		return termThemePalette{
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
	return termThemePalette{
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

func resolveTermColor(c termemu.CellColor, fallback ui.Color, tp termThemePalette) ui.Color {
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

type termCellPos struct {
	line int
	col  int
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
	urlSpans   [][2]int // [startCol, endCol) 供渲染下划线提示 Ctrl+Click 可打开
}

// terminalWidgetState 持有单个原生 GPU 终端视口的排版缓存、选区、IME 与搜索态
type terminalWidgetState struct {
	handle       ui.Handle
	pendingFocus bool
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

	// 行级时间戳与右键菜单协同状态
	showTimestamps         bool
	timeLoc                *time.Location
	suppressRightClickMenu bool

	// 鼠标拖选状态（绝对行号 + 列号，支持 Alt+拖动矩形列选）
	selecting bool
	hasSel    bool
	rectSel   bool
	selAnchor termCellPos
	selHead   termCellPos

	// 原生中文 IME 预编辑文本与光标
	preeditText  string
	preeditCaret int

	// 行级字形排版缓存（借鉴 NyaTerm NyaTerminalLayoutCache）
	lineCache          map[uint64]cachedLinePaint
	lineCacheOrder     []uint64
	cachedHighlightSig string
	lastSnap           termemu.FrameSnapshot

	// 终端内搜索高亮
	searchMatches []termemu.SearchMatch
	searchCurrent int
}

func newTerminalWidgetState() *terminalWidgetState {
	return &terminalWidgetState{
		fontSize:  13,
		blinkBase: time.Now(),
		lineCache: map[uint64]cachedLinePaint{},
	}
}

func (w *terminalWidgetState) ensureMetrics(monoFont string) {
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
	m := f.Metrics()
	gs := ui.Shape("M", f)
	cw := float32(8)
	if len(gs) > 0 && gs[0].Advance > 2 {
		cw = float32(math.Round(float64(gs[0].Advance)))
	}
	ch := float32(math.Ceil(float64(m.Ascent + m.Descent + m.LineGap + 2)))
	if ch < w.fontSize+4 {
		ch = w.fontSize + 4
	}
	w.cellW = cw
	w.cellH = ch
	w.ascent = m.Ascent + 1
}

func (w *terminalWidgetState) setFontSize(sz float32) {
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

func (w *terminalWidgetState) timestampPrefixWidth(snap termemu.FrameSnapshot) float32 {
	if !w.showTimestamps || snap.AltScreen {
		return 0
	}
	w.ensureMetrics(w.fontFamily)
	return float32(termTimestampCols) * w.cellW
}

func (w *terminalWidgetState) hitCell(x, y float32, snap termemu.FrameSnapshot) termCellPos {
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
	return termCellPos{line: absLine, col: col}
}

func (w *terminalWidgetState) normalizedSel() (a, b termCellPos, ok bool) {
	if !w.hasSel {
		return a, b, false
	}
	a, b = w.selAnchor, w.selHead
	if a.line > b.line || (a.line == b.line && a.col > b.col) {
		a, b = b, a
	}
	if a == b {
		return a, b, false
	}
	return a, b, true
}

func (w *terminalWidgetState) normalizedRectSel() (minLine, maxLine, minCol, maxCol int, ok bool) {
	if !w.hasSel {
		return 0, 0, 0, 0, false
	}
	if w.selAnchor == w.selHead {
		return 0, 0, 0, 0, false
	}
	minLine, maxLine = w.selAnchor.line, w.selHead.line
	if minLine > maxLine {
		minLine, maxLine = maxLine, minLine
	}
	minCol, maxCol = w.selAnchor.col, w.selHead.col
	if minCol > maxCol {
		minCol, maxCol = maxCol, minCol
	}
	return minLine, maxLine, minCol, maxCol, true
}

func (w *terminalWidgetState) selectionColsForAbsLine(absLine, maxCols int) (int, int, bool) {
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
	if !ok || absLine < a.line || absLine > b.line {
		return 0, 0, false
	}
	start := 0
	end := maxCols
	if absLine == a.line {
		start = a.col
	}
	if absLine == b.line {
		end = b.col + 1
	}
	if end > maxCols {
		end = maxCols
	}
	if end <= start {
		return 0, 0, false
	}
	return start, end, true
}

// renderNativeTerminalPane 使用 MyGo Painter 在原生 GPU 画布上直接绘制 VT 终端网格
func (a *Module) renderNativeTerminalPane(c *ui.Context, p uikit.Palette, tab *sshTerminalTab, focusedPane bool) {
	if tab == nil || tab.widget == nil {
		return
	}
	w := tab.widget
	sshCfg := a.sshCfg
	if sshCfg.FontSize >= 10 && sshCfg.FontSize <= 24 && w.fontSize != sshCfg.FontSize {
		w.setFontSize(sshCfg.FontSize)
	}
	monoFont := p.Mono()
	w.ensureMetrics(monoFont)
	w.showTimestamps = tab.ShowTimestamps
	w.timeLoc = a.effectiveTimeLocation()
	themePreset := sshCfg.ThemePreset
	if themePreset == "" {
		themePreset = "auto"
	}
	tp := terminalPaletteFor(p.Dark, themePreset)

	hlProfile := normalizeHighlightProfile(sshCfg.HighlightProfile)
	var customRules []sshcore.HighlightRule
	if a.sshWS != nil {
		customRules = a.sshWS.hlRules
	}
	hlSig := highlightRulesSignature(hlProfile, customRules)
	if w.cachedHighlightSig != hlSig {
		clear(w.lineCache)
		w.lineCacheOrder = w.lineCacheOrder[:0]
		w.cachedHighlightSig = hlSig
	}

	var snap termemu.FrameSnapshot
	if tab.session != nil {
		snap = tab.session.Snapshot()
		w.lastSnap = snap
	}

	// 计算光标格位置，供系统中文 IME 候选框精确锚定
	tsPrefixW := w.timestampPrefixWidth(snap)
	caretRect := ui.Rect{
		X: termPadX + tsPrefixW + float32(snap.CursorX)*w.cellW,
		Y: termPadY + float32(snap.CursorY)*w.cellH,
		W: max(w.cellW, 2),
		H: w.cellH,
	}

	box := ui.Box(c.Key("term-canvas-" + tab.ID)).Bind(&w.handle).
		Direction(ui.LeftToRight).
		Fill().Background(tp.Bg).Cursor(ui.CursorText).
		Focusable().TextCaret(caretRect).InputMethod(true).
		Clip()
	if w.pendingFocus {
		w.pendingFocus = false
		w.handle.Focus()
	}

	// 支持从资源管理器直接拖拽本地文件到 SSH 终端画布自动经 SFTP 上传到当前目录
	dragOver := false
	if tab.Kind == "ssh" && tab.Connected {
		dragOver = box.FileDragOver()
		if dropped := box.DroppedFiles(); len(dropped) > 0 {
			dropDir := firstNonEmpty(tab.CWD, a.sshWS.statsByHost[tab.HostID].HomeDir, "")
			a.uploadDroppedFilesToSSH(tab.HostID, dropDir, dropped)
		}
	}

	box.HandleInput(func(ev ui.InputEvent) bool {
		return a.handleTerminalInput(tab, ev)
	})

	box.ContextMenu(func(m *ui.Menu) {
		a.buildTerminalContextMenu(m, tab)
	})

	hlEnabled := sshCfg.LogHighlightEnabled
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		w.drawTerminal(pt, r, tab, tp, p.Dark, themePreset, monoFont, focusedPane && w.handle.Focused(c), sshCfg.CursorStyle, sshCfg.CursorBlink, hlEnabled, hlProfile, hlSig, customRules, dragOver)
	})
}

func (a *Module) buildTerminalContextMenu(m *ui.Menu, tab *sshTerminalTab) {
	if tab == nil || tab.widget == nil {
		return
	}
	w := tab.widget
	if a.sshCfg.RightClickPaste && w.suppressRightClickMenu {
		return
	}
	selText, hasSel := w.selectedText(tab.session)
	hasSess := tab.session != nil

	if m.Item(i18n.T("t_ssh_ctx_copy")).Disabled(!hasSel).Chosen() {
		a.copyTerminalTextSilent(selText)
		w.hasSel = false
	}
	if m.Item(i18n.T("t_ssh_ctx_paste")).Disabled(!hasSess).Chosen() {
		a.pasteIntoTerminal(tab)
	}
	m.Separator()
	if m.Item(i18n.T("t_ssh_ctx_ai_diagnose")).Disabled(!hasSess).Chosen() {
		a.openSSHAIDiagnoseModal(tab, selText)
	}
	if m.Item(i18n.T("t_ssh_ctx_ai_cmdgen")).Chosen() {
		a.openSSHAICommandGenModal(tab, "")
	}
	m.Separator()
	if m.Item(i18n.T("t_ssh_ctx_watch")).Disabled(!hasSess).Chosen() {
		a.openTabWatchModal(tab)
	}
	paused := hasSess && tab.session.IsPaused()
	freezeLbl := i18n.T("t_ssh_ctx_freeze")
	if paused {
		freezeLbl = i18n.T("t_ssh_ctx_resume")
	}
	if m.Item(freezeLbl).Disabled(!hasSess).Chosen() {
		tab.session.SetPaused(!paused)
	}
	m.Separator()
	if m.Item(i18n.T("t_ssh_ctx_reset")).Disabled(!hasSess).Chosen() {
		tab.session.ResetTerminal()
	}
	if m.Item(i18n.T("t_ssh_ctx_clear_scrollback")).Disabled(!hasSess).Chosen() {
		tab.session.ClearScrollback()
	}
	if m.Item(i18n.T("t_ssh_ctx_export_text")).Disabled(!hasSess).Chosen() {
		a.exportTabTranscript(tab)
	}
}

func (w *terminalWidgetState) drawTerminal(pt *ui.Painter, r ui.Rect, tab *sshTerminalTab, tp termThemePalette, dark bool, themeKey, monoFont string, hasFocus bool, cursorPref string, cursorBlink bool, hlEnabled bool, hlProfile, hlSig string, customRules []sshcore.HighlightRule, dragOver bool) {
	w.ensureMetrics(monoFont)
	pt.Fill(r, tp.Bg, 0)

	snap := w.lastSnap
	if tab.session != nil && len(snap.Lines) == 0 {
		snap = tab.session.Snapshot()
		w.lastSnap = snap
	}

	tsPrefixW := float32(0)
	if tab.ShowTimestamps && !snap.AltScreen {
		tsPrefixW = float32(termTimestampCols) * w.cellW
	}

	// 根据视口实际像素（扣除时间戳前缀列与滚动条）计算行列并自动通知 PTY Resize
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
			if tab.session != nil {
				tab.session.Resize(newCols, newRows)
			}
		}
	}

	if tab.session == nil {
		msg := tab.StatusText
		if msg == "" {
			msg = i18n.T("t_terminal_widget_connecting")
		}
		pt.Text(r.X+16, r.Y+24, msg, 13, tp.Fg)
		return
	}

	originX := r.X + termPadX + tsPrefixW

	// 为搜索结果建立按绝对行索引的查找表
	var searchByLine map[int][]int
	if len(w.searchMatches) > 0 {
		searchByLine = make(map[int][]int, 16)
		for idx, m := range w.searchMatches {
			searchByLine[m.AbsLine] = append(searchByLine[m.AbsLine], idx)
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

		// 0. 可选行级时间戳前缀（同秒相邻行复用字形，不干扰网格列偏移）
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

		// 1. 合并同行连续同背景色的单元格，单次 Fill 降低 GPU Draw Call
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
			fg := resolveTermColor(cell.Fg, tp.Fg, tp)
			bg := resolveTermColor(cell.Bg, tp.Bg, tp)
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

		// 1b. 计算/复用行级字形与自定义高亮缓存，并绘制自定义规则背景块
		cached := w.cachedRunsForLine(line, tp, dark, themeKey, hlEnabled && !snap.AltScreen, hlProfile, hlSig, customRules, baseFont, boldFont)
		for _, hbg := range cached.hlBgs {
			pt.Fill(ui.Rect{
				X: originX + float32(hbg.startCol)*w.cellW,
				Y: rowY,
				W: float32(hbg.endCol-hbg.startCol) * w.cellW,
				H: w.cellH,
			}, hbg.color, 2)
		}

		// 2. 搜索命中高亮层
		if searchByLine != nil {
			for _, mIdx := range searchByLine[line.AbsIndex] {
				m := w.searchMatches[mIdx]
				colBg := tp.SearchBg
				if mIdx == w.searchCurrent {
					colBg = tp.SearchCur
				}
				pt.Fill(ui.Rect{
					X: originX + float32(m.StartCol)*w.cellW,
					Y: rowY,
					W: float32(max(1, m.EndCol-m.StartCol)) * w.cellW,
					H: w.cellH,
				}, colBg, 2)
			}
		}

		// 3. 鼠标选区半透明高亮层（支持普通流选与 Alt 矩形列选）
		if s0, s1, ok := w.selectionColsForAbsLine(line.AbsIndex, len(line.Cells)); ok {
			pt.Fill(ui.Rect{
				X: originX + float32(s0)*w.cellW,
				Y: rowY,
				W: float32(s1-s0) * w.cellW,
				H: w.cellH,
			}, tp.Selection, 2)
		}

		// 4. 文本字形层（精确按网格对齐每个单元格 X，含场景预设与自定义日志高亮）
		for _, gr := range cached.runs {
			pt.Glyphs(gr.glyphs, originX+gr.x, baselineY, gr.color)
		}

		// 4b. 自动识别 URL 下划线提示（支持 Ctrl+Click 浏览器直开）
		for _, sp := range cached.urlSpans {
			x0 := originX + float32(sp[0])*w.cellW
			x1 := originX + float32(sp[1])*w.cellW
			pt.Line(x0, rowY+w.cellH-1.5, x1, rowY+w.cellH-1.5, 1, tp.Ansi16[6].Alpha(0.75))
		}

		// 5. 下划线与删除线装饰层
		for col, cell := range line.Cells {
			if !cell.Underline && !cell.Strike && cell.LinkURL == "" {
				continue
			}
			fg := resolveTermColor(cell.Fg, tp.Fg, tp)
			if cell.Reverse {
				fg = resolveTermColor(cell.Bg, tp.Bg, tp)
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

	// 6. 光标层（支持块状/下划线/竖线 + 聚焦闪烁调度）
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
					// 重绘光标格下方字符以保持高反差可见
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

	// 7. 中文 IME 预编辑悬浮条（实时贴在光标格上方，带下划线提示未上屏拼音）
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

	// 8. 右侧紧凑 Scrollback 滚动条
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

	// 9. 拖拽本地文件悬停高亮上传提示框
	if dragOver {
		pt.Fill(r, tp.Cursor.Alpha(0.10), 0)
		pt.Stroke(ui.Rect{X: r.X + 3, Y: r.Y + 3, W: r.W - 6, H: r.H - 6}, tp.Cursor, 6, 2)
	}
}

func (w *terminalWidgetState) cachedRunsForLine(line termemu.SnapshotLine, tp termThemePalette, dark bool, themeKey string, hlEnabled bool, hlProfile, hlSig string, customRules []sshcore.HighlightRule, baseFont, boldFont ui.Font) cachedLinePaint {
	if cached, ok := w.lineCache[line.Hash]; ok && cached.fontSize == w.fontSize && cached.dark == dark && cached.themeKey == themeKey && cached.hlEnabled == hlEnabled && cached.hlSig == hlSig && cached.fontFamily == w.fontFamily {
		return cached
	}

	var customHL []customCellHighlight
	var urlSpans [][2]int
	var hlBgs []cachedHighlightBg
	if hlEnabled {
		customHL = computeLineCustomHighlights(line.Cells, hlProfile, customRules, tp)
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
		fg := resolveTermColor(cell.Fg, tp.Fg, tp)
		if cell.Reverse {
			fg = resolveTermColor(cell.Bg, tp.Bg, tp)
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

		// 仅将连续同样式的纯 ASCII 单宽字符合并为一次 Shape；宽字符（中文/Emoji）按精确格位定位防止漂移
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
			// 强制对齐每一列网格坐标，彻底消除字距累积误差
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

		// 非 ASCII 或宽字符单独按精确单元格位置绘制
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

// copyTerminalTextSilent 静默复制终端选中内容至剪贴板（不弹 Toast 提示，避免高频选中打扰）
func (a *Module) copyTerminalTextSilent(value string) {
	if value == "" {
		return
	}
	if !a.disableDesktop() {
		mygo.Clipboard.WriteText(value)
	}
}

func (a *Module) handleTerminalInput(tab *sshTerminalTab, ev ui.InputEvent) bool {
	if tab == nil || tab.widget == nil {
		return false
	}
	w := tab.widget
	w.blinkBase = ev.Time

	switch ev.Kind {
	case ui.InputPointerDown:
		a.touchSSHVaultActivity()
		a.focusSSHTab(tab.ID)
		if ev.Button == 1 {
			shift := ev.Mods&ui.Shift != 0
			if a.sshCfg.RightClickPaste && !shift {
				w.suppressRightClickMenu = true
				// 右键行为（类 MobaXterm）：若有选区则静默复制并清选区，否则粘贴剪贴板
				if text, ok := w.selectedText(tab.session); ok {
					a.copyTerminalTextSilent(text)
					w.hasSel = false
					return true
				}
				a.pasteIntoTerminal(tab)
				return true
			}
			w.suppressRightClickMenu = false
			// 关闭右键粘贴或按住 Shift 右键时，交由 ContextMenu 呼出完整终端菜单
			return false
		}
		if ev.Button == 2 {
			if a.sshCfg.MiddleClickPaste {
				a.pasteIntoTerminal(tab)
			}
			return true
		}
		if ev.Button == 0 && tab.session != nil {
			pos := w.hitCell(ev.X, ev.Y, w.lastSnap)
			// Ctrl+点击：识别 OSC 8 超链接或明文 http(s):// URL 直接在浏览器打开
			if ev.Mods&ui.Ctrl != 0 {
				if rawURL := detectURLAtPosition(w.lastSnap, pos); rawURL != "" {
					if !a.disableDesktop() {
						if err := registry.OpenURL(rawURL); err != nil {
							a.pushToast(i18n.T("t_ssh_sftp_op_failed"), err.Error(), "error")
							return true
						}
					}
					a.pushToast(i18n.T("t_ssh_toast_url_opened"), rawURL, "info")
					return true
				}
			}
			if ev.Clicks == 2 {
				// 双击按自定义分词符选中完整路径/IP:Port/UUID，按设置静默自动复制
				w.selectWordAt(pos, w.lastSnap, a.sshCfg.WordSeparators)
				if a.sshCfg.CopyOnSelect {
					if text, ok := w.selectedText(tab.session); ok {
						a.copyTerminalTextSilent(text)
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
			if a.sshCfg.CopyOnSelect {
				if text, ok := w.selectedText(tab.session); ok {
					a.copyTerminalTextSilent(text)
				}
			}
			return true
		}
		return false

	case ui.InputScroll:
		a.touchSSHVaultActivity()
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
			if nextSz != a.sshCfg.FontSize || nextSz != w.fontSize {
				a.sshCfg.FontSize = nextSz
				a.applySSHSettingsToTabs()
			}
			return true
		}
		if tab.session == nil {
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
			// 替代屏幕（vim / less / htop）透传滚轮为鼠标事件
			btn := vt.MouseWheelUp
			if lines < 0 {
				btn = vt.MouseWheelDown
			}
			pos := w.hitCell(ev.X, ev.Y, w.lastSnap)
			tab.session.SendMouse(vt.MouseWheel{
				X:      pos.col,
				Y:      max(0, pos.line-w.lastSnap.ScrollbackLen),
				Button: btn,
			})
			return true
		}
		tab.session.ScrollBy(lines)
		return true

	case ui.InputCompose:
		a.touchSSHVaultActivity()
		w.preeditText = ev.Text
		w.preeditCaret = ev.Caret
		return true

	case ui.InputText:
		a.touchSSHVaultActivity()
		w.preeditText = ""
		if ev.Text == "" {
			return false
		}
		w.hasSel = false
		a.recordMacroTextIfActive(tab, ev.Text)
		if strings.ContainsAny(ev.Text, "\r\n") {
			a.pasteTerminalText(tab, ev.Text)
		} else {
			a.dispatchTerminalText(tab, ev.Text)
		}
		return true

	case ui.InputCommand:
		a.touchSSHVaultActivity()
		switch ev.Text {
		case "copy":
			if text, ok := w.selectedText(tab.session); ok {
				a.copyTerminalTextSilent(text)
				w.hasSel = false
				return true
			}
		case "paste", "pasteAndMatchStyle":
			a.pasteIntoTerminal(tab)
			return true
		}
		return false

	case ui.InputKeyDown:
		a.touchSSHVaultActivity()
		return a.handleTerminalKeyDown(tab, ev)
	}
	return false
}

func (w *terminalWidgetState) selectedText(sess *termemu.Session) (string, bool) {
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
	txt := sess.ExtractText(a.line, a.col, b.line, b.col)
	if txt == "" {
		return "", false
	}
	return txt, true
}

func (w *terminalWidgetState) selectWordAt(pos termCellPos, snap termemu.FrameSnapshot, separators string) {
	w.rectSel = false
	rowIdx := pos.line - (snap.ScrollbackLen - snap.ScrollOffset)
	if rowIdx < 0 || rowIdx >= len(snap.Lines) {
		return
	}
	cells := snap.Lines[rowIdx].Cells
	if pos.col < 0 || pos.col >= len(cells) {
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
	if !isWord(pos.col) {
		return
	}
	l, r := pos.col, pos.col
	for l > 0 && isWord(l-1) {
		l--
	}
	for r+1 < len(cells) && isWord(r+1) {
		r++
	}
	w.selAnchor = termCellPos{line: pos.line, col: l}
	w.selHead = termCellPos{line: pos.line, col: r}
	w.hasSel = true
}

func (a *Module) pasteIntoTerminal(tab *sshTerminalTab) {
	if tab == nil || tab.session == nil || a.disableDesktop() {
		return
	}
	txt := mygo.Clipboard.ReadText()
	if txt == "" {
		return
	}
	if a.checkAndOpenMultilinePaste(tab, txt) {
		return
	}
	a.pasteTerminalText(tab, txt)
}

func (a *Module) handleTerminalKeyDown(tab *sshTerminalTab, ev ui.InputEvent) bool {
	w := tab.widget
	ctrl := ev.Mods&ui.Ctrl != 0
	shift := ev.Mods&ui.Shift != 0
	alt := ev.Mods&ui.Alt != 0

	// 终端常用快捷键：Ctrl+Shift+C 静默复制、Ctrl+Shift+V 粘贴、Ctrl+C 有选区先静默复制
	if ctrl && shift && ev.Key == ui.KeyC {
		if text, ok := w.selectedText(tab.session); ok {
			a.copyTerminalTextSilent(text)
			w.hasSel = false
		}
		return true
	}
	if (ctrl && shift && ev.Key == ui.KeyV) || (shift && ev.Key == ui.KeyInsert) {
		a.pasteIntoTerminal(tab)
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyC {
		if text, ok := w.selectedText(tab.session); ok {
			a.copyTerminalTextSilent(text)
			w.hasSel = false
			return true
		}
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyEqual {
		nextSz := min(float32(24), w.fontSize+1)
		w.setFontSize(nextSz)
		a.sshCfg.FontSize = nextSz
		a.saveSSHConfigAsync()
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyMinus {
		nextSz := max(float32(10), w.fontSize-1)
		w.setFontSize(nextSz)
		a.sshCfg.FontSize = nextSz
		a.saveSSHConfigAsync()
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.Key0 {
		w.setFontSize(13)
		a.sshCfg.FontSize = 13
		a.saveSSHConfigAsync()
		return true
	}
	if ctrl && shift && ev.Key == ui.KeyF {
		a.sshWS.searchOpen = !a.sshWS.searchOpen
		return true
	}
	if ctrl && shift && ev.Key == ui.KeyP {
		a.openSSHCommandPalette()
		return true
	}
	// 断线状态按 Enter 立即一键重连
	if !tab.Connected && !tab.Connecting && !ctrl && !shift && !alt && ev.Key == ui.KeyEnter {
		a.ReconnectTab(tab)
		return true
	}
	// Shift+PageUp / PageDown 快速翻看历史
	if shift && !ctrl && !alt && ev.Key == ui.KeyPageUp && tab.session != nil {
		tab.session.ScrollBy(max(5, w.lastRows-2))
		return true
	}
	if shift && !ctrl && !alt && ev.Key == ui.KeyPageDown && tab.session != nil {
		tab.session.ScrollBy(-max(5, w.lastRows-2))
		return true
	}

	submitKey, hasKey := mygoKeyToUVKey(ev)
	isSubmit := hasKey && isTerminalSubmission(submitKey)
	if isSubmit && a.guardTerminalSubmission(tab, submitKey) {
		return true
	}

	if isSubmit {
		if tab.session != nil {
			state := inspectSSHInputTarget(sshInputTarget{tab: tab, session: tab.session})
			if state.verified && !state.sensitive && !isMaskedSecretEcho(state.command) && !isSensitiveCommandText(state.command) {
				a.recordSSHCommandHistory(tab, state.command)
			}
		}
		for _, recipient := range a.broadcastTargets(tab) {
			recipient.inputLineBuf, recipient.inputLineDirty = "", false
		}
	} else {
		a.trackSSHInputKey(tab, ev)
	}

	// 兼容旧式 Unix 主机的退格键 Ctrl+H (0x08) 模式
	if ev.Key == ui.KeyBackspace && !ctrl && !alt && a.sshCfg.BackspaceMode == "ctrl_h" {
		w.hasSel = false
		a.recordMacroKeyIfActive(tab, ev)
		a.dispatchTerminalRaw(tab, []byte{0x08})
		return true
	}

	// 将特殊键与控制组合键映射为 uv.KeyPressEvent 交由 vt 编码（普通可打印字符留给 InputText）
	if kev, ok := mygoKeyToUVKey(ev); ok {
		w.hasSel = false
		a.recordMacroKeyIfActive(tab, ev)
		a.dispatchTerminalKey(tab, kev)
		return true
	}
	return false
}

func (a *Module) isTerminalAtSensitivePrompt(tab *sshTerminalTab) bool {
	if tab == nil || tab.session == nil {
		return false
	}
	snap := tab.session.Snapshot()
	if snap.AltScreen || snap.CursorY < 0 || snap.CursorY >= len(snap.Lines) {
		return false
	}
	line, _ := buildLineTextWithColMap(snap.Lines[snap.CursorY].Cells)
	if _, _, ok := splitShellPromptPrefix(line); ok {
		return false
	}
	return isSensitiveTerminalPrompt(line)
}

func (a *Module) recordMacroTextIfActive(tab *sshTerminalTab, text string) {
	if text == "" || a.sshWS == nil || a.sshWS.macroRecorder == nil || !a.sshWS.macroRecorder.IsRecording() {
		return
	}
	if a.isTerminalAtSensitivePrompt(tab) {
		return
	}
	a.sshWS.macroRecorder.RecordText(text)
}

func (a *Module) recordMacroKeyIfActive(tab *sshTerminalTab, ev ui.InputEvent) {
	if a.sshWS == nil || a.sshWS.macroRecorder == nil || !a.sshWS.macroRecorder.IsRecording() {
		return
	}
	if a.isTerminalAtSensitivePrompt(tab) {
		return
	}
	if ev.Key == ui.KeyEnter && ev.Mods&(ui.Ctrl|ui.Alt|ui.Shift) == 0 {
		a.sshWS.macroRecorder.RecordText("\r")
		return
	}
	if name := macroKeyNameFromInput(ev); name != "" {
		a.sshWS.macroRecorder.RecordKey(name)
	}
}

func macroKeyNameFromInput(ev ui.InputEvent) string {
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

func mygoKeyToUVKey(ev ui.InputEvent) (uv.KeyPressEvent, bool) {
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

	// Ctrl+<letter/symbol> 或 Alt+<letter>（不依赖 InputText）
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
