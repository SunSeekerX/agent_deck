package termkit

import (
	"strings"
	"time"
)

// DragAutoscrollTickInterval 对齐微软 Windows Terminal 约 30Hz (33ms) 边缘拖选采样周期。
const DragAutoscrollTickInterval = 33 * time.Millisecond

// DragAutoscrollVelocity 严格对齐微软 Windows Terminal ControlInteractivity::_getAutoScrollSpeed：
// 越界距离 <= 2px 为死区（速度 0），越界超过 2px 按连续二次曲线 v(d) = d²/25 + 2（行/秒）加速。
func DragAutoscrollVelocity(pointerY, viewHeight float32) (dir int, linesPerSec float64) {
	var overshoot float64
	switch {
	case pointerY < 0:
		dir = -1
		overshoot = float64(-pointerY)
	case viewHeight > 0 && pointerY > viewHeight:
		dir = 1
		overshoot = float64(pointerY - viewHeight)
	default:
		return 0, 0
	}
	if overshoot <= 2.0 {
		return 0, 0
	}
	return dir, (overshoot*overshoot)/25.0 + 2.0
}

// DragAutoscrollState 保存按真实经过时间积分的边缘自动滚动状态（对齐 Windows Terminal _updateAutoScroll）。
type DragAutoscrollState struct {
	lastTick time.Time
	accum    float64
}

// Reset 在松开鼠标、开始新选区或鼠标回到视口内时清零时间积分状态。
func (s *DragAutoscrollState) Reset() {
	s.lastTick = time.Time{}
	s.accum = 0
}

// Step 按实际经过时间对 v(d) = d²/25 + 2 做连续积分，返回本次应滚动方向、整数行数与下一次调度间隔。
func (s *DragAutoscrollState) Step(pointerY, viewHeight float32, now time.Time) (dir int, lines int, next time.Duration) {
	dir, vel := DragAutoscrollVelocity(pointerY, viewHeight)
	if dir == 0 {
		s.Reset()
		return 0, 0, 0
	}
	if s.lastTick.IsZero() {
		s.lastTick = now
		return dir, 1, DragAutoscrollTickInterval
	}
	dt := now.Sub(s.lastTick).Seconds()
	if dt <= 0 {
		return 0, 0, DragAutoscrollTickInterval
	}
	if dt > 0.2 {
		dt = 0.2
	}
	s.lastTick = now
	s.accum += vel * dt
	n := int(s.accum)
	if n > 0 {
		s.accum -= float64(n)
		if n > 300 {
			n = 300
		}
	}
	return dir, n, DragAutoscrollTickInterval
}

// DragAutoscrollStep 根据拖拽时鼠标相对终端视口顶/底边缘的越界像素距离，
// 计算边缘自动滚动方向（-1 向上滚回历史 / +1 向下回到底部 / 0 视口内不滚动）、
// 单次步进总行数与触发间隔（兼容入口）。
func DragAutoscrollStep(pointerY, viewHeight float32) (dir int, lines int, interval time.Duration) {
	var overshoot float32
	switch {
	case pointerY < 0:
		dir = -1
		overshoot = -pointerY
	case viewHeight > 0 && pointerY > viewHeight:
		dir = 1
		overshoot = pointerY - viewHeight
	default:
		return 0, 0, 0
	}

	switch {
	case overshoot <= 24:
		return dir, 1, 36 * time.Millisecond
	case overshoot <= 72:
		return dir, 2, 18 * time.Millisecond
	case overshoot <= 150:
		return dir, 5, 10 * time.Millisecond
	case overshoot <= 260:
		return dir, 12, 6 * time.Millisecond
	default:
		return dir, 24, 3 * time.Millisecond
	}
}

// NativeDragAutoscrollInterval 计算 MyGo 原生终端拖选越界时的加速重绘间隔：
// 贴近边缘（<=20px）保持原生 40ms 精细单行滚动；拖出越远间隔越短（最高贴近显示器刷新率）。
func NativeDragAutoscrollInterval(pointerY, viewHeight float32) time.Duration {
	var overshoot float32
	switch {
	case pointerY < 0:
		overshoot = -pointerY
	case viewHeight > 0 && pointerY > viewHeight:
		overshoot = pointerY - viewHeight
	default:
		return 0
	}
	switch {
	case overshoot <= 20:
		return 0
	case overshoot <= 70:
		return 16 * time.Millisecond
	case overshoot <= 160:
		return 8 * time.Millisecond
	default:
		return 2 * time.Millisecond
	}
}

// TrimTerminalCopyText 清理整屏/全量终端文本末尾的纯空白行，保留前导与行间缩进格式。
func TrimTerminalCopyText(raw string) string {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	for i := 0; i < end; i++ {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return strings.Join(lines[:end], "\n")
}
