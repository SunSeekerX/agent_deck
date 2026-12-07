package termtheme

import (
	"testing"

	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
)

func TestResolveFourModesAndAutoDarkCatalogID(t *testing.T) {
	custom := []termkit.ColorScheme{
		{
			ID:         "custom:midnight",
			Name:       "Midnight",
			Background: "#10141C",
			Foreground: "#E2E8F0",
			IsDark:     true,
		},
		{
			ID:         "custom:paper",
			Name:       "Paper",
			Background: "#F8F9FB",
			Foreground: "#1A202C",
			IsDark:     false,
		},
	}

	// 1. auto 模式：浅/暗跟随主界面
	cfgAuto := appcfg.DefaultConfig()
	cfgAuto.Terminal.ThemeMode = "auto"
	l, d := Resolve(cfgAuto, custom)
	if IsDarkColor(l.Background) || !IsDarkColor(d.Background) {
		t.Fatalf("auto mode expected light+dark pair, got lightDark=%v darkDark=%v", IsDarkColor(l.Background), IsDarkColor(d.Background))
	}

	// 2. dark 始终暗色模式：即使界面浅色（appDark=false）也保持暗色终端
	cfgDark := appcfg.DefaultConfig()
	cfgDark.Terminal.ThemeMode = "dark"
	cfgDark.Terminal.DarkThemePreset = "auto:dark"
	l, d = Resolve(cfgDark, custom)
	activeInLightApp := Active(l, d, false)
	if !IsDarkColor(activeInLightApp.Background) {
		t.Fatalf("dark mode must stay dark in light app, got bg=%+v", activeInLightApp.Background)
	}

	// 3. light 始终亮色模式：即使界面暗色（appDark=true）也保持亮色终端
	cfgLight := appcfg.DefaultConfig()
	cfgLight.Terminal.ThemeMode = "light"
	cfgLight.Terminal.LightThemePreset = "auto:light"
	l, d = Resolve(cfgLight, custom)
	activeInDarkApp := Active(l, d, true)
	if IsDarkColor(activeInDarkApp.Background) {
		t.Fatalf("light mode must stay light in dark app, got bg=%+v", activeInDarkApp.Background)
	}

	// 4. dual 日夜双配色模式
	cfgDual := appcfg.DefaultConfig()
	cfgDual.Terminal.ThemeMode = "dual"
	cfgDual.Terminal.LightThemePreset = "custom:paper"
	cfgDual.Terminal.DarkThemePreset = "custom:midnight"
	l, d = Resolve(cfgDual, custom)
	if IsDarkColor(Active(l, d, false).Background) {
		t.Fatalf("dual mode expected light theme in light app")
	}
	if !IsDarkColor(Active(l, d, true).Background) {
		t.Fatalf("dual mode expected dark theme in dark app")
	}

	// 5. auto:dark 在 fallbackDark=false 时仍解析为暗色护眼主题（修复目录 ID 冲突 bug）
	autoDark := ResolveSingle("auto:dark", false, nil)
	if !IsDarkColor(autoDark.Background) {
		t.Fatalf("ResolveSingle(auto:dark, false) must stay dark")
	}
	autoLight := ResolveSingle("auto:light", true, nil)
	if IsDarkColor(autoLight.Background) {
		t.Fatalf("ResolveSingle(auto:light, true) must stay light")
	}
}

func TestCacheReturnsStableThemePointers(t *testing.T) {
	var cache Cache
	cfg := appcfg.DefaultConfig()
	cfg.Terminal.ThemeMode = "dark"
	cfg.Terminal.DarkThemePreset = "auto:dark"

	l1, d1 := cache.Resolve(cfg, nil, 1)
	l2, d2 := cache.Resolve(cfg, nil, 1)
	if l1 != l2 || d1 != d2 {
		t.Fatalf("expected identical cached *terminal.Theme pointers when config unchanged")
	}

	// 非主题配置变更（如字号或光标）不应导致 ThemeFingerprint 变化或重建指针
	cfg.Terminal.FontSize = 18
	cfg.Terminal.CursorStyle = "bar"
	l3, d3 := cache.Resolve(cfg, nil, 1)
	if l1 != l3 || d1 != d3 {
		t.Fatalf("unrelated font/cursor change should keep identical *terminal.Theme pointer")
	}

	// 亮度或模式变化必须刷新指针
	cfg.ThemeBrightness = 85
	l4, d4 := cache.Resolve(cfg, nil, 1)
	if l4 == l1 || d4 == d1 {
		t.Fatalf("brightness change must invalidate cached theme pointer")
	}
}
