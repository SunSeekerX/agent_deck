package appcfg

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTerminalAdvancedZeroValueAndDefaultFallbacks(t *testing.T) {
	// Zero-value TerminalConfig simulates an older config.toml lacking all new fields.
	var zero TerminalConfig

	if !zero.ShellIntegrationEnabled() {
		t.Fatal("ShellIntegrationEnabled default want true")
	}
	if !zero.ReloadEnvEnabled() {
		t.Fatal("ReloadEnvEnabled default want true")
	}
	if got := zero.NormalizedSessionRestoreMode(); got != "layout_and_content" {
		t.Fatalf("NormalizedSessionRestoreMode default = %q, want layout_and_content", got)
	}
	if got := zero.NormalizedCloseOnExit(); got != "never" {
		t.Fatalf("NormalizedCloseOnExit default = %q, want never", got)
	}
	if !zero.TrimPasteEnabled() {
		t.Fatal("TrimPasteEnabled default want true")
	}
	if got := zero.NormalizedMultiLinePasteWarn(); got != "automatic" {
		t.Fatalf("NormalizedMultiLinePasteWarn default = %q, want automatic", got)
	}
	if !zero.LargePasteWarnEnabled() {
		t.Fatal("LargePasteWarnEnabled default want true")
	}
	if got := zero.EffectiveSafeURISchemes(); !reflect.DeepEqual(got, []string{"http", "https", "mailto"}) {
		t.Fatalf("EffectiveSafeURISchemes default = %v", got)
	}
	if !zero.UnfocusedDimEnabled() {
		t.Fatal("UnfocusedDimEnabled default want true")
	}
	if got := zero.NormalizedShaderPreset(); got != "none" {
		t.Fatalf("NormalizedShaderPreset default = %q, want none", got)
	}
	if got := zero.NormalizedWindowVibrancy(); got != "none" {
		t.Fatalf("NormalizedWindowVibrancy default = %q, want none", got)
	}
	if got := zero.EffectiveBackgroundOpacity(); got != 100 {
		t.Fatalf("EffectiveBackgroundOpacity default = %d, want 100", got)
	}
	if got := zero.EffectiveBackgroundImageOpacity(); got != 0.22 {
		t.Fatalf("EffectiveBackgroundImageOpacity default = %v, want 0.22", got)
	}
	if got := zero.NormalizedBackgroundImageStretch(); got != "cover" {
		t.Fatalf("NormalizedBackgroundImageStretch default = %q, want cover", got)
	}
	if got := zero.EffectiveQuakeHeightPercent(); got != 50 {
		t.Fatalf("EffectiveQuakeHeightPercent default = %d, want 50", got)
	}
	if !zero.QuakeAutoHideEnabled() {
		t.Fatal("QuakeAutoHideEnabled default want true")
	}
	if got := zero.EffectiveScrollMultiplier(); got != 1.0 {
		t.Fatalf("EffectiveScrollMultiplier default = %v, want 1.0", got)
	}
	if got := zero.NormalizedClipboardReadMode(); got != "ask" {
		t.Fatalf("NormalizedClipboardReadMode default = %q, want ask", got)
	}
	if !zero.ClipboardWriteEnabled() {
		t.Fatal("ClipboardWriteEnabled default want true")
	}
	if !zero.WTFragmentsEnabled() {
		t.Fatal("WTFragmentsEnabled default want true")
	}
	if !zero.OpenSSHProfilesEnabled() {
		t.Fatal("OpenSSHProfilesEnabled default want true")
	}
	if zero.ExplorerContextMenu {
		t.Fatal("ExplorerContextMenu default want false")
	}

	// DefaultConfig() must carry canonical defaults directly.
	def := DefaultConfig().Terminal
	if def.SessionRestoreMode != "layout_and_content" ||
		def.CloseOnExit != "never" ||
		def.MultiLinePasteWarn != "automatic" ||
		!reflect.DeepEqual(def.SafeURISchemes, []string{"http", "https", "mailto"}) ||
		def.ShaderPreset != "none" ||
		def.WindowVibrancy != "none" ||
		def.BackgroundOpacity != 100 ||
		def.BackgroundImageOpacity != 0.22 ||
		def.BackgroundImageStretch != "cover" ||
		def.QuakeHeightPercent != 50 ||
		def.ScrollMultiplier != 1.0 ||
		def.ClipboardReadMode != "ask" {
		t.Fatalf("unexpected DefaultConfig().Terminal values: %+v", def)
	}
}

func TestTerminalAdvancedNormalizationAndClamping(t *testing.T) {
	// Enum normalization checks.
	for _, tc := range []struct {
		raw  string
		want string
		fn   func(TerminalConfig) string
		set  func(*TerminalConfig, string)
	}{
		{" LAYOUT ", "layout", TerminalConfig.NormalizedSessionRestoreMode, func(c *TerminalConfig, v string) { c.SessionRestoreMode = v }},
		{"off", "off", TerminalConfig.NormalizedSessionRestoreMode, func(c *TerminalConfig, v string) { c.SessionRestoreMode = v }},
		{"invalid", "layout_and_content", TerminalConfig.NormalizedSessionRestoreMode, func(c *TerminalConfig, v string) { c.SessionRestoreMode = v }},

		{"graceful", "graceful", TerminalConfig.NormalizedCloseOnExit, func(c *TerminalConfig, v string) { c.CloseOnExit = v }},
		{"ALWAYS", "always", TerminalConfig.NormalizedCloseOnExit, func(c *TerminalConfig, v string) { c.CloseOnExit = v }},
		{"automatic", "automatic", TerminalConfig.NormalizedCloseOnExit, func(c *TerminalConfig, v string) { c.CloseOnExit = v }},
		{"bogus", "never", TerminalConfig.NormalizedCloseOnExit, func(c *TerminalConfig, v string) { c.CloseOnExit = v }},

		{"always", "always", TerminalConfig.NormalizedMultiLinePasteWarn, func(c *TerminalConfig, v string) { c.MultiLinePasteWarn = v }},
		{"NEVER", "never", TerminalConfig.NormalizedMultiLinePasteWarn, func(c *TerminalConfig, v string) { c.MultiLinePasteWarn = v }},
		{"unknown", "automatic", TerminalConfig.NormalizedMultiLinePasteWarn, func(c *TerminalConfig, v string) { c.MultiLinePasteWarn = v }},

		{"retro_crt", "retro_crt", TerminalConfig.NormalizedShaderPreset, func(c *TerminalConfig, v string) { c.ShaderPreset = v }},
		{"SOFT_GLOW", "soft_glow", TerminalConfig.NormalizedShaderPreset, func(c *TerminalConfig, v string) { c.ShaderPreset = v }},
		{"blur", "none", TerminalConfig.NormalizedShaderPreset, func(c *TerminalConfig, v string) { c.ShaderPreset = v }},

		{"mica", "mica", TerminalConfig.NormalizedWindowVibrancy, func(c *TerminalConfig, v string) { c.WindowVibrancy = v }},
		{"acrylic", "acrylic", TerminalConfig.NormalizedWindowVibrancy, func(c *TerminalConfig, v string) { c.WindowVibrancy = v }},
		{"tabbed", "tabbed", TerminalConfig.NormalizedWindowVibrancy, func(c *TerminalConfig, v string) { c.WindowVibrancy = v }},
		{"glass", "none", TerminalConfig.NormalizedWindowVibrancy, func(c *TerminalConfig, v string) { c.WindowVibrancy = v }},

		{"contain", "contain", TerminalConfig.NormalizedBackgroundImageStretch, func(c *TerminalConfig, v string) { c.BackgroundImageStretch = v }},
		{"fill", "fill", TerminalConfig.NormalizedBackgroundImageStretch, func(c *TerminalConfig, v string) { c.BackgroundImageStretch = v }},
		{"tile", "cover", TerminalConfig.NormalizedBackgroundImageStretch, func(c *TerminalConfig, v string) { c.BackgroundImageStretch = v }},

		{"allow", "allow", TerminalConfig.NormalizedClipboardReadMode, func(c *TerminalConfig, v string) { c.ClipboardReadMode = v }},
		{"DENY", "deny", TerminalConfig.NormalizedClipboardReadMode, func(c *TerminalConfig, v string) { c.ClipboardReadMode = v }},
		{"other", "ask", TerminalConfig.NormalizedClipboardReadMode, func(c *TerminalConfig, v string) { c.ClipboardReadMode = v }},
	} {
		var c TerminalConfig
		tc.set(&c, tc.raw)
		if got := tc.fn(c); got != tc.want {
			t.Errorf("raw=%q got=%q want=%q", tc.raw, got, tc.want)
		}
	}

	// Numeric clamping checks.
	tc := TerminalConfig{BackgroundOpacity: 10}
	if got := tc.EffectiveBackgroundOpacity(); got != 30 {
		t.Fatalf("BackgroundOpacity=10 want 30, got %d", got)
	}
	tc.BackgroundOpacity = 150
	if got := tc.EffectiveBackgroundOpacity(); got != 100 {
		t.Fatalf("BackgroundOpacity=150 want 100, got %d", got)
	}
	tc.BackgroundOpacity = -5
	if got := tc.EffectiveBackgroundOpacity(); got != 100 {
		t.Fatalf("BackgroundOpacity=-5 want 100, got %d", got)
	}
	tc.BackgroundOpacity = 75
	if got := tc.EffectiveBackgroundOpacity(); got != 75 {
		t.Fatalf("BackgroundOpacity=75 want 75, got %d", got)
	}

	tc.BackgroundImageOpacity = 0.01
	if got := tc.EffectiveBackgroundImageOpacity(); got != 0.05 {
		t.Fatalf("BackgroundImageOpacity=0.01 want 0.05, got %v", got)
	}
	tc.BackgroundImageOpacity = 2.0
	if got := tc.EffectiveBackgroundImageOpacity(); got != 1.0 {
		t.Fatalf("BackgroundImageOpacity=2.0 want 1.0, got %v", got)
	}
	tc.BackgroundImageOpacity = float32(math.NaN())
	if got := tc.EffectiveBackgroundImageOpacity(); got != 0.22 {
		t.Fatalf("BackgroundImageOpacity=NaN want 0.22, got %v", got)
	}

	tc.QuakeHeightPercent = 10
	if got := tc.EffectiveQuakeHeightPercent(); got != 25 {
		t.Fatalf("QuakeHeightPercent=10 want 25, got %d", got)
	}
	tc.QuakeHeightPercent = 99
	if got := tc.EffectiveQuakeHeightPercent(); got != 85 {
		t.Fatalf("QuakeHeightPercent=99 want 85, got %d", got)
	}

	tc.ScrollMultiplier = 0.1
	if got := tc.EffectiveScrollMultiplier(); got != 0.25 {
		t.Fatalf("ScrollMultiplier=0.1 want 0.25, got %v", got)
	}
	tc.ScrollMultiplier = 9.0
	if got := tc.EffectiveScrollMultiplier(); got != 5.0 {
		t.Fatalf("ScrollMultiplier=9.0 want 5.0, got %v", got)
	}
	tc.ScrollMultiplier = float32(math.Inf(1))
	if got := tc.EffectiveScrollMultiplier(); got != 1.0 {
		t.Fatalf("ScrollMultiplier=+Inf want 1.0, got %v", got)
	}

	// InteractionFingerprint must preserve exact float32 precision for ScrollMultiplier
	// (e.g. 0.999 -> 1.0 must not collide under 2-decimal rounding) while matching canonicalized defaults/clamps.
	fpBase := TerminalConfig{MinimumContrast: 3.5, CopyOnSelect: false, ScrollMultiplier: 1.0}.InteractionFingerprint()
	fpFast := TerminalConfig{MinimumContrast: 3.5, CopyOnSelect: false, ScrollMultiplier: 2.0}.InteractionFingerprint()
	fpNearOne := TerminalConfig{MinimumContrast: 3.5, CopyOnSelect: false, ScrollMultiplier: 0.999}.InteractionFingerprint()
	fpPrevULP := TerminalConfig{MinimumContrast: 3.5, CopyOnSelect: false, ScrollMultiplier: math.Nextafter32(1.0, 0)}.InteractionFingerprint()
	fpZeroDefault := TerminalConfig{MinimumContrast: 3.5, CopyOnSelect: false, ScrollMultiplier: 0}.InteractionFingerprint()
	if fpBase == fpFast || fpBase == fpNearOne || fpBase == fpPrevULP {
		t.Fatalf("InteractionFingerprint collided across distinct ScrollMultiplier values: base=%q near=%q prevULP=%q fast=%q",
			fpBase, fpNearOne, fpPrevULP, fpFast)
	}
	if fpBase != fpZeroDefault {
		t.Fatalf("InteractionFingerprint mismatch for equivalent default ScrollMultiplier: base=%q zero=%q", fpBase, fpZeroDefault)
	}

	// SafeURISchemes deduplication and sanitization.
	tc.SafeURISchemes = []string{" HTTPS: ", "http", "ssh", "HTTP", "  "}
	if got := tc.EffectiveSafeURISchemes(); !reflect.DeepEqual(got, []string{"https", "http", "ssh"}) {
		t.Fatalf("EffectiveSafeURISchemes = %v, want [https http ssh]", got)
	}
	tc.SafeURISchemes = []string{"  ", ":"}
	if got := tc.EffectiveSafeURISchemes(); !reflect.DeepEqual(got, []string{"http", "https", "mailto"}) {
		t.Fatalf("EffectiveSafeURISchemes blank fallback = %v", got)
	}

	// Disable flags invert enabled getters.
	tc = TerminalConfig{
		DisableShellIntegration: true,
		DisableReloadEnv:        true,
		DisableTrimPaste:        true,
		DisableLargePasteWarn:   true,
		DisableUnfocusedDim:     true,
		DisableQuakeAutoHide:    true,
		DisableClipboardWrite:   true,
		DisableWTFragments:      true,
		DisableOpenSSHProfiles:  true,
	}
	if tc.ShellIntegrationEnabled() || tc.ReloadEnvEnabled() || tc.TrimPasteEnabled() ||
		tc.LargePasteWarnEnabled() || tc.UnfocusedDimEnabled() || tc.QuakeAutoHideEnabled() ||
		tc.ClipboardWriteEnabled() || tc.WTFragmentsEnabled() || tc.OpenSSHProfilesEnabled() {
		t.Fatal("Disable* flags must turn off corresponding *Enabled getters")
	}
}

func TestTerminalAdvancedTOMLRoundTripLegacyAndClone(t *testing.T) {
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "legacy_config.toml")
	legacyTOML := `
theme = "dark"
[terminal]
font_size = 13
cursor_style = "block"
`
	if err := os.WriteFile(legacyPath, []byte(legacyTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	loadedLegacy, err := Load(legacyPath)
	if err != nil {
		t.Fatalf("Load legacy TOML failed: %v", err)
	}
	lt := loadedLegacy.Config.Terminal
	if !lt.ShellIntegrationEnabled() || !lt.UnfocusedDimEnabled() || !lt.WTFragmentsEnabled() || !lt.OpenSSHProfilesEnabled() {
		t.Fatalf("legacy TOML did not inherit enabled defaults: %+v", lt)
	}
	if lt.SessionRestoreMode != "layout_and_content" || lt.CloseOnExit != "never" || lt.BackgroundOpacity != 100 || lt.QuakeHeightPercent != 50 {
		t.Fatalf("legacy TOML did not normalize defaults: %+v", lt)
	}

	// Save full advanced config and round-trip via Load.
	cfgPath := filepath.Join(dir, "advanced_config.toml")
	cfg := DefaultConfig()
	cfg.Terminal.DisableShellIntegration = true
	cfg.Terminal.DisableReloadEnv = true
	cfg.Terminal.SessionRestoreMode = "layout"
	cfg.Terminal.CloseOnExit = "graceful"
	cfg.Terminal.DisableTrimPaste = true
	cfg.Terminal.MultiLinePasteWarn = "always"
	cfg.Terminal.DisableLargePasteWarn = true
	cfg.Terminal.SafeURISchemes = []string{"https", "vscode"}
	cfg.Terminal.DisableUnfocusedDim = true
	cfg.Terminal.ShaderPreset = "retro_crt"
	cfg.Terminal.WindowVibrancy = "mica"
	cfg.Terminal.BackgroundOpacity = 88
	cfg.Terminal.BackgroundImagePath = `C:\Wallpapers\deck.webp`
	cfg.Terminal.BackgroundImageOpacity = 0.35
	cfg.Terminal.BackgroundImageStretch = "contain"
	cfg.Terminal.BellVisualFlash = true
	cfg.Terminal.BellSounds = []string{"chime.wav", "ping.wav"}
	cfg.Terminal.QuakeShortcut = "ctrl+`"
	cfg.Terminal.QuakeHeightPercent = 60
	cfg.Terminal.DisableQuakeAutoHide = true
	cfg.Terminal.ScrollMultiplier = 2.5
	cfg.Terminal.ClipboardReadMode = "deny"
	cfg.Terminal.DisableClipboardWrite = true
	cfg.Terminal.DisableWTFragments = true
	cfg.Terminal.DisableOpenSSHProfiles = true
	cfg.Terminal.ExplorerContextMenu = true
	cfg.Terminal.Keybindings = append(cfg.Terminal.Keybindings, TerminalKeybinding{
		ID:      "macro_build",
		Keys:    "ctrl+alt+b",
		Action:  "multiple_actions",
		Actions: []string{"split_pane", "focus_next_pane"},
		Label:   "Split and Focus",
	})

	if err := SaveAtomic(cfgPath, cfg); err != nil {
		t.Fatalf("SaveAtomic advanced config failed: %v", err)
	}
	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load advanced config failed: %v", err)
	}
	rt := reloaded.Config.Terminal
	if rt.ShellIntegrationEnabled() || rt.ReloadEnvEnabled() || rt.TrimPasteEnabled() || rt.LargePasteWarnEnabled() ||
		rt.UnfocusedDimEnabled() || rt.QuakeAutoHideEnabled() || rt.ClipboardWriteEnabled() || rt.WTFragmentsEnabled() || rt.OpenSSHProfilesEnabled() {
		t.Fatalf("disabled flags did not persist across TOML round-trip: %+v", rt)
	}
	if rt.SessionRestoreMode != "layout" || rt.CloseOnExit != "graceful" || rt.MultiLinePasteWarn != "always" ||
		!reflect.DeepEqual(rt.SafeURISchemes, []string{"https", "vscode"}) ||
		rt.ShaderPreset != "retro_crt" || rt.WindowVibrancy != "mica" || rt.BackgroundOpacity != 88 ||
		rt.BackgroundImagePath != `C:\Wallpapers\deck.webp` || rt.BackgroundImageOpacity != 0.35 ||
		rt.BackgroundImageStretch != "contain" || !rt.BellVisualFlash ||
		!reflect.DeepEqual(rt.BellSounds, []string{"chime.wav", "ping.wav"}) ||
		rt.QuakeShortcut != "ctrl+`" || rt.QuakeHeightPercent != 60 || rt.ScrollMultiplier != 2.5 ||
		rt.ClipboardReadMode != "deny" || !rt.ExplorerContextMenu {
		t.Fatalf("advanced terminal fields lost across TOML round-trip: %+v", rt)
	}
	if len(rt.Keybindings) != 2 || !reflect.DeepEqual(rt.Keybindings[1].Actions, []string{"split_pane", "focus_next_pane"}) {
		t.Fatalf("TerminalKeybinding.Actions lost across TOML round-trip: %+v", rt.Keybindings)
	}

	// Clone must deep-copy SafeURISchemes, BellSounds, and Keybindings[*].Actions.
	cloned := reloaded.Config.Clone()
	cloned.Terminal.SafeURISchemes[0] = "ftp"
	cloned.Terminal.BellSounds[0] = "mutated.wav"
	cloned.Terminal.Keybindings[1].Actions[0] = "mutated_action"
	if reloaded.Config.Terminal.SafeURISchemes[0] != "https" ||
		reloaded.Config.Terminal.BellSounds[0] != "chime.wav" ||
		reloaded.Config.Terminal.Keybindings[1].Actions[0] != "split_pane" {
		t.Fatalf("Clone leaked mutation on terminal slices")
	}
}
