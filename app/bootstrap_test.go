package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/shell"
	"github.com/egoist/mygo/ui"
)

// TestFullBootstrapAllFeaturesDemoRender 验证 24 个垂直业务域注册的全部 28 个 Feature 在极薄 shell 中的完整装配、切换、多语热切与优雅关闭。
// 当设置 CAPTURE_UI_DIR 时同步输出关键多语言/主题无头截图供视觉与门禁核验。
func TestFullBootstrapAllFeaturesDemoRender(t *testing.T) {
	ui.TakeTurn(t)
	features := defaultFeatures()
	opts := shell.Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		AppearanceOverride:   appcfg.AppearanceLight,
		LanguageOverride:     "zh-Hans",
		InitialModule:        host.ModuleAgents,
	}
	attachStorageHooks(&opts)

	app := shell.New(opts, features...)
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

	const expectedFeatureCount = 28
	if len(features) != expectedFeatureCount {
		t.Fatalf("expected defaultFeatures() to register %d features across 24 domain modules, got %d", expectedFeatureCount, len(features))
	}
	if got := app.Features().Len(); got != len(features) {
		t.Fatalf("expected all %d features registered in shell, got %d", len(features), got)
	}

	outDir := strings.TrimSpace(os.Getenv("CAPTURE_UI_DIR"))
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatalf("mkdir CAPTURE_UI_DIR: %v", err)
		}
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

	captureShot := func(fileName string) {
		if outDir == "" || fileName == "" {
			return
		}
		tt.Advance(220 * time.Millisecond)
		tt.Frame()
		img := tt.Image()
		if img == nil {
			t.Fatalf("nil image capturing %s", fileName)
		}
		f, err := os.Create(filepath.Join(outDir, fileName))
		if err != nil {
			t.Fatalf("create %s: %v", fileName, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", fileName, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", fileName, err)
		}
	}

	// 逐个切换到全部可见模块并完成无头 GPU 渲染帧，验证零 panic
	for _, f := range app.Features().All() {
		meta := f.Meta()
		if meta.Hidden {
			continue
		}
		drainUI()
		app.HostContext().Navigate(f.ID(), nil)
		tt.Frame()
		if f.ID() == host.ModuleAgents {
			captureShot("shell_agents_zh_light.png")
		} else if f.ID() == host.ModuleSessions {
			captureShot("shell_sessions_zh_light.png")
		} else if f.ID() == host.ModuleWinTweak {
			captureShot("shell_wintweak_zh_light.png")
		}
	}

	// The conversation workspace is the third mode, outside the console rail.
	prior := app.ActiveModule()
	switchTo := func(key string) {
		t.Helper()
		drainUI()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		if err := tt.Click(i18n.T(key)); err != nil {
			t.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	}
	switchTo("t_assistant_chat")
	if app.ActiveModule() != host.ModuleAssistant {
		t.Fatal("third switch did not open chat")
	}
	for _, key := range []string{"t_codews_mode_console", "t_codews_mode_workbench", "t_assistant_chat", "t_assistant_chat_history", "t_assistant_chat_send"} {
		if _, ok := tt.Find(i18n.T(key)); !ok {
			t.Fatalf("chat view missing %s", key)
		}
	}
	if _, ok := tt.Find(i18n.T("t_codews_mode_project_terminal")); ok {
		t.Fatal("obsolete terminal switch still visible")
	}
	captureShot("shell_assistant_zh_light.png")
	switchTo("t_codews_mode_workbench")
	if app.Config().NormalizedSidebarMode() != "workspace" {
		t.Fatal("workbench not reachable from chat")
	}
	switchTo("t_assistant_chat")
	if app.ActiveModule() != host.ModuleAssistant || app.Config().NormalizedSidebarMode() == "workspace" {
		t.Fatal("cannot resume chat from workbench")
	}
	switchTo("t_codews_mode_console")
	if app.ActiveModule() != prior {
		t.Fatalf("console view changed: got %v want %v", app.ActiveModule(), prior)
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
	app.HostContext().Navigate(host.ModuleAgents, nil)
	app.SetLanguage("en")
	tt.Frame()
	captureShot("shell_agents_en_light.png")

	drainUI()
	app.SetLanguage("ar")
	tt.Frame()
	captureShot("shell_agents_ar_rtl.png")
}
