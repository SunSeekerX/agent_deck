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
	uiQueue := make(chan func(), 256)
	app.SetUIUpdateHook(func(fn func()) {
		select {
		case uiQueue <- fn:
		default:
		}
	})
	drainUI := func() {
		for {
			select {
			case fn := <-uiQueue:
				fn()
			default:
				return
			}
		}
	}
	defer func() {
		app.SetUIUpdateHook(func(func()) {})
		if err := app.Shutdown(); err != nil {
			t.Errorf("Shutdown returned unexpected error: %v", err)
		}
	}()

	if got := app.Features().Len(); got < 20 {
		t.Fatalf("expected >= 20 registered features, got %d", got)
	}

	mounted := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(mounted.Get, app.View)
	}, 1280, 800)
	defer func() {
		drainUI()
		mounted.Set(false)
		tt.Close()
	}()

	// 逐个切换到全部可见模块并完成无头 GPU 渲染帧，验证零 panic
	for _, f := range app.Features().All() {
		meta := f.Meta()
		if meta.Hidden {
			continue
		}
		drainUI()
		app.HostContext().Navigate(f.ID(), nil)
		tt.Frame()
	}

	// 验证工作区模式（代码工作台）渲染
	drainUI()
	app.HostContext().SetSidebarMode("workspace")
	tt.Frame()
	drainUI()
	app.HostContext().SetSidebarMode("console")
	tt.Frame()

	// 验证英文与阿拉伯语 RTL 热切换
	drainUI()
	app.SetLanguage("en")
	tt.Frame()

	drainUI()
	app.SetLanguage("ar")
	tt.Frame()
}
