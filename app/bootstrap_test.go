package main

import (
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/shell"
	"github.com/egoist/mygo/ui"
)

// TestFullBootstrapAll23FeaturesDemoRender 验证全部 19 域 23 个垂直积木在极薄 shell 中的完整装配、切换、多语热切与优雅关闭。
func TestFullBootstrapAll23FeaturesDemoRender(t *testing.T) {
	opts := shell.Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		AppearanceOverride:   appcfg.AppearanceLight,
		LanguageOverride:     "zh-Hans",
		InitialModule:        host.ModuleAgents,
	}
	attachStorageHooks(&opts)

	app := shell.New(opts, defaultFeatures()...)
	defer func() {
		if err := app.Shutdown(); err != nil {
			t.Errorf("Shutdown returned unexpected error: %v", err)
		}
	}()

	if got := app.Features().Len(); got < 20 {
		t.Fatalf("expected >= 20 registered features, got %d", got)
	}

	tt := ui.NewTester(app.View, 1280, 800)

	// 逐个切换到全部可见模块并完成无头 GPU 渲染帧，验证零 panic
	for _, f := range app.Features().All() {
		meta := f.Meta()
		if meta.Hidden {
			continue
		}
		app.HostContext().Navigate(f.ID(), nil)
		tt.Frame()
	}

	// 验证工作区模式（代码工作台）渲染
	app.HostContext().SetSidebarMode("workspace")
	tt.Frame()
	app.HostContext().SetSidebarMode("console")
	tt.Frame()

	// 验证英文与阿拉伯语 RTL 热切换
	app.SetLanguage("en")
	tt.SetLocale("en")
	tt.SetDirection(ui.LeftToRight)
	tt.Frame()

	app.SetLanguage("ar")
	tt.SetLocale("ar")
	tt.SetDirection(ui.RightToLeft)
	tt.Frame()
}
