package uikit

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

var (
	editorPrefsAtom   atomic.Pointer[appcfg.EditorConfig]
	editorPrefsRevSig *ui.Signal[uint64]
	editorPrefsOnce   sync.Once
)

func init() {
	def := appcfg.DefaultEditorConfig()
	editorPrefsAtom.Store(&def)
}

// EditorPrefsRev 返回全局编辑器偏好设置专属响应式信号（仅唤醒已挂载编辑器与设置面板，零整窗重建）。
func EditorPrefsRev() *ui.Signal[uint64] {
	editorPrefsOnce.Do(func() {
		editorPrefsRevSig = ui.NewSignal[uint64](0)
	})
	return editorPrefsRevSig
}

func bumpEditorPrefsRev() {
	if editorPrefsRevSig == nil {
		return
	}
	editorPrefsRevSig.Set(editorPrefsRevSig.Peek() + 1)
}

// CurrentEditorPrefs 返回当前全局生效的规范化 EditorConfig 值拷贝（无锁 O(1)）。
func CurrentEditorPrefs() appcfg.EditorConfig {
	if p := editorPrefsAtom.Load(); p != nil {
		return *p
	}
	return appcfg.DefaultEditorConfig()
}

// BindEditorPrefs 在应用启动时注入初始全局编辑器配置。
func BindEditorPrefs(cfg appcfg.EditorConfig) {
	cfg.Normalize()
	cp := cfg
	prev := CurrentEditorPrefs()
	editorPrefsAtom.Store(&cp)
	if !prev.Equal(cp) {
		bumpEditorPrefsRev()
	}
}

// SetEditorPrefs 更新全局编辑器配置并在实际变化时就地刷新全仓已挂载编辑器。
func SetEditorPrefs(cfg appcfg.EditorConfig) {
	cfg.Normalize()
	cp := cfg
	prev := CurrentEditorPrefs()
	editorPrefsAtom.Store(&cp)
	if !prev.Equal(cp) {
		bumpEditorPrefsRev()
	}
}

// ParseEditorIndentStyle 将配置字符串映射为 MyGo editor.IndentStyle。
func ParseEditorIndentStyle(raw string) editor.IndentStyle {
	switch raw {
	case "spaces":
		return editor.IndentSpaces
	case "tabs":
		return editor.IndentTabs
	case "auto":
		return editor.IndentAuto
	default:
		return editor.IndentDetect
	}
}

// ParseEditorWrapIndent 将配置字符串映射为 MyGo editor.WrapIndent。
func ParseEditorWrapIndent(raw string) editor.WrapIndent {
	switch raw {
	case "none":
		return editor.WrapIndentNone
	case "deeper":
		return editor.WrapIndentDeeper
	default:
		return editor.WrapIndentSame
	}
}

// ParseEditorLineNumbers 将配置字符串映射为 MyGo editor.LineNumbers。
func ParseEditorLineNumbers(raw string) editor.LineNumbers {
	switch raw {
	case "relative":
		return editor.LineNumbersRelative
	case "off":
		return editor.LineNumbersOff
	default:
		return editor.LineNumbersOn
	}
}

// ParseEditorWhitespace 将配置字符串映射为 MyGo editor.Whitespace。
func ParseEditorWhitespace(raw string) editor.Whitespace {
	switch raw {
	case "all":
		return editor.WhitespaceAll
	case "trailing":
		return editor.WhitespaceTrailing
	case "boundary":
		return editor.WhitespaceBoundary
	case "none":
		return editor.WhitespaceNone
	default:
		return editor.WhitespaceSelection
	}
}

// ParseEditorCursorShape 将配置字符串映射为 MyGo editor.CursorShape。
func ParseEditorCursorShape(raw string) editor.CursorShape {
	switch raw {
	case "block":
		return editor.CursorBlock
	case "underline":
		return editor.CursorUnderline
	default:
		return editor.CursorBar
	}
}

// ParseEditorMultiCursorModifier 将配置字符串映射为 MyGo ui.Modifiers。
func ParseEditorMultiCursorModifier(raw string) ui.Modifiers {
	if raw == "cmd" {
		return ui.Cmd
	}
	return ui.Alt
}

// EditorPrefsApplyOptions 控制 ApplyEditorPrefsToState 哪些维度由调用方独立覆盖（如 Vim 光标、单标签缩进或只读摘要视图）。
type EditorPrefsApplyOptions struct {
	SkipIndent        bool // 保留调用方（.editorconfig 或单标签覆盖）的 TabSize / Indent
	SkipSoftWrap      bool // 保留调用方单标签覆盖的 SoftWrap
	SkipRulers        bool // 保留调用方（含 .editorconfig 合并后）的 WrapGuides
	SkipWhitespace    bool // 保留调用方独立控制的 Whitespace（如 Compare 视图）
	SkipCursorShape   bool // 保留 Vim 模式动态光标
	SkipScrollbars    bool // 保留特殊视图的 KeepScrollbars
	SkipFoldingGuides bool // 保留只读摘要视图的 NoFolding / NoIndentGuides
}

// ApplyEditorPrefsToState 将全局 EditorConfig 应用到目标 editor.State（全量代码/配置编辑器使用）。
func ApplyEditorPrefsToState(st *editor.State, cfg appcfg.EditorConfig, opts EditorPrefsApplyOptions) {
	if st == nil {
		return
	}
	st.LineHeight = cfg.EffectiveLineHeight()
	if !opts.SkipIndent {
		st.TabSize = cfg.EffectiveTabSize()
		st.Indent = ParseEditorIndentStyle(cfg.NormalizedIndentStyle())
	}
	if !opts.SkipSoftWrap {
		st.SoftWrap = cfg.SoftWrapEnabled()
	}
	st.WrapColumn = cfg.EffectiveWrapColumn()
	st.WrapIndent = ParseEditorWrapIndent(cfg.NormalizedWrapIndent())
	st.LineNumbers = ParseEditorLineNumbers(cfg.NormalizedLineNumbers())
	if !opts.SkipWhitespace {
		st.Whitespace = ParseEditorWhitespace(cfg.NormalizedWhitespace())
	}
	if !opts.SkipRulers {
		st.WrapGuides = slices.Clone(appcfg.NormalizeEditorRulers(cfg.Rulers))
	}
	if !opts.SkipFoldingGuides {
		st.NoIndentGuides = cfg.HideIndentGuides
		st.NoFolding = cfg.DisableFolding
	}
	st.NoActiveLine = cfg.DisableActiveLine
	st.NoScrollPastEnd = cfg.DisableScrollPastEnd
	st.ScrollMargin = cfg.StateScrollMargin()
	st.NoAutoClose = cfg.DisableAutoClose
	st.NoExtendCommentsAtEnd = cfg.DisableExtendComments
	if !opts.SkipCursorShape {
		st.CursorShape = ParseEditorCursorShape(cfg.NormalizedCursorShape())
	}
	if !opts.SkipScrollbars {
		st.KeepScrollbars = cfg.KeepScrollbars
	}
	st.NoScrollbarCarets = cfg.HideScrollbarCarets
	st.NoPointerHover = cfg.DisablePointerHover
	st.HoverDelay = time.Duration(cfg.EffectiveHoverDelayMs()) * time.Millisecond
	st.NoDefinitionClick = cfg.DisableDefinitionClick
	st.MultiCursorModifier = ParseEditorMultiCursorModifier(cfg.NormalizedMultiCursorModifier())
}
