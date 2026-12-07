package termtheme

import (
	"testing"

	appcfg "agent_deck/internal/core/config"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestResolveScrollbarStyleModesAndPresets(t *testing.T) {
	t.Parallel()

	def := appcfg.DefaultConfig().Terminal
	if def.NormalizedScrollbarMode() != "always" || def.EffectiveScrollbarWidth() != 10 {
		t.Fatalf("unexpected defaults: mode=%q width=%d", def.NormalizedScrollbarMode(), def.EffectiveScrollbarWidth())
	}

	rounded := ResolveScrollbarStyle(def, s.Hex("#EDF2FA"), true)
	if rounded.ThumbWidth != 10 || rounded.TrackWidth != 14 || rounded.Square || rounded.Flush {
		t.Fatalf("unexpected default rounded style: %+v", rounded)
	}
	if rounded.Track.A == 0 || rounded.Thumb.A == 0 {
		t.Fatalf("expected visible track and thumb alpha in default auto mode: %+v", rounded)
	}

	sqCfg := def
	sqCfg.ScrollbarWidth = 14
	sqCfg.ScrollbarStyle = "square"
	sqCfg.ScrollbarTrack = "hidden"
	sq := ResolveScrollbarStyle(sqCfg, s.Hex("#EDF2FA"), true)
	if !sq.Square || !sq.Flush || sq.Radius != 0 || sq.ThumbWidth != 14 || sq.TrackWidth != 14 || sq.Track.A != 0 {
		t.Fatalf("unexpected square trackless style: %+v", sq)
	}

	hidCfg := def
	hidCfg.ScrollbarMode = "hidden"
	hid := ResolveScrollbarStyle(hidCfg, s.Hex("#EDF2FA"), true)
	if hid.Thumb.A != 0 || hid.Track.A != 0 || hid.TrackWidth >= 1 {
		t.Fatalf("expected hidden scrollbar to be transparent and non-interactive: %+v", hid)
	}
}

func TestScopedTerminalThemeCacheHitAndInvalidate(t *testing.T) {
	t.Parallel()

	var cache ScopedTerminalThemeCache
	base := ui.DarkTheme()
	tc := appcfg.DefaultConfig().Terminal
	fg := s.Hex("#EDF2FA")

	t1 := cache.Theme(base, tc, fg, true)
	t2 := cache.Theme(base, tc, fg, true)
	if t1 != t2 {
		t.Fatal("expected identical pointer on cache hit")
	}

	tc.ScrollbarWidth = 16
	t3 := cache.Theme(base, tc, fg, true)
	if t3 == t1 || t3.ScrollbarStyle.ThumbWidth != 16 {
		t.Fatalf("expected new theme pointer with width 16, got %+v", t3.ScrollbarStyle)
	}
}

func BenchmarkScopedTerminalThemeCacheHit(b *testing.B) {
	var cache ScopedTerminalThemeCache
	base := ui.DarkTheme()
	tc := appcfg.DefaultConfig().Terminal
	fg := s.Hex("#EDF2FA")
	_ = cache.Theme(base, tc, fg, true)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cache.Theme(base, tc, fg, true)
	}
}
