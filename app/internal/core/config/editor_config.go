package appcfg

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// 全局编辑器安全边界与默认常量
const (
	DefaultEditorLineHeight       float32 = 1.5
	MinEditorLineHeight           float32 = 1.1
	MaxEditorLineHeight           float32 = 2.2
	DefaultEditorTabSize          int     = 4
	MinEditorTabSize              int     = 1
	MaxEditorTabSize              int     = 16
	MinEditorRulerCol             int     = 20
	MaxEditorRulerCol             int     = 400
	MaxEditorRulerCount           int     = 8
	MinEditorWrapColumn           int     = 40
	MaxEditorWrapColumn           int     = 240
	DefaultEditorScrollMargin     int     = 3
	MaxEditorScrollMargin         int     = 12
	DefaultEditorHoverDelayMs     int     = 600
	MinEditorHoverDelayMs         int     = 100
	MaxEditorHoverDelayMs         int     = 2000
	DefaultEditorAutoSaveDelayMs  int     = 1000
	MinEditorAutoSaveDelayMs      int     = 300
	MaxEditorAutoSaveDelayMs      int     = 10000
	DefaultLocalHistoryDays       int     = 30
	MinLocalHistoryDays           int     = 1
	MaxLocalHistoryDays           int     = 365
	DefaultLocalHistoryMaxEntries int     = 50
	MinLocalHistoryMaxEntries     int     = 5
	MaxLocalHistoryMaxEntries     int     = 500
)

// EditorConfig 控制全仓代码编辑器与 Diff 视图的全局默认排版、缩进、行长指示线、交互、保存与历史策略。
type EditorConfig struct {
	// 字体与排版（字号、等宽字体/字重与小地图沿用 Config 顶层字段向后兼容）
	LineHeight       float32 `toml:"line_height,omitempty" json:"lineHeight,omitempty"`
	DisableLigatures bool    `toml:"disable_ligatures,omitempty" json:"disableLigatures,omitempty"`
	FontFeatures     string  `toml:"font_features,omitempty" json:"fontFeatures,omitempty"`

	// 缩进、自动换行与行长指示线（标尺）
	TabSize             int    `toml:"tab_size,omitempty" json:"tabSize,omitempty"`
	IndentStyle         string `toml:"indent_style,omitempty" json:"indentStyle,omitempty"` // detect | auto | spaces | tabs
	Rulers              []int  `toml:"rulers,omitempty" json:"rulers,omitempty"`
	SoftWrap            *bool  `toml:"soft_wrap,omitempty" json:"softWrap,omitempty"`
	WrapColumn          int    `toml:"wrap_column,omitempty" json:"wrapColumn,omitempty"` // 0 = viewport width
	WrapIndent          string `toml:"wrap_indent,omitempty" json:"wrapIndent,omitempty"` // same | none | deeper
	DisableEditorConfig bool   `toml:"disable_editorconfig,omitempty" json:"disableEditorConfig,omitempty"`

	// 视觉引导线、光标与滚动
	LineNumbers          string `toml:"line_numbers,omitempty" json:"lineNumbers,omitempty"` // on | relative | off
	Whitespace           string `toml:"whitespace,omitempty" json:"whitespace,omitempty"`    // selection | boundary | trailing | all | none
	HideIndentGuides     bool   `toml:"hide_indent_guides,omitempty" json:"hideIndentGuides,omitempty"`
	DisableStickyScroll  bool   `toml:"disable_sticky_scroll,omitempty" json:"disableStickyScroll,omitempty"`
	DisableActiveLine    bool   `toml:"disable_active_line,omitempty" json:"disableActiveLine,omitempty"`
	DisableFolding       bool   `toml:"disable_folding,omitempty" json:"disableFolding,omitempty"`
	CursorShape          string `toml:"cursor_shape,omitempty" json:"cursorShape,omitempty"` // bar | block | underline
	KeepScrollbars       bool   `toml:"keep_scrollbars,omitempty" json:"keepScrollbars,omitempty"`
	HideScrollbarCarets  bool   `toml:"hide_scrollbar_carets,omitempty" json:"hideScrollbarCarets,omitempty"`
	DisableScrollPastEnd bool   `toml:"disable_scroll_past_end,omitempty" json:"disableScrollPastEnd,omitempty"`
	ScrollMargin         int    `toml:"scroll_margin,omitempty" json:"scrollMargin,omitempty"` // 0=默认3行, -1=关闭(0行), 1..12=自定义

	// 编辑与智能辅助
	DisableAutoClose       bool   `toml:"disable_auto_close,omitempty" json:"disableAutoClose,omitempty"`
	DisableExtendComments  bool   `toml:"disable_extend_comments,omitempty" json:"disableExtendComments,omitempty"`
	DisablePointerHover    bool   `toml:"disable_pointer_hover,omitempty" json:"disablePointerHover,omitempty"`
	HoverDelayMs           int    `toml:"hover_delay_ms,omitempty" json:"hoverDelayMs,omitempty"`
	DisableDefinitionClick bool   `toml:"disable_definition_click,omitempty" json:"disableDefinitionClick,omitempty"`
	MultiCursorModifier    string `toml:"multi_cursor_modifier,omitempty" json:"multiCursorModifier,omitempty"` // alt | cmd
	VimMode                bool   `toml:"vim_mode,omitempty" json:"vimMode,omitempty"`
	DisableEmmet           bool   `toml:"disable_emmet,omitempty" json:"disableEmmet,omitempty"`
	DisableSnippets        bool   `toml:"disable_snippets,omitempty" json:"disableSnippets,omitempty"`
	DisableLSP             bool   `toml:"disable_lsp,omitempty" json:"disableLsp,omitempty"`
	DisableInlayHints      bool   `toml:"disable_inlay_hints,omitempty" json:"disableInlayHints,omitempty"`

	// 保存、标签与 Diff 偏好
	AutoSaveMode              string `toml:"auto_save_mode,omitempty" json:"autoSaveMode,omitempty"` // off | onFocusChange | afterDelay
	AutoSaveDelayMs           int    `toml:"auto_save_delay_ms,omitempty" json:"autoSaveDelayMs,omitempty"`
	FormatOnSave              bool   `toml:"format_on_save,omitempty" json:"formatOnSave,omitempty"`
	TrimTrailingOnSave        bool   `toml:"trim_trailing_on_save,omitempty" json:"trimTrailingOnSave,omitempty"`
	InsertNewlineOnSave       bool   `toml:"insert_newline_on_save,omitempty" json:"insertNewlineOnSave,omitempty"`
	DefaultLineEnding         string `toml:"default_line_ending,omitempty" json:"defaultLineEnding,omitempty"` // LF | CRLF
	LocalHistoryRetentionDays int    `toml:"local_history_retention_days,omitempty" json:"localHistoryRetentionDays,omitempty"`
	LocalHistoryMaxEntries    int    `toml:"local_history_max_entries,omitempty" json:"localHistoryMaxEntries,omitempty"`
	TabMode                   string `toml:"tab_mode,omitempty" json:"tabMode,omitempty"` // horizontal | vertical
	DisablePreviewTabs        bool   `toml:"disable_preview_tabs,omitempty" json:"disablePreviewTabs,omitempty"`
	DiffLayout                string `toml:"diff_layout,omitempty" json:"diffLayout,omitempty"` // split | unified
	DiffSoftWrap              *bool  `toml:"diff_soft_wrap,omitempty" json:"diffSoftWrap,omitempty"`
}

// DefaultEditorConfig 返回开箱即用、对齐现代 IDE 最佳实践的默认全局编辑器配置。
func DefaultEditorConfig() EditorConfig {
	return EditorConfig{
		LineHeight:                DefaultEditorLineHeight,
		TabSize:                   DefaultEditorTabSize,
		IndentStyle:               "detect",
		WrapIndent:                "same",
		LineNumbers:               "on",
		Whitespace:                "selection",
		CursorShape:               "bar",
		HoverDelayMs:              DefaultEditorHoverDelayMs,
		MultiCursorModifier:       "alt",
		AutoSaveMode:              "off",
		AutoSaveDelayMs:           DefaultEditorAutoSaveDelayMs,
		DefaultLineEnding:         "LF",
		LocalHistoryRetentionDays: DefaultLocalHistoryDays,
		LocalHistoryMaxEntries:    DefaultLocalHistoryMaxEntries,
		TabMode:                   "horizontal",
		DiffLayout:                "split",
	}
}

// Normalize 规范化所有编辑器全局配置字段的合法范围与默认值。
func (e *EditorConfig) Normalize() {
	if e == nil {
		return
	}
	e.LineHeight = e.EffectiveLineHeight()
	e.FontFeatures = strings.TrimSpace(e.FontFeatures)
	e.TabSize = e.EffectiveTabSize()
	e.IndentStyle = e.NormalizedIndentStyle()
	e.Rulers = NormalizeEditorRulers(e.Rulers)
	e.WrapColumn = e.EffectiveWrapColumn()
	e.WrapIndent = e.NormalizedWrapIndent()
	e.LineNumbers = e.NormalizedLineNumbers()
	e.Whitespace = e.NormalizedWhitespace()
	e.CursorShape = e.NormalizedCursorShape()
	if e.ScrollMargin < -1 {
		e.ScrollMargin = -1
	} else if e.ScrollMargin > MaxEditorScrollMargin {
		e.ScrollMargin = MaxEditorScrollMargin
	}
	e.HoverDelayMs = e.EffectiveHoverDelayMs()
	e.MultiCursorModifier = e.NormalizedMultiCursorModifier()
	e.AutoSaveMode = e.NormalizedAutoSaveMode()
	e.AutoSaveDelayMs = e.EffectiveAutoSaveDelayMs()
	e.DefaultLineEnding = e.NormalizedDefaultLineEnding()
	e.LocalHistoryRetentionDays = e.EffectiveLocalHistoryRetentionDays()
	e.LocalHistoryMaxEntries = e.EffectiveLocalHistoryMaxEntries()
	e.TabMode = e.NormalizedTabMode()
	e.DiffLayout = e.NormalizedDiffLayout()
}

// EffectiveLineHeight 返回规范化后的编辑器行高倍数（1.1..2.2，默认 1.5）。
func (e EditorConfig) EffectiveLineHeight() float32 {
	v := float64(e.LineHeight)
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return DefaultEditorLineHeight
	}
	if v < float64(MinEditorLineHeight) {
		return MinEditorLineHeight
	}
	if v > float64(MaxEditorLineHeight) {
		return MaxEditorLineHeight
	}
	return float32(math.Round(v*100) / 100)
}

// EffectiveFontFeatures 返回传递给 MyGo editor.Font.Features 的 OpenType 特性串（如 "-calt, -liga, -dlig"）。
func (e EditorConfig) EffectiveFontFeatures() string {
	var out []string
	if e.DisableLigatures {
		out = append(out, "-calt", "-liga", "-dlig")
	}
	if raw := strings.TrimSpace(e.FontFeatures); raw != "" {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ';' || r == ' '
		}) {
			tok := strings.TrimSpace(part)
			if tok != "" {
				out = append(out, tok)
			}
		}
	}
	return strings.Join(out, ", ")
}

// EffectiveTabSize 返回规范化后的全局默认 TabSize（1..16，默认 4）。
func (e EditorConfig) EffectiveTabSize() int {
	if e.TabSize <= 0 {
		return DefaultEditorTabSize
	}
	if e.TabSize < MinEditorTabSize {
		return MinEditorTabSize
	}
	if e.TabSize > MaxEditorTabSize {
		return MaxEditorTabSize
	}
	return e.TabSize
}

// NormalizedIndentStyle 返回规范化后的缩进方式（detect | auto | spaces | tabs，默认 detect）。
func (e EditorConfig) NormalizedIndentStyle() string {
	switch strings.ToLower(strings.TrimSpace(e.IndentStyle)) {
	case "detect", "auto", "spaces", "tabs":
		return strings.ToLower(strings.TrimSpace(e.IndentStyle))
	default:
		return "detect"
	}
}

// NormalizeEditorRulers 清理、钳制、去重并升序排列行长指示线列号列表（20..400，最多 8 条）。
func NormalizeEditorRulers(cols []int) []int {
	if len(cols) == 0 {
		return nil
	}
	out := make([]int, 0, min(len(cols), MaxEditorRulerCount))
	seen := make(map[int]bool, len(cols))
	for _, c := range cols {
		if c < MinEditorRulerCol || c > MaxEditorRulerCol || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
		if len(out) >= MaxEditorRulerCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}

// ParseEditorRulersInput 解析逗号/空格分隔的标尺列号输入（如 "80, 120" -> [80, 120]）。
func ParseEditorRulersInput(raw string) ([]int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "off") || strings.EqualFold(trimmed, "none") || trimmed == "0" {
		return nil, true
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '，'
	})
	if len(parts) == 0 {
		return nil, true
	}
	cols := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < MinEditorRulerCol || n > MaxEditorRulerCol {
			return nil, false
		}
		cols = append(cols, n)
	}
	return NormalizeEditorRulers(cols), true
}

// FormatEditorRulers 将标尺列号格式化为简洁的逗号分隔文本（如 "80, 120"）。
func FormatEditorRulers(cols []int) string {
	norm := NormalizeEditorRulers(cols)
	if len(norm) == 0 {
		return ""
	}
	parts := make([]string, len(norm))
	for i, c := range norm {
		parts[i] = strconv.Itoa(c)
	}
	return strings.Join(parts, ", ")
}

// SoftWrapEnabled 返回新建或默认打开文件的自动换行偏好（未显式配置时默认 true）。
func (e EditorConfig) SoftWrapEnabled() bool {
	if e.SoftWrap == nil {
		return true
	}
	return *e.SoftWrap
}

// SetSoftWrapEnabled 显式设置默认自动换行偏好。
func (e *EditorConfig) SetSoftWrapEnabled(v bool) {
	b := v
	e.SoftWrap = &b
}

// EffectiveWrapColumn 返回软换行折行列宽（0 表示跟随视口宽度，正数钳制 40..240）。
func (e EditorConfig) EffectiveWrapColumn() int {
	if e.WrapColumn <= 0 {
		return 0
	}
	if e.WrapColumn < MinEditorWrapColumn {
		return MinEditorWrapColumn
	}
	if e.WrapColumn > MaxEditorWrapColumn {
		return MaxEditorWrapColumn
	}
	return e.WrapColumn
}

// NormalizedWrapIndent 返回软换行续行缩进策略（same | none | deeper，默认 same）。
func (e EditorConfig) NormalizedWrapIndent() string {
	switch strings.ToLower(strings.TrimSpace(e.WrapIndent)) {
	case "same", "none", "deeper":
		return strings.ToLower(strings.TrimSpace(e.WrapIndent))
	default:
		return "same"
	}
}

// NormalizedLineNumbers 返回行号展示模式（on | relative | off，默认 on）。
func (e EditorConfig) NormalizedLineNumbers() string {
	switch strings.ToLower(strings.TrimSpace(e.LineNumbers)) {
	case "on", "relative", "off":
		return strings.ToLower(strings.TrimSpace(e.LineNumbers))
	default:
		return "on"
	}
}

// NormalizedWhitespace 返回空白字符渲染模式（selection | boundary | trailing | all | none，默认 selection）。
func (e EditorConfig) NormalizedWhitespace() string {
	switch strings.ToLower(strings.TrimSpace(e.Whitespace)) {
	case "selection", "boundary", "trailing", "all", "none":
		return strings.ToLower(strings.TrimSpace(e.Whitespace))
	default:
		return "selection"
	}
}

// NormalizedCursorShape 返回默认编辑器光标样式（bar | block | underline，默认 bar）。
func (e EditorConfig) NormalizedCursorShape() string {
	switch strings.ToLower(strings.TrimSpace(e.CursorShape)) {
	case "bar", "block", "underline":
		return strings.ToLower(strings.TrimSpace(e.CursorShape))
	default:
		return "bar"
	}
}

// EffectiveScrollMarginLines 返回规范化后的滚动留白行数（0..12，未配置 0 返回默认 3，-1 返回 0）。
func (e EditorConfig) EffectiveScrollMarginLines() int {
	if e.ScrollMargin < 0 {
		return 0
	}
	if e.ScrollMargin == 0 {
		return DefaultEditorScrollMargin
	}
	if e.ScrollMargin > MaxEditorScrollMargin {
		return MaxEditorScrollMargin
	}
	return e.ScrollMargin
}

// StateScrollMargin 返回传递给 MyGo editor.State.ScrollMargin 的约定值（0 留白用 -1，其余直接传正数）。
func (e EditorConfig) StateScrollMargin() int {
	lines := e.EffectiveScrollMarginLines()
	if lines <= 0 {
		return -1
	}
	return lines
}

// EffectiveHoverDelayMs 返回悬停提示延迟毫秒数（100..2000，默认 600）。
func (e EditorConfig) EffectiveHoverDelayMs() int {
	if e.HoverDelayMs <= 0 {
		return DefaultEditorHoverDelayMs
	}
	if e.HoverDelayMs < MinEditorHoverDelayMs {
		return MinEditorHoverDelayMs
	}
	if e.HoverDelayMs > MaxEditorHoverDelayMs {
		return MaxEditorHoverDelayMs
	}
	return e.HoverDelayMs
}

// NormalizedMultiCursorModifier 返回多光标点击修饰键（alt | cmd，默认 alt）。
func (e EditorConfig) NormalizedMultiCursorModifier() string {
	if strings.EqualFold(strings.TrimSpace(e.MultiCursorModifier), "cmd") {
		return "cmd"
	}
	return "alt"
}

// NormalizedAutoSaveMode 返回自动保存策略（off | onFocusChange | afterDelay，默认 off）。
func (e EditorConfig) NormalizedAutoSaveMode() string {
	switch strings.TrimSpace(e.AutoSaveMode) {
	case "onFocusChange", "afterDelay", "off":
		return strings.TrimSpace(e.AutoSaveMode)
	default:
		return "off"
	}
}

// EffectiveAutoSaveDelayMs 返回延迟自动保存毫秒数（300..10000，默认 1000）。
func (e EditorConfig) EffectiveAutoSaveDelayMs() int {
	if e.AutoSaveDelayMs <= 0 {
		return DefaultEditorAutoSaveDelayMs
	}
	if e.AutoSaveDelayMs < MinEditorAutoSaveDelayMs {
		return MinEditorAutoSaveDelayMs
	}
	if e.AutoSaveDelayMs > MaxEditorAutoSaveDelayMs {
		return MaxEditorAutoSaveDelayMs
	}
	return e.AutoSaveDelayMs
}

// NormalizedDefaultLineEnding 返回新建未命名文件的默认换行符（LF | CRLF，默认 LF）。
func (e EditorConfig) NormalizedDefaultLineEnding() string {
	if strings.EqualFold(strings.TrimSpace(e.DefaultLineEnding), "CRLF") {
		return "CRLF"
	}
	return "LF"
}

// EffectiveLocalHistoryRetentionDays 返回本地历史保留天数（1..365，默认 30）。
func (e EditorConfig) EffectiveLocalHistoryRetentionDays() int {
	if e.LocalHistoryRetentionDays <= 0 {
		return DefaultLocalHistoryDays
	}
	if e.LocalHistoryRetentionDays < MinLocalHistoryDays {
		return MinLocalHistoryDays
	}
	if e.LocalHistoryRetentionDays > MaxLocalHistoryDays {
		return MaxLocalHistoryDays
	}
	return e.LocalHistoryRetentionDays
}

// EffectiveLocalHistoryMaxEntries 返回单文件本地历史最多保留版本数（5..500，默认 50）。
func (e EditorConfig) EffectiveLocalHistoryMaxEntries() int {
	if e.LocalHistoryMaxEntries <= 0 {
		return DefaultLocalHistoryMaxEntries
	}
	if e.LocalHistoryMaxEntries < MinLocalHistoryMaxEntries {
		return MinLocalHistoryMaxEntries
	}
	if e.LocalHistoryMaxEntries > MaxLocalHistoryMaxEntries {
		return MaxLocalHistoryMaxEntries
	}
	return e.LocalHistoryMaxEntries
}

// NormalizedTabMode 返回编辑器默认标签布局形态（horizontal | vertical，默认 horizontal）。
func (e EditorConfig) NormalizedTabMode() string {
	if strings.EqualFold(strings.TrimSpace(e.TabMode), "vertical") {
		return "vertical"
	}
	return "horizontal"
}

// NormalizedDiffLayout 返回 Diff 默认布局模式（split | unified，默认 split）。
func (e EditorConfig) NormalizedDiffLayout() string {
	if strings.EqualFold(strings.TrimSpace(e.DiffLayout), "unified") {
		return "unified"
	}
	return "split"
}

// DiffSoftWrapEnabled 返回 Diff 视图默认是否开启自动换行（默认 true）。
func (e EditorConfig) DiffSoftWrapEnabled() bool {
	if e.DiffSoftWrap == nil {
		return true
	}
	return *e.DiffSoftWrap
}

// SetDiffSoftWrapEnabled 显式设置 Diff 视图默认自动换行开关。
func (e *EditorConfig) SetDiffSoftWrapEnabled(v bool) {
	b := v
	e.DiffSoftWrap = &b
}

// Equal 精确比较两份规范化后的 EditorConfig 是否完全一致（用于避免无变化刷帧）。
func (e EditorConfig) Equal(other EditorConfig) bool {
	return e.EffectiveLineHeight() == other.EffectiveLineHeight() &&
		e.DisableLigatures == other.DisableLigatures &&
		strings.TrimSpace(e.FontFeatures) == strings.TrimSpace(other.FontFeatures) &&
		e.EffectiveTabSize() == other.EffectiveTabSize() &&
		e.NormalizedIndentStyle() == other.NormalizedIndentStyle() &&
		slices.Equal(NormalizeEditorRulers(e.Rulers), NormalizeEditorRulers(other.Rulers)) &&
		e.SoftWrapEnabled() == other.SoftWrapEnabled() &&
		e.EffectiveWrapColumn() == other.EffectiveWrapColumn() &&
		e.NormalizedWrapIndent() == other.NormalizedWrapIndent() &&
		e.DisableEditorConfig == other.DisableEditorConfig &&
		e.NormalizedLineNumbers() == other.NormalizedLineNumbers() &&
		e.NormalizedWhitespace() == other.NormalizedWhitespace() &&
		e.HideIndentGuides == other.HideIndentGuides &&
		e.DisableStickyScroll == other.DisableStickyScroll &&
		e.DisableActiveLine == other.DisableActiveLine &&
		e.DisableFolding == other.DisableFolding &&
		e.NormalizedCursorShape() == other.NormalizedCursorShape() &&
		e.KeepScrollbars == other.KeepScrollbars &&
		e.HideScrollbarCarets == other.HideScrollbarCarets &&
		e.DisableScrollPastEnd == other.DisableScrollPastEnd &&
		e.EffectiveScrollMarginLines() == other.EffectiveScrollMarginLines() &&
		e.DisableAutoClose == other.DisableAutoClose &&
		e.DisableExtendComments == other.DisableExtendComments &&
		e.DisablePointerHover == other.DisablePointerHover &&
		e.EffectiveHoverDelayMs() == other.EffectiveHoverDelayMs() &&
		e.DisableDefinitionClick == other.DisableDefinitionClick &&
		e.NormalizedMultiCursorModifier() == other.NormalizedMultiCursorModifier() &&
		e.VimMode == other.VimMode &&
		e.DisableEmmet == other.DisableEmmet &&
		e.DisableSnippets == other.DisableSnippets &&
		e.DisableLSP == other.DisableLSP &&
		e.DisableInlayHints == other.DisableInlayHints &&
		e.NormalizedAutoSaveMode() == other.NormalizedAutoSaveMode() &&
		e.EffectiveAutoSaveDelayMs() == other.EffectiveAutoSaveDelayMs() &&
		e.FormatOnSave == other.FormatOnSave &&
		e.TrimTrailingOnSave == other.TrimTrailingOnSave &&
		e.InsertNewlineOnSave == other.InsertNewlineOnSave &&
		e.NormalizedDefaultLineEnding() == other.NormalizedDefaultLineEnding() &&
		e.EffectiveLocalHistoryRetentionDays() == other.EffectiveLocalHistoryRetentionDays() &&
		e.EffectiveLocalHistoryMaxEntries() == other.EffectiveLocalHistoryMaxEntries() &&
		e.NormalizedTabMode() == other.NormalizedTabMode() &&
		e.DisablePreviewTabs == other.DisablePreviewTabs &&
		e.NormalizedDiffLayout() == other.NormalizedDiffLayout() &&
		e.DiffSoftWrapEnabled() == other.DiffSoftWrapEnabled()
}

// EditorCustomizedCount 统计与默认编辑器设置偏离的配置项总数（含字号、等宽字体/字重与小地图），
// 供设置页展示「已自定义 N 项」徽标与一键「恢复默认」状态。
func (c Config) EditorCustomizedCount() int {
	e := c.Editor
	n := 0
	if c.EffectiveEditorFontSize() != DefaultEditorFontSize {
		n++
	}
	if !c.EditorMinimapEnabled() {
		n++
	}
	if strings.TrimSpace(c.MonoFontFamily) != "" {
		n++
	}
	if c.EffectiveMonoFontWeight() != DefaultFontWeight {
		n++
	}
	if e.EffectiveLineHeight() != DefaultEditorLineHeight {
		n++
	}
	if e.DisableLigatures {
		n++
	}
	if strings.TrimSpace(e.FontFeatures) != "" {
		n++
	}
	if e.EffectiveTabSize() != DefaultEditorTabSize {
		n++
	}
	if e.NormalizedIndentStyle() != "detect" {
		n++
	}
	if len(NormalizeEditorRulers(e.Rulers)) > 0 {
		n++
	}
	if !e.SoftWrapEnabled() {
		n++
	}
	if e.EffectiveWrapColumn() != 0 {
		n++
	}
	if e.NormalizedWrapIndent() != "same" {
		n++
	}
	if e.DisableEditorConfig {
		n++
	}
	if e.NormalizedLineNumbers() != "on" {
		n++
	}
	if e.NormalizedWhitespace() != "selection" {
		n++
	}
	if e.HideIndentGuides {
		n++
	}
	if e.DisableStickyScroll {
		n++
	}
	if e.DisableActiveLine {
		n++
	}
	if e.DisableFolding {
		n++
	}
	if e.NormalizedCursorShape() != "bar" {
		n++
	}
	if e.KeepScrollbars {
		n++
	}
	if e.HideScrollbarCarets {
		n++
	}
	if e.DisableScrollPastEnd {
		n++
	}
	if e.EffectiveScrollMarginLines() != DefaultEditorScrollMargin {
		n++
	}
	if e.DisableAutoClose {
		n++
	}
	if e.DisableExtendComments {
		n++
	}
	if e.DisablePointerHover {
		n++
	}
	if e.EffectiveHoverDelayMs() != DefaultEditorHoverDelayMs {
		n++
	}
	if e.DisableDefinitionClick {
		n++
	}
	if e.NormalizedMultiCursorModifier() != "alt" {
		n++
	}
	if e.VimMode {
		n++
	}
	if e.DisableEmmet {
		n++
	}
	if e.DisableSnippets {
		n++
	}
	if e.DisableLSP {
		n++
	}
	if e.DisableInlayHints {
		n++
	}
	if e.NormalizedAutoSaveMode() != "off" {
		n++
	}
	if e.EffectiveAutoSaveDelayMs() != DefaultEditorAutoSaveDelayMs {
		n++
	}
	if e.FormatOnSave {
		n++
	}
	if e.TrimTrailingOnSave {
		n++
	}
	if e.InsertNewlineOnSave {
		n++
	}
	if e.NormalizedDefaultLineEnding() != "LF" {
		n++
	}
	if e.EffectiveLocalHistoryRetentionDays() != DefaultLocalHistoryDays {
		n++
	}
	if e.EffectiveLocalHistoryMaxEntries() != DefaultLocalHistoryMaxEntries {
		n++
	}
	if e.NormalizedTabMode() != "horizontal" {
		n++
	}
	if e.DisablePreviewTabs {
		n++
	}
	if e.NormalizedDiffLayout() != "split" {
		n++
	}
	if !e.DiffSoftWrapEnabled() {
		n++
	}
	return n
}

// ResetEditorDefaults 将全部编辑器配置恢复为系统默认值。
func (c *Config) ResetEditorDefaults() {
	if c == nil {
		return
	}
	c.EditorFontSize = DefaultEditorFontSize
	c.EditorMinimap = nil
	c.MonoFontFamily = ""
	c.MonoFontWeight = DefaultFontWeight
	c.Editor = DefaultEditorConfig()
}
