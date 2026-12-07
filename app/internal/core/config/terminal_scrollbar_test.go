package appcfg

import (
	"testing"

	"github.com/BurntSushi/toml"
)

func TestTerminalScrollbarConfigDefaultsNormalizationAndRoundTrip(t *testing.T) {
	t.Parallel()

	def := DefaultConfig()
	if def.Terminal.ScrollbarMode != "always" || def.Terminal.ScrollbarWidth != 10 || def.Terminal.ScrollbarStyle != "rounded" || def.Terminal.ScrollbarTrack != "auto" {
		t.Fatalf("unexpected default scrollbar config: %+v", def.Terminal)
	}

	var zero TerminalConfig
	if zero.NormalizedScrollbarMode() != "always" {
		t.Fatalf("zero mode=%q, want always", zero.NormalizedScrollbarMode())
	}
	if zero.EffectiveScrollbarWidth() != 10 {
		t.Fatalf("zero width=%d, want 10", zero.EffectiveScrollbarWidth())
	}
	if zero.NormalizedScrollbarStyle() != "rounded" {
		t.Fatalf("zero style=%q, want rounded", zero.NormalizedScrollbarStyle())
	}
	if zero.NormalizedScrollbarTrack() != "auto" {
		t.Fatalf("zero track=%q, want auto", zero.NormalizedScrollbarTrack())
	}

	// Clamping & invalid fallback
	bad := DefaultConfig()
	bad.Terminal.ScrollbarMode = "bogus"
	bad.Terminal.ScrollbarWidth = 2
	bad.Terminal.ScrollbarStyle = "triangle"
	bad.Terminal.ScrollbarTrack = "neon"
	bad.Normalize()
	if bad.Terminal.ScrollbarMode != "always" || bad.Terminal.ScrollbarWidth != 4 || bad.Terminal.ScrollbarStyle != "rounded" || bad.Terminal.ScrollbarTrack != "auto" {
		t.Fatalf("unexpected clamped config: %+v", bad.Terminal)
	}

	bad.Terminal.ScrollbarWidth = 99
	bad.Normalize()
	if bad.Terminal.ScrollbarWidth != 20 {
		t.Fatalf("expected max clamp 20, got %d", bad.Terminal.ScrollbarWidth)
	}

	// TOML round-trip
	cfg := DefaultConfig()
	cfg.Terminal.ScrollbarMode = "hover"
	cfg.Terminal.ScrollbarWidth = 14
	cfg.Terminal.ScrollbarStyle = "square"
	cfg.Terminal.ScrollbarTrack = "hidden"

	raw, err := toml.Marshal(cfg)
	if err != nil {
		t.Fatalf("toml.Marshal failed: %v", err)
	}
	var decoded Config
	if err := toml.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("toml.Unmarshal failed: %v", err)
	}
	decoded.Normalize()
	if decoded.Terminal.ScrollbarMode != "hover" ||
		decoded.Terminal.ScrollbarWidth != 14 ||
		decoded.Terminal.ScrollbarStyle != "square" ||
		decoded.Terminal.ScrollbarTrack != "hidden" {
		t.Fatalf("TOML round-trip mismatch: %+v", decoded.Terminal)
	}
}
