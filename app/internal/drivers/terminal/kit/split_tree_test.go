package termkit

import (
	"math"
	"reflect"
	"testing"
)

func almostEqual32(a, b float32) bool {
	return math.Abs(float64(a-b)) < 1e-4
}

func TestSplitNodeLayoutRectsAndGeometricFocus(t *testing.T) {
	// 构造不对称布局：
	// 左半 p1 [0, 0, 0.4, 1.0]
	// 右半上下拆分为 p2 [0.4, 0, 0.6, 0.3]（上）与 p3 [0.4, 0.3, 0.6, 0.7]（下）
	root := NewLeaf("p1")
	root.SplitPane("p1", "p2", SplitHorizontal)
	root.Ratio = 40
	root.SplitPane("p2", "p3", SplitVertical)
	root.Second.Ratio = 30

	rects := root.LayoutRects()
	if len(rects) != 3 {
		t.Fatalf("LayoutRects len = %d, want 3", len(rects))
	}
	byID := make(map[string]PaneRect, len(rects))
	for _, r := range rects {
		byID[r.PaneID] = r
	}

	if r := byID["p1"]; !almostEqual32(r.X, 0) || !almostEqual32(r.Y, 0) || !almostEqual32(r.W, 0.4) || !almostEqual32(r.H, 1.0) {
		t.Fatalf("unexpected p1 rect: %+v", r)
	}
	if r := byID["p2"]; !almostEqual32(r.X, 0.4) || !almostEqual32(r.Y, 0) || !almostEqual32(r.W, 0.6) || !almostEqual32(r.H, 0.3) {
		t.Fatalf("unexpected p2 rect: %+v", r)
	}
	if r := byID["p3"]; !almostEqual32(r.X, 0.4) || !almostEqual32(r.Y, 0.3) || !almostEqual32(r.W, 0.6) || !almostEqual32(r.H, 0.7) {
		t.Fatalf("unexpected p3 rect: %+v", r)
	}

	// 从 p1 向右应命中共享边界投影重叠更大的 p3（0.7 > 0.3）
	if got := root.MoveFocusGeometric("p1", FocusRight); got != "p3" {
		t.Fatalf("MoveFocusGeometric(p1, right) = %q, want p3", got)
	}
	if got := root.MoveFocusGeometric("p1", FocusLeft); got != "" {
		t.Fatalf("MoveFocusGeometric(p1, left) = %q, want empty", got)
	}
	if got := root.MoveFocusGeometric("p2", FocusLeft); got != "p1" {
		t.Fatalf("MoveFocusGeometric(p2, left) = %q, want p1", got)
	}
	if got := root.MoveFocusGeometric("p2", FocusDown); got != "p3" {
		t.Fatalf("MoveFocusGeometric(p2, down) = %q, want p3", got)
	}
	if got := root.MoveFocusGeometric("p3", FocusUp); got != "p2" {
		t.Fatalf("MoveFocusGeometric(p3, up) = %q, want p2", got)
	}
	if got := root.MoveFocusGeometric("p3", FocusDown); got != "" {
		t.Fatalf("MoveFocusGeometric(p3, down) = %q, want empty", got)
	}
}

func TestSplitNodeMoveFocus2x2Grid(t *testing.T) {
	// 2x2 网格：
	// p1 | p3
	// ---+---
	// p2 | p4
	root := NewLeaf("p1")
	root.SplitPane("p1", "p3", SplitHorizontal)
	root.SplitPane("p1", "p2", SplitVertical)
	root.SplitPane("p3", "p4", SplitVertical)

	if got := root.MoveFocusGeometric("p1", FocusRight); got != "p3" {
		t.Fatalf("p1 right = %q, want p3", got)
	}
	if got := root.MoveFocusGeometric("p2", FocusRight); got != "p4" {
		t.Fatalf("p2 right = %q, want p4", got)
	}
	if got := root.MoveFocusGeometric("p4", FocusLeft); got != "p2" {
		t.Fatalf("p4 left = %q, want p2", got)
	}
	if got := root.MoveFocusGeometric("p4", FocusUp); got != "p3" {
		t.Fatalf("p4 up = %q, want p3", got)
	}
}

func TestSplitNodeSwapPaneAndToggleOrientation(t *testing.T) {
	root := NewLeaf("p1")
	root.SplitPane("p1", "p2", SplitHorizontal)
	root.SplitPane("p2", "p3", SplitVertical)

	// 跨子树互换 p1 与 p3
	if !root.SwapPane("p1", "p3") {
		t.Fatal("expected cross-subtree swap to succeed")
	}
	if !reflect.DeepEqual(root.PaneIDs(), []string{"p3", "p2", "p1"}) {
		t.Fatalf("unexpected order after swap: %v", root.PaneIDs())
	}
	// 自交换幂等
	if !root.SwapPane("p2", "p2") {
		t.Fatal("expected idempotent self-swap to succeed")
	}
	// 不存在 ID 返回 false
	if root.SwapPane("p2", "missing") {
		t.Fatal("expected swap with missing ID to fail")
	}

	// 翻转 p2 直接父节点方向（Vertical -> Horizontal -> Vertical）
	if root.Second.Axis != SplitVertical {
		t.Fatalf("expected initial second axis vertical")
	}
	if !root.ToggleSplitOrientation("p2") {
		t.Fatal("expected ToggleSplitOrientation to succeed")
	}
	if root.Second.Axis != SplitHorizontal {
		t.Fatalf("expected flipped axis horizontal, got %v", root.Second.Axis)
	}
	if !root.ToggleSplitOrientation("p1") {
		t.Fatal("expected ToggleSplitOrientation on sibling p1 to succeed")
	}
	if root.Second.Axis != SplitVertical {
		t.Fatalf("expected flipped back to vertical, got %v", root.Second.Axis)
	}

	// 单叶无父分割线时返回 false
	single := NewLeaf("solo")
	if single.ToggleSplitOrientation("solo") {
		t.Fatal("expected single leaf ToggleSplitOrientation to return false")
	}
}

func TestSplitNodeResizePaneClampingAndAncestors(t *testing.T) {
	root := NewLeaf("p1")
	root.SplitPane("p1", "p2", SplitHorizontal)
	root.SplitPane("p2", "p3", SplitVertical)

	// p2 向下调整：命中直接父节点 SplitVertical（50 -> 62）
	if !root.ResizePane("p2", FocusDown, 12) {
		t.Fatal("expected ResizePane vertical down to succeed")
	}
	if !almostEqual32(root.Second.Ratio, 62) {
		t.Fatalf("second ratio = %v, want 62", root.Second.Ratio)
	}

	// p2 向左调整：越过 Vertical 父节点命中祖先 Root Horizontal（50 -> 35）
	if !root.ResizePane("p2", FocusLeft, 15) {
		t.Fatal("expected ResizePane horizontal left on ancestor to succeed")
	}
	if !almostEqual32(root.Ratio, 35) {
		t.Fatalf("root ratio = %v, want 35", root.Ratio)
	}

	// 钳位下限 15 与上限 85
	if !root.ResizePane("p1", FocusLeft, 90) || !almostEqual32(root.Ratio, 15) {
		t.Fatalf("expected ratio clamped to 15, got %v", root.Ratio)
	}
	if !root.ResizePane("p1", FocusRight, 120) || !almostEqual32(root.Ratio, 85) {
		t.Fatalf("expected ratio clamped to 85, got %v", root.Ratio)
	}

	// p1 无垂直祖先分割线 -> 返回 false
	if root.ResizePane("p1", FocusUp, 5) {
		t.Fatal("expected ResizePane with no matching vertical ancestor to return false")
	}
}

func TestSplitNodeCloseOtherPanesCloneAndPaneAtIndex(t *testing.T) {
	root := NewLeaf("p1")
	root.SplitPane("p1", "p2", SplitHorizontal)
	root.SplitPane("p2", "p3", SplitVertical)
	root.Ratio = 35

	// PaneAtIndex
	if root.PaneAtIndex(0) != "p1" || root.PaneAtIndex(1) != "p2" || root.PaneAtIndex(2) != "p3" {
		t.Fatalf("unexpected PaneAtIndex results: %q %q %q", root.PaneAtIndex(0), root.PaneAtIndex(1), root.PaneAtIndex(2))
	}
	if root.PaneAtIndex(-1) != "" || root.PaneAtIndex(3) != "" {
		t.Fatalf("expected out-of-range PaneAtIndex to return empty")
	}

	// Clone 深拷贝隔离
	cloned := root.Clone()
	cloned.Ratio = 70
	cloned.SwapPane("p1", "p3")
	if !almostEqual32(root.Ratio, 35) || !reflect.DeepEqual(root.PaneIDs(), []string{"p1", "p2", "p3"}) {
		t.Fatalf("mutating clone affected original: ratio=%v ids=%v", root.Ratio, root.PaneIDs())
	}

	// CloseOtherPanes 未知 ID 保持原树不变
	unchanged, removedNone := root.CloseOtherPanes("unknown")
	if unchanged != root || len(removedNone) != 0 {
		t.Fatalf("expected unknown keepID to preserve tree, got removed=%v", removedNone)
	}

	// CloseOtherPanes 仅保留 p2
	kept, removed := root.CloseOtherPanes("p2")
	if !kept.IsLeaf() || kept.PaneID != "p2" {
		t.Fatalf("expected single leaf p2, got %+v", kept)
	}
	if !reflect.DeepEqual(removed, []string{"p1", "p3"}) {
		t.Fatalf("removed = %v, want [p1 p3]", removed)
	}
}
