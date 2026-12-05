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
