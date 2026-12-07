package termkit

// SplitAxis 描述终端分屏方向
type SplitAxis int

const (
	SplitHorizontal SplitAxis = iota // 左右并排分屏
	SplitVertical                    // 上下叠放分屏
)

// SplitNode 表示终端会话内部的递归二叉树分屏布局（叶子节点绑定单个 PaneID）
type SplitNode struct {
	PaneID string
	Axis   SplitAxis
	Ratio  float32 // 第一个子区域占比百分比（15..85，默认 50）
	First  *SplitNode
	Second *SplitNode
}

// NewLeaf 创建一个单窗格叶子节点
func NewLeaf(paneID string) *SplitNode {
	return &SplitNode{PaneID: paneID}
}

// IsLeaf 判断是否为终端窗格叶子节点
func (n *SplitNode) IsLeaf() bool {
	return n != nil && n.First == nil && n.Second == nil
}

// PaneCount 统计当前树内的终端窗格总数
func (n *SplitNode) PaneCount() int {
	if n == nil {
		return 0
	}
	if n.IsLeaf() {
		if n.PaneID == "" {
			return 0
		}
		return 1
	}
	return n.First.PaneCount() + n.Second.PaneCount()
}

// PaneIDs 按深度优先顺序收集全部窗格 ID
func (n *SplitNode) PaneIDs() []string {
	if n == nil {
		return nil
	}
	var out []string
	n.collectIDs(&out)
	return out
}

func (n *SplitNode) collectIDs(out *[]string) {
	if n == nil {
		return
	}
	if n.IsLeaf() {
		if n.PaneID != "" {
			*out = append(*out, n.PaneID)
		}
		return
	}
	n.First.collectIDs(out)
	n.Second.collectIDs(out)
}

// SplitPane 在指定目标窗格位置按 axis 拆出新窗格 newPaneID
func (n *SplitNode) SplitPane(targetID, newPaneID string, axis SplitAxis) bool {
	if n == nil || targetID == "" || newPaneID == "" {
		return false
	}
	if n.IsLeaf() {
		if n.PaneID != targetID {
			return false
		}
		oldID := n.PaneID
		n.PaneID = ""
		n.Axis = axis
		n.Ratio = 50
		n.First = NewLeaf(oldID)
		n.Second = NewLeaf(newPaneID)
		return true
	}
	if n.First.SplitPane(targetID, newPaneID, axis) {
		return true
	}
	return n.Second.SplitPane(targetID, newPaneID, axis)
}

// RemovePane 从分屏树中移除指定窗格，并将剩余兄弟节点提升取代空容器；返回新的根节点与是否成功移除
func RemovePane(root *SplitNode, targetID string) (*SplitNode, bool) {
	if root == nil || targetID == "" {
		return root, false
	}
	if root.IsLeaf() {
		if root.PaneID == targetID {
			return nil, true
		}
		return root, false
	}
	if nextFirst, removed := RemovePane(root.First, targetID); removed {
		if nextFirst == nil {
			return root.Second, true
		}
		root.First = nextFirst
		return root, true
	}
	if nextSecond, removed := RemovePane(root.Second, targetID); removed {
		if nextSecond == nil {
			return root.First, true
		}
		root.Second = nextSecond
		return root, true
	}
	return root, false
}

// AdjacentPane 返回当前窗格前/后相邻的窗格 ID（循环切换焦点）
func (n *SplitNode) AdjacentPane(currentID string, delta int) string {
	ids := n.PaneIDs()
	if len(ids) == 0 {
		return ""
	}
	if len(ids) == 1 {
		return ids[0]
	}
	idx := 0
	for i, id := range ids {
		if id == currentID {
			idx = i
			break
		}
	}
	next := (idx + delta) % len(ids)
	if next < 0 {
		next += len(ids)
	}
	return ids[next]
}

// FocusDirection 表示分屏窗格的几何导航与尺寸调整方向。
type FocusDirection string

const (
	FocusLeft  FocusDirection = "left"
	FocusRight FocusDirection = "right"
	FocusUp    FocusDirection = "up"
	FocusDown  FocusDirection = "down"
)

// PaneRect 描述单个窗格在归一化布局空间 [0,1]×[0,1] 内的几何矩形。
type PaneRect struct {
	PaneID string
	X      float32
	Y      float32
	W      float32
	H      float32
}

const (
	minSplitRatio     float32 = 15
	maxSplitRatio     float32 = 85
	defaultSplitRatio float32 = 50
	splitGeomEpsilon  float32 = 1e-4
)

func effectiveSplitRatio(ratio float32) float32 {
	if ratio < minSplitRatio || ratio > maxSplitRatio {
		return defaultSplitRatio
	}
	return ratio
}

// LayoutRects 递归在归一化空间 [0,1]×[0,1] 按各内部节点的 Axis 与 Ratio 剖分并返回全部叶节点矩形。
func (n *SplitNode) LayoutRects() []PaneRect {
	if n == nil {
		return nil
	}
	var out []PaneRect
	n.collectLayoutRects(0, 0, 1, 1, &out)
	return out
}

func (n *SplitNode) collectLayoutRects(x, y, w, h float32, out *[]PaneRect) {
	if n == nil {
		return
	}
	if n.IsLeaf() {
		if n.PaneID != "" {
			*out = append(*out, PaneRect{PaneID: n.PaneID, X: x, Y: y, W: w, H: h})
		}
		return
	}
	if n.First == nil {
		n.Second.collectLayoutRects(x, y, w, h, out)
		return
	}
	if n.Second == nil {
		n.First.collectLayoutRects(x, y, w, h, out)
		return
	}
	frac := effectiveSplitRatio(n.Ratio) / 100.0
	if n.Axis == SplitHorizontal {
		w1 := w * frac
		w2 := w - w1
		n.First.collectLayoutRects(x, y, w1, h, out)
		n.Second.collectLayoutRects(x+w1, y, w2, h, out)
	} else {
		h1 := h * frac
		h2 := h - h1
		n.First.collectLayoutRects(x, y, w, h1, out)
		n.Second.collectLayoutRects(x, y+h1, w, h2, out)
	}
}

// MoveFocusGeometric 复刻 Windows Terminal Pane::_IsAdjacent 几何邻接策略：
// 在归一化空间内查找于 dir 方向与当前窗格共享边界且垂直/水平投影重叠最大的邻居窗格 ID；
// 无该方向邻居时返回空串。
func (n *SplitNode) MoveFocusGeometric(currentID string, dir FocusDirection) string {
	if n == nil || currentID == "" {
		return ""
	}
	rects := n.LayoutRects()
	if len(rects) <= 1 {
		return ""
	}
	curIdx := -1
	for i := range rects {
		if rects[i].PaneID == currentID {
			curIdx = i
			break
		}
	}
	if curIdx < 0 {
		return ""
	}
	cur := rects[curIdx]

	bestID := ""
	var bestOverlap float32
	for i := range rects {
		if i == curIdx {
			continue
		}
		cand := rects[i]
		overlap, ok := adjacentRectOverlap(cur, cand, dir)
		if !ok {
			continue
		}
		if bestID == "" || overlap > bestOverlap+splitGeomEpsilon {
			bestID = cand.PaneID
			bestOverlap = overlap
		}
	}
	return bestID
}

func adjacentRectOverlap(cur, cand PaneRect, dir FocusDirection) (float32, bool) {
	switch dir {
	case FocusRight:
		if absFloat32((cur.X+cur.W)-cand.X) > splitGeomEpsilon {
			return 0, false
		}
		ov := minFloat32(cur.Y+cur.H, cand.Y+cand.H) - maxFloat32(cur.Y, cand.Y)
		return ov, ov > splitGeomEpsilon
	case FocusLeft:
		if absFloat32(cur.X-(cand.X+cand.W)) > splitGeomEpsilon {
			return 0, false
		}
		ov := minFloat32(cur.Y+cur.H, cand.Y+cand.H) - maxFloat32(cur.Y, cand.Y)
		return ov, ov > splitGeomEpsilon
	case FocusDown:
		if absFloat32((cur.Y+cur.H)-cand.Y) > splitGeomEpsilon {
			return 0, false
		}
		ov := minFloat32(cur.X+cur.W, cand.X+cand.W) - maxFloat32(cur.X, cand.X)
		return ov, ov > splitGeomEpsilon
	case FocusUp:
		if absFloat32(cur.Y-(cand.Y+cand.H)) > splitGeomEpsilon {
			return 0, false
		}
		ov := minFloat32(cur.X+cur.W, cand.X+cand.W) - maxFloat32(cur.X, cand.X)
		return ov, ov > splitGeomEpsilon
	default:
		return 0, false
	}
}

// SwapPane 互换分屏树中两个叶节点的 PaneID（支持同父与跨子树，idA==idB 且存在时幂等返回 true）。
func (n *SplitNode) SwapPane(idA, idB string) bool {
	if n == nil || idA == "" || idB == "" {
		return false
	}
	leafA := n.findLeaf(idA)
	if leafA == nil {
		return false
	}
	if idA == idB {
		return true
	}
	leafB := n.findLeaf(idB)
	if leafB == nil {
		return false
	}
	leafA.PaneID, leafB.PaneID = leafB.PaneID, leafA.PaneID
	return true
}

func (n *SplitNode) findLeaf(targetID string) *SplitNode {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		if n.PaneID == targetID {
			return n
		}
		return nil
	}
	if found := n.First.findLeaf(targetID); found != nil {
		return found
	}
	return n.Second.findLeaf(targetID)
}

func (n *SplitNode) findPathToLeaf(targetID string, path *[]*SplitNode) bool {
	if n == nil {
		return false
	}
	*path = append(*path, n)
	if n.IsLeaf() {
		if n.PaneID == targetID {
			return true
		}
		*path = (*path)[:len(*path)-1]
		return false
	}
	if n.First.findPathToLeaf(targetID, path) {
		return true
	}
	if n.Second.findPathToLeaf(targetID, path) {
		return true
	}
	*path = (*path)[:len(*path)-1]
	return false
}

// ToggleSplitOrientation 查找包含 targetID 的直接父内部节点，并翻转 SplitHorizontal <-> SplitVertical。
func (n *SplitNode) ToggleSplitOrientation(targetID string) bool {
	if n == nil || targetID == "" {
		return false
	}
	var path []*SplitNode
	if !n.findPathToLeaf(targetID, &path) || len(path) < 2 {
		return false
	}
	parent := path[len(path)-2]
	if parent.Axis == SplitHorizontal {
		parent.Axis = SplitVertical
	} else {
		parent.Axis = SplitHorizontal
	}
	return true
}

// ResizePane 向上查找最近匹配方向轴的祖先分割线，按 dir 增减 Ratio（单位百分比）并钳位至 [15, 85]。
func (n *SplitNode) ResizePane(targetID string, dir FocusDirection, delta float32) bool {
	if n == nil || targetID == "" || delta == 0 {
		return false
	}
	var wantAxis SplitAxis
	var sign float32
	switch dir {
	case FocusRight:
		wantAxis = SplitHorizontal
		sign = 1
	case FocusLeft:
		wantAxis = SplitHorizontal
		sign = -1
	case FocusDown:
		wantAxis = SplitVertical
		sign = 1
	case FocusUp:
		wantAxis = SplitVertical
		sign = -1
	default:
		return false
	}

	var path []*SplitNode
	if !n.findPathToLeaf(targetID, &path) || len(path) < 2 {
		return false
	}
	for i := len(path) - 2; i >= 0; i-- {
		anc := path[i]
		if anc.Axis != wantAxis {
			continue
		}
		next := effectiveSplitRatio(anc.Ratio) + sign*delta
		if next < minSplitRatio {
			next = minSplitRatio
		} else if next > maxSplitRatio {
			next = maxSplitRatio
		}
		anc.Ratio = next
		return true
	}
	return false
}

// CloseOtherPanes 裁剪整棵树仅保留 keepID 单个叶节点，返回新根节点与全部被移除的旧 PaneID 列表；
// 若 keepID 不在树中，则保持原树不变并返回 nil 移除列表。
func (n *SplitNode) CloseOtherPanes(keepID string) (*SplitNode, []string) {
	if n == nil || keepID == "" {
		return n, nil
	}
	ids := n.PaneIDs()
	found := false
	for _, id := range ids {
		if id == keepID {
			found = true
			break
		}
	}
	if !found {
		return n, nil
	}
	removed := make([]string, 0, len(ids)-1)
	for _, id := range ids {
		if id != keepID {
			removed = append(removed, id)
		}
	}
	return NewLeaf(keepID), removed
}

// Clone 深拷贝整棵分屏树（用于布局持久化与撤销关闭栈快照隔离）。
func (n *SplitNode) Clone() *SplitNode {
	if n == nil {
		return nil
	}
	return &SplitNode{
		PaneID: n.PaneID,
		Axis:   n.Axis,
		Ratio:  n.Ratio,
		First:  n.First.Clone(),
		Second: n.Second.Clone(),
	}
}

// PaneAtIndex 按深度优先顺序返回第 idx 个（0-based）窗格 ID，越界时返回空串。
func (n *SplitNode) PaneAtIndex(idx int) string {
	if n == nil || idx < 0 {
		return ""
	}
	ids := n.PaneIDs()
	if idx >= len(ids) {
		return ""
	}
	return ids[idx]
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func minFloat32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func maxFloat32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
