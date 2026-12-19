package ui

import (
	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	termPadX                 = float32(8)
	termPadY                 = float32(6)
	termTimestampCols        = 11 // "[15:04:05] " 等宽时间前缀占用列数
	termBlinkInterval        = 530 * time.Millisecond
	termGlyphCacheCap        = 2048
	defaultSSHWordSeparators = " \t\"'()[]{}<>,;="
)

// termThemePalette 定义护眼日夜双模式终端 16 色与画布基础色
type termThemePalette struct {
	Bg        style.Color
	Fg        style.Color
	Cursor    style.Color
	CursorFg  style.Color
	Selection style.Color
	SearchBg  style.Color
	SearchCur style.Color
	Ansi16    [16]style.Color
}

func terminalPaletteFor(dark bool, preset string) termThemePalette {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "tokyonight":
		return termThemePalette{
			Bg:        style.Hex("#1A1B26"),
			Fg:        style.Hex("#C0CAF5"),
			Cursor:    style.Hex("#7AA2F7"),
			CursorFg:  style.Hex("#1A1B26"),
			Selection: style.RGBA(122, 162, 247, 0.30),
			SearchBg:  style.RGBA(224, 175, 104, 0.30),
			SearchCur: style.RGBA(224, 175, 104, 0.58),
			Ansi16: [16]style.Color{
				style.Hex("#414868"), style.Hex("#F7768E"), style.Hex("#9ECE6A"), style.Hex("#E0AF68"),
				style.Hex("#7AA2F7"), style.Hex("#BB9AF7"), style.Hex("#7DCFFF"), style.Hex("#A9B1D6"),
				style.Hex("#565F89"), style.Hex("#FF899D"), style.Hex("#B9F27C"), style.Hex("#FF9E64"),
				style.Hex("#7DA6FF"), style.Hex("#C0A7FF"), style.Hex("#89DDFF"), style.Hex("#C0CAF5"),
			},
		}
	case "dracula":
		return termThemePalette{
			Bg:        style.Hex("#282A36"),
			Fg:        style.Hex("#F8F8F2"),
			Cursor:    style.Hex("#BD93F9"),
			CursorFg:  style.Hex("#282A36"),
			Selection: style.RGBA(189, 147, 249, 0.30),
			SearchBg:  style.RGBA(241, 250, 140, 0.28),
			SearchCur: style.RGBA(241, 250, 140, 0.55),
			Ansi16: [16]style.Color{
				style.Hex("#44475A"), style.Hex("#FF5555"), style.Hex("#50FA7B"), style.Hex("#F1FA8C"),
				style.Hex("#BD93F9"), style.Hex("#FF79C6"), style.Hex("#8BE9FD"), style.Hex("#F8F8F2"),
				style.Hex("#6272A4"), style.Hex("#FF6E6E"), style.Hex("#69FF94"), style.Hex("#FFFFA5"),
				style.Hex("#D6ACFF"), style.Hex("#FF92DF"), style.Hex("#A4FFFF"), style.Hex("#FFFFFF"),
			},
		}
	case "catppuccin":
		return termThemePalette{
			Bg:        style.Hex("#1E1E2E"),
			Fg:        style.Hex("#CDD6F4"),
			Cursor:    style.Hex("#89B4FA"),
			CursorFg:  style.Hex("#1E1E2E"),
			Selection: style.RGBA(137, 180, 250, 0.28),
			SearchBg:  style.RGBA(249, 226, 175, 0.28),
			SearchCur: style.RGBA(249, 226, 175, 0.55),
			Ansi16: [16]style.Color{
				style.Hex("#45475A"), style.Hex("#F38BA8"), style.Hex("#A6E3A1"), style.Hex("#F9E2AF"),
				style.Hex("#89B4FA"), style.Hex("#F5C2E7"), style.Hex("#94E2D5"), style.Hex("#BAC2DE"),
				style.Hex("#585B70"), style.Hex("#F38BA8"), style.Hex("#A6E3A1"), style.Hex("#F9E2AF"),
				style.Hex("#89B4FA"), style.Hex("#F5C2E7"), style.Hex("#94E2D5"), style.Hex("#A6ADC8"),
			},
		}
	case "light_slate":
		return termThemePalette{
			Bg:        style.Hex("#F8FAFC"),
			Fg:        style.Hex("#1E293B"),
			Cursor:    style.Hex("#0284C7"),
			CursorFg:  style.Hex("#FFFFFF"),
			Selection: style.RGBA(2, 132, 199, 0.22),
			SearchBg:  style.RGBA(245, 158, 11, 0.26),
			SearchCur: style.RGBA(245, 158, 11, 0.52),
			Ansi16: [16]style.Color{
				style.Hex("#334155"), style.Hex("#DC2626"), style.Hex("#059669"), style.Hex("#B45309"),
				style.Hex("#2563EB"), style.Hex("#9333EA"), style.Hex("#0891B2"), style.Hex("#475569"),
				style.Hex("#64748B"), style.Hex("#EF4444"), style.Hex("#10B981"), style.Hex("#D97706"),
				style.Hex("#3B82F6"), style.Hex("#A855F7"), style.Hex("#06B6D4"), style.Hex("#0F172A"),
			},
		}
	case "obsidian":
		dark = true
	}
	if !dark {
		// 柔和日间护眼深墨蓝终端背景，避免全白终端伤眼且保证 ANSI 彩字清晰可读
		return termThemePalette{
			Bg:        style.Hex("#161D2B"),
			Fg:        style.Hex("#E4EBF5"),
			Cursor:    style.Hex("#38BDF8"),
			CursorFg:  style.Hex("#0E121A"),
			Selection: style.RGBA(56, 189, 248, 0.30),
			SearchBg:  style.RGBA(251, 191, 36, 0.30),
			SearchCur: style.RGBA(251, 191, 36, 0.58),
			Ansi16: [16]style.Color{
				style.Hex("#263042"), style.Hex("#F87171"), style.Hex("#34D399"), style.Hex("#FBBF24"),
				style.Hex("#60A5FA"), style.Hex("#C084FC"), style.Hex("#38BDF8"), style.Hex("#CBD5E1"),
				style.Hex("#64748B"), style.Hex("#FCA5A5"), style.Hex("#6EE7B7"), style.Hex("#FDE68A"),
				style.Hex("#93C5FD"), style.Hex("#D8B4FE"), style.Hex("#7DD3FC"), style.Hex("#F8FAFC"),
			},
		}
	}
	return termThemePalette{
		Bg:        style.Hex("#0B1018"),
		Fg:        style.Hex("#DCE5F2"),
		Cursor:    style.Hex("#38BDF8"),
		CursorFg:  style.Hex("#0B1018"),
		Selection: style.RGBA(56, 189, 248, 0.28),
		SearchBg:  style.RGBA(251, 191, 36, 0.26),
		SearchCur: style.RGBA(251, 191, 36, 0.55),
		Ansi16: [16]style.Color{
			style.Hex("#1E293B"), style.Hex("#F87171"), style.Hex("#34D399"), style.Hex("#FBBF24"),
			style.Hex("#60A5FA"), style.Hex("#C084FC"), style.Hex("#38BDF8"), style.Hex("#CBD5E1"),
			style.Hex("#64748B"), style.Hex("#FCA5A5"), style.Hex("#6EE7B7"), style.Hex("#FDE68A"),
			style.Hex("#93C5FD"), style.Hex("#D8B4FE"), style.Hex("#7DD3FC"), style.Hex("#F8FAFC"),
		},
	}
}

func resolveTermColor(c termemu.CellColor, fallback style.Color, tp termThemePalette) style.Color {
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
			return style.RGB(levels[r], levels[g], levels[b])
		}
		gray := uint8(8 + (int(idx)-232)*10)
		return style.RGB(gray, gray, gray)
	}
	return style.RGB(c.R, c.G, c.B)
}

type termCellPos struct {
	line int
	col  int
}

type cachedGlyphRun struct {
	glyphs []ui.Glyph
	x      float32
	color  style.Color
}

type cachedHighlightBg struct {
	startCol int
	endCol   int
	color    style.Color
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
	handle       ui.Element
	pendingFocus bool
	focused      bool
	hovered      bool
	dragOver     bool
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

	// 鼠标拖选状态（绝对行号 + 列号，支持 Alt+拖动矩形列选与越界分级加速滚选）
	selecting        bool
	hasSel           bool
	rectSel          bool
	selAnchor        termCellPos
	selHead          termCellPos
	dragPointerX     float32
	dragPointerY     float32
	autoScroll       termkit.DragAutoscrollState
	autoScrollCancel func()

	// 右侧滚动条拖拽与样式状态（同步全局 TerminalConfig.Scrollbar* 配置）
	scrollbarDrag  bool
	scrollbarHover bool
	scrollbarGrabY float32
	scrollbarMode  string
	scrollbarStyle ui.ScrollbarStyle

	// 原生中文 IME 预编辑文本与光标
	preeditText  string
	preeditCaret int

	// 行级字形排版缓存（借鉴 NyaTerm NyaTerminalLayoutCache）
	lineCache          map[uint64]cachedLinePaint
	lineCacheOrder     []uint64
	cachedHighlightSig string
	lastSnap           termemu.FrameSnapshot
	hoverLink          sshWebLink
	hoverPos           termCellPos
	hoverRev           uint64
	hoverChecked       bool

	// 终端内搜索高亮（按 searchGen + 命中数缓存行索引表，避免每帧重建 map）
	searchMatches         []termemu.SearchMatch
	searchCurrent         int
	searchGen             uint64
	cachedSearchByLineGen uint64
	cachedSearchByLineLen int
	cachedSearchByLine    map[int][]int
	stickyRev       *ui.Signal[uint64]
	stickySyncSess  *termemu.Session
	stickySyncShow  bool
	stickySyncID    uint64
	stickySyncRow   int
	stickySyncTotal int
	stickySyncAtBot bool
}

func newTerminalWidgetState() *terminalWidgetState {
	return &terminalWidgetState{
		fontSize:        appcfg.DefaultTerminalFontSize,
		blinkBase:       time.Now(),
		lineCache:       map[uint64]cachedLinePaint{},
		stickyRev:       ui.NewSignal[uint64](0),
		stickySyncAtBot: true,
	}
}

func (w *terminalWidgetState) bumpSticky() {
	if w != nil && w.stickyRev != nil {
		w.stickyRev.Set(w.stickyRev.Peek() + 1)
	}
}

// syncStickyFromSession compares the lightweight sticky snapshot of sess against the last published state
// and only bumps stickyRev when sticky visibility, active anchor, anchor count, or bottom state actually changed.
func (w *terminalWidgetState) syncStickyFromSession(sess *termemu.Session) {
	if w == nil {
		return
	}
	var show bool
	var anchorID uint64
	var row int
	var total int
	atBot := true
	if sess != nil {
		anchor, cnt, ok := sess.StickyCommandAtTop()
		show = ok
		anchorID = anchor.ID
		row = anchor.Row
		total = cnt
		atBot = sess.ScrollOffset() == 0
	}
	// If neither previous nor current state displays a sticky bar or return-to-bottom pill,
	// avoid redundant reactive updates when only the session pointer or anchor count changed invisibly.
	if !show && atBot && !w.stickySyncShow && w.stickySyncAtBot {
		w.stickySyncSess = sess
		w.stickySyncID = anchorID
		w.stickySyncRow = row
		w.stickySyncTotal = total
		return
	}
	if w.stickySyncSess == sess &&
		w.stickySyncShow == show &&
		w.stickySyncID == anchorID &&
		w.stickySyncRow == row &&
		w.stickySyncTotal == total &&
		w.stickySyncAtBot == atBot {
		return
	}
	w.stickySyncSess = sess
	w.stickySyncShow = show
	w.stickySyncID = anchorID
	w.stickySyncRow = row
	w.stickySyncTotal = total
	w.stickySyncAtBot = atBot
	w.bumpSticky()
}

func (w *terminalWidgetState) ensureMetrics(monoFont string) {
	if strings.TrimSpace(monoFont) == "" {
		monoFont = uikit.MonoFontFamily
	}
	if w.fontSize < 10 {
		w.fontSize = appcfg.DefaultTerminalFontSize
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

func (w *terminalWidgetState) repaint() {
	if w != nil && w.handle.Valid() {
		w.handle.Repaint()
	}
}

func (w *terminalWidgetState) stopAutoScroll() {
	if w == nil {
		return
	}
	if w.autoScrollCancel != nil {
		cancel := w.autoScrollCancel
		w.autoScrollCancel = nil
		cancel()
	}
	w.autoScroll.Reset()
}

func (w *terminalWidgetState) scheduleAutoScroll(c *ui.Context, tab *sshTerminalTab) {
	if w == nil || c == nil || tab == nil || tab.session == nil || !w.selecting || w.lastSnap.AltScreen {
		w.stopAutoScroll()
		return
	}
	b := w.handle.Bounds()
	if b.H <= 0 {
		return
	}
	dir, lines, next := w.autoScroll.Step(w.dragPointerY, b.H, time.Now())
	if dir == 0 {
		if w.autoScrollCancel != nil {
			cancel := w.autoScrollCancel
			w.autoScrollCancel = nil
			cancel()
		}
		return
	}
	if lines > 0 {
		tab.session.ScrollBy(-dir * lines)
		snap := tab.session.Snapshot()
		w.lastSnap = snap
		w.selHead = w.hitCell(w.dragPointerX, w.dragPointerY, snap)
		w.hasSel = w.selHead != w.selAnchor
		w.repaint()
	}
	if w.autoScrollCancel != nil {
		w.autoScrollCancel()
		w.autoScrollCancel = nil
	}
	w.autoScrollCancel = c.After(next, func() {
		w.autoScrollCancel = nil
		if !w.selecting || tab.session == nil || w.lastSnap.AltScreen {
			w.autoScroll.Reset()
			return
		}
		w.scheduleAutoScroll(c, tab)
	})
}

type sshTermTextClient struct {
	mod *Module
	tab *sshTerminalTab
	ctx *ui.Context
}

func (tc *sshTermTextClient) InsertText(text string, _ bool, _, _ int) {
	if tc == nil || tc.mod == nil || tc.tab == nil || tc.tab.widget == nil {
		return
	}
	tc.mod.handleTerminalText(tc.tab, text)
	tc.tab.widget.repaint()
}

func (tc *sshTermTextClient) Compose(text string, caret int, _ bool, _, _ int) {
	if tc == nil || tc.mod == nil || tc.tab == nil || tc.tab.widget == nil {
		return
	}
	w := tc.tab.widget
	tc.mod.touchSSHVaultActivity()
	w.blinkBase = time.Now()
	w.preeditText = text
	w.preeditCaret = caret
	w.repaint()
}

func (tc *sshTermTextClient) EndComposition() {
	if tc == nil || tc.tab == nil || tc.tab.widget == nil {
		return
	}
	w := tc.tab.widget
	if w.preeditText != "" {
		w.preeditText = ""
		w.repaint()
	}
}

func (tc *sshTermTextClient) TextInputState() ui.TextInputState {
	if tc == nil || tc.tab == nil || tc.tab.widget == nil {
		return ui.TextInputState{}
	}
	w := tc.tab.widget
	snap := w.lastSnap
	tsPrefixW := w.timestampPrefixWidth(snap)
	caret := ui.Rect{
		X: termPadX + tsPrefixW + float32(snap.CursorX)*w.cellW,
		Y: termPadY + float32(snap.CursorY)*w.cellH,
		W: max(w.cellW, 2),
		H: max(w.cellH, 12),
	}
	if w.handle.Valid() {
		b := w.handle.Bounds()
		caret.X += b.X
		caret.Y += b.Y
	}
	return ui.TextInputState{Caret: caret}
}

func (tc *sshTermTextClient) PointerCursor(x, y float32) style.CursorShape {
	if tc == nil || tc.tab == nil || tc.tab.widget == nil {
		return style.CursorText
	}
	w := tc.tab.widget
	hover := w.scrollbarDrag || w.overSSHScrollbar(x, y)
	if hover != w.scrollbarHover {
		w.scrollbarHover = hover
		w.repaint()
	}
	if tc.ctx != nil && !hover && !w.selecting && tc.ctx.Modifiers()&ui.Cmd != 0 && w.insideTextGrid(x, y) {
		pos := w.hitCell(x, y, w.lastSnap)
		if !w.hoverChecked || pos != w.hoverPos || w.hoverRev != w.lastSnap.Revision {
			link := sshWebLinkAt(w.lastSnap, pos)
			if w.hoverLink != link || link.target != "" && (w.hoverPos.line != pos.line || w.hoverRev != w.lastSnap.Revision) {
				w.repaint()
			}
			w.hoverLink, w.hoverPos, w.hoverRev = link, pos, w.lastSnap.Revision
			w.hoverChecked = true
		}
		if w.hoverLink.target != "" {
			return style.CursorPointer
		}
	} else {
		w.hoverChecked = false
		if w.hoverLink.target != "" {
			w.hoverLink = sshWebLink{}
			w.repaint()
		}
	}
	if w.scrollbarHover || w.scrollbarDrag {
		return style.CursorDefault
	}
	return style.CursorText
}

func (tc *sshTermTextClient) Command(name string, run bool) bool {
	if tc == nil || tc.mod == nil || tc.tab == nil || tc.tab.widget == nil {
		return false
	}
	w := tc.tab.widget
	switch name {
	case "copy":
		text, ok := w.selectedText(tc.tab.session)
		if !ok {
			return false
		}
		if run {
			tc.mod.touchSSHVaultActivity()
			tc.mod.copyTerminalTextSilent(text)
			w.hasSel = false
			w.repaint()
		}
		return true
	case "paste", "pasteAndMatchStyle":
		if tc.tab.session == nil {
			return false
		}
		if run {
			tc.mod.touchSSHVaultActivity()
			tc.mod.pasteIntoTerminal(tc.tab)
			w.repaint()
		}
		return true
	case "selectAll":
		if tc.tab.session == nil {
			return false
		}
		if run {
			tc.mod.touchSSHVaultActivity()
			w.selectAll(tc.tab.session)
			if tc.mod.sshCfg.CopyOnSelect {
				if text, ok := w.selectedText(tc.tab.session); ok {
					tc.mod.copyTerminalTextSilent(text)
				}
			}
			w.repaint()
		}
		return true
	}
	return false
}

// renderNativeTerminalPane 使用 MyGo Painter 在原生 GPU 画布上直接绘制 VT 终端网格
func (a *Module) renderNativeTerminalPane(p uikit.Palette, tab *sshTerminalTab) {
	c := ui.Current()
	if tab == nil || tab.widget == nil {
		return
	}
	w := tab.widget
	monoFont := p.Mono()
	w.ensureMetrics(monoFont)

	box := ui.Box().Key("term-canvas-"+tab.ID).Ref(&w.handle).
		Direction(ui.LeftToRight).
		Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Background(func() style.Color {
				a.termRev.Track()
				preset := a.sshCfg.ThemePreset
				if preset == "" {
					preset = "auto"
				}
				tp, _ := a.resolveSSHTerminalPalette(p.Dark, preset)
				return tp.Bg
			}),
			style.Cursor(style.CursorText),
			style.Overflow(style.Clip),
		).Focusable()

	if w.pendingFocus {
		w.pendingFocus = false
		box.AutoFocus()
	}

	box.TextClient(&sshTermTextClient{mod: a, tab: tab, ctx: c})

	box.OnFocus(func(in bool) {
		w.focused = in
		w.blinkBase = time.Now()
		if !in {
			w.selecting = false
			w.scrollbarDrag = false
			w.stopAutoScroll()
		}
		a.refreshFocusedTerminalFlag()
		w.repaint()
	})

	box.OnHover(func(in bool) {
		w.hovered = in
		if !in && !w.scrollbarDrag {
			w.scrollbarHover = false
			w.hoverLink = sshWebLink{}
			w.hoverChecked = false
		}
		w.repaint()
	})

	box.OnPointer(func(ev ui.PointerEvent) {
		a.handleTerminalPointer(tab, ev)
		if w.selecting {
			w.scheduleAutoScroll(c, tab)
		} else {
			w.stopAutoScroll()
		}
		w.repaint()
	})

	box.OnPointerMove(func(x, y float32) {
		a.handleTerminalPointerHover(tab, x, y)
	})

	box.OnScroll(func(ev ui.ScrollEvent) bool {
		took := a.handleTerminalScroll(tab, ev)
		if took {
			w.syncStickyFromSession(tab.session)
			w.repaint()
		}
		return took
	})

	box.OnKey(func(ev ui.KeyEvent) bool {
		took := a.handleTerminalKey(tab, ev)
		if took {
			w.syncStickyFromSession(tab.session)
			w.repaint()
		}
		return took
	})

	box.OnFileDragOver(func(over bool) {
		if tab.Kind == "ssh" && tab.Connected {
			w.dragOver = over
			w.repaint()
		} else if w.dragOver {
			w.dragOver = false
			w.repaint()
		}
	})

	box.OnFileDrop(func(files []string) {
		if w.dragOver {
			w.dragOver = false
			w.repaint()
		}
		if tab.Kind == "ssh" && tab.Connected && len(files) > 0 {
			dropDir := firstNonEmpty(tab.CWD, a.sshWS.statsByHost[tab.HostID].HomeDir, "")
			a.uploadDroppedFilesToSSH(tab.HostID, dropDir, files)
		}
	})

	box.ContextMenu(func(m *ui.Menu) {
		a.buildTerminalContextMenu(m, tab)
	})

	box.Children(func() {
		a.renderSSHTerminalStickyOverlay(p, tab)
	})

	ui.Effect(func() {
		a.termRev.Get()
		a.modalRev.Get()
		if w.pendingFocus && w.handle.Valid() && !a.hasSSHModalOpen() {
			w.pendingFocus = false
			w.handle.Focus()
		}
		w.repaint()
	})

	ui.OnCleanup(func() {
		w.stopAutoScroll()
		if w.focused {
			w.focused = false
			a.refreshFocusedTerminalFlag()
		}
	})

	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		sshCfg := a.sshCfg
		if sshCfg.FontSize >= 10 && sshCfg.FontSize <= 24 && w.fontSize != sshCfg.FontSize {
			w.setFontSize(sshCfg.FontSize)
		}
		w.showTimestamps = tab.ShowTimestamps
		w.timeLoc = a.effectiveTimeLocation()
		themePreset := sshCfg.ThemePreset
		if themePreset == "" {
			themePreset = "auto"
		}
		tp, themeKey := a.resolveSSHTerminalPalette(p.Dark, themePreset)

		hlProfile := normalizeHighlightProfile(sshCfg.HighlightProfile)
		var customRules []sshcore.HighlightRule
		hlSig := hlProfile
		if a.sshWS != nil {
			customRules = a.sshWS.hlRules
			if len(customRules) > 0 {
				if a.sshWS.cachedHLSigProfile != hlProfile || a.sshWS.cachedHLSigRev != a.sshWS.hlRulesRev || a.sshWS.cachedHLSig == "" {
					a.sshWS.cachedHLSig = highlightRulesSignature(hlProfile, customRules)
					a.sshWS.cachedHLSigProfile = hlProfile
					a.sshWS.cachedHLSigRev = a.sshWS.hlRulesRev
				}
				hlSig = a.sshWS.cachedHLSig
			}
		}
		if w.cachedHighlightSig != hlSig {
			clear(w.lineCache)
			w.lineCacheOrder = w.lineCacheOrder[:0]
			w.cachedHighlightSig = hlSig
		}

		var termCfg appcfg.TerminalConfig
		if a.host != nil {
			termCfg = a.host.Config().Terminal
		} else {
			termCfg = appcfg.DefaultConfig().Terminal
		}
		barMode := termCfg.NormalizedScrollbarMode()
		barStyle := termtheme.ResolveScrollbarStyle(termCfg, tp.Fg, p.Dark)
		w.scrollbarMode = barMode
		w.scrollbarStyle = barStyle

		focusedPane := a.sshWS != nil && a.sshWS.focusedTabID == tab.ID
		w.drawTerminal(pt, r, tab, a, tp, p.Dark, themeKey, monoFont, focusedPane && w.focused, sshCfg.CursorStyle, sshCfg.CursorBlink, sshCfg.LogHighlightEnabled, hlProfile, hlSig, customRules, w.dragOver, w.hovered, barMode, barStyle)
	})
}

func (a *Module) resolveSSHTerminalPalette(appDark bool, preset string) (termThemePalette, string) {
	norm := strings.ToLower(strings.TrimSpace(preset))
	if norm == "" || norm == "auto" {
		if a.host != nil {
			cfg := a.host.Config()
			lightTh, darkTh := a.termThemeCache.Resolve(cfg, a.customTermSchemes, a.customTermSchemesRev)
			active := termtheme.Active(lightTh, darkTh, appDark)
			if active != nil {
				pal := terminalThemeToSSHPalette(active)
				// 缓存键纳入自定义配色版本与实际解析调色板指纹，同名自定义配色更新时强制失效旧行缓存
				key := fmt.Sprintf("global:%s|crev=%d|pal=%016x", cfg.Terminal.ThemeFingerprint(cfg.EffectiveThemeBrightness()), a.customTermSchemesRev, pal.colorHash())
				return pal, key
			}
		}
		return terminalPaletteFor(appDark, "auto"), "auto"
	}
	return terminalPaletteFor(appDark, norm), norm
}

func (p termThemePalette) colorHash() uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	mix := func(c style.Color) {
		h ^= uint64(c.R)
		h *= prime64
		h ^= uint64(c.G)
		h *= prime64
		h ^= uint64(c.B)
		h *= prime64
		h ^= uint64(c.A)
		h *= prime64
	}
	mix(p.Bg)
	mix(p.Fg)
	mix(p.Cursor)
	mix(p.CursorFg)
	mix(p.Selection)
	mix(p.SearchBg)
	mix(p.SearchCur)
	for i := range p.Ansi16 {
		mix(p.Ansi16[i])
	}
	return h
}

func terminalThemeToSSHPalette(th *terminal.Theme) termThemePalette {
	if th == nil {
		return terminalPaletteFor(true, "obsidian")
	}
	cursor := th.Cursor
	if cursor.A == 0 {
		cursor = th.Foreground
	}
	cursorFg := th.CursorText
	if cursorFg.A == 0 {
		cursorFg = th.Background
	}
	sel := th.Selection
	if sel.A == 0 {
		sel = style.RGBA(56, 189, 248, 0.28)
	}
	searchBg := th.Search
	if searchBg.A == 0 {
		searchBg = style.RGBA(251, 191, 36, 0.30)
	}
	searchCur := th.SearchSelected
	if searchCur.A == 0 {
		searchCur = style.RGBA(251, 191, 36, 0.58)
	}
	return termThemePalette{
		Bg:        th.Background,
		Fg:        th.Foreground,
		Cursor:    cursor,
		CursorFg:  cursorFg,
		Selection: sel,
		SearchBg:  searchBg,
		SearchCur: searchCur,
		Ansi16:    th.Palette,
	}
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

	m.Item(i18n.T("t_ssh_ctx_copy")).Shortcut(ui.Ctrl, ui.KeyC).Disabled(!hasSel).OnClick(uikit.Action(func() {
		a.copyTerminalTextSilent(selText)
		w.hasSel = false
	}))
	m.Item(i18n.T("t_ssh_ctx_paste")).Shortcut(ui.Ctrl, ui.KeyV).Disabled(!hasSess).OnClick(uikit.Action(func() {
		a.pasteIntoTerminal(tab)
	}))
	m.Item(i18n.T("t_terminal_select_all_short")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyA).Disabled(!hasSess).OnClick(uikit.Action(func() {
		w.selectAll(tab.session)
		if a.sshCfg.CopyOnSelect {
			if text, ok := w.selectedText(tab.session); ok {
				a.copyTerminalTextSilent(text)
			}
		}
	}))
	m.Item(i18n.T("t_terminal_copy_all_short")).Disabled(!hasSess).OnClick(uikit.Action(func() {
		a.copySSHTabAllText(tab)
	}))
	m.Separator()
	m.Item(i18n.T("t_ssh_ctx_ai_diagnose")).Disabled(!hasSess).OnClick(uikit.Action(func() {
		a.openSSHAIDiagnoseModal(tab, selText)
	}))
	m.Item(i18n.T("t_ssh_ctx_ai_cmdgen")).OnClick(uikit.Action(func() {
		a.openSSHAICommandGenModal(tab, "")
	}))
	m.Separator()
	m.Item(i18n.T("t_ssh_ctx_watch")).Disabled(!hasSess).OnClick(uikit.Action(func() {
		a.openTabWatchModal(tab)
	}))
	paused := hasSess && tab.session.IsPaused()
	freezeLbl := i18n.T("t_ssh_ctx_freeze")
	if paused {
		freezeLbl = i18n.T("t_ssh_ctx_resume")
	}
	m.Item(freezeLbl).Disabled(!hasSess).OnClick(uikit.Action(func() {
		tab.session.SetPaused(!paused)
	}))
	m.Separator()
	m.Item(i18n.T("t_ssh_ctx_reset")).Disabled(!hasSess).OnClick(uikit.Action(func() {
		tab.session.ResetTerminal()
	}))
	m.Item(i18n.T("t_ssh_ctx_clear_scrollback")).Disabled(!hasSess).OnClick(uikit.Action(func() {
		tab.session.ClearScrollback()
	}))
	m.Item(i18n.T("t_ssh_ctx_export_text")).Disabled(!hasSess).OnClick(uikit.Action(func() {
		a.exportTabTranscript(tab)
	}))
}

func (w *terminalWidgetState) drawTerminal(pt *ui.Painter, r ui.Rect, tab *sshTerminalTab, a *Module, tp termThemePalette, dark bool, themeKey, monoFont string, hasFocus bool, cursorPref string, cursorBlink bool, hlEnabled bool, hlProfile, hlSig string, customRules []sshcore.HighlightRule, dragOver bool, hovered bool, barMode string, barStyle ui.ScrollbarStyle) {
	w.ensureMetrics(monoFont)
	w.lastW = r.W
	w.lastH = r.H
	pt.Fill(r, tp.Bg, 0)

	var snap termemu.FrameSnapshot
	if tab.session != nil {
		snap = tab.session.Snapshot()
		w.lastSnap = snap
	}

	tsPrefixW := float32(0)
	if tab.ShowTimestamps && !snap.AltScreen {
		tsPrefixW = float32(termTimestampCols) * w.cellW
	}

	// 根据视口实际像素（扣除时间戳前缀列与滚动条）计算行列并自动通知 PTY Resize
	reservedBarW := float32(0)
	if !snap.AltScreen {
		switch barMode {
		case "always":
			reservedBarW = barStyle.TrackWidth
		case "hover":
			reservedBarW = min(barStyle.TrackWidth, float32(10))
		}
	}
	availW := r.W - termPadX*2 - tsPrefixW - reservedBarW - 2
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
		msg := a.sshTabStatus(tab)
		if msg == "" {
			msg = i18n.T("t_terminal_widget_connecting")
		}
		msgFS := w.fontSize
		if msgFS <= 0 {
			msgFS = 13
		}
		l := pt.ShapeText(msg, style.FontSize(msgFS), max(r.W-32, 0))
		pt.Text(l, r.X+16, r.Y+16, tp.Fg)
		if !tab.Connecting && !tab.Connected {
			hintKey := "t_ssh_canvas_press_r_reconnect"
			if tab.HostKeyChanged != nil {
				hintKey = "t_ssh_canvas_press_r_verify_hostkey"
			}
			hint := i18n.T(hintKey)
			hl := pt.ShapeText(hint, style.FontSize(max(float32(10), msgFS-1)), max(r.W-32, 0))
			pt.Text(hl, r.X+16, r.Y+16+l.Height+10, tp.Fg.Alpha(0.64))
		}
		return
	}

	originX := r.X + termPadX + tsPrefixW

	// 复用按 (searchGen, matchCount) 缓存的搜索结果行查找表，避免打开搜索栏时每帧重建 map
	var searchByLine map[int][]int
	if len(w.searchMatches) > 0 {
		if w.cachedSearchByLine == nil || w.cachedSearchByLineGen != w.searchGen || w.cachedSearchByLineLen != len(w.searchMatches) {
			byLine := make(map[int][]int, 16)
			for idx, m := range w.searchMatches {
				byLine[m.AbsLine] = append(byLine[m.AbsLine], idx)
			}
			w.cachedSearchByLine = byLine
			w.cachedSearchByLineGen = w.searchGen
			w.cachedSearchByLineLen = len(w.searchMatches)
		}
		searchByLine = w.cachedSearchByLine
	} else if w.cachedSearchByLine != nil {
		w.cachedSearchByLine = nil
		w.cachedSearchByLineLen = 0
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
		var runBg style.Color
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
		if h := w.hoverLink; h.target != "" && w.hoverRev == snap.Revision && w.hoverPos.line == line.AbsIndex {
			pt.Line(originX+float32(h.start)*w.cellW, rowY+w.cellH-1.5, originX+float32(h.end)*w.cellW, rowY+w.cellH-1.5, 1, tp.Ansi16[6])
		}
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
			pt.RepaintAfter(termBlinkInterval - phase%termBlinkInterval)
		}
		if showCursor {
			if !hasFocus {
				pt.Border(ui.Rect{X: cx, Y: cy, W: w.cellW, H: w.cellH}, tp.Cursor.Alpha(0.75), 1, 1)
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
		pt.Fill(imeRect, style.Hex("#1E293B"), 3)
		pt.Border(imeRect, tp.Cursor, 1, 3)
		pt.Glyphs(gs, px+4, py+w.ascent, style.Hex("#F8FAFC"))
		pt.Line(px+3, py+w.cellH-1.5, px+boxW-3, py+w.cellH-1.5, 1.5, tp.Cursor)
	}

	// 8. 右侧可配置 Scrollback 滚动条（与主终端 / 代码工作台共用配置，支持拖拽与轨道点击）
	if barMode != "hidden" && !snap.AltScreen {
		if snap.ScrollbackLen > 0 {
			if barMode == "always" || hovered || w.scrollbarDrag {
				sb := ui.Scrollbar{
					Box:     r,
					View:    float32(max(1, snap.Rows)),
					Content: float32(snap.ScrollbackLen + max(1, snap.Rows)),
					Offset:  float32(snap.ScrollbackLen - snap.ScrollOffset),
					Style:   barStyle,
				}
				pt.Scrollbar(sb, ui.ScrollbarState{
					Hovered:  w.scrollbarHover,
					Dragging: w.scrollbarDrag,
				})
			}
		} else if barMode == "always" {
			termtheme.DrawIdleScrollbar(pt, r, barStyle, tp.Fg)
		}
	}

	// 9. 拖拽本地文件悬停高亮上传提示框
	if dragOver {
		pt.Fill(r, tp.Cursor.Alpha(0.10), 0)
		pt.Border(ui.Rect{X: r.X + 3, Y: r.Y + 3, W: r.W - 6, H: r.H - 6}, tp.Cursor, 2, 6)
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
		customHL = computeLineCustomHighlightsWithSig(line.Cells, hlProfile, hlSig, customRules, tp)
		if customHL != nil {
			urlStart := -1
			bgStart := -1
			var bgColor style.Color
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

	cellColor := func(idx int, cell termemu.SnapshotCell) style.Color {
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

		// 将连续同样式的纯 ASCII 单宽字符（含 0x20 空格）合并为单次 Shape，大幅削减逐词 Shape 次数；
		// 宽字符/非 ASCII 仍按精确格位定位，且裁剪 run 尾部空白避免无谓排版。
		if cell.Width == 1 && isPlainASCII(cell.Text) {
			startCol := col
			var sb strings.Builder
			lastNonSpaceLen := 0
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
				sb.WriteByte(c2.Text[0])
				if c2.Text[0] != ' ' {
					lastNonSpaceLen = sb.Len()
				}
				col++
			}
			if lastNonSpaceLen > 0 {
				txt := sb.String()[:lastNonSpaceLen]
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
			}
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
	return b >= 0x20 && b <= 0x7e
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

func (a *Module) handleTerminalPointerHover(tab *sshTerminalTab, x, y float32) {
	if tab == nil || tab.widget == nil {
		return
	}
	w := tab.widget
	hover := w.scrollbarDrag || w.overSSHScrollbar(x, y)
	if hover != w.scrollbarHover {
		w.scrollbarHover = hover
		w.repaint()
	}
}

func (a *Module) handleTerminalPointer(tab *sshTerminalTab, ev ui.PointerEvent) bool {
	if tab == nil || tab.widget == nil {
		return false
	}
	w := tab.widget
	w.blinkBase = time.Now()

	switch ev.Kind {
	case ui.PointerPress:
		a.touchSSHVaultActivity()
		prevFocused := ""
		if a.sshWS != nil {
			prevFocused = a.sshWS.focusedTabID
		}
		a.focusSSHTab(tab.ID)
		if prevFocused != tab.ID && w.handle.Valid() {
			a.bumpTerm()
		}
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
			if w.overSSHScrollbar(ev.X, ev.Y) {
				sb, ok := w.sshScrollbarForRect()
				if ok {
					thumbY, thumbH := sb.Thumb()
					w.scrollbarGrabY = thumbH / 2
					if ev.Y >= thumbY && ev.Y < thumbY+thumbH {
						w.scrollbarGrabY = ev.Y - thumbY
					}
					w.scrollbarDrag = true
					w.scrollbarHover = true
					w.selecting = false
					w.dragSSHScrollbar(tab.session, ev.Y)
					return true
				}
			}
			pos := w.hitCell(ev.X, ev.Y, w.lastSnap)
			if ev.Mods&ui.Cmd != 0 && w.insideTextGrid(ev.X, ev.Y) {
				if link := sshWebLinkAt(w.lastSnap, pos); link.target != "" {
					a.openSSHWebLink(link.target)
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
			w.dragPointerX, w.dragPointerY = ev.X, ev.Y
			w.autoScroll.Reset()
			if ev.Mods&ui.Shift != 0 && (w.hasSel || w.selAnchor != (termCellPos{})) {
				w.selecting = true
				w.rectSel = ev.Mods&ui.Alt != 0
				w.selHead = pos
				w.hasSel = pos != w.selAnchor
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

	case ui.PointerMove:
		w.scrollbarHover = w.scrollbarDrag || w.overSSHScrollbar(ev.X, ev.Y)
		if w.scrollbarDrag && tab.session != nil {
			w.dragSSHScrollbar(tab.session, ev.Y)
			return true
		}
		if w.selecting && ev.Button == 0 {
			w.dragPointerX, w.dragPointerY = ev.X, ev.Y
			if ev.Mods&ui.Alt != 0 {
				w.rectSel = true
			}
			pos := w.hitCell(ev.X, ev.Y, w.lastSnap)
			w.selHead = pos
			w.hasSel = pos != w.selAnchor
			return true
		}
		return false

	case ui.PointerRelease, ui.PointerCancel:
		if ev.Button == 0 && w.scrollbarDrag {
			w.scrollbarDrag = false
			w.scrollbarHover = w.overSSHScrollbar(ev.X, ev.Y)
			return true
		}
		if ev.Button == 1 && w.suppressRightClickMenu {
			return true
		}
		if w.selecting {
			w.selecting = false
			w.stopAutoScroll()
			if a.sshCfg.CopyOnSelect {
				if text, ok := w.selectedText(tab.session); ok {
					a.copyTerminalTextSilent(text)
				}
			}
			return true
		}
		return false
	}
	return false
}

func (a *Module) handleTerminalScroll(tab *sshTerminalTab, ev ui.ScrollEvent) bool {
	if tab == nil || tab.widget == nil {
		return false
	}
	w := tab.widget
	w.blinkBase = time.Now()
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
			if w.handle.Valid() {
				a.bumpTerm()
			}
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
}

func (a *Module) handleTerminalText(tab *sshTerminalTab, text string) bool {
	if tab == nil || tab.widget == nil {
		return false
	}
	w := tab.widget
	w.blinkBase = time.Now()
	a.touchSSHVaultActivity()
	w.preeditText = ""
	if text == "" {
		return false
	}
	if !tab.Connected && !tab.Connecting {
		if strings.EqualFold(strings.TrimSpace(text), "r") {
			a.ReconnectTab(tab)
			a.bumpTerm()
			return true
		}
		return false
	}
	w.hasSel = false
	a.recordMacroTextIfActive(tab, text)
	if strings.ContainsAny(text, "\r\n") {
		a.pasteTerminalText(tab, text)
	} else {
		a.dispatchTerminalText(tab, text)
	}
	return true
}

func (a *Module) handleTerminalKey(tab *sshTerminalTab, ev ui.KeyEvent) bool {
	if tab == nil || tab.widget == nil {
		return false
	}
	tab.widget.blinkBase = time.Now()
	a.touchSSHVaultActivity()
	return a.handleTerminalKeyDown(tab, ev)
}

func (w *terminalWidgetState) sshScrollbarForRect() (ui.Scrollbar, bool) {
	if w.scrollbarMode == "hidden" || w.lastSnap.AltScreen || w.lastSnap.ScrollbackLen <= 0 || w.lastW <= 0 || w.lastH <= 0 {
		return ui.Scrollbar{}, false
	}
	return ui.Scrollbar{
		Box:     ui.Rect{X: 0, Y: 0, W: w.lastW, H: w.lastH},
		View:    float32(max(1, w.lastSnap.Rows)),
		Content: float32(w.lastSnap.ScrollbackLen + max(1, w.lastSnap.Rows)),
		Offset:  float32(w.lastSnap.ScrollbackLen - w.lastSnap.ScrollOffset),
		Style:   w.scrollbarStyle,
	}, true
}

func (w *terminalWidgetState) overSSHScrollbar(x, y float32) bool {
	if w.scrollbarMode == "hidden" || w.lastSnap.AltScreen || w.lastSnap.ScrollbackLen <= 0 || w.lastW <= 0 || w.lastH <= 0 {
		return false
	}
	tw := w.scrollbarStyle.TrackWidth
	if tw < 10 {
		tw = 10
	}
	return x >= w.lastW-tw && x <= w.lastW && y >= 0 && y <= w.lastH
}

func (w *terminalWidgetState) dragSSHScrollbar(sess *termemu.Session, y float32) {
	if sess == nil {
		return
	}
	sb, ok := w.sshScrollbarForRect()
	if !ok {
		return
	}
	topOffset := int(math.Round(float64(sb.OffsetAt(y - w.scrollbarGrabY))))
	scrollOffset := w.lastSnap.ScrollbackLen - topOffset
	sess.SetScrollOffset(scrollOffset)
	w.lastSnap = sess.Snapshot()
	w.bumpSticky()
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
	if separators == defaultSSHWordSeparators {
		if link := sshWebLinkAt(snap, pos); link.target != "" {
			w.selAnchor = termCellPos{line: pos.line, col: link.start}
			w.selHead = termCellPos{line: pos.line, col: link.end - 1}
			w.hasSel = true
			return
		}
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

func (w *terminalWidgetState) selectAll(sess *termemu.Session) {
	if sess == nil {
		return
	}
	snap := sess.Snapshot()
	w.lastSnap = snap
	totalLines := snap.ScrollbackLen + snap.Rows
	if totalLines <= 0 || snap.Cols <= 0 {
		return
	}
	w.rectSel = false
	w.selAnchor = termCellPos{line: 0, col: 0}
	w.selHead = termCellPos{line: totalLines - 1, col: snap.Cols - 1}
	w.hasSel = true
}

func (a *Module) copySSHTabAllText(tab *sshTerminalTab) {
	if tab == nil || tab.session == nil {
		return
	}
	cleaned := termkit.TrimTerminalCopyText(tab.session.ExportTranscript())
	if cleaned == "" {
		a.pushToast(i18n.T("t_terminal_copy_all_short"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	a.copyTerminalTextSilent(cleaned)
	lines := strings.Count(cleaned, "\n") + 1
	a.pushToast(
		i18n.T("t_common_copied"),
		i18n.Tf("t_terminal_copy_all_toast", i18n.Args{"lines": lines}),
		"success",
	)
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

func (a *Module) handleTerminalKeyDown(tab *sshTerminalTab, ev ui.KeyEvent) bool {
	w := tab.widget
	ctrl := ev.Mods&ui.Ctrl != 0
	shift := ev.Mods&ui.Shift != 0
	alt := ev.Mods&ui.Alt != 0

	// 终端常用快捷键：Ctrl+Shift+A 全选，Ctrl+Shift+C / Ctrl+Insert 复制，Ctrl+V / Ctrl+Shift+V / Shift+Insert 粘贴，Ctrl+C 有选区复制无选区发中断
	if ctrl && shift && ev.Key == ui.KeyA && tab.session != nil {
		w.selectAll(tab.session)
		if a.sshCfg.CopyOnSelect {
			if text, ok := w.selectedText(tab.session); ok {
				a.copyTerminalTextSilent(text)
			}
		}
		return true
	}
	if (ctrl && shift && ev.Key == ui.KeyC) || (ctrl && !shift && !alt && ev.Key == ui.KeyInsert) {
		if text, ok := w.selectedText(tab.session); ok {
			a.copyTerminalTextSilent(text)
			w.hasSel = false
		}
		return true
	}
	if (ctrl && shift && ev.Key == ui.KeyV) || (ctrl && !shift && !alt && ev.Key == ui.KeyV) || (shift && ev.Key == ui.KeyInsert) {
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
	if a.host != nil {
		if kb, ok := termtheme.MatchCustomKeybinding(ev.Mods, ev.Key, a.host.Config().Terminal.Keybindings); ok {
			switch strings.ToLower(strings.TrimSpace(kb.Action)) {
			case termkit.KeyActionUnbound:
				if tab.session == nil {
					return false
				}
				return a.dispatchSSHWidgetKey(tab, ev)
			case termkit.KeyActionInsertNewline:
				w.hasSel = false
				a.recordMacroKeyIfActive(tab, ev)
				a.dispatchTerminalRaw(tab, []byte("\x1b\r"))
				return true
			case termkit.KeyActionSendInput:
				if data := termkit.DecodeSendInput(kb.Input); len(data) > 0 {
					w.hasSel = false
					a.recordMacroKeyIfActive(tab, ev)
					a.dispatchTerminalRaw(tab, data)
					return true
				}
			case termkit.KeyActionSearch:
				a.openSSHTerminalSearchFromWidget(tab, w)
				return true
			case termkit.KeyActionSearchCommandHistory:
				a.openSSHCommandPaletteFor(tab, "history")
				if w.handle.Valid() {
					a.bumpModal()
				}
				return true
			case termkit.KeyActionCopyAll:
				if tab.session != nil {
					w.selectAll(tab.session)
					if text, ok := w.selectedText(tab.session); ok {
						a.copyTerminalTextSilent(text)
						w.hasSel = false
					}
					return true
				}
			case termkit.KeyActionClearScreen:
				if tab.session != nil {
					w.hasSel = false
					a.dispatchTerminalRaw(tab, []byte{0x0c})
					return true
				}
			}
		}
	}
	if ctrl && !shift && !alt && (ev.Key == ui.KeyUp || ev.Key == ui.KeyDown) && tab.session != nil {
		dir := 1
		if ev.Key == ui.KeyUp {
			dir = -1
		}
		if _, ok := tab.session.JumpCommandAnchor(dir); ok {
			return true
		}
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyEqual {
		nextSz := min(float32(24), w.fontSize+1)
		w.setFontSize(nextSz)
		a.sshCfg.FontSize = nextSz
		a.saveSSHConfigAsync()
		if w.handle.Valid() {
			a.bumpTerm()
		}
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.KeyMinus {
		nextSz := max(float32(10), w.fontSize-1)
		w.setFontSize(nextSz)
		a.sshCfg.FontSize = nextSz
		a.saveSSHConfigAsync()
		if w.handle.Valid() {
			a.bumpTerm()
		}
		return true
	}
	if ctrl && !shift && !alt && ev.Key == ui.Key0 {
		w.setFontSize(appcfg.DefaultTerminalFontSize)
		a.sshCfg.FontSize = appcfg.DefaultTerminalFontSize
		a.saveSSHConfigAsync()
		if w.handle.Valid() {
			a.bumpTerm()
		}
		return true
	}
	if ctrl && shift && ev.Key == ui.KeyF {
		a.openSSHTerminalSearchFromWidget(tab, w)
		return true
	}
	if ctrl && shift && ev.Key == ui.KeyP {
		a.openSSHCommandPalette()
		if w.handle.Valid() {
			a.bumpModal()
		}
		return true
	}
	if ev.Mods == ui.Ctrl|ui.Shift && ev.Key == ui.KeyH {
		a.openSSHCommandPaletteFor(tab, "history")
		if w.handle.Valid() {
			a.bumpModal()
		}
		return true
	}
	// 断线或未连接状态按 R / Enter 立即一键重连（兼容 MobaXterm / Xshell 习惯）
	if !tab.Connected && !tab.Connecting && !ctrl && !alt && (ev.Key == ui.KeyEnter || ev.Key == ui.KeyR) {
		a.ReconnectTab(tab)
		a.bumpTerm()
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

	return a.dispatchSSHWidgetKey(tab, ev)
}

func (a *Module) dispatchSSHWidgetKey(tab *sshTerminalTab, ev ui.KeyEvent) bool {
	w := tab.widget
	ctrl, alt := ev.Mods&ui.Ctrl != 0, ev.Mods&ui.Alt != 0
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

func (a *Module) recordMacroKeyIfActive(tab *sshTerminalTab, ev ui.KeyEvent) {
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

func macroKeyNameFromInput(ev ui.KeyEvent) string {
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

func mygoKeyToUVKey(ev ui.KeyEvent) (uv.KeyPressEvent, bool) {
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
