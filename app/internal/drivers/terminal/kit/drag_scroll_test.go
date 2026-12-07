package termkit

import (
	"testing"
	"time"
)

func TestDragAutoscrollStepDistanceAcceleration(t *testing.T) {
	// 视图内部不触发自动滚动
	if dir, lines, iv := DragAutoscrollStep(50, 300); dir != 0 || lines != 0 || iv != 0 {
		t.Fatalf("inside viewport got (%d, %d, %v), want (0, 0, 0)", dir, lines, iv)
	}
	// 上越界由近及远：滚动行数递增、间隔递减
	d1, l1, iv1 := DragAutoscrollStep(-10, 300)
	d2, l2, iv2 := DragAutoscrollStep(-60, 300)
	d3, l3, iv3 := DragAutoscrollStep(-160, 300)
	d4, l4, iv4 := DragAutoscrollStep(-320, 300)
	if d1 != -1 || d2 != -1 || d3 != -1 || d4 != -1 {
		t.Fatalf("expected upward dir=-1, got %d,%d,%d,%d", d1, d2, d3, d4)
	}
	if !(l1 < l2 && l2 < l3 && l3 < l4) {
		t.Fatalf("expected strictly increasing lines with distance, got %d,%d,%d,%d", l1, l2, l3, l4)
	}
	if !(iv1 > iv2 && iv2 > iv3 && iv3 > iv4 && iv4 > 0) {
		t.Fatalf("expected strictly decreasing intervals with distance, got %v,%v,%v,%v", iv1, iv2, iv3, iv4)
	}
	// 下越界方向为 +1
	db, lb, ivb := DragAutoscrollStep(420, 300)
	if db != 1 || lb < 5 || ivb <= 0 || ivb > 12*time.Millisecond {
		t.Fatalf("downward overshoot got (%d, %d, %v)", db, lb, ivb)
	}
}

func TestNativeDragAutoscrollInterval(t *testing.T) {
	if iv := NativeDragAutoscrollInterval(100, 300); iv != 0 {
		t.Fatalf("inside viewport got %v, want 0", iv)
	}
	if iv := NativeDragAutoscrollInterval(-12, 300); iv != 0 {
		t.Fatalf("gentle edge overshoot <=20px got %v, want 0", iv)
	}
	ivNear := NativeDragAutoscrollInterval(-40, 300)
	ivMid := NativeDragAutoscrollInterval(-110, 300)
	ivFar := NativeDragAutoscrollInterval(-200, 300)
	if !(ivNear > ivMid && ivMid > ivFar && ivFar > 0) {
		t.Fatalf("expected strictly faster interval with distance, got near=%v mid=%v far=%v", ivNear, ivMid, ivFar)
	}
}

func TestDragAutoscrollVelocityAndStateQuadratic(t *testing.T) {
	// 视口内与 <=2px 死区不滚动
	if dir, vel := DragAutoscrollVelocity(100, 300); dir != 0 || vel != 0 {
		t.Fatalf("inside viewport got (%d, %v)", dir, vel)
	}
	if dir, vel := DragAutoscrollVelocity(-2, 300); dir != 0 || vel != 0 {
		t.Fatalf("deadzone <=2px got (%d, %v)", dir, vel)
	}

	// 验证对齐 Windows Terminal v(d) = d²/25 + 2
	d20, v20 := DragAutoscrollVelocity(-20, 300)
	d70, v70 := DragAutoscrollVelocity(-70, 300)
	d160, v160 := DragAutoscrollVelocity(460, 300) // overshoot = 160
	if d20 != -1 || v20 != 18 || d70 != -1 || v70 != 198 || d160 != 1 || v160 != 1026 {
		t.Fatalf("unexpected quadratic velocities: (20->%d,%v) (70->%d,%v) (160->%d,%v)", d20, v20, d70, v70, d160, v160)
	}

	// 验证按时间连续积分随距离显著提速
	var st DragAutoscrollState
	t0 := time.Unix(1000, 0)
	dir, lines0, next := st.Step(-160, 300, t0)
	if dir != -1 || lines0 != 1 || next != DragAutoscrollTickInterval {
		t.Fatalf("initial kick-start got (%d, %d, %v)", dir, lines0, next)
	}
	dir, lines1, _ := st.Step(-160, 300, t0.Add(33*time.Millisecond))
	// 1026 * 0.033 ≈ 33.8 -> 33 lines
	if dir != -1 || lines1 < 30 || lines1 > 36 {
		t.Fatalf("integrated lines at 160px/33ms = %d, want ~33", lines1)
	}
	// 回到视口内自动重置
	if dir, lines2, _ := st.Step(100, 300, t0.Add(66*time.Millisecond)); dir != 0 || lines2 != 0 {
		t.Fatalf("re-entry expected (0,0), got (%d,%d)", dir, lines2)
	}
}

func TestTrimTerminalCopyText(t *testing.T) {
	if got := TrimTerminalCopyText("   \r\n  \n\t "); got != "" {
		t.Fatalf("blank input got %q, want empty", got)
	}
	raw := "line 1   \r\nline 2\t \n\n  \n"
	want := "line 1\nline 2"
	if got := TrimTerminalCopyText(raw); got != want {
		t.Fatalf("TrimTerminalCopyText = %q, want %q", got, want)
	}
}
