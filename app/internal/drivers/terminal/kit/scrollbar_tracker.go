package termkit

import (
	"math"
	"sync"
)

const maxTrackedScrollbackRows = 50000

// ScrollbarTracker 轻量同步追踪 MyGo 原生终端（Ghostty VT）的近似回滚行数、视口偏移、
// 光标行位、滚动区域、替代屏幕状态与滚动条拖拽比例，用于「始终显示滚动条」模式在鼠标移出终端时无缝接力绘制。
// 遵循 VT100/xterm 语义：仅当主屏幕光标在底行发生换行/自动折行或显式上卷（SU）时才累积回滚行，
// 光标回顶/上移原地重绘（如进度条 \x1b[H...\r\n）绝不产生虚假历史。
// 全路径零堆分配、并发安全（PTY 后台读取线程写字节流，UI 主线程读快照与交互事件）。
type ScrollbarTracker struct {
	mu sync.Mutex

	cols           int
	rows           int
	curCol         int
	curRow         int
	pendingWrap    bool
	autoWrap       bool
	savedCol       int
	savedRow       int
	scrollTop      int
	scrollBottom   int
	scrollbackRows int // 主屏滚出顶部的历史行数（不含当前视口 rows）
	offset         int // 0 = 顶部历史起点，scrollbackRows = 底部最新输出
	pinnedBottom   bool
	altScreen      bool

	// 轻量 CSI/ESC 字节状态机（跨 chunk 切片安全，零堆分配）
	escState uint8 // 0=ground, 1=sawESC, 2=inCSI, 3=inOSC, 4=inOSC_ESC
	csiPriv  bool
	csiParam int
	csiBuf   [16]int
	csiCount int

	// 鼠标拖拽原生滚动条同步状态
	draggingBar    bool
	wasLeftPressed bool
	barGrab        float32
}

// NewScrollbarTracker 创建一个初始贴底的终端滚动条状态追踪器。
func NewScrollbarTracker() *ScrollbarTracker {
	return &ScrollbarTracker{
		cols:         80,
		rows:         24,
		scrollTop:    0,
		scrollBottom: 23,
		autoWrap:     true,
		pinnedBottom: true,
	}
}

// SetViewportSize 更新当前终端网格行列数（由 UI 主线程从 term.Size() 同步）。
func (t *ScrollbarTracker) SetViewportSize(cols, rows int) {
	if t == nil {
		return
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	t.mu.Lock()
	oldRows := t.rows
	if rows > oldRows && !t.altScreen {
		pulled := min(rows-oldRows, t.scrollbackRows)
		t.scrollbackRows -= pulled
		t.curRow += pulled
	} else if rows < oldRows && !t.altScreen && t.curRow >= rows {
		pushed := t.curRow - rows + 1
		t.scrollbackRows = min(maxTrackedScrollbackRows, t.scrollbackRows+pushed)
		t.curRow -= pushed
	}
	fullRegion := t.scrollTop == 0 && (t.scrollBottom == oldRows-1 || t.scrollBottom <= 0)
	t.cols = cols
	t.rows = rows
	if fullRegion || t.scrollBottom >= rows || t.scrollTop >= rows-1 {
		t.scrollTop = 0
		t.scrollBottom = rows - 1
	}
	if t.curRow >= rows {
		t.curRow = rows - 1
	}
	if t.curCol >= cols {
		t.curCol = cols - 1
		t.pendingWrap = false
	}
	t.clampLocked()
	t.mu.Unlock()
}

// SeedLines 预置已有总行数（例如会话恢复回放或外观实时预览）。
func (t *ScrollbarTracker) SeedLines(lines int) {
	if t == nil || lines <= 0 {
		return
	}
	t.mu.Lock()
	if lines > t.rows {
		sb := lines - t.rows
		if sb > maxTrackedScrollbackRows {
			sb = maxTrackedScrollbackRows
		}
		if sb > t.scrollbackRows {
			t.scrollbackRows = sb
		}
		t.curRow = t.rows - 1
	} else if lines-1 > t.curRow {
		t.curRow = lines - 1
	}
	t.clampLocked()
	t.mu.Unlock()
}

// FeedBytes 消费一段原始 PTY 输出字节流，增量更新虚拟光标位置、回滚行数、替代屏幕与清屏状态（零堆分配）。
func (t *ScrollbarTracker) FeedBytes(data []byte) {
	if t == nil || len(data) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.cols <= 0 {
		t.cols = 80
	}
	if t.rows <= 0 {
		t.rows = 24
		t.scrollBottom = 23
	}

	for _, b := range data {
		switch t.escState {
		case 0: // ground
			switch {
			case b == 0x1b:
				t.escState = 1
			case b == '\n' || b == '\v' || b == '\f':
				if !t.altScreen {
					t.pendingWrap = false
					t.lineFeedLocked()
				}
			case b == '\r':
				if !t.altScreen {
					t.curCol = 0
					t.pendingWrap = false
				}
			case b == '\b':
				if !t.altScreen {
					t.pendingWrap = false
					if t.curCol > 0 {
						t.curCol--
					}
				}
			case b == '\t':
				if !t.altScreen {
					t.pendingWrap = false
					nextTab := ((t.curCol / 8) + 1) * 8
					if nextTab >= t.cols {
						t.curCol = t.cols - 1
					} else {
						t.curCol = nextTab
					}
				}
			case b >= 0x20 && b < 0x7f:
				if !t.altScreen {
					t.advancePrintableLocked(1)
				}
			case b >= 0xc0:
				// UTF-8 多字节字符首字节按近似宽字符计入
				if !t.altScreen {
					step := 1
					if b >= 0xe0 {
						step = 2
					}
					t.advancePrintableLocked(step)
				}
			}

		case 1: // sawESC
			switch b {
			case '[':
				t.escState = 2
				t.csiPriv = false
				t.csiParam = -1
				t.csiCount = 0
			case ']':
				t.escState = 3
			case '7': // DECSC 保存光标
				t.savedRow, t.savedCol = t.curRow, t.curCol
				t.escState = 0
			case '8': // DECRC 恢复光标
				t.curRow = clampInt(t.savedRow, 0, t.rows-1)
				t.curCol = clampInt(t.savedCol, 0, t.cols-1)
				t.pendingWrap = false
				t.escState = 0
			case 'D': // IND 下移一行（底行触发滚动）
				if !t.altScreen {
					t.pendingWrap = false
					t.lineFeedLocked()
				}
				t.escState = 0
			case 'E': // NEL 换行回列首
				if !t.altScreen {
					t.curCol = 0
					t.pendingWrap = false
					t.lineFeedLocked()
				}
				t.escState = 0
			case 'M': // RI 反向索引上移
				if !t.altScreen {
					t.pendingWrap = false
					if t.curRow > t.scrollTop {
						t.curRow--
					}
				}
				t.escState = 0
			case 'c': // RIS 全终端复位
				t.altScreen = false
				t.autoWrap = true
				t.curRow = 0
				t.curCol = 0
				t.pendingWrap = false
				t.scrollTop = 0
				t.scrollBottom = t.rows - 1
				t.scrollbackRows = 0
				t.offset = 0
				t.pinnedBottom = true
				t.escState = 0
			case 0x1b:
				t.escState = 1
			default:
				t.escState = 0
			}

		case 2: // inCSI
			switch {
			case b == '?' && t.csiCount == 0 && t.csiParam < 0:
				t.csiPriv = true
			case b >= '0' && b <= '9':
				if t.csiParam < 0 {
					t.csiParam = int(b - '0')
				} else if t.csiParam < 100000 {
					t.csiParam = t.csiParam*10 + int(b-'0')
				}
			case b == ';':
				if t.csiCount < len(t.csiBuf) {
					v := t.csiParam
					if v < 0 {
						v = 0
					}
					t.csiBuf[t.csiCount] = v
					t.csiCount++
				}
				t.csiParam = -1
			case b >= 0x40 && b <= 0x7e: // CSI final byte
				if t.csiParam >= 0 && t.csiCount < len(t.csiBuf) {
					t.csiBuf[t.csiCount] = t.csiParam
					t.csiCount++
				}
				t.handleCSI(b)
				t.escState = 0
			case b == 0x1b:
				t.escState = 1
			case b < 0x20 || b > 0x3f:
				t.escState = 0
			}

		case 3: // inOSC
			switch b {
			case 0x07, 0x18, 0x1a:
				t.escState = 0
			case 0x1b:
				t.escState = 4
			}

		case 4: // inOSC_ESC
			switch b {
			case '\\':
				t.escState = 0
			case ']':
				t.escState = 3
			case 0x1b:
				t.escState = 4
			default:
				t.escState = 0
			}
		}
	}

	t.clampLocked()
}

func (t *ScrollbarTracker) advancePrintableLocked(width int) {
	if !t.autoWrap {
		t.pendingWrap = false
		t.curCol = min(t.cols-1, t.curCol+width)
		return
	}
	if t.pendingWrap || (width > 1 && t.curCol+width > t.cols) {
		t.pendingWrap = false
		t.curCol = 0
		t.lineFeedLocked()
	}
	if t.curCol+width >= t.cols {
		t.curCol = t.cols - 1
		t.pendingWrap = true
		return
	}
	t.curCol += width
}

func (t *ScrollbarTracker) lineFeedLocked() {
	bottom := t.scrollBottom
	if bottom <= 0 || bottom >= t.rows {
		bottom = t.rows - 1
	}
	if t.curRow < bottom {
		t.curRow++
		return
	}
	if t.curRow == bottom {
		// 仅全屏滚动区域触底换行才会把顶部行推入 scrollback 历史
		if t.scrollTop == 0 && bottom == t.rows-1 {
			if t.scrollbackRows < maxTrackedScrollbackRows {
				t.scrollbackRows++
			}
		}
		return
	}
	// 光标位于自定义滚动区域下方：仅向下移动至屏幕末行，不产生回滚
	if t.curRow < t.rows-1 {
		t.curRow++
	}
}

func (t *ScrollbarTracker) csiArg(idx, def int) int {
	if idx < 0 || idx >= t.csiCount || t.csiBuf[idx] <= 0 {
		return def
	}
	return t.csiBuf[idx]
}

func (t *ScrollbarTracker) handleCSI(final byte) {
	if t.csiPriv {
		if final == 'h' || final == 'l' {
			enter := final == 'h'
			for i := 0; i < t.csiCount; i++ {
				switch t.csiBuf[i] {
				case 47, 1047, 1049:
					t.altScreen = enter
				case 7:
					t.autoWrap = enter
					t.pendingWrap = false
				}
			}
		}
		return
	}

	switch final {
	case 'H', 'f': // CUP / HVP: 绝对定位光标（1-based）
		if !t.altScreen {
			r := t.csiArg(0, 1) - 1
			c := t.csiArg(1, 1) - 1
			t.curRow = clampInt(r, 0, t.rows-1)
			t.curCol = clampInt(c, 0, t.cols-1)
			t.pendingWrap = false
		}
	case 'A': // CUU: 光标上移
		if !t.altScreen {
			n := t.csiArg(0, 1)
			top := 0
			if t.curRow >= t.scrollTop {
				top = t.scrollTop
			}
			t.curRow = max(top, t.curRow-n)
			t.pendingWrap = false
		}
	case 'B', 'e': // CUD / VPR: 光标下移（不触发滚屏）
		if !t.altScreen {
			n := t.csiArg(0, 1)
			bot := t.rows - 1
			if t.curRow <= t.scrollBottom && t.scrollBottom > 0 && t.scrollBottom < t.rows {
				bot = t.scrollBottom
			}
			t.curRow = min(bot, t.curRow+n)
			t.pendingWrap = false
		}
	case 'C', 'a': // CUF / HPR: 光标右移
		if !t.altScreen {
			t.curCol = min(t.cols-1, t.curCol+t.csiArg(0, 1))
			t.pendingWrap = false
		}
	case 'D': // CUB: 光标左移
		if !t.altScreen {
			t.curCol = max(0, t.curCol-t.csiArg(0, 1))
			t.pendingWrap = false
		}
	case 'E': // CNL: 下移 n 行并回到列首
		if !t.altScreen {
			t.curRow = min(t.rows-1, t.curRow+t.csiArg(0, 1))
			t.curCol = 0
			t.pendingWrap = false
		}
	case 'F': // CPL: 上移 n 行并回到列首
		if !t.altScreen {
			t.curRow = max(0, t.curRow-t.csiArg(0, 1))
			t.curCol = 0
			t.pendingWrap = false
		}
	case 'G', '`': // CHA / HPA: 水平绝对列
		if !t.altScreen {
			t.curCol = clampInt(t.csiArg(0, 1)-1, 0, t.cols-1)
			t.pendingWrap = false
		}
	case 'd': // VPA: 垂直绝对行
		if !t.altScreen {
			t.curRow = clampInt(t.csiArg(0, 1)-1, 0, t.rows-1)
			t.pendingWrap = false
		}
	case 'r': // DECSTBM: 设置上下滚动区域并归位光标
		if !t.altScreen {
			top := t.csiArg(0, 1) - 1
			bot := t.csiArg(1, t.rows) - 1
			if top < 0 {
				top = 0
			}
			if bot >= t.rows {
				bot = t.rows - 1
			}
			if top < bot {
				t.scrollTop = top
				t.scrollBottom = bot
			} else {
				t.scrollTop = 0
				t.scrollBottom = t.rows - 1
			}
			t.curRow = 0
			t.curCol = 0
			t.pendingWrap = false
		}
	case 's': // SCP: 保存光标
		t.savedRow, t.savedCol = t.curRow, t.curCol
	case 'u': // RCP: 恢复光标
		t.curRow = clampInt(t.savedRow, 0, t.rows-1)
		t.curCol = clampInt(t.savedCol, 0, t.cols-1)
		t.pendingWrap = false
	case 'S': // SU: 显式上卷 n 行
		if !t.altScreen && t.scrollTop == 0 && (t.scrollBottom == t.rows-1 || t.scrollBottom <= 0) {
			n := t.csiArg(0, 1)
			t.scrollbackRows = min(maxTrackedScrollbackRows, t.scrollbackRows+n)
		}
	case 'J': // ED: 清屏 / 清回滚历史
		for i := 0; i < t.csiCount; i++ {
			if t.csiBuf[i] == 3 { // ED 3: 清空回滚历史
				t.scrollbackRows = 0
				t.offset = 0
				t.pinnedBottom = true
				return
			}
		}
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ObserveWheelScroll 记录 MyGo 终端滚轮滚动（rows < 0 向上回看历史，rows > 0 向下回到底部）。
func (t *ScrollbarTracker) ObserveWheelScroll(deltaRows int) {
	if t == nil || deltaRows == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.altScreen {
		return
	}
	maxOff := t.scrollbackRows
	if maxOff <= 0 {
		t.offset = 0
		t.pinnedBottom = true
		return
	}
	cur := t.offset
	if t.pinnedBottom {
		cur = maxOff
	}
	next := cur + deltaRows
	if next < 0 {
		next = 0
	}
	if next >= maxOff {
		t.offset = maxOff
		t.pinnedBottom = true
	} else {
		t.offset = next
		t.pinnedBottom = false
	}
}

// ObserveKeyScroll 记录键盘滚动或常规按键（toTop/toBottom/pageDelta/普通打字自动贴底）。
func (t *ScrollbarTracker) ObserveKeyScroll(pageDelta int, toTop, toBottom, resetToBottom bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.altScreen {
		return
	}
	maxOff := t.scrollbackRows
	switch {
	case toTop:
		t.offset = 0
		t.pinnedBottom = maxOff <= 0
	case toBottom || resetToBottom:
		t.offset = maxOff
		t.pinnedBottom = true
	case pageDelta != 0:
		if maxOff <= 0 {
			t.offset = 0
			t.pinnedBottom = true
			return
		}
		cur := t.offset
		if t.pinnedBottom {
			cur = maxOff
		}
		next := cur + pageDelta
		if next < 0 {
			next = 0
		}
		if next >= maxOff {
			t.offset = maxOff
			t.pinnedBottom = true
		} else {
			t.offset = next
			t.pinnedBottom = false
		}
	}
}

// ObserveClear 仅清空回滚历史，保留 ClearScrollback 不改变的光标和折行状态。
func (t *ScrollbarTracker) ObserveClear() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.scrollbackRows = 0
	t.offset = 0
	t.pinnedBottom = true
	t.mu.Unlock()
}

// ObserveClearScreen 对齐 ClearScreen：清除历史并将提示行移至顶部，保留当前列。
func (t *ScrollbarTracker) ObserveClearScreen() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.curRow = 0
	t.pendingWrap = false
	t.scrollbackRows = 0
	t.offset = 0
	t.pinnedBottom = true
	t.mu.Unlock()
}

// ObserveDrag 在 UI 渲染帧观察鼠标是否正在拖拽右侧滚动条并同步位置，返回当前是否处于拖拽状态。
func (t *ScrollbarTracker) ObserveDrag(boxW, boxH, pointerX, pointerY, trackWidth, minThumbLen float32, flush bool, leftPressed bool) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if !leftPressed {
		t.draggingBar = false
		t.wasLeftPressed = false
		return false
	}

	maxOff := t.scrollbackRows
	if t.altScreen || maxOff <= 0 || boxW <= 0 || boxH <= 0 {
		t.wasLeftPressed = true
		t.draggingBar = false
		return false
	}

	if trackWidth <= 0 {
		trackWidth = 12
	}
	if minThumbLen <= 0 {
		minThumbLen = 24
	}
	inset := float32(2)
	if flush {
		inset = 0
	}

	avail := boxH - 2*inset
	if avail <= 0 {
		t.wasLeftPressed = true
		return false
	}
	viewF := float32(max(1, t.rows))
	contentF := float32(max(1, t.rows) + t.scrollbackRows)
	thumbLen := avail * (viewF / contentF)
	if thumbLen < minThumbLen {
		thumbLen = minThumbLen
	}
	if thumbLen > avail {
		thumbLen = avail
	}
	travel := avail - thumbLen

	justPressed := !t.wasLeftPressed
	t.wasLeftPressed = true

	if justPressed {
		if pointerX >= boxW-trackWidth && pointerX <= boxW && pointerY >= 0 && pointerY <= boxH {
			curOff := t.offset
			if t.pinnedBottom {
				curOff = maxOff
			}
			thumbY := inset
			if travel > 0 {
				thumbY = inset + travel*(float32(curOff)/float32(maxOff))
			}
			if pointerY >= thumbY && pointerY < thumbY+thumbLen {
				t.barGrab = pointerY - thumbY
			} else {
				t.barGrab = thumbLen / 2
			}
			t.draggingBar = true
		}
	}

	if t.draggingBar && travel > 0 {
		ratio := (pointerY - t.barGrab - inset) / travel
		if ratio < 0 {
			ratio = 0
		} else if ratio > 1 {
			ratio = 1
		}
		next := int(math.Round(float64(ratio) * float64(maxOff)))
		if next >= maxOff {
			t.offset = maxOff
			t.pinnedBottom = true
		} else {
			if next < 0 {
				next = 0
			}
			t.offset = next
			t.pinnedBottom = false
		}
	}
	return t.draggingBar
}

// IsDragging 返回当前是否正在拖拽滚动条滑块。
func (t *ScrollbarTracker) IsDragging() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	d := t.draggingBar
	t.mu.Unlock()
	return d
}

// Snapshot 返回当前用于绘制的 (total, viewRows, offset, altScreen) 原子一致快照。
func (t *ScrollbarTracker) Snapshot() (total, viewRows, offset int, altScreen bool) {
	if t == nil {
		return 0, 0, 0, false
	}
	t.mu.Lock()
	viewRows = t.rows
	if viewRows <= 0 {
		viewRows = 24
	}
	total = viewRows + t.scrollbackRows
	maxOff := t.scrollbackRows
	if t.pinnedBottom {
		offset = maxOff
	} else {
		offset = t.offset
		if offset < 0 {
			offset = 0
		} else if offset > maxOff {
			offset = maxOff
		}
	}
	altScreen = t.altScreen
	t.mu.Unlock()
	return total, viewRows, offset, altScreen
}

func (t *ScrollbarTracker) clampLocked() {
	maxOff := t.scrollbackRows
	if t.pinnedBottom || maxOff <= 0 {
		t.offset = maxOff
		return
	}
	if t.offset < 0 {
		t.offset = 0
	} else if t.offset > maxOff {
		t.offset = maxOff
		t.pinnedBottom = true
	}
}
