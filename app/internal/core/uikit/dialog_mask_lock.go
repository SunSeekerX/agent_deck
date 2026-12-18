package uikit

import (
	"time"

	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// DialogMaskShakeDuration 对齐 llysc 的 400ms 横向衰减抖动时长。
	DialogMaskShakeDuration = 400 * time.Millisecond
	// DialogMaskDoubleClickWindow 为常规防误关弹窗允许快速双击遮罩关闭的时间窗口。
	DialogMaskDoubleClickWindow = 350 * time.Millisecond
	// DialogMaskDoubleClickMaxDist 两次遮罩点击判定为双击的最大指针偏移（DIP），避免远距独立点击误判。
	DialogMaskDoubleClickMaxDist float32 = 24
	// DialogMaskHintReserve 为遮罩底部提示文案预留的高度，防止高弹窗压住提示条。
	DialogMaskHintReserve float32 = 36

	dialogMaskHintRestOpacity float32 = 0.64
)

var (
	// dialogMaskShakeKeyframes 精确复刻 llysc DEC_20260908_151602 的对称衰减横向抖动曲线。
	dialogMaskShakeKeyframes = []ui.Keyframe{
		{At: 0, Value: 0},
		{At: 80 * time.Millisecond, Value: -6, Ease: ui.EaseInOut},
		{At: 160 * time.Millisecond, Value: 6, Ease: ui.EaseInOut},
		{At: 240 * time.Millisecond, Value: -4, Ease: ui.EaseInOut},
		{At: 320 * time.Millisecond, Value: 4, Ease: ui.EaseInOut},
		{At: 400 * time.Millisecond, Value: 0, Ease: ui.EaseInOut},
	}

	// dialogMaskHintOpacityKeyframes 在点击遮罩或 Esc 被拦截时高亮底部提示文案（NonMotion 兼容减弱动效）。
	dialogMaskHintOpacityKeyframes = []ui.Keyframe{
		{At: 0, Value: dialogMaskHintRestOpacity},
		{At: 90 * time.Millisecond, Value: 1.0, Ease: ui.EaseOut},
		{At: 300 * time.Millisecond, Value: 1.0},
		{At: 460 * time.Millisecond, Value: dialogMaskHintRestOpacity, Ease: ui.EaseInOut},
	}

	// activeDialogMaskLocks 仅在 UI 主线程维护当前活跃弹窗的遮罩锁定控制器，供 Esc 拦截跨回调触发抖动。
	activeDialogMaskLocks = map[string]*DialogMaskLock{}
)

// DialogMaskLockOptions 配置模态弹窗的遮罩防误关与快速双击关闭行为。
// 零值即强锁模式（单击/双击遮罩均不关闭，仅触发抖动与提示高亮）。
type DialogMaskLockOptions struct {
	// OnClose 在非强锁且非忙碌态下，通过快速双击遮罩（≤350ms 且距离 ≤24px）或在条件锁未锁定时单击关闭弹窗。
	OnClose func()
	// Strict 为 true 时强锁遮罩，禁止快速双击关闭（用于高危确认、冲突裁决、退出保护与忙碌态）。
	Strict bool
	// Busy 可选动态判定当前是否处于提交/执行/忙碌态；返回 true 时无条件升格为强锁（优先于 Locked）并清空双击窗口。
	Busy func() bool
	// Locked 可选条件锁（用于平时可单击速关、仅在忙碌/未保存时防误关的弹层）；为 nil 表示始终锁定。
	Locked func() bool
}

// DialogMaskLock 为模态弹窗提供统一的点遮罩防误关体验：
//   - 单击遮罩不关闭，执行 400ms 横向衰减抖动（纯 GPU LivePose 零重排、静止 0 FPS）
//   - 遮罩底部预留安全留空并常驻 16 语提示文案，点击遮罩或 Esc 拦截时高亮脉冲
//   - 非高危/非忙碌弹窗支持 ≤350ms 同位（≤24px）快速双击遮罩关闭；面板内点击或进入忙碌态立即清空双击窗口
type DialogMaskLock struct {
	key            string
	ctx            *ui.Context
	shakeX         *ui.Animated
	hintOpacity    *ui.Animated
	armed          bool
	armPos         ui.Point
	hasArmPos      bool
	armCancel      func()
	pressedOnBack  bool
	lastReleasePos ui.Point
	hasLastRelease bool
	strict         bool
	busyFn         func() bool
	lockedFn       func() bool
	onClose        func()
}

// NewDialogMaskLock 在当前弹窗作用域内创建遮罩锁定控制器，并自动绑定忙碌清理、卸载清理与 Esc 抖动注册表。
func NewDialogMaskLock(key string, opts DialogMaskLockOptions) *DialogMaskLock {
	l := &DialogMaskLock{
		key:         key,
		ctx:         ui.Current(),
		shakeX:      ui.NewAnimated(0, ui.Animation{}),
		hintOpacity: ui.NewAnimated(dialogMaskHintRestOpacity, ui.Animation{NonMotion: true}),
		strict:      opts.Strict,
		busyFn:      opts.Busy,
		lockedFn:    opts.Locked,
		onClose:     opts.OnClose,
	}
	if key != "" {
		activeDialogMaskLocks[key] = l
	}
	if opts.Busy != nil {
		ui.Watch(opts.Busy, func(busy, _ bool) {
			if busy {
				l.disarm()
			}
		})
	}
	ui.OnCleanup(func() {
		l.disarm()
		if key != "" && activeDialogMaskLocks[key] == l {
			delete(activeDialogMaskLocks, key)
		}
	})
	return l
}

// TriggerDialogMaskShake 触发指定 key 活跃弹窗的遮罩抖动与底部提示高亮（常用于 OnEscape 在 busy/拦截态反馈）。
func TriggerDialogMaskShake(key string) bool {
	if l := activeDialogMaskLocks[key]; l != nil {
		l.Trigger()
		return true
	}
	return false
}

// Trigger 播放 400ms 横向衰减抖动与底部提示高亮脉冲（动画进行中节流防鬼畜）。
func (l *DialogMaskLock) Trigger() {
	if l == nil {
		return
	}
	if !ui.Untrack(l.hintOpacity.Settled) {
		return
	}
	l.shakeX.Play(dialogMaskShakeKeyframes)
	l.hintOpacity.Play(dialogMaskHintOpacityKeyframes, ui.KeyframeOptions{NonMotion: true})
}

// HandleBackdropClick 处理遮罩点击（无坐标回退入口，供非指针触发使用）。
func (l *DialogMaskLock) HandleBackdropClick() {
	l.handleBackdropClickAt(ui.Point{}, false)
}

func (l *DialogMaskLock) handleBackdropClickAt(pt ui.Point, hasPt bool) {
	if l == nil {
		return
	}
	busy := l.busyFn != nil && ui.Untrack(l.busyFn)
	if !busy && l.lockedFn != nil && !ui.Untrack(l.lockedFn) {
		l.disarm()
		if l.onClose != nil {
			l.onClose()
		}
		return
	}
	if busy || l.strict || l.onClose == nil {
		l.disarm()
		l.Trigger()
		return
	}
	if l.armed && (!hasPt || !l.hasArmPos || withinDialogMaskDoubleClickDist(l.armPos, pt)) {
		l.disarm()
		l.onClose()
		return
	}
	l.armDoubleClick(pt, hasPt)
	l.Trigger()
}

// BindBackdrop 为遮罩层绑定光标语义、防拖出误触、近距快速双击关闭与点击抖动拦截逻辑。
func (l *DialogMaskLock) BindBackdrop(back ui.Element) ui.Element {
	if l == nil {
		return back
	}
	if l.lockedFn != nil || l.busyFn != nil {
		back.Style(s.Cursor(func() s.CursorShape {
			if !l.isLockedTracked() {
				return s.CursorDefault
			}
			if l.isStrictTracked() {
				return s.CursorNotAllowed
			}
			return s.CursorDefault
		}))
	} else if l.strict || l.onClose == nil {
		back.Style(s.Cursor(s.CursorNotAllowed))
	}
	back.OnPointer(func(ev ui.PointerEvent) {
		if ev.Button != 0 {
			return
		}
		switch ev.Kind {
		case ui.PointerPress:
			l.pressedOnBack = true
		case ui.PointerRelease:
			l.lastReleasePos = ev.Window
			l.hasLastRelease = l.pressedOnBack
			l.pressedOnBack = false
		case ui.PointerCancel:
			l.pressedOnBack = false
			l.hasLastRelease = false
		}
	})
	back.OnClick(func() {
		pt, hasPt := l.lastReleasePos, l.hasLastRelease
		l.hasLastRelease = false
		l.handleBackdropClickAt(pt, hasPt)
	})
	return back
}

// BindPanel 为弹窗本体绑定纯 GPU LivePose 横向抖动、默认指针与面板内按下立即清双击窗口。
func (l *DialogMaskLock) BindPanel(panel ui.Element) ui.Element {
	if l == nil {
		return panel
	}
	panel.Style(
		s.Cursor(s.CursorDefault),
		ui.LivePose(ui.AnimatedPose{X: l.shakeX}),
	).OnPressInside(l.disarm)
	return panel
}

// RenderHint 在 ui.Overlay 内作为直接一级子节点渲染底部遮罩提示文案，随遮罩同步淡入淡出且不拦截点击。
func (l *DialogMaskLock) RenderHint(p Palette, zIndex int) {
	if l == nil {
		return
	}
	renderPill := func() {
		pillBg := s.RGBA(15, 23, 42, 0.72)
		if p.Dark {
			pillBg = s.RGBA(8, 12, 22, 0.56)
		}
		ui.Row().Key(l.key + "-mask-hint").PassThrough(true).Style(
			s.Position(s.Absolute),
			s.Left(16), s.Right(16), s.Bottom(0),
			s.Height(DialogMaskHintReserve),
			s.Align(s.Center), s.Justify(s.Center),
			s.ZIndex(zIndex),
			BackdropMotion,
			ui.LiveOpacity(l.hintOpacity),
		).Children(func() {
			ui.Row().PassThrough(true).Style(
				s.Padding(3, 11),
				s.Radius(99),
				s.Background(pillBg),
				s.Align(s.Center),
			).Children(func() {
				if l.busyFn != nil && !l.strict && l.onClose != nil {
					ui.Text(func() string {
						if l.busyFn() {
							return i18n.T("t_dialog_mask_no_close")
						}
						return i18n.T("t_dialog_mask_dblclick_close")
					}).Style(
						s.FontSize(p.FS(11)),
						s.TextColor(s.RGB(248, 250, 252)),
						s.SingleLine(true),
					)
					return
				}
				hintKey := "t_dialog_mask_dblclick_close"
				if l.strict || l.onClose == nil {
					hintKey = "t_dialog_mask_no_close"
				}
				ui.Text(i18n.T(hintKey)).Style(
					s.FontSize(p.FS(11)),
					s.TextColor(s.RGB(248, 250, 252)),
					s.SingleLine(true),
				)
			})
		})
	}
	if l.lockedFn != nil {
		ui.Show(l.isLockedTracked, renderPill)
		return
	}
	renderPill()
}

// OverlayMaxHeightLockedFunc 返回为底部遮罩提示文案预留留空后的弹窗最大高度计算函数。
func OverlayMaxHeightLockedFunc(c *ui.Context, want, margin float32) func() float32 {
	return OverlayMaxHeightFunc(c, want, margin+DialogMaskHintReserve)
}

func (l *DialogMaskLock) isLockedTracked() bool {
	if l.busyFn != nil && l.busyFn() {
		return true
	}
	return l.lockedFn == nil || l.lockedFn()
}

func (l *DialogMaskLock) isStrictTracked() bool {
	return l.strict || l.onClose == nil || (l.busyFn != nil && l.busyFn())
}

func withinDialogMaskDoubleClickDist(a, b ui.Point) bool {
	dx := a.X - b.X
	dy := a.Y - b.Y
	return dx*dx+dy*dy <= DialogMaskDoubleClickMaxDist*DialogMaskDoubleClickMaxDist
}

func (l *DialogMaskLock) armDoubleClick(pt ui.Point, hasPt bool) {
	l.disarm()
	l.armed = true
	l.armPos = pt
	l.hasArmPos = hasPt
	if l.ctx != nil {
		l.armCancel = l.ctx.After(DialogMaskDoubleClickWindow, func() {
			l.armed = false
			l.hasArmPos = false
			l.armCancel = nil
		})
	}
}

func (l *DialogMaskLock) disarm() {
	l.armed = false
	l.hasArmPos = false
	if l.armCancel != nil {
		l.armCancel()
		l.armCancel = nil
	}
}
