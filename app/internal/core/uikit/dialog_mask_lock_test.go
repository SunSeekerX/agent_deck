package uikit

import (
	"testing"
	"time"

	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDialogMaskLock_SingleClickShakesAndDoubleClickCloses(t *testing.T) {
	p := PaletteForOptions("default", true, 100)
	open := ui.NewSignal(true)
	var lock *DialogMaskLock
	closed := 0

	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(open.Get, func() {
				ui.Overlay(func() {
					lock = NewDialogMaskLock("test-dbl", DialogMaskLockOptions{
						OnClose: func() {
							closed++
							open.Set(false)
						},
					})
					back := ui.Box().Key("test-dbl-back").Style(
						s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
						s.Background(p.Backdrop), s.ZIndex(30), BackdropMotion,
					)
					lock.BindBackdrop(back)
					lock.RenderHint(p, 30)
					ui.Column().Key("test-dbl-wrap").Style(
						s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(DialogMaskHintReserve),
						s.Align(s.Center), s.Justify(s.Center), s.ZIndex(31), ModalMotion,
					).PassThrough(true).Children(func() {
						panel := ui.Column().Key("test-dbl-panel").Selectable().Style(s.Width(320), s.Height(180)).Modal().Role(ui.RoleDialog).Label("Test")
						lock.BindPanel(panel)
						panel.Children(func() {
							ui.Text("Body")
						})
					})
				})
			})
		})
	}, 960, 640)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)

	if !open.Peek() || lock == nil {
		t.Fatalf("expected dialog open with lock initialized")
	}
	if !tt.HasText(i18n.T("t_dialog_mask_dblclick_close")) {
		t.Fatalf("expected double-click mask hint text to be rendered")
	}

	// 单击遮罩边缘：不得关闭，且触发 400ms 横向衰减抖动
	backdropPt := ui.Point{X: 20, Y: 20}
	tt.ClickAt(backdropPt)
	if !open.Peek() || closed != 0 {
		t.Fatalf("single click on backdrop must not close dialog")
	}
	minX, maxX := float32(0), float32(0)
	for range 12 {
		tt.Advance(20 * time.Millisecond)
		x := lock.shakeX.Peek()
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
	}
	if minX > -5 || maxX < 5 {
		t.Fatalf("expected symmetric shake peaks near [-6, +6], got [%.2f, %.2f]", minX, maxX)
	}
	tt.Advance(260 * time.Millisecond)
	if x := lock.shakeX.Peek(); x != 0 {
		t.Fatalf("expected shakeX settled back to 0, got %.2f", x)
	}
	if !open.Peek() {
		t.Fatalf("dialog should remain open after slow single click")
	}

	// 慢速第二次点击（间隔 >350ms）仅再次抖动，仍不关闭
	tt.ClickAt(backdropPt)
	if !open.Peek() || closed != 0 {
		t.Fatalf("slow second click (>350ms) must not close dialog")
	}

	// 150ms 内近距快速双击遮罩 -> 立即关闭
	tt.Advance(150 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 24, Y: 23})
	tt.Frame()
	if open.Peek() || closed != 1 {
		t.Fatalf("quick double click (<=350ms, <=24px) should close dialog; open=%v closed=%d", open.Peek(), closed)
	}
	tt.Advance(200 * time.Millisecond)
	if TriggerDialogMaskShake("test-dbl") {
		t.Fatalf("expected closed dialog mask lock to be unregistered on cleanup")
	}
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", reads)
	}
}

func TestDialogMaskLock_DistantAndPanelInterruptedClicksDoNotClose(t *testing.T) {
	p := PaletteForOptions("default", true, 100)
	open := ui.NewSignal(true)
	closed := 0

	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(open.Get, func() {
				ui.Overlay(func() {
					lock := NewDialogMaskLock("test-dist", DialogMaskLockOptions{
						OnClose: func() {
							closed++
							open.Set(false)
						},
					})
					back := ui.Box().Key("test-dist-back").Style(
						s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
						s.Background(p.Backdrop), s.ZIndex(30), BackdropMotion,
					)
					lock.BindBackdrop(back)
					lock.RenderHint(p, 30)
					ui.Column().Key("test-dist-wrap").Style(
						s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(DialogMaskHintReserve),
						s.Align(s.Center), s.Justify(s.Center), s.ZIndex(31), ModalMotion,
					).PassThrough(true).Children(func() {
						panel := ui.Column().Key("test-dist-panel").Selectable().Style(s.Width(320), s.Height(180)).Modal().Role(ui.RoleDialog).Label("Dist")
						lock.BindPanel(panel)
						panel.Children(func() { ui.Text("PanelContent") })
					})
				})
			})
		})
	}, 960, 640)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)

	// 1) 远距两次独立点击（左侧 -> 100ms 后右侧）：不得误判为双击关闭
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	tt.Advance(100 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 920, Y: 20})
	tt.Frame()
	if !open.Peek() || closed != 0 {
		t.Fatalf("distant backdrop clicks must not close dialog")
	}

	// 2) 点遮罩 -> 80ms 后点面板内部 -> 80ms 后再点同一遮罩位置：面板内点击必须打断双击窗口
	tt.Advance(400 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	tt.Advance(80 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 480, Y: 300})
	tt.Advance(80 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	tt.Frame()
	if !open.Peek() || closed != 0 {
		t.Fatalf("backdrop clicks separated by panel press must not close dialog")
	}

	// 3) 紧接着同位置 100ms 内二次点击应正常关闭
	tt.Advance(100 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 22, Y: 22})
	tt.Frame()
	if open.Peek() || closed != 1 {
		t.Fatalf("same-spot double click after re-arm should close dialog")
	}
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", reads)
	}
}

func TestDialogMaskLock_BusyDisarmsWindowAndOverridesConditionalUnlock(t *testing.T) {
	p := PaletteForOptions("default", false, 100)
	open := ui.NewSignal(true)
	busy := ui.NewSignal(false)
	locked := ui.NewSignal(true)
	var lock *DialogMaskLock
	closed := 0

	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(open.Get, func() {
				ui.Overlay(func() {
					lock = NewDialogMaskLock("test-busy-disarm", DialogMaskLockOptions{
						Busy:   busy.Get,
						Locked: locked.Get,
						OnClose: func() {
							closed++
							open.Set(false)
						},
					})
					back := ui.Box().Key("test-busy-back").Style(
						s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
						s.Background(p.Backdrop), s.ZIndex(30), BackdropMotion,
					)
					lock.BindBackdrop(back)
					lock.RenderHint(p, 30)
					ui.Column().Key("test-busy-wrap").Style(
						s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(DialogMaskHintReserve),
						s.Align(s.Center), s.Justify(s.Center), s.ZIndex(31), ModalMotion,
					).PassThrough(true).Children(func() {
						panel := ui.Column().Key("test-busy-panel").Selectable().Style(s.Width(320), s.Height(180)).Modal().Role(ui.RoleDialog).Label("Busy")
						lock.BindPanel(panel)
						panel.Children(func() { ui.Text("Busy") })
					})
				})
			})
		})
	}, 960, 640)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)

	// 1) 单击遮罩开启 350ms 窗口 -> 立即进入忙碌态 -> 50ms 后快速失败退出忙碌 -> 80ms 后再点同位置遮罩不得误关
	backdropPt := ui.Point{X: 20, Y: 20}
	tt.ClickAt(backdropPt)
	busy.Set(true)
	tt.Frame()
	tt.Advance(50 * time.Millisecond)
	busy.Set(false)
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	tt.ClickAt(backdropPt)
	tt.Frame()
	if !open.Peek() || closed != 0 {
		t.Fatalf("entering busy must disarm prior double-click window so fast failure never closes dialog")
	}
	tt.Advance(400 * time.Millisecond)

	// 2) 条件锁为 false 但 Busy=true：Busy 必须优先于 Locked=false，绝不允许单击关闭
	locked.Set(false)
	busy.Set(true)
	tt.Frame()
	if !tt.HasText(i18n.T("t_dialog_mask_no_close")) {
		t.Fatalf("expected strict no-close hint while busy even when Locked() is false")
	}
	tt.ClickAt(backdropPt)
	tt.Advance(100 * time.Millisecond)
	tt.ClickAt(backdropPt)
	tt.Frame()
	if !open.Peek() || closed != 0 {
		t.Fatalf("busy dialog must not close even when conditional Locked() returns false")
	}
	tt.Advance(400 * time.Millisecond)

	// 3) 模拟 Esc 拦截触发跨回调抖动
	if !TriggerDialogMaskShake("test-busy-disarm") {
		t.Fatalf("expected TriggerDialogMaskShake to find active lock")
	}
	escMinX := float32(0)
	for range 6 {
		tt.Advance(20 * time.Millisecond)
		if x := lock.shakeX.Peek(); x < escMinX {
			escMinX = x
		}
	}
	if escMinX > -5 {
		t.Fatalf("expected shake displacement near -6 after TriggerDialogMaskShake, got %.2f", escMinX)
	}
	tt.Advance(400 * time.Millisecond)

	// 4) Busy 清除且 Locked=false 时恢复单击速关
	busy.Set(false)
	tt.Frame()
	if tt.HasText(i18n.T("t_dialog_mask_no_close")) {
		t.Fatalf("hint should hide when unlocked and not busy")
	}
	tt.ClickAt(backdropPt)
	tt.Frame()
	if open.Peek() || closed != 1 {
		t.Fatalf("expected single-click close once unlocked and idle")
	}
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", reads)
	}
}
