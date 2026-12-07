package codews

import "testing"

func TestNormalizeClampsSplitsWithoutSnapBack(t *testing.T) {
	// 1. 高窗口（如 2000px 下 96px 底部终端 = TopSplitPercent 95.2%）不再回弹
	st := DefaultState()
	st.Dock.TopSplitPercent = 95.2
	st.Dock.BottomCollapsed = true
	st.Normalize()
	if st.Dock.TopSplitPercent != 95.2 {
		t.Fatalf("TopSplitPercent=95.2 snapped back to %v", st.Dock.TopSplitPercent)
	}
	if !st.Dock.BottomCollapsed {
		t.Fatalf("BottomCollapsed should be preserved after Normalize")
	}

	// 2. 越界极值按范围夹紧，而不是直接重置为默认值
	st.Dock.TopSplitPercent = 120
	st.Canvas.CodeSplitPercent = 82
	st.SplitPercent = 91
	st.BentoRightSplitPercent = 9
	st.Normalize()
	if st.Dock.TopSplitPercent != 99 {
		t.Fatalf("TopSplitPercent=120 should clamp to 99, got %v", st.Dock.TopSplitPercent)
	}
	st.Dock.TopSplitPercent = 0.2
	st.Normalize()
	if st.Dock.TopSplitPercent != 1 {
		t.Fatalf("TopSplitPercent=0.2 should clamp to 1, got %v", st.Dock.TopSplitPercent)
	}
	if st.Canvas.CodeSplitPercent != 75 {
		t.Fatalf("CodeSplitPercent=82 should clamp to 75, got %v", st.Canvas.CodeSplitPercent)
	}
	if st.SplitPercent != 85 {
		t.Fatalf("SplitPercent=91 should clamp to 85, got %v", st.SplitPercent)
	}
	if st.BentoRightSplitPercent != 15 {
		t.Fatalf("BentoRightSplitPercent=9 should clamp to 15, got %v", st.BentoRightSplitPercent)
	}

	// 3. 零值/负值代表未初始化，赋予合理默认值
	zero := CodeWorkspaceState{}
	zero.Normalize()
	if zero.Dock.TopSplitPercent != 52 || zero.Canvas.CodeSplitPercent != 38 || zero.SplitPercent != 52 || zero.BentoRightSplitPercent != 52 {
		t.Fatalf("unexpected defaults for zero state: dock=%v canvas=%v split=%v bento=%v",
			zero.Dock.TopSplitPercent, zero.Canvas.CodeSplitPercent, zero.SplitPercent, zero.BentoRightSplitPercent)
	}
}
