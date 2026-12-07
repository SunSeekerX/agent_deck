package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
)

func TestAgentsNeedsUITickIdleZeroHzAndActiveStates(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	now := time.Now()
	// 空闲状态必须全程返回 false（0Hz）
	for tick := uint64(0); tick <= 30; tick++ {
		if m.NeedsUITick(now, tick) {
			t.Fatalf("expected idle NeedsUITick=false at tick=%d", tick)
		}
	}

	// 存在待复检官方更新时仅在 tick%5==0 唤醒
	m.markAgentPendingUpdate("windows:claude")
	if m.NeedsUITick(now, 3) {
		t.Fatal("expected NeedsUITick=false on non-multiple of 5 when only pending update active")
	}
	if !m.NeedsUITick(now, 5) {
		t.Fatal("expected NeedsUITick=true at tick=5 when pending update active")
	}
	delete(m.pendingAgentUpdates, "windows:claude")
	m.syncPendingAgentUpdateCount()

	// 本地编辑抽屉打开并监控文件时按 WatchIntervalSec 唤醒
	m.editorWatchMu.Lock()
	m.editorWatchOpen = true
	m.editorWatchRem = false
	m.editorWatchPath = filepath.Join(t.TempDir(), "settings.json")
	m.editorWatchMtime = now
	m.editorWatchMu.Unlock()
	if m.NeedsUITick(now, 3) {
		t.Fatal("expected NeedsUITick=false at tick=3 (watchInterval=4)")
	}
	if !m.NeedsUITick(now, 4) {
		t.Fatal("expected NeedsUITick=true at tick=4 with active local editor watch")
	}

	// 后台优雅重启期间返回 true
	m.editorWatchMu.Lock()
	m.editorWatchOpen = false
	m.editorWatchMu.Unlock()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	m.gracefulRestartFn = func(spec registry.AgentSpec) error {
		close(started)
		<-release
		close(done)
		return nil
	}
	m.gracefulRestartAgentAsync(registry.AgentSpec{ID: "cursor", Name: "Cursor"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("expected gracefulRestartAgentAsync to run asynchronously")
	}
	if !m.NeedsUITick(now, 1) {
		t.Fatal("expected NeedsUITick=true while graceful restart is in progress")
	}
	close(release)
	<-done
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.restartingAgentCount.Load() == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if m.NeedsUITick(now, 1) {
		t.Fatal("expected NeedsUITick=false after graceful restart completes")
	}
}

func TestAgentsProfileIndexMapAndPreviewLineCache(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	m.SetConfigProfiles([]registry.ConfigProfile{
		{ID: "p1", EnvID: "windows", AgentID: "claude", Name: "Claude Relay"},
		{ID: "p2", EnvID: "windows", AgentID: "codex", Name: "Codex Direct"},
		{ID: "p3", EnvID: "windows", AgentID: "claude", Name: "Claude Official"},
	})
	claudeProfs := m.configProfilesForAgent("WINDOWS", "CLAUDE")
	if len(claudeProfs) != 2 || claudeProfs[0].ID != "p1" || claudeProfs[1].ID != "p3" {
		t.Fatalf("unexpected indexed profiles for windows/claude: %+v", claudeProfs)
	}
	if got := m.configProfilesForAgent("wsl:ubuntu", "claude"); len(got) != 0 {
		t.Fatalf("expected 0 profiles for wsl:ubuntu/claude, got %+v", got)
	}

	// 验证 editorDrawer 预览行缓存命中与内容变化失效
	m.editorDrawer.OriginalText = "line1\r\nline2\r\nline3\r\nline4"
	txt1, total1, trunc1, empty1 := m.editorDrawer.cachedPreviewLines(2)
	if empty1 || !trunc1 || total1 != 4 || txt1 != "line1\nline2" {
		t.Fatalf("unexpected initial preview: txt=%q total=%d trunc=%v empty=%v", txt1, total1, trunc1, empty1)
	}
	txt2, total2, trunc2, empty2 := m.editorDrawer.cachedPreviewLines(2)
	if txt2 != txt1 || total2 != total1 || trunc2 != trunc1 || empty2 != empty1 {
		t.Fatal("expected cached preview to match initial result")
	}
	m.editorDrawer.OriginalText = "single"
	txt3, total3, trunc3, empty3 := m.editorDrawer.cachedPreviewLines(2)
	if empty3 || trunc3 || total3 != 1 || txt3 != "single" {
		t.Fatalf("expected cache invalidation on OriginalText change: txt=%q total=%d trunc=%v empty=%v", txt3, total3, trunc3, empty3)
	}
}

func TestAgentsRenderProtocolNoDiskIO(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	// 构造指向磁盘文件的 OpenCode Agent：如果渲染路径读盘会识别出 anthropic 协议，
	// 而 NoIO 渲染路径绝不应触发磁盘读取，只能走纯内存静态回退。
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "opencode.jsonc")
	if err := os.WriteFile(cfgPath, []byte(`{"model":"anthropic/claude-sonnet-4","provider":{"anthropic":{"npm":"@ai-sdk/anthropic"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, _ := registry.FindSpec("opencode")
	ag := registry.DiscoveredAgent{
		Key:       "windows:opencode",
		Spec:      spec,
		Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: tmp},
		Installed: true,
		AuthInfo:  registry.EndpointAuthInfo{Kind: registry.AuthKindOfficialAPIKey},
		Files: []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "config", Primary: true}, AbsPath: cfgPath, Exists: true},
		},
	}

	_, _, label, _ := m.agentProtocolBadge(ag, uikit.SoftLightPalette())
	if label == "" {
		t.Fatal("expected non-empty static protocol fallback label")
	}
	if label == "Claude Messages" {
		t.Fatalf("expected agentProtocolBadge to skip disk I/O during render, but it read opencode.jsonc and returned %q", label)
	}
}
