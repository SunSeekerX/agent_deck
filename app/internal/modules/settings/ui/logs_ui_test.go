package ui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agent_deck/internal/core/buildinfo"
	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSettingsLogsSectionRenderAndCommands(t *testing.T) {
	h := newStubHost(t, false)
	logsDir := h.Layout().LogsDir
	_, err := applog.Init(applog.Options{
		LogsDir:            logsDir,
		Level:              applog.LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     false,
		AppVersion:         "v5",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	defer applog.Close()

	applog.L("settings.test").Info("log entry for ui test", "module", "logs")
	applog.L("settings.test").Warn("sample warning entry")
	rep := applog.ReportRecoveredPanic("settings.test", "ui_test_panic", "simulated crash for preview", nil)
	_ = applog.Sync()

	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	ctrl := sf.Controller()
	ctrl.JumpSection("logs")
	if ctrl.settingsSection != "logs" {
		t.Fatalf("expected settingsSection=logs, got %q", ctrl.settingsSection)
	}

	// 同步填充快照与选中崩溃报告，验证无头 GPU 渲染在简中/英文/阿语 RTL 下均零异常
	ctrl.logs.HealthLoaded = true
	ctrl.logs.Crashes = []applog.CrashReport{rep}
	ctrl.logs.SelectedCrashFile = rep.FileName
	ctrl.logs.SelectedCrashPath = rep.FilePath
	content, trunc, rerr := applog.ReadCrashReport(rep.FilePath)
	if rerr != nil {
		t.Fatalf("ReadCrashReport: %v", rerr)
	}
	ctrl.logs.SelectedCrashContent = content
	ctrl.logs.SelectedCrashTruncated = trunc

	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)

	for _, loc := range []string{"zh-Hans", "en", "ar"} {
		i18n.SetActive(loc)
		for _, p := range []uikit.Palette{uikit.SoftLightPalette(), uikit.ObsidianDarkPalette()} {
			pal := p
			ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					sf.Render(pal)
				})
			}, 1280, 800).Frame()
		}
	}

	// 验证热切换日志级别实时作用于 applog 并触发配置落盘
	ctrl.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.Level = "warn" })
	if applog.CurrentLevel() != applog.LevelWarn {
		t.Fatalf("expected live level warn, got %s", applog.CurrentLevel())
	}
	if h.saveCount == 0 {
		t.Fatalf("expected logging config change to trigger SaveConfigAsync")
	}

	// 验证命令面板已注册日志与诊断包命令
	cmds := sf.Commands()
	found := map[string]bool{}
	for _, cmd := range cmds {
		found[cmd.ID] = true
	}
	if !found["settings.logs"] || !found["settings.export_diagnostics"] {
		t.Fatalf("expected settings.logs and settings.export_diagnostics commands, got %v", found)
	}

	// 验证 buildinfo 诊断 Markdown 包含日志与崩溃摘要
	snap := buildinfo.Collect(buildinfo.CollectOptions{
		LogsDir: logsDir,
		Locale:  "en",
	})
	md := snap.FormatDiagnosticMarkdown()
	if !strings.Contains(md, "### Logging & Crash Capture") || !strings.Contains(md, filepath.Base(rep.FilePath)) {
		t.Fatalf("expected buildinfo markdown to include logging & crash summary:\n%s", md)
	}
}

func TestSettingsLogSubscriptionRaceFree(t *testing.T) {
	h := newStubHost(t, false)
	_, err := applog.Init(applog.Options{
		LogsDir:        h.Layout().LogsDir,
		Level:          applog.LevelDebug,
		EnableSentinel: false,
		AppVersion:     "v5",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	defer applog.Close()

	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			applog.L("race.producer").Info("concurrent log message", "seq", i)
		}
	}()
	for i := 0; i < 100; i++ {
		ctrl.logs.Paused = i%2 == 0
		ctrl.toggleLiveLogPause()
		ctrl.syncLogsWatchState(i%3 == 0)
		ctrl.settingsSection = "logs"
		ctrl.CloseDrawer()
	}
	wg.Wait()
}

func TestSettingsExplicitLevelOverridesMatchingSavedLevel(t *testing.T) {
	h := newStubHost(t, false)
	h.cfg.Logging.Level = "info"
	h.cfg.Logging.Configured = true
	_, err := applog.Init(applog.Options{Level: applog.LevelError})
	if err != nil {
		t.Fatal(err)
	}
	defer applog.Close()
	ctrl := &Controller{host: h}
	ctrl.chooseLoggingLevel("info")
	if applog.CurrentLevel() != applog.LevelInfo {
		t.Fatal("choosing saved INFO did not override active ERROR")
	}
	applog.SetLevel(applog.LevelDebug)
	ctrl.updateLoggingConfig(func(c *appcfg.LoggingConfig) { c.MaxFiles = 20 })
	if applog.CurrentLevel() != applog.LevelDebug {
		t.Fatal("rotation policy change revoked active DEBUG")
	}
}
