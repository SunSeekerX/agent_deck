package appcfg

import "testing"

func TestMinWindowSizeFloorAndZoomScaling(t *testing.T) {
	if MinWindowWidth != 1080 || MinWindowHeight != 680 {
		t.Fatalf("unexpected min window floor: %dx%d, want 1080x680", MinWindowWidth, MinWindowHeight)
	}

	if w, h := ClampWindowSize(800, 500); w != 1080 || h != 680 {
		t.Fatalf("ClampWindowSize(800, 500) = %dx%d, want 1080x680", w, h)
	}

	if w, h := EffectiveMinWindowSize(100); w != 1080 || h != 680 {
		t.Fatalf("EffectiveMinWindowSize(100) = %dx%d, want 1080x680", w, h)
	}
	if w, h := EffectiveMinWindowSize(85); w != 1080 || h != 680 {
		t.Fatalf("EffectiveMinWindowSize(85) = %dx%d, want 1080x680", w, h)
	}
	if w, h := EffectiveMinWindowSize(125); w != 1350 || h != 850 {
		t.Fatalf("EffectiveMinWindowSize(125) = %dx%d, want 1350x850", w, h)
	}
	if w, h := EffectiveMinWindowSize(150); w != 1440 || h != 900 {
		t.Fatalf("EffectiveMinWindowSize(150) = %dx%d, want 1440x900 cap", w, h)
	}

	// 旧配置记录了过小历史窗口尺寸（如 860×560），启动时应自动向上夹紧至最小安全尺寸
	cfg := DefaultConfig()
	cfg.RememberWindowBounds = true
	cfg.LastWindowWidth = 860
	cfg.LastWindowHeight = 560
	cfg.LastWindowX = 120
	cfg.LastWindowY = 80
	cfg.HasLastWindowPos = true
	w, h, x, y, hasPos, maxFlag := cfg.EffectiveStartupWindowBounds()
	if w != 1080 || h != 680 || x != 120 || y != 80 || !hasPos || maxFlag {
		t.Fatalf("unexpected startup bounds for tiny remembered size: %dx%d @(%d,%d) pos=%v max=%v", w, h, x, y, hasPos, maxFlag)
	}

	// 高缩放（125%）下，预设 1120×720 也会自动抬升到 >= 1350×850
	cfg2 := DefaultConfig()
	cfg2.UIScale = 125
	cfg2.WindowWidth = 1120
	cfg2.WindowHeight = 720
	w2, h2, _, _, _, _ := cfg2.EffectiveStartupWindowBounds()
	if w2 < 1350 || h2 < 850 {
		t.Fatalf("high-scale startup bounds too small: %dx%d, want >= 1350x850", w2, h2)
	}
}
