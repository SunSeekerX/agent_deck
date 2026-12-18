package uikit

import (
	"sync"
	"sync/atomic"

	appcfg "agent_deck/internal/core/config"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

var (
	editorFontSizeAtom atomic.Int32
	editorFontRevOnce  sync.Once
	editorFontRevSig   *ui.Signal[uint64]
	editorFontHookMu   sync.RWMutex
	editorFontOnChange func(size int, reset bool)
)

func init() {
	editorFontSizeAtom.Store(int32(appcfg.DefaultEditorFontSize))
}

// EditorFontRev 返回编辑器字号专属响应式信号（仅唤醒已挂载的文本/代码编辑器和设置滑块，绝不触发全页重建或编辑器失焦）。
func EditorFontRev() *ui.Signal[uint64] {
	editorFontRevOnce.Do(func() {
		editorFontRevSig = ui.NewSignal[uint64](0)
	})
	return editorFontRevSig
}

func bumpEditorFontRev() {
	if editorFontRevSig == nil {
		return
	}
	editorFontRevSig.Set(editorFontRevSig.Peek() + 1)
}

// EditorFontSize 返回当前全局生效的编辑器字号（10..28px，默认 13px）。
func EditorFontSize() int {
	return appcfg.ClampEditorFontSize(int(editorFontSizeAtom.Load()))
}

// SetEditorFontSize 同步编辑器字号并就地刷新已挂载编辑器（不触发持久化回调，供配置加载与设置页直接写入）。
func SetEditorFontSize(size int) {
	clamped := appcfg.ClampEditorFontSize(size)
	if int(editorFontSizeAtom.Swap(int32(clamped))) != clamped {
		bumpEditorFontRev()
	}
}

// BindEditorFontSize 由 L4 Shell 在启动时注册初始字号与持久化/Toast 回调。
func BindEditorFontSize(initial int, onChange func(size int, reset bool)) {
	clamped := appcfg.ClampEditorFontSize(initial)
	editorFontHookMu.Lock()
	editorFontOnChange = onChange
	editorFontHookMu.Unlock()
	if int(editorFontSizeAtom.Swap(int32(clamped))) != clamped {
		bumpEditorFontRev()
	}
}

func notifyEditorFontChanged(size int, reset bool) {
	editorFontHookMu.RLock()
	fn := editorFontOnChange
	editorFontHookMu.RUnlock()
	if fn != nil {
		fn(size, reset)
	}
}

// StepEditorFontSize 按步进增量调整编辑器字号（安全钳制在 10..28px）。
func StepEditorFontSize(delta int) (int, bool) {
	cur := EditorFontSize()
	next := appcfg.ClampEditorFontSize(cur + delta)
	if next == cur {
		return cur, false
	}
	editorFontSizeAtom.Store(int32(next))
	bumpEditorFontRev()
	notifyEditorFontChanged(next, false)
	return next, true
}

// ResetEditorFontSize 将编辑器字号重置为默认 13px。
func ResetEditorFontSize() (int, bool) {
	cur := EditorFontSize()
	next := appcfg.DefaultEditorFontSize
	if next == cur {
		return cur, false
	}
	editorFontSizeAtom.Store(int32(next))
	bumpEditorFontRev()
	notifyEditorFontChanged(next, true)
	return next, true
}

// EditorFontFor 根据当前编辑器字号、OpenType 编程连字与可选偏移生成 editor.Font（保持等宽字体栈与字重同步）。
func EditorFontFor(p Palette, offset float32) editor.Font {
	sz := float32(EditorFontSize()) + offset
	if sz < 9 {
		sz = 9
	}
	return editor.Font{
		Family:   p.Mono(),
		Size:     sz,
		Weight:   p.MonoWeight(),
		Features: CurrentEditorPrefs().EffectiveFontFeatures(),
	}
}

func matchEditorZoomKey(mods ui.Modifiers, key ui.Key, code ui.KeyCode) (delta int, reset bool, matched bool) {
	if (mods == ui.Cmd || mods == (ui.Cmd|ui.Shift)) && key == ui.KeyEqual {
		return 1, false, true
	}
	if mods == ui.Cmd && code == ui.CodeNumpadAdd {
		return 1, false, true
	}
	if mods == ui.Cmd && (key == ui.KeyMinus || code == ui.CodeNumpadSubtract) {
		return -1, false, true
	}
	if mods == ui.Cmd && (key == ui.Key0 || code == ui.CodeNumpad0) {
		return 0, true, true
	}
	return 0, false, false
}

// HandleEditorZoomInput 在文本/代码编辑器聚焦时拦截 Ctrl/Cmd + (+/-/0/滚轮)，
// 就地调整编辑器文字大小并吞掉事件，防止冒泡误触全局窗口缩放。
func HandleEditorZoomInput(ev editor.InputEvent) bool {
	switch ev.Kind {
	case editor.InputKeyDown:
		if delta, reset, ok := matchEditorZoomKey(ev.Mods, ev.Key, ev.Code); ok {
			if reset {
				ResetEditorFontSize()
			} else {
				StepEditorFontSize(delta)
			}
			return true
		}
	case editor.InputScroll:
		if ev.Mods == ui.Cmd && ev.DY != 0 {
			if ev.DY < 0 {
				StepEditorFontSize(1)
			} else {
				StepEditorFontSize(-1)
			}
			return true
		}
	}
	return false
}

// AttachEditorFont 为 editor.State 绑定共享编辑器字号、无失焦就地刷新及上下文缩放快捷键（Ctrl/Cmd + +/-/0 与 Ctrl+滚轮）。
func AttachEditorFont(st *editor.State, p Palette, offset float32) {
	AttachEditorFontWithInput(st, p, offset, nil)
}

// AttachEditorFontWithInput 在 AttachEditorFont 基础上兼容自定义 OnInput 处理器，
// 并实时同步全局编辑器字体、连字、行高与基础交互偏好（零失焦就地刷新）。
func AttachEditorFontWithInput(st *editor.State, p Palette, offset float32, customOnInput func(editor.InputEvent) bool) {
	if st == nil {
		return
	}
	applyBase := func(first bool) bool {
		prefs := CurrentEditorPrefs()
		nextFont := EditorFontFor(p, offset)
		nextLH := prefs.EffectiveLineHeight()
		nextMargin := prefs.StateScrollMargin()
		nextNoAutoClose := prefs.DisableAutoClose
		nextNoExtComment := prefs.DisableExtendComments
		nextNoActiveLine := prefs.DisableActiveLine
		nextNoSBCarets := prefs.HideScrollbarCarets
		nextMCMod := ParseEditorMultiCursorModifier(prefs.NormalizedMultiCursorModifier())
		changed := first ||
			st.Font != nextFont ||
			st.LineHeight != nextLH ||
			st.ScrollMargin != nextMargin ||
			st.NoAutoClose != nextNoAutoClose ||
			st.NoExtendCommentsAtEnd != nextNoExtComment ||
			st.NoActiveLine != nextNoActiveLine ||
			st.NoScrollbarCarets != nextNoSBCarets ||
			st.MultiCursorModifier != nextMCMod
		st.Font = nextFont
		st.LineHeight = nextLH
		st.ScrollMargin = nextMargin
		st.NoAutoClose = nextNoAutoClose
		st.NoExtendCommentsAtEnd = nextNoExtComment
		st.NoActiveLine = nextNoActiveLine
		st.NoScrollbarCarets = nextNoSBCarets
		st.MultiCursorModifier = nextMCMod
		return changed
	}
	applyBase(true)
	if customOnInput == nil {
		st.OnInput = HandleEditorZoomInput
	} else {
		st.OnInput = func(ev editor.InputEvent) bool {
			if HandleEditorZoomInput(ev) {
				return true
			}
			return customOnInput(ev)
		}
	}
	ui.Effect(func() {
		_ = EditorFontRev().Get()
		_ = EditorPrefsRev().Get()
		if applyBase(false) {
			st.Refresh()
		}
	})
}

// AttachDiffFont 为 editor.DiffState 绑定共享编辑器字号、连字、行高与 TabSize 就地同步，并在外层容器上拦截聚焦态缩放快捷键与 Ctrl+滚轮。
func AttachDiffFont(ds *editor.DiffState, p Palette, offset float32, container ui.Element) {
	if ds == nil {
		return
	}
	applyDiff := func(first bool) bool {
		prefs := CurrentEditorPrefs()
		nextFont := EditorFontFor(p, offset)
		nextLH := prefs.EffectiveLineHeight()
		nextTab := prefs.EffectiveTabSize()
		nextMCMod := ParseEditorMultiCursorModifier(prefs.NormalizedMultiCursorModifier())
		changed := first || ds.Font != nextFont || ds.LineHeight != nextLH || ds.TabSize != nextTab || ds.MultiCursorModifier != nextMCMod
		ds.Font = nextFont
		ds.LineHeight = nextLH
		ds.TabSize = nextTab
		ds.MultiCursorModifier = nextMCMod
		return changed
	}
	applyDiff(true)
	ui.Effect(func() {
		_ = EditorFontRev().Get()
		_ = EditorPrefsRev().Get()
		if applyDiff(false) {
			ds.Refresh()
		}
	})
	c := ui.Current()
	container.OnKey(func(k ui.KeyEvent) bool {
		if delta, reset, ok := matchEditorZoomKey(k.Mods, k.Key, k.Code); ok {
			if reset {
				ResetEditorFontSize()
			} else {
				StepEditorFontSize(delta)
			}
			return true
		}
		return false
	})
	container.OnScroll(func(ev ui.ScrollEvent) bool {
		if c != nil && c.Modifiers() == ui.Cmd && ev.DY != 0 {
			if ev.DY < 0 {
				StepEditorFontSize(1)
			} else {
				StepEditorFontSize(-1)
			}
			return true
		}
		return false
	})
}
