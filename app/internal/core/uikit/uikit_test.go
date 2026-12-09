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
	var handleWheel func(ev ui.ScrollEvent, fromForwarder bool) bool
	tt := ui.NewTester(func() {
		sv := ui.ScrollView().Style(s.Width(400), s.Height(300))
		sv.TrackScroll(st)
		handleWheel = newResponsiveWheelHandler(st)
		sv.Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(2400))
		})
	}, 400, 300)
	t.Cleanup(tt.Close)
	tt.Frame()

	if st.MaxY() < 1500 {
		t.Fatalf("expected scrollable viewport maxY >= 1500, got %v", st.MaxY())
	}

	// 1. 向下滚动两格，建立 targetY (~300px)
	if !handleWheel(ui.ScrollEvent{DY: 100}, false) {
		t.Fatal("first downward wheel event was not handled")
	}
	tt.Advance(20 * time.Millisecond)
	if !handleWheel(ui.ScrollEvent{DY: 100}, false) {
		t.Fatal("second downward wheel event was not handled")
	}
	tt.Advance(20 * time.Millisecond)

	// 2. 在 220ms 窗口内通过滚动条/程序跳到 800px，再继续向下滚轮，绝不能反向回跳到旧 targetY (~326px)
	st.ScrollTo(0, 800)
	tt.Frame()
	if !handleWheel(ui.ScrollEvent{DY: 100}, false) {
		t.Fatal("downward wheel event after jump to 800 was not handled")
	}
	tt.Advance(140 * time.Millisecond)
	if got := st.Y(); got <= 800 {
		t.Fatalf("downward wheel jumped backward after external scroll to 800: got Y=%.1f", got)
	}

	// 3. 向上滚轮建立较高 targetY 后，外部跳到 200px，220ms 内继续向上滚轮必须继续向上（<200）而非正向回跳
	st.ScrollTo(0, 1200)
	tt.Frame()
	if !handleWheel(ui.ScrollEvent{DY: -100}, false) {
		t.Fatal("upward wheel event was not handled")
	}
	tt.Advance(20 * time.Millisecond)
	st.ScrollTo(0, 200)
	tt.Frame()
	if !handleWheel(ui.ScrollEvent{DY: -100}, false) {
		t.Fatal("upward wheel event after jump to 200 was not handled")
	}
	tt.Advance(140 * time.Millisecond)
	if got := st.Y(); got >= 200 {
		t.Fatalf("upward wheel jumped forward after external scroll to 200: got Y=%.1f", got)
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
