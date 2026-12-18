package uikit

import (
	"encoding/binary"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestPaletteLightDarkAllPresetsAndContrast(t *testing.T) {
	presets := ThemePresets()
	if len(presets) != len(AllThemePresets) || len(presets) < 17 {
		t.Fatalf("expected at least 17 theme presets, got %d", len(presets))
	}

	for _, meta := range presets {
		for _, dark := range []bool{false, true} {
			p70 := PaletteForOptions(meta.ID, dark, 70)
			p100 := PaletteForOptions(meta.ID, dark, 100)
			p130 := PaletteForOptions(meta.ID, dark, 130)

			if p100.PresetID != meta.ID {
				t.Errorf("preset %q (dark=%v): PresetID = %q", meta.ID, dark, p100.PresetID)
			}
			if p100.CardRadius <= 0 || p100.ControlRadius <= 0 {
				t.Errorf("preset %q (dark=%v): invalid radii card=%v ctrl=%v", meta.ID, dark, p100.CardRadius, p100.ControlRadius)
			}

			l70 := RelativeLuminance(p70.Canvas)
			l100 := RelativeLuminance(p100.Canvas)
			l130 := RelativeLuminance(p130.Canvas)
			if !(l70 < l100 && l100 < l130) {
				t.Errorf("preset %q (dark=%v): expected monotonic canvas luminance l70(%f) < l100(%f) < l130(%f)",
					meta.ID, dark, l70, l100, l130)
			}

			for _, item := range []struct {
				label string
				p     Palette
			}{{"70", p70}, {"100", p100}, {"130", p130}} {
				if cr := ContrastRatio(item.p.Canvas, item.p.Text); cr < 4.5 {
					t.Errorf("preset %q dark=%v b=%s: canvas/text contrast %.2f < 4.5", meta.ID, dark, item.label, cr)
				}
				if cr := ContrastRatio(item.p.Card, item.p.Text); cr < 4.5 {
					t.Errorf("preset %q dark=%v b=%s: card/text contrast %.2f < 4.5", meta.ID, dark, item.label, cr)
				}
				if cr := ContrastRatio(item.p.NavBg, item.p.NavText); cr < 4.5 {
					t.Errorf("preset %q dark=%v b=%s: nav bg/text contrast %.2f < 4.5", meta.ID, dark, item.label, cr)
				}
				if cr := ContrastRatio(item.p.Accent, item.p.AccentText); cr < 3.0 {
					t.Errorf("preset %q dark=%v b=%s: accent contrast %.2f < 3.0", meta.ID, dark, item.label, cr)
				}
			}
		}
	}

	// 验证默认暗色主题全层级可读性与 WCAG AA 对比度（防次级/辅助文字及描边过暗看不清）
	darkDef := PaletteForOptions("default", true, 100)
	if cr := ContrastRatio(darkDef.Card, darkDef.TextMuted); cr < 4.5 {
		t.Errorf("default dark Card/TextMuted contrast %.2f < 4.5", cr)
	}
	if cr := ContrastRatio(darkDef.SurfaceSub, darkDef.TextMuted); cr < 4.5 {
		t.Errorf("default dark SurfaceSub/TextMuted contrast %.2f < 4.5", cr)
	}
	if cr := ContrastRatio(darkDef.Card, darkDef.TextSecondary); cr < 7.0 {
		t.Errorf("default dark Card/TextSecondary contrast %.2f < 7.0", cr)
	}
	if cr := ContrastRatio(darkDef.Card, darkDef.Border); cr < 1.4 {
		t.Errorf("default dark Card/Border contrast %.2f < 1.4", cr)
	}
	if cr := ContrastRatio(darkDef.Card, darkDef.AccentHover); cr < 5.0 {
		t.Errorf("default dark Card/AccentHover contrast %.2f < 5.0", cr)
	}

	// 验证别名归一化与默认回退
	if got := PaletteForOptions("liquid-glass", false, 100); got.PresetID != "liquid_glass" || !got.UseLiquidGlass {
		t.Fatalf("expected liquid-glass alias to resolve to liquid_glass, got %+v", got.PresetID)
	}
	if got := PaletteForOptions("neon-hk", true, 100); got.PresetID != "neon_hk" {
		t.Fatalf("expected neon-hk alias to resolve to neon_hk, got %q", got.PresetID)
	}
	if got := PaletteForOptions("unknown_theme", true, 100); got.PresetID != "default" || !got.Dark {
		t.Fatalf("expected unknown theme to fall back to default dark, got id=%q dark=%v", got.PresetID, got.Dark)
	}

	// 验证饱和强调色实心按钮文字统一使用纯白（如液态玻璃/macOS 蓝、默认/蔚蓝、锤子红、港风红、翡翠绿等），
	// 仅在真正高明度浅色强调底（如暗色青瓷/暗色琥珀）回退深色文字。
	white := s.Hex("#FFFFFF")
	darkInk := s.Hex("#141922")
	for _, tc := range []struct {
		preset string
		dark   bool
		want   s.Color
	}{
		{"liquid_glass", false, white},
		{"liquid_glass", true, white},
		{"macos", false, white},
		{"macos", true, white},
		{"default", false, white},
		{"default", true, white},
		{"azure", true, white},
		{"smartisan", true, white},
		{"neon_hk", true, white},
		{"emerald", true, white},
		{"classic", true, white},
		{"celadon", true, darkInk},
		{"amber", true, darkInk},
	} {
		got := PaletteForOptions(tc.preset, tc.dark, 100).AccentText
		if got != tc.want {
			t.Errorf("preset %q dark=%v: AccentText = #%02X%02X%02X, want #%02X%02X%02X",
				tc.preset, tc.dark, got.R, got.G, got.B, tc.want.R, tc.want.G, tc.want.B)
		}
	}

	// 验证字体缩放、字重偏移与 BuildUIThemeWithOptions
	p := PaletteFor(true)
	p.FontScale = 1.25
	p.FontWeight = 500
	p.MonoFont = "JetBrains Mono"
	p.MonoFontWeight = 600
	if got := p.FS(12); got != 15 {
		t.Fatalf("Palette.FS(12) = %v, want 15", got)
	}
	if got := p.FS(4); got != 9 {
		t.Fatalf("Palette.FS(4) clamp = %v, want 9", got)
	}
	if got := p.FW(400); got != 500 {
		t.Fatalf("Palette.FW(400) = %d, want 500", got)
	}
	if got := p.Mono(); got != "JetBrains Mono" {
		t.Fatalf("Palette.Mono() = %q, want JetBrains Mono", got)
	}
	if got := p.MonoFW(400); got != 600 {
		t.Fatalf("Palette.MonoFW(400) = %d, want 600", got)
	}
	th := BuildUIThemeWithOptions(p, "CustomFont", 14)
	if !th.Dark || th.Font != "CustomFont" || th.FontSize != 14 {
		t.Fatalf("unexpected BuildUIThemeWithOptions result: %+v", th)
	}
}

func TestFontStacksAcrossLocales(t *testing.T) {
	enStack := EffectiveUIFontFamilyForLocale(appcfg.FontRounded, "", "en")
	if !strings.Contains(enStack, i18n.BuiltinFontNunito) {
		t.Fatalf("expected en rounded font stack to include %q, got %q", i18n.BuiltinFontNunito, enStack)
	}
	arStack := EffectiveUIFontFamilyForLocale(appcfg.FontRounded, "", "ar")
	if !strings.Contains(arStack, i18n.BuiltinFontRubik) {
		t.Fatalf("expected ar rounded font stack to include %q, got %q", i18n.BuiltinFontRubik, arStack)
	}
	customStack := EffectiveUIFontFamilyForLocale(appcfg.FontRounded, "Inter", "en")
	if !strings.HasPrefix(customStack, "Inter, ") {
		t.Fatalf("expected custom font prepended, got %q", customStack)
	}
	if got := EffectiveMonoFontFamily(""); got != MonoFontFamily {
		t.Fatalf("EffectiveMonoFontFamily empty = %q, want %q", got, MonoFontFamily)
	}
	if got := EffectiveMonoFontFamily("Fira Code"); !strings.HasPrefix(got, "Fira Code, ") {
		t.Fatalf("EffectiveMonoFontFamily custom = %q", got)
	}
	for _, st := range AllFontStyles {
		if stack := FontFamilyForLocale(st, "zh-Hans"); strings.TrimSpace(stack) == "" {
			t.Errorf("empty font stack for style %q", st)
		}
	}
}

func TestIconsAndBrandOSFileLookups(t *testing.T) {
	EnsureBrandIconsLoaded()
	if IconBrand == nil || len(IconBrand.Unsupported()) > 0 {
		t.Fatalf("IconBrand invalid or unsupported features")
	}
	for _, id := range []string{"claude", "codex", "gemini", "grokbuild", "grok", "opencode", "kiro", "cursor", "antigravity"} {
		ico := LookupBrandIcon(id)
		if ico == nil {
			t.Fatalf("missing brand icon for %q", id)
		}
		if ico.SVG == nil && ico.Img == nil {
			t.Fatalf("brand icon %q has neither SVG nor image", id)
		}
	}
	if LookupBrandIcon("nonexistent_agent_xyz") != nil {
		t.Fatalf("expected nil brand icon for unknown agent")
	}
	if got := BrandIDForProtocol(appcfg.ProtocolAnthropicMessages); got != "claude" {
		t.Fatalf("BrandIDForProtocol(anthropic) = %q, want claude", got)
	}
	if got := BrandIDForProtocol(appcfg.ProtocolGrokResponses); got != "grokbuild" {
		t.Fatalf("BrandIDForProtocol(grok) = %q, want grokbuild", got)
	}

	EnsureOSIconsLoaded()
	allOS := AllOSIcons()
	if len(allOS) < 22 {
		t.Fatalf("expected at least 22 OS icons, got %d", len(allOS))
	}
	if LookupOSIcon("ubuntu") == nil || LookupOSIcon("unknown_distro") == nil {
		t.Fatalf("LookupOSIcon failed to resolve ubuntu or linux fallback")
	}

	total, err := ValidateAllEmbeddedFileIcons()
	if err != nil || total == 0 {
		t.Fatalf("ValidateAllEmbeddedFileIcons failed: total=%d err=%v", total, err)
	}
	if got := ResolveFileIconID("go.mod"); got != "go_mod" {
		t.Fatalf("ResolveFileIconID(go.mod) = %q, want go_mod", got)
	}
	if got := ResolveFolderIconID(".git", false, true); got != "folder_git_open" {
		t.Fatalf("ResolveFolderIconID(.git, open) = %q, want folder_git_open", got)
	}
	if got := ParseFileIconPack("catppuccin"); got != FileIconPackCatppuccin {
		t.Fatalf("ParseFileIconPack(catppuccin) = %q", got)
	}

	EnsureRelayEmbeddedIconsLoaded()
	if len(RelayEmbeddedIcons()) == 0 {
		t.Fatalf("expected embedded relay icons to be loaded")
	}
	if got := NetTargetFaviconHost("glb-gh-api", "https://api.github.com"); got != "github.com" {
		t.Fatalf("NetTargetFaviconHost = %q, want github.com", got)
	}
	if got := EnvFaviconHostForStoreItem("ripgrep", "https://github.com/BurntSushi/ripgrep"); got != "" {
		t.Fatalf("expected empty host for github repo homepage, got %q", got)
	}
}

func TestICODecoderAndFormatters(t *testing.T) {
	const w, h = 16, 16
	dib := make([]byte, 40+w*h*4)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], w)
	binary.LittleEndian.PutUint32(dib[8:12], h*2)
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	for x := 0; x < w; x++ {
		off := 40 + (h-1)*w*4 + x*4
		dib[off+0] = 0x10
		dib[off+1] = 0x80
		dib[off+2] = 0xF0
		dib[off+3] = 0xFF
	}
	ico := make([]byte, 6+16+len(dib))
	binary.LittleEndian.PutUint16(ico[2:4], 1)
	binary.LittleEndian.PutUint16(ico[4:6], 1)
	ico[6] = w
	ico[7] = h
	binary.LittleEndian.PutUint32(ico[6+8:6+12], uint32(len(dib)))
	binary.LittleEndian.PutUint32(ico[6+12:6+16], 6+16)
	copy(ico[6+16:], dib)

	img := DecodeICOImage(ico)
	if img == nil || img.Bounds().Dx() != w || img.Bounds().Dy() != h {
		t.Fatalf("DecodeICOImage failed: %v", img)
	}

	if got := SpeedMbpsToGaugeNorm(0); got != 0 {
		t.Fatalf("SpeedMbpsToGaugeNorm(0) = %v, want 0", got)
	}
	if got := SpeedMbpsToGaugeNorm(1500); got != 1 {
		t.Fatalf("SpeedMbpsToGaugeNorm(1500) = %v, want 1", got)
	}
	if got := NiceChartMax(85); got != 100 {
		t.Fatalf("NiceChartMax(85) = %v, want 100", got)
	}
	if got := FormatBytes(2 << 20); got != "2.0 MB" {
		t.Fatalf("FormatBytes = %q", got)
	}
	if got := FormatTokens(1_500_000); got != "1.50M" {
		t.Fatalf("FormatTokens = %q", got)
	}
	if got := TruncateText("abcdef", 4); got != "abc…" {
		t.Fatalf("TruncateText = %q", got)
	}
	sample := time.Date(2026, 12, 3, 14, 30, 0, 0, time.UTC)
	if got := FormatDateTimeWithTZ(sample, time.UTC, "UTC"); got != "2026-12-03 14:30:00 (UTC)" {
		t.Fatalf("FormatDateTimeWithTZ = %q", got)
	}
	if got := FormatBeijingTime(sample); got != "2026-12-03 22:30:00" {
		t.Fatalf("FormatBeijingTime = %q", got)
	}
	// 无头渲染基础控件验证零 panic
	p := PaletteFor(false)
	val := "hello"
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(6)).Children(func() {
			RenderSectionHeader(p, "Header", "Sub")
			RenderPillButton(p, "b1", IconSearch, "Search", false)
			RenderPrimaryAction(p, "b2", IconPlus, "Add")
			RenderDangerAction(p, "b3", IconTrash, "Delete")
			RenderBadge(p, p.AccentSoft, p.Accent, "OK")
			RenderTinyTag(p, p.SuccessSoft, p.Success, "LIVE")
			RenderStyledInput(p, "in1", &val, "hint", "input", false)
			RenderToggleChip(p, "ch1", "Filter", true)
			RenderMetricTile(p, "Latency", "12ms", "ok", p.Success)
			RenderAgentIcon(p, "claude", 28)
			RenderAgentChip(p, "ac1", "codex", "Codex", true)
			RenderOSIcon(p, "ubuntu", 14, p.Text)
			RenderFileIcon(p, FileIconPackMaterial, "main.go", 14)
			RenderFolderIcon(p, FileIconPackMaterial, "src", false, true, 14)
			RenderSpeedometerGauge(p, 120, SpeedPhaseDownload, false, nil, nil)
			RenderSpeedAreaChart(p, []SpeedSample{{Mbps: 50, Phase: SpeedPhaseDownload}, {Mbps: 120, Phase: SpeedPhaseDownload}}, false)
		})
	}, 800, 600)
	tt.Frame()
}

func TestUIKitNoHardcodedCJKAndLayerBoundary(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read uikit dir: %v", err)
	}
	fset := token.NewFileSet()
	forbiddenPrefixes := []string{
		"agent_deck/internal/drivers/",
		"agent_deck/internal/modules/",
		"agent_deck/internal/workbench",
		"agent_deck/internal/shell",
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			for _, bad := range forbiddenPrefixes {
				if strings.HasPrefix(pathVal, bad) {
					t.Errorf("%s imports forbidden package %q", name, pathVal)
				}
			}
		}
		if name == "theme.go" {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
}

func TestPaletteCacheAccentActiveFGAndLazySVGs(t *testing.T) {
	// 1. PaletteForOptions returns concurrency-safe value copies (caller mutation cannot poison cache)
	p1 := PaletteForOptions("default", true, 100)
	if p1.AccentActiveFG.A == 0 || activeAccentFG(p1) != p1.AccentActiveFG {
		t.Fatalf("expected precomputed AccentActiveFG, got %+v vs activeAccentFG=%+v", p1.AccentActiveFG, activeAccentFG(p1))
	}
	p1.FontScale = 2.5
	p1.AccentActiveFG = s.Hex("#000000")
	p2 := PaletteForOptions("default", true, 100)
	if p2.FontScale != 1 || p2.AccentActiveFG == s.Hex("#000000") {
		t.Fatalf("PaletteForOptions cache was mutated by caller: fontScale=%v accentFG=%+v", p2.FontScale, p2.AccentActiveFG)
	}

	// 2. Hand-constructed palette with zero AccentActiveFG falls back to runtime WCAG comparison
	manual := Palette{Dark: true, Card: s.Hex("#1C2333"), Accent: s.Hex("#3B82F6"), AccentHover: s.Hex("#73B3FF")}
	if got := activeAccentFG(manual); got != manual.AccentHover {
		t.Fatalf("manual palette activeAccentFG fallback = %+v, want AccentHover %+v", got, manual.AccentHover)
	}

	// 3. Lazy env & disk SVG caches return stable non-nil pointers and deduplicate identical SVGIcon paths
	if IconAgents != IconGrid {
		t.Fatalf("expected identical SVGIcon paths to share cached *ui.SVG pointer")
	}
	for _, id := range []string{"nodejs", "bun", "android", "github", "winpkg"} {
		a, b := LoadEnvCustomSVG(id), LoadEnvCustomSVG(id)
		if a == nil || a != b {
			t.Fatalf("LoadEnvCustomSVG(%q) failed or did not cache: a=%p b=%p", id, a, b)
		}
	}
	if LoadEnvCustomSVG("nonexistent_env_svg") != nil {
		t.Fatalf("expected nil for unknown env SVG")
	}
	for _, id := range []string{"game", "cloud", "media", "office", "linux", "docker"} {
		a, b := LoadDiskSVG(id), LoadDiskSVG(id)
		if a == nil || a != b {
			t.Fatalf("LoadDiskSVG(%q) failed or did not cache: a=%p b=%p", id, a, b)
		}
	}
}

func TestRenderFloatingFindOverlayLightDarkAndReactiveStatus(t *testing.T) {
	ui.TakeTurn(t)
	for _, dark := range []bool{false, true} {
		p := PaletteFor(dark)
		q := ui.NewSignal("needle")
		status := ui.NewSignal("1 / 4")
		empty := ui.NewSignal(false)
		var inp *ui.TextInputElement
		nextHits, prevHits, closeHits := 0, 0, 0

		tt := ui.NewTester(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				RenderFloatingFindOverlay(p, FloatingFindBarProps{
					Key:           "test",
					Query:         q,
					InputRef:      &inp,
					Placeholder:   "Find...",
					AriaLabel:     "Find in terminal",
					StatusText:    status.Get,
					StatusIsEmpty: empty.Get,
					PrevLabel:     "Prev",
					NextLabel:     "Next",
					CloseTip:      "Close",
					OnPrev:        func() { prevHits++ },
					OnNext:        func() { nextHits++ },
					OnClose:       func() { closeHits++ },
				})
			})
		}, 640, 360)
		tt.Frame()
		if inp == nil {
			t.Fatalf("dark=%v: expected InputRef to be populated", dark)
		}
		// Update status reactively to no-match state and verify re-render cleanly.
		status.Set("No match")
		empty.Set(true)
		tt.Frame()
		tt.KeyPress(0, ui.KeyEnter)
		tt.KeyPress(ui.Shift, ui.KeyEnter)
		tt.KeyPress(0, ui.KeyEscape)
		if nextHits != 1 || prevHits != 1 || closeHits != 1 {
			t.Fatalf("dark=%v: unexpected key handler counts next=%d prev=%d close=%d", dark, nextHits, prevHits, closeHits)
		}
	}
}

func TestAttachResponsiveWheelScrollNoBackwardJumpAfterExternalScroll(t *testing.T) {
	ui.TakeTurn(t)
	st := ui.NewScrollState()
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(400), s.Height(340)).Children(func() {
			hdr := ui.Box().Style(s.Width(400), s.Height(40), s.NoShrink(true))
			sv := ui.ScrollView().Style(s.Width(400), s.Height(300))
			AttachResponsiveWheelScroll(sv, st, hdr)
			sv.Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(2400))
			})
		})
	}, 400, 340)
	t.Cleanup(tt.Close)
	tt.Frame()

	if st.MaxY() < 1500 {
		t.Fatalf("expected scrollable viewport maxY >= 1500, got %v", st.MaxY())
	}

	center := ui.Point{X: 200, Y: 180}
	headerPt := ui.Point{X: 200, Y: 20}

	// 1. 连续向下滚轮（含 120ms 间隔），每步严格单调前进绝不回滚
	prev := float32(0)
	for _, gap := range []time.Duration{20 * time.Millisecond, 20 * time.Millisecond, 120 * time.Millisecond} {
		tt.Wheel(center, 0, 100, false, 0)
		tt.Advance(gap)
		if cur := st.Y(); cur+0.5 < prev {
			t.Fatalf("downward wheel rolled back: prev=%.1f cur=%.1f", prev, cur)
		} else {
			prev = cur
		}
	}

	// 2. 离散与高精度滚轮混发绝不回跳
	tt.Wheel(center, 0, 100, false, 0)
	tt.Wheel(center, 0, 60, true, 0)
	tt.Wheel(center, 0, 60, true, 0)
	tt.Frame()
	midY := st.Y()
	tt.Advance(180 * time.Millisecond)
	if endY := st.Y(); endY+0.5 < midY {
		t.Fatalf("interleaved discrete+precise wheel rolled back: mid=%.1f end=%.1f", midY, endY)
	}

	// 3. 外部滚动条/程序跳到 800px，再继续向下滚轮绝不能反向回跳
	st.ScrollTo(0, 800)
	tt.Frame()
	tt.Wheel(center, 0, 100, false, 0)
	tt.Advance(180 * time.Millisecond)
	if got := st.Y(); got <= 800 {
		t.Fatalf("downward wheel jumped backward after external scroll to 800: got Y=%.1f", got)
	}

	// 4. 向上滚轮中途外部跳到 200px，继续向上滚轮必须继续向上（<200）而非正向回跳
	st.ScrollTo(0, 1200)
	tt.Frame()
	tt.Wheel(center, 0, -100, false, 0)
	tt.Advance(20 * time.Millisecond)
	st.ScrollTo(0, 200)
	tt.Frame()
	tt.Wheel(center, 0, -100, false, 0)
	tt.Advance(180 * time.Millisecond)
	if got := st.Y(); got >= 200 {
		t.Fatalf("upward wheel jumped forward after external scroll to 200: got Y=%.1f", got)
	}

	// 5. forwarder 转发不回跳，且同帧连续滚到边界时不丢滚动量
	st.ScrollTo(0, 500)
	tt.Frame()
	tt.Wheel(headerPt, 0, 80, false, 0)
	tt.Frame()
	if got := st.Y(); got <= 500 {
		t.Fatalf("forwarder downward wheel failed after external scroll: got Y=%.1f", got)
	}
	maxY := st.MaxY()
	st.ScrollTo(0, maxY-100)
	tt.Frame()
	forward := newWheelForwardHandler(st)
	if !forward(ui.ScrollEvent{DY: 100}) {
		t.Fatal("same-frame first forward to maxY should be handled")
	}
	if forward(ui.ScrollEvent{DY: 100}) || forward(ui.ScrollEvent{DY: 20}) {
		t.Fatal("same-frame subsequent forwards past maxY should not overwrite pending maxY")
	}
	tt.Frame()
	if got := st.Y(); got < maxY-1 {
		t.Fatalf("same-frame boundary forward lost scroll delta: got=%.1f want=%.1f", got, maxY)
	}
}

func TestAttachEditorFontZoomKeepsFocusAndHandlesKeysAndWheel(t *testing.T) {
	ui.TakeTurn(t)
	prevSize := EditorFontSize()
	t.Cleanup(func() { BindEditorFontSize(prevSize, nil) })

	var changes []int
	var resets []bool
	BindEditorFontSize(appcfg.DefaultEditorFontSize, func(sz int, reset bool) {
		changes = append(changes, sz)
		resets = append(resets, reset)
	})

	p := PaletteForOptions("default", true, 100)
	edState := &editor.State{Buffer: editor.NewBuffer("line 1\nline 2\nline 3\n")}
	tt := ui.NewTester(func() {
		AttachEditorFont(edState, p, 0)
		ui.Column().Style(s.Width(420), s.Height(260)).Children(func() {
			editor.View(edState).Key("test-zoom-editor").Style(s.Grow(1), s.Width(s.Fill))
		})
	}, 420, 260)
	t.Cleanup(tt.Close)
	tt.Frame()

	if edState.Font.Size != 13 {
		t.Fatalf("initial editor font size = %v, want 13", edState.Font.Size)
	}

	edRect, ok := tt.Find("Code editor")
	if !ok {
		t.Fatal("expected Code editor rect")
	}
	tt.ClickAt(edRect.Center())
	tt.Frame()
	if !edState.Focused() {
		t.Fatal("expected editor focused after click")
	}

	// Ctrl+= and Ctrl+Shift+= enlarge editor text in-place while preserving focus.
	tt.KeyPress(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if edState.Font.Size != 14 || EditorFontSize() != 14 || !edState.Focused() {
		t.Fatalf("after Ctrl+=: font=%v global=%d focused=%v", edState.Font.Size, EditorFontSize(), edState.Focused())
	}
	tt.KeyPress(ui.Cmd|ui.Shift, ui.KeyEqual)
	tt.Frame()
	if edState.Font.Size != 15 || !edState.Focused() {
		t.Fatalf("after Ctrl+Shift+=: font=%v focused=%v", edState.Font.Size, edState.Focused())
	}

	// Ctrl+- shrinks editor text and Ctrl+0 resets to default 13px.
	tt.KeyPress(ui.Cmd, ui.KeyMinus)
	tt.Frame()
	if edState.Font.Size != 14 {
		t.Fatalf("after Ctrl+-: font=%v, want 14", edState.Font.Size)
	}
	tt.KeyPress(ui.Cmd, ui.Key0)
	tt.Frame()
	if edState.Font.Size != 13 || len(resets) == 0 || !resets[len(resets)-1] {
		t.Fatalf("after Ctrl+0: font=%v resets=%v", edState.Font.Size, resets)
	}

	// Ctrl+Wheel up enlarges, Ctrl+Wheel down shrinks.
	if !HandleEditorZoomInput(editor.InputEvent{Kind: editor.InputScroll, Mods: ui.Cmd, DY: -40}) {
		t.Fatal("expected Ctrl+Wheel up handled")
	}
	tt.Frame()
	if edState.Font.Size != 14 {
		t.Fatalf("after Ctrl+Wheel up: font=%v, want 14", edState.Font.Size)
	}
	if !HandleEditorZoomInput(editor.InputEvent{Kind: editor.InputScroll, Mods: ui.Cmd, DY: 40}) {
		t.Fatal("expected Ctrl+Wheel down handled")
	}
	tt.Frame()
	if edState.Font.Size != 13 {
		t.Fatalf("after Ctrl+Wheel down: font=%v, want 13", edState.Font.Size)
	}

	// At ceiling, Ctrl+= must still be consumed so it never leaks to global UI zoom.
	SetEditorFontSize(appcfg.MaxEditorFontSize)
	tt.Frame()
	if !HandleEditorZoomInput(editor.InputEvent{Kind: editor.InputKeyDown, Mods: ui.Cmd, Key: ui.KeyEqual}) {
		t.Fatal("expected Ctrl+= consumed even when already at MaxEditorFontSize")
	}
	if len(changes) < 5 {
		t.Fatalf("expected persisted onChange callbacks, got %v", changes)
	}
}

func TestRenderEditorWithMinimapClickScrollsAndToggleHides(t *testing.T) {
	ui.TakeTurn(t)
	prevVis := EditorMinimapVisible()
	t.Cleanup(func() { BindEditorMinimap(prevVis, nil) })
	BindEditorMinimap(true, nil)

	content := strings.Repeat("// sample section\nfunc exampleMinimapLine() {\n\tprintln(\"hello world\")\n}\n\n", 60)
	edState := &editor.State{Buffer: editor.NewBuffer(content)}
	p := PaletteForOptions("default", true, 100)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(520), s.Height(260)).Children(func() {
			RenderEditorWithMinimap(edState, p, EditorMinimapOptions{
				Key:        "mm-test-ed",
				CursorLine: func() int { return 0 },
			})
		})
	}, 520, 260)
	t.Cleanup(tt.Close)
	tt.Frame()

	mmLabel := i18n.T("t_editor_minimap_label")
	mmRect, ok := tt.Find(mmLabel)
	if !ok || mmRect.W < 40 || mmRect.H < 100 {
		t.Fatalf("expected visible file minimap rect, ok=%v rect=%+v", ok, mmRect)
	}
	if edState.ScrollY() != 0 {
		t.Fatalf("initial scrollY = %v, want 0", edState.ScrollY())
	}

	// Click near bottom of minimap -> editor must scroll down cleanly.
	tt.ClickAt(ui.Point{X: mmRect.X + mmRect.W/2, Y: mmRect.Y + mmRect.H*0.85})
	tt.Frame()
	if edState.ScrollY() < 150 {
		t.Fatalf("expected minimap click near bottom to scroll editor down (>150px), got ScrollY=%.1f", edState.ScrollY())
	}

	// Toggling minimap off hides it without tearing down the editor.
	ToggleEditorMinimap()
	tt.Frame()
	if _, stillVisible := tt.Find(mmLabel); stillVisible {
		t.Fatal("expected minimap hidden after ToggleEditorMinimap()")
	}
	ToggleEditorMinimap()
	tt.Frame()
	if _, restored := tt.Find(mmLabel); !restored {
		t.Fatal("expected minimap visible again after second ToggleEditorMinimap()")
	}
}

func TestMinimapWheelKeepsViewportHeightThroughEnd(t *testing.T) {
	ui.TakeTurn(t)
	prev := EditorMinimapVisible()
	BindEditorMinimap(true, nil)
	t.Cleanup(func() { BindEditorMinimap(prev, nil) })
	text := strings.Repeat("line\n", 120) + strings.Repeat(strings.Repeat("word ", 70)+"\n", 45)
	for _, wrap := range []bool{false, true} {
		st := &editor.State{Buffer: editor.NewBuffer(text), SoftWrap: wrap, DiffBase: editor.NewBuffer("old\n")}
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(620), s.Height(520)).Children(func() {
				RenderEditorWithMinimap(st, PaletteFor(true), EditorMinimapOptions{})
			})
		}, 620, 520)
		tt.Frame()
		rect, ok := tt.Find(i18n.T("t_editor_minimap_label"))
		if !ok {
			t.Fatal("missing minimap")
		}
		point := ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
		metrics := func() minimapViewport { return editorMinimapViewport(st, st.Buffer.LineCount(), 1, rect.H) }
		start := metrics()
		if start.height <= 22 {
			t.Fatalf("unexpected initial slider: %+v", start)
		}
		for _, dy := range []float32{120, 1000, 100000, 100, -100, -100000} {
			tt.Wheel(point, 0, dy, false, 0)
			tt.Frame()
			v := metrics()
			if v.height != start.height || v.top < editorMinimapPadY || v.top+v.height > rect.H+0.1 {
				t.Fatalf("wrap=%v dy=%v start=%+v now=%+v", wrap, dy, start, v)
			}
			if dy == 100000 && v.top <= start.top {
				t.Fatal("wheel did not move thumb")
			}
		}
		if metrics().top != start.top {
			t.Fatal("thumb did not return to start")
		}
		tt.Close()
	}
}

func TestRenderSegmentedFollowsGlobalPaletteFontSize(t *testing.T) {
	ui.TakeTurn(t)
	measure := func(scale float32) float32 {
		p := PaletteForOptions("default", true, 100)
		p.FontScale = scale
		sel := ui.NewSignal(0)
		tt := ui.NewTester(func() {
			ui.Current().SetTheme(BuildUIThemeWithOptions(p, FontFamilyFor(appcfg.FontRounded), 14))
			ui.Row().Style(s.Padding(8)).Children(func() {
				RenderSegmented(p, sel, "Rules (21)", "Skills (53)").Key("seg-scale-test")
			})
		}, 480, 120)
		defer tt.Close()
		tt.Frame()
		r, ok := tt.Find("Rules (21)")
		if !ok {
			t.Fatal("expected segment label Rules (21)")
		}
		return r.W
	}
	wSmall := measure(0.85)
	wNormal := measure(1.0)
	wLarge := measure(1.30)
	if !(wSmall < wNormal && wNormal < wLarge) {
		t.Fatalf("expected RenderSegmented text width to follow global FontScale: small=%.1f normal=%.1f large=%.1f", wSmall, wNormal, wLarge)
	}
}

func TestFormatCompactRelativeTimeAndBusinessTimeZone(t *testing.T) {
	prevLocale := i18n.Active()
	t.Cleanup(func() { i18n.SetActive(prevLocale) })

	base := time.Date(2026, 12, 9, 2, 25, 9, 0, time.UTC) // 2026-12-09 10:25:09 UTC+8

	// zh-Hans 相对时间 + 北京业务时区完整时间
	i18n.SetActive("zh-Hans")
	zhCases := []struct {
		delta time.Duration
		want  string
	}{
		{0, "刚刚"},
		{4 * time.Second, "刚刚"},
		{-10 * time.Second, "刚刚"},
		{35 * time.Second, "35s 前"},
		{12 * time.Minute, "12m 前"},
		{3 * time.Hour, "3h 前"},
		{4 * 24 * time.Hour, "4d 前"},
		{65 * 24 * time.Hour, "2个月前"},
		{400 * 24 * time.Hour, "1年前"},
		{-45 * time.Second, "45s 后"},
		{-8 * time.Minute, "8m 后"},
		{-3 * time.Hour, "3h 后"},
		{-2 * 24 * time.Hour, "2d 后"},
	}
	for _, tc := range zhCases {
		got := FormatCompactRelativeTimeAt(base.Add(-tc.delta), base)
		if got != tc.want {
			t.Errorf("zh-Hans FormatCompactRelativeTimeAt(delta=%v) = %q, want %q", tc.delta, got, tc.want)
		}
	}
	if got := FormatCompactRelativeTime(0, base); got != "" {
		t.Fatalf("FormatCompactRelativeTime(0) = %q, want empty", got)
	}
	if got := FormatDateTimeWithRelative(0, base, BeijingLoc, "Asia/Shanghai", true); got != "-" {
		t.Fatalf("FormatDateTimeWithRelative(0) = %q, want '-'", got)
	}

	nowPlus35s := base.Add(35 * time.Second)
	if got := FormatDateTimeWithRelative(base.UnixMilli(), nowPlus35s, BeijingLoc, "Asia/Shanghai", false); got != "2026-12-09 10:25:09 · 35s 前" {
		t.Fatalf("zh-Hans Beijing no-TZ = %q", got)
	}
	if got := FormatDateTimeWithRelative(base.UnixMilli(), nowPlus35s, BeijingLoc, "Asia/Shanghai", true); got != "2026-12-09 10:25:09 (UTC+8) · 35s 前" {
		t.Fatalf("zh-Hans Beijing with-TZ = %q", got)
	}

	// en 相对时间 + UTC 业务时区
	i18n.SetActive("en")
	enCases := []struct {
		delta time.Duration
		want  string
	}{
		{2 * time.Second, "just now"},
		{35 * time.Second, "35s ago"},
		{12 * time.Minute, "12m ago"},
		{3 * time.Hour, "3h ago"},
		{4 * 24 * time.Hour, "4d ago"},
		{65 * 24 * time.Hour, "2mo ago"},
		{400 * 24 * time.Hour, "1y ago"},
		{-45 * time.Second, "in 45s"},
		{-8 * time.Minute, "in 8m"},
		{-3 * time.Hour, "in 3h"},
		{-2 * 24 * time.Hour, "in 2d"},
	}
	for _, tc := range enCases {
		got := FormatCompactRelativeTimeAt(base.Add(-tc.delta), base)
		if got != tc.want {
			t.Errorf("en FormatCompactRelativeTimeAt(delta=%v) = %q, want %q", tc.delta, got, tc.want)
		}
	}
	if got := FormatDateTimeWithRelative(base.UnixMilli(), nowPlus35s, time.UTC, "UTC", true); got != "2026-12-09 02:25:09 (UTC) · 35s ago" {
		t.Fatalf("en UTC with-TZ = %q", got)
	}
}

func TestWrappedDiffMinimapWheelKeepsThumbScale(t *testing.T) {
	ui.TakeTurn(t)
	prev := EditorMinimapVisible()
	BindEditorMinimap(true, nil)
	t.Cleanup(func() { BindEditorMinimap(prev, nil) })
	base := strings.Repeat("one\n", 70) + strings.Repeat(strings.Repeat("two ", 55)+"\n", 45)
	for _, layout := range []editor.DiffLayout{editor.DiffSplit, editor.DiffUnified} {
		ds := &editor.DiffState{Old: editor.NewBuffer(base), New: editor.NewBuffer(base + "more\n"), Layout: layout, Wrap: true, ExpandUnchanged: true}
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(760), s.Height(560)).Children(func() {
				RenderDiffWithMinimap(ds, PaletteFor(true), DiffMinimapOptions{})
			})
		}, 760, 560)
		tt.Frame()
		for i := 0; i < 20 && ds.Comparing(); i++ {
			time.Sleep(10 * time.Millisecond)
			tt.Frame()
		}
		rect, ok := tt.Find(i18n.T("t_diff_minimap_label"))
		if !ok {
			t.Fatal("missing diff minimap")
		}
		var cache diffMinimapCache
		cache.syncProjection(ds, ds.Hunks(), rect.W, rect.H)
		scale := cache.thumbScale
		for _, dy := range []float32{600, 1200, 1200, 100000, -300, -100000} {
			tt.Wheel(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}, 0, dy, false, 0)
			tt.Frame()
			tt.Frame()
			cache.syncProjection(ds, ds.Hunks(), rect.W, rect.H)
			if scale <= 0 || cache.thumbScale != scale || (dy > 0 && ds.ScrollY() == 0) {
				t.Fatalf("layout=%v dy=%v scroll=%v thumb scale=%v want %v", layout, dy, ds.ScrollY(), cache.thumbScale, scale)
			}
		}
		tt.Close()
	}
}

func TestRenderDiffWithMinimapSplitUnifiedClickAndHunkNav(t *testing.T) {
	ui.TakeTurn(t)
	prevVis := EditorMinimapVisible()
	t.Cleanup(func() { BindEditorMinimap(prevVis, nil) })
	BindEditorMinimap(true, nil)

	oldLines := make([]string, 240)
	newLines := make([]string, 240)
	for i := range oldLines {
		line := "const line_" + strconv.Itoa(i) + " = \"value\""
		oldLines[i] = line
		newLines[i] = line
	}
	newLines[12] = "const line_12 = \"changed_top\""
	newLines[120] = "const line_120 = \"changed_mid\""
	newLines[228] = "const line_228 = \"changed_bottom\""
	oldText := strings.Join(oldLines, "\n") + "\n"
	newText := strings.Join(newLines, "\n") + "\n"

	for _, layout := range []editor.DiffLayout{editor.DiffSplit, editor.DiffUnified} {
		ds := &editor.DiffState{
			Old:             editor.NewBuffer(oldText),
			New:             editor.NewBuffer(newText),
			Layout:          layout,
			ExpandUnchanged: true,
			KeepScrollbars:  true,
		}
		p := PaletteForOptions("default", true, 100)
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(680), s.Height(360)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.NoShrink(true)).Children(func() {
					RenderDiffHunkNav(ds, p, "test-diff")
				})
				RenderDiffWithMinimap(ds, p, DiffMinimapOptions{Key: "test-diff-view"})
			})
		}, 680, 360)
		tt.Frame()
		for i := 0; i < 20 && ds.Comparing(); i++ {
			time.Sleep(10 * time.Millisecond)
			tt.Frame()
		}
		tt.Frame()

		if got := tt.Untracked(); len(got) != 0 {
			tt.Close()
			t.Fatalf("layout=%v: expected 0 untracked signal reads, got %v", layout, got)
		}
		mmLabel := i18n.T("t_diff_minimap_label")
		mmRect, ok := tt.Find(mmLabel)
		if !ok || mmRect.W < 40 || mmRect.H < 120 {
			tt.Close()
			t.Fatalf("layout=%v: expected diff minimap visible, ok=%v rect=%+v", layout, ok, mmRect)
		}

		// Click near bottom of diff minimap -> DiffState scrolls down cleanly.
		beforeY := ds.ScrollY()
		tt.ClickAt(ui.Point{X: mmRect.X + mmRect.W/2, Y: mmRect.Y + mmRect.H*0.88})
		tt.Frame()
		if ds.ScrollY() <= beforeY+100 {
			tt.Close()
			t.Fatalf("layout=%v: expected diff minimap click to scroll down, before=%.1f after=%.1f", layout, beforeY, ds.ScrollY())
		}

		// Hunk navigation buttons jump across all 3 hunks and wrap cleanly.
		idx, total, jumped := JumpDiffHunk(ds, 1)
		if !jumped || total != 3 {
			tt.Close()
			t.Fatalf("layout=%v: JumpDiffHunk failed: idx=%d total=%d jumped=%v", layout, idx, total, jumped)
		}
		idx2, _, _ := JumpDiffHunk(ds, 1)
		if idx2 != (idx+1)%3 {
			tt.Close()
			t.Fatalf("layout=%v: expected next hunk %d, got %d", layout, (idx+1)%3, idx2)
		}
		idxPrev, _, _ := JumpDiffHunk(ds, -1)
		if idxPrev != idx {
			tt.Close()
			t.Fatalf("layout=%v: expected prev hunk %d, got %d", layout, idx, idxPrev)
		}
		tt.Frame()
		if got := tt.Untracked(); len(got) != 0 {
			tt.Close()
			t.Fatalf("layout=%v: expected 0 untracked reads after interaction, got %v", layout, got)
		}

		// Toggling minimap hides and restores without tearing down DiffView.
		ToggleEditorMinimap()
		tt.Frame()
		if _, still := tt.Find(mmLabel); still {
			tt.Close()
			t.Fatalf("layout=%v: expected diff minimap hidden after toggle", layout)
		}
		ToggleEditorMinimap()
		tt.Frame()
		if _, back := tt.Find(mmLabel); !back {
			tt.Close()
			t.Fatalf("layout=%v: expected diff minimap restored after second toggle", layout)
		}
		tt.Close()
	}
}

func TestRevBumpConcurrentBatchNoMapRace(t *testing.T) {
	t.Parallel()
	var revs [4]Rev
	done := make(chan struct{})
	for g := 0; g < 12; g++ {
		go func(id int) {
			defer func() { done <- struct{}{} }()
			for i := 0; i < 150; i++ {
				RunCoalescedUI(func() {
					BatchUI(func() {
						revs[id%len(revs)].Bump()
						revs[(id+1)%len(revs)].Bump()
					})
				})
			}
		}(g)
	}
	for g := 0; g < 12; g++ {
		<-done
	}
}
