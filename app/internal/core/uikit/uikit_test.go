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

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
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
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Gap(6).Children(func() {
			RenderSectionHeader(c, p, "Header", "Sub")
			RenderPillButton(c, p, "b1", IconSearch, "Search", false)
			RenderPrimaryAction(c, p, "b2", IconPlus, "Add")
			RenderDangerAction(c, p, "b3", IconTrash, "Delete")
			RenderBadge(c, p, p.AccentSoft, p.Accent, "OK")
			RenderTinyTag(c, p, p.SuccessSoft, p.Success, "LIVE")
			RenderStyledInput(c, p, "in1", &val, "hint", "input", false)
			RenderToggleChip(c, p, "ch1", "Filter", true)
			RenderMetricTile(c, p, "Latency", "12ms", "ok", p.Success)
			RenderAgentIcon(c, p, "claude", 28)
			RenderAgentChip(c, p, "ac1", "codex", "Codex", true)
			RenderOSIcon(c, p, "ubuntu", 14, p.Text)
			RenderFileIcon(c, p, FileIconPackMaterial, "main.go", 14)
			RenderFolderIcon(c, p, FileIconPackMaterial, "src", false, true, 14)
			RenderSpeedometerGauge(c, p, 120, SpeedPhaseDownload, false, nil, nil)
			RenderSpeedAreaChart(c, p, []SpeedSample{{Mbps: 50, Phase: SpeedPhaseDownload}, {Mbps: 120, Phase: SpeedPhaseDownload}}, false)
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
