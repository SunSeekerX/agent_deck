package appcfg

import (
	"slices"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestEditorConfigDefaultsNormalizeAndRulers(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()
	cfg.Normalize()
	if got := cfg.EditorCustomizedCount(); got != 0 {
		t.Fatalf("default config should have 0 customized editor items, got %d", got)
	}
	if cfg.Editor.EffectiveTabSize() != 4 {
		t.Fatalf("expected default tab size 4, got %d", cfg.Editor.EffectiveTabSize())
	}
	if cfg.Editor.EffectiveLineHeight() != 1.5 {
		t.Fatalf("expected default line height 1.5, got %v", cfg.Editor.EffectiveLineHeight())
	}
	if !cfg.Editor.SoftWrapEnabled() || !cfg.Editor.DiffSoftWrapEnabled() {
		t.Fatalf("expected default soft wrap enabled")
	}

	cols, ok := ParseEditorRulersInput("120, 80，100, 80")
	if !ok || !slices.Equal(cols, []int{80, 100, 120}) {
		t.Fatalf("unexpected parsed rulers: ok=%v cols=%v", ok, cols)
	}
	if got := FormatEditorRulers(cols); got != "80, 100, 120" {
		t.Fatalf("unexpected formatted rulers: %q", got)
	}
	if cols, ok := ParseEditorRulersInput("off"); !ok || len(cols) != 0 {
		t.Fatalf("expected off to clear rulers, got ok=%v cols=%v", ok, cols)
	}
	if _, ok := ParseEditorRulersInput("10, 999"); ok {
		t.Fatal("expected out-of-range rulers to fail validation")
	}

	cfg.Editor.TabSize = 2
	cfg.Editor.IndentStyle = "spaces"
	cfg.Editor.Rulers = []int{80, 120}
	cfg.Editor.DisableLigatures = true
	cfg.Editor.FontFeatures = "+ss01, +cv05"
	cfg.Editor.SetSoftWrapEnabled(false)
	cfg.Editor.FormatOnSave = true
	cfg.Editor.Normalize()

	if got := cfg.Editor.EffectiveFontFeatures(); got != "-calt, -liga, -dlig, +ss01, +cv05" {
		t.Fatalf("unexpected font features: %q", got)
	}
	if got := cfg.EditorCustomizedCount(); got != 7 {
		t.Fatalf("expected 7 customized editor items, got %d", got)
	}

	raw, err := toml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	var roundTrip Config
	if err := toml.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	roundTrip.Normalize()
	if !roundTrip.Editor.Equal(cfg.Editor) {
		t.Fatalf("editor config roundtrip mismatch:\n got=%+v\nwant=%+v", roundTrip.Editor, cfg.Editor)
	}

	roundTrip.ResetEditorDefaults()
	if got := roundTrip.EditorCustomizedCount(); got != 0 {
		t.Fatalf("expected 0 customized items after ResetEditorDefaults, got %d", got)
	}
}

func TestTerminalStickyScrollConfigHelpers(t *testing.T) {
	t.Parallel()

	tc := DefaultConfig().Terminal
	if !tc.StickyScrollEnabled() {
		t.Fatal("sticky scroll should be enabled by default")
	}
	if tc.EffectiveStickyScrollMaxLines() != 1 {
		t.Fatalf("expected default sticky max lines 1, got %d", tc.EffectiveStickyScrollMaxLines())
	}
	if !tc.ScrollbarCommandMarksEnabled() {
		t.Fatal("scrollbar command marks should be enabled by default")
	}

	fp1 := tc.ScrollbarFingerprint()
	tc.StickyScrollMaxLines = 3
	fp2 := tc.ScrollbarFingerprint()
	if fp1 == fp2 {
		t.Fatal("expected ScrollbarFingerprint to change when StickyScrollMaxLines changes")
	}
	tc.StickyScrollMaxLines = 99
	if got := tc.EffectiveStickyScrollMaxLines(); got != 5 {
		t.Fatalf("expected clamped sticky max lines 5, got %d", got)
	}
	tc.DisableStickyScroll = true
	if tc.StickyScrollEnabled() {
		t.Fatal("expected StickyScrollEnabled false when DisableStickyScroll is true")
	}
}
