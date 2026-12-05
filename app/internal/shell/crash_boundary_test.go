package shell

import (
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

type panickingFeature struct {
	fakeFeature
	shouldPanic bool
}

func (f *panickingFeature) Render(c *ui.Context, p uikit.Palette) {
	if f.shouldPanic {
		panic("simulated module view crash with sk-panicleak999999")
	}
	f.fakeFeature.Render(c, p)
}

func TestShellRenderErrorBoundaryAndLiveLoggingConfigReload(t *testing.T) {
	logsDir := filepath.Join(t.TempDir(), "logs")
	_, err := applog.Init(applog.Options{
		LogsDir:            logsDir,
		Level:              applog.LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     false,
		AppVersion:         "v1",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	defer applog.Close()

	pf := &panickingFeature{
		fakeFeature: fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}},
		shouldPanic: true,
	}
	safeFeat := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Group: host.GroupTools, Hidden: true}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true}, pf, safeFeat)
	defer func() { _ = a.Shutdown() }()

	// 1. 首帧触发模块 panic：壳层渲染错误边界必须捕获、记录脱敏崩溃报告、不崩进程
	ui.NewTester(func(c *ui.Context) { a.View(c) }, 1280, 800).Frame()
	if a.renderCrashMsg == "" || a.renderCrashFile == "" {
		t.Fatalf("expected error boundary to capture crash msg and file, got msg=%q file=%q", a.renderCrashMsg, a.renderCrashFile)
	}
	if strings.Contains(a.renderCrashMsg, "sk-panicleak999999") {
		t.Fatalf("secret leaked in renderCrashMsg: %q", a.renderCrashMsg)
	}

	reports, err := applog.ListCrashReports(filepath.Join(logsDir, "crashes"))
	if err != nil || len(reports) == 0 {
		t.Fatalf("expected crash report written to disk, got len=%d err=%v", len(reports), err)
	}

	// 2. 下一帧应稳定渲染降级恢复卡片（不再次崩溃）
	ui.NewTester(func(c *ui.Context) { a.View(c) }, 1280, 800).Frame()

	// 3. 切换模块自动清除错误边界状态
	a.Navigate(host.ModuleSettings, "logs")
	if a.renderCrashMsg != "" {
		t.Fatalf("expected Navigate to clear renderCrashMsg, got %q", a.renderCrashMsg)
	}

	// 4. CLI/环境变量临时日志级别覆盖绝不能被无关设置操作（如切换日夜主题）撤销
	a.opts.LogLevelOverride = "debug"
	applog.SetLevel(applog.LevelDebug)
	a.UpdateConfig(func(c *appcfg.Config) {
		c.Logging.Level = "info"
	})
	a.CycleAppearance()
	if applog.CurrentLevel() != applog.LevelDebug {
		t.Fatalf("expected LogLevelOverride=debug to survive CycleAppearance, got %s", applog.CurrentLevel())
	}

	// 5. 用户在日志设置页显式切换级别时，应解除临时覆盖并实时热生效
	a.UpdateConfig(func(c *appcfg.Config) {
		c.Logging.Level = "warn"
	})
	uistore.Publish(a.Events(), host.ConfigChangedEvent{Reason: "logging"})
	if applog.CurrentLevel() != applog.LevelWarn {
		t.Fatalf("expected explicit logging ConfigChangedEvent to reload level to warn, got %s", applog.CurrentLevel())
	}
}
